package api

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/protocol"
	"github.com/jasonczech/apexload/pkg/rca"
	"github.com/jasonczech/apexload/pkg/storage"
)

// deviceScreenRun is a collector of 20 minutes of steps, one every 5 s, which
// row gives.
func deviceScreenRun(row func(i int) *TransactionEvent) (*deviceCollector, []IntervalSummaryRecord) {
	summaries := deviceTestSummaries(120, func(int, *protocol.DeviceSummary) {})
	c := newDeviceCollector(&RunArchiveManifest{}, summaries)
	for i := range 240 {
		tx := row(i)
		tx.Timestamp = exemplarFixtureStart.Add(time.Duration(i)*5*time.Second + time.Second)
		c.add(tx)
	}
	return c, summaries
}

func deviceScreenSeries(c *deviceCollector, summaries []IntervalSummaryRecord, label string) rca.Series {
	reader := newRCASeriesReader(-1, 0)
	addDeviceMetricSeries(reader, nil, summaries, c)
	for _, s := range reader.list() {
		if s.ID == "device/"+label+"/ui_ms" {
			return s
		}
	}
	return rca.Series{}
}

func screenLevels(s rca.Series) (first, last float64) {
	mean := func(points []rca.SeriesPoint) (sum float64) {
		for _, p := range points {
			sum += p.Value / float64(len(points))
		}
		return sum
	}
	half := len(s.Points) / 2
	return mean(s.Points[:half]), mean(s.Points[half:])
}

// The screen times of a device change where its steps do, and not where it only
// visits other ones.
func TestRCADeviceScreensAreOfTheSameSteps(t *testing.T) {
	step := func(action string, ms float64) *TransactionEvent {
		return stepTimed(deviceRow(1, "", action, "Pixel 8"), ms, 20, 100)
	}
	stalled := func(waited float64) *TransactionEvent {
		tx := step("Report", 0)
		delete(tx.ProtocolEvidence[deviceStepEvidenceKey].(map[string]any), rca.DeviceUITime)
		tx.Success, tx.DurationMs, tx.ErrorMessage = false, waited, "the screen did not settle"
		return tx
	}
	for name, tc := range map[string]struct {
		row         func(late bool, i int) *TransactionEvent
		first, last float64
	}{
		"slow screens more often": {func(late bool, i int) *TransactionEvent {
			if (i%6 == 0) != late {
				return step("Report", 1500)
			}
			return step("Home", 300)
		}, 900, 900},
		"every screen twice as slow": {func(late bool, i int) *TransactionEvent {
			ms := 400.0
			if late {
				ms *= 2
			}
			return step([]string{"Home", "Report"}[i%2], ms)
		}, 400, 800},
		"screens that never came": {func(late bool, i int) *TransactionEvent {
			if i%2 == 0 {
				return step("Home", 300)
			} else if late && i%6 != 1 {
				return stalled(15000)
			}
			return step("Report", 300)
		}, 300, 5200},
		"and were given up sooner than usual": {func(late bool, i int) *TransactionEvent {
			if late && i%2 == 0 {
				return stalled(10)
			}
			return step("Report", 300)
		}, 300, 300},
		"a device that did not answer": {func(late bool, i int) *TransactionEvent {
			if late && i%2 == 0 {
				tx := stalled(15000)
				tx.ErrorMessage = protocol.SessionLostPrefix + " the session ended"
				return tx
			}
			return step("Report", 300)
		}, 300, 300},
	} {
		c, summaries := deviceScreenRun(func(i int) *TransactionEvent { return tc.row(i >= 120, i) })
		first, last := screenLevels(deviceScreenSeries(c, summaries, "Pixel 8"))
		if first < tc.first*0.98 || first > tc.first*1.02 || last < tc.last*0.98 || last > tc.last*1.02 {
			t.Errorf("%s: %.0f then %.0f", name, first, last)
		}
	}
}

// Two runs are compared by the steps both ran, each as often in one as the other.
func TestRCADeviceScreensAgainstABaseline(t *testing.T) {
	run := func(reports int, slower float64, actions ...string) (*rcaRowCollectors, []IntervalSummaryRecord) {
		c, summaries := deviceScreenRun(func(i int) *TransactionEvent {
			if i%10 < reports {
				return stepTimed(deviceRow(1, "", actions[1], "Pixel 8"), 1500*slower, 20, 100)
			}
			return stepTimed(deviceRow(1, "", actions[0], "Pixel 8"), 300*slower, 20, 100)
		})
		rows := newRCARowCollectors(&RunArchiveManifest{}, summaries, "")
		rows.devices = c
		return rows, summaries
	}
	for name, tc := range map[string]struct {
		reports int
		slower  float64
		actions []string
		// ratio is how the run compares, 0 when it does not.
		ratio float64
	}{
		"the same":              {2, 1, []string{"Home", "Report"}, 1},
		"more slow screens":     {8, 1, []string{"Home", "Report"}, 1},
		"more, and slower":      {8, 1.5, []string{"Home", "Report"}, 1.5},
		"a new slow screen":     {8, 1, []string{"Home", "Chart"}, 1},
		"other steps, entirely": {8, 1, []string{"Start", "Chart"}, 0},
	} {
		now, summaries := run(tc.reports, tc.slower, tc.actions...)
		before, _ := run(2, 1, "Home", "Report")
		now.compareWith(before)
		is, was := deviceScreenSeries(now.devices, summaries, "Pixel 8"), deviceScreenSeries(before.devices, summaries, "Pixel 8")
		if tc.ratio == 0 {
			if len(is.Points) == 0 || is.Contract == "" || len(was.Points) != 0 {
				t.Errorf("%s: compared", name)
			}
			continue
		}
		a, _ := screenLevels(is)
		b, _ := screenLevels(was)
		if got := a / b; is.Contract != was.Contract || got < tc.ratio*0.98 || got > tc.ratio*1.02 {
			t.Errorf("%s: %.0f against %.0f", name, a, b)
		}
	}
}

// What a step's time holds of the way to its device follows from how it was timed.
// The same archives give the same series to the last bit, however many steps
// they share.
func TestRCADeviceScreensRepeatExactly(t *testing.T) {
	run := func(slower float64) *rcaRowCollectors {
		c, summaries := deviceScreenRun(func(i int) *TransactionEvent {
			return stepTimed(deviceRow(1+i%3, "", fmt.Sprintf("Open %d", i%11), "Pixel 8"), 100/float64(3+i%13)+slower, 5, 110)
		})
		rows := newRCARowCollectors(&RunArchiveManifest{}, summaries, "")
		rows.devices = c
		return rows
	}
	rows := run(1.0 / 3)
	rows.compareWith(run(0))
	now := rows.devices
	first, _, _ := now.screenCells()
	if len(first) == 0 {
		t.Fatal("no screens")
	}
	for range 200 {
		if again, _, _ := now.screenCells(); !reflect.DeepEqual(again, first) {
			t.Fatalf("%v, then %v", first, again)
		}
	}
}

func TestRCADeviceHubTimeApart(t *testing.T) {
	c, _ := deviceScreenRun(func(i int) *TransactionEvent {
		switch i % 4 {
		case 0:
			return stepTimed(deviceRow(1, "Search", "Open search", "Pixel 8"), 400, 20, 100)
		case 1:
			return stepTimed(deviceRow(1, "Search", "Type", "Pixel 8"), -1, -1, 100)
		case 2:
			// The hub's round trip was not known, so it is in the time.
			return stepTimed(deviceRow(1, "Pay", "Open cart", "Pixel 8"), 400, 0, 100)
		}
		return stepTimed(deviceRow(1, "Browse", "Open home", "Pixel 8"), 400, 20, 100)
	})
	var series []rca.Series
	for _, id := range []string{"action/Open search/p95_ms", "transaction/Browse/p95_ms", "action/Type/p95_ms", "action/Open cart/p95_ms", "transaction/Search/p95_ms", "action/GET //p95_ms"} {
		series = append(series, rca.Series{ID: id, Kind: rca.SeriesLatency})
	}
	c.markHubTimeApart(series)
	for i, s := range series {
		if s.HubTimeApart != (i < 2) {
			t.Errorf("%s: %v", s.ID, s.HubTimeApart)
		}
	}
}

// Sessions that name no single device share its label, and one device that several
// VUsers had in turn does not.
func TestRCADeviceSharedLabels(t *testing.T) {
	c := newDeviceCollector(&RunArchiveManifest{}, deviceTestSummaries(60, func(i int, d *protocol.DeviceSummary) {}))
	for vuser, label := range []string{"Pixel 8 · Android 15", "Pixel 8 · Android 15", "Pixel 9 · Android 15 · aaaaaa", "Pixel 9 · Android 15 · aaaaaa", "Galaxy S24 · Android 14"} {
		row := deviceRow(vuser+1, "", "Open search", label)
		if strings.HasSuffix(label, "aaaaaa") {
			row.ProtocolEvidence = map[string]any{"device_session": nil}
			c.kinds.add("app", vuser+1, sessionEvidence("Pixel 9", "Android", "15", "aaaaaa"))
		}
		c.add(row)
	}
	if got := c.sharedLabels(); !slices.Equal(got, []string{"Pixel 8 · Android 15"}) {
		t.Fatalf("%q", got)
	}
	limitations := addDeviceMetricSeries(newRCASeriesReader(-1, 0), nil, deviceTestSummaries(60, func(i int, d *protocol.DeviceSummary) {
		sampleDevice(d, "Pixel 8 · Android 15", i, 2, map[string]float64{protocol.DeviceMetricCPUPct: 30})
	}), c)
	if limitationCodes(limitations) != rca.LimitationDeviceLabelShared || !strings.Contains(limitations[0].Detail, "CPU, frames and temperature") {
		t.Fatalf("%+v", limitations)
	}
}

// deviceArchiveAssessment analyzes a run of 30 minutes with a step every 5 s,
// which row gives, on devices sampled by fill.
func deviceArchiveAssessment(t *testing.T, id string, row func(i int, at time.Duration) *TransactionEvent, fill func(i int, device *protocol.DeviceSummary)) *rca.Assessment {
	t.Helper()
	server, store := baselineTestServer(t)
	record := exemplarArchiveFixture(t, server, store, id, func(i int, tx *TransactionEvent) {
		at := time.Duration(i) * 5 * time.Second
		next := row(i, at)
		tx.Timestamp, tx.DurationMs, tx.Success, tx.ErrorMessage, tx.StatusCode = exemplarFixtureStart.Add(at+500*time.Millisecond), next.DurationMs, next.Success, next.ErrorMessage, 0
		tx.Group, tx.VUserID, tx.ActionName, tx.DependencyType, tx.DependencyTarget = next.Group, next.VUserID, next.ActionName, next.DependencyType, next.DependencyTarget
		tx.ClientMetrics, tx.ProtocolEvidence, tx.PropertyDimensions = next.ClientMetrics, next.ProtocolEvidence, next.PropertyDimensions
	})
	summaries := deviceTestSummaries(180, fill)
	writeArchiveSidecar(t, record, "interval_summaries.jsonl", summaries, func(m *RunArchiveManifest) {
		m.IntervalSummaryCount, m.CompletedAt = int64(len(summaries)), exemplarFixtureStart.Add(30*time.Minute)
	})
	t.Setenv("APEXLOAD_RCA_V2_PROJECTS", storage.DefaultProjectID)
	return completedRCAAssessment(t, server, id, map[string]any{})
}

// The hub answers every command as before, and the app's screens do not come: the
// run's own hub is no backend whose errors explain that.
func TestRCAFailingStepsDoNotNameTheHub(t *testing.T) {
	assessment := deviceArchiveAssessment(t, "rca-device-failing", func(i int, at time.Duration) *TransactionEvent {
		tx := stepTimed(deviceRow(1, "", "Open search", "Pixel 8"), -1, 20, 60)
		tx.DurationMs = 300 + float64(i%7)
		if at >= 18*time.Minute && i%5 == 0 || at >= 21*time.Minute && i%5 != 1 {
			tx.Success, tx.ErrorMessage = false, `element "results" was not found within 5 s`
		}
		return tx
	}, func(i int, device *protocol.DeviceSummary) {
		sampleDevice(device, "Pixel 8", i, 2, map[string]float64{protocol.DeviceMetricCPUPct: 30 + float64(i%3)})
	})
	if !slices.ContainsFunc(assessment.Anomalies, func(a rca.Anomaly) bool { return a.Series == "action/Open search/error_rate" }) {
		t.Fatalf("%+v", assessment.Anomalies)
	}
	for _, h := range assessment.Hypotheses {
		if slices.Contains(h.Nodes, "dependency:appium:hub.lab.local:4444") {
			t.Fatalf("%+v", h)
		}
	}
	if slices.ContainsFunc(assessment.Anomalies, func(a rca.Anomaly) bool { return strings.HasPrefix(a.Series, "dependency/") }) {
		t.Fatalf("%+v", assessment.Anomalies)
	}
}

// A slower hub just before one settled screen slowed for the backend's sake: the
// screen's time does not hold the trip, whatever the device's other screens did.
func TestRCAOneSlowScreenIsNotTheHubs(t *testing.T) {
	assessment := deviceArchiveAssessment(t, "rca-device-one-screen", func(i int, at time.Duration) *TransactionEvent {
		trip, ui := 20.0, 1000+float64(i%7)
		if at >= 17*time.Minute {
			trip = 120
		}
		action := []string{"Open search", "Open cart", "Open home", "Open offers"}[i%4]
		if at >= 20*time.Minute && i%4 == 0 {
			ui += 400
		}
		tx := stepTimed(deviceRow(1, "", action, "Pixel 8"), ui, trip, 100+trip)
		tx.DurationMs = ui
		return tx
	}, func(int, *protocol.DeviceSummary) {})
	if !slices.ContainsFunc(assessment.Anomalies, func(a rca.Anomaly) bool { return a.Series == "action/Open search/p95_ms" }) {
		t.Fatalf("%+v", assessment.Anomalies)
	}
	if h := rcaHypothesis(assessment, "device_harness_latency"); h != nil && h.Confidence != rca.ConfidenceLow {
		t.Fatalf("%+v", h)
	}
}
