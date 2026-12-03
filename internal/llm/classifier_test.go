package llm

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/mariusc23/filepigeon/internal/core"
)

func fakeServer(t *testing.T, content string, gotReq *map[string]any) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			http.NotFound(w, r)
			return
		}
		if gotReq != nil {
			if err := json.NewDecoder(r.Body).Decode(gotReq); err != nil {
				t.Error(err)
			}
		}
		json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{"message": map[string]string{"role": "assistant", "content": content}}},
		})
	}))
	t.Cleanup(srv.Close)
	return srv
}

func newClassifier(url string) *Classifier {
	return &Classifier{
		Client:     &Client{BaseURL: url + "/v1", Model: "test-model"},
		Categories: []string{"Documents", "Images"},
		Extract:    func(string, int) (string, error) { return "invoice total 42", nil },
		TextLimit:  100,
	}
}

func TestClassifySendsSchemaAndContent(t *testing.T) {
	var req map[string]any
	srv := fakeServer(t, `{"category":"Documents","name":"Invoice 42"}`, &req)

	got, err := newClassifier(srv.URL).Classify(context.Background(), core.File{Path: "/x/scan.dat"})
	if err != nil {
		t.Fatal(err)
	}
	if got.Category != "Documents" || got.Name != "Invoice 42" {
		t.Fatalf("got %+v", got)
	}
	if req["model"] != "test-model" {
		t.Errorf("model = %v", req["model"])
	}
	enc, _ := json.Marshal(req)
	for _, want := range []string{`"enum":["Documents","Images","Unknown"]`, "invoice total 42", `"type":"json_schema"`} {
		if !strings.Contains(string(enc), want) {
			t.Errorf("request does not contain %s", want)
		}
	}
}

func TestClassifyReturnsUnclassifiedForUnknownOrInventedCategory(t *testing.T) {
	for _, content := range []string{
		`{"category":"Unknown","name":""}`,
		`{"category":"Secrets","name":""}`,
	} {
		srv := fakeServer(t, content, nil)
		_, err := newClassifier(srv.URL).Classify(context.Background(), core.File{Path: "/x/a"})
		if !errors.Is(err, core.ErrUnclassified) {
			t.Errorf("%s: got %v, want ErrUnclassified", content, err)
		}
	}
}
