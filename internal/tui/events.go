package tui

import (
	"context"
	"fmt"
	"sync"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/MatheusGustav/mister/internal/agent"
	"github.com/MatheusGustav/mister/internal/permission"
	"github.com/MatheusGustav/mister/internal/tool"
)

// Bridge carries what the agents do, from their goroutines, into the
// interface as messages. The agents are built before the interface starts,
// so it keeps what arrives until the program is there.
type Bridge struct {
	mu      sync.Mutex
	program *tea.Program
	pending []tea.Msg
}

func NewBridge() *Bridge { return &Bridge{} }

// Hooks are the agent hooks that feed the interface.
func (b *Bridge) Hooks() agent.Hooks {
	return agent.Hooks{
		OnText: func(id, delta string) { b.send(textMsg{agent: id, delta: delta}) },
		OnToolCall: func(id string, call tool.Call) {
			b.send(toolCallMsg{agent: id, call: call, at: time.Now()})
		},
		OnToolResult: func(id string, call tool.Call, res tool.Result) {
			b.send(toolResultMsg{agent: id, call: call, res: res, at: time.Now()})
		},
		OnNotice: func(id, text string) { b.send(noticeMsg{agent: id, text: text}) },
		OnRecall: func(id string, names []string) { b.send(recallMsg{agent: id, names: names}) },
	}
}

// Notice shows a message of the Mister itself (the memory downloading its
// model, the browser starting) in the conversation.
func (b *Bridge) Notice(format string, args ...any) {
	b.send(noticeMsg{agent: agent.HostID, text: fmt.Sprintf(format, args...)})
}

// Asker is the permission.Asker of the interface: it puts the permission
// card on the screen and waits for Enter or Esc.
func (b *Bridge) Asker() permission.Asker {
	return func(ctx context.Context, req permission.Request) (bool, error) {
		reply := make(chan bool, 1)
		b.send(permAskMsg{req: req, reply: reply})
		select {
		case ok := <-reply:
			return ok, nil
		case <-ctx.Done():
			b.send(permGoneMsg{reply: reply})
			return false, ctx.Err()
		}
	}
}

// Questioner is the agent.Questioner of the interface: it puts the question
// card on the screen and waits for the user to answer or dismiss it.
func (b *Bridge) Questioner() agent.Questioner {
	return func(ctx context.Context, q agent.Question) (agent.Answer, error) {
		reply := make(chan agent.Answer, 1)
		b.send(askMsg{q: q, reply: reply})
		select {
		case a := <-reply:
			return a, nil
		case <-ctx.Done():
			b.send(askGoneMsg{reply: reply})
			return agent.Answer{}, ctx.Err()
		}
	}
}

func (b *Bridge) send(msg tea.Msg) {
	b.mu.Lock()
	p := b.program
	if p == nil {
		b.pending = append(b.pending, msg)
		b.mu.Unlock()
		return
	}
	b.mu.Unlock()
	p.Send(msg)
}

// attach hands what arrived before the program started to it, in order,
// and then lets the hooks send straight to it. Send waits for the program's
// loop, so attach runs in its own goroutine.
func (b *Bridge) attach(p *tea.Program) {
	go func() {
		for {
			b.mu.Lock()
			pending := b.pending
			b.pending = nil
			if len(pending) == 0 {
				b.program = p
				b.mu.Unlock()
				return
			}
			b.mu.Unlock()
			for _, msg := range pending {
				p.Send(msg)
			}
		}
	}()
}

func (b *Bridge) detach() {
	b.mu.Lock()
	b.program = nil
	b.mu.Unlock()
}

type (
	textMsg struct {
		agent, delta string
	}
	toolCallMsg struct {
		agent string
		call  tool.Call
		at    time.Time
	}
	toolResultMsg struct {
		agent string
		call  tool.Call
		res   tool.Result
		at    time.Time
	}
	noticeMsg struct {
		agent, text string
	}
	recallMsg struct {
		agent string
		names []string
	}
	permAskMsg struct {
		req   permission.Request
		reply chan bool
	}
	permGoneMsg struct {
		reply chan bool
	}
	// askMsg brings a question of the host to the user (perguntar_usuario).
	askMsg struct {
		q     agent.Question
		reply chan agent.Answer
	}
	askGoneMsg struct {
		reply chan agent.Answer
	}
	// turnDoneMsg ends the host's turn.
	turnDoneMsg struct {
		err error
	}
	// tickMsg animates what is in progress, every half second.
	tickMsg time.Time
	// shellDoneMsg brings the output of a ! command.
	shellDoneMsg struct {
		command string
		res     tool.Result
		took    time.Duration
	}
	// recalledMsg brings the notes of a memory line read away from the loop.
	recalledMsg struct {
		entry *entry
		notes []recallNote
	}
	rememberedMsg struct {
		text, name string
		err        error
	}
	// redrawMsg asks for a frame while text streams in.
	redrawMsg struct{}
	// toldMsg says how a message written straight to a thread went: effect
	// is what happened to it, err why it did not go (or, with an effect, why
	// the session was not saved after it went).
	toldMsg struct {
		id, text string
		entry    *entry
		effect   string
		err      error
	}
)
