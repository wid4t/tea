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

func TestEditorSendToTerminalMenu(t *testing.T) {
	hs, d := editHarness(t, "context.go", "first()\nsecond()\nthird()\n")
	hs.place(d, 0, 0)
	editorTerminalMenu(t, hs, d)
	if menu := hs.tt.Menu(); !slices.Contains(menu, "Send to Terminal") {
		t.Fatalf("menu %q has no Send to Terminal", menu)
	}
	if err := hs.tt.ChooseMenuItem("Send to Terminal"); err == nil || !strings.Contains(err.Error(), "disabled") {
		t.Fatalf("Send to Terminal without selection: %v", err)
	}

	hs.place(d, 0, len("first()"))
	editorTerminalMenu(t, hs, d)
	fails := hs.a.fails
	if err := hs.tt.ChooseMenuItem("Send to Terminal"); err != nil {
		t.Fatal(err)
	}
	hs.settle()
	if hs.a.fails != fails+1 {
		t.Fatal("sending without a terminal did not report a failure")
	}
}

func TestEditorSendToTerminalSelectedLines(t *testing.T) {
	featShell(t)
	hs, d := editHarness(t, "context.go", "first()\nsecond()\nthird()\n")
	a := hs.a
	a.newTerminal()
	t.Cleanup(a.closeTerminals)
	hs.settle()
	s := a.panelTerm
	hs.until("the prompt", func() bool { return strings.Contains(s.term.Text(), "❯") })
	a.focusColumn()
	// Reverse selection ends at the start of line three, so only lines one and two are included.
	hs.place(d, len("first()\nsecond()\n"), 1)
	editorTerminalMenu(t, hs, d)
	if err := hs.tt.ChooseMenuItem("Send to Terminal"); err != nil {
		t.Fatal(err)
	}
	hs.settle()
	hs.until("selection pasted", func() bool { return strings.Contains(s.term.Text(), "context.go:1-2") })
	if text := s.term.Text(); strings.Contains(text, "context.go:1-3") || strings.Count(text, "❯") != 1 {
		t.Fatalf("selection included an extra line or was submitted: %q", text)
	}
	if a.focus != paneTerminal {
		t.Fatal("terminal was not focused")
	}
}
