package lsp

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"time"
)

// Navigation is a request for locations at a position.
type Navigation string

const (
	Definition     Navigation = "textDocument/definition"
	TypeDefinition Navigation = "textDocument/typeDefinition"
	Implementation Navigation = "textDocument/implementation"
	References     Navigation = "textDocument/references"
)

func (c *Client) CanNavigate(kind Navigation) bool {
	switch kind {
	case Definition:
		return c.Definition()
	case TypeDefinition:
		return c.caps.TypeDefinition
	case Implementation:
		return c.caps.Implementation
	case References:
		return c.caps.References
	}
	return false
}

func (c *Client) SupportsCommand(name string) bool {
	return name != "" && slices.Contains(c.caps.Commands, name)
}

func (c *Client) SupportsExperimental(name string) bool {
	return string(c.caps.Experimental[name]) == "true"
}

func (c *Client) NavigateAt(ctx context.Context, kind Navigation, uri string, pos Position) ([]Location, error) {
	params := docPos(uri, pos)
	if kind == References {
		params["context"] = map[string]bool{"includeDeclaration": true}
	}
	res, err := c.Call(ctx, string(kind), params)
	if err != nil {
		return nil, err
	}
	return locations(res)
}

// RenameAt requests a workspace edit without applying it. A nil edit means the
// server returned null. Positions use the negotiated UTF-16 encoding.
func (c *Client) RenameAt(ctx context.Context, uri string, pos Position, newName string) (*WorkspaceEdit, error) {
	params := docPos(uri, pos)
	params["newName"] = newName
	res, err := c.Call(ctx, "textDocument/rename", params)
	if err != nil {
		return nil, err
	}
	var edit *WorkspaceEdit
	if err := json.Unmarshal(res, &edit); err != nil {
		return nil, err
	}
	return edit, nil
}

// RenameDocument is a snapshot synchronized before a rename request.
type RenameDocument struct {
	URI, Language, Text string
	Temporary           bool
	Version             int
	Serial              uint64
}

// RenameSynchronized serializes document notifications through the response.
// Temporary documents newly opened by this request are closed before returning.
func (c *Client) RenameSynchronized(ctx context.Context, docs []RenameDocument, uri string, pos Position, name string) (edit *WorkspaceEdit, err error) {
	select {
	case c.opening <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	defer func() { <-c.opening }()
	var temporary []string
	defer func() {
		cleanup, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		for _, uri := range temporary {
			c.mu.Lock()
			doc := c.documents[uri]
			delete(c.documents, uri)
			if doc != nil {
				close(doc.changed)
			}
			c.mu.Unlock()
			if e := c.send(cleanup, "textDocument/didClose", map[string]any{"textDocument": map[string]any{"uri": uri}}, nil); e != nil && err == nil {
				err = fmt.Errorf("closing temporary document: %w", e)
			}
		}
	}()
	for i := range docs {
		d := &docs[i]
		c.mu.Lock()
		_, open := c.documents[d.URI]
		c.mu.Unlock()
		if d.Temporary {
			if open {
				return nil, fmt.Errorf("temporary document already synchronized: %s", d.URI)
			}
			temporary = append(temporary, d.URI)
		}
		d.Version, err = c.openContextLocked(ctx, d.URI, d.Language, d.Text)
		if err != nil {
			return nil, err
		}
		c.mu.Lock()
		d.Serial = c.documents[d.URI].serial
		c.mu.Unlock()
	}
	return c.RenameAt(ctx, uri, pos, name)
}

// DocumentCurrent reports whether a snapshot still matches the server's open document.
func (c *Client) DocumentCurrent(uri string, serial uint64, version int, text string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	d := c.documents[uri]
	return d != nil && d.synced && d.serial == serial && d.version == version && d.text == text
}

// SourceDefinitionAt calls the source lookup declared by the plugin. Only
// this command's URI argument and location result get path mappings.
func (c *Client) SourceDefinitionAt(ctx context.Context, command, uri string, pos Position) ([]Location, error) {
	res, err := c.Call(ctx, "workspace/executeCommand", map[string]any{
		"command": command, "arguments": []any{mappedURI(uri, c.toServer, true), pos},
	})
	if err != nil {
		return nil, err
	}
	return locations(mapURIFields(res, locationURIs, c.toClient, false))
}

func (c *Client) SourceDefinitionRequestAt(ctx context.Context, method, uri string, pos Position) ([]Location, error) {
	res, err := c.Call(ctx, method, docPos(mappedURI(uri, c.toServer, true), pos))
	if err != nil {
		return nil, err
	}
	return locations(mapURIFields(res, locationURIs, c.toClient, false))
}

func locations(res json.RawMessage) ([]Location, error) {
	if len(res) == 0 || string(res) == "null" {
		return nil, nil
	}
	var one Location
	if json.Unmarshal(res, &one) == nil && one.URI != "" {
		return []Location{one}, nil
	}
	var many []struct {
		Location
		TargetURI string `json:"targetUri"`
		Selection Range  `json:"targetSelectionRange"`
	}
	if err := json.Unmarshal(res, &many); err != nil {
		return nil, err
	}
	out := make([]Location, 0, len(many))
	for _, l := range many {
		if l.TargetURI != "" {
			out = append(out, Location{URI: l.TargetURI, Range: l.Selection})
		} else if l.URI != "" {
			out = append(out, l.Location)
		}
	}
	return out, nil
}
