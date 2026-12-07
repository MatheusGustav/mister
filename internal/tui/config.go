package tui

import (
	"time"
)

// webSearchNames names the choices of pesquisa_web on the screen.
var webSearchNames = map[string]string{"auto": "nativa da API", "exa": "Exa"}

// openConfig shows the settings /config changes: the web search, the one in
// config.json marked and chosen.
func (m *Model) openConfig() {
	current, err := m.opts.Home.WebSearch()
	if err != nil {
		m.setFlash("não consegui ler os ajustes · "+err.Error(), 6*time.Second)
		return
	}
	native := "pesquisa do provedor da API"
	if !m.opts.Runtime.NativeWebSearch() {
		native = "indisponível: usa o Exa"
	}
	items := []item{
		{name: webSearchNames["auto"], desc: native, value: "auto"},
		{name: webSearchNames["exa"], desc: "pesquisa pelo Exa", value: "exa"},
	}
	sel := 0
	for i := range items {
		if items[i].value == current {
			items[i].shortcut, sel = "atual", i
		}
	}
	m.openPicker(drawerConfig, items, sel)
}

// configRows draws the drawer of /config: the web search and where the other
// settings are.
func (m *Model) configRows(w int) []row {
	inner := w - 8
	rows := []row{{
		left:  []seg{sg("Pesquisa web", bold(palette.ouro))},
		right: []seg{sg("vale na próxima abertura", fg(palette.apagadoS3))},
	}}
	rows = append(rows, m.drawerItems(w)...)
	if !m.opts.Runtime.NativeWebSearch() {
		rows = append(rows, row{left: []seg{sg(clip("o provedor conectado não tem pesquisa nativa: as duas usam o Exa", inner), fg(palette.apagadoS3))}})
	}
	rows = append(rows, row{left: []seg{sg(clip("outros ajustes: "+m.opts.Home.ConfigFile(), inner), fg(palette.apagadoS3))}})
	return rows
}

// pickWebSearch writes the chosen web search in config.json. The open session
// keeps the one it started with.
func (m *Model) pickWebSearch(value string) {
	name := webSearchNames[value]
	current, err := m.opts.Home.WebSearch()
	if err == nil && current == value {
		m.setFlash("a pesquisa web já está em "+name, twice)
		return
	}
	if err := m.opts.Home.SetWebSearch(value); err != nil {
		m.setFlash("não gravei a pesquisa web · "+err.Error(), 6*time.Second)
		return
	}
	m.setFlash("pesquisa web: "+name+" gravada · vale na próxima vez que o Mister abrir", 5*time.Second)
}
