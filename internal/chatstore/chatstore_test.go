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

func TestSavePreservesOrderUntilDataChanges(t *testing.T) {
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
	if err != nil || len(list) != 2 || list[0].ID != "newer" || list[1].UpdatedAt != 10 || list[1].Revision != 2 {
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
	if err != nil || len(list) != 2 || list[0].ID != "older" || list[0].UpdatedAt <= 20 || list[0].Revision != 3 {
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
	if err != nil || got.Revision != 1 || got.Title != "title" || string(got.Messages) != "\x01\x02" {
		t.Fatalf("migrated session: %+v, %v", got, err)
	}
	var version int
	if err := db.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != 3 {
		t.Fatalf("schema version %d: %v", version, err)
	}
	if err := s.Save(got); err != nil {
		t.Fatalf("save migrated session: %v", err)
	}
}
