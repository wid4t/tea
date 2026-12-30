package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"tea/internal/lsp"
	"tea/locales"
)

func editorTerminalMenu(t *testing.T, hs *harness, d *editor) {
	t.Helper()
	area, ok := hs.tt.Find(locales.EditorLabel(d.name()))
	if !ok {
		t.Fatal("no editor area")
	}
	hs.tt.RightClickAt(area.X+d.gutterW+60, area.Y+editorPadY+hs.a.font.lineH/2)
}

func TestEditorSendToAIChatMenu(t *testing.T) {
	hs, d := editHarness(t, "context.go", "first()\nsecond()\nthird()\n")
	hs.place(d, 0, 0)
	editorTerminalMenu(t, hs, d)
	if menu := hs.tt.Menu(); !slices.Contains(menu, "Add to Chat") {
		t.Fatalf("menu %q has no Add to Chat", menu)
	}
	if err := hs.tt.ChooseMenuItem("Add to Chat"); err == nil || !strings.Contains(err.Error(), "disabled") {
		t.Fatalf("Add to Chat without selection: %v", err)
	}

	hs.place(d, 0, len("first()"))
	editorTerminalMenu(t, hs, d)
	if err := hs.tt.ChooseMenuItem("Add to Chat"); err != nil {
		t.Fatal(err)
	}
	hs.settle()
	if !hs.a.window.AIPanelOpen || len(hs.a.aiChatState.attachments) != 1 {
		t.Fatalf("selection was not attached to AI Chat: %+v", hs.a.aiChatState.attachments)
	}
	if got := aiChatAttachmentLabel(hs.a.aiChatState.attachments[0]); got != "@context.go (1:1)" {
		t.Fatalf("attachment label = %q", got)
	}
}

func TestEditorSendToAIChatAdditionalRoot(t *testing.T) {
	hs := newHarness(t, false)
	root := t.TempDir()
	path := filepath.Join(root, "context.go")
	if err := os.WriteFile(path, []byte("first()\nsecond()\nthird()\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	hs.a.window.AdditionalRoots = []string{root}
	hs.a.openFile(path, true)
	hs.settle()
	d := hs.a.activeEditor()
	if d == nil {
		t.Fatal("additional root file did not open")
	}
	hs.place(d, len("first()\nsecond()\n"), 1)
	editorTerminalMenu(t, hs, d)
	if err := hs.tt.ChooseMenuItem("Add to Chat"); err != nil {
		t.Fatal(err)
	}
	hs.settle()
	attachments := hs.a.aiChatState.attachments
	if !hs.a.window.AIPanelOpen || len(attachments) != 1 {
		t.Fatalf("selection was not attached: %+v", attachments)
	}
	item := attachments[0]
	if item.root != root || item.path != "context.go" || item.lineStart != 1 || item.lineEnd != 2 {
		t.Fatalf("unexpected attachment: %+v", item)
	}
	blocks, err := hs.a.aiChatPromptBlocks("inspect")
	if err != nil || len(blocks) != 2 {
		t.Fatalf("blocks=%v err=%v", blocks, err)
	}
	if blocks[1].Type != "resource_link" || blocks[1].URI != lsp.URI(path) || blocks[1].Description != "Selected lines 1-2" {
		t.Fatalf("unexpected resource: %+v", blocks[1])
	}
	if !strings.Contains(blocks[0].Text, "context.go") || !strings.Contains(blocks[0].Text, "lines 1-2") {
		t.Fatalf("selection missing from prompt: %q", blocks[0].Text)
	}
}

func TestEditorSendToAIChatSelectedLines(t *testing.T) {
	hs, d := editHarness(t, "context.go", "first()\nsecond()\nthird()\n")
	// Reverse selection ends at the start of line three, so only lines one and two are included.
	hs.place(d, len("first()\nsecond()\n"), 1)
	editorTerminalMenu(t, hs, d)
	if err := hs.tt.ChooseMenuItem("Add to Chat"); err != nil {
		t.Fatal(err)
	}
	hs.settle()
	if len(hs.a.aiChatState.attachments) != 1 {
		t.Fatalf("selection was not attached: %+v", hs.a.aiChatState.attachments)
	}
	if got := aiChatAttachmentLabel(hs.a.aiChatState.attachments[0]); got != "@context.go (1:2)" {
		t.Fatalf("attachment label = %q", got)
	}
}
