package agent

import (
	"context"
	"fmt"
	"time"
)

// ThreadInfo is what the interface shows of a thread.
type ThreadInfo struct {
	// Number is the thread's place in the order it was created, from 1.
	Number int
	ID     string
	Status string
	Task   string
	// Report is the report of a finished thread, the reason of one that
	// failed, or why one in line is waiting.
	Report   string
	Question string
	Root     string
	Branch   string
	Since    time.Time
	Finished time.Time
	Stats    Stats
}

// Threads returns every thread of the session, in the order they were made.
func (rt *Runtime) Threads() []ThreadInfo {
	var infos []ThreadInfo
	var agents []*Agent
	rt.locked(func() {
		for i, id := range rt.order {
			t := rt.threads[id]
			infos = append(infos, ThreadInfo{
				Number: i + 1, ID: id, Status: t.meta.Status, Task: t.meta.Task, Report: t.meta.Report,
				Question: t.meta.Question, Root: t.meta.Root, Branch: t.meta.Branch,
				Since: t.since, Finished: t.finished,
			})
			agents = append(agents, t.agent)
		}
	})
	for i, a := range agents {
		if a != nil {
			infos[i].Stats = a.Stats()
		}
	}
	return infos
}

// HostInfo returns the host's model, project, branch and measures.
func (rt *Runtime) HostInfo() (AgentMeta, Stats) {
	var meta AgentMeta
	rt.locked(func() { meta = rt.hostMeta })
	return meta, rt.host.Stats()
}

// CompactTokens is the context size at which an agent's history is compacted.
func (rt *Runtime) CompactTokens() int { return rt.opts.Config.CompactTokens }

// MaxThreads is how many threads run at once.
func (rt *Runtime) MaxThreads() int { return rt.opts.Config.MaxThreads }

// StopThread stops a thread: one running or waiting for an answer is
// cancelled, one in line leaves the line. It reports false when there was
// nothing to stop.
func (rt *Runtime) StopThread(id string) bool {
	stopped := false
	rt.locked(func() {
		t, ok := rt.threads[id]
		if !ok {
			return
		}
		switch t.meta.Status {
		case StatusRunning, StatusWaiting:
			if t.cancel != nil {
				t.cancel()
				stopped = true
			}
		case StatusQueued:
			rt.queue = without(rt.queue, id)
			t.meta.Status = StatusInterrupted
			t.meta.Report = "o usuário tirou o thread da fila antes de ele começar."
			t.queuedCtx = nil
			t.finished = rt.opts.Now()
			stopped = true
		}
	})
	if stopped {
		select {
		case rt.events <- struct{}{}:
		default:
		}
		if err := rt.saveMeta(); err != nil && rt.opts.Hooks.OnNotice != nil {
			// The screen calls this from its own loop, and the hook sends to
			// that loop: from here it would wait for itself.
			go rt.opts.Hooks.OnNotice(id, "não consegui gravar a sessão: "+err.Error())
		}
	}
	return stopped
}

// StopThreads stops every thread, and returns how many it stopped.
func (rt *Runtime) StopThreads() int {
	var ids []string
	rt.locked(func() { ids = append(ids, rt.order...) })
	n := 0
	for _, id := range ids {
		if rt.StopThread(id) {
			n++
		}
	}
	return n
}

// RetryThread sends a thread that failed or was stopped back to work, with
// the conversation it had.
func (rt *Runtime) RetryThread(ctx context.Context, id string) error {
	var (
		t      *thread
		status string
		report string
	)
	rt.locked(func() {
		if t = rt.threads[id]; t != nil {
			status, report = t.meta.Status, t.meta.Report
		}
	})
	switch {
	case t == nil:
		return fmt.Errorf("não existe thread %q nesta sessão", id)
	case status != StatusFailed && status != StatusInterrupted:
		return fmt.Errorf("o thread %s está %s; só um que caiu ou parou volta", id, status)
	case t.agent == nil:
		return fmt.Errorf("a worktree do thread %s não existe mais", id)
	}
	msg := "A rodada anterior parou antes de terminar (" + report + "). Continue a tarefa de onde parou."
	if err := rt.enqueue(ctx, t, msg); err != nil {
		return err
	}
	rt.pump()
	return rt.saveMeta()
}
