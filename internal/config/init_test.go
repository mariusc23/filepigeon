package config

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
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

func TestDetectPrefersTheModelThatTheServerHasLoaded(t *testing.T) {
	lmstudio := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			json.NewEncoder(w).Encode(map[string]any{"data": []map[string]string{
				{"id": "thinkingmachines/inkling-2-mini"},
				{"id": "google/gemma-4-26b-a4b-qat"},
			}})
		case "/api/v0/models":
			json.NewEncoder(w).Encode(map[string]any{"data": []map[string]string{
				{"id": "thinkingmachines/inkling-2-mini", "type": "vlm", "state": "not-loaded"},
				{"id": "google/gemma-4-26b-a4b-qat", "type": "vlm", "state": "loaded"},
			}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer lmstudio.Close()
	ollama := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			json.NewEncoder(w).Encode(map[string]any{"data": []map[string]string{{"id": "llama3.2:3b"}, {"id": "qwen3:8b"}}})
		case "/api/ps":
			json.NewEncoder(w).Encode(map[string]any{"models": []map[string]string{{"model": "qwen3:8b"}}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer ollama.Close()

	got := Detect(context.Background(), []Server{{Name: "lmstudio", URL: lmstudio.URL + "/v1"}, {Name: "ollama", URL: ollama.URL + "/v1"}})
	if got[0].Model != "google/gemma-4-26b-a4b-qat" || got[1].Model != "qwen3:8b" {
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

func TestLocalServersIncludeTheAppleHelperOnIPv4Loopback(t *testing.T) {
	var apple *Server
	for i, s := range LocalServers {
		if s.Name == "apple" {
			apple = &LocalServers[i]
		}
	}
	if apple == nil {
		t.Fatal("no apple server")
	}
	if apple.URL != "http://127.0.0.1:11535/v1" || LocalServers[len(LocalServers)-1].Name != "apple" {
		t.Fatalf("want the apple helper last at 127.0.0.1:11535, got %+v", LocalServers)
	}
}

func TestDetectFindsTheAppleHelperOnlyWhenTheModelIsAvailable(t *testing.T) {
	var available atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if !available.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			json.NewEncoder(w).Encode(map[string]any{"error": map[string]string{"message": "Apple Intelligence is off"}})
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"data": []map[string]string{{"id": "apple-on-device"}}})
	}))
	defer srv.Close()
	servers := []Server{{Name: "apple", URL: srv.URL + "/v1"}}

	if got := Detect(context.Background(), servers); got[0].Found {
		t.Fatalf("found while unavailable: %+v", got)
	}
	available.Store(true)
	got := Detect(context.Background(), servers)
	if !got[0].Found || got[0].Model != "apple-on-device" {
		t.Fatalf("got %+v", got)
	}

	data, err := Render(InitOptions{Servers: got, Downloads: true})
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := Parse("init.yaml", data)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Folders[0].Provider != "apple" || cfg.Providers["apple"].Model != "apple-on-device" {
		t.Fatalf("unexpected config:\n%s", data)
	}
}
