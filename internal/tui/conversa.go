package tui

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/MatheusGustav/mister/internal/tool"
)

type entryKind int

const (
	eUser entryKind = iota
	eAnswer
	eTools
	eRecall
	eSaved
	eNotice
	eError
	eTask
)

// entry is one piece of a conversation: a message, an answer, a burst of
// tools, a memory line.
type entry struct {
	kind entryKind
	at   time.Time
	// who labels an answer: "mister" for the host, "thread 3" for a thread.
	who  string
	text string
	// streaming is on while the answer is still arriving.
	streaming bool
	tools     []*toolRun
	notes     []recallNote

	cache    []string
	cacheW   int
	cacheExp bool
	cacheTk  int
	dirty    bool
}

func (e *entry) touch() { e.dirty = true }

type recallNote struct {
	text    string
	written time.Time
	isPast  bool
}

type toolState int

const (
	toolRunning toolState = iota
	toolOK
	toolFailed
)

// toolRun is one tool call on a tool card.
type toolRun struct {
	name    string
	input   json.RawMessage
	started time.Time
	took    time.Duration
	state   toolState
	result  string
	images  int
	// root is the folder of the agent, for the line numbers of a diff.
	root string
}

// conversation is what one agent said and did, as the interface saw it.
type conversation struct {
	entries []*entry
}

func (c *conversation) add(e *entry) *entry {
	e.dirty = true
	c.entries = append(c.entries, e)
	return e
}

func (c *conversation) last() *entry {
	if len(c.entries) == 0 {
		return nil
	}
	return c.entries[len(c.entries)-1]
}

// text adds a piece of an answer: to the answer being written, or to a new
// one after a tool card.
func (c *conversation) text(who, delta string) {
	if l := c.last(); l != nil && l.kind == eAnswer && l.streaming {
		l.text += delta
		l.touch()
		return
	}
	if strings.TrimSpace(delta) == "" {
		return
	}
	c.add(&entry{kind: eAnswer, at: time.Now(), who: who, text: strings.TrimLeft(delta, "\n"), streaming: true})
}

// endText marks the answer being written as finished.
func (c *conversation) endText() {
	for _, e := range c.entries {
		if e.streaming {
			e.streaming = false
			e.text = strings.TrimSpace(e.text)
			e.touch()
		}
	}
}

func (c *conversation) toolCall(call tool.Call, at time.Time, root string) {
	c.endText()
	run := &toolRun{name: call.Name, input: call.Input, started: at, root: root}
	if l := c.last(); l != nil && l.kind == eTools {
		l.tools = append(l.tools, run)
		l.touch()
		return
	}
	c.add(&entry{kind: eTools, at: at, tools: []*toolRun{run}})
}

func (c *conversation) toolResult(call tool.Call, res tool.Result, at time.Time) *toolRun {
	for i := len(c.entries) - 1; i >= 0; i-- {
		e := c.entries[i]
		if e.kind != eTools {
			continue
		}
		for _, run := range e.tools {
			if run.state == toolRunning && run.name == call.Name && string(run.input) == string(call.Input) {
				run.took = at.Sub(run.started)
				run.result = plainText(res.Content)
				run.images = len(res.Images)
				run.state = toolOK
				if res.IsError {
					run.state = toolFailed
				}
				e.touch()
				return run
			}
		}
	}
	return nil
}

// stopRunning marks the tools still running as failed: the turn ended.
func (c *conversation) stopRunning() {
	for _, e := range c.entries {
		for _, run := range e.tools {
			if run.state == toolRunning {
				run.state = toolFailed
				run.result = "interrompido"
				e.touch()
			}
		}
	}
}

// render draws an entry for a width. expanded opens the tool cards.
func (e *entry) render(width int, expanded bool, tick int) []string {
	animated := e.streaming || e.hasRunning()
	if !e.dirty && e.cacheW == width && e.cacheExp == expanded && (!animated || e.cacheTk == tick) && e.cache != nil {
		return e.cache
	}
	var out []string
	switch e.kind {
	case eUser:
		out = e.renderUser(width)
	case eAnswer:
		out = e.renderAnswer(width)
	case eTools:
		out = e.renderTools(width, expanded, tick)
	case eRecall:
		out = e.renderRecall(width)
	case eSaved:
		out = []string{line(width, style{bg: palette.chao}, sg("  ", style{}), tag(gSaved+" gravou", palette.folha, palette.s3), sg("  ", style{}), sg(oneLine(e.text), style{fg: palette.texto, italic: true}))}
	case eNotice:
		out = e.renderPlain(width, palette.apagado)
	case eError:
		out = e.renderPlain(width, palette.coral)
	case eTask:
		out = e.renderTask(width)
	}
	e.cache, e.cacheW, e.cacheExp, e.cacheTk, e.dirty = out, width, expanded, tick, false
	return out
}

func (e *entry) hasRunning() bool {
	for _, run := range e.tools {
		if run.state == toolRunning {
			return true
		}
	}
	return false
}

func (e *entry) renderUser(width int) []string {
	rows := []row{{left: []seg{label("você", palette.ceu), sg("  ", style{}), dim(e.at.Format("15:04"))}}}
	for _, r := range wrapSegs([]seg{sg(e.text, style{})}, width-8) {
		rows = append(rows, row{left: r})
	}
	return blockRows(width, 2, 2, palette.s2, palette.chao, rows)
}

func (e *entry) renderTask(width int) []string {
	rows := []row{{left: []seg{label("host pediu", palette.ceu), sg("  ", style{}), dim(e.at.Format("15:04"))}}}
	for _, r := range wrapSegs([]seg{sg(e.text, style{})}, width-8) {
		rows = append(rows, row{left: r})
	}
	return blockRows(width, 2, 2, palette.s2, palette.chao, rows)
}

func (e *entry) renderAnswer(width int) []string {
	base := style{bg: palette.chao}
	who := e.who
	if who == "" {
		who = "mister"
	}
	color := palette.folha
	if who != "mister" {
		color = palette.ceu
	}
	head := line(width, base, sg("    ", style{}), label(who, color), sg("  ", style{}), dim(e.at.Format("15:04")))
	return append([]string{head}, renderMarkdown(e.text, width, 4, e.streaming)...)
}

func (e *entry) renderRecall(width int) []string {
	base := style{bg: palette.chao}
	var out []string
	for _, n := range e.notes {
		segs := []seg{sg("    ", style{}), tag(gMemory+" lembrou", palette.ouro, palette.s3), sg("  ", style{})}
		info := ""
		if n.isPast {
			info = "  · conversa anterior"
		} else if !n.written.IsZero() {
			info = "  · gravada em " + shortDate(n.written)
		}
		room := width - 18 - textWidth(info)
		segs = append(segs, sg(clip(oneLine(n.text), max(room, 10)), style{fg: palette.texto, italic: true}), dim(info))
		out = append(out, line(width, base, segs...))
	}
	return out
}

func (e *entry) renderPlain(width int, color rgb) []string {
	var out []string
	for _, r := range wrapSegs([]seg{sg(e.text, fg(color))}, width-6) {
		out = append(out, line(width, style{bg: palette.chao}, append([]seg{sg("    ", style{})}, r...)...))
	}
	return out
}

var months = []string{"jan", "fev", "mar", "abr", "mai", "jun", "jul", "ago", "set", "out", "nov", "dez"}

func shortDate(t time.Time) string {
	t = t.Local()
	if t.Year() != time.Now().Year() {
		return fmt.Sprintf("%d %s %d", t.Day(), months[t.Month()-1], t.Year())
	}
	return fmt.Sprintf("%d %s", t.Day(), months[t.Month()-1])
}

// Tool cards.

var toolLabels = map[string]string{
	"ler_arquivo": "ler", "escrever_arquivo": "escrever", "editar_arquivo": "editar", "excluir_arquivo": "excluir",
	"listar_pasta": "listar", "buscar": "buscar", "glob": "glob", "rodar_comando": "terminal", "rodar_pesado": "terminal",
	"tirar_print": "print", "pesquisar_web": "web", "delegar": "delegar", "aguardar_threads": "aguardar",
	"continuar_thread": "continuar", "listar_threads": "threads", "anotar_memoria": "memória", "buscar_memoria": "memória",
	"editar_memoria": "memória", "reescrever_memoria": "memória", "excluir_memoria": "memória", "perguntar_host": "pergunta",
	"perguntar_usuario": "pergunta",
}

func toolLabel(name string) string {
	if l, ok := toolLabels[name]; ok {
		return l
	}
	return name
}

type toolInput struct {
	Comando  string `json:"comando"`
	Caminho  string `json:"caminho"`
	URL      string `json:"url"`
	Tamanho  string `json:"tamanho"`
	Largura  int    `json:"largura"`
	Altura   int    `json:"altura"`
	Padrao   string `json:"padrao"`
	Busca    string `json:"busca"`
	Nome     string `json:"nome"`
	Titulo   string `json:"titulo"`
	Pergunta string `json:"pergunta"`
	Tarefa   string `json:"tarefa"`
	Antigo   string `json:"antigo"`
	Novo     string `json:"novo"`
	Conteudo string `json:"conteudo"`
	Mensagem string `json:"mensagem"`
}

func (r *toolRun) in() toolInput {
	var in toolInput
	_ = json.Unmarshal(r.input, &in)
	return in
}

// target is what the tool acts on, in one line.
func (r *toolRun) target() string {
	in := r.in()
	switch r.name {
	case "tirar_print":
		size := in.Tamanho
		if in.Largura > 0 && in.Altura > 0 {
			size = fmt.Sprintf("%d×%d", in.Largura, in.Altura)
		}
		if size != "" {
			return in.URL + " · " + size
		}
		return in.URL
	case "delegar", "continuar_thread":
		return in.Nome
	}
	for _, v := range []string{in.Comando, in.Caminho, in.URL, in.Padrao, in.Busca, in.Titulo, in.Nome, in.Pergunta} {
		if v != "" {
			return oneLine(v)
		}
	}
	return ""
}

// summary is the short result on the right of the tool's line.
func (r *toolRun) summary(tick int) []seg {
	if r.state == toolRunning {
		if r.name == "tirar_print" {
			return []seg{sg("tirando"+gMore, fg(palette.ceu))}
		}
		return []seg{dim(time.Since(r.started).Round(time.Second).String() + gMore)}
	}
	took := formatTook(r.took)
	switch r.name {
	case "editar_arquivo":
		in := r.in()
		minus, plus := countLines(in.Antigo), countLines(in.Novo)
		if r.state == toolOK {
			return []seg{sg(fmt.Sprintf("+%d", plus), fg(palette.folha)), sg(" ", style{}), sg(fmt.Sprintf("−%d", minus), fg(palette.coral))}
		}
	case "escrever_arquivo":
		if r.state == toolOK {
			return []seg{sg(fmt.Sprintf("+%d", countLines(r.in().Conteudo)), fg(palette.folha))}
		}
	case "rodar_comando", "rodar_pesado":
		if code := exitCode(r.result); code != "" && code != "0" {
			return []seg{sg("código "+code, fg(palette.coral)), dim(" · " + took)}
		}
	case "tirar_print":
		if r.state == toolOK && r.images > 0 {
			return []seg{dim(fmt.Sprintf("%d print%s · %s", r.images, plural(r.images), took))}
		}
	}
	if r.state == toolFailed {
		return []seg{sg("falhou", fg(palette.coral)), dim(" · " + took)}
	}
	return []seg{dim(took)}
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

func formatTook(d time.Duration) string {
	if d < time.Second {
		return fmt.Sprintf("%d ms", d.Milliseconds())
	}
	s := fmt.Sprintf("%.1f s", d.Seconds())
	return strings.Replace(s, ".", ",", 1)
}

func countLines(s string) int {
	if s == "" {
		return 0
	}
	return strings.Count(strings.TrimRight(s, "\n"), "\n") + 1
}

// exitCode reads "[código N, ...]" at the start of a shell result.
func exitCode(result string) string {
	rest, ok := strings.CutPrefix(result, "[código ")
	if !ok {
		return ""
	}
	code, _, _ := strings.Cut(rest, ",")
	return strings.TrimSpace(code)
}

// renderTools draws a tool card: one s1 block for a burst of tools in a row.
func (e *entry) renderTools(width int, expanded bool, tick int) []string {
	inner := width - 4 - 4
	var rows []row
	for _, run := range e.tools {
		var t seg
		lbl := toolLabel(run.name)
		switch run.state {
		case toolRunning:
			t = tag(working(tick)+" "+lbl, palette.ceu, palette.s3)
		case toolOK:
			t = tag(gDone+" "+lbl, palette.folha, palette.s3)
		default:
			t = tag(gFail+" "+lbl, palette.coral, palette.s3)
		}
		right := run.summary(tick)
		room := inner - textWidth(t.text) - 2 - segsWidth(right) - 2
		rows = append(rows, row{left: []seg{t, sg("  ", style{}), sg(clip(run.target(), max(room, 4)), style{})}, right: right})
		rows = append(rows, run.details(inner, expanded)...)
	}
	return blockRows(width, 2, 2, palette.s1, palette.chao, rows)
}

const (
	diffMax   = 8
	outputMax = 5
)

// details are the rows under a tool's line: the diff of an edit, the end of
// a command's output while it runs or when it failed, everything with
// Ctrl+O.
func (r *toolRun) details(width int, expanded bool) []row {
	switch r.name {
	case "editar_arquivo":
		if r.state != toolOK {
			break
		}
		return r.diff(width, expanded)
	case "rodar_comando", "rodar_pesado":
		if r.state == toolOK && !expanded {
			return nil
		}
		return outputRows(r.result, width, expanded)
	case "tirar_print":
		if expanded && r.state == toolOK {
			return outputRows(r.result, width, true)
		}
		return nil
	}
	if r.state == toolFailed {
		return outputRows(r.result, width, expanded)
	}
	if expanded && r.result != "" && r.name != "ler_arquivo" {
		return outputRows(r.result, width, true)
	}
	return nil
}

func outputRows(text string, width int, all bool) []row {
	lines := strings.Split(strings.TrimRight(text, "\n"), "\n")
	if len(lines) > 0 && strings.HasPrefix(lines[0], "[código ") {
		lines = lines[1:]
	}
	var rows []row
	start := 0
	if !all && len(lines) > outputMax {
		start = len(lines) - outputMax
	}
	if all && len(lines) > 200 {
		start = len(lines) - 200
		rows = append(rows, row{left: []seg{dim(fmt.Sprintf("  %s %d linhas antes", gMore, start))}})
	}
	for _, l := range lines[start:] {
		if strings.TrimSpace(l) == "" && len(rows) == 0 {
			continue
		}
		rows = append(rows, row{left: []seg{dim("  " + clip(strings.ReplaceAll(l, "\t", "    "), width-2))}})
	}
	return rows
}

// diff draws the lines an edit took out and put in, with the line numbers
// read back from the file when it can find them.
func (r *toolRun) diff(width int, expanded bool) []row {
	in := r.in()
	old := strings.Split(strings.TrimRight(in.Antigo, "\n"), "\n")
	niu := strings.Split(strings.TrimRight(in.Novo, "\n"), "\n")
	if in.Novo == "" {
		niu = nil
	}
	first := r.lineOf(in.Novo)
	num := func(n int) string {
		if first <= 0 {
			return "     "
		}
		return fmt.Sprintf("%4d ", first+n)
	}
	minus := style{fg: palette.coral, bg: palette.diffMenos}
	plus := style{fg: palette.folha, bg: palette.diffMais}
	var rows []row
	add := func(sign string, l string, n int, st style) {
		text := sign + " " + strings.ReplaceAll(l, "\t", "    ")
		text = clip(text, width-6)
		fill := strings.Repeat(" ", max(width-6-textWidth(text), 0))
		rows = append(rows, row{left: []seg{dim(num(n)), sg(text+fill, st)}})
	}
	total := len(old) + len(niu)
	shown := 0
	for i, l := range old {
		if !expanded && shown == diffMax {
			break
		}
		add("−", l, i, minus)
		shown++
	}
	for i, l := range niu {
		if !expanded && shown == diffMax {
			break
		}
		add("+", l, i, plus)
		shown++
	}
	if shown < total {
		rows = append(rows, row{left: []seg{dim(fmt.Sprintf("     %s mais %d linhas · ctrl+o", gMore, total-shown))}})
	}
	return rows
}

// lineOf finds where a text is in the edited file, from 1; 0 when not found.
func (r *toolRun) lineOf(text string) int {
	in := r.in()
	if text == "" || in.Caminho == "" {
		return 0
	}
	path := in.Caminho
	if !filepath.IsAbs(path) {
		path = filepath.Join(r.root, path)
	}
	data, err := os.ReadFile(path)
	if err != nil || len(data) > 4<<20 {
		return 0
	}
	at := strings.Index(string(data), text)
	if at < 0 {
		return 0
	}
	return strings.Count(string(data[:at]), "\n") + 1
}
