package main

import (
	"os"
	"testing"

	"mayoi/locales"
)

func TestSidebarOutlineResize(t *testing.T) {
	hs := newHarness(t, true)
	a, tt := hs.a, hs.tt
	hs.settle()
	handle, ok := tt.Find("Resize Outline")
	if !ok {
		t.Fatal("missing outline resize handle")
	}
	x, y := handle.X+handle.W/2, handle.Y+handle.H/2
	hs.drag(x, y, x, y-60)
	hs.settle()
	if a.window.OutlineHeight < 250 {
		t.Fatalf("outline did not grow: %v", a.window.OutlineHeight)
	}
	if a.session().OutlineHeight != a.window.OutlineHeight {
		t.Fatal("outline height not included in saved session")
	}
	if err := tt.Click("Outline"); err != nil {
		t.Fatal(err)
	}
	hs.settle()
	if _, ok := tt.Find("Resize Outline"); ok {
		t.Fatal("collapsed outline has resize handle")
	}
	if err := tt.Click("Outline"); err != nil {
		t.Fatal(err)
	}
	hs.settle()
	if a.window.OutlineHeight < 250 {
		t.Fatal("collapse lost outline height")
	}
	tt.SetSize(1200, 250)
	hs.settle()
	handle, ok = tt.Find("Resize Outline")
	if !ok || handle.Y < 0 || handle.Y+handle.H > 250 {
		t.Fatalf("outline handle outside small window: %v", handle)
	}
}

func TestSidebarOutline(t *testing.T) {
	hs := newHarness(t, true)
	a, tt := hs.a, hs.tt
	if err := os.WriteFile(hs.path("outline.go"), []byte("package p\n\nfunc OutlineTarget() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hs.path("empty.txt"), []byte("plain text\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	a.openFile(hs.path("outline.go"), true)
	hs.settle()
	if !tt.HasText("OutlineTarget") {
		t.Fatal("missing document symbol")
	}
	if err := tt.Click("Outline"); err != nil {
		t.Fatal(err)
	}
	hs.settle()
	if tt.HasText("OutlineTarget") {
		t.Fatal("collapsed outline still shows symbols")
	}
	if err := tt.Click("Outline"); err != nil {
		t.Fatal(err)
	}
	hs.settle()
	if err := tt.Click("OutlineTarget"); err != nil {
		t.Fatal(err)
	}
	hs.settle()
	d := a.activeEditor()
	if line := d.buf.Snapshot().LineAt(d.sel[1]); line != 2 {
		t.Fatalf("symbol navigation reached line %d, want 2", line)
	}
	if a.outline.List.Selected != &a.outlineRow || a.outlineRow != 0 {
		t.Fatalf("clicked symbol selection = %d, want 0", a.outlineRow)
	}
	a.openFile(hs.path("empty.txt"), true)
	hs.settle()
	if tt.HasText("OutlineTarget") || !tt.HasText(locales.SymbolsNone()) {
		t.Fatal("outline did not update for file without symbols")
	}
	if a.outlineRow != -1 {
		t.Fatalf("selection survived editor change: %d", a.outlineRow)
	}
	a.openFile(hs.path("outline.go"), true)
	hs.settle()
	if a.outlineRow != -1 {
		t.Fatalf("stale selection returned after switching back: %d", a.outlineRow)
	}
}
