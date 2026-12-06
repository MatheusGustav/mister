package agent

import "github.com/MatheusGustav/mister/internal/provider"

// withoutReasoning drops the provider's reasoning from a history: the provider
// refuses to read it back once the system prompt, the tools or the model that
// wrote it changed. A message left with nothing goes too. mark is an index
// into history (-1 for none); at is where that message ends up in kept. With
// nothing dropped, the history comes back as it was.
func withoutReasoning(p provider.Provider, history []provider.Message, mark int) (kept []provider.Message, at int, dropped bool) {
	dropper, ok := p.(provider.ReasoningDropper)
	if !ok {
		return history, mark, false
	}
	kept = make([]provider.Message, 0, len(history))
	at = mark
	for i, m := range history {
		if i == mark {
			at = len(kept)
		}
		clean := dropper.DropReasoning(m)
		if len(clean.Blocks) != len(m.Blocks) {
			dropped = true
		}
		if len(clean.Blocks) > 0 {
			kept = append(kept, clean)
		}
	}
	if !dropped {
		return history, mark, false
	}
	if mark >= len(history) {
		at = len(kept)
	}
	return kept, at, true
}

// dropStaleReasoningLocked takes out of the history the reasoning a model
// other than the agent's wrote, before a request goes to the current one. It
// returns the history to write to disk, or nil when nothing changed. Nobody
// is told: whoever switched the model already was.
func (a *Agent) dropStaleReasoningLocked() []provider.Message {
	stale := a.reasoningModel != "" && a.reasoningModel != a.set.Model
	a.reasoningModel = a.set.Model
	if !stale {
		return nil
	}
	mark := -1
	if a.unsent != nil {
		mark = a.unsent.at
	}
	kept, at, dropped := withoutReasoning(a.provider, a.history, mark)
	if !dropped {
		return nil
	}
	a.history = kept
	if a.unsent != nil {
		a.unsent.at = at
	}
	a.refreshSizeLocked()
	return append([]provider.Message(nil), kept...)
}

// reasoningFrom says which model wrote the reasoning of a restored history.
func (a *Agent) reasoningFrom(model string) {
	a.locked(func() { a.reasoningModel = model })
}
