package acp

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"

	sdk "github.com/coder/acp-go-sdk"
)

func TestConfigStateAndSelection(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	c := newClient(client, client, Handlers{})
	const options = `[{"type":"select","id":"model","name":"Model","category":"model","currentValue":"a","options":[{"value":"a","name":"A"},{"value":"b","name":"B"}]},{"type":"select","id":"reason","name":"Reasoning","category":"thought_level","currentValue":"low","options":[{"value":"low","name":"Low"},{"value":"high","name":"High"}]},{"type":"boolean","id":"thinking","name":"Thinking","currentValue":false}]`
	var initial sdk.SessionConfigOptionUpdate
	if err := json.Unmarshal([]byte(`{"configOptions":`+options+`}`), &initial); err != nil {
		t.Fatal(err)
	}
	if err := c.SessionUpdate(context.Background(), sdk.SessionNotification{SessionId: "s", Update: sdk.SessionUpdate{ConfigOptionUpdate: &initial}}); err != nil {
		t.Fatal(err)
	}
	state, ok := c.Session("s")
	if !ok || len(state.ConfigOptions) != 3 || *state.ConfigOptions[1].Select.Category != sdk.SessionConfigOptionCategoryThoughtLevel {
		t.Fatalf("state: %+v", state)
	}
	state.ConfigOptions[0].Select.Name = "changed"
	state, _ = c.Session("s")
	if state.ConfigOptions[0].Select.Name != "Model" {
		t.Fatal("snapshot aliases state")
	}
	if err := c.SetConfigOption(context.Background(), "s", "missing", "x"); err == nil {
		t.Fatal("unknown option accepted")
	}
	if err := c.SetMode(context.Background(), "s", "high"); err == nil {
		t.Fatal("thought level accepted as session mode")
	}
	_ = server.SetDeadline(time.Now().Add(2 * time.Second))
	done := make(chan error, 1)
	go func() {
		r := bufio.NewReader(server)
		for _, want := range []string{`"value":"b"`, `"value":true`} {
			line, err := r.ReadString('\n')
			if err != nil {
				done <- err
				return
			}
			if !strings.Contains(line, `"method":"session/set_config_option"`) || !strings.Contains(line, want) {
				done <- fmt.Errorf("request: %s", line)
				return
			}
			var req struct {
				ID json.RawMessage `json:"id"`
			}
			if err = json.Unmarshal([]byte(line), &req); err != nil {
				done <- err
				return
			}
			if _, err = fmt.Fprintf(server, `{"jsonrpc":"2.0","id":%s,"result":{"configOptions":%s}}`+"\n", req.ID, options); err != nil {
				done <- err
				return
			}
		}
		done <- nil
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := c.SetConfigOption(ctx, "s", "model", "b"); err != nil {
		t.Fatal(err)
	}
	if err := c.SetConfigOptionBoolean(ctx, "s", "thinking", true); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if err := c.SessionUpdate(ctx, sdk.SessionNotification{SessionId: "s", Update: sdk.SessionUpdate{ConfigOptionUpdate: &sdk.SessionConfigOptionUpdate{ConfigOptions: []sdk.SessionConfigOption{}}}}); err != nil {
		t.Fatal(err)
	}
	state, _ = c.Session("s")
	if len(state.ConfigOptions) != 0 {
		t.Fatalf("options not replaced: %+v", state.ConfigOptions)
	}
}

func TestModeUpdate(t *testing.T) {
	c := &Client{}
	c.mu.Lock()
	c.sessionLocked("s").info.Modes = &sdk.SessionModeState{AvailableModes: []sdk.SessionMode{{Id: "ask", Name: "Ask"}, {Id: "act", Name: "Act"}}, CurrentModeId: "ask"}
	c.mu.Unlock()
	if err := c.SessionUpdate(context.Background(), sdk.SessionNotification{SessionId: "s", Update: sdk.SessionUpdate{CurrentModeUpdate: &sdk.SessionCurrentModeUpdate{CurrentModeId: "act"}}}); err != nil {
		t.Fatal(err)
	}
	state, ok := c.Session("s")
	if !ok || state.Modes.CurrentModeId != "act" || len(state.Modes.AvailableModes) != 2 {
		t.Fatalf("mode state: %+v", state)
	}
	if _, ok := c.Session("unknown"); ok {
		t.Fatal("unknown session exists")
	}
}
