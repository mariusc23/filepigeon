package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mariusc23/filepigeon/internal/core"
)

func writeConfig(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestLoadFullConfig(t *testing.T) {
	downloads := t.TempDir()
	path := writeConfig(t, `
providers:
  local:
    url: http://localhost:1234/v1
    model: qwen3-8b
categories:
  Finance: receipts and invoices
  Manuals:
  images:
folders:
  - path: `+downloads+`
    provider: local
    rules: [installers, extensions]
    rename: "{date} {vendor}"
    settle: 5s
rules:
  installers:
    match: { ext: [dmg, pkg], age: ">7d" }
    action: trash
  bank:
    match: { source: chase.com, type: pdf }
    action: { move: "~/Finance/{created:yyyy}", rename: "{date} Chase" }
`)
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	if got := cfg.Categories; len(got) != 3 || got[0] != (core.Category{Name: "Finance", Description: "receipts and invoices"}) || got[1].Name != "Manuals" {
		t.Fatalf("categories %+v", got)
	}
	f, ok := cfg.Folder(downloads)
	if !ok || f.Mode != ModeReview || f.Dest != downloads || time.Duration(f.Settle) != 5*time.Second {
		t.Fatalf("folder %+v, %v", f, ok)
	}
	rules, err := cfg.FolderRules(f)
	if err != nil || len(rules) != 2 || !rules[0].Trash || rules[1].Category != "images" {
		t.Fatalf("rules %d, %v", len(rules), err)
	}
}

func TestExtensionsRuleUsesOnlyConfiguredCategories(t *testing.T) {
	cfg := &Config{Categories: Categories{{Name: "Finance"}, {Name: "images"}, {Name: "Documents"}}}
	rules, err := cfg.FolderRules(Folder{Rules: []string{"extensions"}})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, r := range rules {
		got = append(got, r.Category)
	}
	if strings.Join(got, ",") != "Documents,images" {
		t.Fatalf("categories %v", got)
	}
	if !rules[1].Match(core.File{Path: "/x/a.PNG"}) || rules[1].Match(core.File{Path: "/x/a.zip"}) {
		t.Fatal("images rule matches the wrong extensions")
	}

	defaults, _ := (&Config{}).FolderRules(Folder{Rules: []string{"extensions"}})
	if len(defaults) != len(core.DefaultCategories) {
		t.Fatalf("default categories gave %d rules", len(defaults))
	}
}

func TestValidateRejectsExtensionsWithoutKnownCategories(t *testing.T) {
	cfg, err := Load(writeConfig(t, "categories: [Finance, Taxes]\nfolders:\n  - path: "+t.TempDir()+"\n    rules: [extensions]\n"))
	if err != nil {
		t.Fatal(err)
	}
	if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), "rule extensions does nothing") {
		t.Fatalf("got %v", err)
	}
}

func TestWebAccessDefaultsToFullAndRejectsUnknownLevels(t *testing.T) {
	cfg, err := Load(writeConfig(t, ""))
	if err != nil || cfg.Web.Level() != AccessFull {
		t.Fatalf("empty config: %v %q", err, cfg.Web.Level())
	}
	cfg, err = Load(writeConfig(t, "web:\n  access: admin\n"))
	if err != nil {
		t.Fatal(err)
	}
	if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), "web: access must be one of full, review, read") {
		t.Fatalf("got %v", err)
	}
}

func TestLoadAcceptsEmptyAndCommentOnlyFiles(t *testing.T) {
	for _, body := range []string{"", "# nothing yet\n"} {
		cfg, err := Load(writeConfig(t, body))
		if err != nil || len(cfg.Folders) != 0 || cfg.Validate() != nil {
			t.Errorf("%q: %+v, %v", body, cfg, err)
		}
	}
}

func TestCopyAndRecursiveNeedDestOutsideTheFolder(t *testing.T) {
	cases := []struct {
		f    Folder
		fail bool
	}{
		{Folder{Path: "/a", Dest: "/a"}, false},
		{Folder{Path: "/a", Dest: "/a/Sorted"}, false},
		{Folder{Path: "/a", Dest: "/a", Copy: true}, true},
		{Folder{Path: "/a", Dest: "/a/Sorted", Recursive: true}, true},
		{Folder{Path: "/a", Dest: "/ab", Copy: true, Recursive: true}, false},
		{Folder{Path: "/a/b", Dest: "/a", Copy: true}, false},
	}
	for _, c := range cases {
		if err := c.f.CheckLayout(); (err != nil) != c.fail {
			t.Errorf("%+v: %v", c.f, err)
		}
	}
}

func TestLoadRejectsUnknownFields(t *testing.T) {
	for _, body := range []string{
		"folders:\n  - path: /tmp\n    moed: auto\n",
		"rules:\n  r:\n    match: { ext: pdf }\n    action: { mvoe: /x }\n",
	} {
		if _, err := Load(writeConfig(t, body)); err == nil {
			t.Errorf("Load accepted %q", body)
		}
	}
}

func TestValidateReportsEveryProblem(t *testing.T) {
	cfg, err := Load(writeConfig(t, `
folders:
  - path: /does/not/exist
    mode: yolo
    schedule: "every day"
    provider: missing
    rules: [nope]
    rename: "{broken"
rules:
  empty:
    action: trash
`))
	if err != nil {
		t.Fatal(err)
	}
	err = cfg.Validate()
	for _, want := range []string{"not a folder", `mode must be`, `unknown provider "missing"`, `unknown rule "nope"`, "rename:", "schedule:", "rule empty: match is empty"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("error does not contain %q: %v", want, err)
		}
	}
}

func compile(t *testing.T, m Match) func(core.File) bool {
	t.Helper()
	r, err := Rule{Match: m, Action: RuleAction{Category: "X"}}.Compile("test")
	if err != nil {
		t.Fatal(err)
	}
	return r.Match
}

func TestMatchers(t *testing.T) {
	old := time.Now().Add(-10 * 24 * time.Hour)
	file := core.File{
		Path:    "/in/Screenshot 2026-12-01.PNG",
		Size:    2_500_000,
		ModTime: old,
		Type:    "image/png",
		Source:  "https://secure.chase.com/statements/1",

		Screenshot: true,
	}
	yes, no := true, false
	cases := []struct {
		name  string
		match Match
		want  bool
	}{
		{"ext ignores case and dot", Match{Ext: StringList{"png"}}, true},
		{"type alias", Match{Type: StringList{"image"}}, true},
		{"type wildcard", Match{Type: StringList{"video/*"}}, false},
		{"name glob ignores case", Match{Name: StringList{"screenshot *"}}, true},
		{"source subdomain", Match{Source: StringList{"chase.com"}}, true},
		{"source other host", Match{Source: StringList{"hase.com"}}, false},
		{"size above", Match{Size: ">2MB"}, true},
		{"size below", Match{Size: "<2MiB"}, false},
		{"age default is at least", Match{Age: "7d"}, true},
		{"age below", Match{Age: "<1w"}, false},
		{"all conditions must hold", Match{Ext: StringList{"png"}, Size: ">1GB"}, false},
		{"screenshot", Match{Screenshot: &yes}, true},
		{"not a screenshot", Match{Screenshot: &no}, false},
	}
	for _, c := range cases {
		if got := compile(t, c.match)(file); got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}

func TestCompileRejectsBadRules(t *testing.T) {
	ext := Match{Ext: StringList{"pdf"}}
	for name, r := range map[string]Rule{
		"no action":         {Match: ext},
		"trash and move":    {Match: ext, Action: RuleAction{Trash: true, Move: "/x"}},
		"keep and rename":   {Match: ext, Action: RuleAction{Keep: true, Rename: "{date}"}},
		"move and category": {Match: ext, Action: RuleAction{Move: "/x", Category: "Y"}},
		"category path":     {Match: ext, Action: RuleAction{Category: "../x"}},
		"bad type":          {Match: Match{Type: StringList{"spreadsheet"}}, Action: RuleAction{Trash: true}},
		"bad size":          {Match: Match{Size: ">10 parsecs"}, Action: RuleAction{Trash: true}},
		"bad template":      {Match: ext, Action: RuleAction{Rename: "{x"}},
	} {
		if _, err := r.Compile(name); err == nil {
			t.Errorf("%s: compiled", name)
		}
	}
}

func TestCategoryRulesNeedAKnownCategoryAndAProvider(t *testing.T) {
	dir := t.TempDir()
	rules := `
categories: [Finance, Images]
rules:
  finance:
    match: { category: Finance }
    action: { move: "~/Finance/{date:yyyy}" }
  typo:
    match: { category: Finanse, ext: pdf }
    action: trash
`
	cfg, err := Load(writeConfig(t, rules+"folders:\n  - path: "+dir+"\n    rules: [finance]\n"))
	if err != nil {
		t.Fatal(err)
	}
	err = cfg.Validate()
	for _, want := range []string{`rule typo: category "Finanse" is not in categories`, "rule finance matches on category, so the folder needs a provider"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("error does not contain %q: %v", want, err)
		}
	}

	rule, err := cfg.Rules["finance"].Compile("finance")
	if err != nil || !rule.Match(core.File{Path: "/x/a.bin"}) || len(rule.ModelCategories) != 1 {
		t.Fatalf("compiled %+v, %v", rule, err)
	}
}

func TestParseSchedule(t *testing.T) {
	for spec, ok := range map[string]bool{"": true, "@daily": true, "@every 1h": true, "0 9 * * 1": true, "daily": false} {
		_, err := Folder{Schedule: spec}.ParseSchedule()
		if (err == nil) != ok {
			t.Errorf("%q: %v", spec, err)
		}
	}
}

func TestKeepActionParsesCompilesAndWritesBack(t *testing.T) {
	cfg, err := Parse("config.yaml", []byte("rules:\n  other:\n    match: { ext: pdf }\n    action: keep\n"))
	if err != nil {
		t.Fatal(err)
	}
	r := cfg.Rules["other"]
	if !r.Action.Keep || r.Action.Trash {
		t.Fatalf("action %+v", r.Action)
	}
	compiled, err := r.Compile("other")
	if err != nil || !compiled.Keep {
		t.Fatalf("compiled %+v, %v", compiled, err)
	}
	if got := actionFlow(r.Action); got != "keep" {
		t.Fatalf("actionFlow = %q", got)
	}
	if _, err := Parse("config.yaml", []byte("rules:\n  other:\n    match: { ext: pdf }\n    action: stay\n")); err == nil {
		t.Fatal("an unknown scalar action parsed")
	}
}
