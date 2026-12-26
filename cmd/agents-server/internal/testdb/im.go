package testdb

import (
	"context"

	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

// CreateIMAccount installs the given behavior and then saves the test grants.
func CreateIMAccount(ctx context.Context, db *store.IMStore, a *store.IMAccount, mask string) error {
	d := &store.IMDefinition{OwnerID: a.OwnerID, Name: a.Name, Description: a.Description, ResponseMode: a.ResponseMode, AgentConfigID: a.AgentConfigID}
	if err := db.CreateDefinition(ctx, d); err != nil {
		return err
	}
	draft, err := db.CreateConnection(ctx, a.OwnerID, a.Name, d.ID, d.Version)
	if err != nil {
		return err
	}
	a.ID, a.Version, a.ResponseMode, a.Description = draft.ID, draft.Version, draft.ResponseMode, draft.Description
	a.DefinitionID, a.DefinitionName, a.DefinitionVersion = d.ID, d.Name, d.Version
	return db.SaveAccount(ctx, a, mask)
}
