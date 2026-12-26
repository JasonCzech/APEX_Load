package api

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/rca"
	"github.com/jasonczech/apexload/pkg/storage"
)

// rcaBaselineSelectionTimeout bounds choosing an automatic baseline.
const rcaBaselineSelectionTimeout = 60 * time.Second

// Reasons an automatic baseline could not be chosen.
const (
	reasonSelectionFailed         = "selection_failed"
	reasonSelectionTimedOut       = "selection_timed_out"
	reasonSelectedBaselineChanged = "selected_baseline_changed"
	reasonCurrentRunUnverified    = "current_run_unverified"
)

// limitationRollingBaselineCut: some of the runs of the rolling baseline were
// not read.
const limitationRollingBaselineCut = "rolling_baseline_cut"

// errNoRCACandidate means that a run listed as a candidate is none, for good.
var errNoRCACandidate = errors.New("the run is no longer one of the scenario, or its archive is not of it")

// rcaRunBaselineStore reads the earlier runs of a scenario.
type rcaRunBaselineStore interface {
	storage.BrowserBaselineCandidateStore
	GetTestContext(context.Context, string) (*storage.TestRecord, error)
	GetRunArchiveContext(context.Context, string) (*storage.RunArchiveRecord, error)
}

// automaticRCABaseline chooses the baseline of an automatic analysis. It
// always answers: a selection that fails says so in its receipt, and the
// analysis goes on without a baseline.
func (s *Server) automaticRCABaseline(ctx context.Context, project, testID string, record *storage.RunArchiveRecord, manifest *RunArchiveManifest) *rca.RunBaselineSelection {
	selecting, cancel := context.WithTimeout(ctx, rcaBaselineSelectionTimeout)
	defer cancel()
	selection, err := s.selectRCARunBaseline(selecting, project, testID, record, manifest)
	if err == nil {
		return selection
	}
	reason := reasonSelectionFailed
	if errors.Is(selecting.Err(), context.DeadlineExceeded) {
		reason = reasonSelectionTimedOut
	}
	slog.Warn("no automatic baseline could be chosen for a root-cause analysis", "test_id", testID, "reason", reason, "error", err)
	return unavailableRCABaseline(reason)
}

func unavailableRCABaseline(reason string) *rca.RunBaselineSelection {
	return &rca.RunBaselineSelection{Version: rca.BaselineSelectionVersion, Status: rca.BaselineSelectionIncomplete, Reasons: []string{reason}}
}

// selectRCARunBaseline reads the scenario's earlier runs for
// rca.SelectRunBaseline. A run it cannot read is no baseline, and when it
// then chooses none the selection is incomplete, as that run may have been one;
// only its own context, or an inventory that cannot be listed, stops it.
func (s *Server) selectRCARunBaseline(ctx context.Context, project, testID string, record *storage.RunArchiveRecord, manifest *RunArchiveManifest) (*rca.RunBaselineSelection, error) {
	store, ok := s.store.(rcaRunBaselineStore)
	if !ok {
		return nil, errors.New("the runs of a scenario cannot be listed")
	}
	current, err := store.GetTestContext(ctx, testID)
	if err != nil {
		return nil, err
	}
	if current == nil || current.ID != testID || normalizeProjectID(current.ProjectID) != project || archiveRunStarted(manifest).IsZero() {
		return unavailableRCABaseline(reasonCurrentRunUnverified), nil
	}
	// Every run without a scenario would be a candidate for every other.
	if strings.TrimSpace(current.ScenarioID) == "" {
		return &rca.RunBaselineSelection{Version: rca.BaselineSelectionVersion, Status: rca.BaselineScenarioUnrecorded}, nil
	}
	if !browserSelectionArchiveIdentity(current, record, manifest, s.store) {
		return unavailableRCABaseline(reasonCurrentRunUnverified), nil
	}
	query := storage.BrowserBaselineCandidateQuery{ProjectID: project, ApplicationID: current.ApplicationID, ScenarioID: current.ScenarioID, CurrentTestID: testID, Limit: storage.MaxBrowserBaselineCandidatePage}
	var inventory []rca.BrowserSelectionCandidate
	more := true
	for more && len(inventory) < rca.MaxBaselineInventory {
		var page []storage.BrowserBaselineCandidate
		if page, more, err = store.ListBrowserBaselineCandidates(ctx, query); err != nil {
			return nil, err
		}
		for _, c := range page {
			inventory = append(inventory, rca.BrowserSelectionCandidate{TestID: c.TestID, CompletedAt: c.CompletedAt})
		}
		if len(page) == 0 {
			break
		}
		query.AfterID = page[len(page)-1].TestID
	}
	currentKey := comparisonWorkloadKey(&baselineComparisonRun{manifest: manifest}, nil, "")
	// open reads a candidate's manifest, once more verified to be of a
	// completed run of this scenario.
	open := func(ctx context.Context, id string, read func(*storage.RunArchiveRecord, *RunArchiveManifest) error) error {
		row, err := store.GetTestContext(ctx, id)
		if err != nil {
			return err
		}
		if row == nil || row.ID != id || normalizeProjectID(row.ProjectID) != project || row.ApplicationID != current.ApplicationID || row.ScenarioID != current.ScenarioID || row.Status != "COMPLETE" {
			return errNoRCACandidate
		}
		if err := s.browserSelectionArchiveStable(ctx, id); err != nil {
			return err
		}
		candidate, err := store.GetRunArchiveContext(ctx, id)
		if err != nil {
			return err
		}
		lease, err := acquireArchiveMaterialized(ctx, candidate)
		if err != nil {
			return err
		}
		defer lease.Release()
		of, err := loadRunArchiveManifestFromRecord(candidate)
		if err != nil {
			return err
		}
		if !browserSelectionArchiveIdentity(row, candidate, of, s.store) {
			return errNoRCACandidate
		}
		return read(candidate, of)
	}
	// unread are the runs that nothing could be concluded of: those that could not be
	// read just then, or not whole, and those whose manifest is gone or corrupt. One
	// whose manifest was read and whose intervals never can be (they were not
	// recorded, or are too many) is judged: it is not known to be valid.
	unread := map[string]rca.UnreadBaselineRun{}
	missed := func(id, acceptance string, err error) {
		if !errors.Is(err, errNoRCACandidate) {
			unread[id] = rca.UnreadBaselineRun{TestID: id, Acceptance: acceptance, Gone: storedRecordUnreadable(err) || !isTransientArchiveError(err)}
		}
	}
	acceptances := map[string]string{}
	selection, err := rca.SelectRunBaseline(ctx, testID, archiveRunStarted(manifest), inventory, more, rca.RunBaselineInspector{
		Inspect: func(ctx context.Context, c rca.BrowserSelectionCandidate) (found rca.RunBaselineInspection, err error) {
			if err := open(ctx, c.TestID, func(_ *storage.RunArchiveRecord, of *RunArchiveManifest) (err error) {
				found.CompletedAt, found.Acceptance = of.CompletedAt, archiveAcceptance(of).Status
				found.Qualification = rca.QualifyBaseline(currentKey, comparisonWorkloadKey(&baselineComparisonRun{manifest: of}, nil, ""))
				found.OtherEnvironment = otherEnvironment(manifest, of)
				found.Digest, err = rcaEvidenceDigest(of)
				return err
			}); err != nil {
				missed(c.TestID, "", err)
				return rca.RunBaselineInspection{Reasons: []string{rca.ReasonArchiveUnreadable}}, ctx.Err()
			}
			acceptances[c.TestID] = found.Acceptance
			return found, nil
		},
		Validity: func(ctx context.Context, c rca.BrowserSelectionCandidate) (string, error) {
			verdict := rca.ValidityUnknown
			err := open(ctx, c.TestID, func(candidate *storage.RunArchiveRecord, of *RunArchiveManifest) error {
				summaries, err := readAllArchiveSummariesContext(ctx, candidate)
				if err != nil {
					return err
				}
				resources, err := readAllArchiveRecordsContext[ResourceSample](ctx, candidate, func(m *RunArchiveManifest) string { return m.ResourceSamplesFile })
				if err != nil {
					return err
				}
				devices, err := readDeviceEvidence(ctx, candidate, of, summaries)
				if err != nil {
					return err
				}
				verdict = archiveRunValidity(of, archiveValidityIntervals(of, summaries), summaries, resources, devices).Verdict
				return nil
			})
			if err != nil {
				// What cannot be read is not known to be valid.
				if !storedRecordUnreadable(err) && isTransientArchiveError(err) {
					missed(c.TestID, acceptances[c.TestID], err)
				}
				verdict = rca.ValidityUnknown
			}
			return verdict, ctx.Err()
		},
	})
	if err != nil {
		return nil, err
	}
	for i := range selection.Rejected {
		r := &selection.Rejected[i]
		if missed, ok := unread[r.TestID]; ok {
			r.Reasons = []string{rca.ReasonArchiveUnreadable}
			if !missed.Gone && selection.Status == rca.BaselineNoneQualified {
				selection.Status, selection.Reasons = rca.BaselineSelectionIncomplete, []string{rca.ReasonArchiveUnreadable}
			}
		}
	}
	if selection.Status == rca.BaselineSelected {
		noteUnreadRCABaselines(selection, inventory, unread)
	}
	return selection, nil
}

// noteUnreadRCABaselines says in the receipt of a chosen baseline which of the
// runs that could not be read may have been chosen instead, and how many may
// belong to its rolling baseline. A run that passed its SLA comes before any that
// had none, and then the newest; ties go by run ID.
func noteUnreadRCABaselines(selection *rca.RunBaselineSelection, inventory []rca.BrowserSelectionCandidate, unread map[string]rca.UnreadBaselineRun) {
	completed := map[string]time.Time{}
	for _, c := range inventory {
		completed[c.TestID] = c.CompletedAt
	}
	for _, r := range selection.Rejected { // The newest first.
		run, ok := unread[r.TestID]
		if !ok {
			continue
		}
		before := cmp.Or(completed[selection.SelectedTestID].Compare(completed[r.TestID]), cmp.Compare(r.TestID, selection.SelectedTestID)) < 0
		// One that passed belongs to no set of runs without an SLA: it would
		// have replaced that set.
		preferred := selection.Acceptance == rca.AcceptanceNotConfigured && run.Acceptance == rca.AcceptancePassed
		if before || preferred || selection.Acceptance == rca.AcceptanceNotConfigured && run.Acceptance == "" {
			selection.Unread = append(selection.Unread, run)
		}
		if !run.Gone && !preferred && len(selection.Rolling) < rca.RollingRuns {
			selection.RollingUnread++
		}
	}
}

// recordedEnvironment is the CI environment a run says it ran against, "" when it
// says none.
func recordedEnvironment(m *RunArchiveManifest) string {
	if ci := startProvenance(m).CI; ci != nil {
		return strings.TrimSpace(ci.Environment)
	}
	return ""
}

// otherEnvironment says two runs recorded different CI environments. CI systems
// do not tell the names of environments apart by case.
func otherEnvironment(a, b *RunArchiveManifest) bool {
	return environmentsDiffer(recordedEnvironment(a), recordedEnvironment(b))
}

func environmentsDiffer(a, b string) bool {
	return a != "" && b != "" && !strings.EqualFold(a, b)
}

// chosenRCABaseline is the receipt an earlier analysis of the same archive was
// given, nil when none was. A request that names no baseline, or that one, is
// about the same comparison, so it is not left without it. A selection that could
// not complete, or that was made for the archive as it was before, is not kept to:
// tried says there was one, and that it may be made again. One that chose a run is
// kept to even if it could not read another it may have preferred: selecting again
// could lose the comparison there is, and the receipt and its limitations name the other.
func chosenRCABaseline(store storage.RCAStore, project, testID, archiveDigest, requested string) (chosen *rca.RunBaselineSelection, tried bool) {
	var analyses []*storage.RCAAnalysis
	if latest, err := store.LatestRCAAnalyses(project, []string{testID}); err == nil && latest[testID].Latest != nil {
		// The list leaves the payloads out.
		if analysis, err := store.GetRCAAnalysis(project, testID, latest[testID].Latest.ID); err == nil && analysis != nil {
			analyses = append(analyses, analysis)
		}
	}
	if reader, ok := store.(completedRCAAnalysesReader); ok {
		if completed, err := reader.CompletedRCAAnalyses(project, testID); err == nil {
			analyses = append(analyses, completed...)
		}
	}
	for _, analysis := range analyses {
		payload := rcaAnalysisPayloadOf(analysis)
		selection := payload.BaselineSelection
		if selection == nil {
			continue
		}
		if selection.Status == rca.BaselineSelectionIncomplete || payload.Inputs.Archive != archiveDigest || selection.Version != rca.BaselineSelectionVersion || validateRCABaselineSelection(payload) != nil {
			tried = true
			continue
		}
		if requested != "" && requested != selection.SelectedTestID {
			return nil, tried
		}
		return selection, tried
	}
	return nil, tried
}

// freezeRCABaselineSelection records which receipt, and which runs, an
// analysis reads.
func freezeRCABaselineSelection(inputs *rca.InputDigests, selection *rca.RunBaselineSelection) {
	if selection == nil {
		return
	}
	raw, _ := json.Marshal(selection)
	inputs.BaselineSelection = sha256BytesHex(raw)
	if len(selection.Rolling) > 0 {
		raw, _ = json.Marshal(selection.Rolling)
		inputs.BaselineSet = sha256BytesHex(raw)
	}
}

// validateRCABaselineSelection refuses a receipt other than the one an
// analysis froze, or one its baseline does not match.
func validateRCABaselineSelection(payload rcaAnalysisPayload) error {
	selection := payload.BaselineSelection
	var frozen rca.InputDigests
	freezeRCABaselineSelection(&frozen, selection)
	if frozen.BaselineSelection != payload.Inputs.BaselineSelection || frozen.BaselineSet != payload.Inputs.BaselineSet {
		return errors.New("the frozen baseline selection could not be verified")
	}
	if selection != nil && (selection.SelectedTestID != payload.Request.BaselineTestID || selection.SelectedDigest != payload.Inputs.Baseline || (selection.Status == rca.BaselineSelected) != (selection.SelectedTestID != "")) {
		return errors.New("the frozen baseline selection does not match the analysis's baseline")
	}
	return nil
}

// readRCABaselineHistory summarizes the runs of a rolling baseline other than
// the baseline itself: from their intervals alone, one at a time, keeping none
// of the points. A run that changed since it was selected is left out.
func (s *Server) readRCABaselineHistory(ctx context.Context, selection *rca.RunBaselineSelection, budget rca.Budget) ([]rca.RunHistory, []rca.Limitation) {
	if selection == nil || len(selection.Rolling) < rca.RollingMinRuns {
		return nil, nil
	}
	var out []rca.RunHistory
	others, interrupted := 0, 0
	for _, run := range selection.Rolling {
		if run.TestID == selection.SelectedTestID {
			continue
		}
		others++
		if ctx.Err() != nil {
			interrupted++
			continue
		}
		history, err := s.summarizeRCABaselineRun(ctx, run, budget)
		switch {
		case err == nil:
			out = append(out, history)
		case ctx.Err() != nil || errors.Is(err, errRCABaselineRunInterrupted):
			interrupted++
		}
	}
	if interrupted > 0 {
		detail := fmt.Sprintf("%d of the %d runs selected for the rolling baseline could not be read just then, for want of time or memory or because their archive did not answer; another analysis may read them", interrupted, others+1)
		if len(out)+1 < rca.RollingMinRuns {
			out, detail = nil, detail+". Too few were left, so the run was compared with the newest alone"
		}
		return out, []rca.Limitation{{Code: rca.LimitationRollingInterrupted, Detail: detail}}
	}
	if read := len(out) + 1; read < rca.RollingMinRuns {
		return nil, []rca.Limitation{{Code: rca.LimitationRollingInsufficient, Detail: "too few of the runs selected for the rolling baseline could still be read, so the run was compared with the newest alone"}}
	}
	if lost := others - len(out); lost > 0 {
		return out, []rca.Limitation{{Code: limitationRollingBaselineCut, Detail: fmt.Sprintf("%d of the %d runs selected for the rolling baseline could not be read whole and were left out of it", lost, others+1)}}
	}
	return out, nil
}

// rcaHistoryCut is why a run's series cannot stand for the run, if they cannot:
// their first part alone, often the warm-up, is not what the run usually did.
func rcaHistoryCut(limitations []rca.Limitation) error {
	switch {
	case slices.ContainsFunc(limitations, func(l rca.Limitation) bool { return l.Detail == detailIntervalsStopped }):
		return errRCABaselineRunInterrupted
	case intervalsCut(limitations):
		return errRCABaselineRunUnusable
	}
	return nil
}

var (
	// errRCABaselineRunUnusable: the run is gone, changed or was cut, and stays so.
	errRCABaselineRunUnusable = errors.New("the run cannot be used in a rolling baseline")
	// errRCABaselineRunInterrupted: the run could not be read just now.
	errRCABaselineRunInterrupted = errors.New("the run could not be read just now")
)

// rcaBaselineReadFailure is what a failed read of a run's archive means for the
// rolling baseline: nil is an archive that is not there.
func rcaBaselineReadFailure(err error) error {
	if isTransientArchiveError(err) {
		return errRCABaselineRunInterrupted
	}
	return errRCABaselineRunUnusable
}

func (s *Server) summarizeRCABaselineRun(ctx context.Context, run rca.BaselineRun, budget rca.Budget) (rca.RunHistory, error) {
	record, ok := s.archiveDomainService().GetRunArchiveContext(ctx, run.TestID)
	if !ok {
		var err error
		if s.runner != nil {
			// Which says why there was none.
			record, ok, err = s.runner.LookupRunArchiveContext(ctx, run.TestID)
		}
		if err != nil || !ok {
			return rca.RunHistory{}, rcaBaselineReadFailure(err)
		}
	}
	lease, err := acquireArchiveMaterialized(ctx, record)
	if err != nil {
		return rca.RunHistory{}, rcaBaselineReadFailure(err)
	}
	defer lease.Release()
	manifest, err := loadRunArchiveManifestFromRecord(record)
	if err != nil {
		return rca.RunHistory{}, rcaBaselineReadFailure(err)
	}
	if digest, err := rcaEvidenceDigest(manifest); err != nil || digest != run.Digest {
		return rca.RunHistory{}, errRCABaselineRunUnusable
	}
	summaries, err := readAllArchiveSummariesContext(ctx, record)
	if err != nil {
		return rca.RunHistory{}, rcaBaselineReadFailure(err)
	}
	transactions, _, _, limitations, err := readTransactionSeries(ctx, record, manifest, rca.NewBudgeter(budget, nil, rca.LiveHeapBytes), budget.MaxSeries, budget.MaxSeriesPoints, nil, "")
	if err != nil {
		return rca.RunHistory{}, rcaBaselineReadFailure(err)
	}
	if err := rcaHistoryCut(limitations); err != nil {
		return rca.RunHistory{}, err
	}
	key := comparisonWorkloadKey(&baselineComparisonRun{manifest: manifest}, nil, "")
	levels := archiveLoadLevels(summaries, archiveRunStarted(manifest), archiveArrivalModel(&key))
	newLLMCollector(summaries, levels).addTo(transactions, archiveIdentityScope(manifest))
	return rca.SummarizeRun(run.TestID, levels, transactions.list(), rca.DefaultDetectParams), nil
}
