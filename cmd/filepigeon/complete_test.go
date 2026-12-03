package main

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

func complete(t *testing.T, dir string, args ...string) []string {
	t.Helper()
	root := newRootCmd()
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&bytes.Buffer{})
	base := []string{cobra.ShellCompRequestCmd, "--config", filepath.Join(dir, "config.yaml"), "--state", filepath.Join(dir, "state.db")}
	root.SetArgs(append(base, args...))
	if err := root.ExecuteContext(context.Background()); err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(out.String()), "\n")
}

func TestCompleteModelListsChatModelsOfLLMURL(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			http.NotFound(w, r)
			return
		}
		w.Write([]byte(`{"data":[{"id":"qwen3:8b"},{"id":"nomic-embed-text"},{"id":"gemma3"}]}`))
	}))
	defer srv.Close()

	got := complete(t, t.TempDir(), "plan", "--llm-url", srv.URL+"/v1", "--model", "")
	want := []string{"qwen3:8b", "gemma3", ":4"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("got %q, want %q", got, want)
	}

	got = complete(t, t.TempDir(), "plan", "--llm-url", srv.URL+"/v1", "--model", "q")
	if got[0] != "qwen3:8b" || len(got) != 2 {
		t.Fatalf("prefix q: got %q", got)
	}
}

func TestCompleteModelWithoutServerOffersNoFiles(t *testing.T) {
	got := complete(t, t.TempDir(), "plan", "--llm-url", "http://127.0.0.1:1/v1", "--model", "")
	if len(got) != 1 || got[0] != ":4" {
		t.Fatalf("got %q", got)
	}
}

func TestCompleteFolderArgsOfferOnlyDirs(t *testing.T) {
	for _, cmd := range []string{"plan", "watch", "run", "pause", "resume"} {
		got := complete(t, t.TempDir(), cmd, "")
		if len(got) != 1 || got[0] != ":16" {
			t.Errorf("%s: got %q", cmd, got)
		}
	}
}

func TestCompleteLeavesNoStateDatabase(t *testing.T) {
	dir := t.TempDir()
	if got := complete(t, dir, "review", "approve", ""); len(got) != 1 || got[0] != ":4" {
		t.Fatalf("got %q", got)
	}
	if _, err := os.Stat(filepath.Join(dir, "state.db")); !os.IsNotExist(err) {
		t.Fatalf("completion created the state database: %v", err)
	}
}
