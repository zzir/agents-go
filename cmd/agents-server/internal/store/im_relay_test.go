package store

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/uptrace/bun"
)

func TestIMSharedRelayBudget(t *testing.T) {
	st, a := testIMAccount(t)
	ctx := t.Context()
	db := st.IM
	next := func(ts string) {
		t.Helper()
		if err := db.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
			return startRelay(ctx, tx, a, "C", "100.001", ts)
		}); err != nil {
			t.Fatal(err)
		}
	}
	next("100.002")
	sender := NewID()
	a.Peers = StringList{sender}
	var wg sync.WaitGroup
	var n atomic.Int32
	for i := range 14 {
		wg.Go(func() {
			err := db.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
				return enterRelay(ctx, tx, a, &IMInbound{EventType: "message", BotID: "B2", ChannelID: "C", ThreadTS: "100.001", TS: fmt.Sprintf("101.%03d", i), Generation: "100.002", ParentID: NewID(), SenderID: sender, RelayLimit: 6})
			})
			if err == nil {
				n.Add(1)
			} else if !errors.Is(err, ErrIMRelay) {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	next("100.002")
	next("100.001")
	g, err := db.Relay(ctx, a, "C", "100.001")
	if err != nil || n.Load() != 6 || g.Hops != 6 || g.Generation != "100.002" {
		t.Fatal(n.Load(), g, err)
	}
	r := &IMRun{ID: NewID(), Destination: "thread", AccountID: a.ID, ChannelID: "C", ThreadTS: "100.001", Generation: "100.002"}
	if _, err := db.StopRelay(ctx, r); err != nil {
		t.Fatal(err)
	}
	next("100.002")
	if g, err = db.Relay(ctx, a, "C", "100.001"); err != nil || !g.Stopped {
		t.Fatal(g, err)
	}
	next("100.003")
	if _, err := db.StopRelay(ctx, r); err != nil {
		t.Fatal(err)
	}
	g, err = db.Relay(ctx, a, "C", "100.001")
	if err != nil || g.Stopped || g.Hops != 0 || g.Generation != "100.003" {
		t.Fatal(g, err)
	}
}

func TestIMRelayOwnerIsolation(t *testing.T) {
	st, a := testIMAccount(t)
	ctx := t.Context()
	db := st.IM
	other := &User{Email: "other@example.test", Role: RoleAdmin}
	if _, err := db.db.NewInsert().Model(other).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	d, err := db.Definitions().Get(ctx, a.DefinitionID)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.AgentConfigs.SetScope(ctx, d.AgentConfigID, ScopeGlobal, d.OwnerID); err != nil {
		t.Fatal(err)
	}
	if err := db.SetDefinitionScope(ctx, d, ScopeGlobal); err != nil {
		t.Fatal(err)
	}
	install := func(owner, name, team, id string) *IMAccount {
		t.Helper()
		b, err := db.CreateConnection(ctx, owner, name, d.ID, d.Version)
		if err != nil {
			t.Fatal(err)
		}
		b.BotToken, b.AppToken, b.Enabled = "bot", "app", true
		if err := db.SaveAccount(ctx, b, "mask"); err != nil {
			t.Fatal(err)
		}
		b.TeamID, b.AppID, b.BotID, b.BotUserID = team, "A"+id, "B"+id, "U"+id
		if err := db.Verify(ctx, b); err != nil {
			t.Fatal(err)
		}
		return b
	}
	local := install(a.OwnerID, "Reviewer", a.TeamID, "1")
	otherTeam := install(a.OwnerID, "Editor", "T2", "2")
	foreign := install(other.ID, "Reviewer", a.TeamID, "3")
	_, err = db.CreateConnection(ctx, a.OwnerID, "REVIEWER", d.ID, d.Version)
	if _, conflict := UniqueViolation(err); !conflict {
		t.Fatal("same-owner alias collision", err)
	}
	peers, err := db.PeerAccounts(ctx, a)
	if err != nil || len(peers) != 1 || peers[0].ID != local.ID || peers[0].BotToken != "" || peers[0].AppToken != "" {
		t.Fatal("alias resolution must only inspect peers of this owner and team", err)
	}
	for _, id := range []string{a.ID, otherTeam.ID, foreign.ID, NewID(), "invalid"} {
		attempt := *a
		attempt.Peers = StringList{id}
		if err := db.SaveAccount(ctx, &attempt, "mask"); !errors.Is(err, ErrIMAccess) {
			t.Fatal("accepted invalid peer", err)
		}
	}
	a.Peers, a.BotToken, a.AppToken = StringList{local.ID}, "mask", "mask"
	if err := db.SaveAccount(ctx, a, "mask"); err != nil {
		t.Fatal(err)
	}
	if err := db.Verify(ctx, a); err != nil {
		t.Fatal(err)
	}

	// Identical Slack coordinates and generation must not share budgets or stops.
	in := &IMInbound{EventType: "message", ChannelID: "C", ThreadTS: "100.001", TS: "100.003",
		BotID: local.BotID, Generation: "100.002", SenderID: local.ID, ParentID: NewID(), RelayLimit: 6}
	if err := db.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		for _, account := range []*IMAccount{a, foreign} {
			if err := startRelay(ctx, tx, account, in.ChannelID, in.ThreadTS, in.Generation); err != nil {
				return err
			}
		}
		return enterRelay(ctx, tx, a, in)
	}); err != nil {
		t.Fatal(err)
	}
	if g, err := db.Relay(ctx, a, in.ChannelID, in.ThreadTS); err != nil || g.Hops != 1 {
		t.Fatal("local relay not counted", g, err)
	}
	in.ID, in.Status, in.AccountID = NewID(), "queued", foreign.ID
	if _, err := db.db.NewInsert().Model(in).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	run := &IMRun{ID: NewID(), Source: "peer", Status: "running", Destination: "thread",
		AccountID: foreign.ID, ChannelID: in.ChannelID, ThreadTS: in.ThreadTS, Generation: in.Generation}
	if _, err := db.db.NewInsert().Model(run).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	stop := *run
	stop.ID, stop.AccountID = NewID(), a.ID
	if cancelled, err := db.StopRelay(ctx, &stop); err != nil || len(cancelled) != 0 {
		t.Fatal("stop reached another owner's run", err)
	}
	if g, err := db.Relay(ctx, foreign, in.ChannelID, in.ThreadTS); err != nil || g.Stopped || g.Hops != 0 {
		t.Fatal("stop or budget crossed owners", g, err)
	}
	if queued, err := db.Queue(ctx, foreign.ID); err != nil || len(queued) != 1 || queued[0].ID != in.ID {
		t.Fatal("stop cancelled another owner's queue", err)
	}
}

func TestIMPeerReceiptArrivesBeforeHTTPResponse(t *testing.T) {
	ctx := t.Context()
	st, a := testIMAccount(t)
	db := st.IM
	in := &IMInbound{AccountID: NewID(), ChannelID: "C", ThreadTS: "100.001", TS: "100.002"}
	p := &IMOutbound{ID: NewID(), Kind: "reply", Part: 2, Parts: 2, Status: "pending", AccountID: a.ID, ChannelID: in.ChannelID, ThreadTS: in.ThreadTS}
	if _, err := db.db.NewInsert().Model(p).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	p.Targets = StringList{in.AccountID}
	if err := db.Sending(ctx, p, a.Version); err != nil {
		t.Fatal(err)
	}
	if _, err := db.PeerPost(ctx, a.ID, in); !errors.Is(err, ErrIMConflict) {
		t.Fatal("did not defer", err)
	}
	if err := db.Receipt(ctx, p, "posted", in.TS, "", 0); err != nil {
		t.Fatal(err)
	}
	if got, err := db.PeerPost(ctx, a.ID, in); err != nil || got.ID != p.ID {
		t.Fatal(got, err)
	}
	in.AccountID = NewID()
	if _, err := db.PeerPost(ctx, a.ID, in); !errors.Is(err, ErrIMRelay) {
		t.Fatal("unaddressed delivery", err)
	}
}
