package state

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/mariusc23/filepigeon/internal/core"
)

func writeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func move(from, to string) []core.Action {
	return []core.Action{{Kind: core.KindMove, From: from, To: to}}
}

func queuedPaths(t *testing.T, s *Store, folder string) []string {
	t.Helper()
	items, err := s.Queue(folder)
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, it := range items {
		paths = append(paths, filepath.Base(it.Path))
	}
	return paths
}

func TestSyncQueueKeepsOneItemPerFileAndDropsStaleOnes(t *testing.T) {
	s := open(t)
	dir := t.TempDir()
	a, b, held := filepath.Join(dir, "a.pdf"), filepath.Join(dir, "b.pdf"), filepath.Join(dir, "Documents", "c.pdf")
	for _, p := range []string{a, b, held} {
		writeFile(t, p, "x")
	}
	groups := [][]core.Action{move(a, dir+"/Documents/a.pdf"), move(b, dir+"/Documents/b.pdf"), move(held, dir+"/Documents/2026 c.pdf")}

	if n, err := s.SyncQueue(dir, []string{a, b}, groups); err != nil || n != 3 {
		t.Fatalf("first sync: %d, %v", n, err)
	}
	if n, _ := s.SyncQueue(dir, []string{a, b}, groups); n != 0 {
		t.Fatalf("same plan changed %d items", n)
	}

	os.Remove(a)
	if _, err := s.SyncQueue(dir, []string{b}, nil); err != nil {
		t.Fatal(err)
	}
	if got := queuedPaths(t, s, dir); len(got) != 1 || got[0] != "c.pdf" {
		t.Fatalf("queue %v; want only the held rename outside the scan", got)
	}
}

func TestNewActionsGetANewIDThatIsNeverReused(t *testing.T) {
	s := open(t)
	dir := t.TempDir()
	a := filepath.Join(dir, "a.pdf")
	writeFile(t, a, "x")
	s.SyncQueue(dir, []string{a}, [][]core.Action{move(a, dir+"/Documents/a.pdf")})
	before, _ := s.Queue(dir)

	s.SyncQueue(dir, []string{a}, [][]core.Action{move(a, dir+"/Bills/a.pdf")})
	after, _ := s.Queue(dir)
	if len(after) != 1 || after[0].ID == before[0].ID {
		t.Fatalf("ids before %v, after %v", before, after)
	}
	if _, err := s.QueueItem(before[0].ID); !errors.Is(err, ErrNoItem) {
		t.Fatalf("old id: %v", err)
	}

	cached := move(a, dir+"/Bills/a.pdf")
	cached[0].Reason = "llm (cached)"
	s.SyncQueue(dir, []string{a}, [][]core.Action{cached})
	if same, _ := s.Queue(dir); same[0].ID != after[0].ID || same[0].Actions[0].Reason != "llm (cached)" {
		t.Fatalf("a new reason alone changed the item: %+v", same)
	}
}

func TestRejectedFilesStayOutUntilTheyChange(t *testing.T) {
	s := open(t)
	dir := t.TempDir()
	a := filepath.Join(dir, "a.pdf")
	writeFile(t, a, "x")
	groups := [][]core.Action{move(a, dir+"/Documents/a.pdf")}

	s.SyncQueue(dir, []string{a}, groups)
	items, _ := s.Queue(dir)
	if err := s.Reject(items[0].ID); err != nil {
		t.Fatal(err)
	}
	s.SyncQueue(dir, []string{a}, groups)
	if got := queuedPaths(t, s, dir); len(got) != 0 {
		t.Fatalf("rejected file came back: %v", got)
	}

	writeFile(t, a, "changed")
	os.Chtimes(a, time.Now(), time.Now().Add(time.Minute))
	s.SyncQueue(dir, []string{a}, groups)
	if got := queuedPaths(t, s, dir); len(got) != 1 {
		t.Fatalf("changed file did not come back: %v", got)
	}
}

func TestQueueItemErrorsAndFolderState(t *testing.T) {
	s := open(t)
	if _, err := s.QueueItem(42); !errors.Is(err, ErrNoItem) {
		t.Fatalf("got %v", err)
	}
	if err := s.Reject(42); !errors.Is(err, ErrNoItem) {
		t.Fatalf("got %v", err)
	}

	if err := s.SetPaused(AllFolders, true); err != nil {
		t.Fatal(err)
	}
	if paused, _ := s.Paused("/in"); !paused {
		t.Fatal("pausing all folders did not pause /in")
	}
	s.SetPaused(AllFolders, false)
	s.SetPaused("/in", true)
	if p1, _ := s.Paused("/in"); !p1 {
		t.Fatal("/in is not paused")
	}
	if p2, _ := s.Paused("/other"); p2 {
		t.Fatal("/other is paused")
	}

	s.RecordRun("/in", 2, nil)
	if err := s.RecordRun("/in", 1, errors.New("boom")); err != nil {
		t.Fatal(err)
	}
	st, err := s.Folder("/in")
	if err != nil || !st.Paused || st.Applied != 3 || st.LastError != "boom" || st.LastRun.IsZero() {
		t.Fatalf("state %+v, %v", st, err)
	}
}

type moveTrash struct{ dir string }

func (t moveTrash) Trash(path string) (string, error) {
	to := filepath.Join(t.dir, filepath.Base(path))
	return to, core.Move(path, to)
}
func (t moveTrash) Restore(trashed, original string) error { return core.Move(trashed, original) }

func TestApproveAppliesItemsAsOnePlanThatUndoReverses(t *testing.T) {
	s := open(t)
	dir := t.TempDir()
	a, b := filepath.Join(dir, "a.pdf"), filepath.Join(dir, "b.pdf")
	writeFile(t, a, "a")
	writeFile(t, b, "b")
	held := []core.Action{
		{Kind: core.KindMove, From: a, To: dir + "/Docs/a.pdf"},
		{Kind: core.KindMove, From: dir + "/Docs/a.pdf", To: dir + "/Docs/2026 a.pdf", Review: true},
	}
	s.SyncQueue(dir, []string{a, b}, [][]core.Action{held, move(b, dir+"/Docs/b.pdf")})
	items, _ := s.Queue(dir)

	planID, done, err := s.Approve(items, moveTrash{t.TempDir()})
	if err != nil || done != 2 {
		t.Fatalf("approve: %d, %v", done, err)
	}
	if _, err := os.Stat(dir + "/Docs/2026 a.pdf"); err != nil {
		t.Fatal(err)
	}
	if left, _ := s.Queue(dir); len(left) != 0 {
		t.Fatalf("queue still has %d items", len(left))
	}
	hist, _ := s.History(10)
	if len(hist) != 1 || hist[0].ID != planID || hist[0].Actions != 3 || hist[0].First.From != a {
		t.Fatalf("history %+v", hist)
	}

	if _, n, err := core.UndoPlan(s, moveTrash{}, planID); err != nil || n != 3 {
		t.Fatalf("undo: %d, %v", n, err)
	}
	for _, p := range []string{a, b} {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("not restored: %v", err)
		}
	}
	entries, _ := s.Entries(planID, 10)
	if len(entries) != 3 || !entries[0].Reverted {
		t.Fatalf("entries %+v", entries)
	}
}

func TestApproveKeepsFailedItemsWithTheirError(t *testing.T) {
	s := open(t)
	dir := t.TempDir()
	a := filepath.Join(dir, "a.pdf")
	writeFile(t, a, "a")
	writeFile(t, dir+"/Docs/a.pdf", "taken")
	s.SyncQueue(dir, []string{a}, [][]core.Action{move(a, dir+"/Docs/a.pdf")})
	items, _ := s.Queue(dir)

	if _, done, err := s.Approve(items, moveTrash{}); done != 0 || !errors.Is(err, core.ErrTargetExists) {
		t.Fatalf("approve: %d, %v", done, err)
	}
	left, _ := s.Queue(dir)
	if len(left) != 1 || left[0].Status != StatusFailed || left[0].Error == "" {
		t.Fatalf("queue %+v", left)
	}
}

func TestARejectionHoldsWhenAnotherFolderPlansTheFile(t *testing.T) {
	s := open(t)
	outer := t.TempDir()
	inner := filepath.Join(outer, "inner")
	a := filepath.Join(inner, "a.pdf")
	writeFile(t, a, "x")

	s.SyncQueue(inner, []string{a}, [][]core.Action{move(a, inner+"/Documents/a.pdf")})
	items, _ := s.Queue(inner)
	if err := s.Reject(items[0].ID); err != nil {
		t.Fatal(err)
	}
	trash := [][]core.Action{{{Kind: core.KindTrash, From: a}}}
	if n, err := s.SyncQueue(outer, []string{a}, trash); err != nil || n != 0 {
		t.Fatalf("outer sync: %d, %v", n, err)
	}
	if got := queuedPaths(t, s, outer); len(got) != 0 {
		t.Fatalf("rejected file came back in another folder: %v", got)
	}
}
