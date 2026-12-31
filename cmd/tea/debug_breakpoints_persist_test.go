package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"tea/internal/breakpointstore"
)

func TestBreakpointPersistence(t *testing.T) {
	root := t.TempDir()
	dbDir := t.TempDir()
	path := filepath.Join(root, "main.go")
	open := func() *breakpointstore.Store {
		t.Helper()
		s, err := breakpointstore.OpenDir(dbDir)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	a := &app{}
	a.loadBreakpointsFromStore(root, open())
	defer a.ReleaseBreakpoints()
	debugBreakpoints.Lock()
	state := breakpointStateLocked(a)
	state.points = map[breakpointLocation]bool{{path: path, line: 12}: false}
	state.disabled = true
	debugBreakpoints.Unlock()
	a.persistBreakpoints()
	b := &app{}
	b.loadBreakpointsFromStore(root, open())
	defer b.ReleaseBreakpoints()
	got := b.Breakpoints()
	if !got.Disabled || len(got.Breakpoints) != 1 || got.Breakpoints[0].Path != path || got.Breakpoints[0].Line != 12 || got.Breakpoints[0].Enabled {
		t.Fatalf("restored breakpoints = %+v", got)
	}
}

func TestBreakpointMigrationPreservesLegacyFile(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, ".tea")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, breakpointFile)
	original, err := json.Marshal(savedBreakpoints{Version: 1, Disabled: true, Breakpoints: []Breakpoint{{Path: filepath.Join(root, "main.go"), Line: 3, Enabled: true}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, original, 0644); err != nil {
		t.Fatal(err)
	}
	store, err := breakpointstore.OpenDir(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a := &app{}
	a.loadBreakpointsFromStore(root, store)
	defer a.ReleaseBreakpoints()
	got := a.Breakpoints()
	if !got.Disabled || len(got.Breakpoints) != 1 || got.Breakpoints[0].Line != 3 || !got.Breakpoints[0].Enabled {
		t.Fatalf("imported = %+v", got)
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != string(original) {
		t.Fatalf("legacy file changed: %q, %v", data, err)
	}
}

func TestBreakpointMigrationDoesNotOverwriteInvalidFile(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, ".tea")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, breakpointFile)
	if err := os.WriteFile(path, []byte("invalid"), 0644); err != nil {
		t.Fatal(err)
	}
	store, err := breakpointstore.OpenDir(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a := &app{}
	a.loadBreakpointsFromStore(root, store)
	defer a.ReleaseBreakpoints()
	a.persistBreakpoints()
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "invalid" {
		t.Fatalf("invalid file was changed: %q, %v", data, err)
	}
	_, exists, err := store.Load(breakpointWorkspaceKey(root))
	if err != nil || exists {
		t.Fatalf("invalid migration created workspace: %v, %v", exists, err)
	}
}
