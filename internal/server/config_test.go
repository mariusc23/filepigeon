package server

import (
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/mariusc23/filepigeon/internal/config"
)

func (f *fixture) config(t *testing.T) (yaml, version string) {
	t.Helper()
	code, body := f.do(t, "GET", "/api/config", "", bearer)
	if code != http.StatusOK {
		t.Fatalf("get config: %d %s", code, body)
	}
	var c struct{ YAML, Version string }
	if err := json.Unmarshal([]byte(body), &c); err != nil {
		t.Fatal(err)
	}
	return c.YAML, c.Version
}

func jsonBody(t *testing.T, v any) string {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestPutConfig(t *testing.T) {
	f := newFixture(t)
	yaml, version := f.config(t)
	if !strings.HasPrefix(yaml, "# test config") {
		t.Fatalf("yaml = %q", yaml)
	}

	code, body := f.do(t, "PUT", "/api/config", jsonBody(t, map[string]string{"yaml": "folders: [\n", "version": version}), bearer)
	if code != http.StatusUnprocessableEntity {
		t.Fatalf("bad yaml: %d %s", code, body)
	}
	code, body = f.do(t, "PUT", "/api/config", jsonBody(t, map[string]string{"yaml": "folders: []\n", "version": "old"}), bearer)
	if code != http.StatusConflict {
		t.Fatalf("stale version: %d %s", code, body)
	}

	next := yaml + "# added\n"
	code, body = f.do(t, "PUT", "/api/config", jsonBody(t, map[string]string{"yaml": next, "version": version}), bearer)
	if code != http.StatusOK {
		t.Fatalf("save: %d %s", code, body)
	}
	if got, _ := os.ReadFile(f.cfgPath); string(got) != next {
		t.Fatalf("file = %q", got)
	}
	if f.reloads != 1 {
		t.Fatalf("reloads = %d", f.reloads)
	}
	if _, v := f.config(t); v != config.Version([]byte(next)) || !strings.Contains(body, v) {
		t.Fatalf("version %s not in %s", v, body)
	}
}

func TestConfigReference(t *testing.T) {
	f := newFixture(t)
	code, body := f.do(t, "GET", "/api/config/reference", "", bearer)
	if code != http.StatusOK {
		t.Fatalf("reference: %d %s", code, body)
	}
	var ref config.ReferenceDoc
	if err := json.Unmarshal([]byte(body), &ref); err != nil {
		t.Fatal(err)
	}
	if len(ref.Fields) == 0 || len(ref.Placeholders) == 0 || len(ref.DateTokens) == 0 {
		t.Fatalf("reference = %s", body)
	}
}

func TestSetConfigAndAddProvider(t *testing.T) {
	f := newFixture(t)
	_, version := f.config(t)
	code, body := f.do(t, "POST", "/api/config/set", jsonBody(t, map[string]any{
		"version": version, "path": []any{"folders", 0, "mode"}, "value": "auto",
	}), bearer)
	if code != http.StatusOK {
		t.Fatalf("set: %d %s", code, body)
	}
	code, body = f.do(t, "POST", "/api/config/set", jsonBody(t, map[string]any{
		"version": version, "folder": f.dir, "path": []any{"mode"}, "value": "review",
	}), bearer)
	if code != http.StatusConflict {
		t.Fatalf("set with old version: %d %s", code, body)
	}
	code, body = f.do(t, "POST", "/api/config/set", jsonBody(t, map[string]any{
		"version": versionOf(t, f), "folder": f.dir, "path": []any{"mode"}, "value": "sometimes",
	}), bearer)
	if code != http.StatusUnprocessableEntity {
		t.Fatalf("invalid mode: %d %s", code, body)
	}

	code, body = f.do(t, "POST", "/api/config/set", jsonBody(t, map[string]any{
		"version": versionOf(t, f), "folder": "/elsewhere", "path": []any{"mode"}, "value": "auto",
	}), bearer)
	if code != http.StatusUnprocessableEntity {
		t.Fatalf("unknown folder: %d %s", code, body)
	}

	code, body = f.do(t, "POST", "/api/config/providers", jsonBody(t, map[string]string{
		"version": versionOf(t, f), "name": "lmstudio", "url": "http://localhost:1234/v1", "model": "gemma",
	}), bearer)
	if code != http.StatusOK {
		t.Fatalf("add provider: %d %s", code, body)
	}
	cfg, err := config.Load(f.cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Folders[0].Mode != config.ModeAuto || cfg.Providers["lmstudio"].Model != "gemma" {
		t.Fatalf("config = %+v", cfg)
	}
	if data, _ := os.ReadFile(f.cfgPath); !strings.HasPrefix(string(data), "# test config") {
		t.Fatalf("comment lost:\n%s", data)
	}
}

func versionOf(t *testing.T, f *fixture) string {
	_, v := f.config(t)
	return v
}

func TestApplyPlan(t *testing.T) {
	f := newFixture(t)
	from := f.dir + "/a.txt"
	if err := os.WriteFile(from, []byte("a"), 0o644); err != nil {
		t.Fatal(err)
	}
	plan := map[string]any{"id": "p1", "actions": []map[string]string{{"kind": "move", "from": from, "to": f.dir + "/Docs/a.txt"}}}
	code, body := f.do(t, "POST", "/api/apply", jsonBody(t, plan), bearer)
	if code != http.StatusOK || !strings.Contains(body, `"applied":1`) {
		t.Fatalf("apply: %d %s", code, body)
	}
	code, body = f.do(t, "POST", "/api/undo", "", bearer)
	if code != http.StatusOK || !strings.Contains(body, `"reverted":1`) {
		t.Fatalf("undo: %d %s", code, body)
	}
	if _, err := os.Stat(from); err != nil {
		t.Fatal(err)
	}
	if code, _ := f.do(t, "POST", "/api/undo", "", bearer); code != http.StatusConflict {
		t.Fatalf("second undo: %d", code)
	}
}
