package memory

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func fixedClock(s *Store, start time.Time) *time.Time {
	now := start
	s.now = func() time.Time { return now }
	return &now
}

func TestStore_HeaderRecordsWhenWhereWho(t *testing.T) {
	t.Parallel()
	s := newStore(t, nil)
	s.SetProject("/home/m/dev/painel")
	clock := fixedClock(s, time.Date(2026, 12, 6, 0, 11, 0, 0, time.UTC))

	// General, so it can get additions from another project.
	if _, err := s.WriteScoped("Celular Redmi", "tem 6 GB", AuthorMister, true); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(s.dir, "celular-redmi.md"))
	if err != nil {
		t.Fatal(err)
	}
	want := "---\ncriada: 2026-12-06T00:11:00Z\natualizada: 2026-12-06T00:11:00Z\n" +
		"projetos: [\"/home/m/dev/painel\"]\nautores: [\"mister\"]\nescopo: geral\n---\n# Celular Redmi\n\ntem 6 GB\n"
	if string(data) != want {
		t.Errorf("arquivo:\n%s\nesperado:\n%s", data, want)
	}

	*clock = clock.Add(time.Hour)
	s.SetProject("/home/m/dev/outro")
	if _, err := s.WriteAs("Celular Redmi", "bateria de 5000 mAh", AuthorUser); err != nil {
		t.Fatal(err)
	}
	meta, err := s.Meta("Celular Redmi")
	if err != nil {
		t.Fatal(err)
	}
	if !meta.Created.Equal(time.Date(2026, 12, 6, 0, 11, 0, 0, time.UTC)) || !meta.Updated.Equal(*clock) {
		t.Errorf("datas: criada %v, atualizada %v", meta.Created, meta.Updated)
	}
	if strings.Join(meta.Projects, ",") != "/home/m/dev/painel,/home/m/dev/outro" {
		t.Errorf("projetos: %v", meta.Projects)
	}
	if strings.Join(meta.Authors, ",") != "mister,voce" {
		t.Errorf("autores: %v", meta.Authors)
	}
	if !meta.FromProject("/home/m/dev/outro") || meta.FromProject("/tmp") {
		t.Error("FromProject")
	}
	body, err := s.Read("celular-redmi")
	if err != nil {
		t.Fatal(err)
	}
	if body != "# Celular Redmi\n\ntem 6 GB\n\nbateria de 5000 mAh" {
		t.Errorf("Read devolve só o texto, sem cabeçalho: %q", body)
	}

	if _, err := s.Edit("Celular Redmi", "6 GB", "8 GB"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Edit("Celular Redmi", "criada", "x"); err == nil {
		t.Error("o cabeçalho não pode ser editado como texto da nota")
	}
	if _, err := s.Rewrite("Celular Redmi", "só o essencial"); err != nil {
		t.Fatal(err)
	}
	meta, _ = s.Meta("Celular Redmi")
	if !meta.Created.Equal(time.Date(2026, 12, 6, 0, 11, 0, 0, time.UTC)) {
		t.Errorf("reescrever não muda a data de criação: %v", meta.Created)
	}
	if body, _ := s.Read("celular-redmi"); body != "# Celular Redmi\n\nsó o essencial" {
		t.Errorf("depois de reescrever: %q", body)
	}
}

func TestStore_NoteWithoutHeader(t *testing.T) {
	t.Parallel()
	s := newStore(t, nil)
	if err := os.MkdirAll(s.dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(s.dir, "antiga.md")
	if err := os.WriteFile(path, []byte("# Antiga\n\nde antes do cabeçalho\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	old := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	meta, err := s.Meta("antiga")
	if err != nil {
		t.Fatal(err)
	}
	if !meta.Created.Equal(old) || !meta.Updated.Equal(old) || len(meta.Projects) != 0 || len(meta.Authors) != 0 {
		t.Errorf("nota antiga: %+v", meta)
	}

	s.SetProject("/p")
	fixedClock(s, time.Date(2026, 12, 6, 0, 0, 0, 0, time.UTC))
	if _, err := s.Write("Antiga", "mais um fato"); err != nil {
		t.Fatal(err)
	}
	meta, _ = s.Meta("antiga")
	if !meta.Created.Equal(old) {
		t.Errorf("a criação de uma nota antiga vem da data do arquivo: %v", meta.Created)
	}
	if body, _ := s.Read("antiga"); body != "# Antiga\n\nde antes do cabeçalho\n\nmais um fato" {
		t.Errorf("texto: %q", body)
	}
}

func TestSplitHeader(t *testing.T) {
	t.Parallel()
	text := "---\ncriada: 2026-12-06T00:11:00-03:00\nprojetos: [/a, /b]\nautores: [voce]\ncor: verde\n---\n# T\n\ntexto\n"
	meta, body, ok := splitHeader(text)
	if !ok || body != "# T\n\ntexto\n" {
		t.Fatalf("ok=%v body=%q", ok, body)
	}
	if strings.Join(meta.Projects, ",") != "/a,/b" || strings.Join(meta.Authors, ",") != "voce" {
		t.Errorf("listas escritas à mão: %+v", meta)
	}
	if !strings.Contains(formatHeader(meta), "cor: verde\n") {
		t.Error("linha desconhecida do cabeçalho precisa ficar")
	}
	if _, body, ok := splitHeader("---\nsem fim\n"); ok || body != "---\nsem fim\n" {
		t.Error("abertura sem fechamento é texto")
	}
	if _, body, ok := splitHeader("# Só texto\n"); ok || body != "# Só texto\n" {
		t.Error("nota sem cabeçalho")
	}
	steps := "---\nPasso 1\n\nPasso 2\n---\n# Título\n"
	if _, body, ok := splitHeader(steps); ok || body != steps {
		t.Errorf("texto entre duas linhas --- escrito à mão não é cabeçalho: ok=%v body=%q", ok, body)
	}
	if _, _, ok := splitHeader("---\ntitulo: x\n---\ntexto\n"); ok {
		t.Error("sem nenhuma chave conhecida não é cabeçalho")
	}
	old := "---\ncriada: 2026-01-01T00:00:00Z\ntags:\n  - go\nPasso 1\n---\n# T\n"
	meta, body, ok = splitHeader(old)
	if !ok || body != "# T\n" || meta.Created.IsZero() {
		t.Fatalf("cabeçalho com linhas soltas continua cabeçalho: ok=%v body=%q", ok, body)
	}
	if h := formatHeader(meta); !strings.Contains(h, "  - go\n") || !strings.Contains(h, "Passo 1\n") {
		t.Errorf("as linhas soltas ficam no cabeçalho:\n%s", h)
	}
}

func TestStore_HeaderStaysOutOfTheEmbedding(t *testing.T) {
	t.Parallel()
	e := &wordEmbedder{id: "v1"}
	s := newStore(t, e)
	// "docker" in the path would match a search for docker if the header
	// went into the embedding.
	s.SetProject("/home/m/docker")
	if _, err := s.Write("Gato", "o gato dorme"); err != nil {
		t.Fatal(err)
	}
	ranked, err := s.Search(context.Background(), "docker")
	if err != nil {
		t.Fatal(err)
	}
	if len(ranked) != 1 || ranked[0].Score != 0 {
		t.Errorf("o cabeçalho entrou no embedding: %+v", ranked)
	}
}

func TestStore_UsageAndList(t *testing.T) {
	t.Parallel()
	e := &wordEmbedder{id: "v1"}
	s := newStore(t, e)
	clock := fixedClock(s, time.Date(2026, 12, 6, 0, 0, 0, 0, time.UTC))
	if _, err := s.Write("Celular", "o celular redmi"); err != nil {
		t.Fatal(err)
	}
	*clock = clock.Add(time.Minute)
	if _, err := s.WriteAs("Docker", "a porta do docker", AuthorUser); err != nil {
		t.Fatal(err)
	}

	if text, names := s.RecallText(context.Background(), "celular redmi", nil); text == "" || len(names) != 1 {
		t.Fatalf("lembrar: %q %v", text, names)
	}
	s.RecallText(context.Background(), "celular redmi", nil)

	notes, err := s.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(notes) != 2 || notes[0].Name != "docker" || notes[1].Name != "celular" {
		t.Fatalf("a lista vem da alteração mais recente para a mais antiga: %+v", notes)
	}
	if notes[1].Uses != 2 || notes[0].Uses != 0 || notes[1].Title != "Celular" {
		t.Errorf("usos: %+v", notes)
	}
	if notes[0].Meta.Authors[0] != AuthorUser {
		t.Errorf("autor: %+v", notes[0].Meta)
	}

	if _, err := s.Delete("celular"); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(s.usageFile)
	if err != nil {
		t.Fatal(err)
	}
	var counts map[string]usage
	if err := json.Unmarshal(data, &counts); err != nil {
		t.Fatal(err)
	}
	if _, ok := counts["celular"]; ok {
		t.Error("nota apagada sai da contagem de uso")
	}
}

func TestTools_SearchFilters(t *testing.T) {
	t.Parallel()
	e := &wordEmbedder{id: "v1"}
	s := newStore(t, e)
	clock := fixedClock(s, time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC))
	s.SetProject("/velho")
	// General, so it shows from /novo too, where deste_projeto leaves it out.
	if _, err := s.WriteScoped("Docker antigo", "a porta do docker era 80", AuthorMister, true); err != nil {
		t.Fatal(err)
	}
	*clock = time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)
	s.SetProject("/novo")
	if _, err := s.Write("Docker novo", "a porta do docker é 8080"); err != nil {
		t.Fatal(err)
	}
	search := func(input map[string]any) string {
		t.Helper()
		raw, _ := json.Marshal(input)
		for _, tl := range s.Tools() {
			if tl.Name == "buscar_memoria" {
				res := tl.Run(context.Background(), nil, raw)
				if res.IsError {
					t.Fatalf("busca %v: %s", input, res.Content)
				}
				return res.Content
			}
		}
		t.Fatal("sem buscar_memoria")
		return ""
	}
	if got := search(map[string]any{"busca": "porta do docker"}); !strings.Contains(got, "docker-antigo") || !strings.Contains(got, "docker-novo") {
		t.Errorf("sem filtro: %s", got)
	}
	if got := search(map[string]any{"busca": "porta do docker", "deste_projeto": true}); strings.Contains(got, "docker-antigo") || !strings.Contains(got, "docker-novo") {
		t.Errorf("deste projeto: %s", got)
	}
	if got := search(map[string]any{"busca": "porta do docker", "desde": "2026-12-01"}); strings.Contains(got, "docker-antigo") || !strings.Contains(got, "docker-novo") {
		t.Errorf("desde: %s", got)
	}
	raw, _ := json.Marshal(map[string]any{"busca": "docker", "desde": "ontem"})
	for _, tl := range s.Tools() {
		if tl.Name == "buscar_memoria" {
			if res := tl.Run(context.Background(), nil, raw); !res.IsError {
				t.Error("data inválida deveria falhar")
			}
		}
	}
}
