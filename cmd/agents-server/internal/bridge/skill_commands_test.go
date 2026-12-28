package bridge

import (
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zzir/agents-go/agents"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

func TestSkillCommandsUseAgentSelectionAndScope(t *testing.T) {
	ctx := t.Context()
	r, _, _, _ := newTaskTestRunner(t)
	st := r.Deps.Skills
	add := func(name, repo, owner, scope, body string) *store.Skill {
		row := &store.Skill{Name: name, Description: body + " description", Content: body, Scope: scope, OwnerID: owner, SourceRepo: repo}
		if err := st.Create(ctx, row); err != nil {
			t.Fatal(err)
		}
		return row
	}
	owner := store.LocalUserID
	global := add("review", "", owner, store.ScopeGlobal, "published")
	private := add("review", "", owner, store.ScopePrivate, "mine")
	add("review", "https://github.com/acme/lib", owner, store.ScopePrivate, "import")
	add("workflow", "", owner, store.ScopePrivate, "reserved")
	add("pdf", "https://github.com/acme/doc", owner, store.ScopePrivate, "documents")
	list, err := SkillCommands(ctx, st, nil, owner)
	if err != nil {
		t.Fatal(err)
	}
	commands := make(map[string]SkillCommand)
	for _, item := range list {
		commands[item.Command] = item
	}
	if len(list) != 4 || commands["/review"].ID != private.ID || commands["/acme/lib:review"].Name != "acme/lib:review" || commands["/skill workflow"].Name != "workflow" || commands["/pdf"].Name != "acme/doc:pdf" {
		t.Fatalf("unexpected skills: %+v", list)
	}
	for _, ids := range [][]string{{}, {store.NewID()}} {
		if got, err := SkillCommands(ctx, st, ids, owner); err != nil || len(got) != 0 {
			t.Fatalf("restricted: %v %v", got, err)
		}
	}
	b := &BuildResult{Agent: &agents.Agent{Name: "a"}, Config: store.AgentConfig{Skills: store.StringList{global.ID}}}
	b.attachSkills(ctx, st, owner)
	if got := invokeText(t, toolNamed(t, b.Agent.Tools, "read_skill"), `{"name":"review"}`); got != global.Content {
		t.Fatalf("selected global document was replaced: %q", got)
	}
	before := b.Profile.SkillsIndexChars
	for _, text := range []string{"look at /review", "/reviewer", "/pdf", "/tmp/file", "/review/file"} {
		b.selectSkill(text)
		if b.Profile.SkillsIndexChars != before || b.Agent.ModelSettings != nil {
			t.Fatalf("%q selected a skill", text)
		}
	}
	b.selectSkill("/review inspect")
	if b.Profile.SkillsIndexChars <= before || b.Agent.ModelSettings == nil || b.Agent.ModelSettings.ToolChoice != "read_skill" {
		t.Fatal("missing explicit read")
	}
	b.Agent.ModelSettings.ToolChoice = agents.ToolChoiceNone
	b.selectSkill("/review inspect")
	if b.Agent.ModelSettings.ToolChoice != agents.ToolChoiceNone {
		t.Fatal("explicit tool choice changed")
	}
}

func TestSkillCommandRequestsReaderOnce(t *testing.T) {
	for _, mode := range []string{store.ApprovalModeNever, store.ApprovalModeAlways} {
		t.Run(mode, func(t *testing.T) { checkSkillRead(t, mode) })
	}
}

func checkSkillRead(t *testing.T, mode string) {
	t.Helper()
	ctx := t.Context()
	var calls atomic.Int32
	r, s, a := systemFixture(t, func(_ int, body []byte) []any {
		var wire struct {
			Choice *struct {
				Name string `json:"name"`
			} `json:"tool_choice"`
		}
		if err := json.Unmarshal(body, &wire); err != nil {
			t.Error(err)
		}
		input := string(body)
		if calls.Add(1) == 1 {
			if !strings.Contains(input, "The user chose the skill") || wire.Choice == nil || wire.Choice.Name != "read_skill" {
				t.Errorf("first request: %s", body)
			}
			return callOutput("read", "read_skill", `{"name":"format"}`)
		}
		if !strings.Contains(input, "unique instructions") || wire.Choice != nil {
			t.Errorf("second request: %s", body)
		}
		return sayOutput("ok")
	})
	if mode == store.ApprovalModeAlways {
		// A new turn in an upgraded session follows the current approval policy.
		markLegacyPlanning(t, r, s)
	}
	a.Approval.Mode = mode
	if err := r.Deps.AgentConfigs.Update(ctx, a.ID, a, nil); err != nil {
		t.Fatal(err)
	}
	if err := r.Deps.Sessions.UpdateFields(ctx, s.ID, new("Existing chat"), nil); err != nil {
		t.Fatal(err)
	}
	if err := r.Deps.Skills.Create(ctx, &store.Skill{Name: "format", Description: "formatting", Content: "unique instructions", OwnerID: a.OwnerID, Scope: store.ScopePrivate}); err != nil {
		t.Fatal(err)
	}
	done := make(chan *RunOutcome, 1)
	if _, err := r.StartRun(s.ID, a.ID, "", RunInput{Text: "/format this", Direct: true}, func(o *RunOutcome) { done <- o }); err != nil {
		t.Fatal(err)
	}
	wait := func() *RunOutcome {
		select {
		case out := <-done:
			return out
		case <-time.After(15 * time.Second):
			t.Fatal("skill run did not finish")
			return nil
		}
	}
	out := wait()
	if mode == store.ApprovalModeAlways {
		if !out.Interrupted || calls.Load() != 1 {
			t.Fatalf("read bypassed approval: %+v", out)
		}
		if _, _, err := r.ResolveApproval(ctx, "read", true, ApprovalOnce, "", func(o *RunOutcome) { done <- o }); err != nil {
			t.Fatal(err)
		}
		out = wait()
	}
	if out.ErrCode != "" || out.Interrupted || calls.Load() != 2 {
		t.Fatalf("outcome: %+v, calls: %d", out, calls.Load())
	}
}

func TestDraftSkillUsesPersonalMessagesAndNeverSaves(t *testing.T) {
	const document = "---\nname: check\ndescription: Verify a report\n---\nCheck each total."
	ctx := t.Context()
	r, s, a := systemFixture(t, func(_ int, body []byte) []any {
		text := string(body)
		if !strings.Contains(text, "verify totals") || !strings.Contains(text, "our steps") || strings.Contains(text, "CANARY_123456") || strings.Contains(text, "private instructions") || strings.Contains(text, `"tools":[{`) {
			t.Errorf("unexpected draft context: %s", body)
		}
		return sayOutput("```markdown\n" + document + "\n```")
	})
	leaf := addSessionText(t, r, s.ID, "verify totals. password=CANARY_123456")
	if _, err := r.DraftSkill(ctx, store.NewID(), a.ID, s.ID, "other"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("foreign session: %v", err)
	}
	got, err := r.DraftSkill(ctx, a.OwnerID, a.ID, s.ID, "our steps")
	if err != nil || got != document {
		t.Fatalf("draft: %q, %v", got, err)
	}
	if list, err := r.Deps.Skills.ListMeta(ctx, a.OwnerID, false); err != nil || len(list) > 0 {
		t.Fatal(list, err)
	}
	if current, err := store.NewEntryStoreFor(r.db, s.Ref()).Leaf(ctx); err != nil || current != leaf {
		t.Fatal("draft changed the conversation", current, err)
	}
}
