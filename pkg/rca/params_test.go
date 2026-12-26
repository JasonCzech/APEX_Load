package rca

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"math/rand"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/rca/internal/constcheck"
	"github.com/jasonczech/apexload/pkg/rca/signatures"
)

// goldenInputs are runs that between them reach every stage a parameter decides:
// onsets, chance, generators, events, states, bends, chains and a baseline.
func goldenInputs(t *testing.T) map[string]AnalysisInput {
	t.Helper()
	ports := newGeneratorRun(1, 1200, "gen-1", "gen-2")
	ports.use("gen-1", "ephemeral_port_pct", step(20, 95, 1140), setPorts)
	ports.use("gen-2", "cpu_pct", step(40, 91, 1150), setCPU)
	ports.cpu(step(30, 92, 1170))

	noisyPool := stateSeries(signatures.KindPool, "%", 100, func(i int) float64 { return min(100, byLevel(20, 40, 60, 101, 101)(i)) })
	bend := stateRun(byLevel(100, 102, 104, 300, 500), TargetFail, stairs(10, 20, 30, 40, 50), noisyPool,
		stateSeries(signatures.KindThreadQueue, "count", 0, byLevel(10, 10, 10, 60, 110)))

	full := stateRun(wobbling(900), TargetFail, oneLevel(stateBuckets), stateSeries(signatures.KindCPU, "%", 100, wobbling(99)))

	alerts := stateSeries(signatures.KindProviderEvent, SeriesUnitEvents, 0, func(i int) float64 {
		if i == 1 || i == stateBuckets/2-2 {
			return 1
		}
		return 0
	})
	alerts.ID, alerts.Kind, alerts.Events, alerts.Observation = "event/prometheus/alert", SeriesEvent, EventsRare, ObservationInterval
	busy := func(low, high float64) func(int) float64 {
		return func(i int) float64 { return step(low, high, stateBuckets/2)(i) + wobbling(0)(i) }
	}
	events := stateRun(busy(100, 400), TargetFail, oneLevel(stateBuckets), alerts,
		stateSeries(signatures.KindCPU, "%", 100, busy(40, 97)), stateSeries(signatures.KindMemory, "%", 100, busy(40, 60)))

	rng := rand.New(rand.NewSource(7))
	calls := AnalysisInput{Validity: validityRun(callsSeconds), Graph: GraphInput{Calls: []GraphCall{call("checkout", "POST /pay", "payments"), call("checkout", "GET /cart", "cart")}},
		Detection: DetectionInput{Levels: secondLevels(), Series: []Series{symptomP95(rng, "checkout", 300, 900), serverTime(rng, "http:payments", 20, 600), serverTime(rng, "http:cart", 20, 21)}}}

	chance := DetectionInput{Levels: oneLevel(360), Series: append(familySeries("transaction/t", RoleSymptom, 0, 60, 0), familySeries("monitor/m", RoleCause, 3, 60, 40)...)}
	baseline := &DetectionBaseline{Levels: oneLevel(360), Qualification: BaselineQualified, Series: familySeries("transaction/t", RoleSymptom, 0, 60, 0)}
	compared := chance
	compared.Baseline = baseline
	compared.Series = append([]Series{detectSeries("transaction/slow/p95_ms", stepped(rng, 360, 180, 100, 180, 4))}, chance.Series...)
	return map[string]AnalysisInput{
		"generators": ports.input(), "bend": bend, "held": full, "events": events, "calls": calls,
		"chance": {Validity: validityRun(20), Detection: chance}, "baseline": {Validity: validityRun(20), Detection: compared},
	}
}

type goldenAssessments struct {
	Engine      string            `json:"engine"`
	Assessments map[string]string `json:"assessments"`
	// Says is what each concludes, for a review to see what a version changed.
	Says map[string][]string `json:"says"`
}

func assessmentSays(a Assessment) []string {
	says := []string{fmt.Sprintf("%s, %s", a.Outcome, a.Validity.Verdict)}
	for _, h := range a.Hypotheses {
		says = append(says, fmt.Sprintf("#%d %s %s %.2f %s", h.Rank, h.Signature, h.Confidence, h.Score, strings.Join(h.Nodes, " ")))
	}
	for _, x := range a.Anomalies {
		says = append(says, fmt.Sprintf("%s %s %s %s to %s", x.Series, x.Scope, x.Direction, x.Onset.UTC().Format(time.TimeOnly), x.End.UTC().Format(time.TimeOnly)))
	}
	return says
}

// steadyDigest is of a JSON document with its numbers to six digits: how an
// architecture fuses a multiplication and an addition moves the last few.
func steadyDigest(t *testing.T, document []byte) string {
	t.Helper()
	decoder := json.NewDecoder(bytes.NewReader(document))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		t.Fatal(err)
	}
	var steady func(any) any
	steady = func(v any) any {
		switch v := v.(type) {
		case map[string]any:
			for k := range v {
				v[k] = steady(v[k])
			}
		case []any:
			for i := range v {
				v[i] = steady(v[i])
			}
		case json.Number:
			f, _ := v.Float64()
			if f < 1e-9 && f > -1e-9 {
				f = 0
			}
			return strconv.FormatFloat(f, 'g', 6, 64)
		}
		return v
	}
	body, _ := json.Marshal(steady(value))
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:8])
}

// The assessments of one engine version never change: a stored one answers for a
// new one. The file was first written before the parameters became values an
// analysis is given, so it also shows that DefaultParams are what was built in.
// After a change that raises the engine version, write it again, and review what
// changed in what the assessments say, with
//
//	APEXLOAD_RCA_GOLDEN=write go test ./pkg/rca -run TestAssessmentsOfAnEngineVersionStay
func TestAssessmentsOfAnEngineVersionStay(t *testing.T) {
	path := filepath.Join("testdata", "assessments.golden.json")
	got := goldenAssessments{Engine: EngineVersion(), Assessments: map[string]string{}, Says: map[string][]string{}}
	for name, input := range goldenInputs(t) {
		assessment := Analyze(input, NewBudgeter(DefaultBudget, nil, nil))
		got.Says[name] = assessmentSays(assessment)
		body, err := json.Marshal(assessment)
		if err != nil {
			t.Fatal(err)
		}
		got.Assessments[name] = steadyDigest(t, body)
	}
	if os.Getenv("APEXLOAD_RCA_GOLDEN") == "write" {
		body, _ := json.MarshalIndent(got, "", "  ")
		if err := os.WriteFile(path, append(body, '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var want goldenAssessments
	if err := json.Unmarshal(data, &want); err != nil {
		t.Fatal(err)
	}
	if got.Engine != want.Engine {
		t.Fatalf("the engine is %s and the file is of %s: write it again (see the comment)", got.Engine, want.Engine)
	}
	if !maps.Equal(got.Assessments, want.Assessments) {
		t.Fatalf("this engine version's assessments changed: raise the version of what changed, or undo it\n got %v\nwant %v", got.Assessments, want.Assessments)
	}
	if !maps.EqualFunc(got.Says, want.Says, slices.Equal) {
		t.Fatalf("the file does not say what this engine version concludes: write it again (see the comment)\n got %q\nwant %q", got.Says, want.Says)
	}
}

// One input is assessed alike every time, to the last digit and in one order: a map
// that is walked as it comes would show here.
func TestAnAssessmentIsTheSameEachTime(t *testing.T) {
	for name, input := range goldenInputs(t) {
		var first []byte
		for range 5 {
			body, err := json.Marshal(Analyze(input, NewBudgeter(DefaultBudget, nil, nil)))
			if err != nil {
				t.Fatal(err)
			}
			if first == nil {
				first = body
			} else if !bytes.Equal(body, first) {
				t.Errorf("%s: two analyses of the same evidence differ", name)
				break
			}
		}
	}
	key := WorkloadKey{Version: WorkloadKeyVersion, Groups: map[string]WorkloadGroup{}}
	for i := range 12 {
		key.Groups[fmt.Sprint("g", i)] = WorkloadGroup{Unit: LoadUnitRate, Levels: []float64{.1 + float64(i)/7}}
	}
	mix := key.Mix()
	for range 50 {
		if !maps.Equal(key.Mix(), mix) {
			t.Fatal("the mix of one workload differs")
		}
	}
}

// Two kinds at their limit on what the symptom depends on are told in one order, of a
// breach that was there throughout and of a change that something else explains.
func TestTheStatesOfSeveralKindsKeepTheirOrder(t *testing.T) {
	pressed := func(kind string) Series { return stateSeries(kind, "%", 100, wobbling(99)) }
	from := func(at int, before, after float64) func(int) float64 {
		return func(i int) float64 {
			if i < at {
				return wobbling(before)(i)
			}
			return wobbling(after)(i)
		}
	}
	elsewhere := stateSeries(signatures.KindCPU, "%", 100, from(stateBuckets/2, 20, 95))
	elsewhere.ID, elsewhere.Nodes = "monitor/prometheus/other/cpu/2", []string{SourceNodeID("other")}
	elsewhere.Measured = &Measured{Source: "other", Metric: signatures.KindCPU, Unit: "%"}
	for name, tc := range map[string]struct {
		latency   func(int) float64
		monitored []Series
		cited     int // references of the first hypothesis
	}{
		"throughout": {wobbling(900), []Series{pressed(signatures.KindCPU), pressed(signatures.KindMemory), pressed(signatures.KindPool)}, 1},
		"a change":   {from(stateBuckets/2, 300, 900), []Series{pressed(signatures.KindCPU), pressed(signatures.KindMemory), elsewhere}, 2},
	} {
		var want []string
		for range 20 {
			a := Analyze(stateRun(tc.latency, TargetFail, oneLevel(stateBuckets), tc.monitored...), nil)
			var got []string
			for _, h := range a.Hypotheses {
				if h.FalsificationResult != nil {
					got = append(got, h.FalsificationResult.References...)
				}
				for _, ref := range h.Supporting {
					got = append(got, ref.ID)
				}
			}
			if want == nil {
				want = got
				if h := hypothesisFor(a.Hypotheses, signatures.ResourcePressure.Name); h == nil || h.FalsificationResult == nil || len(h.FalsificationResult.References) < tc.cited {
					t.Errorf("%s: this shows nothing: %+v", name, h)
				}
			}
			if !slices.Equal(got, want) {
				t.Fatalf("%s: %v, then %v", name, want, got)
			}
		}
	}
}

// A number that shapes an assessment and is not in the fingerprint can change
// while the engine keeps its name, so stored assessments would answer for new ones.
func TestEveryNumberIsInTheFingerprint(t *testing.T) {
	apart := map[string]string{
		"BarFalseAttribution": "evaluation", "BarTop1": "evaluation", "BarTop3": "evaluation", "CalibrationPercent": "evaluation", "MinFaultClasses": "evaluation",
		"MinFieldReviewers": "evaluation", "MinHealthyControls": "evaluation", "MinTrialsPerClass": "evaluation", "OnsetTolerance": "evaluation",
		"ReliabilityBins": "evaluation", "TargetHighPrecision": "evaluation", "TargetMediumPrecision": "evaluation",
		"ConfidenceRidge": "fits the confidence model, which names itself", "TierHighLow": "fits the confidence model, which names itself",
		"TierMediumLow": "fits the confidence model, which names itself", "MinWordTrials": "checks the confidence model, which names itself",
		"WorkloadKeyVersion": "is in the workload key itself",
		"attributionMade":    "names a case", "placeIsService": "names a case", "notTied": "names a case", "noDifference": "names a case", "noPlace": "names a case",
	}
	missing := constcheck.Missing(t, ".", "ScoringFingerprint", "DefaultParams")
	for _, name := range missing {
		if apart[name] == "" {
			t.Errorf("%s is in no fingerprint", name)
		}
	}
	for name := range apart {
		if !slices.Contains(missing, name) {
			t.Errorf("%s needs no reason to be left out", name)
		}
	}
}

// Every value of Params is read where DefaultParams hold it, so one that is
// changed changes the engine's name and something of an assessment.
func TestAnalyzeWithFollowsItsParams(t *testing.T) {
	inputs := goldenInputs(t)
	with := func(change func(*Params)) Params {
		p := DefaultParams
		change(&p)
		return p
	}
	for name, tc := range map[string]struct {
		input  string
		params Params
	}{
		"alarm threshold":  {"baseline", with(func(p *Params) { p.Detect.H = 5 })},
		"floors":           {"generators", with(func(p *Params) { p.Detect.RelativeFloor *= 4 })},
		"validity":         {"generators", with(func(p *Params) { p.Validity.PortPct = 99 })},
		"signature weight": {"calls", with(func(p *Params) { p.Signatures.ZCap = 200 })},
		"state weight":     {"held", with(func(p *Params) { p.Signatures.State = 0.5 })},
		"lead margin":      {"generators", with(func(p *Params) { p.LeadMargin = 10 * time.Second })},
		"knee ratio":       {"bend", with(func(p *Params) { p.KneeSlopeRatio = 1000 })},
	} {
		t.Run(name, func(t *testing.T) {
			got, _ := json.Marshal(AnalyzeWith(inputs[tc.input], tc.params, NewBudgeter(DefaultBudget, nil, nil)))
			usual, _ := json.Marshal(Analyze(inputs[tc.input], NewBudgeter(DefaultBudget, nil, nil)))
			// What the assessment says it used is no effect of it.
			if tc.params.Detect != DefaultDetectParams || tc.params.Validity != DefaultValidityRules {
				got, usual = withoutParams(t, got), withoutParams(t, usual)
			}
			if bytes.Equal(got, usual) {
				t.Error("the assessment is that of the defaults")
			}
			if tc.params.ScoringFingerprint() == ScoringFingerprint() {
				t.Error("so is the engine's name")
			}
		})
	}
}

// Each value of Params alone changes the engine's name: one added to a struct and
// kept out of the fingerprint fails here.
func TestEveryParamIsInTheFingerprint(t *testing.T) {
	usual := ScoringFingerprint()
	changed := 0
	var walk func(name string, at func(*Params) reflect.Value)
	walk = func(name string, at func(*Params) reflect.Value) {
		p := DefaultParams
		switch v := at(&p); v.Kind() {
		case reflect.Struct:
			for i := range v.NumField() {
				if v.Type().Field(i).IsExported() {
					walk(name+"."+v.Type().Field(i).Name, func(p *Params) reflect.Value { return at(p).Field(i) })
				}
			}
			return
		case reflect.Float64:
			v.SetFloat(v.Float() + 0.125)
		case reflect.Int, reflect.Int64:
			v.SetInt(v.Int() + 1)
		case reflect.String:
			v.SetString(v.String() + "x")
		case reflect.Bool:
			v.SetBool(!v.Bool())
		default:
			t.Fatalf("%s is a %s: say how to change it", name, v.Kind())
		}
		changed++
		if p.ScoringFingerprint() == usual {
			t.Errorf("%s is not in the fingerprint", name)
		}
	}
	walk("Params", func(p *Params) reflect.Value { return reflect.ValueOf(p).Elem() })
	if changed < 60 {
		t.Fatalf("only %d values were changed", changed)
	}
}

func withoutParams(t *testing.T, body []byte) []byte {
	t.Helper()
	var a Assessment
	if err := json.Unmarshal(body, &a); err != nil {
		t.Fatal(err)
	}
	a.Detection.Params, a.Validity.Rules, a.Detection.Tests, a.Limitations = DetectParams{}, ValidityRules{}, nil, nil
	body, _ = json.Marshal(a)
	return body
}

func TestNullTableGoesWithItsParams(t *testing.T) {
	p := DefaultParams
	p.Detect.H = 5
	if p.ChanceKnown() || !DefaultParams.ChanceKnown() {
		t.Fatal("the embedded table is of the default alarm threshold only")
	}
	if _, err := p.WithNullTable(nullTableFile); err == nil {
		t.Fatal("a table of another alarm threshold was taken")
	}
	table := *nullScores()
	table.Params = nullParams(p.Detect)
	body, _ := json.Marshal(table)
	tuned, err := p.WithNullTable(body)
	if err != nil || !tuned.ChanceKnown() || tuned.ScoringFingerprint() == p.ScoringFingerprint() {
		t.Fatal(err)
	}
	a := AnalyzeWith(goldenInputs(t)["chance"], tuned, nil)
	if len(a.Detection.Tests) == 0 || hasLimitation(a.Limitations, LimitationFDRNotApplied) {
		t.Fatalf("%+v", a.Limitations)
	}
}
