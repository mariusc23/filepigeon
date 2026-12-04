package config

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v4"
)

var (
	ErrEditByHand = errors.New("this part of the config has a layout that only the YAML editor can change")
	ErrChanged    = errors.New("the config file changed since it was read; reload it and try again")
)

// Version identifies the content of a config file, so that a save can detect
// a change that happened after the editor read it.
func Version(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:8])
}

// Save validates data as a config and writes it in place of path. The old
// file is kept as path.bak. If version is not empty, the file on disk must
// still have that version.
func Save(path string, data []byte, version string) (*Config, error) {
	old, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if version != "" && Version(old) != version {
		return nil, ErrChanged
	}
	cfg, err := Parse(path, data)
	if err != nil {
		return nil, err
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	if old != nil {
		if err := os.WriteFile(path+".bak", old, 0o644); err != nil {
			return nil, err
		}
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".config-*.yaml")
	if err != nil {
		return nil, err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return nil, err
	}
	if err := tmp.Close(); err != nil {
		return nil, err
	}
	if err := os.Chmod(tmp.Name(), 0o644); err != nil {
		return nil, err
	}
	return cfg, os.Rename(tmp.Name(), path)
}

// SetScalar sets the scalar at path, such as ["folders", 0, "mode"]. When the
// last key is missing from its mapping, SetScalar adds it.
//
// SetScalar and AddEntry change the bytes at the position that the parser
// reports. A round trip through yaml.Node removes blank lines and comment
// alignment, and the user wrote those.
func SetScalar(data []byte, path []any, value string) ([]byte, error) {
	root, err := parseRoot(data)
	if err != nil {
		return nil, err
	}
	parent, err := walk(root, path[:len(path)-1])
	if err != nil {
		return nil, err
	}
	key, ok := path[len(path)-1].(string)
	if !ok || parent.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("%v is not a mapping key", path)
	}
	if v := mapValue(parent, key); v != nil {
		if v.Kind != yaml.ScalarNode {
			return nil, fmt.Errorf("%s is not a single value", strings.Join(pathStrings(path), "."))
		}
		return replaceScalar(data, v, quote(value))
	}
	return insertEntry(data, parent, key+": "+quote(value))
}

// AddEntry adds key with a block value under the mapping at path. block holds
// the lines of the value without indentation. A missing or empty mapping at
// the top level is created.
func AddEntry(data []byte, path []string, key string, block []string) ([]byte, error) {
	root, err := parseRoot(data)
	if err != nil {
		return nil, err
	}
	anyPath := make([]any, len(path))
	for i, p := range path {
		anyPath[i] = p
	}
	m, err := walk(root, anyPath)
	if errors.Is(err, errMissing) && len(path) == 1 {
		return appendTopLevel(data, path[0], key, block), nil
	}
	if err != nil {
		return nil, err
	}
	switch {
	case m.Kind == yaml.MappingNode && mapValue(m, key) != nil:
		return nil, fmt.Errorf("%s already has %q", strings.Join(path, "."), key)
	case m.Kind == yaml.MappingNode && len(m.Content) > 0 && m.Style&yaml.FlowStyle == 0:
		return insertEntry(data, m, key+":\n"+indentLines(block, 2))
	case m.Kind == yaml.ScalarNode && m.Tag == "!!null" && m.Value == "" && len(path) == 1:
		keyLine := topLevelKeyLine(root, path[0])
		return insertLines(data, keyLine, indentLines(append([]string{key + ":"}, indentBlock(block)...), 2)), nil
	}
	return nil, ErrEditByHand
}

var errMissing = errors.New("missing")

func parseRoot(data []byte) (*yaml.Node, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, err
	}
	if len(doc.Content) == 0 {
		return &yaml.Node{Kind: yaml.MappingNode}, nil
	}
	return doc.Content[0], nil
}

func walk(n *yaml.Node, path []any) (*yaml.Node, error) {
	for _, p := range path {
		switch k := p.(type) {
		case string:
			if n.Kind != yaml.MappingNode {
				return nil, fmt.Errorf("%q: not a mapping", k)
			}
			if n = mapValue(n, k); n == nil {
				return nil, fmt.Errorf("%q: %w", k, errMissing)
			}
		case int:
			if n.Kind != yaml.SequenceNode || k < 0 || k >= len(n.Content) {
				return nil, fmt.Errorf("item %d: %w", k, errMissing)
			}
			n = n.Content[k]
		}
	}
	return n, nil
}

func mapValue(m *yaml.Node, key string) *yaml.Node {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i+1]
		}
	}
	return nil
}

func topLevelKeyLine(root *yaml.Node, key string) int {
	for i := 0; i+1 < len(root.Content); i += 2 {
		if root.Content[i].Value == key {
			return root.Content[i].Line
		}
	}
	return 0
}

func pathStrings(path []any) []string {
	out := make([]string, len(path))
	for i, p := range path {
		out[i] = fmt.Sprint(p)
	}
	return out
}

func lines(data []byte) []string {
	return strings.SplitAfter(string(data), "\n")
}

func replaceScalar(data []byte, v *yaml.Node, text string) ([]byte, error) {
	ls := lines(data)
	if v.Line < 1 || v.Line > len(ls) {
		return nil, ErrEditByHand
	}
	line := ls[v.Line-1]
	start := v.Column - 1
	end, err := scalarEnd(line, start, v.Style)
	if err != nil {
		return nil, err
	}
	ls[v.Line-1] = line[:start] + text + keepCommentColumn(line[end:], end-start-len(text))
	return []byte(strings.Join(ls, "")), nil
}

func keepCommentColumn(rest string, shift int) string {
	trimmed := strings.TrimLeft(rest, " ")
	if !strings.HasPrefix(trimmed, "#") {
		return rest
	}
	gap := max(len(rest)-len(trimmed)+shift, 1)
	return strings.Repeat(" ", gap) + trimmed
}

func scalarEnd(line string, start int, style yaml.Style) (int, error) {
	switch {
	case style&yaml.DoubleQuotedStyle != 0:
		for i := start + 1; i < len(line); i++ {
			if line[i] == '\\' {
				i++
				continue
			}
			if line[i] == '"' {
				return i + 1, nil
			}
		}
	case style&yaml.SingleQuotedStyle != 0:
		for i := start + 1; i < len(line); i++ {
			if line[i] == '\'' {
				if i+1 < len(line) && line[i+1] == '\'' {
					i++
					continue
				}
				return i + 1, nil
			}
		}
	case style&(yaml.LiteralStyle|yaml.FoldedStyle) != 0:
	default:
		end := len(strings.TrimRight(line, "\r\n"))
		if i := strings.Index(line[start:], " #"); i >= 0 {
			end = start + i
		}
		for _, stop := range []string{",", "}", "]"} {
			if i := strings.Index(line[start:end], stop); i >= 0 && strings.ContainsAny(line[:start], "{[") {
				end = start + i
			}
		}
		return start + len(strings.TrimRight(line[start:end], " \t")), nil
	}
	return 0, ErrEditByHand
}

// insertEntry adds text as a new entry of the block mapping m. The entry
// goes before the first key, or after it when the first key shares its line
// with a sequence dash.
func insertEntry(data []byte, m *yaml.Node, text string) ([]byte, error) {
	if len(m.Content) == 0 || m.Style&yaml.FlowStyle != 0 {
		return nil, ErrEditByHand
	}
	first := m.Content[0]
	ls := lines(data)
	if first.Line < 1 || first.Line > len(ls) {
		return nil, ErrEditByHand
	}
	indent := first.Column - 1
	prefix := ls[first.Line-1][:indent]
	entry := indentLines(strings.Split(text, "\n"), indent)
	if strings.TrimSpace(prefix) == "" {
		return insertLines(data, first.Line-1, entry), nil
	}
	if v := m.Content[1]; v.Kind != yaml.ScalarNode || v.Line != first.Line {
		return nil, ErrEditByHand
	}
	return insertLines(data, first.Line, entry), nil
}

// insertLines inserts text after line n, counted from 1. n = 0 inserts at the
// start.
func insertLines(data []byte, n int, text string) []byte {
	ls := lines(data)
	if n > len(ls) {
		n = len(ls)
	}
	if n > 0 && !strings.HasSuffix(ls[n-1], "\n") {
		ls[n-1] += "\n"
	}
	out := strings.Join(ls[:n], "") + text + strings.Join(ls[n:], "")
	return []byte(out)
}

func appendTopLevel(data []byte, section, key string, block []string) []byte {
	out := string(data)
	if out != "" && !strings.HasSuffix(out, "\n") {
		out += "\n"
	}
	return []byte(out + "\n" + section + ":\n" + indentLines(append([]string{key + ":"}, indentBlock(block)...), 2))
}

func indentBlock(block []string) []string {
	out := make([]string, len(block))
	for i, l := range block {
		out[i] = "  " + l
	}
	return out
}

func indentLines(ls []string, n int) string {
	pad := strings.Repeat(" ", n)
	var b strings.Builder
	for _, l := range ls {
		if l == "" {
			continue
		}
		b.WriteString(pad + l + "\n")
	}
	return b.String()
}

// quote writes s as a YAML scalar that reads back as the same string.
func quote(s string) string {
	var n yaml.Node
	n.SetString(s)
	out, err := yaml.Dump(&n)
	if err != nil || strings.Contains(strings.TrimSpace(string(out)), "\n") {
		return strconv.Quote(s)
	}
	return strings.TrimSpace(string(out))
}

func AddProvider(data []byte, name string, p Provider) ([]byte, error) {
	if name == "" || strings.ContainsAny(name, ":#\n") {
		return nil, fmt.Errorf("%q is not a valid provider name", name)
	}
	block := []string{"url: " + quote(p.URL), "model: " + quote(p.Model)}
	if p.APIKeyEnv != "" {
		block = append(block, "api_key_env: "+quote(p.APIKeyEnv))
	}
	if p.Vision {
		block = append(block, "vision: true")
	}
	return AddEntry(data, []string{"providers"}, name, block)
}
