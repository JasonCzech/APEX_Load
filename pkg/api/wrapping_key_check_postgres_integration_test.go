//go:build postgres_integration

package api

import (
	"context"
	"errors"
	"testing"
)

// The start-up wrapping-key check on PostgreSQL: the canary lives in
// app_settings, written insert-if-absent and compare-and-swapped on rebind.
func TestInstallationWrappingKeyCheckPostgres(t *testing.T) {
	store, _, _ := openContentRefreshPostgres(t)
	ctx := context.Background()
	installed, other := testWrappingKey(t, 1, "installed"), testWrappingKey(t, 2, "other")
	if err := verifyInstallationWrappingKey(ctx, store, installed, false); err != nil {
		t.Fatalf("first check: %v", err)
	}
	if err := verifyInstallationWrappingKey(ctx, store, installed, false); err != nil {
		t.Fatalf("same key: %v", err)
	}
	if err := verifyInstallationWrappingKey(ctx, store, other, false); !errors.Is(err, errInstallationWrappingKeyMismatch) {
		t.Fatalf("other key = %v, want a mismatch", err)
	}
	if err := verifyInstallationWrappingKey(ctx, store, other, true); err != nil {
		t.Fatalf("rebind: %v", err)
	}
	if err := verifyInstallationWrappingKey(ctx, store, installed, false); !errors.Is(err, errInstallationWrappingKeyMismatch) {
		t.Fatalf("old key after rebind = %v, want a mismatch", err)
	}
}
