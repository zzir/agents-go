package store

import (
	"encoding/json"
	"strings"

	"github.com/zzir/agents-go/internal/reasoning"
)

// adaptForeignItemJSON strips remote IDs on a switch. Destination adapters
// handle scoped Chat items after resolving the actual request (invariant 88).
func adaptForeignItemJSON(raw []byte) []byte {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		return raw
	}
	var typ string
	if t, ok := m["type"]; ok {
		_ = json.Unmarshal(t, &typ)
	}
	// The destination adapter knows the effective model and fallback endpoint.
	// Keep local Chat turn IDs for call pairing until it builds the wire request.
	var id string
	_ = json.Unmarshal(m["id"], &id)
	if typ != "reasoning" && reasoning.ChatTurn(id) != "" {
		return raw
	}
	if typ == "reasoning" {
		var enc string
		_ = json.Unmarshal(m["encrypted_content"], &enc)
		if strings.HasPrefix(enc, reasoning.ChatPrefix) {
			return raw
		}
		return nil
	}
	if _, ok := m["id"]; !ok {
		return raw
	}
	delete(m, "id")
	out, err := json.Marshal(m)
	if err != nil {
		return raw
	}
	return out
}

// NormalizeItemJSON rewrites a stored item for backends that require message
// `content` as an array: a bare string becomes a one-part input_text array, a
// null is dropped.
func NormalizeItemJSON(raw []byte) []byte {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		return raw
	}
	c, ok := m["content"]
	if !ok {
		return raw
	}
	if string(c) == "null" {
		delete(m, "content")
		out, err := json.Marshal(m)
		if err != nil {
			return raw
		}
		return out
	}
	var text string
	if json.Unmarshal(c, &text) != nil {
		return raw // already an array/object — leave as-is
	}
	var role string
	if r, ok := m["role"]; ok {
		_ = json.Unmarshal(r, &role)
	}
	if role != "user" && role != "system" && role != "developer" {
		return raw
	}
	parts, err := json.Marshal([]map[string]string{{"type": "input_text", "text": text}})
	if err != nil {
		return raw
	}
	m["content"] = parts
	out, err := json.Marshal(m)
	if err != nil {
		return raw
	}
	return out
}

// itemTextJSON pulls the readable text out of stored item JSON, from the raw
// bytes: a backend can type a content part "text" instead of "output_text".
func itemTextJSON(raw []byte) string {
	var probe struct {
		Content json.RawMessage `json:"content"`
	}
	if json.Unmarshal(raw, &probe) != nil || len(probe.Content) == 0 {
		return ""
	}
	var text string
	if json.Unmarshal(probe.Content, &text) == nil {
		return text
	}
	var parts []struct {
		Text string `json:"text"`
	}
	if json.Unmarshal(probe.Content, &parts) != nil {
		return ""
	}
	var b strings.Builder
	for _, p := range parts {
		b.WriteString(p.Text)
	}
	return b.String()
}
