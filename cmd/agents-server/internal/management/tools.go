package management

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"

	"github.com/zzir/agents-go/agents"
	"github.com/zzir/agents-go/cmd/agents-server/internal/authz"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

var writers = map[string]string{
	"configure_sandbox":       "sandboxes",
	"configure_im_definition": "im_definitions", "configure_im_connection": "im_connections",
	"configure_guardrail": "guardrails", "configure_memory": "memory",
	"configure_workflow": "workflows",
	"configure_agent":    "agents", "configure_skill": "skills", "configure_mcp": "mcp", "configure_provider": "providers",
}

// Writer identifies calls requiring one owner decision.
func Writer(tool string) bool { return writers[tool] != "" }

// Run is persisted only inside the SDK pause, never in model history.
type Run struct {
	Binding *store.ManagementBinding
	RunID   string
	Reviews map[string]*Review
	mu      sync.Mutex
}

// Preview returns the frozen human review for a paused call.
func (r *Run) Preview(id string) *store.ManagementPreview {
	if r == nil || r.Reviews[id] == nil {
		return nil
	}
	return &r.Reviews[id].Preview
}

// Wire serializes the preview for the live WebSocket event.
func (r *Run) Wire(id string) json.RawMessage {
	p := r.Preview(id)
	if p == nil {
		return nil
	}
	raw, _ := json.Marshal(p)
	return raw
}

func refusal(err error) (agents.ToolResult, error) {
	if errors.Is(err, ErrStale) {
		return agents.TextResult(ErrStale.Error()), nil
	}
	return agents.TextResult(ErrInvalid.Error()), nil
}

func params[T any]() map[string]any {
	schema, err := agents.SchemaFor[T](false)
	if err != nil {
		panic(err)
	}
	return schema
}
func narrow(schema map[string]any, key string, options []string) {
	if fields, ok := schema["properties"].(map[string]any); ok {
		if field, ok := fields[key].(map[string]any); ok {
			field["enum"] = options
		}
	}
}

// Changes are partial objects. Keep required fields on each replacement array element.
func partialObject(schema map[string]any) {
	delete(schema, "required")
	props, _ := schema["properties"].(map[string]any)
	for _, v := range props {
		if child, ok := v.(map[string]any); ok {
			partialObject(child)
		}
	}
}

func writerSchema(resource string) map[string]any {
	switch resource {
	case "sandboxes":
		return params[Input[Sandbox]]()
	case "im_definitions":
		return params[Input[Definition]]()
	case "im_connections":
		return params[Input[Connection]]()
	case "guardrails":
		return params[Input[Guardrail]]()
	case "memory":
		return params[Input[File]]()
	case "agents":
		return params[Input[Agent]]()
	case "skills":
		return params[Input[Skill]]()
	case "mcp":
		return params[Input[MCP]]()
	case "providers":
		return params[Input[Provider]]()
	case "workflows":
		return params[Input[Workflow]]()
	}
	return nil
}

// Tools exposes only the operations in the original grant.
func (r *Run) Tools(s Services) []*agents.Tool {
	var out []*agents.Tool
	for _, name := range []string{"workbench_list", "workbench_get", "workbench_inspect"} {
		op := authz.Read
		schema := params[Lookup]()
		help := "Read one permitted workbench configuration by ID. Credentials are excluded."
		if name == "workbench_list" {
			op = authz.List
			schema = params[List]()
			help = "Search local configuration summaries. Use returned IDs for references. No remote discovery."
		}
		if name == "workbench_inspect" {
			help = "Inspect dependencies of a permitted ID. Related collections require list."
		}
		var resources []string
		for _, res := range authz.Resources {
			if r.Binding.Grants.Allows(res, op) {
				resources = append(resources, res)
			}
		}
		if len(resources) == 0 {
			continue
		}
		narrow(schema, "resource", resources)
		t := &agents.Tool{Name: name, Description: help + " Resources: " + strings.Join(resources, ", "), ReadOnly: true, ParamsJSONSchema: schema}
		t.OnInvoke = func(ctx context.Context, _ *agents.ToolContext, args string) (agents.ToolResult, error) {
			output, err := s.Query(ctx, r.Binding, name, args)
			if err != nil {
				return refusal(err)
			}
			return agents.TextResult(output), nil
		}
		out = append(out, t)
	}
	for _, resource := range authz.Resources {
		actions := writable(&r.Binding.Grants, resource)
		if len(actions) == 0 {
			continue
		}
		for name, res := range writers {
			if resource != res {
				continue
			}
			schema := writerSchema(resource)
			narrow(schema, "operation", actions)
			fields, _ := schema["properties"].(map[string]any)
			if !slices.Contains(actions, "create") {
				delete(fields, "config")
			}
			if !slices.Contains(actions, "update") {
				delete(fields, "changes")
			} else if changes, ok := fields["changes"].(map[string]any); ok {
				partialObject(changes)
			}
			if len(actions) == 1 && actions[0] == "create" {
				delete(fields, "id")
			}
			help := "Propose one change for explicit owner review. Use create with config, update with id and changes (only changed fields), or delete with id. No secrets, sharing, activation or remote operations. Allowed: " + strings.Join(actions, ", ")
			if resource == "workflows" {
				help += ". Give steps stable ids, agent_config_id and prompt. Keep existing step ids on rename or reorder. Edges reference step ids."
			}
			t := &agents.Tool{Name: name, Description: help, ParamsJSONSchema: schema, NeedsApproval: true}
			t.NeedsApprovalFunc = func(ctx context.Context, _ *agents.RunContext, args, call string) (bool, error) {
				if call == "" {
					return false, nil
				}
				r.mu.Lock()
				defer r.mu.Unlock()
				if prev := r.Reviews[call]; prev != nil {
					return prev.Tool == name && prev.Args == args, nil
				}
				rev, err := s.Preview(ctx, r.Binding, resource, name, args)
				if err != nil {
					return false, nil
				}
				r.Reviews[call] = rev
				return true, nil
			}
			t.OnInvoke = func(ctx context.Context, tc *agents.ToolContext, args string) (agents.ToolResult, error) {
				r.mu.Lock()
				rev := r.Reviews[tc.ToolCallID]
				r.mu.Unlock()
				if rev == nil || rev.Tool != name || rev.Args != args || rev.ApprovalID == "" {
					return agents.TextResult(ErrInvalid.Error()), nil
				}
				result, err := s.Commit(ctx, r.Binding, r.RunID, tc.ToolCallID, rev)
				if err != nil {
					return refusal(err)
				}
				receipt, _ := json.Marshal(result)
				return agents.TextResult(string(receipt)), nil
			}
			out = append(out, t)
		}
	}
	return out
}
