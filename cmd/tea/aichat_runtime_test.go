package main

import (
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"
	"testing"

	"tea/internal/chatstore"
	"tea/internal/settings"
)

func TestAIChatLifecycleClosesAllRuntimes(t *testing.T) {
	first := &aiChat{localID: "first", session: "agent-first", snapshotScheduled: true}
	second := &aiChat{localID: "second", session: "agent-second", snapshotScheduled: true}
	a := &app{window: &settings.Window{}, aiChatState: first, aiChatRuntimes: map[string][]*aiChat{"old": {first, second}}}
	writer := newAIChatLocalWriter(a, nil)
	writer.write = func(aiChatWrite) error { return nil }
	first.localWriter, second.localWriter = writer, writer

	if !a.closeAllAIChats() {
		t.Fatal("close failed")
	}
	if first.gen != 1 || second.gen != 1 || first.session != "" || second.session != "" {
		t.Fatal("close did not invalidate both runtimes")
	}
	if first.snapshotScheduled || second.snapshotScheduled || writer.hasPending("first") || writer.hasPending("second") {
		t.Fatal("scheduled snapshots were not flushed")
	}
	if first.localWriter != nil || second.localWriter != nil {
		t.Fatal("closed writer remained attached")
	}
}

func TestAIChatWorkspaceCloseRetainsFailedWriter(t *testing.T) {
	hs := newHarness(t, false)
	defer hs.close()
	a := hs.a
	chat := a.aiChatState
	chat.localID, chat.session, chat.snapshotScheduled = "failed", "agent", true
	writer := newAIChatLocalWriter(a, nil)
	var recovered atomic.Bool
	writer.write = func(aiChatWrite) error {
		if !recovered.Load() {
			return errors.New("disk unavailable")
		}
		return nil
	}
	chat.localWriter = writer

	if a.resetAIChatWorkspace() {
		t.Fatal("reset succeeded with an unsaved snapshot")
	}
	if a.aiChatState != chat || !writer.hasPending("failed") || chat.localWriter != writer || chat.localID != "failed" || chat.archive || chat.session != "agent" {
		t.Fatal("failed preflight lost snapshot or stopped runtime")
	}
	found := false
	for _, runtime := range a.allAIChatRuntimes() {
		found = found || runtime == chat
	}
	if !found {
		t.Fatal("failed runtime was removed from registry")
	}
	recovered.Store(true)
	if !a.closeAllAIChats() {
		t.Fatal("retry failed")
	}
	a.resetAIChatWorkspace()
}

func TestAIChatRuntimeSurvivesAdditionalRootsChanges(t *testing.T) {
	a := &app{root: t.TempDir(), window: &settings.Window{}, aiChatState: &aiChat{localID: "selected"}}
	a.aiChatState.localCwd = a.root
	background := &aiChat{localID: "background", localCwd: a.root}
	a.registerAIChatRuntime(a.aiChatState)
	a.registerAIChatRuntime(background)
	for _, roots := range [][]string{{t.TempDir()}, {t.TempDir(), t.TempDir()}, nil} {
		a.window.AdditionalRoots = roots
		if got := a.aiChatRuntimeByLocalID("background"); got != background {
			t.Fatal("background runtime lost after changing additional roots")
		}
		if got := len(a.aiChatRuntimeSessions()); got != 2 {
			t.Fatalf("got %d runtimes, want 2", got)
		}
	}
}

func TestAIChatBranchReservesOldLocalID(t *testing.T) {
	for _, background := range []bool{false, true} {
		t.Run(map[bool]string{false: "selected", true: "background"}[background], func(t *testing.T) {
			hs := newHarness(t, false)
			defer hs.close()
			a := hs.a
			root := a.root
			branch := &aiChat{localID: "branch", localCwd: root, archive: true, starting: true, messages: []aiChatMessage{{role: "user"}}, branch: &aiChatBranch{oldLocalID: "old", oldSID: "old-agent"}}
			selected := branch
			if background {
				selected = &aiChat{localID: "other", localCwd: root}
			}
			a.aiChatState = selected
			a.aiChatRuntimes = nil
			a.registerAIChatRuntime(branch)
			wantRuntimes := 1
			if background {
				wantRuntimes++
			}

			if a.aiChatRuntimeByLocalID("old") != nil || a.aiChatRuntimeByLocalID("branch") != branch {
				t.Fatal("branch was misidentified as the old session")
			}
			a.openLocalAIChatSession("old")
			if a.aiChatState != selected || len(a.aiChatRuntimeSessions()) != wantRuntimes {
				t.Fatal("opening reserved session changed or duplicated runtimes")
			}
			if !strings.Contains(selected.storeError, "finish or cancel the edit") {
				t.Fatal("missing actionable reservation error")
			}

			a.rollbackAIChatBranchFor(branch, true)
			if a.aiChatBranchReservesLocalID("old") || a.aiChatRuntimeByLocalID("old") != branch {
				t.Fatal("rollback did not restore the old session and release its reservation")
			}
			a.openLocalAIChatSession("old")
			if a.aiChatState != branch || len(a.aiChatRuntimeSessions()) != wantRuntimes {
				t.Fatal("opening restored session did not reuse its runtime")
			}
		})
	}
}

func TestAIChatBranchReservationReleasedOnCompletion(t *testing.T) {
	chat := &aiChat{localID: "branch", branch: &aiChatBranch{oldLocalID: "old"}}
	a := &app{aiChatState: chat}
	if !a.aiChatBranchReservesLocalID("old") || a.aiChatBranchReservesLocalID("") {
		t.Fatal("incorrect active branch reservation")
	}
	chat.branch = nil
	if a.aiChatBranchReservesLocalID("old") || a.aiChatRuntimeByLocalID("old") != nil {
		t.Fatal("completed branch retained the old session reservation")
	}
}

func TestAIChatRuntimeActivationRejectsRemovedRoot(t *testing.T) {
	hs := newHarness(t, false)
	defer hs.close()
	a := hs.a
	selected := a.aiChatState
	root := t.TempDir()
	a.window.AdditionalRoots = []string{root}
	background := &aiChat{localID: "background", localCwd: root}
	a.registerAIChatRuntime(background)
	a.window.AdditionalRoots = nil
	if a.selectAIChatRuntime(background) || a.aiChatState != selected {
		t.Fatal("selected a runtime outside the workspace")
	}
	if !strings.Contains(selected.storeError, "outside this workspace") {
		t.Fatal("missing workspace error")
	}
}

func TestAIChatCancelledLoadCanBeRetried(t *testing.T) {
	hs := newHarness(t, false)
	defer hs.close()
	a := hs.a
	previous := a.aiChatState
	cancelled := false
	placeholder := &aiChat{localID: "loading", localCwd: a.root, starting: true, sessionLoadWorkspace: a.aiChatWorkspaceKey(), sessionLoadPrevious: previous, sessionLoadCancel: func() { cancelled = true }}
	a.registerAIChatRuntime(previous)
	a.registerAIChatRuntime(placeholder)
	a.aiChatState = placeholder
	a.window.AdditionalRoots = []string{t.TempDir()}
	a.cancelStaleAIChatLoads()
	if !cancelled || a.aiChatState != previous || a.aiChatRuntimeByLocalID("loading") != nil || placeholder.gen != 1 {
		t.Fatal("cancelled load remained selectable or previous runtime was lost")
	}
}

func TestAIChatBackgroundWriterErrorVisible(t *testing.T) {
	selected := &aiChat{}
	writer := &aiChatLocalWriter{failed: map[string]error{"background": errors.New("disk unavailable")}}
	background := &aiChat{localWriter: writer}
	a := &app{aiChatState: selected, aiChatRuntimes: map[string][]*aiChat{"workspace": {background}}}
	if !strings.Contains(a.aiChatWriterError(), "local save failed") {
		t.Fatal("background writer failure was not reported")
	}
	writer.failed["background"] = chatstore.ErrConflict
	if !strings.Contains(a.aiChatWriterError(), "changed elsewhere") {
		t.Fatal("background conflict was not reported")
	}
	delete(writer.failed, "background")
	if a.aiChatWriterError() != "" {
		t.Fatal("resolved writer error remained visible")
	}
}

func TestAIChatBusyBranchBlocksWorkspaceSwitch(t *testing.T) {
	hs := newHarness(t, false)
	defer hs.close()
	a := hs.a
	oldRoot, oldTree := a.root, a.tree
	chat := a.aiChatState
	chat.localID, chat.session = "branch", "agent"
	chat.branch = &aiChatBranch{}
	writer := newAIChatLocalWriter(a, nil)
	var recovered atomic.Bool
	writer.write = func(aiChatWrite) error {
		if !recovered.Load() {
			return errors.New("disk unavailable")
		}
		return nil
	}
	chat.localWriter = writer
	if a.openFolder(t.TempDir()) {
		t.Fatal("workspace switched after final snapshot failed")
	}
	if a.root != oldRoot || a.tree != oldTree || a.aiChatState != chat || chat.archive || chat.branch == nil {
		t.Fatal("busy switch changed workspace or stopped the runtime")
	}
	chat.branch = nil
	recovered.Store(true)
	if !a.closeAllAIChats() {
		t.Fatal("retry failed")
	}
}

func TestAIChatBusyBranchBlocksWindowClose(t *testing.T) {
	f, hosts, _ := railFixture(t, workspaceFixture(t))
	a := hosts[0].a
	chat := a.aiChatState
	chat.localID, chat.session = "branch", "agent"
	chat.branch = &aiChatBranch{}
	writer := newAIChatLocalWriter(a, nil)
	var recovered atomic.Bool
	writer.write = func(aiChatWrite) error {
		if !recovered.Load() {
			return errors.New("disk unavailable")
		}
		return nil
	}
	chat.localWriter = writer
	if !writer.flush(false) {
		t.Fatal("preflight should find no pending writes")
	}
	if f.beforeClose() {
		t.Fatal("window closed after final branch snapshot failed")
	}
	if chat.archive || chat.branch == nil || chat.localID != "branch" {
		t.Fatal("busy close changed the active runtime")
	}
	chat.branch = nil
	recovered.Store(true)
	if !a.closeAllAIChats() {
		t.Fatal("retry failed")
	}
}

func TestAIChatCloseWaitsForQueuedBackgroundUpdate(t *testing.T) {
	hs := newHarness(t, false)
	defer hs.close()
	a := hs.a
	chat := &aiChat{localID: "background", localCwd: a.root, session: "agent"}
	writer := newAIChatLocalWriter(a, nil)
	written := make(chan aiChatWrite, 1)
	writer.write = func(item aiChatWrite) error {
		written <- item
		return nil
	}
	chat.localWriter = writer
	a.registerAIChatRuntime(chat)
	handlers := a.aiChatHandlers(chat, chat.gen)
	handlers.OnUpdate("agent", json.RawMessage(`{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"queued"}}`))
	handlers.OnUpdate("agent", json.RawMessage(`{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":" more"}}`))
	if a.closeAllAIChats() || chat.gen != 0 || chat.session != "agent" {
		t.Fatal("close discarded queued background update")
	}
	a.drain()
	if !a.closeAllAIChats() {
		t.Fatal("close failed after processing queued update")
	}
	item := <-written
	if len(item.snapshot.Messages) == 0 || item.snapshot.Messages[0].Text != "queued more" {
		t.Fatal("final snapshot omitted queued update")
	}
}

func TestAIChatConflictRejectsActiveBackgroundRuntime(t *testing.T) {
	selected := &aiChat{}
	background := &aiChat{localID: "conflict", sending: true}
	a := &app{aiChatState: selected, aiChatRuntimes: map[string][]*aiChat{"workspace": {background}}}
	writer := &aiChatLocalWriter{owner: a}
	background.localWriter = writer
	if freezeAIChatConflict(writer, "conflict") {
		t.Fatal("active background runtime was not protected")
	}
	if a.aiChatState != selected || !background.sending {
		t.Fatal("conflict resolution changed another runtime")
	}
}
