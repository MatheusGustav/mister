package tui

import (
	"context"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/MatheusGustav/mister/internal/agent"
	"github.com/MatheusGustav/mister/internal/permission"
)

var memoryQuestion = agent.Question{
	AgentID: agent.HostID,
	Text:    "Onde a memória aparece na conversa do host?",
	Options: []string{"No rodapé, com a barra", "Só quando passar de 80%", "Em lugar nenhum"},
}

// ask puts a question on the interface, as the Bridge does.
func ask(m *Model, q agent.Question) chan agent.Answer {
	reply := make(chan agent.Answer, 1)
	q.Options = append([]string(nil), q.Options...)
	m.Update(askMsg{q: q, reply: reply})
	return reply
}

// rowWith is the row of the screen that has text.
func rowWith(screen, text string) string {
	for _, r := range strings.Split(screen, "\n") {
		if strings.Contains(r, text) {
			return r
		}
	}
	return ""
}

// pastGuard makes the card in front old enough for Enter.
func pastGuard(m *Model) {
	if m.quest != nil {
		m.quest.shown = time.Now().Add(-permGuard)
	}
	if m.perm != nil {
		m.perm.shown = time.Now().Add(-permGuard)
	}
}

func noAnswer(t *testing.T, reply chan agent.Answer, what string) {
	t.Helper()
	select {
	case a := <-reply:
		t.Fatalf("%s: não deveria responder, respondeu %+v", what, a)
	default:
	}
}

func answered(t *testing.T, reply chan agent.Answer, what string) agent.Answer {
	t.Helper()
	select {
	case a := <-reply:
		return a
	default:
		t.Fatalf("%s: deveria ter respondido", what)
	}
	return agent.Answer{}
}

func sameInts(a, b []int) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestQuestionCardScreens(t *testing.T) {
	m := testModel(t)
	m.started = true
	ask(m, memoryQuestion)
	for _, size := range [][2]int{{80, 24}, {120, 40}} {
		m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		got := checkScreen(t, m, "pergunta")
		for _, want := range []string{"pergunta do Mister", "host", memoryQuestion.Text, gField + " 1  No rodapé, com a barra", "  2  Só quando passar de 80%", "  4  Outra resposta (digite)", "↑↓ escolher   enter responde   esc dispensa", "parado esperando sua resposta"} {
			if !strings.Contains(got, want) {
				t.Errorf("faltou %q no cartão %v:\n%s", want, size, got)
			}
		}
		if strings.Contains(got, "1 de") || strings.Contains(got, "pedido de permissão") {
			t.Errorf("com um cartão só, sem contagem nem cartão de permissão:\n%s", got)
		}
	}

	// A long option and a long question in 80 columns: cut, never past the
	// line.
	m.quest.q.Options[1] = strings.Repeat("uma opção bem comprida que não cabe ", 6)
	m.quest.q.Text = strings.Repeat("uma pergunta comprida demais ", 20)
	m.quest.q.Multi = true
	m.quest.marked = make([]bool, len(m.quest.q.Options))
	m.quest.marked[1] = true
	for _, size := range [][2]int{{80, 24}, {120, 40}} {
		m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		got := checkScreen(t, m, "opção comprida")
		for _, want := range []string{"2  [x] uma opção bem comprida", "[ ] Outra resposta (digite)", "espaço marca", "enter confirma"} {
			if !strings.Contains(got, want) {
				t.Errorf("faltou %q no cartão %v:\n%s", want, size, got)
			}
		}
		if r := rowWith(got, "2  [x] uma opção"); !strings.HasSuffix(strings.TrimRight(r, " "), gMore) {
			t.Errorf("a opção comprida é cortada com %s: %q", gMore, r)
		}
		rows := 0
		for _, r := range strings.Split(got, "\n") {
			if strings.Contains(r, "pergunta comprida") {
				rows++
			}
		}
		if rows != 3 || !strings.HasSuffix(strings.TrimRight(rowWith(got, "pergunta do Mister"), " "), "host") {
			t.Errorf("a pergunta comprida vai em três linhas: %d:\n%s", rows, got)
		}
	}

	// With the field tall in 80×24, the card gives way from the top and the
	// keys stay.
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m.ed.Set("um\ndois\ntrês\nquatro\ncinco\nseis")
	got := checkScreen(t, m, "pergunta com o campo alto")
	if !strings.Contains(got, "esc dispensa") || !strings.Contains(got, "enter responde com ele") {
		t.Errorf("com o campo alto, as teclas ficam:\n%s", got)
	}
}

func TestQuestionSingleChoice(t *testing.T) {
	m := testModel(t)
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})

	reply := ask(m, memoryQuestion)
	press(m, "enter")
	noAnswer(t, reply, "enter logo que o cartão aparece")
	press(m, "2")
	noAnswer(t, reply, "número logo que o cartão aparece")
	if m.quest.sel != 1 {
		t.Errorf("o número antes da hora só escolhe: %d", m.quest.sel)
	}
	pastGuard(m)
	press(m, "up", "up", "up")
	if m.quest.sel != 0 || m.tabs {
		t.Errorf("↑ escolhe e para na primeira, sem ir às abas: %d %v", m.quest.sel, m.tabs)
	}
	press(m, "down", "down", "down", "down", "down")
	if m.quest.sel != 3 {
		t.Errorf("↓ para em Outra resposta: %d", m.quest.sel)
	}
	press(m, "enter")
	noAnswer(t, reply, "enter em Outra resposta sem texto")
	if !strings.Contains(m.flash, "escreva a resposta no campo") {
		t.Errorf("enter em Outra resposta pede o texto: %q", m.flash)
	}
	press(m, "space")
	if !m.ed.Empty() {
		t.Errorf("espaço numa escolha única não vai para o campo: %q", m.ed.Value())
	}
	press(m, "up", "enter")
	if a := answered(t, reply, "enter"); !sameInts(a.Chosen, []int{2}) || a.Text != "" || a.Dismissed {
		t.Errorf("enter responde a escolhida: %+v", a)
	}
	if m.quest != nil || !strings.Contains(m.flash, "respondido") {
		t.Errorf("o cartão some e avisa: %v %q", m.quest, m.flash)
	}

	reply = ask(m, memoryQuestion)
	pastGuard(m)
	press(m, "2")
	if a := answered(t, reply, "número"); !sameInts(a.Chosen, []int{1}) {
		t.Errorf("o número responde direto: %+v", a)
	}

	// Writing goes to the field and is the other answer.
	reply = ask(m, memoryQuestion)
	pastGuard(m)
	press(m, "5")
	noAnswer(t, reply, "número além das opções")
	m.ed.Reset()
	press(m, "4")
	if m.quest.sel != 3 || !m.ed.Empty() {
		t.Errorf("o número de Outra resposta só escolhe: %d %q", m.quest.sel, m.ed.Value())
	}
	press(m, "up")
	typeText(m, "no topo 2 vezes")
	got := checkScreen(t, m, "pergunta com texto")
	for _, want := range []string{gField + " 4  Outra resposta: no topo 2 vezes", "com texto no campo, enter responde com ele"} {
		if !strings.Contains(got, want) {
			t.Errorf("faltou %q:\n%s", want, got)
		}
	}
	press(m, "up")
	if m.tabs {
		t.Error("com texto no campo, ↑ não sai para as abas enquanto a pergunta espera")
	}
	press(m, "enter")
	if a := answered(t, reply, "texto"); a.Text != "no topo 2 vezes" || len(a.Chosen) != 0 {
		t.Errorf("enter com texto responde com ele: %+v", a)
	}
	if !m.ed.Empty() || m.working {
		t.Errorf("o texto vira resposta, não mensagem ao host: %q %v", m.ed.Value(), m.working)
	}

	reply = ask(m, memoryQuestion)
	press(m, "esc")
	if a := answered(t, reply, "esc"); !a.Dismissed {
		t.Errorf("esc dispensa: %+v", a)
	}
	if m.quest != nil || !strings.Contains(m.flash, "dispensada") {
		t.Errorf("o cartão some e avisa: %v %q", m.quest, m.flash)
	}
}

func TestQuestionManyChoices(t *testing.T) {
	m := testModel(t)
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	q := memoryQuestion
	q.Multi = true

	reply := ask(m, q)
	pastGuard(m)
	press(m, "enter")
	noAnswer(t, reply, "enter sem nada marcado")
	if !strings.Contains(m.flash, "marque") {
		t.Errorf("enter sem marca pede para marcar: %q", m.flash)
	}
	press(m, "space", "down", "space", "space", "3")
	if !m.quest.marked[0] || m.quest.marked[1] || !m.quest.marked[2] || m.quest.sel != 2 {
		t.Errorf("espaço e número marcam e desmarcam: %v %d", m.quest.marked, m.quest.sel)
	}
	if !m.ed.Empty() {
		t.Errorf("espaço e número marcam, não vão para o campo: %q", m.ed.Value())
	}
	got := checkScreen(t, m, "várias marcadas")
	for _, want := range []string{"1  [x] No rodapé", "2  [ ] Só quando", gField + " 3  [x] Em lugar nenhum", "4  [ ] Outra resposta (digite)"} {
		if !strings.Contains(got, want) {
			t.Errorf("faltou %q:\n%s", want, got)
		}
	}
	press(m, "down", "space")
	if !strings.Contains(m.flash, "escreva a resposta no campo") {
		t.Errorf("espaço em Outra resposta pede o texto: %q", m.flash)
	}
	press(m, "enter")
	if a := answered(t, reply, "enter com marcas"); !sameInts(a.Chosen, []int{0, 2}) || a.Text != "" {
		t.Errorf("enter responde as marcadas: %+v", a)
	}

	// The marks and the text answer together.
	reply = ask(m, q)
	pastGuard(m)
	press(m, "2")
	typeText(m, "e no topo")
	if got := checkScreen(t, m, "marca e texto"); !strings.Contains(got, gField+" 4  [x] Outra resposta: e no topo") {
		t.Errorf("o texto marca Outra resposta:\n%s", got)
	}
	press(m, "enter")
	if a := answered(t, reply, "marca e texto"); !sameInts(a.Chosen, []int{1}) || a.Text != "e no topo" {
		t.Errorf("marcas e texto respondem juntos: %+v", a)
	}

	reply = ask(m, q)
	press(m, "1", "esc")
	if a := answered(t, reply, "esc"); !a.Dismissed || len(a.Chosen) != 0 {
		t.Errorf("esc dispensa mesmo com marcas: %+v", a)
	}
}

func TestQuestionAndPermissionWaitTheirTurn(t *testing.T) {
	m := testModel(t)
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	perm := permission.Request{AgentID: agent.HostID, Tool: "rodar_comando", Target: "git push --force", Rule: "push forçado", Reason: "reescreve o remoto"}

	// A question arrives with a permission open.
	allow := make(chan bool, 1)
	m.Update(permAskMsg{req: perm, reply: allow})
	reply := ask(m, memoryQuestion)
	if m.perm == nil || m.quest != nil || len(m.quests) != 1 {
		t.Fatalf("a permissão chegou antes e fica na frente: %v %v %d", m.perm, m.quest, len(m.quests))
	}
	got := checkScreen(t, m, "permissão com pergunta na fila")
	for _, want := range []string{"pedido de permissão", "1 de 2", "Depois deste: pergunta do host: Onde a memória"} {
		if !strings.Contains(got, want) {
			t.Errorf("faltou %q:\n%s", want, got)
		}
	}
	pastGuard(m)
	press(m, "1")
	noAnswer(t, reply, "número com o cartão de permissão na frente")
	if m.ed.Value() != "1" {
		t.Errorf("com a permissão na frente, o número vai para o campo: %q", m.ed.Value())
	}
	m.ed.Reset()
	press(m, "esc")
	noAnswer(t, reply, "esc do cartão de permissão")
	if ok := <-allow; ok {
		t.Error("esc nega a permissão")
	}
	if m.quest == nil || m.perm != nil {
		t.Fatal("depois da permissão vem a pergunta")
	}
	press(m, "enter")
	noAnswer(t, reply, "enter logo que a pergunta vem para a frente")
	pastGuard(m)
	press(m, "enter")
	if a := answered(t, reply, "pergunta depois da permissão"); !sameInts(a.Chosen, []int{0}) {
		t.Errorf("a pergunta responde a primeira: %+v", a)
	}

	// A permission arrives with a question open, and another question after.
	reply = ask(m, memoryQuestion)
	m.Update(permAskMsg{req: perm, reply: allow})
	later := ask(m, agent.Question{AgentID: agent.HostID, Text: "E a cor?", Options: []string{"verde", "ouro"}})
	if m.quest == nil || m.perm != nil || len(m.perms) != 1 || len(m.quests) != 1 {
		t.Fatalf("a pergunta chegou antes e fica na frente: %v %v", m.quest, m.perm)
	}
	got = checkScreen(t, m, "pergunta com permissão na fila")
	if !strings.Contains(got, "pergunta do Mister") || !strings.Contains(got, "1 de 3") || strings.Contains(got, "pedido de permissão") {
		t.Errorf("a pergunta fica na frente e conta os que esperam:\n%s", got)
	}
	press(m, "esc")
	if a := answered(t, reply, "esc"); !a.Dismissed {
		t.Errorf("esc dispensa: %+v", a)
	}
	if m.perm == nil || m.quest != nil {
		t.Fatal("depois da pergunta vem a permissão, que chegou antes da outra pergunta")
	}
	if got := checkScreen(t, m, "permissão com pergunta depois"); !strings.Contains(got, "Depois deste: pergunta do host: E a cor?") {
		t.Errorf("o cartão diz que a próxima é uma pergunta:\n%s", got)
	}
	pastGuard(m)
	press(m, "enter")
	if ok := <-allow; !ok {
		t.Error("enter aprova")
	}
	if m.quest == nil || m.quest.q.Text != "E a cor?" {
		t.Fatal("por fim vem a outra pergunta")
	}
	pastGuard(m)
	press(m, "2")
	if a := answered(t, later, "última"); !sameInts(a.Chosen, []int{1}) {
		t.Errorf("a última pergunta responde: %+v", a)
	}
	if m.quest != nil || m.perm != nil {
		t.Error("sem cartões no fim")
	}
}

func TestQuestionWithTheFocusOnTheTabs(t *testing.T) {
	m := testModel(t)
	m.listThreads = func() []agent.ThreadInfo {
		return []agent.ThreadInfo{{Number: 1, ID: "rotas-api", Status: agent.StatusRunning, Since: time.Now()}}
	}
	m.refreshThreads()
	m.started = true
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	press(m, "up")
	if !m.tabs {
		t.Fatal("↑ entra nas abas")
	}
	reply := ask(m, memoryQuestion)
	pastGuard(m)
	got := checkScreen(t, m, "pergunta com o foco nas abas")
	if !strings.Contains(got, "pergunta do Mister") || !strings.Contains(got, "esc volta ao campo") {
		t.Errorf("o cartão aparece e o rodapé é das abas:\n%s", got)
	}
	press(m, "right", "enter")
	noAnswer(t, reply, "enter nas abas")
	if m.screen != scrThread || m.quest == nil {
		t.Fatalf("enter nas abas abre a aba e a pergunta continua: %v %v", m.screen, m.quest)
	}
	press(m, "up")
	if m.tabs || m.quest.sel != 0 {
		t.Errorf("com a pergunta aberta, ↑ no campo vazio escolhe a opção: %v %d", m.tabs, m.quest.sel)
	}
	m.tabs = true
	press(m, "esc")
	noAnswer(t, reply, "esc nas abas")
	if m.tabs || m.quest == nil {
		t.Fatal("esc nas abas volta ao campo, sem dispensar")
	}
	press(m, "3")
	if a := answered(t, reply, "na thread aberta"); !sameInts(a.Chosen, []int{2}) {
		t.Errorf("de volta ao campo, o número responde: %+v", a)
	}
}

func TestQuestionOnTheMemoryScreen(t *testing.T) {
	m := testModel(t)
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	settle(m, m.openMemory())
	typeText(m, "porta")
	reply := ask(m, memoryQuestion)
	pastGuard(m)
	press(m, "enter", "1")
	noAnswer(t, reply, "enter e número com a busca da memória")
	if m.mem.search.Value() != "porta1" {
		t.Errorf("as teclas vão para a busca: %q", m.mem.search.Value())
	}
	checkScreen(t, m, "pergunta na memória")
	press(m, "esc")
	if a := answered(t, reply, "esc"); !a.Dismissed {
		t.Errorf("esc dispensa: %+v", a)
	}
}

func TestQuestionGoneAndQuit(t *testing.T) {
	m := testModel(t)
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})

	// The Bridge takes the card away when the agent stops waiting.
	b := NewBridge()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := b.Questioner()(ctx, memoryQuestion); err == nil {
		t.Fatal("com o ctx cancelado, a pergunta fica sem resposta")
	}
	if len(b.pending) != 2 {
		t.Fatalf("a Bridge manda a pergunta e a retirada: %d", len(b.pending))
	}
	for _, msg := range b.pending {
		m.Update(msg)
	}
	if m.quest != nil || len(m.quests) != 0 {
		t.Error("a pergunta retirada some da tela")
	}

	first := ask(m, memoryQuestion)
	second := make(chan agent.Answer, 1)
	m.Update(askMsg{q: memoryQuestion, reply: second})
	m.Update(askGoneMsg{reply: second})
	if m.quest == nil || len(m.quests) != 0 {
		t.Error("a retirada da fila não mexe na da frente")
	}
	m.Update(askGoneMsg{reply: first})
	if m.quest != nil {
		t.Error("a retirada da frente some com o cartão")
	}

	reply := ask(m, memoryQuestion)
	queued := ask(m, memoryQuestion)
	m.quit()
	if !answered(t, reply, "sair").Dismissed || !answered(t, queued, "sair na fila").Dismissed {
		t.Error("sair dispensa as perguntas")
	}
}
