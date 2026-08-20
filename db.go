package main

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// errNotFound marks "script or version does not exist / is not owned by this
// user" so handlers can map it to 404 instead of a blanket 500.
var errNotFound = fmt.Errorf("not found")

// Store wraps the SQLite database and all persistence for users and scripts.
// It is the single source of truth for user data; the session cookie only
// carries identity (user id), never script content.
type Store struct {
	db *sql.DB
}

// Script is a row from the scripts table.
//
// UpdatedAtUnix and UpdatedAtStr are display helpers filled in by
// decorateScripts. They are NOT part of the database row or the JSON cache
// (json:"-"); they exist because the Cloudflare Workers build (TinyGo) cannot
// evaluate method calls like {{.UpdatedAt.Format "..."}} inside html/template
// — TinyGo's reflect lacks NumOut — so time formatting is done in Go instead.
type Script struct {
	ID            int64
	UserID        int64
	Title         string
	Logline       string
	Byline        string
	Contact       string
	WordGoal      int64
	ShareToken    string
	Content       string
	CreatedAt     time.Time
	UpdatedAt     time.Time
	UpdatedAtUnix int64        `json:"-"`
	UpdatedAtStr  string       `json:"-"`
}

// User is a row from the users table.
type User struct {
	ID          int64
	GoogleSub   string
	Email       string
	Name        string
	SessVersion int64
	CreatedAt   string
}

// ScriptUpdate is the set of editable fields on a script.
type ScriptUpdate struct {
	Title    string
	Logline  string
	Byline   string
	Contact  string
	WordGoal int64
	Content  string
}

// Version is one autosave snapshot of a script.
type Version struct {
	ID        int64
	ScriptID  int64
	Title     string
	Content   string
	CreatedAt time.Time
}

// maxVersionsPerScript caps the version history so the table cannot grow
// without bound; the newest snapshots are kept.
const maxVersionsPerScript = 50

// openStore opens (creating if needed) the SQLite database at path and runs
// migrations. Tests pass a temp file; production passes SCRIPTWRITER_DB.
// It is the native (file-backed) opener; the Workers build uses openStoreD1
// in db_d1.go instead.
func openStore(path string) (*Store, error) {
	if path == "" {
		path = "scriptwriter.db"
	}
	if dir := filepath.Dir(path); dir != "." && dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, fmt.Errorf("create db dir: %w", err)
		}
	}
	// busy_timeout (5 s) tells SQLite to wait for the write lock instead of
	// immediately failing with SQLITE_BUSY. With WAL there's one writer;
	// auto-save + history snapshot + backups can overlap, and a short wait is
	// far better than a 500 for the writer.
	dsn := path + "?_pragma=busy_timeout(5000)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	// modernc sqlite handles a single writer fine with the default journal;
	// WAL keeps reads non-blocking for the scripts list while auto-save writes.
	if _, err := db.Exec(`PRAGMA journal_mode=WAL`); err != nil {
		return nil, fmt.Errorf("enable WAL: %w", err)
	}
	// Foreign keys are off by default in SQLite; the ON DELETE CASCADE clauses
	// (user -> scripts -> script_versions) only work with this pragma on.
	if _, err := db.Exec(`PRAGMA foreign_keys=ON`); err != nil {
		return nil, fmt.Errorf("enable foreign keys: %w", err)
	}
	if err := migrate(db); err != nil {
		return nil, err
	}
	return &Store{db: db}, nil
}

// migrate creates the schema and applies forward migrations. It runs one
// statement at a time so the same code works on both a SQLite file (native)
// and Cloudflare D1 (Workers), which rejects multi-statement Exec and the
// journal_mode/busy_timeout pragmas.
func migrate(db *sql.DB) error {
	statements := []string{
		`CREATE TABLE IF NOT EXISTS users (
			id           INTEGER PRIMARY KEY AUTOINCREMENT,
			google_sub   TEXT    NOT NULL UNIQUE,
			email        TEXT    NOT NULL DEFAULT '',
			name         TEXT    NOT NULL DEFAULT '',
			sess_version INTEGER NOT NULL DEFAULT 0,
			created_at   TEXT    NOT NULL DEFAULT (datetime('now'))
		)`,
		`CREATE TABLE IF NOT EXISTS scripts (
			id          INTEGER PRIMARY KEY AUTOINCREMENT,
			user_id     INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
			title       TEXT    NOT NULL DEFAULT 'Untitled Script',
			logline     TEXT    NOT NULL DEFAULT '',
			byline      TEXT    NOT NULL DEFAULT '',
			contact     TEXT    NOT NULL DEFAULT '',
			word_goal   INTEGER NOT NULL DEFAULT 0,
			share_token TEXT,
			deleted_at  TEXT,
			content     TEXT    NOT NULL DEFAULT '',
			created_at  TEXT    NOT NULL DEFAULT (datetime('now')),
			updated_at  TEXT    NOT NULL DEFAULT (datetime('now'))
		)`,
		`CREATE INDEX IF NOT EXISTS idx_scripts_user ON scripts(user_id, updated_at DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_scripts_share ON scripts(share_token) WHERE share_token IS NOT NULL AND share_token != ''`,
		`CREATE TABLE IF NOT EXISTS oauth_state (
			state      TEXT PRIMARY KEY,
			created_at TEXT NOT NULL DEFAULT (datetime('now'))
		)`,
		`CREATE TABLE IF NOT EXISTS script_versions (
			id         INTEGER PRIMARY KEY AUTOINCREMENT,
			script_id  INTEGER NOT NULL REFERENCES scripts(id) ON DELETE CASCADE,
			title      TEXT    NOT NULL DEFAULT '',
			content    TEXT    NOT NULL DEFAULT '',
			created_at TEXT    NOT NULL DEFAULT (datetime('now'))
		)`,
		`CREATE INDEX IF NOT EXISTS idx_versions_script ON script_versions(script_id, created_at DESC)`,
	}
	for _, stmt := range statements {
		if _, err := db.Exec(stmt); err != nil {
			return fmt.Errorf("migrate: %w", err)
		}
	}

	// Forward migration: databases created before later columns existed won't
	// have them, and CREATE TABLE IF NOT EXISTS does not add columns. Check
	// PRAGMA table_info and ALTER TABLE for anything missing.
	columns := map[string]string{
		"logline":      `logline TEXT NOT NULL DEFAULT ''`,
		"byline":       `byline TEXT NOT NULL DEFAULT ''`,
		"contact":      `contact TEXT NOT NULL DEFAULT ''`,
		"word_goal":    `word_goal INTEGER NOT NULL DEFAULT 0`,
		"share_token":  `share_token TEXT`,
		"deleted_at":   `deleted_at TEXT`,
		"sess_version": `sess_version INTEGER NOT NULL DEFAULT 0`,
	}
	have := map[string]bool{}
	rows, err := db.Query(`PRAGMA table_info(scripts)`)
	if err != nil {
		return fmt.Errorf("inspect schema: %w", err)
	}
	for rows.Next() {
		var cid int
		var name, ctype string
		var notnull, pk int
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
			rows.Close()
			return fmt.Errorf("scan schema: %w", err)
		}
		have[name] = true
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return fmt.Errorf("schema rows: %w", err)
	}
	for name, ddl := range columns {
		if have[name] {
			continue
		}
		if _, err := db.Exec(`ALTER TABLE scripts ADD COLUMN ` + ddl); err != nil {
			return fmt.Errorf("migrate column %s: %w", name, err)
		}
	}
	return nil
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

// GetUser returns a user's profile row, or nil when the id is unknown.
func (s *Store) GetUser(userID int64) (*User, error) {
	var u User
	err := s.db.QueryRow(
		`SELECT id, google_sub, email, name, sess_version, created_at FROM users WHERE id = ?`,
		userID,
	).Scan(&u.ID, &u.GoogleSub, &u.Email, &u.Name, &u.SessVersion, &u.CreatedAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get user: %w", err)
	}
	return &u, nil
}

// BumpSessVersion increments the user's session version, invalidating every
// cookie minted before the bump. This is what "log out everywhere" does.
func (s *Store) BumpSessVersion(userID int64) error {
	_, err := s.db.Exec(
		`UPDATE users SET sess_version = sess_version + 1 WHERE id = ?`,
		userID,
	)
	if err != nil {
		return fmt.Errorf("bump session version: %w", err)
	}
	return nil
}

// DeleteUser permanently removes the user and, via ON DELETE CASCADE (now
// enforced by PRAGMA foreign_keys=ON), every script and version snapshot.
// This is the self-service "delete my account" action — irreversible.
func (s *Store) DeleteUser(userID int64) error {
	_, err := s.db.Exec(`DELETE FROM users WHERE id = ?`, userID)
	if err != nil {
		return fmt.Errorf("delete user: %w", err)
	}
	return nil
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

const scriptCols = `id, user_id, title, logline, byline, contact, word_goal, share_token, content, created_at, updated_at`

// scanScript fills a Script from the scriptCols projection (11 columns,
// created_at/updated_at as strings).
func scanScript(sc *Script, created, updated string, err error) (*Script, error) {
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	sc.CreatedAt, _ = time.Parse("2006-01-02 15:04:05", created)
	sc.UpdatedAt, _ = time.Parse("2006-01-02 15:04:05", updated)
	return sc, nil
}

// ListScripts returns the user's scripts, newest first. Content is included
// so export-all can zip formatted copies in one pass.
func (s *Store) ListScripts(userID int64) ([]Script, error) {
	rows, err := s.db.Query(
		`SELECT `+scriptCols+`
		 FROM scripts WHERE user_id = ? AND deleted_at IS NULL ORDER BY updated_at DESC`,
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
		var shareToken sql.NullString
		if err := rows.Scan(&sc.ID, &sc.UserID, &sc.Title, &sc.Logline, &sc.Byline, &sc.Contact, &sc.WordGoal, &shareToken, &sc.Content, &created, &updated); err != nil {
			return nil, fmt.Errorf("scan script: %w", err)
		}
		sc.ShareToken = shareToken.String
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
	var shareToken sql.NullString
	err := s.db.QueryRow(
		`SELECT `+scriptCols+` FROM scripts WHERE id = ? AND user_id = ? AND deleted_at IS NULL`,
		scriptID, userID,
	).Scan(&sc.ID, &sc.UserID, &sc.Title, &sc.Logline, &sc.Byline, &sc.Contact, &sc.WordGoal, &shareToken, &sc.Content, &created, &updated)
	sc.ShareToken = shareToken.String
	return scanScript(&sc, created, updated, err)
}

// GetScriptByShareToken returns the script behind a public share link, with
// no ownership check — that is the point of sharing.
func (s *Store) GetScriptByShareToken(token string) (*Script, error) {
	var sc Script
	var created, updated string
	var shareToken sql.NullString
	err := s.db.QueryRow(
		`SELECT `+scriptCols+` FROM scripts WHERE share_token = ? AND share_token != '' AND deleted_at IS NULL`,
		token,
	).Scan(&sc.ID, &sc.UserID, &sc.Title, &sc.Logline, &sc.Byline, &sc.Contact, &sc.WordGoal, &shareToken, &sc.Content, &created, &updated)
	sc.ShareToken = shareToken.String
	return scanScript(&sc, created, updated, err)
}

// SetShareToken sets or clears (empty string) the share token for a script
// owned by the user. Rows affected 0 means not found/not owned.
func (s *Store) SetShareToken(userID, scriptID int64, token string) (int64, error) {
	res, err := s.db.Exec(
		`UPDATE scripts SET share_token = ? WHERE id = ? AND user_id = ?`,
		token, scriptID, userID,
	)
	if err != nil {
		return 0, fmt.Errorf("set share token: %w", err)
	}
	return res.RowsAffected()
}

// SaveScript updates all editable fields for a script owned by the user. It
// returns the number of rows affected (0 means not found/not owned).
func (s *Store) SaveScript(userID, scriptID int64, up ScriptUpdate) (int64, error) {
	if up.Title == "" {
		up.Title = "Untitled Script"
	}
	res, err := s.db.Exec(
		`UPDATE scripts
		 SET title = ?, logline = ?, byline = ?, contact = ?, word_goal = ?, content = ?, updated_at = datetime('now')
		 WHERE id = ? AND user_id = ?`,
		up.Title, up.Logline, up.Byline, up.Contact, up.WordGoal, up.Content, scriptID, userID,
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

// AddVersion snapshots a script's previous state so the writer can restore
// it later. Ownership is verified via the script id.
func (s *Store) AddVersion(userID, scriptID int64, title, content string) (int64, error) {
	if _, err := s.GetScript(userID, scriptID); err != nil {
		return 0, err
	}
	res, err := s.db.Exec(
		`INSERT INTO script_versions (script_id, title, content) VALUES (?, ?, ?)`,
		scriptID, title, content,
	)
	if err != nil {
		return 0, fmt.Errorf("add version: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, fmt.Errorf("version id: %w", err)
	}
	// Keep only the newest snapshots.
	if _, err := s.db.Exec(
		`DELETE FROM script_versions WHERE id IN (
			SELECT id FROM script_versions WHERE script_id = ?
			ORDER BY created_at DESC, id DESC LIMIT -1 OFFSET ?
		)`,
		scriptID, maxVersionsPerScript,
	); err != nil {
		return 0, fmt.Errorf("prune versions: %w", err)
	}
	return id, nil
}

// ListVersions returns version snapshots for a script the user owns, newest
// first.
func (s *Store) ListVersions(userID, scriptID int64) ([]Version, error) {
	sc, err := s.GetScript(userID, scriptID)
	if err != nil {
		return nil, err
	}
	if sc == nil {
		return nil, errNotFound
	}
	rows, err := s.db.Query(
		`SELECT id, script_id, title, content, created_at
		 FROM script_versions WHERE script_id = ? ORDER BY created_at DESC, id DESC`,
		scriptID,
	)
	if err != nil {
		return nil, fmt.Errorf("list versions: %w", err)
	}
	defer rows.Close()

	versions := []Version{}
	for rows.Next() {
		var v Version
		var created string
		if err := rows.Scan(&v.ID, &v.ScriptID, &v.Title, &v.Content, &created); err != nil {
			return nil, fmt.Errorf("scan version: %w", err)
		}
		v.CreatedAt, _ = time.Parse("2006-01-02 15:04:05", created)
		versions = append(versions, v)
	}
	return versions, rows.Err()
}

// SearchScripts returns the user's scripts whose title, logline, or content
// contains the query (case-insensitive), newest first. Simple LIKE search is
// plenty at this scale (a few thousand rows max) and needs no index.
func (s *Store) SearchScripts(userID int64, query string) ([]Script, error) {
	like := "%" + query + "%"
	rows, err := s.db.Query(
		`SELECT `+scriptCols+`
		 FROM scripts
		 WHERE user_id = ? AND deleted_at IS NULL
		   AND (title LIKE ? OR logline LIKE ? OR content LIKE ?)
		 ORDER BY updated_at DESC`,
		userID, like, like, like,
	)
	if err != nil {
		return nil, fmt.Errorf("search scripts: %w", err)
	}
	defer rows.Close()

	scripts := []Script{}
	for rows.Next() {
		var sc Script
		var created, updated string
		var shareToken sql.NullString
		if err := rows.Scan(&sc.ID, &sc.UserID, &sc.Title, &sc.Logline, &sc.Byline, &sc.Contact, &sc.WordGoal, &shareToken, &sc.Content, &created, &updated); err != nil {
			return nil, fmt.Errorf("scan search: %w", err)
		}
		sc.ShareToken = shareToken.String
		sc.CreatedAt, _ = time.Parse("2006-01-02 15:04:05", created)
		sc.UpdatedAt, _ = time.Parse("2006-01-02 15:04:05", updated)
		scripts = append(scripts, sc)
	}
	return scripts, rows.Err()
}

// GetVersion returns one snapshot if the user owns the script.
func (s *Store) GetVersion(userID, scriptID, versionID int64) (*Version, error) {
	sc, err := s.GetScript(userID, scriptID)
	if err != nil {
		return nil, err
	}
	if sc == nil {
		return nil, errNotFound
	}
	var v Version
	var created string
	err = s.db.QueryRow(
		`SELECT id, script_id, title, content, created_at
		 FROM script_versions WHERE id = ? AND script_id = ?`,
		versionID, scriptID,
	).Scan(&v.ID, &v.ScriptID, &v.Title, &v.Content, &created)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get version: %w", err)
	}
	v.CreatedAt, _ = time.Parse("2006-01-02 15:04:05", created)
	return &v, nil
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
		`INSERT INTO scripts (user_id, title, logline, byline, contact, word_goal, content)
		 VALUES (?, ?, ?, ?, ?, ?, ?)`,
		userID, title, src.Logline, src.Byline, src.Contact, src.WordGoal, src.Content,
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

// DeleteScript soft-deletes a script the user owns: it is marked deleted_at
// and disappears from the active list, but stays recoverable from the trash
// (Vow #1 — nothing is ever truly lost until the writer purges it).
func (s *Store) DeleteScript(userID, scriptID int64) error {
	_, err := s.db.Exec(
		`UPDATE scripts SET deleted_at = datetime('now') WHERE id = ? AND user_id = ? AND deleted_at IS NULL`,
		scriptID, userID,
	)
	if err != nil {
		return fmt.Errorf("delete script: %w", err)
	}
	return nil
}

// DeleteScripts soft-deletes several scripts at once (bulk delete from the
// list page). Non-owned or already-deleted ids are ignored.
func (s *Store) DeleteScripts(userID int64, scriptIDs []int64) error {
	if len(scriptIDs) == 0 {
		return nil
	}
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(scriptIDs)), ",")
	args := make([]any, 0, len(scriptIDs)+1)
	args = append(args, userID)
	for _, id := range scriptIDs {
		args = append(args, id)
	}
	_, err := s.db.Exec(
		`UPDATE scripts SET deleted_at = datetime('now')
		 WHERE user_id = ? AND id IN (`+placeholders+`) AND deleted_at IS NULL`,
		args...,
	)
	if err != nil {
		return fmt.Errorf("bulk delete scripts: %w", err)
	}
	return nil
}

// ListTrash returns the user's soft-deleted scripts, newest first.
func (s *Store) ListTrash(userID int64) ([]Script, error) {
	rows, err := s.db.Query(
		`SELECT `+scriptCols+`
		 FROM scripts WHERE user_id = ? AND deleted_at IS NOT NULL
		 ORDER BY deleted_at DESC`,
		userID,
	)
	if err != nil {
		return nil, fmt.Errorf("list trash: %w", err)
	}
	defer rows.Close()

	scripts := []Script{}
	for rows.Next() {
		var sc Script
		var created, updated string
		var shareToken sql.NullString
		if err := rows.Scan(&sc.ID, &sc.UserID, &sc.Title, &sc.Logline, &sc.Byline, &sc.Contact, &sc.WordGoal, &shareToken, &sc.Content, &created, &updated); err != nil {
			return nil, fmt.Errorf("scan trash: %w", err)
		}
		sc.ShareToken = shareToken.String
		sc.CreatedAt, _ = time.Parse("2006-01-02 15:04:05", created)
		sc.UpdatedAt, _ = time.Parse("2006-01-02 15:04:05", updated)
		scripts = append(scripts, sc)
	}
	return scripts, rows.Err()
}

// RestoreScripts un-deletes several trashed scripts at once (bulk restore
// from the trash page). Non-owned or non-trashed ids are ignored.
func (s *Store) RestoreScripts(userID int64, scriptIDs []int64) error {
	if len(scriptIDs) == 0 {
		return nil
	}
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(scriptIDs)), ",")
	args := make([]any, 0, len(scriptIDs)+1)
	args = append(args, userID)
	for _, id := range scriptIDs {
		args = append(args, id)
	}
	_, err := s.db.Exec(
		`UPDATE scripts SET deleted_at = NULL
		 WHERE user_id = ? AND id IN (`+placeholders+`) AND deleted_at IS NOT NULL`,
		args...,
	)
	if err != nil {
		return fmt.Errorf("bulk restore scripts: %w", err)
	}
	return nil
}

// RestoreScript un-deletes a trashed script the user owns. Rows affected 0
// means not found/not owned/not in trash.
func (s *Store) RestoreScript(userID, scriptID int64) (int64, error) {
	res, err := s.db.Exec(
		`UPDATE scripts SET deleted_at = NULL WHERE id = ? AND user_id = ? AND deleted_at IS NOT NULL`,
		scriptID, userID,
	)
	if err != nil {
		return 0, fmt.Errorf("restore script: %w", err)
	}
	return res.RowsAffected()
}

// PurgeScript permanently removes a trashed script the user owns. This is
// the one irreversible action in the app — it exists only for the writer's
// explicit "delete forever".
func (s *Store) PurgeScript(userID, scriptID int64) error {
	if _, err := s.db.Exec(
		`DELETE FROM scripts WHERE id = ? AND user_id = ? AND deleted_at IS NOT NULL`,
		scriptID, userID,
	); err != nil {
		return fmt.Errorf("purge script: %w", err)
	}
	return nil
}

// EmptyTrash permanently deletes every trashed script for the user.
func (s *Store) EmptyTrash(userID int64) (int64, error) {
	res, err := s.db.Exec(
		`DELETE FROM scripts WHERE user_id = ? AND deleted_at IS NOT NULL`,
		userID,
	)
	if err != nil {
		return 0, fmt.Errorf("empty trash: %w", err)
	}
	return res.RowsAffected()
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
