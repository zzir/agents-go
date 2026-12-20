package store

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func testIMAccount(t *testing.T) (*Stores, *IMAccount) {
	t.Helper()
	ctx := t.Context()
	st := NewStores(newTestDB(t))
	if _, err := st.Users.EnsureLocalUser(ctx); err != nil {
		t.Fatal(err)
	}
	agent := &AgentConfig{Name: "solver", Model: "test", OwnerID: LocalUserID, Memory: MemoryGroup{Tools: true}}
	if err := st.AgentConfigs.Create(ctx, agent); err != nil {
		t.Fatal(err)
	}
	a := &IMAccount{OwnerID: LocalUserID, Name: "assistant", Enabled: true, AgentConfigID: agent.ID, BotToken: "bot-secret", AppToken: "app-secret"}
	if err := st.IM.SaveAccount(ctx, a, "********"); err != nil {
		t.Fatal(err)
	}
	a.TeamID, a.AppID, a.BotID, a.BotUserID = "T", "A", "B", "U"
	if err := st.IM.Verify(ctx, a); err != nil {
		t.Fatal(err)
	}
	return st, a
}

func TestIMDeliveryPlacesAreAccountScoped(t *testing.T) {
	ctx := t.Context()
	st, a := testIMAccount(t)
	other := NewID()
	places := []IMPlace{
		{ID: NewID(), AccountID: a.ID, ChannelID: "C1", Name: "#project"},
		{ID: NewID(), AccountID: other, ChannelID: "C1", Name: "#foreign"},
		{ID: NewID(), AccountID: other, ChannelID: "D2", DM: true, Name: "Private"},
	}
	if _, err := st.IM.db.NewInsert().Model(&places).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	posts := []IMOutbound{
		{ID: NewID(), AccountID: a.ID, ChannelID: "C1", Status: "posted", CreatedAt: now},
		{ID: NewID(), AccountID: a.ID, ChannelID: "D2", Status: "unknown", CreatedAt: now.Add(-time.Hour)},
		{ID: NewID(), AccountID: other, ChannelID: "C1", Status: "failed", CreatedAt: now},
	}
	if _, err := st.IM.db.NewInsert().Model(&posts).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	rows, err := st.IM.Deliveries(ctx, a.ID, "")
	if err != nil || len(rows) != 2 {
		t.Fatal("expected exactly one row per owned delivery", rows, err)
	}
	if rows[0].ID != posts[1].ID || rows[0].ChannelID != "D2" || rows[0].TargetName != "" || rows[0].DM {
		t.Fatal("missing local place should keep its priority and raw ID only", rows[0])
	}
	if rows[1].ID != posts[0].ID || rows[1].TargetName != "#project" || rows[1].DM {
		t.Fatal("wrong channel", rows[1])
	}
}

func TestIMReceiptChecksRotate(t *testing.T) {
	ctx := t.Context()
	st, a := testIMAccount(t)
	var posts []IMOutbound
	for range 7 {
		posts = append(posts, IMOutbound{ID: NewID(), AccountID: a.ID, Status: "unknown", Kind: "reply", ThreadTS: "123.001"})
	}
	posts = append(posts,
		IMOutbound{ID: NewID(), AccountID: a.ID, Status: "unknown", Kind: "denied", ThreadTS: "123.001"},
		IMOutbound{ID: NewID(), AccountID: a.ID, Status: "failed", Kind: "reply", ThreadTS: "123.001"},
		IMOutbound{ID: NewID(), AccountID: NewID(), Status: "unknown", Kind: "reply", ThreadTS: "123.001"})
	if _, err := st.IM.db.NewInsert().Model(&posts).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	var after string
	for range 2 {
		batch, err := st.IM.ReceiptChecks(ctx, a.ID, after)
		if err != nil || len(batch) != 5 {
			t.Fatal(batch, err)
		}
		for _, post := range batch {
			after = post.ID
			seen[post.ID] = true
		}
	}
	for i, post := range posts {
		if seen[post.ID] != (i < 7) {
			t.Fatalf("wrong receipt selection at %d", i)
		}
	}
}

func TestIMCredentialRotation(t *testing.T) {
	for _, sealed := range []bool{false, true} {
		t.Run(map[bool]string{false: "plain", true: "sealed"}[sealed], func(t *testing.T) {
			if sealed {
				withTestBox(t)
			}
			ctx := t.Context()
			st, a := testIMAccount(t)
			raw, err := st.IM.GetAccount(ctx, a.ID)
			if err != nil || strings.HasPrefix(raw.BotToken, "enc:") != sealed || strings.HasPrefix(raw.AppToken, "enc:") != sealed {
				t.Fatal("unexpected token storage", err)
			}
			prev := *a
			a.BotToken, a.AppToken = "********", "new-app"
			if err := st.IM.SaveAccount(ctx, a, "********"); err != nil {
				t.Fatal(err)
			}
			if err := st.IM.SaveAccount(ctx, &prev, "********"); !errors.Is(err, ErrIMConflict) {
				t.Fatal("lost version check", err)
			}
			if err := st.IM.Verify(ctx, &prev); !errors.Is(err, ErrIMAccess) {
				t.Fatal("old socket accepted", err)
			}
			tokens, err := st.IM.Credentials(ctx, a.ID, a.Version)
			if err != nil || tokens.BotToken != "bot-secret" || tokens.AppToken != "new-app" {
				t.Fatal("mask resolution", err)
			}
			tokens.AppID = "cross-install"
			if err := st.IM.Verify(ctx, tokens); !errors.Is(err, ErrIMAccess) {
				t.Fatal("accepted another installation", err)
			}
			if sealed {
				UseSecretBox(nil)
				if _, err := st.IM.Credentials(ctx, a.ID, a.Version); err == nil {
					t.Fatal("ciphertext returned as usable credentials")
				}
			}
		})
	}
}

func TestIMDurableQueueAndFragmentRecovery(t *testing.T) {
	ctx := context.Background()
	st, a := testIMAccount(t)
	db := st.IM
	activity := func(busy, blocked bool) {
		t.Helper()
		rows, err := db.ThreadActivity(ctx, a.ID, a.Version)
		if err != nil || busy != (len(rows) > 0) {
			t.Fatal(rows, err)
		}
		waiting := false
		for _, row := range rows {
			if row.ChannelID != "C" || row.ThreadTS != "123.001" {
				t.Fatal("incorrect status destination", row)
			}
			waiting = waiting || row.Blocked
		}
		if waiting != blocked {
			t.Fatal("incorrect delivery status", rows)
		}
	}
	var wg sync.WaitGroup
	for range 6 {
		wg.Go(func() {
			if err := db.Receive(ctx, &IMInbound{AccountID: a.ID, Version: a.Version, EventType: "message", TS: "123.001", ThreadTS: "123.001", ChannelID: "C", UserID: "U1", Text: "hello"}); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	rows, err := db.Queue(ctx, a.ID)
	if err != nil || len(rows) != 1 {
		t.Fatalf("inbound %d %v", len(rows), err)
	}
	in := rows[0]
	activity(false, false)
	place := &IMPlace{AccountID: a.ID, ChannelID: "C", Name: "test"}
	conv, err := db.Attach(ctx, &in, place, "title", "")
	if err != nil {
		t.Fatal(err)
	}
	activity(true, false)
	r := IMRun{ID: NewID(), SessionID: conv.SessionID, SessionGen: conv.SessionGen, AccountID: a.ID, PlaceID: place.ID, AgentConfigID: a.AgentConfigID, InboundID: in.ID, Source: "slack", Destination: "thread", ChannelID: "C", ThreadTS: in.TS, Version: a.Version}
	var winners atomic.Int32
	for range 4 {
		wg.Go(func() {
			attempt := r
			attempt.ID = NewID()
			if db.Claim(ctx, &attempt) == nil {
				winners.Add(1)
			}
		})
	}
	wg.Wait()
	open, err := db.OpenRuns(ctx, a.ID)
	if err != nil || len(open) != 1 || winners.Load() != 1 {
		t.Fatalf("claims %d open %d %v", winners.Load(), len(open), err)
	}
	id := open[0].ID
	activity(false, false)
	call := PendingToolCall{ToolCallID: "one", ApprovalID: NewID()}
	raw, _ := json.Marshal([]PendingToolCall{call})
	if err := st.PendingApprovals.Save(ctx, &PendingApproval{RunID: id, SessionID: conv.SessionID, State: "{}", ToolCalls: raw}); err != nil {
		t.Fatal(err)
	}
	pending, err := st.PendingApprovals.Get(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	decision := IMDecision{Pending: pending, Call: call, Approve: true}
	if err := db.Settle(ctx, id, "paused", "", nil); err != nil {
		t.Fatal(err)
	}
	if err := db.Resume(ctx, &open[0], decision); err == nil {
		t.Fatal("stale pause reused")
	}
	paused, err := db.GetRun(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Resume(ctx, paused, decision); err != nil {
		t.Fatal(err)
	}
	if err := db.Settle(ctx, id, "completed", "abc", []IMOutbound{{Kind: "reply", Text: "a", Part: 1, Parts: 3}, {Kind: "reply", Text: "b", Part: 2, Parts: 3}, {Kind: "reply", Text: "c", Part: 3, Parts: 3}}); err != nil {
		t.Fatal(err)
	}
	activity(true, false)
	for i := 1; i <= 2; i++ {
		posts, err := db.NextPosts(ctx, a.ID)
		if err != nil || len(posts) != 1 || posts[0].Part != i {
			t.Fatalf("next post %+v %v", posts, err)
		}
		p := &posts[0]
		if err := db.Sending(ctx, p, a.Version); err != nil {
			t.Fatal(err)
		}
		if i == 1 {
			if err := db.Receipt(ctx, p, "posted", "123.002", "", 0); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := db.RecoverIM(ctx); err != nil {
		t.Fatal(err)
	}
	activity(true, true)
	if posts, err := db.NextPosts(ctx, a.ID); err != nil || len(posts) != 0 {
		t.Fatal("overtook uncertain fragment", posts, err)
	}
	if err := st.Sessions.Delete(ctx, conv.SessionID); !errors.Is(err, ErrIMConflict) {
		t.Fatal("deleted unsettled session", err)
	}
	all, err := db.Deliveries(ctx, a.ID, "")
	if err != nil || len(all) != 3 || all[0].Status != "unknown" || all[0].Part != 2 {
		t.Fatal(all, err)
	}
	p := all[0]
	if err := db.ResolvePost(ctx, a, p.ID, p.Version, "posted", "123.003"); err != nil {
		t.Fatal(err)
	}
	if err := db.ResolvePost(ctx, a, p.ID, p.Version, "retry", ""); !errors.Is(err, ErrIMConflict) {
		t.Fatal("resolution reused", err)
	}
	posts, err := db.NextPosts(ctx, a.ID)
	if err != nil || len(posts) != 1 || posts[0].Part != 3 {
		t.Fatal(posts, err)
	}
	if err := db.Sending(ctx, &posts[0], a.Version); err != nil {
		t.Fatal(err)
	}
	if err := db.Receipt(ctx, &posts[0], "posted", "123.004", "", time.Second); err != nil {
		t.Fatal(err)
	}
	activity(false, false)
	if err := st.Sessions.Delete(ctx, conv.SessionID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.GetPlace(ctx, place.ID); err != nil {
		t.Fatal("place removed", err)
	}
	if err := db.Disable(ctx, a.ID); err != nil {
		t.Fatal(err)
	}
	if err := db.DeleteAccount(ctx, a.ID, a.OwnerID, a.Version+1); err != nil {
		t.Fatal(err)
	}
}
