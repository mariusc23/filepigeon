package config

import (
	"fmt"
	"path"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"go.yaml.in/yaml/v4"

	"github.com/mariusc23/filepigeon/internal/core"
)

type Rule struct {
	Match  Match      `yaml:"match"`
	Action RuleAction `yaml:"action"`
}

type Match struct {
	Ext      StringList `yaml:"ext"`
	Type     StringList `yaml:"type"`
	Name     StringList `yaml:"name"`
	Source   StringList `yaml:"source"`
	Category StringList `yaml:"category"`
	Size     string     `yaml:"size"`
	Age      string     `yaml:"age"`
	Added    string     `yaml:"added"`
	// Screenshot is a pointer, so that screenshot: false can exclude
	// screenshots while a missing key matches every file.
	Screenshot *bool      `yaml:"screenshot"`
	OS         StringList `yaml:"os"`
}

type RuleAction struct {
	Trash    bool
	Keep     bool
	Move     string
	Rename   string
	Category string
	Tag      StringList
}

type actionFields struct {
	Move     string     `yaml:"move"`
	Rename   string     `yaml:"rename"`
	Category string     `yaml:"category"`
	Tag      StringList `yaml:"tag"`
}

func (a *RuleAction) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind == yaml.ScalarNode {
		switch node.Value {
		case "trash":
			a.Trash = true
		case "keep":
			a.Keep = true
		default:
			return fmt.Errorf("line %d: action %q: use trash, keep, or a mapping with move, rename, category or tag", node.Line, node.Value)
		}
		return nil
	}
	var m actionFields
	if err := node.Load(&m, yaml.WithKnownFields()); err != nil {
		return err
	}
	a.Move, a.Rename, a.Category, a.Tag = m.Move, m.Rename, m.Category, m.Tag
	return nil
}

type StringList []string

func (s *StringList) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind == yaml.ScalarNode {
		*s = StringList{node.Value}
		return nil
	}
	var list []string
	if err := node.Load(&list); err != nil {
		return err
	}
	*s = list
	return nil
}

type Duration time.Duration

func (d *Duration) UnmarshalYAML(node *yaml.Node) error {
	v, err := parseDuration(node.Value)
	if err != nil {
		return fmt.Errorf("line %d: %w", node.Line, err)
	}
	*d = Duration(v)
	return nil
}

var typeAliases = map[string][]string{
	"archive":   {"application/zip", "application/x-7z-compressed", "application/gzip", "application/x-tar", "application/x-rar-compressed", "application/x-bzip2", "application/x-xz", "application/zstd"},
	"audio":     {"audio/"},
	"image":     {"image/"},
	"installer": {"application/vnd.debian.binary-package", "application/x-rpm", "application/x-xar", "application/x-ms-installer", "application/vnd.microsoft.portable-executable", "application/x-apple-diskimage"},
	"pdf":       {"application/pdf"},
	"text":      {"text/"},
	"video":     {"video/"},
}

// typeExts adds extensions to a type alias, for files whose content does not
// show the type: a disk image has its mark at the end, and an AppImage is a
// plain ELF program.
var typeExts = map[string][]string{
	"installer": {".apk", ".appimage", ".appx", ".deb", ".dmg", ".exe", ".flatpakref", ".mpkg", ".msi", ".msix", ".pkg", ".rpm", ".snap"},
}

// OSNames are the values of an os condition. macos is another name for
// darwin.
var OSNames = []string{"darwin", "macos", "linux", "windows"}

// onThisOS reports whether the os condition includes this computer. An empty
// condition includes every computer.
func onThisOS(names StringList) (bool, error) {
	if len(names) == 0 {
		return true, nil
	}
	on := false
	for _, n := range names {
		n = strings.ToLower(n)
		if !slices.Contains(OSNames, n) {
			return false, fmt.Errorf("unknown os %q; use %s", n, strings.Join(OSNames, ", "))
		}
		if n == "macos" {
			n = "darwin"
		}
		on = on || n == runtime.GOOS
	}
	return on, nil
}

func (r Rule) Compile(name string) (core.Rule, error) {
	fail := func(format string, args ...any) (core.Rule, error) {
		return core.Rule{}, fmt.Errorf("rule %s: "+format, append([]any{name}, args...)...)
	}
	var preds []func(core.File) bool
	m := r.Match

	if len(m.Ext) > 0 {
		exts := map[string]bool{}
		for _, e := range m.Ext {
			exts["."+strings.ToLower(strings.TrimPrefix(e, "."))] = true
		}
		preds = append(preds, func(f core.File) bool { return exts[f.Ext()] })
	}
	if len(m.Type) > 0 {
		var prefixes, exact []string
		exts := map[string]bool{}
		for _, t := range m.Type {
			t = strings.ToLower(t)
			switch {
			case strings.HasSuffix(t, "/*"):
				prefixes = append(prefixes, strings.TrimSuffix(t, "*"))
			case strings.Contains(t, "/"):
				exact = append(exact, t)
			default:
				alias, ok := typeAliases[t]
				if !ok {
					return fail("unknown type %q", t)
				}
				for _, a := range alias {
					if strings.HasSuffix(a, "/") {
						prefixes = append(prefixes, a)
					} else {
						exact = append(exact, a)
					}
				}
				for _, e := range typeExts[t] {
					exts[e] = true
				}
			}
		}
		preds = append(preds, func(f core.File) bool {
			if exts[f.Ext()] {
				return true
			}
			mime, _, _ := strings.Cut(f.Type, ";")
			for _, p := range prefixes {
				if strings.HasPrefix(mime, p) {
					return true
				}
			}
			for _, e := range exact {
				if mime == e {
					return true
				}
			}
			return false
		})
	}
	if len(m.Name) > 0 {
		var globs []string
		for _, g := range m.Name {
			g = strings.ToLower(g)
			if _, err := path.Match(g, ""); err != nil {
				return fail("name %q: %v", g, err)
			}
			globs = append(globs, g)
		}
		preds = append(preds, func(f core.File) bool {
			n := strings.ToLower(f.Name())
			for _, g := range globs {
				if ok, _ := path.Match(g, n); ok {
					return true
				}
			}
			return false
		})
	}
	if len(m.Source) > 0 {
		var hosts []string
		for _, h := range m.Source {
			hosts = append(hosts, strings.ToLower(h))
		}
		preds = append(preds, func(f core.File) bool {
			host := f.SourceHost()
			if host == "" {
				return false
			}
			for _, h := range hosts {
				if ok, _ := path.Match(h, host); ok || host == h || strings.HasSuffix(host, "."+h) {
					return true
				}
			}
			return false
		})
	}
	if m.Size != "" {
		op, n, err := parseCompare(m.Size, parseSize)
		if err != nil {
			return fail("size: %v", err)
		}
		preds = append(preds, func(f core.File) bool { return !f.Bundle && compare(op, f.Size, n) })
	}
	for _, c := range []struct {
		field string
		value string
		at    func(core.File) time.Time
	}{
		{"age", m.Age, func(f core.File) time.Time { return f.ModTime }},
		{"added", m.Added, core.File.AddedOrModified},
	} {
		if c.value == "" {
			continue
		}
		op, n, err := parseCompare(c.value, func(s string) (int64, error) {
			d, err := parseDuration(s)
			return int64(d), err
		})
		if err != nil {
			return fail("%s: %v", c.field, err)
		}
		at := c.at
		preds = append(preds, func(f core.File) bool { return compare(op, int64(time.Since(at(f))), n) })
	}
	if m.Screenshot != nil {
		want := *m.Screenshot
		preds = append(preds, func(f core.File) bool { return f.Screenshot == want })
	}
	if len(preds) == 0 && len(m.Category) == 0 {
		return fail("match is empty; a rule must match on at least one condition")
	}
	on, err := onThisOS(m.OS)
	if err != nil {
		return fail("%v", err)
	}
	if !on {
		preds = append(preds, func(core.File) bool { return false })
	}

	a := r.Action
	out := core.Rule{
		Name:            name,
		ModelCategories: m.Category,
		Trash:           a.Trash,
		Keep:            a.Keep,
		Category:        a.Category,
		Tags:            a.Tag,
		Match: func(f core.File) bool {
			for _, p := range preds {
				if !p(f) {
					return false
				}
			}
			return true
		},
	}
	switch {
	case !a.Trash && !a.Keep && a.Move == "" && a.Rename == "" && a.Category == "" && len(a.Tag) == 0:
		return fail("action is empty")
	case a.Keep && (a.Trash || a.Move != "" || a.Rename != "" || a.Category != "" || len(a.Tag) > 0):
		return fail("keep cannot be combined with another action")
	case a.Trash && (a.Move != "" || a.Rename != "" || a.Category != "" || len(a.Tag) > 0):
		return fail("trash cannot be combined with move, rename, category or tag")
	case a.Move != "" && a.Category != "":
		return fail("use move or category, not both")
	case strings.ContainsAny(a.Category, `/\`):
		return fail("category %q must not contain a path separator", a.Category)
	}
	for _, t := range a.Tag {
		if strings.TrimSpace(t) == "" || strings.ContainsAny(t, ",\n") {
			return fail("tag %q must not be empty or contain a comma or a line break", t)
		}
	}
	if name := badPlace(a.Move); isPlace(name) {
		if !on {
			// A rule for other systems never matches here, and may use a
			// place that only those systems have, such as {volumes}.
			return out, nil
		}
		return fail("move: unknown place {%s}", name)
	}
	if out.Dir, err = core.ParseTemplate(ExpandPath(a.Move)); err != nil {
		return fail("move: %v", err)
	}
	if out.Rename, err = core.ParseTemplate(a.Rename); err != nil {
		return fail("rename: %v", err)
	}
	return out, nil
}

func parseCompare(s string, parse func(string) (int64, error)) (string, int64, error) {
	s = strings.TrimSpace(s)
	op := ">="
	for _, candidate := range []string{">=", "<=", ">", "<", "="} {
		if strings.HasPrefix(s, candidate) {
			op, s = candidate, strings.TrimSpace(s[len(candidate):])
			break
		}
	}
	n, err := parse(s)
	return op, n, err
}

func compare(op string, a, b int64) bool {
	switch op {
	case ">":
		return a > b
	case "<":
		return a < b
	case "<=":
		return a <= b
	case "=":
		return a == b
	}
	return a >= b
}

func splitNumber(s string) (float64, string, error) {
	s = strings.TrimSpace(s)
	i := strings.IndexFunc(s, func(r rune) bool { return (r < '0' || r > '9') && r != '.' })
	if i < 0 {
		i = len(s)
	}
	n, err := strconv.ParseFloat(s[:i], 64)
	if err != nil || n < 0 {
		return 0, "", fmt.Errorf("bad number in %q", s)
	}
	return n, strings.ToLower(strings.TrimSpace(s[i:])), nil
}

var durationUnits = map[string]time.Duration{
	"s": time.Second, "m": time.Minute, "h": time.Hour,
	"d": 24 * time.Hour, "w": 7 * 24 * time.Hour,
}

var sizeUnits = map[string]float64{
	"": 1, "b": 1,
	"kb": 1e3, "mb": 1e6, "gb": 1e9, "tb": 1e12,
	"kib": 1 << 10, "mib": 1 << 20, "gib": 1 << 30, "tib": 1 << 40,
}

func parseDuration(s string) (time.Duration, error) {
	n, unit, err := splitNumber(s)
	if err != nil {
		return 0, err
	}
	u, ok := durationUnits[unit]
	if !ok {
		return 0, fmt.Errorf("duration %q: use s, m, h, d or w", s)
	}
	return time.Duration(n * float64(u)), nil
}

func parseSize(s string) (int64, error) {
	n, unit, err := splitNumber(s)
	if err != nil {
		return 0, err
	}
	u, ok := sizeUnits[unit]
	if !ok {
		return 0, fmt.Errorf("size %q: use B, KB, MB, GB, TB or KiB, MiB, GiB, TiB", s)
	}
	return int64(n * u), nil
}

var BuiltinRuleNames = []string{"extensions"}

var extensionCategories = map[string][]string{
	"Archives":     {".7z", ".gz", ".rar", ".tar", ".tgz", ".zip"},
	"Audio":        {".aac", ".flac", ".m4a", ".mp3", ".ogg", ".wav"},
	"Code":         {".go", ".js", ".py", ".rs", ".sh", ".ts"},
	"Documents":    {".doc", ".docx", ".epub", ".md", ".pages", ".pdf", ".rtf", ".txt"},
	"Images":       {".gif", ".heic", ".jpeg", ".jpg", ".png", ".svg", ".webp"},
	"Installers":   typeExts["installer"],
	"Spreadsheets": {".csv", ".numbers", ".xls", ".xlsx"},
	"Video":        {".avi", ".m4v", ".mkv", ".mov", ".mp4", ".webm"},
}

func builtinRules(name string, categories []core.Category) ([]core.Rule, bool) {
	if name != "extensions" {
		return nil, false
	}
	var rules []core.Rule
	for _, def := range core.DefaultCategories {
		i := slices.IndexFunc(categories, func(c core.Category) bool { return strings.EqualFold(c.Name, def.Name) })
		if i < 0 {
			continue
		}
		exts := map[string]bool{}
		for _, e := range extensionCategories[def.Name] {
			exts[e] = true
		}
		rules = append(rules, core.Rule{
			Name:            "extensions",
			Category:        categories[i].Name,
			Match:           func(f core.File) bool { return exts[f.Ext()] },
			UseFolderRename: true,
		})
	}
	return rules, true
}
