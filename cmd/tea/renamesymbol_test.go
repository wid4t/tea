package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"tea/internal/lsp"

	"github.com/egoist/mygo/ui"
)

func TestRenameResetProtectsAllTargetsAndSupportsUndo(t *testing.T) {
	hs, first := editHarness(t, "first.go", "foo")
	a := hs.a
	secondDoc := newDocument(99, hs.path("second.go"), "foo", nil)
	second := newEditor(secondDoc)
	a.docs = append(a.docs, secondDoc)
	col := a.editorColumn(first)
	a.addTab(col, len(col.tabs), &colTab{ed: second})
	first.edit([2]int{}, textEdit{0, 3, "bar"})
	second.edit([2]int{}, textEdit{0, 3, "bar"})
	r := &renameSymbol{ed: first, root: a.root, applied: []renameApplied{
		{doc: first.document, path: first.path, text: "foo", version: first.buf.Version()},
		{doc: second.document, path: second.path, text: "foo", version: second.buf.Version()},
	}}
	a.renameSymbol = r
	second.edit([2]int{}, textEdit{3, 3, "!"})
	if a.renameResetCurrent(r) {
		t.Fatal("changed target accepted")
	}
	a.resetRenameSymbol(r)
	cmds := first.cmds
	first.cmds = nil
	for _, cmd := range cmds {
		cmd(first)
	}
	if first.buf.String() != "bar" || second.buf.String() != "bar!" || r.err == "" {
		t.Fatal("stale reset changed targets or did not report an error")
	}
	if !second.undo() {
		t.Fatal("undo user edit failed")
	}
	// Undo changes the version even when it restores the same text.
	if a.renameResetCurrent(r) {
		t.Fatal("target modified after apply accepted")
	}
	r.applied[1].version = second.buf.Version()
	a.resetRenameSymbol(r)
	cmds = first.cmds
	first.cmds = nil
	for _, cmd := range cmds {
		cmd(first)
	}
	if first.buf.String() != "foo" || second.buf.String() != "foo" || len(r.applied) != 0 {
		t.Fatal("reset did not restore all targets")
	}
	if !first.undo() || first.buf.String() != "bar" || !second.undo() || second.buf.String() != "bar" {
		t.Fatal("reset is not independently undoable")
	}
}

func TestValidateRenameEdit(t *testing.T) {
	targets := []renameTarget{
		{uri: "file:///a.go", path: "a.go", snap: ui.NewTextBuffer("😀 foo").Snapshot(), serverVersion: 2},
		{uri: "file:///b.go", path: "b.go", snap: ui.NewTextBuffer("foo").Snapshot(), serverVersion: 3},
	}
	for _, tc := range []struct {
		name, raw string
		count     int
		bad       bool
	}{
		{"cross-file", `{"changes":{"file:///a.go":[{"range":{"start":{"line":0,"character":3},"end":{"line":0,"character":6}},"newText":"bar"}],"file:///b.go":[{"range":{"start":{"line":0,"character":0},"end":{"line":0,"character":3}},"newText":"bar"}]}}`, 2, false},
		{"missing file", `{"changes":{"file:///missing.go":[]}}`, 0, true},
		{"surrogate boundary", `{"changes":{"file:///a.go":[{"range":{"start":{"line":0,"character":1},"end":{"line":0,"character":2}},"newText":"x"}]}}`, 0, true},
		{"matching version", `{"documentChanges":[{"textDocument":{"uri":"file:///a.go","version":2},"edits":[{"range":{"start":{"line":0,"character":3},"end":{"line":0,"character":6}},"newText":"bar"}]}]}`, 1, false},
		{"outdated version", `{"documentChanges":[{"textDocument":{"uri":"file:///a.go","version":1},"edits":[]}]}`, 0, true},
		{"outdated target version", `{"documentChanges":[{"textDocument":{"uri":"file:///b.go","version":2},"edits":[]}]}`, 0, true},
		{"file operation", `{"documentChanges":[{"kind":"rename","oldUri":"file:///a.go","newUri":"file:///b.go"}]}`, 0, true},
		{"annotation", `{"changes":{"file:///a.go":[{"range":{"start":{"line":0,"character":3},"end":{"line":0,"character":6}},"newText":"bar","annotationId":"a"}]}}`, 0, true},
		{"ambiguous insertion", `{"changes":{"file:///b.go":[{"range":{"start":{"line":0,"character":0},"end":{"line":0,"character":0}},"newText":"x"},{"range":{"start":{"line":0,"character":0},"end":{"line":0,"character":0}},"newText":"y"}]}}`, 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var edit lsp.WorkspaceEdit
			if err := json.Unmarshal([]byte(tc.raw), &edit); err != nil {
				t.Fatal(err)
			}
			copyTargets := append([]renameTarget(nil), targets...)
			_, count, err := validateRenameEdit(&edit, copyTargets)
			if (err != nil) != tc.bad || !tc.bad && count != tc.count {
				t.Fatalf("count=%d error=%v", count, err)
			}
		})
	}
}

func TestStageRenameTargets(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "closed.go")
	if err := os.WriteFile(path, []byte("foo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	uri := serverURI(path)
	edit := &lsp.WorkspaceEdit{Changes: map[string][]lsp.TextEdit{
		uri: {{Range: lsp.Range{Start: lsp.Position{Line: 0, Character: 0}, End: lsp.Position{Line: 0, Character: 3}}, NewText: "bar"}},
	}}
	a := &app{}
	r := &renameSymbol{root: root}
	targets, err := a.stageRenameTargets(r, edit, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(targets) != 1 || targets[0].staged == nil || len(a.docs) != 0 {
		t.Fatalf("staging changed open documents: targets=%d docs=%d", len(targets), len(a.docs))
	}
	validated, count, err := validateRenameEdit(edit, targets)
	if err != nil || count != 1 || len(validated[0].edits) != 1 {
		t.Fatalf("validation: count=%d error=%v", count, err)
	}
	if !renameDiskCurrent(root, targets[0]) {
		t.Fatal("unchanged file rejected")
	}
	if err := os.WriteFile(path, []byte("other\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if renameDiskCurrent(root, targets[0]) {
		t.Fatal("changed file accepted")
	}
}

func TestStageRenameTargetsRejectsExistingBuffer(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "open.go")
	if err := os.WriteFile(path, []byte("disk"), 0o644); err != nil {
		t.Fatal(err)
	}
	doc := newDocument(1, path, "unsaved", nil)
	a := &app{docs: []*document{doc}}
	edit := &lsp.WorkspaceEdit{Changes: map[string][]lsp.TextEdit{serverURI(path): nil}}
	if _, err := a.stageRenameTargets(&renameSymbol{root: root}, edit, nil); err == nil {
		t.Fatal("existing buffer was not protected")
	}
	if doc.buf.String() != "unsaved" {
		t.Fatal("existing buffer changed")
	}
}

func TestRenameLocalPathOutsideWorkspace(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(t.TempDir(), "outside.go")
	if err := os.WriteFile(path, []byte("foo"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := renameLocalPath(root, serverURI(path)); err == nil {
		t.Fatal("outside workspace accepted")
	}
}

func TestValidateRenameEditAcceptsUnversionedClosedTarget(t *testing.T) {
	targets := []renameTarget{{uri: "file:///a.go", path: "a.go", staged: &document{}, snap: ui.NewTextBuffer("foo").Snapshot()}}
	var edit lsp.WorkspaceEdit
	if err := json.Unmarshal([]byte(`{"documentChanges":[{"textDocument":{"uri":"file:///a.go","version":null},"edits":[{"range":{"start":{"line":0,"character":0},"end":{"line":0,"character":3}},"newText":"bar"}]}]}`), &edit); err != nil {
		t.Fatal(err)
	}
	if _, count, err := validateRenameEdit(&edit, targets); err != nil || count != 1 {
		t.Fatalf("count=%d error=%v", count, err)
	}
}

func TestRenameVersionedClosedTargetRequiresSynchronization(t *testing.T) {
	var edit lsp.WorkspaceEdit
	if err := json.Unmarshal([]byte(`{"documentChanges":[{"textDocument":{"uri":"file:///a.go","version":1},"edits":[{"range":{"start":{"line":0,"character":0},"end":{"line":0,"character":3}},"newText":"bar"}]}]}`), &edit); err != nil {
		t.Fatal(err)
	}
	targets := []renameTarget{{uri: "file:///a.go", path: "a.go", staged: &document{}, snap: ui.NewTextBuffer("foo").Snapshot()}}
	if !renameNeedsSync(&edit, targets) {
		t.Fatal("versioned closed target did not request synchronization")
	}
	targets[0].synchronized = true
	targets[0].serverVersion = 1
	if renameNeedsSync(&edit, targets) {
		t.Fatal("synchronized target requested another retry")
	}
	if _, count, err := validateRenameEdit(&edit, targets); err != nil || count != 1 {
		t.Fatalf("count=%d error=%v", count, err)
	}
	targets[0].serverVersion = 2
	if _, _, err := validateRenameEdit(&edit, targets); err == nil {
		t.Fatal("stale versioned closed target accepted")
	}
}

func TestValidateRenameEditRejectsVersionedClosedTarget(t *testing.T) {
	targets := []renameTarget{{uri: "file:///a.go", path: "a.go", staged: &document{}, snap: ui.NewTextBuffer("foo").Snapshot()}}
	var edit lsp.WorkspaceEdit
	if err := json.Unmarshal([]byte(`{"documentChanges":[{"textDocument":{"uri":"file:///a.go","version":0},"edits":[{"range":{"start":{"line":0,"character":0},"end":{"line":0,"character":3}},"newText":"bar"}]}]}`), &edit); err != nil {
		t.Fatal(err)
	}
	if _, _, err := validateRenameEdit(&edit, targets); err == nil {
		t.Fatal("versioned closed target accepted")
	}
}
