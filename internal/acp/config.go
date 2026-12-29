package acp

import (
	"context"
	"encoding/json"
	"fmt"

	sdk "github.com/coder/acp-go-sdk"
)

type sessionState struct {
	info          SessionInfo
	configVersion uint64
	modeVersion   uint64
}

func (c *Client) sessionLocked(id string) *sessionState {
	if c.sessions == nil {
		c.sessions = make(map[string]*sessionState)
	}
	if c.sessions[id] == nil {
		c.sessions[id] = &sessionState{info: SessionInfo{SessionID: id}}
	}
	return c.sessions[id]
}

// cloneSessionInfo prevents callers and callbacks from mutating shared state.
func cloneSessionInfo(info SessionInfo) SessionInfo {
	data, _ := json.Marshal(info)
	var copy SessionInfo
	_ = json.Unmarshal(data, &copy)
	return copy
}

func cloneConfigOptions(options []sdk.SessionConfigOption) []sdk.SessionConfigOption {
	return cloneSessionInfo(SessionInfo{ConfigOptions: options}).ConfigOptions
}

func cloneModes(modes *sdk.SessionModeState) *sdk.SessionModeState {
	return cloneSessionInfo(SessionInfo{Modes: modes}).Modes
}

// Session returns a detached snapshot. ConfigOptions includes model, thought_level,
// mode, and agent-specific options when advertised; Modes is the separate legacy
// session-mode API. Unknown sessions return false.
func (c *Client) Session(sessionID string) (SessionInfo, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	state, ok := c.sessions[sessionID]
	if !ok {
		return SessionInfo{}, false
	}
	return cloneSessionInfo(state.info), true
}

// SetConfigOption selects an advertised select option by config ID and value ID.
// The value must be advertised; the agent returns the complete replacement option list.
func (c *Client) SetConfigOption(ctx context.Context, sessionID, configID, value string) error {
	return c.setConfigOption(ctx, sessionID, configID, sdk.SetSessionConfigOptionRequest{
		ValueId: &sdk.SetSessionConfigOptionValueId{SessionId: sdk.SessionId(sessionID), ConfigId: sdk.SessionConfigId(configID), Value: sdk.SessionConfigValueId(value)},
	}, false)
}

// SetConfigOptionBoolean sets an advertised boolean option.
func (c *Client) SetConfigOptionBoolean(ctx context.Context, sessionID, configID string, value bool) error {
	return c.setConfigOption(ctx, sessionID, configID, sdk.SetSessionConfigOptionRequest{
		Boolean: &sdk.SetSessionConfigOptionBoolean{SessionId: sdk.SessionId(sessionID), ConfigId: sdk.SessionConfigId(configID), Value: value},
	}, true)
}

func selectHasValue(options sdk.SessionConfigSelectOptions, value sdk.SessionConfigValueId) bool {
	if options.Ungrouped != nil {
		for _, option := range *options.Ungrouped {
			if option.Value == value {
				return true
			}
		}
	}
	if options.Grouped != nil {
		for _, group := range *options.Grouped {
			for _, option := range group.Options {
				if option.Value == value {
					return true
				}
			}
		}
	}
	return false
}

func (c *Client) setConfigOption(ctx context.Context, sessionID, configID string, req sdk.SetSessionConfigOptionRequest, boolean bool) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("acp: session/set_config_option: %w", err)
	}
	c.mu.Lock()
	state, ok := c.sessions[sessionID]
	found := false
	if ok {
		for _, option := range state.info.ConfigOptions {
			if boolean && option.Boolean != nil && string(option.Boolean.Id) == configID {
				found = true
				break
			}
			if !boolean && option.Select != nil && string(option.Select.Id) == configID {
				found = selectHasValue(option.Select.Options, req.ValueId.Value)
				break
			}
		}
	}
	if !found {
		c.mu.Unlock()
		return fmt.Errorf("acp: config option %q or value not advertised for session %q", configID, sessionID)
	}
	version := state.configVersion
	c.mu.Unlock()
	resp, err := c.conn.SetSessionConfigOption(ctx, req)
	if err != nil {
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		return fmt.Errorf("acp: session/set_config_option: %w", err)
	}
	c.mu.Lock()
	if state.configVersion == version {
		state.info.ConfigOptions = cloneConfigOptions(resp.ConfigOptions)
		state.configVersion++
	}
	c.mu.Unlock()
	return nil
}

// SetMode changes an advertised legacy session mode, not a thought level.
// Prefer SetConfigOption for agents advertising a mode config option.
func (c *Client) SetMode(ctx context.Context, sessionID, modeID string) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("acp: session/set_mode: %w", err)
	}
	c.mu.Lock()
	state, ok := c.sessions[sessionID]
	found := false
	if ok && state.info.Modes != nil {
		for _, mode := range state.info.Modes.AvailableModes {
			if string(mode.Id) == modeID {
				found = true
				break
			}
		}
	}
	if !found {
		c.mu.Unlock()
		return fmt.Errorf("acp: mode %q not advertised for session %q", modeID, sessionID)
	}
	version := state.modeVersion
	c.mu.Unlock()
	_, err := c.conn.SetSessionMode(ctx, sdk.SetSessionModeRequest{SessionId: sdk.SessionId(sessionID), ModeId: sdk.SessionModeId(modeID)})
	if err != nil {
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		return fmt.Errorf("acp: session/set_mode: %w", err)
	}
	c.mu.Lock()
	if state.modeVersion == version {
		state.info.Modes.CurrentModeId = sdk.SessionModeId(modeID)
		state.modeVersion++
	}
	c.mu.Unlock()
	return nil
}
