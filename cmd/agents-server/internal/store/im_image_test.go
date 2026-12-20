package store

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

func imageInstallation(t *testing.T) (*Stores, *IMAccount, *Provider) {
	t.Helper()
	st, a := testIMAccount(t)
	ctx := t.Context()
	pv := &Provider{OwnerID: a.OwnerID, Scope: ScopeGlobal, Name: "Images", APIKey: "test"}
	if err := st.Providers.Create(ctx, pv); err != nil {
		t.Fatal(err)
	}
	ac, err := st.AgentConfigs.Get(ctx, a.AgentConfigID)
	if err != nil {
		t.Fatal(err)
	}
	ac.ProviderID, ac.Behavior.Vision = pv.ID, true
	if err := st.AgentConfigs.Update(ctx, ac.ID, ac, nil); err != nil {
		t.Fatal(err)
	}
	a.ImageReading, a.ImageProviderID, a.ImageProviderUpdatedAt, a.ImageModel = true, pv.ID, pv.UpdatedAt, ac.Model
	bad := *a
	bad.ImageModel = "unchecked"
	if err := st.IM.SaveAccount(ctx, &bad, "mask"); !errors.Is(err, ErrIMAccess) {
		t.Fatal("accepted unchecked model", err)
	}
	if err := st.IM.SaveAccount(ctx, a, "mask"); err != nil {
		t.Fatal(err)
	}
	if err := st.IM.Verify(ctx, a); err != nil {
		t.Fatal(err)
	}
	got, err := st.IM.GetAccount(ctx, a.ID)
	if err != nil || !got.MatchesImageModel(ac, pv) || got.FileReplies {
		t.Fatal("wrong binding", err)
	}
	return st, got, pv
}

func receiveTestImage(t *testing.T, db *IMStore, a *IMAccount) *IMInbound {
	t.Helper()
	ctx := t.Context()
	in := IMInbound{
		AccountID: a.ID, Version: a.Version, EventType: "message", TS: "100.001", ThreadTS: "100.001",
		ChannelID: "C1", UserID: "U1", Files: []string{"screenshot.png"}, ImageFileID: "FPRIVATE",
	}
	if err := db.Receive(ctx, &in); err != nil {
		t.Fatal(err)
	}
	in.ImageFileID = "FREPLAY"
	if err := db.Receive(ctx, &in); err != nil {
		t.Fatal(err)
	}
	rows, err := db.Queue(ctx, a.ID)
	if err != nil || len(rows) != 1 || rows[0].ImageFileID != "FPRIVATE" {
		t.Fatal("replayed upload replaced original", err)
	}
	raw, err := json.Marshal(rows[0])
	if err != nil || strings.Contains(string(raw), "FPRIVATE") {
		t.Fatal("inbound serialized the image reference", err)
	}
	return &rows[0]
}

func claimTestImage(t *testing.T, db *IMStore, a *IMAccount, in *IMInbound) *IMRun {
	t.Helper()
	ctx := t.Context()
	p := &IMPlace{AccountID: a.ID, ChannelID: in.ChannelID}
	c, err := db.Attach(ctx, in, p, "thread", "")
	if err != nil {
		t.Fatal(err)
	}
	r := &IMRun{
		ID: NewID(), AccountID: a.ID, AgentConfigID: a.AgentConfigID, Version: a.Version,
		SessionID: c.SessionID, SessionGen: c.SessionGen, PlaceID: p.ID,
		ChannelID: in.ChannelID, ThreadTS: c.ThreadTS, Initiator: in.UserID, InboundID: in.ID, InputID: in.ID,
		Source: "slack", Destination: "thread", ImageStatus: "pending",
	}
	if err := db.Claim(ctx, r); err != nil {
		t.Fatal(err)
	}
	return r
}

func TestIMImageLifecycle(t *testing.T) {
	ctx := t.Context()
	st, a, _ := imageInstallation(t)
	db := st.IM
	in := receiveTestImage(t, db, a)
	r := claimTestImage(t, db, a, in)
	if err := db.Unclaim(ctx, r); err != nil {
		t.Fatal(err)
	}
	r.ID = NewID()
	if err := db.Claim(ctx, r); err != nil {
		t.Fatal(err)
	}
	for _, change := range []func(*IMRun){
		func(r *IMRun) { r.SessionGen = "new" },
		func(r *IMRun) { r.InboundID = NewID() },
		func(r *IMRun) { r.ChannelID = "C2" },
		func(r *IMRun) { r.Source = "peer" },
		func(r *IMRun) { r.Initiator = "other" },
		func(r *IMRun) { r.Version++ },
	} {
		wrong := *r
		change(&wrong)
		if id, _, err := db.RunImage(ctx, &wrong); err == nil || id != "" {
			t.Fatal("escaped original image audience")
		}
	}
	if id, ts, err := db.RunImage(ctx, r); err != nil || id != in.ImageFileID || ts != in.TS {
		t.Fatal("unavailable to original request", err)
	}
	if err := db.SetImageStatus(ctx, r, "https://private.example"); !errors.Is(err, ErrIMAccess) {
		t.Fatal("arbitrary status accepted", err)
	}
	if err := db.SetImageStatus(ctx, r, "sent"); err != nil {
		t.Fatal(err)
	}
	if err := db.Settle(ctx, r.ID, "paused", "", nil); err != nil {
		t.Fatal(err)
	}
	if err := db.RecoverIM(ctx); err != nil {
		t.Fatal(err)
	}
	paused, err := db.GetRun(ctx, r.ID)
	if err != nil || paused.ImageStatus != "sent" {
		t.Fatal("lost image status", err)
	}
	if id, ts, err := db.RunImage(ctx, paused); err != nil || id != in.ImageFileID || ts != in.TS {
		t.Fatal("lost pending approval reference", err)
	}
	if err := db.Settle(ctx, r.ID, "cancelled", "", nil); err != nil {
		t.Fatal(err)
	}
	if _, _, err := db.RunImage(ctx, paused); err == nil {
		t.Fatal("terminal image resolved")
	}
	history, err := db.History(ctx, r.SessionID)
	if err != nil || len(history) != 1 || history[0].ImageStatus != "sent" {
		t.Fatal("wrong resolved status", err)
	}
	raw, err := json.Marshal(history)
	if err != nil || strings.Contains(string(raw), "FPRIVATE") {
		t.Fatal("history exposed file ID", err)
	}
	assertNoIMImageIDs(t, db)
	if err := st.Sessions.Delete(ctx, r.SessionID); err != nil {
		t.Fatal(err)
	}
	if n, err := db.db.NewSelect().Model((*imImageInput)(nil)).Count(ctx); err != nil || n != 0 {
		t.Fatal("session left image history behind", err)
	}
}

func assertNoIMImageIDs(t *testing.T, db *IMStore) {
	t.Helper()
	if n, err := db.db.NewSelect().Model((*imImageInput)(nil)).Where("image_file_id<>''").Count(t.Context()); err != nil || n != 0 {
		t.Fatal("private file reference retained", err)
	}
}

func TestIMImageRevocation(t *testing.T) {
	for _, mode := range []string{"failure", "reject", "expired", "account", "provider", "vision"} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			st, a, pv := imageInstallation(t)
			db := st.IM
			in := receiveTestImage(t, db, a)
			switch mode {
			case "reject":
				if err := db.Reject(ctx, *in, "access", nil); err != nil {
					t.Fatal(err)
				}
				assertNoIMImageIDs(t, db)
				return
			case "expired":
				if _, err := db.db.NewUpdate().Model(in).Set("updated_at=?", time.Now().Add(-2*time.Hour)).WherePK().Exec(ctx); err != nil {
					t.Fatal(err)
				}
				if err := db.RecoverIM(ctx); err != nil {
					t.Fatal(err)
				}
				assertNoIMImageIDs(t, db)
				return
			}
			r := claimTestImage(t, db, a, in)
			switch mode {
			case "failure":
				if err := db.SetImageStatus(ctx, r, "unavailable"); err != nil {
					t.Fatal(err)
				}
				assertNoIMImageIDs(t, db)
			case "account":
				if err := db.Disable(ctx, a.ID); err != nil {
					t.Fatal(err)
				}
				assertNoIMImageIDs(t, db)
			case "provider":
				pv.BaseURL = "https://other.example"
				if err := st.Providers.Update(ctx, pv.ID, pv, nil); err != nil {
					t.Fatal(err)
				}
			case "vision":
				ac, err := st.AgentConfigs.Get(ctx, a.AgentConfigID)
				if err != nil {
					t.Fatal(err)
				}
				ac.Behavior.Vision = false
				if err := st.AgentConfigs.Update(ctx, ac.ID, ac, nil); err != nil {
					t.Fatal(err)
				}
			}
			assertNoIMImageIDs(t, db)
			if id, _, err := db.RunImage(ctx, r); err == nil || id != "" {
				t.Fatal("image available after change")
			}
			if err := db.SetImageStatus(ctx, r, "sent"); err == nil {
				t.Fatal("image reactivated")
			}
			if err := db.Settle(ctx, r.ID, "failed", "", nil); err != nil {
				t.Fatal(err)
			}
			assertNoIMImageIDs(t, db)
		})
	}
}

func TestIMImageOnlyCurrentSingleHumanFile(t *testing.T) {
	ctx := t.Context()
	st, a, _ := imageInstallation(t)
	db := st.IM
	for n, mutate := range []func(*IMInbound){
		func(in *IMInbound) { in.BotID = "B1" },
		func(in *IMInbound) { in.Files = []string{"one.png", "two.png"} },
		func(in *IMInbound) { in.ImageFileID = "https://files.example/one.png" },
		func(in *IMInbound) { in.Files = nil },
		func(in *IMInbound) { in.ImageFileID = "" },
	} {
		ts := time.Unix(10+int64(n), 0).UTC().Format("150405.000")
		in := &IMInbound{
			AccountID: a.ID, Version: a.Version, EventType: "message", TS: ts, ThreadTS: ts,
			ChannelID: "C1", UserID: "U1", Files: []string{"image.png"}, ImageFileID: "FPRIVATE",
		}
		mutate(in)
		if err := db.Receive(ctx, in); err != nil {
			t.Fatal(err)
		}
	}
	assertNoIMImageIDs(t, db)
	rows, err := db.Queue(ctx, a.ID)
	if err != nil || len(rows) != 5 {
		t.Fatal("ordinary messages lost", err)
	}
	for _, row := range rows {
		if row.ImageFileID != "" {
			t.Fatal("unexpected private reference")
		}
	}
}
