package rca

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/rca/signatures"
)

const deviceCrashSeries = "device/Pixel 8/app_crashes"

// deviceCrashes is a device's crashes per bucket: one at each index given.
func deviceCrashes(n int, at ...int) Series {
	values := make([]float64, n)
	for _, i := range at {
		values[i]++
	}
	s := detectSeries(deviceCrashSeries, values)
	s.Kind, s.Measures, s.Unit = SeriesDevice, signatures.KindAppCrash, SeriesUnitEvents
	return s
}

// Every burst of crashes is an onset, the quiet buckets after it a fresh
// baseline: a crash, a quiet spell and a second crash are two anomalies.
func TestDeviceCrashEventsAreOnsets(t *testing.T) {
	series := deviceCrashes(60, 5, 30, 31)
	anomalies, detection, _ := Detect(DetectionInput{Levels: oneLevel(60), Series: []Series{series}}, DefaultDetectParams, NewBudgeter(DefaultBudget, nil, nil))
	if len(anomalies) != 2 || !detection.Judged.Judged(ScopeTime, deviceCrashSeries) {
		t.Fatalf("anomalies %+v", anomalies)
	}
	first, second := anomalies[0], anomalies[1]
	if !first.Onset.Equal(detectStart.Add(5*detectBucket)) || !first.Recovered || first.Effect != 1 || first.Direction != DirectionIncrease || first.PeakZ != 1/DefaultDetectParams.EventFloor {
		t.Fatalf("first %+v", first)
	}
	if !second.Onset.Equal(detectStart.Add(30*detectBucket)) || !second.End.Equal(detectStart.Add(32*detectBucket)) || second.Effect != 2 {
		t.Fatalf("second %+v", second)
	}
	// A run without a crash judges the series and finds nothing.
	anomalies, detection, _ = Detect(DetectionInput{Levels: oneLevel(60), Series: []Series{deviceCrashes(60)}}, DefaultDetectParams, NewBudgeter(DefaultBudget, nil, nil))
	if len(anomalies) != 0 || !detection.Judged.Judged(ScopeTime, deviceCrashSeries) {
		t.Fatalf("a quiet device: %+v", anomalies)
	}
}

// A crash, a quiet spell longer than the lead margin, then a second crash
// with an error symptom: the second burst, inside the symptom's window,
// supports device_app_crash; flat zeros there contradict it; a backend counter the classifier calls a crash
// is no evidence.
func TestDeviceAppCrashSupportedByALaterBurst(t *testing.T) {
	errorsSeries := "transaction/Search/error_rate"
	symptom := Anomaly{ID: "symptom", Series: errorsSeries, Onset: detectStart.Add(60 * detectBucket), End: detectStart.Add(100 * detectBucket), OnsetUncertainty: detectBucket,
		Scope: ScopeTime, Direction: DirectionIncrease, PeakZ: 12, Evidence: []EvidenceRef{{ID: "e-symptom", Kind: "interval"}}}
	crashes := deviceCrashes(100, 5, 64)
	found, _, _ := Detect(DetectionInput{Levels: oneLevel(100), Series: []Series{crashes}}, DefaultDetectParams, NewBudgeter(DefaultBudget, nil, nil))
	if len(found) != 2 {
		t.Fatalf("crash anomalies %+v", found)
	}
	series := []Series{{ID: errorsSeries, Kind: SeriesErrorRate}, crashes}
	hypotheses, outcome, _ := Hypothesize(append([]Anomaly{symptom}, found...), series, allJudged(series), Graph{}, oneLevel(100), DefaultDetectParams)
	if h := hypothesisFor(hypotheses, "device_app_crash"); outcome != OutcomeSupported || h == nil {
		t.Fatalf("%s %+v", outcome, hypotheses)
	}
	// No crash in the window: the measured series contradicts.
	quiet := deviceCrashes(100, 5)
	series[1] = quiet
	found, _, _ = Detect(DetectionInput{Levels: oneLevel(100), Series: []Series{quiet}}, DefaultDetectParams, NewBudgeter(DefaultBudget, nil, nil))
	if hypotheses, _, _ := Hypothesize(append([]Anomaly{symptom}, found...), series, allJudged(series), Graph{}, oneLevel(100), DefaultDetectParams); hypothesisFor(hypotheses, "device_app_crash") != nil {
		t.Fatalf("supported without a crash in the window: %+v", hypotheses)
	}
	// That none was counted contradicts it, unless one may have gone unseen.
	for unseen, want := range map[bool]string{false: signatures.Contradicted, true: signatures.MissingEvidence} {
		none := deviceCrashes(100)
		none.SilenceUnproven = unseen
		series[1] = none
		_, verdicts, _, _ := hypothesize([]Anomaly{symptom}, series, allJudged(series), Graph{}, oneLevel(100), DefaultParams, nil, nil, nil, runStates{})
		if v := deviceVerdict(verdicts[0], "device_app_crash"); v.Verdict != want {
			t.Fatalf("unseen %v: %+v", unseen, v)
		}
	}
	// A backend crash counter rising with the symptom is not a device's.
	backend := Anomaly{ID: "backend", Series: "monitor/prometheus/worker_crashes", Onset: symptom.Onset.Add(-time.Minute), End: symptom.End, OnsetUncertainty: detectBucket,
		Scope: ScopeTime, Direction: DirectionIncrease, PeakZ: 9, Evidence: []EvidenceRef{{ID: "e-backend", Kind: "monitor_series"}}}
	series = []Series{{ID: errorsSeries, Kind: SeriesErrorRate}, {ID: backend.Series, Kind: SeriesProvider, Measures: signatures.KindAppCrash}}
	if hypotheses, _, _ := Hypothesize([]Anomaly{symptom, backend}, series, allJudged(series), Graph{}, oneLevel(100), DefaultDetectParams); hypothesisFor(hypotheses, "device_app_crash") != nil {
		t.Fatalf("a backend counter supported device_app_crash: %+v", hypotheses)
	}
}

// Twenty devices with many crash bursts each, and a moderate latency
// symptom: device anomalies rank after the primary series under the anomaly
// cap, so the symptom is kept, and the hypotheses exist.
func TestDeviceCrashFloodKeepsSymptoms(t *testing.T) {
	latency := detectSeries(symptomSeries, append(steady(60), make([]float64, 40)...))
	for i := 60; i < 100; i++ {
		latency.Points[i].Value = 260 + float64(i%2)*10
	}
	series := []Series{latency}
	for d := range 20 {
		var at []int
		for i := 0; i < 100; i += 3 {
			at = append(at, i)
		}
		s := deviceCrashes(100, at...)
		s.ID = fmt.Sprintf("device/Phone %02d/app_crashes", d)
		// Two more crashes just before the symptom: the strongest burst.
		s.Points[57].Value += 2
		series = append(series, s)
	}
	params := DefaultDetectParams
	params.MaxAnomalies = 40
	anomalies, _, limitations := Detect(DetectionInput{Levels: oneLevel(100), Series: series}, params, NewBudgeter(DefaultBudget, nil, nil))
	if !hasLimitation(limitations, LimitationAnomaliesTruncated) {
		t.Fatalf("not truncated: %d anomalies", len(anomalies))
	}
	symptomKept := false
	for _, a := range anomalies {
		symptomKept = symptomKept || a.Series == symptomSeries
	}
	if !symptomKept {
		t.Fatalf("the symptom was pushed out: %d anomalies", len(anomalies))
	}
	hypotheses, outcome, _ := Hypothesize(anomalies, series, allJudged(series), Graph{}, oneLevel(100), params)
	h := hypothesisFor(hypotheses, "device_app_crash")
	if outcome != OutcomeSupported || h == nil {
		t.Fatalf("%s %+v", outcome, hypotheses)
	}
	// One observation per device series, however many bursts it had.
	if len(h.Chain) > 20 {
		t.Fatalf("%d chain steps for 20 devices", len(h.Chain))
	}
}

// Crashes a backend outage caused follow the symptom's onset: weak evidence
// that never outranks the backend cause, and says why.
func TestCrashesAfterABackendOutageDoNotOutrankIt(t *testing.T) {
	anomalies, series, graph := hypothesisFixture(8*time.Minute, 10*time.Second, true)
	crash := Anomaly{ID: "crash", Series: deviceCrashSeries, Onset: detectStart.Add(11 * time.Minute), End: detectStart.Add(11*time.Minute + detectBucket), OnsetUncertainty: detectBucket,
		Scope: ScopeTime, Direction: DirectionIncrease, PeakZ: 30, Evidence: []EvidenceRef{{ID: "e-crash", Kind: "interval"}}}
	series = append(series, deviceCrashes(120))
	hypotheses, _, _ := Hypothesize(append(anomalies, crash), series, allJudged(series), graph, oneLevel(200), DefaultDetectParams)
	pressure, device := hypothesisFor(hypotheses, "resource_pressure"), hypothesisFor(hypotheses, "device_app_crash")
	if pressure == nil || pressure.Rank != 1 {
		t.Fatalf("%+v", hypotheses)
	}
	if device == nil || device.Score >= pressure.Score || device.Chain[0].Relation != signatures.Follows ||
		!strings.Contains(strings.Join(device.ConfidenceReasons, " "), "already under way") ||
		strings.Contains(strings.Join(device.ConfidenceReasons, " "), "order is unknown") {
		t.Fatalf("device %+v", device)
	}
}

// A soak with twenty crash bursts on one device: every burst is kept, so a
// symptom late in the run finds the crash in its window and the signature
// supports it (a per-series cap kept only the first ten, and the late
// symptom then read the series as "stayed within its baseline").
func TestDeviceCrashSoakSupportsLaterSymptoms(t *testing.T) {
	var at []int
	for i := 0; i < 200; i += 10 {
		at = append(at, i)
	}
	crashes := deviceCrashes(200, at...)
	found, _, _ := Detect(DetectionInput{Levels: oneLevel(200), Series: []Series{crashes}}, DefaultDetectParams, NewBudgeter(DefaultBudget, nil, nil))
	if len(found) != 20 {
		t.Fatalf("%d crash anomalies, want 20", len(found))
	}
	errorsSeries := "transaction/Search/error_rate"
	series := []Series{{ID: errorsSeries, Kind: SeriesErrorRate}, crashes}
	for _, onset := range []int{31, 181} {
		symptom := Anomaly{ID: fmt.Sprintf("symptom-%d", onset), Series: errorsSeries, Onset: detectStart.Add(time.Duration(onset) * detectBucket), End: detectStart.Add(time.Duration(onset+9) * detectBucket),
			OnsetUncertainty: detectBucket, Scope: ScopeTime, Direction: DirectionIncrease, PeakZ: 12, Evidence: []EvidenceRef{{ID: "e-symptom", Kind: "interval"}}}
		hypotheses, outcome, _ := Hypothesize(append([]Anomaly{symptom}, found...), series, allJudged(series), Graph{}, oneLevel(200), DefaultDetectParams)
		h := hypothesisFor(hypotheses, "device_app_crash")
		if outcome != OutcomeSupported || h == nil {
			t.Fatalf("symptom at bucket %d: %s %+v", onset, outcome, hypotheses)
		}
		if strings.Contains(strings.Join(h.ConfidenceReasons, " "), "stayed within its baseline") {
			t.Fatalf("symptom at bucket %d: %v", onset, h.ConfidenceReasons)
		}
	}
}

// Eight devices crash after a backend outage's onset: their weak support
// adds up to no more than one unordered observation, so the backend cause
// still ranks first, and evidence that all came after the onset is Low.
func TestCrashesOnEightDevicesAfterABackendOutage(t *testing.T) {
	anomalies, series, graph := hypothesisFixture(8*time.Minute, 10*time.Second, true)
	for d := range 8 {
		id := fmt.Sprintf("device/Phone %d/app_crashes", d)
		crashes := deviceCrashes(120)
		crashes.ID = id
		series = append(series, crashes)
		anomalies = append(anomalies, Anomaly{ID: fmt.Sprintf("crash-%d", d), Series: id, Onset: detectStart.Add(11 * time.Minute), End: detectStart.Add(11*time.Minute + detectBucket),
			OnsetUncertainty: detectBucket, Scope: ScopeTime, Direction: DirectionIncrease, PeakZ: 30, Evidence: []EvidenceRef{{ID: fmt.Sprintf("e-crash-%d", d), Kind: "interval"}}})
	}
	hypotheses, _, _ := Hypothesize(anomalies, series, allJudged(series), graph, oneLevel(200), DefaultDetectParams)
	pressure, device := hypothesisFor(hypotheses, "resource_pressure"), hypothesisFor(hypotheses, "device_app_crash")
	if pressure == nil || pressure.Rank != 1 {
		t.Fatalf("%+v", hypotheses)
	}
	if device == nil || device.Score >= pressure.Score || device.Confidence != ConfidenceLow || len(device.Chain) != 8 {
		t.Fatalf("device %+v", device)
	}
	// The eight add no more than one unordered observation would.
	if limit := (1 + 20.0/20) * 0.5 * 0.6; device.Score > limit+1e-9 {
		t.Fatalf("score %v above one unordered observation's %v", device.Score, limit)
	}
}

// One device crashed before the symptom and three after it: the hypothesis
// scores the preceding burst's full weight plus the after-onset bursts'
// weak support capped at one unordered observation, and its confidence
// follows the preceding burst.
func TestDeviceCrashesBeforeAndAfterTheOnset(t *testing.T) {
	errorsSeries := "transaction/Search/error_rate"
	symptom := Anomaly{ID: "symptom", Series: errorsSeries, Onset: detectStart.Add(60 * detectBucket), End: detectStart.Add(100 * detectBucket), OnsetUncertainty: detectBucket,
		Scope: ScopeTime, Direction: DirectionIncrease, PeakZ: 12, Evidence: []EvidenceRef{{ID: "e-symptom", Kind: "interval"}}}
	series := []Series{{ID: errorsSeries, Kind: SeriesErrorRate}}
	anomalies := []Anomaly{symptom}
	for d, at := range []int{50, 70, 72, 75} {
		id := fmt.Sprintf("device/Phone %d/app_crashes", d)
		crashes := deviceCrashes(100, at)
		crashes.ID = id
		series = append(series, crashes)
		anomalies = append(anomalies, Anomaly{ID: fmt.Sprintf("crash-%d", d), Series: id, Onset: detectStart.Add(time.Duration(at) * detectBucket), End: detectStart.Add(time.Duration(at+1) * detectBucket),
			OnsetUncertainty: detectBucket, Scope: ScopeTime, Direction: DirectionIncrease, PeakZ: 30, Evidence: []EvidenceRef{{ID: fmt.Sprintf("e-crash-%d", d), Kind: "interval"}}})
	}
	hypotheses, _, _ := Hypothesize(anomalies, series, allJudged(series), Graph{}, oneLevel(100), DefaultDetectParams)
	h := hypothesisFor(hypotheses, "device_app_crash")
	if h == nil || len(h.Chain) != 4 {
		t.Fatalf("%+v", hypotheses)
	}
	// Unconnected, peak z at the cap: weight (1+1)*0.5 = 1 preceding; the
	// three after the onset add 3*0.3 = 0.9, capped at 1*0.6.
	if want := 1.0 + 0.6; math.Abs(h.Score-want) > 1e-9 {
		t.Fatalf("score %v, want %v", h.Score, want)
	}
	reasons := strings.Join(h.ConfidenceReasons, " ")
	if !strings.Contains(reasons, "began before the symptom") || strings.Contains(reasons, "while it was under way") {
		t.Fatalf("reasons %v", h.ConfidenceReasons)
	}
}

// Thirty devices with twenty crash bursts each, a primary anomaly early and
// symptoms late, under a small anomaly cap: the bursts each kept symptom's
// window needs are kept first, so the late symptoms are supported and
// never read a device as flat.
func TestDeviceCrashCapKeepsTheBurstsSymptomsNeed(t *testing.T) {
	const buckets = 400
	errors := detectSeries("transaction/Search/error_rate", steady(buckets))
	errors.Kind = SeriesErrorRate
	for i := 350; i < 380; i++ {
		errors.Points[i].Value = 300
	}
	latency := detectSeries(symptomSeries, steady(buckets))
	for i := 250; i < 280; i++ {
		latency.Points[i].Value = 300
	}
	series := []Series{errors, latency}
	for d := range 30 {
		var at []int
		for i := 0; i < buckets; i += 20 {
			at = append(at, i+d%7)
		}
		s := deviceCrashes(buckets, at...)
		s.ID = fmt.Sprintf("device/Phone %02d/app_crashes", d)
		// Strong early bursts that a strength-only fill would keep instead.
		s.Points[d%7].Value += 5
		s.Points[20+d%7].Value += 5
		series = append(series, s)
	}
	params := DefaultDetectParams
	params.MaxAnomalies = 40
	anomalies, detection, limitations := Detect(DetectionInput{Levels: oneLevel(buckets), Series: series}, params, NewBudgeter(DefaultBudget, nil, nil))
	if !hasLimitation(limitations, LimitationAnomaliesTruncated) {
		t.Fatalf("not truncated: %d anomalies", len(anomalies))
	}
	var symptoms, device []Anomaly
	for _, a := range anomalies {
		switch {
		case a.Series == symptomSeries || a.Series == errors.ID:
			symptoms = append(symptoms, a)
		case strings.HasPrefix(a.Series, SeriesDevice+"/"):
			device = append(device, a)
		}
	}
	if len(symptoms) < 2 || len(device) == 0 {
		t.Fatalf("%d symptoms, %d bursts kept", len(symptoms), len(device))
	}
	// Each late symptom, judged on its own, is supported and reads no
	// device as flat.
	for _, symptom := range symptoms {
		hypotheses, outcome, _ := Hypothesize(append([]Anomaly{symptom}, device...), series, detection.Judged, Graph{}, oneLevel(buckets), params)
		h := hypothesisFor(hypotheses, "device_app_crash")
		if outcome != OutcomeSupported || h == nil {
			t.Fatalf("symptom %s at %s: %s %+v", symptom.Series, symptom.Onset, outcome, hypotheses)
		}
		if strings.Contains(strings.Join(h.ConfidenceReasons, " "), "stayed within its baseline") {
			t.Fatalf("a device read as flat: %v", h.ConfidenceReasons)
		}
	}
	// A strength-only fill would have kept the strong early bursts instead.
	for _, a := range device {
		if a.Onset.Before(detectStart.Add(200 * detectBucket)) {
			t.Fatalf("an early burst took the room of a needed one: %s at %s", a.Series, a.Onset)
		}
	}
}

// An 8-hour soak in a crash loop (a crash every 100 s, 288 bursts on one
// device, all of the same strength) with late symptoms: the per-series
// bound keeps the bursts the symptoms need, so each is supported by a
// preceding burst, never missing evidence nor "under way"; the bursts it
// cut are spread over the run, and their time is unjudged.
func TestDeviceCrashLoopSoakKeepsTheBurstsSymptomsNeed(t *testing.T) {
	const buckets = 2880 // 8 hours of 10 s buckets
	var at []int
	for i := 0; i < buckets; i += 10 {
		at = append(at, i)
	}
	crashes := deviceCrashes(buckets, at...)
	errors := detectSeries("transaction/Search/error_rate", steady(buckets))
	errors.Kind = SeriesErrorRate
	for i := 2605; i < 2640; i++ {
		errors.Points[i].Value = 300
	}
	latency := detectSeries(symptomSeries, steady(buckets))
	for i := 2805; i < 2840; i++ {
		latency.Points[i].Value = 300
	}
	series := []Series{errors, latency, crashes}
	anomalies, detection, limitations := Detect(DetectionInput{Levels: oneLevel(buckets), Series: series}, DefaultDetectParams, NewBudgeter(DefaultBudget, nil, nil))
	var symptoms, bursts []Anomaly
	for _, a := range anomalies {
		if a.Series == deviceCrashSeries {
			bursts = append(bursts, a)
		} else if a.Series == errors.ID || a.Series == latency.ID {
			symptoms = append(symptoms, a)
		}
	}
	if len(bursts) > maxDeviceBursts+2+len(symptoms) || len(bursts) < maxDeviceBursts || !hasLimitation(limitations, LimitationAnomaliesTruncated) || len(symptoms) < 2 {
		t.Fatalf("%d bursts kept, %d symptoms", len(bursts), len(symptoms))
	}
	// The cut bursts are spread: some early time and some late time is
	// unjudged, not one block.
	early, late := 0, 0
	for i := 0; i < buckets; i += 10 {
		from := detectStart.Add(time.Duration(i) * detectBucket)
		if !detection.Judged.JudgedOver(ScopeTime, deviceCrashSeries, from, from) {
			if i < buckets/2 {
				early++
			} else {
				late++
			}
		}
	}
	if early == 0 || late == 0 {
		t.Fatalf("cut bursts early %d, late %d", early, late)
	}
	for _, symptom := range symptoms {
		hypotheses, outcome, _ := Hypothesize(append([]Anomaly{symptom}, bursts...), series, detection.Judged, Graph{}, oneLevel(buckets), DefaultDetectParams)
		h := hypothesisFor(hypotheses, "device_app_crash")
		if outcome != OutcomeSupported || h == nil {
			t.Fatalf("symptom %s at %s: %s %+v", symptom.Series, symptom.Onset, outcome, hypotheses)
		}
		reasons := strings.Join(h.ConfidenceReasons, " ")
		if h.Chain[0].Relation != signatures.Precedes || strings.Contains(reasons, "under way") || strings.Contains(reasons, "stayed within its baseline") || strings.Contains(strings.Join(h.Limitations, " "), "app_crash") {
			t.Fatalf("symptom %s: %+v", symptom.Series, h)
		}
	}
}

// Under the anomaly cap, device room goes to symptoms' bursts first: a
// strong cause anomaly's burst does not take the only slot from a weaker
// symptom's.
func TestDeviceRoomGoesToSymptomsFirst(t *testing.T) {
	symptom := Anomaly{ID: "symptom", Series: symptomSeries, Onset: detectStart.Add(100 * detectBucket), End: detectStart.Add(110 * detectBucket), Scope: ScopeTime, Direction: DirectionIncrease, PeakZ: 5}
	cause := Anomaly{ID: "cpu", Series: cpuSeries, Onset: detectStart.Add(20 * detectBucket), End: detectStart.Add(30 * detectBucket), Scope: ScopeTime, Direction: DirectionIncrease, PeakZ: 40}
	early := Anomaly{ID: "early", Series: deviceCrashSeries, Onset: detectStart.Add(19 * detectBucket), End: detectStart.Add(20 * detectBucket), Scope: ScopeTime, Direction: DirectionIncrease, PeakZ: 10}
	late := Anomaly{ID: "late", Series: deviceCrashSeries, Onset: detectStart.Add(98 * detectBucket), End: detectStart.Add(99 * detectBucket), Scope: ScopeTime, Direction: DirectionIncrease, PeakZ: 10}
	isSymptom := func(a Anomaly) bool { return a.ID == "symptom" }
	kept, _, cutDevice := keepAnomalies([]Anomaly{cause, symptom, early, late}, 3, isSymptom, nil, LeadMargin)
	ids := map[string]bool{}
	for _, a := range kept {
		ids[a.ID] = true
	}
	if !ids["late"] || ids["early"] || len(cutDevice) != 1 || cutDevice[0].ID != "early" {
		t.Fatalf("kept %v, cut %v", ids, cutDevice)
	}
	// Without the predicate the stronger cause's burst would have won.
	kept, _, _ = keepAnomalies([]Anomaly{cause, symptom, early, late}, 3, nil, nil, LeadMargin)
	if !slices.ContainsFunc(kept, func(a Anomaly) bool { return a.ID == "early" }) {
		t.Fatalf("control: %+v", kept)
	}
}

// A device whose kept burst follows the symptom's onset while bursts before
// the onset were cut is partly cut there: the hypothesis says so, and a
// signature lacking the kind for that reason says "partly cut", not "not
// measured".
func TestCutBeforeTheOnsetIsPartial(t *testing.T) {
	errorsSeries := "transaction/Search/error_rate"
	symptom := Anomaly{ID: "symptom", Series: errorsSeries, Onset: detectStart.Add(60 * detectBucket), End: detectStart.Add(100 * detectBucket), OnsetUncertainty: detectBucket,
		Scope: ScopeTime, Direction: DirectionIncrease, PeakZ: 12, Evidence: []EvidenceRef{{ID: "e-symptom", Kind: "interval"}}}
	crash := Anomaly{ID: "crash", Series: deviceCrashSeries, Onset: detectStart.Add(70 * detectBucket), End: detectStart.Add(71 * detectBucket), OnsetUncertainty: detectBucket,
		Scope: ScopeTime, Direction: DirectionIncrease, PeakZ: 10, Evidence: []EvidenceRef{{ID: "e-crash", Kind: "interval"}}}
	series := []Series{{ID: errorsSeries, Kind: SeriesErrorRate}, deviceCrashes(100)}
	judged := allJudged(series)
	judged.markCut(deviceCrashSeries, detectStart.Add(50*detectBucket), detectStart.Add(51*detectBucket))
	hypotheses, _, _ := Hypothesize([]Anomaly{symptom, crash}, series, judged, Graph{}, oneLevel(100), DefaultDetectParams)
	h := hypothesisFor(hypotheses, "device_app_crash")
	if h == nil || !strings.Contains(strings.Join(h.Limitations, " "), "app_crash partly cut") {
		t.Fatalf("%+v", hypotheses)
	}
	detail := missingDetail(signatures.Result{Missing: []string{signatures.KindAppCrash, "cpu"}, Partial: []string{signatures.KindAppCrash}})
	if detail != "CPU not measured; the app crash count partly cut" {
		t.Fatalf("detail %q", detail)
	}
}

// A cut burst just after the onset (within its uncertainty plus a bucket),
// ahead of the kept after-onset burst, also makes the device partial.
func TestCutJustAfterTheOnsetIsPartial(t *testing.T) {
	errorsSeries := "transaction/Search/error_rate"
	symptom := Anomaly{ID: "symptom", Series: errorsSeries, Onset: detectStart.Add(60 * detectBucket), End: detectStart.Add(100 * detectBucket), OnsetUncertainty: detectBucket,
		Scope: ScopeTime, Direction: DirectionIncrease, PeakZ: 12, Evidence: []EvidenceRef{{ID: "e-symptom", Kind: "interval"}}}
	crash := Anomaly{ID: "crash", Series: deviceCrashSeries, Onset: detectStart.Add(70 * detectBucket), End: detectStart.Add(71 * detectBucket), OnsetUncertainty: detectBucket,
		Scope: ScopeTime, Direction: DirectionIncrease, PeakZ: 10, Evidence: []EvidenceRef{{ID: "e-crash", Kind: "interval"}}}
	series := []Series{{ID: errorsSeries, Kind: SeriesErrorRate}, deviceCrashes(100)}
	limits := func(judged JudgedSeries) string {
		hypotheses, _, _ := Hypothesize([]Anomaly{symptom, crash}, series, judged, Graph{}, oneLevel(100), DefaultDetectParams)
		h := hypothesisFor(hypotheses, "device_app_crash")
		if h == nil {
			t.Fatalf("%+v", hypotheses)
		}
		return strings.Join(h.Limitations, " ")
	}
	judged := allJudged(series)
	judged.markCut(deviceCrashSeries, detectStart.Add(61*detectBucket+detectBucket/2), detectStart.Add(62*detectBucket))
	if !strings.Contains(limits(judged), "app_crash partly cut") {
		t.Fatal("a cut just after the onset was not partial")
	}
	// A cut after the kept burst is not.
	judged = allJudged(series)
	judged.markCut(deviceCrashSeries, detectStart.Add(80*detectBucket), detectStart.Add(81*detectBucket))
	if strings.Contains(limits(judged), "partly cut") {
		t.Fatal("a cut after the kept burst made it partial")
	}
}

// A device's strongest burst stands for its crashes, also where a weaker one
// came with the symptom: an earlier episode that is over is dropped only for
// series that last.
func TestAStrongerEarlierCrashBurstStaysTheEvidence(t *testing.T) {
	symptom := Anomaly{ID: "symptom", Series: "transaction/Search/error_rate", Onset: detectStart.Add(60 * detectBucket), End: detectStart.Add(100 * detectBucket),
		OnsetUncertainty: detectBucket, Scope: ScopeTime, Direction: DirectionIncrease, PeakZ: 12, Evidence: []EvidenceRef{{ID: "e-symptom", Kind: "interval"}}}
	crashes := deviceCrashes(100, 5)
	burst := func(id string, bucket, z float64) Anomaly {
		at := detectStart.Add(time.Duration(bucket) * detectBucket)
		return Anomaly{ID: id, Series: crashes.ID, Onset: at, End: at.Add(detectBucket), OnsetUncertainty: detectBucket, Scope: ScopeTime,
			Direction: DirectionIncrease, PeakZ: z, Recovered: true, Evidence: []EvidenceRef{{ID: "e-" + id, Kind: "archive_row"}}}
	}
	series := []Series{{ID: symptom.Series, Kind: SeriesErrorRate}, crashes}
	anomalies := []Anomaly{symptom, burst("strong", 50, 9), burst("weak", 60, 4)}
	hypotheses, _, _ := Hypothesize(anomalies, series, allJudged(series), Graph{}, oneLevel(100), DefaultDetectParams)
	if h := hypothesisFor(hypotheses, "device_app_crash"); h == nil || len(h.Chain) != 1 || h.Chain[0].From != "strong" {
		t.Fatalf("%+v", h)
	}
}
