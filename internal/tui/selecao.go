package tui

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

// selection is a stretch of the screen picked with the mouse, from where the
// button went down to where it is or was let go, row after row as in a
// terminal. on turns on once the mouse leaves the cell where it went down.
type selection struct {
	on, dragging   bool
	ax, ay, bx, by int
}

// ends gives the two ends in reading order.
func (s selection) ends() (x0, y0, x1, y1 int) {
	if s.ay < s.by || (s.ay == s.by && s.ax <= s.bx) {
		return s.ax, s.ay, s.bx, s.by
	}
	return s.bx, s.by, s.ax, s.ay
}

// span is the columns [from, to) of row y inside the selection.
func (s selection) span(y, width int) (from, to int, ok bool) {
	if !s.on {
		return 0, 0, false
	}
	x0, y0, x1, y1 := s.ends()
	if y < y0 || y > y1 {
		return 0, 0, false
	}
	from, to = 0, width
	if y == y0 {
		from = x0
	}
	if y == y1 {
		to = x1 + 1
	}
	from, to = max(from, 0), min(to, width)
	return from, to, from < to
}

// fieldPlace is where the field was drawn: the screen rows of its block, the
// column where the text starts, and the rows of the editor shown.
type fieldPlace struct {
	top, bottom, x int
	rows           []visual
	first, n       int
	shown          bool
}

// fieldPos is a place in the field's text.
type fieldPos struct{ line, col int }

const clipTimeout = 2 * time.Second

func (m *Model) mouse(msg tea.MouseMsg) tea.Cmd {
	at := msg.Mouse()
	switch msg.(type) {
	case tea.MouseClickMsg:
		switch at.Button {
		case tea.MouseLeft:
			m.sel = selection{dragging: true, ax: at.X, ay: at.Y, bx: at.X, by: at.Y}
		case tea.MouseMiddle:
			// The middle button pasted before the Mister took the mouse.
			return m.pasteText()
		}
	case tea.MouseMotionMsg:
		m.drag(at)
	case tea.MouseReleaseMsg:
		if !m.sel.dragging {
			return nil
		}
		m.drag(at)
		m.sel.dragging = false
		if !m.sel.on {
			return nil
		}
		text := m.selectedText()
		if text == "" {
			return nil
		}
		m.copied = text
		return m.copyText(text)
	case tea.MouseWheelMsg:
		if m.screen != scrConversa && m.screen != scrThread {
			return nil
		}
		if !m.sel.dragging {
			m.sel = selection{}
		}
		switch at.Button {
		case tea.MouseWheelUp:
			m.scroll += 3
		case tea.MouseWheelDown:
			m.scroll = max(m.scroll-3, 0)
		}
	}
	return nil
}

func (m *Model) drag(at tea.Mouse) {
	if !m.sel.dragging {
		return
	}
	m.sel.bx, m.sel.by = at.X, at.Y
	if at.X != m.sel.ax || at.Y != m.sel.ay {
		m.sel.on = true
	}
}

// highlight draws the selection over the last frame.
func (m *Model) highlight() string {
	out := make([]string, len(m.frame))
	mark := style{fg: palette.chao, bg: palette.texto}.sgr()
	for y, l := range m.frame {
		from, to, ok := m.sel.span(y, m.w)
		if !ok {
			out[y] = l
			continue
		}
		out[y] = ansi.Truncate(l, from, "") + mark + ansi.Strip(ansi.Cut(l, from, to)) + reset + ansi.TruncateLeft(l, to, "")
	}
	return strings.Join(out, "\n")
}

// selectedText is what the selection copies: the field's own text when it
// lies all in the field; elsewhere the screen, without the half lines and
// the margin the lines share.
func (m *Model) selectedText() string {
	if a, b, ok := m.fieldRange(); ok {
		return m.ed.between(a, b)
	}
	_, y0, _, y1 := m.sel.ends()
	var lines []string
	for y := max(y0, 0); y <= y1 && y < len(m.frame); y++ {
		from, to, _ := m.sel.span(y, m.w)
		t := strings.TrimRight(ansi.Strip(ansi.Cut(m.frame[y], from, to)), " ")
		if strings.Trim(t, "▄▀ ") == "" {
			t = ""
		}
		if t == "" && len(lines) > 0 && lines[len(lines)-1] == "" {
			continue
		}
		lines = append(lines, t)
	}
	for len(lines) > 0 && lines[0] == "" {
		lines = lines[1:]
	}
	for len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	if len(lines) == 0 {
		return ""
	}
	lines[0] = strings.TrimLeft(lines[0], " ")
	margin := -1
	for _, l := range lines[1:] {
		if l == "" {
			continue
		}
		if n := len(l) - len(strings.TrimLeft(l, " ")); margin < 0 || n < margin {
			margin = n
		}
	}
	for i := 1; i < len(lines); i++ {
		if margin > 0 && len(lines[i]) >= margin {
			lines[i] = lines[i][margin:]
		}
	}
	return strings.Join(lines, "\n")
}

// fieldRange is the selection as places in the field's text, when it lies all
// in the field's block and the field still holds what was drawn.
func (m *Model) fieldRange() (a, b fieldPos, ok bool) {
	f := m.fieldAt
	x0, y0, x1, y1 := m.sel.ends()
	if !m.sel.on || !f.shown || f.n == 0 || y0 < f.top || y1 > f.bottom {
		return a, b, false
	}
	for _, v := range f.rows[f.first : f.first+f.n] {
		if v.line >= len(m.ed.lines) || v.end > len(m.ed.lines[v.line]) {
			return a, b, false
		}
	}
	return m.fieldPos(x0, y0, false), m.fieldPos(x1, y1, true), true
}

// fieldPos is the place in the field's text of the cell x, y; after gives the
// place right after the cell, for the end of a selection.
func (m *Model) fieldPos(x, y int, after bool) fieldPos {
	f := m.fieldAt
	i := y - f.top - 1
	if i < 0 {
		v := f.rows[f.first]
		return fieldPos{v.line, v.start}
	}
	if i >= f.n {
		v := f.rows[f.first+f.n-1]
		return fieldPos{v.line, v.end}
	}
	v := f.rows[f.first+i]
	if x < f.x {
		return fieldPos{v.line, v.start}
	}
	used, col := f.x, v.start
	for _, r := range m.ed.lines[v.line][v.start:v.end] {
		w := runeWidth(r)
		if x < used+w {
			if after {
				col++
			}
			return fieldPos{v.line, col}
		}
		used += w
		col++
	}
	return fieldPos{v.line, v.end}
}

// cutSelection deletes the selected text of the field.
func (m *Model) cutSelection() bool {
	a, b, ok := m.fieldRange()
	if !ok || a == b {
		return false
	}
	m.ed.cut(a, b)
	m.drawer.sync(m)
	return true
}

// systemCopy puts text on the system clipboard: with wl-copy on Wayland, by
// the terminal (OSC 52) elsewhere or when wl-copy fails.
func (m *Model) systemCopy(text string) tea.Cmd {
	path, ok := wayland("wl-copy")
	if !ok {
		return tea.SetClipboard(text)
	}
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), clipTimeout)
		defer cancel()
		cmd := exec.CommandContext(ctx, path)
		cmd.Stdin = strings.NewReader(text)
		if err := cmd.Run(); err != nil {
			return tea.SetClipboard(text)()
		}
		return nil
	}
}

// systemPaste brings the system clipboard as a paste; without it, the last
// text copied here.
func (m *Model) systemPaste() tea.Cmd {
	last := m.copied
	path, ok := wayland("wl-paste")
	return func() tea.Msg {
		text := last
		if ok {
			ctx, cancel := context.WithTimeout(context.Background(), clipTimeout)
			defer cancel()
			if out, err := exec.CommandContext(ctx, path, "--no-newline", "--type", "text").Output(); err == nil {
				text = string(out)
			}
		}
		if text == "" {
			return nil
		}
		return tea.PasteMsg{Content: text}
	}
}

func wayland(program string) (string, bool) {
	if os.Getenv("WAYLAND_DISPLAY") == "" {
		return "", false
	}
	path, err := exec.LookPath(program)
	return path, err == nil
}
