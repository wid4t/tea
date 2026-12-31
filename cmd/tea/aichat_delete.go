package main

import (
	"context"
	"database/sql"
	"errors"
	"time"

	sdk "github.com/coder/acp-go-sdk"

	"tea/internal/acp"
	"tea/internal/chatstore"
)

// aiChatDeleteProjects includes every project in every window, plus the caller.
func (a *app) aiChatDeleteProjects() []*app {
	projects := []*app{a}
	if a.host != nil {
		for _, project := range a.host.everyProject() {
			if project != nil && project != a {
				projects = append(projects, project)
			}
		}
	}
	return projects
}

func aiChatDeleteRuntimeBusy(projects []*app, id string) bool {
	for _, project := range projects {
		for _, chat := range project.allAIChatRuntimes() {
			if chat.localID == id || (chat.branch != nil && chat.branch.oldLocalID == id) {
				return true
			}
		}
	}
	return false
}

func (a *app) deleteAIChatConfirmation(session chatstore.Session) *confirm {
	return &confirm{
		title:   "Delete session?",
		message: "This permanently deletes the local transcript and, if supported, the agent session. This cannot be undone. If agent deletion is unsupported or there is no agent session, only the local transcript is deleted. Shared agent sessions and active or open sessions cannot be deleted. The UI will freeze during deletion; the agent request has a 15-second timeout and other local session writes may wait. Active agents, including those in other Tea processes, cannot be reliably detected or protected. If agent deletion fails or times out, its outcome may be uncertain and the local session will be kept.",
		ok:      "Delete session", danger: true,
		run: func() { a.deleteAIChatSession(session, session.AgentSessionID != "") },
	}
}

func aiChatDeleteAgentRuntimeBusy(projects []*app, id string) bool {
	if id == "" {
		return false
	}
	for _, project := range projects {
		for _, chat := range project.allAIChatRuntimes() {
			chat.mu.Lock()
			busy := chat.starting || chat.session == id || (chat.branch != nil && chat.branch.oldSID == id)
			chat.mu.Unlock()
			if busy {
				return true
			}
		}
	}
	return false
}

func aiChatDeletePendingMatches(id string, pending, target chatstore.Session, deleteAgent bool) bool {
	return id == target.ID || (deleteAgent && target.AgentSessionID != "" && pending.AgentSessionID == target.AgentSessionID)
}

func aiChatDeleteAgentResult(err error) (deleted, unsupported bool, result error) {
	if errors.Is(err, acp.ErrDeleteSessionUnsupported) {
		return false, true, nil
	}
	return err == nil, false, err
}

func aiChatDeleteAgent(ctx context.Context, config aiChatConfig, id string) error {
	if config.problem != "" || config.command == "" {
		return errors.New("agent configuration unavailable")
	}
	type result struct {
		client *acp.Client
		err    error
	}
	started := make(chan result)
	go func() {
		client, err := acp.StartWithEnv(config.command, config.args, config.cwd, config.env, acp.Handlers{})
		select {
		case started <- result{client, err}:
		case <-ctx.Done():
			if client != nil {
				_ = client.Close()
			}
		}
	}()
	var r result
	select {
	case r = <-started:
	case <-ctx.Done():
		return ctx.Err()
	}
	if r.err != nil {
		return r.err
	}
	defer r.client.Close()
	stop := context.AfterFunc(ctx, func() { _ = r.client.Close() })
	defer stop()
	if _, err := r.client.Initialize(ctx); err != nil {
		return err
	}
	_, err := r.client.DeleteSession(ctx, acp.DeleteSessionRequest{SessionId: sdk.SessionId(id)})
	return err
}

func aiChatIdleRuntimeCanClose(chat *aiChat, id string) bool {
	return chat != nil && id != "" && chat.localID == id && !aiChatBusyForClose(chat) &&
		!chat.snapshotScheduled && len(chat.pending) == 0 && chat.input == "" && !chat.inputSubmit &&
		len(chat.attachments) == 0 && len(chat.failedBranch) == 0 && chat.newSessionDraft == nil
}

func (a *app) confirmCloseIdleAIChatRuntime(chat *aiChat, id string) {
	a.present(&confirm{
		title:   "Close session?",
		message: "Close this idle session without deleting its local transcript or agent session. Sessions with unsaved changes, drafts, or pending activity cannot be closed here.",
		ok:      "Close session",
		run:     func() { a.closeIdleAIChatRuntime(chat, id) },
	})
}

func (a *app) closeIdleAIChatRuntime(chat *aiChat, id string) {
	if !aiChatIdleRuntimeCanClose(chat, id) {
		a.aiChatState.storeError = "AI Chat: cannot close a busy session or one with a draft or unsaved snapshot."
		a.invalidate()
		return
	}
	aiChatWriters.Lock()
	writers := make([]*aiChatLocalWriter, 0, len(aiChatWriters.items))
	for writer := range aiChatWriters.items {
		writer.mu.Lock()
		writers = append(writers, writer)
	}
	pending := false
	for _, writer := range writers {
		_, exists := writer.pending[id]
		pending = pending || exists
	}
	chat.mu.Lock()
	blocked := chat.closing || chat.queuedUpdates != 0
	if !pending && !blocked {
		chat.closing = true
	}
	chat.mu.Unlock()
	for _, writer := range writers {
		writer.mu.Unlock()
	}
	aiChatWriters.Unlock()
	if pending || blocked {
		a.aiChatState.storeError = "AI Chat: wait for queued updates and local saves, or resolve the conflicting snapshot before closing."
		a.invalidate()
		return
	}
	// The closing gate rejects new ACP updates before closeAIChatFor advances gen.
	a.closeAIChatFor(chat)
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
		a.aiChatState = &aiChat{sessionsOpen: chat.sessionsOpen, restoreChecked: true}
		a.registerAIChatRuntime(a.aiChatState)
	}
	a.aiChatState.storeError = ""
	a.aiChatState.warning = "Session closed. The local transcript and agent session were not deleted."
	a.aiChatState.sessionsLoaded = false
	a.invalidate()
}

// Deletion stays on the UI thread: no session can be opened or switched between
// the runtime check and the transaction. Lock every writer while checking and
// deleting so a background enqueue cannot overtake the check.

func (a *app) deleteAIChatSession(session chatstore.Session, deleteAgent bool) {
	projects := a.aiChatDeleteProjects()
	if aiChatDeleteRuntimeBusy(projects, session.ID) {
		a.aiChatState.storeError = "AI Chat: this session is open or active in a window. Close its workspace or window before deleting it."
		a.invalidate()
		return
	}
	if deleteAgent && (session.Provider == "" || session.AgentSessionID == "" || aiChatDeleteAgentRuntimeBusy(projects, session.AgentSessionID)) {
		a.aiChatState.storeError = "AI Chat: agent session identity is missing or in use by an open session."
		a.invalidate()
		return
	}
	aiChatWriters.Lock()
	writers := make([]*aiChatLocalWriter, 0, len(aiChatWriters.items))
	for writer := range aiChatWriters.items {
		writer.mu.Lock()
		writers = append(writers, writer)
	}
	defer func() {
		for _, writer := range writers {
			writer.mu.Unlock()
		}
		aiChatWriters.Unlock()
	}()
	for _, writer := range writers {
		for id, pending := range writer.pending {
			if aiChatDeletePendingMatches(id, pending.session, session, deleteAgent) {
				a.aiChatState.storeError = "AI Chat: this session has an unsaved or conflicting snapshot. Resolve it before deleting."
				a.invalidate()
				return
			}
		}
	}
	a.aiChatState.storeError = ""
	store, err := chatstore.Open()
	agentDeleted := false
	agentUnsupported := false
	agentAttempted := false
	if err == nil {
		if deleteAgent {
			err = store.DeleteWithAgent(session.ID, session.Revision, func(current chatstore.Session) error {
				if current.Provider != session.Provider || current.AgentSessionID != session.AgentSessionID || current.Cwd != session.Cwd {
					return chatstore.ErrConflict
				}
				ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
				defer cancel()
				config := aiChatResolveConfig(a.settings.Prefs, current.Provider, current.Cwd)
				agentAttempted = true
				agentDeleted, agentUnsupported, err = aiChatDeleteAgentResult(aiChatDeleteAgent(ctx, config, current.AgentSessionID))
				return err
			})
		} else {
			err = store.Delete(session.ID, session.Revision)
		}
		closeErr := store.Close()
		if err == nil && closeErr != nil {
			a.aiChatState.storeError = "AI Chat: local deletion succeeded, but closing the database failed. Refresh the session list."
		}
	}
	if err != nil {
		if agentDeleted {
			a.aiChatState.storeError = "AI Chat: agent session was deleted, but local deletion failed or could not be confirmed. Refresh the session list."
		} else if agentUnsupported {
			a.aiChatState.storeError = "AI Chat: agent deletion is unsupported, but local deletion failed or could not be confirmed. Refresh the session list."
		} else if agentAttempted {
			a.aiChatState.storeError = "AI Chat: agent deletion failed or timed out. Its outcome may be uncertain; the local session was kept."
		} else {
			switch {
			case errors.Is(err, chatstore.ErrAgentShared):
				a.aiChatState.storeError = "AI Chat: another local session references this agent session, possibly through another provider."
			case errors.Is(err, chatstore.ErrAgentIdentityMissing):
				a.aiChatState.storeError = "AI Chat: agent session identity is missing. Refresh the session list."
			case errors.Is(err, chatstore.ErrConflict):
				a.aiChatState.storeError = "AI Chat: local session changed since confirmation. Refresh and try again."
			case errors.Is(err, sql.ErrNoRows):
				a.aiChatState.storeError = "AI Chat: local session no longer exists. Refresh the session list."
			default:
				a.aiChatState.storeError = "AI Chat: local deletion could not be confirmed. Refresh the session list. The agent session was not changed."
			}
		}
	} else if a.aiChatState.storeError == "" && !agentDeleted {
		if agentUnsupported {
			a.aiChatState.warning = "Local session deleted. The agent does not support session deletion; the agent session was not changed."
		} else {
			a.aiChatState.warning = "Local session deleted. The agent session was not changed."
		}
	}
	for _, project := range projects {
		for _, chat := range project.allAIChatRuntimes() {
			chat.sessionsLoaded = false
		}
		project.invalidate()
	}
}
