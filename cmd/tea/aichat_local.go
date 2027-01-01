package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"

	"sync"
	"time"

	sdk "github.com/coder/acp-go-sdk"
	"github.com/egoist/mygo/ui"

	"tea/internal/acp"
	"tea/internal/chatstore"
)

var errAIChatSnapshotVersion = errors.New("unsupported AI Chat snapshot version")

type aiChatStoredAttachment struct {
	Root      string `json:"root"`
	Path      string `json:"path"`
	LineStart int    `json:"lineStart"`
	LineEnd   int    `json:"lineEnd"`
}

type aiChatStoredMessage struct {
	Role         string                     `json:"role"`
	Text         string                     `json:"text"`
	Partial      bool                       `json:"partial,omitempty"`
	ID           string                     `json:"id,omitempty"`
	Fields       map[string]json.RawMessage `json:"fields,omitempty"`
	UserText     string                     `json:"userText,omitempty"`
	Attachments  []aiChatStoredAttachment   `json:"attachments,omitempty"`
	PromptBlocks []acp.Content              `json:"promptBlocks,omitempty"`
	NonText      bool                       `json:"nonText,omitempty"`
	PromptStatus string                     `json:"promptStatus,omitempty"`
}

type aiChatStoredUpdate struct {
	MessageIndex int             `json:"messageIndex"`
	Data         json.RawMessage `json:"data"`
}

type aiChatSnapshot struct {
	Version       int                   `json:"version"`
	Messages      []aiChatStoredMessage `json:"messages"`
	Updates       []aiChatStoredUpdate  `json:"updates,omitempty"`
	BranchPending bool                  `json:"branchPending,omitempty"`
	BranchStatus  string                `json:"branchStatus,omitempty"`
}

func (chat *aiChat) recordAIChatUpdate(data json.RawMessage) {
	chat.rawUpdates = append(chat.rawUpdates, aiChatStoredUpdate{MessageIndex: len(chat.messages) - 1, Data: append(json.RawMessage(nil), data...)})
	chat.aiChatUpdate(data)
}

func aiChatNewLocalID() (string, error) {
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(id[:]), nil
}

func aiChatEncodeSnapshot(messages []aiChatMessage, updates []aiChatStoredUpdate, branchPending bool) ([]byte, error) {
	return json.Marshal(aiChatCopySnapshot(messages, updates, branchPending))
}

func aiChatDecodeSnapshot(data []byte) ([]aiChatMessage, []aiChatStoredUpdate, bool, error) {
	var snapshot aiChatSnapshot
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return nil, nil, false, err
	}
	if snapshot.Version != 1 {
		return nil, nil, false, errAIChatSnapshotVersion
	}
	messages := make([]aiChatMessage, 0, len(snapshot.Messages))
	for _, item := range snapshot.Messages {
		m := aiChatMessage{role: item.Role, text: item.Text, id: item.ID, fields: item.Fields, userText: item.UserText, promptBlocks: item.PromptBlocks, nonText: item.NonText, promptStatus: item.PromptStatus}
		for _, attachment := range item.Attachments {
			m.attachments = append(m.attachments, aiChatAttachment{root: attachment.Root, path: attachment.Path, lineStart: attachment.LineStart, lineEnd: attachment.LineEnd})
		}
		messages = append(messages, m)
	}
	return messages, snapshot.Updates, snapshot.BranchPending, nil
}

// aiChatNormalizeTimelineIDs upgrades IDs saved before they became session-stable.
func aiChatNormalizeTimelineIDs(messages []aiChatMessage, session string) {
	for i := range messages {
		m := &messages[i]
		switch m.role {
		case "tool", "plan_update", "plan", "compaction_update":
		default:
			continue
		}
		gen, rest, ok := strings.Cut(m.id, ":")
		if !ok || gen == "" {
			continue
		}
		if _, err := strconv.ParseUint(gen, 10, 64); err != nil {
			continue
		}
		id, ok := strings.CutPrefix(rest, session+":")
		if ok {
			m.id = aiChatTimelineID(session, id)
		}
	}
}

// scheduleLocalAIChatFor coalesces streaming updates before copying the transcript.
func (a *app) scheduleLocalAIChatFor(chat *aiChat) {
	if chat.localID == "" || chat.archive || chat.snapshotScheduled {
		return
	}
	chat.snapshotScheduled = true
	chat.snapshotEpoch++
	epoch := chat.snapshotEpoch
	time.AfterFunc(150*time.Millisecond, func() {
		a.post(func() {
			if chat.snapshotScheduled && chat.snapshotEpoch == epoch {
				a.saveLocalAIChatFor(chat)
			}
		})
	})
}

func (a *app) saveLocalAIChat() {
	a.saveLocalAIChatFor(a.aiChatState)
}

func (a *app) saveLocalAIChatFor(chat *aiChat) {
	chat.snapshotScheduled = false
	chat.snapshotEpoch++
	if chat.localID == "" || chat.archive {
		return
	}
	chat.mu.Lock()
	sid := chat.session
	chat.mu.Unlock()
	if sid == "" {
		return
	}
	writer := a.ensureAIChatLocalWriterFor(chat)
	snapshot := aiChatCopySnapshot(chat.messages, chat.rawUpdates, chat.branch != nil)
	if chat.branch != nil {
		snapshot.BranchStatus = chat.branch.failure
	}
	writer.enqueue(aiChatWrite{
		session:  chatstore.Session{ID: chat.localID, Provider: chat.provider, AgentSessionID: sid, Cwd: chat.localCwd, Title: aiChatSnapshotTitle(chat.messages), UpdatedAt: time.Now().UnixMilli(), Revision: chat.localRevision},
		snapshot: snapshot,
	})
}

func (a *app) ensureAIChatLocalWriter() *aiChatLocalWriter {
	return a.ensureAIChatLocalWriterFor(a.aiChatState)
}

func (a *app) ensureAIChatLocalWriterFor(chat *aiChat) *aiChatLocalWriter {
	if chat.localWriter == nil {
		chat.localWriter = newAIChatLocalWriter(a, func(failure error) {
			a.post(func() {
				if errors.Is(failure, chatstore.ErrConflict) {
					chat.writeError = "AI Chat: local session changed elsewhere; conflicting snapshot is retained in memory and will not overwrite it."
				} else if failure != nil {
					chat.writeError = "AI Chat: local save failed; unsaved sessions remain in memory and will be retried."
				} else {
					chat.writeError = ""
				}
				for _, chats := range a.aiChatRuntimes {
					for _, runtime := range chats {
						runtime.sessionsLoaded = false
					}
				}
				chat.sessionsLoaded = false
				a.invalidate()
			})
		})
	}
	return chat.localWriter
}

func (a *app) resetAIChatWorkspace() bool {
	if !a.closeAllAIChats() {
		return false
	}
	a.aiChatRuntimes = nil
	a.aiChatState = &aiChat{}
	return true
}

func aiChatWorkspaceSession(roots []string, sessions []chatstore.Session, selected string) string {
	var latest string
	for _, session := range sessions {
		candidate := sdk.SessionInfo{SessionId: sdk.SessionId(session.ID), Cwd: session.Cwd}
		if len(aiChatFilterWorkspaceSessions(roots, []sdk.SessionInfo{candidate})) == 0 {
			continue
		}
		if latest == "" {
			latest = session.ID
		}
		if session.ID == selected {
			return selected
		}
	}
	return latest
}

// restoreOrStartAIChat runs once per workspace, before automatic session creation.
func (a *app) restoreOrStartAIChat() {
	chat := a.aiChatState
	a.registerAIChatRuntime(chat)
	if chat.restoreChecked {
		a.startAIChat()
		return
	}
	chat.restoreChecked = true
	if chat.attempted || chat.archive || chat.starting {
		return
	}
	store, err := chatstore.Open()
	var sessions []chatstore.Session
	if err == nil {
		sessions, err = store.List()
		if closeErr := store.Close(); err == nil {
			err = closeErr
		}
	}
	chat.attempted = true
	if err != nil {
		chat.restoreFailed = true
		chat.err = "AI Chat: cannot read local sessions; retry before starting a new session."
		return
	}
	selected, err := aiChatReadWorkspaceSession(a.aiChatWorkspaceKey())
	if err != nil {
		chat.restoreFailed = true
		chat.err = "AI Chat: cannot read the active workspace session; retry before starting a new session."
		return
	}
	chat.restoreFailed = false
	chat.err = ""
	chat.storeError = ""
	roots := append([]string{a.root}, a.window.AdditionalRoots...)
	latest := aiChatWorkspaceSession(roots, sessions, selected)
	if latest != "" {
		a.openLocalAIChatSession(latest)
		if !a.aiChatState.starting && a.aiChatState.localID != latest {
			chat.restoreFailed = true
			chat.err = "AI Chat: cannot restore the local session; retry or select a session."
		}
		return
	}
	if selected != "" {
		chat.restoreFailed = true
		chat.err = "AI Chat: the last active session is no longer available; select a session or start a new one."
		return
	}
	chat.attempted = false
	a.startAIChat()
}

func (a *app) aiChatSessionsView(c *ui.Context) {
	chat, p := a.aiChatState, a.pal
	if !chat.sessionsLoaded {
		store, err := chatstore.Open()
		if err == nil {
			chat.localSessions, err = store.List()
			if closeErr := store.Close(); err == nil {
				err = closeErr
			}
		}
		chat.sessionsLoaded = true
		if err != nil {
			chat.sessionsError = "Cannot read local sessions."
			chat.localSessions = nil
		} else {
			chat.sessionsError = ""
			chat.localBranchStatus = make(map[string]string)
			for _, session := range chat.localSessions {
				var metadata struct {
					BranchPending bool   `json:"branchPending"`
					BranchStatus  string `json:"branchStatus"`
				}
				if json.Unmarshal(session.Messages, &metadata) == nil && metadata.BranchPending {
					status := metadata.BranchStatus
					if status == "" {
						status = "incomplete or interrupted"
					}
					chat.localBranchStatus[session.ID] = status
				}
			}
		}
	}
	groups := make(map[string][]chatstore.Session)
	var names []string
	for _, session := range chat.localSessions {
		candidate := sdk.SessionInfo{SessionId: sdk.SessionId(session.ID), Cwd: session.Cwd}
		if len(aiChatFilterWorkspaceSessions(append([]string{a.root}, a.window.AdditionalRoots...), []sdk.SessionInfo{candidate})) == 0 {
			continue
		}
		if _, ok := groups[session.Provider]; !ok {
			names = append(names, session.Provider)
		}
		groups[session.Provider] = append(groups[session.Provider], session)
	}
	slices.Sort(names)
	ui.Column(c.Key("ai-chat-sessions")).FillWidth().Grow(1).MinWidth(0).Background(p.chrome).BorderWidth(0, 0, 0, 1).BorderColor(p.seam()).Children(func() {
		ui.Row(c).Height(28).Padding(0, 6, 0, 12).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(p.border).Children(func() {
			ui.Text(c, "Sessions").Font(a.font.family).FontSize(12).FontWeight(700).TextColor(p.text).Grow(1)
			if a.iconButton(c.Key("ai-chat-sessions-refresh"), iconRefresh, "Refresh local sessions", false).Clicked() {
				chat.sessionsLoaded = false
				a.invalidate()
			}
		})
		ui.Scroll(c.Key("ai-chat-sessions-list")).TrackScroll(&chat.sessionsScroll).Grow(1).MinHeight(0).Children(func() {
			ui.Column(c).FillWidth().Padding(8, 12).Gap(8).Children(func() {
				if chat.sessionsError != "" {
					ui.Text(c, chat.sessionsError).Font(a.font.family).FontSize(11).TextColor(p.danger)
				} else if len(names) == 0 {
					ui.Text(c, "No local sessions for this workspace.").Font(a.font.family).FontSize(11).TextColor(p.muted)
				}
				for i, runtime := range a.aiChatRuntimeSessions() {
					found := false
					for _, session := range chat.localSessions {
						if runtime.localID != "" && session.ID == runtime.localID {
							found = true
							break
						}
					}
					if found || (runtime.localID == "" && !runtime.starting && runtime.err == "" && runtime.input == "" && len(runtime.attachments) == 0) {
						continue
					}
					title := runtime.localID
					if title == "" {
						title = "New session"
					}
					button := ui.ButtonBase(c.Key("runtime-session-"+strconv.Itoa(i))).Label("Open session "+title).FillWidth().Padding(4, 6).Radius(4)
					if runtime == chat {
						button.Background(p.selected)
					}
					button.Children(func() {
						ui.Row(c).FillWidth().Gap(4).AlignItems(ui.Center).Children(func() {
							ui.Text(c, title).Font(a.font.family).FontSize(12).TextColor(p.text).Grow(1).Shrink(1)
							if runtime.starting || runtime.sending || runtime.configuring || runtime.promptPreparing {
								ui.Spinner(c.Key("runtime-session-spinner-"+strconv.Itoa(i))).Size(10, 10).TextColor(p.muted).Label("Session busy")
							}
							if len(runtime.permissions) > 0 {
								ui.Text(c, "Permission").FontSize(10).TextColor(p.danger).Padding(0, 4).Radius(5).Background(p.danger.Alpha(0.12))
							}
						})
					})
					if button.Clicked() {
						a.selectAIChatRuntime(runtime)
					}
				}
				for _, name := range names {
					ui.Text(c, name).Font(a.font.family).FontSize(12).FontWeight(700).TextColor(p.text)
					for _, session := range groups[name] {
						title := session.Title
						if title == "" {
							title = session.ID
						}
						if status := chat.localBranchStatus[session.ID]; status != "" {
							title = "[" + status + "] " + title
						}
						ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
							button := ui.ButtonBase(c.Key("local-session-"+session.ID)).Label("Open session "+title).Grow(1).MinWidth(0).Padding(4, 6).Radius(4)
							if session.ID == chat.localID && chat.localID != "" {
								button.Background(p.selected)
							} else if button.Hovered() {
								button.Background(p.hover)
							}
							runtime := a.aiChatRuntimeByLocalID(session.ID)
							button.Children(func() {
								ui.Column(c).FillWidth().Gap(2).Children(func() {
									ui.Row(c).FillWidth().Gap(4).AlignItems(ui.Center).Children(func() {
										ui.Text(c, title).Font(a.font.family).FontSize(12).TextColor(p.text).Grow(1).Shrink(1)
										if runtime != nil && (runtime.starting || runtime.sending || runtime.configuring || runtime.promptPreparing) {
											ui.Spinner(c.Key("local-session-spinner-"+session.ID)).Size(10, 10).TextColor(p.muted).Label("Session busy")
										}
										if runtime != nil && len(runtime.permissions) > 0 {
											ui.Text(c, "Permission").FontSize(10).TextColor(p.danger).Padding(0, 4).Radius(5).Background(p.danger.Alpha(0.12))
										}
									})
									ui.Text(c, session.ID).Font(a.font.family).FontSize(10).TextColor(p.muted)
									ui.Text(c, session.Cwd).Font(a.font.family).FontSize(10).TextColor(p.muted)
								})
							})
							if button.Clicked() {
								a.openLocalAIChatSession(session.ID)
							}
							if runtime != nil && session.ID != chat.localID && a.iconButton(c.Key("close-local-session-"+session.ID), iconX, "Close idle session", false).Clicked() {
								a.confirmCloseIdleAIChatRuntime(runtime, session.ID)
							}
							if a.iconButton(c.Key("delete-local-session-"+session.ID), iconTrash, "Delete session", false).Clicked() {
								a.present(a.deleteAIChatConfirmation(session))
							}
						})
					}
				}
			})
		})
	})
}

func (a *app) openLocalAIChatSession(id string) {
	chat := a.aiChatState
	if a.aiChatBranchReservesLocalID(id) {
		chat.storeError = "AI Chat: this session is reserved by an active edit; finish or cancel the edit, then retry."
		return
	}
	if a.activateAIChatRuntime(id) {
		return
	}
	if chat.localWriter != nil && chat.localWriter.hasPending(id) {
		chat.storeError = "AI Chat: session has unsaved changes; retry opening after the save completes."
		return
	}
	store, err := chatstore.Open()
	if err != nil {
		chat.storeError = "AI Chat: cannot open local sessions."
		return
	}
	session, err := store.Get(id)
	if closeErr := store.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		chat.storeError = "AI Chat: cannot read local session."
		return
	}
	messages, updates, branchPending, err := aiChatDecodeSnapshot(session.Messages)
	if err != nil {
		chat.storeError = "AI Chat: cannot read local transcript."
		return
	}
	aiChatNormalizeTimelineIDs(messages, session.AgentSessionID)
	candidate := sdk.SessionInfo{SessionId: sdk.SessionId(session.ID), Cwd: session.Cwd}
	if len(aiChatFilterWorkspaceSessions(append([]string{a.root}, a.window.AdditionalRoots...), []sdk.SessionInfo{candidate})) == 0 {
		chat.storeError = "AI Chat: session is outside this workspace."
		return
	}
	var snapshotInfo aiChatSnapshot
	_ = json.Unmarshal(session.Messages, &snapshotInfo)
	branchStatus := snapshotInfo.BranchStatus
	if branchPending && branchStatus == "" {
		branchStatus = "incomplete or interrupted"
	}

	config := aiChatResolveConfig(a.settings.Prefs, session.Provider, session.Cwd)
	workspace := a.aiChatWorkspaceKey()
	previous := chat
	chat = &aiChat{localID: session.ID, localCwd: session.Cwd, provider: session.Provider, restoreChecked: true, attempted: true, starting: true, sessionLoadWorkspace: workspace, sessionLoadPrevious: previous}
	if !a.selectAIChatRuntime(chat) {
		return
	}
	chat.mu.Lock()
	gen := chat.gen
	chat.mu.Unlock()
	chat.starting = true
	chat.storeError = ""
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	chat.sessionLoadCancel = cancel
	go func() {
		defer cancel()
		var gate sync.Mutex
		active := false
		replaying := true
		var replay []json.RawMessage
		var buffered []json.RawMessage
		var replayWarning string
		handlers := a.aiChatHandlers(chat, gen+1)
		forwardUpdate, forwardPermission := handlers.OnUpdate, handlers.OnPermission
		handlers.OnUpdate = func(sid string, data json.RawMessage) {
			gate.Lock()
			defer gate.Unlock()
			if active {
				forwardUpdate(sid, data)
			} else if sid == session.AgentSessionID {
				copyOfUpdate := append(json.RawMessage(nil), data...)
				if replaying {
					replay = append(replay, copyOfUpdate)
				} else {
					buffered = append(buffered, copyOfUpdate)
				}
			}
		}
		handlers.OnPermission = func(ctx context.Context, req sdk.RequestPermissionRequest) sdk.PermissionOptionId {
			gate.Lock()
			ready := active
			gate.Unlock()
			if !ready {
				return ""
			}
			return forwardPermission(ctx, req)
		}
		var client *acp.Client
		var loadErr error
		if branchPending || snapshotInfo.Messages == nil || config.problem != "" || config.command == "" || session.AgentSessionID == "" {
			loadErr = errAIChatNoAgent
		} else {
			client, loadErr = acp.StartWithEnv(config.command, config.args, config.cwd, config.env, handlers)
			if loadErr == nil {
				stop := context.AfterFunc(ctx, func() { _ = client.Close() })
				if _, loadErr = client.Initialize(ctx); loadErr == nil {
					var info acp.SessionInfo
					info, loadErr = client.LoadSession(ctx, session.Cwd, session.AgentSessionID)
					gate.Lock()
					replaying = false
					gate.Unlock()
					if loadErr == nil && info.SessionID != session.AgentSessionID {
						loadErr = errAIChatSnapshotVersion
					}
					if loadErr == nil {
						replayWarning = aiChatReplayWarning(snapshotInfo, session.AgentSessionID, replay)
					}
				}
				if !stop() && loadErr == nil {
					loadErr = ctx.Err()
				}
			}
		}
		a.post(func() {
			chat.mu.Lock()
			current := chat.gen == gen
			chat.mu.Unlock()
			if !current {
				if client != nil {
					go client.Close()
				}
				return
			}
			if workspace != a.aiChatWorkspaceKey() {
				if client != nil {
					go client.Close()
				}
				a.discardAIChatLoad(chat, previous, "AI Chat: workspace changed while loading the session; retry or select a session.")
				return
			}
			if !config.equal(aiChatResolveConfig(a.settings.Prefs, session.Provider, session.Cwd)) {
				loadErr = errAIChatNoAgent
				branchStatus = "provider configuration changed while loading"
			}
			gate.Lock()
			defer gate.Unlock()

			if loadErr != nil && branchStatus == "" {
				branchStatus = "agent session could not be loaded or saved history is invalid"
			}
			if chat.localWriter != nil && !chat.localWriter.bindRevision(session.ID, session.Revision) {
				if client != nil {
					go client.Close()
				}
				a.discardAIChatLoad(chat, previous, "AI Chat: session has unsaved changes; retry opening after the save completes.")
				return
			}
			if chat.snapshotScheduled {
				a.saveLocalAIChatFor(chat)
			}
			a.cancelAIChatPermissionsFor(chat)
			chat.mu.Lock()
			oldClient := chat.client
			chat.gen++
			chat.client = nil
			chat.session = ""
			chat.config = config
			if loadErr == nil {
				chat.client = client
				chat.session = session.AgentSessionID
			}
			chat.mu.Unlock()
			if oldClient != nil {
				go oldClient.Close()
			}
			if loadErr != nil && client != nil {
				go client.Close()
			}
			chat.starting = false
			chat.sessionLoadCancel = nil
			chat.sessionLoadWorkspace = ""
			chat.sessionLoadPrevious = nil
			chat.attempted = true
			chat.restoreFailed = false
			chat.newSessionDraft = nil
			chat.provider = session.Provider
			chat.localID = session.ID
			chat.localRevision = session.Revision
			chat.localCwd = session.Cwd
			chat.messages = messages
			chat.rawUpdates = updates
			chat.archive = loadErr != nil
			chat.archiveStatus = branchStatus
			chat.failedBranch = nil
			chat.branch = nil
			chat.contextLost = false
			chat.pending = nil
			chat.warning = replayWarning
			chat.err = ""
			a.rememberAIChatSessionFor(chat, session.ID)
			if loadErr == nil {
				if aiChatApplyBufferedMetadata(chat, buffered) {
					chat.warning += " Agent sent updates after replay; some updates were omitted to avoid duplicating history, so the agent's context may differ."
				}
				active = true
			}
			buffered = nil
			chat.messagesScroll.Y = 1e30
			a.invalidate()
		})
	}()
}
