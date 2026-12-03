package trash

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseMovedReadsLastLine(t *testing.T) {
	out := "# Moved \"/tmp/a \\\"b\\\".txt\" to \"/Users/me/.Trash/a \\\"b\\\".txt\"\n"
	got, ok := parseMoved(out)
	if !ok || got != `/Users/me/.Trash/a \"b\".txt` {
		t.Fatalf("got %q, %v", got, ok)
	}
	if _, ok := parseMoved("error: no such file"); ok {
		t.Fatal("parsed an error message")
	}
}

func TestFreedesktopTrashWritesInfoAndRestores(t *testing.T) {
	dir := t.TempDir()
	tr := Freedesktop{Dir: filepath.Join(dir, "Trash")}
	var trashed []string
	for range 2 {
		src := filepath.Join(dir, "my file.txt")
		if err := os.WriteFile(src, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		to, err := tr.Trash(src)
		if err != nil {
			t.Fatal(err)
		}
		trashed = append(trashed, to)
	}
	if filepath.Base(trashed[1]) != "my file.2.txt" {
		t.Fatalf("second trash name %q", trashed[1])
	}
	info, err := os.ReadFile(filepath.Join(dir, "Trash", "info", "my file.txt.trashinfo"))
	if err != nil || !strings.Contains(string(info), "Path="+filepath.ToSlash(dir)+"/my%20file.txt\n") {
		t.Fatalf("trashinfo %q, %v", info, err)
	}

	if err := tr.Restore(trashed[0], filepath.Join(dir, "my file.txt")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "Trash", "info", "my file.txt.trashinfo")); !os.IsNotExist(err) {
		t.Fatalf("trashinfo still exists: %v", err)
	}
}
