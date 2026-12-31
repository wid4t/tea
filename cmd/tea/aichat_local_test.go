package main

import (
	"encoding/json"
	"errors"
	"testing"

	"tea/internal/acp"
	"tea/internal/chatstore"
)

func TestAIChatLocalSnapshotRoundTrip(t *testing.T) {
	messages := []aiChatMessage{{
		role: "user", text: "inspect", userText: "inspect", promptStatus: "uncertain",
		attachments:  []aiChatAttachment{{root: "/workspace", path: "file.go", lineStart: 2, lineEnd: 4}},
		promptBlocks: []acp.Content{{Type: "resource_link", URI: "file:///workspace/file.go"}},
	}, {role: "assistant", text: "partial", partial: true}}
	updates := []aiChatStoredUpdate{{MessageIndex: 1, Data: json.RawMessage(`{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"partial"}}`)}}
	data, err := aiChatEncodeSnapshot(messages, updates, true)
	if err != nil {
		t.Fatal(err)
	}
	got, gotUpdates, pending, err := aiChatDecodeSnapshot(data)
	if err != nil {
		t.Fatal(err)
	}
	if !pending || len(got) != 2 || got[0].promptStatus != "uncertain" || len(got[0].attachments) != 1 || got[0].attachments[0] != messages[0].attachments[0] || len(got[0].promptBlocks) != 1 || got[0].promptBlocks[0].URI != messages[0].promptBlocks[0].URI || got[1].partial || len(gotUpdates) != 1 || string(gotUpdates[0].Data) != string(updates[0].Data) {
		t.Fatalf("snapshot did not round-trip: %+v %+v pending=%v", got, gotUpdates, pending)
	}
}

func TestAIChatPromptStatusSnapshot(t *testing.T) {
	messages := []aiChatMessage{{role: "user", text: "request", promptStatus: "uncertain"}}
	data, err := aiChatEncodeSnapshot(messages, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	got, _, _, err := aiChatDecodeSnapshot(data)
	if err != nil || len(got) != 1 || got[0].promptStatus != "uncertain" {
		t.Fatalf("prompt status lost: %+v, %v", got, err)
	}
	messages[0].promptStatus = "not_sent"
	if aiChatPromptStatusText(messages[0].promptStatus) == "" {
		t.Fatal("missing not-sent warning")
	}
}

func TestAIChatWriterDefersInitialSelectionUntilSuccessfulWrite(t *testing.T) {
	w := &aiChatLocalWriter{pending: make(map[string]aiChatWrite), failed: make(map[string]error), wake: make(chan struct{}, 1)}
	w.enqueue(aiChatWrite{session: chatstore.Session{ID: "session"}, initial: true})
	calls := 0
	if !w.afterInitialWrite("session", func() { calls++ }) {
		t.Fatal("initial write was not tracked")
	}
	w.enqueue(aiChatWrite{session: chatstore.Session{ID: "session", Title: "newer"}})
	w.write = func(aiChatWrite) error { return errors.New("disk unavailable") }
	if w.writeBatch() || calls != 0 {
		t.Fatal("failed write selected the session")
	}
	w.write = func(aiChatWrite) error { return nil }
	if !w.writeBatch() || calls != 1 {
		t.Fatal("successful coalesced write did not select the session")
	}
	if w.afterInitialWrite("session", func() { calls++ }) {
		t.Fatal("successful initial write remained pending")
	}
}

func TestAIChatWriterRetainsFailedAndNewerSnapshots(t *testing.T) {
	w := &aiChatLocalWriter{pending: make(map[string]aiChatWrite), failed: make(map[string]error), wake: make(chan struct{}, 1)}
	w.enqueue(aiChatWrite{session: chatstore.Session{ID: "session", Title: "old"}})
	w.write = func(item aiChatWrite) error { return errors.New("disk unavailable") }
	if w.writeBatch() || !w.hasPending("session") {
		t.Fatal("failed snapshot was discarded")
	}
	var written []string
	w.write = func(item aiChatWrite) error {
		written = append(written, item.session.Title)
		if item.session.Title == "old" {
			w.enqueue(aiChatWrite{session: chatstore.Session{ID: "session", Title: "new"}})
		}
		return nil
	}
	if w.writeBatch() || !w.hasPending("session") {
		t.Fatal("newer snapshot was discarded")
	}
	if !w.writeBatch() || w.hasPending("session") || len(written) != 2 || written[0] != "old" || written[1] != "new" {
		t.Fatalf("unexpected writes: %v", written)
	}
}

func TestAIChatWriterAdvancesPendingRevision(t *testing.T) {
	w := &aiChatLocalWriter{pending: make(map[string]aiChatWrite), failed: make(map[string]error), wake: make(chan struct{}, 1)}
	w.enqueue(aiChatWrite{session: chatstore.Session{ID: "existing", Revision: 7}})
	var revisions []int64
	w.write = func(item aiChatWrite) error {
		revisions = append(revisions, item.session.Revision)
		if len(revisions) == 1 {
			w.enqueue(aiChatWrite{session: chatstore.Session{ID: "existing", Revision: 7}})
		}
		return nil
	}
	if w.writeBatch() {
		t.Fatal("newer snapshot missing")
	}
	if !w.writeBatch() || len(revisions) != 2 || revisions[0] != 7 || revisions[1] != 8 {
		t.Fatalf("revisions: %v", revisions)
	}
	w.enqueue(aiChatWrite{session: chatstore.Session{ID: "existing", Revision: 7}})
	if !w.writeBatch() || revisions[2] != 9 {
		t.Fatalf("revision after save: %v", revisions)
	}
}

func TestAIChatWriterCommittedCloseErrorAdvancesRevision(t *testing.T) {
	w := &aiChatLocalWriter{pending: make(map[string]aiChatWrite), failed: make(map[string]error), wake: make(chan struct{}, 1)}
	w.enqueue(aiChatWrite{session: chatstore.Session{ID: "s", Revision: 0}})
	var revisions []int64
	w.write = func(item aiChatWrite) error {
		revisions = append(revisions, item.session.Revision)
		if len(revisions) == 1 {
			return &aiChatCommittedError{err: errors.New("close failed")}
		}
		return nil
	}
	if w.writeBatch() || !w.hasPending("s") {
		t.Fatal("close failure was not retained")
	}
	if !w.writeBatch() || len(revisions) != 2 || revisions[0] != 0 || revisions[1] != 1 {
		t.Fatalf("revisions: %v", revisions)
	}
}

func TestAIChatWriterConflictRetained(t *testing.T) {
	w := &aiChatLocalWriter{pending: make(map[string]aiChatWrite), failed: make(map[string]error), wake: make(chan struct{}, 1)}
	w.enqueue(aiChatWrite{session: chatstore.Session{ID: "s", Revision: 4}})
	calls := 0
	w.write = func(item aiChatWrite) error { calls++; return chatstore.ErrConflict }
	if w.writeBatch() || !w.hasPending("s") {
		t.Fatal("conflict lost snapshot")
	}
	w.enqueue(aiChatWrite{session: chatstore.Session{ID: "s", Revision: 4, Title: "newer"}})
	if w.writeBatch() || calls != 1 || w.pending["s"].session.Title != "newer" {
		t.Fatal("conflict retried or newer snapshot lost")
	}
}

func TestAIChatConflictCopyRetainsSourceUntilSaved(t *testing.T) {
	w := &aiChatLocalWriter{pending: make(map[string]aiChatWrite), failed: make(map[string]error), wake: make(chan struct{}, 1)}
	w.enqueue(aiChatWrite{session: chatstore.Session{ID: "old", Revision: 2}, snapshot: aiChatSnapshot{Version: 1}})
	w.write = func(aiChatWrite) error { return chatstore.ErrConflict }
	w.writeBatch()
	source, ok := w.conflict("old")
	if !ok || !w.copyConflict("old", source.sequence, "new", nil) {
		t.Fatal("cannot queue recovery")
	}
	w.write = func(aiChatWrite) error { return errors.New("disk unavailable") }
	w.writeBatch()
	if !w.hasPending("old") || !w.hasPending("new") {
		t.Fatal("failed copy discarded data")
	}
	w.write = func(item aiChatWrite) error {
		if item.session.ID != "new" || item.session.Revision != 0 || !item.snapshot.BranchPending {
			t.Fatal("unsafe recovery copy")
		}
		return nil
	}
	if !w.writeBatch() || w.hasPending("old") || w.hasPending("new") {
		t.Fatal("successful copy did not resolve conflict")
	}
}

func TestAIChatConflictDiscardRequiresCurrentSequence(t *testing.T) {
	w := &aiChatLocalWriter{pending: make(map[string]aiChatWrite), failed: make(map[string]error), wake: make(chan struct{}, 1)}
	w.enqueue(aiChatWrite{session: chatstore.Session{ID: "s", Revision: 1}})
	w.write = func(aiChatWrite) error { return chatstore.ErrConflict }
	w.writeBatch()
	item, ok := w.conflict("s")
	if !ok || w.discardConflict("s", item.sequence+1) || !w.hasPending("s") {
		t.Fatal("stale discard removed snapshot")
	}
	if !w.discardConflict("s", item.sequence) || w.hasPending("s") {
		t.Fatal("confirmed discard failed")
	}
}

func TestAIChatConflictCopyDoesNotDiscardNewerSnapshot(t *testing.T) {
	w := &aiChatLocalWriter{pending: make(map[string]aiChatWrite), failed: make(map[string]error), wake: make(chan struct{}, 1)}
	w.enqueue(aiChatWrite{session: chatstore.Session{ID: "old", Revision: 2}})
	w.write = func(aiChatWrite) error { return chatstore.ErrConflict }
	w.writeBatch()
	source, _ := w.conflict("old")
	if !w.copyConflict("old", source.sequence, "new", nil) {
		t.Fatal("cannot queue recovery")
	}
	w.write = func(aiChatWrite) error {
		w.enqueue(aiChatWrite{session: chatstore.Session{ID: "old", Title: "newer"}})
		return nil
	}
	if w.writeBatch() || !w.hasPending("old") || w.pending["old"].session.Title != "newer" {
		t.Fatal("newer snapshot discarded")
	}
	if w.discardConflict("old", source.sequence) {
		t.Fatal("discard accepted stale confirmation")
	}
}

func TestAIChatWriterBindLoadedRevision(t *testing.T) {
	w := &aiChatLocalWriter{pending: make(map[string]aiChatWrite), failed: make(map[string]error), wake: make(chan struct{}, 1)}
	if !w.bindRevision("s", 12) {
		t.Fatal("cannot bind loaded revision")
	}
	w.enqueue(aiChatWrite{session: chatstore.Session{ID: "s", Revision: 3}})
	if w.pending["s"].session.Revision != 12 || w.bindRevision("s", 13) {
		t.Fatal("binding ignored revision or replaced pending work")
	}
}

func TestAIChatTimelineIDsSurviveResume(t *testing.T) {
	chat := aiChat{session: "agent:session", gen: 3}
	chat.aiChatUpdate(json.RawMessage(`{"sessionUpdate":"tool_call","toolCallId":"call","title":"Read"}`))
	if len(chat.messages) != 1 {
		t.Fatal("tool missing")
	}
	chat.messages[0].id = "3:agent:session:call"
	aiChatNormalizeTimelineIDs(chat.messages, chat.session)
	chat.gen++
	chat.aiChatUpdate(json.RawMessage(`{"sessionUpdate":"tool_call_update","toolCallId":"call","status":"completed"}`))
	if len(chat.messages) != 1 || chat.messages[0].id != aiChatTimelineID(chat.session, "call") {
		t.Fatalf("duplicate tool: %+v", chat.messages)
	}
	chat.aiChatUpdate(json.RawMessage(`{"sessionUpdate":"plan","entries":[]}`))
	chat.messages[1].id = "4:agent:session:"
	aiChatNormalizeTimelineIDs(chat.messages, chat.session)
	chat.gen++
	chat.aiChatUpdate(json.RawMessage(`{"sessionUpdate":"plan","entries":[{"content":"next","status":"pending"}]}`))
	if len(chat.messages) != 2 {
		t.Fatalf("duplicate plan: %+v", chat.messages)
	}
}

func TestAIChatLocalID(t *testing.T) {
	first, err := aiChatNewLocalID()
	if err != nil {
		t.Fatal(err)
	}
	second, err := aiChatNewLocalID()
	if err != nil {
		t.Fatal(err)
	}
	if len(first) != 32 || first == second {
		t.Fatal("invalid or duplicate local IDs")
	}
}
