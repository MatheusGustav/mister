package isolate

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"sync"

	"github.com/MatheusGustav/mister/internal/safe"
)

// Handler runs one call inside the worker. ctx ends when the parent cancels
// the call or closes the worker.
type Handler func(ctx context.Context, method string, params json.RawMessage) (any, error)

// Server is the worker side of the protocol.
type Server struct {
	in io.Reader

	sendMu sync.Mutex
	enc    *json.Encoder
}

// NewServer reads calls from in and writes answers and logs to out.
func NewServer(in io.Reader, out io.Writer) *Server {
	return &Server{in: in, enc: json.NewEncoder(out)}
}

// Logf sends a log line to the parent, which shows it to the user.
func (s *Server) Logf(format string, args ...any) {
	_ = s.send(message{Log: fmt.Sprintf(format, args...)})
}

func (s *Server) send(msg message) error {
	s.sendMu.Lock()
	defer s.sendMu.Unlock()
	return s.enc.Encode(msg)
}

// Serve runs each call in a goroutine of its own until the input ends (the
// parent closed the worker or died), then cancels what is still running and
// waits for it. A panic in a handler's own goroutine comes back as the error
// of that call; a panic in any other goroutine ends the worker, which is what
// the worker is for.
func (s *Server) Serve(ctx context.Context, handle Handler) error {
	ctx, cancelAll := context.WithCancel(ctx)
	var (
		running sync.WaitGroup
		mu      sync.Mutex
		cancels = make(map[uint64]context.CancelFunc)
	)
	defer func() {
		cancelAll()
		running.Wait()
	}()

	dec := json.NewDecoder(s.in)
	for {
		var msg message
		if err := dec.Decode(&msg); err != nil {
			if err == io.EOF {
				return nil
			}
			return fmt.Errorf("lendo o pedido: %w", err)
		}
		if msg.ID == 0 {
			continue
		}
		if msg.Cancel {
			mu.Lock()
			if cancel, ok := cancels[msg.ID]; ok {
				cancel()
			}
			mu.Unlock()
			continue
		}

		callCtx, cancel := context.WithCancel(ctx)
		mu.Lock()
		cancels[msg.ID] = cancel
		mu.Unlock()
		running.Add(1)
		go func(msg message) {
			defer running.Done()
			defer func() {
				mu.Lock()
				delete(cancels, msg.ID)
				mu.Unlock()
				cancel()
			}()
			var result any
			err := safe.Call("o pedido "+msg.Method, func() error {
				var err error
				result, err = handle(callCtx, msg.Method, msg.Params)
				return err
			})
			answer := message{ID: msg.ID}
			if err == nil {
				answer.Result, err = json.Marshal(result)
			}
			if err != nil {
				answer.Result = nil
				answer.Error = err.Error()
			}
			_ = s.send(answer)
		}(msg)
	}
}
