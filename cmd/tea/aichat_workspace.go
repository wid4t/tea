package main

import (
	"encoding/json"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"tea/internal/chatstore"
)

// aiChatWorkspaceKey keeps the primary root distinct and treats additional roots as a set.
func aiChatWorkspaceKey(root string, additional []string) string {
	normalize := func(path string) string {
		if path == "" {
			return ""
		}
		if absolute, err := filepath.Abs(path); err == nil {
			path = absolute
		}
		path = filepath.Clean(path)
		if runtime.GOOS == "windows" {
			path = strings.ToLower(path)
		}
		return path
	}
	primary := normalize(root)
	others := make([]string, 0, len(additional))
	for _, root := range additional {
		root = normalize(root)
		if root != "" && root != primary {
			others = append(others, root)
		}
	}
	slices.Sort(others)
	others = slices.Compact(others)
	key, _ := json.Marshal(struct {
		Root  string   `json:"root"`
		Roots []string `json:"roots"`
	}{primary, others})
	return string(key)
}

func (a *app) aiChatWorkspaceKey() string {
	return aiChatWorkspaceKey(a.root, a.window.AdditionalRoots)
}

func aiChatReadWorkspaceSession(key string) (string, error) {
	store, err := chatstore.Open()
	if err != nil {
		return "", err
	}
	id, err := store.ActiveSession(key)
	if closeErr := store.Close(); err == nil {
		err = closeErr
	}
	return id, err
}

func (a *app) rememberAIChatSession(id string) {
	store, err := chatstore.Open()
	if err == nil {
		err = store.SetActiveSession(a.aiChatWorkspaceKey(), id)
		if closeErr := store.Close(); err == nil {
			err = closeErr
		}
	}
	if err != nil {
		a.aiChatState.storeError = "AI Chat: cannot remember the active session for this workspace."
	}
}
