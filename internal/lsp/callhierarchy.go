package lsp

import (
	"context"
	"encoding/json"
)

// CallHierarchyItem identifies a callable symbol returned by a server.
type CallHierarchyItem struct {
	Name           string          `json:"name"`
	Kind           int             `json:"kind"`
	Tags           []int           `json:"tags,omitempty"`
	Detail         string          `json:"detail,omitempty"`
	URI            string          `json:"uri"`
	Range          Range           `json:"range"`
	SelectionRange Range           `json:"selectionRange"`
	Data           json.RawMessage `json:"data,omitempty"`
}

// IncomingCall describes a caller and its call sites.
type IncomingCall struct {
	From       CallHierarchyItem `json:"from"`
	FromRanges []Range           `json:"fromRanges"`
}

// OutgoingCall describes a callee and the call sites in the caller.
type OutgoingCall struct {
	To         CallHierarchyItem `json:"to"`
	FromRanges []Range           `json:"fromRanges"`
}

func (c *Client) CallHierarchy() bool { return c.caps.CallHierarchy }

func (c *Client) PrepareCallHierarchy(ctx context.Context, uri string, pos Position) ([]CallHierarchyItem, error) {
	res, err := c.Call(ctx, "textDocument/prepareCallHierarchy", docPos(uri, pos))
	if err != nil {
		return nil, err
	}
	var items []CallHierarchyItem
	if len(res) == 0 {
		return nil, nil
	}
	err = json.Unmarshal(res, &items)
	return items, err
}

func (c *Client) IncomingCalls(ctx context.Context, item CallHierarchyItem) ([]IncomingCall, error) {
	res, err := c.Call(ctx, "callHierarchy/incomingCalls", map[string]any{"item": item})
	if err != nil {
		return nil, err
	}
	var calls []IncomingCall
	if len(res) == 0 {
		return nil, nil
	}
	err = json.Unmarshal(res, &calls)
	return calls, err
}

func (c *Client) OutgoingCalls(ctx context.Context, item CallHierarchyItem) ([]OutgoingCall, error) {
	res, err := c.Call(ctx, "callHierarchy/outgoingCalls", map[string]any{"item": item})
	if err != nil {
		return nil, err
	}
	var calls []OutgoingCall
	if len(res) == 0 {
		return nil, nil
	}
	err = json.Unmarshal(res, &calls)
	return calls, err
}
