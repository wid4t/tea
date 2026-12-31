package main

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"

	"tea/internal/chatstore"
)

type aiChatConflict struct {
	writer  *aiChatLocalWriter
	item    aiChatWrite
	copying bool
}

func aiChatConflicts() []aiChatConflict {
	aiChatWriters.Lock()
	writers := make([]*aiChatLocalWriter, 0, len(aiChatWriters.items))
	for writer := range aiChatWriters.items {
		writers = append(writers, writer)
	}
	aiChatWriters.Unlock()
	var conflicts []aiChatConflict
	for _, writer := range writers {
		writer.mu.Lock()
		for id, item := range writer.pending {
			if !errors.Is(writer.failed[id], chatstore.ErrConflict) {
				continue
			}
			copying := false
			for _, pending := range writer.pending {
				if pending.recoveryOf == id && pending.recoverySequence == item.sequence {
					copying = true
					break
				}
			}
			conflicts = append(conflicts, aiChatConflict{writer: writer, item: item, copying: copying})
		}
		writer.mu.Unlock()
	}
	slices.SortFunc(conflicts, func(a, b aiChatConflict) int { return strings.Compare(a.item.session.ID, b.item.session.ID) })
	return conflicts
}

func (w *aiChatLocalWriter) conflict(id string) (aiChatWrite, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	item, ok := w.pending[id]
	return item, ok && errors.Is(w.failed[id], chatstore.ErrConflict)
}

func (w *aiChatLocalWriter) copyConflict(id string, sequence uint64, newID string, listener func()) bool {
	w.mu.Lock()
	item, ok := w.pending[id]
	if !ok || item.sequence != sequence || !errors.Is(w.failed[id], chatstore.ErrConflict) {
		w.mu.Unlock()
		return false
	}
	if newID == id {
		w.mu.Unlock()
		return false
	}
	if _, exists := w.pending[newID]; exists {
		w.mu.Unlock()
		return false
	}
	if _, exists := w.revisions[newID]; exists {
		w.mu.Unlock()
		return false
	}
	for _, pending := range w.pending {
		if pending.recoveryOf == id && pending.recoverySequence == sequence {
			w.mu.Unlock()
			return false
		}
	}
	w.sequence++
	item.sequence = w.sequence
	item.recoveryOf, item.recoverySequence = id, sequence
	item.session.ID, item.session.Revision = newID, 0
	item.snapshot.BranchPending = true
	item.snapshot.BranchStatus = "recovered conflict copy"
	w.pending[newID] = item
	w.revisions[newID] = 0
	if w.listeners == nil {
		w.listeners = make(map[string]func())
	}
	w.listeners[newID] = listener
	w.mu.Unlock()
	select {
	case w.wake <- struct{}{}:
	default:
	}
	return true
}

func (w *aiChatLocalWriter) discardConflict(id string, sequence uint64) bool {
	w.mu.Lock()
	item, ok := w.pending[id]
	if !ok || item.sequence != sequence || !errors.Is(w.failed[id], chatstore.ErrConflict) {
		w.mu.Unlock()
		return false
	}
	// An outstanding copy may still finish; it cannot remove any newer snapshot.
	delete(w.pending, id)
	delete(w.failed, id)
	delete(w.revisions, id)
	var failure error
	for _, err := range w.failed {
		if failure == nil || errors.Is(err, chatstore.ErrConflict) {
			failure = err
		}
	}
	listener := w.listeners[id]
	delete(w.listeners, id)
	w.mu.Unlock()
	if w.notify != nil {
		w.notify(failure)
	}
	if listener != nil {
		listener()
	}
	return true
}

// freezeAIChatConflict stops further updates to the snapshot selected for resolution.
func freezeAIChatConflict(w *aiChatLocalWriter, id string) bool {
	owner := w.owner
	if owner == nil {
		return true
	}
	var matches []*aiChat
	for _, chat := range owner.allAIChatRuntimes() {
		if chat.localWriter != w || chat.localID != id || chat.archive {
			continue
		}
		if aiChatBusyForClose(chat) {
			return false
		}
		matches = append(matches, chat)
	}
	for _, chat := range matches {
		cwd, revision := chat.localCwd, chat.localRevision
		owner.closeAIChatFor(chat)
		chat.localID, chat.localCwd, chat.localRevision = id, cwd, revision
		chat.archive = true
		chat.archiveStatus = "conflicting local transcript"
		chat.attempted = true
	}
	if len(matches) != 0 {
		owner.invalidate()
	}
	return true
}

func (a *app) aiChatConflictsView(c *ui.Context) {
	p := a.pal
	for _, conflict := range aiChatConflicts() {
		id, writer, sequence := conflict.item.session.ID, conflict.writer, conflict.item.sequence
		ui.Column(c.Key(fmt.Sprintf("ai-conflict-%p-%s", writer, id))).Padding(4, 12).Gap(4).Children(func() {
			ui.Text(c, "Unsaved conflicting session: "+id).FontSize(11).TextColor(p.danger)
			if conflict.copying {
				ui.Text(c, "Saving recovery copy…").FontSize(11).TextColor(p.muted)
			}
			ui.Row(c).Gap(6).Children(func() {
				copyButton := ui.ButtonBase(c.Key("copy")).Label("Save as a new read-only local archive").Padding(4, 8).Radius(4).Disabled(conflict.copying)
				copyButton.Children(func() { ui.Text(c, "Save archive copy").FontSize(11).TextColor(p.text) })
				if copyButton.Clicked() {
					a.copyAIChatConflict(writer, id, sequence)
				}
				discard := ui.ButtonBase(c.Key("discard")).Label("Discard conflicting snapshot").Padding(4, 8).Radius(4).Disabled(conflict.copying)
				discard.Children(func() { ui.Text(c, "Discard…").FontSize(11).TextColor(p.danger) })
				if discard.Clicked() {
					a.confirmDiscardAIChatConflict(writer, id, sequence)
				}
			})
		})
	}
}

func (a *app) copyAIChatConflict(w *aiChatLocalWriter, id string, sequence uint64) {
	chat := a.aiChatState
	item, ok := w.conflict(id)
	if !ok || item.sequence != sequence {
		a.aiChatState.storeError = "AI Chat: conflict changed; review it again."
		return
	}
	newID, err := aiChatNewLocalID()
	if err != nil {
		a.aiChatState.storeError = "AI Chat: cannot generate local session ID."
		return
	}
	if !freezeAIChatConflict(w, id) {
		a.aiChatState.storeError = "AI Chat: finish or cancel the active turn before resolving this conflict."
		return
	}
	item, ok = w.conflict(id)
	if !ok || !w.copyConflict(id, item.sequence, newID, func() {
		a.post(func() {
			w.mu.Lock()
			_, pending := w.pending[newID]
			failure := w.failed[newID]
			w.mu.Unlock()
			if failure != nil {
				chat.storeError = "AI Chat: recovery copy could not be saved; snapshots remain in memory."
			} else if !pending {
				if _, stillConflicted := w.conflict(id); stillConflicted {
					chat.storeError = "AI Chat: recovery copy saved, but the original conflict changed and still needs resolution."
				} else {
					chat.storeError = "AI Chat: recovery copy saved as " + newID + " (read-only)."
				}
			}
			chat.sessionsLoaded = false
			a.invalidate()
		})
	}) {
		a.aiChatState.storeError = "AI Chat: conflict changed; review it again."
	} else {
		a.aiChatState.storeError = "AI Chat: saving recovery copy " + newID + ". The original conflict remains until the copy is saved."
	}
	a.invalidate()
}

func (a *app) confirmDiscardAIChatConflict(w *aiChatLocalWriter, id string, sequence uint64) {
	chat := a.aiChatState
	a.present(&confirm{title: "Discard unsaved chat snapshot?", message: "This permanently discards the unsaved local snapshot for " + id + ". The SQLite session is not changed.", ok: "Discard snapshot", danger: true, run: func() {
		item, ok := w.conflict(id)
		if !ok || item.sequence != sequence {
			chat.storeError = "AI Chat: conflict changed; review it again."
			return
		}
		if !freezeAIChatConflict(w, id) {
			chat.storeError = "AI Chat: finish or cancel the active turn before resolving this conflict."
			return
		}
		item, ok = w.conflict(id)
		if !ok || !w.discardConflict(id, item.sequence) {
			chat.storeError = "AI Chat: conflict changed; review it again."
		} else {
			chat.storeError = ""
		}
		a.invalidate()
	}})
}

func (a *app) newAIChatFromArchive() {
	if a.aiChatState.archive {
		a.newAIChatSession()
	}
}

func (a *app) newAIChatSession() {
	a.beginNewAIChatSession(aiChatDraft{})
}

func (a *app) beginNewAIChatSession(draft aiChatDraft) {
	a.beginNewAIChatSessionFor(a.aiChatState, draft)
}

func (a *app) beginNewAIChatSessionFor(chat *aiChat, draft aiChatDraft) {
	if chat != a.aiChatState {
		return
	}
	if chat.snapshotScheduled {
		a.saveLocalAIChatFor(chat)
	}
	next := &aiChat{restoreChecked: true}
	if !a.selectAIChatRuntime(next) {
		return
	}
	a.startAIChatFor(next)
	a.invalidate()
}
