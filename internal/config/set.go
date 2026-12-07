package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// WebSearchKey is the key of Config.WebSearch in config.json.
const WebSearchKey = "pesquisa_web"

// WebSearch reads the web search setting written in config.json; a missing
// file or key is the default.
func (h Home) WebSearch() (string, error) {
	data, err := os.ReadFile(h.ConfigFile())
	if errors.Is(err, fs.ErrNotExist) {
		return Default().WebSearch, nil
	}
	if err != nil {
		return Default().WebSearch, fmt.Errorf("lendo %s: %w", h.ConfigFile(), err)
	}
	var file struct {
		WebSearch *string `json:"pesquisa_web"`
	}
	if err := json.Unmarshal(data, &file); err != nil {
		return Default().WebSearch, fmt.Errorf("%s não é um JSON válido: %w", h.ConfigFile(), err)
	}
	if file.WebSearch == nil {
		return Default().WebSearch, nil
	}
	return *file.WebSearch, nil
}

// SetWebSearch writes the web search setting, "auto" or "exa", in
// config.json. The rest of the file stays as it is; a missing file is created
// with this key only.
func (h Home) SetWebSearch(value string) error {
	if value != "auto" && value != "exa" {
		return fmt.Errorf("config: pesquisa_web %q inválido; use \"auto\" ou \"exa\"", value)
	}
	return h.setString(WebSearchKey, value)
}

// setString writes a top-level string key of config.json without touching
// the other keys, their order or their formatting, and swaps the file at
// once: a failure leaves the old one.
func (h Home) setString(key, value string) error {
	path := h.ConfigFile()
	// A config.json that is a link keeps being one: the target is replaced.
	if target, err := filepath.EvalSymlinks(path); err == nil {
		path = target
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return err
	}
	data, err := os.ReadFile(path)
	mode := fs.FileMode(0o644)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		data = []byte("{}\n")
	case err != nil:
		return fmt.Errorf("lendo %s: %w", path, err)
	default:
		if info, err := os.Stat(path); err == nil {
			mode = info.Mode().Perm()
		}
	}
	out, err := setKey(data, key, encoded)
	if err != nil {
		return fmt.Errorf("%s não é um JSON válido, nada foi gravado: %w", path, err)
	}
	return writeAtomic(path, out, mode)
}

// setKey puts the value under key in the top-level object of data: in place
// of every value it already has, or as the last member.
func setKey(data []byte, key string, value []byte) ([]byte, error) {
	var probe any
	if err := json.Unmarshal(data, &probe); err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return nil, errors.New("o arquivo não é um objeto JSON")
	}
	type span struct{ start, end int }
	var found []span
	firstKey, lastEnd := -1, -1
	for dec.More() {
		before := int(dec.InputOffset())
		tok, err := dec.Token()
		if err != nil {
			return nil, err
		}
		if firstKey < 0 {
			firstKey = before + bytes.IndexByte(data[before:], '"')
		}
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return nil, err
		}
		end := int(dec.InputOffset())
		if tok == key {
			found = append(found, span{end - len(raw), end})
		}
		lastEnd = end
	}
	closing, err := dec.Token()
	if err != nil || closing != json.Delim('}') {
		return nil, errors.New("o arquivo não é um objeto JSON")
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, errors.New("há conteúdo depois do objeto JSON")
	}

	var out bytes.Buffer
	if len(found) > 0 {
		at := 0
		for _, s := range found {
			out.Write(data[at:s.start])
			out.Write(value)
			at = s.end
		}
		out.Write(data[at:])
		return out.Bytes(), nil
	}
	keyJSON, _ := json.Marshal(key)
	member := string(keyJSON) + ": " + string(value)
	if lastEnd < 0 {
		// An empty object becomes one with this member.
		closeAt := int(dec.InputOffset()) - 1
		open := bytes.IndexByte(data, '{')
		out.Write(data[:open])
		out.WriteString("{\n  " + member + "\n}")
		out.Write(data[closeAt+1:])
		return out.Bytes(), nil
	}
	out.Write(data[:lastEnd])
	out.WriteString("," + separator(data, firstKey) + member)
	out.Write(data[lastEnd:])
	return out.Bytes(), nil
}

// separator is what goes before a member of the object, read from before the
// first key: a new line and its indentation, or a space on a one-line object.
func separator(data []byte, firstKey int) string {
	lineStart := bytes.LastIndexByte(data[:firstKey], '\n')
	if lineStart < 0 {
		return " "
	}
	indent := string(data[lineStart+1 : firstKey])
	if strings.Trim(indent, " \t") != "" {
		return " "
	}
	return "\n" + indent
}

// writeAtomic writes data beside path and renames it over path.
func writeAtomic(path string, data []byte, mode fs.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("criando %s: %w", dir, err)
	}
	tmp, err := os.CreateTemp(dir, ".config-*.json")
	if err != nil {
		return fmt.Errorf("gravando %s: %w", path, err)
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("gravando %s: %w", path, err)
	}
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("gravando %s: %w", path, err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("gravando %s: %w", path, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("gravando %s: %w", path, err)
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return fmt.Errorf("gravando %s: %w", path, err)
	}
	return nil
}
