package bridge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/zzir/agents-go/cmd/agents-server/internal/protocol"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

// Keep the parent and child model requests independent. Either may arrive
// first, and the parent can issue instructions while the child is paused.
func TestIMSessionToolsAcrossTurns(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	type request struct {
		body  string
		reply chan []any
	}
	public, local := make(chan request), make(chan request)
	_, srv := newRecordingModel(t, func(_ int, body []byte) []any {
		req := request{string(body), make(chan []any, 1)}
		dst := public
		if strings.Contains(req.body, "Reply locally only") {
			dst = local
		}
		if strings.Contains(req.body, chatReplyTool) != (dst == public) {
			t.Error("reply tool offered to the wrong audience")
		}
		if strings.Contains(req.body, "private-owner-memory") || dst == public && strings.Contains(req.body, "private-local-answer") {
			t.Error("private content reached the wrong model request")
		}
		select {
		case dst <- req:
			select {
			case output := <-req.reply:
				return output
			case <-ctx.Done():
			}
		case <-ctx.Done():
		}
		return sayOutput("done")
	})
	defer srv.Close()
	defer cancel()
	next := func(dst chan request, want string) request {
		t.Helper()
		select {
		case req := <-dst:
			if !strings.Contains(req.body, want) {
				t.Fatalf("model request missing %q", want)
			}
			return req
		case <-time.After(5 * time.Second):
			t.Fatalf("waiting for %q in model input", want)
			return request{}
		}
	}
	result := func(req request, callID string) string {
		t.Helper()
		var body struct {
			Input []struct {
				CallID string `json:"call_id"`
				Output string `json:"output"`
			}
		}
		if err := json.Unmarshal([]byte(req.body), &body); err != nil {
			t.Fatal(err)
		}
		for _, in := range body.Input {
			if in.CallID == callID && in.Output != "" {
				return in.Output
			}
		}
		t.Fatalf("missing output for %s", callID)
		return ""
	}

	r, ordinary, agent := trustFixture(t, srv.URL)
	agent.Session.SessionTools, agent.Memory.Tools = true, true
	if _, err := r.db.NewUpdate().Model(agent).Column("session", "memory").WherePK().Exec(ctx); err != nil {
		t.Fatal(err)
	}
	parent, root := setupIMThread(t, r, agent.ID, ordinary.WorkspaceID)
	db := r.Deps.IM
	if err := r.Deps.Memories.Upsert(ctx, &store.Memory{ScopeKind: "user", ScopeID: parent.OwnerID, Key: "MEMORY.md", Content: "private-owner-memory", WrittenBy: "user"}, nil); err != nil {
		t.Fatal(err)
	}
	sibling := *parent
	sibling.ID, sibling.Gen, sibling.Name = store.NewID(), "", "another thread"
	if err := r.Deps.Sessions.Create(ctx, &sibling); err != nil {
		t.Fatal(err)
	}
	// Deliberately offer a post even on local outcomes. The durable outbox
	// must enforce the recorded destination for answers, pauses and stops.
	service := r.IM.(*imStub)
	service.outcome = func(out *RunOutcome) {
		status, kind, text := "completed", "reply", out.FinalText
		switch {
		case out.Cancelled:
			status, kind, text = "cancelled", "stopped", "stopped"
		case out.Interrupted:
			status, kind, text = "paused", "approval", "approval"
		case out.ErrCode != "" || out.ErrMessage != "":
			t.Errorf("unexpected outcome: %+v", out)
		}
		if err := db.Settle(context.Background(), out.RunID, status, text, []store.IMOutbound{{Kind: kind, Text: text}}); err != nil {
			t.Error(err)
		}
	}
	service.check = func(_ context.Context, run *store.IMRun) error {
		if run.ID != root.ID || run.Initiator != root.Initiator {
			return store.ErrIMAccess
		}
		return nil
	}
	approve := func(runID, callID string) {
		t.Helper()
		if status := awaitRunSettled(t, r, runID); status != RunInterrupted {
			t.Fatalf("%s did not wait for approval: %s", callID, status)
		}
		pending, call, err := r.Deps.PendingApprovals.FindCall(ctx, runID, callID)
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := r.ResolveOwnedCall(ctx, pending, call, true, ApprovalOnce, "", nil); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := r.StartIMRun(root.ID, parent.ID, agent.ID, parent.WorkspaceID, root.Input, func() error { return db.Claim(ctx, root) }); err != nil {
		t.Fatal(err)
	}
	next(public, "session_start").reply <- callOutput("start", "session_start", `{"name":"Investigation","text":"first instruction"}`)
	approve(root.ID, "start")
	accepted := next(public, "Accepted local instruction")
	var child store.Session
	if err := r.db.NewSelect().Model(&child).Where("derived_from=?", parent.ID).Scan(ctx); err != nil {
		t.Fatal(err)
	}
	if !parent.CanDirect(&child) || child.Hidden || child.DerivedRoot != root.ID || child.IMKind != "derived" ||
		child.WorkspaceID != ordinary.WorkspaceID || !strings.Contains(accepted.body, child.ID) {
		t.Fatal("lost parent binding", child)
	}
	if _, err := db.Conversation(ctx, child.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("derived session acquired a Slack thread", err)
	}
	first, ok := r.hub.ActiveRunForSession(child.ID)
	if !ok {
		t.Fatal("missing first turn")
	}
	next(local, "first instruction").reply <- callOutput("nested", "session_start", `{"name":"Nested","text":"recurse"}`)
	approve(first, "nested")
	next(local, errSessionTarget.Error()).reply <- callOutput("check", "exec_command", `{"cmd":"echo check"}`)
	call := pausedCommand(t, r, child.ID, first)
	r.hub.waitDone(first, time.Now().Add(5*time.Second))
	pending, err := r.Deps.PendingApprovals.Get(ctx, first)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.ResolveSlackCall(ctx, pending, &call, &store.IMInbound{}, true); !errors.Is(err, store.ErrIMAccess) {
		t.Fatal("accepted Slack approval of local work", err)
	}
	if _, _, err := r.ResolveOwnedCall(ctx, pending, &call, true, ApprovalAll, "", nil); !errors.Is(err, ErrIMBinding) {
		t.Fatal("accepted standing trust", err)
	}

	accepted.reply <- callOutput("list", "session_list", `{"query":""}`)
	list := next(public, protocol.SessionRequiresAction)
	var rows []struct {
		ID     string `json:"session_id"`
		Direct bool   `json:"can_direct"`
		Status string
	}
	if err := json.Unmarshal([]byte(result(list, "list")), &rows); err != nil {
		t.Fatal(err)
	}
	visible := map[string]bool{}
	for _, row := range rows {
		visible[row.ID] = true
		if row.Direct != (row.ID == child.ID) || row.ID == child.ID && row.Status != protocol.SessionRequiresAction {
			t.Fatal("incorrect capability or status", row)
		}
	}
	if len(rows) != 3 || !visible[parent.ID] || !visible[sibling.ID] || !visible[child.ID] {
		t.Fatal("wrong session scope", rows)
	}
	list.reply <- callOutput("other", "session_send", fmt.Sprintf(`{"session_id":%q,"text":"forbidden"}`, sibling.ID))
	approve(root.ID, "other")
	next(public, errSessionTarget.Error()).reply <- callOutput("foreign", "session_stop", fmt.Sprintf(`{"session_id":%q}`, sibling.ID))
	approve(root.ID, "foreign")
	blocked := next(public, "foreign")
	if !strings.Contains(result(blocked, "foreign"), errSessionTarget.Error()) {
		t.Fatal("allowed stopping a sibling thread")
	}
	blocked.reply <- callOutput("send", "session_send", fmt.Sprintf(`{"session_id":%q,"text":"queued instruction"}`, child.ID))
	approve(root.ID, "send")
	sent := next(public, "queued instruction")
	orders, err := r.Deps.Sessions.Orders(ctx, "")
	if err != nil || len(orders) != 1 || orders[0].SessionID != child.ID || orders[0].RootID != root.ID || orders[0].Version != root.Version {
		t.Fatal("instruction crossed the approval boundary", orders, err)
	}
	if _, _, err := r.ResolveOwnedCall(ctx, pending, &call, false, ApprovalOnce, "declined", nil); err != nil {
		t.Fatal(err)
	}
	next(local, "declined").reply <- sayOutput("private-local-answer")
	held := next(local, "queued instruction")
	second, ok := r.hub.ActiveRunForSession(child.ID)
	if !ok || second == first {
		t.Fatal("missing queued turn")
	}
	info, _ := r.hub.Info(second)
	if _, err := r.InjectInput(ctx, info, protocol.InjectQueueSteer, "slack", "", "public"); !errors.Is(err, ErrIMBinding) {
		t.Fatal("accepted public steer", err)
	}
	sent.reply <- callOutput("stop", "session_stop", fmt.Sprintf(`{"session_id":%q}`, child.ID))
	approve(root.ID, "stop")
	stopped := next(public, "Stop requested.")
	if got := awaitRunSettled(t, r, second); got != RunCancelled {
		t.Fatal("child did not stop", got)
	}
	held.reply <- sayOutput("late reply")
	stopped.reply <- callOutput("reply", chatReplyTool, `{"message":"public answer"}`)
	if got := awaitRunSettled(t, r, root.ID); got != RunCompleted {
		t.Fatal("stopping the child affected the parent", got)
	}
	for id, status := range map[string]string{first: "completed", second: "cancelled"} {
		r.hub.waitDone(id, time.Now().Add(5*time.Second))
		row, err := db.GetRun(ctx, id)
		if err != nil || row.Status != status || row.Source != "session" || row.Destination != "local" ||
			row.SessionGen != child.Gen || row.ParentID != root.ID || row.Initiator != root.Initiator || row.Version != root.Version ||
			row.PlaceID != root.PlaceID || row.AccountID != root.AccountID || row.AgentConfigID != root.AgentConfigID ||
			row.ThreadTS != "" || row.ChannelID != "" || row.InputID == "" {
			t.Fatal("lost local run identity", row, err)
		}
	}
	r.hub.waitDone(root.ID, time.Now().Add(5*time.Second))
	if rows, err := r.Deps.Sessions.Orders(ctx, ""); err != nil || len(rows) != 0 {
		t.Fatal(rows, err)
	}
	if wakes, err := r.Deps.Wakeups.Pending(ctx, parent.ID); err != nil || len(wakes) != 0 {
		t.Fatal("local turn triggered a parent wake", wakes, err)
	}
	if posts, err := db.Deliveries(ctx, root.AccountID, child.ID); err != nil || len(posts) != 0 {
		t.Fatal("local turn generated a Slack delivery", posts, err)
	}
	if posts, err := db.NextPosts(ctx, root.AccountID); err != nil || len(posts) != 1 || posts[0].RunID != root.ID ||
		posts[0].Text != "public answer" || posts[0].ThreadTS != root.ThreadTS {
		t.Fatal("unexpected Slack delivery", posts, err)
	}
}
