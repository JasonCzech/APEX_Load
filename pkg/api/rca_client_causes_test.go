package api

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/protocol"
	"github.com/jasonczech/apexload/pkg/rca"
)

// slowDownloads are checkouts whose payment answers as fast as ever but
// takes 400 ms to download, and twice that from 200 s, returning size bytes.
func slowDownloads(size func(i int) int64) []checkoutStep {
	steps := checkoutSteps(860)
	for s := range steps {
		steps[s].mutate = func(_ int, tx *TransactionEvent) {
			tx.ByteEvidence, tx.BytesReceived = protocol.ByteEvidenceHTTPBody, 2_000
		}
	}
	// No two alike, so some lie above the P95.
	slow := steps[1].ms
	steps[1].ms = func(i int) float64 {
		if i < 200 {
			return slow(i) + 400 + float64(i)/20
		}
		return slow(i) + float64(i)/20
	}
	steps[1].mutate = func(i int, tx *TransactionEvent) {
		tx.TTFBMs = 55 + float64(i%7)
		tx.ByteEvidence, tx.BytesReceived = protocol.ByteEvidenceHTTPBody, size(i)
	}
	return steps
}

func TestRCALargerResponsesExplainSlowDownloads(t *testing.T) {
	grown := rcaCheckoutWith(t, slowDownloads(func(i int) int64 {
		if i >= 200 {
			return 100_000
		}
		return 50_000
	}))
	h := rcaHypothesis(grown, "payload_growth")
	if h == nil || h.Rank != 1 || !slices.Contains(h.Path, rca.DependencyNodeID("http:payments.shop.local")) || strings.Contains(limitationCodes(grown.Limitations), rca.LimitationPhaseTransfer) {
		t.Fatalf("%+v\n%+v", grown.Hypotheses, grown.Limitations)
	}
	// Without the anatomy's download growth, the missing limitation would
	// prove nothing.
	if !slices.ContainsFunc(h.Supporting, func(e rca.EvidenceRef) bool { return e.Kind == "time_anatomy" }) {
		t.Fatalf("%+v", h)
	}
	if a := rcaAnomalyOf(grown, "dependency/http:payments.shop.local/response_bytes"); a == nil || a.Effect != 50_000 || a.Direction != rca.DirectionIncrease || a.Unit != "bytes" {
		t.Fatalf("%+v", a)
	}
	// The same slow download at a constant size is not explained.
	slower := rcaCheckoutWith(t, slowDownloads(func(int) int64 { return 50_000 }))
	if rcaHypothesis(slower, "payload_growth") != nil || !strings.Contains(limitationCodes(slower.Limitations), rca.LimitationPhaseTransfer) {
		t.Fatalf("%+v\n%+v", slower.Hypotheses, slower.Limitations)
	}
}

func TestRCAThrottledRequestsExplainErrorsWithoutAProvider(t *testing.T) {
	burst := func(from int) []checkoutStep {
		steps := checkoutSteps(60)
		steps[1].mutate = func(i int, tx *TransactionEvent) {
			tx.Attempts = 1
			if i >= from && i%2 == 0 {
				tx.Attempts, tx.ThrottledAttempts, tx.Success, tx.StatusCode = 3, 3, false, 429
			}
		}
		return steps
	}
	assessment := rcaCheckoutWith(t, burst(200))
	h := rcaHypothesis(assessment, "rate_limited")
	if h == nil || !slices.Contains(h.Nodes, rca.DependencyNodeID("http:payments.shop.local")) || !slices.Contains(h.ConfidenceReasons, "most of the added failures are HTTP 429 responses") {
		t.Fatalf("%+v", assessment.Hypotheses)
	}
	if healthy := rcaCheckoutWith(t, burst(1000)); len(healthy.Hypotheses) != 0 || len(healthy.Anomalies) != 0 {
		t.Fatalf("%+v %+v", healthy.Hypotheses, healthy.Anomalies)
	}
}

func clientRow(target string, mutate func(*TransactionEvent)) *TransactionEvent {
	tx := &TransactionEvent{Timestamp: exemplarFixtureStart.Add(5 * time.Second), Population: "action", ActionName: "GET /x", DependencyType: "http", DependencyTarget: target,
		DurationMs: 10, TTFBMs: 9, Success: true, StatusCode: 200, ByteEvidence: protocol.ByteEvidenceNone, ServerTelemetry: &protocol.ServerTelemetry{ConnectionReused: true}}
	mutate(tx)
	return tx
}

func TestRCAClientObservedSeries(t *testing.T) {
	c := newDependencyCollector(&RunArchiveManifest{}, dependencyTestWindows(2))
	for i := 0; i < 10; i++ {
		c.add(clientRow("a", func(tx *TransactionEvent) {
			// Two of ten were retried twice, throttled once each; the HTTP
			// attempts inside an engine attempt are not added.
			tx.Attempts, tx.HTTPVersion = 1, "HTTP/2.0"
			tx.ByteEvidence, tx.BytesReceived = protocol.ByteEvidenceHTTPBody, 1000
			switch {
			case i < 2:
				tx.Attempts, tx.ThrottledAttempts, tx.HTTPVersionFallback = 3, 1, "h3"
			case i < 5:
				tx.ConnectMs = 1
			case i == 9:
				// Failed responses have no size of interest.
				tx.Success, tx.StatusCode, tx.BytesReceived = false, 500, 90_000
			}
		}))
	}
	// Another contract's bytes are never averaged in, and "none" is no zero.
	c.add(clientRow("a", func(tx *TransactionEvent) {
		tx.ByteEvidence, tx.BytesReceived = protocol.ByteEvidenceGRPCUncompressedPayload, 1<<20
	}))
	c.add(clientRow("a", func(*TransactionEvent) {}))
	causes, detail, limitations := c.series()
	got := seriesByID(causes, detail)
	for id, want := range map[string]float64{"retry_rate": 40, "throttled_rate": float64(2) / 14 * 100, "response_bytes": 1000, "fallback_rate": 20, "new_connection_rate": 25} {
		s := got["dependency/http:a/"+id]
		if len(s.Points) == 0 || !s.Points[0].Valid || s.Points[0].Value != want || s.Points[1].Valid {
			t.Errorf("%s: want %v, got %+v", id, want, s.Points)
		}
	}
	if len(limitations) != 0 || got["dependency/http:a/response_bytes"].Contract != protocol.ByteEvidenceHTTPBody {
		t.Fatalf("%+v %+v", limitations, got["dependency/http:a/response_bytes"])
	}

	// Rows that recorded neither: gaps and a limitation, not zeros. A
	// protocol that never measures either says nothing.
	c = newDependencyCollector(&RunArchiveManifest{}, dependencyTestWindows(2))
	for i := 0; i < 10; i++ {
		c.add(clientRow("a", func(tx *TransactionEvent) {
			tx.ByteEvidence, tx.ServerTelemetry = "", nil
			if i < 4 {
				tx.ConnectMs = 1
			}
		}))
		c.add(clientRow("orders", func(tx *TransactionEvent) {
			tx.DependencyType, tx.ByteEvidence, tx.ServerTelemetry = "database", "", nil
		}))
	}
	causes, detail, limitations = c.series()
	for id := range seriesByID(causes, detail) {
		for _, suffix := range []string{"retry_rate", "throttled_rate", "response_bytes", "fallback_rate", "new_connection_rate"} {
			if strings.HasSuffix(id, suffix) {
				t.Errorf("unrecorded evidence became a series: %s", id)
			}
		}
	}
	if limitationCodes(limitations) != limitationByteEvidenceMissing+","+limitationConnectionClassUnknown || !strings.HasPrefix(limitations[0].Detail, "10 successful requests to 1 dep") {
		t.Fatalf("%+v", limitations)
	}
}
