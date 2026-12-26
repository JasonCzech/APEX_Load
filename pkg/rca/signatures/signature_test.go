package signatures

import (
	"math"
	"slices"
	"strings"
	"testing"
)

func latencySymptom() Observation {
	return Observation{AnomalyID: "symptom", Series: "transaction/checkout/p95_ms", Kind: KindLatency, Direction: Increase, PeakZ: 9}
}

// Every signature, three ways: an indicator that moved before the symptom on
// the symptom's path supports it; an indicator measured on the path that
// stayed in band contradicts it; with none of its evidence measured it lacks
// evidence.
func TestEverySignatureHasPositiveContradictedAndMissingCases(t *testing.T) {
	for _, s := range All() {
		if s.Name == CapacityLimit.Name || s.Name == ChangeIntroduced.Name {
			continue // JudgeBend, and the engine itself, judge them.
		}
		indicator := s.Indicators[0]
		direction := indicator.Direction
		if direction == "" {
			direction = Increase
		}
		available := availableFor(s, indicator.Kind)

		positive := s.Judge(Context{Symptom: symptomFor(s), Available: available, Observations: []Observation{
			{AnomalyID: "cause", Kind: indicator.Kind, Direction: direction, PeakZ: 8, Order: Precedes, Connected: true, Replicas: &ReplicaGap{Short: true}, Beside: besideFor(s)},
		}})
		if positive.Verdict != Supported || len(positive.Supporting) != 1 || positive.Score <= 0 {
			t.Errorf("%s positive: %+v", s.Name, positive)
		}
		contradicted := s.Judge(Context{Symptom: symptomFor(s), Available: available})
		if contradicted.Verdict != Contradicted || len(contradicted.Reasons) == 0 || contradicted.Score >= 0 {
			t.Errorf("%s contradicted: %+v", s.Name, contradicted)
		}
		missing := s.Judge(Context{Symptom: symptomFor(s), Available: map[string]Availability{}})
		if missing.Verdict != MissingEvidence || len(missing.Missing) != len(s.Required) {
			t.Errorf("%s missing: %+v", s.Name, missing)
		}
		if s.Falsification == "" || len(s.Competing) == 0 || len(s.Required) == 0 {
			t.Errorf("%s is incompletely declared", s.Name)
		}
	}
}

// Only what has to do with the symptom rules a cause out: a flat metric nothing
// connects to it, one whose limit is not known, or one at its limit all along
// leaves the cause unsupported and no more.
func TestOnlyConnectedEvidenceRefutes(t *testing.T) {
	cpu := func(a Availability) map[string]Availability {
		a.Any = true
		return map[string]Availability{KindCPU: a, KindMemory: {Any: true, Connected: true}}
	}
	late := Observation{AnomalyID: "late", Kind: KindCPU, Direction: Increase, PeakZ: 8, Order: Follows}
	lateConnected := late
	lateConnected.Connected = true
	for name, tc := range map[string]struct {
		available    map[string]Availability
		observations []Observation
		want         bool
	}{
		"flat and connected":          {cpu(Availability{Connected: true}), nil, true},
		"flat and unconnected":        {cpu(Availability{}), nil, false},
		"flat, its limit unknown":     {cpu(Availability{Connected: true, NoLimit: true}), nil, false},
		"at its limit all along":      {cpu(Availability{Connected: true, Held: "cpu stayed at 95% of its limit"}), nil, false},
		"the other way":               {cpu(Availability{Connected: true, Down: true}), nil, true},
		"the other way, unconnected":  {cpu(Availability{Down: true}), nil, false},
		"too early":                   {cpu(Availability{Connected: true, EarlierUp: 1}), nil, true},
		"slight, of another":          {cpu(Availability{Connected: true, Slight: []string{"small"}}), nil, false},
		"slight":                      {cpu(Availability{Connected: true, Slight: []string{"small"}, SlightConnected: true}), nil, true},
		"after the symptom":           {cpu(Availability{Connected: true}), []Observation{lateConnected}, true},
		"after it, and not connected": {cpu(Availability{}), []Observation{late}, false},
	} {
		if r := ResourcePressure.Judge(Context{Symptom: latencySymptom(), Available: tc.available, Observations: tc.observations}); r.Verdict != Contradicted || r.Refuted != tc.want {
			t.Errorf("%s: %s, refuted %t", name, r.Verdict, r.Refuted)
		}
	}
	cause := lateConnected
	cause.Order = Precedes
	if r := ResourcePressure.Judge(Context{Symptom: latencySymptom(), Available: cpu(Availability{Connected: true}), Observations: []Observation{cause}}); r.Verdict != Supported || r.Refuted {
		t.Errorf("supported and refuted: %+v", r)
	}
	if r := PoolExhaustion.Judge(Context{Symptom: latencySymptom(), Available: map[string]Availability{KindPool: {Any: true, Connected: true, Unjudged: true}}}); r.Verdict != MissingEvidence || r.Refuted {
		t.Errorf("not judged and refuted: %+v", r)
	}
	if r := LoadGenerator.Judge(Context{Symptom: latencySymptom(), Available: map[string]Availability{KindValidityAnomaly: {Any: true, Names: []string{"slowdown"}}}}); r.Verdict != Contradicted || !r.Refuted {
		t.Errorf("healthy generators: %+v", r)
	}
	for _, connected := range []bool{true, false} {
		if r := PoolExhaustion.JudgeState(DefaultWeights, KindLatency, map[string]Levels{KindPool: {Connected: connected, Clear: []string{"room"}}}); r.Verdict != Contradicted || r.Refuted != connected {
			t.Errorf("held, connected %t: %+v", connected, r)
		}
	}
}

// A cause is ruled out only when every kind it could show by speaks against it
// on what the symptom depends on: one that was not measured or judged there may
// be where it shows.
func TestOneKindDoesNotRuleOutAnother(t *testing.T) {
	flat := Availability{Any: true, Connected: true}
	with := func(change func(*Availability)) Availability { a := flat; change(&a); return a }
	late := Observation{AnomalyID: "late", Kind: KindMemory, Direction: Increase, PeakZ: 8, Order: Follows, Connected: true}
	for name, tc := range map[string]struct {
		cpu      Availability
		observed []Observation
		refuted  bool
		reason   string
	}{
		"both flat":                      {flat, nil, true, ""},
		"one flat, one late":             {flat, []Observation{late}, true, ""},
		"not measured":                   {Availability{}, nil, false, "CPU was not measured on what"},
		"measured only elsewhere":        {Availability{Any: true}, nil, false, "CPU was not measured on what"},
		"not measured, the other late":   {Availability{}, []Observation{late}, false, "CPU was not measured on what"},
		"not judged through the window":  {with(func(a *Availability) { a.Unjudged = true }), nil, false, "CPU was not judged"},
		"partly cut":                     {with(func(a *Availability) { a.Partial = true }), nil, false, ""},
		"only counted":                   {with(func(a *Availability) { a.Counted = true }), nil, false, "CPU was only counted"},
		"a dependency nothing measured":  {with(func(a *Availability) { a.Unmeasured = "db" }), nil, false, "CPU was not measured for db"},
		"at its limit all along":         {with(func(a *Availability) { a.Held = "cpu stayed at 95%" }), nil, false, "cpu stayed at 95%"},
		"flat, its limit unknown":        {with(func(a *Availability) { a.NoLimit = true }), nil, false, ""},
		"another replica moved too late": {with(func(a *Availability) { a.Unjudged = true }), []Observation{late}, false, "CPU was not judged"},
	} {
		r := ResourcePressure.Judge(Context{Symptom: latencySymptom(), Available: map[string]Availability{KindCPU: tc.cpu, KindMemory: flat}, Observations: tc.observed})
		if r.Verdict != Contradicted || r.Refuted != tc.refuted || !strings.Contains(strings.Join(r.Reasons, "; "), tc.reason) {
			t.Errorf("%s: %s, refuted %t, %q", name, r.Verdict, r.Refuted, r.Reasons)
		}
	}
	room := Levels{Connected: true, Clear: []string{"room"}}
	for name, tc := range map[string]struct {
		levels  map[string]Levels
		refuted bool
	}{
		"both had room":           {map[string]Levels{KindCPU: room, KindMemory: room}, true},
		"not measured":            {map[string]Levels{KindMemory: room}, false},
		"measured only elsewhere": {map[string]Levels{KindMemory: room, KindCPU: {Clear: []string{"room"}}}, false},
	} {
		if r := ResourcePressure.JudgeState(DefaultWeights, KindLatency, tc.levels); r.Verdict != Contradicted || r.Refuted != tc.refuted {
			t.Errorf("held, %s: %+v", name, r)
		}
	}
	if r := CapacityLimit.JudgeBend(DefaultWeights, Levels{Connected: true, Clear: []string{"cpu stayed flat"}}, true); r.Refuted {
		t.Errorf("one resource with room rules out every limit: %+v", r)
	}
}

// Every kind is named in words, and an unknown one as well as it can be.
func TestKindLabels(t *testing.T) {
	for _, s := range All() {
		for _, kind := range s.checkedKinds() {
			if label := KindLabel(kind); label == "" || strings.Contains(label, "_") {
				t.Errorf("%s: %q", kind, label)
			}
		}
	}
	if got := KindLabels([]string{KindGC, KindReplicasReady, "new_kind"}); !slices.Equal(got, []string{"garbage collection", "the ready replica count", "new kind"}) {
		t.Errorf("%q", got)
	}
}

func TestJudgeBend(t *testing.T) {
	full := State{ID: "state", Kind: KindPool, Connected: true}
	for name, tc := range map[string]struct {
		levels   Levels
		measured bool
		want     string
	}{
		"ran out":                  {Levels{Connected: true, Saturated: []State{full}, Clear: []string{"cpu stayed flat"}}, true, Supported},
		"connected and unmoved":    {Levels{Connected: true, Clear: []string{"cpu stayed flat"}}, true, Contradicted},
		"unconnected and unmoved":  {Levels{Unsettled: []string{"no resource connected"}}, true, MissingEvidence},
		"nothing that can run out": {Levels{}, false, MissingEvidence},
	} {
		r := CapacityLimit.JudgeBend(DefaultWeights, tc.levels, tc.measured)
		if r.Verdict != tc.want || (r.Score > 0) != (tc.want == Supported) || (r.Score < 0) != (tc.want == Contradicted) || (len(r.Missing) > 0) == tc.measured {
			t.Errorf("%s: %+v", name, r)
		}
	}
	// No other symptom has anything to do with it.
	if r := CapacityLimit.Judge(Context{Symptom: latencySymptom()}); r.Verdict != NotApplicable {
		t.Errorf("%+v", r)
	}
	if s := CapacityLimit; s.Falsification == "" || len(s.Competing) == 0 || len(s.Required) == 0 {
		t.Error("incompletely declared")
	}
}

func TestEvidenceThatFollowsTheSymptomContradicts(t *testing.T) {
	r := ResourcePressure.Judge(Context{Symptom: latencySymptom(), Available: map[string]Availability{KindCPU: {Any: true, Connected: true}}, Observations: []Observation{
		{AnomalyID: "late", Kind: KindCPU, Direction: Increase, PeakZ: 8, Order: Follows, Connected: true},
	}})
	if r.Verdict != Contradicted || len(r.Contradicting) != 1 || len(r.Supporting) != 0 {
		t.Fatalf("%+v", r)
	}
}

// Two databases or pools are each a cause of their own, so one that changed late
// says nothing against one that changed in time, unless they are the same one or
// one is behind the other. Of a host's CPU a late rise does.
func TestALateChangeOfAnotherThingDoesNotContradict(t *testing.T) {
	for _, tc := range []struct {
		signature Signature
		kind      string
		apart     bool
	}{{DatabaseWait, KindDBWait, true}, {PoolExhaustion, KindPool, true}, {SlowQuery, KindDBQueryTime, true}, {ReplicationLag, KindDBReplicationLag, true}, {DownstreamSlowdown, KindDownstreamLatency, true}, {ResourcePressure, KindCPU, false}} {
		judge := func(related bool, observations ...Observation) Result {
			for i := range observations {
				observations[i].Kind, observations[i].Direction, observations[i].PeakZ, observations[i].Connected = tc.kind, Increase, 8, true
			}
			return tc.signature.Judge(Context{Symptom: latencySymptom(), Available: map[string]Availability{tc.kind: {Any: true, Connected: true}}, Observations: observations,
				Related: func(a, b Observation) bool { return related }})
		}
		early, late := Observation{AnomalyID: "a", Series: "orders", Entity: "orders", Order: Precedes}, Observation{AnomalyID: "b", Series: "payments", Entity: "payments", Order: Follows}
		alone, both := judge(false, early), judge(false, early, late)
		if apart := len(both.Contradicting) == 0 && both.Score == alone.Score && len(both.Notes) == 1; both.Verdict != Supported || apart != tc.apart {
			t.Errorf("%s: %+v", tc.signature.Name, both)
		}
		if r := judge(false, late); r.Verdict != Contradicted || len(r.Contradicting) != 1 {
			t.Errorf("%s, only late: %+v", tc.signature.Name, r)
		}
		if tc.kind == KindDownstreamLatency {
			continue
		}
		again := late
		again.Entity = early.Entity
		if r := judge(false, early, again); len(r.Contradicting) != 1 {
			t.Errorf("%s, the same one again: %+v", tc.signature.Name, r)
		}
		if r := judge(true, early, late); len(r.Contradicting) != 1 {
			t.Errorf("%s, one behind the other: %+v", tc.signature.Name, r)
		}
	}
}

func TestSupportIsWeightedByConnectionAndOrder(t *testing.T) {
	judge := func(o Observation) float64 {
		return GarbageCollection.Judge(Context{Symptom: latencySymptom(), Available: map[string]Availability{KindGC: {Any: true, Connected: o.Connected}}, Observations: []Observation{o}}).Score
	}
	strong := judge(Observation{Kind: KindGC, Direction: Increase, PeakZ: 10, Order: Precedes, Connected: true})
	unordered := judge(Observation{Kind: KindGC, Direction: Increase, PeakZ: 10, Order: Unordered, Connected: true})
	loose := judge(Observation{Kind: KindGC, Direction: Increase, PeakZ: 10, Order: Precedes})
	if !(strong > unordered && strong > loose && unordered > 0 && loose > 0) {
		t.Fatalf("strong %.2f unordered %.2f loose %.2f", strong, unordered, loose)
	}
	// A decrease is not GC pressure.
	if r := GarbageCollection.Judge(Context{Symptom: latencySymptom(), Available: map[string]Availability{KindGC: {Any: true}}, Observations: []Observation{{Kind: KindGC, Direction: Decrease, PeakZ: 9, Order: Precedes}}}); r.Verdict != Contradicted {
		t.Fatalf("%+v", r)
	}
}

func TestSignatureSpecificRules(t *testing.T) {
	scaling := map[string]Availability{KindScaling: {Any: true, Connected: true}}
	restart := []Observation{{Kind: KindScaling, Direction: Increase, PeakZ: 6, Order: Precedes, Connected: true}}
	plain := ColdStart.Judge(Context{Symptom: latencySymptom(), Available: scaling, Observations: restart})
	atStep := latencySymptom()
	atStep.LoadCoincident = true
	stepped := ColdStart.Judge(Context{Symptom: atStep, Available: scaling, Observations: restart})
	if plain.Verdict != Supported || stepped.Score <= plain.Score || len(stepped.Notes) == 0 || len(stepped.Reasons) != 0 {
		t.Fatalf("plain %+v stepped %+v", plain, stepped)
	}
	// Replicas scaled away, or restarts that subsided, started nothing.
	restart[0].Direction = Decrease
	if r := ColdStart.Judge(Context{Symptom: atStep, Available: map[string]Availability{KindScaling: {Any: true, Connected: true, Down: true}}, Observations: restart}); r.Verdict != Contradicted || len(r.Supporting) != 0 {
		t.Fatalf("scaled in: %+v", r)
	}
	// Network phases explain slow or failing requests, not lost throughput.
	throughput := Observation{Kind: KindThroughput, Direction: Decrease, PeakZ: 7}
	if r := NetworkPhase.Judge(Context{Symptom: throughput, Available: map[string]Availability{KindDNS: {Any: true}}}); r.Verdict != NotApplicable {
		t.Fatalf("%+v", r)
	}
}

func TestAFlatSiblingIndicatorDoesNotContradict(t *testing.T) {
	available := map[string]Availability{KindCPU: {Any: true, Connected: true}, KindMemory: {Any: true, Connected: true}}
	cpu := []Observation{{Kind: KindCPU, Direction: Increase, PeakZ: 10, Order: Precedes, Connected: true}}
	r := ResourcePressure.Judge(Context{Symptom: latencySymptom(), Available: available, Observations: cpu})
	alone := ResourcePressure.Judge(Context{Symptom: latencySymptom(), Available: map[string]Availability{KindCPU: {Any: true, Connected: true}}, Observations: cpu})
	if r.Verdict != Supported || len(r.Reasons) != 0 || r.Score != alone.Score {
		t.Fatalf("with flat memory %+v, alone %+v", r, alone)
	}
}

func TestClassify(t *testing.T) {
	for name, want := range map[string]string{
		"host_cpu_percent":                                KindCPU,
		"Hardware Resources|CPU|%Busy":                    KindCPU,
		"process_memory_bytes":                            KindMemory,
		"go_heap_bytes":                                   KindMemory,
		"jvm_gc_seconds_rate":                             KindGC,
		"builtin:tech.jvm.memory.gc.suspensionTime":       KindGC,
		"JVM|Garbage Collection|GC Time Spent Per Min":    KindGC,
		"pod_oom_kills":                                   KindScaling,
		"pod_restart_count":                               KindScaling,
		"hpa_current_replicas":                            KindScaling,
		"kafka_consumergroup_lag":                         KindConsumerLag,
		"kafka_consumer_records_lag_max":                  KindConsumerLag,
		"orders.DLQ.messages":                             KindDeadLetters,
		"consumer_rebalances_total":                       KindRebalance,
		"http_client_retries_total":                       KindRetries,
		"hikaricp_connections_pending_acquire":            KindPool,
		"db_connection_pool_active":                       KindPool,
		"pg_lock_wait_seconds":                            KindDBWait,
		"queue_depth":                                     KindQueueDepth,
		"rabbitmq_queue_messages_ready":                   KindQueueDepth,
		"broker_enqueue_rate":                             KindArrivalRate,
		"message_age_seconds":                             KindResidenceTime,
		"vllm:kv_cache_usage_perc":                        KindKVCache,
		"vllm:gpu_cache_usage_perc":                       KindKVCache,
		"vllm:cpu_cache_usage_perc":                       KindKVCache,
		"vllm:num_preemptions_total":                      KindPreemption,
		"vllm:num_requests_waiting":                       KindInferenceQueue,
		"vllm:request_queue_time_seconds":                 KindInferenceQueue,
		"tgi_queue_size":                                  KindInferenceQueue,
		"DCGM_FI_DEV_GPU_UTIL":                            KindGPUCompute,
		"DCGM_FI_DEV_MEM_COPY_UTIL":                       KindGPUCompute,
		"DCGM_FI_PROF_SM_ACTIVE":                          KindGPUCompute,
		"DCGM_FI_PROF_PIPE_TENSOR_ACTIVE":                 KindGPUCompute,
		"azure_openai_provisioned_managed_utilization_v2": KindRateLimit,
		"http_429_throttled_total":                        KindRateLimit,
		"device/Pixel 8/app_crashes":                      KindAppCrash,
		"device/Pixel 8/app_not_responding":               KindAppCrash,
		"firebase_crashlytics_crash_count":                KindAppCrash,
		"android_anr_rate":                                KindAppCrash,
		"kube_pod_container_restarts_crashed":             KindScaling,
		"http_request_rate":                               "",
		"builtin:service.response.time":                   "",
		"flag_count":                                      "",
	} {
		if got := Classify(name); got != want {
			t.Errorf("%q: %q, want %q", name, got, want)
		}
	}
}

func TestFingerprintFollowsTheClassifier(t *testing.T) {
	before := Fingerprint()
	classifiers[0].tokens = append(classifiers[0].tokens, "extra")
	after := Fingerprint()
	classifiers[0].tokens = classifiers[0].tokens[:len(classifiers[0].tokens)-1]
	if before == after || Fingerprint() != before {
		t.Fatalf("fingerprint %s -> %s", before, after)
	}
}

func TestFingerprintFollowsTheWeightsAndSignatures(t *testing.T) {
	before := Fingerprint()
	previous := ColdStart.Falsification
	ColdStart.Falsification += "."
	changed := Fingerprint()
	ColdStart.Falsification = previous
	if before == changed || Fingerprint() != before {
		t.Fatal("a signature's declaration does not change the fingerprint")
	}
	DeviceAppCrash.InWindow = false
	changed = Fingerprint()
	DeviceAppCrash.InWindow = true
	if before == changed || Fingerprint() != before {
		t.Fatal("InWindow does not change the fingerprint")
	}
}

// A device's crash count rising before the symptom supports
// device_app_crash; one that stays flat contradicts it; a run with no
// device observer lacks its evidence.
func TestDeviceAppCrashSignatureFires(t *testing.T) {
	errorsSymptom := Observation{AnomalyID: "symptom", Series: "transaction/Search/error_rate", Kind: KindErrors, Direction: Increase, PeakZ: 12}
	available := map[string]Availability{KindAppCrash: {Any: true}}
	crash := Observation{AnomalyID: "crash", Series: "device/Pixel 8/app_crashes", Kind: KindAppCrash, Direction: Increase, PeakZ: 10, Order: Unordered}
	if r := DeviceAppCrash.Judge(Context{Symptom: errorsSymptom, Available: available, Observations: []Observation{crash}}); r.Verdict != Supported || len(r.Supporting) != 1 || r.Score <= 0 {
		t.Fatalf("a crash at the symptom: %+v", r)
	}
	crash.Order = Precedes
	if r := DeviceAppCrash.Judge(Context{Symptom: latencySymptom(), Available: available, Observations: []Observation{crash}}); r.Verdict != Supported {
		t.Fatalf("a crash before a latency symptom: %+v", r)
	}
	// A crash after the symptom's onset, inside its window, feeds a
	// symptom under way: weak support, its order kept, with a note saying
	// so; weaker than the same crash unordered with the onset.
	unordered := crash
	unordered.Order = Unordered
	under := DeviceAppCrash.Judge(Context{Symptom: errorsSymptom, Available: available, Observations: []Observation{unordered}})
	crash.Order = Follows
	r := DeviceAppCrash.Judge(Context{Symptom: errorsSymptom, Available: available, Observations: []Observation{crash}})
	if r.Verdict != Supported || r.Supporting[0].Order != Follows || !slices.Contains(r.Notes, NoteUnderWay) || r.Score >= under.Score {
		t.Fatalf("a crash during the symptom: %+v (unordered %v)", r, under.Score)
	}
	// A count that fell is no crash.
	crash.Direction = Decrease
	if r := DeviceAppCrash.Judge(Context{Symptom: errorsSymptom, Available: available, Observations: []Observation{crash}}); r.Verdict != Contradicted {
		t.Fatalf("a falling count: %+v", r)
	}
	if r := DeviceAppCrash.Judge(Context{Symptom: errorsSymptom, Available: available}); r.Verdict != Contradicted || len(r.Reasons) == 0 {
		t.Fatalf("a flat count: %+v", r)
	}
	if r := DeviceAppCrash.Judge(Context{Symptom: errorsSymptom, Available: map[string]Availability{}}); r.Verdict != MissingEvidence {
		t.Fatalf("no device observer: %+v", r)
	}
	if !slices.ContainsFunc(All(), func(s Signature) bool { return s.Name == "device_app_crash" }) || Version != "signatures.v10" {
		t.Fatalf("device_app_crash is not in the set %s", Version)
	}
}

func TestUnorderedWeightGrowsWithEachSignOfComingFirst(t *testing.T) {
	first := DefaultWeights.Of(Observation{PeakZ: 10, Connected: true, Order: Precedes})
	for _, tc := range []struct {
		o    Observation
		want float64
	}{
		{Observation{}, 0.6},
		{Observation{Lagged: true}, 0.85},
		{Observation{Dose: true}, 0.7},
		{Observation{Dose: true, CoRecovered: true}, 0.8},
		{Observation{Lagged: true, Dose: true, CoRecovered: true}, 1},
	} {
		o := tc.o
		o.PeakZ, o.Connected, o.Order = 10, true, Unordered
		if got := DefaultWeights.Of(o) / first; math.Abs(got-tc.want) > 1e-9 {
			t.Errorf("%+v: %v, want %v", tc.o, got, tc.want)
		}
		if o.First() != tc.o.Lagged {
			t.Errorf("%+v first: %v", tc.o, o.First())
		}
		// A confirmed order is never changed.
		o.Order = Follows
		if o.First() {
			t.Error("a later onset came first")
		}
	}
}

// besideFor is what a signature's evidence needs to have moved beside it.
func besideFor(s Signature) Availability {
	if s.Name == DeviceThermal.Name {
		return Availability{Any: true, Up: true}
	}
	return Availability{}
}
