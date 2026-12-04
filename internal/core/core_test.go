package core

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

func touch(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(path), 0o644); err != nil {
		t.Fatal(err)
	}
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

func names(files []File) []string {
	var out []string
	for _, f := range files {
		out = append(out, f.Name())
	}
	return out
}

type fakeModel struct {
	answer Answer
	calls  []string
}

func (m *fakeModel) Ask(_ context.Context, f File, wantCategory bool, fields []string) (Answer, error) {
	m.calls = append(m.calls, f.Name()+" category="+map[bool]string{true: "yes", false: "no"}[wantCategory]+" fields="+strings.Join(fields, ","))
	return m.answer, nil
}

func extRule(name, ext string, r Rule) Rule {
	r.Name = name
	r.Match = func(f File) bool { return f.Ext() == ext }
	return r
}

var fixedNow = func() time.Time { return time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC) }

func TestScanSkipsHiddenFoldersAndInProgressDownloadsButKeepsBundles(t *testing.T) {
	dir := t.TempDir()
	touch(t, filepath.Join(dir, "report.pdf"))
	touch(t, filepath.Join(dir, ".DS_Store"))
	touch(t, filepath.Join(dir, "movie.mp4.crdownload"))
	touch(t, filepath.Join(dir, "_index.csv"))
	touch(t, filepath.Join(dir, "sub", "nested.pdf"))
	touch(t, filepath.Join(dir, "Tool.app", "Contents", "Info.plist"))

	files, _, err := Scan(dir, ScanOptions{Ignore: []string{"_index.csv"}})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := names(files), []string{"Tool.app", "report.pdf"}; !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	if !files[0].Bundle || files[1].Type != "text/plain; charset=utf-8" {
		t.Fatalf("signals: %+v", files)
	}
}

func TestScanSkipsFilesStillBeingWritten(t *testing.T) {
	dir := t.TempDir()
	touch(t, filepath.Join(dir, "old.pdf"))
	touch(t, filepath.Join(dir, "new.pdf"))
	old := time.Now().Add(-time.Minute)
	if err := os.Chtimes(filepath.Join(dir, "old.pdf"), old, old); err != nil {
		t.Fatal(err)
	}

	files, retry, err := Scan(dir, ScanOptions{Settle: 10 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	if got := names(files); !slices.Equal(got, []string{"old.pdf"}) {
		t.Fatalf("got %v", got)
	}
	if retry <= 0 || retry > 10*time.Second {
		t.Fatalf("retry %v, want the time until new.pdf settles", retry)
	}
}

func TestOptionalFieldWithoutValueDropsItsFolderOrWords(t *testing.T) {
	dir := MustTemplate("/docs/Medical/{person?}/{date:yyyy?}")
	cases := []struct {
		v    Values
		want string
	}{
		{Values{"person": "Ana", "date": "2025-03-02"}, "/docs/Medical/Ana/2025"},
		{Values{"date": "2025-03-02"}, "/docs/Medical/2025"},
		{Values{"person": "Ana", "date": "soon"}, "/docs/Medical/Ana"},
		{Values{}, "/docs/Medical"},
	}
	for _, c := range cases {
		if got, ok := dir.Render(c.v); !ok || got != c.want {
			t.Errorf("%v: got %q, %v, want %q", c.v, got, ok, c.want)
		}
	}
	name := MustTemplate("{date?} {vendor} - {doc_type?}")
	if got, ok := name.Render(Values{"vendor": "Xcel"}); !ok || got != "Xcel" {
		t.Errorf("got %q, %v", got, ok)
	}
	if _, ok := name.Render(Values{"date": "2025-03-02"}); ok {
		t.Error("render succeeded without a required field")
	}
	if got, ok := MustTemplate("{title?}").Render(Values{}); ok {
		t.Errorf("got %q from a template with no value", got)
	}
	if !slices.Equal(dir.Fields(), []string{"person", "date"}) {
		t.Errorf("fields %v", dir.Fields())
	}
}

func TestTemplateRendersFieldsDatesAndCleansValues(t *testing.T) {
	tpl := MustTemplate("{date:yyyy-mm} {vendor} {doc_type}")
	got, ok := tpl.Render(Values{"date": "2026-11-14", "vendor": "AT&T / Mobility:", "doc_type": "Bill"})
	if !ok || got != "2026-11 AT&T - Mobility- Bill" {
		t.Fatalf("got %q, %v", got, ok)
	}
	if _, ok := tpl.Render(Values{"date": "2026-11-14", "vendor": "X"}); ok {
		t.Fatal("render succeeded with a missing field")
	}
	if _, ok := tpl.Render(Values{"date": "last week", "vendor": "X", "doc_type": "Y"}); ok {
		t.Fatal("render succeeded with a bad date")
	}
	dir := MustTemplate("Bills/{vendor}")
	for _, v := range []string{"..", "~", " . . ", "~/x"} {
		if got, ok := dir.Render(Values{"vendor": v}); ok && (strings.Contains(got, "..") || strings.Contains(got, "~")) {
			t.Errorf("vendor %q rendered %q", v, got)
		}
	}
	if got, _ := dir.Render(Values{"vendor": ".hidden"}); got != "Bills/hidden" {
		t.Errorf("vendor .hidden rendered %q", got)
	}
	for _, bad := range []string{"{name", "name}", "{}", "{a b}"} {
		if _, err := ParseTemplate(bad); err == nil {
			t.Errorf("ParseTemplate(%q) succeeded", bad)
		}
	}
}

func TestDecideUsesFirstMatchingRuleAndSkipsModel(t *testing.T) {
	model := &fakeModel{}
	p := Planner{Dest: "/dest", Model: model, Rules: []Rule{
		extRule("pdfs", ".pdf", Rule{Category: "Documents"}),
		extRule("also-pdfs", ".pdf", Rule{Trash: true}),
	}}

	d, err := p.Decide(context.Background(), File{Path: "/in/a.pdf"})
	if err != nil {
		t.Fatal(err)
	}
	if d.Rule != "pdfs" || d.Dir != "/dest/Documents" || d.Trash {
		t.Fatalf("decision %+v", d)
	}
	if len(model.calls) != 0 {
		t.Fatalf("model was asked: %v", model.calls)
	}
}

func TestDecideAsksModelOnlyForMissingFields(t *testing.T) {
	model := &fakeModel{answer: Answer{Fields: map[string]string{"vendor": "Comcast"}, Reason: "llm m"}}
	p := Planner{Dest: "/dest", Model: model, Now: fixedNow, Rules: []Rule{
		extRule("pdfs", ".pdf", Rule{Dir: MustTemplate("Bills/{now:yyyy}"), Rename: MustTemplate("{vendor} {name}")}),
	}}

	d, err := p.Decide(context.Background(), File{Path: "/in/scan.pdf"})
	if err != nil {
		t.Fatal(err)
	}
	if d.Dir != "/dest/Bills/2026" || d.Name != "Comcast scan.pdf" || d.Reason != "rule pdfs; llm m" {
		t.Fatalf("decision %+v", d)
	}
	if want := []string{"scan.pdf category=no fields=vendor"}; !slices.Equal(model.calls, want) {
		t.Fatalf("calls %v, want %v", model.calls, want)
	}
}

func TestFolderRenameAppliesOnlyWhenNoRuleMatchesAndNeverToBundles(t *testing.T) {
	model := &fakeModel{answer: Answer{Category: "Apps", Fields: map[string]string{"title": "X"}}}
	p := Planner{Dest: "/dest", Model: model, Rename: MustTemplate("{title}"), Rules: []Rule{
		extRule("shots", ".png", Rule{Category: "Screenshots"}),
	}}

	for _, f := range []File{{Path: "/in/a.png"}, {Path: "/in/Tool.app", Bundle: true}} {
		d, err := p.Decide(context.Background(), f)
		if err != nil {
			t.Fatal(err)
		}
		if d.Name != "" {
			t.Errorf("%s renamed to %q", f.Name(), d.Name)
		}
	}
	if want := []string{"Tool.app category=yes fields="}; !slices.Equal(model.calls, want) {
		t.Fatalf("calls %v, want %v", model.calls, want)
	}

	p.Rules[0].UseFolderRename = true
	d, err := p.Decide(context.Background(), File{Path: "/in/a.png"})
	if err != nil || d.Name != "X.png" || d.Dir != "/dest/Screenshots" {
		t.Fatalf("location-only rule: %+v, %v", d, err)
	}
}

func TestBuildHoldsRenameForReviewButMovesNow(t *testing.T) {
	src, dest := t.TempDir(), t.TempDir()
	touch(t, filepath.Join(src, "scan.pdf"))
	files, _, _ := Scan(src, ScanOptions{})
	model := &fakeModel{answer: Answer{Category: "Finance", Fields: map[string]string{"vendor": "Comcast"}}}
	p := Planner{Dest: dest, Model: model, Rename: MustTemplate("{vendor} invoice")}

	plan, err := p.Build(context.Background(), files)
	if err != nil {
		t.Fatal(err)
	}
	mid := filepath.Join(dest, "Finance", "scan.pdf")
	want := []Action{
		{Kind: KindMove, From: filepath.Join(src, "scan.pdf"), To: mid},
		{Kind: KindMove, From: mid, To: filepath.Join(dest, "Finance", "Comcast invoice.pdf"), Review: true},
	}
	if !reflect.DeepEqual(plan.Actions, want) {
		t.Fatalf("actions\n got %+v\nwant %+v", plan.Actions, want)
	}
	if got := plan.Auto().Actions; len(got) != 1 || got[0].Review {
		t.Fatalf("auto actions %+v", got)
	}

	p.AutoRename = true
	plan, _ = p.Build(context.Background(), files)
	if len(plan.Actions) != 1 || plan.Actions[0].Review || filepath.Base(plan.Actions[0].To) != "Comcast invoice.pdf" {
		t.Fatalf("auto rename actions %+v", plan.Actions)
	}
}

type fieldsByFile map[string]map[string]string

func (m fieldsByFile) Ask(_ context.Context, f File, _ bool, _ []string) (Answer, error) {
	return Answer{Fields: m[f.Name()]}, nil
}

func TestBuildKeepsTheSpellingOfAFolderThatDiffersOnlyInCase(t *testing.T) {
	src, dest := t.TempDir(), t.TempDir()
	if err := os.MkdirAll(filepath.Join(dest, "Home", "370 Conrad Dr"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"a.pdf", "b.pdf", "c.txt", "d.txt"} {
		touch(t, filepath.Join(src, n))
	}
	files, _, _ := Scan(src, ScanOptions{})
	p := Planner{
		Dest: dest,
		Rules: []Rule{
			extRule("home", ".pdf", Rule{Dir: MustTemplate("home/{property}")}),
			extRule("bills", ".txt", Rule{Dir: MustTemplate("Bills/{vendor}")}),
		},
		Model: fieldsByFile{
			"a.pdf": {"property": "370 CONRAD DR"},
			"b.pdf": {"property": "370 conrad dr"},
			"c.txt": {"vendor": "XCEL ENERGY"},
			"d.txt": {"vendor": "Xcel Energy"},
		},
	}

	plan, err := p.Build(context.Background(), files)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, a := range plan.Actions {
		rel, _ := filepath.Rel(dest, filepath.Dir(a.To))
		got = append(got, filepath.ToSlash(rel))
	}
	if want := []string{"Home/370 Conrad Dr", "Home/370 Conrad Dr", "Bills/XCEL ENERGY", "Bills/XCEL ENERGY"}; !slices.Equal(got, want) {
		t.Fatalf("folders %v, want %v", got, want)
	}
}

func TestBuildPicksFreeNamesAndSkipsUnsafeOrUnknown(t *testing.T) {
	src, dest := t.TempDir(), t.TempDir()
	touch(t, filepath.Join(dest, "Docs", "a.pdf"))
	for _, n := range []string{"a.pdf", "b.pdf", "c.bin", "d.evil"} {
		touch(t, filepath.Join(src, n))
	}
	files, _, _ := Scan(src, ScanOptions{})
	p := Planner{Dest: dest, Rules: []Rule{
		extRule("pdfs", ".pdf", Rule{Category: "Docs"}),
		extRule("evil", ".evil", Rule{Category: "../escape"}),
	}}

	plan, err := p.Build(context.Background(), files)
	if err != nil {
		t.Fatal(err)
	}
	var targets []string
	for _, a := range plan.Actions {
		targets = append(targets, filepath.Base(a.To))
	}
	if want := []string{"a (2).pdf", "b.pdf"}; !slices.Equal(targets, want) {
		t.Fatalf("targets %v, want %v", targets, want)
	}
	if got := len(plan.Skipped); got != 2 {
		t.Fatalf("skipped %v, want c.bin and d.evil", plan.Skipped)
	}
}

func TestRenameInPlaceSettlesAfterOneRun(t *testing.T) {
	dir := t.TempDir()
	touch(t, filepath.Join(dir, "scan1.pdf"))
	touch(t, filepath.Join(dir, "scan2.pdf"))
	p := Planner{Dest: dir, AutoRename: true, Rules: []Rule{
		extRule("pdfs", ".pdf", Rule{Rename: MustTemplate("Comcast")}),
	}}
	build := func() Plan {
		files, _, _ := Scan(dir, ScanOptions{})
		plan, err := p.Build(context.Background(), files)
		if err != nil {
			t.Fatal(err)
		}
		return plan
	}
	if _, err := Apply(build(), &memJournal{}, nil); err != nil {
		t.Fatal(err)
	}
	files, _, _ := Scan(dir, ScanOptions{})
	if got, want := names(files), []string{"Comcast (2).pdf", "Comcast.pdf"}; !slices.Equal(got, want) {
		t.Fatalf("after the first run %v, want %v", got, want)
	}
	if plan := build(); len(plan.Actions) != 0 {
		t.Fatalf("second run %+v, want no actions", plan.Actions)
	}
}

func TestLongRenameKeepsTheExtension(t *testing.T) {
	dir := t.TempDir()
	touch(t, filepath.Join(dir, "scan.pdf"))
	files, _, _ := Scan(dir, ScanOptions{})
	p := Planner{Dest: dir, AutoRename: true, Rules: []Rule{
		extRule("pdfs", ".pdf", Rule{Rename: MustTemplate(strings.Repeat("é", 150))}),
	}}
	plan, err := p.Build(context.Background(), files)
	if err != nil {
		t.Fatal(err)
	}
	name := filepath.Base(plan.Actions[0].To)
	if !strings.HasSuffix(name, "é.pdf") || len(name) > maxNameBytes {
		t.Fatalf("name %q (%d bytes)", name, len(name))
	}
}

type pickyModel struct{ fail map[string]error }

func (m pickyModel) Ask(_ context.Context, f File, _ bool, _ []string) (Answer, error) {
	if err := m.fail[f.Name()]; err != nil {
		return Answer{}, err
	}
	return Answer{Category: "Docs"}, nil
}

func TestBuildSkipsAFileTheModelFailsOnButStopsWhenTheModelIsDown(t *testing.T) {
	dir := t.TempDir()
	touch(t, filepath.Join(dir, "a.pdf"))
	touch(t, filepath.Join(dir, "b.pdf"))
	files, _, _ := Scan(dir, ScanOptions{})
	p := Planner{Dest: dir, Model: pickyModel{map[string]error{"a.pdf": errors.New("bad answer")}}}

	plan, err := p.Build(context.Background(), files)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Actions) != 1 || filepath.Base(plan.Actions[0].From) != "b.pdf" {
		t.Fatalf("actions %+v, want only b.pdf", plan.Actions)
	}
	if len(plan.Problems) != 1 || filepath.Base(plan.Problems[0].Path) != "a.pdf" || plan.Err() == nil {
		t.Fatalf("problems %+v", plan.Problems)
	}

	p.Model = pickyModel{map[string]error{"a.pdf": fmt.Errorf("%w: connection refused", ErrModelUnavailable)}}
	if _, err := p.Build(context.Background(), files); !errors.Is(err, ErrModelUnavailable) {
		t.Fatalf("build with the model down: %v", err)
	}
}

type memJournal struct {
	entries  []JournalEntry
	reverted map[int64]bool
}

func (j *memJournal) Record(planID string, a Action) error {
	j.entries = append(j.entries, JournalEntry{ID: int64(len(j.entries) + 1), PlanID: planID, Action: a})
	return nil
}

func (j *memJournal) Pending(planID string) (string, []JournalEntry, error) {
	for i := len(j.entries) - 1; i >= 0 && planID == ""; i-- {
		if !j.reverted[j.entries[i].ID] {
			planID = j.entries[i].PlanID
		}
	}
	var out []JournalEntry
	for _, e := range j.entries {
		if e.PlanID == planID && !j.reverted[e.ID] {
			out = append(out, e)
		}
	}
	return planID, out, nil
}

func (j *memJournal) MarkReverted(id int64) error {
	if j.reverted == nil {
		j.reverted = map[int64]bool{}
	}
	j.reverted[id] = true
	return nil
}

type dirTrash struct{ dir string }

func (t dirTrash) Trash(path string) (string, error) {
	to := filepath.Join(t.dir, filepath.Base(path))
	return to, Move(path, to)
}

func (t dirTrash) Restore(trashed, original string) error { return Move(trashed, original) }

func TestApplyThenUndoRestoresMovesAndTrash(t *testing.T) {
	dir := t.TempDir()
	a, b := filepath.Join(dir, "a.pdf"), filepath.Join(dir, "b.dmg")
	touch(t, a)
	touch(t, b)
	j, trash := &memJournal{}, dirTrash{filepath.Join(dir, ".Trash")}
	plan := Plan{ID: "p1", Actions: []Action{
		{Kind: KindMove, From: a, To: filepath.Join(dir, "Documents", "a.pdf")},
		{Kind: KindTrash, From: b},
	}}

	if n, err := Apply(plan, j, trash); err != nil || n != 2 {
		t.Fatalf("apply: %d, %v", n, err)
	}
	if exists(a) || exists(b) || !exists(filepath.Join(dir, ".Trash", "b.dmg")) {
		t.Fatal("apply did not move and trash")
	}
	if id, n, err := Undo(j, trash); err != nil || id != "p1" || n != 2 {
		t.Fatalf("undo: %s, %d, %v", id, n, err)
	}
	if !exists(a) || !exists(b) {
		t.Fatal("undo did not restore")
	}
	if _, _, err := Undo(j, trash); !errors.Is(err, ErrNothingToUndo) {
		t.Fatalf("second undo: %v", err)
	}
}

func TestApplyRefusesToOverwrite(t *testing.T) {
	dir := t.TempDir()
	from, to := filepath.Join(dir, "a.pdf"), filepath.Join(dir, "Documents", "a.pdf")
	touch(t, from)
	touch(t, to)

	n, err := Apply(Plan{ID: "p1", Actions: []Action{{Kind: KindMove, From: from, To: to}}}, &memJournal{}, nil)
	if n != 0 || !errors.Is(err, ErrTargetExists) || !exists(from) {
		t.Fatalf("got %d, %v; want 0, ErrTargetExists, source kept", n, err)
	}
}

func TestUndoResumesAfterPartialRestore(t *testing.T) {
	dir := t.TempDir()
	a, b := filepath.Join(dir, "a.pdf"), filepath.Join(dir, "b.pdf")
	touch(t, a)
	touch(t, b)
	j := &memJournal{}
	plan := Plan{ID: "p1", Actions: []Action{
		{Kind: KindMove, From: a, To: filepath.Join(dir, "Documents", "a.pdf")},
		{Kind: KindMove, From: b, To: filepath.Join(dir, "Documents", "b.pdf")},
	}}
	if _, err := Apply(plan, j, nil); err != nil {
		t.Fatal(err)
	}
	touch(t, a)

	if _, n, err := Undo(j, nil); n != 1 || !errors.Is(err, ErrTargetExists) {
		t.Fatalf("first undo: %d, %v", n, err)
	}
	os.Remove(a)
	if _, n, err := Undo(j, nil); n != 1 || err != nil {
		t.Fatalf("second undo: %d, %v", n, err)
	}
	if !exists(a) || !exists(b) {
		t.Fatal("files were not restored")
	}
}

func TestUndoGoesPastAMissingFileButNotAlongItsChain(t *testing.T) {
	dir := t.TempDir()
	a, c := filepath.Join(dir, "a.pdf"), filepath.Join(dir, "c.pdf")
	mid, final := filepath.Join(dir, "Docs", "a.pdf"), filepath.Join(dir, "Docs", "Comcast.pdf")
	touch(t, a)
	touch(t, c)
	j := &memJournal{}
	plan := Plan{ID: "p1", Actions: []Action{
		{Kind: KindMove, From: a, To: mid},
		{Kind: KindMove, From: mid, To: final},
		{Kind: KindMove, From: c, To: filepath.Join(dir, "Docs", "c.pdf")},
	}}
	if _, err := Apply(plan, j, nil); err != nil {
		t.Fatal(err)
	}
	os.Remove(final)
	touch(t, mid)

	_, n, err := Undo(j, nil)
	if n != 1 || !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("undo: %d, %v", n, err)
	}
	if !exists(c) || exists(a) || !exists(mid) {
		t.Fatalf("c restored %v, a restored %v, mid kept %v", exists(c), exists(a), exists(mid))
	}
}

func TestCopyThenRemoveKeepsContentAndModTime(t *testing.T) {
	dir := t.TempDir()
	from, to := filepath.Join(dir, "a.bin"), filepath.Join(dir, "b.bin")
	if err := os.WriteFile(from, []byte("payload"), 0o600); err != nil {
		t.Fatal(err)
	}
	mtime := time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC)
	os.Chtimes(from, mtime, mtime)

	if err := copyThenRemove(from, to); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(to)
	info, _ := os.Stat(to)
	if exists(from) || string(data) != "payload" || !info.ModTime().Equal(mtime) || info.Mode().Perm() != 0o600 {
		t.Fatalf("copy result: from exists=%v data=%q info=%v", exists(from), data, info)
	}
	touch(t, from)
	if err := copyThenRemove(from, to); !errors.Is(err, ErrTargetExists) {
		t.Fatalf("second copy: %v", err)
	}
}

func TestQuickHashDependsOnContent(t *testing.T) {
	dir := t.TempDir()
	write := func(name, content string) File {
		path := filepath.Join(dir, name)
		os.WriteFile(path, []byte(content), 0o644)
		f, err := Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		return f
	}
	h1, _ := QuickHash(write("a", "same"))
	h2, _ := QuickHash(write("b", "same"))
	h3, _ := QuickHash(write("c", "diff"))
	if h1 != h2 || h1 == h3 {
		t.Fatalf("hashes %s %s %s", h1, h2, h3)
	}
}

func TestRecursiveScanEntersFoldersButNotBundlesOrHiddenFolders(t *testing.T) {
	dir := t.TempDir()
	touch(t, filepath.Join(dir, "DCIM", "100CANON", "IMG_0001.JPG"))
	touch(t, filepath.Join(dir, ".Trashes", "x.jpg"))
	touch(t, filepath.Join(dir, "Tool.app", "Contents", "Info.plist"))
	touch(t, filepath.Join(dir, "top.pdf"))

	files, _, err := Scan(dir, ScanOptions{Recursive: true})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := names(files), []string{"IMG_0001.JPG", "Tool.app", "top.pdf"}; !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestCopyPlanSkipsContentCopiedBeforeOrTwiceAndIgnoresTrashRules(t *testing.T) {
	src, dest := t.TempDir(), t.TempDir()
	for name, content := range map[string]string{"a.jpg": "same", "b.jpg": "same", "c.jpg": "old", "d.dmg": "x", "e.txt": "y"} {
		os.WriteFile(filepath.Join(src, name), []byte(content), 0o644)
	}
	files, _, _ := Scan(src, ScanOptions{})
	oldHash, _ := QuickHash(files[2])
	p := Planner{
		Dest: dest,
		Copy: true,
		Rules: []Rule{
			extRule("photos", ".jpg", Rule{Category: "Photos"}),
			extRule("installers", ".dmg", Rule{Trash: true}),
			extRule("notes", ".txt", Rule{Rename: MustTemplate("note {name}")}),
		},
		AutoRename: true,
		WasCopied:  func(h string) (bool, error) { return h == oldHash, nil },
	}

	plan, err := p.Build(context.Background(), files)
	if err != nil {
		t.Fatal(err)
	}
	want := []Action{
		{Kind: KindCopy, From: filepath.Join(src, "a.jpg"), To: filepath.Join(dest, "Photos", "a.jpg"), Reason: "rule photos"},
		{Kind: KindCopy, From: filepath.Join(src, "e.txt"), To: filepath.Join(dest, "note e.txt"), Reason: "rule notes"},
	}
	for i := range plan.Actions {
		plan.Actions[i].Hash = ""
	}
	if !reflect.DeepEqual(plan.Actions, want) {
		t.Fatalf("actions\n got %+v\nwant %+v", plan.Actions, want)
	}
	if got := names(filesOf(plan.AlreadyCopied)); !slices.Equal(got, []string{"b.jpg", "c.jpg"}) {
		t.Errorf("already copied %v", got)
	}
	if got := names(filesOf(plan.Skipped)); !slices.Equal(got, []string{"d.dmg"}) {
		t.Errorf("skipped %v", got)
	}
}

func filesOf(paths []string) []File {
	var out []File
	for _, p := range paths {
		out = append(out, File{Path: p})
	}
	return out
}

func TestApplyCopyKeepsSourceAndUndoTrashesTheCopy(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "in", "Tool.app")
	touch(t, filepath.Join(src, "Contents", "Info.plist"))
	if err := os.Symlink("Contents/Info.plist", filepath.Join(src, "link")); err != nil {
		t.Fatal(err)
	}
	to := filepath.Join(dir, "out", "Apps", "Tool.app")
	j, trash := &memJournal{}, dirTrash{filepath.Join(dir, ".Trash")}

	if _, err := Apply(Plan{ID: "p1", Actions: []Action{{Kind: KindCopy, From: src, To: to}}}, j, trash); err != nil {
		t.Fatal(err)
	}
	if !exists(filepath.Join(src, "Contents", "Info.plist")) || !exists(filepath.Join(to, "Contents", "Info.plist")) {
		t.Fatal("copy did not keep the source or create the copy")
	}
	if link, err := os.Readlink(filepath.Join(to, "link")); err != nil || link != "Contents/Info.plist" {
		t.Fatalf("symlink %q, %v", link, err)
	}
	if _, n, err := Undo(j, trash); err != nil || n != 1 {
		t.Fatalf("undo: %d, %v", n, err)
	}
	if exists(to) || !exists(filepath.Join(dir, ".Trash", "Tool.app")) || !exists(src) {
		t.Fatal("undo did not move the copy to the trash")
	}
}

func TestCategoryRuleAsksOnceForCategoryAndFields(t *testing.T) {
	model := &fakeModel{answer: Answer{Category: "Finance", Fields: map[string]string{"date": "2026-11-14", "vendor": "Comcast"}, Reason: "llm m"}}
	p := Planner{Dest: "/dest", Model: model, Rename: MustTemplate("{title}"), Rules: []Rule{
		extRule("finance", ".pdf", Rule{ModelCategories: []string{"Finance"}, Dir: MustTemplate("/Finance/{date:yyyy}"), Rename: MustTemplate("{date} {vendor}")}),
		extRule("pdfs", ".pdf", Rule{Category: "Documents"}),
	}}

	d, err := p.Decide(context.Background(), File{Path: "/in/scan.pdf"})
	if err != nil {
		t.Fatal(err)
	}
	if d.Rule != "finance" || d.Dir != "/Finance/2026" || d.Name != "2026-11-14 Comcast.pdf" {
		t.Fatalf("decision %+v", d)
	}
	if want := []string{"scan.pdf category=yes fields=title,date,vendor"}; !slices.Equal(model.calls, want) {
		t.Fatalf("calls %v, want %v", model.calls, want)
	}
}

func TestCategoryRuleFallsThroughWhenTheCategoryDiffers(t *testing.T) {
	model := &fakeModel{answer: Answer{Category: "Images"}}
	finance := extRule("finance", ".pdf", Rule{ModelCategories: []string{"Finance"}, Trash: true})
	cases := []struct {
		name  string
		rules []Rule
		want  string
	}{
		{"next rule", []Rule{finance, extRule("pdfs", ".pdf", Rule{Category: "Documents"})}, "/dest/Documents"},
		{"model category", []Rule{finance}, "/dest/Images"},
	}
	for _, c := range cases {
		model.calls = nil
		p := Planner{Dest: "/dest", Model: model, Rules: c.rules}
		d, err := p.Decide(context.Background(), File{Path: "/in/a.pdf"})
		if err != nil {
			t.Fatal(err)
		}
		if d.Trash || d.Dir != c.want || len(model.calls) != 1 {
			t.Errorf("%s: decision %+v, calls %v", c.name, d, model.calls)
		}
	}
}

func TestKeepRuleLeavesTheFileAndStopsLaterRulesAndTheFolderRename(t *testing.T) {
	model := &fakeModel{answer: Answer{Category: "Other", Fields: map[string]string{"date": "2026-01-02"}}}
	p := Planner{Dest: "/dest", Model: model, Rename: MustTemplate("{date} {name}"), Rules: []Rule{
		extRule("other", ".pdf", Rule{ModelCategories: []string{"Other"}, Keep: true}),
		extRule("pdfs", ".pdf", Rule{Category: "Documents"}),
	}}
	d, err := p.Decide(context.Background(), File{Path: "/in/a.pdf"})
	if err != nil {
		t.Fatal(err)
	}
	if d.Rule != "other" || d.Dir != "" || d.Name != "" || d.Trash || d.Answer == nil || len(model.calls) != 1 {
		t.Fatalf("decision %+v, calls %v", d, model.calls)
	}
}

func TestCategoryRuleNeverMatchesWithoutAModel(t *testing.T) {
	p := Planner{Dest: "/dest", Rules: []Rule{
		extRule("finance", ".pdf", Rule{ModelCategories: []string{"Finance"}, Trash: true}),
	}}
	d, err := p.Decide(context.Background(), File{Path: "/in/a.pdf"})
	if err != nil || d.Trash || d.Rule != "" {
		t.Fatalf("decision %+v, %v", d, err)
	}
}

func TestPlanGroupsChainedActionsByFile(t *testing.T) {
	p := Plan{Actions: []Action{
		{Kind: KindMove, From: "/in/a.pdf", To: "/in/Docs/a.pdf"},
		{Kind: KindMove, From: "/in/Docs/a.pdf", To: "/in/Docs/2026 a.pdf", Review: true},
		{Kind: KindTrash, From: "/in/b.dmg"},
		{Kind: KindMove, From: "/in/c.png", To: "/in/Images/c.png"},
	}}
	var sizes []int
	for _, g := range p.Groups() {
		sizes = append(sizes, len(g))
	}
	if !slices.Equal(sizes, []int{2, 1, 1}) {
		t.Fatalf("group sizes %v", sizes)
	}
}

func TestTakenIsReadOnlyForTemplatesThatUseIt(t *testing.T) {
	calls := 0
	taken := func(string, string) (time.Time, bool) {
		calls++
		return time.Date(2019, 8, 23, 14, 0, 0, 0, time.UTC), true
	}
	p := Planner{Dest: "/lib", Taken: taken, Rules: []Rule{
		extRule("photos", ".jpg", Rule{Dir: MustTemplate("{taken:yyyy}/{taken:yyyy-mm}")}),
		extRule("docs", ".txt", Rule{Dir: MustTemplate("Docs")}),
	}}
	d, err := p.Decide(context.Background(), File{Path: "/in/a.jpg", Type: "image/jpeg"})
	if err != nil || d.Dir != "/lib/2019/2019-08" {
		t.Fatalf("photo: %+v, %v", d, err)
	}
	if _, err := p.Decide(context.Background(), File{Path: "/in/a.txt"}); err != nil || calls != 1 {
		t.Fatalf("calls = %d, %v", calls, err)
	}
	p.Taken = func(string, string) (time.Time, bool) { return time.Time{}, false }
	if d, _ := p.Decide(context.Background(), File{Path: "/in/b.jpg"}); d.Dir != "" {
		t.Fatalf("a photo without a date must stay: %+v", d)
	}
}
