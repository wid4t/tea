package debugger

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"reflect"
	"testing"
	"time"
)

func TestStartConfiguresAndDisablesBreakpoints(t *testing.T) {
	for _, supportsDone := range []bool{false, true} {
		t.Run(fmt.Sprintf("configurationDone=%t", supportsDone), func(t *testing.T) {
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer listener.Close()

			adapter := make(chan error, 1)
			release := make(chan struct{})
			defer close(release)
			go func() {
				conn, err := listener.Accept()
				if err != nil {
					adapter <- err
					return
				}
				defer conn.Close()
				_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
				adapter <- runTestAdapter(conn, supportsDone)
				<-release
			}()

			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			config := Config{Address: listener.Addr().String(), Request: "launch", Arguments: map[string]any{"program": "main.go"}}
			client, err := Dial(ctx, config)
			if err != nil {
				t.Fatal(err)
			}
			defer client.Close()
			caps, err := client.Start(ctx, config, nil, func(ctx context.Context, c *Client) error {
				if err := c.SetBreakpoints(ctx, "main.go", []map[string]any{{"line": 12}}, nil); err != nil {
					return err
				}
				return c.SetBreakpoints(ctx, "main.go", []map[string]any{}, nil)
			})
			if err != nil {
				t.Errorf("Start: %v", err)
			}
			if caps.SupportsConfigurationDoneRequest != supportsDone {
				t.Errorf("capability = %t, want %t", caps.SupportsConfigurationDoneRequest, supportsDone)
			}
			if err := <-adapter; err != nil {
				t.Errorf("mock adapter: %v", err)
			}
		})
	}
}

func runTestAdapter(conn net.Conn, supportsDone bool) error {
	r := bufio.NewReader(conn)
	read := func(command string) (message, error) {
		data, err := readFrame(r)
		if err != nil {
			return message{}, err
		}
		var request message
		if err := json.Unmarshal(data, &request); err != nil {
			return message{}, err
		}
		if request.Type != "request" || request.Command != command || request.Seq <= 0 {
			return message{}, fmt.Errorf("got %s, want %s request with positive sequence", data, command)
		}
		return request, nil
	}
	write := func(v any) error {
		data, err := json.Marshal(v)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(conn, "Content-Length: %d\r\n\r\n%s", len(data), data)
		return err
	}
	respond := func(request message, body any) error {
		return write(map[string]any{"seq": 1, "type": "response", "request_seq": request.Seq, "command": request.Command, "success": true, "body": body})
	}

	initialize, err := read("initialize")
	if err != nil {
		return err
	}
	if err := respond(initialize, map[string]any{"supportsConfigurationDoneRequest": supportsDone}); err != nil {
		return err
	}
	launch, err := read("launch")
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(launch.Arguments, map[string]any{"program": "main.go"}) {
		return fmt.Errorf("launch arguments: %#v", launch.Arguments)
	}
	if err := write(map[string]any{"seq": 2, "type": "event", "event": "initialized"}); err != nil {
		return err
	}
	for _, expected := range []any{[]any{map[string]any{"line": float64(12)}}, []any{}} {
		request, err := read("setBreakpoints")
		if err != nil {
			return err
		}
		want := map[string]any{"source": map[string]any{"path": "main.go"}, "breakpoints": expected}
		if !reflect.DeepEqual(request.Arguments, want) {
			return fmt.Errorf("setBreakpoints arguments: got %#v, want %#v", request.Arguments, want)
		}
		if err := respond(request, map[string]any{}); err != nil {
			return err
		}
	}
	if supportsDone {
		request, err := read("configurationDone")
		if err != nil {
			return err
		}
		if err := respond(request, map[string]any{}); err != nil {
			return err
		}
	}
	return respond(launch, map[string]any{})
}
