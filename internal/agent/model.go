package agent

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/MatheusGustav/mister/internal/provider"
)

// ErrNoModelList is returned by Models when the provider cannot list its models.
var ErrNoModelList = errors.New("este provedor não lista os modelos")

// hostModelNote opens the notice that tells the host the user switched its
// model; the newest one replaces an older one the host has not read yet.
const hostModelNote = "o usuário trocou o seu modelo para "

// Models lists the models the host may switch to, as the provider has them
// for the connected key.
func (rt *Runtime) Models(ctx context.Context) ([]provider.ModelInfo, error) {
	lister, ok := rt.opts.Provider.(provider.ModelLister)
	if !ok {
		return nil, ErrNoModelList
	}
	return lister.ListModels(ctx)
}

// HostModel returns the model and the effort level of the host's next request.
func (rt *Runtime) HostModel() (model, effort string) {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	return rt.hostMeta.Model, rt.hostMeta.Effort
}

// SwitchHostModel puts the host on another model from its next request on,
// even in the middle of a turn. The effort level stays when the new model
// accepts it; if not, it goes back to the level of the host's role, or to
// none when the model does not accept that one either. It returns the level
// the host ends with. The threads keep their own models.
func (rt *Runtime) SwitchHostModel(m provider.ModelInfo) (string, error) {
	var effort string
	rt.locked(func() {
		effort = rt.hostMeta.Effort
		if !m.AcceptsEffort(effort) {
			effort = ""
			if def := rt.opts.Roles[rt.hostMeta.Role].Effort; m.AcceptsEffort(def) {
				effort = def
			}
		}
		rt.setHostModelLocked(m.ID, effort, true)
	})
	return effort, rt.saveMeta()
}

// SetHostEffort changes the host's effort level from its next request on.
// The caller checks that the model accepts it.
func (rt *Runtime) SetHostEffort(effort string) error {
	rt.locked(func() { rt.setHostModelLocked(rt.hostMeta.Model, effort, true) })
	return rt.saveMeta()
}

func (rt *Runtime) setHostModel(model, effort string, tell bool) {
	rt.locked(func() { rt.setHostModelLocked(model, effort, tell) })
}

// setHostModelLocked changes the host's model and effort level, and with
// tell leaves the host a notice for its next message. The agent's lock is
// taken inside rt.mu; the agent never takes rt.mu while holding its own.
func (rt *Runtime) setHostModelLocked(model, effort string, tell bool) {
	if rt.hostMeta.Model == model && rt.hostMeta.Effort == effort {
		return
	}
	rt.hostMeta.Model, rt.hostMeta.Effort = model, effort
	rt.host.SetModel(model, effort, hostPreamble(rt.hostMeta, rt.hostInRepo, rt.hostDay))
	if tell {
		rt.tellHostModelLocked()
	}
}

// tellHostModelLocked leaves the host a notice of its current model and
// effort level for its next message, in place of one it has not read yet.
func (rt *Runtime) tellHostModelLocked() {
	rt.userNotes = slices.DeleteFunc(rt.userNotes, func(n string) bool { return strings.HasPrefix(n, hostModelNote) })
	level := rt.hostMeta.Effort
	if level == "" {
		level = "padrão do modelo"
	}
	rt.userNotes = append(rt.userNotes, fmt.Sprintf("%s%s (esforço %s).", hostModelNote, rt.hostMeta.Model, level))
}
