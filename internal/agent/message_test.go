package agent

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/MatheusGustav/mister/internal/config"
	"github.com/MatheusGustav/mister/internal/provider"
	"github.com/MatheusGustav/mister/internal/tool"
)

// A message that arrives while a tool runs goes in after the tool results,
// in the order it came, and the turn goes on without stopping.
func TestAgent_DirectMessageGoesInAtTheNextPause(t *testing.T) {
	t.Parallel()
	var h *harness
	h = newHarness(t, Settings{}, func(n int, req provider.Request) (*provider.Response, error) {
		if n == 0 {
			return use(toolUse{id: "1", name: "trabalho", input: map[string]any{}}), nil
		}
		return say("fim"), nil
	}, simpleTool("trabalho", false, func(context.Context) tool.Result {
		h.agent.deliver("primeira")
		h.agent.deliver("segunda")
		return tool.OK("feito")
	}))

	got, err := h.agent.Run(context.Background(), "vai")
	if err != nil {
		t.Fatal(err)
	}
	if got != "fim" || h.provider.count() != 2 {
		t.Fatalf("o turno deveria seguir até o fim: %q em %d pedidos", got, h.provider.count())
	}
	last := h.provider.request(1).Messages
	blocks := last[len(last)-1].Blocks
	if len(blocks) != 3 || blocks[0].Type != provider.BlockToolResult ||
		blocks[1].Text != directMessage("primeira") || blocks[2].Text != directMessage("segunda") {
		t.Errorf("o resultado da ferramenta vem primeiro, depois as mensagens na ordem: %+v", blocks)
	}
	if left := h.agent.takeInbox(); len(left) != 0 {
		t.Errorf("a caixa deveria ficar vazia: %q", left)
	}
}

// A message that arrives while the last answer is written would be lost if
// the turn ended: the turn goes on with it.
func TestAgent_DirectMessageAtTheEndOfTheTurnKeepsItGoing(t *testing.T) {
	t.Parallel()
	var h *harness
	h = newHarness(t, Settings{}, func(n int, req provider.Request) (*provider.Response, error) {
		if n == 0 {
			h.agent.deliver("mais uma coisa")
			return say("pronto"), nil
		}
		return say("pronto de novo"), nil
	})

	got, err := h.agent.Run(context.Background(), "vai")
	if err != nil {
		t.Fatal(err)
	}
	if got != "pronto de novo" {
		t.Errorf("a resposta é a do fim, depois da mensagem: %q", got)
	}
	msgs := h.provider.request(1).Messages
	if len(msgs) != 3 || msgs[1].Role != provider.RoleAssistant || msgs[2].Text() != directMessage("mais uma coisa") {
		t.Errorf("a mensagem deveria vir depois da resposta, como fala do usuário: %+v", msgs)
	}
}

// directSession is a session whose host delegates the thread "alvo" and ends
// its turn, so the test talks to the thread while it works.
func directSession(t *testing.T, cfg func(*config.Config), threads func(n int, req provider.Request) (*provider.Response, error)) *session {
	t.Helper()
	c := testConfig()
	if cfg != nil {
		cfg(&c)
	}
	s := newSession(t, c,
		func(n int, _ provider.Request) (*provider.Response, error) {
			if n == 0 {
				return delegate("alvo", "a tarefa"), nil
			}
			return say("ok"), nil
		}, threads)
	if _, err := s.rt.Send(context.Background(), "delegue"); err != nil {
		t.Fatal(err)
	}
	return s
}

// hostNotesOf returns the notices about direct messages in the host's last request.
func hostNotesOf(s *session) []string {
	var last provider.Request
	for i := range s.provider.count() {
		if req := s.provider.request(i); !isThread(req) {
			last = req
		}
	}
	var out []string
	for _, b := range last.Messages[len(last.Messages)-1].Blocks {
		if strings.HasPrefix(b.Text, noticePrefix+"o usuário escreveu direto") {
			out = append(out, b.Text)
		}
	}
	return out
}

func TestRuntime_MessageToARunningThreadDoesNotStopIt(t *testing.T) {
	t.Parallel()
	started, release := make(chan struct{}), make(chan struct{})
	pause := make(chan string, 1)
	s := directSession(t, nil, func(n int, req provider.Request) (*provider.Response, error) {
		switch n {
		case 0:
			close(started)
			<-release
			return use(toolUse{id: "c", name: "rodar_comando", input: map[string]any{"comando": "true"}}), nil
		case 1:
			pause <- lastMessage(req)
			return say("feito"), nil
		}
		return say("pedido a mais"), nil
	})
	<-started
	for _, text := range []string{"use a tabela nova", "e rode os testes"} {
		effect, err := s.rt.MessageThread(context.Background(), "alvo", text)
		if err != nil || !strings.Contains(effect, "próxima pausa") {
			t.Fatalf("thread rodando: %q, %v", effect, err)
		}
	}
	close(release)
	got := <-pause
	first := strings.Index(got, directMessage("use a tabela nova"))
	second := strings.Index(got, directMessage("e rode os testes"))
	if first < 0 || second < first {
		t.Errorf("as duas mensagens deveriam entrar na pausa, na ordem:\n%s", got)
	}
	info := waitStatus(t, s.rt, "alvo", StatusDone)
	if info.Report != "feito" {
		t.Errorf("o thread deveria terminar a mesma rodada: %q", info.Report)
	}

	if _, err := s.rt.Send(context.Background(), "e aí?"); err != nil {
		t.Fatal(err)
	}
	notes := hostNotesOf(s)
	if len(notes) != 2 || !strings.Contains(notes[0], "thread alvo") || !strings.Contains(notes[0], "use a tabela nova") ||
		!strings.Contains(notes[1], "e rode os testes") {
		t.Errorf("o host deveria saber das duas mensagens, uma vez: %q", notes)
	}
	if _, err := s.rt.Send(context.Background(), "e agora?"); err != nil {
		t.Fatal(err)
	}
	if notes := hostNotesOf(s); len(notes) != 0 {
		t.Errorf("o aviso vai uma vez só: %q", notes)
	}
}

func TestRuntime_MessageAtTheEndOfTheRoundIsNotLost(t *testing.T) {
	t.Parallel()
	started, release := make(chan struct{}), make(chan struct{})
	var second string
	s := directSession(t, nil, func(n int, req provider.Request) (*provider.Response, error) {
		if n == 0 {
			close(started)
			<-release
			return say("primeiro relatório"), nil
		}
		second = lastMessage(req)
		return say("segundo relatório"), nil
	})
	<-started
	if _, err := s.rt.MessageThread(context.Background(), "alvo", "faltou o teste"); err != nil {
		t.Fatal(err)
	}
	close(release)
	info := waitStatus(t, s.rt, "alvo", StatusDone)
	if info.Report != "segundo relatório" || second != directMessage("faltou o teste") {
		t.Errorf("a rodada deveria seguir com a mensagem: %q, %q", info.Report, second)
	}
}

// lateJournal delivers a message when the history is rewritten, which
// happens when the round's prints are dropped: after the turn's last look at
// the inbox and before the thread is marked finished.
// Threads in these tests have no journal of their own, so it keeps nothing.
type lateJournal struct {
	once    sync.Once
	deliver func()
}

func (j *lateJournal) Append(provider.Message) error { return nil }

func (j *lateJournal) Reset([]provider.Message) error {
	j.once.Do(j.deliver)
	return nil
}

func TestRuntime_MessageAfterTheTurnsLastLookIsNotLost(t *testing.T) {
	t.Parallel()
	var (
		s      *session
		effect string
		err    error
		second string
		// The thread may call the model before directSession returns: it
		// waits for s.
		ready = make(chan struct{})
	)
	s = directSession(t, nil, func(n int, req provider.Request) (*provider.Response, error) {
		if n > 0 {
			second = lastMessage(req)
			return say("segundo relatório"), nil
		}
		<-ready
		// Runs in the thread's goroutine: a print in the history makes the
		// end of the round rewrite it, and the rewrite brings the message.
		s.rt.mu.Lock()
		a := s.rt.threads["alvo"].agent
		s.rt.mu.Unlock()
		a.locked(func() {
			first := a.history[0]
			first.Blocks = append([]provider.Block(nil), first.Blocks...)
			first.Blocks[0].Images = []provider.Image{{MediaType: "image/png", Data: []byte("x")}}
			a.history[0] = first
		})
		a.journal = &lateJournal{deliver: func() {
			effect, err = s.rt.MessageThread(context.Background(), "alvo", "chegou tarde")
		}}
		return say("primeiro relatório"), nil
	})
	close(ready)
	info := waitStatus(t, s.rt, "alvo", StatusDone)
	if err != nil || !strings.Contains(effect, "próxima pausa") {
		t.Fatalf("a mensagem deveria ir para o thread ainda rodando: %q, %v", effect, err)
	}
	if info.Report != "segundo relatório" || second != directMessage("chegou tarde") {
		t.Errorf("o thread deveria voltar com a mensagem que chegou depois da última olhada: %q, %q", info.Report, second)
	}
}

// Stopped in the middle of a tool, the thread reads the message in that same
// pause, before the note that it was stopped: it is in the conversation when
// it comes back.
func TestRuntime_MessageThenStopDuringATool(t *testing.T) {
	t.Parallel()
	started := make(chan struct{})
	var back provider.Request
	s := directSession(t, nil, func(n int, req provider.Request) (*provider.Response, error) {
		if n == 0 {
			close(started)
			return use(toolUse{id: "s", name: "rodar_comando", input: map[string]any{"comando": "sleep 60"}}), nil
		}
		back = req
		return say("voltei"), nil
	})
	<-started
	waitStatus(t, s.rt, "alvo", StatusRunning)
	if _, err := s.rt.MessageThread(context.Background(), "alvo", "pare e use outro jeito"); err != nil {
		t.Fatal(err)
	}
	if !s.rt.StopThread("alvo") {
		t.Fatal("deveria parar")
	}
	info := waitStatus(t, s.rt, "alvo", StatusInterrupted)
	if strings.Contains(info.Report, unreadDirect) {
		t.Errorf("a mensagem foi lida na pausa, não fica pendente: %q", info.Report)
	}
	if _, err := s.rt.MessageThread(context.Background(), "alvo", "pode seguir"); err != nil {
		t.Fatal(err)
	}
	waitStatus(t, s.rt, "alvo", StatusDone)
	var history strings.Builder
	for _, m := range back.Messages {
		history.WriteString(m.Text())
		for _, b := range m.Blocks {
			history.WriteString(b.Text)
		}
	}
	h := history.String()
	if i, j := strings.Index(h, directMessage("pare e use outro jeito")), strings.Index(h, interruptedTools); i < 0 || j < i {
		t.Errorf("a primeira mensagem deveria estar na conversa, antes do aviso de interrupção:\n%s", h)
	}
	if !strings.HasSuffix(h, directMessage("pode seguir")) {
		t.Errorf("a segunda mensagem é a que o traz de volta:\n%s", h)
	}
}

// Stopped while the model was answering, the thread never read the message:
// it is kept and goes before the next one.
func TestRuntime_MessageUnreadWhenStoppedIsKept(t *testing.T) {
	t.Parallel()
	started, release := make(chan struct{}), make(chan struct{})
	var back string
	s := directSession(t, nil, func(n int, req provider.Request) (*provider.Response, error) {
		if n == 0 {
			close(started)
			<-release
			return nil, context.Canceled
		}
		back = lastMessage(req)
		return say("voltei"), nil
	})
	<-started
	if _, err := s.rt.MessageThread(context.Background(), "alvo", "primeira"); err != nil {
		t.Fatal(err)
	}
	if !s.rt.StopThread("alvo") {
		t.Fatal("deveria parar")
	}
	close(release)
	info := waitStatus(t, s.rt, "alvo", StatusInterrupted)
	if !strings.Contains(info.Report, unreadDirect) {
		t.Errorf("o relatório deveria dizer que ficou mensagem sem ler: %q", info.Report)
	}
	// The thread is marked stopped before the session is written, so the
	// file is looked at until it has the message.
	var pending string
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		meta, err := s.store.LoadMeta()
		if err != nil {
			t.Fatal(err)
		}
		if pending = meta.Threads[0].Pending; pending == directMessage("primeira") {
			break
		}
	}
	if pending != directMessage("primeira") {
		t.Errorf("a mensagem deveria ficar gravada como pendente: %q", pending)
	}

	effect, err := s.rt.MessageThread(context.Background(), "alvo", "segunda")
	if err != nil || effect != "voltou a trabalhar" {
		t.Fatalf("thread parado: %q, %v", effect, err)
	}
	waitStatus(t, s.rt, "alvo", StatusDone)
	if want := directMessage("primeira") + "\n\n" + directMessage("segunda"); !strings.HasSuffix(back, want) {
		t.Errorf("as duas vão juntas, na ordem:\n%s", back)
	}
}

func TestRuntime_MessageToAThreadInLine(t *testing.T) {
	t.Parallel()
	started, release := make(chan struct{}), make(chan struct{})
	var firstOfTheSecond string
	s := newSession(t, func() config.Config { c := testConfig(); c.MaxThreads = 1; return c }(),
		func(n int, _ provider.Request) (*provider.Response, error) {
			if n == 0 {
				return use(
					toolUse{id: "1", name: "delegar", input: map[string]any{"nome": "primeiro", "tarefa": "tarefa um"}},
					toolUse{id: "2", name: "delegar", input: map[string]any{"nome": "segundo", "tarefa": "tarefa dois"}},
				), nil
			}
			return say("ok"), nil
		},
		func(_ int, req provider.Request) (*provider.Response, error) {
			if strings.Contains(req.Messages[0].Text(), "tarefa um") {
				close(started)
				<-release
				return say("um feito"), nil
			}
			firstOfTheSecond = req.Messages[0].Text()
			return say("dois feito"), nil
		})
	if _, err := s.rt.Send(context.Background(), "delegue"); err != nil {
		t.Fatal(err)
	}
	<-started
	waitStatus(t, s.rt, "segundo", StatusQueued)
	effect, err := s.rt.MessageThread(context.Background(), "segundo", "comece pelo fim")
	if err != nil || !strings.Contains(effect, "quando ele começar") {
		t.Fatalf("thread na fila: %q, %v", effect, err)
	}
	close(release)
	waitStatus(t, s.rt, "segundo", StatusDone)
	if !strings.HasSuffix(firstOfTheSecond, "tarefa dois\n\n"+directMessage("comece pelo fim")) {
		t.Errorf("a mensagem deveria ir junto da tarefa quando ele começa:\n%s", firstOfTheSecond)
	}
}

func TestRuntime_MessageAnswersAThreadsQuestion(t *testing.T) {
	t.Parallel()
	var after string
	s := directSession(t, nil, func(n int, req provider.Request) (*provider.Response, error) {
		if n == 0 {
			return ask("cobra no cancelamento?"), nil
		}
		after = lastMessage(req)
		return say("fiz sem cobrar"), nil
	})
	waitStatus(t, s.rt, "alvo", StatusWaiting)
	effect, err := s.rt.MessageThread(context.Background(), "alvo", "não cobra")
	if err != nil || !strings.Contains(effect, "respondeu") {
		t.Fatalf("thread esperando: %q, %v", effect, err)
	}
	waitStatus(t, s.rt, "alvo", StatusDone)
	if after != "Resposta do usuário, escrita direto para você, sem passar pelo host:\nnão cobra" {
		t.Errorf("o thread deveria receber a resposta, dizendo que veio do usuário: %q", after)
	}
}

func TestRuntime_MessageWakesAThreadThatFinishedOrFailed(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		first  func() (*provider.Response, error)
		status string
	}{
		{"terminou", func() (*provider.Response, error) { return say("relatório"), nil }, StatusDone},
		{"caiu", func() (*provider.Response, error) { return nil, errors.New("o provedor caiu") }, StatusFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var back provider.Request
			s := directSession(t, nil, func(n int, req provider.Request) (*provider.Response, error) {
				if n == 0 {
					return tc.first()
				}
				back = req
				return say("de volta"), nil
			})
			waitStatus(t, s.rt, "alvo", tc.status)
			effect, err := s.rt.MessageThread(context.Background(), "alvo", "mais isto")
			if err != nil || effect != "voltou a trabalhar" {
				t.Fatalf("%q, %v", effect, err)
			}
			info := waitStatus(t, s.rt, "alvo", StatusDone)
			if info.Report != "de volta" || back.Messages[0].Role != provider.RoleUser ||
				back.Messages[len(back.Messages)-1].Text() != directMessage("mais isto") {
				t.Errorf("o thread deveria voltar com a conversa que tinha e a mensagem: %q", info.Report)
			}
			if _, err := s.rt.Send(context.Background(), "e aí?"); err != nil {
				t.Fatal(err)
			}
			if notes := hostNotesOf(s); len(notes) != 1 || !strings.Contains(notes[0], "voltou a trabalhar") || !strings.Contains(notes[0], "mais isto") {
				t.Errorf("aviso ao host: %q", notes)
			}
		})
	}
}

func TestRuntime_MessageToAThreadWithoutWorktree(t *testing.T) {
	t.Parallel()
	s := directSession(t, nil, func(int, provider.Request) (*provider.Response, error) { return say("feito"), nil })
	waitStatus(t, s.rt, "alvo", StatusDone)
	s.rt.mu.Lock()
	s.rt.threads["alvo"].agent = nil
	s.rt.mu.Unlock()
	if _, err := s.rt.MessageThread(context.Background(), "alvo", "oi"); err == nil || !strings.Contains(err.Error(), "worktree") {
		t.Errorf("sem worktree a mensagem não tem para onde ir: %v", err)
	}
	if _, err := s.rt.MessageThread(context.Background(), "alvo", "  "); err == nil {
		t.Error("mensagem vazia")
	}
	if _, err := s.rt.Send(context.Background(), "e aí?"); err != nil {
		t.Fatal(err)
	}
	if notes := hostNotesOf(s); len(notes) != 0 {
		t.Errorf("mensagem que não foi entregue não vira aviso: %q", notes)
	}
}
