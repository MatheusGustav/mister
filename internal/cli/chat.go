package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/MatheusGustav/mister/internal/agent"
	"github.com/MatheusGustav/mister/internal/browser"
	"github.com/MatheusGustav/mister/internal/config"
	"github.com/MatheusGustav/mister/internal/embed"
	"github.com/MatheusGustav/mister/internal/memory"
	"github.com/MatheusGustav/mister/internal/permission"
	"github.com/MatheusGustav/mister/internal/ram"
	"github.com/MatheusGustav/mister/internal/role"
	"github.com/MatheusGustav/mister/internal/safe"
	"github.com/MatheusGustav/mister/internal/tool"
	"github.com/MatheusGustav/mister/internal/tui"
	"github.com/MatheusGustav/mister/internal/web"
)

// ProjectRulesFile holds the rules of a project, at its root. It is the file
// other AI agents read too.
const ProjectRulesFile = "AGENTS.md"

type chatOptions struct {
	resume  bool
	session string
	model   string
	role    string
}

// printer serializes what the host, the threads and the prompt write.
type printer struct {
	mu  sync.Mutex
	out io.Writer
	err io.Writer
	// midLine says the answer being streamed has not ended its line yet.
	midLine bool
	// live is the line editor while a message is being typed in the terminal:
	// what is printed meanwhile goes through it.
	live io.Writer
	// md styles the markdown of the answer when it goes to a terminal.
	md *markdown
}

func (p *printer) setLive(w io.Writer) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.live = w
}

func (p *printer) text(delta string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.md != nil {
		delta = p.md.Write(delta)
	}
	p.write(delta)
}

// write prints a piece of the answer. Called with p.mu held.
func (p *printer) write(text string) {
	if text == "" {
		return
	}
	out := p.out
	if p.live != nil {
		out = p.live
	}
	fmt.Fprint(out, text)
	p.midLine = !strings.HasSuffix(text, "\n")
}

// flush prints the part of the answer the markdown was still holding. Called
// with p.mu held.
func (p *printer) flush() {
	if p.md != nil {
		p.write(p.md.Flush())
	}
}

func (p *printer) endLine() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.flush()
	if p.midLine {
		fmt.Fprintln(p.out)
		p.midLine = false
	}
}

func (p *printer) prompt() {
	p.mu.Lock()
	defer p.mu.Unlock()
	fmt.Fprint(p.err, promptText)
}

func (p *printer) status(format string, args ...any) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.flush()
	if p.midLine {
		fmt.Fprintln(p.out)
		p.midLine = false
	}
	out := p.err
	if p.live != nil {
		out = p.live
	}
	fmt.Fprintf(out, format+"\n", args...)
}

func runChat(cmd *cobra.Command, deps Deps, opts chatOptions) error {
	screen := fullScreen(cmd)
	for {
		next, err := runSession(cmd, deps, opts, screen)
		if err != nil || next.Action == "" {
			return err
		}
		// /limpar opens a new session, /retomar another saved one.
		opts.resume, opts.session = false, ""
		if next.Action == "retomar" {
			opts.session = next.Session
		}
	}
}

// fullScreen says whether the chat takes the whole terminal: both ends are a
// terminal and MISTER_LINHA does not ask for the line chat.
func fullScreen(cmd *cobra.Command) bool {
	if os.Getenv("MISTER_LINHA") != "" {
		return false
	}
	in, inOK := cmd.InOrStdin().(*os.File)
	out, outOK := cmd.OutOrStdout().(*os.File)
	return inOK && outOK && term.IsTerminal(int(in.Fd())) && term.IsTerminal(int(out.Fd()))
}

func runSession(cmd *cobra.Command, deps Deps, opts chatOptions, screen bool) (tui.Result, error) {
	ctx, cancel := context.WithCancel(cmd.Context())
	defer cancel()
	out := &printer{out: cmd.OutOrStdout(), err: cmd.ErrOrStderr()}
	var bridge *tui.Bridge
	logf := out.status
	if screen {
		bridge = tui.NewBridge()
		logf = bridge.Notice
	}
	if tty, ok := cmd.OutOrStdout().(*os.File); ok && styled(tty) {
		out.md = &markdown{width: func() int {
			width, _, _ := term.GetSize(int(tty.Fd()))
			return width
		}}
	}

	home, err := config.ResolveHome()
	if err != nil {
		return tui.Result{}, err
	}
	if err := home.Ensure(); err != nil {
		return tui.Result{}, err
	}
	safe.SetLog(home.PanicLog())
	cfg, err := home.Load()
	if err != nil {
		return tui.Result{}, err
	}
	machine, machineErr := ram.ReadSystem()
	memLimit := ram.Apply(ram.Limit(cfg.MemoryLimitMB, machine, machineErr))
	project, err := os.Getwd()
	if err != nil {
		return tui.Result{}, fmt.Errorf("descobrindo a pasta atual: %w", err)
	}
	roles, err := role.Load(home.RolesDir(), filepath.Join(project, ".mister", "agents"))
	if err != nil {
		return tui.Result{}, err
	}
	ownerRules, err := readOptional(home.RulesFile())
	if err != nil {
		return tui.Result{}, err
	}
	projectRules, err := readProjectRules(project)
	if err != nil {
		return tui.Result{}, err
	}
	prov, err := deps.NewProvider()
	if err != nil {
		return tui.Result{}, err
	}

	local := embed.NewLocal(home.EmbeddingDir())
	local.Sources = deps.EmbeddingSources
	local.Logf = func(format string, args ...any) { logf("memória: "+format, args...) }
	defer local.Close()
	mem := memory.Open(home.MemoryDir(), home.IndexFile(), local, embed.Thresholds())
	mem.SetProject(project)
	registry := tool.NewRegistry()
	searchLog := func(format string, args ...any) { logf("busca: "+format, args...) }
	tools := append(tool.FileTools(), tool.SearchTools(home.RipgrepFile(), ripgrepOnDemand(home.RipgrepFile(), deps.RipgrepSource, searchLog))...)
	tools = append(tools, tool.ShellTools(tool.DefaultShellLimits())...)
	tools = append(tools, web.NewExa().Tool())
	tools = append(tools, mem.Tools()...)
	// The browser runs in a process of its own: a panic inside chromedp ends
	// that process, not the Mister.
	worker, err := browserWorker(browser.WorkerConfig{
		Dir:      home.BrowserDir(),
		Source:   deps.BrowserSource,
		Tabs:     cfg.BrowserTabs,
		Idle:     time.Duration(cfg.BrowserIdleMinutes) * time.Minute,
		Load:     time.Duration(cfg.BrowserLoadSeconds) * time.Second,
		PanicLog: home.PanicLog(),
	})
	if err != nil {
		return tui.Result{}, err
	}
	shots := browser.NewRemote(worker, func(format string, args ...any) { logf("navegador: "+format, args...) })
	defer shots.Close()
	tools = append(tools, browser.NewTool(shots))
	if err := registry.Register(tools...); err != nil {
		return tui.Result{}, err
	}

	// Automatic mode with the fixed rules. The line chat has no way to ask,
	// so what a rule catches is refused there; the full-screen chat asks.
	gate := permission.NewGate(permission.DefaultRules())

	sessionID, saved, err := pickSession(home, project, opts)
	if err != nil {
		return tui.Result{}, err
	}
	// A resumed session keeps the agent it started with, unless the flags ask
	// for another. Its model and effort level come back in Resume, where a
	// --modelo given now still wins.
	if saved != nil && opts.role == "" {
		opts.role = saved.Host.Role
	}
	store := agent.OpenStore(home.SessionsDir(), sessionID)
	past := memory.OpenSessions(home.SessionsDir(), local, embed.SessionThreshold, sessionID)
	// Sessions closed since the last run are indexed in the background, so the
	// first message does not wait for it.
	var indexing sync.WaitGroup
	indexing.Go(func() {
		_ = safe.Call("a indexação das sessões", func() error { return past.Sync(ctx) })
	})
	defer func() {
		cancel()
		indexing.Wait()
	}()

	var hooks agent.Hooks
	if screen {
		hooks = bridge.Hooks()
	} else {
		hooks = agent.Hooks{
			OnText: func(id, delta string) {
				if id == agent.HostID {
					out.text(delta)
				}
			},
			OnToolCall: func(id string, call tool.Call) {
				out.status("  › [%s] %s %s", id, call.Name, shorten(string(call.Input), 160))
			},
			OnToolResult: func(id string, call tool.Call, res tool.Result) {
				if res.IsError {
					out.status("  ✗ [%s] %s: %s", id, call.Name, shorten(res.Content, 200))
				}
			},
			OnNotice: func(id, text string) { out.status("  · [%s] %s", id, text) },
		}
	}

	rt, err := agent.NewRuntime(ctx, agent.Options{
		Config:        cfg,
		Provider:      prov,
		Registry:      registry,
		Authorize:     gate.Authorize,
		Roles:         roles,
		Store:         store,
		SessionID:     sessionID,
		HeavyDir:      home.HeavyDir(),
		Project:       project,
		OwnerRules:    ownerRules,
		ProjectRules:  projectRules,
		RulesOf:       readProjectRules,
		Recall:        recallFrom(mem, past),
		RoomForThread: ram.NewGuard(memLimit, cfg.FreeRAMMinPct).Check,
		HostRole:      opts.role,
		HostModel:     opts.model,
		Hooks:         hooks,
	})
	if err != nil {
		return tui.Result{}, err
	}
	defer func() {
		if err := rt.Close(); err != nil {
			out.status("não consegui gravar a sessão ao sair: %v", err)
		}
	}()
	if saved != nil {
		if err := rt.Resume(*saved); err != nil {
			return tui.Result{}, err
		}
	}

	if screen {
		roleNames := make([]string, 0, len(roles))
		for name := range roles {
			roleNames = append(roleNames, name)
		}
		sort.Strings(roleNames)
		return tui.Run(ctx, tui.Options{
			Runtime:   rt,
			Memory:    mem,
			Gate:      gate,
			Bridge:    bridge,
			Project:   project,
			SessionID: sessionID,
			Resumed:   saved != nil,
			Banner:    demoBanner,
			Roles:     roleNames,
			Sessions: func() ([]agent.SessionMeta, error) {
				all, err := agent.ListSessions(home.SessionsDir())
				var mine []agent.SessionMeta
				for _, s := range all {
					if s.Project == project {
						mine = append(mine, s)
					}
				}
				return mine, err
			},
			ConfigFile: home.ConfigFile(),
		})
	}

	if saved != nil {
		out.status("sessão %s retomada (%d threads)", sessionID, len(saved.Threads))
	} else {
		out.status("sessão %s em %s — /help mostra os comandos", sessionID, project)
	}
	in := newInput(cmd.InOrStdin(), cmd.ErrOrStderr(), out)
	defer in.Close()
	return tui.Result{}, chatLoop(ctx, cancel, in, out, rt)
}

// recallFrom joins the two memories an agent receives by itself: the notes
// and what was said in past sessions.
func recallFrom(notes *memory.Store, past *memory.Sessions) agent.RecallFunc {
	return func(ctx context.Context, text string, skip map[string]bool) (string, []string) {
		noteText, names := notes.RecallText(ctx, text, skip)
		pastText, keys := past.RecallText(ctx, text, skip)
		switch {
		case noteText == "":
			return pastText, keys
		case pastText == "":
			return noteText, names
		}
		return noteText + "\n\n" + pastText, append(names, keys...)
	}
}

// chatLoop reads messages and hands them to the host. Ctrl+C cancels the turn
// in progress; with no turn in progress, it leaves.
func chatLoop(ctx context.Context, cancel context.CancelFunc, in input, out *printer, rt *agent.Runtime) error {
	var turnMu sync.Mutex
	var cancelTurn context.CancelFunc

	interrupts := make(chan os.Signal, 1)
	signal.Notify(interrupts, os.Interrupt)
	defer signal.Stop(interrupts)
	var wg sync.WaitGroup
	defer wg.Wait()
	wg.Go(func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-interrupts:
				turnMu.Lock()
				stop := cancelTurn
				turnMu.Unlock()
				if stop == nil {
					cancel()
					return
				}
				stop()
			}
		}
	})

	type message struct {
		text string
		err  error
	}

	defer cancel()
	for {
		// The read blocks on the terminal and cannot be interrupted: when the
		// session ends first, this goroutine ends with the process.
		typed := make(chan message, 1)
		go func() {
			text, err := in.ReadMessage()
			typed <- message{text, err}
		}()
		var line string
		select {
		case <-ctx.Done():
			return nil
		case m := <-typed:
			if m.err != nil {
				if !errors.Is(m.err, io.EOF) {
					out.status("erro lendo o terminal: %v", m.err)
				}
				return nil
			}
			line = m.text
		}
		line = strings.TrimSpace(line)
		switch line {
		case "":
			continue
		case "/exit":
			return nil
		case "/memory":
			out.status("%s", rt.Report())
			continue
		case "/help":
			out.status("/memory  agentes, memória usada por agente e fila de comandos pesados\n/exit    encerra\nCtrl+C   interrompe a resposta em andamento")
			continue
		}

		turnCtx, stop := context.WithCancel(ctx)
		turnMu.Lock()
		cancelTurn = stop
		turnMu.Unlock()
		_, err := rt.Send(turnCtx, line)
		turnMu.Lock()
		cancelTurn = nil
		turnMu.Unlock()
		stop()
		out.endLine()

		var broke *safe.Panic
		switch {
		case err == nil:
		case errors.Is(err, context.Canceled):
			out.status("(interrompido)")
		case errors.As(err, &broke):
			out.status("erro: %v\nA sessão continua. Detalhes em %s", err, safe.LogPath())
		default:
			out.status("erro: %v", err)
		}
	}
}

// pickSession decides which session the chat runs in: a saved one, when asked
// to resume, or a new one.
func pickSession(home config.Home, project string, opts chatOptions) (string, *agent.SessionMeta, error) {
	sessions, err := agent.ListSessions(home.SessionsDir())
	if err != nil {
		return "", nil, err
	}
	switch {
	case opts.session != "":
		for _, s := range sessions {
			if s.ID == opts.session {
				if s.Project != project {
					return "", nil, fmt.Errorf("a sessão %s é da pasta %s; entre nela para retomar", s.ID, s.Project)
				}
				return s.ID, &s, nil
			}
		}
		return "", nil, fmt.Errorf("não existe a sessão %q; veja 'mister sessions'", opts.session)
	case opts.resume:
		for _, s := range sessions {
			if s.Project == project {
				return s.ID, &s, nil
			}
		}
		return "", nil, fmt.Errorf("nenhuma sessão guardada para a pasta %s", project)
	}
	return agent.NewSessionID(time.Now()), nil, nil
}

// readProjectRules reads the rules of the project at dir, empty when the
// project has none.
func readProjectRules(dir string) (string, error) {
	return readOptional(filepath.Join(dir, ProjectRulesFile))
}

func readOptional(path string) (string, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("lendo %s: %w", path, err)
	}
	return string(data), nil
}

// shorten shows a value on one line: JSON is compacted, long text is cut.
func shorten(text string, limit int) string {
	if json.Valid([]byte(text)) {
		var buf bytes.Buffer
		if json.Compact(&buf, []byte(text)) == nil {
			text = buf.String()
		}
	}
	s := strings.Join(strings.Fields(text), " ")
	if len(s) > limit {
		return strings.ToValidUTF8(s[:limit], "") + "…"
	}
	return s
}

// styled reports whether the answer goes to a terminal that takes styles.
// NO_COLOR is the usual way of asking a program for plain text.
func styled(out *os.File) bool {
	return term.IsTerminal(int(out.Fd())) && os.Getenv("NO_COLOR") == "" && os.Getenv("TERM") != "dumb"
}
