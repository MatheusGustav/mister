package agent

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/MatheusGustav/mister/internal/safe"
)

// Threads start in line. delegar and continuar_thread put a thread in the
// queue, and pump starts it as soon as there is a free place (max_threads)
// and memory for one more (RoomForThread). The host does not come back to
// try again: it delegates and waits for the reports.

const (
	// maxQueuedFactor caps the line at this many times max_threads, so a host
	// in a loop cannot pile up worktrees without end.
	maxQueuedFactor = 2
	// retryEvery is how often a line stopped by memory looks again: memory
	// also frees outside the Mister (the browser closing, another program).
	retryEvery = 5 * time.Second

	// What one more thread is expected to take, from the peak history of the
	// threads that already ran. The history measures the messages; the
	// process holds about threadNeedFactor times that, with the request built
	// from them and the answer being read.
	threadNeedDefault = 48 << 20
	threadNeedMin     = 16 << 20
	threadNeedFactor  = 3
)

// errBusy is what enqueue returns for a thread that is already running,
// waiting for an answer or in line; the message keeps its id in front.
var errBusy = errors.New("já está na fila ou rodando")

// queueFull reports whether the line has no room for one more thread.
func (rt *Runtime) queueFull() (full bool, size int) {
	rt.locked(func() { full, size = rt.queueFullLocked() })
	return full, size
}

func (rt *Runtime) queueFullLocked() (full bool, size int) {
	size = len(rt.queue)
	return size >= maxQueuedFactor*rt.opts.Config.MaxThreads, size
}

// enqueue puts a thread in line to run input. What an earlier entry left
// unstarted (a session closed with the thread in line) goes before it. The
// room and the thread's state are checked under the same lock that adds, so
// two calls at once cannot both take the last place or both put the same
// thread in line.
func (rt *Runtime) enqueue(ctx context.Context, t *thread, input string) error {
	var (
		full, busy bool
		size       int
	)
	rt.locked(func() {
		busy = t.meta.Status == StatusRunning || t.meta.Status == StatusWaiting || slices.Contains(rt.queue, t.meta.ID)
		if busy {
			return
		}
		if full, size = rt.queueFullLocked(); full {
			return
		}
		if t.meta.Pending != "" {
			input = t.meta.Pending + "\n\n" + input
		}
		t.meta.Status = StatusQueued
		t.meta.Pending = input
		t.meta.Report = "esperando a vez"
		t.meta.Reported = false
		t.noticed = false
		t.queuedCtx = context.WithoutCancel(ctx)
		rt.queue = append(rt.queue, t.meta.ID)
	})
	if busy {
		return fmt.Errorf("o thread %s %w", t.meta.ID, errBusy)
	}
	if full {
		return fmt.Errorf("a fila já tem %d threads esperando, que é o máximo (o dobro de max_threads)", size)
	}
	return nil
}

// pump starts the threads in line, in order, while there is a free place and
// memory for them. It runs after every change that can open room: a new
// entry, a thread that finishes, and a timer while memory is short.
func (rt *Runtime) pump() {
	rt.pumpMu.Lock()
	defer rt.pumpMu.Unlock()
	for {
		var (
			next   *thread
			active int
		)
		rt.locked(func() {
			if !rt.closed && len(rt.queue) > 0 {
				next = rt.threads[rt.queue[0]]
				active = rt.activeLocked()
			}
		})
		if next == nil {
			return
		}
		if limit := rt.opts.Config.MaxThreads; active >= limit {
			// A thread that finishes calls pump again.
			rt.waitInLine(fmt.Sprintf("esperando vaga: %d de %d threads rodando", active, limit), false)
			return
		}
		if err := rt.roomForThread(rt.threadNeed()); err != nil {
			rt.waitInLine("esperando memória: "+err.Error(), true)
			return
		}

		fresh := next.agent.Stats().Messages == 0
		var (
			runCtx        context.Context
			cancel        context.CancelFunc
			header, input string
			moved         bool
		)
		rt.locked(func() {
			// StopThread may have taken it out of line while memory was checked.
			if moved = len(rt.queue) == 0 || rt.queue[0] != next.meta.ID || next.meta.Status != StatusQueued; moved {
				return
			}
			rt.queue = rt.queue[1:]
			// Running from here, so enqueue refuses it before start runs, and
			// with its cancel already: a stop pressed now stops this run.
			// The thread outlives the tool call that launched it; Close
			// cancels it.
			next.meta.Status = StatusRunning
			runCtx, cancel = context.WithCancel(context.WithoutCancel(next.queuedCtx))
			next.cancel = cancel
			input = next.meta.Pending
			next.queuedCtx = nil
			if fresh {
				header = threadHeader(next.meta, rt.repoOf(next.meta), rt.opts.Now())
			}
		})
		if moved {
			continue
		}
		rt.start(runCtx, cancel, next, header, input)
	}
}

// waitInLine writes why the line is stopped on every thread in it and, when
// memory is the reason, schedules another look.
func (rt *Runtime) waitInLine(reason string, retry bool) {
	rt.locked(func() {
		for _, id := range rt.queue {
			rt.threads[id].meta.Report = reason
		}
		if retry && !rt.retrying && !rt.closed {
			rt.retrying = true
			rt.retry = time.AfterFunc(rt.retryEvery, rt.retryPump)
		}
	})
}

func (rt *Runtime) retryPump() {
	defer safe.Recover("a fila de threads", nil)
	rt.locked(func() { rt.retrying = false })
	rt.pump()
}

// threadNeed estimates the memory one more thread takes: the mean peak of
// the threads that already finished, or a default before the first one.
func (rt *Runtime) threadNeed() uint64 {
	var done []*Agent
	rt.locked(func() {
		for _, id := range rt.order {
			t := rt.threads[id]
			switch t.meta.Status {
			case StatusDone, StatusFailed, StatusInterrupted:
				if t.agent != nil {
					done = append(done, t.agent)
				}
			}
		}
	})
	var sum, n uint64
	for _, a := range done {
		if peak := a.Stats().PeakHistoryBytes; peak > 0 {
			sum += uint64(peak)
			n++
		}
	}
	if n == 0 {
		return threadNeedDefault
	}
	return max(sum/n*threadNeedFactor, threadNeedMin)
}

// roomForThread asks RoomForThread, when set, whether a thread that needs
// about need bytes fits now.
func (rt *Runtime) roomForThread(need uint64) error {
	if rt.opts.RoomForThread == nil {
		return nil
	}
	return safe.Call("a checagem de memória", func() error { return rt.opts.RoomForThread(need) })
}

// threadState returns the status of a thread and, for one in line, why.
func (rt *Runtime) threadState(id string) (status, reason string) {
	rt.locked(func() {
		if t, ok := rt.threads[id]; ok {
			status = t.meta.Status
			if status == StatusQueued {
				reason = t.meta.Report
			}
		}
	})
	return status, reason
}
