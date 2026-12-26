package rca

import (
	"fmt"
	"math"
	"math/rand"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/rca/signatures"
)

// eventSeries is a provider's events per bucket on one service.
func eventSeries(kind, rule string, node string, counts []float64) Series {
	s := detectSeries("event/observability/"+node+"/"+kind, counts)
	s.Kind, s.Events, s.Measures, s.Unit, s.Role = SeriesEvent, rule, signatures.KindProviderEvent, SeriesUnitEvents, RoleCause
	s.Evidence = EvidenceRef{Kind: "monitor_diagnostics", Locator: "monitor_diagnostics.v1.jsonl#" + kind}
	s.Nodes = []string{EntityNodeID("dynatrace", node)}
	return s
}

// rareEvents counts one event in each bucket given.
func rareEvents(node string, n int, at ...int) Series {
	counts := make([]float64, n)
	for _, i := range at {
		counts[i]++
	}
	s := eventSeries("problem", EventsRare, node, counts)
	for _, i := range at {
		s.Records = append(s.Records, SeriesEventRecord{At: detectStart.Add(time.Duration(i)*detectBucket + time.Second), Ref: EvidenceRef{ID: "ref", Kind: EvidenceProviderEvent, Locator: "x", Source: "observability", Title: "Failure rate increase"}})
	}
	return s
}

// fresh are the anomalies not marked as recurring.
func fresh(found []Anomaly) []Anomaly {
	return slices.DeleteFunc(slices.Clone(found), func(a Anomaly) bool { return a.Recurring })
}

func poisson(rng *rand.Rand, mean float64) float64 {
	limit, product, n := math.Exp(-mean), rng.Float64(), 0
	for product > limit {
		product *= rng.Float64()
		n++
	}
	return float64(n)
}

// Eight hours of steady error logs, whatever their rate, are no onset; a burst
// of them is one, from its first bucket.
func TestNoisyEventsNeedMoreThanTheUsual(t *testing.T) {
	rng := rand.New(rand.NewSource(7))
	const n = 2880
	for _, rate := range []float64{0, .05, .3, 1, 3, 10, 60} {
		quiet, found := 0, 0
		for range 20 {
			counts := make([]float64, n)
			for i := range counts {
				counts[i] = poisson(rng, rate)
			}
			steady, _, _ := detect(t, DetectionInput{Levels: oneLevel(n), Series: []Series{eventSeries("error_log", EventsNoisy, "SERVICE-1", counts)}})
			quiet += len(steady)
			for i := 2000; i < 2010; i++ {
				counts[i] += 6*math.Sqrt(rate) + 12
			}
			burst, _, _ := detect(t, DetectionInput{Levels: oneLevel(n), Series: []Series{eventSeries("error_log", EventsNoisy, "SERVICE-1", counts)}})
			if slices.ContainsFunc(burst, func(a Anomaly) bool { return bucketOf(a.Onset) == 2000 && a.Recovered && a.Effect > 60 }) {
				found++
			}
		}
		if quiet > 1 || found < 19 {
			t.Errorf("rate %v: %d onsets in 20 steady runs, the burst found in %d", rate, quiet, found)
		}
	}
}

// A problem is an onset, also one raised while the load ramped to the level;
// a series that raises them all the time tells nothing new.
func TestRareProviderEvents(t *testing.T) {
	levels := []LoadLevel{{Start: detectStart.Add(30 * detectBucket), End: detectStart.Add(100 * detectBucket), VUsers: 10}, {Start: detectStart.Add(120 * detectBucket), End: detectStart.Add(400 * detectBucket), VUsers: 20}}
	anomalies, _, _ := detect(t, DetectionInput{Levels: levels, Series: []Series{rareEvents("SERVICE-1", 400, 110, 300)}})
	if len(anomalies) != 2 || bucketOf(anomalies[0].Onset) != 110 || bucketOf(anomalies[1].Onset) != 300 {
		t.Fatalf("%+v", anomalies)
	}
	if e := anomalies[0].Evidence; len(e) != 2 || e[1].Kind != EvidenceProviderEvent || e[1].Title == "" {
		t.Fatalf("%+v", e)
	}
	var every []int
	for i := 0; i < 400; i += 20 {
		every = append(every, i)
	}
	anomalies, _, _ = detect(t, DetectionInput{Levels: levels, Series: []Series{rareEvents("SERVICE-1", 400, every...)}})
	if len(anomalies) > 3 || bucketOf(anomalies[len(anomalies)-1].Onset) > 60 {
		t.Fatalf("events every 200 s stay news: %+v", anomalies)
	}
}

// eventHypotheses judges the checkout fixture, whose latency rises at 10
// minutes, beside provider events.
// What was read of the time before only tells whether an event is usual, and is
// no event of the run's own.
func TestEarlierEventsOnlyTellTheHabit(t *testing.T) {
	judge := func(minutesBefore ...int) []Anomaly {
		s := rareEvents("SERVICE-1", 600, 400)
		for _, m := range minutesBefore {
			s.Earlier = append(s.Earlier, detectStart.Add(400*detectBucket-time.Duration(m)*time.Minute))
		}
		found, _, _ := detect(t, DetectionInput{Levels: oneLevel(600), Series: []Series{s}})
		return fresh(found)
	}
	if found := judge(); len(found) != 1 {
		t.Fatalf("one event: %+v", found)
	}
	if found := judge(3); len(found) != 1 {
		t.Fatalf("one more just before is no habit: %+v", found)
	}
	if found := judge(4, 8, 12); len(found) != 0 {
		t.Fatalf("one every four minutes: %+v", found)
	}
}

func eventHypotheses(t *testing.T, withCPU bool, events ...Series) ([]Hypothesis, []SymptomVerdicts, string, []Limitation) {
	t.Helper()
	anomalies, series, graph := hypothesisFixture(7*time.Minute, 10*time.Second, true)
	if !withCPU {
		anomalies, series = anomalies[:1], series[:1]
	}
	found, _, _ := detect(t, DetectionInput{Levels: oneLevel(200), Series: events})
	series = append(series, events...)
	return hypothesize(append(anomalies, found...), series, allJudged(series), graph, oneLevel(200), DefaultParams, nil, nil, nil, runStates{})
}

func TestProviderEventHypothesis(t *testing.T) {
	// A problem on the service two minutes before the symptom leads it, at
	// most at medium.
	hypotheses, _, outcome, _ := eventHypotheses(t, false, rareEvents("SERVICE-1", 200, 48))
	h := hypothesisFor(hypotheses, "provider_event")
	if outcome != OutcomeSupported || h == nil || h.Confidence != ConfidenceMedium || !slices.ContainsFunc(h.Supporting, func(e EvidenceRef) bool { return e.Kind == EvidenceProviderEvent }) {
		t.Fatalf("%s %+v", outcome, hypotheses)
	}
	for name, at := range map[string]int{"open long before": 12, "raised by the slowdown": 70} {
		if hypotheses, _, _, _ := eventHypotheses(t, false, rareEvents("SERVICE-1", 200, at)); len(hypotheses) != 0 {
			t.Errorf("%s: %+v", name, hypotheses)
		}
	}
	// On something else it is said, not blamed, and leaves the outcome
	// without evidence.
	hypotheses, _, outcome, limitations := eventHypotheses(t, false, rareEvents("SERVICE-9", 200, 48))
	if len(hypotheses) != 0 || outcome != OutcomeInsufficientEvidence || !hasLimitation(limitations, LimitationProviderEventsUnconnected) {
		t.Fatalf("%s %+v %+v", outcome, hypotheses, limitations)
	}
	// So is a service whose provider recorded nothing.
	if hypotheses, _, outcome, _ := eventHypotheses(t, false, rareEvents("SERVICE-1", 200)); len(hypotheses) != 0 || outcome != OutcomeInsufficientEvidence {
		t.Fatalf("%s %+v", outcome, hypotheses)
	}
}

// A problem on the service whose CPU rose supports resource pressure instead
// of competing with it.
func TestProviderEventSupportsAMetricOnItsEntity(t *testing.T) {
	alone, _, _, _ := eventHypotheses(t, true)
	hypotheses, verdicts, _, _ := eventHypotheses(t, true, rareEvents("SERVICE-1", 200, 48))
	h, before := hypothesisFor(hypotheses, "resource_pressure"), hypothesisFor(alone, "resource_pressure")
	if len(hypotheses) != 1 || h == nil || h.Score != before.Score+bonusProviderEvent || h.Confidence != before.Confidence || len(h.Competing) != 0 ||
		!strings.Contains(strings.Join(h.ConfidenceReasons, " "), "also recorded") {
		t.Fatalf("%+v", hypotheses)
	}
	for _, v := range verdicts[0].Signatures {
		if v.Signature == "provider_event" && v.HypothesisID != h.ID {
			t.Fatalf("%+v", v)
		}
	}
	// A problem on another connected entity still competes.
	if hypotheses, _, _, _ = eventHypotheses(t, true, rareEvents("SERVICE-9", 200, 48)); len(hypotheses) != 1 || hypotheses[0].Score != before.Score {
		t.Fatalf("%+v", hypotheses)
	}
}

// A batch that logs its errors on a schedule for hours is how the service
// usually is; a surge well beyond it, or a flood that lasts, is news.
func TestPeriodicErrorLogsAreUsual(t *testing.T) {
	const n = 720
	rng := rand.New(rand.NewSource(9))
	for _, every := range []int{5, 6, 12, 30, 60, 90, 180} {
		counts := make([]float64, n)
		for i := range counts {
			counts[i] = poisson(rng, .1)
			if i%every == 0 {
				counts[i] += 16 + poisson(rng, 4)
			}
		}
		judge := func() []Anomaly {
			found, _, _ := detect(t, DetectionInput{Levels: oneLevel(n), Series: []Series{eventSeries("error_log", EventsNoisy, "SERVICE-1", counts)}})
			return fresh(found)
		}
		if found := judge(); len(found) > eventHabitMin {
			t.Errorf("every %d buckets: %d onsets", every, len(found))
		}
		for i := 500; i < 506; i++ {
			counts[i] += 30
		}
		// A scheduled surge just before joins the flood.
		if found := judge(); !slices.ContainsFunc(found, func(a Anomaly) bool { return bucketOf(a.Onset) >= 497 && bucketOf(a.Onset) <= 500 && a.Effect > 150 }) {
			t.Errorf("every %d buckets: the flood is not among %d onsets", every, len(found))
		}
	}
}

// A batch comes back on its schedule also when the load steps up between, and
// surges at no regular distance are each news.
func TestScheduledErrorLogsAreUsualAtEveryLoad(t *testing.T) {
	const n = 1440
	var levels []LoadLevel
	for i := range 8 {
		levels = append(levels, LoadLevel{Start: detectStart.Add(time.Duration(i*180+3) * detectBucket), End: detectStart.Add(time.Duration(i*180+180) * detectBucket), VUsers: float64(10 * (i + 1))})
	}
	judge := func(rng *rand.Rand, at []int) []Anomaly {
		counts := make([]float64, n)
		for i := range counts {
			counts[i] = poisson(rng, .1)
		}
		for _, i := range at {
			counts[i] += 180 + poisson(rng, 20)
		}
		found, _, _ := detect(t, DetectionInput{Levels: levels, Series: []Series{eventSeries("error_log", EventsNoisy, "SERVICE-1", counts)}})
		return fresh(found)
	}
	rng := rand.New(rand.NewSource(4))
	var scheduled []int
	for i := 25; i < n; i += 60 {
		scheduled = append(scheduled, i+rng.Intn(2))
	}
	if found := judge(rng, scheduled); len(found) > eventHabitMin || len(found) == 0 {
		t.Errorf("%d onsets of a batch every ten minutes", len(found))
	}
	if found := judge(rng, []int{100, 330, 700, 1000, 1390}); len(found) != 5 {
		t.Errorf("%d onsets of five surges apart", len(found))
	}
	// Equal distances with others between are chance, not a schedule.
	if found := judge(rng, []int{100, 300, 420, 500}); len(found) != 4 {
		t.Errorf("%d onsets of four surges at no regular distance", len(found))
	}
	if found := judge(rng, nil); len(found) != 0 {
		t.Errorf("healthy: %+v", found)
	}
}

// judgeSurges judges quiet error logs with surges at the buckets
// given: the onsets found, and those not marked as recurring.
func judgeSurges(t *testing.T, levels []LoadLevel, n int, at ...int) (all, news []int) {
	t.Helper()
	rng := rand.New(rand.NewSource(6))
	counts := make([]float64, n)
	for i := range counts {
		counts[i] = poisson(rng, .1)
	}
	for _, i := range at {
		counts[i] += 80
	}
	found, _, _ := detect(t, DetectionInput{Levels: levels, Series: []Series{eventSeries("error_log", EventsNoisy, "SERVICE-1", counts)}})
	for _, a := range found {
		all = append(all, bucketOf(a.Onset))
	}
	for _, a := range fresh(found) {
		news = append(news, bucketOf(a.Onset))
	}
	return all, news
}

// A surge that comes back is marked and never dropped, whether the load's
// steps or a schedule may have caused it, and whatever comes between.
func TestRecurringErrorLogsAreMarkedAndKept(t *testing.T) {
	steps := func(count, length int) []LoadLevel {
		var levels []LoadLevel
		for i := range count {
			levels = append(levels, LoadLevel{Start: detectStart.Add(time.Duration(i*length+3) * detectBucket), End: detectStart.Add(time.Duration((i+1)*length) * detectBucket), VUsers: float64(200 + 100*i)})
		}
		return levels
	}
	for name, c := range map[string]struct {
		levels []LoadLevel
		n      int
		// at are the surges, usual those of them in a level's baseline.
		at, usual, news []int
	}{
		"each half-hour step":                    {steps(5, 180), 900, []int{33, 213, 393, 573, 753}, nil, []int{33, 213}},
		"every 22 minutes over 5-minute steps":   {steps(24, 30), 720, []int{15, 147, 279, 411, 543, 675}, []int{279}, []int{15, 147}},
		"hourly, with an incident between":       {oneLevel(2160), 2160, []int{360, 720, 1080, 1200, 1440, 1800}, nil, []int{360, 720, 1200}},
		"two at an even distance, others beside": {oneLevel(720), 720, []int{100, 300, 420, 500}, nil, []int{100, 300, 420, 500}},
	} {
		want := slices.DeleteFunc(slices.Clone(c.at), func(i int) bool { return slices.Contains(c.usual, i) })
		if all, news := judgeSurges(t, c.levels, c.n, c.at...); !slices.Equal(all, want) || !slices.Equal(news, c.news) {
			t.Errorf("%s: onsets %v, not recurring %v", name, all, news)
		}
	}
}

// A recurring surge supports a hypothesis at low confidence only and does not
// rank another; one that does not recur is preferred to it.
func TestRecurringEventIsWeakEvidence(t *testing.T) {
	const n = 200
	surges := func(at ...int) Series {
		counts := make([]float64, n)
		for _, i := range at {
			counts[i] = 80
		}
		return eventSeries("error_log", EventsNoisy, "SERVICE-1", counts)
	}
	confidence := func(events Series) (string, string) {
		hypotheses, _, _, _ := eventHypotheses(t, false, events)
		h := hypothesisFor(hypotheses, "provider_event")
		if h == nil {
			t.Fatalf("no hypothesis: %+v", hypotheses)
		}
		return h.Confidence, strings.Join(h.ConfidenceReasons, "; ")
	}
	if got, why := confidence(surges(48)); got != ConfidenceMedium || strings.Contains(why, "coming back") {
		t.Errorf("a first surge: %s, %s", got, why)
	}
	if got, why := confidence(surges(12, 26, 48)); got != ConfidenceLow || !strings.Contains(why, "coming back") {
		t.Errorf("a recurring surge: %s, %s", got, why)
	}
	alone, _, _, _ := eventHypotheses(t, true)
	beside, _, _, _ := eventHypotheses(t, true, surges(12, 26, 48))
	h, before := hypothesisFor(beside, "resource_pressure"), hypothesisFor(alone, "resource_pressure")
	if h == nil || h.Score != before.Score || h.Confidence != before.Confidence || len(h.Supporting) <= len(before.Supporting) {
		t.Errorf("beside a metric: %+v", beside)
	}
	symptom := Anomaly{Onset: detectStart.Add(time.Hour)}
	recurring, first := Anomaly{Onset: detectStart, PeakZ: 9, Recurring: true}, Anomaly{Onset: detectStart, PeakZ: 5}
	if betterDeviceBurst(recurring, first, symptom) || !betterDeviceBurst(first, recurring, symptom) {
		t.Error("a recurring surge is preferred")
	}
}

// Recurring surges push nothing else out of a full list.
func TestRecurringEventsGiveWayFirst(t *testing.T) {
	at := func(series string, z float64, recurring bool) Anomaly {
		return Anomaly{ID: series, Series: series, Scope: ScopeTime, Onset: detectStart, PeakZ: z, Recurring: recurring}
	}
	isDetail := func(a Anomaly) bool { return a.Series == "detail" }
	kept, cut, cutEvents := keepAnomalies([]Anomaly{at("event/a/b/error_log", 90, true), at("detail", 5, false), at("event/a/c/error_log", 6, false)}, 2, nil, isDetail, LeadMargin)
	if cut != 1 || len(cutEvents) != 1 || len(kept) != 2 || slices.ContainsFunc(kept, func(a Anomaly) bool { return a.Recurring }) {
		t.Fatalf("kept %+v, cut %+v", kept, cutEvents)
	}
}

// Recurring surges near symptoms, connected or not, push out no event that is
// new, nor detail; they fill the room left, the strongest symptom's first.
func TestNeededRecurringEventsGiveWayToo(t *testing.T) {
	at := func(series string, minute int, z float64, recurring bool) Anomaly {
		onset := detectStart.Add(time.Duration(minute) * time.Minute)
		return Anomaly{ID: series + onset.Format("/1504"), Series: series, Scope: ScopeTime, Onset: onset, End: onset.Add(time.Minute), PeakZ: z, Recurring: recurring}
	}
	isSymptom := func(a Anomaly) bool { return strings.HasPrefix(a.Series, "transaction/") }
	isDetail := func(a Anomaly) bool { return strings.HasPrefix(a.Series, "action/") }
	problem, detail := at("event/observability/SERVICE-X/problem", 59, 10, false), at("action/Pay/p95_ms", 10, 4, false)
	joint := at(SeriesJointPrefix+"a", 10, 4, false)
	all := []Anomaly{problem, detail, joint}
	for i := range 6 {
		all = append(all, at("transaction/T"+string(rune('0'+i))+"/p95_ms", 10*(i+1), float64(60-i), false))
		for s := range 100 {
			all = append(all, at(fmt.Sprintf("event/observability/SERVICE-%03d/error_log", s), 10*(i+1)-1, 200, true))
		}
	}
	const limit = 109
	kept, cut, _ := keepAnomalies(all, limit, isSymptom, isDetail, LeadMargin)
	if len(kept) != limit || cut != len(all)-limit {
		t.Fatalf("kept %d, cut %d", len(kept), cut)
	}
	for _, want := range []Anomaly{problem, detail, joint} {
		if !slices.ContainsFunc(kept, func(a Anomaly) bool { return a.ID == want.ID }) {
			t.Errorf("%s was cut", want.ID)
		}
	}
	for _, a := range kept {
		if a.Recurring && !a.Onset.Equal(detectStart.Add(9*time.Minute)) {
			t.Errorf("%s was kept before the strongest symptom's", a.ID)
		}
	}
}

// A batch each minute does not cut the one new surge between from its series.
func TestFrequentBatchKeepsTheNewSurge(t *testing.T) {
	const n = 2160 // 6 hours
	for _, new := range []int{601, 1081, 1087, 1501} {
		counts := make([]float64, n)
		for i := 30; i < n; i += 6 {
			counts[i] = 40
		}
		counts[new] = 400
		s := eventSeries("error_log", EventsNoisy, "SERVICE-1", counts)
		anomalies, _, limitations := Detect(DetectionInput{Levels: oneLevel(n), Series: []Series{s}}, DefaultDetectParams, NewBudgeter(DefaultBudget, nil, nil))
		if !hasLimitation(limitations, LimitationAnomaliesTruncated) || len(anomalies) != maxDeviceBursts+2 {
			t.Fatalf("%d bursts, %+v", len(anomalies), limitations)
		}
		if !slices.ContainsFunc(anomalies, func(a Anomaly) bool { return !a.Recurring && a.Effect > 300 }) {
			t.Errorf("the surge at %d was cut", new)
		}
	}
}
