package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	"github.com/egoist/mygo/ui"

	"tea/internal/acp"
	"tea/internal/bg"
	"tea/internal/lsp"
	"tea/internal/remote"
	"tea/internal/settings"
	"tea/internal/workspace"
)

type aiChatAttachment struct {
	root      string
	path      string
	lineStart int
	lineEnd   int
}

type aiChatFilePicker struct {
	open     bool
	start    int
	end      int
	query    string
	selected int
}

type aiChatFileChoice struct {
	root  string
	path  string
	label string
}

// aiChatMention finds a query immediately before the caret, in rune offsets.
func aiChatMention(text string, caret int) (int, string, bool) {
	runes := []rune(text)
	if caret < 0 || caret > len(runes) {
		return 0, "", false
	}
	for i := caret - 1; i >= 0; i-- {
		if runes[i] == '@' {
			if i > 0 && !unicode.IsSpace(runes[i-1]) {
				return 0, "", false
			}
			return i, string(runes[i+1 : caret]), true
		}
		if unicode.IsSpace(runes[i]) {
			break
		}
	}
	return 0, "", false
}

func (a *app) aiChatFileInput(in ui.Element) {
	chat := a.aiChatState
	picker := &chat.picker
	changed := in.Changed()
	submitted := chat.inputSubmit
	chat.inputSubmit = false
	_, caret := in.TextAnchorCaret()
	if changed {
		start, query, ok := aiChatMention(chat.input, caret)
		if ok && !picker.open && (a.aiChatFiles == nil || a.aiChatFilesKey != a.aiChatWorkspaceKey()) {
			a.aiChatFilesRead.Invalidate()
		}
		picker.open = ok
		if ok {
			if picker.start != start || picker.query != query {
				picker.selected = 0
			}
			picker.start, picker.end, picker.query = start, caret, query
		}
	}
	if picker.open {
		start, query, ok := aiChatMention(chat.input, caret)
		if !ok || start != picker.start || query != picker.query {
			picker.open = false
		}
	}
	if picker.open {
		choices := a.aiChatFileChoices()
		if in.Shortcut(0, ui.KeyEscape) {
			picker.open = false
		}
		if submitted {
			if picker.selected < len(choices) {
				a.aiChatChooseFile(in, choices[picker.selected])
			}
			return
		}
	} else if submitted {
		a.sendAIChatPrompt()
	}
}

func (a *app) aiChatFileChoices() []aiChatFileChoice {
	if a.root == "" || remote.Is(a.root) || a.conn != nil || a.aiChatFilesKey != a.aiChatWorkspaceKey() {
		return nil
	}
	labels := make([]string, len(a.aiChatFiles))
	for i, file := range a.aiChatFiles {
		labels[i] = file.label
	}
	matches := workspace.Fuzzy(labels, a.aiChatState.picker.query, 60)
	choices := make([]aiChatFileChoice, 0, len(matches))
	for _, match := range matches {
		choices = append(choices, a.aiChatFiles[match.Index])
	}
	return choices
}

func (a *app) refreshAIChatFiles() {
	if a.root == "" || remote.Is(a.root) || a.conn != nil {
		return
	}
	key := a.aiChatWorkspaceKey()
	if (key == a.aiChatFilesKey && a.aiChatFiles != nil && !a.aiChatFilesRead.Stale()) ||
		(key == a.aiChatFilesRun && a.aiChatFilesRead.Running()) {
		return
	}
	a.aiChatFilesRead.Invalidate()
	if !a.aiChatFilesRead.Start(key) {
		return
	}
	a.aiChatFilesRun = key
	primary := a.root
	roots := append([]string{primary}, a.window.AdditionalRoots...)
	labels := make(map[string]string, len(roots))
	used := make(map[string]bool, len(roots))
	for _, root := range roots[1:] {
		name := filepath.Base(root)
		label := name
		for n := 2; used[label]; n++ {
			label = fmt.Sprintf("%s (%d)", name, n)
		}
		labels[root] = label
		used[label] = true
	}
	bg.Go(func() {
		defer recoverCrash()
		files := make([]aiChatFileChoice, 0)
		for _, root := range roots {
			for _, path := range workspace.Index(root) {
				label := path
				if root != primary {
					label = filepath.ToSlash(filepath.Join(labels[root], path))
				}
				files = append(files, aiChatFileChoice{root: root, path: path, label: label})
			}
		}
		a.post(func() {
			if a.aiChatFilesRead.Done(key) {
				a.aiChatFilesRun = ""
				if a.aiChatWorkspaceKey() == key {
					a.aiChatFiles, a.aiChatFilesKey = files, key
				}
			}
		})
	})
}

func (a *app) aiChatChooseFile(in ui.Element, choice aiChatFileChoice) {
	chat := a.aiChatState
	picker := &chat.picker
	item := aiChatAttachment{root: choice.root, path: choice.path}
	if _, err := a.aiChatAttachmentPath(item); err != nil {
		chat.err = err.Error()
		return
	}
	if !slices.Contains(chat.attachments, item) {
		chat.attachments = append(chat.attachments, item)
	}
	runes := []rune(chat.input)
	if picker.start >= 0 && picker.start <= picker.end && picker.end <= len(runes) {
		chat.input = string(runes[:picker.start]) + string(runes[picker.end:])
		in.SetTextSelection(picker.start, picker.start)
	}
	picker.open = false
	in.Focus()
}

func (a *app) aiChatFilePickerView(c *ui.Context, in ui.Element) {
	picker := &a.aiChatState.picker
	if !picker.open {
		return
	}
	p := a.pal
	local := a.root != "" && !remote.Is(a.root) && a.conn == nil
	var choices []aiChatFileChoice
	if local {
		a.refreshAIChatFiles()
		choices = a.aiChatFileChoices()
		picker.selected = max(0, min(picker.selected, len(choices)-1))
	}
	ui.Overlay(c, func() {
		panel := a.floating(c, ui.Column(c.Key("ai-chat-files-popover")).Role(ui.RolePopup).
			AttachTo(in, ui.AnchorTopLeft, ui.AnchorBottomLeft).Margin(4, 0, 0, 0).
			Width(in.Bounds().W).MaxHeight(160).Padding(4).AlignItems(ui.Start).
			Clip().KeepFocus().Label("AI Chat file suggestions"), false)
		panel.Children(func() {
			if !local {
				ui.Text(c, "File attachments require a local workspace; remote workspaces are not supported.").FontSize(11).TextColor(p.muted).Padding(4)
				return
			}
			ui.Scroll(c.Key("ai-chat-files")).MaxHeight(152).FillWidth().Children(func() {
				ui.Column(c).FillWidth().AlignItems(ui.Start).Children(func() {
					if len(choices) == 0 {
						ui.Text(c, "No indexed files match.").FontSize(11).TextColor(p.muted).Padding(4)
					}
					for i, choice := range choices {
						row := ui.ButtonBase(c.Key("ai-chat-file:"+choice.root+":"+choice.path)).FillWidth().Padding(4, 6).Radius(4).
							Justify(ui.Start).AlignItems(ui.Center).Label(choice.label)
						if i == picker.selected || row.Hovered() {
							row.Background(p.selected)
						}
						row.Children(func() {
							ui.Text(c, choice.label).Font(a.font.family).FontSize(11).TextColor(p.text).SingleLine().Shrink(1)
						})
						if row.Clicked() {
							a.aiChatChooseFile(in, choice)
						}
					}
				})
			})
		})
	})
}

func (a *app) aiChatAttachmentsView(c *ui.Context) {
	chat := a.aiChatState
	if len(chat.attachments) == 0 {
		return
	}
	ui.Row(c).FillWidth().Padding(8).Gap(6).Wrap().Children(func() {
		for _, item := range slices.Clone(chat.attachments) {
			label := aiChatAttachmentLabel(item)
			key := fmt.Sprintf("ai-chat-attachment:%q:%q:%d:%d", item.root, item.path, item.lineStart, item.lineEnd)
			chip := ui.Row(c.Key(key)).Gap(4).AlignItems(ui.Center).Shrink(1).
				Padding(3, 6).Radius(4).Background(a.pal.chrome).Border(1, a.pal.border)
			chip.Children(func() {
				ui.Text(c, label).FontSize(11).TextColor(a.pal.text).SingleLine().Shrink(1)
				button := ui.ButtonBase(c.Key(key + ":remove")).Label("Remove " + label)
				button.Children(func() { ui.Text(c, "×").FontSize(12).TextColor(a.pal.muted) })
				if button.Clicked() {
					chat.attachments = slices.DeleteFunc(chat.attachments, func(other aiChatAttachment) bool { return other == item })
				}
			})
		}
	})
}

func aiChatAttachmentLabel(item aiChatAttachment) string {
	label := "@" + item.path
	if item.lineStart > 0 && item.lineEnd >= item.lineStart {
		label = "@" + filepath.Base(item.path) + fmt.Sprintf(" (%d:%d)", item.lineStart, item.lineEnd)
	}
	return label
}

// sendSelectionToAIChat adds an editor selection as a file chip without sending
// it immediately, so the user can add instructions before submitting.
func (a *app) sendSelectionToAIChat(path string, lineStart, lineEnd int) {
	if a.root == "" || remote.Is(a.root) {
		a.fail("AI Chat requires a local workspace")
		return
	}

	root := a.explorerRoot(path)
	if root == "" {
		a.fail("AI Chat: attachment must be a local workspace file")
		return
	}
	rel, err := filepath.Rel(root, path)
	if err != nil {
		a.fail("AI Chat: attachment must be a local workspace file")
		return
	}
	item := aiChatAttachment{root: root, path: rel, lineStart: lineStart, lineEnd: lineEnd}
	if _, err := a.aiChatAttachmentPath(item); err != nil {
		a.fail("%s", err)
		return
	}
	chat := a.aiChatState
	if !slices.Contains(chat.attachments, item) {
		chat.attachments = append(chat.attachments, item)
	}
	if !a.window.AIPanelOpen {
		a.window.AIPanelOpen = true
		if a.window.AIPanelWidth == 0 {
			a.window.AIPanelWidth = settings.DefaultLayout.AIPanelWidth
		}
		a.settings.Changed()
	}
	a.invalidate()
}

func (a *app) aiChatAttachmentPath(item aiChatAttachment) (string, error) {
	fail := errors.New("AI Chat: attachment must be a local workspace file")
	if a.root == "" || remote.Is(a.root) || item.root == "" || (item.root != a.root && !slices.Contains(a.window.AdditionalRoots, item.root)) || remote.Is(item.root) || remote.Is(item.path) || a.conn != nil || filepath.IsAbs(item.path) {
		return "", fail
	}
	root, err := filepath.Abs(item.root)
	if err != nil {
		return "", fail
	}
	path := filepath.Join(root, item.path)
	if !localPathContains(root, path) {
		return "", fail
	}
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", fail
	}
	realPath, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", fail
	}
	rel, err := filepath.Rel(realRoot, realPath)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", fail
	}
	info, err := os.Stat(realPath)
	if err != nil || !info.Mode().IsRegular() {
		return "", fail
	}
	return path, nil
}

func (a *app) aiChatPromptBlocks(text string) ([]acp.Content, error) {
	return a.aiChatPromptBlocksFor(text, slices.Clone(a.aiChatState.attachments))
}

func (a *app) aiChatPromptBlocksFor(text string, attachments []aiChatAttachment) ([]acp.Content, error) {
	promptAttachments := slices.Clone(attachments)
	blocks := []acp.Content{{Type: "text"}}
	for i, item := range attachments {
		path, err := a.aiChatAttachmentPath(item)
		if err != nil {
			return nil, err
		}
		if item.root != a.root {
			promptAttachments[i].path = path
		}
		block := acp.Content{Type: "resource_link", URI: lsp.URI(path), Name: filepath.Base(path), Title: aiChatAttachmentLabel(item)}
		if item.lineStart > 0 && item.lineEnd >= item.lineStart {
			block.Description = fmt.Sprintf("Selected lines %d-%d", item.lineStart, item.lineEnd)
		}
		blocks = append(blocks, block)
	}
	blocks[0].Text = aiChatPromptText(text, promptAttachments)
	return blocks, nil
}

func aiChatPromptText(text string, attachments []aiChatAttachment) string {
	if len(attachments) == 0 {
		return text
	}
	var b strings.Builder
	b.WriteString(text)
	b.WriteString("\n\nAttached AI Chat context (limit changes to these targets unless explicitly asked otherwise):")
	for _, item := range attachments {
		b.WriteString("\n- ")
		b.WriteString(item.path)
		if item.lineStart > 0 && item.lineEnd >= item.lineStart {
			fmt.Fprintf(&b, " lines %d-%d; this selected range is the requested scope", item.lineStart, item.lineEnd)
		}
	}
	return b.String()
}

func aiChatDisplayText(text string, attachments []aiChatAttachment) string {
	for _, item := range attachments {
		text += "\n" + aiChatAttachmentLabel(item)
	}
	return text
}
