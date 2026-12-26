// Package signatures holds the root-cause signatures: each names the
// evidence it needs, what supports and contradicts it, the signatures it
// competes with and the check that would disprove it. The package is pure
// and knows nothing of storage, providers or HTTP.
package signatures

import (
	"cmp"
	"math"
	"slices"
	"sort"
	"sync"
	"time"
)

// Version identifies the signature set; it is part of every analysis's
// frozen inputs.
//
// signatures.v4 added device_app_crash and the app_crash evidence kind.
// signatures.v5 groups support by the entity measured, reads metric names
// more exactly, with their polarity, and says "stayed flat" only of evidence
// judged through the symptom's window.
// signatures.v6 adds downstream_slowdown, downstream_errors and payload_growth,
// judged on the run's own per-dependency series, and lets the kind of failure that rose
// favour a signature. It also adds
// provider_event, signatures that never pass a ceiling of confidence,
// load_generator and broker_backlog.
// signatures.v7 reads what a metric measures from its declaration
// (metricsemantics) or an operator's decision before its name. It adds
// cpu_throttling, whose evidence was CPU's before, disk_io_saturation,
// network_loss, thread_exhaustion, cache_miss_storm, slow_query,
// replication_lag, circuit_breaker, node_pressure, autoscaling_lag and
// deployment_change.
// signatures.v8 reads how near its limit a resource stayed: it supports a
// cause of a symptom that was there throughout (JudgeState), adds to one a
// change supports, and room left is a reason against one. It adds
// capacity_limit, for what bends as the load grows (JudgeBend), and
// change_introduced, for what only the way the run was set up explains. An
// observation whose onset is unordered with the symptom's weighs more for
// each other sign that it came first. A signature declares those it leads to.
// signatures.v9 adds device_resource_pressure, device_memory_growth,
// device_thermal and device_ui_jank, judged on what a run's mobile devices
// sampled, and device_harness_latency, on the way to them.
// signatures.v10 no longer orders what was measured on the symptom's own requests
// (Observation.SameRequests).
const Version = "signatures.v10"

// Evidence kinds: what a series measures.
const (
	KindLatency        = "latency"
	KindErrors         = "errors"
	KindThroughput     = "throughput"
	KindCPU            = "cpu"
	KindMemory         = "memory"
	KindGC             = "gc"
	KindPool           = "pool"
	KindConsumerLag    = "consumer_lag"
	KindRebalance      = "rebalance"
	KindDeadLetters    = "dead_letters"
	KindRetries        = "retries"
	KindScaling        = "scaling"
	KindDBWait         = "db_wait"
	KindDNS            = "dns"
	KindConnect        = "connect"
	KindTLS            = "tls"
	KindKVCache        = "kv_cache"
	KindGPUCompute     = "gpu_compute"
	KindInferenceQueue = "inference_queue"
	KindPreemption     = "preemption"
	KindRateLimit      = "rate_limit"
	KindTTFT           = "ttft"
	KindTPOT           = "tpot"
	// KindCPUThrottle is how much a CPU limit held a container back.
	KindCPUThrottle = "cpu_throttle"
	// KindDiskBusy is how much of the time a disk was serving requests, and
	// KindDiskQueue how many waited for it.
	KindDiskBusy  = "disk_busy"
	KindDiskQueue = "disk_queue"
	// KindNetLoss is packets the target's hosts and pods dropped, and TCP
	// segments they sent again.
	KindNetLoss = "net_loss"
	// KindThreads is worker threads in use, and KindThreadQueue the work
	// waiting for one.
	KindThreads     = "threads"
	KindThreadQueue = "thread_queue"
	// KindCacheHit is the share of lookups a cache answered; it worsens as it
	// falls.
	KindCacheHit = "cache_hit"
	// KindDBQueryTime is how long a database's statements took, and
	// KindDBReplicationLag how far its replicas were behind.
	KindDBQueryTime      = "db_query_time"
	KindDBReplicationLag = "db_replication_lag"
	// KindBreakerOpen is a circuit breaker letting no calls through.
	KindBreakerOpen = "breaker_open"
	// KindNodeCondition is a cluster node under pressure or not ready, and
	// KindEviction pods a node evicted.
	KindNodeCondition = "node_condition"
	KindEviction      = "eviction"
	// KindReplicasDesired is how many replicas a workload should have, and
	// KindReplicasReady how many could serve.
	KindReplicasDesired = "replicas_desired"
	KindReplicasReady   = "replicas_ready"
	// KindDeployEvent is a deployment, rollout or rollback, as a provider
	// recorded it or as replicas not yet on the new version show it.
	KindDeployEvent = "deploy_event"
	// KindInferencePhaseTime is the prefill or decode part of an inference
	// request, and KindGPUThermal a GPU's temperature or power: they describe
	// what other kinds are evidence of.
	KindInferencePhaseTime = "inference_phase_time"
	KindGPUThermal         = "gpu_thermal"
	// KindAppCrash is a device's app crashes and not-responding events
	// (a mobile observer's crash count per interval window).
	KindAppCrash = "app_crash"
	// KindDeviceCPU is the app's share of its device's whole CPU,
	// KindDeviceMemory the memory it held, KindDeviceTemperature the device's
	// battery temperature and KindDeviceJank how late the app drew its frames.
	KindDeviceCPU         = "device_cpu"
	KindDeviceMemory      = "device_memory"
	KindDeviceTemperature = "device_temperature"
	KindDeviceJank        = "device_jank"
	// KindDeviceHarness is how long the way to the devices took: the round trip
	// to their hub, or its commands where that was not measured.
	KindDeviceHarness = "device_harness"
	// KindDownstreamLatency and KindDownstreamErrors are a dependency's
	// server time and error rate as the run's requests to it measured them:
	// causes, apart from the latency and errors a symptom is made of.
	KindDownstreamLatency = "downstream_latency"
	KindDownstreamErrors  = "downstream_errors"
	// KindPayloadSize is the mean size of a dependency's responses.
	KindPayloadSize = "payload_size"
	// KindProviderEvent is what a monitoring provider recorded as happening:
	// problems, changes, firing alerts, targets down, bursts of error logs.
	KindProviderEvent = "provider_event"
	// KindGeneratorPressure is a load generator running short: its CPU,
	// memory, ports or garbage collection, packets it lost, and requests its
	// own limits refused.
	KindGeneratorPressure = "generator_pressure"
	// KindValidityAnomaly is a slowdown or missed arrivals the run's validity
	// found while its generators were healthy. It is judged, not measured by
	// a series.
	KindValidityAnomaly = "validity_anomaly"
)

// Directions an anomaly moves in.
const (
	Increase = "increase"
	Decrease = "decrease"
)

// Kinds of failure a signature can explain, as the engine's error taxonomy
// names them, with rate limiting (HTTP 429) told apart from other 4xx.
const (
	ErrorsConnection  = "connection"
	ErrorsHTTP5xx     = "http_5xx"
	ErrorsRateLimited = "http_429"
	// ErrorsResourceLimit are requests a load generator's own limits refused.
	ErrorsResourceLimit = "resource_limit"
	// ErrorsOther are failures whose text names no kind: a transaction that
	// only says it failed is one, whatever its requests failed with.
	ErrorsOther = "other"
)

var errorLabels = map[string]string{ErrorsConnection: "connection errors", ErrorsHTTP5xx: "HTTP 5xx responses", ErrorsRateLimited: "HTTP 429 responses", ErrorsResourceLimit: "requests the load generator's own limits refused"}

// Order of an observation's onset against the symptom's: earlier by more
// than both onsets' uncertainties, later by more than that, or neither.
const (
	Precedes  = "precedes"
	Unordered = "unordered"
	Follows   = "follows"
)

// Verdicts. A signature that cannot explain the symptom's kind is not
// applicable, which is neither evidence for nor against it.
const (
	Supported       = "supported"
	Contradicted    = "contradicted"
	MissingEvidence = "missing_evidence"
	NotApplicable   = "not_applicable"
)

// Observation is one anomaly as a signature sees it.
type Observation struct {
	AnomalyID string
	Series    string
	Kind      string
	Direction string
	PeakZ     float64
	// Order is the onset's order against the symptom.
	Order string
	// For an unordered one, what else speaks for its coming first: Lagged, that
	// the symptom's changes follow its own through the run; Dose, that the two
	// were larger together; CoRecovered, that they ended together.
	Lagged, Dose, CoRecovered bool
	// SameRequests says the graph connects it to the symptom and it was measured on
	// the requests that is made of, so neither its onset nor anything else the two
	// share speaks for its coming first: it is unordered with the symptom, or
	// follows it.
	SameRequests bool
	// LoadCoincident means the onset fell at a load step.
	LoadCoincident bool
	// Connected means the series was reached through the run's graph from
	// the symptom's dependencies.
	Connected bool
	// Placed says, of a connected one, that the graph leads to what it is of, not
	// only to the monitor source that measured it.
	Placed bool
	// Entity is what the series measures (a graph node rolled up to its
	// parent, else the series' source and metric). Replicas of one entity
	// count once, so a score does not grow with the number of series.
	Entity string
	// Growth is how many times its earlier value the series grew to, 0 when
	// that is not known.
	Growth float64
	// Minor says it accounts for little of the symptom's change.
	Minor bool
	// DownloadMs is how long the symptom's own calls to what the series
	// measures took to download before it slowed, all of it when DownloadKnown
	// and else at least that.
	DownloadMs    float64
	DownloadKnown bool
	// Replicas is how the replicas wanted of the workload a KindReplicasDesired
	// or KindReplicasReady series counts compare with those ready, nil when that
	// was not measured.
	Replicas *ReplicaGap
	// Outlasted is how long the symptom went on once this was last back to normal, 0
	// when it was not or is an event, which is over at once.
	Outlasted time.Duration
	// AtBound says a count of threads was at or near the most there can be.
	AtBound bool
	// Recovered says, of a symptom, that it ended before its load level did.
	Recovered bool
	// Superseded says, of a symptom, that a larger change of it began first.
	Superseded bool
	// Beside is how what tells the observation's cause from another moved on
	// the same thing: a database's waits beside its statement time, a
	// container's CPU beside its throttling, a device's CPU and frames beside
	// its temperature. Its Any is false when nothing
	// measured that there.
	Beside Availability
}

// ReplicaGap compares a workload's wanted replicas with its ready ones.
type ReplicaGap struct {
	// Short means fewer were ready than wanted as the symptom began.
	Short bool
	// NotMissed says, of ready replicas that became fewer, that each time nearly all of
	// those then wanted were left, or as many were ready again before the symptom: what
	// it is short of is not those that went.
	NotMissed bool
	// Untold says that what was measured does not show how many were wanted as they
	// went, so a scale-in is not told from a loss.
	Untold bool
	// ReadyFor is how long the symptom lasted once all were ready, 0 when
	// they never were.
	ReadyFor time.Duration
}

// Availability says whether any series measured a kind, and whether one
// was connected to the symptom. Partial says a series of the kind was left
// out because detection cut some of its anomalies in the symptom's window:
// the kind's silence there is then no contradiction.
type Availability struct {
	Any       bool
	Connected bool
	// ConnectedSeries are the series that are.
	ConnectedSeries []string
	Partial         bool
	// Unjudged means a series of the kind was not judged through the
	// symptom's window, so its silence there is no contradiction.
	Unjudged bool
	// Learning says that is because its baseline was still being built.
	Learning bool
	// Unmeasured names what the symptom depends on that no series of the kind
	// measured, so the others' silence is no contradiction either.
	Unmeasured string
	// Slight are the kind's changes too small to explain the symptom, over before
	// it, or that an earlier episode of it already accounts for, each as a reason.
	Slight []string
	// SlightConnected says one of those is connected to the symptom.
	SlightConnected bool
	// Names are what validity found, for KindValidityAnomaly.
	Names []string
	// Up and Down say a series of the kind moved that way around the
	// symptom; EarlierUp and EarlierDown how long before its onset one had
	// already moved, ahead of the window a cause may begin in.
	Up, Down bool
	// Counted means something the kind was measured on had only how often it
	// began counted, and nothing timed: a few that lasted long leave such a
	// count flat, so its silence shows nothing.
	Counted                bool
	EarlierUp, EarlierDown time.Duration
	// Held says, for a kind that did not move, that some of it stayed at or
	// near its limit all along, and Room how much of its limit all of it left.
	// NoLimit says its limit is not known, so neither is what its silence
	// shows.
	Held, Room string
	NoLimit    bool
}

// earlier is how long before the symptom the kind had already moved in a
// direction; "" is either.
func (a Availability) earlier(direction string) time.Duration {
	switch direction {
	case Increase:
		return a.EarlierUp
	case Decrease:
		return a.EarlierDown
	}
	return max(a.EarlierUp, a.EarlierDown)
}

// otherWay reports whether the kind moved against a direction.
func (a Availability) otherWay(direction string) bool {
	return direction == Increase && a.Down || direction == Decrease && a.Up
}

// Context is what a signature judges for one symptom.
type Context struct {
	Symptom Observation
	// Observations are the other anomalies in the symptom's window.
	Observations []Observation
	Available    map[string]Availability
	// States are what stayed at its limit at the load the symptom began at.
	States []State
	// Phase is where the symptom transaction's extra time went, when its
	// time anatomy had enough samples to say; nil otherwise.
	Phase *PhaseShift
	// ErrorClass is the kind of failure behind most of an error symptom's
	// rise, or "" when none dominates or it is not known.
	ErrorClass string
	// Related reports whether the run's graph relates what two observations are
	// of, so that they are not each a cause by itself; nil relates none.
	Related func(a, b Observation) bool
	// Weights score what is found; nil is DefaultWeights.
	Weights *Weights
}

func (c Context) weights() Weights {
	if c.Weights == nil {
		return DefaultWeights
	}
	return *c.Weights
}

// Indicator is an evidence kind and the direction that supports a
// signature.
type Indicator struct {
	Kind      string
	Direction string
}

// Signature is one root-cause pattern.
type Signature struct {
	Name string
	// Title names the signature for people, on every surface. It is wording,
	// so it is no part of the fingerprint: a new title re-analyzes nothing.
	Title string
	// Required evidence: at least one of these kinds must have been measured
	// for the signature to be judged.
	Required []string
	// RequiresAll says every one of them must have been.
	RequiresAll bool
	Indicators  []Indicator
	// Refuses says why an observation of an indicator is no support after all,
	// "" when it is, and whether that is only for want of evidence.
	Refuses func(Observation) (reason string, unknown bool)
	// Principal, when set, is the indicator kind the others only add to: while
	// it has not risen in time they support nothing.
	Principal string
	// Symptoms are the symptom kinds the signature can explain.
	Symptoms  []string
	Competing []string
	// LeadsTo are the signatures this one is known to cause in turn, none of
	// which leads back to it.
	LeadsTo       []string
	Falsification string
	// DisproofNeeds says why no run can make the falsification check by itself,
	// "" when what it measures can. Disproof then judges the check where the
	// signature's evidence, connected to the symptom, moved; nil when that alone
	// says it holds.
	DisproofNeeds string
	Disproof      func(ctx Context, r Result, connected []Observation) Falsification
	// NeedsPlace says the check is about where the symptom's dependencies ran, so
	// evidence that only its monitor source connects does not make it.
	NeedsPlace bool
	// Phases are the request phases whose growth in the symptom
	// transaction's extra time corroborates the signature.
	Phases []PhaseIndicator
	// ErrorClasses are the kinds of failure that favour the signature.
	ErrorClasses []string
	// Extra adds signature-specific support or contradiction.
	Extra func(Context, *Result)
	// InWindow: an indicator after the symptom's onset, still inside its
	// window, is weak support rather than a contradiction (events such as
	// crashes keep feeding a symptom already under way); full support needs
	// one at or before the onset.
	InWindow bool
	// Ceiling is the most confidence the signature allows whatever supports
	// it ("" for no limit), and CeilingReason why.
	Ceiling, CeilingReason string
}

// Result is a signature's verdict for one symptom.
type Result struct {
	Signature     string
	Verdict       string
	Supporting    []Observation
	Contradicting []Observation
	// States are what stayed at its limit, for the signature.
	States []State
	// Reasons explain contradictions that are absences: a measured indicator
	// that stayed within its baseline while nothing supported the signature.
	Reasons []string
	// Notes explain what strengthened the signature.
	Notes   []string
	Missing []string
	// Partial are the signature's kinds whose series detection partly cut
	// in the symptom's window (Availability.Partial).
	Partial []string
	// Unjudged are the indicator kinds that were not judged through the
	// symptom's window.
	Unjudged []string
	Score    float64
	// Refuted says what has to do with the symptom rules the signature out: every
	// kind it could show by was judged on something connected to the symptom and
	// speaks against it, or where the symptom's own time went does. What a series
	// nothing connects to the symptom did is weak evidence, and one kind says
	// nothing of another that was not measured or judged.
	Refuted bool
	// PhaseSupported says the symptom transaction's phase shift
	// strengthened the signature; PhaseContradicted that it weakened it.
	PhaseSupported    bool
	PhaseContradicted bool
	// PhaseExplained says the size of the change accounts for the phase's
	// growth, as payload_growth judges it.
	PhaseExplained bool
}

// NoteUnderWay explains support from an InWindow indicator that began after
// the symptom.
const NoteUnderWay = "it happened during a symptom already under way: it began after its onset, so it is weak evidence of its cause"

// Judge decides a signature for one symptom: missing evidence when none of
// its required kinds was measured; supported when indicators moved in the
// right direction no later than the symptom and outweigh what contradicts
// it; contradicted otherwise.
func (s Signature) Judge(ctx Context) Result {
	r, w := Result{Signature: s.Name}, ctx.weights()
	if len(s.Symptoms) > 0 && !slices.Contains(s.Symptoms, ctx.Symptom.Kind) {
		r.Verdict = NotApplicable
		return r
	}
	for _, kind := range s.Required {
		if ctx.Available[kind].Partial {
			r.Partial = append(r.Partial, kind)
		}
	}
	measured := false
	for _, kind := range s.Required {
		if ctx.Available[kind].Any {
			measured = true
		} else {
			r.Missing = append(r.Missing, kind)
		}
	}
	if !measured || s.RequiresAll && len(r.Missing) > 0 {
		r.Verdict = MissingEvidence
		return r
	}
	r.Missing = nil
	led := s.Principal == "" || slices.ContainsFunc(ctx.Observations, func(o Observation) bool {
		return o.Kind == s.Principal && o.Order != Follows && s.indicates(o)
	})
	moved := map[string]bool{}
	refused, unknown := []string{}, map[string]bool{}
	// against are the kinds something connected to the symptom speaks against.
	against := map[string]bool{}
	var support, late []contribution
	// After-onset (InWindow) support is weak and, however many series give
	// it (one per device), adds at most what one unordered observation
	// would: the strongest's weight as if unordered.
	var underWay, underWayCap float64
	for _, o := range ctx.Observations {
		indicator := s.indicates(o)
		if !indicator || !led && o.Kind != s.Principal {
			continue
		}
		moved[o.Kind] = true
		if s.Refuses != nil {
			if reason, lacking := s.Refuses(o); reason != "" {
				refused = append(refused, reason)
				if lacking {
					unknown[o.Kind] = true
				} else if o.Connected {
					against[o.Kind] = true
				}
				continue
			}
		}
		if o.Order == Follows && s.InWindow {
			r.Supporting = append(r.Supporting, o)
			underWay += w.Of(o) * w.FollowsInWindow
			unordered := o
			unordered.Order = Unordered
			underWayCap = math.Max(underWayCap, w.Of(unordered))
			r.Notes = append(r.Notes, NoteUnderWay)
			continue
		}
		if o.Order == Follows && slices.ContainsFunc(ctx.Observations, func(other Observation) bool {
			return other.Order != Follows && s.indicates(other) && ctx.separate(o, other)
		}) {
			// Each dependency or database is a cause of its own: one that slowed
			// later does not speak against one that slowed in time.
			r.Notes = append(r.Notes, o.Series+" changed too, but only after the symptom began")
			continue
		}
		if o.Order == Follows {
			against[o.Kind] = against[o.Kind] || o.Connected
			r.Contradicting = append(r.Contradicting, o)
			late = append(late, contributionOf(o, w.PenaltyFollows))
			continue
		}
		r.Supporting = append(r.Supporting, o)
		support = append(support, contributionOf(o, w.Of(o)))
	}
	r.Score += w.grouped(support) - w.grouped(late)
	r.Score += math.Min(underWay, underWayCap)
	if len(support) > 0 && r.Score > 0 {
		s.addStates(w, ctx.States, &r)
	}
	// An indicator that stayed flat contradicts, unless another of the
	// signature's indicators supports it: CPU pressure needs no memory
	// pressure beside it. It stayed flat only if it was judged through the
	// window and had not already moved.
	explained := false
	if len(r.Supporting) == 0 {
		r.Reasons = append(r.Reasons, refused...)
		explained = len(refused) > 0 && len(unknown) == 0
		for kind := range unknown {
			r.Unjudged = append(r.Unjudged, kind)
		}
	}
	for _, indicator := range s.Indicators {
		available := ctx.Available[indicator.Kind]
		if s.Principal != "" && indicator.Kind != s.Principal {
			continue
		}
		if !available.Any || available.Partial || moved[indicator.Kind] || len(r.Supporting) > 0 {
			continue
		}
		r.Reasons = append(r.Reasons, available.Slight...)
		against[indicator.Kind] = against[indicator.Kind] || available.SlightConnected
		if available.Unmeasured != "" {
			r.Unjudged = append(r.Unjudged, indicator.Kind)
			r.Reasons = append(r.Reasons, KindLabel(indicator.Kind)+" was not measured for "+available.Unmeasured)
			continue
		}
		switch lead := available.earlier(indicator.Direction); {
		case len(available.Slight) > 0:
			explained = true
		case lead > 0:
			explained = true
			against[indicator.Kind] = against[indicator.Kind] || available.Connected
			r.Reasons = append(r.Reasons, KindLabel(indicator.Kind)+" had already moved "+lead.Round(time.Second).String()+" before the symptom, too early to count as its cause")
		case available.otherWay(indicator.Direction):
			explained = true
			against[indicator.Kind] = against[indicator.Kind] || available.Connected
			r.Reasons = append(r.Reasons, KindLabel(indicator.Kind)+" moved the other way")
		case available.Unjudged:
			r.Unjudged = append(r.Unjudged, indicator.Kind)
			why := KindLabel(indicator.Kind) + " was not judged through the symptom's window"
			if available.Learning {
				why += ": what is usual for it was still being learned too shortly before the symptom began"
			}
			r.Reasons = append(r.Reasons, why)
		case available.Counted:
			r.Unjudged = append(r.Unjudged, indicator.Kind)
			r.Reasons = append(r.Reasons, KindLabel(indicator.Kind)+" was only counted where nothing timed it: a few that lasted long would not have moved the count")
		case available.Held != "":
			// The same before the symptom as during it: no cause of the change,
			// and nothing against one either.
			explained = true
			r.Reasons = append(r.Reasons, available.Held)
		default:
			explained = true
			if available.Connected && !available.NoLimit {
				r.Score -= w.PenaltyFlat
				against[indicator.Kind] = true
			} else {
				r.Score -= w.PenaltyFlatLoose
			}
			r.Reasons = append(r.Reasons, cmp.Or(available.Room, KindLabel(indicator.Kind)+" stayed within its baseline"))
		}
	}
	refuted, lacking := s.ruledOut(ctx, against, unknown)
	r.Refuted, r.Reasons = refuted, append(r.Reasons, lacking...)
	if s.Extra != nil {
		score := r.Score
		s.Extra(ctx, &r)
		// It weighs what was measured beside the support against it.
		r.Refuted = r.Refuted || r.Score < score && slices.ContainsFunc(r.Supporting, func(o Observation) bool { return o.Connected })
	}
	// Like a phase, the kind of failure never turns a contradicted signature
	// into a hypothesis.
	if slices.Contains(s.ErrorClasses, ctx.ErrorClass) && len(r.Supporting) > 0 && r.Score > 0 {
		r.Score += w.BonusErrorClass
		r.Notes = append(r.Notes, "most of the added failures are "+errorLabels[ctx.ErrorClass])
	}
	// Phase attribution only strengthens a signature the rest of its
	// evidence already supports, so it is applied last.
	s.judgePhases(w, ctx.Phase, &r)
	r.Refuted = r.Refuted || r.PhaseContradicted
	r.Reasons, r.Notes, r.Unjudged = uniqueSorted(r.Reasons), uniqueSorted(r.Notes), uniqueSorted(r.Unjudged)
	switch {
	case len(r.Supporting) > 0 && r.Score > 0:
		r.Verdict = Supported
	case len(r.Supporting) == 0 && len(r.Contradicting) == 0 && !explained && len(r.Unjudged) > 0:
		// Nothing moved, and nothing was watched closely enough to say it
		// stayed flat.
		r.Verdict, r.Score = MissingEvidence, 0
	default:
		r.Verdict = Contradicted
	}
	r.Refuted = r.Refuted && r.Verdict == Contradicted
	return r
}

// ruledOut reports whether every kind the signature could show by speaks against
// it on something connected to the symptom, none of it left unjudged there. When
// only some do, lacking says which were not measured there.
func (s Signature) ruledOut(ctx Context, against, unknown map[string]bool) (refuted bool, lacking []string) {
	if len(against) == 0 {
		return false, nil
	}
	refuted, some := true, false
	for _, kind := range s.checkedKinds() {
		a := ctx.Available[kind]
		if !against[kind] || unknown[kind] || a.Partial || a.Unjudged || a.Counted || a.Unmeasured != "" {
			refuted = false
		}
		some = some || against[kind]
		if !against[kind] && (!a.Any || !a.Connected) {
			lacking = append(lacking, notMeasuredThere(kind))
		}
	}
	if !some {
		return refuted, nil
	}
	return refuted, lacking
}

func notMeasuredThere(kind string) string {
	return KindLabel(kind) + " was not measured on what the symptom depends on"
}

// decisive are the supporting observations a check of what was measured beside
// them reads: the connected ones, when any is.
func (r Result) decisive() []Observation {
	if connected := slices.DeleteFunc(slices.Clone(r.Supporting), func(o Observation) bool { return !o.Connected }); len(connected) > 0 {
		return connected
	}
	return r.Supporting
}

// separate reports whether two observations of a kind are each a candidate cause
// by itself. Every dependency, event or device is; databases, pools and workloads
// are when they are not the same one, nor related by the graph.
func (c Context) separate(a, b Observation) bool {
	if a.Kind != b.Kind {
		return false
	}
	switch a.Kind {
	case KindDownstreamLatency, KindDownstreamErrors, KindPayloadSize, KindProviderEvent, KindGeneratorPressure,
		KindDeviceCPU, KindDeviceMemory, KindDeviceTemperature, KindDeviceJank, KindDeviceHarness:
		return true
	case KindDBWait, KindDBQueryTime, KindDBReplicationLag, KindPool, KindReplicasReady:
		return a.thing() != b.thing() && (c.Related == nil || !c.Related(a, b))
	}
	return false
}

// thing names what an observation is of.
func (o Observation) thing() string { return cmp.Or(o.Entity, o.Series, o.AnomalyID) }

func (s Signature) indicates(o Observation) bool {
	for _, i := range s.Indicators {
		if i.Kind == o.Kind && (i.Direction == "" || i.Direction == o.Direction) {
			return true
		}
	}
	return false
}

// contribution is one observation's part of a score.
type contribution struct {
	kind, entity, anomaly string
	weight                float64
}

func contributionOf(o Observation, weight float64) contribution {
	return contribution{kind: o.Kind, entity: o.thing(), anomaly: o.AnomalyID, weight: weight}
}

// grouped sums contributions with diminishing returns: the strongest per
// (kind, entity), then within a kind the i-th strongest entity scaled by
// SupportDecay^i, and the kinds added together.
func (w Weights) grouped(items []contribution) float64 {
	sort.SliceStable(items, func(i, j int) bool {
		a, b := items[i], items[j]
		if a.kind != b.kind {
			return a.kind < b.kind
		}
		if a.weight != b.weight {
			return a.weight > b.weight
		}
		return a.anomaly < b.anomaly
	})
	total, scale, kind := 0.0, 1.0, ""
	seen := map[string]bool{}
	for _, c := range items {
		if c.kind != kind {
			kind, scale = c.kind, 1.0
			clear(seen)
		}
		if seen[c.entity] {
			continue
		}
		seen[c.entity] = true
		total += c.weight * scale
		scale *= w.SupportDecay
	}
	return total
}

// Of scores one supporting observation, larger for stronger anomalies.
func (w Weights) Of(o Observation) float64 {
	score := 1 + math.Min(math.Abs(o.PeakZ), w.ZCap)/w.ZCap
	if !o.Connected {
		score *= w.Unconnected
	}
	if o.Order == Unordered {
		order := w.Unordered
		if o.Lagged {
			order += w.BonusLagged
		}
		if o.Dose {
			order += w.BonusDose
		}
		if o.CoRecovered {
			order += w.BonusCoRecovered
		}
		score *= math.Min(order, 1)
	}
	return score
}

// First reports whether the observation is known to have come before the
// symptom: by its onset, or by the lag the two show through the run.
func (o Observation) First() bool { return o.Order == Precedes || o.Order == Unordered && o.Lagged }

func uniqueSorted(values []string) []string {
	sort.Strings(values)
	return slices.Compact(values)
}

// All is the signature set, in a fixed order.
func All() []Signature {
	return []Signature{
		ResourcePressure, GarbageCollection, PoolExhaustion, ConsumerLag, Rebalance,
		DeadLetters, Retries, ColdStart, DatabaseWait, NetworkPhase,
		KVCacheSaturation, GPUComputeSaturation, InferenceQueueing, RateLimited,
		DeviceAppCrash, DownstreamSlowdown, DownstreamErrors, PayloadGrowth, ProviderEvent, LoadGenerator, BrokerBacklog,
		CPUThrottling, DiskIOSaturation, NetworkLoss, ThreadExhaustion,
		CacheMissStorm, SlowQuery, ReplicationLag, CircuitBreaker,
		NodePressure, AutoscalingLag, ReplicasLost, DeploymentChange, CapacityLimit,
		ChangeIntroduced,
		DeviceResourcePressure, DeviceMemoryGrowth, DeviceThermal, DeviceUIJank, DeviceHarnessLatency,
	}
}

var titles = sync.OnceValue(func() map[string]string {
	out := map[string]string{}
	for _, s := range All() {
		out[s.Name] = s.Title
	}
	return out
})

// Title is a signature's title, or empty for a name the set does not have.
func Title(name string) string { return titles()[name] }

// symptomsOfService are the symptoms a service-side cause explains.
var symptomsOfService = []string{KindLatency, KindErrors, KindThroughput}

// symptomsOfInference are the symptoms an inference-serving cause explains.
var symptomsOfInference = []string{KindLatency, KindErrors, KindThroughput, KindTTFT, KindTPOT}

// AboutInference reports whether a signature is about serving a model, and
// AboutMessaging about a message broker or its consumers.
func AboutInference(name string) bool {
	return name == KVCacheSaturation.Name || name == GPUComputeSaturation.Name || name == InferenceQueueing.Name
}

func AboutMessaging(name string) bool {
	return name == ConsumerLag.Name || name == Rebalance.Name || name == DeadLetters.Name || name == BrokerBacklog.Name
}
