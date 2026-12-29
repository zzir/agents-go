// Package followup prepares one-time Slack work and rechecks the requesting member and thread.
package followup

import (
	"context"
	"errors"

	"github.com/zzir/agents-go/cmd/agents-server/internal/im/audience"
	"github.com/zzir/agents-go/cmd/agents-server/internal/im/slack"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

// CheckRequester verifies that a Slack requester can still access the original conversation.
func CheckRequester(ctx context.Context, client *slack.Client, a *store.IMAccount, channel, user string) error {
	ch, _, err := audience.Authorize(ctx, client, a, channel, user)
	if err == nil {
		err = audience.CheckMember(ctx, client, ch, user)
	}
	if e, ok := errors.AsType[*slack.Error](err); ok && !e.Retryable {
		return store.ErrIMAccess
	}
	return err
}

func verifiedRequester(ctx context.Context, db *store.IMStore, client *slack.Client, a *store.IMAccount, tickID, channel string) (string, error) {
	requester, err := db.FollowupRequester(ctx, tickID)
	if err != nil || requester == "" {
		return "", err
	}
	return requester, CheckRequester(ctx, client, a, channel, requester)
}

// CheckOrigin verifies the source independently of destination checks.
// A one-time channel post keeps its original thread but runs in a new session.
func CheckOrigin(ctx context.Context, db *store.IMStore, client *slack.Client, a *store.IMAccount, r *store.IMRun) error {
	if r.Source == "followup" {
		if _, err := verifiedRequester(ctx, db, client, a, r.ScheduleRunID, r.ChannelID); err != nil {
			return err
		}
		thread, err := db.Conversation(ctx, r.SessionID)
		if err != nil {
			return err
		}
		if !r.Proactive || r.Destination != "thread" || r.AllowRelay || r.ScheduleRunID == "" ||
			thread.SessionGen != r.SessionGen || thread.ThreadTS != r.ThreadTS || thread.PlaceID != r.PlaceID {
			return store.ErrIMAccess
		}
		return audience.CheckThread(ctx, client, r.ChannelID, r.ThreadTS)
	}
	parent, err := db.ChannelFollowupOrigin(ctx, r)
	if err != nil || parent == "" {
		return err
	}
	return CheckChannelPost(ctx, db, client, a, r.ScheduleRunID, r.ChannelID, parent)
}

// CheckChannelPost rechecks both the requester and the source thread before a new root post.
func CheckChannelPost(ctx context.Context, db *store.IMStore, client *slack.Client, a *store.IMAccount, tickID, channel, parent string) error {
	if _, err := verifiedRequester(ctx, db, client, a, tickID, channel); err != nil {
		return err
	}
	return audience.CheckThread(ctx, client, channel, parent)
}

// RetireControls removes a stale button without replacing the checked reply.
// A lost edit acknowledgement can safely replay the same edit.
func RetireControls(ctx context.Context, db *store.IMStore, client *slack.Client, a *store.IMAccount) {
	controls, err := db.FinishedFollowupControls(ctx, a)
	if err != nil {
		return
	}
	for _, p := range controls {
		ch, err := client.Channel(ctx, p.ChannelID)
		if err != nil || !audience.Allowed(a, ch, p.UserID) {
			continue
		}
		if _, err = db.CheckAccount(ctx, a.ID, a.Version); err != nil {
			return
		}
		var note string
		switch p.Status {
		case "cancelled":
			note = "Follow-up cancelled."
		case "skipped":
			note = "Follow-up skipped."
		case "changed":
			note = "Follow-up changed in the workbench."
		}
		if err = client.UpdateFollowup(ctx, p.ChannelID, p.PostedTS, p.Text, note); err == nil {
			_ = db.RetireFollowupControl(ctx, p.OutboundID)
		}
	}
}
