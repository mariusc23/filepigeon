package recipe

import (
	"context"
	"fmt"
	"mime"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"go.yaml.in/yaml/v4"

	"github.com/mariusc23/filepigeon/internal/config"
	"github.com/mariusc23/filepigeon/internal/core"
)

// Fixtures are the files that test a recipe, and what must happen to each.
type Fixtures struct {
	Params map[string]string `yaml:"params"`
	Files  []FixtureFile     `yaml:"files"`
}

type FixtureFile struct {
	Name string `yaml:"name"`
	// Type is the MIME type. Without it, the extension gives the type.
	Type   string `yaml:"type"`
	Source string `yaml:"source"`
	// Added and Modified are a date such as 2026-03-01, or an age such as
	// 40d or 2w, because age conditions compare with the current time.
	Added      string `yaml:"added"`
	Modified   string `yaml:"modified"`
	Screenshot bool   `yaml:"screenshot"`
	// Taken is the date that a photo or video was taken.
	Taken string `yaml:"taken"`
	// Category and Fields are the answer of the model.
	Category string            `yaml:"category"`
	Fields   map[string]string `yaml:"fields"`
	// OS limits the file to some systems, for rules with an os condition.
	OS config.StringList `yaml:"os"`
	// Expect is the path after the plan, relative to the folder's dest or
	// starting with a place; or trash; or keep, for a file that stays.
	Expect string `yaml:"expect"`
	// Rule is the rule that must decide, if it is set.
	Rule string `yaml:"rule"`
}

// Failure is a fixture file that did not get what it expects.
type Failure struct {
	File string
	Want string
	Got  string
}

func (f Failure) Error() string {
	return fmt.Sprintf("%s: want %s, got %s", f.File, f.Want, f.Got)
}

func ParseFixtures(data []byte) (Fixtures, error) {
	var fx Fixtures
	if err := yaml.Load(data, &fx, yaml.WithKnownFields()); err != nil {
		return Fixtures{}, fmt.Errorf("%s: %w", Test, err)
	}
	if len(fx.Files) == 0 {
		return Fixtures{}, fmt.Errorf("%s: files is empty", Test)
	}
	for _, f := range fx.Files {
		if f.Name == "" || f.Expect == "" {
			return Fixtures{}, fmt.Errorf("%s: each file needs a name and expect", Test)
		}
	}
	return fx, nil
}

// Run adds the recipe to an empty config with a folder in dir, plans each
// fixture file without reading it, and returns the files that got something
// else than they expect. A file whose os condition excludes this computer is
// skipped.
func Run(r Recipe, fx Fixtures, dir string) ([]Failure, error) {
	base := []byte("folders: []\n")
	if r.NeedsModel {
		base = []byte("providers:\n  test:\n    url: http://127.0.0.1:9\n    model: test\nfolders: []\n")
	}
	out, _, err := Add(base, r, AddOptions{Params: fx.Params, Folder: dir})
	if err != nil {
		return nil, err
	}
	cfg, err := config.Parse("", out)
	if err != nil {
		return nil, err
	}
	folder, ok := cfg.Folder(dir)
	if !ok {
		return nil, fmt.Errorf("recipe %s did not add the folder", r.Name)
	}
	rules, err := cfg.FolderRules(folder)
	if err != nil {
		return nil, err
	}
	rename, err := core.ParseTemplate(folder.Rename)
	if err != nil {
		return nil, err
	}
	answers := fixtureModel{}
	taken := map[string]time.Time{}
	planner := core.Planner{Dest: folder.Dest, Rules: rules, Rename: rename, Taken: func(path, _ string) (time.Time, bool) {
		t, ok := taken[path]
		return t, ok
	}}
	if folder.Provider != "" {
		planner.Model = answers
	}

	now := time.Now()
	var failures []Failure
	for _, ff := range fx.Files {
		if len(ff.OS) > 0 && !onOS(ff.OS) {
			continue
		}
		f := core.File{Path: filepath.Join(dir, ff.Name), Type: ff.Type, Source: ff.Source, Screenshot: ff.Screenshot}
		if f.Type == "" {
			f.Type = fixtureType(ff.Name)
		}
		if f.ModTime, err = fixtureTime(ff.Modified, now); err != nil {
			return nil, fmt.Errorf("%s: modified: %w", ff.Name, err)
		}
		if f.Added, err = fixtureTime(ff.Added, now); err != nil {
			return nil, fmt.Errorf("%s: added: %w", ff.Name, err)
		}
		if ff.Taken != "" {
			if taken[f.Path], err = fixtureTime(ff.Taken, now); err != nil {
				return nil, fmt.Errorf("%s: taken: %w", ff.Name, err)
			}
		}
		answers[f.Path] = core.Answer{Category: ff.Category, Fields: ff.Fields}

		d, err := planner.Decide(context.Background(), f)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", ff.Name, err)
		}
		got := outcome(d, f, dir)
		want := ff.Expect
		if want != "trash" && want != "keep" {
			want = config.ExpandPath(want)
			if !filepath.IsAbs(want) {
				want = filepath.Join(folder.Dest, want)
			}
			want = filepath.Clean(want)
		}
		if got != want {
			failures = append(failures, Failure{File: ff.Name, Want: want, Got: got + ruleNote(d)})
		} else if ff.Rule != "" && d.Rule != ff.Rule {
			failures = append(failures, Failure{File: ff.Name, Want: "rule " + ff.Rule, Got: "rule " + d.Rule})
		}
	}
	return failures, nil
}

func ruleNote(d core.Decision) string {
	if d.Rule == "" {
		return " (no rule)"
	}
	return " (rule " + d.Rule + ")"
}

func outcome(d core.Decision, f core.File, dir string) string {
	switch {
	case d.Trash:
		return "trash"
	case d.Dir == "" && d.Name == "":
		return "keep"
	}
	folder, name := d.Dir, d.Name
	if folder == "" {
		folder = dir
	}
	if name == "" {
		name = f.Name()
	}
	return filepath.Clean(filepath.Join(folder, name))
}

// fixtureTypes are types that the mime package knows only from the system's
// MIME database, so that fixtures give the same result on every computer.
var fixtureTypes = map[string]string{
	".heic": "image/heic", ".m4a": "audio/mp4", ".mkv": "video/x-matroska", ".mov": "video/quicktime",
	".mp3": "audio/mpeg", ".mp4": "video/mp4", ".txt": "text/plain", ".wav": "audio/wav", ".zip": "application/zip",
}

func fixtureType(name string) string {
	ext := strings.ToLower(filepath.Ext(name))
	if t, ok := fixtureTypes[ext]; ok {
		return t
	}
	t, _, _ := strings.Cut(mime.TypeByExtension(ext), ";")
	return t
}

type fixtureModel map[string]core.Answer

func (m fixtureModel) Ask(_ context.Context, f core.File, _ bool, _ []string) (core.Answer, error) {
	return m[f.Path], nil
}

func fixtureTime(s string, now time.Time) (time.Time, error) {
	if s == "" {
		return now, nil
	}
	for unit, d := range map[string]time.Duration{"d": 24 * time.Hour, "w": 7 * 24 * time.Hour, "h": time.Hour} {
		if n, err := strconv.Atoi(strings.TrimSuffix(s, unit)); err == nil && strings.HasSuffix(s, unit) {
			return now.Add(-time.Duration(n) * d), nil
		}
	}
	return time.ParseInLocation(time.DateOnly, s, time.Local)
}

func onOS(names config.StringList) bool {
	r := Recipe{Platforms: names}
	return r.OnThisOS()
}

// RunFixtures runs the fixtures file of a recipe in a temporary folder.
func RunFixtures(r Recipe, fixtures []byte) ([]Failure, error) {
	fx, err := ParseFixtures(fixtures)
	if err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp("", "filepigeon-recipe-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	dir, err = filepath.EvalSymlinks(dir)
	if err != nil {
		return nil, err
	}
	return Run(r, fx, dir)
}
