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
)

// ErrSchedulerLeaseConnectTimeout reports that the reserved PostgreSQL lease
// pool could not open a connection within its connect timeout while the lease
// call itself still had time. An error that matches it never matches
// context.DeadlineExceeded or context.Canceled, though the driver's error it
// carries does: the call was not given up at its own bound (the execution
// leader records such a cut as a lower bound on the link's latency), it failed
// with an error and can be retried at once on a new dial.
var ErrSchedulerLeaseConnectTimeout = errors.New("scheduler lease connection not opened within its connect timeout")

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
// none), and the dial as a whole gets the bound once for every address it
// tries, counted as pgx counts them (leaseConnectBudget); each host name's
// lookup is bounded by it too. A DSN with one host that resolves to one
// address gets the bound once, for the lookup and the connection together.
type leaseConnector struct {
	driver.Connector
	// current is the last bound a lease call named
	// (WithSchedulerLeaseConnectTimeout), in nanoseconds, 0 before any: the
	// bound of a dial whose context names none, such as database/sql's
	// background opener's.
	current atomic.Int64
}

// postgresLeaseConnector is the reserved lease pool's connector: the main
// pool's (postgresConnector), each connection opened within its connect
// timeout.
func postgresLeaseConnector(databaseURL string, options StoreConnectionOptions) (driver.Connector, error) {
	connector, err := postgresConnectorContext(databaseURL, options, leaseConnConfig)
	if err != nil {
		return nil, err
	}
	return &leaseConnector{Connector: connector}, nil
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
	budget := newLeaseConnectBudget(ctx, bound)
	defer budget.stop()
	conn, err := c.Connector.Connect(budget.ctx)
	if err == nil {
		return conn, nil
	}
	if ctx.Err() != nil {
		// The caller's context ended it: its error passes through.
		return nil, err
	}
	if budget.expired.Load() || budget.lookupTimedOut.Load() || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		// The connect timeout ended it (the dial's, or an address's or a
		// lookup's, pgx's connect_timeout included), not the caller: an error
		// of its own that keeps the driver's but does not match the context
		// error it wraps.
		return nil, &schedulerLeaseConnectError{addressBound: bound, total: budget.total(), cause: err}
	}
	return nil, err
}

// schedulerLeaseConnectError is ErrSchedulerLeaseConnectTimeout with the
// driver's error (cause). It matches ErrSchedulerLeaseConnectTimeout and,
// through errors.Is and errors.As, what cause matches (a *pgconn.ConnectError,
// a *net.OpError), except the context errors.
type schedulerLeaseConnectError struct {
	addressBound time.Duration
	total        time.Duration
	cause        error
}

func (e *schedulerLeaseConnectError) Error() string {
	return fmt.Sprintf("%s (%s per address, %s in all): %s", ErrSchedulerLeaseConnectTimeout.Error(), e.addressBound, e.total, e.cause.Error())
}

func (e *schedulerLeaseConnectError) Unwrap() error { return ErrSchedulerLeaseConnectTimeout }

func (e *schedulerLeaseConnectError) Is(target error) bool {
	if isContextError(target) {
		return false
	}
	return errors.Is(e.cause, target)
}

func (e *schedulerLeaseConnectError) As(target any) bool { return errors.As(e.cause, target) }

// isContextError reports whether target is one of the context errors (by
// identity: a target is a sentinel, not a chain).
func isContextError(target error) bool {
	for _, contextErr := range []error{context.DeadlineExceeded, context.Canceled} {
		if target == contextErr { //nolint:errorlint // identity of the errors.Is target, not a match against a chain
			return true
		}
	}
	return false
}

// leaseConnectBudget bounds one dial of the lease pool: bound for each
// address pgx tries, and for the dial as a whole bound times the number of
// addresses (its units). It starts at one unit; leaseConnConfig plans the
// DSN's hosts and each lookup adds the addresses a name resolved to, the
// overall deadline (measured from the dial's start, so the lookups count)
// following. Its context ends at that deadline.
type leaseConnectBudget struct {
	ctx    context.Context
	cancel context.CancelFunc
	bound  time.Duration
	start  time.Time

	// expired: the overall deadline ended the dial. lookupTimedOut: a host
	// name's lookup ran past bound.
	expired        atomic.Bool
	lookupTimedOut atomic.Bool

	mu       sync.Mutex
	timer    *time.Timer
	units    int
	entries  []leaseConnectEntry
	resolved map[string]leaseConnectLookup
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

func newLeaseConnectBudget(parent context.Context, bound time.Duration) *leaseConnectBudget {
	ctx, cancel := context.WithCancel(parent)
	b := &leaseConnectBudget{cancel: cancel, bound: bound, start: time.Now(), units: 1, resolved: map[string]leaseConnectLookup{}}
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

// total is the dial's overall bound as planned so far.
func (b *leaseConnectBudget) total() time.Duration {
	b.mu.Lock()
	defer b.mu.Unlock()
	return scaleDuration(b.bound, b.units)
}

// plan lowers config's per-address connect_timeout to bound, bounds and
// counts its lookups, and sets the overall deadline for its hosts.
func (b *leaseConnectBudget) plan(config *pgconn.Config) {
	if config.ConnectTimeout <= 0 || config.ConnectTimeout > b.bound {
		config.ConnectTimeout = b.bound
	}
	lookup := config.LookupFunc
	if lookup == nil {
		lookup = net.DefaultResolver.LookupHost
	}
	config.LookupFunc = b.lookup(lookup)
	entries := []leaseConnectEntry{{host: config.Host, port: config.Port}}
	for _, fallback := range config.Fallbacks {
		entries = append(entries, leaseConnectEntry{host: fallback.Host, port: fallback.Port})
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.entries = entries
	b.replanLocked()
}

// lookup bounds each host name's lookup by bound and adds the addresses it
// found to the plan.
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
			b.lookupTimedOut.Store(true)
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
	b.units = leaseConnectUnits(b.entries, b.resolved)
	if b.expired.Load() || !b.timer.Stop() {
		return
	}
	b.timer.Reset(time.Until(b.start.Add(scaleDuration(b.bound, b.units))))
}

// leaseConnectUnits counts the addresses pgx's dial tries in turn with its
// own per-address timeout: the entries' addresses in order, a run of the same
// address counting once (pgconn's connectPreferred starts a new timeout only
// when the address changes, so a host's TLS and plain attempts share one).
// An entry not yet resolved, or whose lookup found nothing, counts as one
// address of its own (its lookup's time). pgx's last-resort second dial of a
// host that was not preferred (target_session_attrs=prefer-standby with no
// standby answering) is not counted: it gets what is left.
func leaseConnectUnits(entries []leaseConnectEntry, resolved map[string]leaseConnectLookup) int {
	units, previous := 0, ""
	for _, entry := range entries {
		for _, address := range leaseConnectEntryAddresses(entry, resolved) {
			if units == 0 || address != previous {
				units++
			}
			previous = address
		}
	}
	return max(units, 1)
}

func leaseConnectEntryAddresses(entry leaseConnectEntry, resolved map[string]leaseConnectLookup) []string {
	if isPostgresSocketPath(entry.host) {
		_, address := pgconn.NetworkAddress(entry.host, entry.port)
		return []string{address}
	}
	lookup, ok := resolved[entry.host]
	if !ok || len(lookup.addrs) == 0 {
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

// scaleDuration is bound times units, saturating.
func scaleDuration(bound time.Duration, units int) time.Duration {
	if units <= 1 {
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
		budget.plan(&config.Config)
	}
}
