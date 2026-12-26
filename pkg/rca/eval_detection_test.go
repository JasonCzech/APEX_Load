package rca

import (
	"encoding/json"
	"math"
	"slices"
	"strings"
	"testing"
	"time"
)

// judgedFor is a kind's judged time: series judged without a break from start on.
func judgedFor(role string, series int, length time.Duration) JudgedSeconds {
	j := JudgedSeconds{Kind: SeriesLatency, Role: role, Scope: ScopeTime, Series: series, From: detectStart, SliceSeconds: 60}
	for range int(length / time.Minute) {
		j.Slices = append(j.Slices, float64(60*series))
		j.Seconds += float64(60 * series)
	}
	return j
}

// onsetAt is a change of a series, its onset known to within ten seconds.
func onsetAt(series, role string, after time.Duration, nodes ...string) Anomaly {
	return Anomaly{ID: series + after.String(), Series: series, Role: role, Scope: ScopeTime, Onset: detectStart.Add(after), OnsetUncertainty: 10 * time.Second, Nodes: nodes}
}

func detected(judged []JudgedSeconds, anomalies ...Anomaly) Assessment {
	return Assessment{Outcome: OutcomeNoSupportedHypothesis, Anomalies: anomalies, Detection: Detection{JudgedSeriesSeconds: judged}}
}

// detectionTrial is a trial whose fault began ten minutes in, about ORDERS-DB
// and seen by checkout.
func detectionTrial(id string) EvalTrial {
	start := detectStart.Add(10 * time.Minute)
	return EvalTrial{ID: id, Seed: id, Class: "lock", FaultStart: &start, Assessment: id + ".json", ExpectedSignature: "database_wait", TargetEntity: "ORDERS-DB",
		Targets: []EvalTarget{{Entity: "checkout", Role: RoleSymptom}}}
}

func TestFalseAndMissedOnsets(t *testing.T) {
	db := EntityNodeID("dynatrace", "ORDERS-DB")
	judged := []JudgedSeconds{judgedFor(RoleSymptom, 2, 15*time.Minute), judgedFor(RoleCause, 4, 15*time.Minute)}
	rejected := onsetAt("monitor/a", RoleCause, 2*time.Minute)
	rejected.FDRRejected = true
	bend := onsetAt("monitor/b", RoleCause, 0)
	bend.Scope = ScopeLevel
	step := onsetAt("monitor/db", RoleCause, 10*time.Minute, db)
	step.Scope = ScopeLevel
	control := EvalTrial{ID: "ok", Seed: "ok", Class: HealthyClass, Assessment: "ok.json"}
	manifest := EvalManifest{Schema: EvalManifestSchema, Trials: []EvalTrial{control, detectionTrial("found"), detectionTrial("late"), detectionTrial("cut"), detectionTrial("old")}}
	cut := detected(judged)
	cut.Limitations = []Limitation{{Code: LimitationAssessmentTrimmed}}
	assessments := map[string]Assessment{
		// 2 x 15 min of symptoms and 4 x 15 min of causes: 1.5 h, two onsets.
		// What chance explains, what is only context and what bends are none.
		"ok": detected(judged, onsetAt("transaction/checkout/p95_ms", RoleSymptom, 3*time.Minute), onsetAt("monitor/a", RoleCause, 14*time.Minute), rejected, bend, onsetAt("x", RoleContext, 0)),
		// Ten minutes before the fault: 1 h, one onset. That of the database is
		// 5 s early, within its uncertainty, and that of checkout 65 s late,
		// within its own. The one in the recovery is neither false nor missed.
		"found": detected(judged, onsetAt("monitor/a", RoleCause, 5*time.Minute), onsetAt("monitor/db", RoleCause, 10*time.Minute-5*time.Second, db),
			onsetAt("transaction/checkout/p95_ms", RoleSymptom, 11*time.Minute+5*time.Second), onsetAt("monitor/a", RoleCause, 14*time.Minute)),
		// Another 1 h, no onset: the database changed too late, but for a bend at
		// a load level that began with the fault, and another transaction than the
		// one labelled.
		"late": detected(judged, step, onsetAt("monitor/db", RoleCause, 12*time.Minute, db), onsetAt("transaction/browse/p95_ms", RoleSymptom, 10*time.Minute)),
		"cut":  cut,
		"old":  detected(nil),
	}
	scores, err := ScoreEvaluation(manifest, assessments, SplitAll)
	if err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		got  *OnsetRate
		want OnsetRate
	}{
		"all":      {scores.FalseOnsets.All, OnsetRate{3, 3, 3.5, 0.857143}},
		"symptom":  {scores.FalseOnsets.Symptom, OnsetRate{3, 1, 1.166667, 0.857143}},
		"cause":    {scores.FalseOnsets.Cause, OnsetRate{3, 2, 2.333333, 0.857143}},
		"controls": {scores.FalseOnsets.HealthyControls, OnsetRate{1, 2, 1.5, 1.333333}},
		"before":   {scores.FalseOnsets.BeforeFault, OnsetRate{2, 1, 2, 0.5}},
	} {
		if tc.got == nil || *tc.got != tc.want {
			t.Errorf("%s: %+v, want %+v", name, tc.got, tc.want)
		}
	}
	if *scores.MissedOnsets.Symptom != NewRate(1, 2) || *scores.MissedOnsets.Cause != NewRate(1, 2) || scores.DetectionUnscorable != 2 {
		t.Errorf("missed %+v %+v, %d unscorable", scores.MissedOnsets.Symptom, scores.MissedOnsets.Cause, scores.DetectionUnscorable)
	}
	if !slices.ContainsFunc(scores.Gaps, func(gap string) bool { return strings.HasPrefix(gap, "detection was not scored on 2 of 5") }) {
		t.Errorf("gaps %q", scores.Gaps)
	}
	// Only a cut one: nothing was measured of detection, and that is said.
	scores, err = ScoreEvaluation(EvalManifest{Schema: EvalManifestSchema, Trials: manifest.Trials[3:4]}, assessments, SplitAll)
	if err != nil || scores.FalseOnsets != (FalseOnsets{}) || scores.MissedOnsets != (MissedOnsets{}) || !slices.Contains(scores.Gaps, "not measured: false_onsets before_fault (no time was judged)") {
		t.Fatalf("%v %+v", err, scores)
	}
}

func TestPrecisionCountsEverySupportedOutcome(t *testing.T) {
	manifest, assessments := evalCorpus()
	// Supported: cpu-1 and dns-1 right, cpu-2, cpu-3 and ok-2 wrong. ok-1 is
	// not supported, and a trial that expects only a verdict does not say.
	start := detectStart
	manifest.Trials = append(manifest.Trials, EvalTrial{ID: "gen", Seed: "gen", Class: "generator", FaultStart: &start, ExpectedValidity: ValiditySuspect, Assessment: "gen.json"})
	assessments["gen"] = evalAssessment(start, ConfidenceLow, "load_generator")
	scores, err := ScoreEvaluation(manifest, assessments, SplitAll)
	if err != nil || *scores.Precision != NewRate(2, 5) {
		t.Fatalf("%v %+v", err, scores.Precision)
	}
}

func TestMultiFaultMeasures(t *testing.T) {
	start := detectStart
	label := func(signature, role string) EvalSignature { return EvalSignature{Signature: signature, Role: role} }
	trial := EvalTrial{ID: "t", Seed: "s", Class: "two", FaultStart: &start, Assessment: "t.json", ExpectedSignatures: []EvalSignature{
		label("database_wait", EvalRoleRoot), label("garbage_collection", EvalRoleRoot), label("rebalance", EvalRoleRoot),
		label("pool_exhaustion", EvalRoleConsequence), label("retries", EvalRoleConsequence), label("consumer_lag", EvalRoleConsequence)}}
	found := func(links ...string) Assessment {
		a := Assessment{Outcome: OutcomeSupported}
		for i, link := range links {
			signature, up, _ := strings.Cut(link, "<")
			a.Hypotheses = append(a.Hypotheses, Hypothesis{ID: signature, Signature: signature, Rank: i + 1, SecondaryTo: up, Confidence: ConfidenceMedium})
		}
		return a
	}
	// Two of the three roots, both within the first five. Of the four that
	// follow from none, two are roots. Of what follows or should, pool
	// exhaustion and retries, two steps down, are right; consumer lag stands
	// alone, and resource pressure is expected nowhere.
	a := found("database_wait", "pool_exhaustion<database_wait", "retries<pool_exhaustion", "garbage_collection", "resource_pressure<garbage_collection", "consumer_lag", "rate_limited")
	score := func(trial EvalTrial, a Assessment) EvalScores {
		t.Helper()
		scores, err := ScoreEvaluation(EvalManifest{Schema: EvalManifestSchema, Trials: []EvalTrial{trial}}, map[string]Assessment{"t": a}, SplitAll)
		if err != nil {
			t.Fatal(err)
		}
		return scores
	}
	m := score(trial, a).MultiFault
	if m.Trials != 1 || *m.FaultRecall != NewRate(2, 3) || *m.RootPrecision != NewRate(2, 4) || *m.SecondaryAccuracy != NewRate(2, 4) {
		t.Fatalf("%+v %+v %+v", m.FaultRecall, m.RootPrecision, m.SecondaryAccuracy)
	}
	// A root taken for a consequence is found, but wrongly explained away.
	m = score(trial, found("pool_exhaustion", "database_wait<pool_exhaustion")).MultiFault
	if *m.FaultRecall != NewRate(1, 3) || *m.RootPrecision != NewRate(0, 1) || *m.SecondaryAccuracy != NewRate(0, 2) {
		t.Fatalf("%+v %+v %+v", m.FaultRecall, m.RootPrecision, m.SecondaryAccuracy)
	}
	// One fault with what it brings about is no several: only what follows is judged.
	one := trial
	one.ExpectedSignatures = []EvalSignature{label("database_wait", EvalRoleRoot), label("pool_exhaustion", EvalRoleConsequence)}
	scores := score(one, found("database_wait", "pool_exhaustion<database_wait"))
	if m = scores.MultiFault; m.Trials != 0 || m.FaultRecall != nil || m.RootPrecision != nil || m.SecondaryTrials != 1 || *m.SecondaryAccuracy != NewRate(1, 1) {
		t.Fatalf("%+v", m)
	}
	// Any of several right answers is one fault.
	trial.ExpectedMatch = EvalMatchAny
	scores = score(trial, a)
	if scores.MultiFault != (MultiFault{}) || !slices.ContainsFunc(scores.Gaps, func(gap string) bool { return strings.Contains(gap, "fault_recall") }) {
		t.Fatalf("%+v %q", scores.MultiFault, scores.Gaps)
	}
}

func TestBreakdownsByProviderAndOrigin(t *testing.T) {
	manifest, assessments := evalCorpus()
	manifest.Trials[0].Providers = []string{"dynatrace", "prometheus"} // right
	manifest.Trials[1].Providers = []string{"prometheus"}              // third
	manifest.Trials[5].Providers = []string{"prometheus"}              // a control with a hypothesis
	manifest.Trials[2] = fieldTrial(manifest.Trials[2])                // wrong, at high confidence
	scores, err := ScoreEvaluation(manifest, assessments, SplitAll)
	if err != nil {
		t.Fatal(err)
	}
	p := scores.PerProvider
	if len(p) != 2 || p[0].Name != "dynatrace" || *p[0].Top1 != NewRate(1, 1) || p[0].FalseAttribution != nil ||
		p[1].Trials != 3 || *p[1].Top1 != NewRate(1, 2) || *p[1].Precision != NewRate(1, 3) || *p[1].FalseAttribution != NewRate(1, 1) {
		t.Fatalf("%+v", p)
	}
	// A field trial has its row, and counts nowhere else.
	o := scores.PerOrigin
	if len(o) != 2 || o[0].Name != OriginControlled || o[0].Trials != 5 || o[1].Name != OriginField || *o[1].Top1 != NewRate(0, 1) ||
		scores.Trials != 5 || *scores.Top1 != NewRate(2, 3) || scores.UnsupportedHighConfidence.Successes != 0 || scores.Reliability.Trials != 4 {
		t.Fatalf("%+v %+v", o, scores.EvalMeasures)
	}
	if !slices.Contains(scores.Gaps, "class cpu_stress has 2 trials, fewer than 20") {
		t.Fatalf("a field trial counted toward the minimums: %q", scores.Gaps)
	}
}

func TestMeasuresWithoutADenominatorAreLeftOut(t *testing.T) {
	scores, err := ScoreEvaluation(EvalManifest{Schema: EvalManifestSchema}, nil, SplitAll)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(scores)
	var body map[string]any
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"top1", "top3", "precision", "false_attribution", "abstention", "onset_error_median_s"} {
		if _, has := body[name]; has {
			t.Errorf("%s is given without a trial", name)
		}
	}
	listed := 0
	for _, gap := range scores.Gaps {
		if strings.HasPrefix(gap, "not measured: ") {
			listed++
		}
	}
	if listed != 17 || scores.CorpusReady {
		t.Errorf("%d gaps: %q", listed, scores.Gaps)
	}
	for _, bar := range scores.Bars {
		if bar.Name != "unsupported_high_confidence" && (bar.Value != nil || bar.Met) {
			t.Errorf("%+v", bar)
		}
	}
}

// A label names the workload, as a pod's name is not known before it runs.
func TestAPodIsItsWorkload(t *testing.T) {
	for _, tc := range []struct {
		node, entity string
		want         bool
	}{
		{"pod:rca-lab/service-7c9f8b6d5c-x2x4z", "workload:rca-lab/service", true},
		{"pod:rca-lab/service-7c9f8b6d5c-x2x4z", "rca-lab/service", false},
		{"pod:rca-lab/postgres-0", "workload:rca-lab/postgres", true},
		{"pod:rca-lab/service-7c9f8b6d5c-x2x4z", "pod:rca-lab/service-7c9f8b6d5c-x2x4z", true},
		{"pod:rca-lab/service-7c9f8b6d5c-x2x4z", "workload:rca-lab/gateway", false},
		{"pod:other/service-7c9f8b6d5c-x2x4z", "workload:rca-lab/service", false},
		{"pod:rca-lab/service-7c9f8b6d5c-x2x4z", "service", false},
		{"infrastructure:queue:fulfilments", "fulfilments", true},
		{"workload:rca-lab/service", "pod:rca-lab/service-7c9f8b6d5c-x2x4z", false},
	} {
		if got := IsEntity(tc.node, tc.entity); got != tc.want {
			t.Errorf("IsEntity(%q, %q) = %v", tc.node, tc.entity, got)
		}
	}
}

func TestTrialContextIsChecked(t *testing.T) {
	for name, change := range map[string]func(*EvalManifest){
		"an entity":      func(m *EvalManifest) { m.Trials[0].Targets[0].Entity = "" },
		"a role":         func(m *EvalManifest) { m.Trials[0].Targets[0].Role = EvalRoleRoot },
		"a target twice": func(m *EvalManifest) { m.Trials[0].Targets = slices.Repeat(m.Trials[0].Targets, 2) },
		"a control": func(m *EvalManifest) {
			m.Trials[0].Class, m.Trials[0].ExpectedSignature, m.Trials[0].TargetEntity = HealthyClass, "", ""
		},
		"a provider's name": func(m *EvalManifest) { m.Trials[0].Providers = []string{"Prometheus"} },
		"a provider twice":  func(m *EvalManifest) { m.Trials[0].Providers = []string{"prometheus", "prometheus"} },
		"an origin":         func(m *EvalManifest) { m.Trials[0].Origin = "guess" },
		"the first schema":  func(m *EvalManifest) { m.Schema = EvalManifestSchemaV1 },
	} {
		m := EvalManifest{Schema: EvalManifestSchema, Trials: []EvalTrial{detectionTrial("t")}}
		if err := m.Validate(); err != nil {
			t.Fatal(err)
		}
		if change(&m); m.Validate() == nil {
			t.Errorf("%s was not checked", name)
		}
	}
}

func TestReliabilityWords(t *testing.T) {
	trials := slices.Concat(trialsAt(0.9, ConfidenceHigh, 9, 10), trialsAt(0.5, ConfidenceMedium, 5, 10), trialsAt(0.1, ConfidenceLow, 6, 10))
	r := reliabilityOf(trials, slices.Concat(trials, trialsAt(0.1, ConfidenceLow, 0, 20)), 0)
	high, medium, low := r.Words[0], r.Words[1], r.Words[2]
	if !*high.TargetMet || *medium.TargetMet || low.TargetMet != nil || low.Target != 0 || *r.WordsOrdered {
		t.Fatalf("%+v", r)
	}
	if low.Trials != 10 || low.Listed != 30 || low.Matching != 6 || *low.MatchingShare != 0.2 {
		t.Fatalf("%+v", low)
	}
	if r = reliabilityOf(trials[:19], nil, 0); r.WordsOrdered != nil || r.Words[1].TargetMet != nil {
		t.Fatalf("one word measured: %+v", r)
	}
	if r = reliabilityOf(trials[:20], nil, 0); !*r.WordsOrdered {
		t.Fatalf("%+v", r)
	}
}

// What detection says it judged is what it judged, and when.
func TestJudgedSeconds(t *testing.T) {
	levels := []LoadLevel{{Start: detectStart, End: detectStart.Add(8 * time.Minute)}, {Start: detectStart.Add(9 * time.Minute), End: detectStart.Add(16 * time.Minute)}}
	at := func(minutes float64) time.Time { return detectStart.Add(time.Duration(minutes * float64(time.Minute))) }
	series := []Series{{ID: "transaction/a/p95_ms", Kind: SeriesLatency}, {ID: "transaction/b/p95_ms", Kind: SeriesLatency}, {ID: "monitor/x", Kind: SeriesProvider}, {ID: "monitor/y", Kind: SeriesProvider, Role: RoleContext}}
	var judged JudgedSeries
	judged.markSpan(ScopeTime, series[0].ID, at(2), at(8))
	judged.markSpan(ScopeTime, series[0].ID, at(9), at(16))
	judged.markSpan(ScopeTime, series[1].ID, at(2), at(4))
	judged.markSpan(ScopeLoad, series[0].ID, at(0), at(1))
	judged.markSpan(ScopeTime, series[2].ID, at(0), at(16))
	judged.markSpan(ScopeTime, series[3].ID, at(0), at(16))
	rows := judgedSeconds(series, judged, levels)
	if len(rows) != 3 {
		t.Fatalf("%+v", rows)
	}
	load, inRun, cause := rows[0], rows[1], rows[2]
	if load.Scope != ScopeLoad || load.Seconds != 60 || len(load.Slices) != 3 || inRun.Series != 2 || inRun.Seconds != 900 || cause.Role != RoleCause || cause.Seconds != 960 || cause.SliceSeconds != 20 || len(cause.Slices) != maxJudgedSlices {
		t.Fatalf("%+v", rows)
	}
	for minutes, want := range map[float64]float64{-1: 0, 1: 0, 3: 120, 3.1: 132, 8.5: 480, 10: 540, 30: 900} {
		if got := inRun.before(at(minutes)); math.Abs(got-want) > 0.01 {
			t.Errorf("before minute %v: %v, want %v", minutes, got, want)
		}
	}
}

// An analysis says how long it judged, and what its changed causes measure.
func TestAnalyzeRecordsWhatEvaluationNeeds(t *testing.T) {
	values := make([]float64, 60)
	for i := range values {
		values[i] = 40 + float64(i%3)
		if i >= 40 {
			values[i] += 50
		}
	}
	cause := detectSeries("monitor/prometheus/lab/cpu/1", values)
	cause.Kind, cause.Unit = SeriesProvider, "%"
	cause.Nodes = []string{EntityNodeID("prometheus", "orders")}
	a := Analyze(AnalysisInput{Detection: DetectionInput{Levels: oneLevel(60), Series: []Series{cause}}}, nil)
	if len(a.Anomalies) != 1 || !slices.Equal(a.Anomalies[0].Nodes, cause.Nodes) {
		t.Fatalf("%+v", a.Anomalies)
	}
	j := a.Detection.JudgedSeriesSeconds
	if len(j) != 1 || j[0].Role != RoleCause || j[0].Kind != SeriesProvider || j[0].Seconds <= 0 || j[0].Seconds >= 60*detectBucket.Seconds() {
		t.Fatalf("%+v", j)
	}
	// One that judged nothing says so, unlike an older one.
	if raw, _ := json.Marshal(Analyze(AnalysisInput{}, nil).Detection); !strings.Contains(string(raw), `"judged_series_seconds":[]`) {
		t.Fatalf("%s", raw)
	}
}

// Every onset has the time it was found in under it: events are judged from
// before the first load level, and count there as they do later.
func TestEventsBeforeTheFirstLevelAreJudgedTime(t *testing.T) {
	const early = 5
	control := EvalTrial{ID: "ok", Seed: "ok", Class: HealthyClass, Assessment: "ok.json"}
	score := func(lead time.Duration, minutes ...int) (Assessment, OnsetRate) {
		t.Helper()
		// One bucket a minute, from five minutes before a ten-minute level on.
		alerts := Series{ID: "event/prometheus/alert", Kind: SeriesEvent, Events: EventsRare, Unit: SeriesUnitEvents, Bucket: time.Minute}
		for i := range early + 10 {
			value := 0.0
			if slices.Contains(minutes, i-early) {
				value = 1
			}
			alerts.Points = append(alerts.Points, SeriesPoint{At: detectStart.Add(time.Duration(i-early) * time.Minute), Value: value, Valid: true})
		}
		level := []LoadLevel{{Start: detectStart, End: detectStart.Add(10 * time.Minute)}}
		params := DefaultParams
		params.LeadMargin = lead
		a := AnalyzeWith(AnalysisInput{Detection: DetectionInput{Levels: level, Series: []Series{alerts}}}, params, nil)
		scores, err := ScoreEvaluation(EvalManifest{Schema: EvalManifestSchema, Trials: []EvalTrial{control}}, map[string]Assessment{"ok": a}, SplitAll)
		if err != nil || scores.FalseOnsets.All == nil {
			t.Fatalf("%v %+v", err, scores.FalseOnsets)
		}
		return a, *scores.FalseOnsets.All
	}
	for name, tc := range map[string]struct {
		minutes []int
		onsets  int
	}{
		"none":                          {nil, 0},
		"one before the level":          {[]int{-3}, 1},
		"one in it":                     {[]int{4}, 1},
		"one before and one in it":      {[]int{-4, 5}, 2},
		"a habit begun before it":       {[]int{-4, 1, 6}, 2},
		"the first minute that is read": {[]int{-5}, 1},
	} {
		for _, lead := range []time.Duration{2 * time.Minute, LeadMargin, 10 * time.Minute} {
			a, got := score(lead, tc.minutes...)
			// The lead margin decides what is a cause, and nothing here.
			if got.Onsets != tc.onsets || got.SeriesHours != 0.25 {
				t.Errorf("%s, lead %s: %+v, want %d onsets in 0.25 h", name, lead, got, tc.onsets)
			}
			if j := a.Detection.JudgedSeriesSeconds; len(j) != 1 || !j[0].From.Equal(detectStart.Add(-early*time.Minute)) || j[0].before(detectStart) != 300 {
				t.Errorf("%s: %+v", name, j)
			}
		}
	}
}

// What was cut away is not known to be right: it is left out where only what is
// listed would count, and the corpus is not ready.
func TestCutHypothesesAreNotTakenForNone(t *testing.T) {
	start := detectStart
	two := []EvalSignature{{Signature: "database_wait", Role: EvalRoleRoot}, {Signature: "retries", Role: EvalRoleConsequence}}
	for name, tc := range map[string]struct {
		cut        int
		listed     []string
		confidence string
		high       *Rate
		met        bool
	}{
		"whole and right":         {0, []string{"database_wait"}, ConfidenceHigh, optionalRate(0, 2), true},
		"whole and wrong":         {0, []string{"database_wait", "rebalance"}, ConfidenceHigh, optionalRate(1, 2), false},
		"cut, nothing wrong seen": {3, []string{"database_wait"}, ConfidenceHigh, optionalRate(0, 1), false},
		"cut, and one is wrong":   {3, []string{"rebalance"}, ConfidenceHigh, optionalRate(1, 2), false},
		"cut to nothing":          {1, nil, "", optionalRate(0, 1), false},
	} {
		manifest := EvalManifest{Schema: EvalManifestSchema, Trials: []EvalTrial{
			{ID: "t", Seed: "t", Class: "lock", FaultStart: &start, Assessment: "t.json", ExpectedSignatures: two},
			{ID: "ok", Seed: "ok", Class: HealthyClass, Assessment: "ok.json"}}}
		a := evalAssessment(start, tc.confidence, tc.listed...)
		a.HypothesesCut = tc.cut
		scores, err := ScoreEvaluation(manifest, map[string]Assessment{"t": a, "ok": evalAssessment(start, "")}, SplitAll)
		if err != nil {
			t.Fatal(err)
		}
		cut := min(tc.cut, 1)
		bar := scores.Bars[2]
		if *scores.UnsupportedHighConfidence != *tc.high || bar.Name != "unsupported_high_confidence" || bar.Met != tc.met || scores.HypothesesCut != cut || scores.MultiFault.SecondaryTrials != 1-cut {
			t.Errorf("%s: %+v %+v %+v", name, scores.UnsupportedHighConfidence, bar, scores.MultiFault)
		}
		if said := slices.ContainsFunc(scores.Gaps, func(gap string) bool { return strings.Contains(gap, "1 of 2 trials lost hypotheses") }); said != (cut == 1) {
			t.Errorf("%s: %q", name, scores.Gaps)
		}
	}
}
