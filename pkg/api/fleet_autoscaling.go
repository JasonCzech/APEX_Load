package api

import (
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var autoscalingFleetIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:/-]{0,127}$`)

func fleetIDForSlot(baseFleetID string, slot int) string {
	base := strings.TrimSpace(baseFleetID)
	if base == "" || slot <= 0 {
		return base
	}
	return base + "-slot-" + strconv.Itoa(slot)
}

func (s *Server) activeAutoscalingFleetID() (string, bool) {
	base := strings.TrimSpace(os.Getenv("APEXLOAD_FLEET_ID"))
	if !autoscalingFleetIDPattern.MatchString(base) || strings.Contains(strings.ToLower(base), "change-me") {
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
}
