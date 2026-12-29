package openai

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sync"

	oai "github.com/openai/openai-go/v4"
	"github.com/openai/openai-go/v4/conversations"
	"github.com/openai/openai-go/v4/option"
	"github.com/openai/openai-go/v4/packages/param"
	"github.com/openai/openai-go/v4/responses"

	"github.com/zzir/agents-go/agents"
	"github.com/zzir/agents-go/agents/session"
	"github.com/zzir/agents-go/internal/reasoning"
)

// ConversationsSession is a session.Storage backed by the OpenAI Conversations
// API: history lives server-side under a conversation ID, created lazily unless
// SetConversationID supplies one. Reads use session.UnmarshalInputItem,
// so exotic server-only item types may not round-trip.
type ConversationsSession struct {
	svc conversations.ConversationService

	mu sync.Mutex
	id string
}

var _ session.Storage = (*ConversationsSession)(nil)

// NewConversationsSession builds a ConversationsSession with its own OpenAI
// client. Pass openai-go request options (option.WithAPIKey, option.WithBaseURL,
// …) exactly as for NewProvider; with none, OPENAI_API_KEY is used.
func NewConversationsSession(opts ...option.RequestOption) *ConversationsSession {
	c := oai.NewClient(opts...)
	return &ConversationsSession{svc: c.Conversations}
}

// SetConversationID attaches the session to an existing server-side
// conversation instead of creating a new one on first use.
func (s *ConversationsSession) SetConversationID(id string) {
	s.mu.Lock()
	s.id = id
	s.mu.Unlock()
}

// ConversationID returns the server-side conversation ID, creating the
// conversation if it does not exist yet.
func (s *ConversationsSession) ConversationID(ctx context.Context) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ensureID(ctx)
}

// ensureID returns the conversation ID, creating it on first use. The caller
// must hold s.mu.
func (s *ConversationsSession) ensureID(ctx context.Context) (string, error) {
	if s.id != "" {
		return s.id, nil
	}
	conv, err := s.svc.New(ctx, conversations.ConversationNewParams{
		Items: []responses.ResponseInputItemUnionParam{},
	})
	if err != nil {
		return "", fmt.Errorf("creating conversation: %w", withErrorDetail(err))
	}
	s.id = conv.ID
	return s.id, nil
}

// Entries implements session.Storage, oldest-first; a negative cursor limit
// fetches the most recent -Limit entries. Every entry is an item entry: the
// server holds Responses items and nothing else.
func (s *ConversationsSession) Entries(ctx context.Context, cur session.Cursor) ([]session.Entry, error) {
	fetch := 0
	if cur.Limit < 0 {
		fetch = -cur.Limit
	}
	entries, err := s.listEntries(ctx, fetch)
	if err != nil {
		return nil, err
	}
	// Link the server's linear result before paging. Positions can shift if
	// the server drops an item, so AfterSeq is best-effort.
	for i := range entries {
		entries[i].Seq = int64(i + 1)
		if i > 0 {
			entries[i].ParentID = entries[i-1].ID
		}
	}
	page := session.Cursor{AfterSeq: cur.AfterSeq}
	if cur.Limit > 0 {
		page.Limit = cur.Limit
	}
	return session.PageEntries(entries, page), nil
}

// Metadata implements session.Storage. The server owns the conversation,
// so only its id is known here.
func (s *ConversationsSession) Metadata(ctx context.Context) (session.Metadata, error) {
	id, err := s.ConversationID(ctx)
	if err != nil {
		return session.Metadata{}, err
	}
	return session.Metadata{ID: id}, nil
}

// Entry implements session.Storage by scanning the conversation; the API
// has no per-item fetch.
func (s *ConversationsSession) Entry(ctx context.Context, id string) (*session.Entry, error) {
	if id == "" {
		return nil, nil
	}
	entries, err := s.Entries(ctx, session.Cursor{})
	if err != nil {
		return nil, err
	}
	for i := range entries {
		if entries[i].ID == id {
			return &entries[i], nil
		}
	}
	return nil, nil
}

// listEntries reads the conversation as entries carrying each server item's ID:
// the server is the id authority, and Entry must find them again (spec §2.5e2).
func (s *ConversationsSession) listEntries(ctx context.Context, limit int) ([]session.Entry, error) {
	id, err := s.ConversationID(ctx)
	if err != nil {
		return nil, err
	}

	params := conversations.ItemListParams{Order: conversations.ItemListParamsOrderAsc}
	if limit > 0 {
		// Fetch the newest `limit` items, then reverse to oldest-first below.
		params.Order = conversations.ItemListParamsOrderDesc
		params.Limit = oai.Int(int64(limit))
	}

	var entries []session.Entry
	pager := s.svc.Items.ListAutoPaging(ctx, id, params)
	for pager.Next() {
		raw := pager.Current()
		item, err := conversationItemToInput(raw)
		if err != nil {
			return nil, err
		}
		entry, err := session.NewItemEntry(item, agents.Source{})
		if err != nil {
			return nil, err
		}
		entry.ID = raw.ID
		entries = append(entries, entry)
		if limit > 0 && len(entries) >= limit {
			break
		}
	}
	if err := pager.Err(); err != nil {
		return nil, fmt.Errorf("listing conversation items: %w", withErrorDetail(err))
	}
	if limit > 0 {
		slices.Reverse(entries)
	}
	return entries, nil
}

// conversationItemsBatchLimit is the Conversations API's per-request cap on
// POST /conversations/{id}/items ("You may add up to 20 items at a time").
const conversationItemsBatchLimit = 20

// Append implements session.Storage. It skips non-item entries and unsupported
// reasoning, strips top-level provider_data and optional IDs, and preserves the
// remaining fields, including extensions unknown to the SDK.
func (s *ConversationsSession) Append(ctx context.Context, entries ...session.Entry) error {
	items := make([]agents.InputItem, 0, len(entries))
	for _, e := range entries {
		if e.Kind != session.EntryKindItem {
			continue
		}
		fields, err := sanitizeConversationItem(e.Item)
		if err != nil {
			return err
		}
		if fields != nil {
			items = append(items, param.Override[agents.InputItem](fields))
		}
	}
	if len(items) == 0 {
		return nil
	}
	// Serialized with Clear so an append cannot interleave with the delete
	// that resets the conversation.
	s.mu.Lock()
	defer s.mu.Unlock()
	id, err := s.ensureID(ctx)
	if err != nil {
		return err
	}
	// Each batch commits independently with no rollback, so a failure mid-way
	// leaves a partial turn; the error reports how much was written to reconcile.
	written := 0
	for batch := range slices.Chunk(items, conversationItemsBatchLimit) {
		if _, err := s.svc.Items.New(ctx, id, conversations.ItemNewParams{Items: batch}); err != nil {
			if written > 0 {
				return fmt.Errorf("adding conversation items: failed after writing %d of %d item(s) in prior batches; conversation may be left in a partially written state: %w", written, len(items), withErrorDetail(err))
			}
			return fmt.Errorf("adding conversation items: %w", withErrorDetail(err))
		}
		written += len(batch)
	}
	return nil
}

// The create-item schema requires these top-level IDs. Reasoning has its own rule.
var conversationItemTypesWithRequiredID = map[string]bool{
	"file_search_call":        true,
	"web_search_call":         true,
	"computer_call":           true,
	"code_interpreter_call":   true,
	"image_generation_call":   true,
	"local_shell_call":        true,
	"local_shell_call_output": true,
	"mcp_list_tools":          true,
	"mcp_approval_request":    true,
	"mcp_call":                true,
	"item_reference":          true,
	"program":                 true,
	"program_output":          true,
}

// sanitizeConversationItem strips provider-specific fields and returns nil
// for reasoning that cannot be persisted in a Responses conversation.
func sanitizeConversationItem(raw json.RawMessage) (map[string]json.RawMessage, error) {
	// Validate as usual, but edit the wire fields so extensions and large integers survive.
	if _, err := session.UnmarshalInputItem(raw); err != nil {
		return nil, err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return nil, err
	}
	str := func(key string) string {
		var s string
		_ = json.Unmarshal(fields[key], &s)
		return s
	}
	typ := str("type")
	if typ == "reasoning" {
		encrypted := str("encrypted_content")
		if reasoning.IsForeign(encrypted) || (str("id") == "" && encrypted == "") {
			return nil, nil
		}
	} else if !conversationItemTypesWithRequiredID[typ] {
		delete(fields, "id")
	}
	delete(fields, "provider_data")
	return fields, nil
}

// Clear implements session.Storage by deleting the server-side conversation. A
// fresh conversation is created on the next use.
func (s *ConversationsSession) Clear(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.id == "" {
		return nil
	}
	if _, err := s.svc.Delete(ctx, s.id); err != nil {
		return fmt.Errorf("deleting conversation: %w", withErrorDetail(err))
	}
	s.id = ""
	return nil
}

// conversationItemToInput converts a server conversation item back into an input
// item, reusing the runner's robust decoder.
func conversationItemToInput(item conversations.ConversationItemUnion) (agents.InputItem, error) {
	return session.UnmarshalInputItem([]byte(item.RawJSON()))
}
