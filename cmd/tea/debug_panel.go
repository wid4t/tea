package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"tea/internal/debugger"
	"tea/internal/remote"
	"tea/internal/settings"
)

type debugFrame struct {
	ID     int    `json:"id"`
	Name   string `json:"name"`
	Line   int    `json:"line"`
	Column int    `json:"column"`
	Source struct {
		Path string `json:"path"`
	} `json:"source"`
}

type debugVariable struct {
	Name             string `json:"name"`
	Value            string `json:"value"`
	Type             string `json:"type"`
	Reference        int    `json:"variablesReference"`
	NamedVariables   *int   `json:"namedVariables"`
	IndexedVariables *int   `json:"indexedVariables"`
	children         []*debugVariable
	open             bool
	loading          bool
	loaded           bool
}

type debugSession struct {
	cancel  context.CancelFunc
	client  *debugger.Client
	updates chan BreakpointSnapshot
	root    string
}

type debugPanel struct {
	open          bool
	configs       []debugger.Config
	selected      int
	framesTab     bool
	status        string
	err           string
	breakpointErr string
	errors        []string
	session       *debugSession
	starting      bool
	stopped       bool
	resuming      bool
	frameID       int
	frameSelected bool
	thread        int
	revision      int
	frames        []debugFrame
	executionPath string
	executionLine int
	variables     []*debugVariable
}

func (a *app) toggleDebugger() {
	if a.window.AIPanelOpen {
		a.debug.open = false
	}
	a.debug.open = !a.debug.open
	if a.debug.open {
		a.window.AIPanelOpen = false
		if a.window.AIPanelWidth == 0 {
			a.window.AIPanelWidth = settings.DefaultLayout.AIPanelWidth
		}
		a.loadDebugConfigs()
	}
	a.invalidate()
}

func (a *app) resetDebugWorkspace() {
	a.stopDebug()
	a.debug.configs = nil
	a.debug.selected = 0
	a.debug.status, a.debug.err, a.debug.breakpointErr = "", "", ""
	a.debug.errors = nil
}

func (a *app) loadDebugConfigs() {
	p := &a.debug
	if a.root == "" || remote.Is(a.root) || a.conn != nil {
		p.configs = nil
		p.err = "Debugger requires a local workspace"
		a.showDebugError(p.err)
		return
	}
	configs, err := debugger.Load(a.root)
	if os.IsNotExist(err) {
		err = debugger.CreateConfig(a.root)
		if os.IsExist(err) {
			err = nil
		}
		if err == nil {
			configs, err = debugger.Load(a.root)
		}
	}
	if err != nil {
		p.configs = nil
		p.err = err.Error()
		a.showDebugError(p.err)
		return
	}
	p.configs = configs
	if p.selected >= len(configs) {
		p.selected = 0
	}
	p.err = ""
}

// debugSync replaces every known source, including sources removed since the last sync.
// It is called by only one goroutine per session, including during Start.
func debugSync(ctx context.Context, client *debugger.Client, snapshot BreakpointSnapshot, known map[string]bool) error {
	paths := make(map[string][]map[string]int)
	for path := range known {
		paths[path] = []map[string]int{}
	}
	for _, bp := range snapshot.Breakpoints {
		if _, ok := paths[bp.Path]; !ok {
			paths[bp.Path] = []map[string]int{}
		}
		if !snapshot.Disabled && bp.Enabled {
			paths[bp.Path] = append(paths[bp.Path], map[string]int{"line": bp.Line})
		}
	}
	for path, lines := range paths {
		// Remember attempted paths even on failure: the adapter may have applied them.
		known[path] = true
		if err := client.SetBreakpoints(ctx, path, lines, nil); err != nil {
			return err
		}
	}
	for path, lines := range paths {
		if len(lines) == 0 {
			delete(known, path)
		}
	}
	return nil
}

func (a *app) queueDebugBreakpoints(s *debugSession) {
	if a.debug.session != s {
		return
	}
	snapshot := a.Breakpoints()
	select {
	case s.updates <- snapshot:
	default:
		select {
		case <-s.updates:
		default:
		}
		select {
		case s.updates <- snapshot:
		default:
		}
	}
}

func (a *app) startDebug() {
	p := &a.debug
	if p.session != nil || len(p.configs) == 0 || p.selected >= len(p.configs) {
		return
	}
	config := p.configs[p.selected]
	points := a.Breakpoints()
	ctx, cancel := context.WithCancel(context.Background())
	s := &debugSession{cancel: cancel, updates: make(chan BreakpointSnapshot, 1), root: a.root}
	p.executionPath, p.executionLine = "", 0
	p.session, p.starting, p.stopped, p.thread = s, true, false, 0
	p.frames, p.variables, p.err, p.status = nil, nil, "", "Connecting…"
	// The API's hook may run on any goroutine; read the latest snapshot on the UI thread.
	a.SetBreakpointChangeHook(func(BreakpointSnapshot) { a.post(func() { a.queueDebugBreakpoints(s) }) })
	go func() {
		startCtx, startCancel := context.WithTimeout(ctx, 20*time.Second)
		defer startCancel()
		var client *debugger.Client
		var err error
		if config.Address != "" {
			client, err = debugger.Dial(startCtx, config)
		} else {
			client, err = debugger.StartLocal(ctx, config, s.root)
		}
		if err != nil {
			a.post(func() { a.debugStartFailed(s, err) })
			return
		}
		defer func() {
			if ctx.Err() != nil && client.Err() == nil {
				disconnectCtx, disconnectCancel := context.WithTimeout(context.Background(), 3*time.Second)
				_ = client.Request(disconnectCtx, "disconnect", map[string]any{}, nil)
				disconnectCancel()
			}
			_ = client.Close()
		}()
		a.post(func() {
			if a.debug.session == s {
				s.client = client
			}
		})
		go a.debugEvents(s, client)
		known := make(map[string]bool)
		init := map[string]any{"clientID": "tea", "clientName": "Tea", "adapterID": config.Adapter, "linesStartAt1": true, "columnsStartAt1": true, "pathFormat": "path"}
		if config.Adapter == "" {
			init["adapterID"] = "tea"
		}
		_, err = client.Start(startCtx, config, init, func(ctx context.Context, c *debugger.Client) error {
			return debugSync(ctx, c, points, known)
		})
		if err != nil {
			a.post(func() { a.debugStartFailed(s, err) })
			return
		}
		a.post(func() {
			if a.debug.session != s {
				return
			}
			if err := client.Err(); err != nil {
				a.debugStartFailed(s, err)
				return
			}
			a.debug.starting = false
			if !a.debug.stopped {
				a.debug.status = "Running"
			}
			a.queueDebugBreakpoints(s)
			a.invalidate()
		})
		for {
			select {
			case snapshot := <-s.updates:
				requestCtx, requestCancel := context.WithTimeout(ctx, 10*time.Second)
				err := debugSync(requestCtx, client, snapshot, known)
				requestCancel()
				a.post(func() {
					if a.debug.session != s {
						return
					}
					if err != nil {
						message := fmt.Sprintf("breakpoints: %v", err)
						if message != a.debug.breakpointErr {
							a.showDebugError(message)
						}
						a.debug.breakpointErr = message
					} else {
						a.debug.breakpointErr = ""
					}
					a.invalidate()
				})
			case <-ctx.Done():
				return
			case <-client.Done():
				return
			}
		}
	}()
}

func (a *app) showDebugError(message string) {
	if message == "" {
		return
	}
	for _, pending := range a.debug.errors {
		if pending == message {
			return
		}
	}
	a.debug.errors = append(a.debug.errors, message)
	a.invalidate()
}

func (a *app) debugError(s *debugSession, err error) {
	if a.debug.session == s && err != nil {
		a.debug.err = err.Error()
		a.showDebugError(a.debug.err)
	}
}

func (a *app) debugStartFailed(s *debugSession, err error) {
	if a.debug.session != s {
		return
	}
	a.stopDebug()
	a.debug.status = "Disconnected"
	a.debug.err = err.Error()
	a.showDebugError(a.debug.err)
}

func (a *app) stopDebug() {
	p := &a.debug
	p.executionPath, p.executionLine = "", 0
	s := p.session
	if s == nil {
		return
	}
	p.session = nil
	a.dropRest()
	p.starting, p.stopped, p.thread = false, false, 0
	p.resuming, p.frameSelected = false, false
	p.revision++
	p.frames, p.variables = nil, nil
	p.status = "Stopped"
	p.breakpointErr = ""
	a.SetBreakpointChangeHook(nil)
	s.cancel()
}

func (a *app) debugEvents(s *debugSession, client *debugger.Client) {
	for event := range client.Events() {
		event := event
		a.post(func() {
			if a.debug.session != s {
				return
			}
			switch event.Name {
			case "stopped":
				a.dropRest()
				a.debug.resuming, a.debug.frameSelected = false, false
				var body struct {
					Thread int    `json:"threadId"`
					Reason string `json:"reason"`
				}
				if err := json.Unmarshal(event.Body, &body); err != nil {
					a.debugError(s, err)
					return
				}
				a.debug.executionPath, a.debug.executionLine = "", 0
				a.debug.stopped = true
				a.debug.thread = body.Thread
				a.debug.status = "Stopped: " + body.Reason
				a.debug.revision++
				a.debug.frames, a.debug.variables = nil, nil
				a.debugLoadStack(s, client, body.Thread, a.debug.revision)
			case "continued":
				a.dropRest()
				a.debug.resuming, a.debug.frameSelected = false, false
				a.debug.executionPath, a.debug.executionLine = "", 0
				a.debug.stopped = false
				a.debug.status = "Running"
				a.debug.revision++
				a.debug.frames, a.debug.variables = nil, nil
			case "terminated", "exited":
				a.stopDebug()
				a.debug.status = "Terminated"
			}
			a.invalidate()
		})
	}
	err := client.Err()
	a.post(func() {
		if a.debug.session != s || a.debug.starting {
			return
		}
		a.stopDebug()
		a.debug.status = "Disconnected"
		if err != nil {
			a.debug.err = err.Error()
			a.showDebugError(a.debug.err)
		}
		a.invalidate()
	})
}

func (a *app) debugLoadStack(s *debugSession, client *debugger.Client, thread, revision int) {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if thread == 0 {
			var result struct {
				Threads []struct {
					ID int `json:"id"`
				} `json:"threads"`
			}
			if err := client.Threads(ctx, &result); err != nil {
				a.post(func() {
					if a.debug.revision == revision && a.debug.stopped {
						a.debugError(s, err)
					}
				})
				return
			}
			if len(result.Threads) == 0 {
				a.post(func() {
					if a.debug.revision == revision && a.debug.stopped {
						a.debugError(s, fmt.Errorf("adapter returned no threads"))
					}
				})
				return
			}
			thread = result.Threads[0].ID
		}
		var result struct {
			Frames []debugFrame `json:"stackFrames"`
		}
		err := client.StackTrace(ctx, thread, &result)
		a.post(func() {
			if a.debug.session != s || a.debug.revision != revision || !a.debug.stopped {
				return
			}
			if err != nil {
				a.debugError(s, err)
				return
			}
			a.debug.thread, a.debug.frames = thread, result.Frames
			if len(result.Frames) != 0 {
				frame := result.Frames[0]
				if frame.Source.Path != "" && frame.Line > 0 {
					a.debug.executionPath = debugSourcePath(s.root, frame.Source.Path)
					a.debug.executionLine = frame.Line
				}
				a.debugSelectFrame(s, client, frame, frame.Source.Path != "" && frame.Line > 0)
			}
			a.invalidate()
		})
	}()
}

func (a *app) debugSelectFrame(s *debugSession, client *debugger.Client, frame debugFrame, navigate bool) {
	a.dropRest()
	a.debug.frameID, a.debug.frameSelected = frame.ID, true
	if navigate {
		a.debugNavigate(s, frame.Source.Path, frame.Line, frame.Column)
	}
	a.debug.revision++
	revision := a.debug.revision
	a.debug.variables = nil
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var result struct {
			Scopes []struct {
				Name      string `json:"name"`
				Reference int    `json:"variablesReference"`
			} `json:"scopes"`
		}
		err := client.Scopes(ctx, frame.ID, &result)
		a.post(func() {
			if a.debug.session != s || a.debug.revision != revision || !a.debug.stopped {
				return
			}
			if err != nil {
				a.debugError(s, err)
				return
			}
			for _, scope := range result.Scopes {
				a.debug.variables = append(a.debug.variables, &debugVariable{Name: scope.Name, Reference: scope.Reference})
			}
			a.invalidate()
		})
	}()
}

func (a *app) debugToggleVariable(s *debugSession, node *debugVariable) {
	node.open = !node.open
	if !node.open || node.loaded || node.loading || node.Reference == 0 || s.client == nil {
		return
	}
	node.loading = true
	client, reference, revision := s.client, node.Reference, a.debug.revision
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var result struct {
			Variables []debugVariable `json:"variables"`
		}
		err := client.Variables(ctx, reference, &result)
		a.post(func() {
			if a.debug.session != s || a.debug.revision != revision || !a.debug.stopped {
				return
			}
			node.loading = false
			if err != nil {
				a.debugError(s, err)
				return
			}
			node.loaded = true
			for i := range result.Variables {
				node.children = append(node.children, &result.Variables[i])
			}
			a.invalidate()
		})
	}()
}

func debugSourcePath(root, path string) string {
	if path == "" {
		return ""
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(root, path)
	}
	return filepath.Clean(path)
}

func debugSamePath(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	a, b = filepath.Clean(a), filepath.Clean(b)
	return a == b || runtime.GOOS == "windows" && strings.EqualFold(a, b)
}

func (a *app) debugNavigate(s *debugSession, path string, line, column int) {
	if path == "" || line < 1 {
		a.debug.err = "Source location unavailable"
		a.showDebugError(a.debug.err)
		return
	}
	path = debugSourcePath(s.root, path)
	a.openText(func() { a.openFile(path, true) })
	if d := a.activeEditor(); d != nil && debugSamePath(d.path, path) {
		a.goToLine(line, max(column, 1))
	}
}

func (a *app) debugControl(command string) {
	p := &a.debug
	s := p.session
	if s == nil || s.client == nil || p.starting {
		return
	}
	client, thread := s.client, p.thread
	if command != "pause" {
		a.dropRest()
		p.resuming = true
	}
	p.err = ""
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if thread == 0 {
			var result struct {
				Threads []struct {
					ID int `json:"id"`
				} `json:"threads"`
			}
			if err := client.Threads(ctx, &result); err != nil {
				a.post(func() {
					if a.debug.session == s {
						a.debug.resuming = false
					}
					a.debugError(s, err)
				})
				return
			}
			if len(result.Threads) == 0 {
				a.post(func() {
					if a.debug.session == s {
						a.debug.resuming = false
					}
					a.debugError(s, fmt.Errorf("adapter returned no threads"))
				})
				return
			}
			thread = result.Threads[0].ID
		}
		if err := client.Control(ctx, command, thread, nil); err != nil {
			a.post(func() {
				if a.debug.session == s {
					a.debug.resuming = false
				}
				a.debugError(s, err)
			})
		}
	}()
}

func (a *app) debugErrorView(c *ui.Context) {
	if len(a.debug.errors) == 0 {
		return
	}
	message := a.debug.errors[0]
	closed := false
	closeDialog := func() {
		if closed {
			return
		}
		closed = true
		a.debug.errors = a.debug.errors[1:]
		a.invalidate()
	}
	ui.Overlay(c, func() {
		back := a.dialogBack(c).Justify(ui.Center)
		back.Children(func() {
			box := a.floating(c, ui.Column(c).Width(480).MaxWidthPercent(92).Padding(16).Gap(10).Radius(10), true).
				Role(ui.RoleDialog).Label("Debugger error")
			box.Children(func() {
				ui.Row(c).AlignItems(ui.Center).Children(func() {
					ui.Text(c, "Debugger error").FontSize(13).FontWeight(600).TextColor(a.pal.text).Grow(1)
					if a.iconButton(c.Key("debug-error-copy"), iconCopy, "Copy error message", false).Clicked() {
						a.services.WriteClipboard(message)
					}
					if a.iconButton(c.Key("debug-error-close"), iconX, "Close", false).Clicked() {
						closeDialog()
					}
				})
				ui.Scroll(c.Key("debug-error-message")).MaxHeight(300).FillWidth().Children(func() {
					ui.Text(c, message).FontSize(12.5).TextColor(a.pal.danger).ClipX()
				})
			})
			if back.OverlayShortcut(0, ui.KeyEscape) {
				closeDialog()
			}
		})
	})
}
