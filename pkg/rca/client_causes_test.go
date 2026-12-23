package rca

import (
	"math/rand"
	"slices"
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/rca/signatures"
)

func clientSeries(label, suffix, kind, unit string, values []float64) Series {
	s := downstreamSeries(label, suffix, kind, values)
	s.Kind, s.Unit = SeriesClient, unit
	if kind == "" {
		s.Role = RoleDetail
	}
	return s
}

func TestPayloadGrowthReplacesTheTransferLimitation(t *testing.T) {
	judged := func(size float64, label string) ([]Hypothesis, []Limitation) {
		rng := rand.New(rand.NewSource(21))
		series := []Series{
			detectSeries("transaction/checkout/p95_ms", stepped(rng, 200, 100, 300, 800, 8)),
			clientSeries(label, "response_bytes", signatures.KindPayloadSize, "bytes", stepped(rng, 200, 100, 50_000, size, 400)),
		}
		levels := oneLevel(200)
		anomalies, detection, _ := detect(t, DetectionInput{Series: series, Levels: levels})
		hypotheses, _, limitations := HypothesizeWithPhases(anomalies, series, detection.Judged, downstreamGraph(t), levels, DefaultDetectParams, []PhaseAttribution{tailAttribution(map[string]float64{"download": 380})})
		return hypotheses, limitations
	}
	hypotheses, limitations := judged(100_000, "http:payments")
	h := hypothesisFor(hypotheses, "payload_growth")
	if h == nil || hasLimitation(limitations, LimitationPhaseTransfer) || !slices.ContainsFunc(h.Supporting, func(e EvidenceRef) bool { return e.Kind == "time_anatomy" }) {
		t.Fatalf("%+v %+v", hypotheses, limitations)
	}
	// An unchanged size, or a dependency this transaction does not call.
	for name, c := range map[string]struct {
		size  float64
		label string
	}{"steady": {50_000, "http:payments"}, "uncalled": {100_000, "http:search"}} {
		if hypotheses, limitations = judged(c.size, c.label); hypothesisFor(hypotheses, "payload_growth") != nil || !hasLimitation(limitations, LimitationPhaseTransfer) {
			t.Fatalf("%s: %+v %+v", name, hypotheses, limitations)
		}
	}
}

func TestPayloadFloorsIgnoreSmallChanges(t *testing.T) {
	// 300 bytes on 600 is half as much again, but under the 1 KiB floor.
	for name, c := range map[string]struct {
		before, after float64
		want          int
	}{"small": {600, 900, 0}, "doubled": {50_000, 100_000, 1}} {
		s := clientSeries("http:payments", "response_bytes", signatures.KindPayloadSize, "bytes", stepped(rand.New(rand.NewSource(22)), 200, 100, c.before, c.after, 5))
		if anomalies, _, _ := detect(t, DetectionInput{Series: []Series{s}, Levels: oneLevel(200)}); len(anomalies) != c.want {
			t.Errorf("%s: %+v", name, anomalies)
		}
	}
}

func TestSizesOfDifferentContractsAreNotCompared(t *testing.T) {
	size := func(value float64, contract string) Series {
		s := clientSeries("http:payments", "response_bytes", signatures.KindPayloadSize, "bytes", noisy(rand.New(rand.NewSource(23)), 200, value, 50))
		s.Contract = contract
		return s
	}
	for contract, want := range map[string]int{"http_body.v1": 1, "grpc_uncompressed_payload.v1": 0} {
		anomalies, _, _ := detect(t, DetectionInput{Series: []Series{size(100_000, "http_body.v1")}, Levels: oneLevel(200),
			Baseline: &DetectionBaseline{TestID: "base", Qualification: BaselineQualified, Levels: oneLevel(200), Series: []Series{size(50_000, contract)}}})
		if len(anomalies) != want {
			t.Errorf("%s: %+v", contract, anomalies)
		}
	}
}

func TestNewConnectionsAreCitedWithNetworkPhase(t *testing.T) {
	rng := rand.New(rand.NewSource(24))
	series := []Series{
		detectSeries("transaction/checkout/p95_ms", stepped(rng, 200, 100, 300, 800, 8)),
		downstreamSeries("http:payments", "connect_ms", signatures.KindConnect, stepped(rng, 200, 100, 10, 300, 1)),
		clientSeries("http:payments", SeriesNewConnections, "", "%", stepped(rng, 200, 100, 5, 80, 1)),
		// Another dependency's connections are not this one's evidence.
		clientSeries("http:cart", SeriesNewConnections, "", "%", stepped(rng, 200, 100, 5, 80, 1)),
	}
	h := hypothesisFor(judge(t, series, downstreamGraph(t)), "network_phase")
	if h == nil || len(h.Supporting) != 2 {
		t.Fatalf("%+v", h)
	}
	reasons := strings.Join(h.ConfidenceReasons, "; ")
	if !strings.Contains(reasons, "dependency/http:payments/new_connection_rate rose too") || strings.Contains(reasons, "http:cart") {
		t.Fatal(reasons)
	}
	// They support nothing alone.
	if got := judge(t, []Series{series[0], series[2]}, downstreamGraph(t)); len(got) != 0 {
		t.Fatalf("%+v", got)
	}
}

func TestThrottlingOfADependencyExplainsItsCallersOnly(t *testing.T) {
	for label, want := range map[string]bool{"http:payments": true, "http:search": false} {
		rng := rand.New(rand.NewSource(25))
		h := hypothesisFor(judge(t, []Series{errorRateSeries(1, 40), clientSeries(label, "throttled_rate", signatures.KindRateLimit, "%", stepped(rng, 200, 100, 0, 40, .1))}, downstreamGraph(t)), "rate_limited")
		if (h != nil) != want {
			t.Errorf("%s: %+v", label, h)
		}
	}
}
