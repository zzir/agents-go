package handler

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/zzir/agents-go/cmd/agents-server/internal/im/slack"
	"github.com/zzir/agents-go/cmd/agents-server/internal/protocol"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
	"github.com/zzir/agents-go/cmd/agents-server/internal/testdb"
)

func TestIMReplyHistoryOwner(t *testing.T) {
	st := store.NewStores(testdb.New(t))
	postedIMProposal(t, st)
	sessions, err := st.Sessions.List(t.Context(), store.LocalUserID)
	if err != nil || len(sessions) != 1 {
		t.Fatal("expected one Slack conversation", err)
	}
	owner := imEngine(st, &imTestService{}, protocol.UserInfo{ID: store.LocalUserID, Role: store.RoleAdmin})
	path := "/sessions/" + sessions[0].ID
	imCall(t, imEngine(st, &imTestService{}, adminUser), "GET", path, "", 404)
	body := imCall(t, owner, "GET", path, "", 200)
	var h IMHistory
	if err := json.Unmarshal([]byte(body), &h); err != nil || len(h.Runs) != 1 || len(h.Replies) != 1 ||
		h.Replies[h.Runs[0].ID] != (IMReply{Text: "summary"}) || strings.Contains(body, "Review on Friday") {
		t.Fatal("expected only the posted answer, without the memory proposal", err, body)
	}
	if strings.Contains(imCall(t, owner, "GET", "/accounts/"+sessions[0].IMAccountID+"/deliveries", "", 200), "summary") {
		t.Fatal("account-wide delivery history included the reply body")
	}
}

func imReplyFixture() (*store.Session, store.IMRun, store.IMOutbound) {
	s := &store.Session{ID: "session", Gen: "gen", Origin: "im", IMKind: "thread", IMAccountID: "account", IMPlaceID: "place"}
	r := store.IMRun{ID: "run", SessionID: s.ID, SessionGen: s.Gen, AccountID: s.IMAccountID, PlaceID: s.IMPlaceID,
		Source: "slack", Destination: "thread", ChannelID: "C1", ThreadTS: "1.000", Initiator: "U2", InboundID: "input",
		Pause: 1, Version: 3, Status: "completed", Result: "checked answer"}
	p := store.IMOutbound{RunID: r.ID, SessionID: s.ID, AccountID: r.AccountID, UserID: r.Initiator,
		ChannelID: r.ChannelID, ThreadTS: r.ThreadTS, Pause: r.Pause, Version: 1, Kind: "reply", Part: 1, Parts: 1,
		Status: "pending", Text: "outbound fragment"}
	return s, r, p
}

func TestIMReplyHistoryScope(t *testing.T) {
	s, r, p := imReplyFixture()
	if got := imReplyHistory(s, []store.IMRun{r}, nil); len(got) != 0 {
		t.Fatal("a silent result is not a reply")
	}
	for _, kind := range []string{"approval", "approval_dm", "approval_status", "guardrail", "error", "stop", "disclosure"} {
		notice := p
		notice.Kind = kind
		if got := imReplyHistory(s, []store.IMRun{r}, []store.IMOutbound{notice}); len(got) != 0 {
			t.Errorf("treated %s as a reply", kind)
		}
	}
	for name, change := range map[string]func(*store.IMRun, *store.IMOutbound){
		"local":      func(r *store.IMRun, _ *store.IMOutbound) { r.Destination = "local" },
		"withheld":   func(r *store.IMRun, _ *store.IMOutbound) { r.Withheld = true },
		"paused":     func(r *store.IMRun, _ *store.IMOutbound) { r.Status = "paused" },
		"empty":      func(r *store.IMRun, _ *store.IMOutbound) { r.Result = " " },
		"old run":    func(r *store.IMRun, _ *store.IMOutbound) { r.SessionGen = "old" },
		"old pause":  func(_ *store.IMRun, p *store.IMOutbound) { p.Pause-- },
		"old relay":  func(_ *store.IMRun, p *store.IMOutbound) { p.Generation = "old" },
		"thread":     func(_ *store.IMRun, p *store.IMOutbound) { p.ThreadTS = "different" },
		"session":    func(_ *store.IMRun, p *store.IMOutbound) { p.SessionID = "different" },
		"other user": func(_ *store.IMRun, p *store.IMOutbound) { p.UserID = "different" },
		"archived":   func(_ *store.IMRun, p *store.IMOutbound) { p.Archived = true },
	} {
		run, post := r, p
		change(&run, &post)
		if got := imReplyHistory(s, []store.IMRun{run}, []store.IMOutbound{post}); len(got) != 0 {
			t.Errorf("%s exposed %v", name, got)
		}
	}
}

func TestIMReplyHistoryFollowupReceipt(t *testing.T) {
	s, r, p := imReplyFixture()
	r.Status, r.Result, p.Text = "failed", "internal failure", "Your follow-up was scheduled."
	notice := p
	notice.Kind, notice.Text = "guardrail", "separate notice"
	if got := imReplyHistory(s, []store.IMRun{r}, []store.IMOutbound{p, notice}); got[r.ID].Text != p.Text {
		t.Fatalf("expected the server follow-up receipt only, got %v", got)
	}
	r.Proactive = true
	if got := imReplyHistory(s, []store.IMRun{r}, []store.IMOutbound{p}); len(got) != 0 {
		t.Fatal("an automatic failure cannot issue a follow-up receipt")
	}
}

func TestIMReplyHistoryFullText(t *testing.T) {
	for _, tc := range []struct {
		source, stage string
		length        int
		truncated     bool
	}{
		{"peer", "", 15000, false},
		{"wake", "", 50000, true},
		{"schedule", "", 50000, true},
		{"followup", "", 50000, true},
		{"slack", "fallback", 50000, true},
		{"slack", "shared", 50000, false},
	} {
		t.Run(tc.source+tc.stage, func(t *testing.T) {
			s, r, p := imReplyFixture()
			r.Source, r.Result = tc.source, strings.Repeat("x", tc.length)
			p.Parts = len(slack.Split(r.Result))
			if tc.source == "schedule" || tc.source == "followup" {
				r.ScheduleRunID, p.ScheduleRunID = "tick", "tick"
				r.Proactive = true
			}
			if tc.source == "schedule" {
				r.Destination, p.Root = "root", true
				r.Generation, p.Generation = r.ThreadTS, p.ThreadTS
			}
			if tc.stage != "" {
				p.File = &store.IMFileDelivery{Stage: tc.stage, Name: "reply.md"}
			}
			if tc.stage == "shared" {
				p.Parts, p.Text, p.Status = 1, slack.FilePreview(r.Result), "posted"
			}
			got := imReplyHistory(s, []store.IMRun{r}, []store.IMOutbound{p})
			if got[r.ID] != (IMReply{Text: r.Result, Truncated: tc.truncated}) {
				t.Fatalf("got length %d, truncated %t", len(got[r.ID].Text), got[r.ID].Truncated)
			}
		})
	}
}
