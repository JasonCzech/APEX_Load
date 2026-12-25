package api

import (
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/rca"
	"github.com/jasonczech/apexload/pkg/rca/signatures"
	"github.com/jasonczech/apexload/pkg/storage"
)

func rcaAnomalyOf(a *rca.Assessment, series string) *rca.Anomaly {
	for i := range a.Anomalies {
		if a.Anomalies[i].Series == series {
			return &a.Anomalies[i]
		}
	}
	return nil
}

func rcaCheckoutWith(t *testing.T, steps []checkoutStep) *rca.Assessment {
	t.Helper()
	server, store := baselineTestServer(t)
	checkoutArchiveFixture(t, server, store, "rca-run", steps)
	t.Setenv("APEXLOAD_RCA_V2_PROJECTS", storage.DefaultProjectID)
	return completedRCAAssessment(t, server, "rca-run", map[string]any{})
}

func TestRCAErrorStructureOfAMixedFailure(t *testing.T) {
	steps := checkoutSteps(60)
	// From 200 s eight of ten payments fail: six with a 503, two by timeout.
	steps[1].mutate = func(i int, tx *TransactionEvent) {
		tx.EventID = fmt.Sprintf("event-%03d", i)
		switch n := i % 10; {
		case i < 200 || n >= 8:
		case n < 6:
			tx.Success, tx.StatusCode, tx.ErrorMessage = false, 503, fmt.Sprintf("Payment 88%d unavailable, password=hunter2secret", i)
		default:
			tx.Success, tx.StatusCode, tx.ErrorMessage = false, 0, "context deadline exceeded"
		}
	}
	assessment := rcaCheckoutWith(t, steps)
	a := rcaAnomalyOf(assessment, "transaction/Checkout/error_rate")
	if a == nil || len(a.Errors) != 2 || a.FirstFailure == nil {
		t.Fatalf("%+v\n%+v", a, assessment.Limitations)
	}
	for i, want := range []rca.ErrorClassShare{{Class: engine.ErrorClassHTTP5xx, SharePct: 75, DeltaPts: 60, StatusCode: 503}, {Class: engine.ErrorClassTimeout, SharePct: 25, DeltaPts: 20}} {
		if got := a.Errors[i]; got.Class != want.Class || got.StatusCode != want.StatusCode || math.Abs(got.SharePct-want.SharePct) > 2 || math.Abs(got.DeltaPts-want.DeltaPts) > 2 {
			t.Errorf("got %+v, want %+v", got, want)
		}
	}
	first := a.FirstFailure
	if first.Action != "POST /pay" || first.EventID != "event-200" || first.StatusCode != 503 || first.Class != engine.ErrorClassHTTP5xx ||
		!first.At.After(exemplarFixtureStart.Add(200*time.Second)) || !strings.HasPrefix(first.Signature, "payment # unavailable") {
		t.Fatalf("%+v", first)
	}
	body, _ := json.Marshal(assessment)
	if strings.Contains(string(body), "hunter2secret") || strings.Contains(string(body), "Payment 88") {
		t.Fatal("a raw error message reached the assessment")
	}
	h := rcaHypothesis(assessment, "downstream_errors")
	if h == nil || !slices.Contains(h.ConfidenceReasons, "most of the added failures are HTTP 5xx responses") {
		t.Fatalf("%+v", h)
	}
	// The kinds are detail series of the transaction, never symptoms.
	for _, class := range []string{engine.ErrorClassHTTP5xx, engine.ErrorClassTimeout} {
		detail := rcaAnomalyOf(assessment, "transaction/Checkout/errors/"+class)
		if detail == nil {
			t.Fatalf("no anomaly for %s: %+v", class, assessment.Anomalies)
		}
		for _, h := range assessment.Hypotheses {
			if slices.Contains(h.Symptoms, detail.ID) {
				t.Fatalf("a kind of failure as a symptom: %+v", h)
			}
		}
	}
}

func TestRCASaysWhetherSuccessesSlowedToo(t *testing.T) {
	// Payments that fail do so after 5 s; the others keep their time.
	timeouts := func(slow float64) []checkoutStep {
		steps := checkoutSteps(60)
		fails := func(i int) bool { return i >= 200 && i%4 == 0 }
		steps[1].ms = func(i int) float64 {
			switch {
			case fails(i):
				return 5000
			case i >= 200:
				return slow
			}
			return 60
		}
		steps[1].mutate = func(i int, tx *TransactionEvent) {
			if fails(i) {
				tx.Success, tx.StatusCode, tx.ErrorMessage = false, 0, "request timed out"
			}
		}
		return steps
	}
	for want, slow := range map[string]float64{rca.SuccessFailuresOnly: 60, rca.SuccessAlsoSlowed: 400} {
		a := rcaAnomalyOf(rcaCheckoutWith(t, timeouts(slow)), "transaction/Checkout/p95_ms")
		if a == nil || a.SuccessShift != want {
			t.Errorf("want %s, got %+v", want, a)
		}
	}
}

func errorRow(name string, population string, status int, message string) *TransactionEvent {
	return &TransactionEvent{Timestamp: exemplarFixtureStart.Add(5 * time.Second), Population: population, ActionName: name, DurationMs: 10, Success: status == 0 && message == "", StatusCode: status, ErrorMessage: message}
}

func TestRCAErrorCollectorLeavesOutWhatTheSystemDidNotCause(t *testing.T) {
	c := newErrorCollector(&RunArchiveManifest{}, dependencyTestWindows(2))
	stopped := errorRow("Checkout", "transaction", 0, "timed out")
	stopped.Interrupted = true
	limited := errorRow("GET /cart", "action", 0, "browser resource limit reached")
	limited.Interrupted = true
	for _, tx := range []*TransactionEvent{errorRow("GET /cart", "action", 0, ""), errorRow("Checkout", "transaction", 0, ""), errorRow("Checkout", "transaction", 0, "expected 200, got 503"), stopped, limited} {
		c.add(tx)
	}
	e := c.evidence()
	if len(e.Series) != 1 || e.Series[0].ID != "transaction/Checkout" || e.Series[0].Cells[0].Count != 2 ||
		!slices.Equal(e.Series[0].Cells[0].Errors, []rca.ErrorCount{{Class: engine.ErrorClassHTTP5xx, Status: 503, Count: 1}}) {
		t.Fatalf("%+v", e.Series)
	}
	series, limitations := c.series()
	// One failure is too few for a series of its kind, and one success for a
	// percentile.
	if len(series) != 0 || limitationCodes(limitations) != limitationGeneratorFailures {
		t.Fatalf("%+v %+v", series, limitations)
	}
	// A run that authored nothing is judged on its actions.
	c = newErrorCollector(&RunArchiveManifest{}, dependencyTestWindows(2))
	c.add(errorRow("GET /cart", "action", 500, ""))
	if e = c.evidence(); len(e.Series) != 1 || e.Series[0].ID != "action/GET /cart" {
		t.Fatalf("%+v", e.Series)
	}
}

// A transaction markers close says only that it failed. What failed first in it
// says how, also of one around it and where the request names none.
func TestRCAMarkedTransactionFailsAsItsRequestDid(t *testing.T) {
	c := newErrorCollector(&RunArchiveManifest{}, dependencyTestWindows(2))
	add := func(name, population string, vuser int, from, ms float64, status int, message string) {
		tx := errorRow(name, population, status, message)
		tx.Timestamp, tx.DurationMs, tx.VUserID, tx.EventID = exemplarFixtureStart.Add(time.Duration(from*float64(time.Second))), ms, vuser, name
		c.add(tx)
	}
	add("GET /old", "action", 1, 1, 10, 404, "")
	add("GET /a", "action", 1, 2.1, 10, 503, "")
	add("GET /b", "action", 1, 2.2, 10, 0, "request timed out")
	add("Inner", "transaction", 1, 2, 500, 0, "transaction failed")
	for i := range 2 * maxFailingOfVUser {
		add(fmt.Sprintf("GET /%d", i), "action", 1, 3, 10, 404, "")
	}
	add("Outer", "transaction", 1, 1.5, 3000, 0, "transaction failed")
	// Another VUser's failures are not its own, and no request failed here.
	add("Alone", "transaction", 2, 1, 3000, 0, "transaction failed")
	got := map[string]rca.ErrorCell{}
	for _, s := range c.evidence().Series {
		got[s.ID] = s.Cells[0]
	}
	for name, want := range map[string]rca.ErrorCount{"Inner": {Class: engine.ErrorClassHTTP5xx, Status: 503, Count: 1}, "Outer": {Class: engine.ErrorClassHTTP5xx, Status: 503, Count: 1}, "Alone": {Class: engine.ErrorClassOther, Count: 1}} {
		cell := got["transaction/"+name]
		named := slices.ContainsFunc(cell.First, func(f rca.FirstFailure) bool { return f.Action == "GET /a" && f.EventID == "GET /a" })
		if !slices.Equal(cell.Errors, []rca.ErrorCount{want}) || named != (name != "Alone") {
			t.Errorf("%s: %+v", name, cell)
		}
	}
	for i := range maxFailingVUsers + 1 {
		add("GET /a", "action", 10+i, 4+float64(i)/maxFailingVUsers, 10, 503, "")
	}
	if n := len(c.failing); n > maxFailingVUsers/2+2 {
		t.Fatalf("%d VUsers kept", n)
	}
}

func TestRCAErrorSignatureNamesNobody(t *testing.T) {
	if got := rcaErrorSignature("session_lost: observer 1 (Jo.Perf+1@acme.test) was sent to sign in"); got != "session_lost: observer # (<email>) was sent to sign in" {
		t.Fatal(got)
	}
}

// Only HTTP answers with an HTTP status: other adapters record 500 whatever
// failed, and gRPC its own codes.
func TestRCAErrorStatusIsOnlyHTTPs(t *testing.T) {
	for _, tc := range []struct {
		dependency, message string
		status              int
		want                rca.ErrorCount
	}{
		{"database", "query: context deadline exceeded", 500, rca.ErrorCount{Class: engine.ErrorClassTimeout, Count: 1}},
		{"database", "assertion failed: row_count expected 5, got 503", 500, rca.ErrorCount{Class: engine.ErrorClassAssertion, Count: 1}},
		{"network_tcp", "dial tcp: connection refused", 500, rca.ErrorCount{Class: engine.ErrorClassConnection, Count: 1}},
		{"kafka_topic", "not leader for partition", 500, rca.ErrorCount{Class: engine.ErrorClassOther, Count: 1}},
		{"java_vuser", "java_vuser transaction \"a\" failed with status 1", 500, rca.ErrorCount{Class: engine.ErrorClassOther, Count: 1}},
		{"grpc", "rpc error: code = Unavailable desc = connection refused", 14, rca.ErrorCount{Class: engine.ErrorClassConnection, Count: 1}},
		{"http", "", 500, rca.ErrorCount{Class: engine.ErrorClassHTTP5xx, Status: 500, Count: 1}},
		{"soap", "fault", 500, rca.ErrorCount{Class: engine.ErrorClassHTTP5xx, Status: 500, Count: 1}},
		{"", "expected status 200, got 404", 0, rca.ErrorCount{Class: engine.ErrorClassHTTP4xx, Status: 404, Count: 1}},
	} {
		c := newErrorCollector(&RunArchiveManifest{}, dependencyTestWindows(2))
		tx := errorRow("step", "action", tc.status, tc.message)
		tx.DependencyType = tc.dependency
		c.add(tx)
		if got := c.evidence().Series[0].Cells[0]; !slices.Equal(got.Errors, []rca.ErrorCount{tc.want}) || got.First[0].StatusCode != tc.want.Status {
			t.Errorf("%s %q: %+v", tc.dependency, tc.message, got)
		}
	}
}

func TestRCAErrorCollectorBounds(t *testing.T) {
	c := newErrorCollector(&RunArchiveManifest{}, dependencyTestWindows(2))
	for i := 0; i < rca.MaxErrorTransactions+5; i++ {
		for range 1 + min(i, 1) {
			c.add(errorRow(fmt.Sprintf("tx-%03d", i), "transaction", 0, ""))
		}
	}
	e := c.evidence()
	_, limitations := c.series()
	if len(e.Series) != rca.MaxErrorTransactions || limitationCodes(limitations) != limitationErrorClassSeriesCut || slices.ContainsFunc(e.Series, func(s rca.ErrorSeries) bool { return s.ID == "transaction/tx-000" }) {
		t.Fatalf("%d series, %+v", len(e.Series), limitations)
	}
	previous := maxErrorCollectorBytes
	maxErrorCollectorBytes = 4 << 10
	defer func() { maxErrorCollectorBytes = previous }()
	c = newErrorCollector(&RunArchiveManifest{}, dependencyTestWindows(2))
	for i := 0; i < 100; i++ {
		c.add(errorRow(fmt.Sprintf("tx-%03d", i), "transaction", 0, ""))
	}
	held := 0
	for _, s := range c.entries {
		held += s.bytes
	}
	held += c.refused[0].bytes + c.refused[1].bytes
	if c.bytes > maxErrorCollectorBytes || held != c.bytes || len(c.dropped) == 0 {
		t.Fatalf("%d bytes, %d held, %d dropped", c.bytes, held, len(c.dropped))
	}
}

// The signatures name kinds of failure as the engine's taxonomy does.
func TestRCASignatureErrorClassesAreTheEngines(t *testing.T) {
	if signatures.ErrorsConnection != engine.ErrorClassConnection || signatures.ErrorsHTTP5xx != engine.ErrorClassHTTP5xx || signatures.ErrorsResourceLimit != engine.ErrorClassResourceLimit || signatures.ErrorsOther != engine.ErrorClassOther {
		t.Fatal("the signatures' kinds of failure drifted from the engine's")
	}
}
