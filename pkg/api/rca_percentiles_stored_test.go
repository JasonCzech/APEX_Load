package api

import (
	"context"
	"math"
	"math/rand"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/rca"
)

// lostGeneratorRun is a run of 20 minutes at 40 checkouts a second, half from a
// generator whose rows were never collected. Checkouts slow twofold after ten.
// sketches says whether its intervals kept distributions.
func lostGeneratorRun(t *testing.T, sketches bool, change func(*RunArchiveManifest)) (*percentileCollector, rca.Series) {
	t.Helper()
	return lostGeneratorRunOf(t, "transaction", "Checkout", sketches, change)
}

// lostGeneratorRunOf is lostGeneratorRun of a transaction or action whose series
// has another name than its rows' Checkout.
func lostGeneratorRunOf(t *testing.T, node, stored string, sketches bool, change func(*RunArchiveManifest)) (*percentileCollector, rca.Series) {
	t.Helper()
	const seconds, bucket = 1200, 10
	server, store := baselineTestServer(t)
	record := exemplarArchiveFixture(t, server, store, "rca-lost", nil)
	rng := rand.New(rand.NewSource(3))
	var summaries []IntervalSummaryRecord
	var distributions []IntervalDistributionRecord
	var rows []TransactionEvent
	p95 := rca.Series{ID: node + "/" + stored + "/p95_ms", Kind: rca.SeriesLatency, Unit: "ms", Observation: rca.ObservationInterval, Bucket: bucket * time.Second}
	for i := range seconds / bucket {
		start := exemplarFixtureStart.Add(time.Duration(i) * bucket * time.Second)
		end := start.Add(bucket * time.Second)
		sketch := engine.NewDurationSketch()
		for n := range 40 * bucket {
			ms := usualCheckout(rng, 0)
			if i >= seconds/bucket/2 {
				ms *= 2
			}
			sketch.Add(ms * 1e6)
			if n%2 == 0 {
				rows = append(rows, TransactionEvent{Timestamp: end.Add(-time.Duration((ms + 1) * float64(time.Millisecond))), Population: node, BusinessTransaction: node == "transaction", ActionName: "Checkout", DurationMs: ms, Success: true})
			}
		}
		metric := IntervalDistributionMetric{Count: sketch.Count(), P95: sketch.Quantile(.95) / 1e6, PercentileQuality: intervalPercentileNativeScalar}
		if snapshot := sketch.Snapshot(); sketches {
			metric.DurationSketch, metric.PercentileQuality = &snapshot, intervalPercentileNativeSketch
		}
		summaries = append(summaries, IntervalSummaryRecord{Timestamp: end, SampleWindowSeconds: bucket})
		distributions = append(distributions, IntervalDistributionRecord{Schema: intervalDistributionSchema, Timestamp: end, WindowSeconds: bucket, Source: intervalDistributionSourceNative,
			Dimensions: map[string]map[string]IntervalDistributionMetric{node: {stored: metric}}})
		p95.Points = append(p95.Points, rca.SeriesPoint{At: start, Value: sketch.Quantile(.95) / 1e6, Valid: true, Count: int32(sketch.Count())})
	}
	writeArchiveSidecar(t, record, intervalDistributionsArchiveFileName, distributions, func(m *RunArchiveManifest) {
		m.IntervalDistributionsFile, m.IntervalDistributionsSource = intervalDistributionsArchiveFileName, intervalDistributionSourceNative
		m.SourceCoverage = &RunArchiveSourceCoverage{Mode: "best_effort", Sources: []RunArchiveSource{{Target: "gen-1", Collected: true}, {Target: "gen-2"}}}
		if change != nil {
			change(m)
		}
	})
	manifest, err := loadRunArchiveManifestFromRecord(record)
	if err != nil {
		t.Fatal(err)
	}
	c := newPercentileCollector(manifest, summaries)
	c.rows.levels = []rca.LoadLevel{{Start: exemplarFixtureStart, End: exemplarFixtureStart.Add(seconds * time.Second), VUsers: 5}}
	for i := range rows {
		c.add(&rows[i])
	}
	if err := c.fillFromIntervals(context.Background(), record, manifest); err != nil {
		t.Fatal(err)
	}
	return c, p95
}

// The rows of a lost generator are gone, but its intervals were stored: the
// p50, p99 and shape come from those.
func TestRCAPercentilesOfALostGenerator(t *testing.T) {
	for _, of := range [][2]string{{"transaction", "Checkout"}, {"action", "Checkout"}, {"action", "child:Checkout"}, {"transaction", "aggregate:Checkout"}} {
		t.Run(of[0]+" "+of[1], func(t *testing.T) { percentilesOfALostGenerator(t, of[0], of[1]) })
	}
}

func percentilesOfALostGenerator(t *testing.T, node, stored string) {
	c, p95 := lostGeneratorRunOf(t, node, stored, true, nil)
	series, limitations := c.percentileSeries([]rca.Series{p95}, nil, c.rows.levels, rca.MaxSeriesPoints)
	if strings.Contains(limitationCodes(limitations), rca.LimitationPercentilesUnavailable) || len(series) != 2 {
		t.Fatalf("%d series, %+v", len(series), limitations)
	}
	// The log-normal's own p50 and p99, before and after.
	for id, want := range map[string]float64{node + "/" + stored + "/p50_ms": 200, node + "/" + stored + "/p99_ms": 200 * math.Exp(.2*2.326)} {
		s := seriesByID(series)[id]
		if s.Evidence.Kind != "interval" || len(s.Points) == 0 {
			t.Fatalf("%s: %+v", id, s.Evidence)
		}
		first, last := s.Points[0], s.Points[len(s.Points)-1]
		if !first.Valid || !last.Valid || first.Count < 400 || math.Abs(first.Value-want) > want*.15 || math.Abs(last.Value-2*want) > 2*want*.15 {
			t.Errorf("%s went from %+v to %+v, want %.0f doubled", id, first, last, want)
		}
	}
	evidence := c.evidence()
	all := make([]bool, len(evidence.Windows))
	for i := range all {
		all[i] = true
	}
	total := 0
	for _, b := range evidence.Series[0].Merged(all) {
		total += b.Count
	}
	if total != 48_000 {
		t.Errorf("the shape rests on %d results, want all 48000", total)
	}
}

// Nothing is filled where the rows are what the archive has, or the intervals
// kept percentiles alone.
func TestRCAStoredPercentilesFillOnlyWhatIsMissing(t *testing.T) {
	for name, change := range map[string]func(*RunArchiveManifest){
		"every generator collected": func(m *RunArchiveManifest) { m.SourceCoverage.Sources[1].Collected = true },
		"no coverage recorded":      func(m *RunArchiveManifest) { m.SourceCoverage = nil },
		"rebuilt from rows": func(m *RunArchiveManifest) {
			m.IntervalDistributionsSource = intervalDistributionSourceRows
		},
		"percentiles alone": nil,
	} {
		t.Run(name, func(t *testing.T) {
			c, p95 := lostGeneratorRun(t, name != "percentiles alone", change)
			if c.entries["transaction/Checkout"].stored {
				t.Fatal("filled")
			}
			if _, limitations := c.percentileSeries([]rca.Series{p95}, nil, c.rows.levels, rca.MaxSeriesPoints); !strings.Contains(limitationCodes(limitations), rca.LimitationPercentilesUnavailable) {
				t.Errorf("%+v", limitations)
			}
		})
	}
}
