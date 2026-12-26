package bridge

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zzir/agents-go/agents"
	"github.com/zzir/agents-go/cmd/agents-server/internal/protocol"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

// Only the global Helper has the approved skill. Recovering the entry by
// name would run the wrong tool set and send the next request to its provider.
func TestApprovalResumesSameNamedHandoffTarget(t *testing.T) {
	for _, change := range []string{"unchanged", "renamed", "removed", "replaced"} {
		t.Run(change, func(t *testing.T) { testHandoffApproval(t, change) })
	}
}

func testHandoffApproval(t *testing.T, change string) {
	t.Helper()
	ctx := t.Context()
	const content = "Target skill instructions"
	var calls atomic.Int32
	url := handoffApprovalModel(t, content, &calls)
	r, sessions, _, configs := newTaskTestRunner(t)
	skill := &store.Skill{OwnerID: store.LocalUserID, Scope: store.ScopeGlobal, Name: "example", Description: "Example", Content: content}
	if err := r.Deps.Skills.Create(ctx, skill); err != nil {
		t.Fatal(err)
	}
	target := &store.AgentConfig{
		OwnerID: store.LocalUserID, Scope: store.ScopeGlobal, Name: "Helper", Model: "gpt-test",
		ProviderID: testProvider(t, r.db, "target", "test", url+"/target"), Skills: store.StringList{skill.ID},
		Approval: store.ApprovalGroup{ApproveTools: store.StringList{"read_skill"}},
	}
	if err := configs.Create(ctx, target); err != nil {
		t.Fatal(err)
	}
	entry := &store.AgentConfig{
		OwnerID: store.LocalUserID, Scope: store.ScopePrivate, Name: "Helper", Model: "gpt-test",
		ProviderID: testProvider(t, r.db, "entry", "test", url+"/entry"), Skills: store.StringList{}, Handoffs: store.StringList{target.ID},
	}
	if err := configs.Create(ctx, entry); err != nil {
		t.Fatal(err)
	}
	sess := &store.Session{OwnerID: store.LocalUserID, ID: store.NewID(), Name: "chat"}
	if err := sessions.Create(ctx, sess); err != nil {
		t.Fatal(err)
	}

	first := runChat(t, r, sess, entry, "Ask the global helper for the example skill.")
	if !first.Interrupted || calls.Load() != 2 {
		t.Fatalf("expected a pause at the handoff target, got %+v", first)
	}
	fresh := testRunner(ctx, t, r.db)
	pending, call, err := fresh.Deps.PendingApprovals.FindByToolCall(ctx, "read")
	if err != nil || pending.RunID != first.RunID || pending.AgentConfigID != entry.ID {
		t.Fatalf("expected pending approval on the entry run, got %+v (%v)", pending, err)
	}

	update := func(ac *store.AgentConfig) {
		t.Helper()
		if err := configs.Update(ctx, ac.ID, ac, nil); err != nil {
			t.Fatal(err)
		}
	}
	switch change {
	case "renamed":
		target.Name = "Renamed"
		update(target)
	case "removed":
		entry.Handoffs = nil
		update(entry)
	case "replaced":
		replacement := *target
		target.Name = "Retired"
		update(target)
		replacement.ID = store.NewID()
		if err := configs.Create(ctx, &replacement); err != nil {
			t.Fatal(err)
		}
		entry.Handoffs = store.StringList{replacement.ID}
		update(entry)
	}

	if change == "removed" || change == "replaced" {
		if _, _, err := fresh.ResolveApproval(ctx, call.ToolCallID, true, ApprovalOnce, "", nil); !errors.Is(err, ErrApprovalAgentConflict) {
			t.Fatalf("expected a conflict for an unreachable handoff target, got %v", err)
		}
		row, err := fresh.Deps.PendingApprovals.Get(ctx, first.RunID)
		if err != nil || row.State != pending.State || !bytes.Equal(row.ToolCalls, pending.ToolCalls) || calls.Load() != 2 {
			t.Fatalf("expected an unchanged pause, got %+v (%v), requests = %d", row, err, calls.Load())
		}
		// Restoring the original edge lets the same pending decision proceed.
		entry.Handoffs = store.StringList{target.ID}
		update(entry)
	}

	result := decide(t, fresh, first.RunID, *call, ApprovalOnce)
	if result.Interrupted || result.ErrMessage != "" || result.FinalText != "done" || calls.Load() != 3 {
		t.Fatalf("resumed outcome = %+v, requests = %d", result, calls.Load())
	}
}

func handoffApprovalModel(t *testing.T, content string, calls *atomic.Int32) string {
	t.Helper()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		response := finishedResponse()
		switch calls.Add(1) {
		case 1:
			if req.URL.Path != "/entry/responses" {
				t.Errorf("entry request to %s", req.URL.Path)
			}
			response["output"] = callOutput("transfer", "transfer_to_helper", "{}")
		case 2:
			if req.URL.Path != "/target/responses" {
				t.Errorf("handoff request to %s", req.URL.Path)
			}
			response["output"] = callOutput("read", "read_skill", `{"name":"example"}`)
		case 3:
			if req.URL.Path != "/target/responses" {
				t.Errorf("resumed request to %s, want target provider", req.URL.Path)
			}
			var body struct{ Input []map[string]any }
			if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
				t.Error(err)
			}
			if !slices.ContainsFunc(body.Input, func(item map[string]any) bool {
				return item["type"] == "function_call_output" && item["call_id"] == "read" && item["output"] == content
			}) {
				t.Error("missing approved target skill result")
			}
		default:
			t.Error("unexpected extra model request")
		}
		send := sseWriter(w)
		sseCreated(send)
		send("response.completed", map[string]any{"type": "response.completed", "sequence_number": 1, "response": response})
	}))
	t.Cleanup(srv.Close)
	old := http.DefaultTransport
	http.DefaultTransport = srv.Client().Transport
	t.Cleanup(func() { http.DefaultTransport = old })
	return srv.URL
}

func TestApprovalRegistrySeparatesLegacyNamesFromIDs(t *testing.T) {
	state := pausedState(t)
	entry := state.CurrentAgent
	target := &agents.Agent{Name: entry.Name}
	// A name can itself be the ID of another agent.
	other := &agents.Agent{Name: "target"}
	built := &BuildResult{AgentIDs: map[*agents.Agent]string{entry: "entry", target: "target", other: "other"}}
	legacy, err := state.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := built.restoreApproval(legacy, false); !errors.Is(err, ErrApprovalAgentConflict) {
		t.Fatalf("ambiguous legacy name: %v", err)
	}

	state.CurrentAgent, state.Interruptions[0].Agent = target, target
	data, err := state.MarshalJSONWithAgentKeys(built.AgentIDs)
	if err != nil {
		t.Fatal(err)
	}
	restored, err := built.restoreApproval(data, true)
	if err != nil || restored.CurrentAgent != target || restored.Interruptions[0].Agent != target {
		t.Fatalf("config ID selected the wrong agent: %v", err)
	}
	delete(built.AgentIDs, target)
	if _, err := built.restoreApproval(data, true); !errors.Is(err, ErrApprovalAgentConflict) {
		t.Fatalf("unreachable ID fell back to a name: %v", err)
	}
	restored, err = built.restoreApproval(legacy, false)
	if err != nil || restored.CurrentAgent != entry || restored.Interruptions[0].Agent != entry {
		t.Fatalf("unique legacy name failed to restore: %v", err)
	}

	// The target disappeared, leaving its namesake as the only match.
	output := userInputItems(t, `{"type":"function_call_output","call_id":"handoff","output":"ok"}`)[0]
	state.SessionItems = []*agents.RunItem{{Kind: agents.ItemHandoffOutput, Agent: entry, HandoffTo: target, RawInput: &output}}
	legacy, err = state.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := built.restoreApproval(legacy, false); !errors.Is(err, ErrApprovalAgentConflict) {
		t.Fatalf("legacy handoff resumed on its own source: %v", err)
	}
}

func TestSameNamedHandoffEventsCarryBothConfigIDs(t *testing.T) {
	entry, target := &agents.Agent{Name: "Helper"}, &agents.Agent{Name: "Helper"}
	ids := map[*agents.Agent]string{entry: "private", target: "global"}
	r := &Runner{}
	var handoff protocol.RunHandoff
	var start protocol.RunAgentStart
	send := func(_ string, payload any) {
		switch event := payload.(type) {
		case protocol.RunHandoff:
			handoff = event
		case protocol.RunAgentStart:
			start = event
		}
	}
	r.handleStreamEvent(&agents.RunItemStreamEvent{Item: &agents.RunItem{
		Kind: agents.ItemHandoffOutput, HandoffFrom: entry, HandoffTo: target,
	}}, "run", send, ids)
	r.handleStreamEvent(&agents.AgentUpdatedStreamEvent{NewAgent: target}, "run", send, ids)
	if handoff.FromID != "private" || handoff.ToID != "global" || start.AgentConfigID != "global" {
		t.Fatalf("handoff=%+v start=%+v", handoff, start)
	}
}

func TestApprovalPinsMCPServerAndRevision(t *testing.T) {
	ctx := t.Context()
	runner, _, _, _ := newTaskTestRunner(t)
	state := pausedState(t)
	var sibling agents.OutputItem
	if err := json.Unmarshal([]byte(`{"type":"function_call","call_id":"call-2","name":"docs__search","arguments":"{}"}`), &sibling); err != nil {
		t.Fatal(err)
	}
	state.InterruptedResponse = &agents.ModelResponse{Output: []agents.OutputItem{state.Interruptions[0].Raw, sibling}}
	server := attachedMCP{name: "docs", id: store.NewID(), updatedAt: time.Now().UTC()}
	built := &BuildResult{
		AgentIDs:   map[*agents.Agent]string{state.CurrentAgent: "entry"},
		mcpByAgent: map[string][]attachedMCP{"entry": {server, {name: "unused", id: store.NewID()}}},
	}
	runID := store.NewID()
	res := &agents.RunResult{State: state, Interruptions: state.Interruptions}
	if err := runner.persistInterruption(res, runID, store.NewID(), "", store.NewID(), built, nil); err != nil {
		t.Fatal(err)
	}
	pending, err := runner.Deps.PendingApprovals.Get(ctx, runID)
	if err != nil {
		t.Fatal(err)
	}
	built.mcpByAgent["entry"] = []attachedMCP{server}
	if _, err := built.restoreApproval([]byte(pending.State), true); err != nil {
		t.Fatal("unrelated server edit invalidated the approval", err)
	}
	for _, replacement := range [][]attachedMCP{
		nil,
		{{name: server.name, id: store.NewID(), updatedAt: server.updatedAt}},
		{{name: server.name, id: server.id, updatedAt: server.updatedAt.Add(time.Second)}},
	} {
		built.mcpByAgent["entry"] = replacement
		if _, err := built.restoreApproval([]byte(pending.State), true); !errors.Is(err, ErrApprovalMCPConflict) {
			t.Fatalf("resumed with changed MCP server: %v", err)
		}
	}
}
