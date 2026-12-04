package server

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/mariusc23/filepigeon/internal/config"
	"github.com/mariusc23/filepigeon/internal/core"
	"github.com/mariusc23/filepigeon/internal/state"
)

type moveTrash struct{ dir string }

func (t moveTrash) Trash(path string) (string, error) {
	to := filepath.Join(t.dir, filepath.Base(path))
	return to, core.Move(path, to)
}
func (t moveTrash) Restore(trashed, original string) error { return core.Move(trashed, original) }

type fixture struct {
	srv     *httptest.Server
	server  *Server
	store   *state.Store
	dir     string
	cfgPath string
	reloads int
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	store, err := state.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	dir := t.TempDir()
	f := &fixture{store: store, dir: dir, cfgPath: filepath.Join(t.TempDir(), "config.yaml")}
	body := "# test config\nfolders:\n  - path: " + dir + "\n    rules: [extensions]\n"
	if err := os.WriteFile(f.cfgPath, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(f.cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{
		Store:  store,
		Config: func() *config.Config { return cfg },
		Reload: func() error {
			next, err := config.Load(f.cfgPath)
			if err == nil {
				cfg = next
				f.reloads++
			}
			return err
		},
		Trash: moveTrash{t.TempDir()},
		Token: "secret",
		UI:    fstest.MapFS{"index.html": {Data: []byte("<h1>filepigeon</h1>")}},
		Hub:   &Hub{},
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s.Addr = ln.Addr().String()
	srv := &httptest.Server{Listener: ln, Config: &http.Server{Handler: s.Handler()}}
	srv.Start()
	t.Cleanup(srv.Close)
	f.srv = srv
	f.server = s
	return f
}

func (f *fixture) do(t *testing.T, method, path, body string, header map[string]string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest(method, f.srv.URL+path, strings.NewReader(body))
	for k, v := range header {
		if k == "Host" {
			req.Host = v
			continue
		}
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

var bearer = map[string]string{"Authorization": "Bearer secret"}

func (f *fixture) cookie(kv ...string) map[string]string {
	h := map[string]string{"Cookie": cookieName + "=" + f.server.sessionValue(), keyHeader: f.server.requestKey()}
	for i := 0; i+1 < len(kv); i += 2 {
		h[kv[i]] = kv[i+1]
	}
	return h
}

func TestAuthAndHostChecks(t *testing.T) {
	f := newFixture(t)
	host := strings.TrimPrefix(f.srv.URL, "http://")
	cases := []struct {
		name, method, path string
		header             map[string]string
		want               int
	}{
		{"health is open", "GET", "/api/health", nil, 200},
		{"ui is open", "GET", "/", nil, 200},
		{"api needs a token", "GET", "/api/queue", nil, 401},
		{"wrong token", "GET", "/api/queue", map[string]string{"Authorization": "Bearer nope"}, 401},
		{"bearer token", "GET", "/api/queue", bearer, 200},
		{"rebinding host", "GET", "/", map[string]string{"Host": "evil.example:" + strings.Split(host, ":")[1]}, 421},
		{"cookie GET", "GET", "/api/queue", f.cookie(), 200},
		{"cookie GET without the key", "GET", "/api/queue", f.cookie(keyHeader, ""), 401},
		{"cookie POST without the key", "POST", "/api/pause", f.cookie("Origin", "http://"+host, keyHeader, ""), 401},
		{"key without the cookie", "POST", "/api/pause", map[string]string{keyHeader: f.server.requestKey(), "Origin": "http://" + host}, 401},
		{"cookie POST without origin", "POST", "/api/pause", f.cookie(), 403},
		{"cookie POST from another port", "POST", "/api/pause", f.cookie("Origin", "http://127.0.0.1:1"), 403},
		{"cookie POST same origin", "POST", "/api/pause", f.cookie("Origin", "http://"+host), 204},
	}
	for _, c := range cases {
		if code, body := f.do(t, c.method, c.path, "", c.header); code != c.want {
			t.Errorf("%s: %d %s", c.name, code, body)
		}
	}
}

func TestWebAccessLimitsTheCookieButNotTheToken(t *testing.T) {
	f := newFixture(t)
	browser := f.cookie("Origin", f.srv.URL)
	type check struct {
		method, path string
		header       map[string]string
		forbidden    bool
	}
	levels := map[string][]check{
		config.AccessFull: {
			{"PUT", "/api/config", browser, false},
			{"POST", "/api/pause", browser, false},
		},
		config.AccessReview: {
			{"PUT", "/api/config", browser, true},
			{"POST", "/api/config/set", browser, true},
			{"POST", "/api/config/providers", browser, true},
			{"POST", "/api/pause", browser, false},
			{"POST", "/api/queue/reject", browser, false},
			{"POST", "/api/preview", browser, false},
			{"PUT", "/api/config", bearer, false},
		},
		config.AccessRead: {
			{"POST", "/api/pause", browser, true},
			{"POST", "/api/queue/approve", browser, true},
			{"POST", "/api/history/x/undo", browser, true},
			{"POST", "/api/preview", browser, false},
			{"GET", "/api/queue", browser, false},
			{"POST", "/api/pause", bearer, false},
		},
	}
	for level, checks := range levels {
		f.server.WebAccessOverride = level
		for _, c := range checks {
			code, body := f.do(t, c.method, c.path, "{}", c.header)
			if (code == http.StatusForbidden) != c.forbidden {
				t.Errorf("%s: %s %s with %v: %d %s", level, c.method, c.path, c.header, code, body)
			}
		}
		if _, body := f.do(t, "GET", "/api/status", "", browser); !strings.Contains(body, `"web_access":"`+level+`"`) {
			t.Errorf("%s: status %s", level, body)
		}
	}
}

func TestWebAccessComesFromTheConfigUnlessTheFlagSetsIt(t *testing.T) {
	f := newFixture(t)
	body := "web:\n  access: read\nfolders:\n  - path: " + f.dir + "\n"
	if err := os.WriteFile(f.cfgPath, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := f.server.Reload(); err != nil {
		t.Fatal(err)
	}
	browser := f.cookie("Origin", f.srv.URL)
	if code, _ := f.do(t, "POST", "/api/pause", "{}", browser); code != http.StatusForbidden {
		t.Errorf("config read: pause gave %d", code)
	}
	f.server.WebAccessOverride = config.AccessFull
	if code, body := f.do(t, "POST", "/api/pause", "{}", browser); code != http.StatusNoContent {
		t.Errorf("flag full: pause gave %d %s", code, body)
	}
}

func TestPreviewUsesTheSavedConfigBelowFullAccess(t *testing.T) {
	f := newFixture(t)
	var got string
	f.server.Preview = func(_ context.Context, data []byte, _ string, _ bool) (core.Plan, error) {
		got = string(data)
		return core.Plan{}, nil
	}
	saved, err := os.ReadFile(f.cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	draft := `{"yaml":"folders:\n  - path: /etc\n"}`
	browser := f.cookie("Origin", f.srv.URL)
	want := map[string]string{config.AccessFull: "folders:\n  - path: /etc\n", config.AccessReview: string(saved), config.AccessRead: string(saved)}
	for level, yaml := range want {
		f.server.WebAccessOverride = level
		if code, body := f.do(t, "POST", "/api/preview", draft, browser); code != http.StatusOK {
			t.Fatalf("%s: %d %s", level, code, body)
		}
		if got != yaml {
			t.Errorf("%s: preview got %q, want %q", level, got, yaml)
		}
	}
	f.server.WebAccessOverride = config.AccessRead
	if code, _ := f.do(t, "POST", "/api/preview", `{"model":true}`, browser); code != http.StatusForbidden {
		t.Errorf("read access asked the model: %d", code)
	}
	f.do(t, "POST", "/api/preview", draft, bearer)
	if got != "folders:\n  - path: /etc\n" {
		t.Errorf("bearer at read: preview got %q", got)
	}
}

func TestSessionSetsAStrictHttpOnlyCookie(t *testing.T) {
	f := newFixture(t)
	req, _ := http.NewRequest("POST", f.srv.URL+"/api/session", nil)
	req.Header.Set("Authorization", "Bearer secret")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var body struct{ Key string }
	json.NewDecoder(resp.Body).Decode(&body)
	c := resp.Cookies()
	if resp.StatusCode != 200 || len(c) != 1 || !c[0].HttpOnly || c[0].SameSite != http.SameSiteStrictMode {
		t.Fatalf("%d %+v", resp.StatusCode, c)
	}
	if body.Key != f.server.requestKey() || body.Key == c[0].Value {
		t.Fatalf("key %q", body.Key)
	}
}

func TestApproveWithANewNameThenUndo(t *testing.T) {
	f := newFixture(t)
	a := filepath.Join(f.dir, "scan.pdf")
	os.WriteFile(a, []byte("x"), 0o644)
	f.store.SyncQueue(f.dir, []string{a}, [][]core.Action{{{Kind: core.KindMove, From: a, To: filepath.Join(f.dir, "Docs", "scan.pdf")}}})
	items, _ := f.store.Queue("")
	id := items[0].ID

	if code, body := f.do(t, "POST", "/api/queue/approve", `{"ids":[1],"names":{"1":"../escape.pdf"}}`, bearer); code != 400 {
		t.Fatalf("path in name: %d %s", code, body)
	}
	code, body := f.do(t, "POST", "/api/queue/approve", `{"ids":[`+itoa(id)+`],"names":{"`+itoa(id)+`":"2026 Comcast.pdf"}}`, bearer)
	var resp struct {
		PlanID string `json:"plan_id"`
		Done   int    `json:"done"`
	}
	json.Unmarshal([]byte(body), &resp)
	if code != 200 || resp.Done != 1 {
		t.Fatalf("approve: %d %s", code, body)
	}
	if _, err := os.Stat(filepath.Join(f.dir, "Docs", "2026 Comcast.pdf")); err != nil {
		t.Fatal(err)
	}

	if code, body := f.do(t, "POST", "/api/history/"+resp.PlanID+"/undo", "", bearer); code != 200 || !strings.Contains(body, `"reverted":1`) {
		t.Fatalf("undo: %d %s", code, body)
	}
	if _, err := os.Stat(a); err != nil {
		t.Fatal("file not restored")
	}
	if code, _ := f.do(t, "POST", "/api/history/"+resp.PlanID+"/undo", "", bearer); code != 409 {
		t.Fatalf("second undo: %d", code)
	}
}

func TestRejectAndStatus(t *testing.T) {
	f := newFixture(t)
	a := filepath.Join(f.dir, "a.txt")
	os.WriteFile(a, []byte("x"), 0o644)
	f.store.SyncQueue(f.dir, []string{a}, [][]core.Action{{{Kind: core.KindMove, From: a, To: a + ".moved"}}})
	items, _ := f.store.Queue("")

	if code, body := f.do(t, "POST", "/api/queue/reject", `{"ids":[`+itoa(items[0].ID)+`]}`, bearer); code != 204 {
		t.Fatalf("reject: %d %s", code, body)
	}
	if code, body := f.do(t, "POST", "/api/queue/approve", `{"ids":[`+itoa(items[0].ID)+`]}`, bearer); code != 409 {
		t.Fatalf("approve after reject: %d %s", code, body)
	}
	if code, body := f.do(t, "POST", "/api/queue/reject", `{"ids":[999]}`, bearer); code != 404 {
		t.Fatalf("unknown id: %d %s", code, body)
	}
	_, body := f.do(t, "GET", "/api/status", "", bearer)
	if !strings.Contains(body, `"queued":0`) || !strings.Contains(body, `"mode":"review"`) || !strings.Contains(body, `"rules":["extensions"]`) {
		t.Fatalf("status %s", body)
	}
}

func itoa(n int64) string {
	b, _ := json.Marshal(n)
	return string(b)
}

func TestRenameMovesTagsAlong(t *testing.T) {
	it := state.QueueItem{Actions: []core.Action{
		{Kind: core.KindMove, From: "/in/a.pdf", To: "/out/a.pdf"},
		{Kind: core.KindTag, From: "/out/a.pdf", To: "/out/a.pdf", Tags: []string{"Paper"}},
	}}
	if err := rename(&it, "b.pdf"); err != nil {
		t.Fatal(err)
	}
	if it.Actions[0].To != "/out/b.pdf" || it.Actions[1].From != "/out/b.pdf" || it.Actions[1].To != "/out/b.pdf" {
		t.Fatalf("actions = %+v", it.Actions)
	}
	tagOnly := state.QueueItem{Actions: []core.Action{{Kind: core.KindTag, From: "/in/a", To: "/in/a"}}}
	if err := rename(&tagOnly, "b"); err == nil {
		t.Fatal("want an error for a tag-only item")
	}
}
