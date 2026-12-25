package mcpservers

import "testing"

func TestBlockedInIM(t *testing.T) {
	if !BlockedInIM("inbox", ToolPrefix("inbox")+"dispatch", true) || BlockedInIM("inbox", ToolPrefix("inbox")+"read_thread", true) {
		t.Fatal("the official Slack endpoint must use the Slack read list under any display name")
	}
	for _, tc := range []struct {
		server  string
		blocked bool
		methods []string
	}{
		{"team", true, []string{
			"chat.postMessage", "chat.postEphemeral", "chat:UPDATE", "send_message", "post-reply",
			"chat.scheduleMessage", "post_to_channel", "reply_to_thread", "chat.startStream",
			"files.uploadV2", "files.completeUploadExternal", "conversations.invite", "join_channel",
			"apps.permissions.request", "set_oauth_scopes", "auth.revoke", "slack.api_call",
			"upload_file", "reply_to_message", "post_channel_message", "add_reaction", "invite_users_to_channel",
		}},
		{"Team-Slack", true, []string{"api", "upload_file", "invite_user", "dispatch", "get_upload_url"}},
		{"team", false, []string{
			"slack_search_messages", "slack_get_thread_replies", "slack_read_channel", "slack_list_channels",
			"search", "update_issue", "get_messages", "list_oauth_scopes", "conversations.history",
			"get_slack_messages", "mcp__slack__list_channels",
		}},
		{"Team-Slack", false, []string{
			"users.info", "users.lookupByEmail", "conversations.replies", "chat.getPermalink", "read_thread",
			"search_public_and_private", "search", "list_channels", "get_channel_history", "get_user_profile",
		}},
		{"send_message", false, []string{"search"}},
	} {
		for _, name := range tc.methods {
			exposed := ToolPrefix(tc.server) + name
			if got := BlockedInIM(tc.server, exposed, false); got != tc.blocked {
				t.Errorf("BlockedInIM(%q) = %v, want %v", exposed, got, tc.blocked)
			}
		}
	}
}
