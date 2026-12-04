// Package recipe reads recipes: rules, the categories that they use and a
// folder that uses them, in one YAML file. Add copies a recipe into the text
// of a config. The config never refers to a recipe, so a change to a recipe
// does not change what runs.
package recipe

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strings"

	"go.yaml.in/yaml/v4"

	"github.com/mariusc23/filepigeon/internal/config"
	"github.com/mariusc23/filepigeon/internal/core"
)

// File is the name of a recipe in its folder. Test is the name of its
// fixtures.
const (
	File = "recipe.yaml"
	Test = "test.yaml"
)

type Recipe struct {
	Name        string            `yaml:"name" json:"name"`
	Description string            `yaml:"description" json:"description"`
	Version     int               `yaml:"version" json:"version"`
	Author      string            `yaml:"author" json:"author,omitempty"`
	Platforms   config.StringList `yaml:"platforms" json:"platforms,omitempty"`
	Tags        config.StringList `yaml:"tags" json:"tags,omitempty"`
	Params      []Param           `yaml:"params" json:"params,omitempty"`
	Categories  config.Categories `yaml:"categories" json:"categories,omitempty"`
	Rules       map[string]Rule   `yaml:"rules" json:"-"`
	Folder      Folder            `yaml:"folder" json:"folder"`

	// Source names where the recipe came from, such as "built-in" or a URL.
	Source string `yaml:"-" json:"source"`
	// Sum is the SHA-256 of the recipe file.
	Sum string `yaml:"-" json:"sum"`
	// NeedsModel is true when a rule needs a category or a field from the
	// model, so the folder needs a provider.
	NeedsModel bool `yaml:"-" json:"needs_model"`

	raw []byte
}

type Param struct {
	Name        string `yaml:"name" json:"name"`
	Description string `yaml:"description" json:"description"`
	Default     string `yaml:"default" json:"default"`
}

type Rule struct {
	// Why goes into a comment above the rule in the config.
	Why         string `yaml:"why"`
	config.Rule `yaml:",inline"`
}

// Folder is the folder that the recipe adds its rules to. A config folder
// with the same path gets the rules; otherwise Add adds the folder.
type Folder struct {
	Path   string   `yaml:"path" json:"path"`
	Dest   string   `yaml:"dest" json:"dest,omitempty"`
	Rename string   `yaml:"rename" json:"rename,omitempty"`
	Rules  []string `yaml:"rules" json:"rules"`
}

// maxTags keeps tags useful as filters in a long list of recipes.
const maxTags = 6

var (
	nameRe  = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)
	paramRe = regexp.MustCompile(`\$\{([^}]*)\}`)
)

// Parse reads a recipe and checks it with its default parameters.
func Parse(data []byte, source string) (Recipe, error) {
	sum := sha256.Sum256(data)
	r, err := decode(data, nil)
	if err != nil {
		return Recipe{}, err
	}
	r.raw, r.Source, r.Sum = data, source, hex.EncodeToString(sum[:])
	return r, nil
}

// decode substitutes the parameters into the string values and decodes the
// result. Values without a parameter keep their defaults.
func decode(data []byte, values map[string]string) (Recipe, error) {
	var meta struct {
		Name   string  `yaml:"name"`
		Params []Param `yaml:"params"`
	}
	if err := yaml.Unmarshal(data, &meta); err != nil {
		return Recipe{}, fmt.Errorf("recipe: %w", err)
	}
	where := "recipe " + meta.Name
	set := map[string]string{}
	for _, p := range meta.Params {
		set[p.Name] = p.Default
	}
	for k, v := range values {
		if _, ok := set[k]; !ok {
			return Recipe{}, fmt.Errorf("%s has no parameter %q", where, k)
		}
		set[k] = v
	}

	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return Recipe{}, fmt.Errorf("%s: %w", where, err)
	}
	var bad []string
	var walk func(n *yaml.Node)
	walk = func(n *yaml.Node) {
		for i, c := range n.Content {
			if n.Kind == yaml.MappingNode && i%2 == 0 {
				continue
			}
			if n.Kind == yaml.MappingNode && n.Content[i-1].Value == "params" {
				continue
			}
			if c.Kind == yaml.ScalarNode {
				c.Value = paramRe.ReplaceAllStringFunc(c.Value, func(m string) string {
					v, ok := set[m[2:len(m)-1]]
					if !ok {
						bad = append(bad, m)
					}
					return v
				})
				continue
			}
			walk(c)
		}
	}
	walk(&doc)
	if len(bad) > 0 {
		return Recipe{}, fmt.Errorf("%s uses unknown parameters %s", where, strings.Join(bad, ", "))
	}

	var r Recipe
	if len(doc.Content) == 0 {
		return Recipe{}, errors.New("recipe: the file is empty")
	}
	if err := doc.Content[0].Load(&r, yaml.WithKnownFields()); err != nil {
		return Recipe{}, fmt.Errorf("%s: %w", where, err)
	}
	return r, r.check()
}

func (r *Recipe) check() error {
	where := "recipe " + r.Name
	switch {
	case !nameRe.MatchString(r.Name):
		return fmt.Errorf("recipe name %q: use lowercase letters, digits and '-'", r.Name)
	case strings.TrimSpace(r.Description) == "":
		return fmt.Errorf("%s: description is required", where)
	case r.Version < 1:
		return fmt.Errorf("%s: version must be 1 or more", where)
	case r.Folder.Path == "":
		return fmt.Errorf("%s: folder.path is required", where)
	case len(r.Folder.Rules) == 0:
		return fmt.Errorf("%s: folder.rules is empty", where)
	}
	for _, p := range r.Platforms {
		if !slices.Contains(config.OSNames, strings.ToLower(p)) {
			return fmt.Errorf("%s: unknown platform %q; use %s", where, p, strings.Join(config.OSNames, ", "))
		}
	}
	if len(r.Tags) > maxTags {
		return fmt.Errorf("%s: %d tags; use %d or fewer", where, len(r.Tags), maxTags)
	}
	for _, tag := range r.Tags {
		if !nameRe.MatchString(tag) {
			return fmt.Errorf("%s: tag %q: use lowercase letters, digits and '-'", where, tag)
		}
	}
	for _, p := range r.Params {
		if !nameRe.MatchString(p.Name) || p.Description == "" {
			return fmt.Errorf("%s: parameter %q needs a lowercase name and a description", where, p.Name)
		}
	}
	for _, name := range r.Folder.Rules {
		if _, ok := r.Rules[name]; !ok && !slices.Contains(config.BuiltinRuleNames, name) {
			return fmt.Errorf("%s: folder uses rule %q, which the recipe does not have", where, name)
		}
	}
	cats := []core.Category(r.Categories)
	for _, name := range sortedNames(r.Rules) {
		rule := r.Rules[name]
		forPlatforms := rule.Rule
		if len(forPlatforms.Match.OS) == 0 {
			forPlatforms.Match.OS = r.Platforms
		}
		compiled, err := forPlatforms.Compile(name)
		if err != nil {
			return fmt.Errorf("%s: %w", where, err)
		}
		if !slices.Contains(r.Folder.Rules, name) {
			return fmt.Errorf("%s: rule %s is not in folder.rules", where, name)
		}
		for _, c := range slices.Concat(rule.Match.Category, nonEmpty(rule.Action.Category)) {
			if !slices.ContainsFunc(cats, func(k core.Category) bool { return k.Name == c }) &&
				!slices.ContainsFunc(core.DefaultCategories, func(k core.Category) bool { return k.Name == c }) {
				return fmt.Errorf("%s: rule %s uses category %q, which the recipe does not list", where, name, c)
			}
		}
		if len(compiled.ModelCategories) > 0 || hasModelFields(compiled.Dir, compiled.Rename) {
			r.NeedsModel = true
		}
	}
	if t, err := core.ParseTemplate(r.Folder.Rename); err != nil {
		return fmt.Errorf("%s: folder.rename: %w", where, err)
	} else if hasModelFields(t) {
		r.NeedsModel = true
	}
	return nil
}

func nonEmpty(s string) []string {
	if s == "" {
		return nil
	}
	return []string{s}
}

func hasModelFields(tpls ...core.Template) bool {
	for _, t := range tpls {
		for _, f := range t.Fields() {
			if !slices.Contains(core.BuiltinFields, f) {
				return true
			}
		}
	}
	return false
}

func sortedNames(m map[string]Rule) []string {
	names := make([]string, 0, len(m))
	for n := range m {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

func (r Recipe) OnThisOS() bool {
	if len(r.Platforms) == 0 {
		return true
	}
	for _, p := range r.Platforms {
		p = strings.ToLower(p)
		if p == runtime.GOOS || (p == "macos" && runtime.GOOS == "darwin") {
			return true
		}
	}
	return false
}

type AddOptions struct {
	// Params replace the defaults of the recipe's parameters.
	Params map[string]string
	// Folder puts the rules on this folder instead of the recipe's folder.
	Folder string
	// Provider is the provider of a new folder, for a recipe that needs the
	// model. Without it, Add uses the only provider of the config.
	Provider string
	// NewProvider goes into the config when the folder needs a provider and
	// Provider is empty, such as a model server found on this computer. A
	// provider with its name in the config already is used as it is.
	NewProvider *NamedProvider
}

type NamedProvider struct {
	Name string
	config.Provider
}

// Add writes the recipe into data and returns the new text and the draft as
// it was written. A rule with the name of a different rule in the config gets
// a free name. The result is validated.
func Add(data []byte, r Recipe, opts AddOptions) ([]byte, config.Draft, error) {
	if !r.OnThisOS() {
		return nil, config.Draft{}, fmt.Errorf("recipe %s is for %s", r.Name, strings.Join(r.Platforms, ", "))
	}
	resolved, err := decode(r.raw, opts.Params)
	if err != nil {
		return nil, config.Draft{}, err
	}
	cfg, err := config.Parse("", data)
	if err != nil {
		return nil, config.Draft{}, err
	}

	why := fmt.Sprintf("recipe %s v%d", r.Name, r.Version)
	if r.Source != "" && r.Source != Builtin {
		why += " from " + r.Source + " (sha256 " + r.Sum[:12] + ")"
	}
	d := config.Draft{Categories: []core.Category(resolved.Categories)}
	for _, name := range resolved.Folder.Rules {
		rule, ok := resolved.Rules[name]
		if !ok {
			continue
		}
		text := why
		if w := strings.TrimSpace(rule.Why); w != "" {
			text += ": " + w
		}
		d.Rules = append(d.Rules, config.DraftRule{Name: name, Why: text, Rule: rule.Rule})
	}

	folder := config.DraftFolder{
		Path:     resolved.Folder.Path,
		Dest:     resolved.Folder.Dest,
		Rename:   resolved.Folder.Rename,
		Rules:    resolved.Folder.Rules,
		AddRules: true,
	}
	if opts.Folder != "" {
		folder.Path = opts.Folder
	}
	existing, configured := cfg.Folder(config.ExpandPath(folder.Path))
	if configured && existing.Rename != "" {
		folder.Rename = ""
	}
	if configured && folder.Dest != "" {
		keepDest(d.Rules, folder.Dest, existing.Dest)
		folder.Dest = ""
	}
	if resolved.NeedsModel && (!configured || existing.Provider == "") {
		folder.Provider = opts.Provider
		if np := opts.NewProvider; folder.Provider == "" && np != nil {
			if _, ok := cfg.Providers[np.Name]; !ok {
				if data, err = config.AddProvider(data, np.Name, np.Provider); err != nil {
					return nil, config.Draft{}, err
				}
			}
			folder.Provider = np.Name
		}
		if folder.Provider == "" && len(cfg.Providers) == 1 {
			for name := range cfg.Providers {
				folder.Provider = name
			}
		}
		switch {
		case folder.Provider == "" && len(cfg.Providers) == 0:
			return nil, config.Draft{}, fmt.Errorf("recipe %s needs the model: add a provider to the config first", r.Name)
		case folder.Provider == "":
			names := slices.Sorted(maps.Keys(cfg.Providers))
			return nil, config.Draft{}, fmt.Errorf("recipe %s needs the model: choose a provider (%s)", r.Name, strings.Join(names, ", "))
		}
	}
	d.Folders = []config.DraftFolder{folder}

	out, written, err := config.Merge(data, d, config.MergeOptions{})
	if err != nil {
		return nil, written, err
	}
	merged, err := config.Parse(cfg.Path, out)
	if err == nil {
		err = merged.Validate()
	}
	if err != nil {
		return nil, written, fmt.Errorf("the config with recipe %s is not valid: %w", r.Name, err)
	}
	return out, written, nil
}

// keepDest makes the relative moves of rules relative to dest instead of the
// folder's own dest, because a recipe must not change the dest of a folder
// that the config has: the folder's other rules use it too.
func keepDest(rules []config.DraftRule, dest, folderDest string) {
	if filepath.Clean(config.ExpandPath(dest)) == filepath.Clean(folderDest) {
		return
	}
	for i := range rules {
		move := rules[i].Rule.Action.Move
		if move == "" || filepath.IsAbs(config.ExpandPath(move)) {
			continue
		}
		rules[i].Rule.Action.Move = strings.TrimSuffix(dest, "/") + "/" + move
	}
}

// Builtin is the source of the recipes in the binary.
const Builtin = "built-in"

// LoadDir reads the recipes in the folders of fsys, one folder for each
// recipe.
func LoadDir(fsys fs.FS, source string) ([]Recipe, error) {
	entries, err := fs.ReadDir(fsys, ".")
	if err != nil {
		return nil, err
	}
	var out []Recipe
	var errs []error
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		data, err := fs.ReadFile(fsys, path.Join(e.Name(), File))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			errs = append(errs, err)
			continue
		}
		r, err := Parse(data, source)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", e.Name(), err))
			continue
		}
		if r.Name != e.Name() {
			errs = append(errs, fmt.Errorf("%s: the folder must have the name of the recipe, %s", e.Name(), r.Name))
			continue
		}
		out = append(out, r)
	}
	return out, errors.Join(errs...)
}

func Find(rs []Recipe, name string) (Recipe, bool) {
	i := slices.IndexFunc(rs, func(r Recipe) bool { return r.Name == name })
	if i < 0 {
		return Recipe{}, false
	}
	return rs[i], true
}

// YAML is the recipe file as it was read.
func (r Recipe) YAML() []byte { return bytes.Clone(r.raw) }
