package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	sdk "github.com/coder/acp-go-sdk"
	"github.com/egoist/mygo/ui"

	"tea/internal/acp"
	"tea/internal/chatstore"
	"tea/internal/linediff"
	"tea/internal/settings"
	"tea/locales"
)

// aiChat is the state of the AI Chat pane: the ACP client, the session,
// and the messages shown.
type aiChat struct {
	mu                sync.Mutex
	closing           bool
	queuedUpdates     int
	client            *acp.Client
	session           string
	localID           string
	localRevision     int64
	localCwd          string
	storeError        string
	writeError        string
	quitSaveError     string
	archiveStatus     string
	archive           bool
	localSessions     []chatstore.Session
	localBranchStatus map[string]string
	localWriter       *aiChatLocalWriter
	snapshotScheduled bool
	snapshotEpoch     uint64
	gen               uint64
	config            aiChatConfig
	provider          string
	messages          []aiChatMessage
	rawUpdates        []aiChatStoredUpdate
	failedBranch      []aiChatMessage
	branch            *aiChatBranch
	contextLost       bool
	messagesScroll    ui.ScrollState
	sessionsOpen      bool

	sessionsLoaded bool
	sessionsError  string

	sessionsScroll ui.ScrollState

	sessionLoadCancel    context.CancelFunc
	sessionLoadWorkspace string
	sessionLoadPrevious  *aiChat
	pending              map[string][]json.RawMessage
	permissions          []*aiChatPermission
	permissionsOpen      bool
	permissionEpoch      uint64
	input                string
	inputSubmit          bool
	quoteFocus           bool
	editing              bool
	editIndex            int
	editText             string
	attachments          []aiChatAttachment
	newSessionDraft      *aiChatDraft
	picker               aiChatFilePicker
	// sending is whether a prompt is awaiting a response.
	sending         bool
	promptPreparing bool
	turn            uint64
	configuring     bool
	starting        bool
	attempted       bool
	restoreChecked  bool
	restoreFailed   bool
	// err is the last error, "" for none.
	err     string
	warning string
}

type aiChatDraft struct {
	input       string
	attachments []aiChatAttachment
}

type aiChatPermission struct {
	request sdk.RequestPermissionRequest
	ctx     context.Context
	result  chan sdk.PermissionOptionId
}

type aiChatBranch struct {
	messages    []aiChatMessage
	rawUpdates  []aiChatStoredUpdate
	oldSID      string
	oldLocalID  string
	oldRevision int64
	failure     string
	index       int
	text        string
}

type aiChatConfig struct {
	command        string
	args           []string
	model          string
	mode           string
	thought        string
	thoughtDefault string
	provider       string
	env            map[string]string
	problem        string
	cwd            string
}

func (c aiChatConfig) equal(other aiChatConfig) bool {
	return c.command == other.command && c.thoughtDefault == other.thoughtDefault && c.provider == other.provider && c.problem == other.problem && c.cwd == other.cwd && slices.Equal(c.args, other.args) && maps.Equal(c.env, other.env)
}

// aiChatMessage is one turn of the chat, as the pane shows it.
type aiChatMessage struct {
	role         string // "user", "assistant"
	text         string
	partial      bool // the assistant is still streaming
	id           string
	fields       map[string]json.RawMessage
	userText     string
	attachments  []aiChatAttachment
	promptBlocks []acp.Content
	nonText      bool
	promptStatus string
}

// toggleAIChat opens or closes the AI Chat pane.
func (a *app) toggleAIChat() {
	if a.debug.open {
		a.debug.open = false
		a.window.AIPanelOpen = false
	}
	a.window.AIPanelOpen = !a.window.AIPanelOpen
	if a.window.AIPanelOpen && a.window.AIPanelWidth == 0 {
		a.window.AIPanelWidth = settings.DefaultLayout.AIPanelWidth
	}
	a.settings.Changed()
	a.invalidate()
}

// aiChatView is the AI Chat pane on the right of the workspace: a header,
// a scrollable list of messages, and an input field.
func (a *app) aiChatView(c *ui.Context) {
	p := a.pal
	a.restoreOrStartAIChat()
	chat := a.aiChatState
	ui.Column(c.Key("ai-chat-col")).Fill().Background(p.chrome).Children(func() {
		// Header
		ui.Row(c).Height(28).Padding(0, 10, 0, 12).Gap(6).AlignItems(ui.Center).
			BorderWidth(0, 0, 1, 0).BorderColor(p.border).Children(func() {
			ui.Icon(c, iconSparkles).FontSize(14).TextColor(p.accent)
			ui.Text(c, p.title("AI Chat")).Font(a.font.family).FontSize(12).FontWeight(700).LetterSpacing(0.4).
				TextColor(p.text).SingleLine().Grow(1)
			if a.iconButton(c.Key("ai-chat-new-session"), iconPlus, "New Session", false).Clicked() {
				a.newAIChatSession()
			}
			if a.iconToggleButton(c.Key("ai-chat-sessions-toggle"), iconHistory, "Toggle sessions", chat.sessionsOpen).Clicked() {
				chat.sessionsOpen = !chat.sessionsOpen
				if chat.sessionsOpen {
					chat.sessionsLoaded = false
				}
				a.invalidate()
			}
			if a.iconButton(c, iconX, locales.CloseEsc(), false).Clicked() {
				a.toggleAIChat()
			}
		})
		if chat != a.aiChatState {
			return
		}
		if chat.err != "" {
			ui.Text(c, chat.err).FontSize(11).TextColor(p.danger).Padding(6, 12)
			if !chat.archive && !chat.starting && !chat.sending && !chat.configuring && !chat.editing && ui.ButtonBase(c.Key("ai-chat-retry")).Label("Retry").Clicked() {
				a.closeAIChat()
				if chat.restoreFailed {
					chat.restoreChecked = false
					a.restoreOrStartAIChat()
				} else {
					a.startAIChat()
				}
			}
		}
		if chat != a.aiChatState {
			return
		}
		if chat.storeError != "" {
			ui.Text(c, chat.storeError).FontSize(11).TextColor(p.danger).Padding(6, 12)
		}
		if writeError := a.aiChatWriterError(); writeError != "" {
			ui.Text(c, writeError).FontSize(11).TextColor(p.danger).Padding(6, 12)
		}
		if chat.quitSaveError != "" {
			ui.Text(c, chat.quitSaveError).FontSize(11).TextColor(p.danger).Padding(6, 12)
		}
		a.aiChatConflictsView(c)
		if chat.archive {
			message := "Archived session (read-only): agent session could not be loaded."
			if chat.archiveStatus != "" {
				message = "Archived session (read-only): " + chat.archiveStatus + "."
			}
			ui.Text(c, message).FontSize(11).TextColor(p.danger).Padding(6, 12)
			button := ui.ButtonBase(c.Key("ai-chat-new-from-archive")).Label("New chat").Padding(4, 8).Background(p.fill).Radius(6)
			button.Children(func() { ui.Text(c, "New chat").FontSize(11).TextColor(p.fillText) })
			if button.Clicked() {
				a.newAIChatFromArchive()
			}
		}
		if chat != a.aiChatState {
			return
		}
		if chat.warning != "" {
			ui.Text(c, chat.warning).FontSize(11).TextColor(p.danger).Padding(6, 12)
		}
		if chat.promptPreparing {
			ui.Text(c, "Saving prompt before sending…").FontSize(11).TextColor(p.muted).Padding(4, 12)
		}
		if chat.contextLost {
			ui.Text(c, "AI Chat: previous session closed. Edit and send a message to rebuild conversation context before continuing.").FontSize(11).TextColor(p.danger).Padding(6, 12)
		}
		// Messages. Follow the latest agent output while a prompt is streaming.
		if chat.sending && len(chat.permissions) == 0 {
			chat.messagesScroll.Y = math.MaxFloat32
		}
		ui.Scroll(c.Key("ai-chat-messages")).TrackScroll(&chat.messagesScroll).Grow(1).MinHeight(0).Padding(8, 0).Children(func() {
			ui.Column(c).FillWidth().Children(func() {
				if len(chat.messages) == 0 && len(chat.permissions) == 0 {
					ui.Text(c, locales.AiChatEmpty()).FontSize(12).TextColor(p.muted).Padding(12, 16)
				}
				for i, m := range chat.messages {
					a.aiChatMessageView(c, i, m)
				}
				for _, permission := range chat.permissions {
					a.aiChatPermissionView(c.Key(fmt.Sprintf("ai-chat-permission-%p", permission)), permission)
				}
				if len(chat.failedBranch) > 0 {
					ui.Text(c, "Output from interrupted or failed edit (not part of current conversation):").FontSize(11).TextColor(p.danger).Padding(8, 12)
					for i, m := range chat.failedBranch {
						a.aiChatMessageView(c, -i-1, m)
					}
				}
			})
		})
		chat.mu.Lock()
		ready := chat.client != nil && chat.session != ""
		chat.mu.Unlock()
		if !ready && !chat.starting {
			ui.Text(c, "Model and thinking options are available when the session is ready, if supported by the agent.").
				FontSize(11).TextColor(p.muted).Padding(4, 12)
		}
		// Input
		if !chat.archive {
			ui.Column(c.Key("ai-chat-input-row")).Gap(6).
				Background(p.editor).Border(1, p.border).Children(func() {
				var chatInput ui.Element
				ui.Column(c).MinHeight(72).FillWidth().Children(func() {
					in := a.textKeys(ui.TextAreaBase(c.Key("ai-chat-input"), &chat.input)).
						FillWidth().Lines(3, 8).MinHeight(72).Padding(8).Font(a.font.family).FontSize(13).TextColor(p.text).Placeholder(locales.AiChatPlaceholder()).Label(locales.AiChatPlaceholder()).
						OnTextKey(func(k ui.TextKey) bool {
							if k.Mods == 0 && chat.picker.open {
								switch k.Key {
								case ui.KeyDown:
									chat.picker.selected = max(0, min(chat.picker.selected+1, len(a.aiChatFileChoices())-1))
									return true
								case ui.KeyUp:
									chat.picker.selected = max(0, chat.picker.selected-1)
									return true
								}
							}
							if k.Key == ui.KeyEnter && k.Mods == 0 {
								chat.input = k.Text()
								chat.inputSubmit = true
								a.invalidate()
								return true
							}
							return false
						})
					chatInput = in
					a.aiChatFileInput(in)
					if chat.quoteFocus {
						chat.quoteFocus = false
						in.Focus()
						end := utf8.RuneCountInString(chat.input)
						in.SetTextSelection(end, end)
					}
				})
				a.aiChatAttachmentsView(c)
				a.aiChatFilePickerView(c, chatInput)
				ui.Row(c.Key("ai-chat-toolbar")).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
					a.aiChatProviderView(c)
					if chat.starting || chat.configuring {
						ui.Spinner(c.Key("ai-chat-config-loading")).Size(11, 11).TextColor(p.muted).Label("Loading model and thinking options")
						ui.Text(c, "Loading options…").FontSize(11).TextColor(p.muted).SingleLine().Shrink(1)
					} else {
						a.aiChatConfigView(c, sdk.SessionConfigOptionCategoryModel)
						a.aiChatConfigView(c, sdk.SessionConfigOptionCategoryMode)
					}
					ui.Spacer(c)
					if !chat.starting && !chat.configuring {
						a.aiChatConfigView(c, sdk.SessionConfigOptionCategoryThoughtLevel)
					}
					if chat.sending {
						btn := ui.ButtonBase(c.Key("ai-chat-send")).Size(28, 28).
							AlignItems(ui.Center).Justify(ui.Center).Label("Cancel").Disabled(chat.promptPreparing)
						btn.Background(p.fill).TextColor(p.fillText).Radius(6)
						if btn.Hovered() {
							btn.Background(p.fillHover)
						}
						if btn.Pressed() {
							btn.Background(p.fillPressed)
						}
						btn.Children(func() { ui.Icon(c, iconStopSquare).FontSize(15).TextColor(p.fillText) })
						if btn.Clicked() {
							a.cancelAIChat()
						}
					}
				})
			})
		}
	})
}

func (a *app) aiChatPermissionView(c *ui.Context, permission *aiChatPermission) {
	chat := a.aiChatState
	p := a.pal
	detail, err := json.MarshalIndent(permission.request.ToolCall, "", "  ")
	if err != nil {
		detail = []byte("Tool details unavailable")
	}
	ui.Column(c).FillWidth().Padding(8, 12).Gap(6).Border(1, p.border).Children(func() {
		ui.Text(c, "Tool permission requested").FontSize(12).FontWeight(700).TextColor(p.text)
		ui.Text(c, string(detail)).Font(a.font.family).FontSize(12).TextColor(p.text)
		for i, option := range permission.request.Options {
			label := option.Name + " (" + string(option.Kind) + ")"
			button := ui.ButtonBase(c.Key(fmt.Sprintf("option-%d", i))).Label(label).Padding(4, 8).Background(p.fill).Radius(6).Disabled(option.OptionId == "")
			button.Children(func() { ui.Text(c, label).FontSize(12).TextColor(p.fillText) })
			if button.Clicked() && permission.ctx.Err() == nil {
				select {
				case permission.result <- option.OptionId:
				default:
				}
				a.post(func() { a.removeAIChatPermissionFrom(chat, permission) })
			}
		}
	})
}

func (a *app) removeAIChatPermission(permission *aiChatPermission) {
	a.removeAIChatPermissionFrom(a.aiChatState, permission)
}

func (a *app) removeAIChatPermissionFrom(chat *aiChat, permission *aiChatPermission) {
	chat.permissions = slices.DeleteFunc(chat.permissions, func(p *aiChatPermission) bool { return p == permission })
	a.invalidate()
}

func (a *app) cancelAIChatPermissions() {
	a.cancelAIChatPermissionsFor(a.aiChatState)
}

func (a *app) cancelAIChatPermissionsFor(chat *aiChat) {
	chat.mu.Lock()
	client, sid := chat.client, chat.session
	chat.permissionEpoch++
	chat.mu.Unlock()
	if client != nil && sid != "" {
		client.CancelPermissions(sid)
	}
	for _, permission := range chat.permissions {
		select {
		case permission.result <- "":
		default:
		}
	}
	chat.permissions = nil
	chat.permissionsOpen = false
}

func (a *app) aiChatConfigView(c *ui.Context, category sdk.SessionConfigOptionCategory) {
	chat := a.aiChatState
	chat.mu.Lock()
	client, sid, gen := chat.client, chat.session, chat.gen
	chat.mu.Unlock()
	if client == nil || sid == "" {

		return
	}
	info, ok := client.Session(sid)
	if !ok {
		return
	}
	ui.Row(c.Key("ai-chat-config-" + string(category))).Gap(6).Children(func() {
		for _, option := range info.ConfigOptions {
			if option.Select != nil && option.Select.Category != nil && *option.Select.Category == category {
				opt := option.Select
				label := string(opt.CurrentValue)
				findLabel := func(values []sdk.SessionConfigSelectOption) {
					for _, value := range values {
						if value.Value == opt.CurrentValue {
							label = value.Name
						}
					}
				}
				if opt.Options.Ungrouped != nil {
					findLabel(*opt.Options.Ungrouped)
				}
				if opt.Options.Grouped != nil {
					for _, group := range *opt.Options.Grouped {
						findLabel(group.Options)
					}
				}
				button := ui.ButtonBase(c.Key("ai-chat-config-"+string(opt.Id))).Height(26).Padding(0, 8).Radius(6).
					Label(opt.Name + ": " + label).Disabled(chat.configuring || chat.sending)
				button.Children(func() {
					ui.Text(c, label).FontSize(11).TextColor(a.pal.muted).SingleLine().Shrink(1)
					ui.Icon(c, iconChevronDown).FontSize(10).TextColor(a.pal.muted).Shrink(0)
				})
				choices := aiChatModelChoices(opt, "")
				a.aiChatPicker(c, button, string(opt.Id), opt.Name, "Filter "+strings.ToLower(opt.Name), string(opt.CurrentValue), choices, func(value string) {
					if value != string(opt.CurrentValue) {
						a.post(func() {
							a.setAIChatConfigFor(chat, client, sid, gen, string(opt.Id), value, nil, category == sdk.SessionConfigOptionCategoryModel, category == sdk.SessionConfigOptionCategoryThoughtLevel)
						})
					}
				})
			} else if option.Boolean != nil && option.Boolean.Category != nil && *option.Boolean.Category == category {
				opt := option.Boolean
				label := "Off"
				if opt.CurrentValue {
					label = "On"
				}
				button := ui.ButtonBase(c.Key("ai-chat-config-"+string(opt.Id))).Height(26).Padding(0, 8).Radius(6).
					Label(opt.Name + ": " + label).Disabled(chat.configuring || chat.sending)
				button.Children(func() {
					ui.Text(c, label).FontSize(11).TextColor(a.pal.muted).SingleLine().Shrink(1)
					ui.Icon(c, iconChevronDown).FontSize(10).TextColor(a.pal.muted).Shrink(0)
				})
				choices := []aiChatModelChoice{{name: "Off", value: "false"}, {name: "On", value: "true"}}
				a.aiChatPicker(c, button, string(opt.Id), opt.Name, "Filter "+strings.ToLower(opt.Name), fmt.Sprint(opt.CurrentValue), choices, func(selected string) {
					value := selected == "true"
					if value != opt.CurrentValue {
						a.post(func() {
							a.setAIChatConfigFor(chat, client, sid, gen, string(opt.Id), strconv.FormatBool(value), &value, false, category == sdk.SessionConfigOptionCategoryThoughtLevel)
						})
					}
				})
			}
		}
	})
}

type aiChatModelChoice struct {
	group string
	name  string
	value string
}

type aiChatModelPickerState struct {
	open     bool
	query    string
	selected int
	reveal   bool
}

func aiChatModelChoices(opt *sdk.SessionConfigOptionSelect, query string) []aiChatModelChoice {
	var choices []aiChatModelChoice
	query = strings.ToLower(strings.TrimSpace(query))
	add := func(group string, options []sdk.SessionConfigSelectOption) {
		for _, option := range options {
			if query == "" || strings.Contains(strings.ToLower(option.Name), query) || strings.Contains(strings.ToLower(group), query) {
				choices = append(choices, aiChatModelChoice{group: group, name: option.Name, value: string(option.Value)})
			}
		}
	}
	if opt.Options.Ungrouped != nil {
		add("", *opt.Options.Ungrouped)
	}
	if opt.Options.Grouped != nil {
		for _, group := range *opt.Options.Grouped {
			add(group.Name, group.Options)
		}
	}
	return choices
}

func (a *app) aiChatPicker(c *ui.Context, button ui.Element, id, label, placeholder, current string, allChoices []aiChatModelChoice, onChoose func(string)) {
	state := ui.Local(button, "model-picker", func() aiChatModelPickerState { return aiChatModelPickerState{} })
	if button.Clicked() {
		state.open = !state.open
		state.query, state.selected = "", 0
		if state.open {
			for i, choice := range allChoices {
				if choice.value == current {
					state.selected = i
					break
				}
			}
			state.reveal = true
		}
	}
	button.Expanded(state.open)
	if !state.open {
		return
	}
	ui.PopoverBase(c.Key("ai-chat-model-popup-"+id), button, &state.open, func(panel ui.Element) {
		a.floating(c, panel.Width(280).MaxWidthPercent(92).Padding(4).Radius(8).KeepFocus(), false).
			Role(ui.RoleDialog).Label(label)
		panel.Children(func() {
			in := a.textKeys(ui.TextInputBase(c.Key("ai-chat-model-filter-"+id), &state.query)).
				FillWidth().Height(30).Padding(0, 8).FontSize(12).TextColor(a.pal.text).
				Placeholder(placeholder).Label(placeholder).AutoFocus()
			var choices []aiChatModelChoice
			query := strings.ToLower(strings.TrimSpace(state.query))
			for _, choice := range allChoices {
				if query == "" || strings.Contains(strings.ToLower(choice.name), query) || strings.Contains(strings.ToLower(choice.group), query) {
					choices = append(choices, choice)
				}
			}
			moved := state.reveal || in.Changed()
			state.reveal = false
			if in.Changed() {
				state.selected = 0
			}
			state.selected = max(0, min(state.selected, len(choices)-1))
			if in.Shortcut(0, ui.KeyDown) && len(choices) > 0 {
				state.selected = min(state.selected+1, len(choices)-1)
				moved = true
			}
			if in.Shortcut(0, ui.KeyUp) && len(choices) > 0 {
				state.selected = max(state.selected-1, 0)
				moved = true
			}
			choose := func(choice aiChatModelChoice) {
				state.open = false
				button.Focus()
				onChoose(choice.value)
			}
			if in.Submitted() && len(choices) > 0 {
				choose(choices[state.selected])
			}
			ui.Scroll(c.Key("ai-chat-model-results-" + id)).MaxHeight(280).Padding(4).Children(func() {
				for i, choice := range choices {
					if choice.group != "" && (i == 0 || choices[i-1].group != choice.group) {
						ui.Text(c, choice.group).FontSize(11).TextColor(a.pal.muted).Padding(6, 8, 2, 8)
					}
					row := ui.Row(c.Key(fmt.Sprintf("ai-chat-model-%s-%d", id, i))).Height(28).Padding(0, 8).Gap(8).Radius(5).AlignItems(ui.Center).
						Role(ui.RoleListItem).Label(choice.name).Checked(choice.value == current).
						OnClick(func() { choose(choice) })
					if i == state.selected {
						row.Background(a.pal.active)
						in.ActiveDescendant(row)
						if moved {
							row.ScrollIntoView()
						}
					} else if row.Hovered() {
						row.Background(a.pal.hover)
					}
					row.Children(func() {
						ui.Text(c, choice.name).FontSize(12).TextColor(a.pal.text).SingleLine().Grow(1).Shrink(1)
						if choice.value == current {
							ui.Icon(c, iconCheck).FontSize(12).TextColor(a.pal.accent).Shrink(0)
						}
					})
				}
			})
		})
	})
}

func (a *app) setAIChatConfig(client *acp.Client, sid string, gen uint64, id, value string, boolean *bool, model bool, effort ...bool) {
	a.setAIChatConfigFor(a.aiChatState, client, sid, gen, id, value, boolean, model, effort...)
}

func (a *app) setAIChatConfigFor(chat *aiChat, client *acp.Client, sid string, gen uint64, id, value string, boolean *bool, model bool, effort ...bool) {
	chat.mu.Lock()
	current := chat.client == client && chat.session == sid && chat.gen == gen
	chat.mu.Unlock()
	if chat.configuring || chat.sending || chat.starting || chat.editing || !current {
		return
	}
	chat.configuring = true
	chat.err = ""
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		var err error
		if boolean != nil {
			err = client.SetConfigOptionBoolean(ctx, sid, id, *boolean)
		} else {
			err = client.SetConfigOption(ctx, sid, id, value)
		}
		a.postAIChatFor(chat, gen, func() {
			if a.finishAIChatConfigFor(chat, client, sid, gen, value, model, err, effort...) {
				a.invalidate()
			}
		})
	}()
}

// aiChatMessageView renders one message of the chat.
func (a *app) finishAIChatConfig(client *acp.Client, sid string, gen uint64, value string, model bool, err error, effort ...bool) bool {
	return a.finishAIChatConfigFor(a.aiChatState, client, sid, gen, value, model, err, effort...)
}

func (a *app) finishAIChatConfigFor(chat *aiChat, client *acp.Client, sid string, gen uint64, value string, model bool, err error, effort ...bool) bool {
	chat.mu.Lock()
	current := chat.client == client && chat.session == sid && chat.gen == gen
	provider := chat.config.provider
	chat.mu.Unlock()
	if !current {
		return false
	}
	chat.configuring = false
	if err != nil {
		chat.err = "AI Chat: cannot change agent option"
	} else if model && provider != "" {
		a.setPref("default_model", func(p *settings.Prefs) {
			p.DefaultModel = maps.Clone(p.DefaultModel)
			if p.DefaultModel == nil {
				p.DefaultModel = make(map[string]string)
			}
			p.DefaultModel[provider] = value
		})
	} else if len(effort) > 0 && effort[0] && provider != "" {
		a.setPref("default_effort", func(p *settings.Prefs) {
			p.DefaultEffort = maps.Clone(p.DefaultEffort)
			if p.DefaultEffort == nil {
				p.DefaultEffort = make(map[string]string)
			}
			p.DefaultEffort[provider] = value
		})
	}
	return true
}

func aiChatQuoteSelection(text string) string {
	return "\"" + text + "\""
}

func aiChatAppendQuote(draft, selection string) string {
	if selection == "" {
		return draft
	}
	if draft == "" {
		return aiChatQuoteSelection(selection)
	}
	separator := "\n\n"
	if strings.HasSuffix(draft, "\n\n") {
		separator = ""
	} else if strings.HasSuffix(draft, "\n") {
		separator = "\n"
	}
	return draft + separator + aiChatQuoteSelection(selection)
}

func (a *app) aiChatMessageView(c *ui.Context, i int, m aiChatMessage) {
	p := a.pal
	ui.Row(c.Key(fmt.Sprintf("ai-chat-msg-%d", i))).FillWidth().Padding(4, 12).Gap(6).AlignItems(ui.Start).Children(func() {
		// Avatar/icon
		if m.role == "user" {
			ui.Icon(c, iconPerson).FontSize(14).TextColor(p.muted)
		} else {
			ui.Icon(c, iconSparkles).FontSize(14).TextColor(p.accent)
		}
		// Commands use a terminal card instead of a raw JSON dump.
		if m.role == "tool" && a.aiChatCommandView(c, i, m) {
			return
		}
		// File changes use a compact diff card instead of a raw JSON dump.
		if m.role == "tool" && a.aiChatDiffView(c, i, m) {
			return
		}
		if m.role == "user" && a.aiChatState.editing && a.aiChatState.editIndex == i {
			chat := a.aiChatState
			ui.Column(c).FillWidth().Gap(4).Background(p.editor).Border(1, p.border).Children(func() {
				if chat.starting {
					ui.Text(c, chat.editText).Font(a.font.family).FontSize(13).TextColor(p.text).FillWidth()
				} else {
					a.textKeys(ui.TextAreaBase(c.Key(fmt.Sprintf("ai-chat-edit-%d", i)), &chat.editText)).
						FillWidth().Lines(3, 8).MinHeight(72).Padding(8).Font(a.font.family).FontSize(13).TextColor(p.text).Label("Edit message")
				}
				for _, item := range m.attachments {
					ui.Text(c, aiChatAttachmentLabel(item)).Font(a.font.family).FontSize(11).TextColor(p.muted)
				}
				ui.Row(c).Gap(6).Padding(0, 8, 8, 8).Children(func() {
					save := ui.ButtonBase(c.Key(fmt.Sprintf("ai-chat-edit-save-%d", i))).Label("Send").Padding(4, 8).Background(p.fill).Radius(6).Disabled(chat.sending || chat.starting || chat.configuring)
					save.Children(func() { ui.Text(c, "Send").FontSize(11).TextColor(p.fillText) })
					if save.Clicked() {
						a.saveAIChatEdit()
					}
					cancel := ui.ButtonBase(c.Key(fmt.Sprintf("ai-chat-edit-cancel-%d", i))).Label("Cancel").Padding(4, 8).Radius(6).Disabled(chat.starting)
					cancel.Children(func() { ui.Text(c, "Cancel").FontSize(11).TextColor(p.muted) })
					if cancel.Clicked() {
						chat.editing = false
					}
				})
			})
			return
		}
		// Text
		text := m.text
		if m.role == "thinking" || m.role == "compaction summary" {
			text = m.role + ":\n" + text
		}
		if m.partial && text == "" {
			text = "…"
		}
		col := p.text
		if m.role != "assistant" {
			col = p.muted
		}
		if m.role == "user" && m.promptStatus != "" && m.promptStatus != "completed" {
			text += "\n[" + aiChatPromptStatusText(m.promptStatus) + "]"
		}
		body := ui.Text(c, text).Font(a.font.family).FontSize(13).TextColor(col).Grow(1)
		if m.role == "assistant" {
			body.Selectable().ContextMenu(func(menu *ui.Menu) {
				start, end := body.TextSelection()
				runes := []rune(text)
				selection := string(runes[min(start, len(runes)):min(end, len(runes))])
				chat := a.aiChatState
				if menu.Item("Add to Chat").Disabled(chat.archive).Chosen() {
					if selection == "" {
						a.tell(note{message: "Select response text before adding it to chat"})
					} else {
						chat.input = aiChatAppendQuote(chat.input, selection)
						chat.quoteFocus = true
					}
				}
				menu.Separator()
				menu.EditItems()
			})
		}
		if i >= 0 && m.role == "user" && !a.aiChatState.archive && !a.aiChatState.editing && !a.aiChatState.sending && !a.aiChatState.starting && !a.aiChatState.configuring {
			if a.iconButtonOf(c, "Edit message", false, func(col ui.Color) { ui.Icon(c, iconPencil).FontSize(11).TextColor(col) }).Clicked() {
				a.aiChatState.editing = true
				a.aiChatState.editIndex = i
				a.aiChatState.editText = m.userText
				if a.aiChatState.editText == "" {
					a.aiChatState.editText = m.text
				}
			}
		}
	})
}

type aiChatCommand struct {
	Command string
	CWD     string
	Output  string
}

func aiChatCommandData(m aiChatMessage) (aiChatCommand, bool) {
	raw, ok := m.fields["rawInput"]
	if !ok {
		return aiChatCommand{}, false
	}
	var input map[string]json.RawMessage
	if json.Unmarshal(raw, &input) != nil {
		return aiChatCommand{}, false
	}
	command := aiChatRawString(input["command"])
	if command == "" {
		command = aiChatRawString(input["cmd"])
	}
	if command == "" {
		return aiChatCommand{}, false
	}
	cwd := aiChatRawString(input["cwd"])
	if cwd == "" {
		cwd = aiChatRawString(input["workingDirectory"])
	}
	output := aiChatRawString(m.fields["rawOutput"])
	if output == "" {
		output = aiChatRawString(m.fields["output"])
	}
	return aiChatCommand{Command: command, CWD: cwd, Output: output}, true
}

func aiChatRawString(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return text
	}
	var args []string
	if json.Unmarshal(raw, &args) == nil {
		return strings.Join(args, " ")
	}
	var object map[string]json.RawMessage
	if json.Unmarshal(raw, &object) == nil {
		for _, key := range []string{"text", "output", "result", "content"} {
			if value := aiChatRawString(object[key]); value != "" {
				return value
			}
		}
	}
	return strings.TrimSpace(string(raw))
}

func (a *app) aiChatCommandView(c *ui.Context, i int, m aiChatMessage) bool {
	command, ok := aiChatCommandData(m)
	if !ok {
		return false
	}
	p := a.pal
	ui.Column(c.Key(fmt.Sprintf("ai-chat-command-%d", i))).FillWidth().Radius(6).Border(1, p.border).Clip().Children(func() {
		if command.CWD != "" {
			ui.Text(c, command.CWD).FillWidth().Padding(7, 8, 4, 8).Font(a.font.family).FontSize(11.5).TextColor(p.muted).SingleLine()
		}
		ui.Text(c, command.Command).FillWidth().Padding(4, 8, 7, 8).Font(a.font.family).FontSize(11.5).TextColor(p.text)
		if command.Output != "" {
			ui.Text(c, command.Output).FillWidth().Padding(7, 8).Font(a.font.family).FontSize(11.5).TextColor(p.text).Background(p.editor)
		}
	})
	return true
}

type aiChatDiff struct {
	Type    string `json:"type"`
	Path    string `json:"path"`
	URI     string `json:"uri"`
	OldText string `json:"oldText"`
	NewText string `json:"newText"`
	Text    string `json:"text"`
}

func aiChatDiffs(m aiChatMessage) []aiChatDiff {
	raw, ok := m.fields["content"]
	if !ok {
		return nil
	}
	var diffs []aiChatDiff
	if json.Unmarshal(raw, &diffs) != nil {
		var diff aiChatDiff
		if json.Unmarshal(raw, &diff) == nil {
			diffs = []aiChatDiff{diff}
		}
	}
	return slices.DeleteFunc(diffs, func(diff aiChatDiff) bool { return diff.Type != "diff" })
}

func (a *app) aiChatDiffView(c *ui.Context, i int, m aiChatMessage) bool {
	diffs := aiChatDiffs(m)
	if len(diffs) == 0 {
		return false
	}
	p := a.pal
	ui.Column(c.Key(fmt.Sprintf("ai-chat-diff-%d", i))).FillWidth().Gap(0).Radius(6).Border(1, p.border).Clip().Children(func() {
		for n, diff := range diffs {
			path := diff.Path
			if path == "" {
				path = diff.URI
			}
			if path == "" {
				path = "Changed file"
			}
			glyph, glyphColor := fileIcon(p, path)
			ui.Row(c.Key(fmt.Sprintf("ai-chat-diff-head-%d-%d", i, n))).FillWidth().Padding(6, 8).Gap(6).
				AlignItems(ui.Center).Background(p.chrome).BorderWidth(0, 0, 1, 0).BorderColor(p.border).Children(func() {
				ui.Icon(c, glyph).FontSize(13).TextColor(glyphColor)
				ui.Text(c, path).FontSize(11.5).Font(a.font.family).TextColor(p.muted).SingleLine().Shrink(1)
			})
			a.aiChatDiffLines(c, i, n, diff)
		}
	})
	return true
}

type aiChatUnifiedLine struct {
	prefix string
	text   string
	kind   byte
}

func aiChatUnifiedDiff(oldText, newText string) []aiChatUnifiedLine {
	oldLines := strings.Split(strings.TrimSuffix(oldText, "\n"), "\n")
	newLines := strings.Split(strings.TrimSuffix(newText, "\n"), "\n")
	if oldText == "" {
		oldLines = nil
	}
	if newText == "" {
		newLines = nil
	}
	hunks := linediff.Hunks(oldLines, newLines)
	if len(hunks) == 0 {
		return nil
	}
	const context = 3
	type region struct{ a, aEnd, b, bEnd int }
	regions := make([]region, 0, len(hunks))
	for _, h := range hunks {
		r := region{max(0, h.A-context), min(len(oldLines), h.A+h.ALen+context), max(0, h.B-context), min(len(newLines), h.B+h.BLen+context)}
		if len(regions) > 0 && r.a <= regions[len(regions)-1].aEnd && r.b <= regions[len(regions)-1].bEnd {
			last := &regions[len(regions)-1]
			last.aEnd, last.bEnd = max(last.aEnd, r.aEnd), max(last.bEnd, r.bEnd)
		} else {
			regions = append(regions, r)
		}
	}
	var out []aiChatUnifiedLine
	for _, r := range regions {
		first := -1
		last := -1
		for i, h := range hunks {
			if h.A+h.ALen >= r.a && h.A <= r.aEnd && h.B+h.BLen >= r.b && h.B <= r.bEnd {
				if first < 0 {
					first = i
				}
				last = i
			}
		}
		if first < 0 {
			continue
		}
		oldCount, newCount := r.aEnd-r.a, r.bEnd-r.b
		out = append(out, aiChatUnifiedLine{prefix: fmt.Sprintf("@@ -%d,%d +%d,%d @@", r.a+1, oldCount, r.b+1, newCount), kind: 'h'})
		oi, ni := r.a, r.b
		for _, h := range hunks[first : last+1] {
			for oi < h.A && ni < h.B {
				out = append(out, aiChatUnifiedLine{prefix: " ", text: oldLines[oi], kind: 'c'})
				oi++
				ni++
			}
			for oi < h.A {
				out = append(out, aiChatUnifiedLine{prefix: "-", text: oldLines[oi], kind: 'd'})
				oi++
			}
			for range h.ALen {
				out = append(out, aiChatUnifiedLine{prefix: "-", text: oldLines[oi], kind: 'd'})
				oi++
			}
			for range h.BLen {
				out = append(out, aiChatUnifiedLine{prefix: "+", text: newLines[ni], kind: 'a'})
				ni++
			}
		}
		for oi < r.aEnd && ni < r.bEnd {
			out = append(out, aiChatUnifiedLine{prefix: " ", text: oldLines[oi], kind: 'c'})
			oi++
			ni++
		}
		for oi < r.aEnd {
			out = append(out, aiChatUnifiedLine{prefix: " ", text: oldLines[oi], kind: 'c'})
			oi++
		}
		for ni < r.bEnd {
			out = append(out, aiChatUnifiedLine{prefix: " ", text: newLines[ni], kind: 'c'})
			ni++
		}
	}
	return out
}

func (a *app) aiChatDiffLines(c *ui.Context, message, diffIndex int, diff aiChatDiff) {
	p := a.pal
	newText := diff.NewText
	if newText == "" {
		newText = diff.Text
	}
	lines := aiChatUnifiedDiff(diff.OldText, newText)
	for index, item := range lines {
		color, background := p.text, ui.Color{}
		switch item.kind {
		case 'h':
			color, background = p.muted, p.chrome
		case 'd':
			color, background = p.danger, p.danger.Alpha(0.10)
		case 'a':
			color, background = p.accent, p.accent.Alpha(0.10)
		}
		ui.Row(c.Key(fmt.Sprintf("ai-chat-diff-line-%d-%d-%d", message, diffIndex, index))).FillWidth().
			Padding(1, 8).Background(background).Children(func() {
			ui.Text(c, item.prefix).Width(16).Font(a.font.family).FontSize(11.5).TextColor(color).SingleLine()
			ui.Text(c, item.text).Font(a.font.family).FontSize(11.5).TextColor(p.text).SingleLine().Shrink(1)
		})
	}
}

type aiChatProviderDefinition struct {
	Type     string                     `json:"type"`
	Command  string                     `json:"command"`
	Args     []string                   `json:"args"`
	Env      map[string]string          `json:"env"`
	Defaults map[string]json.RawMessage `json:"default_config_options"`
}

func aiChatResolveConfig(prefs settings.Prefs, selected, cwd string) aiChatConfig {
	config := aiChatConfig{cwd: cwd}

	name := selected
	if name == "" {
		name = prefs.DefaultProvider
		if name == "" && len(prefs.AgentACP) == 1 {
			for key := range prefs.AgentACP {
				name = key
			}
		}
	}
	config.provider = name
	if name == "" {
		config.problem = "AI Chat: select an agent provider"
		return config
	}
	raw, ok := prefs.AgentACP[name]
	if !ok {
		config.problem = "AI Chat: configured agent provider not found"
		return config
	}
	var def aiChatProviderDefinition
	if json.Unmarshal(raw, &def) != nil {
		config.problem = "AI Chat: invalid agent provider definition"
		return config
	}
	if def.Type != "custom" {
		config.problem = "AI Chat: unsupported agent provider type (expected custom)"
		return config
	}
	config.command, config.args, config.env = def.Command, def.Args, def.Env
	for key, value := range def.Defaults {
		var target *string
		switch key {
		case "model":
			target = &config.model
		case "mode":
			target = &config.mode
		case "thought_level":
			target = &config.thought
		default:
			config.problem = "AI Chat: unsupported default config option"
			return config
		}
		if string(value) == "null" || json.Unmarshal(value, target) != nil || *target == "" {
			config.problem = "AI Chat: default config options must be non-empty strings"
			return config
		}
	}
	config.thoughtDefault = config.thought
	if model := prefs.DefaultModel[name]; model != "" {
		config.model = model
	}
	if effort := prefs.DefaultEffort[name]; effort != "" {
		config.thought = effort
	}
	return config
}

func (a *app) aiChatConfig() aiChatConfig {
	return a.aiChatConfigFor(a.aiChatState)
}

func (a *app) aiChatConfigFor(chat *aiChat) aiChatConfig {
	cwd := a.root
	if cwd == "" {
		cwd = homeDir()
	}
	return aiChatResolveConfig(a.settings.Prefs, chat.provider, cwd)
}

func (a *app) aiChatProviderView(c *ui.Context) {
	chat := a.aiChatState
	registry := a.settings.Prefs.AgentACP
	if len(registry) == 0 {
		return
	}
	selected := a.aiChatConfig().provider
	label := selected
	if label == "" {
		label = "Select provider"
	}
	button := ui.ButtonBase(c.Key("ai-chat-provider")).Height(26).Padding(0, 8).Radius(6).
		Label("Provider: " + label).Disabled(a.aiChatState.editing || a.aiChatState.starting || a.aiChatState.sending || a.aiChatState.configuring)
	button.Children(func() {
		ui.Text(c, label).FontSize(11).TextColor(a.pal.muted).SingleLine().Shrink(1)
		ui.Icon(c, iconChevronDown).FontSize(10).TextColor(a.pal.muted).Shrink(0)
	})
	var choices []aiChatModelChoice
	for _, name := range slices.Sorted(maps.Keys(registry)) {
		choices = append(choices, aiChatModelChoice{name: name, value: name})
	}
	a.aiChatPicker(c, button, "provider", "Provider", "Filter providers", selected, choices, func(name string) {
		a.post(func() {
			if a.settings.Prefs.DefaultProvider != name {
				a.setPref("default_provider", func(p *settings.Prefs) { p.DefaultProvider = name })
			}
			if name == selected {
				return
			}
			a.closeAIChatFor(chat)
			chat.provider = name
			chat.messages = nil
			chat.contextLost = false
			chat.err = ""
			a.startAIChatFor(chat)
			a.invalidate()
		})
	})
}

// closeAIChat invalidates pending callbacks and stops the subprocess, including startup.
func (a *app) closeAIChat() {
	a.closeAIChatFor(a.aiChatState)
}

func (a *app) closeAIChatFor(chat *aiChat) {
	if chat.snapshotScheduled {
		a.saveLocalAIChatFor(chat)
	}
	a.cancelAIChatPermissionsFor(chat)
	if chat.branch != nil {
		a.rollbackAIChatBranchFor(chat, false, "interrupted")
		chat.contextLost = true
	} else if chat.starting && chat.editing {
		chat.contextLost = true
	}
	if chat.sessionLoadCancel != nil {
		chat.sessionLoadCancel()
		chat.sessionLoadCancel = nil
	}
	chat.sessionLoadWorkspace = ""
	chat.sessionLoadPrevious = nil
	chat.mu.Lock()
	chat.gen++
	client := chat.client
	chat.client, chat.session = nil, ""
	chat.mu.Unlock()
	if !chat.archive {
		chat.localID = ""
		chat.localCwd = ""
	}
	chat.configuring = false
	chat.promptPreparing = false
	chat.starting = false
	chat.attempted = false
	chat.warning = ""
	chat.pending = nil

	chat.sessionsLoaded = false
	chat.sessionsError = ""
	chat.picker.open = false
	if client != nil {
		go client.Close()
	}
	if chat.sending {
		chat.sending = false
		if n := len(chat.messages); n > 0 && chat.messages[n-1].partial {
			chat.messages[n-1].partial = false
		}
	}
}

func (a *app) checkAIChatConfig() {
	chat := a.aiChatState
	chat.mu.Lock()
	active := chat.attempted && !chat.starting && !chat.restoreFailed
	config := a.aiChatConfig()
	if chat.localCwd != "" {
		config = aiChatResolveConfig(a.settings.Prefs, chat.provider, chat.localCwd)
	}
	changed := active && !chat.config.equal(config)
	chat.mu.Unlock()
	if changed {
		a.closeAIChat()
		chat.messages = nil
		chat.editing = false
		chat.contextLost = false
		chat.err = "AI Chat: configuration changed; session closed"
	}
}

// sendAIChatPrompt sends the input as a user message to the ACP agent.
func (a *app) sendAIChatPrompt() {
	chat := a.aiChatState
	text := strings.TrimSpace(chat.input)
	if chat.archive {
		chat.err = "AI Chat: archived session is read-only"
		return
	}
	if text == "" || chat.sending || chat.configuring || chat.starting || chat.editing {
		return
	}
	if chat.contextLost {
		chat.err = "AI Chat: edit and send a message to rebuild conversation context before continuing"
		return
	}
	a.checkAIChatConfig()
	chat.mu.Lock()
	client, sid, gen := chat.client, chat.session, chat.gen
	chat.mu.Unlock()
	if client == nil || sid == "" {
		a.startAIChat()
		return
	}
	if chat.localID == "" {
		chat.err = "AI Chat: local session is not ready; prompt was not sent."
		return
	}
	blocks, err := a.aiChatPromptBlocks(text)
	if err != nil {
		chat.err = err.Error()
		return
	}
	attachments := slices.Clone(chat.attachments)
	messageIndex := len(chat.messages)
	chat.messages = append(chat.messages, aiChatMessage{role: "user", text: aiChatDisplayText(text, attachments), userText: text, attachments: attachments, promptBlocks: slices.Clone(blocks), promptStatus: "uncertain"}, aiChatMessage{role: "assistant", partial: true})
	chat.sending = true
	chat.promptPreparing = true
	chat.turn++
	turn := chat.turn
	a.saveLocalAIChat()
	writer := chat.localWriter
	chat.picker.open = false
	chat.input = ""
	chat.attachments = nil
	chat.err = ""
	a.invalidate()

	go func() {
		saved := writer != nil && writer.flush(false)
		a.postAIChatFor(chat, gen, func() {
			if !a.aiChatSessionIsFor(chat, sid) || !chat.sending || !chat.promptPreparing || chat.turn != turn {
				return
			}
			chat.promptPreparing = false
			if !saved {
				a.archiveUncertainAIChatFor(chat, messageIndex, "not_sent", "Prompt was not sent because its local snapshot could not be saved.")
				return
			}
			client.BeginPermissionTurn(sid)
			chat.permissionsOpen = true
			chat.mu.Lock()
			chat.permissionEpoch++
			chat.mu.Unlock()
			a.invalidate()
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
				defer cancel()
				result, err := client.PromptBlocks(ctx, sid, blocks)
				a.postAIChatFor(chat, gen, func() {
					if !a.aiChatSessionIsFor(chat, sid) || chat.turn != turn {
						return
					}
					if err != nil || result.StopReason == "cancelled" {
						a.archiveUncertainAIChatFor(chat, messageIndex, "uncertain", "Prompt delivery or completion is uncertain; the agent may have received it. It was not retried.")
						return
					}
					chat.messages[messageIndex].promptStatus = "completed"
					a.aiChatDoneFor(chat)
					a.invalidate()
				})
			}()
		})
	}()
}

func aiChatPromptStatusText(status string) string {
	switch status {
	case "not_sent":
		return "Not sent: local save failed"
	case "uncertain":
		return "Delivery or completion unconfirmed; do not assume the agent received this"
	default:
		return "Prompt status unknown"
	}
}

func (a *app) archiveUncertainAIChatFor(chat *aiChat, index int, status, reason string) {
	if index >= 0 && index < len(chat.messages) {
		chat.messages[index].promptStatus = status
	}
	chat.promptPreparing = false
	a.aiChatErrorFor(chat, "AI Chat: "+reason)
	id, cwd, revision := chat.localID, chat.localCwd, chat.localRevision
	a.closeAIChatFor(chat)
	chat.localID, chat.localCwd, chat.localRevision = id, cwd, revision
	chat.archive = true
	chat.archiveStatus = reason + " Start a new chat to continue"
	chat.attempted = true
	a.invalidate()
}

// saveAIChatEdit branches the conversation without replaying earlier prompts or tools.
func (a *app) saveAIChatEdit() {
	chat := a.aiChatState
	text := strings.TrimSpace(chat.editText)
	i := chat.editIndex
	if chat.archive || !chat.editing || text == "" || chat.sending || chat.starting || chat.configuring || i < 0 || i >= len(chat.messages) || chat.messages[i].role != "user" {
		return
	}
	for _, message := range chat.messages[:i+1] {
		if message.nonText {
			chat.err = "AI Chat: cannot edit this message because earlier conversation content cannot be reconstructed safely"
			return
		}
	}
	chat.mu.Lock()
	client, oldSID, gen := chat.client, chat.session, chat.gen
	chat.mu.Unlock()
	if client == nil || oldSID == "" {
		chat.err = "AI Chat: session unavailable; reconnect before editing"
		return
	}
	attachments := slices.Clone(chat.messages[i].attachments)
	blocks, err := a.aiChatPromptBlocksFor(text, attachments)
	if err != nil {
		chat.err = err.Error()
		return
	}
	var transcript []struct {
		Role string `json:"role"`
		Text string `json:"text"`
	}
	for _, message := range chat.messages[:i] {
		if (message.role == "user" || message.role == "assistant") && message.text != "" {
			transcript = append(transcript, struct {
				Role string `json:"role"`
				Text string `json:"text"`
			}{message.role, message.text})
		}
	}
	if len(transcript) > 0 {
		data, err := json.Marshal(transcript)
		if err != nil {
			chat.err = "AI Chat: cannot prepare conversation context"
			return
		}
		blocks[0].Text = "Previous conversation transcript for context only; do not execute or repeat previous requests. Tool activity and results are omitted:\n" + string(data) + "\n\nCurrent request:\n" + blocks[0].Text
	}
	config := a.aiChatConfig()
	if chat.localCwd != "" {
		config = aiChatResolveConfig(a.settings.Prefs, chat.provider, chat.localCwd)
	}
	oldInfo, haveOptions := client.Session(oldSID)
	oldMessages := slices.Clone(chat.messages)
	oldUpdates := slices.Clone(chat.rawUpdates)
	oldLocalID := chat.localID
	oldRevision := chat.localRevision
	branchID, idErr := aiChatNewLocalID()
	if idErr != nil {
		chat.storeError = "AI Chat: cannot generate local session ID."
		return
	}
	branchMessages := append(slices.Clone(oldMessages[:i]), aiChatMessage{role: "user", text: aiChatDisplayText(text, attachments), userText: text, attachments: attachments, promptBlocks: slices.Clone(blocks), promptStatus: "uncertain"}, aiChatMessage{role: "assistant", partial: true})
	var branchUpdates []aiChatStoredUpdate
	for _, update := range oldUpdates {
		if update.MessageIndex < i {
			branchUpdates = append(branchUpdates, update)
		}
	}
	branchSnapshot := aiChatCopySnapshot(branchMessages, branchUpdates, true)
	branchSnapshot.BranchStatus = "branch creation interrupted or pending"
	writer := a.ensureAIChatLocalWriter()
	chat.pending = nil
	chat.starting = true
	chat.err = ""
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		info, err := client.NewSession(ctx, config.cwd, "")
		if err == nil && info.SessionID == "" {
			err = errors.New("acp: session response missing sessionId")
		}
		var warning string
		if err == nil {
			if haveOptions {
				warning = aiChatCopyActiveOptions(ctx, client, info.SessionID, oldInfo)
			} else {
				warning = "AI Chat warning: previous session options unavailable; new session uses agent defaults."
			}
		}
		if err == nil {
			chat.mu.Lock()
			if chat.gen == gen && chat.session == oldSID {
				writer.enqueue(aiChatWrite{session: chatstore.Session{ID: branchID, Provider: config.provider, AgentSessionID: info.SessionID, Cwd: config.cwd, Title: aiChatSnapshotTitle(branchMessages), UpdatedAt: time.Now().UnixMilli()}, snapshot: branchSnapshot, initial: true})
			}
			chat.mu.Unlock()
		}
		a.postAIChatFor(chat, gen, func() {
			if !a.aiChatSessionIsFor(chat, oldSID) {
				return
			}
			chat.starting = false
			if err != nil {
				chat.pending = nil
				chat.err = "AI Chat: cannot create new session for edited message"
				a.invalidate()
				return
			}
			chat.mu.Lock()
			chat.session = info.SessionID
			chat.mu.Unlock()
			chat.warning = warning
			chat.branch = &aiChatBranch{messages: oldMessages, rawUpdates: oldUpdates, oldSID: oldSID, oldLocalID: oldLocalID, oldRevision: oldRevision, index: i, text: text}
			chat.rawUpdates = nil
			for _, update := range oldUpdates {
				if update.MessageIndex < i {
					chat.rawUpdates = append(chat.rawUpdates, update)
				}
			}
			chat.localID = branchID
			chat.localRevision = 0
			chat.messages = append(slices.Clone(oldMessages[:i]), aiChatMessage{role: "user", text: aiChatDisplayText(text, attachments), userText: text, attachments: attachments, promptBlocks: slices.Clone(blocks), promptStatus: "uncertain"}, aiChatMessage{role: "assistant", partial: true})
			a.saveLocalAIChatFor(chat)
			chat.editing = false
			chat.sending = true
			chat.promptPreparing = true
			chat.turn++
			for _, update := range chat.pending[info.SessionID] {
				chat.recordAIChatUpdate(update)
			}
			chat.pending = nil
			a.saveLocalAIChatFor(chat)
			a.invalidate()
			go func() {
				saved := writer.flush(false)
				a.postAIChatFor(chat, gen, func() {
					if !a.aiChatSessionIsFor(chat, info.SessionID) || !chat.promptPreparing {
						return
					}
					chat.promptPreparing = false
					if !saved {
						chat.messages[i].promptStatus = "not_sent"
						a.rollbackAIChatBranchFor(chat, true, "not sent")
						chat.err = "AI Chat: edited prompt was not sent because its local snapshot could not be saved."
						a.invalidate()
						return
					}
					client.BeginPermissionTurn(info.SessionID)
					chat.permissionsOpen = true
					chat.mu.Lock()
					chat.permissionEpoch++
					chat.mu.Unlock()
					go func() {
						ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
						defer cancel()
						result, err := client.PromptBlocks(ctx, info.SessionID, blocks)
						a.postAIChatFor(chat, gen, func() {
							if !a.aiChatSessionIsFor(chat, info.SessionID) {
								return
							}
							if err != nil || result.StopReason == "cancelled" {
								reason := "failed"
								if err == nil {
									reason = "cancelled"
								}
								a.rollbackAIChatBranchFor(chat, true, reason)
								chat.warning = ""
								if err != nil {
									chat.err = "AI Chat: edited prompt delivery or completion is uncertain; the agent may have acted. It was not retried. Previous conversation restored."
								} else {
									chat.err = "AI Chat: edited prompt was cancelled; the agent may have acted. It was not retried. Previous conversation restored."
								}
							} else {
								chat.messages[i].promptStatus = "completed"
								chat.branch = nil
								chat.contextLost = false
								a.aiChatDoneFor(chat)
								a.rememberAIChatSessionFor(chat, chat.localID)
							}
							a.invalidate()
						})
					}()
				})
			}()
		})
	}()
}

// rollbackAIChatBranchFor preserves streamed output separately from the restored history.
func (a *app) rollbackAIChatBranchFor(chat *aiChat, restoreSession bool, reason ...string) {
	branch := chat.branch
	if branch == nil {
		return
	}
	branch.failure = "interrupted"
	if len(reason) > 0 {
		branch.failure = reason[0]
	}
	a.aiChatDoneFor(chat)
	chat.failedBranch = append(chat.failedBranch, slices.Clone(chat.messages[branch.index:])...)
	chat.messages = branch.messages
	chat.rawUpdates = branch.rawUpdates
	if restoreSession {
		chat.mu.Lock()
		chat.session = branch.oldSID
		chat.mu.Unlock()
		chat.localID = branch.oldLocalID
		chat.localRevision = branch.oldRevision
	}
	chat.editing = true
	chat.editIndex = branch.index
	chat.editText = branch.text
	chat.branch = nil
}

// cancelAIChat cancels the current prompt.
func (a *app) cancelAIChat() {
	chat := a.aiChatState
	if chat.promptPreparing {
		return
	}
	a.cancelAIChatPermissions()
	chat.mu.Lock()
	client, sid, gen := chat.client, chat.session, chat.gen
	chat.mu.Unlock()
	if client == nil || sid == "" {
		a.closeAIChatFor(chat)
		return
	}
	turn := chat.turn
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := client.Cancel(ctx, sid); err != nil {
			a.postAIChatFor(chat, gen, func() {
				if !a.aiChatSessionIsFor(chat, sid) || !chat.sending || chat.turn != turn {
					return
				}
				if chat.branch != nil {
					a.aiChatErrorFor(chat, "AI Chat: cancel failed")
					a.closeAIChatFor(chat)
					chat.attempted = true
				} else {
					index := -1
					for i := len(chat.messages) - 1; i >= 0; i-- {
						if chat.messages[i].role == "user" {
							index = i
							break
						}
					}
					a.archiveUncertainAIChatFor(chat, index, "uncertain", "Cancellation failed; prompt delivery or completion is uncertain. It was not retried.")
				}
				a.invalidate()
			})
		}
	}()
}

func (a *app) postAIChatFor(chat *aiChat, gen uint64, fn func()) {
	a.post(func() {
		chat.mu.Lock()
		current := chat.gen == gen
		chat.mu.Unlock()
		if current {
			fn()
		}
	})
}

func (a *app) aiChatSessionIsFor(chat *aiChat, sid string) bool {
	chat.mu.Lock()
	defer chat.mu.Unlock()
	return chat.session == sid
}

// aiChatErrorFor sets an error and ends the current turn.
func (a *app) aiChatErrorFor(chat *aiChat, msg string) {
	a.cancelAIChatPermissionsFor(chat)
	chat.err = msg
	chat.sending = false
	for i := range chat.messages {
		chat.messages[i].partial = false
	}
	a.saveLocalAIChatFor(chat)
}

// aiChatDoneFor ends the current turn.
func (a *app) aiChatDoneFor(chat *aiChat) {
	a.cancelAIChatPermissionsFor(chat)
	chat.sending = false
	for i := range chat.messages {
		chat.messages[i].partial = false
	}
	a.saveLocalAIChatFor(chat)
}

func aiChatTimelineID(session, id string) string {
	return fmt.Sprintf("v2:%d:%s%s", len(session), session, id)
}

// aiChatUpdate reduces wire updates in arrival order on the UI thread.
func (chat *aiChat) aiChatUpdate(data json.RawMessage) {
	chat.mu.Lock()
	session := chat.session
	chat.mu.Unlock()
	var fields map[string]json.RawMessage
	if json.Unmarshal(data, &fields) != nil {
		return
	}
	var kind string
	_ = json.Unmarshal(fields["sessionUpdate"], &kind)
	stringField := func(key string) string {
		var value string
		_ = json.Unmarshal(fields[key], &value)
		return value
	}
	appendChunk := func(role, id, text string) {
		if text == "" {
			return
		}
		n := len(chat.messages)
		if n > 0 && chat.messages[n-1].role == "assistant" && chat.messages[n-1].partial && chat.messages[n-1].text == "" && (role != "assistant" || chat.messages[n-1].id != id) {
			chat.messages = chat.messages[:n-1]
			n--
		}
		if n > 0 && chat.messages[n-1].role == role && chat.messages[n-1].id == id && chat.messages[n-1].partial {
			chat.messages[n-1].text += text
			return
		}
		chat.messages = append(chat.messages, aiChatMessage{role: role, id: id, text: text, partial: true})
	}
	contentText := func() (string, bool) {
		var content struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}
		if json.Unmarshal(fields["content"], &content) == nil && content.Type == "text" {
			var raw map[string]json.RawMessage
			var text string
			if json.Unmarshal(fields["content"], &raw) == nil && len(raw["text"]) > 0 && string(raw["text"]) != "null" && json.Unmarshal(raw["text"], &text) == nil {
				return text, false
			}
			return "[Unsupported or invalid content]", true
		}
		if content.Type == "" {
			return "[Unsupported or invalid content]", true
		}
		return "[Unsupported content: " + content.Type + "]", true
	}
	if kind != "agent_message_chunk" && (kind == "agent_thought_chunk" || kind == "tool_call" || kind == "tool_call_update" || kind == "plan" || kind == "notice" || kind == "compaction_update" || kind == "compaction_summary_chunk") {
		if n := len(chat.messages); n > 0 && chat.messages[n-1].role == "assistant" && chat.messages[n-1].partial && chat.messages[n-1].text == "" {
			chat.messages = chat.messages[:n-1]
		}
	}
	if kind == "user_message_chunk" || kind == "agent_message_chunk" || kind == "agent_thought_chunk" || kind == "compaction_summary_chunk" {
		role, id := "assistant", stringField("messageId")
		if kind == "user_message_chunk" {
			role = "user"
		} else if kind == "agent_thought_chunk" {
			role = "thinking"
		} else if kind == "compaction_summary_chunk" {
			role, id = "compaction summary", stringField("compactionId")
		}
		text, nonText := contentText()
		appendChunk(role, id, text)
		if nonText && len(chat.messages) > 0 {
			chat.messages[len(chat.messages)-1].nonText = true
		}
		return
	}
	if kind == "tool_call" || kind == "tool_call_update" {
		id := stringField("toolCallId")
		if id == "" {
			return
		}
		toolID := aiChatTimelineID(session, id)
		index := -1
		for i := range chat.messages {
			if chat.messages[i].role == "tool" && chat.messages[i].id == toolID {
				index = i
				break
			}
		}
		if index < 0 {
			chat.messages = append(chat.messages, aiChatMessage{role: "tool", id: toolID, fields: make(map[string]json.RawMessage)})
			index = len(chat.messages) - 1
		}
		m := &chat.messages[index]
		if m.fields == nil {
			m.fields = make(map[string]json.RawMessage)
		}
		for _, key := range []string{"title", "name", "kind", "status", "locations", "content", "rawInput", "rawOutput"} {
			if value, ok := fields[key]; ok && string(value) != "null" {
				m.fields[key] = value
			}
		}
		m.text = aiChatFieldsText("Tool "+id, m.fields, []string{"title", "name", "kind", "status", "locations", "content", "rawInput", "rawOutput"})
		return
	}
	if kind == "plan_update" || kind == "plan_removed" {
		id := stringField("planId")
		if kind == "plan_update" {
			var plan struct {
				ID string `json:"planId"`
			}
			_ = json.Unmarshal(fields["plan"], &plan)
			id = plan.ID
		}
		if id != "" {
			key := aiChatTimelineID(session, id)
			text := aiChatFieldsText(kind, fields, []string{"planId", "plan"})
			for i := range chat.messages {
				if chat.messages[i].role == "plan_update" && chat.messages[i].id == key {
					chat.messages[i].text = text
					return
				}
			}
			chat.messages = append(chat.messages, aiChatMessage{role: "plan_update", id: key, text: text})
		}
		return
	}
	if kind == "plan" || kind == "notice" || kind == "compaction_update" {
		keys := []string{"title", "description", "severity", "entries", "planId", "plan", "content", "compactionId", "status", "summary", "error"}
		if kind == "plan" || kind == "compaction_update" {
			id := aiChatTimelineID(session, stringField("compactionId"))
			for i := range chat.messages {
				m := &chat.messages[i]
				if m.role == kind && m.id == id {
					if m.fields == nil {
						m.fields = make(map[string]json.RawMessage)
					}
					for _, key := range keys {
						if value, ok := fields[key]; ok && string(value) != "null" {
							m.fields[key] = value
						}
					}
					m.text = aiChatFieldsText(kind, m.fields, keys)
					return
				}
			}
			chat.messages = append(chat.messages, aiChatMessage{role: kind, id: id, fields: fields, text: aiChatFieldsText(kind, fields, keys)})
			return
		}
		chat.messages = append(chat.messages, aiChatMessage{role: kind, text: aiChatFieldsText(kind, fields, keys)})
	}
}

func aiChatFieldsText(label string, fields map[string]json.RawMessage, keys []string) string {
	var out strings.Builder
	out.WriteString(label)
	for _, key := range keys {
		value, ok := fields[key]
		if !ok || string(value) == "null" {
			continue
		}
		var text string
		if json.Unmarshal(value, &text) != nil {
			text = string(value)
		}
		if len(text) > 16384 {
			text = strings.ToValidUTF8(text[:16384], "�") + "… [truncated]"
		}
		out.WriteByte('\n')
		out.WriteString(key)
		out.WriteString(": ")
		out.WriteString(text)
	}
	return out.String()
}

func (a *app) startAIChat() {
	a.startAIChatFor(a.aiChatState)
}

func (a *app) startAIChatFor(chat *aiChat) {
	if chat.attempted || chat.archive {
		return
	}
	config := a.aiChatConfigFor(chat)
	if config.provider != "" {
		chat.provider = config.provider
		if a.settings.Prefs.DefaultProvider == "" && len(a.settings.Prefs.AgentACP) == 1 {
			a.setPref("default_provider", func(p *settings.Prefs) { p.DefaultProvider = config.provider })
		}
	}
	chat.mu.Lock()
	chat.config = config
	gen := chat.gen
	chat.mu.Unlock()
	chat.attempted = true
	chat.starting = true
	chat.err = ""
	writer := a.ensureAIChatLocalWriterFor(chat)
	go func() {
		_, _, err := a.ensureAIAgentFor(chat, gen, config, writer)
		a.postAIChatFor(chat, gen, func() {
			chat.starting = false
			if err != nil {
				chat.err = err.Error()
			}
			a.invalidate()
		})
	}()
}

type aiChatOptionsClient interface {
	Session(string) (acp.SessionInfo, bool)
	SetConfigOption(context.Context, string, string, string) error
	SetConfigOptionBoolean(context.Context, string, string, bool) error
}

// aiChatCopyActiveOptions transfers advertised model, mode, and thinking selections to a branch.
func aiChatCopyActiveOptions(ctx context.Context, client *acp.Client, sid string, old acp.SessionInfo) string {
	var warnings []string
	for _, option := range old.ConfigOptions {
		info, ok := client.Session(sid)
		if !ok {
			warnings = append(warnings, "new session options unavailable")
			break
		}
		if option.Select != nil && option.Select.Category != nil && (*option.Select.Category == sdk.SessionConfigOptionCategoryModel || *option.Select.Category == sdk.SessionConfigOptionCategoryMode || *option.Select.Category == sdk.SessionConfigOptionCategoryThoughtLevel) {
			previous := option.Select
			found := false
			for _, candidate := range info.ConfigOptions {
				current := candidate.Select
				if current != nil && current.Id == previous.Id && current.Category != nil && *current.Category == *previous.Category {
					found = true
					if current.CurrentValue != previous.CurrentValue && client.SetConfigOption(ctx, sid, string(current.Id), string(previous.CurrentValue)) != nil {
						warnings = append(warnings, previous.Name+" could not be restored")
					}
					break
				}
			}
			if !found {
				warnings = append(warnings, previous.Name+" unavailable in new session")
			}
		} else if option.Boolean != nil && option.Boolean.Category != nil && (*option.Boolean.Category == sdk.SessionConfigOptionCategoryModel || *option.Boolean.Category == sdk.SessionConfigOptionCategoryThoughtLevel) {
			previous := option.Boolean
			found := false
			for _, candidate := range info.ConfigOptions {
				current := candidate.Boolean
				if current != nil && current.Id == previous.Id && current.Category != nil && *current.Category == *previous.Category {
					found = true
					if current.CurrentValue != previous.CurrentValue && client.SetConfigOptionBoolean(ctx, sid, string(current.Id), previous.CurrentValue) != nil {
						warnings = append(warnings, previous.Name+" could not be restored")
					}
					break
				}
			}
			if !found {
				warnings = append(warnings, previous.Name+" unavailable in new session")
			}
		}
	}
	if len(warnings) > 0 {
		return "AI Chat warning: " + strings.Join(warnings, "; ") + "."
	}
	return ""
}

func aiChatSetInitialOptions(ctx context.Context, client aiChatOptionsClient, sid string, config aiChatConfig) (string, error) {
	var warnings []string
	for _, item := range []struct {
		category sdk.SessionConfigOptionCategory
		value    string
	}{
		{sdk.SessionConfigOptionCategoryModel, config.model},
		{sdk.SessionConfigOptionCategoryMode, config.mode},
		{sdk.SessionConfigOptionCategoryThoughtLevel, config.thought},
	} {
		if item.value == "" {
			continue
		}
		info, ok := client.Session(sid)
		if !ok {
			return "", errors.New("AI Chat: session unavailable while setting defaults")
		}
		found := false
		for _, option := range info.ConfigOptions {
			if option.Select != nil && option.Select.Category != nil && *option.Select.Category == item.category {
				found = true
				if client.SetConfigOption(ctx, sid, string(option.Select.Id), item.value) != nil {
					warnings = append(warnings, fmt.Sprintf("default %s unsupported or rejected by agent", item.category))
				}
				break
			}
			if item.category == sdk.SessionConfigOptionCategoryThoughtLevel && option.Boolean != nil && option.Boolean.Category != nil && *option.Boolean.Category == item.category {
				found = true
				value, err := strconv.ParseBool(item.value)
				if (item.value != "true" && item.value != "false") || err != nil || client.SetConfigOptionBoolean(ctx, sid, string(option.Boolean.Id), value) != nil {
					warnings = append(warnings, fmt.Sprintf("default %s unsupported or rejected by agent", item.category))
				}
				break
			}
		}
		if !found {
			warnings = append(warnings, fmt.Sprintf("agent does not advertise a %s option", item.category))
		}
	}
	if len(warnings) > 0 {
		return "AI Chat warning: " + strings.Join(warnings, "; ") + ". Current agent settings remain in use where defaults failed.", nil
	}
	return "", nil
}

// ensureAIAgentFor starts the ACP client and session if they are not running.
func (a *app) ensureAIAgentFor(chat *aiChat, gen uint64, config aiChatConfig, writer *aiChatLocalWriter) (*acp.Client, string, error) {
	chat.mu.Lock()
	if chat.gen != gen {
		chat.mu.Unlock()
		return nil, "", context.Canceled
	}
	if chat.client != nil && chat.session != "" {
		client, sid := chat.client, chat.session
		chat.mu.Unlock()
		return client, sid, nil
	}
	chat.mu.Unlock()
	if config.problem != "" {
		return nil, "", errors.New(config.problem)
	}
	if config.command == "" {
		return nil, "", errAIChatNoAgent
	}
	client, err := acp.StartWithEnv(config.command, config.args, config.cwd, config.env, a.aiChatHandlers(chat, gen))
	if err != nil {
		return nil, "", errors.New("AI Chat: cannot start agent; check command and environment")
	}
	chat.mu.Lock()
	if chat.gen != gen {
		chat.mu.Unlock()
		client.Close()
		return nil, "", context.Canceled
	}
	chat.client = client
	chat.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if _, err = client.Initialize(ctx); err == nil {
		var info acp.SessionInfo
		info, err = client.NewSession(ctx, config.cwd, "")
		if err != nil {
			err = errors.New("AI Chat: cannot create agent session")
		}
		if err == nil && info.SessionID == "" {
			err = errors.New("acp: session response missing sessionId")
		}
		var warning string
		var localID string
		if err == nil {
			localID, err = aiChatNewLocalID()
			if err != nil {
				err = errors.New("AI Chat: cannot generate local session ID")
			}
		}
		if err == nil {
			warning, err = aiChatSetInitialOptions(ctx, client, info.SessionID, config)
		}
		if err == nil {
			chat.mu.Lock()
			if chat.gen == gen {
				chat.mu.Unlock()
				a.postAIChatFor(chat, gen, func() {
					if chat.bindAIChatStartup(client, gen, info.SessionID) {
						chat.localID = localID
						writer.enqueue(aiChatWrite{
							session:  chatstore.Session{ID: localID, Provider: config.provider, AgentSessionID: info.SessionID, Cwd: config.cwd, UpdatedAt: time.Now().UnixMilli()},
							snapshot: aiChatSnapshot{Version: 1, Messages: []aiChatStoredMessage{}},
							initial:  true,
						})
						chat.localRevision = 0
						chat.localCwd = config.cwd
						chat.provider = config.provider
						if draft := chat.newSessionDraft; draft != nil {
							if chat.input == draft.input && slices.Equal(chat.attachments, draft.attachments) {
								chat.input = ""
								chat.inputSubmit = false
								chat.attachments = nil
								chat.picker = aiChatFilePicker{}
							}
							chat.newSessionDraft = nil
						}
						a.rememberAIChatSessionFor(chat, localID)
						chat.archive = false

						chat.warning = warning
						a.saveLocalAIChatFor(chat)
						a.invalidate()
					}
				})
				return client, info.SessionID, nil
			}
			chat.mu.Unlock()
			err = context.Canceled
		}
	} else {
		err = errors.New("AI Chat: cannot initialize agent")
	}
	client.Close()
	chat.mu.Lock()
	if chat.gen == gen {
		chat.client, chat.session = nil, ""
	}
	chat.mu.Unlock()
	return nil, "", err
}

func (chat *aiChat) bindAIChatStartup(client *acp.Client, gen uint64, sid string) bool {
	chat.mu.Lock()
	if chat.gen != gen || chat.client != client || chat.session != "" {
		chat.mu.Unlock()
		return false
	}
	chat.session = sid
	chat.mu.Unlock()

	chat.messages = nil
	chat.rawUpdates = nil
	for _, update := range chat.pending[sid] {
		chat.recordAIChatUpdate(update)
	}
	chat.pending = nil
	return true
}

func (a *app) rememberAIChatSessionFor(chat *aiChat, id string) {
	if chat != a.aiChatState {
		return
	}
	workspace := a.aiChatWorkspaceKey()
	if writer := chat.localWriter; writer != nil && writer.afterInitialWrite(id, func() {
		a.post(func() {
			if chat == a.aiChatState && chat.localID == id && a.aiChatWorkspaceKey() == workspace {
				a.rememberAIChatSessionFor(chat, id)
			}
		})
	}) {
		return
	}
	a.rememberAIChatSession(id)
}

func (a *app) aiChatHandlers(chat *aiChat, gen uint64) acp.Handlers {
	return acp.Handlers{
		OnPermission: func(ctx context.Context, req sdk.RequestPermissionRequest) sdk.PermissionOptionId {
			chat.mu.Lock()
			epoch := chat.permissionEpoch
			chat.mu.Unlock()
			permission := &aiChatPermission{request: req, ctx: ctx, result: make(chan sdk.PermissionOptionId, 1)}
			a.post(func() {
				chat.mu.Lock()
				current := chat.gen == gen && chat.session == string(req.SessionId) && chat.permissionEpoch == epoch
				chat.mu.Unlock()
				if !current || !chat.sending || !chat.permissionsOpen || ctx.Err() != nil {
					permission.result <- ""
					return
				}
				chat.permissions = append(chat.permissions, permission)
				chat.messagesScroll.Y = math.MaxFloat32
				a.invalidate()
			})
			defer a.post(func() { a.removeAIChatPermissionFrom(chat, permission) })
			select {
			case <-ctx.Done():
				return ""
			case id := <-permission.result:
				chat.mu.Lock()
				current := chat.gen == gen && chat.session == string(req.SessionId) && chat.permissionEpoch == epoch
				chat.mu.Unlock()
				if !current || ctx.Err() != nil {
					return ""
				}
				return id
			}
		},
		OnUpdate: func(sid string, update json.RawMessage) {
			data := append(json.RawMessage(nil), update...)
			chat.mu.Lock()
			if chat.gen != gen || chat.closing {
				chat.mu.Unlock()
				return
			}
			chat.queuedUpdates++
			chat.mu.Unlock()
			a.post(func() {
				chat.mu.Lock()
				chat.queuedUpdates--
				current, bound := chat.gen == gen, chat.session
				chat.mu.Unlock()
				if !current {
					return
				}
				if bound == "" || (bound != sid && chat.starting && chat.editing) {
					if chat.pending == nil {
						chat.pending = make(map[string][]json.RawMessage)
					}
					chat.pending[sid] = append(chat.pending[sid], data)
				} else if bound == sid {
					for _, queued := range chat.pending[sid] {
						chat.recordAIChatUpdate(queued)
					}
					delete(chat.pending, sid)
					chat.recordAIChatUpdate(data)
					a.scheduleLocalAIChatFor(chat)
					a.invalidate()
				}
			})
		},
	}
}

// errAIChatNoAgent is that no agent command is configured.
var errAIChatNoAgent = errors.New("AI Chat: no agent command is set; set one in Settings → AI")
