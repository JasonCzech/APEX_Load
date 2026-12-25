package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/rca"
)

const promotedCandidatesJSON = `{"schema":"apexload.rca_trial_candidates.v1","project_id":"shop","candidates":[
 {"analysis_id":"rca-1","run_id":"run-1","verdict":"confirmed","hypothesis_id":"h","actual_signature":"pool_exhaustion","status":"candidate",
  "fault_start":"2027-01-05T12:08:00Z","fault_end":"2027-01-05T12:12:00Z",
  "reviews":[{"reviewer":"Ann Example","kind":"user","reviewed_at":"2027-01-06T09:00:00Z"},{"reviewer":"robot","kind":"service_account","reviewed_at":"2027-01-06T09:00:00Z"}]},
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
	if err := f.promote(t, promotedCandidatesJSON, promotionJSON); err != nil {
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
	if err := executeWorkflowCommand(context.Background(), "rca", []string{"eval", "--corpus", f.corpus, "--split", "all", "--replay", "--api", f.url}, &bytes.Buffer{}); err != nil {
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
		"a second reviewer":             {nil, []edit{{`,{"name":"Bob Example","as":"analyst-2","independent":true}`, ``}}, nil, "second reviewer"},
		"a second who judged alone":     {nil, []edit{{`"as":"analyst-2","independent":true`, `"as":"analyst-2","independent":false`}}, nil, "second reviewer"},
		"a reviewer, not a robot":       {nil, []edit{{`"Bob Example"`, `"robot"`}}, nil, "no verdict of a person"},
		"a reviewer who names a cause":  {nil, []edit{{`"Bob Example"`, `"Cid Example"`}}, nil, "no verdict of a person"},
		"two people":                    {nil, []edit{{`"Bob Example"`, `"Ann Example"`}}, nil, "listed twice"},
		"a name to go by":               {nil, []edit{{`"analyst-2"`, `"bob example"`}}, nil, "other than their name"},
		"agreement":                     {[]edit{{`"rejected"`, `"confirmed","actual_signature":"garbage_collection"`}}, []edit{{`"Bob Example"`, `"Cid Example"`}}, nil, "named garbage_collection"},
		"an undisputed verdict":         {[]edit{{`"actual_signature":"pool_exhaustion","status":"candidate"`, `"actual_signature":"pool_exhaustion","status":"disputed"`}}, nil, nil, "contradicts"},
		"a cause":                       {nil, []edit{{`"analysis_id":"rca-1"`, `"analysis_id":"rca-2"`}}, nil, "no candidate says"},
		"evidence":                      {nil, []edit{{`{"kind":"incident_record","reference":"INC-17","shows":"pool at its limit"}`, ``}}, nil, "evidence of the cause"},
		"evidence beside the analysis":  {nil, []edit{{`INC-17`, `analysis rca-1`}}, nil, "no evidence of the cause"},
		"a fault end":                   {[]edit{{`"fault_end":"2027-01-05T12:12:00Z",`, ``}}, nil, nil, "fault end"},
		"a fault during the run":        {[]edit{{`12:08:00Z`, `10:08:00Z`}, {`12:12:00Z`, `10:12:00Z`}}, nil, nil, "not during run"},
		"the run":                       {nil, nil, func(c *rcaTrialController) { delete(c.evidence, "run-1") }, "test not found"},
		"the archive as it was":         {nil, nil, func(c *rcaTrialController) { c.tampered = true }, "retained archive is missing"},
		"the names that were removed":   {nil, []edit{{`"Example & Sons"`, ``}}, nil, "removed_names"},
		"a label without names":         {nil, []edit{{`pool at its limit`, `EXAMPLE \u0026 sons had its pool full`}}, nil, "identifiers are not removed: the trial"},
		"an archive without names":      {nil, []edit{{`"Example & Sons"`, `"Garbage_Collection"`}}, nil, "identifiers are not removed: the analysis"},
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
