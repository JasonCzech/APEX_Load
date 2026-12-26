package signatures

import (
	"math"
	"slices"
)

// Limit says how near its limit a kind of resource must stay to have run out,
// and how far from it to have had room, as parts of that limit.
type Limit struct {
	Saturated float64
	Clear     float64
	// Spare says the rest of the limit is room left: 30% of a pool. Of others,
	// such as an open breaker, there is none to speak of.
	Spare bool
	// Usual says such a level is common in health too, so it is weak evidence:
	// caches and heaps fill the memory they are given.
	Usual bool
}

// Parts of a limit.
const (
	limitSaturated         = 0.9
	limitSaturatedCPU      = 0.85
	limitSaturatedPool     = 0.95
	limitSaturatedThrottle = 0.5
	limitClear             = 0.7
	limitClearThrottle     = 0.1
	limitClearCondition    = 0.05
)

// limits are the kinds whose level says something without a change: the level
// of any other kind has no limit to compare it with.
var limits = map[string]Limit{
	KindCPU:           {Saturated: limitSaturatedCPU, Clear: limitClear, Spare: true},
	KindMemory:        {Saturated: limitSaturated, Clear: limitClear, Spare: true, Usual: true},
	KindPool:          {Saturated: limitSaturatedPool, Clear: limitClear, Spare: true},
	KindKVCache:       {Saturated: limitSaturatedPool, Clear: limitClear, Spare: true},
	KindThreads:       {Saturated: limitSaturated, Clear: limitClear, Spare: true},
	KindDiskBusy:      {Saturated: limitSaturated, Clear: limitClear, Spare: true},
	KindGPUCompute:    {Saturated: limitSaturated, Clear: limitClear, Spare: true},
	KindRateLimit:     {Saturated: limitSaturated, Clear: limitClear, Spare: true},
	KindQueueDepth:    {Saturated: limitSaturated, Clear: limitClear, Spare: true},
	KindCPUThrottle:   {Saturated: limitSaturatedThrottle, Clear: limitClearThrottle},
	KindBreakerOpen:   {Saturated: limitSaturated, Clear: limitClearCondition},
	KindNodeCondition: {Saturated: limitSaturated, Clear: limitClearCondition},
}

// LimitOf is how a kind's level is judged, false for one that has no limit.
func LimitOf(kind string) (Limit, bool) {
	l, ok := limits[kind]
	return l, ok
}

// State is a resource that stayed at its limit, as a signature sees it.
type State struct {
	ID, Series, Kind, Entity string
	Connected                bool
	// Placed is Observation.Placed.
	Placed bool
	// Excess is how far past Limit.Saturated it stayed: 0 there, 1 at the
	// limit itself.
	Excess float64
}

// Levels are what the levels of a kind's series say, without a change: of
// those connected to the symptom, when any is.
type Levels struct {
	Connected bool
	// Saturated stayed at their limit.
	Saturated []State
	// Clear and Unsettled say, one reason a series, that it had room, or that
	// its level shows neither (or its limit is not known).
	Clear, Unsettled []string
}

// contributionOfState is what a state adds, weight before its connection counts.
func (w Weights) contributionOfState(s State, weight float64) contribution {
	if !s.Connected {
		weight *= w.Unconnected
	}
	entity := s.Entity
	if entity == "" {
		entity = s.Series
	}
	return contribution{kind: s.Kind, entity: entity, anomaly: s.ID, weight: weight * (1 + s.Excess)}
}

// heldKinds are the indicator kinds whose level near a limit supports the
// signature.
func (s Signature) heldKinds() []string {
	var out []string
	for _, i := range s.Indicators {
		if _, limited := limits[i.Kind]; limited && i.Direction != Decrease && (s.Principal == "" || i.Kind == s.Principal) {
			out = append(out, i.Kind)
		}
	}
	return out
}

// JudgeState decides a signature for a symptom that was there throughout,
// from the levels of what it is evidenced by: supported when one stayed at its
// limit, contradicted when all had room. A signature none of whose evidence has
// a limit is not applicable: only another run could show it.
func (s Signature) JudgeState(w Weights, symptom string, levels map[string]Levels) Result {
	r := Result{Signature: s.Name}
	kinds := s.heldKinds()
	if len(kinds) == 0 || len(s.Symptoms) > 0 && !slices.Contains(s.Symptoms, symptom) {
		r.Verdict = NotApplicable
		return r
	}
	var support []contribution
	var clear, unsettled []string
	// It is ruled out when every kind had room on something connected.
	penalty, measured, connected, refuted := w.PenaltyFlatLoose, false, false, true
	var lacking []string
	for _, kind := range kinds {
		l, ok := levels[kind]
		if !ok {
			r.Missing, refuted, lacking = append(r.Missing, kind), false, append(lacking, notMeasuredThere(kind))
			continue
		}
		measured = true
		for _, state := range l.Saturated {
			r.States = append(r.States, state)
			support = append(support, w.contributionOfState(state, w.State))
		}
		if l.Connected {
			penalty = w.PenaltyFlat
			connected = connected || len(l.Clear) > 0
		} else {
			lacking = append(lacking, notMeasuredThere(kind))
		}
		refuted = refuted && l.Connected && len(l.Clear) > 0
		clear, unsettled = append(clear, l.Clear...), append(unsettled, l.Unsettled...)
	}
	switch {
	case !measured:
		r.Verdict = MissingEvidence
		return r
	case len(r.States) > 0:
		r.Verdict, r.Score = Supported, w.grouped(support)
	case len(unsettled) > 0:
		r.Verdict, r.Reasons = MissingEvidence, uniqueSorted(unsettled)
	default:
		r.Verdict, r.Score, r.Reasons, r.Refuted = Contradicted, -penalty, clear, refuted
		if connected {
			r.Reasons = append(r.Reasons, lacking...)
		}
		r.Reasons = uniqueSorted(r.Reasons)
	}
	r.Missing = nil
	return r
}

// addStates strengthens a signature a change supports by what else stayed at
// its limit meanwhile, apart from what changed.
func (s Signature) addStates(w Weights, states []State, r *Result) {
	kinds := s.heldKinds()
	var beside []contribution
	for _, state := range states {
		c := w.contributionOfState(state, w.StateBeside)
		if !slices.Contains(kinds, state.Kind) || slices.ContainsFunc(r.Supporting, func(o Observation) bool {
			changed := contributionOf(o, 0)
			return changed.kind == c.kind && (changed.entity == c.entity || o.Series == state.Series)
		}) {
			continue
		}
		r.States = append(r.States, state)
		beside = append(beside, c)
	}
	r.Score += w.grouped(beside)
}

// Excess is how far a use, as a part of its limit, is past where a kind has
// run out.
func (l Limit) Excess(use float64) float64 {
	return math.Max(0, math.Min(1, (use-l.Saturated)/(1-l.Saturated)))
}
