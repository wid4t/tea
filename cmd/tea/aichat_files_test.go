package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"tea/locales"
)

func TestAIChatMention(t *testing.T) {
	for _, tc := range []struct {
		text  string
		caret int
		start int
		query string
		ok    bool
	}{
		{"hello @src/file end", 15, 6, "src/file", true},
		{"é @a", 4, 2, "a", true},
		{"email@example", 13, 0, "", false},
		{"hello @foo bar", 14, 0, "", false},
	} {
		start, query, ok := aiChatMention(tc.text, tc.caret)
		if start != tc.start || query != tc.query || ok != tc.ok {
			t.Errorf("%q: got %d %q %v", tc.text, start, query, ok)
		}
	}
}

func TestAIChatFilePickerIndexesOnMention(t *testing.T) {
	hs := newHarness(t, true)
	a, tt := hs.a, hs.tt
	a.aiChatState.attempted = true
	a.aiChatState.config = a.aiChatConfig()
	a.window.AIPanelOpen = true
	a.aiChatFiles = nil
	a.aiChatFilesKey = ""
	hs.settle()
	if err := tt.Click(locales.AiChatPlaceholder()); err != nil {
		t.Fatal(err)
	}
	tt.Type("@")
	hs.settle()
	if !a.aiChatState.picker.open {
		t.Fatal("typing @ did not open the file picker")
	}
	hs.until("AI chat workspace index", func() bool { return a.aiChatFiles != nil })
	tt.Type("main.go")
	hs.settle()
	if !a.aiChatState.picker.open || a.aiChatState.picker.query != "main.go" || !tt.HasText("main.go") {
		t.Fatalf("file picker did not show the match: %+v, %q", a.aiChatState.picker, tt.Texts())
	}
	popup, ok := tt.Find("AI Chat file suggestions")
	if !ok {
		t.Fatal("file suggestions popup not found")
	}
	input, ok := tt.Find(locales.AiChatPlaceholder())
	if !ok {
		t.Fatal("chat input not found")
	}
	if popup.W <= 0 || popup.H <= 0 || popup.Y+popup.H > input.Y || popup.X != input.X {
		t.Fatalf("file suggestions not aligned above input: popup=%+v input=%+v", popup, input)
	}
	file, ok := tt.Find("main.go")
	if !ok {
		t.Fatal("file suggestion not found")
	}
	if file.X < popup.X || file.X > popup.X+20 {
		t.Fatalf("file suggestion not left aligned: file=%+v popup=%+v", file, popup)
	}
	hs.key(0, ui.KeyEnter)
	if len(a.aiChatState.attachments) != 1 || a.aiChatState.attachments[0].path != "main.go" {
		t.Fatalf("file not attached: %+v", a.aiChatState.attachments)
	}
}

func TestAIChatFilePickerArrowNavigation(t *testing.T) {
	hs := newHarness(t, true)
	a, tt := hs.a, hs.tt
	a.aiChatState.attempted = true
	a.aiChatState.config = a.aiChatConfig()
	a.window.AIPanelOpen = true
	hs.settle()
	a.aiChatFiles = []aiChatFileChoice{
		{root: a.root, path: "main.go", label: "main.go"},
		{root: a.root, path: "README.md", label: "README.md"},
	}
	a.aiChatFilesKey = a.aiChatWorkspaceKey()
	if err := tt.Click(locales.AiChatPlaceholder()); err != nil {
		t.Fatal(err)
	}
	tt.Type("@")
	hs.settle()
	choices := a.aiChatFileChoices()
	if len(choices) != 2 {
		t.Fatalf("expected two choices, got %v", choices)
	}
	check := func(want int) {
		t.Helper()
		picker := a.aiChatState.picker
		if !picker.open || picker.selected != want || picker.start != 0 || picker.end != 1 || picker.query != "" || a.aiChatState.input != "@" {
			t.Fatalf("picker or caret changed: picker=%+v input=%q, want selection %d", picker, a.aiChatState.input, want)
		}
	}
	check(0)
	for _, step := range []struct {
		key  ui.Key
		want int
	}{
		{ui.KeyUp, 0},
		{ui.KeyDown, 1},
		{ui.KeyDown, 1},
		{ui.KeyUp, 0},
		{ui.KeyDown, 1},
	} {
		hs.key(0, step.key)
		check(step.want)
	}
	hs.key(0, ui.KeyEnter)
	if a.aiChatState.picker.open || len(a.aiChatState.attachments) != 1 || a.aiChatState.attachments[0].path != choices[1].path {
		t.Fatalf("highlighted file not attached: picker=%+v attachments=%+v, want %+v", a.aiChatState.picker, a.aiChatState.attachments, choices[1])
	}
}

func TestAIChatFilePickerIndexesAdditionalRoots(t *testing.T) {
	hs := newHarness(t, true)
	a, tt := hs.a, hs.tt
	additional := filepath.Join(t.TempDir(), "ProjectB")
	if err := os.MkdirAll(filepath.Join(additional, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(additional, "src", "extra.go"), []byte("package extra\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	a.window.AdditionalRoots = []string{additional}
	a.aiChatState.attempted = true
	a.aiChatState.config = a.aiChatConfig()
	a.window.AIPanelOpen = true
	hs.settle()
	if err := tt.Click(locales.AiChatPlaceholder()); err != nil {
		t.Fatal(err)
	}
	tt.Type("@extra.go")
	hs.until("additional workspace AI chat index", func() bool {
		return a.aiChatFilesKey == a.aiChatWorkspaceKey() && tt.HasText("ProjectB/src/extra.go")
	})
	hs.key(0, ui.KeyEnter)
	if len(a.aiChatState.attachments) != 1 {
		t.Fatalf("additional file not attached: %+v", a.aiChatState.attachments)
	}
	item := a.aiChatState.attachments[0]
	if item.root != additional || item.path != filepath.ToSlash(filepath.Join("src", "extra.go")) {
		t.Fatalf("attached %+v, want root %q", item, additional)
	}
}

func TestAIChatAttachmentAllowsValidUnindexedFile(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "unindexed.go")
	if err := os.WriteFile(path, []byte("package main\n"), 0600); err != nil {
		t.Fatal(err)
	}
	a := &app{aiChatState: &aiChat{}, root: root}
	a.aiChatState.attachments = []aiChatAttachment{{root: root, path: "unindexed.go"}}
	blocks, err := a.aiChatPromptBlocks("inspect this")
	if err != nil || len(blocks) != 2 {
		t.Fatalf("valid unindexed attachment rejected: blocks=%v err=%v", blocks, err)
	}
}

func TestAIChatAdditionalRootAttachmentSecurity(t *testing.T) {
	hs := newHarness(t, false)
	root := t.TempDir()
	outside := t.TempDir()
	file := filepath.Join(root, "context.go")
	outsideFile := filepath.Join(outside, "outside.go")
	for _, path := range []string{file, outsideFile} {
		if err := os.WriteFile(path, []byte("package main\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	a := hs.a
	a.window.AdditionalRoots = []string{root}
	item := aiChatAttachment{root: root, path: "context.go", lineStart: 1, lineEnd: 1}
	if _, err := a.aiChatPromptBlocksFor("inspect", []aiChatAttachment{item}); err != nil {
		t.Fatalf("registered additional root rejected: %v", err)
	}
	unregistered := aiChatAttachment{root: outside, path: "outside.go"}
	if _, err := a.aiChatPromptBlocksFor("inspect", []aiChatAttachment{unregistered}); err == nil {
		t.Fatal("unregistered root accepted")
	}
	escape, err := filepath.Rel(root, outsideFile)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.aiChatPromptBlocksFor("inspect", []aiChatAttachment{{root: root, path: escape}}); err == nil {
		t.Fatal("attachment escaping additional root accepted")
	}
	a.sendSelectionToAIChat(outsideFile, 1, 1)
	if len(a.aiChatState.attachments) != 0 {
		t.Fatalf("unregistered root selection attached: %+v", a.aiChatState.attachments)
	}
	a.window.AdditionalRoots = nil
	if _, err := a.aiChatPromptBlocksFor("inspect", []aiChatAttachment{item}); err == nil {
		t.Fatal("removed additional root accepted")
	}
}

func TestAIChatAdditionalRootAttachmentRejectsSymlinkEscape(t *testing.T) {
	hs := newHarness(t, false)
	root := t.TempDir()
	outside := filepath.Join(t.TempDir(), "outside.go")
	if err := os.WriteFile(outside, []byte("package main\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "link.go")); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	hs.a.window.AdditionalRoots = []string{root}
	item := aiChatAttachment{root: root, path: "link.go"}
	if _, err := hs.a.aiChatPromptBlocksFor("inspect", []aiChatAttachment{item}); err == nil {
		t.Fatal("symlink escaping additional root accepted")
	}
	hs.a.sendSelectionToAIChat(filepath.Join(root, "link.go"), 1, 1)
	if len(hs.a.aiChatState.attachments) != 0 {
		t.Fatalf("symlink selection attached: %+v", hs.a.aiChatState.attachments)
	}
}

func TestAIChatPromptTextScopesEditorSelection(t *testing.T) {
	got := aiChatPromptText("refactor this", []aiChatAttachment{{path: "internal/acp/acp.go", lineStart: 58, lineEnd: 63}})
	if !strings.Contains(got, "internal/acp/acp.go lines 58-63") || !strings.Contains(got, "selected range is the requested scope") {
		t.Fatalf("selection scope missing from prompt: %q", got)
	}
}

func TestAIChatFilePromptBlocks(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "a #.go"), []byte("private content"), 0600); err != nil {
		t.Fatal(err)
	}
	a := &app{aiChatState: &aiChat{}, root: root, index: []string{"a #.go"}}
	a.aiChatState.attachments = []aiChatAttachment{{root: root, path: "a #.go"}}
	blocks, err := a.aiChatPromptBlocks("hello")
	if err != nil || len(blocks) != 2 {
		t.Fatalf("blocks=%v err=%v", blocks, err)
	}
	if !strings.HasPrefix(blocks[0].Text, "hello\n\nAttached AI Chat context") || !strings.Contains(blocks[0].Text, "a #.go") || blocks[1].Type != "resource_link" || !strings.HasPrefix(blocks[1].URI, "file://") || !strings.Contains(blocks[1].URI, "%23") || blocks[1].Text != "" {
		t.Fatalf("unexpected blocks: %#v", blocks)
	}
	for _, item := range []aiChatAttachment{{root: root, path: "../outside"}, {root: "/ssh:host/tmp", path: "file"}, {root: root, path: "missing"}} {
		a.aiChatState.attachments = []aiChatAttachment{item}
		if _, err := a.aiChatPromptBlocks("hello"); err == nil {
			t.Errorf("accepted %#v", item)
		}
	}
}
