package main

import (
	"encoding/json"
	"strings"
	"testing"

	"tea/internal/acp"
)

func TestAIChatVerifyReplay(t *testing.T) {
	textSnapshot := func() aiChatSnapshot {
		return aiChatSnapshot{Version: 1, Messages: []aiChatStoredMessage{
			{Role: "user", Text: "hello", UserText: "hello", PromptStatus: "completed", PromptBlocks: []acp.Content{{Type: "text", Text: "hello"}}},
			{Role: "assistant", Text: "world"},
		}}
	}
	textReplay := func() []json.RawMessage {
		return []json.RawMessage{
			json.RawMessage(`{"sessionUpdate":"user_message_chunk","content":{"type":"text","text":"hel"}}`),
			json.RawMessage(`{"sessionUpdate":"user_message_chunk","content":{"type":"text","text":"lo"}}`),
			json.RawMessage(`{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"world"}}`),
		}
	}
	tests := []struct {
		name     string
		snapshot aiChatSnapshot
		replay   []json.RawMessage
		ok       bool
	}{
		{"matching chunks", textSnapshot(), textReplay(), true},
		{"empty chunks around messages", textSnapshot(), []json.RawMessage{
			json.RawMessage(`{"sessionUpdate":"user_message_chunk","content":{"type":"text","text":""}}`),
			json.RawMessage(`{"sessionUpdate":"user_message_chunk","content":{"type":"text","text":"hello"}}`),
			json.RawMessage(`{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":""}}`),
			json.RawMessage(`{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"world"}}`),
			json.RawMessage(`{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":""}}`),
		}, true},
		{"only empty chunks", aiChatSnapshot{Version: 1, Messages: []aiChatStoredMessage{}}, []json.RawMessage{json.RawMessage(`{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":""}}`)}, true},
		{"empty", aiChatSnapshot{Version: 1, Messages: []aiChatStoredMessage{}}, nil, true},
		{"missing replay", textSnapshot(), nil, false},
		{"extra replay", aiChatSnapshot{Version: 1, Messages: []aiChatStoredMessage{}}, textReplay(), false},
	}
	uncertain := textSnapshot()
	uncertain.Messages[0].PromptStatus = "uncertain"
	tests = append(tests, struct {
		name     string
		snapshot aiChatSnapshot
		replay   []json.RawMessage
		ok       bool
	}{"uncertain", uncertain, textReplay(), false})
	unknown := textSnapshot()
	unknown.Messages[0].PromptStatus = ""
	tests = append(tests, struct {
		name     string
		snapshot aiChatSnapshot
		replay   []json.RawMessage
		ok       bool
	}{"unknown status", unknown, textReplay(), false})
	partial := textSnapshot()
	partial.Messages[1].Partial = true
	tests = append(tests, struct {
		name     string
		snapshot aiChatSnapshot
		replay   []json.RawMessage
		ok       bool
	}{"partial", partial, textReplay(), false})
	attachment := textSnapshot()
	attachment.Messages[0].Attachments = []aiChatStoredAttachment{{Path: "file"}}
	tests = append(tests, struct {
		name     string
		snapshot aiChatSnapshot
		replay   []json.RawMessage
		ok       bool
	}{"attachment", attachment, textReplay(), false})
	replayStatus := textReplay()
	replayStatus[0] = json.RawMessage(`{"sessionUpdate":"user_message_chunk","status":"unknown","content":{"type":"text","text":"hel"}}`)
	tests = append(tests, struct {
		name     string
		snapshot aiChatSnapshot
		replay   []json.RawMessage
		ok       bool
	}{"uncomparable replay status", textSnapshot(), replayStatus, false})
	branch := textSnapshot()
	branch.BranchPending = true
	tests = append(tests, struct {
		name     string
		snapshot aiChatSnapshot
		replay   []json.RawMessage
		ok       bool
	}{"branch pending", branch, textReplay(), false})
	mismatch := textSnapshot()
	mismatch.Messages[1].Text = "different"
	tests = append(tests, struct {
		name     string
		snapshot aiChatSnapshot
		replay   []json.RawMessage
		ok       bool
	}{"text mismatch", mismatch, textReplay(), false})
	nontext := []json.RawMessage{json.RawMessage(`{"sessionUpdate":"user_message_chunk","content":{"type":"image","data":"x"}}`)}
	tests = append(tests, struct {
		name     string
		snapshot aiChatSnapshot
		replay   []json.RawMessage
		ok       bool
	}{"non-text replay", textSnapshot(), nontext, false})
	savedNontext := textSnapshot()
	savedNontext.Messages[1].NonText = true
	tests = append(tests, struct {
		name     string
		snapshot aiChatSnapshot
		replay   []json.RawMessage
		ok       bool
	}{"non-text snapshot", savedNontext, textReplay(), false})
	differentOrder := []json.RawMessage{json.RawMessage(`{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"world"}}`), json.RawMessage(`{"sessionUpdate":"user_message_chunk","content":{"type":"text","text":"hello"}}`)}
	tests = append(tests, struct {
		name     string
		snapshot aiChatSnapshot
		replay   []json.RawMessage
		ok       bool
	}{"different order", textSnapshot(), differentOrder, false})
	extraContent := textReplay()
	extraContent[0] = json.RawMessage(`{"sessionUpdate":"user_message_chunk","content":{"type":"text","text":"hel","data":"hidden"}}`)
	tests = append(tests, struct {
		name     string
		snapshot aiChatSnapshot
		replay   []json.RawMessage
		ok       bool
	}{"uncomparable content", textSnapshot(), extraContent, false})
	toolContent := textSnapshot()
	toolContent.Messages = append(toolContent.Messages, aiChatStoredMessage{Role: "tool", Fields: map[string]json.RawMessage{"content": json.RawMessage(`[{"type":"diff"}]`)}})
	tests = append(tests, struct {
		name     string
		snapshot aiChatSnapshot
		replay   []json.RawMessage
		ok       bool
	}{"uncomparable tool content", toolContent, textReplay(), false})
	unknownReplay := []json.RawMessage{json.RawMessage(`{"sessionUpdate":"vendor_custom"}`)}
	tests = append(tests, struct {
		name     string
		snapshot aiChatSnapshot
		replay   []json.RawMessage
		ok       bool
	}{"unknown replay", aiChatSnapshot{Version: 1, Messages: []aiChatStoredMessage{}}, unknownReplay, false})
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			reason := aiChatVerifyReplay(tt.snapshot, "session", tt.replay)
			if (reason == "") != tt.ok {
				t.Fatalf("reason=%q, want match=%v", reason, tt.ok)
			}
		})
	}
}

func TestAIChatReplayWarning(t *testing.T) {
	snapshot := aiChatSnapshot{Version: 1, Messages: []aiChatStoredMessage{{Role: "user", Text: "hello", PromptStatus: "uncertain"}}}
	warning := aiChatReplayWarning(snapshot, "session", nil)
	if !strings.Contains(warning, "context may differ") || !strings.Contains(warning, "delivery or completion is unconfirmed") {
		t.Fatalf("warning does not explain uncertainty: %q", warning)
	}
	// Other uncomparable content must not hide an uncertain prompt.
	snapshot.Messages = append([]aiChatStoredMessage{{Role: "assistant", NonText: true}}, snapshot.Messages...)
	warning = aiChatReplayWarning(snapshot, "session", nil)
	if !strings.Contains(warning, "non-text") || !strings.Contains(warning, "delivery or completion is unconfirmed") {
		t.Fatalf("warning lost details: %q", warning)
	}
	if warning := aiChatReplayWarning(aiChatSnapshot{Version: 1, Messages: []aiChatStoredMessage{}}, "session", nil); warning != "" {
		t.Fatalf("matching empty history warned: %q", warning)
	}
}

func TestAIChatBufferedMetadataPreservesSnapshot(t *testing.T) {
	chat := aiChat{messages: []aiChatMessage{{role: "assistant", text: "saved"}}}
	updates := []json.RawMessage{
		json.RawMessage(`{"sessionUpdate":"current_mode_update"}`),
		json.RawMessage(`{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"saved"}}`),
	}
	if !aiChatApplyBufferedMetadata(&chat, updates) {
		t.Fatal("ambiguous replay was not reported")
	}
	if len(chat.messages) != 1 || chat.messages[0].text != "saved" || len(chat.rawUpdates) != 0 {
		t.Fatalf("buffered replay changed snapshot: %+v, updates=%+v", chat.messages, chat.rawUpdates)
	}
}

func TestAIChatBufferedUpdatesComparable(t *testing.T) {
	if !aiChatBufferedUpdatesComparable([]json.RawMessage{json.RawMessage(`{"sessionUpdate":"current_mode_update"}`)}) {
		t.Fatal("metadata rejected")
	}
	if aiChatBufferedUpdatesComparable([]json.RawMessage{json.RawMessage(`{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"late"}}`)}) {
		t.Fatal("ambiguous message accepted")
	}
}
