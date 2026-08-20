package main

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite"
)

// Store wraps the SQLite database and all persistence for users and scripts.
// It is the single source of truth for user data; the session cookie only
// carries identity (user id), never script content.
type Store struct {
	db *sql.DB
}

// Script is a row from the scripts table.
type Script struct {
	ID        int64
	UserID    int64
	Title     string
	Logline   string
	Content   string
	CreatedAt time.Time
	UpdatedAt time.Time
}

// openStore opens (creating if needed) the SQLite database at path and runs
// migrations. Tests pass a temp file; production passes SCRIPTWRITER_DB.
func openStore(path string) (*Store, error) {
	if path == "" {
		path = "scriptwriter.db"
	}
	if dir := filepath.Dir(path); dir != "." && dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, fmt.Errorf("create db dir: %w", err)
		}
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	// modernc sqlite handles a single writer fine with the default journal;
	// WAL keeps reads non-blocking for the scripts list while auto-save writes.
	if _, err := db.Exec(`PRAGMA journal_mode=WAL`); err != nil {
		return nil, fmt.Errorf("enable WAL: %w", err)
	}
	if _, err := db.Exec(`
		CREATE TABLE IF NOT EXISTS users (
			id          INTEGER PRIMARY KEY AUTOINCREMENT,
			google_sub  TEXT    NOT NULL UNIQUE,
			email       TEXT    NOT NULL DEFAULT '',
			name        TEXT    NOT NULL DEFAULT '',
			created_at  TEXT    NOT NULL DEFAULT (datetime('now'))
		);
		CREATE TABLE IF NOT EXISTS scripts (
			id          INTEGER PRIMARY KEY AUTOINCREMENT,
			user_id     INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
			title       TEXT    NOT NULL DEFAULT 'Untitled Script',
			logline     TEXT    NOT NULL DEFAULT '',
			content     TEXT    NOT NULL DEFAULT '',
			created_at  TEXT    NOT NULL DEFAULT (datetime('now')),
			updated_at  TEXT    NOT NULL DEFAULT (datetime('now'))
		);
		CREATE INDEX IF NOT EXISTS idx_scripts_user ON scripts(user_id, updated_at DESC);
		CREATE TABLE IF NOT EXISTS oauth_state (
			state      TEXT PRIMARY KEY,
			created_at TEXT NOT NULL DEFAULT (datetime('now'))
		);
	`); err != nil {
		return nil, fmt.Errorf("migrate: %w", err)
	}

	// Forward migration: databases created before the logline field existed
	// won't have the column. CREATE TABLE IF NOT EXISTS does not add columns,
	// so add it when missing.
	hasLogline := false
	rows, err := db.Query(`PRAGMA table_info(scripts)`)
	if err != nil {
		return nil, fmt.Errorf("inspect schema: %w", err)
	}
	for rows.Next() {
		var cid int
		var name, ctype string
		var notnull, pk int
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
			rows.Close()
			return nil, fmt.Errorf("scan schema: %w", err)
		}
		if name == "logline" {
			hasLogline = true
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("schema rows: %w", err)
	}
	if !hasLogline {
		if _, err := db.Exec(`ALTER TABLE scripts ADD COLUMN logline TEXT NOT NULL DEFAULT ''`); err != nil {
			return nil, fmt.Errorf("migrate logline column: %w", err)
		}
	}
	return &Store{db: db}, nil
}

func (s *Store) Close() error { return s.db.Close() }

// UpsertUser returns the user id for a Google account, creating the row if
// this is a first sign-in.
func (s *Store) UpsertUser(googleSub, email, name string) (int64, error) {
	_, err := s.db.Exec(`
		INSERT INTO users (google_sub, email, name)
		VALUES (?, ?, ?)
		ON CONFLICT(google_sub) DO UPDATE SET
			email = excluded.email,
			name  = excluded.name
	`, googleSub, email, name)
	if err != nil {
		return 0, fmt.Errorf("upsert user: %w", err)
	}
	// Re-query rather than trusting LastInsertId across the upsert, so the
	// id is correct for both insert and conflict paths.
	var id int64
	err = s.db.QueryRow(`SELECT id FROM users WHERE google_sub = ?`, googleSub).Scan(&id)
	if err != nil {
		return 0, fmt.Errorf("select user id: %w", err)
	}
	return id, nil
}

// CreateScript makes a new empty script for the user and returns its id.
func (s *Store) CreateScript(userID int64, title string) (int64, error) {
	if title == "" {
		title = "Untitled Script"
	}
	res, err := s.db.Exec(
		`INSERT INTO scripts (user_id, title) VALUES (?, ?)`,
		userID, title,
	)
	if err != nil {
		return 0, fmt.Errorf("create script: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, fmt.Errorf("script id: %w", err)
	}
	return id, nil
}

// ListScripts returns the user's scripts, newest first.
func (s *Store) ListScripts(userID int64) ([]Script, error) {
	rows, err := s.db.Query(
		`SELECT id, user_id, title, logline, content, created_at, updated_at
		 FROM scripts WHERE user_id = ? ORDER BY updated_at DESC`,
		userID,
	)
	if err != nil {
		return nil, fmt.Errorf("list scripts: %w", err)
	}
	defer rows.Close()

	scripts := []Script{}
	for rows.Next() {
		var sc Script
		var created, updated string
		if err := rows.Scan(&sc.ID, &sc.UserID, &sc.Title, &sc.Logline, &sc.Content, &created, &updated); err != nil {
			return nil, fmt.Errorf("scan script: %w", err)
		}
		sc.CreatedAt, _ = time.Parse("2006-01-02 15:04:05", created)
		sc.UpdatedAt, _ = time.Parse("2006-01-02 15:04:05", updated)
		scripts = append(scripts, sc)
	}
	return scripts, rows.Err()
}

// GetScript returns one script, verifying it belongs to the user.
func (s *Store) GetScript(userID, scriptID int64) (*Script, error) {
	var sc Script
	var created, updated string
	err := s.db.QueryRow(
		`SELECT id, user_id, title, logline, content, created_at, updated_at
		 FROM scripts WHERE id = ? AND user_id = ?`,
		scriptID, userID,
	).Scan(&sc.ID, &sc.UserID, &sc.Title, &sc.Logline, &sc.Content, &created, &updated)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get script: %w", err)
	}
	sc.CreatedAt, _ = time.Parse("2006-01-02 15:04:05", created)
	sc.UpdatedAt, _ = time.Parse("2006-01-02 15:04:05", updated)
	return &sc, nil
}

// SaveScript updates title, logline, and content for a script owned by the
// user. It returns the number of rows affected (0 means the script doesn't
// belong to the user or doesn't exist).
func (s *Store) SaveScript(userID, scriptID int64, title, logline, content string) (int64, error) {
	if title == "" {
		title = "Untitled Script"
	}
	res, err := s.db.Exec(
		`UPDATE scripts SET title = ?, logline = ?, content = ?, updated_at = datetime('now')
		 WHERE id = ? AND user_id = ?`,
		title, logline, content, scriptID, userID,
	)
	if err != nil {
		return 0, fmt.Errorf("save script: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("save rows: %w", err)
	}
	return n, nil
}

// DuplicateScript copies a script (title becomes "X (Copy)") and returns the
// new script's id. It verifies ownership; a foreign script yields 0, nil.
func (s *Store) DuplicateScript(userID, scriptID int64) (int64, error) {
	src, err := s.GetScript(userID, scriptID)
	if err != nil {
		return 0, err
	}
	if src == nil {
		return 0, nil
	}
	title := src.Title + " (Copy)"
	res, err := s.db.Exec(
		`INSERT INTO scripts (user_id, title, logline, content) VALUES (?, ?, ?, ?)`,
		userID, title, src.Logline, src.Content,
	)
	if err != nil {
		return 0, fmt.Errorf("duplicate script: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, fmt.Errorf("duplicate id: %w", err)
	}
	return id, nil
}

// DeleteScript removes a script only if it belongs to the user.
func (s *Store) DeleteScript(userID, scriptID int64) error {
	_, err := s.db.Exec(
		`DELETE FROM scripts WHERE id = ? AND user_id = ?`,
		scriptID, userID,
	)
	if err != nil {
		return fmt.Errorf("delete script: %w", err)
	}
	return nil
}

// oauthStateTTL is how long an OAuth login state token stays valid. Google
// logins take seconds, not minutes; 15 minutes is generous and keeps the
// table from accumulating junk.
const oauthStateTTL = "-15 minutes"

// SaveOAuthState records a login state token. It is called before redirecting
// to Google, so the callback can verify the request is one we started. Stale
// tokens older than the TTL are purged opportunistically on each save.
func (s *Store) SaveOAuthState(state string) error {
	if _, err := s.db.Exec(`INSERT OR IGNORE INTO oauth_state (state) VALUES (?)`, state); err != nil {
		return fmt.Errorf("save oauth state: %w", err)
	}
	if _, err := s.db.Exec(`DELETE FROM oauth_state WHERE created_at < datetime('now', ?)`, oauthStateTTL); err != nil {
		return fmt.Errorf("purge oauth state: %w", err)
	}
	return nil
}

// ConsumeOAuthState atomically validates and removes a login state token.
// The single DELETE both proves the token exists and is fresh and claims it
// in one step, so with multiple app instances sharing the database only one
// of them can ever accept a given callback.
func (s *Store) ConsumeOAuthState(state string) (bool, error) {
	res, err := s.db.Exec(
		`DELETE FROM oauth_state
		 WHERE state = ? AND created_at >= datetime('now', ?)`,
		state, oauthStateTTL,
	)
	if err != nil {
		return false, fmt.Errorf("consume oauth state: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("consume oauth state rows: %w", err)
	}
	return n > 0, nil
}
