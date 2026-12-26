package bridge

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/zzir/agents-go/agents"
	"github.com/zzir/agents-go/agents/session"
	"github.com/zzir/agents-go/cmd/agents-server/internal/attachments"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

// RunInput is what a person's message carries into a run: the text, and the
// image attachments uploaded beforehand (invariant 57); every other path is text-only.
type RunInput struct {
	// Direct identifies personal messages submitted through the chat transports.
	Direct bool
	// Intent and AbandonRunID record the sender's choice for an IM session.
	Intent       string
	InputID      string
	AbandonRunID string
	// im can be set only by one of the two launch paths that persist IM runs.
	im            bool
	Text          string
	AttachmentIDs []string
	// WithholdTrust starts the run without the session's standing command
	// trust: a trigger's turn, or a wake-up reporting work one started.
	WithholdTrust bool
}

// TextInput is the text-only RunInput every internal caller passes.
func TextInput(text string) RunInput { return RunInput{Text: text} }

// items builds the run's input items: plain text keeps the SDK's string shape, else
// one message of input_image parts holding sentinel urls (attachment_hydrate.go).
func (in RunInput) items() []agents.InputItem {
	if len(in.AttachmentIDs) == 0 {
		return agents.InputItemsFromText(in.Text)
	}
	urls := make([]string, 0, len(in.AttachmentIDs))
	for _, id := range in.AttachmentIDs {
		urls = append(urls, store.AttachmentSentinelURL(id))
	}
	item, err := imageMessage(in.Text, urls)
	if err != nil {
		return agents.InputItemsFromText(in.Text)
	}
	return []agents.InputItem{item}
}

// imageMessage is also used at the IM model boundary, where its URL exists
// only on the outgoing request and never in the SDK's run state.
func imageMessage(text string, urls []string) (agents.InputItem, error) {
	type part struct {
		Type     string `json:"type"`
		Text     string `json:"text,omitempty"`
		ImageURL string `json:"image_url,omitempty"`
		Detail   string `json:"detail,omitempty"`
	}
	parts := make([]part, 0, len(urls)+1)
	if text != "" {
		parts = append(parts, part{Type: "input_text", Text: text})
	}
	for _, url := range urls {
		parts = append(parts, part{Type: "input_image", ImageURL: url, Detail: "auto"})
	}
	raw, err := json.Marshal(map[string]any{"type": "message", "role": "user", "content": parts})
	if err != nil {
		return agents.InputItem{}, err
	}
	return session.UnmarshalInputItem(raw)
}

// validateAttachments checks a run's attachment_ids: bounded in count, present,
// and owned by the session's owner (a foreign id reads as missing).
func (r *Runner) validateAttachments(ctx context.Context, ownerID string, ids []string) (map[string]store.Attachment, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	if len(ids) > attachments.MaxPerMessage {
		return nil, fmt.Errorf("a message carries at most %d images, got %d", attachments.MaxPerMessage, len(ids))
	}
	meta, err := r.Deps.Attachments.MetaBatch(ctx, ids)
	if err != nil {
		return nil, err
	}
	for _, id := range ids {
		a, ok := meta[id]
		if !ok || (ownerID != "" && a.OwnerID != ownerID) {
			return nil, fmt.Errorf("attachment %s not found", id)
		}
	}
	return meta, nil
}
