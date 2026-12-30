package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestInlineTransformSelectionAndShortcut(t *testing.T) {
	hs, d := editHarness(t, "transform.txt", "aébc")
	a := hs.a
	a.openInlineTransform(nil)
	if a.inlineTransform != nil {
		t.Fatal("nil editor opened transform")
	}
	hs.place(d, 1, 1)
	a.openInlineTransform(d)
	if a.inlineTransform != nil {
		t.Fatal("empty selection opened transform")
	}
	hs.place(d, 3, 1)
	d.cursors = []cursor{{1, 2, -1}}
	a.openInlineTransform(d)
	if a.inlineTransform != nil {
		t.Fatal("multiple cursors opened transform")
	}
	d.cursors = nil
	d.offline = true
	a.openInlineTransform(d)
	d.offline = false
	if a.inlineTransform != nil {
		t.Fatal("locked editor opened transform")
	}
	hs.key(ui.Ctrl, ui.KeyI)
	tr := a.inlineTransform
	if tr == nil {
		t.Fatal("Ctrl+I did not open transform")
	}
	if tr.ed != d || tr.start != 1 || tr.end != 3 || tr.source != "éb" || tr.version != d.buf.Version() {
		t.Fatalf("selection snapshot: %+v", tr)
	}
	hs.key(0, ui.KeyEscape)
	if a.inlineTransform != nil {
		t.Fatal("Escape did not close transform")
	}
}

func TestInlineTransformApplyUndo(t *testing.T) {
	hs, d := editHarness(t, "transform.txt", "aébc")
	hs.place(d, 3, 1)
	hs.a.openInlineTransform(d)
	tr := hs.a.inlineTransform
	tr.result, tr.ready = "猫🙂", true
	hs.a.applyInlineTransform(tr)
	hs.settle()
	expectText(t, d, "a猫🙂c")
	expectSel(t, d, 3, 3)
	if hs.a.inlineTransform != nil {
		t.Fatal("apply did not close transform")
	}
	if !d.undo() {
		t.Fatal("apply was not undoable")
	}
	expectText(t, d, "aébc")
	expectSel(t, d, 3, 1)
}

func TestInlineTransformRejectsStaleBuffer(t *testing.T) {
	for _, phase := range []string{"send", "apply"} {
		t.Run(phase, func(t *testing.T) {
			hs, d := editHarness(t, "transform.txt", "abcdef")
			hs.place(d, 1, 3)
			hs.a.openInlineTransform(d)
			tr := hs.a.inlineTransform
			tr.instruction, tr.result, tr.ready = "rewrite", "X", true
			d.buf.Replace(5, 6, "Z")
			if phase == "send" {
				hs.a.sendInlineTransform(tr)
				if tr.err != "Document changed. Close and select the text again." || tr.busy {
					t.Fatalf("send stale state: %+v", tr)
				}
			} else {
				hs.a.applyInlineTransform(tr)
				if tr.err != "Document changed or is no longer active. Close and select the text again." || tr.ready {
					t.Fatalf("apply stale state: %+v", tr)
				}
			}
			expectText(t, d, "abcdeZ")
		})
	}
}

func TestInlineTransformQueuedApplyInvalidation(t *testing.T) {
	for _, action := range []string{"edit", "cancel"} {
		t.Run(action, func(t *testing.T) {
			hs, d := editHarness(t, "transform.txt", "abcdef")
			hs.place(d, 1, 3)
			hs.a.openInlineTransform(d)
			tr := hs.a.inlineTransform
			tr.result, tr.ready = "X", true
			hs.a.applyInlineTransform(tr)
			if action == "edit" {
				d.buf.Replace(5, 6, "Z")
			} else {
				hs.a.closeInlineTransform()
			}
			hs.settle()
			if action == "edit" {
				expectText(t, d, "abcdeZ")
				if tr.ready || tr.err != "Document changed or is no longer active. Close and select the text again." {
					t.Fatalf("queued apply stale state: %+v", tr)
				}
			} else {
				expectText(t, d, "abcdef")
				if hs.a.inlineTransform != nil {
					t.Fatal("cancelled transform reopened")
				}
			}
		})
	}
}

func TestInlineTransformCancel(t *testing.T) {
	hs, d := editHarness(t, "transform.txt", "original")
	hs.place(d, 0, 8)
	hs.a.openInlineTransform(d)
	tr := hs.a.inlineTransform
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	tr.cancel, tr.busy = cancel, true
	hs.a.closeInlineTransform()
	if ctx.Err() != context.Canceled || hs.a.inlineTransform != nil || !d.focusNext {
		t.Fatal("close did not cancel request and restore focus")
	}
	tr.ready, tr.result = true, "late result"
	hs.a.applyInlineTransform(tr)
	expectText(t, d, "original")
}

func TestInlineTransformEmptyACPHelper(t *testing.T) {
	if os.Getenv("TEA_INLINE_EMPTY_HELPER") != "1" {
		return
	}
	scanner := bufio.NewScanner(os.Stdin)
	for scanner.Scan() {
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		if json.Unmarshal(scanner.Bytes(), &req) != nil {
			os.Exit(2)
		}
		var result string
		switch req.Method {
		case "initialize":
			result = `{"protocolVersion":1,"agentInfo":{"name":"fake","version":"1"},"agentCapabilities":{}}`
		case "session/new":
			result = `{"sessionId":"s"}`
		case "session/prompt":
			result = `{"stopReason":"end_turn"}`
		default:
			continue
		}
		fmt.Fprintf(os.Stdout, "{\"jsonrpc\":\"2.0\",\"id\":%s,\"result\":%s}\n", req.ID, result)
	}
	os.Exit(0)
}

func TestInlineTransformEmptyResultRejected(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	config := aiChatConfig{
		command: os.Args[0],
		args:    []string{"-test.run=^TestInlineTransformEmptyACPHelper$"},
		cwd:     t.TempDir(),
		env:     map[string]string{"TEA_INLINE_EMPTY_HELPER": "1"},
	}
	result, err := aiCommitPrompt(ctx, config, "transform")
	if result != "" || err == nil || err.Error() != "acp: empty commit message" {
		t.Fatalf("empty result = %q, error = %v", result, err)
	}
}
