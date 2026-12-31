package main

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	sdk "github.com/coder/acp-go-sdk"
	"github.com/egoist/mygo/ui"

	"tea/internal/acp"
)

type aiChatProviderSessions struct {
	config   aiChatConfig
	status   string
	sessions []sdk.SessionInfo
}

func (a *app) aiChatRemoteSessionsView(c *ui.Context) {
	chat := a.aiChatState
	p := a.pal
	if !chat.sessionsLoaded && !chat.sessionsLoading && !chat.starting {
		a.loadAIChatSessions()
	}
	provider := chat.config.provider
	ui.Column(c.Key("ai-chat-sessions")).Width(220).Shrink(0).MinWidth(0).
		Background(p.chrome).BorderWidth(0, 0, 0, 1).BorderColor(p.seam()).Children(func() {
		ui.Row(c).Height(28).Padding(0, 6, 0, 12).AlignItems(ui.Center).
			BorderWidth(0, 0, 1, 0).BorderColor(p.border).Children(func() {
			ui.Text(c, "Sessions").FontSize(12).FontWeight(700).TextColor(p.text).Grow(1)
			if a.iconButton(c.Key("ai-chat-sessions-refresh"), iconRefresh, "Refresh active provider sessions", false).Clicked() && !chat.sessionsLoading {
				chat.sessionsLoaded = false
				a.loadAIChatSessions()
			}
		})
		ui.Scroll(c.Key("ai-chat-sessions-list")).TrackScroll(&chat.sessionsScroll).Grow(1).MinHeight(0).Children(func() {
			ui.Column(c).FillWidth().Padding(8, 12).Gap(8).Children(func() {
				ui.Text(c, "Other providers are not queried automatically. Starting them may authenticate, access the network, or incur costs. No new sessions are created.").FontSize(11).TextColor(p.muted)
				if chat.sessionsScanCancel == nil {
					button := ui.ButtonBase(c.Key("ai-chat-sessions-scan")).Label("Query other providers").Padding(4, 8).Background(p.fill).Radius(6)
					button.Children(func() { ui.Text(c, "Query other providers").FontSize(11).TextColor(p.fillText) })
					if button.Clicked() {
						a.scanAIChatProviders()
					}
				} else {
					button := ui.ButtonBase(c.Key("ai-chat-sessions-cancel")).Label("Cancel provider query").Padding(4, 8).Radius(6)
					button.Children(func() { ui.Text(c, "Cancel provider query").FontSize(11).TextColor(p.muted) })
					if button.Clicked() {
						chat.sessionsScanCancel()
					}
				}
				if provider != "" {
					status := "Start an agent to list sessions."
					switch {
					case chat.starting || chat.sessionsLoading:
						status = "Loading sessions…"
					case chat.sessionsError != "":
						status = chat.sessionsError
					case chat.sessionsLoaded:
						status = ""
					}
					a.aiChatSessionsGroup(c, provider, provider+" (active)", status, chat.sessions)
				}
				for _, name := range slices.Sorted(maps.Keys(a.settings.Prefs.AgentACP)) {
					if name == provider {
						continue
					}
					result, ok := chat.otherSessions[name]
					status := "Not queried."
					if ok {
						current := aiChatResolveConfig(a.settings.Prefs, name, a.aiChatConfig().cwd)
						if !result.config.equal(current) {
							status = "Configuration changed; query again."
							result.sessions = nil
						} else {
							status = result.status
						}
					}
					a.aiChatSessionsGroup(c, name, name, status, result.sessions)
				}
				ui.Text(c, "Select a session to resume it. Results are snapshots; query again to refresh. Archived sessions are excluded by default.").FontSize(11).TextColor(p.muted)
			})
		})
	})
}

func aiChatFilterWorkspaceSessions(workspaceRoots []string, sessions []sdk.SessionInfo) []sdk.SessionInfo {
	roots := make([]string, 0, len(workspaceRoots))
	for _, root := range workspaceRoots {
		if root == "" {
			continue
		}
		if path, err := filepath.Abs(root); err == nil {
			roots = append(roots, filepath.Clean(path))
		}
	}
	filtered := make([]sdk.SessionInfo, 0, len(sessions))
	for _, session := range sessions {
		if session.Cwd == "" {
			continue
		}
		path, err := filepath.Abs(session.Cwd)
		if err != nil {
			continue
		}
		path = filepath.Clean(path)
		for _, root := range roots {
			if path == root || (runtime.GOOS == "windows" && strings.EqualFold(path, root)) {
				filtered = append(filtered, session)
				break
			}
		}
	}
	return filtered
}

func (a *app) aiChatSessionsGroup(c *ui.Context, provider, name, status string, sessions []sdk.SessionInfo) {
	filtered := aiChatFilterWorkspaceSessions(append([]string{a.root}, a.window.AdditionalRoots...), sessions)
	if status == "" && len(filtered) == 0 {
		status = "No sessions reported for this workspace."
	}
	p := a.pal
	ui.Text(c, name).FontSize(12).FontWeight(700).TextColor(p.text)
	if status != "" {
		ui.Text(c, status).FontSize(11).TextColor(p.muted)
	}
	for _, session := range filtered {
		title := string(session.SessionId)
		if session.Title != nil && strings.TrimSpace(*session.Title) != "" {
			title = *session.Title
		}
		button := ui.ButtonBase(c.Key("ai-chat-session-"+provider+"-"+string(session.SessionId))).Label("Open session "+title).FillWidth().Padding(4, 6).Radius(4)
		if button.Hovered() {
			button.Background(p.hover)
		}
		button.Children(func() {
			ui.Column(c).FillWidth().Gap(2).Children(func() {
				ui.Text(c, title).FontSize(12).TextColor(p.text)
				if session.Title != nil && title != string(session.SessionId) {
					ui.Text(c, string(session.SessionId)).FontSize(10).TextColor(p.muted)
				}
				if session.Cwd != "" {
					ui.Text(c, session.Cwd).FontSize(10).TextColor(p.muted)
				}
				if session.UpdatedAt != nil && *session.UpdatedAt != "" {
					ui.Text(c, *session.UpdatedAt).FontSize(10).TextColor(p.muted)
				}
			})
		})
		if button.Clicked() {
			a.openAIChatSession(provider, session)
		}
	}
}

func (a *app) openAIChatSession(provider string, session sdk.SessionInfo) {
	chat := a.aiChatState
	if chat.starting || chat.sending || chat.configuring || chat.editing || session.SessionId == "" || session.Cwd == "" {
		return
	}
	config := aiChatResolveConfig(a.settings.Prefs, provider, a.aiChatConfig().cwd)
	if config.problem != "" || config.command == "" {
		chat.err = "AI Chat: provider configuration unavailable"
		a.invalidate()
		return
	}
	chat.mu.Lock()
	gen := chat.gen
	chat.mu.Unlock()
	chat.starting = true
	chat.err = ""
	sid := string(session.SessionId)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	chat.sessionLoadCancel = cancel
	go func() {
		defer cancel()
		var mu sync.Mutex
		var updates []json.RawMessage
		active := false
		handlers := a.aiChatHandlers(chat, gen+1)
		forwardUpdate, forwardPermission := handlers.OnUpdate, handlers.OnPermission
		handlers.OnUpdate = func(id string, data json.RawMessage) {
			mu.Lock()
			defer mu.Unlock()
			if !active {
				if id == sid {
					updates = append(updates, append(json.RawMessage(nil), data...))
				}
				return
			}
			forwardUpdate(id, data)
		}
		handlers.OnPermission = func(ctx context.Context, req sdk.RequestPermissionRequest) sdk.PermissionOptionId {
			mu.Lock()
			ready := active
			mu.Unlock()
			if !ready {
				return ""
			}
			return forwardPermission(ctx, req)
		}
		client, err := acp.StartWithEnv(config.command, config.args, config.cwd, config.env, handlers)
		if err == nil {
			stopClose := context.AfterFunc(ctx, func() { _ = client.Close() })
			if _, err = client.Initialize(ctx); err == nil {
				var info acp.SessionInfo
				info, err = client.LoadSession(ctx, session.Cwd, sid)
				if err == nil && info.SessionID != sid {
					err = errors.New("agent returned a different session ID")
				}
			}
			if !stopClose() && err == nil {
				err = ctx.Err()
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
			chat.starting = false
			chat.sessionLoadCancel = nil
			if err != nil || !config.equal(aiChatResolveConfig(a.settings.Prefs, provider, a.aiChatConfigFor(chat).cwd)) {
				if client != nil {
					go client.Close()
				}
				if err != nil {
					chat.err = "AI Chat: cannot load session; agent rejected the request or does not support loading"
				} else {
					chat.err = "AI Chat: provider configuration changed while loading session"
				}
				a.invalidate()
				return
			}
			a.cancelAIChatPermissionsFor(chat)
			if chat.sessionsScanCancel != nil {
				chat.sessionsScanCancel()
				chat.sessionsScanCancel = nil
			}
			chat.mu.Lock()
			oldClient := chat.client
			chat.gen++
			chat.client, chat.session, chat.config = client, sid, config
			chat.mu.Unlock()
			chat.provider = provider
			chat.attempted = true
			chat.messages = nil
			chat.failedBranch = nil
			chat.branch = nil
			chat.contextLost = false
			chat.pending = nil
			chat.warning = ""
			chat.sessions = nil
			chat.sessionsLoading = false
			chat.sessionsLoaded = false
			chat.sessionsError = ""
			chat.otherSessions = nil
			mu.Lock()
			for _, update := range updates {
				chat.aiChatUpdate(update)
			}
			for i := range chat.messages {
				chat.messages[i].partial = false
			}
			updates = nil
			active = true
			mu.Unlock()
			if oldClient != nil {
				go oldClient.Close()
			}
			chat.messagesScroll.Y = 1e30
			a.invalidate()
		})
	}()
}

func aiChatListSessions(ctx context.Context, client *acp.Client) ([]sdk.SessionInfo, error) {
	var sessions []sdk.SessionInfo
	var cursor *string
	seen := make(map[string]bool)
	for {
		page, err := client.ListSessions(ctx, acp.ListSessionsRequest{Cursor: cursor})
		if err != nil {
			return sessions, err
		}
		sessions = append(sessions, page.Sessions...)
		if page.NextCursor == nil {
			return sessions, nil
		}
		if seen[*page.NextCursor] {
			return sessions, errors.New("agent repeated a pagination cursor")
		}
		seen[*page.NextCursor] = true
		cursor = page.NextCursor
	}
}

func (a *app) loadAIChatSessions() {
	chat := a.aiChatState
	chat.mu.Lock()
	client, gen := chat.client, chat.gen
	ready := client != nil && chat.session != ""
	chat.mu.Unlock()
	if !ready || chat.sessionsLoading {
		return
	}
	chat.sessionsLoading = true
	chat.sessionsLoaded = false
	chat.sessionsError = ""
	chat.sessions = nil
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		sessions, err := aiChatListSessions(ctx, client)
		a.postAIChatFor(chat, gen, func() {
			chat.sessionsLoading = false
			chat.sessionsLoaded = true
			chat.sessions = sessions
			if err != nil {
				chat.sessionsError = "Session list incomplete or unavailable; check the agent configuration."
			}
			a.invalidate()
		})
	}()
}

// scanAIChatProviders starts other agents only after an explicit user action.
func (a *app) scanAIChatProviders() {
	chat := a.aiChatState
	if chat.sessionsScanCancel != nil {
		return
	}
	cwd := a.aiChatConfig().cwd
	var jobs []aiChatConfig
	chat.otherSessions = make(map[string]aiChatProviderSessions)
	for _, name := range slices.Sorted(maps.Keys(a.settings.Prefs.AgentACP)) {
		if name == chat.config.provider {
			continue
		}
		config := aiChatResolveConfig(a.settings.Prefs, name, cwd)
		jobs = append(jobs, config)
		chat.otherSessions[name] = aiChatProviderSessions{config: config, status: "Waiting to query."}
	}
	if len(jobs) == 0 {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	chat.sessionsScanCancel = cancel
	chat.mu.Lock()
	gen := chat.gen
	chat.mu.Unlock()
	go func() {
		defer cancel()
		for _, config := range jobs {
			result := aiChatProviderSessions{config: config}
			if ctx.Err() != nil {
				result.status = "Query cancelled; not queried."
			} else {
				a.postAIChatFor(chat, gen, func() {
					chat.otherSessions[config.provider] = aiChatProviderSessions{config: config, status: "Loading sessions…"}
					a.invalidate()
				})
				result.sessions, result.status = aiChatQueryProviderSessions(ctx, config)
			}
			a.postAIChatFor(chat, gen, func() {
				chat.otherSessions[config.provider] = result
				a.invalidate()
			})
		}
		a.postAIChatFor(chat, gen, func() {
			chat.sessionsScanCancel = nil
			a.invalidate()
		})
	}()
}

func aiChatQueryProviderSessions(parent context.Context, config aiChatConfig) ([]sdk.SessionInfo, string) {
	if config.problem != "" {
		return nil, config.problem
	}
	if config.command == "" {
		return nil, "No agent command configured."
	}
	if parent.Err() != nil {
		return nil, "Query cancelled; not queried."
	}
	client, err := acp.StartWithEnv(config.command, config.args, config.cwd, config.env, acp.Handlers{})
	if err != nil {
		return nil, "Cannot start agent; check command and environment."
	}
	defer client.Close()
	ctx, cancel := context.WithTimeout(parent, 30*time.Second)
	defer cancel()
	if _, err = client.Initialize(ctx); err != nil {
		return nil, "Cannot initialize agent; check the agent configuration."
	}
	sessions, err := aiChatListSessions(ctx, client)
	if err != nil {
		return sessions, "Session list incomplete or unavailable; check the agent configuration."
	}
	if len(sessions) == 0 {
		return nil, "No sessions reported."
	}
	return sessions, ""
}
