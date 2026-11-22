package storage

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
)

func TestAdminSupportRequestLifecycleCASAndPruning(t *testing.T) {
	ctx := context.Background()
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "admin-support.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	baseNow := time.Date(2026, 11, 21, 18, 0, 0, 0, time.UTC)

	project := &Project{ID: "proj-sup-1", Name: "Support Project", CreatedAt: baseNow, UpdatedAt: baseNow}
	if err := store.SaveProject(project); err != nil {
		t.Fatalf("SaveProject: %v", err)
	}
	script := &dsl.Script{ID: "scr-sup-1", ProjectID: "proj-sup-1", Name: "Checkout Flow", Protocol: "http"}
	if err := store.SaveScript(script); err != nil {
		t.Fatalf("SaveScript: %v", err)
	}
	run := &TestRecord{
		ID:        "run-sup-1",
		ProjectID: "proj-sup-1",
		Name:      "Checkout Smoke",
		Status:    "FAILED",
		StartTime: baseNow,
	}
	if err := store.SaveTest(run); err != nil {
		t.Fatalf("SaveTest: %v", err)
	}

	req := &AdminSupportRequest{
		ID:                   "sup_001",
		Category:             AdminSupportCategoryBug,
		Severity:             AdminSupportSeverityBlocking,
		Source:               AdminSupportSourceOperatorUI,
		Status:               AdminSupportStatusOpen,
		DeliveryStatus:       AdminSupportDeliveryPending,
		ReporterType:         AdminSupportReporterUser,
		ReporterID:           "usr_1",
		ReporterSubject:      "oidc:jane@corp.example",
		ReporterDisplayName:  "Jane Doe",
		ReporterEmail:        "jane@corp.example",
		ReporterContactNote:  "@jane.doe",
		ProjectID:            "proj-sup-1",
		TestID:               "run-sup-1",
		ScriptID:             "scr-sup-1",
		PageRoute:            "#/test/run-sup-1",
		Title:                "Stop button returns 502",
		Description:          "Clicking Stop returned 502 twice.",
		DiagnosticBundleJSON: `{"schema_version":"apexload.support_bundle.v1"}`,
		CreatedAt:            baseNow,
		UpdatedAt:            baseNow,
	}
	if err := store.CreateAdminSupportRequest(ctx, req); err != nil {
		t.Fatalf("CreateAdminSupportRequest: %v", err)
	}

	// List omits DiagnosticBundleJSON while Get returns it.
	items, total, err := store.ListAdminSupportRequests(ctx, AdminSupportRequestFilter{})
	if err != nil {
		t.Fatalf("ListAdminSupportRequests: %v", err)
	}
	if total != 1 || len(items) != 1 {
		t.Fatalf("ListAdminSupportRequests got total=%d len=%d, want 1", total, len(items))
	}
	if items[0].DiagnosticBundleJSON != "" {
		t.Fatalf("expected ListAdminSupportRequests to omit DiagnosticBundleJSON, got %q", items[0].DiagnosticBundleJSON)
	}

	got, err := store.GetAdminSupportRequest(ctx, "sup_001")
	if err != nil {
		t.Fatalf("GetAdminSupportRequest: %v", err)
	}
	if got.DiagnosticBundleJSON != req.DiagnosticBundleJSON {
		t.Fatalf("DiagnosticBundleJSON = %q, want %q", got.DiagnosticBundleJSON, req.DiagnosticBundleJSON)
	}

	// Delivery claim CAS: initial attempt (expectedAttempts=0) succeeds once.
	claimed, err := store.ClaimAdminSupportRequestDeliveryAttempt(ctx, "sup_001", 0, baseNow, baseNow)
	if err != nil || !claimed {
		t.Fatalf("initial ClaimAdminSupportRequestDeliveryAttempt = (%t, %v), want (true, nil)", claimed, err)
	}
	// Fresh pending attempt (only 5s elapsed < 30s stale threshold) cannot be re-claimed.
	claimedAgain, err := store.ClaimAdminSupportRequestDeliveryAttempt(ctx, "sup_001", 1, baseNow.Add(-25*time.Second), baseNow.Add(5*time.Second))
	if err != nil || claimedAgain {
		t.Fatalf("fresh pending ClaimAdminSupportRequestDeliveryAttempt = (%t, %v), want (false, nil)", claimedAgain, err)
	}
	// Stale pending attempt (>= 30s old) can be claimed for admin Retry.
	retryNow := baseNow.Add(35 * time.Second)
	claimedStale, err := store.ClaimAdminSupportRequestDeliveryAttempt(ctx, "sup_001", 1, retryNow.Add(-30*time.Second), retryNow)
	if err != nil || !claimedStale {
		t.Fatalf("stale pending ClaimAdminSupportRequestDeliveryAttempt = (%t, %v), want (true, nil)", claimedStale, err)
	}
	if err := store.CompleteAdminSupportRequestDeliveryAttempt(ctx, "sup_001", 2, AdminSupportDeliveryAccepted, "", retryNow.Add(time.Second)); err != nil {
		t.Fatalf("CompleteAdminSupportRequestDeliveryAttempt: %v", err)
	}
	// Accepted request cannot be claimed again.
	claimedAccepted, err := store.ClaimAdminSupportRequestDeliveryAttempt(ctx, "sup_001", 2, retryNow, retryNow.Add(time.Minute))
	if err != nil || claimedAccepted {
		t.Fatalf("accepted ClaimAdminSupportRequestDeliveryAttempt = (%t, %v), want (false, nil)", claimedAccepted, err)
	}

	// Status CAS transitions: open -> acknowledged -> resolved -> open, plus 409 conflict & invalid transition.
	ackAt := baseNow.Add(2 * time.Minute)
	updated, matched, err := store.UpdateAdminSupportRequestStatusCAS(ctx, "sup_001", AdminSupportStatusOpen, AdminSupportStatusAcknowledged, "Dana Admin", ackAt)
	if err != nil || !matched || updated.Status != AdminSupportStatusAcknowledged || updated.StatusUpdatedBy != "Dana Admin" {
		t.Fatalf("open->acknowledged CAS = (%+v, %t, %v)", updated, matched, err)
	}
	// Stale expectedStatus ("open" when row is "acknowledged") returns matched=false without error.
	current, matched, err := store.UpdateAdminSupportRequestStatusCAS(ctx, "sup_001", AdminSupportStatusOpen, AdminSupportStatusResolved, "Other Admin", ackAt.Add(time.Second))
	if err != nil || matched || current.Status != AdminSupportStatusAcknowledged {
		t.Fatalf("stale CAS = (%+v, %t, %v), want matched=false status=acknowledged", current, matched, err)
	}
	// Invalid transition acknowledged -> open returns ErrInvalidAdminSupportTransition.
	if _, _, err := store.UpdateAdminSupportRequestStatusCAS(ctx, "sup_001", AdminSupportStatusAcknowledged, AdminSupportStatusOpen, "Dana Admin", ackAt); !errors.Is(err, ErrInvalidAdminSupportTransition) {
		t.Fatalf("invalid transition err = %v, want ErrInvalidAdminSupportTransition", err)
	}

	// ON DELETE SET NULL: deleting script, test, and project preserves the support request and clears FK columns.
	if err := store.DeleteScript("scr-sup-1"); err != nil {
		t.Fatalf("DeleteScript: %v", err)
	}
	if err := store.DeleteTest("run-sup-1"); err != nil {
		t.Fatalf("DeleteTest: %v", err)
	}
	if err := store.DeleteProject("proj-sup-1"); err != nil {
		t.Fatalf("DeleteProject: %v", err)
	}
	survived, err := store.GetAdminSupportRequest(ctx, "sup_001")
	if err != nil {
		t.Fatalf("GetAdminSupportRequest after parent deletes: %v", err)
	}
	if survived.ProjectID != "" || survived.TestID != "" || survived.ScriptID != "" {
		t.Fatalf("expected ON DELETE SET NULL to clear parent FKs, got project=%q test=%q script=%q",
			survived.ProjectID, survived.TestID, survived.ScriptID)
	}
	if !strings.Contains(survived.DiagnosticBundleJSON, "apexload.support_bundle.v1") {
		t.Fatalf("expected diagnostic bundle preserved, got %q", survived.DiagnosticBundleJSON)
	}

	// Pruning: age-prunes resolved rows only, preserving open and acknowledged rows; cap evicts resolved first.
	oldTime := baseNow.Add(-40 * 24 * time.Hour)
	for _, seed := range []*AdminSupportRequest{
		{
			ID: "sup_old_open", Category: AdminSupportCategoryAssistance, Severity: AdminSupportSeverityNormal,
			Source: AdminSupportSourceOperatorUI, Status: AdminSupportStatusOpen, DeliveryStatus: AdminSupportDeliveryAccepted,
			ReporterType: AdminSupportReporterUser, ReporterSubject: "u1", Title: "Old open", Description: "Keep open",
			CreatedAt: oldTime, UpdatedAt: oldTime,
		},
		{
			ID: "sup_old_resolved", Category: AdminSupportCategoryAssistance, Severity: AdminSupportSeverityNormal,
			Source: AdminSupportSourceOperatorUI, Status: AdminSupportStatusResolved, StatusUpdatedAt: &oldTime,
			DeliveryStatus: AdminSupportDeliveryAccepted, ReporterType: AdminSupportReporterUser, ReporterSubject: "u2",
			Title: "Old resolved", Description: "Prune by age", CreatedAt: oldTime, UpdatedAt: oldTime,
		},
		{
			ID: "sup_recent_resolved", Category: AdminSupportCategoryBug, Severity: AdminSupportSeverityHigh,
			Source: AdminSupportSourceOperatorUI, Status: AdminSupportStatusResolved, StatusUpdatedAt: &baseNow,
			DeliveryStatus: AdminSupportDeliveryAccepted, ReporterType: AdminSupportReporterUser, ReporterSubject: "u3",
			Title: "Recent resolved", Description: "Evict first on cap", CreatedAt: baseNow.Add(-time.Hour), UpdatedAt: baseNow,
		},
	} {
		if err := store.CreateAdminSupportRequest(ctx, seed); err != nil {
			t.Fatalf("CreateAdminSupportRequest(%s): %v", seed.ID, err)
		}
	}

	deleted, err := store.PruneAdminSupportRequests(ctx, baseNow.Add(-30*24*time.Hour), 100)
	if err != nil {
		t.Fatalf("PruneAdminSupportRequests(age): %v", err)
	}
	if deleted != 1 {
		t.Fatalf("age prune deleted %d rows, want 1 (sup_old_resolved only)", deleted)
	}
	if _, err := store.GetAdminSupportRequest(ctx, "sup_old_open"); err != nil {
		t.Fatalf("expected old open request to survive age prune: %v", err)
	}
	if _, err := store.GetAdminSupportRequest(ctx, "sup_old_resolved"); !errors.Is(err, ErrAdminSupportRequestNotFound) {
		t.Fatalf("expected old resolved request to be pruned, got err=%v", err)
	}

	// Cap prune down to 2 rows (currently 3 remain: sup_001 [acknowledged], sup_old_open [open], sup_recent_resolved [resolved]).
	// Evicts sup_recent_resolved first even though sup_old_open is older.
	capDeleted, err := store.PruneAdminSupportRequests(ctx, time.Time{}, 2)
	if err != nil {
		t.Fatalf("PruneAdminSupportRequests(cap): %v", err)
	}
	if capDeleted != 1 {
		t.Fatalf("cap prune deleted %d rows, want 1", capDeleted)
	}
	if _, err := store.GetAdminSupportRequest(ctx, "sup_recent_resolved"); !errors.Is(err, ErrAdminSupportRequestNotFound) {
		t.Fatalf("expected resolved row evicted first under cap, got err=%v", err)
	}
	if _, err := store.GetAdminSupportRequest(ctx, "sup_old_open"); err != nil {
		t.Fatalf("expected unresolved row preserved under cap: %v", err)
	}
}

func TestAdminSupportRequestDurableIdempotency(t *testing.T) {
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "admin-support-idem.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	ctx := context.Background()
	now := time.Date(2026, 11, 21, 22, 0, 0, 0, time.UTC)

	// Multiple unkeyed requests coexist cleanly with NULL idempotency_key_hash.
	for _, id := range []string{"sup_unkeyed_1", "sup_unkeyed_2"} {
		createdRecord, created, err := store.CreateOrGetAdminSupportRequest(ctx, &AdminSupportRequest{
			ID:              id,
			Category:        AdminSupportCategoryAssistance,
			Severity:        AdminSupportSeverityNormal,
			Source:          AdminSupportSourceOperatorUI,
			ReporterType:    AdminSupportReporterUser,
			ReporterSubject: "oidc:u1",
			Title:           "Unkeyed " + id,
			Description:     "No Idempotency-Key header",
			CreatedAt:       now,
		})
		if err != nil || !created || createdRecord.ID != id {
			t.Fatalf("CreateOrGetAdminSupportRequest(%s) = (%+v, %v, %v), want created", id, createdRecord, created, err)
		}
	}

	// Mismatched empty/non-empty key and request hashes are rejected.
	if _, _, err := store.CreateOrGetAdminSupportRequest(ctx, &AdminSupportRequest{
		ID:                 "sup_bad_idem",
		Category:           AdminSupportCategoryBug,
		Severity:           AdminSupportSeverityHigh,
		Source:             AdminSupportSourceOperatorUI,
		ReporterType:       AdminSupportReporterUser,
		ReporterSubject:    "oidc:u1",
		Title:              "Bad idempotency",
		Description:        "Missing request digest",
		IdempotencyKeyHash: "hmac-sha256:key-only",
		CreatedAt:          now,
	}); err == nil {
		t.Fatalf("expected validation error when idempotency_request_hash is missing")
	}

	// Keyed insert succeeds once, replays on matching digest, and returns ErrAdminSupportIdempotencyConflict on mismatch.
	first, created, err := store.CreateOrGetAdminSupportRequest(ctx, &AdminSupportRequest{
		ID:                     "sup_keyed_1",
		Category:               AdminSupportCategoryBug,
		Severity:               AdminSupportSeverityBlocking,
		Source:                 AdminSupportSourceOperatorUI,
		ReporterType:           AdminSupportReporterUser,
		ReporterSubject:        "oidc:u1",
		Title:                  "Keyed bug report",
		Description:            "Exact first body",
		DiagnosticBundleJSON:   `{"truncation_notes":["bundle_trimmed_to_64kib"]}`,
		IdempotencyKeyHash:     "hmac-sha256:key-abc",
		IdempotencyRequestHash: "hmac-sha256:req-v1",
		CreatedAt:              now,
	})
	if err != nil || !created || first.ID != "sup_keyed_1" {
		t.Fatalf("first keyed CreateOrGetAdminSupportRequest = (%+v, %v, %v)", first, created, err)
	}

	lookedUp, err := store.GetAdminSupportRequestByIdempotencyKey(ctx, "hmac-sha256:key-abc")
	if err != nil || lookedUp.ID != "sup_keyed_1" || lookedUp.IdempotencyRequestHash != "hmac-sha256:req-v1" {
		t.Fatalf("GetAdminSupportRequestByIdempotencyKey = (%+v, %v)", lookedUp, err)
	}

	replayed, created, err := store.CreateOrGetAdminSupportRequest(ctx, &AdminSupportRequest{
		ID:                     "sup_keyed_duplicate_candidate",
		Category:               AdminSupportCategoryBug,
		Severity:               AdminSupportSeverityBlocking,
		Source:                 AdminSupportSourceOperatorUI,
		ReporterType:           AdminSupportReporterUser,
		ReporterSubject:        "oidc:u1",
		Title:                  "Keyed bug report",
		Description:            "Exact first body",
		IdempotencyKeyHash:     "hmac-sha256:key-abc",
		IdempotencyRequestHash: "hmac-sha256:req-v1",
		CreatedAt:              now.Add(time.Minute),
	})
	if err != nil || created || replayed.ID != "sup_keyed_1" {
		t.Fatalf("replay CreateOrGetAdminSupportRequest = (%+v, %v, %v), want existing sup_keyed_1", replayed, created, err)
	}

	if _, _, err := store.CreateOrGetAdminSupportRequest(ctx, &AdminSupportRequest{
		ID:                     "sup_keyed_conflict",
		Category:               AdminSupportCategoryBug,
		Severity:               AdminSupportSeverityBlocking,
		Source:                 AdminSupportSourceOperatorUI,
		ReporterType:           AdminSupportReporterUser,
		ReporterSubject:        "oidc:u1",
		Title:                  "Mutated title",
		Description:            "Mutated body",
		IdempotencyKeyHash:     "hmac-sha256:key-abc",
		IdempotencyRequestHash: "hmac-sha256:req-v2",
		CreatedAt:              now.Add(2 * time.Minute),
	}); !errors.Is(err, ErrAdminSupportIdempotencyConflict) {
		t.Fatalf("conflicting digest error = %v, want ErrAdminSupportIdempotencyConflict", err)
	}
}
