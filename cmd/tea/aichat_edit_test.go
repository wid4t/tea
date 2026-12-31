package main

import (
	"reflect"
	"testing"

	"tea/internal/acp"
)

func TestAIChatEditSaveGuards(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*aiChat)
	}{
		{"not editing", func(c *aiChat) { c.editing = false }},
		{"empty text", func(c *aiChat) { c.editText = " \n\t" }},
		{"sending", func(c *aiChat) { c.sending = true }},
		{"starting", func(c *aiChat) { c.starting = true }},
		{"configuring", func(c *aiChat) { c.configuring = true }},
		{"negative index", func(c *aiChat) { c.editIndex = -1 }},
		{"index past end", func(c *aiChat) { c.editIndex = len(c.messages) }},
		{"assistant message", func(c *aiChat) { c.editIndex = 1 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := &app{aiChatState: &aiChat{}}
			chat := a.aiChatState
			chat.messages = []aiChatMessage{{role: "user", text: "original"}, {role: "assistant", text: "answer"}}
			chat.editing, chat.editText = true, "replacement"
			chat.err = "unchanged"
			tc.change(chat)
			before := append([]aiChatMessage(nil), chat.messages...)
			editing, index, text := chat.editing, chat.editIndex, chat.editText
			starting, sending, configuring := chat.starting, chat.sending, chat.configuring

			a.saveAIChatEdit()

			if !reflect.DeepEqual(chat.messages, before) || chat.editing != editing || chat.editIndex != index || chat.editText != text || chat.starting != starting || chat.sending != sending || chat.configuring != configuring || chat.err != "unchanged" {
				t.Fatalf("guard changed chat state: %+v", chat)
			}
		})
	}
}

func TestAIChatEditSaveRequiresSession(t *testing.T) {
	for _, tc := range []struct {
		name   string
		client *acp.Client
		sid    string
	}{
		{"no client", nil, "session"},
		{"no session", &acp.Client{}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := &app{aiChatState: &aiChat{}}
			chat := a.aiChatState
			chat.client, chat.session = tc.client, tc.sid
			chat.messages = []aiChatMessage{{role: "user", text: "original"}}
			chat.editing, chat.editText = true, "replacement"

			a.saveAIChatEdit()

			if chat.err != "AI Chat: session unavailable; reconnect before editing" || !chat.editing || chat.starting || chat.messages[0].text != "original" || chat.session != tc.sid {
				t.Fatalf("unexpected chat state: %+v", chat)
			}
		})
	}
}

func TestAIChatEditSaveRejectsMissingOriginalAttachment(t *testing.T) {
	root := t.TempDir()
	a := &app{aiChatState: &aiChat{}, root: root}
	chat := a.aiChatState
	chat.client, chat.session = &acp.Client{}, "session"
	chat.messages = []aiChatMessage{{role: "user", text: "original", attachments: []aiChatAttachment{{root: root, path: "missing.go"}}}}
	chat.editing, chat.editText = true, "replacement"

	a.saveAIChatEdit()

	if chat.err == "" || !chat.editing || chat.starting || chat.sending || chat.session != "session" || chat.messages[0].text != "original" {
		t.Fatalf("missing attachment changed conversation: %+v", chat)
	}
}

func TestAIChatEditCancel(t *testing.T) {
	hs := newHarness(t, true)
	a, tt := hs.a, hs.tt
	chat := a.aiChatState
	chat.attempted = true
	chat.config = a.aiChatConfig()
	chat.messages = []aiChatMessage{{role: "user", text: "display text", userText: "original prompt"}, {role: "assistant", text: "answer"}}
	a.window.AIPanelOpen = true
	hs.settle()

	if err := tt.Click("Edit message"); err != nil {
		t.Fatal(err)
	}
	hs.settle()
	if !chat.editing || chat.editIndex != 0 || chat.editText != "original prompt" {
		t.Fatalf("edit did not load original prompt: %+v", chat)
	}
	chat.editText = "changed"
	if err := tt.Click("Cancel"); err != nil {
		t.Fatal(err)
	}
	hs.settle()
	if chat.editing || len(chat.messages) != 2 || chat.messages[0].text != "display text" || chat.messages[0].userText != "original prompt" || chat.messages[1].text != "answer" {
		t.Fatalf("cancel changed conversation: %+v", chat)
	}
}
