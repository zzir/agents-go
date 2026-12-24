package agents

import (
	"context"
	"strings"
	"testing"

	"github.com/openai/openai-go/v4/responses"

	"github.com/zzir/agents-go/agents/session"
)

func userMsg(text string) InputItem {
	return responses.ResponseInputItemParamOfMessage(text, responses.EasyInputMessageRoleUser)
}

func asstMsg(text string) InputItem {
	return responses.ResponseInputItemParamOfMessage(text, responses.EasyInputMessageRoleAssistant)
}

func TestNestHandoffHistory_FoldsToSingleMessage(t *testing.T) {
	hist := []InputItem{userMsg("what is my balance?"), asstMsg("let me check")}
	filter := NestHandoffHistory

	out := filter(HandoffInputData{InputHistory: hist}).InputHistory
	if len(out) != 1 {
		t.Fatalf("got %d items, want 1 folded message", len(out))
	}
	text := session.ItemText(out[0])
	for _, want := range []string{defaultHistoryStartMarker, defaultHistoryEndMarker, "what is my balance?", "let me check"} {
		if !strings.Contains(text, want) {
			t.Errorf("summary missing %q\n%s", want, text)
		}
	}
}

func TestNestHandoffHistory_FlattensPriorSummary(t *testing.T) {
	filter := NestHandoffHistory

	// First handoff folds the original two turns.
	hist := []InputItem{userMsg("hi"), asstMsg("hello")}
	folded := filter(HandoffInputData{InputHistory: hist}).InputHistory

	// Second handoff sees the prior summary plus two new turns.
	second := append(append([]InputItem{}, folded...), userMsg("next"), asstMsg("more"))

	// Flatten must expand the prior summary back to its 2 turns (total 4), not
	// keep it as one opaque summary item.
	flat := flattenNestedHistory(second)
	if len(flat) != 4 {
		t.Fatalf("flattened to %d items, want 4 (summary expanded)", len(flat))
	}
	if got := session.ItemText(flat[0]); got != "hi" {
		t.Errorf("flat[0] = %q, want hi", got)
	}

	// The re-folded summary contains all four turns and nests the markers only once.
	refolded := filter(HandoffInputData{InputHistory: second}).InputHistory
	if len(refolded) != 1 {
		t.Fatalf("re-folded to %d items, want 1", len(refolded))
	}
	text := session.ItemText(refolded[0])
	if n := strings.Count(text, defaultHistoryStartMarker); n != 1 {
		t.Errorf("start marker appears %d times, want 1 (no summary-of-summary)", n)
	}
	for _, want := range []string{"hi", "hello", "next", "more"} {
		if !strings.Contains(text, want) {
			t.Errorf("re-folded summary missing %q\n%s", want, text)
		}
	}
}

func TestNestHandoffHistory_OmitsReasoningIncludingEarlierTranscripts(t *testing.T) {
	const chat = `{"type":"reasoning","id":"agents_chat_a_0","summary":[],"content":[{"type":"reasoning_text","text":"private thought"}],"encrypted_content":"chat_completions:model"}`
	const legacy = `{"type":"reasoning","id":"rs_legacy","summary":[],"encrypted_content":"thinking_signature:private"}`
	const native = `{"type":"reasoning","id":"rs_native","summary":[],"encrypted_content":"opaque"}`
	prior := asstMsg(strings.Join([]string{
		historySummaryLeadIn, defaultHistoryStartMarker,
		"1. " + legacy, `2. {"role":"user","content":"earlier"}`, "3. " + native,
		defaultHistoryEndMarker,
	}, "\n"))
	thought, err := session.UnmarshalInputItem([]byte(chat))
	if err != nil {
		t.Fatal(err)
	}
	got := NestHandoffHistory(HandoffInputData{InputHistory: []InputItem{prior, thought, asstMsg("answer")}})
	text := session.ItemText(got.InputHistory[0])
	for _, private := range []string{"reasoning", "private", "opaque", "chat_completions:", "thinking_signature:"} {
		if strings.Contains(text, private) {
			t.Errorf("summary includes %q: %s", private, text)
		}
	}
	flat := flattenNestedHistory(got.InputHistory)
	if len(flat) != 2 || session.ItemText(flat[0]) != "earlier" || session.ItemText(flat[1]) != "answer" {
		t.Fatalf("visible transcript changed: %s", text)
	}
	empty := NestHandoffHistory(HandoffInputData{InputHistory: []InputItem{thought}})
	if !strings.Contains(session.ItemText(empty.InputHistory[0]), historyEmptyPlaceholder) {
		t.Fatal("reasoning alone should produce the empty history placeholder")
	}
}

func TestNestHandoffHistory_EmptyHistory(t *testing.T) {
	filter := NestHandoffHistory
	out := filter(HandoffInputData{InputHistory: nil}).InputHistory
	if len(out) != 1 {
		t.Fatalf("got %d items, want 1", len(out))
	}
	if !strings.Contains(session.ItemText(out[0]), "no previous turns recorded") {
		t.Errorf("empty-history summary missing placeholder:\n%s", session.ItemText(out[0]))
	}
}

// Handoff OnHandoff callback fires and InputFilter trims the next agent's input.
func TestHandoff_OnHandoffAndInputFilter(t *testing.T) {
	var callbackFired bool

	target := &Agent{Name: "target"}
	target.ModelImpl = &fakeModel{responses: []*ModelResponse{modelResp(messageOutput(t, "target done"))}}

	h := HandoffTo(target)
	h.OnHandoff = func(ctx context.Context, rc *RunContext, argsJSON string) error {
		callbackFired = true
		return nil
	}
	h.InputFilter = func(_ HandoffInputData) HandoffInputData {
		// Drop everything, give the target a single fresh message.
		return HandoffInputData{InputHistory: InputItemsFromText("fresh start")}
	}

	src := &Agent{
		Name:      "src",
		ModelImpl: &fakeModel{responses: []*ModelResponse{modelResp(functionCallOutput(t, "transfer_to_target", "c1", `{}`))}},
		Handoffs:  []Handoff{h},
	}

	targetModel := target.ModelImpl.(*fakeModel)
	res, err := RunSync(context.Background(), src, "original long conversation", RunOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !callbackFired {
		t.Error("OnHandoff callback did not fire")
	}
	if res.LastAgent != target {
		t.Errorf("last agent = %v, want target", res.LastAgent.Name)
	}
	// The target agent should have seen the filtered (single-item) input.
	if len(targetModel.lastReq.Input) != 1 {
		t.Errorf("target input not filtered: %d items, want 1", len(targetModel.lastReq.Input))
	}
}
