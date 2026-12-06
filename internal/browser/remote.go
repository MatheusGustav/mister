package browser

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"time"

	"github.com/MatheusGustav/mister/internal/isolate"
	"github.com/MatheusGustav/mister/internal/safe"
)

// The browser runs in a worker process of its own. chromedp reads the events
// of the browser in goroutines it starts itself, where no recover of the
// Mister reaches: a panic there used to end the Mister and every agent in it.
// Now it ends only the worker; the screenshot is tried once more in a new one.

const captureMethod = "capture"

// WorkerConfig is what the worker needs to build its Manager.
type WorkerConfig struct {
	Dir    string        `json:"dir"`
	Source Source        `json:"source"`
	Exec   string        `json:"exec,omitempty"`
	Tabs   int           `json:"tabs"`
	Idle   time.Duration `json:"idle"`
	Load   time.Duration `json:"load"`
	// PanicLog is where the worker writes the panics it catches.
	PanicLog string `json:"panic_log,omitempty"`
}

type captureReply struct {
	Shots  []Shot        `json:"shots"`
	Waited time.Duration `json:"waited"`
}

// Serve is the worker: a Manager that takes the screenshots asked on in and
// answers on out, until in closes. The browser closes with it.
func Serve(ctx context.Context, cfg WorkerConfig, in io.Reader, out io.Writer) error {
	safe.SetLog(cfg.PanicLog)
	srv := isolate.NewServer(in, out)
	m := New(cfg.Dir, cfg.Tabs, cfg.Idle, cfg.Load)
	m.Source = cfg.Source
	m.Exec = cfg.Exec
	m.Logf = srv.Logf
	defer m.Close()
	return serveCapturer(ctx, srv, m)
}

func serveCapturer(ctx context.Context, srv *isolate.Server, c Capturer) error {
	return srv.Serve(ctx, func(ctx context.Context, method string, params json.RawMessage) (any, error) {
		if method != captureMethod {
			return nil, fmt.Errorf("o processo do navegador não conhece o pedido %q", method)
		}
		var req Request
		if err := json.Unmarshal(params, &req); err != nil {
			return nil, fmt.Errorf("lendo o pedido de print: %w", err)
		}
		shots, waited, err := c.Capture(ctx, req)
		if err != nil {
			return nil, err
		}
		return captureReply{Shots: shots, Waited: waited}, nil
	})
}

// Remote takes the screenshots in a worker process. It starts the worker on
// the first screenshot and starts another when one dies.
type Remote struct {
	worker *isolate.Worker
}

// NewRemote builds a Remote whose worker runs command: a process that calls
// Serve. logf receives what the user should know while waiting (the download).
func NewRemote(command func() *exec.Cmd, logf func(format string, args ...any)) *Remote {
	return &Remote{worker: &isolate.Worker{Name: "o navegador", Command: command, Logf: logf}}
}

// Capture sends the request to the worker. When the worker dies in the middle,
// the request is tried once more, in a new worker.
func (r *Remote) Capture(ctx context.Context, req Request) ([]Shot, time.Duration, error) {
	var reply captureReply
	err := r.worker.Call(ctx, captureMethod, req, &reply)
	var died *isolate.Died
	if errors.As(err, &died) && ctx.Err() == nil {
		reply = captureReply{}
		err = r.worker.Call(ctx, captureMethod, req, &reply)
	}
	switch {
	case err == nil:
		return reply.Shots, reply.Waited, nil
	case ctx.Err() != nil:
		return nil, 0, fmt.Errorf("o print de %s foi cancelado", req.URL)
	case errors.As(err, &died):
		return nil, 0, fmt.Errorf("o navegador quebrou por dentro duas vezes seguidas no print de %s (%v). Os outros agentes não foram afetados, e o erro ficou registrado em panicos.log. Tente outra página, ou avise o usuário se precisar desta", req.URL, died.Cause)
	}
	// An error of the worker's Manager already says what happened.
	return nil, 0, err
}

// Close stops the worker and its browser. No screenshot is taken after it.
func (r *Remote) Close() { r.worker.Close() }
