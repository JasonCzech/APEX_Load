package engine

import (
	"context"
	"math"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jasonczech/apexload/pkg/protocol"
)

// GroupThroughputCap holds a group's attempted business transactions (passed
// and failed) to a target rate by spacing the start of its iterations.
// Counting failures too means a system under test that starts failing is never
// offered more than the target: were only passed transactions counted, each
// failure would read as a shortfall and the cap would admit more iterations to
// make it up.
// Goal-driven and traffic-profile runs set it from the group's current TPS
// target. The goal controller still scales VUsers so there is enough capacity
// to reach the target; the cap stops any surplus from overshooting it. A VUser
// count alone cannot do that: one VUser of a fast script can exceed a small
// per-group target on its own, and a minimum VUser floor can hold a run above
// its goal indefinitely.
//
// Each admitted iteration is given the next start slot. Slots are spaced by
// the group's observed transactions per iteration divided by the target, so
// the rate is held in transaction units whatever the script's shape. Any
// excess the estimate lets through (a first iteration that records more
// transactions than assumed, a branchy script) is measured against the
// group's run counters and pushes later slots back, so the cap converges on
// the target rather than on its estimate. A shortfall while VUsers waited for
// slots (iterations that recorded less than the estimate) is made up at a
// bounded rate; one while no VUser was ready is the VUsers' and is dropped.
type GroupThroughputCap struct {
	mu sync.Mutex
	// attempts reads the transactions (passed and failed) the group's main
	// iterations have recorded; nil reads mainAttempts, which the group's
	// VUsers feed. Init and teardown transactions are left out:
	// the cap admits iterations and cannot space a VUser's init, so counting
	// a login per VUser read as an excess and, divided by the iterations,
	// as a cost per iteration near the VUser count.
	attempts func() int64
	now      func() time.Time

	enabled bool
	tps     float64
	// changed is closed and replaced whenever the target, enablement or pause
	// state changes, so VUsers waiting on an old slot re-admit promptly.
	changed chan struct{}

	nextSlot time.Time
	// The accounting segment began at segmentStart with anchorAttempts
	// counted. expectedBase is what the target allowed before anchor, at the
	// rates then in force; tps × active time since anchor is added to it.
	// "Attempts" here are the counted transactions: passed and failed.
	segmentStart   time.Time
	anchor         time.Time
	anchorAttempts int64
	expectedBase   float64
	pausedAt       time.Time

	// initialCost is the expected transactions per iteration before the
	// group's own iterations have shown it (zero when unknown): a calibrated
	// figure or a static estimate from the script.
	initialCost float64
	// slotCost is the cost per iteration the queued slots were spaced at;
	// when the estimate falls well below it the queue is re-spaced.
	slotCost float64
	// inFlight counts the iterations admitted and not yet ended (see
	// IterationDone), so the transactions still in flight can be told from
	// under-delivery. Admissions while the cap is disabled count too, so
	// enabling it mid-run starts from the true figure.
	inFlight int64
	// ended counts the iterations that ended (see IterationDone), however
	// they ended. The cost per iteration divides the attempts by it, not by
	// the completed iterations: an aborted or interrupted iteration records
	// transactions without completing, and dividing by completions alone
	// inflated the cost of a group whose iterations often failed.
	ended int64
	// The iterations that reported what they recorded (see iterationEnded)
	// keep decaying sums of their count (spanN), transactions (spanTx),
	// durations (spanSeconds) and transactions × duration (spanTxSeconds). A
	// long iteration is more likely to be in flight at any moment than a
	// short one, so when a script's costly iterations are also its long ones
	// the transactions in flight are far more than the in-flight count times
	// the mean cost (see inFlightCostLocked).
	spanN         float64
	spanTx        float64
	spanSeconds   float64
	spanTxSeconds float64
	// lastCostAttempts tracks readAttempts() at the previous ended iteration so
	// IterationDone callers without an explicit count still feed costRing.
	lastCostAttempts int64
	costRing         throughputCapCostRing
	// landedInFlight is the transactions the iterations still in flight have
	// recorded so far (noted by noteTransaction, released as each iteration
	// reports its total): a script recording its transactions through the
	// iteration has part of its in-flight cost landed already.
	landedInFlight atomic.Int64
	// committed holds, in slot order, the credit each queued slot spends by
	// coming due sooner than the target spaces slots (see catchUpRateLocked);
	// committedCredit is their sum.
	committed       []throughputCapCommit
	committedCredit float64
	// mainAttempts counts the transactions VUsers note while their main
	// iterations run; it is what the cap reads when attempts is nil.
	mainAttempts atomic.Int64

	// waiting is the VUsers waiting for a slot at a live target; waitArea
	// sums waiting × time (in VUser-seconds) from waitStart up to waitMark.
	waiting   int64
	waitArea  float64
	waitStart time.Time
	waitMark  time.Time
	// abandonPending is set while a release of the queue is due because a
	// VUser stopped while it waited for a slot (see abandonSlotWait).
	abandonPending bool
	// abandonQuietUntil is until when the queue is not released again
	// (releaseAbandonedSlots).
	abandonQuietUntil time.Time
}

// throughputCapAbandonDelay is how long after a VUser stops waiting the
// queue is released: a scale-down stops many VUsers at once, and they are
// answered with one release, not one each.
const throughputCapAbandonDelay = 25 * time.Millisecond

// throughputCapAbandonQuietMax bounds how long after a release of the
// queue it is not released again.
const throughputCapAbandonQuietMax = 5 * time.Minute

// throughputCapSeedIterations is how many completed iterations the observed
// cost per iteration is blended with the initial cost over. The first ratios
// are noisy (transactions of running iterations are already counted, and one
// early failure can change the ratio a lot), so the seed fades out instead of
// being dropped at the first completion.
const throughputCapSeedIterations = 3

// throughputCapCreditHorizon bounds the credit a group may hold for having
// delivered less than its target, beyond the transactions still in flight
// (an admitted iteration records its transactions only as they finish, so a
// group running at its target always trails the allowance by those; that
// credit is kept whole). Credit beyond it is past under-delivery, and holding
// it would hide a later excess — from a cost per iteration estimated too low —
// from the correction for as long as the credit lasted; see creditBoundLocked.
const throughputCapCreditHorizon = 3 * time.Second

// throughputCapRespaceRatio is how far the cost per iteration must fall below
// the one the queued slots were spaced at before they are re-spaced. A seed
// that over-estimated the script would otherwise leave every waiting VUser
// holding a slot spaced for the wrong cost, far in the future. A seed blended
// out over throughputCapSeedIterations falls by a third of the gap at each
// completion, and the queue keeps the cost it was spaced at until released
// (see reserveLocked), so any seed more than a ninth above the real cost ends
// in a release by the time it has faded; the smaller over-estimates, and
// noise under a tenth of the cost, are made up by the catch-up (see
// catchUpRateLocked) instead of waking every waiting VUser. At 0.75 a seed of
// 5 for a script of 3 was never released.
const throughputCapRespaceRatio = 0.9

// throughputCapMaxSeedSpacing bounds the slot spacing an unconfirmed seed may
// impose. The seed is there to stop a burst of a costly script's first
// iterations; a seed that over-estimates a script must not instead stall the
// group for minutes before its first iteration shows the real cost. The trade:
// below seed/2 TPS a correct seed is cut short too, and the first slots open
// faster than the script's cost allows; the excess correction then holds the
// cold-start overshoot to about one iteration plus the slack as its
// transactions land.
const throughputCapMaxSeedSpacing = 2 * time.Second

// newGroupThroughputCap creates a disabled cap reading the transactions the
// group's main iterations have recorded.
func newGroupThroughputCap(attempts func() int64) *GroupThroughputCap {
	return &GroupThroughputCap{
		attempts: attempts,
		now:      time.Now,
		changed:  make(chan struct{}),
	}
}

// validThroughputCapTPS reports whether tps can be used as a cap target. Zero
// is valid and suspends the group (a traffic profile at zero).
func validThroughputCapTPS(tps float64) bool {
	return tps >= 0 && !math.IsNaN(tps) && !math.IsInf(tps, 0)
}

// Set enables the cap at tps transactions per second, or disables it.
func (c *GroupThroughputCap) Set(tps float64, enabled bool) {
	if c == nil {
		return
	}
	if !validThroughputCapTPS(tps) {
		enabled, tps = false, 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.enabled == enabled && (!enabled || c.tps == tps) {
		return
	}
	now := c.now()
	if c.enabled && enabled && !c.anchor.IsZero() {
		// The segment keeps running across a target change: what the old rate
		// allowed up to now is banked, so an excess carries. A shortfall does
		// not: repaying the old stage's under-delivery at the new rate would
		// push the new stage over its own target (a step down from a stage
		// the VUsers were still climbing to ran several percent high).
		c.bankExpectedLocked(now)
		c.forgiveShortfallLocked(tps)
	} else if enabled && !c.anchor.IsZero() {
		c.resetAccountingLocked(now)
	}
	c.enabled, c.tps = enabled, tps
	if enabled {
		// Every VUser waiting for a slot is woken below and takes a fresh one at
		// the new rate, so the slots handed out at the old rate are released.
		// Keeping them as a backlog queued the woken VUsers behind their own
		// abandoned slots: a traffic profile that moves every few seconds then
		// starved its groups. The next slot stays where it was if it falls
		// within one slot at the new rate, so a change does not release an
		// iteration early either.
		cost := c.costLocked()
		c.slotCost = cost
		limit := now.Add(throughputCapSpacing(cost, tps))
		if c.nextSlot.Before(now) {
			c.nextSlot = now
		} else if c.nextSlot.After(limit) {
			c.nextSlot = limit
		}
		c.clearCommittedLocked()
	}
	c.signalLocked()
}

// SetInitialCost sets the expected transactions per iteration used before the
// group's own iterations have shown it, so a script that records several
// transactions per iteration does not start at a multiple of its target. A
// cost that is not positive and finite clears it.
func (c *GroupThroughputCap) SetInitialCost(cost float64) {
	if c == nil {
		return
	}
	if !(cost > 0) || math.IsInf(cost, 0) {
		cost = 0
	} else {
		cost = math.Min(math.Max(cost, 0.05), 10000)
	}
	c.mu.Lock()
	c.initialCost = cost
	c.mu.Unlock()
}

// Target returns the cap's rate and whether it is enabled.
func (c *GroupThroughputCap) Target() (float64, bool) {
	if c == nil {
		return 0, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.tps, c.enabled
}

// SetPaused stops paused time from earning credit: on resume the accounting
// segment moves forward by the paused span and the waiting VUsers take fresh
// slots from the resume, spaced exactly as before the pause.
func (c *GroupThroughputCap) SetPaused(paused bool) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	if paused {
		if c.pausedAt.IsZero() {
			c.pausedAt = now
			// Wake VUsers holding a slot so none starts an iteration while paused.
			c.signalLocked()
		}
		return
	}
	if c.pausedAt.IsZero() {
		return
	}
	span := now.Sub(c.pausedAt)
	c.pausedAt = time.Time{}
	if span > 0 && !c.anchor.IsZero() {
		c.anchor = c.anchor.Add(span)
		c.segmentStart = c.segmentStart.Add(span)
	}
	// The VUsers that waited out the pause re-admit at once, in turn, from
	// now; their pre-pause slots are released as on a target change.
	c.nextSlot = now
	c.clearCommittedLocked()
	c.signalLocked()
}

// Admit waits for the next start slot. It returns false when ctx ends first.
// A disabled cap admits at once.
func (c *GroupThroughputCap) Admit(ctx context.Context) bool {
	if c == nil {
		return true
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return false
	}
	for {
		c.mu.Lock()
		if !c.enabled {
			if ctx.Err() != nil {
				c.mu.Unlock()
				return false
			}
			c.inFlight++
			c.mu.Unlock()
			return true
		}
		changed := c.changed
		if c.tps <= 0 || !c.pausedAt.IsZero() {
			// Suspended (zero target) or paused: wait for a change.
			c.mu.Unlock()
			select {
			case <-ctx.Done():
				return false
			case <-changed:
				continue
			}
		}
		if ctx.Err() != nil {
			c.mu.Unlock()
			return false
		}
		now := c.now()
		slot, ok := c.reserveLocked(now)
		if !ok {
			c.mu.Unlock()
			continue
		}
		wait := slot.Sub(now)
		if wait <= 0 {
			c.mu.Unlock()
			if ctx.Err() != nil {
				return false
			}
			c.countAdmitted()
			return true
		}
		// Only a wait for a slot at a live target counts as waiting on the
		// cap: a VUser held by a pause or a zero target (above) is not one more
		// VUsers could put to work.
		c.beginSlotWaitLocked(now)
		c.mu.Unlock()
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			c.abandonSlotWait()
			return false
		case <-changed:
			// The target or pause state changed while waiting. Slots handed out
			// under the old state were released; take a fresh one under the new.
			timer.Stop()
			c.endSlotWait()
			continue
		case <-timer.C:
			c.mu.Lock()
			now = c.now()
			c.endSlotWaitLocked(now)
			retry := c.slotRefusedLocked(now)
			c.mu.Unlock()
			if ctx.Err() != nil {
				return false
			}
			if retry {
				continue
			}
			c.countAdmitted()
			return true
		}
	}
}

// reserveLocked hands the caller the next start slot at the current rate and
// cost. It reports false, having released the queue, when the cost per
// iteration fell well below the one the queue was spaced at; the caller (and
// every waiting VUser, woken by the release) then reserves again.
func (c *GroupThroughputCap) reserveLocked(now time.Time) (time.Time, bool) {
	if c.anchor.IsZero() {
		// Account from the first admission, not from when the target was
		// set: startup time before any VUser runs must not earn credit.
		c.resetAccountingLocked(now)
	}
	c.forgiveIdleLocked(now)
	c.correctLocked(now)
	cost := c.costLocked()
	queued := c.nextSlot.After(now)
	if c.slotCost > 0 && cost < c.slotCost*throughputCapRespaceRatio && queued {
		// The queue was spaced for a costlier iteration than the group
		// turned out to run: release it, as a target change does, so the
		// waiting VUsers take slots at the cost now known.
		limit := now.Add(throughputCapSpacing(cost, c.tps))
		if c.nextSlot.After(limit) {
			c.nextSlot = limit
		}
		c.slotCost = cost
		c.clearCommittedLocked()
		c.signalLocked()
		return time.Time{}, false
	}
	// slotCost stays the cost the queue was built at while one is queued: a
	// cost that falls a little with each completion (an over-estimated seed
	// fading out over the first iterations) must still add up to a release.
	// Recording every small fall instead kept each step under the release
	// ratio, and the queue kept the seed's spacing for as long as it lasted.
	if cost > c.slotCost || !queued {
		c.slotCost = cost
	}
	slot := c.nextSlot
	if slot.Before(now) {
		slot = now
	}
	spacing := throughputCapSpacing(cost, c.tps+c.catchUpRateLocked(now))
	if spent := cost - c.tps*spacing.Seconds(); spent > 0 {
		c.committed = append(c.committed, throughputCapCommit{at: slot, credit: spent})
		c.committedCredit += spent
	}
	c.nextSlot = slot.Add(spacing)
	return slot, true
}

// forgiveIdleLocked drops the allowance earned while no VUser was ready to
// take a slot: from the moment the next slot came due with no VUser waiting
// for it to now, when one arrives. The group's VUsers, not the cap, held its
// rate then, so that time is no shortfall for the cap to make up, and the
// credit would otherwise be spent as a burst once the controller added
// VUsers. Credit for the transactions in flight is kept.
func (c *GroupThroughputCap) forgiveIdleLocked(now time.Time) {
	if c.anchor.IsZero() || c.tps <= 0 || c.nextSlot.IsZero() || !c.nextSlot.Before(now) {
		return
	}
	from := c.nextSlot
	if from.Before(c.anchor) {
		from = c.anchor
	}
	if !from.Before(now) {
		return
	}
	credit := c.expectedLocked(now) - float64(c.readAttempts()-c.anchorAttempts) - c.pendingLocked()
	if forgive := math.Min(c.tps*now.Sub(from).Seconds(), credit); forgive > 0 {
		c.expectedBase -= forgive
	}
}

// throughputCapCatchUpSpan is the time over which the cap spends credit the
// group earned while its VUsers waited for slots: slots are spaced for the
// target plus the credit beyond the slack spread over this span.
const throughputCapCatchUpSpan = 5 * time.Second

// throughputCapCatchUpShare bounds the catch-up rate to this share of the
// target: attempted TPS must never burst well past the target, so a
// catch-up runs at most a fifth above it.
const throughputCapCatchUpShare = 0.2

// throughputCapCatchUpRepay bounds the credit a group may hold to what the
// catch-up repays in this long (or the credit horizon, if larger), so a
// catch-up at the bounded rate never lasts longer.
const throughputCapCatchUpRepay = 10 * time.Second

// catchUpRateLocked is the rate, beyond the target, at which slots spend the
// group's credit. With idle time forgiven (forgiveIdleLocked), credit beyond
// the transactions in flight comes from iterations that recorded less than
// the cost per iteration while VUsers waited on the cap. Without spending
// it, the cap held a script whose costly iterations are rare under its
// target: each costly iteration that landed early pushed the slots back,
// while the cheap stretches before it were never made up, and such a script
// delivered about 60% of a 10 TPS target over 20 minutes. Spent over a few
// seconds, a cheap stretch and the costly iteration that follows it average
// out. The rate is bounded by throughputCapCatchUpShare of the target, and
// the credit by limitCreditLocked. Those bounds trade accuracy for smoothness
// on such a script: it still falls short of its target by 9-18% at 10 TPS
// (within 3% at 200 TPS, where more iterations average out within the
// bounded credit).
func (c *GroupThroughputCap) catchUpRateLocked(now time.Time) float64 {
	if c.anchor.IsZero() || c.tps <= 0 {
		return 0
	}
	// Slots already queued closer together than the target are spending
	// credit that has not landed yet: without counting them, every VUser of a
	// deep queue was given the same faster spacing and the queue spent the
	// same credit many times over, running above the bounded rate.
	c.settleCommittedLocked(now)
	credit := c.expectedLocked(now) - float64(c.readAttempts()-c.anchorAttempts) - c.pendingLocked() - c.slackLocked() - c.committedCredit
	if credit <= 0 {
		return 0
	}
	return math.Min(credit/throughputCapCatchUpSpan.Seconds(), c.tps*throughputCapCatchUpShare)
}

// throughputCapCommit is the credit a queued slot spends by coming due
// sooner than the target spaces slots.
type throughputCapCommit struct {
	at     time.Time
	credit float64
}

// settleCommittedLocked drops the commitments of slots that have come due:
// from then on the iterations they started are in flight, and their
// transactions count through pendingLocked and the recorded attempts.
func (c *GroupThroughputCap) settleCommittedLocked(now time.Time) {
	due := 0
	for due < len(c.committed) && !c.committed[due].at.After(now) {
		c.committedCredit -= c.committed[due].credit
		due++
	}
	if due > 0 {
		c.committed = append(c.committed[:0], c.committed[due:]...)
	}
	if len(c.committed) == 0 {
		c.committedCredit = 0
	}
}

// clearCommittedLocked forgets the commitments of a released queue: its
// VUsers take fresh slots.
func (c *GroupThroughputCap) clearCommittedLocked() {
	c.committed = c.committed[:0]
	c.committedCredit = 0
}

// slotRefusedLocked reports whether a slot that came due must not start an
// iteration. The run may have paused (or the group been suspended) as the slot
// came due — select picks between ready cases at random — and a slot reserved
// before the group's cost per iteration was known (or before a burst of
// transactions landed) may now be early. In any of these cases the VUser
// queues again instead of starting the iteration.
func (c *GroupThroughputCap) slotRefusedLocked(now time.Time) bool {
	return c.enabled && (c.tps <= 0 || !c.pausedAt.IsZero() || c.excessLocked(now) > 0)
}

// maxThroughputCapSpacing bounds one slot's spacing so a vanishing target
// cannot overflow the duration conversion; such a target is a suspension in
// all but name.
const maxThroughputCapSpacing = time.Hour

func throughputCapSpacing(attempts, tps float64) time.Duration {
	if tps <= 0 || attempts <= 0 {
		return 0
	}
	seconds := attempts / tps
	if math.IsNaN(seconds) || seconds >= maxThroughputCapSpacing.Seconds() {
		return maxThroughputCapSpacing
	}
	return time.Duration(seconds * float64(time.Second))
}

// resetAccountingLocked starts a new accounting segment at now. The
// iterations in flight were admitted before it and record their transactions
// in it, so the segment starts with their expected transactions allowed:
// without that they landed as an excess after every one-minute restart, and a
// group that had just stepped its target down stalled until the excess was
// earned back.
func (c *GroupThroughputCap) resetAccountingLocked(now time.Time) {
	c.segmentStart = now
	c.anchor = now
	c.anchorAttempts = c.readAttempts()
	if c.ended == 0 && c.inFlight == 0 {
		c.lastCostAttempts = c.anchorAttempts
	}
	c.expectedBase = c.pendingLocked()
}

// pendingLocked is the transactions the iterations in flight are expected to
// record yet: their expected total less what they have recorded.
func (c *GroupThroughputCap) pendingLocked() float64 {
	return math.Max(0, c.inFlightLocked()*c.inFlightCostLocked()-float64(c.landedInFlight.Load()))
}

// noteTransaction records a transaction an iteration in flight recorded; the
// iteration's report at its end releases it (see iterationEnded).
func (c *GroupThroughputCap) noteTransaction() {
	if c != nil {
		c.mainAttempts.Add(1)
		c.landedInFlight.Add(1)
	}
}

// releaseLanded releases transactions noted after a VUser's last iteration
// ended (callbacks finishing as it stops), which no iteration will report.
func (c *GroupThroughputCap) releaseLanded(transactions int64) {
	if c != nil && transactions > 0 {
		c.landedInFlight.Add(-transactions)
	}
}

// IterationAttempts is the transactions, passed and failed, the group's
// VUsers recorded while running their main iterations (see
// VUser.noteIterationTransaction).
func (c *GroupThroughputCap) IterationAttempts() int64 {
	if c == nil {
		return 0
	}
	return c.mainAttempts.Load()
}

// bankExpectedLocked adds what the current rate allowed since anchor to the
// segment's expected total and moves anchor to now (to the pause, while
// paused: paused time allows nothing, and SetPaused moves anchor past it).
func (c *GroupThroughputCap) bankExpectedLocked(now time.Time) {
	end := now
	if !c.pausedAt.IsZero() {
		end = c.pausedAt
	}
	if elapsed := end.Sub(c.anchor); elapsed > 0 && c.tps > 0 {
		c.expectedBase += c.tps * elapsed.Seconds()
	}
	if end.After(c.anchor) {
		c.anchor = end
	}
}

// correctLocked pushes the next slot back when the group has recorded more
// attempts than the target allows since the accounting segment began. An
// admitted iteration records its transactions in a burst while the allowance
// grows smoothly; when the next slot comes due the earlier iterations have
// landed exactly on it, so slack of one iteration (and a tenth of a second's
// worth, for timing noise at high rates) keeps the correction to real excess.
// That bounds the overshoot of slots handed out before the first iteration
// showed the script's cost to about one iteration. Transactions still in
// flight are not counted yet, so they can only make the correction late,
// never early.
func (c *GroupThroughputCap) correctLocked(now time.Time) {
	if c.anchor.IsZero() || c.tps <= 0 {
		return
	}
	c.limitCreditLocked(now)
	if excess := c.excessLocked(now); excess > 0 {
		earliest := now.Add(throughputCapSpacing(excess, c.tps))
		if c.nextSlot.Before(earliest) {
			c.nextSlot = earliest
		}
	}
	// Restart the segment every minute so an early burst is not held against
	// the rest of a long run. Credit for under-delivery carries over (it is
	// bounded by limitCreditLocked, just above): a script whose costly
	// iterations are rare owes its cheap stretches to the costly iteration
	// that follows, and dropping that credit every minute lost a fifth of its
	// target.
	if now.Sub(c.segmentStart) > time.Minute {
		lead := c.expectedLocked(now) - float64(c.readAttempts()-c.anchorAttempts)
		c.resetAccountingLocked(now)
		c.expectedBase = math.Max(c.expectedBase+math.Min(0, math.Max(lead, -c.slackLocked())), lead)
	}
}

// creditBoundLocked is the credit, beyond the transactions in flight, a group
// may hold: throughputCapCreditHorizon at its target, or what the bounded
// catch-up repays in throughputCapCatchUpRepay if that is more. A larger
// bound would let a script whose iterations vary widely average out over
// more of them, but its credit would then be spent as a long run above the
// target.
func (c *GroupThroughputCap) creditBoundLocked() float64 {
	return c.tps * math.Max(throughputCapCreditHorizon.Seconds(), throughputCapCatchUpShare*throughputCapCatchUpRepay.Seconds())
}

// limitCreditLocked forgives under-delivery beyond throughputCapCreditHorizon
// at the current rate: the allowance is lowered so it leads the recorded
// attempts by at most that much. An excess is never forgiven.
func (c *GroupThroughputCap) limitCreditLocked(now time.Time) {
	if c.anchor.IsZero() || c.tps <= 0 {
		return
	}
	actual := float64(c.readAttempts() - c.anchorAttempts)
	expected := c.expectedLocked(now)
	ceiling := actual + c.costLocked() + c.pendingLocked() + c.creditBoundLocked()
	if expected > ceiling {
		c.expectedBase -= expected - ceiling
	}
}

// forgiveShortfallLocked lowers the allowance so it leads what the group
// has attempted (with the iterations in flight) by at most half a second at
// the new rate, leaving any excess in place. The half second is the lead a
// group running on target normally has, since iterations land in bursts
// while the allowance grows smoothly; dropping it too dipped the new stage.
func (c *GroupThroughputCap) forgiveShortfallLocked(tps float64) {
	ceiling := float64(c.readAttempts()-c.anchorAttempts) + c.pendingLocked() + throughputCapTargetChangeCredit.Seconds()*tps
	if c.expectedBase > ceiling {
		c.expectedBase = ceiling
	}
}

// throughputCapTargetChangeCredit is the credit a target change keeps.
const throughputCapTargetChangeCredit = 500 * time.Millisecond

// expectedLocked is the attempts the target allowed in the accounting
// segment up to now.
func (c *GroupThroughputCap) expectedLocked(now time.Time) float64 {
	elapsed := now.Sub(c.anchor)
	if elapsed < 0 || c.tps <= 0 {
		elapsed = 0
	}
	return c.expectedBase + c.tps*elapsed.Seconds()
}

// excessLocked is how many attempts the group is ahead of its target in the
// current accounting segment, beyond the slack described at correctLocked.
func (c *GroupThroughputCap) excessLocked(now time.Time) float64 {
	if c.anchor.IsZero() || c.tps <= 0 {
		return 0
	}
	actual := float64(c.readAttempts() - c.anchorAttempts)
	expected := c.expectedLocked(now)
	return actual - expected - c.slackLocked()
}

// slackLocked is the attempts the group may run ahead of its target before
// the excess correction acts; see correctLocked.
func (c *GroupThroughputCap) slackLocked() float64 {
	return math.Max(math.Max(1, c.costLocked()), c.tps/10)
}

// costLocked is the expected transaction attempts per iteration. Until the
// group has recorded an iteration's transactions it is the initial cost
// bounded by throughputCapMaxSeedSpacing (or one with no initial cost), never
// below one. After that it is the group's observed ratio of main-iteration
// attempts to ended iterations, blended with the bounded initial cost over
// the first throughputCapSeedIterations iterations, so a seed that is wrong
// either way gives way within a few completions (an over-estimate re-spaces
// the queue as it falls; see reserveLocked). Transactions of iterations still
// running are already counted, so the observed ratio leans high, which errs
// toward under-delivery that the catch-up makes up. A seed that under-estimates the script
// (cut short by throughputCapMaxSeedSpacing, or a loop the estimate counts
// once) errs toward overshoot until the observed ratio takes over; the excess
// correction holds that to about one iteration plus the slack.
func (c *GroupThroughputCap) costLocked() float64 {
	iterations := c.ended
	attempts := c.readAttempts()
	seed := c.initialCost
	if seed > 0 && c.tps > 0 {
		seed = math.Min(seed, math.Max(1, c.tps*throughputCapMaxSeedSpacing.Seconds()))
	}
	if iterations < 1 || attempts <= 0 {
		return math.Max(seed, 1)
	}
	observed := float64(attempts) / float64(iterations)
	if recentCost, ok := c.costRing.cost(); ok {
		observed = recentCost
	}
	cost := math.Min(math.Max(observed, 0.05), 10000)
	if seed > 0 && iterations < throughputCapSeedIterations {
		weight := float64(iterations) / throughputCapSeedIterations
		cost = weight*cost + (1-weight)*seed
	}
	return cost
}

// countAdmitted records an admitted iteration.
func (c *GroupThroughputCap) countAdmitted() {
	c.mu.Lock()
	c.inFlight++
	c.mu.Unlock()
}

// IterationDone records that an iteration Admit admitted has ended, however
// it ended (completed, skipped, failed or stopped). Every true Admit must be
// matched by one call (or by one iterationEnded).
func (c *GroupThroughputCap) IterationDone() {
	c.iterationEnded(-1, 0)
}

// iterationSkipped releases an admitted in-flight slot that did not run any
// script actions (such as a bounded live-table wait skip) without distorting
// transaction-cost or iteration-duration estimators.
func (c *GroupThroughputCap) iterationSkipped() {
	if c == nil {
		return
	}
	c.mu.Lock()
	if c.inFlight > 0 {
		c.inFlight--
	}
	c.mu.Unlock()
}

// throughputCapSpanDecay is how much of the earlier iterations' weight each
// reported iteration keeps in the cap's in-flight cost, so it follows a
// script whose iterations slow down or change shape within a few thousand
// iterations.
const throughputCapSpanDecay = 0.999

const (
	throughputCapCostFineBuckets   = 32
	throughputCapCostFineSize      = 32
	throughputCapCostCoarseBuckets = 64
	throughputCapCostCoarseSize    = 1024
	throughputCapCostMinSamples    = 96
	throughputCapCostShiftSamples  = 512
	throughputCapCostRelSETarget   = 0.01
	throughputCapCostShiftRelSE    = 0.025
	throughputCapCostMaxDiff       = 1_000_000
)

type throughputCapCostBucket struct {
	attempts int64
	iters    int64
	diffSq2  int64
}

// throughputCapCostRing keeps up to ~66k unweighted iteration attempt counts in
// two fixed tiers (32×32 fine, 64×1024 coarse) with successive-difference
// variance so cost adapts quickly on step changes without adding sampling
// noise on high-variance branchy scripts.
type throughputCapCostRing struct {
	fine         [throughputCapCostFineBuckets]throughputCapCostBucket
	fineHead     int
	coarse       [throughputCapCostCoarseBuckets]throughputCapCostBucket
	coarseHead   int
	prevSample   int64
	hasPrev      bool
	totalAtt     int64
	totalIters   int64
	totalDiffSq2 int64
}

func (r *throughputCapCostRing) record(sample int64) {
	if sample < 0 {
		sample = 0
	}
	var sq int64
	if r.hasPrev {
		diff := sample - r.prevSample
		if diff > throughputCapCostMaxDiff {
			diff = throughputCapCostMaxDiff
		} else if diff < -throughputCapCostMaxDiff {
			diff = -throughputCapCostMaxDiff
		}
		sq = diff * diff
	}
	r.prevSample = sample
	r.hasPrev = true

	fb := &r.fine[r.fineHead]
	if fb.iters >= throughputCapCostFineSize {
		r.fineHead = (r.fineHead + 1) % throughputCapCostFineBuckets
		evicted := r.fine[r.fineHead]
		if evicted.iters > 0 {
			cb := &r.coarse[r.coarseHead]
			if cb.iters >= throughputCapCostCoarseSize {
				r.coarseHead = (r.coarseHead + 1) % throughputCapCostCoarseBuckets
				old := r.coarse[r.coarseHead]
				r.totalAtt -= old.attempts
				r.totalIters -= old.iters
				r.totalDiffSq2 -= old.diffSq2
				r.coarse[r.coarseHead] = throughputCapCostBucket{}
				cb = &r.coarse[r.coarseHead]
			}
			cb.attempts += evicted.attempts
			cb.iters += evicted.iters
			cb.diffSq2 += evicted.diffSq2
			r.fine[r.fineHead] = throughputCapCostBucket{}
		}
		fb = &r.fine[r.fineHead]
	}
	fb.attempts += sample
	fb.iters++
	fb.diffSq2 += sq
	r.totalAtt += sample
	r.totalIters++
	r.totalDiffSq2 += sq
}

func (r *throughputCapCostRing) cost() (float64, bool) {
	if r.totalIters <= 0 {
		return 0, false
	}
	if r.totalAtt <= 0 {
		if r.totalIters >= throughputCapCostMinSamples {
			return 0, true
		}
		return 0, false
	}
	allMean := float64(r.totalAtt) / float64(r.totalIters)
	allVar := 0.0
	if r.totalIters > 1 {
		allVar = 0.5 * float64(r.totalDiffSq2) / float64(r.totalIters-1)
	}
	tol := throughputCapCostRelSETarget * math.Max(allMean, 0.05)
	needed := int64(throughputCapCostMinSamples)
	if denom := tol * tol; denom > 0 && allVar > 0 {
		if v := int64(math.Ceil(allVar / denom)); v > needed {
			needed = v
		}
	}

	visit := func(fn func(throughputCapCostBucket) bool) {
		for k := range throughputCapCostFineBuckets {
			b := r.fine[(r.fineHead-k+throughputCapCostFineBuckets)%throughputCapCostFineBuckets]
			if b.iters > 0 && !fn(b) {
				return
			}
		}
		for k := range throughputCapCostCoarseBuckets {
			b := r.coarse[(r.coarseHead-k+throughputCapCostCoarseBuckets)%throughputCapCostCoarseBuckets]
			if b.iters > 0 && !fn(b) {
				return
			}
		}
	}

	if r.totalIters > throughputCapCostShiftSamples && r.totalIters > 1 && allVar > 0 {
		var rAtt, rIt, rDiffSq2 int64
		var shiftedCost float64
		shifted := false
		visit(func(b throughputCapCostBucket) bool {
			rAtt += b.attempts
			rIt += b.iters
			rDiffSq2 += b.diffSq2
			if rIt >= throughputCapCostShiftSamples && rIt < r.totalIters && rIt > 1 {
				rMean := float64(rAtt) / float64(rIt)
				rVar := 0.5 * float64(rDiffSq2) / float64(rIt-1)
				rTol := throughputCapCostShiftRelSE * math.Max(rMean, 0.05)
				if rVar <= rTol*rTol*float64(rIt) {
					se := math.Sqrt(math.Max(rVar, allVar)/float64(rIt) + allVar/float64(r.totalIters))
					if math.Abs(rMean-allMean) > 6.0*se {
						shiftedCost = rMean
						shifted = true
						return false
					}
				}
			}
			return true
		})
		if shifted {
			return shiftedCost, true
		}
	}
	if needed >= r.totalIters {
		return allMean, true
	}

	var att, it float64
	need := float64(needed)
	visit(func(b throughputCapCostBucket) bool {
		if it+float64(b.iters) >= need {
			rem := need - it
			att += float64(b.attempts) * (rem / float64(b.iters))
			it += rem
			return false
		}
		att += float64(b.attempts)
		it += float64(b.iters)
		return true
	})
	if it > 0 {
		return att / it, true
	}
	return allMean, true
}

// iterationEnded is IterationDone for an iteration that reports the
// transactions it recorded (negative when unknown) and how long it ran.
func (c *GroupThroughputCap) iterationEnded(transactions int64, d time.Duration) {
	if c == nil {
		return
	}
	c.mu.Lock()
	if c.inFlight > 0 {
		c.inFlight--
	}
	c.ended++
	totalAttempts := c.readAttempts()
	deltaAttempts := totalAttempts - c.lastCostAttempts
	if deltaAttempts < 0 {
		deltaAttempts = 0
	}
	c.lastCostAttempts = totalAttempts
	sample := transactions
	if sample < 0 {
		sample = deltaAttempts
	}
	c.costRing.record(sample)
	if transactions > 0 {
		c.landedInFlight.Add(-transactions)
	}
	if transactions >= 0 && d > 0 {
		seconds := d.Seconds()
		c.spanN = c.spanN*throughputCapSpanDecay + 1
		c.spanTx = c.spanTx*throughputCapSpanDecay + float64(transactions)
		c.spanSeconds = c.spanSeconds*throughputCapSpanDecay + seconds
		c.spanTxSeconds = c.spanTxSeconds*throughputCapSpanDecay + float64(transactions)*seconds
	}
	c.mu.Unlock()
}

// inFlightCostLocked is the transactions an iteration in flight is expected
// to record. An iteration in flight is caught at a random moment of it, so
// iterations weigh by their duration: when costly iterations run longer
// than cheap ones (one in ten recording 50 transactions over 5 s, the rest
// one in 0.5 s), half of those in flight are costly although the mean cost is
// under six, and the credit for in-flight work taken at the mean was
// forgiven as stale under-delivery. The duration-weighted figure, scaled
// against the reported mean to the group's observed cost, holds the
// difference. Without reports it is the cost per iteration.
func (c *GroupThroughputCap) inFlightCostLocked() float64 {
	cost := c.costLocked()
	if c.spanN <= 0 || c.spanTx <= 0 || c.spanSeconds <= 0 {
		return cost
	}
	weighted := c.spanTxSeconds / c.spanSeconds
	mean := c.spanTx / c.spanN
	return cost * math.Min(math.Max(weighted/mean, 0.01), 100)
}

// beginSlotWaitLocked records a VUser starting to wait for a slot.
func (c *GroupThroughputCap) beginSlotWaitLocked(now time.Time) {
	c.accrueWaitLocked(now)
	c.waiting++
}

// endSlotWait records a VUser that stopped waiting for a slot.
func (c *GroupThroughputCap) endSlotWait() {
	c.mu.Lock()
	c.endSlotWaitLocked(c.now())
	c.mu.Unlock()
}

// abandonSlotWait records a VUser that stopped (a scale-down, the run's end)
// while it waited for a slot. Its slot is never used, and the VUsers still
// waiting hold slots spread through a queue that was as deep as the VUsers
// that left it: a group trimmed from 116 VUsers to 10 delivered a tenth of
// its target until that queue ran out. The queue is released instead, as a
// target change releases it, and the VUsers that remain take the next slots.
func (c *GroupThroughputCap) abandonSlotWait() {
	c.mu.Lock()
	c.endSlotWaitLocked(c.now())
	if c.waiting > 0 && !c.abandonPending {
		c.abandonPending = true
		time.AfterFunc(throughputCapAbandonDelay, c.releaseAbandonedSlots)
	}
	c.mu.Unlock()
}

func (c *GroupThroughputCap) releaseAbandonedSlots() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.abandonPending = false
	if !c.enabled || c.tps <= 0 || !c.pausedAt.IsZero() || c.waiting == 0 {
		return
	}
	now := c.now()
	if now.Before(c.abandonQuietUntil) {
		// The queue was released for an earlier stop and the VUsers that
		// remained are still working through the slots they took then.
		// Releasing it again sends the VUser at its head back a slot, so
		// VUsers stopping one after another (a ramp-down) would keep it
		// from ever being admitted. The slots these stops leave are taken
		// up by one release when that time has passed: a scale-down that
		// lands in it must not leave its queue standing.
		c.abandonPending = true
		time.AfterFunc(c.abandonQuietUntil.Sub(now), c.releaseAbandonedSlots)
		return
	}
	cost := c.costLocked()
	spacing := throughputCapSpacing(cost, c.tps)
	limit := now.Add(spacing)
	if !c.nextSlot.After(limit) {
		// The queue is no deeper than one slot: nothing to release.
		return
	}
	c.nextSlot = limit
	c.slotCost = cost
	quiet := throughputCapAbandonQuietMax
	if spacing > 0 && spacing < quiet/time.Duration(c.waiting+1) {
		quiet = time.Duration(c.waiting+1) * spacing
	}
	c.abandonQuietUntil = now.Add(quiet)
	c.clearCommittedLocked()
	c.signalLocked()
}

func (c *GroupThroughputCap) endSlotWaitLocked(now time.Time) {
	c.accrueWaitLocked(now)
	if c.waiting > 0 {
		c.waiting--
	}
}

func (c *GroupThroughputCap) accrueWaitLocked(now time.Time) {
	if c.waitStart.IsZero() {
		c.waitStart = now
	}
	if !c.waitMark.IsZero() && now.After(c.waitMark) {
		c.waitArea += float64(c.waiting) * now.Sub(c.waitMark).Seconds()
	}
	if c.waitMark.IsZero() || now.After(c.waitMark) {
		c.waitMark = now
	}
}

// slotWaitReading returns the VUser-seconds spent waiting for a slot so far,
// so a reader holding an earlier reading can take the mean number of VUsers
// waiting between the two.
func (c *GroupThroughputCap) slotWaitReading() throughputCapWaitReading {
	if c == nil {
		return throughputCapWaitReading{}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.accrueWaitLocked(c.now())
	return throughputCapWaitReading{vuserSeconds: c.waitArea, since: c.waitStart, at: c.waitMark, enabled: c.enabled}
}

// EndedIterations is the iterations the cap admitted (or let through while
// disabled) that have ended, however they ended.
func (c *GroupThroughputCap) EndedIterations() int64 {
	if c == nil {
		return 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.ended
}

// inFlightLocked is the iterations admitted and not yet ended.
func (c *GroupThroughputCap) inFlightLocked() float64 {
	return float64(c.inFlight)
}

func (c *GroupThroughputCap) readAttempts() int64 {
	if c.attempts == nil {
		return c.mainAttempts.Load()
	}
	return c.attempts()
}

func (c *GroupThroughputCap) signalLocked() {
	close(c.changed)
	c.changed = make(chan struct{})
}

// capIterationTally counts the transactions a VUser (and its parallel
// branches) records while its main iterations run.
type capIterationTally struct {
	// active is true from the VUser's first iteration until its teardown.
	active       atomic.Bool
	transactions atomic.Int64
}

// take returns and clears the transactions counted since the last take.
func (t *capIterationTally) take() int64 {
	if t == nil {
		return 0
	}
	return t.transactions.Swap(0)
}

// noteIterationTransaction counts a transaction the VUser recorded while its
// main iterations run, for the group's throughput cap. The cap goes by when
// a transaction was recorded, not by its result phase: a callback ("async
// <branch>", "WebSocket callback") or an init re-run inside an iteration
// carries its own phase but is load the iterations sent, and leaving it out
// let a script whose callbacks record transactions overshoot uncorrected.
// Only the init before the first iteration and the teardown after the last
// are left out (the tally is inactive then).
func (vu *VUser) noteIterationTransaction(r *protocol.Result) {
	if r == nil || vu.capTally == nil || !vu.capTally.active.Load() {
		return
	}
	vu.capTally.transactions.Add(1)
	vu.ThroughputCap.noteTransaction()
}

// erroredBusinessTransaction marks an action error whose protocol result, a
// business transaction, was discarded with it (a transport failure). The
// iteration loop records it as one failed transaction, so the attempt still
// counts toward the group's attempted transactions and its throughput cap.
type erroredBusinessTransaction struct{ err error }

func (e *erroredBusinessTransaction) Error() string { return e.err.Error() }
func (e *erroredBusinessTransaction) Unwrap() error { return e.err }
