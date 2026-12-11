package api

import (
	"context"
	"log/slog"
	"maps"
	"net"
	"os"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

// Generator targets in APEXLOAD_GENERATORS may use a dns:// scheme to enable
// dynamic fleet discovery against a Kubernetes headless service:
//
//	APEXLOAD_GENERATORS=dns://apexload-generator.apexload.svc.cluster.local:9090
//
// The controller resolves the host periodically (APEXLOAD_GENERATOR_DISCOVERY_INTERVAL,
// default 15s) and replaces the generator fleet with one target per resolved
// address, so generators added or removed by autoscaling (KEDA/HPA scaling a
// StatefulSet) are picked up without a controller restart. Static entries and
// dns:// entries can be mixed; metadata suffixes (|region=...|protocols=...)
// on a dns:// entry are inherited by every target it discovers.

const (
	generatorDiscoverySchemePrefix    = "dns://"
	generatorDiscoveryIntervalEnvVar  = "APEXLOAD_GENERATOR_DISCOVERY_INTERVAL"
	defaultGeneratorDiscoveryInterval = 15 * time.Second
	generatorDiscoveryResolveTimeout  = 5 * time.Second
)

// generatorHostResolver is the subset of *net.Resolver used by discovery,
// extracted so tests can substitute a fake.
type generatorHostResolver interface {
	LookupHost(ctx context.Context, host string) ([]string, error)
}

// generatorDiscoverySpec is one dns:// entry from APEXLOAD_GENERATORS.
type generatorDiscoverySpec struct {
	Host string
	Port string
	// MetaSuffix is the raw "|key=value|..." tail appended to each discovered
	// target so parseGeneratorTargetSpec applies the same metadata to all of
	// them (e.g. region).
	MetaSuffix string
}

// parseGeneratorDiscoverySpec returns the discovery spec for a dns:// entry,
// or ok=false when the entry is a static target.
func parseGeneratorDiscoverySpec(raw string) (generatorDiscoverySpec, bool) {
	entry := strings.TrimSpace(raw)
	if !strings.HasPrefix(strings.ToLower(entry), generatorDiscoverySchemePrefix) {
		return generatorDiscoverySpec{}, false
	}
	entry = entry[len(generatorDiscoverySchemePrefix):]
	metaSuffix := ""
	if idx := strings.Index(entry, "|"); idx >= 0 {
		metaSuffix = entry[idx:]
		entry = entry[:idx]
	}
	host, port, err := net.SplitHostPort(strings.TrimSpace(entry))
	if err != nil || host == "" || port == "" {
		slog.Warn("ignoring malformed dns:// generator target", "target", raw)
		return generatorDiscoverySpec{}, false
	}
	return generatorDiscoverySpec{Host: host, Port: port, MetaSuffix: metaSuffix}, true
}

// splitGeneratorTargets separates static target entries from dns:// discovery
// entries. Malformed dns:// entries are dropped (with a warning) rather than
// passed through as bogus static addresses.
func splitGeneratorTargets(raw []string) (static []string, discovery []generatorDiscoverySpec) {
	for _, entry := range raw {
		trimmed := strings.TrimSpace(entry)
		if trimmed == "" {
			continue
		}
		if strings.HasPrefix(strings.ToLower(trimmed), generatorDiscoverySchemePrefix) {
			if spec, ok := parseGeneratorDiscoverySpec(trimmed); ok {
				discovery = append(discovery, spec)
			}
			continue
		}
		static = append(static, trimmed)
	}
	return static, discovery
}

func generatorDiscoveryInterval() time.Duration {
	raw := strings.TrimSpace(os.Getenv(generatorDiscoveryIntervalEnvVar))
	if raw == "" {
		return defaultGeneratorDiscoveryInterval
	}
	interval, err := time.ParseDuration(raw)
	if err != nil || interval <= 0 {
		slog.Warn("invalid "+generatorDiscoveryIntervalEnvVar+", falling back to default", "value", raw, "default", defaultGeneratorDiscoveryInterval)
		return defaultGeneratorDiscoveryInterval
	}
	return interval
}

// generatorDiscovery periodically re-resolves dns:// generator entries and
// pushes the merged fleet into the distributed execution backend.
type generatorDiscovery struct {
	static     []string
	specs      []generatorDiscoverySpec
	disallowed map[string]struct{}
	resolver   generatorHostResolver
	backend    *distributedExecutionBackend
	interval   time.Duration
	shouldRun  func() bool
	// vetAdded, set under scale-out, returns which of the keys a pass on a
	// worker slot would add to the applied fleet must be withheld
	// (Server.vetDiscoveredSlotTargets, R5 M1). Called without mu held.
	vetAdded func(slot int, added []string) map[string]struct{}
	wake     chan struct{}

	mu             sync.Mutex
	generation     uint64
	configuredOnce bool
	lastApplied    string
	lastComplete   bool
	lastResolved   int
	// slot is the execution slot the discovery is configured for (-1: none).
	slot int
	// retained is the fleet this process last resolved for a slot, kept
	// across a term loss (clearForStandby) so that re-acquiring the same slot
	// during a DNS outage starts from the last-known fleet instead of the
	// static entries alone.
	retained *retainedDiscoveryFleet
	// exclusionComplete is whether the current exclusion set (disallowed)
	// came from a partition whose other-slot names all resolved; the
	// retained fleet is reused only then.
	exclusionComplete bool
}

// generatorDiscoveryRetainTTL bounds how old a retained last-known fleet may
// be when it is reused (review LOW-3). A variable so tests can shorten it.
var generatorDiscoveryRetainTTL = 10 * time.Minute

type retainedDiscoveryFleet struct {
	slot     int
	specs    []generatorDiscoverySpec
	resolved []string
	at       time.Time
}

func newGeneratorDiscovery(static []string, specs []generatorDiscoverySpec, backend *distributedExecutionBackend) *generatorDiscovery {
	return &generatorDiscovery{
		static:   append([]string(nil), static...),
		specs:    append([]generatorDiscoverySpec(nil), specs...),
		resolver: net.DefaultResolver,
		backend:  backend,
		interval: generatorDiscoveryInterval(),
		wake:     make(chan struct{}, 1),
		slot:     -1,
	}
}

// setSlot records the execution slot the next configuration is for and
// whether its exclusion set is complete (every other-slot name resolved).
func (d *generatorDiscovery) setSlot(slot int, exclusionComplete bool) {
	if d == nil {
		return
	}
	d.mu.Lock()
	d.slot = slot
	d.exclusionComplete = exclusionComplete
	d.mu.Unlock()
}

func (d *generatorDiscovery) trigger() {
	if d == nil || d.wake == nil {
		return
	}
	select {
	case d.wake <- struct{}{}:
	default:
	}
}

func (d *generatorDiscovery) isConfiguredOnce() bool {
	if d == nil {
		return false
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.configuredOnce
}

func (d *generatorDiscovery) invalidateApplied() {
	if d == nil {
		return
	}
	d.mu.Lock()
	d.generation++
	d.configuredOnce = false
	d.lastApplied = ""
	d.lastComplete = false
	d.lastResolved = 0
	d.mu.Unlock()
}

func (d *generatorDiscovery) reconfigureForSlot(static []string, specs []generatorDiscoverySpec, disallowed map[string]struct{}) bool {
	if d == nil {
		return false
	}
	clonedDisallowed := make(map[string]struct{}, len(disallowed))
	for k := range disallowed {
		clonedDisallowed[k] = struct{}{}
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.configuredOnce && slices.Equal(d.static, static) && slices.Equal(d.specs, specs) && maps.Equal(d.disallowed, clonedDisallowed) {
		return false
	}
	sameSpecsWithRemoteKnowledge := d.configuredOnce && len(specs) > 0 && slices.Equal(d.specs, specs)
	var preservedResolved []string
	if sameSpecsWithRemoteKnowledge && d.lastApplied != "" {
		oldStaticSet := make(map[string]struct{}, len(d.static))
		for _, s := range d.static {
			if addr := strings.TrimSpace(strings.SplitN(s, "|", 2)[0]); addr != "" {
				oldStaticSet[canonicalGeneratorTargetKey(addr)] = struct{}{}
			}
		}
		for _, line := range strings.Split(d.lastApplied, "\n") {
			if line == "" {
				continue
			}
			addr := strings.TrimSpace(strings.SplitN(line, "|", 2)[0])
			if addr == "" {
				continue
			}
			key := canonicalGeneratorTargetKey(addr)
			if _, wasOldStatic := oldStaticSet[key]; wasOldStatic {
				continue
			}
			if _, blocked := clonedDisallowed[key]; blocked {
				continue
			}
			preservedResolved = append(preservedResolved, line)
		}
	}
	d.generation++
	d.configuredOnce = true
	d.static = append([]string(nil), static...)
	d.specs = append([]generatorDiscoverySpec(nil), specs...)
	d.disallowed = clonedDisallowed
	d.lastComplete = false
	d.lastResolved = 0
	if sameSpecsWithRemoteKnowledge {
		merged := make([]string, 0, len(static)+len(preservedResolved))
		seen := make(map[string]struct{})
		appendTarget := func(entry string) {
			addr := strings.TrimSpace(strings.SplitN(entry, "|", 2)[0])
			if addr == "" {
				return
			}
			key := canonicalGeneratorTargetKey(addr)
			if _, blocked := clonedDisallowed[key]; blocked {
				return
			}
			if _, dup := seen[key]; dup {
				return
			}
			seen[key] = struct{}{}
			merged = append(merged, entry)
		}
		for _, entry := range static {
			appendTarget(entry)
		}
		for _, entry := range preservedResolved {
			appendTarget(entry)
		}
		d.lastApplied = strings.Join(merged, "\n")
		d.lastResolved = len(merged)
		if d.backend != nil {
			d.backend.SetTargets(merged)
		}
	} else {
		d.lastApplied = ""
	}
	return true
}

// narrowForSlot narrows the partition in force for slot without replacing it
// (a failing slot bind, SO-43): static entries whose canonical key is not in
// keepStatic are removed and exclude joins the exclusion set. The fleet last
// applied is filtered alike and the backend narrowed at once, since an
// incomplete DNS round never shrinks it. exclusionComplete is the failing
// partition's: the exclusions in force now include its own. No-op unless a
// partition for slot is in force; reports whether the targets or exclusions
// changed.
func (d *generatorDiscovery) narrowForSlot(slot int, keepStatic, exclude map[string]struct{}, exclusionComplete bool) bool {
	if d == nil {
		return false
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.configuredOnce || d.slot != slot {
		return false
	}
	d.exclusionComplete = exclusionComplete
	removed := make(map[string]struct{})
	static := make([]string, 0, len(d.static))
	for _, entry := range d.static {
		key := canonicalGeneratorTargetKey(entry)
		_, keep := keepStatic[key]
		_, excluded := exclude[key]
		if keep && !excluded {
			static = append(static, entry)
			continue
		}
		removed[key] = struct{}{}
	}
	disallowed := make(map[string]struct{}, len(d.disallowed)+len(exclude))
	for key := range d.disallowed {
		disallowed[key] = struct{}{}
	}
	for key := range exclude {
		disallowed[key] = struct{}{}
	}
	if len(removed) == 0 && len(disallowed) == len(d.disallowed) {
		return false
	}
	d.static, d.disallowed = static, disallowed
	// An in-flight pass resolved the old configuration: discard its result.
	d.generation++
	drop := func(key string) bool {
		_, isRemoved := removed[key]
		_, isExcluded := disallowed[key]
		return isRemoved || isExcluded
	}
	if d.lastApplied != "" {
		var lines []string
		for _, line := range strings.Split(d.lastApplied, "\n") {
			if line != "" && !drop(canonicalGeneratorTargetKey(line)) {
				lines = append(lines, line)
			}
		}
		d.lastApplied = strings.Join(lines, "\n")
		d.lastResolved = len(lines)
	}
	if d.backend != nil {
		d.backend.narrowSlotTargets(slot, drop)
	}
	return true
}

func (d *generatorDiscovery) clearForStandby() {
	if d == nil {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.slot >= 0 && len(d.specs) > 0 && d.lastApplied != "" {
		staticKeys := make(map[string]struct{}, len(d.static))
		for _, entry := range d.static {
			if addr := strings.TrimSpace(strings.SplitN(entry, "|", 2)[0]); addr != "" {
				staticKeys[canonicalGeneratorTargetKey(addr)] = struct{}{}
			}
		}
		var resolved []string
		for _, line := range strings.Split(d.lastApplied, "\n") {
			addr := strings.TrimSpace(strings.SplitN(line, "|", 2)[0])
			if addr == "" {
				continue
			}
			if _, static := staticKeys[canonicalGeneratorTargetKey(addr)]; static {
				continue
			}
			resolved = append(resolved, line)
		}
		d.retained = &retainedDiscoveryFleet{slot: d.slot, specs: append([]generatorDiscoverySpec(nil), d.specs...), resolved: resolved, at: time.Now()}
	}
	d.exclusionComplete = false
	d.generation++
	d.configuredOnce = false
	d.static = nil
	d.specs = nil
	d.disallowed = nil
	d.lastApplied = ""
	d.lastComplete = false
	d.lastResolved = 0
	if d.backend != nil {
		d.backend.SetTargets(nil)
	}
}

func (d *generatorDiscovery) scaledToZeroReadinessAllowed() bool {
	if d == nil {
		return false
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.static) == 0 && len(d.specs) > 0 && d.lastComplete && d.lastResolved == 0
}

func (d *generatorDiscovery) hasDiscoverySpecs() bool {
	if d == nil {
		return false
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.specs) > 0
}

// resolveTargets resolves every dns:// spec and merges the results with the
// static entries, deduplicated by address with static entries first. The
// second return value reports whether every lookup succeeded.
func (d *generatorDiscovery) resolveTargets(ctx context.Context) ([]string, bool) {
	targets, complete, _ := d.resolveTargetsWithGeneration(ctx)
	return targets, complete
}

func (d *generatorDiscovery) resolveTargetsWithGeneration(ctx context.Context) ([]string, bool, uint64) {
	d.mu.Lock()
	gen := d.generation
	staticCopy := append([]string(nil), d.static...)
	specsCopy := append([]generatorDiscoverySpec(nil), d.specs...)
	disallowedCopy := d.disallowed
	d.mu.Unlock()

	targets := make([]string, 0, len(staticCopy))
	seen := make(map[string]struct{})
	appendTarget := func(entry string) {
		address := strings.TrimSpace(strings.SplitN(entry, "|", 2)[0])
		if address == "" {
			return
		}
		key := canonicalGeneratorTargetKey(address)
		if _, blocked := disallowedCopy[key]; blocked {
			slog.Warn("ignoring generator discovery target assigned to another controller slot", "target", address)
			return
		}
		if _, dup := seen[key]; dup {
			return
		}
		seen[key] = struct{}{}
		targets = append(targets, entry)
	}
	for _, entry := range staticCopy {
		appendTarget(entry)
	}

	complete := true
	for _, spec := range specsCopy {
		lookupCtx, cancel := context.WithTimeout(ctx, generatorDiscoveryResolveTimeout)
		addrs, err := d.resolver.LookupHost(lookupCtx, spec.Host)
		cancel()
		if err != nil {
			slog.Warn("generator discovery lookup failed", "host", spec.Host, "error", err)
			complete = false
			continue
		}
		sort.Strings(addrs)
		for _, addr := range addrs {
			appendTarget(net.JoinHostPort(addr, spec.Port) + spec.MetaSuffix)
		}
	}
	return targets, complete, gen
}

// runOnce performs a single discovery pass. Incomplete rounds (any lookup
// failure) never shrink an already-applied fleet — transient DNS errors must
// not drop generators mid-run.
func (d *generatorDiscovery) runOnce(ctx context.Context) {
	if d.shouldRun != nil && !d.shouldRun() {
		return
	}
	targets, complete, gen := d.resolveTargetsWithGeneration(ctx)
	applied := strings.Join(targets, "\n")

	d.mu.Lock()
	defer d.mu.Unlock()
	if gen != d.generation || (d.shouldRun != nil && !d.shouldRun()) {
		return
	}
	if !complete && d.lastApplied != "" {
		return
	}
	if !complete && d.retained != nil && (time.Since(d.retained.at) > generatorDiscoveryRetainTTL || !d.exclusionComplete) {
		// Too old to trust, or this partition's exclusions may miss another
		// slot's generators: start from the static entries instead.
		slog.Warn("generator discovery lookup failed after re-acquiring the slot; not reusing the last-known fleet",
			"slot", d.slot, "retained_age", time.Since(d.retained.at).Round(time.Second), "exclusion_complete", d.exclusionComplete)
		d.retained = nil
	}
	if !complete && d.retained != nil && d.retained.slot == d.slot && slices.Equal(d.retained.specs, d.specs) {
		// Same process, same slot, same dns:// specs, and DNS is failing: keep
		// the fleet last resolved for this slot (still filtered by this
		// partition's exclusions) rather than shrinking to the static entries.
		seen := make(map[string]struct{}, len(targets))
		for _, entry := range targets {
			seen[canonicalGeneratorTargetKey(strings.TrimSpace(strings.SplitN(entry, "|", 2)[0]))] = struct{}{}
		}
		for _, line := range d.retained.resolved {
			key := canonicalGeneratorTargetKey(strings.TrimSpace(strings.SplitN(line, "|", 2)[0]))
			if _, blocked := d.disallowed[key]; blocked {
				continue
			}
			if _, dup := seen[key]; dup {
				continue
			}
			seen[key] = struct{}{}
			targets = append(targets, line)
		}
		applied = strings.Join(targets, "\n")
		slog.Warn("generator discovery lookup failed after re-acquiring the slot; keeping the last-known fleet", "slot", d.slot, "targets", len(targets))
	} else if complete {
		d.retained = nil
	}
	d.lastComplete = complete
	d.lastResolved = len(targets)
	if applied == d.lastApplied {
		return
	}
	if d.vetAdded != nil && d.slot > 0 {
		if added := generatorTargetKeysAdded(targets, d.lastApplied); len(added) > 0 {
			// The check reads the store and DNS, so it runs unlocked; a pass
			// or reconfiguration in between makes this pass stale.
			slot, prior, vet := d.slot, d.lastApplied, d.vetAdded
			d.mu.Unlock()
			withheld := vet(slot, added)
			d.mu.Lock()
			if gen != d.generation || d.slot != slot || d.lastApplied != prior || (d.shouldRun != nil && !d.shouldRun()) {
				return
			}
			if len(withheld) > 0 {
				kept := targets[:0:0]
				for _, entry := range targets {
					if _, drop := withheld[generatorTargetLineKey(entry)]; !drop {
						kept = append(kept, entry)
					}
				}
				targets = kept
				applied = strings.Join(targets, "\n")
				d.lastResolved = len(targets)
				if applied == d.lastApplied {
					return
				}
			}
		}
	}
	d.backend.SetTargets(targets)
	d.lastApplied = applied
	slog.Info("generator fleet updated via DNS discovery", "targets", len(targets))
}

// generatorTargetLineKey is the canonical key of a target line
// ("address|metadata").
func generatorTargetLineKey(line string) string {
	return canonicalGeneratorTargetKey(strings.TrimSpace(strings.SplitN(line, "|", 2)[0]))
}

// generatorTargetKeysAdded lists the keys of targets the applied fleet (its
// lines joined by newlines) does not have.
func generatorTargetKeysAdded(targets []string, applied string) []string {
	prior := make(map[string]struct{})
	for _, line := range strings.Split(applied, "\n") {
		if key := generatorTargetLineKey(line); key != "" {
			prior[key] = struct{}{}
		}
	}
	var added []string
	for _, entry := range targets {
		key := generatorTargetLineKey(entry)
		if _, had := prior[key]; key != "" && !had {
			added = append(added, key)
			prior[key] = struct{}{}
		}
	}
	return added
}

func (d *generatorDiscovery) loop(ctx context.Context) {
	d.runOnce(ctx)
	ticker := time.NewTicker(d.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			d.runOnce(ctx)
		case <-d.wake:
			d.runOnce(ctx)
		}
	}
}

func (s *Server) startGeneratorDiscovery() {
	if s == nil || s.generatorDiscovery == nil || s.discoveryCancel != nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	if !s.launchBackground(func() { s.generatorDiscovery.loop(ctx) }) {
		cancel()
		return
	}
	s.discoveryCancel = cancel
	slog.Info("generator DNS discovery enabled",
		"services", len(s.generatorDiscovery.specs),
		"interval", s.generatorDiscovery.interval)
}
