package api

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

// executionLeaseName is the well-known scheduler-lease key used to elect the
// single controller replica that is allowed to mutate live test-execution
// state. It rides on the same scheduler_leases table that already backs the
// scenario scheduler, so it works identically on SQLite and PostgreSQL.
const executionLeaseName = storage.ExecutionLeaseName

const (
	defaultExecutionLeaseTTL   = 30 * time.Second
	defaultExecutionLeaseRenew = 10 * time.Second
	// executionLeaseRenewRetryMax bounds the delay before a leader retries a
	// renewal that failed (renewRetryInterval).
	executionLeaseRenewRetryMax = 2 * time.Second
	// minExecutionLeaseCallTimeout is the shortest wait a renewal is given,
	// however close the current local deadline is.
	minExecutionLeaseCallTimeout = time.Second
	// executionLeaseRenewAttemptDivisor sets a renewal attempt's bound while
	// time remains for another attempt: a sixth of the TTL (5 s by default),
	// so a renewal that hangs (a dead pooled connection) is given up and
	// retried on a fresh one within the term (renewAttemptTimeoutLocked).
	executionLeaseRenewAttemptDivisor = 6
	// executionLeaseRenewAttemptLatencyFactor scales the slowest recent
	// renewal, or the time a renewal attempt given up at its bound ran, into
	// the next attempt's bound, so a slow but working database link (whose
	// retry may also have to open a connection) is not cut again.
	executionLeaseRenewAttemptLatencyFactor = 4
	// executionLeaseCallLatencySamples is how many recent completed renewals
	// of the current leadership renewAttemptTimeoutLocked considers.
	executionLeaseCallLatencySamples = 4
)

// executionLeaseStore is the compatibility subset of storage.Store used for
// leader election. Production stores also implement executionLeaseTermStore so
// the scheduler lease's durable generation can fence generator execution.
type executionLeaseStore interface {
	TryAcquireSchedulerLease(name string, ownerID string, now time.Time, ttl time.Duration) (bool, error)
}

type executionLeaseReleaseStore interface {
	ReleaseSchedulerLease(name string, ownerID string) error
}

type executionLeaseTermStore interface {
	TryAcquireSchedulerLeaseTerm(name string, ownerID string, now time.Time, ttl time.Duration) (bool, *storage.SchedulerLease, error)
}

// executionLeaseTermContextStore bounds a lease call by a context, so a
// renewal stuck behind the lease row's lock gives up instead of waiting
// without limit (HA-19, R-01).
type executionLeaseTermContextStore interface {
	TryAcquireSchedulerLeaseTermContext(ctx context.Context, name string, ownerID string, now time.Time, ttl time.Duration) (bool, *storage.SchedulerLease, error)
}

// executionLeaseReleaseContextStore bounds a release by a context.
type executionLeaseReleaseContextStore interface {
	ReleaseSchedulerLeaseContext(ctx context.Context, name string, ownerID string) error
}

// executionLeaseHolderStore reads which owner token the execution lease row
// names, without locking it (storage.SQLiteStore.SchedulerLeaseOwnerContext).
type executionLeaseHolderStore interface {
	SchedulerLeaseOwnerContext(ctx context.Context, name string) (string, bool, error)
}

// executionLeaseLocalDeadlineStore lets the store ask this replica for its
// own conservative lease deadline, so fenced writes stop at it (HA-19): a
// replica past its deadline is refused without locking the lease row, and a
// fenced transaction in flight is ended at it instead of holding the row lock
// while a successor tries to renew.
type executionLeaseLocalDeadlineStore interface {
	RegisterSchedulerLeaseLocalDeadline(storage.SchedulerLeaseLocalDeadline) func()
}

type leadershipCallbackKind uint8

const (
	leadershipCallbackAcquire leadershipCallbackKind = iota + 1
	leadershipCallbackLoss
	// leadershipCallbackRelease releases one exact durable owner token after
	// the loss cleanup queued before it has finished.
	leadershipCallbackRelease
)

type leadershipCallbackEvent struct {
	kind       leadershipCallbackKind
	generation uint64
	fn         func()
}

// executionLeadership coordinates which controller replica performs test
// execution when more than one replica runs against a shared database (HA).
//
// Only the lease holder ("leader") promotes queued tests, reconciles
// interrupted runs, and starts new runs; every other replica serves the
// read-only API and refuses execution-mutating calls. On leader failure the
// lease expires (TTL) and a standby takes over, reloading state from the
// database and reconciling before it begins executing.
//
// A nil *executionLeadership means "always leader" — that is the single-node /
// test default, so behavior is unchanged unless HA election is explicitly
// enabled.
type executionLeadership struct {
	// standalone marks the one-replica lease of a controller running without
	// HA (ServerConfig.StandaloneExecutionTerm): it never has peers.
	standalone      bool
	store           executionLeaseStore
	leaseName       string
	leaseNameValue  atomic.Value
	targetSlot      atomic.Int32
	maxSlots        int
	maxSlotsValue   atomic.Int32
	scaleOutEnabled bool
	ownerID         string
	ttl             time.Duration
	renew           time.Duration
	// now must keep Go's monotonic clock reading (do not call UTC/In/Round on
	// its results): every local lease deadline is compared on the monotonic
	// clock, so a wall-clock step can neither extend nor shorten a lease.
	now func() time.Time

	leader              atomic.Bool
	reconciling         atomic.Bool
	slotStepDownPending atomic.Bool
	stepDownMu          sync.Mutex

	// contendScanSeq numbers the contention scans of tick; contendScanning
	// is set while one runs, so per-slot filters can share one scan's reads.
	contendScanSeq  atomic.Uint64
	contendScanning atomic.Bool

	// callbackMu guards the ordered leadership-transition callback worker.
	// Loss cleanup and acquire-time reconciliation share this queue so a loss
	// callback from an older generation always finishes before reconciliation
	// for a newer generation. Consecutive acquire requests are coalesced while a
	// reconcile is in flight, preserving the original bounded-work behavior.
	callbackMu      sync.Mutex
	callbackRunning bool
	callbackQueue   []leadershipCallbackEvent

	mu            sync.Mutex
	onAcquire     func()
	onAdmit       func()
	onFastForward func(slot int)
	// onLoss is the loss cleanup, called with the durable generation of the
	// term that ended (0 when none was confirmed): setOnLoss, setOnTermLoss.
	onLoss             func(lostGeneration uint64)
	lastConfirmed      time.Time // last time we positively held the lease
	leaseExpiresAt     time.Time // database-authored expiry retained as term metadata
	localLeaseDeadline time.Time // conservative deadline anchored before the DB call
	durableGeneration  uint64    // database-authored monotonic fencing generation
	termAcquiredAt     time.Time // database-authored acquired_at of the term's row (inPlaceGenerationAdvanceLocked)
	generation         uint64    // incremented on every leader/follower transition
	pendingLoss        uint64    // queued or running loss callbacks blocking admission
	lossDone           *sync.Cond
	operationCtx       context.Context
	operationCancel    context.CancelFunc

	// localDeadlineLeaseName, localDeadlineOwnerID and localDeadlineAttempt
	// name the lease and owner token whose successful acquisition or renewal set
	// localLeaseDeadline (guarded by mu).
	localDeadlineLeaseName string
	localDeadlineOwnerID   string
	localDeadlineAttempt   uint64
	// localDeadlineRevoked is set when a renewal of that token was refused
	// because the database row names another owner, or answered by taking
	// the row over from another owner (renewalFollowsAnotherTermLocked).
	localDeadlineRevoked bool
	// refusedLeaseAttemptsThrough refuses this process's tokens up to that
	// attempt that never became current (refuseOwnLeaseTokenLocked).
	refusedLeaseAttemptsThrough uint64
	// relinquished is set by relinquish: every token of this process is then
	// refused locally (guarded by mu). A later acquisition clears it.
	relinquished bool
	// pendingReleases counts token releases queued on the callback worker
	// (releaseTokenAfterLossLocked) that have not run yet (guarded by mu).
	pendingReleases int
	// unregisterLocalDeadline removes this replica's local-deadline provider
	// from the store; nil while none is registered (guarded by mu).
	unregisterLocalDeadline func()

	// leaseOwnerID identifies one acquisition epoch, not merely one process.
	// Durable execution writes carry this token and the store verifies it against
	// scheduler_leases in the same transaction. Rotating it before every
	// acquisition prevents a callback from an older epoch being mistaken for the
	// same process after it reacquires leadership.
	leaseAttempt uint64
	leaseOwnerID string
	// processNonce makes every owner token unique to this process. ownerID can
	// be operator-configured (APEXLOAD_CONTROLLER_ID) to the same value on every
	// replica or survive a container restart, and the lease treats an identical
	// owner token as a renewal rather than a contest.
	processNonce string
	// acquireNotBefore holds off contention after a voluntary step-down so a
	// healthy replica can take over before this one retries.
	acquireNotBefore time.Time
	// contendGate, when set, must report true for this replica to contend:
	// the server refuses while the installation refuses its wrapping key.
	contendGate func() bool
	// slotAllowedFn, when set, filters which execution slots (!wasLeader)
	// may contend for during multi-slot scale-out scans (slot 0 is gated too
	// only if explicitly rejected, e.g. while retiring).
	slotAllowedFn func(slot int) bool
	// leadingRefusalPending and blockLeadingRefusal, when set, carry the
	// wrapping-key refusal rule into contention (setLeadingRefusalHooks):
	// leadingRefusalPending reports whether a refusal of this replica's active
	// wrapping key seen while it led (withLeadingForRefusal) is recorded, and
	// blockLeadingRefusal turns it into the contention block that closes
	// contendGate. Both run with mu held, only from tick's decision on the
	// lease row's last owner (lastLeaseOwnerDecision).
	leadingRefusalPending func() bool
	blockLeadingRefusal   func()
	// lastOwnerOwn is set while the latest lease-row owner this replica knows
	// of is one of its own tokens with no other controller after it: from an
	// acquisition or renewal (installLeaseTermLocked) until an attempt learns
	// that another controller's token is or was on the row (an acquisition's
	// previous owner, the holder read after a refused attempt, a refused
	// renewal, a renewal that followed another term), or relinquish (guarded
	// by mu). An attempt that cannot tell (a store error, a holder read that
	// fails or has no time left) leaves it as it is. It only decides whether
	// a refusal seen while not leading is recorded as a leading one
	// (withLeadingForRefusal); it never opens contention by itself, because
	// the decision at contention reads the row (lastLeaseOwnerDecision).
	lastOwnerOwn         bool
	lastLeadingLeaseName string
	// taintedLeaseAttempts lists tokens of this process whose predecessor on
	// the lease row is another controller's or unknown since this replica
	// last led (an acquisition answered with a peer predecessor but not
	// installed, a leader's renewal that followed another term, or an attempt
	// that failed with its answer lost, so it may have committed). A row naming one counts as another controller's
	// (peerLeaseOwnerLocked). It holds sorted, disjoint, non-adjacent ranges
	// of attempt numbers, so the consecutive attempts of a store outage
	// collapse into one; at most maxTaintedLeaseAttemptRanges of them
	// (taintLeaseTokenLocked). Guarded by mu; cleared when the replica leads.
	taintedLeaseAttempts []leaseAttemptRange
	// renewalLatencies holds how long the most recent renewals of this
	// leadership that completed (without an error) took on the link, by the
	// process clock less the wait the database reports for the lease row's
	// lock (storage.SchedulerLease.LockWait); renewalLatencyNext is the slot
	// the next one overwrites. renewalCutElapsed is the longest a renewal
	// attempt given up at its bound ran since the last completed renewal: a
	// lower bound on the link's latency, or a hung connection. Acquisitions
	// are never recorded (a takeover's probe, eviction and re-upsert are not
	// link latency), and installLeaseTermLocked clears all of them when a
	// leadership begins. They raise a renewal attempt's bound
	// (renewAttemptTimeoutLocked). renewalDialFailed is set when a renewal
	// attempt since the last completed renewal failed opening a connection
	// (storage.ErrSchedulerLeaseNotConnected), which keeps renewalCutElapsed
	// from raising the connect timeout (leaseConnectTimeoutLocked). Guarded by
	// mu.
	renewalLatencies   [executionLeaseCallLatencySamples]time.Duration
	renewalLatencyNext int
	renewalCutElapsed  time.Duration
	renewalDialFailed  bool
	tickMu             sync.Mutex
}

// leaseAttemptRange is an inclusive range of this process's acquisition
// attempts (nextLeaseOwnerIDLocked).
type leaseAttemptRange struct {
	first, last uint64
}

// maxTaintedLeaseAttemptRanges bounds taintedLeaseAttempts. Past it the two
// ranges closest to each other are merged (taintLeaseTokenLocked); there is
// no taint-everything fallback.
const maxTaintedLeaseAttemptRanges = 1024

// withLeadingForRefusal runs fn with l.mu held, telling it whether a refusal
// of this replica's active wrapping key seen now is seen while leading: it
// holds the leader bit (it leads, including while the loss cleanup of its own
// earlier term drains, a same-process rotation or reacquire, when IsLeader
// reports false), or it may contend (contendGate) and the latest lease-row
// owner it knows of is its own (lastOwnerOwn: an own term change, or a loss
// no other controller is known to have followed). Such a refusal only
// degrades readiness; it becomes the contention block at the next contention
// unless the row's last owner is still this replica's own
// (lastLeaseOwnerDecision). Under l.mu it cannot interleave with tick's
// decision. fn must not call back into l.
func (l *executionLeadership) withLeadingForRefusal(fn func(leading bool)) {
	if l == nil {
		fn(false)
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	fn(l.leader.Load() || (l.lastOwnerOwn && (l.contendGate == nil || l.contendGate())))
}

// leadsHere reports whether this replica leads: it holds the leader bit
// (counting the loss cleanup of its own earlier term, as for a same-process
// rotation) and its lease has not expired locally. A request refused because
// its term ended meanwhile is served here again on retry only then. A nil
// receiver always leads.
func (l *executionLeadership) leadsHere() bool {
	if l == nil {
		return true
	}
	now := l.clock()
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.leader.Load() && !l.leaseExpiredLocked(now)
}

// setLeadingRefusalHooks installs leadingRefusalPending and
// blockLeadingRefusal.
func (l *executionLeadership) setLeadingRefusalHooks(pending func() bool, block func()) {
	if l == nil {
		return
	}
	l.mu.Lock()
	l.leadingRefusalPending = pending
	l.blockLeadingRefusal = block
	l.mu.Unlock()
}

// leadingRefusalPendingLocked reports whether a leading refusal is recorded.
// l.mu must be held.
func (l *executionLeadership) leadingRefusalPendingLocked() bool {
	return l.leadingRefusalPending != nil && l.leadingRefusalPending()
}

// peerLeaseOwnerLocked reports whether a lease-row owner token counts as
// another controller's for the wrapping-key refusal rule: a token this
// process did not mint (another controller, or an earlier incarnation of this
// process), or one of its own whose predecessor is another controller's or
// unknown (taintedLeaseAttempts). "" (no row) is nobody's. l.mu must be held.
func (l *executionLeadership) peerLeaseOwnerLocked(owner string) bool {
	if owner == "" {
		return false
	}
	attempt, own := l.ownLeaseAttemptLocked(owner)
	if !own {
		return true
	}
	ranges := l.taintedLeaseAttempts
	i := sort.Search(len(ranges), func(i int) bool { return ranges[i].last >= attempt })
	return i < len(ranges) && ranges[i].first <= attempt
}

// taintLeaseTokenLocked records that token, one of this process's, follows
// another controller or an unknown owner on the lease row. l.mu must be held.
//
// Attempts are kept as merged ranges: a store outage taints one attempt per
// tick, all consecutive, so it adds a single range however long it lasts.
// Ranges are only separated by attempts that were not tainted: attempts the
// row refused (they never committed, so no row can name them) and acquisitions
// that followed an own token but were not installed (stale, too late, or
// under a closed gate; released, but a release can fail). Past
// maxTaintedLeaseAttemptRanges the two ranges with the smallest gap between
// them are merged, tainting that gap too. That can only make the rule more
// conservative, and only between tainted attempts: a gap attempt the row may
// name then counts as another controller's (it blocks a leading refusal
// instead of keeping it), one it cannot name changes nothing, and tokens
// before the first range (the ended term's own token, installed before any
// taint, since installing clears the set) or after the last keep their
// classification.
func (l *executionLeadership) taintLeaseTokenLocked(token string) {
	attempt, own := l.ownLeaseAttemptLocked(token)
	if !own {
		return
	}
	ranges := l.taintedLeaseAttempts
	i := sort.Search(len(ranges), func(i int) bool { return ranges[i].last >= attempt })
	if i < len(ranges) && ranges[i].first <= attempt {
		return
	}
	extendsPrevious := i > 0 && ranges[i-1].last+1 == attempt
	extendsNext := i < len(ranges) && attempt+1 == ranges[i].first
	switch {
	case extendsPrevious && extendsNext:
		ranges[i-1].last = ranges[i].last
		ranges = slices.Delete(ranges, i, i+1)
	case extendsPrevious:
		ranges[i-1].last = attempt
	case extendsNext:
		ranges[i].first = attempt
	default:
		ranges = slices.Insert(ranges, i, leaseAttemptRange{first: attempt, last: attempt})
	}
	if len(ranges) > maxTaintedLeaseAttemptRanges {
		closest := 0
		for j := 1; j+1 < len(ranges); j++ {
			if ranges[j+1].first-ranges[j].last < ranges[closest+1].first-ranges[closest].last {
				closest = j
			}
		}
		ranges[closest].last = ranges[closest+1].last
		ranges = slices.Delete(ranges, closest+1, closest+2)
	}
	l.taintedLeaseAttempts = ranges
}

// lastLeaseOwnerDecision applies the wrapping-key refusal rule to what one
// contention attempt of this replica, not leading, learned about the lease
// row's last owner before it (peer: another controller's, by
// peerLeaseOwnerLocked; known: the attempt learned it at all):
//
//   - another controller has held the lease: a recorded leading refusal
//     becomes the contention block, now (blockLeadingRefusal), and
//     lastOwnerOwn ends. It reports whether a refusal was blocked;
//   - the last owner is this replica's own: nothing changes. A leading
//     refusal stays one, and the replica contends;
//   - unknown: nothing changes this tick; the next one decides.
//
// l.mu must be held.
func (l *executionLeadership) lastLeaseOwnerDecision(peer, known bool) bool {
	if !known || !peer {
		return false
	}
	l.lastOwnerOwn = false
	if !l.leadingRefusalPendingLocked() || l.blockLeadingRefusal == nil {
		return false
	}
	l.blockLeadingRefusal()
	slog.Warn("a refusal of this controller's active wrapping key seen while it led now blocks contention: another controller has held the execution lease since", "owner", l.ownerID)
	return true
}

// setContendGate installs contendGate.
func (l *executionLeadership) setContendGate(gate func() bool) {
	if l == nil {
		return
	}
	l.mu.Lock()
	l.contendGate = gate
	l.mu.Unlock()
}

// setSlotContendFilter installs slotAllowedFn.
func (l *executionLeadership) setSlotContendFilter(fn func(slot int) bool) {
	if l == nil {
		return
	}
	l.mu.Lock()
	l.slotAllowedFn = fn
	l.mu.Unlock()
}

// setMaxSlots updates the contention scan bound dynamically.
func (l *executionLeadership) setMaxSlots(maxSlots int) {
	if l == nil {
		return
	}
	if maxSlots < 1 {
		maxSlots = 1
	}
	l.mu.Lock()
	l.maxSlots = maxSlots
	l.maxSlotsValue.Store(int32(maxSlots))
	l.mu.Unlock()
}

func newExecutionLeadership(store executionLeaseStore, ownerID string) *executionLeadership {
	return newSlotExecutionLeadership(store, ownerID, 0)
}

func newSlotExecutionLeadership(store executionLeaseStore, ownerID string, slot int) *executionLeadership {
	return newSlotRangeExecutionLeadership(store, ownerID, slot, 1)
}

func newMultiSlotExecutionLeadership(store executionLeaseStore, ownerID string, maxSlots int) *executionLeadership {
	if maxSlots < 1 {
		maxSlots = 1
	}
	return newSlotRangeExecutionLeadership(store, ownerID, 0, maxSlots)
}

func newSlotRangeExecutionLeadership(store executionLeaseStore, ownerID string, initialSlot, maxSlots int) *executionLeadership {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if maxSlots < 1 {
		maxSlots = 1
	}
	leaseName, err := storage.ExecutionLeaseNameForSlot(initialSlot)
	if err != nil {
		leaseName = executionLeaseName
		initialSlot = 0
	}
	l := &executionLeadership{
		store:           store,
		leaseName:       leaseName,
		maxSlots:        maxSlots,
		scaleOutEnabled: initialSlot > 0 || maxSlots > 1,
		ownerID:         ownerID,
		ttl:             defaultExecutionLeaseTTL,
		renew:           defaultExecutionLeaseRenew,
		now:             time.Now,
		operationCtx:    ctx,
		operationCancel: cancel,
		processNonce:    newExecutionLeaseProcessNonce(),
	}
	l.leaseNameValue.Store(leaseName)
	l.targetSlot.Store(int32(initialSlot))
	l.maxSlotsValue.Store(int32(maxSlots))
	l.lossDone = sync.NewCond(&l.mu)
	return l
}

func (l *executionLeadership) effectiveLeaseName() string {
	if l == nil {
		return executionLeaseName
	}
	if stored, ok := l.leaseNameValue.Load().(string); ok && strings.TrimSpace(stored) != "" {
		return stored
	}
	if strings.TrimSpace(l.leaseName) == "" {
		return executionLeaseName
	}
	return l.leaseName
}

func (l *executionLeadership) effectiveLeaseNameLocked() string {
	if l == nil {
		return executionLeaseName
	}
	if strings.TrimSpace(l.leaseName) == "" {
		return executionLeaseName
	}
	return l.leaseName
}

func (l *executionLeadership) effectiveMaxSlots() int {
	if l == nil {
		return 1
	}
	if v := int(l.maxSlotsValue.Load()); v >= 1 {
		return v
	}
	l.mu.Lock()
	v := l.maxSlots
	l.mu.Unlock()
	if v < 1 {
		return 1
	}
	return v
}

// noExecutionSlot is the slot of an instance that holds none (a standby, or
// a worker or primary whose term has ended) while scale-out runs more than one
// slot. It equals no real slot, so a non-holder never passes an "is slot 0"
// (primary) check nor matches a row's slot (SO-61). With one slot (scale-out
// off) an instance always reports slot 0, as before.
const noExecutionSlot = -1

// slot reports the slot whose lease this instance holds, or noExecutionSlot
// when it holds none and scale-out runs more than one slot.
func (l *executionLeadership) slot() int {
	if l == nil {
		return 0
	}
	if l.effectiveMaxSlots() > 1 && !l.leader.Load() {
		return noExecutionSlot
	}
	slot, ok := storage.ExecutionSlotForLeaseName(l.effectiveLeaseName())
	if !ok {
		return 0
	}
	return slot
}

// leaseNameSlot reports the slot named by this instance's lease name: the
// slot it holds or, while the loss cleanup of its term runs, the slot it just
// lost (the name returns to slot 0 only once every loss cleanup and queued
// release has finished). Unlike slot, it does not say whether a term is held.
func (l *executionLeadership) leaseNameSlot() int {
	if l == nil {
		return 0
	}
	slot, ok := storage.ExecutionSlotForLeaseName(l.effectiveLeaseName())
	if !ok {
		return 0
	}
	return slot
}

func (l *executionLeadership) setTargetSlotLocked(slot int) {
	if l == nil {
		return
	}
	name, err := storage.ExecutionLeaseNameForSlot(slot)
	if err != nil {
		name = executionLeaseName
		slot = 0
	}
	l.leaseName = name
	l.leaseNameValue.Store(name)
	l.targetSlot.Store(int32(slot))
}

func newExecutionLeaseProcessNonce() string {
	var nonce [8]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		// crypto/rand does not fail on supported platforms; keep a distinct
		// per-process value even if it ever does.
		return fmt.Sprintf("t%x", time.Now().UnixNano())
	}
	return hex.EncodeToString(nonce[:])
}

// nextLeaseOwnerIDLocked starts a new acquisition epoch and returns its owner
// token. l.mu must be held.
func (l *executionLeadership) nextLeaseOwnerIDLocked() string {
	if l.processNonce == "" {
		l.processNonce = newExecutionLeaseProcessNonce()
	}
	l.leaseAttempt++
	l.leaseOwnerID = fmt.Sprintf("%s/%s/%d", l.ownerID, l.processNonce, l.leaseAttempt)
	return l.leaseOwnerID
}

// setOnAcquire registers the callback invoked once each time leadership is
// gained (initial acquisition at boot or takeover after a failover). It must be
// set before Run starts.
func (l *executionLeadership) setOnAcquire(fn func()) {
	if l == nil {
		return
	}
	l.mu.Lock()
	l.onAcquire = fn
	l.mu.Unlock()
}

func (l *executionLeadership) setOnAdmit(fn func()) {
	if l == nil {
		return
	}
	l.mu.Lock()
	l.onAdmit = fn
	l.mu.Unlock()
}

func (l *executionLeadership) setOnFastForward(fn func(slot int)) {
	if l == nil {
		return
	}
	l.mu.Lock()
	l.onFastForward = fn
	l.mu.Unlock()
}

// setOnLoss registers a non-blocking cleanup callback for lease loss and
// controller shutdown. The old leader still owns the live generator clients,
// so it is the only replica that can reliably stop work before takeover.
func (l *executionLeadership) setOnLoss(fn func()) {
	if fn == nil {
		l.setOnTermLoss(nil)
		return
	}
	l.setOnTermLoss(func(uint64) { fn() })
}

// setOnTermLoss is setOnLoss for a cleanup that needs the durable generation
// of the term that ended: every loss path (a graceful release, a watchdog or
// renewal-error step-down, a refused renewal, a failed recovery, a term
// rotation) queues it with the generation the step-down ended, so the cleanup
// of an older term never sees a newer one.
func (l *executionLeadership) setOnTermLoss(fn func(lostGeneration uint64)) {
	if l == nil {
		return
	}
	l.mu.Lock()
	l.onLoss = fn
	l.mu.Unlock()
}

// clock is the leadership's time source: l.now, or time.Now for a value
// built without one (tests construct bare executionLeadership values, and a
// background timer of theirs may call in after the test set it up).
func (l *executionLeadership) clock() time.Time {
	if l.now == nil {
		return time.Now()
	}
	return l.now()
}

// IsLeader reports whether this replica currently holds the execution lease. A
// nil receiver is always the leader (single-node default).
func (l *executionLeadership) IsLeader() bool {
	if l == nil {
		return true
	}
	now := l.clock()
	l.mu.Lock()
	if !l.leader.Load() || l.pendingLoss > 0 {
		l.mu.Unlock()
		return false
	}
	// Defense in depth: if renewals have not positively confirmed the lease for
	// longer than the TTL — e.g. the renewal goroutine is wedged on a blocking
	// store call and can never reach the step-down path in tick() — fail closed
	// rather than continue mutating shared execution state after the DB lease
	// could already have been granted to another replica. The freshness read and
	// step-down decision stay under the same lock used by successful renewals;
	// this prevents a stale snapshot from stepping down after a concurrent tick
	// has already renewed the lease.
	if l.leaseExpiredLocked(now) {
		l.transitionToFollowerLocked()
		l.mu.Unlock()
		slog.Warn("execution leadership expired without a successful renewal", "owner", l.ownerID)
		return false
	}
	l.mu.Unlock()
	return true
}

// IsAdmitted reports whether this replica may mutate execution state. A newly
// acquired lease is not admitted until durable recovery has completed.
func (l *executionLeadership) IsAdmitted() bool {
	return l != nil && l.IsLeader() && !l.reconciling.Load()
}

// Run renews the lease until ctx is cancelled. It acquires immediately, then
// renews on the configured interval.
func (l *executionLeadership) Run(ctx context.Context) {
	if l == nil {
		return
	}
	defer l.relinquish()
	watchdogStop := make(chan struct{})
	defer close(watchdogStop)
	watchdogInterval := l.ttl / 4
	if watchdogInterval <= 0 || watchdogInterval > time.Second {
		watchdogInterval = time.Second
	}
	go func() {
		ticker := time.NewTicker(watchdogInterval)
		defer ticker.Stop()
		for {
			select {
			case <-watchdogStop:
				return
			case <-ticker.C:
				now := l.clock()
				l.mu.Lock()
				stale := l.leader.Load() && l.leaseExpiredLocked(now)
				steppedDown := stale && l.transitionToFollowerLocked()
				l.mu.Unlock()
				if steppedDown {
					slog.Warn("execution leadership watchdog expired stale lease", "owner", l.ownerID)
				}
			}
		}
	}()
	// A leader whose renewal failed retries on a short timer as well as the
	// renewal ticker (HA-20): after a store outage that spans two renewals the
	// next tick can come after the generators' execution epoch has lapsed,
	// although the store is back several seconds earlier. Renewing as soon as
	// it answers lets the epoch keeper extend the epoch under the same term.
	// A renewal attempt given up at its bound (leaseCallTimeoutLocked), such
	// as one hung on a dead connection, is retried the same way.
	var retryTimer *time.Timer
	var retryC <-chan time.Time
	armRetry := func(soon bool) {
		if retryTimer != nil {
			retryTimer.Stop()
			retryTimer, retryC = nil, nil
		}
		if soon {
			retryTimer = time.NewTimer(l.renewRetryInterval())
			retryC = retryTimer.C
		}
	}
	defer armRetry(false)
	armRetry(l.tick())
	ticker := time.NewTicker(l.renew)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			armRetry(l.tick())
		case <-retryC:
			armRetry(l.tick())
		}
	}
}

// renewRetryInterval is the delay before a leader retries a renewal that
// failed: a fifth of the renewal interval, at most
// executionLeaseRenewRetryMax.
func (l *executionLeadership) renewRetryInterval() time.Duration {
	interval := l.renew / 5
	if interval <= 0 {
		interval = l.renew
	}
	if interval > executionLeaseRenewRetryMax {
		interval = executionLeaseRenewRetryMax
	}
	if interval <= 0 {
		interval = executionLeaseRenewRetryMax
	}
	return interval
}

// tick performs a single acquire/renew attempt and updates leadership state.
// It reports retrySoon when a renewal failed while this replica still leads
// under the same term, so Run retries before the next renewal tick.
//
// It also applies the wrapping-key refusal rule (owner decision): a refusal
// of the active wrapping key seen while leading only degrades readiness and
// never ends leadership; it blocks contention once another controller has
// held the lease; a genuine mismatch always steps down and blocks
// (contendGate); the periodic active-key check never blocks contention. When
// this replica, not leading, contends with such a refusal recorded, "another
// controller has held the lease" is read from the lease row's last owner
// (lastLeaseOwnerDecision): an acquisition reports the owner the row named
// before it, in its own transaction, and an attempt refused because the row
// is held reads the holder within what is left of the attempt's budget. A
// peer there blocks: the acquired term is released and never installed, as
// for a gate that closed during the call. An attempt that fails, or a holder
// read that fails or has no time left, decides nothing that tick.
//
// A leader's renewal that the store answers by taking an expired row over
// from another owner (renewalFollowsAnotherTermLocked) ends the term: the
// replica steps down and releases the token instead of leading on under it.
// That owner counts for the refusal rule, and the token is refused by the
// local fence, even when the answer is stale or too late to be used.
func (l *executionLeadership) tick() (retrySoon bool) {
	if l == nil || l.store == nil {
		return false
	}
	l.tickMu.Lock()
	defer l.tickMu.Unlock()

	requestStartedAt := l.clock()
	l.mu.Lock()
	if !l.leader.Load() && requestStartedAt.Before(l.acquireNotBefore) {
		l.mu.Unlock()
		return false
	}
	if !l.leader.Load() && l.contendGate != nil && !l.contendGate() {
		l.mu.Unlock()
		return false
	}
	wasLeader := l.leader.Load()
	maxSlots := l.maxSlots
	canScanSlots := !wasLeader && maxSlots > 1 && l.pendingLoss == 0 && l.pendingReleases == 0
	currentSlot := 0
	if slot, ok := storage.ExecutionSlotForLeaseName(l.effectiveLeaseNameLocked()); ok {
		currentSlot = slot
	}
	l.mu.Unlock()

	l.registerLocalLeaseDeadline()

	if !canScanSlots {
		if !wasLeader {
			l.mu.Lock()
			allowedFn := l.slotAllowedFn
			l.mu.Unlock()
			if allowedFn != nil && !allowedFn(currentSlot) {
				return false
			}
		}
		_, _, retry := l.tickSlot(currentSlot, requestStartedAt)
		return retry
	}
	l.mu.Lock()
	allowedFn := l.slotAllowedFn
	l.mu.Unlock()
	l.contendScanSeq.Add(1)
	l.contendScanning.Store(true)
	defer l.contendScanning.Store(false)
	for candidateSlot := 0; candidateSlot < maxSlots; candidateSlot++ {
		if allowedFn != nil && !allowedFn(candidateSlot) {
			continue
		}
		acquired, stopScan, retry := l.tickSlot(candidateSlot, requestStartedAt)
		if acquired || stopScan {
			return retry
		}
		requestStartedAt = l.clock()
		if !l.mayContinueContendScan(requestStartedAt) {
			return false
		}
	}
	l.mu.Lock()
	if !l.leader.Load() && l.pendingLoss == 0 && l.pendingReleases == 0 {
		l.setTargetSlotLocked(0)
	}
	l.mu.Unlock()
	return false
}

// contendScan reports the running contention scan's number, if one runs.
func (l *executionLeadership) contendScan() (uint64, bool) {
	if l == nil || !l.contendScanning.Load() {
		return 0, false
	}
	return l.contendScanSeq.Load(), true
}

func (l *executionLeadership) mayContinueContendScan(now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.leader.Load() || l.pendingLoss > 0 || l.pendingReleases > 0 {
		return false
	}
	if now.Before(l.acquireNotBefore) {
		return false
	}
	if l.contendGate != nil && !l.contendGate() {
		return false
	}
	return true
}

func (l *executionLeadership) tickSlot(targetSlot int, requestStartedAt time.Time) (termAcquired, stopScan, retrySoon bool) {
	l.mu.Lock()
	// bootstrapToken: a token minted while leading, which continues no term
	// of its own (renewalFollowsAnotherTermLocked does not apply).
	bootstrapToken := false
	if !l.leader.Load() {
		l.nextLeaseOwnerIDLocked()
	} else if l.leaseOwnerID == "" {
		// Compatibility for tests/bootstrap paths that install leader state
		// directly. Normal acquisitions always take the branch above.
		l.nextLeaseOwnerIDLocked()
		bootstrapToken = true
	}
	wasLeader := l.leader.Load()
	leaseName := l.effectiveLeaseNameLocked()
	if !wasLeader {
		var err error
		leaseName, err = storage.ExecutionLeaseNameForSlot(targetSlot)
		if err != nil {
			leaseName = executionLeaseName
			targetSlot = 0
		}
	}
	leaseOwnerID := l.leaseOwnerID
	transitionGeneration := l.generation
	callTimeout := l.leaseCallTimeoutLocked(wasLeader, requestStartedAt)
	connectTimeout := l.leaseConnectTimeoutLocked(wasLeader)
	l.mu.Unlock()

	// Everything this attempt waits for the store (the call and, after a
	// refusal, the holder read) shares one budget, so a tick holds tickMu no
	// longer than one call timeout for it.
	callStarted := time.Now()
	callDeadline := callStarted.Add(callTimeout)
	// The attempt's duration for renewAttemptTimeoutLocked, on the process
	// clock (monotonic in production).
	callSentAt := l.clock()
	var leaseTerm *storage.SchedulerLease
	var acquired bool
	var err error
	callTimedOut := false
	// mayHaveLanded: an answer lost that may still have written the row
	// under this token (released below).
	mayHaveLanded := false
	if contextStore, ok := l.store.(executionLeaseTermContextStore); ok {
		// An acquisition that cannot land within one TTL of being sent, or a
		// renewal that cannot land before this replica's current deadline, is
		// useless. A renewal attempt is bounded tighter while time remains
		// for another (leaseCallTimeoutLocked): one that hangs is given up,
		// its connection discarded, and the retry Run arms tries again. A
		// connection the store has to open for the call is bounded by the
		// connect timeout (leaseConnectTimeoutLocked) even when the call has
		// the rest of the term. An acquisition's dial also fits every address
		// it tries within the call (an address black-holed after a failover
		// takes its whole bound), so it fails with an error of its own rather
		// than running out the call.
		connectCtx := storage.WithSlotAwareLease(
			storage.WithSchedulerLeaseConnectTimeout(context.Background(), connectTimeout),
			l.scaleOutEnabled,
		)
		if !wasLeader {
			connectCtx = storage.WithSchedulerLeaseConnectWithinDeadline(connectCtx)
		}
		callCtx, cancel := context.WithDeadline(connectCtx, callDeadline)
		acquired, leaseTerm, err = contextStore.TryAcquireSchedulerLeaseTermContext(callCtx, leaseName, leaseOwnerID, requestStartedAt, l.ttl)
		callTimedOut = err != nil && callCtx.Err() != nil
		// An acquisition's token is minted for this attempt, so one whose
		// call failed opening a connection never wrote under it
		// (storage.ErrSchedulerLeaseNotConnected). A leader's token is the
		// term's, which an earlier attempt given up may still write.
		mayHaveLanded = callTimedOut && (wasLeader || !errors.Is(err, storage.ErrSchedulerLeaseNotConnected))
		cancel()
	} else if termStore, ok := l.store.(executionLeaseTermStore); ok {
		acquired, leaseTerm, err = termStore.TryAcquireSchedulerLeaseTerm(leaseName, leaseOwnerID, requestStartedAt, l.ttl)
	} else {
		acquired, err = l.store.TryAcquireSchedulerLease(leaseName, leaseOwnerID, requestStartedAt, l.ttl)
		if acquired {
			leaseTerm = &storage.SchedulerLease{
				Name:      leaseName,
				OwnerID:   leaseOwnerID,
				ExpiresAt: requestStartedAt.Add(l.ttl),
				UpdatedAt: requestStartedAt,
			}
		}
	}

	callElapsed := l.clock().Sub(callSentAt)

	// The lease call can outlive the local watchdog. Never let a delayed response
	// re-admit an epoch that was already canceled while the database call was in
	// flight. If that stale call did acquire the durable row (or timed out, so it
	// may have), release only its exact owner token; the next tick will rotate
	// to a fresh acquisition token.
	l.mu.Lock()
	if wasLeader && !bootstrapToken {
		var lockWait time.Duration
		if leaseTerm != nil {
			lockWait = leaseTerm.LockWait
		}
		cut := err != nil && (callTimedOut || errors.Is(err, context.DeadlineExceeded))
		l.recordRenewalAttemptLocked(callElapsed, err == nil, cut, lockWait)
		if errors.Is(err, storage.ErrSchedulerLeaseNotConnected) {
			l.renewalDialFailed = true
		}
	}
	refusalBlocked := false
	if !wasLeader {
		switch {
		case err != nil:
			l.taintLeaseTokenLocked(leaseOwnerID)
		case acquired:
			peer := leaseTerm == nil || !leaseTerm.PreviousOwnerKnown || l.peerLeaseOwnerLocked(leaseTerm.PreviousOwnerID)
			if peer {
				l.taintLeaseTokenLocked(leaseOwnerID)
			}
			// The refusal rule asks whether another controller has held the
			// lease this replica led. A scan that acquires a different
			// (lower, vacant) slot learns only that slot's previous owner:
			// the led slot's own row decides below (prevLeaseToCheck), not
			// this one (SO-52).
			if l.lastLeadingLeaseName == "" || l.lastLeadingLeaseName == leaseName {
				refusalBlocked = l.lastLeaseOwnerDecision(peer, true)
			}
		}
	}
	followsAnotherTerm := false
	if wasLeader && acquired && !bootstrapToken && leaseTerm != nil && l.renewalFollowsAnotherTermLocked(leaseOwnerID, leaseTerm) {
		followsAnotherTerm = true
		peer := !leaseTerm.PreviousOwnerKnown || leaseTerm.PreviousOwnerID == leaseOwnerID || l.peerLeaseOwnerLocked(leaseTerm.PreviousOwnerID)
		if peer {
			l.taintLeaseTokenLocked(leaseOwnerID)
		}
		l.lastLeaseOwnerDecision(peer, true)
		l.revokeLocalDeadlineLocked(leaseOwnerID)
	}
	staleResponse := l.generation != transitionGeneration || l.leaseOwnerID != leaseOwnerID || (wasLeader && !l.leader.Load())
	releaseNow := false
	if staleResponse && (acquired || mayHaveLanded) {
		releaseNow = !l.releaseAfterPendingLossLocked(leaseName, leaseOwnerID)
	}
	l.mu.Unlock()
	if releaseNow {
		if releaseErr := l.releaseLeaseToken(leaseName, leaseOwnerID); releaseErr != nil {
			slog.Warn("failed to release stale execution lease response", "lease", leaseName, "owner", leaseOwnerID, "err", releaseErr)
		}
	}
	if staleResponse {
		return false, true, false
	}
	if err != nil {
		l.mu.Lock()
		stale := l.leaseExpiredLocked(l.clock())
		steppedDown := stale && l.transitionToFollowerLocked()
		heldByThisEpoch := l.leader.Load() && l.leaseOwnerID == leaseOwnerID
		releaseNow := false
		if mayHaveLanded && !heldByThisEpoch {
			releaseNow = !l.releaseAfterPendingLossLocked(leaseName, leaseOwnerID)
		}
		l.mu.Unlock()
		if releaseNow {
			if releaseErr := l.releaseLeaseToken(leaseName, leaseOwnerID); releaseErr != nil {
				slog.Warn("failed to release timed-out execution lease call", "lease", leaseName, "owner", leaseOwnerID, "err", releaseErr)
			}
		}
		if steppedDown {
			slog.Warn("execution leadership lost after lease renewal errors", "lease", leaseName, "owner", leaseOwnerID)
		}
		slog.Warn("execution lease renewal failed", "lease", leaseName, "owner", leaseOwnerID, "err", err, "timed_out", callTimedOut, "connected", !errors.Is(err, storage.ErrSchedulerLeaseNotConnected), "call_timeout", callTimeout)
		// Stop contending further slots in this tick on any store error/timeout
		// so a store outage never multiplies per-tick wait across slots.
		return false, true, heldByThisEpoch
	}
	if !acquired {
		l.mu.Lock()
		decide := !wasLeader && (l.leadingRefusalPendingLocked() || l.lastOwnerOwn)
		refusalLeaseName := leaseName
		if l.lastLeadingLeaseName != "" {
			refusalLeaseName = l.lastLeadingLeaseName
		}
		l.mu.Unlock()
		peer, known := false, false
		if decide {
			peer, known = l.leaseHolderIsPeer(refusalLeaseName, callDeadline)
		}
		l.mu.Lock()
		steppedDown := l.transitionToFollowerLocked()
		if l.localDeadlineOwnerID == leaseOwnerID {
			l.localDeadlineRevoked = true
		}
		switch {
		case decide:
			l.lastLeaseOwnerDecision(peer, known)
		case wasLeader:
			l.lastOwnerOwn = false
		}
		l.mu.Unlock()
		if steppedDown {
			slog.Info("execution leadership relinquished to another replica", "lease", leaseName, "owner", leaseOwnerID)
		}
		return false, false, false
	}
	prevLeaseToCheck := ""
	if !wasLeader && !refusalBlocked {
		l.mu.Lock()
		if !l.leader.Load() && l.lastLeadingLeaseName != "" && l.lastLeadingLeaseName != leaseName && (l.leadingRefusalPendingLocked() || l.lastOwnerOwn) {
			prevLeaseToCheck = l.lastLeadingLeaseName
		}
		l.mu.Unlock()
	}
	var (
		prevPeer  bool
		prevKnown bool
	)
	if prevLeaseToCheck != "" {
		prevPeer, prevKnown = l.leaseHolderIsPeer(prevLeaseToCheck, callDeadline)
	}
	localLeaseDeadline := requestStartedAt.Add(l.ttl)
	_, generationAwareStore := l.store.(executionLeaseTermStore)
	if _, contextAware := l.store.(executionLeaseTermContextStore); contextAware {
		generationAwareStore = true
	}
	invalidGeneration := generationAwareStore && leaseTerm != nil && leaseTerm.Generation == 0
	if leaseTerm == nil || leaseTerm.OwnerID != leaseOwnerID || leaseTerm.ExpiresAt.IsZero() || invalidGeneration || !l.clock().Before(localLeaseDeadline) {
		l.mu.Lock()
		steppedDown := l.transitionToFollowerLocked()
		releaseNow := !l.releaseAfterPendingLossLocked(leaseName, leaseOwnerID)
		l.mu.Unlock()
		if releaseNow {
			_ = l.releaseLeaseToken(leaseName, leaseOwnerID)
		}
		if steppedDown {
			slog.Warn("execution leadership response arrived after the conservative local deadline", "lease", leaseName, "owner", leaseOwnerID)
		}
		return false, true, false
	}
	l.mu.Lock()
	stepDownUnverifiedPrev := prevLeaseToCheck != "" && !prevKnown && l.leadingRefusalPendingLocked()
	if prevKnown && prevPeer {
		if l.lastLeaseOwnerDecision(true, true) {
			refusalBlocked = true
		}
	}
	if followsAnotherTerm {
		steppedDown := l.transitionToFollowerLocked()
		releaseNow := !l.releaseAfterPendingLossLocked(leaseName, leaseOwnerID)
		termGeneration := l.durableGeneration
		l.mu.Unlock()
		if releaseNow {
			if releaseErr := l.releaseLeaseToken(leaseName, leaseOwnerID); releaseErr != nil {
				slog.Warn("failed to release an execution lease renewal that followed another term", "lease", leaseName, "owner", leaseOwnerID, "err", releaseErr)
			}
		}
		if steppedDown {
			slog.Warn("execution leadership lost: the lease expired in the database and another owner held it before this renewal", "lease", leaseName, "owner", leaseOwnerID,
				"generation", termGeneration, "renewed_generation", leaseTerm.Generation, "previous_owner", leaseTerm.PreviousOwnerID)
		}
		return false, true, false
	}
	if !wasLeader && (refusalBlocked || (l.contendGate != nil && !l.contendGate())) {
		l.refuseOwnLeaseTokenLocked(leaseOwnerID)
		releaseNow := !l.releaseAfterPendingLossLocked(leaseName, leaseOwnerID)
		l.mu.Unlock()
		if releaseNow {
			if releaseErr := l.releaseLeaseToken(leaseName, leaseOwnerID); releaseErr != nil {
				slog.Warn("failed to release an execution lease acquired while this replica may not contend", "lease", leaseName, "owner", leaseOwnerID, "err", releaseErr)
			}
		}
		slog.Warn("execution lease acquired while this replica may no longer contend; released it", "lease", leaseName, "owner", leaseOwnerID)
		return false, true, false
	}
	if !wasLeader && stepDownUnverifiedPrev {
		l.refuseOwnLeaseTokenLocked(leaseOwnerID)
		releaseNow := !l.releaseAfterPendingLossLocked(leaseName, leaseOwnerID)
		l.mu.Unlock()
		if releaseNow {
			if releaseErr := l.releaseLeaseToken(leaseName, leaseOwnerID); releaseErr != nil {
				slog.Warn("failed to release an execution lease acquired while prior slot holder check failed", "lease", leaseName, "owner", leaseOwnerID, "err", releaseErr)
			}
		}
		return false, true, false
	}
	if !wasLeader && l.maxSlots > 1 {
		l.setTargetSlotLocked(targetSlot)
	}
	fastForwarded := wasLeader && l.durableGeneration != 0 && leaseTerm.Generation > l.durableGeneration
	onFastForward := l.onFastForward
	fastForwardSlot := int(l.targetSlot.Load())
	acquiredLeadership := l.installLeaseTermLocked(leaseOwnerID, leaseTerm, localLeaseDeadline)
	l.mu.Unlock()
	if acquiredLeadership {
		slog.Info("execution leadership acquired", "lease", leaseName, "slot", targetSlot, "owner", leaseOwnerID)
	} else if fastForwarded && onFastForward != nil {
		go onFastForward(fastForwardSlot)
	}
	return true, true, false
}

// renewalFollowsAnotherTermLocked reports whether a renewal of this
// replica's current term, answered as acquired, did not continue that term:
// the store renews a row that still names the token in place (same
// generation, the token itself as the row's previous owner, on SQLite and
// PostgreSQL alike), and takes it over only once it expired in the database
// under another owner (generation advanced, that owner reported as the
// previous one). The token itself as the previous owner with the generation
// moved is an earlier takeover by this token whose answer was lost. A store
// that reports no generation (zero) or no previous owner is judged on what
// it does report. An HA-20 rotation installs its new term itself
// (rotateExecutionTerm), so the next renewal continues that one. Under
// scale-out a Q3 pool rebind may also advance the generation in place
// (inPlaceGenerationAdvanceLocked), which continues the term. l.mu must be
// held.
func (l *executionLeadership) renewalFollowsAnotherTermLocked(leaseOwnerID string, leaseTerm *storage.SchedulerLease) bool {
	if leaseTerm.PreviousOwnerKnown && leaseTerm.PreviousOwnerID != leaseOwnerID {
		return true
	}
	if l.durableGeneration == 0 || leaseTerm.Generation == 0 || leaseTerm.Generation == l.durableGeneration {
		return false
	}
	return !leaseTerm.PreviousOwnerKnown || !l.inPlaceGenerationAdvanceLocked(leaseTerm.Generation, leaseTerm.AcquiredAt)
}

// inPlaceGenerationAdvanceLocked reports whether the term's own row, found
// under the term's token at a generation above the term's, was advanced in
// place by a Q3 pool rebind (storage's rebind preparation; scale-out only):
// that UPDATE keeps the row's owner and acquired_at, while a takeover under
// the token, whose answer was lost, stamps a new acquired_at (it comes a
// database expiry or another controller's term after the term's own, far
// beyond the lease clock's resolution: microseconds on PostgreSQL, which
// worker slots and so Q3 advances require; milliseconds on SQLite). Without
// an acquired_at on both sides it is not one. The renewal
// (renewalFollowsAnotherTermLocked) and both in-memory adoptions
// (withFastForwardedPrimaryLease, syncFastForwardedLeaseGeneration) decide by
// it, so neither adoption can hide a takeover from the next renewal. A
// controller running without scale-out after a downgrade can still find a
// slot-0 Q3 advance made by an execution target update while worker slot
// leases remain (storage's rebind preparation); it steps down once and
// acquires afresh, the safe direction. l.mu must be held.
func (l *executionLeadership) inPlaceGenerationAdvanceLocked(generation uint64, acquiredAt time.Time) bool {
	if !l.scaleOutEnabled || l.durableGeneration == 0 || generation <= l.durableGeneration {
		return false
	}
	if acquiredAt.IsZero() || l.termAcquiredAt.IsZero() {
		return false
	}
	return acquiredAt.Equal(l.termAcquiredAt)
}

// withFastForwardedPrimaryLease runs fn while holding tickMu so Primary's in-memory
// durableGeneration is updated atomically with any Q3 slot-0 fast-forward commit.
// It adopts an in-place advance (inPlaceGenerationAdvanceLocked) whatever fn
// returned: a commit whose answer was lost still advanced the row, and slot 0's
// fenced writes would be refused until the next renewal. Any other moved
// generation is left for that renewal to judge.
func (l *executionLeadership) withFastForwardedPrimaryLease(ctx context.Context, fn func(ownerID string, generation uint64) error) error {
	if l == nil {
		return fn("", 0)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := lockMutexWithContext(ctx, &l.tickMu); err != nil {
		return err
	}
	defer l.tickMu.Unlock()
	l.mu.Lock()
	if !l.leader.Load() || l.pendingLoss > 0 || l.durableGeneration == 0 || l.leaseExpiredLocked(l.clock()) || l.targetSlot.Load() != 0 {
		l.mu.Unlock()
		return errNotExecutionLeader
	}
	ownerID := l.leaseOwnerID
	generation := l.durableGeneration
	leaseName := l.effectiveLeaseNameLocked()
	l.mu.Unlock()

	err := fn(ownerID, generation)
	if l.store != nil && leaseName != "" {
		if reader, ok := l.store.(interface {
			SchedulerLeaseStateContext(context.Context, string) (storage.SchedulerLeaseState, bool, error)
		}); ok {
			syncCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
			state, found, readErr := reader.SchedulerLeaseStateContext(syncCtx, leaseName)
			cancel()
			if readErr == nil && found && state.OwnerID == ownerID && state.Generation > generation {
				l.mu.Lock()
				if l.leader.Load() && l.leaseOwnerID == ownerID && l.inPlaceGenerationAdvanceLocked(state.Generation, state.AcquiredAt) {
					l.durableGeneration = state.Generation
				}
				l.mu.Unlock()
			}
		}
	}
	return err
}

// syncFastForwardedLeaseGeneration refreshes in-memory durableGeneration from the
// database when Q3 rebind fast-forwards an idle worker slot's generation in place.
// It adopts only an in-place advance (inPlaceGenerationAdvanceLocked); any
// other moved generation is left for the next renewal to judge. Without
// scale-out there is no Q3 advance to adopt, so it returns before tickMu: an
// admin's execution target edit or delete (dropPoolTargetsForCurrentSlot)
// then never delays a renewal, as before scale-out existed. Under scale-out
// its wait for tickMu and its lease read are each bounded (2 s): a sync that
// cannot get tickMu in time (a renewal or contention scan holds it) skips, and
// the next renewal judges the generation.
func (l *executionLeadership) syncFastForwardedLeaseGeneration(ctx context.Context) bool {
	if l == nil || l.store == nil || !l.scaleOutEnabled {
		return false
	}
	if ctx == nil {
		ctx = context.Background()
	}
	reader, ok := l.store.(interface {
		SchedulerLeaseStateContext(context.Context, string) (storage.SchedulerLeaseState, bool, error)
	})
	if !ok {
		return false
	}
	lockCtx, cancelLock := context.WithTimeout(ctx, 2*time.Second)
	lockErr := lockMutexWithContext(lockCtx, &l.tickMu)
	cancelLock()
	if lockErr != nil {
		return false
	}
	defer l.tickMu.Unlock()
	l.mu.Lock()
	if !l.leader.Load() || l.pendingLoss > 0 || l.durableGeneration == 0 {
		l.mu.Unlock()
		return false
	}
	ownerID := l.leaseOwnerID
	leaseName := l.effectiveLeaseNameLocked()
	prevGen := l.durableGeneration
	l.mu.Unlock()

	readCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	state, found, err := reader.SchedulerLeaseStateContext(readCtx, leaseName)
	cancel()
	if err != nil || !found || state.OwnerID != ownerID || state.Generation <= prevGen {
		return false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.leader.Load() && l.leaseOwnerID == ownerID && l.inPlaceGenerationAdvanceLocked(state.Generation, state.AcquiredAt) {
		l.durableGeneration = state.Generation
		return true
	}
	return false
}

// installLeaseTermLocked records a term the database confirmed for
// leaseOwnerID (an acquisition, a renewal, or a same-process term rotation)
// and, when this replica was not leading, opens a new leadership epoch: a
// fresh operation context, the leader bit, and the ordered acquire callback
// that clears reconciling and calls onAdmit. It makes leaseOwnerID the token
// the store's local-deadline provider treats as current, with the
// request-anchored localLeaseDeadline, so every older token of this process is
// refused locally from now on. It reports whether leadership was acquired.
// l.mu must be held.
func (l *executionLeadership) installLeaseTermLocked(leaseOwnerID string, leaseTerm *storage.SchedulerLease, localLeaseDeadline time.Time) bool {
	// Never derive freshness from response arrival. The returned term was read in
	// the acquisition transaction, but its database-clock timestamps are metadata
	// only; delayed delivery cannot extend the request-anchored local deadline.
	l.lastConfirmed = leaseTerm.UpdatedAt
	l.leaseExpiresAt = leaseTerm.ExpiresAt
	l.localLeaseDeadline = localLeaseDeadline
	l.localDeadlineLeaseName = l.effectiveLeaseNameLocked()
	l.localDeadlineOwnerID = leaseOwnerID
	l.localDeadlineAttempt, _ = l.ownLeaseAttemptLocked(leaseOwnerID)
	l.localDeadlineRevoked = false
	l.relinquished = false
	l.durableGeneration = leaseTerm.Generation
	l.termAcquiredAt = leaseTerm.AcquiredAt
	// The row names this replica's token now: the lease row's last owner is
	// its own, and no earlier token's predecessor matters any more.
	l.lastOwnerOwn = true
	l.lastLeadingLeaseName = l.effectiveLeaseNameLocked()
	l.taintedLeaseAttempts = nil
	if l.leader.Load() {
		return false
	}
	// A new leadership measures its link afresh: neither an earlier
	// leadership's renewals nor this acquisition count.
	l.renewalLatencies = [executionLeaseCallLatencySamples]time.Duration{}
	l.renewalLatencyNext = 0
	l.renewalCutElapsed = 0
	l.renewalDialFailed = false
	onAcquire := l.onAcquire
	if l.operationCancel != nil {
		l.operationCancel()
	}
	l.operationCtx, l.operationCancel = context.WithCancel(context.Background())
	l.reconciling.Store(onAcquire != nil)
	l.leader.Store(true)
	l.generation++
	acquireGeneration := l.generation
	if onAcquire != nil {
		acquireCallback := onAcquire
		onAcquire = func() {
			// The contend gate may have closed while this term waited for an
			// earlier term's loss cleanup (a step-down requested then found
			// the replica not admitted and did nothing): do not recover or
			// admit under it.
			l.mu.Lock()
			refused := l.generation == acquireGeneration && l.stepDownForClosedContendGateLocked()
			l.mu.Unlock()
			if refused {
				return
			}
			acquireCallback()
			var onAdmit func()
			l.mu.Lock()
			if l.generation == acquireGeneration && l.leader.Load() && !l.stepDownForClosedContendGateLocked() {
				l.reconciling.Store(false)
				onAdmit = l.onAdmit
			}
			l.mu.Unlock()
			if onAdmit != nil {
				onAdmit()
			}
		}
	}
	// The ordered worker keeps the potentially long reconcile off the lease
	// renewal goroutine while preserving transition order.
	l.enqueueLeadershipCallback(leadershipCallbackEvent{
		kind:       leadershipCallbackAcquire,
		generation: l.generation,
		fn:         onAcquire,
	})
	return true
}

func (l *executionLeadership) relinquish() {
	if l == nil {
		return
	}
	l.mu.Lock()
	l.transitionToFollowerLocked()
	l.lastOwnerOwn = false
	l.lastLeadingLeaseName = ""
	l.waitLeadershipCleanupLocked(true)
	l.mu.Unlock()
	// Serialize with a term change in flight (a same-process rotation or idle
	// release holds tickMu across its database call): it must finish, and
	// whatever token it leaves (a rotated token that committed after the
	// step-down above) be released, before this replica lets go of the lease.
	// The loss cleanup has already run, so this cannot wait behind the runner
	// lock a rotation holds while it waits for tickMu.
	l.tickMu.Lock()
	defer l.tickMu.Unlock()
	l.mu.Lock()
	// Releases queued by the step-down paths run on the callback worker after
	// loss cleanup; wait for them so none lands after relinquish returns.
	l.waitLeadershipCleanupLocked(false)
	leaseName := l.effectiveLeaseNameLocked()
	leaseOwnerID := l.leaseOwnerID
	// The local-deadline provider stays registered: from now on it refuses
	// every token of this process, so a late fenced write still carrying one
	// is refused before it locks the lease row a successor may hold. Set
	// before the release, so no such write slips in between.
	l.relinquished = true
	l.mu.Unlock()
	if err := l.releaseLeaseToken(leaseName, leaseOwnerID); err != nil {
		slog.Warn("failed to release execution leadership lease", "lease", leaseName, "owner", leaseOwnerID, "err", err)
	}
	if l.effectiveMaxSlots() > 1 {
		l.mu.Lock()
		if !l.leader.Load() && l.pendingLoss == 0 && l.pendingReleases == 0 {
			l.setTargetSlotLocked(0)
		}
		l.mu.Unlock()
	}
}

func (l *executionLeadership) SlotStepDownPending() bool {
	return l != nil && l.slotStepDownPending.Load()
}

// ReleaseSlotIfRetired steps down and releases the durable worker slot lease
// when holding slot >= 1 and shouldRelease(slot) returns true.
func (l *executionLeadership) ReleaseSlotIfRetired(shouldRelease func(slot int) bool) bool {
	if l == nil || shouldRelease == nil {
		return false
	}
	l.stepDownMu.Lock()
	defer l.stepDownMu.Unlock()
	slot := l.slot()
	if slot < 1 || !l.leader.Load() {
		return false
	}
	l.slotStepDownPending.Store(true)
	if !shouldRelease(slot) || l.slot() != slot || !l.leader.Load() {
		l.slotStepDownPending.Store(false)
		return false
	}
	l.relinquish()
	l.mu.Lock()
	if !l.leader.Load() && l.pendingLoss == 0 && l.pendingReleases == 0 {
		l.setTargetSlotLocked(0)
	}
	l.slotStepDownPending.Store(false)
	l.mu.Unlock()
	return true
}

// waitLeadershipCleanupLocked waits until no loss cleanup (when withLoss) and
// no queued token release is pending. l.mu must be held; it is released while
// waiting.
func (l *executionLeadership) waitLeadershipCleanupLocked(withLoss bool) {
	if l.lossDone == nil {
		l.lossDone = sync.NewCond(&l.mu)
	}
	for (withLoss && l.pendingLoss > 0) || l.pendingReleases > 0 {
		l.lossDone.Wait()
	}
}

// releaseTokenAfterLossLocked releases one exact owner token on the ordered
// callback worker, after any loss cleanup already queued (as
// relinquishAfterRecoveryFailure does): no other replica may take the lease
// before the old term's runtimes are torn down. relinquish waits for it.
// l.mu must be held.
func (l *executionLeadership) releaseTokenAfterLossLocked(leaseName, token string) {
	if token == "" {
		return
	}
	if strings.TrimSpace(leaseName) == "" {
		leaseName = l.effectiveLeaseNameLocked()
	}
	if _, ok := l.store.(executionLeaseReleaseStore); !ok {
		if _, ok := l.store.(executionLeaseReleaseContextStore); !ok {
			return
		}
	}
	l.pendingReleases++
	l.enqueueLeadershipCallback(leadershipCallbackEvent{
		kind: leadershipCallbackRelease,
		fn: func() {
			defer l.completeReleaseCallback()
			if err := l.releaseLeaseToken(leaseName, token); err != nil {
				slog.Warn("failed to release execution lease token", "lease", leaseName, "owner", token, "err", err)
			}
		},
	})
}

// releaseAfterPendingLossLocked queues the release of token behind loss
// cleanup that is still pending and reports true; with none pending it
// reports false, and the caller releases the token itself once l.mu is
// released. l.mu must be held.
func (l *executionLeadership) releaseAfterPendingLossLocked(leaseName, token string) bool {
	if l.pendingLoss == 0 {
		return false
	}
	l.releaseTokenAfterLossLocked(leaseName, token)
	return true
}

func (l *executionLeadership) completeReleaseCallback() {
	l.mu.Lock()
	if l.pendingReleases > 0 {
		l.pendingReleases--
	}
	if l.lossDone != nil {
		l.lossDone.Broadcast()
	}
	l.mu.Unlock()
}

// registerLocalLeaseDeadline lets the store bound this replica's fenced
// writes by its own lease deadline. It is idempotent; the provider then stays
// registered for the life of this leadership (relinquish keeps it, refusing).
func (l *executionLeadership) registerLocalLeaseDeadline() {
	store, ok := l.store.(executionLeaseLocalDeadlineStore)
	if !ok {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.unregisterLocalDeadline != nil {
		return
	}
	// The registry only stores the provider; it calls it later without its
	// own lock, so taking the registry lock under l.mu cannot deadlock.
	l.unregisterLocalDeadline = store.RegisterSchedulerLeaseLocalDeadline(l.localLeaseDeadlineRemaining)
}

// localLeaseDeadlineRemaining answers the store's question about one of this
// replica's execution lease tokens (storage.SchedulerLeaseLocalDeadline):
//   - the token of the latest successful acquisition or renewal: the time left
//     before its conservative local deadline less the fence headroom. A
//     voluntary step-down keeps that time, because the database still holds
//     the term until it is released and loss cleanup may write under it.
//     Once that time is used up the answer depends on whether the term has
//     ended locally: while this replica still leads under the token (a
//     renewal in flight can continue the same term) the store is told only
//     that the deadline is reached, and refuses the write retryably; once it
//     has stepped down, or moved to another token, the token is refused;
//   - a released token, an older token superseded by that acquisition, a
//     rotated token that never became current, and after relinquish every
//     token of this process: refused (storage.SchedulerLeaseTokenRefused).
//     The term for it has ended and can never be valid again;
//   - any other token (another replica's, or one of ours that never acquired
//     the lease): unknown, and the database check alone decides.
func (l *executionLeadership) localLeaseDeadlineRemaining(leaseName, ownerID string) (time.Duration, bool) {
	if l == nil || ownerID == "" {
		return 0, false
	}
	_, isExecLease := storage.ExecutionSlotForLeaseName(leaseName)
	now := l.clock()
	l.mu.Lock()
	defer l.mu.Unlock()
	attempt, own := l.ownLeaseAttemptLocked(ownerID)
	if own && l.relinquished {
		return storage.SchedulerLeaseTokenRefused, true
	}
	if leaseName != l.effectiveLeaseNameLocked() && !(isExecLease && own) {
		return 0, false
	}
	if own && attempt <= l.refusedLeaseAttemptsThrough {
		return storage.SchedulerLeaseTokenRefused, true
	}
	if l.localDeadlineOwnerID == "" || l.localLeaseDeadline.IsZero() {
		return 0, false
	}
	if own && attempt < l.localDeadlineAttempt {
		return storage.SchedulerLeaseTokenRefused, true
	}
	if ownerID == l.localDeadlineOwnerID {
		if l.localDeadlineRevoked || (l.localDeadlineLeaseName != "" && leaseName != l.localDeadlineLeaseName) {
			return storage.SchedulerLeaseTokenRefused, true
		}
		// Keep headroom before the deadline: a fenced transaction of this
		// replica that holds the lease row must end early enough for the
		// renewal queued behind it to land before the deadline (R-01).
		remaining := l.localLeaseDeadline.Sub(now) - l.fenceHeadroomLocked()
		if remaining > 0 {
			return remaining, true
		}
		if l.leader.Load() && l.pendingLoss == 0 && l.leaseOwnerID == ownerID {
			// At the deadline but the term goes on locally: not lost yet.
			return remaining, true
		}
		return storage.SchedulerLeaseTokenRefused, true
	}
	return 0, false
}

// refuseOwnLeaseTokenLocked makes the store refuse one of this process's
// tokens that never became the current term (a rotated token whose commit
// was ambiguous or whose answer came too late), and keeps nextLeaseOwnerIDLocked
// from minting it again. l.mu must be held.
func (l *executionLeadership) refuseOwnLeaseTokenLocked(ownerID string) {
	if ownerID == "" || ownerID == l.localDeadlineOwnerID {
		return
	}
	attempt, ok := l.ownLeaseAttemptLocked(ownerID)
	if !ok {
		return
	}
	l.refusedLeaseAttemptsThrough = max(l.refusedLeaseAttemptsThrough, attempt)
	l.leaseAttempt = max(l.leaseAttempt, attempt)
}

func (l *executionLeadership) fenceHeadroom() time.Duration {
	if l == nil {
		return defaultExecutionLeaseTTL / 10
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.fenceHeadroomLocked()
}

// fenceHeadroomLocked is how long before the local deadline this replica's
// fenced transactions stop: a tenth of the TTL (3 s by default).
func (l *executionLeadership) fenceHeadroomLocked() time.Duration {
	if l.ttl <= 0 {
		return defaultExecutionLeaseTTL / 10
	}
	return l.ttl / 10
}

// releaseLeaseToken expires one exact owner token, waiting for the store no
// longer than one TTL so a release behind a busy lease row or connection
// cannot wedge the renewal loop. Once released, the token is refused locally
// too, so a write still carrying it does not lock a successor's lease row.
func (l *executionLeadership) releaseLeaseToken(leaseName, ownerID string) error {
	if strings.TrimSpace(leaseName) == "" {
		leaseName = l.effectiveLeaseName()
	}
	defer func() {
		l.mu.Lock()
		if ownerID != "" && l.localDeadlineOwnerID == ownerID {
			l.localDeadlineRevoked = true
		}
		l.mu.Unlock()
	}()
	if store, ok := l.store.(executionLeaseReleaseContextStore); ok {
		timeout := l.ttl
		if timeout <= 0 {
			timeout = defaultExecutionLeaseTTL
		}
		// A connection opened for it gets the connect bound the last lease
		// call named (the store keeps it), as tick's dials do.
		ctx, cancel := context.WithTimeout(storage.WithSlotAwareLease(context.Background(), l.scaleOutEnabled), timeout)
		defer cancel()
		return store.ReleaseSchedulerLeaseContext(ctx, leaseName, ownerID)
	}
	if store, ok := l.store.(executionLeaseReleaseStore); ok {
		return store.ReleaseSchedulerLease(leaseName, ownerID)
	}
	return nil
}

// leaseHolderIsPeer reads which token the execution lease row names, waiting
// no later than deadline (what is left of the tick's budget for the attempt),
// and reports whether it counts as another controller's (peerLeaseOwnerLocked)
// and whether it could tell at all: a read that fails or has no time left, or
// finds no row, cannot. A store that cannot answer the question counts as a
// peer, as before the rule read the row. tickMu must be held, l.mu not.
func (l *executionLeadership) leaseHolderIsPeer(leaseName string, deadline time.Time) (peer, known bool) {
	store, ok := l.store.(executionLeaseHolderStore)
	if !ok {
		return true, true
	}
	if !time.Now().Before(deadline) {
		return false, false
	}
	// A connection opened for it gets the connect bound the tick's lease call
	// named (the store keeps the last one).
	ctx, cancel := context.WithDeadline(context.Background(), deadline)
	holder, found, err := store.SchedulerLeaseOwnerContext(ctx, leaseName)
	cancel()
	if err != nil {
		slog.Warn("could not read the execution lease holder to decide on a refusal of this controller's wrapping key seen while it led; deciding at the next attempt", "lease", leaseName, "err", err)
		return false, false
	}
	if !found {
		return false, false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.peerLeaseOwnerLocked(holder), true
}

// ownLeaseAttemptLocked parses the acquisition attempt out of an owner token
// minted by this process (nextLeaseOwnerIDLocked). l.mu must be held.
func (l *executionLeadership) ownLeaseAttemptLocked(ownerID string) (uint64, bool) {
	if l.processNonce == "" {
		return 0, false
	}
	prefix := l.ownerID + "/" + l.processNonce + "/"
	suffix, ok := strings.CutPrefix(ownerID, prefix)
	if !ok {
		return 0, false
	}
	attempt, err := strconv.ParseUint(suffix, 10, 64)
	if err != nil {
		return 0, false
	}
	return attempt, true
}

// leaseCallTimeoutLocked bounds one acquire or renew call. An acquisition is
// only useful within one TTL of being sent (tick discards a later response),
// and a renewal only before the current local deadline (the watchdog steps
// down then). A renewal sent just before the deadline still gets a short
// minimum window; if it lands after the watchdog has stepped down, tick
// releases it as a stale response.
//
// While the term leaves time for another attempt, one renewal attempt is
// bounded by renewAttemptTimeoutLocked instead of the whole remaining term.
// A renewal that hangs (a pooled connection left dead by a database failover
// that black-holes the old address) is then given up while the term goes on,
// the driver discards its connection, and Run retries a failed renewal on a
// short timer: on a fresh connection, or on another pooled one that answers
// a check first (the store checks a pooled connection that may have died
// with the attempt given up within the connect timeout before it is used,
// storage leaseConnector.checkPooled). Before this bound such a renewal took
// the whole term: it returned at the local deadline and the leader lost the
// lease although the database answered a fresh connection all along.
//
// A hung connection and a link that suddenly became slow look the same until
// an answer comes. An attempt given up therefore records how long it ran as
// a lower bound on the link's latency (recordRenewalAttemptLocked), and the
// next attempt's bound is at least four times that: with the defaults 20 s,
// more than the term has left after the retry delay, so the retry is the
// term's last attempt and gets all the remaining time. Both cases keep the
// term. A hung connection's retry runs on a fresh connection and is answered
// at once; that answer clears the lower bound, so the next renewal is bounded
// again and a later dead connection is cut too. A slow link's retry has the
// rest of the term (13 s with the defaults), but the connection the attempt
// given up ran on is gone (the driver closes a connection whose statement
// its context interrupted): the retry runs on the lease pool's other
// connection when the pool has one open and it answers the store's check,
// and otherwise has to open one, within the connect timeout (below). So a
// renewal that suddenly takes up to about 13 s keeps the term when the retry
// finds a pooled connection, or when a new connection opens within the
// connect timeout and the renewal still fits in what is left; a link on
// which opening a connection takes longer than that loses the term after a
// renewal is given up. (The pool's second connection is open only while
// lease calls have recently overlapped, so a leader usually has to dial.)
// Once a slow renewal completes, its latency keeps the bound at four times
// it, so a link slower than about 4 s gives every later renewal all of the
// term it has left, as the single unbounded renewal did. The cost: two hung
// attempts in a row lose the term unless it has room for a third attempt
// (with the defaults it has none); the store's check of the pooled
// connections keeps a second dead pooled connection from hanging the retry,
// at the cost of up to one connect timeout.
//
// The retry opens a connection, and after a failover that dial can hang too:
// a DNS answer still cached with the old address, or a virtual IP or Service
// endpoint not yet moved. With the rest of the term as its bound it would
// hang to the local deadline. A connection the store opens for a lease call
// is therefore bounded by the connect timeout (leaseConnectTimeoutLocked: the
// base attempt bound, 5 s with the defaults); a dial that runs past it fails
// with an error, not a cut, while the term goes on, and the next retry dials
// again (resolving the host name afresh). With the defaults and a host name
// with one address: given up at 15 s, retried at 17 s, that dial fails at
// 22 s, the renewal tick due at 20 s (pending meanwhile) dials again at once
// with 8 s left, and if that dial hangs too the retry at 29 s dials in the
// last second. The bound is per address (and per host name lookup): a DSN
// that lists several hosts, or a host name with several addresses, gives the
// dial the bound once for each address it tries, so an address that
// black-holes the dial does not keep the next one (the new primary) from
// being tried, and such a dial fails correspondingly later when every
// address hangs. Each dial tries the addresses in order, so while the first
// black-holes the next is reached only a bound into each dial: with two
// addresses, at about 22 s, again at about 27 s only if that try failed at
// once, and not by the retry at 29 s. The connect timeout is raised by
// completed renewals' latency, and after an attempt given up to at least how
// long it ran until a dial fails, never to four times it: an attempt given
// up may have hung rather than been slow, and the term's last attempt must
// keep time to dial again.
//
// The attempt bound never costs a renewal that legitimately waits for the
// lease row's lock (HA-19). A fenced transaction that can hold that lock is
// ended at its writer's local deadline less the fence headroom
// (fenceHeadroomLocked), by the client and by the server-side limits the
// fence sets, and a writer past it is refused before it locks the row. This
// leader's own fenced transactions therefore end a headroom before its
// deadline; a deposed replica's ended before its lease expired in the
// database, so before this term began (one that froze holding the lock is
// what the takeover eviction is for). The PostgreSQL lease statement's own
// lock_timeout follows each attempt's deadline (postgresLeaseLockBudget), so
// a renewal attempt given up does not stay queued for the row either. The
// term's final headroom is then free of this leader's fenced lock holders.
// An attempt whose bounded end would not leave the retry delay before that
// window (remaining at most the attempt bound + the retry delay + the
// headroom) is the term's last one and gets all the remaining time, so an
// attempt is waiting for the row through that window and lands in it, as the
// single unbounded renewal did before. On PostgreSQL an attempt's wait for
// the lock is normally ended by the server, not cut: the statement's
// lock_timeout is the time the attempt has left less max(100 ms, a tenth of
// it), so the wait fails with lock_not_available, an error that records
// nothing, and the retry has the same bound. Only where the link's round
// trip exceeds that margin does the attempt's deadline come first; such an
// attempt is cut and raises the next bound like any other, which only makes
// the retry the last attempt sooner. The database reports a completed
// renewal's lock wait (storage.SchedulerLease.LockWait), which is kept out of
// its latency sample, so a lock wait does not keep later renewals' bound
// raised. An attempt that gave up and queued again lost its place in the
// lock queue, but what it waited behind cannot outlast the window either.
// l.mu must be held.
func (l *executionLeadership) leaseCallTimeoutLocked(wasLeader bool, requestStartedAt time.Time) time.Duration {
	timeout := l.ttl
	if timeout <= 0 {
		timeout = defaultExecutionLeaseTTL
	}
	if !wasLeader || l.localLeaseDeadline.IsZero() {
		return timeout
	}
	floor := min(timeout, minExecutionLeaseCallTimeout)
	remaining := min(l.localLeaseDeadline.Sub(requestStartedAt), timeout)
	attempt := l.renewAttemptTimeoutLocked(timeout, floor)
	if remaining > attempt+l.renewRetryInterval()+l.fenceHeadroomLocked() {
		return attempt
	}
	return max(remaining, floor)
}

// renewAttemptTimeoutLocked is the bound of one renewal attempt that is not
// the term's last (leaseCallTimeoutLocked): a sixth of the TTL, at least the
// minimum call timeout, at least four times the slowest of the recent
// completed renewals, so a slow but working link, whose retry also has to
// open a connection, is not cut short, and at least four times how long an
// attempt given up since the last completed renewal ran. ttl and floor are
// leaseCallTimeoutLocked's. l.mu must be held.
func (l *executionLeadership) renewAttemptTimeoutLocked(ttl, floor time.Duration) time.Duration {
	return max(l.completedRenewalBoundLocked(ttl, floor), executionLeaseRenewAttemptLatencyFactor*l.renewalCutElapsed)
}

// completedRenewalBoundLocked is renewAttemptTimeoutLocked without the lower
// bound left by attempts given up: a sixth of the TTL, at least floor, at
// least four times the slowest of the recent completed renewals. l.mu must
// be held.
func (l *executionLeadership) completedRenewalBoundLocked(ttl, floor time.Duration) time.Duration {
	attempt := max(ttl/executionLeaseRenewAttemptDivisor, floor)
	for _, latency := range l.renewalLatencies {
		attempt = max(attempt, executionLeaseRenewAttemptLatencyFactor*latency)
	}
	return attempt
}

// leaseConnectTimeoutLocked bounds each address a connection the store opens
// for one lease call tries (storage.WithSchedulerLeaseConnectTimeout),
// whatever the call's own bound; the store also gives a pooled connection
// that may have died with an attempt given up that long to answer before
// the call uses it. A leader's renewal gets the base renewal attempt bound,
// raised by completed renewals' latency (a slow link known to work, where
// opening a connection takes longer too), and after an attempt given up to
// at least how long that attempt ran, unless a renewal attempt since the last
// completed one failed opening a connection (renewalDialFailed: dials hang,
// and the retries have to dial again within the term). In practice an
// attempt given up ran only as long as its own bound, which is this same
// base, so that raise rarely changes anything: a leader with one pooled lease
// connection on a database slower to open a connection than the bound, or at
// max_connections, loses its term after one cut (a documented limit). It is
// never raised to four times an attempt given up, as the
// attempt bound is (leaseCallTimeoutLocked), which would leave the term's
// last attempt no time for a second dial. The samples are those of the
// current or last leadership (a new one starts without any). An acquisition (leading false) has no term to keep and gets
// the store's default, which leaves room for a DNS lookup's second try; its
// call (tick) asks the store to lower that per address so every address fits
// within the call (storage.WithSchedulerLeaseConnectWithinDeadline). The
// store keeps the last bound named for the dials that name none (a release,
// a holder read, database/sql's background opener). l.mu must be held.
func (l *executionLeadership) leaseConnectTimeoutLocked(leading bool) time.Duration {
	if !leading {
		return storage.DefaultSchedulerLeaseConnectTimeout
	}
	ttl := l.ttl
	if ttl <= 0 {
		ttl = defaultExecutionLeaseTTL
	}
	bound := l.completedRenewalBoundLocked(ttl, min(ttl, minExecutionLeaseCallTimeout))
	if !l.renewalDialFailed {
		bound = max(bound, l.renewalCutElapsed)
	}
	return bound
}

// recordRenewalAttemptLocked records one renewal attempt of the current
// leadership for renewAttemptTimeoutLocked. A completed one (answered without
// an error) is a latency sample, less the wait for the lease row's lock the
// database reported (lockWait), and clears the lower bound left by attempts
// given up before it, because the link has answered: a fast answer after a
// cut means the cut attempt hung on a dead connection, and a slow one is
// itself the sample. One given up at its bound (cut) raises that lower bound
// to how long it ran. An attempt that failed with an error measures nothing.
// l.mu must be held.
func (l *executionLeadership) recordRenewalAttemptLocked(elapsed time.Duration, completed, cut bool, lockWait time.Duration) {
	switch {
	case completed:
		l.renewalLatencies[l.renewalLatencyNext] = max(elapsed-max(lockWait, 0), 0)
		l.renewalLatencyNext = (l.renewalLatencyNext + 1) % len(l.renewalLatencies)
		l.renewalCutElapsed = 0
		l.renewalDialFailed = false
	case cut:
		l.renewalCutElapsed = max(l.renewalCutElapsed, elapsed)
	}
}

// executionFenceToken returns the durable lease token for the current epoch.
// It deliberately includes the acquire-time reconciliation window: recovery
// owns the lease and may perform fenced repairs before public admission opens.
func (l *executionLeadership) executionFenceToken() string {
	token, _ := l.executionLeaseTerm()
	return token
}

// executionLeaseTerm snapshots the exact durable owner token and monotonic
// generation under one lock so callers cannot combine values from two terms.
func (l *executionLeadership) executionLeaseTerm() (string, uint64) {
	_, ownerID, gen := l.executionLeaseTermWithName()
	return ownerID, gen
}

// executionLeaseSlotAndTermWithName snapshots the held slot with its exact
// term under one lock. A non-holder gets noExecutionSlot (0 with one slot)
// and an empty term.
func (l *executionLeadership) executionLeaseSlotAndTermWithName() (int, string, string, uint64) {
	if l == nil {
		return 0, "", "", 0
	}
	noSlot := 0
	if l.effectiveMaxSlots() > 1 {
		noSlot = noExecutionSlot
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.leader.Load() || l.pendingLoss > 0 || l.leaseOwnerID == "" {
		return noSlot, "", "", 0
	}
	if l.leaseExpiredLocked(l.clock()) {
		l.transitionToFollowerLocked()
		return noSlot, "", "", 0
	}
	leaseName := l.effectiveLeaseNameLocked()
	slot, ok := storage.ExecutionSlotForLeaseName(leaseName)
	if !ok {
		slot = 0
	}
	return slot, leaseName, l.leaseOwnerID, l.durableGeneration
}

func (l *executionLeadership) executionLeaseTermWithName() (string, string, uint64) {
	if l == nil {
		return "", "", 0
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.leader.Load() || l.pendingLoss > 0 || l.leaseOwnerID == "" {
		return "", "", 0
	}
	if l.leaseExpiredLocked(l.clock()) {
		l.transitionToFollowerLocked()
		return "", "", 0
	}
	return l.effectiveLeaseNameLocked(), l.leaseOwnerID, l.durableGeneration
}

func (l *executionLeadership) executionGeneratorClaim() (uint64, string, time.Time, bool) {
	if l == nil {
		return 0, "", time.Time{}, true
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.clock()
	if !l.leader.Load() || l.pendingLoss > 0 || l.durableGeneration == 0 || l.leaseExpiredLocked(now) {
		return 0, "", time.Time{}, false
	}
	if !now.Before(l.localLeaseDeadline) {
		return 0, "", time.Time{}, false
	}
	return l.durableGeneration, l.leaseOwnerID, l.localLeaseDeadline, true
}

func (l *executionLeadership) leaseExpiredLocked(now time.Time) bool {
	if !l.localLeaseDeadline.IsZero() {
		return !now.Before(l.localLeaseDeadline)
	}
	return !l.lastConfirmed.IsZero() && now.Sub(l.lastConfirmed) >= l.ttl
}

// sameStoreInstance reports whether two persistence interfaces wrap the same
// concrete pointer. Durable fencing is enabled only in that configuration so a
// lease check and the protected write share one database transaction. This is
// the production server shape; tests may intentionally use an independent fake
// lease store.
func sameStoreInstance(left, right any) bool {
	if left == nil || right == nil {
		return false
	}
	lv := reflect.ValueOf(left)
	rv := reflect.ValueOf(right)
	return lv.Kind() == reflect.Pointer && rv.Kind() == reflect.Pointer && lv.Type() == rv.Type() && lv.Pointer() == rv.Pointer()
}

// transitionToFollowerLocked records a leadership loss and enqueues its
// cleanup callback in generation order. l.mu must be held by the caller.
func (l *executionLeadership) transitionToFollowerLocked() bool {
	if !l.leader.Load() {
		return false
	}
	l.leader.Store(false)
	l.reconciling.Store(false)
	if l.operationCancel != nil {
		// Cancel object-store publication/deletion synchronously with admission
		// closing. A stale leader must not finish an in-flight catalog or outbox
		// commit after another replica can acquire the lease.
		l.operationCancel()
	}
	l.generation++
	l.pendingLoss++
	// The term that ends here: every step-down runs before a new term is
	// installed (rotateExecutionTerm steps down before it installs the
	// rotated one), so durableGeneration still names it.
	var lossCleanup func()
	if onLoss, lostGeneration := l.onLoss, l.durableGeneration; onLoss != nil {
		lossCleanup = func() { onLoss(lostGeneration) }
	}
	l.enqueueLeadershipCallback(leadershipCallbackEvent{
		kind:       leadershipCallbackLoss,
		generation: l.generation,
		fn:         lossCleanup,
	})
	return true
}

// operationContext combines caller cancellation with the current leadership
// epoch and snapshots its durable lease term into the returned context. The
// epoch is cancelled synchronously on lease loss and never reused on
// reacquisition, so an old operation cannot resume under a newer lease.
func (l *executionLeadership) operationContext(parent context.Context) (context.Context, context.CancelFunc) {
	if parent == nil {
		parent = context.Background()
	}
	if l == nil {
		return context.WithCancel(parent)
	}
	l.mu.Lock()
	if l.leader.Load() && l.pendingLoss == 0 && (l.operationCtx == nil || l.operationCtx.Err() != nil) {
		// Some recovery/bootstrap paths install an already-confirmed leadership
		// state before Run begins. Materialize the epoch lazily so those operations
		// still receive the same lease-loss cancellation semantics.
		l.operationCtx, l.operationCancel = context.WithCancel(context.Background())
	}
	epoch := l.operationCtx
	active := l.leader.Load() && l.pendingLoss == 0 && epoch != nil
	term := executionLeaseTerm{
		ownerID:    l.leaseOwnerID,
		generation: l.durableGeneration,
	}
	l.mu.Unlock()
	ctx, cancel := context.WithCancel(parent)
	// Bind the exact durable term captured with this leadership epoch. Replay
	// completion hooks may run long after their request returned and must never
	// adopt a newer term if this process loses and later reacquires leadership.
	ctx = context.WithValue(ctx, executionLeaseTermContextKey{}, term)
	if !active {
		cancel()
		return ctx, cancel
	}
	// AfterFunc cancels ctx on its own goroutine, so ctx.Err() can lag lease
	// loss. Keep the epoch itself for state that must stop the moment the
	// lease is lost; see executionContextExpired.
	ctx = context.WithValue(ctx, executionEpochContextKey{}, epoch)
	stop := context.AfterFunc(epoch, cancel)
	return ctx, func() {
		stop()
		cancel()
	}
}

type executionEpochContextKey struct{}

// executionContextExpired reports whether ctx or the leadership epoch it was
// bound to has ended. Unlike ctx.Err(), it observes lease loss synchronously:
// relinquish cancels the epoch before returning, while ctx follows it from an
// AfterFunc goroutine.
func executionContextExpired(ctx context.Context) bool {
	if ctx.Err() != nil {
		return true
	}
	epoch, ok := ctx.Value(executionEpochContextKey{}).(context.Context)
	return ok && epoch.Err() != nil
}

// triggerReconcile schedules the acquire-time reconcile, ensuring at most one
// runs at a time. If one is already in flight, the request is coalesced: the
// running worker re-runs onAcquire once it finishes, so a takeover that happens
// while a prior reconcile is still executing is never left unreconciled.
func (l *executionLeadership) triggerReconcile(onAcquire func()) {
	if onAcquire == nil {
		return
	}
	l.enqueueLeadershipCallback(leadershipCallbackEvent{
		kind: leadershipCallbackAcquire,
		fn:   onAcquire,
	})
}

// enqueueLeadershipCallback appends a transition callback to the single
// ordered worker. State transitions invoke this while holding l.mu, which makes
// queue insertion follow generation assignment exactly; the worker never holds
// callbackMu while invoking callbacks or consulting leadership state.
func (l *executionLeadership) enqueueLeadershipCallback(event leadershipCallbackEvent) {
	// Loss events must be queued even without a registered callback: their
	// completion releases the admission gate established by the transition.
	if event.fn == nil && event.kind != leadershipCallbackLoss {
		return
	}
	l.callbackMu.Lock()
	if event.kind == leadershipCallbackAcquire && len(l.callbackQueue) > 0 && l.callbackQueue[len(l.callbackQueue)-1].kind == leadershipCallbackAcquire {
		// Keep only the newest of consecutive pending acquire callbacks. A loss
		// event is an ordering barrier and is never crossed by coalescing.
		l.callbackQueue[len(l.callbackQueue)-1] = event
		l.callbackMu.Unlock()
		return
	}
	l.callbackQueue = append(l.callbackQueue, event)
	if l.callbackRunning {
		l.callbackMu.Unlock()
		return
	}
	l.callbackRunning = true
	l.callbackMu.Unlock()

	go func() {
		for {
			l.callbackMu.Lock()
			if len(l.callbackQueue) == 0 {
				l.callbackRunning = false
				l.callbackMu.Unlock()
				return
			}
			event := l.callbackQueue[0]
			l.callbackQueue = l.callbackQueue[1:]
			l.callbackMu.Unlock()

			if event.kind == leadershipCallbackLoss {
				l.invokeLossCallback(event)
				continue
			}
			if event.kind == leadershipCallbackRelease {
				if panicValue := invokeLeadershipCallback(event.fn); panicValue != nil {
					slog.Error("execution leadership release callback panicked", "panic", panicValue)
				}
				continue
			}
			if l.shouldRunLeadershipCallback(event) {
				if panicValue := invokeLeadershipCallback(event.fn); panicValue != nil {
					slog.Error("execution leadership acquire callback panicked", "generation", event.generation, "panic", panicValue)
					l.failAcquireCallback(event)
				}
			}
		}
	}()
}

// invokeLossCallback guarantees that the admission gate is released even when
// cleanup code panics. Panics in an asynchronous callback must not terminate the
// controller process or wedge relinquish forever.
func (l *executionLeadership) invokeLossCallback(event leadershipCallbackEvent) {
	defer l.completeLossCallback()
	if panicValue := invokeLeadershipCallback(event.fn); panicValue != nil {
		slog.Error("execution leadership loss callback panicked", "generation", event.generation, "panic", panicValue)
	}
}

func invokeLeadershipCallback(fn func()) (panicValue any) {
	if fn == nil {
		return nil
	}
	defer func() {
		panicValue = recover()
	}()
	fn()
	return nil
}

// failAcquireCallback keeps public admission closed after failed recovery,
// cancels the epoch, and relinquishes the exact durable token so another
// replica (or a later tick here) can retry recovery under a new acquisition
// generation. As in relinquishAfterRecoveryFailure, the loss cleanup the
// step-down queues runs first and the token is released after it (HA-14): no
// other replica may lead while this one's runtimes are still being torn down.
// This replica then does not contend for executionRecoveryCooldown, so a
// recovery that panics on its data does not bounce the lease between
// replicas (R-04).
func (l *executionLeadership) failAcquireCallback(event leadershipCallbackEvent) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.leader.Load() || (event.generation != 0 && l.generation != event.generation) {
		return
	}
	leaseName := l.effectiveLeaseNameLocked()
	leaseOwnerID := l.leaseOwnerID
	l.acquireNotBefore = l.clock().Add(executionRecoveryCooldown)
	l.transitionToFollowerLocked()
	l.releaseTokenAfterLossLocked(leaseName, leaseOwnerID)
}

// relinquishAfterRecoveryFailure steps down voluntarily when acquire-time
// recovery cannot complete, so another replica can try. Loss cleanup runs
// first (it decides which runs are handed off rather than stopped), then the
// exact durable token is released for an immediate takeover. This replica does
// not contend again until cooldown has passed. It reports whether it stepped
// down. It is safe to call from the acquire callback: both follow-up events
// run on the ordered worker after the callback returns.
func (l *executionLeadership) relinquishAfterRecoveryFailure(cooldown time.Duration) bool {
	if l == nil {
		return false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.leader.Load() {
		return false
	}
	leaseName := l.effectiveLeaseNameLocked()
	leaseOwnerID := l.leaseOwnerID
	l.acquireNotBefore = l.clock().Add(cooldown)
	l.transitionToFollowerLocked()
	l.releaseTokenAfterLossLocked(leaseName, leaseOwnerID)
	return true
}

// shouldRunLeadershipCallback drops acquire callbacks superseded before they
// begin. Loss cleanup is never dropped: even after reacquisition it must run
// before the newer acquire callback can reconcile live work safely. Generation
// zero is reserved for direct triggerReconcile calls in tests; those bypass the
// leader-generation check but still respect the pending-loss admission gate.
func (l *executionLeadership) shouldRunLeadershipCallback(event leadershipCallbackEvent) bool {
	if event.kind != leadershipCallbackAcquire {
		return true
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.pendingLoss > 0 {
		return false
	}
	if event.generation == 0 {
		return true
	}
	return l.leader.Load() && l.generation == event.generation
}

// completeLossCallback opens admission only after one queued/running cleanup
// has fully returned. The internal leader bit may already be true because tick
// must keep renewing a reacquired lease while cleanup drains.
func (l *executionLeadership) completeLossCallback() {
	l.mu.Lock()
	if l.pendingLoss > 0 {
		l.pendingLoss--
	}
	if l.pendingLoss == 0 && !l.reconciling.Load() {
		// Admission would open now for a term reacquired while the cleanup
		// drained; the contend gate may have closed meanwhile. (A term still
		// reconciling is checked by its acquire callback instead.)
		l.stepDownForClosedContendGateLocked()
	}
	if l.lossDone != nil {
		l.lossDone.Broadcast()
	}
	l.mu.Unlock()
}

// stepDownForClosedContendGateLocked steps down a leading replica whose
// contend gate has closed, as relinquishAfterRecoveryFailure does: loss
// cleanup first, then the exact token is released. It reports whether it
// stepped down. It runs where admission is about to open (after loss cleanup,
// around the acquire callback), the window in which a step-down requested by
// the gate's owner found the replica not admitted and did nothing. l.mu must
// be held.
func (l *executionLeadership) stepDownForClosedContendGateLocked() bool {
	if !l.leader.Load() || l.contendGate == nil || l.contendGate() {
		return false
	}
	leaseName := l.effectiveLeaseNameLocked()
	leaseOwnerID := l.leaseOwnerID
	l.transitionToFollowerLocked()
	l.releaseTokenAfterLossLocked(leaseName, leaseOwnerID)
	slog.Warn("execution leadership stepped down before admission: this replica may no longer contend", "lease", leaseName, "owner", leaseOwnerID)
	return true
}
