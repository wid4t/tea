package breakpointstore

import (
	"errors"
	"testing"
)

func TestSaveDetectsConcurrentChanges(t *testing.T) {
	dir := t.TempDir()
	a, err := OpenDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	b, err := OpenDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	original := Snapshot{Breakpoints: []Breakpoint{{Path: "main.go", Line: 4, Enabled: true}}}
	revision, err := a.Save("root", original)
	if err != nil {
		t.Fatal(err)
	}
	old, exists, err := b.Load("root")
	if err != nil || !exists {
		t.Fatalf("load: %v, %v", exists, err)
	}
	original.Revision = revision
	original.Disabled = true
	if _, err := a.Save("root", original); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Save("root", old); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale save: %v", err)
	}
	got, _, err := b.Load("root")
	if err != nil || !got.Disabled || len(got.Breakpoints) != 1 {
		t.Fatalf("latest: %+v, %v", got, err)
	}
}
