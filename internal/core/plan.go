package core

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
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
)

type Action struct {
	Kind   Kind   `json:"kind"`
	From   string `json:"from"`
	To     string `json:"to,omitempty"`
	Reason string `json:"reason,omitempty"`
	Review bool   `json:"review,omitempty"`
	Hash   string `json:"hash,omitempty"`
}

type Plan struct {
	ID            string    `json:"id"`
	Created       time.Time `json:"created"`
	Actions       []Action  `json:"actions"`
	Skipped       []string  `json:"skipped,omitempty"`
	AlreadyCopied []string  `json:"already_copied,omitempty"`
}

func (p Plan) Auto() Plan {
	auto := p
	auto.Actions = slices.DeleteFunc(slices.Clone(p.Actions), func(a Action) bool { return a.Review })
	return auto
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
	Name     string
	Match    func(File) bool
	Trash    bool
	Dir      Template
	Category string
	Rename   Template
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
}

type Decision struct {
	Rule   string
	Answer *Answer
	Trash  bool
	Dir    string
	Name   string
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
	var rule *Rule
	for i := range p.Rules {
		if p.Rules[i].Match(f) {
			rule = &p.Rules[i]
			break
		}
	}
	rename, dirTpl, category := p.Rename, Template{}, ""
	if rule != nil {
		d.Rule = rule.Name
		d.Reason = "rule " + rule.Name
		if rule.Trash {
			d.Trash = true
			return d, nil
		}
		dirTpl, category = rule.Dir, rule.Category
		if !rule.UseFolderRename {
			rename = rule.Rename
		}
	}
	if f.Bundle {
		rename = Template{}
	}

	wantCategory := rule == nil
	var fields []string
	for _, t := range []Template{dirTpl, rename} {
		for _, field := range t.Fields() {
			if !slices.Contains(BuiltinFields, field) && !slices.Contains(fields, field) {
				fields = append(fields, field)
			}
		}
	}
	values := Values{}
	if p.Model != nil && (wantCategory || len(fields) > 0) {
		ans, err := p.Model.Ask(ctx, f, wantCategory, fields)
		if err != nil {
			return Decision{}, fmt.Errorf("ask model about %s: %w", f.Name(), err)
		}
		d.Answer = &ans
		d.Reason = strings.TrimPrefix(d.Reason+"; "+ans.Reason, "; ")
		if wantCategory {
			category = ans.Category
		}
		for k, v := range ans.Fields {
			values[k] = v
		}
	}
	for k, v := range builtinValues(f, category, p.now()) {
		values[k] = v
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
			if name, ok := cleanName(stem + filepath.Ext(f.Path)); ok {
				d.Name = name
			}
		}
	}
	return d, nil
}

func (p Planner) Build(ctx context.Context, files []File) (Plan, error) {
	plan := Plan{
		ID:      p.now().UTC().Format("20060102T150405") + "-" + rand.Text()[:6],
		Created: p.now().UTC(),
	}
	taken := map[string]bool{}
	hashes := map[string]bool{}
	for _, f := range files {
		var hash string
		if p.Copy {
			done, h, err := p.copiedBefore(f, hashes)
			if err != nil {
				return Plan{}, err
			}
			if done {
				plan.AlreadyCopied = append(plan.AlreadyCopied, f.Path)
				continue
			}
			hash = h
		}
		d, err := p.Decide(ctx, f)
		if err != nil {
			return Plan{}, err
		}
		if d.Trash && !p.Copy {
			plan.Actions = append(plan.Actions, Action{Kind: KindTrash, From: f.Path, Reason: d.Reason})
			continue
		}
		if d.Trash || (d.Dir == "" && d.Name == "") {
			plan.Skipped = append(plan.Skipped, f.Path)
			continue
		}
		srcDir := filepath.Dir(f.Path)
		dir, name := d.Dir, d.Name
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
			first.To = freePath(filepath.Join(dir, f.Name()), taken)
			taken[first.To] = true
			final := freePath(filepath.Join(dir, name), taken)
			taken[final] = true
			plan.Actions = append(plan.Actions, first,
				Action{Kind: KindMove, From: first.To, To: final, Reason: d.Reason, Review: true})
			continue
		}
		first.To = freePath(filepath.Join(dir, name), taken)
		first.Review = holdRename
		taken[first.To] = true
		plan.Actions = append(plan.Actions, first)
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

func freePath(path string, taken map[string]bool) string {
	ext := filepath.Ext(path)
	stem := strings.TrimSuffix(path, ext)
	candidate := path
	for n := 2; ; n++ {
		if !taken[candidate] {
			if _, err := os.Lstat(candidate); errors.Is(err, os.ErrNotExist) {
				return candidate
			}
		}
		candidate = fmt.Sprintf("%s (%d)%s", stem, n, ext)
	}
}
