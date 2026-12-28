package bridge

import (
	"context"
	"testing"

	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
	"github.com/zzir/agents-go/cmd/agents-server/internal/testdb"
)

// "exec_command" in approve_tools opts into the session command gate, so it must
// be stripped from the SDK ApproveTools list (which would otherwise force
// approval on every call and defeat session trust); other tool names survive.
func TestExecCommandRoutedOffSDKApproveList(t *testing.T) {
	ctx := context.Background()
	db := testdb.New(t)
	s := store.NewAgentConfigStore(db)
	runner := testRunner(ctx, t, db)
	ac := &store.AgentConfig{OwnerID: store.LocalUserID, Name: "a", Model: "gpt-test", Approval: store.ApprovalGroup{ApproveTools: store.StringList{"exec_command", "other_tool"}}}
	if err := s.Create(ctx, ac); err != nil {
		t.Fatalf("create: %v", err)
	}
	for _, background := range []bool{false, true} {
		built, err := runner.buildFullAgent(ctx, ac.ID, "", background, store.LocalUserID)
		if err != nil {
			t.Fatalf("build: %v", err)
		}
		if got := built.Agent.ApproveTools; len(got) != 1 || got[0] != "other_tool" {
			t.Fatalf("background=%v: ApproveTools = %v, want [other_tool]", background, got)
		}
	}
}
