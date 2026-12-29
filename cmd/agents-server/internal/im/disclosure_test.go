package im

import (
	"encoding/json"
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

func beginDM(t *testing.T, s *Service, a *store.IMAccount) *store.IMRun {
	t.Helper()
	ctx := t.Context()
	def := &store.IMSchedule{OwnerID: a.OwnerID, AccountID: a.ID, Name: "news", Schedule: "@hourly", Brief: "news", Enabled: true, Silent: true, DM: true, ChannelID: "D1", UserID: "U1"}
	if err := s.db.SaveSchedule(ctx, def, a.Version, 50); err != nil {
		t.Fatal(err)
	}
	tick, _, err := s.db.EnqueueSchedule(ctx, def, time.Now(), store.NewID(), "im_pause_proactive")
	if err != nil {
		t.Fatal(err)
	}
	r, err := s.db.BeginSchedule(ctx, tick)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func receiveDM(t *testing.T, s *Service, a *store.IMAccount, ts, thread string) *store.IMInbound {
	t.Helper()
	in := &store.IMInbound{EventType: "message", AccountID: a.ID, Version: a.Version, DM: true, ChannelID: "D1", UserID: "U1", TS: ts, ThreadTS: thread, Text: "hello"}
	if err := s.db.Receive(t.Context(), in); err != nil {
		t.Fatal(err)
	}
	return in
}

func nextDM(t *testing.T, s *Service, a *store.IMAccount) *store.IMOutbound {
	t.Helper()
	rows, err := s.db.NextPosts(t.Context(), a.ID)
	if err != nil || len(rows) != 1 {
		t.Fatalf("posts %d: %v", len(rows), err)
	}
	return &rows[0]
}

func TestScheduledDMOnlyPostsContent(t *testing.T) {
	ctx := t.Context()
	s, a := testDeliveryService(t, testdb.New(t))
	var calls atomic.Int32
	first := strings.Repeat("界", 12000)
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case "/api/conversations.info":
			_, _ = fmt.Fprint(w, `{"ok":true,"channel":{"id":"D1","is_im":true,"user":"U1"}}`)
		case "/api/users.info":
			_, _ = fmt.Fprint(w, `{"ok":true,"user":{"id":"U1","team_id":"T","is_bot":false,"deleted":false,"is_restricted":false,"is_ultra_restricted":false}}`)
		case "/api/chat.postMessage":
			var body map[string]any
			if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
				t.Error(err)
			}
			if body["channel"] != "D1" || body["metadata"] == nil {
				t.Error("missing destination or metadata")
			}
			n := calls.Add(1)
			switch n {
			case 1:
				if body["thread_ts"] != nil || body["blocks"] != nil || body["text"] != nil || body["markdown_text"] != first {
					t.Error("expected only the full scheduled message in the root")
				}
			case 2:
				if body["thread_ts"] != "123.001" || body["markdown_text"] != "tail" {
					t.Error("second fragment missing from the root thread")
				}
			case 3:
				if body["thread_ts"] != nil || body["markdown_text"] != "later" || body["blocks"] != nil {
					t.Error("later DM repeated the disclosure or reused a previous thread")
				}
			default:
				t.Error("extra post")
			}
			_, _ = fmt.Fprintf(w, `{"ok":true,"channel":"D1","ts":"123.%03d"}`, n)
		default:
			t.Error(req.URL.Path)
		}
	}))
	defer remote.Close()
	c := &connection{client: slack.NewTestClient("bot", "app", remote.URL)}
	r := beginDM(t, s, a)
	s.RecordOutcome(&bridge.RunOutcome{RunID: r.ID, ChatReply: first + "tail"})
	for range 2 {
		if err := s.send(ctx, c, a, nextDM(t, s, a)); err != nil {
			t.Fatal(err)
		}
	}
	in := receiveDM(t, s, a, "124.001", "123.001")
	p := &store.IMPlace{AccountID: a.ID, ChannelID: "D1", DM: true, UserID: "U1"}
	conv, err := s.db.Attach(ctx, in, p, "follow-up", "")
	if err != nil || conv.SessionID != r.SessionID {
		t.Fatal(conv, err)
	}
	s.RecordOutcome(&bridge.RunOutcome{RunID: beginDM(t, s, a).ID, ChatReply: "later"})
	if err := s.send(ctx, c, a, nextDM(t, s, a)); err != nil {
		t.Fatal(err)
	}
	if rows, err := s.db.Deliveries(ctx, a.ID, ""); err != nil || len(rows) != 3 || calls.Load() != 3 {
		t.Fatal(len(rows), calls.Load(), err)
	}
}

func TestDMAfterSilentOrRejectedSchedule(t *testing.T) {
	ctx := t.Context()
	s, a := testDeliveryService(t, testdb.New(t))
	s.RecordOutcome(&bridge.RunOutcome{RunID: beginDM(t, s, a).ID, ChatReply: "NOTHING_TO_REPORT"})
	r := beginDM(t, s, a)
	call := store.PendingToolCall{ToolCallID: "one", ApprovalID: store.NewID()}
	raw, _ := json.Marshal([]store.PendingToolCall{call})
	approvals := s.runner.Deps.PendingApprovals
	if err := approvals.Save(ctx, &store.PendingApproval{RunID: r.ID, SessionID: r.SessionID, State: "{}", ToolCalls: raw}); err != nil {
		t.Fatal(err)
	}
	s.RecordOutcome(&bridge.RunOutcome{RunID: r.ID, Interrupted: true})
	paused, err := s.db.GetRun(ctx, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	pending, err := approvals.Get(ctx, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.db.Resume(ctx, paused, store.IMDecision{Pending: pending, Call: call, Approve: false}); err != nil {
		t.Fatal(err)
	}
	s.RecordOutcome(&bridge.RunOutcome{RunID: r.ID, Cancelled: true})
	if rows, err := s.db.Deliveries(ctx, a.ID, ""); err != nil || len(rows) != 0 {
		t.Fatal(rows, err)
	}
	assertTextDMReady(t, s, a, "125.001")
}

func assertTextDMReady(t *testing.T, s *Service, a *store.IMAccount, ts string) {
	t.Helper()
	ctx := t.Context()
	in := receiveDM(t, s, a, ts, ts)
	p := &store.IMPlace{AccountID: a.ID, ChannelID: "D1", DM: true, UserID: "U1"}
	conv, err := s.db.Attach(ctx, in, p, "first", "")
	if err != nil {
		t.Fatal(err)
	}
	if rows, err := s.db.Deliveries(ctx, a.ID, conv.SessionID); err != nil || len(rows) != 0 {
		t.Fatal("unexpected notice", rows, err)
	}
	if busy, err := s.db.ThreadBusy(ctx, a.ID, in.ChannelID, ts); err != nil || busy {
		t.Fatal("text DM waited for an unrelated delivery", err)
	}
}

func TestTextDMDuringScheduledSend(t *testing.T) {
	ctx := t.Context()
	s, a := testDeliveryService(t, testdb.New(t))
	s.RecordOutcome(&bridge.RunOutcome{RunID: beginDM(t, s, a).ID, ChatReply: "news"})
	root := nextDM(t, s, a)
	if err := s.db.Sending(ctx, root, a.Version); err != nil || root.Kind != "reply" {
		t.Fatal(root, err)
	}
	assertTextDMReady(t, s, a, "128.001")
	if err := s.db.RecoverIM(ctx); err != nil {
		t.Fatal(err)
	}
	assertTextDMReady(t, s, a, "128.002")
	if err := s.db.ResolvePost(ctx, a, root.ID, root.Version+1, "posted", "128.003"); err != nil {
		t.Fatal(err)
	}
}

func TestScheduledDMUnconfirmedRoot(t *testing.T) {
	for _, action := range []string{"abandon", "retry"} {
		t.Run(action, func(t *testing.T) {
			ctx := t.Context()
			db := testdb.New(t)
			s, a := testDeliveryService(t, db)
			r := beginDM(t, s, a)
			s.RecordOutcome(&bridge.RunOutcome{RunID: r.ID, ChatReply: strings.Repeat("x", 12001)})
			root := nextDM(t, s, a)
			if err := s.db.Sending(ctx, root, a.Version); err != nil || root.Kind != "reply" {
				t.Fatal(root.Kind, err)
			}
			if err := s.db.Receipt(ctx, root, "failed", "", "not accepted", 0); err != nil {
				t.Fatal(err)
			}
			assertTextDMReady(t, s, a, "129.001")
			if err := s.db.ResolvePost(ctx, a, root.ID, root.Version+1, action, ""); err != nil {
				t.Fatal(err)
			}
			if action == "retry" {
				retry := nextDM(t, s, a)
				if err := s.db.Sending(ctx, retry, a.Version); err != nil || retry.Kind != "reply" || !retry.Root {
					t.Fatal("retry lost the scheduled content", retry.Kind, err)
				}
			} else if rows, err := s.db.Deliveries(ctx, a.ID, r.SessionID); err != nil || len(rows) != 2 || rows[0].Status != "cancelled" || rows[1].Status != "cancelled" {
				t.Fatal("remaining fragments not cancelled", err)
			}
		})
	}
}
