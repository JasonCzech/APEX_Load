package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"sort"
	"strings"
	"sync"
	"time"
)

// generatorStrictResolver resolves generator host names for slot
// disjointness (scale-out only); see strictFallbackResolver.
var generatorStrictResolver generatorHostResolver = &strictFallbackResolver{
	strict:  (&net.Resolver{PreferGo: true, StrictErrors: true}).LookupHost,
	lenient: net.DefaultResolver.LookupHost,
}

// strictFallbackResolver makes "not found" trustworthy without losing names
// the system resolver reaches. The name cache treats "not found" as
// authoritative, which holds only with strict errors: Go's resolver otherwise
// reports the absolute name's NXDOMAIN even when a search-list query (ndots)
// timed out, caching a name that exists as resolving to nothing (strict
// errors apply to Go's own resolver only, hence PreferGo). But a strict
// lookup fails as a whole on any temporary error in any sub-query (a search
// suffix, the AAAA half), so an off-cluster name could stay unresolved while
// discovery and the dial reach it; and Go's resolver reads DNS only, so a
// name the system resolves through other sources (NSS files, mDNS, LDAP, a
// macOS /etc/resolver domain) is "not found" to it while the dial reaches it.
// After a strict failure or "not found" the lenient (system) lookup is tried:
// a non-empty answer is returned with a *generatorPartialAnswer error (it may
// lack what the failed sub-query would have added: used for exclusions and
// conflicts, but not as a resolved name for admin validation). Otherwise the
// strict result stands: "not found" only when both lookups say so (or the
// fallback answers nothing without an error), a fallback that fails after a
// strict "not found" leaves the name unresolved, and an empty or not-found
// fallback after a strict failure leaves the name unresolved (the strict
// error is returned). The strict lookup gets half the
// remaining time, so a strict timeout leaves the fallback time to run; a
// shortened strict lookup can only fail, never report "not found".
type strictFallbackResolver struct {
	strict, lenient func(ctx context.Context, host string) ([]string, error)
}

// generatorPartialAnswer accompanies addresses only the system resolver
// returned after the strict lookup failed with err.
type generatorPartialAnswer struct{ err error }

func (e *generatorPartialAnswer) Error() string {
	return "answered by the system resolver after a strict lookup failed: " + e.err.Error()
}

func generatorPartialAnswerError(err error) bool {
	var partial *generatorPartialAnswer
	return errors.As(err, &partial)
}

func (r *strictFallbackResolver) LookupHost(ctx context.Context, host string) ([]string, error) {
	strictCtx, cancel := ctx, context.CancelFunc(func() {})
	if deadline, ok := ctx.Deadline(); ok {
		strictCtx, cancel = context.WithTimeout(ctx, time.Until(deadline)/2)
	}
	addrs, err := r.strict(strictCtx, host)
	cancel()
	if err == nil {
		return addrs, nil
	}
	lenientAddrs, lenientErr := r.lenient(ctx, host)
	if lenientErr == nil && len(lenientAddrs) > 0 {
		return lenientAddrs, &generatorPartialAnswer{err: err}
	}
	if generatorNameNotFound(err) {
		if lenientErr == nil || generatorNameNotFound(lenientErr) {
			return addrs, err
		}
		// The system resolver, which reads sources the strict lookup does
		// not, failed: the name is unresolved, not known to be nonexistent
		// (R6 L1). The error does not wrap the strict "not found".
		return nil, fmt.Errorf("lookup %s: the strict lookup reported no such host, but the system resolver failed: %w", host, lenientErr)
	}
	return nil, err
}

// generatorTargetResolver is the resolver slot disjointness uses: a resolver
// injected into discovery (tests use one fake for both), else the strict
// resolver above. Discovery itself keeps the system resolver.
func (s *Server) generatorTargetResolver() generatorHostResolver {
	if s != nil && s.generatorDiscovery != nil && s.generatorDiscovery.resolver != nil {
		if r, ok := s.generatorDiscovery.resolver.(*net.Resolver); !ok || r != net.DefaultResolver {
			return s.generatorDiscovery.resolver
		}
	}
	return generatorStrictResolver
}

// generatorNameCacheTTL is how long a resolved generator host name is served
// without a refresh; generatorNameRetryDelay spaces lookups of a name that
// failed; generatorNameLastGoodMax caps how long the last good addresses of a
// name whose lookups keep failing are still served; generatorNameEvictAfter
// drops names nobody asked for in that long. Variables so tests can shorten
// them.
// generatorRefreshParallelism caps the concurrent lookups of one
// refreshNames; generatorRefreshNamesBudget bounds the whole refresh.
const (
	generatorRefreshParallelism = 4
	generatorRefreshNamesBudget = generatorDiscoveryResolveTimeout + time.Second
)

var (
	generatorNameCacheTTL    = 30 * time.Second
	generatorNameRetryDelay  = 5 * time.Second
	generatorNameLastGoodMax = 5 * time.Minute
	generatorNameEvictAfter  = 15 * time.Minute
)

// generatorNameCache is the server-wide cache of generator host names the
// slot partition and the admin disjointness checks resolve (review MEDIUM-1).
// The partition runs every second from the grant sweep, so:
//   - a fresh entry is served without a lookup;
//   - a stale entry is served as is while one background lookup refreshes it
//     (the hot path never waits on DNS for a known name);
//   - a failed lookup keeps the last good addresses for at most
//     generatorNameLastGoodMax, flagged stale (R2-3): callers count them as
//     exclusions but never as conflicts, because the address may since have
//     been reassigned to another pod;
//   - a name the resolver reports as not existing is authoritative and
//     resolves to nothing at once. With strict errors (see
//     strictFallbackResolver) a timeout or SERVFAIL on any search-list query
//     fails the lookup instead, but a non-temporary failure (such as REFUSED)
//     on one search-list candidate does not: if the others answer NXDOMAIN
//     the name is still reported as not existing (a fully qualified name with
//     a trailing dot has no search list);
//   - addresses only the system-resolver fallback returned are used like any
//     others but flagged partial (lookup's partial result);
//   - only a name never resolved is looked up inline, bounded per lookup, and
//     a failure is not retried before generatorNameRetryDelay;
//   - names not requested for generatorNameEvictAfter are dropped (admin
//     validation can bring in arbitrary names).
type generatorNameCache struct {
	mu        sync.Mutex
	entries   map[string]*generatorNameEntry
	lastSweep time.Time
}

type generatorNameEntry struct {
	addrs      []string
	resolved   bool // addrs came from a successful (or authoritative not-found) lookup
	partial    bool // addrs came from the system-resolver fallback (generatorPartialAnswer)
	resolvedAt time.Time
	failedAt   time.Time
	usedAt     time.Time
	refreshing bool
}

// generatorNameNotFound reports whether err says the name does not exist.
func generatorNameNotFound(err error) bool {
	var dnsErr *net.DNSError
	return errors.As(err, &dnsErr) && dnsErr.IsNotFound
}

// lookup returns host's addresses, whether a lookup ever succeeded (and the
// result is still usable), whether they are last-good addresses kept across
// failing lookups, and whether only the system-resolver fallback answered.
func (c *generatorNameCache) lookup(ctx context.Context, resolver generatorHostResolver, host string) (addrs []string, ok, stale, partial bool) {
	if c == nil || resolver == nil {
		return nil, false, false, false
	}
	now := time.Now()
	c.mu.Lock()
	if c.entries == nil {
		c.entries = make(map[string]*generatorNameEntry)
	}
	c.evictLocked(now)
	entry := c.entries[host]
	if entry != nil {
		entry.usedAt = now
	}
	if entry != nil && entry.resolved {
		lastGood := entry.failedAt.After(entry.resolvedAt)
		if lastGood && now.Sub(entry.resolvedAt) > generatorNameLastGoodMax {
			entry.resolved, entry.addrs = false, nil
		} else {
			addrs, partial := entry.addrs, entry.partial
			if now.Sub(entry.resolvedAt) >= generatorNameCacheTTL && !entry.refreshing && now.Sub(entry.failedAt) >= generatorNameRetryDelay {
				entry.refreshing = true
				go c.refresh(resolver, host)
			}
			c.mu.Unlock()
			return addrs, true, lastGood, partial
		}
	}
	if entry != nil && now.Sub(entry.failedAt) < generatorNameRetryDelay {
		c.mu.Unlock()
		return nil, false, false, false
	}
	c.mu.Unlock()

	lookupCtx, cancel := context.WithTimeout(ctx, generatorDiscoveryResolveTimeout)
	resolved, err := resolver.LookupHost(lookupCtx, host)
	cancel()
	c.store(host, resolved, err)
	if err != nil && !generatorNameNotFound(err) && !generatorPartialAnswerError(err) {
		slog.Warn("generator target name did not resolve; comparing it by name only", "host", host, "error", err)
		return nil, false, false, false
	}
	addrs, ok, partial = c.current(host)
	return addrs, ok, false, partial
}

// lookupFresh is lookup after a lookup made now, whatever the cached entry's
// age (R5 M1): the answer (or the failure, which makes the entry's last good
// addresses stale) is stored first, so a name whose lookup fails now is never
// served as current.
func (c *generatorNameCache) lookupFresh(ctx context.Context, resolver generatorHostResolver, host string) (addrs []string, ok, stale, partial bool) {
	if c == nil || resolver == nil {
		return nil, false, false, false
	}
	c.mu.Lock()
	if c.entries == nil { // store writes into the map
		c.entries = make(map[string]*generatorNameEntry)
	}
	c.mu.Unlock()
	lookupCtx, cancel := context.WithTimeout(ctx, generatorDiscoveryResolveTimeout)
	resolved, err := resolver.LookupHost(lookupCtx, host)
	cancel()
	if err != nil && !generatorNameNotFound(err) && !generatorPartialAnswerError(err) {
		slog.Warn("generator target name did not resolve on a forced lookup", "host", host, "error", err)
	}
	c.store(host, resolved, err)
	return c.lookup(ctx, resolver, host)
}

// evictLocked drops entries not requested for generatorNameEvictAfter, at
// most once a minute.
func (c *generatorNameCache) evictLocked(now time.Time) {
	if now.Sub(c.lastSweep) < time.Minute && generatorNameEvictAfter >= time.Minute {
		return
	}
	c.lastSweep = now
	for host, entry := range c.entries {
		if !entry.refreshing && now.Sub(entry.usedAt) > generatorNameEvictAfter {
			delete(c.entries, host)
		}
	}
}

func (c *generatorNameCache) refresh(resolver generatorHostResolver, host string) {
	ctx, cancel := context.WithTimeout(context.Background(), generatorDiscoveryResolveTimeout)
	resolved, err := resolver.LookupHost(ctx, host)
	cancel()
	if err != nil && !generatorNameNotFound(err) && !generatorPartialAnswerError(err) {
		slog.Warn("generator target name refresh failed; keeping its last resolved addresses for a limited time", "host", host, "error", err, "max_age", generatorNameLastGoodMax)
	}
	c.store(host, resolved, err)
}

func (c *generatorNameCache) store(host string, resolved []string, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry := c.entries[host]
	if entry == nil {
		entry = &generatorNameEntry{usedAt: time.Now()}
		c.entries[host] = entry
	}
	entry.refreshing = false
	partial := generatorPartialAnswerError(err)
	if err != nil && !partial && !generatorNameNotFound(err) {
		entry.failedAt = time.Now()
		return
	}
	var addrs []string
	if err == nil || partial {
		addrs = append([]string(nil), resolved...)
		sort.Strings(addrs)
	}
	entry.addrs, entry.resolved, entry.partial, entry.resolvedAt, entry.failedAt = addrs, true, partial, time.Now(), time.Time{}
}

func (c *generatorNameCache) current(host string) ([]string, bool, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if entry := c.entries[host]; entry != nil && entry.resolved {
		return entry.addrs, true, entry.partial
	}
	return nil, false, false
}

// generatorEndpointKeys canonicalizes generator target entries to the endpoints
// they reach (SO-56). Two slots can name one generator differently: a pod by
// DNS name on one, by IP (or through a dns:// headless service) on the other.
// Comparing spec strings misses that, so every entry also yields the
// canonical host:port of each address its name resolves to, through the
// server's generatorNameCache. A name that never resolved leaves only the
// entry's own key (logged; unresolved() reports it), never an error.
type generatorEndpointKeys struct {
	ctx        context.Context
	resolver   generatorHostResolver
	names      *generatorNameCache
	anyMissing bool
	anyPartial bool
	// lastStale is whether the latest resolve served last-good addresses.
	lastStale bool
	// answers memoizes each host's answer, so one computation sees one
	// answer per name even if the cache refreshes meanwhile.
	answers map[string]generatorHostAnswer
}

type generatorHostAnswer struct {
	addrs              []string
	ok, stale, partial bool
}

func (s *Server) newGeneratorEndpointKeys(ctx context.Context) *generatorEndpointKeys {
	if ctx == nil {
		ctx = context.Background()
	}
	keys := &generatorEndpointKeys{ctx: ctx, resolver: s.generatorTargetResolver()}
	if s != nil {
		keys.names = &s.generatorNames
	} else {
		keys.names = &generatorNameCache{}
	}
	return keys
}

// unresolved reports whether any name looked up through k never resolved.
func (k *generatorEndpointKeys) unresolved() bool {
	return k != nil && k.anyMissing
}

// keysAnswered is keys plus how the entry's own name was answered: missing
// when no lookup returned addresses (it never resolved), partial when only
// the system-resolver fallback answered, after a strict lookup failed (its
// addresses are in keys, but the answer may be incomplete). Both are false
// for an IP, a reverse target, or a name a strict lookup answered;
// unresolved() still reports a missing name.
func (k *generatorEndpointKeys) keysAnswered(raw string) (keys []string, missing, partial bool) {
	priorMissing, priorPartial := k.anyMissing, k.anyPartial
	k.anyMissing, k.anyPartial = false, false
	keys = k.keys(raw)
	missing, partial = k.anyMissing, k.anyPartial
	k.anyMissing = priorMissing || missing
	k.anyPartial = priorPartial || partial
	return keys, missing, partial
}

// keysCurrent is keys plus whether the entry's addresses are known now: an
// IP or reverse target, or a name whose lookup answers (not found and a
// fallback answer included), not one never resolved or served from last-good
// addresses.
func (k *generatorEndpointKeys) keysCurrent(raw string) ([]string, bool) {
	priorMissing := k.anyMissing
	k.anyMissing, k.lastStale = false, false
	keys := k.keys(raw)
	current := !k.anyMissing && !k.lastStale
	k.anyMissing = priorMissing || k.anyMissing
	return keys, current
}

// keysVerified is keysCurrent that also treats a name only the system-resolver
// fallback answered (a partial answer) as not known now (R6 L2). A worker
// slot checks slot 0's names with it: a partial answer may lack an address
// slot 0 reaches.
func (k *generatorEndpointKeys) keysVerified(raw string) ([]string, bool) {
	priorPartial := k.anyPartial
	k.anyPartial = false
	keys, current := k.keysCurrent(raw)
	partial := k.anyPartial
	k.anyPartial = priorPartial || partial
	return keys, current && !partial
}

// keysStale is keys plus whether the resolved endpoints (all but the first
// key) are only last-good addresses of a failing name.
func (k *generatorEndpointKeys) keysStale(raw string) ([]string, bool) {
	k.lastStale = false
	keys := k.keys(raw)
	return keys, k.lastStale
}

// refreshNames looks the host names of raw entries up now, in parallel,
// through the name cache (lookupFresh), and uses those answers for the rest
// of this computation (R5 M1). IPs, reverse targets and names already
// answered in this computation are skipped.
func (k *generatorEndpointKeys) refreshNames(raws []string) {
	if k == nil || k.resolver == nil || k.names == nil {
		return
	}
	hosts := make(map[string]struct{})
	for _, raw := range raws {
		if host := generatorEntryHostName(raw); host != "" {
			if _, seen := k.answers[host]; !seen {
				hosts[host] = struct{}{}
			}
		}
	}
	if len(hosts) == 0 {
		return
	}
	// At most generatorRefreshParallelism lookups run at once (R6 L3). A
	// lookup starts only while its whole bound (generatorDiscoveryResolveTimeout)
	// fits in what is left of generatorRefreshNamesBudget, so the refresh
	// ends within that budget, well inside the bind's bound, and no lookup
	// is cut short and recorded as failed: a name not looked up in time is
	// served from the cache as usual.
	deadline := time.Now().Add(generatorRefreshNamesBudget)
	queue := make(chan string, len(hosts))
	for host := range hosts {
		queue <- host
	}
	close(queue)
	var mu sync.Mutex
	var wg sync.WaitGroup
	fresh := make(map[string]generatorHostAnswer, len(hosts))
	for range min(len(hosts), generatorRefreshParallelism) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for host := range queue {
				if k.ctx.Err() != nil || time.Until(deadline) < generatorDiscoveryResolveTimeout {
					return
				}
				var answer generatorHostAnswer
				answer.addrs, answer.ok, answer.stale, answer.partial = k.names.lookupFresh(k.ctx, k.resolver, host)
				mu.Lock()
				fresh[host] = answer
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if k.answers == nil {
		k.answers = make(map[string]generatorHostAnswer, len(fresh))
	}
	for host, answer := range fresh {
		k.answers[host] = answer
	}
}

// generatorEntryHostName is the host name a generator entry (a static target
// or a dns:// spec) resolves, or "" for an IP, a reverse target or a
// malformed entry.
func generatorEntryHostName(raw string) string {
	key := canonicalGeneratorTargetKey(raw)
	if key == "" || strings.HasPrefix(key, "reverse://") {
		return ""
	}
	host, port, err := net.SplitHostPort(strings.TrimPrefix(key, generatorDiscoverySchemePrefix))
	if err != nil || host == "" || port == "" || net.ParseIP(host) != nil {
		return ""
	}
	return host
}

// keys returns the entry's canonical key followed by host:port of every
// resolved address when its host is a name (static entries and dns:// specs).
// Reverse targets and malformed entries yield their canonical key only.
func (k *generatorEndpointKeys) keys(raw string) []string {
	key := canonicalGeneratorTargetKey(raw)
	if key == "" {
		return nil
	}
	if strings.HasPrefix(key, "reverse://") {
		return []string{key}
	}
	hostPort := key
	if strings.HasPrefix(key, generatorDiscoverySchemePrefix) {
		hostPort = strings.TrimPrefix(key, generatorDiscoverySchemePrefix)
	}
	host, port, err := net.SplitHostPort(hostPort)
	if err != nil || host == "" || port == "" {
		return []string{key}
	}
	if net.ParseIP(host) != nil {
		if hostPort != key {
			return []string{key, hostPort}
		}
		return []string{key}
	}
	return append([]string{key}, k.resolve(host, port)...)
}

func (k *generatorEndpointKeys) resolve(host, port string) []string {
	if k == nil || k.resolver == nil || k.names == nil {
		return nil
	}
	answer, seen := k.answers[host]
	if !seen {
		answer.addrs, answer.ok, answer.stale, answer.partial = k.names.lookup(k.ctx, k.resolver, host)
		if k.answers == nil {
			k.answers = make(map[string]generatorHostAnswer)
		}
		k.answers[host] = answer
	}
	if !answer.ok {
		k.anyMissing = true
	}
	if answer.partial {
		k.anyPartial = true
	}
	k.lastStale = answer.stale
	out := make([]string, 0, len(answer.addrs))
	for _, addr := range answer.addrs {
		if key := canonicalGeneratorTargetKey(net.JoinHostPort(addr, port)); key != "" {
			out = append(out, key)
		}
	}
	return out
}

// slotKeyFreshness records, per key and slot, whether the key reaches that
// slot through an explicit entry or a fresh resolution (true) or only through
// last-good addresses of a failing name (false). R2-3: a stale-only pair is
// an exclusion but never a partition conflict.
type slotKeyFreshness map[string]map[int]bool

func (f slotKeyFreshness) mark(key string, slot int, fresh bool) {
	if f[key] == nil {
		f[key] = make(map[int]bool)
	}
	if prior, seen := f[key][slot]; !seen || !prior {
		f[key][slot] = fresh || prior
	}
}

// staleOnly reports whether key reaches slot only through last-good addresses.
func (f slotKeyFreshness) staleOnly(key string, slot int) bool {
	fresh, seen := f[key][slot]
	return seen && !fresh
}

// expandSlotKeys adds, for every key of keySlots, the endpoints it resolves to,
// with the same slot set, and returns the freshness of every (key, slot).
func (k *generatorEndpointKeys) expandSlotKeys(keySlots map[string]map[int]struct{}) slotKeyFreshness {
	freshness := make(slotKeyFreshness)
	originals := make([]string, 0, len(keySlots))
	for key := range keySlots {
		originals = append(originals, key)
		for slot := range keySlots[key] {
			freshness.mark(key, slot, true)
		}
	}
	for _, key := range originals {
		resolved, stale := k.keysStale(key)
		if len(resolved) < 2 {
			continue
		}
		for _, endpoint := range resolved[1:] {
			if keySlots[endpoint] == nil {
				keySlots[endpoint] = make(map[int]struct{})
			}
			for slot := range keySlots[key] {
				keySlots[endpoint][slot] = struct{}{}
				freshness.mark(endpoint, slot, !stale)
			}
		}
	}
	return freshness
}
