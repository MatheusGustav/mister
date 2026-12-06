package tui

import (
	"regexp"
	"strings"
	"unicode"
)

var (
	mdHeading = regexp.MustCompile(`^(#{1,6})\s+(.*)$`)
	mdBullet  = regexp.MustCompile(`^(\s*)[-*+]\s+(.*)$`)
	mdOrdered = regexp.MustCompile(`^(\s*)(\d+)[.)]\s+(.*)$`)
	mdQuote   = regexp.MustCompile(`^\s*>\s?(.*)$`)
	mdRule    = regexp.MustCompile(`^\s*([-*_]\s*){3,}$`)
	mdFence   = regexp.MustCompile("^\\s*(```|~~~)\\s*([^`\\s]*)")
)

// renderMarkdown draws an answer of the agents: titles bold in gold, lists
// with leaf-green dots, inline code on s1 in gold, code blocks as s1 blocks
// with the language on the right. indent is the columns before the text.
// With cursor, a gold block ends the text: the answer is still arriving.
// A code block still open is drawn as code until it closes.
func renderMarkdown(text string, width, indent int, cursor bool) []string {
	base := style{fg: palette.texto, bg: palette.chao}
	// Two columns of margin on the right, as on the left of the screen.
	inner := width - indent - 2
	if inner < 10 {
		inner = 10
	}
	pad := sg(strings.Repeat(" ", indent), base)

	// Each entry is a row of text, or lines already drawn (code, blanks).
	type entry struct {
		segs  []seg
		drawn []string
	}
	var entries []entry
	addRows := func(rows [][]seg) {
		for _, r := range rows {
			entries = append(entries, entry{segs: r})
		}
	}

	lines := strings.Split(strings.TrimRight(text, "\n"), "\n")
	lastBlank := true
	for i := 0; i < len(lines); i++ {
		l := lines[i]
		if m := mdFence.FindStringSubmatch(l); m != nil {
			fence, lang := m[1], m[2]
			var code []string
			j := i + 1
			for ; j < len(lines); j++ {
				if strings.HasPrefix(strings.TrimSpace(lines[j]), fence) {
					break
				}
				code = append(code, lines[j])
			}
			entries = append(entries, entry{drawn: codeBlock(code, lang, width, indent)})
			i = j
			lastBlank = false
			continue
		}
		if strings.TrimSpace(l) == "" {
			if !lastBlank {
				entries = append(entries, entry{drawn: []string{blank(width)}})
			}
			lastBlank = true
			continue
		}
		lastBlank = false
		switch {
		case mdHeading.MatchString(l):
			m := mdHeading.FindStringSubmatch(l)
			addRows(wrapSegs(inline(m[2], bold(palette.ouro)), inner))
		case mdRule.MatchString(l):
			addRows([][]seg{{dim(strings.Repeat("· ", min(inner/2, 20)))}})
		case mdBullet.MatchString(l):
			m := mdBullet.FindStringSubmatch(l)
			depth := len(strings.ReplaceAll(m[1], "\t", "  ")) / 2
			addRows(listItem(sg(gItem+" ", fg(palette.folha)), inline(m[2], style{}), inner, depth))
		case mdOrdered.MatchString(l):
			m := mdOrdered.FindStringSubmatch(l)
			depth := len(strings.ReplaceAll(m[1], "\t", "  ")) / 2
			addRows(listItem(sg(m[2]+". ", fg(palette.folha)), inline(m[3], style{}), inner, depth))
		case mdQuote.MatchString(l):
			m := mdQuote.FindStringSubmatch(l)
			rows := wrapSegs(inline(m[1], style{fg: palette.apagado, italic: true}), inner-2)
			for k := range rows {
				rows[k] = append([]seg{sg("  ", style{})}, rows[k]...)
			}
			addRows(rows)
		default:
			addRows(wrapSegs(inline(l, style{}), inner))
		}
	}

	if cursor {
		caret := sg(" ", style{bg: palette.ouro})
		if plain {
			caret = sg("_", style{})
		}
		n := len(entries)
		if n > 0 && entries[n-1].drawn == nil && segsWidth(entries[n-1].segs) < inner {
			entries[n-1].segs = append(entries[n-1].segs, caret)
		} else {
			entries = append(entries, entry{segs: []seg{caret}})
		}
	}

	var out []string
	for _, e := range entries {
		if e.drawn != nil {
			out = append(out, e.drawn...)
			continue
		}
		out = append(out, line(width, base, append([]seg{pad}, e.segs...)...))
	}
	return out
}

func segsWidth(segs []seg) int {
	w := 0
	for _, s := range segs {
		w += textWidth(s.text)
	}
	return w
}

// listItem wraps an item with its marker on the first line and the text of
// the other lines under the text of the first.
func listItem(marker seg, segs []seg, width, depth int) [][]seg {
	indent := strings.Repeat("  ", depth)
	hang := textWidth(indent) + textWidth(marker.text)
	rows := wrapSegs(segs, max(width-hang, 8))
	for i := range rows {
		if i == 0 {
			rows[i] = append([]seg{sg(indent, style{}), marker}, rows[i]...)
		} else {
			rows[i] = append([]seg{sg(strings.Repeat(" ", hang), style{})}, rows[i]...)
		}
	}
	return rows
}

// codeBlock draws code on an s1 block, the language dim at the right of the
// first row. Long lines are cut, not wrapped: code reads by its lines.
func codeBlock(code []string, lang string, width, indent int) []string {
	inner := width - indent - 2
	if inner < 10 {
		inner = 10
	}
	var rows []row
	for i, c := range code {
		c = strings.ReplaceAll(c, "\t", "    ")
		r := row{left: []seg{sg(clip(c, inner-4-textWidth(lang)-1), fg(palette.texto))}}
		if i == 0 && lang != "" {
			r.right = []seg{dim(lang)}
		}
		rows = append(rows, r)
	}
	if len(rows) == 0 {
		rows = append(rows, row{right: []seg{dim(lang)}})
	}
	lines := blockRows(inner, 0, 2, palette.s1, palette.chao, rows)
	pad := strings.Repeat(" ", indent)
	ground := style{bg: palette.chao}.sgr()
	right := strings.Repeat(" ", max(width-indent-inner, 0))
	for i := range lines {
		lines[i] = ground + pad + lines[i] + ground + right + resetIf()
	}
	return lines
}

// inline turns the marks inside a line into styles: `code`, **bold**,
// *italic*, [links](url).
func inline(text string, base style) []seg {
	var out []seg
	var cur strings.Builder
	st := base
	flush := func() {
		if cur.Len() > 0 {
			out = append(out, seg{text: cur.String(), st: st})
			cur.Reset()
		}
	}
	r := []rune(text)
	for i := 0; i < len(r); i++ {
		c := r[i]
		switch {
		case c == '`':
			end := indexRune(r, i+1, '`')
			if end < 0 {
				cur.WriteRune(c)
				continue
			}
			flush()
			code := style{fg: palette.ouro, bg: palette.s1}
			out = append(out, seg{text: " " + string(r[i+1:end]) + " ", st: code})
			i = end
		case (c == '*' || c == '_') && i+1 < len(r) && r[i+1] == c:
			end := indexPair(r, i+2, c)
			if end < 0 || end == i+2 {
				cur.WriteRune(c)
				continue
			}
			flush()
			b := base
			b.bold = true
			out = append(out, inline(string(r[i+2:end]), b)...)
			i = end + 1
		case (c == '*' || c == '_') && i+1 < len(r) && !unicode.IsSpace(r[i+1]) && (i == 0 || !isWordRune(r[i-1])):
			end := indexRune(r, i+1, c)
			if end < 0 || end == i+1 || unicode.IsSpace(r[end-1]) || (end+1 < len(r) && isWordRune(r[end+1])) {
				cur.WriteRune(c)
				continue
			}
			flush()
			it := base
			it.italic = true
			out = append(out, inline(string(r[i+1:end]), it)...)
			i = end
		case c == '~' && i+1 < len(r) && r[i+1] == '~':
			end := indexPair(r, i+2, '~')
			if end < 0 {
				cur.WriteRune(c)
				continue
			}
			flush()
			out = append(out, inline(string(r[i+2:end]), base)...)
			i = end + 1
		case c == '[':
			close := indexRune(r, i+1, ']')
			if close < 0 || close+1 >= len(r) || r[close+1] != '(' {
				cur.WriteRune(c)
				continue
			}
			end := indexRune(r, close+2, ')')
			if end < 0 {
				cur.WriteRune(c)
				continue
			}
			flush()
			link := base
			link.fg, link.underline = palette.ceu, true
			out = append(out, seg{text: string(r[i+1 : close]), st: link})
			i = end
		default:
			cur.WriteRune(c)
		}
	}
	flush()
	return out
}

func isWordRune(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }

func indexRune(r []rune, from int, c rune) int {
	for i := from; i < len(r); i++ {
		if r[i] == c {
			return i
		}
	}
	return -1
}

func indexPair(r []rune, from int, c rune) int {
	for i := from; i+1 < len(r); i++ {
		if r[i] == c && r[i+1] == c {
			return i
		}
	}
	return -1
}
