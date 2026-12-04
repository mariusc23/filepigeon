package main

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mariusc23/filepigeon/internal/config"
	"github.com/mariusc23/filepigeon/internal/server"
	"github.com/mariusc23/filepigeon/internal/state"
)

func write(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(filepath.Base(path)), 0o644); err != nil {
		t.Fatal(err)
	}
}

func (r *rig) organize(t *testing.T, paths ...string) server.OrganizeResult {
	t.Helper()
	code, body := r.do(t, "POST", "/api/organize", map[string]any{"paths": paths}, r.bearer())
	if code != http.StatusOK {
		t.Fatalf("organize: %d %s", code, body)
	}
	var res server.OrganizeResult
	if err := json.Unmarshal([]byte(body), &res); err != nil {
		t.Fatal(err)
	}
	return res
}

func TestOrganizeFollowsTheModeOfTheFolder(t *testing.T) {
	r := startDaemon(t, "")
	if code, body := r.do(t, "POST", "/api/pause", map[string]any{}, r.bearer()); code != http.StatusNoContent {
		t.Fatalf("pause: %d %s", code, body)
	}
	inFolder := filepath.Join(r.in, "a.txt")
	inSub := filepath.Join(r.in, "sub", "b.txt")
	loose := filepath.Join(r.dir, "loose", "c.pdf")
	plainDir := filepath.Join(r.in, "folder")
	for _, p := range []string{inFolder, inSub, loose, filepath.Join(plainDir, "d.txt")} {
		write(t, p)
	}

	res := r.organize(t, inFolder, inSub, loose, plainDir, "relative.txt")
	if res.Organized != 2 || res.Review != 1 || res.Unchanged != 0 || len(res.PlanIDs) != 1 || len(res.Problems) != 2 {
		t.Fatalf("result %+v", res)
	}
	for _, name := range []string{"a.txt", "b.txt"} {
		if _, err := os.Stat(filepath.Join(r.in, "Notes", name)); err != nil {
			t.Errorf("%s was not moved into the auto folder's Notes: %v", name, err)
		}
	}
	if _, err := os.Stat(loose); err != nil {
		t.Fatalf("the file outside the config moved before review: %v", err)
	}

	var st struct {
		Queued int `json:"queued"`
	}
	_, body := r.do(t, "GET", "/api/status", nil, r.bearer())
	if err := json.Unmarshal([]byte(body), &st); err != nil || st.Queued != 1 {
		t.Fatalf("status queued %d (%v) in %s", st.Queued, err, body)
	}
}

func TestOrganizeQueuesARejectedFileAgain(t *testing.T) {
	r := startDaemon(t, "")
	loose := filepath.Join(r.dir, "loose", "c.pdf")
	write(t, loose)
	if res := r.organize(t, loose); res.Review != 1 {
		t.Fatalf("first organize %+v", res)
	}
	var items []state.QueueItem
	_, body := r.do(t, "GET", "/api/queue", nil, r.bearer())
	if err := json.Unmarshal([]byte(body), &items); err != nil || len(items) != 1 {
		t.Fatalf("queue %s (%v)", body, err)
	}
	if code, body := r.do(t, "POST", "/api/queue/reject", map[string]any{"ids": []int64{items[0].ID}}, r.bearer()); code != http.StatusOK && code != http.StatusNoContent {
		t.Fatalf("reject: %d %s", code, body)
	}
	if res := r.organize(t, loose); res.Review != 1 {
		t.Fatalf("organize after reject %+v", res)
	}
	if res := r.organize(t, loose); res.Review != 1 {
		t.Fatalf("organize while it waits %+v", res)
	}
}

func TestOrganizeFolderPicksTheClosestConfiguredFolder(t *testing.T) {
	cfg := &config.Config{Folders: []config.Folder{
		{Path: "/home/u/Downloads", Dest: "/home/u/Downloads"},
		{Path: "/home/u/Downloads/Scans", Dest: "/home/u/Documents"},
	}}
	cases := map[string]string{
		"/home/u/Downloads/a.pdf":          "/home/u/Downloads",
		"/home/u/Downloads/Invoices/a.pdf": "/home/u/Downloads",
		"/home/u/Downloads/Scans/a.pdf":    "/home/u/Downloads/Scans",
		"/home/u/Documents/Receipts/a.pdf": "/home/u/Downloads/Scans",
		"/home/u/Desktop/a.pdf":            "/home/u/Desktop",
		"/home/u/Downloads-old/a.pdf":      "/home/u/Downloads-old",
	}
	for path, want := range cases {
		if got := organizeFolder(cfg, path); got != want {
			t.Errorf("%s: got %s, want %s", path, got, want)
		}
	}
}

func TestOrganizeCommandWorksWithoutADaemon(t *testing.T) {
	dir := t.TempDir()
	in := filepath.Join(dir, "in")
	cfgPath := filepath.Join(dir, "config.yaml")
	body := "folders:\n  - path: " + in + "\n    mode: auto\n    rules: [notes]\n" + notesConfig
	if err := os.WriteFile(cfgPath, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(in, "a.txt")
	write(t, file)
	a := &app{configPath: cfgPath, statePath: filepath.Join(dir, "state", "state.db")}
	cmd := newOrganizeCmd(a)
	var out strings.Builder
	cmd.SetOut(&out)
	cmd.SetArgs([]string{file})
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(in, "Notes", "a.txt")); err != nil {
		t.Fatalf("not moved: %v\n%s", err, out.String())
	}
	if !strings.HasPrefix(out.String(), "Organized 1 file. Undo with `filepigeon undo ") {
		t.Fatalf("output %q", out.String())
	}
}
