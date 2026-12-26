package rca

import (
	"fmt"
	"slices"
	"strings"

	"github.com/jasonczech/apexload/pkg/rca/signatures"
)

// How far a resource must have run out, as a symptom began, before more of it
// in use is more than weak evidence of a cause.
const (
	// DiskBusyMaterial and ThrottleMaterial are parts of the measure's bound.
	DiskBusyMaterial = 0.5
	ThrottleMaterial = 0.1
	// ReplicationLagMaterial is in seconds.
	ReplicationLagMaterial = 1.0
)

// saturationFit is the confidence a rise of a saturation measure allows: low
// while the resource was still far from running out as the symptom began, and
// medium when how far is not known, also of each of several that one value stands
// for; "" for no limit.
func saturationFit(a, symptom Anomaly, s Series, evidence string, confirm int) (ceiling, reason string) {
	var part float64
	switch evidence {
	case signatures.KindDiskBusy:
		part = DiskBusyMaterial
	case signatures.KindCPUThrottle:
		part = ThrottleMaterial
	case signatures.KindDBReplicationLag:
	case signatures.KindCPU, signatures.KindMemory, signatures.KindPool, signatures.KindGPUCompute, signatures.KindKVCache:
		return roomLeft(a, symptom, s, evidence, confirm)
	default:
		return "", ""
	}
	if s.Semantics.Polarity == signatures.LowerIsWorse {
		return "", ""
	}
	reached := a.from + a.Effect
	if use, known := useAround(s, symptom.Onset, a.OnsetUncertainty+symptom.OnsetUncertainty, confirm); known {
		reached = use
	}
	if part == 0 {
		scale, known := secondsPer(s.Unit)
		switch {
		case !known:
			return ConfidenceMedium, "how long the lag of " + s.ID + " was is not known from its unit"
		case reached*scale < ReplicationLagMaterial:
			return roomSaid(s, fmt.Sprintf("%s was only %.3g s when the symptom began, which few reads would notice", s.ID, reached*scale))
		}
		return "", ""
	}
	bound := s.Semantics.Bound
	switch {
	case bound.Source == "" || bound.Value <= 0:
		return ConfidenceMedium, "what " + s.ID + " can reach at most is not known, so neither is how near it came"
	case reached < part*bound.Value:
		return roomSaid(s, fmt.Sprintf("%s was only at %.3g of at most %.3g when the symptom began, so little of the time was lost to it", s.ID, reached, bound.Value))
	}
	return "", ""
}

// roomLeft holds a resource with a limit to low while it had as much room as rules
// a full one out (signatures.Limit.Clear). An average of several may hide a full one
// among them. Of one whose limit is not known nothing is said.
func roomLeft(a, symptom Anomaly, s Series, evidence string, confirm int) (ceiling, reason string) {
	limit, _ := signatures.LimitOf(evidence)
	bound := s.Semantics.Bound
	if s.Semantics.Polarity == signatures.LowerIsWorse || bound.Source == "" || bound.Value <= 0 {
		return "", ""
	}
	reached := a.from + a.Effect
	if use, known := useAround(s, symptom.Onset, a.OnsetUncertainty+symptom.OnsetUncertainty, confirm); known {
		reached = use
	}
	part := reached / bound.Value
	if part >= limit.Clear {
		return "", ""
	}
	return roomSaid(s, fmt.Sprintf("%s was at %.0f%% of its limit when the symptom began, so it had not run out", s.ID, 100*part))
}

// roomSaid is what the room a series had left makes of a cause: weak evidence, but
// for a value that stands for several, of which one may have had none.
func roomSaid(s Series, reason string) (ceiling, said string) {
	if s.Semantics.Blended {
		return ConfidenceMedium, reason + ", unless one of those it stands for ran out"
	}
	return ConfidenceLow, reason
}

// timed reports whether a series says how long something took, or for what part
// of the time it went on, rather than how often it began.
func timed(s Series) bool {
	unit := strings.ToLower(strings.TrimSpace(s.Unit))
	if unit == "%" || unit == "percent" || unit == "ratio" {
		return true
	}
	if of, per, rate := strings.Cut(unit, "/"); rate {
		_, ofTime := secondsPer(of)
		_, perTime := secondsPer(per)
		return ofTime && perTime
	}
	_, ok := secondsPer(unit)
	return ok
}

// beside is how the series of a kind measured on the same thing as s moved
// around a symptom.
func beside(s Series, kind string, series []Series, moved map[string]signatures.Availability, graph Graph) signatures.Availability {
	var out signatures.Availability
	for _, other := range series {
		state, judged := moved[other.ID]
		if judged && measures(other) == kind && sameThing(s, other, graph) {
			addMovement(&out, state)
		}
	}
	return out
}

// onlyCounted reports whether some of a kind's series only counts how often it
// began and nothing times the same thing: another's time says nothing of it.
func onlyCounted(waits []Series, graph Graph) bool {
	return slices.ContainsFunc(waits, func(s Series) bool {
		return !timed(s) && !slices.ContainsFunc(waits, func(other Series) bool { return timed(other) && sameThing(s, other, graph) })
	})
}
