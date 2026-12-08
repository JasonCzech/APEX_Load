package api

import (
	"context"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

// HA-13 (HA/failover audit 2026-11-27): every replica names the execution
// lease's holder and generation, read from the lease store, in
// GET /api/v1/system/execution-readiness and in the Prometheus metrics.

const (
	// executionLeaseObservationTimeout bounds one read of the lease row, so
	// an unreachable store delays an execution-readiness answer at most this
	// long and never changes its status.
	executionLeaseObservationTimeout = 500 * time.Millisecond
	// executionLeaseObservationMaxAge is how long one read answers every
	// caller (load balancer checks, probes, scrapes), failed reads included.
	executionLeaseObservationMaxAge = time.Second
)

// Values of ExecutionLeaseObservation.State.
const (
	executionLeaseStateHeld        = "held"
	executionLeaseStateExpired     = "expired"
	executionLeaseStateAbsent      = "absent"
	executionLeaseStateUnavailable = "unavailable"
)

// executionLeaseStateStore reads the execution lease row without locking it
// (storage.SQLiteStore.SchedulerLeaseStateContext).
type executionLeaseStateStore interface {
	SchedulerLeaseStateContext(ctx context.Context, name string) (storage.SchedulerLeaseState, bool, error)
}

// ExecutionLeaseObservation is the execution lease as the lease store records
// it, seen from the replica that answers. It names the holder by its
// controller identity (APEXLOAD_CONTROLLER_ID, or the host name and an
// instance ID), never by the owner token that fences its writes.
type ExecutionLeaseObservation struct {
	// State is held (an unexpired holder), expired (the last holder's term
	// ended or lapsed and no controller holds it yet), absent (no controller
	// has ever held it) or unavailable (the lease store could not be read).
	State string `json:"state"`
	// Holder is the controller identity of the holder (State held), or of
	// the last holder (State expired). Authenticated callers only.
	Holder string `json:"holder,omitempty"`
	// HolderIsSelf reports whether that holder is this controller process
	// (State held or expired). Authenticated callers only.
	HolderIsSelf *bool `json:"holder_is_self,omitempty"`
	// Generation is the lease's monotonic generation: the holder's term, or
	// the last term while expired.
	Generation uint64 `json:"generation,omitempty"`
	// AcquiredAt and ExpiresAt bound the holder's term. Authenticated
	// callers only.
	AcquiredAt *time.Time `json:"acquired_at,omitempty"`
	ExpiresAt  *time.Time `json:"expires_at,omitempty"`
	// ObservedAt is when the lease row was read (reads are shared for up to
	// a second).
	ObservedAt time.Time `json:"observed_at"`
	// ownerToken is the full durable scheduler_leases.owner_id for exact holder
	// fencing checks within this controller process.
	ownerToken string
}

type leaseObservationCall struct {
	done chan struct{}
	obs  ExecutionLeaseObservation
}

// executionLeaseObserver shares one bounded lease read among the callers of
// one second, so a store outage costs every caller at most one read's
// timeout and the store at most one read a second.
type executionLeaseObserver struct {
	mu        sync.Mutex
	leaseName string
	last      ExecutionLeaseObservation
	readAt    time.Time
	valid     bool
	seq       uint64
	inflight  map[string]*leaseObservationCall
}

// observeExecutionLease reports the execution lease as the lease store records
// it, or nil when HA execution leadership is off.
func (s *Server) observeExecutionLease() *ExecutionLeaseObservation {
	return s.observeExecutionLeaseForSlot(0)
}

func (s *Server) executionLeaseObserverForSlot(slot int) *executionLeaseObserver {
	if s == nil {
		return nil
	}
	if slot <= 0 {
		return &s.executionLeaseView
	}
	s.executionLeaseViewsMu.Lock()
	defer s.executionLeaseViewsMu.Unlock()
	if s.executionLeaseViews == nil {
		s.executionLeaseViews = make(map[int]*executionLeaseObserver)
	}
	obs, ok := s.executionLeaseViews[slot]
	if !ok {
		obs = &executionLeaseObserver{}
		s.executionLeaseViews[slot] = obs
	}
	return obs
}

func (s *Server) observeExecutionLeaseForSlotWithFresh(slot int, forceFresh bool) *ExecutionLeaseObservation {
	if s == nil || s.leadership == nil || slot < 0 {
		return nil
	}
	leaseName, err := storage.ExecutionLeaseNameForSlot(slot)
	if err != nil {
		return nil
	}
	observer := s.executionLeaseObserverForSlot(slot)
	if observer == nil {
		return nil
	}
	var observation ExecutionLeaseObservation
	if forceFresh {
		observation = observer.observeLeaseFresh(s.leadership, leaseName)
	} else {
		observation = observer.observeLease(s.leadership, leaseName)
	}
	return &observation
}

func (s *Server) observeExecutionLeaseForSlot(slot int) *ExecutionLeaseObservation {
	return s.observeExecutionLeaseForSlotWithFresh(slot, false)
}

func (s *Server) observeExecutionLeaseForSlotFresh(slot int) *ExecutionLeaseObservation {
	return s.observeExecutionLeaseForSlotWithFresh(slot, true)
}

func (s *Server) invalidateExecutionLeaseForSlot(slot int) {
	if s == nil || slot < 0 {
		return
	}
	if observer := s.executionLeaseObserverForSlot(slot); observer != nil {
		observer.invalidate()
	}
}

func (s *Server) slotHasLiveHolder(slot int) bool {
	obs := s.observeExecutionLeaseForSlot(slot)
	return obs != nil && obs.State == executionLeaseStateHeld
}

func (s *Server) slotHasLiveHolderFresh(slot int) bool {
	obs := s.observeExecutionLeaseForSlotFresh(slot)
	return obs != nil && obs.State == executionLeaseStateHeld
}

func (o *executionLeaseObserver) observe(l *executionLeadership) ExecutionLeaseObservation {
	leaseName := storage.ExecutionLeaseName
	if l != nil {
		leaseName = l.effectiveLeaseName()
	}
	return o.observeLease(l, leaseName)
}

func (o *executionLeaseObserver) invalidate() {
	if o == nil {
		return
	}
	o.mu.Lock()
	o.valid = false
	o.seq++
	o.mu.Unlock()
}

func (o *executionLeaseObserver) observeLease(l *executionLeadership, leaseName string) ExecutionLeaseObservation {
	return o.observeLeaseWithFresh(l, leaseName, false)
}

func (o *executionLeaseObserver) observeLeaseFresh(l *executionLeadership, leaseName string) ExecutionLeaseObservation {
	return o.observeLeaseWithFresh(l, leaseName, true)
}

func (o *executionLeaseObserver) observeLeaseWithFresh(l *executionLeadership, leaseName string, forceFresh bool) ExecutionLeaseObservation {
	o.mu.Lock()
	if !forceFresh && o.valid && (o.leaseName == "" || o.leaseName == leaseName) && time.Since(o.readAt) < executionLeaseObservationMaxAge {
		obs := o.last
		o.mu.Unlock()
		return obs
	}
	if o.inflight == nil {
		o.inflight = make(map[string]*leaseObservationCall)
	}
	if call, ok := o.inflight[leaseName]; ok {
		o.mu.Unlock()
		<-call.done
		return call.obs
	}
	startSeq := o.seq
	call := &leaseObservationCall{done: make(chan struct{})}
	o.inflight[leaseName] = call
	o.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), executionLeaseObservationTimeout)
	obs := l.observeLeaseForName(ctx, leaseName)
	cancel()

	o.mu.Lock()
	call.obs = obs
	if o.seq == startSeq {
		o.last = obs
		o.leaseName = leaseName
		o.readAt = time.Now()
		o.valid = true
	}
	delete(o.inflight, leaseName)
	close(call.done)
	o.mu.Unlock()
	return obs
}

// observeLease reads the execution lease row, bounded by ctx. A store that
// cannot be read, or cannot answer the question, is reported unavailable.
func (l *executionLeadership) observeLease(ctx context.Context) ExecutionLeaseObservation {
	return l.observeLeaseForName(ctx, l.effectiveLeaseName())
}

func (l *executionLeadership) observeLeaseForName(ctx context.Context, leaseName string) ExecutionLeaseObservation {
	observation := ExecutionLeaseObservation{State: executionLeaseStateUnavailable, ObservedAt: time.Now().UTC()}
	if l == nil {
		return observation
	}
	store, ok := l.store.(executionLeaseStateStore)
	if !ok {
		return observation
	}
	row, found, err := store.SchedulerLeaseStateContext(ctx, leaseName)
	if err != nil {
		slog.Debug("could not read the execution lease to report its holder", "err", err)
		return observation
	}
	if !found {
		observation.State = executionLeaseStateAbsent
		return observation
	}
	observation.State = executionLeaseStateHeld
	if row.Expired {
		observation.State = executionLeaseStateExpired
	}
	observation.Holder = executionLeaseHolderIdentity(row.OwnerID)
	observation.ownerToken = strings.TrimSpace(row.OwnerID)
	observation.Generation = row.Generation
	if !row.AcquiredAt.IsZero() {
		acquiredAt := row.AcquiredAt
		observation.AcquiredAt = &acquiredAt
	}
	if !row.ExpiresAt.IsZero() {
		expiresAt := row.ExpiresAt
		observation.ExpiresAt = &expiresAt
	}
	l.mu.Lock()
	_, self := l.ownLeaseAttemptLocked(row.OwnerID)
	l.mu.Unlock()
	observation.HolderIsSelf = &self
	return observation
}

// holderIsSelf is HolderIsSelf, false when it is not known.
func (o ExecutionLeaseObservation) holderIsSelf() bool {
	return o.HolderIsSelf != nil && *o.HolderIsSelf
}

// withoutHolder is the observation an unauthenticated caller sees: its state,
// generation and read time, without the holder's identity or term times.
func (o ExecutionLeaseObservation) withoutHolder() ExecutionLeaseObservation {
	o.Holder = ""
	o.HolderIsSelf = nil
	o.AcquiredAt = nil
	o.ExpiresAt = nil
	o.ownerToken = ""
	return o
}

// executionLeaseHolderIdentity is the controller identity in an execution
// lease owner token, "<controller>/<process nonce>/<attempt>"
// (nextLeaseOwnerIDLocked): the token without its last two parts. A token of
// any other shape (another version's) names no identity this replica can
// vouch for, so it is reported as "".
func executionLeaseHolderIdentity(token string) string {
	rest, attempt, ok := cutLast(token, "/")
	if !ok || attempt == "" {
		return ""
	}
	if _, err := strconv.ParseUint(attempt, 10, 64); err != nil {
		return ""
	}
	controller, nonce, ok := cutLast(rest, "/")
	if !ok || controller == "" || nonce == "" || strings.Trim(nonce, "0123456789abcdeft") != "" {
		return ""
	}
	return controller
}

func cutLast(value, separator string) (before, after string, found bool) {
	index := strings.LastIndex(value, separator)
	if index < 0 {
		return value, "", false
	}
	return value[:index], value[index+len(separator):], true
}

// writeExecutionLeaseMetrics writes the execution leadership gauges for an HA
// controller: whether this replica is the admitted leader, whether the lease
// store could be read, and the lease's holder and generation from that read.
func (s *Server) writeExecutionLeaseMetrics(body *strings.Builder) {
	observation := s.observeExecutionLease()
	if observation == nil {
		return
	}
	body.WriteString("# HELP apexload_execution_leader Whether this controller is the admitted execution leader.\n")
	body.WriteString("# TYPE apexload_execution_leader gauge\n")
	fmt.Fprintf(body, "apexload_execution_leader %d\n", boolMetric(s.isExecutionLeader()))
	body.WriteString("# HELP apexload_execution_lease_observed Whether this controller could read the execution lease from the lease store.\n")
	body.WriteString("# TYPE apexload_execution_lease_observed gauge\n")
	fmt.Fprintf(body, "apexload_execution_lease_observed %d\n", boolMetric(observation.State != executionLeaseStateUnavailable))
	if observation.State != executionLeaseStateHeld && observation.State != executionLeaseStateExpired {
		return
	}
	body.WriteString("# HELP apexload_execution_lease_generation Generation (term) of the execution lease, as the lease store records it.\n")
	body.WriteString("# TYPE apexload_execution_lease_generation gauge\n")
	fmt.Fprintf(body, "apexload_execution_lease_generation %d\n", observation.Generation)
	body.WriteString("# HELP apexload_execution_lease_holder The execution lease's holder (state held) or last holder (state expired), as the lease store records it; always 1.\n")
	body.WriteString("# TYPE apexload_execution_lease_holder gauge\n")
	fmt.Fprintf(body, "apexload_execution_lease_holder{holder=\"%s\",state=\"%s\",self=\"%s\"} 1\n",
		prometheusLabelValue(observation.Holder), prometheusLabelValue(observation.State), strconv.FormatBool(observation.holderIsSelf()))
}

// prometheusLabelReplacer escapes the three characters the Prometheus text
// exposition format requires escaped inside a quoted label value.
var prometheusLabelReplacer = strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`)

// prometheusLabelValue is value as the inside of a quoted label value in the
// Prometheus text exposition format: backslash, double quote and line feed
// escaped, and each invalid UTF-8 sequence replaced by U+FFFD (the format
// requires UTF-8). Go's %q is not that format: it writes \x.., \u.... and \t
// escapes the format does not define, which a strict parser (expfmt) rejects,
// so one odd value (an operator-set APEXLOAD_CONTROLLER_ID) would fail the
// whole scrape.
func prometheusLabelValue(value string) string {
	return prometheusLabelReplacer.Replace(strings.ToValidUTF8(value, "\uFFFD"))
}
