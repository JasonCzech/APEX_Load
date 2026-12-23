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

// slowDownload is checkout's download taking 380 ms longer than from ms.
func slowDownload(from float64) PhaseAttribution {
	a := tailAttribution(map[string]float64{"download": 380})
	a.ReferencePhases = map[string]float64{"download": from}
	return a
}

// Larger responses explain a slow download only as far as they grew.
func TestPayloadGrowthMustAccountForTheDownload(t *testing.T) {
	for name, c := range map[string]struct {
		before, after float64
		phases        []PhaseAttribution
		confidence    string
		transfer      bool
	}{
		"doubled with its download":   {50_000, 100_000, []PhaseAttribution{slowDownload(400)}, ConfidenceHigh, false},
		"two more kilobytes":          {1_000, 3_000, []PhaseAttribution{slowDownload(2)}, ConfidenceMedium, true},
		"a sixth more":                {100_000, 115_000, []PhaseAttribution{slowDownload(400)}, ConfidenceMedium, true},
		"download before not known":   {50_000, 100_000, []PhaseAttribution{tailAttribution(map[string]float64{"download": 380})}, ConfidenceMedium, true},
		"no anatomy":                  {50_000, 100_000, nil, ConfidenceMedium, false},
		"mixed without a download":    {50_000, 100_000, []PhaseAttribution{tailAttribution(map[string]float64{"server": 180, "connect": 180})}, ConfidenceMedium, false},
		"the server's time dominates": {50_000, 100_000, []PhaseAttribution{tailAttribution(map[string]float64{"server": 380})}, ConfidenceMedium, false},
	} {
		rng := rand.New(rand.NewSource(26))
		series := []Series{
			detectSeries("transaction/checkout/p95_ms", stepped(rng, 200, 100, 300, 800, 8)),
			clientSeries("http:payments", "response_bytes", signatures.KindPayloadSize, "bytes", stepped(rng, 200, 90, c.before, c.after, 40)),
		}
		levels := oneLevel(200)
		anomalies, detection, _ := detect(t, DetectionInput{Series: series, Levels: levels})
		hypotheses, _, limitations := HypothesizeWithPhases(anomalies, series, detection.Judged, downstreamGraph(t), levels, DefaultDetectParams, c.phases)
		h := hypothesisFor(hypotheses, "payload_growth")
		if h == nil || h.Confidence != c.confidence || hasLimitation(limitations, LimitationPhaseTransfer) != c.transfer {
			t.Errorf("%s: %+v %+v", name, h, limitations)
		}
		// Growth that nothing connects to the symptom explains no download.
		if hypotheses, _, limitations = HypothesizeWithPhases(anomalies, series, detection.Judged, Graph{}, levels, DefaultDetectParams, c.phases); len(c.phases) > 0 && c.phases[0].Phases["download"] > 0 && !hasLimitation(limitations, LimitationPhaseTransfer) {
			t.Errorf("%s, unconnected: %+v %+v", name, hypotheses, limitations)
		}
	}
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
		hypotheses, _, limitations := HypothesizeWithPhases(anomalies, series, detection.Judged, downstreamGraph(t), levels, DefaultDetectParams, []PhaseAttribution{slowDownload(400)})
		return hypotheses, limitations
	}
	// 380 ms more to download on top of 400.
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
