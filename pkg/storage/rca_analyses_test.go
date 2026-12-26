package storage

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func rcaFixture(t *testing.T) (*SQLiteStore, time.Time) {
	t.Helper()
	s, err := NewSQLiteStore(filepath.Join(t.TempDir(), "rca.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s, seedRCAFixture(t, s)
}

// seedRCAFixture adds the projects and runs the root-cause tests use, on
// either backend.
func seedRCAFixture(t *testing.T, s *SQLiteStore) time.Time {
	t.Helper()
	requireProjectFixtures(t, s, "rca-p", "rca-other")
	now := time.Date(2026, 10, 5, 15, 0, 0, 0, time.UTC)
	for _, run := range []*TestRecord{
		{ID: "rca-run", ProjectID: "rca-p", Name: "run", Status: "COMPLETE", StartTime: now},
		{ID: "rca-other-run", ProjectID: "rca-other", Name: "other", Status: "COMPLETE", StartTime: now},
	} {
		if err := s.SaveTest(run); err != nil {
			t.Fatal(err)
		}
	}
	return now
}

var digestA, digestB = strings.Repeat("a", 64), strings.Repeat("b", 64)

func TestRCAAnalysisIsIdempotentPerInputDigest(t *testing.T) {
	s, now := rcaFixture(t)
	first, created, err := s.CreateRCAAnalysis("rca-p", "rca-run", digestA, []byte(`{"request":{}}`), now)
	if err != nil || !created || first.Revision != 1 || first.State != RCAStateQueued {
		t.Fatalf("first: %+v %v %v", first, created, err)
	}
	again, created, err := s.CreateRCAAnalysis("rca-p", "rca-run", digestA, []byte(`{"request":{}}`), now.Add(time.Minute))
	if err != nil || created || again.ID != first.ID {
		t.Fatalf("repeat POST created a second analysis: %+v %v %v", again, created, err)
	}
	other, created, err := s.CreateRCAAnalysis("rca-p", "rca-run", digestB, []byte(`{}`), now)
	if err != nil || !created || other.Revision != 2 {
		t.Fatalf("new inputs: %+v %v %v", other, created, err)
	}
	// A cancelled analysis does not block a new one with the same inputs.
	if ok, err := s.CancelRCAAnalysis("rca-p", "rca-run", first.ID, now); err != nil || !ok {
		t.Fatal(ok, err)
	}
	retried, created, err := s.CreateRCAAnalysis("rca-p", "rca-run", digestA, []byte(`{}`), now)
	if err != nil || !created || retried.Revision != 3 {
		t.Fatalf("retry after cancel: %+v %v %v", retried, created, err)
	}
	// Runs of other projects and malformed digests are refused.
	if _, _, err := s.CreateRCAAnalysis("rca-p", "rca-other-run", digestA, []byte(`{}`), now); err == nil {
		t.Fatal("another project's run accepted")
	}
	if _, _, err := s.CreateRCAAnalysis("rca-p", "rca-run", "abc", []byte(`{}`), now); err == nil {
		t.Fatal("malformed digest accepted")
	}
}

func TestRCAOwnerChangeMidJobRecordsOneOutcome(t *testing.T) {
	s, now := rcaFixture(t)
	analysis, _, err := s.CreateRCAAnalysis("rca-p", "rca-run", digestA, []byte(`{}`), now)
	if err != nil {
		t.Fatal(err)
	}
	claimed, err := s.ClaimRCAAnalysis("controller-a", now, time.Minute)
	if err != nil || claimed == nil || claimed.ID != analysis.ID || claimed.State != RCAStateRunning {
		t.Fatalf("claim: %+v %v", claimed, err)
	}
	if again, err := s.ClaimRCAAnalysis("controller-b", now.Add(30*time.Second), time.Minute); err != nil || again != nil {
		t.Fatalf("a live lease was taken over: %+v %v", again, err)
	}
	// controller-a stalls; after its lease expires controller-b takes over.
	takeover, err := s.ClaimRCAAnalysis("controller-b", now.Add(2*time.Minute), time.Minute)
	if err != nil || takeover == nil || takeover.ID != analysis.ID || takeover.Revision != analysis.Revision {
		t.Fatalf("takeover: %+v %v", takeover, err)
	}
	if ok, err := s.CompleteRCAAnalysisFenced(analysis.ID, "controller-b", RCAStateCompleted, []byte(`{"assessment":{"revision":1}}`), now.Add(3*time.Minute), "", "", 0); err != nil || !ok {
		t.Fatal(ok, err)
	}
	// The stalled owner's late result is rejected.
	if ok, err := s.CompleteRCAAnalysisFenced(analysis.ID, "controller-a", RCAStateCompleted, []byte(`{"assessment":{"revision":99}}`), now.Add(4*time.Minute), "", "", 0); err != nil || ok {
		t.Fatalf("stale owner completed: %v %v", ok, err)
	}
	latest, err := s.LatestCompletedRCAAnalysis("rca-p", "rca-run")
	if err != nil || latest == nil || latest.ID != analysis.ID || !strings.Contains(string(latest.Payload), `"revision":1`) || latest.CompletedAt == nil {
		t.Fatalf("latest: %+v %v", latest, err)
	}
	// A cancelled job's result is dropped too.
	cancelled, _, _ := s.CreateRCAAnalysis("rca-p", "rca-run", digestB, []byte(`{}`), now)
	if _, err := s.ClaimRCAAnalysis("controller-b", now.Add(5*time.Minute), time.Minute); err != nil {
		t.Fatal(err)
	}
	if ok, _ := s.CancelRCAAnalysis("rca-p", "rca-run", cancelled.ID, now.Add(5*time.Minute)); !ok {
		t.Fatal("running analysis not cancelled")
	}
	if ok, err := s.CompleteRCAAnalysisFenced(cancelled.ID, "controller-b", RCAStateCompleted, []byte(`{}`), now.Add(6*time.Minute), "", "", 0); err != nil || ok {
		t.Fatalf("cancelled analysis completed: %v %v", ok, err)
	}
	if got, _ := s.GetRCAAnalysis("rca-p", "rca-run", cancelled.ID); got.State != RCAStateCancelled {
		t.Fatalf("state %s", got.State)
	}
}

func TestRCAEvidenceRevisionsAppend(t *testing.T) {
	s, now := rcaFixture(t)
	if latest, err := s.LatestRCAEvidenceRevision("rca-p", "rca-run"); err != nil || latest != nil {
		t.Fatalf("no evidence yet: %+v %v", latest, err)
	}
	for i := 1; i <= 2; i++ {
		payload, _ := json.Marshal(map[string]int{"capture": i})
		revision, err := s.AppendRCAEvidenceRevision("rca-p", "rca-run", payload, now, nil)
		if err != nil || revision.Revision != int64(i) {
			t.Fatalf("revision %d: %+v %v", i, revision, err)
		}
	}
	latest, err := s.LatestRCAEvidenceRevision("rca-p", "rca-run")
	if err != nil || latest.Revision != 2 || string(latest.Payload) != `{"capture":2}` {
		t.Fatalf("latest: %+v %v", latest, err)
	}
	if first, err := s.GetRCAEvidenceRevision("rca-p", "rca-run", 1); err != nil || string(first.Payload) != `{"capture":1}` {
		t.Fatalf("first: %+v %v", first, err)
	}
	if _, err := s.AppendRCAEvidenceRevision("rca-p", "rca-run", []byte(`not json`), now, nil); err == nil {
		t.Fatal("invalid evidence accepted")
	}
}

func countRCARows(t *testing.T, s *SQLiteStore, test string) int {
	t.Helper()
	var analyses, evidence int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM rca_analyses WHERE test_id = ?`, test).Scan(&analyses); err != nil {
		t.Fatal(err)
	}
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM rca_evidence_revisions WHERE test_id = ?`, test).Scan(&evidence); err != nil {
		t.Fatal(err)
	}
	return analyses + evidence
}

func TestRCAHistoryFollowsTheRunTheProjectAndTheArchive(t *testing.T) {
	seed := func(t *testing.T) (*SQLiteStore, time.Time) {
		s, now := rcaFixture(t)
		if _, err := s.AppendRCAEvidenceRevision("rca-p", "rca-run", []byte(`{}`), now, nil); err != nil {
			t.Fatal(err)
		}
		if _, _, err := s.CreateRCAAnalysis("rca-p", "rca-run", digestA, []byte(`{}`), now); err != nil {
			t.Fatal(err)
		}
		if countRCARows(t, s, "rca-run") != 2 {
			t.Fatal("seed rows missing")
		}
		return s, now
	}
	t.Run("run deletion", func(t *testing.T) {
		s, _ := seed(t)
		if err := s.DeleteTest("rca-run"); err != nil {
			t.Fatal(err)
		}
		if n := countRCARows(t, s, "rca-run"); n != 0 {
			t.Fatalf("%d rows survived the run", n)
		}
	})
	t.Run("project deletion", func(t *testing.T) {
		s, _ := seed(t)
		if err := s.DeleteProject("rca-p"); err != nil {
			t.Fatal(err)
		}
		if n := countRCARows(t, s, "rca-run"); n != 0 {
			t.Fatalf("%d rows survived the project", n)
		}
	})
	t.Run("archive retention", func(t *testing.T) {
		s, now := seed(t)
		record := &RunArchiveRecord{TestID: "rca-run", SchemaVersion: "apexload.archive.v5", ArchivePath: "/archive/rca-run", ManifestPath: "/archive/rca-run/manifest.json", CreatedAt: now, CompletedAt: now}
		if err := s.SaveRunArchive(record); err != nil {
			t.Fatal(err)
		}
		saved, err := s.GetRunArchive("rca-run")
		if err != nil {
			t.Fatal(err)
		}
		// A completed assessment and its critique are the run's history; the
		// queued analysis, which would have read the archive, is cancelled.
		if _, _, err := s.CreateRCAAnalysis("rca-p", "rca-run", digestB, []byte(`{"inputs":{"evidence_revision":1}}`), now); err != nil {
			t.Fatal(err)
		}
		// The claim takes the oldest queued analysis, the seed's.
		claimed, err := s.ClaimRCAAnalysis("owner", now, time.Minute)
		if err != nil || claimed == nil {
			t.Fatal(claimed, err)
		}
		if ok, err := s.CompleteRCAAnalysisFenced(claimed.ID, "owner", RCAStateCompleted, []byte(`{"assessment":{}}`), now, "", "", 0); err != nil || !ok {
			t.Fatal(ok, err)
		}
		if _, err := s.CreateRCACritique(RCACritique{ID: "critique-1", ProjectID: "rca-p", TestID: "rca-run", AnalysisID: claimed.ID, CreatedBy: "analyst", Payload: []byte(`{"narrative":"kept"}`)}); err != nil {
			t.Fatal(err)
		}
		if ok, err := s.DeleteRunArchiveIfUnchanged(saved); err != nil || !ok {
			t.Fatal(ok, err)
		}
		states := map[string]int{}
		rows, err := s.db.Query(`SELECT state FROM rca_analyses WHERE test_id = ?`, "rca-run")
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var state string
			_ = rows.Scan(&state)
			states[state]++
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		rows.Close()
		var critiques, revisions int
		_ = s.db.QueryRow(`SELECT COUNT(*) FROM rca_critiques WHERE test_id = ?`, "rca-run").Scan(&critiques)
		_ = s.db.QueryRow(`SELECT COUNT(*) FROM rca_evidence_revisions WHERE test_id = ?`, "rca-run").Scan(&revisions)
		if states[RCAStateCompleted] != 1 || states[RCAStateCancelled] != 1 || states[RCAStateQueued] != 0 || critiques != 1 || revisions != 1 {
			t.Fatalf("after the archive: states %v, %d critiques, %d revisions", states, critiques, revisions)
		}
	})
}

// Failed and cancelled analyses are history, not cap: a run keeps queuing
// after fifty failures, and the oldest failures are pruned. Evidence
// revisions no live analysis cites are pruned before the cap refuses one.
func TestRCACapsCountLiveAnalysesAndCitedEvidence(t *testing.T) {
	s, now := rcaFixture(t)
	for i := 0; i < MaxRCARevisionsPerRun+5; i++ {
		digest := fmt.Sprintf("%064x", i+1)
		analysis, created, err := s.CreateRCAAnalysis("rca-p", "rca-run", digest, []byte(`{"inputs":{"evidence_revision":1}}`), now)
		if err != nil || !created {
			t.Fatalf("analysis %d: %v %v", i, created, err)
		}
		if ok, err := s.CancelRCAAnalysis("rca-p", "rca-run", analysis.ID, now); err != nil || !ok {
			t.Fatal(ok, err)
		}
	}
	var ended int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM rca_analyses WHERE test_id = ? AND state = ?`, "rca-run", RCAStateCancelled).Scan(&ended); err != nil || ended > MaxRCARevisionsPerRun {
		t.Fatalf("%d cancelled analyses kept (%v)", ended, err)
	}
	// Live analyses do count; they cite revisions 1 and 2.
	for i := 0; i < MaxRCARevisionsPerRun; i++ {
		if _, created, err := s.CreateRCAAnalysis("rca-p", "rca-run", fmt.Sprintf("%064x", 1000+i), []byte(fmt.Sprintf(`{"inputs":{"evidence_revision":%d}}`, 1+i%2)), now); err != nil || !created {
			t.Fatalf("live analysis %d: %v %v", i, created, err)
		}
	}
	if _, _, err := s.CreateRCAAnalysis("rca-p", "rca-run", fmt.Sprintf("%064x", 2000), []byte(`{}`), now); !errors.Is(err, ErrRCALimit) {
		t.Fatalf("live cap: %v", err)
	}
	// Evidence revisions: 1 and 2 are cited; the rest are pruned to make room.
	for i := 0; i < MaxRCARevisionsPerRun+3; i++ {
		if _, err := s.AppendRCAEvidenceRevision("rca-p", "rca-run", []byte(fmt.Sprintf(`{"n":%d}`, i)), now, nil); err != nil {
			t.Fatalf("evidence %d: %v", i, err)
		}
	}
	var revisions int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM rca_evidence_revisions WHERE test_id = ?`, "rca-run").Scan(&revisions); err != nil || revisions > MaxRCARevisionsPerRun {
		t.Fatalf("%d evidence revisions kept (%v)", revisions, err)
	}
	for _, cited := range []int64{1, 2} {
		if _, err := s.GetRCAEvidenceRevision("rca-p", "rca-run", cited); err != nil {
			t.Fatalf("cited revision %d pruned: %v", cited, err)
		}
	}
}

func TestRCAEvidenceReuseAndLeaseRenewal(t *testing.T) {
	s, now := rcaFixture(t)
	sameArchive := func(archive string) func(*RCAEvidenceRevision) bool {
		return func(latest *RCAEvidenceRevision) bool {
			return strings.Contains(string(latest.Payload), `"archive":"`+archive+`"`)
		}
	}
	first, err := s.AppendRCAEvidenceRevision("rca-p", "rca-run", []byte(`{"archive":"a","at":1}`), now, sameArchive("a"))
	if err != nil || first.Revision != 1 {
		t.Fatal(first, err)
	}
	reused, err := s.AppendRCAEvidenceRevision("rca-p", "rca-run", []byte(`{"archive":"a","at":2}`), now, sameArchive("a"))
	if err != nil || reused.Revision != 1 || string(reused.Payload) != `{"archive":"a","at":1}` {
		t.Fatalf("same evidence was not reused: %+v %v", reused, err)
	}
	if changed, err := s.AppendRCAEvidenceRevision("rca-p", "rca-run", []byte(`{"archive":"b"}`), now, sameArchive("b")); err != nil || changed.Revision != 2 {
		t.Fatalf("changed evidence: %+v %v", changed, err)
	}

	analysis, _, _ := s.CreateRCAAnalysis("rca-p", "rca-run", digestA, []byte(`{}`), now)
	if _, err := s.ClaimRCAAnalysis("owner", now, time.Minute); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.RenewRCAAnalysis(analysis.ID, "owner", now.Add(50*time.Second), time.Minute); err != nil || !ok {
		t.Fatal(ok, err)
	}
	// Renewed, the lease survives past its first expiry.
	if other, err := s.ClaimRCAAnalysis("other", now.Add(90*time.Second), time.Minute); err != nil || other != nil {
		t.Fatalf("renewed lease taken over: %+v %v", other, err)
	}
	if ok, _ := s.RenewRCAAnalysis(analysis.ID, "not-the-owner", now, time.Minute); ok {
		t.Fatal("another owner renewed the lease")
	}
}

func TestRCACompletionIsFencedByTheExecutionTerm(t *testing.T) {
	s, now := rcaFixture(t)
	analysis, _, _ := s.CreateRCAAnalysis("rca-p", "rca-run", digestA, []byte(`{}`), now)
	if _, err := s.ClaimRCAAnalysis("job-owner", time.Now(), time.Hour); err != nil {
		t.Fatal(err)
	}
	ok, lease, err := s.TryAcquireSchedulerLeaseTerm("controller-execution-leader", "leader-1", time.Now(), time.Minute)
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	// A deposed term records nothing; the current term does.
	if done, err := s.CompleteRCAAnalysisFenced(analysis.ID, "job-owner", RCAStateCompleted, []byte(`{}`), now, "controller-execution-leader", "leader-1", lease.Generation+1); err != nil || done {
		t.Fatalf("stale term completed: %v %v", done, err)
	}
	if done, err := s.CompleteRCAAnalysisFenced(analysis.ID, "job-owner", RCAStateCompleted, []byte(`{}`), now, "controller-execution-leader", "leader-1", lease.Generation); err != nil || !done {
		t.Fatalf("current term: %v %v", done, err)
	}
}

func TestRCALegacyRunWithoutProjectBelongsToTheDefaultProject(t *testing.T) {
	s, now := rcaFixture(t)
	if err := s.SaveTest(&TestRecord{ID: "legacy-run", Name: "legacy", Status: "COMPLETE", StartTime: now}); err != nil {
		t.Fatal(err)
	}
	// SaveTest stores the default project; the column refuses the legacy
	// NULL spelling (WP4.1).
	if _, err := s.db.Exec(`UPDATE tests SET project_id = NULL WHERE id = ?`, "legacy-run"); err == nil {
		t.Fatal("a run's project was set to NULL")
	}
	if _, created, err := s.CreateRCAAnalysis(DefaultProjectID, "legacy-run", digestA, []byte(`{}`), now); err != nil || !created {
		t.Fatalf("legacy run: %v %v", created, err)
	}
}

func TestRCADecisionsHaveTheirOwnDefinitionBudgets(t *testing.T) {
	s, _ := rcaFixture(t)
	for kind, body := range map[string]string{
		AnalysisDefinitionKindRCAMapping:    `{"dependency":"x","provider":"dynatrace","entity_id":"E","decision":"approved"}`,
		AnalysisDefinitionKindRCAMetricKind: `{"source_id":"prom","metric":"m","kind":"cpu"}`,
	} {
		definition := json.RawMessage(body)
		for i := 0; i < 1000; i++ {
			if _, err := s.SaveAnalysisDefinition(AnalysisDefinition{ID: fmt.Sprintf("%s-%04d", kind, i), ProjectID: "rca-p", Kind: kind, Name: "decision", Definition: definition}, 0); err != nil {
				t.Fatal(kind, i, err)
			}
		}
		if _, err := s.SaveAnalysisDefinition(AnalysisDefinition{ID: kind + "-over", ProjectID: "rca-p", Kind: kind, Name: "decision", Definition: definition}, 0); err == nil {
			t.Fatalf("%s over the budget saved", kind)
		}
	}
	// A full set of decisions leaves the other definitions' budget alone.
	if _, err := s.SaveAnalysisDefinition(AnalysisDefinition{ID: "comparison", ProjectID: "rca-p", Kind: "comparison", Name: "comparison", Definition: json.RawMessage(`{}`)}, 0); err != nil {
		t.Fatal(err)
	}
}

func TestRCAClaimPrefersRequestsAndKeepsASlotFromAutomaticAnalyses(t *testing.T) {
	s, now := rcaFixture(t)
	exerciseRCAClaimPriority(t, s, now)
}

// exerciseRCAClaimPriority checks the claim order (expired leases, then
// requests, then automatic analyses, one at a time) and a request's
// promotion of a queued automatic analysis.
func exerciseRCAClaimPriority(t *testing.T, s *SQLiteStore, now time.Time) {
	t.Helper()
	for _, run := range []string{"rca-run-2", "rca-run-3"} {
		if err := s.SaveTest(&TestRecord{ID: run, ProjectID: "rca-p", Name: run, Status: "COMPLETE", StartTime: now}); err != nil {
			t.Fatal(err)
		}
	}
	auto1, _, err := s.CreateRCAAnalysisWithOrigin("rca-p", "rca-run", digestA, RCAOriginAutomatic, []byte(`{}`), now)
	if err != nil || auto1.Origin != RCAOriginAutomatic {
		t.Fatalf("automatic analysis = %+v, %v", auto1, err)
	}
	auto2, _, err := s.CreateRCAAnalysisWithOrigin("rca-p", "rca-run-2", digestA, RCAOriginAutomatic, []byte(`{}`), now.Add(time.Second))
	if err != nil {
		t.Fatal(err)
	}
	requested, _, err := s.CreateRCAAnalysis("rca-p", "rca-run-3", digestA, []byte(`{}`), now.Add(2*time.Second))
	if err != nil || requested.Origin != RCAOriginRequested {
		t.Fatalf("requested analysis = %+v, %v", requested, err)
	}
	// The newer request is claimed before the older automatic analyses.
	first, err := s.ClaimRCAAnalysis("worker", now.Add(3*time.Second), time.Minute)
	if err != nil || first == nil || first.ID != requested.ID {
		t.Fatalf("first claim = %+v, %v; want the request", first, err)
	}
	second, err := s.ClaimRCAAnalysis("worker", now.Add(3*time.Second), time.Minute)
	if err != nil || second == nil || second.ID != auto1.ID {
		t.Fatalf("second claim = %+v, %v; want the oldest automatic analysis", second, err)
	}
	// One automatic analysis holds a live lease, so the next waits.
	if third, err := s.ClaimRCAAnalysis("worker", now.Add(4*time.Second), time.Minute); err != nil || third != nil {
		t.Fatalf("third claim = %+v, %v; want none while an automatic analysis runs", third, err)
	}
	if ok, err := s.CompleteRCAAnalysisFenced(requested.ID, "worker", RCAStateCompleted, []byte(`{}`), now.Add(5*time.Second), "", "", 0); err != nil || !ok {
		t.Fatalf("complete request = %v, %v", ok, err)
	}
	// Once that lease expires the expired job is taken over first.
	takeover, err := s.ClaimRCAAnalysis("other", now.Add(2*time.Minute), time.Minute)
	if err != nil || takeover == nil || takeover.ID != auto1.ID {
		t.Fatalf("takeover = %+v, %v; want the expired automatic analysis", takeover, err)
	}
	if done, err := s.CompleteRCAAnalysisFenced(auto1.ID, "other", RCAStateCompleted, []byte(`{}`), now.Add(2*time.Minute), "", "", 0); err != nil || !done {
		t.Fatalf("complete = %v, %v", done, err)
	}
	next, err := s.ClaimRCAAnalysis("worker", now.Add(2*time.Minute), time.Minute)
	if err != nil || next == nil || next.ID != auto2.ID {
		t.Fatalf("after completion claim = %+v, %v; want the second automatic analysis", next, err)
	}
	// A request for the inputs of a queued automatic analysis moves it ahead
	// of the automatic queue: it is claimed while another automatic one runs.
	auto3, _, err := s.CreateRCAAnalysisWithOrigin("rca-p", "rca-run-3", digestB, RCAOriginAutomatic, []byte(`{}`), now.Add(2*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if waiting, err := s.ClaimRCAAnalysis("worker", now.Add(2*time.Minute), time.Minute); err != nil || waiting != nil {
		t.Fatalf("claim while an automatic analysis runs = %+v, %v; want none", waiting, err)
	}
	promoted, created, err := s.CreateRCAAnalysis("rca-p", "rca-run-3", digestB, []byte(`{}`), now.Add(2*time.Minute))
	if err != nil || created || promoted.ID != auto3.ID || promoted.Origin != RCAOriginRequested {
		t.Fatalf("request for a queued automatic analysis = %+v created=%v, %v", promoted, created, err)
	}
	if claimed, err := s.ClaimRCAAnalysis("worker", now.Add(2*time.Minute), time.Minute); err != nil || claimed == nil || claimed.ID != auto3.ID || claimed.Origin != RCAOriginRequested {
		t.Fatalf("claim after the request = %+v, %v; want the promoted analysis", claimed, err)
	}
	// An identical automatic request keeps the existing analysis and its origin.
	again, created, err := s.CreateRCAAnalysisWithOrigin("rca-p", "rca-run-3", digestA, RCAOriginAutomatic, []byte(`{}`), now.Add(3*time.Minute))
	if err != nil || created || again.ID != requested.ID || again.Origin != RCAOriginRequested {
		t.Fatalf("identical automatic request = %+v created=%v, %v", again, created, err)
	}
	if _, _, err := s.CreateRCAAnalysisWithOrigin("rca-p", "rca-run", digestB, "manual", []byte(`{}`), now); err == nil {
		t.Fatal("an unknown origin was accepted")
	}
}

func TestLatestRCAAnalysesReturnsEachRunsNewestAndNewestCompleted(t *testing.T) {
	s, now := rcaFixture(t)
	exerciseLatestRCAAnalyses(t, s, now)
}

// exerciseLatestRCAAnalyses checks a batch read of runs' newest and newest
// completed analyses.
func exerciseLatestRCAAnalyses(t *testing.T, s *SQLiteStore, now time.Time) {
	t.Helper()
	if err := s.SaveTest(&TestRecord{ID: "rca-run-2", ProjectID: "rca-p", Name: "two", Status: "COMPLETE", StartTime: now}); err != nil {
		t.Fatal(err)
	}
	done, _, _ := s.CreateRCAAnalysis("rca-p", "rca-run", digestA, []byte(`{"assessment":{"outcome":"supported"}}`), now)
	if _, err := s.ClaimRCAAnalysis("w", now, time.Minute); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.CompleteRCAAnalysisFenced(done.ID, "w", RCAStateCompleted, []byte(`{"assessment":{"outcome":"supported"}}`), now, "", "", 0); err != nil || !ok {
		t.Fatalf("complete = %v, %v", ok, err)
	}
	queued, _, _ := s.CreateRCAAnalysisWithOrigin("rca-p", "rca-run", digestB, RCAOriginAutomatic, []byte(`{"request":{}}`), now.Add(time.Minute))
	got, err := s.LatestRCAAnalyses("rca-p", []string{"rca-run", "rca-run-2", "rca-run", "rca-other-run"})
	if err != nil {
		t.Fatal(err)
	}
	entry, ok := got["rca-run"]
	if !ok || entry.Latest == nil || entry.Latest.ID != queued.ID || entry.Latest.Origin != RCAOriginAutomatic || entry.Completed == nil || entry.Completed.ID != done.ID {
		t.Fatalf("rca-run = %+v", entry)
	}
	if string(entry.Latest.Payload) != "{}" || string(entry.Completed.Payload) != "{}" {
		t.Fatalf("payloads latest=%s completed=%s; neither is read", entry.Latest.Payload, entry.Completed.Payload)
	}
	if _, ok := got["rca-run-2"]; ok {
		t.Fatal("a run without analyses has an entry")
	}
	if _, ok := got["rca-other-run"]; ok {
		t.Fatal("another project's run was returned")
	}
	ids := make([]string, maxRCABatchRuns+1)
	for i := range ids {
		ids[i] = fmt.Sprintf("run-%d", i)
	}
	if _, err := s.LatestRCAAnalyses("rca-p", ids); err == nil {
		t.Fatal("an oversized batch was accepted")
	}
}

func TestRecentCompletedRCAAnalysesListsEachRunsNewestCompleted(t *testing.T) {
	s, now := rcaFixture(t)
	exerciseRecentCompletedRCAAnalyses(t, s, now)
}

// exerciseRecentCompletedRCAAnalyses checks the project-wide read of runs'
// newest completed analyses.
func exerciseRecentCompletedRCAAnalyses(t *testing.T, s *SQLiteStore, now time.Time) {
	t.Helper()
	complete := func(project, run, digest string, at time.Time) string {
		t.Helper()
		analysis, _, err := s.CreateRCAAnalysis(project, run, digest, []byte(`{}`), at)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.ClaimRCAAnalysis("w", at, time.Minute); err != nil {
			t.Fatal(err)
		}
		if ok, err := s.CompleteRCAAnalysisFenced(analysis.ID, "w", RCAStateCompleted, []byte(`{"assessment":{}}`), at, "", "", 0); err != nil || !ok {
			t.Fatalf("complete = %v, %v", ok, err)
		}
		return analysis.ID
	}
	if err := s.SaveTest(&TestRecord{ID: "rca-run-2", ProjectID: "rca-p", Name: "two", Status: "COMPLETE", StartTime: now}); err != nil {
		t.Fatal(err)
	}
	oldest := complete("rca-p", "rca-run", digestA, now)
	second := complete("rca-p", "rca-run-2", digestA, now.Add(time.Minute))
	first := complete("rca-p", "rca-run", digestB, now.Add(2*time.Minute))
	complete("rca-other", "rca-other-run", digestA, now.Add(3*time.Minute))
	// A queued newer analysis does not displace the completed one.
	if _, _, err := s.CreateRCAAnalysis("rca-p", "rca-run", strings.Repeat("c", 64), []byte(`{}`), now.Add(4*time.Minute)); err != nil {
		t.Fatal(err)
	}
	newest, err := s.GetRCAAnalysis("rca-p", "rca-run", first)
	if err != nil {
		t.Fatal(err)
	}
	earlier, err := s.CompletedRCAAnalysisBefore("rca-p", "rca-run", newest.Revision)
	if err != nil || earlier == nil || earlier.ID != oldest || string(earlier.Payload) != `{"assessment":{}}` {
		t.Fatalf("before the newest: %+v %v", earlier, err)
	}
	if none, err := s.CompletedRCAAnalysisBefore("rca-p", "rca-run", earlier.Revision); err != nil || none != nil {
		t.Fatalf("before the oldest: %+v %v", none, err)
	}
	got, err := s.RecentCompletedRCAAnalyses("rca-p", 50)
	if err != nil || len(got) != 2 || got[0].ID != first || got[1].ID != second || string(got[0].Payload) != "{}" {
		t.Fatalf("%+v %v", got, err)
	}
	if got, err = s.RecentCompletedRCAAnalyses("rca-p", 1); err != nil || len(got) != 1 || got[0].ID != first {
		t.Fatalf("limited: %+v %v", got, err)
	}
	for _, limit := range []int{0, maxRCABatchRuns + 1} {
		if _, err := s.RecentCompletedRCAAnalyses("rca-p", limit); err == nil {
			t.Fatalf("limit %d accepted", limit)
		}
	}
}
