// Package store owns the SQLite database: the list, its operation receipts,
// instance settings, browser sessions, and API tokens.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite"
)

// Store wraps the single SQLite connection. getme is one process with a
// small amount of data, so one connection serializes every transaction and
// rules out SQLITE_BUSY between our own requests.
type Store struct {
	db  *sql.DB
	now func() time.Time
}

// Open opens (creating if needed) the database at path and applies migrations.
// A getme 2.x database can be opened directly; its items and IDs are kept.
func Open(path string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, fmt.Errorf("create data directory: %w", err)
	}
	dsn := "file:" + path + "?_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	db.SetConnMaxLifetime(0)
	s := &Store{db: db, now: time.Now}
	if err := s.migrate(context.Background()); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) Close() error { return s.db.Close() }

// Ping reports whether the database answers queries.
func (s *Store) Ping(ctx context.Context) error {
	var one int
	return s.db.QueryRowContext(ctx, "SELECT 1").Scan(&one)
}

var migrations = []string{
	// 1: the list tables, compatible with getme 2.x databases.
	`CREATE TABLE IF NOT EXISTS items (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		name TEXT NOT NULL,
		checked INTEGER NOT NULL DEFAULT 0,
		position INTEGER NOT NULL DEFAULT 0
	);
	CREATE INDEX IF NOT EXISTS idx_items_sort ON items(checked, position, id);
	CREATE TABLE IF NOT EXISTS list_state (id INTEGER PRIMARY KEY CHECK(id = 1), revision INTEGER NOT NULL);
	INSERT OR IGNORE INTO list_state VALUES (1, 0);
	CREATE TABLE IF NOT EXISTS operations (id TEXT PRIMARY KEY, fingerprint TEXT NOT NULL, result TEXT NOT NULL);`,

	// 2: receipts gain a timestamp so they can be pruned. Receipts written by
	// getme 2.x get 0 and are pruned on the first start.
	`ALTER TABLE operations ADD COLUMN created_at INTEGER NOT NULL DEFAULT 0;
	CREATE INDEX idx_operations_created ON operations(created_at);`,

	// 3: instance settings, accounts, browser sessions, API tokens, and
	// attribution of who added each item.
	`CREATE TABLE settings (key TEXT PRIMARY KEY, value TEXT NOT NULL);
	CREATE TABLE users (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		username TEXT NOT NULL UNIQUE COLLATE NOCASE,
		password_hash TEXT NOT NULL,
		is_admin INTEGER NOT NULL DEFAULT 0,
		created_at INTEGER NOT NULL
	);
	CREATE TABLE sessions (
		token_hash TEXT PRIMARY KEY,
		user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		created_at INTEGER NOT NULL,
		expires_at INTEGER NOT NULL
	);
	CREATE INDEX idx_sessions_user ON sessions(user_id);
	CREATE TABLE api_tokens (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		name TEXT NOT NULL,
		token_hash TEXT NOT NULL UNIQUE,
		hint TEXT NOT NULL,
		created_at INTEGER NOT NULL,
		last_used_at INTEGER
	);
	CREATE INDEX idx_api_tokens_user ON api_tokens(user_id);
	ALTER TABLE items ADD COLUMN added_by TEXT;`,
}

func (s *Store) migrate(ctx context.Context) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var version int
	if err := tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if version > len(migrations) {
		return fmt.Errorf("database schema %d is newer than this getme (%d); upgrade getme", version, len(migrations))
	}
	for i := version; i < len(migrations); i++ {
		if _, err := tx.ExecContext(ctx, migrations[i]); err != nil {
			return fmt.Errorf("migration %d: %w", i+1, err)
		}
	}
	if _, err := tx.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version = %d", len(migrations))); err != nil {
		return err
	}
	return tx.Commit()
}

// Prune removes expired sessions and operation receipts older than maxAge.
// Receipts only need to outlive a client's retry window.
func (s *Store) Prune(ctx context.Context, maxAge time.Duration) error {
	now := s.now()
	if _, err := s.db.ExecContext(ctx, "DELETE FROM sessions WHERE expires_at < ?", now.Unix()); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, "DELETE FROM operations WHERE created_at < ?", now.Add(-maxAge).Unix())
	return err
}

// InstanceState holds the per-instance flags needed by every request.
type InstanceState struct {
	SetupDone      bool
	Protected      bool
	ListName       string
	AllowCrossSite bool
}

// InstanceState reads the instance settings and whether any user exists in a
// single query.
func (s *Store) InstanceState(ctx context.Context) (InstanceState, error) {
	var st InstanceState
	err := s.db.QueryRowContext(ctx, `SELECT
		COALESCE((SELECT value FROM settings WHERE key = ?), '') != '',
		COALESCE((SELECT value FROM settings WHERE key = ?), ''),
		COALESCE((SELECT value FROM settings WHERE key = ?), '') != '',
		EXISTS(SELECT 1 FROM users)`,
		SettingSetupComplete, SettingListName, SettingAllowCrossSite,
	).Scan(&st.SetupDone, &st.ListName, &st.AllowCrossSite, &st.Protected)
	return st, err
}

// Setting returns a stored setting, or "" when unset.
func (s *Store) Setting(ctx context.Context, key string) (string, error) {
	var value string
	err := s.db.QueryRowContext(ctx, "SELECT value FROM settings WHERE key = ?", key).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return value, err
}

// SetSetting stores a setting. An empty value deletes it.
func (s *Store) SetSetting(ctx context.Context, key, value string) error {
	if value == "" {
		_, err := s.db.ExecContext(ctx, "DELETE FROM settings WHERE key = ?", key)
		return err
	}
	_, err := s.db.ExecContext(ctx, "INSERT INTO settings(key, value) VALUES(?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value", key, value)
	return err
}
