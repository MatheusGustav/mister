package agent

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/MatheusGustav/mister/internal/provider"
)

// lineHost delegates what first returns, keeps the text of every answer it
// gets back, and waits for threads until done says it has what it needs.
func lineHost(first *provider.Response, seen *[]string, mu *sync.Mutex, done func(all string) bool, after func(n int)) func(int, provider.Request) (*provider.Response, error) {
	return func(n int, req provider.Request) (*provider.Response, error) {
		if n == 0 {
			return first, nil
		}
		mu.Lock()
		for _, b := range req.Messages[len(req.Messages)-1].Blocks {
			*seen = append(*seen, b.Text)
		}
		all := strings.Join(*seen, "\n")
		mu.Unlock()
		if after != nil {
			after(n)
		}
		if done(all) {
			return say("ok"), nil
		}
		return wait(), nil
	}
}

func TestRuntime_ThreadWaitsForMemoryAndStartsOnItsOwn(t *testing.T) {
	t.Parallel()
	var (
		mu     sync.Mutex
		seen   []string
		checks atomic.Int32
		needs  atomic.Uint64
	)
	s := newSession(t, testConfig(),
		lineHost(delegate("pesado", "trabalho"), &seen, &mu,
			func(all string) bool { return strings.Contains(all, "feito") }, nil),
		func(int, provider.Request) (*provider.Response, error) { return say("feito"), nil })
	s.rt.retryEvery = 20 * time.Millisecond
	s.rt.opts.RoomForThread = func(need uint64) error {
		needs.Store(need)
		if checks.Add(1) == 1 {
			return errors.New("pouca RAM")
		}
		return nil
	}

	if _, err := s.rt.Send(context.Background(), "vai"); err != nil {
		t.Fatal(err)
	}
	all := strings.Join(seen, "\n")
	if !strings.Contains(all, "na fila (esperando memória") || !strings.Contains(all, "pouca RAM") {
		t.Errorf("a delegação não disse que o thread esperava memória:\n%s", all)
	}
	if !strings.Contains(all, "feito") {
		t.Errorf("o thread não começou sozinho quando a memória voltou:\n%s", all)
	}
	if checks.Load() < 2 {
		t.Errorf("a memória foi checada %d vezes; o timer devia checar de novo", checks.Load())
	}
	if got := needs.Load(); got != threadNeedDefault {
		t.Errorf("sem threads anteriores, a previsão devia ser o padrão: %d", got)
	}
}

func TestRuntime_ThreadWaitsForAFreePlace(t *testing.T) {
	t.Parallel()
	cfg := testConfig()
	cfg.MaxThreads = 1
	release := make(chan struct{})
	var (
		mu   sync.Mutex
		seen []string
	)
	s := newSession(t, cfg,
		lineHost(use(
			toolUse{id: "a", name: "delegar", input: map[string]any{"nome": "primeiro", "tarefa": "x"}},
			toolUse{id: "b", name: "delegar", input: map[string]any{"nome": "segundo", "tarefa": "y"}},
		), &seen, &mu,
			func(all string) bool {
				return strings.Contains(all, "=== thread primeiro") && strings.Contains(all, "=== thread segundo")
			},
			func(n int) {
				if n == 1 {
					close(release)
				}
			}),
		func(int, provider.Request) (*provider.Response, error) {
			<-release
			return say("feito"), nil
		})

	if _, err := s.rt.Send(context.Background(), "vai"); err != nil {
		t.Fatal(err)
	}
	if len(seen) < 2 || !strings.Contains(seen[0], "Já está rodando") {
		t.Fatalf("o primeiro devia rodar na hora: %v", seen)
	}
	if !strings.Contains(seen[1], "na fila (esperando vaga: 1 de 1") {
		t.Errorf("o segundo devia esperar vaga: %q", seen[1])
	}
	all := strings.Join(seen, "\n")
	if !strings.Contains(all, "=== thread segundo (terminou)") {
		t.Errorf("o segundo não rodou quando o primeiro terminou:\n%s", all)
	}
}

func TestRuntime_BrokenMemoryCheckKeepsTheThreadInLine(t *testing.T) {
	t.Parallel()
	var (
		mu   sync.Mutex
		seen []string
		ran  atomic.Bool
	)
	s := newSession(t, testConfig(),
		lineHost(delegate("pesado", "trabalho"), &seen, &mu, func(string) bool { return true }, nil),
		func(int, provider.Request) (*provider.Response, error) {
			ran.Store(true)
			return say("feito"), nil
		})
	s.rt.opts.RoomForThread = func(uint64) error { panic("medidor quebrado") }

	if _, err := s.rt.Send(context.Background(), "vai"); err != nil {
		t.Fatal(err)
	}
	if len(seen) == 0 || !strings.Contains(seen[0], "na fila") || !strings.Contains(seen[0], "quebrou por dentro") {
		t.Errorf("o panic da checagem devia deixar o thread na fila: %v", seen)
	}
	if ran.Load() {
		t.Error("o thread rodou sem a checagem de memória passar")
	}
	if !strings.Contains(s.rt.Report(), "fila de threads: 1 esperando") {
		t.Errorf("o relatório não mostra a fila:\n%s", s.rt.Report())
	}
}

func TestRuntime_ThreadNeedFollowsThePastThreads(t *testing.T) {
	t.Parallel()
	s := newSession(t, testConfig(),
		func(int, provider.Request) (*provider.Response, error) { return say("ok"), nil },
		func(int, provider.Request) (*provider.Response, error) { return say("ok"), nil })
	if got := s.rt.threadNeed(); got != threadNeedDefault {
		t.Errorf("sem threads, quero o padrão: %d", got)
	}
	big := &Agent{}
	big.stats.PeakHistoryBytes = 40 << 20
	small := &Agent{}
	small.stats.PeakHistoryBytes = 1 << 20
	s.rt.locked(func() {
		s.rt.threads["a"] = &thread{agent: big, meta: AgentMeta{ID: "a", Status: StatusDone}}
		s.rt.threads["b"] = &thread{agent: small, meta: AgentMeta{ID: "b", Status: StatusFailed}}
		s.rt.order = append(s.rt.order, "a", "b")
	})
	if got, want := s.rt.threadNeed(), uint64((40<<20+1<<20)/2*threadNeedFactor); got != want {
		t.Errorf("previsão = %d, quero a média dos picos vezes %d: %d", got, threadNeedFactor, want)
	}
}

func TestRuntime_EnqueueAtOnceRespectsTheLimit(t *testing.T) {
	t.Parallel()
	cfg := testConfig()
	cfg.MaxThreads = 1
	s := newSession(t, cfg,
		func(int, provider.Request) (*provider.Response, error) { return say("ok"), nil },
		func(int, provider.Request) (*provider.Response, error) { return say("ok"), nil })

	const callers = 200
	limit := maxQueuedFactor * cfg.MaxThreads
	var (
		wg       sync.WaitGroup
		accepted atomic.Int32
	)
	start := make(chan struct{})
	for i := range callers {
		th := &thread{meta: AgentMeta{ID: fmt.Sprint(i)}}
		wg.Go(func() {
			<-start
			if s.rt.enqueue(context.Background(), th, "x") == nil {
				accepted.Add(1)
			}
		})
	}
	close(start)
	wg.Wait()
	if got := accepted.Load(); int(got) != limit {
		t.Errorf("%d entraram na fila; o máximo é %d", got, limit)
	}
	if _, size := s.rt.queueFull(); size != limit {
		t.Errorf("a fila ficou com %d; o máximo é %d", size, limit)
	}
}

func TestRuntime_EnqueueAtOnceTakesTheThreadOnce(t *testing.T) {
	t.Parallel()
	s := newSession(t, testConfig(),
		func(int, provider.Request) (*provider.Response, error) { return say("ok"), nil },
		func(int, provider.Request) (*provider.Response, error) { return say("ok"), nil })

	th := &thread{meta: AgentMeta{ID: "caiu", Status: StatusFailed}}
	var (
		wg       sync.WaitGroup
		accepted atomic.Int32
	)
	start := make(chan struct{})
	for range 50 {
		wg.Go(func() {
			<-start
			if s.rt.enqueue(context.Background(), th, "x") == nil {
				accepted.Add(1)
			}
		})
	}
	close(start)
	wg.Wait()
	if got := accepted.Load(); got != 1 {
		t.Errorf("o mesmo thread entrou %d vezes na fila", got)
	}
	th.meta.Status = StatusRunning
	s.rt.locked(func() { s.rt.queue = nil })
	err := s.rt.enqueue(context.Background(), th, "x")
	if !errors.Is(err, errBusy) {
		t.Fatalf("um thread rodando não entra na fila, com errBusy: %v", err)
	}
	if want := "o thread caiu já está na fila ou rodando"; err.Error() != want {
		t.Errorf("mensagem = %q, quero %q", err.Error(), want)
	}
}

func TestRuntime_StopWhileTheLineMoves(t *testing.T) {
	t.Parallel()
	var (
		ran  atomic.Int32
		mu   sync.Mutex
		seen []string
	)
	s := newSession(t, testConfig(),
		lineHost(delegate("parado", "nunca rode"), &seen, &mu, func(string) bool { return true }, nil),
		func(int, provider.Request) (*provider.Response, error) {
			ran.Add(1)
			return say("rodei"), nil
		})
	// The user stops the thread while the line checks the memory for it.
	s.rt.opts.RoomForThread = func(uint64) error {
		s.rt.StopThread("parado")
		return nil
	}
	if _, err := s.rt.Send(context.Background(), "vai"); err != nil {
		t.Fatal(err)
	}
	waitStatus(t, s.rt, "parado", StatusInterrupted)
	if full, size := s.rt.queueFull(); full || size != 0 {
		t.Errorf("a fila ficou com %d", size)
	}
	if n := ran.Load(); n != 0 {
		t.Errorf("o thread parado na fila rodou %d vezes", n)
	}
	mu.Lock()
	defer mu.Unlock()
	if all := strings.Join(seen, "\n"); strings.Contains(all, "quebrou") {
		t.Errorf("a fila quebrou ao perder o thread:\n%s", all)
	}
}

func TestRuntime_BrokenBookkeepingFreesThePlace(t *testing.T) {
	t.Parallel()
	cfg := testConfig()
	cfg.MaxThreads = 1
	release := make(chan struct{})
	var (
		mu   sync.Mutex
		seen []string
	)
	s := newSession(t, cfg,
		lineHost(use(
			toolUse{id: "a", name: "delegar", input: map[string]any{"nome": "primeiro", "tarefa": "x"}},
			toolUse{id: "b", name: "delegar", input: map[string]any{"nome": "segundo", "tarefa": "y"}},
		), &seen, &mu,
			func(all string) bool {
				return strings.Contains(all, "=== thread primeiro") && strings.Contains(all, "=== thread segundo")
			},
			func(n int) {
				if n == 1 {
					close(release)
				}
			}),
		func(int, provider.Request) (*provider.Response, error) {
			<-release
			return say("feito"), nil
		})
	s.rt.opts.Hooks.OnNotice = func(id, msg string) {
		if id == "primeiro" && strings.HasPrefix(msg, "thread ") {
			panic("aviso quebrado")
		}
	}

	if _, err := s.rt.Send(context.Background(), "vai"); err != nil {
		t.Fatal(err)
	}
	all := strings.Join(seen, "\n")
	if !strings.Contains(all, "=== thread primeiro (terminou)") {
		t.Errorf("o primeiro devia constar como terminado:\n%s", all)
	}
	if !strings.Contains(all, "=== thread segundo (terminou)") {
		t.Errorf("o segundo não rodou depois que o registro do primeiro quebrou:\n%s", all)
	}
}
