package config

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/mariusc23/filepigeon/internal/core"
)

func TestEveryConfigKeyHasADescription(t *testing.T) {
	_, missing := describe(reflect.TypeFor[Config](), "")
	if len(missing) > 0 {
		t.Fatalf("add these keys to docs in reference.go: %s", strings.Join(missing, ", "))
	}
}

func TestEveryDescriptionNamesAConfigKey(t *testing.T) {
	seen := map[string]bool{}
	var walk func(prefix string, fields []Field)
	walk = func(prefix string, fields []Field) {
		for _, f := range fields {
			path := strings.TrimPrefix(prefix+"."+f.Key, ".")
			seen[path] = true
			walk(path, f.Fields)
		}
	}
	walk("", Reference().Fields)
	for path := range docs {
		if !seen[path] {
			t.Errorf("docs has %s, but the config has no such key", path)
		}
	}
}

func TestEveryPlaceholderHasADescription(t *testing.T) {
	for _, p := range Reference().Placeholders {
		if p.Doc == "" {
			t.Errorf("placeholder %s has no description", p.Name)
		}
	}
	for name := range placeholderDocs {
		if !slices.Contains(core.BuiltinFields, name) {
			t.Errorf("placeholderDocs has %s, but core.BuiltinFields does not", name)
		}
	}
}

func TestReferenceValuesPassValidation(t *testing.T) {
	dir := t.TempDir()
	find := func(path ...string) Field {
		fields := Reference().Fields
		var f Field
		for _, k := range path {
			i := slices.IndexFunc(fields, func(f Field) bool { return f.Key == k })
			if i < 0 {
				t.Fatalf("no field %s", strings.Join(path, "."))
			}
			f, fields = fields[i], fields[i].Fields
		}
		return f
	}
	for _, mode := range find("folders", "mode").Values {
		cfg := &Config{Folders: []Folder{{Path: dir, Dest: dir, Mode: mode}}}
		if err := cfg.Validate(); err != nil {
			t.Errorf("mode %s: %v", mode, err)
		}
	}
	for _, access := range find("web", "access").Values {
		cfg := &Config{Web: Web{Access: access}}
		if err := cfg.Validate(); err != nil {
			t.Errorf("access %s: %v", access, err)
		}
	}
	for _, typ := range find("rules", "match", "type").Values {
		r := Rule{Match: Match{Type: StringList{typ}}, Action: RuleAction{Trash: true}}
		if _, err := r.Compile("t"); err != nil {
			t.Errorf("type %s: %v", typ, err)
		}
	}
	if got := find("rules", "match", "age").Kind; got != "compare" {
		t.Errorf("age kind = %s", got)
	}
}
