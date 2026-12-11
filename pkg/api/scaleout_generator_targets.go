package api

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

const (
	generatorSlotToken       = "{slot}"
	generatorSlotSuffixToken = "-slot-{slot}"
)

// resolveGeneratorTargetsForSlot resolves an APEXLOAD_GENERATORS list for the
// given controller execution slot. Entries without {slot} belong exclusively to
// slot 0 so un-templated deployments never leak generators onto worker slots.
// Entries containing "-slot-{slot}" collapse to "" on slot 0 and "-slot-<N>" on
// slot N >= 1 (matching apexload-generator vs apexload-generator-slot-1).
// Other entries containing "{slot}" expand "{slot}" to "<slot>".
func resolveGeneratorTargetsForSlot(rawTargets []string, slot int) []string {
	if len(rawTargets) == 0 {
		return nil
	}
	if slot < 0 {
		return nil
	}
	resolved := make([]string, 0, len(rawTargets))
	seen := make(map[string]struct{}, len(rawTargets))
	for _, entry := range rawTargets {
		trimmed := strings.TrimSpace(entry)
		if trimmed == "" {
			continue
		}
		var out string
		switch {
		case strings.Contains(trimmed, generatorSlotSuffixToken):
			if slot == 0 {
				out = strings.ReplaceAll(trimmed, generatorSlotSuffixToken, "")
			} else {
				out = strings.ReplaceAll(trimmed, generatorSlotToken, strconv.Itoa(slot))
			}
		case strings.Contains(trimmed, generatorSlotToken):
			out = strings.ReplaceAll(trimmed, generatorSlotToken, strconv.Itoa(slot))
		default:
			if slot != 0 {
				continue
			}
			out = trimmed
		}
		if out == "" {
			continue
		}
		key := canonicalGeneratorTargetKey(out)
		if key == "" {
			key = out
		}
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		resolved = append(resolved, out)
	}
	return resolved
}

func canonicalGeneratorTargetKey(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	addr := strings.TrimSpace(strings.SplitN(trimmed, "|", 2)[0])
	if addr == "" {
		return ""
	}
	lower := strings.ToLower(addr)
	if strings.HasPrefix(lower, generatorDiscoverySchemePrefix) {
		rest := addr[len(generatorDiscoverySchemePrefix):]
		host, port, err := net.SplitHostPort(rest)
		if err == nil && host != "" && port != "" {
			return generatorDiscoverySchemePrefix + net.JoinHostPort(strings.ToLower(strings.TrimSuffix(host, ".")), port)
		}
		return lower
	}
	host, port, err := net.SplitHostPort(addr)
	if err == nil && host != "" && port != "" {
		return net.JoinHostPort(strings.ToLower(host), port)
	}
	return lower
}

func controllerSlotEndpointName(baseName string, slot int) string {
	base := strings.TrimSpace(baseName)
	if base == "" {
		base = "apexload-controller-active"
	}
	if slot <= 0 {
		return base
	}
	stem := strings.TrimSuffix(base, "-active")
	if stem == "" {
		stem = base
	}
	return fmt.Sprintf("%s-slot-%d", stem, slot)
}

func (s *Server) generatorSelectorForSlot(slot int) string {
	base := ""
	if s != nil {
		base = strings.TrimSpace(s.k8sRestart.GeneratorSelector)
	}
	if slot <= 0 || base == "" {
		return base
	}
	const labelPrefix = "app.kubernetes.io/name="
	if strings.HasPrefix(base, labelPrefix) && !strings.Contains(base, ",") {
		name := strings.TrimSpace(strings.TrimPrefix(base, labelPrefix))
		if name != "" {
			return fmt.Sprintf("%s%s-slot-%d", labelPrefix, name, slot)
		}
	}
	if idx := strings.Index(base, labelPrefix); idx >= 0 {
		rest := base[idx+len(labelPrefix):]
		end := strings.IndexByte(rest, ',')
		name := rest
		suffix := ""
		if end >= 0 {
			name = rest[:end]
			suffix = rest[end:]
		}
		name = strings.TrimSpace(name)
		if name != "" {
			return base[:idx] + labelPrefix + name + fmt.Sprintf("-slot-%d", slot) + suffix
		}
	}
	return base
}

func (s *Server) generatorStatefulSetForSlot(slot int) string {
	base := ""
	if s != nil {
		base = strings.TrimSpace(s.k8sRestart.GeneratorStatefulSet)
	}
	if slot <= 0 || base == "" {
		return base
	}
	if strings.Contains(base, fmt.Sprintf("-slot-%d", slot)) {
		return base
	}
	return fmt.Sprintf("%s-slot-%d", base, slot)
}

func (s *Server) effectiveMaxSlots() int {
	if s == nil || !s.scaleOutEnabled {
		return 1
	}
	deployedCap := s.scaleOutMaxSlots
	if deployedCap > 64 {
		deployedCap = 64
	}
	if s.runner != nil {
		if configured := s.runner.GetSystemSettings().ControllerScaling.MaxSlots; configured >= 1 {
			if configured > 64 {
				configured = 64
			}
			if deployedCap >= 1 && configured > deployedCap {
				if s.maxSlotsClampWarned.CompareAndSwap(false, true) {
					slog.Warn("controller_scaling.max_slots exceeds the deployed scale-out maximum; clamped (SO-49)",
						"configured_max_slots", configured, "deployed_max_slots", deployedCap)
				}
				return deployedCap
			}
			s.maxSlotsClampWarned.Store(false)
			return configured
		}
	}
	if deployedCap >= 1 {
		return deployedCap
	}
	return 8
}

// configuredMaxSlotsClamp reports the stored controller_scaling.max_slots and
// the deployed maximum when the stored value exceeds the deployment (for
// example after a Helm upgrade lowered controller.scaleOut.maxSlots), so the
// clamp effectiveMaxSlots applies is visible to operators.
func (s *Server) configuredMaxSlotsClamp() (configured, deployed int, clamped bool) {
	if s == nil || !s.scaleOutEnabled || s.runner == nil {
		return 0, 0, false
	}
	configured = s.runner.GetSystemSettings().ControllerScaling.MaxSlots
	deployed = min(s.scaleOutMaxSlots, scaleOutMaxSlotsCap)
	if configured < 1 || deployed < 1 {
		return configured, deployed, false
	}
	return configured, deployed, min(configured, scaleOutMaxSlotsCap) > deployed
}

func (s *Server) effectiveStandbys() int {
	if s == nil || !s.scaleOutEnabled {
		return 0
	}
	if s.runner != nil {
		if configured := s.runner.GetSystemSettings().ControllerScaling.Standbys; configured != nil {
			if *configured < 0 {
				return 0
			}
			if *configured > 64 {
				return 64
			}
			return *configured
		}
	}
	if s.scaleOutStandbys > 0 {
		if s.scaleOutStandbys > 64 {
			return 64
		}
		return s.scaleOutStandbys
	}
	return 0
}

func parseStaticExecutionTargetAddresses(target *storage.ExecutionTarget) []string {
	if target == nil || target.Static == nil {
		return nil
	}
	out := make([]string, 0, len(target.Static.Targets))
	seen := make(map[string]struct{}, len(target.Static.Targets))
	for _, raw := range target.Static.Targets {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		if _, dup := seen[trimmed]; dup {
			continue
		}
		seen[trimmed] = struct{}{}
		out = append(out, trimmed)
	}
	return out
}

func executionTargetIsEnabled(target *storage.ExecutionTarget) bool {
	if target == nil {
		return false
	}
	return !strings.EqualFold(strings.TrimSpace(target.Status), "disabled")
}

type slotTargetPartition struct {
	staticTargets      []string
	discoverySpecs     []generatorDiscoverySpec
	otherSlotAddresses map[string]struct{}
	// otherSlotOwners maps every target key (and resolved endpoint) any
	// other slot is configured with to those slots (SO-55).
	otherSlotOwners map[string][]int
	// exclusionComplete is false when an other-slot name never resolved, so
	// otherSlotAddresses may miss its endpoints.
	exclusionComplete bool
	// visibleConfigSlots are the slots whose live controllers publish this
	// controller's APEXLOAD_GENERATORS hash (R2-2).
	visibleConfigSlots map[int]bool
	conflicts          []string
}

func (s *Server) computeSlotTargetPartition(slot int) (*slotTargetPartition, error) {
	if s == nil {
		return &slotTargetPartition{otherSlotAddresses: map[string]struct{}{}}, nil
	}
	maxSlots := 1
	if s.scaleOutEnabled {
		maxSlots = max(s.maxTrackedScaleOutSlots(), slot+1)
	}
	// Resolve env targets per slot first.
	envStaticBySlot := make(map[int][]string, maxSlots)
	envDiscoveryBySlot := make(map[int][]generatorDiscoverySpec, maxSlots)
	envKeySlots := make(map[string]map[int]struct{})
	for candidateSlot := 0; candidateSlot < maxSlots; candidateSlot++ {
		resolved := resolveGeneratorTargetsForSlot(s.rawGeneratorTargets, candidateSlot)
		st, ds := splitGeneratorTargets(resolved)
		envStaticBySlot[candidateSlot] = st
		envDiscoveryBySlot[candidateSlot] = ds
		for _, entry := range st {
			key := canonicalGeneratorTargetKey(entry)
			if key == "" {
				continue
			}
			if envKeySlots[key] == nil {
				envKeySlots[key] = make(map[int]struct{})
			}
			envKeySlots[key][candidateSlot] = struct{}{}
		}
		for _, spec := range ds {
			key := canonicalGeneratorTargetKey(generatorDiscoverySchemePrefix + net.JoinHostPort(spec.Host, spec.Port))
			if key == "" {
				continue
			}
			if envKeySlots[key] == nil {
				envKeySlots[key] = make(map[int]struct{})
			}
			envKeySlots[key][candidateSlot] = struct{}{}
		}
	}

	// Collect pool and static execution target ownership across slots.
	dbKeySlots := make(map[string]map[int]struct{})
	dbStaticBySlot := make(map[int][]string)
	if s.store != nil {
		// SO-69: a missing read would shrink the exclusion list and let the
		// next discovery pass admit another slot's address, so every read
		// error fails the computation (the caller keeps its last partition).
		metadata, err := s.store.ListGeneratorMetadata(0, 0)
		if err != nil {
			return nil, fmt.Errorf("list generator metadata for slot %d target partition: %w", slot, err)
		}
		pools, err := s.store.ListFleetPools(0, 0)
		if err != nil {
			return nil, fmt.Errorf("list fleet pools for slot %d target partition: %w", slot, err)
		}
		for _, pool := range pools {
			if pool == nil {
				continue
			}
			poolCopy := *pool
			if poolCopy.Members == nil {
				members, mErr := s.store.ListFleetPoolMembers(pool.ID)
				if mErr != nil {
					return nil, fmt.Errorf("list fleet pool %s members for slot %d target partition: %w", pool.ID, slot, mErr)
				}
				poolCopy.Members = members
			}
			for _, addr := range fleetPoolTargets(&poolCopy, metadata) {
				trimmed := strings.TrimSpace(addr)
				if trimmed == "" || strings.HasPrefix(trimmed, "reverse://") {
					continue
				}
				key := canonicalGeneratorTargetKey(trimmed)
				if key == "" {
					continue
				}
				if dbKeySlots[key] == nil {
					dbKeySlots[key] = make(map[int]struct{})
				}
				dbKeySlots[key][pool.ExecutionSlot] = struct{}{}
				dbStaticBySlot[pool.ExecutionSlot] = append(dbStaticBySlot[pool.ExecutionSlot], trimmed)
			}
		}
	}
	if s.executionTargetStore != nil {
		execTargets, err := s.executionTargetStore.ListExecutionTargets()
		if err != nil {
			return nil, fmt.Errorf("list execution targets for slot %d target partition: %w", slot, err)
		}
		for _, et := range execTargets {
			if et == nil || !executionTargetIsEnabled(et) || !strings.EqualFold(strings.TrimSpace(et.Kind), "static") {
				continue
			}
			for _, addr := range parseStaticExecutionTargetAddresses(et) {
				key := canonicalGeneratorTargetKey(addr)
				if key == "" {
					continue
				}
				if dbKeySlots[key] == nil {
					dbKeySlots[key] = make(map[int]struct{})
				}
				dbKeySlots[key][et.ExecutionSlot] = struct{}{}
				dbStaticBySlot[et.ExecutionSlot] = append(dbStaticBySlot[et.ExecutionSlot], addr)
			}
		}
	}

	// SO-56: compare the endpoints entries reach, not their spellings. Names
	// (static entries and dns:// fleets, on every slot) are resolved and each
	// resolved host:port joins the key's slot set, so a pod one slot names and
	// another lists by IP (or reaches through a headless service) overlaps, and
	// discovery's IP-keyed exclusion list carries the other slots' resolved
	// addresses.
	resolveCtx, cancelResolve := context.WithTimeout(context.Background(), generatorDiscoveryResolveTimeout)
	defer cancelResolve()
	endpoints := s.newGeneratorEndpointKeys(resolveCtx)
	envFresh := endpoints.expandSlotKeys(envKeySlots)
	dbFresh := endpoints.expandSlotKeys(dbKeySlots)
	// R2-3: an endpoint that reaches a slot only through last-good addresses
	// of a failing name may already belong to another pod; it stays an
	// exclusion but never raises a partition conflict (which would fail the
	// slot's bind on every attempt).

	otherSlotAddresses := make(map[string]struct{})
	conflictSet := make(map[string]struct{})
	recordConflict := func(key string, otherSlot int, staleOnly bool, msg string) {
		if staleOnly {
			slog.Warn("generator target overlap involves an address only a stale name resolution still reports; excluded but not treated as a conflict",
				"slot", slot, "other_slot", otherSlot, "target", key)
			return
		}
		// SO-43: When a worker slot's pool/target overlaps slot 0's configured targets,
		// keep slot 0 operational by quarantining the error to the worker slot rather
		// than failing Primary slot-0 recovery forever.
		if slot == 0 && otherSlot >= 1 {
			slog.Error("slot 0 kept generator target overlapping worker slot; conflict quarantined on worker slot",
				"slot", slot, "other_slot", otherSlot, "target", key, "conflict", msg)
			return
		}
		conflictSet[msg] = struct{}{}
	}

	// Build combined target set for `slot` and check disjointness against all other slots.
	ownKeys := make(map[string]struct{})
	ownStatic := make([]string, 0, len(envStaticBySlot[slot])+len(dbStaticBySlot[slot]))
	appendOwnStatic := func(raw string) {
		key := canonicalGeneratorTargetKey(raw)
		if key == "" {
			return
		}
		if _, dup := ownKeys[key]; dup {
			return
		}
		ownKeys[key] = struct{}{}
		ownStatic = append(ownStatic, raw)
	}
	for _, entry := range envStaticBySlot[slot] {
		appendOwnStatic(entry)
	}
	for _, entry := range dbStaticBySlot[slot] {
		appendOwnStatic(entry)
	}

	// The endpoints the own static entries resolve to. Own dns:// fleets are
	// deliberately not expanded: another slot's explicit member that a fleet
	// happens to resolve to must stay on the exclusion list, so discovery
	// never admits it (the overlap is reported as a conflict on that slot).
	ownNames := make([]string, 0, len(ownKeys))
	for key := range ownKeys {
		ownNames = append(ownNames, key)
	}
	for _, key := range ownNames {
		for _, endpoint := range endpoints.keys(key) {
			ownKeys[endpoint] = struct{}{}
		}
	}

	// Add discovery keys for `slot` to ownKeys.
	for _, spec := range envDiscoveryBySlot[slot] {
		key := canonicalGeneratorTargetKey(generatorDiscoverySchemePrefix + net.JoinHostPort(spec.Host, spec.Port))
		if key != "" {
			ownKeys[key] = struct{}{}
		}
	}

	// Check env overlaps across distinct slots.
	for key, slots := range envKeySlots {
		if _, inOwn := slots[slot]; !inOwn {
			if _, owned := ownKeys[key]; !owned {
				otherSlotAddresses[key] = struct{}{}
			}
			continue
		}
		for other := range slots {
			if other != slot {
				recordConflict(key, other, envFresh.staleOnly(key, slot) || envFresh.staleOnly(key, other), fmt.Sprintf("generator target %s is configured for both slot %d and slot %d", key, slot, other))
			}
		}
	}

	// Check DB pool/execution target overlaps across distinct slots and against any other slot's env targets.
	for key, slots := range dbKeySlots {
		if _, inOwn := slots[slot]; !inOwn {
			if _, owned := ownKeys[key]; !owned {
				otherSlotAddresses[key] = struct{}{}
			}
		} else {
			for other := range slots {
				if other != slot {
					recordConflict(key, other, dbFresh.staleOnly(key, slot) || dbFresh.staleOnly(key, other), fmt.Sprintf("generator target %s is bound in database pools/execution targets to both slot %d and slot %d", key, slot, other))
				}
			}
		}
		if envSlots := envKeySlots[key]; len(envSlots) > 0 {
			for envSlot := range envSlots {
				for dbSlot := range slots {
					if envSlot != dbSlot && (envSlot == slot || dbSlot == slot) {
						otherSlot := dbSlot
						if otherSlot == slot {
							otherSlot = envSlot
						}
						recordConflict(key, otherSlot, envFresh.staleOnly(key, envSlot) || dbFresh.staleOnly(key, dbSlot), fmt.Sprintf("generator target %s is configured for slot %d in APEXLOAD_GENERATORS and slot %d in pools/targets", key, envSlot, dbSlot))
					}
				}
			}
		}
	}

	var conflicts []string
	if len(conflictSet) > 0 {
		conflicts = make([]string, 0, len(conflictSet))
		for msg := range conflictSet {
			conflicts = append(conflicts, msg)
		}
		sort.Strings(conflicts)
	}
	otherSlotOwners := make(map[string][]int)
	for _, keySlots := range []map[string]map[int]struct{}{envKeySlots, dbKeySlots} {
		for key, slots := range keySlots {
			for other := range slots {
				if other != slot && !slices.Contains(otherSlotOwners[key], other) {
					otherSlotOwners[key] = append(otherSlotOwners[key], other)
				}
			}
		}
	}
	// R2-1: one own generator can be spelled differently here and on another
	// slot (a name here, an IP or a dns:// fleet there). Every key of each own
	// entry (its name and every endpoint it resolves to) carries the union of
	// the owners of all of them, so the epoch recovery's lookup by this
	// slot's spelling finds the other slot.
	for _, entry := range ownStatic {
		entryKeys := endpoints.keys(entry)
		var union []int
		for _, key := range entryKeys {
			for _, other := range otherSlotOwners[key] {
				if !slices.Contains(union, other) {
					union = append(union, other)
				}
			}
		}
		if len(union) == 0 {
			continue
		}
		for _, key := range entryKeys {
			otherSlotOwners[key] = append([]int(nil), union...)
		}
	}
	for key := range otherSlotOwners {
		sort.Ints(otherSlotOwners[key])
	}
	return &slotTargetPartition{
		staticTargets:      ownStatic,
		discoverySpecs:     envDiscoveryBySlot[slot],
		otherSlotAddresses: otherSlotAddresses,
		otherSlotOwners:    otherSlotOwners,
		exclusionComplete:  !endpoints.unresolved(),
		visibleConfigSlots: s.visibleGeneratorConfigSlots(resolveCtx, slot),
		conflicts:          conflicts,
	}, nil
}

// slotTargetPartitionTimeout bounds one partition computation (store reads)
// so a stalled database never holds a slot's bind indefinitely (SO-68).
var slotTargetPartitionTimeout = 10 * time.Second

// errSlotTargetBindSuperseded: a term-loss clear happened while the bind's
// partition was being computed; nothing was applied.
var errSlotTargetBindSuperseded = errors.New("slot generator target bind superseded by a term-loss clear; nothing applied")

// computeSlotTargetPartitionBounded runs computeSlotTargetPartition, whose store
// reads take no context, and gives up after slotTargetPartitionTimeout. At most
// one computation per slot runs at a time (review LOW-1): a caller first waits
// (within the same bound) for the slot's running one to finish, so a stalled
// database holds one goroutine per slot instead of one per attempt. A
// computation that is given up on finishes in the background and is dropped.
// A caller never reuses another caller's result: it may predate the change
// this caller binds for.
func (s *Server) computeSlotTargetPartitionBounded(slot int) (*slotTargetPartition, error) {
	timer := time.NewTimer(slotTargetPartitionTimeout)
	defer timer.Stop()
	timeout := func() error {
		return fmt.Errorf("slot %d generator target partition: store reads did not finish within %s", slot, slotTargetPartitionTimeout)
	}
	s.slotPartitionFlightMu.Lock()
	if s.slotPartitionFlights == nil {
		s.slotPartitionFlights = make(map[int]chan struct{})
	}
	sem := s.slotPartitionFlights[slot]
	if sem == nil {
		sem = make(chan struct{}, 1)
		s.slotPartitionFlights[slot] = sem
	}
	s.slotPartitionFlightMu.Unlock()
	select {
	case sem <- struct{}{}:
	case <-timer.C:
		return nil, timeout()
	}
	type result struct {
		partition *slotTargetPartition
		err       error
	}
	done := make(chan result, 1)
	go func() {
		defer func() { <-sem }()
		partition, err := s.computeSlotTargetPartition(slot)
		done <- result{partition, err}
	}()
	select {
	case r := <-done:
		return r.partition, r.err
	case <-timer.C:
		return nil, timeout()
	}
}

func (s *Server) bindAndValidateSlotGeneratorTargets(slot int) error {
	if s == nil || s.runner == nil || !s.scaleOutEnabled {
		return nil
	}
	// SO-68: the partition is computed from the store without slotTargetBindMu
	// held, so the term-loss clear (which takes the lock first) never waits on
	// store I/O. slotTargetBindSeq orders computations. Under slotTargetBindMu,
	// slotTargetClearSeq is the last term-loss clear (a computation started
	// before it is refused with errSlotTargetBindSuperseded) and
	// slotTargetAppliedSeqs[slot] the latest computation applied for that slot
	// (an older one for the same slot is dropped: the newer one is current).
	// Only a bind for the slot this instance actually holds advances its
	// sequence, so a bind(0) on a worker never discards the worker's own bind.
	seq := s.slotTargetBindSeq.Add(1)
	partition, err := s.computeSlotTargetPartitionBounded(slot)
	if err != nil {
		// SO-69: fail closed. The previous partition (and its exclusion
		// list) stays in force.
		slog.Error("slot generator target partition could not be computed; keeping the previous partition", "slot", slot, "error", err)
		return err
	}
	if len(partition.conflicts) > 0 {
		return fmt.Errorf("slot %d generator target configuration conflict: %s", slot, strings.Join(partition.conflicts, "; "))
	}
	s.slotTargetBindMu.Lock()
	if !s.runner.holdsExecutionLeadership() || s.runner.runnerExecutionSlot() != slot {
		s.slotTargetBindMu.Unlock()
		return nil
	}
	if seq < s.slotTargetClearSeq {
		s.slotTargetBindMu.Unlock()
		return errSlotTargetBindSuperseded
	}
	if s.slotTargetAppliedSeqs == nil {
		s.slotTargetAppliedSeqs = make(map[int]uint64)
	}
	if seq < s.slotTargetAppliedSeqs[slot] {
		s.slotTargetBindMu.Unlock()
		return nil
	}
	s.slotTargetAppliedSeqs[slot] = seq
	backend, hasDist := s.runner.getExecutionBackend().(*distributedExecutionBackend)
	if hasDist && backend != nil {
		backend.setSlotTargetOwnership(slot, partition.otherSlotOwners, partition.visibleConfigSlots)
	}
	shouldRunOnce := false
	shouldTrigger := false
	if s.generatorDiscovery != nil {
		slotActivated := hasDist && backend != nil && backend.ActivateSlotBinding(slot)
		if slotActivated {
			s.generatorDiscovery.invalidateApplied()
		}
		wasConfigured := s.generatorDiscovery.isConfiguredOnce()
		s.generatorDiscovery.setSlot(slot, partition.exclusionComplete)
		if s.generatorDiscovery.reconfigureForSlot(partition.staticTargets, partition.discoverySpecs, partition.otherSlotAddresses) {
			if hasDist && backend != nil && len(partition.discoverySpecs) == 0 {
				backend.BindSlotTargets(slot, partition.staticTargets)
			}
			if s.runner.holdsExecutionLeadership() && (len(partition.discoverySpecs) == 0 || slotActivated || !wasConfigured) {
				shouldRunOnce = true
			} else {
				shouldTrigger = true
			}
		}
	} else if hasDist && backend != nil {
		backend.BindSlotTargets(slot, partition.staticTargets)
	}
	s.slotTargetBindMu.Unlock()
	// Always disconnect reverse sessions whose execution target no longer belongs
	// to this slot (not only on slot transitions, e.g. if a drop notification
	// was missed before a Primary restart or pool/target rebind).
	s.disconnectNonOwnedReverseGenerators(slot)
	if shouldRunOnce {
		discoverCtx, cancel := context.WithTimeout(context.Background(), generatorDiscoveryResolveTimeout+time.Second)
		s.generatorDiscovery.runOnce(discoverCtx)
		cancel()
	} else if shouldTrigger {
		s.generatorDiscovery.trigger()
	}
	return nil
}

// clearBoundSlotGeneratorTargets is the term-loss teardown of a slot's
// generator binding under scale-out: reverse sessions are disconnected and the
// slot's targets cleared so a non-owning instance never claims a generator
// across slot boundaries. It does no store I/O.
//
// With scale-out off it does nothing (SO-70): a single-slot term loss,
// including an in-place rotation, keeps reverse sessions and enrolled targets
// exactly as before scale-out existed.
func (s *Server) clearBoundSlotGeneratorTargets() {
	if s == nil || !s.scaleOutEnabled {
		return
	}
	s.slotTargetBindMu.Lock()
	defer s.slotTargetBindMu.Unlock()
	// Supersede every partition computation started before this clear.
	s.slotTargetClearSeq = s.slotTargetBindSeq.Add(1)
	s.reverseLifecycleMu.Lock()
	defer s.reverseLifecycleMu.Unlock()
	if s.reverseGenerators != nil {
		s.reverseGenerators.DisconnectAll()
	}
	s.reverseTargetMu.Lock()
	s.reverseTargetSessions = make(map[string]map[string]struct{})
	s.reverseTargetMu.Unlock()
	if s.runner == nil {
		return
	}
	if s.generatorDiscovery != nil {
		s.generatorDiscovery.clearForStandby()
	}
	if backend, ok := s.runner.getExecutionBackend().(*distributedExecutionBackend); ok && backend != nil {
		backend.ClearSlotTargets()
	}
}

// validateCandidateSlotTargetDisjointness checks that static targets proposed
// for targetSlot in a fleet pool or execution target do not collide with any
// other slot's bound pools, execution targets, or APEXLOAD_GENERATORS entries.
func (s *Server) validateCandidateSlotTargetDisjointness(targetSlot int, candidateAddrs []string, excludePoolID, excludeTargetID string) error {
	if s == nil || !s.scaleOutEnabled || len(candidateAddrs) == 0 {
		return nil
	}
	maxSlots := s.effectiveMaxSlots()
	if targetSlot < 0 || targetSlot >= maxSlots {
		return fmt.Errorf("execution_slot %d is outside configured range [0, %d)", targetSlot, maxSlots)
	}
	// SO-56: compare resolved endpoints, not spellings: each candidate and
	// each other-slot entry (static, dns:// fleet, pool, execution target)
	// yields its own key plus host:port of every address its name resolves to.
	resolveCtx, cancelResolve := context.WithTimeout(context.Background(), generatorDiscoveryResolveTimeout)
	defer cancelResolve()
	endpoints := s.newGeneratorEndpointKeys(resolveCtx)
	wanted := make(map[string]string)
	for _, raw := range candidateAddrs {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" || strings.HasPrefix(trimmed, "reverse://") {
			continue
		}
		for _, key := range endpoints.keys(trimmed) {
			wanted[key] = trimmed
		}
	}
	if len(wanted) == 0 {
		return nil
	}
	overlap := func(entry string) (string, bool) {
		for _, key := range endpoints.keys(entry) {
			if raw, ok := wanted[key]; ok {
				return raw, true
			}
		}
		return "", false
	}
	// Check all other slots' APEXLOAD_GENERATORS entries (static and dns://).
	for other := 0; other < maxSlots; other++ {
		if other == targetSlot {
			continue
		}
		for _, entry := range resolveGeneratorTargetsForSlot(s.rawGeneratorTargets, other) {
			if raw, ok := overlap(entry); ok {
				return fmt.Errorf("generator target %q is already assigned to slot %d via APEXLOAD_GENERATORS", raw, other)
			}
		}
	}
	if s.store != nil {
		// Fail closed: an ownership that cannot be read cannot be disproved.
		metadata, err := s.store.ListGeneratorMetadata(0, 0)
		if err != nil {
			return fmt.Errorf("cannot verify generator target ownership: %w", err)
		}
		pools, err := s.store.ListFleetPools(0, 0)
		if err != nil {
			return fmt.Errorf("cannot verify generator target ownership: %w", err)
		}
		for _, pool := range pools {
			if pool == nil || pool.ID == excludePoolID || pool.ExecutionSlot == targetSlot {
				continue
			}
			poolCopy := *pool
			if poolCopy.Members == nil {
				members, mErr := s.store.ListFleetPoolMembers(pool.ID)
				if mErr != nil {
					return fmt.Errorf("cannot verify generator target ownership: %w", mErr)
				}
				poolCopy.Members = members
			}
			for _, addr := range fleetPoolTargets(&poolCopy, metadata) {
				if raw, ok := overlap(addr); ok {
					return fmt.Errorf("generator target %q is already bound to fleet pool %q on slot %d", raw, pool.ID, pool.ExecutionSlot)
				}
			}
		}
	}
	if s.executionTargetStore != nil {
		execTargets, err := s.executionTargetStore.ListExecutionTargets()
		if err != nil {
			return fmt.Errorf("cannot verify generator target ownership: %w", err)
		}
		for _, et := range execTargets {
			if et == nil || !executionTargetIsEnabled(et) || et.ID == excludeTargetID || et.ExecutionSlot == targetSlot || !strings.EqualFold(strings.TrimSpace(et.Kind), "static") {
				continue
			}
			for _, addr := range parseStaticExecutionTargetAddresses(et) {
				if raw, ok := overlap(addr); ok {
					return fmt.Errorf("generator target %q is already bound to execution target %q on slot %d", raw, et.ID, et.ExecutionSlot)
				}
			}
		}
	}
	return nil
}

// validateCandidatePoolMembersForSlot verifies that proposed pool members do
// not belong to another slot's discovered fleet, reverse target, or cached
// inventory (SO-21).
func (s *Server) validateCandidatePoolMembersForSlot(targetSlot int, members []*storage.FleetPoolMember, excludePoolID, excludeTargetID string) error {
	if s == nil || !s.scaleOutEnabled || len(members) == 0 {
		return nil
	}
	excludePoolID = strings.TrimSpace(excludePoolID)
	excludeTargetID = strings.TrimSpace(excludeTargetID)
	var addresses []string
	var generatorIDs []string
	seenID := make(map[string]struct{}, len(members))
	for _, m := range members {
		if m == nil {
			continue
		}
		if t := strings.TrimSpace(m.Target); t != "" {
			addresses = append(addresses, t)
		}
		if gid := strings.TrimSpace(m.GeneratorID); gid != "" {
			if _, ok := seenID[gid]; !ok {
				seenID[gid] = struct{}{}
				generatorIDs = append(generatorIDs, gid)
			}
		}
	}
	if err := s.validateCandidateSlotTargetDisjointness(targetSlot, addresses, excludePoolID, excludeTargetID); err != nil {
		return err
	}
	// SO-56: a member listed by address is checked against every slot's live
	// inventory too (a generator another slot discovered through DNS is in its
	// inventory by IP), by each endpoint its name resolves to.
	if len(addresses) > 0 {
		resolveCtx, cancelResolve := context.WithTimeout(context.Background(), generatorDiscoveryResolveTimeout)
		endpoints := s.newGeneratorEndpointKeys(resolveCtx)
		for _, addr := range addresses {
			for _, key := range endpoints.keys(addr) {
				if _, ok := seenID[key]; !ok {
					seenID[key] = struct{}{}
					generatorIDs = append(generatorIDs, key)
				}
			}
		}
		cancelResolve()
	}
	if len(generatorIDs) == 0 {
		return nil
	}
	maxSlots := s.effectiveMaxSlots()
	s.scaleOutStateMu.RLock()
	if s.maxObservedScaleOutSlots > maxSlots {
		maxSlots = s.maxObservedScaleOutSlots
	}
	s.scaleOutStateMu.RUnlock()
	ctx := context.Background()
	excludedPoolMemberIDs := make(map[string]struct{})
	excludedPoolMemberKeys := make(map[string]struct{})
	if excludePoolID != "" {
		if fleetReader, ok := s.store.(interface {
			ListFleetPoolMembers(poolID string) ([]*storage.FleetPoolMember, error)
		}); ok && fleetReader != nil {
			if existingMembers, mErr := fleetReader.ListFleetPoolMembers(excludePoolID); mErr == nil {
				for _, em := range existingMembers {
					if em == nil {
						continue
					}
					if id := strings.TrimSpace(em.GeneratorID); id != "" {
						excludedPoolMemberIDs[id] = struct{}{}
						if k := canonicalGeneratorTargetKey(id); k != "" {
							excludedPoolMemberKeys[k] = struct{}{}
						}
					}
					if t := strings.TrimSpace(em.Target); t != "" {
						excludedPoolMemberKeys[canonicalGeneratorTargetKey(t)] = struct{}{}
					}
				}
			}
		}
	}
	matchInventoryEntry := func(entry GeneratorInventoryEntry, gid string) bool {
		if excludePoolID != "" && strings.TrimSpace(entry.FleetPoolID) == excludePoolID {
			return false
		}
		if entryGID := strings.TrimSpace(entry.GeneratorID); entryGID != "" {
			if _, ownedByExcludedPool := excludedPoolMemberIDs[entryGID]; ownedByExcludedPool {
				return false
			}
		}
		if entryPod := strings.TrimSpace(entry.PodName); entryPod != "" {
			if _, ownedByExcludedPool := excludedPoolMemberIDs[entryPod]; ownedByExcludedPool {
				return false
			}
		}
		if entryTarget := canonicalGeneratorTargetKey(strings.TrimSpace(entry.Target)); entryTarget != "" {
			if _, ownedByExcludedPool := excludedPoolMemberKeys[entryTarget]; ownedByExcludedPool {
				return false
			}
		}
		if strings.TrimSpace(entry.GeneratorID) == gid || strings.TrimSpace(entry.PodName) == gid {
			return true
		}
		if target := strings.TrimSpace(entry.Target); target != "" {
			return target == gid || canonicalGeneratorTargetKey(target) == canonicalGeneratorTargetKey(gid)
		}
		return false
	}
	if s.runner != nil {
		ownSlot := s.runner.runnerExecutionSlot()
		if ownSlot != targetSlot {
			ownEntries, _ := s.runner.cachedGeneratorInventorySnapshot()
			for _, gid := range generatorIDs {
				for _, entry := range ownEntries {
					if matchInventoryEntry(entry, gid) {
						return fmt.Errorf("generator %q belongs to slot %d's live inventory, not slot %d", gid, ownSlot, targetSlot)
					}
				}
			}
		}
	}
	if slotCache, ok := s.cache.(slotGeneratorInventoryStore); ok && slotCache != nil {
		for otherSlot := 0; otherSlot < maxSlots; otherSlot++ {
			if otherSlot == targetSlot {
				continue
			}
			entries, err := slotCache.GetSlotGeneratorInventory(ctx, otherSlot)
			if err != nil {
				continue
			}
			for _, gid := range generatorIDs {
				for _, entry := range entries {
					if matchInventoryEntry(entry, gid) {
						return fmt.Errorf("generator %q belongs to slot %d's inventory, not slot %d", gid, otherSlot, targetSlot)
					}
				}
			}
		}
	}
	if s.executionTargetStore != nil {
		type reverseOwnerReader interface {
			GetReverseGeneratorOwner(generatorID string) (string, error)
		}
		if rStore, ok := s.store.(reverseOwnerReader); ok && rStore != nil {
			for _, gid := range generatorIDs {
				targetID, err := rStore.GetReverseGeneratorOwner(gid)
				if err != nil || strings.TrimSpace(targetID) == "" || (excludeTargetID != "" && strings.TrimSpace(targetID) == excludeTargetID) {
					continue
				}
				if et, etErr := s.executionTargetStore.GetExecutionTarget(targetID); etErr == nil && et != nil && executionTargetIsEnabled(et) && et.ExecutionSlot != targetSlot {
					return fmt.Errorf("generator %q is reverse-owned by execution target %q on slot %d, not slot %d", gid, et.ID, et.ExecutionSlot, targetSlot)
				}
			}
		}
	}
	return nil
}

func (s *Server) disconnectNonOwnedReverseGenerators(slot int) {
	if s == nil || s.reverseGenerators == nil {
		return
	}
	s.reverseTargetMu.RLock()
	targetIDs := make([]string, 0, len(s.reverseTargetSessions))
	for targetID := range s.reverseTargetSessions {
		targetIDs = append(targetIDs, targetID)
	}
	s.reverseTargetMu.RUnlock()
	for _, targetID := range targetIDs {
		if !s.executionTargetStillOwnedBySlot(targetID, slot) {
			s.dropReverseTargetsForExecutionTarget(targetID)
		}
	}
}

func runScaleOutFastForwardedPrimaryMutation(ctx context.Context, s *Server, fn func(ownerID string, generation uint64) (bool, bool, error)) (notHeld bool, updated bool, err error) {
	if s == nil || s.leadership == nil {
		return true, false, nil
	}
	var held bool
	callErr := s.leadership.withFastForwardedPrimaryLease(ctx, func(ownerID string, generation uint64) error {
		var fnErr error
		held, updated, fnErr = fn(ownerID, generation)
		return fnErr
	})
	if errors.Is(callErr, errNotExecutionLeader) || (callErr == nil && !held) {
		return true, false, nil
	}
	return false, updated, callErr
}

type dropPoolTargetsRequest struct {
	PoolID            string `json:"pool_id"`
	ExecutionTargetID string `json:"execution_target_id,omitempty"`
}

func (s *Server) checkSlotCapacitySweepClearForRebind(ctx context.Context, newSlot int) (int, error) {
	if s == nil || newSlot < 1 {
		return http.StatusOK, nil
	}
	target := s.resolveTargetForSlot(ctx, newSlot, false, false, true)
	if !target.Unavailable && !target.Local && strings.TrimSpace(target.PeerAddr) != "" {
		var inv slotInventoryResponse
		status, peerErr := s.postInternalPeerCommand(ctx, newSlot, "slot-inventory", struct{}{}, &inv, internalCommandMaxBodyBytes)
		if peerErr == nil && status == http.StatusOK && inv.CapacitySweepActive {
			return http.StatusConflict, fmt.Errorf("target slot %d has an active capacity takeover sweep; retry after sweep finishes", newSlot)
		}
	}
	return http.StatusOK, nil
}

func (s *Server) rebindIdleFleetPoolSlot(r *http.Request, poolID string, oldSlot int, oldTargetID string, newSlot int) (int, error) {
	if s == nil || s.runner == nil || s.store == nil {
		return http.StatusServiceUnavailable, errors.New("controller storage unavailable")
	}
	if !s.scaleOutEnabled {
		return http.StatusBadRequest, errors.New("rebound fleet pool slot requires controller scale-out mode")
	}
	rebindStore, ok := s.store.(interface {
		RebindIdleFleetPoolSlotIfLeaseHeld(ctx context.Context, poolID string, targetSlot int, hasProjectLiveTables func(projectID string) (bool, error), primaryOwnerID string, primaryGeneration uint64) (bool, error)
	})
	if !ok || rebindStore == nil {
		return http.StatusNotImplemented, errors.New("fleet pool slot rebinding is not supported by this storage backend")
	}
	if status, err := s.checkSlotCapacitySweepClearForRebind(r.Context(), newSlot); err != nil {
		return status, err
	}
	var held bool
	var rebindCallErr error
	if s.leadership != nil {
		rebindCallErr = s.leadership.withFastForwardedPrimaryLease(r.Context(), func(ownerID string, generation uint64) error {
			return s.runner.trackDurableWrite(func() error {
				var rebindErr error
				held, rebindErr = rebindStore.RebindIdleFleetPoolSlotIfLeaseHeld(r.Context(), poolID, newSlot, nil, ownerID, generation)
				return rebindErr
			})
		})
	} else {
		term, termErr := s.runner.captureExecutionLeaseTerm()
		if termErr != nil {
			return 0, termErr
		}
		rebindCallErr = s.runner.trackDurableWrite(func() error {
			var rebindErr error
			held, rebindErr = rebindStore.RebindIdleFleetPoolSlotIfLeaseHeld(r.Context(), poolID, newSlot, nil, term.ownerID, term.generation)
			return rebindErr
		})
	}
	if rebindCallErr != nil {
		return classifyFleetPoolRebindError(rebindCallErr)
	}
	if !held {
		return 0, errNotExecutionLeader
	}
	s.dropTargetsFromOldSlotAfterRebind(r.Context(), poolID, oldSlot, oldTargetID, newSlot)
	return http.StatusOK, nil
}

func (s *Server) updateAndRebindIdleFleetPoolSlot(r *http.Request, pool *storage.FleetPool, expectedUpdatedAt time.Time, oldSlot int, oldTargetID string, replaceMembers bool, members []*storage.FleetPoolMember) (int, error) {
	if s == nil || s.runner == nil || s.store == nil {
		return http.StatusServiceUnavailable, errors.New("controller storage unavailable")
	}
	if !s.scaleOutEnabled {
		return http.StatusBadRequest, errors.New("rebound fleet pool slot requires controller scale-out mode")
	}
	rebindStore, ok := s.store.(interface {
		UpdateFleetPoolAndRebindSlotIfLeaseHeld(ctx context.Context, targetSlot int, pool *storage.FleetPool, members []*storage.FleetPoolMember, replaceMembers bool, expectedUpdatedAt time.Time, hasProjectLiveTables func(projectID string) (bool, error), primaryOwnerID string, primaryGeneration uint64) (bool, bool, error)
	})
	if !ok || rebindStore == nil {
		return http.StatusNotImplemented, errors.New("atomic fleet pool slot rebinding is not supported by this storage backend")
	}
	var (
		held          bool
		updated       bool
		rebindCallErr error
	)
	if s.leadership != nil {
		rebindCallErr = s.leadership.withFastForwardedPrimaryLease(r.Context(), func(ownerID string, generation uint64) error {
			return s.runner.trackDurableWrite(func() error {
				var rebindErr error
				held, updated, rebindErr = rebindStore.UpdateFleetPoolAndRebindSlotIfLeaseHeld(
					r.Context(), pool.ExecutionSlot, pool, members, replaceMembers, expectedUpdatedAt, nil, ownerID, generation,
				)
				return rebindErr
			})
		})
	} else {
		term, termErr := s.runner.captureExecutionLeaseTerm()
		if termErr != nil {
			return 0, termErr
		}
		rebindCallErr = s.runner.trackDurableWrite(func() error {
			var rebindErr error
			held, updated, rebindErr = rebindStore.UpdateFleetPoolAndRebindSlotIfLeaseHeld(
				r.Context(), pool.ExecutionSlot, pool, members, replaceMembers, expectedUpdatedAt, nil, term.ownerID, term.generation,
			)
			return rebindErr
		})
	}
	if rebindCallErr != nil {
		return classifyFleetPoolRebindError(rebindCallErr)
	}
	if !held {
		return 0, errNotExecutionLeader
	}
	if !updated {
		return http.StatusConflict, errors.New("fleet pool changed while the update was in flight; reload and retry")
	}
	return http.StatusOK, nil
}

func classifyFleetPoolRebindError(err error) (int, error) {
	switch {
	case errors.Is(err, errNotExecutionLeader):
		return 0, err
	case errors.Is(err, storage.ErrSchedulerLeaseLocalDeadline):
		return http.StatusServiceUnavailable, err
	case errors.Is(err, storage.ErrFleetPoolRebindTargetSlotActive),
		errors.Is(err, storage.ErrFleetPoolRebindPoolBusy),
		errors.Is(err, storage.ErrFleetPoolRebindLiveTablesRequirePrimary):
		return http.StatusConflict, err
	case errors.Is(err, storage.ErrGeneratorAlreadyInPool),
		errors.Is(err, storage.ErrFleetPoolHasActiveProvisioning),
		errors.Is(err, storage.ErrFleetPoolPlacementChanged),
		errors.Is(err, storage.ErrFleetPoolHasLiveCapacity),
		errors.Is(err, storage.ErrCrossSlotGeneratorTargetOverlap):
		return http.StatusConflict, err
	default:
		return http.StatusInternalServerError, err
	}
}

func (s *Server) executionTargetOwnedBySlotState(targetID string, slot int) (owned bool, known bool) {
	targetID = strings.TrimSpace(targetID)
	if s == nil || s.store == nil || targetID == "" {
		return false, true
	}
	targetStore, ok := s.store.(storage.ExecutionTargetStore)
	if !ok || targetStore == nil {
		return false, true
	}
	et, err := targetStore.GetExecutionTarget(targetID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, true
		}
		return false, false
	}
	if et == nil {
		return false, true
	}
	if strings.EqualFold(strings.TrimSpace(et.Status), "disabled") {
		return false, true
	}
	if et.ConnectivityMode != storage.ConnectivityReverse {
		return false, true
	}
	return et.ExecutionSlot == slot, true
}

func (s *Server) executionTargetStillOwnedBySlot(targetID string, slot int) bool {
	owned, known := s.executionTargetOwnedBySlotState(targetID, slot)
	if !known {
		// Fail closed on transient storage errors so live reverse generator sessions
		// are not spuriously disconnected while ownership cannot be disproved.
		return true
	}
	return owned
}

func (s *Server) dropPoolTargetsOnSlot(ctx context.Context, oldSlot int, dropReq dropPoolTargetsRequest, retryTargetID string, guardSlotOwnership bool) {
	if s == nil {
		return
	}
	if oldSlot == 0 {
		s.dropPoolTargetsForCurrentSlot(dropReq)
		return
	}
	if oldSlot < 1 {
		return
	}
	target := s.resolveTargetForSlot(ctx, oldSlot, false, false, true)
	if target.Local {
		if s.runner != nil && s.runner.runnerExecutionSlot() == oldSlot {
			s.dropPoolTargetsForCurrentSlot(dropReq)
		}
		return
	}
	needsRetry := target.Unavailable || strings.TrimSpace(target.PeerAddr) == ""
	if !needsRetry {
		status, peerErr := s.postInternalPeerCommand(ctx, oldSlot, "drop-pool-targets", dropReq, nil, internalCommandMaxBodyBytes)
		needsRetry = peerErr != nil || status >= http.StatusBadRequest
	}
	if needsRetry && s.runner != nil {
		retryKey := "drop-pool-targets:" + dropReq.PoolID + ":" + dropReq.ExecutionTargetID + ":" + strconv.Itoa(oldSlot)
		s.runner.enqueueTermFencedRetry(retryKey, "drop pool targets on owning slot", func() error {
			if guardSlotOwnership && retryTargetID != "" {
				if owned, known := s.executionTargetOwnedBySlotState(retryTargetID, oldSlot); !known {
					return errStartAdmissionEvidenceStale
				} else if owned {
					return nil
				}
			}
			latest := s.resolveTargetForSlot(context.Background(), oldSlot, false, false, true)
			if latest.Local {
				if s.runner != nil && s.runner.runnerExecutionSlot() == oldSlot {
					s.dropPoolTargetsForCurrentSlot(dropReq)
				}
				return nil
			}
			if latest.Unavailable || strings.TrimSpace(latest.PeerAddr) == "" {
				if !s.runner.isRemoteWorkerInWindowLeaseActive(context.Background(), oldSlot) {
					return nil
				}
				return fmt.Errorf("drop-pool-targets slot %d peer endpoint temporarily unavailable", oldSlot)
			}
			rCtx, cancel := context.WithTimeout(context.Background(), forwardedPeerWriteMinWindow)
			defer cancel()
			rStatus, rErr := s.postInternalPeerCommand(rCtx, oldSlot, "drop-pool-targets", dropReq, nil, internalCommandMaxBodyBytes)
			if rErr != nil {
				return rErr
			}
			if rStatus >= http.StatusBadRequest {
				return fmt.Errorf("drop-pool-targets slot %d returned status %d", oldSlot, rStatus)
			}
			return nil
		})
	}
}

func (s *Server) rebindSlotGeneratorTargetsBestEffort(ctx context.Context, slot int) {
	if s == nil {
		return
	}
	if slot == 0 {
		if err := s.bindAndValidateSlotGeneratorTargets(0); err != nil {
			slog.Warn("failed to rebind slot 0 generator targets", "error", err)
		}
		return
	}
	if slot >= 1 {
		s.dropPoolTargetsOnSlot(ctx, slot, dropPoolTargetsRequest{}, "", false)
	}
}

func (s *Server) dropTargetsFromOldSlotAfterRebind(ctx context.Context, poolID string, oldSlot int, oldTargetID string, newSlot int) {
	if s == nil {
		return
	}
	dropReq := dropPoolTargetsRequest{PoolID: poolID, ExecutionTargetID: oldTargetID}
	s.dropPoolTargetsOnSlot(ctx, oldSlot, dropReq, oldTargetID, true)
	if oldSlot == 0 || newSlot == 0 {
		if err := s.bindAndValidateSlotGeneratorTargets(0); err != nil {
			slog.Warn("failed to rebind slot 0 generator targets after slot rebind", "pool_id", poolID, "old_slot", oldSlot, "new_slot", newSlot, "error", err)
		}
	}
	if newSlot >= 1 {
		wakeReq := dropPoolTargetsRequest{PoolID: poolID}
		target := s.resolveTargetForSlot(ctx, newSlot, false, false, true)
		if target.Local {
			if s.runner != nil && s.runner.runnerExecutionSlot() == newSlot {
				s.dropPoolTargetsForCurrentSlot(wakeReq)
			}
			return
		}
		needsRetry := target.Unavailable || strings.TrimSpace(target.PeerAddr) == ""
		if !needsRetry {
			status, peerErr := s.postInternalPeerCommand(ctx, newSlot, "drop-pool-targets", wakeReq, nil, internalCommandMaxBodyBytes)
			needsRetry = peerErr != nil || status >= http.StatusBadRequest
		}
		if needsRetry && s.runner != nil {
			retryKey := "wake-pool-targets:" + poolID + ":" + strconv.Itoa(newSlot)
			s.runner.enqueueTermFencedRetry(retryKey, "refresh rebound pool targets on destination slot", func() error {
				latest := s.resolveTargetForSlot(context.Background(), newSlot, false, false, true)
				if latest.Local {
					if s.runner != nil && s.runner.runnerExecutionSlot() == newSlot {
						s.dropPoolTargetsForCurrentSlot(wakeReq)
					}
					return nil
				}
				if latest.Unavailable || strings.TrimSpace(latest.PeerAddr) == "" {
					if !s.runner.isRemoteWorkerInWindowLeaseActive(context.Background(), newSlot) {
						return nil
					}
					return fmt.Errorf("refresh rebound pool targets slot %d peer endpoint temporarily unavailable", newSlot)
				}
				rCtx, cancel := context.WithTimeout(context.Background(), forwardedPeerWriteMinWindow)
				defer cancel()
				rStatus, rErr := s.postInternalPeerCommand(rCtx, newSlot, "drop-pool-targets", wakeReq, nil, internalCommandMaxBodyBytes)
				if rErr != nil {
					return rErr
				}
				if rStatus >= http.StatusBadRequest {
					return fmt.Errorf("refresh rebound pool targets slot %d returned status %d", newSlot, rStatus)
				}
				return nil
			})
		}
	}
}

type setGeneratorDrainStateRequest struct {
	Target     string `json:"target"`
	DrainState string `json:"drain_state"`
}

func (s *Server) handleInternalSetGeneratorDrainState(w http.ResponseWriter, r *http.Request) {
	if s == nil || s.runner == nil || !s.runner.holdsExecutionLeadership() {
		writeNotExecutionLeader(w, "", errNotExecutionLeader)
		return
	}
	var req setGeneratorDrainStateRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	req.Target = strings.TrimSpace(req.Target)
	req.DrainState = strings.TrimSpace(req.DrainState)
	if req.Target == "" {
		writeError(w, http.StatusBadRequest, "target is required")
		return
	}
	if req.DrainState == "" {
		req.DrainState = "draining"
	}
	s.bestEffortDrainGeneratorState(req.Target, req.DrainState)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) dropPoolTargetsForCurrentSlot(req dropPoolTargetsRequest) {
	if s == nil || s.runner == nil || !s.runner.holdsExecutionLeadership() {
		return
	}
	if s.leadership != nil {
		s.leadership.syncFastForwardedLeaseGeneration(context.Background())
	}
	targetID := strings.TrimSpace(req.ExecutionTargetID)
	ownSlot := s.runner.runnerExecutionSlot()
	if targetID != "" && !s.executionTargetStillOwnedBySlot(targetID, ownSlot) {
		s.dropReverseTargetsForExecutionTarget(targetID)
	}
	if err := s.bindAndValidateSlotGeneratorTargets(ownSlot); err != nil {
		slog.Warn("failed to rebind current slot generator targets", "slot", ownSlot, "pool_id", req.PoolID, "target_id", targetID, "error", err)
	}
}

func (s *Server) handleInternalDropPoolTargets(w http.ResponseWriter, r *http.Request) {
	if s == nil || s.runner == nil || !s.runner.holdsExecutionLeadership() {
		writeNotExecutionLeader(w, "", errNotExecutionLeader)
		return
	}
	var req dropPoolTargetsRequest
	if r.Body != nil && r.ContentLength != 0 {
		if !decodeJSONBody(w, r, &req) {
			return
		}
	}
	s.dropPoolTargetsForCurrentSlot(req)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":             true,
		"execution_slot": s.runner.runnerExecutionSlot(),
	})
}

func (s *Server) resolveGeneratorOwnerSlot(ctx context.Context, r *http.Request, forceFresh bool) int {
	idOrTarget := ""
	if r != nil {
		if peeked, ok := peekedGeneratorTargetFromContext(r.Context()); ok && peeked != "" {
			idOrTarget = peeked
		}
		if idOrTarget == "" {
			idOrTarget = strings.TrimSpace(r.PathValue("id"))
		}
	}
	if slot, found := s.lookupGeneratorSlot(ctx, idOrTarget); found {
		return slot
	}
	if r != nil && s.store != nil {
		if poolID, ok := peekedPoolIDFromContext(r.Context()); ok && poolID != "" {
			if pool, err := s.store.GetFleetPool(poolID); err == nil && pool != nil {
				if pool.ExecutionSlot == 0 {
					return 0
				}
				if _, ownerOK := s.resolveSlotOwner(ctx, pool.ExecutionSlot, forceFresh); ownerOK {
					return pool.ExecutionSlot
				}
				if r.Method == http.MethodPatch {
					return 0
				}
				return pool.ExecutionSlot
			}
		}
	}
	return 0
}

func (s *Server) lookupGeneratorSlot(ctx context.Context, idOrTarget string) (int, bool) {
	id := strings.TrimSpace(idOrTarget)
	if id == "" || s == nil {
		return 0, false
	}
	maxSlots := s.effectiveMaxSlots()
	scanSlots := maxSlots
	s.scaleOutStateMu.RLock()
	if s.maxObservedScaleOutSlots > scanSlots {
		scanSlots = s.maxObservedScaleOutSlots
	}
	s.scaleOutStateMu.RUnlock()
	for slot := 0; slot < scanSlots; slot++ {
		if sts := s.generatorStatefulSetForSlot(slot); sts != "" && sts == id {
			return slot, true
		}
	}
	key := canonicalGeneratorTargetKey(id)
	matchKey := func(candidate string) bool {
		c := strings.TrimSpace(candidate)
		if c == "" {
			return false
		}
		return c == id || (key != "" && canonicalGeneratorTargetKey(c) == key)
	}
	if s.runner != nil {
		ownEntries, _ := s.runner.cachedGeneratorInventorySnapshot()
		for _, entry := range ownEntries {
			if (matchKey(entry.GeneratorID) || matchKey(entry.Target) || matchKey(entry.PodName)) && s.runner.runnerExecutionSlot() >= 0 {
				return s.runner.runnerExecutionSlot(), true
			}
		}
	}
	if slotCache, ok := s.cache.(slotGeneratorInventoryStore); ok && slotCache != nil {
		for slot := 0; slot < scanSlots; slot++ {
			entries, err := slotCache.GetSlotGeneratorInventory(ctx, slot)
			if err != nil {
				continue
			}
			for _, entry := range entries {
				if matchKey(entry.GeneratorID) || matchKey(entry.Target) || matchKey(entry.PodName) {
					return slot, true
				}
			}
		}
	}
	if s.store != nil {
		poolSlot := make(map[string]int)
		if pools, err := s.store.ListFleetPools(0, 0); err == nil {
			for _, p := range pools {
				if p == nil {
					continue
				}
				poolSlot[p.ID] = p.ExecutionSlot
				members := p.Members
				if members == nil {
					if loaded, mErr := s.store.ListFleetPoolMembers(p.ID); mErr == nil {
						members = loaded
					}
				}
				for _, m := range members {
					if m != nil && (matchKey(m.GeneratorID) || matchKey(m.Target)) {
						return p.ExecutionSlot, true
					}
				}
			}
		}
		if metadata, err := s.store.ListGeneratorMetadata(0, 0); err == nil {
			for _, m := range metadata {
				if m == nil {
					continue
				}
				if matchKey(m.GeneratorID) || matchKey(m.Target) {
					if m.FleetPoolID != nil {
						if slot, ok := poolSlot[strings.TrimSpace(*m.FleetPoolID)]; ok {
							return slot, true
						}
					}
				}
			}
		}
	}
	if s.executionTargetStore != nil {
		if targets, err := s.executionTargetStore.ListExecutionTargets(); err == nil {
			for _, et := range targets {
				if et == nil || !strings.EqualFold(strings.TrimSpace(et.Kind), "static") {
					continue
				}
				for _, addr := range parseStaticExecutionTargetAddresses(et) {
					if matchKey(addr) {
						return et.ExecutionSlot, true
					}
				}
			}
		}
	}
	for candidateSlot := 0; candidateSlot < scanSlots; candidateSlot++ {
		for _, entry := range resolveGeneratorTargetsForSlot(s.rawGeneratorTargets, candidateSlot) {
			if matchKey(entry) {
				return candidateSlot, true
			}
		}
	}
	if slot, ok := parseSlotFromGeneratorTargetName(id); ok && slot >= 0 && slot < maxSlots {
		return slot, true
	}
	return 0, false
}

func (s *Server) resolvePoolOwnerSlot(ctx context.Context, r *http.Request) int {
	if s == nil || s.store == nil || r == nil {
		return 0
	}
	if poolID, ok := peekedPoolIDFromContext(r.Context()); ok && poolID != "" {
		if pool, err := s.store.GetFleetPool(poolID); err == nil && pool != nil {
			return pool.ExecutionSlot
		}
		return 0
	}
	reqID := strings.TrimSpace(r.PathValue("id"))
	if reqID == "" {
		return 0
	}
	if req, err := s.store.GetProvisioningRequest(reqID); err == nil && req != nil {
		if strings.TrimSpace(req.FleetPoolID) != "" {
			if pool, pErr := s.store.GetFleetPool(req.FleetPoolID); pErr == nil && pool != nil {
				return pool.ExecutionSlot
			}
		}
		return req.ExecutionSlot
	}
	return 0
}

func (s *Server) requireGeneratorExecutionSlot(w http.ResponseWriter, r *http.Request, idOrTarget string) bool {
	if !s.requireExecutionLeader(w) {
		return false
	}
	if s == nil || s.runner == nil {
		return true
	}
	ownSlot := s.runner.runnerExecutionSlot()
	if !s.scaleOutEnabled {
		if ownSlot != 0 {
			writeError(w, http.StatusConflict, errPrimarySlotRequired.Error())
			return false
		}
		return true
	}
	slot, found := s.lookupGeneratorSlot(r.Context(), idOrTarget)
	if !found && r != nil && s.store != nil {
		if poolID, ok := peekedPoolIDFromContext(r.Context()); ok && poolID != "" {
			if pool, err := s.store.GetFleetPool(poolID); err == nil && pool != nil {
				if pool.ExecutionSlot == ownSlot {
					return true
				}
				if ownSlot == 0 && pool.ExecutionSlot >= 1 && r.Method == http.MethodPatch {
					if _, ownerOK := s.resolveSlotOwner(r.Context(), pool.ExecutionSlot, true); !ownerOK {
						return true
					}
				}
				writeOwnerSlotMismatchConflict(w, fmt.Sprintf("fleet pool %q belongs to execution slot %d (this controller holds slot %d)", poolID, pool.ExecutionSlot, ownSlot))
				return false
			}
		}
	}
	if (!found && ownSlot != 0) || (found && slot != ownSlot) {
		writeOwnerSlotMismatchConflict(w, fmt.Sprintf("generator %q belongs to execution slot %d (this controller holds slot %d)", strings.TrimSpace(idOrTarget), slot, ownSlot))
		return false
	}
	return true
}
