// Package metricsemantics declares what the metrics the platform ships, and
// the common ones it can read, measure: their evidence kind, which way they
// worsen, their bound, unit and role. It is the only such table; a metric it
// does not hold is read by the keywords in its name (signatures.Describe).
// The package is pure: resolving a query or selector to a table key is its
// owner's work (prometheus.BaseMetric, dynatrace.BaseMetric).
package metricsemantics

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strings"

	"github.com/jasonczech/apexload/pkg/rca/signatures"
)

// Namespaces say what an entry's key names.
const (
	// PrometheusMetric keys are metric names, as a PromQL selector writes
	// them. A key may end in label matchers, {mode="idle"} or
	// {condition="Ready",status!="true"}, for the part of a metric that reads
	// differently; the first such entry in table order applies.
	PrometheusMetric = "prometheus_metric"
	// PrometheusQuery keys are the query IDs of the shipped packs and presets.
	PrometheusQuery = "prometheus_query"
	// DynatraceSelector keys are metric keys, without transformations.
	DynatraceSelector = "dynatrace_selector"
	// Canonical keys are the platform's own metric contracts.
	Canonical = "canonical"
	// OTelMetric keys are OpenTelemetry metric names, which may end in
	// attribute matchers too.
	OTelMetric = "otel_metric"
	// Collector keys are <pack>/<metric> of the collector agent's packs.
	Collector = "collector"
	// CloudWatch and AzureMonitor keys are the providers' metric names.
	CloudWatch   = "cloudwatch"
	AzureMonitor = "azure_monitor"
)

// PackPrometheusPresets names the dashboard's Prometheus query presets among
// the packs that emit an entry.
const PackPrometheusPresets = "prometheus_presets"

// Roles an entry gives its series. They are the engine's series roles.
const (
	RoleCause   = "cause"
	RoleDetail  = "detail"
	RoleContext = "context"
)

// KindNone is how an operator says a metric is evidence of nothing. In the
// table and in a series it is the empty kind.
const KindNone = "none"

// Entry is what one metric measures.
type Entry struct {
	Namespace string `json:"namespace"`
	Key       string `json:"key"`
	// Kind is the evidence kind, "" for a metric that is evidence of none.
	Kind     string `json:"kind,omitempty"`
	Polarity string `json:"polarity"`
	// Bound is the value the metric cannot pass, in Unit; nil when it has
	// none of its own.
	Bound *float64 `json:"bound,omitempty"`
	// LimitedBy is the key, in the same namespace, of the metric that measures
	// the limit: a pool's size, a container's memory limit.
	LimitedBy string `json:"limited_by,omitempty"`
	Unit      string `json:"unit,omitempty"`
	Role      string `json:"role"`
	Label     string `json:"label"`
	// Metrics are the metrics a shipped query reads, any one of which must
	// still be in its expression for its ID to say what it measures.
	Metrics []string `json:"metrics,omitempty"`
	// Inverse says a shipped query falls as those metrics rise. It is needed
	// only where they have no entry of the query's kind to say so.
	Inverse bool `json:"inverse,omitempty"`
	// Packs are the packs and presets that emit it, none for a metric only
	// recognized.
	Packs []string `json:"packs,omitempty"`
}

// ID identifies the entry.
func (e Entry) ID() string { return e.Namespace + "/" + e.Key }

// Semantics is the entry as a series carries it.
func (e Entry) Semantics() signatures.Semantics {
	out := signatures.Semantics{Kind: e.Kind, Polarity: e.Polarity, Unit: e.Unit, Source: signatures.SourceTyped}
	if e.Bound != nil {
		out.Bound = signatures.Bound{Value: *e.Bound, Source: signatures.BoundDeclared}
	}
	if e.LimitedBy != "" {
		out.LimitedBy = e.Namespace + "/" + e.LimitedBy
	}
	if limiting[e.ID()] {
		out.Metric = e.ID()
	}
	return out
}

// Derived is the entry of a value computed from its metric: that is no longer
// what the metric's limit limits, nor itself the limit of another.
func (e Entry) Derived() Entry {
	e.Key, e.LimitedBy = "", ""
	return e
}

// limiting are the entries that measure another's limit.
var limiting = func() map[string]bool {
	out := map[string]bool{}
	for _, e := range table {
		if e.LimitedBy != "" {
			out[e.Namespace+"/"+e.LimitedBy] = true
		}
	}
	return out
}()

var byID = func() map[string]Entry {
	out := make(map[string]Entry, len(table))
	for _, e := range table {
		out[e.ID()] = e
	}
	return out
}()

// All returns every entry, in table order.
func All() []Entry { return slices.Clone(table) }

// Lookup finds the entry of a key.
func Lookup(namespace, key string) (Entry, bool) {
	e, ok := byID[namespace+"/"+key]
	return e, ok
}

// Query finds a shipped query's entry while one of the metrics it was shipped
// with is still among those its expression reads. An edited query that kept
// only its ID is not the shipped one.
func Query(id string, reads []string) (Entry, bool) {
	e, ok := Lookup(PrometheusQuery, id)
	if !ok || !slices.ContainsFunc(e.Metrics, func(m string) bool { return slices.Contains(reads, m) }) {
		return Entry{}, false
	}
	return e, true
}

// Part says what is known of a label of a series, by its query or its own
// labels: that it holds this value alone, or that it never does.
type Part func(label, value string) (only, never bool)

// Labels reads the parts of a series from its own labels.
func Labels(labels map[string]string) Part {
	return func(label, value string) (bool, bool) {
		own, ok := labels[label]
		return ok && own == value, ok && own != value
	}
}

// Metric finds the entry of a Prometheus or OpenTelemetry metric. An entry for
// the part of the metric a series is comes before the metric's own.
func Metric(namespace, name string, part Part) (Entry, bool) {
	for _, p := range parts[namespace+"/"+name] {
		if part != nil && p.holds(part) {
			return p.entry, true
		}
	}
	return Lookup(namespace, name)
}

// memoryBound reports whether the name of a memory metric says how much there may be,
// not how much is in use.
func memoryBound(name string) bool {
	says := func(words []string) bool {
		return slices.ContainsFunc(words, func(word string) bool { return strings.Contains(name, word) })
	}
	return says(boundWords) && !says(useWords)
}

// boundWords name how much memory there may be, and useWords what is in use, also
// where a name has one of the others ("max_usage").
var (
	boundWords = []string{"limit", "request", "capacity", "allocatable", "quota", "reservation", "total", "max"}
	useWords   = []string{"usage", "used", "in_use", "working_set", "rss"}
)

// CountsPageCache reports whether an expression that reads these Prometheus metrics
// takes the page cache for memory in use: all it reads of memory is the cache, or counts
// it in with nothing beside that could take it out again.
func CountsPageCache(reads []string) bool {
	counts, cache, unknown := false, false, false
	for _, name := range reads {
		e, known := Lookup(PrometheusMetric, name)
		switch {
		case e.Kind == signatures.KindMemory && e.Role != RoleDetail:
			return false
		case e.Kind == signatures.KindMemory:
			counts = true
		case pageCache[name]:
			if whole := cacheWithin[name]; whole != "" && slices.Contains(reads, whole) {
				return false
			}
			cache = true
		case !known && strings.Contains(name, "memory") && !memoryBound(name):
			unknown = true
		}
	}
	if cache {
		return !counts && !unknown
	}
	return counts
}

// Flipped is the entry read the other way around, as an edit of its query
// made it: no bound survives that.
func (e Entry) Flipped() Entry {
	switch e.Polarity {
	case signatures.HigherIsWorse:
		e.Polarity = signatures.LowerIsWorse
	case signatures.LowerIsWorse:
		e.Polarity = signatures.HigherIsWorse
	}
	e.Bound = nil
	return e.Derived()
}

// metricPart is an entry for some label values of a metric.
type metricPart struct {
	matchers []partMatcher
	entry    Entry
}

type partMatcher struct {
	label, value string
	not          bool
}

func (p metricPart) holds(part Part) bool {
	for _, m := range p.matchers {
		only, never := part(m.label, m.value)
		if m.not && !never || !m.not && !only {
			return false
		}
	}
	return true
}

var parts = func() map[string][]metricPart {
	out := map[string][]metricPart{}
	for _, e := range table {
		name, matcher, split := strings.Cut(e.Key, "{")
		if e.Namespace != PrometheusMetric && e.Namespace != OTelMetric || !split {
			continue
		}
		part := metricPart{entry: e}
		for _, one := range strings.Split(strings.TrimSuffix(matcher, "}"), ",") {
			label, value, _ := strings.Cut(one, "=")
			label, not := strings.CutSuffix(label, "!")
			part.matchers = append(part.matchers, partMatcher{label: label, value: strings.Trim(value, `"`), not: not})
		}
		id := e.Namespace + "/" + name
		out[id] = append(out[id], part)
	}
	return out
}()

// Kind is an evidence kind an operator can give a metric.
type Kind struct {
	Name, Label string
	// Polarity is the way it worsens unless said otherwise.
	Polarity string
}

// kinds are those a monitored or imported series can be evidence of. What the
// engine measures or judges itself (the run's own dependencies, load
// generators, device crashes, provider events) is not among them.
var kinds = []Kind{
	{KindNone, "Evidence of nothing", signatures.Neutral},
	{signatures.KindCPU, "CPU", signatures.HigherIsWorse},
	{signatures.KindCPUThrottle, "CPU throttling", signatures.HigherIsWorse},
	{signatures.KindMemory, "Memory", signatures.HigherIsWorse},
	{signatures.KindGC, "Garbage collection", signatures.HigherIsWorse},
	{signatures.KindPool, "Connection or worker pool", signatures.HigherIsWorse},
	{signatures.KindThreads, "Threads in use", signatures.HigherIsWorse},
	{signatures.KindThreadQueue, "Work waiting for a thread", signatures.HigherIsWorse},
	{signatures.KindDiskBusy, "Disk time in use", signatures.HigherIsWorse},
	{signatures.KindDiskQueue, "Disk queue", signatures.HigherIsWorse},
	{signatures.KindNetLoss, "Packets lost or sent again", signatures.HigherIsWorse},
	{signatures.KindDBWait, "Database waits", signatures.HigherIsWorse},
	{signatures.KindDBQueryTime, "Database statement time", signatures.HigherIsWorse},
	{signatures.KindDBReplicationLag, "Database replication lag", signatures.HigherIsWorse},
	{signatures.KindCacheHit, "Cache hit ratio", signatures.LowerIsWorse},
	{signatures.KindBreakerOpen, "Circuit breaker open", signatures.HigherIsWorse},
	{signatures.KindScaling, "Replicas, restarts and kills", signatures.HigherIsWorse},
	{signatures.KindReplicasDesired, "Replicas wanted", signatures.HigherIsWorse},
	{signatures.KindReplicasReady, "Replicas ready", signatures.HigherIsWorse},
	{signatures.KindNodeCondition, "Node pressure or not ready", signatures.HigherIsWorse},
	{signatures.KindEviction, "Pod evictions", signatures.HigherIsWorse},
	{signatures.KindDeployEvent, "Deployment under way", signatures.HigherIsWorse},
	{signatures.KindRetries, "Retries", signatures.HigherIsWorse},
	{signatures.KindRateLimit, "Rate limiting", signatures.HigherIsWorse},
	{signatures.KindConsumerLag, "Consumer lag", signatures.HigherIsWorse},
	{signatures.KindRebalance, "Consumer rebalances", signatures.HigherIsWorse},
	{signatures.KindDeadLetters, "Dead letters", signatures.HigherIsWorse},
	{signatures.KindQueueDepth, "Queue depth", signatures.HigherIsWorse},
	{signatures.KindArrivalRate, "Queue arrival rate", signatures.HigherIsWorse},
	{signatures.KindResidenceTime, "Time in queue", signatures.HigherIsWorse},
	{signatures.KindKVCache, "KV cache", signatures.HigherIsWorse},
	{signatures.KindGPUCompute, "GPU compute", signatures.HigherIsWorse},
	{signatures.KindInferenceQueue, "Inference queue", signatures.HigherIsWorse},
	{signatures.KindPreemption, "Inference preemptions", signatures.HigherIsWorse},
	{signatures.KindInferencePhaseTime, "Prefill or decode time", signatures.HigherIsWorse},
	{signatures.KindGPUThermal, "GPU temperature or power", signatures.HigherIsWorse},
	{signatures.KindTTFT, "Time to first token", signatures.HigherIsWorse},
	{signatures.KindTPOT, "Time per output token", signatures.HigherIsWorse},
	{signatures.KindLatency, "Latency", signatures.HigherIsWorse},
	{signatures.KindErrors, "Errors", signatures.HigherIsWorse},
	{signatures.KindThroughput, "Throughput", signatures.LowerIsWorse},
}

// Kinds returns the kinds an operator can give a metric.
func Kinds() []Kind { return slices.Clone(kinds) }

// KindNamed finds a kind an operator can give a metric.
func KindNamed(name string) (Kind, bool) {
	i := slices.IndexFunc(kinds, func(k Kind) bool { return k.Name == name })
	if i < 0 {
		return Kind{}, false
	}
	return kinds[i], true
}

// RoleOf is the role a series has for its kind: what a provider says of
// latency, errors and throughput restates a symptom and is never its cause.
func RoleOf(kind string) string {
	switch kind {
	case "", KindNone, signatures.KindLatency, signatures.KindErrors, signatures.KindThroughput, signatures.KindTTFT, signatures.KindTPOT:
		return RoleContext
	case signatures.KindInferencePhaseTime, signatures.KindGPUThermal:
		// They describe a slow request or a busy GPU, and cause neither.
		return RoleDetail
	}
	return RoleCause
}

// Fingerprint identifies the table exactly; it is part of the engine version.
func Fingerprint() string { return fingerprint(table) }

func fingerprint(entries []Entry) string {
	body, _ := json.Marshal([]any{entries, kinds, pageCache, cacheWithin, boundWords, useWords})
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:6])
}
