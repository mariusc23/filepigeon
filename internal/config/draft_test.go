package config

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mariusc23/filepigeon/internal/core"
)

func invoiceDraft(folder string) Draft {
	return Draft{
		Categories: []core.Category{{Name: "Finance", Description: "invoices, receipts"}},
		Rules: []DraftRule{{
			Name: "invoices",
			Why:  "PDFs with invoice in the name.\nOne per year.",
			Rule: Rule{
				Match:  Match{Ext: StringList{"pdf"}, Name: StringList{"*invoice*"}},
				Action: RuleAction{Move: "Finance/{modified:yyyy}", Tag: StringList{"Tax 2026"}},
			},
		}},
		Folders: []DraftFolder{{Path: folder, Rules: []string{"invoices", "extensions"}}},
	}
}

func mustMergeValid(t *testing.T, base string, d Draft, opts MergeOptions) (string, *Config, Draft) {
	t.Helper()
	out, got, err := Merge([]byte(base), d, opts)
	if err != nil {
		t.Fatalf("merge: %v", err)
	}
	cfg, err := Parse("x", out)
	if err != nil {
		t.Fatalf("parse: %v\n%s", err, out)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("validate: %v\n%s", err, out)
	}
	return string(out), cfg, got
}

func TestMergeIntoStarterConfig(t *testing.T) {
	dir := t.TempDir()
	starter, err := Render(InitOptions{Now: time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC)})
	if err != nil {
		t.Fatal(err)
	}
	out, cfg, got := mustMergeValid(t, string(starter), invoiceDraft(dir), MergeOptions{})
	for _, keep := range []string{"# The LLM may only answer", "#   match: { source: chase.com, type: pdf }", "  # - path: \"{downloads}\""} {
		if !strings.Contains(out, keep) {
			t.Errorf("lost %q:\n%s", keep, out)
		}
	}
	f, ok := cfg.Folder(dir)
	if !ok || f.Mode != ModeReview || !slices.Equal(f.Rules, []string{"invoices", "extensions"}) {
		t.Fatalf("folder = %+v, %v\n%s", f, ok, out)
	}
	r := cfg.Rules["invoices"]
	if r.Action.Move != "Finance/{modified:yyyy}" || !slices.Equal(r.Action.Tag, []string{"Tax 2026"}) {
		t.Fatalf("rule = %+v", r)
	}
	if !strings.Contains(out, "  # PDFs with invoice in the name. One per year.\n  invoices:\n") {
		t.Fatalf("no comment above the rule:\n%s", out)
	}
	if len(got.Categories) != 0 {
		t.Fatalf("Finance is in the starter; got %v", got.Categories)
	}
	if !got.Folders[0].New {
		t.Fatal("folder should be new")
	}
}

func TestMergeWritesDefaultCategories(t *testing.T) {
	dir := t.TempDir()
	out, cfg, _ := mustMergeValid(t, "folders: []\n", invoiceDraft(dir), MergeOptions{})
	names := categoryNames(cfg.CategoryList())
	for _, want := range []string{"Documents", "Images", "Finance"} {
		if !slices.Contains(names, want) {
			t.Fatalf("categories = %v\n%s", names, out)
		}
	}
	if cfg.CategoryList()[0].Description == "" {
		t.Fatalf("default categories lost their descriptions:\n%s", out)
	}
}

func TestMergeCategoryLayouts(t *testing.T) {
	cases := map[string]string{
		"flow list":  "categories: [Documents, Images]   # mine\n",
		"block list": "categories:\n  - Documents\n  - Images\n",
		"mapping":    "categories:\n  Documents: text\n  Images: pictures\n",
	}
	for name, base := range cases {
		t.Run(name, func(t *testing.T) {
			out, cfg, _ := mustMergeValid(t, base, Draft{Categories: []core.Category{{Name: "Finance", Description: "money"}}}, MergeOptions{})
			if got := categoryNames(cfg.CategoryList()); !slices.Equal(got, []string{"Documents", "Images", "Finance"}) {
				t.Fatalf("categories = %v\n%s", got, out)
			}
			if name == "flow list" && !strings.Contains(out, "# mine") {
				t.Fatalf("lost comment:\n%s", out)
			}
		})
	}
}

func TestMergeAppendsFolderAfterLastItem(t *testing.T) {
	dir := t.TempDir()
	base := strings.ReplaceAll(editBase, "~/Downloads", dir)
	base = strings.ReplaceAll(base, "~/Desktop", filepath.Join(dir, "d"))
	if err := os.Mkdir(filepath.Join(dir, "d"), 0o755); err != nil {
		t.Fatal(err)
	}
	other := t.TempDir()
	out, cfg, _ := mustMergeValid(t, base, invoiceDraft(other), MergeOptions{})
	if !strings.HasPrefix(out, base[:len(base)-1]) {
		t.Fatalf("changed the existing text:\n%s", out)
	}
	if !strings.Contains(out, "    rules: [extensions]\n\n  - path: ") {
		t.Fatalf("new folder is not after a blank line:\n%s", out)
	}
	if len(cfg.Folders) != 3 || cfg.Folders[2].Path != other {
		t.Fatalf("folders = %+v", cfg.Folders)
	}
}

func TestMergeChangesExistingFolder(t *testing.T) {
	dir := t.TempDir()
	base := "folders:\n  - path: " + dir + "\n    mode: auto\n    rules: [extensions]   # sort by type\n"
	out, cfg, got := mustMergeValid(t, base, invoiceDraft(dir), MergeOptions{})
	f := cfg.Folders[0]
	if f.Mode != ModeAuto || !slices.Equal(f.Rules, []string{"invoices", "extensions"}) {
		t.Fatalf("folder = %+v\n%s", f, out)
	}
	if !strings.Contains(out, "rules: [invoices, extensions] # sort by type") {
		t.Fatalf("comment not kept:\n%s", out)
	}
	if got.Folders[0].New {
		t.Fatal("folder is not new")
	}
	if strings.Contains(string(got.YAML()), "mode:") {
		t.Fatalf("section of a changed folder shows its mode:\n%s", got.YAML())
	}
}

func TestMergeRuleNames(t *testing.T) {
	dir := t.TempDir()
	base := "folders:\n  - path: " + dir + "\n    rules: [invoices]\nrules:\n  invoices:\n    match: { ext: pdf }\n    action: trash\n"

	out, cfg, got := mustMergeValid(t, base, invoiceDraft(dir), MergeOptions{})
	if !cfg.Rules["invoices"].Action.Trash || cfg.Rules["invoices-2"].Action.Move == "" {
		t.Fatalf("want the old rule kept and the draft as invoices-2:\n%s", out)
	}
	if !slices.Equal(cfg.Folders[0].Rules, []string{"invoices-2", "extensions"}) || got.Rules[0].Name != "invoices-2" {
		t.Fatalf("folder rules = %v", cfg.Folders[0].Rules)
	}

	out, cfg, _ = mustMergeValid(t, base, invoiceDraft(dir), MergeOptions{Replace: true})
	if cfg.Rules["invoices"].Action.Trash || len(cfg.Rules) != 1 {
		t.Fatalf("want the rule replaced:\n%s", out)
	}

	same := Draft{Rules: []DraftRule{{Name: "invoices", Rule: cfg.Rules["invoices"]}}}
	_, got, err := Merge([]byte(out), same, MergeOptions{})
	if err != nil || len(got.Rules) != 0 {
		t.Fatalf("an equal rule should be dropped: %v %+v", err, got.Rules)
	}

	for _, bad := range []string{"", "has space", "a:b", "-x"} {
		d := Draft{Rules: []DraftRule{{Name: bad, Rule: cfg.Rules["invoices"]}}}
		if _, _, err := Merge([]byte(base), d, MergeOptions{}); err == nil {
			t.Errorf("name %q: want error", bad)
		}
	}
	d := Draft{Rules: []DraftRule{{Name: "extensions", Rule: cfg.Rules["invoices"]}}}
	if _, got, _ := Merge([]byte(base), d, MergeOptions{}); got.Rules[0].Name != "extensions-2" {
		t.Fatalf("a rule may not take the name of a built-in rule: %+v", got.Rules)
	}
}

func TestMergeFlowMappingNeedsEditor(t *testing.T) {
	_, _, err := Merge([]byte("rules: { a: { match: { ext: pdf }, action: trash } }\n"), invoiceDraft(t.TempDir()), MergeOptions{})
	if !errors.Is(err, ErrEditByHand) {
		t.Fatalf("err = %v", err)
	}
}

func TestFlowScalarRoundTrip(t *testing.T) {
	for _, s := range []string{"pdf", "7z", "123", "yes", "a, b", "Finance/{date:yyyy}", "*invoice*", `quote"d`, "Ünïcode name", "#x"} {
		d := Draft{Rules: []DraftRule{{Name: "r", Rule: Rule{Match: Match{Name: StringList{s}}, Action: RuleAction{Move: s}}}}}
		cfg, err := Parse("x", d.YAML())
		if err != nil {
			t.Fatalf("%q: %v\n%s", s, err, d.YAML())
		}
		r := cfg.Rules["r"]
		if r.Action.Move != s || len(r.Match.Name) != 1 || r.Match.Name[0] != s {
			t.Fatalf("%q came back as %+v\n%s", s, r, d.YAML())
		}
	}
}

func TestMergeAddRulesKeepsTheRulesOfTheFolder(t *testing.T) {
	dir := t.TempDir()
	base := "folders:\n  - path: " + dir + "\n    rules: [invoices, extensions]\nrules:\n  invoices:\n    match: { ext: pdf }\n    action: trash\n"
	d := invoiceDraft(dir)
	d.Folders[0].Rules = []string{"invoices"}
	d.Folders[0].AddRules = true
	out, cfg, _ := mustMergeValid(t, base, d, MergeOptions{})
	if want := []string{"invoices", "invoices-2", "extensions"}; !slices.Equal(cfg.Folders[0].Rules, want) {
		t.Fatalf("folder rules = %v, want %v\n%s", cfg.Folders[0].Rules, want, out)
	}
}
