package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestWorkspaceFileRelativePathsRoundTrip(t *testing.T) {
	base := t.TempDir()
	workspaceDir := filepath.Join(base, "workspaces")
	roots := []string{filepath.Join(base, "first"), filepath.Join(base, "second")}
	for _, dir := range append([]string{workspaceDir}, roots...) {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	path := filepath.Join(workspaceDir, "project.tea-workspace")
	if err := writeWorkspace(path, roots); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var file workspaceFile
	if err := json.Unmarshal(data, &file); err != nil {
		t.Fatal(err)
	}
	want := workspaceFile{Version: 1, Folders: []workspaceFolder{
		{Path: filepath.Join("..", "first")},
		{Path: filepath.Join("..", "second")},
	}}
	if !reflect.DeepEqual(file, want) {
		t.Fatalf("JSON = %#v, want %#v", file, want)
	}
	got, err := readWorkspace(path)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, roots) {
		t.Fatalf("roots = %q, want %q", got, roots)
	}
	legacyPath := filepath.Join(workspaceDir, "project.mayoi-workspace")
	if err := os.WriteFile(legacyPath, data, 0o644); err != nil {
		t.Fatal(err)
	}
	got, err = readWorkspace(legacyPath)
	if err != nil || !reflect.DeepEqual(got, roots) {
		t.Fatalf("legacy roots = %q, err = %v; want %q", got, err, roots)
	}
}

func TestReadWorkspaceRejectsInvalidFolders(t *testing.T) {
	base := t.TempDir()
	for _, dir := range []string{"parent", filepath.Join("parent", "child")} {
		if err := os.MkdirAll(filepath.Join(base, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(base, "file"), []byte("file"), 0o644); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name string
		body string
	}{
		{"bad JSON", `{`},
		{"unknown field", `{"version":1,"folders":[{"path":"parent","extra":true}]}`},
		{"multiple objects", `{"version":1,"folders":[{"path":"parent"}]} {}`},
		{"unsupported version", `{"version":2,"folders":[{"path":"parent"}]}`},
		{"empty folders", `{"version":1,"folders":[]}`},
		{"empty path", `{"version":1,"folders":[{"path":""}]}`},
		{"missing folder", `{"version":1,"folders":[{"path":"missing"}]}`},
		{"regular file", `{"version":1,"folders":[{"path":"file"}]}`},
		{"duplicate", `{"version":1,"folders":[{"path":"parent"},{"path":"parent/."}]}`},
		{"nested", `{"version":1,"folders":[{"path":"parent"},{"path":"parent/child"}]}`},
		{"nested reversed", `{"version":1,"folders":[{"path":"parent/child"},{"path":"parent"}]}`},
	}
	path := filepath.Join(base, "invalid.tea-workspace")
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.WriteFile(path, []byte(tc.body), 0o644); err != nil {
				t.Fatal(err)
			}
			if roots, err := readWorkspace(path); err == nil {
				t.Fatalf("readWorkspace accepted invalid input: %q", roots)
			}
		})
	}
}

func TestOpenWorkspaceSameRootReplacesAdditionalRoots(t *testing.T) {
	hs := newHarness(t, false)
	a := hs.a
	a.settings.AutoSave = false
	a.openFile(hs.path("README.md"), true)
	hs.settle()
	hs.tt.Type("changed ")
	hs.settle()
	doc := a.activeEditor()
	if !doc.dirty() {
		t.Fatal("document is not dirty")
	}
	oldRoot, newRoot := t.TempDir(), t.TempDir()
	a.openWorkspaceRoots([]string{hs.root, oldRoot})
	a.openWorkspaceRoots([]string{hs.root, newRoot})
	hs.settle()
	if a.root != hs.root || !reflect.DeepEqual(a.window.AdditionalRoots, []string{newRoot}) {
		t.Fatalf("root %q, additional roots %q", a.root, a.window.AdditionalRoots)
	}
	if a.activeEditor() != doc || !doc.dirty() || len(hs.h.asked) != 0 {
		t.Fatalf("same root changed dirty document or prompted: dirty %v, asked %v", doc.dirty(), hs.h.asked)
	}
}

func TestOpenWorkspaceDifferentRootDirtyClose(t *testing.T) {
	hs := newHarness(t, false)
	a := hs.a
	a.settings.AutoSave = false
	a.openFile(hs.path("README.md"), true)
	hs.settle()
	hs.tt.Type("changed ")
	hs.settle()
	doc := a.activeEditor()
	if !doc.dirty() {
		t.Fatal("document is not dirty")
	}
	newRoot := t.TempDir()
	hs.h.choice = 2
	a.openWorkspaceRoots([]string{newRoot})
	hs.settle()
	if a.root != hs.root || a.activeEditor() != doc || !doc.dirty() || len(hs.h.asked) != 1 {
		t.Fatalf("cancel: root %q, dirty %v, asked %v", a.root, doc.dirty(), hs.h.asked)
	}
	hs.h.choice = 1
	a.openWorkspaceRoots([]string{newRoot})
	hs.settle()
	if a.root != newRoot || len(hs.h.asked) != 2 {
		t.Fatalf("discard: root %q, asked %v", a.root, hs.h.asked)
	}
	data, err := os.ReadFile(hs.path("README.md"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "changed ") {
		t.Fatal("discarded changes were saved")
	}
}
