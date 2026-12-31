package debugger

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestLoadRejectsMultipleJSONCValues(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, ".tea")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	// This intentionally avoids depending on the evolving configuration schema.
	data := []byte("// comment before the document\n{\"unused\": [1, 2,],} /* comment between documents */ {}")
	if err := os.WriteFile(filepath.Join(dir, "debug.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := Load(root)
	if err == nil || !strings.Contains(err.Error(), "multiple JSON values") {
		t.Fatalf("Load error = %v, want multiple JSON values", err)
	}
}

func TestLoadArrayJSONC(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, ".tea")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	data := `[
		// Launch arguments remain separate from adapter configuration.
		{
			"label": "Launch ${workspaceFolder}",
			"adapter": "example",
			"request": "launch",
			"tcp_connection": {"host": "127.0.0.1", "port": 8123,},
			"program": "${workspaceFolder}/bin/app",
			"nested": {"paths": ["${workspaceFolder}", "${root}/src", "${unknown}"]},
			"count": 9007199254740993,
		},
		{
			"label": "Attach",
			"adapter": "other",
			"request": "attach",
			"tcp_connection": {"host": "::1", "port": 65535},
		},
	]`
	if err := os.WriteFile(filepath.Join(dir, "debug.json"), []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	configs, err := Load(root)
	if err != nil {
		t.Fatal(err)
	}
	absRoot, err := filepath.Abs(root)
	if err != nil {
		t.Fatal(err)
	}
	want := []Config{
		{
			Name: "Launch " + absRoot, Adapter: "example", Request: "launch", Address: "127.0.0.1:8123",
			Arguments: map[string]any{
				"program": absRoot + "/bin/app",
				"nested":  map[string]any{"paths": []any{absRoot, absRoot + "/src", "${unknown}"}},
				"count":   json.Number("9007199254740993"),
			},
		},
		{Name: "Attach", Adapter: "other", Request: "attach", Address: "[::1]:65535", Arguments: map[string]any{}},
	}
	if !reflect.DeepEqual(configs, want) {
		t.Fatalf("Load = %#v, want %#v", configs, want)
	}
}

func TestLoadRejectsInvalidTCPConnection(t *testing.T) {
	for _, tc := range []struct {
		name, connection, message string
	}{
		{"not object", `null`, "tcp_connection must be an object"},
		{"missing host", `{"port": 1234}`, "tcp_connection.host"},
		{"string port", `{"host": "localhost", "port": "1234"}`, "tcp_connection.port"},
		{"fractional port", `{"host": "localhost", "port": 1.5}`, "tcp_connection.port"},
		{"zero port", `{"host": "localhost", "port": 0}`, "tcp_connection.port"},
		{"large port", `{"host": "localhost", "port": 65536}`, "tcp_connection.port"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			dir := filepath.Join(root, ".tea")
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			data := `[{"label":"Test","adapter":"test","request":"launch","tcp_connection":` + tc.connection + `}]`
			if err := os.WriteFile(filepath.Join(dir, "debug.json"), []byte(data), 0o600); err != nil {
				t.Fatal(err)
			}
			_, err := Load(root)
			if err == nil || !strings.Contains(err.Error(), tc.message) {
				t.Fatalf("Load error = %v, want %q", err, tc.message)
			}
		})
	}
}

func TestCreateConfig(t *testing.T) {
	root := t.TempDir()
	if err := CreateConfig(root); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, ".tea", "debug.json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != InitialConfig {
		t.Fatalf("created config = %q, want InitialConfig", data)
	}
	configs, err := Load(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(configs) != 0 {
		t.Fatalf("initial configurations = %#v, want none", configs)
	}
	const existing = "user configuration\n"
	if err := os.WriteFile(path, []byte(existing), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := CreateConfig(root); !os.IsExist(err) {
		t.Fatalf("CreateConfig existing file error = %v, want os.ErrExist", err)
	}
	data, err = os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != existing {
		t.Fatalf("existing config changed to %q", data)
	}
}
