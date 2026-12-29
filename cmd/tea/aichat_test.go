package main

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	sdk "github.com/coder/acp-go-sdk"

	"mayoi/internal/acp"
	"mayoi/internal/settings"
)

type initialOptionsClient struct {
	info       acp.SessionInfo
	afterModel acp.SessionInfo
	calls      []string
	reject     bool
}

func (c *initialOptionsClient) Session(string) (acp.SessionInfo, bool) {
	return c.info, true
}

func (c *initialOptionsClient) SetConfigOption(_ context.Context, _, id, _ string) error {
	c.calls = append(c.calls, id)
	if id == "model" && c.afterModel.ConfigOptions != nil {
		c.info = c.afterModel
	}
	if c.reject {
		return errors.New("secret from agent")
	}
	return nil
}

func TestAIChatInitialOptionsWarnings(t *testing.T) {
	var options sdk.SessionConfigOptionUpdate
	if err := json.Unmarshal([]byte(`{"configOptions":[{"type":"select","id":"model","name":"Model","category":"model","currentValue":"a","options":[{"value":"a","name":"A"}]},{"type":"select","id":"reason","name":"Reason","category":"thought_level","currentValue":"low","options":[{"value":"low","name":"Low"}]}]}`), &options); err != nil {
		t.Fatal(err)
	}
	config := aiChatConfig{model: "secret-model", thought: "secret-thought"}
	client := &initialOptionsClient{info: acp.SessionInfo{ConfigOptions: options.ConfigOptions}, reject: true}
	warning, err := aiChatSetInitialOptions(context.Background(), client, "s", config)
	if err != nil || !strings.Contains(warning, "model") || !strings.Contains(warning, "thought_level") || strings.Contains(warning, "secret") {
		t.Fatalf("warning=%q error=%v", warning, err)
	}
	if strings.Join(client.calls, ",") != "model,reason" {
		t.Fatalf("calls: %v", client.calls)
	}
	client = &initialOptionsClient{}
	warning, err = aiChatSetInitialOptions(context.Background(), client, "s", config)
	if err != nil || !strings.Contains(warning, "model") || !strings.Contains(warning, "thought_level") {
		t.Fatalf("warning=%q error=%v", warning, err)
	}
}

func TestAIChatInitialOptionsRefreshAfterModel(t *testing.T) {
	var options sdk.SessionConfigOptionUpdate
	if err := json.Unmarshal([]byte(`{"configOptions":[{"type":"select","id":"model","name":"Model","category":"model","currentValue":"a","options":[{"value":"a","name":"A"}]},{"type":"select","id":"new-reason","name":"Reason","category":"thought_level","currentValue":"low","options":[{"value":"low","name":"Low"}]}]}`), &options); err != nil {
		t.Fatal(err)
	}
	client := &initialOptionsClient{
		info:       acp.SessionInfo{ConfigOptions: options.ConfigOptions[:1]},
		afterModel: acp.SessionInfo{ConfigOptions: options.ConfigOptions},
	}
	warning, err := aiChatSetInitialOptions(context.Background(), client, "s", aiChatConfig{model: "a", thought: "low"})
	if err != nil || warning != "" || strings.Join(client.calls, ",") != "model,new-reason" {
		t.Fatalf("warning=%q error=%v calls=%v", warning, err, client.calls)
	}
}

func TestAIChatModelChoices(t *testing.T) {
	var options sdk.SessionConfigOptionUpdate
	if err := json.Unmarshal([]byte(`{"configOptions":[{"type":"select","id":"model","name":"Model","category":"model","currentValue":"b","options":[{"group":"first","name":"First","options":[{"value":"a","name":"Alpha"},{"value":"b","name":"Beta"}]},{"group":"second","name":"Second","options":[{"value":"c","name":"Gamma"}]}]}]}`), &options); err != nil {
		t.Fatal(err)
	}
	opt := options.ConfigOptions[0].Select
	for _, tc := range []struct {
		query string
		want  string
	}{
		{"", "Alpha,Beta,Gamma"},
		{"  BET ", "Beta"},
		{"second", "Gamma"},
		{"missing", ""},
	} {
		var names []string
		for _, choice := range aiChatModelChoices(opt, tc.query) {
			names = append(names, choice.option.Name)
		}
		if got := strings.Join(names, ","); got != tc.want {
			t.Errorf("query %q: got %q, want %q", tc.query, got, tc.want)
		}
	}
}

func TestAIChatProviderResolution(t *testing.T) {
	definition := json.RawMessage(`{"type":"custom","command":"agent","args":["--acp"],"env":{"TOKEN":"secret"},"default_config_options":{"model":"m","thought_level":"high"}}`)
	prefs := settings.Prefs{AgentACP: map[string]json.RawMessage{"one": definition}}
	got := aiChatResolveConfig(prefs, "", "cwd")
	if got.provider != "one" || got.command != "agent" || got.model != "m" || got.thought != "high" || got.env["TOKEN"] != "secret" || got.problem != "" {
		t.Fatal("single provider not resolved")
	}
	prefs.AgentACP["two"] = definition
	if got := aiChatResolveConfig(prefs, "", "cwd"); got.problem == "" || got.command != "" {
		t.Fatal("multiple providers must require a selection")
	}
	prefs.DefaultProvider = "two"
	if got := aiChatResolveConfig(prefs, "", "cwd"); got.provider != "two" || got.problem != "" {
		t.Fatal("default provider not selected")
	}
	if got := aiChatResolveConfig(prefs, "one", "cwd"); got.provider != "one" || got.problem != "" {
		t.Fatal("explicit provider not selected")
	}
	prefs.DefaultProvider = "missing"
	if got := aiChatResolveConfig(prefs, "", "cwd"); got.problem == "" || got.command != "" {
		t.Fatal("missing default must not start an agent")
	}
}

func TestAIChatProviderInvalidDefinitions(t *testing.T) {
	for _, raw := range []string{
		`{"type":"builtin","command":"agent"}`,
		`{"type":"custom","env":{"TOKEN":123}}`,
		`{"type":"custom","default_config_options":{"model":true}}`,
		`{"type":"custom","default_config_options":{"other":"secret"}}`,
	} {
		prefs := settings.Prefs{AgentACP: map[string]json.RawMessage{"one": json.RawMessage(raw)}}
		got := aiChatResolveConfig(prefs, "", "cwd")
		if got.problem == "" {
			t.Error("invalid definition accepted")
		}
		if strings.Contains(got.problem, "secret") {
			t.Error("definition leaked in error")
		}
	}
}

func TestAIChatDefaultModelPrecedence(t *testing.T) {
	definition := json.RawMessage(`{"type":"custom","command":"agent","default_config_options":{"model":"fallback"}}`)
	prefs := settings.Prefs{AgentACP: map[string]json.RawMessage{"one": definition, "two": definition}, DefaultProvider: "one", DefaultModel: map[string]string{"one": "saved"}}
	if got := aiChatResolveConfig(prefs, "", "cwd"); got.model != "saved" {
		t.Fatalf("saved model = %q", got.model)
	}
	if got := aiChatResolveConfig(prefs, "two", "cwd"); got.model != "fallback" {
		t.Fatalf("fallback model = %q", got.model)
	}
	before := aiChatResolveConfig(prefs, "one", "cwd")
	prefs.DefaultProvider = "two"
	prefs.DefaultModel["one"] = "changed"
	if after := aiChatResolveConfig(prefs, "one", "cwd"); !before.equal(after) {
		t.Fatal("default changes must not restart an existing session")
	}
}

func TestAIChatModelPersistence(t *testing.T) {
	s := settings.Default()
	s.Prefs.DefaultModel = map[string]string{"other": "keep"}
	a := &app{settings: s}
	client := &acp.Client{}
	a.aiChatState.client = client
	a.aiChatState.session = "session"
	a.aiChatState.gen = 2
	a.aiChatState.config.provider = "one"

	for _, tc := range []struct {
		client *acp.Client
		sid    string
		gen    uint64
		model  bool
		err    error
	}{
		{client, "session", 1, true, nil},
		{&acp.Client{}, "session", 2, true, nil},
		{client, "other", 2, true, nil},
		{client, "session", 2, true, errors.New("rejected")},
		{client, "session", 2, false, nil},
	} {
		a.finishAIChatConfig(tc.client, tc.sid, tc.gen, "new", tc.model, tc.err)
		if _, ok := s.Prefs.DefaultModel["one"]; ok {
			t.Fatal("saved unsuccessful or stale model selection")
		}
	}
	old := s.Prefs.DefaultModel
	a.finishAIChatConfig(client, "session", 2, "new", true, nil)
	if s.Prefs.DefaultModel["one"] != "new" || s.Prefs.DefaultModel["other"] != "keep" || old["one"] != "" {
		t.Fatalf("models = %v, original = %v", s.Prefs.DefaultModel, old)
	}
}

func TestAIChatDiffs(t *testing.T) {
	message := aiChatMessage{role: "tool", fields: map[string]json.RawMessage{
		"content": json.RawMessage(`[{"type":"diff","path":"cmd/tea/aichat.go","oldText":"old()\n","newText":"new()\n"}]`),
	}}
	diffs := aiChatDiffs(message)
	if len(diffs) != 1 || diffs[0].Path != "cmd/tea/aichat.go" || diffs[0].OldText != "old()\n" || diffs[0].NewText != "new()\n" {
		t.Fatalf("diffs = %#v", diffs)
	}
}

func TestAIChatUnifiedDiffUsesChangeContext(t *testing.T) {
	oldText := "one\ntwo\nthree\nfour\nfive\nsix\nseven\neight\nnine\nten\n"
	newText := "one\ntwo\nthree\nfour\nFIVE\nsix\nseven\neight\nnine\nten\n"
	lines := aiChatUnifiedDiff(oldText, newText)
	var rendered strings.Builder
	for _, line := range lines {
		rendered.WriteString(line.prefix)
		rendered.WriteString(line.text)
		rendered.WriteByte('\n')
	}
	got := rendered.String()
	if !strings.Contains(got, "@@ -2,7 +2,7 @@") || !strings.Contains(got, "-five") || !strings.Contains(got, "+FIVE") || strings.Contains(got, "one") || strings.Contains(got, "ten") {
		t.Fatalf("unified diff = %q", got)
	}
}

func TestAIChatCommandData(t *testing.T) {
	message := aiChatMessage{role: "tool", fields: map[string]json.RawMessage{
		"rawInput":  json.RawMessage(`{"command":"git --no-optional-locks status --short","cwd":"D:\\MASTER\\repo\\Tea"}`),
		"rawOutput": json.RawMessage(`" M CHANGELOG.md\n M cmd/tea/aichat.go"`),
	}}
	command, ok := aiChatCommandData(message)
	if !ok || command.Command != "git --no-optional-locks status --short" || command.CWD != "D:\\MASTER\\repo\\Tea" || !strings.Contains(command.Output, "aichat.go") {
		t.Fatalf("command = %#v, ok=%v", command, ok)
	}
	if _, ok := aiChatCommandData(aiChatMessage{fields: map[string]json.RawMessage{"rawInput": json.RawMessage(`{"path":"file.go"}`)}}); ok {
		t.Fatal("non-command tool was rendered as a command")
	}
}

func TestAIChatTimelineReducer(t *testing.T) {
	chat := aiChat{messages: []aiChatMessage{{role: "user", text: "hi"}, {role: "assistant", partial: true}}}
	for _, update := range []string{
		`{"sessionUpdate":"agent_thought_chunk","content":{"type":"text","text":"thinking"}}`,
		`{"sessionUpdate":"tool_call","toolCallId":"1","title":"Read","status":"pending","locations":[{"path":"a"}]}`,
		`{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"answer"}}`,
		`{"sessionUpdate":"tool_call_update","toolCallId":"1","status":"completed","title":null,"content":[{"type":"diff","path":"a","newText":"changed"}]}`,
		`{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"!"}}`,
	} {
		chat.aiChatUpdate(json.RawMessage(update))
	}
	if len(chat.messages) != 4 || chat.messages[1].role != "thinking" || chat.messages[2].role != "tool" || chat.messages[3].text != "answer!" {
		t.Fatalf("timeline = %#v", chat.messages)
	}
	tool := chat.messages[2].text
	for _, want := range []string{"Read", "completed", "locations", "diff", "changed"} {
		if !strings.Contains(tool, want) {
			t.Errorf("tool missing %q: %s", want, tool)
		}
	}
	if strings.Contains(tool, "pending") {
		t.Errorf("stale status: %s", tool)
	}
}

func TestAIChatTimelinePatchAndPlan(t *testing.T) {
	var chat aiChat
	for _, update := range []string{
		`{"sessionUpdate":"tool_call_update","toolCallId":"x","rawInput":{"command":"example"}}`,
		`{"sessionUpdate":"tool_call_update","toolCallId":"x","rawOutput":{"ok":true},"rawInput":null}`,
		`{"sessionUpdate":"plan","entries":[{"content":"one","status":"pending"}]}`,
		`{"sessionUpdate":"plan","entries":[{"content":"two","status":"completed"}]}`,
	} {
		chat.aiChatUpdate(json.RawMessage(update))
	}
	if len(chat.messages) != 2 || !strings.Contains(chat.messages[0].text, "example") || !strings.Contains(chat.messages[0].text, "ok") || !strings.Contains(chat.messages[1].text, "two") || strings.Contains(chat.messages[1].text, "one") {
		t.Fatalf("timeline = %#v", chat.messages)
	}
}

func TestAIChatConfigRejectsStaleSession(t *testing.T) {
	client := &acp.Client{}
	other := &acp.Client{}
	a := &app{}
	a.aiChatState.client = client
	a.aiChatState.session = "session"
	a.aiChatState.gen = 2

	for _, tc := range []struct {
		name   string
		client *acp.Client
		sid    string
		gen    uint64
	}{
		{"generation", client, "session", 1},
		{"client", other, "session", 2},
		{"session", client, "other", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a.setAIChatConfig(tc.client, tc.sid, tc.gen, "model", "value", nil, true)
			if a.aiChatState.configuring {
				t.Fatal("stale selection started a configuration request")
			}
		})
	}
}
