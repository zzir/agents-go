package bridge

import (
	"context"

	"strings"

	"github.com/zzir/agents-go/cmd/agents-server/internal/protocol"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

func matchWorkflow(list []store.Workflow, ownerID, name string) *store.Workflow {
	var match *store.Workflow
	for i := range list {
		if !strings.EqualFold(list[i].Name, name) {
			continue
		}
		if store.Shadows(list[i].Scope, list[i].OwnerID, ownerID) {
			return &list[i]
		}
		if match == nil {
			match = &list[i]
		}
	}
	return match
}

func (r *Runner) auditAs(ctx context.Context, ownerID, action, resource, detail string) {
	actor := protocol.UserInfo{ID: ownerID}
	if ownerID != "" {
		if u, err := r.Deps.Users.ByID(ctx, ownerID); err == nil {
			actor = protocol.UserInfo{ID: u.ID, Email: u.Email, Role: u.Role}
		}
	}
	r.Deps.RecordAudit(context.WithoutCancel(ctx), protocol.AuditRecord{
		Actor: actor, Action: action, Resource: resource, Detail: detail,
	})
}
