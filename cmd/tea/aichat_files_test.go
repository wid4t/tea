package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"mayoi/locales"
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
	a.index = nil
	a.indexRead.Invalidate()
	hs.settle()
	if err := tt.Click(locales.AIChatPlaceholder()); err != nil {
		t.Fatal(err)
	}
	tt.Type("@")
	hs.settle()
	if !a.aiChatState.picker.open {
		t.Fatal("typing @ did not open the file picker")
	}
	hs.until("AI chat workspace index", func() bool { return a.index != nil })
	tt.Type("main.go")
	hs.settle()
	if !a.aiChatState.picker.open || a.aiChatState.picker.query != "main.go" || !tt.HasText("main.go") {
		t.Fatalf("file picker did not show the match: %+v, %q", a.aiChatState.picker, tt.Texts())
	}
	hs.key(0, ui.KeyEnter)
	if len(a.aiChatState.attachments) != 1 || a.aiChatState.attachments[0].path != "main.go" {
		t.Fatalf("file not attached: %+v", a.aiChatState.attachments)
	}
}

func TestAIChatAttachmentAllowsValidUnindexedFile(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "unindexed.go")
	if err := os.WriteFile(path, []byte("package main\n"), 0600); err != nil {
		t.Fatal(err)
	}
	a := &app{root: root}
	a.aiChatState.attachments = []aiChatAttachment{{root: root, path: "unindexed.go"}}
	blocks, err := a.aiChatPromptBlocks("inspect this")
	if err != nil || len(blocks) != 2 {
		t.Fatalf("valid unindexed attachment rejected: blocks=%v err=%v", blocks, err)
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
	a := &app{root: root, index: []string{"a #.go"}}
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
