package state

import (
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/mariusc23/filepigeon/internal/core"
)

type PlanSummary struct {
	ID       string      `json:"id"`
	At       time.Time   `json:"at"`
	Actions  int         `json:"actions"`
	Reverted int         `json:"reverted"`
	First    core.Action `json:"first"`
}

func (s *Store) History(limit int) ([]PlanSummary, error) {
	rows, err := s.db.Query(`
		WITH p AS (
			SELECT plan_id, MIN(id) AS first, MAX(id) AS last, MIN(at) AS at, COUNT(*) AS n, SUM(reverted) AS r
			FROM journal GROUP BY plan_id
		)
		SELECT p.plan_id, p.at, p.n, p.r, j.kind, j.from_path, j.to_path FROM p JOIN journal j ON j.id = p.first
		ORDER BY p.last DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PlanSummary
	for rows.Next() {
		var p PlanSummary
		var at, kind string
		if err := rows.Scan(&p.ID, &at, &p.Actions, &p.Reverted, &kind, &p.First.From, &p.First.To); err != nil {
			return nil, err
		}
		p.First.Kind = core.Kind(kind)
		p.At, _ = time.Parse(time.RFC3339Nano, at)
		out = append(out, p)
	}
	return out, rows.Err()
}

type Entry struct {
	ID       int64       `json:"id"`
	PlanID   string      `json:"plan_id"`
	At       time.Time   `json:"at"`
	Action   core.Action `json:"action"`
	Reverted bool        `json:"reverted"`
}

// Entries returns journal entries, newest first. An empty planID means
// every plan.
func (s *Store) Entries(planID string, limit int) ([]Entry, error) {
	rows, err := s.db.Query(`
		SELECT id, plan_id, at, kind, from_path, to_path, reason, reverted, tags FROM journal
		WHERE ? = '' OR plan_id = ? ORDER BY id DESC LIMIT ?`, planID, planID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Entry
	for rows.Next() {
		var e Entry
		var at, kind, tags string
		if err := rows.Scan(&e.ID, &e.PlanID, &at, &kind, &e.Action.From, &e.Action.To, &e.Action.Reason, &e.Reverted, &tags); err != nil {
			return nil, err
		}
		e.At, _ = time.Parse(time.RFC3339Nano, at)
		e.Action.Kind = core.Kind(kind)
		e.Action.Tags = splitTags(tags)
		out = append(out, e)
	}
	return out, rows.Err()
}

// Approve applies each item and removes it from the queue. All items share
// one plan, so one undo reverses them together. A failed item stays in the
// queue with its error.
func (s *Store) Approve(items []QueueItem, t core.Trash) (string, int, error) {
	planID := core.NewPlanID(time.Now())
	var errs []error
	done := 0
	for _, it := range items {
		actions := slices.Clone(it.Actions)
		for i := range actions {
			actions[i].Review = false
		}
		if _, err := core.Apply(core.Plan{ID: planID, Actions: actions}, s, t); err != nil {
			errs = append(errs, fmt.Errorf("item %d: %w", it.ID, err), s.Fail(it.ID, err))
			continue
		}
		if err := s.Resolve(it.ID); err != nil {
			errs = append(errs, err)
		}
		done++
	}
	return planID, done, errors.Join(errs...)
}
