package api

import (
	"fmt"
	"math"
	"math/rand"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/protocol"
	"github.com/jasonczech/apexload/pkg/rca"
	"github.com/jasonczech/apexload/pkg/rca/signatures"
	"github.com/jasonczech/apexload/pkg/storage"
)

// checkoutStep is one step of the invented three-step checkout: its action,
// the dependency it calls and its duration in the iteration started at
// second i; mutate, when set, changes its row (a failed step fails its
// checkout).
type checkoutStep struct {
	action, target string
	ms             func(i int) float64
	mutate         func(i int, tx *TransactionEvent)
}

// checkoutArchiveFixture archives one checkout a second for six minutes. Its
// steps run one after another; each also gives an authored transaction row
// which, as in a real archive, copies the last step's dependency.
func checkoutArchiveFixture(t *testing.T, server *Server, store *storage.SQLiteStore, id string, steps []checkoutStep) *storage.RunArchiveRecord {
	t.Helper()
	record := exemplarArchiveFixture(t, server, store, id, nil)
	var rows []TransactionEvent
	for i := 0; i < 360; i++ {
		at := exemplarFixtureStart.Add(time.Duration(i)*time.Second + 100*time.Millisecond)
		vuser, start, total := i%5+1, at, 0.0
		var last TransactionEvent
		var failed *TransactionEvent
		for _, step := range steps {
			ms := step.ms(i)
			last = TransactionEvent{Timestamp: at, Group: "shop", ActionName: step.action, SourceTransaction: "Checkout", Population: "action", VUserID: vuser, Iteration: int64(i/5 + 1),
				DependencyType: "http", DependencyTarget: step.target, Success: true, StatusCode: 200, DurationMs: ms, TTFBMs: ms - 2}
			if step.mutate != nil {
				step.mutate(i, &last)
			}
			if !last.Success {
				copied := last
				failed = &copied
			}
			rows = append(rows, last)
			total += ms
			at = at.Add(time.Duration(ms * float64(time.Millisecond)))
		}
		if failed != nil {
			last.Success, last.StatusCode, last.ErrorMessage = false, failed.StatusCode, failed.ErrorMessage
		}
		last.Timestamp, last.ActionName, last.SourceTransaction, last.Population, last.BusinessTransaction, last.DurationMs = start, "Checkout", "", "transaction", true, total
		rows = append(rows, last)
	}
	writeArchiveSidecar(t, record, "transactions.jsonl", rows, func(m *RunArchiveManifest) { m.TransactionCount = int64(len(rows)) })
	record.TransactionCount = int64(len(rows))
	if err := store.SaveRunArchive(record); err != nil {
		t.Fatal(err)
	}
	return record
}

// checkoutSteps are three steps of which the payment slows from 60 ms to
// slowed at 200 s.
func checkoutSteps(slowed float64) []checkoutStep {
	jitter := func(base float64) func(int) float64 { return func(i int) float64 { return base + float64(i%7) } }
	return []checkoutStep{
		{"GET /cart", "cart.shop.local", jitter(40), nil},
		{"POST /pay", "payments.shop.local", func(i int) float64 {
			if i >= 200 {
				return slowed + float64(i%7)
			}
			return 60 + float64(i%7)
		}, nil},
		{"POST /order", "orders.shop.local", jitter(50), nil},
	}
}

func rcaCheckoutAssessment(t *testing.T, slowed float64) *rca.Assessment {
	t.Helper()
	server, store := baselineTestServer(t)
	checkoutArchiveFixture(t, server, store, "rca-run", checkoutSteps(slowed))
	t.Setenv("APEXLOAD_RCA_V2_PROJECTS", storage.DefaultProjectID)
	return completedRCAAssessment(t, server, "rca-run", map[string]any{})
}

func TestRCANamesTheSlowDependency(t *testing.T) {
	assessment := rcaCheckoutAssessment(t, 460)
	h := rcaHypothesis(assessment, "downstream_slowdown")
	want := []string{rca.TransactionNodeID("Checkout"), rca.ActionNodeID("POST /pay"), rca.DependencyNodeID("http:payments.shop.local")}
	if h == nil || h.Rank != 1 || !slices.Equal(h.Path, want) {
		t.Fatalf("want path %v, got %+v\nanomalies %+v", want, h, assessment.Anomalies)
	}
	healthy := rcaCheckoutAssessment(t, 60)
	if len(healthy.Hypotheses) != 0 || len(healthy.Anomalies) != 0 {
		t.Fatalf("steady run: %+v %+v", healthy.Hypotheses, healthy.Anomalies)
	}
}

func dependencyTestWindows(n int) []IntervalSummaryRecord {
	var out []IntervalSummaryRecord
	for i := 1; i <= n; i++ {
		out = append(out, IntervalSummaryRecord{Timestamp: exemplarFixtureStart.Add(time.Duration(i) * 10 * time.Second), SampleWindowSeconds: 10})
	}
	return out
}

func seriesByID(groups ...[]rca.Series) map[string]rca.Series {
	out := map[string]rca.Series{}
	for _, s := range slices.Concat(groups...) {
		out[s.ID] = s
	}
	return out
}

func TestRCADependencySeriesFromArchiveTiming(t *testing.T) {
	collector := newDependencyCollector(&RunArchiveManifest{TransactionsFile: "transactions.jsonl"}, dependencyTestWindows(3))
	add := func(second float64, tx TransactionEvent) {
		tx.Timestamp = exemplarFixtureStart.Add(time.Duration(second * float64(time.Second)))
		tx.DependencyType, tx.DependencyTarget = "http", "api"
		collector.add(&tx)
	}
	for i := 0; i < 5; i++ {
		// 100 ms to first byte, 20 of them connecting; one request failed.
		add(5, TransactionEvent{Population: "action", DNSMs: 5, ConnectMs: 10, TLSMs: 5, TTFBMs: 100, DurationMs: 130, Success: i > 0})
		// No first byte: the server's time is unknown, the total is not.
		add(15, TransactionEvent{Population: "action", DurationMs: 90})
		// A transaction row copies its source request's times.
		add(5, TransactionEvent{Population: "transaction", BusinessTransaction: true, DNSMs: 400, TTFBMs: 900, DurationMs: 900})
	}
	// Too few requests for a percentile or a rate, but not for a count.
	add(25, TransactionEvent{Population: "action", DNSMs: 30, TTFBMs: 70, DurationMs: 90, Success: true})
	causes, detail, limitations := collector.series()
	// These rows recorded neither response sizes nor connection reuse.
	// The widest windows still hold too few in one of three.
	if limitationCodes(limitations) != limitationByteEvidenceMissing+","+limitationConnectionClassUnknown {
		t.Fatalf("%+v", limitations)
	}
	got := seriesByID(causes, detail)
	for suffix, want := range map[string]struct {
		measures, role string
		values         [3]float64
	}{
		"server_ms":  {signatures.KindDownstreamLatency, rca.RoleCause, [3]float64{80, -1, -1}},
		"error_rate": {signatures.KindDownstreamErrors, rca.RoleCause, [3]float64{20, 100, -1}},
		"dns_ms":     {signatures.KindDNS, rca.RoleCause, [3]float64{5, -1, 30}},
		"connect_ms": {signatures.KindConnect, rca.RoleCause, [3]float64{10, -1, -1}},
		"tls_ms":     {signatures.KindTLS, rca.RoleCause, [3]float64{5, -1, -1}},
		"total_ms":   {"", rca.RoleDetail, [3]float64{130, 90, -1}},
		"throughput": {"", rca.RoleDetail, [3]float64{.5, .5, .1}},
	} {
		s, ok := got["dependency/http:api/"+suffix]
		if !ok || s.Measures != want.measures || s.Role != want.role || s.Bucket != 10*time.Second || !slices.Equal(s.Nodes, []string{rca.DependencyNodeID("http:api")}) || len(s.Points) != 3 {
			t.Fatalf("%s: %+v", suffix, s)
		}
		for i, value := range want.values {
			if p := s.Points[i]; p.Valid != (value >= 0) || p.Valid && math.Abs(p.Value-value) > value*.006 {
				t.Errorf("%s interval %d: %+v, want %v", suffix, i, p, value)
			}
		}
	}
	if len(got) != 7 {
		t.Fatalf("%d series", len(got))
	}
}

// Beside live interval distributions, which count a result when it
// completes, a request belongs to the interval it ended in.
func TestRCADependencyRowsUseTheTransactionClock(t *testing.T) {
	tx := TransactionEvent{Timestamp: exemplarFixtureStart.Add(8 * time.Second), DurationMs: 5000}
	rows := newRCARowWindows(&RunArchiveManifest{}, dependencyTestWindows(3))
	if got := rows.index(&tx); got != 0 {
		t.Fatalf("rebuilt distributions: interval %d", got)
	}
	native := &RunArchiveManifest{IntervalDistributionsFile: "d", IntervalDistributionsSource: intervalDistributionSourceNative}
	rows = newRCARowWindows(native, dependencyTestWindows(3))
	if got := rows.index(&tx); got != 1 {
		t.Fatalf("live distributions: interval %d", got)
	}
}

func TestRCADependencyBoundsAreDisclosed(t *testing.T) {
	fill := func(n int) *dependencyCollector {
		c := newDependencyCollector(&RunArchiveManifest{}, dependencyTestWindows(2))
		for d := 0; d < n; d++ {
			// The first dependency is the least busy.
			for i := 0; i < 5+min(d, 1); i++ {
				c.add(&TransactionEvent{Timestamp: exemplarFixtureStart.Add(5 * time.Second), Population: "action", DependencyType: "http", DependencyTarget: fmt.Sprintf("d%03d", d), DurationMs: 10 + float64(i*7), TTFBMs: 9, Success: true,
					ByteEvidence: protocol.ByteEvidenceNone, ServerTelemetry: &protocol.ServerTelemetry{ConnectionReused: true}})
			}
		}
		return c
	}
	causes, _, limitations := fill(rca.MaxDependencies).series()
	if len(limitations) != 0 || len(causes) != 2*rca.MaxDependencies {
		t.Fatalf("%d series, %+v", len(causes), limitations)
	}
	causes, _, limitations = fill(rca.MaxDependencies + 1).series()
	if limitationCodes(limitations) != limitationDependencySeriesCut || len(causes) != 2*rca.MaxDependencies ||
		slices.ContainsFunc(causes, func(s rca.Series) bool { return strings.Contains(s.ID, "d000") }) {
		t.Fatalf("%d series, %+v", len(causes), limitations)
	}
	if _, _, limitations = fill(rca.MaxDependencyCandidates + 1).series(); !strings.Contains(limitationCodes(limitations), limitationDependencyCandidatesCut) {
		t.Fatalf("%+v", limitations)
	}
	previous := maxDependencyCollectorBytes
	maxDependencyCollectorBytes = 2 << 10
	defer func() { maxDependencyCollectorBytes = previous }()
	c := fill(40)
	if _, _, limitations = c.series(); limitationCodes(limitations) != limitationDependencyCandidatesCut+","+limitationDependencyDetailCut+","+limitationRowWindowsWidened || c.bytes > maxDependencyCollectorBytes || len(c.dependencies) == 0 {
		t.Fatalf("%d bytes, %d kept, %+v", c.bytes, len(c.dependencies), limitations)
	}
}

func TestRCALatencyHistogramQuantiles(t *testing.T) {
	rng := rand.New(rand.NewSource(3))
	var h latencyHistogram
	var values []float64
	for i := 0; i < 5000; i++ {
		v := math.Exp(rng.NormFloat64() + 5)
		values = append(values, v)
		h.add(v)
	}
	slices.Sort(values)
	for _, q := range []float64{.5, .95, .99} {
		if want, got := values[int(q*4999)], h.quantile(q); math.Abs(got-want) > want*.01 {
			t.Errorf("q%v: %v, want %v", q, got, want)
		}
	}
	var zero latencyHistogram
	zero.add(0)
	if zero.quantile(.95) != 0 {
		t.Fatal("zero")
	}
}

func TestRCAYieldingSeriesOrder(t *testing.T) {
	series := []rca.Series{{ID: "transaction/a"}, {ID: "dependency/x/total_ms", Role: rca.RoleDetail}, {ID: rca.SeriesJointPrefix + "1"}, {ID: "imported/x"}}
	kept, dropped := trimRCAYieldingSeries(series, 3)
	if len(kept) != 3 || limitationCodes(rcaYieldedLimitations(dropped)) != limitationDependencyDetailCut || rcaDetectionEvidenceLimited(rcaYieldedLimitations(dropped)) {
		t.Fatalf("%+v %+v", kept, dropped)
	}
	if kept, dropped = trimRCAYieldingSeries(series, 1); len(kept) != 2 || len(dropped) != 2 {
		t.Fatalf("%+v %+v", kept, dropped)
	}
}
