package acp

import (
	"context"
	"errors"
	"fmt"

	sdk "github.com/coder/acp-go-sdk"
)

// ErrDeleteSessionUnsupported means the agent did not advertise session deletion.
var ErrDeleteSessionUnsupported = errors.New("acp: session/delete is not supported by the agent (sessionCapabilities.delete not advertised)")

// DeleteSessionRequest identifies the session to delete and carries optional metadata.
type DeleteSessionRequest = sdk.DeleteSessionRequest

// DeleteSessionResponse carries optional response metadata.
type DeleteSessionResponse = sdk.DeleteSessionResponse

// DeleteSession deletes a session when the agent advertises sessionCapabilities.delete.
// Local session state is removed and permissions are blocked only after the agent confirms success.
func (c *Client) DeleteSession(ctx context.Context, request DeleteSessionRequest) (DeleteSessionResponse, error) {
	if err := ctx.Err(); err != nil {
		return DeleteSessionResponse{}, fmt.Errorf("acp: session/delete: %w", err)
	}
	if request.SessionId == "" {
		return DeleteSessionResponse{}, errors.New("acp: session/delete requires a session ID")
	}
	c.mu.Lock()
	supported := c.deleteSessionSupported
	c.mu.Unlock()
	if !supported {
		return DeleteSessionResponse{}, ErrDeleteSessionUnsupported
	}
	response, err := c.conn.DeleteSession(ctx, request)
	if err != nil {
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		return DeleteSessionResponse{}, fmt.Errorf("acp: session/delete %q: %w", request.SessionId, err)
	}
	c.mu.Lock()
	id := string(request.SessionId)
	if c.deletedSessions == nil {
		c.deletedSessions = make(map[string]bool)
	}
	c.deletedSessions[id] = true
	delete(c.sessions, id)
	if turn := c.permissionTurns[id]; turn != nil {
		close(turn)
	}
	delete(c.permissionTurns, id)
	c.mu.Unlock()
	return response, nil
}
