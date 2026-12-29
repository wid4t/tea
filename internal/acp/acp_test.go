package acp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestStartWithEnvValidation(t *testing.T) {
	for _, env := range []map[string]string{
		{"": "value"},
		{"A=B": "value"},
		{"A\x00B": "value"},
		{"A": "value\x00"},
	} {
		if _, err := StartWithEnv("unused", nil, "", env, Handlers{}); err == nil || strings.Contains(err.Error(), "value") {
			t.Fatalf("expected sanitized validation error, got %v", err)
		}
	}
	if err := validateEnv(map[string]string{"Path": "one", "PATH": "two"}, true); err == nil {
		t.Fatal("expected case-insensitive duplicate error")
	}
	if err := validateEnv(map[string]string{"Path": "one", "PATH": "two"}, false); err != nil {
		t.Fatal(err)
	}
}

func TestStartWithEnv(t *testing.T) {
	if os.Getenv("TEA_ACP_ENV_HELPER") == "1" {
		if os.Getenv("TEA_ACP_INHERITED") != "parent" || os.Getenv("TEA_ACP_OVERRIDE") != "child" || os.Getenv("TEA_ACP_EMPTY") != "" {
			os.Exit(2)
		}
		var request struct {
			ID json.RawMessage `json:"id"`
		}
		if json.NewDecoder(os.Stdin).Decode(&request) != nil {
			os.Exit(3)
		}
		fmt.Printf(`{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":1,"agentCapabilities":{}}}`+"\n", request.ID)
		os.Exit(0)
	}
	t.Setenv("TEA_ACP_INHERITED", "parent")
	t.Setenv("TEA_ACP_OVERRIDE", "parent")
	t.Setenv("TEA_ACP_EMPTY", "parent")
	key := "TEA_ACP_OVERRIDE"
	if runtime.GOOS == "windows" {
		key = strings.ToLower(key)
	}
	c, err := StartWithEnv(os.Args[0], []string{"-test.run=^TestStartWithEnv$"}, "", map[string]string{
		"TEA_ACP_ENV_HELPER": "1", key: "child", "TEA_ACP_EMPTY": "",
	}, Handlers{})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if _, err := c.Initialize(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestProtocol(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	var chunks []string
	var updates []string
	var callbacks []string
	c := newClient(client, client, Handlers{
		OnUpdate: func(_ string, update json.RawMessage) {
			updates = append(updates, string(update))
			callbacks = append(callbacks, "update")
		},
		OnMessage: func(_ string, m Message) {
			chunks = append(chunks, m.Content[0].Text)
			callbacks = append(callbacks, "message")
		},
	})
	serverErr := make(chan error, 1)
	go func() {
		r := bufio.NewReader(server)
		read := func() (map[string]json.RawMessage, error) {
			line, err := r.ReadBytes('\n')
			if err != nil {
				return nil, err
			}
			var v map[string]json.RawMessage
			err = json.Unmarshal(line, &v)
			return v, err
		}
		for _, method := range []string{"initialize", "session/new", "session/prompt"} {
			req, err := read()
			if err != nil {
				serverErr <- err
				return
			}
			var got string
			_ = json.Unmarshal(req["method"], &got)
			if got != method {
				serverErr <- fmt.Errorf("method %q", got)
				return
			}
			var params map[string]json.RawMessage
			_ = json.Unmarshal(req["params"], &params)
			result := `{"sessionId":"s"}`
			switch method {
			case "initialize":
				if string(params["protocolVersion"]) != "1" {
					serverErr <- fmt.Errorf("version %s", params["protocolVersion"])
					return
				}
				result = `{"protocolVersion":1,"agentInfo":{"name":"fake","version":"1"},"agentCapabilities":{}}`
			case "session/new":
				for _, update := range []string{
					`{"sessionUpdate":"vendor_custom","extra":{"number":9007199254740993}}`,
					`{"sessionUpdate":"config_option_update","configOptions":[],"extra":"preserved"}`,
				} {
					if _, err = fmt.Fprintf(server, `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"s","update":%s}}`+"\n", update); err != nil {
						serverErr <- err
						return
					}
				}
				result = `{"sessionId":"s","configOptions":[{"id":"model","name":"Model","category":"model","type":"select","currentValue":"a","options":[{"value":"a","name":"A"}]}],"modes":{"currentModeId":"ask","availableModes":[{"id":"ask","name":"Ask"}]}}`
				if string(params["mcpServers"]) != "[]" || params["model"] != nil {
					serverErr <- fmt.Errorf("session params %s", req["params"])
					return
				}
			case "session/prompt":
				if string(params["prompt"]) != `[{"type":"text","text":"hi"}]` || params["messages"] != nil {
					serverErr <- fmt.Errorf("prompt %s", req["params"])
					return
				}
				for _, text := range []string{"first", "second"} {
					_, err = fmt.Fprintf(server, `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"s","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":%q}}}}`+"\n", text)
					if err != nil {
						serverErr <- err
						return
					}
				}
				_, err = fmt.Fprintln(server, `{"jsonrpc":"2.0","id":"permission","method":"session/request_permission","params":{"options":[{"optionId":"yes","kind":"allow_once"},{"optionId":"no","kind":"reject_once"}]}}`)
				if err != nil {
					serverErr <- err
					return
				}
				permission, err := read()
				if err != nil {
					serverErr <- err
					return
				}
				if string(permission["id"]) != `"permission"` || !strings.Contains(string(permission["result"]), `"optionId":"no"`) {
					serverErr <- fmt.Errorf("permission: %v", permission)
					return
				}
				result = `{"stopReason":"end_turn"}`
			}
			if _, err = fmt.Fprintf(server, `{"jsonrpc":"2.0","id":%s,"result":%s}`+"\n", req["id"], result); err != nil {
				serverErr <- err
				return
			}
		}
		serverErr <- nil
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	init, err := c.Initialize(ctx)
	if err != nil || init.ProtocolVersion != 1 || init.ServerInfo.Name != "fake" {
		t.Fatalf("initialize: %+v, %v", init, err)
	}
	cwd, err := filepath.Abs(".")
	if err != nil {
		t.Fatal(err)
	}
	session, err := c.NewSession(ctx, cwd, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(session.ConfigOptions) != 0 || session.Modes == nil || session.Modes.CurrentModeId != "ask" {
		t.Fatalf("session options: %+v", session)
	}
	result, err := c.PromptBlocks(ctx, "s", []Content{{Type: "text", Text: "hi"}})
	if err != nil || result.StopReason != "end_turn" {
		t.Fatalf("prompt: %+v, %v", result, err)
	}
	if strings.Join(chunks, ",") != "first,second" {
		t.Fatalf("chunks: %v", chunks)
	}
	if len(updates) != 4 || updates[0] != `{"sessionUpdate":"vendor_custom","extra":{"number":9007199254740993}}` || updates[1] != `{"sessionUpdate":"config_option_update","configOptions":[],"extra":"preserved"}` {
		t.Fatalf("updates: %v", updates)
	}
	if strings.Join(callbacks, ",") != "update,update,update,message,update,message" {
		t.Fatalf("callback order: %v", callbacks)
	}
	if err := <-serverErr; err != nil {
		t.Fatal(err)
	}
}

func TestPromptCancellationSendsSessionCancel(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	c := newClient(client, client, Handlers{})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := c.PromptBlocks(ctx, "s", []Content{{Type: "text", Text: "hi"}})
		done <- err
	}()
	_ = server.SetDeadline(time.Now().Add(2 * time.Second))
	r := bufio.NewReader(server)
	line, err := r.ReadString('\n')
	if err != nil || !strings.Contains(line, `"method":"session/prompt"`) {
		t.Fatalf("prompt: %s, %v", line, err)
	}
	cancel()
	for {
		line, err = r.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(line, `"method":"session/cancel"`) {
			break
		}
	}
	if !strings.Contains(line, `"sessionId":"s"`) {
		t.Fatalf("cancel: %s", line)
	}
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("prompt error: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("prompt did not return")
	}
}

func TestAgentRequestFallbackAndCancel(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	c := newClient(client, client, Handlers{})
	done := make(chan error, 1)
	ready := make(chan struct{})
	go func() {
		r := bufio.NewReader(server)
		for _, tc := range []struct{ request, want string }{
			{`{"jsonrpc":"2.0","id":0,"method":"session/request_permission","params":{"options":[{"optionId":"yes","kind":"allow_once"}]}}`, `"outcome":"cancelled"`},
			{`{"jsonrpc":"2.0","id":"x","method":"fs/read_text_file","params":{"path":"/secret","sessionId":"s"}}`, `"code":-32601`},
		} {
			if _, err := fmt.Fprintln(server, tc.request); err != nil {
				done <- err
				return
			}
			line, err := r.ReadString('\n')
			if err != nil {
				done <- err
				return
			}
			if !strings.Contains(line, tc.want) {
				done <- fmt.Errorf("response: %s", line)
				return
			}
		}
		close(ready)
		line, err := r.ReadString('\n')
		if err == nil && (!strings.Contains(line, `"method":"session/cancel"`) || strings.Contains(line, `"id"`)) {
			err = fmt.Errorf("cancel: %s", line)
		}
		done <- err
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	// Wait for both agent requests before sending the cancellation notification.
	select {
	case <-ready:
	case err := <-done:
		t.Fatal(err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if err := c.Cancel(ctx, "s"); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
