package followup

import (
	"context"
	"errors"
	"time"

	"github.com/zzir/agents-go/cmd/agents-server/internal/im/audience"
	"github.com/zzir/agents-go/cmd/agents-server/internal/im/slack"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

// Prepare returns no run while the thread is busy. The tick stays pending until claimed.
func Prepare(ctx context.Context, db *store.IMStore, client *slack.Client, a *store.IMAccount, t *store.IMScheduleRun) (*store.IMRun, error) {
	if busy, err := db.ThreadBusy(ctx, a.ID, t.ChannelID, t.ThreadTS); err != nil || busy {
		return nil, err
	}
	conv, err := db.Conversation(ctx, t.SessionID)
	if err != nil {
		return nil, err
	}
	if conv.SessionGen != t.SessionGen || conv.ThreadTS != t.ThreadTS || t.DM != (t.UserID != "") {
		return nil, store.ErrIMAccess
	}
	if err := audience.CheckThread(ctx, client, t.ChannelID, t.ThreadTS); err != nil {
		return nil, err
	}
	requester, err := verifiedRequester(ctx, db, client, a, t.ID, t.ChannelID)
	if err != nil {
		return nil, err
	}
	author := "workbench owner"
	if requester != "" {
		author = "Slack member " + requester
	}
	input := "[Scheduled follow-up · " + author + "]\n" + t.Brief
	covered := ""
	if !t.DM && !t.FixedMessage {
		exclude, files, err := db.HistoryExclusions(ctx, a.ID, t.ChannelID, t.ThreadTS)
		if err != nil {
			return nil, err
		}
		h, err := audience.History(ctx, db, client, a, "", false, slack.HistoryQuery{
			ChannelID: t.ChannelID, ThreadTS: t.ThreadTS, After: conv.SeenTS, Exclude: exclude, ExcludeFiles: files,
		})
		if err != nil {
			if e, ok := errors.AsType[*slack.Error](err); ok && e.Retryable {
				return nil, err
			}
			return nil, store.ErrIMAccess
		}
		if len(h.Messages) > 0 {
			covered = h.Messages[len(h.Messages)-1].TS
		}
		input = audience.Prefix(h) + input
	}
	if t.Silent {
		input += "\n\nIf the check succeeded and there is nothing to report, call reply_to_chat with exactly NOTHING_TO_REPORT."
	}
	now := time.Now().UTC()
	r := &store.IMRun{
		ID: store.NewID(), SessionID: t.SessionID, SessionGen: t.SessionGen, AccountID: a.ID, PlaceID: conv.PlaceID,
		AgentConfigID: a.AgentConfigID, InputID: t.ID, ScheduleRunID: t.ID, Source: "followup", Proactive: true,
		Destination: "thread", ChannelID: t.ChannelID, ThreadTS: t.ThreadTS, Initiator: t.UserID,
		Status: "running", Original: t.Brief, Input: input, CoveredTS: covered, Version: a.Version, CreatedAt: now, UpdatedAt: now,
	}
	return r, nil
}
