package main

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	"tea/internal/chatstore"
)

type aiChatWrite struct {
	session          chatstore.Session
	snapshot         aiChatSnapshot
	sequence         uint64
	recoveryOf       string
	recoverySequence uint64
	initial          bool
}

// aiChatLocalWriter retains the newest unsaved snapshot for each session.
// Only its worker writes SQLite, so older writes cannot overtake newer ones.
type aiChatLocalWriter struct {
	mu            sync.Mutex
	pending       map[string]aiChatWrite
	failed        map[string]error
	revisions     map[string]int64
	sequence      uint64
	wake          chan struct{}
	flushRequests chan aiChatFlushRequest
	done          chan struct{}
	write         func(aiChatWrite) error
	notify        func(error)
	owner         *app
	listeners     map[string]func()
	initialWrites map[string]func()
}

var aiChatWriters = struct {
	sync.Mutex
	items map[*aiChatLocalWriter]bool
}{items: make(map[*aiChatLocalWriter]bool)}

func flushAIChatWriters() bool {
	aiChatWriters.Lock()
	writers := make([]*aiChatLocalWriter, 0, len(aiChatWriters.items))
	for writer := range aiChatWriters.items {
		writers = append(writers, writer)
	}
	aiChatWriters.Unlock()
	ok := true
	for _, writer := range writers {
		if !writer.flush(false) {
			ok = false
		}
	}
	return ok
}

type aiChatFlushRequest struct {
	done  chan bool
	close bool
}

func newAIChatLocalWriter(owner *app, notify func(error)) *aiChatLocalWriter {
	w := &aiChatLocalWriter{owner: owner, pending: make(map[string]aiChatWrite), failed: make(map[string]error), revisions: make(map[string]int64), wake: make(chan struct{}, 1), flushRequests: make(chan aiChatFlushRequest), done: make(chan struct{}), write: aiChatWriteSnapshot, notify: notify}
	aiChatWriters.Lock()
	aiChatWriters.items[w] = true
	aiChatWriters.Unlock()
	go w.run()
	return w
}

type aiChatCommittedError struct{ err error }

func (e *aiChatCommittedError) Error() string { return e.err.Error() }
func (e *aiChatCommittedError) Unwrap() error { return e.err }

func aiChatWriteSnapshot(item aiChatWrite) error {
	data, err := json.Marshal(item.snapshot)
	if err != nil {
		return err
	}
	store, err := chatstore.Open()
	if err != nil {
		return err
	}
	item.session.Messages = data
	err = store.Save(item.session)
	closeErr := store.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return &aiChatCommittedError{err: closeErr}
	}
	return nil
}

func (w *aiChatLocalWriter) enqueue(item aiChatWrite) {
	w.mu.Lock()
	if w.revisions == nil {
		w.revisions = make(map[string]int64)
	}
	if revision, ok := w.revisions[item.session.ID]; ok {
		item.session.Revision = revision
	} else {
		w.revisions[item.session.ID] = item.session.Revision
	}
	if item.initial {
		if w.initialWrites == nil {
			w.initialWrites = make(map[string]func())
		}
		w.initialWrites[item.session.ID] = nil
	}
	w.sequence++
	item.sequence = w.sequence
	w.pending[item.session.ID] = item
	w.mu.Unlock()
	select {
	case w.wake <- struct{}{}:
	default:
	}
}

// afterInitialWrite defers selection until the session has been saved successfully.
func (w *aiChatLocalWriter) afterInitialWrite(id string, callback func()) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if _, pending := w.initialWrites[id]; !pending {
		return false
	}
	w.initialWrites[id] = callback
	return true
}

// bindRevision records the revision of the snapshot actually loaded from SQLite.
func (w *aiChatLocalWriter) bindRevision(id string, revision int64) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if _, ok := w.pending[id]; ok {
		return false
	}
	if w.revisions == nil {
		w.revisions = make(map[string]int64)
	}
	w.revisions[id] = revision
	return true
}

func (w *aiChatLocalWriter) hasPending(id string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	_, ok := w.pending[id]
	return ok
}

// flush waits for one attempt at each queued session. Failures stay queued.
func (w *aiChatLocalWriter) flush(closeWriter bool) bool {
	done := make(chan bool, 1)
	select {
	case w.flushRequests <- aiChatFlushRequest{done: done, close: closeWriter}:
		return <-done
	case <-w.done:
		return true
	}
}

func (w *aiChatLocalWriter) retryLater() {
	w.mu.Lock()
	retryable := false
	for id := range w.pending {
		if !errors.Is(w.failed[id], chatstore.ErrConflict) {
			retryable = true
			break
		}
	}
	w.mu.Unlock()
	if !retryable {
		return
	}
	time.AfterFunc(2*time.Second, func() {
		select {
		case w.wake <- struct{}{}:
		default:
		}
	})
}

func (w *aiChatLocalWriter) flushRequest(request aiChatFlushRequest) bool {
	ok := w.writeBatch()
	for !ok {
		w.mu.Lock()
		failed := len(w.failed) != 0
		w.mu.Unlock()
		if failed {
			break
		}
		ok = w.writeBatch()
	}
	if ok && request.close {
		aiChatWriters.Lock()
		delete(aiChatWriters.items, w)
		aiChatWriters.Unlock()
	}
	request.done <- ok
	if !ok {
		w.retryLater()
	}
	return ok && request.close
}

func (w *aiChatLocalWriter) run() {
	defer close(w.done)
	for {
		select {
		case request := <-w.flushRequests:
			if w.flushRequest(request) {
				return
			}
		case <-w.wake:
			timer := time.NewTimer(150 * time.Millisecond)
			select {
			case request := <-w.flushRequests:
				if !timer.Stop() {
					<-timer.C
				}
				if w.flushRequest(request) {
					return
				}
			case <-timer.C:
				if !w.writeBatch() {
					w.retryLater()
				}
			}
		}
	}
}

func (w *aiChatLocalWriter) writeBatch() bool {
	w.mu.Lock()
	items := make([]aiChatWrite, 0, len(w.pending))
	for id, item := range w.pending {
		if !errors.Is(w.failed[id], chatstore.ErrConflict) {
			items = append(items, item)
		}
	}
	w.mu.Unlock()
	slices.SortFunc(items, func(a, b aiChatWrite) int {
		if a.sequence < b.sequence {
			return -1
		}
		if a.sequence > b.sequence {
			return 1
		}
		return 0
	})
	for _, item := range items {
		err := w.write(item)
		w.mu.Lock()
		current, exists := w.pending[item.session.ID]
		var committed *aiChatCommittedError
		if err == nil || errors.As(err, &committed) {
			revision := item.session.Revision + 1
			w.revisions[item.session.ID] = revision
			if exists {
				current.session.Revision = revision
				w.pending[item.session.ID] = current
			}
		}
		if err != nil {
			w.failed[item.session.ID] = err
		} else {
			if item.recoveryOf != "" {
				if source, ok := w.pending[item.recoveryOf]; ok && source.sequence == item.recoverySequence && errors.Is(w.failed[item.recoveryOf], chatstore.ErrConflict) {
					delete(w.pending, item.recoveryOf)
					delete(w.failed, item.recoveryOf)
					delete(w.revisions, item.recoveryOf)
				}
			}
			delete(w.failed, item.session.ID)
			if exists && current.sequence == item.sequence {
				delete(w.pending, item.session.ID)
			}
		}
		var failure error
		for _, savedErr := range w.failed {
			if failure == nil || errors.Is(savedErr, chatstore.ErrConflict) {
				failure = savedErr
			}
		}
		listener := w.listeners[item.session.ID]
		var initialListener func()
		if err == nil {
			delete(w.listeners, item.session.ID)
			initialListener = w.initialWrites[item.session.ID]
			delete(w.initialWrites, item.session.ID)
		}
		w.mu.Unlock()
		if w.notify != nil {
			w.notify(failure)
		}
		if listener != nil {
			listener()
		}
		if initialListener != nil {
			initialListener()
		}
	}
	w.mu.Lock()
	ok := len(w.pending) == 0
	w.mu.Unlock()
	return ok
}

func aiChatCopySnapshot(messages []aiChatMessage, updates []aiChatStoredUpdate, branchPending bool) aiChatSnapshot {
	snapshot := aiChatSnapshot{Version: 1, Messages: make([]aiChatStoredMessage, 0, len(messages)), Updates: slices.Clone(updates), BranchPending: branchPending}
	for _, m := range messages {
		fields := make(map[string]json.RawMessage, len(m.fields))
		for key, value := range m.fields {
			fields[key] = value
		}
		item := aiChatStoredMessage{Role: m.role, Text: m.text, Partial: m.partial, ID: m.id, Fields: fields, UserText: m.userText, PromptBlocks: slices.Clone(m.promptBlocks), NonText: m.nonText, PromptStatus: m.promptStatus}
		for _, attachment := range m.attachments {
			item.Attachments = append(item.Attachments, aiChatStoredAttachment{attachment.root, attachment.path, attachment.lineStart, attachment.lineEnd})
		}
		snapshot.Messages = append(snapshot.Messages, item)
	}
	return snapshot
}

func aiChatSnapshotTitle(messages []aiChatMessage) string {
	for _, m := range messages {
		if m.role == "user" {
			title := strings.TrimSpace(m.userText)
			if title == "" {
				title = strings.TrimSpace(m.text)
			}
			if len([]rune(title)) > 100 {
				title = string([]rune(title)[:100])
			}
			return title
		}
	}
	return ""
}
