package core

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestAddedTimeFollowsMove(t *testing.T) {
	src := filepath.Join(t.TempDir(), "a.txt")
	if err := os.WriteFile(src, []byte("a"), 0o644); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-48 * time.Hour)
	if err := os.Chtimes(src, old, old); err != nil {
		t.Fatal(err)
	}
	before := time.Now().Add(-time.Second)
	dst := filepath.Join(t.TempDir(), "a.txt")
	if err := os.Rename(src, dst); err != nil {
		t.Fatal(err)
	}
	added, ok := addedTime(dst)
	if !ok {
		t.Skip("the file system does not record the date added")
	}
	if added.Before(before) {
		t.Fatalf("added = %v, want after %v", added, before)
	}
	f, err := Stat(dst)
	if err != nil {
		t.Fatal(err)
	}
	if !f.Added.Equal(added) {
		t.Fatalf("Stat added = %v, want %v", f.Added, added)
	}
}
