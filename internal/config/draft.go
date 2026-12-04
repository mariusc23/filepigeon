package config

import (
	"fmt"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v4"

	"github.com/mariusc23/filepigeon/internal/core"
)

// Draft is a change to a config, such as one that a model proposes. Merge
// writes it into the text of a config.
type Draft struct {
	Categories []core.Category
	Rules      []DraftRule
	Folders    []DraftFolder
}

type DraftRule struct {
	Name string
	// Why goes into a comment above a new rule.
	Why  string
	Rule Rule
}

// DraftFolder adds a folder, or changes the folder that has the same path. An
// empty field keeps the value of the folder. A new folder starts in review
// mode.
type DraftFolder struct {
	Path     string
	Dest     string
	Provider string
	Rename   string
	Rules    []string
	// AddRules adds Rules to the rules of the folder instead of replacing
	// them. They go before the first built-in rule, because the first rule
	// that matches decides, and a built-in rule matches by type alone.
	AddRules bool
	// New is true when the config has no folder with this path. Merge sets
	// it.
	New bool
}

func (d Draft) Empty() bool {
	return len(d.Categories) == 0 && len(d.Rules) == 0 && len(d.Folders) == 0
}

type MergeOptions struct {
	// Replace lets a draft rule replace a different rule with the same name.
	// Without it, the draft rule gets a free name, such as invoices-2.
	Replace bool
}

var ruleName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]*$`)

// Merge writes d into data and returns the new text and the draft as it was
// written: renamed rules, without rules that the config has already. The
// result is not validated; parse and validate it before use.
func Merge(data []byte, d Draft, opts MergeOptions) ([]byte, Draft, error) {
	cfg, err := Parse("", data)
	if err != nil {
		return nil, d, err
	}
	d, replaced, err := settleRules(cfg, d, opts)
	if err != nil {
		return nil, d, err
	}

	out := data
	if d.Categories = missingCategories(cfg, d.Categories); len(d.Categories) > 0 {
		if out, err = addCategories(out, cfg, d.Categories); err != nil {
			return nil, d, fmt.Errorf("categories: %w", err)
		}
	}

	for _, r := range d.Rules {
		if replaced[r.Name] {
			out, err = replaceIn(out, []any{"rules"}, r.Name, ruleEntry(r.Name, "", r.Rule))
		} else {
			out, err = appendIn(out, []any{"rules"}, ruleEntry(r.Name, r.Why, r.Rule))
		}
		if err != nil {
			return nil, d, fmt.Errorf("rule %s: %w", r.Name, err)
		}
	}

	for _, f := range d.Folders {
		i := slices.IndexFunc(cfg.Folders, func(c Folder) bool { return samePath(c.Path, f.Path) })
		if i < 0 {
			out, err = appendFolder(out, f)
		} else {
			at := cfg.Folders[i].Index
			if f.AddRules {
				have := cfg.Folders[i].Rules
				want := addRules(have, f.Rules)
				f.Rules = nil
				if !slices.Equal(want, have) {
					var inserted bool
					out, inserted, err = insertRules(out, at, have, want)
					if err != nil {
						return nil, d, fmt.Errorf("folder %s: %w", f.Path, err)
					}
					if !inserted {
						f.Rules = want
					}
				}
			}
			out, err = changeFolder(out, at, f)
		}
		if err != nil {
			return nil, d, fmt.Errorf("folder %s: %w", f.Path, err)
		}
	}
	for i := range d.Folders {
		d.Folders[i].New = !slices.ContainsFunc(cfg.Folders, func(c Folder) bool { return samePath(c.Path, d.Folders[i].Path) })
	}
	return out, d, nil
}

// YAML writes the draft alone, as a config section to read or to copy. A
// folder that is not new shows only the values that the draft changes.
func (d Draft) YAML() []byte {
	var sections [][]string
	if len(d.Categories) > 0 {
		sections = append(sections, append([]string{"categories:"}, indentEach(categoryLines(d.Categories), 2)...))
	}
	if len(d.Folders) > 0 {
		section := []string{"folders:"}
		for _, f := range d.Folders {
			section = append(section, indentEach(folderItem(f, f.New), 2)...)
		}
		sections = append(sections, section)
	}
	if len(d.Rules) > 0 {
		section := []string{"rules:"}
		for _, r := range d.Rules {
			section = append(section, indentEach(ruleEntry(r.Name, r.Why, r.Rule), 2)...)
		}
		sections = append(sections, section)
	}
	var b strings.Builder
	for i, s := range sections {
		if i > 0 {
			b.WriteString("\n")
		}
		b.WriteString(strings.Join(s, "\n") + "\n")
	}
	return []byte(b.String())
}

func folderItem(f DraftFolder, isNew bool) []string {
	item := []string{"- path: " + quote(f.Path)}
	if isNew {
		item = append(item, "  mode: "+ModeReview)
	}
	for _, kv := range [][2]string{{"dest", f.Dest}, {"provider", f.Provider}, {"rename", f.Rename}} {
		if kv[1] != "" && !(kv[0] == "dest" && samePath(kv[1], f.Path)) {
			item = append(item, "  "+kv[0]+": "+quote(kv[1]))
		}
	}
	if isNew || len(f.Rules) > 0 {
		item = append(item, "  rules: "+flowList(f.Rules))
	}
	return item
}

func addRules(have, add []string) []string {
	at := slices.IndexFunc(have, func(r string) bool { return slices.Contains(BuiltinRuleNames, r) })
	if at < 0 {
		at = len(have)
	}
	var fresh []string
	for _, r := range add {
		if !slices.Contains(have, r) && !slices.Contains(fresh, r) {
			fresh = append(fresh, r)
		}
	}
	return slices.Concat(have[:at], fresh, have[at:])
}

func samePath(a, b string) bool {
	return filepath.Clean(ExpandPath(a)) == filepath.Clean(ExpandPath(b))
}

// settleRules checks the names of the draft rules, drops the rules that the
// config has already, and gives a free name to a rule that may not replace
// the rule with its name. It returns the names of the rules to replace.
func settleRules(cfg *Config, d Draft, opts MergeOptions) (Draft, map[string]bool, error) {
	replaced := map[string]bool{}
	renamed := map[string]string{}
	var rules []DraftRule
	seen := map[string]bool{}
	for _, r := range d.Rules {
		if !ruleName.MatchString(r.Name) {
			return d, nil, fmt.Errorf("rule name %q: use letters, digits, '-', '_' and '.'", r.Name)
		}
		if seen[r.Name] {
			return d, nil, fmt.Errorf("rule %s is in the draft twice", r.Name)
		}
		seen[r.Name] = true
		existing, ok := cfg.Rules[r.Name]
		builtin := slices.Contains(BuiltinRuleNames, r.Name)
		switch {
		case ok && reflect.DeepEqual(existing, r.Rule):
			continue
		case ok && opts.Replace:
			replaced[r.Name] = true
		case ok || builtin:
			if twin := copyOf(cfg, r); twin != "" {
				renamed[r.Name] = twin
				continue
			}
			name := freeRuleName(cfg, seen, r.Name)
			renamed[r.Name] = name
			seen[name] = true
			r.Name = name
		}
		rules = append(rules, r)
	}
	d.Rules = rules
	folders := make([]DraftFolder, len(d.Folders))
	for i, f := range d.Folders {
		f.Rules = slices.Clone(f.Rules)
		for j, name := range f.Rules {
			if to, ok := renamed[name]; ok {
				f.Rules[j] = to
			}
		}
		folders[i] = f
	}
	d.Folders = folders
	return d, replaced, nil
}

func freeRuleName(cfg *Config, taken map[string]bool, name string) string {
	for n := 2; ; n++ {
		candidate := fmt.Sprintf("%s-%d", name, n)
		if _, ok := cfg.Rules[candidate]; !ok && !taken[candidate] {
			return candidate
		}
	}
}

func missingCategories(cfg *Config, cats []core.Category) []core.Category {
	var out []core.Category
	for _, c := range cats {
		have := func(k core.Category) bool { return k.Name == c.Name }
		if !slices.ContainsFunc(cfg.CategoryList(), have) && !slices.ContainsFunc(out, have) {
			out = append(out, c)
		}
	}
	return out
}

// addCategories adds categories to the config. Without a categories key the
// default categories apply, so the new key lists them too: a key with only
// the new names would remove them.
func addCategories(data []byte, cfg *Config, added []core.Category) ([]byte, error) {
	root, err := parseRoot(data)
	if err != nil {
		return nil, err
	}
	v := mapValue(root, "categories")
	if len(cfg.Categories) == 0 {
		entry := append([]string{"categories:"}, indentEach(categoryLines(append(defaultCategories(), added...)), 2)...)
		if v == nil {
			return appendSection(data, entry), nil
		}
		return replaceIn(data, nil, "categories", entry)
	}
	switch {
	case v.Kind == yaml.MappingNode:
		out := data
		for _, c := range added {
			if out, err = appendIn(out, []any{"categories"}, categoryLines([]core.Category{c})); err != nil {
				return nil, err
			}
		}
		return out, nil
	case v.Kind == yaml.SequenceNode && v.Style&yaml.FlowStyle != 0:
		names := slices.Clone([]core.Category(cfg.Categories))
		return replaceIn(data, nil, "categories", []string{"categories: " + flowList(categoryNames(append(names, added...)))})
	case v.Kind == yaml.SequenceNode:
		out := data
		for _, c := range added {
			item := []string{"- " + quote(c.Name)}
			if c.Description != "" {
				item[0] += "  # " + oneLine(c.Description)
			}
			if out, err = appendItem(out, []any{"categories"}, item); err != nil {
				return nil, err
			}
		}
		return out, nil
	}
	return nil, ErrEditByHand
}

// defaultCategories are the categories that apply without a categories key,
// with the descriptions of the starter config.
func defaultCategories() []core.Category {
	desc := map[string]string{}
	if text, err := Render(InitOptions{}); err == nil {
		if starter, err := Parse("", text); err == nil {
			for _, c := range starter.Categories {
				desc[c.Name] = c.Description
			}
		}
	}
	out := make([]core.Category, len(core.DefaultCategories))
	for i, c := range core.DefaultCategories {
		out[i] = core.Category{Name: c.Name, Description: desc[c.Name]}
	}
	return out
}

func categoryNames(cats []core.Category) []string {
	names := make([]string, len(cats))
	for i, c := range cats {
		names[i] = c.Name
	}
	return names
}

func categoryLines(cats []core.Category) []string {
	lines := make([]string, len(cats))
	for i, c := range cats {
		lines[i] = quote(c.Name) + ":"
		if c.Description != "" {
			lines[i] += " " + quote(oneLine(c.Description))
		}
	}
	return lines
}

func appendFolder(data []byte, f DraftFolder) ([]byte, error) {
	item := folderItem(f, true)
	root, err := parseRoot(data)
	if err != nil {
		return nil, err
	}
	v := mapValue(root, "folders")
	switch {
	case v == nil:
		return appendSection(data, append([]string{"folders:"}, indentEach(item, 2)...)), nil
	case v.Kind == yaml.SequenceNode && len(v.Content) > 0:
		return appendItem(data, []any{"folders"}, item)
	}
	return replaceIn(data, nil, "folders", append([]string{"folders:"}, indentEach(item, 2)...))
}

func changeFolder(data []byte, i int, f DraftFolder) ([]byte, error) {
	out := data
	var err error
	for _, kv := range [][2]string{{"dest", f.Dest}, {"provider", f.Provider}, {"rename", f.Rename}} {
		if kv[1] == "" {
			continue
		}
		if out, err = SetScalar(out, []any{"folders", i, kv[0]}, kv[1]); err != nil {
			return nil, err
		}
	}
	if len(f.Rules) == 0 {
		return out, nil
	}
	entry := []string{"rules: " + flowList(f.Rules)}
	root, err := parseRoot(out)
	if err != nil {
		return nil, err
	}
	m, err := walk(root, []any{"folders", i})
	if err != nil {
		return nil, err
	}
	if mapValue(m, "rules") == nil {
		return appendIn(out, []any{"folders", i}, entry)
	}
	return replaceIn(out, []any{"folders", i}, "rules", entry)
}

// copyOf returns the name of a rule in cfg that is equal to r and has a name
// that freeRuleName could have given it, such as invoices-2. Thus a draft that
// was merged before, with a new name, is not added again.
func copyOf(cfg *Config, r DraftRule) string {
	var names []string
	for name, rule := range cfg.Rules {
		if strings.HasPrefix(name, r.Name+"-") && reflect.DeepEqual(rule, r.Rule) {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	if len(names) == 0 {
		return ""
	}
	return names[0]
}

// insertRules writes the rules of want that are not in have into the block
// list of the folder's rules, so that the other items and their comments stay
// as they are. want is have with new names at one position, as addRules
// makes it. It returns false when the folder has no block list.
func insertRules(data []byte, folder int, have, want []string) ([]byte, bool, error) {
	root, err := parseRoot(data)
	if err != nil {
		return nil, false, err
	}
	path := []any{"folders", folder, "rules"}
	seq, err := walk(root, path)
	if err != nil || seq.Kind != yaml.SequenceNode || seq.Style&yaml.FlowStyle != 0 || len(seq.Content) != len(have) {
		return data, false, nil
	}
	at := 0
	for at < len(have) && want[at] == have[at] {
		at++
	}
	fresh := want[at : at+len(want)-len(have)]
	var item []string
	for _, name := range fresh {
		item = append(item, "- "+name)
	}
	if at == len(have) {
		out, err := appendItem(data, path, item)
		return out, err == nil, err
	}
	ls := lines(data)
	next := seq.Content[at]
	if next.Line < 1 || next.Line > len(ls) {
		return data, false, nil
	}
	dash := strings.LastIndex(ls[next.Line-1][:next.Column-1], "-")
	if dash < 0 {
		return data, false, nil
	}
	before := next.Line - 1
	for before > 0 && strings.HasPrefix(strings.TrimLeft(ls[before-1], " "), "#") {
		before--
	}
	text := strings.Join(indentEach(item, dash), "\n") + "\n"
	return insertLines(data, before, text), true, nil
}

// RuleLines writes a rule as the lines of a config entry, with why in a
// comment above it.
func RuleLines(name, why string, r Rule) []string { return ruleEntry(name, why, r) }

func ruleEntry(name, why string, r Rule) []string {
	var lines []string
	if why = oneLine(why); why != "" {
		lines = append(lines, "# "+why)
	}
	return append(lines, name+":", "  match: "+matchFlow(r.Match), "  action: "+actionFlow(r.Action))
}

func matchFlow(m Match) string {
	var parts []string
	for _, l := range []struct {
		key  string
		vals StringList
	}{{"ext", m.Ext}, {"type", m.Type}, {"name", m.Name}, {"source", m.Source}, {"category", m.Category}, {"os", m.OS}} {
		if len(l.vals) > 0 {
			parts = append(parts, l.key+": "+flowList(l.vals))
		}
	}
	for _, s := range [][2]string{{"size", m.Size}, {"age", m.Age}, {"added", m.Added}} {
		if s[1] != "" {
			parts = append(parts, s[0]+": "+flowScalar(s[1]))
		}
	}
	if m.Screenshot != nil {
		parts = append(parts, "screenshot: "+strconv.FormatBool(*m.Screenshot))
	}
	return "{ " + strings.Join(parts, ", ") + " }"
}

func actionFlow(a RuleAction) string {
	if a.Trash {
		return "trash"
	}
	if a.Keep {
		return "keep"
	}
	var parts []string
	for _, s := range [][2]string{{"move", a.Move}, {"category", a.Category}, {"rename", a.Rename}} {
		if s[1] != "" {
			parts = append(parts, s[0]+": "+flowScalar(s[1]))
		}
	}
	if len(a.Tag) > 0 {
		parts = append(parts, "tag: "+flowList(a.Tag))
	}
	return "{ " + strings.Join(parts, ", ") + " }"
}

func flowList(vals []string) string {
	out := make([]string, len(vals))
	for i, v := range vals {
		out[i] = flowScalar(v)
	}
	return "[" + strings.Join(out, ", ") + "]"
}

var (
	plainFlow = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.\-]*( [A-Za-z0-9_.\-]+)*$`)
	hasLetter = regexp.MustCompile(`[A-Za-z]`)
	reserved  = []string{"true", "false", "yes", "no", "on", "off", "null", "y", "n"}
)

// flowScalar writes s for a flow collection, where a plain scalar must not
// hold , [ ] { } or #. A double-quoted Go string is a valid YAML scalar.
func flowScalar(s string) string {
	if plainFlow.MatchString(s) && hasLetter.MatchString(s) && !slices.Contains(reserved, strings.ToLower(s)) {
		return s
	}
	return strconv.Quote(s)
}

func oneLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func indentEach(lines []string, n int) []string {
	pad := strings.Repeat(" ", n)
	out := make([]string, len(lines))
	for i, l := range lines {
		out[i] = pad + l
	}
	return out
}

func appendSection(data []byte, entry []string) []byte {
	out := string(data)
	if out != "" && !strings.HasSuffix(out, "\n") {
		out += "\n"
	}
	if out != "" {
		out += "\n"
	}
	return []byte(out + strings.Join(entry, "\n") + "\n")
}

// appendIn adds entry after the last entry of the block mapping at path. A
// missing or empty top-level mapping gets the entry as its first one.
func appendIn(data []byte, path []any, entry []string) ([]byte, error) {
	root, err := parseRoot(data)
	if err != nil {
		return nil, err
	}
	m, err := walk(root, path)
	if len(path) == 1 && (err != nil || isEmpty(m)) {
		section := append([]string{path[0].(string) + ":"}, indentEach(entry, 2)...)
		if err != nil {
			return appendSection(data, section), nil
		}
		return replaceIn(data, nil, path[0].(string), section)
	}
	if err != nil {
		return nil, err
	}
	if m.Kind != yaml.MappingNode || len(m.Content) == 0 || m.Style&yaml.FlowStyle != 0 {
		return nil, ErrEditByHand
	}
	ls := lines(data)
	last := m.Content[len(m.Content)-2]
	indent := last.Column - 1
	_, end := entrySpan(ls, last.Line, indent)
	return insertLines(data, end, strings.Join(indentEach(entry, indent), "\n")+"\n"), nil
}

// appendItem adds item after the last item of the block sequence at path.
func appendItem(data []byte, path []any, item []string) ([]byte, error) {
	root, err := parseRoot(data)
	if err != nil {
		return nil, err
	}
	seq, err := walk(root, path)
	if err != nil {
		return nil, err
	}
	if seq.Kind != yaml.SequenceNode || len(seq.Content) == 0 || seq.Style&yaml.FlowStyle != 0 {
		return nil, ErrEditByHand
	}
	ls := lines(data)
	last := seq.Content[len(seq.Content)-1]
	if last.Line < 1 || last.Line > len(ls) {
		return nil, ErrEditByHand
	}
	dash := strings.LastIndex(ls[last.Line-1][:last.Column-1], "-")
	if dash < 0 {
		return nil, ErrEditByHand
	}
	_, end := entrySpan(ls, last.Line, dash)
	text := strings.Join(indentEach(item, dash), "\n") + "\n"
	if len(seq.Content) > 1 && seq.Content[1].Line > endOf(ls, seq.Content[0], dash)+1 {
		text = "\n" + text
	}
	return insertLines(data, end, text), nil
}

func endOf(ls []string, n *yaml.Node, indent int) int {
	_, end := entrySpan(ls, n.Line, indent)
	return end
}

// replaceIn replaces the entry key of the mapping at path with entry. Its
// first line takes the place of the key, so the entry can be the first key
// of a sequence item. A one-line entry keeps its comment.
func replaceIn(data []byte, path []any, key string, entry []string) ([]byte, error) {
	root, err := parseRoot(data)
	if err != nil {
		return nil, err
	}
	m, err := walk(root, path)
	if err != nil {
		return nil, err
	}
	if m.Kind != yaml.MappingNode || m.Style&yaml.FlowStyle != 0 {
		return nil, ErrEditByHand
	}
	var k *yaml.Node
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			k = m.Content[i]
		}
	}
	ls := lines(data)
	if k == nil || k.Line < 1 || k.Line > len(ls) {
		return nil, ErrEditByHand
	}
	indent := k.Column - 1
	first, end := entrySpan(ls, k.Line, indent)
	old := strings.TrimRight(ls[first-1], "\r\n")
	head := old[:indent]
	repl := []string{head + entry[0]}
	repl = append(repl, indentEach(entry[1:], indent)...)
	if end == first && len(entry) == 1 {
		if c := lineComment(old, indent); c >= 0 {
			repl[0] += keepCommentColumn(old[c:], len(old[:c])-len(repl[0]))
		}
	}
	text := strings.Join(repl, "\n") + "\n"
	out := strings.Join(ls[:first-1], "") + text + strings.Join(ls[end:], "")
	return []byte(out), nil
}

// entrySpan returns the first and last line, counted from 1, of the entry
// that starts at line start. The entry holds the lines below it that are
// indented more than indent. When the entry is a key, it also holds the
// sequence items at indent below it: YAML lets a key's list start at the
// key's own column. Comments and blank lines after its last line belong to
// the next entry.
func entrySpan(ls []string, start, indent int) (int, int) {
	head := strings.TrimRight(ls[start-1], "\r\n")
	key := len(head)-len(strings.TrimLeft(head, " ")) != indent || !isItem(head[indent:])
	end := start
	for j := start + 1; j <= len(ls); j++ {
		line := strings.TrimRight(ls[j-1], "\r\n")
		trimmed := strings.TrimLeft(line, " ")
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		in := len(line) - len(trimmed)
		if in < indent || in == indent && !(key && isItem(trimmed)) {
			break
		}
		end = j
	}
	return start, end
}

func isItem(s string) bool { return s == "-" || strings.HasPrefix(s, "- ") }

// lineComment returns the index of the comment in line, or -1. It skips
// quoted text after from.
func lineComment(line string, from int) int {
	var quote byte
	for i := from; i < len(line); i++ {
		c := line[i]
		switch {
		case quote == '"' && c == '\\':
			i++
		case quote != 0 && c == quote:
			quote = 0
		case quote != 0:
		case c == '"' || c == '\'':
			quote = c
		case c == '#' && i > 0 && (line[i-1] == ' ' || line[i-1] == '\t'):
			j := i
			for j > from && (line[j-1] == ' ' || line[j-1] == '\t') {
				j--
			}
			return j
		}
	}
	return -1
}

func isEmpty(n *yaml.Node) bool {
	switch n.Kind {
	case yaml.MappingNode, yaml.SequenceNode:
		return len(n.Content) == 0
	case yaml.ScalarNode:
		return n.Tag == "!!null"
	}
	return false
}
