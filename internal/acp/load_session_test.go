package acp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLoadSessionProtocol(t *testing.T) {
	for _, tc := range []struct {
		name      string
		supported bool
		rpcError  bool
		replay    bool
	}{
		{name: "unsupported"},
		{name: "response", supported: true},
		{name: "replay", supported: true, replay: true},
		{name: "rpc error", supported: true, rpcError: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client, server := net.Pipe()
			defer client.Close()
			defer server.Close()
			_ = server.SetDeadline(time.Now().Add(2 * time.Second))
			var messages []string
			c := newClient(client, client, Handlers{
				OnMessage: func(sessionID string, m Message) {
					messages = append(messages, sessionID+":"+m.Content[0].Text)
				},
			})
			cwd, err := filepath.Abs(".")
			if err != nil {
				t.Fatal(err)
			}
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
					done <- fmt.Errorf("initialize request: %s, %v", req.Method, err)
					return
				}
				if _, err = fmt.Fprintf(server, `{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":1,"agentCapabilities":{"loadSession":%t}}}`+"\n", req.ID, tc.supported); err != nil {
					done <- err
					return
				}
				if !tc.supported {
					done <- nil
					return
				}
				req, err = read()
				if err != nil {
					done <- err
					return
				}
				var params struct {
					Cwd        string          `json:"cwd"`
					SessionID  string          `json:"sessionId"`
					McpServers json.RawMessage `json:"mcpServers"`
				}
				if err = json.Unmarshal(req.Params, &params); err != nil || req.Method != "session/load" || params.Cwd != cwd || params.SessionID != "existing" || string(params.McpServers) != "[]" {
					done <- fmt.Errorf("load request: %s %s, %v", req.Method, req.Params, err)
					return
				}
				if tc.rpcError {
					_, err = fmt.Fprintf(server, `{"jsonrpc":"2.0","id":%s,"error":{"code":-32603,"message":"load failed"}}`+"\n", req.ID)
					done <- err
					return
				}
				var updates []string
				if tc.replay {
					updates = []string{
						`{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"history"}}`,
						`{"sessionUpdate":"config_option_update","configOptions":[]}`,
						`{"sessionUpdate":"current_mode_update","currentModeId":"act"}`,
					}
				}
				for _, update := range updates {
					if _, err = fmt.Fprintf(server, `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"existing","update":%s}}`+"\n", update); err != nil {
						done <- err
						return
					}
				}
				_, err = fmt.Fprintf(server, `{"jsonrpc":"2.0","id":%s,"result":{"configOptions":[{"id":"model","name":"Model","type":"select","currentValue":"a","options":[{"value":"a","name":"A"}]}],"modes":{"currentModeId":"ask","availableModes":[{"id":"ask","name":"Ask"},{"id":"act","name":"Act"}]}}}`+"\n", req.ID)
				done <- err
			}()
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			if _, err := c.Initialize(ctx); err != nil {
				t.Fatal(err)
			}
			info, err := c.LoadSession(ctx, cwd, "existing")
			switch {
			case !tc.supported:
				if err == nil || !strings.Contains(err.Error(), "session/load is not supported") {
					t.Fatalf("unsupported: %+v, %v", info, err)
				}
			case tc.rpcError:
				if err == nil || !strings.Contains(err.Error(), "acp: session/load:") || !strings.Contains(err.Error(), "load failed") {
					t.Fatalf("RPC error: %+v, %v", info, err)
				}
			default:
				if err != nil {
					t.Fatal(err)
				}
				wantOptions, wantMode, wantMessages := 1, "ask", ""
				if tc.replay {
					wantOptions, wantMode, wantMessages = 0, "act", "existing:history"
				}
				if info.SessionID != "existing" || len(info.ConfigOptions) != wantOptions || info.Modes == nil || string(info.Modes.CurrentModeId) != wantMode || len(info.Modes.AvailableModes) != 2 {
					t.Fatalf("loaded session: %+v", info)
				}
				if strings.Join(messages, ",") != wantMessages {
					t.Fatalf("replayed messages: %v", messages)
				}
				state, ok := c.Session("existing")
				if !ok || state.SessionID != info.SessionID || len(state.ConfigOptions) != wantOptions || state.Modes == nil || string(state.Modes.CurrentModeId) != wantMode {
					t.Fatalf("session state: %+v, %v", state, ok)
				}
			}
			if err := <-done; err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestLoadSessionValidation(t *testing.T) {
	c := &Client{}
	if _, err := c.LoadSession(context.Background(), "relative", "s"); err == nil || err.Error() != "acp: session cwd must be absolute" {
		t.Fatalf("relative cwd: %v", err)
	}
	cwd, err := filepath.Abs(".")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := c.LoadSession(ctx, cwd, "s"); !errors.Is(err, context.Canceled) || !strings.Contains(err.Error(), "acp: session/load:") {
		t.Fatalf("canceled: %v", err)
	}
}
