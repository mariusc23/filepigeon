package core

import (
	"context"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"testing"
)

func TestBuildChainsTagAfterMove(t *testing.T) {
	src, dest := t.TempDir(), t.TempDir()
	touch(t, filepath.Join(src, "a.pdf"))
	touch(t, filepath.Join(src, "b.txt"))
	files, _, _ := Scan(src, ScanOptions{})
	p := Planner{Dest: dest, Rules: []Rule{
		extRule("pdf", ".pdf", Rule{Category: "Docs", Tags: []string{"Paper"}}),
		extRule("txt", ".txt", Rule{Tags: []string{"Note"}}),
	}}
	plan, err := p.Build(context.Background(), files)
	if err != nil {
		t.Fatal(err)
	}
	moved := filepath.Join(dest, "Docs", "a.pdf")
	b := filepath.Join(src, "b.txt")
	want := [][]Action{
		{
			{Kind: KindMove, From: filepath.Join(src, "a.pdf"), To: moved, Reason: "rule pdf"},
			{Kind: KindTag, From: moved, To: moved, Tags: []string{"Paper"}, Reason: "rule pdf"},
		},
		{{Kind: KindTag, From: b, To: b, Tags: []string{"Note"}, Reason: "rule txt"}},
	}
	if got := plan.Groups(); !reflect.DeepEqual(got, want) {
		t.Fatalf("groups\n got %+v\nwant %+v", got, want)
	}
}

func TestTagThenUndoRemovesOnlyAddedTags(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("tags need extended attributes")
	}
	path := filepath.Join(t.TempDir(), "a.txt")
	touch(t, path)
	if _, err := AddTags(path, []string{"Keep"}); err != nil {
		t.Skipf("the file system does not take tags: %v", err)
	}
	j := &memJournal{}
	plan := Plan{ID: "p1", Actions: []Action{{Kind: KindTag, From: path, To: path, Tags: []string{"keep", "Work"}}}}
	if _, err := Apply(plan, j, nil); err != nil {
		t.Fatal(err)
	}
	if got := Tags(path); !slices.Equal(got, []string{"Keep", "Work"}) {
		t.Fatalf("tags after apply = %v", got)
	}
	if _, _, err := Undo(j, nil); err != nil {
		t.Fatal(err)
	}
	if got := Tags(path); !slices.Equal(got, []string{"Keep"}) {
		t.Fatalf("tags after undo = %v", got)
	}
}
