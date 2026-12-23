package api

import (
	"fmt"
	"math/rand"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/protocol"
	"github.com/jasonczech/apexload/pkg/rca"
)

// lowRateRun is half an hour of one-second windows in which the checkout
// slows at 20 minutes. Its requests to payments arrive at random, rate a
// second; affects says how often one is changed by mark before and after.
func lowRateRun(seed int64, rate, before, after float64, mark func(*TransactionEvent)) ([]rca.Hypothesis, []rca.Limitation) {
	const seconds = 1800
	rng := rand.New(rand.NewSource(seed))
	c := newDependencyCollector(&RunArchiveManifest{}, secondWindows(seconds))
	for at := rng.ExpFloat64() / rate; at < seconds; at += rng.ExpFloat64() / rate {
		tx := requestAt(at, "payments", 50+rng.Float64()*10)
		tx.Attempts, tx.ByteEvidence, tx.BytesReceived = 1, protocol.ByteEvidenceHTTPBody, 20_000
		share := before
		if at >= 1200 {
			share = after
		}
		if rng.Float64() < share {
			mark(tx)
		}
		c.add(tx)
	}
	series, _, limitations := c.series()
	p95 := rca.Series{ID: "transaction/Checkout/p95_ms", Kind: rca.SeriesLatency, Unit: "ms", Observation: rca.ObservationInterval, Bucket: time.Second}
	for i := range seconds {
		value := 300 + rng.NormFloat64()*15
		if i >= 1200 {
			value += 400
		}
		p95.Points = append(p95.Points, rca.SeriesPoint{At: exemplarFixtureStart.Add(time.Duration(i) * time.Second), Value: value, Valid: true})
	}
	series = append(series, p95)
	levels := []rca.LoadLevel{{Start: exemplarFixtureStart, End: exemplarFixtureStart.Add(seconds * time.Second), VUsers: 5}}
	anomalies, detection, _ := rca.Detect(rca.DetectionInput{Series: series, Levels: levels}, rca.DefaultDetectParams, nil)
	hypotheses, _, _ := rca.Hypothesize(anomalies, series, detection.Judged, rca.Graph{}, levels, rca.DefaultDetectParams)
	return hypotheses, limitations
}

// A constant low rate of retries, 429s, failures or large responses is no
// cause of a slowdown on windows of a second; one that rose with it is.
func TestRCALowConstantRatesAreNoCause(t *testing.T) {
	marks := map[string]func(*TransactionEvent){
		"retries":           func(tx *TransactionEvent) { tx.Attempts = 3 },
		"rate_limited":      func(tx *TransactionEvent) { tx.Attempts, tx.ThrottledAttempts = 3, 3 },
		"downstream_errors": func(tx *TransactionEvent) { tx.Success = false },
		"payload_growth":    func(tx *TransactionEvent) { tx.BytesReceived = 1_000_000 },
	}
	const seeds = 6
	for signature, mark := range marks {
		for _, c := range []struct {
			rate, before, after float64
			rose                bool
		}{{10, .03, .03, false}, {20, .01, .01, false}, {6, .05, .05, false}, {1, .03, .03, false}, {10, .03, .2, true}, {3, 0, .25, true}, {3, 0, 1, true}} {
			supported := 0
			for seed := range int64(seeds) {
				hypotheses, limitations := lowRateRun(seed, c.rate, c.before, c.after, mark)
				if slices.ContainsFunc(hypotheses, func(h rca.Hypothesis) bool { return h.Signature == signature }) {
					supported++
				}
				if strings.Contains(limitationCodes(limitations), limitationDependencySparse) {
					t.Errorf("%s %+v: %+v", signature, c, limitations)
				}
			}
			if !c.rose && supported > 0 || c.rose && supported < seeds-1 {
				t.Errorf("%s %+v: supported in %d of %d runs", signature, c, supported, seeds)
			}
		}
	}
}

// What was recorded too seldom to judge is said, not left out.
func TestRCADependencyEvidenceTooSparseIsSaid(t *testing.T) {
	c := newDependencyCollector(&RunArchiveManifest{}, secondWindows(1200))
	for i := range 1200 {
		tx := requestAt(float64(i)+.5, "payments", 50)
		tx.ByteEvidence, tx.ServerTelemetry = protocol.ByteEvidenceNone, &protocol.ServerTelemetry{ConnectionReused: true}
		if i%300 == 0 {
			tx.ByteEvidence, tx.BytesReceived = protocol.ByteEvidenceHTTPBody, 9000
		}
		c.add(tx)
	}
	causes, _, limitations := c.series()
	if _, ok := seriesByID(causes)["dependency/http:payments/response_bytes"]; ok || limitationCodes(limitations) != limitationDependencySparse {
		t.Fatalf("%+v", limitations)
	}
}

// Responses from the VUser's cache transferred nothing: as entries expire the
// mean of what was transferred stays.
func TestRCAResponseSizesLeaveOutTheCache(t *testing.T) {
	c := newDependencyCollector(&RunArchiveManifest{}, secondWindows(600))
	for i := range 6000 {
		tx := requestAt(float64(i)/10, "assets", 20)
		tx.ByteEvidence, tx.BytesReceived = protocol.ByteEvidenceHTTPBody, 100_000
		if i < 3000 && i%5 > 0 {
			tx.BytesReceived, tx.ProtocolEvidence = 0, map[string]any{"http_version_source": "cache"}
		}
		c.add(tx)
	}
	causes, _, _ := c.series()
	s := seriesByID(causes)["dependency/http:assets/response_bytes"]
	for _, p := range s.Points {
		if p.Valid && p.Value != 100_000 {
			t.Fatalf("%+v", p)
		}
	}
	if len(s.Points) == 0 {
		t.Fatal("no sizes")
	}
}

// Detail of a long run on one-second windows must not use up the heap the
// analysis has: every collector's series share one bound on their points.
func TestRCARowSeriesShareABoundOnPoints(t *testing.T) {
	const seconds = 8 * 3600
	points := func(series ...rca.Series) int {
		n := 0
		for _, s := range series {
			n += len(s.Points)
			if !slices.ContainsFunc(s.Points, func(p rca.SeriesPoint) bool { return p.Valid }) {
				t.Errorf("%s has no value", s.ID)
			}
			if len(s.Points) > rca.DefaultBudget.MaxSeriesPoints || s.Bucket > rca.MaxRowWindow {
				t.Errorf("%s: %d points of %s", s.ID, len(s.Points), s.Bucket)
			}
		}
		return n
	}
	// 110 transactions, each every ten seconds, failing two ways.
	e := newErrorCollector(&RunArchiveManifest{}, secondWindows(seconds))
	for i := 0; i < seconds; i += 10 {
		for n := range 110 {
			tx := errorRow(fmt.Sprintf("tx-%03d", n), "transaction", 0, "")
			switch (i/10 + n) % 40 {
			case 0:
				tx = errorRow(tx.ActionName, "transaction", 503, "unavailable")
			case 1:
				tx = errorRow(tx.ActionName, "transaction", 0, "timed out")
			}
			tx.Timestamp = exemplarFixtureStart.Add(time.Duration(i)*time.Second + time.Duration(n)*80*time.Millisecond)
			e.add(tx)
		}
	}
	series, limitations := e.series()
	if n := points(series...); len(series) != 330 || n > rca.MaxRowDetailPoints {
		t.Fatalf("%d series, %d points, %+v", len(series), n, limitations)
	}
	// 64 hosts called in bursts of five.
	d := newDependencyCollector(&RunArchiveManifest{}, secondWindows(seconds))
	for i := 0; i < seconds; i += 60 {
		for n := range rca.MaxDependencies {
			for k := range 5 {
				tx := requestAt(float64(i)+float64(k)/10+.05, fmt.Sprintf("host-%02d", n), 50)
				tx.Attempts, tx.ConnectMs = 1, 2
				tx.ByteEvidence, tx.BytesReceived = protocol.ByteEvidenceHTTPBody, 900
				d.add(tx)
			}
		}
	}
	causes, detail, _ := d.series()
	if n := points(slices.Concat(causes, detail)...); len(causes)+len(detail) < 8*rca.MaxDependencies || n > rca.MaxRowSeriesPoints {
		t.Fatalf("%d series, %d points", len(causes)+len(detail), n)
	}
}

// A transaction the load generator's own limit failed is in its error rate,
// so it is in the kinds of failure, as a kind of its own.
func TestRCAGeneratorLimitsAreAKindOfFailure(t *testing.T) {
	c := newErrorCollector(&RunArchiveManifest{}, secondWindows(600))
	const limit = "HTTP response capture memory budget exhausted: response capture memory budget"
	for i := range 6000 {
		at := exemplarFixtureStart.Add(time.Duration(i)*100*time.Millisecond + time.Millisecond)
		request, whole := errorRow("GET /cart", "action", 0, ""), errorRow("Checkout", "transaction", 0, "")
		if i >= 3000 {
			switch {
			case i%10 < 4:
				request, whole = errorRow("GET /cart", "action", 0, limit), errorRow("Checkout", "transaction", 0, limit)
				request.Interrupted = true
			case i%100 == 9:
				request, whole = errorRow("GET /cart", "action", 0, "connection refused"), errorRow("Checkout", "transaction", 0, "connection refused")
			}
		}
		request.SourceTransaction, request.Timestamp, whole.Timestamp = "Checkout", at, at
		c.add(request)
		c.add(whole)
	}
	series, limitations := c.series()
	s, ok := seriesByID(series)["transaction/Checkout/errors/"+engine.ErrorClassResourceLimit]
	if last := s.Points[len(s.Points)-1]; !ok || last.Value != 40 || limitationCodes(limitations) != limitationGeneratorFailures {
		t.Fatalf("%+v %+v", last, limitations)
	}
	counts := map[string]int{}
	for _, cell := range c.evidence().Series[0].Cells {
		for _, e := range cell.Errors {
			counts[e.Class] += e.Count
		}
		for _, f := range cell.First {
			if f.Class == engine.ErrorClassResourceLimit && f.Action != "" && f.Action != "GET /cart" {
				t.Fatalf("%+v", f)
			}
		}
	}
	if counts[engine.ErrorClassResourceLimit] != 1200 || counts[engine.ErrorClassConnection] != 30 {
		t.Fatalf("%v", counts)
	}
	if rcaErrorClassTitles[engine.ErrorClassResourceLimit] == "" {
		t.Fatal("no title")
	}
}

// A busy transaction that never fails gives way to a quiet one that does.
func TestRCAErrorCollectorKeepsWhatFailed(t *testing.T) {
	c := newErrorCollector(&RunArchiveManifest{}, dependencyTestWindows(2))
	c.add(errorRow("rare", "transaction", 503, "unavailable"))
	for i := range 2 * rca.MaxErrorTransactions {
		for range 3 {
			c.add(errorRow(fmt.Sprintf("tx-%03d", i), "transaction", 0, ""))
		}
	}
	if !slices.ContainsFunc(c.evidence().Series, func(s rca.ErrorSeries) bool { return s.ID == "transaction/rare" }) {
		t.Fatal("the failing transaction gave way")
	}
}

func TestRCAErrorSignatureHoldsNoToken(t *testing.T) {
	const token = "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiJpbnZlbnRlZC11c2VyIn0.c2lnbmF0dXJlLWludmVudGVk"
	const session = "Zk39sLq82MxPw71HtYb40QaV"
	got := rcaErrorSignature("Expected status active,\u202e got token " + token[:10] + "\u200b" + token[10:] + " for session " + session)
	for _, secret := range []string{token[:20], "c2lnbmf0", session, "\u202e", "\u200b"} {
		if strings.Contains(got, secret) || strings.Contains(got, strings.ToLower(secret)) {
			t.Fatal(got)
		}
	}
	if !strings.HasPrefix(got, "expected status active, got token") {
		t.Fatal(got)
	}
}

// What a hypothesis cites outside its chain is kept with it.
func TestRCATrimKeepsCitedEvidence(t *testing.T) {
	ref := func(id string) []rca.EvidenceRef { return []rca.EvidenceRef{{ID: id}} }
	a := &rca.Assessment{Hypotheses: []rca.Hypothesis{{Symptoms: []string{"slow"}, Supporting: ref("e-new"), Contradicting: ref("e-late")}}}
	for _, id := range []string{"slow", "new", "late", "other"} {
		a.Anomalies = append(a.Anomalies, rca.Anomaly{ID: id, Evidence: ref("e-" + id)})
	}
	trimRCAAssessment(a, func() bool { return len(a.Anomalies) <= 3 })
	if len(a.Hypotheses) != 1 || len(a.Anomalies) != 3 || slices.ContainsFunc(a.Anomalies, func(x rca.Anomaly) bool { return x.ID == "other" }) {
		t.Fatalf("%+v", a.Anomalies)
	}
}

// On one-second windows a checkout of five seconds is counted windows after
// its payment failed: the payment is still the first failure.
func TestRCAFirstFailureNamesTheRequestOnSecondWindows(t *testing.T) {
	c := newErrorCollector(&RunArchiveManifest{IntervalDistributionsFile: "d", IntervalDistributionsSource: intervalDistributionSourceNative}, secondWindows(60))
	start := exemplarFixtureStart.Add(20 * time.Second)
	pay := errorRow("POST /pay", "action", 503, "unavailable")
	pay.SourceTransaction, pay.Timestamp, pay.DurationMs, pay.EventID = "Checkout", start.Add(500*time.Millisecond), 400, "pay-1"
	whole := errorRow("Checkout", "transaction", 503, "unavailable")
	whole.Timestamp, whole.DurationMs = start, 5000
	c.add(pay)
	c.add(whole)
	var firsts []rca.FirstFailure
	for _, cell := range c.evidence().Series[0].Cells {
		firsts = append(firsts, cell.First...)
	}
	if len(firsts) != 2 || firsts[0].Action != "POST /pay" || firsts[1].Action != "" || !firsts[1].Started.Equal(start) || !firsts[1].At.After(firsts[0].At.Add(4*time.Second)) {
		t.Fatalf("%+v", firsts)
	}
}
