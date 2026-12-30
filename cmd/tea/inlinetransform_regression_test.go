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

func TestInlineTransformProviderModelSelection(t *testing.T) {
	hs, d := editHarness(t, "transform.txt", "original")
	a := hs.a
	definition := json.RawMessage(`{"type":"custom","default_config_options":{"model":"fallback"}}`)
	a.settings.Prefs.AgentACP = map[string]json.RawMessage{"one": definition, "two": definition}
	a.settings.Prefs.DefaultProvider = "one"
	a.settings.Prefs.DefaultModel = map[string]string{"one": "first", "two": "second", "other": "keep"}
	hs.place(d, 0, 8)
	a.openInlineTransform(d)
	tr := a.inlineTransform
	if tr.provider != "one" || tr.model != "first" {
		t.Fatalf("initial provider/model = %q/%q", tr.provider, tr.model)
	}
	tr.actualModel = "agent-one"
	hs.settle()
	if err := hs.tt.Click("Provider: one"); err != nil {
		t.Fatal(err)
	}
	hs.settle()
	if err := hs.tt.Click("two"); err != nil {
		t.Fatal(err)
	}
	hs.settle()
	if tr.provider != "two" || tr.model != "second" || tr.actualModel != "" || a.settings.Prefs.DefaultProvider != "two" {
		t.Fatalf("provider/model/actual = %q/%q/%q, saved provider = %q", tr.provider, tr.model, tr.actualModel, a.settings.Prefs.DefaultProvider)
	}

	tr.choices = []aiChatModelChoice{{name: "Second model", value: "second"}, {name: "New model", value: "new"}}
	tr.ready = true
	old := a.settings.Prefs.DefaultModel
	hs.settle()
	if err := hs.tt.Click("Model: Second model"); err != nil {
		t.Fatal(err)
	}
	hs.settle()
	if err := hs.tt.Click("New model"); err != nil {
		t.Fatal(err)
	}
	hs.settle()
	if tr.model != "new" || tr.ready || a.settings.Prefs.DefaultModel["two"] != "new" || a.settings.Prefs.DefaultModel["one"] != "first" || a.settings.Prefs.DefaultModel["other"] != "keep" || old["two"] != "second" {
		t.Fatalf("model = %q, ready = %v, saved = %v, original = %v", tr.model, tr.ready, a.settings.Prefs.DefaultModel, old)
	}
	a.closeInlineTransform()
	a.openInlineTransform(d)
	if tr = a.inlineTransform; tr.provider != "two" || tr.model != "new" {
		t.Fatalf("restored provider/model = %q/%q", tr.provider, tr.model)
	}
}

func TestInlineTransformActualModelSelection(t *testing.T) {
	hs, d := editHarness(t, "transform.txt", "original")
	a := hs.a
	a.settings.Prefs.AgentACP = map[string]json.RawMessage{"one": json.RawMessage(`{"type":"custom"}`)}
	hs.place(d, 0, 8)
	a.openInlineTransform(d)
	tr := a.inlineTransform
	tr.actualModel = "agent-default"
	tr.choices = []aiChatModelChoice{{name: "Agent model", value: "agent-default"}, {name: "Chosen model", value: "chosen"}}
	hs.settle()
	if tr.model != "" || len(a.settings.Prefs.DefaultModel) != 0 {
		t.Fatalf("agent model became a preference: model=%q, saved=%v", tr.model, a.settings.Prefs.DefaultModel)
	}
	if err := hs.tt.Click("Model: Agent model"); err != nil {
		t.Fatal(err)
	}
	hs.settle()
	if err := hs.tt.Click("Chosen model"); err != nil {
		t.Fatal(err)
	}
	hs.settle()
	if tr.model != "chosen" || tr.actualModel != "agent-default" || a.settings.Prefs.DefaultModel["one"] != "chosen" {
		t.Fatalf("selected=%q actual=%q saved=%v", tr.model, tr.actualModel, a.settings.Prefs.DefaultModel)
	}
	if err := hs.tt.Click("Model: Chosen model"); err != nil {
		t.Fatal(err)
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
	if err := scanner.Err(); err != nil {
		os.Exit(2)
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
