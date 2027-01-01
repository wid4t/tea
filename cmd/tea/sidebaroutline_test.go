package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"tea/locales"
)

func TestSidebarOutlineHeaderActions(t *testing.T) {
	hs := newHarness(t, true)
	a, tt := hs.a, hs.tt
	if err := os.WriteFile(hs.path("outline.go"), []byte("package p\n\nfunc OutlineTarget() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	a.openFile(hs.path("outline.go"), true)
	hs.settle()
	if err := tt.Click("OutlineTarget"); err != nil {
		t.Fatal(err)
	}
	hs.settle()
	if a.outlineRow != 0 || a.quick.syms.symbols == nil {
		t.Fatal("outline selection or symbol cache not initialized")
	}
	if err := tt.Click("Outline"); err != nil {
		t.Fatal(err)
	}
	hs.settle()
	if err := tt.Click("Refresh Outline"); err != nil {
		t.Fatal(err)
	}
	hs.settle()
	if a.quick.syms.symbols != nil || a.outlineRow != -1 {
		t.Fatalf("refresh left cached symbols or selection: %v, %d", a.quick.syms.symbols, a.outlineRow)
	}
	if a.outlineHidden || !a.outlineClosed {
		t.Fatal("refresh hid or expanded the outline")
	}
	if _, ok := tt.Find("Outline"); !ok {
		t.Fatal("refresh removed the outline header")
	}
	if err := tt.Click("Close Outline"); err != nil {
		t.Fatal(err)
	}
	hs.settle()
	if !a.outlineHidden {
		t.Fatal("close did not hide the outline")
	}
	if _, ok := tt.Find("Outline"); ok {
		t.Fatal("closed outline still has a header")
	}
	if _, ok := tt.Find("Resize Outline"); ok {
		t.Fatal("closed outline still has a resize handle")
	}
}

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

func TestSidebarCollapsedSections(t *testing.T) {
	for _, first := range []string{"explorer", "outline"} {
		t.Run(first, func(t *testing.T) {
			hs := newHarness(t, true)
			a, tt := hs.a, hs.tt
			if err := os.WriteFile(hs.path("outline.go"), []byte("package p\n\nfunc OutlineTarget() {}\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			a.openFile(hs.path("outline.go"), true)
			hs.settle()
			root := strings.ToUpper(filepath.Base(hs.root))
			click := func(label string) {
				t.Helper()
				if err := tt.Click(label); err != nil {
					t.Fatal(err)
				}
				hs.settle()
			}
			if !tt.HasText("go.mod") || !tt.HasText("OutlineTarget") {
				t.Fatal("expanded sections missing tree contents")
			}
			click(root)
			click("Outline")
			if tt.HasText("go.mod") || tt.HasText("OutlineTarget") {
				t.Fatal("collapsed sections still show tree contents")
			}
			explorer, ok := tt.Find(root)
			if !ok {
				t.Fatal("missing explorer header")
			}
			outline, ok := tt.Find("OUTLINE")
			if !ok {
				t.Fatal("missing outline header")
			}
			if outline.Y-explorer.Y != 24 {
				t.Fatalf("outline header at %v, explorer header at %v; want 24 points between them", outline.Y, explorer.Y)
			}
			if first == "explorer" {
				click(root)
				if !tt.HasText("go.mod") || tt.HasText("OutlineTarget") {
					t.Fatal("reopened explorer did not restore only its tree")
				}
				click("Outline")
			} else {
				click("Outline")
				if tt.HasText("go.mod") || !tt.HasText("OutlineTarget") {
					t.Fatal("reopened outline did not restore only its tree")
				}
				click(root)
			}
			if !tt.HasText("go.mod") || !tt.HasText("OutlineTarget") {
				t.Fatal("reopened sections missing tree contents")
			}
		})
	}
}

func TestSidebarOutlineNavigationDoesNotFocusEditor(t *testing.T) {
	hs := newHarness(t, true)
	a, tt := hs.a, hs.tt
	text := "package p\n" + strings.Repeat("// padding\n", 100) + "func OutlineTarget() {}\n"
	if err := os.WriteFile(hs.path("outline.go"), []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	a.openFile(hs.path("outline.go"), true)
	hs.settle()
	d := a.activeEditor()
	if err := tt.Click("OutlineTarget"); err != nil {
		t.Fatal(err)
	}
	hs.settle()
	if line := d.buf.Snapshot().LineAt(d.sel[1]); line != 101 {
		t.Fatalf("symbol navigation reached line %d, want 101", line)
	}
	if d.vscroll.Y <= 0 {
		t.Fatal("symbol navigation did not scroll editor")
	}
	if a.outline.List.Selected != &a.outlineRow || a.outlineRow != 0 {
		t.Fatalf("clicked symbol selection = %d, want 0", a.outlineRow)
	}
	tt.Type("unexpected")
	hs.settle()
	if got := d.buf.String(); got != text {
		t.Fatalf("typing after outline click changed editor: %q", got)
	}
	area, ok := tt.Find(locales.EditorLabel(d.name()))
	if !ok {
		t.Fatal("missing editor")
	}
	tt.ClickAt(area.X+d.gutterW+gutterGap+2, area.Y+editorPadY+a.font.lineH/2)
	hs.settle()
	tt.Type("edited")
	hs.settle()
	if got := d.buf.String(); got == text || !strings.Contains(got, "edited") {
		t.Fatalf("typing after editor click did not edit buffer: %q", got)
	}
}

func TestOutlineAddFunctionToChat(t *testing.T) {
	hs := newHarness(t, true)
	a, tt := hs.a, hs.tt
	text := "package p\n// 日本語\ntype Service struct{}\nfunc (s *Service) Do() {\n\tprintln(\"hi\")\n}\nfunc Other() {}\n"
	if err := os.WriteFile(hs.path("outline.go"), []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	a.openFile(hs.path("outline.go"), true)
	hs.settle()
	if err := tt.RightClick("Service"); err != nil {
		t.Fatal(err)
	}
	if err := tt.ChooseMenuItem("Add to Chat"); err == nil {
		t.Fatal("non-function outline item enabled Add to Chat")
	}
	if err := tt.RightClick("Do"); err != nil {
		t.Fatal(err)
	}
	if err := tt.ChooseMenuItem("Add to Chat"); err != nil {
		t.Fatal(err)
	}
	hs.settle()
	if !a.window.AIPanelOpen || len(a.aiChatState.attachments) != 1 {
		t.Fatalf("function was not attached: %+v", a.aiChatState.attachments)
	}
	if got := aiChatAttachmentLabel(a.aiChatState.attachments[0]); got != "@outline.go (4:6)" {
		t.Fatalf("attachment label = %q", got)
	}
	d := a.activeEditor()
	selected := string([]rune(d.buf.String())[d.sel[0]:d.sel[1]])
	if selected != "func (s *Service) Do() {\n\tprintln(\"hi\")\n}" {
		t.Fatalf("selected %q", selected)
	}
}

func TestOutlineAddFunctionUnsupportedLanguage(t *testing.T) {
	hs := newHarness(t, true)
	if err := os.WriteFile(hs.path("module.py"), []byte("def task():\n    pass\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	hs.a.openFile(hs.path("module.py"), true)
	hs.settle()
	if err := hs.tt.RightClick("task"); err != nil {
		t.Fatal(err)
	}
	if err := hs.tt.ChooseMenuItem("Add to Chat"); err == nil {
		t.Fatal("unsupported language enabled Add to Chat")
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
