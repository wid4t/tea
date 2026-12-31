// Package chatstore persists chat sessions in the user's application data directory.
package chatstore

import (
	"database/sql"
	"errors"
	"fmt"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/egoist/mygo"
	_ "modernc.org/sqlite"
)

// Session contains a caller-identified chat session. Messages is opaque data;
// callers must avoid including environment variables or other unwanted secrets.
type Session struct {
	ID             string
	Provider       string
	AgentSessionID string
	Cwd            string
	Title          string
	UpdatedAt      int64
	CreatedAt      int64
	Messages       []byte
	Revision       int64
}

// ErrConflict means the session no longer has the revision supplied to Save or Delete.
var ErrConflict = errors.New("chatstore: session revision conflict")

// ErrAgentShared means another local session references the same agent session ID.
var ErrAgentShared = errors.New("chatstore: agent session is referenced by another session")

// ErrAgentIdentityMissing means the session has no agent session ID.
var ErrAgentIdentityMissing = errors.New("chatstore: agent session identity is missing")

// Store owns a SQLite database. Close it when it is no longer needed.
type Store struct {
	db *sql.DB
}

// Open opens the chat database alongside the application's settings directory.
// On Windows, file privacy also depends on the directory's inherited ACL.
func Open() (*Store, error) {
	base, err := mygo.App.Path(mygo.PathUserData)
	if err != nil {
		return nil, fmt.Errorf("chatstore: application data directory: %w", err)
	}
	if base == "" {
		return nil, fmt.Errorf("chatstore: empty application data directory")
	}
	dir := filepath.Join(base, "chatstore")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("chatstore: create directory: %w", err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return nil, fmt.Errorf("chatstore: secure directory: %w", err)
	}
	path := filepath.Join(dir, "sessions.sqlite")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("chatstore: create database: %w", err)
	}
	if err := f.Chmod(0o600); err != nil {
		f.Close()
		return nil, fmt.Errorf("chatstore: secure database: %w", err)
	}
	if err := f.Close(); err != nil {
		return nil, fmt.Errorf("chatstore: close database file: %w", err)
	}
	path, err = filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("chatstore: database path: %w", err)
	}
	uriPath := filepath.ToSlash(path)
	if runtime.GOOS == "windows" && !strings.HasPrefix(uriPath, "/") {
		uriPath = "/" + uriPath
	}
	u := &url.URL{Scheme: "file", Path: uriPath}
	query := u.Query()
	query.Set("_pragma", "busy_timeout(5000)")
	u.RawQuery = query.Encode()
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return nil, fmt.Errorf("chatstore: open database: %w", err)
	}
	// Apply busy_timeout through the DSN so replacement connections receive it too.
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	err = initialize(db)
	if err != nil {
		db.Close()
		return nil, fmt.Errorf("chatstore: initialize database: %w", err)
	}
	return &Store{db: db}, nil
}

func initialize(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var version int
	if err := tx.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	switch version {
	case 0:
		if _, err := tx.Exec(`CREATE TABLE sessions (
			id TEXT PRIMARY KEY NOT NULL,
			provider TEXT NOT NULL,
			agent_session_id TEXT NOT NULL,
			cwd TEXT NOT NULL,
			title TEXT NOT NULL,
			updated_at INTEGER NOT NULL,
			messages BLOB
		)`); err != nil {
			return err
		}
		if _, err := tx.Exec("PRAGMA user_version = 1"); err != nil {
			return err
		}
		fallthrough
	case 1:
		if _, err := tx.Exec("ALTER TABLE sessions ADD COLUMN revision INTEGER NOT NULL DEFAULT 1"); err != nil {
			return err
		}
		if _, err := tx.Exec("PRAGMA user_version = 2"); err != nil {
			return err
		}
		fallthrough
	case 2:
		// Earlier versions could already create this table outside migrations.
		if _, err := tx.Exec(`CREATE TABLE IF NOT EXISTS workspace_active_sessions (
			workspace TEXT PRIMARY KEY NOT NULL,
			session_id TEXT NOT NULL
		)`); err != nil {
			return err
		}
		if _, err := tx.Exec("PRAGMA user_version = 3"); err != nil {
			return err
		}
		fallthrough
	case 3:
		if _, err := tx.Exec("ALTER TABLE sessions ADD COLUMN created_at INTEGER NOT NULL DEFAULT 0"); err != nil {
			return err
		}
		if _, err := tx.Exec("UPDATE sessions SET created_at = updated_at"); err != nil {
			return err
		}
		if _, err := tx.Exec("PRAGMA user_version = 4"); err != nil {
			return err
		}
		fallthrough
	case 4:
		if _, err := tx.Exec(`CREATE TABLE session_tombstones (
			id TEXT PRIMARY KEY NOT NULL
		)`); err != nil {
			return err
		}
		if _, err := tx.Exec("PRAGMA user_version = 5"); err != nil {
			return err
		}
	case 5:
	default:
		return fmt.Errorf("unsupported schema version %d", version)
	}
	return tx.Commit()
}

// Save creates a session when Revision is zero, or updates it only if Revision
// matches the stored revision. A successful save advances the revision by one;
// since Session is passed by value, callers must advance their copy or reload it.
// Unchanged data retains its timestamp, but still advances the revision.
// A stale revision, existing ID, or deleted ID on creation returns ErrConflict.
func (s *Store) Save(session Session) error {
	if session.Revision < 0 || session.Revision == math.MaxInt64 {
		return fmt.Errorf("chatstore: invalid revision %d", session.Revision)
	}
	var result sql.Result
	var err error
	if session.Revision == 0 {
		result, err = s.db.Exec(`INSERT INTO sessions
			(id, provider, agent_session_id, cwd, title, updated_at, messages, revision, created_at)
			SELECT ?, ?, ?, ?, ?, MAX(?, COALESCE((SELECT MAX(updated_at) FROM sessions), 0) + 1), ?, 1,
				MAX(?, COALESCE((SELECT MAX(updated_at) FROM sessions), 0) + 1)
			WHERE NOT EXISTS (SELECT 1 FROM session_tombstones WHERE id = ?) ON CONFLICT(id) DO NOTHING`,
			session.ID, session.Provider, session.AgentSessionID, session.Cwd,
			session.Title, session.UpdatedAt, session.Messages, session.UpdatedAt, session.ID)
	} else {
		result, err = s.db.Exec(`UPDATE sessions SET
			updated_at = CASE WHEN provider IS NOT ? OR agent_session_id IS NOT ? OR
				cwd IS NOT ? OR title IS NOT ? OR messages IS NOT ?
				THEN MAX(?, COALESCE((SELECT MAX(updated_at) FROM sessions), 0) + 1)
				ELSE updated_at END,
			provider = ?, agent_session_id = ?, cwd = ?, title = ?, messages = ?,
			revision = revision + 1 WHERE id = ? AND revision = ?`,
			session.Provider, session.AgentSessionID, session.Cwd, session.Title,
			session.Messages, session.UpdatedAt, session.Provider, session.AgentSessionID,
			session.Cwd, session.Title, session.Messages, session.ID, session.Revision)
	}
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrConflict
	}
	return nil
}

// Delete removes a session only if its stored revision matches revision. It also
// removes all workspace references and permanently tombstones the ID in the same transaction.
// It returns sql.ErrNoRows if the session is absent, or ErrConflict if stale.
func (s *Store) Delete(id string, revision int64) error {
	if revision <= 0 {
		return fmt.Errorf("chatstore: invalid revision %d", revision)
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if err := deleteSession(tx, id, revision); err != nil {
		return err
	}
	return tx.Commit()
}

// DeleteWithAgent deletes an agent session and its local session only when the
// revision matches and no other local session references the same agent session
// ID, regardless of provider. A missing session returns sql.ErrNoRows, a stale
// revision ErrConflict, an empty agent ID ErrAgentIdentityMissing, and a shared
// agent ID ErrAgentShared. A nil callback is invalid. Callback errors are returned
// unchanged and leave local data intact.
//
// The callback runs while a SQLite write transaction holds the cross-process
// writer lock. Network calls in the callback block other writers and should be
// bounded. The callback must not access this store or wait for another writer.
// Agent-side effects cannot be rolled back if local deletion or commit fails.
func (s *Store) DeleteWithAgent(id string, revision int64, deleteAgent func(Session) error) error {
	if revision <= 0 {
		return fmt.Errorf("chatstore: invalid revision %d", revision)
	}
	if deleteAgent == nil {
		return errors.New("chatstore: nil agent delete callback")
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	// A write statement acquires SQLite's writer lock before any preflight reads.
	if _, err := tx.Exec("UPDATE sessions SET revision = revision WHERE 0"); err != nil {
		return err
	}
	var session Session
	err = tx.QueryRow(`SELECT id, provider, agent_session_id, cwd, title, updated_at, messages, revision, created_at
		FROM sessions WHERE id = ?`, id).Scan(&session.ID, &session.Provider,
		&session.AgentSessionID, &session.Cwd, &session.Title, &session.UpdatedAt,
		&session.Messages, &session.Revision, &session.CreatedAt)
	if err != nil {
		return err
	}
	if session.Revision != revision {
		return ErrConflict
	}
	if session.AgentSessionID == "" {
		return ErrAgentIdentityMissing
	}
	var shared bool
	if err := tx.QueryRow(`SELECT EXISTS (SELECT 1 FROM sessions WHERE agent_session_id = ? AND id != ?)`,
		session.AgentSessionID, id).Scan(&shared); err != nil {
		return err
	}
	if shared {
		return ErrAgentShared
	}
	if err := deleteAgent(session); err != nil {
		return err
	}
	if err := deleteSession(tx, id, revision); err != nil {
		return err
	}
	return tx.Commit()
}

func deleteSession(tx *sql.Tx, id string, revision int64) error {
	result, err := tx.Exec("DELETE FROM sessions WHERE id = ? AND revision = ?", id, revision)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		var exists int
		err := tx.QueryRow("SELECT 1 FROM sessions WHERE id = ?", id).Scan(&exists)
		if err != nil {
			return err
		}
		return ErrConflict
	}
	if _, err := tx.Exec("INSERT INTO session_tombstones (id) VALUES (?)", id); err != nil {
		return err
	}
	if _, err := tx.Exec("DELETE FROM workspace_active_sessions WHERE session_id = ?", id); err != nil {
		return err
	}
	return nil
}

// List returns sessions by creation time, newest first, including their messages.
// Sessions with equal creation times are ordered by ID.
func (s *Store) List() ([]Session, error) {
	rows, err := s.db.Query(`SELECT id, provider, agent_session_id, cwd, title, updated_at, messages, revision, created_at
		FROM sessions ORDER BY created_at DESC, id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	sessions := make([]Session, 0)
	for rows.Next() {
		var session Session
		if err := rows.Scan(&session.ID, &session.Provider, &session.AgentSessionID,
			&session.Cwd, &session.Title, &session.UpdatedAt, &session.Messages, &session.Revision, &session.CreatedAt); err != nil {
			return nil, err
		}
		sessions = append(sessions, session)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return sessions, nil
}

// Get returns a session including its messages, or sql.ErrNoRows if absent.
func (s *Store) Get(id string) (Session, error) {
	var session Session
	err := s.db.QueryRow(`SELECT id, provider, agent_session_id, cwd, title, updated_at, messages, revision, created_at
		FROM sessions WHERE id = ?`, id).Scan(&session.ID, &session.Provider,
		&session.AgentSessionID, &session.Cwd, &session.Title, &session.UpdatedAt, &session.Messages, &session.Revision, &session.CreatedAt)
	return session, err
}

// ActiveSession returns the last selected session ID for a workspace, or an empty ID if none was recorded.
// The caller must check whether the referenced session still exists.
func (s *Store) ActiveSession(workspace string) (string, error) {
	var id string
	err := s.db.QueryRow(`SELECT session_id FROM workspace_active_sessions WHERE workspace = ?`, workspace).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return id, err
}

// SetActiveSession records a workspace selection without changing session data or order.
// It returns sql.ErrNoRows if the session does not exist.
func (s *Store) SetActiveSession(workspace, id string) error {
	result, err := s.db.Exec(`INSERT INTO workspace_active_sessions (workspace, session_id)
		SELECT ?, id FROM sessions WHERE id = ?
		ON CONFLICT(workspace) DO UPDATE SET session_id = excluded.session_id`, workspace, id)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// Close releases the database resources.
func (s *Store) Close() error {
	return s.db.Close()
}
