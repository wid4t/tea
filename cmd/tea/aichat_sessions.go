package main

import (
	"path/filepath"
	"runtime"
	"strings"

	sdk "github.com/coder/acp-go-sdk"
)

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
