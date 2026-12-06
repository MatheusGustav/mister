// Package permission decides which tool calls need the user's yes before
// they run. There are two modes. In automatic mode every call runs, except
// the shell commands caught by the fixed rules (rules.go): what destroys data
// or cannot be undone. In ask mode every call that writes a file or runs a
// command waits for the user. Reading, searching and memory pass in both.
//
// The question itself is the interface's job: the Gate hands it to an Asker
// and waits. With no Asker, a call that needs the user is refused, with a
// message that tells the agent to show the command to the user instead.
package permission

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/MatheusGustav/mister/internal/tool"
)

// Mode is how the Gate treats calls that change things.
type Mode int32

const (
	// Automatic runs everything but what a fixed rule catches.
	Automatic Mode = iota
	// Ask stops before every call that writes a file or runs a command.
	Ask
)

func (m Mode) String() string {
	if m == Ask {
		return "permissão"
	}
	return "automático"
}

// Tools that change files and tools that run commands.
var (
	writeTools = map[string]bool{"escrever_arquivo": true, "editar_arquivo": true, "excluir_arquivo": true}
	shellTools = map[string]bool{"rodar_comando": true, "rodar_pesado": true}
)

// Request is a call waiting for the user.
type Request struct {
	// AgentID is who wants to run it: "host" or a thread's name.
	AgentID string
	// Tool is the tool's name, Target what it acts on: the command line or
	// the file path.
	Tool   string
	Target string
	// Rule names the fixed rule that stopped the call; empty in ask mode.
	Rule string
	// Reason says in one line why the call stopped.
	Reason string
}

// Asker shows a Request to the user and returns the answer. It blocks until
// the user answers or ctx ends.
type Asker func(ctx context.Context, req Request) (bool, error)

// ErrDenied is returned when the user says no.
var ErrDenied = errors.New("o usuário negou. Não tente de novo do mesmo jeito nem por outro caminho; diga o que queria fazer e pergunte como ele prefere")

// Gate is the tool.Authorizer of the Mister: one per process, shared by the
// host and every thread.
type Gate struct {
	rules []Rule
	mode  atomic.Int32

	askMu sync.RWMutex
	ask   Asker

	// turn lets one question at a time reach the user; the others wait in
	// line, each in its own agent.
	turn    chan struct{}
	waiting atomic.Int32
}

// NewGate starts in automatic mode with these rules.
func NewGate(rules []Rule) *Gate {
	return &Gate{rules: rules, turn: make(chan struct{}, 1)}
}

func (g *Gate) Mode() Mode     { return Mode(g.mode.Load()) }
func (g *Gate) SetMode(m Mode) { g.mode.Store(int32(m)) }

// Toggle switches between automatic and ask, and returns the new mode.
func (g *Gate) Toggle() Mode {
	for {
		old := g.mode.Load()
		next := Automatic
		if Mode(old) == Automatic {
			next = Ask
		}
		if g.mode.CompareAndSwap(old, int32(next)) {
			return next
		}
	}
}

// SetAsker sets who answers the questions. nil refuses every call that needs
// the user.
func (g *Gate) SetAsker(a Asker) {
	g.askMu.Lock()
	defer g.askMu.Unlock()
	g.ask = a
}

func (g *Gate) asker() Asker {
	g.askMu.RLock()
	defer g.askMu.RUnlock()
	return g.ask
}

// Waiting is how many calls are waiting for an answer, the one on screen
// included.
func (g *Gate) Waiting() int { return int(g.waiting.Load()) }

// Check says whether a call needs the user in the current mode. root is the
// agent's work folder, against which the rules tell inside from outside.
func (g *Gate) Check(call tool.Call, root string) (Request, bool) {
	target := targetOf(call)
	req := Request{Tool: call.Name, Target: target}
	if g.Mode() == Ask && (writeTools[call.Name] || shellTools[call.Name]) {
		req.Reason = "modo permissão: pede antes de mudar arquivo ou rodar comando"
		if shellTools[call.Name] {
			if rule, ok := Match(g.rules, target, root); ok {
				req.Rule, req.Reason = rule.Name, rule.Reason
			}
		}
		return req, true
	}
	if shellTools[call.Name] {
		if rule, ok := Match(g.rules, target, root); ok {
			req.Rule, req.Reason = rule.Name, rule.Reason
			return req, true
		}
	}
	return req, false
}

// Authorize is the tool.Authorizer: it lets the call run, or waits for the
// user when the call needs one.
func (g *Gate) Authorize(ctx context.Context, env *tool.Env, call tool.Call) error {
	root := ""
	agentID := ""
	if env != nil {
		agentID = env.AgentID
		if env.Workspace != nil {
			root = env.Workspace.Root()
		}
	}
	req, needs := g.Check(call, root)
	if !needs {
		return nil
	}
	req.AgentID = agentID
	ask := g.asker()
	if ask == nil {
		return fmt.Errorf("precisa da permissão do usuário (%s) e esta tela não pergunta. Não rode; mostre ao usuário o que queria fazer, para ele decidir", req.Reason)
	}

	g.waiting.Add(1)
	defer g.waiting.Add(-1)
	select {
	case g.turn <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	defer func() { <-g.turn }()

	ok, err := ask(ctx, req)
	if err != nil {
		return err
	}
	if !ok {
		return ErrDenied
	}
	return nil
}

// targetOf is what a call acts on, for the question: the command or the path.
func targetOf(call tool.Call) string {
	var in struct {
		Comando string `json:"comando"`
		Caminho string `json:"caminho"`
	}
	_ = json.Unmarshal(call.Input, &in)
	if in.Comando != "" {
		return strings.TrimSpace(in.Comando)
	}
	return strings.TrimSpace(in.Caminho)
}
