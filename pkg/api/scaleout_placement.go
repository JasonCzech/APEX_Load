package api

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

type slotPlacementCandidate struct {
	Slot           int
	ControllerID   string
	OwnerID        string
	Generation     uint64
	LoadScoreMilli int64
}

const generatorWaitBackoffDuration = 3 * time.Second

func (tr *TestRunner) setSlotGeneratorWaitBackoff(slot int) {
	tr.setSlotBackoffWithKind(slot, false)
}

func (tr *TestRunner) setSlotPodCapacityWaitBackoff(slot int) {
	tr.setSlotBackoffWithKind(slot, true)
}

func (tr *TestRunner) setSlotBackoffWithKind(slot int, podCapacityOnly bool) {
	if tr == nil || slot < 0 {
		return
	}
	now := time.Now().UTC()
	tr.slotPlacementMu.Lock()
	if tr.generatorWaitBackoffUntil == nil {
		tr.generatorWaitBackoffUntil = make(map[int]time.Time)
	}
	if tr.generatorWaitBackoffCapacityOnly == nil {
		tr.generatorWaitBackoffCapacityOnly = make(map[int]bool)
	}
	if prevUntil, hasPrev := tr.generatorWaitBackoffUntil[slot]; !hasPrev || !now.Before(prevUntil) {
		delete(tr.generatorWaitBackoffCapacityOnly, slot)
	}
	tr.generatorWaitBackoffUntil[slot] = now.Add(generatorWaitBackoffDuration)
	if !podCapacityOnly {
		tr.generatorWaitBackoffCapacityOnly[slot] = false
	} else if _, exists := tr.generatorWaitBackoffCapacityOnly[slot]; !exists {
		tr.generatorWaitBackoffCapacityOnly[slot] = true
	}
	tr.slotPlacementMu.Unlock()
}

func (tr *TestRunner) clearSlotGeneratorWaitBackoff(slot int) {
	if tr == nil {
		return
	}
	tr.slotPlacementMu.Lock()
	if slot < 0 {
		tr.generatorWaitBackoffUntil = make(map[int]time.Time)
		tr.generatorWaitBackoffCapacityOnly = make(map[int]bool)
	} else {
		if tr.generatorWaitBackoffUntil != nil {
			delete(tr.generatorWaitBackoffUntil, slot)
		}
		if tr.generatorWaitBackoffCapacityOnly != nil {
			delete(tr.generatorWaitBackoffCapacityOnly, slot)
		}
	}
	tr.slotPlacementMu.Unlock()
}

func (tr *TestRunner) isSlotInGeneratorWaitBackoff(slot int, now time.Time) bool {
	if tr == nil {
		return false
	}
	tr.slotPlacementMu.Lock()
	defer tr.slotPlacementMu.Unlock()
	if tr.generatorWaitBackoffUntil == nil {
		return false
	}
	until, ok := tr.generatorWaitBackoffUntil[slot]
	if !ok {
		return false
	}
	if !now.Before(until) {
		delete(tr.generatorWaitBackoffUntil, slot)
		if tr.generatorWaitBackoffCapacityOnly != nil {
			delete(tr.generatorWaitBackoffCapacityOnly, slot)
		}
		return false
	}
	return true
}

func (tr *TestRunner) isSlotPodCapacityBackoff(slot int, now time.Time) bool {
	if !tr.isSlotInGeneratorWaitBackoff(slot, now) {
		return false
	}
	tr.slotPlacementMu.Lock()
	defer tr.slotPlacementMu.Unlock()
	return tr.generatorWaitBackoffCapacityOnly != nil && tr.generatorWaitBackoffCapacityOnly[slot]
}

func (tr *TestRunner) slotGeneratorBackoffKind(slot int, now time.Time) (active bool, podCapacityOnly bool) {
	if tr == nil || slot < 0 {
		return false, false
	}
	tr.slotPlacementMu.Lock()
	defer tr.slotPlacementMu.Unlock()
	if tr.generatorWaitBackoffUntil == nil {
		return false, false
	}
	until, ok := tr.generatorWaitBackoffUntil[slot]
	if !ok {
		return false, false
	}
	if !now.Before(until) {
		delete(tr.generatorWaitBackoffUntil, slot)
		delete(tr.generatorWaitBackoffCapacityOnly, slot)
		return false, false
	}
	return true, tr.generatorWaitBackoffCapacityOnly != nil && tr.generatorWaitBackoffCapacityOnly[slot]
}

func (tr *TestRunner) earliestSlotGeneratorWaitBackoffRemaining(now time.Time) (time.Duration, bool) {
	if tr == nil {
		return 0, false
	}
	tr.slotPlacementMu.Lock()
	defer tr.slotPlacementMu.Unlock()
	if len(tr.generatorWaitBackoffUntil) == 0 {
		return 0, false
	}
	var earliest time.Duration
	found := false
	for slot, until := range tr.generatorWaitBackoffUntil {
		if !now.Before(until) {
			delete(tr.generatorWaitBackoffUntil, slot)
			delete(tr.generatorWaitBackoffCapacityOnly, slot)
			continue
		}
		if tr.generatorWaitBackoffCapacityOnly != nil && tr.generatorWaitBackoffCapacityOnly[slot] {
			continue
		}
		rem := until.Sub(now)
		if !found || rem < earliest {
			earliest = rem
			found = true
		}
	}
	return earliest, found
}

func (s *Server) listSlotPlacementCandidates(ctx context.Context) ([]slotPlacementCandidate, int, error) {
	return s.listSlotPlacementCandidatesForBoundSlot(ctx, -1)
}

func (s *Server) listSlotPlacementCandidatesForBoundSlot(ctx context.Context, allowDrainingBoundSlot int) ([]slotPlacementCandidate, int, error) {
	if s == nil || s.runner == nil {
		return nil, 0, nil
	}
	maxSlots := s.effectiveMaxSlots()
	if maxSlots < 1 {
		maxSlots = 1
	}
	placementThreshold := s.runner.GetSystemSettings().ControllerScaling.PlacementThreshold
	if placementThreshold <= 0 {
		placementThreshold = defaultControllerScalingSettings().PlacementThreshold
	}
	type instanceReader interface {
		ListLiveControllerInstancesContext(ctx context.Context) ([]storage.ControllerInstanceRecord, error)
	}
	type leaseReader interface {
		SchedulerLeaseStateContext(ctx context.Context, name string) (storage.SchedulerLeaseState, bool, error)
	}
	var instances []storage.ControllerInstanceRecord
	if reader, ok := s.store.(instanceReader); ok && reader != nil {
		loaded, err := reader.ListLiveControllerInstancesContext(ctx)
		if err != nil {
			return nil, 0, err
		}
		instances = loaded
	}

	candidates := make([]slotPlacementCandidate, 0, len(instances)+1)
	maxOccupiedSlot := 0
	sawSlotZeroInstance := false
	leaseStore, hasLeaseReader := s.store.(leaseReader)

	for _, inst := range instances {
		if inst.ExecutionSlot == nil || *inst.ExecutionSlot < 0 {
			continue
		}
		slot := *inst.ExecutionSlot
		allowBoundDraining := allowDrainingBoundSlot >= 1 && slot == allowDrainingBoundSlot
		if !allowBoundDraining && slot >= maxSlots {
			continue
		}
		if slot == 0 {
			if s.runner.isPrimaryExecutionLeader() && inst.ID != s.controllerID {
				continue
			}
			sawSlotZeroInstance = true
		}
		if slot < maxSlots && slot > maxOccupiedSlot {
			maxOccupiedSlot = slot
		}
		state := strings.TrimSpace(inst.State)
		if !allowBoundDraining && !s.isSlotOpenForPlacement(slot) {
			continue
		}
		if state != "accepting" && (!allowBoundDraining || state != "draining") {
			continue
		}
		// A worker slot's holder that is not admitted refuses every grant,
		// also while its slot drains and it publishes draining (R8 L5).
		if slot >= 1 && inst.LoadComponents[executionAdmissionClosedComponent] > 0 {
			continue
		}
		if !instanceWrappingKeyHealthyForSessions(inst.WrappingKeyStatus) {
			continue
		}
		if float64(inst.LoadScoreMilli)/1000.0 >= placementThreshold {
			continue
		}
		leaseName, err := storage.ExecutionLeaseNameForSlot(slot)
		if err != nil {
			continue
		}
		var (
			ownerID string
			gen     uint64
		)
		if slot == 0 && s.runner.isPrimaryExecutionLeader() {
			if term, termErr := s.runner.captureExecutionLeaseTerm(); termErr == nil {
				ownerID = term.ownerID
				gen = term.generation
			}
		} else if hasLeaseReader {
			leaseState, found, leaseErr := leaseStore.SchedulerLeaseStateContext(ctx, leaseName)
			if leaseErr != nil || !found || leaseState.Expired || strings.TrimSpace(leaseState.OwnerID) == "" || leaseState.Generation == 0 {
				continue
			}
			if !strings.HasPrefix(leaseState.OwnerID, inst.ID+"/") && leaseState.OwnerID != inst.ID {
				continue
			}
			ownerID = leaseState.OwnerID
			gen = leaseState.Generation
		}
		target, ownerOK := s.resolveSlotOwner(ctx, slot, true)
		if !ownerOK {
			continue
		}
		if target.ControllerID != inst.ID || (slot > 0 && !validatePeerInternalAddr(target.PeerAddr)) {
			continue
		}
		if slot > 0 && s.isPeerMarkedUnreachable(inst.ID, target.PeerAddr, time.Now()) {
			continue
		}
		if ownerID == "" {
			continue
		}
		candidates = append(candidates, slotPlacementCandidate{
			Slot:           slot,
			ControllerID:   inst.ID,
			OwnerID:        ownerID,
			Generation:     gen,
			LoadScoreMilli: inst.LoadScoreMilli,
		})
	}

	// Single-node or unit-test fallback: when no live controller_instances row
	// is registered for slot 0, use Primary's local health & load directly.
	if !sawSlotZeroInstance && s.runner.isPrimaryExecutionLeader() && s.localWrappingKeyHealthyForSessions() {
		snap := s.latestControllerLoad()
		if snap.State == "accepting" && snap.Score < placementThreshold {
			if term, termErr := s.runner.captureExecutionLeaseTerm(); termErr == nil {
				candidates = append(candidates, slotPlacementCandidate{
					Slot:           0,
					ControllerID:   s.controllerID,
					OwnerID:        term.ownerID,
					Generation:     term.generation,
					LoadScoreMilli: int64(snap.Score * 1000),
				})
			}
		}
	}

	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].Slot != candidates[j].Slot {
			return candidates[i].Slot < candidates[j].Slot
		}
		return candidates[i].ControllerID < candidates[j].ControllerID
	})
	return candidates, maxOccupiedSlot, nil
}

type slotSelectionResult struct {
	Candidate                       *slotPlacementCandidate
	PinnedSlot                      *int
	IntendedSlot                    int
	ControllerCapacityWait          bool
	AllCandidatesInBackoff          bool
	AllCandidatesInGeneratorBackoff bool
}

func (tr *TestRunner) selectEligibleSlotForTest(ctx context.Context, testID string, opts StartTestOptions, skipBackoffSlots bool) (slotSelectionResult, error) {
	return tr.selectEligibleSlotExcludingForTest(ctx, testID, opts, skipBackoffSlots, nil)
}

func (tr *TestRunner) selectEligibleSlotExcludingForTest(ctx context.Context, testID string, opts StartTestOptions, skipBackoffSlots bool, excludedSlots map[int]bool) (slotSelectionResult, error) {
	return tr.selectEligibleSlotExcludingForTestWithOptions(ctx, testID, opts, skipBackoffSlots, excludedSlots, false)
}

func (tr *TestRunner) selectEligibleSlotExcludingForTestWithOptions(ctx context.Context, testID string, opts StartTestOptions, skipBackoffSlots bool, excludedSlots map[int]bool, suppressDemandOnEmpty bool) (slotSelectionResult, error) {
	if tr == nil || !tr.scaleOutEnabled {
		c := slotPlacementCandidate{Slot: 0}
		if term, err := tr.captureExecutionLeaseTerm(); err == nil {
			c.OwnerID = term.ownerID
			c.Generation = term.generation
		}
		return slotSelectionResult{Candidate: &c}, nil
	}
	boundIdleSlot := -1
	tr.mu.RLock()
	if cur := tr.tests[tr.resolveRefKeyLocked(testID)]; cur != nil && managedTestEffectivePlacementState(cur) == "bound_idle" && cur.executionSlot >= 1 {
		boundIdleSlot = cur.executionSlot
	}
	tr.mu.RUnlock()

	pinnedSlot, err := tr.resolveTestSlotConstraint(testID)
	if err != nil {
		return slotSelectionResult{}, err
	}
	if opts.prepareOnly && pinnedSlot != nil && *pinnedSlot != 0 {
		return slotSelectionResult{}, fmt.Errorf("%w: test preparations require primary execution slot 0", errSlotPlacementConflict)
	}
	if opts.prepareOnly {
		s := 0
		pinnedSlot = &s
	}

	var (
		candidates      []slotPlacementCandidate
		maxOccupiedSlot int
	)
	if tr.slotCandidateProvider != nil {
		candidates, maxOccupiedSlot, err = tr.slotCandidateProvider(ctx)
		if err != nil {
			return slotSelectionResult{}, errors.Join(errStartAdmissionEvidenceStale, fmt.Errorf("list slot placement candidates: %w", err))
		}
		if boundIdleSlot >= 1 && !excludedSlots[boundIdleSlot] && tr.boundSlotCandidateProvider != nil {
			hasBound := false
			for _, cand := range candidates {
				if cand.Slot == boundIdleSlot {
					hasBound = true
					break
				}
			}
			if !hasBound {
				boundCands, _, boundErr := tr.boundSlotCandidateProvider(ctx, boundIdleSlot)
				if boundErr != nil {
					return slotSelectionResult{}, errors.Join(errStartAdmissionEvidenceStale, fmt.Errorf("list bound slot %d placement candidates: %w", boundIdleSlot, boundErr))
				}
				for _, cand := range boundCands {
					if cand.Slot == boundIdleSlot {
						candidates = append(candidates, cand)
						break
					}
				}
			}
		}
	} else {
		if term, termErr := tr.captureExecutionLeaseTerm(); termErr == nil {
			candidates = []slotPlacementCandidate{{Slot: 0, OwnerID: term.ownerID, Generation: term.generation}}
		}
	}

	maxSlots := tr.effectiveScaleOutMaxSlots()
	if maxSlots < 1 {
		maxSlots = 1
	}
	defaultIntended := maxOccupiedSlot + 1
	if defaultIntended >= maxSlots {
		defaultIntended = maxSlots - 1
	}
	if defaultIntended < 0 {
		defaultIntended = 0
	}
	if pinnedSlot != nil {
		defaultIntended = *pinnedSlot
	}

	now := time.Now().UTC()
	sawMatchingWithoutBackoff := false
	sawGeneratorBackoff := false
	for i := range candidates {
		c := candidates[i]
		if excludedSlots[c.Slot] {
			continue
		}
		if pinnedSlot != nil && c.Slot != *pinnedSlot {
			continue
		}
		sawMatchingWithoutBackoff = true
		if skipBackoffSlots {
			if active, podCapOnly := tr.slotGeneratorBackoffKind(c.Slot, now); active {
				if !podCapOnly {
					sawGeneratorBackoff = true
				}
				continue
			}
		}
		chosen := c
		return slotSelectionResult{
			Candidate:    &chosen,
			PinnedSlot:   pinnedSlot,
			IntendedSlot: chosen.Slot,
		}, nil
	}
	if skipBackoffSlots && sawMatchingWithoutBackoff {
		return slotSelectionResult{
			PinnedSlot:                      pinnedSlot,
			IntendedSlot:                    defaultIntended,
			AllCandidatesInBackoff:          true,
			AllCandidatesInGeneratorBackoff: sawGeneratorBackoff,
		}, nil
	}
	if !suppressDemandOnEmpty && pinnedSlot == nil && tr.scaleOutEnabled && tr.effectiveScaleOutMaxSlots() > 1 && tr.scaleOutDemandHook != nil {
		tr.scaleOutDemandHook("test_placement")
	}
	return slotSelectionResult{
		PinnedSlot:             pinnedSlot,
		IntendedSlot:           defaultIntended,
		ControllerCapacityWait: true,
	}, nil
}

var errSlotPlacementConflict = errors.New("slot placement conflict")

func managedTestHasProjectLiveTables(test *ManagedTest) bool {
	if test == nil {
		return false
	}
	return hasProjectLiveTables(test.DataPools)
}

func (tr *TestRunner) resolveTestSlotConstraint(id string) (*int, error) {
	if tr == nil {
		return nil, nil
	}
	tr.mu.RLock()
	resolvedID := tr.resolveRefKeyLocked(id)
	test := tr.tests[resolvedID]
	if test == nil {
		tr.mu.RUnlock()
		return nil, nil
	}
	executionSlot := test.executionSlot
	grantSlot := test.grantSlot
	durableExecGen := test.durableExecutionGeneration
	placementState := managedTestEffectivePlacementState(test)
	hasProjectLive := managedTestHasProjectLiveTables(test)
	poolID := testAssignedPoolID(test)
	scenarioTargets := collectScenarioSpecificTargets(test.Assignment, test.Groups)
	tr.mu.RUnlock()

	var pinnedSlot *int
	pinTo := func(slot int, reason string) error {
		if slot < 0 {
			return fmt.Errorf("%w: invalid execution slot %d (%s)", errSlotPlacementConflict, slot, reason)
		}
		if pinnedSlot != nil && *pinnedSlot != slot {
			return fmt.Errorf("%w: run requires slot %d (%s) which conflicts with slot %d", errSlotPlacementConflict, slot, reason, *pinnedSlot)
		}
		s := slot
		pinnedSlot = &s
		return nil
	}

	if placementState == "granted" && grantSlot >= 0 {
		if err := pinTo(grantSlot, fmt.Sprintf("granted placement on slot %d", grantSlot)); err != nil {
			return nil, err
		}
	}
	if placementState == "bound_idle" || placementState == "in_window" || (durableExecGen > 0 && executionSlot >= 0) {
		if err := pinTo(executionSlot, fmt.Sprintf("%s affinity to slot %d", firstNonEmpty(placementState, "bound"), executionSlot)); err != nil {
			return nil, err
		}
	}
	if hasProjectLive {
		if err := pinTo(0, "project-scoped live tables require primary slot 0"); err != nil {
			return nil, err
		}
	}
	if poolID != "" && tr.fleetStore != nil {
		pool, err := tr.fleetStore.GetFleetPool(poolID)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil, fmt.Errorf("%w: load fleet pool %q for slot constraint: %w", errSlotPlacementConflict, poolID, err)
			}
			return nil, errors.Join(errStartAdmissionEvidenceStale, fmt.Errorf("load fleet pool %q for slot constraint: %w", poolID, err))
		}
		if pool == nil {
			return nil, fmt.Errorf("%w: load fleet pool %q for slot constraint: pool not found", errSlotPlacementConflict, poolID)
		}
		if err := pinTo(pool.ExecutionSlot, fmt.Sprintf("fleet pool %q is bound to slot %d", poolID, pool.ExecutionSlot)); err != nil {
			return nil, err
		}
	}
	if poolID == "" && len(scenarioTargets) > 0 {
		targetSlot, hasTargetSlot, err := tr.resolveSpecificHostsSlotConstraint(scenarioTargets)
		if err != nil {
			return nil, err
		}
		if hasTargetSlot {
			if err := pinTo(targetSlot, fmt.Sprintf("specific_hosts targets belong to slot %d", targetSlot)); err != nil {
				return nil, err
			}
		}
	}
	return pinnedSlot, nil
}

func collectScenarioSpecificTargets(assign *GeneratorAssignmentSettings, groups []TestGroup) []string {
	seen := make(map[string]struct{})
	var targets []string
	addTarget := func(raw string) {
		t := strings.TrimSpace(raw)
		if t == "" {
			return
		}
		if _, ok := seen[t]; ok {
			return
		}
		seen[t] = struct{}{}
		targets = append(targets, t)
	}
	if assign != nil && strings.EqualFold(strings.TrimSpace(assign.Mode), generatorAssignmentModeSpecificHosts) && strings.TrimSpace(assign.PoolID) == "" {
		for _, target := range assign.SelectedTargets {
			addTarget(target)
		}
	}
	for _, group := range groups {
		if group.Assignment != nil && strings.EqualFold(strings.TrimSpace(group.Assignment.Mode), generatorAssignmentModeSpecificHosts) && strings.TrimSpace(group.Assignment.PoolID) == "" {
			for _, target := range group.Assignment.SelectedTargets {
				addTarget(target)
			}
		}
	}
	return targets
}

func (tr *TestRunner) resolveSpecificHostsSlotConstraint(targets []string) (int, bool, error) {
	if len(targets) == 0 {
		return 0, false, nil
	}
	targetSlotsByKey := make(map[string]int)
	if tr.fleetStore != nil {
		metadata, err := tr.fleetStore.ListGeneratorMetadata(0, 0)
		if err != nil {
			return 0, false, errors.Join(errStartAdmissionEvidenceStale, fmt.Errorf("list generator metadata for specific_hosts slot constraint: %w", err))
		}
		execTargetSlot := make(map[string]int)
		if targetLister, ok := tr.fleetStore.(interface {
			ListExecutionTargets() ([]*storage.ExecutionTarget, error)
		}); ok {
			execTargets, err := targetLister.ListExecutionTargets()
			if err != nil {
				return 0, false, errors.Join(errStartAdmissionEvidenceStale, fmt.Errorf("list execution targets for specific_hosts slot constraint: %w", err))
			}
			for _, et := range execTargets {
				if et != nil && strings.TrimSpace(et.ID) != "" {
					execTargetSlot[strings.TrimSpace(et.ID)] = et.ExecutionSlot
					targetSlotsByKey[strings.TrimSpace(et.ID)] = et.ExecutionSlot
					for _, addr := range parseStaticExecutionTargetAddresses(et) {
						if trimmedAddr := strings.TrimSpace(addr); trimmedAddr != "" {
							targetSlotsByKey[trimmedAddr] = et.ExecutionSlot
							if key := canonicalGeneratorTargetKey(trimmedAddr); key != "" {
								targetSlotsByKey[key] = et.ExecutionSlot
							}
						}
					}
				}
			}
		}
		pools, err := tr.fleetStore.ListFleetPools(0, 0)
		if err != nil {
			return 0, false, errors.Join(errStartAdmissionEvidenceStale, fmt.Errorf("list fleet pools for specific_hosts slot constraint: %w", err))
		}
		for _, pool := range pools {
			if pool == nil {
				continue
			}
			poolCopy := *pool
			members, mErr := tr.fleetStore.ListFleetPoolMembers(pool.ID)
			if mErr != nil {
				if errors.Is(mErr, sql.ErrNoRows) {
					continue
				}
				return 0, false, errors.Join(errStartAdmissionEvidenceStale, fmt.Errorf("list fleet pool %q members for specific_hosts slot constraint: %w", pool.ID, mErr))
			}
			poolCopy.Members = members
			for _, target := range fleetPoolTargets(&poolCopy, metadata) {
				if t := strings.TrimSpace(target); t != "" {
					targetSlotsByKey[t] = pool.ExecutionSlot
					if key := canonicalGeneratorTargetKey(t); key != "" {
						targetSlotsByKey[key] = pool.ExecutionSlot
					}
				}
			}
			if strings.TrimSpace(pool.ExecutionTargetID) != "" {
				if slot, ok := execTargetSlot[strings.TrimSpace(pool.ExecutionTargetID)]; ok {
					targetSlotsByKey[strings.TrimSpace(pool.ExecutionTargetID)] = slot
				}
			}
		}
	}
	if provider, ok := tr.execution.(interface {
		configuredTargetSpecs() []generatorTargetSpec
	}); ok {
		for _, spec := range provider.configuredTargetSpecs() {
			if addr := strings.TrimSpace(spec.Address); addr != "" {
				if _, exists := targetSlotsByKey[addr]; !exists {
					targetSlotsByKey[addr] = max(0, tr.runnerExecutionSlot())
				}
				if key := canonicalGeneratorTargetKey(addr); key != "" {
					if _, exists := targetSlotsByKey[key]; !exists {
						targetSlotsByKey[key] = max(0, tr.runnerExecutionSlot())
					}
				}
			}
		}
	}
	if tr.scaleOutEnabled && tr.rawGeneratorTargetsFn != nil {
		if rawTargets := tr.rawGeneratorTargetsFn(); len(rawTargets) > 0 {
			maxSlots := tr.effectiveScaleOutMaxSlots()
			for candidateSlot := 0; candidateSlot < maxSlots; candidateSlot++ {
				for _, entry := range resolveGeneratorTargetsForSlot(rawTargets, candidateSlot) {
					trimmedEntry := strings.TrimSpace(entry)
					if trimmedEntry == "" {
						continue
					}
					if _, exists := targetSlotsByKey[trimmedEntry]; !exists {
						targetSlotsByKey[trimmedEntry] = candidateSlot
					}
					if key := canonicalGeneratorTargetKey(trimmedEntry); key != "" {
						if _, exists := targetSlotsByKey[key]; !exists {
							targetSlotsByKey[key] = candidateSlot
						}
					}
				}
			}
		}
	}
	resolvedSlot := -1
	for _, target := range targets {
		trimmed := strings.TrimSpace(target)
		slot, ok := parseSlotFromGeneratorTargetName(trimmed)
		if !ok {
			slot, ok = targetSlotsByKey[trimmed]
		}
		if !ok {
			if key := canonicalGeneratorTargetKey(trimmed); key != "" {
				slot, ok = targetSlotsByKey[key]
			}
		}
		if !ok {
			continue
		}
		if resolvedSlot >= 0 && resolvedSlot != slot {
			return 0, false, fmt.Errorf("%w: specific_hosts targets span multiple execution slots (%d and %d)", errSlotPlacementConflict, resolvedSlot, slot)
		}
		resolvedSlot = slot
	}
	if resolvedSlot < 0 {
		return 0, false, nil
	}
	return resolvedSlot, true, nil
}

func parseSlotFromGeneratorTargetName(target string) (int, bool) {
	lower := strings.ToLower(strings.TrimSpace(target))
	for _, marker := range []string{"-generator-slot-", "-slot-"} {
		idx := strings.Index(lower, marker)
		if idx < 0 {
			continue
		}
		rest := lower[idx+len(marker):]
		digits := rest
		for i := 0; i < len(rest); i++ {
			if rest[i] < '0' || rest[i] > '9' {
				digits = rest[:i]
				break
			}
		}
		if digits == "" {
			continue
		}
		slot, err := strconv.Atoi(digits)
		if err == nil && slot >= 0 {
			return slot, true
		}
	}
	return 0, false
}
