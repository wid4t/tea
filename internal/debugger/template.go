package debugger

import (
	"fmt"
	"os"
	"path/filepath"
)

// InitialConfig is an editable JSONC starting point. The example is commented
// out so that the initial file does not assume an adapter is running.
const InitialConfig = `[
  // Uncomment and adapt one example for your debug adapter.
  // ${workspaceFolder} expands to the folder opened in Tea.
  // Local adapters must speak DAP over stdin/stdout:
  // {
  //   "label": "Local application",
  //   "adapter": "my-adapter",
  //   "request": "launch",
  //   "adapter_command": ["my-adapter", "--stdio"],
  //   "program": "${workspaceFolder}/bin/app"
  // }
  // Or connect to an adapter already listening on TCP:
  // {
  //   "label": "TCP application",
  //   "adapter": "my-adapter",
  //   "request": "launch",
  //   "tcp_connection": { "host": "127.0.0.1", "port": 8123 },
  //   "program": "${workspaceFolder}/bin/app"
  // }
]
`

// CreateConfig creates an editable root/.tea/debug.json without overwriting an
// existing file. It creates the .tea directory if needed. Load reads the result.
func CreateConfig(root string) error {
	dir := filepath.Join(root, ".tea")
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	file, err := os.OpenFile(filepath.Join(dir, "debug.json"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
	if err != nil {
		return err
	}
	_, writeErr := file.WriteString(InitialConfig)
	closeErr := file.Close()
	if writeErr != nil {
		return fmt.Errorf("write debug config: %w", writeErr)
	}
	return closeErr
}
