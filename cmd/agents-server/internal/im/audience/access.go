// Package audience checks Slack identities and destinations shared by the IM workflows.
package audience

import (
	"context"
	"errors"

	"github.com/zzir/agents-go/cmd/agents-server/internal/im/slack"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

// Allowed checks the channel policy or the exact DM counterpart.
func Allowed(a *store.IMAccount, ch slack.Channel, user string) bool {
	if !ch.Allowed(a.TeamID, user) {
		return false
	}
	return ch.DM || a.AllowsChannel(ch.ID)
}

// Authorize verifies the conversation and the requesting member against live Slack data.
func Authorize(ctx context.Context, client *slack.Client, a *store.IMAccount, channel, user string) (slack.Channel, slack.User, error) {
	ch, err := client.Channel(ctx, channel)
	if err != nil {
		return ch, slack.User{}, err
	}
	if !Allowed(a, ch, user) {
		return ch, slack.User{}, store.ErrIMAccess
	}
	u, err := client.User(ctx, user)
	if err != nil {
		return ch, u, err
	}
	if !u.Member(a.TeamID) || !a.AllowsMember(user) {
		return ch, u, store.ErrIMAccess
	}
	return ch, u, nil
}

// Target permits a missing user only for an explicitly proactive channel destination.
func Target(ctx context.Context, client *slack.Client, a *store.IMAccount, channel, user string, proactive bool) (slack.Channel, slack.User, error) {
	if user != "" {
		return Authorize(ctx, client, a, channel, user)
	}
	if !proactive || !a.AllowsChannel(channel) {
		return slack.Channel{}, slack.User{}, store.ErrIMAccess
	}
	ch, err := client.Channel(ctx, channel)
	if err == nil && (ch.DM || !ch.Allowed(a.TeamID, "")) {
		err = store.ErrIMAccess
	}
	return ch, slack.User{}, err
}

// CheckMember confirms current channel membership after authorization has identified the user.
func CheckMember(ctx context.Context, client *slack.Client, ch slack.Channel, user string) error {
	if ch.DM {
		return nil
	}
	member, err := client.IsMember(ctx, ch.ID, user)
	if err == nil && !member {
		return store.ErrIMAccess
	}
	return err
}

// CheckThread keeps transient Slack failures distinct from loss of the parent message.
func CheckThread(ctx context.Context, client *slack.Client, channel, thread string) error {
	err := client.CheckThread(ctx, channel, thread)
	if e, ok := errors.AsType[*slack.Error](err); ok && !e.Retryable {
		return store.ErrIMAccess
	}
	return err
}
