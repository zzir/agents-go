package agents

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
)

// TestRunState_RoundTripCarriesPendingInputAndCursor pins the rule that the
// serialized surface covers every field a resume consumes: pending injected
// input and the server cursor survive a cross-process resume.
func TestRunState_RoundTripCarriesPendingInputAndCursor(t *testing.T) {
	var ran bool
	agent := approvalAgentAndModel(t, &ran)
	res, err := RunSync(context.Background(), agent, "delete it", RunOptions{})
	if err != nil {
		t.Fatal(err)
	}
	state := res.State
	if state == nil {
		t.Fatal("expected a paused state")
	}
	state.PendingInput = PendingInput{
		Steer:    InputItemsFromText("steer this way"),
		NextTurn: InputItemsFromText("then this"),
		FollowUp: InputItemsFromText("and follow up"),
	}
	state.cursor = serverCursor{ResponseID: "resp_42", ItemCount: 3, ConversationActive: true}
	state.toolLoop = toolLoopState{Turns: 2, Seen: map[string]toolLoopRepeat{"k": {N: 1, Turn: 2}}, FailedTurns: 1, NoticedAt: 2}
	state.overflowRetries = 2

	data, err := state.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	restored, err := RunStateFromJSON(data, map[string]*Agent{"a": agent})
	if err != nil {
		t.Fatal(err)
	}
	// Pin the wire shape of the carried counters and cursor.
	for _, want := range []string{
		`"server_cursor":{"response_id":"resp_42","item_count":3,"conversation_active":true}`,
		`"tool_loop":{"turns":2,"seen":{"k":{"N":1,"Turn":2}},"failed_turns":1,"noticed_at":2}`,
		`"overflow_retries":2`,
	} {
		if !strings.Contains(string(data), want) {
			t.Errorf("serialized state lacks %s\n%s", want, data)
		}
	}
	if restored.cursor != state.cursor {
		t.Errorf("cursor = %+v, want %+v", restored.cursor, state.cursor)
	}
	if restored.overflowRetries != state.overflowRetries {
		t.Errorf("overflowRetries = %d, want %d", restored.overflowRetries, state.overflowRetries)
	}
	if got := restored.toolLoop; got.Turns != 2 || got.Seen["k"] != (toolLoopRepeat{N: 1, Turn: 2}) || got.FailedTurns != 1 || got.NoticedAt != 2 {
		t.Errorf("toolLoop = %+v", got)
	}
	queues := []struct {
		name      string
		want, got []InputItem
	}{
		{"Steer", state.PendingInput.Steer, restored.PendingInput.Steer},
		{"NextTurn", state.PendingInput.NextTurn, restored.PendingInput.NextTurn},
		{"FollowUp", state.PendingInput.FollowUp, restored.PendingInput.FollowUp},
	}
	for _, q := range queues {
		want, _ := json.Marshal(q.want)
		got, _ := json.Marshal(q.got)
		if !bytes.Equal(want, got) {
			t.Errorf("PendingInput.%s = %s, want %s", q.name, got, want)
		}
	}
}

func TestRunStateFromJSON_OverflowRetries(t *testing.T) {
	registry := map[string]*Agent{"a": {Name: "a"}}
	bad := []byte(`{"schema_version":"` + RunStateSchemaVersion + `","current_agent":"a","overflow_retries":-1}`)
	_, err := RunStateFromJSON(bad, registry)
	if _, ok := errors.AsType[*UserError](err); !ok || !strings.Contains(err.Error(), "overflow_retries") {
		t.Fatalf("negative retry count: got %v, want a *UserError naming overflow_retries", err)
	}
}

// Approval id lists serialize sorted, so two otherwise identical runs produce
// identical bytes. Straight off the map they came out in iteration order, and a
// caller diffing persisted states saw churn that meant nothing.
func TestRunState_ApprovalIDsSerializeSorted(t *testing.T) {
	var ran bool
	agent := approvalAgentAndModel(t, &ran)
	res, err := RunSync(context.Background(), agent, "delete it", RunOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"c3", "c1", "c2"} {
		res.State.Approve(&ToolApprovalItem{ToolName: "delete_db", CallID: id}, false)
	}
	for _, id := range []string{"r2", "r1"} {
		res.State.Reject(&ToolApprovalItem{ToolName: "delete_db", CallID: id}, false, "no")
	}

	data, err := res.State.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	again, err := res.State.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(data, again) {
		t.Errorf("two marshals of one state differ:\n%s\n%s", data, again)
	}

	var decoded serialRunState
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatal(err)
	}
	entry := decoded.ApprovalEntries["delete_db"]
	if want := []string{"c1", "c2", "c3"}; !slices.Equal(entry.ApprovedIDs, want) {
		t.Errorf("ApprovedIDs = %v, want %v", entry.ApprovedIDs, want)
	}
	if want := []string{"r1", "r2"}; !slices.Equal(entry.RejectedIDs, want) {
		t.Errorf("RejectedIDs = %v, want %v", entry.RejectedIDs, want)
	}
}

func TestRunStateFromJSON_SchemaVersionAcceptance(t *testing.T) {
	t.Parallel()
	registry := map[string]*Agent{"a": {Name: "a"}}
	for _, version := range []string{RunStateSchemaVersion, "1.11", "1.4", "1.13", "2.0", "", "1.x", "1.012", RunStateSchemaVersion + ".0"} {
		want := version == RunStateSchemaVersion
		if RunStateVersionSupported(version) != want {
			t.Errorf("RunStateVersionSupported(%q) should be %v", version, want)
		}
		_, err := RunStateFromJSON(minimalStateJSON(version), registry)
		if want && err != nil {
			t.Fatalf("current schema: %v", err)
		}
		if _, ok := errors.AsType[*UserError](err); !want && !ok {
			t.Fatalf("schema %q: got %v, want *UserError", version, err)
		}
	}
}

func TestRunStateRejectsMismatchedChildSchema(t *testing.T) {
	data := []byte(`{"schema_version":"` + RunStateSchemaVersion + `","current_agent":"a",
		"nested_tool_states":{"call-1":{"schema_version":"1.11","current_agent":"a"}}}`)
	_, err := RunStateFromJSON(data, map[string]*Agent{"a": {Name: "a"}})
	if _, ok := errors.AsType[*UserError](err); !ok || !strings.Contains(err.Error(), "call-1") {
		t.Fatalf("mismatched child: got %v, want a version error naming the call", err)
	}
}

func TestRunStateFromJSON_OptionalFields(t *testing.T) {
	agent := &Agent{
		Name:      "a",
		ModelImpl: &fakeModel{responses: []*ModelResponse{modelResp(messageOutput(t, "carried on"))}},
	}
	st, err := RunStateFromJSON(minimalStateJSON(RunStateSchemaVersion), map[string]*Agent{"a": agent})
	if err != nil {
		t.Fatal(err)
	}
	if st.usagePending || st.overflowRetries != 0 || st.Extra != nil {
		t.Fatal("a minimal state must have no pending usage, retries or host data")
	}
	if !st.PendingInput.Empty() {
		t.Errorf("PendingInput = %+v, want empty", st.PendingInput)
	}
	if st.cursor != (serverCursor{}) {
		t.Errorf("cursor = %+v, want zero", st.cursor)
	}

	res, err := ResumeRunSync(context.Background(), st, RunOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if res.FinalOutput != "carried on" {
		t.Errorf("FinalOutput = %q, want %q", res.FinalOutput, "carried on")
	}
}

func minimalStateJSON(version string) []byte {
	return []byte(`{"schema_version":"` + version + `","current_agent":"a","current_turn":1,` +
		`"original_input":[],"generated_items":[],"model_responses":[],` +
		`"interrupted_response":null,"interruptions":[]}`)
}

// TestHITL_ResumeSendsDeltaWithRestoredCursor locks the server-cursor half of
// the same rule, end to end in previous_response_id mode. The pause happens
// mid-execution — a sibling tool completed before a nested agent-as-tool run
// paused for approval — so the pre-pause tool output sits past the cursor,
// still pending. After a cross-process resume the post-approval model call
// must chain to the paused response and send exactly the pending outputs; a
// re-derived cursor used to mark the sibling's output as already served, and
// the server never received it.
func TestHITL_ResumeSendsDeltaWithRestoredCursor(t *testing.T) {
	var autoRan, gatedRan bool
	auto := NewTool("auto_tool", "runs without approval",
		func(ctx context.Context, tc *ToolContext, args struct{}) (string, error) {
			autoRan = true
			return "auto done", nil
		})
	innerTool := NewTool("delete_db", "dangerous",
		func(ctx context.Context, tc *ToolContext, args struct{}) (string, error) {
			gatedRan = true
			return "deleted", nil
		})
	innerTool.NeedsApproval = true
	innerModel := &fakeModel{responses: []*ModelResponse{
		modelResp(functionCallOutput(t, "delete_db", "inner_call", `{}`)),
		modelResp(messageOutput(t, "inner finished")),
	}}
	inner := &Agent{Name: "specialist", Tools: []*Tool{innerTool}, ModelImpl: innerModel}

	outerModel := &fakeModel{responses: []*ModelResponse{
		{
			ResponseID: "resp_1",
			Output: []OutputItem{
				functionCallOutput(t, "auto_tool", "call_auto", `{}`),
				functionCallOutput(t, "specialist", "call_spec", `{"input":"go"}`),
			},
			Usage: &Usage{Requests: 1, TotalTokens: 1},
		},
		modelResp(messageOutput(t, "outer finished")),
	}}
	outer := &Agent{
		Name:      "triage",
		Tools:     []*Tool{auto, inner.AsTool(AgentToolConfig{Name: "specialist", Description: "delegate"})},
		ModelImpl: outerModel,
	}
	opts := RunOptions{Conversation: ConversationOptions{UsePreviousResponseID: true}}

	res, err := RunSync(context.Background(), outer, "run both", opts)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Interruptions) != 1 || !autoRan || gatedRan {
		t.Fatalf("pause shape wrong: interruptions=%d autoRan=%v gatedRan=%v",
			len(res.Interruptions), autoRan, gatedRan)
	}

	data, err := res.State.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	registry := map[string]*Agent{"triage": outer, "specialist": inner}
	state, err := RunStateFromJSON(data, registry)
	if err != nil {
		t.Fatal(err)
	}
	state.Approve(state.Interruptions[0], false)
	if _, err := ResumeRunSync(context.Background(), state, opts); err != nil {
		t.Fatal(err)
	}
	if !gatedRan {
		t.Fatal("approved nested tool did not run")
	}

	req := outerModel.lastReq
	if req.PreviousResponseID != "resp_1" {
		t.Errorf("PreviousResponseID = %q, want resp_1 (cursor lost across resume)", req.PreviousResponseID)
	}
	if len(req.Input) != 2 {
		t.Fatalf("delta has %d items, want 2 tool outputs (the pre-pause sibling output must not be skipped)", len(req.Input))
	}
	for i, it := range req.Input {
		raw, _ := json.Marshal(it)
		if !strings.Contains(string(raw), "function_call_output") {
			t.Errorf("delta[%d] = %s, want a function_call_output", i, raw)
		}
	}
}

// A registry that resolves the current agent but misses an agent named on an
// item or interruption must fail loudly, naming what it missed — otherwise a
// cross-process resume drops that attribution to nil in silence.
func TestRunStateFromJSON_NamesMissingItemAgents(t *testing.T) {
	var ran bool
	agent := approvalAgentAndModel(t, &ran) // Name "a"
	res, err := RunSync(context.Background(), agent, "go", RunOptions{})
	if err != nil {
		t.Fatal(err)
	}
	data, err := res.State.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}

	// Retarget the interruption at an agent the registry will not carry.
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(data, &obj); err != nil {
		t.Fatal(err)
	}
	var interruptions []map[string]json.RawMessage
	if err := json.Unmarshal(obj["interruptions"], &interruptions); err != nil {
		t.Fatal(err)
	}
	if len(interruptions) == 0 {
		t.Fatal("expected an interruption to retarget")
	}
	interruptions[0]["agent"], _ = json.Marshal("ghost-agent")
	obj["interruptions"], _ = json.Marshal(interruptions)
	patched, _ := json.Marshal(obj)

	// The current agent ("a") resolves; only the interruption's agent is missing.
	_, err = RunStateFromJSON(patched, map[string]*Agent{"a": agent})
	if err == nil {
		t.Fatal("expected an error naming the missing item agent")
	}
	if !strings.Contains(err.Error(), "ghost-agent") {
		t.Fatalf("error should name the missing agent, got: %v", err)
	}
	var ue *UserError
	if !errors.As(err, &ue) {
		t.Fatalf("want a UserError, got %T: %v", err, err)
	}
}

// Older pauses wrote both views even when no filter changed the item log.
func TestRunState_ReencodeOnlyDistinctLogs(t *testing.T) {
	item := serialItem{
		Type: string(ItemToolCallOutput), Agent: "a", NestedUsage: &Usage{TotalTokens: 42},
		Input: json.RawMessage(`{"type":"function_call_output","call_id":"c","output":"ok"}`),
	}
	for _, tc := range []struct {
		name     string
		tokens   int64
		wantFull bool
	}{
		{"duplicate", 42, false},
		{"different usage", 17, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			full := item
			full.NestedUsage = &Usage{TotalTokens: tc.tokens}
			data, err := json.Marshal(serialRunState{
				SchemaVersion: RunStateSchemaVersion, CurrentAgent: "a",
				GeneratedItems: []serialItem{item}, SessionItems: []serialItem{full},
				PersistedSessionItems: 1,
			})
			if err != nil {
				t.Fatal(err)
			}
			st, err := RunStateFromJSON(data, map[string]*Agent{"a": {Name: "a"}})
			if err != nil {
				t.Fatal(err)
			}
			if st.PersistedSessionItems != 1 || st.GeneratedItems[0].NestedUsage.TotalTokens != 42 || st.SessionItems[0].NestedUsage.TotalTokens != tc.tokens {
				t.Fatal("restore changed the persistence boundary or tool usage")
			}
			encoded, err := st.MarshalJSON()
			if err != nil {
				t.Fatal(err)
			}
			if got := bytes.Contains(encoded, []byte(`"session_items":`)); got != tc.wantFull {
				t.Fatalf("session_items present = %v, want %v", got, tc.wantFull)
			}
		})
	}
}
