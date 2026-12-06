package tui

import (
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/MatheusGustav/mister/internal/agent"
	"github.com/MatheusGustav/mister/internal/permission"
)

const twice = 2 * time.Second

// permGuard is how long a new permission card ignores Enter: a key meant for
// what was on the screen must not approve what just showed up.
const permGuard = 600 * time.Millisecond

// key handles a key press. The Esc rule: it acts on what is in front. An
// open card, drawer or screen closes; with nothing open and work running,
// the work stops. Never both on one press.
func (m *Model) key(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	k := msg.String()

	// With the focus on the tabs, the arrows, Enter and Esc are theirs.
	if m.tabs {
		if done, cmd := m.tabsKey(k); done {
			return m, cmd
		}
	}

	// The permission card is in front of everything else.
	if m.perm != nil {
		switch {
		case k == "esc":
			m.answerPerm(false)
			return m, nil
		case k == "enter" && m.ed.Empty() && !(m.screen == scrMemoria && !m.mem.search.Empty()):
			if time.Since(m.perm.shown) >= permGuard {
				m.answerPerm(true)
			}
			return m, nil
		case k == "ctrl+o":
			m.perm.expanded = !m.perm.expanded
			m.perm.scroll = 0
			return m, nil
		case m.perm.expanded && k == "up":
			m.perm.scroll = max(m.perm.scroll-1, 0)
			return m, nil
		case m.perm.expanded && k == "down":
			m.perm.scroll++
			return m, nil
		}
	}

	// The question card too, the same way.
	if m.quest != nil && m.questKey(msg) {
		return m, nil
	}

	switch k {
	case "ctrl+c":
		if time.Since(m.ctrlCAt) < twice {
			return m, m.quit()
		}
		m.ctrlCAt = time.Now()
		m.ed.Reset()
		m.drawer.close()
		m.setFlash("ctrl+c de novo sai", twice)
		return m, nil
	case "ctrl+d":
		if m.ed.Empty() {
			return m, m.quit()
		}
	case "ctrl+l":
		return m, tea.ClearScreen
	case "ctrl+v":
		return m, m.pasteText()
	case "shift+tab":
		if m.opts.Gate != nil {
			mode := m.opts.Gate.Toggle()
			m.setFlash("modo "+mode.String(), twice)
		}
		return m, nil
	case "ctrl+o":
		if m.screen == scrConversa || m.screen == scrThread {
			m.expanded = !m.expanded
			return m, nil
		}
	}
	if n, ok := altNumber(k); ok {
		m.openThreadNumber(n)
		return m, nil
	}

	if m.drawer.open {
		if done, cmd := m.drawerKey(k); done {
			return m, cmd
		}
	}

	switch m.screen {
	case scrThread:
		if done, cmd := m.threadKey(k); done {
			return m, cmd
		}
	case scrMemoria:
		if done, cmd := m.memoryKey(msg); done {
			return m, cmd
		}
	case scrAjuda:
		if k == "esc" || (k == "?" && m.ed.Empty()) {
			m.screen = scrConversa
			return m, nil
		}
	}

	if k == "esc" {
		m.escape()
		return m, nil
	}
	return m, m.fieldKey(msg)
}

// escape is Esc with nothing open in front.
func (m *Model) escape() {
	now := time.Now()
	running := m.runningThreads()
	switch {
	case m.working:
		m.takeBack = !m.answered
		m.stopHost()
		m.escAt = now
		if running > 0 {
			m.setFlash(fmt.Sprintf("esc de novo para parar as %d threads", running), twice)
		}
	case running > 0 && now.Sub(m.escAt) < twice:
		n := m.opts.Runtime.StopThreads()
		m.escAt = time.Time{}
		m.setFlash(fmt.Sprintf("%d threads paradas", n), twice)
	case running > 0:
		m.escAt = now
		m.setFlash(fmt.Sprintf("esc de novo para parar as %d threads", running), twice)
	case m.ed.Empty() && now.Sub(m.escAt) < time.Second && m.lastSent != "":
		m.ed.Set(m.lastSent)
		m.escAt = time.Time{}
	default:
		m.escAt = now
	}
}

func (m *Model) runningThreads() int {
	n := 0
	for _, t := range m.threads {
		if t.Status == agent.StatusRunning || t.Status == agent.StatusWaiting {
			n++
		}
	}
	return n
}

func altNumber(k string) (int, bool) {
	rest, ok := strings.CutPrefix(k, "alt+")
	if !ok || len(rest) != 1 || rest[0] < '0' || rest[0] > '9' {
		return 0, false
	}
	n := int(rest[0] - '0')
	if n == 0 {
		n = 10
	}
	return n, true
}

// fieldKey edits the field.
func (m *Model) fieldKey(msg tea.KeyPressMsg) tea.Cmd {
	k := msg.String()
	ed := m.ed
	if ed.searching && k != "ctrl+r" {
		ed.SearchEnd()
	}
	if (k == "backspace" || k == "delete") && m.cutSelection() {
		return nil
	}
	switch k {
	case "enter":
		v := ed.Value()
		if strings.HasSuffix(v, "\\") && ed.atLastLine() && ed.col == len(ed.lines[ed.row]) {
			ed.Key("backspace")
			ed.Insert("\n")
			return nil
		}
		return m.send()
	case "shift+enter", "ctrl+j", "alt+enter":
		ed.Insert("\n")
		return nil
	case "up":
		// On the first line, ↑ leaves the field for the tabs of the threads.
		if ed.atFirstLine() {
			m.enterTabs()
			return nil
		}
		ed.Key(k)
		m.drawer.sync(m)
		return nil
	case "down":
		if !ed.atLastLine() {
			ed.Key(k)
			m.drawer.sync(m)
		}
		return nil
	case "ctrl+r":
		if !ed.Search() {
			m.setFlash("nada no histórico com isso", twice)
		}
		return nil
	case "pgup":
		m.scroll += max(m.h/2, 1)
		return nil
	case "pgdown":
		m.scroll = max(m.scroll-max(m.h/2, 1), 0)
		return nil
	case "ctrl+end":
		m.scroll = 0
		return nil
	case "end":
		if ed.Empty() {
			m.scroll = 0
			return nil
		}
	case "?":
		if ed.Empty() {
			m.screen = scrAjuda
			return nil
		}
	case "tab":
		return nil
	}
	if ed.Key(k) {
		m.drawer.sync(m)
		return nil
	}
	if msg.Text != "" {
		ed.Insert(msg.Text)
		m.drawer.sync(m)
	} else if k == "space" {
		ed.Insert(" ")
		m.drawer.sync(m)
	}
	return nil
}

// Permission card.

type permCard struct {
	req   permission.Request
	reply chan bool
	at    time.Time
	// shown is when the card came to the front.
	shown    time.Time
	expanded bool
	// scroll is the first row of the command shown when it is open.
	scroll   int
	answered bool
	// seq is the order the card came in, among permissions and questions.
	seq int
}

func (c *permCard) answer(ok bool) {
	if c.answered {
		return
	}
	c.answered = true
	select {
	case c.reply <- ok:
	default:
	}
}

func (m *Model) answerPerm(ok bool) {
	m.perm.answer(ok)
	if ok {
		m.setFlash(gDone+" aprovado", twice)
	} else {
		m.setFlash(gFail+" negado", twice)
	}
	m.nextCard()
}

// nextCard puts in front the card that came first among those waiting,
// permission or question.
func (m *Model) nextCard() {
	m.perm, m.quest = nil, nil
	switch {
	case len(m.perms) > 0 && (len(m.quests) == 0 || m.perms[0].seq < m.quests[0].seq):
		m.perm, m.perms = m.perms[0], m.perms[1:]
		m.perm.shown = time.Now()
	case len(m.quests) > 0:
		m.quest, m.quests = m.quests[0], m.quests[1:]
		m.quest.shown = time.Now()
	}
}

// nextIsQuestion says the card after the one in front is a question.
func (m *Model) nextIsQuestion() bool {
	return len(m.quests) > 0 && (len(m.perms) == 0 || m.quests[0].seq < m.perms[0].seq)
}

// dropPerm takes away a card whose agent stopped waiting.
func (m *Model) dropPerm(reply chan bool) {
	if m.perm != nil && m.perm.reply == reply {
		m.perm.answered = true
		m.nextCard()
		return
	}
	for i, c := range m.perms {
		if c.reply == reply {
			m.perms = append(m.perms[:i], m.perms[i+1:]...)
			return
		}
	}
}

// Question card (perguntar_usuario).

type questCard struct {
	q     agent.Question
	reply chan agent.Answer
	at    time.Time
	// shown is when the card came to the front.
	shown time.Time
	seq   int
	// sel is the option under the cursor; len(q.Options) is "Outra resposta".
	sel int
	// marked are the options checked with Space, when q.Multi.
	marked   []bool
	answered bool
}

func (c *questCard) answer(a agent.Answer) {
	if c.answered {
		return
	}
	c.answered = true
	select {
	case c.reply <- a:
	default:
	}
}

// chosen are the options checked, in order.
func (c *questCard) chosen() []int {
	var out []int
	for i, on := range c.marked {
		if on {
			out = append(out, i)
		}
	}
	return out
}

func (m *Model) answerQuest(a agent.Answer) {
	m.quest.answer(a)
	if a.Dismissed {
		m.setFlash(gFail+" pergunta dispensada", twice)
	} else {
		m.setFlash(gDone+" respondido", twice)
	}
	m.nextCard()
}

// questTyped is the answer written in the field while the question card is
// open. On the memory screen the keys go to its search, not to the field.
func (m *Model) questTyped() string {
	if m.screen == scrMemoria {
		return ""
	}
	return strings.TrimSpace(m.ed.Value())
}

// questKey handles a key with the question card in front and says if it was
// the card's. Esc dismisses; ↑↓ choose; Enter answers; Space checks an option
// when many can be chosen; a number picks its option. Any other key goes on
// to the field, and what is written there is the "other answer".
func (m *Model) questKey(msg tea.KeyPressMsg) bool {
	c := m.quest
	k := msg.String()
	n := len(c.q.Options)
	inMem := m.screen == scrMemoria
	// busy: the memory screen is using the keys (its search or a note being
	// edited), so only Esc is the card's.
	busy := inMem && (m.mem.editing || !m.mem.search.Empty())
	free := !busy && (inMem || m.ed.Empty())
	typed := m.questTyped()
	ready := time.Since(c.shown) >= permGuard

	switch {
	case k == "esc":
		m.answerQuest(agent.Answer{Dismissed: true})
		return true
	case busy:
		return false
	case k == "enter":
		if !ready {
			return true
		}
		switch {
		case typed != "":
			a := agent.Answer{Text: typed}
			if c.q.Multi {
				a.Chosen = c.chosen()
			}
			m.ed.Reset()
			m.drawer.close()
			m.answerQuest(a)
		case c.q.Multi && len(c.chosen()) == 0:
			m.setFlash("marque as opções com espaço, ou escreva a resposta", twice)
		case c.q.Multi:
			m.answerQuest(agent.Answer{Chosen: c.chosen()})
		case c.sel >= n:
			m.setFlash("escreva a resposta no campo", twice)
		default:
			m.answerQuest(agent.Answer{Chosen: []int{c.sel}})
		}
		return true
	case !free:
		// With text in the field the arrows move in it, but ↑ does not leave
		// it for the tabs while the card waits.
		return k == "up" && m.ed.atFirstLine()
	case k == "up":
		c.sel = max(c.sel-1, 0)
		return true
	case k == "down":
		c.sel = min(c.sel+1, n)
		return true
	case k == "space":
		switch {
		case !c.q.Multi:
		case c.sel < n:
			c.marked[c.sel] = !c.marked[c.sel]
		default:
			m.setFlash("escreva a resposta no campo", twice)
		}
		return true
	}
	if len(k) == 1 && k[0] >= '1' && k[0] <= '9' {
		d := int(k[0] - '0')
		switch {
		case d > n+1:
			return false
		case d == n+1:
			c.sel = n
		case c.q.Multi:
			c.sel = d - 1
			c.marked[d-1] = !c.marked[d-1]
		case ready:
			c.sel = d - 1
			m.answerQuest(agent.Answer{Chosen: []int{d - 1}})
		default:
			c.sel = d - 1
		}
		return true
	}
	return false
}

// dropQuest takes away a question whose agent stopped waiting.
func (m *Model) dropQuest(reply chan agent.Answer) {
	if m.quest != nil && m.quest.reply == reply {
		m.quest.answered = true
		m.nextCard()
		return
	}
	for i, c := range m.quests {
		if c.reply == reply {
			m.quests = append(m.quests[:i], m.quests[i+1:]...)
			return
		}
	}
}
