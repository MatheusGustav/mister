package tui

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/MatheusGustav/mister/internal/agent"
	"github.com/MatheusGustav/mister/internal/config"
	"github.com/MatheusGustav/mister/internal/memory"
	"github.com/MatheusGustav/mister/internal/permission"
	"github.com/MatheusGustav/mister/internal/provider"
	"github.com/MatheusGustav/mister/internal/role"
	"github.com/MatheusGustav/mister/internal/tool"
)

func TestLine_FillsAndCutsToWidth(t *testing.T) {
	base := style{fg: palette.texto, bg: palette.s1}
	for _, width := range []int{1, 5, 20} {
		for _, text := range []string{"", "oi", "um texto bem mais comprido que a linha", "ação ✓ ◈"} {
			got := line(width, base, sg(text, fg(palette.ouro)), sg(" fim", style{}))
			if w := ansi.StringWidth(got); w != width {
				t.Errorf("line(%d, %q) tem %d colunas", width, text, w)
			}
		}
	}
	got := lineRight(30, base, []seg{sg("esquerda", style{})}, []seg{sg("direita", style{})})
	if ansi.StringWidth(got) != 30 || !strings.HasSuffix(ansi.Strip(got), "direita") {
		t.Errorf("lineRight: %q", ansi.Strip(got))
	}
}

func TestWrapSegs(t *testing.T) {
	rows := wrapSegs([]seg{sg("um dois três quatro cinco", style{})}, 9)
	var got []string
	for _, r := range rows {
		var b strings.Builder
		for _, s := range r {
			b.WriteString(s.text)
		}
		got = append(got, b.String())
	}
	if strings.Join(got, "|") != "um dois|três|quatro|cinco" {
		t.Errorf("quebra: %q", got)
	}
	rows = wrapSegs([]seg{sg("palavragrandedemais", style{})}, 5)
	if len(rows) != 4 {
		t.Errorf("palavra maior que a linha é cortada: %d linhas", len(rows))
	}
	rows = wrapSegs([]seg{sg("a\nb", style{})}, 10)
	if len(rows) != 2 {
		t.Errorf("quebra de linha: %d", len(rows))
	}
}

func TestMarkdown(t *testing.T) {
	text := "# Causa\n\nO grid usa `240px 1fr` e **não cabe**.\n\n- item um\n- item *dois* com [link](http://x)\n\n```css\n.form { display: grid }\n```\n\n1. primeiro"
	for _, cursor := range []bool{false, true} {
		lines := renderMarkdown(text, 60, 4, cursor)
		for i, l := range lines {
			if w := ansi.StringWidth(l); w != 60 {
				t.Errorf("linha %d tem %d colunas: %q", i, w, ansi.Strip(l))
			}
		}
		plainText := ansi.Strip(strings.Join(lines, "\n"))
		for _, want := range []string{"Causa", " 240px 1fr ", "não cabe", gItem + " item um", "link", ".form { display: grid }", "css", "1. primeiro"} {
			if !strings.Contains(plainText, want) {
				t.Errorf("faltou %q em:\n%s", want, plainText)
			}
		}
		if strings.Contains(plainText, "**") || strings.Contains(plainText, "](") {
			t.Errorf("marcas que deviam sumir:\n%s", plainText)
		}
	}
	// An open code block is drawn as code while it streams.
	lines := renderMarkdown("veja:\n```go\nfunc x() {", 40, 0, true)
	if !strings.Contains(ansi.Strip(strings.Join(lines, "\n")), "func x() {") {
		t.Error("bloco de código aberto")
	}
}

func TestEditor(t *testing.T) {
	e := newEditor()
	e.Insert("olá")
	e.Insert("\n")
	e.Insert("mundo")
	if e.Value() != "olá\nmundo" || e.row != 1 || e.col != 5 {
		t.Fatalf("inserir: %q %d %d", e.Value(), e.row, e.col)
	}
	e.Key("home")
	e.Key("backspace")
	if e.Value() != "olámundo" || e.col != 3 {
		t.Errorf("apagar a quebra: %q %d", e.Value(), e.col)
	}
	e.Key("ctrl+k")
	if e.Value() != "olá" {
		t.Errorf("ctrl+k: %q", e.Value())
	}
	e.Key("ctrl+w")
	if !e.Empty() {
		t.Errorf("ctrl+w: %q", e.Value())
	}

	e.Remember("primeiro")
	e.Remember("segundo")
	e.Reset()
	e.Insert("pri")
	if !e.Search() || e.Value() != "primeiro" {
		t.Errorf("ctrl+r: %q", e.Value())
	}

	e.Reset()
	e.Insert(strings.Repeat("x", 25))
	rows := e.layout(10)
	if len(rows) != 3 || e.cursorRow(rows) != 2 {
		t.Errorf("layout: %+v cursor %d", rows, e.cursorRow(rows))
	}
}

func TestFilterCommands(t *testing.T) {
	if items := filterCommands("/mem"); len(items) == 0 || items[0].name != "/memoria" {
		t.Errorf("/mem: %+v", items)
	}
	if items := filterCommands("/memória"); len(items) == 0 || items[0].name != "/memoria" {
		t.Errorf("com acento: %+v", items)
	}
	if items := filterCommands("/"); len(items) != len(commands) {
		t.Errorf("tudo: %d", len(items))
	}
	if items := filterCommands("/zzz"); len(items) != 0 {
		t.Errorf("nada: %+v", items)
	}
	for in, want := range map[string]string{"/mem": "/memoria", "/memo": "/memoria", "/sa": "/sair", "/sr": "/sr", "/mra": "/mra", "/par": "/parar", "/parar": "/parar"} {
		if got := commandByPrefix(in); got != want {
			t.Errorf("commandByPrefix(%q) = %q, quero %q", in, got, want)
		}
	}
	if got := commandByPrefix("/p"); got == "/parar" {
		t.Error("/p também é /print e /papel: não para tudo")
	}
}

func TestCommandWithCapitals(t *testing.T) {
	m := testModel(t)
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	settle(m, m.command("/MEMÓRIA"))
	if m.screen != scrMemoria {
		t.Errorf("/MEMÓRIA abre a memória: %v", m.screen)
	}
}

func TestPlainText(t *testing.T) {
	for in, want := range map[string]string{
		"\x1b[31mvermelho\x1b[0m fim": "vermelho fim",
		"a\tb":                        "a    b",
		"linha\r\noutra":              "linha\noutra",
		"10%\r50%\r100%":              "100%",
		"fim\r":                       "fim",
		"sino\a e nulo\x00":           "sino e nulo",
	} {
		if got := plainText(in); got != want {
			t.Errorf("plainText(%q) = %q, quero %q", in, got, want)
		}
	}
}

// fakeProvider answers every request with a short text.
type fakeProvider struct{}

func (fakeProvider) Name() string                        { return "falso" }
func (fakeProvider) Capabilities() provider.Capabilities { return provider.Capabilities{} }
func (fakeProvider) Complete(_ context.Context, req provider.Request) (*provider.Response, error) {
	if req.OnText != nil {
		req.OnText("pronto")
	}
	return &provider.Response{
		Message: provider.Message{Role: provider.RoleAssistant, Blocks: []provider.Block{{Type: provider.BlockText, Text: "pronto"}}},
		Stop:    provider.StopEndTurn,
		Usage:   provider.Usage{InputTokens: 100, OutputTokens: 10, CacheReadTokens: 900},
	}, nil
}

func testModel(t *testing.T) *Model {
	t.Helper()
	return testModelWith(t, fakeProvider{})
}

func testModelWith(t *testing.T, prov provider.Provider) *Model {
	t.Helper()
	dir := t.TempDir()
	roles, err := role.Load()
	if err != nil {
		t.Fatal(err)
	}
	rt, err := agent.NewRuntime(context.Background(), agent.Options{
		Config:   config.Default(),
		Provider: prov,
		Registry: tool.NewRegistry(),
		Roles:    roles,
		Store:    agent.OpenStore(t.TempDir(), "s1"),
		Project:  dir,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = rt.Close() })
	mem := memory.Open(t.TempDir()+"/notas", t.TempDir()+"/indice.json", nil, memory.Thresholds{})
	mem.SetProject(dir)
	if _, err := mem.WriteAs("Docker", "o docker usa a porta 8080", memory.AuthorUser); err != nil {
		t.Fatal(err)
	}
	m := newModel(context.Background(), Options{
		Runtime: rt, Memory: mem, Gate: permission.NewGate(permission.DefaultRules()), Project: dir, SessionID: "s1",
		Banner: func(cols, rows int) []string {
			out := make([]string, rows)
			for i := range out {
				out[i] = strings.Repeat("*", cols)
			}
			return out
		},
		Sessions: func() ([]agent.SessionMeta, error) { return nil, nil },
		Home:     config.Home{Dir: t.TempDir()},
	})
	// The tests never touch the clipboard of the machine.
	m.copyText = func(string) tea.Cmd { return nil }
	return m
}

// settle runs a command of the interface and hands back what it brings, as
// the program would.
func settle(m *Model, cmd tea.Cmd) {
	if cmd == nil {
		return
	}
	msg := cmd()
	if batch, ok := msg.(tea.BatchMsg); ok {
		for _, c := range batch {
			settle(m, c)
		}
		return
	}
	_, next := m.Update(msg)
	settle(m, next)
}

// press sends keys and returns the command of the last one.
func press(m *Model, keys ...string) tea.Cmd {
	var cmd tea.Cmd
	for _, k := range keys {
		var msg tea.KeyPressMsg
		switch k {
		case "enter":
			msg = tea.KeyPressMsg{Code: tea.KeyEnter}
		case "esc":
			msg = tea.KeyPressMsg{Code: tea.KeyEscape}
		case "tab":
			msg = tea.KeyPressMsg{Code: tea.KeyTab}
		case "shift+tab":
			msg = tea.KeyPressMsg{Code: tea.KeyTab, Mod: tea.ModShift}
		case "up":
			msg = tea.KeyPressMsg{Code: tea.KeyUp}
		case "down":
			msg = tea.KeyPressMsg{Code: tea.KeyDown}
		case "space":
			msg = tea.KeyPressMsg{Code: tea.KeySpace, Text: " "}
		default:
			if rest, ok := strings.CutPrefix(k, "ctrl+"); ok {
				msg = tea.KeyPressMsg{Code: rune(rest[0]), Mod: tea.ModCtrl}
			} else if rest, ok := strings.CutPrefix(k, "alt+"); ok {
				msg = tea.KeyPressMsg{Code: rune(rest[0]), Mod: tea.ModAlt}
			} else {
				r := []rune(k)
				msg = tea.KeyPressMsg{Code: r[0], Text: k}
			}
		}
		_, cmd = m.Update(msg)
	}
	return cmd
}

func typeText(m *Model, text string) {
	for _, r := range text {
		if r == ' ' {
			press(m, "space")
			continue
		}
		press(m, string(r))
	}
}

// checkScreen draws the screen and checks it is exactly the terminal: every
// row as wide as it, as many rows as it has.
func checkScreen(t *testing.T, m *Model, what string) string {
	t.Helper()
	out := m.render()
	rows := strings.Split(out, "\n")
	if len(rows) != m.h {
		t.Errorf("%s em %d×%d: %d linhas", what, m.w, m.h, len(rows))
	}
	for i, r := range rows {
		if w := ansi.StringWidth(r); w != m.w {
			t.Errorf("%s em %d×%d: linha %d tem %d colunas: %q", what, m.w, m.h, i, w, ansi.Strip(r))
			break
		}
	}
	return ansi.Strip(out)
}

func TestScreens(t *testing.T) {
	m := testModel(t)
	for _, size := range [][2]int{{80, 24}, {120, 40}, {200, 60}} {
		m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		got := checkScreen(t, m, "início")
		if !strings.Contains(got, "Mister está pronto em") || !strings.Contains(got, "Escreva ao Mister") {
			t.Errorf("início:\n%s", got)
		}
	}

	m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	m.started = true
	host := agent.HostID
	m.conv(host).add(&entry{kind: eUser, at: time.Now(), text: "O formulário quebra em tela pequena."})
	_, recalled := m.Update(recallMsg{agent: host, names: []string{"docker", "sessao-antiga"}})
	settle(m, recalled)
	m.Update(textMsg{agent: host, delta: "Achei. O formulário usa um grid de largura fixa.\n\n**Causa**\n\n- `grid-template-columns: 240px 1fr`"})
	edit := tool.Call{Name: "editar_arquivo", Input: json.RawMessage(`{"caminho":"web/cadastro.css","antigo":"grid-template-columns: 240px 1fr;","novo":"grid-template-columns: minmax(0, 240px) 1fr;\n@media (max-width: 480px) { .form { grid-template-columns: 1fr; } }"}`)}
	m.Update(toolCallMsg{agent: host, call: edit, at: time.Now()})
	m.Update(toolResultMsg{agent: host, call: edit, res: tool.Result{Content: "ok"}, at: time.Now()})
	shell := tool.Call{Name: "rodar_comando", Input: json.RawMessage(`{"comando":"npm run build"}`)}
	m.Update(toolCallMsg{agent: host, call: shell, at: time.Now()})
	m.Update(toolResultMsg{agent: host, call: shell, res: tool.Result{Content: "[código 1, 4,2s]\nerro\nmais erro", IsError: true}, at: time.Now()})
	shot := tool.Call{Name: "tirar_print", Input: json.RawMessage(`{"url":"localhost:5173/cadastro","tamanho":"celular"}`)}
	m.Update(toolCallMsg{agent: host, call: shot, at: time.Now()})
	m.Update(textMsg{agent: host, delta: "Corrigi o grid"})
	m.working = true
	got := checkScreen(t, m, "conversa")
	for _, want := range []string{"você", "lembrou", "o docker usa a porta 8080", "conversa anterior", "Achei.", "Causa", "editar", "web/cadastro.css", "+2 −1", "terminal", "código 1", "print", "tirando", "Corrigi o grid", "trabalhando", "modo automático"} {
		if !strings.Contains(got, want) {
			t.Errorf("faltou %q na conversa:\n%s", want, got)
		}
	}
	press(m, "ctrl+o")
	checkScreen(t, m, "conversa aberta")

	// The drawer of commands.
	typeText(m, "/mem")
	got = checkScreen(t, m, "gaveta")
	if !strings.Contains(got, "Gaveta de comandos") || !strings.Contains(got, "/memoria") {
		t.Errorf("gaveta:\n%s", got)
	}
	settle(m, press(m, "enter"))
	if m.screen != scrMemoria {
		t.Fatalf("enter na gaveta abre a memória: %v", m.screen)
	}
	got = checkScreen(t, m, "memória")
	if !strings.Contains(got, "Docker") || !strings.Contains(got, "você gravou com #") || !strings.Contains(got, "· projeto ·") {
		t.Errorf("memória:\n%s", got)
	}
	press(m, "tab")
	checkScreen(t, m, "memória filtrada")
	m.Update(tea.WindowSizeMsg{Width: 90, Height: 30})
	checkScreen(t, m, "memória estreita")
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	press(m, "esc")
	if m.screen != scrConversa {
		t.Errorf("esc fecha a memória")
	}

	// Help.
	m.working = false
	m.ed.Reset()
	press(m, "?")
	got = checkScreen(t, m, "ajuda")
	if !strings.Contains(got, "Threads") || !strings.Contains(got, "automático ↔ permissão") {
		t.Errorf("ajuda:\n%s", got)
	}
	if strings.Contains(got, "ctrl+t") || strings.Contains(got, "osaico") {
		t.Errorf("a ajuda não fala mais do mosaico:\n%s", got)
	}
	press(m, "esc")
	if m.screen != scrConversa {
		t.Fatal("esc fecha a ajuda")
	}

	// Modes and the permission card.
	press(m, "shift+tab")
	if m.opts.Gate.Mode() != permission.Ask || !strings.Contains(checkScreen(t, m, "modo"), "modo permissão") {
		t.Error("shift+tab troca o modo")
	}
	press(m, "shift+tab")
	reply := make(chan bool, 1)
	m.Update(permAskMsg{req: permission.Request{AgentID: host, Tool: "rodar_comando", Target: "git push --force origin master", Rule: "push forçado", Reason: "reescreve o remoto"}, reply: reply})
	got = checkScreen(t, m, "permissão")
	for _, want := range []string{"pedido de permissão", "regra: push forçado", "git push --force origin master", "Por que parou: reescreve o remoto.", "aprova e roda"} {
		if !strings.Contains(got, want) {
			t.Errorf("faltou %q no cartão:\n%s", want, got)
		}
	}
	typeText(m, "x")
	press(m, "enter")
	select {
	case <-reply:
		t.Fatal("com texto no campo, enter não aprova")
	default:
	}
	m.ed.Reset()
	press(m, "enter")
	select {
	case <-reply:
		t.Fatal("enter logo que o cartão aparece não aprova: era para o que estava na tela")
	default:
	}
	m.perm.shown = time.Now().Add(-permGuard)
	press(m, "enter")
	select {
	case ok := <-reply:
		if !ok {
			t.Error("enter aprova")
		}
	default:
		t.Fatal("enter com o campo vazio aprova")
	}
	if m.perm != nil {
		t.Error("o cartão some depois da resposta")
	}

	// Too small.
	m.Update(tea.WindowSizeMsg{Width: 60, Height: 20})
	if got := m.render(); !strings.Contains(ansi.Strip(got), "terminal pequeno demais") {
		t.Errorf("terminal pequeno:\n%s", ansi.Strip(got))
	}
}

func TestSendAndRemember(t *testing.T) {
	m := testModel(t)
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	typeText(m, "#o banco roda na porta 5434")
	settle(m, press(m, "enter"))
	notes, err := m.opts.Memory.List()
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, n := range notes {
		if strings.Contains(n.Body, "porta 5434") && n.Meta.Authors[0] == memory.AuthorUser {
			found = true
		}
	}
	if !found {
		t.Errorf("# grava a memória como sua: %+v", notes)
	}

	typeText(m, "oi")
	_, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if !m.working || cmd == nil {
		t.Fatal("enter manda ao host")
	}
	msg := cmd()
	m.Update(msg)
	if m.working {
		t.Error("o turno termina")
	}
	if got := checkScreen(t, m, "depois do turno"); !strings.Contains(got, "oi") {
		t.Errorf("mensagem do usuário:\n%s", got)
	}
}

func TestShellCommand(t *testing.T) {
	m := testModel(t)
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	typeText(m, "!echo oi")
	settle(m, press(m, "enter"))
	if len(m.shellNotes) != 1 || !strings.Contains(m.shellNotes[0], "oi") || !strings.Contains(m.shellNotes[0], "código 0") {
		t.Errorf("o ! roda e guarda a saída para o host: %q", m.shellNotes)
	}
}

func TestPermissionCardKeys(t *testing.T) {
	m := testModel(t)
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	settle(m, m.openMemory())
	typeText(m, "porta")
	if m.mem.search.Value() != "porta" {
		t.Fatalf("a busca recebe o texto: %q", m.mem.search.Value())
	}
	reply := make(chan bool, 1)
	m.Update(permAskMsg{req: permission.Request{AgentID: agent.HostID, Tool: "rodar_comando", Target: "git push --force"}, reply: reply})
	m.perm.shown = time.Now().Add(-permGuard)
	press(m, "enter")
	select {
	case <-reply:
		t.Fatal("enter na busca da memória busca, não aprova")
	default:
	}
	press(m, "esc")
	if ok := <-reply; ok {
		t.Error("esc nega")
	}
}

func TestDrawerDoesNotGuessQuit(t *testing.T) {
	m := testModel(t)
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	typeText(m, "/sr")
	press(m, "enter")
	if m.quitting {
		t.Fatal("/sr com enter não sai")
	}
	m.ed.Reset()
	m.drawer.close()
	typeText(m, "/sa")
	press(m, "enter")
	if !m.quitting {
		t.Error("/sa é o começo de /sair")
	}
}

func TestMemoryDeleteAndEdit(t *testing.T) {
	m := testModel(t)
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	if _, err := m.opts.Memory.WriteAs("Banco", "o banco roda na porta 5434", memory.AuthorUser); err != nil {
		t.Fatal(err)
	}
	settle(m, m.openMemory())
	if len(m.mem.shown) < 2 {
		t.Fatalf("notas: %d", len(m.mem.shown))
	}
	first, _ := m.mem.current()
	press(m, "d")
	m.mem.sel = 1
	if cmd := press(m, "s"); cmd != nil {
		t.Error("a pergunta era sobre outra nota; s não apaga a escolhida agora")
	}
	// Without the question, the s went to the search.
	press(m, "esc")
	m.mem.sel = 0
	press(m, "d")
	settle(m, press(m, "s"))
	if _, err := m.opts.Memory.Read(first.Name); err == nil {
		t.Errorf("s apaga a nota da pergunta: %s", first.Name)
	}

	press(m, "e")
	if !m.mem.editing || m.ed.Empty() {
		t.Fatal("e edita a nota no campo")
	}
	m.listThreads = func() []agent.ThreadInfo {
		return []agent.ThreadInfo{{Number: 1, ID: "t1", Status: agent.StatusRunning}}
	}
	press(m, "alt+1")
	if m.screen != scrThread {
		t.Fatalf("alt+1 abre a thread 1: %v", m.screen)
	}
	if m.mem.editing || !m.ed.Empty() {
		t.Error("sair da tela da memória larga a edição e o texto da nota")
	}
}

func TestMemoryScreenShowsTheScope(t *testing.T) {
	m := testModel(t)
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	store := m.opts.Memory
	if _, err := store.WriteScoped("Atalho", "o gh fica em ~/.local/bin", memory.AuthorMister, true); err != nil {
		t.Fatal(err)
	}
	store.SetProject("/outro/projeto")
	if _, err := store.WriteAs("Segredo", "nota de outro projeto", memory.AuthorUser); err != nil {
		t.Fatal(err)
	}
	store.SetProject(m.opts.Project)
	settle(m, m.openMemory())
	var names []string
	for _, n := range m.mem.all {
		names = append(names, n.Title)
	}
	if len(names) != 2 || slices.Contains(names, "Segredo") {
		t.Errorf("a tela lista só as notas desta pasta e as gerais: %v", names)
	}
	got := checkScreen(t, m, "memória com escopo")
	if strings.Contains(got, "Segredo") {
		t.Errorf("nota de outro projeto na tela:\n%s", got)
	}
	for _, want := range []string{"· geral ·", "· projeto ·"} {
		if !strings.Contains(got, want) {
			t.Errorf("faltou %q na lista:\n%s", want, got)
		}
	}
	for i, n := range m.mem.shown {
		m.mem.sel = i
		want := "do projeto: só aparece nas pastas acima"
		if n.Title == "Atalho" {
			want = "geral: aparece em qualquer projeto"
		}
		if got := strings.Join(m.memDetail(46, &m.mem), "\n"); !strings.Contains(got, want) {
			t.Errorf("detalhe de %s sem %q:\n%s", n.Title, want, got)
		}
	}
}

func TestPermissionCardShowsTheWholeCommand(t *testing.T) {
	m := testModel(t)
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 24})
	m.started = true
	var lines []string
	for i := range 40 {
		lines = append(lines, fmt.Sprintf("linha %d", i))
	}
	reply := make(chan bool, 1)
	m.Update(permAskMsg{req: permission.Request{AgentID: agent.HostID, Tool: "rodar_comando", Target: "make build \x1b[8m; rm -rf ~/x"}, reply: reply})
	if got := checkScreen(t, m, "cartão com código escondido"); !strings.Contains(got, "␛[8m; rm -rf ~/x") {
		t.Errorf("o cartão mostra o comando inteiro:\n%s", got)
	}
	m.perm.req.Target = strings.Join(lines, "\n")
	press(m, "ctrl+o")
	got := checkScreen(t, m, "cartão aberto")
	if !strings.Contains(got, "aprova e roda") || !strings.Contains(got, "linhas abaixo") {
		t.Errorf("o comando aberto rola e as teclas ficam:\n%s", got)
	}
	m.ed.Set("um\ndois\ntrês\nquatro\ncinco\nseis")
	m.perms = append(m.perms, &permCard{req: permission.Request{AgentID: "outra", Target: "git push --force"}, reply: make(chan bool, 1)})
	if got := checkScreen(t, m, "cartão aberto com o campo alto"); !strings.Contains(got, "aprova e roda") {
		t.Errorf("com o campo alto as teclas ficam:\n%s", got)
	}
	m.ed.Reset()
	m.perms = nil
	for range 60 {
		press(m, "down")
	}
	if got := checkScreen(t, m, "cartão no fim"); !strings.Contains(got, "linha 39") || !strings.Contains(got, "linhas acima") {
		t.Errorf("↓ chega ao fim do comando:\n%s", got)
	}
}

func TestPlain(t *testing.T) {
	plain = true
	defer func() { plain = false }()
	m := testModel(t)
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	got := m.render()
	if strings.Contains(got, "\x1b[") {
		t.Error("NO_COLOR não escreve códigos de cor")
	}
	if !strings.Contains(got, "["+gMark+" mister]") {
		t.Errorf("etiquetas entre colchetes:\n%s", got)
	}
}

func TestTabsAndThread(t *testing.T) {
	m := testModel(t)
	now := time.Now()
	threads := []agent.ThreadInfo{
		{Number: 1, ID: "rotas-api", Status: agent.StatusRunning, Task: "testes da api", Since: now.Add(-134 * time.Second), Stats: agent.Stats{HistoryBytes: 412 << 20}},
		{Number: 2, ID: "form-cadastro", Status: agent.StatusWaiting, Question: "o botão fica verde?", Since: now.Add(-time.Minute)},
		{Number: 3, ID: "refatorar-auth", Status: agent.StatusQueued, Report: "esperando memória: faltam cerca de 300 MB"},
		{Number: 4, ID: "docs-readme", Status: agent.StatusDone, Report: "README.md e mais 2 arquivos", Since: now.Add(-200 * time.Second), Finished: now},
		{Number: 5, ID: "lint-fix", Status: agent.StatusFailed, Report: "o thread falhou: índice fora do limite", Since: now.Add(-8 * time.Second), Finished: now},
	}
	m.listThreads = func() []agent.ThreadInfo { return threads }
	m.refreshThreads()
	m.Update(toolCallMsg{agent: "rotas-api", call: tool.Call{Name: "rodar_comando", Input: json.RawMessage(`{"comando":"go test ./api/..."}`)}, at: now})
	m.conv("rotas-api").add(&entry{kind: eTask, at: now, text: "testes da api"})
	m.Update(textMsg{agent: "docs-readme", delta: "Escrevi o README."})
	m.notice("docs-readme", "thread terminou")
	if !strings.Contains(m.flash, "docs-readme terminou") || !strings.Contains(m.flash, "alt+4") {
		t.Errorf("aviso de thread: %q", m.flash)
	}
	m.notice("form-cadastro", "thread parou com uma pergunta ao host")
	if !strings.Contains(m.flash, "pergunta") {
		t.Errorf("aviso de pergunta: %q", m.flash)
	}

	m.started = true
	m.memUsed, m.memLimit = 3<<30, 8<<30
	sizes := [][2]int{{80, 24}, {120, 40}, {200, 50}}

	// The host, with the tabs above the field and the memory in the footer.
	for _, size := range sizes {
		m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		got := checkScreen(t, m, "host com threads")
		for _, want := range []string{"host", "1 " + gWorking, "5 " + gFail, "memória", "de " + agent.FormatBytes(8<<30)} {
			if !strings.Contains(got, want) {
				t.Errorf("faltou %q no host %v:\n%s", want, size, got)
			}
		}
		for _, gone := range []string{"ctrl+t", "threads 1 de", "fila 1"} {
			if strings.Contains(got, gone) {
				t.Errorf("o rodapé não tem mais %q:\n%s", gone, got)
			}
		}
	}
	m.memLimit = 0
	if got := checkScreen(t, m, "memória sem teto"); !strings.Contains(got, "sem teto") {
		t.Errorf("sem limite, o rodapé diz sem teto:\n%s", got)
	}

	// ↑ goes into the tabs, on the open one; ← → choose, Enter opens. In 80
	// columns the keys of the tabs keep the whole footer, without the memory.
	m.memLimit = 8 << 30
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	press(m, "up")
	if !m.tabs || m.tabSel != 0 {
		t.Fatalf("↑ no campo vazio entra nas abas, na do host: %v %d", m.tabs, m.tabSel)
	}
	if got := checkScreen(t, m, "navegando nas abas"); !strings.Contains(got, "esc volta ao campo") || strings.Contains(got, "memória") {
		t.Errorf("o rodapé mostra só as teclas das abas:\n%s", got)
	}
	press(m, "left")
	if m.tabSel != 0 {
		t.Errorf("← na primeira aba fica nela: %d", m.tabSel)
	}
	press(m, "right", "right")
	checkScreen(t, m, "aba 2 escolhida")
	if m.screen != scrConversa {
		t.Error("escolher não abre")
	}
	press(m, "enter")
	if m.tabs || m.screen != scrThread || m.threadID != "form-cadastro" {
		t.Fatalf("enter abre a thread escolhida: %v %v %q", m.tabs, m.screen, m.threadID)
	}
	press(m, "up")
	if m.tabSel != 2 {
		t.Errorf("↑ numa thread entra nas abas na dela: %d", m.tabSel)
	}
	for range 9 {
		press(m, "right")
	}
	if m.tabSel != len(threads) {
		t.Errorf("→ na última aba fica nela: %d", m.tabSel)
	}
	press(m, "left", "left", "left", "left", "left", "enter")
	if m.tabs || m.screen != scrConversa {
		t.Fatalf("enter na aba host volta à conversa: %v %v", m.tabs, m.screen)
	}

	// Esc and ↓ go back to the field without changing the screen; any other
	// key goes back too and lands in the field.
	press(m, "up", "right", "esc")
	if m.tabs || m.screen != scrConversa {
		t.Errorf("esc volta ao campo sem trocar: %v %v", m.tabs, m.screen)
	}
	press(m, "up", "right", "down")
	if m.tabs || m.screen != scrConversa {
		t.Errorf("↓ volta ao campo sem trocar: %v %v", m.tabs, m.screen)
	}
	press(m, "up", "a")
	if m.tabs || m.ed.Value() != "a" {
		t.Errorf("outra tecla volta ao campo e escreve nele: %v %q", m.tabs, m.ed.Value())
	}

	// With text of several lines, ↑ climbs the lines and only goes into the
	// tabs from the first.
	m.ed.Set("um\ndois\ntrês")
	for i, want := range []bool{false, false, true} {
		press(m, "up")
		if m.tabs != want {
			t.Fatalf("↑ número %d: abas %v, devia %v (linha %d)", i+1, m.tabs, want, m.ed.row)
		}
	}
	press(m, "esc")
	if m.ed.Value() != "um\ndois\ntrês" {
		t.Errorf("entrar e sair das abas não mexe no texto: %q", m.ed.Value())
	}

	// The drawer keeps the ↑.
	m.ed.Reset()
	typeText(m, "/")
	if !m.drawer.open {
		t.Fatal("/ abre a gaveta")
	}
	press(m, "up")
	if m.tabs || !m.drawer.open {
		t.Errorf("com a gaveta aberta o ↑ é dela: abas %v, gaveta %v", m.tabs, m.drawer.open)
	}
	m.ed.Reset()
	m.drawer.close()

	// An open thread: its conversation, its tab in gold, and in the footer
	// what it does, for how long and the size of its conversation.
	press(m, "alt+1")
	if m.screen != scrThread || m.threadID != "rotas-api" {
		t.Fatalf("alt+1 abre a thread 1: %v %q", m.screen, m.threadID)
	}
	for _, size := range sizes {
		m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		got := checkScreen(t, m, "thread aberta")
		for _, want := range []string{"thread 1 · rotas-api", "host pediu", "testes da api", "1 " + gWorking + " rotas-api", "Escreva à thread 1", "para a thread", "conversa", "%", "2m1"} {
			if !strings.Contains(got, want) {
				t.Errorf("faltou %q na thread %v:\n%s", want, size, got)
			}
		}
		if size[0] >= 120 && !strings.Contains(got, "go test ./api/...") {
			t.Errorf("o rodapé diz o que a thread faz %v:\n%s", size, got)
		}
		if strings.Contains(got, "a mensagem vai para o host") || strings.Contains(got, "mosaico") {
			t.Errorf("sobrou texto do mosaico %v:\n%s", size, got)
		}
	}
	for _, c := range []struct{ id, want string }{
		{"form-cadastro", "esperando resposta do host"},
		{"refatorar-auth", "na fila · esperando memória"},
		{"docs-readme", "concluída"},
		{"lint-fix", "caiu"},
	} {
		m.openThread(c.id)
		if got := checkScreen(t, m, "rodapé de "+c.id); !strings.Contains(got, c.want) {
			t.Errorf("o rodapé de %s diz %q:\n%s", c.id, c.want, got)
		}
	}

	// Esc in an open thread stops it, and the screen stays.
	m.openThread("rotas-api")
	press(m, "esc")
	if m.screen != scrThread || !strings.Contains(m.flash, "thread 1") {
		t.Errorf("esc na thread é para ela: %v %q", m.screen, m.flash)
	}
}

func TestManyTabsIn80Columns(t *testing.T) {
	m := testModel(t)
	var threads []agent.ThreadInfo
	for i := 1; i <= 10; i++ {
		threads = append(threads, agent.ThreadInfo{Number: i, ID: fmt.Sprintf("thread-nome-longo-%02d", i), Status: agent.StatusRunning, Since: time.Now()})
	}
	m.listThreads = func() []agent.ThreadInfo { return threads }
	m.started = true
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m.openThread(threads[0].ID)
	strip := func(what string) string {
		t.Helper()
		got := checkScreen(t, m, what)
		row := ansi.Strip(m.threadStrip())
		if !strings.Contains(got, row) {
			t.Errorf("%s: a faixa não está na tela", what)
		}
		if used := ansi.StringWidth(strings.TrimRight(row, " ")); used > m.w-2 {
			t.Errorf("%s: a faixa encosta na borda (%d de %d): %q", what, used, m.w, row)
		}
		return row
	}
	press(m, "up", "left")
	if row := strip("host escolhido"); !strings.Contains(row, "host") || !strings.Contains(row, "›") || strings.Contains(row, "‹") {
		t.Errorf("com a host escolhida, a faixa começa nela e marca que tem mais à direita: %q", row)
	}
	for range 10 {
		press(m, "right")
	}
	if row := strip("thread 10 escolhida"); !strings.Contains(row, "10 "+gWorking+" thread-nome-longo-10") || !strings.Contains(row, "‹") {
		t.Errorf("a faixa acompanha a aba escolhida: %q", row)
	}
	press(m, "enter")
	if m.threadID != threads[9].ID {
		t.Fatalf("enter abre a thread 10: %q", m.threadID)
	}
	if row := strip("thread 10 aberta"); !strings.Contains(row, "thread-nome-longo-10") {
		t.Errorf("fora das abas, a faixa acompanha a aberta: %q", row)
	}
	m.Update(tea.WindowSizeMsg{Width: 200, Height: 50})
	if row := strip("10 threads no desktop"); strings.Contains(row, "‹") || strings.Contains(row, "›") {
		t.Errorf("com espaço, a faixa mostra todas: %q", row)
	}
}

func TestHostWithoutThreadsHasNoTabs(t *testing.T) {
	m := testModel(t)
	m.started = true
	m.conv(agent.HostID).add(&entry{kind: eUser, at: time.Now(), text: "oi"})
	for _, size := range [][2]int{{80, 24}, {200, 50}} {
		m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		got := checkScreen(t, m, "host sem threads")
		if strings.Contains(got, " host ") || strings.Contains(got, "abas") {
			t.Errorf("sem thread, sem faixa e sem a dica das abas %v:\n%s", size, got)
		}
	}
	press(m, "up")
	if m.tabs {
		t.Error("sem thread, ↑ não entra nas abas")
	}
}

func TestMessageToThread(t *testing.T) {
	m := testModel(t)
	m.listThreads = func() []agent.ThreadInfo {
		return []agent.ThreadInfo{{Number: 1, ID: "nao-existe", Status: agent.StatusRunning}}
	}
	m.started = true
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	press(m, "alt+1")

	// The runtime refuses: the message leaves the thread and goes back to the
	// field, and nothing went to the host.
	typeText(m, "olha o teste")
	settle(m, press(m, "enter"))
	if m.ed.Value() != "olha o teste" || !strings.Contains(m.flash, "não existe thread") {
		t.Errorf("a mensagem recusada volta ao campo: %q, aviso %q", m.ed.Value(), m.flash)
	}
	for _, e := range m.conv("nao-existe").entries {
		if e.kind == eUser {
			t.Errorf("a mensagem recusada sai da conversa: %q", e.text)
		}
	}
	if m.working || len(m.conv(agent.HostID).entries) > 0 {
		t.Error("a mensagem à thread não vai ao host")
	}

	// The prefixes work as on the host.
	m.ed.Reset()
	typeText(m, "#a api sobe na porta 9000")
	settle(m, press(m, "enter"))
	notes, err := m.opts.Memory.List()
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, n := range notes {
		found = found || strings.Contains(n.Body, "porta 9000")
	}
	if !found {
		t.Error("# na thread grava na memória")
	}
}

// slowProvider holds the answer until the turn is stopped.
type slowProvider struct{ fakeProvider }

func (slowProvider) Complete(ctx context.Context, _ provider.Request) (*provider.Response, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

// startTurn sends text and runs the turn away from the test, as the program
// would; the returned channel brings the end of the turn.
func startTurn(t *testing.T, m *Model, text string) chan tea.Msg {
	t.Helper()
	typeText(m, text)
	_, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if !m.working || cmd == nil {
		t.Fatal("enter manda ao host")
	}
	done := make(chan tea.Msg, 1)
	go func() { done <- cmd() }()
	return done
}

func TestEscBeforeTheAnswerGivesTheMessageBack(t *testing.T) {
	m := testModelWith(t, slowProvider{})
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	done := startTurn(t, m, "arrume o login")
	typeText(m, "e o cadastro")
	press(m, "esc")
	m.Update(<-done)

	if got := m.ed.Value(); got != "arrume o login\ne o cadastro" {
		t.Errorf("campo = %q; a mensagem volta acima do que foi escrito depois", got)
	}
	if n := len(m.conv(agent.HostID).entries); n != 0 {
		t.Errorf("a conversa ficou com %d blocos; a mensagem sai dela", n)
	}
	if got := checkScreen(t, m, "depois de tirar a mensagem"); strings.Contains(got, "interrompido") {
		t.Errorf("nada foi interrompido aos olhos do usuário:\n%s", got)
	}
	if n := m.opts.Runtime.Host().Stats().Messages; n != 0 {
		t.Errorf("o host ficou com %d mensagens", n)
	}
}

func TestEscAfterTheFirstWordOnlyStops(t *testing.T) {
	m := testModelWith(t, slowProvider{})
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	done := startTurn(t, m, "arrume o login")
	m.Update(textMsg{agent: agent.HostID, delta: "Vou olhar"})
	press(m, "esc")
	m.Update(<-done)

	if !m.ed.Empty() {
		t.Errorf("campo = %q; depois da resposta começar, o esc só para", m.ed.Value())
	}
	got := checkScreen(t, m, "depois de parar")
	if !strings.Contains(got, "arrume o login") || !strings.Contains(got, "interrompido") {
		t.Errorf("a mensagem fica e o turno aparece interrompido:\n%s", got)
	}
}

// drag selects from one cell to another with the mouse and lets go.
func drag(m *Model, x0, y0, x1, y1 int) tea.Cmd {
	m.View()
	m.Update(tea.MouseClickMsg{X: x0, Y: y0, Button: tea.MouseLeft})
	m.Update(tea.MouseMotionMsg{X: x1, Y: y1, Button: tea.MouseLeft})
	_, cmd := m.Update(tea.MouseReleaseMsg{X: x1, Y: y1, Button: tea.MouseLeft})
	return cmd
}

// find is the cell where text starts on the screen.
func find(t *testing.T, m *Model, text string) (int, int) {
	t.Helper()
	for y, l := range strings.Split(ansi.Strip(m.render()), "\n") {
		if i := strings.Index(l, text); i >= 0 {
			return ansi.StringWidth(l[:i]), y
		}
	}
	t.Fatalf("%q não está na tela", text)
	return 0, 0
}

func TestSelectingCopiesAndBackspaceDeletesInTheField(t *testing.T) {
	m := testModel(t)
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	var copied []string
	m.copyText = func(s string) tea.Cmd {
		copied = append(copied, s)
		return nil
	}
	typeText(m, "conserte o botão azul")
	x, y := find(t, m, "botão azul")
	drag(m, x, y, x+len([]rune("botão azul"))-1, y)
	if len(copied) != 1 || copied[0] != "botão azul" {
		t.Fatalf("copiado = %q, quero o trecho selecionado", copied)
	}
	if got := ansi.Strip(m.View().Content); !strings.Contains(got, "botão azul") {
		t.Errorf("a seleção não pode mudar o texto da tela:\n%s", got)
	}
	press(m, "backspace")
	if got := m.ed.Value(); got != "conserte o " {
		t.Errorf("campo = %q; o backspace apaga só o selecionado", got)
	}

	// Selected all, from the mark of the field past the end of the text.
	typeText(m, "x")
	_, y = find(t, m, "conserte")
	drag(m, 0, y, m.w-1, y)
	if got := copied[len(copied)-1]; got != "conserte o x" {
		t.Errorf("copiado = %q, quero o texto todo do campo", got)
	}
	press(m, "backspace")
	if !m.ed.Empty() {
		t.Errorf("campo = %q; selecionado tudo, o backspace apaga tudo", m.ed.Value())
	}

	// A key clears the selection: the next backspace is a backspace.
	typeText(m, "abc")
	x, y = find(t, m, "abc")
	drag(m, x, y, x+1, y)
	press(m, "c")
	press(m, "backspace")
	if got := m.ed.Value(); got != "abc" {
		t.Errorf("campo = %q; a tecla depois da seleção desfaz a seleção", got)
	}
}

func TestSelectingTheConversationCopiesItsText(t *testing.T) {
	m := testModel(t)
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	typeText(m, "primeira linha")
	press(m, "shift+enter")
	typeText(m, "segunda linha")
	settle(m, press(m, "enter"))
	var copied string
	m.copyText = func(s string) tea.Cmd {
		copied = s
		return nil
	}
	x0, y0 := find(t, m, "primeira")
	x1, y1 := find(t, m, "segunda linha")
	drag(m, x0, y0, x1+len("segunda linha")-1, y1)
	if copied != "primeira linha\nsegunda linha" {
		t.Errorf("copiado = %q, quero o texto sem as margens", copied)
	}
}

func TestCtrlVPastesTheLastCopy(t *testing.T) {
	t.Setenv("WAYLAND_DISPLAY", "")
	m := testModel(t)
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	typeText(m, "porta 5434")
	x, y := find(t, m, "5434")
	drag(m, x, y, x+3, y)
	press(m, "ctrl+e")
	typeText(m, " e ")
	settle(m, press(m, "ctrl+v"))
	if got := m.ed.Value(); got != "porta 5434 e 5434" {
		t.Errorf("campo = %q; ctrl+v cola o último texto copiado", got)
	}
}

func TestFirstWordAfterTheEscKeepsTheMessage(t *testing.T) {
	m := testModelWith(t, slowProvider{})
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	done := startTurn(t, m, "arrume o login")
	press(m, "esc")
	m.Update(textMsg{agent: agent.HostID, delta: "Vou"})
	m.Update(<-done)
	if !m.ed.Empty() || len(m.conv(agent.HostID).entries) == 0 {
		t.Errorf("a palavra chegou antes do fim do turno: a mensagem fica (campo %q)", m.ed.Value())
	}
}
