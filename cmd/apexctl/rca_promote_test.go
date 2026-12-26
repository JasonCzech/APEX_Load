package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/rca"
)

const promotedCandidatesJSON = `{"schema":"apexload.rca_trial_candidates.v1","project_id":"shop","candidates":[
 {"analysis_id":"rca-1","run_id":"run-1","verdict":"confirmed","hypothesis_id":"h","target_entity":"service:orders-db","actual_signature":"pool_exhaustion","status":"candidate",
  "reviews":[{"reviewer":"Ann Example","kind":"user","reviewed_at":"2027-01-06T09:00:00Z","fault_start":"2027-01-05T12:08:00Z","fault_end":"2027-01-05T12:12:00Z"},{"reviewer":"robot","kind":"service_account","reviewed_at":"2027-01-06T09:00:00Z"}]},
 {"analysis_id":"rca-1","run_id":"run-1","verdict":"actual_cause","actual_cause":"The pool of the orders service was full","status":"candidate",
  "reviews":[{"reviewer":"Bob Example","kind":"user","reviewed_at":"2027-01-06T10:00:00Z"}]},
 {"analysis_id":"rca-1","run_id":"run-1","verdict":"rejected","hypothesis_id":"h2","status":"candidate",
  "reviews":[{"reviewer":"Cid Example","kind":"user","reviewed_at":"2027-01-06T10:00:00Z"}]}]}`

const promotionJSON = `{"schema":"apexload.rca_trial_promotion.v1","analysis_id":"rca-1",
 "reviewers":[{"name":"Ann Example","as":"analyst-1","independent":true},{"name":"Bob Example","as":"analyst-2","independent":true}],
 "cause_evidence":[{"kind":"incident_record","reference":"INC-17","shows":"pool at its limit"}],
 "removed_names":["Example & Sons"],
 "trial":{"id":"field-pool-001","class":"pool_exhaustion","expected_signatures":[{"signature":"pool_exhaustion","role":"root"}],"providers":["prometheus"]}}`

func (f *trialFixture) promote(t *testing.T, candidates, promotion string) error {
	t.Helper()
	dir := t.TempDir()
	c, p := filepath.Join(dir, "candidates.json"), filepath.Join(dir, "promotion.json")
	f.write(t, c, []byte(candidates))
	f.write(t, p, []byte(promotion))
	return executeWorkflowCommand(context.Background(), "rca", []string{"trial", "promote", "--corpus", f.corpus, "--candidates", c, "--promotion", p, "--api", f.url, "--timeout", "2s"}, &bytes.Buffer{})
}

func TestRCATrialPromote(t *testing.T) {
	f := newTrialFixture(t)
	f.controller.status = "FAILED" // as its fault may have made it
	f.controller.baseline = "run-base"
	reviewed := strings.Replace(promotedCandidatesJSON, `"run_id":"run-1"`, `"run_id":"run-1","evidence_digest":"`+hexDigest("a")+`"`, 1)
	if err := f.promote(t, reviewed, promotionJSON); err != nil {
		t.Fatal(err)
	}
	got := f.trials(t)[0]
	if got.Origin != rca.OriginField || got.RunID != "run-1" || got.EvidenceDigest != hexDigest("a") || got.BaselineEvidenceDigest != hexDigest("b") ||
		!got.FaultEnd.Equal(trialRunStart.Add(12*60e9)) || got.Split != rca.EvalSplit("field/field-pool-001") || len(got.Field.Reviews) != 2 || got.Field.CauseEvidence[0].Reference != "INC-17" {
		t.Fatalf("%+v", got)
	}
	manifest, _ := os.ReadFile(filepath.Join(f.corpus, "manifest.json"))
	for _, name := range []string{"Ann", "Bob", "Sons"} {
		if bytes.Contains(manifest, []byte(name)) {
			t.Errorf("the manifest has %s", name)
		}
	}
	// Only the assessment is kept, by a replay too.
	saved := filepath.Join(f.corpus, got.Assessment)
	bare := func() {
		t.Helper()
		var kept map[string]any
		data, _ := os.ReadFile(saved)
		if err := json.Unmarshal(data, &kept); err != nil || kept["schema_version"] != rca.AssessmentSchemaVersion || kept["request"] != nil {
			t.Fatalf("%v %s", err, data)
		}
	}
	bare()
	if err := executeWorkflowCommand(context.Background(), "rca", []string{"eval", "--corpus", f.corpus, "--split", "all", "--unfinished", "--replay", "--api", f.url}, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	bare()
	// Again, it changes nothing.
	analyses := f.controller.analyses
	if err := f.promote(t, promotedCandidatesJSON, promotionJSON); err != nil || len(f.trials(t)) != 1 || f.controller.analyses != analyses {
		t.Fatalf("%v", err)
	}
}

func TestRCATrialPromoteFailsWhenARequirementIsMissing(t *testing.T) {
	type edit [2]string
	for name, tc := range map[string]struct {
		candidates, promotion []edit
		arrange               func(*rcaTrialController)
		want                  string
	}{
		"a second reviewer":            {nil, []edit{{`,{"name":"Bob Example","as":"analyst-2","independent":true}`, ``}}, nil, "second reviewer"},
		"a second who judged alone":    {nil, []edit{{`"as":"analyst-2","independent":true`, `"as":"analyst-2","independent":false`}}, nil, "second reviewer"},
		"a reviewer, not a robot":      {nil, []edit{{`"Bob Example"`, `"robot"`}}, nil, "no verdict of a person"},
		"a reviewer who names a cause": {nil, []edit{{`"Bob Example"`, `"Cid Example"`}}, nil, "no verdict of a person"},
		"two people":                   {nil, []edit{{`"Bob Example"`, `"Ann Example"`}}, nil, "listed twice"},
		"a name to go by":              {nil, []edit{{`"analyst-2"`, `"bob example"`}}, nil, "other than their name"},
		"agreement":                    {[]edit{{`"rejected"`, `"confirmed","actual_signature":"garbage_collection"`}}, []edit{{`"Bob Example"`, `"Cid Example"`}}, nil, "named garbage_collection"},
		"an undisputed verdict":        {[]edit{{`"actual_signature":"pool_exhaustion","status":"candidate"`, `"actual_signature":"pool_exhaustion","status":"disputed"`}}, nil, nil, "contradicts"},
		"all the verdicts":             {[]edit{{`"project_id":"shop"`, `"project_id":"shop","truncated":true`}}, nil, nil, "does not have all the project's verdicts"},
		"a cause":                      {nil, []edit{{`"analysis_id":"rca-1"`, `"analysis_id":"rca-2"`}}, nil, "no candidate says"},
		"evidence":                     {nil, []edit{{`{"kind":"incident_record","reference":"INC-17","shows":"pool at its limit"}`, ``}}, nil, "evidence of the cause"},
		"evidence beside the analysis": {nil, []edit{{`INC-17`, `analysis rca-1`}}, nil, "no evidence of the cause"},
		"a fault end":                  {[]edit{{`,"fault_end":"2027-01-05T12:12:00Z"`, ``}}, nil, nil, "fault end"},
		"a fault during the run":       {[]edit{{`12:08:00Z`, `10:08:00Z`}, {`12:12:00Z`, `10:12:00Z`}}, nil, nil, "not during run"},
		"the run":                      {nil, nil, func(c *rcaTrialController) { delete(c.evidence, "run-1") }, "test not found"},
		"the archive as it was":        {nil, nil, func(c *rcaTrialController) { c.tampered = true }, "retained archive is missing"},
		"what was reviewed": {[]edit{{`"run_id":"run-1"`, `"run_id":"run-1","evidence_digest":"` + hexDigest("a") + `"`}}, nil,
			func(c *rcaTrialController) { c.evidence["run-1"] = hexDigest("d") }, "not the one the reviewers' analysis read"},
		"the names that were removed":   {nil, []edit{{`"Example & Sons"`, ``}}, nil, "removed_names"},
		"a label without names":         {nil, []edit{{`pool at its limit`, `EXAMPLE \u0026 sons had its pool full`}}, nil, "identifiers are not removed: the trial"},
		"an archive without names":      {nil, []edit{{`"Example & Sons"`, `"Garbage_Collection"`}}, nil, "identifiers are not removed: the analysis"},
		"a reviewer's name removed":     {nil, []edit{{`pool at its limit`, `bob example saw it`}}, nil, "identifiers are not removed: the trial"},
		"a name without the real one":   {nil, []edit{{`"analyst-1"`, `"Ann Example (SRE)"`}}, nil, "other than their name"},
		"a trial ID that stays in here": {nil, []edit{{`field-pool-001`, `../pool`}}, nil, "trial ID"},
	} {
		f := newTrialFixture(t)
		if tc.arrange != nil {
			tc.arrange(f.controller)
		}
		changed := func(text string, edits []edit) string {
			for _, e := range edits {
				if !strings.Contains(text, e[0]) {
					t.Fatalf("%s: no %q", name, e[0])
				}
				text = strings.Replace(text, e[0], e[1], 1)
			}
			return text
		}
		if err := f.promote(t, changed(promotedCandidatesJSON, tc.candidates), changed(promotionJSON, tc.promotion)); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("without %s: %v, want %q", name, err, tc.want)
		}
		if trials := f.trials(t); len(trials) != 0 {
			t.Errorf("without %s: recorded %+v", name, trials)
		}
		if saved, _ := filepath.Glob(filepath.Join(f.corpus, "assessments", "*")); len(saved) != 0 {
			t.Errorf("without %s: left %v", name, saved)
		}
	}
}

// promotionOf is a promotion by the verdicts of its reviewers, who all judged on
// their own.
func promotionOf(label rcaPromotedLabel, places map[string]string, verdicts ...rcaExportedCandidate) (rcaTrialPromotion, []rcaExportedCandidate) {
	p := rcaTrialPromotion{Schema: rcaTrialPromotionSchema, AnalysisID: "rca-1", RemovedNames: []string{"Example & Sons"}, Trial: label, Places: places}
	p.Trial.ID = "field-001"
	for i, name := range []string{"Ann", "Bob", "Cid"}[:min(3, len(verdicts))] {
		c := &verdicts[i]
		c.AnalysisID, c.RunID, c.EvidenceDigest, c.Status = "rca-1", "run-1", "digest-1", "candidate"
		c.Reviews = append(c.Reviews, rcaExportedReview{Reviewer: name, Kind: "user", ReviewedAt: trialRunStart})
		p.Reviewers = append(p.Reviewers, rcaPromotedReviewer{Name: name, As: "analyst-" + name[:1], Independent: true})
	}
	return p, verdicts
}

func promotedBy(label rcaPromotedLabel, places map[string]string, verdicts ...rcaExportedCandidate) (rca.EvalTrial, error) {
	p, verdicts := promotionOf(label, places, verdicts...)
	return p.label(verdicts)
}

func TestRCATrialPromoteNeedsTwoWhoNameOneCause(t *testing.T) {
	confirmed := func(hypothesis, signature, place string) rcaExportedCandidate {
		return rcaExportedCandidate{Verdict: "confirmed", HypothesisID: hypothesis, ActualSignature: signature, TargetEntity: place}
	}
	actual := func(signature, words string) rcaExportedCandidate {
		return rcaExportedCandidate{Verdict: "actual_cause", ActualSignature: signature, ActualCause: words}
	}
	pool := func(place string) rcaPromotedLabel {
		return rcaPromotedLabel{ExpectedSignatures: []rca.EvalSignature{{Signature: "pool_exhaustion", TargetEntity: place, Role: rca.EvalRoleRoot}}}
	}
	abstains := rcaPromotedLabel{ExpectedOutcome: "insufficient_evidence"}
	suspect := rcaPromotedLabel{ExpectedValidity: "suspect"}
	orders, cart := confirmed("h", "pool_exhaustion", "service:orders-db"), confirmed("h9", "pool_exhaustion", "service:cart-db")
	bare, words, gc := actual("pool_exhaustion", ""), actual("", "The pool was full"), actual("garbage_collection", "")
	for name, tc := range map[string]struct {
		label    rcaPromotedLabel
		places   map[string]string
		verdicts []rcaExportedCandidate
		want     string
	}{
		"two causes, an outcome expected":      {abstains, nil, []rcaExportedCandidate{bare, gc}, "do not name one cause"},
		"two causes, a validity expected":      {suspect, nil, []rcaExportedCandidate{bare, gc}, "do not name one cause"},
		"a third names another":                {abstains, nil, []rcaExportedCandidate{bare, orders, gc}, "do not name one cause"},
		"two places, an outcome expected":      {abstains, nil, []rcaExportedCandidate{orders, cart}, "do not name one cause"},
		"one cause, an outcome expected":       {abstains, nil, []rcaExportedCandidate{orders, bare}, ""},
		"their own words, an outcome expected": {abstains, nil, []rcaExportedCandidate{words, words}, ""},
		"two places":                           {pool(""), nil, []rcaExportedCandidate{orders, cart}, "fewer than 2 name pool_exhaustion"},
		"two hypotheses of no place":           {pool(""), nil, []rcaExportedCandidate{confirmed("h", "pool_exhaustion", ""), confirmed("h9", "pool_exhaustion", "")}, "fewer than 2"},
		"a place that is neither's":            {pool("billing-db"), nil, []rcaExportedCandidate{orders, cart}, `at "service:orders-db", which the trial does not expect`},
		"a place that is one's":                {pool("orders-db"), nil, []rcaExportedCandidate{orders, cart}, `at "service:cart-db", which the trial does not expect`},
		"two places called the same":           {pool("db"), map[string]string{"service:orders-db": "db", "service:cart-db": "db"}, []rcaExportedCandidate{orders, cart}, "fewer than 2"},
		"a place nobody named":                 {pool("orders-db"), nil, []rcaExportedCandidate{bare, bare}, `pool_exhaustion at "orders-db"`},
		"one place":                            {pool("orders-db"), nil, []rcaExportedCandidate{orders, orders}, ""},
		"one place, renamed in the copy":       {pool("db-1"), map[string]string{"service:orders-db": "db-1"}, []rcaExportedCandidate{orders, orders}, ""},
		"a place that one of them named":       {pool("orders-db"), nil, []rcaExportedCandidate{bare, orders}, ""},
		"a place in their own words":           {pool("orders-db"), nil, []rcaExportedCandidate{bare, words}, ""},
	} {
		if _, err := promotedBy(tc.label, tc.places, tc.verdicts...); tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
			t.Errorf("%s: %v, want %q", name, err, tc.want)
		}
	}
	// What somebody who is not listed says may contradict them.
	on := func(hypothesis string, c rcaExportedCandidate) rcaExportedCandidate {
		c.HypothesisID = hypothesis
		return c
	}
	both := pool("")
	both.ExpectedSignatures = append(both.ExpectedSignatures, rca.EvalSignature{Signature: "garbage_collection", Role: rca.EvalRoleConsequence})
	const inWords, another = `"Dee" says in their own words`, `"Dee", who is not listed as a reviewer, named `
	for name, tc := range map[string]struct {
		label rcaPromotedLabel
		other rcaExportedCandidate
		kind  string
		want  string
	}{
		"their own words":                         {pool(""), words, "user", inWords},
		"their own words on another hypothesis":   {pool(""), on("h2", actual("", "DNS outage")), "user", inWords},
		"their own words beside the signature":    {pool(""), actual("pool_exhaustion", "in cart, not orders"), "user", inWords},
		"their own words, an outcome expected":    {abstains, words, "user", inWords},
		"another signature":                       {pool(""), gc, "user", another + "garbage_collection"},
		"another signature on another hypothesis": {pool(""), on("h2", gc), "user", another + "garbage_collection"},
		"another signature, an outcome expected":  {abstains, on("h2", gc), "user", another + "garbage_collection"},
		"another place":                           {pool(""), cart, "user", another + `pool_exhaustion at "service:cart-db"`},
		"another place, an outcome expected":      {abstains, cart, "user", another},
		"the consequence as the cause":            {both, gc, "user", another + "garbage_collection"},
		"the consequence":                         {both, confirmed("h9", "garbage_collection", "service:cart-db"), "user", ""},
		"the same signature":                      {pool(""), on("h2", bare), "user", ""},
		"the same place":                          {pool(""), orders, "user", ""},
		"the same place, an outcome expected":     {abstains, orders, "user", ""},
		"a robot":                                 {pool(""), gc, "service_account", ""},
	} {
		p, verdicts := promotionOf(tc.label, nil, orders, bare, tc.other)
		p.Reviewers = p.Reviewers[:2]
		verdicts[2].Reviews = []rcaExportedReview{{Reviewer: "Dee", Kind: tc.kind}}
		if _, err := p.label(verdicts); tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
			t.Errorf("%s: %v, want %q", name, err, tc.want)
		}
	}
	// A third who is listed is no better.
	for name, third := range map[string]rcaExportedCandidate{"another place": cart, "the consequence as the cause": gc} {
		if _, err := promotedBy(both, nil, orders, orders, third); err == nil || !strings.Contains(err.Error(), "the trial or another reviewer contradicts") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestRCATrialPromoteTakesTheWindowOfAListedReviewer(t *testing.T) {
	start, end := trialRunStart.Add(60e9), trialRunStart.Add(120e9)
	label := rcaPromotedLabel{ExpectedOutcome: "insufficient_evidence"}
	verdict := func(reviews ...rcaExportedReview) rcaExportedCandidate {
		return rcaExportedCandidate{Verdict: "actual_cause", ActualSignature: "pool_exhaustion", Reviews: reviews}
	}
	for name, review := range map[string]rcaExportedReview{
		"a robot":             {Reviewer: "robot", Kind: "service_account", FaultStart: &start, FaultEnd: &end},
		"an imported verdict": {Reviewer: "Ann", Kind: "imported", FaultStart: &start, FaultEnd: &end},
		"somebody not listed": {Reviewer: "Dee", Kind: "user", FaultStart: &start, FaultEnd: &end},
	} {
		if trial, err := promotedBy(label, nil, verdict(review), verdict()); err != nil || trial.FaultStart != nil || trial.FaultEnd != nil {
			t.Errorf("%s: window %v to %v (%v)", name, trial.FaultStart, trial.FaultEnd, err)
		}
	}
	trial, err := promotedBy(label, nil, verdict(), verdict(rcaExportedReview{Reviewer: "Bob", Kind: "user", ReviewedAt: end, FaultStart: &start, FaultEnd: &end}))
	if err != nil || trial.FaultStart == nil || !trial.FaultStart.Equal(start) || !trial.FaultEnd.Equal(end) {
		t.Errorf("%v to %v (%v)", trial.FaultStart, trial.FaultEnd, err)
	}
}

// The start of a consequence is not the fault's, and of two windows none is right by
// who is listed first.
func TestRCATrialPromoteTakesTheWindowOfTheRoot(t *testing.T) {
	label := rcaPromotedLabel{ExpectedSignatures: []rca.EvalSignature{{Signature: "pool_exhaustion", Role: rca.EvalRoleRoot}, {Signature: "garbage_collection", Role: rca.EvalRoleConsequence}}}
	start, end, later := trialRunStart.Add(8*time.Minute), trialRunStart.Add(12*time.Minute), trialRunStart.Add(25*time.Minute)
	of := func(name string, start, end time.Time) rcaExportedReview {
		return rcaExportedReview{Reviewer: name, Kind: "user", ReviewedAt: trialRunStart, FaultStart: &start, FaultEnd: &end}
	}
	gc := rcaExportedCandidate{AnalysisID: "rca-1", RunID: "run-1", Status: "candidate", Verdict: "confirmed", HypothesisID: "h9", ActualSignature: "garbage_collection", Reviews: []rcaExportedReview{of("Ann", end, later)}}
	root := func(reviews ...rcaExportedReview) rcaExportedCandidate {
		return rcaExportedCandidate{Verdict: "confirmed", HypothesisID: "h", ActualSignature: "pool_exhaustion", Reviews: reviews}
	}
	p, verdicts := promotionOf(label, nil, root(), root(of("Bob", start, end)))
	if trial, err := p.label(append([]rcaExportedCandidate{gc}, verdicts...)); err != nil || !trial.FaultStart.Equal(start) || !trial.FaultEnd.Equal(end) {
		t.Errorf("%v to %v (%v)", trial.FaultStart, trial.FaultEnd, err)
	}
	if _, err := promotedBy(label, nil, root(of("Ann", start, end)), root(of("Bob", start, end))); err != nil {
		t.Error(err)
	}
	if _, err := promotedBy(label, nil, root(of("Ann", start, later)), root(of("Bob", start, end))); err == nil || !strings.Contains(err.Error(), "do not give one fault window") {
		t.Error(err)
	}
	// A start without an end is not taken, but has to be the same, whoever is first.
	alone := func(name string, start time.Time) rcaExportedReview {
		review := of(name, start, end)
		review.FaultEnd = nil
		return review
	}
	if trial, err := promotedBy(label, nil, root(alone("Ann", start)), root(of("Bob", start, end))); err != nil || !trial.FaultStart.Equal(start) || !trial.FaultEnd.Equal(end) {
		t.Errorf("%v to %v (%v)", trial.FaultStart, trial.FaultEnd, err)
	}
	early := start.Add(-time.Minute)
	for _, reviews := range [][2]rcaExportedReview{{alone("Ann", early), of("Bob", start, end)}, {of("Ann", start, end), alone("Bob", early)}} {
		if _, err := promotedBy(label, nil, root(reviews[0]), root(reviews[1])); err == nil || !strings.Contains(err.Error(), "do not give one fault window") {
			t.Error(err)
		}
	}
	label.FaultStart, label.FaultEnd = &start, &end
	if _, err := promotedBy(label, nil, root(alone("Ann", early)), root(of("Bob", start, end))); err != nil {
		t.Error(err)
	}
	if trial, err := promotedBy(label, nil, root(of("Ann", start, later)), root(of("Bob", start, end))); err != nil || !trial.FaultEnd.Equal(end) {
		t.Error(err)
	}
}

func TestRCATrialPromoteRecordsAnotherRunAndKeepsItsFilesOut(t *testing.T) {
	f := newTrialFixture(t)
	f.controller.evidence["run-2"] = hexDigest("c")
	if err := f.promote(t, strings.Replace(promotedCandidatesJSON, `"run_id":"run-1"`, `"run_id":"run-1","evidence_digest":"was"`, -1), strings.Replace(promotionJSON, `"analysis_id":"rca-1"`, `"analysis_id":"rca-1","run_id":"run-2"`, 1)); err != nil {
		t.Fatal(err)
	}
	if got := f.trials(t)[0]; got.RunID != "run-2" || got.Field.ReviewedRunID != "run-1" || got.Field.ReviewedEvidenceDigest != "was" {
		t.Fatalf("%+v", got.Field)
	}
	outside, inside := t.TempDir(), filepath.Join(f.corpus, "promotion.json")
	candidates := filepath.Join(outside, "candidates.json")
	f.write(t, candidates, []byte(promotedCandidatesJSON))
	f.write(t, inside, []byte(promotionJSON))
	promotion, exported := filepath.Join(outside, "p.json"), filepath.Join(f.corpus, "candidates.json")
	f.write(t, promotion, []byte(promotionJSON))
	f.write(t, exported, []byte(promotedCandidatesJSON))
	link := filepath.Join(outside, "promotion.json")
	if err := os.Symlink(inside, link); err != nil {
		t.Fatal(err)
	}
	for _, files := range [][2]string{{candidates, inside}, {candidates, link}, {exported, promotion}} {
		err := executeWorkflowCommand(context.Background(), "rca", []string{"trial", "promote", "--corpus", f.corpus, "--candidates", files[0], "--promotion", files[1], "--api", f.url}, &bytes.Buffer{})
		if err == nil || !strings.Contains(err.Error(), "is in the evaluation corpus") {
			t.Errorf("%v: %v", files, err)
		}
	}
}

func TestHasWholeName(t *testing.T) {
	for text, want := range map[string]bool{"expected": false, "ask ED.": true, "Ed": true, "edited by ed": true, "ed_1": false, "\u00e9ed ed\u00e9": false} {
		if hasWholeName(text, "Ed") != want {
			t.Errorf("%q: want %v", text, want)
		}
	}
	// Where words have no spaces between them, a name may be beside any letter.
	for _, tc := range [][2]string{{"reported by 田中さん", "田中"}, {"田中san", "田中"}, {"Annさん", "Ann"}, {"マリーsan", "マリー"}, {"김철수가", "김철수"}, {"คุณสมชายแจ้ง", "สมชาย"}} {
		if !hasWholeName(tc[0], tc[1]) {
			t.Errorf("%q: no %q", tc[0], tc[1])
		}
	}
}
