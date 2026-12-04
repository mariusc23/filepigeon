package core

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

type Kind string

const (
	KindMove  Kind = "move"
	KindCopy  Kind = "copy"
	KindTrash Kind = "trash"
	// KindTag adds Finder tags (macOS) or xattr tags (Linux). The file does
	// not move, so To is the same as From and the action chains with the
	// actions before and after it.
	KindTag Kind = "tag"
)

type Action struct {
	Kind   Kind   `json:"kind"`
	From   string `json:"from"`
	To     string `json:"to,omitempty"`
	Reason string `json:"reason,omitempty"`
	Review bool   `json:"review,omitempty"`
	Hash   string `json:"hash,omitempty"`
	// Tags are the tags to add. In the journal they are the tags that the
	// action added, so that undo removes only those.
	Tags []string `json:"tags,omitempty"`
}

// ErrModelUnavailable means that the model cannot answer for any file, for
// example because the server is down or the API key is wrong. A plan stops at
// this error. It does not stop at an error that is about one file.
var ErrModelUnavailable = errors.New("model unavailable")

type Plan struct {
	ID            string    `json:"id"`
	Created       time.Time `json:"created"`
	Actions       []Action  `json:"actions"`
	Skipped       []string  `json:"skipped,omitempty"`
	AlreadyCopied []string  `json:"already_copied,omitempty"`
	Problems      []Problem `json:"problems,omitempty"`
}

type Problem struct {
	Path  string `json:"path"`
	Error string `json:"error"`
}

func (p Plan) Err() error {
	errs := make([]error, len(p.Problems))
	for i, pr := range p.Problems {
		errs[i] = errors.New(pr.Error)
	}
	return errors.Join(errs...)
}

func (p Plan) Auto() Plan {
	auto := p
	auto.Actions = slices.DeleteFunc(slices.Clone(p.Actions), func(a Action) bool { return a.Review })
	return auto
}

func NewPlanID(now time.Time) string {
	return now.UTC().Format("20060102T150405") + "-" + rand.Text()[:6]
}

// Groups splits the actions into one group for each file. Build adds the
// actions for a file one after the other, and a later action starts where the
// one before it ended.
func (p Plan) Groups() [][]Action {
	var groups [][]Action
	for i, a := range p.Actions {
		if i > 0 && a.From == p.Actions[i-1].To {
			groups[len(groups)-1] = append(groups[len(groups)-1], a)
			continue
		}
		groups = append(groups, []Action{a})
	}
	return groups
}

func (p Plan) ReviewCount() int {
	n := 0
	for _, a := range p.Actions {
		if a.Review {
			n++
		}
	}
	return n
}

type Category struct {
	Name        string
	Description string
}

var DefaultCategories = []Category{
	{Name: "Archives"},
	{Name: "Audio"},
	{Name: "Code"},
	{Name: "Documents"},
	{Name: "Images"},
	{Name: "Installers"},
	{Name: "Spreadsheets"},
	{Name: "Video"},
}

type Rule struct {
	Name            string
	Match           func(File) bool
	ModelCategories []string
	Trash           bool
	Keep            bool
	Dir             Template
	Category        string
	Rename          Template
	Tags            []string
	// UseFolderRename is for rules that only choose a location, such as the built-in extension rules.
	UseFolderRename bool
}

type Answer struct {
	Category string            `json:"category"`
	Fields   map[string]string `json:"fields,omitempty"`
	Reason   string            `json:"reason"`
}

type Model interface {
	Ask(ctx context.Context, f File, wantCategory bool, fields []string) (Answer, error)
}

type Planner struct {
	Dest       string
	Rules      []Rule
	Model      Model
	Rename     Template
	AutoRename bool
	Now        func() time.Time
	Copy       bool
	WasCopied  func(hash string) (bool, error)
	// Taken finds the date a photo or video was taken. Reading it opens the
	// file, so the planner calls it only for templates that use {taken}.
	Taken func(path, mime string) (time.Time, bool)
}

type Decision struct {
	Rule   string
	Answer *Answer
	Trash  bool
	Dir    string
	Name   string
	Tags   []string
	Reason string
}

func (p Planner) now() time.Time {
	if p.Now != nil {
		return p.Now()
	}
	return time.Now()
}

func (p Planner) Decide(ctx context.Context, f File) (Decision, error) {
	var d Decision
	m := &modelAnswers{model: p.Model, file: f}
	var rule *Rule
	for i := range p.Rules {
		r := &p.Rules[i]
		if !r.Match(f) {
			continue
		}
		if len(r.ModelCategories) > 0 {
			if err := m.ask(ctx, true, p.fieldsFrom(f, i)); err != nil {
				return Decision{}, err
			}
			if !m.gotCategory || !slices.Contains(r.ModelCategories, m.answer.Category) {
				continue
			}
		}
		rule = r
		break
	}
	rename, dirTpl, category := p.Rename, Template{}, ""
	if rule != nil {
		d.Rule = rule.Name
		d.Reason = "rule " + rule.Name
		d.Tags = rule.Tags
		dirTpl, category = rule.Dir, rule.Category
		if !rule.UseFolderRename {
			rename = rule.Rename
		}
	}
	if f.Bundle {
		rename = Template{}
	}
	if rule != nil && rule.Keep {
		if m.answer != nil {
			d.Answer = m.answer
			d.Reason = strings.TrimPrefix(d.Reason+"; "+m.answer.Reason, "; ")
		}
		return d, nil
	}
	if rule == nil || !rule.Trash {
		if err := m.ask(ctx, rule == nil, modelFields(dirTpl, rename)); err != nil {
			return Decision{}, err
		}
	}
	if m.answer != nil {
		d.Answer = m.answer
		d.Reason = strings.TrimPrefix(d.Reason+"; "+m.answer.Reason, "; ")
	}
	if rule != nil && rule.Trash {
		d.Trash = true
		return d, nil
	}
	if rule == nil && m.gotCategory {
		category = m.answer.Category
	}

	values := Values{}
	if m.answer != nil {
		maps.Copy(values, m.answer.Fields)
	}
	maps.Copy(values, builtinValues(f, category, p.now()))
	if p.Taken != nil && (slices.Contains(dirTpl.Fields(), "taken") || slices.Contains(rename.Fields(), "taken")) {
		if t, ok := p.Taken(f.Path, f.Type); ok {
			values["taken"] = t.Format(time.DateOnly)
		}
	}

	switch {
	case !dirTpl.IsZero():
		if dir, ok := dirTpl.Render(values); ok {
			d.Dir = resolveDir(dir, p.Dest)
		}
	case category != "":
		if elem, ok := pathElem(category); ok {
			d.Dir = filepath.Join(p.Dest, elem)
		}
	}
	if !rename.IsZero() {
		if stem, ok := rename.Render(values); ok {
			if name, ok := cleanName(stem, filepath.Ext(f.Path)); ok {
				d.Name = name
			}
		}
	}
	return d, nil
}

// fieldsFrom gets the fields that the remaining rules and the folder rename
// can use. A category rule asks for these fields together with the category,
// so that one model call is usually sufficient.
func (p Planner) fieldsFrom(f File, i int) []string {
	var tpls []Template
	if !f.Bundle {
		tpls = append(tpls, p.Rename)
	}
	for _, r := range p.Rules[i:] {
		if !r.Match(f) {
			continue
		}
		tpls = append(tpls, r.Dir)
		if !f.Bundle {
			tpls = append(tpls, r.Rename)
		}
	}
	return modelFields(tpls...)
}

func modelFields(tpls ...Template) []string {
	var fields []string
	for _, t := range tpls {
		for _, field := range t.Fields() {
			if !slices.Contains(BuiltinFields, field) && !slices.Contains(fields, field) {
				fields = append(fields, field)
			}
		}
	}
	return fields
}

type modelAnswers struct {
	model       Model
	file        File
	answer      *Answer
	gotCategory bool
	asked       []string
}

func (m *modelAnswers) ask(ctx context.Context, wantCategory bool, fields []string) error {
	wantCategory = wantCategory && !m.gotCategory
	fields = slices.DeleteFunc(slices.Clone(fields), func(k string) bool { return slices.Contains(m.asked, k) })
	if m.model == nil || (!wantCategory && len(fields) == 0) {
		return nil
	}
	ans, err := m.model.Ask(ctx, m.file, wantCategory, fields)
	if err != nil {
		return fmt.Errorf("ask model about %s: %w", m.file.Name(), err)
	}
	m.asked = append(m.asked, fields...)
	if m.answer == nil {
		m.answer = &Answer{Fields: map[string]string{}, Reason: ans.Reason}
	}
	if wantCategory {
		m.answer.Category = ans.Category
		m.gotCategory = true
	}
	maps.Copy(m.answer.Fields, ans.Fields)
	return nil
}

func (p Planner) Build(ctx context.Context, files []File) (Plan, error) {
	plan := Plan{
		ID:      NewPlanID(p.now()),
		Created: p.now().UTC(),
	}
	taken := map[string]bool{}
	hashes := map[string]bool{}
	var folders folderNames
	fatal := func(f File, err error) bool {
		if ctx.Err() != nil || errors.Is(err, ErrModelUnavailable) {
			return true
		}
		plan.Problems = append(plan.Problems, Problem{Path: f.Path, Error: err.Error()})
		return false
	}
	for _, f := range files {
		var hash string
		if p.Copy {
			done, h, err := p.copiedBefore(f, hashes)
			if err != nil {
				if fatal(f, err) {
					return Plan{}, err
				}
				continue
			}
			if done {
				plan.AlreadyCopied = append(plan.AlreadyCopied, f.Path)
				continue
			}
			hash = h
		}
		d, err := p.Decide(ctx, f)
		if err != nil {
			if fatal(f, err) {
				return Plan{}, err
			}
			continue
		}
		if d.Trash && !p.Copy {
			plan.Actions = append(plan.Actions, Action{Kind: KindTrash, From: f.Path, Reason: d.Reason})
			continue
		}
		tag := func(path string) {
			if len(d.Tags) > 0 {
				plan.Actions = append(plan.Actions, Action{Kind: KindTag, From: path, To: path, Tags: d.Tags, Reason: d.Reason})
			}
		}
		if d.Trash || (d.Dir == "" && d.Name == "" && len(d.Tags) == 0) {
			plan.Skipped = append(plan.Skipped, f.Path)
			continue
		}
		srcDir := filepath.Dir(f.Path)
		dir, name := d.Dir, d.Name
		if dir != "" {
			dir = folders.spell(dir)
		}
		if dir == "" {
			dir = srcDir
			if p.Copy {
				dir = p.Dest
			}
		}
		if name == "" {
			name = f.Name()
		}
		if dir == srcDir && name == f.Name() {
			tag(f.Path)
			continue
		}
		first := Action{Kind: KindMove, From: f.Path, Reason: d.Reason}
		if p.Copy {
			first.Kind, first.Hash = KindCopy, hash
			hashes[hash] = true
		}
		renamed := name != f.Name()
		holdRename := renamed && !p.AutoRename
		if holdRename && dir != srcDir {
			first.To = freePath(filepath.Join(dir, f.Name()), f.Path, taken)
			taken[first.To] = true
			final := freePath(filepath.Join(dir, name), f.Path, taken)
			taken[final] = true
			plan.Actions = append(plan.Actions, first)
			tag(first.To)
			plan.Actions = append(plan.Actions, Action{Kind: KindMove, From: first.To, To: final, Reason: d.Reason, Review: true})
			continue
		}
		first.To = freePath(filepath.Join(dir, name), f.Path, taken)
		taken[first.To] = true
		if first.To == f.Path {
			tag(f.Path)
			continue
		}
		first.Review = holdRename
		plan.Actions = append(plan.Actions, first)
		tag(first.To)
	}
	return plan, nil
}

func (p Planner) copiedBefore(f File, seen map[string]bool) (bool, string, error) {
	hash, err := QuickHash(f)
	if err != nil {
		return false, "", fmt.Errorf("hash %s: %w", f.Path, err)
	}
	if seen[hash] {
		return true, hash, nil
	}
	if p.WasCopied == nil {
		return false, hash, nil
	}
	done, err := p.WasCopied(hash)
	return done, hash, err
}

// The file at self does not make a path in use. Thus a file that has a
// numbered name already keeps it, and a second run plans nothing.
func freePath(path, self string, taken map[string]bool) string {
	ext := filepath.Ext(path)
	stem := strings.TrimSuffix(path, ext)
	selfInfo, selfErr := os.Lstat(self)
	candidate := path
	for n := 2; ; n++ {
		if !taken[candidate] {
			info, err := os.Lstat(candidate)
			if errors.Is(err, os.ErrNotExist) {
				return candidate
			}
			if err == nil && selfErr == nil && os.SameFile(info, selfInfo) {
				return candidate
			}
		}
		candidate = fmt.Sprintf("%s (%d)%s", stem, n, ext)
	}
}
