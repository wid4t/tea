package debugger

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
)

// localTransport speaks DAP over the adapter's stdin and stdout.
// Closing it also reaps the adapter process.
type localTransport struct {
	in     io.WriteCloser
	out    io.ReadCloser
	cmd    *exec.Cmd
	waited <-chan struct{}
}

func (t *localTransport) Read(p []byte) (int, error)  { return t.out.Read(p) }
func (t *localTransport) Write(p []byte) (int, error) { return t.in.Write(p) }
func (t *localTransport) Close() error {
	_ = t.in.Close()
	_ = t.cmd.Process.Kill()
	<-t.waited
	return t.out.Close()
}

// StartLocal launches a stdio DAP adapter in root. ctx must live for the
// entire debug session, not just the initialize timeout.
func StartLocal(ctx context.Context, config Config, root string) (*Client, error) {
	if err := config.Validate(); err != nil {
		return nil, err
	}
	if len(config.Command) == 0 {
		return nil, fmt.Errorf("adapter_command is required for a local adapter")
	}
	cmd := exec.CommandContext(ctx, config.Command[0], config.Command[1:]...)
	cmd.Dir = root
	cmd.Stderr = os.Stderr
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("adapter stdin: %w", err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		_ = in.Close()
		return nil, fmt.Errorf("adapter stdout: %w", err)
	}
	if err := cmd.Start(); err != nil {
		_ = in.Close()
		_ = out.Close()
		return nil, fmt.Errorf("start debug adapter %q: %w", config.Command[0], err)
	}
	waited := make(chan struct{})
	c := newClient(&localTransport{in: in, out: out, cmd: cmd, waited: waited})
	go func() {
		err := cmd.Wait()
		close(waited)
		if err == nil {
			err = io.EOF
		}
		c.shutdown(err)
	}()
	return c, nil
}
