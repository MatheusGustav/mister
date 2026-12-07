package tui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/MatheusGustav/mister/internal/agent"
	"github.com/MatheusGustav/mister/internal/config"
	"github.com/MatheusGustav/mister/internal/memory"
	"github.com/MatheusGustav/mister/internal/permission"
	"github.com/MatheusGustav/mister/internal/provider"
	"github.com/MatheusGustav/mister/internal/tool"
)

// Options are what the interface needs from the chat.
type Options struct {
	Runtime *agent.Runtime
	Memory  *memory.Store
	Gate    *permission.Gate
	Bridge  *Bridge
	// Project is the folder of the session; SessionID names it.
	Project   string
	SessionID string
	// Resumed says the session came back from disk.
	Resumed bool
	// Banner draws the art of the start screen in cols×rows, one string per
	// row, colored with foreground codes only.
	Banner func(cols, rows int) []string
	// Roles are the names of the roles there are, for /papel.
	Roles []string
	// Sessions lists the saved sessions of the project, newest first.
	Sessions func() ([]agent.SessionMeta, error)
	// Home holds config.json, which /config shows and writes.
	Home config.Home
}

// Result says what the chat does after the interface closes.
type Result struct {
	// Action is "" to leave, "limpar" for a new session, "retomar" to open
	// Session.
	Action  string
	Session string
}

type screen int

const (
	scrConversa screen = iota
	scrThread
	scrMemoria
	scrAjuda
)

// Model is the whole interface.
type Model struct {
	opts   Options
	ctx    context.Context
	result Result

	w, h int
	tick int

	ed     *editor
	screen screen
	// started turns off the start screen: the first message was sent.
	started bool

	convs map[string]*conversation

	// The host's turn.
	working    bool
	turnStart  time.Time
	cancelTurn context.CancelFunc
	// sent is the user's message of the turn and sentNotes the ! outputs that
	// went with it. answered turns on with the first word of the answer;
	// before it, Esc takes the message back to the field.
	sent      *entry
	sentNotes []string
	answered  bool
	takeBack  bool

	// scroll is how many rows the conversation is scrolled up from its end.
	scroll   int
	expanded bool

	drawer drawer

	// threadID is the thread on the screen in scrThread.
	threadID string
	// tabs says the focus is on the tabs above the field, not on the field;
	// tabSel is the chosen tab: 0 is the host, i+1 the thread m.threads[i].
	tabs   bool
	tabSel int

	mem memScreen

	// One card at a time in front: a permission or a question, in the order
	// they came (cardSeq numbers them); the rest wait in perms and quests.
	perm    *permCard
	perms   []*permCard
	quest   *questCard
	quests  []*questCard
	cardSeq int

	flash      string
	flashUntil time.Time
	escAt      time.Time
	ctrlCAt    time.Time

	threads []agent.ThreadInfo
	// listThreads reads the threads of the runtime; tests swap it.
	listThreads func() []agent.ThreadInfo

	// shellNotes are the ! commands run since the last message, handed to
	// the host with the next one.
	shellNotes []string
	lastSent   string
	quitting   bool

	// Read on the tick, not on every frame: they cost a pause of the
	// runtime, a read of every note and of every session file.
	memUsed, memLimit uint64
	noteCount         int
	recent            []agent.SessionMeta

	// models is the last list of models of /modelo: /esforco reads the
	// levels of the host's model in it.
	models []provider.ModelInfo

	bannerCols int
	bannerArt  []string

	// sel is what the mouse picked; frame is the last screen drawn, without
	// the selection, and fieldAt is where the field's text was on it.
	sel     selection
	frame   []string
	fieldAt fieldPlace
	// copied is the last text copied, for Ctrl+V when the system clipboard
	// is out of reach. copyText and pasteText reach it; tests swap them.
	copied    string
	copyText  func(string) tea.Cmd
	pasteText func() tea.Cmd
}

func newModel(ctx context.Context, opts Options) *Model {
	m := &Model{
		opts:  opts,
		ctx:   ctx,
		ed:    newEditor(),
		convs: map[string]*conversation{},
	}
	m.started = opts.Resumed
	m.mem.search = newEditor()
	m.copyText, m.pasteText = m.systemCopy, m.systemPaste
	if opts.Runtime != nil {
		m.listThreads = opts.Runtime.Threads
	}
	m.refreshThreads()
	m.memUsed, m.memLimit = memoryUse()
	if opts.Sessions != nil {
		if sessions, err := opts.Sessions(); err == nil {
			for _, s := range sessions {
				if s.ID != opts.SessionID && len(m.recent) < 3 {
					m.recent = append(m.recent, s)
				}
			}
		}
	}
	return m
}

func (m *Model) conv(id string) *conversation {
	c, ok := m.convs[id]
	if !ok {
		c = &conversation{}
		m.convs[id] = c
	}
	return c
}

func (m *Model) Init() tea.Cmd {
	return tea.Batch(tickCmd(), tea.RequestWindowSize, m.listNotes())
}

func tickCmd() tea.Cmd {
	return tea.Tick(500*time.Millisecond, func(t time.Time) tea.Msg { return tickMsg(t) })
}

func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.w, m.h = msg.Width, msg.Height
		m.sel = selection{}
		return m, nil
	case tickMsg:
		m.tick++
		if m.tick%2 == 0 {
			m.refreshThreads()
			m.memUsed, m.memLimit = memoryUse()
		}
		return m, tickCmd()
	case tea.KeyPressMsg:
		model, cmd := m.key(msg)
		m.dropEdit()
		m.sel = selection{}
		return model, cmd
	case tea.PasteMsg:
		m.sel = selection{}
		m.paste(msg.Content)
		return m, nil
	case tea.MouseMsg:
		return m, m.mouse(msg)
	case textMsg:
		if msg.agent == agent.HostID && msg.delta != "" {
			m.answered = true
		}
		m.conv(msg.agent).text(m.who(msg.agent), plainText(msg.delta))
		return m, nil
	case toolCallMsg:
		if msg.agent == agent.HostID {
			m.answered = true
		}
		m.conv(msg.agent).toolCall(msg.call, msg.at, m.rootOf(msg.agent))
		return m, nil
	case toolResultMsg:
		run := m.conv(msg.agent).toolResult(msg.call, msg.res, msg.at)
		if run != nil && run.name == "anotar_memoria" && run.state == toolOK {
			in := run.in()
			m.conv(msg.agent).add(&entry{kind: eSaved, at: msg.at, text: in.Titulo + ": " + in.Conteudo})
		}
		if run != nil && run.name == "delegar" && run.state == toolOK {
			m.refreshThreads()
		}
		return m, nil
	case noticeMsg:
		m.notice(msg.agent, msg.text)
		return m, nil
	case recallMsg:
		if m.mem.used == nil {
			m.mem.used = map[string]bool{}
		}
		for _, n := range msg.names {
			m.mem.used[n] = true
		}
		return m, m.recall(msg.agent, msg.names)
	case recalledMsg:
		msg.entry.notes = msg.notes
		msg.entry.touch()
		return m, nil
	case rememberedMsg:
		return m, m.remembered(msg)
	case memListMsg:
		m.notesListed(msg)
		return m, nil
	case noteChangedMsg:
		return m, m.noteChanged(msg)
	case permAskMsg:
		m.cardSeq++
		card := &permCard{req: msg.req, reply: msg.reply, at: time.Now(), shown: time.Now(), seq: m.cardSeq}
		if m.perm == nil && m.quest == nil {
			m.perm = card
		} else {
			m.perms = append(m.perms, card)
		}
		return m, nil
	case permGoneMsg:
		m.dropPerm(msg.reply)
		return m, nil
	case askMsg:
		m.cardSeq++
		card := &questCard{q: msg.q, reply: msg.reply, at: time.Now(), shown: time.Now(), seq: m.cardSeq, marked: make([]bool, len(msg.q.Options))}
		if m.perm == nil && m.quest == nil {
			m.quest = card
		} else {
			m.quests = append(m.quests, card)
		}
		return m, nil
	case askGoneMsg:
		m.dropQuest(msg.reply)
		return m, nil
	case turnDoneMsg:
		m.endTurn(msg.err)
		return m, nil
	case shellDoneMsg:
		m.shellDone(msg)
		return m, nil
	case memSearchMsg:
		m.memSearched(msg)
		return m, nil
	case toldMsg:
		m.told(msg)
		return m, nil
	case modelsMsg:
		m.modelsListed(msg)
		return m, nil
	}
	return m, nil
}

// dropEdit ends the edit of a note when its screen is left: the note's text
// in the field would otherwise go to the host, or over the note, later.
func (m *Model) dropEdit() {
	if m.mem.editing && m.screen != scrMemoria {
		m.mem.editing, m.mem.editName = false, ""
		m.ed.Reset()
	}
}

// who labels the answers of an agent.
func (m *Model) who(id string) string {
	if id == agent.HostID {
		return "mister"
	}
	for _, t := range m.threads {
		if t.ID == id {
			return fmt.Sprintf("thread %d", t.Number)
		}
	}
	return id
}

func (m *Model) rootOf(id string) string {
	if id == agent.HostID {
		return m.opts.Project
	}
	for _, t := range m.threads {
		if t.ID == id {
			return t.Root
		}
	}
	return m.opts.Project
}

func (m *Model) refreshThreads() {
	if m.listThreads == nil {
		return
	}
	m.threads = m.listThreads()
	for _, t := range m.threads {
		c := m.conv(t.ID)
		if len(c.entries) == 0 && t.Task != "" {
			c.add(&entry{kind: eTask, at: t.Since, text: t.Task})
		}
	}
	m.tabSel = min(m.tabSel, len(m.threads))
	if len(m.threads) == 0 {
		m.tabs = false
	}
}

func (m *Model) setFlash(text string, d time.Duration) {
	m.flash = text
	m.flashUntil = time.Now().Add(d)
}

// info writes a notice of the interface in the host's conversation.
func (m *Model) info(text string) {
	m.started = true
	m.screen = scrConversa
	m.conv(agent.HostID).add(&entry{kind: eNotice, at: time.Now(), text: text})
}

// notice handles what the agents report: a thread that ends, a question.
func (m *Model) notice(id, text string) {
	if id != agent.HostID && strings.Contains(text, "pergunta ao host") {
		m.refreshThreads()
		m.setFlash(gMemory+" "+id+" parou com uma pergunta ao host", 5*time.Second)
		return
	}
	if id != agent.HostID && strings.HasPrefix(text, "thread ") {
		m.refreshThreads()
		n := 0
		for _, t := range m.threads {
			if t.ID == id {
				n = t.Number
			}
		}
		status := strings.TrimPrefix(text, "thread ")
		glyph := gDone
		switch status {
		case agent.StatusFailed:
			glyph = gFail
		case agent.StatusInterrupted:
			glyph = gFail
		}
		if !(m.screen == scrThread && m.threadID == id) {
			hint := ""
			if n >= 1 && n <= 10 {
				hint = fmt.Sprintf(" · alt+%d abre", n%10)
			}
			m.setFlash(fmt.Sprintf("%s %s %s%s", glyph, id, status, hint), 5*time.Second)
		}
		m.conv(id).endText()
		return
	}
	m.conv(id).add(&entry{kind: eNotice, at: time.Now(), text: text})
}

// recall puts the memory lines in the conversation. The notes are read away
// from the interface's loop: the memory keeps its lock while it embeds.
func (m *Model) recall(id string, names []string) tea.Cmd {
	store := m.opts.Memory
	if store == nil || len(names) == 0 {
		return nil
	}
	e := &entry{kind: eRecall, at: time.Now()}
	m.conv(id).add(e)
	return func() tea.Msg {
		var notes []recallNote
		for _, name := range names {
			body, err := store.Read(name)
			if err != nil {
				notes = append(notes, recallNote{text: name, isPast: true})
				continue
			}
			meta, _ := store.Meta(name)
			notes = append(notes, recallNote{text: firstFact(body), written: meta.Created})
		}
		return recalledMsg{entry: e, notes: notes}
	}
}

// firstFact is the first line of a note that is not its title.
func firstFact(body string) string {
	for _, l := range strings.Split(body, "\n") {
		l = strings.TrimSpace(l)
		if l == "" || strings.HasPrefix(l, "# ") {
			continue
		}
		return strings.TrimLeft(l, "-*• ")
	}
	return strings.TrimPrefix(strings.SplitN(body, "\n", 2)[0], "# ")
}

// send hands the field's text to the host, or to the open thread, or runs
// what it asks for.
func (m *Model) send() tea.Cmd {
	text := strings.TrimSpace(m.ed.Value())
	if text == "" {
		return nil
	}
	m.ed.Remember(m.ed.Value())
	m.ed.Reset()
	m.drawer.close()
	switch {
	case strings.HasPrefix(text, "/"):
		return m.command(text)
	case strings.HasPrefix(text, "#"):
		return m.remember(strings.TrimSpace(strings.TrimPrefix(text, "#")))
	case strings.HasPrefix(text, "!"):
		return m.shell(strings.TrimSpace(strings.TrimPrefix(text, "!")))
	case m.screen == scrThread:
		return m.tell(m.threadID, text)
	}
	return m.ask(text)
}

// ask starts a turn of the host.
func (m *Model) ask(text string) tea.Cmd {
	if m.working {
		m.setFlash("o Mister ainda está trabalhando; esc para parar", 3*time.Second)
		m.ed.Set(text)
		return nil
	}
	m.started = true
	m.screen = scrConversa
	m.scroll = 0
	m.lastSent = text
	host := m.conv(agent.HostID)
	m.sent = host.add(&entry{kind: eUser, at: time.Now(), text: text})
	m.sentNotes = m.shellNotes
	m.answered, m.takeBack = false, false
	input := text
	if len(m.shellNotes) > 0 {
		input = strings.Join(m.shellNotes, "\n\n") + "\n\n" + text
		m.shellNotes = nil
	}
	ctx, cancel := context.WithCancel(m.ctx)
	m.working, m.turnStart, m.cancelTurn = true, time.Now(), cancel
	rt := m.opts.Runtime
	return func() tea.Msg {
		_, err := rt.Send(ctx, input)
		return turnDoneMsg{err: err}
	}
}

func (m *Model) endTurn(err error) {
	host := m.conv(agent.HostID)
	host.endText()
	host.stopRunning()
	if m.cancelTurn != nil {
		m.cancelTurn()
	}
	m.working, m.cancelTurn = false, nil
	// The first word may have come between the Esc and the end of the turn.
	takeBack := m.takeBack && !m.answered
	m.takeBack = false
	switch {
	case err == nil:
	case errors.Is(err, context.Canceled) && takeBack && m.giveBack():
	case errors.Is(err, context.Canceled):
		host.add(&entry{kind: eNotice, at: time.Now(), text: "interrompido"})
	default:
		host.add(&entry{kind: eError, at: time.Now(), text: "erro: " + err.Error()})
	}
}

// giveBack takes the message of a turn stopped before the answer out of the
// conversation and puts it back in the field, above what was written since.
func (m *Model) giveBack() bool {
	ok, err := m.opts.Runtime.TakeBack()
	host := m.conv(agent.HostID)
	if err != nil {
		defer host.add(&entry{kind: eError, at: time.Now(), text: "erro: " + err.Error()})
	}
	if !ok {
		return false
	}
	for i, e := range host.entries {
		if e == m.sent {
			host.entries = host.entries[:i]
			break
		}
	}
	if len(host.entries) == 0 {
		m.started = m.opts.Resumed
	}
	text := m.lastSent
	if !m.ed.Empty() {
		text += "\n" + m.ed.Value()
	}
	m.ed.Set(text)
	m.shellNotes = append(m.sentNotes, m.shellNotes...)
	m.sent, m.sentNotes = nil, nil
	return true
}

// stopHost cancels the host's turn.
func (m *Model) stopHost() {
	if m.cancelTurn != nil {
		m.cancelTurn()
	}
}

// remember writes a note the user dictated with # or /lembrar.
func (m *Model) remember(text string) tea.Cmd {
	if text == "" {
		m.setFlash("escreva o que lembrar depois do #", 3*time.Second)
		return nil
	}
	store := m.opts.Memory
	if store == nil {
		m.setFlash("a memória não está disponível", 3*time.Second)
		return nil
	}
	title := noteTitleFrom(text)
	return func() tea.Msg {
		name, err := store.WriteAs(title, text, memory.AuthorUser)
		return rememberedMsg{text: text, name: name, err: err}
	}
}

func (m *Model) remembered(msg rememberedMsg) tea.Cmd {
	if msg.err != nil {
		m.conv(agent.HostID).add(&entry{kind: eError, at: time.Now(), text: "não gravei: " + msg.err.Error()})
		return nil
	}
	m.conv(agent.HostID).add(&entry{kind: eSaved, at: time.Now(), text: msg.text})
	m.setFlash(gSaved+" gravado na nota "+msg.name, 3*time.Second)
	return m.listNotes()
}

// noteTitleFrom makes a title of the first words of a fact.
func noteTitleFrom(text string) string {
	words := strings.Fields(strings.SplitN(text, "\n", 2)[0])
	if len(words) > 6 {
		words = words[:6]
	}
	return strings.Trim(strings.Join(words, " "), ".,;:!?")
}

// shell runs a ! command in the project, as the user, without asking.
func (m *Model) shell(command string) tea.Cmd {
	if command == "" {
		return nil
	}
	m.started = true
	m.screen = scrConversa
	host := m.conv(agent.HostID)
	host.add(&entry{kind: eUser, at: time.Now(), text: "! " + command})
	dir := m.opts.Project
	ctx := m.ctx
	return func() tea.Msg {
		start := time.Now()
		res := tool.RunShell(ctx, dir, command)
		return shellDoneMsg{command: command, res: res, took: time.Since(start)}
	}
}

func (m *Model) shellDone(msg shellDoneMsg) {
	host := m.conv(agent.HostID)
	run := &toolRun{name: "rodar_comando", started: time.Now().Add(-msg.took), took: msg.took}
	run.input = []byte(fmt.Sprintf(`{"comando":%q}`, msg.command))
	run.result = plainText(msg.res.Content)
	run.state = toolOK
	if msg.res.IsError {
		run.state = toolFailed
	}
	host.add(&entry{kind: eTools, at: time.Now(), tools: []*toolRun{run}})
	out := strings.TrimSpace(msg.res.Content)
	if len(out) > 4000 {
		out = "…" + strings.ToValidUTF8(out[len(out)-4000:], "")
	}
	m.shellNotes = append(m.shellNotes, fmt.Sprintf("[o usuário rodou no terminal: %s]\n%s", msg.command, out))
}

// paste puts pasted text in the field that has the focus.
func (m *Model) paste(text string) {
	if m.screen == scrMemoria && !m.mem.editing {
		m.mem.search.Insert(strings.ReplaceAll(text, "\n", " "))
		m.mem.refresh(m)
		return
	}
	m.ed.Insert(text)
	m.drawer.sync(m)
}

// quit leaves the interface.
func (m *Model) quit() tea.Cmd {
	m.quitting = true
	m.stopHost()
	for _, c := range append([]*permCard{m.perm}, m.perms...) {
		if c != nil {
			c.answer(false)
		}
	}
	m.perm, m.perms = nil, nil
	for _, c := range append([]*questCard{m.quest}, m.quests...) {
		if c != nil {
			c.answer(agent.Answer{Dismissed: true})
		}
	}
	m.quest, m.quests = nil, nil
	return tea.Quit
}

// homeShort writes a folder with ~ for the home.
func homeShort(dir string) string {
	if home, err := os.UserHomeDir(); err == nil {
		if rel, err := filepath.Rel(home, dir); err == nil && !strings.HasPrefix(rel, "..") {
			if rel == "." {
				return "~"
			}
			return "~/" + rel
		}
	}
	return dir
}

// memoryUse is what the process holds and its ceiling.
func memoryUse() (used, limit uint64) {
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	used = ms.HeapInuse + ms.StackInuse
	if l := debug.SetMemoryLimit(-1); l > 0 && l < 1<<62 {
		limit = uint64(l)
	}
	return used, limit
}
