package storage

import (
	"context"
	"database/sql/driver"
	"errors"
	"fmt"
	"math"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/stdlib"
)

// ErrSchedulerLeaseConnectTimeout reports that the reserved PostgreSQL lease
// pool could not open a connection within its connect timeout while the lease
// call itself still had time. An error that matches it never matches
// context.DeadlineExceeded or context.Canceled, though the driver's error it
// carries does: the call was not given up at its own bound (the execution
// leader records such a cut as a lower bound on the link's latency), it failed
// with an error and can be retried at once on a new dial.
var ErrSchedulerLeaseConnectTimeout = errors.New("scheduler lease connection not opened within its connect timeout")

// ErrSchedulerLeaseNotConnected is matched by every error of a dial of the
// reserved lease pool, whatever ended it (the connect timeout, the caller's
// context, the database's answer): no connection was opened, so the
// statement that needed one was never sent. A lease call writes only in its
// upsert, and a call that fails on a dial has not had an upsert applied
// before it (an earlier one in the call either failed or changed nothing), so
// a lease call that fails with it wrote nothing under its owner token. An
// error ended by the caller's context still matches that context error too.
var ErrSchedulerLeaseNotConnected = errors.New("scheduler lease connection not opened")

// DefaultSchedulerLeaseConnectTimeout bounds each address a connection of the
// reserved lease pool tries when no lease call has named a bound
// (WithSchedulerLeaseConnectTimeout). It is well above one try of the
// system resolver (5 s for Go's and glibc's), so a lookup that needs a second
// try after a dropped DNS packet (common with Kubernetes' ndots:5 and search
// domains) does not fail the dial. The execution leader names a shorter bound
// for its renewals, which have to dial again within the term; a replica that
// does not lead names this one.
const DefaultSchedulerLeaseConnectTimeout = 15 * time.Second

// schedulerLeaseStartupConnectTimeout bounds each address the store's startup
// check of the lease pool (NewPostgresStore) tries: a failure there stops the
// controller, so it is not held to the renewal bounds.
const schedulerLeaseStartupConnectTimeout = 30 * time.Second

type schedulerLeaseConnectTimeoutKey struct{}

// schedulerLeaseStartupConnectKey marks the store's startup check of the
// lease pool (withSchedulerLeaseStartupConnect).
type schedulerLeaseStartupConnectKey struct{}

// schedulerLeaseConnectWithinDeadlineKey marks a lease call whose dials fit
// every address they try within its deadline
// (WithSchedulerLeaseConnectWithinDeadline).
type schedulerLeaseConnectWithinDeadlineKey struct{}

// leaseConnectBudgetKey carries the leaseConnectBudget of one dial to the
// connector's BeforeConnect hook (leaseConnConfig).
type leaseConnectBudgetKey struct{}

// WithSchedulerLeaseConnectTimeout returns ctx carrying the bound for each
// address a connection the reserved lease pool opens for a lease call made
// with it tries. The pool keeps the last bound a lease call named for the
// connections it opens without one (its background opener, a release or a
// holder read). A bound that is not positive names none.
func WithSchedulerLeaseConnectTimeout(ctx context.Context, timeout time.Duration) context.Context {
	if timeout <= 0 {
		return ctx
	}
	return context.WithValue(ctx, schedulerLeaseConnectTimeoutKey{}, timeout)
}

// SchedulerLeaseConnectTimeout is the connect bound ctx names for the
// reserved lease pool, or the default. (The pool itself uses, for a call that
// names none, the last bound one named.)
func SchedulerLeaseConnectTimeout(ctx context.Context) time.Duration {
	if timeout, ok := schedulerLeaseConnectTimeoutOf(ctx); ok {
		return timeout
	}
	return DefaultSchedulerLeaseConnectTimeout
}

func schedulerLeaseConnectTimeoutOf(ctx context.Context) (time.Duration, bool) {
	timeout, ok := ctx.Value(schedulerLeaseConnectTimeoutKey{}).(time.Duration)
	return timeout, ok && timeout > 0
}

// WithSchedulerLeaseConnectWithinDeadline returns ctx asking that a
// connection the reserved lease pool opens for a lease call made with it fit
// within ctx's deadline: each address's bound is lowered, once the host names
// are looked up, to the time left divided by the addresses to try plus one,
// so every address is tried and the dial fails with
// ErrSchedulerLeaseConnectTimeout before the call's own deadline ends it. A
// replica that does not lead asks for it; the execution leader does not (its
// bound per address is what a renewal's retry needs). The pool does not keep
// it for dials that name no bound.
func WithSchedulerLeaseConnectWithinDeadline(ctx context.Context) context.Context {
	return context.WithValue(ctx, schedulerLeaseConnectWithinDeadlineKey{}, true)
}

// SchedulerLeaseConnectWithinDeadline reports whether ctx asks for
// WithSchedulerLeaseConnectWithinDeadline.
func SchedulerLeaseConnectWithinDeadline(ctx context.Context) bool {
	within, _ := ctx.Value(schedulerLeaseConnectWithinDeadlineKey{}).(bool)
	return within
}

type schedulerLeaseSlotAwareKey struct{}

// WithSlotAwareLease returns ctx marking whether scheduler_leases writes
// originate from a slot-aware scale-out controller configuration. Callers
// without an explicit marker default to true for standalone storage usage.
func WithSlotAwareLease(ctx context.Context, slotAware bool) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, schedulerLeaseSlotAwareKey{}, slotAware)
}

func slotAwareLeaseFromContext(ctx context.Context) bool {
	if ctx == nil {
		return true
	}
	if slotAware, ok := ctx.Value(schedulerLeaseSlotAwareKey{}).(bool); ok {
		return slotAware
	}
	return true
}

// withSchedulerLeaseStartupConnect returns ctx for the store's startup check
// of the lease pool: its dial gets schedulerLeaseStartupConnectTimeout per
// address, and the pool does not keep that bound for later dials.
func withSchedulerLeaseStartupConnect(ctx context.Context) context.Context {
	return context.WithValue(ctx, schedulerLeaseStartupConnectKey{}, true)
}

// leaseConnector opens the reserved lease pool's connections, each within a
// connect timeout that covers all of it: the host names' resolution, every
// address tried, TLS and the startup exchange.
//
// The bound matters after a PostgreSQL failover. A renewal given up on a dead
// pooled connection is retried with the rest of the term (the execution
// leader's last attempt), on a fresh connection; a dial that hangs (a DNS
// answer still cached with the old address, or a virtual IP or Service
// endpoint not yet moved, which black-holes the connection attempt) would hold
// that retry to the local deadline and lose the term. Bounded, it fails with
// ErrSchedulerLeaseConnectTimeout while time remains, and the leader's next
// retry dials again. Every dial resolves the host names afresh (pgx looks them
// up on each connection; Go does not cache the answer), so it can reach the
// new primary once the DNS answer changes.
//
// The bound is per address: pgx tries a DSN's hosts (host=a,b), and each
// address a name resolves to, one after another, so a single bound over the
// whole dial would be used up by an address that black-holes it and the next
// one, the healthy primary, would never be tried. Each address gets the bound
// (pgx's connect_timeout, lowered to it when the DSN sets a longer one or
// none), each host name's lookup is bounded by it too, and the dial as a
// whole gets the bound once for every host name it looks up and once for
// every address it tries, counted as pgx counts them (leaseConnectBudget), so
// a slow lookup does not use up the time of the last address. A call that
// asks for it (WithSchedulerLeaseConnectWithinDeadline) has the per-address
// bound lowered to fit its deadline.
//
// A dial's error matches ErrSchedulerLeaseNotConnected, and
// ErrSchedulerLeaseConnectTimeout when its last failure was a timeout (pgx
// reports every host's failure; the last is the one that ended the dial) or
// the dial's deadline had passed when pgx gave up.
type leaseConnector struct {
	driver.Connector
	// current is the last bound a lease call named
	// (WithSchedulerLeaseConnectTimeout), in nanoseconds, 0 before any: the
	// bound of a dial whose context names none, such as database/sql's
	// background opener's.
	current atomic.Int64
	// givenUpAt is when a lease call on this pool last ran out of time
	// (markGivenUp), as leaseClockNow, 0 before any.
	givenUpAt atomic.Int64
}

// postgresLeaseConnector is the reserved lease pool's connector: the main
// pool's (postgresConnector), each connection opened within its connect
// timeout, each pooled connection checked before reuse by checkPooled.
func postgresLeaseConnector(databaseURL string, options StoreConnectionOptions) (*leaseConnector, error) {
	lease := &leaseConnector{}
	connector, err := postgresConnectorContext(databaseURL, options, leaseConnConfig, stdlib.OptionShouldPing(lease.shouldPing))
	if err != nil {
		return nil, err
	}
	lease.Connector = connector
	return lease, nil
}

// leaseClockBase anchors leaseClockNow on the monotonic clock.
var leaseClockBase = time.Now()

// leaseClockNow is the time since leaseClockBase, on the monotonic clock, at
// least 1 (0 stands for "never").
func leaseClockNow() time.Duration { return max(time.Since(leaseClockBase), 1) }

// markGivenUp records that a lease call on this pool ran out of time
// (TryAcquireSchedulerLeaseTermContext). That call's own connection is
// already discarded (pgx closes a connection whose statement its context
// interrupted, and database/sql drops it). Another connection idle in the
// pool meanwhile may be just as dead (a failover that black-holes the old
// address leaves every connection to it hanging) or perfectly healthy (the
// call was given up on a slow but working database); checkPooled tells them
// apart before a later call uses one.
func (c *leaseConnector) markGivenUp() { c.givenUpAt.Store(int64(leaseClockNow())) }

// shouldPing is the pool's OptionShouldPing: pgx's stdlib asks it, when
// database/sql hands a pooled connection to a lease call (ResetSession),
// whether to ping the connection first with the call's context.
func (c *leaseConnector) shouldPing(ctx context.Context, params stdlib.ShouldPingParams) bool {
	return c.checkPooled(ctx, params.IdleDuration, params.Conn.PgConn())
}

// leasePooledConn is what checkPooled uses of a pooled connection
// (*pgconn.PgConn).
type leasePooledConn interface {
	Ping(ctx context.Context) error
	Close(ctx context.Context) error
}

// checkPooled decides whether pgx's stdlib pings a pooled lease connection
// before a lease call uses it; idle is how long since a call last took it
// (pgx's IdleDuration). A connection last taken before a lease call on this
// pool ran out of time (markGivenUp) may be dead: it is pinged here, within
// the connect bound the call carries (leaseConnector.addressBound, also
// within the call's own deadline), the time a new connection would be given.
// One that answers is handed to the call (false: no second ping), so a call
// given up on a slow but working database, or one at max_connections, does
// not cost the pool its healthy connection; the execution leader's retry
// then renews on it with the rest of its term. One that does not answer is
// closed and the call is told to ping (true): that ping fails at once,
// database/sql discards the connection and the call opens a new one with the
// time left, so a connection left dead by a failover costs the retry at most
// the connect bound. Any other connection gets pgx's own rule (a ping when
// idle for more than a second).
func (c *leaseConnector) checkPooled(ctx context.Context, idle time.Duration, conn leasePooledConn) bool {
	givenUp := time.Duration(c.givenUpAt.Load())
	if givenUp == 0 || idle < leaseClockNow()-givenUp {
		return idle > time.Second
	}
	probeCtx, cancel := context.WithTimeout(ctx, c.addressBound(ctx))
	err := conn.Ping(probeCtx)
	cancel()
	if err == nil {
		return false
	}
	// pgx has closed a connection whose ping the bound interrupted; close
	// any other at once too (a canceled context sends nothing that can wait).
	closed, cancelClosed := context.WithCancel(context.Background())
	cancelClosed()
	_ = conn.Close(closed)
	return true
}

// addressBound is the per-address connect bound of a dial made with ctx: the
// startup check's, the one ctx names (kept for dials that name none), the
// last one named, or the default.
func (c *leaseConnector) addressBound(ctx context.Context) time.Duration {
	if startup, _ := ctx.Value(schedulerLeaseStartupConnectKey{}).(bool); startup {
		return schedulerLeaseStartupConnectTimeout
	}
	if timeout, ok := schedulerLeaseConnectTimeoutOf(ctx); ok {
		c.current.Store(int64(timeout))
		return timeout
	}
	if current := c.current.Load(); current > 0 {
		return time.Duration(current)
	}
	return DefaultSchedulerLeaseConnectTimeout
}

func (c *leaseConnector) Connect(ctx context.Context) (driver.Conn, error) {
	bound := c.addressBound(ctx)
	budget := newLeaseConnectBudget(ctx, bound, SchedulerLeaseConnectWithinDeadline(ctx))
	defer budget.stop()
	conn, err := c.Connector.Connect(budget.ctx)
	returned := time.Now()
	if err == nil {
		return conn, nil
	}
	connectErr := &schedulerLeaseConnectError{addressBound: budget.addressBound(), total: budget.total(), cause: err}
	if ctx.Err() != nil {
		// The caller's context ended it: its error still matches.
		connectErr.callerEnded = true
		return nil, connectErr
	}
	// Otherwise any context error in it is the connect timeout's (the dial's,
	// or an address's or a lookup's, pgx's connect_timeout included), not the
	// caller's: the error does not match it. It is reported as a connect
	// timeout only when that timeout is what ended the dial: its last failure
	// was a timeout, or the dial's deadline had passed when pgx returned (not
	// merely by the time its error is looked at).
	last := lastConnectFailure(err)
	connectErr.timedOut = budget.expiredBy(returned) || errors.Is(last, context.DeadlineExceeded) || errors.Is(last, context.Canceled)
	return nil, connectErr
}

// lastConnectFailure is the failure that ended a dial: pgx joins every
// failure of a dial in the order they happened (each host name's lookup,
// then each address tried), and the last one is the dial's own. An error not
// so joined is its own last failure.
func lastConnectFailure(err error) error {
	for e := err; e != nil; e = errors.Unwrap(e) {
		if joined, ok := e.(interface{ Unwrap() []error }); ok { //nolint:errorlint // looking for pgx's join itself, not a match in a chain
			if errs := joined.Unwrap(); len(errs) > 0 {
				return errs[len(errs)-1]
			}
			return err
		}
	}
	return err
}

// schedulerLeaseConnectError is a lease pool dial's error with the driver's
// error (cause). It matches ErrSchedulerLeaseNotConnected, also
// ErrSchedulerLeaseConnectTimeout when the connect timeout ended the dial
// (timedOut), and, through errors.Is and errors.As, what cause matches (a
// *pgconn.ConnectError, a *net.OpError), except the context errors unless the
// caller's context ended the dial (callerEnded).
type schedulerLeaseConnectError struct {
	addressBound time.Duration
	total        time.Duration
	timedOut     bool
	callerEnded  bool
	cause        error
}

func (e *schedulerLeaseConnectError) Error() string {
	if !e.timedOut {
		return e.cause.Error()
	}
	return fmt.Sprintf("%s (%s per address, %s in all): %s", ErrSchedulerLeaseConnectTimeout.Error(), e.addressBound, e.total, e.cause.Error())
}

func (e *schedulerLeaseConnectError) Is(target error) bool {
	switch {
	case sameError(target, ErrSchedulerLeaseNotConnected):
		return true
	case sameError(target, ErrSchedulerLeaseConnectTimeout):
		return e.timedOut
	case isContextError(target) && !e.callerEnded:
		return false
	}
	return errors.Is(e.cause, target)
}

func (e *schedulerLeaseConnectError) As(target any) bool { return errors.As(e.cause, target) }

// isContextError reports whether target is one of the context errors (by
// identity: a target is a sentinel, not a chain).
func isContextError(target error) bool {
	return sameError(target, context.DeadlineExceeded) || sameError(target, context.Canceled)
}

// sameError reports whether target is sentinel itself (an errors.Is target is
// a sentinel, not a chain).
func sameError(target, sentinel error) bool {
	return target == sentinel //nolint:errorlint // identity of the errors.Is target, not a match against a chain
}

// leaseLookupTimeoutError is a host name's lookup ended at the dial's bound
// for it: it matches context.DeadlineExceeded (as an address's timeout does),
// so a dial that this lookup ended is a connect timeout
// (leaseConnector.Connect).
type leaseLookupTimeoutError struct{ err error }

func (e *leaseLookupTimeoutError) Error() string   { return e.err.Error() }
func (e *leaseLookupTimeoutError) Unwrap() []error { return []error{e.err, context.DeadlineExceeded} }

// leaseConnectBudget bounds one dial of the lease pool: bound for each host
// name's lookup, perAddress (bound, or less to fit the caller's deadline) for
// each address pgx tries, and for the dial as a whole the sum of those (bound
// once per lookup, perAddress once per address: its units). It
// starts at bound; leaseConnConfig plans the DSN's hosts and looks their
// names up, each lookup adding the addresses a name resolved to, the overall
// deadline (measured from the dial's start) following. Its context ends at
// that deadline.
type leaseConnectBudget struct {
	ctx            context.Context
	cancel         context.CancelFunc
	bound          time.Duration
	start          time.Time
	withinDeadline bool

	// expired: the overall deadline ended the dial.
	expired atomic.Bool

	mu         sync.Mutex
	timer      *time.Timer
	deadline   time.Time
	perAddress time.Duration
	lookups    int
	addresses  int
	entries    []leaseConnectEntry
	resolved   map[string]leaseConnectLookup
}

// leaseConnectEntry is one host of a DSN as pgx tries them (the host, then
// each fallback: another host, or the same one without TLS).
type leaseConnectEntry struct {
	host string
	port uint16
}

// leaseConnectLookup is a host name's lookup within one dial: pgx looks the
// host up again for each of its entries (sslmode=prefer has two per host);
// the dial answers those from the first.
type leaseConnectLookup struct {
	addrs []string
	err   error
}

// newLeaseConnectBudget starts the budget of a dial with bound per address
// and per lookup; withinDeadline lowers the per-address bound to fit
// parent's deadline (WithSchedulerLeaseConnectWithinDeadline).
func newLeaseConnectBudget(parent context.Context, bound time.Duration, withinDeadline bool) *leaseConnectBudget {
	ctx, cancel := context.WithCancel(parent)
	start := time.Now()
	b := &leaseConnectBudget{
		cancel: cancel, bound: bound, start: start, withinDeadline: withinDeadline,
		deadline: start.Add(bound), perAddress: bound, addresses: 1,
		resolved: map[string]leaseConnectLookup{},
	}
	b.ctx = context.WithValue(ctx, leaseConnectBudgetKey{}, b)
	b.timer = time.AfterFunc(bound, b.expire)
	return b
}

func (b *leaseConnectBudget) expire() {
	b.expired.Store(true)
	b.cancel()
}

func (b *leaseConnectBudget) stop() {
	b.mu.Lock()
	b.timer.Stop()
	b.mu.Unlock()
	b.cancel()
}

// expiredBy reports whether the overall deadline ended the dial by at: it
// expired, and had already passed at at (when pgx returned), so an error pgx
// returned just before it is not taken for its timeout.
func (b *leaseConnectBudget) expiredBy(at time.Time) bool {
	if !b.expired.Load() {
		return false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return !at.Before(b.deadline)
}

// total is the dial's overall bound as planned so far.
func (b *leaseConnectBudget) total() time.Duration {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.totalLocked()
}

func (b *leaseConnectBudget) totalLocked() time.Duration {
	total := scaleDuration(b.bound, b.lookups)
	addresses := scaleDuration(b.perAddress, b.addresses)
	if total > time.Duration(math.MaxInt64)-addresses {
		return time.Duration(math.MaxInt64)
	}
	return total + addresses
}

// addressBound is the per-address bound the dial was planned with.
func (b *leaseConnectBudget) addressBound() time.Duration {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.perAddress
}

// plan bounds and counts config's lookups and looks its host names up now,
// in pgx's order (pgconn looks every host up before it tries any address,
// and the dial answers its lookups from these), then lowers config's
// per-address connect_timeout to the per-address bound and sets the overall
// deadline for the addresses found. ctx is the dial's.
func (b *leaseConnectBudget) plan(ctx context.Context, config *pgconn.Config) {
	inner := config.LookupFunc
	if inner == nil {
		inner = net.DefaultResolver.LookupHost
	}
	lookup := b.lookup(inner)
	config.LookupFunc = lookup
	entries := []leaseConnectEntry{{host: config.Host, port: config.Port}}
	for _, fallback := range config.Fallbacks {
		entries = append(entries, leaseConnectEntry{host: fallback.Host, port: fallback.Port})
	}
	b.mu.Lock()
	b.entries = entries
	b.replanLocked()
	b.mu.Unlock()
	for _, entry := range entries {
		if !isPostgresSocketPath(entry.host) {
			_, _ = lookup(ctx, entry.host)
		}
	}

	b.mu.Lock()
	defer b.mu.Unlock()
	if deadline, ok := ctx.Deadline(); ok && b.withinDeadline {
		// Every address, and one bound to spare, before the caller's deadline.
		fit := time.Until(deadline) / time.Duration(b.addresses+1)
		b.perAddress = min(b.perAddress, max(fit, time.Millisecond))
	}
	if config.ConnectTimeout <= 0 || config.ConnectTimeout > b.perAddress {
		config.ConnectTimeout = b.perAddress
	}
	b.replanLocked()
}

// lookup bounds each host name's lookup by bound and adds the addresses it
// found to the plan. A lookup ended at that bound fails with an error that
// matches context.DeadlineExceeded (leaseLookupTimeoutError).
func (b *leaseConnectBudget) lookup(inner pgconn.LookupFunc) pgconn.LookupFunc {
	return func(ctx context.Context, host string) ([]string, error) {
		b.mu.Lock()
		done, ok := b.resolved[host]
		b.mu.Unlock()
		if ok {
			return append([]string(nil), done.addrs...), done.err
		}
		lookupCtx, cancel := context.WithTimeout(ctx, b.bound)
		addrs, err := inner(lookupCtx, host)
		if err != nil && lookupCtx.Err() != nil && ctx.Err() == nil {
			err = &leaseLookupTimeoutError{err: err}
		}
		cancel()
		b.mu.Lock()
		b.resolved[host] = leaseConnectLookup{addrs: append([]string(nil), addrs...), err: err}
		b.replanLocked()
		b.mu.Unlock()
		return addrs, err
	}
}

// replanLocked recounts the units and moves the overall deadline to match,
// unless it has already passed. b.mu must be held.
func (b *leaseConnectBudget) replanLocked() {
	b.lookups, b.addresses = leaseConnectUnits(b.entries, b.resolved)
	if b.expired.Load() || !b.timer.Stop() {
		return
	}
	b.deadline = b.start.Add(b.totalLocked())
	b.timer.Reset(time.Until(b.deadline))
}

// leaseConnectUnits counts the host names pgx's dial looks up (each once per
// dial) and the addresses it tries in turn with its own per-address timeout:
// the entries' addresses in order, a run of the same address counting once
// (pgconn's connectPreferred starts a new timeout only when the address
// changes, so a host's TLS and plain attempts share one). An entry not yet
// resolved counts as one address of its own; one whose lookup found nothing
// has none (pgx skips it). pgx's last-resort second dial of a host that was
// not preferred (target_session_attrs=prefer-standby with no standby
// answering) is not counted: it gets what is left. The dial counts at least
// one unit in all.
func leaseConnectUnits(entries []leaseConnectEntry, resolved map[string]leaseConnectLookup) (lookups, addresses int) {
	looked := map[string]bool{}
	previous := ""
	for _, entry := range entries {
		if !isPostgresSocketPath(entry.host) && !looked[entry.host] {
			looked[entry.host] = true
			lookups++
		}
		for _, address := range leaseConnectEntryAddresses(entry, resolved) {
			if addresses == 0 || address != previous {
				addresses++
			}
			previous = address
		}
	}
	if lookups == 0 && addresses == 0 {
		addresses = 1
	}
	return lookups, addresses
}

func leaseConnectEntryAddresses(entry leaseConnectEntry, resolved map[string]leaseConnectLookup) []string {
	if isPostgresSocketPath(entry.host) {
		_, address := pgconn.NetworkAddress(entry.host, entry.port)
		return []string{address}
	}
	lookup, ok := resolved[entry.host]
	if !ok {
		return []string{fmt.Sprintf("unresolved %s:%d", entry.host, entry.port)}
	}
	addresses := make([]string, 0, len(lookup.addrs))
	for _, ip := range lookup.addrs {
		// As pgconn's buildConnectOneConfigs: a lookup may answer ip:port.
		if host, port, err := net.SplitHostPort(ip); err == nil {
			addresses = append(addresses, net.JoinHostPort(host, port))
			continue
		}
		_, address := pgconn.NetworkAddress(ip, entry.port)
		addresses = append(addresses, address)
	}
	return addresses
}

// isPostgresSocketPath reports whether host names a Unix socket directory,
// which pgx does not look up (pgconn's isAbsolutePath).
func isPostgresSocketPath(host string) bool {
	if strings.HasPrefix(host, "/") {
		return true
	}
	return len(host) >= 3 && host[0] >= 'A' && host[0] <= 'Z' && host[1] == ':' && host[2] == '\\'
}

// scaleDuration is bound times units, saturating (0 for no units).
func scaleDuration(bound time.Duration, units int) time.Duration {
	if units <= 0 {
		return 0
	}
	if units == 1 {
		return bound
	}
	if bound > time.Duration(math.MaxInt64)/time.Duration(units) {
		return time.Duration(math.MaxInt64)
	}
	return bound * time.Duration(units)
}

// leaseConnConfig is the lease pool's BeforeConnect adjustment: the dial's
// budget (leaseConnector.Connect) plans the config. A dial without one (the
// connector's up-front config) is left alone.
func leaseConnConfig(ctx context.Context, config *pgx.ConnConfig) {
	if budget, ok := ctx.Value(leaseConnectBudgetKey{}).(*leaseConnectBudget); ok {
		budget.plan(ctx, &config.Config)
	}
}
