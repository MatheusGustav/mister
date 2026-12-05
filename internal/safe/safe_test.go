package safe

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestCall_TurnsAPanicIntoAnError(t *testing.T) {
	err := Call("o teste", func() error { panic("de propósito") })
	var p *Panic
	if !errors.As(err, &p) {
		t.Fatalf("erro = %v, quero um *Panic", err)
	}
	if p.Value != "de propósito" || len(p.Stack) == 0 {
		t.Errorf("panic incompleto: %+v", p)
	}
	if got := err.Error(); got != "o teste quebrou por dentro: de propósito" {
		t.Errorf("mensagem = %q", got)
	}
}

func TestCall_PassesTheErrorThrough(t *testing.T) {
	want := errors.New("comum")
	if err := Call("o teste", func() error { return want }); err != want {
		t.Errorf("erro = %v, quero %v", err, want)
	}
}

func TestRecover_InAGoroutineKeepsTheProcessAlive(t *testing.T) {
	var wg sync.WaitGroup
	wg.Go(func() {
		defer Recover("a goroutine", nil)
		var m map[string]int
		m["x"] = 1 // panic: assignment to entry in nil map
	})
	wg.Wait()
}

func TestRecover_WritesTheStackToTheLog(t *testing.T) {
	path := filepath.Join(t.TempDir(), "panicos.log")
	SetLog(path)
	t.Cleanup(func() { SetLog("") })

	_ = Call("o registro", func() error { panic("anotado") })

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if text := string(data); !strings.Contains(text, "o registro quebrou por dentro: anotado") || !strings.Contains(text, "goroutine") {
		t.Errorf("o log não tem a mensagem e a pilha:\n%s", text)
	}
}
