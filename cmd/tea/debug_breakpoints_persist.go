package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"tea/internal/remote"
	"tea/internal/settings"
)

const breakpointFile = "breakpoints.json"

type savedBreakpoints struct {
	Version     int          `json:"version"`
	Disabled    bool         `json:"disabled"`
	Breakpoints []Breakpoint `json:"breakpoints"`
}

// loadBreakpoints replaces the previous workspace state without modifying files.
func (a *app) loadBreakpoints(root string) {
	debugBreakpoints.Lock()
	delete(debugBreakpoints.apps, a)
	if root == "" || remote.Is(root) || a.conn != nil {
		debugBreakpoints.Unlock()
		return
	}
	state := breakpointStateLocked(a)
	state.root = root
	data, err := os.ReadFile(filepath.Join(root, ".tea", breakpointFile))
	if os.IsNotExist(err) {
		debugBreakpoints.Unlock()
		return
	}
	var saved savedBreakpoints
	if err == nil {
		err = json.Unmarshal(data, &saved)
	}
	if err == nil && saved.Version != 1 {
		err = fmt.Errorf("unsupported breakpoint file version %d", saved.Version)
	}
	if err == nil {
		state.points = make(map[breakpointLocation]bool, len(saved.Breakpoints))
		for _, bp := range saved.Breakpoints {
			key, ok := breakpointKey(bp.Path, bp.Line)
			if !ok {
				err = fmt.Errorf("invalid breakpoint %q:%d", bp.Path, bp.Line)
				break
			}
			state.points[key] = bp.Enabled
		}
	}
	if err != nil {
		state.points = nil
		state.loadErr = err
	} else {
		state.disabled = saved.Disabled
	}
	debugBreakpoints.Unlock()
	if err != nil {
		a.fail("Could not load breakpoints: %v", err)
	}
}

// persistBreakpoints serializes writes and never overwrites a file that failed to load.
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
		a.fail("Breakpoints not saved; fix .tea/breakpoints.json: %v", err)
		return
	}
	snapshot := state.snapshotLocked()
	data, err := json.MarshalIndent(savedBreakpoints{Version: 1, Disabled: snapshot.Disabled, Breakpoints: snapshot.Breakpoints}, "", "  ")
	if err == nil {
		data = append(data, '\n')
		err = settings.WriteFile(filepath.Join(state.root, ".tea", breakpointFile), data)
	}
	debugBreakpoints.Unlock()
	if err != nil {
		a.fail("Could not save breakpoints: %v", err)
	}
}
