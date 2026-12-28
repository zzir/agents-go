package store

import (
	"context"

	"github.com/uptrace/bun"
)

// Mount is the tool path. IM agents never address ordinary agent files.
func (sc MemoryScope) Mount() string {
	if sc.Kind == MemoryScopeIMAgent {
		return MemoryScopeAgent
	}
	return sc.Kind
}

// IMMemoryConnections includes empty roots for the connection owner.
func (s *MemoryStore) IMMemoryConnections(ctx context.Context, owner string) ([]IMAccount, error) {
	var rows []IMAccount
	err := s.db.NewSelect().Model(&rows).Column("id", "name").Where("owner_id=?", owner).Order("name", "id").Scan(ctx)
	return rows, err
}

// OwnsIMConnection restricts the shared root to its installation owner.
func (s *MemoryStore) OwnsIMConnection(ctx context.Context, owner, account string) (bool, error) {
	if !IsID(account) {
		return false, nil
	}
	return s.db.NewSelect().Model((*IMAccount)(nil)).Where("owner_id=? AND id=?", owner, account).Exists(ctx)
}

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

// ActiveChannel excludes DMs and archived places from connection-wide memory.
func (s *MemoryStore) ActiveChannel(ctx context.Context, ownerID, accountID, placeID string) (bool, error) {
	return s.activePlace(ctx, ownerID, accountID, placeID, true)
}

// ActiveChat limits model access to a live place on this exact connection.
func (s *MemoryStore) ActiveChat(ctx context.Context, ownerID, accountID, placeID string) (bool, error) {
	return s.activePlace(ctx, ownerID, accountID, placeID, false)
}

func (s *MemoryStore) activePlace(ctx context.Context, ownerID, accountID, placeID string, channelOnly bool) (bool, error) {
	if !IsID(placeID) || !IsID(accountID) {
		return false, nil
	}
	q := s.db.NewSelect().TableExpr("im_places AS p").
		Join("JOIN im_accounts a ON a.id=p.account_id").
		Where("a.owner_id=? AND a.id=? AND p.id=? AND p.channel_id IS NOT NULL", ownerID, accountID, placeID)
	if channelOnly {
		q = q.Where("NOT p.dm")
	}
	return q.Exists(ctx)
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

// Reuse the owner-only archive of a retired place. A NULL channel cannot
// be attached to a future conversation, even if grants are restored.
func archiveAgentMemory(ctx context.Context, tx bun.Tx, account string) error {
	archive := &IMPlace{ID: NewID(), AccountID: account, Name: "Agent memory (archived)"}
	result, err := tx.NewUpdate().Model((*Memory)(nil)).
		Set("scope_kind=?", MemoryScopeChat).Set("scope_id=?", archive.ID).
		Where("scope_kind=? AND scope_id=?", MemoryScopeIMAgent, account).Exec(ctx)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil || n == 0 {
		return err
	}
	_, err = tx.NewInsert().Model(archive).Value("channel_id", "NULL").Exec(ctx)
	return err
}
