package core

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type Move struct {
	From   string `json:"from"`
	To     string `json:"to"`
	Reason string `json:"reason,omitempty"`
}

type Plan struct {
	ID      string    `json:"id"`
	Created time.Time `json:"created"`
	Moves   []Move    `json:"moves"`
	Skipped []string  `json:"skipped,omitempty"`
}

type Planner struct {
	Dest       string
	Classifier Classifier
}

func (p Planner) Build(ctx context.Context, files []File) (Plan, error) {
	plan := Plan{
		ID:      time.Now().UTC().Format("20060102T150405") + "-" + rand.Text()[:6],
		Created: time.Now().UTC(),
	}
	taken := map[string]bool{}
	for _, f := range files {
		c, err := p.Classifier.Classify(ctx, f)
		if errors.Is(err, ErrUnclassified) {
			plan.Skipped = append(plan.Skipped, f.Path)
			continue
		}
		if err != nil {
			return Plan{}, fmt.Errorf("classify %s: %w", f.Path, err)
		}
		category, ok := pathElem(c.Category)
		if !ok {
			plan.Skipped = append(plan.Skipped, f.Path)
			continue
		}
		name := f.Name()
		if base, ok := pathElem(c.Name); ok {
			name = base + filepath.Ext(f.Path)
		}
		target := filepath.Join(p.Dest, category, name)
		if target == f.Path {
			continue
		}
		target = freePath(target, taken)
		taken[target] = true
		plan.Moves = append(plan.Moves, Move{From: f.Path, To: target, Reason: c.Reason})
	}
	return plan, nil
}

func pathElem(s string) (string, bool) {
	s = strings.TrimSpace(s)
	if s == "" || s == "." || s == ".." || strings.ContainsAny(s, `/\`) || strings.ContainsRune(s, 0) {
		return "", false
	}
	return s, true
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
