package agent

import (
	"context"
	"testing"
	"time"

	"github.com/MatheusGustav/mister/internal/provider"
)

func waitStatus(t *testing.T, rt *Runtime, id, status string) ThreadInfo {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		for _, th := range rt.Threads() {
			if th.ID == id && th.Status == status {
				return th
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("o thread %s não chegou a %q: %+v", id, status, rt.Threads())
	return ThreadInfo{}
}

func TestRuntime_StopThreadAndMessageItBack(t *testing.T) {
	t.Parallel()
	started := make(chan struct{}, 2)
	s := newSession(t, testConfig(),
		func(n int, _ provider.Request) (*provider.Response, error) {
			if n == 0 {
				return delegate("longo", "rode para sempre"), nil
			}
			return say("ok"), nil
		},
		func(n int, req provider.Request) (*provider.Response, error) {
			if n == 0 || n == 1 {
				started <- struct{}{}
				return use(toolUse{id: "s", name: "rodar_comando", input: map[string]any{"comando": "sleep 60"}}), nil
			}
			return say("feito"), nil
		})
	if _, err := s.rt.Send(context.Background(), "vai"); err != nil {
		t.Fatal(err)
	}
	<-started
	info := waitStatus(t, s.rt, "longo", StatusRunning)
	if info.Number != 1 || info.Task == "" || info.Since.IsZero() {
		t.Errorf("informação do thread: %+v", info)
	}

	if !s.rt.StopThread("longo") {
		t.Fatal("StopThread deveria parar um thread rodando")
	}
	waitStatus(t, s.rt, "longo", StatusInterrupted)
	if s.rt.StopThread("longo") {
		t.Error("parar de novo não tem o que parar")
	}
	if s.rt.StopThread("nao-existe") {
		t.Error("thread que não existe")
	}

	// A message straight to the stopped thread is what sends it back to work.
	if _, err := s.rt.MessageThread(context.Background(), "longo", "continue"); err != nil {
		t.Fatal(err)
	}
	<-started
	waitStatus(t, s.rt, "longo", StatusRunning)
	if n := s.rt.StopThreads(); n != 1 {
		t.Errorf("StopThreads parou %d", n)
	}
	waitStatus(t, s.rt, "longo", StatusInterrupted)
	if _, err := s.rt.MessageThread(context.Background(), "nao-existe", "oi"); err == nil {
		t.Error("mensagem a um thread que não existe")
	}

	meta, stats := s.rt.HostInfo()
	if meta.ID != HostID || stats.Requests == 0 {
		t.Errorf("HostInfo: %+v %+v", meta, stats)
	}
	if s.rt.MaxThreads() < 1 || s.rt.CompactTokens() < 1 {
		t.Error("limites")
	}
}
