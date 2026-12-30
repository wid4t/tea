package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"tea/internal/settings"
)

// TestCommitACPHelper runs as a subprocess and speaks newline-delimited ACP.
func TestCommitACPHelper(t *testing.T) {
	if os.Getenv("TEA_COMMIT_ACP_HELPER") != "1" {
		return
	}
	log, err := os.OpenFile(os.Getenv("TEA_COMMIT_ACP_LOG"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		os.Exit(2)
	}
	defer log.Close()
	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 4096), 1<<20)
	for scanner.Scan() {
		line := append([]byte(nil), scanner.Bytes()...)
		fmt.Fprintln(log, string(line))
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		if json.Unmarshal(line, &req) != nil {
			os.Exit(3)
		}
		var result string
		switch req.Method {
		case "initialize":
			result = `{"protocolVersion":1,"agentInfo":{"name":"fake","version":"1"},"agentCapabilities":{}}`
		case "session/new":
			result = `{"sessionId":"s","configOptions":[{"id":"model","name":"Model","category":"model","type":"select","currentValue":"first","options":[{"value":"first","name":"First"},{"value":"second","name":"Second"}]}]}`
		case "session/set_config_option":
			result = `{"configOptions":[{"id":"model","name":"Model","category":"model","type":"select","currentValue":"second","options":[{"value":"first","name":"First"},{"value":"second","name":"Second"}]}]}`
		case "session/prompt":
			fmt.Fprintln(os.Stdout, `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"s","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"`+"```"+`\nPrint one"}}}}`)
			if os.Getenv("TEA_COMMIT_ACP_HOLD") == "1" {
				continue
			}
			fmt.Fprintln(os.Stdout, `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"s","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":" from main\n`+"```"+`"}}}}`)
			result = `{"stopReason":"end_turn"}`
		default:
			continue
		}
		fmt.Fprintf(os.Stdout, "{\"jsonrpc\":\"2.0\",\"id\":%s,\"result\":%s}\n", req.ID, result)
	}
	if err := scanner.Err(); err != nil {
		os.Exit(2)
	}
	os.Exit(0)
}

func commitACPConfig(t *testing.T, hold bool) (aiChatConfig, string) {
	t.Helper()
	log := filepath.Join(t.TempDir(), "requests.jsonl")
	env := map[string]string{"TEA_COMMIT_ACP_HELPER": "1", "TEA_COMMIT_ACP_LOG": log}
	if hold {
		env["TEA_COMMIT_ACP_HOLD"] = "1"
	}
	return aiChatConfig{command: os.Args[0], args: []string{"-test.run=^TestCommitACPHelper$"}, env: env, cwd: t.TempDir()}, log
}

func commitACPRequests(t *testing.T, path string) []struct {
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
} {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var requests []struct {
		Method string          `json:"method"`
		Params json.RawMessage `json:"params"`
	}
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		var request struct {
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if err := json.Unmarshal([]byte(line), &request); err != nil {
			t.Fatal(err)
		}
		requests = append(requests, request)
	}
	return requests
}

func TestAICommitPromptACP(t *testing.T) {
	config, log := commitACPConfig(t, false)
	config.model = "second"
	config.mode = "unsafe"
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	got, err := aiCommitPrompt(ctx, config, "commit prompt")
	if err != nil {
		t.Fatal(err)
	}
	if got != "```\nPrint one from main\n```" {
		t.Fatalf("output %q", got)
	}
	requests := commitACPRequests(t, log)
	if len(requests) != 4 {
		t.Fatalf("requests: %+v", requests)
	}
	for i, method := range []string{"initialize", "session/new", "session/set_config_option", "session/prompt"} {
		if requests[i].Method != method {
			t.Fatalf("request %d: %q, want %q", i, requests[i].Method, method)
		}
	}
	var model struct {
		ConfigID string `json:"configId"`
		Value    string `json:"value"`
	}
	if err := json.Unmarshal(requests[2].Params, &model); err != nil || model.ConfigID != "model" || model.Value != "second" {
		t.Fatalf("model request %s: %v", requests[2].Params, err)
	}
	var prompt struct {
		Prompt []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"prompt"`
	}
	if err := json.Unmarshal(requests[3].Params, &prompt); err != nil || len(prompt.Prompt) != 1 || prompt.Prompt[0].Type != "text" || prompt.Prompt[0].Text != "commit prompt" {
		t.Fatalf("prompt request %s: %v", requests[3].Params, err)
	}
}

func TestAICommitPromptCancellation(t *testing.T) {
	config, log := commitACPConfig(t, true)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := aiCommitPrompt(ctx, config, "cancel me")
		done <- err
	}()
	deadline := time.Now().Add(10 * time.Second)
	for {
		data, _ := os.ReadFile(log)
		if strings.Contains(string(data), `"method":"session/prompt"`) {
			break
		}
		select {
		case err := <-done:
			t.Fatalf("prompt ended before cancellation: %v", err)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatal("agent never received prompt")
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("cancelled prompt succeeded")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("cancelled prompt did not return")
	}
}

// settleWriting draws frames until the AI stops writing.
func (hs *harness) settleWriting() {
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); {
		hs.settle()
		if hs.a.git.writing == nil {
			return
		}
	}
	hs.t.Fatal("the AI never stopped writing")
}

func TestWriteCommitMessage(t *testing.T) {
	hs := newHarness(t, true)
	hs.gitRepo()
	a := hs.a
	config, log := commitACPConfig(t, false)
	provider, err := json.Marshal(map[string]any{"type": "custom", "command": config.command, "args": config.args, "env": config.env})
	if err != nil {
		t.Fatal(err)
	}
	a.settings.AgentACP = map[string]json.RawMessage{"fake": provider}
	a.settings.DefaultProvider = "fake"
	a.settings.DefaultModel = map[string]string{"fake": "second"}
	a.run("view.scm")
	hs.settleGit()
	if _, ok := hs.tt.Find("Write the Message with AI"); !ok {
		t.Fatal("no commit message button for ACP provider")
	}
	a.writeMessage()
	hs.settleWriting()
	if !hs.tt.HasText("There are no changes to commit.") {
		t.Errorf("no word of no changes: %q", hs.tt.Texts())
	}
	if err := os.WriteFile(hs.path("main.go"), []byte("package main\n\nfunc main() { println(1) }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	hs.settleGit()
	a.git.message = "mention the number"
	if err := hs.tt.Click("Write the Message with AI"); err != nil {
		t.Fatal(err)
	}
	hs.settleWriting()
	if a.git.message != "Print one from main" {
		t.Errorf("message %q", a.git.message)
	}
	requests := commitACPRequests(t, log)
	var prompt string
	for _, request := range requests {
		if request.Method == "session/prompt" {
			var params struct {
				Prompt []struct {
					Text string `json:"text"`
				} `json:"prompt"`
			}
			if err := json.Unmarshal(request.Params, &params); err != nil || len(params.Prompt) != 1 {
				t.Fatalf("prompt %s: %v", request.Params, err)
			}
			prompt = params.Prompt[0].Text
		}
	}
	for _, want := range []string{aiSystem, "Branch: main", "- first", "Notes from the author:\nmention the number", "The changes to commit:", "+func main() { println(1) }"} {
		if !strings.Contains(prompt, want) {
			t.Errorf("prompt lacks %q:\n%s", want, prompt)
		}
	}
}

func TestWriteCommitMessageUsesSeparateACPSelection(t *testing.T) {
	hs := newHarness(t, true)
	hs.gitRepo()
	a := hs.a
	commitConfig, commitLog := commitACPConfig(t, false)
	chatConfig, chatLog := commitACPConfig(t, false)
	provider := func(config aiChatConfig) json.RawMessage {
		data, err := json.Marshal(map[string]any{"type": "custom", "command": config.command, "args": config.args, "env": config.env})
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	a.settings.AgentACP = map[string]json.RawMessage{"commit": provider(commitConfig), "chat": provider(chatConfig)}
	a.settings.DefaultProvider = "chat"
	a.settings.DefaultModel = map[string]string{"chat": "first", "commit": "first"}
	a.aiChatState.provider = "chat"
	if err := json.Unmarshal([]byte(`{"commit_provider":"commit","commit_model":"second"}`), &a.settings.Prefs); err != nil {
		t.Fatal(err)
	}
	a.run("view.scm")
	hs.settleGit()
	if err := os.WriteFile(hs.path("main.go"), []byte("package main\n\nfunc main() { println(1) }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	hs.settleGit()
	a.writeMessage()
	hs.settleWriting()
	if a.git.message != "Print one from main" {
		t.Fatalf("message %q", a.git.message)
	}
	requests := commitACPRequests(t, commitLog)
	var model string
	for _, request := range requests {
		if request.Method == "session/set_config_option" {
			var params struct {
				ConfigID string `json:"configId"`
				Value    string `json:"value"`
			}
			if err := json.Unmarshal(request.Params, &params); err != nil {
				t.Fatal(err)
			}
			if params.ConfigID == "model" {
				model = params.Value
			}
		}
	}
	if model != "second" {
		t.Errorf("commit model %q, want second", model)
	}
	if _, err := os.Stat(chatLog); !os.IsNotExist(err) {
		t.Errorf("AI Chat provider started during commit: stat error %v", err)
	}
	chat := a.aiChatConfig()
	if chat.provider != "chat" || chat.model != "first" || chat.problem != "" {
		t.Errorf("AI Chat config changed: %+v", chat)
	}
	if a.settings.DefaultProvider != "chat" || a.settings.DefaultModel["commit"] != "first" || a.settings.DefaultModel["chat"] != "first" {
		t.Errorf("AI Chat preferences changed: provider %q, models %v", a.settings.DefaultProvider, a.settings.DefaultModel)
	}
}

func TestCommitACPProviderModelPickerPersistence(t *testing.T) {
	hs := newHarness(t, true)
	hs.gitRepo()
	a := hs.a
	path := filepath.Join(t.TempDir(), "settings.json")
	a.settings = settings.Load(path)
	config, _ := commitACPConfig(t, false)
	definition, err := json.Marshal(map[string]any{"type": "custom", "command": config.command, "args": config.args, "env": config.env})
	if err != nil {
		t.Fatal(err)
	}
	a.settings.AgentACP = map[string]json.RawMessage{"one": definition, "two": definition}
	a.settings.CommitProvider = "one"
	a.settings.CommitModel = "second"
	a.settings.DefaultProvider = "one"
	a.settings.DefaultModel = map[string]string{"one": "chat-model", "two": "other-chat-model"}
	a.run("view.scm")
	hs.settleGit()

	waitModels := func() {
		t.Helper()
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			hs.settle()
			if a.commitModels.loaded && !a.commitModels.loading {
				if a.commitModels.err != "" {
					t.Fatal(a.commitModels.err)
				}
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatal("commit models did not load")
	}
	waitModels()
	if err := hs.tt.Click("Provider: one"); err != nil {
		t.Fatal(err)
	}
	hs.settle()
	if err := hs.tt.Click("two"); err != nil {
		t.Fatal(err)
	}
	hs.settle()
	if a.settings.CommitProvider != "two" || a.settings.CommitModel != "" {
		t.Fatalf("provider/model after provider change = %q/%q", a.settings.CommitProvider, a.settings.CommitModel)
	}
	waitModels()
	if err := hs.tt.Click("Model: First"); err != nil {
		t.Fatal(err)
	}
	hs.settle()
	if err := hs.tt.Click("Second"); err != nil {
		t.Fatal(err)
	}
	hs.settle()
	if a.settings.CommitProvider != "two" || a.settings.CommitModel != "second" {
		t.Fatalf("selected provider/model = %q/%q", a.settings.CommitProvider, a.settings.CommitModel)
	}
	if a.settings.DefaultProvider != "one" || a.settings.DefaultModel["one"] != "chat-model" || a.settings.DefaultModel["two"] != "other-chat-model" {
		t.Fatalf("chat preferences changed: %q, %v", a.settings.DefaultProvider, a.settings.DefaultModel)
	}
	a.settings.Flush()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var saved struct {
		Provider string `json:"commit_provider"`
		Model    string `json:"commit_model"`
	}
	if err := json.Unmarshal(data, &saved); err != nil {
		t.Fatal(err)
	}
	if saved.Provider != "two" || saved.Model != "second" {
		t.Fatalf("persisted provider/model = %q/%q", saved.Provider, saved.Model)
	}
}

func TestCleanMessage(t *testing.T) {
	for in, want := range map[string]string{
		"  Fix it\n":                  "Fix it",
		"```\nFix it\n\nBody\n```":    "Fix it\n\nBody",
		"```text\nFix it\n```\n":      "Fix it",
		"Use ``` in docs":             "Use ``` in docs",
		"Fix it\n\n- one\n- two\n\n ": "Fix it\n\n- one\n- two",
	} {
		if got := cleanMessage(in); got != want {
			t.Errorf("cleanMessage(%q) = %q, want %q", in, got, want)
		}
	}
}
