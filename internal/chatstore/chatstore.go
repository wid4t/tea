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
	Messages       []byte
	Revision       int64
}

// ErrConflict means the session no longer has the revision supplied to Save.
var ErrConflict = errors.New("chatstore: session revision conflict")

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
	case 3:
	default:
		return fmt.Errorf("unsupported schema version %d", version)
	}
	return tx.Commit()
}

// Save creates a session when Revision is zero, or updates it only if Revision
// matches the stored revision. A successful save advances the revision by one;
// since Session is passed by value, callers must advance their copy or reload it.
// Unchanged data retains its timestamp, but still advances the revision.
// A stale revision or an already existing ID on creation returns ErrConflict.
func (s *Store) Save(session Session) error {
	if session.Revision < 0 || session.Revision == math.MaxInt64 {
		return fmt.Errorf("chatstore: invalid revision %d", session.Revision)
	}
	var result sql.Result
	var err error
	if session.Revision == 0 {
		result, err = s.db.Exec(`INSERT INTO sessions
			(id, provider, agent_session_id, cwd, title, updated_at, messages, revision)
			VALUES (?, ?, ?, ?, ?, MAX(?, COALESCE((SELECT MAX(updated_at) FROM sessions), 0) + 1), ?, 1) ON CONFLICT(id) DO NOTHING`,
			session.ID, session.Provider, session.AgentSessionID, session.Cwd,
			session.Title, session.UpdatedAt, session.Messages)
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

// List returns sessions newest first, including their messages.
func (s *Store) List() ([]Session, error) {
	rows, err := s.db.Query(`SELECT id, provider, agent_session_id, cwd, title, updated_at, messages, revision
		FROM sessions ORDER BY updated_at DESC, id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	sessions := make([]Session, 0)
	for rows.Next() {
		var session Session
		if err := rows.Scan(&session.ID, &session.Provider, &session.AgentSessionID,
			&session.Cwd, &session.Title, &session.UpdatedAt, &session.Messages, &session.Revision); err != nil {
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
	err := s.db.QueryRow(`SELECT id, provider, agent_session_id, cwd, title, updated_at, messages, revision
		FROM sessions WHERE id = ?`, id).Scan(&session.ID, &session.Provider,
		&session.AgentSessionID, &session.Cwd, &session.Title, &session.UpdatedAt, &session.Messages, &session.Revision)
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
func (s *Store) SetActiveSession(workspace, id string) error {
	_, err := s.db.Exec(`INSERT INTO workspace_active_sessions (workspace, session_id) VALUES (?, ?)
		ON CONFLICT(workspace) DO UPDATE SET session_id = excluded.session_id`, workspace, id)
	return err
}

// Close releases the database resources.
func (s *Store) Close() error {
	return s.db.Close()
}
