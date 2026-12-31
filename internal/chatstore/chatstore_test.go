package chatstore

import (
	"database/sql"
	"errors"
	"path/filepath"
	"sync"
	"testing"
)

func TestRevisionConflictsAcrossStores(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sessions.sqlite")
	open := func() *Store {
		t.Helper()
		db, err := sql.Open("sqlite", path+"?_pragma=busy_timeout%285000%29")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { db.Close() })
		if err := initialize(db); err != nil {
			t.Fatal(err)
		}
		return &Store{db: db}
	}
	a, b := open(), open()
	initial := Session{ID: "one", Title: "original", Messages: []byte("original")}
	if err := a.Save(initial); err != nil {
		t.Fatal(err)
	}
	if err := b.Save(initial); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate create: got %v, want ErrConflict", err)
	}
	first, err := a.Get(initial.ID)
	if err != nil {
		t.Fatal(err)
	}
	second, err := b.Get(initial.ID)
	if err != nil {
		t.Fatal(err)
	}
	if first.Revision != 1 || second.Revision != 1 {
		t.Fatalf("initial revisions: %d, %d", first.Revision, second.Revision)
	}
	first.Title, second.Title = "first", "second"
	start := make(chan struct{})
	results := make(chan error, 2)
	var wg sync.WaitGroup
	for _, save := range []func() error{
		func() error { return a.Save(first) },
		func() error { return b.Save(second) },
	} {
		wg.Add(1)
		go func(save func() error) {
			defer wg.Done()
			<-start
			results <- save()
		}(save)
	}
	close(start)
	wg.Wait()
	close(results)
	var successes, conflicts int
	for err := range results {
		switch {
		case err == nil:
			successes++
		case errors.Is(err, ErrConflict):
			conflicts++
		default:
			t.Fatalf("save: %v", err)
		}
	}
	if successes != 1 || conflicts != 1 {
		t.Fatalf("successes %d, conflicts %d", successes, conflicts)
	}
	got, err := a.Get(initial.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Revision != 2 || (got.Title != "first" && got.Title != "second") {
		t.Fatalf("stored session: %+v", got)
	}
	list, err := b.List()
	if err != nil || len(list) != 1 || list[0].Revision != 2 || string(list[0].Messages) != "original" {
		t.Fatalf("list: %+v, %v", list, err)
	}
	got.Title = "next"
	if err := b.Save(got); err != nil {
		t.Fatalf("save after reload: %v", err)
	}
	got, err = a.Get(initial.ID)
	if err != nil || got.Revision != 3 || got.Title != "next" {
		t.Fatalf("after reload: %+v, %v", got, err)
	}
	if err := a.Save(Session{ID: "missing", Revision: 1}); !errors.Is(err, ErrConflict) {
		t.Fatalf("missing update: got %v, want ErrConflict", err)
	}
}

func TestDeleteSession(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sessions.sqlite")
	open := func() *Store {
		t.Helper()
		db, err := sql.Open("sqlite", path+"?_pragma=busy_timeout%285000%29")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { db.Close() })
		if err := initialize(db); err != nil {
			t.Fatal(err)
		}
		return &Store{db: db}
	}
	a, b := open(), open()
	for _, id := range []string{"one", "other"} {
		if err := a.Save(Session{ID: id}); err != nil {
			t.Fatal(err)
		}
	}
	for workspace, id := range map[string]string{"a": "one", "b": "one", "c": "other"} {
		if err := a.SetActiveSession(workspace, id); err != nil {
			t.Fatal(err)
		}
	}
	updated, err := b.Get("one")
	if err != nil {
		t.Fatal(err)
	}
	updated.Title = "updated"
	if err := b.Save(updated); err != nil {
		t.Fatal(err)
	}
	if err := a.Delete("one", 1); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale delete: got %v, want ErrConflict", err)
	}
	got, err := a.Get("one")
	if err != nil || got.Title != "updated" || got.Revision != 2 {
		t.Fatalf("updated session: %+v, %v", got, err)
	}
	for _, workspace := range []string{"a", "b"} {
		id, err := a.ActiveSession(workspace)
		if err != nil || id != "one" {
			t.Fatalf("active session %s after conflict: %q, %v", workspace, id, err)
		}
	}
	if err := a.Delete("one", 2); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Get("one"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("deleted session: %v", err)
	}
	for workspace, want := range map[string]string{"a": "", "b": "", "c": "other"} {
		id, err := a.ActiveSession(workspace)
		if err != nil || id != want {
			t.Fatalf("active session %s: got %q, %v; want %q", workspace, id, err, want)
		}
	}
	if _, err := a.Get("other"); err != nil {
		t.Fatalf("other session: %v", err)
	}
	if err := a.Delete("one", 2); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("missing delete: got %v, want sql.ErrNoRows", err)
	}
	if err := b.Save(Session{ID: "one"}); !errors.Is(err, ErrConflict) {
		t.Fatalf("recreate deleted session: %v", err)
	}
	if err := b.Save(updated); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale update after delete: %v", err)
	}
	if err := b.SetActiveSession("c", "one"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("select deleted session: %v", err)
	}
	if id, err := b.ActiveSession("c"); err != nil || id != "other" {
		t.Fatalf("selection changed after missing session: %q, %v", id, err)
	}
	if err := b.SetActiveSession("new", "missing"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("select missing session: %v", err)
	}
	if err := a.Delete("other", 0); err == nil {
		t.Fatal("zero revision accepted")
	}
	if err := a.Delete("other", -1); err == nil {
		t.Fatal("negative revision accepted")
	}
}

func TestDeleteRollsBackOnReferenceError(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := initialize(db); err != nil {
		t.Fatal(err)
	}
	s := &Store{db: db}
	if err := s.Save(Session{ID: "one"}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetActiveSession("workspace", "one"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TRIGGER prevent_reference_delete BEFORE DELETE ON workspace_active_sessions
		BEGIN SELECT RAISE(ABORT, 'reference delete failed'); END`); err != nil {
		t.Fatal(err)
	}
	if err := s.Delete("one", 1); err == nil {
		t.Fatal("delete succeeded despite reference error")
	}
	if _, err := s.Get("one"); err != nil {
		t.Fatalf("session not restored: %v", err)
	}
	var tombstones int
	if err := db.QueryRow("SELECT COUNT(*) FROM session_tombstones WHERE id = ?", "one").Scan(&tombstones); err != nil || tombstones != 0 {
		t.Fatalf("tombstone after rollback: %d, %v", tombstones, err)
	}
	id, err := s.ActiveSession("workspace")
	if err != nil || id != "one" {
		t.Fatalf("active session: %q, %v", id, err)
	}
}

func TestDeleteWithAgentPreflightAndRollback(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := initialize(db); err != nil {
		t.Fatal(err)
	}
	s := &Store{db: db}
	for _, session := range []Session{
		{ID: "target", Provider: "one", AgentSessionID: "agent"},
		{ID: "shared", Provider: "alias", AgentSessionID: "agent"},
		{ID: "no-agent"},
	} {
		if err := s.Save(session); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.SetActiveSession("workspace", "target"); err != nil {
		t.Fatal(err)
	}
	called := false
	callback := func(Session) error { called = true; return nil }
	for _, tc := range []struct {
		id       string
		revision int64
		want     error
	}{
		{"missing", 1, sql.ErrNoRows},
		{"target", 2, ErrConflict},
		{"no-agent", 1, ErrAgentIdentityMissing},
		{"target", 1, ErrAgentShared},
	} {
		if err := s.DeleteWithAgent(tc.id, tc.revision, callback); !errors.Is(err, tc.want) {
			t.Fatalf("delete %s revision %d: got %v, want %v", tc.id, tc.revision, err, tc.want)
		}
	}
	if called {
		t.Fatal("callback called despite failed preflight")
	}
	if err := s.DeleteWithAgent("target", 1, nil); err == nil {
		t.Fatal("nil callback accepted")
	}
	if err := s.DeleteWithAgent("target", 0, callback); err == nil {
		t.Fatal("invalid revision accepted")
	}
	if err := s.Delete("shared", 1); err != nil {
		t.Fatal(err)
	}
	callbackErr := errors.New("agent failure")
	if err := s.DeleteWithAgent("target", 1, func(got Session) error {
		if got.ID != "target" || got.Provider != "one" || got.AgentSessionID != "agent" || got.Revision != 1 {
			t.Fatalf("callback session: %+v", got)
		}
		return callbackErr
	}); !errors.Is(err, callbackErr) {
		t.Fatalf("callback error: %v", err)
	}
	if _, err := s.Get("target"); err != nil {
		t.Fatalf("session after callback failure: %v", err)
	}
	if id, err := s.ActiveSession("workspace"); err != nil || id != "target" {
		t.Fatalf("reference after callback failure: %q, %v", id, err)
	}
	var count int
	if err := db.QueryRow("SELECT COUNT(*) FROM session_tombstones WHERE id = 'target'").Scan(&count); err != nil || count != 0 {
		t.Fatalf("tombstone after callback failure: %d, %v", count, err)
	}
	if err := s.DeleteWithAgent("target", 1, callback); err != nil || !called {
		t.Fatalf("delete: %v, callback called: %v", err, called)
	}
	if _, err := s.Get("target"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("session after delete: %v", err)
	}
	if id, err := s.ActiveSession("workspace"); err != nil || id != "" {
		t.Fatalf("reference after delete: %q, %v", id, err)
	}
	if err := s.Save(Session{ID: "target"}); !errors.Is(err, ErrConflict) {
		t.Fatalf("recreate after delete: %v", err)
	}
}

func TestDeleteWithAgentLocalFailure(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := initialize(db); err != nil {
		t.Fatal(err)
	}
	s := &Store{db: db}
	if err := s.Save(Session{ID: "target", AgentSessionID: "agent"}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TRIGGER prevent_tombstone BEFORE INSERT ON session_tombstones
		BEGIN SELECT RAISE(ABORT, 'tombstone failed'); END`); err != nil {
		t.Fatal(err)
	}
	called := false
	if err := s.DeleteWithAgent("target", 1, func(Session) error { called = true; return nil }); err == nil || !called {
		t.Fatalf("delete error: %v, callback called: %v", err, called)
	}
	if _, err := s.Get("target"); err != nil {
		t.Fatalf("session not restored after local failure: %v", err)
	}
}

func TestDeleteWithAgentLocksOtherWriters(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sessions.sqlite")
	open := func() *Store {
		t.Helper()
		db, err := sql.Open("sqlite", path+"?_pragma=busy_timeout%2850%29")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { db.Close() })
		if err := initialize(db); err != nil {
			t.Fatal(err)
		}
		return &Store{db: db}
	}
	a, b := open(), open()
	if err := a.Save(Session{ID: "target", AgentSessionID: "agent"}); err != nil {
		t.Fatal(err)
	}
	if err := a.DeleteWithAgent("target", 1, func(Session) error {
		if err := b.Save(Session{ID: "other", AgentSessionID: "agent"}); err == nil {
			t.Fatal("concurrent writer succeeded during callback")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := b.Save(Session{ID: "other", AgentSessionID: "agent"}); err != nil {
		t.Fatalf("writer after transaction: %v", err)
	}
}

func TestDeleteConcurrentSelection(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sessions.sqlite")
	open := func() *Store {
		t.Helper()
		db, err := sql.Open("sqlite", path+"?_pragma=busy_timeout%285000%29")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { db.Close() })
		if err := initialize(db); err != nil {
			t.Fatal(err)
		}
		return &Store{db: db}
	}
	a, b := open(), open()
	if err := a.Save(Session{ID: "one"}); err != nil {
		t.Fatal(err)
	}
	start := make(chan struct{})
	selection := make(chan error, 1)
	go func() {
		<-start
		selection <- b.SetActiveSession("workspace", "one")
	}()
	close(start)
	if err := a.Delete("one", 1); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if err := <-selection; err != nil && !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("concurrent selection: %v", err)
	}
	if id, err := a.ActiveSession("workspace"); err != nil || id != "" {
		t.Fatalf("selection after delete: %q, %v", id, err)
	}
}

func TestMigrateVersion4Tombstones(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	_, err = db.Exec(`CREATE TABLE sessions (
		id TEXT PRIMARY KEY NOT NULL, provider TEXT NOT NULL, agent_session_id TEXT NOT NULL,
		cwd TEXT NOT NULL, title TEXT NOT NULL, updated_at INTEGER NOT NULL, messages BLOB,
		revision INTEGER NOT NULL DEFAULT 1, created_at INTEGER NOT NULL DEFAULT 0
	);
	CREATE TABLE workspace_active_sessions (workspace TEXT PRIMARY KEY NOT NULL, session_id TEXT NOT NULL);
	INSERT INTO sessions VALUES ('existing', '', '', '', 'title', 1, NULL, 1, 1);
	INSERT INTO workspace_active_sessions VALUES ('workspace', 'existing');
	PRAGMA user_version = 4`)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := initialize(db); err != nil {
			t.Fatalf("initialize: %v", err)
		}
	}
	s := &Store{db: db}
	if got, err := s.Get("existing"); err != nil || got.Title != "title" {
		t.Fatalf("migrated session: %+v, %v", got, err)
	}
	if id, err := s.ActiveSession("workspace"); err != nil || id != "existing" {
		t.Fatalf("migrated selection: %q, %v", id, err)
	}
	if err := s.Delete("existing", 1); err != nil {
		t.Fatal(err)
	}
	if err := initialize(db); err != nil {
		t.Fatal(err)
	}
	if err := s.Save(Session{ID: "existing"}); !errors.Is(err, ErrConflict) {
		t.Fatalf("tombstone after reopen: %v", err)
	}
}

func TestSavePreservesCreationOrder(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := initialize(db); err != nil {
		t.Fatal(err)
	}
	s := &Store{db: db}
	older := Session{ID: "older", UpdatedAt: 10, Messages: []byte("same")}
	newer := Session{ID: "newer", UpdatedAt: 20, Messages: []byte("newer")}
	for _, session := range []Session{older, newer} {
		if err := s.Save(session); err != nil {
			t.Fatal(err)
		}
	}
	older.Revision, older.UpdatedAt = 1, 30
	if err := s.Save(older); err != nil {
		t.Fatal(err)
	}
	list, err := s.List()
	if err != nil || len(list) != 2 || list[0].ID != "newer" || list[1].UpdatedAt != 10 || list[1].CreatedAt != 10 || list[1].Revision != 2 {
		t.Fatalf("no-op save: %+v, %v", list, err)
	}
	if err := s.Save(older); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale no-op: %v", err)
	}
	older.Revision, older.UpdatedAt, older.Messages = 2, 10, []byte("changed")
	if err := s.Save(older); err != nil {
		t.Fatal(err)
	}
	list, err = s.List()
	if err != nil || len(list) != 2 || list[0].ID != "newer" || list[1].ID != "older" || list[1].UpdatedAt <= 20 || list[1].CreatedAt != 10 || list[1].Revision != 3 {
		t.Fatalf("changed save: %+v, %v", list, err)
	}
}

func TestMigrateRevision(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	_, err = db.Exec(`CREATE TABLE sessions (
		id TEXT PRIMARY KEY NOT NULL, provider TEXT NOT NULL,
		agent_session_id TEXT NOT NULL, cwd TEXT NOT NULL, title TEXT NOT NULL,
		updated_at INTEGER NOT NULL, messages BLOB
	);
	INSERT INTO sessions VALUES ('old', 'provider', 'agent', 'cwd', 'title', 7, X'0102');
	PRAGMA user_version = 1`)
	if err != nil {
		t.Fatal(err)
	}
	if err := initialize(db); err != nil {
		t.Fatal(err)
	}
	s := &Store{db: db}
	got, err := s.Get("old")
	if err != nil || got.Revision != 1 || got.CreatedAt != 7 || got.UpdatedAt != 7 || got.Title != "title" || string(got.Messages) != "\x01\x02" {
		t.Fatalf("migrated session: %+v, %v", got, err)
	}
	var version int
	if err := db.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != 5 {
		t.Fatalf("schema version %d: %v", version, err)
	}
	if err := s.Save(got); err != nil {
		t.Fatalf("save migrated session: %v", err)
	}
}

func TestMigrateCreationOrder(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	_, err = db.Exec(`CREATE TABLE sessions (
		id TEXT PRIMARY KEY NOT NULL, provider TEXT NOT NULL,
		agent_session_id TEXT NOT NULL, cwd TEXT NOT NULL, title TEXT NOT NULL,
		updated_at INTEGER NOT NULL, messages BLOB, revision INTEGER NOT NULL DEFAULT 1
	);
	CREATE TABLE workspace_active_sessions (workspace TEXT PRIMARY KEY NOT NULL, session_id TEXT NOT NULL);
	INSERT INTO workspace_active_sessions VALUES ('workspace', 'z');
	INSERT INTO sessions VALUES ('z', '', '', '', '', 20, X'01', 5);
	INSERT INTO sessions VALUES ('a', '', '', '', '', 20, X'02', 2);
	INSERT INTO sessions VALUES ('old', '', '', '', '', 10, NULL, 3);
	PRAGMA user_version = 3`)
	if err != nil {
		t.Fatal(err)
	}
	if err := initialize(db); err != nil {
		t.Fatal(err)
	}
	if err := initialize(db); err != nil {
		t.Fatalf("reinitialize: %v", err)
	}
	s := &Store{db: db}
	list, err := s.List()
	if err != nil || len(list) != 3 {
		t.Fatalf("list: %+v, %v", list, err)
	}
	if list[0].ID != "a" || list[1].ID != "z" || list[2].ID != "old" ||
		list[0].CreatedAt != 20 || list[1].UpdatedAt != 20 || list[1].CreatedAt != 20 ||
		list[1].Revision != 5 || string(list[1].Messages) != "\x01" || list[2].CreatedAt != 10 {
		t.Fatalf("migrated sessions: %+v", list)
	}
	id, err := s.ActiveSession("workspace")
	if err != nil || id != "z" {
		t.Fatalf("active session: %q, %v", id, err)
	}
	old := list[2]
	old.Title = "changed"
	old.UpdatedAt = 30
	if err := s.Save(old); err != nil {
		t.Fatal(err)
	}
	if err := initialize(db); err != nil {
		t.Fatalf("reinitialize after update: %v", err)
	}
	old, err = s.Get("old")
	if err != nil || old.CreatedAt != 10 || old.UpdatedAt != 30 || old.Revision != 4 {
		t.Fatalf("updated migrated session: %+v, %v", old, err)
	}
	if err := s.Save(Session{ID: "new", UpdatedAt: 5}); err != nil {
		t.Fatal(err)
	}
	list, err = s.List()
	if err != nil || len(list) != 4 || list[0].ID != "new" || list[0].CreatedAt != 31 || list[0].UpdatedAt != 31 || list[3].ID != "old" {
		t.Fatalf("list after create: %+v, %v", list, err)
	}
}
