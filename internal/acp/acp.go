// Package acp implements an Agent Client Protocol client over stdio.
package acp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	sdk "github.com/coder/acp-go-sdk"

	"tea/internal/remote"
)

// Content is a piece of a message.
type Content struct {
	Type        string `json:"type"`
	Text        string `json:"text,omitempty"`
	Data        string `json:"data,omitempty"`
	MimeType    string `json:"mimeType,omitempty"`
	URI         string `json:"uri,omitempty"`
	Name        string `json:"name,omitempty"`
	Title       string `json:"title,omitempty"`
	Description string `json:"description,omitempty"`
	Size        *int64 `json:"size,omitempty"`
	Resource    any    `json:"resource,omitempty"`
	Annotations any    `json:"annotations,omitempty"`
	Meta        any    `json:"_meta,omitempty"`
}

// Message is one turn of a conversation.
type Message struct {
	Role    string    `json:"role"`
	Content []Content `json:"content"`
}

// ClientCapabilities describes what the client supports.
type ClientCapabilities struct{}

// ClientInfo describes the client.
type ClientInfo struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

// ServerInfo describes the server.
type ServerInfo struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

// InitializeResult is the response to initialize.
type InitializeResult struct {
	ProtocolVersion    int               `json:"protocolVersion"`
	ServerCapabilities map[string]any    `json:"agentCapabilities"`
	ServerInfo         ServerInfo        `json:"agentInfo"`
	AuthMethods        []json.RawMessage `json:"authMethods"`
}

// SessionInfo is returned by session/new and session/load.
type SessionInfo struct {
	SessionID     string                    `json:"sessionId"`
	Model         string                    `json:"model,omitempty"`
	ConfigOptions []sdk.SessionConfigOption `json:"configOptions,omitempty"`
	Modes         *sdk.SessionModeState     `json:"modes,omitempty"`
}

// Handlers handles agent notifications and errors. OnUpdate and OnMessage run
// in wire order; they must not block or call synchronous Client methods.
// OnUpdated signals successful Prompt completion. Other callbacks may run concurrently.
type Handlers struct {
	OnMessage func(sessionID string, msg Message)
	OnUpdated func(sessionID string)
	OnUpdate  func(sessionID string, update json.RawMessage)
	OnError   func(id int, code int, message string)
	OnLog     func(level, msg string)
	// OnPermission waits for a user choice and must return when ctx is cancelled.
	OnPermission func(ctx context.Context, request sdk.RequestPermissionRequest) sdk.PermissionOptionId
}

// Client communicates with an ACP subprocess over stdio.
type Client struct {
	cmd                      *exec.Cmd
	stdin                    io.WriteCloser
	conn                     *sdk.ClientSideConnection
	handlers                 Handlers
	mu                       sync.Mutex
	promptCapabilities       sdk.PromptCapabilities
	loadSessionSupported     bool
	listSessionsSupported    bool
	archiveSessionsSupported bool
	deleteSessionSupported   bool
	sessions                 map[string]*sessionState
	permissionTurns          map[string]chan struct{}
	deletedSessions          map[string]bool
	closeOnce                sync.Once
	closed                   chan struct{}
	closeErr                 error
}

func newClient(input io.WriteCloser, output io.Reader, handlers Handlers) *Client {
	c := &Client{stdin: input, handlers: handlers, closed: make(chan struct{})}
	c.conn = sdk.NewClientSideConnection(c, input, newUpdateReader(output))
	return c
}

// Start starts an ACP subprocess and reads its stdout.
func Start(command string, args []string, cwd string, handlers Handlers) (*Client, error) {
	return StartWithEnv(command, args, cwd, nil, handlers)
}

// StartWithEnv starts an ACP subprocess with overrides applied to its inherited environment.
// Invalid environment names, values, or duplicate Windows names return an error.
func StartWithEnv(command string, args []string, cwd string, env map[string]string, handlers Handlers) (*Client, error) {
	if command == "" {
		return nil, errors.New("acp: empty command")
	}
	if err := validateEnv(env, runtime.GOOS == "windows"); err != nil {
		return nil, err
	}
	cmd := exec.Command(command, args...)
	remote.HideWindow(cmd)
	cmd.Dir = cwd
	if len(env) > 0 {
		cmd.Env = cmd.Environ()
		for key, value := range env {
			cmd.Env = append(cmd.Env, key+"="+value)
		}
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("acp: stdin: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, fmt.Errorf("acp: stdout: %w", err)
	}
	if err = cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		return nil, fmt.Errorf("acp: start: %w", err)
	}
	c := newClient(stdin, stdout, handlers)
	c.cmd = cmd
	go func() { <-c.conn.Done(); _ = cmd.Wait() }()
	return c, nil
}

func validateEnv(env map[string]string, windows bool) error {
	seen := make(map[string]struct{}, len(env))
	for key, value := range env {
		if key == "" || strings.ContainsAny(key, "=\x00") || strings.ContainsRune(value, '\x00') {
			return errors.New("acp: invalid environment entry")
		}
		if windows {
			key = strings.ToLower(key)
			if _, ok := seen[key]; ok {
				return errors.New("acp: duplicate environment name")
			}
			seen[key] = struct{}{}
		}
	}
	return nil
}

// Initialize negotiates protocol capabilities.
func (c *Client) Initialize(ctx context.Context) (InitializeResult, error) {
	var result InitializeResult
	if err := ctx.Err(); err != nil {
		return result, fmt.Errorf("acp: initialize: %w", err)
	}
	resp, err := c.conn.Initialize(ctx, sdk.InitializeRequest{ProtocolVersion: 1, ClientInfo: &sdk.Implementation{Name: "Tea", Version: "0.1.1"}, ClientCapabilities: sdk.ClientCapabilities{Session: &sdk.ClientSessionCapabilities{ConfigOptions: &sdk.SessionConfigOptionsCapabilities{Boolean: &sdk.BooleanConfigOptionCapabilities{}}}}})
	if err != nil {
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		return result, fmt.Errorf("acp: initialize: %w", err)
	}
	result.ProtocolVersion = int(resp.ProtocolVersion)
	if resp.AgentInfo != nil {
		result.ServerInfo = ServerInfo{Name: resp.AgentInfo.Name, Version: resp.AgentInfo.Version}
	}
	data, err := json.Marshal(resp.AgentCapabilities)
	if err != nil {
		return result, err
	}
	if err = json.Unmarshal(data, &result.ServerCapabilities); err != nil {
		return result, err
	}
	for _, method := range resp.AuthMethods {
		data, err = json.Marshal(method)
		if err != nil {
			return result, err
		}
		result.AuthMethods = append(result.AuthMethods, data)
	}
	if result.ProtocolVersion != 1 {
		_ = c.Close()
		return result, fmt.Errorf("acp: unsupported protocol version %d", result.ProtocolVersion)
	}
	c.mu.Lock()
	c.promptCapabilities = resp.AgentCapabilities.PromptCapabilities
	c.loadSessionSupported = resp.AgentCapabilities.LoadSession
	c.listSessionsSupported = resp.AgentCapabilities.SessionCapabilities.List != nil
	c.archiveSessionsSupported = resp.AgentCapabilities.SessionCapabilities.Archive != nil
	c.deleteSessionSupported = resp.AgentCapabilities.SessionCapabilities.Delete != nil
	c.mu.Unlock()
	return result, nil
}

// NewSession creates a session in cwd.
func (c *Client) NewSession(ctx context.Context, cwd string, model string) (SessionInfo, error) {
	if !filepath.IsAbs(cwd) {
		return SessionInfo{}, errors.New("acp: session cwd must be absolute")
	}
	if model != "" {
		return SessionInfo{}, errors.New("acp: model selection is not supported")
	}
	if err := ctx.Err(); err != nil {
		return SessionInfo{}, fmt.Errorf("acp: session/new: %w", err)
	}
	resp, err := c.conn.NewSession(ctx, sdk.NewSessionRequest{Cwd: cwd, McpServers: []sdk.McpServer{}})
	if err != nil {
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		return SessionInfo{}, fmt.Errorf("acp: session/new: %w", err)
	}
	return c.applySessionInfo(string(resp.SessionId), resp.ConfigOptions, resp.Modes, 0, 0), nil
}

// LoadSession loads an existing session in cwd. The agent must advertise session/load.
func (c *Client) LoadSession(ctx context.Context, cwd, sessionID string) (SessionInfo, error) {
	if !filepath.IsAbs(cwd) {
		return SessionInfo{}, errors.New("acp: session cwd must be absolute")
	}
	if err := ctx.Err(); err != nil {
		return SessionInfo{}, fmt.Errorf("acp: session/load: %w", err)
	}
	c.mu.Lock()
	supported := c.loadSessionSupported
	var configVersion, modeVersion uint64
	if state := c.sessions[sessionID]; state != nil {
		configVersion, modeVersion = state.configVersion, state.modeVersion
	}
	c.mu.Unlock()
	if !supported {
		return SessionInfo{}, errors.New("acp: session/load is not supported")
	}
	resp, err := c.conn.LoadSession(ctx, sdk.LoadSessionRequest{Cwd: cwd, SessionId: sdk.SessionId(sessionID), McpServers: []sdk.McpServer{}})
	if err != nil {
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		return SessionInfo{}, fmt.Errorf("acp: session/load: %w", err)
	}
	return c.applySessionInfo(sessionID, resp.ConfigOptions, resp.Modes, configVersion, modeVersion), nil
}

func (c *Client) applySessionInfo(sessionID string, options []sdk.SessionConfigOption, modes *sdk.SessionModeState, configVersion, modeVersion uint64) SessionInfo {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.deletedSessions, sessionID)
	state := c.sessionLocked(sessionID)
	if state.configVersion == configVersion {
		state.info.ConfigOptions = cloneConfigOptions(options)
	}
	if state.modeVersion == modeVersion {
		state.info.Modes = cloneModes(modes)
	} else if modes != nil {
		current := state.info.Modes.CurrentModeId
		state.info.Modes = cloneModes(modes)
		state.info.Modes.CurrentModeId = current
	}
	return cloneSessionInfo(state.info)
}

// Prompt sends a single user message. Use PromptBlocks to receive the stop reason.
func (c *Client) Prompt(ctx context.Context, sessionID string, messages []Message) error {
	if len(messages) != 1 || messages[0].Role != "user" {
		return errors.New("acp: prompt requires exactly one user message")
	}
	_, err := c.PromptBlocks(ctx, sessionID, messages[0].Content)
	if err == nil && c.handlers.OnUpdated != nil {
		c.handlers.OnUpdated(sessionID)
	}
	return err
}

// PromptResult describes why an agent stopped a prompt turn.
type PromptResult struct {
	StopReason string `json:"stopReason"`
}

// PromptBlocks sends content blocks and waits for the agent's final response.
// Context cancellation stops waiting and asks the agent to cancel the turn.
func (c *Client) PromptBlocks(ctx context.Context, sessionID string, prompt []Content) (PromptResult, error) {
	if prompt == nil {
		return PromptResult{}, errors.New("acp: prompt must be an array")
	}
	c.mu.Lock()
	caps := c.promptCapabilities
	c.mu.Unlock()
	blocks := make([]sdk.ContentBlock, 0, len(prompt))
	for _, block := range prompt {
		switch block.Type {
		case "text", "resource_link":
		case "image":
			if !caps.Image {
				return PromptResult{}, errors.New("acp: agent does not support image prompt content")
			}
		case "audio":
			if !caps.Audio {
				return PromptResult{}, errors.New("acp: agent does not support audio prompt content")
			}
		case "resource":
			if !caps.EmbeddedContext {
				return PromptResult{}, errors.New("acp: agent does not support resource prompt content")
			}
		default:
			return PromptResult{}, fmt.Errorf("acp: unsupported prompt content type %q", block.Type)
		}
		data, err := json.Marshal(block)
		if err != nil {
			return PromptResult{}, err
		}
		var converted sdk.ContentBlock
		if err = json.Unmarshal(data, &converted); err != nil {
			return PromptResult{}, fmt.Errorf("acp: prompt content: %w", err)
		}
		blocks = append(blocks, converted)
	}
	if err := ctx.Err(); err != nil {
		return PromptResult{}, fmt.Errorf("acp: session/prompt: %w", err)
	}
	resp, err := c.conn.Prompt(ctx, sdk.PromptRequest{SessionId: sdk.SessionId(sessionID), Prompt: blocks})
	if err != nil {
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		return PromptResult{}, fmt.Errorf("acp: session/prompt: %w", err)
	}
	result := PromptResult{StopReason: string(resp.StopReason)}
	if result.StopReason == "" {
		return result, errors.New("acp: prompt response missing stopReason")
	}
	return result, nil
}

// BeginPermissionTurn binds permission requests to the current prompt turn.
func (c *Client) BeginPermissionTurn(sessionID string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.deletedSessions[sessionID] {
		return
	}
	if c.permissionTurns == nil {
		c.permissionTurns = make(map[string]chan struct{})
	}
	if previous := c.permissionTurns[sessionID]; previous != nil {
		close(previous)
	}
	c.permissionTurns[sessionID] = make(chan struct{})
}

// CancelPermissions invalidates pending permissions and rejects new ones until the next turn.
func (c *Client) CancelPermissions(sessionID string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.permissionTurns == nil {
		c.permissionTurns = make(map[string]chan struct{})
	}
	if turn, ok := c.permissionTurns[sessionID]; ok {
		if turn != nil {
			close(turn)
		}
	}
	c.permissionTurns[sessionID] = nil
}

// Cancel sends a cancellation notification.
func (c *Client) Cancel(ctx context.Context, sessionID string) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("acp: cancel: %w", err)
	}
	if err := c.conn.Cancel(ctx, sdk.CancelNotification{SessionId: sdk.SessionId(sessionID)}); err != nil {
		return fmt.Errorf("acp: cancel: %w", err)
	}
	return nil
}

// Close stops the subprocess. It is safe to call more than once.
func (c *Client) Close() error {
	c.closeOnce.Do(func() {
		close(c.closed)
		if c.cmd != nil && c.cmd.Process != nil {
			if err := c.cmd.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
				c.closeErr = fmt.Errorf("acp: stop: %w", err)
			}
		}
		_ = c.stdin.Close()
	})
	return c.closeErr
}

func (c *Client) SessionUpdate(_ context.Context, params sdk.SessionNotification) error {
	data, err := json.Marshal(params.Update)
	if err != nil {
		return err
	}
	if chunk := params.Update.AgentMessageChunk; chunk != nil && chunk.Content.Text != nil && strings.HasPrefix(chunk.Content.Text.Text, updateEnvelopePrefix) {
		data = json.RawMessage(strings.TrimPrefix(chunk.Content.Text.Text, updateEnvelopePrefix))
		params.Update = sdk.SessionUpdate{}
		// Unknown or malformed variants still reach OnUpdate unchanged.
		if json.Unmarshal(data, &params.Update) != nil {
			params.Update = sdk.SessionUpdate{}
		}
	}
	sid := string(params.SessionId)
	c.mu.Lock()
	if update := params.Update.ConfigOptionUpdate; update != nil {
		state := c.sessionLocked(sid)
		state.info.ConfigOptions = cloneConfigOptions(update.ConfigOptions)
		state.configVersion++
	}
	if update := params.Update.CurrentModeUpdate; update != nil {
		state := c.sessionLocked(sid)
		if state.info.Modes == nil {
			state.info.Modes = &sdk.SessionModeState{}
		}
		state.info.Modes.CurrentModeId = update.CurrentModeId
		state.modeVersion++
	}
	c.mu.Unlock()
	if c.handlers.OnUpdate != nil {
		c.handlers.OnUpdate(sid, data)
	}
	if chunk := params.Update.AgentMessageChunk; chunk != nil && c.handlers.OnMessage != nil {
		data, err = json.Marshal(chunk.Content)
		if err != nil {
			return err
		}
		var content Content
		if err = json.Unmarshal(data, &content); err != nil {
			return err
		}
		c.handlers.OnMessage(sid, Message{Role: "assistant", Content: []Content{content}})
	}
	return nil
}

func (c *Client) RequestPermission(ctx context.Context, req sdk.RequestPermissionRequest) (sdk.RequestPermissionResponse, error) {
	cancelled := sdk.RequestPermissionResponse{Outcome: sdk.RequestPermissionOutcome{Cancelled: &sdk.RequestPermissionOutcomeCancelled{}}}
	if ctx.Err() != nil || c.handlers.OnPermission == nil {
		return cancelled, nil
	}
	validOption := false
	for _, option := range req.Options {
		if option.OptionId != "" {
			validOption = true
			break
		}
	}
	if !validOption {
		return cancelled, nil
	}
	c.mu.Lock()
	sessionID := string(req.SessionId)
	turn, tracked := c.permissionTurns[sessionID]
	if c.deletedSessions[sessionID] || (tracked && turn == nil) {
		c.mu.Unlock()
		return cancelled, nil
	}
	if !tracked {
		if c.permissionTurns == nil {
			c.permissionTurns = make(map[string]chan struct{})
		}
		turn = make(chan struct{})
		c.permissionTurns[sessionID] = turn
	}
	c.mu.Unlock()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	result := make(chan sdk.PermissionOptionId, 1)
	go func() {
		defer func() {
			if recover() != nil {
				result <- ""
			}
		}()
		result <- c.handlers.OnPermission(ctx, req)
	}()
	select {
	case <-ctx.Done():
		return cancelled, nil
	case <-turn:
		return cancelled, nil
	case <-c.conn.Done():
		return cancelled, nil
	case <-c.closed:
		return cancelled, nil
	case id := <-result:
		if ctx.Err() != nil {
			return cancelled, nil
		}
		select {
		case <-turn:
			return cancelled, nil
		case <-c.conn.Done():
			return cancelled, nil
		case <-c.closed:
			return cancelled, nil
		default:
		}
		for _, option := range req.Options {
			if id != "" && option.OptionId == id {
				return sdk.RequestPermissionResponse{Outcome: sdk.RequestPermissionOutcome{Selected: &sdk.RequestPermissionOutcomeSelected{OptionId: id}}}, nil
			}
		}
		return cancelled, nil
	}
}

func (*Client) CompleteElicitation(context.Context, sdk.CompleteElicitationNotification) error {
	return sdk.NewMethodNotFound("elicitation/complete")
}
func (*Client) CreateElicitation(context.Context, sdk.CreateElicitationRequest) (sdk.CreateElicitationResponse, error) {
	return sdk.CreateElicitationResponse{}, sdk.NewMethodNotFound("elicitation/create")
}
func (*Client) ReadTextFile(context.Context, sdk.ReadTextFileRequest) (sdk.ReadTextFileResponse, error) {
	return sdk.ReadTextFileResponse{}, sdk.NewMethodNotFound("fs/read_text_file")
}
func (*Client) WriteTextFile(context.Context, sdk.WriteTextFileRequest) (sdk.WriteTextFileResponse, error) {
	return sdk.WriteTextFileResponse{}, sdk.NewMethodNotFound("fs/write_text_file")
}
func (*Client) CreateTerminal(context.Context, sdk.CreateTerminalRequest) (sdk.CreateTerminalResponse, error) {
	return sdk.CreateTerminalResponse{}, sdk.NewMethodNotFound("terminal/create")
}
func (*Client) KillTerminal(context.Context, sdk.KillTerminalRequest) (sdk.KillTerminalResponse, error) {
	return sdk.KillTerminalResponse{}, sdk.NewMethodNotFound("terminal/kill")
}
func (*Client) TerminalOutput(context.Context, sdk.TerminalOutputRequest) (sdk.TerminalOutputResponse, error) {
	return sdk.TerminalOutputResponse{}, sdk.NewMethodNotFound("terminal/output")
}
func (*Client) ReleaseTerminal(context.Context, sdk.ReleaseTerminalRequest) (sdk.ReleaseTerminalResponse, error) {
	return sdk.ReleaseTerminalResponse{}, sdk.NewMethodNotFound("terminal/release")
}
func (*Client) WaitForTerminalExit(context.Context, sdk.WaitForTerminalExitRequest) (sdk.WaitForTerminalExitResponse, error) {
	return sdk.WaitForTerminalExitResponse{}, sdk.NewMethodNotFound("terminal/wait_for_exit")
}
