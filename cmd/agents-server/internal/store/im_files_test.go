package store

import (
	"errors"
	"testing"
	"time"
)

func fileFixture(t *testing.T) (*Stores, *IMAccount, *IMOutbound) {
	t.Helper()
	ctx := t.Context()
	st, a := testIMAccount(t)
	db := st.IM
	if got, err := db.GetAccount(ctx, a.ID); err != nil || got.FileReplies {
		t.Fatal("legacy installation opted in", err)
	}
	a.FileReplies = true
	if err := db.SaveAccount(ctx, a, "mask"); err != nil {
		t.Fatal(err)
	}
	if err := db.Verify(ctx, a); err != nil {
		t.Fatal(err)
	}
	if list, err := db.IMAccounts(ctx); err != nil || len(list) != 1 || !list[0].FileReplies {
		t.Fatal("option not listed", err)
	}
	for _, read := range []func() (*IMAccount, error){
		func() (*IMAccount, error) { return db.Credentials(ctx, a.ID, a.Version) },
		func() (*IMAccount, error) { return db.CheckAccount(ctx, a.ID, a.Version) },
	} {
		if got, err := read(); err != nil || !got.FileReplies {
			t.Fatal("option not available to connector", err)
		}
	}
	in := &IMInbound{Version: a.Version, AccountID: a.ID, ChannelID: "C1", ThreadTS: "123.001", TS: "123.001", UserID: "U1", EventType: "message"}
	if err := db.Receive(ctx, in); err != nil {
		t.Fatal(err)
	}
	p := &IMPlace{AccountID: a.ID, ChannelID: in.ChannelID}
	conv, err := db.Attach(ctx, in, p, "thread", "")
	if err != nil {
		t.Fatal(err)
	}
	r := &IMRun{
		ID: NewID(), SessionID: conv.SessionID, SessionGen: conv.SessionGen, AccountID: a.ID, Version: a.Version, PlaceID: p.ID,
		AgentConfigID: a.AgentConfigID, Source: "slack", Initiator: in.UserID, InboundID: in.ID,
		Destination: "thread", ThreadTS: in.ThreadTS, ChannelID: in.ChannelID,
	}
	if err := db.Claim(ctx, r); err != nil {
		t.Fatal(err)
	}
	const answer = "full report ✨"
	f := &IMFileDelivery{Name: "reply-123.md", Size: len(answer)}
	if err := db.Settle(ctx, r.ID, "completed", answer, []IMOutbound{{Kind: "reply", Text: "preview", File: f}}); err != nil {
		t.Fatal(err)
	}
	rows, err := db.NextPosts(ctx, a.ID)
	if err != nil || len(rows) != 1 || rows[0].File == nil || rows[0].File.Stage != "planned" {
		t.Fatal(rows, err)
	}
	post := &rows[0]
	post.Targets = []string{"other"}
	if err := db.Sending(ctx, post, a.Version); err != nil || len(post.Targets) != 0 {
		t.Fatal("file could trigger relay", err)
	}
	return st, a, post
}

func TestIMFileRecovery(t *testing.T) {
	for _, stage := range []string{"planned", "uploading", "sharing", "shared"} {
		t.Run(stage, func(t *testing.T) {
			ctx := t.Context()
			st, a, p := fileFixture(t)
			db := st.IM
			if stage != "planned" {
				before := *p
				if err := db.FileUpload(ctx, p, "F1"); err != nil {
					t.Fatal(err)
				}
				if err := db.FileUpload(ctx, &before, "F2"); !errors.Is(err, ErrIMConflict) {
					t.Fatal("stale upload accepted", err)
				}
			}
			if stage == "sharing" || stage == "shared" {
				if err := db.FileSharing(ctx, p, a.Version); err != nil {
					t.Fatal(err)
				}
				if err := db.FileSharing(ctx, p, a.Version); !errors.Is(err, ErrIMConflict) {
					t.Fatal("second completion", err)
				}
			}
			if stage == "shared" {
				if err := db.Receipt(ctx, p, "posted", "", "", 0); err != nil {
					t.Fatal(err)
				}
			} else if stale, err := db.StaleSends(ctx, time.Now().Add(time.Second)); err != nil || len(stale) != 1 || stale[0].File == nil || stale[0].File.Stage != stage {
				t.Fatal("stale sends lost file stage", err)
			}
			if err := db.RecoverIM(ctx); err != nil {
				t.Fatal(err)
			}
			got, err := db.GetPost(ctx, p.ID)
			if err != nil || got.File == nil {
				t.Fatal(err)
			}
			seen, files, err := db.HistoryExclusions(ctx, a.ID, p.ChannelID, p.ThreadTS)
			if err != nil || len(seen) != 1 || !seen[p.ThreadTS] || files["F1"] != (stage == "shared") {
				t.Fatal("wrong history exclusions", seen, files, err)
			}
			switch stage {
			case "planned", "uploading":
				if got.Status != "pending" || got.File.Stage != "planned" || got.File.ID != "" {
					t.Fatal("cannot safely restart before sharing", got)
				}
				if err := db.Sending(ctx, got, a.Version); err != nil {
					t.Fatal(err)
				}
			case "sharing":
				if got.Status != "unknown" || got.File.ID != "F1" {
					t.Fatal(got)
				}
				if checks, err := db.ReceiptChecks(ctx, a.ID, ""); err != nil || len(checks) != 1 || checks[0].File == nil || checks[0].File.ID != "F1" {
					t.Fatal("missing file receipt", err)
				}
				if err := db.ResolvePost(ctx, a, got.ID, got.Version, "retry", ""); !errors.Is(err, ErrIMConflict) {
					t.Fatal("ambiguous file replay", err)
				}
				if err := db.FileFallback(ctx, p, a.Version, []string{"duplicate"}, "failed"); !errors.Is(err, ErrIMConflict) {
					t.Fatal("ambiguous file fell back", err)
				}
				if err := db.ResolvePost(ctx, a, got.ID, got.Version, "posted", "F1"); !errors.Is(err, ErrIMConflict) {
					t.Fatal("accepted file ID as message timestamp", err)
				}
				if err := db.ResolvePost(ctx, a, got.ID, got.Version, "posted", "123.002"); err != nil {
					t.Fatal(err)
				}
			case "shared":
				if got.Status != "posted" || got.File.Stage != "shared" || got.PostedTS != "" {
					t.Fatal("wrong file receipt", got)
				}
				for _, other := range [][3]string{{NewID(), "C1", p.ThreadTS}, {a.ID, "C2", p.ThreadTS}, {a.ID, "C1", "456.001"}} {
					_, files, err := db.HistoryExclusions(ctx, other[0], other[1], other[2])
					if err != nil || len(files) != 0 {
						t.Fatal("file excluded outside the original thread", other, files, err)
					}
				}
				if err := st.Sessions.Delete(ctx, p.SessionID); err != nil {
					t.Fatal(err)
				}
				if exists, err := db.HasFilePlan(ctx, p.RunID); err != nil || exists {
					t.Fatal("orphan file receipt", err)
				}
			}
		})
	}
}

func TestIMFileFallback(t *testing.T) {
	ctx := t.Context()
	st, a, p := fileFixture(t)
	db := st.IM
	if err := db.FileUpload(ctx, p, "F1"); err != nil {
		t.Fatal(err)
	}
	if err := db.FileFallback(ctx, p, a.Version, []string{"a", "b", ""}, "rejected"); !errors.Is(err, ErrIMConflict) {
		t.Fatal(err)
	}
	parts := []string{"a", "b", "c", "d"}
	if err := db.FileFallback(ctx, p, a.Version, parts, "rejected"); err != nil {
		t.Fatal(err)
	}
	if exists, err := db.HasFilePlan(ctx, p.RunID); err != nil || !exists {
		t.Fatal("fallback policy lost", err)
	}
	for _, sid := range []string{"", p.SessionID} {
		rows, err := db.Deliveries(ctx, a.ID, sid)
		if err != nil || len(rows) != len(parts) {
			t.Fatal(rows, err)
		}
		for _, row := range rows {
			if row.Part == 1 && (row.File == nil || row.File.Stage != "fallback" || row.File.Reason != "rejected" || row.File.ID != "F1") {
				t.Fatal("fallback reason lost")
			}
		}
	}
	for i, part := range parts {
		head, err := db.NextPosts(ctx, a.ID)
		if err != nil || len(head) != 1 || head[0].Text != part || head[0].Part != i+1 || head[0].Parts != len(parts) || (head[0].File != nil) != (i == 0) {
			t.Fatal("wrong fallback fragment", i, head, err)
		}
		row := &head[0]
		row.Targets = []string{"other"}
		if err := db.Sending(ctx, row, a.Version); err != nil || len(row.Targets) != 0 {
			t.Fatal("fallback could activate a relay", err)
		}
		if err := db.Receipt(ctx, row, "posted", "123.002", "", 0); err != nil {
			t.Fatal(err)
		}
	}
	seen, files, err := db.HistoryExclusions(ctx, a.ID, p.ChannelID, p.ThreadTS)
	if err != nil || !seen["123.002"] || len(files) != 0 {
		t.Fatal("wrong fallback exclusions", seen, files, err)
	}
}

func TestIMFileAccess(t *testing.T) {
	ctx := t.Context()
	st, a, p := fileFixture(t)
	db := st.IM
	wrong := *p
	wrong.File = nil
	if err := db.Receipt(ctx, &wrong, "posted", "123.010", "", 0); !errors.Is(err, ErrIMConflict) {
		t.Fatal("text receipt for a file upload", err)
	}
	wrong = *p
	wrong.ThreadTS = "321.000"
	if err := db.FileUpload(ctx, &wrong, "F1"); !errors.Is(err, ErrIMConflict) {
		t.Fatal("accepted foreign thread", err)
	}
	if err := db.FileUpload(ctx, p, "F1"); err != nil {
		t.Fatal(err)
	}
	a.FileReplies = false
	if err := db.SaveAccount(ctx, a, "mask"); err != nil {
		t.Fatal(err)
	}
	if err := db.Verify(ctx, a); err != nil {
		t.Fatal(err)
	}
	if got, err := db.GetAccount(ctx, a.ID); err != nil || got.FileReplies {
		t.Fatal("failed to disable feature", err)
	}
	if err := db.FileSharing(ctx, p, a.Version); err == nil {
		t.Fatal("shared after grant changed")
	}
	if err := db.FileFallback(ctx, p, a.Version, []string{"duplicate"}, "rejected"); err == nil {
		t.Fatal("sent fallback after configuration changed")
	}
}
