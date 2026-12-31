package management

import (
	"context"
	"encoding/json"
	"sort"
	"strings"

	"github.com/uptrace/bun"
	"github.com/zzir/agents-go/cmd/agents-server/internal/authz"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

// List limits discovery to authorized summary fields.
type List struct {
	Resource string `json:"resource"`
	Search   string `json:"search,omitempty"`
	Offset   int    `json:"offset,omitempty"`
	Limit    int    `json:"limit,omitempty"`
}

// Lookup selects a known resource by stable identifier.
type Lookup struct {
	Resource string `json:"resource"`
	ID       string `json:"id"`
}

type summary struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Scope string `json:"scope,omitempty"`
}

type query struct {
	ctx   context.Context
	tx    bun.Tx
	b     *store.ManagementBinding
	actor authz.Actor
}

func (q query) allowed(r string, a authz.Action) bool {
	return q.b.Grants.Allows(r, a) && q.actor.MayGrant(r, a)
}
func (q query) remember(resource string, op authz.Action, id string) error {
	return q.b.Remember(q.ctx, q.tx, resource, op, id)
}
func (q query) list(in List) (any, error) {
	if !q.allowed(in.Resource, authz.List) || in.Offset < 0 || in.Limit < 0 {
		return nil, ErrInvalid
	}
	if in.Limit == 0 || in.Limit > 50 {
		in.Limit = 20
	}
	rows := []summary{}
	stmt := q.tx.NewSelect().Column("id", "name")
	switch in.Resource {
	case "agents":
		stmt = stmt.Model((*store.AgentConfig)(nil))
	case "workflows":
		stmt = stmt.Model((*store.Workflow)(nil))
	default:
		return nil, ErrInvalid
	}
	if !authz.Site(in.Resource) && in.Resource != "im_connections" {
		stmt = stmt.Column("scope").Where("(owner_id=? OR scope=?)", q.actor.ID, store.ScopeGlobal)
	}
	if err := stmt.Scan(q.ctx, &rows); err != nil {
		return nil, err
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].Name == rows[j].Name {
			return rows[i].ID < rows[j].ID
		}
		return rows[i].Name < rows[j].Name
	})
	out := []summary{}
	for _, row := range rows {
		if !strings.Contains(strings.ToLower(row.Name), strings.ToLower(in.Search)) {
			continue
		}
		if in.Offset > 0 {
			in.Offset--
			continue
		}
		if err := q.remember(in.Resource, authz.List, row.ID); err != nil {
			return nil, err
		}
		out = append(out, row)
		if len(out) == in.Limit {
			break
		}
	}
	return out, nil
}

func (q query) detail(in Lookup, inspect bool) (any, error) {
	if !q.allowed(in.Resource, authz.Read) || !store.AccessStillValid(q.ctx, q.tx, q.actor, in.Resource, authz.Read, in.ID) {
		return nil, ErrInvalid
	}
	if err := q.remember(in.Resource, authz.Read, in.ID); err != nil {
		return nil, err
	}
	if in.Resource == "workflows" {
		w, err := store.NewWorkflowStore(q.tx).Get(q.ctx, in.ID)
		if err != nil {
			return nil, err
		}
		if inspect {
			if !q.allowed("agents", authz.List) {
				return nil, ErrInvalid
			}
			deps := []summary{}
			for _, st := range w.Steps {
				a, err := store.NewAgentConfigStore(q.tx).Runnable(q.ctx, st.AgentConfigID)
				if err != nil || !q.actor.Delegated("agents", authz.List, a.Scope, a.OwnerID) {
					return nil, ErrInvalid
				}
				if err := q.remember("agents", authz.List, a.ID); err != nil {
					return nil, err
				}
				deps = append(deps, summary{a.ID, a.Name, a.Scope})
			}
			return map[string]any{"agents": deps, "execution_snapshots": "preserved"}, nil
		}
		for i, st := range w.Steps {
			if !q.allowed("agents", authz.List) || !store.AccessStillValid(q.ctx, q.tx, q.actor, "agents", authz.List, st.AgentConfigID) {
				w.Steps[i].AgentConfigID = ""
			} else if err := q.remember("agents", authz.List, st.AgentConfigID); err != nil {
				return nil, err
			}
		}
		return Workflow{w.Name, w.Description, w.Steps, w.Budget}, nil
	}
	return nil, ErrInvalid
}

// Query returns an authorized projection and records its dependencies.
func (s Services) Query(ctx context.Context, b *store.ManagementBinding, tool, raw string) (string, error) {
	var result any
	err := s.DB.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		actor, err := b.Verify(ctx, tx)
		if err != nil {
			return err
		}
		q := query{ctx, tx, b, actor}
		switch tool {
		case "workbench_list":
			var in List
			if decode([]byte(raw), &in) != nil {
				return ErrInvalid
			}
			result, err = q.list(in)
		case "workbench_get", "workbench_inspect":
			var in Lookup
			if decode([]byte(raw), &in) != nil {
				return ErrInvalid
			}
			result, err = q.detail(in, tool == "workbench_inspect")
		default:
			return ErrInvalid
		}
		return err
	})
	if err != nil {
		return "", ErrInvalid
	}
	data, err := json.Marshal(result)
	if len(data) > 128<<10 || err != nil {
		return "", ErrInvalid
	}
	return string(data), nil
}
