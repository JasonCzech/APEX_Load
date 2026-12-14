package api

import (
	"context"
	"fmt"
	"hash/fnv"
	"log/slog"
	"sort"
	"strings"
	"sync"

	"github.com/jasonczech/apexload/pkg/storage"
)

// generatorConfigHashComponent is the controller-instance heartbeat entry
// (in the existing load_components JSON, no schema change) that publishes a
// hash of this controller's APEXLOAD_GENERATORS (R2-2). Slot target
// partitions are computed from the local APEXLOAD_GENERATORS for every slot,
// which is only right while all controllers share it; a slot whose live
// controllers publish a different (or no) hash has a configuration this
// controller cannot see.
const generatorConfigHashComponent = "generator_config_hash"

// generatorConfigHash hashes the normalized APEXLOAD_GENERATORS entries
// (trimmed, sorted, empty entries dropped) to 52 bits, exact in a float64.
func generatorConfigHash(raw []string) float64 {
	entries := make([]string, 0, len(raw))
	for _, entry := range raw {
		if entry = strings.TrimSpace(entry); entry != "" {
			entries = append(entries, entry)
		}
	}
	sort.Strings(entries)
	h := fnv.New64a()
	_, _ = h.Write([]byte(strings.Join(entries, "\n")))
	return float64(h.Sum64() & (1<<52 - 1))
}

// heartbeatLoadComponents adds the configuration hash to a heartbeat's load
// components (scale-out only), without mutating the sampled map.
func (s *Server) heartbeatLoadComponents(components map[string]float64) map[string]float64 {
	if s == nil || !s.scaleOutEnabled {
		return components
	}
	out := make(map[string]float64, len(components)+1)
	for k, v := range components {
		out[k] = v
	}
	out[generatorConfigHashComponent] = generatorConfigHash(s.rawGeneratorTargets)
	return out
}

// publicLoadComponents drops the internal configuration hash and admission
// flag from the load components an API view shows.
func publicLoadComponents(components map[string]float64) map[string]float64 {
	_, hash := components[generatorConfigHashComponent]
	_, admission := components[executionAdmissionClosedComponent]
	if !hash && !admission {
		return components
	}
	out := make(map[string]float64, len(components))
	for k, v := range components {
		if k != generatorConfigHashComponent && k != executionAdmissionClosedComponent {
			out[k] = v
		}
	}
	return out
}

// generatorConfigMismatchLog de-duplicates the error logged while live
// controllers publish differing APEXLOAD_GENERATORS hashes.
type generatorConfigMismatchLog struct {
	mu   sync.Mutex
	last string
}

func (l *generatorConfigMismatchLog) report(ownSlot int, mismatched []string) {
	key := strings.Join(mismatched, ",")
	l.mu.Lock()
	changed := key != l.last
	l.last = key
	l.mu.Unlock()
	if !changed || key == "" {
		return
	}
	slog.Error("controllers run with different APEXLOAD_GENERATORS; generator ownership across slots cannot be verified, so this slot will not take over generators held by those slots' live leases",
		"slot", ownSlot, "controllers", mismatched,
		"action", "set APEXLOAD_GENERATORS identically on every controller")
}

// visibleGeneratorConfigSlots lists the slots whose every live controller
// instance publishes this controller's configuration hash. Slots missing from
// the result (no instance, no hash, a differing hash, or a registry read
// error) are treated conservatively by the ahead-epoch recovery.
func (s *Server) visibleGeneratorConfigSlots(ctx context.Context, ownSlot int) map[int]bool {
	visible := make(map[int]bool)
	if s == nil || !s.scaleOutEnabled || s.store == nil {
		return visible
	}
	registry, ok := s.store.(interface {
		ListLiveControllerInstancesContext(ctx context.Context) ([]storage.ControllerInstanceRecord, error)
	})
	if !ok {
		return visible
	}
	instances, err := registry.ListLiveControllerInstancesContext(ctx)
	if err != nil {
		slog.Warn("cannot read controller instances to verify generator configuration; treating other slots conservatively", "slot", ownSlot, "error", err)
		return visible
	}
	own := generatorConfigHash(s.rawGeneratorTargets)
	mismatchedSlots := make(map[int]bool)
	var mismatched []string
	for _, inst := range instances {
		if inst.ExecutionSlot == nil {
			continue
		}
		slot := *inst.ExecutionSlot
		hash, published := inst.LoadComponents[generatorConfigHashComponent]
		if published && hash == own {
			if !mismatchedSlots[slot] {
				visible[slot] = true
			}
			continue
		}
		mismatchedSlots[slot] = true
		delete(visible, slot)
		if published {
			mismatched = append(mismatched, fmt.Sprintf("%s(slot %d)", inst.ID, slot))
		}
	}
	sort.Strings(mismatched)
	s.generatorConfigMismatch.report(ownSlot, mismatched)
	return visible
}
