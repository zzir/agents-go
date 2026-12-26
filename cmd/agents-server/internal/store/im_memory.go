package store

import (
	"context"

	"github.com/uptrace/bun"
)

// ChatMemoryScope includes the owning connector for the memory browser.
type ChatMemoryScope struct {
	ID          string
	Name        string
	DM          bool
	ChannelID   string
	AccountID   string
	AccountName string
}

// ChatMemoryScopes includes places whose last thread was deleted.
func (s *MemoryStore) ChatMemoryScopes(ctx context.Context, ownerID string) ([]ChatMemoryScope, error) {
	var rows []ChatMemoryScope
	err := s.db.NewSelect().TableExpr("im_places AS p").
		ColumnExpr("p.id,p.name,p.dm,p.channel_id,p.account_id,a.name AS account_name").
		Join("JOIN im_accounts a ON a.id=p.account_id").Where("a.owner_id = ?", ownerID).
		OrderExpr("a.name, p.name, p.channel_id").Scan(ctx, &rows)
	return rows, err
}

// OwnsChat checks a place directly. No surviving thread is required.
func (s *MemoryStore) OwnsChat(ctx context.Context, ownerID, placeID string) (bool, error) {
	if !IsID(placeID) {
		return false, nil
	}
	return s.db.NewSelect().TableExpr("im_places AS p").
		Join("JOIN im_accounts a ON a.id=p.account_id").Where("a.owner_id = ? AND p.id = ?", ownerID, placeID).Exists(ctx)
}

// ActiveChat limits model access to a live place on this exact connection.
func (s *MemoryStore) ActiveChat(ctx context.Context, ownerID, accountID, placeID string) (bool, error) {
	if !IsID(placeID) || !IsID(accountID) {
		return false, nil
	}
	return s.db.NewSelect().TableExpr("im_places AS p").
		Join("JOIN im_accounts a ON a.id=p.account_id").
		Where("a.owner_id=? AND a.id=? AND p.id=? AND p.channel_id IS NOT NULL", ownerID, accountID, placeID).Exists(ctx)
}

// guardChat locks account then place so deletion cannot leave orphaned writes.
func guardChat(ctx context.Context, tx bun.Tx, ownerID, placeID string) error {
	p, err := getByID[IMPlace](ctx, tx, "place", placeID)
	if err != nil {
		return err
	}
	var a IMAccount
	if err := shareRow(ctx, tx, &a, "id = ?", p.AccountID); err != nil {
		return err
	}
	if a.OwnerID != ownerID {
		return ErrNotFound
	}
	if err := shareRow(ctx, tx, p, "id = ?", placeID); err != nil {
		return err
	}
	if a.ID != p.AccountID {
		return ErrNotFound
	}
	return nil
}
