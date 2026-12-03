package config

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDetectPicksFirstChatModelAndSkipsDownServers(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"data": []map[string]string{
			{"id": "text-embedding-nomic-embed-text-v1.5"},
			{"id": "google/gemma-4-26b-a4b-qat"},
		}})
	}))
	defer srv.Close()

	got := Detect(context.Background(), []Server{
		{Name: "up", URL: srv.URL + "/v1"},
		{Name: "down", URL: "http://127.0.0.1:1/v1"},
	})
	if !got[0].Found || got[0].Model != "google/gemma-4-26b-a4b-qat" || got[1].Found {
		t.Fatalf("got %+v", got)
	}
}

func TestRenderedConfigsLoadAndValidate(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	if err := os.Mkdir(filepath.Join(home, "Downloads"), 0o755); err != nil {
		t.Fatal(err)
	}
	found := Server{Name: "lmstudio", URL: "http://localhost:1234/v1", Model: "qwen/qwen3:8b", Found: true}
	missing := Server{Name: "ollama", URL: "http://localhost:11434/v1"}

	cases := []struct {
		name string
		opts InitOptions
		want func(*Config) bool
	}{
		{"with a model server", InitOptions{Servers: []Server{found, missing}, Downloads: true},
			func(c *Config) bool {
				return len(c.Folders) == 1 && c.Folders[0].Provider == "lmstudio" && c.Providers["lmstudio"].Model == "qwen/qwen3:8b" && len(c.Providers) == 1
			}},
		{"rules only", InitOptions{Servers: []Server{missing}, Downloads: true},
			func(c *Config) bool {
				return len(c.Folders) == 1 && c.Folders[0].Provider == "" && c.Folders[0].Rename == "" && len(c.Providers) == 0
			}},
		{"no Downloads folder", InitOptions{Servers: []Server{found}},
			func(c *Config) bool { return len(c.Folders) == 0 }},
	}
	for _, c := range cases {
		c.opts.Now = time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC)
		data, err := Render(c.opts)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		cfg, err := Parse("init.yaml", data)
		if err != nil {
			t.Fatalf("%s: %v\n%s", c.name, err, data)
		}
		if err := cfg.Validate(); err != nil {
			t.Errorf("%s: %v", c.name, err)
		}
		if !c.want(cfg) {
			t.Errorf("%s: unexpected config %+v\n%s", c.name, cfg, data)
		}
		if !strings.Contains(string(data), "2026-12-03") {
			t.Errorf("%s: date missing", c.name)
		}
	}
}
