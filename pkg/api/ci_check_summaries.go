package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

// A run's root-cause analysis usually ends after its Check has completed. The
// refresh here then publishes the Check's summary again, with the analysis in it.
// It resends the conclusion the Check already has and can write no other, so what
// a branch rule reads never changes. github_check_links.summary_analysis_id holds
// the analysis the summary was last published with, so each is published once and
// a crash before that is recorded repeats the refresh.

const (
	ciCheckSummaryBatch = 100
	// ciCheckSummaryWindow is how long after an analysis ended its refresh is
	// tried: a Check that GitHub or the project no longer lets change is then
	// left as it is.
	ciCheckSummaryWindow = 72 * time.Hour
	// ciCheckSummaryRetry separates the first two attempts for one analysis, and
	// each further one takes twice as long up to ciCheckSummaryMaxRetry.
	ciCheckSummaryRetry    = 5 * time.Minute
	ciCheckSummaryMaxRetry = 6 * time.Hour
)

// errCICheckSummaryWaits says a Check's summary has nothing to be refreshed with
// for now.
var errCICheckSummaryWaits = errors.New("the Check's summary is not to be refreshed yet")

// ciCheckSummaryRefresher is the refresh's state in this process.
type ciCheckSummaryRefresher struct {
	wakeOnce sync.Once
	wake     chan struct{}
	// mu makes one refresh at a time, so none is sent twice.
	mu sync.Mutex
	// retries holds what was tried and not published, by link and analysis.
	retries map[string]ciCheckSummaryAttempt
	// pausedUntil is when GitHub's rate limit lets the refresh go on.
	pausedUntil time.Time
}

type ciCheckSummaryAttempt struct {
	// next is when the refresh is tried again, wait after the last attempt.
	next time.Time
	wait time.Duration
}

func (r *ciCheckSummaryRefresher) wakeSignal() chan struct{} {
	r.wakeOnce.Do(func() { r.wake = make(chan struct{}, 1) })
	return r.wake
}

// wakeCICheckSummaryRefresh has the refresh look for an analysis that just ended.
// The periodic pass finds it too, on whichever controller leads.
func (s *Server) wakeCICheckSummaryRefresh() {
	select {
	case s.ciCheckSummaries.wakeSignal() <- struct{}{}:
	default:
	}
}

// refreshCIGitHubCheckSummaries publishes the summaries of completed Checks whose
// run has an analysis they lack.
func (s *Server) refreshCIGitHubCheckSummaries(ctx context.Context) {
	if s == nil || s.runner == nil || !s.isPrimaryExecutionLeader() {
		return
	}
	store, ok := s.githubEnterpriseStore()
	if !ok {
		return
	}
	leaderCtx, cancelLeader := s.runner.executionOperationContext(ctx)
	defer cancelLeader()
	refresher := &s.ciCheckSummaries
	refresher.mu.Lock()
	defer refresher.mu.Unlock()
	now := time.Now()
	if leaderCtx.Err() != nil || now.Before(refresher.pausedUntil) {
		return
	}
	for key, attempt := range refresher.retries {
		if now.Sub(attempt.next) > ciCheckSummaryMaxRetry {
			delete(refresher.retries, key) // Published since, or no longer listed.
		}
	}
	attemptKey := func(refresh storage.GitHubCheckSummaryRefresh) string {
		return refresh.Link.ID + "/" + refresh.AnalysisID
	}
	refreshes, err := store.ListGitHubCheckSummaryRefreshes(now.Add(-ciCheckSummaryWindow), ciCheckSummaryBatch, func(refresh storage.GitHubCheckSummaryRefresh) bool {
		return now.Before(refresher.retries[attemptKey(refresh)].next)
	})
	if err != nil {
		slog.Warn("failed to list GitHub Checks whose summary lacks an analysis", "error", err)
		return
	}
	phaseCtx, cancelPhase := context.WithTimeout(leaderCtx, ciGitHubCheckPhaseTimeout)
	defer cancelPhase()
	for _, refresh := range refreshes {
		if phaseCtx.Err() != nil {
			return
		}
		key := attemptKey(refresh)
		attempt := refresher.retries[key]
		attemptCtx, cancel := context.WithTimeout(phaseCtx, ciGitHubCheckAttemptTimeout)
		err := s.refreshCIGitHubCheckSummary(attemptCtx, store, refresh)
		cancel()
		if leaderCtx.Err() != nil {
			return
		}
		if err == nil {
			delete(refresher.retries, key)
			continue
		}
		if refresher.retries == nil {
			refresher.retries = map[string]ciCheckSummaryAttempt{}
		}
		attempt.wait = min(max(2*attempt.wait, ciCheckSummaryRetry), ciCheckSummaryMaxRetry)
		attempt.next = time.Now().Add(attempt.wait)
		refresher.retries[key] = attempt
		touchCIGitHubCheckLink(store, refresh.Link)
		if errors.Is(err, errCICheckSummaryWaits) {
			continue
		}
		slog.Warn("a completed GitHub Check's summary was not refreshed", "test_id", refresh.Link.TestID, "analysis_id", refresh.AnalysisID, "error", err)
		var refused *githubAPIError
		if errors.As(err, &refused) && refused.RetryAfter > 0 {
			refresher.pausedUntil = time.Now().Add(refused.RetryAfter)
			return
		}
	}
}

// refreshCIGitHubCheckSummary rebuilds one completed Check's summary and publishes
// it under the conclusion the Check has. A run that is now judged otherwise keeps
// the summary it had, for that is what the conclusion rests on.
func (s *Server) refreshCIGitHubCheckSummary(ctx context.Context, store storage.GitHubEnterpriseStore, refresh storage.GitHubCheckSummaryRefresh) error {
	test, exists := s.runner.GetTest(refresh.Link.TestID)
	if !exists || !ciRunTerminal(test.Status) {
		return errCICheckSummaryWaits
	}
	metadata, err := decodeCIRunMetadata(test.MaterializationKey)
	if err != nil {
		return err
	}
	if !metadata.PublishCheck {
		return errCICheckSummaryWaits
	}
	link, err := storedCIGitHubCheckForRun(store, test, metadata)
	if err != nil {
		return err
	}
	if link == nil || !strings.EqualFold(strings.TrimSpace(link.Status), "completed") || strings.TrimSpace(link.Conclusion) == "" {
		return errCICheckSummaryWaits
	}
	conclusion := strings.TrimSpace(link.Conclusion)
	// Reading the run's archive costs more than this, so this is first.
	if _, err := ciCheckSummaryAnalysis(s.ciRunRootCause(ctx, test), refresh.AnalysisID); err != nil {
		return err
	}
	response, metadata, err := s.evaluateCIRunResponse(ctx, test)
	if err != nil {
		return err
	}
	settleCIGitHubCheckResponse(&response, metadata)
	published, err := ciCheckSummaryAnalysis(response.RootCause, refresh.AnalysisID)
	if err != nil {
		return err
	}
	settings, err := s.githubSettingsForCICheckSource(metadata.Source)
	if err != nil {
		return err
	}
	if metadata.CheckInstallationID <= 0 {
		return errors.New("controller GitHub App installation is unavailable")
	}
	client, err := s.githubInstallationClient(ctx, settings, metadata.CheckInstallationID, link.Owner, link.Repo)
	if err != nil {
		return err
	}
	if err := ciCheckSummaryRefusal(response, conclusion, func() (*githubCheckRun, error) {
		return client.GetCheckRun(ctx, link.Owner, link.Repo, link.CheckRunID)
	}); err != nil {
		return err
	}
	updated, err := client.UpdateCheckRun(ctx, link.Owner, link.Repo, link.CheckRunID, ciGitHubCheckName, "completed", conclusion, ciGitHubCheckSummary(test, response, metadata), response.ReportURL)
	if err != nil {
		return err
	}
	if err := validateCompletedCIGitHubCheck(updated, link, test, metadata, conclusion); err != nil {
		return err
	}
	return s.runner.trackDurableWrite(func() error {
		marked, err := store.MarkGitHubCheckSummaryPublished(link.ID, conclusion, published)
		if err == nil && !marked {
			err = errors.New("the GitHub Check link is no longer completed with its conclusion")
		}
		return err
	})
}

// ciCheckSummaryRefusal says why a settled response may not replace a completed
// Check's summary, or is nil: the run must still be judged what the Check says it
// was. current reads the Check; it is asked only when its conclusion does not tell,
// for runs fail for several reasons and the link keeps only that it did.
func ciCheckSummaryRefusal(response ciRunResponse, conclusion string, current func() (*githubCheckRun, error)) error {
	if !response.terminalEvidenceVerified || response.Outcome == "monitoring_pending" {
		// An archive that cannot be read for now says nothing of the run.
		return errCICheckSummaryWaits
	}
	now := ciGitHubCheckConclusion(response)
	if !strings.EqualFold(now, conclusion) {
		return fmt.Errorf("the run is now judged %q, which is not the Check's conclusion %q", response.Outcome, conclusion)
	}
	if now != "failure" {
		return nil
	}
	check, err := current()
	if err != nil {
		return err
	}
	if !strings.Contains(check.Output.Summary, ciGitHubCheckOutcomeRow(response.Outcome)) {
		return fmt.Errorf("the run is now judged %q, which is not what the Check says", response.Outcome)
	}
	return nil
}

// ciCheckSummaryAnalysis is the analysis a summary with this root cause has: the
// completed one it states or, when none has completed, the ended one it was
// asked for.
func ciCheckSummaryAnalysis(rootCause *ciRunRootCause, ended string) (string, error) {
	switch {
	case rootCause == nil:
		return "", errCICheckSummaryWaits // The project presents none.
	case rootCause.AnalysisID != "":
		return rootCause.AnalysisID, nil
	case rootCause.State == storage.RCAStateFailed || rootCause.State == storage.RCAStateCancelled:
		return ended, nil
	case rootCause.State == storage.RCAStateCompleted:
		return "", errors.New("the completed root-cause analysis could not be read")
	}
	return "", errCICheckSummaryWaits // Another analysis is under way.
}
