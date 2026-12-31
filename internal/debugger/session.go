package debugger

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
)

// Capabilities is the adapter's initialize response body.
type Capabilities struct {
	SupportsConfigurationDoneRequest bool            `json:"supportsConfigurationDoneRequest"`
	Raw                              json.RawMessage `json:"-"`
}

// UnmarshalJSON retains all adapter capabilities, including extensions.
func (c *Capabilities) UnmarshalJSON(data []byte) error {
	type fields Capabilities
	var value fields
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	*c = Capabilities(value)
	c.Raw = append(json.RawMessage(nil), data...)
	return nil
}

// Start performs initialize, launch/attach, configuration and configurationDone.
// configure runs after the initialized event and can send breakpoint requests.
// Launch is awaited only after configurationDone: adapters may delay its response
// until then. initialize arguments may contain additional client capabilities;
// nil supplies basic defaults. Start must be called only once per connection.
// On failure Start closes the connection. configure must honor its context.
func (c *Client) Start(ctx context.Context, config Config, initialize map[string]any, configure func(context.Context, *Client) error) (caps Capabilities, err error) {
	c.mu.Lock()
	if c.started {
		c.mu.Unlock()
		return caps, errors.New("dap session already started")
	}
	c.started = true
	c.mu.Unlock()
	defer func() {
		if err != nil {
			_ = c.Close()
		}
	}()
	if err = config.Validate(); err != nil {
		return caps, err
	}
	if initialize == nil {
		adapterID := config.Adapter
		if adapterID == "" {
			adapterID = "tea"
		}
		initialize = map[string]any{"clientID": "tea", "clientName": "Tea", "adapterID": adapterID, "linesStartAt1": true, "columnsStartAt1": true, "pathFormat": "path"}
	}
	if err = c.Request(ctx, "initialize", initialize, &caps); err != nil {
		return caps, err
	}
	launchCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	launch := make(chan error, 1)
	go func() { launch <- c.Request(launchCtx, config.Request, config.Arguments, nil) }()
	var launchDone bool
	select {
	case <-c.initialized:
	case err = <-launch:
		launchDone = true
		if err != nil {
			return caps, err
		}
	case <-ctx.Done():
		return caps, ctx.Err()
	case <-c.done:
		return caps, c.Err()
	}
	if launchDone {
		select {
		case <-c.initialized:
		case <-ctx.Done():
			return caps, ctx.Err()
		case <-c.done:
			return caps, c.Err()
		}
	}
	// Watch the launch response while configuration requests are outstanding.
	var launchResult <-chan error = launch
	if launchDone {
		launchResult = nil
	}
	configuration := make(chan error, 1)
	go func() {
		if configure != nil {
			if e := configure(launchCtx, c); e != nil {
				configuration <- e
				return
			}
		}
		if caps.SupportsConfigurationDoneRequest {
			configuration <- c.Request(launchCtx, "configurationDone", map[string]any{}, nil)
		} else {
			configuration <- nil
		}
	}()
	for {
		select {
		case e := <-launchResult:
			launchResult = nil
			if e != nil {
				return caps, e
			}
		case e := <-configuration:
			if e != nil {
				return caps, e
			}
			if launchResult == nil {
				return caps, nil
			}
			select {
			case e := <-launchResult:
				return caps, e
			case <-ctx.Done():
				return caps, ctx.Err()
			case <-c.done:
				return caps, c.Err()
			}
		case <-ctx.Done():
			return caps, ctx.Err()
		case <-c.done:
			return caps, c.Err()
		}
	}
}

// SetBreakpoints replaces all source breakpoints for path. Breakpoints and the
// result use DAP JSON structures, preserving adapter-specific fields.
func (c *Client) SetBreakpoints(ctx context.Context, path string, breakpoints any, out any) error {
	if path == "" {
		return errors.New("breakpoint path is empty")
	}
	return c.Request(ctx, "setBreakpoints", map[string]any{"source": map[string]any{"path": path}, "breakpoints": breakpoints}, out)
}

// Control sends continue, pause, next, stepIn, stepOut or stepBack for a thread.
// Additional DAP arguments, such as singleThread, can be sent with Request.
func (c *Client) Control(ctx context.Context, command string, threadID int, out any) error {
	switch command {
	case "continue", "pause", "next", "stepIn", "stepOut", "stepBack":
	default:
		return fmt.Errorf("unsupported control command %q", command)
	}
	return c.Request(ctx, command, map[string]any{"threadId": threadID}, out)
}

// Threads fetches the DAP threads response body.
func (c *Client) Threads(ctx context.Context, out any) error {
	return c.Request(ctx, "threads", nil, out)
}

// StackTrace fetches a thread's stack frames. Use Request for pagination.
func (c *Client) StackTrace(ctx context.Context, threadID int, out any) error {
	return c.Request(ctx, "stackTrace", map[string]any{"threadId": threadID}, out)
}

// Scopes fetches the scopes for a stack frame.
func (c *Client) Scopes(ctx context.Context, frameID int, out any) error {
	return c.Request(ctx, "scopes", map[string]any{"frameId": frameID}, out)
}

// Variables fetches children of a DAP variablesReference. Use Request for pagination.
func (c *Client) Variables(ctx context.Context, reference int, out any) error {
	return c.Request(ctx, "variables", map[string]any{"variablesReference": reference}, out)
}

// RawBody is a convenient destination for Request and the helper methods.
type RawBody = json.RawMessage
