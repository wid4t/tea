package main

import (
	"context"
	"encoding/json"
	"testing"

	sdk "github.com/coder/acp-go-sdk"
)

func TestAIChatPermissionChoices(t *testing.T) {
	for _, tc := range []struct{ label, want string }{
		{"Allow (allow_once)", "yes"},
		{"Reject (reject_once)", "no"},
	} {
		t.Run(tc.want, func(t *testing.T) {
			hs := newHarness(t, true)
			a := hs.a
			chat := a.aiChatState
			chat.attempted = true
			chat.config = a.aiChatConfig()
			var req sdk.RequestPermissionRequest
			if err := json.Unmarshal([]byte(`{"sessionId":"s","options":[{"optionId":"yes","name":"Allow","kind":"allow_once"},{"optionId":"no","name":"Reject","kind":"reject_once"}]}`), &req); err != nil {
				t.Fatal(err)
			}
			permission := &aiChatPermission{request: req, ctx: context.Background(), result: make(chan sdk.PermissionOptionId, 1)}
			chat.permissions = []*aiChatPermission{permission}
			a.window.AIPanelOpen = true
			hs.settle()
			if !hs.tt.HasText("Tool permission requested") {
				t.Fatal("permission prompt missing")
			}
			if err := hs.tt.Click(tc.label); err != nil {
				t.Fatal(err)
			}
			hs.settle()
			select {
			case got := <-permission.result:
				if string(got) != tc.want {
					t.Fatalf("choice = %q, want %q", got, tc.want)
				}
			default:
				t.Fatal("choice not delivered")
			}
			if len(chat.permissions) != 0 {
				t.Fatal("answered permission remains visible")
			}
		})
	}
}

func TestAIChatPermissionCancelledContext(t *testing.T) {
	hs := newHarness(t, true)
	a := hs.a
	chat := a.aiChatState
	chat.attempted = true
	chat.config = a.aiChatConfig()
	var req sdk.RequestPermissionRequest
	if err := json.Unmarshal([]byte(`{"sessionId":"s","options":[{"optionId":"yes","name":"Allow","kind":"allow_once"}]}`), &req); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	permission := &aiChatPermission{request: req, ctx: ctx, result: make(chan sdk.PermissionOptionId, 1)}
	chat.permissions = []*aiChatPermission{permission}
	a.window.AIPanelOpen = true
	hs.settle()
	if err := hs.tt.Click("Allow (allow_once)"); err != nil {
		t.Fatal(err)
	}
	hs.settle()
	select {
	case got := <-permission.result:
		t.Fatalf("cancelled permission accepted choice %q", got)
	default:
	}
}

func TestAIChatCancelPermissions(t *testing.T) {
	hs := newHarness(t, true)
	a := hs.a
	chat := a.aiChatState
	first := &aiChatPermission{result: make(chan sdk.PermissionOptionId, 1)}
	second := &aiChatPermission{result: make(chan sdk.PermissionOptionId, 1)}
	answered := &aiChatPermission{result: make(chan sdk.PermissionOptionId, 1)}
	answered.result <- "yes"
	chat.permissions = []*aiChatPermission{first, second, answered}
	chat.permissionsOpen = true
	epoch := chat.permissionEpoch
	a.cancelAIChatPermissions()
	if len(chat.permissions) != 0 || chat.permissionsOpen || chat.permissionEpoch != epoch+1 {
		t.Fatal("permission state not invalidated")
	}
	for _, p := range []*aiChatPermission{first, second} {
		select {
		case got := <-p.result:
			if got != "" {
				t.Fatalf("cancel choice = %q", got)
			}
		default:
			t.Fatal("permission not cancelled")
		}
	}
	if got := <-answered.result; got != "yes" {
		t.Fatalf("existing answer overwritten: %q", got)
	}
}

func TestAIChatHandlerRoutesUpdatesToOrigin(t *testing.T) {
	hs := newHarness(t, true)
	a := hs.a
	origin := &aiChat{gen: 10}
	handlers := a.aiChatHandlers(origin, 10)
	update := json.RawMessage(`{"sessionUpdate":"agent_message_chunk"}`)

	handlers.OnUpdate("session", update)
	hs.settle()
	if len(origin.pending["session"]) != 1 {
		t.Fatal("update was not queued on origin")
	}
	if len(a.aiChatState.pending) != 0 {
		t.Fatal("update was queued on active chat")
	}

	origin.mu.Lock()
	origin.gen++
	origin.mu.Unlock()
	handlers.OnUpdate("session", update)
	hs.settle()
	if len(origin.pending["session"]) != 1 {
		t.Fatal("stale update was not rejected")
	}
}

func TestAIChatStartupQueuesUpdatesUntilBinding(t *testing.T) {
	hs := newHarness(t, true)
	a := hs.a
	chat := &aiChat{
		gen:        10,
		messages:   []aiChatMessage{{role: "assistant", text: "old history"}},
		rawUpdates: []aiChatStoredUpdate{{Data: json.RawMessage(`{"old":true}`)}},
	}
	handlers := a.aiChatHandlers(chat, 10)
	first := json.RawMessage(`{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"first"}}`)
	second := json.RawMessage(`{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":" second"}}`)
	foreign := json.RawMessage(`{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"foreign"}}`)

	handlers.OnUpdate("new", first)
	handlers.OnUpdate("other", foreign)
	bound := false
	a.postAIChatFor(chat, 10, func() { bound = chat.bindAIChatStartup(nil, 10, "new") })
	handlers.OnUpdate("new", second)
	handlers.OnUpdate("other", foreign)
	hs.settle()

	if !bound || chat.session != "new" || len(chat.messages) != 1 || chat.messages[0].text != "first second" {
		t.Fatalf("startup messages: bound=%v session=%q messages=%+v", bound, chat.session, chat.messages)
	}
	if len(chat.rawUpdates) != 2 || string(chat.rawUpdates[0].Data) != string(first) || string(chat.rawUpdates[1].Data) != string(second) || len(chat.pending) != 0 {
		t.Fatalf("startup updates: raw=%+v pending=%+v", chat.rawUpdates, chat.pending)
	}
	if chat.bindAIChatStartup(nil, 9, "stale") || chat.bindAIChatStartup(nil, 10, "other") {
		t.Fatal("stale or already-bound startup replaced session")
	}
}

func TestAIChatRemovePermissionFromOrigin(t *testing.T) {
	hs := newHarness(t, true)
	a := hs.a
	permission := &aiChatPermission{}
	other := &aiChatPermission{}
	origin := &aiChat{permissions: []*aiChatPermission{permission, other}}
	a.aiChatState.permissions = []*aiChatPermission{permission}

	a.removeAIChatPermissionFrom(origin, permission)
	if len(origin.permissions) != 1 || origin.permissions[0] != other {
		t.Fatal("origin permission was not removed")
	}
	if len(a.aiChatState.permissions) != 1 || a.aiChatState.permissions[0] != permission {
		t.Fatal("active chat permission was modified")
	}
}

func TestAIChatRemovePermissionKeepsOtherRequests(t *testing.T) {
	hs := newHarness(t, true)
	a := hs.a
	first, second := &aiChatPermission{}, &aiChatPermission{}
	a.aiChatState.permissions = []*aiChatPermission{first, second}
	a.removeAIChatPermission(first)
	if len(a.aiChatState.permissions) != 1 || a.aiChatState.permissions[0] != second {
		t.Fatal("removing one request affected another")
	}
	a.removeAIChatPermission(first)
	if len(a.aiChatState.permissions) != 1 || a.aiChatState.permissions[0] != second {
		t.Fatal("stale removal affected current request")
	}
}
