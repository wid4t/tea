package main

import (
	"errors"

	sdk "github.com/coder/acp-go-sdk"

	"tea/internal/chatstore"
)

// AI chat runtime state is owned by the UI goroutine. Keep pointers here: aiChat
// contains a mutex and must not be copied. IDs may change during a branch.
func (a *app) registerAIChatRuntime(chat *aiChat) {
	if chat == nil {
		return
	}
	// Additional roots may change without ending any runtime in the project.
	key := aiChatWorkspaceKey(a.root, nil)
	if a.aiChatRuntimes == nil {
		a.aiChatRuntimes = make(map[string][]*aiChat)
	}
	for workspace, chats := range a.aiChatRuntimes {
		if workspace == key {
			continue
		}
		for i := len(chats) - 1; i >= 0; i-- {
			if chats[i] == chat {
				chats = append(chats[:i], chats[i+1:]...)
			}
		}
		if len(chats) == 0 {
			delete(a.aiChatRuntimes, workspace)
		} else {
			a.aiChatRuntimes[workspace] = chats
		}
	}
	for _, existing := range a.aiChatRuntimes[key] {
		if existing == chat {
			return
		}
	}
	a.aiChatRuntimes[key] = append(a.aiChatRuntimes[key], chat)
}

// allAIChatRuntimes includes the selected runtime even before registration.
func (a *app) allAIChatRuntimes() []*aiChat {
	seen := make(map[*aiChat]bool)
	var result []*aiChat
	add := func(chat *aiChat) {
		if chat != nil && !seen[chat] {
			seen[chat] = true
			result = append(result, chat)
		}
	}
	add(a.aiChatState)
	for _, chats := range a.aiChatRuntimes {
		for _, chat := range chats {
			add(chat)
		}
	}
	return result
}

func (a *app) saveScheduledAIChats() {
	for _, chat := range a.allAIChatRuntimes() {
		if chat.snapshotScheduled {
			a.saveLocalAIChatFor(chat)
		}
	}
}

func (a *app) aiChatRuntimeInWorkspace(chat *aiChat) bool {
	if chat.sessionLoadWorkspace != "" && a.window != nil && chat.sessionLoadWorkspace != a.aiChatWorkspaceKey() {
		return false
	}
	cwd := chat.localCwd
	if cwd == "" && chat.localID == "" {
		chat.mu.Lock()
		cwd = chat.config.cwd
		chat.mu.Unlock()
		if cwd == "" {
			return true
		}
	}
	roots := []string{a.root}
	if a.window != nil {
		roots = append(roots, a.window.AdditionalRoots...)
	}
	if a.root == "" {
		roots = append(roots, homeDir())
	}
	return len(aiChatFilterWorkspaceSessions(roots, []sdk.SessionInfo{{Cwd: cwd}})) != 0
}

func (a *app) aiChatOwnedWriters(chats []*aiChat) map[*aiChatLocalWriter]bool {
	writers := make(map[*aiChatLocalWriter]bool)
	for _, chat := range chats {
		if chat.localWriter != nil {
			writers[chat.localWriter] = true
		}
	}
	aiChatWriters.Lock()
	for writer := range aiChatWriters.items {
		if writer.owner == a {
			writers[writer] = true
		}
	}
	aiChatWriters.Unlock()
	return writers
}

func (a *app) aiChatWriterError() string {
	failed, conflict := false, false
	for writer := range a.aiChatOwnedWriters(a.allAIChatRuntimes()) {
		writer.mu.Lock()
		for _, err := range writer.failed {
			failed = true
			conflict = conflict || errors.Is(err, chatstore.ErrConflict)
		}
		writer.mu.Unlock()
	}
	if conflict {
		return "AI Chat: local session changed elsewhere; conflicting snapshot is retained in memory and will not overwrite it."
	}
	if failed {
		return "AI Chat: local save failed; unsaved sessions remain in memory and will be retried."
	}
	return ""
}

func aiChatBusyForClose(chat *aiChat) bool {
	chat.mu.Lock()
	pending := chat.queuedUpdates != 0 || chat.closing
	chat.mu.Unlock()
	return pending || chat.starting || chat.sending || chat.configuring || chat.promptPreparing || chat.editing || chat.branch != nil || len(chat.permissions) != 0
}

func (a *app) canCloseAIChats() bool {
	for _, chat := range a.allAIChatRuntimes() {
		if aiChatBusyForClose(chat) {
			a.aiChatState.quitSaveError = "AI Chat: wait for active sessions and queued updates to finish, or cancel the active turn before closing."
			if a.window != nil {
				a.window.AIPanelOpen = true
				a.invalidate()
			}
			return false
		}
	}
	return true
}

func (a *app) closeAllAIChats() bool {
	if a.window != nil {
		a.registerAIChatRuntime(a.aiChatState)
	}
	chats := a.allAIChatRuntimes()
	if !a.canCloseAIChats() {
		return false
	}
	a.saveScheduledAIChats()
	preflight := true
	for writer := range a.aiChatOwnedWriters(chats) {
		if !writer.flush(false) {
			preflight = false
		}
	}
	if !preflight {
		a.aiChatState.quitSaveError = "AI Chat: cannot close while local sessions remain unsaved. Fix storage and retry."
		if a.window != nil {
			a.window.AIPanelOpen = true
			a.invalidate()
		}
		return false
	}
	var gated []*aiChat
	for _, chat := range chats {
		chat.mu.Lock()
		if chat.closing || chat.queuedUpdates != 0 {
			chat.mu.Unlock()
			for _, previous := range gated {
				previous.mu.Lock()
				previous.closing = false
				previous.mu.Unlock()
			}
			a.aiChatState.quitSaveError = "AI Chat: wait for active sessions and queued updates to finish, or cancel the active turn before closing."
			if a.window != nil {
				a.window.AIPanelOpen = true
				a.invalidate()
			}
			return false
		}
		chat.closing = true
		chat.mu.Unlock()
		gated = append(gated, chat)
	}
	for _, chat := range chats {
		id, cwd, revision := chat.localID, chat.localCwd, chat.localRevision
		a.closeAIChatFor(chat)
		chat.localID, chat.localCwd, chat.localRevision = id, cwd, revision
		chat.mu.Lock()
		chat.closing = false
		chat.mu.Unlock()
		if id != "" {
			chat.archive = true
			chat.archiveStatus = "session stopped during workspace close"
			chat.attempted = true
		}
	}
	ok := true
	for writer := range a.aiChatOwnedWriters(chats) {
		if writer.flush(true) {
			for _, chat := range chats {
				if chat.localWriter == writer {
					chat.localWriter = nil
				}
			}
		} else {
			ok = false
		}
	}
	if !ok {
		for _, chat := range chats {
			if !chat.archive {
				chat.archive = true
				chat.archiveStatus = "session stopped during workspace close"
				chat.attempted = true
			}
		}
		a.aiChatState.quitSaveError = "AI Chat: cannot close while local sessions remain unsaved. Fix storage and retry."
		if a.window != nil {
			a.window.AIPanelOpen = true
			a.invalidate()
		}
	} else if a.aiChatState != nil {
		a.aiChatState.quitSaveError = ""
	}
	return ok
}

func (a *app) cancelStaleAIChatLoads() {
	workspace := a.aiChatWorkspaceKey()
	for _, chat := range a.allAIChatRuntimes() {
		if chat.sessionLoadWorkspace == "" || chat.sessionLoadWorkspace == workspace {
			continue
		}
		a.discardAIChatLoad(chat, chat.sessionLoadPrevious, "AI Chat: workspace changed while loading the session; retry or select a session.")
	}
}

// discardAIChatLoad removes a placeholder that never acquired a transcript or client.
func (a *app) discardAIChatLoad(chat, previous *aiChat, message string) {
	chat.mu.Lock()
	chat.gen++
	chat.mu.Unlock()
	chat.starting = false
	if chat.sessionLoadCancel != nil {
		chat.sessionLoadCancel()
	}
	chat.sessionLoadCancel = nil
	chat.sessionLoadWorkspace = ""
	chat.sessionLoadPrevious = nil
	for workspace, chats := range a.aiChatRuntimes {
		kept := chats[:0]
		for _, existing := range chats {
			if existing != chat {
				kept = append(kept, existing)
			}
		}
		if len(kept) == 0 {
			delete(a.aiChatRuntimes, workspace)
		} else {
			a.aiChatRuntimes[workspace] = kept
		}
	}
	if a.aiChatState == chat {
		registered := false
		for _, chats := range a.aiChatRuntimes {
			for _, existing := range chats {
				registered = registered || existing == previous
			}
		}
		if !registered || previous == nil || !a.aiChatRuntimeInWorkspace(previous) {
			previous = &aiChat{restoreChecked: true}
		}
		a.aiChatState = previous
		a.registerAIChatRuntime(previous)
	}
	if previous != nil {
		previous.storeError = message
	}
	a.invalidate()
}

// aiChatRuntimeSessions returns a separate slice, not copies of session state.
func (a *app) aiChatRuntimeSessions() []*aiChat {
	a.registerAIChatRuntime(a.aiChatState)
	return append([]*aiChat(nil), a.aiChatRuntimes[aiChatWorkspaceKey(a.root, nil)]...)
}

func (a *app) aiChatRuntimeByLocalID(id string) *aiChat {
	if id == "" {
		return nil
	}
	for _, chat := range a.aiChatRuntimeSessions() {
		if chat.localID == id {
			return chat
		}
	}
	return nil
}

func (a *app) aiChatBranchReservesLocalID(id string) bool {
	if id == "" {
		return false
	}
	for _, chat := range a.allAIChatRuntimes() {
		if chat.branch != nil && chat.branch.oldLocalID == id {
			return true
		}
	}
	return false
}

// activateAIChatRuntime only selects an already registered runtime.
func (a *app) selectAIChatRuntime(chat *aiChat) bool {
	if !a.aiChatRuntimeInWorkspace(chat) {
		a.aiChatState.storeError = "AI Chat: session is outside this workspace."
		a.invalidate()
		return false
	}
	if chat == a.aiChatState {
		return true
	}
	a.registerAIChatRuntime(a.aiChatState)
	chat.sessionsOpen = a.aiChatState.sessionsOpen
	chat.sessionsLoaded = false
	a.aiChatState = chat
	a.registerAIChatRuntime(chat)
	if chat.localID != "" && !chat.starting {
		a.rememberAIChatSessionFor(chat, chat.localID)
	}
	a.invalidate()
	return true
}

func (a *app) activateAIChatRuntime(id string) bool {
	chat := a.aiChatRuntimeByLocalID(id)
	if chat == nil {
		return false
	}
	return a.selectAIChatRuntime(chat)
}
