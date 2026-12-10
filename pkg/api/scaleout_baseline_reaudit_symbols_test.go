package api

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

// SO-63 unit tests that use symbols introduced by the fix.

// SO-63: a deferred start shows a plain user-facing reason, never the internal
// "pending test promotion deferred:" prefix or raw error text.
func TestReauditSO63DeferralReasonsArePlain(t *testing.T) {
	cases := map[string]string{
		errNoUsableGenerator.Error():                                  pendingNoUsableGeneratorReason,
		(&noUsableGeneratorError{targets: 2, generation: 7}).Error():  pendingNoUsableGeneratorReason,
		storage.ErrDeploymentLeaseActive.Error():                      pendingDeploymentLeaseReason,
		"re-queuing scheduled run after remote worker handoff":        pendingPromotionDeferredReason,
		"dial tcp 10.0.0.4:8443: connect: connection refused":         pendingPromotionDeferredReason,
		"waiting for controller capacity":                             "waiting for controller capacity",
		"waiting for peak pod capacity: primary slot 0 at capacity":   "waiting for peak pod capacity: primary slot 0 at capacity",
		pendingSecretRequirementsReasonPrefix + " secret db is unset": pendingSecretRequirementsReasonPrefix + " secret db is unset",
	}
	for in, want := range cases {
		got := formatPendingPromotionDeferralReason("t-so63", in)
		if got != want {
			t.Errorf("formatPendingPromotionDeferralReason(%q) = %q, want %q", in, got, want)
		}
		if strings.Contains(got, "deferred:") {
			t.Errorf("reason %q carries the internal deferral prefix", got)
		}
		if formatPendingPromotionDeferralReason("t-so63", got) != got {
			t.Errorf("formatPendingPromotionDeferralReason is not idempotent for %q", got)
		}
	}
	quota := map[string]string{
		"global_concurrency":  "waiting for a global test slot",
		"project_concurrency": "waiting for a project test slot",
		"project_vusers":      "waiting for project VUser capacity",
		"pool_concurrency":    "waiting for a pool test slot",
		"pool_vusers":         "waiting for pool VUser capacity",
	}
	for scope, want := range quota {
		got := pendingQuotaDeferralReason(&storage.TestQuotaExceededError{Scope: scope, Reason: `project "p" VUser limit (10) exceeded (current 9 + additional 4)`})
		if got != want {
			t.Errorf("pendingQuotaDeferralReason(%s) = %q, want %q", scope, got, want)
		}
		if pendingPromotionReasonMustRemainVisible(got) {
			t.Errorf("quota reason %q must not be sticky/durable", got)
		}
	}
}

// SO-63: a quota-ledger refusal is a plain, unprotected reason: the queue
// projection replaces it with the current block when one exists (the cause
// changed), and shows it, instead of "ready", only while no block exists.
func TestReauditSO63PendingReasonRefreshesWhenCauseChanges(t *testing.T) {
	tr := NewTestRunner(1, NewHub(), nil)
	tr.scaleOutEnabled = false
	now := time.Now().UTC()
	pending := &ManagedTest{ID: "t-pending", ProjectID: storage.DefaultProjectID, Status: "PENDING", CreatedAt: now,
		PendingReason: "waiting for project VUser capacity", promotionQuotaDeferralReason: "waiting for project VUser capacity"}
	evidence := map[*ManagedTest]projectQuotaEvidence{pending: {loaded: true, projectID: storage.DefaultProjectID}}
	tr.mu.Lock()
	tr.tests["t-running"] = &ManagedTest{ID: "t-running", ProjectID: storage.DefaultProjectID, Status: "RUNNING", CreatedAt: now}
	tr.tests[pending.ID] = pending
	tr.refreshPendingQueueMetadataWithTimeslotsLocked(now, nil, nil, evidence)
	got := pending.PendingReason
	tr.mu.Unlock()
	if !strings.HasPrefix(got, "waiting for a global test slot") {
		t.Fatalf("PendingReason = %q, want the current block (global test slot) to replace the earlier quota refusal", got)
	}

	tr.mu.Lock()
	delete(tr.tests, "t-running")
	tr.refreshPendingQueueMetadataWithTimeslotsLocked(now, nil, nil, evidence)
	got = pending.PendingReason
	tr.mu.Unlock()
	if got != "waiting for project VUser capacity" {
		t.Fatalf("PendingReason = %q, want the last quota-ledger refusal while no in-memory block exists", got)
	}

	tr.mu.Lock()
	pending.Status = "RUNNING"
	tr.refreshPendingQueueMetadataWithTimeslotsLocked(now, nil, nil, evidence)
	memo := pending.promotionQuotaDeferralReason
	tr.mu.Unlock()
	if memo != "" {
		t.Fatalf("promotionQuotaDeferralReason = %q after the run left PENDING, want cleared", memo)
	}
}

// F3: with scale-out off the queue projection keeps the baseline order: a
// current block replaces an earlier protected promotion reason; once the
// block clears, the protected reason stays instead of "ready".
func TestReauditF3FlagOffCurrentBlockOutranksProtectedReason(t *testing.T) {
	tr := NewTestRunner(1, NewHub(), nil)
	tr.scaleOutEnabled = false
	now := time.Now().UTC()
	pending := &ManagedTest{ID: "t-pending", ProjectID: storage.DefaultProjectID, Status: "PENDING", CreatedAt: now,
		PendingReason: pendingDeploymentLeaseReason}
	evidence := map[*ManagedTest]projectQuotaEvidence{pending: {loaded: true, projectID: storage.DefaultProjectID}}
	tr.mu.Lock()
	tr.tests["t-running"] = &ManagedTest{ID: "t-running", ProjectID: storage.DefaultProjectID, Status: "RUNNING", CreatedAt: now}
	tr.tests[pending.ID] = pending
	tr.refreshPendingQueueMetadataWithTimeslotsLocked(now, nil, nil, evidence)
	got := pending.PendingReason
	tr.mu.Unlock()
	if !strings.HasPrefix(got, "waiting for a global test slot") {
		t.Fatalf("PendingReason = %q, want the current block to replace the protected reason (baseline order)", got)
	}

	pending.PendingReason = pendingDeploymentLeaseReason
	tr.mu.Lock()
	delete(tr.tests, "t-running")
	tr.refreshPendingQueueMetadataWithTimeslotsLocked(now, nil, nil, evidence)
	got = pending.PendingReason
	tr.mu.Unlock()
	if got != pendingDeploymentLeaseReason {
		t.Fatalf("PendingReason = %q, want the protected reason kept while no block exists", got)
	}
}

// F4: a deferral whose cause is not shown to users logs that cause at Warn
// with the test ID, and the shown reason does not promise a retry.
func TestReauditF4DeferralCauseIsLoggedWithTestID(t *testing.T) {
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelInfo})))
	t.Cleanup(func() { slog.SetDefault(prev) })

	got := formatPendingPromotionDeferralReason("t-f4", "dial tcp 10.0.0.4:8443: connect: connection refused")
	if strings.Contains(got, "10.0.0.4") || strings.Contains(strings.ToLower(got), "retry") {
		t.Fatalf("reason %q shows raw error text or promises a retry", got)
	}
	logged := buf.String()
	if !strings.Contains(logged, "level=WARN") || !strings.Contains(logged, "test_id=t-f4") || !strings.Contains(logged, "connection refused") {
		t.Fatalf("deferral cause not logged at Warn with the test ID: %q", logged)
	}
}
