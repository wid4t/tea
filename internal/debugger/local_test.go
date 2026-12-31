package debugger

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestLoadLocalAdapterCommand(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, ".tea")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	data := `[{"label":"Local","request":"launch","adapter_command":["adapter","${root}/config"],"program":"main.go"}]`
	if err := os.WriteFile(filepath.Join(dir, "debug.json"), []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	configs, err := Load(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(configs) != 1 {
		t.Fatalf("got %d configurations, want 1", len(configs))
	}
	want := []string{"adapter", filepath.Join(root, "config")}
	if !reflect.DeepEqual(configs[0].Command, want) {
		t.Errorf("Command = %#v, want %#v", configs[0].Command, want)
	}
	if configs[0].Address != "" {
		t.Errorf("Address = %q, want empty", configs[0].Address)
	}
	if _, ok := configs[0].Arguments["adapter_command"]; ok {
		t.Error("adapter_command was passed as a launch argument")
	}
	if err := configs[0].Validate(); err != nil {
		t.Errorf("Validate local configuration: %v", err)
	}
}

func TestLoadRejectsInvalidLocalAdapterCommand(t *testing.T) {
	for _, tc := range []struct {
		name   string
		fields string
	}{
		{"string", `"adapter_command":"adapter"`},
		{"null", `"adapter_command":null`},
		{"empty array", `"adapter_command":[]`},
		{"non-string element", `"adapter_command":["adapter",42]`},
		{"empty executable", `"adapter_command":[""]`},
		{"with TCP", `"adapter_command":["adapter"],"tcp_connection":{"host":"127.0.0.1","port":1234}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			dir := filepath.Join(root, ".tea")
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			data := `[{"request":"launch",` + tc.fields + `}]`
			if err := os.WriteFile(filepath.Join(dir, "debug.json"), []byte(data), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := Load(root); err == nil {
				t.Error("Load accepted invalid adapter_command configuration")
			}
		})
	}
}

func TestStartLocalMissingExecutable(t *testing.T) {
	root := t.TempDir()
	executable := filepath.Join(root, "missing-adapter-executable")
	config := Config{Command: []string{executable}, Request: "launch"}
	client, err := StartLocal(context.Background(), config, root)
	if client != nil {
		_ = client.Close()
	}
	if err == nil {
		t.Fatal("StartLocal accepted a missing executable")
	}
	if !strings.Contains(err.Error(), filepath.Base(executable)) {
		t.Errorf("StartLocal error = %q, want executable name", err)
	}
}

func TestLocalConfigRequiresTransport(t *testing.T) {
	if err := (Config{Request: "launch"}).Validate(); err == nil {
		t.Error("Validate accepted configuration without an address or command")
	}
	if err := (Config{Address: "127.0.0.1:1234", Request: "launch"}).Validate(); err != nil {
		t.Errorf("Validate TCP configuration: %v", err)
	}
}

func TestStartLocalHandshakeAndClose(t *testing.T) {
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	config := Config{
		Command:   []string{executable, "-test.run=^TestLocalAdapterHelper$", "--", "local-adapter-helper"},
		Request:   "launch",
		Arguments: map[string]any{"program": "main.go"},
	}
	client, err := StartLocal(ctx, config, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	caps, err := client.Start(ctx, config, nil, nil)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if !caps.SupportsConfigurationDoneRequest {
		t.Error("missing configurationDone capability")
	}
	if err := client.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	select {
	case <-client.Done():
	case <-ctx.Done():
		t.Fatal("client did not close")
	}
	if err := client.Close(); err != nil {
		t.Errorf("second Close: %v", err)
	}
}

func TestLocalAdapterHelper(t *testing.T) {
	if len(os.Args) == 0 || os.Args[len(os.Args)-1] != "local-adapter-helper" {
		return
	}
	if err := localAdapterHelper(os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(0)
}

func localAdapterHelper(input io.Reader, output io.Writer) error {
	reader := bufio.NewReader(input)
	read := func(command string) (message, error) {
		data, err := readFrame(reader)
		if err != nil {
			return message{}, err
		}
		var request message
		if err := json.Unmarshal(data, &request); err != nil {
			return message{}, err
		}
		if request.Type != "request" || request.Command != command || request.Seq <= 0 {
			return message{}, fmt.Errorf("unexpected request: %s", data)
		}
		return request, nil
	}
	write := func(value any) error {
		data, err := json.Marshal(value)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(output, "Content-Length: %d\r\n\r\n%s", len(data), data)
		return err
	}
	respond := func(request message, body any) error {
		return write(map[string]any{"seq": 1, "type": "response", "request_seq": request.Seq, "command": request.Command, "success": true, "body": body})
	}
	initialize, err := read("initialize")
	if err != nil {
		return err
	}
	if err := respond(initialize, map[string]any{"supportsConfigurationDoneRequest": true}); err != nil {
		return err
	}
	launch, err := read("launch")
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(launch.Arguments, map[string]any{"program": "main.go"}) {
		return fmt.Errorf("unexpected launch arguments: %#v", launch.Arguments)
	}
	if err := write(map[string]any{"seq": 2, "type": "event", "event": "initialized"}); err != nil {
		return err
	}
	done, err := read("configurationDone")
	if err != nil {
		return err
	}
	if err := respond(done, map[string]any{}); err != nil {
		return err
	}
	if err := respond(launch, map[string]any{}); err != nil {
		return err
	}
	_, err = io.Copy(io.Discard, reader)
	return err
}
