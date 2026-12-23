package store

import (
	"encoding/json"
	"errors"
	"slices"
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
	want := []string{"FPRIVATE3", "FPRIVATE2", "FPRIVATE4", "FPRIVATE1"}
	in := IMInbound{
		AccountID: a.ID, Version: a.Version, EventType: "message", TS: "100.001", ThreadTS: "100.001",
		ChannelID: "C1", UserID: "U1", Files: []string{"a.png", "a.png", "c.jpg", "d.jpg"}, ImageFileIDs: want,
	}
	if err := db.Receive(ctx, &in); err != nil {
		t.Fatal(err)
	}
	in.ImageFileIDs = []string{"FREPLAY1", "FREPLAY2", "FREPLAY3", "FREPLAY4"}
	if err := db.Receive(ctx, &in); err != nil {
		t.Fatal(err)
	}
	rows, err := db.Queue(ctx, a.ID)
	if err != nil || len(rows) != 1 || !slices.Equal(rows[0].ImageFileIDs, want) {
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
		if ids, _, err := db.RunImages(ctx, &wrong); err == nil || len(ids) != 0 {
			t.Fatal("escaped original image audience")
		}
	}
	if ids, ts, err := db.RunImages(ctx, r); err != nil || !slices.Equal(ids, in.ImageFileIDs) || ts != in.TS {
		t.Fatal("unavailable to original request", err)
	}
	if err := db.SetImageStatus(ctx, r, "https://private.example"); !errors.Is(err, ErrIMAccess) {
		t.Fatal("arbitrary status accepted", err)
	}
	if err := db.SetImageStatus(ctx, r, "sent"); err != nil {
		t.Fatal(err)
	}
	if err := st.PendingApprovals.Save(ctx, &PendingApproval{RunID: r.ID, SessionID: r.SessionID, State: "{}", ToolCalls: []byte("[]")}); err != nil {
		t.Fatal(err)
	}
	if err := db.Settle(ctx, r.ID, "paused", "", nil); err != nil {
		t.Fatal(err)
	}
	if err := db.RecoverIM(ctx); err != nil {
		t.Fatal(err)
	}
	paused, err := db.GetRun(ctx, r.ID)
	if err != nil || paused.Status != "paused" || paused.ImageStatus != "sent" {
		t.Fatal("lost image status", err)
	}
	if ids, ts, err := db.RunImages(ctx, paused); err != nil || !slices.Equal(ids, in.ImageFileIDs) || ts != in.TS {
		t.Fatal("lost pending approval reference", err)
	}
	if err := st.PendingApprovals.Delete(ctx, r.ID); err != nil {
		t.Fatal(err)
	}
	if err := db.Settle(ctx, r.ID, "cancelled", "", nil); err != nil {
		t.Fatal(err)
	}
	if _, _, err := db.RunImages(ctx, paused); err == nil {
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

func TestIMImageReferenceCompatibility(t *testing.T) {
	ctx := t.Context()
	st, a, _ := imageInstallation(t)
	db := st.IM
	in := IMInbound{
		AccountID: a.ID, Version: a.Version, EventType: "message", TS: "100.001", ThreadTS: "100.001",
		ChannelID: "C1", UserID: "U1", Files: []string{"image.png"}, ImageFileIDs: []string{"FPRIVATE"},
	}
	if err := db.Receive(ctx, &in); err != nil {
		t.Fatal(err)
	}
	var raw string
	if err := db.db.NewSelect().Model((*imImageInput)(nil)).Column("image_file_id").Where("inbound_id=?", in.ID).Scan(ctx, &raw); err != nil || raw != "FPRIVATE" {
		t.Fatal("changed legacy encoding", err)
	}
	rows, err := db.Queue(ctx, a.ID)
	if err != nil || len(rows) != 1 || !slices.Equal(rows[0].ImageFileIDs, in.ImageFileIDs) {
		t.Fatal("lost legacy queue entry", err)
	}
	r := claimTestImage(t, db, a, &rows[0])
	if ids, _, err := db.RunImages(ctx, r); err != nil || !slices.Equal(ids, in.ImageFileIDs) {
		t.Fatal("lost legacy reference", err)
	}
	for _, value := range []string{`["F1","F2"]`, `["F1","F1"]`, `["F1",`, `["F1","https://files.example"]`} {
		if _, err := db.db.NewUpdate().Model((*imImageInput)(nil)).Set("image_file_id=?", value).Where("inbound_id=?", in.ID).Exec(ctx); err != nil {
			t.Fatal(err)
		}
		if ids, _, err := db.RunImages(ctx, r); err == nil || len(ids) != 0 {
			t.Fatal("accepted inconsistent or malformed batch")
		}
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
			if ids, _, err := db.RunImages(ctx, r); err == nil || len(ids) != 0 {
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

func TestIMImageOnlyCompleteHumanBatch(t *testing.T) {
	ctx := t.Context()
	st, a, _ := imageInstallation(t)
	db := st.IM
	invalid := []func(*IMInbound){
		func(in *IMInbound) { in.BotID = "B1" },
		func(in *IMInbound) { in.Files = []string{"one.png", "two.png"} },
		func(in *IMInbound) { in.ImageFileIDs = []string{"https://files.example/one.png"} },
		func(in *IMInbound) { in.Files = nil },
		func(in *IMInbound) { in.ImageFileIDs = nil },
		func(in *IMInbound) {
			in.Files = []string{"one.png", "two.png"}
			in.ImageFileIDs = []string{"F1", "F1"}
		},
		func(in *IMInbound) {
			in.Files = []string{"one.png", "two.png"}
			in.ImageFileIDs = []string{"F1", "https://files.example/two.png"}
		},
		func(in *IMInbound) {
			in.Files = []string{"a", "b", "c", "d", "e"}
			in.ImageFileIDs = []string{"F1", "F2", "F3", "F4", "F5"}
		},
	}
	for n, mutate := range invalid {
		ts := time.Unix(10+int64(n), 0).UTC().Format("150405.000")
		in := &IMInbound{
			AccountID: a.ID, Version: a.Version, EventType: "message", TS: ts, ThreadTS: ts,
			ChannelID: "C1", UserID: "U1", Files: []string{"image.png"}, ImageFileIDs: []string{"FPRIVATE"},
		}
		mutate(in)
		if err := db.Receive(ctx, in); err != nil {
			t.Fatal(err)
		}
	}
	assertNoIMImageIDs(t, db)
	rows, err := db.Queue(ctx, a.ID)
	if err != nil || len(rows) != len(invalid) {
		t.Fatal("ordinary messages lost", err)
	}
	for _, row := range rows {
		if len(row.ImageFileIDs) != 0 {
			t.Fatal("unexpected private reference")
		}
	}
}

func TestIMImageDisclosureReceipt(t *testing.T) {
	ctx := t.Context()
	st, a, provider := imageInstallation(t)
	db := st.IM
	receive := func(ts string) *IMInbound {
		t.Helper()
		in := &IMInbound{AccountID: a.ID, Version: a.Version, EventType: "message", DM: true, ChannelID: "D1", UserID: "U1", TS: ts, ThreadTS: ts, ImageFileIDs: []string{"F1", "F2"}, Files: []string{"image.png", "sample.png"}}
		if err := db.Receive(ctx, in); err != nil {
			t.Fatal(err)
		}
		return in
	}
	attach := func(in *IMInbound) error {
		p := &IMPlace{AccountID: a.ID, ChannelID: "D1", UserID: "U1", DM: true}
		_, err := db.Attach(ctx, in, p, "thread", "image notice")
		return err
	}
	first, second := receive("101.001"), receive("102.001")
	if err := attach(first); err != nil {
		t.Fatal(err)
	}
	if err := attach(second); !errors.Is(err, ErrIMConflict) {
		t.Fatal("raced a pending image notice", err)
	}
	rows, err := db.NextPosts(ctx, a.ID)
	if err != nil || len(rows) != 1 || rows[0].Kind != "disclosure" {
		t.Fatal(rows, err)
	}
	p := &rows[0]
	if err := db.Sending(ctx, p, a.Version); err != nil {
		t.Fatal(err)
	}
	if err := db.RecoverIM(ctx); err != nil {
		t.Fatal(err)
	}
	if err := attach(second); !errors.Is(err, ErrIMConflict) {
		t.Fatal("raced an unconfirmed image notice", err)
	}
	if err := db.ResolvePost(ctx, a, p.ID, p.Version+1, "posted", "102.002"); err != nil {
		t.Fatal(err)
	}
	if err := attach(second); err != nil {
		t.Fatal(err)
	}
	if rows, err := db.NextPosts(ctx, a.ID); err != nil || len(rows) != 0 {
		t.Fatal("repeated a confirmed notice", rows, err)
	}
	provider.BaseURL = "https://other.example"
	if err := st.Providers.Update(ctx, provider.ID, provider, nil); err != nil {
		t.Fatal(err)
	}
	a.ImageProviderUpdatedAt = provider.UpdatedAt
	if err := db.SaveAccount(ctx, a, "mask"); err != nil {
		t.Fatal(err)
	}
	if err := db.Verify(ctx, a); err != nil {
		t.Fatal(err)
	}
	if err := attach(receive("103.001")); err != nil {
		t.Fatal(err)
	}
	if rows, err := db.NextPosts(ctx, a.ID); err != nil || len(rows) != 1 || rows[0].Kind != "disclosure" {
		t.Fatal("provider change did not renew the notice", rows, err)
	}
	if err := st.Sessions.Delete(ctx, first.SessionID); err != nil {
		t.Fatal(err)
	}
	if n, err := db.db.NewSelect().Model((*imImageDisclosure)(nil)).Count(ctx); err != nil || n != 0 {
		t.Fatal("deleted notice left provider evidence", err)
	}
}
