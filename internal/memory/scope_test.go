package memory

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/MatheusGustav/mister/internal/tool"
)

func runTool(t *testing.T, s *Store, name string, input map[string]any) tool.Result {
	t.Helper()
	raw, _ := json.Marshal(input)
	for _, tl := range s.Tools() {
		if tl.Name == name {
			return tl.Run(context.Background(), nil, raw)
		}
	}
	t.Fatalf("ferramenta %s não existe", name)
	return tool.Result{}
}

func TestSplitHeader_Scope(t *testing.T) {
	t.Parallel()
	meta, body, ok := splitHeader("---\ncriada: 2026-12-06T00:11:00Z\nescopo: projeto\n---\n# T\n")
	if !ok || body != "# T\n" || meta.Scope != ScopeProject || meta.General() {
		t.Fatalf("escopo projeto: ok=%v body=%q meta=%+v", ok, body, meta)
	}
	if h := formatHeader(meta); !strings.Contains(h, "escopo: projeto\n") || strings.Count(h, "escopo") != 1 {
		t.Errorf("ida e volta do escopo:\n%s", h)
	}
	if meta, _, _ := splitHeader("---\nescopo: Projeto\n---\n# T\n"); meta.Scope != ScopeProject {
		t.Errorf("escrito à mão com maiúscula: %+v", meta)
	}
	old, _, ok := splitHeader("---\ncriada: 2026-12-06T00:11:00Z\nprojetos: [/a]\n---\n# T\n")
	if !ok || old.Scope != "" || !old.General() || !old.VisibleFrom("/b") {
		t.Errorf("nota sem escopo é geral: %+v", old)
	}
	if h := formatHeader(old); strings.Contains(h, "escopo") {
		t.Errorf("o cabeçalho de uma nota sem escopo não ganha a linha só por ser lido:\n%s", h)
	}
	empty, _, _ := splitHeader("---\ncriada: 2026-12-06T00:11:00Z\nescopo:\n---\n# T\n")
	if !empty.General() || !strings.Contains(formatHeader(empty), "escopo:\n") {
		t.Errorf("escopo vazio fica como estava e a nota é geral: %+v", empty)
	}
}

func TestMeta_VisibleFrom(t *testing.T) {
	t.Parallel()
	tests := []struct {
		meta Meta
		dir  string
		want bool
	}{
		{Meta{Scope: ScopeGeneral, Projects: []string{"/a"}}, "/b", true},
		{Meta{Scope: ScopeProject, Projects: []string{"/a", "/c"}}, "/c", true},
		{Meta{Scope: ScopeProject, Projects: []string{"/a"}}, "/b", false},
		{Meta{Scope: ScopeProject, Projects: []string{"/a"}}, "", false},
		{Meta{Scope: ScopeProject}, "/b", true},
		{Meta{}, "", true},
	}
	for _, tt := range tests {
		if got := tt.meta.VisibleFrom(tt.dir); got != tt.want {
			t.Errorf("%+v em %q: %v, quero %v", tt.meta, tt.dir, got, tt.want)
		}
	}
}

func TestStore_ScopeOfNewNotes(t *testing.T) {
	t.Parallel()
	s := newStore(t, nil)
	if _, err := s.Write("Sem pasta", "fato"); err != nil {
		t.Fatal(err)
	}
	if meta, _ := s.Meta("sem pasta"); meta.Scope != ScopeGeneral {
		t.Errorf("sessão sem pasta grava nota geral: %+v", meta)
	}
	s.SetProject("/a")
	if _, err := s.WriteAs("Do projeto", "fato", AuthorUser); err != nil {
		t.Fatal(err)
	}
	if meta, _ := s.Meta("do projeto"); meta.Scope != ScopeProject || strings.Join(meta.Projects, ",") != "/a" {
		t.Errorf("o padrão é do projeto: %+v", meta)
	}
	if _, err := s.WriteScoped("Geral", "fato", AuthorMister, true); err != nil {
		t.Fatal(err)
	}
	if meta, _ := s.Meta("geral"); meta.Scope != ScopeGeneral {
		t.Errorf("geral: %+v", meta)
	}
	if _, err := s.WriteScoped("Geral", "mais um", AuthorMister, false); err != nil {
		t.Fatal(err)
	}
	if meta, _ := s.Meta("geral"); meta.Scope != ScopeGeneral {
		t.Errorf("acrescentar mantém o escopo: %+v", meta)
	}
}

func TestStore_OldNoteStaysGeneral(t *testing.T) {
	t.Parallel()
	s := newStore(t, nil)
	if err := os.MkdirAll(s.dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(s.dir, "antiga.md")
	text := "---\ncriada: 2026-11-01T00:00:00Z\natualizada: 2026-11-01T00:00:00Z\nprojetos: [\"/a\"]\nautores: [\"mister\"]\n---\n# Antiga\n\nfato\n"
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	s.SetProject("/b")
	notes, err := s.List()
	if err != nil || len(notes) != 1 || !notes[0].Meta.General() {
		t.Fatalf("nota antiga aparece em outro projeto, como geral: %+v %v", notes, err)
	}
	if data, _ := os.ReadFile(path); string(data) != text {
		t.Errorf("ler não regrava a nota:\n%s", data)
	}
	if _, err := s.Write("Antiga", "mais um fato"); err != nil {
		t.Fatal(err)
	}
	meta, _ := s.Meta("antiga")
	if meta.Scope != ScopeGeneral || strings.Join(meta.Projects, ",") != "/a,/b" {
		t.Errorf("acrescentar a uma nota antiga a deixa geral, por escrito: %+v", meta)
	}
}

func TestStore_NoteOfAnotherProjectIsRefused(t *testing.T) {
	t.Parallel()
	s := newStore(t, nil)
	s.SetProject("/a")
	if _, err := s.Write("Porta", "a porta é 80"); err != nil {
		t.Fatal(err)
	}
	s.SetProject("/b")
	if _, err := s.Write("Porta", "a porta é 81"); err == nil || !strings.Contains(err.Error(), "Escolha outro título") || !strings.Contains(err.Error(), "/a") {
		t.Errorf("anotar num título de outro projeto: %v", err)
	}
	if _, err := s.Edit("Porta", "80", "81"); err == nil || !strings.Contains(err.Error(), "do projeto /a") {
		t.Errorf("editar: %v", err)
	}
	if _, err := s.Rewrite("Porta", "outra"); err == nil || !strings.Contains(err.Error(), "do projeto /a") {
		t.Errorf("reescrever: %v", err)
	}
	if _, err := s.Delete("Porta"); err == nil || !strings.Contains(err.Error(), "do projeto /a") {
		t.Errorf("excluir: %v", err)
	}
	if body, _ := s.Read("porta"); body != "# Porta\n\na porta é 80" {
		t.Errorf("a nota de outro projeto ficou como estava: %q", body)
	}
	if notes, _ := s.List(); len(notes) != 0 {
		t.Errorf("a lista mostra só as notas visíveis: %+v", notes)
	}
	s.SetProject("/a")
	if _, err := s.Edit("Porta", "80", "8080"); err != nil {
		t.Errorf("do próprio projeto edita: %v", err)
	}
}

func TestStore_RewriteScope(t *testing.T) {
	t.Parallel()
	s := newStore(t, nil)
	s.SetProject("/a")
	if _, err := s.Write("Nota", "fato"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RewriteAs("Nota", "outro fato", AuthorUser); err != nil {
		t.Fatal(err)
	}
	if meta, _ := s.Meta("nota"); meta.Scope != ScopeProject {
		t.Errorf("reescrever sem geral mantém o escopo: %+v", meta)
	}
	yes, no := true, false
	if _, err := s.RewriteScoped("Nota", "fato geral", AuthorMister, &yes); err != nil {
		t.Fatal(err)
	}
	if meta, _ := s.Meta("nota"); meta.Scope != ScopeGeneral {
		t.Errorf("geral true: %+v", meta)
	}
	if _, err := s.RewriteScoped("Nota", "fato geral", AuthorMister, nil); err != nil {
		t.Fatal(err)
	}
	if meta, _ := s.Meta("nota"); meta.Scope != ScopeGeneral {
		t.Errorf("sem geral, a geral continua geral: %+v", meta)
	}
	if _, err := s.RewriteScoped("Nota", "fato daqui", AuthorMister, &no); err != nil {
		t.Fatal(err)
	}
	if meta, _ := s.Meta("nota"); meta.Scope != ScopeProject {
		t.Errorf("geral false: %+v", meta)
	}

	s.SetProject("")
	if _, err := s.Write("Solta", "fato"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RewriteScoped("Solta", "fato", AuthorMister, &no); err != nil {
		t.Fatal(err)
	}
	if meta, _ := s.Meta("solta"); meta.Scope != ScopeGeneral {
		t.Errorf("sem pasta na sessão a nota continua geral: %+v", meta)
	}
}

func TestStore_RecallOnlyVisibleNotes(t *testing.T) {
	t.Parallel()
	e := &wordEmbedder{id: "v1"}
	s := newStore(t, e)
	ctx := context.Background()
	s.SetProject("/a")
	if _, err := s.Write("Docker A", "docker porta"); err != nil {
		t.Fatal(err)
	}
	s.SetProject("/b")
	if _, err := s.Write("Docker B", "docker. Veja [[Docker A]] e [[Porta geral]]."); err != nil {
		t.Fatal(err)
	}
	if _, err := s.WriteScoped("Porta geral", "porta", AuthorMister, true); err != nil {
		t.Fatal(err)
	}

	notes, err := s.Recall(ctx, "docker porta")
	if err != nil {
		t.Fatal(err)
	}
	if got := noteNames(notes); got != "docker-b,porta-geral" {
		t.Errorf("a nota de outro projeto, mais próxima, não chega nem pelo link: %s", got)
	}
	text, names := s.RecallText(ctx, "docker porta", nil)
	if strings.Contains(text, "docker-a") || strings.Join(names, ",") != "docker-b,porta-geral" {
		t.Errorf("RecallText: %v\n%s", names, text)
	}
	ranked, err := s.Search(ctx, "docker")
	if err != nil {
		t.Fatal(err)
	}
	if got := noteNames(ranked); strings.Contains(got, "docker-a") {
		t.Errorf("Search só traz as visíveis: %s", got)
	}
	all, err := s.SearchAll(ctx, "docker")
	if err != nil {
		t.Fatal(err)
	}
	if got := noteNames(all); !strings.Contains(got, "docker-a") {
		t.Errorf("SearchAll traz todas: %s", got)
	}

	s.SetProject("/a")
	notes, _ = s.Recall(ctx, "docker porta")
	if got := noteNames(notes); got != "docker-a" {
		t.Errorf("no próprio projeto a nota chega: %s", got)
	}
}

func noteNames(notes []Note) string {
	var names []string
	for _, n := range notes {
		names = append(names, n.Name)
	}
	return strings.Join(names, ",")
}

func TestStore_SimilarOnlyVisibleNotes(t *testing.T) {
	t.Parallel()
	e := &wordEmbedder{id: "v1"}
	s := newStore(t, e)
	ctx := context.Background()
	s.SetProject("/a")
	if _, err := s.Write("Portas do docker", "o docker usa a porta 8080"); err != nil {
		t.Fatal(err)
	}
	s.SetProject("/b")
	if similar, err := s.Similar(ctx, "Docker em dev", "a porta do docker é a 8080"); err != nil || similar != nil {
		t.Errorf("nota parecida de outro projeto não aparece: %+v %v", similar, err)
	}
	if res := runTool(t, s, "anotar_memoria", map[string]any{"titulo": "Docker em dev", "conteudo": "a porta do docker é a 8080"}); res.IsError {
		t.Errorf("sem parecida visível, anota: %s", res.Content)
	}
	s.SetProject("/c")
	similar, err := s.Similar(ctx, "Docker aqui", "a porta do docker é a 8080")
	if err != nil || similar != nil {
		t.Errorf("de /c nenhuma das duas aparece: %+v %v", similar, err)
	}
	s.SetProject("/a")
	similar, err = s.Similar(ctx, "Docker aqui", "a porta do docker é a 8080")
	if err != nil || similar == nil || similar.Name != "portas-do-docker" {
		t.Errorf("no próprio projeto a parecida aparece: %+v %v", similar, err)
	}
}

func TestTools_Scope(t *testing.T) {
	t.Parallel()
	e := &wordEmbedder{id: "v1"}
	s := newStore(t, e)
	fixedClock(s, time.Date(2026, 12, 6, 0, 0, 0, 0, time.UTC))
	s.SetProject("/a")
	res := runTool(t, s, "anotar_memoria", map[string]any{"titulo": "Docker A", "conteudo": "a porta do docker é 80"})
	if res.IsError || !strings.Contains(res.Content, "do projeto") {
		t.Fatalf("anotar: %s", res.Content)
	}
	res = runTool(t, s, "anotar_memoria", map[string]any{"titulo": "Gato", "conteudo": "o gato dorme", "geral": true})
	if res.IsError || !strings.Contains(res.Content, "geral") {
		t.Fatalf("anotar geral: %s", res.Content)
	}
	if meta, _ := s.Meta("gato"); meta.Scope != ScopeGeneral {
		t.Errorf("geral: %+v", meta)
	}

	s.SetProject("/b")
	if res := runTool(t, s, "anotar_memoria", map[string]any{"titulo": "Docker A", "conteudo": "porta 81"}); !res.IsError || !strings.Contains(res.Content, "outro título") {
		t.Errorf("anotar num título de outro projeto: %s", res.Content)
	}
	for _, call := range []struct {
		name  string
		input map[string]any
	}{
		{"editar_memoria", map[string]any{"titulo": "Docker A", "antigo": "80", "novo": "81"}},
		{"reescrever_memoria", map[string]any{"titulo": "Docker A", "conteudo": "porta 81", "geral": true}},
		{"excluir_memoria", map[string]any{"titulo": "Docker A"}},
	} {
		if res := runTool(t, s, call.name, call.input); !res.IsError || !strings.Contains(res.Content, "do projeto /a") {
			t.Errorf("%s em nota de outro projeto: %s", call.name, res.Content)
		}
	}

	if got := runTool(t, s, "buscar_memoria", map[string]any{"busca": "porta do docker"}); strings.Contains(got.Content, "docker-a") {
		t.Errorf("busca padrão só traz as visíveis: %s", got.Content)
	}
	got := runTool(t, s, "buscar_memoria", map[string]any{"busca": "porta do docker", "todos_os_projetos": true})
	if got.IsError || !strings.Contains(got.Content, "--- nota: docker-a ---\n[de outro projeto: /a]\n") {
		t.Errorf("todos os projetos marca a nota de outro projeto: %s", got.Content)
	}
	if got := runTool(t, s, "buscar_memoria", map[string]any{"busca": "gato", "todos_os_projetos": true}); strings.Contains(got.Content, "outro projeto") {
		t.Errorf("nota geral não vem marcada: %s", got.Content)
	}

	s.SetProject("/a")
	if res := runTool(t, s, "reescrever_memoria", map[string]any{"titulo": "Docker A", "conteudo": "porta 81"}); res.IsError || !strings.Contains(res.Content, "do projeto") {
		t.Errorf("reescrever sem geral mantém do projeto: %s", res.Content)
	}
	if res := runTool(t, s, "reescrever_memoria", map[string]any{"titulo": "Docker A", "conteudo": "porta 81", "geral": true}); res.IsError || !strings.Contains(res.Content, "geral") {
		t.Errorf("reescrever com geral: %s", res.Content)
	}
	s.SetProject("/b")
	if got := runTool(t, s, "buscar_memoria", map[string]any{"busca": "porta do docker"}); !strings.Contains(got.Content, "docker-a") {
		t.Errorf("depois de virar geral, aparece em /b: %s", got.Content)
	}
}
