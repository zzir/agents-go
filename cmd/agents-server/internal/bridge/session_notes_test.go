package bridge

import (
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zzir/agents-go/agents/memory"
	"github.com/zzir/agents-go/cmd/agents-server/internal/settings"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

func TestSessionNotesReview(t *testing.T) {
	ctx := t.Context()
	r, s, a := systemFixture(t, func(call int, b []byte) []any {
		if (call == 1) != strings.Contains(string(b), "project status") {
			t.Error("missing recent messages")
		}
		if call == 1 {
			return sayOutput("A decision")
		}
		if !strings.Contains(string(b), "A decision") {
			t.Error("missing existing notes")
		}
		return sayOutput("Updated decision")
	})
	addSessionText(t, r, s.ID, "project status")
	if _, err := r.SessionNotes(ctx, s.ID, s.OwnerID, store.MemoryScopeSession); !errors.Is(err, ErrSystemDisabled) {
		t.Fatal(err)
	}
	if err := r.Deps.Settings.Set(ctx, settings.KeyMemoryAgent, a.ID); err != nil {
		t.Fatal(err)
	}
	request := func() *store.SessionNoteProposal {
		t.Helper()
		v, err := r.SessionNotes(ctx, s.ID, s.OwnerID, store.MemoryScopeSession)
		if err != nil || v.Proposal == nil {
			t.Fatalf("proposal: %v", err)
		}
		return v.Proposal
	}
	p := request()
	sc := store.SessionMemoryScope(s.Ref())
	if _, err := r.Deps.Memories.GetByKey(ctx, sc, store.SessionNotesKey); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("wrote before approval: %v", err)
	}
	if err := r.DecideNotes(ctx, s.ID, "other", p.ID, store.MemoryScopeSession, true); !errors.Is(err, store.ErrNotFound) {
		t.Fatal(err)
	}
	v, err := r.SessionNotes(ctx, s.ID, s.OwnerID, "")
	if err != nil || v.Proposal == nil || v.Proposal.Preview.After != "A decision" {
		t.Fatalf("reload: %+v %v", v.Proposal, err)
	}
	if err := r.DecideNotes(ctx, s.ID, s.OwnerID, p.ID, store.MemoryScopeSession, true); err != nil {
		t.Fatal(err)
	}
	if err := r.DecideNotes(ctx, s.ID, s.OwnerID, p.ID, store.MemoryScopeSession, true); !errors.Is(err, store.ErrSessionChanged) {
		t.Fatal("accepted twice", err)
	}
	addSessionText(t, r, s.ID, "updated status")
	p = request()
	if p.Preview.Before != "A decision" || p.Preview.After != "Updated decision" {
		t.Fatal("wrong diff")
	}
	if err := r.DecideNotes(ctx, s.ID, s.OwnerID, p.ID, store.MemoryScopeSession, false); err != nil {
		t.Fatal(err)
	}
	p = request()
	addSessionText(t, r, s.ID, "next")
	if err := r.DecideNotes(ctx, s.ID, s.OwnerID, p.ID, store.MemoryScopeSession, true); !errors.Is(err, store.ErrSessionChanged) {
		t.Fatal("stale branch", err)
	}
	p = request()
	if _, err := r.db.NewUpdate().Model(p).Set("expires_at=?", time.Now().Add(-time.Minute)).WherePK().Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if err := r.DecideNotes(ctx, s.ID, s.OwnerID, p.ID, store.MemoryScopeSession, true); !errors.Is(err, store.ErrSessionChanged) {
		t.Fatal("expired", err)
	}
	p = request()
	m := &store.Memory{ScopeKind: sc.Kind, ScopeID: s.ID, OwnerID: s.OwnerID, Gen: sc.Gen, WrittenBy: store.MemoryWrittenByUser}
	if err := r.Deps.Memories.ApplyAs(ctx, m, false, memory.Change{Op: "write", Key: store.SessionNotesKey, Text: "manual change"}); err != nil {
		t.Fatal(err)
	}
	if err := r.DecideNotes(ctx, s.ID, s.OwnerID, p.ID, store.MemoryScopeSession, true); !errors.Is(err, memory.ErrConflict) {
		t.Fatal("expected version conflict", err)
	}
	got, err := r.Deps.Memories.GetByKey(ctx, sc, store.SessionNotesKey)
	if err != nil || got.Content != "manual change" {
		t.Fatal("overwrote manual change")
	}
	if err := r.DecideNotes(ctx, s.ID, s.OwnerID, p.ID, store.MemoryScopeSession, false); err != nil {
		t.Fatal("conflict consumed proposal", err)
	}
}

func TestGuardedSessionMessagesExcludeRejectedText(t *testing.T) {
	for _, stage := range []string{"input", "output"} {
		t.Run(stage, func(t *testing.T) {
			ctx := t.Context()
			r, s, a := systemFixture(t, func(_ int, b []byte) []any {
				if stage == "input" || strings.Contains(string(b), "chat title") {
					t.Error("unchecked input reached a model")
				}
				return sayOutput("restricted")
			})
			if err := r.Deps.Guardrails.Create(ctx, &store.Guardrail{Name: "redact", Mode: "regex", Stages: []string{stage}, Config: []byte(`{"pattern":"restricted"}`)}); err != nil {
				t.Fatal(err)
			}
			a.Guardrails.Guardrails = []string{"redact"}
			if _, err := r.db.NewUpdate().Model(a).Column("guardrails").WherePK().Exec(ctx); err != nil {
				t.Fatal(err)
			}
			addSessionText(t, r, s.ID, "safe")
			input := "question"
			if stage == "input" {
				input = "restricted"
			}
			run, err := r.StartRun(s.ID, a.ID, "", TextInput(input), nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			if status := awaitRunSettled(t, r, run); status != RunErrored {
				t.Fatalf("status %v", status)
			}
			_, data, err := r.sessionMessages(ctx, s)
			if err != nil || !strings.Contains(string(data), "safe") || strings.Contains(string(data), "restricted") {
				t.Fatalf("unexpected session projection: %v", err)
			}
		})
	}
}

func TestSessionNotesNoChangeRetiresOnlyPriorPreview(t *testing.T) {
	ctx := t.Context()
	r, s, a := systemFixture(t, func(n int, _ []byte) []any {
		if n == 1 {
			return sayOutput("Draft")
		}
		return sayOutput("NO_CHANGE")
	})
	addSessionText(t, r, s.ID, "Review")
	if err := r.Deps.Settings.Set(ctx, settings.KeyMemoryAgent, a.ID); err != nil {
		t.Fatal(err)
	}
	first, err := r.SessionNotes(ctx, s.ID, s.OwnerID, store.MemoryScopeSession)
	if err != nil || first.Proposal == nil {
		t.Fatal(err)
	}
	next, err := r.SessionNotes(ctx, s.ID, s.OwnerID, store.MemoryScopeSession)
	if err != nil || !next.NoChange {
		t.Fatal(err)
	}
	if err := r.DecideNotes(ctx, s.ID, s.OwnerID, first.Proposal.ID, store.MemoryScopeSession, true); !errors.Is(err, store.ErrSessionChanged) {
		t.Fatal("old preview still actionable", err)
	}
}

func TestSystemContentProtectsMessagesAndNotes(t *testing.T) {
	ctx := t.Context()
	r, s, a := systemFixture(t, func(n int, body []byte) []any {
		if strings.Contains(string(body), "CANARY") || !strings.Contains(string(body), "Orchid") {
			t.Error("secondary request lost its subject or disclosed a credential")
		}
		if n == 1 || n == 2 {
			return sayOutput("password=GENERATED_CANARY")
		}
		return sayOutput("Orchid notes")
	})
	for _, key := range []string{settings.KeySummaryAgent, settings.KeyMemoryAgent} {
		if err := r.Deps.Settings.Set(ctx, key, a.ID); err != nil {
			t.Fatal(err)
		}
	}
	const prompt = "Orchid token=SYNTHETIC_CANARY"
	addSessionText(t, r, s.ID, prompt)
	r.maybeGenerateTitle(ctx, s, a.ID, prompt, func(string, any) {})
	if got, err := r.Deps.Sessions.Get(ctx, s.ID); err != nil || got.Name != "Orchid [redacted]" {
		t.Fatal("unsafe fallback title", err)
	}
	if _, err := r.SessionSummary(ctx, s.ID, s.OwnerID, true); !errors.Is(err, ErrSystemUnavailable) {
		t.Fatal("accepted credential in generated summary", err)
	}
	if v, err := r.SessionSummary(ctx, s.ID, s.OwnerID, false); err != nil || v.Summary != nil {
		t.Fatal("persisted rejected summary", err)
	}
	if v, err := r.SessionNotes(ctx, s.ID, s.OwnerID, store.MemoryScopeSession); err != nil || v.Proposal == nil {
		t.Fatal("could not propose sanitized notes", err)
	}
	m := &store.Memory{ScopeKind: store.MemoryScopeSession, ScopeID: s.ID, Gen: s.Gen, OwnerID: s.OwnerID, WrittenBy: store.MemoryWrittenByUser}
	if err := r.Deps.Memories.ApplyAs(ctx, m, false, memory.Change{Op: "write", Key: store.SessionNotesKey, Text: prompt}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.SessionNotes(ctx, s.ID, s.OwnerID, store.MemoryScopeSession); !errors.Is(err, ErrSensitiveNotes) {
		t.Fatal("curated credential-bearing file", err)
	}
	if got, err := r.Deps.Memories.GetByKey(ctx, store.SessionMemoryScope(s.Ref()), store.SessionNotesKey); err != nil || got.Content != prompt {
		t.Fatal("altered notes", err)
	}
}

func TestSessionNotesIncrementalBatches(t *testing.T) {
	ctx := t.Context()
	var calls atomic.Int32
	r, s, a := systemFixture(t, func(n int, body []byte) []any {
		calls.Add(1)
		input := string(body)
		switch n {
		case 1:
			if !strings.Contains(input, "turn-63") || strings.Contains(input, "turn-64") {
				t.Error("wrong first batch")
			}
			return sayOutput("First batch")
		case 2:
			if strings.Contains(input, "turn-63") || !strings.Contains(input, "turn-64") || !strings.Contains(input, "First batch") {
				t.Error("did not resume from cursor")
			}
			return sayOutput("NO_CHANGE")
		case 3:
			if !strings.Contains(input, "turn-00") || strings.Contains(input, "turn-64") || !strings.Contains(input, "new branch") {
				t.Error("invalid branch projection")
			}
			return sayOutput("New branch")
		default:
			t.Error("unnecessary generation")
			return nil
		}
	})
	if err := r.Deps.Settings.Set(ctx, settings.KeyMemoryAgent, a.ID); err != nil {
		t.Fatal(err)
	}
	var root string
	for i := range 65 {
		entry := addSessionText(t, r, s.ID, fmt.Sprintf("turn-%02d", i))
		if i == 0 {
			root = entry
		}
	}
	request := func() NoteReview {
		t.Helper()
		v, err := r.SessionNotes(ctx, s.ID, s.OwnerID, store.MemoryScopeSession)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	v := request()
	if !v.More || v.Proposal == nil || !v.Proposal.Preview.More {
		t.Fatal("missing continuation")
	}
	if err := r.DecideNotes(ctx, s.ID, s.OwnerID, v.Proposal.ID, store.MemoryScopeSession, true); err != nil {
		t.Fatal(err)
	}
	if v = request(); !v.NoChange || v.More || v.UpToDate {
		t.Fatal(v)
	}
	if v = request(); !v.UpToDate || calls.Load() != 2 {
		t.Fatal(v)
	}
	es, err := r.Deps.Sessions.OpenEntries(ctx, s.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := es.Branch(ctx, root); err != nil {
		t.Fatal(err)
	}
	addSessionText(t, r, s.ID, "new branch")
	if v = request(); v.Proposal == nil || v.Proposal.Preview.After != "New branch" {
		t.Fatal(v)
	}
}

func TestSessionNotesPersonalConflict(t *testing.T) {
	ctx := t.Context()
	const personal = store.MemoryScopeUser
	r, s, a := systemFixture(t, func(n int, b []byte) []any {
		if n == 1 {
			if strings.Contains(string(b), "private index") {
				t.Error("personal index in session request")
			}
			return sayOutput("NO_CHANGE")
		}
		if !strings.Contains(string(b), "private index") {
			t.Error("missing personal file")
		}
		switch n {
		case 2:
			if strings.Contains(string(b), "Birch") {
				t.Error("other session included")
			}
			return sayOutput(`[{"replace":"- Prefer Java.","text":"Prefer Rust."}]`)
		case 3:
			if strings.Contains(string(b), "Rust") {
				t.Error("unapproved preview included")
			}
			return sayOutput(`[{"replace":"","text":"Use metric units."}]`)
		case 4:
			if !strings.Contains(string(b), "metric units") {
				t.Error("missing fresh content")
			}
			return sayOutput(`[{"replace":"- Prefer Java.","text":"Prefer Rust."}]`)
		default:
			t.Error("unexpected generation")
			return nil
		}
	})
	if err := r.Deps.Settings.Set(ctx, settings.KeyMemoryAgent, a.ID); err != nil {
		t.Fatal(err)
	}
	other := &store.Session{ID: store.NewID(), Name: "second", OwnerID: s.OwnerID, AgentConfigID: a.ID}
	if err := r.Deps.Sessions.Create(ctx, other); err != nil {
		t.Fatal(err)
	}
	addSessionText(t, r, s.ID, "Atlas: I prefer Rust.")
	addSessionText(t, r, other.ID, "Birch: use metric units.")
	grant := func(on bool) {
		t.Helper()
		a.Memory = store.MemoryGroup{Tools: true, UserWrite: on}
		if _, err := r.db.NewUpdate().Model(a).Column("memory").WherePK().Exec(ctx); err != nil {
			t.Fatal(err)
		}
	}
	sc := store.MemoryScope{Kind: personal, ID: s.OwnerID}
	m := &store.Memory{ScopeKind: sc.Kind, ScopeID: sc.ID, OwnerID: s.OwnerID, WrittenBy: store.MemoryWrittenByUser}
	const original = "# private index\n- Prefer Java."
	if err := r.Deps.Memories.ApplyAs(ctx, m, false, memory.Change{Op: "write", Key: store.PersonalNotesKey, Text: original}); err != nil {
		t.Fatal(err)
	}
	for _, scope := range []string{personal, store.MemoryScopeGlobal, store.MemoryScopeAgent, store.MemoryScopeChat} {
		if _, err := r.SessionNotes(ctx, s.ID, s.OwnerID, scope); !errors.Is(err, store.ErrMemoryForbidden) && !errors.Is(err, store.ErrMemoryScope) {
			t.Fatal(scope, err)
		}
	}
	grant(true)
	if _, err := r.SessionNotes(ctx, s.ID, store.NewID(), personal); !errors.Is(err, store.ErrNotFound) {
		t.Fatal(err)
	}
	if v, err := r.SessionNotes(ctx, s.ID, s.OwnerID, store.MemoryScopeSession); err != nil || !v.NoChange {
		t.Fatal(err)
	}
	request := func(id string) *store.SessionNoteProposal {
		t.Helper()
		v, err := r.SessionNotes(ctx, id, s.OwnerID, personal)
		if err != nil || v.Proposal == nil || !v.Personal || v.Proposal.Preview.Path != "user/MEMORY.md" {
			t.Fatal(err)
		}
		return v.Proposal
	}
	first := request(s.ID)
	if !first.Preview.Replaces || first.Preview.Before != original {
		t.Fatal("unmarked replacement")
	}
	if _, err := r.SessionNotes(ctx, s.ID, s.OwnerID, store.MemoryScopeSession); !errors.Is(err, store.ErrSessionChanged) {
		t.Fatal("clobbered another review", err)
	}
	if err := r.DecideNotes(ctx, s.ID, s.OwnerID, first.ID, store.MemoryScopeSession, true); !errors.Is(err, store.ErrSessionChanged) {
		t.Fatal("scope mismatch", err)
	}
	grant(false)
	if err := r.DecideNotes(ctx, s.ID, s.OwnerID, first.ID, personal, true); !errors.Is(err, store.ErrMemoryForbidden) {
		t.Fatal("revoked grant", err)
	}
	grant(true)
	second := request(other.ID)
	if second.Preview.Before != original || second.Preview.Replaces {
		t.Fatal("personal memory changed before approval")
	}
	if err := r.DecideNotes(ctx, other.ID, s.OwnerID, second.ID, personal, true); err != nil {
		t.Fatal(err)
	}
	if v, err := r.SessionNotes(ctx, s.ID, s.OwnerID, ""); err != nil || v.Proposal == nil || !v.Proposal.Stale {
		t.Fatal("missing conflict", err)
	}
	if err := r.DecideNotes(ctx, s.ID, s.OwnerID, first.ID, personal, true); !errors.Is(err, memory.ErrConflict) {
		t.Fatal("accepted stale personal preview", err)
	}
	last := request(s.ID)
	if err := r.DecideNotes(ctx, s.ID, s.OwnerID, first.ID, personal, true); !errors.Is(err, store.ErrSessionChanged) {
		t.Fatal("accepted retired preview", err)
	}
	if err := r.DecideNotes(ctx, s.ID, s.OwnerID, last.ID, personal, true); err != nil {
		t.Fatal(err)
	}
	if file, err := r.Deps.Memories.GetByKey(ctx, sc, store.PersonalNotesKey); err != nil || file.Content != "# private index\n- Prefer Rust.\n- Use metric units." {
		t.Fatal("lost concurrent change", err)
	}
	if v, err := r.SessionNotes(ctx, s.ID, s.OwnerID, personal); err != nil || !v.UpToDate {
		t.Fatal("missing personal checkpoint", err)
	}
}

func TestPersonalNoteEdits(t *testing.T) {
	const before = "# Index\n- Use UTC.\n- Go\n- Go"
	for _, input := range []string{
		"prose", "null", "[]", `[{"replace":"","replace":"","text":"duplicate"}]`, `[{"replace":2,"text":"wrong line"}]`, `[{"replace":"- Go","text":"ambiguous"}]`,
		`[{"replace":"# Index","text":"header"}]`, `[{"text":"missing target"}]`,
		`[{"replace":"- Use UTC.","text":"x"},{"replace":"- Use UTC.","text":"y"}]`,
		`[{"replace":"","text":"x\ny"}]`, `[{"replace":"","text":"password\u003dhidden"}]`,
		`[{"replace":"","text":"[redacted]"}]`, `[{"replace":"","text":"x","path":"agent"}]`,
	} {
		if _, _, err := curationText(store.MemoryScopeUser, before, input); !errors.Is(err, ErrSystemUnavailable) {
			t.Errorf("invalid edit accepted: %s", input)
		}
	}
	if after, _, err := curationText(store.MemoryScopeUser, before, `[{"replace":"","text":"- Use UTC."}]`); err != nil || after != "" {
		t.Fatal("duplicate", err)
	}
}

func TestNoteMessageBounds(t *testing.T) {
	entries := []store.EntryView{
		{EntryID: "a", OnPath: true, Role: "user", Kind: "item", Content: strings.Repeat("中", maxSystemRunes)},
		{EntryID: "b", OnPath: true, Role: "user", Kind: "item", Content: "next"},
	}
	b := store.NoteBatch{Scope: store.MemoryScopeSession}
	if _, err := noteMessages(entries, &b); err != nil || !b.More || b.Through != "a" {
		t.Fatal(b, err)
	}
	entries[0].Content += "!"
	if _, err := noteMessages(entries, &b); !errors.Is(err, ErrLongNoteMessage) {
		t.Fatal("partly curated oversized message", err)
	}
}

func TestSessionNotesConcurrentResultsAndTransfer(t *testing.T) {
	ctx := t.Context()
	r, s, _ := systemFixture(t, func(int, []byte) []any { t.Error("unexpected model call"); return nil })
	leaf := addSessionText(t, r, s.ID, "first")
	b := store.NoteBatch{Scope: store.MemoryScopeSession, Leaf: leaf, Through: leaf}
	m := r.Deps.Memories
	p, err := m.ProposeNotes(ctx, s, b, "review me")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.ProposeNotes(ctx, s, b, ""); !errors.Is(err, store.ErrSessionChanged) {
		t.Fatal("stale no-change dismissed a newer preview", err)
	}
	b.PreviousID = p.ID
	if _, err := m.ProposeNotes(ctx, s, b, ""); err != nil {
		t.Fatal(err)
	}
	b.PreviousID = ""
	if _, err := m.ProposeNotes(ctx, s, b, "late response"); !errors.Is(err, store.ErrSessionChanged) {
		t.Fatal("stale result advanced already reviewed messages", err)
	}
	b.Cursor = leaf
	b.Leaf = addSessionText(t, r, s.ID, "second")
	b.Through = b.Leaf
	if _, err := m.ProposeNotes(ctx, s, b, "review again"); err != nil {
		t.Fatal(err)
	}
	for _, owner := range []string{store.NewID(), s.OwnerID} {
		if err := r.Deps.Sessions.SetOwner(ctx, s.ID, owner); err != nil {
			t.Fatal(err)
		}
	}
	if cursor, err := m.NoteCursor(ctx, s, b.Scope); err != nil || cursor != "" {
		t.Fatal("cursor survived transfer", err)
	}
	if p, err := m.NoteProposal(ctx, s); err != nil || p != nil {
		t.Fatal("preview survived transfer", err)
	}
}
