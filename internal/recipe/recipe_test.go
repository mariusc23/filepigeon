package recipe

import (
	"io/fs"
	"path"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/mariusc23/filepigeon/internal/config"
	"github.com/mariusc23/filepigeon/recipes"
)

func TestBuiltinRecipesPassTheirFixtures(t *testing.T) {
	rs, err := LoadDir(recipes.FS, Builtin)
	if err != nil {
		t.Fatal(err)
	}
	if len(rs) < 8 {
		t.Fatalf("%d built-in recipes", len(rs))
	}
	for _, r := range rs {
		t.Run(r.Name, func(t *testing.T) {
			data, err := fs.ReadFile(recipes.FS, path.Join(r.Name, Test))
			if err != nil {
				t.Fatalf("every built-in recipe needs %s: %v", Test, err)
			}
			failures, err := RunFixtures(r, data)
			if err != nil {
				t.Fatal(err)
			}
			for _, f := range failures {
				t.Error(f)
			}
		})
	}
}

const sample = `name: invoices
description: Files invoices.
version: 2
params:
  - name: dest
    description: Where invoices go.
    default: Finance
folder:
  path: "{downloads}"
  rules: [invoices]
rules:
  invoices:
    why: The name says invoice.
    match: { ext: pdf, name: "*invoice*" }
    action: { move: "${dest}/{created:yyyy}" }
`

func TestParseChecksTheRecipe(t *testing.T) {
	r, err := Parse([]byte(sample), "test")
	if err != nil {
		t.Fatal(err)
	}
	if r.Rules["invoices"].Action.Move != "Finance/{created:yyyy}" || r.NeedsModel || len(r.Sum) != 64 {
		t.Fatalf("recipe %+v", r)
	}
	for bad, want := range map[string]string{
		strings.Replace(sample, "${dest}", "${nope}", 1):                           "unknown parameters ${nope}",
		strings.Replace(sample, "rules: [invoices]", "rules: [other]", 1):          `rule "other"`,
		strings.Replace(sample, "name: invoices", "name: Invoices", 1):             "lowercase",
		strings.Replace(sample, "version: 2", "version: 0", 1):                     "version",
		strings.Replace(sample, "ext: pdf,", "ext: pdf, color: red,", 1):           "color",
		strings.Replace(sample, "description: Files invoices.", "description:", 1): "description",
		sample + "platforms: [plan9]\n":                                            "unknown platform",
		sample + "tags: [Finance]\n":                                               `tag "Finance"`,
		sample + "tags: [a, b, c, d, e, f, g]\n":                                   "7 tags",
	} {
		if _, err := Parse([]byte(bad), "test"); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("want an error with %q, got %v", want, err)
		}
	}
}

func TestAddCopiesTheRecipeWithItsSource(t *testing.T) {
	dir := t.TempDir()
	r, err := Parse([]byte(sample), "https://example.org/recipes")
	if err != nil {
		t.Fatal(err)
	}
	base := "folders:\n  - path: " + dir + "\n    mode: auto\n    rules: [extensions]\n"
	out, d, err := Add([]byte(base), r, AddOptions{Folder: dir, Params: map[string]string{"dest": "Bills"}})
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Parse("", out)
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.Folders[0].Rules; !slices.Equal(got, []string{"invoices", "extensions"}) {
		t.Fatalf("folder rules %v\n%s", got, out)
	}
	if cfg.Rules["invoices"].Action.Move != "Bills/{created:yyyy}" || cfg.Folders[0].Mode != config.ModeAuto {
		t.Fatalf("config:\n%s", out)
	}
	if !strings.Contains(string(out), "# recipe invoices v2 from https://example.org/recipes (sha256 "+r.Sum[:12]+"): The name says invoice.") {
		t.Fatalf("no source comment:\n%s", out)
	}
	if len(d.Rules) != 1 || d.Folders[0].New {
		t.Fatalf("draft %+v", d)
	}

	if _, _, err := Add([]byte(base), r, AddOptions{Folder: dir, Params: map[string]string{"nope": "x"}}); err == nil {
		t.Fatal("an unknown parameter must fail")
	}
}

func TestAddNeedsAProviderForAModelRecipe(t *testing.T) {
	dir := t.TempDir()
	model := strings.Replace(sample, `name: "*invoice*"`, "category: Finance", 1) + "categories:\n  Finance: invoices\n"
	r, err := Parse([]byte(model), Builtin)
	if err != nil {
		t.Fatal(err)
	}
	if !r.NeedsModel {
		t.Fatal("a category rule needs the model")
	}
	if _, _, err := Add([]byte("folders: []\n"), r, AddOptions{Folder: dir}); err == nil || !strings.Contains(err.Error(), "needs the model") {
		t.Fatalf("err %v", err)
	}
	withProvider := "providers:\n  local:\n    url: http://127.0.0.1:1234/v1\n    model: m\nfolders: []\n"
	out, _, err := Add([]byte(withProvider), r, AddOptions{Folder: dir})
	if err != nil {
		t.Fatal(err)
	}
	cfg, _ := config.Parse("", out)
	if f := cfg.Folders[0]; f.Provider != "local" || f.Mode != config.ModeReview {
		t.Fatalf("folder %+v\n%s", f, out)
	}
	if strings.Contains(string(out), "sha256") {
		t.Fatalf("a built-in recipe needs no checksum in the comment:\n%s", out)
	}
}

func TestTagsGoIntoTheRecipeAndTheIndex(t *testing.T) {
	r, err := Parse([]byte(sample+"tags: [finance, documents]\n"), "test")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(r.Tags, []string{"finance", "documents"}) {
		t.Fatalf("tags %v", r.Tags)
	}
	idx, err := BuildIndex(fstest.MapFS{
		"invoices/" + File: {Data: []byte(sample + "tags: [finance]\n")},
		"invoices/" + Test: {Data: []byte("files: []\n")},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(idx.Recipes) != 1 || !slices.Equal(idx.Recipes[0].Tags, []string{"finance"}) {
		t.Fatalf("index %+v", idx)
	}
}

func TestAddWritesANewProviderOnlyWhenTheFolderNeedsOne(t *testing.T) {
	dir := t.TempDir()
	model := strings.Replace(sample, `name: "*invoice*"`, "category: Finance", 1) + "categories:\n  Finance: invoices\n"
	r, err := Parse([]byte(model), Builtin)
	if err != nil {
		t.Fatal(err)
	}
	ollama := &NamedProvider{Name: "ollama", Provider: config.Provider{URL: "http://localhost:11434/v1", Model: "qwen3:8b"}}

	out, _, err := Add([]byte("folders: []\n"), r, AddOptions{Folder: dir, NewProvider: ollama})
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Parse("", out)
	if err != nil {
		t.Fatal(err)
	}
	if p := cfg.Providers["ollama"]; p.Model != "qwen3:8b" || cfg.Folders[0].Provider != "ollama" {
		t.Fatalf("config:\n%s", out)
	}

	again, _, err := Add(out, r, AddOptions{Folder: dir, NewProvider: ollama})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(again), "ollama:") != 1 {
		t.Fatalf("the provider is in the config twice:\n%s", again)
	}

	withFolder := "providers:\n  local:\n    url: http://127.0.0.1:1234/v1\n    model: m\nfolders:\n  - path: " + dir + "\n    provider: local\n    rules: [extensions]\n"
	out, _, err = Add([]byte(withFolder), r, AddOptions{Folder: dir, NewProvider: ollama})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), "ollama") {
		t.Fatalf("a folder with a provider needs no new one:\n%s", out)
	}
}
