package storage

import (
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/analysis"
	"github.com/jasonczech/apexload/pkg/monitorprovider"
)

// A source that rereads late rows can settle before it is closed.
func TestProviderDrainDeadlineLeavesTimeToSettle(t *testing.T) {
	end := time.Date(2026, 5, 4, 12, 0, 30, 0, time.UTC)
	logs := func(overlap int) MonitorSource {
		return MonitorSource{LogAnalytics: &LogAnalyticsSelection{OverlapSeconds: overlap}}
	}
	for name, c := range map[string]struct {
		source MonitorSource
		want   time.Duration
	}{
		"others":         {MonitorSource{Pack: "dynatrace"}, 5 * time.Minute},
		"logs default":   {logs(0), 9 * time.Minute},
		"logs an hour":   {logs(3600), 64 * time.Minute},
		"logs a minute":  {logs(60), 5 * time.Minute},
		"elastic bucket": {MonitorSource{ElasticQuery: &ElasticQuerySelection{}}, 9 * time.Minute},
	} {
		if got := providerDrainDeadline(c.source, end).Sub(end); got != c.want {
			t.Errorf("%s: %s, want %s", name, got, c.want)
		}
	}
}

func TestLogAnalyticsJobSettlesAfterLoad(t *testing.T) {
	s, _, _ := monitorFixture(t)
	source, err := s.SaveMonitorSource(MonitorSource{ID: "logs", ProjectID: "monitor-p", Name: "Shop logs", Enabled: true, Pack: monitorprovider.PackLogAnalytics,
		LogAnalytics: &LogAnalyticsSelection{ProjectID: "monitor-p", WorkspaceID: "11111111-2222-3333-4444-555555555555", TenantID: "aaaaaaaa-2222-3333-4444-555555555555", ClientID: "bbbbbbbb-2222-3333-4444-555555555555", ClientSecretName: "shop-logs", Queries: []LogAnalyticsQuery{{Name: "shop.exceptions", Table: "AppExceptions", Statistic: "count"}}}}, 0)
	if err != nil {
		t.Fatal(err)
	}
	run, err := s.GetTest("monitor-run")
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now().UTC().Truncate(time.Minute).Add(-30*time.Minute + 30*time.Second)
	run.MonitorBindings = &MonitorBindings{Sources: []MonitorBinding{{SourceID: source.ID, Required: true}}}
	run.StartTime, run.StartedAt = start, &start
	if err = s.SaveTest(run); err != nil {
		t.Fatal(err)
	}
	jobs, err := s.StartRunMonitors("monitor-p", run.ID, "monitor-scenario", start, start.Add(time.Hour))
	if err != nil || len(jobs) != 1 {
		t.Fatal(jobs, err)
	}
	end := start.Add(10 * time.Minute)
	run, _ = s.GetTest("monitor-run")
	run.Status, run.EndTime = "COMPLETE", &end
	if saved, err := s.SaveTestWithRunMonitors(run, "", "", true); err != nil || !saved {
		t.Fatal(saved, err)
	}
	final := ProviderMonitorBatch{QueryFromUTC: end.Add(-5 * time.Minute), QueryUntilUTC: end, Final: true, Progress: &analysis.ProviderQueryProgress{NextQuery: 1, TotalQueries: 1, Complete: true}, QueryWindowEnd: &end,
		Coverage: map[string]analysis.ProviderCoverage{"query:shop.exceptions": {Status: "complete", From: start, To: end}}}
	sequence := int64(0)
	for at := end.Add(15 * time.Second); ; at = at.Add(15 * time.Second) {
		job, err := s.GetRunMonitorJob("monitor-p", jobs[0].ID)
		if err != nil {
			t.Fatal(err)
		}
		if job.State == "stopped" {
			return
		}
		if !job.ExpiresAt.After(at) {
			t.Fatalf("closed at %s before its rows settled: %+v", at.Sub(end), job)
		}
		acceptDynatraceFixture(t, s, *source, sequence, final, at)
		sequence++
	}
}
