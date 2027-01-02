package store

import (
	"context"
	"errors"

	"github.com/uptrace/bun"
)

type deleteClaimKey struct{}

func reviewSession(ctx context.Context, s *Session) error {
	if s.DeleteClaim != "" && s.DeleteClaim != ctx.Value(deleteClaimKey{}) {
		return ErrRevisionConflict
	}
	return checkReview(ctx, s.Instance, s.EditVersion, s.SetRevision)
}

func reviewRoot(ctx context.Context, tx bun.Tx, id string) error {
	var root Session
	if err := lockRow(ctx, tx, &root, "id=?", id); err != nil {
		return err
	}
	return reviewSession(ctx, &root)
}

// Protected keeps private management chats out of cross-owner operations.
func (s *SessionStore) Protected(ctx context.Context, id string) bool {
	return Protected(ctx, s.db, id)
}

// ClaimDeletion verifies the current tree before stopping live work. Do not
// hold SQL locks while waiting for the workers' final writes.
func (s *SessionStore) ClaimDeletion(ctx context.Context, id string, foreign bool) (context.Context, func(), error) {
	token := NewID()
	err := s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if err := reviewRoot(ctx, tx, id); err != nil {
			return err
		}
		if foreign && Protected(ctx, tx, id) {
			return ErrNotFound
		}
		tree, err := sessionTree(ctx, tx, id)
		if err != nil {
			return err
		}
		res, err := tx.NewUpdate().Model((*Session)(nil)).Set("delete_claim=?", token).Where("id IN (?) AND delete_claim=''", bun.List(tree)).Exec(ctx)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n != int64(len(tree)) {
			return ErrRevisionConflict
		}
		return nil
	})
	if err != nil {
		return ctx, nil, err
	}
	release := func() {
		_, _ = s.db.NewUpdate().Model((*Session)(nil)).Set("delete_claim=''").Where("delete_claim=?", token).Exec(context.WithoutCancel(ctx))
	}
	return context.WithValue(ctx, deleteClaimKey{}, token), release, nil
}

// Invalidate the root's opaque tree token whenever a task attaches or
// disappears, even several levels below the visible session.
func rotateSessionAncestors(ctx context.Context, tx bun.Tx, id string, include bool) error {
	var chain []string
	seen := map[string]bool{}
	for id != "" && !seen[id] {
		seen[id] = true
		if include {
			chain = append(chain, id)
		}
		include = true
		var parents []string
		if err := tx.NewSelect().Model((*Task)(nil)).Column("parent_session_id").Where("child_session_id=?", id).Where(liveParent).Where(liveChild).Scan(ctx, &parents); err != nil {
			return err
		}
		if len(parents) == 0 {
			break
		}
		id = parents[0]
	}
	for i := len(chain) - 1; i >= 0; i-- {
		var parent Session
		err := lockRow(ctx, tx, &parent, "id=?", chain[i])
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			return err
		}
		if parent.DeleteClaim != "" {
			if ctx.Value(deleteClaimKey{}) == parent.DeleteClaim {
				continue
			}
			return ErrRevisionConflict
		}
		if _, err := tx.NewUpdate().Model((*Session)(nil)).Set("set_revision=?", NewID()).Where("id=?", chain[i]).Exec(ctx); err != nil {
			return err
		}
	}
	return nil
}
