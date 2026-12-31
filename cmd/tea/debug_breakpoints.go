package main

import (
	"path/filepath"
	"sort"
	"sync"

	"tea/internal/breakpointstore"
)

const breakpointColW = 16

// Breakpoint identifies a source location. Line is one-based and Path is absolute.
// Enabled is false when this location is individually disabled.
type Breakpoint struct {
	Path    string
	Line    int
	Enabled bool
}

// BreakpointSnapshot is a copy of an app's requested breakpoints and global state.
type BreakpointSnapshot struct {
	Breakpoints []Breakpoint
	Disabled    bool
}

type breakpointLocation struct {
	path string
	line int
}

type breakpointState struct {
	points   map[breakpointLocation]bool
	disabled bool
	onChange func(BreakpointSnapshot)
	root     string
	loadErr  error
	store    *breakpointstore.Store
	revision int64
}

// The registry must be released when an app closes; it holds strong app references.
var debugBreakpoints struct {
	sync.Mutex
	apps map[*app]*breakpointState
}

// breakpointStateLocked requires debugBreakpoints to be locked.
func breakpointStateLocked(a *app) *breakpointState {
	if debugBreakpoints.apps == nil {
		debugBreakpoints.apps = make(map[*app]*breakpointState)
	}
	state := debugBreakpoints.apps[a]
	if state == nil {
		state = &breakpointState{}
		debugBreakpoints.apps[a] = state
	}
	return state
}

// pruneBreakpointStateLocked drops empty state without retaining the app.
func pruneBreakpointStateLocked(a *app, state *breakpointState) {
	if len(state.points) == 0 && !state.disabled && state.onChange == nil && state.root == "" {
		delete(debugBreakpoints.apps, a)
	}
}

func breakpointKey(path string, line int) (breakpointLocation, bool) {
	if !filepath.IsAbs(path) || line < 1 {
		return breakpointLocation{}, false
	}
	return breakpointLocation{path: filepath.Clean(path), line: line}, true
}

// snapshotLocked requires debugBreakpoints to be locked. A nil state is empty.
func (state *breakpointState) snapshotLocked() BreakpointSnapshot {
	if state == nil {
		return BreakpointSnapshot{}
	}
	s := BreakpointSnapshot{Disabled: state.disabled}
	for bp, enabled := range state.points {
		s.Breakpoints = append(s.Breakpoints, Breakpoint{Path: bp.path, Line: bp.line, Enabled: enabled})
	}
	sort.Slice(s.Breakpoints, func(i, j int) bool {
		if s.Breakpoints[i].Path != s.Breakpoints[j].Path {
			return s.Breakpoints[i].Path < s.Breakpoints[j].Path
		}
		return s.Breakpoints[i].Line < s.Breakpoints[j].Line
	})
	return s
}

// Breakpoints returns an independent snapshot of this app's requested breakpoints.
func (a *app) Breakpoints() BreakpointSnapshot {
	debugBreakpoints.Lock()
	defer debugBreakpoints.Unlock()
	return debugBreakpoints.apps[a].snapshotLocked()
}

// SetBreakpointChangeHook replaces this app's change hook. A nil hook removes it.
// The hook runs synchronously on the caller's goroutine, outside the state lock.
func (a *app) SetBreakpointChangeHook(hook func(BreakpointSnapshot)) {
	debugBreakpoints.Lock()
	state := debugBreakpoints.apps[a]
	if state == nil && hook != nil {
		state = breakpointStateLocked(a)
	}
	if state != nil {
		state.onChange = hook
		pruneBreakpointStateLocked(a, state)
	}
	debugBreakpoints.Unlock()
}

// ReleaseBreakpoints discards this app's state and hook without notifying the hook.
// Call it when the app closes, after stopping any concurrent breakpoint updates.
func (a *app) ReleaseBreakpoints() {
	debugBreakpoints.Lock()
	state := debugBreakpoints.apps[a]
	delete(debugBreakpoints.apps, a)
	debugBreakpoints.Unlock()
	if state != nil && state.store != nil {
		_ = state.store.Close()
	}
}

// SetBreakpoint adds or removes a location. It returns false for invalid input.
func (a *app) SetBreakpoint(path string, line int, present bool) bool {
	bp, ok := breakpointKey(path, line)
	if !ok {
		return false
	}
	debugBreakpoints.Lock()
	state := debugBreakpoints.apps[a]
	enabled, exists := false, false
	if state != nil {
		enabled, exists = state.points[bp]
	}
	if (present && exists && enabled) || (!present && !exists) {
		debugBreakpoints.Unlock()
		return true
	}
	if state == nil {
		state = breakpointStateLocked(a)
	}
	if present {
		if state.points == nil {
			state.points = make(map[breakpointLocation]bool)
		}
		state.points[bp] = true
	} else {
		delete(state.points, bp)
	}
	snapshot, hook := state.snapshotLocked(), state.onChange
	pruneBreakpointStateLocked(a, state)
	debugBreakpoints.Unlock()
	a.invalidate()
	if hook != nil {
		hook(snapshot)
	}
	a.persistBreakpoints()
	return true
}

// ToggleBreakpoint toggles a location. It returns false for invalid input.
func (a *app) ToggleBreakpoint(path string, line int) bool {
	bp, ok := breakpointKey(path, line)
	if !ok {
		return false
	}
	debugBreakpoints.Lock()
	state := breakpointStateLocked(a)
	if _, exists := state.points[bp]; exists {
		delete(state.points, bp)
	} else {
		if state.points == nil {
			state.points = make(map[breakpointLocation]bool)
		}
		state.points[bp] = true
	}
	snapshot, hook := state.snapshotLocked(), state.onChange
	pruneBreakpointStateLocked(a, state)
	debugBreakpoints.Unlock()
	a.invalidate()
	if hook != nil {
		hook(snapshot)
	}
	a.persistBreakpoints()
	return true
}

// SetBreakpointEnabled enables or disables one breakpoint without removing it.
// It returns false for invalid input or a location not requested.
func (a *app) SetBreakpointEnabled(path string, line int, enabled bool) bool {
	bp, ok := breakpointKey(path, line)
	if !ok {
		return false
	}
	debugBreakpoints.Lock()
	state := debugBreakpoints.apps[a]
	current, exists := false, false
	if state != nil {
		current, exists = state.points[bp]
	}
	if !exists {
		debugBreakpoints.Unlock()
		return false
	}
	if current == enabled {
		debugBreakpoints.Unlock()
		return true
	}
	state.points[bp] = enabled
	snapshot, hook := state.snapshotLocked(), state.onChange
	debugBreakpoints.Unlock()
	a.invalidate()
	if hook != nil {
		hook(snapshot)
	}
	a.persistBreakpoints()
	return true
}

// ClearBreakpoints removes all locations without changing the global enabled state.
func (a *app) ClearBreakpoints() {
	debugBreakpoints.Lock()
	state := debugBreakpoints.apps[a]
	if state == nil || len(state.points) == 0 {
		debugBreakpoints.Unlock()
		return
	}
	state.points = nil
	snapshot, hook := state.snapshotLocked(), state.onChange
	pruneBreakpointStateLocked(a, state)
	debugBreakpoints.Unlock()
	a.invalidate()
	if hook != nil {
		hook(snapshot)
	}
	a.persistBreakpoints()
}

// SetBreakpointsDisabled changes this app's global enabled state without removing locations.
func (a *app) SetBreakpointsDisabled(disabled bool) {
	debugBreakpoints.Lock()
	state := debugBreakpoints.apps[a]
	if state == nil && !disabled {
		debugBreakpoints.Unlock()
		return
	}
	if state == nil {
		state = breakpointStateLocked(a)
	}
	if state.disabled == disabled {
		debugBreakpoints.Unlock()
		return
	}
	state.disabled = disabled
	snapshot, hook := state.snapshotLocked(), state.onChange
	pruneBreakpointStateLocked(a, state)
	debugBreakpoints.Unlock()
	a.invalidate()
	if hook != nil {
		hook(snapshot)
	}
	a.persistBreakpoints()
}

// breakpointHoverLine uses the same gutter coordinates for preview and clicks.
func (a *app) breakpointHoverLine(d *editor, g geometry, x, y float32) (int, bool) {
	if a.livePreview(d) || d.gutterW <= 0 || !filepath.IsAbs(d.path) || g.n <= 0 {
		return 0, false
	}
	gx := x - d.hscroll.X
	if gx < a.breakpointColumnX() || gx >= a.breakpointColumnX()+breakpointColW || y < float32(len(d.sticky))*a.font.lineH {
		return 0, false
	}
	pos := y + d.vscroll.Y - editorPadY
	if pos < 0 || pos >= g.top(g.n) {
		return 0, false
	}
	return g.at(pos), true
}

func (a *app) breakpointColumnX() float32 {
	if a.settings.EditorAgentContext {
		return lineCommentSize + 2
	}
	return 4
}
