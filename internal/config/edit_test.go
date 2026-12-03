package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const editBase = `# my config

providers:
  local:
    url: http://localhost:1234/v1   # LM Studio
    model: "qwen3-8b"

folders:
  - path: ~/Downloads
    mode: review                   # review or auto
    rules: [extensions]

  - path: ~/Desktop
    rules: [extensions]
`

func TestSetScalarKeepsLayout(t *testing.T) {
	out, err := SetScalar([]byte(editBase), []any{"folders", 0, "mode"}, "auto")
	if err != nil {
		t.Fatal(err)
	}
	want := strings.Replace(editBase, "mode: review                   # review", "mode: auto                     # review", 1)
	if string(out) != want {
		t.Fatalf("got:\n%s", out)
	}
}

func TestSetScalarAddsMissingKey(t *testing.T) {
	out, err := SetScalar([]byte(editBase), []any{"folders", 1, "mode"}, "auto")
	if err != nil {
		t.Fatal(err)
	}
	want := strings.Replace(editBase, "  - path: ~/Desktop\n", "  - path: ~/Desktop\n    mode: auto\n", 1)
	if string(out) != want {
		t.Fatalf("got:\n%s", out)
	}
}

func TestSetScalarQuotedAndQuotesWhenNeeded(t *testing.T) {
	out, err := SetScalar([]byte(editBase), []any{"providers", "local", "model"}, "a: b")
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := Parse("x", out)
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.Providers["local"].Model; got != "a: b" {
		t.Fatalf("model = %q\n%s", got, out)
	}
	if !strings.Contains(string(out), "# LM Studio") {
		t.Fatalf("comment lost:\n%s", out)
	}
}

func TestSetScalarRejectsNonScalar(t *testing.T) {
	if _, err := SetScalar([]byte(editBase), []any{"folders", 0, "rules"}, "x"); err == nil {
		t.Fatal("want error")
	}
}

func TestAddEntry(t *testing.T) {
	block := []string{"url: http://localhost:11434/v1", "model: llama3"}
	cases := map[string]string{
		"existing mapping": editBase,
		"empty mapping":    "providers:\n  # none yet\n\nfolders: []\n",
		"missing mapping":  "folders: []\n",
	}
	for name, base := range cases {
		t.Run(name, func(t *testing.T) {
			out, err := AddEntry([]byte(base), []string{"providers"}, "ollama", block)
			if err != nil {
				t.Fatal(err)
			}
			cfg, err := Parse("x", out)
			if err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			if p := cfg.Providers["ollama"]; p.Model != "llama3" || p.URL != "http://localhost:11434/v1" {
				t.Fatalf("providers = %+v\n%s", cfg.Providers, out)
			}
			if !strings.Contains(string(out), strings.Split(base, "\n")[0]) {
				t.Fatalf("lost first line:\n%s", out)
			}
		})
	}
	if _, err := AddEntry([]byte(editBase), []string{"providers"}, "local", block); err == nil {
		t.Fatal("want error for a duplicate key")
	}
	if _, err := AddEntry([]byte("providers: {}\n"), []string{"providers"}, "x", block); !errors.Is(err, ErrEditByHand) {
		t.Fatalf("flow mapping: %v", err)
	}
}

func TestSave(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("folders: []\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	old, _ := os.ReadFile(path)
	if _, err := Save(path, []byte("folders: [\n"), Version(old)); err == nil {
		t.Fatal("want parse error")
	}
	if _, err := Save(path, []byte("bogus: 1\n"), Version(old)); err == nil {
		t.Fatal("want unknown field error")
	}
	if _, err := Save(path, []byte("rules: {}\n"), "stale"); !errors.Is(err, ErrChanged) {
		t.Fatalf("stale version: %v", err)
	}
	next := []byte("# kept\nrules: {}\n")
	if _, err := Save(path, next, Version(old)); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(path); string(got) != string(next) {
		t.Fatalf("file = %q", got)
	}
	if bak, _ := os.ReadFile(path + ".bak"); string(bak) != string(old) {
		t.Fatalf("bak = %q", bak)
	}
	entries, _ := os.ReadDir(filepath.Dir(path))
	if len(entries) != 2 {
		t.Fatalf("left temp files: %v", entries)
	}
}
