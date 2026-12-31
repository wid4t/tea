package main

import (
	"path/filepath"
	"testing"

	"tea/internal/chatstore"
)

func TestAIChatWorkspaceIdentity(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "primary")
	one := filepath.Join(base, "one")
	two := filepath.Join(base, "two")
	key := aiChatWorkspaceKey(root, []string{one, two})
	if key != aiChatWorkspaceKey(root, []string{two, one, one}) {
		t.Fatal("additional roots should form a set")
	}
	if key == aiChatWorkspaceKey(root, []string{one}) || key == aiChatWorkspaceKey(one, []string{root, two}) {
		t.Fatal("different workspaces must have different identities")
	}
}

func TestAIChatWorkspaceSessionSelection(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "primary")
	other := filepath.Join(base, "other")
	outside := filepath.Join(base, "outside")
	sessions := []chatstore.Session{
		{ID: "outside", Cwd: outside},
		{ID: "latest", Cwd: root},
		{ID: "selected", Cwd: other},
	}
	roots := []string{root, other}
	for _, tc := range []struct{ selected, want string }{
		{"selected", "selected"},
		{"", "latest"},
		{"deleted", "latest"},
		{"outside", "latest"},
	} {
		if got := aiChatWorkspaceSession(roots, sessions, tc.selected); got != tc.want {
			t.Errorf("selection %q: got %q, want %q", tc.selected, got, tc.want)
		}
	}
	if got := aiChatWorkspaceSession(roots, nil, "deleted"); got != "" {
		t.Fatalf("deleted session with no history: got %q", got)
	}
}
