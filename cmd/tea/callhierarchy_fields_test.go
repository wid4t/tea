package main

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"tea/internal/lsp"
)

type fieldDefinitionStub map[lsp.Position][]lsp.Location

func (s fieldDefinitionStub) NavigateAt(_ context.Context, _ lsp.Navigation, _ string, pos lsp.Position) ([]lsp.Location, error) {
	return s[pos], nil
}

func TestGoFuncFieldCallsFromStruct(t *testing.T) {
	hs := newHarness(t, true)
	source := "package p\nfunc A(p *PostgreDataAccess) {\n _ = \"😀\"; p.GetMemberTemplate()\n p.GetMemberTemplate()\n p.Method()\n p.Other()\n}\n"
	decl := "package p\ntype PostgreDataAccess struct {\n GetMemberTemplate func() error\n Other int\n}\nfunc (PostgreDataAccess) Method() {}\n"
	path := hs.path("data.go")
	uri := serverURI(path)
	def := func(name string) []lsp.Location {
		return []lsp.Location{{URI: uri, Range: lsp.Range{Start: goFieldPosition(decl, strings.Index(decl, name))}}}
	}
	stub := fieldDefinitionStub{
		goFieldPosition(source, strings.Index(source, "GetMemberTemplate()")):     def("GetMemberTemplate"),
		goFieldPosition(source, strings.LastIndex(source, "GetMemberTemplate()")): def("GetMemberTemplate"),
		goFieldPosition(source, strings.Index(source, "Method()")):                def("Method"),
		goFieldPosition(source, strings.Index(source, "Other()")):                 def("Other"),
	}
	rows := goFuncFieldCalls(context.Background(), stub, []string{hs.a.root}, serverURI(hs.path("caller.go")), source,
		goFieldPosition(source, strings.Index(source, "func A")+5), func(got string) (string, error) {
			if got != path {
				t.Fatalf("definition path = %q, want %q", got, path)
			}
			return decl, nil
		})
	if len(rows) != 1 || rows[0].label != "GetMemberTemplate" || rows[0].uri != serverURI(hs.path("caller.go")) ||
		rows[0].span.Start != goFieldPosition(source, strings.Index(source, "GetMemberTemplate()")) || len(rows[0].children) != 0 {
		t.Fatalf("Go func field calls = %+v", rows)
	}
}

func TestGoFuncFieldCallsFilterDefinitionRoots(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "project")
	extra := filepath.Join(base, "additional")
	source := "package p\nfunc A(p T) { p.Field() }\n"
	decl := "package p\ntype T struct { Field func() }\n"
	callPos := goFieldPosition(source, strings.Index(source, "Field()"))
	defPos := goFieldPosition(decl, strings.Index(decl, "Field"))
	caller := serverURI(filepath.Join(root, "caller.go"))
	for _, tc := range []struct {
		name string
		path string
		uri  string
		want bool
	}{
		{name: "primary root", path: filepath.Join(root, "data.go"), want: true},
		{name: "additional root", path: filepath.Join(extra, "data.go"), want: true},
		{name: "outside root", path: filepath.Join(base, "library", "data.go")},
		{name: "sibling prefix", path: filepath.Join(base, "project-other", "data.go")},
		{name: "builtin", uri: "builtin:///builtin.go"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			uri := tc.uri
			if tc.path != "" {
				uri = serverURI(tc.path)
			}
			stub := fieldDefinitionStub{callPos: {{URI: uri, Range: lsp.Range{Start: defPos}}}}
			reads := 0
			rows := goFuncFieldCalls(context.Background(), stub, []string{root, extra}, caller, source,
				goFieldPosition(source, strings.Index(source, "func A")+5), func(path string) (string, error) {
					reads++
					if !tc.want || path != tc.path {
						t.Fatalf("unexpected definition read: %q", path)
					}
					return decl, nil
				})
			if tc.want {
				if reads != 1 || len(rows) != 1 || rows[0].label != "Field" || rows[0].uri != caller || rows[0].span.Start != callPos {
					t.Fatalf("reads = %d, rows = %+v", reads, rows)
				}
			} else if reads != 0 || len(rows) != 0 {
				t.Fatalf("external definition: reads = %d, rows = %+v", reads, rows)
			}
		})
	}
}

func TestMergeGoFieldCalls(t *testing.T) {
	fields := []callRow{{label: "GetMemberTemplate", uri: "file:///caller.go", span: lsp.Range{
		Start: lsp.Position{Line: 7, Character: 5}, End: lsp.Position{Line: 7, Character: 22},
	}}}
	rows := []callRow{{label: "GetMemberTemplate", uri: fields[0].uri, span: lsp.Range{
		Start: lsp.Position{Line: 7, Character: 3}, End: lsp.Position{Line: 7, Character: 22},
	}}}
	if got := mergeGoFieldCalls(rows, fields); len(got) != 1 {
		t.Fatalf("duplicate field call: %+v", got)
	}
	rows[0].span = lsp.Range{Start: lsp.Position{Line: 7, Character: 25}, End: lsp.Position{Line: 7, Character: 42}}
	if got := mergeGoFieldCalls(rows, fields); len(got) != 2 {
		t.Fatalf("separate call on same line lost: %+v", got)
	}
}

func TestGoFieldPositionUTF16(t *testing.T) {
	text := "package p\n// 😀\nvar x = 1\n"
	for _, offset := range []int{0, strings.Index(text, "😀"), strings.Index(text, "var"), len(text)} {
		pos := goFieldPosition(text, offset)
		got, ok := goFieldOffset(text, pos)
		if !ok || got != offset {
			t.Fatalf("offset %d: position %+v returned %d, %v", offset, pos, got, ok)
		}
	}
	if _, ok := goFieldOffset(text, lsp.Position{Line: 1, Character: 4}); ok {
		t.Fatal("accepted position inside surrogate pair")
	}
}

func TestGoIsFuncField(t *testing.T) {
	text := "package p\n// 😀\ntype T struct { F, G func(); N int; H Named }\ntype Named func()\nfunc (T) Method() {}\n"
	for _, tc := range []struct {
		needle string
		name   string
		want   bool
	}{
		{"F, G", "F", true},
		{"G func", "G", true},
		{"N int", "N", false},
		{"H Named", "H", false},
		{"Method()", "Method", false},
		{"F, G", "G", false},
	} {
		pos := goFieldPosition(text, strings.Index(text, tc.needle))
		if got := goIsFuncField(context.Background(), text, pos, tc.name); got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.needle, got, tc.want)
		}
	}
}

func TestGoFieldCandidates(t *testing.T) {
	text := "package p\nfunc outer() {\n _ = \"😀\"; x.Field()\n func() { x.Inner() }()\n pkg.Call()\n}\n"
	at := goFieldPosition(text, strings.Index(text, "outer"))
	calls := goFieldCandidates(context.Background(), text, at)
	if len(calls) != 2 || calls[0].name != "Field" || calls[1].name != "Call" {
		t.Fatalf("outer candidates: %+v", calls)
	}
	want := goFieldPosition(text, strings.Index(text, "Field"))
	if calls[0].span.Start != want {
		t.Errorf("call position: got %+v, want %+v", calls[0].span.Start, want)
	}
	at = goFieldPosition(text, strings.Index(text, "Inner"))
	calls = goFieldCandidates(context.Background(), text, at)
	if len(calls) != 1 || calls[0].name != "Inner" {
		t.Fatalf("closure candidates: %+v", calls)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if got := goFieldCandidates(ctx, text, at); len(got) != 0 {
		t.Fatalf("cancelled candidates: %+v", got)
	}
}
