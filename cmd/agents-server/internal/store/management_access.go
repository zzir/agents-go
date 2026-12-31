package store

import (
	"context"
	"strings"

	"github.com/uptrace/bun"
	"github.com/zzir/agents-go/cmd/agents-server/internal/authz"
)

// AccessStillValid checks current row visibility for a management result.
func AccessStillValid(ctx context.Context, db bun.IDB, a authz.Actor, resource string, action authz.Action, id string) bool {
	if !a.MayGrant(resource, action) {
		return false
	}
	var scope, owner string
	q := db.NewSelect()
	switch resource {
	case "workflows":
		q = q.Model((*Workflow)(nil))
	case "agents":
		q = q.Model((*AgentConfig)(nil))
	case "providers":
		q = q.Model((*Provider)(nil))
	case "mcp":
		q = q.Model((*McpServerConfig)(nil))
	case "skills":
		q = q.Model((*Skill)(nil))
	case "im_definitions":
		q = q.Model((*IMDefinition)(nil))
	case "im_connections":
		ok, err := q.Model((*IMAccount)(nil)).Where("owner_id=? AND id=?", a.ID, id).Exists(ctx)
		return err == nil && ok
	case "memory":
		if strings.HasPrefix(id, "global/") {
			return a.Admin()
		}
		parts := strings.SplitN(id, "/", 3)
		if len(parts) != 3 || parts[0] != "agent" || !IsID(parts[1]) {
			return false
		}
		id = parts[1]
		ok, err := q.Model((*AgentConfig)(nil)).Where("owner_id=? AND scope=? AND id=?", a.ID, ScopePrivate, id).Exists(ctx)
		return a.Admin() && err == nil && ok
	case "guardrails", "sandboxes":
		return true
	default:
		return false
	}
	if !IsID(id) || rowLock(q.Column("scope", "owner_id").Where("id=?", id), "SHARE").Scan(ctx, &scope, &owner) != nil {
		return false
	}
	return a.Delegated(resource, action, scope, owner)
}

// IMInTransaction binds installation checks to a reviewed operation.
func IMInTransaction(tx bun.Tx) *IMStore { return &IMStore{db: tx} }
