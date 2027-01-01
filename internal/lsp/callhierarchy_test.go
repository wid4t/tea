package lsp

import (
	"encoding/json"
	"testing"
)

func TestCallHierarchyURIMapping(t *testing.T) {
	mappings := []PathMapping{{ClientURI: "file:///work", ServerURI: "file:///server"}}
	item := CallHierarchyItem{Name: "f", Kind: 12, URI: "file:///work/f.go", Data: json.RawMessage(`{"uri":"file:///work/opaque","number":9007199254740993}`)}
	params := mapParameterValues("callHierarchy/incomingCalls", map[string]any{"item": item}, mappings)
	raw, err := json.Marshal(params)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"item":{"name":"f","kind":12,"uri":"file:///server/f.go","range":{"start":{"line":0,"character":0},"end":{"line":0,"character":0}},"selectionRange":{"start":{"line":0,"character":0},"end":{"line":0,"character":0}},"data":{"uri":"file:///work/opaque","number":9007199254740993}}}`
	if normalizedJSON(t, raw) != normalizedJSON(t, json.RawMessage(want)) {
		t.Fatalf("request: %s", raw)
	}
	for _, method := range []string{"callHierarchy/incomingCalls", "callHierarchy/outgoingCalls"} {
		got, err := json.Marshal(mapParameterValues(method, map[string]any{"item": item}, mappings))
		if err != nil || normalizedJSON(t, got) != normalizedJSON(t, json.RawMessage(want)) {
			t.Fatalf("%s: %s, %v", method, got, err)
		}
	}
	cases := []struct{ method, input, want string }{
		{"textDocument/prepareCallHierarchy", `[{"uri":"file:///server/f.go","data":{"uri":"file:///server/opaque"}}]`, `[{"uri":"file:///work/f.go","data":{"uri":"file:///server/opaque"}}]`},
		{"callHierarchy/incomingCalls", `[{"from":{"uri":"file:///server/f.go","data":{"uri":"file:///server/opaque"}},"fromRanges":[]}]`, `[{"from":{"uri":"file:///work/f.go","data":{"uri":"file:///server/opaque"}},"fromRanges":[]}]`},
		{"callHierarchy/outgoingCalls", `[{"to":{"uri":"file:///server/f.go","data":{"uri":"file:///server/opaque"}},"fromRanges":[]}]`, `[{"to":{"uri":"file:///work/f.go","data":{"uri":"file:///server/opaque"}},"fromRanges":[]}]`},
	}
	for _, tc := range cases {
		got := mapResult(tc.method, json.RawMessage(tc.input), mappings, false)
		if normalizedJSON(t, got) != normalizedJSON(t, json.RawMessage(tc.want)) {
			t.Errorf("%s: %s", tc.method, got)
		}
	}
	got := mapParams("textDocument/prepareCallHierarchy", json.RawMessage(`{"textDocument":{"uri":"file:///work/f.go"}}`), mappings, true)
	if normalizedJSON(t, got) != normalizedJSON(t, json.RawMessage(`{"textDocument":{"uri":"file:///server/f.go"}}`)) {
		t.Fatalf("prepare: %s", got)
	}
}
