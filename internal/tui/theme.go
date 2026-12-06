package tui

import "strings"

// palette is the Mata theme: every color has one fixed role.
var palette = struct {
	chao, s1, s2, s3, fila    rgb
	texto, apagado, apagadoS3 rgb
	ouro, folha, coral, ceu   rgb
	diffMenos, diffMais       rgb
}{
	chao:      hex("#0E1814"),
	s1:        hex("#16241E"),
	s2:        hex("#1F3129"),
	s3:        hex("#2A4136"),
	fila:      hex("#121E19"),
	texto:     hex("#E4ECDF"),
	apagado:   hex("#94AB9E"),
	apagadoS3: hex("#A9BDB1"),
	ouro:      hex("#E9C46A"),
	folha:     hex("#A2D892"),
	coral:     hex("#F4967A"),
	ceu:       hex("#8BCFE0"),
	diffMenos: hex("#3A2420"),
	diffMais:  hex("#1E3A26"),
}

// plain is set with NO_COLOR: no escape codes at all, and every label in
// brackets so the blocks still read without their colors.
var plain bool

// Glyphs of the Mata.
const (
	gMark    = "◈"
	gField   = "›"
	gWorking = "◉"
	gIdle    = "○"
	gMemory  = "◇"
	gSaved   = "◆"
	gDone    = "✓"
	gFail    = "✗"
	gItem    = "●"
	gBar     = "█"
	gMore    = "…"
)

var sparks = []rune("▁▂▃▄▅▆▇")

// Styles used everywhere.
func fg(c rgb) style        { return style{fg: c} }
func bold(c rgb) style      { return style{fg: c, bold: true} }
func on(f, b rgb) style     { return style{fg: f, bg: b} }
func boldOn(f, b rgb) style { return style{fg: f, bg: b, bold: true} }

// label is an etiqueta: bold ground-colored text on a colored background,
// one space each side. Without colors it becomes [text].
func label(text string, bg rgb) seg {
	if plain {
		return seg{text: "[" + strings.TrimSpace(text) + "]"}
	}
	return seg{text: " " + text + " ", st: boldOn(palette.chao, bg)}
}

// tag is a label with colored text over another background, as the memory
// and tool tags are drawn.
func tag(text string, f, b rgb) seg {
	if plain {
		return seg{text: "[" + strings.TrimSpace(text) + "]"}
	}
	return seg{text: " " + text + " ", st: style{fg: f, bg: b}}
}

// key draws the name of a key in the footer: bright over the dim text.
func key(text string) seg { return seg{text: text, st: bold(palette.texto)} }

func dim(text string) seg { return seg{text: text, st: fg(palette.apagado)} }

// working is the glyph of something in progress: it alternates every tick.
func working(tick int) string {
	if tick%2 == 1 {
		return gIdle
	}
	return gWorking
}
