// Package isolate runs a fragile part of the Mister in a process of its own.
//
// recover only stops a panic in the goroutine that defers it. A library that
// panics in a goroutine of its own (chromedp does, inside its event loops)
// ends the whole process, and every agent with it. Such a library goes to a
// worker: a child process that runs the same binary, takes requests on stdin
// and answers on stdout, one JSON value per line. When the worker dies, only
// the calls in flight fail; the next call starts another worker.
package isolate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"sync"
	"sync/atomic"
	"time"

	"github.com/MatheusGustav/mister/internal/safe"
)

// stopTimeout is how long a worker has to finish after its stdin closes.
const stopTimeout = 5 * time.Second

// message is one line of the protocol, in both directions.
//
//	parent → worker: {"id":1,"method":"capture","params":{...}}  or  {"id":1,"cancel":true}
//	worker → parent: {"id":1,"result":{...}}  or  {"id":1,"error":"..."}  or  {"log":"..."}
type message struct {
	ID     uint64          `json:"id,omitempty"`
	Method string          `json:"method,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
	Cancel bool            `json:"cancel,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  string          `json:"error,omitempty"`
	Log    string          `json:"log,omitempty"`
}

// ErrClosed is returned for a call made after Close.
var ErrClosed = errors.New("o processo auxiliar já foi encerrado junto com o Mister")

// Died is the error of a call whose worker ended before answering.
type Died struct {
	// Name is the Name of the Worker.
	Name string
	// Cause is how the process ended, as cmd.Wait reported it.
	Cause error
}

func (d *Died) Error() string {
	return fmt.Sprintf("o processo d%s caiu no meio do pedido (%v)", d.Name, d.Cause)
}

// RemoteError is an error the worker returned: the call ran and failed there.
type RemoteError struct{ Message string }

func (e *RemoteError) Error() string { return e.Message }

// Worker starts a child process on the first call and keeps it for the next
// ones. Calls from many goroutines share the same process.
type Worker struct {
	// Name says what runs in the worker, after "o processo d": "o navegador".
	Name string
	// Command builds the command of a new worker. Stdin and stdout are the
	// protocol; the stderr of a worker that dies goes to the panic log.
	Command func() *exec.Cmd
	// Logf receives the log lines of the worker.
	Logf func(format string, args ...any)

	nextID atomic.Uint64

	mu     sync.Mutex
	proc   *child
	closed bool
}

type child struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stderr *tail

	sendMu sync.Mutex
	enc    *json.Encoder

	mu      sync.Mutex
	pending map[uint64]chan message
	// done closes when the process has ended and its output was all read;
	// err says how it ended.
	done chan struct{}
	err  error
}

// Call sends method with params to the worker and stores the answer in result
// (a pointer, or nil to drop it). When ctx ends, the worker is told to cancel
// the call and Call returns ctx.Err() without waiting.
func (w *Worker) Call(ctx context.Context, method string, params, result any) error {
	raw, err := json.Marshal(params)
	if err != nil {
		return fmt.Errorf("preparando o pedido para o processo d%s: %w", w.Name, err)
	}
	c, err := w.get()
	if err != nil {
		return err
	}
	id := w.nextID.Add(1)
	answer, ok := c.register(id)
	if !ok {
		return c.died(w.Name)
	}
	defer c.unregister(id)
	if err := c.send(message{ID: id, Method: method, Params: raw}); err != nil {
		// Writing fails only when the worker is gone.
		return c.died(w.Name)
	}

	select {
	case msg := <-answer:
		if msg.Error != "" {
			return &RemoteError{Message: msg.Error}
		}
		if result == nil || len(msg.Result) == 0 {
			return nil
		}
		if err := json.Unmarshal(msg.Result, result); err != nil {
			return fmt.Errorf("lendo a resposta do processo d%s: %w", w.Name, err)
		}
		return nil
	case <-c.done:
		return c.died(w.Name)
	case <-ctx.Done():
		// The worker stops the call; its late answer finds no one and is dropped.
		_ = c.send(message{ID: id, Cancel: true})
		return ctx.Err()
	}
}

// get returns the running worker, starting one when there is none or the last
// one died.
func (w *Worker) get() (*child, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return nil, ErrClosed
	}
	if w.proc != nil {
		select {
		case <-w.proc.done:
			w.proc = nil
		default:
			return w.proc, nil
		}
	}
	c, err := w.start()
	if err != nil {
		return nil, err
	}
	w.proc = c
	return c, nil
}

func (w *Worker) start() (*child, error) {
	cmd := w.Command()
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("abrindo o processo d%s: %w", w.Name, err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		stdin.Close()
		return nil, fmt.Errorf("abrindo o processo d%s: %w", w.Name, err)
	}
	c := &child{
		cmd:     cmd,
		stdin:   stdin,
		stderr:  &tail{max: 64 << 10},
		enc:     json.NewEncoder(stdin),
		pending: make(map[uint64]chan message),
		done:    make(chan struct{}),
	}
	cmd.Stderr = c.stderr
	dieWithParent(cmd)
	if err := cmd.Start(); err != nil {
		stdin.Close()
		return nil, fmt.Errorf("abrindo o processo d%s: %w", w.Name, err)
	}
	go w.read(c, stdout)
	return c, nil
}

// read routes the answers of the worker until its stdout closes, then waits
// for the process and fails what was still waiting.
func (w *Worker) read(c *child, stdout io.Reader) {
	defer safe.Recover("a leitura do processo d"+w.Name, nil)
	dec := json.NewDecoder(stdout)
	for {
		var msg message
		if err := dec.Decode(&msg); err != nil {
			break
		}
		switch {
		case msg.Log != "":
			if w.Logf != nil {
				w.Logf("%s", msg.Log)
			}
		case msg.ID != 0:
			c.deliver(msg)
		}
	}
	// A worker whose output broke is stopped: nothing it says can be read.
	_ = c.cmd.Process.Kill()
	err := c.cmd.Wait()
	if err == nil {
		err = errors.New("saiu sem erro")
	}
	c.mu.Lock()
	c.err = err
	c.pending = nil
	c.mu.Unlock()
	if !w.isClosed() {
		safe.Report("o processo d"+w.Name, err, c.stderr.Bytes())
	}
	close(c.done)
}

func (w *Worker) isClosed() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.closed
}

// Close stops the worker: it gets stopTimeout to finish after its stdin
// closes, and is killed after that. No call runs after Close.
func (w *Worker) Close() {
	w.mu.Lock()
	w.closed = true
	c := w.proc
	w.proc = nil
	w.mu.Unlock()
	if c == nil {
		return
	}
	c.sendMu.Lock()
	_ = c.stdin.Close()
	c.sendMu.Unlock()
	select {
	case <-c.done:
	case <-time.After(stopTimeout):
		_ = c.cmd.Process.Kill()
		<-c.done
	}
}

func (c *child) register(id uint64) (chan message, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.pending == nil {
		return nil, false
	}
	ch := make(chan message, 1)
	c.pending[id] = ch
	return ch, true
}

func (c *child) unregister(id uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.pending, id)
}

func (c *child) deliver(msg message) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if ch, ok := c.pending[msg.ID]; ok {
		ch <- msg
		delete(c.pending, msg.ID)
	}
}

func (c *child) send(msg message) error {
	c.sendMu.Lock()
	defer c.sendMu.Unlock()
	return c.enc.Encode(msg)
}

func (c *child) died(name string) error {
	<-c.done
	c.mu.Lock()
	defer c.mu.Unlock()
	return &Died{Name: name, Cause: c.err}
}

// tail keeps the last max bytes written to it.
type tail struct {
	mu  sync.Mutex
	max int
	buf []byte
}

func (t *tail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf = append(t.buf, p...)
	if over := len(t.buf) - t.max; over > 0 {
		t.buf = append(t.buf[:0], t.buf[over:]...)
	}
	return len(p), nil
}

func (t *tail) Bytes() []byte {
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]byte(nil), t.buf...)
}
