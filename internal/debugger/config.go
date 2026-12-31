// Package debugger implements a TCP Debug Adapter Protocol client.
package debugger

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"tea/internal/keymap"
)

// Config describes a TCP or locally launched DAP adapter.
// Adapter identifies the adapter for DAP initialize. Address is host:port;
// Command runs a local stdio adapter when Address is empty.
// Arguments are sent to the adapter after root substitution.
type Config struct {
	Name      string         `json:"name"`
	Adapter   string         `json:"adapter,omitempty"`
	Address   string         `json:"address"`
	Command   []string       `json:"adapter_command,omitempty"`
	Request   string         `json:"request"`
	Arguments map[string]any `json:"arguments"`
}

// Load reads root/.tea/debug.json. It accepts either an array of configurations
// or the legacy object with a configurations array. Array entries use label,
// adapter, request and either tcp_connection (host and numeric port) or
// adapter_command (executable and arguments for a stdio DAP adapter); other
// fields are DAP launch/attach arguments. Legacy name, address and arguments
// are supported.
// JSONC comments and trailing commas are accepted. In string values,
// ${workspaceFolder} and ${root} expand to the absolute Tea root directory;
// root is the folder supplied by the caller, not necessarily a Git root.
// Unknown variables are left unchanged. Config paths are not otherwise resolved.
func Load(root string) ([]Config, error) {
	root, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(filepath.Join(root, ".tea", "debug.json"))
	if err != nil {
		return nil, err
	}
	decoder := json.NewDecoder(bytes.NewReader(keymap.StripJSONC(data)))
	decoder.UseNumber()
	var document any
	if err := decoder.Decode(&document); err != nil {
		return nil, fmt.Errorf("debug config: %w", err)
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		if err == nil {
			return nil, fmt.Errorf("debug config: multiple JSON values")
		}
		return nil, fmt.Errorf("debug config: %w", err)
	}
	if object, ok := document.(map[string]any); ok {
		document = object["configurations"]
	}
	entries, ok := document.([]any)
	if !ok {
		return nil, fmt.Errorf("debug config: expected an array or a configurations array")
	}
	configs := make([]Config, 0, len(entries))
	for i, entry := range entries {
		object, ok := entry.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("debug config %d: expected an object", i)
		}
		object = expandValue(object, root).(map[string]any)
		c, err := parseConfig(object)
		if err != nil {
			return nil, fmt.Errorf("debug config %d: %w", i, err)
		}
		configs = append(configs, c)
	}
	return configs, nil
}

func parseConfig(object map[string]any) (Config, error) {
	var c Config
	readString := func(key string) (string, error) {
		value, exists := object[key]
		if !exists {
			return "", nil
		}
		s, ok := value.(string)
		if !ok {
			return "", fmt.Errorf("%s must be a string", key)
		}
		return s, nil
	}
	var err error
	if c.Name, err = readString("label"); err != nil {
		return c, err
	}
	name, err := readString("name")
	if err != nil {
		return c, err
	}
	if _, label := object["label"]; label {
		if _, legacy := object["name"]; legacy {
			return c, fmt.Errorf("label and name cannot both be specified")
		}
	} else {
		c.Name = name
	}
	if c.Adapter, err = readString("adapter"); err != nil {
		return c, err
	}
	if c.Request, err = readString("request"); err != nil {
		return c, err
	}
	if c.Address, err = readString("address"); err != nil {
		return c, err
	}
	if command, exists := object["adapter_command"]; exists {
		entries, ok := command.([]any)
		if !ok || len(entries) == 0 {
			return c, fmt.Errorf("adapter_command must be a non-empty array of strings")
		}
		for _, entry := range entries {
			arg, ok := entry.(string)
			if !ok {
				return c, fmt.Errorf("adapter_command must be a non-empty array of strings")
			}
			c.Command = append(c.Command, arg)
		}
	}
	if tcp, exists := object["tcp_connection"]; exists {
		if _, legacy := object["address"]; legacy {
			return c, fmt.Errorf("address and tcp_connection cannot both be specified")
		}
		connection, ok := tcp.(map[string]any)
		if !ok {
			return c, fmt.Errorf("tcp_connection must be an object")
		}
		host, ok := connection["host"].(string)
		if !ok || host == "" {
			return c, fmt.Errorf("tcp_connection.host must be a non-empty string")
		}
		port, ok := connection["port"].(json.Number)
		if !ok {
			return c, fmt.Errorf("tcp_connection.port must be an integer")
		}
		n, err := strconv.Atoi(port.String())
		if err != nil || n < 1 || n > 65535 {
			return c, fmt.Errorf("tcp_connection.port must be an integer between 1 and 65535")
		}
		c.Address = net.JoinHostPort(host, strconv.Itoa(n))
	}
	c.Arguments = make(map[string]any)
	if arguments, exists := object["arguments"]; exists {
		values, ok := arguments.(map[string]any)
		if !ok {
			return c, fmt.Errorf("arguments must be an object")
		}
		for k, v := range values {
			c.Arguments[k] = v
		}
	}
	for k, v := range object {
		switch k {
		case "label", "name", "adapter", "request", "tcp_connection", "address", "adapter_command", "arguments":
			continue
		}
		if _, exists := c.Arguments[k]; exists {
			return c, fmt.Errorf("duplicate launch argument %q", k)
		}
		c.Arguments[k] = v
	}
	return c, c.Validate()
}

func expand(s, root string) string {
	return strings.NewReplacer("${workspaceFolder}", root, "${root}", root).Replace(s)
}

func expandValue(v any, root string) any {
	switch v := v.(type) {
	case string:
		return expand(v, root)
	case []any:
		for i := range v {
			v[i] = expandValue(v[i], root)
		}
	case map[string]any:
		for k, value := range v {
			v[k] = expandValue(value, root)
		}
	}
	return v
}

// Validate checks the transport and DAP request type.
func (c Config) Validate() error {
	if c.Address != "" && len(c.Command) != 0 {
		return fmt.Errorf("choose either tcp_connection/address or adapter_command")
	}
	if c.Address == "" {
		if len(c.Command) == 0 || strings.TrimSpace(c.Command[0]) == "" {
			return fmt.Errorf("tcp_connection or adapter_command is required")
		}
	} else {
		host, port, err := net.SplitHostPort(c.Address)
		if err != nil || strings.TrimSpace(host) == "" || strings.ContainsAny(host, " \t\r\n") {
			return fmt.Errorf("invalid TCP address %q: expected host:port", c.Address)
		}
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 || strings.Trim(port, "0123456789") != "" {
			return fmt.Errorf("invalid TCP port in %q", c.Address)
		}
	}
	if c.Request != "launch" && c.Request != "attach" {
		return fmt.Errorf("request must be launch or attach")
	}
	return nil
}
