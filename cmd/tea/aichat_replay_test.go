package main

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestAIChatReplayMessageChunks(t *testing.T) {
	var chat aiChat
	for _, update := range []string{
		`{"sessionUpdate":"user_message_chunk","messageId":"u1","content":{"type":"text","text":"Hello"}}`,
		`{"sessionUpdate":"user_message_chunk","messageId":"u1","content":{"type":"text","text":" there"}}`,
		`{"sessionUpdate":"agent_message_chunk","messageId":"a1","content":{"type":"text","text":"Hi"}}`,
		`{"sessionUpdate":"agent_message_chunk","messageId":"a1","content":{"type":"text","text":"!"}}`,
		`{"sessionUpdate":"user_message_chunk","messageId":"u2","content":{"type":"text","text":"Next"}}`,
		`{"sessionUpdate":"agent_message_chunk","messageId":"a2","content":{"type":"text","text":"Done"}}`,
	} {
		chat.aiChatUpdate(json.RawMessage(update))
	}
	// Session loading finalizes all replayed messages after reducing updates.
	for i := range chat.messages {
		chat.messages[i].partial = false
	}
	want := []aiChatMessage{
		{role: "user", id: "u1", text: "Hello there"},
		{role: "assistant", id: "a1", text: "Hi!"},
		{role: "user", id: "u2", text: "Next"},
		{role: "assistant", id: "a2", text: "Done"},
	}
	if !reflect.DeepEqual(chat.messages, want) {
		t.Fatalf("replayed messages = %#v, want %#v", chat.messages, want)
	}
}

func TestAIChatReplayUnsupportedContent(t *testing.T) {
	for _, tc := range []struct {
		name    string
		content string
		want    string
	}{
		{"image", `{"type":"image","data":"abc","mimeType":"image/png"}`, "[Unsupported content: image]"},
		{"missing type", `{"data":"abc"}`, "[Unsupported or invalid content]"},
		{"missing text", `{"type":"text"}`, "[Unsupported or invalid content]"},
		{"null text", `{"type":"text","text":null}`, "[Unsupported or invalid content]"},
		{"invalid text", `{"type":"text","text":42}`, "[Unsupported or invalid content]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var chat aiChat
			chat.aiChatUpdate(json.RawMessage(`{"sessionUpdate":"user_message_chunk","messageId":"u1","content":{"type":"text","text":"See "}}`))
			chat.aiChatUpdate(json.RawMessage(`{"sessionUpdate":"user_message_chunk","messageId":"u1","content":` + tc.content + `}`))
			chat.aiChatUpdate(json.RawMessage(`{"sessionUpdate":"user_message_chunk","messageId":"u1","content":{"type":"text","text":" please"}}`))
			want := []aiChatMessage{{role: "user", id: "u1", text: "See " + tc.want + " please", partial: true, nonText: true}}
			if !reflect.DeepEqual(chat.messages, want) {
				t.Fatalf("replayed messages = %#v, want %#v", chat.messages, want)
			}
		})
	}
}

func TestAIChatReplayEditRejectsUnreconstructableContext(t *testing.T) {
	for _, tc := range []struct {
		name    string
		updates []string
		index   int
		wantErr string
	}{
		{
			name:    "edited user message contains non-text",
			updates: []string{`{"sessionUpdate":"user_message_chunk","content":{"type":"image"}}`},
			wantErr: "AI Chat: cannot edit this message because earlier conversation content cannot be reconstructed safely",
		},
		{
			name: "earlier agent message contains non-text",
			updates: []string{
				`{"sessionUpdate":"user_message_chunk","content":{"type":"text","text":"First"}}`,
				`{"sessionUpdate":"agent_message_chunk","content":{"type":"audio"}}`,
				`{"sessionUpdate":"user_message_chunk","content":{"type":"text","text":"Second"}}`,
			},
			index:   2,
			wantErr: "AI Chat: cannot edit this message because earlier conversation content cannot be reconstructed safely",
		},
		{
			name: "later non-text does not block earlier edit",
			updates: []string{
				`{"sessionUpdate":"user_message_chunk","content":{"type":"text","text":"First"}}`,
				`{"sessionUpdate":"agent_message_chunk","content":{"type":"image"}}`,
			},
			wantErr: "AI Chat: session unavailable; reconnect before editing",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := &app{aiChatState: &aiChat{}}
			chat := a.aiChatState
			for _, update := range tc.updates {
				chat.aiChatUpdate(json.RawMessage(update))
			}
			for i := range chat.messages {
				chat.messages[i].partial = false
			}
			before := append([]aiChatMessage(nil), chat.messages...)
			chat.editing, chat.editIndex, chat.editText = true, tc.index, "replacement"

			a.saveAIChatEdit()

			if chat.err != tc.wantErr || !chat.editing || chat.starting || chat.sending || !reflect.DeepEqual(chat.messages, before) {
				t.Fatalf("edit changed replayed conversation: err=%q, editing=%v, starting=%v, sending=%v, messages=%#v", chat.err, chat.editing, chat.starting, chat.sending, chat.messages)
			}
		})
	}
}
