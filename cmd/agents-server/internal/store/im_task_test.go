package store

import (
	"errors"
	"testing"
	"time"

	"github.com/zzir/agents-go/agents/tasks"
)

func TestIMTaskTargetPermissions(t *testing.T) {
	ctx := t.Context()
	st, a := testIMAccount(t)
	wf := &Workflow{OwnerID: a.OwnerID, Name: "audit", Description: "review a request", Steps: WorkflowSteps{{Name: "review", Prompt: "review", AgentConfigID: a.AgentConfigID}}}
	if err := NormalizeWorkflow(wf); err != nil {
		t.Fatal(err)
	}
	if err := st.Workflows.Create(ctx, wf); err != nil {
		t.Fatal(err)
	}
	for _, config := range []IMAccount{
		{TaskAgents: StringList{NewID()}},
		{TaskCommands: true},
		{TaskWorkflows: StringList{wf.ID}},
	} {
		test := *a
		test.TaskAgents, test.TaskWorkflows, test.TaskCommands = config.TaskAgents, config.TaskWorkflows, config.TaskCommands
		if err := st.IM.SaveAccount(ctx, &test, "********"); !errors.Is(err, ErrIMAccess) {
			t.Fatalf("unauthorized target: %v", err)
		}
	}
	a.TaskAgents = StringList{a.AgentConfigID}
	a.TaskWorkflows = StringList{wf.ID}
	if err := st.IM.SaveAccount(ctx, a, "********"); err != nil {
		t.Fatal(err)
	}
	updated, err := st.IM.GetAccount(ctx, a.ID)
	if err != nil || len(updated.TaskAgents) != 1 || len(updated.TaskWorkflows) != 1 {
		t.Fatal("authorized choices lost", err)
	}
}

func TestIMTaskScheduleWake(t *testing.T) {
	ctx := t.Context()
	st, a := testIMAccount(t)
	db := st.IM
	def := &IMSchedule{OwnerID: a.OwnerID, AccountID: a.ID, Name: "Standup", Schedule: "0 9 * * *", Brief: "news", Enabled: true, ChannelID: "C", TargetName: "#news", Silent: true}
	if err := db.SaveSchedule(ctx, def, a.Version, 50); err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{"NOTHING_TO_REPORT", "daily update"} {
		t.Run(text, func(t *testing.T) {
			tick, ok, err := db.EnqueueSchedule(ctx, def, time.Now(), NewID(), "im_pause_proactive")
			if err != nil || !ok {
				t.Fatal(err)
			}
			root, err := db.BeginSchedule(ctx, tick)
			if err != nil {
				t.Fatal(err)
			}
			if err := db.Settle(ctx, root.ID, "completed", text, []IMOutbound{{Kind: "reply", Text: text, Part: 1, Parts: 1}}); err != nil {
				t.Fatal(err)
			}
			task := &Task{ID: NewID(), ParentRunID: root.ID, IMParentRunID: root.ID, ParentAgentConfigID: a.AgentConfigID, ParentSessionID: root.SessionID}
			debt := taskWakeup(task, tasks.StatusCompleted, "done", "result", NewID())
			if ok, err := st.Wakeups.Owe(ctx, debt); err != nil || !ok {
				t.Fatal(err)
			}
			task.ParentRunID, task.IMParentRunID = NewID(), NewID()
			if taskWakeup(task, tasks.StatusCompleted, "done", "result", NewID()).Inherit == debt.Inherit {
				t.Fatal("different initiating requests grouped")
			}
			const ts = "123.000001"
			wake := &IMRun{ID: NewID(), SessionID: root.SessionID, SessionGen: root.SessionGen, AccountID: a.ID, AgentConfigID: a.AgentConfigID, Version: a.Version,
				PlaceID: root.PlaceID, ParentID: root.ID, Source: "wake", Destination: "thread", Proactive: true, ChannelID: "C", ThreadTS: ts, InputID: debt.ID, Input: debt.Payload}
			claim := func() error { return db.ClaimWake(ctx, wake, []Wakeup{*debt}) }
			if err := claim(); err == nil {
				t.Fatal("claimed an unpublished wake")
			}
			if err := st.Sessions.Delete(ctx, root.SessionID); !errors.Is(err, ErrIMConflict) {
				t.Fatalf("discarded an unsettled task result: %v", err)
			}
			if text == "NOTHING_TO_REPORT" {
				if err := st.Wakeups.CancelFor(ctx, debt.Kind, debt.SourceID, debt.Attempt); err != nil {
					t.Fatal(err)
				}
				return
			}
			posts, err := db.NextPosts(ctx, a.ID)
			if err != nil || len(posts) != 1 || !posts[0].Root {
				t.Fatal(posts, err)
			}
			p := &posts[0]
			if err := db.Sending(ctx, p, a.Version); err != nil {
				t.Fatal(err)
			}
			if err := db.RecoverIM(ctx); err != nil {
				t.Fatal(err)
			}
			if err := claim(); err == nil {
				t.Fatal("claimed an unconfirmed wake")
			}
			if err := db.ResolvePost(ctx, a, p.ID, p.Version+1, "posted", ts); err != nil {
				t.Fatal(err)
			}
			wake.Generation = ts
			wake.Proactive = false
			if err := claim(); !errors.Is(err, ErrIMAccess) {
				t.Fatalf("removed proactive marker: %v", err)
			}
			wake.Proactive = true
			wake.Destination = "root"
			if err := claim(); !errors.Is(err, ErrIMAccess) {
				t.Fatalf("second top-level post: %v", err)
			}
			wake.Destination = "thread"
			if err := claim(); err != nil {
				t.Fatal(err)
			}
			if err := db.Settle(ctx, wake.ID, "completed", "", nil); err != nil {
				t.Fatal(err)
			}
			wake.ID = NewID()
			if err := claim(); err == nil {
				t.Fatal("replayed a claimed wake")
			}
		})
	}
}
