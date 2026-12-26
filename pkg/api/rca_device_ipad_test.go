package api

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/deviceprovider"
	"github.com/jasonczech/apexload/pkg/protocol"
	"github.com/jasonczech/apexload/pkg/rca"
	"github.com/jasonczech/apexload/pkg/rca/signatures"
	"github.com/jasonczech/apexload/pkg/storage"
)

func TestRCAiOSDeviceLabels(t *testing.T) {
	for label, want := range map[string]bool{
		"iOS 18.1 · a1b2c3": true, "iPad13,4 · iOS 18.1 · a1b2c3": true, "iOS": true,
		"Pixel 8 · Android 14 · a1b2c3": false, "Pixel 8": false, "iOSmosis · Android 14": false, "": false,
	} {
		if iosDevice(label) != want {
			t.Errorf("%q", label)
		}
	}
}

// Samples that nothing is judged by do not make a run doubtful when missing.
func TestRCADeviceSampleTotalsCountWhatIsUsed(t *testing.T) {
	const ipad = "iOS 18.1 · a1b2c3"
	for name, tc := range map[string]struct {
		label  string
		metric string
		want   int64
	}{
		"CPU":                       {"Pixel 8", protocol.DeviceMetricCPUPct, 2},
		"only the battery's charge": {"Pixel 8", protocol.DeviceMetricBatteryPct, 0},
		"an iPad's":                 {ipad, protocol.DeviceMetricBatteryPct, 0},
		"none, on Android":          {"Pixel 8", "", 2},
		"none, on an iPad":          {ipad, "", 0},
	} {
		var missing int64
		for _, total := range deviceSampleTotals(deviceTestSummaries(2, func(i int, d *protocol.DeviceSummary) {
			if tc.metric != "" {
				sampleDevice(d, tc.label, i, 1, map[string]float64{tc.metric: 50})
			}
			d.AddCounters(tc.label, 1, 0)
		})) {
			missing += total.missing
		}
		if missing != tc.want {
			t.Errorf("%s: %d", name, missing)
		}
	}
}

// An iPad's step slows. All its observer gives is the battery's charge, with
// more ticks skipped than sampled; it reads no crash log, and its server names
// no model. The run is no less valid for that, and what iOS cannot show is said
// to be that, not a fault of the run, and rules nothing out.
func TestRCAiPadRunFromTheArchive(t *testing.T) {
	server, store := baselineTestServer(t)
	session := sessionEvidence("", "iOS", "18.1", "a1b2c3")
	session["crash_watch_app"], session["crash_log_unavailable"] = "com.example.shop", "iOS crash logs are not parsed yet"
	device, _ := deviceprovider.RecordFromEvidence(session)
	label := device.DeviceLabel
	record := exemplarArchiveFixture(t, server, store, "rca-ipad", func(i int, tx *TransactionEvent) {
		at := time.Duration(i) * 5 * time.Second
		ui := 300 + float64(i%7)
		if at >= 20*time.Minute {
			ui += 900
		}
		row := stepTimed(deviceRow(1, "", "Open search", ""), ui, 20, 100)
		row.Timestamp, row.Phase, row.DurationMs = exemplarFixtureStart.Add(at+500*time.Millisecond), "action", ui+20
		if i == 0 {
			// Only the record of the session names the device.
			row.ProtocolEvidence[deviceprovider.EvidenceKey] = session
		}
		*tx = *row
	})
	summaries := deviceTestSummaries(180, func(i int, d *protocol.DeviceSummary) {
		sampleDevice(d, label, i, 1, map[string]float64{protocol.DeviceMetricBatteryPct: 80})
		d.AddCounters(label, 2, 0)
		d.AddCrashCounts(label, true, 0, 0)
	})
	writeArchiveSidecar(t, record, "interval_summaries.jsonl", summaries, func(m *RunArchiveManifest) {
		m.IntervalSummaryCount, m.CompletedAt = int64(len(summaries)), exemplarFixtureStart.Add(30*time.Minute)
		m.Provenance.Groups = []TestGroup{{Name: "app", Protocol: "appium"}}
	})
	t.Setenv("APEXLOAD_RCA_V2_PROJECTS", storage.DefaultProjectID)
	assessment := completedRCAAssessment(t, server, "rca-ipad", map[string]any{})

	if v := assessment.Validity; v.Verdict == rca.ValiditySuspect || strings.Contains(strings.Join(v.Reasons, " "), rca.RuleDeviceSamplesMissing) {
		t.Fatalf("%+v", v)
	}
	if !rcaLimitation(assessment, rca.LimitationDeviceMetricsIOS) || rcaLimitation(assessment, rca.RuleDeviceSamplesMissing) || rcaLimitation(assessment, rca.LimitationDeviceMetricSparse) {
		t.Fatalf("%+v", assessment.Limitations)
	}
	slower := false
	for _, a := range assessment.Anomalies {
		slower = slower || a.Series == "device/"+label+"/ui_ms"
	}
	if !slower {
		t.Fatalf("the iPad is not named: %+v", assessment.Anomalies)
	}
	ran := false
	for _, e := range assessment.Graph.Edges {
		ran = ran || e.Kind == rca.EdgeRunsOn && e.To == "device:"+label
	}
	if !ran {
		t.Fatalf("%+v", assessment.Graph.Edges)
	}
	// The places go to what somebody can connect, and what iOS never says is named
	// as left out.
	guided := map[string]bool{}
	for _, g := range assessment.CoverageGuidance {
		guided[g.Signature] = true
	}
	if len(guided) != rca.MaxCoverageGuidance || !guided["resource_pressure"] || !guided["pool_exhaustion"] || guided["device_resource_pressure"] || guided["device_ui_jank"] {
		t.Fatalf("%+v", assessment.CoverageGuidance)
	}
	if !slices.ContainsFunc(assessment.Limitations, func(l rca.Limitation) bool {
		return l.Code == rca.LimitationCoverageGuidanceTruncated && strings.Contains(l.Detail, rcaSignatureTitle("device_resource_pressure"))
	}) {
		t.Fatalf("%+v", assessment.Limitations)
	}
	for _, others := range []bool{false, true} {
		if text := runEvidenceOn(signatures.KindDeviceCPU, true, others); !strings.Contains(text, "not available on iOS") || strings.Contains(text, "recorded none") != others {
			t.Errorf("%q", text)
		}
	}
}

// Nothing reports a hang on iOS, and a crash without a log shows only at a
// failed step.
func TestRCADeviceCrashSilenceOnIOS(t *testing.T) {
	const ipad, pixel, unread = "iOS 18.1 · a1b2c3", "Pixel 8 · Android 14 · bbbbbb", "Pixel 8 · Android 14 · cccccc"
	kinds := newDeviceKinds(nil)
	without := sessionEvidence("Pixel 8", "Android", "14", "cccccc")
	without["crash_log_unavailable"] = "the server offers no logcat log"
	kinds.add("app", 2, without)
	reader := newRCASeriesReader(-1, 0)
	addDeviceCrashSeries(reader, nil, deviceTestSummaries(3, func(_ int, d *protocol.DeviceSummary) {
		for _, label := range []string{ipad, pixel, unread} {
			d.AddCrashCounts(label, true, 0, 0)
		}
	}), kinds)
	got := map[string]bool{}
	for _, s := range reader.list() {
		got[s.ID] = s.SilenceUnproven
	}
	want := map[string]bool{"device/" + ipad + "/app_crashes": true, "device/" + pixel + "/app_crashes": false, "device/" + pixel + "/app_not_responding": false,
		"device/" + unread + "/app_crashes": true, "device/" + unread + "/app_not_responding": true}
	if len(got) != len(want) {
		t.Fatalf("%v", got)
	}
	for id, unproven := range want {
		if have, found := got[id]; !found || have != unproven {
			t.Errorf("%s: %v %v", id, found, have)
		}
	}
}
