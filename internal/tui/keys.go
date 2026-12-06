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

	// The permission card is in front of everything.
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
	case "ctrl+t":
		if m.screen == scrMosaico {
			m.screen = scrConversa
		} else {
			m.openMosaic()
		}
		return m, nil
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
	case scrMosaico:
		if done, cmd := m.mosaicKey(k); done {
			return m, cmd
		}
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
		if ed.atFirstLine() {
			ed.HistoryBack()
		} else {
			ed.Key(k)
		}
		m.drawer.sync(m)
		return nil
	case "down":
		if ed.atLastLine() {
			ed.HistoryForward()
		} else {
			ed.Key(k)
		}
		m.drawer.sync(m)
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
	m.nextPerm()
}

func (m *Model) nextPerm() {
	m.perm = nil
	if len(m.perms) > 0 {
		m.perm, m.perms = m.perms[0], m.perms[1:]
		m.perm.shown = time.Now()
	}
}

// dropPerm takes away a card whose agent stopped waiting.
func (m *Model) dropPerm(reply chan bool) {
	if m.perm != nil && m.perm.reply == reply {
		m.perm.answered = true
		m.nextPerm()
		return
	}
	for i, c := range m.perms {
		if c.reply == reply {
			m.perms = append(m.perms[:i], m.perms[i+1:]...)
			return
		}
	}
}
