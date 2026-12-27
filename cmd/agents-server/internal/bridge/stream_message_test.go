package bridge

import (
	"encoding/json"
	"testing"

	"github.com/openai/openai-go/v4/responses"

	"github.com/zzir/agents-go/agents"
	"github.com/zzir/agents-go/cmd/agents-server/internal/protocol"
)

func messageItem(t *testing.T, contentJSON string) *agents.RunItem {
	t.Helper()
	var item responses.ResponseOutputItemUnion
	raw := `{"type":"message","id":"msg_1","status":"completed","role":"assistant","content":` + contentJSON + `}`
	if err := json.Unmarshal([]byte(raw), &item); err != nil {
		t.Fatal(err)
	}
	return agents.NewModelItem(agents.ItemMessage, nil, item)
}

func toolCallItem(t *testing.T, name, callID string) *agents.RunItem {
	t.Helper()
	var item responses.ResponseOutputItemUnion
	raw := `{"type":"function_call","id":"fc_1","call_id":"` + callID + `","name":"` + name + `","arguments":"{}","status":"completed"}`
	if err := json.Unmarshal([]byte(raw), &item); err != nil {
		t.Fatal(err)
	}
	return agents.NewModelItem(agents.ItemToolCall, nil, item)
}

// A handoff surfaces as a tool-call item (wrapping the transfer_to_X call,
// marked IsHandoff) ahead of the handoff call itself. It gets no output, so
// the bridge must suppress it — otherwise the UI shows a tool card that never
// completes.
func TestHandleStreamEvent_HandoffToolCalledSuppressed(t *testing.T) {
	wrapper := toolCallItem(t, "transfer_to_billing", "h1")
	wrapper.IsHandoff = true
	ev := &agents.RunItemStreamEvent{Item: wrapper}

	// The handoff wrapper: suppressed, no run.tool_call.
	called := false
	(&Runner{}).handleStreamEvent(ev, "run_1", func(string, any) { called = true }, nil)
	if called {
		t.Error("the tool call wrapping a handoff should be suppressed (no run.tool_call)")
	}

	// A real tool of the same shape still emits run.tool_call.
	gotType := ""
	(&Runner{}).handleStreamEvent(
		&agents.RunItemStreamEvent{Item: toolCallItem(t, "get_weather", "c1")},
		"run_1", func(typ string, _ any) { gotType = typ }, nil)
	if gotType != "run.tool_call" {
		t.Errorf("regular tool event type = %q, want run.tool_call", gotType)
	}
}

// handleStreamEvent must bridge a completed message item into a run.message
// event carrying the turn's full text: interim messages between tool calls
// have no other authoritative live signal — run.step deltas may be absent on
// some backends, and a resumed segment has none for its earlier turns.
func TestHandleStreamEvent_MessageOutputCreated(t *testing.T) {
	ev := &agents.RunItemStreamEvent{
		Item: messageItem(t, `[{"type":"output_text","text":"writing the file","annotations":[]}]`),
	}

	var gotType string
	var gotPayload any
	(&Runner{}).handleStreamEvent(ev, "run_1", func(typ string, payload any) {
		gotType = typ
		gotPayload = payload
	}, nil)

	if gotType != "run.message" {
		t.Fatalf("event type = %q, want run.message", gotType)
	}
	msg, ok := gotPayload.(protocol.RunMessage)
	if !ok {
		t.Fatalf("payload type = %T, want protocol.RunMessage", gotPayload)
	}
	if msg.RunID != "run_1" || msg.Text != "writing the file" {
		t.Errorf("payload = %+v, want run_1 / %q", msg, "writing the file")
	}
}

// A message with no text (e.g. refusal-only content) must not produce an
// empty chat bubble.
func TestHandleStreamEvent_EmptyMessageSkipped(t *testing.T) {
	ev := &agents.RunItemStreamEvent{
		Item: messageItem(t, `[]`),
	}

	called := false
	(&Runner{}).handleStreamEvent(ev, "run_1", func(string, any) { called = true }, nil)
	if called {
		t.Error("expected no event for an empty message")
	}
}

// Input injected into a live run is a user entry: it goes out as run.injected
// with its text, and never as run.message, which would render the user's own
// words as assistant output.
func TestHandleStreamEvent_InjectedInputIsItsOwnEvent(t *testing.T) {
	in := agents.InputItemsFromText("also check the logs")[0]
	ev := &agents.RunItemStreamEvent{
		Item: &agents.RunItem{Kind: agents.ItemInjectedInput, RawInput: &in},
	}

	var gotType string
	var got protocol.RunInjected
	runner := &Runner{hub: NewRunHub(t.Context())}
	runner.handleStreamEvent(ev, "run_1", func(typ string, payload any) {
		gotType = typ
		got, _ = payload.(protocol.RunInjected)
	}, nil)
	if gotType != protocol.EventRunInjected || got.RunID != "run_1" || got.Input != "also check the logs" {
		t.Errorf("injected input emitted %q %+v, want run.injected carrying the text", gotType, got)
	}
}

func reasoningItem(t *testing.T, bodyJSON string) *agents.RunItem {
	t.Helper()
	var item responses.ResponseOutputItemUnion
	raw := `{"type":"reasoning","id":"rs_1",` + bodyJSON + `}`
	if err := json.Unmarshal([]byte(raw), &item); err != nil {
		t.Fatal(err)
	}
	return agents.NewModelItem(agents.ItemReasoning, nil, item)
}

// handleStreamEvent must bridge a completed reasoning item into run.reasoning_item
// with the turn's full thinking text — for backends that use the standard
// summary array and for those that put raw reasoning in content parts.
func TestHandleStreamEvent_ReasoningItemCreated(t *testing.T) {
	cases := []struct {
		name string
		body string
		want string
	}{
		{"summary", `"summary":[{"type":"summary_text","text":"think hard"}]`, "think hard"},
		{"content fallback", `"summary":[],"content":[{"type":"reasoning_text","text":"raw thoughts"}]`, "raw thoughts"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ev := &agents.RunItemStreamEvent{
				Item: reasoningItem(t, tc.body),
			}
			var gotType string
			var gotPayload any
			(&Runner{}).handleStreamEvent(ev, "run_1", func(typ string, payload any) {
				gotType = typ
				gotPayload = payload
			}, nil)
			if gotType != "run.reasoning_item" {
				t.Fatalf("event type = %q, want run.reasoning_item", gotType)
			}
			ri, ok := gotPayload.(protocol.RunReasoningItem)
			if !ok {
				t.Fatalf("payload type = %T, want protocol.RunReasoningItem", gotPayload)
			}
			if ri.RunID != "run_1" || ri.Text != tc.want {
				t.Errorf("payload = %+v, want run_1 / %q", ri, tc.want)
			}
		})
	}
}

// Encrypted-only reasoning (no summary, no content text) must not emit an
// empty thinking block.
func TestHandleStreamEvent_EmptyReasoningSkipped(t *testing.T) {
	ev := &agents.RunItemStreamEvent{
		Item: reasoningItem(t, `"summary":[]`),
	}

	called := false
	(&Runner{}).handleStreamEvent(ev, "run_1", func(string, any) { called = true }, nil)
	if called {
		t.Error("expected no event for empty reasoning")
	}
}

func TestMCPToolProgressUsesCallID(t *testing.T) {
	ev := &agents.ToolProgressEvent{CallID: "call-2", ToolName: "docs__index", Result: agents.TextResult("2/5  Indexing\n")}
	var got protocol.RunToolProgress
	(&Runner{}).handleStreamEvent(ev, "run-1", func(kind string, payload any) {
		if kind != protocol.EventRunToolProgress {
			t.Fatalf("unexpected progress event %s", kind)
		}
		got = payload.(protocol.RunToolProgress)
	}, nil)
	if got.RunID != "run-1" || got.CallID != ev.CallID || got.ToolName != ev.ToolName || got.Delta != ev.Result.Text() {
		t.Fatalf("wrong progress event: %+v", got)
	}
}
