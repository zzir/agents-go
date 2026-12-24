// Package reasoning identifies provider-specific reasoning stored in Responses items.
package reasoning

import "strings"

// ChatPrefix identifies reasoning scoped to a Chat provider, endpoint and model.
// The older model-only format remains foreign but is never replayed.
const ChatPrefix = "chat_completions_v2:"

// IsForeign reports whether encryptedContent is a non-Responses marker.
// Older sessions can still contain signed or redacted thinking blocks.
func IsForeign(encryptedContent string) bool {
	return strings.HasPrefix(encryptedContent, ChatPrefix) ||
		strings.HasPrefix(encryptedContent, "chat_completions:") ||
		strings.HasPrefix(encryptedContent, "thinking_signature:") ||
		strings.HasPrefix(encryptedContent, "redacted_thinking:")
}

// ChatItemPrefix identifies local Chat output items, including persisted ones.
const ChatItemPrefix = "agents_chat_"

// ChatTurn returns the shared prefix before a Chat item's final slot number.
// Items from other adapters have no Chat turn.
func ChatTurn(id string) string {
	if !strings.HasPrefix(id, ChatItemPrefix) {
		return ""
	}
	i := strings.LastIndexByte(id, '_')
	if i < len(ChatItemPrefix) || i == len(id)-1 {
		return ""
	}
	return id[:i]
}
