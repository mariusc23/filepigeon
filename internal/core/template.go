package core

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

type Template struct {
	raw   string
	parts []templatePart
}

type templatePart struct {
	literal string
	field   string
	format  string
}

func ParseTemplate(s string) (Template, error) {
	t := Template{raw: s}
	for s != "" {
		open := strings.IndexByte(s, '{')
		if open < 0 {
			open = len(s)
		}
		if lit := s[:open]; lit != "" {
			if strings.ContainsRune(lit, '}') {
				return Template{}, fmt.Errorf("template %q: unexpected }", t.raw)
			}
			t.parts = append(t.parts, templatePart{literal: lit})
		}
		if open == len(s) {
			break
		}
		end := strings.IndexByte(s[open:], '}')
		if end < 0 {
			return Template{}, fmt.Errorf("template %q: missing }", t.raw)
		}
		field, format, _ := strings.Cut(s[open+1:open+end], ":")
		field = strings.TrimSpace(field)
		if field == "" || strings.ContainsAny(field, "{ ") {
			return Template{}, fmt.Errorf("template %q: bad field %q", t.raw, field)
		}
		t.parts = append(t.parts, templatePart{field: field, format: strings.TrimSpace(format)})
		s = s[open+end+1:]
	}
	return t, nil
}

func MustTemplate(s string) Template {
	t, err := ParseTemplate(s)
	if err != nil {
		panic(err)
	}
	return t
}

func (t Template) String() string { return t.raw }

func (t Template) IsZero() bool { return t.raw == "" }

func (t Template) Fields() []string {
	var fields []string
	for _, p := range t.parts {
		if p.field != "" && !slices.Contains(fields, p.field) {
			fields = append(fields, p.field)
		}
	}
	return fields
}

type Values map[string]string

var BuiltinFields = []string{"name", "ext", "category", "created", "modified", "now", "source", "taken"}

func builtinValues(f File, category string, now time.Time) Values {
	return Values{
		"name":     f.Stem(),
		"ext":      strings.TrimPrefix(f.Ext(), "."),
		"category": category,
		"created":  f.AddedOrModified().Format(time.DateOnly),
		"modified": f.ModTime.Format(time.DateOnly),
		"now":      now.Format(time.DateOnly),
		"source":   f.SourceHost(),
	}
}

// The longer token comes first, because the replacer tries them in order.
var dateLayout = []string{"yyyy", "2006", "yy", "06", "mm", "01", "dd", "02"}

var dateTokens = strings.NewReplacer(dateLayout...)

func DateTokens() []string {
	var out []string
	for i := 0; i < len(dateLayout); i += 2 {
		out = append(out, dateLayout[i])
	}
	return out
}

func (t Template) Render(v Values) (string, bool) {
	var b strings.Builder
	for _, p := range t.parts {
		if p.field == "" {
			b.WriteString(p.literal)
			continue
		}
		val := cleanValue(v[p.field])
		if val == "" {
			return "", false
		}
		if p.format != "" {
			d, err := time.Parse(time.DateOnly, val)
			if err != nil {
				return "", false
			}
			val = d.Format(dateTokens.Replace(p.format))
		}
		b.WriteString(val)
	}
	return b.String(), true
}

// cleanValue makes a value safe to put in a path. Values come from the model,
// which reads file contents, so a value must not become "..", "~" or a
// hidden name.
func cleanValue(s string) string {
	s = strings.Map(func(r rune) rune {
		switch {
		case r == '/' || r == '\\' || r == ':':
			return '-'
		case unicode.IsControl(r):
			return ' '
		}
		return r
	}, s)
	return strings.TrimLeft(strings.Join(strings.Fields(s), " "), ".~ ")
}

const maxNameBytes = 200

// cleanName shortens the stem, not the extension, so that the file keeps its
// type.
func cleanName(stem, ext string) (string, bool) {
	stem = strings.TrimSpace(stem)
	for len(stem)+len(ext) > maxNameBytes && stem != "" {
		_, size := utf8.DecodeLastRuneInString(stem)
		stem = stem[:len(stem)-size]
	}
	stem = strings.TrimSpace(stem)
	if stem == "" {
		return "", false
	}
	return pathElem(stem + ext)
}

func pathElem(s string) (string, bool) {
	s = strings.TrimSpace(s)
	if s == "" || s == "." || s == ".." || strings.ContainsAny(s, `/\`) || strings.ContainsRune(s, 0) {
		return "", false
	}
	return s, true
}

func resolveDir(dir, base string) string {
	if dir == "~" || strings.HasPrefix(dir, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			dir = filepath.Join(home, dir[1:])
		}
	}
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(base, dir)
	}
	return filepath.Clean(dir)
}
