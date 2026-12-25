package main

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/rca"
)

const rcaTrialPromotionSchema = "apexload.rca_trial_promotion.v1"

// rcaTrialPromotion is what somebody who curates a candidate adds to it. It
// stays out of the corpus, as it holds the names that were removed.
type rcaTrialPromotion struct {
	Schema     string `json:"schema"`
	AnalysisID string `json:"analysis_id"`
	// RunID is the run to record, when that is a copy without the customer's names
	// and not the run the verdicts are on.
	RunID         string                  `json:"run_id,omitempty"`
	BaselineRunID string                  `json:"baseline_run_id,omitempty"`
	Reviewers     []rcaPromotedReviewer   `json:"reviewers"`
	CauseEvidence []rca.EvalCauseEvidence `json:"cause_evidence"`
	// RemovedNames are the names of customers, their systems and their people. The
	// trial and its assessment are searched for them.
	RemovedNames []string `json:"removed_names"`
	// Trial is the label.
	Trial rcaPromotedLabel `json:"trial"`
}

// rcaPromotedReviewer is a person as the candidates name them, and what the
// corpus is to call them.
type rcaPromotedReviewer struct {
	Name        string `json:"name"`
	As          string `json:"as"`
	Independent bool   `json:"independent"`
}

type rcaPromotedLabel struct {
	ID    string `json:"id"`
	Class string `json:"class"`
	Case  string `json:"case,omitempty"`
	// FaultStart and FaultEnd are needed where no reviewer gave both.
	FaultStart         *time.Time          `json:"fault_start,omitempty"`
	FaultEnd           *time.Time          `json:"fault_end,omitempty"`
	ExpectedSignatures []rca.EvalSignature `json:"expected_signatures,omitempty"`
	ExpectedMatch      string              `json:"expected_match,omitempty"`
	ExpectedOutcome    string              `json:"expected_outcome,omitempty"`
	ExpectedValidity   string              `json:"expected_validity,omitempty"`
	Targets            []rca.EvalTarget    `json:"targets,omitempty"`
	Providers          []string            `json:"providers,omitempty"`
}

// rcaExportedCandidate is what a promotion reads of a candidate.
type rcaExportedCandidate struct {
	AnalysisID      string     `json:"analysis_id"`
	RunID           string     `json:"run_id"`
	Verdict         string     `json:"verdict"`
	ActualSignature string     `json:"actual_signature"`
	ActualCause     string     `json:"actual_cause"`
	FaultStart      *time.Time `json:"fault_start"`
	FaultEnd        *time.Time `json:"fault_end"`
	Status          string     `json:"status"`
	Reviews         []struct {
		Reviewer   string    `json:"reviewer"`
		Kind       string    `json:"kind"`
		ReviewedAt time.Time `json:"reviewed_at"`
	} `json:"reviews"`
}

// namesCause reports whether a candidate says what the cause was.
func (c rcaExportedCandidate) namesCause() bool {
	return (c.Verdict == "confirmed" || c.Verdict == "actual_cause") && (c.ActualSignature != "" || c.ActualCause != "")
}

func executeRCATrialPromote(ctx context.Context, args []string, out io.Writer) error {
	flags := newAnalysisCLIFlags("rca trial promote")
	corpus := flags.set.String("corpus", "", "corpus directory holding manifest.json")
	candidatesFile := flags.set.String("candidates", "", "what rca trial candidates wrote")
	promotionFile := flags.set.String("promotion", "", "the label, and what the candidate lacks")
	timeout := flags.set.Duration("timeout", 30*time.Minute, "how long the archive and its analysis may take to settle")
	if done, err := flags.parse(args, rcaTrialUsage, out); done || err != nil {
		return err
	}
	if *corpus == "" || *candidatesFile == "" || *promotionFile == "" {
		return errors.New("rca trial promote needs --corpus, --candidates and --promotion")
	}
	var promotion rcaTrialPromotion
	data, err := readBounded(*promotionFile, maxRCAEvalManifestBytes)
	if err != nil {
		return err
	}
	if err := decodeStrictly(data, &promotion); err != nil {
		return fmt.Errorf("%s: %w", *promotionFile, err)
	}
	var exported struct {
		Schema     string                 `json:"schema"`
		Candidates []rcaExportedCandidate `json:"candidates"`
	}
	if data, err = readBounded(*candidatesFile, maxRCAFaultJournalSize); err != nil {
		return err
	}
	if err := json.Unmarshal(data, &exported); err != nil || exported.Schema != rcaTrialCandidatesSchema {
		return fmt.Errorf("%s is not a %s", *candidatesFile, rcaTrialCandidatesSchema)
	}
	trial, err := promotion.label(exported.Candidates)
	if err != nil {
		return fmt.Errorf("not promoted: %w", err)
	}
	client, err := flags.client()
	if err != nil {
		return err
	}
	client.Client.Timeout = rcaTrialRequestTimeout
	ctx, cancel := context.WithTimeout(ctx, *timeout)
	defer cancel()
	added, trial, err := promoteRCATrial(ctx, client, *corpus, trial, promotion.RemovedNames)
	if err != nil {
		return fmt.Errorf("trial %s not promoted: %w", trial.ID, err)
	}
	return writeRCATrial(out, added, trial)
}

// label makes a field trial of a candidate, but for the digests of its evidence.
func (p rcaTrialPromotion) label(candidates []rcaExportedCandidate) (rca.EvalTrial, error) {
	l := p.Trial
	trial := rca.EvalTrial{ID: l.ID, Seed: "field/" + l.ID, Class: l.Class, Case: l.Case, FaultStart: l.FaultStart, FaultEnd: l.FaultEnd,
		ExpectedSignatures: l.ExpectedSignatures, ExpectedMatch: l.ExpectedMatch, ExpectedOutcome: l.ExpectedOutcome, ExpectedValidity: l.ExpectedValidity,
		Targets: l.Targets, Providers: l.Providers, Origin: rca.OriginField, BaselineRunID: p.BaselineRunID, Assessment: "assessments/" + l.ID + ".json",
		Field: &rca.EvalField{AnalysisID: p.AnalysisID, CauseEvidence: p.CauseEvidence, IdentifiersRemoved: true}}
	trial.Split = rca.EvalSplit(trial.Seed)
	switch {
	case p.Schema != rcaTrialPromotionSchema:
		return trial, fmt.Errorf("the promotion's schema must be %s", rcaTrialPromotionSchema)
	case !rcaPlanName.MatchString(l.ID):
		return trial, fmt.Errorf("trial ID %q must be of lower-case letters, digits, - and _", l.ID)
	case len(p.RemovedNames) == 0 || slices.ContainsFunc(p.RemovedNames, func(name string) bool { return strings.TrimSpace(name) == "" }):
		return trial, errors.New("removed_names must list the names of the customer, their systems and their people, which are looked for in what is recorded")
	}
	var causes []rcaExportedCandidate
	for _, c := range candidates {
		if c.AnalysisID == p.AnalysisID {
			trial.RunID = c.RunID
			if c.namesCause() {
				causes = append(causes, c)
			}
		}
	}
	if len(causes) == 0 {
		return trial, fmt.Errorf("no candidate says what the cause was that analysis %q was to find", p.AnalysisID)
	}
	trial.RunID = cmp.Or(p.RunID, trial.RunID)
	// Who, judging on their own, named a cause: by the signature, or "" for one in
	// their own words, which whoever wrote the label has read.
	named := map[string]map[string]bool{}
	seen := map[string]bool{}
	for _, r := range p.Reviewers {
		if seen[r.Name] {
			return trial, fmt.Errorf("reviewer %q is listed twice", r.Name)
		}
		seen[r.Name] = true
		if strings.TrimSpace(r.As) == "" || strings.EqualFold(strings.TrimSpace(r.As), r.Name) {
			return trial, fmt.Errorf("reviewer %q: as must be what to call them in the corpus, other than their name", r.Name)
		}
		var at time.Time
		for _, c := range causes {
			for _, review := range c.Reviews {
				if review.Reviewer != r.Name || review.Kind == "service_account" || review.Kind == "imported" {
					continue
				}
				switch {
				case c.Status != "candidate":
					return trial, fmt.Errorf("another analyst contradicts the verdict of %q: settle that first", r.Name)
				case c.ActualSignature != "" && len(l.ExpectedSignatures) > 0 && !slices.ContainsFunc(l.ExpectedSignatures, func(s rca.EvalSignature) bool { return s.Signature == c.ActualSignature }):
					return trial, fmt.Errorf("%q named %s, which the trial does not expect", r.Name, c.ActualSignature)
				}
				if review.ReviewedAt.After(at) {
					at = review.ReviewedAt
				}
				if r.Independent {
					if named[c.ActualSignature] == nil {
						named[c.ActualSignature] = map[string]bool{}
					}
					named[c.ActualSignature][r.Name] = true
				}
				// A window is of one verdict: a start and an end of two people's are none.
				if l.FaultStart == nil && l.FaultEnd == nil && trial.FaultEnd == nil && c.FaultStart != nil && c.FaultEnd != nil {
					trial.FaultStart, trial.FaultEnd = c.FaultStart, c.FaultEnd
				}
			}
		}
		if at.IsZero() {
			return trial, fmt.Errorf("the candidates have no verdict of a person %q that names the cause", r.Name)
		}
		trial.Field.Reviews = append(trial.Field.Reviews, rca.EvalFieldReview{Reviewer: r.As, ReviewedAt: at, Independent: r.Independent})
	}
	return trial, checkRCACauseAgreed(trial, named)
}

// checkRCACauseAgreed fails unless enough people named each root the trial
// expects, or one of them where any is right.
func checkRCACauseAgreed(trial rca.EvalTrial, named map[string]map[string]bool) error {
	var short []string
	roots := 0
	for _, s := range trial.ExpectedSignatures {
		if s.Role != rca.EvalRoleRoot {
			continue
		}
		roots++
		people := len(named[""])
		for name := range named[s.Signature] {
			if !named[""][name] {
				people++
			}
		}
		if people < rca.MinFieldReviewers {
			short = append(short, s.Signature)
		}
	}
	if len(short) == 0 || trial.ExpectedMatch == rca.EvalMatchAny && len(short) < roots {
		return nil
	}
	return fmt.Errorf("a second reviewer who judged on their own is missing: fewer than %d name %s", rca.MinFieldReviewers, strings.Join(short, ", "))
}

// promoteRCATrial records a labelled field trial once its run's archive is seen to
// be there and whole, and nothing that is written has a name that was removed.
func promoteRCATrial(ctx context.Context, client *ApiClient, corpus string, trial rca.EvalTrial, names []string) (bool, rca.EvalTrial, error) {
	manifest, err := readRCAEvalManifest(corpus)
	if err != nil {
		return false, trial, err
	}
	if i := slices.IndexFunc(manifest.Trials, func(t rca.EvalTrial) bool { return t.ID == trial.ID }); i >= 0 {
		_, _, err := withRCATrial(manifest, trial)
		return false, manifest.Trials[i], err
	}
	// Everything but the archive, before the controller is asked for anything.
	unpinned := trial
	unpinned.EvidenceDigest = strings.Repeat("0", 64)
	if _, _, err := withRCATrial(manifest, unpinned); err != nil {
		return false, trial, err
	}
	if err := checkRCANamesRemoved("the trial", trial, names); err != nil {
		return false, trial, err
	}
	// A run may fail because of its fault, and is a trial all the same.
	_, started, ended, err := endedRCARun(ctx, client, trial.RunID)
	if err != nil {
		return false, trial, err
	}
	if !trial.FaultStart.Before(ended) || !trial.FaultEnd.After(started) {
		return false, trial, fmt.Errorf("the fault was not during run %s", trial.RunID)
	}
	if _, err := verifiedRCAArchive(ctx, client, trial.RunID); err != nil {
		return false, trial, fmt.Errorf("a retained archive is missing: %w", err)
	}
	return recordRCATrial(ctx, client, corpus, trial, func(analysis rcaTrialAnalysis) ([]byte, error) {
		body, err := fieldRCAAssessment(analysis)
		if err != nil {
			return nil, err
		}
		return body, checkRCANamesRemoved("the analysis of the archive", json.RawMessage(body), names)
	})
}

// fieldRCAAssessment is what the corpus keeps of a field trial's analysis: the
// assessment alone. The rest of the answer quotes device logs and the request.
func fieldRCAAssessment(analysis rcaTrialAnalysis) ([]byte, error) {
	var answer struct {
		Assessment json.RawMessage `json:"assessment"`
	}
	if err := json.Unmarshal(analysis.body, &answer); err != nil {
		return nil, err
	}
	if len(answer.Assessment) == 0 || bytes.Equal(answer.Assessment, []byte("null")) {
		return nil, fmt.Errorf("analysis %s has no assessment", analysis.AnalysisID)
	}
	return answer.Assessment, nil
}

// checkRCANamesRemoved fails when a text or a key of a value has one of the names,
// in capitals or not.
func checkRCANamesRemoved(what string, value any, names []string) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	// Decoded, as the encoding escapes some characters of a name.
	var decoded any
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	var find func(any) error
	inText := func(text string) error {
		for _, name := range names {
			if strings.Contains(strings.ToLower(text), strings.ToLower(strings.TrimSpace(name))) {
				return fmt.Errorf("customers' identifiers are not removed: %s has %q in %q", what, name, text)
			}
		}
		return nil
	}
	find = func(v any) error {
		switch v := v.(type) {
		case string:
			return inText(v)
		case []any:
			for _, item := range v {
				if err := find(item); err != nil {
					return err
				}
			}
		case map[string]any:
			for key, item := range v {
				if err := errors.Join(inText(key), find(item)); err != nil {
					return err
				}
			}
		}
		return nil
	}
	return find(decoded)
}
