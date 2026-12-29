package im

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/uptrace/bun"

	"github.com/zzir/agents-go/cmd/agents-server/internal/bridge/bridgetest"
	"github.com/zzir/agents-go/cmd/agents-server/internal/im/slack"
	"github.com/zzir/agents-go/cmd/agents-server/internal/protocol"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
	"github.com/zzir/agents-go/cmd/agents-server/internal/testdb"
)

type failReceiptWrite struct{ remaining int }

func (f *failReceiptWrite) BeforeQuery(ctx context.Context, event *bun.QueryEvent) context.Context {
	if event.Operation() == "UPDATE" && f.remaining > 0 {
		f.remaining--
		ctx, cancel := context.WithCancel(ctx)
		cancel()
		return ctx
	}
	return ctx
}

func (*failReceiptWrite) AfterQuery(context.Context, *bun.QueryEvent) {}

func testDeliveryService(t *testing.T, db *bun.DB) (*Service, *store.IMAccount) {
	t.Helper()
	ctx := t.Context()
	s := Attach(bridgetest.NewRunner(t, db), "")
	st := s.runner.Deps.Stores
	if _, err := st.Users.EnsureLocalUser(ctx); err != nil {
		t.Fatal(err)
	}
	agent := &store.AgentConfig{Name: "solver", Model: "test", OwnerID: store.LocalUserID, Memory: store.MemoryGroup{Tools: true}}
	if err := st.AgentConfigs.Create(ctx, agent); err != nil {
		t.Fatal(err)
	}
	a := &store.IMAccount{OwnerID: agent.OwnerID, Name: "assistant", Enabled: true, AgentConfigID: agent.ID, BotToken: "bot", AppToken: "app", Members: store.StringList{"U1"}}
	if err := testdb.CreateIMAccount(ctx, s.db, a, "********"); err != nil {
		t.Fatal(err)
	}
	a.TeamID, a.AppID, a.BotID, a.BotUserID = "T", "A", "B", "U"
	if err := s.db.Verify(ctx, a); err != nil {
		t.Fatal(err)
	}
	return s, a
}

func TestIMReplyRejectedBeforeSend(t *testing.T) {
	ctx := t.Context()
	s, a := testDeliveryService(t, testdb.New(t))
	in := receiveDM(t, s, a, "123.001", "123.001")
	place := &store.IMPlace{AccountID: a.ID, ChannelID: in.ChannelID, DM: true, UserID: in.UserID}
	thread, err := s.db.Attach(ctx, in, place, "DM", "")
	if err != nil {
		t.Fatal(err)
	}
	run := &store.IMRun{ID: store.NewID(), SessionID: thread.SessionID, SessionGen: thread.SessionGen, AccountID: a.ID, PlaceID: place.ID,
		AgentConfigID: a.AgentConfigID, InboundID: in.ID, Source: "slack", Destination: "thread", Initiator: in.UserID, ChannelID: in.ChannelID, ThreadTS: in.ThreadTS, Version: a.Version}
	if err := s.db.Claim(ctx, run); err != nil {
		t.Fatal(err)
	}
	if err := s.db.Settle(ctx, run.ID, "completed", "ok", []store.IMOutbound{{Kind: "reply", Text: "ok", Part: 1, Parts: 1}}); err != nil {
		t.Fatal(err)
	}
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path != "/api/conversations.info" {
			t.Error("unexpected request", req.URL)
		}
		_, _ = fmt.Fprint(w, `{"ok":false,"error":"channel_not_found"}`)
	}))
	defer remote.Close()
	c := &connection{account: *a, client: slack.NewTestClient("bot", "app", remote.URL), wake: make(chan struct{}, 1)}
	s.accounts[a.ID] = c
	post := nextDM(t, s, a)
	changes := 0
	s.runner.OnBroadcast = func(ctx context.Context, env *protocol.Envelope, _, sid string) {
		p, err := s.db.GetPost(ctx, post.ID)
		if env.Type != protocol.EventIMChanged || sid != run.SessionID || err != nil || p.Status != "failed" {
			t.Fatal("expected a committed failed reply", sid, p, err)
		}
		changes++
	}
	if err := s.send(ctx, c, a, post); err != nil {
		t.Fatal(err)
	}
	if changes != 1 || len(c.wake) != 0 {
		t.Fatal("expected one update without waking the sender", changes, len(c.wake))
	}
}

func TestScheduledReceiptWriteFailure(t *testing.T) {
	for _, failures := range []int{1, 2} {
		t.Run(fmt.Sprint(failures), func(t *testing.T) {
			ctx := t.Context()
			hook := &failReceiptWrite{}
			s, a := testDeliveryService(t, testdb.New(t).WithQueryHook(hook))
			def := &store.IMSchedule{OwnerID: a.OwnerID, AccountID: a.ID, Name: "news", Schedule: "0 9 * * *", Brief: "news", Enabled: true, ChannelID: "C1"}
			if err := s.db.SaveSchedule(ctx, def, a.Version, 50); err != nil {
				t.Fatal(err)
			}
			tick, _, err := s.db.EnqueueSchedule(ctx, def, time.Now(), store.NewID(), "im_pause_proactive")
			if err != nil {
				t.Fatal(err)
			}
			run, err := s.db.BeginSchedule(ctx, tick)
			if err != nil {
				t.Fatal(err)
			}
			if err := s.db.Settle(ctx, run.ID, "completed", "news", []store.IMOutbound{{Kind: "reply", Text: "news", Part: 1, Parts: 1}}); err != nil {
				t.Fatal(err)
			}
			rows, err := s.db.NextPosts(ctx, a.ID)
			if err != nil || len(rows) != 1 {
				t.Fatal(rows, err)
			}
			p := &rows[0]
			if err := s.db.Sending(ctx, p, a.Version); err != nil {
				t.Fatal(err)
			}
			const ts = "123.001"
			hook.remaining = failures
			err = s.outbox().RecordPost(ctx, p, ts, nil)
			if (err != nil) != (failures == 2) {
				t.Fatalf("unexpected receipt result: %v", err)
			}
			if failures == 2 {
				s.outbox().RecoverSends(ctx, time.Now())
				if current, err := s.db.GetScheduleRun(ctx, tick.ID); err != nil || current.Status != "delivering" {
					t.Fatal("in-flight post retired", current, err)
				}
				s.outbox().RecoverSends(ctx, time.Now().Add(2*time.Minute))
				if current, err := s.db.GetScheduleRun(ctx, tick.ID); err != nil || current.Status != "unknown" {
					t.Fatal(current, err)
				}
				if _, _, n, err := s.db.Counts(ctx, a.ID); err != nil || n != 1 {
					t.Fatal("missing uncertainty badge", n, err)
				}
				if err := s.db.Receipt(ctx, p, "posted", ts, "", 0); !errors.Is(err, store.ErrIMConflict) {
					t.Fatal("stale receipt accepted", err)
				}
				if next, err := s.db.NextPosts(ctx, a.ID); err != nil || len(next) != 0 {
					t.Fatal("send retried", next, err)
				}
				remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
					if req.URL.Path != "/api/conversations.history" || req.FormValue("channel") != def.ChannelID {
						t.Error("unexpected request", req.URL)
					}
					_, _ = fmt.Fprintf(w, `{"ok":true,"messages":[{"ts":%q,"bot_id":"B","app_id":"A","metadata":{"event_type":"workbench_delivery","event_payload":{"ref":%q}}}]}`, ts, p.ID)
				}))
				defer remote.Close()
				cursor := s.outbox().Reconcile(ctx, slack.NewTestClient("bot", "app", remote.URL), a, "")
				if cursor != p.ID {
					t.Fatalf("receipt cursor = %q, want %q", cursor, p.ID)
				}
			}
			if conv, err := s.db.Conversation(ctx, run.SessionID); err != nil || conv.ThreadTS != ts {
				t.Fatal(conv, err)
			}
			if current, err := s.db.GetScheduleRun(ctx, tick.ID); err != nil || current.Status != "posted" {
				t.Fatal(current, err)
			}
			if posted, err := s.db.Deliveries(ctx, a.ID, ""); err != nil || len(posted) != 1 || posted[0].Attempts != 1 || posted[0].PostedTS != ts {
				t.Fatal(posted, err)
			}
		})
	}
}
