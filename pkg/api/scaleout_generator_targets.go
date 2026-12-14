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
	"sync"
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
	// conflicts fail the bind: one generator that entries in force on two
	// worker slots reach.
	conflicts []string
	// yieldConflicts are overlaps reported on execution readiness without
	// failing the bind (SO-43): with slot 0 (the worker drops its entry), or
	// between worker slots' dns:// fleets on a generator slot 0 reaches
	// (every worker excludes it).
	yieldConflicts []string
	// withheld counts the generators this slot is configured with but does
	// not use: entries dropped because slot 0 reaches them and own dns://
	// fleet addresses another slot has.
	withheld int
	// unverifiedSlot0Names are slot 0's generator names this controller
	// could not resolve now (never resolved, or only last-good addresses).
	// A worker slot's bind with any only narrows the partition in force.
	unverifiedSlot0Names []string
}

func (s *Server) computeSlotTargetPartition(slot int) (*slotTargetPartition, error) {
	return s.computeSlotTargetPartitionWith(slot, false)
}

// computeSlotTargetPartitionWith computes slot's partition. With freshSlot0
// (a worker slot's discovery is about to add generators, R5 M1) slot 0's
// names are looked up now instead of served from the name cache, and the
// answers are cached for the computations that follow.
func (s *Server) computeSlotTargetPartitionWith(slot int, freshSlot0 bool) (*slotTargetPartition, error) {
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
	// slot0Entries: every entry slot 0 is configured with, on a worker slot.
	var slot0Entries []string
	if slot != 0 {
		slot0Entries = append(append([]string(nil), envStaticBySlot[0]...), dbStaticBySlot[0]...)
		slot0Entries = append(slot0Entries, generatorDiscoverySpecKeys(envDiscoveryBySlot[0])...)
		if freshSlot0 {
			endpoints.refreshNames(slot0Entries)
		}
	}
	envFresh := endpoints.expandSlotKeys(envKeySlots)
	dbFresh := endpoints.expandSlotKeys(dbKeySlots)
	// R2-3: an endpoint that reaches a slot only through last-good addresses
	// of a failing name may already belong to another pod; it stays an
	// exclusion but never raises a partition conflict (which would fail the
	// slot's bind on every attempt).

	// SO-43: slot 0 keeps every generator it reaches: through an explicit
	// entry, a dns:// fleet or a name lookup, a stale (last-good) one included
	// (a worker must never take a generator slot 0 may still be using). A
	// worker slot drops, whole, every static entry (APEXLOAD_GENERATORS, pool
	// or execution target) that reaches one: by its own key or by any address
	// its name resolves to, stale ones included. Every slot computes every
	// worker slot's drops from the same data, so they agree on which entries
	// are in force. Worker-worker overlaps are checked on the entries in force
	// only (an overlap through a dropped entry is moot); overlaps with slot 0
	// are checked on every entry and only reported.
	slot0Reaches := func(key string) bool {
		_, inEnv := envKeySlots[key][0]
		_, inDB := dbKeySlots[key][0]
		return inEnv || inDB
	}
	entryInForce := func(owner int, entry string) bool {
		if owner == 0 {
			return true
		}
		for _, key := range endpoints.keys(entry) {
			if slot0Reaches(key) {
				return false
			}
		}
		return true
	}
	inForce := func(bySlot map[int][]string) map[int][]string {
		out := make(map[int][]string, len(bySlot))
		for owner, entries := range bySlot {
			for _, entry := range entries {
				if entryInForce(owner, entry) {
					out[owner] = append(out[owner], entry)
				}
			}
		}
		return out
	}
	forceEnvStaticBySlot := inForce(envStaticBySlot)
	forceDBStaticBySlot := inForce(dbStaticBySlot)
	forceEnvKeySlots := make(map[string]map[int]struct{})
	forceDBKeySlots := make(map[string]map[int]struct{})
	for owner, entries := range forceEnvStaticBySlot {
		addGeneratorKeySlots(forceEnvKeySlots, owner, entries)
	}
	for owner, specs := range envDiscoveryBySlot {
		addGeneratorKeySlots(forceEnvKeySlots, owner, generatorDiscoverySpecKeys(specs))
	}
	for owner, entries := range forceDBStaticBySlot {
		addGeneratorKeySlots(forceDBKeySlots, owner, entries)
	}
	forceEnvFresh := endpoints.expandSlotKeys(forceEnvKeySlots)
	forceDBFresh := endpoints.expandSlotKeys(forceDBKeySlots)

	// On a worker slot, slot 0's names this controller cannot resolve now
	// (never resolved, only last-good addresses, or only the system-resolver
	// fallback answered, which may be partial: R6 L2): slot 0 may reach a
	// generator this controller does not see, so the bind only narrows the
	// partition in force and adds nothing (H1); acquire-time recovery waits
	// for them, within its own budget (slotTargetsUnverifiedError).
	var unverifiedSlot0Names []string
	if slot != 0 {
		seenNames := make(map[string]struct{})
		for _, entry := range slot0Entries {
			keys, current := endpoints.keysVerified(entry)
			if current || len(keys) == 0 {
				continue
			}
			if _, dup := seenNames[keys[0]]; dup {
				continue
			}
			seenNames[keys[0]] = struct{}{}
			unverifiedSlot0Names = append(unverifiedSlot0Names, keys[0])
		}
		sort.Strings(unverifiedSlot0Names)
	}

	conflictSet := make(map[string]struct{})
	// yieldConflictSet: overlaps with slot 0 (reported on both sides, stale
	// ones included; the bind proceeds) and worker-worker overlaps on a
	// generator slot 0 reaches (each worker excludes it).
	yieldConflictSet := make(map[string]struct{})
	var slot0Overlaps, staleWorkerOverlaps, failingOverlaps []slotTargetOverlap
	recordConflict := func(key string, otherSlot int, staleOnly bool, msg string) {
		overlap := slotTargetOverlap{key: key, other: otherSlot, msg: msg}
		switch {
		case slot == 0 || otherSlot == 0:
			// Slot 0 still counts the worker as an owner (otherSlotOwners),
			// so it never rotates over a generation the worker claimed before
			// it dropped the entry (SO-55).
			if staleOnly {
				overlap.msg += " (through a stale name lookup)"
			}
			yieldConflictSet[overlap.msg] = struct{}{}
			slot0Overlaps = append(slot0Overlaps, overlap)
		case staleOnly:
			// R2-3: an address only a stale lookup reports may since belong
			// to another pod: excluded, never a failing conflict.
			staleWorkerOverlaps = append(staleWorkerOverlaps, overlap)
		case slot0Reaches(key):
			// Reached through dns:// fleets (a static entry reaching it is
			// dropped): every worker slot excludes it, so the overlap is moot.
			yieldConflictSet[msg] = struct{}{}
		default:
			conflictSet[msg] = struct{}{}
			failingOverlaps = append(failingOverlaps, overlap)
		}
	}
	checkOverlaps := func(envSlots, dbSlots map[string]map[int]struct{}, envF, dbF slotKeyFreshness, withSlot func(other int) bool) {
		for key, slots := range envSlots {
			if _, inOwn := slots[slot]; !inOwn {
				continue
			}
			for other := range slots {
				if other != slot && withSlot(other) {
					recordConflict(key, other, envF.staleOnly(key, slot) || envF.staleOnly(key, other), fmt.Sprintf("generator target %s is configured for both slot %d and slot %d", key, slot, other))
				}
			}
		}
		for key, slots := range dbSlots {
			if _, inOwn := slots[slot]; inOwn {
				for other := range slots {
					if other != slot && withSlot(other) {
						recordConflict(key, other, dbF.staleOnly(key, slot) || dbF.staleOnly(key, other), fmt.Sprintf("generator target %s is bound in database pools/execution targets to both slot %d and slot %d", key, slot, other))
					}
				}
			}
			for envSlot := range envSlots[key] {
				for dbSlot := range slots {
					if envSlot == dbSlot || (envSlot != slot && dbSlot != slot) {
						continue
					}
					otherSlot := dbSlot
					if otherSlot == slot {
						otherSlot = envSlot
					}
					if withSlot(otherSlot) {
						recordConflict(key, otherSlot, envF.staleOnly(key, envSlot) || dbF.staleOnly(key, dbSlot), fmt.Sprintf("generator target %s is configured for slot %d in APEXLOAD_GENERATORS and slot %d in pools/targets", key, envSlot, dbSlot))
					}
				}
			}
		}
	}
	if slot == 0 {
		checkOverlaps(envKeySlots, dbKeySlots, envFresh, dbFresh, func(int) bool { return true })
	} else {
		checkOverlaps(envKeySlots, dbKeySlots, envFresh, dbFresh, func(other int) bool { return other == 0 })
		checkOverlaps(forceEnvKeySlots, forceDBKeySlots, forceEnvFresh, forceDBFresh, func(other int) bool { return other != 0 })
	}

	// This slot's static targets: its entries in force, env first. withheld
	// collects the generators this slot is configured with but does not use
	// (dropped entries, and own dns:// fleet addresses excluded below).
	withheld := make(map[string]struct{})
	ownKeys := make(map[string]struct{})
	ownStatic := make([]string, 0, len(forceEnvStaticBySlot[slot])+len(forceDBStaticBySlot[slot]))
	for _, entry := range append(append([]string(nil), envStaticBySlot[slot]...), dbStaticBySlot[slot]...) {
		key := canonicalGeneratorTargetKey(entry)
		if key == "" {
			continue
		}
		if !entryInForce(slot, entry) {
			withheld[key] = struct{}{}
			continue
		}
		if _, dup := ownKeys[key]; dup {
			continue
		}
		ownKeys[key] = struct{}{}
		ownStatic = append(ownStatic, entry)
	}
	// ownKeys: the keys of the entries in force and the endpoints they resolve
	// to, plus this slot's dns:// fleet keys. Own dns:// fleets are
	// deliberately not expanded: another slot's explicit member that a fleet
	// happens to resolve to must stay on the exclusion list, so discovery
	// never admits it. An address this slot reaches only through a dropped
	// entry is not its own.
	ownNames := make([]string, 0, len(ownKeys))
	for key := range ownKeys {
		ownNames = append(ownNames, key)
	}
	for _, key := range ownNames {
		for _, endpoint := range endpoints.keys(key) {
			ownKeys[endpoint] = struct{}{}
		}
	}
	for _, key := range generatorDiscoverySpecKeys(envDiscoveryBySlot[slot]) {
		ownKeys[canonicalGeneratorTargetKey(key)] = struct{}{}
	}

	// The exclusion list. On a worker slot: every generator slot 0 reaches,
	// before the own-key check (H1: this slot never admits it, not even
	// through its own dns:// fleets or a stale own lookup). On every slot,
	// unless the key is this slot's own: every address another slot lists
	// explicitly (its dropped entries included: a dns:// fleet never admits
	// another slot's explicit member, SO-56), and every address another
	// slot's dns:// fleet reaches that this slot's fleets do not.
	explicitKeySlots := make(map[string]map[int]struct{})
	fleetKeySlots := make(map[string]map[int]struct{})
	for _, bySlot := range []map[int][]string{envStaticBySlot, dbStaticBySlot} {
		for owner, entries := range bySlot {
			addGeneratorKeySlots(explicitKeySlots, owner, entries)
		}
	}
	for owner, specs := range envDiscoveryBySlot {
		addGeneratorKeySlots(fleetKeySlots, owner, generatorDiscoverySpecKeys(specs))
	}
	endpoints.expandSlotKeys(explicitKeySlots)
	endpoints.expandSlotKeys(fleetKeySlots)
	onOtherSlot := func(slots map[int]struct{}) bool {
		for other := range slots {
			if other != slot {
				return true
			}
		}
		return false
	}
	otherSlotAddresses := make(map[string]struct{})
	for _, keySlots := range []map[string]map[int]struct{}{envKeySlots, dbKeySlots} {
		for key := range keySlots {
			if slot != 0 && slot0Reaches(key) {
				otherSlotAddresses[key] = struct{}{}
				continue
			}
			if _, owned := ownKeys[key]; owned {
				continue
			}
			_, ownFleet := fleetKeySlots[key][slot]
			if onOtherSlot(explicitKeySlots[key]) || (!ownFleet && onOtherSlot(fleetKeySlots[key])) {
				otherSlotAddresses[key] = struct{}{}
			}
		}
	}
	for key, slots := range fleetKeySlots {
		if _, own := slots[slot]; !own || strings.HasPrefix(key, generatorDiscoverySchemePrefix) {
			continue
		}
		if _, excluded := otherSlotAddresses[key]; excluded {
			withheld[key] = struct{}{}
		}
	}
	s.logSlotTargetOverlaps(slot, slot0Overlaps, staleWorkerOverlaps, failingOverlaps, func(key string, onSlot int) (explicit, excluded bool) {
		_, explicit = explicitKeySlots[key][onSlot]
		_, excluded = otherSlotAddresses[key]
		return explicit, excluded
	})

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
	var yieldConflicts []string
	for msg := range yieldConflictSet {
		yieldConflicts = append(yieldConflicts, msg)
	}
	sort.Strings(yieldConflicts)
	for key := range otherSlotOwners {
		sort.Ints(otherSlotOwners[key])
	}
	return &slotTargetPartition{
		staticTargets:        ownStatic,
		discoverySpecs:       envDiscoveryBySlot[slot],
		otherSlotAddresses:   otherSlotAddresses,
		otherSlotOwners:      otherSlotOwners,
		exclusionComplete:    !endpoints.unresolved(),
		visibleConfigSlots:   s.visibleGeneratorConfigSlots(resolveCtx, slot),
		conflicts:            conflicts,
		yieldConflicts:       yieldConflicts,
		withheld:             len(withheld),
		unverifiedSlot0Names: unverifiedSlot0Names,
	}, nil
}

// slotTargetOverlap is one generator target overlap a partition found.
type slotTargetOverlap struct {
	key   string
	other int
	msg   string
}

// slotTargetOverlapLogEvery spaces repeated logs of one overlap: the
// partition is computed about once a second per slot.
var slotTargetOverlapLogEvery = time.Minute

// slotTargetOverlapLog rate-limits the partition's overlap logs: an overlap
// is logged when first seen, then at most once per slotTargetOverlapLogEvery.
type slotTargetOverlapLog struct {
	mu   sync.Mutex
	last map[string]time.Time
}

func (l *slotTargetOverlapLog) allow(key string) bool {
	now := time.Now()
	l.mu.Lock()
	defer l.mu.Unlock()
	if at, seen := l.last[key]; seen && now.Sub(at) < slotTargetOverlapLogEvery {
		return false
	}
	if l.last == nil {
		l.last = make(map[string]time.Time)
	}
	if len(l.last) >= 4096 {
		for k, at := range l.last {
			if now.Sub(at) >= slotTargetOverlapLogEvery {
				delete(l.last, k)
			}
		}
	}
	l.last[key] = now
	return true
}

// logSlotTargetOverlaps logs a partition's overlaps (rate-limited) with the
// advice that fits each: reach reports whether a slot lists the key
// explicitly and whether this slot excludes it.
func (s *Server) logSlotTargetOverlaps(slot int, slot0Overlaps, staleWorkerOverlaps, failingOverlaps []slotTargetOverlap, reach func(key string, onSlot int) (explicit, excluded bool)) {
	logOnce := func(level slog.Level, text string, overlap slotTargetOverlap) {
		if !s.slotTargetOverlapLog.allow(fmt.Sprintf("%d|%s|%s", slot, text, overlap.msg)) {
			return
		}
		slog.Log(context.Background(), level, text, "slot", slot, "other_slot", overlap.other, "target", overlap.key, "conflict", overlap.msg)
	}
	for _, overlap := range slot0Overlaps {
		var text string
		if slot == 0 {
			otherExplicit, _ := reach(overlap.key, overlap.other)
			_, excludedHere := reach(overlap.key, slot)
			switch {
			case excludedHere:
				text = "generator target is reached by slot 0's dns:// fleet and listed by a worker slot; the worker slot refuses it and slot 0's fleet does not admit it, so neither slot uses it: remove it from the worker slot's pool, execution target or APEXLOAD_GENERATORS entry"
			case otherExplicit:
				text = "generator target is configured for slot 0 and a worker slot; slot 0 keeps it and the worker slot refuses it: remove it from the worker slot's pool, execution target or APEXLOAD_GENERATORS entry"
			default:
				text = "generator target is configured for slot 0 and reached by a worker slot's dns:// fleet; slot 0 keeps it and the worker slot's fleet excludes it: take it out of the worker slot's dns:// service"
			}
		} else if ownExplicit, _ := reach(overlap.key, slot); ownExplicit {
			text = "generator target is configured for this worker slot and reached by slot 0; this slot refuses every entry that reaches it: remove it from this slot's pool, execution target or APEXLOAD_GENERATORS entry"
		} else {
			text = "generator target is reached by this worker slot's dns:// fleet and by slot 0; this slot's fleet excludes it: take it out of this slot's dns:// service"
		}
		logOnce(slog.LevelError, text, overlap)
	}
	for _, overlap := range staleWorkerOverlaps {
		logOnce(slog.LevelWarn, "generator target overlap between worker slots involves an address only a stale name lookup reports; excluded but not treated as a conflict", overlap)
	}
	for _, overlap := range failingOverlaps {
		logOnce(slog.LevelError, "generator target is reached by two worker slots; both slots' generator binds fail, keeping their previous binding narrowed to the current configuration, until it is removed from one of them", overlap)
	}
}

// addGeneratorKeySlots records slot for the canonical key of every entry.
func addGeneratorKeySlots(keySlots map[string]map[int]struct{}, slot int, entries []string) {
	for _, entry := range entries {
		key := canonicalGeneratorTargetKey(entry)
		if key == "" {
			continue
		}
		if keySlots[key] == nil {
			keySlots[key] = make(map[int]struct{})
		}
		keySlots[key][slot] = struct{}{}
	}
}

// generatorDiscoverySpecKeys spells dns:// specs as target entries.
func generatorDiscoverySpecKeys(specs []generatorDiscoverySpec) []string {
	out := make([]string, 0, len(specs))
	for _, spec := range specs {
		out = append(out, generatorDiscoverySchemePrefix+net.JoinHostPort(spec.Host, spec.Port))
	}
	return out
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
	return s.computeSlotTargetPartitionBoundedWith(slot, false)
}

// computeSlotTargetPartitionBoundedWith is computeSlotTargetPartitionBounded
// with computeSlotTargetPartitionWith's freshSlot0.
func (s *Server) computeSlotTargetPartitionBoundedWith(slot int, freshSlot0 bool) (*slotTargetPartition, error) {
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
		partition, err := s.computeSlotTargetPartitionWith(slot, freshSlot0)
		done <- result{partition, err}
	}()
	select {
	case r := <-done:
		return r.partition, r.err
	case <-timer.C:
		return nil, timeout()
	}
}

// slotTargetBindHealth is the outcome of the latest generator target bind of
// the slot this controller holds, for execution readiness (SO-43). Details
// are in the controller log.
type slotTargetBindHealth struct {
	mu       sync.Mutex
	slot     int
	seq      uint64 // slotTargetBindSeq of the computation recorded
	recorded bool
	outcome  slotTargetBindOutcome
}

// slotTargetBindOutcome: whether the bind failed (the partition in force was
// kept, at most narrowed), how many generator target conflicts it found, how
// many generators the slot is configured with but withholds, and, on a worker
// slot, slot 0's generator names this controller could not resolve.
type slotTargetBindOutcome struct {
	failing         bool
	conflicts       int
	withheld        int
	unresolvedSlot0 []string
}

// slotTargetsUnverifiedError is a worker slot's bind that only narrowed the
// partition in force because slot 0's generator names did not resolve now
// (H1). Acquire-time recovery waits it out without giving up (R5 High):
// another controller taking the slot would not resolve the names either.
type slotTargetsUnverifiedError struct {
	slot  int
	names []string
}

func (e *slotTargetsUnverifiedError) Error() string {
	return fmt.Sprintf("slot %d generator targets not widened: slot 0 generator name(s) %s could not be resolved now (never resolved, or only a stale lookup answered), so the partition in force was only narrowed", e.slot, strings.Join(e.names, ", "))
}

// record keeps the outcome of computation seq for slot unless a later
// computation's outcome for that slot is already recorded; it reports whether
// it kept it.
func (h *slotTargetBindHealth) record(slot int, seq uint64, outcome slotTargetBindOutcome) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.recorded && h.slot == slot && seq < h.seq {
		return false
	}
	h.slot, h.seq, h.recorded, h.outcome = slot, seq, true, outcome
	return true
}

func (h *slotTargetBindHealth) clear() {
	h.mu.Lock()
	h.recorded, h.seq, h.outcome = false, 0, slotTargetBindOutcome{}
	h.mu.Unlock()
}

// snapshot returns the latest bind outcome recorded for slot.
func (h *slotTargetBindHealth) snapshot(slot int) slotTargetBindOutcome {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.recorded || h.slot != slot {
		return slotTargetBindOutcome{}
	}
	return h.outcome
}

// recordSlotTargetBindFailure records a failed bind of computation seq for
// readiness when slot is the slot this controller holds (a bind(0) on a
// worker reports nothing). Under slotTargetBindMu, like an applied bind, and
// only when no later computation was applied for the slot and no term-loss
// clear came after it; the readiness outcome is kept only when no later
// outcome was recorded either, so a slow older failure never hides a newer
// outcome. A failure with a computed partition (conflicts, or slot 0 names
// it could not verify) also narrows the partition in force to it
// (narrowBoundSlotTargets) and counts as applied, even behind a later
// computation that could not compute a partition (R10 L1), so an older
// computation's success never widens it again (L1); such an older success
// then returns bindErr, this failure's error, since no partition of its own
// is in force (R9 M).
func (s *Server) recordSlotTargetBindFailure(slot int, seq uint64, conflicts int, partition *slotTargetPartition, bindErr error) {
	if s == nil || s.runner == nil {
		return
	}
	s.slotTargetBindMu.Lock()
	defer s.slotTargetBindMu.Unlock()
	if !s.runner.holdsExecutionLeadership() || s.runner.runnerExecutionSlot() != slot {
		return
	}
	if seq < s.slotTargetClearSeq || seq < s.slotTargetAppliedSeqs[slot] {
		return
	}
	outcome := slotTargetBindOutcome{failing: true, conflicts: conflicts}
	if partition != nil {
		outcome.withheld = partition.withheld
		outcome.unresolvedSlot0 = slices.Clone(partition.unverifiedSlot0Names)
	}
	// Only the readiness outcome yields to a later recorded one: a later
	// computation that could not compute a partition applied nothing, so
	// this failure's narrow and its applied sequence still count (R10 L1).
	s.slotTargetBindHealth.record(slot, seq, outcome)
	if partition == nil {
		return
	}
	if s.slotTargetAppliedSeqs == nil {
		s.slotTargetAppliedSeqs = make(map[int]uint64)
	}
	if s.slotTargetAppliedFailures == nil {
		s.slotTargetAppliedFailures = make(map[int]error)
	}
	s.slotTargetAppliedSeqs[slot] = seq
	s.slotTargetAppliedFailures[slot] = bindErr
	s.narrowBoundSlotTargets(slot, partition)
}

// narrowBoundSlotTargets applies a failing bind's partition to the one in
// force without replacing it (SO-43): static targets the current
// configuration no longer gives the slot (removed, or dropped because slot 0
// reaches the generator) are removed, and the current exclusions are added.
// It never adds a target, so the conflicting entries the previous partition
// already had stay, but a failing bind can no longer keep a generator slot 0
// or another slot now has. The ownership view becomes the latest applied
// partition's plus the slots this failing partition found configured with a
// generator (M1: two workers that both keep a shared generator never rotate
// over each other; R5 L1: an earlier failure's owners do not accumulate).
// Caller holds slotTargetBindMu.
func (s *Server) narrowBoundSlotTargets(slot int, partition *slotTargetPartition) {
	keep := make(map[string]struct{}, len(partition.staticTargets))
	for _, entry := range partition.staticTargets {
		keep[canonicalGeneratorTargetKey(entry)] = struct{}{}
	}
	backend, hasDist := s.runner.getExecutionBackend().(*distributedExecutionBackend)
	if hasDist && backend != nil {
		backend.mergeSlotTargetOwnership(slot, partition.otherSlotOwners)
	}
	narrowed := false
	if s.generatorDiscovery != nil {
		narrowed = s.generatorDiscovery.narrowForSlot(slot, keep, partition.otherSlotAddresses, partition.exclusionComplete)
	} else if hasDist && backend != nil {
		// Without discovery every bound target is static.
		narrowed = backend.narrowSlotTargets(slot, func(key string) bool {
			_, kept := keep[key]
			_, excluded := partition.otherSlotAddresses[key]
			return !kept || excluded
		})
	}
	if narrowed {
		slog.Warn("slot generator target bind failed; removed the targets the current configuration no longer gives this slot from the partition in force", "slot", slot)
		s.generatorDiscovery.trigger()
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
		s.recordSlotTargetBindFailure(slot, seq, 0, nil, err)
		return err
	}
	return s.applySlotTargetPartition(slot, seq, partition)
}

// applySlotTargetPartition applies computation seq's partition for slot: in
// full, or, when it has failing conflicts or (on a worker slot) slot 0 names
// this controller could not verify, only as a narrow of the partition in
// force (recordSlotTargetBindFailure), returning an error. A computation
// overtaken by a later one applied for the slot applies nothing: it returns
// nil when that one succeeded, and that one's error when it failed (R9 M), so
// a caller never takes a partition the latest computation refused as bound.
// A partition applied in full for the held slot marks the term's targets
// bound (markSlotTargetsBound) before any generator is claimed, whichever
// path bound it (R9 L1).
func (s *Server) applySlotTargetPartition(slot int, seq uint64, partition *slotTargetPartition) error {
	if len(partition.conflicts) > 0 || len(partition.unverifiedSlot0Names) > 0 {
		var bindErr error
		if len(partition.conflicts) > 0 {
			bindErr = fmt.Errorf("slot %d generator target configuration conflict: %s", slot, strings.Join(partition.conflicts, "; "))
		} else {
			bindErr = &slotTargetsUnverifiedError{slot: slot, names: slices.Clone(partition.unverifiedSlot0Names)}
		}
		s.recordSlotTargetBindFailure(slot, seq, len(partition.conflicts)+len(partition.yieldConflicts), partition, bindErr)
		return bindErr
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
		newer := s.slotTargetAppliedFailures[slot]
		s.slotTargetBindMu.Unlock()
		return newer
	}
	s.slotTargetAppliedSeqs[slot] = seq
	delete(s.slotTargetAppliedFailures, slot)
	s.executionRecovery.markSlotTargetsBound()
	s.slotTargetBindHealth.record(slot, seq, slotTargetBindOutcome{conflicts: len(partition.yieldConflicts), withheld: partition.withheld})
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

// vetDiscoveredSlotTargets is generator discovery's check before a pass on a
// worker slot adds generators the slot did not have (R5 M1). Discovery reads
// DNS live, while the partition in force (its exclusions) came from cached
// answers up to generatorNameCacheTTL old, or last-good ones: a pod slot 0
// names may since have moved to an address the worker's dns:// fleet now
// returns. So slot 0's names are looked up again now (the answers are cached,
// so the next bind excludes what they reach) and the added keys another slot
// reaches are withheld. Every added key is withheld when the partition cannot
// be computed or a slot 0 name does not resolve now. It returns the keys to
// withhold.
func (s *Server) vetDiscoveredSlotTargets(slot int, added []string) map[string]struct{} {
	withheld := make(map[string]struct{})
	partition, err := s.computeSlotTargetPartitionBoundedWith(slot, true)
	if err != nil || len(partition.unverifiedSlot0Names) > 0 {
		for _, key := range added {
			withheld[key] = struct{}{}
		}
		var names []string
		if partition != nil {
			names = partition.unverifiedSlot0Names
		}
		if s.slotTargetOverlapLog.allow(fmt.Sprintf("discovery-unverified:%d", slot)) {
			slog.Warn("generator discovery found new generators for this worker slot but could not check them against slot 0's generators now; not adding them yet",
				"slot", slot, "generators", added, "unresolved_slot0_names", names, "error", err)
		}
		return withheld
	}
	for _, key := range added {
		if _, other := partition.otherSlotAddresses[key]; other {
			withheld[key] = struct{}{}
		}
	}
	if len(withheld) > 0 && s.slotTargetOverlapLog.allow(fmt.Sprintf("discovery-withheld:%d", slot)) {
		keys := make([]string, 0, len(withheld))
		for key := range withheld {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		slog.Warn("generator discovery withheld new generators that another slot's generator names reach now", "slot", slot, "generators", keys)
	}
	return withheld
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
	s.slotTargetBindHealth.clear()
	s.executionRecovery.clearSlotTargetsBound()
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
// An error refuses the change. unverified lists, sorted, the host names the
// change adds whose lookup failed outright (no resolver returned addresses):
// the change is accepted with a warning instead (SO-56 decision 4, see
// unverifiedGeneratorTargetWarnings). The candidates are in use (a pool's
// members always are); an execution target's save uses
// validateCandidateExecutionTargetDisjointness.
func (s *Server) validateCandidateSlotTargetDisjointness(targetSlot int, candidateAddrs []string, excludePoolID, excludeTargetID string) (unverified []string, err error) {
	return s.validateCandidateSlotTargets(targetSlot, candidateAddrs, excludePoolID, excludeTargetID, true)
}

// validateCandidateExecutionTargetDisjointness is
// validateCandidateSlotTargetDisjointness for a created or updated execution
// target: its static addresses, in use only while it is enabled and static.
func (s *Server) validateCandidateExecutionTargetDisjointness(target *storage.ExecutionTarget) (unverified []string, err error) {
	if target == nil {
		return nil, nil
	}
	return s.validateCandidateSlotTargets(target.ExecutionSlot, parseStaticExecutionTargetAddresses(target), "", target.ID, executionTargetInUse(target))
}

// executionTargetInUse reports whether a slot binds target's static
// addresses: it is enabled and of kind static.
func executionTargetInUse(target *storage.ExecutionTarget) bool {
	return executionTargetIsEnabled(target) && strings.EqualFold(strings.TrimSpace(target.Kind), "static")
}

// validateCandidateSlotTargets is validateCandidateSlotTargetDisjointness;
// candidateInUse is whether the change puts the candidates into use (see
// the execution target loop).
func (s *Server) validateCandidateSlotTargets(targetSlot int, candidateAddrs []string, excludePoolID, excludeTargetID string, candidateInUse bool) (unverified []string, err error) {
	if s == nil || !s.scaleOutEnabled || len(candidateAddrs) == 0 {
		return nil, nil
	}
	maxSlots := s.effectiveMaxSlots()
	if targetSlot < 0 || targetSlot >= maxSlots {
		return nil, fmt.Errorf("execution_slot %d is outside configured range [0, %d)", targetSlot, maxSlots)
	}
	// SO-56: compare resolved endpoints, not spellings: each candidate and
	// each other-slot entry (static, dns:// fleet, pool, execution target)
	// yields its own key plus host:port of every address its name resolves to.
	resolveCtx, cancelResolve := context.WithTimeout(context.Background(), generatorDiscoveryResolveTimeout)
	defer cancelResolve()
	endpoints := s.newGeneratorEndpointKeys(resolveCtx)
	wanted := make(map[string]string)
	// unresolvedCandidates are the candidate names no lookup answered, by
	// canonical key: they can only be compared by spelling. partialCandidates
	// are those only the system-resolver fallback answered: compared by those
	// addresses too, but the answer may be incomplete (see below).
	unresolvedCandidates := make(map[string]string)
	partialCandidates := make(map[string]string)
	for _, raw := range candidateAddrs {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" || strings.HasPrefix(trimmed, "reverse://") {
			continue
		}
		keys, missing, partial := endpoints.keysAnswered(trimmed)
		for _, key := range keys {
			wanted[key] = trimmed
		}
		if len(keys) > 0 {
			switch {
			case missing:
				unresolvedCandidates[keys[0]] = trimmed
			case partial:
				partialCandidates[keys[0]] = trimmed
			}
		}
	}
	if len(wanted) == 0 {
		return nil, nil
	}
	// existingOnSlot are the canonical keys the pool or execution target being
	// changed already has on targetSlot: one not resolved or answered only by
	// the fallback was accepted before, so it is neither refused nor reported
	// again (every later edit would fail or warn).
	existingOnSlot := make(map[string]struct{})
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
				return nil, fmt.Errorf("generator target %q is already assigned to slot %d via APEXLOAD_GENERATORS", raw, other)
			}
		}
	}
	if s.store != nil {
		// Fail closed: an ownership that cannot be read cannot be disproved.
		metadata, err := s.store.ListGeneratorMetadata(0, 0)
		if err != nil {
			return nil, fmt.Errorf("cannot verify generator target ownership: %w", err)
		}
		pools, err := s.store.ListFleetPools(0, 0)
		if err != nil {
			return nil, fmt.Errorf("cannot verify generator target ownership: %w", err)
		}
		for _, pool := range pools {
			if pool == nil {
				continue
			}
			ownExisting := excludePoolID != "" && pool.ID == excludePoolID && pool.ExecutionSlot == targetSlot
			if !ownExisting && (pool.ID == excludePoolID || pool.ExecutionSlot == targetSlot) {
				continue
			}
			poolCopy := *pool
			if poolCopy.Members == nil {
				members, mErr := s.store.ListFleetPoolMembers(pool.ID)
				if mErr != nil {
					return nil, fmt.Errorf("cannot verify generator target ownership: %w", mErr)
				}
				poolCopy.Members = members
			}
			poolTargets := fleetPoolTargets(&poolCopy, metadata)
			if ownExisting {
				// The pool's names as a save checks them
				// (fleetPoolMemberTargetAddresses): a member listed by
				// generator id also brings its generator metadata target.
				poolTargets = append(poolTargets, poolMemberMetadataTargets(poolCopy.Members, metadata)...)
			}
			for _, addr := range poolTargets {
				if ownExisting {
					existingOnSlot[canonicalGeneratorTargetKey(addr)] = struct{}{}
					continue
				}
				if raw, ok := overlap(addr); ok {
					return nil, fmt.Errorf("generator target %q is already bound to fleet pool %q on slot %d", raw, pool.ID, pool.ExecutionSlot)
				}
			}
		}
	}
	if s.executionTargetStore != nil {
		execTargets, err := s.executionTargetStore.ListExecutionTargets()
		if err != nil {
			return nil, fmt.Errorf("cannot verify generator target ownership: %w", err)
		}
		for _, et := range execTargets {
			if et == nil {
				continue
			}
			storedInUse := executionTargetInUse(et)
			if excludeTargetID != "" && et.ID == excludeTargetID && et.ExecutionSlot == targetSlot {
				// The target being changed: its stored addresses are already
				// saved while it is in use as stored, or stays out of use
				// (disabled, or not static) after the change. A change that
				// puts it into use (enables it, or makes it static) checks
				// them as new: a slot binds and dials them only from then on.
				if storedInUse || !candidateInUse {
					for _, addr := range parseStaticExecutionTargetAddresses(et) {
						existingOnSlot[canonicalGeneratorTargetKey(addr)] = struct{}{}
					}
				}
				continue
			}
			if !storedInUse || et.ID == excludeTargetID || et.ExecutionSlot == targetSlot {
				continue
			}
			for _, addr := range parseStaticExecutionTargetAddresses(et) {
				if raw, ok := overlap(addr); ok {
					return nil, fmt.Errorf("generator target %q is already bound to execution target %q on slot %d", raw, et.ID, et.ExecutionSlot)
				}
			}
		}
	}
	// With a single slot there is nothing to overlap. Another slot's name
	// that did not resolve is compared by spelling (above).
	if maxSlots > 1 {
		// Fail closed (admin validation decision, kept by SO-56 decision 4)
		// for a name this change adds that only the system-resolver fallback
		// answered: the name resolves for dialing (the controller dials
		// generators through the system resolver) and a slot binds it at
		// once, but the answer may lack an address another slot reaches the
		// same generator through, so the overlap cannot be ruled out.
		var refused []string
		for key, raw := range partialCandidates {
			if _, existing := existingOnSlot[key]; !existing {
				refused = append(refused, raw)
			}
		}
		if len(refused) > 0 {
			sort.Strings(refused)
			return nil, partialGeneratorTargetNameError(refused)
		}
		// A name this change adds whose lookup failed outright was compared
		// by spelling only, so an overlap with another slot's generator by
		// address could not be ruled out. Owner decision (SO-56 decision 4):
		// accept the change and warn. The runtime stays the guard: no
		// generator is reached through the name while no resolver answers it
		// (generators are dialed by name), and every slot's bind resolves it
		// again, dropping or failing on it once it reaches a generator
		// another slot has.
		for key, raw := range unresolvedCandidates {
			if _, existing := existingOnSlot[key]; !existing {
				unverified = append(unverified, raw)
			}
		}
		sort.Strings(unverified)
	}
	return unverified, nil
}

// poolMemberMetadataTargets are the generator metadata targets of the pool
// members listed by generator id (reverse:// generators have none), the part
// of fleetPoolMemberTargetAddresses fleetPoolTargets leaves out.
func poolMemberMetadataTargets(members []*storage.FleetPoolMember, metadata []*storage.GeneratorMetadata) []string {
	byGenerator := make(map[string]string, len(metadata))
	for _, m := range metadata {
		if m != nil {
			byGenerator[strings.TrimSpace(m.GeneratorID)] = strings.TrimSpace(m.Target)
		}
	}
	var out []string
	for _, member := range members {
		if member == nil {
			continue
		}
		gid := strings.TrimSpace(member.GeneratorID)
		if gid == "" || strings.HasPrefix(gid, "reverse://") {
			continue
		}
		if target := byGenerator[gid]; target != "" {
			out = append(out, target)
		}
	}
	return out
}

// partialGeneratorTargetNameError is the 409 an admin change gets under
// scale-out when a generator host name it adds was answered only by the
// system-resolver fallback, after a strict lookup failed (the answer may be
// partial).
func partialGeneratorTargetNameError(names []string) error {
	return fmt.Errorf("cannot verify that generator target(s) %s belong to no other controller slot: only the system resolver answered for the host name, after a strict DNS lookup failed, so the answer may be incomplete; fix DNS or use an IP address, then retry",
		strings.Join(names, ", "))
}

// unverifiedGeneratorTargetWarnings is what an admin save under scale-out
// reports when generator host names it adds could not be resolved at all (no
// resolver returned addresses; a name that does not exist counts as resolved
// to nothing, and one only the system-resolver fallback answered is refused):
// the save is accepted with these response warnings, logged once at Warn
// level.
// unverified may repeat names (a save checks some names twice); nil when
// there is none.
func unverifiedGeneratorTargetWarnings(resource, id string, slot int, unverified ...[]string) []string {
	var names []string
	for _, list := range unverified {
		for _, name := range list {
			if !slices.Contains(names, name) {
				names = append(names, name)
			}
		}
	}
	if len(names) == 0 {
		return nil
	}
	sort.Strings(names)
	slog.Warn("saved generator targets whose host names could not be resolved; cannot verify yet that they belong to no other controller slot",
		"resource", resource, "id", id, "slot", slot, "targets", names)
	return []string{fmt.Sprintf("Cannot verify yet that generator target(s) %s belong to no other controller slot: the host name could not be resolved. The change was saved. The controller does not use these generators until their names resolve, and then refuses any that belongs to another slot (see execution readiness). Fix DNS or use an IP address to verify them now.",
		strings.Join(names, ", "))}
}

// validateCandidatePoolMembersForSlot verifies that proposed pool members do
// not belong to another slot's discovered fleet, reverse target, or cached
// inventory (SO-21). unverified is validateCandidateSlotTargetDisjointness's
// for the members' targets.
func (s *Server) validateCandidatePoolMembersForSlot(targetSlot int, members []*storage.FleetPoolMember, excludePoolID, excludeTargetID string) (unverified []string, err error) {
	if s == nil || !s.scaleOutEnabled || len(members) == 0 {
		return nil, nil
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
	unverified, err = s.validateCandidateSlotTargetDisjointness(targetSlot, addresses, excludePoolID, excludeTargetID)
	if err != nil {
		return nil, err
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
		return unverified, nil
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
						return nil, fmt.Errorf("generator %q belongs to slot %d's live inventory, not slot %d", gid, ownSlot, targetSlot)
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
						return nil, fmt.Errorf("generator %q belongs to slot %d's inventory, not slot %d", gid, otherSlot, targetSlot)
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
					return nil, fmt.Errorf("generator %q is reverse-owned by execution target %q on slot %d, not slot %d", gid, et.ID, et.ExecutionSlot, targetSlot)
				}
			}
		}
	}
	return unverified, nil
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
