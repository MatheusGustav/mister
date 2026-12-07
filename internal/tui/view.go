package tui

import (
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/MatheusGustav/mister/internal/agent"
	"github.com/MatheusGustav/mister/internal/permission"
)

const (
	minWidth  = 80
	minHeight = 24
	fieldMax  = 6
)

func (m *Model) View() tea.View {
	screen := m.render()
	m.frame = strings.Split(screen, "\n")
	if m.sel.on && !plain {
		screen = m.highlight()
	}
	v := tea.NewView(screen)
	v.AltScreen = true
	v.MouseMode = tea.MouseModeCellMotion
	v.WindowTitle = "mister · " + homeShort(m.opts.Project)
	if !plain {
		v.BackgroundColor = colorOf(palette.chao)
	}
	return v
}

func (m *Model) render() string {
	m.fieldAt = fieldPlace{}
	if m.quitting {
		return ""
	}
	w, h := m.w, m.h
	if w == 0 || h == 0 {
		return ""
	}
	if w < minWidth || h < minHeight {
		msg := fmt.Sprintf("terminal pequeno demais (mínimo %d×%d)", minWidth, minHeight)
		var out []string
		for i := 0; i < h; i++ {
			if i == h/2 {
				out = append(out, line(w, style{fg: palette.texto, bg: palette.chao}, sg(strings.Repeat(" ", max((w-textWidth(msg))/2, 0)), style{}), sg(msg, style{})))
			} else {
				out = append(out, blank(w))
			}
		}
		return strings.Join(out, "\n")
	}

	top := m.viewBar()
	field := m.viewField()
	foot := []string{m.viewFooter()}
	var work []string
	if l := m.viewWorkLine(); l != "" {
		work = []string{l}
	}
	var over []string
	if (m.screen == scrConversa || m.screen == scrThread) && len(m.threads) > 0 {
		// The tabs of the host and the threads stay above the field.
		over = append(over, blank(w), m.threadStrip())
	}
	switch {
	case m.perm != nil:
		over = append(over, m.viewPerm(h-len(top)-len(field)-len(foot)-len(work)-len(over)-3)...)
	case m.quest != nil:
		over = append(over, m.viewQuest()...)
	case m.drawer.open:
		over = append(over, m.viewDrawer()...)
	}
	middle := h - len(top) - len(field) - len(foot) - len(work) - len(over)
	if middle < 3 {
		// The card or the drawer gives way first: the card from its top, so
		// the keys to answer stay.
		if cut := 3 - middle; m.perm != nil || m.quest != nil {
			over = over[min(cut, len(over)):]
		} else {
			over = over[:max(len(over)-cut, 0)]
		}
		middle = h - len(top) - len(field) - len(foot) - len(work) - len(over)
	}

	var body []string
	switch m.screen {
	case scrThread:
		body = m.viewConversation(m.threadID, middle)
	case scrMemoria:
		body = m.viewMemory(middle)
	case scrAjuda:
		body = m.viewHelp(middle)
	default:
		if !m.started && len(m.conv(agent.HostID).entries) == 0 {
			body = m.viewStart(middle)
		} else {
			body = m.viewConversation(agent.HostID, middle)
		}
	}
	body = fit(body, middle, w)

	out := make([]string, 0, h)
	out = append(out, top...)
	out = append(out, body...)
	out = append(out, over...)
	out = append(out, work...)
	m.fieldAt.top, m.fieldAt.bottom = len(out), len(out)+len(field)-1
	out = append(out, field...)
	out = append(out, foot...)
	return strings.Join(fit(out, h, w), "\n")
}

// viewBar is the top bar: the mark, where we are, the branch and the mode;
// on the right, the model, the context used and the cache rate.
func (m *Model) viewBar() []string {
	w := m.w
	meta, stats := m.opts.Runtime.HostInfo()
	base := style{fg: palette.texto, bg: palette.s1}
	left := []seg{sg("  ", style{}), label(gMark+" mister", palette.ouro), sg("  ", style{})}
	switch m.screen {
	case scrMemoria:
		left = append(left, sg("memória", style{}))
	case scrAjuda:
		left = append(left, sg("ajuda", style{}))
	case scrThread:
		left = append(left, sg(fmt.Sprintf("thread %d · %s", m.threadNumber(m.threadID), m.threadID), style{}))
	default:
		left = append(left, sg(homeShort(m.opts.Project), style{}))
		if meta.Branch != "" {
			left = append(left, sg("  ", style{}), sg(meta.Branch, fg(palette.folha)))
		}
	}
	if m.opts.Gate != nil {
		mode := m.opts.Gate.Mode()
		st := bold(palette.ouro)
		if mode == permission.Ask {
			st = fg(palette.apagado)
		}
		left = append(left, sg("  ", style{}), sg("modo "+mode.String(), st))
	}
	var right []seg
	if m.screen == scrThread {
		for _, t := range m.threads {
			if t.ID == m.threadID {
				right = []seg{dim(fmt.Sprintf("%s · %s · %s", elapsed(t), agent.FormatBytes(uint64(t.Stats.HistoryBytes)), homeShort(t.Root)))}
			}
		}
	} else {
		ctxPct := 0
		if c := m.opts.Runtime.CompactTokens(); c > 0 {
			ctxPct = int(stats.ContextTokens * 100 / int64(c))
		}
		right = []seg{dim(fmt.Sprintf("%s · contexto %d%% · cache %d%%", meta.Model, ctxPct, cacheRate(stats)))}
	}
	right = append(right, sg("  ", style{}))
	return []string{lineRight(w, base, left, right), halfBottom(w, palette.s1, palette.chao)}
}

// viewField is the field where the user writes: up to six rows, then it
// scrolls inside.
func (m *Model) viewField() []string {
	w := m.w
	inner := w - 4 - 4 - 2
	rows := m.ed.layout(inner)
	cur := m.ed.cursorRow(rows)
	start := 0
	if len(rows) > fieldMax {
		start = min(max(cur-fieldMax+1, 0), len(rows)-fieldMax)
	}
	focus := !(m.screen == scrMemoria && !m.mem.editing) && !m.tabs
	// The text starts after the margin, the padding and the mark of the field.
	m.fieldAt = fieldPlace{x: 2 + 2 + 2, rows: rows, first: start, n: min(start+fieldMax, len(rows)) - start, shown: !m.ed.Empty()}
	var out []row
	for i := start; i < min(start+fieldMax, len(rows)); i++ {
		prefix := sg("  ", style{})
		if i == 0 {
			prefix = sg(gField+" ", fg(palette.ouro))
		}
		segs := m.ed.rowSegs(rows[i], focus)
		if m.ed.Empty() {
			hint := "Escreva ao Mister" + gMore
			switch {
			case m.screen == scrThread:
				hint = fmt.Sprintf("Escreva à thread %d%s", m.threadNumber(m.threadID), gMore)
			case m.mem.editing && m.screen == scrMemoria:
				hint = "texto da nota · enter salva · esc cancela"
			}
			caret := sg(" ", style{bg: palette.ouro})
			if plain || !focus {
				caret = sg("", style{})
			}
			segs = []seg{caret, dim(hint)}
		}
		var right []seg
		if i == start && m.ed.searching {
			right = []seg{dim("busca no histórico · ctrl+r de novo")}
		}
		out = append(out, row{left: append([]seg{prefix}, segs...), right: right})
	}
	return blockRows(w, 2, 2, palette.s2, palette.chao, out)
}

// viewWorkLine shows that the host works, or a notice for a few seconds.
func (m *Model) viewWorkLine() string {
	w := m.w
	base := style{bg: palette.chao}
	if m.flash != "" && time.Now().Before(m.flashUntil) {
		return line(w, base, sg("  ", style{}), sg(m.flash, fg(palette.texto)))
	}
	if m.perm != nil {
		return line(w, base, sg("  ", style{}), sg(gMemory, fg(palette.ouro)), dim(fmt.Sprintf(" parado esperando permissão · %s · as outras threads seguem", time.Since(m.perm.at).Round(time.Second))))
	}
	if m.quest != nil {
		return line(w, base, sg("  ", style{}), sg(gMemory, fg(palette.ouro)), dim(fmt.Sprintf(" parado esperando sua resposta · %s · as outras threads seguem", time.Since(m.quest.at).Round(time.Second))))
	}
	if m.working {
		took := time.Since(m.turnStart).Round(time.Second)
		if m.screen == scrThread {
			// Here Esc stops the open thread, not the host.
			return line(w, base, sg("  ", style{}), sg(working(m.tick), fg(palette.ouro)), dim(fmt.Sprintf(" host trabalhando · %s", took)))
		}
		return line(w, base, sg("  ", style{}), sg(working(m.tick), fg(palette.ouro)), dim(fmt.Sprintf(" trabalhando · %s · ", took)), key("esc"), dim(" para parar"))
	}
	return ""
}

// viewFooter shows the keys that work now and how things are going.
//
// On the left go the keys, a pair of key and meaning each; the last pairs
// give way when the right side needs the room. On the right: in an open
// thread, what it does, for how long and the size of its conversation; on
// the other screens, the memory of the Mister against its ceiling. The
// permission card, the drawer and the tabs keep the whole line for their
// keys.
func (m *Model) viewFooter() string {
	w := m.w
	type hint struct{ k, d string }
	var hints []hint
	var right []seg
	switch {
	case m.tabs:
		hints = []hint{{"←→", "escolher"}, {"enter", "abrir"}, {"esc", "volta ao campo"}}
	case m.perm != nil:
		hints = []hint{{"enter", "aprova"}, {"esc", "nega"}}
		if !m.ed.Empty() {
			left := []seg{sg("  ", style{}), dim("com texto no campo, "), key("enter"), dim(" envia a mensagem e o pedido continua esperando")}
			return line(w, style{bg: palette.chao}, left...)
		}
	case m.quest != nil:
		if m.questTyped() != "" {
			left := []seg{sg("  ", style{}), dim("com texto no campo, "), key("enter"), dim(" responde com ele")}
			return line(w, style{bg: palette.chao}, left...)
		}
		if m.quest.q.Multi {
			hints = []hint{{"↑↓", "escolher"}, {"espaço", "marca"}, {"enter", "confirma"}, {"esc", "dispensa"}}
		} else {
			hints = []hint{{"↑↓", "escolher"}, {"enter", "responde"}, {"esc", "dispensa"}}
		}
	case m.drawer.open && (m.drawer.kind == drawerModels || m.drawer.kind == drawerEfforts):
		hints = []hint{{"↑↓", "escolher"}, {"enter", "troca"}, {"esc", "fecha"}}
	case m.drawer.open && m.drawer.kind == drawerConfig:
		hints = []hint{{"↑↓", "escolher"}, {"enter", "grava"}, {"esc", "fecha"}}
	case m.drawer.open:
		hints = []hint{{"↑↓", "escolher"}, {"tab", "completar"}, {"enter", "executar"}, {"esc", "fecha"}}
	case m.screen == scrThread:
		hints = []hint{{"esc", "para a thread"}, {"↑", "abas"}, {"enter", "envia à thread"}}
	case m.screen == scrMemoria:
		hints = []hint{{"↑↓", "escolher"}, {"tab", "filtro"}, {"ctrl+n", "nova"}, {"esc", "volta"}}
	case m.screen == scrAjuda:
		hints = []hint{{"? ou esc", "fecha"}}
	default:
		hints = []hint{{"/", "comandos"}}
		if len(m.threads) > 0 {
			hints = append(hints, hint{"↑", "abas"})
		}
		hints = append(hints, hint{"@", "arquivo"}, hint{"#", "lembrar"}, hint{"!", "terminal"}, hint{"?", "ajuda"})
	}
	segsOf := func(hints []hint) []seg {
		segs := []seg{sg("  ", style{})}
		for i, h := range hints {
			if i > 0 {
				segs = append(segs, dim("   "))
			}
			segs = append(segs, key(h.k), dim(" "+h.d))
		}
		return segs
	}
	if m.perm == nil && m.quest == nil && !m.drawer.open && !m.tabs {
		// Room for the right side: the line, less the first pair, the gap
		// between the sides and the margin on the right.
		room := w - segsWidth(segsOf(hints[:1])) - 3 - 2
		if m.screen == scrThread {
			right = m.threadFooter(room)
		} else {
			right = m.memoryFooter()
		}
		if len(right) > 0 {
			right = append(right, sg("  ", style{}))
		}
	}
	for len(hints) > 1 && segsWidth(segsOf(hints))+3+segsWidth(right) > w {
		hints = hints[:len(hints)-1]
	}
	return lineRight(w, style{bg: palette.chao}, segsOf(hints), right)
}

// meter is a bar of cells cells filled to pct percent, gold above 80%.
func meter(pct, cells int) []seg {
	pct = min(max(pct, 0), 100)
	filled := pct * cells / 100
	color := palette.folha
	if pct > 80 {
		color = palette.ouro
	}
	return []seg{sg(strings.Repeat(gBar, filled), fg(color)), sg(strings.Repeat("░", cells-filled), fg(palette.s3))}
}

// memoryFooter is the memory the Mister holds, with a bar against its
// ceiling when there is one.
func (m *Model) memoryFooter() []seg {
	used, limit := m.memUsed, m.memLimit
	if limit == 0 {
		return []seg{dim("memória " + agent.FormatBytes(used) + " · sem teto")}
	}
	segs := []seg{dim("memória ")}
	segs = append(segs, meter(int(min(used, limit)*100/limit), 10)...)
	return append(segs, dim(" "+agent.FormatBytes(used)+" de "+agent.FormatBytes(limit)))
}

// threadFooter is what the open thread does, for how long, and how big its
// conversation is: a bar up to the size at which it gets summed up, and the
// bytes of its history when they fit. It takes at most room columns; what
// the thread does is cut first.
func (m *Model) threadFooter(room int) []seg {
	t, ok := m.threadInfo(m.threadID)
	if !ok {
		return nil
	}
	glyph, color := tabLook(t)
	var what string
	switch stateOf(t) {
	case tabRunning:
		glyph = working(m.tick)
		what = m.currentTool(t.ID)
	case tabWaiting:
		color = palette.ouro
		what = "esperando resposta do host"
	case tabQueued:
		color = palette.ouro
		why, _ := queueWhy(t.Report)
		what = "na fila · " + why
	case tabDone:
		what = "concluída"
	case tabFailed:
		what = "caiu"
		if t.Status == agent.StatusInterrupted {
			what = "parou"
		}
	}
	var tail []seg
	if e := elapsed(t); e != "" {
		tail = append(tail, dim(" · "+e))
	}
	pct := 0
	if c := m.opts.Runtime.CompactTokens(); c > 0 {
		pct = int(t.Stats.ContextTokens * 100 / int64(c))
	}
	tail = append(tail, dim(" · conversa "))
	tail = append(tail, meter(pct, 10)...)
	tail = append(tail, dim(fmt.Sprintf(" %d%%", pct)))
	if t.Stats.HistoryBytes > 0 {
		bytes := dim(" · " + agent.FormatBytes(uint64(t.Stats.HistoryBytes)))
		if 2+textWidth(what)+segsWidth(tail)+textWidth(bytes.text) <= room {
			tail = append(tail, bytes)
		}
	}
	whatW := room - 2 - segsWidth(tail)
	if whatW < 6 {
		what = ""
	} else {
		what = clip(what, whatW)
	}
	out := []seg{sg(glyph, fg(color))}
	if what != "" {
		out = append(out, sg(" "+what, style{}))
	}
	return append(out, tail...)
}

// viewConversation draws an agent's conversation, from its end unless the
// user scrolled up.
func (m *Model) viewConversation(id string, height int) []string {
	w := m.w
	c := m.conv(id)
	var all []string
	all = append(all, blank(w))
	for i, e := range c.entries {
		if i > 0 {
			all = append(all, blank(w))
		}
		all = append(all, e.render(w, m.expanded, m.tick)...)
	}
	maxScroll := max(len(all)-height, 0)
	m.scroll = min(m.scroll, maxScroll)
	end := len(all) - m.scroll
	start := max(end-height, 0)
	view := all[start:end]
	if len(view) < height {
		// Short conversations stay at the top.
		return fit(view, height, w)
	}
	return view
}

// viewDrawer draws the drawer above the field.
func (m *Model) viewDrawer() []string {
	w := m.w
	d := &m.drawer
	var rows []row
	switch d.kind {
	case drawerCommands:
		rows = append(rows, row{left: []seg{sg("Gaveta de comandos", bold(palette.ouro))}, right: []seg{sg(fmt.Sprintf("%d comandos · digite para filtrar", d.total), fg(palette.apagadoS3))}})
		if len(d.recent) > 0 {
			recent := []seg{sg("recentes", fg(palette.apagadoS3))}
			for _, r := range d.recent {
				recent = append(recent, sg("  ", style{}), tag(r, palette.texto, palette.s1))
			}
			rows = append(rows, row{left: recent})
		}
		rows = append(rows, m.drawerItems(w)...)
	case drawerFiles:
		rows = append(rows, row{left: []seg{sg("Arquivos", bold(palette.ouro))}, right: []seg{sg(fmt.Sprintf("%d encontrados", d.total), fg(palette.apagadoS3))}})
		rows = append(rows, m.drawerItems(w)...)
	case drawerSessions:
		rows = append(rows, row{left: []seg{sg("Conversas anteriores", bold(palette.ouro))}, right: []seg{sg("enter retoma", fg(palette.apagadoS3))}})
		rows = append(rows, m.drawerItems(w)...)
	case drawerModels:
		rows = append(rows, row{left: []seg{sg("Modelo do host", bold(palette.ouro))}, right: []seg{sg(fmt.Sprintf("%d modelos · enter troca", d.total), fg(palette.apagadoS3))}})
		rows = append(rows, m.drawerItems(w)...)
	case drawerEfforts:
		model, _ := m.opts.Runtime.HostModel()
		rows = append(rows, row{left: []seg{sg("Esforço do host", bold(palette.ouro))}, right: []seg{sg(model+" · enter troca", fg(palette.apagadoS3))}})
		rows = append(rows, m.drawerItems(w)...)
	case drawerConfig:
		rows = append(rows, m.configRows(w)...)
	}
	if len(d.items) == 0 {
		rows = append(rows, row{left: []seg{sg("nada com esse nome", fg(palette.apagadoS3))}})
	}
	return blockRows(w, 2, 2, palette.s3, palette.chao, rows)
}

func (m *Model) drawerItems(w int) []row {
	d := &m.drawer
	inner := w - 8
	cols := 1
	if d.kind == drawerCommands && w >= 100 {
		cols = 2
	}
	maxRows := 8
	n := len(d.items)
	perCol := (n + cols - 1) / cols
	if cols == 1 {
		perCol = n
	}
	start := 0
	if perCol > maxRows {
		perCol = min(perCol, maxRows)
		if cols == 1 {
			start = min(max(d.sel-maxRows+1, 0), n-maxRows)
		}
	}
	colW := (inner - 4*(cols-1)) / cols
	var rows []row
	for r := 0; r < perCol; r++ {
		var segs []seg
		for c := 0; c < cols; c++ {
			i := start + r + c*((n+cols-1)/cols)
			if cols == 1 {
				i = start + r
			}
			if c > 0 {
				segs = append(segs, sg("    ", style{}))
			}
			if i >= n {
				segs = append(segs, sg(strings.Repeat(" ", colW), style{}))
				continue
			}
			segs = append(segs, m.drawerItem(d.items[i], colW, i == d.sel)...)
		}
		rows = append(rows, row{left: segs})
	}
	return rows
}

func (m *Model) drawerItem(it item, width int, chosen bool) []seg {
	nameW := 13
	if m.drawer.kind != drawerCommands {
		nameW = min(max(width/2, 20), width)
	}
	name := " " + clip(it.name, nameW-1)
	name += strings.Repeat(" ", max(nameW-textWidth(name), 0))
	short := ""
	if it.shortcut != "" {
		short = "  " + it.shortcut + " "
	}
	descW := max(width-nameW-textWidth(short), 0)
	desc := clip(it.desc, descW)
	desc += strings.Repeat(" ", max(descW-textWidth(desc), 0))
	if chosen {
		st := style{fg: palette.chao, bg: palette.ouro}
		b := st
		b.bold = true
		return []seg{sg(name, b), sg(desc, st), sg(short, b)}
	}
	return []seg{sg(name, style{bold: true}), sg(desc, fg(palette.apagadoS3)), sg(short, fg(palette.apagadoS3))}
}

// cardLabel is the etiqueta of a card: bold light green over the card's
// color, the field's. Without colors it becomes [text].
func cardLabel(text string) seg {
	if plain {
		return seg{text: "[" + text + "]"}
	}
	return seg{text: text, st: bold(palette.folha)}
}

// cardStrip is the band a command goes in on a card, darker than the card,
// as the recent commands of the drawer.
func cardStrip(text string) seg {
	if plain {
		return seg{text: "[" + strings.TrimSpace(text) + "]"}
	}
	return seg{text: " " + text + " ", st: style{fg: palette.texto, bg: palette.s1}}
}

// whoAsks names the agent behind a card: the host or the thread.
func (m *Model) whoAsks(id string) string {
	if id == "" || id == agent.HostID {
		return "host"
	}
	for _, t := range m.threads {
		if t.ID == id {
			return fmt.Sprintf("thread %d · %s", t.Number, t.ID)
		}
	}
	return id
}

// cardsWaiting counts the cards waiting for the user, the one on the screen
// included: the permissions (the gate knows those not yet shown) and the
// questions.
func (m *Model) cardsWaiting() int {
	perms := len(m.perms)
	if m.perm != nil {
		perms++
	}
	if g := m.opts.Gate; g != nil {
		perms = max(perms, g.Waiting())
	}
	quests := len(m.quests)
	if m.quest != nil {
		quests++
	}
	return perms + quests
}

// viewPerm draws the permission card: a block of the field's color, rising
// above the field, in at most height rows. The command opened with ctrl+o
// scrolls inside the card, so the keys to answer are always on it.
func (m *Model) viewPerm(height int) []string {
	w := m.w
	c := m.perm
	inner := w - 8
	rule := "regra: " + c.req.Rule
	if c.req.Rule == "" {
		rule = "modo permissão"
	}
	rows := []row{
		{left: []seg{cardLabel("pedido de permissão"), sg("  "+rule, style{})}, right: []seg{sg(m.whoAsks(c.req.AgentID)+" · ", style{}), sg(fmt.Sprintf("1 de %d", m.cardsWaiting()), style{bold: true})}},
		{},
		{left: []seg{sg(whatItDoes(c.req), style{})}},
	}
	var tail []row
	tail = append(tail, row{})
	tail = append(tail, row{left: []seg{sg("Por que parou: "+c.req.Reason+".", style{})}})
	switch {
	case m.nextIsQuestion():
		tail = append(tail, row{left: []seg{sg("Depois deste: ", style{}), sg(clip("pergunta do "+m.whoAsks(m.quests[0].q.AgentID)+": "+visible(oneLine(m.quests[0].q.Text)), inner-16), style{bold: true})}})
	case len(m.perms) > 0:
		next := m.perms[0].req
		tail = append(tail, row{left: []seg{sg("Depois deste: ", style{}), sg(clip(next.AgentID+" quer "+visible(oneLine(next.Target)), inner-16), style{bold: true})}})
	}
	tail = append(tail, row{})
	keys := []seg{key("enter"), dim(" aprova e roda   "), key("esc"), dim(" nega   "), key("ctrl+o"), dim(" comando inteiro")}
	if c.expanded {
		keys = append(keys, dim("   "), key("↑↓"), dim(" rolam"))
	}
	tail = append(tail, row{left: keys})

	target := c.req.Target
	if !c.expanded {
		// The strip adds a space on each side, and blockRows keeps one column
		// free before the right pad.
		rows = append(rows, row{left: []seg{cardStrip(clip(visible(oneLine(target)), inner-3))}})
		return blockRows(w, 2, 2, palette.s2, palette.chao, append(rows, tail...))
	}
	var lines []string
	for _, l := range strings.Split(target, "\n") {
		for _, r := range wrapSegs([]seg{sg(visible(l), style{})}, inner-3) {
			text := ""
			for _, s := range r {
				text += s.text
			}
			lines = append(lines, text)
		}
	}
	// Two half lines of the block, and a row of each mark when it scrolls
	// and there is room for them.
	room := max(height-2-len(rows)-len(tail), 1)
	marks := len(lines) > room && room > 3
	if marks {
		room -= 2
	}
	c.scroll = max(min(c.scroll, len(lines)-room), 0)
	end := min(c.scroll+room, len(lines))
	if marks && c.scroll > 0 {
		rows = append(rows, row{left: []seg{dim(fmt.Sprintf("%s %d linhas acima", gMore, c.scroll))}})
	}
	for _, l := range lines[c.scroll:end] {
		rows = append(rows, row{left: []seg{cardStrip(l)}})
	}
	if marks && end < len(lines) {
		rows = append(rows, row{left: []seg{dim(fmt.Sprintf("%s %d linhas abaixo", gMore, len(lines)-end))}})
	}
	return blockRows(w, 2, 2, palette.s2, palette.chao, append(rows, tail...))
}

// viewQuest draws the question card of perguntar_usuario: a block of the
// field's color like the permission card, the options numbered one per row
// and "Outra resposta" last, which is what is written in the field.
func (m *Model) viewQuest() []string {
	w := m.w
	c := m.quest
	// What fits between the pads: blockRows keeps one column free before the
	// right pad, so a row of w-8 columns would lose its last one.
	inner := w - 9
	n := len(c.q.Options)
	typed := m.questTyped()
	right := []seg{sg(m.whoAsks(c.q.AgentID), style{})}
	if total := m.cardsWaiting(); total > 1 {
		right = append(right, sg(" · ", style{}), sg(fmt.Sprintf("1 de %d", total), style{bold: true}))
	}
	rows := []row{{left: []seg{cardLabel("pergunta do Mister")}, right: right}}
	// The question wraps in up to three rows; the third is cut if it is more.
	text := wrapSegs([]seg{sg(visible(oneLine(c.q.Text)), style{bold: true})}, inner)
	if len(text) > 3 {
		var rest string
		for _, r := range text[2:] {
			for _, s := range r {
				rest += s.text
			}
		}
		text = append(text[:2], []seg{sg(clip(strings.TrimSpace(rest), inner), style{bold: true})})
	}
	for _, r := range text {
		rows = append(rows, row{left: r})
	}
	sel := c.sel
	if typed != "" {
		sel = n
	}
	for i := 0; i <= n; i++ {
		on := i == sel
		mark := sg("  ", style{})
		st := style{}
		if on {
			mark, st = sg(gField+" ", bold(palette.ouro)), bold(palette.ouro)
		}
		head := fmt.Sprintf("%d  ", i+1)
		if c.q.Multi {
			box := "[ ] "
			if (i < n && c.marked[i]) || (i == n && typed != "") {
				box = "[x] "
			}
			head += box
		}
		opt := "Outra resposta (digite)"
		if i < n {
			opt = c.q.Options[i]
		} else if typed != "" {
			opt = "Outra resposta: " + typed
		}
		opt = clip(visible(oneLine(opt)), max(inner-2-textWidth(head), 1))
		rows = append(rows, row{left: []seg{mark, sg(head, st), sg(opt, st)}})
	}
	keys := []seg{key("↑↓"), dim(" escolher   ")}
	if c.q.Multi {
		keys = append(keys, key("espaço"), dim(" marca   "), key("enter"), dim(" confirma   "))
	} else {
		keys = append(keys, key("enter"), dim(" responde   "))
	}
	keys = append(keys, key("esc"), dim(" dispensa"))
	rows = append(rows, row{left: keys})
	return blockRows(w, 2, 2, palette.s2, palette.chao, rows)
}

func whatItDoes(req permission.Request) string {
	switch req.Tool {
	case "rodar_comando", "rodar_pesado":
		return "O Mister quer rodar no terminal:"
	case "escrever_arquivo":
		return "O Mister quer escrever o arquivo:"
	case "editar_arquivo":
		return "O Mister quer editar o arquivo:"
	case "excluir_arquivo":
		return "O Mister quer apagar o arquivo:"
	}
	return "O Mister quer usar " + req.Tool + ":"
}

// viewStart is the screen before the first message.
func (m *Model) viewStart(height int) []string {
	w := m.w
	var out []string
	out = append(out, blank(w))
	if m.opts.Banner != nil && height >= 18 {
		cols := min(w-8, 72)
		if m.bannerCols != cols || m.bannerArt == nil {
			// The scene is built once per width, not on every frame.
			m.bannerCols, m.bannerArt = cols, m.opts.Banner(cols, 8)
		}
		art := m.bannerArt
		inner := w - 4
		bg := style{fg: palette.texto, bg: palette.s1}.sgr()
		lines := []string{"  " + halfTop(inner, palette.s1, palette.chao)}
		for _, a := range art {
			aw := textWidth(a)
			left := max((inner-aw)/2, 0)
			lines = append(lines, "  "+bg+strings.Repeat(" ", left)+a+bg+strings.Repeat(" ", max(inner-left-aw, 0))+resetIf())
		}
		lines = append(lines, "  "+halfBottom(inner, palette.s1, palette.chao))
		ground := style{bg: palette.chao}.sgr()
		for _, l := range lines {
			out = append(out, ground+l+ground+"  "+resetIf())
		}
		out = append(out, blank(w))
	}
	center := func(segs ...seg) string {
		sw := segsWidth(segs)
		return line(w, style{bg: palette.chao}, append([]seg{sg(strings.Repeat(" ", max((w-sw)/2, 0)), style{})}, segs...)...)
	}
	out = append(out, center(sg("Mister está pronto em ", style{}), sg(homeShort(m.opts.Project), bold(palette.ouro))))
	free := m.opts.Runtime.MaxThreads() - m.runningThreads()
	ceiling := "sem teto de memória"
	if m.memLimit > 0 {
		ceiling = "teto de memória " + agent.FormatBytes(m.memLimit)
	}
	out = append(out, center(dim(fmt.Sprintf("%d memórias · %d vagas livres · %s", m.noteCount, free, ceiling))))
	out = append(out, blank(w))

	colW := (w - 4 - 2) / 2
	start := []row{
		{left: []seg{sg("Para começar", bold(palette.ouro))}},
		{left: []seg{key("/"), dim("  comandos")}},
		{left: []seg{key("@"), dim("  citar um arquivo")}},
		{left: []seg{key("#"), dim("  gravar uma memória")}},
		{left: []seg{key("↑"), dim("  abas das threads")}},
		{left: []seg{key("?"), dim("  todas as teclas")}},
	}
	recent := []row{{left: []seg{sg("Conversas recentes", bold(palette.ouro))}, right: []seg{key("/retomar")}}}
	for _, r := range m.recent {
		recent = append(recent, row{left: []seg{sg(r.ID, style{})}, right: []seg{dim(r.Updated.Local().Format("02/01 15:04"))}})
	}
	for len(recent) < len(start) {
		recent = append(recent, row{})
	}
	a := blockRows(colW, 0, 2, palette.s1, palette.chao, start)
	b := blockRows(colW, 0, 2, palette.s1, palette.chao, recent)
	gap := line(2, style{bg: palette.chao})
	for i := range a {
		out = append(out, gap+a[i]+gap+b[i]+line(w-4-2*colW, style{bg: palette.chao}))
	}
	return fit(out, height, w)
}

// helpGroups are the keys of the help screen.
var helpGroups = []struct {
	title string
	keys  [][2]string
}{
	{"Conversa", [][2]string{
		{"enter", "envia"}, {"shift+enter · ctrl+j", "nova linha (ou \\ e enter)"}, {"esc", "para o host; antes da resposta, devolve a mensagem"},
		{"esc esc", "volta à mensagem anterior"}, {"↑ ↓", "sobem e descem as linhas do campo"}, {"ctrl+r", "busca no histórico"},
		{"pgup pgdn · end", "rola a conversa · volta ao fim"}, {"ctrl+o", "abre os cartões de ferramentas"},
		{"mouse · ctrl+v", "seleciona e copia · cola"},
		{"ctrl+c", "limpa o campo; de novo, sai"}, {"ctrl+d", "sai (campo vazio)"}, {"ctrl+l", "redesenha a tela"},
	}},
	{"No começo da linha", [][2]string{
		{"/", "gaveta de comandos"}, {"@", "citar um arquivo"}, {"#", "gravar uma memória"}, {"!", "rodar no terminal"}, {"?", "esta ajuda"},
	}},
	{"Threads", [][2]string{
		{"↑ na 1ª linha", "entra nas abas"}, {"← →", "escolhem a aba"}, {"enter", "abre a aba (host ou thread)"},
		{"esc · ↓", "volta ao campo"}, {"alt+1 … alt+0", "abre a thread 1 a 10"},
		{"esc na thread", "para a thread"}, {"enter na thread", "a mensagem vai para ela"},
	}},
	{"Memória", [][2]string{
		{"/memoria", "abre a tela de memória"}, {"tab", "troca o filtro"}, {"e · d", "editar · apagar"}, {"ctrl+n", "nova memória"},
	}},
	{"Modo", [][2]string{
		{"shift+tab", "automático ↔ permissão"}, {"enter · esc", "aprova · nega um pedido de permissão"},
	}},
	{"Modelo", [][2]string{
		{"/modelo", "troca o modelo do host"}, {"/esforco", "troca o esforço do host"},
	}},
}

func (m *Model) viewHelp(height int) []string {
	w := m.w
	colW := (w - 4 - 2) / 2
	keyW := 22
	build := func(groups []int) []row {
		var rows []row
		for gi, g := range groups {
			if gi > 0 {
				rows = append(rows, row{})
			}
			grp := helpGroups[g]
			rows = append(rows, row{left: []seg{sg(grp.title, bold(palette.ouro))}})
			for _, k := range grp.keys {
				name := clip(k[0], keyW)
				rows = append(rows, row{left: []seg{key(name), sg(strings.Repeat(" ", keyW-textWidth(name)), style{}), dim(clip(k[1], colW-keyW-6))}})
			}
		}
		return rows
	}
	left := build([]int{0, 1})
	right := build([]int{2, 3, 4, 5})
	for len(left) < len(right) {
		left = append(left, row{})
	}
	for len(right) < len(left) {
		right = append(right, row{})
	}
	a := blockRows(colW, 0, 2, palette.s1, palette.chao, left)
	b := blockRows(colW, 0, 2, palette.s1, palette.chao, right)
	out := []string{blank(w)}
	gap := line(2, style{bg: palette.chao})
	for i := range a {
		out = append(out, gap+a[i]+gap+b[i]+line(w-4-2*colW, style{bg: palette.chao}))
	}
	return fit(out, height, w)
}
