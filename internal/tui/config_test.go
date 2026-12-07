package tui

import (
	"os"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/MatheusGustav/mister/internal/provider"
)

// nativeProvider is a provider with a web search of its own.
type nativeProvider struct{ fakeProvider }

func (nativeProvider) Capabilities() provider.Capabilities {
	return provider.Capabilities{NativeWebSearch: true}
}

func TestConfig_ChoosesTheWebSearch(t *testing.T) {
	m := testModelWith(t, nativeProvider{})
	home := m.opts.Home
	before := "{\n  \"max_threads\": 7,\n  \"pesquisa_web\": \"auto\",\n  \"limite_pesado\": 2\n}\n"
	if err := os.WriteFile(home.ConfigFile(), []byte(before), 0o644); err != nil {
		t.Fatal(err)
	}

	for _, size := range [][2]int{{80, 24}, {120, 40}} {
		m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		typeText(m, "/config")
		press(m, "enter")
		if !m.drawer.open || m.drawer.kind != drawerConfig {
			t.Fatalf("o /config não abriu a gaveta: %+v", m.drawer)
		}
		items := m.drawer.items
		if len(items) != 2 || items[0].value != "auto" || items[1].value != "exa" {
			t.Fatalf("itens = %+v", items)
		}
		if m.drawer.sel != 0 || items[0].shortcut != "atual" || items[1].shortcut != "" {
			t.Errorf("a atual não está marcada e escolhida: sel %d, %+v", m.drawer.sel, items)
		}
		got := checkScreen(t, m, "/config")
		for _, want := range []string{"Pesquisa web", "vale na próxima abertura", "nativa da API", "Exa", "atual", "outros ajustes: ", "enter grava"} {
			if !strings.Contains(got, want) {
				t.Errorf("falta %q na tela em %d×%d:\n%s", want, m.w, m.h, got)
			}
		}
		if strings.Contains(got, "não tem pesquisa nativa") {
			t.Errorf("diz que falta a pesquisa nativa num provedor que tem:\n%s", got)
		}
		// Typing does not close the list.
		press(m, "x")
		if !m.drawer.open {
			t.Fatal("digitar fechou a gaveta do /config")
		}
		m.ed.Set("")
		press(m, "esc")
	}

	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	typeText(m, "/config")
	press(m, "enter", "down", "enter")
	if m.drawer.open {
		t.Error("enter não fechou a gaveta")
	}
	want := strings.Replace(before, `"auto"`, `"exa"`, 1)
	if data, _ := os.ReadFile(home.ConfigFile()); string(data) != want {
		t.Errorf("config.json:\n%s\nquero:\n%s", data, want)
	}
	if !strings.Contains(m.flash, "pesquisa web: Exa gravada") || !strings.Contains(m.flash, "próxima vez que o Mister abrir") {
		t.Errorf("flash = %q", m.flash)
	}
	got := checkScreen(t, m, "depois de gravar")
	if !strings.Contains(got, "pesquisa web: Exa gravada") {
		t.Errorf("a tela não mostra o aviso:\n%s", got)
	}

	// Reopened, the written one is marked; choosing it again writes nothing.
	m.flash = ""
	typeText(m, "/config")
	press(m, "enter")
	if m.drawer.sel != 1 || m.drawer.items[1].shortcut != "atual" {
		t.Errorf("a Exa gravada não está marcada: sel %d, %+v", m.drawer.sel, m.drawer.items)
	}
	press(m, "enter")
	if !strings.Contains(m.flash, "já está em Exa") {
		t.Errorf("flash = %q", m.flash)
	}
}

func TestConfig_ProviderWithoutNativeSearch(t *testing.T) {
	m := testModel(t)
	for _, size := range [][2]int{{80, 24}, {120, 40}} {
		m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		typeText(m, "/config")
		press(m, "enter")
		if !m.drawer.open || m.drawer.kind != drawerConfig {
			t.Fatalf("o /config não abriu a gaveta: %+v", m.drawer)
		}
		got := checkScreen(t, m, "/config sem pesquisa nativa")
		if !strings.Contains(got, "não tem pesquisa nativa") {
			t.Errorf("não diz que falta a pesquisa nativa em %d×%d:\n%s", m.w, m.h, got)
		}
		press(m, "esc")
	}
	// No file: the default is marked, and the choice is still written.
	typeText(m, "/config")
	press(m, "enter")
	if m.drawer.sel != 0 || m.drawer.items[0].shortcut != "atual" {
		t.Errorf("o padrão não está marcado: %+v", m.drawer.items)
	}
	press(m, "down", "enter")
	if data, _ := os.ReadFile(m.opts.Home.ConfigFile()); string(data) != "{\n  \"pesquisa_web\": \"exa\"\n}\n" {
		t.Errorf("config.json = %q", data)
	}
}

func TestConfig_InvalidFileIsNotWritten(t *testing.T) {
	m := testModel(t)
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	file := m.opts.Home.ConfigFile()
	broken := `{"max_threads": 7,`
	if err := os.WriteFile(file, []byte(broken), 0o644); err != nil {
		t.Fatal(err)
	}
	typeText(m, "/config")
	press(m, "enter")
	if m.drawer.open {
		t.Error("abriu a gaveta com o arquivo quebrado")
	}
	if !strings.Contains(m.flash, "não consegui ler os ajustes") || !strings.Contains(m.flash, "não é um JSON válido") {
		t.Errorf("flash = %q", m.flash)
	}
	checkScreen(t, m, "arquivo quebrado")

	// Broken after the list opened: the choice is refused, the file stays.
	if err := os.WriteFile(file, []byte(`{}`), 0o644); err != nil {
		t.Fatal(err)
	}
	typeText(m, "/config")
	press(m, "enter")
	if err := os.WriteFile(file, []byte(broken), 0o644); err != nil {
		t.Fatal(err)
	}
	press(m, "down", "enter")
	if !strings.Contains(m.flash, "não gravei a pesquisa web") {
		t.Errorf("flash = %q", m.flash)
	}
	if data, _ := os.ReadFile(file); string(data) != broken {
		t.Errorf("o arquivo mudou: %s", data)
	}
}
