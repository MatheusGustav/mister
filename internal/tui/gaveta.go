package tui

import (
	"fmt"
	"io/fs"
	"path/filepath"
	"sort"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/MatheusGustav/mister/internal/agent"
	"github.com/MatheusGustav/mister/internal/memory"
)

// command is one entry of the drawer.
type command struct {
	name     string
	desc     string
	shortcut string
	// aliases are other spellings that find it (with accent).
	aliases []string
}

var commands = []command{
	{name: "/fila", desc: "quem espera vaga ou memória"},
	{name: "/parar", desc: "parar tudo; /parar 3 para a thread 3", shortcut: "esc"},
	{name: "/print", desc: "pedir um print: /print url 390x844"},
	{name: "/memoria", desc: "buscar, editar, apagar memórias", aliases: []string{"/memória"}},
	{name: "/lembrar", desc: "gravar uma memória agora", shortcut: "#"},
	{name: "/papel", desc: "host, thread e outros papéis"},
	{name: "/compactar", desc: "resumir a conversa e liberar contexto"},
	{name: "/limpar", desc: "conversa nova"},
	{name: "/retomar", desc: "voltar a uma conversa anterior"},
	{name: "/modelo", desc: "trocar o modelo do host"},
	{name: "/esforco", desc: "trocar o esforço do host", aliases: []string{"/esforço"}},
	{name: "/custo", desc: "tokens, cache e gasto"},
	{name: "/tema", desc: "trocar o visual"},
	{name: "/config", desc: "ajustes"},
	{name: "/ajuda", desc: "todas as teclas", shortcut: "?"},
	{name: "/sair", desc: "fechar o Mister", shortcut: "ctrl+d"},
}

type drawerKind int

const (
	drawerCommands drawerKind = iota
	drawerFiles
	drawerSessions
	drawerModels
	drawerEfforts
	drawerConfig
)

// picker says the drawer is a list to choose from, opened by a command: what
// is typed does not filter or close it.
func (k drawerKind) picker() bool {
	return k == drawerSessions || k == drawerModels || k == drawerEfforts || k == drawerConfig
}

// item is a line of the drawer.
type item struct {
	name, desc, shortcut string
	value                string
}

// drawer is the block that rises above the field: the commands after /, the
// files after @, the sessions of /retomar.
type drawer struct {
	open  bool
	kind  drawerKind
	items []item
	sel   int
	// picked says the selection was moved with the arrows after typing.
	picked  bool
	total   int
	recent  []string
	files   []string
	filesAt time.Time
}

func (d *drawer) close() {
	d.open = false
	d.sel = 0
	d.picked = false
}

// sync opens, filters or closes the drawer from what the field holds.
func (d *drawer) sync(m *Model) {
	if d.open && d.kind.picker() {
		return
	}
	text := m.ed.Value()
	d.picked = false
	if strings.HasPrefix(text, "/") && !strings.ContainsAny(text, " \n") {
		d.kind = drawerCommands
		d.items = filterCommands(text)
		d.total = len(commands)
		d.open = true
		d.sel = min(d.sel, max(len(d.items)-1, 0))
		return
	}
	if word, ok := atWord(m.ed); ok {
		d.kind = drawerFiles
		d.items = d.filterFiles(m.opts.Project, word)
		d.open = len(d.items) > 0
		d.sel = min(d.sel, max(len(d.items)-1, 0))
		return
	}
	d.close()
}

// filterCommands keeps the commands whose name has the typed letters in
// order, the closest first.
func filterCommands(text string) []item {
	query := strings.ToLower(strings.TrimPrefix(text, "/"))
	type scored struct {
		c     command
		score int
	}
	var list []scored
	for i, c := range commands {
		best := -1
		for _, name := range append([]string{c.name}, c.aliases...) {
			if s, ok := fuzzy(strings.TrimPrefix(name, "/"), query); ok && s > best {
				best = s
			}
		}
		if best >= 0 {
			list = append(list, scored{c, best*100 - i})
		}
	}
	sort.SliceStable(list, func(i, j int) bool { return list[i].score > list[j].score })
	items := make([]item, len(list))
	for i, s := range list {
		items[i] = item{name: s.c.name, desc: s.c.desc, shortcut: s.c.shortcut, value: s.c.name}
	}
	return items
}

// fuzzy finds the letters of query in name, in order. Letters at the start
// and in a row score more.
func fuzzy(name, query string) (int, bool) {
	if query == "" {
		return 0, true
	}
	name = memory.FoldAccents(strings.ToLower(name))
	query = memory.FoldAccents(strings.ToLower(query))
	score, last := 0, -2
	n := []rune(name)
	j := 0
	for _, q := range query {
		found := false
		for ; j < len(n); j++ {
			if n[j] == q {
				switch {
				case j == 0:
					score += 10
				case j == last+1:
					score += 5
				default:
					score++
				}
				last = j
				j++
				found = true
				break
			}
		}
		if !found {
			return 0, false
		}
	}
	if strings.HasPrefix(name, query) {
		score += 20
	}
	return score, true
}

// atWord returns the word after @ the cursor is in.
func atWord(ed *editor) (string, bool) {
	l := ed.lines[ed.row]
	start := wordStart(l, ed.col)
	if start >= len(l) || l[start] != '@' || ed.col == start {
		return "", false
	}
	return string(l[start+1 : ed.col]), true
}

// filterFiles finds files of the project whose path has the letters typed.
func (d *drawer) filterFiles(root, query string) []item {
	if d.files == nil || time.Since(d.filesAt) > 30*time.Second {
		d.files = listFiles(root, 5000)
		d.filesAt = time.Now()
	}
	type scored struct {
		path  string
		score int
	}
	var list []scored
	for _, f := range d.files {
		if s, ok := fuzzy(f, query); ok {
			list = append(list, scored{f, s*10 - len(f)})
		}
	}
	sort.SliceStable(list, func(i, j int) bool { return list[i].score > list[j].score })
	var items []item
	for i, s := range list {
		if i == 20 {
			break
		}
		items = append(items, item{name: s.path, value: s.path})
	}
	d.total = len(list)
	return items
}

// listFiles lists the files of a folder, without what is generated or
// hidden.
func listFiles(root string, limit int) []string {
	var files []string
	skip := map[string]bool{".git": true, "node_modules": true, "vendor": true, "dist": true, "build": true, ".mister": true, ".next": true, "target": true}
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if path != root && (skip[d.Name()] || strings.HasPrefix(d.Name(), ".")) {
				return filepath.SkipDir
			}
			return nil
		}
		if rel, err := filepath.Rel(root, path); err == nil {
			files = append(files, rel)
		}
		if len(files) >= limit {
			return fs.SkipAll
		}
		return nil
	})
	return files
}

// drawerKey handles the keys of the open drawer. done says the key was used.
func (m *Model) drawerKey(k string) (bool, tea.Cmd) {
	d := &m.drawer
	switch k {
	case "up":
		if d.sel > 0 {
			d.sel--
		}
		d.picked = true
		return true, nil
	case "down":
		if d.sel < len(d.items)-1 {
			d.sel++
		}
		d.picked = true
		return true, nil
	case "left", "right":
		if d.kind == drawerCommands && m.w >= 100 {
			d.picked = true
			half := (len(d.items) + 1) / 2
			if k == "right" && d.sel+half < len(d.items) {
				d.sel += half
			} else if k == "left" && d.sel-half >= 0 {
				d.sel -= half
			}
			return true, nil
		}
	case "esc":
		d.close()
		return true, nil
	case "tab":
		if d.sel < len(d.items) {
			m.complete(d.items[d.sel])
		}
		return true, nil
	case "enter":
		if d.sel >= len(d.items) {
			d.close()
			return d.kind != drawerFiles, nil
		}
		it := d.items[d.sel]
		switch d.kind {
		case drawerCommands:
			typed := memory.FoldAccents(strings.ToLower(strings.TrimSpace(m.ed.Value())))
			if ends(it.value) && !d.picked && commandByPrefix(typed) != it.value {
				// Scattered letters may guess; they do not quit or stop work.
				m.setFlash(fmt.Sprintf("%s não é o começo de %s · ↑↓ escolhe", typed, it.value), 3*time.Second)
				return true, nil
			}
			m.ed.Set(it.value)
			return true, m.send()
		case drawerFiles:
			m.complete(it)
			return true, nil
		case drawerSessions:
			d.close()
			m.result = Result{Action: "retomar", Session: it.value}
			return true, m.quit()
		case drawerModels:
			d.close()
			m.pickModel(it.value)
			return true, nil
		case drawerEfforts:
			d.close()
			m.pickEffort(it.value)
			return true, nil
		case drawerConfig:
			d.close()
			m.pickWebSearch(it.value)
			return true, nil
		}
	}
	return false, nil
}

// complete puts the chosen name in the field.
func (m *Model) complete(it item) {
	switch m.drawer.kind {
	case drawerCommands:
		m.ed.Set(it.value + " ")
		m.drawer.close()
	case drawerFiles:
		ed := m.ed
		l := ed.lines[ed.row]
		start := wordStart(l, ed.col)
		rest := append([]rune{}, l[ed.col:]...)
		ed.lines[ed.row] = append(append(l[:start], []rune("@"+it.value+" ")...), rest...)
		ed.col = start + len([]rune("@"+it.value+" "))
		m.drawer.close()
	}
}

// remember the last commands used, for the recent line.
func (d *drawer) used(name string) {
	var keep []string
	keep = append(keep, name)
	for _, r := range d.recent {
		if r != name && len(keep) < 3 {
			keep = append(keep, r)
		}
	}
	d.recent = keep
}

// ends says a command closes the session or stops the work.
func ends(name string) bool {
	switch name {
	case "/sair", "/limpar", "/parar":
		return true
	}
	return false
}

// commandByPrefix completes a command from its beginning: /mem finds
// /memoria. Scattered letters do not: /sr must not run /sair. Nor does a
// beginning that fits other commands too, for one that ends the work: /p
// is also /print.
func commandByPrefix(name string) string {
	var found []string
	for _, it := range filterCommands(name) {
		for _, c := range commands {
			if c.name != it.value {
				continue
			}
			for _, n := range append([]string{c.name}, c.aliases...) {
				if strings.HasPrefix(memory.FoldAccents(n), name) {
					found = append(found, c.name)
					break
				}
			}
		}
	}
	switch {
	case len(found) == 0, ends(found[0]) && len(found) > 1 && found[0] != name:
		return name
	}
	return found[0]
}

// command runs a / command.
func (m *Model) command(text string) tea.Cmd {
	fields := strings.Fields(text)
	name := memory.FoldAccents(strings.ToLower(fields[0]))
	args := fields[1:]
	name = commandByPrefix(name)
	m.drawer.used(name)
	info := m.info
	rt := m.opts.Runtime
	switch name {
	case "/fila":
		// The first thread in line, chosen in the tabs, and why it waits.
		m.refreshThreads()
		for i, t := range m.threads {
			if t.Status == agent.StatusQueued {
				if m.screen != scrThread {
					m.screen = scrConversa
				}
				m.enterTabs()
				m.tabSel = i + 1
				why, _ := queueWhy(t.Report)
				m.setFlash(fmt.Sprintf("thread %d na fila: %s · enter abre", t.Number, why), 5*time.Second)
				return nil
			}
		}
		m.setFlash("ninguém na fila", twice)
	case "/parar":
		if len(args) == 0 {
			m.stopHost()
			n := rt.StopThreads()
			m.setFlash(fmt.Sprintf("parei o host e %d threads", n), twice)
			return nil
		}
		var n int
		if _, err := fmt.Sscan(args[0], &n); err != nil {
			m.setFlash("use /parar ou /parar 3", twice)
			return nil
		}
		for _, t := range m.threads {
			if t.Number == n {
				if rt.StopThread(t.ID) {
					m.setFlash(fmt.Sprintf("thread %d parada", n), twice)
				} else {
					m.setFlash(fmt.Sprintf("a thread %d não estava rodando", n), twice)
				}
				return nil
			}
		}
		m.setFlash(fmt.Sprintf("não existe thread %d", n), twice)
	case "/print":
		if len(args) == 0 {
			m.setFlash("use /print url 390x844", twice)
			return nil
		}
		size := "390x844"
		if len(args) > 1 {
			size = args[1]
		}
		return m.ask(fmt.Sprintf("Tire um print de %s no tamanho %s e me diga o que viu.", args[0], size))
	case "/memoria":
		return m.openMemory()
	case "/lembrar":
		return m.remember(strings.Join(args, " "))
	case "/papel":
		meta, _ := rt.HostInfo()
		info(fmt.Sprintf("O host roda com o papel %s. Papéis disponíveis: %s. Para trocar o papel do host, abra o Mister com --agente <papel>; as threads usam o papel que o host escolher ao delegar.",
			meta.Role, strings.Join(m.opts.Roles, ", ")))
	case "/compactar":
		info(fmt.Sprintf("A conversa é resumida sozinha quando o contexto passa de %d tokens. Para começar do zero, use /limpar.", rt.CompactTokens()))
	case "/limpar":
		m.result = Result{Action: "limpar"}
		return m.quit()
	case "/retomar":
		m.openSessions()
	case "/modelo":
		return m.listModels(name)
	case "/esforco":
		if m.models == nil {
			return m.listModels(name)
		}
		m.openEfforts()
	case "/custo":
		info(m.costReport())
	case "/tema":
		info("Por enquanto só há o tema Mata.")
	case "/config":
		m.openConfig()
	case "/ajuda":
		m.screen = scrAjuda
	case "/sair":
		return m.quit()
	default:
		m.setFlash("comando desconhecido: "+fields[0]+" · / mostra a gaveta", 3*time.Second)
	}
	return nil
}

func (m *Model) costReport() string {
	_, host := m.opts.Runtime.HostInfo()
	total := host
	for _, t := range m.threads {
		s := t.Stats
		total.InputTokens += s.InputTokens
		total.OutputTokens += s.OutputTokens
		total.CacheReadTokens += s.CacheReadTokens
		total.CacheWriteTokens += s.CacheWriteTokens
		total.Requests += s.Requests
	}
	return fmt.Sprintf("Sessão: %d pedidos · entrada %d tokens · saída %d · cache lido %d · cache gravado %d · aproveitamento do cache %d%%.",
		total.Requests, total.InputTokens, total.OutputTokens, total.CacheReadTokens, total.CacheWriteTokens, cacheRate(total))
}

func cacheRate(s agent.Stats) int {
	all := s.InputTokens + s.CacheReadTokens + s.CacheWriteTokens
	if all == 0 {
		return 0
	}
	return int(s.CacheReadTokens * 100 / all)
}

// openSessions shows the saved conversations of the project in the drawer.
func (m *Model) openSessions() {
	if m.opts.Sessions == nil {
		return
	}
	sessions, err := m.opts.Sessions()
	if err != nil {
		m.setFlash("não consegui listar as conversas: "+err.Error(), 3*time.Second)
		return
	}
	var items []item
	for _, s := range sessions {
		if s.ID == m.opts.SessionID {
			continue
		}
		desc := fmt.Sprintf("%s · %d threads", s.Updated.Local().Format("02/01 15:04"), len(s.Threads))
		items = append(items, item{name: s.ID, desc: desc, value: s.ID})
	}
	if len(items) == 0 {
		m.setFlash("nenhuma outra conversa nesta pasta", 3*time.Second)
		return
	}
	m.drawer = drawer{open: true, kind: drawerSessions, items: items, total: len(items), recent: m.drawer.recent, files: m.drawer.files, filesAt: m.drawer.filesAt}
}
