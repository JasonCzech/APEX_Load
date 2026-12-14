package api

import (
	"context"
	"log/slog"
	"slices"
	"sort"
	"sync"

	"github.com/jasonczech/apexload/pkg/storage"
)

// generatorOwnershipFault records that a generator refused this slot's claim
// because it holds a generation that another slot configured with the same
// generator (its pools, execution targets or APEXLOAD_GENERATORS entries) and
// holding a live lease could own. Two slots are configured with one generator
// (plan scenario 6, invariant 3): the higher generation keeps it, this slot
// refuses to fence it and reports the configuration fault instead.
//
// Contention is decided by configuration, not by generation order alone:
// worker slots acquire at the cluster-wide MAX(generation)+1, so almost every
// live slot outranks an older generation without ever having claimed that
// generator. A generation no live, configured owner could hold is stale (a
// dead lineage, or a slot the generator has since been moved away from) and
// the ordinary ahead-epoch rotation takes the generator.
//
// The epoch keeper re-evaluates every fault on each pass against the current
// configuration and lease rows (refreshGeneratorOwnershipFaults); a fault is
// also dropped as soon as the target leaves this slot's configuration.
type generatorOwnershipFault struct {
	generation uint64
	holder     string
}

type generatorOwnershipFaults struct {
	mu     sync.Mutex
	faults map[string]generatorOwnershipFault
}

// record keeps target out of the bound set and logs the configuration fault
// at error level (once per fault).
func (f *generatorOwnershipFaults) record(slot int, target string, generation uint64, holder string) {
	if f == nil || target == "" {
		return
	}
	f.mu.Lock()
	if f.faults == nil {
		f.faults = make(map[string]generatorOwnershipFault)
	}
	_, known := f.faults[target]
	f.faults[target] = generatorOwnershipFault{generation: generation, holder: holder}
	f.mu.Unlock()
	if known {
		return
	}
	slog.Error("generator configuration fault: generator is held by another live controller slot; this slot will not fence it and dropped it from its bound generators",
		"slot", slot, "target", target, "generator_generation", generation, "holding_lease", holder,
		"action", "bind the generator to exactly one execution slot")
}

// faulted reports whether target is currently excluded.
func (f *generatorOwnershipFaults) faulted(target string) bool {
	if f == nil {
		return false
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	_, ok := f.faults[target]
	return ok
}

// active lists the targets currently excluded, sorted.
func (f *generatorOwnershipFaults) active() []string {
	if f == nil {
		return nil
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, 0, len(f.faults))
	for target := range f.faults {
		out = append(out, target)
	}
	sort.Strings(out)
	return out
}

// release drops every fault for which stillHeld reports false and returns the
// released targets.
func (f *generatorOwnershipFaults) release(stillHeld func(target string, generation uint64) bool) []string {
	if f == nil {
		return nil
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	var released []string
	for target, fault := range f.faults {
		if !stillHeld(target, fault.generation) {
			delete(f.faults, target)
			released = append(released, target)
		}
	}
	sort.Strings(released)
	return released
}

// retain drops the faults of targets no longer in configured (review LOW-4):
// a fault never outlives the configuration it was raised for.
func (f *generatorOwnershipFaults) retain(configured map[string]struct{}) {
	if f == nil {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	for target := range f.faults {
		if _, ok := configured[target]; !ok {
			delete(f.faults, target)
		}
	}
}

func (f *generatorOwnershipFaults) empty() bool {
	if f == nil {
		return true
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.faults) == 0
}

func (f *generatorOwnershipFaults) clear() {
	if f == nil {
		return
	}
	f.mu.Lock()
	f.faults = nil
	f.mu.Unlock()
}

// generatorOwnershipFaultTargets lists the generators this backend's slot
// currently refuses to bind because another live slot holds them.
func (b *distributedExecutionBackend) generatorOwnershipFaultTargets() []string {
	if b == nil {
		return nil
	}
	return b.ownershipFaults.active()
}

// generatorOwnershipFaultCount is the number of generator configuration faults
// the runner's execution backend currently reports (0 without one).
func (tr *TestRunner) generatorOwnershipFaultCount() int {
	if tr == nil {
		return 0
	}
	backend, ok := tr.getExecutionBackend().(*distributedExecutionBackend)
	if !ok || backend == nil {
		return 0
	}
	return len(backend.generatorOwnershipFaultTargets())
}

// refreshGeneratorOwnershipFaults returns to the bound set every faulted
// generator that no live slot configured with it could own any more (its
// holder lost or released its lease, or the generator left that slot's
// configuration). The epoch keeper calls it once per pass; it reads the lease
// rows only while a fault is recorded. A read error keeps every fault (fail
// closed).
func (tr *TestRunner) refreshGeneratorOwnershipFaults(ctx context.Context) {
	if tr == nil || tr.leadership == nil {
		return
	}
	backend, ok := tr.getExecutionBackend().(*distributedExecutionBackend)
	if !ok || backend == nil || backend.ownershipFaults.empty() {
		return
	}
	reader, ok := tr.leadership.store.(liveExecutionLeaseGenerationsReader)
	if !ok || reader == nil {
		return
	}
	live, err := reader.LiveExecutionLeaseGenerationsContext(ctx)
	if err != nil {
		slog.Warn("cannot re-check generator configuration faults; keeping them", "error", err)
		return
	}
	ownLease := tr.leadership.effectiveLeaseName()
	conservative := tr.scaleOutEnabled
	released := backend.ownershipFaults.release(func(target string, generation uint64) bool {
		view := backend.targetOwnership(target)
		view.conservative = conservative
		return configuredLiveHolder(live, ownLease, view, generation) != ""
	})
	if len(released) > 0 {
		slog.Info("generator configuration fault cleared: no live controller slot configured with the generator could hold it any more", "slot", tr.runnerExecutionSlot(), "targets", released)
	}
}

// targetOwnershipView is what this slot knows about who else may own one of
// its generators: owners are the other slots configured with it (through any
// spelling: name, IP or a dns:// fleet), visible the slots whose controller
// configuration this instance can see (they publish the same
// APEXLOAD_GENERATORS hash, so the partition reflects their static targets).
// With conservative set (scale-out on), a live slot whose configuration is not
// visible is treated as a possible owner.
type targetOwnershipView struct {
	owners       []int
	visible      map[int]bool
	conservative bool
}

// configuredLiveHolder names the unexpired lease row, other than ownLease,
// whose lineage could hold generation (at or above it: generations only grow
// within a lineage, so a live row below it never held it) and that belongs to
// a slot that is configured with the generator, or, conservatively, to a slot
// whose configuration this controller cannot see. Dead lineages and live slots
// visibly not configured with the generator never hold it. Empty when none.
func configuredLiveHolder(live []storage.LiveExecutionLeaseGeneration, ownLease string, view targetOwnershipView, generation uint64) string {
	for _, row := range live {
		if row.Name == ownLease || row.Generation < generation {
			continue
		}
		slot, ok := storage.ExecutionSlotForLeaseName(row.Name)
		if !ok {
			continue
		}
		if slices.Contains(view.owners, slot) {
			return row.Name
		}
		if view.conservative && !view.visible[slot] {
			return row.Name
		}
	}
	return ""
}

// setSlotTargetOwnership records the latest applied partition's ownership
// for slot: per canonical target key (and every endpoint any spelling of it
// resolves to) the OTHER slots configured with it, and the slots whose
// configuration is visible (R2-2).
func (b *distributedExecutionBackend) setSlotTargetOwnership(slot int, owners map[string][]int, visible map[int]bool) {
	if b == nil {
		return
	}
	b.ownershipMu.Lock()
	b.otherSlotOwners = owners
	b.appliedSlotOwners = owners
	b.visibleConfigSlots = visible
	b.ownershipSlot = slot
	b.ownershipApplied = true
	b.ownershipMu.Unlock()
}

// mergeSlotTargetOwnership sets the ownership view for slot to the view the
// latest applied partition set plus owners, the latest failing bind's (a
// failing bind keeps the partition in force, M1): a slot that failing
// partition found configured with a generator counts as its owner too, so the
// epoch recovery never rotates over it. Owners only an earlier failing bind
// found are dropped (R5 L1): the view never accumulates across failures. No-op
// unless a view for slot is applied.
func (b *distributedExecutionBackend) mergeSlotTargetOwnership(slot int, owners map[string][]int) {
	if b == nil {
		return
	}
	b.ownershipMu.Lock()
	defer b.ownershipMu.Unlock()
	if !b.ownershipApplied || b.ownershipSlot != slot {
		return
	}
	merged := make(map[string][]int, len(b.appliedSlotOwners)+len(owners))
	for key, slots := range b.appliedSlotOwners {
		merged[key] = append([]int(nil), slots...)
	}
	for key, slots := range owners {
		for _, other := range slots {
			if !slices.Contains(merged[key], other) {
				merged[key] = append(merged[key], other)
			}
		}
		sort.Ints(merged[key])
	}
	b.otherSlotOwners = merged
}

// setOtherSlotTargetOwners is setSlotTargetOwnership for any slot with no
// visibility information (tests and scale-out-off callers).
func (b *distributedExecutionBackend) setOtherSlotTargetOwners(owners map[string][]int) {
	b.setSlotTargetOwnership(-1, owners, nil)
}

// clearSlotTargetOwnership forgets the applied ownership (term loss).
func (b *distributedExecutionBackend) clearSlotTargetOwnership() {
	if b == nil {
		return
	}
	b.ownershipMu.Lock()
	b.otherSlotOwners, b.appliedSlotOwners, b.visibleConfigSlots, b.ownershipSlot, b.ownershipApplied = nil, nil, nil, -1, false
	b.ownershipMu.Unlock()
}

// slotTargetOwnershipApplied reports whether a partition's ownership has been
// applied for slot since the last term loss (R2-4).
func (b *distributedExecutionBackend) slotTargetOwnershipApplied(slot int) bool {
	if b == nil {
		return false
	}
	b.ownershipMu.Lock()
	defer b.ownershipMu.Unlock()
	return b.ownershipApplied && (b.ownershipSlot == slot || b.ownershipSlot == -1)
}

// targetOwnership returns the ownership view of target: owners keyed by its
// canonical key. The partition already maps every key of an own entry (its
// name and each resolved endpoint) to the union of the owners of all of them,
// so a name here and an IP on another slot meet (R2-1).
func (b *distributedExecutionBackend) targetOwnership(target string) targetOwnershipView {
	if b == nil {
		return targetOwnershipView{}
	}
	key := canonicalGeneratorTargetKey(target)
	b.ownershipMu.Lock()
	defer b.ownershipMu.Unlock()
	owners := b.otherSlotOwners[key]
	if len(owners) == 0 {
		owners = b.otherSlotOwners[target]
	}
	return targetOwnershipView{owners: append([]int(nil), owners...), visible: b.visibleConfigSlots}
}

// otherSlotTargetOwners lists the other slots configured with target.
func (b *distributedExecutionBackend) otherSlotTargetOwners(target string) []int {
	return b.targetOwnership(target).owners
}
