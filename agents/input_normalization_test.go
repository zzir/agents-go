package agents

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/openai/openai-go/v4/packages/param"
	"github.com/openai/openai-go/v4/responses"

	"github.com/zzir/agents-go/agents/session"
	"github.com/zzir/agents-go/internal/oaiitems"
)

func fnCall(callID string) InputItem {
	return responses.ResponseInputItemParamOfFunctionCall("{}", callID, "tool")
}

func fnOutput(callID, output string) InputItem {
	return oaiitems.FunctionCallOutput(callID, responses.ResponseInputItemFunctionCallOutputOutputUnionParam{OfString: param.NewOpt(output)})
}

func reasoningItem(id string) InputItem {
	return responses.ResponseInputItemParamOfReasoning(id, nil)
}

// callIDsOf returns the call ids of every function_call item, in order.
func callIDsOf(items []InputItem) []string {
	var out []string
	for _, it := range items {
		if it.OfFunctionCall != nil {
			out = append(out, it.OfFunctionCall.CallID)
		}
	}
	return out
}

func TestNormalizeStoredInput_DropsOrphanCall(t *testing.T) {
	items := []InputItem{
		userMsg("hi"),
		fnCall("c1"),
		fnOutput("c1", "done"), // c1 is paired — keep
		fnCall("c2"),
		// c2 has no output — orphan, drop
		userMsg("bye"),
	}
	got := normalizeStoredInput(items)
	ids := callIDsOf(got)
	if len(ids) != 1 || ids[0] != "c1" {
		t.Errorf("kept call ids = %v, want [c1] (orphan c2 dropped)", ids)
	}
	if len(got) != 4 {
		t.Errorf("len = %d, want 4 (two messages + c1 call + its output)", len(got))
	}
}

func TestNormalizeStoredInput_DropsReasoningBeforeOrphan(t *testing.T) {
	items := []InputItem{
		reasoningItem("paired1"), reasoningItem("paired2"),
		fnCall("paired"), fnOutput("paired", "done"),
		reasoningItem("message"), userMsg("hi"),
		reasoningItem("drop1"), reasoningItem("drop2"), fnCall("orphan"),
		reasoningItem("no_id"), fnCall(""),
		reasoningItem("tail1"), reasoningItem("tail2"),
	}
	got := normalizeStoredInput(items)
	var reasoningIDs []string
	for _, it := range got {
		if it.OfReasoning != nil {
			reasoningIDs = append(reasoningIDs, it.OfReasoning.ID)
		}
	}
	want := []string{"paired1", "paired2", "message", "no_id"}
	if !slices.Equal(reasoningIDs, want) {
		t.Errorf("reasoning ids = %v, want %v", reasoningIDs, want)
	}
	if ids := callIDsOf(got); !slices.Equal(ids, []string{"paired", ""}) {
		t.Errorf("call ids = %q, want the paired call and the call without an ID", ids)
	}
}

func TestNormalizeStoredInput_DropsTrailingReasoning(t *testing.T) {
	if got := normalizeStoredInput([]InputItem{reasoningItem("rs")}); len(got) != 0 {
		t.Fatal("kept a standalone reasoning item")
	}
	got := normalizeStoredInput([]InputItem{userMsg("hi"), reasoningItem("rs1"), reasoningItem("rs2")})
	if len(got) != 1 || got[0].OfReasoning != nil {
		t.Fatal("expected only the message before the trailing reasoning chain")
	}
}

func TestNormalizeStoredInput_DedupesPreferringLatest(t *testing.T) {
	// The same completed call appears twice (session history + a re-sent copy).
	items := []InputItem{
		fnCall("c1"),
		fnOutput("c1", "first"),
		fnCall("c1"),             // duplicate call_id
		fnOutput("c1", "second"), // duplicate call_id — latest output wins
	}
	got := normalizeStoredInput(items)
	if ids := callIDsOf(got); len(ids) != 1 {
		t.Errorf("call ids = %v, want one c1 after dedupe", ids)
	}
	// The surviving output is the latest one.
	var lastOutput string
	for _, it := range got {
		if it.OfFunctionCallOutput != nil {
			lastOutput = it.OfFunctionCallOutput.Output.OfString.Value
		}
	}
	if lastOutput != "second" {
		t.Errorf("surviving output = %q, want %q (latest wins)", lastOutput, "second")
	}
}

func TestNormalizeStoredInput_KeepsCleanHistory(t *testing.T) {
	items := []InputItem{
		userMsg("hi"),
		fnCall("c1"),
		fnOutput("c1", "done"),
		asstMsg("all set"),
	}
	got := normalizeStoredInput(items)
	if len(got) != len(items) {
		t.Errorf("clean history was modified: len %d → %d", len(items), len(got))
	}
}

func TestNormalizeStoredInput_KeepsDuplicateMessages(t *testing.T) {
	// Messages carry no stable id in easy form, so identical messages must not
	// collapse.
	items := []InputItem{userMsg("hi"), userMsg("hi")}
	if got := normalizeStoredInput(items); len(got) != 2 {
		t.Errorf("duplicate messages collapsed: len = %d, want 2", len(got))
	}
}

// End-to-end: a session holding a dangling function_call (what any client
// persists at an interruption) must not reach the model as an orphan.
func TestRun_SessionOrphanCallScrubbed(t *testing.T) {
	sess := session.NewInMemorySession()
	if err := sess.AppendItems(context.Background(), []InputItem{
		userMsg("earlier question"),
		fnCall("dangling"), // no output — a turn that paused here
	}, Source{}); err != nil {
		t.Fatal(err)
	}
	model := &fakeModel{responses: []*ModelResponse{modelResp(messageOutput(t, "answer"))}}
	agent := &Agent{Name: "a", ModelImpl: model}

	if _, err := RunSync(context.Background(), agent, "new question", RunOptions{Conversation: ConversationOptions{Session: sess}}); err != nil {
		t.Fatal(err)
	}
	// The model must not have received the dangling call.
	if ids := callIDsOf(model.lastReq.Input); len(ids) != 0 {
		t.Errorf("model saw orphan call ids %v, want none", ids)
	}
}

func TestNormalizeStoredInput_StripsMessageLogprobs(t *testing.T) {
	raw := `{"type":"message","id":"msg_1","status":"completed","role":"assistant",` +
		`"content":[{"type":"output_text","text":"hi","annotations":[],"logprobs":[]}]}`
	msg, err := session.UnmarshalInputItem([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	in := []InputItem{userMsg("hello"), msg}
	out := normalizeStoredInput(in)
	if len(out) != 2 {
		t.Fatalf("len = %d", len(out))
	}
	b, _ := json.Marshal(out[1])
	if strings.Contains(string(b), "logprobs") || !strings.Contains(string(b), `"text":"hi"`) {
		t.Fatalf("stored message not scrubbed: %s", b)
	}
	if b2, _ := json.Marshal(in[1]); !strings.Contains(string(b2), "logprobs") {
		t.Fatal("caller's slice was mutated")
	}
}
