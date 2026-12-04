package state

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/mariusc23/filepigeon/internal/core"
)

const (
	StatusPending  = "pending"
	StatusRejected = "rejected"
	StatusFailed   = "failed"
)

var ErrNoItem = errors.New("no such queue item")

type QueueItem struct {
	ID      int64         `json:"id"`
	Folder  string        `json:"folder"`
	Path    string        `json:"path"`
	Actions []core.Action `json:"actions"`
	Status  string        `json:"status"`
	Error   string        `json:"error,omitempty"`
	Updated time.Time     `json:"updated"`
}

type signature struct {
	size  int64
	mtime int64
}

func stat(path string) (signature, bool) {
	info, err := os.Lstat(path)
	if err != nil {
		return signature{}, false
	}
	return signature{info.Size(), info.ModTime().UnixNano()}, true
}

// SyncQueue makes the queue of folder match the latest plan. scanned holds the
// files that the scan saw. Each group holds the actions for one file, and the
// first action starts at that file. A rejected file stays out of the queue
// until it changes. An item gets a new ID when its actions do something else,
// so that a decision about the old actions cannot apply the new ones. It returns the
// number of items that are new or changed.
func (s *Store) SyncQueue(folder string, scanned []string, groups [][]core.Action) (int, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()

	seen := map[string]bool{}
	for _, p := range scanned {
		seen[p] = true
	}
	planned := map[string][]core.Action{}
	var order []string
	for _, g := range groups {
		if len(g) > 0 {
			if _, dup := planned[g[0].From]; !dup {
				order = append(order, g[0].From)
			}
			planned[g[0].From] = g
		}
	}

	type row struct {
		id      int64
		path    string
		sig     signature
		actions string
		status  string
	}
	rows, err := tx.Query(`SELECT id, path, size, mtime, actions, status FROM queue WHERE folder = ?`, folder)
	if err != nil {
		return 0, err
	}
	existing := map[string]row{}
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.id, &r.path, &r.sig.size, &r.sig.mtime, &r.actions, &r.status); err != nil {
			rows.Close()
			return 0, err
		}
		existing[r.path] = r
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}

	for path, r := range existing {
		sig, ok := stat(path)
		_, stillPlanned := planned[path]
		drop := !ok ||
			(r.status == StatusRejected && sig != r.sig) ||
			(r.status != StatusRejected && seen[path] && !stillPlanned)
		if drop {
			if _, err := tx.Exec(`DELETE FROM queue WHERE id = ?`, r.id); err != nil {
				return 0, err
			}
			delete(existing, path)
		}
	}

	changed := 0
	now := time.Now().UTC().Format(time.RFC3339Nano)
	for _, path := range order {
		actions := planned[path]
		sig, ok := stat(path)
		if !ok {
			continue
		}
		data, err := json.Marshal(actions)
		if err != nil {
			return 0, err
		}
		r, found := existing[path]
		if !found {
			// Paths are unique in the queue, and another folder can plan
			// the same file, such as an outer recursive folder. Its row
			// keeps its rejection and its ID.
			r.path = path
			err := tx.QueryRow(`SELECT id, size, mtime, actions, status FROM queue WHERE path = ?`, path).
				Scan(&r.id, &r.sig.size, &r.sig.mtime, &r.actions, &r.status)
			switch {
			case errors.Is(err, sql.ErrNoRows):
			case err != nil:
				return 0, err
			case r.status == StatusRejected && r.sig != sig:
				if _, err := tx.Exec(`DELETE FROM queue WHERE id = ?`, r.id); err != nil {
					return 0, err
				}
			default:
				found = true
			}
		}
		switch {
		case found && r.status == StatusRejected:
			continue
		case found && r.status == StatusPending && r.actions == string(data) && r.sig == sig:
			continue
		case found && effect(r.actions) != effect(string(data)):
			if _, err := tx.Exec(`DELETE FROM queue WHERE id = ?`, r.id); err != nil {
				return 0, err
			}
		}
		_, err = tx.Exec(`
			INSERT INTO queue (folder, path, size, mtime, actions, status, error, updated) VALUES (?, ?, ?, ?, ?, ?, '', ?)
			ON CONFLICT (path) DO UPDATE SET folder = excluded.folder, size = excluded.size, mtime = excluded.mtime,
				actions = excluded.actions, status = excluded.status, error = '', updated = excluded.updated`,
			folder, path, sig.size, sig.mtime, string(data), StatusPending, now)
		if err != nil {
			return 0, err
		}
		changed++
	}
	return changed, tx.Commit()
}

func (s *Store) ForgetRejections(paths []string) error {
	for _, p := range paths {
		if _, err := s.db.Exec(`DELETE FROM queue WHERE path = ? AND status = ?`, p, StatusRejected); err != nil {
			return err
		}
	}
	return nil
}

// effect ignores the reasons, because a reason can change while the files get
// the same changes, for example when the model answer comes from the cache.
func effect(actions string) string {
	var list []core.Action
	if json.Unmarshal([]byte(actions), &list) != nil {
		return actions
	}
	for i := range list {
		list[i].Reason = ""
	}
	data, _ := json.Marshal(list)
	return string(data)
}

// Queue returns the items that wait for a decision, oldest first. An empty
// folder means every folder.
func (s *Store) Queue(folder string) ([]QueueItem, error) {
	rows, err := s.db.Query(`
		SELECT id, folder, path, actions, status, error, updated FROM queue
		WHERE status != ? AND (? = '' OR folder = ?) ORDER BY folder, id`, StatusRejected, folder, folder)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var items []QueueItem
	for rows.Next() {
		it, err := scanItem(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, it)
	}
	return items, rows.Err()
}

func (s *Store) QueueItem(id int64) (QueueItem, error) {
	it, err := scanItem(s.db.QueryRow(`SELECT id, folder, path, actions, status, error, updated FROM queue WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return QueueItem{}, fmt.Errorf("%w: %d", ErrNoItem, id)
	}
	return it, err
}

func scanItem(row interface{ Scan(...any) error }) (QueueItem, error) {
	var it QueueItem
	var actions, updated string
	if err := row.Scan(&it.ID, &it.Folder, &it.Path, &actions, &it.Status, &it.Error, &updated); err != nil {
		return QueueItem{}, err
	}
	if err := json.Unmarshal([]byte(actions), &it.Actions); err != nil {
		return QueueItem{}, fmt.Errorf("queue item %d: %w", it.ID, err)
	}
	it.Updated, _ = time.Parse(time.RFC3339Nano, updated)
	return it, nil
}

func (s *Store) Resolve(id int64) error {
	_, err := s.db.Exec(`DELETE FROM queue WHERE id = ?`, id)
	return err
}

func (s *Store) Reject(id int64) error {
	return s.setStatus(id, StatusRejected, "")
}

func (s *Store) Fail(id int64, cause error) error {
	return s.setStatus(id, StatusFailed, cause.Error())
}

func (s *Store) setStatus(id int64, status, msg string) error {
	res, err := s.db.Exec(`UPDATE queue SET status = ?, error = ?, updated = ? WHERE id = ?`,
		status, msg, time.Now().UTC().Format(time.RFC3339Nano), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("%w: %d", ErrNoItem, id)
	}
	return nil
}

type FolderState struct {
	Path      string
	Paused    bool
	LastRun   time.Time
	LastError string
	Applied   int
}

// AllFolders is the FolderState path that pauses every folder.
const AllFolders = ""

func (s *Store) SetPaused(path string, paused bool) error {
	_, err := s.db.Exec(`INSERT INTO folders (path, paused) VALUES (?, ?) ON CONFLICT (path) DO UPDATE SET paused = excluded.paused`, path, paused)
	return err
}

func (s *Store) Paused(path string) (bool, error) {
	var paused bool
	err := s.db.QueryRow(`SELECT EXISTS (SELECT 1 FROM folders WHERE paused = 1 AND path IN (?, ?))`, AllFolders, path).Scan(&paused)
	return paused, err
}

func (s *Store) RecordRun(path string, applied int, runErr error) error {
	msg := ""
	if runErr != nil {
		msg = runErr.Error()
	}
	_, err := s.db.Exec(`
		INSERT INTO folders (path, last_run, last_error, applied) VALUES (?, ?, ?, ?)
		ON CONFLICT (path) DO UPDATE SET last_run = excluded.last_run, last_error = excluded.last_error, applied = applied + excluded.applied`,
		path, time.Now().UTC().Format(time.RFC3339Nano), msg, applied)
	return err
}

func (s *Store) Folder(path string) (FolderState, error) {
	st := FolderState{Path: path}
	var lastRun string
	err := s.db.QueryRow(`SELECT paused, last_run, last_error, applied FROM folders WHERE path = ?`, path).
		Scan(&st.Paused, &lastRun, &st.LastError, &st.Applied)
	if errors.Is(err, sql.ErrNoRows) {
		return st, nil
	}
	st.LastRun, _ = time.Parse(time.RFC3339Nano, lastRun)
	return st, err
}

func (s *Store) ResumeAll() error {
	_, err := s.db.Exec(`UPDATE folders SET paused = 0`)
	return err
}
