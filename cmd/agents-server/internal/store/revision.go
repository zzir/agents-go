package store

import (
	"context"
	"errors"
	"strconv"
	"strings"
)

// Revision identifies a reviewed incarnation. Format it as one string so a
// JavaScript client never rounds the database counter.
type Revision struct {
	ID      string
	Counter int64
}

func (r Revision) String() string {
	if r.ID == "" || r.Counter < 1 {
		return ""
	}
	return r.ID + "." + strconv.FormatInt(r.Counter, 10)
}

// ErrInvalidRevision rejects absent, duplicate or noncanonical input.
var ErrInvalidRevision = errors.New("expected one canonical revision")

// ParseRevision validates all values of one Expected-Revision header.
func ParseRevision(values []string) (Revision, error) {
	if len(values) != 1 {
		return Revision{}, ErrInvalidRevision
	}
	id, version, ok := strings.Cut(values[0], ".")
	n, err := strconv.ParseInt(version, 10, 64)
	r := Revision{id, n}
	if !ok || err != nil || n < 1 || !IsID(id) || id == "00000000-0000-0000-0000-000000000000" || r.String() != values[0] {
		return Revision{}, ErrInvalidRevision
	}
	return r, nil
}

type reviewKey struct{}

// Review travels with the transaction, including nested store calls. It
// grants no access. The target's owner and scope are checked separately.
type Review struct {
	Target Revision
	Set    string
}

// WithReview binds the caller’s precondition to an operation.
func WithReview(ctx context.Context, r Review) context.Context {
	return context.WithValue(ctx, reviewKey{}, r)
}

// Check rejects stale targets and changed cascade membership.
func (r Review) Check(id string, counter int64, set string) error {
	if r.Target.ID != id || r.Target.Counter != counter || r.Set != "" && r.Set != set {
		return ErrRevisionConflict
	}
	return nil
}

func checkReview(ctx context.Context, id string, counter int64, set string) error {
	if r, ok := ctx.Value(reviewKey{}).(Review); ok {
		return r.Check(id, counter, set)
	}
	return nil
}
