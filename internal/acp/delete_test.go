package acp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"

	sdk "github.com/coder/acp-go-sdk"
)

func TestDeleteSessionProtocol(t *testing.T) {
	for _, tc := range []struct {
		name       string
		capability string
		rpcError   bool
	}{
		{name: "omitted", capability: `{}`},
		{name: "null", capability: `{"delete":null}`},
		{name: "success", capability: `{"delete":{}}`},
		{name: "rpc error", capability: `{"delete":{}}`, rpcError: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client, server := net.Pipe()
			defer client.Close()
			defer server.Close()
			_ = server.SetDeadline(time.Now().Add(2 * time.Second))
			c := newClient(client, client, Handlers{OnPermission: func(context.Context, sdk.RequestPermissionRequest) sdk.PermissionOptionId {
				return "yes"
			}})
			c.mu.Lock()
			c.sessionLocked("target")
			c.sessionLocked("other")
			c.mu.Unlock()
			c.BeginPermissionTurn("target")
			c.BeginPermissionTurn("other")
			targetTurn := c.permissionTurns["target"]
			otherTurn := c.permissionTurns["other"]
			done := make(chan error, 1)
			go func() {
				r := bufio.NewReader(server)
				read := func() (struct {
					ID     json.RawMessage `json:"id"`
					Method string          `json:"method"`
					Params json.RawMessage `json:"params"`
				}, error) {
					var req struct {
						ID     json.RawMessage `json:"id"`
						Method string          `json:"method"`
						Params json.RawMessage `json:"params"`
					}
					line, err := r.ReadBytes('\n')
					if err == nil {
						err = json.Unmarshal(line, &req)
					}
					return req, err
				}
				req, err := read()
				if err != nil || req.Method != "initialize" {
					done <- fmt.Errorf("initialize: %s, %v", req.Method, err)
					return
				}
				_, err = fmt.Fprintf(server, `{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":1,"agentCapabilities":{"sessionCapabilities":%s}}}`+"\n", req.ID, tc.capability)
				if err != nil || tc.capability != `{"delete":{}}` {
					done <- err
					return
				}
				req, err = read()
				var params DeleteSessionRequest
				if err == nil {
					err = json.Unmarshal(req.Params, &params)
				}
				if err != nil || req.Method != "session/delete" || params.SessionId != "target" || string(params.Meta["request"]) != `true` {
					done <- fmt.Errorf("delete: %s %s, %v", req.Method, req.Params, err)
					return
				}
				if tc.rpcError {
					_, err = fmt.Fprintf(server, `{"jsonrpc":"2.0","id":%s,"error":{"code":-32603,"message":"delete failed"}}`+"\n", req.ID)
				} else {
					_, err = fmt.Fprintf(server, `{"jsonrpc":"2.0","id":%s,"result":{"_meta":{"deleted":true}}}`+"\n", req.ID)
				}
				done <- err
			}()
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			if _, err := c.Initialize(ctx); err != nil {
				t.Fatal(err)
			}
			response, err := c.DeleteSession(ctx, DeleteSessionRequest{SessionId: "target", Meta: sdk.Meta{"request": json.RawMessage(`true`)}})
			success := tc.capability == `{"delete":{}}` && !tc.rpcError
			if success {
				if err != nil || string(response.Meta["deleted"]) != `true` {
					t.Fatalf("response: %+v, %v", response, err)
				}
			} else if err == nil || !strings.Contains(err.Error(), "session/delete") || (tc.rpcError && !strings.Contains(err.Error(), "delete failed")) || (!tc.rpcError && !strings.Contains(err.Error(), "sessionCapabilities.delete")) {
				t.Fatalf("error: %v", err)
			}
			if got, want := errors.Is(err, ErrDeleteSessionUnsupported), tc.capability != `{"delete":{}}`; got != want {
				t.Fatalf("unsupported sentinel: got %v, want %v (error: %v)", got, want, err)
			}
			if _, ok := c.Session("target"); ok == success {
				t.Fatalf("target state exists: %v, success: %v", ok, success)
			}
			if _, ok := c.Session("other"); !ok {
				t.Fatal("other session removed")
			}
			select {
			case <-targetTurn:
				if !success {
					t.Fatal("target turn closed on failure")
				}
			default:
				if success {
					t.Fatal("target turn not closed on success")
				}
			}
			select {
			case <-otherTurn:
				t.Fatal("other turn closed")
			default:
			}
			_, tracked := c.permissionTurns["target"]
			if tracked == success {
				t.Fatalf("target permission tracked: %v, success: %v", tracked, success)
			}
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			if success {
				req := permissionRequest(t)
				req.SessionId = "target"
				for _, action := range []func(){func() {}, func() { c.BeginPermissionTurn("target") }, func() { c.CancelPermissions("target"); c.BeginPermissionTurn("target") }} {
					action()
					resp, err := c.RequestPermission(ctx, req)
					if err != nil || resp.Outcome.Cancelled == nil || resp.Outcome.Selected != nil {
						t.Fatalf("deleted session permission: %+v, %v", resp, err)
					}
				}
				c.applySessionInfo("target", nil, nil, 0, 0)
				c.BeginPermissionTurn("target")
				resp, err := c.RequestPermission(ctx, req)
				if err != nil || resp.Outcome.Selected == nil || resp.Outcome.Selected.OptionId != "yes" {
					t.Fatalf("reused session permission: %+v, %v", resp, err)
				}
			}
		})
	}
}

func TestDeleteSessionCancelsUntrackedPermission(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	_ = server.SetDeadline(time.Now().Add(2 * time.Second))
	started := make(chan struct{})
	stopped := make(chan struct{})
	c := newClient(client, client, Handlers{OnPermission: func(ctx context.Context, _ sdk.RequestPermissionRequest) sdk.PermissionOptionId {
		close(started)
		<-ctx.Done()
		close(stopped)
		return "yes"
	}})
	c.deleteSessionSupported = true
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	result := make(chan sdk.RequestPermissionResponse, 1)
	req := permissionRequest(t)
	go func() {
		resp, _ := c.RequestPermission(ctx, req)
		result <- resp
	}()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("permission handler did not start")
	}
	done := make(chan error, 1)
	go func() {
		line, err := bufio.NewReader(server).ReadBytes('\n')
		var request struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		if err == nil {
			err = json.Unmarshal(line, &request)
		}
		if err != nil || request.Method != "session/delete" {
			done <- fmt.Errorf("delete request: %s, %v", line, err)
			return
		}
		_, err = fmt.Fprintf(server, `{"jsonrpc":"2.0","id":%s,"result":{}}`+"\n", request.ID)
		done <- err
	}()
	if _, err := c.DeleteSession(ctx, DeleteSessionRequest{SessionId: "s"}); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	select {
	case resp := <-result:
		if resp.Outcome.Cancelled == nil || resp.Outcome.Selected != nil {
			t.Fatalf("in-flight permission: %+v", resp.Outcome)
		}
	case <-ctx.Done():
		t.Fatal("permission did not return")
	}
	select {
	case <-stopped:
	case <-ctx.Done():
		t.Fatal("permission handler was not cancelled")
	}
}

func TestDeleteSessionValidation(t *testing.T) {
	c := &Client{}
	if _, err := c.DeleteSession(context.Background(), DeleteSessionRequest{}); err == nil || !strings.Contains(err.Error(), "session ID") {
		t.Fatalf("empty session ID: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := c.DeleteSession(ctx, DeleteSessionRequest{SessionId: "s"}); !errors.Is(err, context.Canceled) || !strings.Contains(err.Error(), "session/delete") {
		t.Fatalf("canceled: %v", err)
	}
}
