package api

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

type ArchiveRetentionPlanResponse struct {
	GeneratedAt   time.Time                    `json:"generated_at"`
	DryRun        bool                         `json:"dry_run"`
	Candidates    []ArchivePruneCandidate      `json:"candidates"`
	Results       []ArchiveRetentionResult     `json:"results,omitempty"`
	HARCandidates []HARArtifactPruneCandidate  `json:"har_candidates,omitempty"`
	HARResults    []HARArtifactRetentionResult `json:"har_results,omitempty"`
	// Kept lists expired archives retention keeps because they hold the only
	// copy of a run's interval history (interval-row retention pruned the
	// database rows).
	Kept    []ArchiveRetentionKept     `json:"kept,omitempty"`
	Summary ArchiveRetentionRunSummary `json:"summary"`
	// PlanFingerprint identifies the candidate set (archives and HAR artifacts).
	// A client that confirmed a plan sends it back as expected_plan_fingerprint
	// so apply refuses, instead of pruning, when the plan changed in between.
	PlanFingerprint string `json:"plan_fingerprint"`
}

// ArchiveRetentionApplyRequest is the optional body of POST /archives/retention/apply.
type ArchiveRetentionApplyRequest struct {
	// ExpectedPlanFingerprint, when set, must equal the plan_fingerprint of the
	// plan apply computes; otherwise apply prunes nothing and answers 409
	// retention_plan_changed with the current plan.
	ExpectedPlanFingerprint string `json:"expected_plan_fingerprint,omitempty"`
}

// ArchiveRetentionPlanChangedResponse is the 409 body when the confirmed plan is stale.
type ArchiveRetentionPlanChangedResponse struct {
	Error string                       `json:"error"`
	Code  string                       `json:"code"`
	Plan  ArchiveRetentionPlanResponse `json:"plan"`
}

const archiveRetentionPlanChangedCode = "retention_plan_changed"

// archiveRetentionPlanFingerprint hashes the identity of every candidate, order-independent.
func archiveRetentionPlanFingerprint(candidates []ArchivePruneCandidate, harCandidates []HARArtifactPruneCandidate) string {
	lines := make([]string, 0, len(candidates)+len(harCandidates))
	for _, candidate := range candidates {
		lines = append(lines, "archive\x00"+candidate.TestID+"\x00"+candidate.ArchivePath)
	}
	for _, candidate := range harCandidates {
		lines = append(lines, "har\x00"+candidate.Path)
	}
	sort.Strings(lines)
	sum := sha256.Sum256([]byte(strings.Join(lines, "\n")))
	return hex.EncodeToString(sum[:])
}

type ArchiveRetentionResult struct {
	TestID          string `json:"test_id"`
	ArchivePath     string `json:"archive_path"`
	Status          string `json:"status"`
	ComplianceClass string `json:"compliance_class,omitempty"`
	Reason          string `json:"reason,omitempty"`
	Error           string `json:"error,omitempty"`
}

// ArchiveRetentionKept is an expired archive the plan keeps, and why.
type ArchiveRetentionKept struct {
	TestID      string `json:"test_id"`
	ArchivePath string `json:"archive_path"`
	Reason      string `json:"reason"`
}

const (
	envArchiveRetentionIncludePrunedHistory = "APEXLOAD_ARCHIVE_RETENTION_INCLUDE_PRUNED_HISTORY"
	archiveRetentionKeptPrunedHistory       = "kept: interval rows pruned"
	archiveRetentionKeptUnchecked           = "kept: interval row retention could not be checked"
)

// errArchiveKeptPrunedHistory refuses an archive delete, under the run's
// archive commit fence, when the run's interval rows were pruned: the archive
// is then the only copy of its interval history. Interval-row retention takes
// the same fence, so a prune between the retention plan and the delete is
// seen here (the plan's keepPrunedHistoryArchives read is advisory).
// archivePruneBeforeObjectDeleteTestHook, when set by a test, runs just
// before pruneRunArchiveUnderFence's last pruned-history check.
var archivePruneBeforeObjectDeleteTestHook func(testID string)

var errArchiveKeptPrunedHistory = errors.New("archive kept: the run's interval rows were pruned and the archive is their only copy")

// errArchiveKeptUnreadableStamp is errArchiveKeptPrunedHistory when the
// prune stamp could not be read.
var errArchiveKeptUnreadableStamp = fmt.Errorf("%w (%s)", errArchiveKeptPrunedHistory, archiveRetentionKeptUnchecked)

// refuseArchiveDeleteOfPrunedHistory is the fenced re-check: nil when
// APEXLOAD_ARCHIVE_RETENTION_INCLUDE_PRUNED_HISTORY=1, when the run is gone
// (run and project deletes clean up after the durable delete) or not pruned.
// An unreadable stamp also keeps the archive.
func (s *Server) refuseArchiveDeleteOfPrunedHistory(ctx context.Context, testID string) error {
	if s == nil || s.runner == nil || strings.TrimSpace(os.Getenv(envArchiveRetentionIncludePrunedHistory)) == "1" {
		return nil
	}
	prunedAt, err := s.runner.intervalRowsPrunedAt(ctx, testID)
	if err != nil {
		return fmt.Errorf("%w: %v", errArchiveKeptUnreadableStamp, err)
	}
	if prunedAt != nil {
		return errArchiveKeptPrunedHistory
	}
	return nil
}

// keepPrunedHistoryArchives takes out of candidates the archives of runs
// whose interval rows were pruned: the archive is then the only copy of the
// run's interval history. APEXLOAD_ARCHIVE_RETENTION_INCLUDE_PRUNED_HISTORY=1
// deletes them with the rest. A stamp that cannot be read keeps the archive.
func (s *Server) keepPrunedHistoryArchives(ctx context.Context, candidates []ArchivePruneCandidate) ([]ArchivePruneCandidate, []ArchiveRetentionKept) {
	if strings.TrimSpace(os.Getenv(envArchiveRetentionIncludePrunedHistory)) == "1" || s == nil || s.runner == nil {
		return candidates, nil
	}
	remaining := make([]ArchivePruneCandidate, 0, len(candidates))
	var kept []ArchiveRetentionKept
	for _, candidate := range candidates {
		prunedAt, err := s.runner.intervalRowsPrunedAt(ctx, candidate.TestID)
		switch {
		case err != nil:
			kept = append(kept, ArchiveRetentionKept{TestID: candidate.TestID, ArchivePath: candidate.ArchivePath, Reason: archiveRetentionKeptUnchecked})
		case prunedAt != nil:
			kept = append(kept, ArchiveRetentionKept{TestID: candidate.TestID, ArchivePath: candidate.ArchivePath, Reason: archiveRetentionKeptPrunedHistory})
		default:
			remaining = append(remaining, candidate)
		}
	}
	return remaining, kept
}

type ArchiveRetentionRunSummary struct {
	KeptCount         int `json:"kept_count,omitempty"`
	CandidateCount    int `json:"candidate_count"`
	PrunedCount       int `json:"pruned_count"`
	FailedCount       int `json:"failed_count"`
	HARCandidateCount int `json:"har_candidate_count,omitempty"`
	HARPrunedCount    int `json:"har_pruned_count,omitempty"`
	HARFailedCount    int `json:"har_failed_count,omitempty"`
}

type ArchivePruneCandidate struct {
	TestID          string    `json:"test_id"`
	ProjectID       string    `json:"project_id,omitempty"`
	ReleaseID       string    `json:"release_id,omitempty"`
	RunStatus       string    `json:"run_status,omitempty"`
	ArchivePath     string    `json:"archive_path"`
	PolicyName      string    `json:"policy_name,omitempty"`
	ArtifactType    string    `json:"artifact_type"`
	ComplianceClass string    `json:"compliance_class,omitempty"`
	Reason          string    `json:"reason,omitempty"`
	RetentionDays   int       `json:"retention_days"`
	CompletedAt     time.Time `json:"completed_at"`
	ExpiredAt       time.Time `json:"expired_at"`
}

func planArchiveRetentionPrune(now time.Time, settings ArchiveRetentionSettings, tests []*ManagedTest) []ArchivePruneCandidate {
	if !settings.Enabled || len(tests) == 0 {
		return make([]ArchivePruneCandidate, 0)
	}
	settings.Policies = normalizeArchiveRetentionPolicies(settings.Policies)
	if settings.DefaultRetentionDays <= 0 {
		settings.DefaultRetentionDays = defaultSystemSettings(0).ArchiveRetention.DefaultRetentionDays
	}
	candidates := make([]ArchivePruneCandidate, 0)
	for _, test := range tests {
		if test == nil || test.Archive == nil || strings.TrimSpace(test.Archive.ArchivePath) == "" {
			continue
		}
		completedAt := archiveRetentionCompletedAt(test)
		if completedAt.IsZero() {
			continue
		}
		policy := matchingArchiveRetentionPolicy(settings, test)
		retention, ok := checkedDuration(policy.RetentionDays, 24*time.Hour)
		if !ok || retention <= 0 {
			// Invalid legacy settings must fail closed: never turn integer wrap into
			// an immediate destructive prune.
			continue
		}
		expiredAt := completedAt.Add(retention)
		if now.Before(expiredAt) {
			continue
		}
		candidates = append(candidates, ArchivePruneCandidate{
			TestID:          test.ID,
			ProjectID:       test.ProjectID,
			ReleaseID:       test.ReleaseID,
			RunStatus:       test.Status,
			ArchivePath:     test.Archive.ArchivePath,
			PolicyName:      policy.Name,
			ArtifactType:    policy.ArtifactType,
			ComplianceClass: policy.ComplianceClass,
			Reason:          policy.Reason,
			RetentionDays:   policy.RetentionDays,
			CompletedAt:     completedAt,
			ExpiredAt:       expiredAt,
		})
	}
	return candidates
}

func archiveRetentionCompletedAt(test *ManagedTest) time.Time {
	if test == nil {
		return time.Time{}
	}
	if test.Archive != nil && !test.Archive.CompletedAt.IsZero() {
		return test.Archive.CompletedAt
	}
	if test.EndedAt != nil {
		return *test.EndedAt
	}
	return time.Time{}
}

func matchingArchiveRetentionPolicy(settings ArchiveRetentionSettings, test *ManagedTest) ArchiveRetentionPolicy {
	for _, policy := range settings.Policies {
		if archiveRetentionPolicyMatches(policy, test) {
			return policy
		}
	}
	return ArchiveRetentionPolicy{
		Name:            "default",
		ArtifactType:    "bundle",
		ComplianceClass: "standard",
		Reason:          "expired_by_policy",
		RetentionDays:   settings.DefaultRetentionDays,
	}
}

func archiveRetentionPolicyMatches(policy ArchiveRetentionPolicy, test *ManagedTest) bool {
	if test == nil {
		return false
	}
	if policy.ProjectID != "" && policy.ProjectID != test.ProjectID {
		return false
	}
	if policy.ReleaseID != "" && policy.ReleaseID != test.ReleaseID {
		return false
	}
	if policy.RunStatus != "" && !strings.EqualFold(policy.RunStatus, test.Status) {
		return false
	}
	if policy.RunType != "" && policy.RunType != test.ScenarioMode {
		return false
	}
	return true
}

func (s *Server) handlePlanArchiveRetention(w http.ResponseWriter, r *http.Request) {
	now := time.Now().UTC()
	settings, tests := s.archiveDomainService().RetentionInputs()
	candidates, kept := s.keepPrunedHistoryArchives(r.Context(), planArchiveRetentionPrune(now, settings, tests))
	harCandidates := planHARArtifactRetention(now, settings)
	writeJSON(w, http.StatusOK, ArchiveRetentionPlanResponse{
		GeneratedAt:   now,
		DryRun:        true,
		Candidates:    candidates,
		Kept:          kept,
		HARCandidates: harCandidates,
		Summary: ArchiveRetentionRunSummary{
			KeptCount:         len(kept),
			CandidateCount:    len(candidates),
			HARCandidateCount: len(harCandidates),
		},
		PlanFingerprint: archiveRetentionPlanFingerprint(candidates, harCandidates),
	})
}

func (s *Server) handleApplyArchiveRetention(w http.ResponseWriter, r *http.Request) {
	if !s.requirePrimaryExecutionLeader(w) {
		return
	}
	var req ArchiveRetentionApplyRequest
	if !decodeOptionalJSONBodyAllowingUnknownFields(w, r, &req) {
		return
	}
	now := time.Now().UTC()
	archives := s.archiveDomainService()
	settings, tests := archives.RetentionInputs()
	candidates, kept := s.keepPrunedHistoryArchives(r.Context(), planArchiveRetentionPrune(now, settings, tests))
	harCandidates := planHARArtifactRetention(now, settings)
	fingerprint := archiveRetentionPlanFingerprint(candidates, harCandidates)
	if expected := strings.TrimSpace(req.ExpectedPlanFingerprint); expected != "" && expected != fingerprint {
		writeJSON(w, http.StatusConflict, ArchiveRetentionPlanChangedResponse{
			Error: "the retention plan changed since it was confirmed; review the new plan and apply again",
			Code:  archiveRetentionPlanChangedCode,
			Plan: ArchiveRetentionPlanResponse{
				GeneratedAt:   now,
				DryRun:        true,
				Candidates:    candidates,
				Kept:          kept,
				HARCandidates: harCandidates,
				Summary: ArchiveRetentionRunSummary{
					KeptCount:         len(kept),
					CandidateCount:    len(candidates),
					HARCandidateCount: len(harCandidates),
				},
				PlanFingerprint: fingerprint,
			},
		})
		return
	}
	results := make([]ArchiveRetentionResult, 0, len(candidates))
	summary := ArchiveRetentionRunSummary{CandidateCount: len(candidates), KeptCount: len(kept)}
	for _, candidate := range candidates {
		result := ArchiveRetentionResult{
			TestID:          candidate.TestID,
			ArchivePath:     candidate.ArchivePath,
			Status:          "pruned",
			ComplianceClass: candidate.ComplianceClass,
			Reason:          candidate.Reason,
		}
		record, ok, err := archives.GetRetentionArchive(candidate.TestID)
		if err != nil {
			result.Status = "failed"
			result.Error = "load durable archive record: " + err.Error()
			summary.FailedCount++
			results = append(results, result)
			continue
		}
		if !ok && candidate.ArchivePath != "" {
			record = &storage.RunArchiveRecord{TestID: candidate.TestID, ArchivePath: candidate.ArchivePath}
		}
		if err := s.pruneRunArchive(r.Context(), record); errors.Is(err, errArchiveKeptPrunedHistory) {
			// Pruned after the plan: kept, as the plan would have.
			reason := archiveRetentionKeptPrunedHistory
			if errors.Is(err, errArchiveKeptUnreadableStamp) {
				reason = archiveRetentionKeptUnchecked
			}
			kept = append(kept, ArchiveRetentionKept{TestID: candidate.TestID, ArchivePath: candidate.ArchivePath, Reason: reason})
			summary.KeptCount++
			result.Status = "kept"
			result.Reason = reason
		} else if err != nil {
			result.Status = "failed"
			result.Error = err.Error()
			summary.FailedCount++
			s.recordAuditEvent(r, "archive.retention.prune", "failure", "test", candidate.TestID, candidate.ProjectID, archiveRetentionAuditDetails(candidate, result))
		} else {
			summary.PrunedCount++
			s.recordAuditEvent(r, "archive.retention.prune", "success", "test", candidate.TestID, candidate.ProjectID, archiveRetentionAuditDetails(candidate, result))
		}
		results = append(results, result)
	}

	harResults, harPruned, harFailed := applyHARArtifactRetention(harCandidates)
	summary.HARCandidateCount = len(harCandidates)
	summary.HARPrunedCount = harPruned
	summary.HARFailedCount = harFailed
	for i, harResult := range harResults {
		s.recordAuditEvent(r, "archive.retention.har_prune", harResult.Status, "har_artifact", harCandidates[i].Path, "", map[string]any{
			"path":           harCandidates[i].Path,
			"sensitivity":    harCandidates[i].Sensitivity,
			"retention_days": harCandidates[i].RetentionDays,
			"expired_at":     harCandidates[i].ExpiredAt,
			"status":         harResult.Status,
		})
	}

	writeJSON(w, http.StatusOK, ArchiveRetentionPlanResponse{
		GeneratedAt:     now,
		DryRun:          false,
		Candidates:      candidates,
		Results:         results,
		Kept:            kept,
		HARCandidates:   harCandidates,
		HARResults:      harResults,
		Summary:         summary,
		PlanFingerprint: fingerprint,
	})
}

type conditionalRunArchiveMetadataDeleter interface {
	DeleteRunArchiveIfUnchanged(expected *storage.RunArchiveRecord) (bool, error)
}

var errArchivePublicationChanged = errors.New("archive publication changed while retention was pending")

// pruneRunArchive deletes durable object data first, then the local staging
// directory, and finally the database pointer. That ordering prevents a
// metadata-only prune from being undone by ensureArchiveMaterialized.
func (s *Server) pruneRunArchive(ctx context.Context, record *storage.RunArchiveRecord) error {
	if record == nil || strings.TrimSpace(record.TestID) == "" {
		return fmt.Errorf("run archive record is required")
	}
	if s.runner != nil {
		if !s.runner.isPrimaryExecutionLeader() {
			return errNotExecutionLeader
		}
		unlock := s.runner.lockArchiveCommitFence(record.TestID)
		defer unlock()
		operationCtx, cancel := s.runner.archiveOperationContext(ctx)
		defer cancel()
		if err := s.pruneRunArchiveUnderFence(operationCtx, record); err != nil {
			return err
		}
		return s.completeArchiveCleanupIntent(record.TestID)
	}
	if err := s.pruneRunArchiveUnderFence(ctx, record); err != nil {
		return err
	}
	return s.completeArchiveCleanupIntent(record.TestID)
}

func (s *Server) pruneRunArchiveUnderFence(ctx context.Context, record *storage.RunArchiveRecord) error {
	if record == nil || strings.TrimSpace(record.TestID) == "" {
		return fmt.Errorf("run archive record is required")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := s.refuseArchiveDeleteOfPrunedHistory(ctx, record.TestID); err != nil {
		return err
	}
	if s.runner != nil && s.runner.leadership != nil {
		if !s.runner.isPrimaryExecutionLeader() {
			return errNotExecutionLeader
		}
		if checker, ok := s.store.(testSlotDeletePreflightStore); ok && checker != nil {
			res, checkErr := checker.CheckTestDeletionAllowedForSlot(record.TestID, 0)
			if checkErr != nil {
				return fmt.Errorf("verify test slot readiness before archive prune: %w", checkErr)
			}
			if res == storage.LeaseFencedDeleteActive || res == storage.LeaseFencedDeleteFenced {
				return fmt.Errorf("archive %s is owned by an active worker slot", record.TestID)
			}
		}
	}
	if err := s.ensureArchiveCleanupIntent(record); err != nil {
		return err
	}
	deleter, supportsConditionalDelete := s.store.(conditionalRunArchiveMetadataDeleter)
	if s.store != nil && !supportsConditionalDelete {
		return fmt.Errorf("conditional archive metadata deletion is not supported by the configured store")
	}
	if s.runner != nil {
		if !s.runner.isPrimaryExecutionLeader() {
			return errNotExecutionLeader
		}
		// Retention/cleanup is a durable cancellation of any publication that
		// still owns this local source. Delete its intent while holding the same
		// fence before removing objects or the catalog pointer.
		if outbox := s.runner.archiveFinalizationOutbox(); outbox != nil {
			if s.runner.durableExecutionFence {
				if fencedOutbox, ok := outbox.(interface {
					DeleteArchiveFinalizationJobIfLeaseHeld(string, string, string, string) (bool, error)
				}); ok {
					leaseOwner, leaseErr := s.runner.requireCurrentExecutionFenceToken()
					if leaseErr != nil {
						return leaseErr
					}
					deleted, err := fencedOutbox.DeleteArchiveFinalizationJobIfLeaseHeld(record.TestID, "", s.runner.executionLeaseName(), leaseOwner)
					if err != nil {
						return fmt.Errorf("cancel archive finalization before prune: %w", err)
					}
					if !deleted {
						if !s.runner.isPrimaryExecutionLeader() {
							return errNotExecutionLeader
						}
						if pending, getErr := outbox.GetArchiveFinalizationJob(record.TestID); getErr == nil && pending != nil {
							_ = s.completeArchiveCleanupIntent(record.TestID)
							return fmt.Errorf("archive finalization job %s is fenced by an active worker slot", record.TestID)
						} else if getErr != nil && !errors.Is(getErr, sql.ErrNoRows) {
							return fmt.Errorf("check archive finalization job before prune: %w", getErr)
						}
					}
				} else if err := outbox.DeleteArchiveFinalizationJob(record.TestID); err != nil {
					return fmt.Errorf("cancel archive finalization before prune: %w", err)
				}
			} else if err := outbox.DeleteArchiveFinalizationJob(record.TestID); err != nil {
				return fmt.Errorf("cancel archive finalization before prune: %w", err)
			}
		}
		if outbox := s.runner.archiveRefreshOutbox(); outbox != nil {
			if err := outbox.DeleteArchiveRefreshJob(record.TestID); err != nil {
				return fmt.Errorf("cancel archive refresh before prune: %w", err)
			}
		}
	}
	// Once more just before the first irreversible step: the fence is this
	// controller's, so a new leader after an execution-lease handoff may
	// have stamped the run since the check above (its interval-row retention
	// saw no cleanup intent yet). The archive is then kept and the intent
	// written above is withdrawn.
	if hook := archivePruneBeforeObjectDeleteTestHook; hook != nil {
		hook(record.TestID)
	}
	if err := s.refuseArchiveDeleteOfPrunedHistory(ctx, record.TestID); err != nil {
		if errors.Is(err, errArchiveKeptPrunedHistory) {
			if cleanupErr := s.completeArchiveCleanupIntent(record.TestID); cleanupErr != nil {
				return errors.Join(err, cleanupErr)
			}
		}
		return err
	}
	if err := deleteArchiveBackendObjects(ctx, record); err != nil {
		return err
	}
	if err := removeLocalArchiveDirectory(record.ArchivePath); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.runner != nil && !s.runner.isPrimaryExecutionLeader() {
		return errNotExecutionLeader
	}
	if supportsConditionalDelete {
		deleted, err := deleter.DeleteRunArchiveIfUnchanged(record)
		if err != nil {
			return fmt.Errorf("delete archive metadata: %w", err)
		}
		if !deleted {
			current, loadErr := s.store.GetRunArchive(record.TestID)
			if loadErr != nil && !errors.Is(loadErr, sql.ErrNoRows) {
				return fmt.Errorf("confirm archive metadata deletion: %w", loadErr)
			}
			if current != nil || loadErr == nil {
				return errArchivePublicationChanged
			}
		}
	}
	s.archiveReadCaches().forgetRunArchiveCache(record.TestID)
	if s.runner != nil {
		s.runner.mu.Lock()
		delete(s.runner.archives, record.TestID)
		if test := s.runner.tests[record.TestID]; test != nil {
			test.Archive = nil
		}
		s.runner.mu.Unlock()
	}
	return nil
}

func (s *Server) ensureArchiveCleanupIntent(record *storage.RunArchiveRecord) error {
	outbox := s.archiveCleanupOutbox()
	if outbox == nil {
		return fmt.Errorf("archive cleanup durability is not supported by the configured store")
	}
	if existing, err := outbox.GetArchiveCleanupJob(record.TestID); err == nil {
		if !sameRunArchiveRecordVersion(&existing.ArchiveRecord, record, s.store) {
			return errArchivePublicationChanged
		}
		return nil
	} else if !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("load archive cleanup intent: %w", err)
	}
	projectID := storage.DefaultProjectID
	if s.runner == nil || s.runner.testStore == nil {
		return fmt.Errorf("cannot create archive cleanup intent without durable test storage")
	}
	test, err := s.runner.testStore.GetTest(record.TestID)
	if err != nil {
		return fmt.Errorf("load test for archive cleanup intent: %w", err)
	}
	if test != nil {
		projectID = normalizeProjectID(test.ProjectID)
	}
	conditionalOutbox, ok := s.store.(conditionalArchiveCleanupOutbox)
	if !ok {
		return fmt.Errorf("conditional archive cleanup intent is not supported by the configured store")
	}
	copy := *record
	created, err := conditionalOutbox.SaveArchiveCleanupJobIfArchiveUnchanged(&storage.ArchiveCleanupJob{
		TestID: record.TestID, ProjectID: projectID, ArchiveRecord: copy,
	})
	if err != nil {
		return fmt.Errorf("save archive cleanup intent: %w", err)
	}
	if !created {
		return errArchivePublicationChanged
	}
	return nil
}

// A cached record keeps the run's nanosecond clock while PostgreSQL stores
// microseconds, so the publication times compare at metadataStore's precision.
func sameRunArchiveRecordVersion(left, right *storage.RunArchiveRecord, metadataStore any) bool {
	if left == nil || right == nil {
		return false
	}
	return left.TestID == right.TestID &&
		left.RefKey == right.RefKey &&
		left.SchemaVersion == right.SchemaVersion &&
		left.ArchiveBackend == right.ArchiveBackend &&
		left.ArchivePath == right.ArchivePath &&
		left.ManifestPath == right.ManifestPath &&
		left.ManifestSHA256 == right.ManifestSHA256 &&
		left.ArchiveURI == right.ArchiveURI &&
		left.ManifestURI == right.ManifestURI &&
		left.TransactionCount == right.TransactionCount &&
		left.ResourceSampleCount == right.ResourceSampleCount &&
		left.IntervalSummaryCount == right.IntervalSummaryCount &&
		archiveRunTimestampMatches(left.CreatedAt, right.CreatedAt, metadataStore) &&
		archiveRunTimestampMatches(left.CompletedAt, right.CompletedAt, metadataStore)
}

func (s *Server) completeArchiveCleanupIntent(testID string) error {
	outbox := s.archiveCleanupOutbox()
	if outbox == nil {
		return nil
	}
	if err := outbox.DeleteArchiveCleanupJob(testID); err != nil {
		return fmt.Errorf("complete archive cleanup intent: %w", err)
	}
	return nil
}

func archiveRetentionAuditDetails(candidate ArchivePruneCandidate, result ArchiveRetentionResult) map[string]any {
	details := map[string]any{
		"archive_path":     candidate.ArchivePath,
		"project_id":       candidate.ProjectID,
		"release_id":       candidate.ReleaseID,
		"run_status":       candidate.RunStatus,
		"policy_name":      candidate.PolicyName,
		"artifact_type":    candidate.ArtifactType,
		"compliance_class": candidate.ComplianceClass,
		"reason":           candidate.Reason,
		"retention_days":   candidate.RetentionDays,
		"completed_at":     candidate.CompletedAt,
		"expired_at":       candidate.ExpiredAt,
		"retention_status": result.Status,
	}
	if result.Error != "" {
		details["error"] = result.Error
	}
	return details
}
