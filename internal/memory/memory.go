// Package memory is the long-term memory: markdown notes in a folder, linked
// by [[name]], found by meaning through an embedding index.
package memory

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// Document is a piece of a note handed to the embedder.
type Document struct {
	Title string
	Text  string
}

// Embedder turns text into vectors. Implementations own whatever the model
// needs (task prefixes, normalization) and are swappable.
type Embedder interface {
	// ID names the model; the index is rebuilt when it changes.
	ID() string
	EmbedQuery(ctx context.Context, query string) ([]float32, error)
	EmbedDocuments(ctx context.Context, docs []Document) ([][]float32, error)
}

// ErrNoEmbedder is returned by searches when no embedding provider is set.
var ErrNoEmbedder = errors.New("a memória está sem provedor de embedding configurado")

// Thresholds decide what counts as related. They depend on the model.
type Thresholds struct {
	// Entry is the least similarity for the best note to be recalled.
	Entry float64
	// Walk is the least similarity for a linked note to be followed.
	Walk float64
	// Duplicate is the least similarity, between two notes, for the second to
	// be taken as the same subject written again.
	Duplicate float64
}

type Store struct {
	dir        string
	indexFile  string
	usageFile  string
	embedder   Embedder
	thresholds Thresholds
	// project is the folder of the session, recorded in the notes it writes.
	project string
	now     func() time.Time

	mu      sync.Mutex
	usageMu sync.Mutex
}

// Open uses dir for the notes and indexFile for the embedding index. A nil
// embedder leaves writing on and searching off. How often each note is used
// goes in a file next to the index, never in the note: writing the note would
// change it and have its embedding made again.
func Open(dir, indexFile string, embedder Embedder, thresholds Thresholds) *Store {
	return &Store{
		dir:        dir,
		indexFile:  indexFile,
		usageFile:  filepath.Join(filepath.Dir(indexFile), UsageFileName),
		embedder:   embedder,
		thresholds: thresholds,
		now:        time.Now,
	}
}

// SetProject sets the folder recorded in the notes written from now on.
func (s *Store) SetProject(dir string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.project = dir
}

// Project is the folder set with SetProject.
func (s *Store) Project() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.project
}

type Note struct {
	Name  string
	Body  string
	Score float64
	// OtherProject has the folders of a note that does not show in the
	// session, when a search across projects brings it.
	OtherProject []string
}

var slugRe = regexp.MustCompile(`[a-z0-9]+`)

// accents maps the accented letters of Latin languages to their base letter.
var accents = strings.NewReplacer(
	"á", "a", "à", "a", "â", "a", "ã", "a", "ä", "a", "å", "a",
	"é", "e", "è", "e", "ê", "e", "ë", "e",
	"í", "i", "ì", "i", "î", "i", "ï", "i",
	"ó", "o", "ò", "o", "ô", "o", "õ", "o", "ö", "o",
	"ú", "u", "ù", "u", "û", "u", "ü", "u",
	"ç", "c", "ñ", "n",
)

// FoldAccents takes the accents out of the letters of text.
func FoldAccents(text string) string { return accents.Replace(text) }

// Slug is the file name of a note: no accents, lowercase, hyphens. Writing a
// note and resolving a [[link]] go through it, so both reach the same file.
func Slug(title string) string {
	plain := accents.Replace(strings.ToLower(title))
	return strings.Join(slugRe.FindAllString(plain, -1), "-")
}

func (s *Store) path(name string) string {
	return filepath.Join(s.dir, Slug(name)+".md")
}

// Write saves a fact written by the Mister. A new note starts with its title;
// an existing one gets the content at the end, nothing is erased.
func (s *Store) Write(title, content string) (string, error) {
	return s.WriteAs(title, content, AuthorMister)
}

// WriteAs is Write for a given author: AuthorUser when the user writes the
// note himself (# or /lembrar), AuthorMister for the agent. A new note is of
// the session's project.
func (s *Store) WriteAs(title, content, author string) (string, error) {
	return s.WriteScoped(title, content, author, false)
}

// WriteScoped is WriteAs choosing the scope of a new note: general, or of the
// session's project. A session with no project writes general notes. An
// existing note keeps its scope; a note of another project is not touched.
func (s *Store) WriteScoped(title, content, author string, general bool) (string, error) {
	name := Slug(title)
	content = strings.TrimSpace(content)
	switch {
	case name == "":
		return "", errors.New("o título precisa ter pelo menos uma letra ou número")
	case content == "":
		return "", errors.New("a nota veio sem conteúdo")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := os.MkdirAll(s.dir, 0o755); err != nil {
		return "", fmt.Errorf("criando a pasta da memória: %w", err)
	}
	meta, current, err := s.readNote(name)
	var body string
	switch {
	case err == nil && !meta.VisibleFrom(s.project):
		return "", fmt.Errorf("já existe uma nota com o título %s, do projeto %s, que não aparece nesta pasta. Escolha outro título",
			name, strings.Join(meta.Projects, ", "))
	case err == nil:
		body = strings.TrimRight(current, "\n") + "\n\n" + content + "\n"
	case errors.Is(err, fs.ErrNotExist):
		now := s.now()
		meta = Meta{Created: now, Scope: s.scope(general)}
		body = "# " + strings.TrimSpace(title) + "\n\n" + content + "\n"
	default:
		return "", fmt.Errorf("lendo a nota %s: %w", name, err)
	}
	return name, s.save(name, meta, body, author)
}

// Edit swaps one exact passage of a note for another. The passage must be in
// the note once: more than once, the caller has to send more of the text
// around it.
func (s *Store) Edit(title, old, replacement string) (string, error) {
	return s.EditAs(title, old, replacement, AuthorMister)
}

// EditAs is Edit for a given author.
func (s *Store) EditAs(title, old, replacement, author string) (string, error) {
	name := Slug(title)
	s.mu.Lock()
	defer s.mu.Unlock()
	meta, current, err := s.loadVisible(name)
	if err != nil {
		return "", err
	}
	switch n := strings.Count(current, old); {
	case n == 0:
		return "", fmt.Errorf("o trecho não está na nota %s. Ele precisa bater caractere por caractere com o texto da nota", name)
	case n > 1:
		return "", fmt.Errorf("o trecho aparece %d vezes na nota %s. Inclua mais texto ao redor, até ele ser único", n, name)
	}
	body := strings.TrimSpace(strings.Replace(current, old, replacement, 1))
	if body == "" {
		return "", fmt.Errorf("a nota %s ficaria vazia. Para apagar a nota, exclua", name)
	}
	return name, s.save(name, meta, body+"\n", author)
}

// Rewrite replaces everything a note says. The note keeps its title line,
// unless the new content brings its own.
func (s *Store) Rewrite(title, content string) (string, error) {
	return s.RewriteAs(title, content, AuthorMister)
}

// RewriteAs is Rewrite for a given author. The note keeps its scope.
func (s *Store) RewriteAs(title, content, author string) (string, error) {
	return s.RewriteScoped(title, content, author, nil)
}

// RewriteScoped is RewriteAs that can also change the scope: general true
// makes the note general, false makes it of the session's project (general
// when the session has no project), nil keeps it.
func (s *Store) RewriteScoped(title, content, author string, general *bool) (string, error) {
	name := Slug(title)
	content = strings.TrimSpace(content)
	if content == "" {
		return "", errors.New("a nota veio sem conteúdo")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	meta, current, err := s.loadVisible(name)
	if err != nil {
		return "", err
	}
	if general != nil {
		meta.Scope = s.scope(*general)
	}
	if !strings.HasPrefix(content, "# ") {
		heading, _, _ := strings.Cut(current, "\n")
		if !strings.HasPrefix(heading, "# ") {
			heading = "# " + strings.TrimSpace(title)
		}
		content = heading + "\n\n" + content
	}
	return name, s.save(name, meta, content+"\n", author)
}

// Delete removes a note.
func (s *Store) Delete(title string) (string, error) {
	name := Slug(title)
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, _, err := s.loadVisible(name); err != nil {
		return "", err
	}
	if err := os.Remove(s.path(name)); err != nil {
		return "", fmt.Errorf("excluindo a nota %s: %w", name, err)
	}
	s.forgetUsage(name)
	return name, nil
}

// readNote reads a note's header and text. A note written before the header
// existed takes its dates from the file. Called with s.mu held.
func (s *Store) readNote(name string) (Meta, string, error) {
	path := s.path(name)
	data, err := os.ReadFile(path)
	if err != nil {
		return Meta{}, "", err
	}
	meta, body, ok := splitHeader(string(data))
	if !ok {
		if info, err := os.Stat(path); err == nil {
			meta.Created, meta.Updated = info.ModTime(), info.ModTime()
		}
	}
	return meta, body, nil
}

// load reads a note that must exist. Called with s.mu held.
func (s *Store) load(name string) (Meta, string, error) {
	if name == "" {
		return Meta{}, "", errors.New("o título precisa ter pelo menos uma letra ou número")
	}
	meta, body, err := s.readNote(name)
	if errors.Is(err, fs.ErrNotExist) {
		return Meta{}, "", fmt.Errorf("não existe a nota %s", name)
	}
	if err != nil {
		return Meta{}, "", fmt.Errorf("lendo a nota %s: %w", name, err)
	}
	return meta, body, nil
}

// loadVisible is load for a note to be changed: a note of another project is
// refused. Called with s.mu held.
func (s *Store) loadVisible(name string) (Meta, string, error) {
	meta, body, err := s.load(name)
	if err != nil {
		return Meta{}, "", err
	}
	if !meta.VisibleFrom(s.project) {
		return Meta{}, "", fmt.Errorf("a nota %s é do projeto %s e não aparece nesta pasta: só dá para mexer nela de lá",
			name, strings.Join(meta.Projects, ", "))
	}
	return meta, body, nil
}

// visible reports whether a note shows in the session. A note that cannot be
// read does not. Called with s.mu held.
func (s *Store) visible(name string) bool {
	meta, _, err := s.readNote(name)
	return err == nil && meta.VisibleFrom(s.project)
}

// scope is the scope of a note written as general or not: a session with no
// project has nowhere to tie a project note. Called with s.mu held.
func (s *Store) scope(general bool) string {
	if general || s.project == "" {
		return ScopeGeneral
	}
	return ScopeProject
}

// save writes the header and the whole text of a note, recording the change:
// when, from which project and by whom. A note from before the scope existed
// is written as general, which it already was. Called with s.mu held.
func (s *Store) save(name string, meta Meta, body, author string) error {
	meta.Updated = s.now()
	if meta.Created.IsZero() {
		meta.Created = meta.Updated
	}
	if meta.Scope == "" {
		meta.Scope = ScopeGeneral
	}
	meta.Projects = addOnce(meta.Projects, s.project)
	meta.Authors = addOnce(meta.Authors, author)
	if err := os.WriteFile(s.path(name), []byte(formatHeader(meta)+body), 0o644); err != nil {
		return fmt.Errorf("gravando a nota %s: %w", name, err)
	}
	return nil
}

// Exists reports whether there is a note with this title.
func (s *Store) Exists(title string) bool {
	_, err := os.Stat(s.path(title))
	return err == nil
}

// Similar returns the existing note that says nearly the same as a note about
// to be written under another title, or nil. Without an embedder, or with a
// memory that cannot be searched, there is no check.
func (s *Store) Similar(ctx context.Context, title, content string) (*Note, error) {
	if s.embedder == nil {
		return nil, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	idx, err := s.sync(ctx)
	if err != nil {
		return nil, err
	}
	if len(idx.Notes) == 0 {
		return nil, nil
	}
	vectors, err := s.embedder.EmbedDocuments(ctx, []Document{{Title: Slug(title), Text: content}})
	if err != nil {
		return nil, fmt.Errorf("gerando o embedding da nota: %w", err)
	}
	if len(vectors) != 1 {
		return nil, fmt.Errorf("o provedor de embedding devolveu %d vetores para 1 texto", len(vectors))
	}
	// Only the notes past the threshold have their header read, to leave out
	// the notes of other projects: the session cannot complete those.
	var close []Note
	for name, entry := range idx.Notes {
		if name == Slug(title) {
			continue
		}
		best := Note{Name: name}
		for _, section := range entry.Sections {
			best.Score = math.Max(best.Score, cosine(vectors[0], section))
		}
		if best.Score >= s.thresholds.Duplicate {
			close = append(close, best)
		}
	}
	sortNotes(close)
	for _, n := range close {
		meta, body, err := s.readNote(n.Name)
		if err != nil || !meta.VisibleFrom(s.project) {
			continue
		}
		n.Body = strings.TrimSpace(body)
		return &n, nil
	}
	return nil, nil
}

// sortNotes puts the closest first, and ties in name order.
func sortNotes(notes []Note) {
	sort.Slice(notes, func(i, j int) bool {
		if notes[i].Score != notes[j].Score {
			return notes[i].Score > notes[j].Score
		}
		return notes[i].Name < notes[j].Name
	})
}

// Read returns the whole text of a note, without its header.
func (s *Store) Read(name string) (string, error) {
	data, err := os.ReadFile(s.path(name))
	if err != nil {
		return "", fmt.Errorf("lendo a nota %s: %w", Slug(name), err)
	}
	_, body, _ := splitHeader(string(data))
	return strings.TrimSpace(body), nil
}

// Meta returns the header of a note: when it was written, from which projects
// and by whom. A note from before the header takes its dates from the file.
func (s *Store) Meta(name string) (Meta, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	meta, _, err := s.load(Slug(name))
	return meta, err
}

var headingRe = regexp.MustCompile(`^#{1,6} `)

// Chunk splits a note by markdown heading, so a long note is matched by its
// best section instead of by a blur of all of them.
func Chunk(text string) []string {
	var chunks []string
	var current []string
	flush := func() {
		if c := strings.TrimSpace(strings.Join(current, "\n")); c != "" {
			chunks = append(chunks, c)
		}
		current = nil
	}
	for _, line := range strings.Split(text, "\n") {
		if headingRe.MatchString(line) {
			flush()
		}
		current = append(current, line)
	}
	flush()
	return chunks
}

type indexEntry struct {
	// Mark is the note's mtime and size when it was embedded.
	Mark     string      `json:"marca"`
	Sections [][]float32 `json:"secoes"`
}

type index struct {
	Model string                `json:"modelo"`
	Notes map[string]indexEntry `json:"notas"`
}

// sync brings the index up to date with the folder: only new or changed notes
// are embedded again, deleted ones leave.
func (s *Store) sync(ctx context.Context) (index, error) {
	old := index{Notes: map[string]indexEntry{}}
	if data, err := os.ReadFile(s.indexFile); err == nil {
		var loaded index
		if json.Unmarshal(data, &loaded) == nil && loaded.Model == s.embedder.ID() && loaded.Notes != nil {
			old = loaded
		}
	}

	files, err := filepath.Glob(filepath.Join(s.dir, "*.md"))
	if err != nil {
		return index{}, fmt.Errorf("listando as notas: %w", err)
	}
	sort.Strings(files)

	fresh := index{Model: s.embedder.ID(), Notes: make(map[string]indexEntry, len(files))}
	type pending struct {
		name   string
		mark   string
		chunks []string
	}
	var todo []pending
	var docs []Document
	for _, file := range files {
		info, err := os.Stat(file)
		if err != nil {
			continue
		}
		name := strings.TrimSuffix(filepath.Base(file), ".md")
		mark := fmt.Sprintf("%d:%d", info.ModTime().UnixNano(), info.Size())
		if entry, ok := old.Notes[name]; ok && entry.Mark == mark {
			fresh.Notes[name] = entry
			continue
		}
		data, err := os.ReadFile(file)
		if err != nil {
			continue
		}
		// The header stays out of the embedding: dates and paths would only
		// blur what the note is about.
		_, body, _ := splitHeader(string(data))
		chunks := Chunk(body)
		if len(chunks) == 0 {
			continue
		}
		todo = append(todo, pending{name: name, mark: mark, chunks: chunks})
		for _, c := range chunks {
			docs = append(docs, Document{Title: name, Text: c})
		}
	}

	changed := len(todo) > 0 || len(fresh.Notes) != len(old.Notes)
	if len(docs) > 0 {
		vectors, err := s.embedder.EmbedDocuments(ctx, docs)
		if err != nil {
			return index{}, fmt.Errorf("gerando os embeddings das notas: %w", err)
		}
		if len(vectors) != len(docs) {
			return index{}, fmt.Errorf("o provedor de embedding devolveu %d vetores para %d textos", len(vectors), len(docs))
		}
		cursor := 0
		for _, p := range todo {
			fresh.Notes[p.name] = indexEntry{Mark: p.mark, Sections: vectors[cursor : cursor+len(p.chunks)]}
			cursor += len(p.chunks)
		}
	}
	if changed {
		// The index is derived data: failing to save it only costs time later.
		if data, err := json.Marshal(fresh); err == nil {
			_ = os.WriteFile(s.indexFile, data, 0o644)
		}
	}
	return fresh, nil
}

// Search ranks the notes that show in the session, general or of its project,
// by how close their best section is to the query.
func (s *Store) Search(ctx context.Context, query string) ([]Note, error) {
	return s.search(ctx, query, false)
}

// SearchAll is Search over every note, of every project.
func (s *Store) SearchAll(ctx context.Context, query string) ([]Note, error) {
	return s.search(ctx, query, true)
}

func (s *Store) search(ctx context.Context, query string, all bool) ([]Note, error) {
	if s.embedder == nil {
		return nil, ErrNoEmbedder
	}
	if strings.TrimSpace(query) == "" {
		return nil, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	idx, err := s.sync(ctx)
	if err != nil {
		return nil, err
	}
	if len(idx.Notes) == 0 {
		return nil, nil
	}
	qv, err := s.embedder.EmbedQuery(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("gerando o embedding da busca: %w", err)
	}
	notes := make([]Note, 0, len(idx.Notes))
	for name, entry := range idx.Notes {
		// The scope is read from the note's header, not kept in the index:
		// the index stays as it is, with no rebuild for the scope.
		if !all && !s.visible(name) {
			continue
		}
		best := -1.0
		for _, section := range entry.Sections {
			best = math.Max(best, cosine(qv, section))
		}
		notes = append(notes, Note{Name: name, Score: best})
	}
	sortNotes(notes)
	return notes, nil
}

var linkRe = regexp.MustCompile(`\[\[([^\[\]]+)\]\]`)

// Recall returns the notes related to a text: the closest one, when it is
// close enough, and then the notes it links to that are still on the subject.
// Nothing related returns nothing: a quiet memory beats a nosy one.
func (s *Store) Recall(ctx context.Context, text string) ([]Note, error) {
	ranked, err := s.Search(ctx, text)
	if err != nil {
		return nil, err
	}
	if len(ranked) == 0 || ranked[0].Score < s.thresholds.Entry {
		return nil, nil
	}
	scores := make(map[string]float64, len(ranked))
	for _, n := range ranked {
		scores[n.Name] = n.Score
	}
	queue := []string{ranked[0].Name}
	seen := map[string]bool{ranked[0].Name: true}
	var notes []Note
	for len(queue) > 0 {
		name := queue[0]
		queue = queue[1:]
		body, err := s.Read(name)
		if err != nil {
			continue
		}
		notes = append(notes, Note{Name: name, Body: body, Score: scores[name]})
		for _, link := range linkRe.FindAllStringSubmatch(body, -1) {
			target := Slug(link[1])
			if score, ok := scores[target]; ok && !seen[target] && score >= s.thresholds.Walk {
				seen[target] = true
				queue = append(queue, target)
			}
		}
	}
	return notes, nil
}

func cosine(a, b []float32) float64 {
	if len(a) != len(b) || len(a) == 0 {
		return 0
	}
	var dot, na, nb float64
	for i := range a {
		dot += float64(a[i]) * float64(b[i])
		na += float64(a[i]) * float64(a[i])
		nb += float64(b[i]) * float64(b[i])
	}
	if na == 0 || nb == 0 {
		return 0
	}
	return dot / (math.Sqrt(na) * math.Sqrt(nb))
}
