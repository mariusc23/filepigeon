package state

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"github.com/mariusc23/filepigeon/internal/core"
)

var migrations = []string{`
CREATE TABLE IF NOT EXISTS journal (
	id        INTEGER PRIMARY KEY,
	plan_id   TEXT NOT NULL,
	at        TEXT NOT NULL,
	kind      TEXT NOT NULL,
	from_path TEXT NOT NULL,
	to_path   TEXT NOT NULL,
	reason    TEXT NOT NULL DEFAULT '',
	reverted  INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS journal_plan ON journal (plan_id);
CREATE TABLE IF NOT EXISTS llm_cache (
	key     TEXT PRIMARY KEY,
	value   BLOB NOT NULL,
	created TEXT NOT NULL
);`,
	`ALTER TABLE journal ADD COLUMN hash TEXT NOT NULL DEFAULT '';
CREATE INDEX journal_copy_hash ON journal (hash) WHERE kind = 'copy';`,
	`ALTER TABLE journal ADD COLUMN tags TEXT NOT NULL DEFAULT '';`,
	`CREATE TABLE queue (
	id      INTEGER PRIMARY KEY,
	folder  TEXT NOT NULL,
	path    TEXT NOT NULL UNIQUE,
	size    INTEGER NOT NULL,
	mtime   INTEGER NOT NULL,
	actions TEXT NOT NULL,
	status  TEXT NOT NULL,
	error   TEXT NOT NULL DEFAULT '',
	updated TEXT NOT NULL
);
CREATE INDEX queue_folder ON queue (folder);
CREATE TABLE folders (
	path       TEXT PRIMARY KEY,
	paused     INTEGER NOT NULL DEFAULT 0,
	last_run   TEXT NOT NULL DEFAULT '',
	last_error TEXT NOT NULL DEFAULT '',
	applied    INTEGER NOT NULL DEFAULT 0
);`,
	`CREATE TABLE queue_next (
	id      INTEGER PRIMARY KEY AUTOINCREMENT,
	folder  TEXT NOT NULL,
	path    TEXT NOT NULL UNIQUE,
	size    INTEGER NOT NULL,
	mtime   INTEGER NOT NULL,
	actions TEXT NOT NULL,
	status  TEXT NOT NULL,
	error   TEXT NOT NULL DEFAULT '',
	updated TEXT NOT NULL
);
INSERT INTO queue_next SELECT id, folder, path, size, mtime, actions, status, error, updated FROM queue;
DROP TABLE queue;
ALTER TABLE queue_next RENAME TO queue;
CREATE INDEX queue_folder ON queue (folder);`,
}

type Store struct {
	db *sql.DB
}

func Open(path string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", path+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)")
	if err != nil {
		return nil, err
	}
	if err := migrate(db); err != nil {
		db.Close()
		return nil, fmt.Errorf("open state %s: %w", path, err)
	}
	return &Store{db: db}, nil
}

func migrate(db *sql.DB) error {
	var version int
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil {
		return err
	}
	for i := version; i < len(migrations); i++ {
		tx, err := db.Begin()
		if err != nil {
			return err
		}
		if _, err := tx.Exec(migrations[i]); err != nil {
			tx.Rollback()
			return fmt.Errorf("migration %d: %w", i+1, err)
		}
		if _, err := tx.Exec(fmt.Sprintf(`PRAGMA user_version = %d`, i+1)); err != nil {
			tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) Close() error { return s.db.Close() }

func (s *Store) Record(planID string, a core.Action) error {
	_, err := s.db.Exec(
		`INSERT INTO journal (plan_id, at, kind, from_path, to_path, reason, hash, tags) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		planID, time.Now().UTC().Format(time.RFC3339Nano), string(a.Kind), a.From, a.To, a.Reason, a.Hash, joinTags(a.Tags),
	)
	return err
}

func (s *Store) Pending(planID string) (string, []core.JournalEntry, error) {
	if planID == "" {
		err := s.db.QueryRow(`SELECT plan_id FROM journal WHERE reverted = 0 ORDER BY id DESC LIMIT 1`).Scan(&planID)
		if errors.Is(err, sql.ErrNoRows) {
			return "", nil, nil
		}
		if err != nil {
			return "", nil, err
		}
	}
	rows, err := s.db.Query(
		`SELECT id, kind, from_path, to_path, reason, tags FROM journal WHERE plan_id = ? AND reverted = 0 ORDER BY id`, planID)
	if err != nil {
		return "", nil, err
	}
	defer rows.Close()
	var entries []core.JournalEntry
	for rows.Next() {
		e := core.JournalEntry{PlanID: planID}
		var kind, tags string
		if err := rows.Scan(&e.ID, &kind, &e.Action.From, &e.Action.To, &e.Action.Reason, &tags); err != nil {
			return "", nil, err
		}
		e.Action.Kind = core.Kind(kind)
		e.Action.Tags = splitTags(tags)
		entries = append(entries, e)
	}
	return planID, entries, rows.Err()
}

func (s *Store) WasCopied(hash string) (bool, error) {
	var found bool
	err := s.db.QueryRow(`SELECT EXISTS (SELECT 1 FROM journal WHERE kind = 'copy' AND hash = ? AND reverted = 0)`, hash).Scan(&found)
	return found, err
}

func (s *Store) MarkReverted(id int64) error {
	_, err := s.db.Exec(`UPDATE journal SET reverted = 1 WHERE id = ?`, id)
	return err
}

func (s *Store) CacheGet(key string) ([]byte, bool, error) {
	var value []byte
	err := s.db.QueryRow(`SELECT value FROM llm_cache WHERE key = ?`, key).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	return value, err == nil, err
}

func (s *Store) CachePut(key string, value []byte) error {
	_, err := s.db.Exec(
		`INSERT INTO llm_cache (key, value, created) VALUES (?, ?, ?) ON CONFLICT (key) DO UPDATE SET value = excluded.value, created = excluded.created`,
		key, value, time.Now().UTC().Format(time.RFC3339Nano),
	)
	return err
}

// Tag names cannot hold a line break: Finder uses it to separate the name from
// the color, so a line break is a safe separator in the journal.
func joinTags(tags []string) string { return strings.Join(tags, "\n") }

func splitTags(s string) []string {
	if s == "" {
		return nil
	}
	return strings.Split(s, "\n")
}
