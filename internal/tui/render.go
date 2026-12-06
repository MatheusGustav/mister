// Package tui is the full-screen chat of the Mister, in the Mata look: no
// frames, blocks of color in layers, one column, color as state.
package tui

import (
	"image/color"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"
)

// rgb is a color of the palette. ok false means "not set": the layer below
// shows through.
type rgb struct {
	r, g, b uint8
	ok      bool
}

// colorOf is the color for the terminal's own background.
func colorOf(c rgb) color.Color { return color.RGBA{R: c.r, G: c.g, B: c.b, A: 255} }

func hex(s string) rgb {
	v, err := strconv.ParseUint(strings.TrimPrefix(s, "#"), 16, 32)
	if err != nil {
		return rgb{}
	}
	return rgb{r: uint8(v >> 16), g: uint8(v >> 8), b: uint8(v), ok: true}
}

// style is how a piece of text is drawn. The interface writes the escape
// codes itself: styles nested by a library reset the background of the
// block around them, and blocks are all the Mata has.
type style struct {
	fg, bg    rgb
	bold      bool
	italic    bool
	underline bool
}

func (s style) on(base style) style {
	if !s.fg.ok {
		s.fg = base.fg
	}
	if !s.bg.ok {
		s.bg = base.bg
	}
	return s
}

func (s style) sgr() string {
	if plain {
		return ""
	}
	var b strings.Builder
	b.WriteString("\x1b[0")
	if s.bold {
		b.WriteString(";1")
	}
	if s.italic {
		b.WriteString(";3")
	}
	if s.underline {
		b.WriteString(";4")
	}
	if s.fg.ok {
		b.WriteString(";38;2;" + strconv.Itoa(int(s.fg.r)) + ";" + strconv.Itoa(int(s.fg.g)) + ";" + strconv.Itoa(int(s.fg.b)))
	}
	if s.bg.ok {
		b.WriteString(";48;2;" + strconv.Itoa(int(s.bg.r)) + ";" + strconv.Itoa(int(s.bg.g)) + ";" + strconv.Itoa(int(s.bg.b)))
	}
	b.WriteString("m")
	return b.String()
}

const reset = "\x1b[0m"

// seg is a piece of a line in one style.
type seg struct {
	text string
	st   style
}

func sg(text string, st style) seg { return seg{text: text, st: st} }

func textWidth(s string) int { return ansi.StringWidth(s) }

// line draws segments over a base style and fills the rest of the width with
// the base background. What does not fit is cut.
func line(width int, base style, segs ...seg) string {
	var b strings.Builder
	used := 0
	for _, s := range segs {
		if s.text == "" {
			continue
		}
		text := visible(s.text)
		w := textWidth(text)
		if used+w > width {
			text = ansi.Truncate(text, width-used, "")
			w = textWidth(text)
		}
		if w == 0 {
			continue
		}
		b.WriteString(s.st.on(base).sgr())
		b.WriteString(text)
		used += w
		if used >= width {
			break
		}
	}
	if used < width {
		b.WriteString(base.sgr())
		b.WriteString(strings.Repeat(" ", width-used))
	}
	if !plain {
		b.WriteString(reset)
	}
	return b.String()
}

// lineRight draws left segments and, flush right, right segments.
func lineRight(width int, base style, left []seg, right []seg) string {
	rw := 0
	for _, s := range right {
		rw += textWidth(s.text)
	}
	lw := 0
	for _, s := range left {
		lw += textWidth(s.text)
	}
	if lw+rw+1 > width {
		// Not enough room: the right side goes first.
		if rw >= width {
			return line(width, base, right...)
		}
		segs := cutSegs(left, width-rw-1)
		segs = append(segs, sg(" ", base))
		return line(width, base, append(segs, right...)...)
	}
	segs := append([]seg{}, left...)
	segs = append(segs, sg(strings.Repeat(" ", width-lw-rw), base))
	return line(width, base, append(segs, right...)...)
}

// cutSegs keeps the first width columns of the segments.
func cutSegs(segs []seg, width int) []seg {
	var out []seg
	used := 0
	for _, s := range segs {
		w := textWidth(s.text)
		if used+w > width {
			if rest := width - used; rest > 0 {
				out = append(out, seg{text: ansi.Truncate(s.text, rest, ""), st: s.st})
			}
			return out
		}
		out = append(out, s)
		used += w
	}
	return out
}

// halfTop and halfBottom are the half lines of background above and below
// a block: ▄ and ▀ in the block's color over the color behind it.
func halfTop(width int, block, behind rgb) string {
	if plain {
		return strings.Repeat(" ", width)
	}
	return line(width, style{fg: block, bg: behind}, sg(strings.Repeat("▄", width), style{}))
}

func halfBottom(width int, block, behind rgb) string {
	if plain {
		return strings.Repeat(" ", width)
	}
	return line(width, style{fg: block, bg: behind}, sg(strings.Repeat("▀", width), style{}))
}

// row is a line of a block: segments on the left and, on some, on the right.
type row struct {
	left, right []seg
}

// blockRows draws rows as a block of color: half a line of its background
// above and below, a margin of pad columns inside, and margin columns of the
// color behind on each side.
func blockRows(width, margin, pad int, bg, behind rgb, rows []row) []string {
	inner := width - 2*margin
	if inner < 1 {
		return nil
	}
	out := make([]string, 0, len(rows)+2)
	side := strings.Repeat(" ", margin)
	behindSt := style{bg: behind}
	wrap := func(s string) string {
		if margin == 0 {
			return s
		}
		return behindSt.sgr() + side + s + behindSt.sgr() + side + resetIf()
	}
	out = append(out, wrap(halfTop(inner, bg, behind)))
	base := style{fg: palette.texto, bg: bg}
	padding := sg(strings.Repeat(" ", pad), base)
	for _, r := range rows {
		left := append([]seg{padding}, r.left...)
		right := append(append([]seg{}, r.right...), padding)
		out = append(out, wrap(lineRight(inner, base, left, right)))
	}
	out = append(out, wrap(halfBottom(inner, bg, behind)))
	return out
}

func resetIf() string {
	if plain {
		return ""
	}
	return reset
}

// blank is an empty line of the screen's ground.
func blank(width int) string {
	return line(width, style{bg: palette.chao})
}

// wrapSegs breaks styled text into lines of at most width columns, at
// spaces when it can.
func wrapSegs(segs []seg, width int) [][]seg {
	if width < 1 {
		width = 1
	}
	type word struct {
		parts []seg
		w     int
		space bool
	}
	var words []word
	for _, s := range segs {
		for _, piece := range splitKeep(s.text) {
			if piece == "\n" {
				words = append(words, word{parts: []seg{{text: "\n"}}})
				continue
			}
			isSpace := strings.TrimLeft(piece, " ") == ""
			w := textWidth(piece)
			// Pieces of the same word in different styles stay together.
			if !isSpace && len(words) > 0 && !words[len(words)-1].space && words[len(words)-1].parts[0].text != "\n" {
				last := &words[len(words)-1]
				last.parts = append(last.parts, seg{text: piece, st: s.st})
				last.w += w
				continue
			}
			words = append(words, word{parts: []seg{{text: piece, st: s.st}}, w: w, space: isSpace})
		}
	}

	var lines [][]seg
	var cur []seg
	used := 0
	flush := func() {
		// Spaces at the end of a line do not count.
		for len(cur) > 0 && strings.TrimLeft(cur[len(cur)-1].text, " ") == "" {
			cur = cur[:len(cur)-1]
		}
		lines = append(lines, cur)
		cur, used = nil, 0
	}
	for _, w := range words {
		switch {
		case len(w.parts) == 1 && w.parts[0].text == "\n":
			flush()
		case w.space:
			if used == 0 {
				continue
			}
			if used+w.w > width {
				flush()
				continue
			}
			cur = append(cur, w.parts...)
			used += w.w
		case used+w.w <= width:
			cur = append(cur, w.parts...)
			used += w.w
		case w.w <= width:
			flush()
			cur = append(cur, w.parts...)
			used = w.w
		default:
			// A word longer than the line is cut where it ends.
			for _, p := range w.parts {
				text := p.text
				for text != "" {
					room := width - used
					if room <= 0 {
						flush()
						room = width
					}
					piece := ansi.Truncate(text, room, "")
					if piece == "" {
						_, size := utf8.DecodeRuneInString(text)
						piece = text[:size]
					}
					cur = append(cur, seg{text: piece, st: p.st})
					used += textWidth(piece)
					text = text[len(piece):]
				}
			}
		}
	}
	if len(cur) > 0 || len(lines) == 0 {
		flush()
	}
	return lines
}

// splitKeep splits text into words, runs of spaces and line breaks, keeping
// all of them.
func splitKeep(text string) []string {
	var out []string
	start := 0
	kind := -1 // 0 word, 1 space
	for i, r := range text {
		k := 0
		switch r {
		case ' ':
			k = 1
		case '\n':
			if i > start {
				out = append(out, text[start:i])
			}
			out = append(out, "\n")
			start = i + 1
			kind = -1
			continue
		}
		if kind != -1 && k != kind {
			out = append(out, text[start:i])
			start = i
		}
		kind = k
	}
	if start < len(text) {
		out = append(out, text[start:])
	}
	return out
}

// clip cuts plain text to width columns, with … when cut.
func clip(text string, width int) string {
	if width <= 0 {
		return ""
	}
	if textWidth(text) <= width {
		return text
	}
	return ansi.Truncate(text, width, "…")
}

// plainText takes out of what agents and commands print what would break the
// screen: terminal codes, tabs and the lines a carriage return writes over.
func plainText(text string) string {
	text = ansi.Strip(strings.ReplaceAll(text, "\r\n", "\n"))
	lines := strings.Split(text, "\n")
	for i, l := range lines {
		l = strings.TrimRight(l, "\r")
		if j := strings.LastIndexByte(l, '\r'); j >= 0 {
			l = l[j+1:]
		}
		l = strings.ReplaceAll(l, "\t", "    ")
		lines[i] = strings.Map(func(r rune) rune {
			if r < ' ' || r == 0x7f {
				return -1
			}
			return r
		}, l)
	}
	return strings.Join(lines, "\n")
}

// visible shows the control characters of text as symbols, so what an agent
// wrote can neither hide part of itself nor drive the terminal: a command on
// the permission card is drawn whole.
func visible(text string) string {
	if !strings.ContainsFunc(text, isControl) {
		return text
	}
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\t':
			return ' '
		case r < ' ':
			return 0x2400 + r
		case r == 0x7f:
			return 0x2421
		case isControl(r):
			return '\uFFFD'
		}
		return r
	}, text)
}

func isControl(r rune) bool { return r < ' ' || (r >= 0x7f && r < 0xa0) }

// oneLine joins the lines of text with spaces.
func oneLine(text string) string {
	return strings.Join(strings.Fields(text), " ")
}
