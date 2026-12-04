package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mariusc23/filepigeon/internal/server"
)

type rig struct {
	app   *app
	dir   string
	in    string
	base  string
	token string
}

const notesConfig = "rules:\n  notes:\n    match: { ext: txt }\n    action: { move: Notes }\n"

func startDaemon(t *testing.T, extra string) *rig {
	t.Helper()
	dir := t.TempDir()
	in := filepath.Join(dir, "in")
	if err := os.MkdirAll(in, 0o755); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(dir, "config.yaml")
	body := "folders:\n  - path: " + in + "\n    mode: auto\n    rules: [notes]\n" + notesConfig + extra
	if err := os.WriteFile(cfgPath, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	a := &app{configPath: cfgPath, statePath: filepath.Join(dir, "state", "state.db")}
	ctx, cancel := context.WithCancel(context.Background())
	o := daemonOptions{debounce: 100 * time.Millisecond, rescan: time.Hour, setSettle: true}
	stopped := make(chan struct{})
	var serveErr error
	go func() {
		defer close(stopped)
		serveErr = a.runDaemon(ctx, "127.0.0.1:0", nil, nil, o)
	}()
	t.Cleanup(func() {
		cancel()
		<-stopped
		if serveErr != nil {
			t.Errorf("serve: %v", serveErr)
		}
	})
	r := &rig{app: a, dir: dir, in: in}
	up := eventually(5*time.Second, func() bool {
		select {
		case <-stopped:
			return true
		default:
		}
		info, err := a.readDaemonInfo()
		r.base = "http://" + info.Addr
		return err == nil && info.Addr != ""
	})
	select {
	case <-stopped:
		t.Fatalf("serve stopped: %v", serveErr)
	default:
	}
	if !up {
		t.Fatal("serve did not start")
	}
	token, err := server.LoadToken(a.tokenPath())
	if err != nil {
		t.Fatal(err)
	}
	r.token = token
	return r
}

func (r *rig) do(t *testing.T, method, path string, body any, header map[string]string) (int, string) {
	t.Helper()
	var in io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		in = bytes.NewReader(data)
	}
	req, err := http.NewRequest(method, r.base+path, in)
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range header {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(data)
}

func (r *rig) bearer() map[string]string {
	return map[string]string{"Authorization": "Bearer " + r.token}
}

func (r *rig) browser(t *testing.T) map[string]string {
	t.Helper()
	req, _ := http.NewRequest("POST", r.base+"/api/session", nil)
	req.Header.Set("Authorization", "Bearer "+r.token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var session struct{ Key string }
	if err := json.NewDecoder(resp.Body).Decode(&session); err != nil {
		t.Fatal(err)
	}
	cookies := resp.Cookies()
	if len(cookies) != 1 {
		t.Fatalf("session cookies = %v", cookies)
	}
	return map[string]string{"Cookie": cookies[0].Name + "=" + cookies[0].Value, "Origin": r.base, "X-Filepigeon-Key": session.Key}
}

func eventually(d time.Duration, ok func() bool) bool {
	for end := time.Now().Add(d); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if ok() {
			return true
		}
	}
	return ok()
}

func (r *rig) sorts(t *testing.T, name string) bool {
	t.Helper()
	if err := os.WriteFile(filepath.Join(r.in, name), []byte(name), 0o644); err != nil {
		t.Fatal(err)
	}
	return eventually(5*time.Second, func() bool {
		_, err := os.Stat(filepath.Join(r.in, "Notes", name))
		return err == nil
	})
}

func TestDaemonKeepsRunningAfterAConfigSaveFromTheAPI(t *testing.T) {
	r := startDaemon(t, "")
	if !r.sorts(t, "a.txt") {
		t.Fatal("the daemon did not sort a.txt before the save")
	}
	var cfg struct{ YAML, Version string }
	_, body := r.do(t, "GET", "/api/config", nil, r.bearer())
	if err := json.Unmarshal([]byte(body), &cfg); err != nil {
		t.Fatal(err)
	}
	code, body := r.do(t, "PUT", "/api/config", map[string]string{"yaml": cfg.YAML + "# edited\n", "version": cfg.Version}, r.bearer())
	if code != http.StatusOK || strings.Contains(body, "reload_error") {
		t.Fatalf("save: %d %s", code, body)
	}
	if !r.sorts(t, "b.txt") {
		t.Fatal("the daemon stopped after the config save")
	}
}

func TestReviewAccessFromTheConfigBlocksApplyButNotPause(t *testing.T) {
	r := startDaemon(t, "web:\n  access: review\n")
	browser := r.browser(t)
	if code, body := r.do(t, "POST", "/api/apply", map[string]any{}, browser); code != http.StatusForbidden {
		t.Errorf("apply: %d %s", code, body)
	}
	if code, body := r.do(t, "POST", "/api/pause", map[string]any{}, browser); code != http.StatusNoContent {
		t.Errorf("pause: %d %s", code, body)
	}
	if code, body := r.do(t, "POST", "/api/apply", map[string]any{"folder": r.in}, r.bearer()); code == http.StatusForbidden {
		t.Errorf("apply with the token: %d %s", code, body)
	}
}
