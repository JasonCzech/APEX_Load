package api

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/protocol"
)

// With the freeze check on and no look answered yet, a zero is not proven:
// the live SLA waits, and an archive that never got the proof (its generator
// died) reports no zero.
func TestHangSLAWaitsForAnAnsweredLook(t *testing.T) {
	start := metricSLATestStart
	clock := &liveClock{at: start.Add(5 * time.Minute)}
	cache := newLiveCache(clock)
	rows := &liveDeviceRows{}
	pending := func(at time.Time) metricSLADeviceRow {
		row := deviceIntervalRow(at, deviceLabel{label: "iOS 26.1 · 3fa9c1", watch: true})
		row.Device.Devices["iOS 26.1 · 3fa9c1"].NoHangPending = true
		row.Device.Devices["iOS 26.1 · 3fa9c1"].DeviceModel = "iPad15,3"
		return row
	}
	for i := 0; i < 30; i++ {
		rows.add(t, pending(start.Add(time.Duration(i)*10*time.Second+5*time.Second)))
	}
	run := liveRun("hang-run", resolved(hangGate("hang"), "scenario"))
	run.deviceObservers = true
	ctx := context.Background()
	results, _ := cache.evaluate(ctx, run, metricSLALiveSources{device: rows})
	if results[0].Status != "not_evaluated" || !strings.Contains(results[0].Message, "not measured yet") {
		t.Fatalf("pending: %+v", results[0])
	}
	if got := results[0].Series[0].SourceName; got != "iPad" {
		t.Fatalf("live series name %q", got)
	}

	at := start.Add(5*time.Minute + 5*time.Second)
	proved := deviceIntervalRow(at, deviceLabel{label: "iOS 26.1 · 3fa9c1", watch: true})
	proved.Device.Devices["iOS 26.1 · 3fa9c1"].NoHangProved = true
	rows.add(t, proved)
	clock.set(start.Add(6 * time.Minute))
	results, _ = cache.evaluate(ctx, run, metricSLALiveSources{device: rows})
	if results[0].Status != "pass" {
		t.Fatalf("proved: %+v", results[0])
	}

	archive := newMetricSLAArchive(t, 10*time.Minute, resolved(hangGate("hang"), "scenario"))
	archive.deviceRows(everyTenSeconds(func(_ int, at time.Time) metricSLADeviceRow { return pending(at) })...)
	if got := archive.evaluate()[0]; got.Status != "not_evaluated" || strings.Contains(got.Message, "yet") {
		t.Fatalf("never proved: %+v", got)
	}
}

func TestReportHasNoZeroWhileTheCheckNeverProved(t *testing.T) {
	for name, proved := range map[string]bool{"pending only": false, "proved": true} {
		experience := newArchiveDeviceExperienceAccumulator([]TestGroup{{Name: "devices", Protocol: "appium"}}, nil)
		for _, device := range []*protocol.DeviceMetrics{
			{DeviceLabel: "iPad", CrashWatch: true, NoHangPending: true},
			{DeviceLabel: "iPad", CrashWatch: true, NoHangProved: proved},
		} {
			row := deviceExperienceStep(1, "Open", metricSLATestStart, true, map[string]any{}, device)
			row.Group = "devices"
			experience.merge(&row)
		}
		got := experience.result(deviceExperienceInputs{sessions: []DeviceSession{{Group: "devices", VUserID: 1}}}).Devices[0]
		if (got.NotResponding != nil) != proved {
			t.Errorf("%s: %v %q", name, got.NotResponding, got.NotRespondingUnavailable)
		}
	}
}

func TestPlanRowMasksTheWebDriverAgentHost(t *testing.T) {
	row := []byte(`{"appium":{"capabilities":{"appium:webDriverAgentUrl":"http://Janes-iPad.local:8100"}}}`)
	got := string(maskExecutionPlanRowDevices(row, "local"))
	if strings.Contains(got, "Janes-iPad") || !strings.Contains(got, ":8100") || !strings.Contains(got, "[REDACTED:") {
		t.Fatalf("%s", got)
	}
}
