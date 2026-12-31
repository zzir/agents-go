package store_test

import (
	"encoding/json"
	"testing"

	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
	"github.com/zzir/agents-go/cmd/agents-server/internal/testdb"
)

func TestAuthoringUpgrade(t *testing.T) {
	db := testdb.New(t)
	ctx := t.Context()
	s := store.NewAgentConfigStore(db)
	a := &store.AgentConfig{OwnerID: store.LocalUserID, Name: "old", Scope: store.ScopePrivate}
	if err := s.Create(ctx, a); err != nil {
		t.Fatal(err)
	}
	raw := `{"workflow_authoring":true,"WORKFLOW_AUTHORING":true,"max_turns":7,"future":42}`
	if _, err := db.NewUpdate().Table("agent_configs").Set("behavior=?", raw).Where("id=?", a.ID).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := store.CreateSchema(ctx, db); err != nil {
			t.Fatal(err)
		}
		var saved string
		if err := db.NewSelect().Table("agent_configs").Column("behavior").Where("id=?", a.ID).Scan(ctx, &saved); err != nil {
			t.Fatal(err)
		}
		var fields map[string]json.RawMessage
		if json.Unmarshal([]byte(saved), &fields) != nil || string(fields["future"]) != "42" || len(fields) != 2 {
			t.Fatal(saved)
		}
		cur, err := s.Get(ctx, a.ID)
		if err != nil || cur.Behavior.Management != nil || cur.Behavior.MaxTurns != 7 {
			t.Fatalf("%+v %v", cur, err)
		}
	}
	var g store.BehaviorGroup
	if json.Unmarshal([]byte(raw), &g) == nil {
		t.Fatal("legacy client accepted")
	}
	for _, tc := range []struct {
		state   string
		retired bool
	}{
		{`{"interrupted_response":{"output":[{"name":"exec_command","type":"function_call"},{"name":"save_workflow","type":"function_call"}]}}`, true},
		{`{"input":[{"name":"get_workflow","type":"function_call"}]}`, false},
	} {
		if store.RetiredCall(&store.PendingApproval{State: tc.state}) != tc.retired {
			t.Fatal(tc.state)
		}
	}
}
