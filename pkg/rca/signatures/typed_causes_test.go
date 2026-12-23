package signatures

import (
	"slices"
	"strings"
	"testing"
)

// symptomFor is a symptom the signature explains.
func symptomFor(s Signature) Observation {
	symptom := latencySymptom()
	if !slices.Contains(s.Symptoms, symptom.Kind) {
		symptom.Kind = s.Symptoms[0]
	}
	return symptom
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
			available := map[string]Availability{kind: {Any: true, Connected: true}}
			judge := func(direction, order string) Result {
				ctx := Context{Symptom: symptomFor(s), Available: available}
				if direction != "" {
					ctx.Observations = []Observation{{AnomalyID: "cause", Kind: kind, Direction: direction, PeakZ: 8, Order: order, Connected: true}}
				}
				return s.Judge(ctx)
			}
			if r := judge(Increase, Precedes); r.Verdict != Supported || r.Score <= 0 {
				t.Errorf("%s on %s before the symptom: %+v", name, kind, r)
			}
			if r := judge("", ""); r.Verdict != Contradicted || len(r.Reasons) == 0 {
				t.Errorf("%s on a flat %s: %+v", name, kind, r)
			}
			if r := judge(Decrease, Precedes); r.Verdict != Contradicted {
				t.Errorf("%s on a better %s: %+v", name, kind, r)
			}
			if r := judge(Increase, Follows); r.Verdict == Supported && !s.InWindow {
				t.Errorf("%s on a later %s: %+v", name, kind, r)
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
		return CPUThrottling.Judge(Context{Symptom: latencySymptom(), Available: map[string]Availability{KindCPUThrottle: {Any: true, Connected: true}, KindCPU: cpu},
			Observations: []Observation{{Kind: KindCPUThrottle, Direction: Increase, PeakZ: 8, Order: Precedes, Connected: true}}})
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
		return SlowQuery.Judge(Context{Symptom: latencySymptom(), Available: map[string]Availability{KindDBQueryTime: {Any: true, Connected: true}, KindDBWait: wait},
			Observations: []Observation{{Kind: KindDBQueryTime, Direction: Increase, PeakZ: 8, Order: Precedes, Connected: true}}})
	}
	flat := judge(Availability{Any: true, Connected: true})
	if flat.Verdict != Supported || len(flat.Reasons) != 0 {
		t.Errorf("waits flat: %+v", flat)
	}
	for name, wait := range map[string]Availability{"not measured": {}, "not judged": {Any: true, Unjudged: true}} {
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
