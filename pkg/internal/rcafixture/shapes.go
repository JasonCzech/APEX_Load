package rcafixture

import (
	"fmt"
	"time"
)

// Label roles and matching rules.
const (
	RoleRoot = "root"
	MatchAny = "any"
	MatchAll = "all"
	// ClassHealthy is the class of a control: a run with no injected fault.
	ClassHealthy = "healthy"
	// OriginSynthetic says a trial was generated, not run.
	OriginSynthetic = "synthetic"
)

// Measures a target's change shows on.
const (
	MeasureLatency = "p95_ms"
	MeasureErrors  = "error_rate"
)

// Truth is a run's label. Its fields follow the trial labels of the
// evaluation manifest's planned second version; what only a live trial has
// (evidence digest, lab) is left out.
type Truth struct {
	Class              string              `json:"class"`
	ExpectedSignatures []ExpectedSignature `json:"expected_signatures,omitempty"`
	// ExpectedMatch says whether any or all expected signatures must be
	// found; empty when none is expected.
	ExpectedMatch string `json:"expected_match,omitempty"`
	// ExpectedValidity is set when the right answer is about the load
	// generator rather than the system under test.
	ExpectedValidity string   `json:"expected_validity,omitempty"`
	Targets          []Target `json:"targets,omitempty"`
	Providers        []string `json:"providers"`
	Fault            *Fault   `json:"fault,omitempty"`
	Origin           string   `json:"origin"`
	// NeedsBaselineRun says the run itself holds no healthy interval, so the
	// fault shows only against another run.
	NeedsBaselineRun bool `json:"needs_baseline_run,omitempty"`
}

// Control reports whether no fault was injected.
func (t Truth) Control() bool { return t.Fault == nil }

// ExpectedSignature is one cause the engine should name.
type ExpectedSignature struct {
	Signature    string    `json:"signature"`
	TargetEntity string    `json:"target_entity"`
	FaultStart   time.Time `json:"fault_start"`
	Role         string    `json:"role"`
	// Metric is the provider metric that shows the cause.
	Metric string `json:"metric"`
}

// Target is a transaction measure the fault changes, and when it begins to.
type Target struct {
	Transaction string    `json:"transaction"`
	Measure     string    `json:"measure"`
	Start       time.Time `json:"start"`
}

// Fault is what was injected and when.
type Fault struct {
	Kind  Shape     `json:"kind"`
	Start time.Time `json:"start"`
	End   time.Time `json:"end"`
	// Bursts are when an intermittent fault was active.
	Bursts []Window `json:"bursts,omitempty"`
}

// Window is a span of time.
type Window struct {
	Start time.Time `json:"start"`
	End   time.Time `json:"end"`
}

// shapeEffects is what a shape does and the label that says so.
func shapeEffects(c Config) (effects, Truth, error) {
	constant := func(v float64) func(Service, time.Duration) float64 {
		return func(Service, time.Duration) float64 { return v }
	}
	fx := effects{
		latency: constant(1), cpu: constant(1), memory: constant(1), pool: constant(1), errors: constant(0),
		generatorCPU: func(time.Duration) float64 { return 35 },
		vusers:       func(time.Duration) int { return VUsers },
	}
	truth := Truth{Class: string(c.Shape), Providers: []string{"dynatrace"}, Origin: OriginSynthetic}
	// The fault starts near the middle, up to 30 s either way, so its place
	// in an interval varies with the seed.
	random := c.stream("fault")
	offset := time.Duration((random.Float64()*60 - 30) * float64(time.Second)).Round(time.Millisecond)
	middle := c.Duration/2 + offset
	// from is a service's factor from a moment on, one before it.
	from := func(target Service, start time.Duration, factor float64) func(Service, time.Duration) float64 {
		return func(s Service, at time.Duration) float64 {
			if s == target && at >= start {
				return factor
			}
			return 1
		}
	}
	fault := func(start time.Duration) {
		truth.Fault = &Fault{Kind: c.Shape, Start: Start.Add(start), End: Start.Add(c.Duration)}
		truth.ExpectedMatch = MatchAll
	}
	expect := func(signature string, service Service, metric string, start time.Duration) {
		truth.ExpectedSignatures = append(truth.ExpectedSignatures, ExpectedSignature{Signature: signature, TargetEntity: service.EntityID, FaultStart: Start.Add(start), Role: RoleRoot, Metric: metric})
	}
	target := func(service Service, measure string, start time.Duration) {
		truth.Targets = append(truth.Targets, Target{Transaction: service.Transaction, Measure: measure, Start: Start.Add(start)})
	}

	switch c.Shape {
	case ShapeHealthy:
		truth.Class = ClassHealthy
	case ShapeLoadStep:
		truth.Class = ClassHealthy
		// The step falls on an interval boundary, so no interval mixes loads.
		step := (c.Duration / 2).Truncate(Interval)
		fx.vusers = func(at time.Duration) int {
			if at >= step {
				return 2 * VUsers
			}
			return VUsers
		}
		loaded := func(factor float64) func(Service, time.Duration) float64 {
			return func(_ Service, at time.Duration) float64 {
				if at >= step {
					return factor
				}
				return 1
			}
		}
		fx.latency, fx.cpu, fx.pool = loaded(1.15), loaded(1.6), loaded(1.4)
	case ShapeStep:
		fault(middle)
		fx.cpu = from(Catalog, middle, 2.5)
		fx.latency = from(Catalog, middle+SymptomLag, 3)
		expect(SignatureResourcePressure, Catalog, MetricCPU, middle)
		target(Catalog, MeasureLatency, middle+SymptomLag)
	case ShapeDrift:
		// A ramp needs time to grow, so it starts a sixth of the run earlier.
		start := middle - c.Duration/6
		fault(start)
		ramp := func(peak float64) func(Service, time.Duration) float64 {
			return func(s Service, at time.Duration) float64 {
				if s != Catalog || at < start {
					return 1
				}
				return 1 + (peak-1)*float64(at-start)/float64(c.Duration-start)
			}
		}
		fx.memory, fx.latency = ramp(1.9), ramp(3)
		expect(SignatureResourcePressure, Catalog, MetricMemory, start)
		target(Catalog, MeasureLatency, start)
	case ShapeSaturatedFromStart:
		fault(0)
		fx.cpu, fx.latency = from(Catalog, 0, 2.6), from(Catalog, 0, 3)
		truth.NeedsBaselineRun = true
		expect(SignatureResourcePressure, Catalog, MetricCPU, 0)
		target(Catalog, MeasureLatency, 0)
	case ShapeIntermittent:
		start := middle - c.Duration/6
		fault(start)
		for at := start; at+BurstLength <= c.Duration; at += BurstPeriod {
			truth.Fault.Bursts = append(truth.Fault.Bursts, Window{Start: Start.Add(at), End: Start.Add(at + BurstLength)})
		}
		bursting := func(idle, active float64) func(Service, time.Duration) float64 {
			return func(s Service, at time.Duration) float64 {
				if s == Orders {
					for _, burst := range truth.Fault.Bursts {
						if t := Start.Add(at); !t.Before(burst.Start) && t.Before(burst.End) {
							return active
						}
					}
				}
				return idle
			}
		}
		fx.pool, fx.errors = bursting(1, 3.6), bursting(0, burstErrors)
		expect(SignaturePoolExhaustion, Orders, MetricPool, start)
		target(Orders, MeasureErrors, start)
	case ShapeMultiFault:
		// The second fault starts a quarter of the run after the first, so
		// each has intervals of its own.
		first, second := middle-c.Duration/8, middle+c.Duration/8
		fault(first)
		fx.cpu, fx.pool = from(Catalog, first, 2.5), from(Orders, second, 3.6)
		slowCatalog, slowOrders := from(Catalog, first+SymptomLag, 3), from(Orders, second+SymptomLag, 3)
		fx.latency = func(s Service, at time.Duration) float64 { return slowCatalog(s, at) * slowOrders(s, at) }
		expect(SignatureResourcePressure, Catalog, MetricCPU, first)
		expect(SignaturePoolExhaustion, Orders, MetricPool, second)
		target(Catalog, MeasureLatency, first+SymptomLag)
		target(Orders, MeasureLatency, second+SymptomLag)
	case ShapeGeneratorSaturated:
		fault(middle)
		truth.ExpectedMatch, truth.ExpectedValidity = "", "suspect"
		fx.generatorCPU = func(at time.Duration) float64 {
			if at >= middle {
				return 97
			}
			return 35
		}
		fx.latency = func(_ Service, at time.Duration) float64 {
			if at >= middle {
				return 2
			}
			return 1
		}
		target(Catalog, MeasureLatency, middle)
		target(Orders, MeasureLatency, middle)
	default:
		return effects{}, Truth{}, fmt.Errorf("unknown shape %q", c.Shape)
	}
	return fx, truth, nil
}
