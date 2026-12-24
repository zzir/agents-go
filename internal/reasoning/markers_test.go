package reasoning

import "testing"

func TestIsForeign(t *testing.T) {
	for content, want := range map[string]bool{
		"":                       false,
		"gAAAAABo":               false,
		"chat_completions:test":  true,
		ChatPrefix + "opaque":    true,
		"thinking_signature:sig": true,
		"redacted_thinking:xyz":  true,
	} {
		if got := IsForeign(content); got != want {
			t.Errorf("IsForeign(%q) = %v, want %v", content, got, want)
		}
	}
}

func TestChatTurn(t *testing.T) {
	for id, want := range map[string]string{
		"agents_chat_turn_a_0":  "agents_chat_turn_a",
		"agents_chat_turn_a_14": "agents_chat_turn_a",
		"msg_123":               "",
		"agents_chat_":          "",
		"agents_chat_a":         "",
	} {
		if got := ChatTurn(id); got != want {
			t.Errorf("ChatTurn(%q) = %q, want %q", id, got, want)
		}
	}
}
