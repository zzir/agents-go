package store

import (
	"errors"
	"os"
	"testing"
)

func TestPGReferenceWrites(t *testing.T) {
	if os.Getenv("AGENTS_PG_TEST_DSN") == "" {
		t.Skip("PostgreSQL not configured")
	}
	t.Run("references", TestReferenceWrites)
	t.Run("withdrawal", TestWithdrawalRechecksOwner)
}

func TestReferenceWrites(t *testing.T) {
	ctx := t.Context()
	st := NewStores(newTestDB(t))
	for _, kind := range []string{"skill", "server", "handoff", "rule", "step"} {
		t.Run(kind, func(t *testing.T) {
			ac := &AgentConfig{OwnerID: LocalUserID, Name: "user-" + kind}
			if err := st.AgentConfigs.Create(ctx, ac); err != nil {
				t.Fatal(err)
			}
			selectRow := func() error { return st.AgentConfigs.Update(ctx, ac.ID, ac, nil) }
			var remove func() error
			switch kind {
			case "skill":
				sk := &Skill{OwnerID: LocalUserID, Name: "guide"}
				if err := st.Skills.Create(ctx, sk); err != nil {
					t.Fatal(err)
				}
				ac.Skills = StringList{sk.ID}
				remove = func() error { return st.Skills.DeleteOwnedBy(ctx, sk.ID, sk.OwnerID) }
			case "server":
				server := &McpServerConfig{Name: "server", OwnerID: LocalUserID}
				if err := st.McpServers.Create(ctx, server); err != nil {
					t.Fatal(err)
				}
				ac.Tools = StringList{server.ID}
				remove = func() error { return st.McpServers.DeleteOwnedBy(ctx, server.ID, server.OwnerID) }
			case "rule":
				g := &Guardrail{Name: "before"}
				if err := st.Guardrails.Create(ctx, g); err != nil {
					t.Fatal(err)
				}
				ac.Guardrails.Guardrails = []string{g.Name}
				g.Name = "after"
				remove = func() error { return st.Guardrails.Update(ctx, g.ID, g) }
			case "handoff", "step":
				target := &AgentConfig{OwnerID: LocalUserID, Name: "target-" + kind}
				if err := st.AgentConfigs.Create(ctx, target); err != nil {
					t.Fatal(err)
				}
				if kind == "handoff" {
					ac.Handoffs = StringList{target.ID}
				} else {
					wf := &Workflow{OwnerID: LocalUserID, Name: "sequence", Steps: WorkflowSteps{{ID: "first", AgentConfigID: target.ID, Prompt: "go"}}}
					selectRow = func() error { return st.Workflows.Create(ctx, wf) }
				}
				remove = func() error { return st.AgentConfigs.DeleteOwnedBy(ctx, target.ID, target.OwnerID) }
			}
			start := make(chan struct{})
			result := make(chan error, 1)
			go func() { <-start; result <- selectRow() }()
			close(start)
			deleted := remove()
			saved := <-result
			if deleted == nil && !errors.Is(saved, ErrRevisionConflict) || deleted != nil && (!errors.Is(deleted, ErrReferenced) || saved != nil) {
				t.Fatalf("expected exactly one successful change, select=%v remove=%v", saved, deleted)
			}
			if deleted == nil {
				if err := selectRow(); !errors.Is(err, ErrRevisionConflict) {
					t.Fatal("accepted a missing reference", err)
				}
			} else if err := remove(); !errors.Is(err, ErrReferenced) {
				t.Fatal("removed a selected reference", err)
			}
		})
	}
}
