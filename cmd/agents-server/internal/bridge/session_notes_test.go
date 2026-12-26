package bridge

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/zzir/agents-go/agents/memory"
	"github.com/zzir/agents-go/cmd/agents-server/internal/settings"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

func TestSessionNotesReview(t *testing.T) {
	ctx := t.Context()
	r, s, a := systemFixture(t, func(call int, b []byte) []any {
		if !strings.Contains(string(b), "project status") {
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
	if _, err := r.SessionNotes(ctx, s.ID, s.OwnerID, true); !errors.Is(err, ErrSystemDisabled) {
		t.Fatal(err)
	}
	if err := r.Deps.Settings.Set(ctx, settings.KeyMemoryAgent, a.ID); err != nil {
		t.Fatal(err)
	}
	request := func() *store.SessionNoteProposal {
		t.Helper()
		v, err := r.SessionNotes(ctx, s.ID, s.OwnerID, true)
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
	if err := r.DecideNotes(ctx, s.ID, "other", p.ID, true); !errors.Is(err, store.ErrNotFound) {
		t.Fatal(err)
	}
	v, err := r.SessionNotes(ctx, s.ID, s.OwnerID, false)
	if err != nil || v.Proposal == nil || v.Proposal.Preview.After != "A decision" {
		t.Fatalf("reload: %+v %v", v.Proposal, err)
	}
	if err := r.DecideNotes(ctx, s.ID, s.OwnerID, p.ID, true); err != nil {
		t.Fatal(err)
	}
	if err := r.DecideNotes(ctx, s.ID, s.OwnerID, p.ID, true); !errors.Is(err, store.ErrSessionChanged) {
		t.Fatal("accepted twice", err)
	}
	p = request()
	if p.Preview.Before != "A decision" || p.Preview.After != "Updated decision" {
		t.Fatal("wrong diff")
	}
	if err := r.DecideNotes(ctx, s.ID, s.OwnerID, p.ID, false); err != nil {
		t.Fatal(err)
	}
	p = request()
	addSessionText(t, r, s.ID, "next")
	if err := r.DecideNotes(ctx, s.ID, s.OwnerID, p.ID, true); !errors.Is(err, store.ErrSessionChanged) {
		t.Fatal("stale branch", err)
	}
	p = request()
	if _, err := r.db.NewUpdate().Model(p).Set("expires_at=?", time.Now().Add(-time.Minute)).WherePK().Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if err := r.DecideNotes(ctx, s.ID, s.OwnerID, p.ID, true); !errors.Is(err, store.ErrSessionChanged) {
		t.Fatal("expired", err)
	}
	p = request()
	m := &store.Memory{ScopeKind: sc.Kind, ScopeID: s.ID, OwnerID: s.OwnerID, Gen: sc.Gen, WrittenBy: store.MemoryWrittenByUser}
	if err := r.Deps.Memories.ApplyAs(ctx, m, false, memory.Change{Op: "write", Key: store.SessionNotesKey, Text: "manual change"}); err != nil {
		t.Fatal(err)
	}
	if err := r.DecideNotes(ctx, s.ID, s.OwnerID, p.ID, true); !errors.Is(err, memory.ErrConflict) {
		t.Fatal("expected version conflict", err)
	}
	got, err := r.Deps.Memories.GetByKey(ctx, sc, store.SessionNotesKey)
	if err != nil || got.Content != "manual change" {
		t.Fatal("overwrote manual change")
	}
	if err := r.DecideNotes(ctx, s.ID, s.OwnerID, p.ID, false); err != nil {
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
