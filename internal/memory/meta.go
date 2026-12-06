package memory

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Authors of a change to a note.
const (
	// AuthorUser is the user writing a note himself, with # or /lembrar.
	AuthorUser = "voce"
	// AuthorMister is the agent writing with its memory tools.
	AuthorMister = "mister"
)

// UsageFileName is the file, next to the index, that counts how often each
// note was used.
const UsageFileName = "uso-memoria.json"

// Scopes of a note.
const (
	// ScopeProject is a note of the folders in its Projects: it shows only in
	// a session opened in one of them.
	ScopeProject = "projeto"
	// ScopeGeneral is a note that shows in any session. A note with no scope
	// in its header, as every note written before the scope existed, is general.
	ScopeGeneral = "geral"
)

// Meta is the header of a note.
type Meta struct {
	Created time.Time
	Updated time.Time
	// Projects are the folders the note was written from.
	Projects []string
	// Authors are who wrote it: AuthorUser, AuthorMister.
	Authors []string
	// Scope is ScopeProject or ScopeGeneral; empty is general.
	Scope string
	// extra keeps header lines this version does not know, as they are.
	extra []string
}

const headerFence = "---\n"

// splitHeader separates the header from the text of a note. ok is false for a
// note with no header: meta comes back empty and body is the whole text.
func splitHeader(text string) (meta Meta, body string, ok bool) {
	if !strings.HasPrefix(text, headerFence) {
		return Meta{}, text, false
	}
	rest := text[len(headerFence):]
	end := strings.Index(rest, "\n"+headerFence)
	var header string
	switch {
	case end >= 0:
		header, body = rest[:end], rest[end+1+len(headerFence):]
	case strings.HasSuffix(rest, "\n---"):
		header, body = strings.TrimSuffix(rest, "\n---"), ""
	default:
		// An opening fence with no closing one is text, not a header.
		return Meta{}, text, false
	}
	if !looksLikeHeader(header) {
		// A rule or a block between two --- lines, written by hand.
		return Meta{}, text, false
	}
	for _, line := range strings.Split(header, "\n") {
		key, value, found := strings.Cut(line, ":")
		value = strings.TrimSpace(value)
		switch strings.TrimSpace(key) {
		case "criada":
			if t, err := time.Parse(time.RFC3339, value); err == nil {
				meta.Created = t
				continue
			}
		case "atualizada":
			if t, err := time.Parse(time.RFC3339, value); err == nil {
				meta.Updated = t
				continue
			}
		case "projetos":
			meta.Projects = parseList(value)
			continue
		case "autores":
			meta.Authors = parseList(value)
			continue
		case "escopo":
			if value != "" {
				meta.Scope = strings.ToLower(value)
				continue
			}
		}
		if found || strings.TrimSpace(line) != "" {
			meta.extra = append(meta.extra, line)
		}
	}
	return meta, body, true
}

// looksLikeHeader: one of the lines is a key this version writes. The other
// lines stay as they are, in extra.
func looksLikeHeader(header string) bool {
	for _, line := range strings.Split(header, "\n") {
		key, _, found := strings.Cut(line, ":")
		if found && (key == "criada" || key == "atualizada" || key == "projetos" || key == "autores" || key == "escopo") {
			return true
		}
	}
	return false
}

// parseList reads a list written as a JSON array, or as [a, b] by hand.
func parseList(value string) []string {
	var list []string
	if json.Unmarshal([]byte(value), &list) == nil {
		return list
	}
	value = strings.TrimSuffix(strings.TrimPrefix(value, "["), "]")
	for _, item := range strings.Split(value, ",") {
		if item = strings.Trim(strings.TrimSpace(item), `"'`); item != "" {
			list = append(list, item)
		}
	}
	return list
}

// formatHeader writes the header that opens a note.
func formatHeader(m Meta) string {
	var b strings.Builder
	b.WriteString(headerFence)
	b.WriteString("criada: " + m.Created.Format(time.RFC3339) + "\n")
	b.WriteString("atualizada: " + m.Updated.Format(time.RFC3339) + "\n")
	b.WriteString("projetos: " + formatList(m.Projects) + "\n")
	b.WriteString("autores: " + formatList(m.Authors) + "\n")
	if m.Scope != "" {
		b.WriteString("escopo: " + m.Scope + "\n")
	}
	for _, line := range m.extra {
		b.WriteString(line + "\n")
	}
	b.WriteString(headerFence)
	return b.String()
}

func formatList(list []string) string {
	if len(list) == 0 {
		return "[]"
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(list); err != nil {
		return "[]"
	}
	return strings.TrimSpace(buf.String())
}

func addOnce(list []string, item string) []string {
	if item == "" {
		return list
	}
	for _, v := range list {
		if v == item {
			return list
		}
	}
	return append(list, item)
}

// FromProject reports whether the note was written from the folder.
func (m Meta) FromProject(dir string) bool {
	for _, p := range m.Projects {
		if p == dir {
			return true
		}
	}
	return false
}

// General reports whether the note shows in any project. Only a note marked
// ScopeProject is not general.
func (m Meta) General() bool { return m.Scope != ScopeProject }

// VisibleFrom reports whether the note shows in a session opened in dir: a
// general note, or a note of that project. A project note with no folder
// recorded belongs to none and shows everywhere, so it is never lost.
func (m Meta) VisibleFrom(dir string) bool {
	return m.General() || len(m.Projects) == 0 || (dir != "" && m.FromProject(dir))
}

// usage is how often a note was used.
type usage struct {
	Uses int       `json:"usos"`
	Last time.Time `json:"ultimo_uso"`
}

// loadUsage reads the usage file. Missing or broken, it starts empty: losing
// the counts costs nothing but the counts. Called with s.usageMu held.
func (s *Store) loadUsage() map[string]usage {
	counts := map[string]usage{}
	data, err := os.ReadFile(s.usageFile)
	if err == nil {
		_ = json.Unmarshal(data, &counts)
	}
	if counts == nil {
		counts = map[string]usage{}
	}
	return counts
}

// saveUsage writes the usage file through a temporary file, so a crash in the
// middle never leaves it half written. Called with s.usageMu held.
func (s *Store) saveUsage(counts map[string]usage) {
	data, err := json.MarshalIndent(counts, "", "  ")
	if err != nil {
		return
	}
	if err := os.MkdirAll(filepath.Dir(s.usageFile), 0o755); err != nil {
		return
	}
	tmp := s.usageFile + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return
	}
	_ = os.Rename(tmp, s.usageFile)
}

// markUsed counts one more use of each note.
func (s *Store) markUsed(names ...string) {
	if len(names) == 0 {
		return
	}
	s.usageMu.Lock()
	defer s.usageMu.Unlock()
	counts := s.loadUsage()
	now := s.now()
	for _, name := range names {
		u := counts[name]
		u.Uses++
		u.Last = now
		counts[name] = u
	}
	s.saveUsage(counts)
}

func (s *Store) forgetUsage(name string) {
	s.usageMu.Lock()
	defer s.usageMu.Unlock()
	counts := s.loadUsage()
	if _, ok := counts[name]; !ok {
		return
	}
	delete(counts, name)
	s.saveUsage(counts)
}

// Info is a note as the memory screen lists it.
type Info struct {
	Name  string
	Title string
	// Body is the text of the note, without the header.
	Body    string
	Meta    Meta
	Uses    int
	LastUse time.Time
}

// List returns the notes that show in the session, general or of its project,
// the most recently changed first.
func (s *Store) List() ([]Info, error) {
	s.mu.Lock()
	files, err := filepath.Glob(filepath.Join(s.dir, "*.md"))
	if err != nil {
		s.mu.Unlock()
		return nil, err
	}
	notes := make([]Info, 0, len(files))
	for _, file := range files {
		name := strings.TrimSuffix(filepath.Base(file), ".md")
		meta, body, err := s.readNote(name)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			s.mu.Unlock()
			return nil, err
		}
		if !meta.VisibleFrom(s.project) {
			continue
		}
		notes = append(notes, Info{Name: name, Title: noteTitle(name, body), Body: strings.TrimSpace(body), Meta: meta})
	}
	s.mu.Unlock()

	s.usageMu.Lock()
	counts := s.loadUsage()
	s.usageMu.Unlock()
	for i := range notes {
		u := counts[notes[i].Name]
		notes[i].Uses, notes[i].LastUse = u.Uses, u.Last
	}
	sort.SliceStable(notes, func(i, j int) bool {
		if !notes[i].Meta.Updated.Equal(notes[j].Meta.Updated) {
			return notes[i].Meta.Updated.After(notes[j].Meta.Updated)
		}
		return notes[i].Name < notes[j].Name
	})
	return notes, nil
}

// noteTitle is the text of the note's first heading, or its name.
func noteTitle(name, body string) string {
	for _, line := range strings.Split(body, "\n") {
		if t, ok := strings.CutPrefix(strings.TrimSpace(line), "# "); ok && strings.TrimSpace(t) != "" {
			return strings.TrimSpace(t)
		}
		if strings.TrimSpace(line) != "" {
			break
		}
	}
	return name
}
