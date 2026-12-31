package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestBreakpointPersistence(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "main.go")
	a := &app{}
	a.loadBreakpoints(root)
	defer a.ReleaseBreakpoints()
	debugBreakpoints.Lock()
	state := breakpointStateLocked(a)
	state.points = map[breakpointLocation]bool{{path: path, line: 12}: false}
	state.disabled = true
	debugBreakpoints.Unlock()
	a.persistBreakpoints()

	b := &app{}
	b.loadBreakpoints(root)
	defer b.ReleaseBreakpoints()
	got := b.Breakpoints()
	if !got.Disabled || len(got.Breakpoints) != 1 || got.Breakpoints[0].Path != path || got.Breakpoints[0].Line != 12 || got.Breakpoints[0].Enabled {
		t.Fatalf("restored breakpoints = %+v", got)
	}
}

func TestBreakpointPersistenceDoesNotOverwriteInvalidFile(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, ".tea")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, breakpointFile)
	if err := os.WriteFile(path, []byte("invalid"), 0644); err != nil {
		t.Fatal(err)
	}
	a := &app{}
	a.loadBreakpoints(root)
	defer a.ReleaseBreakpoints()
	a.persistBreakpoints()
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "invalid" {
		t.Fatalf("invalid file was changed: %q, %v", data, err)
	}
}
