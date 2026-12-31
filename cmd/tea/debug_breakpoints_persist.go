package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"tea/internal/breakpointstore"
	"tea/internal/remote"
)

const breakpointFile = "breakpoints.json"

type savedBreakpoints struct {
	Version     int          `json:"version"`
	Disabled    bool         `json:"disabled"`
	Breakpoints []Breakpoint `json:"breakpoints"`
}

func breakpointWorkspaceKey(root string) string {
	root = filepath.Clean(root)
	if runtime.GOOS == "windows" {
		root = strings.ToLower(root)
	}
	return root
}

func breakpointStoredPath(root, path string) string {
	rel, err := filepath.Rel(root, path)
	if err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel) {
		return rel
	}
	return path
}

func breakpointAbsolutePath(root, path string) string {
	if filepath.IsAbs(path) {
		return filepath.Clean(path)
	}
	return filepath.Join(root, path)
}

func legacyBreakpoints(root string) (breakpointstore.Snapshot, error) {
	var snapshot breakpointstore.Snapshot
	data, err := os.ReadFile(filepath.Join(root, ".tea", breakpointFile))
	if os.IsNotExist(err) {
		return snapshot, nil
	}
	if err != nil {
		return snapshot, err
	}
	var saved savedBreakpoints
	if err := json.Unmarshal(data, &saved); err != nil {
		return snapshot, err
	}
	if saved.Version != 1 {
		return snapshot, fmt.Errorf("unsupported breakpoint file version %d", saved.Version)
	}
	snapshot.Disabled = saved.Disabled
	for _, bp := range saved.Breakpoints {
		if _, ok := breakpointKey(bp.Path, bp.Line); !ok {
			return snapshot, fmt.Errorf("invalid breakpoint %q:%d", bp.Path, bp.Line)
		}
		snapshot.Breakpoints = append(snapshot.Breakpoints, breakpointstore.Breakpoint{Path: breakpointStoredPath(root, bp.Path), Line: bp.Line, Enabled: bp.Enabled})
	}
	return snapshot, nil
}

// loadBreakpoints replaces the previous workspace state and imports legacy data once.
func (a *app) loadBreakpoints(root string) {
	a.ReleaseBreakpoints()
	if root == "" || remote.Is(root) || a.conn != nil {
		return
	}
	store, err := breakpointstore.Open()
	if err != nil {
		a.setBreakpointLoadError(root, err)
		return
	}
	a.loadBreakpointsFromStore(root, store)
}

// The app owns store after this call, including on failure.
func (a *app) loadBreakpointsFromStore(root string, store *breakpointstore.Store) {
	key := breakpointWorkspaceKey(root)
	snapshot, exists, err := store.Load(key)
	if err == nil && !exists {
		snapshot, err = legacyBreakpoints(root)
		if err == nil {
			snapshot.Revision, err = store.Save(key, snapshot)
			if errors.Is(err, breakpointstore.ErrConflict) {
				snapshot, _, err = store.Load(key)
			}
		}
	}
	points := make(map[breakpointLocation]bool, len(snapshot.Breakpoints))
	if err == nil {
		for _, bp := range snapshot.Breakpoints {
			path, ok := breakpointKey(breakpointAbsolutePath(root, bp.Path), bp.Line)
			if !ok {
				err = fmt.Errorf("invalid stored breakpoint %q:%d", bp.Path, bp.Line)
				break
			}
			points[path] = bp.Enabled
		}
	}
	debugBreakpoints.Lock()
	state := breakpointStateLocked(a)
	state.root, state.store, state.loadErr = root, store, err
	if err == nil {
		state.points, state.disabled, state.revision = points, snapshot.Disabled, snapshot.Revision
	}
	debugBreakpoints.Unlock()
	if err != nil {
		a.fail("Could not load breakpoints: %v", err)
	}
}

func (a *app) setBreakpointLoadError(root string, err error) {
	debugBreakpoints.Lock()
	state := breakpointStateLocked(a)
	state.root, state.loadErr = root, err
	debugBreakpoints.Unlock()
	a.fail("Could not load breakpoints: %v", err)
}

// persistBreakpoints uses optimistic revisions so windows cannot overwrite each other.
func (a *app) persistBreakpoints() {
	debugBreakpoints.Lock()
	state := debugBreakpoints.apps[a]
	if state == nil || state.root == "" {
		debugBreakpoints.Unlock()
		return
	}
	if state.loadErr != nil {
		err := state.loadErr
		debugBreakpoints.Unlock()
		a.fail("Breakpoints not saved: %v", err)
		return
	}
	snapshot := breakpointstore.Snapshot{Disabled: state.disabled, Revision: state.revision}
	for _, bp := range state.snapshotLocked().Breakpoints {
		snapshot.Breakpoints = append(snapshot.Breakpoints, breakpointstore.Breakpoint{Path: breakpointStoredPath(state.root, bp.Path), Line: bp.Line, Enabled: bp.Enabled})
	}
	revision, err := state.store.Save(breakpointWorkspaceKey(state.root), snapshot)
	if err == nil {
		state.revision = revision
	}
	debugBreakpoints.Unlock()
	if err != nil {
		a.fail("Could not save breakpoints: %v", err)
	}
}
