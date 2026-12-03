package daemon

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

func TestHandlerServesHealthAndUI(t *testing.T) {
	ui := fstest.MapFS{"index.html": {Data: []byte("<h1>filepigeon</h1>")}}
	srv := httptest.NewServer(NewHandler(ui))
	defer srv.Close()

	for path, want := range map[string]string{"/api/health": `"ok"`, "/": "filepigeon"} {
		resp, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), want) {
			t.Errorf("GET %s: %d %q", path, resp.StatusCode, body)
		}
	}
}

func TestWatcherRunsOnStartAndAfterChangesSettle(t *testing.T) {
	dir := t.TempDir()
	calls := make(chan struct{}, 10)
	w := &Watcher{
		Dir:      dir,
		Debounce: 50 * time.Millisecond,
		Rescan:   time.Hour,
		OnChange: func(context.Context) { calls <- struct{}{} },
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go w.Run(ctx)

	wait := func(what string) {
		t.Helper()
		select {
		case <-calls:
		case <-time.After(5 * time.Second):
			t.Fatalf("no OnChange %s", what)
		}
	}
	wait("on start")
	for i := range 3 {
		if err := os.WriteFile(filepath.Join(dir, "f"+string(rune('a'+i))), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	wait("after writes")
	select {
	case <-calls:
		t.Fatal("debounce did not merge the writes into one call")
	case <-time.After(200 * time.Millisecond):
	}
}
