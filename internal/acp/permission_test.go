package acp

import (
	"context"
	"encoding/json"
	"net"
	"testing"
	"time"

	sdk "github.com/coder/acp-go-sdk"
)

func permissionRequest(t *testing.T) sdk.RequestPermissionRequest {
	t.Helper()
	var req sdk.RequestPermissionRequest
	if err := json.Unmarshal([]byte(`{"sessionId":"s","options":[{"optionId":"yes","name":"Allow","kind":"allow_once"},{"optionId":"no","name":"Reject","kind":"reject_once"}]}`), &req); err != nil {
		t.Fatal(err)
	}
	return req
}

func TestRequestPermissionChoicesAndFailClosed(t *testing.T) {
	for _, tc := range []struct {
		name    string
		handler func(context.Context, sdk.RequestPermissionRequest) sdk.PermissionOptionId
		want    sdk.PermissionOptionId
	}{
		{"allow", func(context.Context, sdk.RequestPermissionRequest) sdk.PermissionOptionId { return "yes" }, "yes"},
		{"reject", func(context.Context, sdk.RequestPermissionRequest) sdk.PermissionOptionId { return "no" }, "no"},
		{"missing handler", nil, ""},
		{"empty choice", func(context.Context, sdk.RequestPermissionRequest) sdk.PermissionOptionId { return "" }, ""},
		{"unknown choice", func(context.Context, sdk.RequestPermissionRequest) sdk.PermissionOptionId { return "other" }, ""},
		{"panic", func(context.Context, sdk.RequestPermissionRequest) sdk.PermissionOptionId { panic("handler") }, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client, server := net.Pipe()
			defer server.Close()
			c := newClient(client, client, Handlers{OnPermission: tc.handler})
			defer c.Close()
			c.BeginPermissionTurn("s")
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			resp, err := c.RequestPermission(ctx, permissionRequest(t))
			if err != nil {
				t.Fatal(err)
			}
			if tc.want == "" {
				if resp.Outcome.Cancelled == nil || resp.Outcome.Selected != nil {
					t.Fatalf("expected cancelled: %+v", resp.Outcome)
				}
			} else if resp.Outcome.Selected == nil || resp.Outcome.Selected.OptionId != tc.want || resp.Outcome.Cancelled != nil {
				t.Fatalf("expected %q: %+v", tc.want, resp.Outcome)
			}
		})
	}
}

func TestRequestPermissionCancellation(t *testing.T) {
	for _, mode := range []string{"context", "client", "connection"} {
		t.Run(mode, func(t *testing.T) {
			client, server := net.Pipe()
			defer server.Close()
			started := make(chan struct{})
			stopped := make(chan struct{})
			c := newClient(client, client, Handlers{OnPermission: func(ctx context.Context, _ sdk.RequestPermissionRequest) sdk.PermissionOptionId {
				close(started)
				<-ctx.Done()
				close(stopped)
				return "yes"
			}})
			defer c.Close()
			c.BeginPermissionTurn("s")
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			result := make(chan sdk.RequestPermissionResponse, 1)
			req := permissionRequest(t)
			go func() { resp, _ := c.RequestPermission(ctx, req); result <- resp }()
			select {
			case <-started:
			case <-time.After(time.Second):
				t.Fatal("handler did not start")
			}
			switch mode {
			case "context":
				cancel()
			case "client":
				c.Close()
			case "connection":
				server.Close()
			}
			select {
			case resp := <-result:
				if resp.Outcome.Cancelled == nil || resp.Outcome.Selected != nil {
					t.Fatalf("expected cancelled: %+v", resp.Outcome)
				}
			case <-time.After(time.Second):
				t.Fatal("request did not return")
			}
			select {
			case <-stopped:
			case <-time.After(time.Second):
				t.Fatal("handler context was not cancelled")
			}
		})
	}
}

func TestRequestPermissionWithoutUsableOptions(t *testing.T) {
	for _, options := range []string{`[]`, `[{"optionId":"","name":"Empty","kind":"allow_once"}]`} {
		t.Run(options, func(t *testing.T) {
			var req sdk.RequestPermissionRequest
			if err := json.Unmarshal([]byte(`{"sessionId":"s","options":`+options+`}`), &req); err != nil {
				t.Fatal(err)
			}
			called := false
			c := &Client{handlers: Handlers{OnPermission: func(context.Context, sdk.RequestPermissionRequest) sdk.PermissionOptionId {
				called = true
				return "yes"
			}}}
			c.BeginPermissionTurn("s")
			resp, err := c.RequestPermission(context.Background(), req)
			if err != nil || called || resp.Outcome.Cancelled == nil || resp.Outcome.Selected != nil {
				t.Fatalf("unusable options: response=%+v error=%v called=%v", resp, err, called)
			}
		})
	}
}

func TestRequestPermissionTurnBinding(t *testing.T) {
	for _, mode := range []string{"cancel", "next turn"} {
		t.Run(mode, func(t *testing.T) {
			client, server := net.Pipe()
			defer server.Close()
			started := make(chan struct{}, 2)
			stopped := make(chan struct{}, 2)
			c := newClient(client, client, Handlers{OnPermission: func(ctx context.Context, _ sdk.RequestPermissionRequest) sdk.PermissionOptionId {
				started <- struct{}{}
				<-ctx.Done()
				stopped <- struct{}{}
				return "yes"
			}})
			defer c.Close()
			c.BeginPermissionTurn("s")
			req := permissionRequest(t)
			results := make(chan sdk.RequestPermissionResponse, 2)
			for i := 0; i < 2; i++ {
				go func() { resp, _ := c.RequestPermission(context.Background(), req); results <- resp }()
			}
			for i := 0; i < 2; i++ {
				select {
				case <-started:
				case <-time.After(time.Second):
					t.Fatal("handler did not start")
				}
			}
			if mode == "cancel" {
				c.CancelPermissions("s")
				c.CancelPermissions("s")
			} else {
				c.BeginPermissionTurn("s")
			}
			for i := 0; i < 2; i++ {
				select {
				case resp := <-results:
					if resp.Outcome.Cancelled == nil || resp.Outcome.Selected != nil {
						t.Fatalf("stale request: %+v", resp.Outcome)
					}
				case <-time.After(time.Second):
					t.Fatal("stale request did not return")
				}
				select {
				case <-stopped:
				case <-time.After(time.Second):
					t.Fatal("handler context not cancelled")
				}
			}
			if mode == "cancel" {
				resp, err := c.RequestPermission(context.Background(), req)
				if err != nil || resp.Outcome.Cancelled == nil || resp.Outcome.Selected != nil {
					t.Fatalf("request after cancellation: %+v, %v", resp, err)
				}
				select {
				case <-started:
					t.Fatal("handler started after cancellation")
				default:
				}
				c.BeginPermissionTurn("s")
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			go func() { resp, _ := c.RequestPermission(ctx, req); results <- resp }()
			select {
			case <-started:
			case <-time.After(time.Second):
				t.Fatal("new turn did not accept request")
			}
			cancel()
			select {
			case resp := <-results:
				if resp.Outcome.Cancelled == nil || resp.Outcome.Selected != nil {
					t.Fatalf("new request: %+v", resp.Outcome)
				}
			case <-time.After(time.Second):
				t.Fatal("new request did not return")
			}
		})
	}
}

func TestRequestPermissionAlreadyCancelled(t *testing.T) {
	called := false
	c := &Client{handlers: Handlers{OnPermission: func(context.Context, sdk.RequestPermissionRequest) sdk.PermissionOptionId {
		called = true
		return "yes"
	}}}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	resp, err := c.RequestPermission(ctx, permissionRequest(t))
	if err != nil || called || resp.Outcome.Cancelled == nil || resp.Outcome.Selected != nil {
		t.Fatalf("cancelled request: response=%+v error=%v called=%v", resp, err, called)
	}
}
