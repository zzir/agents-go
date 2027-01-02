package store

import (
	"context"
	"errors"
	"time"

	"github.com/uptrace/bun"
)

// ErrWriterRevoked is deliberately independent of the target's existence.
var ErrWriterRevoked = errors.New("authorization changed, sign in again")

// Writer captures the authenticated principal at request admission. It never
// holds a bearer secret. Internal jobs and the static local user have no token row.
type Writer struct {
	UserID, Role, TokenID string
	AccountVersion        int64
}

type writerKey struct{}

// WithWriter carries the admission snapshot to the store transaction.
func WithWriter(ctx context.Context, w Writer) context.Context {
	return context.WithValue(ctx, writerKey{}, w)
}

func writeTx(ctx context.Context, db bun.IDB, apply func(context.Context, bun.Tx) error) error {
	return db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if err := checkWriter(ctx, tx); err != nil {
			return err
		}
		return apply(ctx, tx)
	})
}

// Lock the account before the credential and retain both through commit.
// A role change followed by a change back still invalidates the request.
func checkWriter(ctx context.Context, tx bun.Tx) error {
	w, ok := ctx.Value(writerKey{}).(Writer)
	if !ok {
		return nil
	}
	if !IsID(w.UserID) || !IsID(w.TokenID) || w.AccountVersion <= 0 {
		return ErrWriterRevoked
	}
	var u User
	if err := shareRow(ctx, tx, &u, "id=?", w.UserID); err != nil {
		return writerError(err)
	}
	if !u.DisabledAt.IsZero() || u.Role != w.Role || u.EditVersion != w.AccountVersion {
		return ErrWriterRevoked
	}
	var t AuthToken
	if err := shareRow(ctx, tx, &t, "id=?", w.TokenID); err != nil {
		return writerError(err)
	}
	if t.UserID != u.ID || t.expired(time.Now().UTC()) {
		return ErrWriterRevoked
	}
	return nil
}

func writerError(err error) error {
	if errors.Is(err, ErrNotFound) {
		return ErrWriterRevoked
	}
	return err
}
