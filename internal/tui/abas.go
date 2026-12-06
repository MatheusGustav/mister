package tui

import (
	"context"
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/MatheusGustav/mister/internal/agent"
)

// The tabs above the field: the host first, then every thread of the
// session. ↑ on the first line of the field steps into them; ← → choose,
// Enter opens, Esc or ↓ go back to the field.

// tabNameMax is how much of a thread's name its tab shows.
const tabNameMax = 24

func (m *Model) openThreadNumber(n int) {
	m.refreshThreads()
	for _, t := range m.threads {
		if t.Number == n {
			m.openThread(t.ID)
			return
		}
	}
	m.setFlash(fmt.Sprintf("não existe thread %d", n), twice)
}

func (m *Model) openThread(id string) {
	m.threadID = id
	m.screen = scrThread
	m.scroll = 0
	m.drawer.close()
}

func (m *Model) openHost() {
	m.screen = scrConversa
	m.scroll = 0
	m.drawer.close()
}

// openTab is the tab of what is on the screen: 0 is the host, i+1 the
// thread m.threads[i].
func (m *Model) openTab() int {
	if m.screen == scrThread {
		for i, t := range m.threads {
			if t.ID == m.threadID {
				return i + 1
			}
		}
	}
	return 0
}

// enterTabs moves the focus from the field to the tabs, on the open one. It
// reports false when there are no tabs to go to.
func (m *Model) enterTabs() bool {
	if m.screen != scrConversa && m.screen != scrThread {
		return false
	}
	m.refreshThreads()
	if len(m.threads) == 0 {
		return false
	}
	m.tabs = true
	m.tabSel = m.openTab()
	return true
}

// tabsKey steers the tabs. Any other key gives the focus back to the field
// and goes on to it.
func (m *Model) tabsKey(k string) (bool, tea.Cmd) {
	switch k {
	case "left":
		m.tabSel = max(m.tabSel-1, 0)
	case "right":
		m.tabSel = min(m.tabSel+1, len(m.threads))
	case "up":
	case "enter":
		m.tabs = false
		if m.tabSel == 0 || m.tabSel > len(m.threads) {
			m.openHost()
		} else {
			m.openThread(m.threads[m.tabSel-1].ID)
		}
	case "esc", "down":
		m.tabs = false
	default:
		m.tabs = false
		return false, nil
	}
	return true, nil
}

// threadKey: in an open thread, Esc with nothing in front stops it.
func (m *Model) threadKey(k string) (bool, tea.Cmd) {
	if k != "esc" {
		return false, nil
	}
	n := m.threadNumber(m.threadID)
	if m.opts.Runtime.StopThread(m.threadID) {
		m.setFlash(fmt.Sprintf("thread %d parando", n), twice)
		m.refreshThreads()
	} else {
		m.setFlash(fmt.Sprintf("a thread %d não está rodando", n), twice)
	}
	return true, nil
}

func (m *Model) threadNumber(id string) int {
	for _, t := range m.threads {
		if t.ID == id {
			return t.Number
		}
	}
	return 0
}

func (m *Model) threadInfo(id string) (agent.ThreadInfo, bool) {
	for _, t := range m.threads {
		if t.ID == id {
			return t, true
		}
	}
	return agent.ThreadInfo{}, false
}

// tell hands what the user wrote in an open thread straight to it. The
// message shows in the thread's conversation at once; when the runtime
// refuses it, it leaves the conversation and goes back to the field.
func (m *Model) tell(id, text string) tea.Cmd {
	c := m.conv(id)
	c.endText()
	e := c.add(&entry{kind: eUser, at: time.Now(), text: text})
	m.scroll = 0
	rt := m.opts.Runtime
	ctx := context.WithoutCancel(m.ctx)
	return func() tea.Msg {
		effect, err := rt.MessageThread(ctx, id, text)
		return toldMsg{id: id, text: text, entry: e, effect: effect, err: err}
	}
}

func (m *Model) told(msg toldMsg) {
	n := m.threadNumber(msg.id)
	m.refreshThreads()
	if msg.err != nil && msg.effect == "" {
		c := m.conv(msg.id)
		for i, e := range c.entries {
			if e == msg.entry {
				c.entries = append(c.entries[:i], c.entries[i+1:]...)
				break
			}
		}
		text := msg.text
		if !m.ed.Empty() {
			text += "\n" + m.ed.Value()
		}
		m.ed.Set(text)
		m.setFlash(gFail+" "+msg.err.Error(), 5*time.Second)
		return
	}
	if msg.err != nil {
		// Delivered, but the session was not saved.
		m.setFlash(gFail+" "+msg.err.Error(), 5*time.Second)
		return
	}
	m.setFlash(fmt.Sprintf("thread %d: %s", n, msg.effect), 3*time.Second)
}

// tabState sorts a thread into the looks of its tab.
type tabState int

const (
	tabRunning tabState = iota
	tabQueued
	tabDone
	tabFailed
	tabWaiting
)

func stateOf(t agent.ThreadInfo) tabState {
	switch t.Status {
	case agent.StatusQueued:
		return tabQueued
	case agent.StatusDone:
		return tabDone
	case agent.StatusFailed, agent.StatusInterrupted:
		return tabFailed
	case agent.StatusWaiting:
		return tabWaiting
	}
	return tabRunning
}

// tabLook is the glyph and the color of a thread's tab.
func tabLook(t agent.ThreadInfo) (string, rgb) {
	switch stateOf(t) {
	case tabQueued, tabWaiting:
		return gMemory, palette.texto
	case tabDone:
		return gDone, palette.folha
	case tabFailed:
		return gFail, palette.coral
	}
	return gWorking, palette.ceu
}

// tabSeg draws a tab: the chosen one, while the tabs have the focus, in the
// light of the text; the open one in gold; the others small, in the color
// of their state.
func tabSeg(short, long string, color rgb, open, chosen bool) seg {
	switch {
	case chosen:
		if plain {
			return seg{text: "<" + long + ">"}
		}
		return seg{text: " " + long + " ", st: boldOn(palette.chao, palette.texto)}
	case open:
		return label(long, palette.ouro)
	}
	return tag(short, color, palette.s1)
}

// threadStrip is the strip of tabs above the field. When the tabs do not fit
// in the width, it shows a window around the chosen tab (or the open one),
// with a mark on the side that has more.
func (m *Model) threadStrip() string {
	w := m.w
	open := m.openTab()
	focus := open
	if m.tabs {
		focus = min(m.tabSel, len(m.threads))
	}
	tabs := []seg{tabSeg("host", "host", palette.texto, open == 0, m.tabs && focus == 0)}
	for i, t := range m.threads {
		glyph, color := tabLook(t)
		short := fmt.Sprintf("%d %s", t.Number, glyph)
		tabs = append(tabs, tabSeg(short, short+" "+clip(t.ID, tabNameMax), color, open == i+1, m.tabs && focus == i+1))
	}
	widths := make([]int, len(tabs))
	total := 0
	for i, s := range tabs {
		widths[i] = textWidth(s.text) + 1
		total += widths[i]
	}
	room := w - 4
	lo, hi := 0, len(tabs)-1
	if total > room {
		// Room for the marks on both sides, then grow around the focus.
		budget := room - 4
		lo, hi = focus, focus
		used := widths[focus]
		for {
			grew := false
			if hi+1 < len(tabs) && used+widths[hi+1] <= budget {
				hi++
				used += widths[hi]
				grew = true
			}
			if lo > 0 && used+widths[lo-1] <= budget {
				lo--
				used += widths[lo]
				grew = true
			}
			if !grew {
				break
			}
		}
	}
	segs := []seg{sg("  ", style{})}
	if lo > 0 {
		segs = append(segs, dim("‹ "))
	}
	for i := lo; i <= hi; i++ {
		segs = append(segs, tabs[i], sg(" ", style{}))
	}
	if hi < len(tabs)-1 {
		segs = append(segs, dim("›"))
	}
	return line(w, style{bg: palette.chao}, segs...)
}

func queueWhy(report string) (string, string) {
	switch {
	case strings.HasPrefix(report, "esperando memória"):
		return "esperando memória", strings.TrimPrefix(strings.TrimPrefix(report, "esperando memória"), ": ")
	case strings.HasPrefix(report, "esperando vaga"):
		return "esperando vaga", strings.TrimPrefix(strings.TrimPrefix(report, "esperando vaga"), ": ")
	}
	return "esperando a vez", report
}

func elapsed(t agent.ThreadInfo) string {
	if t.Since.IsZero() {
		return ""
	}
	end := time.Now()
	if !t.Finished.IsZero() && t.Finished.After(t.Since) && t.Status != agent.StatusRunning && t.Status != agent.StatusWaiting {
		end = t.Finished
	}
	d := end.Sub(t.Since)
	return fmt.Sprintf("%dm%02d", int(d.Minutes()), int(d.Seconds())%60)
}

// currentTool is the tool a thread is running, as the footer shows it.
func (m *Model) currentTool(id string) string {
	c := m.convs[id]
	if c == nil {
		return "pensando" + gMore
	}
	for i := len(c.entries) - 1; i >= 0; i-- {
		e := c.entries[i]
		if e.kind == eAnswer && e.streaming {
			return "escrevendo" + gMore
		}
		if e.kind == eTools {
			for j := len(e.tools) - 1; j >= 0; j-- {
				if r := e.tools[j]; r.state == toolRunning {
					return toolLabel(r.name) + " · " + r.target()
				}
			}
			break
		}
	}
	return "pensando" + gMore
}

// fit cuts or fills lines to exactly height rows.
func fit(lines []string, height, width int) []string {
	if len(lines) > height {
		return lines[:height]
	}
	for len(lines) < height {
		lines = append(lines, blank(width))
	}
	return lines
}
