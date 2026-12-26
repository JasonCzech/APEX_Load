package rca

import (
	"math/rand"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/rca/signatures"
)

// generatorRun is an hour of one-second windows in which the checkout slows
// at 20 minutes, on generators whose series are given as values per second.
type generatorRun struct {
	rng        *rand.Rand
	series     []Series
	validity   ValidityInput
	generators []string
	slowedAt   int
	errors     *ErrorEvidence
}

const generatorSeconds = 3600

func newGeneratorRun(seed int64, slowedAt int, generators ...string) *generatorRun {
	r := &generatorRun{rng: rand.New(rand.NewSource(seed)), generators: generators, slowedAt: slowedAt}
	r.validity = validityRun(0, generators...)
	r.validity.SteadyLevels = []TimeRange{{Start: detectStart, End: detectStart.Add(generatorSeconds * time.Second)}}
	r.validity.Intervals, r.validity.Samples = nil, nil
	zero := int64(0)
	for i := range generatorSeconds {
		r.validity.Intervals = append(r.validity.Intervals, ValidityInterval{Start: r.at(i), End: r.at(i + 1), Attempts: 100, DroppedResults: &zero, ShedArrivals: &zero, TPS: 100, AvgLatencyMs: 50})
		for _, g := range generators {
			r.validity.Samples = append(r.validity.Samples, GeneratorSample{Generator: g, At: r.at(i + 1), CPUPct: 30, Periods: 10})
		}
	}
	r.add("transaction/Checkout/p95_ms", SeriesLatency, "ms", func(i int) float64 {
		if i >= slowedAt {
			return 700
		}
		return 300
	}, 6)
	return r
}

func (r *generatorRun) at(i int) time.Time { return detectStart.Add(time.Duration(i) * time.Second) }

func (r *generatorRun) add(id, kind, unit string, value func(int) float64, noise float64) *Series {
	s := Series{ID: id, Kind: kind, Unit: unit, Observation: ObservationInterval, Bucket: time.Second}
	for i := range generatorSeconds {
		s.Points = append(s.Points, SeriesPoint{At: r.at(i), Value: max(value(i)+r.rng.NormFloat64()*noise, 0), Valid: true})
	}
	r.series = append(r.series, s)
	return &r.series[len(r.series)-1]
}

// use adds one generator's use of a resource, to validity's samples too.
func (r *generatorRun) use(generator, metric string, value func(int) float64, set func(*GeneratorSample, float64)) {
	s := r.add("generator/"+generator+"/"+metric, SeriesGenerator, "%", value, 2)
	s.Measures, s.Role, s.Nodes = signatures.KindGeneratorPressure, RoleCause, []string{GeneratorNodeID(generator)}
	at := 0
	for i := range r.validity.Samples {
		if sample := &r.validity.Samples[i]; sample.Generator == generator {
			set(sample, s.Points[at].Value)
			at++
		}
	}
}

func (r *generatorRun) cpu(at func(int) float64) {
	s := r.add(cpuSeries, SeriesProvider, "%", at, 2)
	s.Measures, s.Nodes = signatures.KindCPU, []string{EntityNodeID("dynatrace", "SERVICE-1")}
}

func (r *generatorRun) analyze() Assessment { return Analyze(r.input(), nil) }

func (r *generatorRun) input() AnalysisInput {
	return AnalysisInput{Validity: r.validity, Errors: r.errors, Detection: DetectionInput{Series: r.series, Levels: []LoadLevel{{Start: detectStart, End: r.at(generatorSeconds), VUsers: 5}}},
		Graph: GraphInput{Calls: []GraphCall{{Transaction: "Checkout", Action: "GET /cart", DependencyType: "http", Target: "api.shop.local"}}, Generators: r.generators,
			Entities: []GraphEntity{{Provider: "dynatrace", ID: "SERVICE-1", Name: "api.shop.local", Type: "SERVICE"}},
			Mappings: []GraphMapping{{ID: "m", Revision: 1, Dependency: "http:api.shop.local", Provider: "dynatrace", EntityID: "SERVICE-1", Decision: MappingApproved}}}}
}

func step(from, to float64, at int) func(int) float64 {
	return func(i int) float64 {
		if i >= at {
			return to
		}
		return from
	}
}

func setPorts(s *GeneratorSample, v float64) { s.PortPct = v }
func setCPU(s *GeneratorSample, v float64)   { s.CPUPct = v }

// Ports run out a minute before the checkout slows: the generator leads, also
// ahead of a system cause that would otherwise be as certain.
func TestPortExhaustionRanksTheLoadGeneratorFirst(t *testing.T) {
	r := newGeneratorRun(1, 1200, "gen-1")
	r.use("gen-1", "ephemeral_port_pct", step(40, 95, 1140), setPorts)
	r.cpu(step(30, 90, 1130))
	a := r.analyze()
	h := hypothesisFor(a.Hypotheses, "load_generator")
	if a.Validity.Verdict != ValiditySuspect || !slices.Contains(a.Validity.Reasons, RuleGeneratorPorts) || h == nil || h.Rank != 1 || h.Confidence != ConfidenceHigh || h.ConfidenceCap != nil ||
		!slices.Equal(h.Path, []string{TransactionNodeID("Checkout"), GeneratorsNodeID, GeneratorNodeID("gen-1")}) {
		t.Fatalf("%s %+v\n%+v", a.Validity.Verdict, a.Validity.Reasons, a.Hypotheses)
	}
	pressure := hypothesisFor(a.Hypotheses, "resource_pressure")
	if pressure == nil || pressure.Confidence != ConfidenceMedium || pressure.ConfidenceCap == nil || pressure.ConfidenceCap.Window == nil || !strings.Contains(pressure.ConfidenceCap.Reason, RuleGeneratorPorts) || !hasLimitation(a.Limitations, LimitationValidityCapsConfidence) {
		t.Fatalf("%+v", pressure)
	}

	// Of several generators, which one the symptom came through is not known.
	r = newGeneratorRun(2, 1200, "gen-1", "gen-2")
	r.use("gen-1", "ephemeral_port_pct", step(40, 95, 1140), setPorts)
	r.use("gen-2", "ephemeral_port_pct", step(40, 40, 0), setPorts)
	r.cpu(step(30, 90, 1130))
	a = r.analyze()
	if h := hypothesisFor(a.Hypotheses, "load_generator"); h == nil || h.Rank != 1 || h.Confidence != ConfidenceMedium {
		t.Fatalf("%+v", a.Hypotheses)
	}
}

// A CPU spike in minute 2 says nothing of a symptom in minute 20, though the
// published windows may be cut before it; missing evidence holds throughout.
func TestValidityCapsOnlyWhereItOverlaps(t *testing.T) {
	early := func(i int) float64 {
		if i >= 120 && i < 180 {
			return 95
		}
		return 30
	}
	r := newGeneratorRun(3, 1200, "gen-1")
	r.use("gen-1", "cpu_pct", early, setCPU)
	r.cpu(step(30, 90, 1130))
	a := r.analyze()
	h := hypothesisFor(a.Hypotheses, "resource_pressure")
	if a.Validity.Verdict != ValiditySuspect || h == nil || h.Rank != 1 || h.Confidence != ConfidenceHigh || h.ConfidenceCap != nil || hypothesisFor(a.Hypotheses, "load_generator") != nil || hasLimitation(a.Limitations, LimitationValidityCapsConfidence) {
		t.Fatalf("%s %+v", a.Validity.Verdict, a.Hypotheses)
	}
	r.validity.EvidenceGaps = []string{"generator_archive_missing"}
	h = hypothesisFor(r.analyze().Hypotheses, "resource_pressure")
	if h == nil || h.Confidence != ConfidenceMedium || h.ConfidenceCap == nil || h.ConfidenceCap.Window != nil {
		t.Fatalf("%+v", h)
	}

	// Suspect from minute 5 to 15 and again at the symptom: more windows than
	// are published lie before it.
	r = newGeneratorRun(4, 1200, "gen-1")
	r.use("gen-1", "cpu_pct", func(i int) float64 {
		if i >= 300 && i < 900 || i >= 1190 {
			return 97
		}
		return 30
	}, setCPU)
	r.cpu(step(30, 90, 1130))
	a = r.analyze()
	h = hypothesisFor(a.Hypotheses, "resource_pressure")
	if len(a.Validity.Windows) != MaxValidityWindows || h == nil || h.ConfidenceCap == nil || h.ConfidenceCap.Window == nil || h.ConfidenceCap.Window.Start.Before(r.at(1100)) {
		t.Fatalf("%d windows %+v", len(a.Validity.Windows), h)
	}
}

// Generators that work harder without coming near a limit, later than the
// symptom or not at all explain nothing.
func TestHealthyLoadGeneratorsAreNoCause(t *testing.T) {
	for name, use := range map[string]func(int) float64{"well below a limit": step(20, 45, 1140), "after the symptom": step(20, 95, 1300), "steady": step(35, 35, 0), "over before the symptom": func(i int) float64 {
		if i >= 1000 && i < 1060 {
			return 95
		}
		return 30
	}} {
		r := newGeneratorRun(5, 1200, "gen-1")
		r.use("gen-1", "cpu_pct", use, setCPU)
		a := r.analyze()
		if len(a.Hypotheses) != 0 || a.Outcome != OutcomeInsufficientEvidence {
			t.Errorf("%s: %s %+v", name, a.Outcome, a.Hypotheses)
		}
	}
	// A run that stayed well has nothing to explain, whatever its generators did.
	r := newGeneratorRun(6, generatorSeconds, "gen-1")
	r.use("gen-1", "cpu_pct", step(30, 95, 1140), setCPU)
	if a := r.analyze(); len(a.Hypotheses) != 0 || a.Outcome != OutcomeNoSupportedHypothesis {
		t.Errorf("%s %+v %+v", a.Outcome, a.Hypotheses, a.Anomalies)
	}
}

// A slowdown validity saw while the generators were healthy speaks for the
// system.
func TestHealthyGeneratorsDuringASlowdownWeakenTheirHypothesis(t *testing.T) {
	r := newGeneratorRun(7, 1200, "gen-1")
	r.use("gen-1", "cpu_pct", step(30, 76, 1140), setCPU)
	for i := range r.validity.Intervals {
		if i >= 1200 {
			r.validity.Intervals[i].TPS, r.validity.Intervals[i].AvgLatencyMs = 50, 100
		}
	}
	a := r.analyze()
	h := hypothesisFor(a.Hypotheses, "load_generator")
	if a.Validity.Verdict != ValidityValid || len(a.Validity.Anomalies) == 0 || h == nil || h.Confidence != ConfidenceMedium || !strings.Contains(strings.Join(h.ConfidenceReasons, " "), "loss of throughput while responses slowed") {
		t.Fatalf("%s %+v %+v", a.Validity.Verdict, a.Validity.Anomalies, a.Hypotheses)
	}
}

func TestGeneratorValidityRules(t *testing.T) {
	for rule, set := range map[string]func(*GeneratorSample){
		RuleGeneratorMemory: func(s *GeneratorSample) { s.MemoryPct = 90 },
		RuleGeneratorPorts:  func(s *GeneratorSample) { s.PortPct = 80 },
		RuleGeneratorGC:     func(s *GeneratorSample) { s.GCPausePct = 10 },
	} {
		input := validityRun(20)
		for i := 5; i < 7; i++ {
			set(sampleAt(&input, i, "g1"))
		}
		if v := AssessValidity(input, DefaultValidityRules); v.Verdict != ValidityValid {
			t.Errorf("%s for two samples: %+v", rule, v.Reasons)
		}
		set(sampleAt(&input, 7, "g1"))
		if v := AssessValidity(input, DefaultValidityRules); v.Verdict != ValiditySuspect || !slices.Equal(v.Reasons, []string{rule}) {
			t.Errorf("%s: %s %+v", rule, v.Verdict, v.Reasons)
		}
	}
}

func ramp(from, to float64, start, end int) func(int) float64 {
	return func(i int) float64 {
		return from + (to-from)*min(max(float64(i-start)/float64(end-start), 0), 1)
	}
}

// The use at the symptom's onset is what counts, not what it came to later or
// was for most of the time.
func TestGeneratorUseIsReadAtTheSymptomsOnset(t *testing.T) {
	for name, c := range map[string]struct {
		use        func(int) float64
		confidence string
	}{
		"high only later": {func(i int) float64 {
			switch {
			case i >= 1500:
				return 78
			case i >= 1140:
				return 45
			}
			return 30
		}, ""},
		"short saturation in a long mild rise": {func(i int) float64 {
			switch {
			case i >= 1195 && i < 1380:
				return 97
			case i >= 600:
				return 45
			}
			return 30
		}, ConfidenceHigh},
		"ramp over fifteen minutes": {ramp(30, 96, 300, 1200), ConfidenceHigh},
		"ramp over six minutes":     {ramp(30, 96, 840, 1200), ConfidenceHigh},
		"at its limit long before":  {step(30, 95, 600), ConfidenceLow},
		"busy long before":          {step(30, 74, 600), ""},
		"a small rise when busy":    {step(66, 71, 1140), ""},
		"a small rise to its limit": {step(83, 88, 1140), ConfidenceLow},
		"busy but within its limit": {step(30, 76, 1140), ConfidenceMedium},
	} {
		for seed := range int64(3) {
			r := newGeneratorRun(20+seed, 1200, "gen-1")
			r.use("gen-1", "cpu_pct", c.use, setCPU)
			a := r.analyze()
			h := hypothesisFor(a.Hypotheses, "load_generator")
			if c.confidence == "" && h != nil || c.confidence != "" && (h == nil || h.Confidence != c.confidence) {
				t.Errorf("%s, seed %d: %+v\n%+v", name, seed, h, a.Anomalies)
			}
		}
	}
}

// Requests the generators refused explain failures as far as they are the
// symptom's own, however few they are of the run's, and a slowdown never with
// certainty.
func TestRefusedRequestsAreSizedAgainstTheSymptom(t *testing.T) {
	const refused, other, server = signatures.ErrorsResourceLimit, signatures.ErrorsOther, signatures.ErrorsHTTP5xx
	for name, c := range map[string]struct {
		refused, failures float64
		// kinds are the percent of the checkouts that fail with each.
		kinds      map[string]int
		confidence string
	}{
		"a few, and a slowdown":                    {2, 0, nil, ConfidenceLow},
		"many, and a slowdown":                     {20, 0, nil, ConfidenceMedium},
		"all the failures":                         {10, 10, map[string]int{refused: 10}, ConfidenceHigh},
		"one request of many fails its checkout":   {2, 40, map[string]int{refused: 40}, ConfidenceHigh},
		"only the quiet checkout is refused":       {1.2, 60, map[string]int{refused: 58, server: 2}, ConfidenceHigh},
		"a tenth of the failures":                  {4, 40, map[string]int{refused: 4, server: 36}, ConfidenceLow},
		"three in ten of the failures":             {12, 40, map[string]int{refused: 12, server: 28}, ConfidenceHigh},
		"a fifth of the failures":                  {8, 40, map[string]int{refused: 8, server: 32}, ConfidenceLow},
		"none of the failures, but many elsewhere": {30, 40, map[string]int{server: 40}, ""},
		"hardly any of the failures":               {1, 60, map[string]int{refused: 1, server: 59}, ""},
		"checkouts that only say they failed":      {10, 40, map[string]int{other: 40}, ConfidenceMedium},
		"few, and checkouts that only say so":      {1, 60, map[string]int{other: 60}, ConfidenceLow},
		"failures not told apart":                  {10, 10, nil, ConfidenceMedium},
	} {
		r := newGeneratorRun(31, 1200, "gen-1")
		if c.failures > 0 {
			r.series = nil
			r.add("transaction/Checkout/error_rate", SeriesErrorRate, "%", step(0, c.failures, 1200), .3)
		}
		if c.kinds != nil {
			r.errors = &ErrorEvidence{Series: []ErrorSeries{{ID: "transaction/Checkout"}}}
			for i := range generatorSeconds {
				r.errors.Windows = append(r.errors.Windows, StepWindow{Start: r.at(i), End: r.at(i + 1)})
				cell := ErrorCell{Window: i, Count: 100}
				if i >= 1200 {
					for class, n := range c.kinds {
						cell.Errors = append(cell.Errors, ErrorCount{Class: class, Count: n})
					}
				}
				r.errors.Series[0].Cells = append(r.errors.Series[0].Cells, cell)
			}
		}
		s := r.add("generator/"+AllGenerators+"/"+SeriesGeneratorRefusals, SeriesGenerator, "%", step(0, c.refused, 1190), .05)
		s.Measures, s.Role, s.Nodes = signatures.KindGeneratorPressure, RoleCause, []string{GeneratorsNodeID}
		a := r.analyze()
		h := hypothesisFor(a.Hypotheses, "load_generator")
		if c.confidence == "" && h != nil || c.confidence != "" && (h == nil || h.Confidence != c.confidence) {
			t.Errorf("%s: %+v\n%+v", name, h, a.Anomalies)
		}
	}
}

// What a failing checkout began with is what counts, not what it failed with
// later in the same anomaly.
func TestRefusedRequestsAreSizedAtTheSymptomsOnset(t *testing.T) {
	const refused, server = signatures.ErrorsResourceLimit, signatures.ErrorsHTTP5xx
	for name, c := range map[string]struct {
		// share is the percent of the run's requests refused, and first and
		// later what percent of the checkouts fail with before and after later.
		share        func(int) float64
		first, later map[string]int
		confidence   string
	}{
		"saturated long after": {func(i int) float64 {
			return step(0, 1, 1190)(i) + step(0, 59, 2000)(i)
		}, map[string]int{server: 10}, map[string]int{server: 10, refused: 60}, ""},
		"an outage long after": {step(0, 3, 1190), map[string]int{refused: 3}, map[string]int{refused: 1, server: 70}, ConfidenceHigh},
	} {
		r := newGeneratorRun(33, 1200, "gen-1")
		r.series = nil
		kinds := func(i int) map[string]int {
			switch {
			case i < 1200:
				return nil
			case i < 2000:
				return c.first
			}
			return c.later
		}
		r.add("transaction/Checkout/error_rate", SeriesErrorRate, "%", func(i int) float64 {
			total := 0
			for _, n := range kinds(i) {
				total += n
			}
			return float64(total)
		}, .3)
		r.errors = &ErrorEvidence{Series: []ErrorSeries{{ID: "transaction/Checkout"}}}
		for i := range generatorSeconds {
			r.errors.Windows = append(r.errors.Windows, StepWindow{Start: r.at(i), End: r.at(i + 1)})
			cell := ErrorCell{Window: i, Count: 100}
			for class, n := range kinds(i) {
				cell.Errors = append(cell.Errors, ErrorCount{Class: class, Count: n})
			}
			r.errors.Series[0].Cells = append(r.errors.Series[0].Cells, cell)
		}
		s := r.add("generator/"+AllGenerators+"/"+SeriesGeneratorRefusals, SeriesGenerator, "%", c.share, .05)
		s.Measures, s.Role, s.Nodes = signatures.KindGeneratorPressure, RoleCause, []string{GeneratorsNodeID}
		a := r.analyze()
		h := hypothesisFor(a.Hypotheses, "load_generator")
		if c.confidence == "" && h != nil || c.confidence != "" && (h == nil || h.Confidence != c.confidence) {
			t.Errorf("%s: %+v\n%+v", name, h, a.Anomalies)
		}
	}
}

// Two blips far apart are not one long stretch of trouble.
func TestSeparateTimesOfDoubtAreSaidToBe(t *testing.T) {
	at := func(minute int) time.Time { return detectStart.Add(time.Duration(minute) * time.Minute) }
	busy := []ValidityFinding{{Rule: RuleGeneratorCPU}}
	symptom := Anomaly{Onset: at(0), End: at(60)}
	apart, joined := &Validity{assessed: true}, &Validity{assessed: true}
	apart.doubt(at(5), at(6), ValiditySuspect, busy)
	apart.doubt(at(50), at(51), ValiditySuspect, busy)
	joined.doubt(at(5), at(6), ValiditySuspect, busy)
	joined.doubt(at(6), at(7), ValidityInvalid, busy)
	for v, several := range map[*Validity]bool{apart: true, joined: false} {
		ceiling, reason, _ := v.doubtDuring(symptom, "resource_pressure")
		if ceiling == ConfidenceHigh || reason.Window == nil || strings.Contains(reason.Reason, "at 2 separate times from ") != several {
			t.Errorf("%s %+v", ceiling, reason)
		}
	}
}

// timesOfDoubt judges intervals one after another, each with its gap before it,
// its length and the generator processes killed in it.
func timesOfDoubt(intervals ...[3]int) []validityDoubt {
	input := ValidityInput{ArrivalModel: ArrivalClosed}
	at := detectStart
	for _, i := range intervals {
		start := at.Add(time.Duration(i[0]) * time.Millisecond)
		at = start.Add(time.Duration(i[1]) * time.Millisecond)
		input.Intervals = append(input.Intervals, ValidityInterval{Start: start, End: at})
		input.Samples = append(input.Samples, GeneratorSample{At: at, OOMKills: uint64(i[2])})
	}
	out := AssessValidity(input, DefaultValidityRules)
	return out.doubts
}

// A run's last interval may be short, which makes the gap before it no longer.
func TestAShortLastIntervalIsNoOtherTimeOfDoubt(t *testing.T) {
	for gap, times := range map[int]int{3: 1, 1000: 2} {
		// The whole time of doubt is no measure: a tenth of it is long.
		intervals := slices.Repeat([][3]int{{0, 5000, 1}}, 20)
		doubts := timesOfDoubt(append(intervals, [3]int{gap, 17, 1})...)
		if len(doubts) != times || !doubts[times-1].End.Equal(detectStart.Add(time.Duration(100017+gap)*time.Millisecond)) {
			t.Errorf("%d ms: %+v", gap, doubts)
		}
	}
}

// An interval in which the run was trustworthy parts the times around it,
// however short it is beside them.
func TestAShortHealthyIntervalPartsTheTimesOfDoubt(t *testing.T) {
	doubts := timesOfDoubt([3]int{0, 60000, 1}, [3]int{3, 5000, 0}, [3]int{3, 5000, 1})
	if len(doubts) != 2 || !doubts[0].End.Equal(detectStart.Add(time.Minute)) || doubts[1].Start.Before(detectStart.Add(65*time.Second)) {
		t.Fatalf("%+v", doubts)
	}
}

// Archived intervals start a little after the one before them ended, which is no
// time the run was trustworthy.
func TestIntervalsThatNearlyMeetAreOneTimeOfDoubt(t *testing.T) {
	const length = 5 * time.Second
	busy := []ValidityFinding{{Rule: RuleGeneratorCPU}}
	symptom := Anomaly{Onset: detectStart, End: detectStart.Add(time.Hour)}
	for name, c := range map[string]struct {
		gap   time.Duration
		other string
		apart bool
	}{
		"one verdict":      {100 * time.Microsecond, ValiditySuspect, false},
		"several verdicts": {3 * time.Millisecond, ValidityInvalid, false},
		"a missed one":     {length, ValiditySuspect, true},
	} {
		v := &Validity{assessed: true}
		var last ValidityInterval
		for i := range 60 {
			start, verdict := detectStart.Add(time.Duration(i)*(length+c.gap)), ValiditySuspect
			if i%2 == 1 {
				verdict = c.other
			}
			interval := ValidityInterval{Start: start, End: start.Add(length)}
			v.doubt(interval.startAfter(last), interval.End, verdict, busy)
			last = interval
		}
		if _, reason, _ := v.doubtDuring(symptom, "resource_pressure"); reason.Window == nil || strings.Contains(reason.Reason, "separate times") != c.apart {
			t.Errorf("%s: %+v", name, reason)
		}
	}
}

// It is lowered as well through the whole analysis, also where the archive does not say
// which transaction called it, and not while the generator is healthy.
func TestASlowDependencyIsJudgedBesideItsGenerator(t *testing.T) {
	for name, tc := range map[string]struct {
		dependencies []string
		ports        float64
		lowered      bool
	}{
		"called by it":          {[]string{"http:api.shop.local"}, 95, true},
		"and one not placed":    {[]string{"http:api.shop.local", "http:b"}, 95, true},
		"only one not placed":   {[]string{"http:b"}, 95, true},
		"by a healthy one":      {[]string{"http:api.shop.local"}, 40, false},
		"not placed, a healthy": {[]string{"http:b"}, 40, false},
	} {
		r := newGeneratorRun(9, 1200, "gen-1")
		r.use("gen-1", "ephemeral_port_pct", step(40, tc.ports, 1140), setPorts)
		for _, dependency := range tc.dependencies {
			s := r.add("dependency/"+dependency+"/server_ms", SeriesLatency, "ms", step(80, 480, 1195), 1.5)
			s.Measures, s.Role, s.Nodes = signatures.KindDownstreamLatency, RoleCause, []string{DependencyNodeID(dependency)}
		}
		input := r.input()
		input.Graph.CallsIncomplete = true
		h := hypothesisFor(Analyze(input, nil).Hypotheses, "downstream_slowdown")
		if h == nil || slices.Contains(h.ConfidenceReasons, ReasonTimedByGenerator) != tc.lowered || tc.lowered && h.Confidence != ConfidenceLow {
			t.Errorf("%s: %+v", name, h)
		}
	}
}

// While a generator is short of something every service looks slow to it: what shows
// only in how long its requests took is lowered, and what was measured apart is not.
func TestASlowDependencyBehindAShortGeneratorIsLowered(t *testing.T) {
	own := signatures.Observation{Series: "dependency/http:a/server_ms", Kind: signatures.KindDownstreamLatency, SameRequests: true, Connected: true}
	apart, failed, unplaced := own, own, own
	apart.Series, apart.SameRequests, failed.Kind = "monitor/dynatrace/dt/response_time/a", false, signatures.KindDownstreamErrors
	// The archive does not say which transaction called it.
	unplaced.Series, unplaced.SameRequests, unplaced.Connected = "dependency/http:b/server_ms", false, false
	short := signatures.Result{Verdict: signatures.Supported, Supporting: []signatures.Observation{{Kind: signatures.KindGeneratorPressure}}}
	slight := signatures.Result{Verdict: signatures.Supported, Supporting: []signatures.Observation{{Kind: signatures.KindGeneratorPressure, Minor: true}}}
	for name, tc := range map[string]struct {
		signature  string
		supporting []signatures.Observation
		generators signatures.Result
		lowered    bool
	}{
		"timed by it":             {"downstream_slowdown", []signatures.Observation{own}, short, true},
		"and one not placed":      {"downstream_slowdown", []signatures.Observation{own, unplaced}, short, true},
		"also measured apart":     {"downstream_slowdown", []signatures.Observation{own, apart}, short, false},
		"failures":                {"downstream_errors", []signatures.Observation{failed}, short, false},
		"a healthy generator":     {"downstream_slowdown", []signatures.Observation{own}, signatures.Result{Verdict: signatures.Contradicted}, false},
		"a slight use of it":      {"downstream_slowdown", []signatures.Observation{own}, slight, false},
		"the generator's own one": {"load_generator", []signatures.Observation{own}, short, false},
	} {
		h := Hypothesis{Signature: tc.signature, Confidence: ConfidenceMedium}
		h.behindGenerators(signatures.Result{Supporting: tc.supporting}, tc.generators, func(o signatures.Observation) bool { return ownRequests(Series{ID: o.Series}) })
		if lowered := h.Confidence == ConfidenceLow; lowered != tc.lowered || lowered != slices.Contains(h.ConfidenceReasons, ReasonTimedByGenerator) {
			t.Errorf("%s: %+v", name, h)
		}
	}
}
