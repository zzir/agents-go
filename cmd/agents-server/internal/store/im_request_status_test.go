package store

import (
	"encoding/json"
	"testing"
)

func TestIMRequestStatus(t *testing.T) {
	for _, mode := range []string{"decisions", "late receipt", "unverified", "delivery failure", "ambiguous DM", "restart during DM", "failed status"} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			check := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			st, a := testIMAccount(t)
			db := st.IM
			a.DMApprover, a.UnifiedApprovals = "U2", true
			check(db.SaveAccount(ctx, a, "mask"))
			check(db.Verify(ctx, a))
			in := &IMInbound{AccountID: a.ID, Version: a.Version, EventType: "message", ChannelID: "C1", UserID: "U1", ThreadTS: "1.001", TS: "1.001"}
			check(db.Receive(ctx, in))
			place := &IMPlace{AccountID: a.ID, ChannelID: in.ChannelID, Name: "team"}
			thread, err := db.Attach(ctx, in, place, "topic", "")
			check(err)
			r := &IMRun{ID: NewID(), SessionID: thread.SessionID, SessionGen: thread.SessionGen, AccountID: a.ID, PlaceID: place.ID,
				AgentConfigID: a.AgentConfigID, InboundID: in.ID, Source: "slack", Destination: "thread", Initiator: in.UserID,
				ChannelID: in.ChannelID, ThreadTS: in.ThreadTS, Version: a.Version}
			check(db.Claim(ctx, r))
			pause := func() IMDecision {
				call := PendingToolCall{ToolCallID: NewID(), ApprovalID: NewID(), ToolName: "memory_view"}
				raw, err := json.Marshal([]PendingToolCall{call})
				check(err)
				check(st.PendingApprovals.Save(ctx, &PendingApproval{RunID: r.ID, SessionID: r.SessionID, State: "{}", ToolCalls: raw}))
				pending, err := st.PendingApprovals.Get(ctx, r.ID)
				check(err)
				check(db.Settle(ctx, r.ID, "paused", "", []IMOutbound{
					{Kind: "approval_dm", Text: "Review", Approval: &IMApproval{ApprovalID: call.ApprovalID, CallID: call.ToolCallID, DMButtons: true}},
					{Kind: "approval_status", Text: RequestWaiting},
				}))
				r, err = db.GetRun(ctx, r.ID)
				check(err)
				return IMDecision{Pending: pending, Call: call, Approve: true}
			}
			d := pause()
			posts, err := db.NextPosts(ctx, a.ID)
			check(err)
			if len(posts) != 2 || posts[0].Kind != "approval_status" || posts[1].Kind != "approval_dm" {
				t.Fatal("expected one status and one review")
			}
			post, dm := &posts[0], &posts[1]
			check(db.Sending(ctx, post, a.Version))
			edit := func(want string) IMCardUpdate {
				t.Helper()
				rows, err := db.CardUpdates(ctx, a)
				check(err)
				for _, u := range rows {
					if u.OutboundID == post.ID {
						if want == "" || u.Status != want || u.PostedTS != "2.001" || u.ChannelID != in.ChannelID {
							t.Fatalf("edit = %+v, want %q", u, want)
						}
						return u
					}
				}
				if want != "" {
					t.Fatal("missing edit", want)
				}
				return IMCardUpdate{}
			}
			switch mode {
			case "restart during DM":
				check(db.Receipt(ctx, post, "posted", "2.001", "", 0))
				dm.ChannelID = "D2"
				check(db.Sending(ctx, dm, a.Version))
				check(db.RecoverIM(ctx))
				check(db.CardUpdated(ctx, edit(RequestUncertain)))
				fresh, err := db.GetPost(ctx, dm.ID)
				check(err)
				check(db.Receipt(ctx, fresh, "posted", "3.001", "verified", 0))
				check(db.CardUpdated(ctx, edit(RequestNotified)))
				check(db.Resume(ctx, r, d))
				check(db.CardUpdated(ctx, edit(RequestApproved)))
				edit("")
			case "failed status":
				check(db.Receipt(ctx, post, "failed", "", "unavailable", 0))
				check(db.Resume(ctx, r, d))
				pause()
				rows, err := db.NextPosts(ctx, a.ID)
				check(err)
				if len(rows) != 2 || rows[0].Kind != "approval_status" || rows[0].Text != RequestWaiting ||
					rows[0].Pause != r.Pause || rows[0].Attempts != 0 {
					t.Fatal("missing a fresh status after a definite delivery failure", rows)
				}
			case "late receipt":
				check(db.Resume(ctx, r, d))
				check(db.Receipt(ctx, post, "posted", "2.001", "", 0))
				check(db.CardUpdated(ctx, edit(RequestApproved)))
				edit("")
			case "unverified":
				check(db.Receipt(ctx, post, "unknown", "", "timeout", 0))
				check(db.Resume(ctx, r, d))
				check(db.Settle(ctx, r.ID, "completed", "done", []IMOutbound{{Kind: "reply", Text: "done"}}))
				rows, err := db.NextPosts(ctx, a.ID)
				check(err)
				if len(rows) != 1 || rows[0].Kind != "reply" {
					t.Fatal("unknown notice held up the answer", rows)
				}
				check(db.ResolvePost(ctx, a, post.ID, post.Version+1, "posted", "9.999"))
				edit("")
			case "decisions":
				check(db.Receipt(ctx, post, "posted", "2.001", "", 0))
				check(db.Resume(ctx, r, d))
				approved := edit(RequestApproved)
				d = pause()
				check(db.CardUpdated(ctx, approved))
				waiting := edit(RequestWaiting)
				rows, err := db.NextPosts(ctx, a.ID)
				check(err)
				if len(rows) != 1 || rows[0].Kind != "approval_dm" {
					t.Fatal("second pause queued a duplicate status")
				}
				d.Approve = false
				check(db.Resume(ctx, r, d))
				check(db.CardUpdated(ctx, waiting))
				check(db.CardUpdated(ctx, edit(RequestRejected)))
				edit("")
			case "delivery failure", "ambiguous DM":
				check(db.Receipt(ctx, post, "posted", "2.001", "", 0))
				if mode == "delivery failure" {
					check(db.Receipt(ctx, dm, "failed", "", "unavailable", 0))
					check(db.CardUpdated(ctx, edit(RequestFailed)))
				} else {
					dm.ChannelID = "D2"
					check(db.Sending(ctx, dm, a.Version))
					check(db.Receipt(ctx, dm, "unknown", "", "timeout", 0))
					check(db.CardUpdated(ctx, edit(RequestUncertain)))
				}
				check(db.Settle(ctx, r.ID, "expired", "", nil))
				if mode == "ambiguous DM" {
					fresh, err := db.GetPost(ctx, dm.ID)
					check(err)
					check(db.Receipt(ctx, fresh, "posted", "3.001", "verified", 0))
				}
				check(db.CardUpdated(ctx, edit(RequestExpired)))
				edit("")
			}
		})
	}
}
