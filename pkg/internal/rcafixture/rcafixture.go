// Package rcafixture generates synthetic load-test runs with a known fault,
// for testing the root-cause engine without a live run. A shape, a seed and
// a duration give the run's request, load-generator and provider samples and
// the label that says what the right answer is. The package is pure: it does
// no I/O, reads no clock, and equal configurations give equal runs (to the
// last bit only on one architecture, as floating-point rounding differs).
//
// The simulated system is a small shop. Each closed-model VUser loops over
// two business transactions, browse (GET /catalog, served by the catalog
// service) and checkout (POST /orders, served by the orders service), and
// thinks between iterations, so a slower service also lowers throughput. A
// provider samples each service's CPU, memory and connection pool.
package rcafixture

import (
	"fmt"
	"hash/fnv"
	"math"
	"math/rand/v2"
	"sort"
	"time"
)

// Shape is a kind of synthetic run.
type Shape string

// The generated shapes.
const (
	// ShapeStep: a service's CPU steps up and its latency follows.
	ShapeStep Shape = "step"
	// ShapeDrift: a service's memory and latency creep up to the end.
	ShapeDrift Shape = "drift"
	// ShapeSaturatedFromStart: a service's CPU is saturated and its latency
	// high for the whole run, so the run holds no healthy interval.
	ShapeSaturatedFromStart Shape = "saturated_from_start"
	// ShapeLoadStep: the VUser count doubles and latency and CPU grow
	// modestly with it. It is a control: load changed, nothing broke.
	ShapeLoadStep Shape = "load_step"
	// ShapeIntermittent: a service's pool fills in recurring bursts, during
	// which most of its requests fail fast with 503.
	ShapeIntermittent Shape = "intermittent"
	// ShapeMultiFault: one service's CPU steps up, and later the other's
	// pool fills. The faults are independent.
	ShapeMultiFault Shape = "multi_fault"
	// ShapeHealthy: nothing changes. It is a control.
	ShapeHealthy Shape = "healthy"
	// ShapeGeneratorSaturated: the load generator's CPU saturates, which
	// slows every request as measured while both services stay healthy.
	ShapeGeneratorSaturated Shape = "generator_saturated"
)

// Shapes lists every shape.
func Shapes() []Shape {
	return []Shape{ShapeStep, ShapeDrift, ShapeSaturatedFromStart, ShapeLoadStep, ShapeIntermittent, ShapeMultiFault, ShapeHealthy, ShapeGeneratorSaturated}
}

// Run parameters.
const (
	// Interval is the archived interval, and the providers' resolution unless
	// Config.ProviderInterval says another.
	Interval = 10 * time.Second
	// DefaultDuration is the duration a zero Config.Duration gives.
	DefaultDuration = 10 * time.Minute
	// MinDuration leaves every fault a baseline before it and time after it,
	// and each half of a load step a settled level.
	MinDuration = 8 * time.Minute
	// VUsers is the offered load; a load step doubles it.
	VUsers = 10
	// SymptomLag is how long after its cause a service's requests change, in
	// the shapes whose cause leads.
	SymptomLag = 45 * time.Second
	// Autocorrelation is the lag-one correlation of the noise each signal's
	// interval level carries: a starting value, as real interval series carry
	// some. An interval's p95 also has the sampling noise of its own
	// requests, which intervalSigma outweighs, so it keeps most of the
	// correlation. Throughput has no noise of its own: it follows from the
	// VUsers' loops, whose think times make it alternate instead.
	Autocorrelation = 0.3
	// Bursts of the intermittent shape last BurstLength and start
	// BurstPeriod apart.
	BurstLength = 40 * time.Second
	BurstPeriod = 100 * time.Second
)

// Noise and system parameters.
const (
	requestSigma  = 0.10 // log-normal spread of one request's latency
	intervalSigma = 0.08 // log-normal spread of a service's latency level
	metricSigma   = 0.04 // log-normal spread of a sampled metric
	thinkMs       = 3000
	setupShare    = 0.10 // share of requests that open a connection
	burstErrors   = 0.60 // share of a burst's requests that fail
)

// Start is when every generated run starts.
var Start = time.Date(2026, 10, 5, 13, 0, 0, 0, time.UTC)

// Service is one simulated service and how its telemetry names it.
type Service struct {
	Transaction string
	Action      string
	Target      string
	EntityID    string
	latencyMs   float64
	cpu         float64
	memory      float64
	pool        float64
}

// The simulated services.
var (
	Catalog = Service{Transaction: "browse", Action: "GET /catalog", Target: "catalog.shop.local", EntityID: "SERVICE-CATALOG", latencyMs: 80, cpu: 35, memory: 50, pool: 30}
	Orders  = Service{Transaction: "checkout", Action: "POST /orders", Target: "orders.shop.local", EntityID: "SERVICE-ORDERS", latencyMs: 120, cpu: 30, memory: 45, pool: 25}
)

// Services lists the simulated services in the order an iteration calls them.
func Services() []Service { return []Service{Catalog, Orders} }

// Provider metric names, in percent.
const (
	MetricCPU    = "builtin:service.cpu.time"
	MetricMemory = "builtin:service.memory.usage"
	MetricPool   = "builtin:service.connection.pool.usage"
)

// Signatures the labels expect, as the engine names them.
const (
	SignatureResourcePressure = "resource_pressure"
	SignaturePoolExhaustion   = "pool_exhaustion"
)

// Config selects a run.
type Config struct {
	Shape Shape
	Seed  uint64
	// Duration is a whole number of intervals, at least MinDuration; zero is
	// DefaultDuration.
	Duration time.Duration
	// ProviderInterval is how much time each provider sample averages, a whole
	// number of intervals; zero is Interval. The run is otherwise the same.
	ProviderInterval time.Duration
}

// Request is one completed request.
type Request struct {
	At        time.Time
	VUser     int
	Iteration int64
	Service   Service
	// Milliseconds: DNS and Connect are zero on a reused connection, and are
	// part of TTFB, which is part of Duration.
	DurationMs, TTFBMs, DNSMs, ConnectMs float64
	// Status is 200 or, for a failed request, 503.
	Status int
}

// IntervalLoad is one interval's offered load. End carries timestamp jitter;
// the interval's measured length is Interval.
type IntervalLoad struct {
	End    time.Time
	VUsers int
}

// ResourceSample is one sample of the load generator.
type ResourceSample struct {
	At     time.Time
	CPUPct float64
}

// ProviderSample is one sample of a service's metric, in percent.
type ProviderSample struct {
	At       time.Time
	Metric   string
	EntityID string
	Value    float64
}

// Run is a generated run and its label.
type Run struct {
	Config    Config
	Start     time.Time
	End       time.Time
	Intervals []IntervalLoad
	Requests  []Request
	Resources []ResourceSample
	Provider  []ProviderSample
	Truth     Truth
}

// effects is what a shape does to the system at a moment: factors on a
// service's latency and metrics, the share of its requests that fail, and
// the generator's CPU.
type effects struct {
	latency, cpu, memory, pool, errors func(Service, time.Duration) float64
	generatorCPU                       func(time.Duration) float64
	vusers                             func(time.Duration) int
}

// Generate builds the run a configuration names.
func Generate(config Config) (Run, error) {
	if config.Duration == 0 {
		config.Duration = DefaultDuration
	}
	if config.Duration < MinDuration || config.Duration%Interval != 0 {
		return Run{}, fmt.Errorf("duration %s must be a whole number of %s intervals and at least %s", config.Duration, Interval, MinDuration)
	}
	if config.ProviderInterval == 0 {
		config.ProviderInterval = Interval
	}
	if config.ProviderInterval < Interval || config.ProviderInterval%Interval != 0 || config.Duration%config.ProviderInterval != 0 {
		return Run{}, fmt.Errorf("provider interval %s must be a whole number of %s intervals and divide the duration", config.ProviderInterval, Interval)
	}
	run := Run{Config: config, Start: Start, End: Start.Add(config.Duration)}
	fx, truth, err := shapeEffects(config)
	if err != nil {
		return Run{}, err
	}
	run.Truth = truth
	n := int(config.Duration / Interval)
	jitter := config.stream("jitter")
	for i := 1; i <= n; i++ {
		end := time.Duration(i) * Interval
		run.Intervals = append(run.Intervals, IntervalLoad{End: jittered(Start.Add(end), jitter), VUsers: fx.vusers(end - 1)})
	}
	run.Requests = config.requests(fx, n)
	generatorNoise := config.noise("generator/cpu", metricSigma)
	for i := 1; i <= n; i++ {
		end := time.Duration(i) * Interval
		run.Resources = append(run.Resources, ResourceSample{At: jittered(Start.Add(end), jitter), CPUPct: percent(fx.generatorCPU(end-1) * generatorNoise())})
	}
	for _, service := range Services() {
		for _, metric := range []struct {
			name   string
			level  float64
			factor func(Service, time.Duration) float64
		}{{MetricCPU, service.cpu, fx.cpu}, {MetricMemory, service.memory, fx.memory}, {MetricPool, service.pool, fx.pool}} {
			noise := config.noise(service.EntityID+"/"+metric.name, metricSigma)
			for i := 0; i < n; i++ {
				at := time.Duration(i) * Interval
				// The value averages the bucket that starts here.
				run.Provider = append(run.Provider, ProviderSample{
					At: jittered(Start.Add(at), jitter), Metric: metric.name, EntityID: service.EntityID,
					Value: percent(metric.level * bucketMean(at, func(t time.Duration) float64 { return metric.factor(service, t) }) * noise()),
				})
			}
		}
	}
	run.Provider = averaged(run.Provider, int(config.ProviderInterval/Interval))
	return run, nil
}

// averaged makes one sample of each n, at the time of the first.
func averaged(samples []ProviderSample, n int) []ProviderSample {
	out := make([]ProviderSample, 0, len(samples)/n)
	for i := 0; i < len(samples); i += n {
		sample, sum := samples[i], 0.0
		for _, s := range samples[i : i+n] {
			sum += s.Value
		}
		sample.Value = sum / float64(n)
		out = append(out, sample)
	}
	return out
}

// requests simulates the closed-model VUsers.
func (c Config) requests(fx effects, intervals int) []Request {
	level := map[string][]float64{}
	for _, service := range Services() {
		noise := c.noise(service.EntityID+"/latency", intervalSigma)
		for i := 0; i < intervals; i++ {
			level[service.EntityID] = append(level[service.EntityID], noise())
		}
	}
	var out []Request
	maximum := max(fx.vusers(0), fx.vusers(c.Duration-1))
	for vuser := 1; vuser <= maximum; vuser++ {
		random := c.stream(fmt.Sprintf("vuser/%d", vuser))
		// A VUser joins when the load first includes it, somewhere in its
		// first think time.
		at := time.Duration(random.Float64() * thinkMs * float64(time.Millisecond))
		for at < c.Duration && fx.vusers(at) < vuser {
			at += Interval
		}
		for iteration := int64(1); at < c.Duration; iteration++ {
			for _, service := range Services() {
				if at >= c.Duration {
					break
				}
				ms := service.latencyMs * fx.latency(service, at) * level[service.EntityID][at/Interval] * math.Exp(requestSigma*random.NormFloat64())
				request := Request{At: Start.Add(at), VUser: vuser, Iteration: iteration, Service: service, Status: 200}
				if random.Float64() < fx.errors(service, at) {
					// A refused request fails fast.
					ms *= 0.2
					request.Status = 503
				}
				if random.Float64() < setupShare {
					request.DNSMs = math.Exp(0.2 * random.NormFloat64())
					request.ConnectMs = 3 * math.Exp(0.2*random.NormFloat64())
				}
				request.TTFBMs = request.DNSMs + request.ConnectMs + 0.9*ms
				request.DurationMs = request.TTFBMs + 0.1*ms
				// A request that outlives the run is not archived.
				took := time.Duration(request.DurationMs * float64(time.Millisecond))
				if at+took < c.Duration {
					out = append(out, request)
				}
				at += took
			}
			at += time.Duration(thinkMs * math.Exp(0.2*random.NormFloat64()) * float64(time.Millisecond))
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].At.Before(out[j].At) })
	return out
}

// stream is the random stream of one signal of a shape. Each signal has its
// own, so adding one leaves the others as they were, and shapes that share a
// seed do not share their noise.
func (c Config) stream(signal string) *rand.Rand {
	hash := fnv.New64a()
	_, _ = hash.Write([]byte(string(c.Shape) + "/" + signal))
	return rand.New(rand.NewPCG(c.Seed, hash.Sum64()))
}

// noise returns a signal's log-normal interval noise: factors around one
// whose logarithm is a first-order autoregression with the given spread.
func (c Config) noise(signal string, sigma float64) func() float64 {
	random := c.stream(signal)
	state := random.NormFloat64()
	return func() float64 {
		value := math.Exp(sigma * state)
		state = Autocorrelation*state + math.Sqrt(1-Autocorrelation*Autocorrelation)*random.NormFloat64()
		return value
	}
}

// jittered moves a timestamp 1 to 2 ms, either way.
func jittered(at time.Time, random *rand.Rand) time.Time {
	offset := time.Millisecond + time.Duration(random.Int64N(int64(time.Millisecond)+1))
	if random.IntN(2) == 0 {
		offset = -offset
	}
	return at.Add(offset)
}

// bucketMean averages f over the interval that starts at at.
func bucketMean(at time.Duration, f func(time.Duration) float64) float64 {
	const parts = 10
	sum := 0.0
	for i := 0; i < parts; i++ {
		sum += f(at + Interval*time.Duration(2*i+1)/(2*parts))
	}
	return sum / parts
}

func percent(v float64) float64 { return math.Min(v, 100) }
