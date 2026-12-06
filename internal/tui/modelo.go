package tui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/MatheusGustav/mister/internal/agent"
	"github.com/MatheusGustav/mister/internal/provider"
)

// modelsTimeout bounds the query of the models: the screen waits for it.
const modelsTimeout = 20 * time.Second

// consultingModels is the flash shown while the models are asked for.
const consultingModels = "consultando os modelos…"

// modelsMsg brings the models the key reaches, read away from the
// interface's loop. then is the command that asked: /modelo or /esforco.
type modelsMsg struct {
	list []provider.ModelInfo
	err  error
	then string
}

// listModels asks the provider for its models; the answer comes back as a
// modelsMsg.
func (m *Model) listModels(then string) tea.Cmd {
	m.setFlash(consultingModels, modelsTimeout)
	rt, ctx := m.opts.Runtime, m.ctx
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(ctx, modelsTimeout)
		defer cancel()
		list, err := rt.Models(ctx)
		return modelsMsg{list: list, err: err, then: then}
	}
}

// modelsListed opens the list the command asked for, or says why not. On a
// failure the host goes on with the model it has.
func (m *Model) modelsListed(msg modelsMsg) {
	if m.flash == consultingModels {
		m.flash = ""
	}
	model, _ := m.opts.Runtime.HostModel()
	switch {
	case errors.Is(msg.err, agent.ErrNoModelList):
		meta, _ := m.opts.Runtime.HostInfo()
		m.info(fmt.Sprintf("host: %s (papel %s, esforço %s)\nEste provedor não lista os modelos. Para trocar o modelo do host, abra o Mister com --modelo <nome>.",
			meta.Model, meta.Role, effortName(meta.Effort)))
		return
	case msg.err != nil:
		m.setFlash(fmt.Sprintf("não consegui consultar os modelos; continua com %s · %v", model, msg.err), 6*time.Second)
		return
	}
	m.models = msg.list
	if msg.then == "/esforco" {
		m.openEfforts()
		return
	}
	m.openModels()
}

// openModels shows the models in the drawer, the one in use marked and
// chosen.
func (m *Model) openModels() {
	current, _ := m.opts.Runtime.HostModel()
	if len(m.models) == 0 {
		m.setFlash("a chave não tem nenhum modelo disponível; continua com "+current, 4*time.Second)
		return
	}
	items := make([]item, len(m.models))
	sel := 0
	for i, mi := range m.models {
		desc := mi.Name
		if mi.Deprecated {
			desc += " (descontinuado)"
		}
		items[i] = item{name: mi.ID, desc: desc, value: mi.ID}
		if mi.ID == current {
			items[i].shortcut, sel = "em uso", i
		}
	}
	m.openPicker(drawerModels, items, sel)
}

// openEfforts shows the effort levels the host's model accepts, the one in
// use marked and chosen.
func (m *Model) openEfforts() {
	model, effort := m.opts.Runtime.HostModel()
	mi, ok := m.modelInfo(model)
	switch {
	case !ok:
		m.setFlash(fmt.Sprintf("%s não está na lista da chave: não sei os níveis de esforço dele", model), 4*time.Second)
		return
	case !mi.Effort || len(mi.Efforts) == 0:
		m.setFlash(fmt.Sprintf("o modelo %s não aceita nível de esforço", model), 4*time.Second)
		return
	}
	items := make([]item, len(mi.Efforts))
	sel := 0
	for i, level := range mi.Efforts {
		items[i] = item{name: level, value: level}
		if level == effort {
			items[i].shortcut, sel = "em uso", i
		}
	}
	m.openPicker(drawerEfforts, items, sel)
}

func (m *Model) openPicker(kind drawerKind, items []item, sel int) {
	m.drawer = drawer{open: true, kind: kind, items: items, sel: sel, total: len(items), recent: m.drawer.recent, files: m.drawer.files, filesAt: m.drawer.filesAt}
}

func (m *Model) modelInfo(id string) (provider.ModelInfo, bool) {
	for _, mi := range m.models {
		if mi.ID == id {
			return mi, true
		}
	}
	return provider.ModelInfo{}, false
}

// pickModel puts the host on the chosen model from its next request on. An
// effort level the new model does not accept goes back to the default, with
// a notice.
func (m *Model) pickModel(id string) {
	rt := m.opts.Runtime
	mi, ok := m.modelInfo(id)
	if !ok {
		return
	}
	model, before := rt.HostModel()
	if model == id {
		m.setFlash("o host já usa "+id, twice)
		return
	}
	effort, err := rt.SwitchHostModel(mi)
	text := fmt.Sprintf("host agora com %s · esforço %s", id, effortName(effort))
	switch {
	case effort == before:
	case effort == "":
		text = fmt.Sprintf("host agora com %s · ele não aceita o esforço %s: ficou no padrão do modelo", id, before)
	default:
		text = fmt.Sprintf("host agora com %s · ele não aceita o esforço %s: voltou para %s, o do papel", id, before, effort)
	}
	if err != nil {
		text += " · não consegui gravar na sessão: " + err.Error()
	}
	m.setFlash(text, 5*time.Second)
}

// pickEffort changes the host's effort level from its next request on.
func (m *Model) pickEffort(level string) {
	_, before := m.opts.Runtime.HostModel()
	if level == before {
		m.setFlash("o host já usa o esforço "+level, twice)
		return
	}
	text := "esforço do host agora: " + level
	if err := m.opts.Runtime.SetHostEffort(level); err != nil {
		text += " · não consegui gravar na sessão: " + err.Error()
	}
	m.setFlash(text, 3*time.Second)
}

// effortName names an effort level; none is the model's default.
func effortName(effort string) string {
	if strings.TrimSpace(effort) == "" {
		return "padrão do modelo"
	}
	return effort
}
