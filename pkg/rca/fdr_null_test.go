package rca

import (
	"encoding/json"
	"fmt"
	"math"
	"math/rand"
	"os"
	"runtime"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"
)

// nullAxes are what fdr_null.json is simulated for.
var nullAxes = nullTable{
	Params:       nullParams(DefaultDetectParams),
	Baselines:    []float64{5, 10, 30, 120},
	Lengths:      []float64{10, 30, 100, 300, 1000, 3000},
	Correlations: []float64{0, .3, .6, .9},
}

const nullSimulations = 20000

// nullSeries is unchanging noise, each bucket like the one before by
// correlation, with no floor under its scale. It is of a kind whose scale is its
// spread alone: of a latency or a provider's series, which may stray as far as its
// longer side without it counting, the chance given is then no smaller than it is.
func nullSeries(rng *rand.Rand, n int, correlation float64, bucket time.Duration) Series {
	s := Series{ID: "monitor/null", Kind: SeriesClient, Observation: ObservationInterval, Bucket: bucket, Points: make([]SeriesPoint, n)}
	v := rng.NormFloat64()
	for i := range s.Points {
		s.Points[i] = SeriesPoint{At: detectStart.Add(time.Duration(i) * bucket), Value: v, Valid: true}
		v = correlation*v + math.Sqrt(1-correlation*correlation)*rng.NormFloat64()
	}
	return s
}

// nullTest runs the detector over one unchanging series, and returns how it
// strayed in a level of length buckets.
func nullTest(rng *rand.Rand, scope string, baseline, length int, correlation float64, params DetectParams) levelTest {
	o := &detectOutput{params: params, insufficient: map[string]bool{}, references: map[string][]timeSpan{}}
	bucket, starts := detectBucket, params.MinBaselineBuckets
	if baseline < starts {
		bucket, starts = time.Minute, params.MinBaselineBucketsFloor
	}
	level := func(from, to int) LoadLevel {
		return LoadLevel{Start: detectStart.Add(time.Duration(from) * bucket), End: detectStart.Add(time.Duration(to) * bucket), VUsers: 10}
	}
	s := nullSeries(rng, baseline+length, correlation, bucket)
	switch {
	case scope == ScopeLoad:
		before := nullSeries(rng, baseline, correlation, bucket)
		s.Points = s.Points[:length]
		o.againstBaseline(s, []LoadLevel{level(0, length)}, before, []LoadLevel{level(0, baseline)}, BaselineRef{}, nil)
	case baseline > starts:
		// An earlier level at the same load gave the baseline.
		o.inRun(s, []LoadLevel{level(0, baseline), level(baseline, baseline+length)})
	default:
		o.inRun(s, []LoadLevel{level(0, baseline+length)})
	}
	return o.tests[len(o.tests)-1]
}

func simulateNullCell(params DetectParams, cell, simulations int, scope string, baseline, length int, correlation float64) nullRow {
	params.SpreadWindow = 0  // patterns have their own chances
	params.RelativeFloor = 0 // of noise around nothing there is no share
	rng := rand.New(rand.NewSource(int64(cell) + 1))
	scores := make([]float64, simulations)
	for i := range scores {
		scores[i] = nullTest(rng, scope, baseline, length, correlation, params).strayed
	}
	slices.Sort(scores)
	round := func(v float64) float64 {
		v, _ = strconv.ParseFloat(strconv.FormatFloat(v, 'g', 4, 64), 64)
		return v
	}
	var row nullRow
	for i, share := range nullShares {
		row.Reached[i] = round(scores[int(float64(simulations)*(1-share))])
	}
	// The tail's probability-weighted moments. A bounded one is taken as
	// exponential, which gives no chance too small.
	past := scores[int(float64(simulations)*(1-nullShares[len(nullShares)-1])):]
	mean, weighted := 0.0, 0.0
	for i, v := range past {
		v -= row.Reached[len(nullShares)-1]
		mean += v / float64(len(past))
		weighted += v * float64(len(past)-1-i) / float64(len(past)-1) / float64(len(past))
	}
	shape := 2 - mean/(mean-2*weighted)
	if shape <= 0 {
		row.Scale = round(mean)
		return row
	}
	row.Shape, row.Scale = round(shape), round(2*mean*weighted/(mean-2*weighted))
	return row
}

func eachNullCell(visit func(cell int, scope string, baseline, length int, correlation float64)) {
	cell := 0
	for _, scope := range []string{ScopeTime, ScopeLoad} {
		for _, baseline := range nullAxes.Baselines {
			for _, length := range nullAxes.Lengths {
				for _, correlation := range nullAxes.Correlations {
					visit(cell, scope, int(baseline), int(length), correlation)
					cell++
				}
			}
		}
	}
}

// TestNullTable keeps fdr_null.json what the detector gives. After a change of
// the detector or of its parameters, write it again (a few minutes) with
//
//	APEXLOAD_RCA_NULL_TABLE=write go test ./pkg/rca -run TestNullTable -timeout 60m
//
// Calibration tries other alarm thresholds and relative floors, each of which needs
// a table of its own: APEXLOAD_RCA_NULL_TABLE_H and APEXLOAD_RCA_NULL_TABLE_FLOOR name
// one, and its table is written to the file APEXLOAD_RCA_NULL_TABLE_OUT names instead.
//
// Otherwise it simulates a few short cells again, with their tails, and more
// roughly a few of up to 300 buckets. Longer ones only a rewrite checks.
func TestNullTable(t *testing.T) {
	if os.Getenv("APEXLOAD_RCA_NULL_TABLE") == "write" {
		table, params, path := nullAxes, DefaultDetectParams, "fdr_null.json"
		for name, param := range map[string]*float64{"APEXLOAD_RCA_NULL_TABLE_H": &params.H, "APEXLOAD_RCA_NULL_TABLE_FLOOR": &params.RelativeFloor} {
			value := os.Getenv(name)
			if value == "" {
				continue
			}
			var err error
			if *param, err = strconv.ParseFloat(value, 64); err != nil {
				t.Fatal(err)
			}
			if path = os.Getenv("APEXLOAD_RCA_NULL_TABLE_OUT"); path == "" {
				t.Fatal("APEXLOAD_RCA_NULL_TABLE_OUT must name the file for parameters other than the default's")
			}
		}
		table.Params = nullParams(params)
		table.Scopes = map[string][]nullRow{ScopeTime: nil, ScopeLoad: nil}
		var work sync.WaitGroup
		slots := make(chan struct{}, runtime.GOMAXPROCS(0))
		rows := map[string][]nullRow{}
		for scope := range table.Scopes {
			rows[scope] = make([]nullRow, len(table.Baselines)*len(table.Lengths)*len(table.Correlations))
		}
		eachNullCell(func(cell int, scope string, baseline, length int, correlation float64) {
			into := &rows[scope][cell%len(rows[scope])]
			work.Go(func() {
				slots <- struct{}{}
				defer func() { <-slots }()
				*into = simulateNullCell(params, cell, nullSimulations, scope, baseline, length, correlation)
			})
		})
		work.Wait()
		table.Scopes = rows
		body, err := json.Marshal(table)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, append(body, '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	table := nullScores()
	if table.stale(DefaultDetectParams) {
		t.Fatal("fdr_null.json is of other detection parameters: write it again")
	}
	// The short cells again as they were written, tail and all: what a chance past
	// the last share comes from.
	near := func(got, want float64) bool { return math.Abs(got-want) <= .01*math.Abs(want)+.001 }
	eachNullCell(func(cell int, scope string, baseline, length int, correlation float64) {
		if length > 30 || cell%5 != 0 {
			return
		}
		want := table.Scopes[scope][cell%len(table.Scopes[scope])]
		got := simulateNullCell(DefaultDetectParams, cell, nullSimulations, scope, baseline, length, correlation)
		same := near(got.Shape, want.Shape) && near(got.Scale, want.Scale)
		for i := range nullShares {
			same = same && near(got.Reached[i], want.Reached[i])
		}
		if !same {
			t.Errorf("%s: %+v, table %+v", fmt.Sprint(scope, baseline, length, correlation), got, want)
		}
	})
	eachNullCell(func(cell int, scope string, baseline, length int, correlation float64) {
		if length > 300 || cell%17 != 0 {
			return
		}
		want := table.Scopes[scope][cell%len(table.Scopes[scope])]
		got := simulateNullCell(DefaultDetectParams, cell, 4000, scope, baseline, length, correlation)
		for i := range nullShares {
			if math.Abs(got.Reached[i]-want.Reached[i]) > .25*want.Reached[i]+.3 {
				t.Errorf("%s: %+v, table %+v", fmt.Sprint(scope, baseline, length, correlation), got, want)
				break
			}
		}
	})
}
