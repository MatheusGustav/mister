package tui

import (
	"fmt"
	"sort"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/MatheusGustav/mister/internal/memory"
)

var memFilters = []string{"todas", "deste projeto", "usadas nesta conversa", "gravadas hoje"}

// memScreen is the screen of the long-term memory.
type memScreen struct {
	search *editor
	filter int
	all    []memory.Info
	shown  []memory.Info
	scores map[string]float64
	// searched is the query the scores answer.
	searched  string
	searching bool
	sel       int
	// confirmName is the note d asked to delete; the question holds while
	// that note is the one chosen.
	confirmName string
	// editing is on while a note is edited in the field below.
	editing  bool
	editName string
	used     map[string]bool
	err      string
}

type memSearchMsg struct {
	query  string
	scores map[string]float64
	err    error
}

// memListMsg brings the notes, read away from the interface's loop: the
// memory keeps its lock while it embeds, for minutes on the first run.
type memListMsg struct {
	all []memory.Info
	err error
}

// noteChangedMsg brings the end of an edit or a delete on the memory screen.
type noteChangedMsg struct {
	edited bool
	name   string
	err    error
}

func (m *Model) openMemory() tea.Cmd {
	m.screen = scrMemoria
	m.drawer.close()
	m.mem.confirmName = ""
	if m.opts.Memory == nil {
		m.mem.all, m.mem.err = nil, "a memória não está disponível"
		m.mem.refresh(m)
		return nil
	}
	return m.listNotes()
}

func (m *Model) listNotes() tea.Cmd {
	store := m.opts.Memory
	if store == nil {
		return nil
	}
	return func() tea.Msg {
		all, err := store.List()
		return memListMsg{all: all, err: err}
	}
}

func (m *Model) notesListed(msg memListMsg) {
	s := &m.mem
	s.err = ""
	if msg.err != nil {
		s.err = msg.err.Error()
	} else {
		m.noteCount = len(msg.all)
	}
	s.all = msg.all
	s.refresh(m)
}

func (m *Model) noteChanged(msg noteChangedMsg) tea.Cmd {
	s := &m.mem
	switch {
	case msg.edited && msg.err != nil:
		m.setFlash("não salvei: "+msg.err.Error(), 3*time.Second)
		return nil
	case msg.edited:
		m.setFlash(gSaved+" nota salva", twice)
		if s.editing && s.editName == msg.name {
			s.editing = false
			m.ed.Reset()
		}
	case msg.err != nil:
		m.setFlash("não apaguei: "+msg.err.Error(), 3*time.Second)
	default:
		m.setFlash("memória apagada", twice)
	}
	return m.listNotes()
}

// refresh applies the filter and the text typed to the list.
func (s *memScreen) refresh(m *Model) {
	query := strings.ToLower(strings.TrimSpace(s.search.Value()))
	today := time.Now().Format(time.DateOnly)
	var shown []memory.Info
	for _, n := range s.all {
		switch s.filter {
		case 1:
			if !n.Meta.FromProject(m.opts.Project) {
				continue
			}
		case 2:
			if !s.used[n.Name] {
				continue
			}
		case 3:
			if n.Meta.Created.Local().Format(time.DateOnly) != today {
				continue
			}
		}
		if s.scores != nil && query == strings.ToLower(s.searched) {
			if _, ok := s.scores[n.Name]; !ok {
				continue
			}
		} else if query != "" && !strings.Contains(strings.ToLower(n.Title+"\n"+n.Body), query) {
			continue
		}
		shown = append(shown, n)
	}
	if s.scores != nil && query == strings.ToLower(s.searched) {
		sort.SliceStable(shown, func(i, j int) bool { return s.scores[shown[i].Name] > s.scores[shown[j].Name] })
	}
	s.shown = shown
	s.sel = min(s.sel, max(len(shown)-1, 0))
}

func (s *memScreen) confirming() bool {
	n, ok := s.current()
	return ok && s.confirmName != "" && n.Name == s.confirmName
}

func (s *memScreen) current() (memory.Info, bool) {
	if s.sel < 0 || s.sel >= len(s.shown) {
		return memory.Info{}, false
	}
	return s.shown[s.sel], true
}

// memoryKey: typing goes to the search; the letters act on the chosen note
// only when the search is empty.
func (m *Model) memoryKey(msg tea.KeyPressMsg) (bool, tea.Cmd) {
	s := &m.mem
	k := msg.String()
	if s.editing {
		switch k {
		case "esc":
			s.editing = false
			m.ed.Reset()
			return true, nil
		case "enter":
			text := strings.TrimSpace(m.ed.Value())
			if text == "" {
				s.editing = false
				m.ed.Reset()
				return true, nil
			}
			store, name := m.opts.Memory, s.editName
			return true, func() tea.Msg {
				_, err := store.RewriteAs(name, text, memory.AuthorUser)
				return noteChangedMsg{edited: true, name: name, err: err}
			}
		}
		return false, nil
	}
	if s.confirmName != "" && !s.confirming() {
		s.confirmName = ""
	}
	if s.confirming() {
		name := s.confirmName
		switch k {
		case "s", "S":
			s.confirmName = ""
			store := m.opts.Memory
			return true, func() tea.Msg {
				_, err := store.Delete(name)
				return noteChangedMsg{err: err}
			}
		case "n", "N", "esc":
			s.confirmName = ""
		}
		return true, nil
	}
	switch k {
	case "esc":
		if !s.search.Empty() {
			s.search.Reset()
			s.scores = nil
			s.refresh(m)
			return true, nil
		}
		m.screen = scrConversa
		return true, nil
	case "tab":
		s.filter = (s.filter + 1) % len(memFilters)
		s.sel = 0
		s.refresh(m)
		return true, nil
	case "shift+tab":
		return false, nil
	case "up":
		if s.sel > 0 {
			s.sel--
		}
		return true, nil
	case "down":
		if s.sel < len(s.shown)-1 {
			s.sel++
		}
		return true, nil
	case "enter":
		query := strings.TrimSpace(s.search.Value())
		if query != "" && query != s.searched {
			return true, m.searchMemory(query)
		}
		if n, ok := s.current(); ok {
			m.screen = scrConversa
			m.ed.Set(fmt.Sprintf("Considere esta nota da memória (%s):\n%s\n\n", n.Title, n.Body))
		}
		return true, nil
	case "ctrl+n":
		m.screen = scrConversa
		m.ed.Set("#")
		return true, nil
	}
	if s.search.Empty() {
		switch k {
		case "e":
			if n, ok := s.current(); ok {
				s.editing, s.editName = true, n.Name
				m.ed.Set(n.Body)
			}
			return true, nil
		case "d":
			if n, ok := s.current(); ok {
				s.confirmName = n.Name
			}
			return true, nil
		}
	}
	if s.search.Key(k) {
		s.refresh(m)
		return true, nil
	}
	if msg.Text != "" || k == "space" {
		text := msg.Text
		if k == "space" {
			text = " "
		}
		s.search.Insert(text)
		s.refresh(m)
		return true, nil
	}
	return false, nil
}

// searchMemory asks the embedding for the closest notes, away from the
// interface's loop.
func (m *Model) searchMemory(query string) tea.Cmd {
	m.mem.searching = true
	store := m.opts.Memory
	ctx := m.ctx
	return func() tea.Msg {
		ranked, err := store.Search(ctx, query)
		scores := map[string]float64{}
		for i, n := range ranked {
			if i == 20 || n.Score <= 0 {
				break
			}
			scores[n.Name] = n.Score
		}
		return memSearchMsg{query: query, scores: scores, err: err}
	}
}

func (m *Model) memSearched(msg memSearchMsg) {
	s := &m.mem
	s.searching = false
	if msg.err != nil {
		m.setFlash("a busca por significado falhou: "+msg.err.Error(), 3*time.Second)
		return
	}
	s.scores, s.searched = msg.scores, msg.query
	s.sel = 0
	s.refresh(m)
}

func whoWrote(meta memory.Meta) string {
	var who []string
	for _, a := range meta.Authors {
		switch a {
		case memory.AuthorUser:
			who = append(who, "você gravou com #")
		case memory.AuthorMister:
			who = append(who, "o Mister gravou")
		}
	}
	return strings.Join(who, " · ")
}

// scopeLabel says whether the note shows in any project or only in its own.
func scopeLabel(meta memory.Meta) string {
	if meta.General() {
		return "geral"
	}
	return "projeto"
}

func usesText(n int) string {
	switch n {
	case 0:
		return "nunca usada"
	case 1:
		return "usada 1 vez"
	}
	return fmt.Sprintf("usada %d vezes", n)
}

// viewMemory draws the search, the filters, the list and the note.
func (m *Model) viewMemory(height int) []string {
	w := m.w
	s := &m.mem
	var out []string
	out = append(out, blank(w))

	// Search field.
	rows := s.search.layout(w - 12)
	cur := s.search.cursorRow(rows)
	text := s.search.rowSegs(rows[cur], !s.editing)
	if s.search.Empty() && s.editing {
		text = []seg{dim("buscar")}
	}
	status := "digite para filtrar · enter busca por significado"
	switch {
	case s.searching:
		status = "buscando" + gMore
	case s.scores != nil && strings.TrimSpace(s.search.Value()) == s.searched:
		status = fmt.Sprintf("busca por significado · %d resultados", len(s.shown))
	}
	out = append(out, blockRows(w, 2, 2, palette.s2, palette.chao, []row{{
		left:  append([]seg{sg(gField+" ", fg(palette.ouro))}, text...),
		right: []seg{dim(status)},
	}})...)
	out = append(out, blank(w))

	// Filters.
	filters := []seg{sg("  ", style{})}
	for i, f := range memFilters {
		if i == s.filter {
			filters = append(filters, label(f, palette.ouro))
		} else {
			filters = append(filters, tag(f, palette.texto, palette.s1))
		}
		filters = append(filters, sg(" ", style{}))
	}
	out = append(out, lineRight(w, style{bg: palette.chao}, filters, []seg{key("tab"), dim(" troca  ")}))
	out = append(out, blank(w))

	room := height - len(out)
	if s.err != "" {
		out = append(out, line(w, style{bg: palette.chao}, sg("  ", style{}), sg(s.err, fg(palette.coral))))
		return fit(out, height, w)
	}
	if len(s.shown) == 0 {
		msg := "nenhuma memória"
		if len(s.all) > 0 {
			msg = "nenhuma memória com esse filtro"
		}
		out = append(out, line(w, style{bg: palette.chao}, sg("  ", style{}), dim(msg)))
		return fit(out, height, w)
	}

	side := w >= 100
	listW := w - 4
	detailW := 46
	if side {
		listW = w - 4 - detailW - 2
	}
	list := m.memList(listW, s)
	detail := m.memDetail(detailW, s)
	if !side {
		detail = m.memDetail(w-4, s)
	}

	if side {
		start := 0
		selTop := s.sel * 4
		if selTop+4 > room {
			start = min(selTop+4-room, max(len(list)-room, 0))
		}
		for i := 0; i < room; i++ {
			var l, r string
			if start+i < len(list) {
				l = list[start+i]
			} else {
				l = line(listW, style{bg: palette.chao})
			}
			if i < len(detail) {
				r = detail[i]
			} else {
				r = line(detailW, style{bg: palette.chao})
			}
			out = append(out, line(2, style{bg: palette.chao})+l+line(2, style{bg: palette.chao})+r+line(w-4-listW-detailW, style{bg: palette.chao}))
		}
		return fit(out, height, w)
	}
	pad := line(2, style{bg: palette.chao})
	listRoom := max(room-len(detail)-1, 8)
	start := 0
	if s.sel*4+4 > listRoom {
		start = min(s.sel*4+4-listRoom, max(len(list)-listRoom, 0))
	}
	for i := start; i < min(start+listRoom, len(list)); i++ {
		out = append(out, pad+list[i]+pad)
	}
	out = append(out, blank(w))
	for _, d := range detail {
		out = append(out, pad+d+pad)
	}
	return fit(out, height, w)
}

func (m *Model) memList(width int, s *memScreen) []string {
	var out []string
	for i, n := range s.shown {
		bg := palette.s1
		dimC := palette.apagado
		if i == s.sel {
			bg, dimC = palette.s3, palette.apagadoS3
		}
		var right []seg
		if score, ok := s.scores[n.Name]; ok {
			right = []seg{sg(strings.Replace(fmt.Sprintf("afinidade %.2f", score), ".", ",", 1), fg(palette.ouro))}
		}
		first := firstFact(n.Body)
		if first == "" {
			first = n.Title
		}
		info := []string{shortDate(n.Meta.Created), scopeLabel(n.Meta)}
		if who := whoWrote(n.Meta); who != "" {
			info = append(info, who)
		}
		info = append(info, usesText(n.Uses))
		out = append(out, blockRows(width, 0, 2, bg, palette.chao, []row{
			{left: []seg{sg(clip(n.Title+" — "+oneLine(first), width-6-segsWidth(right)), style{bold: i == s.sel})}, right: right},
			{left: []seg{sg(clip(strings.Join(info, " · "), width-4), fg(dimC))}},
		})...)
	}
	return out
}

func (m *Model) memDetail(width int, s *memScreen) []string {
	n, ok := s.current()
	if !ok {
		return nil
	}
	var rows []row
	rows = append(rows, row{left: []seg{sg(clip(n.Title, width-4), bold(palette.ouro))}})
	for _, r := range wrapSegs([]seg{sg(strings.TrimSpace(strings.TrimPrefix(n.Body, "# "+n.Title)), style{})}, width-4) {
		rows = append(rows, row{left: r})
		if len(rows) > 14 {
			rows = append(rows, row{left: []seg{dim(gMore)}})
			break
		}
	}
	rows = append(rows, row{})
	rows = append(rows, row{left: []seg{dim("gravada em " + n.Meta.Created.Local().Format("02/01/2006 15:04"))}})
	if !n.Meta.Updated.Equal(n.Meta.Created) {
		rows = append(rows, row{left: []seg{dim("alterada em " + n.Meta.Updated.Local().Format("02/01/2006 15:04"))}})
	}
	if len(n.Meta.Projects) > 0 {
		var short []string
		for _, p := range n.Meta.Projects {
			short = append(short, homeShort(p))
		}
		rows = append(rows, row{left: []seg{dim(clip("em "+strings.Join(short, ", "), width-4))}})
	}
	scope := "geral: aparece em qualquer projeto"
	if !n.Meta.General() {
		scope = "do projeto: só aparece nas pastas acima"
		if len(n.Meta.Projects) == 0 {
			scope = "do projeto"
		}
	}
	rows = append(rows, row{left: []seg{dim(clip(scope, width-4))}})
	if who := whoWrote(n.Meta); who != "" {
		rows = append(rows, row{left: []seg{dim(clip(who, width-4))}})
	}
	rows = append(rows, row{left: []seg{dim(usesText(n.Uses))}})
	rows = append(rows, row{})
	if s.confirming() {
		rows = append(rows, row{left: []seg{sg("apagar esta memória? ", fg(palette.coral)), key("s"), dim(" / "), key("n")}})
	} else {
		rows = append(rows, row{left: []seg{key("e"), dim(" editar · "), key("d"), dim(" apagar · "), key("enter"), dim(" usar agora")}})
	}
	return blockRows(width, 0, 2, palette.s2, palette.chao, rows)
}
