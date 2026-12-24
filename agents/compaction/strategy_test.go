package compaction

import (
	"context"
	"strings"
	"testing"

	"github.com/zzir/agents-go/agents/session"
)

func projected(t *testing.T, idx *Index) string {
	t.Helper()
	items, err := session.ProjectEntries(idx.IncludedEntries(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	for _, item := range items {
		raw, err := session.MarshalInputItem(item)
		if err != nil {
			t.Fatal(err)
		}
		b.Write(raw)
		b.WriteByte('\n')
	}
	return b.String()
}

func conversation(t *testing.T) []session.Entry {
	t.Helper()
	return withIDs([]session.Entry{
		item(t, `{"role":"system","content":"be brief"}`),
		user(t, "read the config"),
		call(t, "c1", "read_file"),
		output(t, "c1", strings.Repeat("config line; ", 200)),
		assistant(t, "the config sets X"),
		user(t, "now run the tests"),
		call(t, "c2", "bash"),
		output(t, "c2", strings.Repeat("test output; ", 200)),
		assistant(t, "tests pass"),
	})
}

// The cheapest compaction there is: old tool output goes, everything anyone
// actually said stays. In a coding conversation that is where nearly all the
// context lives.
func TestToolResultStrategy_FoldsOutputNotConversation(t *testing.T) {
	idx := NewIndex(conversation(t))
	before := idx.ContextTokens()

	s := &ToolResultStrategy{Trigger: Always(), MinimumPreservedGroups: 2}
	changed, err := s.Compact(context.Background(), idx)
	if err != nil {
		t.Fatal(err)
	}
	if !changed {
		t.Fatal("nothing was folded")
	}
	if after := idx.ContextTokens(); after >= before {
		t.Errorf("context did not shrink: %d -> %d", before, after)
	}

	got := projected(t, idx)
	// Everything said survives.
	for _, said := range []string{"be brief", "read the config", "the config sets X", "now run the tests", "tests pass"} {
		if !strings.Contains(got, said) {
			t.Errorf("folding removed something that was said: %q\n%s", said, got)
		}
	}
	// The bulk output does not.
	if strings.Contains(got, strings.Repeat("config line; ", 20)) {
		t.Error("the folded tool output is still in context")
	}
	// But the fact that the tool ran does.
	if !strings.Contains(got, "read_file") {
		t.Errorf("folding lost the tool name; the model no longer knows it read the file:\n%s", got)
	}
}

// The most recent tool results are the ones the model is still working with.
func TestToolResultStrategy_PreservesTheRecentGroups(t *testing.T) {
	idx := NewIndex(conversation(t))
	s := &ToolResultStrategy{Trigger: Always(), MinimumPreservedGroups: 4}
	if _, err := s.Compact(context.Background(), idx); err != nil {
		t.Fatal(err)
	}
	if got := projected(t, idx); !strings.Contains(got, "test output;") {
		t.Error("the most recent tool output was folded despite the preserve window")
	}
}

// Excluding is a view, not a deletion — the entries are still there to audit,
// re-run against, or fork from.
func TestStrategies_ExcludeWithoutDeleting(t *testing.T) {
	entries := conversation(t)
	idx := NewIndex(entries)
	s := &TruncationStrategy{Trigger: Always(), MinimumPreservedGroups: 1}
	if _, err := s.Compact(context.Background(), idx); err != nil {
		t.Fatal(err)
	}

	var excluded int
	total := 0
	for _, g := range idx.Groups {
		total += len(g.Entries)
		if g.Excluded {
			excluded++
			if len(g.Entries) == 0 {
				t.Error("an excluded group lost its entries")
			}
			if g.ExcludeReason == "" {
				t.Error("an excluded group does not say why")
			}
		}
	}
	if excluded == 0 {
		t.Fatal("nothing was excluded")
	}
	if total != len(entries) {
		t.Errorf("index holds %d entries, started with %d — exclusion deleted some", total, len(entries))
	}
}

// Instructions apply to the whole conversation, not to the turn that carried
// them, so age is the wrong reason to drop them.
func TestTruncationStrategy_KeepsSystemContent(t *testing.T) {
	idx := NewIndex(conversation(t))
	s := &TruncationStrategy{Trigger: Always(), MinimumPreservedGroups: 1}
	if _, err := s.Compact(context.Background(), idx); err != nil {
		t.Fatal(err)
	}
	if got := projected(t, idx); !strings.Contains(got, "be brief") {
		t.Errorf("truncation dropped the system instructions:\n%s", got)
	}
}

// The opt-out: a caller whose instructions are re-sent every run (the agent's
// own Instructions are, for one) does not need the stored copy kept alive.
func TestTruncationStrategy_DropSystemOptsOut(t *testing.T) {
	idx := NewIndex(conversation(t))
	s := &TruncationStrategy{Trigger: Always(), MinimumPreservedGroups: 1, DropSystem: true}
	if _, err := s.Compact(context.Background(), idx); err != nil {
		t.Fatal(err)
	}
	if got := projected(t, idx); strings.Contains(got, "be brief") {
		t.Errorf("DropSystem did not drop the system instructions:\n%s", got)
	}
}

// Order is the design: fold tool output before dropping content, because the
// first is free and the second is not.
func TestPipeline_TriesTheCheapThingFirst(t *testing.T) {
	idx := NewIndex(conversation(t))
	tokens := idx.ContextTokens()

	// A budget that the tool folding alone can satisfy.
	p := &PipelineStrategy{Strategies: []Strategy{
		&ToolResultStrategy{Trigger: TokensExceed(tokens / 2), Target: func(idx *Index) bool { return idx.ContextTokens() < tokens/3 }, MinimumPreservedGroups: 2},
		&TruncationStrategy{Trigger: TokensExceed(tokens), MinimumPreservedGroups: 2},
	}}
	if _, err := p.Compact(context.Background(), idx); err != nil {
		t.Fatal(err)
	}

	for _, g := range idx.Groups {
		if g.ExcludeReason == "truncation" {
			t.Error("truncation ran even though folding was enough")
		}
	}
	if got := projected(t, idx); !strings.Contains(got, "the config sets X") {
		t.Error("conversation content was dropped when folding would have sufficed")
	}
}

// A trigger that never fires does nothing, and a nil one is not "always".
func TestTriggers(t *testing.T) {
	idx := NewIndex(conversation(t))
	cases := map[string]struct {
		trigger Trigger
		want    bool
	}{
		"always":       {Always(), true},
		"never":        {Never(), false},
		"tokens above": {TokensExceed(0), true},
		"tokens below": {TokensExceed(1 << 30), false},
		"any":          {Any(Never(), Always()), true},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if got := tc.trigger(idx); got != tc.want {
				t.Errorf("trigger = %v, want %v", got, tc.want)
			}
		})
	}
	if fires(nil, idx) {
		t.Error("a nil trigger must not fire")
	}
}

// A strategy whose trigger does not fire leaves the index alone.
func TestStrategies_RespectTheirTrigger(t *testing.T) {
	for name, s := range map[string]Strategy{
		"tool_result": &ToolResultStrategy{Trigger: Never()},
		"truncation":  &TruncationStrategy{Trigger: Never()},
	} {
		t.Run(name, func(t *testing.T) {
			idx := NewIndex(conversation(t))
			before := idx.ContextTokens()
			changed, err := s.Compact(context.Background(), idx)
			if err != nil {
				t.Fatal(err)
			}
			if changed {
				t.Error("a strategy ran despite its trigger not firing")
			}
			if idx.ContextTokens() != before {
				t.Error("the index changed anyway")
			}
		})
	}
}

func TestToolResultStrategy_ChatTurnRetainsAssistantProse(t *testing.T) {
	entries := withIDs([]session.Entry{
		user(t, "read the file"),
		item(t, `{"type":"function_call","id":"agents_chat_turn_0","call_id":"a","name":"read","arguments":"{}"}`),
		item(t, `{"type":"reasoning","id":"agents_chat_turn_1","summary":[],"content":[{"type":"reasoning_text","text":"private thought"}],"encrypted_content":"chat_completions:model"}`),
		item(t, `{"type":"message","role":"assistant","id":"agents_chat_turn_2","content":[{"type":"output_text","text":"Reading a local copy."}]}`),
		output(t, "a", strings.Repeat("file contents ", 100)),
		assistant(t, "done"),
		user(t, "next"),
	})
	c := New(&ToolResultStrategy{Trigger: Always()})
	folded, err := c.Compact(t.Context(), entries)
	if err != nil {
		t.Fatal(err)
	}
	if len(folded) != 5 || !folded[1].Equal(entries[3]) {
		t.Fatalf("expected the original assistant message before the tool summary, got %s", projected(t, c.Index()))
	}
	checkpoint, ok, err := c.Checkpoint(entries)
	if err != nil || !ok {
		t.Fatalf("checkpoint missing: %v", err)
	}
	if strings.Contains(string(checkpoint.Payload), "Reading a local copy.") {
		t.Error("checkpoint duplicated a retained assistant message")
	}
	for _, idx := range []*Index{c.Index(), NewIndex(append(entries, checkpoint))} {
		got := projected(t, idx)
		if strings.Count(got, "Reading a local copy.") != 1 || !strings.Contains(got, "read:") {
			t.Errorf("expected assistant prose and tool summary: %s", got)
		}
		for _, private := range []string{"reasoning", "private thought", "chat_completions:", "function_call", strings.Repeat("file contents ", 20)} {
			if strings.Contains(got, private) {
				t.Errorf("fold retained %q: %s", private, got)
			}
		}
	}
}
