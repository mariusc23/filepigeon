package core

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"
)

var (
	ErrTargetExists  = errors.New("target exists")
	ErrNothingToUndo = errors.New("nothing to undo")
)

type Entry struct {
	PlanID   string    `json:"plan_id"`
	At       time.Time `json:"at"`
	Move     Move      `json:"move"`
	Reverted bool      `json:"reverted,omitempty"`
}

type Journal struct {
	path string
}

func OpenJournal(path string) (*Journal, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	return &Journal{path: path}, nil
}

func (j *Journal) Append(e Entry) (err error) {
	f, err := os.OpenFile(j.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	if err := json.NewEncoder(f).Encode(e); err != nil {
		return err
	}
	return f.Sync()
}

func (j *Journal) Entries() ([]Entry, error) {
	f, err := os.Open(j.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var entries []Entry
	dec := json.NewDecoder(f)
	for {
		var e Entry
		err := dec.Decode(&e)
		if errors.Is(err, io.EOF) {
			return entries, nil
		}
		if err != nil {
			return nil, fmt.Errorf("read journal %s: %w", j.path, err)
		}
		entries = append(entries, e)
	}
}

func Apply(plan Plan, j *Journal) (int, error) {
	for i, m := range plan.Moves {
		if err := move(m.From, m.To); err != nil {
			return i, fmt.Errorf("move %s: %w", m.From, err)
		}
		if err := j.Append(Entry{PlanID: plan.ID, At: time.Now().UTC(), Move: m}); err != nil {
			return i + 1, fmt.Errorf("journal move %s: %w", m.From, err)
		}
	}
	return len(plan.Moves), nil
}

func Undo(j *Journal) (planID string, reverted int, err error) {
	entries, err := j.Entries()
	if err != nil {
		return "", 0, err
	}
	type key struct {
		plan string
		move Move
	}
	done := map[key]bool{}
	for _, e := range entries {
		if e.Reverted {
			done[key{e.PlanID, e.Move}] = true
		}
	}
	for i := len(entries) - 1; i >= 0 && planID == ""; i-- {
		e := entries[i]
		if !e.Reverted && !done[key{e.PlanID, e.Move}] {
			planID = e.PlanID
		}
	}
	if planID == "" {
		return "", 0, ErrNothingToUndo
	}
	var pending []Move
	for _, e := range entries {
		if e.PlanID == planID && !e.Reverted && !done[key{e.PlanID, e.Move}] {
			pending = append(pending, e.Move)
		}
	}
	for i := len(pending) - 1; i >= 0; i-- {
		m := pending[i]
		if err := move(m.To, m.From); err != nil {
			return planID, reverted, fmt.Errorf("restore %s: %w", m.From, err)
		}
		if err := j.Append(Entry{PlanID: planID, At: time.Now().UTC(), Move: m, Reverted: true}); err != nil {
			return planID, reverted + 1, fmt.Errorf("journal restore %s: %w", m.From, err)
		}
		reverted++
	}
	return planID, reverted, nil
}

func move(from, to string) error {
	if _, err := os.Lstat(to); err == nil {
		return fmt.Errorf("%s: %w", to, ErrTargetExists)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
		return err
	}
	return os.Rename(from, to)
}
