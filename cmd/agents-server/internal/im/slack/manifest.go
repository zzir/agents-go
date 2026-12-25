package slack

import (
	"encoding/json"
	"errors"
	"strings"
	"unicode/utf8"
)

// Manifest builds an internal, bot-only app. The app-level token is created separately.
func Manifest(name, description string) (json.RawMessage, error) {
	return AppManifest(name, description, ManifestOptions{})
}

// ManifestOptions selects only the channel and file permissions the app needs.
type ManifestOptions struct {
	Personal bool
	Replies  bool
	Images   bool
}

// AppManifest includes optional file scopes in a bot-only manifest.
func AppManifest(name, description string, options ManifestOptions) (json.RawMessage, error) {
	name = strings.TrimSpace(name)
	description = strings.TrimSpace(description)
	if name == "" || utf8.RuneCountInString(name) > 35 {
		return nil, errors.New("app name must be 1–35 characters")
	}
	if description == "" || utf8.RuneCountInString(description) > 300 {
		return nil, errors.New("agent description must be 1–300 characters")
	}
	scopes := []string{"assistant:write", "chat:write", "im:history", "im:read", "im:write", "users:read"}
	events := []string{"message.im", "agent_session_stopped"}
	if !options.Personal {
		scopes = append(scopes, "app_mentions:read", "channels:history", "groups:history", "channels:read", "groups:read")
		events = append([]string{"app_mention"}, events...)
	}
	if options.Replies {
		scopes = append(scopes, "files:write")
	}
	if options.Images {
		scopes = append(scopes, "files:read")
	}
	return json.MarshalIndent(map[string]any{
		"display_information": map[string]string{"name": name},
		"features": map[string]any{
			"agent_view": map[string]string{"agent_description": description},
			"app_home":   map[string]bool{"messages_tab_enabled": true, "messages_tab_read_only_enabled": false},
			"bot_user":   map[string]any{"display_name": name, "always_online": true},
		},
		"oauth_config": map[string]any{"scopes": map[string][]string{"bot": scopes}},
		"settings": map[string]any{
			"event_subscriptions": map[string][]string{"bot_events": events},
			"interactivity":       map[string]bool{"is_enabled": true},
			"socket_mode_enabled": true,
		},
	}, "", "  ")
}
