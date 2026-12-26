package handler

import "testing"

// The persisted OAuth grant is bound to endpoint + auth mode + client id + scopes;
// moving any of them must read as an identity change (the update then clears
// the grant), while touching anything else must not.
func TestOAuthIdentityChanged(t *testing.T) {
	base := `{"endpoint":"https://a/mcp","auth_mode":"oauth","oauth_client_id":"c1","oauth_scopes":"s"}`
	for _, tc := range []struct {
		name string
		next string
		want bool
	}{
		{"unchanged", base, false},
		{"endpoint moved", `{"endpoint":"https://b/mcp","auth_mode":"oauth","oauth_client_id":"c1"}`, true},
		{"auth mode moved", `{"endpoint":"https://a/mcp","auth_mode":"header","oauth_client_id":"c1"}`, true},
		{"client id moved", `{"endpoint":"https://a/mcp","auth_mode":"oauth","oauth_client_id":"c2"}`, true},
		{"scope changed", `{"endpoint":"https://a/mcp","auth_mode":"oauth","oauth_client_id":"c1","oauth_scopes":"other"}`, true},
		{"tools changed", `{"endpoint":"https://a/mcp","auth_mode":"oauth","oauth_client_id":"c1","oauth_scopes":"s","enabled_tools":[]}`, false},
		{"unparseable keeps the grant", `{`, false},
	} {
		if got := oauthIdentityChanged([]byte(tc.next), []byte(base)); got != tc.want {
			t.Errorf("%s: oauthIdentityChanged = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestOAuthIdentitySlackDefaults(t *testing.T) {
	const base = `{"endpoint":"https://mcp.slack.com/mcp","auth_mode":"oauth"`
	implicit := []byte(base + `}`)
	explicit := []byte(base + `,"oauth_scopes":"search:read.public im:history search:read.private search:read.mpim search:read.im"}`)
	if oauthIdentityChanged(explicit, implicit) {
		t.Fatal("spelling out the default scopes should preserve the grant")
	}
	dmOnly := []byte(base + `,"oauth_scopes":"im:history search:read.im"}`)
	if !oauthIdentityChanged(implicit, dmOnly) {
		t.Fatal("switching from explicit DM-only scopes to the defaults should require authorization")
	}
}
