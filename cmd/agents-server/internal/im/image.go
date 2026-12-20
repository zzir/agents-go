package im

import (
	"context"
	"errors"
	"time"

	"github.com/zzir/agents-go/cmd/agents-server/internal/bridge"
	"github.com/zzir/agents-go/cmd/agents-server/internal/im/slack"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

// VerifyIMVision validates only the selected primary model with a synthetic image.
func (s *Service) VerifyIMVision(ctx context.Context, ownerID, agentID string) (*store.AgentConfig, *store.Provider, error) {
	return s.runner.VerifyIMVision(ctx, ownerID, agentID)
}

func imageIntent(a *store.IMAccount, client *slack.Client, in *store.IMInbound) string {
	switch {
	case len(in.Files) == 0 || in.BotID != "" || in.SenderID != "" || in.UserID == "":
		return ""
	case !a.ImageReading:
		return "disabled"
	case len(in.Files) != 1:
		return "multiple"
	case in.ImageFileID == "":
		return "unsupported"
	}
	if allowed, known := client.HasScope("files:read"); known && !allowed {
		return "missing_scope"
	}
	return "pending"
}

func imageNotice(status string) string {
	switch status {
	case "disabled":
		return "Attachments stay unread on this connection. Please send the relevant details as text."
	case "multiple":
		return "I couldn’t read these attachments. Please upload one JPEG or PNG at a time."
	case "unsupported":
		return "I couldn’t read this attachment. Please upload a static JPEG or PNG directly in your message."
	case "oversized":
		return "This image is too large. Please send a smaller image (5 MiB, 12 megapixels and 8,000 pixels per side at most)."
	case "missing_scope":
		return "I couldn’t read the image. Ask the app owner to grant files:read or send the details as text."
	case "unavailable":
		return "I couldn’t access the image. Please attach it again or send the details as text."
	}
	return "I couldn’t process the image with the verified primary model. Please send the details as text."
}

func (s *Service) imageSent(ctx context.Context, r *store.IMRun) error {
	return s.db.SetImageStatus(ctx, r, "sent")
}

// Resolve the current member's original upload afresh on every segment,
// including approval resume. Only a bounded reason may leave this path.
func (s *Service) image(parent context.Context, r *store.IMRun) ([]byte, string, error) {
	if !directReply(r) {
		return nil, "", bridge.ErrIMVision
	}
	ctx, cancel := context.WithTimeout(parent, 30*time.Second)
	defer cancel()
	fail := func(status string) ([]byte, string, error) {
		if r.ImageStatus == "pending" {
			_ = s.db.SetImageStatus(parent, r, status)
		}
		return nil, "", bridge.ErrIMVision
	}
	select {
	case s.imageSlots <- struct{}{}:
		defer func() { <-s.imageSlots }()
	case <-ctx.Done():
		return fail("unavailable")
	}
	id, ts, err := s.db.RunImage(ctx, r)
	if errors.Is(err, store.ErrIMImageNotice) {
		return fail("unavailable")
	}
	if err != nil {
		return fail("model_changed")
	}
	a, err := s.db.CheckAccount(ctx, r.AccountID, r.Version)
	if err != nil || !a.ImageReading {
		return fail("unavailable")
	}
	client := s.connected(a)
	if client == nil {
		return fail("unavailable")
	}
	if _, _, err := authorize(ctx, client, a, r.ChannelID, r.Initiator); err != nil {
		return fail("unavailable")
	}
	data, mime, err := client.ReadImage(ctx, slack.ImageRequest{
		Team: a.TeamID, User: r.Initiator, Channel: r.ChannelID, Thread: r.ThreadTS, TS: ts, FileID: id,
	})
	if err != nil {
		if e, ok := errors.AsType[*slack.Error](err); ok {
			switch e.Code {
			case "missing_scope":
				return fail("missing_scope")
			case "image_too_large":
				return fail("oversized")
			case "invalid_image":
				return fail("unsupported")
			}
		}
		return fail("unavailable")
	}
	out, mime, reason := normalizeImage(data, mime)
	if reason != "" {
		return fail(reason)
	}
	// Download and decode can outlive a policy edit or cancellation.
	if _, _, err := authorize(ctx, client, a, r.ChannelID, r.Initiator); err != nil || client != s.connected(a) {
		return fail("unavailable")
	}
	if current, stamp, err := s.db.RunImage(ctx, r); err != nil || current != id || stamp != ts {
		return fail("unavailable")
	}
	return out, mime, nil
}
