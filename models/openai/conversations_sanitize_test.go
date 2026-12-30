package openai

import (
	"encoding/json"
	"testing"

	"github.com/zzir/agents-go/agents"
	"github.com/zzir/agents-go/agents/session"
)

func mustItem(t *testing.T, raw string) agents.InputItem {
	t.Helper()
	it, err := session.UnmarshalInputItem([]byte(raw))
	if err != nil {
		t.Fatalf("unmarshal %s: %v", raw, err)
	}
	return it
}

func TestSanitizeConversationItem(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		keep bool
		id   string
	}{
		{`{"type":"message","role":"assistant","content":[{"type":"output_text","text":"hi","annotations":[]}],"id":"msg_1"}`, true, ""},
		{`{"type":"item_reference","id":"msg_2"}`, true, `"msg_2"`},
		{`{"type":"program","id":"pg_1","call_id":"c1","code":"1","fingerprint":"fp"}`, true, `"pg_1"`},
		{`{"type":"program_output","id":"pgo_1","call_id":"c1","result":"1","status":"completed"}`, true, `"pgo_1"`},
		{`{"type":"reasoning","summary":[]}`, false, ""},
		{`{"type":"reasoning","summary":[],"encrypted_content":"abc"}`, true, ""},
		{`{"type":"reasoning","summary":[],"id":"rs_1"}`, true, `"rs_1"`},
	} {
		fields, err := sanitizeConversationItem(json.RawMessage(tc.raw))
		if err != nil || (fields != nil) != tc.keep || string(fields["id"]) != tc.id {
			t.Errorf("%s: keep=%v id=%s err=%v", tc.raw, fields != nil, fields["id"], err)
		}
	}
}

func TestConversationsSession_ValidatesBeforeWriting(t *testing.T) {
	s, _ := newTestSession(t)
	err := s.Append(t.Context(),
		session.Entry{Kind: session.EntryKindItem, Item: json.RawMessage(`{"role":"user","content":"ok"}`)},
		session.Entry{Kind: session.EntryKindItem, Item: json.RawMessage(`{"missing":"type"}`)},
	)
	if err == nil || s.id != "" {
		t.Fatalf("invalid item should fail before creating a conversation: id=%q err=%v", s.id, err)
	}
}

// TestConversationsSession_AddSanitizes exercises AddItems end-to-end: a
// reasoning item that lacks both an id and encrypted content is dropped, so only
// the message reaches the (fake) Conversations API.
func TestConversationsSession_AddSanitizes(t *testing.T) {
	ctx := t.Context()
	s, fake := newTestSession(t)

	items := []agents.InputItem{
		mustItem(t, `{"type":"reasoning","summary":[]}`),
		mustItem(t, `{"role":"user","content":"hello"}`),
	}
	if err := session.NewSession(s).AppendItems(ctx, items, agents.Source{}); err != nil {
		t.Fatal(err)
	}
	fake.mu.Lock()
	got := len(fake.items)
	fake.mu.Unlock()
	if got != 1 {
		t.Fatalf("expected 1 persisted item (reasoning dropped), got %d", got)
	}
}
