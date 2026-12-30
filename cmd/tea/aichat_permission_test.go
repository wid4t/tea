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
			chat := &a.aiChatState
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
	chat := &a.aiChatState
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
	chat := &a.aiChatState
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
