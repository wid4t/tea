// Package breakpointstore persists per-workspace debugger state in SQLite.
package breakpointstore

import (
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/egoist/mygo"
	_ "modernc.org/sqlite"
)

var ErrConflict = errors.New("breakpoints changed in another window; reopen the project to reload them")

type Breakpoint struct {
	Path    string
	Line    int
	Enabled bool
}

type Snapshot struct {
	Disabled    bool
	Breakpoints []Breakpoint
	Revision    int64
}

type Store struct{ db *sql.DB }

func Open() (*Store, error) {
	base, err := mygo.App.Path(mygo.PathUserData)
	if err != nil {
		return nil, err
	}
	if base == "" {
		return nil, errors.New("empty application data directory")
	}
	return OpenDir(filepath.Join(base, "debugger"))
}

// OpenDir opens a store in dir; it is also useful for isolated tests.
func OpenDir(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	path, err := filepath.Abs(filepath.Join(dir, "breakpoints.sqlite"))
	if err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err = f.Close(); err != nil {
		return nil, err
	}
	uriPath := filepath.ToSlash(path)
	if runtime.GOOS == "windows" && !strings.HasPrefix(uriPath, "/") {
		uriPath = "/" + uriPath
	}
	u := &url.URL{Scheme: "file", Path: uriPath}
	q := u.Query()
	q.Set("_pragma", "busy_timeout(5000)")
	u.RawQuery = q.Encode()
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err = db.Exec(`CREATE TABLE IF NOT EXISTS workspaces (
		root TEXT PRIMARY KEY, disabled INTEGER NOT NULL, revision INTEGER NOT NULL
	); CREATE TABLE IF NOT EXISTS breakpoints (
		root TEXT NOT NULL, path TEXT NOT NULL, line INTEGER NOT NULL CHECK(line > 0), enabled INTEGER NOT NULL,
		PRIMARY KEY(root, path, line)
	)`); err != nil {
		db.Close()
		return nil, err
	}
	return &Store{db: db}, nil
}

func (s *Store) Close() error { return s.db.Close() }

// Load returns exists=false only if the workspace has never been imported or saved.
func (s *Store) Load(root string) (Snapshot, bool, error) {
	var result Snapshot
	tx, err := s.db.Begin()
	if err != nil {
		return result, false, err
	}
	defer tx.Rollback()
	err = tx.QueryRow("SELECT disabled, revision FROM workspaces WHERE root = ?", root).Scan(&result.Disabled, &result.Revision)
	if errors.Is(err, sql.ErrNoRows) {
		return result, false, nil
	}
	if err != nil {
		return result, false, err
	}
	rows, err := tx.Query("SELECT path, line, enabled FROM breakpoints WHERE root = ? ORDER BY path, line", root)
	if err != nil {
		return result, false, err
	}
	for rows.Next() {
		var bp Breakpoint
		if err = rows.Scan(&bp.Path, &bp.Line, &bp.Enabled); err != nil {
			rows.Close()
			return result, false, err
		}
		result.Breakpoints = append(result.Breakpoints, bp)
	}
	if err = rows.Err(); err != nil {
		rows.Close()
		return result, false, err
	}
	if err = rows.Close(); err != nil {
		return result, false, err
	}
	if err = tx.Commit(); err != nil {
		return result, false, err
	}
	return result, true, nil
}

// Save replaces a workspace snapshot atomically, provided its revision matches.
// A revision of zero creates a workspace only when it does not already exist.
func (s *Store) Save(root string, snapshot Snapshot) (int64, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var affected int64
	if snapshot.Revision == 0 {
		result, e := tx.Exec("INSERT OR IGNORE INTO workspaces(root, disabled, revision) VALUES(?, ?, 1)", root, snapshot.Disabled)
		if e != nil {
			return 0, e
		}
		affected, err = result.RowsAffected()
	} else {
		result, e := tx.Exec("UPDATE workspaces SET disabled = ?, revision = revision + 1 WHERE root = ? AND revision = ?", snapshot.Disabled, root, snapshot.Revision)
		if e != nil {
			return 0, e
		}
		affected, err = result.RowsAffected()
	}
	if err != nil {
		return 0, err
	}
	if affected != 1 {
		return 0, ErrConflict
	}
	if _, err = tx.Exec("DELETE FROM breakpoints WHERE root = ?", root); err != nil {
		return 0, err
	}
	for _, bp := range snapshot.Breakpoints {
		if bp.Path == "" || bp.Line < 1 {
			return 0, fmt.Errorf("invalid breakpoint %q:%d", bp.Path, bp.Line)
		}
		if _, err = tx.Exec("INSERT INTO breakpoints(root, path, line, enabled) VALUES(?, ?, ?, ?)", root, bp.Path, bp.Line, bp.Enabled); err != nil {
			return 0, err
		}
	}
	if err = tx.Commit(); err != nil {
		return 0, err
	}
	return snapshot.Revision + 1, nil
}
