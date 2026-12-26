package rca

import (
	"slices"
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/rca/signatures"
)

func guidedSignatures(guidance []CoverageGuidance) []string {
	var out []string
	for _, g := range guidance {
		out = append(out, g.Signature)
	}
	return out
}

func lackingVerdicts(kind string, except ...string) []SymptomVerdicts {
	out := SymptomVerdicts{Symptom: "s"}
	for _, sig := range signatures.All() {
		if !slices.Contains(sig.Symptoms, kind) {
			continue
		}
		verdict := signatures.MissingEvidence
		if slices.Contains(except, sig.Name) {
			verdict = signatures.Contradicted
		}
		out.Signatures = append(out.Signatures, SignatureVerdict{Signature: sig.Name, Verdict: verdict})
	}
	return []SymptomVerdicts{out}
}

func measuring(id, kind string, valid bool) Series {
	return Series{ID: id, Kind: SeriesProvider, Measures: kind, Points: []SeriesPoint{{At: detectStart, Valid: valid}}}
}

func TestUnmeasuredSignaturesAreThoseNothingMeasured(t *testing.T) {
	got := guidedSignatures(unmeasuredSignatures(lackingVerdicts(signatures.KindLatency, "database_wait"), nil, []Series{
		measuring("gc", signatures.KindGC, true),
		// One of the two kinds it can be judged by is enough.
		measuring("disk", signatures.KindDiskQueue, true),
		// It needs both.
		measuring("wanted", signatures.KindReplicasDesired, true),
		// Asked for, and never returned.
		measuring("pool", signatures.KindPool, false),
	}))
	for _, name := range []string{"garbage_collection", "disk_io_saturation", "database_wait", "circuit_breaker", "kv_cache_saturation", "device_app_crash"} {
		if slices.Contains(got, name) {
			t.Errorf("%s is guided: %v", name, got)
		}
	}
	for _, name := range []string{"resource_pressure", "autoscaling_lag", "pool_exhaustion"} {
		if !slices.Contains(got, name) {
			t.Errorf("%s is not guided: %v", name, got)
		}
	}
	for _, g := range unmeasuredSignatures(lackingVerdicts(signatures.KindLatency), nil, []Series{measuring("wanted", signatures.KindReplicasDesired, true)}) {
		if g.Signature == "autoscaling_lag" && !slices.Equal(g.MissingKinds, []string{signatures.KindReplicasReady}) {
			t.Errorf("%+v", g)
		}
	}
	if got := unmeasuredSignatures(nil, nil, nil); got != nil {
		t.Errorf("guidance without a symptom: %v", got)
	}
	// One symptom it could be judged for is enough.
	both := append(lackingVerdicts(signatures.KindLatency), lackingVerdicts(signatures.KindErrors, "slow_query")...)
	if got := guidedSignatures(unmeasuredSignatures(both, nil, nil)); slices.Contains(got, "slow_query") {
		t.Errorf("%v", got)
	}
}

func TestUnmeasuredSignaturesPutCompetitorsFirst(t *testing.T) {
	hypotheses := []Hypothesis{{Signature: "slow_query"}, {Signature: "cpu_throttling"}}
	got := guidedSignatures(unmeasuredSignatures(lackingVerdicts(signatures.KindLatency, "slow_query", "cpu_throttling"), hypotheses, nil))
	at := func(name string) int { return slices.Index(got, name) }
	if at("database_wait") < 0 || at("database_wait") > at("autoscaling_lag") || at("autoscaling_lag") > at("garbage_collection") || at("garbage_collection") > at("rebalance") || at("rebalance") < at("node_pressure") {
		t.Fatalf("%v", got)
	}
	// A run that used a broker may well have trouble with it.
	got = guidedSignatures(unmeasuredSignatures(lackingVerdicts(signatures.KindLatency), nil, []Series{{ID: "dependency/kafka:orders/messaging/ack_ms", Measures: signatures.KindDownstreamLatency, Role: RoleCause}}))
	if at("rebalance") > at("node_pressure") {
		t.Fatalf("%v", got)
	}
}

func TestInferenceGuidanceNeedsInference(t *testing.T) {
	ttft := Series{ID: "transaction/chat/ttft_p95_ms", Kind: SeriesLatency, Measures: signatures.KindTTFT}
	if got := strings.Join(guidedSignatures(unmeasuredSignatures(lackingVerdicts(signatures.KindTTFT), nil, []Series{ttft})), " "); !strings.Contains(got, "kv_cache_saturation") {
		t.Fatal(got)
	}
}

// A step that slowed on a device is first to be explained by the device: what
// it could not report is said before the sources that might be connected.
func TestDeviceGuidanceComesFirstForASymptomOnADevice(t *testing.T) {
	onDevice := lackingVerdicts(signatures.KindLatency)
	onDevice[0].Series = "device/iPad/ui_ms"
	ui := Series{ID: "device/iPad/ui_ms", Kind: SeriesDevice}
	got := guidedSignatures(unmeasuredSignatures(onDevice, nil, []Series{ui}))
	first := slices.IndexFunc(got, func(name string) bool { return !signatures.AboutDevice(name) })
	if first <= 0 || !slices.Contains(got[:first], "device_resource_pressure") || slices.ContainsFunc(got[first:], signatures.AboutDevice) {
		t.Fatalf("%v", got)
	}
	// A transaction's symptom in the same run leaves them where they were.
	got = guidedSignatures(unmeasuredSignatures(lackingVerdicts(signatures.KindLatency), nil, []Series{ui}))
	if at := slices.Index(got, "device_resource_pressure"); at < slices.Index(got, "resource_pressure") || at < slices.Index(got, "node_pressure") {
		t.Fatalf("%v", got)
	}
	// Beside others they leave the most of the places to what those need.
	mixed := append(lackingVerdicts(signatures.KindLatency), onDevice...)
	got = guidedSignatures(unmeasuredSignatures(mixed, nil, []Series{ui}))[:MaxCoverageGuidance]
	if !signatures.AboutDevice(got[0]) || signatures.AboutDevice(got[maxNearGuidance]) || !slices.Contains(got, "resource_pressure") || !slices.Contains(got, "pool_exhaustion") {
		t.Fatalf("%v", got)
	}
	// The hypothesis's competitors among them take none of those places.
	rivals := []Hypothesis{{Signature: "network_phase"}}
	got = guidedSignatures(unmeasuredSignatures(mixed, rivals, []Series{ui}))
	if crash := slices.Index(got, "device_app_crash"); crash < 0 {
		t.Fatalf("%v", got)
	}
	competing := func(name string) bool {
		return slices.ContainsFunc(signatures.All(), func(sig signatures.Signature) bool {
			return sig.Name == name && slices.Contains(sig.Competing, "network_phase") || sig.Name == "network_phase" && slices.Contains(sig.Competing, name)
		})
	}
	rest := slices.DeleteFunc(slices.Clone(got), competing)
	for i, name := range rest[:maxNearGuidance+1] {
		if signatures.AboutDevice(name) != (i < maxNearGuidance) {
			t.Fatalf("%v", rest)
		}
	}
	// A hypothesis's competitors still come before them.
	got = guidedSignatures(unmeasuredSignatures(onDevice, []Hypothesis{{Signature: "slow_query"}}, []Series{ui}))
	if at := slices.Index(got, "database_wait"); at < 0 || at > slices.Index(got, "device_resource_pressure") {
		t.Fatalf("%v", got)
	}
}
