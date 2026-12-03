package extract

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPlainTextTruncatesAtLimitWithoutSplittingRunes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "notes.txt")
	if err := os.WriteFile(path, []byte("abcé"), 0o644); err != nil {
		t.Fatal(err)
	}

	got, err := Default().Text(path, 4)
	if err != nil || got != "abc" {
		t.Fatalf("got %q, %v; want \"abc\"", got, err)
	}
}

func TestUnknownExtensionReturnsNoText(t *testing.T) {
	got, err := Default().Text("/does/not/exist.bin", 100)
	if err != nil || got != "" {
		t.Fatalf("got %q, %v", got, err)
	}
}
