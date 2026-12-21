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
			return startRelay(ctx, tx, "T", "C", "100.001", ts)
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
	g, err := db.Relay(ctx, "T", "C", "100.001")
	if err != nil || n.Load() != 6 || g.Hops != 6 || g.Generation != "100.002" {
		t.Fatal(n.Load(), g, err)
	}
	r := &IMRun{ID: NewID(), Destination: "thread", AccountID: a.ID, ChannelID: "C", ThreadTS: "100.001", Generation: "100.002"}
	if _, err := db.StopRelay(ctx, r); err != nil {
		t.Fatal(err)
	}
	next("100.002")
	if g, err = db.Relay(ctx, "T", "C", "100.001"); err != nil || !g.Stopped {
		t.Fatal(g, err)
	}
	next("100.003")
	if _, err := db.StopRelay(ctx, r); err != nil {
		t.Fatal(err)
	}
	g, err = db.Relay(ctx, "T", "C", "100.001")
	if err != nil || g.Stopped || g.Hops != 0 || g.Generation != "100.003" {
		t.Fatal(g, err)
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
