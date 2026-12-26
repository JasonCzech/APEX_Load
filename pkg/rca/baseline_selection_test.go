package rca

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestSelectRunBaseline(t *testing.T) {
	started := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	type run struct {
		id            string
		hoursBefore   int
		sla, validity string
		workload      WorkloadQualification
		reasons       []string
		elsewhere     bool
	}
	ok := func(id string, hours int) run {
		return run{id: id, hoursBefore: hours, sla: AcceptancePassed, validity: ValidityValid, workload: WorkloadQualification{Status: BaselineQualified}}
	}
	with := func(r run, edit func(*run)) run { edit(&r); return r }
	many := func(n int, edit func(*run)) (out []run) {
		for i := range n {
			out = append(out, with(ok(fmt.Sprintf("r%02d", i+1), i+1), edit))
		}
		return out
	}
	for name, tc := range map[string]struct {
		runs      []run
		more      bool
		selected  string
		rolling   []string
		rejected  map[string][]string
		inspected int
		limits    []string
	}{
		"the newest that passed": {runs: []run{ok("old", 9), ok("new", 1), ok("mid", 5)}, selected: "new", rolling: []string{"new", "mid", "old"}, inspected: 3},
		"a failing run is skipped, whatever its age": {
			runs:     []run{with(ok("failed", 1), func(r *run) { r.sla = AcceptanceBreached }), ok("a", 2), ok("b", 3), ok("c", 4)},
			selected: "a", rolling: []string{"a", "b", "c"}, rejected: map[string][]string{"failed": {ReasonSLANotPassed}}, inspected: 4,
		},
		"ties go by ID": {runs: []run{ok("b", 2), ok("a", 2)}, selected: "a", rolling: []string{"a", "b"}, inspected: 2, limits: []string{LimitationRollingInsufficient}},
		"without an SLA only when none passed one": {
			runs:     []run{with(ok("unjudged", 1), func(r *run) { r.sla = AcceptanceNotConfigured }), ok("passed", 6)},
			selected: "passed", rolling: []string{"passed"}, rejected: map[string][]string{"unjudged": {ReasonSLANotConfigured}}, inspected: 2, limits: []string{LimitationRollingInsufficient},
		},
		"none had an SLA": {runs: many(3, func(r *run) { r.sla = AcceptanceNotConfigured }), selected: "r01", rolling: []string{"r01", "r02", "r03"}, inspected: 3},
		"not valid, not known to be, or another load": {
			runs: []run{
				with(ok("suspect", 1), func(r *run) { r.validity = ValiditySuspect }),
				with(ok("unknown", 2), func(r *run) { r.validity = ValidityUnknown }),
				with(ok("louder", 3), func(r *run) {
					r.workload = WorkloadQualification{Status: BaselineUnqualified, Reasons: []string{ReasonOfferedLoadChanged}}
				}),
				with(ok("unsaid", 4), func(r *run) {
					r.workload = WorkloadQualification{Status: BaselinePartial, Reasons: []string{ReasonWorkloadUnrecorded}}
				}),
				with(ok("gone", 5), func(r *run) { r.reasons = []string{ReasonArchiveUnreadable} }),
			},
			rejected: map[string][]string{"suspect": {ReasonRunNotValid}, "unknown": {ReasonRunNotValid}, "louder": {ReasonOfferedLoadChanged, BaselineUnqualified},
				"unsaid": {BaselineUnqualified, ReasonWorkloadUnrecorded}, "gone": {ReasonArchiveUnreadable}},
			inspected: 5, limits: []string{LimitationNoQualifiedBaseline},
		},
		"a changed script still compares": {
			runs: many(3, func(r *run) {
				r.workload = WorkloadQualification{Status: BaselinePartial, Reasons: []string{ReasonScriptChanged}}
			}),
			selected: "r01", rolling: []string{"r01", "r02", "r03"}, inspected: 3,
		},
		"stops once the rolling baseline is full": {runs: many(9, func(*run) {}), selected: "r01", rolling: []string{"r01", "r02", "r03", "r04", "r05"}, inspected: RollingRuns},
		"opens so many and no more": {
			runs: append(many(MaxBaselineInspections, func(r *run) { r.sla = AcceptanceBreached }), ok("zz", 99)), inspected: MaxBaselineInspections, limits: []string{LimitationNoQualifiedBaseline},
		},
		"many runs of another environment before one of its own": {
			runs: append(many(MaxBaselineInspections+1, func(r *run) { r.elsewhere = true }), ok("zz", 99)), selected: "zz", rolling: []string{"zz"},
			rejected: map[string][]string{"r01": {ReasonEnvironmentChanged}}, inspected: MaxBaselineInspections + 2, limits: []string{LimitationRollingInsufficient},
		},
		"those have a bound too": {
			runs: append(many(MaxBaselineElsewhere, func(r *run) { r.elsewhere = true }), ok("zz", 9999)), inspected: MaxBaselineElsewhere, limits: []string{LimitationNoQualifiedBaseline},
		},
		"runs that ended after it began": {runs: []run{ok("later", -2), ok("current", 3)}, limits: []string{LimitationNoQualifiedBaseline}},
		"more than were listed":          {runs: many(3, func(*run) {}), more: true, selected: "r01", rolling: []string{"r01", "r02", "r03"}, inspected: 3, limits: []string{LimitationBaselineInventoryIncomplete}},
	} {
		t.Run(name, func(t *testing.T) {
			byID, inventory := map[string]run{}, []BrowserSelectionCandidate{}
			for _, r := range tc.runs {
				byID[r.id] = r
				inventory = append(inventory, BrowserSelectionCandidate{TestID: r.id, CompletedAt: started.Add(-time.Duration(r.hoursBefore) * time.Hour)})
			}
			validities := 0
			elsewhere := slices.ContainsFunc(tc.runs, func(r run) bool { return r.elsewhere })
			inspector := RunBaselineInspector{
				Inspect: func(_ context.Context, c BrowserSelectionCandidate) (RunBaselineInspection, error) {
					r := byID[c.TestID]
					return RunBaselineInspection{CompletedAt: c.CompletedAt, Digest: "digest-" + r.id, Acceptance: r.sla, Qualification: r.workload, Reasons: r.reasons, OtherEnvironment: r.elsewhere}, nil
				},
				Validity: func(_ context.Context, c BrowserSelectionCandidate) (string, error) {
					validities++
					return byID[c.TestID].validity, nil
				},
			}
			got, err := SelectRunBaseline(context.Background(), "current", started, inventory, tc.more, inspector)
			if err != nil {
				t.Fatal(err)
			}
			var rolling, limits []string
			for _, r := range got.Rolling {
				rolling = append(rolling, r.TestID)
			}
			for _, l := range got.Limitations() {
				limits = append(limits, l.Code)
				if l.Code == LimitationNoQualifiedBaseline && strings.Contains(l.Detail, "environment") != elsewhere {
					t.Error(l.Detail)
				}
			}
			if got.SelectedTestID != tc.selected || !slices.Equal(rolling, tc.rolling) || got.Inspected != tc.inspected || !slices.Equal(limits, tc.limits) || (got.Status == BaselineSelected) != (tc.selected != "") ||
				tc.selected != "" && got.SelectedDigest != "digest-"+tc.selected {
				t.Fatalf("%+v %v", got, limits)
			}
			for id, reasons := range tc.rejected {
				if !slices.ContainsFunc(got.Rejected, func(r BrowserCandidateRejection) bool { return r.TestID == id && slices.Equal(r.Reasons, reasons) }) {
					t.Errorf("%s: %+v", id, got.Rejected)
				}
			}
			if validities > got.Inspected {
				t.Errorf("read the intervals of %d of %d runs", validities, got.Inspected)
			}
			// The same runs in another order give the same receipt.
			slices.Reverse(inventory)
			if again, _ := SelectRunBaseline(context.Background(), "current", started, inventory, tc.more, inspector); !reflect.DeepEqual(again, got) {
				t.Fatalf("%+v, then %+v", got, again)
			}
		})
	}
	failing := RunBaselineInspector{Inspect: func(context.Context, BrowserSelectionCandidate) (RunBaselineInspection, error) {
		return RunBaselineInspection{}, errors.New("stopped")
	}}
	if got, err := SelectRunBaseline(context.Background(), "current", started, []BrowserSelectionCandidate{{TestID: "a", CompletedAt: started.Add(-time.Hour)}}, false, failing); err == nil || got != nil {
		t.Fatalf("%+v %v", got, err)
	}
}
