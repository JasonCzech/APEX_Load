package api

import (
	"context"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

var autoscalingFleetIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:/-]{0,127}$`)

func fleetIDForSlot(baseFleetID string, slot int) string {
	base := strings.TrimSpace(baseFleetID)
	if base == "" || slot <= 0 {
		return base
	}
	return base + "-slot-" + strconv.Itoa(slot)
}

func baseAutoscalingFleetID() (string, bool) {
	base := strings.TrimSpace(os.Getenv("APEXLOAD_FLEET_ID"))
	if !autoscalingFleetIDPattern.MatchString(base) || strings.Contains(strings.ToLower(base), "change-me") {
		return "", false
	}
	return base, true
}

func (s *Server) activeAutoscalingFleetID() (string, bool) {
	base, ok := baseAutoscalingFleetID()
	if !ok {
		return "", false
	}
	if s != nil && s.scaleOutEnabled && s.runner != nil {
		if s.runner.leadership != nil && !s.runner.leadership.IsAdmitted() {
			return "", false
		}
		return fleetIDForSlot(base, s.runner.runnerExecutionSlot()), true
	}
	return base, true
}

// New KEDA signals are installation-scoped (or slot-fleet-scoped in scale-out)
// and emitted only by a fully reconciled execution leader for its own slot.
func (s *Server) writeFleetAutoscalingMetrics(body *strings.Builder, observedOwner string, stats scalingSignals, regions map[string]generatorRegionStats, floor int, complete bool) {
	fleet, ok := s.activeAutoscalingFleetID()
	if !ok || !complete {
		return
	}
	now := time.Now()
	until := now.Add(30 * time.Second)
	if leader := s.runner.leadership; leader != nil {
		generation, owner, deadline, valid := leader.executionGeneratorClaim()
		if !valid || generation == 0 || owner != observedOwner || !leader.IsAdmitted() {
			return
		}
		if deadline.Before(until) {
			until = deadline
		}
	}
	saturated := 0
	for _, region := range regions {
		saturated += region.CapacityStates["saturated"]
	}
	body.WriteString("# HELP apexload_fleet_autoscaling Fleet demand from the current execution leader.\n# TYPE apexload_fleet_autoscaling gauge\n")
	signals := []struct {
		name  string
		value int
	}{
		{"total_vusers", stats.ActiveVUsers + stats.QueuedVUsers},
		{"active_vusers", stats.ActiveVUsers},
		{"total_browser_vusers", stats.ActiveProtocolVUsers["browser"] + stats.QueuedProtocolVUsers["browser"]},
		{"active_browser_vusers", stats.ActiveProtocolVUsers["browser"]},
		{"reserved_replica_floor", floor},
		{"saturated_generators", saturated},
	}
	for _, signal := range signals {
		fmt.Fprintf(body, "apexload_fleet_autoscaling{fleet=%q,signal=%q} %d\n", fleet, signal.name, signal.value)
	}
	body.WriteString("# HELP apexload_fleet_autoscaling_valid_until Expiry of this leader observation in Unix seconds.\n# TYPE apexload_fleet_autoscaling_valid_until gauge\n")
	fmt.Fprintf(body, "apexload_fleet_autoscaling_valid_until{fleet=%q} %.3f\n", fleet, float64(until.UnixMilli())/1000)
	s.writeVacantWorkerSlotAutoscalingZeros(body, now, until)
}

// writeVacantWorkerSlotAutoscalingZeros publishes explicit zero demand for any
// vacant worker slot (1..effectiveMaxSlots-1) so KEDA ScaledObjects on drained
// or retired worker slots return cleanly to minReplicaCount instead of keeping
// stale active/queued demand series after the previous holder released its lease.
func (s *Server) writeVacantWorkerSlotAutoscalingZeros(body *strings.Builder, now, until time.Time) {
	if s == nil || !s.scaleOutEnabled || s.runner == nil || s.runner.runnerExecutionSlot() != 0 || body == nil {
		return
	}
	base, ok := baseAutoscalingFleetID()
	if !ok {
		return
	}
	type leaseReader interface {
		SchedulerLeaseStateContext(ctx context.Context, name string) (storage.SchedulerLeaseState, bool, error)
	}
	reader, hasReader := s.store.(leaseReader)
	if !hasReader || reader == nil {
		return
	}
	upperSlot := s.effectiveMaxSlots()
	s.scaleOutStateMu.RLock()
	if s.maxObservedScaleOutSlots > upperSlot {
		upperSlot = s.maxObservedScaleOutSlots
	}
	for _, retiredSlot := range s.scaleOutState.RetiredSlots {
		if retiredSlot+1 > upperSlot {
			upperSlot = retiredSlot + 1
		}
	}
	s.scaleOutStateMu.RUnlock()
	if upperSlot > 64 {
		upperSlot = 64
	}
	if upperSlot <= 1 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	zeroSignals := []string{
		"total_vusers",
		"active_vusers",
		"total_browser_vusers",
		"active_browser_vusers",
		"reserved_replica_floor",
		"saturated_generators",
	}
	_ = now
	for slot := 1; slot < upperSlot; slot++ {
		leaseName, err := storage.ExecutionLeaseNameForSlot(slot)
		if err != nil {
			continue
		}
		state, found, readErr := reader.SchedulerLeaseStateContext(ctx, leaseName)
		if readErr != nil || (found && !state.Expired) {
			continue
		}
		slotFleet := fleetIDForSlot(base, slot)
		for _, sigName := range zeroSignals {
			fmt.Fprintf(body, "apexload_fleet_autoscaling{fleet=%q,signal=%q} 0\n", slotFleet, sigName)
		}
		fmt.Fprintf(body, "apexload_fleet_autoscaling_valid_until{fleet=%q} %.3f\n", slotFleet, float64(until.UnixMilli())/1000)
	}
}
