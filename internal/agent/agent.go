// Package agent runs agents: the loop that talks to the model and executes
// tools, the history on disk, compaction, and the runtime that lets a host
// delegate work to threads.
package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"

	"github.com/MatheusGustav/mister/internal/provider"
	"github.com/MatheusGustav/mister/internal/safe"
	"github.com/MatheusGustav/mister/internal/tool"
)

const (
	maxPauseResumes  = 5
	maxCutContinues  = 3
	maxToolResultLen = 100_000
)

// What the agent is told when its turn is cancelled from outside, so the next
// message does not find it guessing what happened.
const (
	interruptedTools  = "[sistema] O turno foi interrompido de fora neste ponto (Ctrl+C do usuário ou programa encerrado), e as ferramentas em andamento foram canceladas. Não retome por conta própria: confira o estado e siga a próxima mensagem."
	interruptedAnswer = "[sistema] O turno foi interrompido de fora (Ctrl+C do usuário ou programa encerrado) antes de a resposta terminar, e o que já tinha sido escrito não ficou na conversa. Siga a próxima mensagem."
)

// ErrMaxIterations stops a run that keeps calling tools without finishing.
var ErrMaxIterations = errors.New("o agente passou do limite de voltas sem terminar")

// RefusalError is returned when the model declines the request.
type RefusalError struct {
	Detail string
}

func (e *RefusalError) Error() string {
	if e.Detail == "" {
		return "o modelo recusou o pedido"
	}
	return "o modelo recusou o pedido: " + e.Detail
}

// Journal persists the history of one agent.
type Journal interface {
	Append(msg provider.Message) error
	Reset(msgs []provider.Message) error
}

// Hooks let the interface follow what an agent is doing. Any field may be nil.
type Hooks struct {
	OnText       func(agentID, delta string)
	OnToolCall   func(agentID string, call tool.Call)
	OnToolResult func(agentID string, call tool.Call, res tool.Result)
	OnNotice     func(agentID, text string)
	// OnRecall gets the names of the notes and past conversations the memory
	// handed to an agent next to a message.
	OnRecall func(agentID string, names []string)
}

// Settings describes an agent. System and Tools form the cached prefix of
// every request and never change. Model, Effort and Preamble change when the
// user picks another model for the host in the open session: once the agent
// exists, they are read and written only under Agent.mu (see SetModel).
type Settings struct {
	ID     string
	Model  string
	Effort string
	System string
	// Allowed are the tool names of the role; Tools are their definitions,
	// sorted by name.
	Allowed   []string
	Tools     []provider.ToolSpec
	WebSearch *provider.WebSearch
	// Preamble is kept word for word when the history is compacted (a thread's
	// task, the host's project line).
	Preamble      string
	MaxTokens     int
	CompactTokens int
	MaxIterations int
}

// Stats measures one agent. It is saved with the session, so a resumed agent
// keeps counting from where it was.
type Stats struct {
	Messages int `json:"mensagens"`
	// HistoryBytes is the memory the conversation holds; PeakHistoryBytes is
	// the most it ever held.
	HistoryBytes     int `json:"historico_bytes"`
	PeakHistoryBytes int `json:"pico_historico_bytes"`
	// PeakChildKB is the largest peak memory of a command the agent ran.
	PeakChildKB int64 `json:"pico_comando_kb"`
	// ContextTokens is the size of the last prompt sent.
	ContextTokens    int64 `json:"contexto_tokens"`
	Requests         int   `json:"pedidos"`
	ToolCalls        int   `json:"chamadas_ferramenta"`
	Compactions      int   `json:"compactacoes"`
	InputTokens      int64 `json:"tokens_entrada"`
	OutputTokens     int64 `json:"tokens_saida"`
	CacheReadTokens  int64 `json:"tokens_cache_lido"`
	CacheWriteTokens int64 `json:"tokens_cache_gravado"`
}

type Agent struct {
	set      Settings
	provider provider.Provider
	exec     *tool.Executor
	env      *tool.Env
	journal  Journal
	hooks    Hooks
	// notices returns what happened outside the turn (a thread that finished).
	notices func() []string
	recall  RecallFunc
	// delivered are the notes already in this conversation: each one arrives once.
	delivered map[string]bool

	mu      sync.Mutex
	history []provider.Message
	stats   Stats
	// unsent marks the user's last message while nothing answers it yet,
	// for TakeBack.
	unsent *unsent
	// carry are the notices of a message taken back: they go with the next one.
	carry []provider.Block
	// reasoningModel is the model that wrote the reasoning in the history.
	// The provider refuses to read it back to another model.
	reasoningModel string

	// inbox holds what the user wrote straight to this agent while it works:
	// it goes in at the next pause between tools. inboxMu is taken alone,
	// never with another lock held inside it.
	inboxMu sync.Mutex
	inbox   []string
}

type unsent struct {
	at        int
	delivered map[string]bool
}

type Deps struct {
	Provider provider.Provider
	Executor *tool.Executor
	Env      *tool.Env
	Journal  Journal
	Hooks    Hooks
	Notices  func() []string
	Recall   RecallFunc
}

// RecallFunc returns the memory notes related to a text, ready to attach to a
// message, and their names. Notes in skip stay out. No related note is "".
type RecallFunc func(ctx context.Context, text string, skip map[string]bool) (notes string, names []string)

func New(set Settings, deps Deps) *Agent {
	a := &Agent{
		set:      set,
		provider: deps.Provider,
		exec:     deps.Executor,
		env:      deps.Env,
		journal:  deps.Journal,
		hooks:    deps.Hooks,
		notices:  deps.Notices,
		recall:   deps.Recall,

		reasoningModel: set.Model,
	}
	if a.env != nil {
		a.env.ChildMem = a.recordChildMem
	}
	return a
}

func (a *Agent) ID() string { return a.set.ID }

// prefix identifies the system prompt and the tools of the agent.
func (a *Agent) prefix() string {
	data, err := json.Marshal(struct {
		System    string
		Tools     []provider.ToolSpec
		WebSearch *provider.WebSearch
	}{a.set.System, a.set.Tools, a.set.WebSearch})
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// Restore loads a saved history and the measures taken until then (nil for
// none). A tool call left without a result by a crash gets one saying so,
// which keeps the conversation valid.
func (a *Agent) Restore(history []provider.Message, stats *Stats) error {
	var (
		dangling []provider.Block
		trimmed  []provider.Message
	)
	a.locked(func() {
		if stats != nil {
			a.stats = *stats
		}
		a.history = append([]provider.Message(nil), history...)
		// A history saved before the picture rules may hold too many.
		if a.trimImagesLocked() {
			trimmed = append([]provider.Message(nil), a.history...)
		}
		a.refreshSizeLocked()
		if n := len(a.history); n > 0 && a.history[n-1].Role == provider.RoleAssistant {
			dangling = a.history[n-1].ToolUses()
		}
	})
	if trimmed != nil && a.journal != nil {
		if err := a.journal.Reset(trimmed); err != nil {
			return fmt.Errorf("agente %s: %w", a.set.ID, err)
		}
	}

	if len(dangling) == 0 {
		return nil
	}
	results := make([]provider.Block, 0, len(dangling))
	for _, use := range dangling {
		results = append(results, provider.ToolResult(use.ToolUseID,
			"o programa foi interrompido antes de esta ferramenta devolver o resultado. Confira o estado atual antes de repetir.", true))
	}
	return a.append(provider.Message{Role: provider.RoleUser, Blocks: results})
}

func (a *Agent) Stats() Stats {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.stats
}

func (a *Agent) recordChildMem(peakKB int64) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.stats.PeakChildKB = max(a.stats.PeakChildKB, peakKB)
}

// Run takes one input (the user's message, a task, a correction) and loops
// until the model answers without asking for tools. It returns that answer.
func (a *Agent) Run(ctx context.Context, input string) (string, error) {
	return a.RunWith(ctx, "", input)
}

// RunWith is Run with a header placed before the input (where the agent is
// working, the date). The memory is searched with the input alone, so the
// header does not blur the subject.
//
// A panic inside the turn ends only this turn, as a *safe.Panic error: the
// history is left ready for the next message and the other agents go on.
func (a *Agent) RunWith(ctx context.Context, header, input string) (answer string, err error) {
	defer func() {
		if _, broke := err.(*safe.Panic); broke {
			a.afterPanic()
		}
	}()
	defer safe.Recover("o agente "+a.set.ID, &err)
	return a.runWith(ctx, header, input)
}

// afterPanic answers the tool calls a broken turn left without a result, so
// the history stays valid for the API. Every lock of the agent is freed by a
// deferred unlock, so the panic cannot have left a.mu taken.
func (a *Agent) afterPanic() {
	var dangling []provider.Block
	a.locked(func() {
		if n := len(a.history); n > 0 && a.history[n-1].Role == provider.RoleAssistant {
			dangling = a.history[n-1].ToolUses()
		}
	})
	if len(dangling) == 0 {
		return
	}
	results := make([]provider.Block, 0, len(dangling))
	for _, use := range dangling {
		results = append(results, provider.ToolResult(use.ToolUseID,
			"o agente quebrou por dentro antes de esta ferramenta devolver o resultado. Confira o estado atual antes de repetir.", true))
	}
	if err := a.append(provider.Message{Role: provider.RoleUser, Blocks: results}); err != nil {
		a.notice("não consegui gravar o reparo da conversa: " + err.Error())
	}
}

func (a *Agent) runWith(ctx context.Context, header, input string) (string, error) {
	// Compacting before the new input keeps it out of the summary, and lets
	// the memory search below deliver again the notes that left with the history.
	if a.needsCompaction() {
		if err := a.compact(ctx, false); err != nil {
			a.notice("não consegui compactar o contexto: " + err.Error())
		}
	}
	var blocks []provider.Block
	if header != "" {
		blocks = append(blocks, provider.Block{Type: provider.BlockText, Text: header + "\n\n"})
	}
	blocks = append(blocks, provider.Block{Type: provider.BlockText, Text: input})
	mark := unsent{delivered: maps.Clone(a.delivered)}
	blocks = append(blocks, a.remember(ctx, input)...)
	a.locked(func() {
		mark.at = len(a.history)
		a.unsent = &mark
	})
	if err := a.appendUser(blocks); err != nil {
		return "", err
	}

	pauses, cuts := 0, 0
	var loops loopWatch
	for range a.set.MaxIterations {
		if err := ctx.Err(); err != nil {
			return "", fmt.Errorf("agente %s interrompido: %w", a.set.ID, err)
		}
		if a.needsCompaction() {
			if err := a.compact(ctx, true); err != nil {
				a.notice("não consegui compactar o contexto: " + err.Error())
			}
		}

		resp, err := a.complete(ctx)
		if err != nil {
			if ctx.Err() != nil {
				// Best effort: the cancellation is what the caller hears about.
				_ = a.append(provider.UserText(interruptedAnswer))
			}
			return "", fmt.Errorf("agente %s: %w", a.set.ID, err)
		}
		a.recordUsage(resp.Usage)
		if resp.Stop == provider.StopRefusal {
			return "", &RefusalError{Detail: resp.StopDetail}
		}
		if len(resp.Message.Blocks) > 0 {
			if err := a.append(resp.Message); err != nil {
				return "", err
			}
		}

		uses := resp.Message.ToolUses()
		switch {
		case resp.Stop == provider.StopPause:
			if pauses++; pauses > maxPauseResumes {
				return "", fmt.Errorf("agente %s: o provedor pausou a resposta %d vezes seguidas", a.set.ID, pauses)
			}
		case len(uses) > 0 && resp.Stop == provider.StopMaxTokens:
			// The call may be cut in the middle: running it would act on half an input.
			results := make([]provider.Block, 0, len(uses))
			for _, use := range uses {
				results = append(results, provider.ToolResult(use.ToolUseID,
					"a resposta bateu no limite de tokens antes de terminar esta chamada, e ela não rodou. Refaça em partes menores.", true))
			}
			if err := a.appendUser(results); err != nil {
				return "", err
			}
		case len(uses) > 0:
			results := a.runTools(ctx, uses)
			// The warnings go after the tool results, which must come first.
			results = append(results, loops.observe(uses)...)
			// What the user wrote to this agent while the tools ran.
			results = append(results, a.inboxBlocks()...)
			// The subject may have changed in the middle of the work, with no
			// new message: search the memory with what just happened.
			results = append(results, a.remember(ctx, roundSubject(uses, results))...)
			if ctx.Err() != nil {
				results = append(results, provider.Block{Type: provider.BlockText, Text: interruptedTools})
			}
			if err := a.appendUser(results); err != nil {
				return "", err
			}
		case resp.Stop == provider.StopMaxTokens:
			if cuts++; cuts > maxCutContinues {
				return resp.Message.Text(), nil
			}
			err := a.appendUser([]provider.Block{{Type: provider.BlockText,
				Text: "[sistema] A resposta bateu no limite de tokens e foi cortada. Continue exatamente de onde parou."}})
			if err != nil {
				return "", err
			}
		default:
			// A message that came while the answer was being written would be
			// lost if the turn ended here: the turn goes on with it.
			if direct := a.inboxBlocks(); len(direct) > 0 {
				if err := a.appendUser(direct); err != nil {
					return "", err
				}
				continue
			}
			return resp.Message.Text(), nil
		}
	}
	return "", fmt.Errorf("agente %s: %w (%d)", a.set.ID, ErrMaxIterations, a.set.MaxIterations)
}

// directPrefix opens a message the user wrote straight to a thread, so the
// thread does not take it for the host.
const directPrefix = "[sistema] Mensagem do usuário escrita direto para você, sem passar pelo host. Leve em conta a partir daqui:\n\n"

func directMessage(text string) string { return directPrefix + text }

// deliver leaves a message of the user for the agent, read at the next pause
// between tools or before the turn ends.
func (a *Agent) deliver(text string) {
	a.inboxMu.Lock()
	defer a.inboxMu.Unlock()
	a.inbox = append(a.inbox, text)
}

// takeInbox empties the inbox and returns what was in it.
func (a *Agent) takeInbox() []string {
	a.inboxMu.Lock()
	defer a.inboxMu.Unlock()
	out := a.inbox
	a.inbox = nil
	return out
}

// inboxBlocks empties the inbox into text blocks, one per message.
func (a *Agent) inboxBlocks() []provider.Block {
	var blocks []provider.Block
	for _, text := range a.takeInbox() {
		blocks = append(blocks, provider.Block{Type: provider.BlockText, Text: directMessage(text)})
	}
	return blocks
}

// joinDirect turns messages left in the inbox into one input.
func joinDirect(texts []string) string {
	parts := make([]string, len(texts))
	for i, text := range texts {
		parts[i] = directMessage(text)
	}
	return strings.Join(parts, "\n\n")
}

// remember searches the memory with a text and returns the related notes not
// yet delivered in this conversation, as a block to attach to a message.
func (a *Agent) remember(ctx context.Context, text string) []provider.Block {
	if a.recall == nil || strings.TrimSpace(text) == "" {
		return nil
	}
	notes, names := a.recall(ctx, text, a.delivered)
	if notes == "" {
		return nil
	}
	if a.delivered == nil {
		a.delivered = make(map[string]bool)
	}
	for _, name := range names {
		a.delivered[name] = true
	}
	if a.hooks.OnRecall != nil && len(names) > 0 {
		a.hooks.OnRecall(a.set.ID, append([]string(nil), names...))
	}
	return []provider.Block{{Type: provider.BlockText, Text: notes}}
}

const (
	subjectInputLen  = 300
	subjectErrorLen  = 500
	subjectMaxLength = 1500
)

// roundSubject describes one round of tools for the memory search: what was
// asked of each tool and what went wrong. Successful outputs stay out: a file
// that was read says little about what the agent is stuck on.
func roundSubject(uses, results []provider.Block) string {
	var b strings.Builder
	for i, use := range uses {
		fmt.Fprintf(&b, "%s %s\n", use.ToolName, clip(string(use.Input), subjectInputLen))
		if i < len(results) && results[i].IsError {
			fmt.Fprintf(&b, "%s\n", clip(results[i].Text, subjectErrorLen))
		}
	}
	return clip(b.String(), subjectMaxLength)
}

func clip(text string, limit int) string {
	if len(text) > limit {
		return strings.ToValidUTF8(text[:limit], "")
	}
	return text
}

// Model returns the model and the effort level of the agent's next request.
func (a *Agent) Model() (model, effort string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.set.Model, a.set.Effort
}

// SetModel changes the model, the effort level and the preamble (which names
// the model) from the next request on, even in the middle of a turn. With
// another model, the reasoning of the old one leaves the history then.
func (a *Agent) SetModel(model, effort, preamble string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.set.Model, a.set.Effort, a.set.Preamble = model, effort, preamble
}

// preamble is the text that opens the agent's first message and stays word
// for word through a compaction.
func (a *Agent) preamble() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.set.Preamble
}

// request builds the next request: the history, then the extra messages. The
// history, the model and the effort level are read together, so a switch of
// model in the middle of a turn never mixes them. The reasoning another model
// wrote leaves the history first, and the history on disk is rewritten.
func (a *Agent) request(extra ...provider.Message) (provider.Request, error) {
	var (
		req     provider.Request
		cleaned []provider.Message
	)
	a.locked(func() {
		cleaned = a.dropStaleReasoningLocked()
		messages := make([]provider.Message, 0, len(a.history)+len(extra))
		messages = append(append(messages, a.history...), extra...)
		req = provider.Request{
			Model:     a.set.Model,
			Effort:    a.set.Effort,
			MaxTokens: a.set.MaxTokens,
			System:    a.set.System,
			Tools:     a.set.Tools,
			WebSearch: a.set.WebSearch,
			Messages:  messages,
		}
	})
	if cleaned != nil && a.journal != nil {
		if err := a.journal.Reset(cleaned); err != nil {
			return provider.Request{}, fmt.Errorf("gravando o histórico sem o raciocínio do modelo anterior: %w", err)
		}
	}
	if a.hooks.OnText != nil {
		req.OnText = func(delta string) { a.hooks.OnText(a.set.ID, delta) }
	}
	if a.hooks.OnToolCall != nil {
		// The provider's own search shows up like any other tool call.
		req.OnWebSearch = func(input json.RawMessage) {
			a.hooks.OnToolCall(a.set.ID, tool.Call{Name: WebSearchTool, Input: input})
		}
	}
	return req, nil
}

// complete asks for the next answer. The provider's own searches end with
// it, so they get their result then.
func (a *Agent) complete(ctx context.Context) (*provider.Response, error) {
	req, err := a.request()
	if err != nil {
		return nil, err
	}
	var searches []tool.Call
	if show := req.OnWebSearch; show != nil && a.hooks.OnToolResult != nil {
		req.OnWebSearch = func(input json.RawMessage) {
			searches = append(searches, tool.Call{Name: WebSearchTool, Input: input})
			show(input)
		}
	}
	resp, err := a.provider.Complete(ctx, req)
	res := tool.Result{Content: "pesquisa feita pelo provedor"}
	if err != nil {
		res = tool.Result{Content: "a resposta não chegou: " + err.Error(), IsError: true}
	}
	for _, call := range searches {
		a.hooks.OnToolResult(a.set.ID, call, res)
	}
	return resp, err
}

// runTools executes the calls of one model answer and returns the results in
// the same order. Neighbouring read-only calls run at the same time; a call
// that changes something runs alone, in its turn.
func (a *Agent) runTools(ctx context.Context, uses []provider.Block) []provider.Block {
	results := make([]provider.Block, len(uses))
	run := func(i int) {
		use := uses[i]
		// Parallel calls run in goroutines of their own, where the recover of
		// RunWith does not reach: a panic here fails only this call.
		var broke error
		defer func() {
			if broke != nil {
				results[i] = provider.ToolResult(use.ToolUseID, broke.Error()+". Tente de outro jeito.", true)
			}
		}()
		defer safe.Recover("a chamada de "+use.ToolName, &broke)
		call := tool.Call{Name: use.ToolName, Input: use.Input}
		if a.hooks.OnToolCall != nil {
			a.hooks.OnToolCall(a.set.ID, call)
		}
		res := a.exec.Execute(ctx, a.env, a.set.Allowed, call)
		if len(res.Content) > maxToolResultLen {
			res.Content = strings.ToValidUTF8(res.Content[:maxToolResultLen], "") + "\n[resultado cortado: era grande demais]"
		}
		if res.Content == "" {
			res.Content = "(sem saída)"
		}
		if a.hooks.OnToolResult != nil {
			a.hooks.OnToolResult(a.set.ID, call, res)
		}
		results[i] = provider.ToolResult(use.ToolUseID, res.Content, res.IsError)
		results[i].Images = res.Images
	}

	for start := 0; start < len(uses); {
		end := start + 1
		if a.parallel(uses[start].ToolName) {
			for end < len(uses) && a.parallel(uses[end].ToolName) {
				end++
			}
		}
		if end-start == 1 {
			run(start)
		} else {
			var wg sync.WaitGroup
			for i := start; i < end; i++ {
				wg.Go(func() { run(i) })
			}
			wg.Wait()
		}
		start = end
	}

	a.locked(func() { a.stats.ToolCalls += len(uses) })
	return results
}

func (a *Agent) parallel(name string) bool {
	t, ok := a.exec.Registry.Get(name)
	return ok && t.Parallel
}

// appendUser adds a user message, with whatever happened outside the turn
// attached after its blocks.
func (a *Agent) appendUser(blocks []provider.Block) error {
	a.locked(func() {
		blocks = append(blocks, a.carry...)
		a.carry = nil
	})
	if a.notices != nil {
		for _, n := range a.notices() {
			blocks = append(blocks, provider.Block{Type: provider.BlockText, Text: noticePrefix + n})
		}
	}
	return a.append(provider.Message{Role: provider.RoleUser, Blocks: blocks})
}

const noticePrefix = "[aviso] "

// TakeBack removes the user's last message while nothing of the model answers
// it in the history, as if it had not been sent: the turn was stopped before
// the first word. The notices that went with it go with the next message, and
// the notes it brought may come again. Call it only between turns.
func (a *Agent) TakeBack() (bool, error) {
	var (
		mark *unsent
		kept []provider.Message
	)
	a.locked(func() {
		mark, a.unsent = a.unsent, nil
		if mark == nil || mark.at >= len(a.history) {
			mark = nil
			return
		}
		for _, msg := range a.history[mark.at:] {
			if msg.Role != provider.RoleUser {
				mark = nil
				return
			}
		}
		for _, msg := range a.history[mark.at:] {
			for _, b := range msg.Blocks {
				if b.Type == provider.BlockText && strings.HasPrefix(b.Text, noticePrefix) {
					a.carry = append(a.carry, b)
				}
			}
		}
		a.history = slices.Clip(a.history[:mark.at])
		a.refreshSizeLocked()
		kept = append([]provider.Message(nil), a.history...)
	})
	if mark == nil {
		return false, nil
	}
	a.delivered = mark.delivered
	if a.journal != nil {
		if err := a.journal.Reset(kept); err != nil {
			return true, fmt.Errorf("agente %s: %w", a.set.ID, err)
		}
	}
	return true, nil
}

func (a *Agent) append(msg provider.Message) error {
	var trimmed []provider.Message
	a.locked(func() {
		a.history = append(a.history, msg)
		// New pictures may replace old ones or pass the limit.
		if hasImages(msg) && a.trimImagesLocked() {
			trimmed = append([]provider.Message(nil), a.history...)
		}
		a.refreshSizeLocked()
	})
	if a.journal == nil {
		return nil
	}
	// When older messages changed, the history on disk is rewritten whole.
	var err error
	if trimmed != nil {
		err = a.journal.Reset(trimmed)
	} else {
		err = a.journal.Append(msg)
	}
	if err != nil {
		return fmt.Errorf("agente %s: %w", a.set.ID, err)
	}
	return nil
}

func (a *Agent) snapshot() []provider.Message {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]provider.Message(nil), a.history...)
}

// locked runs fn with a.mu held. The unlock is deferred, so a panic in fn
// still frees the lock and the agent can answer again.
func (a *Agent) locked(fn func()) {
	a.mu.Lock()
	defer a.mu.Unlock()
	fn()
}

func (a *Agent) refreshSizeLocked() {
	size := 0
	for _, m := range a.history {
		size += m.Size()
	}
	a.stats.Messages = len(a.history)
	a.stats.HistoryBytes = size
	a.stats.PeakHistoryBytes = max(a.stats.PeakHistoryBytes, size)
}

func (a *Agent) recordUsage(u provider.Usage) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.stats.Requests++
	a.stats.ContextTokens = u.ContextTokens() + u.OutputTokens
	a.stats.InputTokens += u.InputTokens
	a.stats.OutputTokens += u.OutputTokens
	a.stats.CacheReadTokens += u.CacheReadTokens
	a.stats.CacheWriteTokens += u.CacheWriteTokens
}

func (a *Agent) notice(text string) {
	if a.hooks.OnNotice != nil {
		a.hooks.OnNotice(a.set.ID, text)
	}
}
