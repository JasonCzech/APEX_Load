package api

import (
	"math"
	"sort"
	"time"
)

// Per-group goal sizing.
//
// The aggregate goal controller steps the run's total VUsers by 5–25 % once a
// goal window, which takes minutes to climb from a handful of VUsers to the
// hundreds a target can need, and splits the total by target share alone, so
// a slow group gets as many VUsers per TPS as a fast one. Sizing each group by
// Little's Law instead — the VUsers a group needs are its target over what one
// of its VUsers delivers — reaches the target in one or two steps. The
// throughput cap holds each group to its target, so the reserve sized above
// the target never becomes overshoot: it is what absorbs a rise in response
// time without waiting for the next step.
//
// What one VUser delivers is measured over the goal window as the group's
// attempted (passed and failed) transaction rate over its active VUsers. A
// VUser that waits on the cap delivers less than it could, so the measure
// errs low and the sizing high, which the cap makes harmless. Attempted
// rather than passed transactions are compared with the target so a target
// that starts failing is not met with more VUsers: the cap would not let them
// send more anyway.
//
// A group the cap itself holds back — a seed that over-estimates the script
// while it fades, the correction after a burst, a step down — reads as short
// too, although more VUsers would not help. Three checks keep such a group
// from ratcheting up to max_vusers, since this controller never scales a
// group down:
//
//   - Where the engine reports how many VUsers wait on the cap, the
//     per-VUser rate is measured over the busy ones only, and a group whose
//     VUsers wait on the cap is not short of VUsers at all.
//   - A shortfall must be larger than the window's counting noise (at 10 TPS
//     a 9 s window holds about 90 transactions, and ±10 % of that is chance)
//     or have lasted goalPersistentShortfall: chance does not keep a group
//     short window after window, so a steady shortfall at a low rate is
//     still answered.
//   - A scale-up that did not raise the group's attempts holds the group at
//     its target: whatever limits it is not its VUsers.

const (
	// goalScaleUpCadence is how soon after a scale the controller may scale a
	// group up again. Shorter than the goal window: the per-VUser rate is
	// measured as means over the window, so it stays consistent across a
	// scale, and a shortfall from a latency rise is answered in seconds.
	goalScaleUpCadence = 3 * time.Second
	// goalWarmReserve is the share of VUsers sized above a group's target.
	goalWarmReserve = 0.12
	// goalShortfallTolerance is how far below its target a group's window
	// may deliver before it is scaled up, as the run's goal alert uses.
	goalShortfallTolerance = goalGapAlertPct / 100
	// goalMinSizingSamples is the samples a group's window needs before its
	// per-VUser rate is trusted.
	goalMinSizingSamples = 3
	// goalMaxScaleUpStep bounds one scale-up of a group to the larger of
	// doubling it and this many more VUsers, so a rate measured while new
	// VUsers were still starting cannot size a group many times over.
	goalMaxScaleUpStep = 50
	// goalCapWaitingMin is the least mean number of VUsers waiting on a
	// group's cap, and goalCapWaitingShare the least share of its VUsers,
	// for the group to count as held back by the cap rather than short of
	// VUsers. The warm reserve keeps about 12 % waiting when a group is
	// sized right, so a group at either bound has VUsers to spare.
	goalCapWaitingMin   = 0.5
	goalCapWaitingShare = 0.05
	// goalShortfallNoiseSigmas is how many standard deviations of the
	// window's transaction count (Poisson: the square root of the count the
	// target asks for) a shortfall must exceed to be acted on.
	goalShortfallNoiseSigmas = 2.0
	// goalScaleUpMinGain is the least share of a scale-up's expected gain in
	// attempts the next settled window must show for the group to be scaled
	// again for the same target.
	goalScaleUpMinGain = 0.25
	// goalIneffectiveScaleHold is how long a group whose scale-up did not
	// raise its attempts is held before the controller tries again.
	goalIneffectiveScaleHold = 2 * time.Minute
	// goalPersistentShortfall is how long a group must have been short of
	// its target, sample after sample, for a shortfall within counting noise
	// to be acted on.
	goalPersistentShortfall = 20 * time.Second
	// goalScaleUpJudgeDelay is how long after a scale-up its effect is
	// judged: new VUsers count as active while they still run init (a
	// login, a warm-up) and the window's means lag, so an earlier window
	// would read a working scale-up as ineffective.
	goalScaleUpJudgeDelay = 15 * time.Second
	// goalShortfallSampleGap is the longest gap between samples a shortfall
	// spell survives; a pause or a stall in reporting starts a new one.
	goalShortfallSampleGap = 5 * time.Second
)

// goalGroupWindowStats is one group's settled goal window: means over the
// latest samples of the window in which the group had the same target and
// (within goalSettledVUsersTolerance) the same active VUsers.
//
// Only a settled window shows what the group's VUsers deliver. Samples from
// before a target change were held to another target; samples taken while
// VUsers were starting, or before a pre-warm added VUsers that idled on the
// cap, count VUsers that were not yet delivering. Mixing them in reads the
// group as slower than it is, and sizing on that over-scales it.
type goalGroupWindowStats struct {
	samples   int
	target    float64
	passed    float64
	attempted float64
	vusers    float64
	// unknown is set when no sample of the window has an attempted rate.
	unknown bool
	// waiting is the mean VUsers waiting on the group's throughput cap over
	// the samples that report it; waitingKnown is set when every sample of
	// the window does (older generators do not).
	waiting             float64
	waitingKnown        bool
	notAllShardsWaiting bool
	// span is the time the window covers, from its oldest sample to its
	// newest plus one sample interval; zero with a single sample.
	span time.Duration
	// The newer half of the window, for recentPerVUserTPS: its samples
	// (zero when any of them has no attempted rate) and their means.
	recentSamples   int
	recentSeconds   float64
	recentAttempted float64
	recentVUsers    float64
	recentWaiting   float64
}

// goalSettledVUsersTolerance is how far a sample's active VUsers may differ
// from the latest sample's for the group to count as settled, at least one
// VUser: a fleet's active count moves by a VUser or two as generators
// report.
const goalSettledVUsersTolerance = 0.02

func goalGroupWindow(samples []goalThroughputSample, name string) goalGroupWindowStats {
	var stats goalGroupWindowStats
	ordered := append([]goalThroughputSample(nil), samples...)
	sort.SliceStable(ordered, func(i, j int) bool { return ordered[i].at.After(ordered[j].at) })
	settledTarget, settledVUsers, started := 0.0, 0.0, false
	known, waitingReported := 0, 0
	var newest, oldest time.Time
	// The settled samples, newest first, and whether the window begins where
	// the group's target or VUsers changed (or where its samples begin).
	settled, cut := ordered[:0:0], false
	for _, sample := range ordered {
		target, ok := sample.groupTargets[name]
		if !ok {
			cut = true
			break
		}
		vusers, reported := sample.groupVUsers[name]
		if !reported {
			cut = true
			break
		}
		if !started {
			settledTarget, settledVUsers, started = target, vusers, true
		} else if math.Abs(target-settledTarget) > 1e-9 ||
			math.Abs(vusers-settledVUsers) > math.Max(1, math.Floor(settledVUsers*goalSettledVUsersTolerance)) {
			cut = true
			break
		}
		settled = append(settled, sample)
	}
	if len(settled) > 1 && settled[0].at.Sub(settled[len(settled)-1].at) < goalThroughputWindow/2 {
		// Fewer samples than half a window holds: the group's samples begin
		// here (the run's start, or the end of a gap in reporting).
		cut = true
	}
	if cut {
		// The window begins with the group's VUsers newly at this count. The
		// samples before any of them attempted a transaction are their
		// start-up (a login), not what they deliver: counted in, a group of
		// 8 VUsers that logged in for 4 s read as a fifth as fast as it
		// was, and was grown to 58.
		// A window with no attempts at all is kept whole: that is a group
		// that delivers nothing, which the caller must see.
		// A group whose target is so low that a sample without an attempt
		// is ordinary is kept whole too: those samples are its idle time.
		delivering := len(settled)
		for delivering > 0 && settledTarget >= goalStartUpTrimMinTPS {
			sample := settled[delivering-1]
			if sample.groupAttemptsUnknown[name] || sample.groupAttempted[name] > 0 {
				break
			}
			delivering--
		}
		if delivering > 0 {
			settled = settled[:delivering]
		}
	}
	recent, recentKnown := (len(settled)+1)/2, 0
	for index, sample := range settled {
		target, vusers := sample.groupTargets[name], sample.groupVUsers[name]
		stats.samples++
		stats.target += target
		stats.passed += sample.groups[name]
		stats.vusers += vusers
		if newest.IsZero() {
			newest = sample.at
		}
		oldest = sample.at
		waiting, waitingOK := sample.groupWaiting[name]
		if waitingOK {
			waitingReported++
			stats.waiting += waiting
		}
		if index < recent {
			stats.recentVUsers += vusers
			stats.recentWaiting += waiting
		}
		if sample.groupNotAllShardsWaiting[name] {
			stats.notAllShardsWaiting = true
		}
		if sample.groupAttemptsUnknown[name] {
			continue
		}
		known++
		stats.attempted += sample.groupAttempted[name]
		if index < recent {
			recentKnown++
			stats.recentAttempted += sample.groupAttempted[name]
		}
	}
	if recent > 0 && recentKnown == recent {
		stats.recentSamples = recent
		stats.recentAttempted /= float64(recent)
		stats.recentVUsers /= float64(recent)
		stats.recentWaiting /= float64(recent)
	}
	if stats.samples > 0 {
		n := float64(stats.samples)
		stats.target /= n
		stats.passed /= n
		stats.vusers /= n
		stats.unknown = known == 0
		if known > 0 {
			stats.attempted /= float64(known)
		}
		stats.waitingKnown = waitingReported == stats.samples
		if waitingReported > 0 {
			stats.waiting /= float64(waitingReported)
		}
		if stats.samples > 1 && newest.After(oldest) {
			covered := newest.Sub(oldest)
			stats.span = covered + covered/time.Duration(stats.samples-1)
			stats.recentSeconds = stats.span.Seconds() * float64(stats.recentSamples) / float64(stats.samples)
		}
	}
	return stats
}

// capLimited reports whether the group's VUsers wait on its throughput cap:
// it then has VUsers to spare, and a shortfall is the cap's (a seed fading,
// a step down settling), not one more VUsers would close.
// vusersIdle reports whether the samples that reported waiting VUsers show
// as many as capLimited asks for, whether or not every sample and shard
// reported: one sample without the count must not lift the bound on growing
// a group whose VUsers wait (boundGoalIdleScaleUp).
func (stats goalGroupWindowStats) vusersIdle() bool {
	return stats.waiting >= math.Max(goalCapWaitingMin, goalCapWaitingShare*stats.vusers)
}

func (stats goalGroupWindowStats) capLimited() bool {
	return stats.waitingKnown && !stats.notAllShardsWaiting && stats.waiting >= math.Max(goalCapWaitingMin, goalCapWaitingShare*stats.vusers)
}

// shortfallBeyondNoise reports whether the window's shortfall from floor is
// more than chance: a Poisson count of the transactions the target asks for
// over the window varies by its square root. A window whose span is not
// known (a single sample) is taken at its word.
func (stats goalGroupWindowStats) shortfallBeyondNoise(floor float64) bool {
	if stats.attempted >= floor {
		return false
	}
	seconds := stats.span.Seconds()
	if !(seconds > 0) {
		return true
	}
	expected := stats.target * seconds
	deficit := (stats.target - stats.attempted) * seconds
	return deficit > math.Max(3, goalShortfallNoiseSigmas*math.Sqrt(expected))
}

// perVUserTPS is the window's attempted TPS per busy VUser, zero when the
// window does not show it. VUsers waiting on the cap are not busy: counting
// them would read the group as slower than it is and size it too high. With
// no waiting count (an older generator), every active VUser counts.
func (stats goalGroupWindowStats) perVUserTPS() float64 {
	if stats.unknown || stats.samples < goalMinSizingSamples || stats.vusers <= 0 || stats.attempted <= 0 {
		return 0
	}
	busy := stats.vusers
	if stats.waitingKnown {
		busy = math.Max(1, stats.vusers-stats.waiting)
	}
	rate := stats.attempted / busy
	if math.IsNaN(rate) || math.IsInf(rate, 0) {
		return 0
	}
	return rate
}

// goalStartUpTrimMinTPS is the target from which a sample with no attempt
// at the start of a window is read as VUsers starting up: at 5 TPS fewer
// than one sample in a hundred is empty by chance.
const goalStartUpTrimMinTPS = 5.0

// goalRecentRateMinAttempts is how many attempts the newer half of a
// window must hold for its rate to be read apart from the whole window's,
// and goalRecentRateMinDrop how far below it must be: half a window of a
// slow group is a handful of transactions, and the lower of two noisy
// rates sizes a group too large.
const (
	goalRecentRateMinAttempts = 30.0
	goalRecentRateMinDrop     = 0.10
)

// recentPerVUserTPS is perVUserTPS over the newer half of the window, zero
// when that half is too short to show it. A window that straddles the
// moment a group slowed (its target system's latency rose) still holds
// samples from before: sized on the whole of it, a group whose rate had
// halved was read a fifth faster than it was, grown to nine tenths of what
// it needed, and left 6 % short until the shortfall had lasted.
func (stats goalGroupWindowStats) recentPerVUserTPS() float64 {
	if stats.recentSamples < goalMinSizingSamples || stats.recentVUsers <= 0 || stats.recentAttempted <= 0 ||
		stats.recentAttempted*stats.recentSeconds < goalRecentRateMinAttempts {
		return 0
	}
	busy := stats.recentVUsers
	if stats.waitingKnown {
		busy = math.Max(1, stats.recentVUsers-stats.recentWaiting)
	}
	rate := stats.recentAttempted / busy
	if math.IsNaN(rate) || math.IsInf(rate, 0) {
		return 0
	}
	return rate
}

// recordGoalGroupRates keeps each group's per-VUser rate as of the window
// that ends at sample. A window measured over busy VUsers (the engine
// reports those waiting on the cap) shows what a VUser delivers, and
// replaces the rate, so a rate measured during a latency spike does not
// outlive it. Without that count, a window short of its target shows what
// the group's VUsers can do, and replaces the rate; a window at its target
// shows only a lower bound — the cap held the VUsers back — so it replaces
// the rate only when it is the first or a higher one. A window that does
// not show a rate keeps the last.
func recordGoalGroupRates(state *goalControllerState, sample goalThroughputSample) {
	recordGoalGroupRatesWithReadiness(state, sample, true)
}

func recordGoalGroupRatesWithReadiness(state *goalControllerState, sample goalThroughputSample, loadReady bool) {
	if state == nil || sample.at.IsZero() {
		return
	}
	if !loadReady {
		clear(state.groupShortSince)
	}
	samples := goalWindowSamples(state, sample)
	for name := range sample.groupTargets {
		stats := goalGroupWindow(samples, name)
		if loadReady {
			trackGoalGroupShortfall(state, name, stats, sample.at)
		}
		rate := stats.perVUserTPS()
		if rate <= 0 {
			continue
		}
		stored := state.groupRates[name]
		short := stats.attempted < stats.target*(1-goalShortfallTolerance)
		if !stats.waitingKnown && !short && stored > 0 && rate <= stored {
			continue
		}
		if state.groupRates == nil {
			state.groupRates = make(map[string]float64)
		}
		state.groupRates[name] = rate
	}
}

// trackGoalGroupShortfall remembers since when a group has been short of its
// target without its VUsers waiting on the cap; any sample that is not
// short ends the spell, and so does a target change.
//
// A group whose target a TPS traffic profile moves (shortAcrossTargets) is
// the exception: its target may change every few seconds, so a spell that
// ended at each change never lasted, and a group short of every target it
// was given was never answered. Its spell carries over a target change,
// marked as crossed, for as long as every sample is short of the target then
// in force.
func trackGoalGroupShortfall(state *goalControllerState, name string, stats goalGroupWindowStats, at time.Time) {
	short := stats.samples > 0 && stats.target > 0 && !stats.unknown &&
		stats.attempted < stats.target*(1-goalShortfallTolerance)
	spell, tracked := state.groupShortSince[name]
	moved := tracked && math.Abs(spell.target-stats.target) > 1e-9
	switch {
	case !short:
		delete(state.groupShortSince, name)
	case !tracked || (moved && !state.shortAcrossTargets) || at.Sub(spell.seen) > goalShortfallSampleGap:
		if state.groupShortSince == nil {
			state.groupShortSince = make(map[string]goalShortfallSpell)
		}
		state.groupShortSince[name] = goalShortfallSpell{since: at, seen: at, target: stats.target}
	default:
		spell.seen = at
		if moved {
			spell.target, spell.crossed, spell.movedAt = stats.target, true, at
		}
		state.groupShortSince[name] = spell
	}
}

// goalShortfallSpell is when a group's current shortfall began, when it was
// last seen short, and the target it was short of. crossed is set once the
// spell has carried over a target change.
type goalShortfallSpell struct {
	since, seen time.Time
	target      float64
	// crossed is set when the spell carried over a target change, at
	// movedAt.
	crossed bool
	movedAt time.Time
}

// goalShortfallCrossedTargets reports whether a group's shortfall spell has
// carried over a target change.
// A spell that has since lasted goalPersistentShortfall at one target is a
// shortfall at that target like any other.
func goalShortfallCrossedTargets(state *goalControllerState, name string, now time.Time) bool {
	if state == nil {
		return false
	}
	spell := state.groupShortSince[name]
	return spell.crossed && now.Sub(spell.movedAt) < goalPersistentShortfall
}

// goalShortfallPersisted reports whether a group has been short of its
// current target for goalPersistentShortfall.
func goalShortfallPersisted(state *goalControllerState, name string, target float64, now time.Time) bool {
	if state == nil {
		return false
	}
	spell, ok := state.groupShortSince[name]
	return ok && math.Abs(spell.target-target) <= 1e-9 && now.Sub(spell.since) >= goalPersistentShortfall
}

// goalVUsersForTPS is the VUsers a group needs to attempt targetTPS when
// each VUser attempts perVUserTPS, with the warm reserve.
func goalVUsersForTPS(targetTPS, perVUserTPS float64) int {
	if targetTPS <= 0 || perVUserTPS <= 0 || math.IsNaN(targetTPS) || math.IsInf(targetTPS, 0) {
		return 0
	}
	// The epsilon keeps float noise (25 × 1.12 = 28.000000000000004) from
	// adding a VUser.
	need := math.Ceil(targetTPS/perVUserTPS*(1+goalWarmReserve) - 1e-9)
	if need >= float64(MaxEngineVUsersForGoalSizing) || math.IsNaN(need) {
		return MaxEngineVUsersForGoalSizing
	}
	return max(1, int(need))
}

// MaxEngineVUsersForGoalSizing bounds a sized group before the run's own
// VUser bounds and admission apply, so a vanishing measured rate cannot
// overflow the conversion.
const MaxEngineVUsersForGoalSizing = 1_000_000

// goalGroupScalePlan is the per-group scale-up the controller proposes.
type goalGroupScalePlan struct {
	// targets are the groups to scale up and their new VUsers; increase is
	// the VUsers they add.
	targets  map[string]int
	increase int
	// sized is set when at least one group's window showed its per-VUser rate
	// (or it was woken from zero, or it is on target in a window too young
	// to show a rate, or has the VUsers its last known rate asks for): the
	// plan then speaks for the run, and the
	// aggregate controller's coarser scale-up is not applied beside it —
	// unless unsized is set: a group is short but its window has not
	// settled long enough to size it, and only the aggregate can help it.
	sized   bool
	unsized bool
	// unreported is set when a group with VUsers is missing from the latest
	// sample. It is not known to be short, so it keeps the aggregate scale-up
	// beside a sized plan but not beside a holding one: a failing system is
	// not given more VUsers on a group's silence.
	unreported bool
	// targetTPS is the target each planned group was sized for; a plan whose
	// group's target has since moved is stale and is not applied.
	targetTPS map[string]float64
	// holding is set when a group is short of its passed target while its
	// attempts meet it, while it records only failures, or when its last
	// scale-up did not raise its attempts: the target system is failing or
	// saturated and more VUsers would not deliver more.
	holding bool
	// attempted is each planned group's attempted TPS when it was sized, so
	// the next window can tell whether the scale-up helped.
	attempted map[string]float64
}

// planGoalGroupScaleUp sizes each goal-managed load group that is short of
// its target. It never scales a group down: an over-delivering group is held
// to its target by its throughput cap, and surplus VUsers are left to the
// aggregate controller's slower path (on a TPS traffic-profile run, to the
// profile's release a hold after a step down).
func planGoalGroupScaleUp(test *ManagedTest, now time.Time, live *LiveMetrics) goalGroupScalePlan {
	var plan goalGroupScalePlan
	if test == nil || live == nil || test.GoalConfig == nil || test.GoalConfig.TargetAverageTPS == nil {
		return plan
	}
	state := test.goalControl
	if state != nil && state.lastScaleAt != nil && now.Sub(*state.lastScaleAt) < goalScaleUpCadence {
		return plan
	}
	targets := effectiveGoalTargetStatuses(test, now)
	if len(targets) == 0 {
		return plan
	}
	samples := goalWindowSamples(state, goalThroughputSampleOf(test, live, targets))
	for _, group := range test.Groups {
		target, ok := targets[group.Name]
		if !ok || target.TargetTPS <= 0 || group.Role == GroupRoleObserver || group.RuntimeState == "ended" {
			continue
		}
		current := groupCurrentVUsers(group)
		stats := goalGroupWindow(samples, group.Name)
		if current > 0 && stats.samples == 0 {
			// Not in the latest sample: nothing to judge it on, so it must not
			// count as on target and hold back the aggregate scale-up.
			plan.unreported = true
			continue
		}
		if current > 0 && stats.unknown {
			plan.holding = true
			continue
		}
		floor := stats.target * (1 - goalShortfallTolerance)
		persistedShortfall := goalShortfallPersisted(state, group.Name, stats.target, now)
		if persistedShortfall && goalShortfallCrossedTargets(state, group.Name, now) && (stats.vusersIdle() || stats.samples < goalMinSizingSamples) {
			// A spell that lasted only by carrying over target changes does
			// not overrule the cap: with VUsers waiting on it, the group
			// is short of each new target for the cap's own first moments
			// at it, not for want of VUsers. Nor does it act on a window too
			// young to size: the settle wait and the ineffective hold are
			// kept per target and know nothing of this one yet, so the
			// spell is answered only by a sizing on the measured rate.
			persistedShortfall = false
		}
		noteGoalIneffectiveScaleStreak(state, group.Name, current > 0 && stats.attempted >= floor && stats.samples >= goalMinSizingSamples, now)
		if current > 0 && (stats.attempted >= floor || (stats.capLimited() && !persistedShortfall) ||
			(stats.samples >= goalMinSizingSamples && !stats.shortfallBeyondNoise(floor) && !persistedShortfall)) {
			// On target, held back by the cap rather than short of VUsers, or
			// short by no more than chance.
			// A window too young to size on (the target or the VUsers
			// just changed) in which the group is on target, or short
			// with VUsers waiting on the cap: it has the VUsers it
			// needs now. Left unmarked, the aggregate controller judged
			// it on the run's whole window, which still held the step
			// before or the VUsers' start-up, and added 5 to 25 % more
			// VUsers at every rise of a profile. It speaks for the run as
			// a sized group does, and no more: a group missing from the
			// sample still gets the aggregate's help.
			plan.sized = true
			if stats.passed < floor && stats.attempted >= floor {
				plan.holding = true
			}
			continue
		}
		if current > 0 && goalScaleUpWasIneffective(state, group.Name, target.TargetTPS, current, stats, now) {
			// The last scale-up for this target added VUsers without adding
			// attempts: the target system or the generators limit the group,
			// not its VUsers.
			plan.holding = true
			continue
		}
		if current > 0 && goalScaleUpSettling(state, group.Name, target.TargetTPS, now) {
			// The last scale-up for this target has not had time to show
			// in the window: sizing again on the same shortfall would add
			// VUsers for it twice, and again every window after.
			plan.holding = true
			continue
		}
		desired := 0
		if rate := stats.perVUserTPS(); rate > 0 {
			if recent := stats.recentPerVUserTPS(); recent > 0 && recent < rate*(1-goalRecentRateMinDrop) {
				// The group has slowed within the window: size it on what
				// its VUsers deliver now.
				rate = recent
			}
			if (persistedShortfall || stats.notAllShardsWaiting) && stats.waitingKnown && stats.waiting > 0 && stats.vusers > 0 && stats.attempted > 0 {
				if fleetRate := stats.attempted / stats.vusers; fleetRate < rate {
					rate = fleetRate
				}
			}
			plan.sized = true
			desired = goalVUsersForTPS(target.TargetTPS, rate)
		} else if current > 0 {
			if need := goalVUsersForTPS(target.TargetTPS, goalRememberedRate(test, state, group.Name)); need > 0 && current >= need && !persistedShortfall {
				// The window has no rate yet (the target just moved, VUsers
				// were just added or are still starting) and the group
				// already has the VUsers its last known rate, measured or
				// calibrated, says this target needs. A profile's rise is
				// short for its first second or two whatever its VUsers;
				// leaving that to the aggregate controller added 5 to 25 %
				// more VUsers at every rise, and they were never released.
				// A shortfall that lasts is still answered. The group speaks
				// for the run as a sized one does.
				plan.sized = true
				continue
			}
			// No rate to size on: the window has not settled, or no
			// transaction completed in it. The latter cannot tell a hung
			// target system from iterations slower than the window, so it is
			// left to the aggregate controller as before; a hang that ends in
			// timeouts records errors and holds the group then.
			plan.unsized = true
		} else if current == 0 {
			plan.sized = true
			// A suspended group woken by a target: start from the rate it had,
			// or a single VUser.
			desired = max(1, goalVUsersForTPS(target.TargetTPS, goalRememberedRate(test, state, group.Name)))
		}
		desired = boundGoalScaleUpStep(current, desired)
		if desired > current && current > 0 && stats.vusersIdle() {
			if desired = boundGoalIdleScaleUp(state, group.Name, target.TargetTPS, current, desired); desired <= current {
				plan.holding = true
				continue
			}
		}
		if desired > current {
			if plan.targets == nil {
				plan.targets = make(map[string]int)
				plan.targetTPS = make(map[string]float64)
				plan.attempted = make(map[string]float64)
			}
			plan.targets[group.Name] = desired
			plan.targetTPS[group.Name] = target.TargetTPS
			plan.attempted[group.Name] = stats.attempted
		}
	}
	plan.targets = fitGoalGroupTargetsToMaxVUsers(test, plan.targets, targets)
	if len(plan.targets) > 0 {
		effectiveTargets := effectiveGoalTargetStatuses(test, now)
		if plan.targetTPS == nil {
			plan.targetTPS = make(map[string]float64, len(plan.targets))
		}
		for name := range plan.targets {
			if _, ok := plan.targetTPS[name]; !ok {
				if targetStatus, exists := effectiveTargets[name]; exists {
					plan.targetTPS[name] = targetStatus.TargetTPS
				} else if targetStatus, exists := targets[name]; exists {
					plan.targetTPS[name] = targetStatus.TargetTPS
				}
			}
		}
	}
	for _, group := range test.Groups {
		if target, ok := plan.targets[group.Name]; ok {
			plan.increase += target - groupCurrentVUsers(group)
		}
	}
	return plan
}

// boundGoalScaleUpStep holds one scale-up of a group to the larger of
// doubling it and goalMaxScaleUpStep more VUsers (goalMaxScaleUpStep from
// zero), so a rate measured low cannot size a group many times over at once.
func boundGoalScaleUpStep(current, desired int) int {
	if current > 0 {
		return min(desired, max(2*current, current+goalMaxScaleUpStep))
	}
	return min(desired, goalMaxScaleUpStep)
}

// goalRememberedRate is a group's last measured attempted TPS per VUser or,
// before the run has measured it, the rate its calibration receipt implies.
func goalRememberedRate(test *ManagedTest, state *goalControllerState, group string) float64 {
	if state != nil && state.groupRates[group] > 0 {
		return state.groupRates[group]
	}
	if test == nil || test.GoalConfig == nil || test.GoalConfig.Calibration == nil {
		return 0
	}
	receipt, ok := test.GoalConfig.Calibration.Groups[group]
	if !ok {
		return 0
	}
	return goalCalibrationSeedRate(receipt)
}

// goalGroupScaleUp is a group's last per-group scale-up: the target it was
// sized for, its VUsers before and after, and its attempted TPS before.
type goalGroupScaleUp struct {
	at              time.Time
	targetTPS       float64
	before, after   int
	attemptedBefore float64
	// judged is set once the scale-up's effect has been read, and
	// ineffective when it added VUsers without adding attempts.
	judged, ineffective bool
	// ineffectiveStreak counts the consecutive ineffective scale-ups for
	// this target, this one included once judged: each doubles the hold.
	ineffectiveStreak int
	// onTargetSince is when the group was last seen to reach its target and
	// has stayed there since; zero while it is short.
	onTargetSince time.Time
}

// goalScaleTargetTolerance is how far a group's target may move and still
// be the target its last scale-up was sized for. An exact match let a
// target that wobbles in its last decimal (a traffic profile's does) lift
// every hold; a real step is a new demand and is answered at once.
const goalScaleTargetTolerance = 0.05

func goalSameScaleTarget(sizedFor, target float64) bool {
	return math.Abs(sizedFor-target) <= goalScaleTargetTolerance*math.Max(math.Abs(sizedFor), math.Abs(target))
}

// goalScaleUpSettling reports whether a group's last scale-up, for the
// target it still has, is too recent to have been judged. Without it a
// group short with every VUser busy was scaled again each window on the
// shortfall its last scale-up was already sized for, doubling every few
// seconds until max_vusers, or without limit when none was set.
func goalScaleUpSettling(state *goalControllerState, group string, targetTPS float64, now time.Time) bool {
	if state == nil {
		return false
	}
	last, ok := state.groupScaleUps[group]
	if !ok || last.judged || last.after <= last.before || !goalSameScaleTarget(last.targetTPS, targetTPS) {
		return false
	}
	since := now.Sub(last.at)
	return since >= 0 && since < goalScaleUpJudgeDelay
}

// goalIdleCeiling is the VUsers and target a group had when it was first
// grown while its VUsers waited on the cap.
type goalIdleCeiling struct {
	vusers    int
	targetTPS float64
}

// goalIdleScaleUpLimit is how many times the VUsers a group had when first
// grown with its VUsers waiting on the cap it may be grown to in that state.
const goalIdleScaleUpLimit = 4

// boundGoalIdleScaleUp bounds a scale-up of a group whose VUsers wait on the
// cap, which is taken only because its shortfall persisted. VUsers that are
// idle are not what such a group is short of, so the scale-up is a guess,
// and holds between guesses do not bound them: delivery that dips and
// recovers on its own ends every hold, and a group grew to a million VUsers
// in an hour. The group is therefore never grown in that state past
// goalIdleScaleUpLimit times the VUsers it had when first grown in it, more
// in proportion when its target has risen since. A group whose VUsers are
// all busy is not bounded here.
func boundGoalIdleScaleUp(state *goalControllerState, group string, targetTPS float64, current, desired int) int {
	if state == nil {
		return desired
	}
	ceiling, ok := state.groupIdleCeilings[group]
	if !ok {
		if state.groupIdleCeilings == nil {
			state.groupIdleCeilings = make(map[string]goalIdleCeiling)
		}
		ceiling = goalIdleCeiling{vusers: current, targetTPS: targetTPS}
		state.groupIdleCeilings[group] = ceiling
	}
	limit := float64(ceiling.vusers) * goalIdleScaleUpLimit
	if ceiling.targetTPS > 0 && targetTPS > ceiling.targetTPS {
		limit *= targetTPS / ceiling.targetTPS
	}
	return min(desired, int(math.Ceil(limit)))
}

// goalIneffectiveScaleHoldDoublings bounds the hold at 64 times the base
// (about two hours), so a target system that recovers late in a long run is
// still tried again.
const goalIneffectiveScaleHoldDoublings = 6

// goalIneffectiveScaleHoldFor is how long a group is held after its
// streak-th consecutive ineffective scale-up: the base hold, doubled by each
// earlier one, so a group VUsers cannot help stops growing instead of
// adding VUsers every hold for the rest of the run.
func goalIneffectiveScaleHoldFor(streak int) time.Duration {
	return goalIneffectiveScaleHold << min(max(streak-1, 0), goalIneffectiveScaleHoldDoublings)
}

// recordGoalGroupScaleUps remembers the per-group scale-ups a round applied.
// Caller holds tr.mu.
func recordGoalGroupScaleUps(state *goalControllerState, update goalControllerUpdate, before map[string]int, applied map[string]int, at time.Time) {
	if state == nil || len(update.GroupTargets) == 0 {
		return
	}
	for name, after := range applied {
		if after <= before[name] {
			continue
		}
		delete(state.groupShortSince, name)
		sizedFor, ok := update.GroupTargetTPS[name]
		if !ok {
			continue
		}
		if state.groupScaleUps == nil {
			state.groupScaleUps = make(map[string]goalGroupScaleUp)
		}
		// The streak survives a scale-up whose effect was never read; only
		// an effective one, or a new target, ends it.
		streak := 0
		if previous, had := state.groupScaleUps[name]; had && !(previous.judged && !previous.ineffective) && goalSameScaleTarget(previous.targetTPS, sizedFor) {
			streak = previous.ineffectiveStreak
		}
		state.groupScaleUps[name] = goalGroupScaleUp{
			at: at, targetTPS: sizedFor, before: before[name], after: after, attemptedBefore: update.GroupAttempted[name],
			ineffectiveStreak: streak,
		}
	}
}

// noteGoalIneffectiveScaleStreak ends a group's run of ineffective
// scale-ups once it has stayed on target for as long as its current hold:
// whatever limited it has passed, so a later shortfall is answered at the
// base hold again. A scale-up that put the group on target is never judged
// (only a group still short is), which is why the streak ends here and not
// only on an effective verdict. One window on target is not enough, and
// never lifts a hold that is running: a group that dips and recovers
// whatever its VUsers would have its streak ended every cycle and grow
// without limit.
func noteGoalIneffectiveScaleStreak(state *goalControllerState, group string, onTarget bool, now time.Time) {
	if state == nil {
		return
	}
	last, ok := state.groupScaleUps[group]
	if !ok || (last.ineffectiveStreak == 0 && !last.ineffective) {
		return
	}
	switch {
	case !onTarget:
		if last.onTargetSince.IsZero() {
			return
		}
		last.onTargetSince = time.Time{}
	case last.onTargetSince.IsZero():
		last.onTargetSince = now
	case now.Sub(last.onTargetSince) >= goalIneffectiveScaleHoldFor(last.ineffectiveStreak):
		last.judged, last.ineffective, last.ineffectiveStreak, last.onTargetSince = true, false, 0, time.Time{}
	default:
		return
	}
	state.groupScaleUps[group] = last
}

// goalScaleUpWasIneffective reports whether a group's last scale-up, for the
// target it still has, added VUsers that did not add attempts: its window
// at the new VUsers shows less than a quarter of the gain the added VUsers
// should have brought. The hold lapses after goalIneffectiveScaleHold, doubled
// by each consecutive ineffective scale-up for the target, so a target system
// that recovers is tried again but a group VUsers cannot help stops growing.
func goalScaleUpWasIneffective(state *goalControllerState, group string, targetTPS float64, current int, stats goalGroupWindowStats, now time.Time) bool {
	if state == nil {
		return false
	}
	last, ok := state.groupScaleUps[group]
	if !ok || !goalSameScaleTarget(last.targetTPS, targetTPS) || last.after <= last.before {
		return false
	}
	if last.judged {
		return last.ineffective && now.Sub(last.at) <= goalIneffectiveScaleHoldFor(last.ineffectiveStreak)
	}
	if now.Sub(last.at) > goalIneffectiveScaleHold {
		return false
	}
	// Judge only a window settled at the scaled-up VUsers, once they have
	// had time to start iterating.
	if now.Sub(last.at) < goalScaleUpJudgeDelay || current < last.after || stats.samples < goalMinSizingSamples || stats.vusers < float64(last.after)*(1-goalSettledVUsersTolerance)-1 {
		return false
	}
	perVUser := 0.0
	if last.before > 0 {
		perVUser = last.attemptedBefore / float64(last.before)
	}
	expectedGain := math.Min(perVUser*float64(last.after-last.before), math.Max(0, targetTPS-last.attemptedBefore))
	if !(expectedGain > 0) {
		return false
	}
	// The verdict is kept: a later window must not re-open a scale-up the
	// hold is for, and an effective one ends the streak.
	last.judged = true
	last.ineffective = stats.attempted-last.attemptedBefore < goalScaleUpMinGain*expectedGain
	if last.ineffective {
		last.ineffectiveStreak++
	} else {
		last.ineffectiveStreak = 0
	}
	state.groupScaleUps[group] = last
	return last.ineffective
}

// fitGoalGroupTargetsToMaxVUsers shares the room under the run's max_vusers
// among the proposed increases in proportion to them. When a zero-VUser group
// with a positive TPS target cannot wake because existing load groups hold all
// of max_vusers, it reclaims minimum slots from donor load groups first.
func fitGoalGroupTargetsToMaxVUsers(test *ManagedTest, targets map[string]int, goalTargets map[string]GoalTargetStatus) map[string]int {
	if len(targets) == 0 || test.GoalConfig == nil || test.GoalConfig.MaxVUsers == nil {
		return targets
	}
	currentTotal, increase := 0, 0
	current := make(map[string]int, len(targets))
	for _, group := range test.Groups {
		if group.Role == GroupRoleObserver || group.RuntimeState == "ended" {
			continue
		}
		vusers := groupCurrentVUsers(group)
		currentTotal += vusers
		if target, ok := targets[group.Name]; ok {
			current[group.Name] = vusers
			increase += target - vusers
		}
	}
	room := *test.GoalConfig.MaxVUsers - currentTotal
	if increase <= room {
		return targets
	}
	var zeroGroups []string
	for name, target := range targets {
		if current[name] == 0 && target > 0 {
			zeroGroups = append(zeroGroups, name)
		}
	}
	sort.Strings(zeroGroups)
	var donorTargets map[string]int
	if len(zeroGroups) > 0 && room < len(zeroGroups) {
		var reclaimed int
		donorTargets, reclaimed = reclaimDonorVUsersForZeroGroups(test, targets, goalTargets, len(zeroGroups)-room)
		room += reclaimed
	}
	if room <= 0 {
		return nil
	}
	fitted := make(map[string]int, len(targets))
	given := 0
	// Ensure zero-VUser targeted groups receive at least 1 slot before sharing
	// remaining room proportionally across all increases.
	for _, name := range zeroGroups {
		if given >= room {
			break
		}
		fitted[name] = 1
		given++
	}
	remRoom := room - given
	if remRoom > 0 {
		names := make([]string, 0, len(targets))
		remIncrease := 0
		for name, target := range targets {
			if _, isDonor := donorTargets[name]; isDonor {
				continue
			}
			base := current[name]
			if existing, ok := fitted[name]; ok {
				base = existing
			}
			if target > base {
				names = append(names, name)
				remIncrease += target - base
			}
		}
		sort.Strings(names)
		if remIncrease > 0 {
			for _, name := range names {
				base := current[name]
				if existing, ok := fitted[name]; ok {
					base = existing
				} else {
					fitted[name] = base
				}
				wantAdd := targets[name] - base
				if wantAdd <= 0 {
					continue
				}
				share := wantAdd * remRoom / remIncrease
				fitted[name] = base + share
				given += share
			}
			for _, name := range names {
				if given >= room {
					break
				}
				if fitted[name] < targets[name] {
					fitted[name]++
					given++
				}
			}
		}
	}
	for name, target := range fitted {
		if target <= current[name] {
			delete(fitted, name)
		}
	}
	for name, target := range donorTargets {
		fitted[name] = target
	}
	if len(fitted) == 0 {
		return nil
	}
	return fitted
}

func reclaimDonorVUsersForZeroGroups(test *ManagedTest, targets map[string]int, goalTargets map[string]GoalTargetStatus, deficit int) (map[string]int, int) {
	if test == nil || deficit <= 0 {
		return nil, 0
	}
	firstPoints := trafficProfileFirstPointTargets(test.TrafficProfile)
	hasTPSProfile := firstPoints != nil
	type donor struct {
		name      string
		current   int
		floor     int
		surplus   int
		reclaimed int
	}
	var zeroDonors, unplannedActiveDonors, plannedActiveDonors []donor
	for _, group := range test.Groups {
		if group.Role == GroupRoleObserver || group.RuntimeState == "ended" {
			continue
		}
		vusers := groupCurrentVUsers(group)
		if vusers <= 0 {
			continue
		}
		status, hasTarget := goalTargets[group.Name]
		if hasTPSProfile && !hasTarget {
			// Unmapped static load groups in TPS traffic-profile runs have no
			// GoalTargets entry; leave them pinned rather than treating TargetTPS == 0
			// as a zeroed donor.
			continue
		}
		targetTPS := status.TargetTPS
		if hasTPSProfile {
			if first, profiled := firstPoints[normalizeEffectiveGroupName(group.Name)]; profiled {
				if _, applied := test.GoalTargets[group.Name]; !applied {
					targetTPS = first
				}
			}
		}
		_, planned := targets[group.Name]
		if !planned && hasTarget && targetTPS <= 0 {
			zeroDonors = append(zeroDonors, donor{name: group.Name, current: vusers, floor: 0, surplus: vusers})
			continue
		}
		if vusers <= 1 || (hasTarget && targetTPS <= 0) {
			continue
		}
		surplus := 0
		if rate := goalRememberedRate(test, test.goalControl, group.Name); rate > 0 {
			need := max(1, goalVUsersForTPS(targetTPS, rate))
			surplus = max(0, vusers-need)
		}
		d := donor{name: group.Name, current: vusers, floor: 1, surplus: surplus}
		if planned {
			plannedActiveDonors = append(plannedActiveDonors, d)
		} else {
			unplannedActiveDonors = append(unplannedActiveDonors, d)
		}
	}
	sort.Slice(zeroDonors, func(i, j int) bool { return zeroDonors[i].name < zeroDonors[j].name })
	reclaimed := 0
	out := make(map[string]int)
	for i := range zeroDonors {
		if reclaimed >= deficit {
			break
		}
		take := min(deficit-reclaimed, zeroDonors[i].current)
		zeroDonors[i].reclaimed = take
		reclaimed += take
		out[zeroDonors[i].name] = zeroDonors[i].current - take
	}
	// Take surplus above active donors' estimated need first, then round-robin
	// 1 VUser at a time from the largest donor with >1 VUser. Unplanned donors
	// go first so an active scaling group only donates its spare head if no
	// unscaled donor has slots above 1.
	reclaimActive := func(donors []donor) {
		for reclaimed < deficit {
			best := -1
			for i := range donors {
				d := &donors[i]
				avail := d.current - d.reclaimed - d.floor
				if avail <= 0 {
					continue
				}
				remSurplus := d.surplus - d.reclaimed
				if best < 0 {
					best = i
					continue
				}
				b := &donors[best]
				bestSurplus := b.surplus - b.reclaimed
				if (remSurplus > 0) != (bestSurplus > 0) {
					if remSurplus > 0 {
						best = i
					}
					continue
				}
				if remSurplus > 0 && remSurplus != bestSurplus {
					if remSurplus > bestSurplus {
						best = i
					}
					continue
				}
				curRem, bestRem := d.current-d.reclaimed, b.current-b.reclaimed
				if curRem != bestRem {
					if curRem > bestRem {
						best = i
					}
					continue
				}
				if d.name < b.name {
					best = i
				}
			}
			if best < 0 {
				break
			}
			donors[best].reclaimed++
			reclaimed++
			out[donors[best].name] = donors[best].current - donors[best].reclaimed
		}
	}
	reclaimActive(unplannedActiveDonors)
	if reclaimed < deficit {
		reclaimActive(plannedActiveDonors)
	}
	return out, reclaimed
}

// applyGoalGroupScalePlan lets a per-group scale-up replace the aggregate
// controller's: it reaches the target in one step, and a group that is
// short only because its target system fails is not scaled at all. A short
// group is scaled up even when the aggregate would scale the run down (an
// over-delivering run total can hide one starved group); otherwise the
// aggregate scale-down stands. The aggregate scale-up that only lifts the
// run to min_vusers is kept.
func applyGoalGroupScalePlan(update *goalControllerUpdate, plan goalGroupScalePlan, currentTotalVUsers int, minVUsers *int) {
	if update == nil {
		return
	}
	if len(plan.targets) > 0 {
		update.ShouldScale = true
		update.GroupTargets = plan.targets
		update.GroupTargetTPS = plan.targetTPS
		update.GroupAttempted = plan.attempted
		update.ScaleDirection = "up"
		update.ScaleReason = "below_target_tps"
		update.TargetTotal = currentTotalVUsers + plan.increase
		if update.Status != nil {
			update.Status.SuggestedTotalVUsers = update.TargetTotal
		}
		return
	}
	belowMinimum := minVUsers != nil && currentTotalVUsers < *minVUsers
	suppress := (plan.holding && !plan.unsized) || (plan.sized && !plan.unsized && !plan.unreported)
	if suppress && !belowMinimum && update.ShouldScale && update.ScaleDirection == "up" {
		update.ShouldScale = false
		update.TargetTotal = currentTotalVUsers
		if update.Status != nil {
			update.Status.SuggestedTotalVUsers = currentTotalVUsers
		}
	}
}
