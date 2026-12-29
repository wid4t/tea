package main

import (
	"slices"
	"strings"
	"testing"

	"mayoi/locales"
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
	if menu := hs.tt.Menu(); !slices.Contains(menu, "Send To AI Chat") {
		t.Fatalf("menu %q has no Send To AI Chat", menu)
	}
	if err := hs.tt.ChooseMenuItem("Send To AI Chat"); err == nil || !strings.Contains(err.Error(), "disabled") {
		t.Fatalf("Send To AI Chat without selection: %v", err)
	}

	hs.place(d, 0, len("first()"))
	editorTerminalMenu(t, hs, d)
	if err := hs.tt.ChooseMenuItem("Send To AI Chat"); err != nil {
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

func TestEditorSendToAIChatSelectedLines(t *testing.T) {
	hs, d := editHarness(t, "context.go", "first()\nsecond()\nthird()\n")
	// Reverse selection ends at the start of line three, so only lines one and two are included.
	hs.place(d, len("first()\nsecond()\n"), 1)
	editorTerminalMenu(t, hs, d)
	if err := hs.tt.ChooseMenuItem("Send To AI Chat"); err != nil {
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
