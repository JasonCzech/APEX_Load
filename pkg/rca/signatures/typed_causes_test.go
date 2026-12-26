package signatures

import (
	"slices"
	"strings"
	"testing"
	"time"
)

// symptomFor is a symptom the signature explains.
func symptomFor(s Signature) Observation {
	symptom := latencySymptom()
	if !slices.Contains(s.Symptoms, symptom.Kind) {
		symptom.Kind = s.Symptoms[0]
	}
	return symptom
}

// availableFor is that kind measured, beside the others a signature that needs
// all of its kinds must have.
func availableFor(s Signature, kind string) map[string]Availability {
	out := map[string]Availability{kind: {Any: true, Connected: true}}
	for _, other := range s.Required {
		if s.RequiresAll {
			out[other] = Availability{Any: true, Connected: true}
		}
	}
	return out
}

// typedCauses are the signatures on kinds a metric declares, with each kind
// that alone supports them.
var typedCauses = map[string]struct {
	signature Signature
	kinds     []string
}{
	"cpu_throttling":     {CPUThrottling, []string{KindCPUThrottle}},
	"disk_io_saturation": {DiskIOSaturation, []string{KindDiskBusy, KindDiskQueue}},
	"network_loss":       {NetworkLoss, []string{KindNetLoss}},
	"thread_exhaustion":  {ThreadExhaustion, []string{KindThreads, KindThreadQueue}},
	"cache_miss_storm":   {CacheMissStorm, []string{KindCacheHit}},
	"slow_query":         {SlowQuery, []string{KindDBQueryTime}},
	"replication_lag":    {ReplicationLag, []string{KindDBReplicationLag}},
	"circuit_breaker":    {CircuitBreaker, []string{KindBreakerOpen}},
	"node_pressure":      {NodePressure, []string{KindNodeCondition, KindEviction}},
	"autoscaling_lag":    {AutoscalingLag, []string{KindReplicasDesired}},
	"replicas_lost":      {ReplicasLost, []string{KindReplicasReady}},
	"deployment_change":  {DeploymentChange, []string{KindDeployEvent}},
}

func TestTypedCauses(t *testing.T) {
	for name, tc := range typedCauses {
		s := tc.signature
		if s.Name != name || !slices.ContainsFunc(All(), func(other Signature) bool { return other.Name == name }) || !strings.HasPrefix(s.Falsification, "This is wrong if ") {
			t.Errorf("%s is incompletely declared: %+v", name, s)
		}
		for _, competing := range s.Competing {
			if !slices.ContainsFunc(All(), func(other Signature) bool { return other.Name == competing }) {
				t.Errorf("%s competes with %s, which is none", name, competing)
			}
		}
		for _, kind := range tc.kinds {
			available := availableFor(s, kind)
			worse, better := Increase, Decrease
			if s.Indicators[0].Direction == Decrease {
				worse, better = better, worse
			}
			judge := func(direction, order string) Result {
				ctx := Context{Symptom: symptomFor(s), Available: available}
				if direction != "" {
					ctx.Observations = []Observation{{AnomalyID: "cause", Kind: kind, Direction: direction, PeakZ: 8, Order: order, Connected: true, Replicas: &ReplicaGap{Short: true}}}
				}
				return s.Judge(ctx)
			}
			if r := judge(worse, Precedes); r.Verdict != Supported || r.Score <= 0 {
				t.Errorf("%s on %s before the symptom: %+v", name, kind, r)
			}
			if r := judge("", ""); r.Verdict != Contradicted || len(r.Reasons) == 0 {
				t.Errorf("%s on a flat %s: %+v", name, kind, r)
			}
			if r := judge(better, Precedes); r.Verdict != Contradicted {
				t.Errorf("%s on a better %s: %+v", name, kind, r)
			}
			before, later := judge(worse, Unordered), judge(worse, Follows)
			if (later.Verdict == Supported) != s.InWindow || later.Score >= before.Score || slices.Contains(later.Notes, NoteUnderWay) != s.InWindow {
				t.Errorf("%s on a later %s: %+v", name, kind, later)
			}
		}
		if r := s.Judge(Context{Symptom: symptomFor(s), Available: map[string]Availability{}}); r.Verdict != MissingEvidence || len(r.Missing) != len(s.Required) {
			t.Errorf("%s with nothing measured: %+v", name, r)
		}
	}
}

// Throttling is a limit being reached: CPU that is flat or up agrees, CPU that
// fell does not.
func TestThrottlingBesideCPU(t *testing.T) {
	judge := func(cpu Availability) Result {
		// Whatever another host's CPU did.
		return CPUThrottling.Judge(Context{Symptom: latencySymptom(), Available: map[string]Availability{KindCPUThrottle: {Any: true, Connected: true}, KindCPU: {Any: true, Connected: true, Down: true}},
			Observations: []Observation{{Kind: KindCPUThrottle, Direction: Increase, PeakZ: 8, Order: Precedes, Connected: true, Beside: cpu}}})
	}
	flat, up, down := judge(Availability{Any: true}), judge(Availability{Any: true, Up: true}), judge(Availability{Any: true, Down: true})
	if len(flat.Reasons) != 0 || len(up.Reasons) != 0 || flat.Score != up.Score {
		t.Errorf("flat %+v up %+v", flat, up)
	}
	if len(down.Reasons) != 1 || down.Score >= flat.Score {
		t.Errorf("down %+v", down)
	}
	// Throttling is no longer CPU pressure.
	if r := ResourcePressure.Judge(Context{Symptom: latencySymptom(), Available: map[string]Availability{KindCPUThrottle: {Any: true}}}); r.Verdict != MissingEvidence {
		t.Errorf("%+v", r)
	}
}

// Statement time includes waiting: only a lock wait measured flat tells a slow
// query from it.
func TestSlowQueryBesideWaits(t *testing.T) {
	judge := func(wait Availability) Result {
		// Another database's waits, flat, tell nothing.
		return SlowQuery.Judge(Context{Symptom: latencySymptom(), Available: map[string]Availability{KindDBQueryTime: {Any: true, Connected: true}, KindDBWait: {Any: true, Connected: true}},
			Observations: []Observation{{Kind: KindDBQueryTime, Direction: Increase, PeakZ: 8, Order: Precedes, Connected: true, Beside: wait}}})
	}
	flat := judge(Availability{Any: true, Connected: true})
	if flat.Verdict != Supported || len(flat.Reasons) != 0 {
		t.Errorf("waits flat: %+v", flat)
	}
	for name, wait := range map[string]Availability{"not measured": {}, "not judged": {Any: true, Unjudged: true}, "only counted": {Any: true, Counted: true}} {
		if r := judge(wait); r.Verdict != Supported || r.Score != flat.Score || len(r.Reasons) != 1 || !strings.Contains(r.Reasons[0], "told apart from database_wait") {
			t.Errorf("waits %s: %+v", name, r)
		}
	}
	if r := judge(Availability{Any: true, Up: true}); r.Score >= flat.Score || len(r.Reasons) != 1 {
		t.Errorf("waits up: %+v", r)
	}
}

func TestCircuitBreakerExplainsOnlyErrors(t *testing.T) {
	if r := CircuitBreaker.Judge(Context{Symptom: latencySymptom(), Available: map[string]Availability{KindBreakerOpen: {Any: true}}}); r.Verdict != NotApplicable {
		t.Fatalf("%+v", r)
	}
}

// Replicas wanted are a cause only while too few are ready.
func TestAutoscalingLagNeedsTheReadyReplicas(t *testing.T) {
	judge := func(available map[string]Availability, gap *ReplicaGap) Result {
		return AutoscalingLag.Judge(Context{Symptom: latencySymptom(), Available: available,
			Observations: []Observation{{Series: "wanted", Kind: KindReplicasDesired, Direction: Increase, PeakZ: 8, Order: Precedes, Connected: true, Replicas: gap}}})
	}
	both := availableFor(AutoscalingLag, KindReplicasDesired)
	// Replicas that were only wanted, or taken away, served nothing cold.
	atStep := latencySymptom()
	atStep.LoadCoincident = true
	for _, o := range []Observation{
		{Kind: KindReplicasDesired, Direction: Increase, PeakZ: 8, Order: Precedes, Connected: true, Replicas: &ReplicaGap{Short: true}},
		{Kind: KindReplicasReady, Direction: Decrease, PeakZ: 8, Order: Precedes, Connected: true},
	} {
		if r := ColdStart.Judge(Context{Symptom: atStep, Available: both, Observations: []Observation{o}}); r.Verdict == Supported {
			t.Errorf("%s %s is no cold start: %+v", o.Kind, o.Direction, r)
		}
	}
	short := judge(both, &ReplicaGap{Short: true})
	if short.Verdict != Supported || len(short.Reasons) != 0 {
		t.Errorf("short: %+v", short)
	}
	if r := judge(both, &ReplicaGap{}); r.Verdict != Contradicted || !strings.Contains(strings.Join(r.Reasons, " "), "were ready when the symptom began") {
		t.Errorf("all ready: %+v", r)
	}
	if r := judge(both, nil); r.Verdict != MissingEvidence || len(r.Reasons) != 1 {
		t.Errorf("another workload's ready replicas: %+v", r)
	}
	if r := judge(map[string]Availability{KindReplicasDesired: {Any: true, Connected: true}}, nil); r.Verdict != MissingEvidence || !slices.Equal(r.Missing, []string{KindReplicasReady}) {
		t.Errorf("ready replicas not measured: %+v", r)
	}
	if r := judge(both, &ReplicaGap{Short: true, ReadyFor: 2 * replicasReadyLong}); r.Verdict != Supported || r.Score >= short.Score || len(r.Reasons) != 1 {
		t.Errorf("the symptom outlasted it: %+v", r)
	}
	// They still tell a cold start.
	if r := ColdStart.Judge(Context{Symptom: latencySymptom(), Available: both, Observations: []Observation{{Kind: KindReplicasReady, Direction: Increase, PeakZ: 8, Order: Precedes, Connected: true}}}); r.Verdict != Supported {
		t.Errorf("cold start: %+v", r)
	}
}

// Ready replicas that fell are a cause while more were wanted, also where nothing
// measured how many; those scaled away were not lost.
func TestReplicasLost(t *testing.T) {
	judge := func(gap *ReplicaGap) (Result, Falsification) {
		ctx := Context{Symptom: latencySymptom(), Available: map[string]Availability{KindReplicasReady: {Any: true, Connected: true}},
			Observations: []Observation{{AnomalyID: "lost", Series: "ready", Kind: KindReplicasReady, Direction: Decrease, PeakZ: 8, Order: Precedes, Connected: true, Replicas: gap}}}
		ctx.Symptom.Recovered = true
		r := ReplicasLost.Judge(ctx)
		return r, ReplicasLost.Falsify(ctx, r)
	}
	short, check := judge(&ReplicaGap{Short: true})
	if short.Verdict != Supported || len(short.Reasons) != 0 || check.Status != FalsificationNotChecked {
		t.Errorf("short: %+v %+v", short, check)
	}
	if r, check := judge(&ReplicaGap{Short: true, ReadyFor: time.Minute}); r.Score != short.Score || check.Status != FalsificationHolds {
		t.Errorf("ready again: %+v %+v", r, check)
	}
	if r, check := judge(&ReplicaGap{Short: true, ReadyFor: 2 * replicasReadyLong}); r.Verdict != Supported || r.Score >= short.Score || len(r.Reasons) != 1 || check.Status != FalsificationFails {
		t.Errorf("the symptom outlasted it: %+v %+v", r, check)
	}
	if r, _ := judge(&ReplicaGap{}); r.Verdict != Contradicted || !r.Refuted || !strings.Contains(strings.Join(r.Reasons, " "), "nearly all of those wanted") {
		t.Errorf("none short: %+v", r)
	}
	if r, _ := judge(&ReplicaGap{Short: true, NotMissed: true}); r.Verdict != Contradicted || !r.Refuted || !strings.Contains(strings.Join(r.Reasons, " "), "not wanted any more") {
		t.Errorf("scaled in, and more wanted later: %+v", r)
	}
	if r, check := judge(nil); r.Verdict != Supported || check.Status != FalsificationNotChecked || !strings.Contains(check.Reason, "how many replicas were wanted") {
		t.Errorf("wanted replicas not measured: %+v %+v", r, check)
	}
}

// Waits that were only counted and stayed flat rule no lock wait out.
func TestCountedWaitsDoNotContradictAWait(t *testing.T) {
	judge := func(wait Availability) Result {
		return DatabaseWait.Judge(Context{Symptom: latencySymptom(), Available: map[string]Availability{KindDBWait: wait}})
	}
	if r := judge(Availability{Any: true, Connected: true}); r.Verdict != Contradicted {
		t.Errorf("timed: %+v", r)
	}
	if r := judge(Availability{Any: true, Connected: true, Counted: true}); r.Verdict != MissingEvidence || len(r.Reasons) != 1 {
		t.Errorf("counted: %+v", r)
	}
}

// Loss on connections already open delays the first byte.
func TestNetworkLossExplainsServerTime(t *testing.T) {
	r := NetworkLoss.Judge(Context{Symptom: latencySymptom(), Available: map[string]Availability{KindNetLoss: {Any: true, Connected: true}},
		Observations: []Observation{{Kind: KindNetLoss, Direction: Increase, PeakZ: 8, Order: Precedes, Connected: true}},
		Phase:        &PhaseShift{Transaction: "checkout", Source: PhaseSourceBaseline, DeltaMs: 200, Dominant: PhaseServer, Grown: []PhaseGrowth{{Phase: PhaseServer, DeltaMs: 180, Share: 0.9}}}})
	if r.PhaseContradicted || !r.PhaseSupported || len(r.Reasons) != 0 {
		t.Fatalf("%+v", r)
	}
}

// How long messages waited adds to a queue that filled, and says nothing alone.
func TestMessageAgeAddsToABacklog(t *testing.T) {
	available := map[string]Availability{KindQueueDepth: {Any: true, Connected: true}, KindResidenceTime: {Any: true, Connected: true}}
	judge := func(observed ...Observation) Result {
		return BrokerBacklog.Judge(Context{Symptom: latencySymptom(), Available: available, Observations: observed})
	}
	depth, age := cause(KindQueueDepth, true), cause(KindResidenceTime, true)
	if both, alone := judge(depth, age), judge(depth); both.Score <= alone.Score || judge(age).Verdict == Supported {
		t.Errorf("with the age %g, without %g", both.Score, alone.Score)
	}
}
