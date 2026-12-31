package handler

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/zzir/agents-go/cmd/agents-server/internal/protocol"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
	"github.com/zzir/agents-go/cmd/agents-server/internal/testdb"
)

func postedIMProposal(t *testing.T, st *store.Stores) store.MemoryScope {
	t.Helper()
	ctx := t.Context()
	owner, err := st.Users.EnsureLocalUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	agent := &store.AgentConfig{OwnerID: owner.ID, Name: "Assistant", Memory: store.MemoryGroup{Tools: true}}
	if err := st.AgentConfigs.Create(ctx, agent); err != nil {
		t.Fatal(err)
	}
	a := &store.IMAccount{OwnerID: owner.ID, Name: "Notes", AgentConfigID: agent.ID, Description: "Summarize meetings",
		ResponseMode: "active", Members: store.StringList{"U2"}, Enabled: true, BotToken: "bot-secret", AppToken: "app-secret"}
	if err := testdb.CreateIMAccount(ctx, st.IM, a, SecretMask); err != nil {
		t.Fatal(err)
	}
	a.TeamID, a.AppID, a.BotID, a.BotUserID = "T1", "A1", "B1", "U1"
	if err := st.IM.Verify(ctx, a); err != nil {
		t.Fatal(err)
	}
	in := &store.IMInbound{AccountID: a.ID, Version: a.Version, EventType: "candidate", ChannelID: "C1", UserID: "U2",
		TS: "1.000001", ThreadTS: "1.000001", Text: "Summarize the meeting"}
	if err := st.IM.Receive(ctx, in); err != nil {
		t.Fatal(err)
	}
	if err := st.IM.PromoteCandidate(ctx, in); err != nil {
		t.Fatal(err)
	}
	in.EventType = "automatic"
	place := &store.IMPlace{AccountID: a.ID, ChannelID: in.ChannelID, Name: "#team"}
	conv, err := st.IM.Attach(ctx, in, place, "Meeting", "")
	if err != nil {
		t.Fatal(err)
	}
	run := &store.IMRun{ID: store.NewID(), SessionID: conv.SessionID, SessionGen: conv.SessionGen, PlaceID: place.ID,
		AccountID: a.ID, Version: a.Version, AgentConfigID: agent.ID, InboundID: in.ID, Source: "slack", Destination: "thread",
		Initiator: in.UserID, ChannelID: in.ChannelID, ThreadTS: in.ThreadTS, Proactive: true}
	if err := st.IM.Claim(ctx, run); err != nil {
		t.Fatal(err)
	}
	const args = `{"path":"chat/meeting","text":"Review on Friday"}`
	if err := st.IM.ProposeMemory(ctx, run, "secret-call", "memory_write", args); err != nil {
		t.Fatal(err)
	}
	if err := st.IM.Settle(ctx, run.ID, "completed", "summary", []store.IMOutbound{{Kind: "reply", Text: "summary", Part: 1, Parts: 1}}); err != nil {
		t.Fatal(err)
	}
	posts, err := st.IM.NextPosts(ctx, a.ID)
	if err != nil || len(posts) != 1 {
		t.Fatal("expected one reply", err)
	}
	if err := st.IM.Sending(ctx, &posts[0], a.Version); err != nil {
		t.Fatal(err)
	}
	if err := st.IM.Receipt(ctx, &posts[0], "posted", "2.000001", "", 0); err != nil {
		t.Fatal(err)
	}
	return store.MemoryScope{Kind: store.MemoryScopeChat, ID: place.ID}
}

func TestIMMemoryProposalRoutes(t *testing.T) {
	const root = "/memory-proposals"
	const approve, reject = `{"approve":true,"memory_scope":"chat"}`, `{"approve":false}`
	for _, decision := range []string{"agent", "chat", "reject", "stale"} {
		t.Run(decision, func(t *testing.T) {
			st := store.NewStores(testdb.New(t))
			scope := postedIMProposal(t, st)
			svc := &imTestService{}
			owner := imEngine(st, svc, protocol.UserInfo{ID: store.LocalUserID, Role: store.RoleAdmin})
			foreign := imEngine(st, svc, adminUser)
			member := imEngine(st, svc, memberUser)
			checkCount := func(want int) {
				t.Helper()
				raw := imCall(t, owner, "GET", "/accounts", "", 200)
				var view IMOverview
				if json.Unmarshal([]byte(raw), &view) != nil || len(view.Accounts) != 1 || view.Accounts[0].IMSettings == nil ||
					view.Awaiting != 0 || view.MemoryPending != want || view.Accounts[0].MemoryPending != want ||
					(view.Accounts[0].MemoryExpiresAt != nil) != (want > 0) || strings.Contains(raw, "Review on Friday") {
					t.Fatal("incorrect owner review count", raw)
				}
			}
			checkCount(1)
			var other IMOverview
			if json.Unmarshal([]byte(imCall(t, foreign, "GET", "/accounts", "", 200)), &other) != nil ||
				other.MemoryPending != 0 || len(other.Accounts) != 1 || other.Accounts[0].IMSettings != nil {
				t.Fatal("another administrator saw review details")
			}
			raw := imCall(t, owner, "GET", root, "", 200)
			var rows []store.IMMemoryProposal
			if json.Unmarshal([]byte(raw), &rows) != nil || len(rows) != 1 || !store.IsID(rows[0].ID) ||
				rows[0].ChannelID != "C1" || rows[0].ChannelName != "#team" || strings.Contains(raw, "place_id") ||
				rows[0].Preview.Alternative == nil || rows[0].Preview.Alternative.Path != "agent/meeting" || rows[0].Preview.Path != "chat/meeting" || rows[0].Preview.After != "Review on Friday" {
				t.Fatal("expected one owned proposal", raw)
			}
			path := root + "/" + rows[0].ID + "/decision"
			if got := imCall(t, member, "GET", root, "", 200); got != "[]" {
				t.Fatal(got)
			}
			imCall(t, member, "POST", path, approve, 404)
			if got := imCall(t, foreign, "GET", root, "", 200); got != "[]" {
				t.Fatal("proposal visible to another administrator")
			}
			imCall(t, foreign, "POST", path, approve, 404)
			imCall(t, foreign, "POST", path, reject, 404)
			imCall(t, owner, "POST", root+"/"+store.NewID()+"/decision", approve, 404)
			imCall(t, owner, "POST", root+"/invalid/decision", approve, 404)
			for _, invalid := range []string{
				"", `{}`, `null`, `{"approve":null}`, `{"approve":"true"}`, approve + reject,
				`{"approve":false,"memory_scope":"agent"}`, `{"approve":true,"memory_scope":"global"}`, `{"approve":true,"text":"secret"}`, `{"approve":true,"owner_id":"secret"}`,
			} {
				imCall(t, owner, "POST", path, invalid, 400)
			}
			imCall(t, owner, "POST", path, `{"approve":true}`, 409)
			if got := imCall(t, owner, "GET", root, "", 200); got != raw {
				t.Fatal("invalid request changed the proposal")
			}

			ctx := t.Context()
			var want string
			switch decision {
			case "agent", "chat":
				imCall(t, owner, "POST", path, `{"approve":true,"memory_scope":"`+decision+`"}`, 204)
				if decision == "agent" {
					if files, err := st.Memories.ListScope(ctx, scope); err != nil || len(files) > 0 {
						t.Fatal("unexpected local copy", files, err)
					}
					scope = store.MemoryScope{Kind: store.MemoryScopeIMAgent, ID: rows[0].AccountID}
				}
				want = "Review on Friday"
			case "reject":
				imCall(t, owner, "POST", path, reject, 204)
			case "stale":
				want = "Newer secret version"
				m := &store.Memory{OwnerID: store.LocalUserID, ScopeKind: scope.Kind, ScopeID: scope.ID, Key: "meeting", Content: want, WrittenBy: store.MemoryWrittenByUser}
				if err := st.Memories.Upsert(ctx, m, nil); err != nil {
					t.Fatal(err)
				}
				imCall(t, owner, "POST", path, approve, 409)
				imCall(t, owner, "POST", path, reject, 204)
			}
			checkCount(0)
			files, err := st.Memories.ListScope(ctx, scope)
			if err != nil || (want == "" && len(files) != 0) || (want != "" && (len(files) != 1 || files[0].Content != want)) {
				t.Fatal("unexpected chat memory", files, err)
			}
			if imCall(t, owner, "GET", root, "", 200) != "[]" {
				t.Fatal("decided change still pending")
			}
			if len(svc.woken) != 0 || len(svc.synced) != 0 {
				t.Fatal("decision triggered Slack activity")
			}
			if len(svc.proposalOwners) != 1 || svc.proposalOwners[0] != store.LocalUserID {
				t.Fatal("expected one refresh for the connection owner", svc.proposalOwners)
			}
		})
	}
}
