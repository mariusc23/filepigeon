package core

import (
	"os"
	"path/filepath"
	"testing"
)

var pngHeader = []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\x0dIHDR\x00\x00\x00\x01\x00\x00\x00\x01\x08\x02\x00\x00\x00")

func TestScreenshotDetection(t *testing.T) {
	dir := t.TempDir()
	write := func(name string, extra []byte) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, append(append([]byte{}, pngHeader...), extra...), 0o644); err != nil {
			t.Fatal(err)
		}
		return path
	}
	marked := []byte("iTXtXML:com.adobe.xmp <x:xmpmeta><exif:UserComment>Screenshot</exif:UserComment></x:xmpmeta>")
	cases := map[string]bool{
		write("Screenshot 2026-11-03 at 2.05.52 PM.png", nil): true,
		write("Bildschirmfoto 2026-11-03.png", nil):           true,
		write("IMG_0001.png", marked):                         true,
		write("holiday.png", nil):                             false,
	}
	for path, want := range cases {
		f, err := Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if f.Screenshot != want {
			t.Errorf("%s: screenshot = %v, want %v (type %s)", filepath.Base(path), f.Screenshot, want, f.Type)
		}
	}
	txt := filepath.Join(dir, "Screenshot notes.txt")
	if err := os.WriteFile(txt, []byte("notes"), 0o644); err != nil {
		t.Fatal(err)
	}
	if f, _ := Stat(txt); f.Screenshot {
		t.Error("a text file is not a screenshot")
	}
}
