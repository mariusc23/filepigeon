package llm

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mariusc23/filepigeon/internal/core"
)

type fakeServer struct {
	*httptest.Server
	requests atomic.Int32
	lastBody atomic.Value
}

func newFakeServer(t *testing.T, content string) *fakeServer {
	t.Helper()
	s := &fakeServer{}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			http.NotFound(w, r)
			return
		}
		s.requests.Add(1)
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		enc, _ := json.Marshal(body)
		s.lastBody.Store(string(enc))
		json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{"message": map[string]string{"role": "assistant", "content": content}}},
		})
	}))
	t.Cleanup(s.Close)
	return s
}

type fakeExtractor struct {
	text      string
	supported bool
}

func (e *fakeExtractor) Text(string, int) (string, error) { return e.text, nil }
func (e *fakeExtractor) Supports(string) bool             { return e.supported }

func newModel(url string) *Model {
	return &Model{
		Client:     &Client{BaseURL: url + "/v1", Model: "test-model"},
		Categories: []core.Category{{Name: "Finance", Description: "receipts and invoices"}, {Name: "Images"}},
		Extract:    &fakeExtractor{text: "invoice total 42", supported: true},
		TextLimit:  100,
	}
}

func TestAskSendsCategoriesFieldsAndContent(t *testing.T) {
	srv := newFakeServer(t, `{"category":"Finance","fields":{"vendor":" Comcast ","date":"2026-11-14"}}`)

	ans, err := newModel(srv.URL).Ask(context.Background(), core.File{Path: "/x/scan.pdf", Source: "https://billing.comcast.com/x"}, true, []string{"vendor", "date"})
	if err != nil {
		t.Fatal(err)
	}
	if ans.Category != "Finance" || ans.Fields["vendor"] != "Comcast" || ans.Fields["date"] != "2026-11-14" {
		t.Fatalf("answer %+v", ans)
	}
	body := srv.lastBody.Load().(string)
	for _, want := range []string{
		`"enum":["Finance","Images","Unknown"]`,
		`- Finance: receipts and invoices`,
		`- vendor: the company or person`,
		`Downloaded from: billing.comcast.com`,
		`invoice total 42`,
		`"required":["vendor","date"]`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("request does not contain %s", want)
		}
	}
}

func TestAskDropsUnknownCategoryInventedCategoryAndBadDate(t *testing.T) {
	for _, content := range []string{
		`{"category":"Unknown","fields":{"date":"last week"}}`,
		`{"category":"Secrets","fields":{"date":""}}`,
	} {
		srv := newFakeServer(t, content)
		ans, err := newModel(srv.URL).Ask(context.Background(), core.File{Path: "/x/a"}, true, []string{"date"})
		if err != nil || ans.Category != "" || len(ans.Fields) != 0 {
			t.Errorf("%s: got %+v, %v", content, ans, err)
		}
	}
}

func TestAskWithoutCategoryOmitsItFromSchema(t *testing.T) {
	srv := newFakeServer(t, `{"fields":{"title":"Trip notes"}}`)
	ans, err := newModel(srv.URL).Ask(context.Background(), core.File{Path: "/x/a.txt"}, false, []string{"title"})
	if err != nil || ans.Fields["title"] != "Trip notes" {
		t.Fatalf("got %+v, %v", ans, err)
	}
	if body := srv.lastBody.Load().(string); strings.Contains(body, `"category"`) {
		t.Error("schema asks for a category")
	}
}

type mapCache map[string][]byte

func (c mapCache) CacheGet(k string) ([]byte, bool, error) { v, ok := c[k]; return v, ok, nil }
func (c mapCache) CachePut(k string, v []byte) error       { c[k] = v; return nil }

func TestCachedAsksOncePerContent(t *testing.T) {
	srv := newFakeServer(t, `{"category":"Finance"}`)
	path := filepath.Join(t.TempDir(), "a.pdf")
	os.WriteFile(path, []byte("one"), 0o644)
	f, _ := core.Stat(path)
	cached := &Cached{Model: newModel(srv.URL), Cache: mapCache{}}

	first, _ := cached.Ask(context.Background(), f, true, nil)
	second, _ := cached.Ask(context.Background(), f, true, nil)
	if srv.requests.Load() != 1 || second.Category != "Finance" || !strings.HasSuffix(second.Reason, "(cached)") || strings.HasSuffix(first.Reason, "(cached)") {
		t.Fatalf("requests=%d first=%+v second=%+v", srv.requests.Load(), first, second)
	}

	os.WriteFile(path, []byte("two"), 0o644)
	f, _ = core.Stat(path)
	cached.Ask(context.Background(), f, true, nil)
	if srv.requests.Load() != 2 {
		t.Fatalf("changed content did not miss the cache: requests=%d", srv.requests.Load())
	}
}

func TestCachedMissesWhenAFileTypeGetsAnExtractor(t *testing.T) {
	srv := newFakeServer(t, `{"category":"Finance"}`)
	path := filepath.Join(t.TempDir(), "scan.pdf")
	os.WriteFile(path, []byte("%PDF"), 0o644)
	f, _ := core.Stat(path)
	model := newModel(srv.URL)
	extractor := &fakeExtractor{text: "invoice total 42"}
	model.Extract = extractor
	cached := &Cached{Model: model, Cache: mapCache{}}

	cached.Ask(context.Background(), f, true, nil)
	if body := srv.lastBody.Load().(string); strings.Contains(body, "invoice total 42") {
		t.Fatal("sent text for an unsupported file type")
	}
	extractor.supported = true
	cached.Ask(context.Background(), f, true, nil)
	if srv.requests.Load() != 2 || !strings.Contains(srv.lastBody.Load().(string), "invoice total 42") {
		t.Fatalf("metadata-only answer was reused after text became available: requests=%d", srv.requests.Load())
	}
}

func TestChatJSONMarksServerWideErrorsAsModelUnavailable(t *testing.T) {
	for code, down := range map[int]bool{400: false, 401: true, 404: true, 422: false, 500: true} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "no", code)
		}))
		err := (&Client{BaseURL: srv.URL}).ChatJSON(context.Background(), "", "", "x", map[string]any{}, &struct{}{})
		srv.Close()
		if err == nil || errors.Is(err, core.ErrModelUnavailable) != down {
			t.Errorf("status %d: %v", code, err)
		}
	}
	err := (&Client{BaseURL: "http://127.0.0.1:1"}).ChatJSON(context.Background(), "", "", "x", map[string]any{}, &struct{}{})
	if !errors.Is(err, core.ErrModelUnavailable) {
		t.Errorf("no server: %v", err)
	}
}

func TestChatJSONReportsOpenAIErrorMessagesAndKeepsFileErrorsPerFile(t *testing.T) {
	cases := []struct {
		code int
		msg  string
		down bool
	}{
		{400, "the Apple Intelligence guardrails blocked this content", false},
		{400, "the model refused to answer", false},
		{413, "the prompt needs 9000 tokens, more than the context size of 8192", false},
		{429, "the model is busy; try again in 30s", true},
		{503, "Apple Intelligence is off; turn it on in System Settings > Apple Intelligence & Siri", true},
	}
	for _, c := range cases {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(c.code)
			json.NewEncoder(w).Encode(map[string]any{"error": map[string]string{"message": c.msg, "type": "x"}})
		}))
		err := (&Client{BaseURL: srv.URL}).ChatJSON(context.Background(), "", "", "x", map[string]any{}, &struct{}{})
		srv.Close()
		if err == nil || errors.Is(err, core.ErrModelUnavailable) != c.down {
			t.Errorf("status %d: %v", c.code, err)
			continue
		}
		if !strings.HasSuffix(err.Error(), ": "+c.msg) {
			t.Errorf("status %d: want the message from the body, got %q", c.code, err)
		}
	}
}

func TestChatJSONKeepsATimeoutOnOneFilePerFile(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		<-release
	}))
	defer srv.Close()
	defer close(release)
	c := &Client{BaseURL: srv.URL, HTTP: &http.Client{Timeout: 50 * time.Millisecond}}
	err := c.ChatJSON(context.Background(), "", "", "x", map[string]any{}, &struct{}{})
	if err == nil || errors.Is(err, core.ErrModelUnavailable) {
		t.Fatalf("a slow answer stopped the folder: %v", err)
	}
}

type fakeImages struct{ asked int }

func (im *fakeImages) SupportsImage(path string) bool { return strings.HasSuffix(path, ".pdf") }
func (im *fakeImages) Image(string) ([]byte, error) {
	im.asked++
	return []byte("jpeg"), nil
}

func TestAskAttachesAnImageOnlyWhenTheFileHasLittleText(t *testing.T) {
	for _, c := range []struct {
		text string
		want bool
	}{
		{"", true},
		{"VISA", true},
		{strings.Repeat("statement ", 30), false},
	} {
		srv := newFakeServer(t, `{"category":"Finance"}`)
		m := newModel(srv.URL)
		m.Extract = &fakeExtractor{text: c.text, supported: true}
		m.TextLimit = 1000
		images := &fakeImages{}
		m.Images = images
		if _, err := m.Ask(context.Background(), core.File{Path: "/x/scan.pdf"}, true, nil); err != nil {
			t.Fatal(err)
		}
		body := srv.lastBody.Load().(string)
		sent := strings.Contains(body, `"url":"data:image/jpeg;base64,anBlZw=="`) && strings.Contains(body, "attached image shows the first page")
		if sent != c.want || (images.asked == 1) != c.want {
			t.Errorf("text %q: image sent %v, asked %d", c.text, sent, images.asked)
		}
	}
}

func TestChatJSONReadsTheAnswerFromReasoningWhenContentIsEmpty(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{"message": map[string]string{"content": "", "reasoning_content": `{"category":"Finance"}`}}},
		})
	}))
	t.Cleanup(srv.Close)
	ans, err := newModel(srv.URL).Ask(context.Background(), core.File{Path: "/x/a.pdf"}, true, nil)
	if err != nil || ans.Category != "Finance" {
		t.Fatalf("answer %+v, %v", ans, err)
	}
}
