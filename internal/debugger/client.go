package debugger

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
)

const maxMessage = 16 << 20

// Event contains a DAP event and its unmodified body.
type Event struct {
	Name string
	Body json.RawMessage
}

// ResponseError reports a failed DAP response, including adapter details.
type ResponseError struct {
	Command string
	Message string
	Body    json.RawMessage
}

func (e *ResponseError) Error() string {
	message := e.Message
	var body struct {
		Error struct {
			Format    string            `json:"format"`
			Variables map[string]string `json:"variables"`
		} `json:"error"`
	}
	if json.Unmarshal(e.Body, &body) == nil && body.Error.Format != "" {
		detail := body.Error.Format
		for key, value := range body.Error.Variables {
			detail = strings.ReplaceAll(detail, "{"+key+"}", value)
		}
		if detail != message {
			message += ": " + detail
		}
	}
	return fmt.Sprintf("dap %s: %s", e.Command, message)
}

type message struct {
	Seq        int             `json:"seq"`
	Type       string          `json:"type"`
	RequestSeq int             `json:"request_seq,omitempty"`
	Command    string          `json:"command,omitempty"`
	Success    *bool           `json:"success,omitempty"`
	Message    string          `json:"message,omitempty"`
	Event      string          `json:"event,omitempty"`
	Arguments  any             `json:"arguments,omitempty"`
	Body       json.RawMessage `json:"body,omitempty"`
}

type result struct {
	msg message
	err error
}

// Client is a concurrent DAP connection. Events must be consumed until Close;
// they are queued in memory if the consumer is slow. Events closes on shutdown.
type Client struct {
	conn        io.ReadWriteCloser
	writeMu     sync.Mutex
	mu          sync.Mutex
	seq         int
	started     bool
	pending     map[int]chan result
	err         error
	done        chan struct{}
	initialized chan struct{}
	initOnce    sync.Once
	events      chan Event
	eventMu     sync.Mutex
	queue       []Event
	wake        chan struct{}
}

// Dial connects to an already-running TCP debug adapter. It does not start a
// process or perform the DAP handshake. Call Start after connecting.
func Dial(ctx context.Context, config Config) (*Client, error) {
	if err := config.Validate(); err != nil {
		return nil, err
	}
	if config.Address == "" {
		return nil, errors.New("TCP address required; use StartLocal for adapter_command")
	}
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", config.Address)
	if err != nil {
		return nil, err
	}
	return newClient(conn), nil
}

func newClient(conn io.ReadWriteCloser) *Client {
	c := &Client{conn: conn, pending: make(map[int]chan result), done: make(chan struct{}), initialized: make(chan struct{}), events: make(chan Event), wake: make(chan struct{}, 1)}
	go c.readLoop()
	go c.dispatchEvents()
	return c
}

// Events returns the single-consumer stream of all adapter events.
func (c *Client) Events() <-chan Event { return c.events }

// Done closes when the connection terminates. Err reports the cause.
func (c *Client) Done() <-chan struct{} { return c.done }

// Err returns the connection failure, or nil while connected.
func (c *Client) Err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.err
}

// Close closes the transport and fails outstanding requests. To terminate a
// debug session cleanly, send disconnect before closing.
func (c *Client) Close() error {
	c.shutdown(io.EOF)
	return nil
}

func (c *Client) shutdown(err error) {
	c.mu.Lock()
	if c.err != nil {
		c.mu.Unlock()
		return
	}
	c.err = err
	close(c.done)
	for _, ch := range c.pending {
		ch <- result{err: err}
	}
	c.pending = make(map[int]chan result)
	c.mu.Unlock()
	_ = c.conn.Close()
}

func (c *Client) send(m message) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	c.mu.Lock()
	if c.err != nil {
		err := c.err
		c.mu.Unlock()
		return err
	}
	c.seq++
	m.Seq = c.seq
	c.mu.Unlock()
	data, err := json.Marshal(m)
	if err != nil {
		return err
	}
	if len(data) > maxMessage {
		return errors.New("dap message exceeds size limit")
	}
	frame := fmt.Appendf(nil, "Content-Length: %d\r\n\r\n", len(data))
	frame = append(frame, data...)
	for len(frame) > 0 {
		n, err := c.conn.Write(frame)
		if err != nil {
			c.shutdown(err)
			return err
		}
		if n == 0 {
			c.shutdown(io.ErrShortWrite)
			return io.ErrShortWrite
		}
		frame = frame[n:]
	}
	return nil
}

// Request sends an arbitrary DAP request. result, when non-nil, receives the
// response body. Context cancellation stops waiting but does not send DAP cancel.
func (c *Client) Request(ctx context.Context, command string, arguments any, out any) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	// Serialize sequence assignment, pending registration, and writes together.
	c.writeMu.Lock()
	c.mu.Lock()
	if c.err != nil {
		err := c.err
		c.mu.Unlock()
		c.writeMu.Unlock()
		return err
	}
	c.seq++
	seq := c.seq
	ch := make(chan result, 1)
	c.pending[seq] = ch
	c.mu.Unlock()
	data, err := json.Marshal(message{Seq: seq, Type: "request", Command: command, Arguments: arguments})
	if err == nil && len(data) > maxMessage {
		err = errors.New("dap message exceeds size limit")
	}
	if err == nil {
		frame := fmt.Appendf(nil, "Content-Length: %d\r\n\r\n", len(data))
		frame = append(frame, data...)
		for len(frame) > 0 {
			var n int
			n, err = c.conn.Write(frame)
			if err != nil {
				break
			}
			if n == 0 {
				err = io.ErrShortWrite
				break
			}
			frame = frame[n:]
		}
		if err != nil {
			c.shutdown(err)
		}
	}
	c.writeMu.Unlock()
	if err != nil {
		c.mu.Lock()
		delete(c.pending, seq)
		c.mu.Unlock()
		return err
	}
	select {
	case r := <-ch:
		if r.err != nil {
			return r.err
		}
		if r.msg.Success == nil || !*r.msg.Success {
			return &ResponseError{Command: command, Message: r.msg.Message, Body: r.msg.Body}
		}
		if out != nil && len(r.msg.Body) > 0 {
			if err := json.Unmarshal(r.msg.Body, out); err != nil {
				return fmt.Errorf("dap %s response: %w", command, err)
			}
		}
		return nil
	case <-ctx.Done():
		c.mu.Lock()
		delete(c.pending, seq)
		c.mu.Unlock()
		return ctx.Err()
	}
}

func readFrame(r *bufio.Reader) ([]byte, error) {
	length := -1
	total := 0
	for {
		line, err := r.ReadSlice('\n')
		if err != nil {
			return nil, fmt.Errorf("dap header: %w", err)
		}
		total += len(line)
		if total > 8192 {
			return nil, errors.New("dap header too large")
		}
		if len(line) < 2 || line[len(line)-2] != '\r' {
			return nil, errors.New("invalid dap header line")
		}
		text := string(line[:len(line)-2])
		if text == "" {
			break
		}
		name, value, ok := strings.Cut(text, ":")
		if !ok {
			return nil, errors.New("invalid dap header")
		}
		if strings.EqualFold(name, "Content-Length") {
			if length != -1 {
				return nil, errors.New("duplicate Content-Length")
			}
			value = strings.TrimSpace(value)
			if value == "" || strings.Trim(value, "0123456789") != "" {
				return nil, errors.New("invalid Content-Length")
			}
			length, err = strconv.Atoi(value)
			if err != nil || length <= 0 || length > maxMessage {
				return nil, errors.New("invalid Content-Length")
			}
		}
	}
	if length < 0 {
		return nil, errors.New("missing Content-Length")
	}
	data := make([]byte, length)
	_, err := io.ReadFull(r, data)
	return data, err
}

func (c *Client) readLoop() {
	r := bufio.NewReader(c.conn)
	for {
		data, err := readFrame(r)
		if err != nil {
			c.shutdown(err)
			return
		}
		var m message
		if err := json.Unmarshal(data, &m); err != nil {
			c.shutdown(fmt.Errorf("dap message: %w", err))
			return
		}
		switch m.Type {
		case "response":
			c.mu.Lock()
			ch := c.pending[m.RequestSeq]
			delete(c.pending, m.RequestSeq)
			c.mu.Unlock()
			if ch != nil {
				ch <- result{msg: m}
			}
		case "event":
			if m.Event == "initialized" {
				c.initOnce.Do(func() { close(c.initialized) })
			}
			c.eventMu.Lock()
			c.queue = append(c.queue, Event{Name: m.Event, Body: m.Body})
			c.eventMu.Unlock()
			select {
			case c.wake <- struct{}{}:
			default:
			}
		case "request":
			// Reverse requests are not supported; respond rather than deadlock the adapter.
			go func(m message) {
				success := false
				_ = c.send(message{Type: "response", RequestSeq: m.Seq, Command: m.Command, Success: &success, Message: "reverse requests are not supported"})
			}(m)
		default:
			c.shutdown(fmt.Errorf("unknown dap message type %q", m.Type))
			return
		}
	}
}

func (c *Client) dispatchEvents() {
	defer close(c.events)
	for {
		c.eventMu.Lock()
		if len(c.queue) != 0 {
			e := c.queue[0]
			c.queue[0] = Event{}
			c.queue = c.queue[1:]
			c.eventMu.Unlock()
			select {
			case c.events <- e:
			case <-c.done:
				return
			}
			continue
		}
		c.eventMu.Unlock()
		select {
		case <-c.wake:
		case <-c.done:
			return
		}
	}
}
