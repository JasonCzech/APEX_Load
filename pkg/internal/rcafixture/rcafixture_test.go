package rcafixture

import (
	"math"
	"reflect"
	"sort"
	"testing"
	"time"
)

func generate(t *testing.T, shape Shape, seed uint64) Run {
	t.Helper()
	run, err := Generate(Config{Shape: shape, Seed: seed})
	if err != nil {
		t.Fatal(err)
	}
	return run
}

func TestGenerateIsDeterministic(t *testing.T) {
	for _, shape := range Shapes() {
		first, second := generate(t, shape, 7), generate(t, shape, 7)
		if !reflect.DeepEqual(first, second) {
			t.Fatalf("%s: one seed gave two runs", shape)
		}
		if reflect.DeepEqual(first.Requests, generate(t, shape, 8).Requests) {
			t.Fatalf("%s: two seeds gave one run", shape)
		}
	}
}

func TestGenerateRefusesABadConfig(t *testing.T) {
	for _, config := range []Config{{Shape: "unknown"}, {}, {Shape: ShapeStep, Duration: time.Minute}, {Shape: ShapeStep, Duration: MinDuration + time.Second}} {
		if _, err := Generate(config); err == nil {
			t.Fatalf("%+v was accepted", config)
		}
	}
}

func TestSamplesStayInTheRunAndCarryJitter(t *testing.T) {
	for _, duration := range []time.Duration{MinDuration, DefaultDuration} {
		for _, shape := range Shapes() {
			run, err := Generate(Config{Shape: shape, Seed: 3, Duration: duration})
			if err != nil {
				t.Fatal(err)
			}
			n := int(duration / Interval)
			if len(run.Intervals) != n || len(run.Resources) != n || len(run.Provider) != 6*n || len(run.Requests) == 0 {
				t.Fatalf("%s: %d intervals, %d resources, %d provider samples, %d requests", shape, len(run.Intervals), len(run.Resources), len(run.Provider), len(run.Requests))
			}
			jitter := func(at, nominal time.Time) {
				if off := at.Sub(nominal).Abs(); off < time.Millisecond || off > 2*time.Millisecond {
					t.Fatalf("%s: jitter %s", shape, off)
				}
			}
			for i := range run.Intervals {
				end := run.Start.Add(time.Duration(i+1) * Interval)
				jitter(run.Intervals[i].End, end)
				jitter(run.Resources[i].At, end)
			}
			for i, sample := range run.Provider {
				jitter(sample.At, run.Start.Add(time.Duration(i%n)*Interval))
				if sample.Value <= 0 || sample.Value > 100 {
					t.Fatalf("%s: %+v", shape, sample)
				}
			}
			for i, request := range run.Requests {
				finished := request.At.Add(time.Duration(request.DurationMs * float64(time.Millisecond)))
				if request.At.Before(run.Start) || finished.After(run.End) || i > 0 && request.At.Before(run.Requests[i-1].At) ||
					request.DNSMs+request.ConnectMs >= request.TTFBMs || request.TTFBMs >= request.DurationMs {
					t.Fatalf("%s: %+v", shape, request)
				}
			}
		}
	}
}

// The interval noise is log-normal around one, with the stated spread and
// lag-one correlation.
func TestNoiseIsLogNormalAndAutocorrelated(t *testing.T) {
	const n, sigma = 20000, 0.04
	next := Config{Seed: 1}.noise("signal", sigma)
	logs := make([]float64, n)
	sum := 0.0
	for i := range logs {
		logs[i] = math.Log(next())
		sum += logs[i]
	}
	mean := sum / n
	variance, lagged, cubed := 0.0, 0.0, 0.0
	for i, v := range logs {
		d := v - mean
		variance += d * d
		cubed += d * d * d
		if i > 0 {
			lagged += d * (logs[i-1] - mean)
		}
	}
	spread := math.Sqrt(variance / n)
	if math.Abs(mean) > 0.002 || math.Abs(spread-sigma) > 0.002 || math.Abs(lagged/variance-Autocorrelation) > 0.03 || math.Abs(cubed/n/(spread*spread*spread)) > 0.1 {
		t.Fatalf("mean %f, spread %f, lag one %f", mean, spread, lagged/variance)
	}
}

// metricMean averages a service's metric over the samples in [from, to).
func metricMean(run Run, entity, metric string, from, to time.Time) float64 {
	sum, n := 0.0, 0
	for _, s := range run.Provider {
		if s.EntityID == entity && s.Metric == metric && !s.At.Before(from) && s.At.Before(to) {
			sum += s.Value
			n++
		}
	}
	return sum / float64(n)
}

// requestMean averages a transaction's latency and error share over [from, to).
func requestMean(run Run, transaction string, from, to time.Time) (latency, errors float64) {
	n := 0.0
	for _, r := range run.Requests {
		if r.Service.Transaction == transaction && !r.At.Before(from) && r.At.Before(to) {
			latency += r.DurationMs
			if r.Status >= 400 {
				errors++
			}
			n++
		}
	}
	return latency / n, errors / n
}

// Every label is true of its samples: the named metric and measure move at
// the labelled moment, and a control's do not.
func TestLabelsMatchTheSamples(t *testing.T) {
	for _, shape := range Shapes() {
		for seed := uint64(1); seed <= 5; seed++ {
			run := generate(t, shape, seed)
			truth := run.Truth
			if truth.Control() != (shape == ShapeHealthy || shape == ShapeLoadStep) || truth.Control() != (truth.Class == ClassHealthy) || truth.Origin != OriginSynthetic {
				t.Fatalf("%s: %+v", shape, truth)
			}
			if truth.Control() && (len(truth.ExpectedSignatures) > 0 || len(truth.Targets) > 0) || !truth.Control() && len(truth.Targets) == 0 {
				t.Fatalf("%s: %+v", shape, truth)
			}
			if truth.NeedsBaselineRun {
				continue // nothing in the run to compare with
			}
			end := func(start time.Time) time.Time {
				if len(truth.Fault.Bursts) > 0 {
					return truth.Fault.Bursts[0].End
				}
				return run.End
			}
			for _, want := range truth.ExpectedSignatures {
				before := metricMean(run, want.TargetEntity, want.Metric, run.Start, want.FaultStart.Add(-Interval))
				after := metricMean(run, want.TargetEntity, want.Metric, want.FaultStart, end(want.FaultStart))
				if after < 1.25*before {
					t.Fatalf("%s/%d: %s %s went from %.1f to %.1f", shape, seed, want.TargetEntity, want.Metric, before, after)
				}
			}
			for _, target := range truth.Targets {
				beforeMs, beforeErrors := requestMean(run, target.Transaction, run.Start, target.Start)
				afterMs, afterErrors := requestMean(run, target.Transaction, target.Start, end(target.Start))
				if target.Measure == MeasureLatency && afterMs < 1.4*beforeMs || target.Measure == MeasureErrors && (beforeErrors > 0 || afterErrors < burstErrors/2) {
					t.Fatalf("%s/%d: %+v: %.0f to %.0f ms, errors %.2f to %.2f", shape, seed, target, beforeMs, afterMs, beforeErrors, afterErrors)
				}
			}
		}
	}
}

func TestSaturatedAndHealthyRunsDifferThroughout(t *testing.T) {
	saturated, healthy := generate(t, ShapeSaturatedFromStart, 1), generate(t, ShapeHealthy, 1)
	middle := saturated.Start.Add(DefaultDuration / 2)
	for _, half := range []Window{{saturated.Start, middle}, {middle, saturated.End}} {
		slow, _ := requestMean(saturated, Catalog.Transaction, half.Start, half.End)
		normal, _ := requestMean(healthy, Catalog.Transaction, half.Start, half.End)
		if slow < 2.5*normal || metricMean(saturated, Catalog.EntityID, MetricCPU, half.Start, half.End) < 2*metricMean(healthy, Catalog.EntityID, MetricCPU, half.Start, half.End) {
			t.Fatalf("%v: %.0f ms against %.0f ms", half, slow, normal)
		}
	}
}

func TestGeneratorCPUSaturatesOnlyInItsShape(t *testing.T) {
	for _, shape := range Shapes() {
		run := generate(t, shape, 1)
		highest := 0.0
		for _, sample := range run.Resources {
			highest = math.Max(highest, sample.CPUPct)
		}
		if (highest > 85) != (shape == ShapeGeneratorSaturated) {
			t.Fatalf("%s: generator CPU reached %.0f%%", shape, highest)
		}
	}
}

func TestLoadStepDoublesTheLoad(t *testing.T) {
	run := generate(t, ShapeLoadStep, 1)
	half := len(run.Intervals) / 2
	for i, interval := range run.Intervals {
		if want := map[bool]int{false: VUsers, true: 2 * VUsers}[i >= half]; interval.VUsers != want {
			t.Fatalf("interval %d: %d VUsers", i, interval.VUsers)
		}
	}
	middle := run.Start.Add(DefaultDuration / 2)
	before, after := 0, 0
	for _, request := range run.Requests {
		if request.At.Before(middle) {
			before++
			if request.VUser > VUsers {
				t.Fatalf("VUser %d ran before the step", request.VUser)
			}
		} else {
			after++
		}
	}
	if ratio := float64(after) / float64(before); ratio < 1.8 || ratio > 2.1 {
		t.Fatalf("request rate grew %.2f times", ratio)
	}
}

// The correlation reaches the series the engine judges: the p95 of an
// interval's requests, not only the hidden level they share.
func TestIntervalLatencyIsAutocorrelated(t *testing.T) {
	const seeds = 40
	total := 0.0
	for seed := uint64(1); seed <= seeds; seed++ {
		run, err := Generate(Config{Shape: ShapeHealthy, Seed: seed})
		if err != nil {
			t.Fatal(err)
		}
		buckets := make([][]float64, len(run.Intervals))
		for _, r := range run.Requests {
			if r.Service.Transaction == Catalog.Transaction {
				i := r.At.Sub(run.Start) / Interval
				buckets[i] = append(buckets[i], r.DurationMs)
			}
		}
		p95 := make([]float64, len(buckets))
		mean := 0.0
		for i, values := range buckets {
			sort.Float64s(values)
			p95[i] = values[len(values)*95/100]
			mean += p95[i] / float64(len(buckets))
		}
		variance, lagged := 0.0, 0.0
		for i, v := range p95 {
			variance += (v - mean) * (v - mean)
			if i > 0 {
				lagged += (v - mean) * (p95[i-1] - mean)
			}
		}
		total += lagged / variance
	}
	if got := total / seeds; got < 0.15 || got > 0.35 {
		t.Fatalf("the interval p95 has lag-one correlation %.2f", got)
	}
}
