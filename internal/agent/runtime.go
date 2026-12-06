package agent

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"github.com/MatheusGustav/mister/internal/config"
	"github.com/MatheusGustav/mister/internal/provider"
	"github.com/MatheusGustav/mister/internal/role"
	"github.com/MatheusGustav/mister/internal/safe"
	"github.com/MatheusGustav/mister/internal/tool"
)

// HostID is the id of the main agent of a session.
const HostID = "host"

// WebSearchTool is the tool name a role lists to get web search, whether the
// provider's native one or the client-side one.
const WebSearchTool = "pesquisar_web"

type Options struct {
	Config    config.Config
	Provider  provider.Provider
	Registry  *tool.Registry
	Authorize tool.Authorizer
	Roles     map[string]role.Role
	Store     *Store
	SessionID string
	// HeavyDir is where every Mister of the machine lines up its heavy commands.
	// Empty keeps the limit inside this session.
	HeavyDir string
	// Project is the directory the host works in.
	Project      string
	OwnerRules   string
	ProjectRules string
	// RulesOf reads the project rules of a repository other than Project, for
	// a thread that works on it. Nil leaves those threads without project rules.
	RulesOf func(repo string) (string, error)
	Hooks   Hooks
	Recall  RecallFunc
	// RoomForThread, when set, is asked before a thread starts with about how
	// many bytes it will take: an error says why there is no memory for it
	// now, and the thread waits in line.
	RoomForThread func(need uint64) error
	// HostRole and HostModel override the defaults ("host" and the role's model).
	// A HostModel also wins over the model saved with a resumed session.
	HostRole  string
	HostModel string
	Now       func() time.Time
}

// Runtime owns the agents of one session: the host and the threads it
// delegates to, each thread running in its own goroutine and git worktree.
type Runtime struct {
	opts  Options
	exec  *tool.Executor
	heavy *tool.HeavyQueue
	host  *Agent
	// events wakes whoever waits for a thread to finish. The thread table is
	// the source of truth; the channel only carries the wake-up.
	events chan struct{}
	wg     sync.WaitGroup

	// pumpMu makes one pump at a time, so the free places it counts are still
	// free when it starts a thread. Taken before mu, never after.
	pumpMu     sync.Mutex
	retryEvery time.Duration

	// hostInRepo and hostDay rebuild the host's preamble when its model
	// changes. Set once, in NewRuntime.
	hostInRepo bool
	hostDay    time.Time

	// askMu guards questioner, the screen that asks the user (perguntar_usuario).
	askMu      sync.RWMutex
	questioner Questioner

	mu       sync.Mutex
	hostMeta AgentMeta
	created  time.Time
	started  bool
	threads  map[string]*thread
	order    []string
	// queue holds, in order, the names of the threads waiting to start.
	queue    []string
	closed   bool
	retrying bool
	retry    *time.Timer
	// userNotes tell the host what the user wrote straight to a thread; they
	// go with the host's next message.
	userNotes []string
}

// threadAnswer is the answer to a thread's question, and who gave it.
type threadAnswer struct {
	text string
	user bool
}

type thread struct {
	agent  *Agent
	cancel context.CancelFunc
	// answer delivers the answer to a waiting thread. Guarded by Runtime.mu.
	answer chan threadAnswer

	// Guarded by Runtime.mu.
	meta     AgentMeta
	noticed  bool
	since    time.Time
	finished time.Time
	// queuedCtx carries the values of the call that put the thread in line.
	queuedCtx context.Context
}

type storeJournal struct {
	store *Store
	id    string
}

func (j storeJournal) Append(msg provider.Message) error   { return j.store.Append(j.id, msg) }
func (j storeJournal) Reset(msgs []provider.Message) error { return j.store.Reset(j.id, msgs) }

// NewRuntime builds the session and its host agent, and registers the
// delegation tools in the registry.
func NewRuntime(ctx context.Context, opts Options) (*Runtime, error) {
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.Authorize == nil {
		opts.Authorize = tool.AllowAll
	}
	if opts.HostRole == "" {
		opts.HostRole = role.Host
	}
	rt := &Runtime{
		opts:    opts,
		exec:    &tool.Executor{Registry: opts.Registry, Authorize: opts.Authorize},
		heavy:   tool.NewSharedHeavyQueue(opts.Config.HeavyLimit, opts.HeavyDir),
		events:  make(chan struct{}, 1),
		threads: make(map[string]*thread),
		// The line waits for memory in steps of retryEvery.
		retryEvery: retryEvery,
		created:    opts.Now(),
	}
	if err := opts.Registry.Register(rt.delegationTools()...); err != nil {
		return nil, fmt.Errorf("registrando as ferramentas de delegação: %w", err)
	}

	r, ok := opts.Roles[opts.HostRole]
	if !ok {
		return nil, fmt.Errorf("o agente %q não existe", opts.HostRole)
	}
	model := opts.HostModel
	if model == "" {
		model = r.Model
	}
	meta := AgentMeta{ID: HostID, Role: r.Name, Model: opts.Config.Model(model), Effort: r.Effort,
		Root: opts.Project, Branch: currentBranch(ctx, opts.Project), Status: StatusIdle}
	rt.hostInRepo, rt.hostDay = meta.Branch != "" || isGitRepo(ctx, opts.Project), opts.Now()
	preamble := hostPreamble(meta, rt.hostInRepo, rt.hostDay)
	host, err := rt.newAgent(meta, r, preamble, rt.hostNotices)
	if err != nil {
		return nil, err
	}
	meta.Prefix = host.prefix()
	rt.host, rt.hostMeta = host, meta
	return rt, nil
}

// hostPreamble tells the host where it works, with which model and on which
// date. Without a branch there are two cases, and delegating fails in both:
// a repository with no commit yet, or a folder that is no repository at all.
// inRepo says which one; it is ignored when there is a branch.
func hostPreamble(meta AgentMeta, inRepo bool, now time.Time) string {
	git := "Branch: " + meta.Branch
	switch {
	case meta.Branch != "":
	case inRepo:
		git = "Git: repositório sem nenhum commit (delegar precisa de pelo menos um)"
	default:
		git = "Git: a pasta não é um repositório git (para delegar, passe o caminho do repositório em 'repositorio')"
	}
	return fmt.Sprintf("Projeto: %s\n%s\nModelo: %s\nData: %s", meta.Root, git, meta.Model, now.Format("02/01/2006"))
}

// newAgent builds an agent of a role confined to meta.Root.
func (rt *Runtime) newAgent(meta AgentMeta, r role.Role, preamble string, notices func() []string) (*Agent, error) {
	ws, err := tool.NewWorkspace(meta.Root)
	if err != nil {
		return nil, err
	}
	rules, err := rt.rulesOf(meta)
	if err != nil {
		return nil, err
	}
	allowed := r.Tools
	var search *provider.WebSearch
	if rt.nativeSearch() {
		// The provider searches on its side: the client tool leaves the list.
		allowed = without(allowed, WebSearchTool)
		if len(allowed) != len(r.Tools) {
			search = &provider.WebSearch{MaxUses: rt.opts.Config.WebSearchMaxUses}
		}
	}
	set := Settings{
		ID:            meta.ID,
		Model:         meta.Model,
		Effort:        meta.Effort,
		System:        role.System(r, rt.opts.OwnerRules, rules),
		Allowed:       allowed,
		Tools:         rt.opts.Registry.Specs(allowed),
		WebSearch:     search,
		Preamble:      preamble,
		MaxTokens:     rt.opts.Config.MaxTokens,
		CompactTokens: rt.opts.Config.CompactTokens,
		MaxIterations: rt.opts.Config.MaxIterations,
	}
	deps := Deps{
		Provider: rt.opts.Provider,
		Executor: rt.exec,
		Env:      &tool.Env{AgentID: meta.ID, Role: r.Name, Workspace: ws, Heavy: rt.heavy},
		Hooks:    rt.opts.Hooks,
		Notices:  notices,
		Recall:   rt.opts.Recall,
	}
	if rt.opts.Store != nil {
		deps.Journal = storeJournal{store: rt.opts.Store, id: meta.ID}
	}
	return New(set, deps), nil
}

// repoOf is the repository an agent works on: the one its worktree came from,
// or the session's folder.
func (rt *Runtime) repoOf(meta AgentMeta) string {
	if meta.Repo == "" {
		return rt.opts.Project
	}
	return meta.Repo
}

// rulesOf returns the project rules an agent follows: the ones of the
// repository it works on.
func (rt *Runtime) rulesOf(meta AgentMeta) (string, error) {
	if meta.Repo == "" {
		return rt.opts.ProjectRules, nil
	}
	if rt.opts.RulesOf == nil {
		return "", nil
	}
	rules, err := rt.opts.RulesOf(meta.Repo)
	if err != nil {
		return "", fmt.Errorf("lendo as regras do repositório %s: %w", meta.Repo, err)
	}
	return rules, nil
}

func (rt *Runtime) nativeSearch() bool {
	return rt.opts.Config.WebSearch == "auto" && rt.opts.Provider.Capabilities().NativeWebSearch
}

func (rt *Runtime) Host() *Agent { return rt.host }

// Send hands a message of the user to the host and returns its answer.
func (rt *Runtime) Send(ctx context.Context, input string) (string, error) {
	var first bool
	rt.locked(func() {
		first = !rt.started
		rt.started = true
	})
	header := ""
	if first {
		header = rt.host.preamble()
	}
	answer, err := rt.host.RunWith(ctx, header, input)
	if saveErr := rt.saveMeta(); err == nil && saveErr != nil {
		return answer, saveErr
	}
	return answer, err
}

// TakeBack removes the user's last message from the host, when the host was
// stopped before answering it. It reports whether the message was removed.
func (rt *Runtime) TakeBack() (bool, error) {
	ok, err := rt.host.TakeBack()
	if !ok {
		return false, err
	}
	if rt.host.Stats().Messages == 0 {
		// The preamble went with that first message: the next one takes it.
		rt.locked(func() { rt.started = false })
	}
	if saveErr := rt.saveMeta(); err == nil {
		err = saveErr
	}
	return true, err
}

// Resume restores the agents of a saved session. Threads that were running
// when the program stopped come back as interrupted.
func (rt *Runtime) Resume(meta SessionMeta) error {
	history, err := rt.opts.Store.Load(HostID)
	if err != nil {
		return err
	}
	if meta.Host.Prefix != rt.hostMeta.Prefix {
		if history, err = rt.forget(HostID, history); err != nil {
			return err
		}
	}
	if err := rt.host.Restore(history, meta.Host.Stats); err != nil {
		return err
	}
	// The model and the effort level the session had come back with it,
	// unless a model was asked for when the program opened: that wish is newer.
	// The host already knows its model from the conversation; a model asked
	// for that differs is told, and the reasoning of the saved model leaves
	// the history before the first request.
	if meta.Host.Model != "" {
		rt.host.reasoningFrom(meta.Host.Model)
		if rt.opts.HostModel == "" {
			rt.setHostModel(meta.Host.Model, meta.Host.Effort, false)
		} else {
			rt.locked(func() {
				if rt.hostMeta.Model != meta.Host.Model {
					rt.tellHostModelLocked()
				}
			})
		}
	}
	rt.locked(func() {
		rt.created = meta.Created
		rt.started = len(history) > 0
	})

	for _, tm := range meta.Threads {
		switch tm.Status {
		case StatusRunning:
			tm.Status = StatusInterrupted
			tm.Report = "o programa foi encerrado enquanto este thread rodava. Use continuar_thread para retomar."
			tm.Reported = false
		case StatusWaiting:
			tm.Status = StatusInterrupted
			tm.Report = "o programa foi encerrado enquanto este thread esperava a resposta desta pergunta: " + tm.Question +
				"\nUse continuar_thread para responder e retomar."
			tm.Reported = false
			tm.Question, tm.Asked = "", false
		case StatusQueued:
			// Not started again on its own: resuming a session to read it
			// must not spend on threads.
			tm.Status = StatusInterrupted
			tm.Report = "o programa foi encerrado com este thread na fila, antes de ele começar. " +
				"Use continuar_thread para pô-lo na fila de novo: o que ele ia fazer está guardado e vai antes da sua mensagem."
			tm.Reported = false
		}
		r, ok := rt.opts.Roles[tm.Role]
		if !ok {
			return fmt.Errorf("o thread %s usa o agente %q, que não existe mais", tm.ID, tm.Role)
		}
		t := &thread{noticed: tm.Reported}
		// A worktree removed since then only matters if the host continues the thread.
		if a, err := rt.newAgent(tm, r, threadPreamble(tm, rt.repoOf(tm), rt.opts.Now()), nil); err == nil {
			h, err := rt.opts.Store.Load(tm.ID)
			if err != nil {
				return err
			}
			if tm.Prefix != a.prefix() {
				if h, err = rt.forget(tm.ID, h); err != nil {
					return err
				}
				tm.Prefix = a.prefix()
			}
			if err := a.Restore(h, tm.Stats); err != nil {
				return err
			}
			// No thread is running after a restart: none needs its prints.
			if err := a.DropImages(); err != nil {
				return err
			}
			t.agent = a
			rt.host.env.Workspace.AllowRead(tm.Root)
		}
		t.meta = tm
		rt.locked(func() {
			rt.threads[tm.ID] = t
			rt.order = append(rt.order, tm.ID)
		})
	}
	return rt.saveMeta()
}

// forget drops the reasoning from the saved history of an agent whose system
// prompt or tools changed since it was written: the provider refuses to read
// that reasoning back. The agent carries on with the rules of today.
func (rt *Runtime) forget(id string, history []provider.Message) ([]provider.Message, error) {
	kept, _, dropped := withoutReasoning(rt.opts.Provider, history, -1)
	if !dropped {
		return history, nil
	}
	if err := rt.opts.Store.Reset(id, kept); err != nil {
		return nil, err
	}
	if rt.opts.Hooks.OnNotice != nil {
		rt.opts.Hooks.OnNotice(id, "as instruções ou as ferramentas mudaram desde que esta sessão foi gravada: o raciocínio antigo saiu do histórico")
	}
	return kept, nil
}

// Close stops every running thread and waits for their goroutines to end.
// Threads in line stay there, in the session file.
func (rt *Runtime) Close() error {
	// With pumpMu, no pump is halfway through starting a thread this loop
	// would miss.
	rt.pumpMu.Lock()
	rt.locked(func() {
		rt.closed = true
		if rt.retry != nil {
			rt.retry.Stop()
		}
		for _, t := range rt.threads {
			if t.cancel != nil {
				t.cancel()
			}
		}
	})
	rt.pumpMu.Unlock()
	rt.wg.Wait()
	return rt.saveMeta()
}

func (rt *Runtime) saveMeta() error {
	if rt.opts.Store == nil {
		return nil
	}
	var (
		started bool
		meta    SessionMeta
		agents  []*Agent
	)
	rt.locked(func() {
		// Nothing is saved before the first message: a session opened and
		// closed without a word must not be the one --continue picks.
		if started = rt.started; !started {
			return
		}
		meta = SessionMeta{ID: rt.opts.SessionID, Project: rt.opts.Project, Created: rt.created, Host: rt.hostMeta}
		agents = []*Agent{rt.host}
		for _, id := range rt.order {
			meta.Threads = append(meta.Threads, rt.threads[id].meta)
			agents = append(agents, rt.threads[id].agent)
		}
	})
	if !started {
		return nil
	}

	// A thread whose worktree is gone has no agent: it keeps what was saved.
	hostStats := agents[0].Stats()
	meta.Host.Stats = &hostStats
	for i, a := range agents[1:] {
		if a != nil {
			stats := a.Stats()
			meta.Threads[i].Stats = &stats
		}
	}
	return rt.opts.Store.SaveMeta(meta)
}

// hostNotices tells the host, once, about threads that finished while it was
// not waiting for them, and about what the user wrote straight to a thread.
func (rt *Runtime) hostNotices() []string {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	out := rt.userNotes
	rt.userNotes = nil
	for _, id := range rt.order {
		t := rt.threads[id]
		switch {
		case t.noticed, t.meta.Status == StatusRunning, t.meta.Status == StatusQueued:
		case t.meta.Status == StatusWaiting:
			if !t.meta.Asked {
				t.noticed = true
				out = append(out, fmt.Sprintf("o thread %s parou com uma pergunta e espera a resposta. Use aguardar_threads para ler.", id))
			}
		case !t.meta.Reported:
			t.noticed = true
			out = append(out, fmt.Sprintf("o thread %s %s. Use aguardar_threads para ler o relatório.", id, t.meta.Status))
		}
	}
	return out
}

// start runs one turn of a thread in a new goroutine, in runCtx, which cancel
// ends: header and input are what Agent.RunWith receives. The goroutine ends
// when the turn ends or the context is cancelled; the result stays in the
// thread table and the events channel wakes the host.
func (rt *Runtime) start(runCtx context.Context, cancel context.CancelFunc, t *thread, header, input string) {
	var id string
	rt.locked(func() {
		t.meta.Status = StatusRunning
		t.meta.Report = ""
		t.meta.Pending = ""
		t.meta.Reported = false
		t.noticed = false
		t.since = rt.opts.Now()
		id = t.meta.ID
	})

	rt.wg.Go(func() {
		defer cancel()
		// Runs even when the bookkeeping below breaks: the host is woken and
		// the place this thread held goes to the next one in line.
		defer func() {
			select {
			case rt.events <- struct{}{}:
			default:
			}
			rt.pump()
		}()
		// RunWith already turns a panic of the turn into an error; this one
		// catches the bookkeeping below, so it cannot take the others down.
		defer safe.Recover("o thread "+id, nil)
		var (
			status  string
			dropErr error
		)
		for again := true; again; {
			report, err := t.agent.RunWith(runCtx, header, input)
			header = ""
			// The round is over: its prints only take memory now.
			dropErr = safe.Call("a limpeza dos prints do thread "+id, t.agent.DropImages)

			// The inbox is looked at under the same lock that ends the thread,
			// so a message MessageThread delivers while the thread is still
			// Running is never left behind.
			rt.locked(func() {
				left := t.agent.takeInbox()
				// It came after the turn's last look: the thread goes on with
				// it, or keeps it for its next round when the turn broke.
				if again = err == nil && len(left) > 0; again {
					input = joinDirect(left)
					return
				}
				if len(left) > 0 {
					t.meta.Pending = joinDirect(left)
				}
				t.finished = rt.opts.Now()
				switch {
				case err == nil:
					t.meta.Status, t.meta.Report = StatusDone, report
				case errors.Is(err, context.Canceled) && t.meta.Question != "":
					t.meta.Status = StatusInterrupted
					t.meta.Report = "o thread foi interrompido enquanto esperava a resposta desta pergunta: " + t.meta.Question
				case errors.Is(err, context.Canceled):
					t.meta.Status, t.meta.Report = StatusInterrupted, "o thread foi interrompido antes de terminar."
				default:
					t.meta.Status, t.meta.Report = StatusFailed, "o thread falhou: "+err.Error()
				}
				if len(left) > 0 {
					t.meta.Report += "\n\n" + unreadDirect
				}
				t.meta.Question, t.meta.Asked, t.answer = "", false, nil
				status = t.meta.Status
			})
		}

		if dropErr != nil && rt.opts.Hooks.OnNotice != nil {
			rt.opts.Hooks.OnNotice(id, "não consegui gravar o histórico sem os prints: "+dropErr.Error())
		}
		if err := rt.saveMeta(); err != nil && rt.opts.Hooks.OnNotice != nil {
			rt.opts.Hooks.OnNotice(id, "não consegui gravar a sessão: "+err.Error())
		}
		if rt.opts.Hooks.OnNotice != nil {
			rt.opts.Hooks.OnNotice(id, "thread "+status)
		}
	})
}

// unreadDirect closes the report of a thread that stopped with a message of
// the user still unread.
const unreadDirect = "Uma mensagem do usuário escrita direto para o thread chegou depois da última pausa e não foi lida; ela vai antes da próxima mensagem quando ele voltar."

// locked runs fn with rt.mu held. The unlock is deferred, so a panic in fn
// still frees the lock: one agent that breaks cannot freeze the runtime that
// every other agent goes through.
func (rt *Runtime) locked(fn func()) {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	fn()
}

// activeLocked counts the threads that hold a place in the limit: the ones
// running and the ones waiting for an answer, which go back to running.
func (rt *Runtime) activeLocked() int {
	n := 0
	for _, t := range rt.threads {
		if t.meta.Status == StatusRunning || t.meta.Status == StatusWaiting {
			n++
		}
	}
	return n
}

// ask stops a thread on a question until the host answers it, and returns the
// answer. The thread keeps its place and its conversation while it waits.
func (rt *Runtime) ask(ctx context.Context, id, question string) (threadAnswer, error) {
	ch := make(chan threadAnswer, 1)
	var ok bool
	rt.locked(func() {
		var t *thread
		if t, ok = rt.threads[id]; !ok {
			return
		}
		t.answer = ch
		t.meta.Status, t.meta.Question, t.meta.Asked = StatusWaiting, question, false
		t.noticed = false
	})
	if !ok {
		return threadAnswer{}, fmt.Errorf("não existe thread %q nesta sessão", id)
	}

	if err := rt.saveMeta(); err != nil && rt.opts.Hooks.OnNotice != nil {
		rt.opts.Hooks.OnNotice(id, "não consegui gravar a sessão: "+err.Error())
	}
	if rt.opts.Hooks.OnNotice != nil {
		rt.opts.Hooks.OnNotice(id, "thread parou com uma pergunta ao host")
	}
	select {
	case rt.events <- struct{}{}:
	default:
	}

	select {
	case ans := <-ch:
		return ans, nil
	case <-ctx.Done():
		return threadAnswer{}, ctx.Err()
	}
}

// reply hands the answer to a waiting thread, which goes back to work. It
// reports false when the thread is not waiting.
func (rt *Runtime) reply(id string, ans threadAnswer) bool {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	t, ok := rt.threads[id]
	if !ok {
		return false
	}
	return rt.replyLocked(t, ans)
}

func (rt *Runtime) replyLocked(t *thread, ans threadAnswer) bool {
	if t.meta.Status != StatusWaiting || t.answer == nil {
		return false
	}
	t.answer <- ans
	t.answer = nil
	t.meta.Status, t.meta.Question, t.meta.Asked = StatusRunning, "", false
	return true
}

// wakeUp puts a thread that finished, failed or was stopped back in line to
// run input, with the conversation it had, and starts it if there is room.
// It returns the status it ended in and, in line, why it waits.
func (rt *Runtime) wakeUp(ctx context.Context, t *thread, input string) (status, reason string, err error) {
	if err := rt.enqueue(ctx, t, input); err != nil {
		return "", "", err
	}
	rt.pump()
	status, reason = rt.threadState(t.meta.ID)
	return status, reason, nil
}

// MessageThread hands a message the user wrote straight to a thread. Where it
// goes depends on the thread: one running reads it at the next pause between
// tools, without stopping; one in line gets it when it starts; one waiting
// for an answer takes it as the answer; one that finished, failed or was
// stopped goes back to work with it. The host hears about it with its next
// message. It returns what happened, in a few words, for the screen.
func (rt *Runtime) MessageThread(ctx context.Context, id, text string) (string, error) {
	if strings.TrimSpace(text) == "" {
		return "", errors.New("a mensagem veio vazia")
	}
	for range 3 {
		effect, retry, err := rt.messageThread(ctx, id, text)
		if err != nil {
			return "", err
		}
		if retry {
			// The thread changed state between the look and the delivery.
			continue
		}
		rt.locked(func() {
			rt.userNotes = append(rt.userNotes, fmt.Sprintf(
				"o usuário escreveu direto ao thread %s (%s). Não repasse de novo; acompanhe pelo relatório. A mensagem:\n%s", id, effect, text))
		})
		if err := rt.saveMeta(); err != nil {
			return effect, fmt.Errorf("o thread %s recebeu a mensagem, mas a sessão não foi gravada: %w", id, err)
		}
		return effect, nil
	}
	return "", fmt.Errorf("o thread %s mudou de estado no meio da entrega; tente de novo", id)
}

// messageThread makes one try of MessageThread; retry is true when the thread
// changed state in the middle and the delivery must look again.
func (rt *Runtime) messageThread(ctx context.Context, id, text string) (effect string, retry bool, err error) {
	var (
		t     *thread
		ok    bool
		done  bool
		agent *Agent
	)
	rt.locked(func() {
		if t, ok = rt.threads[id]; !ok {
			return
		}
		agent = t.agent
		switch t.meta.Status {
		case StatusRunning:
			// start takes what is left in the inbox under rt.mu: delivered
			// here, the message is read by this turn or by the next one.
			if agent != nil {
				agent.deliver(text)
				effect, done = "entra na próxima pausa entre ferramentas", true
			}
		case StatusQueued:
			t.meta.Pending += "\n\n" + directMessage(text)
			effect, done = "vai junto quando ele começar", true
		case StatusWaiting:
			if rt.replyLocked(t, threadAnswer{text: text, user: true}) {
				effect, done = "respondeu a pergunta dele", true
			}
		}
	})
	switch {
	case !ok:
		return "", false, fmt.Errorf("não existe thread %q nesta sessão", id)
	case done:
		return effect, false, nil
	case agent == nil:
		return "", false, fmt.Errorf("a worktree do thread %s não existe mais; ele não pode continuar", id)
	}
	status, reason, err := rt.wakeUp(ctx, t, directMessage(text))
	if err != nil {
		if errors.Is(err, errBusy) {
			return "", true, nil
		}
		return "", false, err
	}
	if status == StatusQueued {
		return "voltou para a fila: " + reason, false, nil
	}
	return "voltou a trabalhar", false, nil
}

var threadNameRe = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

// threadHeader tells a thread where it works. It opens the thread's first
// message, before the task.
func threadHeader(meta AgentMeta, project string, now time.Time) string {
	return fmt.Sprintf("Pasta: %s (branch %s)\nProjeto principal: %s (não mexa nele)\nModelo: %s\nData: %s",
		meta.Root, orDash(meta.Branch), project, meta.Model, now.Format("02/01/2006"))
}

// threadPreamble is what a thread keeps word for word through a compaction:
// where it works and the task it was given.
func threadPreamble(meta AgentMeta, project string, now time.Time) string {
	return threadHeader(meta, project, now) + "\n\n" + meta.Task
}

// Report describes the agents, the memory each one uses and the heavy queue.
func (rt *Runtime) Report() string {
	var b strings.Builder
	line := func(meta AgentMeta, a *Agent, extra string) {
		fmt.Fprintf(&b, "%s [%s, %s", meta.ID, meta.Role, meta.Model)
		if meta.Effort != "" {
			fmt.Fprintf(&b, ", esforço %s", meta.Effort)
		}
		fmt.Fprintf(&b, "] %s%s\n", meta.Status, extra)
		if a == nil {
			return
		}
		s := a.Stats()
		fmt.Fprintf(&b, "  memória: histórico %s (pico %s) em %d mensagens; maior comando filho %s\n",
			FormatBytes(uint64(s.HistoryBytes)), FormatBytes(uint64(s.PeakHistoryBytes)), s.Messages, FormatBytes(uint64(s.PeakChildKB*1024)))
		fmt.Fprintf(&b, "  contexto: %d tokens; %d pedidos, %d chamadas de ferramenta, %d compactações\n",
			s.ContextTokens, s.Requests, s.ToolCalls, s.Compactions)
		fmt.Fprintf(&b, "  tokens: entrada %d, saída %d, cache lido %d, cache gravado %d\n",
			s.InputTokens, s.OutputTokens, s.CacheReadTokens, s.CacheWriteTokens)
	}

	type row struct {
		meta  AgentMeta
		agent *Agent
		extra string
	}
	var rows []row
	rt.locked(func() {
		now := rt.opts.Now()
		rows = []row{{meta: rt.hostMeta, agent: rt.host}}
		for _, id := range rt.order {
			t := rt.threads[id]
			extra := ""
			switch {
			case t.meta.Status == StatusRunning:
				extra = fmt.Sprintf(" há %s, em %s", now.Sub(t.since).Round(time.Second), t.meta.Root)
			case t.meta.Status == StatusWaiting:
				extra = fmt.Sprintf(", em %s. Pergunta: %s", t.meta.Root, t.meta.Question)
			case t.meta.Status == StatusQueued:
				extra = fmt.Sprintf(" (%s), pasta %s", t.meta.Report, t.meta.Root)
			case !t.finished.IsZero():
				extra = fmt.Sprintf(" em %s, pasta %s", t.finished.Sub(t.since).Round(time.Second), t.meta.Root)
			default:
				extra = ", pasta " + t.meta.Root
			}
			if t.meta.Status != StatusRunning && t.meta.Status != StatusWaiting && t.meta.Status != StatusQueued && !t.meta.Reported {
				extra += " (relatório ainda não lido)"
			}
			rows = append(rows, row{meta: t.meta, agent: t.agent, extra: extra})
		}
	})

	for _, r := range rows {
		line(r.meta, r.agent, r.extra)
	}
	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)
	fmt.Fprintf(&b, "processo: heap em uso %s, reservado do sistema %s, %d goroutines\n",
		FormatBytes(uint64(mem.HeapInuse)), FormatBytes(uint64(mem.Sys)), runtime.NumGoroutine())
	if limit := debug.SetMemoryLimit(-1); limit < math.MaxInt64 {
		fmt.Fprintf(&b, "teto de memória: %s\n", FormatBytes(uint64(limit)))
	}
	var queued int
	rt.locked(func() { queued = len(rt.queue) })
	fmt.Fprintf(&b, "fila de threads: %d esperando; um thread novo deve ocupar cerca de %s\n",
		queued, FormatBytes(uint64(rt.threadNeed())))
	fmt.Fprintf(&b, "fila de comandos pesados: %d rodando, %d esperando (limite %d)\n",
		rt.heavy.Running(), rt.heavy.Waiting(), rt.heavy.Limit())
	return b.String()
}

// FormatBytes writes a size the way the screens show it.
func FormatBytes(n uint64) string {
	switch {
	case n >= 1<<30:
		return strings.Replace(fmt.Sprintf("%.1f GB", float64(n)/(1<<30)), ".", ",", 1)
	case n >= 1<<20:
		return fmt.Sprintf("%d MB", n>>20)
	case n >= 1<<10:
		return fmt.Sprintf("%d KB", n>>10)
	}
	return fmt.Sprintf("%d B", n)
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func without(list []string, item string) []string {
	out := make([]string, 0, len(list))
	for _, v := range list {
		if v != item {
			out = append(out, v)
		}
	}
	return out
}

func git(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...)
	out, err := cmd.CombinedOutput()
	text := strings.TrimSpace(string(out))
	if err != nil {
		return text, fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, text)
	}
	return text, nil
}

func currentBranch(ctx context.Context, dir string) string {
	branch, err := git(ctx, dir, "rev-parse", "--abbrev-ref", "HEAD")
	if err != nil {
		return ""
	}
	return branch
}

// isGitRepo reports whether dir is inside a git work tree, with or without
// commits.
func isGitRepo(ctx context.Context, dir string) bool {
	out, err := git(ctx, dir, "rev-parse", "--is-inside-work-tree")
	return err == nil && out == "true"
}

// worktreePath is where the worktree of a thread lives: beside the repository.
func worktreePath(repo, name string) string {
	return filepath.Join(filepath.Dir(repo), filepath.Base(repo)+"-wt-"+name)
}
