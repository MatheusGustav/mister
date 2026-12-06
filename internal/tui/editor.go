package tui

import (
	"strings"
	"unicode"

	"github.com/charmbracelet/x/ansi"
)

// editor is the field where the user writes: several lines, a cursor, the
// history of what was sent and a search in it.
type editor struct {
	lines [][]rune
	row   int
	col   int

	history []string
	// histPos is where ↑ and ↓ are in the history; len(history) is the text
	// being written, kept in draft while the user walks the history.
	histPos int
	draft   string

	// searching is on after Ctrl+R: query is what is being looked for and
	// found the history entry shown.
	searching bool
	query     string
	found     int
}

func newEditor() *editor {
	return &editor{lines: [][]rune{{}}}
}

func (e *editor) Value() string {
	parts := make([]string, len(e.lines))
	for i, l := range e.lines {
		parts[i] = string(l)
	}
	return strings.Join(parts, "\n")
}

func (e *editor) Empty() bool { return len(e.lines) == 1 && len(e.lines[0]) == 0 }

// Set replaces the text and puts the cursor at its end.
func (e *editor) Set(text string) {
	e.lines = nil
	for _, l := range strings.Split(text, "\n") {
		e.lines = append(e.lines, []rune(l))
	}
	e.row = len(e.lines) - 1
	e.col = len(e.lines[e.row])
}

func (e *editor) Reset() {
	e.lines = [][]rune{{}}
	e.row, e.col = 0, 0
	e.histPos = len(e.history)
	e.draft = ""
	e.searching = false
}

// Remember adds a sent text to the history.
func (e *editor) Remember(text string) {
	if strings.TrimSpace(text) == "" {
		return
	}
	if n := len(e.history); n == 0 || e.history[n-1] != text {
		e.history = append(e.history, text)
	}
	e.histPos = len(e.history)
}

// Insert puts text at the cursor; line breaks open new lines.
func (e *editor) Insert(text string) {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	for i, part := range strings.Split(text, "\n") {
		if i > 0 {
			e.newline()
		}
		for _, r := range part {
			if r == '\t' {
				r = ' '
			}
			if !unicode.IsPrint(r) {
				continue
			}
			l := e.lines[e.row]
			l = append(l[:e.col], append([]rune{r}, l[e.col:]...)...)
			e.lines[e.row] = l
			e.col++
		}
	}
}

func (e *editor) newline() {
	l := e.lines[e.row]
	rest := append([]rune{}, l[e.col:]...)
	e.lines[e.row] = l[:e.col]
	e.lines = append(e.lines[:e.row+1], append([][]rune{rest}, e.lines[e.row+1:]...)...)
	e.row++
	e.col = 0
}

// between is the text from a to b.
func (e *editor) between(a, b fieldPos) string {
	if a.line == b.line {
		return string(e.lines[a.line][a.col:b.col])
	}
	parts := []string{string(e.lines[a.line][a.col:])}
	for _, l := range e.lines[a.line+1 : b.line] {
		parts = append(parts, string(l))
	}
	parts = append(parts, string(e.lines[b.line][:b.col]))
	return strings.Join(parts, "\n")
}

// cut removes the text from a to b and leaves the cursor where it began.
func (e *editor) cut(a, b fieldPos) {
	merged := append(append([]rune{}, e.lines[a.line][:a.col]...), e.lines[b.line][b.col:]...)
	lines := append([][]rune{}, e.lines[:a.line]...)
	lines = append(lines, merged)
	e.lines = append(lines, e.lines[b.line+1:]...)
	e.row, e.col = a.line, a.col
}

// atFirstLine and atLastLine decide whether ↑ and ↓ walk the history.
func (e *editor) atFirstLine() bool { return e.row == 0 }
func (e *editor) atLastLine() bool  { return e.row == len(e.lines)-1 }

// Key handles an editing key and reports whether it was one.
func (e *editor) Key(k string) bool {
	l := e.lines[e.row]
	switch k {
	case "left", "ctrl+b":
		if e.col > 0 {
			e.col--
		} else if e.row > 0 {
			e.row--
			e.col = len(e.lines[e.row])
		}
	case "right", "ctrl+f":
		if e.col < len(l) {
			e.col++
		} else if e.row < len(e.lines)-1 {
			e.row++
			e.col = 0
		}
	case "home", "ctrl+a":
		e.col = 0
	case "end", "ctrl+e":
		e.col = len(l)
	case "alt+left", "ctrl+left", "alt+b":
		e.col = wordStart(l, e.col)
	case "alt+right", "ctrl+right", "alt+f":
		e.col = wordEnd(l, e.col)
	case "backspace", "ctrl+h":
		switch {
		case e.col > 0:
			e.lines[e.row] = append(l[:e.col-1], l[e.col:]...)
			e.col--
		case e.row > 0:
			prev := e.lines[e.row-1]
			e.col = len(prev)
			e.lines[e.row-1] = append(prev, l...)
			e.lines = append(e.lines[:e.row], e.lines[e.row+1:]...)
			e.row--
		}
	case "delete":
		switch {
		case e.col < len(l):
			e.lines[e.row] = append(l[:e.col], l[e.col+1:]...)
		case e.row < len(e.lines)-1:
			e.lines[e.row] = append(l, e.lines[e.row+1]...)
			e.lines = append(e.lines[:e.row+1], e.lines[e.row+2:]...)
		}
	case "ctrl+w", "alt+backspace", "ctrl+backspace":
		start := wordStart(l, e.col)
		e.lines[e.row] = append(l[:start], l[e.col:]...)
		e.col = start
	case "ctrl+u":
		e.lines[e.row] = l[e.col:]
		e.col = 0
	case "ctrl+k":
		e.lines[e.row] = l[:e.col]
	case "up":
		if e.row > 0 {
			e.row--
			e.col = min(e.col, len(e.lines[e.row]))
		}
	case "down":
		if e.row < len(e.lines)-1 {
			e.row++
			e.col = min(e.col, len(e.lines[e.row]))
		}
	default:
		return false
	}
	return true
}

// HistoryBack and HistoryForward walk what was sent before.
func (e *editor) HistoryBack() bool {
	if e.histPos == 0 || len(e.history) == 0 {
		return false
	}
	if e.histPos == len(e.history) {
		e.draft = e.Value()
	}
	e.histPos--
	e.Set(e.history[e.histPos])
	return true
}

func (e *editor) HistoryForward() bool {
	if e.histPos >= len(e.history) {
		return false
	}
	e.histPos++
	if e.histPos == len(e.history) {
		e.Set(e.draft)
	} else {
		e.Set(e.history[e.histPos])
	}
	return true
}

// SearchStart begins (or continues) a search back in the history for
// what the field holds.
func (e *editor) Search() bool {
	if !e.searching {
		e.searching = true
		e.query = e.Value()
		e.found = len(e.history)
		e.draft = e.Value()
	}
	for i := e.found - 1; i >= 0; i-- {
		if strings.Contains(strings.ToLower(e.history[i]), strings.ToLower(e.query)) {
			e.found = i
			e.histPos = i
			e.Set(e.history[i])
			return true
		}
	}
	return false
}

// SearchEnd leaves the search, keeping what was found.
func (e *editor) SearchEnd() { e.searching = false }

func wordStart(l []rune, col int) int {
	i := col
	for i > 0 && unicode.IsSpace(l[i-1]) {
		i--
	}
	for i > 0 && !unicode.IsSpace(l[i-1]) {
		i--
	}
	return i
}

func wordEnd(l []rune, col int) int {
	i := col
	for i < len(l) && unicode.IsSpace(l[i]) {
		i++
	}
	for i < len(l) && !unicode.IsSpace(l[i]) {
		i++
	}
	return i
}

// visual is one row on the screen of a logical line.
type visual struct {
	line, start, end int
}

// layout breaks the lines into rows of width columns.
func (e *editor) layout(width int) []visual {
	if width < 1 {
		width = 1
	}
	var rows []visual
	for i, l := range e.lines {
		start, used := 0, 0
		for j, r := range l {
			w := runeWidth(r)
			if used+w > width {
				rows = append(rows, visual{line: i, start: start, end: j})
				start, used = j, 0
			}
			used += w
		}
		rows = append(rows, visual{line: i, start: start, end: len(l)})
	}
	return rows
}

func runeWidth(r rune) int {
	if w := ansi.StringWidth(string(r)); w > 0 {
		return w
	}
	return 1
}

// cursorRow is the index of the row the cursor is on.
func (e *editor) cursorRow(rows []visual) int {
	for i, v := range rows {
		if v.line != e.row {
			continue
		}
		last := i+1 == len(rows) || rows[i+1].line != e.row
		if e.col >= v.start && (e.col < v.end || (last && e.col == v.end)) {
			return i
		}
	}
	return len(rows) - 1
}

// rowSegs draws one row of the field, with the cursor as a gold block when
// it is on this row.
func (e *editor) rowSegs(v visual, withCursor bool) []seg {
	text := e.lines[v.line][v.start:v.end]
	if !withCursor || e.row != v.line || e.col < v.start || e.col > v.end {
		return []seg{{text: string(text)}}
	}
	at := e.col - v.start
	caret := style{fg: palette.chao, bg: palette.ouro}
	if plain {
		caret = style{underline: true}
	}
	var segs []seg
	if at > 0 {
		segs = append(segs, seg{text: string(text[:at])})
	}
	if at < len(text) {
		segs = append(segs, seg{text: string(text[at : at+1]), st: caret})
		if at+1 < len(text) {
			segs = append(segs, seg{text: string(text[at+1:])})
		}
	} else {
		segs = append(segs, seg{text: " ", st: caret})
	}
	return segs
}
