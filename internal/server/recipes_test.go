package server

import (
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"testing"
)

func TestListRecipes(t *testing.T) {
	f := newFixture(t)
	code, body := f.do(t, "GET", "/api/recipes", "", bearer)
	if code != http.StatusOK {
		t.Fatalf("recipes: %d %s", code, body)
	}
	var rs []RecipeInfo
	if err := json.Unmarshal([]byte(body), &rs); err != nil {
		t.Fatal(err)
	}
	if len(rs) < 8 || rs[0].FolderDir == "" || rs[0].YAML == "" || rs[0].Sum == "" {
		t.Fatalf("recipes %s", body)
	}
}

func TestAddRecipeChangesTheTextAndSavesNothing(t *testing.T) {
	f := newFixture(t)
	dir := t.TempDir()
	before, _ := os.ReadFile(f.cfgPath)
	yaml := "folders: []\n"
	req := map[string]any{"name": "installers", "yaml": yaml, "folder": dir}
	code, body := f.do(t, "POST", "/api/recipes/add", jsonBody(t, req), bearer)
	if code != http.StatusOK {
		t.Fatalf("add: %d %s", code, body)
	}
	var res RecipeAddResult
	if err := json.Unmarshal([]byte(body), &res); err != nil {
		t.Fatal(err)
	}
	if !res.New || !res.Changed || res.Folder != dir || len(res.Rules) != 2 || !strings.Contains(res.YAML, "# recipe installers v1") {
		t.Fatalf("result %+v", res)
	}
	if after, _ := os.ReadFile(f.cfgPath); string(after) != string(before) {
		t.Fatal("adding a recipe saved the config")
	}

	req = map[string]any{"name": "receipts", "yaml": yaml, "folder": dir}
	if code, body := f.do(t, "POST", "/api/recipes/add", jsonBody(t, req), bearer); code != http.StatusUnprocessableEntity || !strings.Contains(body, "needs the model") {
		t.Fatalf("receipts without a provider: %d %s", code, body)
	}
	req = map[string]any{"name": "nope", "yaml": yaml}
	if code, _ := f.do(t, "POST", "/api/recipes/add", jsonBody(t, req), bearer); code != http.StatusNotFound {
		t.Fatalf("unknown recipe: %d", code)
	}
}
