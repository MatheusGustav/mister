// Package safe keeps a panic inside the part of the Mister where it happened.
// Every agent runs in the same process, so a panic that reaches the top of a
// goroutine would take all of them down. The places that run agent work catch
// it here, turn it into an error and go on: only the agent that broke fails.
//
// What recover cannot stop still ends the process: fatal runtime errors
// (memory exhausted, concurrent writes to a map) and panics in goroutines
// that do not defer Recover. Every goroutine that runs agent work must.
package safe

import (
	"fmt"
	"os"
	"runtime/debug"
	"sync"
	"time"
)

// Panic is a panic caught by Recover, as an error.
type Panic struct {
	// Where names what broke, for the message: "o thread x", "a ferramenta y".
	Where string
	Value any
	Stack []byte
}

func (p *Panic) Error() string {
	return fmt.Sprintf("%s quebrou por dentro: %v", p.Where, p.Value)
}

// Recover, deferred directly, stops a panic of the current goroutine and
// stores it in *err as a *Panic. The stack goes to the log set with SetLog.
//
//	func work() (err error) {
//		defer safe.Recover("o trabalho", &err)
//		...
//	}
func Recover(where string, err *error) {
	r := recover()
	if r == nil {
		return
	}
	p := &Panic{Where: where, Value: r, Stack: debug.Stack()}
	record(p)
	if err != nil {
		*err = p
	}
}

// Call runs fn and returns its panic, if any, as a *Panic.
func Call(where string, fn func() error) (err error) {
	defer Recover(where, &err)
	return fn()
}

var (
	logMu   sync.Mutex
	logPath string
)

// SetLog sets the file where the stacks of caught panics are appended. With
// no file they are dropped: the error still says what broke.
func SetLog(path string) {
	logMu.Lock()
	defer logMu.Unlock()
	logPath = path
}

// LogPath returns the file set with SetLog.
func LogPath() string {
	logMu.Lock()
	defer logMu.Unlock()
	return logPath
}

// Report writes to the log a failure that recover could not catch, such as a
// worker process that died: detail is what it left behind (its stderr).
func Report(where string, value any, detail []byte) {
	record(&Panic{Where: where, Value: value, Stack: detail})
}

func record(p *Panic) {
	logMu.Lock()
	defer logMu.Unlock()
	if logPath == "" {
		return
	}
	f, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	fmt.Fprintf(f, "=== %s — %s\n%s\n\n", time.Now().Format(time.RFC3339), p.Error(), p.Stack)
}
