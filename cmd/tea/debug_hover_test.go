package main

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestDebugHoverJSON(t *testing.T) {
	for _, test := range []struct {
		value string
		want  string
		valid bool
	}{
		{`{"name":"茶","items":[1,true,null]}`, "{\n  \"name\": \"茶\",\n  \"items\": [\n    1,\n    true,\n    null\n  ]\n}", true},
		{`"hello"`, `"hello"`, true},
		{`123`, `123`, true},
		{`main.Person {Name: "Ada"}`, `main.Person {Name: "Ada"}`, false},
		{`{"incomplete":`, `{"incomplete":`, false},
		{strings.Repeat(" ", debugHoverJSONMax) + "0", strings.Repeat(" ", debugHoverJSONMax) + "0", false},
	} {
		got, valid := debugHoverJSON(test.value)
		if got != test.want || valid != test.valid {
			t.Errorf("debugHoverJSON(%q) = %q, %v; want %q, %v", test.value, got, valid, test.want, test.valid)
		}
	}
}

func TestDebugCopyValue(t *testing.T) {
	for _, test := range []struct {
		value string
		want  string
	}{
		{
			`cloud-backend/model.Response {Meta: cloud-backend/model.Meta {Error: false, Code: 200, Message: "success"}, Data: interface {}(cloud-backend/model.Blogs) [(*"cloud-backend/model.Blog")(0x5ec991950e0)]}`,
			`cloud-backend/model.Response {Meta: cloud-backend/model.Meta {Error: false, Code: 200, Message: "success"}, Data: interface {}(cloud-backend/model.Blogs) [(*"cloud-backend/model.Blog")(0x5ec991950e0)]}`,
		},
		{`*model.Response {Name: "x"}`, `*model.Response {Name: "x"}`},
		{`{"value":1}`, "{\n  \"value\": 1\n}"},
		{`plain text`, `plain text`},
	} {
		if got := debugCopyValue(test.value); got != test.want {
			t.Errorf("debugCopyValue(%q) = %q; want %q", test.value, got, test.want)
		}
	}
}

func TestDebugCopyHelpers(t *testing.T) {
	if got := debugCopyScalar(`"success"`); got != "success" {
		t.Fatalf("string scalar = %#v", got)
	}
	if got := debugCopyScalar("nil"); got != nil {
		t.Fatalf("nil scalar = %#v", got)
	}
	named, indexed := 0, 2
	node := &debugVariable{NamedVariables: &named, IndexedVariables: &indexed}
	children := []*debugVariable{{Name: "0"}, {Name: "1"}}
	if !debugCopyIsArray(node, children) {
		t.Fatal("indexed variables were not detected as an array")
	}
	object := debugObject{{name: "b", value: 1}, {name: "a", value: debugCopyScalar("true")}}
	data, err := json.MarshalIndent(object, "", "  ")
	if err != nil || string(data) != "{\n  \"b\": 1,\n  \"a\": true\n}" {
		t.Fatalf("ordered object = %q, %v", data, err)
	}
}

func TestDebugHoverExpression(t *testing.T) {
	for _, test := range []struct {
		text string
		want bool
	}{
		{"value", true}, {"_value2", true}, {"名2", true},
		{"", false}, {"42", false}, {"2value", false},
		{"obj.field", false}, {"call()", false}, {"x + y", false},
	} {
		if got := debugHoverExpression(test.text); got != test.want {
			t.Errorf("debugHoverExpression(%q) = %v, want %v", test.text, got, test.want)
		}
	}
}
