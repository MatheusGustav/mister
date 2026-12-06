package isolate

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/MatheusGustav/mister/internal/safe"
)

// The test binary is also the worker: run with MISTER_ISOLATE_WORKER=1, it
// serves the calls of the tests on stdin and stdout.
func TestMain(m *testing.M) {
	if os.Getenv("MISTER_ISOLATE_WORKER") == "1" {
		srv := NewServer(os.Stdin, os.Stdout)
		if err := srv.Serve(context.Background(), testHandler(srv)); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

var canceled atomic.Int64

func testHandler(srv *Server) Handler {
	return func(ctx context.Context, method string, params json.RawMessage) (any, error) {
		switch method {
		case "eco":
			var s string
			err := json.Unmarshal(params, &s)
			return s, err
		case "pid":
			return os.Getpid(), nil
		case "log":
			srv.Logf("baixando %d%%", 50)
			return nil, nil
		case "panic_dentro":
			panic("quebrou no pedido")
		case "panic_fora":
			// Like chromedp: a panic in a goroutine the handler does not own.
			go func() { panic("quebrou numa goroutine da biblioteca") }()
			<-ctx.Done()
			return nil, ctx.Err()
		case "espera":
			<-ctx.Done()
			canceled.Add(1)
			return nil, ctx.Err()
		case "cancelados":
			return canceled.Load(), nil
		}
		return nil, fmt.Errorf("método %q não existe", method)
	}
}

func newWorker(t *testing.T) *Worker {
	t.Helper()
	w := &Worker{
		Name: "o teste",
		Command: func() *exec.Cmd {
			cmd := exec.Command(os.Args[0])
			cmd.Env = append(os.Environ(), "MISTER_ISOLATE_WORKER=1")
			return cmd
		},
	}
	t.Cleanup(w.Close)
	return w
}

func pid(t *testing.T, w *Worker) int {
	t.Helper()
	var p int
	if err := w.Call(context.Background(), "pid", nil, &p); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestWorker_ManyCallsShareOneProcess(t *testing.T) {
	w := newWorker(t)
	first := pid(t, w)
	var wg sync.WaitGroup
	errs := make(chan error, 20)
	for i := range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			want := fmt.Sprintf("pedido %d", i)
			var got string
			if err := w.Call(context.Background(), "eco", want, &got); err != nil {
				errs <- err
				return
			}
			if got != want {
				errs <- fmt.Errorf("resposta trocada: pediu %q, veio %q", want, got)
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
	if again := pid(t, w); again != first {
		t.Errorf("o processo mudou de %d para %d sem ter caído", first, again)
	}
}

func TestWorker_BigAnswer(t *testing.T) {
	w := newWorker(t)
	// A full-page screenshot is a few MB in one line.
	want := strings.Repeat("x", 12<<20)
	var got string
	if err := w.Call(context.Background(), "eco", want, &got); err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Errorf("resposta de %d bytes, esperava %d", len(got), len(want))
	}
}

func TestWorker_PanicInTheHandlerFailsOnlyThatCall(t *testing.T) {
	w := newWorker(t)
	before := pid(t, w)
	err := w.Call(context.Background(), "panic_dentro", nil, nil)
	var remote *RemoteError
	if !errors.As(err, &remote) || !strings.Contains(err.Error(), "quebrou no pedido") {
		t.Fatalf("erro = %v, esperava o panic do pedido como RemoteError", err)
	}
	if after := pid(t, w); after != before {
		t.Errorf("o processo caiu (%d → %d) por um panic que o recover pega", before, after)
	}
}

func TestWorker_PanicOutsideKillsOnlyTheWorker(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "panicos.log")
	safe.SetLog(logPath)
	t.Cleanup(func() { safe.SetLog("") })

	w := newWorker(t)
	before := pid(t, w)

	// Another call in flight when the worker dies fails too, with the same reason.
	other := make(chan error, 1)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	go func() { other <- w.Call(ctx, "espera", nil, nil) }()
	time.Sleep(100 * time.Millisecond)

	err := w.Call(context.Background(), "panic_fora", nil, nil)
	var died *Died
	if !errors.As(err, &died) {
		t.Fatalf("erro = %v, esperava *Died", err)
	}
	if err := <-other; !errors.As(err, &died) {
		t.Errorf("a outra chamada em andamento: erro = %v, esperava *Died", err)
	}

	after := pid(t, w)
	if after == before {
		t.Errorf("a chamada seguinte deveria rodar num processo novo (era %d)", before)
	}
	log, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(log, []byte("quebrou numa goroutine da biblioteca")) {
		t.Errorf("o log de panics não guardou o stderr do processo que caiu:\n%s", log)
	}
}

func TestWorker_CancelReachesTheWorker(t *testing.T) {
	w := newWorker(t)
	var start int64
	if err := w.Call(context.Background(), "cancelados", nil, &start); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	began := time.Now()
	if err := w.Call(ctx, "espera", nil, nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("erro = %v, esperava o prazo vencido", err)
	}
	if took := time.Since(began); took > 2*time.Second {
		t.Errorf("Call levou %s para voltar depois do cancelamento", took)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		var n int64
		if err := w.Call(context.Background(), "cancelados", nil, &n); err != nil {
			t.Fatal(err)
		}
		if n == start+1 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("o pedido cancelado continuou rodando no processo auxiliar")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestWorker_LogReachesTheParent(t *testing.T) {
	w := newWorker(t)
	var mu sync.Mutex
	var lines []string
	w.Logf = func(format string, args ...any) {
		mu.Lock()
		defer mu.Unlock()
		lines = append(lines, fmt.Sprintf(format, args...))
	}
	if err := w.Call(context.Background(), "log", nil, nil); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(lines) != 1 || lines[0] != "baixando 50%" {
		t.Errorf("logs = %q", lines)
	}
}

func TestWorker_Close(t *testing.T) {
	w := newWorker(t)
	p := pid(t, w)
	w.Close()
	if err := w.Call(context.Background(), "pid", nil, nil); !errors.Is(err, ErrClosed) {
		t.Errorf("depois de Close: erro = %v, esperava ErrClosed", err)
	}
	if _, err := os.Stat(fmt.Sprintf("/proc/%d", p)); err == nil {
		t.Errorf("o processo %d continua rodando depois de Close", p)
	}
}

func TestWorker_UnknownMethod(t *testing.T) {
	w := newWorker(t)
	err := w.Call(context.Background(), "nada", nil, nil)
	var remote *RemoteError
	if !errors.As(err, &remote) {
		t.Fatalf("erro = %v, esperava RemoteError", err)
	}
}
