package slack

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestManifest(t *testing.T) {
	for _, pair := range [][2]string{{"", "desc"}, {"name", " "}, {strings.Repeat("中", 36), "desc"}, {"name", strings.Repeat("中", 301)}} {
		if _, err := Manifest(pair[0], pair[1]); err == nil {
			t.Fatalf("manifest accepted %v", pair)
		}
	}
	raw, err := Manifest(strings.Repeat("机", 35), strings.Repeat("人", 300))
	if err != nil {
		t.Fatal(err)
	}
	var manifest struct {
		OAuth    struct{ Scopes map[string][]string } `json:"oauth_config"`
		Display  struct{ Name, Description string }   `json:"display_information"`
		Features struct {
			Agent struct {
				Description string `json:"agent_description"`
			} `json:"agent_view"`
		}
		Settings struct {
			Socket bool `json:"socket_mode_enabled"`
			Events struct {
				Bot []string `json:"bot_events"`
			} `json:"event_subscriptions"`
		}
	}
	if err := json.Unmarshal(raw, &manifest); err != nil {
		t.Fatal(err)
	}
	privacy := manifest.Display.Description
	if utf8.RuneCountInString(privacy) > 140 || !strings.Contains(privacy, "read and retain your DMs") ||
		!strings.Contains(privacy, "shared DM memory") || !strings.Contains(privacy, "delete each separately") {
		t.Fatal("missing or invalid Slack profile notice", privacy)
	}
	if manifest.Display.Name != strings.Repeat("机", 35) || manifest.Features.Agent.Description != strings.Repeat("人", 300) {
		t.Fatal("profile notice displaced the name or role")
	}
	if !manifest.Settings.Socket || len(manifest.OAuth.Scopes) != 1 ||
		!slices.Contains(manifest.OAuth.Scopes["bot"], "im:read") || !slices.Equal(manifest.Settings.Events.Bot, []string{"app_mention", "message.channels", "message.groups", "message.im", "agent_session_stopped"}) {
		t.Fatal(string(raw))
	}
}

func TestInputFormatting(t *testing.T) {
	body := Input("<@U1> Hi <@U2|Alice> <#C|team> <!here> &lt;@U1&gt; &amp; &quot;", "U1", []string{"notes\nx.md"})
	if want := "Hi @Alice #team @here <@U1> & &quot;\n[Unread attachment · notes x.md]"; body != want {
		t.Errorf("got %q", body)
	}
	body = strings.Join(Split("Hi <@U1> <!subteam^S1> <!here> @channel @everyone @here"), "")
	for _, token := range []string{"<@", "<!", "@channel", "@everyone", "@here"} {
		if strings.Contains(body, token) {
			t.Fatalf("active reference %q", body)
		}
	}
}

func TestMarkdownSplitting(t *testing.T) {
	full := strings.Repeat("🤖", 4*maxChars)
	if parts := Split(full); len(parts) != 4 || strings.Join(parts, "") != full {
		t.Error("truncated a four-message reply")
	}
	a := strings.Repeat("a", 9000) + "\n\n"
	if p := Split(a + strings.Repeat("b", 5000)); len(p) != 2 || p[0] != a {
		t.Fatal("missing paragraph break")
	}
	for _, n := range []int{1, maxChars - 5, maxChars, 2 * maxChars, 6 * maxChars} {
		text := "```go\n" + strings.Repeat("中", n) + "\n```"
		parts := Split(text)
		if len(parts) == 0 || len(parts) > 4 {
			t.Fatalf("part count for %d: %d", n, len(parts))
		}
		for _, p := range parts {
			if !utf8.ValidString(p) || utf8.RuneCountInString(p) > maxChars || !strings.HasPrefix(p, "```go\n") || openFence(p) != "" {
				t.Errorf("malformed part for %d, length %d", n, utf8.RuneCountInString(p))
			}
		}
		if strings.Contains(parts[len(parts)-1], "[Reply truncated]") != (n > 4*maxChars) {
			t.Fatal("wrong truncation marker")
		}
	}
}
