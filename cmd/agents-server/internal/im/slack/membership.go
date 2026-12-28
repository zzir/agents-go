package slack

import (
	"cmp"
	"context"
	"net/url"
	"strings"
)

// User retains the display name, preferred clock and membership evidence.
type User struct {
	ID, TeamID, Name string
	TimeZone         string
	member           bool
}

// Member reports whether the user is an active, full human member of the workspace.
func (u User) Member(teamID string) bool {
	return teamID != "" && u.TeamID == teamID && u.member
}

// User checks a user's identity against users.info.
func (c *Client) User(ctx context.Context, id string) (User, error) {
	var result struct {
		User struct {
			ID, Name string
			TimeZone string `json:"tz"`
			TeamID   string `json:"team_id"`
			RealName string `json:"real_name"`
			Profile  struct {
				DisplayName string `json:"display_name"`
			}
			Deleted     *bool
			Bot         *bool `json:"is_bot"`
			Guest       *bool `json:"is_restricted"`
			Single      *bool `json:"is_ultra_restricted"`
			External    bool  `json:"is_external"`
			Stranger    bool  `json:"is_stranger"`
			Invited     bool  `json:"is_invited_user"`
			ProfileOnly bool  `json:"is_profile_only_user"`
			Workflow    bool  `json:"is_workflow_bot"`
			Agentforce  bool  `json:"is_agentforce_bot"`
		}
	}
	if err := c.api(ctx, "users.info", url.Values{"user": {id}}, &result); err != nil {
		return User{}, err
	}
	u := result.User
	if id == "" || u.ID != id {
		return User{}, transient("user_mismatch", false)
	}
	if u.Bot == nil || u.Guest == nil || u.Single == nil || u.Deleted == nil || u.TeamID == "" {
		return User{}, transient("user_incomplete", false)
	}
	name := cmp.Or(strings.TrimSpace(u.Profile.DisplayName), strings.TrimSpace(u.RealName), u.Name, id)
	member := id != "USLACKBOT" && !*u.Deleted && !*u.Bot && !*u.Guest && !*u.Single &&
		!u.External && !u.Stranger && !u.Invited && !u.ProfileOnly && !u.Workflow && !u.Agentforce
	return User{ID: id, TeamID: u.TeamID, Name: name, TimeZone: u.TimeZone, member: member}, nil
}

// Channel describes a single DM or an internal channel from conversations.info.
type Channel struct {
	ID, Name, UserID string
	DM               bool
	internal         bool
	teamID           string
}

// Allowed checks the bot's channel access or the exact DM counterpart.
func (ch Channel) Allowed(teamID, userID string) bool {
	if teamID == "" || !ch.internal || (ch.teamID != "" && ch.teamID != teamID) {
		return false
	}
	if ch.DM {
		return userID != "" && ch.UserID == userID
	}
	return true
}

// Channel checks the current conversation type, sharing and membership.
func (c *Client) Channel(ctx context.Context, id string) (Channel, error) {
	var result struct {
		Channel struct {
			ID, Name, User string
			TeamID         string   `json:"context_team_id"`
			IsChannel      bool     `json:"is_channel"`
			IsGroup        bool     `json:"is_group"`
			IM             bool     `json:"is_im"`
			MPIM           bool     `json:"is_mpim"`
			Member         *bool    `json:"is_member"`
			Shared         *bool    `json:"is_shared"`
			ExtShared      bool     `json:"is_ext_shared"`
			ExtWSShared    bool     `json:"is_ext_ws_shared"`
			OrgShared      bool     `json:"is_org_shared"`
			Pending        bool     `json:"is_pending_ext_shared"`
			PendingIDs     []string `json:"pending_connected_team_ids"`
			SharedIDs      []string `json:"shared_team_ids"`
			Archived       bool     `json:"is_archived"`
			Frozen         bool     `json:"is_frozen"`
			ReadOnly       bool     `json:"is_read_only"`
			NonThreadable  bool     `json:"is_non_threadable"`
		}
	}
	if err := c.api(ctx, "conversations.info", url.Values{"channel": {id}}, &result); err != nil {
		return Channel{}, err
	}
	ch := result.Channel
	if id == "" || ch.ID != id {
		return Channel{}, transient("channel_mismatch", false)
	}
	out := Channel{ID: id, Name: ch.Name, DM: ch.IM, UserID: ch.User, teamID: ch.TeamID}
	if ch.MPIM || ch.Archived || ch.Frozen || ch.ReadOnly || ch.NonThreadable ||
		ch.ExtShared || ch.ExtWSShared || ch.OrgShared || ch.Pending || len(ch.PendingIDs) > 0 || (ch.Shared != nil && *ch.Shared) {
		return out, nil
	}
	for _, team := range ch.SharedIDs {
		if out.teamID == "" {
			out.teamID = team
		}
		if team != out.teamID {
			return out, nil
		}
	}
	if ch.IM {
		out.internal = ch.User != "" && !ch.IsChannel && !ch.IsGroup
		return out, nil
	}
	if !ch.IsChannel && !ch.IsGroup || ch.Shared == nil {
		return Channel{}, transient("channel_incomplete", false)
	}
	if ch.Member != nil {
		out.internal = *ch.Member
		return out, nil
	}
	// Some conversations.info responses omit the caller's membership flag.
	identity := c.identity.Load()
	if identity == nil {
		return Channel{}, transient("identity_unverified", false)
	}
	member, err := c.IsMember(ctx, id, identity.BotUserID)
	out.internal = member
	return out, err
}

// IsMember verifies a particular user's channel membership across all pages.
func (c *Client) IsMember(ctx context.Context, channel, user string) (bool, error) {
	if channel == "" || user == "" {
		return false, &Error{Code: "invalid_arguments"}
	}
	params := url.Values{"channel": {channel}, "limit": {"200"}}
	seen := map[string]bool{}
	for {
		var page struct {
			Members []string
			Meta    metadata `json:"response_metadata"`
		}
		if err := c.api(ctx, "conversations.members", params, &page); err != nil {
			return false, err
		}
		for _, id := range page.Members {
			if id == user {
				return true, nil
			}
		}
		if page.Meta.NextCursor == "" {
			return false, nil
		}
		if seen[page.Meta.NextCursor] {
			return false, transient("repeated_cursor", false)
		}
		seen[page.Meta.NextCursor] = true
		params.Set("cursor", page.Meta.NextCursor)
	}
}

// OpenDM opens or looks up a one-to-one conversation with a Slack user.
func (c *Client) OpenDM(ctx context.Context, userID string) (string, error) {
	if userID == "" || strings.ContainsAny(userID, ", \n\t\r") {
		return "", &Error{Code: "invalid_user"}
	}
	var result struct{ Channel struct{ ID string } }
	if err := c.api(ctx, "conversations.open", url.Values{"users": {userID}}, &result); err != nil {
		return "", err
	}
	if result.Channel.ID == "" {
		return "", transient("invalid_response", false)
	}
	return result.Channel.ID, nil
}
