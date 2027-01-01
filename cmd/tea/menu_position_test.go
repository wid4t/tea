package main

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"tea/locales"
)

func TestOutlineStatusBarToggle(t *testing.T) {
	hs := newHarness(t, true)
	a, tt := hs.a, hs.tt
	hs.settle()
	outline, ok := tt.Find("Toggle Outline")
	if !ok || outline.W <= 0 || outline.H <= 0 {
		t.Fatal("missing outline status bar toggle")
	}
	quick, ok := tt.Find(a.withKey(locales.QuickOpenLabel(), "go.quickOpen"))
	if !ok || outline.X+outline.W > quick.X || outline.Y != quick.Y || outline.H != quick.H {
		t.Fatalf("outline toggle %v should be immediately left of Quick Open %v", outline, quick)
	}
	texts := tt.Texts()
	for i, text := range texts {
		if text == a.withKey(locales.QuickOpenLabel(), "go.quickOpen") {
			if i == 0 || texts[i-1] != "Toggle Outline" {
				t.Fatal("outline toggle does not immediately precede Quick Open")
			}
			break
		}
	}
	if a.outlineHidden {
		t.Fatal("outline should initially be visible")
	}
	if err := tt.Click("Toggle Outline"); err != nil {
		t.Fatal(err)
	}
	hs.settle()
	if !a.outlineHidden {
		t.Fatal("toggle did not hide outline")
	}
	if _, ok := tt.Find("Outline"); ok {
		t.Fatal("hidden outline still has a header")
	}
	a.window.SidebarClosed = true
	hs.settle()
	if err := tt.Click("Toggle Outline"); err != nil {
		t.Fatal(err)
	}
	hs.settle()
	if a.outlineHidden || a.window.SidebarClosed {
		t.Fatal("toggle did not show outline and open sidebar")
	}
	if _, ok := tt.Find("Outline"); !ok {
		t.Fatal("toggle did not show outline header")
	}
}

func TestQuickOpenStatusBarPosition(t *testing.T) {
	hs := newHarness(t, true)
	a, tt := hs.a, hs.tt
	a.openFile(hs.path("main.go"), true)
	hs.settle()

	if box, ok := tt.Find(locales.QuickOpenLabel()); ok {
		t.Errorf("unexpected command center in title bar: %v", box)
	}
	quickLabel := a.withKey(locales.QuickOpenLabel(), "go.quickOpen")
	checkStatusBar := func() {
		t.Helper()
		at := func(label string) ui.Rect {
			t.Helper()
			box, ok := tt.Find(label)
			if !ok || box.W <= 0 || box.H <= 0 {
				t.Fatalf("%q is not visible: %v", label, box)
			}
			return box
		}
		quick := at(quickLabel)
		terminal := at(a.withKey(locales.CmdViewTerminal(), "view.terminal"))
		ai := at(a.withKey(locales.CmdViewAIChat(), "view.aichat"))
		debug := at("Debugger")
		if quick.Y != terminal.Y || quick.H != terminal.H {
			t.Errorf("Quick Open %v should be in the status bar with terminal toggle %v", quick, terminal)
		}
		if terminal.X+terminal.W > ai.X || ai.X+ai.W > debug.X {
			t.Errorf("status toggles are out of order: terminal %v, AI Chat %v, Debugger %v", terminal, ai, debug)
		}
		if language, ok := tt.Find(locales.CmdEditorChangeLanguage()); ok && language.W > 0 && language.H > 0 {
			for name, box := range map[string]ui.Rect{"terminal": terminal, "AI Chat": ai, "Debugger": debug} {
				if language.X+language.W > box.X {
					t.Errorf("%s toggle %v should be right of Change Language %v", name, box, language)
				}
			}
		}
	}
	checkStatusBar()
	if err := tt.Click(quickLabel); err != nil {
		t.Fatal(err)
	}
	hs.settle()
	if !a.quick.open {
		t.Fatal("clicking Quick Open did not open the dialog")
	}
	if _, ok := tt.Find(locales.QuickOpenLabel()); !ok {
		t.Error("Quick Open dialog is not visible")
	}
	tt.Key(0, ui.KeyEscape)
	hs.settle()
	a.run("file.close")
	hs.settle()
	if len(a.column().tabs) != 0 {
		t.Fatal("last tab did not close")
	}
	checkStatusBar()
}

func TestWindowControlsInTopRightTabStrip(t *testing.T) {
	hs := newHarness(t, true)
	a, tt := hs.a, hs.tt
	splitLabel := a.withKey(locales.CmdViewSplitRight(), "view.splitRight")
	labels := []string{"Minimize window", "Maximize window", "Close window"}
	check := func(stage string) {
		t.Helper()
		hs.settle()
		texts := tt.Texts()
		positions := make(map[string]int)
		for i, text := range texts {
			for _, label := range labels {
				if text == label {
					positions[label] = i
				}
			}
		}
		var previous ui.Rect
		for i, label := range labels {
			count := 0
			for _, text := range texts {
				if text == label {
					count++
				}
			}
			if count != 1 {
				t.Fatalf("%s: %q appears %d times, want 1", stage, label, count)
			}
			box, ok := tt.Find(label)
			if !ok || box.W <= 0 || box.H <= 0 {
				t.Fatalf("%s: %q is not visible: %v", stage, label, box)
			}
			if i == 0 {
				at := positions[label]
				if at == 0 || texts[at-1] != splitLabel {
					t.Errorf("%s: Split Right does not immediately precede window controls", stage)
				}
			} else if previous.X+previous.W > box.X || previous.Y != box.Y {
				t.Errorf("%s: window controls out of order: %v, %v", stage, previous, box)
			}
			previous = box
		}
	}

	check("no tabs")
	a.openFile(hs.path("main.go"), true)
	check("one tab")
	a.splitRight()
	hs.settle()
	a.openFile(hs.path("go.mod"), true)
	hs.settle()
	a.splitDown()
	hs.settle()
	a.openFile(hs.path("README.md"), true)
	check("split right and down")
	upper, ok := tt.Find(locales.CloseName("go.mod"))
	if !ok {
		t.Fatal("right upper tab is not visible")
	}
	controls, ok := tt.Find(labels[0])
	if !ok || controls.X < upper.X+upper.W || controls.Y >= upper.Y+upper.H || upper.Y >= controls.Y+controls.H {
		t.Errorf("window controls %v should be right of the upper-right tab %v", controls, upper)
	}
	a.run("file.close")
	check("after closing tab")
}

func TestMenuPositionWithSidebarAndTabs(t *testing.T) {
	if hostOS == "darwin" {
		t.Skip("macOS uses the native menu")
	}

	hs := newHarness(t, true)
	a, tt := hs.a, hs.tt
	a.window.SidebarClosed = false
	a.openFile(hs.path("main.go"), true)
	hs.settle()

	at := func(name string) ui.Rect {
		t.Helper()
		box, ok := tt.Find(name)
		if !ok || box.W <= 0 || box.H <= 0 {
			t.Fatalf("%q is not visible: %v", name, box)
		}
		return box
	}
	menu := at(locales.Menu())
	explorer := at(a.withKey(locales.SidebarExplorer(), "view.explorer"))
	tab := at(locales.CloseName("main.go"))
	if menu.X+menu.W > explorer.X || menu.Y >= explorer.Y+explorer.H || explorer.Y >= menu.Y+menu.H {
		t.Errorf("menu %v should be before Explorer %v in the sidebar row", menu, explorer)
	}
	if explorer.X+explorer.W > tab.X {
		t.Errorf("Explorer %v should be left of tab %v", explorer, tab)
	}

	a.window.SidebarClosed = true
	hs.settle()
	closedMenu := at(locales.Menu())
	tab = at(locales.CloseName("main.go"))
	if _, ok := tt.Find(a.withKey(locales.SidebarExplorer(), "view.explorer")); ok {
		t.Error("Explorer switch is visible with the sidebar closed")
	}
	if closedMenu.X+closedMenu.W > tab.X || closedMenu.Y >= tab.Y+tab.H || tab.Y >= closedMenu.Y+closedMenu.H {
		t.Errorf("menu %v should be before tab %v in the tab strip", closedMenu, tab)
	}

	a.run("file.close")
	hs.settle()
	if len(a.column().tabs) != 0 {
		t.Fatal("last tab did not close")
	}
	emptyMenu := at(locales.Menu())
	if emptyMenu.X != closedMenu.X || emptyMenu.Y != closedMenu.Y {
		t.Errorf("menu moved after closing last tab: %v, previously %v", emptyMenu, closedMenu)
	}

	a.window.SidebarClosed = false
	hs.settle()
	emptyMenu = at(locales.Menu())
	explorer = at(a.withKey(locales.SidebarExplorer(), "view.explorer"))
	if emptyMenu.X+emptyMenu.W > explorer.X || emptyMenu.Y >= explorer.Y+explorer.H || explorer.Y >= emptyMenu.Y+emptyMenu.H {
		t.Errorf("without tabs, menu %v should be before Explorer %v", emptyMenu, explorer)
	}
}
