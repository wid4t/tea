package main

import (
	"encoding/json"

	"fmt"
)

func aiChatBufferedUpdatesComparable(updates []json.RawMessage) bool {
	for _, data := range updates {
		var update struct {
			Kind string `json:"sessionUpdate"`
		}
		if json.Unmarshal(data, &update) != nil {
			return false
		}
		switch update.Kind {
		case "config_option_update", "current_mode_update", "available_commands_update", "session_info_update", "usage_update":
		default:
			return false
		}
	}
	return true
}

// aiChatApplyBufferedMetadata excludes ambiguous conversation updates that may be replay.
func aiChatApplyBufferedMetadata(chat *aiChat, updates []json.RawMessage) bool {
	omitted := false
	for _, update := range updates {
		if aiChatBufferedUpdatesComparable([]json.RawMessage{update}) {
			chat.aiChatUpdate(update)
		} else {
			omitted = true
		}
	}
	return omitted
}

func aiChatReplayWarning(snapshot aiChatSnapshot, session string, updates []json.RawMessage) string {
	warning := ""
	if reason := aiChatVerifyReplay(snapshot, session, updates); reason != "" && reason != "saved prompt contains attachments or uncomparable content" {
		warning = "AI Chat: " + reason + "; the agent's context may differ from the saved history."
	}
	for _, message := range snapshot.Messages {
		if message.Role == "user" && message.PromptStatus != "completed" {
			warning += " A saved prompt's delivery or completion is unconfirmed; do not assume the agent received it."
			break
		}
	}
	return warning
}

// aiChatVerifyReplay compares only complete, text-only user and agent messages.
// Successful session/load is the boundary used to finalize replay chunks.
func aiChatVerifyReplay(snapshot aiChatSnapshot, session string, updates []json.RawMessage) string {
	if snapshot.Version != 1 || snapshot.Messages == nil {
		return "saved history is missing or has an unsupported format"
	}
	if snapshot.BranchPending {
		return "branch is incomplete or interrupted"
	}
	var expected []aiChatStoredMessage
	for _, message := range snapshot.Messages {
		if message.NonText {
			return "saved history contains non-text or unsupported content"
		}
		if message.Partial {
			return "saved history contains an incomplete message"
		}
		if message.Role != "user" && message.PromptStatus != "" {
			return "saved history contains an uncomparable message status"
		}
		if message.Role != "user" && message.Role != "assistant" {
			if message.Role == "tool" {
				if content, ok := message.Fields["content"]; ok && string(content) != "null" {
					return "saved tool content cannot be compared safely"
				}
			}
			continue
		}
		if message.Text == "" {
			return "saved history contains an incomplete or uncomparable message"
		}
		if message.Role == "user" {
			if message.PromptStatus != "completed" {
				return "saved prompt delivery or completion is uncertain"
			}
			if len(message.Attachments) != 0 || len(message.PromptBlocks) != 1 || message.PromptBlocks[0].Type != "text" || message.PromptBlocks[0].Text != message.UserText || message.Text != message.UserText {
				return "saved prompt contains attachments or uncomparable content"
			}
			block := message.PromptBlocks[0]
			if block.Data != "" || block.URI != "" || block.Resource != nil || block.MimeType != "" || block.Name != "" || block.Title != "" || block.Description != "" || block.Size != nil {
				return "saved prompt contains non-text or uncomparable content"
			}
		}
		expected = append(expected, message)
	}

	replay := aiChat{session: session}
	for _, data := range updates {
		var fields map[string]json.RawMessage
		if json.Unmarshal(data, &fields) != nil || fields == nil {
			return "agent replay contains an invalid update"
		}
		var kind string
		if json.Unmarshal(fields["sessionUpdate"], &kind) != nil || kind == "" {
			return "agent replay contains an unsupported update"
		}
		switch kind {
		case "user_message_chunk", "agent_message_chunk", "agent_thought_chunk", "compaction_summary_chunk":
			for key := range fields {
				if key != "sessionUpdate" && key != "content" && key != "messageId" && !(kind == "compaction_summary_chunk" && key == "compactionId") {
					return "agent replay contains uncomparable message metadata or status"
				}
			}
			var contentFields map[string]json.RawMessage
			if json.Unmarshal(fields["content"], &contentFields) != nil || contentFields == nil {
				return "agent replay contains invalid message content"
			}
			for key := range contentFields {
				if key != "type" && key != "text" {
					return "agent replay contains uncomparable message content"
				}
			}
			var content struct {
				Type string  `json:"type"`
				Text *string `json:"text"`
			}
			if json.Unmarshal(fields["content"], &content) != nil || content.Type != "text" || content.Text == nil {
				return "agent replay contains non-text or invalid message content"
			}
			if *content.Text == "" {
				continue
			}

		case "tool_call", "tool_call_update":
			if content, ok := fields["content"]; ok && string(content) != "null" {
				return "agent replay contains uncomparable tool content"
			}
		case "plan", "plan_update", "plan_removed", "notice", "compaction_update", "config_option_update", "current_mode_update", "available_commands_update", "session_info_update", "usage_update":
			// These updates are not user or agent messages.
		default:
			return "agent replay contains an unsupported update"
		}
		replay.aiChatUpdate(data)
	}
	var actual []aiChatMessage
	for _, message := range replay.messages {
		if message.nonText {
			return "agent replay contains non-text or unsupported content"
		}
		if message.role == "user" || message.role == "assistant" {
			actual = append(actual, message)
		}
	}
	if len(expected) != len(actual) {
		return "agent replay has a different number of user or agent messages"
	}
	for i := range expected {
		if expected[i].Role != actual[i].role || expected[i].Text != actual[i].text {
			return fmt.Sprintf("agent replay differs from saved history at message %d", i+1)
		}
	}
	return ""
}
