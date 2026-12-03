package core

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

type fixedClassifier map[string]Classification

func (c fixedClassifier) Classify(_ context.Context, f File) (Classification, error) {
	if res, ok := c[f.Name()]; ok {
		return res, nil
	}
	return Classification{}, ErrUnclassified
}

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

func TestScanSkipsHiddenDirsAndInProgressDownloads(t *testing.T) {
	dir := t.TempDir()
	touch(t, filepath.Join(dir, "report.pdf"))
	touch(t, filepath.Join(dir, ".DS_Store"))
	touch(t, filepath.Join(dir, "movie.mp4.crdownload"))
	touch(t, filepath.Join(dir, "sub", "nested.pdf"))

	files, err := Scan(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 || files[0].Name() != "report.pdf" {
		t.Fatalf("got %v, want only report.pdf", files)
	}
}

func TestChainFallsThroughUnclassified(t *testing.T) {
	chain := Chain{DefaultExtensionRules, fixedClassifier{"notes": {Category: "Documents", Reason: "fallback"}}}

	got, err := chain.Classify(context.Background(), File{Path: "/x/notes"})
	if err != nil || got.Reason != "fallback" {
		t.Fatalf("got %+v, %v", got, err)
	}
	if _, err := chain.Classify(context.Background(), File{Path: "/x/unknown"}); !errors.Is(err, ErrUnclassified) {
		t.Fatalf("got %v, want ErrUnclassified", err)
	}
}

func TestPlannerPicksFreeNamesOnCollision(t *testing.T) {
	src, dest := t.TempDir(), t.TempDir()
	touch(t, filepath.Join(dest, "Documents", "a.pdf"))
	touch(t, filepath.Join(src, "a.pdf"))
	touch(t, filepath.Join(src, "b.pdf"))
	files, _ := Scan(src)
	classifier := fixedClassifier{
		"a.pdf": {Category: "Documents"},
		"b.pdf": {Category: "Documents", Name: "a"},
	}

	plan, err := Planner{Dest: dest, Classifier: classifier}.Build(context.Background(), files)
	if err != nil {
		t.Fatal(err)
	}
	var targets []string
	for _, m := range plan.Moves {
		targets = append(targets, filepath.Base(m.To))
	}
	if want := []string{"a (2).pdf", "a (3).pdf"}; !slices.Equal(targets, want) {
		t.Fatalf("targets %v, want %v", targets, want)
	}
}

func TestPlannerSkipsUnsafeCategoryAndIgnoresUnsafeName(t *testing.T) {
	src, dest := t.TempDir(), t.TempDir()
	touch(t, filepath.Join(src, "a.pdf"))
	touch(t, filepath.Join(src, "b.pdf"))
	files, _ := Scan(src)
	classifier := fixedClassifier{
		"a.pdf": {Category: "../escape"},
		"b.pdf": {Category: "Documents", Name: "../../etc/passwd"},
	}

	plan, err := Planner{Dest: dest, Classifier: classifier}.Build(context.Background(), files)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Skipped) != 1 || filepath.Base(plan.Skipped[0]) != "a.pdf" {
		t.Fatalf("skipped %v, want a.pdf", plan.Skipped)
	}
	if len(plan.Moves) != 1 || plan.Moves[0].To != filepath.Join(dest, "Documents", "b.pdf") {
		t.Fatalf("moves %+v", plan.Moves)
	}
}

func TestApplyThenUndoRestoresFiles(t *testing.T) {
	dir := t.TempDir()
	a, b := filepath.Join(dir, "a.pdf"), filepath.Join(dir, "b.png")
	touch(t, a)
	touch(t, b)
	j, _ := OpenJournal(filepath.Join(dir, "state", "journal.jsonl"))
	plan := Plan{ID: "p1", Moves: []Move{
		{From: a, To: filepath.Join(dir, "Documents", "a.pdf")},
		{From: b, To: filepath.Join(dir, "Images", "b.png")},
	}}

	if n, err := Apply(plan, j); err != nil || n != 2 {
		t.Fatalf("apply: %d, %v", n, err)
	}
	if exists(a) || !exists(plan.Moves[0].To) {
		t.Fatal("a.pdf was not moved")
	}
	id, n, err := Undo(j)
	if err != nil || id != "p1" || n != 2 {
		t.Fatalf("undo: %s, %d, %v", id, n, err)
	}
	if !exists(a) || !exists(b) {
		t.Fatal("files were not restored")
	}
	if _, _, err := Undo(j); !errors.Is(err, ErrNothingToUndo) {
		t.Fatalf("second undo: %v, want ErrNothingToUndo", err)
	}
}

func TestApplyRefusesToOverwrite(t *testing.T) {
	dir := t.TempDir()
	from, to := filepath.Join(dir, "a.pdf"), filepath.Join(dir, "Documents", "a.pdf")
	touch(t, from)
	touch(t, to)
	j, _ := OpenJournal(filepath.Join(dir, "journal.jsonl"))

	n, err := Apply(Plan{ID: "p1", Moves: []Move{{From: from, To: to}}}, j)
	if n != 0 || !errors.Is(err, ErrTargetExists) {
		t.Fatalf("got %d, %v; want 0, ErrTargetExists", n, err)
	}
	if !exists(from) {
		t.Fatal("source was removed")
	}
}

func TestUndoResumesAfterPartialRestore(t *testing.T) {
	dir := t.TempDir()
	a, b := filepath.Join(dir, "a.pdf"), filepath.Join(dir, "b.pdf")
	touch(t, a)
	touch(t, b)
	j, _ := OpenJournal(filepath.Join(dir, "journal.jsonl"))
	plan := Plan{ID: "p1", Moves: []Move{
		{From: a, To: filepath.Join(dir, "Documents", "a.pdf")},
		{From: b, To: filepath.Join(dir, "Documents", "b.pdf")},
	}}
	if _, err := Apply(plan, j); err != nil {
		t.Fatal(err)
	}
	touch(t, a)

	if _, n, err := Undo(j); n != 1 || !errors.Is(err, ErrTargetExists) {
		t.Fatalf("first undo: %d, %v; want 1, ErrTargetExists", n, err)
	}
	if err := os.Remove(a); err != nil {
		t.Fatal(err)
	}
	if _, n, err := Undo(j); n != 1 || err != nil {
		t.Fatalf("second undo: %d, %v; want 1, nil", n, err)
	}
	if !exists(a) || !exists(b) {
		t.Fatal("files were not restored")
	}
}
