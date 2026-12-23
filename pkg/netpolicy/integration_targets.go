package netpolicy

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"strings"
	"sync"
	"time"
)

const (
	// advisoryDNSLookupTimeout bounds one pre-proxy target lookup.
	advisoryDNSLookupTimeout = 2 * time.Second

	integrationTargetPositiveTTL = 30 * time.Second
	integrationTargetNegativeTTL = 5 * time.Second
	// integrationTargetStaleTTL is how long the last successful answer still
	// decides the policy check after lookups of the same name start failing.
	// Without it, a name that answered with a private address could skip the
	// check in "env" mode by making its next lookup fail. This memory is best
	// effort: it is per process, bounded and holds only the latest answer.
	// "env-strict" does not depend on it.
	integrationTargetStaleTTL     = 10 * time.Minute
	integrationTargetCacheEntries = 1024

	unresolvedTargetLogInterval = 5 * time.Minute
	// unresolvedTargetLogEntries is how many integration and host pairs get
	// their own line per interval. Any further hosts share one summary line.
	unresolvedTargetLogEntries = 1024
)

// UnresolvedIntegrationTargetError is returned in "env-strict" mode when the
// target host could not be resolved, so its address could not be checked.
type UnresolvedIntegrationTargetError struct {
	Host string
}

func (e *UnresolvedIntegrationTargetError) Error() string {
	return fmt.Sprintf("target host %q could not be resolved and checked, and %s=%s refuses unchecked targets (use %q to let the proxy resolve them)",
		e.Host, IntegrationProxyEnv, IntegrationProxyModeEnvStrict, IntegrationProxyModeEnv)
}

// UnresolvedIntegrationTarget returns the env-strict refusal wrapped in err, or
// nil. Clients that replace transport errors with generic ones use it to keep
// the message that names the setting; it holds a host name, never a URL.
func UnresolvedIntegrationTarget(err error) error {
	var unresolved *UnresolvedIntegrationTargetError
	if errors.As(err, &unresolved) {
		return unresolved
	}
	return nil
}

type integrationTargetEntry struct {
	addrs      []netip.Addr // last successful answer
	addrsUntil time.Time    // addrs are fresh until here
	staleUntil time.Time    // addrs may stand in for a failed lookup until here
	failUntil  time.Time    // the last lookup failed; do not retry until here
}

// integrationTargetResolver answers the pre-proxy target check from a small,
// short-lived cache. It caches addresses, not verdicts: each caller applies its
// own policy to them. Only requests that go through the proxy use it. A direct
// request resolves, checks and pins its address in the caller's DialContext and
// never reads this cache, so a cached answer cannot stand in for the address
// that is dialed.
type integrationTargetResolver struct {
	lookup lookupNetIPFunc
	now    func() time.Time

	mu      sync.Mutex
	entries map[string]integrationTargetEntry
}

func newIntegrationTargetResolver(lookup lookupNetIPFunc) *integrationTargetResolver {
	return &integrationTargetResolver{lookup: lookup, now: time.Now, entries: make(map[string]integrationTargetEntry)}
}

// resolve returns the addresses to check. fresh is false when the lookup failed
// and addrs, if any, are an earlier answer.
func (r *integrationTargetResolver) resolve(ctx context.Context, host string) (addrs []netip.Addr, fresh bool, err error) {
	// "name." and "name" are one target, or the dot would evade the memory of
	// an earlier private answer.
	key := strings.TrimRight(strings.ToLower(host), ".")
	now := r.now()
	r.mu.Lock()
	entry := r.entries[key]
	r.mu.Unlock()
	if now.Before(entry.addrsUntil) {
		return entry.addrs, true, nil
	}
	if now.Before(entry.failUntil) {
		return entry.staleAddrs(now), false, nil
	}

	// Bound the lookup so proxy-only networks that blackhole external DNS do not
	// use up the request timeout before reaching the proxy.
	timeout := advisoryDNSLookupTimeout
	if deadline, ok := ctx.Deadline(); ok {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return nil, false, context.DeadlineExceeded
		}
		timeout = min(timeout, remaining/2)
	}
	lookupCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	found, lookupErr := r.lookup(lookupCtx, "ip", host)
	if ctxErr := ctx.Err(); ctxErr != nil {
		return nil, false, ctxErr
	}
	now = r.now()
	if lookupErr == nil && len(found) > 0 {
		r.store(key, now, func(entry *integrationTargetEntry) {
			*entry = integrationTargetEntry{addrs: found, addrsUntil: now.Add(integrationTargetPositiveTTL), staleUntil: now.Add(integrationTargetStaleTTL)}
		})
		return found, true, nil
	}
	// A caller with a very short deadline must not mark the name unresolvable
	// for callers that can wait for the answer.
	if lookupCtx.Err() == nil || timeout == advisoryDNSLookupTimeout {
		r.store(key, now, func(entry *integrationTargetEntry) { entry.failUntil = now.Add(integrationTargetNegativeTTL) })
	}
	return entry.staleAddrs(now), false, nil
}

func (e integrationTargetEntry) staleAddrs(now time.Time) []netip.Addr {
	if now.Before(e.staleUntil) {
		return e.addrs
	}
	return nil
}

// nonPublic reports whether the entry remembers an address worth keeping longest.
func (e integrationTargetEntry) nonPublic() bool {
	for _, addr := range e.addrs {
		if !IsPublicAddr(addr.Unmap()) {
			return true
		}
	}
	return false
}

// store updates one entry. A full cache first drops expired entries, then the
// oldest without a private address. If every entry holds one, only another
// private answer displaces the oldest.
func (r *integrationTargetResolver) store(key string, now time.Time, update func(*integrationTargetEntry)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	entry, exists := r.entries[key]
	update(&entry)
	if !exists && len(r.entries) >= integrationTargetCacheEntries {
		var oldestKey string
		var oldest time.Time
		oldestNonPublic := false
		for candidate, value := range r.entries {
			expires := value.staleUntil
			if value.failUntil.After(expires) {
				expires = value.failUntil
			}
			if !now.Before(expires) {
				delete(r.entries, candidate)
				continue
			}
			nonPublic := value.nonPublic()
			if oldestKey == "" || oldestNonPublic && !nonPublic || oldestNonPublic == nonPublic && expires.Before(oldest) {
				oldestKey, oldest, oldestNonPublic = candidate, expires, nonPublic
			}
		}
		if len(r.entries) >= integrationTargetCacheEntries {
			if oldestNonPublic && !entry.nonPublic() {
				return
			}
			delete(r.entries, oldestKey)
		}
	}
	r.entries[key] = entry
}

// unresolvedTargetLogger warns that a request went to the proxy without the
// address check, at most once per integration and host in each interval. Hosts
// over unresolvedTargetLogEntries share one summary line per interval.
type unresolvedTargetLogger struct {
	now  func() time.Time
	warn func(msg string, args ...any)

	mu   sync.Mutex
	last map[string]*unresolvedTargetLogState
}

// unresolvedTargetLogOverflow is the shared key of hosts over the limit. No real
// key is empty: each holds a NUL separator.
const unresolvedTargetLogOverflow = ""

type unresolvedTargetLogState struct {
	at         time.Time
	suppressed int
}

func newUnresolvedTargetLogger() *unresolvedTargetLogger {
	return &unresolvedTargetLogger{now: time.Now, warn: slog.Warn, last: make(map[string]*unresolvedTargetLogState)}
}

func (l *unresolvedTargetLogger) skipped(integration, host string) {
	now := l.now()
	key := integration + "\x00" + strings.ToLower(host)
	l.mu.Lock()
	state := l.last[key]
	if state == nil && len(l.last) >= unresolvedTargetLogEntries {
		for candidate, value := range l.last {
			if now.Sub(value.at) >= unresolvedTargetLogInterval {
				delete(l.last, candidate)
			}
		}
		if len(l.last) >= unresolvedTargetLogEntries {
			// Too many distinct hosts at once: they share one summary line per
			// interval, so the log says that some hosts are not listed.
			key = unresolvedTargetLogOverflow
			state = l.last[key]
		}
	}
	if state != nil && now.Sub(state.at) < unresolvedTargetLogInterval {
		state.suppressed++
		l.mu.Unlock()
		return
	}
	suppressed := 0
	if state != nil {
		suppressed = state.suppressed
	}
	l.last[key] = &unresolvedTargetLogState{at: now}
	l.mu.Unlock()
	if key == unresolvedTargetLogOverflow {
		l.warn("too many unresolved integration targets to log each one; more requests go to the proxy without the private-address check",
			"example_integration", integration, "example_target_host", host, "logged_host_limit", unresolvedTargetLogEntries,
			"suppressed_since_last", suppressed, "setting", IntegrationProxyEnv, "strict_value", IntegrationProxyModeEnvStrict)
		return
	}
	l.warn("integration target could not be resolved; the request goes to the proxy without the private-address check",
		"integration", integration, "target_host", host, "suppressed_since_last", suppressed,
		"setting", IntegrationProxyEnv, "strict_value", IntegrationProxyModeEnvStrict)
}

var (
	// The lookup reads net.DefaultResolver on each call, like the direct dialers.
	defaultIntegrationTargets = newIntegrationTargetResolver(func(ctx context.Context, network, host string) ([]netip.Addr, error) {
		return net.DefaultResolver.LookupNetIP(ctx, network, host)
	})
	defaultUnresolvedTargetLogger = newUnresolvedTargetLogger()
)
