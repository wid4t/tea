package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"tea/internal/acp"
	"tea/internal/chatstore"
)

func TestAIChatDeleteRejectsRuntimeAndBranchAcrossProjects(t *testing.T) {
	for _, chat := range []*aiChat{
		{localID: "target", starting: true},
		{localID: "target", archive: true},
		{localID: "other", branch: &aiChatBranch{oldLocalID: "target"}},
	} {
		projects := []*app{{aiChatState: &aiChat{}}, {aiChatState: chat}}
		if !aiChatDeleteRuntimeBusy(projects, "target") {
			t.Fatalf("runtime or branch not detected: %+v", chat)
		}
		if aiChatDeleteRuntimeBusy(projects, "unrelated") {
			t.Fatal("unrelated session rejected")
		}
	}
}

func TestAIChatDeleteAgentRejectsRelatedRuntimes(t *testing.T) {
	for _, chat := range []*aiChat{
		{session: "agent"},
		{branch: &aiChatBranch{oldSID: "agent"}},
	} {
		projects := []*app{{aiChatState: &aiChat{}}, {aiChatState: chat}}
		if !aiChatDeleteAgentRuntimeBusy(projects, "agent") || aiChatDeleteAgentRuntimeBusy(projects, "other") {
			t.Fatal("agent runtime check failed")
		}
	}
}

func TestAIChatDeletePendingMatchesProviderAlias(t *testing.T) {
	target := chatstore.Session{ID: "one", Provider: "provider", AgentSessionID: "agent"}
	other := chatstore.Session{ID: "two", Provider: "alias", AgentSessionID: "agent"}
	if !aiChatDeletePendingMatches("two", other, target, true) {
		t.Fatal("pending agent session under provider alias not detected")
	}
	if aiChatDeletePendingMatches("two", other, target, false) {
		t.Fatal("local-only deletion rejected unrelated pending session")
	}
	other.AgentSessionID = "other"
	if aiChatDeletePendingMatches("two", other, target, true) {
		t.Fatal("unrelated agent session rejected")
	}
	if !aiChatDeletePendingMatches("one", other, target, false) {
		t.Fatal("target pending session not detected")
	}
}

func TestAIChatDeleteAgentRequiresConfirmation(t *testing.T) {
	a := &app{aiChatState: &aiChat{}}
	confirmation := a.deleteAIChatConfirmation(chatstore.Session{ID: "target"})
	if confirmation == nil || !confirmation.danger || confirmation.run == nil ||
		!strings.Contains(confirmation.message, "cannot be undone") ||
		!strings.Contains(confirmation.message, "freeze") ||
		!strings.Contains(confirmation.message, "other Tea processes") ||
		!strings.Contains(confirmation.message, "cannot be reliably detected or protected") ||
		!strings.Contains(confirmation.message, "uncertain") ||
		!strings.Contains(confirmation.message, "unsupported") ||
		!strings.Contains(confirmation.message, "only the local transcript") ||
		!strings.Contains(confirmation.message, "Shared agent sessions") {
		t.Fatal("missing agent deletion warning")
	}
}

func TestAIChatCloseIdleRejectsPendingWork(t *testing.T) {
	if !aiChatIdleRuntimeCanClose(&aiChat{localID: "target"}, "target") {
		t.Fatal("idle runtime rejected")
	}
	for _, chat := range []*aiChat{
		{localID: "target", starting: true},
		{localID: "target", sending: true},
		{localID: "target", queuedUpdates: 1},
		{localID: "target", snapshotScheduled: true},
		{localID: "target", input: "draft"},
		{localID: "target", newSessionDraft: &aiChatDraft{}},
		{localID: "target", branch: &aiChatBranch{}},
	} {
		if aiChatIdleRuntimeCanClose(chat, "target") {
			t.Fatalf("pending work accepted: %+v", chat)
		}
	}
}

func TestAIChatDeleteAgentResult(t *testing.T) {
	rpcErr := errors.New("RPC failure")
	for _, tc := range []struct {
		name        string
		err         error
		deleted     bool
		unsupported bool
		wantErr     error
	}{
		{name: "success", deleted: true},
		{name: "unsupported", err: fmt.Errorf("wrapped: %w", acp.ErrDeleteSessionUnsupported), unsupported: true},
		{name: "timeout", err: context.DeadlineExceeded, wantErr: context.DeadlineExceeded},
		{name: "rpc error", err: rpcErr, wantErr: rpcErr},
		{name: "unsupported text is not capability", err: errors.New("unsupported"), wantErr: errors.New("unsupported")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			deleted, unsupported, err := aiChatDeleteAgentResult(tc.err)
			if deleted != tc.deleted || unsupported != tc.unsupported || (tc.wantErr == nil && err != nil) || (tc.wantErr != nil && err != tc.err) {
				t.Fatalf("got deleted=%v unsupported=%v err=%v", deleted, unsupported, err)
			}
		})
	}
}
