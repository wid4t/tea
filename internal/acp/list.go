package acp

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"

	sdk "github.com/coder/acp-go-sdk"
)

// ListSessionsRequest specifies an optional absolute working directory, opaque
// pagination cursor, archive filter, and protocol metadata. The archive filter
// requires the agent's session archive capability.
type ListSessionsRequest = sdk.ListSessionsRequest

// ListSessionsResponse contains one page of SDK session records, protocol
// metadata, and an optional opaque cursor for the next page.
type ListSessionsResponse = sdk.ListSessionsResponse

// ListSessions fetches one page of sessions. Pass NextCursor as Cursor in the
// next request, keeping the same filters. It requires the agent's session list
// capability negotiated by Initialize.
func (c *Client) ListSessions(ctx context.Context, request ListSessionsRequest) (ListSessionsResponse, error) {
	if err := ctx.Err(); err != nil {
		return ListSessionsResponse{}, fmt.Errorf("acp: session/list: %w", err)
	}
	if request.Cwd != nil && !filepath.IsAbs(*request.Cwd) {
		return ListSessionsResponse{}, errors.New("acp: session/list cwd must be absolute")
	}
	c.mu.Lock()
	listSupported := c.listSessionsSupported
	archiveSupported := c.archiveSessionsSupported
	c.mu.Unlock()
	if !listSupported {
		return ListSessionsResponse{}, errors.New("acp: session/list is not supported")
	}
	if request.Archived != nil && !archiveSupported {
		return ListSessionsResponse{}, errors.New("acp: session/list archive filter is not supported")
	}
	response, err := c.conn.ListSessions(ctx, request)
	if err != nil {
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		return ListSessionsResponse{}, fmt.Errorf("acp: session/list: %w", err)
	}
	return response, nil
}
