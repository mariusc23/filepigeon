package core

import (
	"errors"
	"fmt"
)

var ErrNothingToUndo = errors.New("nothing to undo")

type JournalEntry struct {
	ID     int64
	PlanID string
	Action Action
}

type Journal interface {
	Record(planID string, a Action) error
	// Pending returns the entries of planID that are not reverted. An empty
	// planID means the last plan that has such entries.
	Pending(planID string) (string, []JournalEntry, error)
	MarkReverted(id int64) error
}

type Trash interface {
	Trash(path string) (string, error)
	Restore(trashed, original string) error
}

func Apply(plan Plan, j Journal, t Trash) (int, error) {
	for i, a := range plan.Actions {
		switch a.Kind {
		case KindMove:
			if err := Move(a.From, a.To); err != nil {
				return i, fmt.Errorf("move %s: %w", a.From, err)
			}
		case KindCopy:
			if err := Copy(a.From, a.To); err != nil {
				return i, fmt.Errorf("copy %s: %w", a.From, err)
			}
		case KindTrash:
			to, err := t.Trash(a.From)
			if err != nil {
				return i, fmt.Errorf("trash %s: %w", a.From, err)
			}
			a.To = to
		case KindTag:
			added, err := AddTags(a.From, a.Tags)
			if err != nil {
				return i, fmt.Errorf("tag %s: %w", a.From, err)
			}
			a.Tags = added
		default:
			return i, fmt.Errorf("unknown action %q", a.Kind)
		}
		if err := j.Record(plan.ID, a); err != nil {
			return i + 1, fmt.Errorf("journal %s: %w", a.From, err)
		}
	}
	return len(plan.Actions), nil
}

func Undo(j Journal, t Trash) (string, int, error) {
	return UndoPlan(j, t, "")
}

func UndoPlan(j Journal, t Trash, planID string) (string, int, error) {
	planID, entries, err := j.Pending(planID)
	if err != nil {
		return "", 0, err
	}
	if len(entries) == 0 {
		return "", 0, ErrNothingToUndo
	}
	// blocked holds the paths where a failed move did not put a file back.
	// An earlier entry that ends at such a path is for the same file and must
	// not run, because another file can be at that path.
	blocked := map[string]bool{}
	var errs []error
	reverted := 0
	for i := len(entries) - 1; i >= 0; i-- {
		e := entries[i]
		if blocked[e.Action.To] {
			blocked[e.Action.From] = true
			continue
		}
		if err := revert(e.Action, t); err != nil {
			if e.Action.Kind != KindTag {
				blocked[e.Action.From] = true
			}
			errs = append(errs, fmt.Errorf("restore %s: %w", e.Action.From, err))
			continue
		}
		reverted++
		if err := j.MarkReverted(e.ID); err != nil {
			return planID, reverted, errors.Join(append(errs, fmt.Errorf("journal restore %s: %w", e.Action.From, err))...)
		}
	}
	return planID, reverted, errors.Join(errs...)
}

func revert(a Action, t Trash) error {
	switch a.Kind {
	case KindTrash:
		if a.To == "" {
			return errors.New("trash location unknown")
		}
		return t.Restore(a.To, a.From)
	case KindCopy:
		_, err := t.Trash(a.To)
		return err
	case KindTag:
		return RemoveTags(a.From, a.Tags)
	}
	return Move(a.To, a.From)
}
