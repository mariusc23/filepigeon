package photo

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestTakenFromFileName(t *testing.T) {
	path := filepath.Join(t.TempDir(), "IMG_20190823_142359.jpg")
	if err := os.WriteFile(path, []byte("\xff\xd8\xff\xd9"), 0o644); err != nil {
		t.Fatal(err)
	}
	got, ok := Taken(path, "image/jpeg")
	if !ok || got.Format(time.DateTime) != "2019-08-23 14:23:59" {
		t.Fatalf("taken = %v, %v", got, ok)
	}
	if _, ok := Taken(path, "application/pdf"); ok {
		t.Fatal("a PDF has no date taken")
	}
	undated := filepath.Join(t.TempDir(), "holiday.jpg")
	if err := os.WriteFile(undated, []byte("\xff\xd8\xff\xd9"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, ok := Taken(undated, "image/jpeg"); ok {
		t.Fatal("no metadata and no date in the name must give no date")
	}
}
