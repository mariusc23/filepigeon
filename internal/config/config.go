package config

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/robfig/cron/v3"
	"go.yaml.in/yaml/v4"

	"github.com/mariusc23/filepigeon/internal/core"
)

const (
	ModeReview = "review"
	ModeAuto   = "auto"
)

// These levels limit only the browser session. A request that sends the token
// as a bearer token, as the CLI does, can do all actions.
const (
	AccessFull   = "full"
	AccessReview = "review"
	AccessRead   = "read"
)

var AccessLevels = []string{AccessFull, AccessReview, AccessRead}

type Config struct {
	Path       string              `yaml:"-"`
	Providers  map[string]Provider `yaml:"providers"`
	Categories Categories          `yaml:"categories"`
	Folders    []Folder            `yaml:"folders"`
	Rules      map[string]Rule     `yaml:"rules"`
	Web        Web                 `yaml:"web"`
}

type Web struct {
	Access string `yaml:"access"`
}

func (w Web) Level() string {
	if w.Access == "" {
		return AccessFull
	}
	return w.Access
}

type Provider struct {
	URL       string `yaml:"url"`
	Model     string `yaml:"model"`
	APIKeyEnv string `yaml:"api_key_env"`
	Vision    bool   `yaml:"vision"`
}

type Folder struct {
	Path         string   `yaml:"path"`
	Mode         string   `yaml:"mode"`
	Dest         string   `yaml:"dest"`
	Provider     string   `yaml:"provider"`
	Rules        []string `yaml:"rules"`
	Rename       string   `yaml:"rename"`
	AutoRename   bool     `yaml:"auto_rename"`
	MetadataOnly bool     `yaml:"metadata_only"`
	Copy         bool     `yaml:"copy"`
	Recursive    bool     `yaml:"recursive"`
	Settle       Duration `yaml:"settle"`
	Schedule     string   `yaml:"schedule"`
	// OS limits the folder to some systems. Parse leaves out a folder that
	// is for other systems.
	OS StringList `yaml:"os"`
	// Index is the position of the folder in the file. It is not always the
	// position in Config.Folders, because Parse leaves out folders for other
	// systems. Use Index to edit the text.
	Index int `yaml:"-"`
}

type Categories []core.Category

func (c *Categories) UnmarshalYAML(node *yaml.Node) error {
	switch node.Kind {
	case yaml.SequenceNode:
		var names []string
		if err := node.Load(&names); err != nil {
			return err
		}
		for _, n := range names {
			*c = append(*c, core.Category{Name: n})
		}
	case yaml.MappingNode:
		for i := 0; i+1 < len(node.Content); i += 2 {
			*c = append(*c, core.Category{Name: node.Content[i].Value, Description: node.Content[i+1].Value})
		}
	default:
		return fmt.Errorf("line %d: categories must be a list or a mapping", node.Line)
	}
	return nil
}

func DefaultPath() string {
	dir := os.Getenv("XDG_CONFIG_HOME")
	if dir == "" {
		home, _ := os.UserHomeDir()
		dir = filepath.Join(home, ".config")
	}
	return filepath.Join(dir, "filepigeon", "config.yaml")
}

func Load(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return Parse(path, data)
}

func Parse(path string, data []byte) (*Config, error) {
	cfg := &Config{Path: path}
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("%s: %w%s", path, err, placeHint(data))
	}
	if len(doc.Content) == 0 {
		return cfg, nil
	}
	fixFlowPlaces(&doc)
	if err := doc.Content[0].Load(cfg, yaml.WithKnownFields()); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	var here []Folder
	for i, f := range cfg.Folders {
		f.Index = i
		on, err := onThisOS(f.OS)
		if err != nil {
			return nil, fmt.Errorf("%s: folder %s: %w", path, f.Path, err)
		}
		if on {
			here = append(here, f)
		}
	}
	cfg.Folders = here
	for i := range cfg.Folders {
		f := &cfg.Folders[i]
		f.Path = ExpandPath(f.Path)
		f.Dest = ExpandPath(f.Dest)
		if f.Dest == "" {
			f.Dest = f.Path
		}
		if f.Mode == "" {
			f.Mode = ModeReview
		}
	}
	return cfg, nil
}

func (c *Config) CategoryList() []core.Category {
	if len(c.Categories) == 0 {
		return core.DefaultCategories
	}
	return c.Categories
}

func (c *Config) Folder(path string) (Folder, bool) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return Folder{}, false
	}
	for _, f := range c.Folders {
		if filepath.Clean(f.Path) == abs {
			return f, true
		}
	}
	return Folder{}, false
}

func (c *Config) Validate() error {
	var errs []error
	fail := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }

	if c.Web.Access != "" && !slices.Contains(AccessLevels, c.Web.Access) {
		fail("web: access must be one of %s", strings.Join(AccessLevels, ", "))
	}
	for name, p := range c.Providers {
		if p.URL == "" || p.Model == "" {
			fail("provider %s: url and model are required", name)
		}
	}
	for name, r := range c.Rules {
		if _, err := r.Compile(name); err != nil {
			errs = append(errs, err)
		}
		for _, cat := range r.Match.Category {
			if !slices.ContainsFunc(c.CategoryList(), func(k core.Category) bool { return k.Name == cat }) {
				fail("rule %s: category %q is not in categories", name, cat)
			}
		}
	}
	if extRules, _ := builtinRules("extensions", c.CategoryList()); len(extRules) == 0 && slices.ContainsFunc(c.Folders, func(f Folder) bool { return slices.Contains(f.Rules, "extensions") }) {
		names := make([]string, len(core.DefaultCategories))
		for i, d := range core.DefaultCategories {
			names[i] = d.Name
		}
		fail("rule extensions does nothing: categories has none of %s", strings.Join(names, ", "))
	}
	seen := map[string]bool{}
	for i, f := range c.Folders {
		where := fmt.Sprintf("folder %d (%s)", i+1, f.Path)
		switch {
		case f.Path == "":
			fail("folder %d: path is required", i+1)
			continue
		case cmp.Or(badPlace(f.Path), badPlace(f.Dest)) != "":
			fail("%s: unknown place {%s}; use one of %s", where, cmp.Or(badPlace(f.Path), badPlace(f.Dest)), strings.Join(Places, ", "))
		case !filepath.IsAbs(f.Path) || !filepath.IsAbs(f.Dest):
			fail("%s: path and dest must be absolute, or start with ~/ or a place such as {downloads}", where)
		case seen[filepath.Clean(f.Path)]:
			fail("%s: listed twice", where)
		}
		seen[filepath.Clean(f.Path)] = true
		if info, err := os.Stat(f.Path); err != nil || !info.IsDir() {
			fail("%s: not a folder", where)
		}
		if err := f.CheckLayout(); err != nil {
			fail("%s: %w", where, err)
		}
		if f.Mode != ModeReview && f.Mode != ModeAuto {
			fail("%s: mode must be %q or %q", where, ModeReview, ModeAuto)
		}
		if _, ok := c.Providers[f.Provider]; f.Provider != "" && !ok {
			fail("%s: unknown provider %q", where, f.Provider)
		}
		for _, r := range f.Rules {
			rule, ok := c.Rules[r]
			switch {
			case !ok && !slices.Contains(BuiltinRuleNames, r):
				fail("%s: unknown rule %q", where, r)
			case len(rule.Match.Category) > 0 && f.Provider == "":
				fail("%s: rule %s matches on category, so the folder needs a provider", where, r)
			}
		}
		if _, err := core.ParseTemplate(f.Rename); err != nil {
			fail("%s: rename: %w", where, err)
		}
		if _, err := f.ParseSchedule(); err != nil {
			fail("%s: schedule: %w", where, err)
		}
	}
	return errors.Join(errs...)
}

func (f Folder) ScanOptions(defaultSettle time.Duration) core.ScanOptions {
	settle := time.Duration(f.Settle)
	if settle == 0 {
		settle = defaultSettle
	}
	return core.ScanOptions{Settle: settle, Recursive: f.Recursive}
}

// ParseSchedule returns nil when the folder has no schedule.
func (f Folder) ParseSchedule() (cron.Schedule, error) {
	if f.Schedule == "" {
		return nil, nil
	}
	return cron.ParseStandard(f.Schedule)
}

func (f Folder) CheckLayout() error {
	if !f.Copy && !f.Recursive {
		return nil
	}
	rel, err := filepath.Rel(filepath.Clean(f.Path), filepath.Clean(f.Dest))
	if err == nil && (rel == "." || !strings.HasPrefix(rel, "..")) {
		return errors.New("copy and recursive need a dest outside the folder")
	}
	return nil
}

func (c *Config) FolderRules(f Folder) ([]core.Rule, error) {
	var rules []core.Rule
	for _, name := range f.Rules {
		if builtin, ok := builtinRules(name, c.CategoryList()); ok {
			rules = append(rules, builtin...)
			continue
		}
		r, ok := c.Rules[name]
		if !ok {
			return nil, fmt.Errorf("unknown rule %q", name)
		}
		compiled, err := r.Compile(name)
		if err != nil {
			return nil, err
		}
		rules = append(rules, compiled)
	}
	return rules, nil
}
