package storage

import (
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestGitHubCheckSummaryRefreshes(t *testing.T) {
	s, now := rcaFixture(t)
	exerciseGitHubCheckSummaryRefreshes(t, s, now)
}

// A completed Check is listed while its summary lacks the run's newest ended
// analysis, and recording one never touches what the Check concluded.
func exerciseGitHubCheckSummaryRefreshes(t *testing.T, s *SQLiteStore, now time.Time) {
	t.Helper()
	link := &GitHubCheckLink{ID: uuid.NewSHA1(uuid.NameSpaceURL, []byte("apexload-ci-check:rca-run")).String(), Kind: "ci", TestID: "rca-run",
		Owner: "octo", Repo: "apex", CommitSHA: "sha", CheckRunID: 7, CheckRunURL: "https://github.example/7", Status: "in_progress"}
	save := func() {
		t.Helper()
		if err := s.SaveGitHubCheckLink(link); err != nil {
			t.Fatal(err)
		}
	}
	pending := func(since time.Time) string {
		t.Helper()
		refreshes, err := s.ListGitHubCheckSummaryRefreshes(since, 10, nil)
		if err != nil || len(refreshes) > 1 {
			t.Fatalf("%+v %v", refreshes, err)
		}
		if len(refreshes) == 0 {
			return ""
		}
		if refreshes[0].Link.ID != link.ID || refreshes[0].Link.Conclusion != "failure" {
			t.Fatalf("%+v", refreshes[0].Link)
		}
		return refreshes[0].AnalysisID
	}
	mark := func(conclusion, analysis string, want bool) {
		t.Helper()
		if ok, err := s.MarkGitHubCheckSummaryPublished(link.ID, conclusion, analysis); err != nil || ok != want {
			t.Fatalf("mark %s %s: %v %v", conclusion, analysis, ok, err)
		}
	}
	end := func(digest, state string, at time.Time) string {
		t.Helper()
		created, _, err := s.CreateRCAAnalysis("rca-p", "rca-run", strings.Repeat(digest, 64), []byte(`{}`), at)
		if err != nil {
			t.Fatal(err)
		}
		if state == RCAStateQueued {
			return created.ID
		}
		if _, err := s.ClaimRCAAnalysis("w", at, time.Minute); err != nil {
			t.Fatal(err)
		}
		if ok, err := s.CompleteRCAAnalysisFenced(created.ID, "w", state, []byte(`{}`), at, "", "", 0); err != nil || !ok {
			t.Fatal(ok, err)
		}
		return created.ID
	}
	since := now.Add(-time.Hour)

	save()
	failed := end("a", RCAStateFailed, now)
	if got := pending(since); got != "" {
		t.Fatalf("an open Check is listed for %s", got)
	}
	mark("failure", failed, false)
	link.Status, link.Conclusion = "completed", "failure"
	save()
	if got := pending(since); got != failed {
		t.Fatalf("listed %q, want the failed analysis", got)
	}
	// Whoever holds another conclusion records nothing.
	mark("success", failed, false)
	mark("failure", failed, true)
	if got := pending(since); got != "" {
		t.Fatalf("listed again for %s", got)
	}

	first := end("b", RCAStateCompleted, now.Add(time.Minute))
	end("c", RCAStateFailed, now.Add(2*time.Minute))
	end("d", RCAStateQueued, now.Add(3*time.Minute))
	if got := pending(since); got != first {
		t.Fatalf("listed %q, want the newest completed %s", got, first)
	}
	if got := pending(now.Add(time.Hour)); got != "" {
		t.Fatalf("an analysis that ended before is listed: %s", got)
	}
	// One that waits takes no place in the list from another, though it is older.
	second := *link
	second.ID, second.TestID = uuid.NewSHA1(uuid.NameSpaceURL, []byte("apexload-ci-check:rca-other-run")).String(), "rca-other-run"
	if err := s.SaveGitHubCheckLink(&second); err != nil {
		t.Fatal(err)
	}
	other, _, err := s.CreateRCAAnalysis("rca-other", "rca-other-run", strings.Repeat("e", 64), []byte(`{}`), now)
	if err != nil {
		t.Fatal(err)
	}
	for claimed := ""; claimed != other.ID; {
		next, err := s.ClaimRCAAnalysis("w", now, time.Minute)
		if err != nil || next == nil {
			t.Fatal(next, err)
		}
		claimed = next.ID
	}
	if ok, err := s.CompleteRCAAnalysisFenced(other.ID, "w", RCAStateCompleted, []byte(`{}`), now, "", "", 0); err != nil || !ok {
		t.Fatal(ok, err)
	}
	for name, tc := range map[string]struct {
		waits, want string
	}{"none waits": {"", first}, "the older waits": {first, other.ID}} {
		listed, err := s.ListGitHubCheckSummaryRefreshes(since, 1, func(r GitHubCheckSummaryRefresh) bool { return r.AnalysisID == tc.waits })
		if err != nil || len(listed) != 1 || listed[0].AnalysisID != tc.want {
			t.Fatalf("%s: %+v %v", name, listed, err)
		}
	}
	if ok, err := s.MarkGitHubCheckSummaryPublished(second.ID, "failure", other.ID); err != nil || !ok {
		t.Fatal(ok, err)
	}
	mark("FAILURE", first, true)
	// A save that knows the same analysis keeps it.
	link.SummaryAnalysisID = first
	save()
	stored, err := s.GetGitHubCheckLink(link.ID)
	if err != nil || stored.SummaryAnalysisID != first || stored.Status != "completed" || stored.Conclusion != "failure" || pending(since) != "" {
		t.Fatalf("%+v %v", stored, err)
	}
	// Another completion sent its summary without the analysis, perhaps last.
	link.SummaryAnalysisID = ""
	save()
	if got := pending(since); got != first {
		t.Fatalf("after a concurrent completion: listed %q, want %s", got, first)
	}
	if _, err := s.MarkGitHubCheckSummaryPublished(link.ID, "failure", ""); err == nil {
		t.Fatal("no analysis was recorded")
	}
}
