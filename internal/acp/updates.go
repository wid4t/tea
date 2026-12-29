package acp

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
)

const updateEnvelopePrefix = "tea-acp-raw-update:"

// updateReader carries the original update through the SDK's ordered notification
// dispatcher, whose typed union otherwise discards unknown variants and fields.
type updateReader struct {
	scanner *bufio.Scanner
	pending []byte
}

func newUpdateReader(r io.Reader) io.Reader {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 1024*1024), 10*1024*1024)
	return &updateReader{scanner: scanner}
}

func (r *updateReader) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if len(r.pending) == 0 {
		if !r.scanner.Scan() {
			if err := r.scanner.Err(); err != nil {
				return 0, err
			}
			return 0, io.EOF
		}
		line := r.scanner.Bytes()
		var message struct {
			Method string          `json:"method"`
			ID     json.RawMessage `json:"id"`
			Params struct {
				SessionID string          `json:"sessionId"`
				Update    json.RawMessage `json:"update"`
			} `json:"params"`
		}
		if json.Unmarshal(line, &message) == nil && message.Method == "session/update" && (len(message.ID) == 0 || bytes.Equal(message.ID, []byte("null"))) && message.Params.SessionID != "" && json.Valid(message.Params.Update) && len(message.Params.Update) > 0 && message.Params.Update[0] == '{' {
			wrapped := struct {
				JSONRPC string `json:"jsonrpc"`
				Method  string `json:"method"`
				Params  any    `json:"params"`
			}{"2.0", "session/update", map[string]any{
				"sessionId": message.Params.SessionID,
				"update": map[string]any{
					"sessionUpdate": "agent_message_chunk",
					"content":       map[string]string{"type": "text", "text": updateEnvelopePrefix + string(message.Params.Update)},
				},
			}}
			if data, err := json.Marshal(wrapped); err == nil {
				line = data
			}
		}
		r.pending = append(append([]byte(nil), line...), '\n')
	}
	n := copy(p, r.pending)
	r.pending = r.pending[n:]
	return n, nil
}
