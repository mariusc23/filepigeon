package state

import (
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/mariusc23/filepigeon/internal/core"
)

func open(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "state", "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestPendingReturnsLatestPlanWithUnrevertedEntries(t *testing.T) {
	s := open(t)
	if id, entries, err := s.Pending(""); err != nil || id != "" || entries != nil {
		t.Fatalf("empty store: %q %v %v", id, entries, err)
	}
	s.Record("p1", core.Action{Kind: core.KindMove, From: "/a", To: "/b"})
	s.Record("p2", core.Action{Kind: core.KindTrash, From: "/c", To: "/t/c", Reason: "rule x"})
	s.Record("p2", core.Action{Kind: core.KindMove, From: "/d", To: "/e"})

	id, entries, err := s.Pending("")
	if err != nil || id != "p2" || len(entries) != 2 || entries[0].Action.Kind != core.KindTrash || entries[0].Action.Reason != "rule x" {
		t.Fatalf("pending: %q %+v %v", id, entries, err)
	}
	for _, e := range entries {
		s.MarkReverted(e.ID)
	}
	if id, entries, _ := s.Pending(""); id != "p1" || len(entries) != 1 {
		t.Fatalf("after revert: %q %+v", id, entries)
	}
}

func TestCacheRoundTripAndOverwrite(t *testing.T) {
	s := open(t)
	if _, ok, err := s.CacheGet("k"); ok || err != nil {
		t.Fatalf("miss: %v %v", ok, err)
	}
	s.CachePut("k", []byte("one"))
	s.CachePut("k", []byte("two"))
	if v, ok, err := s.CacheGet("k"); !ok || err != nil || string(v) != "two" {
		t.Fatalf("hit: %q %v %v", v, ok, err)
	}
}

func TestWasCopiedIgnoresRevertedCopies(t *testing.T) {
	s := open(t)
	s.Record("p1", core.Action{Kind: core.KindCopy, From: "/a", To: "/b", Hash: "h1"})
	s.Record("p1", core.Action{Kind: core.KindMove, From: "/c", To: "/d", Hash: "h2"})

	for hash, want := range map[string]bool{"h1": true, "h2": false, "h3": false} {
		if got, err := s.WasCopied(hash); err != nil || got != want {
			t.Errorf("WasCopied(%s) = %v, %v; want %v", hash, got, err, want)
		}
	}
	_, entries, _ := s.Pending("")
	s.MarkReverted(entries[0].ID)
	if got, _ := s.WasCopied("h1"); got {
		t.Error("a reverted copy still counts")
	}
}

func TestOpenMigratesAnOldDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(migrations[0] + `PRAGMA user_version = 1;`); err != nil {
		t.Fatal(err)
	}
	db.Exec(`INSERT INTO journal (plan_id, at, kind, from_path, to_path) VALUES ('old', 'now', 'move', '/a', '/b')`)
	db.Close()

	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if id, entries, err := s.Pending(""); err != nil || id != "old" || len(entries) != 1 {
		t.Fatalf("after migration: %q %+v %v", id, entries, err)
	}
	if err := s.Record("new", core.Action{Kind: core.KindCopy, From: "/x", To: "/y", Hash: "h"}); err != nil {
		t.Fatal(err)
	}
}
