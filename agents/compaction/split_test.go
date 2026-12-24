package compaction

import (
	"testing"

	"github.com/zzir/agents-go/agents/session"
)

// The whole reason SafeSplit exists: a count-based cut lands between a tool
// call and its output, which would make the summary request invalid and leave
// the kept history starting on an orphaned output.
func TestSafeSplit_NeverCutsAToolCallFromItsOutput(t *testing.T) {
	entries := withIDs([]session.Entry{
		user(t, "do it"),
		call(t, "c1", "run"),
		output(t, "c1", "done"),
		user(t, "thanks"),
	})

	// Asking to cut between the call and its output moves back to the boundary
	// before the pair.
	if got := SafeSplit(entries, 2); got != 1 {
		t.Errorf("SafeSplit(…, 2) = %d, want 1 (before the call/output pair)", got)
	}
	// A split that already sits on a boundary is left alone.
	if got := SafeSplit(entries, 3); got != 3 {
		t.Errorf("SafeSplit(…, 3) = %d, want 3", got)
	}
	if got := SafeSplit(entries, 1); got != 1 {
		t.Errorf("SafeSplit(…, 1) = %d, want 1", got)
	}
}

// Reasoning that led to a tool call belongs with it, and a split that would
// separate them moves back too — a pairing the old hand-written walker needed a
// second rule for.
func TestSafeSplit_KeepsReasoningWithItsCall(t *testing.T) {
	entries := withIDs([]session.Entry{
		user(t, "do it"),
		reasoning(t),
		call(t, "c1", "run"),
		output(t, "c1", "done"),
	})
	if got := SafeSplit(entries, 3); got != 1 {
		t.Errorf("SafeSplit(…, 3) = %d, want 1 (reasoning + call + output are one group)", got)
	}
}

func TestSafeSplit_Bounds(t *testing.T) {
	entries := withIDs([]session.Entry{user(t, "a"), user(t, "b")})
	if got := SafeSplit(entries, 0); got != 0 {
		t.Errorf("SafeSplit(…, 0) = %d, want 0", got)
	}
	if got := SafeSplit(nil, 3); got != 0 {
		t.Errorf("SafeSplit(nil, 3) = %d, want 0", got)
	}
	if got := SafeSplit(entries, 99); got != len(entries) {
		t.Errorf("SafeSplit(…, 99) = %d, want %d", got, len(entries))
	}
}

// Summarizing a summary produces a paraphrase of a paraphrase; a conversation
// that does it every pass decays.
func TestIsSummaryOnly(t *testing.T) {
	summary := item(t, `{"role":"system","content":`+quote(session.SummaryMarker+` earlier`)+`}`)

	if !IsSummaryOnly([]session.Entry{summary}) {
		t.Error("a lone summary was not recognized")
	}
	if IsSummaryOnly([]session.Entry{summary, user(t, "and then?")}) {
		t.Error("a summary followed by real conversation counted as summary-only")
	}
	if IsSummaryOnly(nil) {
		t.Error("an empty prefix counted as summary-only")
	}
	if IsSummaryOnly([]session.Entry{user(t, "hello")}) {
		t.Error("a plain user message counted as summary-only")
	}
}

func TestSafeSplit_ChatTurnsStayWhole(t *testing.T) {
	entries := withIDs([]session.Entry{
		user(t, "go"),
		item(t, `{"type":"reasoning","id":"agents_chat_tools_0","summary":[],"encrypted_content":"chat_completions:m1"}`),
		item(t, `{"type":"message","role":"assistant","id":"agents_chat_tools_1","content":[{"type":"output_text","text":"checking"}]}`),
		item(t, `{"type":"function_call","id":"agents_chat_tools_2","call_id":"a","name":"one","arguments":"{}"}`),
		item(t, `{"type":"function_call","id":"agents_chat_tools_3","call_id":"b","name":"two","arguments":"{}"}`),
		output(t, "a", "first"),
		output(t, "b", "second"),
		item(t, `{"type":"reasoning","id":"agents_chat_final_0","summary":[],"encrypted_content":"chat_completions:m1"}`),
		item(t, `{"type":"message","role":"assistant","id":"agents_chat_final_1","content":[{"type":"output_text","text":"done"}]}`),
	})
	idx := NewIndex(entries)
	if len(idx.Groups) != 3 || idx.Groups[1].Kind != GroupToolCall || idx.Groups[2].Kind != GroupAssistantText {
		t.Fatalf("groups = %v, want [user tool_call assistant]", kinds(idx))
	}
	for cut, want := range []int{0, 1, 1, 1, 1, 1, 1, 7, 7, 9} {
		if got := SafeSplit(entries, cut); got != want {
			t.Errorf("split at %d = %d, want %d", cut, got, want)
		}
	}
}

func TestIndexUpdate_ChatToolResultsArriveAfterAPause(t *testing.T) {
	entries := withIDs([]session.Entry{
		user(t, "go"),
		item(t, `{"type":"function_call","id":"agents_chat_tools_0","call_id":"a","name":"one","arguments":"{}"}`),
		item(t, `{"type":"message","role":"assistant","id":"agents_chat_tools_1","content":[{"type":"output_text","text":"checking"}]}`),
		item(t, `{"type":"reasoning","id":"agents_chat_tools_2","summary":[],"encrypted_content":"chat_completions:m1"}`),
		session.NewAnnotationEntry(session.ItemDisplay{Text: "paused"}, session.Source{}),
		output(t, "a", "first"),
		assistant(t, "done"),
	})
	idx := NewIndex(entries[:4])
	idx.Groups[0].Excluded = true
	idx.Update(entries[:5])
	idx.Update(entries)
	if len(idx.Groups) != 3 || idx.Groups[1].Kind != GroupToolCall || len(idx.Groups[1].Entries) != 5 {
		t.Fatalf("groups = %v, want user, complete tool turn, answer", kinds(idx))
	}
	if !idx.Groups[0].Excluded {
		t.Error("appending a result undid an earlier exclusion")
	}
}
