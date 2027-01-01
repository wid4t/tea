package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"tea/internal/lsp"
	"tea/locales"
)

func TestCallRowsShowFunctionAndEveryCallLine(t *testing.T) {
	hs := newHarness(t, true)
	callerURI := serverURI(hs.path("caller.go"))
	calleeURI := serverURI(hs.path("callee.go"))
	item := lsp.CallHierarchyItem{
		Name: "Callee", Detail: "example.com/project/callee.go:42", URI: calleeURI,
		SelectionRange: lsp.Range{Start: lsp.Position{Line: 41}},
	}
	sites := []lsp.Range{{Start: lsp.Position{Line: 7, Character: 3}}, {Start: lsp.Position{Line: 15}}}
	rows := appendCallRows(nil, hs.a.root, item, callerURI, sites)
	if len(rows) != 3 || rows[0].label != "Callee" || rows[0].uri != calleeURI || rows[0].span != item.SelectionRange || rows[0].site {
		t.Fatalf("function row: %+v", rows)
	}
	if len(rows[0].children) != 2 || rows[0].children[0] != 1 || rows[0].children[1] != 2 {
		t.Fatalf("call site children: %+v", rows[0].children)
	}
	for i, site := range sites {
		if !rows[i+1].site || rows[i+1].uri != callerURI || rows[i+1].span != site {
			t.Fatalf("call site %d: %+v", i, rows[i+1])
		}
	}
	if rows[1].label != "caller.go:8" || rows[2].label != "caller.go:16" {
		t.Fatalf("call site labels: %q, %q", rows[1].label, rows[2].label)
	}
	if got := appendCallRows(nil, hs.a.root, item, callerURI, nil); len(got) != 1 || got[0].label != "Callee" {
		t.Fatalf("function without sites: %+v", got)
	}
}

func TestOutgoingCallsNavigateDirectlyToCallSite(t *testing.T) {
	hs := newHarness(t, true)
	a, tt := hs.a, hs.tt
	caller := hs.path("caller.txt")
	target := hs.path("target.txt")
	text := "first line\ncallTarget()\ncallTarget()\n"
	for path, content := range map[string]string{caller: text, target: "target definition\n"} {
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	a.openFile(target, true)
	hs.settle()
	item := lsp.CallHierarchyItem{Name: "calledFunction", Kind: 6, URI: serverURI(target), SelectionRange: lsp.Range{Start: lsp.Position{Line: 0}}}
	sites := []lsp.Range{{Start: lsp.Position{Line: 1, Character: 4}}, {Start: lsp.Position{Line: 2, Character: 4}}}
	rows := appendOutgoingCallRow(nil, []string{a.root}, item, serverURI(caller), sites)
	if len(rows) != 1 || rows[0].label != item.Name || rows[0].uri != serverURI(caller) || rows[0].span != sites[0] || rows[0].site || len(rows[0].children) != 0 {
		t.Fatalf("outgoing call row = %+v", rows)
	}
	if got := appendOutgoingCallRow(nil, []string{a.root}, item, serverURI(caller), nil); len(got) != 1 || got[0].uri != item.URI || got[0].span != item.SelectionRange || len(got[0].children) != 0 {
		t.Fatalf("method without call-site range = %+v", got)
	}
	a.calls.title, a.calls.root, a.calls.rows = "Outgoing Calls", a.root, rows
	hs.settle()
	if err := tt.Click("calledFunction"); err != nil {
		t.Fatal(err)
	}
	hs.until("outgoing call site navigation", func() bool {
		name, line, col := caretAt(a)
		return name == "caller.txt" && line == 1 && col == 4
	})
	if a.calls.list.Rows() != 1 || a.calls.list.Item(0) != 0 {
		t.Fatalf("outgoing call tree has %d rows, want 1", a.calls.list.Rows())
	}
	tt.Type("unexpected")
	hs.settle()
	if got := a.activeEditor().buf.String(); got != text {
		t.Fatalf("typing after outgoing call selection changed editor: %q", got)
	}
	a.calls.rows = appendOutgoingCallRow(nil, []string{a.root}, item, serverURI(caller), nil)
	hs.settle()
	if err := tt.Click("calledFunction"); err != nil {
		t.Fatal(err)
	}
	hs.until("method without site opens definition", func() bool {
		name, line, _ := caretAt(a)
		return name == "target.txt" && line == 0
	})
}

func TestOutgoingCallsFilterDefinitionRoots(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "project")
	extra := filepath.Join(base, "additional")
	caller := serverURI(filepath.Join(root, "caller.go"))
	site := lsp.Range{Start: lsp.Position{Line: 2, Character: 3}}
	for _, tc := range []struct {
		name string
		uri  string
		want bool
	}{
		{"primary root", serverURI(filepath.Join(root, "pkg", "target.go")), true},
		{"additional root", serverURI(filepath.Join(extra, "target.go")), true},
		{"outside root", serverURI(filepath.Join(base, "library", "target.go")), false},
		{"sibling prefix", serverURI(filepath.Join(base, "project-other", "target.go")), false},
		{"builtin", "builtin:///builtin.go", false},
		{"non-file URI", "https://example.com/target.go", false},
		{"empty URI", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			item := lsp.CallHierarchyItem{Name: "Target", Kind: 6, URI: tc.uri}
			rows := appendOutgoingCallRow([]callRow{{label: "existing"}}, []string{root, extra}, item, caller, []lsp.Range{site})
			wantLen := 1
			if tc.want {
				wantLen++
			}
			if len(rows) != wantLen || rows[0].label != "existing" {
				t.Fatalf("rows = %+v, want %d rows preserving existing row", rows, wantLen)
			}
			if tc.want && (rows[1].label != item.Name || rows[1].uri != caller || rows[1].span != site) {
				t.Fatalf("outgoing row = %+v", rows[1])
			}
		})
	}
}

func TestIncomingCallsHeaderCountsDistinctLines(t *testing.T) {
	hs := newHarness(t, true)
	a, tt := hs.a, hs.tt
	uri := serverURI(hs.path("caller.go"))
	other := serverURI(hs.path("other.go"))
	rows := []callRow{
		{label: "Caller", uri: uri, children: []int{1, 2, 3, 4}},
		{label: "caller.go:8", uri: uri, span: lsp.Range{Start: lsp.Position{Line: 7, Character: 2}}, site: true},
		{label: "caller.go:8", uri: uri, span: lsp.Range{Start: lsp.Position{Line: 7, Character: 8}}, site: true},
		{label: "other.go:8", uri: other, span: lsp.Range{Start: lsp.Position{Line: 7}}, site: true},
		{label: "caller.go:16", uri: uri, span: lsp.Range{Start: lsp.Position{Line: 15}}, site: true},
	}
	title := incomingCallTitle(rows)
	if title != "INCOMING CALLS (3)" {
		t.Fatalf("incoming calls title = %q", title)
	}
	a.calls.title, a.calls.incoming, a.calls.root, a.calls.rows = title, true, a.root, rows
	hs.settle()
	if !tt.HasText(title) {
		t.Fatalf("missing incoming calls header %q", title)
	}
	if !tt.HasText("Refresh call hierarchy") {
		t.Fatal("missing refresh button")
	}
}

func TestRefreshCallsUsesOriginalFunctionAfterNavigation(t *testing.T) {
	hs := withFakeServer(t)
	a := hs.a
	path := hs.path("calls.fake")
	if err := os.WriteFile(path, []byte("call target\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	a.openFile(path, true)
	serverUp(hs)
	source := a.activeEditor()
	if err := os.WriteFile(hs.path("other.txt"), []byte("another file\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	a.openFile(hs.path("other.txt"), true)
	hs.settle()
	a.calls.title, a.calls.root, a.calls.rows = "INCOMING CALLS (1)", a.root, []callRow{{label: "Caller"}}
	a.calls.source, a.calls.position, a.calls.incoming = source, lsp.Position{Line: 0, Character: 5}, true
	asked := a.calls.asked
	if err := hs.tt.Click("Refresh call hierarchy"); err != nil {
		t.Fatal(err)
	}
	hs.until("refresh original function", func() bool {
		return hs.tt.HasText("Call hierarchy is not supported by this language server")
	})
	if a.calls.asked != asked+1 || len(a.calls.rows) != 1 || a.calls.source != source || a.activeEditor() == source {
		t.Fatal("refresh lost original query or cleared existing results")
	}
}

func TestCallHierarchyPaneResize(t *testing.T) {
	hs := newHarness(t, true)
	a, tt := hs.a, hs.tt
	a.calls.title, a.calls.root = "Incoming Calls", a.root
	a.calls.rows = []callRow{{label: "Caller"}}
	hs.settle()
	handle, ok := tt.Find("Resize Calls")
	if !ok {
		t.Fatal("missing calls resize handle")
	}
	before := a.window.CallsHeight
	x, y := handle.X+handle.W/2, handle.Y+handle.H/2
	hs.drag(x, y, x, y-40)
	hs.settle()
	if a.window.CallsHeight <= before {
		t.Fatalf("calls height did not grow: %v -> %v", before, a.window.CallsHeight)
	}
	if a.session().CallsHeight != a.window.CallsHeight {
		t.Fatal("calls height not included in saved session")
	}
	grown := a.window.CallsHeight
	if err := tt.Click("Incoming Calls"); err != nil {
		t.Fatal(err)
	}
	hs.settle()
	if _, ok := tt.Find("Resize Calls"); ok {
		t.Fatal("collapsed calls pane has resize handle")
	}
	if err := tt.Click("Incoming Calls"); err != nil {
		t.Fatal(err)
	}
	hs.settle()
	if a.window.CallsHeight != grown {
		t.Fatal("collapse lost calls height")
	}
	handle, ok = tt.Find("Resize Calls")
	if !ok {
		t.Fatal("expanded calls pane has no resize handle")
	}
	x, y = handle.X+handle.W/2, handle.Y+handle.H/2
	hs.drag(x, y, x, y+30)
	hs.settle()
	if a.window.CallsHeight >= grown {
		t.Fatalf("calls height did not shrink: %v -> %v", grown, a.window.CallsHeight)
	}
	a.explorerClosed = true
	hs.settle()
	if _, ok := tt.Find("Resize Calls"); ok {
		t.Fatal("calls resize handle shown without Explorer")
	}
}

func TestCallHierarchyPaneVisibilityAndClose(t *testing.T) {
	hs := newHarness(t, true)
	a, tt := hs.a, hs.tt
	a.calls.title = "Incoming Calls"
	a.calls.root = a.root
	hs.settle()
	if tt.HasText("INCOMING CALLS") {
		t.Fatal("empty call hierarchy pane is visible")
	}

	a.calls.rows = []callRow{{label: "Caller"}}
	a.calls.root = hs.path("other-root")
	hs.settle()
	if tt.HasText("INCOMING CALLS") {
		t.Fatal("call hierarchy from another root is visible")
	}

	a.calls.root = a.root
	hs.settle()
	calls, ok := tt.Find("INCOMING CALLS")
	if !ok {
		t.Fatal("missing call hierarchy header")
	}
	outline, ok := tt.Find("OUTLINE")
	if !ok {
		t.Fatal("missing outline header")
	}
	if calls.Y >= outline.Y {
		t.Fatalf("call hierarchy at %v, outline at %v; want calls above outline", calls.Y, outline.Y)
	}
	if !tt.HasText("Caller") {
		t.Fatal("missing call hierarchy row")
	}
	if err := tt.Click("Incoming Calls"); err != nil {
		t.Fatal(err)
	}
	hs.settle()
	if !a.calls.closed || tt.HasText("Caller") || !tt.HasText("INCOMING CALLS") || len(a.calls.rows) != 1 {
		t.Fatal("collapsed call hierarchy lost its header or kept its rows visible")
	}
	collapsed, ok := tt.Find("INCOMING CALLS")
	if !ok || outline.Y-collapsed.Y > 32 {
		t.Fatalf("collapsed call hierarchy still occupies expanded height: header %v, outline %v", collapsed, outline)
	}
	if err := tt.Click("Incoming Calls"); err != nil {
		t.Fatal(err)
	}
	hs.settle()
	if a.calls.closed || !tt.HasText("Caller") {
		t.Fatal("expanded call hierarchy did not restore its rows")
	}
	asked := a.calls.asked
	if err := tt.Click("Close call hierarchy"); err != nil {
		t.Fatal(err)
	}
	hs.settle()
	if len(a.calls.rows) != 0 || a.calls.asked != asked+1 {
		t.Fatalf("close left %d rows and request generation %d, want 0 rows and %d", len(a.calls.rows), a.calls.asked, asked+1)
	}
	if tt.HasText("INCOMING CALLS") || tt.HasText("Caller") {
		t.Fatal("closed call hierarchy remains visible")
	}
}

func TestCallHierarchyPaneNavigation(t *testing.T) {
	hs := newHarness(t, true)
	a, tt := hs.a, hs.tt
	path := hs.path("calls.txt")
	text := "first line\nsecond target\nthird line\n"
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	a.openFile(path, true)
	hs.settle()
	start, _ := a.activeEditor().buf.Snapshot().LineRange(2)
	hs.place(a.activeEditor(), start, start)
	a.calls.title = "Incoming Calls"
	a.calls.root = a.root
	a.calls.row = -1
	a.calls.rows = []callRow{
		{label: "Call target", uri: serverURI(path), span: lsp.Range{Start: lsp.Position{Line: 0}}, children: []int{1, 2}},
		{label: "calls.txt:2", uri: serverURI(path), span: lsp.Range{Start: lsp.Position{Line: 1, Character: 7}}, site: true},
		{label: "calls.txt:3", uri: serverURI(path), span: lsp.Range{Start: lsp.Position{Line: 2, Character: 2}}, site: true},
	}
	a.calls.list.Indent = treeStep
	a.calls.list.Open.Add(0)
	hs.settle()
	if !tt.HasText("calls.txt:2") || !tt.HasText("calls.txt:3") {
		t.Fatal("call sites missing below function")
	}

	a.calls.list.Open.Remove(0)
	hs.settle()
	if tt.HasText("calls.txt:2") || tt.HasText("calls.txt:3") {
		t.Fatal("collapsed function still shows call lines")
	}
	a.calls.list.Open.Add(0)
	hs.settle()
	if !tt.HasText("calls.txt:2") || !tt.HasText("calls.txt:3") {
		t.Fatal("expanded function missing call lines")
	}
	if err := tt.Click("Call target"); err != nil {
		t.Fatal(err)
	}
	hs.until("function navigation", func() bool {
		name, line, _ := caretAt(a)
		return name == "calls.txt" && line == 0
	})
	if err := tt.Click("calls.txt:3"); err != nil {
		t.Fatal(err)
	}
	hs.until("call site navigation", func() bool {
		name, line, col := caretAt(a)
		return name == "calls.txt" && line == 2 && col == 2
	})
	if a.calls.row != 2 || a.calls.list.List.Selected != &a.calls.row {
		t.Fatalf("call selection = %d, want 2", a.calls.row)
	}
	tt.Type("unexpected")
	hs.settle()
	if got := a.activeEditor().buf.String(); got != text {
		t.Fatalf("typing after call selection changed editor: %q", got)
	}
	d := a.activeEditor()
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

func TestCallHierarchyNoServer(t *testing.T) {
	for _, outgoing := range []bool{false, true} {
		name := "incoming"
		if outgoing {
			name = "outgoing"
		}
		t.Run(name, func(t *testing.T) {
			hs, d := editHarness(t, "calls.txt", "call target\n")
			a := hs.a
			a.calls.root = a.root
			a.calls.title = "Incoming Calls"
			a.calls.rows = []callRow{{label: "stale"}}
			asked := a.calls.asked
			a.askCallHierarchy(d, outgoing)
			hs.settle()
			if len(a.calls.rows) != 0 || a.calls.asked != asked+1 {
				t.Fatalf("request left %d rows and generation %d", len(a.calls.rows), a.calls.asked)
			}
			if !hs.tt.HasText("No language server available for call hierarchy") {
				t.Fatal("missing no-server message")
			}
			if hs.tt.HasText("INCOMING CALLS") || hs.tt.HasText("stale") {
				t.Fatal("stale call hierarchy remains visible")
			}
		})
	}
}

func TestCallHierarchyUnsupportedServer(t *testing.T) {
	hs := withFakeServer(t)
	a := hs.a
	path := hs.path("calls.fake")
	if err := os.WriteFile(path, []byte("call target\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	a.openFile(path, true)
	serverUp(hs)
	d := a.activeEditor()
	a.askCallHierarchy(d, false)
	hs.until("unsupported call hierarchy message", func() bool {
		return hs.tt.HasText("Call hierarchy is not supported by this language server")
	})
	if len(a.calls.rows) != 0 || hs.tt.HasText("INCOMING CALLS") {
		t.Fatal("unsupported server displayed call hierarchy results")
	}
}
