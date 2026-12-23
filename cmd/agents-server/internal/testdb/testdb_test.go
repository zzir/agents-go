package testdb

import (
	"context"
	"errors"
	"testing"
)

func TestCleanupWaitsForBorrowedTransaction(t *testing.T) {
	db := New(t)
	tx, err := db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	// A cancelled wait makes an outstanding transaction observable without a sleep.
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := closeAndDrain(ctx, db); !errors.Is(err, context.Canceled) {
		t.Errorf("cleanup with a live transaction = %v, want a cancelled wait", err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	if err := closeAndDrain(ctx, db); err != nil {
		t.Fatalf("no outstanding transactions: %v", err)
	}
}
