package rca

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"time"
)

// BaselineSelectionVersion is the rule automatic baselines are chosen by.
const BaselineSelectionVersion = "baseline_selection.v1"

const (
	// MaxBaselineInventory is how many completed runs of a scenario are
	// considered, and MaxBaselineInspections how many of them are opened.
	MaxBaselineInventory   = 4096
	MaxBaselineInspections = 16
	// MaxBaselineElsewhere is how many runs of another environment are opened
	// besides. A scenario run on every commit in one environment and nightly in
	// another has many of the first between two of the second.
	MaxBaselineElsewhere = 256
	// RollingRuns is how many runs a rolling baseline is taken over, and
	// RollingMinRuns the fewest that say how much runs differ by themselves.
	RollingRuns    = 5
	RollingMinRuns = 3
)

// Statuses of an automatic selection.
const (
	BaselineSelected            = "selected"
	BaselineNoneQualified       = "no_qualified_baseline"
	BaselineScenarioUnrecorded  = "scenario_unrecorded"
	BaselineSelectionIncomplete = "selection_unavailable"
)

// Limitations of automatic baselines.
const (
	LimitationBaselineInventoryIncomplete = "baseline_inventory_incomplete"
	LimitationNoQualifiedBaseline         = "no_qualified_baseline"
	LimitationRollingInsufficient         = "rolling_baseline_insufficient"
	// LimitationRollingInterrupted: time, memory or a passing read error kept
	// runs out of the rolling baseline that another analysis may read.
	LimitationRollingInterrupted = "rolling_baseline_interrupted"
	// LimitationEarlierRunsUnread: a run that may have been the baseline, or one
	// of the rolling baseline, could not be read when they were chosen.
	LimitationEarlierRunsUnread = "earlier_runs_unread"
)

// Reasons a run is not taken as a baseline, besides those of its workload
// (QualifyBaseline).
const (
	ReasonNotBeforeStart    = "completion_not_before_start"
	ReasonSLANotPassed      = "sla_not_passed"
	ReasonSLANotConfigured  = "sla_not_configured"
	ReasonRunNotValid       = "run_not_valid"
	ReasonArchiveUnreadable = "candidate_archive_unavailable"
	// ReasonEnvironmentChanged is of a run made in another environment than
	// this one: they differ by more than what is being compared.
	ReasonEnvironmentChanged = "environment_changed"
)

// RunBaselineSelection is the receipt of an automatic baseline: which run was
// chosen, which others tell how much runs differ, and why the rest were not.
// No clock reading is in it, so the same runs give the same receipt.
type RunBaselineSelection struct {
	Version string `json:"version"`
	Status  string `json:"status"`
	// InventoryCount is how many earlier completed runs of the scenario there
	// were, and InventoryIncomplete says there were more than were listed.
	InventoryCount      int  `json:"inventory_count"`
	InventoryIncomplete bool `json:"inventory_incomplete,omitempty"`
	// Inspected is how many of them were opened, newest first.
	Inspected      int    `json:"inspected"`
	SelectedTestID string `json:"selected_test_id,omitempty"`
	SelectedDigest string `json:"selected_digest,omitempty"`
	// Acceptance is passed, or not_configured when no run that passed an SLA
	// qualified.
	Acceptance string `json:"acceptance,omitempty"`
	// Rolling are the qualified runs, newest first, the selected one among
	// them.
	Rolling []BaselineRun `json:"rolling,omitempty"`
	Reasons []string      `json:"reasons,omitempty"`
	// Rejected are the runs opened and not taken, newest first.
	Rejected []BrowserCandidateRejection `json:"rejected,omitempty"`
	// Unread are the runs that could not be read and that nothing read of them
	// keeps from having been chosen instead, newest first.
	Unread []UnreadBaselineRun `json:"unread,omitempty"`
	// RollingUnread is how many runs that could not be read just then may belong
	// to Rolling, which has room for them.
	RollingUnread int `json:"rolling_unread,omitempty"`
}

// UnreadBaselineRun is an earlier run that could not be read, or not whole.
type UnreadBaselineRun struct {
	TestID string `json:"test_id"`
	// Acceptance is what its manifest says (passed or not_configured), "" when
	// that was not read either.
	Acceptance string `json:"acceptance,omitempty"`
	// Gone says its archive is deleted or damaged, so it will not be read later.
	Gone bool `json:"gone,omitempty"`
}

// maxUnreadNamed is how many of the unread runs a text names.
const maxUnreadNamed = 3

// UnreadText says which runs could not be read and may have been the baseline
// instead: those gone for good, or those that may still be read. It is "" for
// none, and begins in lower case.
func (s *RunBaselineSelection) UnreadText(gone bool) string {
	var names []string
	for _, r := range s.Unread {
		if r.Gone != gone {
			continue
		}
		name := r.TestID
		switch r.Acceptance {
		case AcceptancePassed:
			name += " (which passed its SLA)"
		case AcceptanceNotConfigured:
			name += " (which had no SLA)"
		}
		names = append(names, name)
	}
	total := len(names)
	if total == 0 {
		return ""
	}
	if total > maxUnreadNamed {
		names = append(names[:maxUnreadNamed], fmt.Sprintf("%d more", total-maxUnreadNamed))
	}
	who, one := "run "+names[0], "it"
	if last := len(names) - 1; last > 0 {
		who, one = "runs "+strings.Join(names[:last], ", ")+" and "+names[last], "one of them"
	}
	could := "could not be read when the baseline was chosen"
	if gone {
		could = "can no longer be read"
	}
	return who + " " + could + ", so it is not known whether " + one + " should have been the baseline"
}

// BaselineRun is a run at the archive evidence it was judged by.
type BaselineRun struct {
	TestID string `json:"test_id"`
	Digest string `json:"digest"`
}

// RunBaselineInspection is what a candidate's manifest says of it. Reasons
// refuse it outright.
type RunBaselineInspection struct {
	CompletedAt   time.Time
	Digest        string
	Acceptance    string
	Qualification WorkloadQualification
	Reasons       []string
	// OtherEnvironment says both runs recorded where they ran, and it differs.
	OtherEnvironment bool
}

// RunBaselineInspector opens candidates: Inspect reads a manifest, and
// Validity, asked for only of runs everything else accepts, a run's intervals.
// An error stops the selection.
type RunBaselineInspector struct {
	Inspect  func(context.Context, BrowserSelectionCandidate) (RunBaselineInspection, error)
	Validity func(context.Context, BrowserSelectionCandidate) (string, error)
}

// SelectRunBaseline chooses the newest earlier run of the same scenario that
// is a fair comparison: a valid run of the same load that passed its SLA, or
// failing any, one that had none to pass. inventory holds only completed runs
// of the run's project, application and scenario. It goes on past the one it
// selects for those of the rolling baseline, within the same inspections. Runs of
// another environment have a bound of their own (MaxBaselineElsewhere).
func SelectRunBaseline(ctx context.Context, currentID string, started time.Time, inventory []BrowserSelectionCandidate, more bool, inspector RunBaselineInspector) (*RunBaselineSelection, error) {
	receipt := &RunBaselineSelection{Version: BaselineSelectionVersion, Status: BaselineNoneQualified}
	candidates := make([]BrowserSelectionCandidate, 0, len(inventory))
	for _, c := range inventory {
		if c.TestID != "" && c.TestID != currentID && c.CompletedAt.Before(started) {
			candidates = append(candidates, c)
		}
	}
	slices.SortFunc(candidates, func(a, b BrowserSelectionCandidate) int {
		return cmp.Or(b.CompletedAt.Compare(a.CompletedAt), cmp.Compare(a.TestID, b.TestID))
	})
	if len(candidates) > MaxBaselineInventory {
		candidates, more = candidates[:MaxBaselineInventory], true
	}
	receipt.InventoryCount, receipt.InventoryIncomplete = len(candidates), more

	type accepted struct {
		BrowserSelectionCandidate
		digest string
	}
	refused := map[string]BrowserCandidateRejection{}
	refuse := func(c accepted, reasons ...string) {
		refused[c.TestID] = BrowserCandidateRejection{TestID: c.TestID, Digest: c.digest, Reasons: browserSelectionReasons(reasons)}
	}
	// valid keeps the runs whose generators carried their load.
	valid := func(c accepted) (bool, error) {
		verdict, err := inspector.Validity(ctx, c.BrowserSelectionCandidate)
		if err == nil {
			err = ctx.Err()
		}
		if err != nil {
			return false, err
		}
		if verdict != ValidityValid {
			refuse(c, ReasonRunNotValid)
		}
		return verdict == ValidityValid, nil
	}
	var passed, unjudged, taken []accepted
	elsewhere := 0
	for _, candidate := range candidates {
		if len(passed) == RollingRuns || receipt.Inspected-elsewhere == MaxBaselineInspections || elsewhere == MaxBaselineElsewhere {
			break
		}
		receipt.Inspected++
		found, err := inspector.Inspect(ctx, candidate)
		if err == nil {
			err = ctx.Err()
		}
		if err != nil {
			return nil, err
		}
		c := accepted{candidate, found.Digest}
		if reasons := found.refusals(started); len(reasons) > 0 {
			refuse(c, reasons...)
			if found.OtherEnvironment {
				elsewhere++
			}
			continue
		}
		if found.Acceptance == AcceptanceNotConfigured {
			unjudged = append(unjudged, c)
			continue
		}
		ok, err := valid(c)
		if err != nil {
			return nil, err
		}
		if ok {
			passed = append(passed, c)
		}
	}
	taken, receipt.Acceptance = passed, AcceptancePassed
	if len(passed) == 0 {
		receipt.Acceptance = AcceptanceNotConfigured
		for _, c := range unjudged {
			if len(taken) == RollingRuns {
				break
			}
			ok, err := valid(c)
			if err != nil {
				return nil, err
			}
			if ok {
				taken = append(taken, c)
			}
		}
	} else {
		for _, c := range unjudged {
			refuse(c, ReasonSLANotConfigured)
		}
	}
	for _, c := range candidates {
		if r, ok := refused[c.TestID]; ok {
			receipt.Rejected = append(receipt.Rejected, r)
		}
	}
	if len(taken) == 0 {
		receipt.Acceptance = ""
		return receipt, nil
	}
	receipt.Status, receipt.SelectedTestID, receipt.SelectedDigest = BaselineSelected, taken[0].TestID, taken[0].digest
	for _, c := range taken {
		receipt.Rolling = append(receipt.Rolling, BaselineRun{TestID: c.TestID, Digest: c.digest})
	}
	return receipt, nil
}

// refusals are why a run is no baseline, as far as its manifest says.
func (i RunBaselineInspection) refusals(started time.Time) []string {
	if len(i.Reasons) > 0 {
		return i.Reasons
	}
	var out []string
	if i.CompletedAt.IsZero() || !i.CompletedAt.Before(started) {
		out = append(out, ReasonNotBeforeStart)
	}
	if i.OtherEnvironment {
		out = append(out, ReasonEnvironmentChanged)
	}
	if i.Digest == "" {
		out = append(out, ReasonArchiveUnreadable)
	}
	if i.Acceptance != AcceptancePassed && i.Acceptance != AcceptanceNotConfigured {
		out = append(out, ReasonSLANotPassed)
	}
	// Someone who names a baseline may know its load; here nobody does.
	if i.Qualification.Status != BaselineQualified && i.Qualification.Status != BaselinePartial || slices.Contains(i.Qualification.Reasons, ReasonWorkloadUnrecorded) {
		out = append(append(out, BaselineUnqualified), i.Qualification.Reasons...)
	}
	return out
}

// Limitations are what the selection could not do.
func (s *RunBaselineSelection) Limitations() []Limitation {
	if s == nil {
		return nil
	}
	var out []Limitation
	if s.InventoryIncomplete {
		out = append(out, Limitation{Code: LimitationBaselineInventoryIncomplete, Detail: fmt.Sprintf("the scenario has more completed runs than the %d considered, so a newer one than the baseline may qualify", MaxBaselineInventory)})
	}
	if s.Status != BaselineSelected {
		detail := ""
		switch s.Status {
		case BaselineScenarioUnrecorded:
			detail = "the run belongs to no scenario, so no earlier run is known to be of the same test"
		case BaselineSelectionIncomplete:
			detail = "the earlier runs of the scenario could not all be judged, so the run was compared with none"
		default:
			detail = fmt.Sprintf("none of the %d newest of %d earlier runs of the scenario was found to be a valid run of the same load that met its SLA", s.Inspected, s.InventoryCount)
			elsewhere := 0
			for _, r := range s.Rejected {
				if slices.Contains(r.Reasons, ReasonEnvironmentChanged) {
					elsewhere++
				}
			}
			switch {
			case s.InventoryCount == 0:
				detail = "the scenario has no earlier completed run"
			case elsewhere > 0:
				detail += fmt.Sprintf(" in the same environment (%d ran in another)", elsewhere)
			}
		}
		if len(s.Reasons) > 0 {
			detail += ": " + strings.Join(s.Reasons, ", ")
		}
		return append(out, Limitation{Code: LimitationNoQualifiedBaseline, Detail: detail})
	}
	if len(s.Rolling) < RollingMinRuns {
		out = append(out, Limitation{Code: LimitationRollingInsufficient, Detail: fmt.Sprintf("%d earlier runs qualified; it takes %d to tell a change from how much runs differ by themselves", len(s.Rolling), RollingMinRuns)})
	}
	if text := s.UnreadText(false); text != "" {
		out = append(out, Limitation{Code: LimitationEarlierRunsUnread, Detail: text + ". Once a run can be read, an analysis can be requested with it as the baseline"})
	}
	if text := s.UnreadText(true); text != "" {
		out = append(out, Limitation{Code: LimitationEarlierRunsUnread, Detail: text})
	}
	if s.RollingUnread > 0 {
		runs := "runs"
		if len(s.Rolling) == 1 {
			runs = "run"
		}
		out = append(out, Limitation{Code: LimitationEarlierRunsUnread, Detail: fmt.Sprintf("the rolling baseline has %d %s, and %d more that may belong to it could not be read when it was chosen. Later analyses that keep this baseline keep to the same runs", len(s.Rolling), runs, s.RollingUnread)})
	}
	return out
}
