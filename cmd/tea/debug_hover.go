package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/egoist/mygo/ui"

	"tea/internal/debugger"
	"tea/internal/highlight"
)

// debugHoverExpression limits automatic evaluation to a single identifier.
func debugHoverExpression(s string) bool {
	for i, r := range s {
		if r != '_' && !unicode.IsLetter(r) && (i == 0 || !unicode.IsDigit(r)) {
			return false
		}
	}
	return s != ""
}

func (a *app) askDebugHover(d *editor, rest *pointerHover) {
	p, s := &a.debug, a.debug.session
	if s == nil || s.client == nil || !p.stopped || p.resuming || !p.frameSelected {
		return
	}
	expression := d.buf.Snapshot().Slice(rest.word[0], rest.word[1])
	if !debugHoverExpression(expression) {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	rest.ctx, rest.cancel = ctx, cancel
	revision, frame, word, version, picks := p.revision, p.frameID, rest.word, d.buf.Version(), a.picksOpened
	go func() {
		request, done := context.WithTimeout(ctx, 5*time.Second)
		defer done()
		var result struct {
			Value            string `json:"result"`
			Type             string `json:"type"`
			Reference        int    `json:"variablesReference"`
			NamedVariables   *int   `json:"namedVariables"`
			IndexedVariables *int   `json:"indexedVariables"`
		}
		err := s.client.Request(request, "evaluate", map[string]any{"expression": expression, "context": "hover", "frameId": frame}, &result)
		a.post(func() {
			if err != nil || ctx.Err() != nil || a.debug.session != s || !a.debug.stopped || a.debug.resuming || a.debug.revision != revision || a.rest.ctx != ctx || a.rest.ed != d || a.rest.word != word || d.buf.Version() != version || a.picksOpened != picks {
				return
			}
			if h := a.hover; h != nil && !h.auto && !a.staleHover(h) {
				return
			}
			h := newHoverCard(d, "", nil, word[0])
			h.auto, h.debugSession, h.debugRevision = true, s, revision
			h.debug = &debugVariable{Name: expression, Value: result.Value, Type: result.Type, Reference: result.Reference, NamedVariables: result.NamedVariables, IndexedVariables: result.IndexedVariables}
			a.hover = h
			a.invalidate()
		})
	}()
}

func (a *app) debugHoverToggle(h *hoverCard, node *debugVariable) {
	node.open = !node.open
	if !node.open || node.loaded || node.loading || node.Reference == 0 || a.rest.ctx == nil {
		return
	}
	node.loading = true
	ctx, s := a.rest.ctx, h.debugSession
	go func() {
		request, done := context.WithTimeout(ctx, 5*time.Second)
		defer done()
		var result struct {
			Variables []debugVariable `json:"variables"`
		}
		err := s.client.Variables(request, node.Reference, &result)
		a.post(func() {
			if ctx.Err() != nil || a.rest.ctx != ctx || a.hover != h || a.staleHover(h) {
				return
			}
			node.loading = false
			if err == nil {
				node.loaded = true
				for i := range result.Variables {
					node.children = append(node.children, &result.Variables[i])
				}
			} else {
				node.open = false
			}
			a.invalidate()
		})
	}()
}

// Limit synchronous formatting and lexing during UI frames for large adapter values.
const debugHoverJSONMax = 64 << 10

func debugHoverJSON(value string) (string, bool) {
	if len(value) > debugHoverJSONMax {
		return value, false
	}
	return debugFormatJSON(value)
}

func debugFormatJSON(value string) (string, bool) {
	if !json.Valid([]byte(value)) {
		return value, false
	}
	var out bytes.Buffer
	if err := json.Indent(&out, []byte(value), "", "  "); err != nil {
		return value, false
	}
	return out.String(), true
}

// debugCopyValue formats JSON when possible and keeps other adapter values as-is.
func debugCopyValue(value string) string {
	if formatted, valid := debugFormatJSON(value); valid {
		return formatted
	}
	return value
}

const (
	debugCopyMaxDepth = 32
	debugCopyMaxNodes = 10000
)

type debugCopyState struct {
	nodes int
	path  map[int]bool
}

type debugObjectField struct {
	name  string
	value any
}

// debugObject preserves struct field order in copied JSON.
type debugObject []debugObjectField

func (o debugObject) MarshalJSON() ([]byte, error) {
	var out bytes.Buffer
	out.WriteByte('{')
	for i, field := range o {
		if i > 0 {
			out.WriteByte(',')
		}
		name, err := json.Marshal(field.name)
		if err != nil {
			return nil, err
		}
		value, err := json.Marshal(field.value)
		if err != nil {
			return nil, err
		}
		out.Write(name)
		out.WriteByte(':')
		out.Write(value)
	}
	out.WriteByte('}')
	return out.Bytes(), nil
}

// copyDebugHoverValue loads the complete variable tree before writing JSON to
// the clipboard, instead of copying the adapter's possibly truncated summary.
func (a *app) copyDebugHoverValue(h *hoverCard) {
	if h.debug == nil || h.debugCopying {
		return
	}
	root, s := h.debug, h.debugSession
	if s == nil || s.client == nil || root.Reference == 0 {
		a.services.WriteClipboard(debugCopyValue(root.Value))
		return
	}
	h.debugCopying = true
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		value, err := debugCopyFullValue(ctx, s.client, root)
		a.post(func() {
			h.debugCopying = false
			if err != nil {
				a.showDebugError("Copy debug value: " + err.Error())
			} else {
				a.services.WriteClipboard(value)
			}
			a.invalidate()
		})
	}()
}

func debugCopyFullValue(ctx context.Context, client *debugger.Client, root *debugVariable) (string, error) {
	if root.Reference == 0 {
		return debugCopyValue(root.Value), nil
	}
	value, err := debugCopyNode(ctx, client, root, &debugCopyState{path: make(map[int]bool)}, 0)
	if err != nil {
		return "", err
	}
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return "", fmt.Errorf("encode debug value: %w", err)
	}
	return string(data), nil
}

func debugCopyNode(ctx context.Context, client *debugger.Client, node *debugVariable, state *debugCopyState, depth int) (any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if node.Reference == 0 {
		return debugCopyScalar(node.Value), nil
	}
	if depth >= debugCopyMaxDepth {
		return nil, fmt.Errorf("debug value exceeds %d nested levels", debugCopyMaxDepth)
	}
	if state.path[node.Reference] {
		return node.Value, nil
	}
	if state.nodes >= debugCopyMaxNodes {
		return nil, fmt.Errorf("debug value exceeds %d variables", debugCopyMaxNodes)
	}
	state.path[node.Reference] = true
	defer delete(state.path, node.Reference)
	children, err := debugFetchVariables(ctx, client, node)
	if err != nil {
		return nil, err
	}
	if len(children) == 0 {
		return debugCopyScalar(node.Value), nil
	}
	if state.nodes+len(children) > debugCopyMaxNodes {
		return nil, fmt.Errorf("debug value exceeds %d variables", debugCopyMaxNodes)
	}
	state.nodes += len(children)
	if debugCopyIsArray(node, children) {
		values := make([]any, 0, len(children))
		for _, child := range children {
			value, err := debugCopyNode(ctx, client, child, state, depth+1)
			if err != nil {
				return nil, err
			}
			values = append(values, value)
		}
		return values, nil
	}
	object := make(debugObject, 0, len(children))
	for _, child := range children {
		value, err := debugCopyNode(ctx, client, child, state, depth+1)
		if err != nil {
			return nil, err
		}
		object = append(object, debugObjectField{name: child.Name, value: value})
	}
	return object, nil
}

func debugFetchVariables(ctx context.Context, client *debugger.Client, node *debugVariable) ([]*debugVariable, error) {
	expected, known := 0, false
	if node.NamedVariables != nil {
		expected += *node.NamedVariables
		known = true
	}
	if node.IndexedVariables != nil {
		expected += *node.IndexedVariables
		known = true
	}
	args := map[string]any{"variablesReference": node.Reference}
	if known && expected > 0 {
		args["start"], args["count"] = 0, expected
	}
	var result struct {
		Variables []*debugVariable `json:"variables"`
	}
	if err := client.Request(ctx, "variables", args, &result); err != nil {
		return nil, err
	}
	all := result.Variables
	if !known || len(all) >= expected {
		return all, nil
	}
	for len(all) < expected {
		pageArgs := map[string]any{"variablesReference": node.Reference, "start": len(all), "count": expected - len(all)}
		result.Variables = nil
		if err := client.Request(ctx, "variables", pageArgs, &result); err != nil {
			return nil, err
		}
		if len(result.Variables) == 0 {
			break
		}
		if len(all) > 0 && debugSameVariable(result.Variables[0], all[0]) {
			return nil, fmt.Errorf("adapter did not paginate variables, got %d of %d", len(all), expected)
		}
		all = append(all, result.Variables...)
	}
	if len(all) < expected {
		return nil, fmt.Errorf("adapter returned %d of %d variables", len(all), expected)
	}
	return all, nil
}

func debugSameVariable(a, b *debugVariable) bool {
	return a != nil && b != nil && a.Name == b.Name && a.Value == b.Value && a.Reference == b.Reference
}

func debugCopyScalar(value string) any {
	text := strings.TrimSpace(value)
	if text == "" {
		return value
	}
	if text == "nil" || text == "<nil>" {
		return nil
	}
	var result any
	if err := json.Unmarshal([]byte(text), &result); err == nil {
		return result
	}
	return value
}

func debugCopyIsArray(node *debugVariable, children []*debugVariable) bool {
	if node.NamedVariables != nil && *node.NamedVariables == 0 && node.IndexedVariables != nil && *node.IndexedVariables > 0 {
		return true
	}
	if node.NamedVariables != nil && *node.NamedVariables > 0 {
		return false
	}
	if len(children) == 0 {
		return false
	}
	for i, child := range children {
		index, ok := debugCopyIndex(child.Name)
		if !ok || index != i {
			return false
		}
	}
	return true
}

func debugCopyIndex(name string) (int, bool) {
	s := strings.TrimSpace(name)
	s = strings.TrimPrefix(s, "[")
	s = strings.TrimSuffix(s, "]")
	n, err := strconv.Atoi(s)
	if err != nil || n < 0 {
		return 0, false
	}
	return n, true
}

func (a *app) debugHoverSpans(value string) []ui.Span {
	text, valid := debugHoverJSON(value)
	if !valid {
		return []ui.Span{{Text: value, Color: a.pal.text}}
	}
	var spans []ui.Span
	for i, line := range highlight.Lex(highlight.Lexer("value.json"), text) {
		if i > 0 {
			spans = append(spans, ui.Span{Text: "\n", Color: a.pal.text})
		}
		runes := []rune(line.Text)
		at := 0
		for _, token := range line.Tokens {
			if token.Start > at {
				spans = append(spans, ui.Span{Text: string(runes[at:token.Start]), Color: a.pal.text})
			}
			color := a.pal.syntax[token.Kind]
			if color.A == 0 {
				color = a.pal.text
			}
			spans = append(spans, ui.Span{Text: string(runes[token.Start:token.End]), Color: color})
			at = token.End
		}
		if at < len(runes) {
			spans = append(spans, ui.Span{Text: string(runes[at:]), Color: a.pal.text})
		}
	}
	return spans
}

func (a *app) debugHoverView(c *ui.Context, h *hoverCard) {
	color := func(kind highlight.Kind) ui.Color {
		if v := a.pal.syntax[kind]; v.A != 0 {
			return v
		}
		return a.pal.text
	}
	var show func(*debugVariable, string, int)
	show = func(node *debugVariable, key string, depth int) {
		row := ui.Row(c.Key(key)).FillWidth().AlignItems(ui.Start)
		if row.Hovered() {
			row.Background(a.pal.hover)
		}
		row.Children(func() {
			if depth > 0 {
				ui.Box(c).Width(float32(min(depth, 8) * 12)).Shrink(0)
			}
			if node.Reference != 0 {
				arrow := "▸"
				if node.open {
					arrow = "▾"
				}
				b := ui.ButtonBase(c.Key(key+"-toggle")).Label(node.Name).Padding(2, 4).Shrink(0)
				b.Children(func() { ui.Text(c, arrow).FontSize(12).TextColor(a.pal.text) })
				if b.Clicked() {
					a.debugHoverToggle(h, node)
					a.invalidate()
				}
			} else {
				ui.Box(c).Width(17).Shrink(0)
			}
			spans := []ui.Span{{Text: node.Name, Color: color(highlight.Attribute)}, {Text: ": ", Color: a.pal.text}}
			spans = append(spans, a.debugHoverSpans(node.Value)...)
			if node.Type != "" {
				spans = append(spans, ui.Span{Text: "  " + node.Type, Color: color(highlight.Type)})
			}
			if node.Reference != 0 {
				if node.NamedVariables != nil {
					spans = append(spans, ui.Span{Text: fmt.Sprintf("  %d named", *node.NamedVariables), Color: color(highlight.Comment)})
				}
				if node.IndexedVariables != nil {
					spans = append(spans, ui.Span{Text: fmt.Sprintf("  %d indexed", *node.IndexedVariables), Color: color(highlight.Comment)})
				}
			}
			if node.loading {
				spans = append(spans, ui.Span{Text: " …", Color: a.pal.text})
			}
			ui.RichText(c.Key(key+"-value"), spans...).FontSize(12).TextColor(a.pal.text).Shrink(1).MinWidth(0).Selectable()
		})
		if node.open {
			for i, child := range node.children {
				show(child, fmt.Sprintf("%s-%d", key, i), depth+1)
			}
		}
	}
	ui.Column(c.Key("debug-hover-values")).Padding(6, 8).Children(func() { show(h.debug, "debug-hover-root", 0) })
}
