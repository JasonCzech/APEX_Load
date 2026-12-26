package signatures

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

// What became of the check that would disprove a hypothesis.
const (
	// FalsificationHolds: the check was made, and what would disprove the
	// hypothesis was not observed.
	FalsificationHolds = "holds"
	// FalsificationFails: what would disprove the hypothesis was observed.
	FalsificationFails = "fails"
	// FalsificationNotChecked: the run did not measure enough to tell.
	FalsificationNotChecked = "not_checked"
)

// MaxFalsificationReferences bounds what one result names.
const MaxFalsificationReferences = 5

// Falsification is what became of a signature's falsification check for one
// symptom. Reason names evidence kinds by their code, those in Kinds, and
// series by their ID, for the caller to put in words.
type Falsification struct {
	Status string
	Reason string
	Kinds  []string
	// References are the anomalies and states the status rests on or, for one
	// that fails, the series that stayed within their baselines.
	References []string
}

// falsified makes a result, its references bounded.
func falsified(status, reason string, kinds, references []string) Falsification {
	references = slices.Compact(slices.Clone(references))
	return Falsification{Status: status, Reason: reason, Kinds: kinds, References: references[:min(len(references), MaxFalsificationReferences)]}
}

// Falsify evaluates the falsification check of a signature r supports. Only
// what is connected to the symptom decides it: any of it that moved as the
// cause would says it holds, all of it staying within its baseline that it
// fails. Whatever else happened says nothing either way.
func (s Signature) Falsify(ctx Context, r Result) Falsification {
	if s.DisproofNeeds != "" {
		return falsified(FalsificationNotChecked, s.DisproofNeeds, nil, nil)
	}
	var decisive []Observation
	for _, o := range r.Supporting {
		if o.Connected && (s.Principal == "" || o.Kind == s.Principal) {
			decisive = append(decisive, o)
		}
	}
	held := connectedStates(s, r.States)
	if s.NeedsPlace && len(decisive)+len(held) > 0 {
		all := slices.Clone(decisive)
		decisive = slices.DeleteFunc(decisive, func(o Observation) bool { return !o.Placed })
		placed := slices.DeleteFunc(slices.Clone(held), func(state State) bool { return !state.Placed })
		if len(decisive)+len(placed) == 0 {
			return notPlaced(all, held)
		}
		held = placed
	}
	if len(decisive) > 0 {
		if s.Disproof != nil {
			return s.Disproof(ctx, r, decisive)
		}
		return moved(decisive)
	}
	if len(held) > 0 {
		return atLimit(held)
	}
	var check bandCheck
	for _, kind := range s.checkedKinds() {
		a := ctx.Available[kind]
		switch {
		case !a.Any || !a.Connected:
			check.unmeasured = append(check.unmeasured, kind)
		case a.Partial || a.Unjudged || a.Counted || a.Unmeasured != "" || a.Held != "" || a.NoLimit:
			check.unjudged = append(check.unjudged, kind)
		case a.Up || a.Down || a.EarlierUp > 0 || a.EarlierDown > 0 || a.SlightConnected ||
			slices.ContainsFunc(ctx.Observations, func(o Observation) bool { return o.Connected && o.Kind == kind }):
			check.otherwise = append(check.otherwise, kind)
		default:
			check.flat = append(check.flat, kind)
			check.series = append(check.series, a.ConnectedSeries...)
		}
	}
	return check.result()
}

// FalsifyState is Falsify for a symptom that was there throughout, from the
// levels JudgeState judged: at its limit is what moving is to a change, and
// room left what staying within its baseline is.
func (s Signature) FalsifyState(levels map[string]Levels, r Result) Falsification {
	if s.DisproofNeeds != "" {
		return falsified(FalsificationNotChecked, s.DisproofNeeds, nil, nil)
	}
	if held := connectedStates(s, r.States); len(held) > 0 {
		placed := slices.DeleteFunc(slices.Clone(held), func(state State) bool { return !state.Placed })
		switch {
		case !s.NeedsPlace:
			return atLimit(held)
		case len(placed) == 0:
			return notPlaced(nil, held)
		}
		return atLimit(placed)
	}
	check := bandCheck{room: true}
	for _, kind := range s.heldKinds() {
		switch l := levels[kind]; {
		case !l.Connected:
			check.unmeasured = append(check.unmeasured, kind)
		case len(l.Unsettled) > 0 || len(l.Clear) == 0:
			check.unjudged = append(check.unjudged, kind)
		default:
			check.flat = append(check.flat, kind)
		}
	}
	return check.result()
}

// checkedKinds are the kinds the check is about: the principal one, when the
// others only add to it.
func (s Signature) checkedKinds() []string {
	if s.Principal != "" {
		return []string{s.Principal}
	}
	var out []string
	for _, i := range s.Indicators {
		if !slices.Contains(out, i.Kind) {
			out = append(out, i.Kind)
		}
	}
	return out
}

func connectedStates(s Signature, states []State) []State {
	return slices.DeleteFunc(slices.Clone(states), func(state State) bool {
		return !state.Connected || s.Principal != "" && state.Kind != s.Principal
	})
}

// bandCheck sorts the kinds of a check that nothing connected met.
type bandCheck struct {
	flat, unjudged, otherwise, unmeasured []string
	series                                []string
	// room says levels were compared with limits, not changes with baselines.
	room bool
}

func (c bandCheck) result() Falsification {
	const there = " on what the symptom depends on"
	switch {
	case len(c.otherwise) > 0:
		return falsified(FalsificationNotChecked, eitherOf(c.otherwise)+" changed"+there+", but too little, or not at the time or in the way the cause would", c.otherwise, nil)
	case len(c.unjudged) > 0:
		return falsified(FalsificationNotChecked, "not enough is known of "+eitherOf(c.unjudged)+there+" to say whether the cause would show there", c.unjudged, nil)
	case len(c.flat) == 0:
		return falsified(FalsificationNotChecked, "nothing measured "+eitherOf(c.unmeasured)+there, c.unmeasured, nil)
	}
	reason := strings.Join(c.flat, " and ") + " stayed within baseline" + there
	if c.room {
		reason = strings.Join(c.flat, " and ") + " had room left" + there
	}
	kinds := c.flat
	if len(c.unmeasured) > 0 {
		reason += ", where nothing measured " + eitherOf(c.unmeasured)
		kinds = slices.Concat(c.flat, c.unmeasured)
	}
	return falsified(FalsificationFails, reason, kinds, c.series)
}

func eitherOf(kinds []string) string { return strings.Join(kinds, " or ") }

// causeOverLong is how long a symptom may go on once its cause is back to normal
// before that cause no longer accounts for it.
const causeOverLong = 5 * time.Minute

// outlasted is how long the symptom went on once the last of what changed was
// back to normal, 0 when that is no longer than causeOverLong.
func outlasted(observations []Observation) time.Duration {
	least := observations[0].Outlasted
	for _, o := range observations {
		least = min(least, o.Outlasted)
	}
	if least <= causeOverLong {
		return 0
	}
	return least
}

// moved says a check holds because of what changed, or is not settled when the
// symptom went on long after that was over.
func moved(observations []Observation) Falsification {
	var ids, series []string
	for _, o := range observations {
		ids, series = append(ids, o.AnomalyID), append(series, o.Series)
	}
	if long := outlasted(observations); long > 0 {
		return falsified(FalsificationNotChecked, someOf(series)+" changed as the cause would, but the symptom went on for "+long.Round(time.Second).String()+" once that was back to normal", nil, ids)
	}
	return falsified(FalsificationHolds, someOf(series)+" changed as the cause would", nil, ids)
}

// notPlaced says a check about where things ran was not made.
func notPlaced(observations []Observation, states []State) Falsification {
	var ids, series []string
	for _, o := range observations {
		ids, series = append(ids, o.AnomalyID), append(series, o.Series)
	}
	for _, state := range states {
		ids, series = append(ids, state.ID), append(series, state.Series)
	}
	return falsified(FalsificationNotChecked, "whether what the symptom depends on ran where "+someOf(series)+" was measured is not known", nil, ids)
}

// disproveBacklog: a queue that drained while the symptom went on is what the
// check looks for, unless it filled again or was not watched throughout.
func disproveBacklog(ctx Context, _ Result, decisive []Observation) Falsification {
	out, a := moved(decisive), ctx.Available[KindQueueDepth]
	again := slices.ContainsFunc(ctx.Observations, func(o Observation) bool {
		return o.Connected && o.Kind == KindQueueDepth && !slices.ContainsFunc(decisive, func(d Observation) bool { return d.AnomalyID == o.AnomalyID })
	})
	if outlasted(decisive) > 0 && !again && !a.Partial && !a.Unjudged {
		out.Status = FalsificationFails
	}
	return out
}

// atLimit says one does because of what stayed at its limit.
func atLimit(states []State) Falsification {
	var ids, series []string
	for _, state := range states {
		ids, series = append(ids, state.ID), append(series, state.Series)
	}
	return falsified(FalsificationHolds, someOf(series)+" stayed at or near the limit", nil, ids)
}

// someOf names two series and counts the others.
func someOf(series []string) string {
	series = uniqueSorted(slices.Clone(series))
	if more := len(series) - 2; more > 0 {
		return strings.Join(series[:2], ", ") + fmt.Sprintf(" and %d more", more)
	}
	return strings.Join(series, " and ")
}

// disproveScaling: the check is what the symptom did once the replicas were
// there.
func disproveScaling(ctx Context, _ Result, decisive []Observation) Falsification {
	var ids []string
	// The symptom outlasted the last of them to be ready by the least.
	ready, lasted := true, decisive[0].readyFor()
	for _, o := range decisive {
		ids = append(ids, o.AnomalyID)
		ready = ready && o.readyFor() > 0
		lasted = min(lasted, o.readyFor())
	}
	switch {
	case !ready:
		return falsified(FalsificationNotChecked, "the replicas wanted were not all ready before the symptom ended", nil, ids)
	case lasted > replicasReadyLong:
		return falsified(FalsificationFails, fmt.Sprintf("the symptom lasted another %s once the replicas wanted were ready", lasted.Round(time.Second)), nil, ids)
	case ctx.Symptom.Superseded:
		return falsified(FalsificationNotChecked, fmt.Sprintf("the symptom gave way to a larger change %s after the replicas wanted were ready, before it could end", lasted.Round(time.Second)), nil, ids)
	case !ctx.Symptom.Recovered:
		return falsified(FalsificationNotChecked, fmt.Sprintf("the load changed %s after the replicas wanted were ready, before the symptom could end", lasted.Round(time.Second)), nil, ids)
	}
	return falsified(FalsificationHolds, fmt.Sprintf("the symptom ended within %s of the replicas wanted being ready", lasted.Round(time.Second)), nil, ids)
}

// disproveLoss is disproveScaling where the replicas wanted were measured too.
func disproveLoss(ctx Context, r Result, decisive []Observation) Falsification {
	var ids []string
	unknown := false
	for _, o := range decisive {
		ids, unknown = append(ids, o.AnomalyID), unknown || o.Replicas == nil
	}
	if unknown {
		return falsified(FalsificationNotChecked, "how many replicas were wanted was not measured, so when enough were ready again is not known", nil, ids)
	}
	return disproveScaling(ctx, r, decisive)
}

// readyFor is how long the symptom lasted once every replica wanted was ready.
func (o Observation) readyFor() time.Duration {
	if o.Replicas == nil {
		return 0
	}
	return o.Replicas.ReadyFor
}

// disproveThreads: more threads in use leave idle ones unless they reached
// their bound; work that waited for one says none was idle.
func disproveThreads(_ Context, r Result, decisive []Observation) Falsification {
	var short []Observation
	for _, o := range decisive {
		if o.Kind == KindThreadQueue || o.AtBound {
			short = append(short, o)
		}
	}
	if len(short) > 0 {
		return moved(short)
	}
	if held := connectedStates(Signature{}, r.States); len(held) > 0 {
		return atLimit(held)
	}
	return falsified(FalsificationNotChecked, "how many threads there are at most is not known, so idle ones may have remained", nil, nil)
}

// disprovePayload: the size grew, so the check is whether that, and not a
// slower byte, is what the time was spent on.
func disprovePayload(_ Context, r Result, decisive []Observation) Falsification {
	if r.PhaseExplained {
		out := moved(decisive)
		if out.Status != FalsificationHolds {
			return out
		}
		out.Reason += ", and the added bytes account for the added download time"
		return out
	}
	return falsified(FalsificationNotChecked, "the responses grew, but whether each byte also took longer could not be told", nil, moved(decisive).References)
}
