package agent

import (
	"bytes"
	"encoding/json"
	"fmt"

	"github.com/MatheusGustav/mister/internal/provider"
)

// waitThreadsTool is the host's tool that waits for threads. The host calls it
// again and again on purpose when the time runs out, so it is not a loop.
const waitThreadsTool = "aguardar_threads"

// loopWarnAt is how many equal calls in a row make the agent get a warning.
const loopWarnAt = 3

// loopWatch counts equal tool calls in a row (same tool, same arguments)
// within one run. Any different call starts the count again.
type loopWatch struct {
	last  string
	count int
}

// observe counts the calls of one round, in the order they came, and returns
// the warnings for the agent: one per run of equal calls that reached
// loopWarnAt in this round, with the count it reached.
func (w *loopWatch) observe(uses []provider.Block) []provider.Block {
	var (
		warnings []provider.Block
		pending  string
		times    int
	)
	flush := func() {
		if pending != "" {
			warnings = append(warnings, provider.Block{Type: provider.BlockText, Text: loopWarning(pending, times)})
			pending = ""
		}
	}
	for _, use := range uses {
		if use.ToolName == waitThreadsTool {
			continue
		}
		sig := callSignature(use)
		if sig == w.last {
			w.count++
		} else {
			flush()
			w.last, w.count = sig, 1
		}
		if w.count >= loopWarnAt {
			pending, times = use.ToolName, w.count
		}
	}
	flush()
	return warnings
}

func loopWarning(name string, times int) string {
	return fmt.Sprintf("[sistema] Você chamou %s com os mesmos argumentos %d vezes seguidas e deve estar num laço. "+
		"Mude de abordagem ou, se travou, pare e diga o que está impedindo.", name, times)
}

// callSignature identifies a call by its tool and its arguments. The arguments
// are decoded and encoded again, so spaces and the order of the keys do not
// count. Arguments that are not valid JSON are taken as they came.
func callSignature(use provider.Block) string {
	args := []byte(use.Input)
	dec := json.NewDecoder(bytes.NewReader(args))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err == nil && !dec.More() {
		if norm, err := json.Marshal(v); err == nil {
			args = norm
		}
	}
	return use.ToolName + "\x00" + string(args)
}
