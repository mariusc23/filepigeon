package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/mariusc23/filepigeon/internal/config"
	"github.com/mariusc23/filepigeon/internal/server"
)

// fakeModel is an OpenAI-compatible server that gives the answers in turn.
type fakeModel struct {
	*httptest.Server
	mu      sync.Mutex
	answers []string
	calls   int
	prompts []string
}

func newFakeModel(t *testing.T, answers ...string) *fakeModel {
	t.Helper()
	m := &fakeModel{answers: answers}
	m.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m.mu.Lock()
		defer m.mu.Unlock()
		body, _ := io.ReadAll(r.Body)
		m.prompts = append(m.prompts, string(body))
		content := ""
		if m.calls < len(m.answers) {
			content = m.answers[m.calls]
		}
		m.calls++
		json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{"message": map[string]string{"role": "assistant", "content": content}}},
		})
	}))
	t.Cleanup(m.Close)
	return m
}

func (m *fakeModel) provider() string {
	return "providers:\n  fake:\n    url: " + m.URL + "/v1\n    model: test-model\n"
}

func draftFor(folder string) string {
	return `{"summary": "Invoices go to Bills.", "categories": [],
  "rules": [{"name": "bills", "why": "Invoice PDFs.",
    "match": {"ext": ["pdf"], "type": [], "name": ["invoice*"], "source": [], "category": [], "size": "", "age": "", "added": "", "screenshot": ""},
    "action": {"trash": false, "move": "Bills", "rename": "", "category": "", "tag": []}}],
  "folders": [{"path": "` + folder + `", "dest": "", "provider": "", "rename": "", "rules": ["bills"]}]}`
}

const badDraft = `{"summary": "", "categories": [], "rules": [], "folders": []}`

func suggestRig(t *testing.T, answers ...string) (dir, folder, cfgPath string, m *fakeModel) {
	t.Helper()
	dir = t.TempDir()
	folder = filepath.Join(dir, "inbox")
	write(t, filepath.Join(folder, "invoice-7.pdf"))
	write(t, filepath.Join(folder, "notes.txt"))
	m = newFakeModel(t, answers...)
	cfgPath = filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(cfgPath, []byte("# mine\n"+m.provider()), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir, folder, cfgPath, m
}

func runSuggest(t *testing.T, dir, cfgPath string, args ...string) (string, string, error) {
	t.Helper()
	root := newRootCmd()
	var stdout, stderr bytes.Buffer
	root.SetOut(&stdout)
	root.SetErr(&stderr)
	root.SetArgs(append([]string{"--config", cfgPath, "--state", filepath.Join(dir, "state.db"), "suggest"}, args...))
	err := root.Execute()
	return stdout.String(), stderr.String(), err
}

func TestSuggestCommandPrintsADraft(t *testing.T) {
	dir, folder, cfgPath, m := suggestRig(t)
	m.answers = []string{draftFor(folder), draftFor(folder)}
	before, _ := os.ReadFile(cfgPath)

	out, errOut, err := runSuggest(t, dir, cfgPath, folder)
	if err != nil {
		t.Fatalf("%v\n%s", err, errOut)
	}
	section, err := config.Parse("", []byte(out))
	if err != nil || section.Rules["bills"].Action.Move != "Bills" || len(section.Folders) != 1 || section.Folders[0].Mode != config.ModeReview {
		t.Fatalf("section %v:\n%s", err, out)
	}
	for _, want := range []string{"Draft by fake (test-model)", "Invoices go to Bills.", "invoice-7.pdf", "Bills/invoice-7.pdf", "1 file(s) left alone"} {
		if !strings.Contains(errOut, want) {
			t.Errorf("stderr lacks %q:\n%s", want, errOut)
		}
	}

	full, _, err := runSuggest(t, dir, cfgPath, "--full", folder)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(full, "# mine\n") {
		t.Fatalf("--full lost the config:\n%s", full)
	}
	if after, _ := os.ReadFile(cfgPath); !bytes.Equal(before, after) {
		t.Fatal("suggest changed the config file")
	}
	if _, err := os.Stat(filepath.Join(folder, "invoice-7.pdf")); err != nil {
		t.Fatal("suggest moved a file")
	}
}

func TestSuggestCommandRejectsAnInvalidDraft(t *testing.T) {
	dir, folder, cfgPath, m := suggestRig(t, badDraft, badDraft)
	_, _, err := runSuggest(t, dir, cfgPath, folder)
	if err == nil || !strings.Contains(err.Error(), "the model did not give a valid config draft") || !strings.Contains(err.Error(), "no categories, rules or folders") {
		t.Fatalf("err = %v", err)
	}
	if m.calls != 2 {
		t.Fatalf("asked the model %d times, want 2", m.calls)
	}
}

func TestSuggestCommandNeedsAModel(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	os.WriteFile(cfgPath, []byte("folders: []\n"), 0o644)
	if _, _, err := runSuggest(t, dir, cfgPath, dir); err == nil || !strings.Contains(err.Error(), "no provider") {
		t.Fatalf("err = %v", err)
	}
}

func TestSuggestAPI(t *testing.T) {
	m := newFakeModel(t)
	r := startDaemon(t, m.provider())
	folder := filepath.Join(r.dir, "inbox")
	write(t, filepath.Join(folder, "invoice-7.pdf"))
	m.answers = []string{draftFor(folder), badDraft, badDraft}

	editor := "# unsaved text from the editor\n" + m.provider()
	code, body := r.do(t, "POST", "/api/suggest", map[string]any{"yaml": editor, "folder": folder}, r.bearer())
	if code != http.StatusOK {
		t.Fatalf("suggest: %d %s", code, body)
	}
	var res server.SuggestResult
	if err := json.Unmarshal([]byte(body), &res); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(res.YAML, editor) || res.Provider != "fake" || len(res.Previews) != 1 {
		t.Fatalf("result = %+v", res)
	}
	p := res.Previews[0]
	if p.Error != "" || len(p.Groups) != 1 || p.Groups[0][0].To != filepath.Join(folder, "Bills", "invoice-7.pdf") {
		t.Fatalf("preview = %+v", p)
	}

	code, body = r.do(t, "POST", "/api/suggest", map[string]any{"folder": folder}, r.bearer())
	if code != http.StatusUnprocessableEntity || !strings.Contains(body, "valid config draft") {
		t.Fatalf("invalid draft: %d %s", code, body)
	}
}

func TestSuggestAPINeedsFullWebAccess(t *testing.T) {
	r := startDaemon(t, "web:\n  access: review\n")
	code, body := r.do(t, "POST", "/api/suggest", map[string]any{"folder": r.in}, r.browser(t))
	if code != http.StatusForbidden {
		t.Fatalf("suggest from a review session: %d %s", code, body)
	}
}

func TestSuggestKeepsMetadataOnlyForAFolderInside(t *testing.T) {
	dir, folder, cfgPath, m := suggestRig(t)
	inside := filepath.Join(folder, "Taxes")
	if err := os.MkdirAll(inside, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(inside, "letter.txt"), []byte("account number 12345"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := m.provider() + "folders:\n  - path: " + folder + "\n    metadata_only: true\n    rules: [extensions]\n"
	if err := os.WriteFile(cfgPath, []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	m.answers = []string{draftFor(inside)}
	if _, errOut, err := runSuggest(t, dir, cfgPath, inside); err != nil {
		t.Fatalf("%v\n%s", err, errOut)
	}
	if len(m.prompts) == 0 || strings.Contains(m.prompts[0], "12345") || !strings.Contains(m.prompts[0], "letter.txt") {
		t.Fatalf("the prompt has the content of a metadata_only folder, or no names:\n%s", m.prompts)
	}
}
