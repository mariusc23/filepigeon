package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/mariusc23/filepigeon/internal/state"
)

func TestPreviewUsesDraftConfig(t *testing.T) {
	dir := t.TempDir()
	in := filepath.Join(dir, "in")
	if err := os.MkdirAll(in, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(in, "a.txt"), []byte("a"), 0o644); err != nil {
		t.Fatal(err)
	}
	a := &app{configPath: filepath.Join(dir, "config.yaml"), statePath: filepath.Join(dir, "state.db")}
	store, err := state.Open(a.statePath)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	rt := &serveRuntime{app: a, store: store}

	draft := "folders:\n  - path: " + in + "\n    rules: [notes]\nrules:\n  notes:\n    match: { ext: txt }\n    action: { move: Notes, tag: [Todo] }\n"
	plan, err := rt.Preview(context.Background(), []byte(draft), in, false)
	if err != nil {
		t.Fatal(err)
	}
	groups := plan.Groups()
	if len(groups) != 1 || len(groups[0]) != 2 || groups[0][0].To != filepath.Join(in, "Notes", "a.txt") {
		t.Fatalf("groups = %+v", groups)
	}
	if _, err := os.Stat(filepath.Join(in, "a.txt")); err != nil {
		t.Fatal("preview moved the file")
	}
	if _, err := rt.Preview(context.Background(), []byte(draft), filepath.Join(dir, "other"), false); err == nil {
		t.Fatal("want an error for a folder that is not in the draft")
	}
	if _, err := rt.Preview(context.Background(), []byte("folders: [\n"), in, false); err == nil {
		t.Fatal("want a parse error")
	}
}
