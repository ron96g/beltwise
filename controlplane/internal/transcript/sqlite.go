package transcript

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite" // pure-Go driver, no cgo
)

// SQLite is the durable adapter (ADR-0145): one database file on a volume, WAL mode, append-only. A single writer
// (the leader-elected manager) is assumed; the busy timeout covers concurrent appends within the process.
type SQLite struct {
	db        *sql.DB
	namespace string
}

// migrations are applied in order; the applied version is PRAGMA user_version. Append only — never edit a migration.
var migrations = []string{
	`CREATE TABLE entries (
		namespace TEXT NOT NULL,
		run       TEXT NOT NULL,
		source    TEXT NOT NULL CHECK (source IN ('observed','reported')),
		seq       INTEGER NOT NULL,
		role      TEXT NOT NULL,
		content   TEXT NOT NULL,
		at        TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ','now')),
		PRIMARY KEY (namespace, run, source, seq)
	) WITHOUT ROWID;
	CREATE INDEX entries_by_run ON entries (namespace, run);`,
}

func init() {
	Register("sqlite", func(cfg Config) (Store, error) { return OpenSQLite(cfg.Path, cfg.Namespace) })
}

// OpenSQLite opens (creating) the database and migrates it.
func OpenSQLite(path, namespace string) (*SQLite, error) {
	if path == "" {
		return nil, errors.New("transcript sqlite: a database path is required")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=synchronous(NORMAL)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1) // serialize writes in-process; WAL keeps readers unblocked
	s := &SQLite{db: db, namespace: namespace}
	if err := s.migrate(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

func (s *SQLite) migrate() error {
	var version int
	if err := s.db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil {
		return err
	}
	for i := version; i < len(migrations); i++ {
		tx, err := s.db.Begin()
		if err != nil {
			return err
		}
		if _, err := tx.Exec(migrations[i]); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("transcript migration %d: %w", i+1, err)
		}
		if _, err := tx.Exec(fmt.Sprintf(`PRAGMA user_version = %d`, i+1)); err != nil {
			_ = tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}

func (s *SQLite) Observe(ctx context.Context, run, role, content string) error {
	// The next observed sequence is assigned inside the insert, so concurrent appends never collide.
	_, err := s.db.ExecContext(ctx, `INSERT INTO entries (namespace, run, source, seq, role, content)
		SELECT ?, ?, 'observed', COALESCE(MAX(seq), 0) + 1, ?, ? FROM entries WHERE namespace = ? AND run = ? AND source = 'observed'`,
		s.namespace, run, role, clip(content), s.namespace, run)
	return err
}

func (s *SQLite) Report(ctx context.Context, run string, seq int, role, content string) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO entries (namespace, run, source, seq, role, content) VALUES (?, ?, 'reported', ?, ?, ?)
		ON CONFLICT (namespace, run, source, seq) DO NOTHING`, s.namespace, run, seq, role, clip(content))
	return err
}

func (s *SQLite) Entries(ctx context.Context, run string) ([]Entry, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT seq, source, role, content, at FROM entries WHERE namespace = ? AND run = ?
		ORDER BY source, seq`, s.namespace, run)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Entry
	for rows.Next() {
		var e Entry
		var src, at string
		if err := rows.Scan(&e.Seq, &src, &e.Role, &e.Content, &at); err != nil {
			return nil, err
		}
		e.At, _ = time.Parse("2006-01-02T15:04:05.000Z", at)
		e.Source = Source(src)
		out = append(out, e)
	}
	return out, rows.Err()
}

func (s *SQLite) Close() error { return s.db.Close() }
