package config

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/mariusc23/filepigeon/internal/core"
)

func TestExpandPathReplacesALeadingPlace(t *testing.T) {
	home, _ := os.UserHomeDir()
	downloads, ok := Place("downloads")
	if !ok {
		t.Fatal("no downloads place")
	}
	cases := map[string]string{
		"~":                    home,
		"~/Notes":              filepath.Join(home, "Notes"),
		"{home}":               home,
		"{downloads}":          downloads,
		"{downloads}/Invoices": filepath.Join(downloads, "Invoices"),
		"{nowhere}/Invoices":   "{nowhere}/Invoices",
		"{category}/Archive":   "{category}/Archive",
		"{downloads}Invoices":  "{downloads}Invoices",
		"/abs/{downloads}":     "/abs/{downloads}",
	}
	for in, want := range cases {
		if got := ExpandPath(in); got != want {
			t.Errorf("ExpandPath(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestEveryPlaceHasAFolderOnThisComputer(t *testing.T) {
	for _, name := range Places {
		dir, ok := Place(name)
		if !ok || !filepath.IsAbs(dir) {
			t.Errorf("place %s: %q", name, dir)
		}
	}
}

func TestUserDirsReadsTheXDGFile(t *testing.T) {
	data := []byte(`# written by xdg-user-dirs-update
XDG_DESKTOP_DIR="$HOME/Bureau"
XDG_DOWNLOAD_DIR="$HOME/Téléchargements"
XDG_MUSIC_DIR="/srv/music"
XDG_PICTURES_DIR="$HOME"
XDG_VIDEOS_DIR="relative/videos"
XDG_TEMPLATES_DIR="$HOME/Modèles"
`)
	got := userDirs(data, "/home/ana")
	want := map[string]string{
		"desktop":   "/home/ana/Bureau",
		"downloads": "/home/ana/Téléchargements",
		"music":     "/srv/music",
		"pictures":  "/home/ana",
	}
	if len(got) != len(want) {
		t.Fatalf("got %v", got)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s: got %q, want %q", k, got[k], v)
		}
	}
}

func TestParseReadsAnUnquotedPlaceAsAPath(t *testing.T) {
	cfg, err := Parse("config.yaml", []byte("folders:\n  - path: {downloads}\n    dest: {documents}\n"))
	if err != nil {
		t.Fatal(err)
	}
	downloads, _ := Place("downloads")
	documents, _ := Place("documents")
	if f := cfg.Folders[0]; f.Path != downloads || f.Dest != documents {
		t.Fatalf("folder %+v", f)
	}
}

func TestParseTellsToQuoteAPathThatStartsWithAPlace(t *testing.T) {
	_, err := Parse("config.yaml", []byte("folders:\n  - path: {downloads}/Invoices\n"))
	if err == nil || !strings.Contains(err.Error(), `path: "{downloads}/Invoices"`) {
		t.Fatalf("err %v", err)
	}
	if _, err := Parse("config.yaml", []byte("folders:\n  - path: \"{downloads}/Invoices\"\n")); err != nil {
		t.Fatal(err)
	}
}

func TestValidateNamesAnUnknownPlace(t *testing.T) {
	cfg, err := Parse("config.yaml", []byte("folders:\n  - path: \"{dowloads}\"\n"))
	if err != nil {
		t.Fatal(err)
	}
	err = cfg.Validate()
	if err == nil || !strings.Contains(err.Error(), "unknown place {dowloads}") || strings.Contains(err.Error(), "must be absolute") {
		t.Fatalf("err %v", err)
	}
}

func TestMoveCanStartWithAPlaceButNotWithAField(t *testing.T) {
	documents, _ := Place("documents")
	cases := map[string]string{
		"{documents}/Finance/{created:yyyy}": filepath.Join(documents, "Finance", "2026"),
		"{category}/Archive":                 "Finance/Archive",
	}
	for move, want := range cases {
		r := Rule{Match: Match{Ext: StringList{"pdf"}}, Action: RuleAction{Move: move}}
		compiled, err := r.Compile("r")
		if err != nil {
			t.Fatalf("%s: %v", move, err)
		}
		got, ok := compiled.Dir.Render(core.Values{"created": "2026-03-04", "category": "Finance"})
		if !ok || got != want {
			t.Errorf("%s: got %q, want %q", move, got, want)
		}
	}
}

func TestInstallerTypeMatchesTheInstallersOfEverySystem(t *testing.T) {
	rule, err := Rule{Match: Match{Type: StringList{"installer"}}, Action: RuleAction{Move: "Installers"}}.Compile("installers")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range []core.File{
		{Path: "/d/App.dmg"}, {Path: "/d/App.pkg"}, {Path: "/d/app.deb"}, {Path: "/d/app.rpm"},
		{Path: "/d/App.AppImage"}, {Path: "/d/app.flatpakref"}, {Path: "/d/setup.EXE"}, {Path: "/d/setup.msi"},
		{Path: "/d/download", Type: "application/x-ms-installer"},
	} {
		if !rule.Match(f) {
			t.Errorf("%s (%s) is not an installer", f.Path, f.Type)
		}
	}
	if rule.Match(core.File{Path: "/d/notes.txt", Type: "text/plain"}) {
		t.Error("notes.txt is an installer")
	}
}

func TestOSConditionLimitsRulesAndFolders(t *testing.T) {
	here, other := runtime.GOOS, "windows"
	if here == "windows" {
		other = "linux"
	}
	for names, want := range map[string]bool{here: true, other: false, other + ", " + here: true} {
		rule, err := Rule{Match: Match{Ext: StringList{"pdf"}, OS: strings.Split(names, ", ")}, Action: RuleAction{Move: "PDF"}}.Compile("r")
		if err != nil {
			t.Fatal(err)
		}
		if got := rule.Match(core.File{Path: "/d/a.pdf"}); got != want {
			t.Errorf("os %s: match %v, want %v", names, got, want)
		}
	}
	if _, err := (Rule{Match: Match{Ext: StringList{"pdf"}, OS: StringList{"beos"}}, Action: RuleAction{Move: "PDF"}}).Compile("r"); err == nil || !strings.Contains(err.Error(), `unknown os "beos"`) {
		t.Fatalf("err %v", err)
	}

	cfg, err := Parse("config.yaml", []byte("folders:\n  - path: /here\n  - path: /there\n    os: ["+other+"]\n  - path: /mac\n    os: [macos]\n"))
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, f := range cfg.Folders {
		paths = append(paths, f.Path)
	}
	want := "/here"
	if here == "darwin" {
		want = "/here /mac"
	}
	if strings.Join(paths, " ") != want {
		t.Fatalf("folders %v, want %s", paths, want)
	}
}
