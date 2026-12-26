package api

import (
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/protocol"
	"github.com/jasonczech/apexload/pkg/rca"
	"github.com/jasonczech/apexload/pkg/storage"
)

// A run whose device observer counted an app crash at 30 s, a quiet spell,
// then a second crash at 200 s after which the app's steps failed, yields a
// device crash event series per device label with one anomaly per burst
// (running totals would show only the first), and a device_app_crash
// hypothesis in root-cause analysis.
func TestRCADeviceAppCrashHypothesisFromTheArchive(t *testing.T) {
	server, store := baselineTestServer(t)
	record := exemplarArchiveFixture(t, server, store, "rca-device-crash", func(i int, tx *TransactionEvent) {
		tx.DependencyType, tx.ActionName, tx.StatusCode = "appium", "Open search", 0
		tx.DurationMs = 300 + float64(i%7)
		if i >= 200 {
			tx.Success = false
			tx.ErrorMessage = "app_crash: com.example.app crashed: java.lang.IllegalStateException: synthetic"
		}
	})
	var summaries []IntervalSummaryRecord
	for i := 1; i <= 36; i++ {
		device := &protocol.DeviceSummary{}
		crashes := int64(0)
		if i == 4 || i == 21 {
			// The windows from 30 s and from 200 s each counted a crash.
			crashes = 1
		}
		device.AddCrashCounts("Pixel 8", true, false, crashes, 0)
		summaries = append(summaries, IntervalSummaryRecord{Timestamp: exemplarFixtureStart.Add(time.Duration(i) * 10 * time.Second), SampleWindowSeconds: 10, ActiveVUsers: 5, Device: device})
	}
	writeArchiveSidecar(t, record, "interval_summaries.jsonl", summaries, func(*RunArchiveManifest) {})
	t.Setenv("APEXLOAD_RCA_V2_PROJECTS", storage.DefaultProjectID)

	assessment := completedRCAAssessment(t, server, "rca-device-crash", map[string]any{})
	var bursts []*rca.Anomaly
	for i := range assessment.Anomalies {
		if assessment.Anomalies[i].Series == "device/Pixel 8/app_crashes" {
			bursts = append(bursts, &assessment.Anomalies[i])
		}
	}
	if len(bursts) != 2 {
		t.Fatalf("crash anomalies %d: %+v", len(bursts), assessment.Anomalies)
	}
	crash := bursts[1]
	if onset := crash.Onset.Sub(exemplarFixtureStart); onset < 190*time.Second || onset > 210*time.Second || crash.Direction != rca.DirectionIncrease {
		t.Fatalf("crash anomaly %+v (onset %s)", crash, onset)
	}
	hypothesis := rcaHypothesis(assessment, "device_app_crash")
	if hypothesis == nil || assessment.Outcome != rca.OutcomeSupported || hypothesis.Rank != 1 {
		t.Fatalf("outcome %s, hypotheses %+v", assessment.Outcome, assessment.Hypotheses)
	}
	covered := false
	for _, c := range assessment.Coverage {
		if c.Evidence == "detection_series" && strings.Contains(c.Detail, "2 device crash series") {
			covered = true
		}
	}
	if !covered {
		t.Fatalf("coverage %+v", assessment.Coverage)
	}
}

// An iPad's not-responding events are not measured, so it gives no series of
// zeros for them; an Android device beside it does.
func TestRCAHasNoNotRespondingSeriesOnIOS(t *testing.T) {
	var summaries []IntervalSummaryRecord
	for i := 1; i <= 3; i++ {
		device := &protocol.DeviceSummary{}
		device.AddCrashCounts("iPad Air", true, i > 1, 0, 0)
		device.AddCrashCounts("Pixel 8", true, false, 0, 0)
		summaries = append(summaries, IntervalSummaryRecord{Timestamp: exemplarFixtureStart.Add(time.Duration(i) * 10 * time.Second), SampleWindowSeconds: 10, Device: device})
	}
	reader := newRCASeriesReader(-1, 100)
	if unmeasured := addDeviceCrashSeries(reader, nil, summaries); len(unmeasured) != 1 || unmeasured[0] != "iPad Air" {
		t.Fatalf("not measured on %q, want the iPad", unmeasured)
	}
	for id, want := range map[string]bool{
		"device/iPad Air/app_crashes": true, "device/iPad Air/app_not_responding": false,
		"device/Pixel 8/app_crashes": true, "device/Pixel 8/app_not_responding": true,
	} {
		if got := reader.series[id] != nil; got != want {
			t.Errorf("series %s: %v, want %v", id, got, want)
		}
	}
}
