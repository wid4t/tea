package main

import (
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	sdk "github.com/coder/acp-go-sdk"
)

func TestAIChatFilterWorkspaceSessions(t *testing.T) {
	base := t.TempDir()
	primary := filepath.Join(base, "PrimaryRoot")
	additional := filepath.Join(base, "AdditionalRoot")
	sep := string(filepath.Separator)

	tests := []struct {
		name     string
		roots    []string
		sessions []sdk.SessionInfo
		want     []sdk.SessionInfo
	}{
		{
			name:  "multiroot preserves order and avoids duplicates",
			roots: []string{primary, additional, primary},
			sessions: []sdk.SessionInfo{
				{SessionId: "additional", Cwd: additional},
				{SessionId: "outside", Cwd: base},
				{SessionId: "primary", Cwd: primary},
			},
			want: []sdk.SessionInfo{
				{SessionId: "additional", Cwd: additional},
				{SessionId: "primary", Cwd: primary},
			},
		},
		{
			name:     "subfolder and sibling prefix do not match",
			roots:    []string{primary},
			sessions: []sdk.SessionInfo{{Cwd: filepath.Join(primary, "subfolder")}, {Cwd: primary + "-other"}},
		},
		{
			name:     "empty root and session paths do not match current directory",
			roots:    []string{"", "."},
			sessions: []sdk.SessionInfo{{Cwd: ""}, {Cwd: "."}},
			want:     []sdk.SessionInfo{{Cwd: "."}},
		},
		{
			name:     "empty root does not match current directory",
			roots:    []string{""},
			sessions: []sdk.SessionInfo{{Cwd: "."}},
		},
		{
			name:     "normalize root and session paths",
			roots:    []string{primary + sep + "." + sep},
			sessions: []sdk.SessionInfo{{Cwd: primary + sep + "child" + sep + ".." + sep}},
			want:     []sdk.SessionInfo{{Cwd: primary + sep + "child" + sep + ".." + sep}},
		},
		{
			name:     "relative and absolute paths match",
			roots:    []string{"."},
			sessions: []sdk.SessionInfo{{Cwd: absoluteWorkingDirectory(t)}},
			want:     []sdk.SessionInfo{{Cwd: absoluteWorkingDirectory(t)}},
		},
		{
			name:     "case follows operating system",
			roots:    []string{primary},
			sessions: []sdk.SessionInfo{{Cwd: filepath.Join(base, "primaryroot")}},
			want:     caseMatchSessions(base),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := aiChatFilterWorkspaceSessions(tt.roots, tt.sessions)
			if !slices.EqualFunc(got, tt.want, func(a, b sdk.SessionInfo) bool {
				return a.SessionId == b.SessionId && a.Cwd == b.Cwd
			}) {
				t.Errorf("filtered sessions = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func absoluteWorkingDirectory(t *testing.T) string {
	t.Helper()
	path, err := filepath.Abs(".")
	if err != nil {
		t.Fatal(err)
	}
	return path
}

func caseMatchSessions(base string) []sdk.SessionInfo {
	if runtime.GOOS != "windows" {
		return nil
	}
	return []sdk.SessionInfo{{Cwd: filepath.Join(base, strings.ToLower("PrimaryRoot"))}}
}
