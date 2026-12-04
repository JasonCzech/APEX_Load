package api

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/jasonczech/apexload/pkg/storage"
)

var errSlotPlacementConflict = errors.New("slot placement conflict")

func managedTestHasProjectLiveTables(test *ManagedTest) bool {
	if test == nil {
		return false
	}
	return hasProjectLiveTables(test.DataPools) || hasProjectLiveTables(test.scenarioDataPools)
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
	durableExecGen := test.durableExecutionGeneration
	placementState := managedTestEffectivePlacementState(test)
	hasProjectLive := managedTestHasProjectLiveTables(test)
	var planRunID string
	if test.ExecutionPlan != nil {
		planRunID = strings.TrimSpace(test.ExecutionPlan.PlanRunID)
	}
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

	if placementState == "bound_idle" || (durableExecGen > 0 && executionSlot >= 0) {
		if err := pinTo(executionSlot, fmt.Sprintf("bound_idle affinity to slot %d", executionSlot)); err != nil {
			return nil, err
		}
	}
	if hasProjectLive {
		if err := pinTo(0, "project-scoped live tables require primary slot 0"); err != nil {
			return nil, err
		}
	}
	if planRunID != "" && tr.execPlanRunStore != nil {
		if planRun, err := tr.execPlanRunStore.GetExecutionPlanRun(planRunID); err == nil && planRun != nil {
			if strings.EqualFold(strings.TrimSpace(planRun.RunMode), "sequential") {
				if err := pinTo(0, "sequential execution plan runs on slot 0"); err != nil {
					return nil, err
				}
			}
		}
	}
	if poolID != "" && tr.fleetStore != nil {
		pool, err := tr.fleetStore.GetFleetPool(poolID)
		if err != nil {
			return nil, fmt.Errorf("load fleet pool %q for slot constraint: %w", poolID, err)
		}
		if pool != nil {
			if err := pinTo(pool.ExecutionSlot, fmt.Sprintf("fleet pool %q is bound to slot %d", poolID, pool.ExecutionSlot)); err != nil {
				return nil, err
			}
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
		metadata, _ := tr.fleetStore.ListGeneratorMetadata(0, 0)
		execTargetSlot := make(map[string]int)
		if targetLister, ok := tr.fleetStore.(interface {
			ListExecutionTargets() ([]*storage.ExecutionTarget, error)
		}); ok {
			if execTargets, err := targetLister.ListExecutionTargets(); err == nil {
				for _, et := range execTargets {
					if et != nil && strings.TrimSpace(et.ID) != "" {
						execTargetSlot[strings.TrimSpace(et.ID)] = et.ExecutionSlot
						targetSlotsByKey[strings.TrimSpace(et.ID)] = et.ExecutionSlot
					}
				}
			}
		}
		if pools, err := tr.fleetStore.ListFleetPools(0, 0); err == nil {
			for _, pool := range pools {
				if pool == nil {
					continue
				}
				poolCopy := *pool
				if members, mErr := tr.fleetStore.ListFleetPoolMembers(pool.ID); mErr == nil {
					poolCopy.Members = members
				}
				for _, target := range fleetPoolTargets(&poolCopy, metadata) {
					if t := strings.TrimSpace(target); t != "" {
						targetSlotsByKey[t] = pool.ExecutionSlot
					}
				}
				if strings.TrimSpace(pool.ExecutionTargetID) != "" {
					if slot, ok := execTargetSlot[strings.TrimSpace(pool.ExecutionTargetID)]; ok {
						targetSlotsByKey[strings.TrimSpace(pool.ExecutionTargetID)] = slot
					}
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
					targetSlotsByKey[addr] = tr.runnerExecutionSlot()
				}
			}
		}
	}
	resolvedSlot := -1
	for _, target := range targets {
		slot, ok := parseSlotFromGeneratorTargetName(target)
		if !ok {
			slot, ok = targetSlotsByKey[target]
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
