package im

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zzir/agents-go/cmd/agents-server/internal/bridge"
	"github.com/zzir/agents-go/cmd/agents-server/internal/im/slack"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
	"github.com/zzir/agents-go/cmd/agents-server/internal/testdb"
)

func TestPersonalDMPolicy(t *testing.T) {
	ctx := t.Context()
	s, team := testDeliveryService(t, testdb.New(t))
	a := &store.IMAccount{OwnerID: team.OwnerID, Name: "mine", AgentConfigID: team.AgentConfigID, Enabled: true,
		Access: "personal", Members: store.StringList{"U1"}, BotToken: "bot", AppToken: "app"}
	if err := s.db.SaveAccount(ctx, a, "********"); err != nil {
		t.Fatal(err)
	}
	var inactive atomic.Bool
	var sent atomic.Int32
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case "/api/users.info":
			if req.FormValue("user") != "U1" {
				t.Error("looked up another member")
			}
			_, _ = fmt.Fprintf(w, `{"ok":true,"user":{"id":"U1","team_id":"T","is_bot":false,"deleted":%v,"is_restricted":false,"is_ultra_restricted":false}}`, inactive.Load())
		case "/api/conversations.info":
			switch req.FormValue("channel") {
			case "D1":
				_, _ = fmt.Fprint(w, `{"ok":true,"channel":{"id":"D1","is_im":true,"user":"U1"}}`)
			case "D2":
				_, _ = fmt.Fprint(w, `{"ok":true,"channel":{"id":"D2","is_im":true,"user":"U2"}}`)
			case "C1":
				_, _ = fmt.Fprint(w, `{"ok":true,"channel":{"id":"C1","is_channel":true,"is_member":true,"is_shared":false}}`)
			default:
				t.Error("unexpected conversation")
			}
		case "/api/conversations.open":
			if req.FormValue("users") != "U1" {
				t.Error("opened an unauthorized DM")
			}
			_, _ = fmt.Fprint(w, `{"ok":true,"channel":{"id":"D1"}}`)
		case "/api/chat.postMessage":
			sent.Add(1)
			_, _ = fmt.Fprint(w, `{"ok":true,"channel":"D1","ts":"100.001"}`)
		default:
			t.Error(req.URL.Path)
		}
	}))
	defer remote.Close()
	client := slack.NewTestClient("bot", "app", remote.URL)
	a.TeamID, a.AppID, a.BotID, a.BotUserID = "another", "A2", "B2", "UB2"
	if err := s.verifyAccount(ctx, client, a); !errors.Is(err, store.ErrIMAccess) || a.Verified {
		t.Fatal("pinned a different Slack team", err)
	}
	a.TeamID = "T"
	inactive.Store(true)
	if err := s.verifyAccount(ctx, client, a); !errors.Is(err, store.ErrIMAccess) || a.Verified {
		t.Fatal("pinned an inactive member", err)
	}
	inactive.Store(false)
	if err := s.verifyAccount(ctx, client, a); err != nil {
		t.Fatal(err)
	}
	c := &connection{account: *a, client: client, status: "connected"}
	s.accounts[a.ID] = c
	if !acceptInbound(a, &store.IMInbound{EventType: "message", ChannelID: "D1", UserID: "U1", DM: true}) ||
		!acceptInbound(a, &store.IMInbound{EventType: "action", ChannelID: "D1", UserID: "U1"}) {
		t.Fatal("the personal member must be able to ask and review")
	}
	for _, in := range []*store.IMInbound{
		{EventType: "message", ChannelID: "C1", UserID: "U1"},
		{EventType: "message", ChannelID: "D2", UserID: "U2", DM: true},
		{EventType: "message", ChannelID: "D1", UserID: "U1", BotID: "B2", DM: true},
		{EventType: "action", ChannelID: "D1", UserID: "U2"},
	} {
		if acceptInbound(a, in) {
			t.Fatal("retained an unrelated message or click", in)
		}
	}
	for _, target := range []struct{ channel, user string }{{"C1", ""}, {"C1", "U1"}, {"D2", "U1"}, {"D2", "U2"}} {
		if _, _, err := authorizedTarget(ctx, client, a, target.channel, target.user, true); !errors.Is(err, store.ErrIMAccess) {
			t.Fatal("allowed wrong target", target, err)
		}
	}
	now := time.Now()
	for _, schedule := range []*store.IMSchedule{
		{ChannelID: "C1"},
		{DM: true, UserID: "U2"},
		{DM: true, UserID: "U1", AllowRelay: true},
		{DM: true, UserID: "U1", ChannelID: "D2", SessionID: "session", SessionGen: "gen", RunAt: &now},
	} {
		if err := s.ValidateSchedule(ctx, a, schedule); !errors.Is(err, store.ErrIMAccess) {
			t.Fatal("allowed wrong schedule", schedule, err)
		}
	}
	dm := &store.IMSchedule{DM: true, UserID: "U1"}
	if err := s.ValidateSchedule(ctx, a, dm); err != nil || dm.ChannelID != "D1" {
		t.Fatal("expected the member's DM", dm, err)
	}
	run := beginDM(t, s, a)
	if err := s.checkRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	if err := s.db.Settle(ctx, run.ID, "completed", "summary", []store.IMOutbound{{Kind: "reply", Text: "summary", Part: 1, Parts: 1}}); err != nil {
		t.Fatal(err)
	}
	inactive.Store(true)
	if err := s.checkRun(ctx, run); !errors.Is(err, store.ErrIMAccess) {
		t.Fatal("membership revocation ignored on resume", err)
	}
	post := nextDM(t, s, a)
	if err := s.send(ctx, c, a, post); err != nil || sent.Load() != 0 {
		t.Fatal("delivered after revocation", err)
	}
	failed, err := s.db.GetPost(ctx, post.ID)
	if err != nil || failed.Status != "failed" {
		t.Fatal(failed, err)
	}
	if err := s.db.ResolvePost(ctx, a, post.ID, failed.Version, "retry", ""); err != nil {
		t.Fatal(err)
	}
	if err := s.send(ctx, c, a, nextDM(t, s, a)); err != nil || sent.Load() != 0 {
		t.Fatal("manual retry skipped the membership check", err)
	}
}

func TestPersonalDigestDeliveryLimit(t *testing.T) {
	s := &Service{}
	r := &store.IMRun{Source: "schedule", Destination: "root", Digest: true}
	for _, tc := range []struct {
		message  string
		complete bool
	}{
		{"One item", true},
		{strings.Repeat("x", 48_000), true},
		{strings.Repeat("x", 48_001), false},
	} {
		plan := s.planOutcome(t.Context(), r, &bridge.RunOutcome{FinalText: "DIGEST_COMPLETE\n" + tc.message})
		if _, complete := store.DigestBody(plan.result); complete != tc.complete {
			t.Errorf("digest completion after splitting: %v", complete)
		}
		if len(plan.posts) == 0 || len(plan.posts) > 4 || strings.Contains(plan.posts[0].Text, "DIGEST_COMPLETE") {
			t.Error("invalid digest rendering")
		}
	}
}
