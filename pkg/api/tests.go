package api

// Test-record management: lookups (get/list/filter/by-context), run-comparison
// baseline selection and pinning, archive-record access, and delete. This is
// the read/manage side of tests; the execution lifecycle (StartTest, etc.)
// stays in runner.go. Extracted from the runner.go god-file.

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/protocol"
	"github.com/jasonczech/apexload/pkg/storage"
)

func (tr *TestRunner) GetTest(id string) (*ManagedTest, bool) {
	test, ok := tr.getTestSnapshot(id, true)
	tr.attachTerminalArchiveCatalog(test)
	tr.attachRunArchiveFailure(test)
	tr.attachRunArchiveRecovery(test)
	return test, ok
}

func (tr *TestRunner) GetTestSummary(id string) (*ManagedTest, bool) {
	test, ok := tr.getTestSnapshot(id, false)
	tr.attachTerminalArchiveCatalog(test)
	tr.attachRunArchiveFailure(test)
	tr.attachRunArchiveRecovery(test)
	return test, ok
}

// GetTestMetricsWindow returns the normal serialization-safe test summary plus
// only the requested metrics window. Live history is selected before cloning,
// so a small dashboard window does not copy the controller's complete retained
// history while holding tr.mu.
func (tr *TestRunner) GetTestMetricsWindow(id string, since *time.Time, limit int) (*ManagedTest, bool) {
	test, ok, err := tr.GetTestMetricsWindowContext(context.Background(), id, since, limit)
	if err != nil {
		slog.Warn("failed to load terminal test history", "test_id", id, "error", err)
	}
	return test, ok
}

// GetTestMetricsWindowContext is GetTestMetricsWindow for request handlers:
// a run whose interval rows retention removed and whose archive cannot be
// read returns errIntervalHistoryUnavailable instead of an empty history.
func (tr *TestRunner) GetTestMetricsWindowContext(ctx context.Context, id string, since *time.Time, limit int) (*ManagedTest, bool, error) {
	test, ok := tr.getTestSnapshot(id, false)
	if !ok {
		return nil, false, nil
	}

	tr.mu.RLock()
	canonical := tr.tests[test.ID]
	canonicalMatches := sameStoredTestHistoryIdentity(canonical, test)
	if canonicalMatches && (isTerminalTestStatus(test.Status) || tr.isAdmittedOwnerOfSlot(managedTestEffectiveOwnerSlot(test))) {
		selected := selectLiveMetricsHistory(canonical.History, since, limit)
		test.History = cloneLiveMetricsHistory(selected)
		test.LiveMetrics = cloneRunLiveMetrics(canonical)
	}
	tr.mu.RUnlock()

	// Terminal canonical records retain only their compact tail. When a bounded
	// history window is requested, ask persistence for at most that many points
	// instead of hydrating the runner-wide maximum and trimming it afterward.
	if isTerminalTestStatus(test.Status) && tr.historyStore != nil && (limit > 0 || !canonicalMatches) {
		loaded := &ManagedTest{ID: test.ID}
		if err := tr.loadStoredTestHistoryLimitContext(ctx, loaded, limit); errors.Is(err, errIntervalHistoryUnavailable) {
			return nil, true, err
		} else if err == nil {
			// A prior execution handle may remain attached for teardown. Its
			// replacement's current point must come from durable history too,
			// independently of the caller's since filter for historical points.
			if test.LiveMetrics == nil {
				test.LiveMetrics = loaded.LiveMetrics
				test.LiveMetrics = cloneRunLiveMetrics(test)
			}
			merged := mergeStoredHistoryWithCanonicalTail(loaded.History, test.LiveMetrics)
			test.History = cloneLiveMetricsHistory(selectLiveMetricsHistory(merged, since, limit))
		}
	} else if isTerminalTestStatus(test.Status) && tr.historyStore != nil {
		// An unbounded request keeps the endpoint's historical contract. Loading the
		// full terminal series is intentional here; unlike bounded dashboard polls,
		// the caller explicitly omitted a limit.
		if err := tr.attachStoredTerminalHistoryContext(ctx, test); errors.Is(err, errIntervalHistoryUnavailable) {
			return nil, true, err
		}
		test.History = selectLiveMetricsHistory(test.History, since, 0)
	} else if !isTerminalTestStatus(test.Status) && (!canonicalMatches || (!tr.isAdmittedOwnerOfSlot(managedTestEffectiveOwnerSlot(test)) && len(test.History) == 0)) {
		tr.mu.RLock()
		liveStore := tr.liveState
		tr.mu.RUnlock()
		gotLiveSnapshot := false
		if liveStore != nil {
			if snap, snapErr := liveStore.GetRunSnapshot(ctx, test.ID); snapErr == nil && snap != nil && snap.LiveMetrics != nil {
				test.LiveMetrics = cloneLiveMetrics(snap.LiveMetrics)
				gotLiveSnapshot = true
			}
		}
		if tr.historyStore != nil {
			loaded := &ManagedTest{ID: test.ID}
			var loadErr error
			if limit > 0 {
				loadErr = tr.loadStoredTestHistoryLimitContext(ctx, loaded, limit)
			} else {
				tr.loadStoredTestHistory(loaded)
			}
			if errors.Is(loadErr, errIntervalHistoryUnavailable) {
				return nil, true, loadErr
			}
			if loadErr == nil {
				if !gotLiveSnapshot && loaded.LiveMetrics != nil &&
					(test.LiveMetrics == nil || loaded.LiveMetrics.Timestamp.After(test.LiveMetrics.Timestamp)) {
					test.LiveMetrics = cloneLiveMetrics(loaded.LiveMetrics)
				}
				merged := mergeStoredHistoryWithCanonicalTail(loaded.History, test.LiveMetrics)
				test.History = cloneLiveMetricsHistory(selectLiveMetricsHistory(merged, since, limit))
			}
		}
	}
	tr.attachTerminalArchiveCatalog(test)
	tr.attachRunArchiveFailure(test)
	tr.attachRunArchiveRecovery(test)
	scrubber := newManagedTestTelemetryTextScrubber(test)
	if test.LiveMetrics != nil {
		scrubLiveTelemetry(test.LiveMetrics, scrubber)
	}
	for i := range test.History {
		scrubLiveTelemetry(test.History[i], scrubber)
	}
	return test, true, nil
}

func timePtrEqualMicro(a, b *time.Time) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	return a.UTC().Truncate(time.Microsecond).Equal(b.UTC().Truncate(time.Microsecond))
}

func stringPtrEqual(a, b *string) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func cachedRunMetadataStale(current *ManagedTest, record *storage.TestRecord) bool {
	if current == nil || record == nil {
		return true
	}
	return current.Name != record.Name ||
		current.RefKey != record.RefKey ||
		current.ProjectID != normalizeProjectID(record.ProjectID) ||
		!stringPtrEqual(current.FolderID, record.FolderID) ||
		current.BaselinePinned != record.BaselinePinned ||
		!timePtrEqualMicro(current.BaselinePinnedAt, record.BaselinePinnedAt)
}

func cachedRunPlacementStale(current *ManagedTest, record *storage.TestRecord) bool {
	if current == nil || record == nil {
		return true
	}
	return managedTestEffectivePlacementState(current) != recordEffectivePlacementState(record) ||
		current.intendedSlot != record.IntendedSlot ||
		current.grantSlot != record.GrantSlot ||
		current.grantOwnerID != record.GrantOwnerID ||
		current.grantGeneration != record.GrantGeneration ||
		current.grantID != record.GrantID ||
		current.reservedVUsers != record.ReservedVUsers ||
		!timePtrEqualMicro(current.CapacityWindowEndAt, record.CapacityWindowEndAt)
}

func foreignSlotCachedTestConfigStale(current *ManagedTest, record *storage.TestRecord) bool {
	if current == nil || record == nil {
		return true
	}
	// Detect live goal, group-target, or runtime-setting mutations on the
	// owning controller (e.g. PATCH /tests/{id}/goal-targets or VUser-neutral
	// adjustments) that do not alter Status, TotalVUsers, Duration, metadata, or placement.
	curGoalsJSON, _ := json.Marshal(current.GoalConfig)
	recGoalsJSON, _ := json.Marshal(decodeStoredGoalConfig(record.GoalConfig))
	if !bytes.Equal(curGoalsJSON, recGoalsJSON) {
		return true
	}
	if record.Groups != nil {
		curGroupsJSON, _ := json.Marshal(current.Groups)
		decodedGroups := decodeStoredGroups(record.Groups)
		recGroupsJSON, _ := json.Marshal(decodedGroups)
		if !bytes.Equal(curGroupsJSON, recGroupsJSON) || len(current.Groups) != len(decodedGroups) {
			return true
		}
		for i := range current.Groups {
			curOverridesJSON, _ := json.Marshal(current.Groups[i].ParameterOverrides)
			recOverridesJSON, _ := json.Marshal(decodedGroups[i].ParameterOverrides)
			if !bytes.Equal(curOverridesJSON, recOverridesJSON) {
				return true
			}
			if !current.runtimeSnapshotRepairRequired {
				if decodedGroups[i].script != nil {
					curScriptJSON, _ := json.Marshal(current.Groups[i].script)
					recScriptJSON, _ := json.Marshal(decodedGroups[i].script)
					if !bytes.Equal(curScriptJSON, recScriptJSON) {
						return true
					}
				}
				if decodedGroups[i].baseScript != nil {
					curBaseJSON, _ := json.Marshal(current.Groups[i].baseScript)
					recBaseJSON, _ := json.Marshal(decodedGroups[i].baseScript)
					if !bytes.Equal(curBaseJSON, recBaseJSON) {
						return true
					}
				}
			}
		}
	}
	recRuntime, _, decodeErr := decodeStoredRuntimeSettingsChecked(record.RuntimeSettings)
	if decodeErr == nil {
		curRuntimeJSON, _ := json.Marshal(current.RuntimeSettings)
		recRuntimeJSON, _ := json.Marshal(recRuntime)
		if !bytes.Equal(curRuntimeJSON, recRuntimeJSON) {
			return true
		}
	} else if current.storedRuntimeSettingsError == "" {
		return true
	}
	return false
}

func foreignSlotCachedTestStale(current *ManagedTest, record *storage.TestRecord) bool {
	if current == nil || record == nil {
		return true
	}
	if cachedRunMetadataStale(current, record) ||
		cachedRunPlacementStale(current, record) ||
		current.Status != record.Status ||
		!timePtrEqualMicro(current.EndedAt, record.EndTime) ||
		!timePtrEqualMicro(current.StartedAt, record.StartedAt) ||
		!timePtrEqualMicro(current.PausedAt, record.PausedAt) ||
		!timePtrEqualMicro(current.ScheduledStartAt, record.ScheduledStartAt) ||
		!timePtrEqualMicro(current.StopAt, record.StopAt) ||
		current.CumulativePause != time.Duration(record.CumulativePause) ||
		current.Error != record.Error ||
		current.executionSlot != record.ExecutionSlot ||
		current.TotalVUsers != record.TotalVUsers ||
		current.Duration != time.Duration(record.Duration) {
		return true
	}
	return foreignSlotCachedTestConfigStale(current, record)
}

func terminalOwnSlotMetadataStale(current *ManagedTest, record *storage.TestRecord) bool {
	return current != nil && record != nil &&
		isTerminalTestStatus(current.Status) &&
		isTerminalTestStatus(record.Status) &&
		(cachedRunMetadataStale(current, record) || cachedRunPlacementStale(current, record))
}

func ownSlotNonRunningPlacementStale(current *ManagedTest, record *storage.TestRecord) bool {
	if current != nil && record != nil &&
		current.pendingScriptShakeoutOutcome != nil &&
		strings.EqualFold(strings.TrimSpace(current.Status), "SHAKEOUT") &&
		strings.EqualFold(strings.TrimSpace(record.Status), "SHAKEOUT") {
		return false
	}
	return current != nil && record != nil &&
		current.cancel == nil && current.executionCtx == nil &&
		current.passiveOperationToken == "" && strings.TrimSpace(current.inFlightGrantToken) == "" &&
		(cachedRunPlacementStale(current, record) ||
			current.executionSlot != record.ExecutionSlot ||
			current.durableExecutionGeneration != record.ExecutionGeneration ||
			(current.Status != record.Status &&
				(isTerminalTestStatus(record.Status) || (isPreExecutionTestStatus(current.Status) && isPreExecutionTestStatus(record.Status)))) ||
			(isPreExecutionTestStatus(current.Status) && isPreExecutionTestStatus(record.Status) && foreignSlotCachedTestConfigStale(current, record)))
}

func (tr *TestRunner) populateForeignActiveLiveMetrics(managed *ManagedTest, includeHistory bool) {
	if tr == nil || managed == nil || isTerminalTestStatus(managed.Status) || tr.isAdmittedOwnerOfSlot(managedTestEffectiveOwnerSlot(managed)) {
		return
	}
	tr.mu.RLock()
	liveStore := tr.liveState
	tr.mu.RUnlock()
	gotLiveSnapshot := false
	if liveStore != nil {
		if snap, snapErr := liveStore.GetRunSnapshot(context.Background(), managed.ID); snapErr == nil && snap != nil && snap.LiveMetrics != nil {
			managed.LiveMetrics = cloneLiveMetrics(snap.LiveMetrics)
			gotLiveSnapshot = true
		}
	}
	if !gotLiveSnapshot && !includeHistory && tr.historyStore != nil {
		latest := &ManagedTest{ID: managed.ID}
		if loadErr := tr.loadStoredTestHistoryLimitContext(context.Background(), latest, 1); loadErr == nil && latest.LiveMetrics != nil &&
			(managed.LiveMetrics == nil || latest.LiveMetrics.Timestamp.After(managed.LiveMetrics.Timestamp)) {
			managed.LiveMetrics = cloneLiveMetrics(latest.LiveMetrics)
		}
	}
}

func (tr *TestRunner) getTestSnapshot(id string, includeHistory bool) (*ManagedTest, bool) {
	tr.refreshTestsForHARead()
	tr.refreshReadMetadataForTest(id)
	tr.mu.RLock()
	resolvedID := tr.resolveRefKeyLocked(id)
	t, ok := tr.tests[resolvedID]
	// A follower's full-map refresh is intentionally throttled. During that
	// window another replica can delete and recreate the same ID in a different
	// project, so a cached hit is not a sufficient authorization identity. HA
	// single-object reads revalidate the one durable row below; list reads keep
	// using the bounded snapshot refresh and do not regain the former N+1 scan.
	if ok && (!tr.hasExecutionPeers() || tr.testStore == nil) {
		cloned := tr.cloneTestSnapshotLocked(t, includeHistory)
		tr.mu.RUnlock()
		if includeHistory {
			tr.attachStoredTerminalHistory(cloned)
		}
		return cloned, true
	}
	tr.mu.RUnlock()
	// HA reads may land on a replica that has not yet observed a test created by
	// another replica. Fall back to the shared durable store instead of returning
	// a replica-local false 404.
	if tr.testStore == nil {
		return nil, false
	}
	readSeq := tr.grantStateSeq.Load()
	record, err := tr.testStore.GetTest(resolvedID)
	if err != nil || record == nil {
		return nil, false
	}
	if tr.hasExecutionPeers() {
		tr.mu.Lock()
		current := tr.tests[record.ID]
		ownedSlot := tr.ownsExecutionSlot(recordEffectiveOwnerSlot(record))
		preGrantRead := current != nil && sameStoredTestIdentity(current, record) && !isTerminalTestStatus(record.Status) &&
			(current.inFlightGrantReservationVUsers > 0 || strings.TrimSpace(current.inFlightGrantToken) != "" || current.passiveOperationToken != "" || stalePreGrantStoredTestRead(current, record, readSeq))
		stale := !preGrantRead && ((!ownedSlot && foreignSlotCachedTestStale(current, record)) || (ownedSlot && (terminalOwnSlotMetadataStale(current, record) || ownSlotNonRunningPlacementStale(current, record))))
		if same := sameStoredTestIdentity(current, record); (same && !stale) || cachedRunOutranksStoredReadForSlotWithReadSeq(current, record, ownedSlot, readSeq) {
			bindingChanged := same && !preGrantRead && applyStoredCapacityBindingLocked(current, record)
			if same && !preGrantRead && !stringPtrEqual(current.FolderID, record.FolderID) {
				current.FolderID = cloneStringPtr(record.FolderID)
			}
			cloned := tr.cloneTestSnapshotLocked(current, includeHistory)
			tr.mu.Unlock()
			if includeHistory {
				tr.attachStoredTerminalHistory(cloned)
			}
			tr.populateForeignActiveLiveMetrics(cloned, includeHistory)
			if bindingChanged {
				tr.broadcastCapacityBindingUpdated(cloned)
			}
			return cloned, true
		}
		tr.mu.Unlock()
	}
	managed := managedTestFromRecord(record)
	if qMap := tr.loadActiveQuotaReservationsForRecords([]*storage.TestRecord{record}); qMap != nil {
		applyQuotaReservationSnapshotToManagedTest(managed, qMap[record.ID])
	}
	if isTerminalTestStatus(managed.Status) {
		trimTerminalManagedTestRuntime(managed)
	} else if err := tr.restoreManagedTestRuntimeAndRepair(managed); err != nil {
		managed.runtimeHydrationError = err.Error()
		slog.Error("failed to restore test runtime during durable read", "test_id", managed.ID, "error", err)
	}
	// A finished run's stored summary costs no read, so it is applied whether
	// or not history was asked for.
	if isTerminalTestStatus(managed.Status) {
		trimTerminalManagedTestRuntime(managed)
		tr.loadStoredTerminalTestSummary(managed)
	} else if includeHistory {
		tr.loadStoredTestHistory(managed)
	}
	// Do not publish an archive pointer until the durable identity has won the
	// final cache race below. loadStoredTestArchive writes tr.archives eagerly and
	// could otherwise attach the recreated row's archive to a stale live handle.
	if archive, found, loadErr := tr.loadRunArchiveFromStore(managed.ID); loadErr != nil {
		slog.Warn("failed to load stored test archive during durable read", "test_id", managed.ID, "error", loadErr)
	} else if found && storedArchiveCatalogAvailable(archive) {
		managed.Archive = archive
	}
	tr.mu.Lock()
	current := tr.tests[managed.ID]
	canonical := managed
	bindingChanged := false
	ownerSlotChanged := false
	ownedRecordSlot := tr.ownsExecutionSlot(record.ExecutionSlot)
	ownedSlot := tr.ownsExecutionSlot(recordEffectiveOwnerSlot(record))
	preGrantRead := current != nil && sameStoredTestIdentity(current, record) && !isTerminalTestStatus(record.Status) &&
		(current.inFlightGrantReservationVUsers > 0 || strings.TrimSpace(current.inFlightGrantToken) != "" || current.passiveOperationToken != "" || stalePreGrantStoredTestRead(current, record, readSeq))
	stale := !preGrantRead && ((!ownedSlot && foreignSlotCachedTestStale(current, record)) || (ownedSlot && (terminalOwnSlotMetadataStale(current, record) || ownSlotNonRunningPlacementStale(current, record))))
	if same := sameStoredTestIdentity(current, record); (same && !stale) || cachedRunOutranksStoredReadForSlotWithReadSeq(current, record, ownedSlot, readSeq) {
		canonical = current
		bindingChanged = same && !preGrantRead && applyStoredCapacityBindingLocked(current, record)
		if same && !preGrantRead && !stringPtrEqual(current.FolderID, record.FolderID) {
			current.FolderID = cloneStringPtr(record.FolderID)
		}
	} else if current == nil || (current.cancel == nil && current.executionCtx == nil && current.passiveOperationToken == "" && strings.TrimSpace(current.inFlightGrantToken) == "" && (!ownedRecordSlot || !runAdoptionPassInFlightLocked(current))) {
		prevOwnerSlot := -1
		prevStatus, prevSlot, prevDurGen, prevPS, prevGrantID := "", -1, uint64(0), "", ""
		if current != nil {
			prevStatus = current.Status
			prevSlot = current.executionSlot
			prevDurGen = current.durableExecutionGeneration
			prevPS = managedTestEffectivePlacementState(current)
			prevGrantID = current.grantID
			preserveLastGrantIDLocked(managed, current, record)
			prevOwnerSlot = managedTestEffectiveOwnerSlot(current)
			tr.removeRefKeyLocked(current.RefKey)
			tr.forgetRunSnapshotWriteStateLocked(managed.ID)
			tr.archiveReadCaches().forgetRunArchiveCache(managed.ID)
			deleteGroupMetricsHistoryCache(managed.ID)
		} else {
			managed.lastGrantID = strings.TrimSpace(managed.grantID)
			recordPreWindowGrantIDLocked(managed, managed.grantID)
		}
		tr.bumpGrantStateSeqIfGenerationTrackedLocked(managed, prevStatus, prevSlot, prevDurGen, prevPS, prevGrantID)
		if tr.storedHistoryCache != nil {
			tr.storedHistoryCache.deleteTest(managed.ID)
		}
		tr.tests[managed.ID] = managed
		tr.observeAndIndexRefKeyLocked(managed.RefKey, managed.ID)
		if managed.Archive != nil {
			tr.archives[managed.ID] = managed.Archive
		} else {
			delete(tr.archives, managed.ID)
		}
		if managedTestEffectiveOwnerSlot(managed) != prevOwnerSlot {
			ownerSlotChanged = true
		}
	}
	// A stale local execution handle is retained so leadership-loss teardown can
	// still cancel it, but it is never the serialization source for this durable
	// identity. Returning managed here is deliberately fail-closed across tenants.
	cloned := tr.cloneTestSnapshotLocked(canonical, includeHistory)
	tr.mu.Unlock()
	if ownerSlotChanged {
		tr.notifyFanoutStateChanged()
	}
	if includeHistory {
		tr.attachStoredTerminalHistory(cloned)
	}
	tr.populateForeignActiveLiveMetrics(cloned, includeHistory)
	if bindingChanged {
		tr.broadcastCapacityBindingUpdated(cloned)
	}
	return cloned, true
}

func (tr *TestRunner) cloneTestSnapshotLocked(test *ManagedTest, includeHistory bool) *ManagedTest {
	var cloned *ManagedTest
	if includeHistory {
		cloned = cloneManagedTestForReadLocked(test)
	} else {
		cloned = cloneManagedTestSummaryForReadLocked(test)
	}
	cloned.ComparisonBaseline = tr.buildRunComparisonBaselineLocked(test)
	return cloned
}

func (tr *TestRunner) refreshTestsForHARead() {
	tr.refreshTestsForHAReadMode(false)
}

func (tr *TestRunner) refreshTestsForHAReadMode(force bool) {
	if tr == nil || !tr.hasExecutionPeers() || tr.testStore == nil {
		return
	}
	// A follower list/read used to reload every test, history, and archive for
	// every request. Concurrent dashboard polls therefore queued one complete DB
	// scan each behind testReloadMu even though the first scan had already made
	// the others redundant. The shared coalescer collapses a request burst onto
	// one durable refresh and a short, bounded staleness window absorbs the
	// polling cadence. testReloadMu is still taken around the reload itself so a
	// follower read cannot interleave with the full reconciliation leadership
	// acquisition performs through reloadStoredTests.
	interval := haTestRefreshInterval
	if force {
		interval = 0
	}
	if err := tr.haTestRefresh.refresh(interval, func() error {
		tr.testReloadMu.Lock()
		defer tr.testReloadMu.Unlock()
		return tr.refreshStoredTestsForFollowerLocked()
	}); err != nil {
		slog.Warn("failed to refresh tests for HA read", "error", err)
	}
}

func (tr *TestRunner) buildRunComparisonBaselineLocked(test *ManagedTest) *RunComparisonBaseline {
	if test == nil {
		return nil
	}
	referenceTime := test.CreatedAt
	if test.StartedAt != nil && !test.StartedAt.IsZero() {
		referenceTime = *test.StartedAt
	}
	var pinned *ManagedTest
	var pinnedMarkedAt time.Time
	var pinnedCompletedAt time.Time
	var latestSuccessful *ManagedTest
	var latestSuccessfulCompletedAt time.Time
	var latestFinished *ManagedTest
	var latestFinishedCompletedAt time.Time
	for _, candidate := range tr.tests {
		if !isComparableBaselineCandidate(test, candidate) {
			continue
		}
		completedAt, ok := baselineCandidateCompletedAt(candidate)
		if !ok || (!referenceTime.IsZero() && !completedAt.Before(referenceTime)) {
			continue
		}
		if candidate.BaselinePinned {
			markedAt := completedAt
			if candidate.BaselinePinnedAt != nil && !candidate.BaselinePinnedAt.IsZero() {
				markedAt = *candidate.BaselinePinnedAt
			}
			if pinned == nil || markedAt.After(pinnedMarkedAt) || (markedAt.Equal(pinnedMarkedAt) && (completedAt.After(pinnedCompletedAt) || completedAt.Equal(pinnedCompletedAt) && candidate.ID < pinned.ID)) {
				pinned = candidate
				pinnedMarkedAt = markedAt
				pinnedCompletedAt = completedAt
			}
			continue
		}
		if candidate.Status == "COMPLETE" {
			if latestSuccessful == nil || completedAt.After(latestSuccessfulCompletedAt) {
				latestSuccessful = candidate
				latestSuccessfulCompletedAt = completedAt
			}
			continue
		}
		if latestFinished == nil || completedAt.After(latestFinishedCompletedAt) {
			latestFinished = candidate
			latestFinishedCompletedAt = completedAt
		}
	}
	policy := "latest_successful"
	selected := latestSuccessful
	selectedCompletedAt := latestSuccessfulCompletedAt
	if pinned != nil {
		selected = pinned
		selectedCompletedAt = pinnedCompletedAt
		policy = "pinned"
	} else if selected == nil {
		selected = latestFinished
		selectedCompletedAt = latestFinishedCompletedAt
		policy = "latest_finished"
	}
	if selected == nil {
		return nil
	}
	transactions, dependencyHealth, ok := comparableBaselineBreakdown(selected)
	if !ok {
		return nil
	}
	return &RunComparisonBaseline{
		SourceTestID:     selected.ID,
		SourceTestName:   selected.Name,
		Policy:           policy,
		CompletedAt:      selectedCompletedAt,
		Transactions:     transactions,
		DependencyHealth: dependencyHealth,
	}
}

func isComparableBaselineCandidate(current *ManagedTest, candidate *ManagedTest) bool {
	if current == nil || candidate == nil || current.ID == candidate.ID {
		return false
	}
	if normalizeProjectID(current.ProjectID) != normalizeProjectID(candidate.ProjectID) {
		return false
	}
	switch candidate.Status {
	case "COMPLETE", "FAILED", "ABORTED":
	default:
		return false
	}
	if current.ScenarioID != "" || candidate.ScenarioID != "" {
		return current.ScenarioID != "" && current.ScenarioID == candidate.ScenarioID
	}
	if current.ReleaseID != "" || candidate.ReleaseID != "" {
		return current.ReleaseID != "" && current.ReleaseID == candidate.ReleaseID && current.Name == candidate.Name
	}
	if current.ApplicationID != "" || candidate.ApplicationID != "" {
		return current.ApplicationID != "" && current.ApplicationID == candidate.ApplicationID && current.Name == candidate.Name
	}
	return current.Name != "" && current.Name == candidate.Name
}

func sharesComparisonScope(left *ManagedTest, right *ManagedTest) bool {
	if left == nil || right == nil {
		return false
	}
	if normalizeProjectID(left.ProjectID) != normalizeProjectID(right.ProjectID) {
		return false
	}
	if left.ScenarioID != "" || right.ScenarioID != "" {
		return left.ScenarioID != "" && left.ScenarioID == right.ScenarioID
	}
	if left.ReleaseID != "" || right.ReleaseID != "" {
		return left.ReleaseID != "" && left.ReleaseID == right.ReleaseID && left.Name == right.Name
	}
	if left.ApplicationID != "" || right.ApplicationID != "" {
		return left.ApplicationID != "" && left.ApplicationID == right.ApplicationID && left.Name == right.Name
	}
	return left.Name != "" && left.Name == right.Name
}

func canPinComparisonBaseline(test *ManagedTest) bool {
	if test == nil {
		return false
	}
	switch test.Status {
	case "COMPLETE", "FAILED", "ABORTED":
		return true
	default:
		return false
	}
}

type baselinePersistence interface {
	UpdateTestBaselines(changes map[string]*time.Time) error
}

type scopedBaselinePersistence interface {
	SetTestComparisonBaseline(id string, pinnedAt *time.Time) ([]storage.TestBaselineState, error)
}

type fencedBaselinePersistence interface {
	SetTestComparisonBaselineIfLeaseHeld(id string, pinnedAt *time.Time, leaseName, leaseOwnerID string) (bool, []storage.TestBaselineState, error)
}

type fencedTestMovePersistence interface {
	MoveTestIfLeaseHeld(id string, folderID *string, leaseName, leaseOwnerID string) (bool, error)
}

func (tr *TestRunner) applyDurableBaselineStatesLocked(states []storage.TestBaselineState) {
	for _, state := range states {
		if test := tr.tests[state.ID]; test != nil {
			test.BaselinePinned = state.Pinned
			test.BaselinePinnedAt = cloneTimePtr(state.PinnedAt)
		}
	}
}

func (tr *TestRunner) persistBaselineChanges(changes map[string]*time.Time) error {
	if store, ok := tr.testStore.(baselinePersistence); ok {
		return tr.trackDurableWrite(func() error {
			return store.UpdateTestBaselines(changes)
		})
	}
	// Compatibility for focused test doubles; production stores implement the
	// column-specific transactional method above.
	for id := range changes {
		if test := tr.tests[id]; test != nil {
			if err := tr.saveManagedTestRecord(test); err != nil {
				return err
			}
		}
	}
	return nil
}

func (tr *TestRunner) PinComparisonBaseline(id string) (*ManagedTest, error) {
	now := time.Now().UTC()
	return tr.setComparisonBaseline(id, &now)
}

func (tr *TestRunner) UnpinComparisonBaseline(id string) (*ManagedTest, error) {
	return tr.setComparisonBaseline(id, nil)
}

func (tr *TestRunner) setComparisonBaseline(id string, pinnedAt *time.Time) (*ManagedTest, error) {
	tr.refreshTestsForHARead()
	tr.mu.Lock()
	resolvedID := tr.resolveRefKeyLocked(id)
	test, ok := tr.tests[resolvedID]
	if !ok {
		tr.mu.Unlock()
		return nil, fmt.Errorf("test not found: %s", id)
	}
	if tr.leadership != nil && tr.runnerExecutionSlot() != 0 {
		tr.mu.Unlock()
		return nil, errPrimarySlotRequired
	}
	if !canPinComparisonBaseline(test) {
		tr.mu.Unlock()
		if pinnedAt != nil {
			return nil, fmt.Errorf("comparison baseline pinning requires a completed, failed, or aborted test")
		}
		return nil, fmt.Errorf("comparison baseline removal requires a completed, failed, or aborted test")
	}
	if ps := managedTestEffectivePlacementState(test); ps == "in_window" || ps == "granted" {
		tr.mu.Unlock()
		return nil, fmt.Errorf("%w: comparison baseline selection requires post-window completed placement state, got %q", errWrongExecutionSlot, ps)
	}
	durableFence := tr.durableExecutionFence
	leaseName := tr.executionLeaseName()
	tr.mu.Unlock()

	errPrefix := "persist comparison baseline"
	if pinnedAt == nil {
		errPrefix = "persist comparison baseline removal"
	}

	var states []storage.TestBaselineState
	handledDurably := false
	if durableFence {
		fencedStore, ok := tr.testStore.(fencedBaselinePersistence)
		if !ok {
			return nil, fmt.Errorf("%s: baseline persistence does not support execution-lease fencing", errPrefix)
		}
		leaseOwnerID, leaseErr := tr.requireCurrentExecutionFenceToken()
		if leaseErr != nil {
			return nil, leaseErr
		}
		var held bool
		err := tr.trackDurableWrite(func() error {
			var writeErr error
			held, states, writeErr = fencedStore.SetTestComparisonBaselineIfLeaseHeld(resolvedID, pinnedAt, leaseName, leaseOwnerID)
			return writeErr
		})
		if err != nil {
			if strings.Contains(err.Error(), "post-window completed placement state") {
				return nil, fmt.Errorf("%w: %v", errWrongExecutionSlot, err)
			}
			return nil, fmt.Errorf("%s: %w", errPrefix, err)
		}
		if !held {
			if !tr.durableExecutionLeaseStillHeld(leaseName, leaseOwnerID) {
				return nil, errNotExecutionLeader
			}
			return nil, errPrimarySlotRequired
		}
		handledDurably = true
	} else if store, ok := tr.testStore.(scopedBaselinePersistence); ok {
		err := tr.trackDurableWrite(func() error {
			var writeErr error
			states, writeErr = store.SetTestComparisonBaseline(resolvedID, pinnedAt)
			return writeErr
		})
		if err != nil {
			if strings.Contains(err.Error(), "post-window completed placement state") {
				return nil, fmt.Errorf("%w: %v", errWrongExecutionSlot, err)
			}
			return nil, fmt.Errorf("%s: %w", errPrefix, err)
		}
		handledDurably = true
	} else if bulkStore, ok := tr.testStore.(baselinePersistence); ok {
		err := tr.trackDurableWrite(func() error {
			return bulkStore.UpdateTestBaselines(map[string]*time.Time{resolvedID: pinnedAt})
		})
		if err != nil {
			return nil, fmt.Errorf("%s: %w", errPrefix, err)
		}
		handledDurably = true
	}

	tr.mu.Lock()
	defer tr.mu.Unlock()
	test, ok = tr.tests[resolvedID]
	if !ok {
		return nil, fmt.Errorf("test not found: %s", id)
	}
	if handledDurably {
		if len(states) > 0 {
			tr.applyDurableBaselineStatesLocked(states)
		} else {
			test.BaselinePinned = pinnedAt != nil
			test.BaselinePinnedAt = cloneTimePtr(pinnedAt)
		}
	} else {
		previousPinned, previousAt := test.BaselinePinned, cloneTimePtr(test.BaselinePinnedAt)
		test.BaselinePinned = pinnedAt != nil
		test.BaselinePinnedAt = cloneTimePtr(pinnedAt)
		if tr.testStore != nil {
			if err := tr.saveManagedTestRecord(test); err != nil {
				test.BaselinePinned, test.BaselinePinnedAt = previousPinned, previousAt
				return nil, fmt.Errorf("%s: %w", errPrefix, err)
			}
		}
	}
	cloned := cloneManagedTestForReadLocked(test)
	cloned.ComparisonBaseline = tr.buildRunComparisonBaselineLocked(test)
	return cloned, nil
}

func baselineCandidateCompletedAt(candidate *ManagedTest) (time.Time, bool) {
	if candidate == nil {
		return time.Time{}, false
	}
	if candidate.EndedAt != nil && !candidate.EndedAt.IsZero() {
		return *candidate.EndedAt, true
	}
	for index := len(candidate.History) - 1; index >= 0; index-- {
		if candidate.History[index] != nil && !candidate.History[index].Timestamp.IsZero() {
			return candidate.History[index].Timestamp, true
		}
	}
	return time.Time{}, false
}

// runComparisonBreakdown is the per-run projection a later run compares itself
// against. It carries only the two maps RunComparisonBaseline publishes, so
// retaining it never pins the rest of a terminal run's live metric collections.
type runComparisonBreakdown struct {
	Transactions     map[string]*TxMetrics
	DependencyHealth map[string]*TxMetrics
}

// maxComparisonBaselineBreakdownEntries bounds each retained breakdown map. A
// workload with dynamically named transactions has unbounded cardinality, and a
// terminal run stays resident for the lifetime of the process; the busiest
// entries are the ones a comparison panel shows, so an over-sized breakdown is
// truncated to the highest-volume entries rather than dropped.
const maxComparisonBaselineBreakdownEntries = 500

// comparableBaselineBreakdown resolves the breakdown a baseline is built from.
// A live or not-yet-compacted run still carries it on the resident metric
// point; a run terminalized in this process has had those maps released by
// compactTerminalManagedTestLocked and serves the bounded copy captured just
// before that (captureComparisonBaselineBreakdown). A run re-hydrated after a
// restart serves the same bounded copy from its stored terminal summary
// (WP5.3), which records it; a run whose summary is missing reports no
// baseline.
func comparableBaselineBreakdown(test *ManagedTest) (map[string]*TxMetrics, map[string]*TxMetrics, bool) {
	if metrics := latestMetricsWithComparableBreakdown(test); metrics != nil {
		return cloneTxMetricsMap(metrics.Transactions), cloneTxMetricsMap(metrics.DependencyHealth), true
	}
	if test == nil || test.comparisonBreakdown == nil {
		return nil, nil, false
	}
	captured := test.comparisonBreakdown
	if len(captured.Transactions) == 0 && len(captured.DependencyHealth) == 0 {
		return nil, nil, false
	}
	return cloneTxMetricsMap(captured.Transactions), cloneTxMetricsMap(captured.DependencyHealth), true
}

// captureComparisonBaselineBreakdown copies the comparison-relevant breakdown
// off the resident metric point before terminal compaction releases it. It is
// only ever a promotion: a later compaction (a re-hydrated terminal run whose
// stored history carries no breakdown, or a repeat compaction of the same run)
// must not erase what an earlier one captured.
//
// The caller must hold tr.mu, like every other reader/writer of the run handle.
func captureComparisonBaselineBreakdown(test *ManagedTest) {
	if test == nil {
		return
	}
	metrics := latestMetricsWithComparableBreakdown(test)
	if metrics == nil {
		return
	}
	test.comparisonBreakdown = &runComparisonBreakdown{
		Transactions:     boundedTxMetricsMap(metrics.Transactions, maxComparisonBaselineBreakdownEntries),
		DependencyHealth: boundedTxMetricsMap(metrics.DependencyHealth, maxComparisonBaselineBreakdownEntries),
	}
}

// boundedTxMetricsMap clones at most limit entries, keeping the highest-volume
// ones (ties broken by name so the retained set is deterministic).
func boundedTxMetricsMap(in map[string]*TxMetrics, limit int) map[string]*TxMetrics {
	if len(in) == 0 {
		return nil
	}
	if limit <= 0 {
		return nil
	}
	if len(in) <= limit {
		return cloneTxMetricsMap(in)
	}
	keys := make([]string, 0, len(in))
	for key := range in {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(left, right int) bool {
		leftCount, rightCount := int64(0), int64(0)
		if tx := in[keys[left]]; tx != nil {
			leftCount = tx.Count
		}
		if tx := in[keys[right]]; tx != nil {
			rightCount = tx.Count
		}
		if leftCount != rightCount {
			return leftCount > rightCount
		}
		return keys[left] < keys[right]
	})
	out := make(map[string]*TxMetrics, limit)
	for _, key := range keys[:limit] {
		tx := in[key]
		if tx == nil {
			continue
		}
		clone := *tx
		clone.SLAEligible = cloneInt64Ptr(tx.SLAEligible)
		clone.SLAMissed = cloneInt64Ptr(tx.SLAMissed)
		if len(tx.ByGroup) > 0 {
			clone.ByGroup = make(map[string]*TransactionGroupShare, len(tx.ByGroup))
			for group, share := range tx.ByGroup {
				if share != nil {
					copied := *share
					copied.SLAEligible = cloneInt64Ptr(share.SLAEligible)
					copied.SLAMissed = cloneInt64Ptr(share.SLAMissed)
					clone.ByGroup[group] = &copied
				}
			}
		}
		clone.DurationDigest = engine.CloneTDigestSnapshot(tx.DurationDigest)
		clone.DurationSketch = engine.CloneDurationSketchSnapshot(tx.DurationSketch)
		out[key] = &clone
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func latestMetricsWithComparableBreakdown(test *ManagedTest) *LiveMetrics {
	if test == nil {
		return nil
	}
	if test.LiveMetrics != nil && (len(test.LiveMetrics.Transactions) > 0 || len(test.LiveMetrics.DependencyHealth) > 0) {
		return test.LiveMetrics
	}
	for index := len(test.History) - 1; index >= 0; index-- {
		if test.History[index] != nil && (len(test.History[index].Transactions) > 0 || len(test.History[index].DependencyHealth) > 0) {
			return test.History[index]
		}
	}
	return nil
}

func cloneTxMetricsMap(in map[string]*TxMetrics) map[string]*TxMetrics {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]*TxMetrics, len(in))
	for key, tx := range in {
		if tx == nil {
			continue
		}
		clone := *tx
		clone.SLAEligible = cloneInt64Ptr(tx.SLAEligible)
		clone.SLAMissed = cloneInt64Ptr(tx.SLAMissed)
		if tx.ServerTelemetry != nil {
			telemetry := *tx.ServerTelemetry
			telemetry.Messaging = telemetry.Messaging.Clone()
			telemetry.JavaHTTP = telemetry.JavaHTTP.Clone()
			telemetry.GRPC = telemetry.GRPC.Clone()
			telemetry.WebSocket = telemetry.WebSocket.Clone()
			telemetry.DiagnosticFindings = protocol.ProtocolDiagnosticFindings(telemetry.GRPC, telemetry.WebSocket)
			telemetry.RequestSizeClasses = cloneTelemetryClassCounts(tx.ServerTelemetry.RequestSizeClasses)
			telemetry.ResponseSizeClasses = cloneTelemetryClassCounts(tx.ServerTelemetry.ResponseSizeClasses)
			telemetry.RequestPayloadHistogram = cloneTelemetryClassCounts(tx.ServerTelemetry.RequestPayloadHistogram)
			telemetry.ResponsePayloadHistogram = cloneTelemetryClassCounts(tx.ServerTelemetry.ResponsePayloadHistogram)
			telemetry.PartitionEvents = cloneTelemetryClassCounts(tx.ServerTelemetry.PartitionEvents)
			clone.ServerTelemetry = &telemetry
		}
		if len(tx.CorrelationIDs) > 0 {
			clone.CorrelationIDs = append([]string(nil), tx.CorrelationIDs...)
		}
		if len(tx.Exemplars) > 0 {
			clone.Exemplars = append([]engine.TraceExemplar(nil), tx.Exemplars...)
		}
		if len(tx.Groups) > 0 {
			clone.Groups = append([]string(nil), tx.Groups...)
		}
		if len(tx.ByGroup) > 0 {
			clone.ByGroup = make(map[string]*TransactionGroupShare, len(tx.ByGroup))
			for group, share := range tx.ByGroup {
				if share != nil {
					copied := *share
					copied.SLAEligible = cloneInt64Ptr(share.SLAEligible)
					copied.SLAMissed = cloneInt64Ptr(share.SLAMissed)
					clone.ByGroup[group] = &copied
				}
			}
		}
		out[key] = &clone
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// TestCount returns the number of tracked tests under the lock that guards the
// tests map, so callers (e.g. the health handler) never read the map bare.
func (tr *TestRunner) TestCount() int {
	tr.mu.RLock()
	defer tr.mu.RUnlock()
	return len(tr.tests)
}

func (tr *TestRunner) ListTests() []*ManagedTest {
	tr.refreshTestsForHARead()
	tr.refreshReadMetadataForTestList()
	tr.mu.RLock()
	defer tr.mu.RUnlock()
	out := make([]*ManagedTest, 0, len(tr.tests))
	for _, t := range tr.tests {
		out = append(out, cloneManagedTestForReadLocked(t))
	}
	return out
}

func (tr *TestRunner) ListTestSummaries() []*ManagedTest {
	tr.refreshTestsForHARead()
	tr.refreshReadMetadataForTestList()
	tr.mu.RLock()
	defer tr.mu.RUnlock()
	out := make([]*ManagedTest, 0, len(tr.tests))
	for _, t := range tr.tests {
		out = append(out, cloneManagedTestSummaryForReadLocked(t))
	}
	return out
}

// listOperationalTestSnapshots returns a narrow projection used by
// controller-wide accounting, capacity, retention, calendar, and observability
// paths. In particular it never clones transaction/dependency metric maps or
// authoring/runtime state; those paths consume only scalar live metrics and the
// compact workload/topology fields copied below.
func (tr *TestRunner) listOperationalTestSnapshots() []*ManagedTest {
	tr.refreshTestsForHARead()
	tr.refreshReadMetadataForTestList()
	tr.mu.RLock()
	defer tr.mu.RUnlock()
	out := make([]*ManagedTest, 0, len(tr.tests))
	for _, test := range tr.tests {
		if test == nil {
			continue
		}
		out = append(out, cloneOperationalTestProjectionLocked(test))
	}
	return out
}

// prometheusOperationalSnapshot returns projections only for active/non-terminal
// tests along with exact tracked totals by status so /metrics scrapes remain
// O(active_runs) rather than O(total_historical_runs).
func (tr *TestRunner) prometheusOperationalSnapshot() (active []*ManagedTest, totalCount int, statusCounts map[string]int) {
	tr.refreshTestsForHARead()
	tr.refreshReadMetadataForTestList()
	tr.mu.RLock()
	defer tr.mu.RUnlock()
	statusCounts = make(map[string]int)
	active = make([]*ManagedTest, 0, 16)
	for _, test := range tr.tests {
		if test == nil {
			continue
		}
		totalCount++
		if status := strings.TrimSpace(test.Status); status != "" {
			statusCounts[status]++
		}
		if prometheusTerminalTestStatus(test.Status) {
			continue
		}
		active = append(active, cloneOperationalTestProjectionLocked(test))
	}
	return active, totalCount, statusCounts
}

func cloneOperationalTestProjectionLocked(test *ManagedTest) *ManagedTest {
	if test == nil {
		return nil
	}
	projection := &ManagedTest{
		ID:                    test.ID,
		RefKey:                test.RefKey,
		Name:                  test.Name,
		Status:                test.Status,
		ApplicationID:         test.ApplicationID,
		ReleaseID:             test.ReleaseID,
		ScenarioID:            test.ScenarioID,
		ScenarioAutoAssigned:  test.ScenarioAutoAssigned,
		ProjectID:             test.ProjectID,
		FolderID:              cloneStringPtr(test.FolderID),
		Groups:                cloneArchiveTestGroups(test.Groups),
		Assignment:            cloneGeneratorAssignmentSettings(test.Assignment),
		ScenarioMode:          test.ScenarioMode,
		ResourceBaseline:      test.ResourceBaseline,
		StartDelay:            test.StartDelay,
		TotalVUsers:           test.TotalVUsers,
		GeneratorShards:       cloneGeneratorShardSummaries(test.GeneratorShards),
		Duration:              test.Duration,
		DurationStr:           test.DurationStr,
		CreatedAt:             test.CreatedAt,
		ScheduledStartAt:      cloneTimePtr(test.ScheduledStartAt),
		StopAt:                cloneTimePtr(test.StopAt),
		StartedAt:             cloneTimePtr(test.StartedAt),
		PausedAt:              cloneTimePtr(test.PausedAt),
		CumulativePause:       test.CumulativePause,
		CapacityWindowStartAt: cloneTimePtr(test.CapacityWindowStartAt),
		CapacityWindowEndAt:   cloneTimePtr(test.CapacityWindowEndAt),
		EndedAt:               cloneTimePtr(test.EndedAt),
		executionSlot:         test.executionSlot,
		placementState:        test.placementState,
		intendedSlot:          test.intendedSlot,
		grantSlot:             test.grantSlot,
		grantOwnerID:          test.grantOwnerID,
		grantGeneration:       test.grantGeneration,
		grantID:               test.grantID,
		reservedVUsers:        test.reservedVUsers,
		reservedWindowEndAt:   cloneTimePtr(test.reservedWindowEndAt),
		CreatedBySubject:      test.CreatedBySubject,
		CreatedByDisplayName:  test.CreatedByDisplayName,
		StartedBySubject:      test.StartedBySubject,
		StartedByDisplayName:  test.StartedByDisplayName,
		StoppedBySubject:      test.StoppedBySubject,
		StoppedByDisplayName:  test.StoppedByDisplayName,
		Archive:               cloneRunArchiveRecord(test.Archive),
		ScriptID:              test.ScriptID,
		ScriptName:            test.ScriptName,
	}
	for index := range projection.Groups {
		// cloneArchiveTestGroups preserves the complete public run-calendar
		// contract, but operational readers must not retain or alias executable
		// script graphs and runtime-only overlays through its unexported fields.
		projection.Groups[index].script = nil
		projection.Groups[index].baseScript = nil
		projection.Groups[index].sharedDataSources = nil
		projection.Groups[index].redactionRules = nil
		projection.Groups[index].runtimeSecretValues = nil
	}
	if test.CapacityAdvisory != nil {
		projection.CapacityAdvisory = &CapacityAdvisory{RequiresOverride: test.CapacityAdvisory.RequiresOverride}
	}
	// The run calendar files a run a plan started under that plan.
	projection.ExecutionPlan = cloneTestExecutionPlanLink(test.ExecutionPlan)
	if test.LiveMetrics != nil {
		projection.LiveMetrics = &LiveMetrics{
			Timestamp:    test.LiveMetrics.Timestamp,
			ActiveVUsers: test.LiveMetrics.ActiveVUsers,
			TPS:          test.LiveMetrics.TPS,
			ErrorPct:     test.LiveMetrics.ErrorPct,
			P95Ms:        test.LiveMetrics.P95Ms,
			P99Ms:        test.LiveMetrics.P99Ms,
		}
		if test.LiveMetrics.NotTimed > 0 {
			projection.LiveMetrics.NotTimed = test.LiveMetrics.NotTimed
			projection.LiveMetrics.NotTimedErrors = test.LiveMetrics.NotTimedErrors
			projection.LiveMetrics.PercentileQuality = test.LiveMetrics.PercentileQuality
		}
		projection.LiveMetrics.ObservationValidUntil = cloneTimePtr(test.LiveMetrics.ObservationValidUntil)
		annotateLiveObservation(projection.LiveMetrics, test.Status, time.Now())
	}
	return projection
}

type testSummaryListQuery struct {
	projectID     string
	folderID      *string
	applicationID string
	releaseID     string
	scenarioID    string
	activeOnly    bool
	limit         int
	offset        int
}

// listTestSummaryPage filters and orders the lightweight list while holding
// the runner read lock, then builds sparklines only for the requested window.
// This keeps a bounded dashboard poll from walking every retained history.
func (tr *TestRunner) listTestSummaryPage(query testSummaryListQuery) ([]*ManagedTest, int) {
	tr.refreshTestsForHARead()
	tr.refreshReadMetadataForTestList()
	tr.mu.RLock()
	defer tr.mu.RUnlock()

	resolvedScenarioID := query.scenarioID
	if resolvedScenarioID != "" {
		resolvedScenarioID = tr.resolveRefKeyLocked(resolvedScenarioID)
	}
	projectFiltered := query.projectID != "" || query.folderID != nil
	projectID := query.projectID
	if projectFiltered {
		projectID = normalizeProjectID(projectID)
	}

	matches := make([]*ManagedTest, 0, len(tr.tests))
	for _, test := range tr.tests {
		if test == nil {
			continue
		}
		if query.applicationID != "" && test.ApplicationID != query.applicationID {
			continue
		}
		if query.releaseID != "" && test.ReleaseID != query.releaseID {
			continue
		}
		if resolvedScenarioID != "" && test.ScenarioID != resolvedScenarioID {
			continue
		}
		if projectFiltered {
			if test.ProjectID != projectID {
				continue
			}
			if query.folderID != nil {
				if *query.folderID == "" {
					if test.FolderID != nil && *test.FolderID != "" {
						continue
					}
				} else if test.FolderID == nil || *test.FolderID != *query.folderID {
					continue
				}
			}
		}
		if query.activeOnly && !isActiveTestListStatus(test.Status) {
			continue
		}
		matches = append(matches, test)
	}

	sortTestList(matches)
	total := len(matches)
	start := min(query.offset, total)
	end := total
	if query.limit > 0 {
		end = min(start+query.limit, total)
	}
	out := make([]*ManagedTest, 0, end-start)
	for _, test := range matches[start:end] {
		out = append(out, cloneManagedTestSummaryForReadLocked(test))
	}
	return out, total
}

func (tr *TestRunner) ListTestsFiltered(projectID string, folderID *string) []*ManagedTest {
	tr.refreshTestsForHARead()
	projectID = normalizeProjectID(projectID)
	tr.refreshReadMetadataForTestList()
	tr.mu.RLock()
	defer tr.mu.RUnlock()
	out := make([]*ManagedTest, 0, len(tr.tests))
	for _, t := range tr.tests {
		if t.ProjectID != projectID {
			continue
		}
		if folderID != nil {
			if *folderID == "" {
				if t.FolderID != nil && *t.FolderID != "" {
					continue
				}
			} else if t.FolderID == nil || *t.FolderID != *folderID {
				continue
			}
		}
		out = append(out, cloneManagedTestForReadLocked(t))
	}
	return out
}

func (tr *TestRunner) ListTestSummariesFiltered(projectID string, folderID *string) []*ManagedTest {
	tr.refreshTestsForHARead()
	projectID = normalizeProjectID(projectID)
	tr.refreshReadMetadataForTestList()
	tr.mu.RLock()
	defer tr.mu.RUnlock()
	out := make([]*ManagedTest, 0, len(tr.tests))
	for _, t := range tr.tests {
		if t.ProjectID != projectID {
			continue
		}
		if folderID != nil {
			if *folderID == "" {
				if t.FolderID != nil && *t.FolderID != "" {
					continue
				}
			} else if t.FolderID == nil || *t.FolderID != *folderID {
				continue
			}
		}
		out = append(out, cloneManagedTestSummaryForReadLocked(t))
	}
	return out
}

func (tr *TestRunner) ListTestsByContext(applicationID string, releaseID string, scenarioID string) []*ManagedTest {
	tr.refreshTestsForHARead()
	tr.refreshReadMetadataForTestList()
	tr.mu.RLock()
	defer tr.mu.RUnlock()
	scenarioID = tr.resolveRefKeyLocked(scenarioID)
	out := make([]*ManagedTest, 0, len(tr.tests))
	for _, t := range tr.tests {
		if applicationID != "" && t.ApplicationID != applicationID {
			continue
		}
		if releaseID != "" && t.ReleaseID != releaseID {
			continue
		}
		if scenarioID != "" && t.ScenarioID != scenarioID {
			continue
		}
		out = append(out, cloneManagedTestForReadLocked(t))
	}
	return out
}

func (tr *TestRunner) ListTestSummariesByContext(applicationID string, releaseID string, scenarioID string) []*ManagedTest {
	tr.refreshTestsForHARead()
	tr.refreshReadMetadataForTestList()
	tr.mu.RLock()
	defer tr.mu.RUnlock()
	scenarioID = tr.resolveRefKeyLocked(scenarioID)
	out := make([]*ManagedTest, 0, len(tr.tests))
	for _, t := range tr.tests {
		if applicationID != "" && t.ApplicationID != applicationID {
			continue
		}
		if releaseID != "" && t.ReleaseID != releaseID {
			continue
		}
		if scenarioID != "" && t.ScenarioID != scenarioID {
			continue
		}
		out = append(out, cloneManagedTestSummaryForReadLocked(t))
	}
	return out
}

func (tr *TestRunner) refreshReadMetadataForTest(id string) {
	tr.mu.RLock()
	resolvedID := tr.resolveRefKeyLocked(id)
	test, ok := tr.tests[resolvedID]
	needsRefresh := ok && (test.Status == "QUEUED" || test.Status == "PENDING")
	tr.mu.RUnlock()
	if !needsRefresh {
		return
	}

	tr.refreshPendingQueueMetadata()
	tr.mu.Lock()
	defer tr.mu.Unlock()
	resolvedID = tr.resolveRefKeyLocked(id)
	if test, ok := tr.tests[resolvedID]; ok && (test.Status == "QUEUED" || test.Status == "PENDING") {
		tr.refreshCapacityAdvisoryLocked(test)
	}
}

func (tr *TestRunner) refreshReadMetadataForTestList() {
	tr.refreshCapacityBindingsForHAListRead()
	tr.mu.RLock()
	needsRefresh := false
	for _, test := range tr.tests {
		if test != nil && (test.Status == "QUEUED" || test.Status == "PENDING") {
			needsRefresh = true
			break
		}
	}
	tr.mu.RUnlock()
	if !needsRefresh {
		return
	}

	tr.refreshPendingQueueMetadata()
	tr.mu.Lock()
	defer tr.mu.Unlock()
	for _, test := range tr.tests {
		if test != nil && (test.Status == "QUEUED" || test.Status == "PENDING") {
			tr.refreshCapacityAdvisoryLocked(test)
		}
	}
}

func cloneManagedTestForReadLocked(test *ManagedTest) *ManagedTest {
	if test == nil {
		return nil
	}
	cloned := cloneManagedTestFieldsLocked(test)
	if len(test.History) > 0 {
		scrubber := newManagedTestTelemetryTextScrubber(test)
		cloned.History = make([]*LiveMetrics, len(test.History))
		for index, metrics := range test.History {
			point := cloneLiveMetrics(metrics)
			scrubLiveTelemetry(point, scrubber)
			cloned.History[index] = point
		}
	}
	return cloned
}

func cloneManagedTestSummaryForReadLocked(test *ManagedTest) *ManagedTest {
	if test == nil {
		return nil
	}
	cloned := cloneManagedTestFieldsLocked(test)
	cloned.History = nil
	if len(test.Sparkline) > 0 {
		cloned.Sparkline = append([]TestSparklinePoint(nil), test.Sparkline...)
	} else {
		cloned.Sparkline = buildManagedTestSparkline(test.History, test.LiveMetrics, defaultManagedTestSparklinePoints)
	}
	return cloned
}

// cloneManagedTestFieldsLocked returns a serialization-safe snapshot of every
// exported ManagedTest field. Callers hold tr.mu, but the returned value is used
// after that lock is released (including by JSON encoders), so no mutable child
// may still alias the live controller state.
func cloneManagedTestFieldsLocked(test *ManagedTest) *ManagedTest {
	cloned := *test
	cloned.browserClockTracker = nil
	cloned.archiveTargetLog = nil
	cloned.FolderID = cloneStringPtr(test.FolderID)
	cloned.DataPools = cloneScenarioDataPoolBindings(test.DataPools)
	cloned.Groups = scrubTestGroupAssignments(cloneArchiveTestGroups(test.Groups))
	cloned.CapacityAdvisory = cloneCapacityAdvisory(test.CapacityAdvisory)
	cloned.RuntimeSettingsReview = cloneRuntimeSettingsReview(test.RuntimeSettingsReview)
	cloned.Assignment = scrubGeneratorAssignment(cloneGeneratorAssignmentSettings(test.Assignment))
	cloned.GoalConfig = cloneGoalConfig(test.GoalConfig)
	cloned.GoalTargets = cloneGoalTargetStatusMap(test.GoalTargets)
	cloned.Continuity = runContinuityStatusLocked(test)
	cloned.EvacuationQuarantine = runEvacuationQuarantineStatusLocked(test)
	cloned.continuityFailovers = append([]RunFailover(nil), test.continuityFailovers...)
	cloned.grantHistory = append([]string(nil), test.grantHistory...)
	cloned.uncommittedGrantIDs = append([]string(nil), test.uncommittedGrantIDs...)
	cloned.http3Preflight = cloneHTTP3Preflight(test.http3Preflight)
	cloned.TrafficProfile = cloneTrafficProfile(test.TrafficProfile)
	cloned.RuntimeSettings = cloneRuntimeSettings(test.RuntimeSettings)
	cloned.ELKCapture = cloneELKCaptureConfig(test.ELKCapture)
	cloned.DynatraceCapture = cloneDynatraceCaptureConfig(test.DynatraceCapture)
	cloned.MonitorBindings = cloneMonitorBindings(test.MonitorBindings)
	cloned.ScriptSourcedRedactionDroppedGroups = append([]string(nil), test.ScriptSourcedRedactionDroppedGroups...)
	cloned.TraceContext = cloneRunTraceContext(test.TraceContext)
	cloned.JointEvidence = test.JointEvidence.Clone()
	cloned.AnalysisPolicySelections = cloneRunAnalysisPolicySelections(test.AnalysisPolicySelections)
	cloned.GeneratorShards = scrubGeneratorShardTargets(cloneGeneratorShardSummaries(test.GeneratorShards))
	cloned.ScheduledStartAt = cloneTimePtr(test.ScheduledStartAt)
	cloned.StopAt = cloneTimePtr(test.StopAt)
	cloned.TimeslotID = cloneStringPtr(test.TimeslotID)
	cloned.PendingSince = cloneTimePtr(test.PendingSince)
	cloned.BaselinePinnedAt = cloneTimePtr(test.BaselinePinnedAt)
	cloned.StartedAt = cloneTimePtr(test.StartedAt)
	cloned.EndedAt = cloneTimePtr(test.EndedAt)
	cloned.telemetryPolicySegments = append([]TelemetryPolicySegmentReceipt(nil), test.telemetryPolicySegments...)
	cloned.telemetrySegmentPendingAt = cloneTimePtr(test.telemetrySegmentPendingAt)
	cloned.telemetrySegmentsInvalid = append([]TelemetryPolicySegmentReceipt(nil), test.telemetrySegmentsInvalid...)
	scrubber := newManagedTestTelemetryTextScrubber(test)
	cloned.TelemetryPolicySegments = nil
	if len(test.telemetryPolicySegments) > 0 || len(test.telemetrySegmentsInvalid) > 0 {
		cloned.TelemetryPolicySegments = scrubTelemetryPolicySegments(telemetryPolicySegmentsListedLocked(test), scrubber)
	}
	if len(cloned.TelemetryPolicySegments) == 0 && len(test.TelemetryPolicySegments) > 0 {
		cloned.TelemetryPolicySegments = scrubTelemetryPolicySegments(test.TelemetryPolicySegments, scrubber)
	}
	cloned.StartAuthorization = cloneQueuedStartAuthorization(test.StartAuthorization)
	cloned.ExecutionPlanApproval = cloneRunArchiveExecutionPlanApprovalSnapshot(test.ExecutionPlanApproval)
	cloned.ExecutionPlan = cloneTestExecutionPlanLink(test.ExecutionPlan)
	cloned.VUserRamps = cloneVUserRampStatusMap(test.VUserRamps)
	cloned.LiveMetrics = cloneRunLiveMetrics(test)
	cloned.Sparkline = append([]TestSparklinePoint(nil), test.Sparkline...)
	cloned.ComparisonBaseline = cloneRunComparisonBaseline(test.ComparisonBaseline)
	cloned.Archive = cloneRunArchiveRecord(test.Archive)
	cloned.ArchiveFailure = cloneRunArchiveFailure(test.ArchiveFailure)
	cloned.ArchiveRecovery = cloneRunArchiveRecovery(test.ArchiveRecovery)
	if cloned.Archive != nil {
		cloned.ArchiveFailure = nil
	}
	cloned.TelemetryHealth = scrubTelemetryRunHealth(test.TelemetryHealth, scrubber)
	if test.initialArchiveProvenance != nil {
		initial := maskRunArchiveProvenance(*test.initialArchiveProvenance)
		cloned.initialArchiveProvenance = &initial
	}
	cloned.ImportedFrom = cloneRunArchiveImportProvenance(test.ImportedFrom)
	if cloned.ImportedFrom == nil && cloned.initialArchiveProvenance != nil && cloned.initialArchiveProvenance.ImportedFrom != nil {
		cloned.ImportedFrom = cloneRunArchiveImportProvenance(cloned.initialArchiveProvenance.ImportedFrom)
	}
	cloned.ciSLADetails = append([]string(nil), test.ciSLADetails...)
	cloned.thresholdAlertActive = cloneStringBoolMap(test.thresholdAlertActive)
	cloned.thresholdAlertNotifiedAt = cloneStringTimeMap(test.thresholdAlertNotifiedAt)
	cloned.remoteSecretSnapshots = nil
	return &cloned
}

func cloneStringBoolMap(values map[string]bool) map[string]bool {
	if values == nil {
		return nil
	}
	cloned := make(map[string]bool, len(values))
	for key, value := range values {
		cloned[key] = value
	}
	return cloned
}

func cloneStringTimeMap(values map[string]time.Time) map[string]time.Time {
	if values == nil {
		return nil
	}
	cloned := make(map[string]time.Time, len(values))
	for key, value := range values {
		cloned[key] = value
	}
	return cloned
}

// cloneRunLiveMetrics annotates the public current-run projection without changing
// the resident sample or history (which are also used by archive/SLA calculations).
func cloneRunLiveMetrics(test *ManagedTest) *LiveMetrics {
	if test == nil {
		return nil
	}
	metrics := cloneLiveMetrics(test.LiveMetrics)
	annotateLiveObservation(metrics, test.Status, time.Now())
	attachTelemetryStageDistributions(metrics, test)
	attachTelemetryAcceptance(metrics, test)
	attachTelemetrySegmentView(metrics, test)
	scrubLiveTelemetry(metrics, newManagedTestTelemetryTextScrubber(test))
	return metrics
}

func cloneLiveMetrics(metrics *LiveMetrics) *LiveMetrics {
	if metrics == nil {
		return nil
	}
	cloned := *metrics
	cloned.BrowserDocuments = metrics.BrowserDocuments.Clone()
	cloned.NativeEvidence = storage.CloneNativeIntervalEvidence(metrics.NativeEvidence)
	cloned.StatisticalFindings = append([]StatisticalFinding(nil), metrics.StatisticalFindings...)
	cloned.ObservationValidUntil = cloneTimePtr(metrics.ObservationValidUntil)
	cloned.ErrorBreakdown = cloneStringInt64Map(metrics.ErrorBreakdown)
	cloned.LLM = cloneLiveLLMMetrics(metrics.LLM)
	cloned.JavaHTTP = metrics.JavaHTTP.Retained()
	cloned.MessagingProgress = metrics.MessagingProgress.Clone()
	cloned.Messaging = protocol.CloneMessagingSummaries(metrics.Messaging)
	cloned.Transactions = cloneTxMetricsMap(metrics.Transactions)
	cloned.SLAEligible = cloneInt64Ptr(metrics.SLAEligible)
	cloned.SLAMissed = cloneInt64Ptr(metrics.SLAMissed)
	cloned.TransactionResponseTimeSLA = append([]TransactionResponseTimeSLAResult(nil), metrics.TransactionResponseTimeSLA...)
	cloned.HTTPVersions = cloneRunArchiveHTTPVersionMix(metrics.HTTPVersions)
	cloned.DependencyHealth = cloneTxMetricsMap(metrics.DependencyHealth)
	cloned.DependencyMap = cloneLiveDependencyMap(metrics.DependencyMap)
	cloned.ErrorPatterns = cloneLiveErrorPatterns(metrics.ErrorPatterns)
	cloned.SOAPOperations = cloneTxMetricsMap(metrics.SOAPOperations)
	cloned.NetworkProfiles = cloneTxMetricsMap(metrics.NetworkProfiles)
	cloned.Properties = cloneTxMetricsMap(metrics.Properties)
	cloned.ByRegion = cloneTxMetricsMap(metrics.ByRegion)
	cloned.GroupMetrics = cloneGroupLiveMetricsMap(metrics.GroupMetrics)
	cloned.Browser = cloneBrowserLiveMetrics(metrics.Browser)
	cloned.BrowserByDevice = cloneBrowserByDeviceMetrics(metrics.BrowserByDevice)
	cloned.Device = metrics.Device.Clone()
	cloned.GoalStatus = cloneGoalStatus(metrics.GoalStatus)
	cloned.CapacityStatus = cloneLiveCapacityStatus(metrics.CapacityStatus)
	cloned.TelemetryPolicy = cloneTelemetryPolicyEvidence(metrics.TelemetryPolicy)
	cloned.TelemetryStatus = cloneTelemetryRunHealth(metrics.TelemetryStatus)
	cloned.Telemetry = cloneTelemetryHealth(metrics.Telemetry)
	cloned.Resources = cloneSystemResources(metrics.Resources)
	cloned.GeneratorResources = cloneGeneratorResourceSnapshots(metrics.GeneratorResources)
	cloned.Latency = cloneNetworkLatency(metrics.Latency)
	cloned.ELK = cloneELKCaptureStatus(metrics.ELK)
	cloned.Dynatrace = cloneDynatraceCaptureStatus(metrics.Dynatrace)
	cloned.LoadLevels = append([]ActiveLoadLevel(nil), metrics.LoadLevels...)
	cloned.ErrorEvidence = cloneLiveErrorEvidence(metrics.ErrorEvidence)
	cloned.slaTelemetryPeaks = cloneSLATelemetryPeaks(metrics.slaTelemetryPeaks)
	return &cloned
}

func cloneStringInt64Map(values map[string]int64) map[string]int64 {
	if len(values) == 0 {
		return nil
	}
	cloned := make(map[string]int64, len(values))
	for key, value := range values {
		cloned[key] = value
	}
	return cloned
}

func cloneLiveDependencyMap(dependencies *LiveDependencyMap) *LiveDependencyMap {
	if dependencies == nil {
		return nil
	}
	return &LiveDependencyMap{
		Nodes: append([]LiveDependencyNode(nil), dependencies.Nodes...),
		Edges: append([]LiveDependencyEdge(nil), dependencies.Edges...),
	}
}

func cloneLiveErrorPatterns(patterns []LiveErrorPattern) []LiveErrorPattern {
	if len(patterns) == 0 {
		return nil
	}
	cloned := make([]LiveErrorPattern, len(patterns))
	for index, pattern := range patterns {
		cloned[index] = pattern
		cloned[index].Actions = append([]string(nil), pattern.Actions...)
		cloned[index].AffectedGroups = append([]string(nil), pattern.AffectedGroups...)
	}
	return cloned
}

func cloneGoalStatus(status *GoalStatus) *GoalStatus {
	if status == nil {
		return nil
	}
	cloned := *status
	cloned.TargetAverageTPS = cloneFloat64Ptr(status.TargetAverageTPS)
	cloned.MaxErrorCount = cloneIntPtr(status.MaxErrorCount)
	cloned.MinVUsers = cloneIntPtr(status.MinVUsers)
	cloned.MaxVUsers = cloneIntPtr(status.MaxVUsers)
	cloned.LastScaleAt = cloneTimePtr(status.LastScaleAt)
	return &cloned
}

func cloneFloat64Ptr(value *float64) *float64 {
	if value == nil {
		return nil
	}
	cloned := *value
	return &cloned
}

func cloneLiveCapacityStatus(status *LiveCapacityStatus) *LiveCapacityStatus {
	if status == nil {
		return nil
	}
	cloned := *status
	cloned.ByProtocol = cloneLiveCapacityBreakdowns(status.ByProtocol)
	cloned.ByRegion = cloneLiveCapacityBreakdowns(status.ByRegion)
	return &cloned
}

func cloneLiveCapacityBreakdowns(values map[string]*LiveCapacityBreakdown) map[string]*LiveCapacityBreakdown {
	if len(values) == 0 {
		return nil
	}
	cloned := make(map[string]*LiveCapacityBreakdown, len(values))
	for key, value := range values {
		if value == nil {
			cloned[key] = nil
			continue
		}
		item := *value
		cloned[key] = &item
	}
	return cloned
}

func cloneSystemResources(resources *engine.SystemResources) *engine.SystemResources {
	if resources == nil {
		return nil
	}
	cloned := *resources
	return &cloned
}

func cloneGeneratorResourceSnapshots(values map[string]*GeneratorResourceSnapshot) map[string]*GeneratorResourceSnapshot {
	if len(values) == 0 {
		return nil
	}
	cloned := make(map[string]*GeneratorResourceSnapshot, len(values))
	for key, value := range values {
		if value == nil {
			cloned[key] = nil
			continue
		}
		item := *value
		if value.ErrorPct != nil {
			errorPct := *value.ErrorPct
			item.ErrorPct = &errorPct
		}
		item.ImpactReasons = append([]string(nil), value.ImpactReasons...)
		item.PodCapacity = value.PodCapacity.Clone()
		item.Resources = cloneSystemResources(value.Resources)
		cloned[key] = &item
	}
	return cloned
}

func cloneLiveErrorEvidence(values []LiveErrorEvidence) []LiveErrorEvidence {
	if len(values) == 0 {
		return nil
	}
	cloned := make([]LiveErrorEvidence, len(values))
	for index, value := range values {
		cloned[index] = value
		cloned[index].Snapshot = cloneProtocolErrorSnapshot(value.Snapshot)
	}
	return cloned
}

func cloneRunComparisonBaseline(baseline *RunComparisonBaseline) *RunComparisonBaseline {
	if baseline == nil {
		return nil
	}
	cloned := *baseline
	cloned.Transactions = cloneTxMetricsMap(baseline.Transactions)
	cloned.DependencyHealth = cloneTxMetricsMap(baseline.DependencyHealth)
	return &cloned
}

func (tr *TestRunner) MoveTest(id string, folderID *string) bool {
	moved, _ := tr.MoveTestDurable(id, folderID)
	return moved
}

func (tr *TestRunner) MoveTestDurable(id string, folderID *string) (bool, error) {
	tr.refreshTestsForHARead()
	tr.mu.Lock()
	resolvedID := tr.resolveRefKeyLocked(id)
	test, ok := tr.tests[resolvedID]
	if !ok {
		tr.mu.Unlock()
		return false, nil
	}
	if tr.leadership != nil && tr.runnerExecutionSlot() != 0 {
		tr.mu.Unlock()
		return false, storage.ErrMoveActiveWorkerTest
	}
	ps := managedTestEffectivePlacementState(test)
	if ps == "granted" || (test.executionSlot != 0 && ps == "in_window") {
		tr.mu.Unlock()
		return false, storage.ErrMoveActiveWorkerTest
	}
	durableFence := tr.durableExecutionFence
	leaseName := tr.executionLeaseName()
	tr.mu.Unlock()

	if durableFence {
		fencedStore, ok := tr.testStore.(fencedTestMovePersistence)
		if !ok {
			return false, fmt.Errorf("test persistence does not support execution-lease-fenced move")
		}
		leaseOwnerID, leaseErr := tr.requireCurrentExecutionFenceToken()
		if leaseErr != nil {
			return false, leaseErr
		}
		var held bool
		if err := tr.trackDurableWrite(func() error {
			var moveErr error
			held, moveErr = fencedStore.MoveTestIfLeaseHeld(resolvedID, folderID, leaseName, leaseOwnerID)
			return moveErr
		}); err != nil {
			return false, err
		}
		if !held {
			if !tr.durableExecutionLeaseStillHeld(leaseName, leaseOwnerID) {
				return false, errNotExecutionLeader
			}
			return false, errWrongExecutionSlot
		}
	} else if tr.testStore != nil {
		if err := tr.trackDurableWrite(func() error {
			return tr.testStore.MoveTest(resolvedID, folderID)
		}); err != nil {
			return false, err
		}
	}
	tr.mu.Lock()
	if cur := tr.tests[resolvedID]; cur != nil {
		cur.FolderID = cloneStringPtr(folderID)
	}
	tr.mu.Unlock()
	return true, nil
}

func (tr *TestRunner) GetRunArchive(id string) (*storage.RunArchiveRecord, bool) {
	return tr.GetRunArchiveContext(context.Background(), id)
}

func (tr *TestRunner) GetRunArchiveContext(ctx context.Context, id string) (*storage.RunArchiveRecord, bool) {
	record, ok, _ := tr.LookupRunArchiveContext(ctx, id)
	return record, ok
}

// LookupRunArchiveContext is GetRunArchiveContext that also tells a lookup
// that failed from a run without a readable archive. A nil error with no
// record is an absent archive, or one that cannot be served (its record or
// test row is missing or does not decode, or its manifest is missing, corrupt
// or bound to another run). A non-nil error is a failure that may pass when
// retried: a store read the driver, connection or a busy database failed
// (storedRecordUnreadable), or any archive read failure not known to be
// permanent (isTransientArchiveError).
func (tr *TestRunner) LookupRunArchiveContext(ctx context.Context, id string) (*storage.RunArchiveRecord, bool, error) {
	tr.mu.RLock()
	id = tr.resolveRefKeyLocked(id)
	record, ok := tr.archives[id]
	cloned := cloneRunArchiveRecord(record)
	tr.mu.RUnlock()
	// In HA, another controller may have replaced the durable archive pointer
	// and scheduled this cached version for retirement. Re-read shared storage on
	// every request so this replica cannot serve an indefinitely stale URI.
	if ok && !tr.hasExecutionPeers() {
		return cloned, true, nil
	}
	record, ok, err := tr.loadRunArchiveFromStore(id)
	if err != nil && !storedRecordUnreadable(err) {
		return nil, false, markRunArchiveLookupTransient(fmt.Errorf("read run archive record: %w", err))
	}
	if err != nil || !ok {
		// No record, or a row that does not decode: no archive to serve.
		tr.mu.Lock()
		delete(tr.archives, id)
		if test, exists := tr.tests[id]; exists {
			test.Archive = nil
		}
		tr.mu.Unlock()
		tr.archiveReadCaches().forgetRunArchiveCache(id)
		return nil, false, nil
	}
	if err := runArchiveRecordAvailability(ctx, record); err != nil {
		tr.forgetCachedRunArchive(id)
		return nil, false, transientArchiveErrorOrNil(err)
	}
	// The archive catalog is keyed only by test ID. On an HA follower, an ID may
	// have been deleted/recreated by a peer while this replica still holds the old
	// tenant's catalog pointer. Bind the manifest back to the current durable test
	// identity before exposing any artifact through the general archive routes.
	var durableArchiveTest *storage.TestRecord
	if tr.hasExecutionPeers() && tr.testStore != nil {
		durable, loadErr := tr.testStore.GetTest(id)
		if loadErr != nil || durable == nil {
			tr.forgetCachedRunArchive(id)
			if loadErr != nil && !storedRecordUnreadable(loadErr) {
				return nil, false, markRunArchiveLookupTransient(fmt.Errorf("read archived test record: %w", loadErr))
			}
			// The test row is gone or does not decode: nothing binds the
			// archive to this run.
			return nil, false, nil
		}
		durableArchiveTest = durable
		manifest, manifestErr := tr.archiveReadCaches().cachedRunArchiveManifest(record)
		if manifestErr != nil || !runArchiveManifestMatchesStoredTest(manifest, durable, tr.testStore) {
			tr.forgetCachedRunArchive(id)
			return nil, false, transientArchiveErrorOrNil(manifestErr)
		}
	}
	tr.mu.Lock()
	tr.archives[id] = record
	if test, exists := tr.tests[id]; exists && (durableArchiveTest == nil || (sameStoredTestIdentity(test, durableArchiveTest) && sameArchiveRunIncarnation(test, durableArchiveTest))) {
		test.Archive = record
	}
	tr.mu.Unlock()
	return cloneRunArchiveRecord(record), true, nil
}

func (tr *TestRunner) forgetCachedRunArchive(id string) {
	tr.mu.Lock()
	delete(tr.archives, id)
	if test, exists := tr.tests[id]; exists {
		test.Archive = nil
	}
	tr.mu.Unlock()
	tr.archiveReadCaches().forgetRunArchiveCache(id)
}

func runArchiveManifestMatchesStoredTest(manifest *RunArchiveManifest, test *storage.TestRecord, metadataStore any) bool {
	if manifest == nil || test == nil || strings.TrimSpace(manifest.TestID) != strings.TrimSpace(test.ID) {
		return false
	}
	if normalizeProjectID(manifest.Provenance.ProjectID) != normalizeProjectID(test.ProjectID) {
		return false
	}
	incarnation, err := archiveManifestRunIncarnation(manifest)
	if err != nil {
		return false
	}
	durableIncarnation, err := storage.TestRunIncarnation(test.InitialProvenance)
	if err != nil || incarnation != durableIncarnation || manifest.Provenance.ExecutionGeneration != test.ExecutionGeneration {
		return false
	}
	// v2 archives persist the test's CreatedAt as RequestedAt. Keep legacy
	// archives (which omitted it) readable, but use it when present to reject a
	// same-project ID reuse as well as the cross-project case.
	return manifest.Provenance.RequestedAt.IsZero() || test.StartTime.IsZero() || archiveRunTimestampMatches(manifest.Provenance.RequestedAt, test.StartTime, metadataStore)
}

// archiveRunTimestampMatches compares run identity at the metadata store's
// precision. pgx encodes PostgreSQL timestamps by truncating to microseconds,
// whereas existing immutable manifests can retain the original nanoseconds.
// This is an exact comparison of that representation, not a time tolerance.
// Other stores retain their existing nanosecond identity checks.
func archiveRunTimestampMatches(requestedAt, createdAt time.Time, metadataStore any) bool {
	return archiveRunTimestamp(requestedAt, metadataStore).Equal(archiveRunTimestamp(createdAt, metadataStore))
}

func archiveRunTimestamp(at time.Time, metadataStore any) time.Time {
	if provider, ok := metadataStore.(storage.BackendInfoProvider); ok && provider.BackendInfo().Type == storage.StoreBackendPostgres {
		return at.Truncate(time.Microsecond)
	}
	return at
}

// atMicrosecond drops t's sub-microsecond digits, which PostgreSQL does not
// store, and keeps its monotonic reading, which Truncate would drop.
func atMicrosecond(t time.Time) time.Time {
	return t.Add(-time.Duration(t.Nanosecond() % int(time.Microsecond)))
}

func cloneRunArchiveRecord(record *storage.RunArchiveRecord) *storage.RunArchiveRecord {
	if record == nil {
		return nil
	}
	cloned := *record
	return &cloned
}

func runArchiveRecordAvailable(record *storage.RunArchiveRecord) bool {
	return runArchiveRecordAvailableContext(context.Background(), record)
}

func runArchiveRecordAvailableContext(ctx context.Context, record *storage.RunArchiveRecord) bool {
	return runArchiveRecordAvailability(ctx, record) == nil
}

// runArchiveRecordAvailability is why a run archive record cannot be read
// (nil when it can): its archive does not materialize, or its manifest does
// not load.
func runArchiveRecordAvailability(ctx context.Context, record *storage.RunArchiveRecord) error {
	if record == nil {
		return runArchiveUnreadableErrorf("run archive record is required")
	}
	if archiveRecordBackend(record) == archiveBackendFilesystem && strings.TrimSpace(record.ManifestPath) == "" {
		return runArchiveUnreadableErrorf("run archive record has no manifest path")
	}
	lease, err := acquireArchiveMaterialized(ctx, record)
	if err != nil {
		return err
	}
	defer lease.Release()
	_, err = loadRunArchiveManifestFromRecord(record)
	return err
}

func (tr *TestRunner) GetRunArchiveManifest(id string) (*RunArchiveManifest, error) {
	record, ok := tr.GetRunArchive(id)
	if !ok {
		return nil, fmt.Errorf("archive not found: %s", id)
	}
	return tr.archiveReadCaches().cachedRunArchiveManifest(record)
}

func (tr *TestRunner) resolveTestID(id string) string {
	tr.mu.RLock()
	defer tr.mu.RUnlock()
	return tr.resolveRefKeyLocked(id)
}

func (tr *TestRunner) DeleteTest(id string) bool {
	deleted, err := tr.DeleteTestWithError(id)
	if err != nil {
		slog.Warn("failed to delete test", "test_id", id, "metadata_deleted", deleted, "error", err)
		return deleted
	}
	return deleted
}

// DeleteTestWithError is the error-preserving form of the legacy bool API.
// Durable metadata (including an archive-cleanup outbox record) is committed
// before any irreversible object-store or filesystem deletion.
func (tr *TestRunner) DeleteTestWithError(id string) (bool, error) {
	if tr == nil || !tr.isExecutionLeader() {
		return false, errNotExecutionLeader
	}
	tr.mu.RLock()
	canonicalID := tr.resolveRefKeyLocked(id)
	tr.mu.RUnlock()

	unlockArchiveCommit := tr.lockArchiveCommitFence(canonicalID)
	defer unlockArchiveCommit()

	tr.mu.RLock()
	var archiveRecord *storage.RunArchiveRecord
	autoScenarioID := ""
	if test := tr.tests[canonicalID]; test != nil {
		if managedTestDeletionBlocked(test) {
			tr.mu.RUnlock()
			return false, nil
		}
		if test.ScenarioAutoAssigned {
			autoScenarioID = test.ScenarioID
		}
	}
	if archive := tr.archives[canonicalID]; archive != nil {
		copy := *archive
		archiveRecord = &copy
	} else if test := tr.tests[canonicalID]; test != nil && test.Archive != nil {
		copy := *test.Archive
		archiveRecord = &copy
	}
	tr.mu.RUnlock()
	if archiveRecord == nil && tr.archiveStore != nil {
		record, err := tr.archiveStore.GetRunArchive(canonicalID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return false, fmt.Errorf("load archive metadata before delete: %w", err)
		}
		if record != nil {
			copy := *record
			archiveRecord = &copy
		}
	}

	deleted, err := tr.DeleteTestDurable(canonicalID)
	if err != nil {
		return false, fmt.Errorf("delete durable test metadata: %w", err)
	}
	if !deleted {
		return false, nil
	}
	// Deleting the last run using an unedited auto scenario deleted that
	// scenario too (storage deleteUneditedAutoScenarioTx): drop it from the
	// scenario cache.
	if autoScenarioID != "" {
		if _, cached := tr.GetScenario(autoScenarioID); cached {
			if err := tr.reloadStoredScenarios(); err != nil {
				slog.Warn("could not reload scenarios after deleting a scripts-only run", "test_id", canonicalID, "scenario_id", autoScenarioID, "error", err)
			}
		}
	}

	if archiveRecord != nil {
		ctx, cancel := context.WithTimeout(context.Background(), archiveCleanupAttemptTimeout)
		defer cancel()
		operationCtx, operationCancel := tr.archiveOperationContext(ctx)
		defer operationCancel()
		ctx = operationCtx
		if err := deleteArchiveBackendObjects(ctx, archiveRecord); err != nil {
			tr.markArchiveCleanupFailure(canonicalID, err)
			return true, fmt.Errorf("remove archive objects: %w", err)
		}
		if err := removeLocalArchiveDirectory(archiveRecord.ArchivePath); err != nil {
			tr.markArchiveCleanupFailure(canonicalID, err)
			return true, fmt.Errorf("remove archive directory: %w", err)
		}
		if outbox, ok := tr.archiveStore.(interface{ DeleteArchiveCleanupJob(string) error }); ok {
			if err := outbox.DeleteArchiveCleanupJob(canonicalID); err != nil {
				tr.markArchiveCleanupFailure(canonicalID, err)
				return true, fmt.Errorf("complete archive cleanup job: %w", err)
			}
		}
	}
	return true, nil
}

func (tr *TestRunner) markArchiveCleanupFailure(testID string, cleanupErr error) {
	outbox, ok := tr.archiveStore.(interface {
		MarkArchiveCleanupJobFailed(string, error, time.Time) error
	})
	if !ok {
		return
	}
	if err := outbox.MarkArchiveCleanupJobFailed(testID, cleanupErr, time.Now().UTC()); err != nil {
		slog.Warn("failed to annotate archive cleanup outbox", "test_id", testID, "cleanup_error", cleanupErr, "error", err)
	}
}

func (tr *TestRunner) DeleteTestDurable(id string) (bool, error) {
	if tr == nil || !tr.isExecutionLeader() {
		return false, errNotExecutionLeader
	}
	deleted, removed, err := tr.deleteTestDurable(id)
	if deleted && len(removed.names) > 0 {
		// Retire the governed runtime credentials only this run referenced,
		// holding the project's gate exclusively so a run created from the
		// same scenario cannot persist a reference in between.
		tr.retireRuntimeOverrideSecretsFenced(removed.projectID, removed.names, "test", removed.id, systemTestCreationActor("controller:test-delete"), "test_deleted", nil)
	}
	return deleted, err
}

// deletedTestRuntimeSecrets names a deleted run and the governed runtime
// credentials it referenced.
type deletedTestRuntimeSecrets struct {
	id, projectID string
	names         map[string]struct{}
}

type testSlotDeletePreflightStore interface {
	CheckTestDeletionAllowedForSlot(id string, slot int) (storage.LeaseFencedDeleteResult, error)
}

var errTestCurrentlyActive = errors.New("test is currently active")

func (tr *TestRunner) checkTestDeletionAllowedBeforeExternalSync(test *ManagedTest) error {
	if tr == nil || test == nil {
		return nil
	}
	ownSlot := tr.runnerExecutionSlot()
	ownerSlot := managedTestEffectiveOwnerSlot(test)
	if tr.leadership != nil && ownerSlot != ownSlot && (ownSlot != 0 || !isTerminalTestStatus(test.Status)) {
		return fmt.Errorf("%w: test %s belongs to execution slot %d", errWrongExecutionSlot, test.ID, ownerSlot)
	}
	if managedTestDeletionBlocked(test) {
		return nil
	}
	ps := managedTestEffectivePlacementState(test)
	if tr.leadership != nil && ((ownSlot == 0 && (test.executionSlot > 0 || test.grantSlot > 0 || ps == "in_window" || ps == "granted" || (tr.scaleOutEnabled && test.Status == "QUEUED"))) || (ownSlot > 0 && test.executionSlot == ownSlot)) {
		if checker, ok := tr.testStore.(testSlotDeletePreflightStore); ok && checker != nil {
			var res storage.LeaseFencedDeleteResult
			err := tr.trackDurableWrite(func() error {
				var checkErr error
				res, checkErr = checker.CheckTestDeletionAllowedForSlot(test.ID, ownSlot)
				return checkErr
			})
			if err != nil {
				return err
			}
			switch res {
			case storage.LeaseFencedDeleteFenced:
				return fmt.Errorf("%w: test %s is active or has unfinished work on execution slot %d", errWrongExecutionSlot, test.ID, test.executionSlot)
			case storage.LeaseFencedDeleteActive:
				if ownSlot > 0 || test.executionSlot == 0 {
					return errTestCurrentlyActive
				}
				return fmt.Errorf("%w: test %s is active or has unfinished work on execution slot %d", errWrongExecutionSlot, test.ID, test.executionSlot)
			}
		}
	}
	return nil
}

func (tr *TestRunner) canSyncExternalBeforeDelete(test *ManagedTest) bool {
	if tr == nil || test == nil || managedTestDeletionBlocked(test) {
		return false
	}
	return tr.checkTestDeletionAllowedBeforeExternalSync(test) == nil
}

func (tr *TestRunner) deleteTestDurable(id string) (bool, deletedTestRuntimeSecrets, error) {
	tr.refreshTestsForHARead()
	tr.mu.Lock()
	defer tr.mu.Unlock()
	id = tr.resolveRefKeyLocked(id)
	test, ok := tr.tests[id]
	if !ok {
		return false, deletedTestRuntimeSecrets{}, nil
	}
	ownSlot := tr.runnerExecutionSlot()
	ownerSlot := managedTestEffectiveOwnerSlot(test)
	if tr.leadership != nil && ownerSlot != ownSlot && (ownSlot != 0 || !isTerminalTestStatus(test.Status)) {
		return false, deletedTestRuntimeSecrets{}, fmt.Errorf("%w: test %s is assigned to execution slot %d", errWrongExecutionSlot, test.ID, ownerSlot)
	}
	if managedTestDeletionBlocked(test) {
		return false, deletedTestRuntimeSecrets{}, nil // Can't delete active tests
	}
	result, err := tr.deleteStoredTest(id)
	if err != nil {
		return false, deletedTestRuntimeSecrets{}, err
	}
	switch result {
	case storage.LeaseFencedDeleteMissing:
		return false, deletedTestRuntimeSecrets{}, nil
	case storage.LeaseFencedDeleteActive:
		if tr.leadership != nil && test.executionSlot != tr.runnerExecutionSlot() {
			return false, deletedTestRuntimeSecrets{}, fmt.Errorf("%w: test %s is active or has pending work on execution slot %d", errWrongExecutionSlot, test.ID, test.executionSlot)
		}
		return false, deletedTestRuntimeSecrets{}, nil
	case storage.LeaseFencedDeleteDeleted:
		// Continue with replica-local index cleanup below.
	default:
		return false, deletedTestRuntimeSecrets{}, fmt.Errorf("unexpected durable test delete result %q", result)
	}
	removed := deletedTestRuntimeSecrets{id: test.ID, projectID: test.ProjectID, names: managedTestRuntimeSecretNames(test)}
	deleteGroupMetricsHistoryCache(id)
	if tr.storedHistoryCache != nil {
		tr.storedHistoryCache.deleteTest(id)
	}
	tr.forgetRunSnapshotWriteStateLocked(id)
	tr.removeRefKeyLocked(test.RefKey)
	tr.forgetEvacuationHold(id)
	delete(tr.tests, id)
	tr.phaseLogs.Delete(id)
	delete(tr.archives, id)
	tr.archiveReadCaches().forgetRunArchiveCache(id)
	return true, removed, nil
}

func managedTestDeletionBlocked(test *ManagedTest) bool {
	if test == nil {
		return false
	}
	// Passive transitions temporarily release tr.mu while their identity-fenced
	// storage write is in flight. Deletion must not remove that incarnation in
	// the gap, even when its public status is otherwise deletable.
	if strings.TrimSpace(test.passiveOperationToken) != "" || strings.TrimSpace(test.inFlightGrantToken) != "" || test.inFlightGrantReservationVUsers > 0 {
		return true
	}
	if managedTestEffectivePlacementState(test) == "granted" || test.grantSlot > 0 {
		return true
	}
	switch strings.ToUpper(strings.TrimSpace(test.Status)) {
	case "INITIALIZING", "STARTING", "RUNNING", "PAUSED", "STOPPING", "SHAKEOUT":
		return true
	default:
		return false
	}
}
