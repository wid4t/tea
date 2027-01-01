package main

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestAIChatQuoteSelection(t *testing.T) {
	for _, tt := range []struct {
		name string
		text string
		want string
	}{
		{"single line", "Hello", "\"Hello\""},
		{"multiple lines", "first\nsecond", "\"first\nsecond\""},
		{"blank line", "first\n\nsecond", "\"first\n\nsecond\""},
		{"trailing newline", "first\n", "\"first\n\""},
		{"unicode and whitespace", "  你好 🌿\n\t日本語  ", "\"  你好 🌿\n\t日本語  \""},
		{"embedded quotes", "say \"hello\"", "\"say \"hello\"\""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := aiChatQuoteSelection(tt.text); got != tt.want {
				t.Fatalf("aiChatQuoteSelection(%q) = %q, want %q", tt.text, got, tt.want)
			}
		})
	}
}

func TestAIChatAddWithoutSelection(t *testing.T) {
	hs := newHarness(t, true)
	a, tt := hs.a, hs.tt
	chat := a.aiChatState
	chat.attempted = true
	chat.config = a.aiChatConfig()
	chat.messages = []aiChatMessage{{role: "assistant", text: "Complete assistant response"}}
	chat.input = "Existing draft"
	a.window.AIPanelOpen = true
	hs.settle()

	if err := tt.RightClick("Complete assistant response"); err != nil {
		t.Fatal(err)
	}
	if err := tt.ChooseMenuItem("Add to Chat"); err != nil {
		t.Fatalf("Add to Chat should be enabled without a selection: %v", err)
	}
	if want := "Existing draft"; chat.input != want {
		t.Fatalf("draft = %q, want %q", chat.input, want)
	}
}

func TestAIChatAddSelectedResponseText(t *testing.T) {
	hs := newHarness(t, true)
	a, tt := hs.a, hs.tt
	chat := a.aiChatState
	chat.attempted = true
	chat.config = a.aiChatConfig()
	chat.messages = []aiChatMessage{{role: "assistant", text: "Hello world"}}
	a.window.AIPanelOpen = true
	hs.settle()

	body, ok := tt.Find("Hello world")
	if !ok {
		t.Fatal("assistant response not found")
	}
	measure := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).AlignItems(ui.Start).Children(func() {
			ui.Text(c, "Hello").Font(a.font.family).FontSize(13).SingleLine().Label("selected-width")
		})
	}, 400, 100)
	selected, ok := measure.Find("selected-width")
	if !ok {
		t.Fatal("selection width not found")
	}
	y := body.Y + body.H/2
	hs.drag(body.X+1, y, body.X+selected.W, y)
	tt.RightClickAt(body.X+selected.W/2, y)
	if err := tt.ChooseMenuItem("Add to Chat"); err != nil {
		t.Fatal(err)
	}
	hs.settle()
	if want := "\"Hello\""; chat.input != want {
		t.Fatalf("draft = %q, want %q", chat.input, want)
	}
}

func TestAIChatAppendQuote(t *testing.T) {
	for _, tt := range []struct {
		name      string
		draft     string
		selection string
		want      string
	}{
		{"empty draft", "", "Hello", "\"Hello\""},
		{"existing draft", "Please explain", "Hello", "Please explain\n\n\"Hello\""},
		{"multiline selection", "Draft", "first\n\n你好", "Draft\n\n\"first\n\n你好\""},
		{"preserve draft whitespace", "  Draft  ", " text ", "  Draft  \n\n\" text \""},
		{"empty selection", "Draft\n", "", "Draft\n"},
		{"draft ends in newline", "Draft\n", "Hello", "Draft\n\n\"Hello\""},
		{"draft ends in blank line", "Draft\n\n", "Hello", "Draft\n\n\"Hello\""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := aiChatAppendQuote(tt.draft, tt.selection); got != tt.want {
				t.Fatalf("aiChatAppendQuote(%q, %q) = %q, want %q", tt.draft, tt.selection, got, tt.want)
			}
		})
	}
}
