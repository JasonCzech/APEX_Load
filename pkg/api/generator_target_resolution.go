package api

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"sort"
	"strings"
	"sync"
	"time"
)

// generatorTargetResolver is the resolver slot disjointness uses: discovery's
// (so tests inject one fake for both), else the system resolver.
func (s *Server) generatorTargetResolver() generatorHostResolver {
	if s != nil && s.generatorDiscovery != nil && s.generatorDiscovery.resolver != nil {
		return s.generatorDiscovery.resolver
	}
	return net.DefaultResolver
}

// generatorNameCacheTTL is how long a resolved generator host name is served
// without a refresh; generatorNameRetryDelay spaces lookups of a name that
// failed; generatorNameLastGoodMax caps how long the last good addresses of a
// name whose lookups keep failing are still served; generatorNameEvictAfter
// drops names nobody asked for in that long. Variables so tests can shorten
// them.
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
//   - a name the resolver reports as not existing (NXDOMAIN) is authoritative
//     and resolves to nothing at once;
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
// result is still usable), and whether they are last-good addresses kept
// across failing lookups.
func (c *generatorNameCache) lookup(ctx context.Context, resolver generatorHostResolver, host string) (addrs []string, ok, stale bool) {
	if c == nil || resolver == nil {
		return nil, false, false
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
			addrs := entry.addrs
			if now.Sub(entry.resolvedAt) >= generatorNameCacheTTL && !entry.refreshing && now.Sub(entry.failedAt) >= generatorNameRetryDelay {
				entry.refreshing = true
				go c.refresh(resolver, host)
			}
			c.mu.Unlock()
			return addrs, true, lastGood
		}
	}
	if entry != nil && now.Sub(entry.failedAt) < generatorNameRetryDelay {
		c.mu.Unlock()
		return nil, false, false
	}
	c.mu.Unlock()

	lookupCtx, cancel := context.WithTimeout(ctx, generatorDiscoveryResolveTimeout)
	resolved, err := resolver.LookupHost(lookupCtx, host)
	cancel()
	c.store(host, resolved, err)
	if err != nil && !generatorNameNotFound(err) {
		slog.Warn("generator target name did not resolve; comparing it by name only", "host", host, "error", err)
		return nil, false, false
	}
	addrs, ok = c.current(host)
	return addrs, ok, false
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
	if err != nil && !generatorNameNotFound(err) {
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
	if err != nil && !generatorNameNotFound(err) {
		entry.failedAt = time.Now()
		return
	}
	var addrs []string
	if err == nil {
		addrs = append([]string(nil), resolved...)
		sort.Strings(addrs)
	}
	entry.addrs, entry.resolved, entry.resolvedAt, entry.failedAt = addrs, true, time.Now(), time.Time{}
}

func (c *generatorNameCache) current(host string) ([]string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if entry := c.entries[host]; entry != nil && entry.resolved {
		return entry.addrs, true
	}
	return nil, false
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
	// lastStale is whether the latest resolve served last-good addresses.
	lastStale bool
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

// keysStale is keys plus whether the resolved endpoints (all but the first
// key) are only last-good addresses of a failing name.
func (k *generatorEndpointKeys) keysStale(raw string) ([]string, bool) {
	k.lastStale = false
	keys := k.keys(raw)
	return keys, k.lastStale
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
	addrs, ok, stale := k.names.lookup(k.ctx, k.resolver, host)
	if !ok {
		k.anyMissing = true
	}
	k.lastStale = stale
	out := make([]string, 0, len(addrs))
	for _, addr := range addrs {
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
