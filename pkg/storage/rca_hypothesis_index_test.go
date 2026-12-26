package storage

import (
	"fmt"
	"slices"
	"testing"
	"time"
)

func TestRCAHypothesisIndex(t *testing.T) {
	s, now := rcaFixture(t)
	exerciseRCAHypothesisIndex(t, s, now)
}

func countRCAIndex(t *testing.T, s *SQLiteStore, test string) int {
	t.Helper()
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM rca_hypothesis_index WHERE test_id = ?`, test).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func exerciseRCAHypothesisIndex(t *testing.T, s *SQLiteStore, now time.Time) {
	t.Helper()
	if err := s.SaveScenario(&Scenario{ID: "rca-scenario", ProjectID: "rca-p", Name: "Checkout load", Duration: "1m", CreatedAt: now, UpdatedAt: now}, nil); err != nil {
		t.Fatal(err)
	}
	for i := range 3 {
		if err := s.SaveTest(&TestRecord{ID: fmt.Sprintf("rca-hist-%d", i), ProjectID: "rca-p", ScenarioID: "rca-scenario", Name: "run", Status: "COMPLETE", StartTime: now.Add(time.Duration(i) * time.Hour)}); err != nil {
			t.Fatal(err)
		}
	}
	at := now.Add(5 * time.Hour)
	digest := 0
	complete := func(test string, state string, index *RCAAnalysisIndex) string {
		t.Helper()
		digest++
		at = at.Add(time.Minute)
		a, _, err := s.CreateRCAAnalysis("rca-p", test, fmt.Sprintf("%064x", digest), []byte(`{}`), at)
		if err != nil {
			t.Fatal(err)
		}
		if claimed, err := s.ClaimRCAAnalysis("w", at, time.Minute); err != nil || claimed == nil || claimed.ID != a.ID {
			t.Fatal(claimed, err)
		}
		if ok, err := s.CompleteRCAAnalysisIndexed(a.ID, "w", state, []byte(`{"assessment":{}}`), at, "", "", 0, index); err != nil || !ok {
			t.Fatal(ok, err)
		}
		return a.ID
	}
	concluded := func(keys ...string) *RCAAnalysisIndex {
		index := &RCAAnalysisIndex{Outcome: "supported", Engine: "e1", Validity: "valid", Acceptance: "passed", Measured: []byte(`{"signatures":["retries"]}`)}
		for _, key := range keys {
			index.Hypotheses = append(index.Hypotheses, RCAIndexedHypothesis{CauseKey: key, CauseLocus: "service:api", Hypothesis: "h-" + key, Signature: "retries", Title: "Retries", Place: "api", Confidence: "high", Severity: "major"})
		}
		return index
	}
	complete("rca-hist-0", RCAStateCompleted, concluded("a", "b"))
	complete("rca-hist-1", RCAStateCompleted, concluded("a"))
	latest := complete("rca-hist-1", RCAStateCompleted, concluded("b", "c"))
	complete("rca-hist-2", RCAStateFailed, concluded("a"))
	complete("rca-run", RCAStateCompleted, concluded("a"))
	if n := countRCAIndex(t, s, "rca-hist-2"); n != 0 {
		t.Fatalf("a failed analysis was indexed: %d rows", n)
	}

	history, err := s.RCAScenarioHistory("rca-p", "rca-scenario", now.Add(24*time.Hour), 10)
	if err != nil || len(history) != 2 {
		t.Fatalf("%+v %v", history, err)
	}
	newest := history[0]
	if newest.TestID != "rca-hist-1" || newest.AnalysisID != latest || newest.Revision != 2 || newest.ScenarioID != "rca-scenario" || newest.ProjectID != "rca-p" ||
		!newest.RunStartedAt.Equal(now.Add(time.Hour)) || newest.CompletedAt.IsZero() || newest.Outcome != "supported" || newest.Engine != "e1" || newest.Validity != "valid" || newest.Acceptance != "passed" ||
		string(newest.Measured) != `{"signatures":["retries"]}` || newest.Workload != nil {
		t.Fatalf("%+v", newest)
	}
	want := concluded("b", "c").Hypotheses
	for i := range want {
		want[i].Rank = i + 1
	}
	if !slices.Equal(newest.Hypotheses, want) || len(history[1].Hypotheses) != 2 {
		t.Fatalf("%+v", history)
	}
	// Only the runs that started by then, only so many, and only the project's.
	for _, c := range []struct {
		project string
		until   time.Time
		limit   int
		runs    int
	}{{"rca-p", now, 10, 1}, {"rca-p", now.Add(24 * time.Hour), 1, 1}, {"rca-other", now.Add(24 * time.Hour), 10, 0}, {"rca-p", now.Add(24 * time.Hour), 0, 0}} {
		if got, err := s.RCAScenarioHistory(c.project, "rca-scenario", c.until, c.limit); err != nil || len(got) != c.runs {
			t.Fatalf("%+v: %+v %v", c, got, err)
		}
	}

	good, err := s.LastGoodRCARun("rca-p", "rca-scenario", now.Add(time.Hour), "", "passed", "valid")
	if err != nil || good == nil || good.TestID != "rca-hist-0" {
		t.Fatalf("%+v %v", good, err)
	}
	for _, at := range []time.Time{now, now.Add(-time.Hour)} {
		if good, err := s.LastGoodRCARun("rca-p", "rca-scenario", at, "", "passed", "valid"); err != nil || good != nil {
			t.Fatalf("%+v %v", good, err)
		}
	}
	if good, err := s.LastGoodRCARun("rca-p", "rca-scenario", now.Add(time.Hour), "", "breached", "valid"); err != nil || good != nil {
		t.Fatalf("%+v %v", good, err)
	}

	// An analysis from before the index is found, once, by its run's latest.
	complete("rca-hist-0", RCAStateCompleted, nil)
	old := complete("rca-hist-0", RCAStateCompleted, nil)
	pending, err := s.UnindexedRCAAnalyses("rca-p", "rca-scenario", 10)
	if err != nil || len(pending) != 1 || pending[0].ID != old || pending[0].CompletedAt == nil || string(pending[0].Payload) != `{"assessment":{}}` {
		t.Fatalf("%+v %v", pending, err)
	}
	for range 2 { // Two readers may find it at once.
		if err := s.IndexRCAAnalysis(old, concluded("d")); err != nil {
			t.Fatal(err)
		}
	}
	if pending, err := s.UnindexedRCAAnalyses("rca-p", "rca-scenario", 10); err != nil || len(pending) != 0 {
		t.Fatalf("%+v %v", pending, err)
	}
	if history, err = s.RCAScenarioHistory("rca-p", "rca-scenario", now, 10); err != nil || len(history) != 1 || history[0].AnalysisID != old || len(history[0].Hypotheses) != 1 || history[0].Hypotheses[0].CauseKey != "d" {
		t.Fatalf("%+v %v", history, err)
	}
	if err := s.IndexRCAAnalysis("missing", concluded("d")); err == nil {
		t.Fatal("an analysis that is not there was indexed")
	}

	// Runs that started together come one after the other, the last test ID first.
	if err := s.SaveTest(&TestRecord{ID: "rca-hist-00", ProjectID: "rca-p", ScenarioID: "rca-scenario", Name: "run", Status: "COMPLETE", StartTime: now}); err != nil {
		t.Fatal(err)
	}
	complete("rca-hist-00", RCAStateCompleted, concluded("a"))
	before, beforeTest := now.Add(time.Hour), ""
	for _, want := range []string{"rca-hist-00", "rca-hist-0", ""} {
		good, err := s.LastGoodRCARun("rca-p", "rca-scenario", before, beforeTest, "passed", "valid")
		if err != nil || (good == nil) != (want == "") || good != nil && good.TestID != want {
			t.Fatalf("before %s: %+v %v, want %q", beforeTest, good, err, want)
		}
		if good != nil {
			before, beforeTest = good.RunStartedAt, good.TestID
		}
	}

	// An imported analysis brings its rows; they all go with the run.
	if err := s.ImportCompletedRCAAnalysis(&RCAAnalysis{ProjectID: "rca-p", TestID: "rca-hist-2", State: RCAStateCompleted, InputDigest: digestA, CreatedAt: now, Payload: []byte(`{}`), Index: concluded("a")}, nil); err != nil {
		t.Fatal(err)
	}
	if n := countRCAIndex(t, s, "rca-hist-2"); n != 2 {
		t.Fatalf("%d rows of the imported analysis", n)
	}
	if err := s.DeleteTest("rca-hist-2"); err != nil {
		t.Fatal(err)
	}
	if n := countRCAIndex(t, s, "rca-hist-2"); n != 0 {
		t.Fatalf("%d rows outlived their run", n)
	}
	if err := s.DeleteProject("rca-p"); err != nil {
		t.Fatal(err)
	}
	if n := countRCAIndex(t, s, "rca-hist-0") + countRCAIndex(t, s, "rca-hist-1"); n != 0 {
		t.Fatalf("%d rows outlived their project", n)
	}
}
