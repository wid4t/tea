package main

import (
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"strings"
	"unicode/utf8"

	"tea/internal/lsp"
)

const (
	goFieldCallLimit   = 100
	goFieldSourceLimit = 2 << 20
)

// goFieldOffset converts an LSP position without accepting half of a surrogate pair.
func goFieldOffset(text string, pos lsp.Position) (int, bool) {
	if pos.Line < 0 || pos.Character < 0 {
		return 0, false
	}
	start := 0
	for line := 0; line < pos.Line; line++ {
		i := strings.IndexByte(text[start:], '\n')
		if i < 0 {
			return 0, false
		}
		start += i + 1
	}
	units := 0
	for i := start; i < len(text); {
		if units == pos.Character {
			return i, true
		}
		if text[i] == '\n' || text[i] == '\r' {
			return 0, false
		}
		r, size := utf8.DecodeRuneInString(text[i:])
		if r == utf8.RuneError && size == 1 {
			return 0, false
		}
		if r > 0xffff {
			units += 2
		} else {
			units++
		}
		if units > pos.Character {
			return 0, false
		}
		i += size
	}
	return len(text), units == pos.Character
}

func goFieldPosition(text string, offset int) lsp.Position {
	var pos lsp.Position
	for _, r := range text[:offset] {
		if r == '\n' {
			pos.Line++
			pos.Character = 0
		} else if r > 0xffff {
			pos.Character += 2
		} else {
			pos.Character++
		}
	}
	return pos
}

type goFieldCandidate struct {
	name string
	span lsp.Range
}

func goFieldCandidates(ctx context.Context, text string, at lsp.Position) []goFieldCandidate {
	if len(text) > goFieldSourceLimit || ctx.Err() != nil {
		return nil
	}
	offset, ok := goFieldOffset(text, at)
	if !ok {
		return nil
	}
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "", text, 0)
	if err != nil {
		return nil
	}
	tf := fset.File(file.Pos())
	pos := tf.Pos(offset)
	var body *ast.BlockStmt
	var enclosing ast.Node
	ast.Inspect(file, func(n ast.Node) bool {
		if n == nil || ctx.Err() != nil {
			return false
		}
		if pos < n.Pos() || pos >= n.End() {
			return false
		}
		switch n := n.(type) {
		case *ast.FuncDecl:
			if n.Body != nil {
				enclosing, body = n, n.Body
			}
		case *ast.FuncLit:
			enclosing, body = n, n.Body
		}
		return true
	})
	if enclosing == nil || body == nil {
		return nil
	}
	var calls []goFieldCandidate
	ast.Inspect(body, func(n ast.Node) bool {
		if n == nil || ctx.Err() != nil || len(calls) >= goFieldCallLimit {
			return false
		}
		// Calls inside closures belong to their own enclosing function.
		if _, ok := n.(*ast.FuncLit); ok {
			return false
		}
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		start, end := tf.Offset(sel.Sel.Pos()), tf.Offset(sel.Sel.End())
		calls = append(calls, goFieldCandidate{sel.Sel.Name, lsp.Range{Start: goFieldPosition(text, start), End: goFieldPosition(text, end)}})
		return true
	})
	return calls
}

func goIsFuncField(ctx context.Context, text string, at lsp.Position, name string) bool {
	if len(text) > goFieldSourceLimit || ctx.Err() != nil {
		return false
	}
	offset, ok := goFieldOffset(text, at)
	if !ok {
		return false
	}
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "", text, 0)
	if err != nil {
		return false
	}
	tf := fset.File(file.Pos())
	pos := tf.Pos(offset)
	found := false
	ast.Inspect(file, func(n ast.Node) bool {
		if n == nil || found || ctx.Err() != nil {
			return false
		}
		st, ok := n.(*ast.StructType)
		if !ok {
			return true
		}
		for _, field := range st.Fields.List {
			if _, ok := field.Type.(*ast.FuncType); !ok {
				continue
			}
			for _, ident := range field.Names {
				if ident.Name == name && ident.Pos() <= pos && pos < ident.End() {
					found = true
				}
			}
		}
		return true
	})
	return found && ctx.Err() == nil
}

type goFieldNavigator interface {
	NavigateAt(context.Context, lsp.Navigation, string, lsp.Position) ([]lsp.Location, error)
}

func mergeGoFieldCalls(rows, fields []callRow) []callRow {
	for _, field := range fields {
		found := false
		for _, row := range rows {
			if row.uri != field.uri || row.label != field.label || row.span.Start.Line != field.span.Start.Line {
				continue
			}
			if row.span.Start == field.span.Start || row.span.End.Line == field.span.End.Line &&
				row.span.Start.Character <= field.span.Start.Character && row.span.End.Character >= field.span.End.Character {
				found = true
				break
			}
		}
		if !found {
			rows = append(rows, field)
		}
	}
	return rows
}

func goFuncFieldCalls(ctx context.Context, c goFieldNavigator, roots []string, sourceURI, sourceText string, at lsp.Position, targetText func(string) (string, error)) []callRow {
	if c == nil || targetText == nil || ctx.Err() != nil {
		return nil
	}
	var rows []callRow
	seen := make(map[struct {
		uri string
		pos lsp.Position
	}]bool)
	for _, call := range goFieldCandidates(ctx, sourceText, at) {
		if ctx.Err() != nil {
			break
		}
		locations, err := c.NavigateAt(ctx, lsp.Definition, sourceURI, call.span.Start)
		if err != nil {
			continue
		}
		for _, loc := range locations {
			if ctx.Err() != nil {
				break
			}
			path := outgoingCallPath(roots, loc.URI)
			if path == "" {
				continue
			}
			text, err := targetText(path)
			if err == nil && goIsFuncField(ctx, text, loc.Range.Start, call.name) {
				key := struct {
					uri string
					pos lsp.Position
				}{loc.URI, loc.Range.Start}
				if !seen[key] {
					seen[key] = true
					rows = append(rows, callRow{label: call.name, uri: sourceURI, span: call.span})
				}
				break
			}
		}
	}
	return rows
}
