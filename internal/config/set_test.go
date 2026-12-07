package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestHome_SetWebSearch(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		file  string // "" is no file
		value string
		want  string
	}{
		{
			name:  "sem arquivo cria só com a chave",
			value: "exa",
			want:  "{\n  \"pesquisa_web\": \"exa\"\n}\n",
		},
		{
			name:  "outras chaves ficam na ordem e com os valores",
			file:  "{\n  \"max_threads\": 7,\n  \"modelos\": {\"opus\": \"x\"},\n  \"limite_pesado\": 2\n}\n",
			value: "exa",
			want:  "{\n  \"max_threads\": 7,\n  \"modelos\": {\"opus\": \"x\"},\n  \"limite_pesado\": 2,\n  \"pesquisa_web\": \"exa\"\n}\n",
		},
		{
			name:  "chave presente troca só o valor",
			file:  "{\n    \"pesquisa_web\": \"exa\",\n    \"max_threads\": 7\n}\n",
			value: "auto",
			want:  "{\n    \"pesquisa_web\": \"auto\",\n    \"max_threads\": 7\n}\n",
		},
		{
			name:  "objeto numa linha só",
			file:  `{"max_threads": 7}`,
			value: "exa",
			want:  `{"max_threads": 7, "pesquisa_web": "exa"}`,
		},
		{
			name:  "objeto vazio",
			file:  "{}",
			value: "exa",
			want:  "{\n  \"pesquisa_web\": \"exa\"\n}",
		},
		{
			name:  "chave repetida troca as duas",
			file:  `{"pesquisa_web": "auto", "pesquisa_web": "auto"}`,
			value: "exa",
			want:  `{"pesquisa_web": "exa", "pesquisa_web": "exa"}`,
		},
		{
			name:  "chave dentro de outro objeto não conta",
			file:  `{"x": {"pesquisa_web": "auto"}}`,
			value: "exa",
			want:  `{"x": {"pesquisa_web": "auto"}, "pesquisa_web": "exa"}`,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			home := Home{Dir: t.TempDir()}
			if tc.file != "" {
				if err := os.WriteFile(home.ConfigFile(), []byte(tc.file), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if err := home.SetWebSearch(tc.value); err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(home.ConfigFile())
			if err != nil {
				t.Fatal(err)
			}
			if string(data) != tc.want {
				t.Errorf("arquivo:\n%s\nquero:\n%s", data, tc.want)
			}
			cfg, err := home.Load()
			if err != nil {
				t.Fatalf("o arquivo gravado não carrega: %v", err)
			}
			if cfg.WebSearch != tc.value {
				t.Errorf("Load().WebSearch = %q, quero %q", cfg.WebSearch, tc.value)
			}
			if got, err := home.WebSearch(); err != nil || got != tc.value {
				t.Errorf("WebSearch() = %q, %v", got, err)
			}
			if tc.file != "" {
				info, err := os.Stat(home.ConfigFile())
				if err != nil {
					t.Fatal(err)
				}
				if info.Mode().Perm() != 0o600 {
					t.Errorf("permissão = %v, quero a do arquivo antigo", info.Mode().Perm())
				}
			}
			assertNoLeftovers(t, home)
		})
	}
}

func TestHome_SetWebSearchRefuses(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, file, value, wantErr string
	}{
		{name: "JSON inválido", file: `{"max_threads": 7,`, value: "exa", wantErr: "não é um JSON válido, nada foi gravado"},
		{name: "não é objeto", file: `["pesquisa_web"]`, value: "exa", wantErr: "não é um objeto JSON"},
		{name: "valor inválido", file: `{"max_threads": 7}`, value: "google", wantErr: `pesquisa_web "google" inválido`},
		{name: "valor inválido sem arquivo", value: "nativa", wantErr: `pesquisa_web "nativa" inválido`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			home := Home{Dir: t.TempDir()}
			if tc.file != "" {
				if err := os.WriteFile(home.ConfigFile(), []byte(tc.file), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			err := home.SetWebSearch(tc.value)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("erro = %v, quero %q", err, tc.wantErr)
			}
			data, readErr := os.ReadFile(home.ConfigFile())
			switch {
			case tc.file == "" && readErr == nil:
				t.Errorf("criou o arquivo: %s", data)
			case tc.file != "" && string(data) != tc.file:
				t.Errorf("o arquivo mudou: %s", data)
			}
			assertNoLeftovers(t, home)
		})
	}
}

func TestHome_SetWebSearchThroughALink(t *testing.T) {
	t.Parallel()
	home := Home{Dir: t.TempDir()}
	real := filepath.Join(t.TempDir(), "real.json")
	if err := os.WriteFile(real, []byte(`{"max_threads": 7}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, home.ConfigFile()); err != nil {
		t.Fatal(err)
	}
	if err := home.SetWebSearch("exa"); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Lstat(home.ConfigFile()); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Errorf("o link virou arquivo: %v", err)
	}
	if data, _ := os.ReadFile(real); string(data) != `{"max_threads": 7, "pesquisa_web": "exa"}` {
		t.Errorf("destino = %s", data)
	}
}

func TestHome_WebSearchDefault(t *testing.T) {
	t.Parallel()
	home := Home{Dir: t.TempDir()}
	if got, err := home.WebSearch(); err != nil || got != "auto" {
		t.Errorf("sem arquivo: %q, %v", got, err)
	}
	if err := os.WriteFile(home.ConfigFile(), []byte(`{"max_threads": 7}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, err := home.WebSearch(); err != nil || got != "auto" {
		t.Errorf("sem a chave: %q, %v", got, err)
	}
	if err := os.WriteFile(home.ConfigFile(), []byte(`{`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := home.WebSearch(); err == nil {
		t.Error("JSON inválido sem erro")
	}
}

// assertNoLeftovers checks the temporary file of the swap went away.
func assertNoLeftovers(t *testing.T, home Home) {
	t.Helper()
	entries, err := os.ReadDir(home.Dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.Name() != "config.json" {
			t.Errorf("sobrou %s na pasta", e.Name())
		}
	}
}
