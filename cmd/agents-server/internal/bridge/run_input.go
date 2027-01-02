package bridge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/zzir/agents-go/agents"
	"github.com/zzir/agents-go/agents/session"
	"github.com/zzir/agents-go/cmd/agents-server/internal/attachments"
	"github.com/zzir/agents-go/cmd/agents-server/internal/protocol"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

// RunInput is what a person's message carries into a run: the text, and the
// image attachments uploaded beforehand (invariant 57); every other path is text-only.
type RunInput struct {
	// Admission pins a personal message to the session authorized by the transport.
	Admission *store.Session
	// Direct identifies personal messages submitted through the chat transports.
	Direct bool
	// Intent and AbandonRunID record the sender's choice for an IM session.
	Intent       string
	InputID      string
	AbandonRunID string
	// A failed queue claim must not immediately retry itself on withdrawal.
	fromOrder bool
	// im can be set only by one of the two launch paths that persist IM runs.
	im            bool
	Text          string
	AttachmentIDs []string
	attachments   []protocol.AttachmentRef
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

var (
	// ErrInvalidAttachment identifies uploads the sender must remove or replace.
	ErrInvalidAttachment = errors.New("invalid attachment")
	// ErrAttachmentStorage means the workbench cannot serve uploaded images.
	ErrAttachmentStorage = errors.New("image attachments are not configured — an admin must fill the Attachment storage settings")
	errVisionDisabled    = fmt.Errorf("%w: this agent does not accept images — enable Vision in its Behavior settings", ErrInvalidAttachment)
)

// Check uploads before a send can bind the workspace or supersede an approval.
// Local IM input uses the connection's agent, even when the request omitted it.
func (r *Runner) prepareAttachments(ctx context.Context, in *RunInput, ownerID, agentID string) error {
	ids := in.AttachmentIDs
	if len(ids) == 0 {
		return nil
	}
	if len(ids) > attachments.MaxPerMessage {
		return fmt.Errorf("%w: a message carries at most %d images, got %d", ErrInvalidAttachment, attachments.MaxPerMessage, len(ids))
	}
	meta, err := r.Deps.Attachments.MetaBatch(ctx, ids)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if a, ok := meta[id]; !ok || a.OwnerID != ownerID {
			return fmt.Errorf("%w: attachment %s not found", ErrInvalidAttachment, id)
		}
	}
	ac, err := r.Deps.AgentConfigs.Runnable(ctx, agentID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return err
	}
	if err != nil || !store.Visible(ac.Scope, ac.OwnerID, ownerID, false) {
		return fmt.Errorf("%w: agent not found", ErrInvalidAttachment)
	}
	if !ac.Behavior.Vision {
		return errVisionDisabled
	}
	cfg := r.Deps.SettingReader.S3Config(ctx)
	if !cfg.Complete() {
		return ErrAttachmentStorage
	}
	for _, id := range ids {
		in.attachments = append(in.attachments, protocol.AttachmentRef{ID: id, URL: attachments.PublicURL(cfg.PublicBaseURL, meta[id].Key)})
	}
	return nil
}
