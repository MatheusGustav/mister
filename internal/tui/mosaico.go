package tui

import (
	"context"
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/MatheusGustav/mister/internal/agent"
)

func (m *Model) openMosaic() {
	m.refreshThreads()
	m.screen = scrMosaico
	m.peek = false
	m.drawer.close()
}

func (m *Model) openThreadNumber(n int) {
	m.refreshThreads()
	for i, t := range m.threads {
		if t.Number == n {
			m.mosaicSel = i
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
	m.peek = false
	m.drawer.close()
}

// mosaicCols is how many cards fit in a row.
func (m *Model) mosaicCols() int {
	switch {
	case m.w < 70:
		return 1
	case m.w < 100:
		return 2
	}
	return 3
}

func (m *Model) selected() (agent.ThreadInfo, bool) {
	if m.mosaicSel < 0 || m.mosaicSel >= len(m.threads) {
		return agent.ThreadInfo{}, false
	}
	return m.threads[m.mosaicSel], true
}

// mosaicKey: the arrows, Space, Enter and the letters steer the mosaic only
// with an empty field; with text, they go to the text.
func (m *Model) mosaicKey(k string) (bool, tea.Cmd) {
	if k == "esc" {
		if m.peek {
			m.peek = false
		} else {
			m.screen = scrConversa
		}
		return true, nil
	}
	if !m.ed.Empty() {
		return false, nil
	}
	cols := m.mosaicCols()
	n := len(m.threads)
	switch k {
	case "left":
		if m.mosaicSel > 0 {
			m.mosaicSel--
		}
	case "right":
		if m.mosaicSel < n-1 {
			m.mosaicSel++
		}
	case "up":
		if m.mosaicSel-cols >= 0 {
			m.mosaicSel -= cols
		}
	case "down":
		if m.mosaicSel+cols < n {
			m.mosaicSel += cols
		}
	case "space", " ":
		m.peek = !m.peek
	case "enter":
		if t, ok := m.selected(); ok {
			m.openThread(t.ID)
		}
	case "x":
		if t, ok := m.selected(); ok {
			if m.opts.Runtime.StopThread(t.ID) {
				m.setFlash(fmt.Sprintf("thread %d parando", t.Number), twice)
			}
		}
	case "X":
		m.setFlash("parar todas as threads? s / n", 5*time.Second)
		m.confirmAll = true
	case "s":
		if m.confirming() {
			m.confirmAll = false
			n := m.opts.Runtime.StopThreads()
			m.setFlash(fmt.Sprintf("%d threads paradas", n), twice)
		} else {
			return false, nil
		}
	case "n":
		if m.confirming() {
			m.confirmAll = false
			m.flash = ""
		} else {
			return false, nil
		}
	case "r":
		m.retrySelected()
	default:
		return false, nil
	}
	if k != "X" && k != "s" {
		m.confirmAll = false
	}
	m.refreshThreads()
	return true, nil
}

// confirming says the question "parar todas?" is still on the screen.
func (m *Model) confirming() bool {
	return m.confirmAll && time.Now().Before(m.flashUntil)
}

func (m *Model) retrySelected() {
	t, ok := m.selected()
	if !ok {
		return
	}
	if err := m.opts.Runtime.RetryThread(context.WithoutCancel(m.ctx), t.ID); err != nil {
		m.setFlash(err.Error(), 3*time.Second)
		return
	}
	m.setFlash(fmt.Sprintf("thread %d de volta", t.Number), twice)
}

func (m *Model) threadKey(k string) (bool, tea.Cmd) {
	if k == "esc" {
		m.screen = scrMosaico
		return true, nil
	}
	if !m.ed.Empty() {
		return false, nil
	}
	switch k {
	case "left", "right":
		for i, t := range m.threads {
			if t.ID != m.threadID {
				continue
			}
			j := i - 1
			if k == "right" {
				j = i + 1
			}
			if j >= 0 && j < len(m.threads) {
				m.mosaicSel = j
				m.openThread(m.threads[j].ID)
			}
			break
		}
	case "x":
		if m.opts.Runtime.StopThread(m.threadID) {
			m.setFlash("thread parando", twice)
		}
	case "r":
		for i, t := range m.threads {
			if t.ID == m.threadID {
				m.mosaicSel = i
			}
		}
		m.retrySelected()
	default:
		return false, nil
	}
	return true, nil
}

// cardState sorts a thread into the five looks of a card.
type cardState int

const (
	cardRunning cardState = iota
	cardQueued
	cardDone
	cardFailed
	cardWaiting
)

func stateOf(t agent.ThreadInfo) cardState {
	switch t.Status {
	case agent.StatusQueued:
		return cardQueued
	case agent.StatusDone:
		return cardDone
	case agent.StatusFailed, agent.StatusInterrupted:
		return cardFailed
	case agent.StatusWaiting:
		return cardWaiting
	}
	return cardRunning
}

// card draws the three lines of a thread's card.
func (m *Model) card(t agent.ThreadInfo, width int, chosen bool) []string {
	st := stateOf(t)
	bg := palette.s1
	dimC := palette.apagado
	if st == cardQueued {
		bg = palette.fila
	}
	if chosen {
		bg = palette.s3
		dimC = palette.apagadoS3
	}
	numLabel := label(fmt.Sprintf("%d", t.Number), palette.s3)
	if !plain {
		numLabel = seg{text: fmt.Sprintf(" %d ", t.Number), st: style{fg: palette.texto, bg: palette.s3}}
	}
	if chosen {
		numLabel = label(fmt.Sprintf("%d", t.Number), palette.ouro)
	}
	switch st {
	case cardDone:
		numLabel = label(fmt.Sprintf("%d", t.Number), palette.folha)
	case cardFailed:
		numLabel = label(fmt.Sprintf("%d", t.Number), palette.coral)
	case cardQueued:
		if !chosen {
			numLabel = seg{text: fmt.Sprintf(" %d ", t.Number), st: style{fg: palette.apagado, bg: palette.s2}}
		}
	}
	name := seg{text: t.ID, st: style{bold: chosen}}
	var right seg
	switch st {
	case cardQueued:
		right = sg("na fila", fg(palette.ouro))
	default:
		right = sg(elapsed(t), fg(dimC))
	}
	inner := width - 4
	first := row{left: []seg{numLabel, sg(" ", style{}), sg(clip(name.text, inner-textWidth(numLabel.text)-textWidth(right.text)-2), name.st)}, right: []seg{right}}

	var second, third row
	switch st {
	case cardRunning:
		second = row{left: []seg{sg(working(m.tick)+" ", fg(palette.ceu)), sg(clip(m.currentTool(t.ID), inner-2), style{})}}
		third = row{left: []seg{sg(m.spark(t.ID), fg(palette.folha))}, right: []seg{sg(agent.FormatBytes(uint64(t.Stats.HistoryBytes)), fg(dimC))}}
	case cardWaiting:
		second = row{left: []seg{sg(gMemory+" ", fg(palette.ouro)), sg(clip("perguntou ao host: "+oneLine(t.Question), inner-2), style{})}}
		third = row{left: []seg{sg(m.spark(t.ID), fg(palette.folha))}, right: []seg{sg(agent.FormatBytes(uint64(t.Stats.HistoryBytes)), fg(dimC))}}
	case cardQueued:
		why, rest := queueWhy(t.Report)
		second = row{left: []seg{sg(clip(gMemory+" "+why, inner), fg(dimC))}}
		third = row{left: []seg{sg(clip(rest, inner), fg(dimC))}}
	case cardDone:
		second = row{left: []seg{sg(gDone+" concluída", fg(palette.folha))}}
		third = row{left: []seg{sg(clip(oneLine(t.Report), inner), fg(dimC))}}
	case cardFailed:
		reason := strings.TrimPrefix(oneLine(t.Report), "o thread falhou: ")
		word := "caiu"
		if t.Status == agent.StatusInterrupted {
			word = "parou"
		}
		second = row{left: []seg{sg(clip(gFail+" "+word+" · "+reason, inner), fg(palette.coral))}}
		third = row{left: []seg{key("r"), sg(" tenta de novo · as outras seguem", fg(dimC))}}
	}
	return blockRows(width, 0, 2, bg, palette.chao, []row{first, second, third})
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

// currentTool is the tool a thread is running, as the card shows it.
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

// spark is the activity graph: the last 12 slices of 5 seconds.
func (m *Model) spark(id string) string {
	a := m.activity[id]
	if a == nil {
		return strings.Repeat(string(sparks[0]), 12)
	}
	peak := 1
	for _, v := range a.buckets {
		peak = max(peak, v)
	}
	var b strings.Builder
	for _, v := range a.buckets {
		b.WriteRune(sparks[min(v*(len(sparks)-1)/peak, len(sparks)-1)])
	}
	return b.String()
}

// viewMosaic draws the grid of cards and the two fixed cards.
func (m *Model) viewMosaic(height int) []string {
	w := m.w
	inner := w - 4
	cols := m.mosaicCols()
	gap := 2
	cardW := (inner - gap*(cols-1)) / cols

	running, queued := 0, 0
	for _, t := range m.threads {
		switch t.Status {
		case agent.StatusRunning, agent.StatusWaiting:
			running++
		case agent.StatusQueued:
			queued++
		}
	}
	title := lineRight(w, style{bg: palette.chao},
		[]seg{sg("  ", style{}), sg("Mosaico", bold(palette.ouro)), sg(fmt.Sprintf("  %d de %d em serviço · %d na fila", running, m.opts.Runtime.MaxThreads(), queued), style{})},
		[]seg{key("←↑↓→"), dim(" andar   "), key("espaço"), dim(" espiar   "), key("enter"), dim(" abrir  ")})
	out := []string{blank(w), title, blank(w)}

	var cards [][]string
	for i, t := range m.threads {
		cards = append(cards, m.card(t, cardW, i == m.mosaicSel))
	}
	cards = append(cards, m.memoryCard(cardW), m.hostCard(cardW, running, queued))

	var grid []string
	selRow := m.mosaicSel / cols
	selTop := 0
	for r := 0; r*cols < len(cards); r++ {
		if r == selRow {
			selTop = len(grid)
		}
		rowCards := cards[r*cols : min((r+1)*cols, len(cards))]
		for ln := 0; ln < 5; ln++ {
			var b strings.Builder
			b.WriteString(line(2, style{bg: palette.chao}))
			for c := 0; c < cols; c++ {
				if c > 0 {
					b.WriteString(line(gap, style{bg: palette.chao}))
				}
				if c < len(rowCards) {
					b.WriteString(rowCards[c][ln])
				} else {
					b.WriteString(line(cardW, style{bg: palette.chao}))
				}
			}
			rest := w - 2 - cols*cardW - gap*(cols-1)
			if rest > 0 {
				b.WriteString(line(rest, style{bg: palette.chao}))
			}
			grid = append(grid, b.String())
		}
		grid = append(grid, blank(w))
	}

	room := height - len(out) - 2
	if m.peek {
		room -= 14
	}
	start := 0
	if len(grid) > room && room > 0 {
		start = min(max(selTop-room/3, 0), len(grid)-room)
	}
	end := min(start+max(room, 0), len(grid))
	out = append(out, grid[start:end]...)

	if m.peek {
		out = append(out, m.viewPeek(w)...)
	}

	last := m.conv(agent.HostID).lastAnswer()
	if last != "" {
		out = append(out, line(w, style{bg: palette.chao}, sg("  ", style{}), label("mister", palette.folha), sg("  ", style{}), sg(clip(oneLine(last), w-14), style{})))
	}
	return fit(out, height, w)
}

// viewPeek shows the last lines of the chosen thread without leaving.
func (m *Model) viewPeek(w int) []string {
	t, ok := m.selected()
	if !ok {
		return nil
	}
	var lines []string
	c := m.convs[t.ID]
	if c != nil {
		for _, e := range c.entries {
			switch e.kind {
			case eAnswer:
				lines = append(lines, strings.Split(e.text, "\n")...)
			case eTools:
				for _, r := range e.tools {
					lines = append(lines, toolLabel(r.name)+" · "+r.target())
				}
			case eNotice, eError:
				lines = append(lines, e.text)
			}
		}
	}
	if len(lines) > 10 {
		lines = lines[len(lines)-10:]
	}
	rows := []row{{left: []seg{sg(fmt.Sprintf("espiando %d %s", t.Number, t.ID), bold(palette.ouro))}, right: []seg{key("espaço"), sg(" fecha", fg(palette.apagadoS3))}}}
	for _, l := range lines {
		rows = append(rows, row{left: []seg{sg(clip(l, w-12), style{})}})
	}
	for len(rows) < 11 {
		rows = append(rows, row{})
	}
	return blockRows(w, 2, 2, palette.s3, palette.chao, rows)
}

func (m *Model) memoryCard(width int) []string {
	used, limit := m.memUsed, m.memLimit
	bar := 20
	filled := 0
	color := palette.folha
	right := "sem teto"
	if limit > 0 {
		filled = int(uint64(bar) * min(used, limit) / limit)
		right = "teto " + agent.FormatBytes(limit)
		if used*10 > limit*8 {
			color = palette.ouro
		}
	}
	rows := []row{
		{left: []seg{sg("memória", style{bold: true})}, right: []seg{dim(right)}},
		{left: []seg{sg(strings.Repeat(gBar, filled), fg(color)), sg(strings.Repeat(gBar, bar-filled), fg(palette.s3)), sg(" "+agent.FormatBytes(used), fg(color))}},
		{left: []seg{dim("a fila entra quando abrir espaço")}},
	}
	return blockRows(width, 0, 2, palette.s1, palette.chao, rows)
}

func (m *Model) hostCard(width, running, queued int) []string {
	done, failed := 0, 0
	for _, t := range m.threads {
		switch stateOf(t) {
		case cardDone:
			done++
		case cardFailed:
			failed++
		}
	}
	state := "livre para conversar"
	if m.working {
		state = "trabalhando"
	}
	rows := []row{
		{left: []seg{sg("host", style{bold: true})}, right: []seg{dim(state)}},
		{left: []seg{sg(fmt.Sprintf("%d rodando · %d na fila", running, queued), style{})}},
		{left: []seg{dim(fmt.Sprintf("%d concluída%s · %d caiu", done, plural(done), failed))}},
	}
	return blockRows(width, 0, 2, palette.s1, palette.chao, rows)
}

func (c *conversation) lastAnswer() string {
	for i := len(c.entries) - 1; i >= 0; i-- {
		if c.entries[i].kind == eAnswer {
			return c.entries[i].text
		}
	}
	return ""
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
