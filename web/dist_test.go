package web

import (
	"io/fs"
	"maps"
	"path/filepath"
	"slices"
	"testing"

	"github.com/mariusc23/filepigeon/web/internal/bundle"
)

func TestDistMatchesSource(t *testing.T) {
	dir, err := filepath.Abs(".")
	if err != nil {
		t.Fatal(err)
	}
	want, err := bundle.Build(dir)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	err = fs.WalkDir(FS(), ".", func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			got = append(got, path)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if names := slices.Sorted(maps.Keys(want)); !slices.Equal(got, names) {
		t.Fatalf("dist has %q, the build makes %q; run go generate ./web", got, names)
	}
	for name, data := range want {
		have, err := fs.ReadFile(FS(), name)
		if err != nil {
			t.Fatal(err)
		}
		if string(have) != string(data) {
			t.Errorf("dist/%s is out of date; run go generate ./web", name)
		}
	}
}
