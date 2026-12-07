package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/storage"
)

type wp32PlacementOverlay struct {
	ExecutionSlot         int
	ExecutionGeneration   uint64
	IntendedSlot          int
	PlacementState        string
	GrantSlot             int
	GrantOwnerID          string
	GrantGeneration       uint64
	GrantID               string
	ReservedVUsers        int
	CapacityWindowStartAt *time.Time
	CapacityWindowEndAt   *time.Time
	HasStartMetadata      bool
	StartAuthorization    any
	StartedBySubject      string
	StartedByDisplayName  string
}

// wp32LaunchSlotStore extends wp32MemorySlotStore with in-memory multi-slot
// placement/grant overlays so unit tests can exercise the full Primary <-> Worker
// grant lifecycle against SQLite (whose triggers forbid non-zero slot writes).
type wp32LaunchSlotStore struct {
	*wp32MemorySlotStore
	placements               map[string]wp32PlacementOverlay
	execTargets              map[string]*storage.ExecutionTarget
	failInlineShakeoutTestID string
}

func (s *wp32LaunchSlotStore) setFailInlineShakeoutTestID(id string) {
	s.qmu.Lock()
	s.failInlineShakeoutTestID = id
	s.qmu.Unlock()
}

func (s *wp32LaunchSlotStore) seedExecTargetOverlay(et *storage.ExecutionTarget) {
	if et == nil {
		return
	}
	clone := *et
	s.qmu.Lock()
	if s.execTargets == nil {
		s.execTargets = make(map[string]*storage.ExecutionTarget)
	}
	s.execTargets[et.ID] = &clone
	s.qmu.Unlock()
}

func (s *wp32LaunchSlotStore) GetExecutionTarget(id string) (*storage.ExecutionTarget, error) {
	s.qmu.Lock()
	et, ok := s.execTargets[id]
	s.qmu.Unlock()
	if ok && et != nil {
		clone := *et
		return &clone, nil
	}
	return s.SQLiteStore.GetExecutionTarget(id)
}

func (s *wp32LaunchSlotStore) ListExecutionTargets() ([]*storage.ExecutionTarget, error) {
	base, err := s.SQLiteStore.ListExecutionTargets()
	if err != nil {
		return nil, err
	}
	s.qmu.Lock()
	for _, et := range s.execTargets {
		if et != nil {
			clone := *et
			base = append(base, &clone)
		}
	}
	s.qmu.Unlock()
	return base, nil
}

func (s *wp32LaunchSlotStore) checkNotePlacementLease(testID, leaseName, leaseOwnerID string) (handled bool, allowed bool, err error) {
	s.qmu.Lock()
	p, ok := s.placements[strings.TrimSpace(testID)]
	s.qmu.Unlock()
	if !ok || p.ExecutionSlot < 1 {
		return false, false, nil
	}
	state, found, sErr := s.SchedulerLeaseStateContext(context.Background(), leaseName)
	if sErr != nil || !found || state.Expired || strings.TrimSpace(state.OwnerID) != strings.TrimSpace(leaseOwnerID) {
		return true, false, sErr
	}
	wantLease, lErr := storage.ExecutionLeaseNameForSlot(p.ExecutionSlot)
	if lErr != nil {
		return true, false, lErr
	}
	if wantLease != strings.TrimSpace(leaseName) || p.PlacementState != "in_window" {
		return true, false, nil
	}
	return true, true, nil
}

func (s *wp32LaunchSlotStore) CreateTestNoteAndArchiveRefreshIfLeaseHeld(note *storage.TestNote, leaseName, leaseOwnerID string) (bool, error) {
	if note == nil {
		return false, errors.New("test note is nil")
	}
	if handled, allowed, err := s.checkNotePlacementLease(note.TestID, leaseName, leaseOwnerID); handled {
		if !allowed || err != nil {
			return false, err
		}
		return true, s.SQLiteStore.CreateTestNoteAndArchiveRefresh(note)
	}
	return s.SQLiteStore.CreateTestNoteAndArchiveRefreshIfLeaseHeld(note, leaseName, leaseOwnerID)
}

func (s *wp32LaunchSlotStore) UpdateTestNoteAndArchiveRefreshIfUnchangedAndLeaseHeld(note *storage.TestNote, expectedUpdatedAt time.Time, leaseName, leaseOwnerID string) (bool, bool, error) {
	if note == nil {
		return false, false, errors.New("test note is nil")
	}
	if handled, allowed, err := s.checkNotePlacementLease(note.TestID, leaseName, leaseOwnerID); handled {
		if !allowed || err != nil {
			return false, false, err
		}
		updated, uErr := s.SQLiteStore.UpdateTestNoteAndArchiveRefreshIfUnchanged(note, expectedUpdatedAt)
		return true, updated, uErr
	}
	return s.SQLiteStore.UpdateTestNoteAndArchiveRefreshIfUnchangedAndLeaseHeld(note, expectedUpdatedAt, leaseName, leaseOwnerID)
}

func (s *wp32LaunchSlotStore) DeleteTestNoteAndArchiveRefreshIfLeaseHeld(id, testID, leaseName, leaseOwnerID string) (bool, error) {
	if handled, allowed, err := s.checkNotePlacementLease(testID, leaseName, leaseOwnerID); handled {
		if !allowed || err != nil {
			return false, err
		}
		return true, s.SQLiteStore.DeleteTestNoteAndArchiveRefresh(id, testID)
	}
	return s.SQLiteStore.DeleteTestNoteAndArchiveRefreshIfLeaseHeld(id, testID, leaseName, leaseOwnerID)
}

func newWP32LaunchSlotStore(base *multiSlotMemoryLeaseStore) *wp32LaunchSlotStore {
	return &wp32LaunchSlotStore{
		wp32MemorySlotStore: newWP32MemorySlotStore(base),
		placements:          make(map[string]wp32PlacementOverlay),
	}
}

func (s *wp32LaunchSlotStore) applyOverlayLocked(rec *storage.TestRecord) {
	if rec == nil {
		return
	}
	p, ok := s.placements[rec.ID]
	if !ok {
		return
	}
	rec.ExecutionSlot = p.ExecutionSlot
	rec.ExecutionGeneration = p.ExecutionGeneration
	rec.IntendedSlot = p.IntendedSlot
	if p.PlacementState != "" {
		rec.PlacementState = p.PlacementState
	}
	rec.GrantSlot = p.GrantSlot
	rec.GrantOwnerID = p.GrantOwnerID
	rec.GrantGeneration = p.GrantGeneration
	rec.GrantID = p.GrantID
	rec.ReservedVUsers = p.ReservedVUsers
	rec.CapacityWindowStartAt = cloneTimePtr(p.CapacityWindowStartAt)
	rec.CapacityWindowEndAt = cloneTimePtr(p.CapacityWindowEndAt)
	if p.HasStartMetadata {
		rec.StartAuthorization = p.StartAuthorization
		rec.StartedBySubject = p.StartedBySubject
		rec.StartedByDisplayName = p.StartedByDisplayName
	}
}

func (s *wp32LaunchSlotStore) applyOverlaySlice(rows []*storage.TestRecord) {
	s.qmu.Lock()
	defer s.qmu.Unlock()
	for _, r := range rows {
		s.applyOverlayLocked(r)
	}
}

func (s *wp32LaunchSlotStore) GetTest(id string) (*storage.TestRecord, error) {
	rec, err := s.SQLiteStore.GetTest(id)
	if err == nil && rec != nil {
		s.qmu.Lock()
		s.applyOverlayLocked(rec)
		s.qmu.Unlock()
	}
	return rec, err
}

func (s *wp32LaunchSlotStore) GetTestContext(ctx context.Context, id string) (*storage.TestRecord, error) {
	rec, err := s.SQLiteStore.GetTestContext(ctx, id)
	if err == nil && rec != nil {
		s.qmu.Lock()
		s.applyOverlayLocked(rec)
		s.qmu.Unlock()
	}
	return rec, err
}

func (s *wp32LaunchSlotStore) ListTests(projectID string, folderID *string) ([]*storage.TestRecord, error) {
	rows, err := s.SQLiteStore.ListTests(projectID, folderID)
	if err == nil {
		s.applyOverlaySlice(rows)
	}
	return rows, err
}

func (s *wp32LaunchSlotStore) ListTestsByStatus(statuses []string) ([]*storage.TestRecord, error) {
	rows, err := s.SQLiteStore.ListTestsByStatus(statuses)
	if err == nil {
		s.applyOverlaySlice(rows)
	}
	return rows, err
}

func (s *wp32LaunchSlotStore) GetTestsByIDs(ids []string) ([]*storage.TestRecord, error) {
	rows, err := s.SQLiteStore.GetTestsByIDs(ids)
	if err == nil {
		s.applyOverlaySlice(rows)
	}
	return rows, err
}

func (s *wp32LaunchSlotStore) LookupTestRoutingInfoContext(ctx context.Context, idOrRefKey string) (storage.TestRoutingInfo, error) {
	info, err := s.SQLiteStore.LookupTestRoutingInfoContext(ctx, idOrRefKey)
	if err != nil || !info.Exists {
		return info, err
	}
	s.qmu.Lock()
	if p, ok := s.placements[info.ID]; ok {
		info.ExecutionSlot = p.ExecutionSlot
		info.IntendedSlot = p.IntendedSlot
		if p.PlacementState != "" {
			info.PlacementState = p.PlacementState
		}
		info.GrantSlot = p.GrantSlot
	}
	s.qmu.Unlock()
	return info, nil
}

func (s *wp32LaunchSlotStore) SetTestIntendedSlot(ctx context.Context, id string, intendedSlot int, primaryOwnerID string, primaryGeneration uint64) (bool, error) {
	state, found, err := s.SchedulerLeaseStateContext(ctx, storage.ExecutionLeaseName)
	if err != nil || !found || state.Expired || strings.TrimSpace(state.OwnerID) != strings.TrimSpace(primaryOwnerID) || state.Generation != primaryGeneration {
		return false, nil
	}
	s.qmu.Lock()
	defer s.qmu.Unlock()
	p := s.placements[id]
	p.IntendedSlot = intendedSlot
	s.placements[id] = p
	return true, nil
}

func (s *wp32LaunchSlotStore) IssueTestStartGrantIfLeaseHeld(ctx context.Context, primaryOwnerID string, primaryGeneration uint64, input storage.TestStartGrantInput) (bool, *storage.TestQuotaReservation, error) {
	pState, found, err := s.SchedulerLeaseStateContext(ctx, storage.ExecutionLeaseName)
	if err != nil || !found || pState.Expired || strings.TrimSpace(pState.OwnerID) != strings.TrimSpace(primaryOwnerID) || pState.Generation != primaryGeneration {
		return false, nil, nil
	}
	workerLease, err := storage.ExecutionLeaseNameForSlot(input.TargetSlot)
	if err != nil {
		return true, nil, fmt.Errorf("%w: %v", storage.ErrTestGrantInvalid, err)
	}
	wState, wFound, wErr := s.SchedulerLeaseStateContext(ctx, workerLease)
	if wErr != nil || !wFound || wState.Expired || strings.TrimSpace(wState.OwnerID) != strings.TrimSpace(input.GrantOwnerID) || wState.Generation != input.GrantGeneration {
		return true, nil, fmt.Errorf("%w: target worker lease %q mismatch", storage.ErrTestGrantConflict, workerLease)
	}
	rec, err := s.SQLiteStore.GetTest(input.TestID)
	if err != nil {
		return true, nil, err
	}
	proj, err := s.SQLiteStore.GetProject(normalizeProjectID(rec.ProjectID))
	if err != nil {
		return true, nil, err
	}
	now := time.Now().UTC()
	ws := input.WindowStartAt.UTC()
	if ws.IsZero() {
		ws = now
	}
	s.qmu.Lock()
	defer s.qmu.Unlock()
	if input.GlobalMaxConcurrentTests > 0 {
		count := 0
		for tid := range s.quotas {
			if tid != input.TestID {
				count++
			}
		}
		if count >= input.GlobalMaxConcurrentTests {
			return true, nil, &storage.TestQuotaExceededError{Scope: "global_concurrency", Reason: "global concurrency reached"}
		}
	}
	if proj != nil && (proj.Settings.MaxConcurrentTests > 0 || proj.Settings.MaxVUsers > 0) {
		pCount, pVUsers := 0, 0
		for tid, q := range s.quotas {
			if normalizeProjectID(q.ProjectID) == normalizeProjectID(rec.ProjectID) {
				if tid != input.TestID {
					pCount++
				}
				pVUsers += q.ReservedVUsers
			}
		}
		if proj.Settings.MaxConcurrentTests > 0 && pCount >= proj.Settings.MaxConcurrentTests {
			return true, nil, &storage.TestQuotaExceededError{Scope: "project_concurrency", Reason: "project concurrency reached"}
		}
		bypassVUser := false
		if rec != nil {
			if approval := decodeStoredExecutionPlanApproval(rec.ExecutionPlanApproval); approval != nil &&
				approval.ID != "" && approval.PlanID != "" && approval.PlanContentHash != "" &&
				approval.Policy == "quota_burst" && approval.Status == "approved" &&
				approval.ApprovedPeakVUsers > 0 && input.ReservedVUsers <= approval.ApprovedPeakVUsers {
				bypassVUser = true
			}
		}
		if !bypassVUser && proj.Settings.MaxVUsers > 0 && pVUsers+input.ReservedVUsers > proj.Settings.MaxVUsers {
			return true, nil, &storage.TestQuotaExceededError{Scope: "project_vusers", Reason: "project VUser limit exceeded"}
		}
	}
	cur := s.placements[input.TestID]
	cur.IntendedSlot = input.TargetSlot
	cur.PlacementState = "granted"
	cur.GrantSlot = input.TargetSlot
	cur.GrantOwnerID = input.GrantOwnerID
	cur.GrantGeneration = input.GrantGeneration
	cur.GrantID = input.GrantID
	cur.ReservedVUsers = input.ReservedVUsers
	cur.CapacityWindowStartAt = &ws
	cur.CapacityWindowEndAt = cloneTimePtr(input.WindowEndAt)
	if input.PersistStartMetadata {
		cur.HasStartMetadata = true
		cur.StartAuthorization = input.StartAuthorization
		cur.StartedBySubject = input.StartedBySubject
		cur.StartedByDisplayName = input.StartedByDisplayName
	}
	s.placements[input.TestID] = cur

	qRow := &storage.TestQuotaReservation{
		TestID:                input.TestID,
		ProjectID:             normalizeProjectID(rec.ProjectID),
		ExecutionSlot:         cur.ExecutionSlot,
		State:                 "granted",
		ReservedVUsers:        input.ReservedVUsers,
		PoolID:                input.PoolID,
		RecommendedGenerators: append([]string(nil), input.RecommendedGenerators...),
		WindowStartAt:         ws,
		WindowEndAt:           cloneTimePtr(input.WindowEndAt),
		GrantID:               input.GrantID,
		CreatedAt:             now,
		UpdatedAt:             now,
	}
	s.quotas[input.TestID] = qRow
	out := *qRow
	out.WindowEndAt = cloneTimePtr(qRow.WindowEndAt)
	return true, &out, nil
}

func (s *wp32LaunchSlotStore) VoidTestStartGrantIfLeaseHeld(ctx context.Context, primaryOwnerID string, primaryGeneration uint64, testID, grantID string, verifiedPeerRefusal bool) (bool, bool, error) {
	pState, found, err := s.SchedulerLeaseStateContext(ctx, storage.ExecutionLeaseName)
	if err != nil || !found || pState.Expired || strings.TrimSpace(pState.OwnerID) != strings.TrimSpace(primaryOwnerID) || pState.Generation != primaryGeneration {
		return false, false, nil
	}
	s.qmu.Lock()
	cur, ok := s.placements[testID]
	if !ok || cur.PlacementState != "granted" || (grantID != "" && cur.GrantID != grantID) {
		s.qmu.Unlock()
		return true, false, nil
	}
	s.qmu.Unlock()
	if !verifiedPeerRefusal && cur.GrantSlot >= 1 {
		workerLease, lErr := storage.ExecutionLeaseNameForSlot(cur.GrantSlot)
		if lErr != nil {
			return true, false, lErr
		}
		wState, wFound, wErr := s.SchedulerLeaseStateContext(ctx, workerLease)
		if wErr == nil && wFound && wState.OwnerID == cur.GrantOwnerID && wState.Generation == cur.GrantGeneration {
			return true, false, fmt.Errorf("%w: grant still matches current worker lease", storage.ErrTestGrantConflict)
		}
	}
	s.qmu.Lock()
	defer s.qmu.Unlock()
	cur = s.placements[testID]
	if cur.PlacementState != "granted" || (grantID != "" && cur.GrantID != grantID) {
		return true, false, nil
	}
	if cur.ExecutionGeneration > 0 {
		cur.PlacementState = "bound_idle"
	} else {
		cur.PlacementState = "unbound"
	}
	cur.GrantSlot = 0
	cur.GrantOwnerID = ""
	cur.GrantGeneration = 0
	cur.GrantID = ""
	cur.ReservedVUsers = 0
	s.placements[testID] = cur
	delete(s.quotas, testID)
	return true, true, nil
}

func (s *wp32LaunchSlotStore) SaveTestStartWithGrantAcceptance(test *storage.TestRecord, executionLeaseName, executionLeaseOwnerID string, grant storage.TestStartGrantAcceptance, deploymentLeaseName, authorizedDeploymentOwnerID, authorizedDeploymentTokenHash string) (bool, error) {
	if test == nil {
		return false, errors.New("test is required")
	}
	wState, found, err := s.SchedulerLeaseStateContext(context.Background(), executionLeaseName)
	if err != nil {
		return false, err
	}
	if !found || wState.Expired || strings.TrimSpace(wState.OwnerID) != strings.TrimSpace(executionLeaseOwnerID) || wState.Generation != grant.ExpectedGeneration {
		return false, nil
	}
	slot := 0
	if _, scanErr := fmt.Sscanf(executionLeaseName, "controller-execution-slot-%d", &slot); scanErr != nil {
		return false, scanErr
	}
	if slot < 1 {
		return false, nil
	}
	s.qmu.Lock()
	p := s.placements[test.ID]
	if p.PlacementState != "granted" || p.GrantSlot != slot || p.GrantID != grant.GrantID || p.GrantGeneration != grant.ExpectedGeneration {
		s.qmu.Unlock()
		return false, nil
	}
	p.ExecutionSlot = slot
	p.ExecutionGeneration = grant.ExpectedGeneration
	p.IntendedSlot = slot
	p.PlacementState = "in_window"
	p.GrantSlot = 0
	p.GrantOwnerID = ""
	p.GrantGeneration = 0
	if !strings.EqualFold(strings.TrimSpace(test.Status), "SHAKEOUT") {
		p.GrantID = ""
	}
	if p.HasStartMetadata {
		p.StartAuthorization = test.StartAuthorization
		p.StartedBySubject = test.StartedBySubject
		p.StartedByDisplayName = test.StartedByDisplayName
	}
	s.placements[test.ID] = p
	if q, exists := s.quotas[test.ID]; exists {
		q.State = "active"
		q.ExecutionSlot = slot
		if !strings.EqualFold(strings.TrimSpace(test.Status), "SHAKEOUT") {
			q.GrantID = ""
		}
		q.UpdatedAt = time.Now().UTC()
	}
	s.qmu.Unlock()

	clone := *test
	clone.ExecutionSlot = 0
	clone.IntendedSlot = 0
	clone.GrantSlot = 0
	clone.PlacementState = "unbound"
	if err := s.SQLiteStore.SaveTestStartIfNoDeploymentLease(&clone, deploymentLeaseName, authorizedDeploymentOwnerID, authorizedDeploymentTokenHash); err != nil {
		return false, err
	}
	return true, nil
}

func (s *wp32LaunchSlotStore) SaveTestStartInlineShakeoutLaunch(test *storage.TestRecord, executionLeaseName, executionLeaseOwnerID string, launch storage.TestStartInlineShakeoutLaunch, deploymentLeaseName, authorizedDeploymentOwnerID, authorizedDeploymentTokenHash string) (bool, error) {
	if test == nil {
		return false, errors.New("test is required")
	}
	wState, found, err := s.SchedulerLeaseStateContext(context.Background(), executionLeaseName)
	if err != nil {
		return false, err
	}
	if !found || wState.Expired || strings.TrimSpace(wState.OwnerID) != strings.TrimSpace(executionLeaseOwnerID) || wState.Generation != launch.ExpectedGeneration {
		return false, nil
	}
	slot := 0
	if _, scanErr := fmt.Sscanf(executionLeaseName, "controller-execution-slot-%d", &slot); scanErr != nil {
		return false, scanErr
	}
	if slot < 1 {
		return false, nil
	}
	s.qmu.Lock()
	if s.failInlineShakeoutTestID != "" && test.ID == s.failInlineShakeoutTestID {
		s.qmu.Unlock()
		return true, errors.New("injected inline shakeout persistence failure")
	}
	p := s.placements[test.ID]
	if p.PlacementState != "in_window" || p.ExecutionSlot != slot || p.GrantID != launch.GrantID {
		s.qmu.Unlock()
		return false, nil
	}
	p.ExecutionGeneration = launch.ExpectedGeneration
	p.GrantID = ""
	if p.HasStartMetadata {
		p.StartAuthorization = test.StartAuthorization
		p.StartedBySubject = test.StartedBySubject
		p.StartedByDisplayName = test.StartedByDisplayName
	}
	s.placements[test.ID] = p
	if q, exists := s.quotas[test.ID]; exists {
		q.State = "active"
		q.ExecutionSlot = slot
		q.GrantID = ""
		q.UpdatedAt = time.Now().UTC()
	}
	s.qmu.Unlock()

	clone := *test
	clone.ExecutionSlot = 0
	clone.IntendedSlot = 0
	clone.GrantSlot = 0
	clone.PlacementState = "unbound"
	if err := s.SQLiteStore.SaveTest(&clone); err != nil {
		return false, err
	}
	return true, nil
}

func (s *wp32LaunchSlotStore) SaveTestIfLeaseHeld(test *storage.TestRecord, leaseName, leaseOwnerID string) (bool, error) {
	if test == nil {
		return false, nil
	}
	state, found, err := s.SchedulerLeaseStateContext(context.Background(), leaseName)
	if err != nil {
		return false, err
	}
	if !found || state.Expired || strings.TrimSpace(state.OwnerID) != strings.TrimSpace(leaseOwnerID) {
		return false, nil
	}
	clone := *test
	clone.ExecutionSlot = 0
	clone.IntendedSlot = 0
	clone.GrantSlot = 0
	clone.PlacementState = "unbound"
	if err := s.SQLiteStore.SaveTest(&clone); err != nil {
		return false, err
	}
	s.qmu.Lock()
	p := s.placements[test.ID]
	p.CapacityWindowStartAt = cloneTimePtr(test.CapacityWindowStartAt)
	p.CapacityWindowEndAt = cloneTimePtr(test.CapacityWindowEndAt)
	s.placements[test.ID] = p
	s.qmu.Unlock()
	return true, nil
}

func (s *wp32LaunchSlotStore) UpdateTestStatusIfActiveAndLeaseHeld(id, status string, endedAt *time.Time, errMsg, leaseName, leaseOwnerID string) (storage.TestStatusTransitionResult, error) {
	return s.UpdateTestStatusIfActiveAndLeaseHeldWithSummary(id, status, endedAt, errMsg, "", leaseName, leaseOwnerID)
}

func (s *wp32LaunchSlotStore) UpdateTestStatusIfActiveAndLeaseHeldWithSummary(id, status string, endedAt *time.Time, errMsg, summary, leaseName, leaseOwnerID string) (storage.TestStatusTransitionResult, error) {
	state, found, err := s.SchedulerLeaseStateContext(context.Background(), leaseName)
	if err != nil {
		return storage.TestStatusTransitionFenced, err
	}
	if !found || state.Expired || strings.TrimSpace(state.OwnerID) != strings.TrimSpace(leaseOwnerID) {
		return storage.TestStatusTransitionFenced, nil
	}
	slot := 0
	if leaseName != storage.ExecutionLeaseName {
		_, _ = fmt.Sscanf(leaseName, "controller-execution-slot-%d", &slot)
	}
	s.qmu.Lock()
	p := s.placements[id]
	if slot >= 1 && (p.ExecutionSlot != slot || p.PlacementState != "in_window") {
		s.qmu.Unlock()
		return storage.TestStatusTransitionFenced, nil
	}
	s.qmu.Unlock()

	res, err := s.SQLiteStore.UpdateTestStatusIfActiveWithSummary(id, status, endedAt, errMsg, summary)
	if err != nil {
		return res, err
	}
	if res == storage.TestStatusTransitionUpdated || res == storage.TestStatusTransitionUnchanged {
		upper := strings.ToUpper(strings.TrimSpace(status))
		if upper == "COMPLETE" || upper == "COMPLETED" || upper == "FAILED" || upper == "ABORTED" {
			s.qmu.Lock()
			p = s.placements[id]
			switch upper {
			case "COMPLETE", "COMPLETED", "FAILED":
				p.PlacementState = "completed"
			case "ABORTED":
				if p.ExecutionSlot > 0 {
					p.PlacementState = "bound_idle"
				} else {
					p.PlacementState = "unbound"
				}
			}
			p.GrantSlot = 0
			p.GrantOwnerID = ""
			p.GrantGeneration = 0
			p.GrantID = ""
			p.ReservedVUsers = 0
			s.placements[id] = p
			delete(s.quotas, id)
			s.qmu.Unlock()
		}
	}
	return res, nil
}

func (s *wp32LaunchSlotStore) TransitionTestFromShakeout(transition storage.TestShakeoutTransition) (storage.TestStatusTransitionResult, error) {
	if transition.ExecutionLeaseName != "" && transition.ExecutionLeaseName != storage.ExecutionLeaseName {
		state, found, err := s.SchedulerLeaseStateContext(context.Background(), transition.ExecutionLeaseName)
		if err != nil {
			return storage.TestStatusTransitionFenced, err
		}
		if !found || state.Expired || strings.TrimSpace(state.OwnerID) != strings.TrimSpace(transition.ExecutionLeaseOwnerID) ||
			(transition.ExecutionLeaseGeneration != 0 && state.Generation != transition.ExecutionLeaseGeneration) {
			return storage.TestStatusTransitionFenced, nil
		}
		transitionCopy := transition
		transitionCopy.ExecutionLeaseName = ""
		transitionCopy.ExecutionLeaseOwnerID = ""
		transitionCopy.ExecutionLeaseGeneration = 0
		res, err := s.SQLiteStore.TransitionTestFromShakeout(transitionCopy)
		if err != nil || (res != storage.TestStatusTransitionUpdated && res != storage.TestStatusTransitionUnchanged) {
			return res, err
		}
		s.qmu.Lock()
		p := s.placements[transition.ID]
		if transition.Status == "PENDING" || transition.Status == "QUEUED" || transition.Status == "SHAKEOUT_REVIEW" {
			if transition.ReleaseSlotPlacement && (transition.Status == "PENDING" || transition.Status == "QUEUED") {
				p.ExecutionSlot = 0
				p.ExecutionGeneration = 0
				p.IntendedSlot = 0
				p.PlacementState = "unbound"
			} else if p.ExecutionGeneration > 0 || p.ExecutionSlot >= 1 {
				p.PlacementState = "bound_idle"
			} else {
				p.PlacementState = "unbound"
			}
			p.GrantSlot = 0
			p.GrantOwnerID = ""
			p.GrantGeneration = 0
			p.GrantID = ""
			p.ReservedVUsers = 0
			delete(s.quotas, transition.ID)
		}
		s.placements[transition.ID] = p
		s.qmu.Unlock()
		return res, nil
	}
	return s.SQLiteStore.TransitionTestFromShakeout(transition)
}

func (s *wp32LaunchSlotStore) SaveTestStartIfExecutionLeaseHeldAndNoDeploymentLease(test *storage.TestRecord, executionLeaseName, executionLeaseOwnerID, deploymentLeaseName, authorizedDeploymentOwnerID, authorizedDeploymentTokenHash string) (bool, error) {
	if test == nil {
		return false, errors.New("test is required")
	}
	clone := *test
	clone.EnforceQuotaOnStart = false
	if executionLeaseName == storage.ExecutionLeaseName && test.EnforceQuotaOnStart {
		rec, _ := s.SQLiteStore.GetTest(test.ID)
		projID := storage.DefaultProjectID
		if rec != nil {
			projID = normalizeProjectID(rec.ProjectID)
		} else if test.ProjectID != "" {
			projID = normalizeProjectID(test.ProjectID)
		}
		proj, _ := s.SQLiteStore.GetProject(projID)
		reserved := test.TotalVUsers
		if reserved < 0 {
			reserved = 0
		}
		s.qmu.Lock()
		if test.GlobalMaxConcurrentTests > 0 {
			count := 0
			for tid := range s.quotas {
				if tid != test.ID {
					count++
				}
			}
			if count >= test.GlobalMaxConcurrentTests {
				s.qmu.Unlock()
				return false, &storage.TestQuotaExceededError{Scope: "global_concurrency", Reason: "global concurrent test limit reached"}
			}
		}
		if proj != nil && (proj.Settings.MaxConcurrentTests > 0 || proj.Settings.MaxVUsers > 0) {
			pCount, pVUsers := 0, 0
			for tid, q := range s.quotas {
				if normalizeProjectID(q.ProjectID) == projID && tid != test.ID {
					pCount++
					pVUsers += q.ReservedVUsers
				}
			}
			if proj.Settings.MaxConcurrentTests > 0 && pCount >= proj.Settings.MaxConcurrentTests {
				s.qmu.Unlock()
				return false, &storage.TestQuotaExceededError{Scope: "project_concurrency", Reason: "project concurrent test limit reached"}
			}
			bypassVUser := false
			if approval := decodeStoredExecutionPlanApproval(test.ExecutionPlanApproval); approval != nil &&
				approval.ID != "" && approval.PlanID != "" && approval.PlanContentHash != "" &&
				approval.Policy == "quota_burst" && approval.Status == "approved" &&
				approval.ApprovedPeakVUsers > 0 && reserved <= approval.ApprovedPeakVUsers {
				bypassVUser = true
			}
			if !bypassVUser && proj.Settings.MaxVUsers > 0 && pVUsers+reserved > proj.Settings.MaxVUsers {
				s.qmu.Unlock()
				return false, &storage.TestQuotaExceededError{Scope: "project_vusers", Reason: "project VUser limit exceeded"}
			}
		}
		prevQuota := s.quotas[test.ID]
		now := time.Now().UTC()
		s.quotas[test.ID] = &storage.TestQuotaReservation{
			TestID:         test.ID,
			ProjectID:      projID,
			ExecutionSlot:  0,
			State:          "active",
			ReservedVUsers: reserved,
			WindowStartAt:  now,
			CreatedAt:      now,
			UpdatedAt:      now,
		}
		s.qmu.Unlock()

		saved, err := s.SQLiteStore.SaveTestStartIfExecutionLeaseHeldAndNoDeploymentLease(&clone, executionLeaseName, executionLeaseOwnerID, deploymentLeaseName, authorizedDeploymentOwnerID, authorizedDeploymentTokenHash)
		if !saved || err != nil {
			s.qmu.Lock()
			if prevQuota != nil {
				s.quotas[test.ID] = prevQuota
			} else {
				delete(s.quotas, test.ID)
			}
			s.qmu.Unlock()
		}
		return saved, err
	}
	return s.SQLiteStore.SaveTestStartIfExecutionLeaseHeldAndNoDeploymentLease(&clone, executionLeaseName, executionLeaseOwnerID, deploymentLeaseName, authorizedDeploymentOwnerID, authorizedDeploymentTokenHash)
}

func (s *wp32LaunchSlotStore) TerminateExpiredSchedulerLeaseTerm(ctx context.Context, name, grantOwnerID string, grantGeneration uint64, fenceHeadroom time.Duration) (bool, error) {
	if name == storage.ExecutionLeaseName {
		return s.SQLiteStore.TerminateExpiredSchedulerLeaseTerm(ctx, name, grantOwnerID, grantGeneration, fenceHeadroom)
	}
	s.multiSlotMemoryLeaseStore.mu.Lock()
	defer s.multiSlotMemoryLeaseStore.mu.Unlock()
	row, ok := s.multiSlotMemoryLeaseStore.leases[name]
	if !ok || row.OwnerID != grantOwnerID || row.Generation != grantGeneration {
		return false, nil
	}
	now := time.Now().UTC()
	if row.ExpiresAt.Add(fenceHeadroom).After(now) {
		return false, nil
	}
	row.OwnerID = ""
	row.Generation = grantGeneration + 1
	row.ExpiresAt = now.Add(-time.Second)
	s.multiSlotMemoryLeaseStore.leases[name] = row
	return true, nil
}

type wp32SlowOrBlockingBackend struct {
	mu      sync.Mutex
	entered chan string
	release chan struct{}
	ranSlot atomic.Int32
}

func newWP32BlockingBackend() *wp32SlowOrBlockingBackend {
	return &wp32SlowOrBlockingBackend{
		entered: make(chan string, 8),
		release: make(chan struct{}, 8),
	}
}

func (b *wp32SlowOrBlockingBackend) Run(tr *TestRunner, test *ManagedTest) {
	b.ranSlot.Store(int32(tr.runnerExecutionSlot()))
	started := time.Now().UTC().Truncate(time.Microsecond)
	tr.mu.Lock()
	if tr.tests[test.ID] == test && test.Status == "INITIALIZING" {
		test.Status = "RUNNING"
		test.StartedAt = &started
	}
	fence := test.executionFence
	ctx := test.executionCtx
	tr.mu.Unlock()
	if updater, ok := tr.testStore.(interface {
		UpdateTestStatusIfActiveAndLeaseHeld(string, string, *time.Time, string, string, string) (storage.TestStatusTransitionResult, error)
	}); ok && fence != "" {
		_, _ = updater.UpdateTestStatusIfActiveAndLeaseHeld(test.ID, "RUNNING", nil, "", tr.executionLeaseName(), fence)
	}
	select {
	case b.entered <- test.ID:
	default:
	}
	if ctx == nil {
		ctx = context.Background()
	}
	select {
	case <-b.release:
		_ = tr.completeTestRun(test, "COMPLETE", time.Now().UTC(), "", nil)
	case <-ctx.Done():
		tr.mu.RLock()
		stopping := test.Status == "STOPPING"
		tr.mu.RUnlock()
		finalStatus := "ABORTED"
		if stopping {
			finalStatus = "COMPLETE"
		}
		_ = tr.completeTestRun(test, finalStatus, time.Now().UTC(), "", nil)
	}
}

func seedWP32ControllerInstanceLoad(t *testing.T, store *wp32LaunchSlotStore, node *wp24TestNode, slot int, loadMilli int64) {
	t.Helper()
	s := slot
	if _, err := store.UpsertControllerInstanceContext(context.Background(), storage.ControllerInstanceRecord{
		ID:                node.srv.controllerID,
		ProcessNonce:      node.srv.processNonce,
		InternalAddr:      node.srv.controllerInternalAddress(),
		ExecutionSlot:     &s,
		State:             "accepting",
		WrappingKeyStatus: "healthy",
		LoadScoreMilli:    loadMilli,
	}, 30*time.Second); err != nil {
		t.Fatalf("UpsertControllerInstanceContext(slot=%d): %v", slot, err)
	}
}

func setupWP32LaunchCluster(t *testing.T) (*wp32LaunchSlotStore, *wp24TestNode, *wp24TestNode) {
	t.Helper()
	lstore := newWP32LaunchSlotStore(newMultiSlotMemoryLeaseStore(t, "wp32-launch.db"))
	keyPath, _, _, primary, _ := setupWP24PrimaryAndStandbyWithStore(t, lstore, nil)
	worker := startWP24ControllerNode(t, lstore, "ctrl-worker-1", keyPath)
	acquireAndAwaitWP24Slot(t, worker, 1)
	if err := worker.srv.registerControllerInstanceOnce(context.Background()); err != nil {
		t.Fatalf("register worker: %v", err)
	}
	return lstore, primary, worker
}

func makeWP32LaunchScript(t *testing.T, primary, worker *wp24TestNode, targetURL, id string) *StoredScript {
	t.Helper()
	script := &dsl.Script{
		ID:        id,
		Name:      "Script " + id,
		Version:   "1",
		Protocol:  "http",
		ProjectID: storage.DefaultProjectID,
		Config:    dsl.ScriptConfig{BaseURL: targetURL},
		Actions:   []dsl.Action{{Name: "hit", Type: "request", Method: "GET", Target: "/"}},
	}
	stored, err := primary.srv.runner.StoreScriptDurable(script)
	if err != nil {
		t.Fatalf("StoreScriptDurable(%s): %v", id, err)
	}
	for _, node := range []*wp24TestNode{primary, worker} {
		node.srv.runner.mu.Lock()
		node.srv.runner.scripts[stored.ID] = stored
		node.srv.runner.mu.Unlock()
	}
	return stored
}

func TestScaleOutWP32SlotSelectionAndControllerCapacityWait(t *testing.T) {
	store, primary, worker := setupWP32LaunchCluster(t)
	defer cancelBackgroundSlots(&primary.srv.testMirrorCancel, &worker.srv.testMirrorCancel)

	okTarget := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer okTarget.Close()
	script := makeWP32LaunchScript(t, primary, worker, okTarget.URL, "wp32-sel-script")

	// Register live instances: slot 0 accepting (load 0.1), slot 1 accepting (load 0.1).
	now := time.Now().UTC()
	seedWP32ControllerInstanceLoad(t, store, primary, 0, 100)
	seedWP32ControllerInstanceLoad(t, store, worker, 1, 100)

	testA, err := primary.srv.runner.CreateTest(CreateTestRequest{
		Name:     "Selection A",
		ScriptID: script.ID,
		VUsers:   2,
		Duration: "1m",
	})
	if err != nil {
		t.Fatalf("CreateTest(A): %v", err)
	}
	sel, err := primary.srv.runner.selectEligibleSlotForTest(context.Background(), testA.ID, StartTestOptions{}, false)
	if err != nil || sel.Candidate == nil || sel.Candidate.Slot != 0 {
		t.Fatalf("expected slot 0 when primary healthy, got %+v err=%v", sel, err)
	}

	// Saturate slot 0 (LoadScoreMilli >= 850 threshold) -> routes to worker slot 1.
	seedWP32ControllerInstanceLoad(t, store, primary, 0, 900)
	sel, err = primary.srv.runner.selectEligibleSlotForTest(context.Background(), testA.ID, StartTestOptions{}, false)
	if err != nil || sel.Candidate == nil || sel.Candidate.Slot != 1 {
		t.Fatalf("expected slot 1 when primary saturated, got %+v err=%v", sel, err)
	}

	// Sequential ExecutionPlan test is NOT pinned to slot 0 (WP3.6), so primary saturation spills over to slot 1.
	planRun := &storage.ExecutionPlanRun{
		ID:        "wp32-seq-plan-run",
		PlanID:    "wp32-seq-plan",
		ProjectID: storage.DefaultProjectID,
		RunMode:   "sequential",
		Status:    "RUNNING",
		CreatedAt: now,
		UpdatedAt: now,
	}
	if err := store.SaveExecutionPlanRun(planRun); err != nil {
		t.Fatalf("SaveExecutionPlanRun: %v", err)
	}
	primary.srv.runner.mu.Lock()
	primary.srv.runner.tests[testA.ID].ExecutionPlan = &TestExecutionPlanLink{PlanID: "wp32-seq-plan", PlanRunID: planRun.ID}
	primary.srv.runner.mu.Unlock()
	selSeq, err := primary.srv.runner.selectEligibleSlotForTest(context.Background(), testA.ID, StartTestOptions{}, false)
	if err != nil || selSeq.ControllerCapacityWait || selSeq.Candidate == nil || selSeq.Candidate.Slot != 1 {
		t.Fatalf("expected sequential plan to spill over to slot 1 when primary is saturated, got %+v err=%v", selSeq, err)
	}

	// Parallel test when ALL slots saturated transitions to PENDING with "waiting for controller capacity".
	primary.srv.runner.mu.Lock()
	primary.srv.runner.tests[testA.ID].ExecutionPlan = nil
	primary.srv.runner.mu.Unlock()
	seedWP32ControllerInstanceLoad(t, store, worker, 1, 920)
	if err := primary.srv.runner.StartTest(testA.ID); err != nil {
		t.Fatalf("StartTest when all slots saturated: %v", err)
	}
	got, ok := primary.srv.runner.GetTest(testA.ID)
	if !ok || got.Status != "PENDING" || got.PendingReason != "waiting for controller capacity" {
		t.Fatalf("expected PENDING waiting for controller capacity, got %+v", got)
	}
	rec, err := store.GetTest(testA.ID)
	if err != nil || rec.IntendedSlot != 2 {
		t.Fatalf("expected durable intended_slot=2 (next autoscale slot), got rec=%+v err=%v", rec, err)
	}
}

func TestScaleOutWP32StartTestForwardedToPrimaryAndLaunchedOnWorker(t *testing.T) {
	store, primary, worker := setupWP32LaunchCluster(t)
	defer cancelBackgroundSlots(&primary.srv.testMirrorCancel, &worker.srv.testMirrorCancel)

	backend := newWP32BlockingBackend()
	worker.srv.runner.setExecutionBackend(backend)

	okTarget := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer okTarget.Close()
	script := makeWP32LaunchScript(t, primary, worker, okTarget.URL, "wp32-fwd-script")

	// Primary has no local generators, Worker slot 1 is healthy -> start from Worker forwards to Primary and launches back on Worker!
	primary.srv.runner.generatorAvailabilityOverride = func() error { return errNoUsableGenerator }
	seedWP32ControllerInstanceLoad(t, store, primary, 0, 900)
	seedWP32ControllerInstanceLoad(t, store, worker, 1, 100)

	testObj, err := primary.srv.runner.CreateTest(CreateTestRequest{
		Name:     "Forwarded Worker Start",
		ScriptID: script.ID,
		VUsers:   4,
		Duration: "1m",
	})
	if err != nil {
		t.Fatalf("CreateTest: %v", err)
	}

	// Client sends POST /api/v1/tests/{id}/start to WORKER; routeClassPrimary forwards it to PRIMARY -> grant on WORKER.
	status, _, raw := doWP32JSONRequest(t, http.MethodPost, worker.http.URL+"/api/v1/tests/"+testObj.ID+"/start", map[string]any{})
	if status != http.StatusOK {
		t.Fatalf("POST /start via worker = %d body=%s, want 200", status, string(raw))
	}
	select {
	case enteredID := <-backend.entered:
		if enteredID != testObj.ID {
			t.Fatalf("backend entered %q, want %q", enteredID, testObj.ID)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("worker backend did not enter RUNNING")
	}

	if got := backend.ranSlot.Load(); got != 1 {
		t.Fatalf("backend ran on slot %d, want 1", got)
	}
	rec, err := store.GetTest(testObj.ID)
	if err != nil || rec.PlacementState != "in_window" || rec.ExecutionSlot != 1 {
		t.Fatalf("expected durable in_window slot=1, got %+v err=%v", rec, err)
	}
	if _, err := store.GetTestQuotaReservation(context.Background(), testObj.ID); err != nil {
		t.Fatalf("expected active quota reservation while running, got err=%v", err)
	}

	// Stop from PRIMARY relays stop-test to WORKER and frees quota cleanly.
	stopStatus, _, stopRaw := doWP32JSONRequest(t, http.MethodPost, primary.http.URL+"/api/v1/tests/"+testObj.ID+"/stop", map[string]any{})
	if stopStatus != http.StatusOK {
		t.Fatalf("POST /stop on primary = %d body=%s, want 200", stopStatus, string(stopRaw))
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		cur, _ := store.GetTest(testObj.ID)
		if cur != nil && cur.Status == "COMPLETE" && cur.PlacementState == "completed" {
			if _, qErr := store.GetTestQuotaReservation(context.Background(), testObj.ID); errors.Is(qErr, storage.ErrTestQuotaReservationNotFound) {
				return
			}
		}
		time.Sleep(15 * time.Millisecond)
	}
	cur, _ := store.GetTest(testObj.ID)
	t.Fatalf("run did not finalize on worker after primary stop relay: %+v", cur)
}

func TestScaleOutWP32InlineShakeoutPassAndFailureGateOnWorker(t *testing.T) {
	store, primary, worker := setupWP32LaunchCluster(t)
	defer cancelBackgroundSlots(&primary.srv.testMirrorCancel, &worker.srv.testMirrorCancel)

	backend := newWP32BlockingBackend()
	worker.srv.runner.setExecutionBackend(backend)

	var failShakeout atomic.Bool
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if failShakeout.Load() {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()
	script := makeWP32LaunchScript(t, primary, worker, target.URL, "wp32-shakeout-script")

	seedWP32ControllerInstanceLoad(t, store, primary, 0, 900)
	seedWP32ControllerInstanceLoad(t, store, worker, 1, 100)

	// 1. Failing inline shakeout -> 409 script_shakeout_failed, SHAKEOUT_REVIEW, placement='completed'.
	failShakeout.Store(true)
	tFail, err := primary.srv.runner.CreateTest(CreateTestRequest{
		Name:           "Shakeout Fail Worker",
		ScriptID:       script.ID,
		VUsers:         3,
		Duration:       "1m",
		ScriptShakeout: true,
	})
	if err != nil {
		t.Fatalf("CreateTest(fail): %v", err)
	}
	status, _, raw := doWP32JSONRequest(t, http.MethodPost, primary.http.URL+"/api/v1/tests/"+tFail.ID+"/start", map[string]any{})
	if status != http.StatusConflict || !strings.Contains(string(raw), "script_shakeout_failed") {
		t.Fatalf("expected 409 script_shakeout_failed, got %d body=%s", status, string(raw))
	}
	recFail, _ := store.GetTest(tFail.ID)
	if recFail == nil || recFail.Status != "SHAKEOUT_REVIEW" || recFail.PlacementState != "bound_idle" {
		t.Fatalf("expected SHAKEOUT_REVIEW/bound_idle after shakeout fail, got %+v", recFail)
	}

	// 2. Passing inline shakeout -> SaveTestStartWithGrantAcceptance (SHAKEOUT) -> SaveTestStartInlineShakeoutLaunch (INITIALIZING) -> RUNNING.
	failShakeout.Store(false)
	tPass, err := primary.srv.runner.CreateTest(CreateTestRequest{
		Name:           "Shakeout Pass Worker",
		ScriptID:       script.ID,
		VUsers:         3,
		Duration:       "1m",
		ScriptShakeout: true,
	})
	if err != nil {
		t.Fatalf("CreateTest(pass): %v", err)
	}
	status, _, raw = doWP32JSONRequest(t, http.MethodPost, primary.http.URL+"/api/v1/tests/"+tPass.ID+"/start", map[string]any{})
	if status != http.StatusOK {
		t.Fatalf("expected 200 for passing shakeout launch, got %d body=%s", status, string(raw))
	}
	select {
	case <-backend.entered:
	case <-time.After(3 * time.Second):
		t.Fatalf("worker did not reach RUNNING after passing inline shakeout")
	}
	close(backend.release)
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		recPass, _ := store.GetTest(tPass.ID)
		if recPass != nil && recPass.Status == "COMPLETE" && recPass.PlacementState == "completed" {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	recPass, _ := store.GetTest(tPass.ID)
	t.Fatalf("passing inline shakeout run did not finish: %+v", recPass)
}

func TestScaleOutWP32GrantTimeoutNeverVoidsAndPreWindowRefusalBackoff(t *testing.T) {
	store, primary, worker := setupWP32LaunchCluster(t)
	worker.srv.startTestMirrorCadence()
	defer cancelBackgroundSlots(&primary.srv.testMirrorCancel, &worker.srv.testMirrorCancel)

	backend := newWP32BlockingBackend()
	worker.srv.runner.setExecutionBackend(backend)

	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()
	script := makeWP32LaunchScript(t, primary, worker, target.URL, "wp32-backoff-script")

	seedWP32ControllerInstanceLoad(t, store, primary, 0, 900)
	seedWP32ControllerInstanceLoad(t, store, worker, 1, 100)

	// Part A: Simulated execute-start-grant timeout does NOT void 'granted', and worker 1s poller adopts & starts it!
	tTimeout, err := primary.srv.runner.CreateTest(CreateTestRequest{
		Name:     "Timeout Grant Recovery",
		ScriptID: script.ID,
		VUsers:   2,
		Duration: "1m",
	})
	if err != nil {
		t.Fatalf("CreateTest(timeout): %v", err)
	}
	origCaller := primary.srv.runner.peerCommandCaller
	var dropExecuteGrant atomic.Bool
	dropExecuteGrant.Store(true)
	primary.srv.runner.peerCommandCaller = func(ctx context.Context, slot int, command string, reqBody, respBody any, maxBytes int64) (int, error) {
		if slot == 1 && command == "execute-start-grant" && dropExecuteGrant.Load() {
			return 0, context.DeadlineExceeded
		}
		return origCaller(ctx, slot, command, reqBody, respBody, maxBytes)
	}
	defer func() { primary.srv.runner.peerCommandCaller = origCaller }()

	startErr := primary.srv.runner.StartTest(tTimeout.ID)
	if startErr == nil || !startAdmissionTemporarilyUnavailable(startErr) {
		t.Fatalf("expected temporary start admission error on grant timeout, got %v", startErr)
	}
	// Grant must remain 'granted' (no void on timeout)!
	recTimeout, _ := store.GetTest(tTimeout.ID)
	if recTimeout == nil || recTimeout.PlacementState != "granted" || recTimeout.GrantSlot != 1 {
		t.Fatalf("strict no-void-on-timeout violated: rec=%+v", recTimeout)
	}
	// Worker's 1s grant poller picks it up without re-sending RPC.
	select {
	case enteredID := <-backend.entered:
		if enteredID != tTimeout.ID {
			t.Fatalf("expected worker grant poller to run %s, got %s", tTimeout.ID, enteredID)
		}
	case <-time.After(4 * time.Second):
		t.Fatalf("worker 1s grant poller did not launch un-voided grant %s", tTimeout.ID)
	}
	close(backend.release)
	dropExecuteGrant.Store(false)

	// Part B: Verified pre-window no_usable_generator refusal voids grant, sets backoff, and promotion-wake clears it.
	worker.srv.runner.generatorAvailabilityOverride = func() error { return errNoUsableGenerator }
	tRefuse, err := primary.srv.runner.CreateTest(CreateTestRequest{
		Name:     "PreWindow Generator Refusal",
		ScriptID: script.ID,
		VUsers:   2,
		Duration: "1m",
	})
	if err != nil {
		t.Fatalf("CreateTest(refuse): %v", err)
	}
	refErr := primary.srv.runner.StartTest(tRefuse.ID)
	if !errors.Is(refErr, errNoUsableGenerator) {
		t.Fatalf("expected errNoUsableGenerator, got %v", refErr)
	}
	recRef, _ := store.GetTest(tRefuse.ID)
	if recRef == nil || recRef.PlacementState != "unbound" || recRef.GrantSlot != 0 {
		t.Fatalf("verified pre-window refusal should void grant cleanly, got %+v", recRef)
	}
	if !primary.srv.runner.isSlotInGeneratorWaitBackoff(1, time.Now().UTC()) {
		t.Fatalf("expected generatorWaitBackoffUntil[1] to be active after no_usable_generator refusal")
	}

	// Recovery: clear worker override and send promotion-wake from worker -> Primary clears backoff.
	worker.srv.runner.generatorAvailabilityOverride = nil
	var wakeResp map[string]any
	wakeStatus, wakeErr := worker.srv.postInternalPeerCommand(context.Background(), 0, "promotion-wake", promotionWakeRequest{
		TestID:        tRefuse.ID,
		ExecutionSlot: 1,
		Reason:        "generators_recovered",
	}, &wakeResp, internalCommandMaxBodyBytes)
	if wakeErr != nil || wakeStatus != http.StatusOK {
		t.Fatalf("promotion-wake status=%d err=%v", wakeStatus, wakeErr)
	}
	if primary.srv.runner.isSlotInGeneratorWaitBackoff(1, time.Now().UTC()) {
		t.Fatalf("expected promotion-wake to clear slot 1 generator wait backoff")
	}
}

func TestScaleOutWP32CIRunAndScheduledRunOnWorkerSlot(t *testing.T) {
	store, primary, worker := setupWP32LaunchCluster(t)
	primary.srv.startTestMirrorCadence()
	worker.srv.startTestMirrorCadence()
	defer cancelBackgroundSlots(&primary.srv.testMirrorCancel, &worker.srv.testMirrorCancel)

	backend := newWP32BlockingBackend()
	worker.srv.runner.setExecutionBackend(backend)

	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()
	script := makeWP32LaunchScript(t, primary, worker, target.URL, "wp32-ci-sched-script")
	scenario, err := primary.srv.runner.StoreScenario(CreateScenarioRequest{
		Name:      "WP32 Worker Scenario",
		ProjectID: storage.DefaultProjectID,
		Duration:  "1m",
		Groups: []CreateGroupEntry{
			{Name: "default", ScriptID: script.ID, VUsers: 2},
		},
	})
	if err != nil {
		t.Fatalf("StoreScenario: %v", err)
	}
	worker.srv.runner.mu.Lock()
	worker.srv.runner.scenarios[scenario.ID] = scenario
	worker.srv.runner.mu.Unlock()

	now := time.Now().UTC()
	seedWP32ControllerInstanceLoad(t, store, primary, 0, 900)
	seedWP32ControllerInstanceLoad(t, store, worker, 1, 100)
	// Primary has no local generators while Worker slot 1 does.
	primary.srv.runner.generatorAvailabilityOverride = func() error { return errNoUsableGenerator }

	// 1. POST /api/v1/ci/runs places & runs on worker slot 1.
	proj, err := store.GetProject(storage.DefaultProjectID)
	if err != nil || proj == nil {
		t.Fatalf("GetProject: %v", err)
	}
	policy := ciTestActionsPolicy()
	policy.AllowedTargetHosts = []string{"127.0.0.1"}
	proj.Settings.GitHub.Actions = policy
	if err := store.SaveProject(proj); err != nil {
		t.Fatalf("SaveProject: %v", err)
	}
	publishCheck := false
	scriptRaw, _ := json.Marshal(ciTestScript(target.URL))
	source := ciTestRunSource("1")
	reqBody := ciRunCreateRequest{
		ProjectID:    storage.DefaultProjectID,
		Script:       scriptRaw,
		ScriptPath:   "tests/performance.json",
		Execution:    ciRunExecutionRequest{VUsers: 2, Duration: "1m"},
		Goals:        ciRunGoalsRequest{},
		Source:       source,
		PublishCheck: &publishCheck,
	}
	body, _ := json.Marshal(reqBody)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/ci/runs", bytes.NewReader(body))
	req.Header.Set("Idempotency-Key", "wp32-ci-worker-1")
	claims := &ciBearerClaims{
		ProjectID:         storage.DefaultProjectID,
		Repository:        source.Repository,
		RepositoryID:      source.RepositoryID,
		Ref:               source.Ref,
		SHA:               source.SHA,
		WorkflowRef:       source.WorkflowRef,
		RunID:             source.RunID,
		RunAttempt:        source.RunAttempt,
		Actor:             source.Actor,
		EventName:         source.EventName,
		Environment:       source.Environment,
		RunnerEnvironment: source.RunnerEnvironment,
	}
	req = withAuthenticatedContext(req, authResolution{
		ServiceAccount: &AuthenticatedServiceAccount{ID: "github-actions:12345:9001", Scopes: []string{"tests:run", "results:read"}},
	})
	req = withCIClaims(req, claims)
	rec := httptest.NewRecorder()
	primary.srv.handleCreateCIRun(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("handleCreateCIRun = %d body=%s, want 202", rec.Code, rec.Body.String())
	}
	var ciResp struct {
		TestID string `json:"test_id"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &ciResp)
	select {
	case <-backend.entered:
	case <-time.After(3 * time.Second):
		t.Fatalf("CI run did not start on worker slot 1")
	}
	backend.release <- struct{}{}
	if ciResp.TestID != "" {
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			if cur, _ := store.GetTest(ciResp.TestID); cur != nil && cur.Status == "COMPLETE" {
				if pCur, ok := primary.srv.runner.GetTest(ciResp.TestID); ok && pCur.Status == "COMPLETE" {
					break
				}
			}
			time.Sleep(15 * time.Millisecond)
		}
	}

	// 2. Due ScenarioSchedule materializes & dispatches grant to worker slot 1.
	dueAt := now.Add(-15 * time.Second).Truncate(time.Second)
	schedule := &storage.ScenarioSchedule{
		ID:              "wp32-sched-1",
		ScenarioID:      scenario.ID,
		ProjectID:       storage.DefaultProjectID,
		Revision:        1,
		Name:            "WP32 Worker Schedule",
		CronExpr:        "* * * * *",
		Timezone:        "UTC",
		MissedRunPolicy: "run_latest",
		Enabled:         true,
		NextRunAt:       &dueAt,
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	if err := store.SaveScenarioSchedule(schedule); err != nil {
		t.Fatalf("SaveScenarioSchedule: %v", err)
	}
	primary.srv.runner.mu.Lock()
	if sObj := primary.srv.runner.scenarios[scenario.ID]; sObj != nil {
		sObj.Schedules = append(sObj.Schedules, schedule)
	}
	primary.srv.runner.mu.Unlock()
	sched := primary.srv.scheduler
	if sched == nil {
		sched = newScenarioScheduler(primary.srv.runner)
	}
	if err := sched.RunDueSchedules(); err != nil {
		t.Fatalf("RunDueSchedules: %v", err)
	}
	select {
	case <-backend.entered:
	case <-time.After(3 * time.Second):
		curSched, _ := store.GetScenarioSchedule(schedule.ID)
		t.Fatalf("scheduled run did not execute on worker slot 1 (sched=%+v)", curSched)
	}
	close(backend.release)
}

func TestScaleOutWP32UnreachableWorkerAvoidedAndPinnedWait(t *testing.T) {
	store, primary, worker := setupWP32LaunchCluster(t)
	now := time.Now().UTC()
	seedWP32ControllerInstanceLoad(t, store, primary, 0, 500)
	seedWP32ControllerInstanceLoad(t, store, worker, 1, 50)

	// Mark worker slot 1 unreachable on primary -> unbound placement avoids slot 1
	// and falls back to reachable slot 0; a row already bound to slot 1 remains
	// pinned (P8) and enters controller capacity wait.
	workerAddr := strings.TrimPrefix(worker.http.URL, "http://")
	primary.srv.markPeerUnreachable(worker.srv.controllerID, workerAddr)

	unbound := &ManagedTest{
		ID:        "wp32-unbound-avoid-unreachable",
		ProjectID: storage.DefaultProjectID,
		Name:      "Unbound test",
		Status:    "QUEUED",
		CreatedAt: now,
	}
	primary.srv.runner.mu.Lock()
	primary.srv.runner.tests[unbound.ID] = unbound
	primary.srv.runner.mu.Unlock()

	sel, err := primary.srv.runner.selectEligibleSlotForTest(context.Background(), unbound.ID, StartTestOptions{}, false)
	if err != nil {
		t.Fatalf("selectEligibleSlotForTest(unbound): %v", err)
	}
	if sel.Candidate == nil || sel.Candidate.Slot != 0 {
		t.Fatalf("unbound selection = %+v, want reachable slot 0", sel.Candidate)
	}

	pinned := &ManagedTest{
		ID:             "wp32-pinned-unreachable",
		ProjectID:      storage.DefaultProjectID,
		Name:           "Pinned test",
		Status:         "QUEUED",
		CreatedAt:      now,
		executionSlot:  1,
		placementState: "bound_idle",
	}
	primary.srv.runner.mu.Lock()
	primary.srv.runner.tests[pinned.ID] = pinned
	primary.srv.runner.mu.Unlock()

	pinnedSel, err := primary.srv.runner.selectEligibleSlotForTest(context.Background(), pinned.ID, StartTestOptions{}, false)
	if err != nil {
		t.Fatalf("selectEligibleSlotForTest(pinned): %v", err)
	}
	if pinnedSel.Candidate != nil || !pinnedSel.ControllerCapacityWait || pinnedSel.IntendedSlot != 1 {
		t.Fatalf("pinned selection = %+v, want nil Candidate with ControllerCapacityWait=true and IntendedSlot=1", pinnedSel)
	}
}

func (s *wp32LaunchSlotStore) CheckWorkerSlotEmptinessContext(ctx context.Context, slot int) (storage.WorkerSlotEmptiness, error) {
	empty, err := s.SQLiteStore.CheckWorkerSlotEmptinessContext(ctx, slot)
	if err != nil {
		return empty, err
	}
	leaseName, lErr := storage.ExecutionLeaseNameForSlot(slot)
	if lErr == nil {
		if lState, found, _ := s.SchedulerLeaseStateContext(ctx, leaseName); found && !lState.Expired {
			empty.LiveLease = true
		}
	}
	s.qmu.Lock()
	defer s.qmu.Unlock()
	for tid, p := range s.placements {
		if p.GrantSlot == slot && p.PlacementState == "granted" {
			empty.PendingGrants++
		}
		if p.ExecutionSlot == slot && (p.PlacementState == "in_window" || p.PlacementState == "bound_idle") {
			rec, _ := s.SQLiteStore.GetTest(tid)
			if rec == nil || !isTerminalTestStatus(rec.Status) || p.PlacementState == "in_window" {
				empty.ActiveTests++
			}
		}
	}
	for _, q := range s.quotas {
		if q != nil && q.ExecutionSlot == slot {
			empty.QuotaReservations++
		}
	}
	return empty, nil
}

func (s *wp32LaunchSlotStore) HighestActiveWorkerSlotContext(ctx context.Context) (int, error) {
	maxSlot, err := s.SQLiteStore.HighestActiveWorkerSlotContext(ctx)
	if err != nil {
		return 0, err
	}
	s.qmu.Lock()
	defer s.qmu.Unlock()
	for _, p := range s.placements {
		if p.GrantSlot >= 1 && p.PlacementState == "granted" && p.GrantSlot > maxSlot {
			maxSlot = p.GrantSlot
		}
		if p.ExecutionSlot >= 1 && (p.PlacementState == "in_window" || p.PlacementState == "bound_idle") && p.ExecutionSlot > maxSlot {
			maxSlot = p.ExecutionSlot
		}
	}
	for _, q := range s.quotas {
		if q != nil && q.ExecutionSlot >= 1 && q.ExecutionSlot > maxSlot {
			maxSlot = q.ExecutionSlot
		}
	}
	return maxSlot, nil
}
