package store

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/uptrace/bun"
)

// Retire the opt-in without changing unrelated or unknown JSON fields.
func retireAuthoring(ctx context.Context, db *bun.DB) error {
	return db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		var rows []struct{ ID, Behavior string }
		if err := rowLock(tx.NewSelect().Table("agent_configs").Column("id", "behavior").Where("LOWER(behavior) LIKE ?", "%workflow_authoring%"), "UPDATE").Scan(ctx, &rows); err != nil {
			return err
		}
		for _, r := range rows {
			var raw map[string]json.RawMessage
			if err := json.Unmarshal([]byte(r.Behavior), &raw); err != nil {
				return err
			}
			for key := range raw {
				if strings.EqualFold(key, "workflow_authoring") {
					delete(raw, key)
				}
			}
			clean, err := json.Marshal(raw)
			if err != nil {
				return err
			}
			if _, err := tx.NewUpdate().Table("agent_configs").Set("behavior=?", string(clean)).Where("id=?", r.ID).Exec(ctx); err != nil {
				return err
			}
		}
		return nil
	})
}

// UnmarshalJSON refuses retired settings in replacement requests.
func (g *BehaviorGroup) UnmarshalJSON(raw []byte) error {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		return err
	}
	for key := range obj {
		if strings.EqualFold(key, "workflow_authoring") {
			return errors.New("workflow_authoring was retired. Use management permissions")
		}
	}
	type plain BehaviorGroup
	return json.Unmarshal(raw, (*plain)(g))
}

func retired(name string) bool { return name == "save_workflow" || name == "get_workflow" }

// RetiredCall checks interrupted siblings as well as the visible approval cards.
func RetiredCall(p *PendingApproval) bool {
	var state struct {
		Response struct {
			Output []struct{ Type, Name string } `json:"output"`
		} `json:"interrupted_response"`
	}
	if json.Unmarshal([]byte(p.State), &state) == nil {
		for _, o := range state.Response.Output {
			if o.Type == "function_call" && retired(o.Name) {
				return true
			}
		}
	}
	var calls []PendingToolCall
	if json.Unmarshal(p.ToolCalls, &calls) == nil {
		for _, c := range calls {
			if retired(c.ToolName) {
				return true
			}
		}
	}
	return false
}

// RetiredChoice detects pinned references to retired tools.
func RetiredChoice(a *AgentConfig) bool {
	for _, v := range strings.Split(a.Behavior.StopAtTools, ",") {
		if retired(strings.TrimSpace(v)) {
			return true
		}
	}
	for _, v := range a.Approval.ApproveTools {
		if retired(v) {
			return true
		}
	}
	var model struct {
		ToolChoice json.RawMessage `json:"tool_choice"`
	}
	if json.Unmarshal([]byte(a.ModelSettings), &model) == nil {
		for _, v := range []string{"get_workflow", "save_workflow"} {
			if strings.Contains(string(model.ToolChoice), v) {
				return true
			}
		}
	}
	return false
}
