package im

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/zzir/agents-go/cmd/agents-server/internal/bridge"
	"github.com/zzir/agents-go/cmd/agents-server/internal/im/slack"
	"github.com/zzir/agents-go/cmd/agents-server/internal/imlimits"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

// VerifyIMVision validates only the selected primary model with a synthetic image.
func (s *Service) VerifyIMVision(ctx context.Context, ownerID, agentID string) (*store.AgentConfig, *store.Provider, error) {
	return s.runner.VerifyIMVision(ctx, ownerID, agentID)
}

const dmImageNotice = "The primary model provider may receive and retain your images. Extracted text may appear in replies, history and memory."

func imageIntent(a *store.IMAccount, client *slack.Client, in *store.IMInbound) string {
	switch {
	case len(in.Files) == 0 || in.BotID != "" || in.SenderID != "" || in.UserID == "":
		return ""
	case !a.ImageReading:
		return "disabled"
	case len(in.Files) > imlimits.MaxImages:
		return "multiple"
	case len(in.ImageFileIDs) != len(in.Files):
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
		return "No images were read. Please attach up to 4 JPEG or PNG images per message."
	case "unsupported":
		return "No images were read. Attach only your own static JPEG or PNG images directly to this message."
	case "oversized":
		return "No images were read. Use up to 12 MiB total and 5 MiB, 12 megapixels and 8,000 pixels per side per image."
	case "missing_scope":
		return "I couldn’t read the images. Ask the app owner to grant files:read or send the details as text."
	case "unavailable":
		return "I couldn’t access all the images. Please attach them again or send the details as text."
	}
	return "I couldn’t process the images with the verified primary model. Please send the details as text."
}

func (s *Service) imageSent(ctx context.Context, r *store.IMRun) error {
	return s.db.SetImageStatus(ctx, r, "sent")
}

// Resolve the current member's original uploads afresh on every segment,
// including approval resume. Only a bounded reason may leave this path.
func (s *Service) images(parent context.Context, r *store.IMRun) ([]bridge.IMImage, error) {
	if !r.DirectRequest() {
		return nil, bridge.ErrIMVision
	}
	ctx, cancel := context.WithTimeout(parent, 30*time.Second)
	defer cancel()
	fail := func(status string) ([]bridge.IMImage, error) {
		if r.ImageStatus == "pending" {
			_ = s.db.SetImageStatus(parent, r, status)
		}
		return nil, bridge.ErrIMVision
	}
	select {
	case s.imageSlots <- struct{}{}:
		defer func() { <-s.imageSlots }()
	case <-ctx.Done():
		return fail("unavailable")
	}
	ids, ts, err := s.db.RunImages(ctx, r)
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
	// Decode one at a time. Never expose an incomplete comparison to the model.
	images := make([]bridge.IMImage, 0, len(ids))
	total := 0
	err = client.ReadImages(ctx, slack.ImageRequest{
		Team: a.TeamID, User: r.Initiator, Channel: r.ChannelID, Thread: r.ThreadTS, TS: ts, FileIDs: ids,
	}, func(data []byte, mime string) error {
		out, kind, reason := normalizeImage(data, mime)
		total += len(out)
		if reason == "oversized" || total > imlimits.MaxBatchBytes {
			return &slack.Error{Code: "image_too_large"}
		}
		if reason != "" {
			return &slack.Error{Code: "invalid_image"}
		}
		images = append(images, bridge.IMImage{Data: out, MIME: kind})
		return nil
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
	if len(images) != len(ids) || len(images) == 0 {
		return fail("unavailable")
	}
	// Download and decode can outlive a policy edit or cancellation.
	if _, _, err := authorize(ctx, client, a, r.ChannelID, r.Initiator); err != nil || client != s.connected(a) {
		return fail("unavailable")
	}
	if current, stamp, err := s.db.RunImages(ctx, r); err != nil || !slices.Equal(current, ids) || stamp != ts {
		return fail("unavailable")
	}
	return images, nil
}
