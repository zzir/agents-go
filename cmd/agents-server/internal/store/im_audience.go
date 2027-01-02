package store

import (
	"context"
	"slices"

	"github.com/uptrace/bun"
)

// AllowsMember checks the installation policy. Slack membership is checked separately.
func (a *IMAccount) AllowsMember(user string) bool {
	return user != "" && (a.Access == "members" || a.Access == "listed" && slices.Contains(a.Members, user))
}

// AllowsChannel checks channel grants. Direct messages use only the member policy.
func (a *IMAccount) AllowsChannel(channel string) bool {
	return channel != "" && (len(a.Channels) == 0 || slices.Contains(a.Channels, channel))
}

// AttachedReplies excludes the bot's own replies from previous access scopes.
func (s *IMStore) AttachedReplies(ctx context.Context, account, channel, thread string, stamps []string) ([]string, error) {
	if len(stamps) == 0 {
		return nil, nil
	}
	var ts []string
	err := s.db.NewSelect().TableExpr("im_outbound AS p").Column("p.posted_ts").
		Join("JOIN im_conversations AS c ON c.session_id=p.session_id AND c.thread_ts=p.thread_ts").
		Join("JOIN im_places AS l ON l.id=c.place_id AND l.account_id=p.account_id AND l.channel_id=p.channel_id").
		Where("p.account_id=? AND p.channel_id=? AND p.thread_ts=? AND p.kind='reply' AND p.status='posted'", account, channel, thread).
		Where("p.posted_ts IN (?)", bun.List(stamps)).Scan(ctx, &ts)
	return ts, err
}

func removedGrant(before, after StringList) bool {
	return slices.ContainsFunc(before, func(id string) bool { return !slices.Contains(after, id) })
}

// A past prompt, summary or chat memory can quote any previously admitted
// speaker. Keep the owner's records, but give future conversations a fresh scope.
func archiveRestrictedPlaces(ctx context.Context, tx bun.Tx, prev, next *IMAccount) error {
	members := next.Access == "listed" && (prev.Access == "members" || removedGrant(prev.Members, next.Members))
	channels := len(next.Channels) != 0 && (len(prev.Channels) == 0 || removedGrant(prev.Channels, next.Channels))
	peers := removedGrant(prev.Peers, next.Peers) || prev.AllowScheduledPeers && !next.AllowScheduledPeers
	agentChanged := prev.AgentConfigID != next.AgentConfigID
	if !members && !channels && !peers && !agentChanged {
		return nil
	}
	if err := archiveAgentMemory(ctx, tx, next.ID); err != nil {
		return err
	}
	var places []IMPlace
	if err := tx.NewSelect().Model(&places).Where("account_id=? AND channel_id IS NOT NULL", next.ID).Scan(ctx); err != nil {
		return err
	}
	var ids []string
	for _, p := range places {
		restricted := members || peers || channels && !next.AllowsChannel(p.ChannelID)
		if p.DM {
			restricted = members && !next.AllowsMember(p.UserID)
		}
		if !agentChanged && !restricted {
			continue
		}
		ids = append(ids, p.ID)
	}
	if len(ids) == 0 {
		return nil
	}
	// Keep in-flight sends for reconciliation, but retire everything still safe to cancel.
	sessions := tx.NewSelect().Model((*Session)(nil)).Column("id").Where("im_place_id IN (?)", bun.List(ids))
	if _, err := tx.NewUpdate().Model((*IMOutbound)(nil)).
		Set("status='cancelled'").Set("error='audience archived'").Set("version=version+1").
		Where("account_id=? AND session_id IN (?) AND status IN ('pending','failed')", next.ID, sessions).Exec(ctx); err != nil {
		return err
	}
	if _, err := tx.NewUpdate().Model((*IMPlace)(nil)).Set("channel_id=NULL").Set("name=name || ' (archived)'").
		Where("id IN (?)", bun.List(ids)).Exec(ctx); err != nil {
		return err
	}
	if _, err := tx.NewDelete().Model((*IMConversation)(nil)).Where("place_id IN (?)", bun.List(ids)).Exec(ctx); err != nil {
		return err
	}
	_, err := tx.NewUpdate().Model((*Session)(nil)).Set("edit_version=edit_version+1").Set("im_kind='detached'").Set("im_account_id=NULL").Set("im_place_id=NULL").
		Where("im_account_id=? AND im_place_id IN (?) AND NOT hidden", next.ID, bun.List(ids)).Exec(ctx)
	return err
}
