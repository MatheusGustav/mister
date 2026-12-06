package tui

import (
	"context"
	"errors"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/MatheusGustav/mister/internal/provider"
)

// listingProvider is a provider that lists models, or fails to.
type listingProvider struct {
	fakeProvider
	models []provider.ModelInfo
	err    error
}

func (p listingProvider) ListModels(context.Context) ([]provider.ModelInfo, error) {
	return p.models, p.err
}

var allEfforts = []string{"low", "medium", "high", "xhigh", "max"}

func testModels() []provider.ModelInfo {
	return []provider.ModelInfo{
		{ID: "claude-opus-5-5", Name: "Claude Opus 5.5", Effort: true, Efforts: allEfforts},
		{ID: "claude-sonnet-5-5", Name: "Claude Sonnet 5.5", Effort: true, Efforts: []string{"low", "medium"}},
		{ID: "claude-haiku-4-5", Name: "Claude Haiku 4.5", Deprecated: true},
	}
}

// runCommand types a command and runs it as the program would, checking the
// query flash shows before the answer comes.
func runCommand(t *testing.T, m *Model, text string) {
	t.Helper()
	typeText(m, text)
	cmd := press(m, "enter")
	if m.flash != consultingModels {
		t.Errorf("%s: flash enquanto consulta = %q", text, m.flash)
	}
	settle(m, cmd)
}

func TestModelo_ListsAndSwitches(t *testing.T) {
	m := testModelWith(t, listingProvider{models: testModels()})
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	rt := m.opts.Runtime

	runCommand(t, m, "/modelo")
	if !m.drawer.open || m.drawer.kind != drawerModels {
		t.Fatalf("a gaveta dos modelos não abriu: %+v", m.drawer)
	}
	if m.flash == consultingModels {
		t.Error("o flash de consulta ficou depois da resposta")
	}
	items := m.drawer.items
	if len(items) != 3 || items[0].name != "claude-opus-5-5" || items[0].desc != "Claude Opus 5.5" {
		t.Fatalf("itens = %+v", items)
	}
	if items[0].shortcut != "em uso" || m.drawer.sel != 0 || items[1].shortcut != "" {
		t.Errorf("o atual não está marcado e escolhido: sel %d, %+v", m.drawer.sel, items)
	}
	if items[2].desc != "Claude Haiku 4.5 (descontinuado)" {
		t.Errorf("descontinuado: %q", items[2].desc)
	}
	got := checkScreen(t, m, "gaveta dos modelos")
	for _, want := range []string{"Modelo do host", "claude-sonnet-5-5", "em uso", "(descontinuado)", "enter troca"} {
		if !strings.Contains(got, want) {
			t.Errorf("falta %q na tela:\n%s", want, got)
		}
	}

	// Typing does not close the list.
	press(m, "x")
	if !m.drawer.open || m.drawer.kind != drawerModels {
		t.Fatal("digitar fechou a gaveta dos modelos")
	}
	m.ed.Set("")

	press(m, "down")
	press(m, "enter")
	if m.drawer.open {
		t.Error("enter não fechou a gaveta")
	}
	if model, effort := rt.HostModel(); model != "claude-sonnet-5-5" || effort != "" {
		t.Errorf("host com %s/%s, quero claude-sonnet-5-5 sem esforço", model, effort)
	}
	if !strings.Contains(m.flash, "host agora com claude-sonnet-5-5") || !strings.Contains(m.flash, "não aceita o esforço high: ficou no padrão do modelo") {
		t.Errorf("flash = %q", m.flash)
	}
	m.flash = ""
	m.started = true
	got = checkScreen(t, m, "depois da troca")
	if !strings.Contains(got, "claude-sonnet-5-5") {
		t.Errorf("a barra não mostra o modelo novo:\n%s", got)
	}
	if meta, _ := rt.HostInfo(); meta.Model != "claude-sonnet-5-5" {
		t.Errorf("HostInfo().Model = %q", meta.Model)
	}
	if report := m.costReport(); !strings.HasPrefix(report, "Sessão:") {
		t.Errorf("custo = %q", report)
	}

	// The same model again changes nothing.
	runCommand(t, m, "/modelo")
	if m.drawer.sel != 1 || m.drawer.items[1].shortcut != "em uso" {
		t.Errorf("o atual não está marcado depois da troca: sel %d", m.drawer.sel)
	}
	press(m, "enter")
	if !strings.Contains(m.flash, "já usa claude-sonnet-5-5") {
		t.Errorf("flash = %q", m.flash)
	}
}

func TestModelo_EffortBackToTheRole(t *testing.T) {
	models := testModels()
	models[1].Efforts = []string{"low", "medium", "high"}
	m := testModelWith(t, listingProvider{models: models})
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	rt := m.opts.Runtime
	if err := rt.SetHostEffort("max"); err != nil {
		t.Fatal(err)
	}

	runCommand(t, m, "/modelo")
	press(m, "down", "enter")
	if model, effort := rt.HostModel(); model != "claude-sonnet-5-5" || effort != "high" {
		t.Errorf("host com %s/%s, quero claude-sonnet-5-5/high", model, effort)
	}
	if !strings.Contains(m.flash, "não aceita o esforço max: voltou para high, o do papel") {
		t.Errorf("flash = %q", m.flash)
	}
}

func TestModelo_QueryFails(t *testing.T) {
	m := testModelWith(t, listingProvider{err: errors.New("chave inválida")})
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})

	runCommand(t, m, "/modelo")
	if m.drawer.open {
		t.Error("a gaveta abriu sem a lista")
	}
	if !strings.Contains(m.flash, "continua com claude-opus-5-5") || !strings.Contains(m.flash, "chave inválida") {
		t.Errorf("flash = %q", m.flash)
	}
	if model, _ := m.opts.Runtime.HostModel(); model != "claude-opus-5-5" {
		t.Errorf("o modelo mudou: %s", model)
	}
	got := checkScreen(t, m, "falha da consulta")
	if !strings.Contains(got, "continua com claude-opus-5-5") {
		t.Errorf("a tela não mostra a falha:\n%s", got)
	}
}

func TestModelo_ProviderWithoutAList(t *testing.T) {
	m := testModel(t)
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})

	runCommand(t, m, "/modelo")
	if m.drawer.open {
		t.Error("a gaveta abriu sem a lista")
	}
	got := checkScreen(t, m, "provedor sem lista")
	for _, want := range []string{"host: claude-opus-5-5", "não lista os modelos", "--modelo"} {
		if !strings.Contains(got, want) {
			t.Errorf("falta %q na tela:\n%s", want, got)
		}
	}
}

func TestEsforco_ListsTheLevelsOfTheModel(t *testing.T) {
	m := testModelWith(t, listingProvider{models: testModels()})
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	rt := m.opts.Runtime

	// The first /esforco asks for the list; it is kept for the next ones.
	runCommand(t, m, "/esforco")
	if !m.drawer.open || m.drawer.kind != drawerEfforts {
		t.Fatalf("a gaveta dos esforços não abriu: %+v", m.drawer)
	}
	var names []string
	for _, it := range m.drawer.items {
		names = append(names, it.name)
	}
	if strings.Join(names, " ") != strings.Join(allEfforts, " ") {
		t.Errorf("níveis = %v", names)
	}
	if m.drawer.sel != 2 || m.drawer.items[2].shortcut != "em uso" {
		t.Errorf("high não está marcado: sel %d, %+v", m.drawer.sel, m.drawer.items)
	}
	got := checkScreen(t, m, "gaveta dos esforços")
	for _, want := range []string{"Esforço do host", "claude-opus-5-5 · enter troca", "xhigh", "em uso"} {
		if !strings.Contains(got, want) {
			t.Errorf("falta %q na tela:\n%s", want, got)
		}
	}
	press(m, "up", "enter")
	if _, effort := rt.HostModel(); effort != "medium" {
		t.Errorf("esforço = %q, quero medium", effort)
	}
	if !strings.Contains(m.flash, "esforço do host agora: medium") {
		t.Errorf("flash = %q", m.flash)
	}

	// The kept list answers at once, with the level in use marked.
	typeText(m, "/esforço")
	press(m, "enter")
	if !m.drawer.open || m.drawer.kind != drawerEfforts || m.drawer.sel != 1 {
		t.Fatalf("o /esforço com a lista guardada não abriu no medium: %+v", m.drawer)
	}
	press(m, "esc")

	// A model with no effort levels says so.
	if _, err := rt.SwitchHostModel(testModels()[2]); err != nil {
		t.Fatal(err)
	}
	typeText(m, "/esforco")
	press(m, "enter")
	if m.drawer.open {
		t.Error("abriu níveis para um modelo sem esforço")
	}
	if !strings.Contains(m.flash, "claude-haiku-4-5 não aceita nível de esforço") {
		t.Errorf("flash = %q", m.flash)
	}
}

func TestHelpShowsTheModelCommands(t *testing.T) {
	m := testModel(t)
	m.screen = scrAjuda
	// At 80×24 the help is cut at the bottom, as it already was: only the
	// fit is checked.
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	checkScreen(t, m, "ajuda")
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	got := checkScreen(t, m, "ajuda")
	for _, want := range []string{"Modelo", "/modelo", "troca o modelo do host", "/esforco", "troca o esforço do host"} {
		if !strings.Contains(got, want) {
			t.Errorf("falta %q na ajuda em 120×40:\n%s", want, got)
		}
	}
}
