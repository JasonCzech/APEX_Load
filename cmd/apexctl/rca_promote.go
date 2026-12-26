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
	"unicode"
	"unicode/utf8"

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
	// trial and its assessment are searched for them, and for the reviewers'.
	RemovedNames []string `json:"removed_names"`
	// Places are what the recorded run calls a target_entity of the candidates,
	// where that is something else.
	Places map[string]string `json:"places,omitempty"`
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
	// FaultStart and FaultEnd are needed where no reviewer who named a root gave
	// both, or two gave others.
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
	AnalysisID      string              `json:"analysis_id"`
	RunID           string              `json:"run_id"`
	EvidenceDigest  string              `json:"evidence_digest"`
	Verdict         string              `json:"verdict"`
	HypothesisID    string              `json:"hypothesis_id"`
	TargetEntity    string              `json:"target_entity"`
	ActualSignature string              `json:"actual_signature"`
	ActualCause     string              `json:"actual_cause"`
	Status          string              `json:"status"`
	Reviews         []rcaExportedReview `json:"reviews"`
}

type rcaExportedReview struct {
	Reviewer   string     `json:"reviewer"`
	Kind       string     `json:"kind"`
	ReviewedAt time.Time  `json:"reviewed_at"`
	FaultStart *time.Time `json:"fault_start"`
	FaultEnd   *time.Time `json:"fault_end"`
}

// byPerson reports whether a review is somebody's: not an automation's, nor one of
// which only an imported file says whose it is.
func (r rcaExportedReview) byPerson() bool {
	return r.Kind != "service_account" && r.Kind != "imported"
}

// namesCause reports whether a candidate says what the cause was.
func (c rcaExportedCandidate) namesCause() bool {
	return (c.Verdict == "confirmed" || c.Verdict == "actual_cause") && (c.ActualSignature != "" || c.ActualCause != "")
}

// place is where a candidate puts the cause. Only one that confirms a hypothesis
// says so: any other is on what the cause was not.
func (c rcaExportedCandidate) place() string {
	if c.Verdict != "confirmed" {
		return ""
	}
	return cmp.Or(c.TargetEntity, "hypothesis "+c.HypothesisID)
}

// rcaNamedCause is a cause a reviewer named. Without a signature it is in their own
// words, which whoever wrote the label has read.
type rcaNamedCause struct {
	reviewer    string
	independent bool
	signature   string
	place       string
	words       bool
	// actual says that they gave it as the cause, and confirmed no hypothesis.
	actual bool
}

func (c rcaExportedCandidate) namedBy(reviewer string, independent bool) rcaNamedCause {
	return rcaNamedCause{reviewer: reviewer, independent: independent, signature: c.ActualSignature, place: c.place(), words: c.ActualCause != "", actual: c.Verdict == "actual_cause"}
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
	data, err := readOutsideRCACorpus(*promotionFile, maxRCAEvalManifestBytes)
	if err != nil {
		return err
	}
	if err := decodeStrictly(data, &promotion); err != nil {
		return fmt.Errorf("%s: %w", *promotionFile, err)
	}
	var exported struct {
		Schema     string                 `json:"schema"`
		Candidates []rcaExportedCandidate `json:"candidates"`
		Truncated  bool                   `json:"truncated"`
	}
	if data, err = readOutsideRCACorpus(*candidatesFile, maxRCAFaultJournalSize); err != nil {
		return err
	}
	if err := json.Unmarshal(data, &exported); err != nil || exported.Schema != rcaTrialCandidatesSchema {
		return fmt.Errorf("%s is not a %s", *candidatesFile, rcaTrialCandidatesSchema)
	}
	if exported.Truncated {
		return fmt.Errorf("not promoted: %s does not have all the project's verdicts, so one that names another cause may be missing", *candidatesFile)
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
	added, trial, err := promoteRCATrial(ctx, client, *corpus, trial, reviewedRCADigest(exported.Candidates, trial), promotion.names())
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
	var reviewed rcaExportedCandidate
	for _, c := range candidates {
		if c.AnalysisID == p.AnalysisID {
			reviewed = c
			if c.namesCause() {
				causes = append(causes, c)
			}
		}
	}
	if len(causes) == 0 {
		return trial, fmt.Errorf("no candidate says what the cause was that analysis %q was to find", p.AnalysisID)
	}
	if trial.RunID = cmp.Or(p.RunID, reviewed.RunID); trial.RunID != reviewed.RunID {
		trial.Field.ReviewedRunID, trial.Field.ReviewedEvidenceDigest = reviewed.RunID, reviewed.EvidenceDigest
	}
	var named []rcaNamedCause
	var start *time.Time
	windowsDiffer := false
	seen := map[string]bool{}
	for _, r := range p.Reviewers {
		if seen[r.Name] {
			return trial, fmt.Errorf("reviewer %q is listed twice", r.Name)
		}
		seen[r.Name] = true
		if strings.TrimSpace(r.As) == "" || hasWholeName(r.As, r.Name) {
			return trial, fmt.Errorf("reviewer %q: as must be what to call them in the corpus, other than their name", r.Name)
		}
		var at time.Time
		for _, c := range causes {
			for _, review := range c.Reviews {
				if review.Reviewer != r.Name || !review.byPerson() {
					continue
				}
				cause := c.namedBy(r.Name, r.Independent)
				switch {
				case c.Status != "candidate":
					return trial, fmt.Errorf("another analyst contradicts the verdict of %q: settle that first", r.Name)
				case cause.signature != "" && len(l.ExpectedSignatures) > 0 && !slices.ContainsFunc(l.ExpectedSignatures, func(s rca.EvalSignature) bool { return p.expects(s, cause) }):
					return trial, fmt.Errorf("%q named %s, which the trial does not expect; places can say what the run calls a place", r.Name, describeRCACause(cause.signature, cause.place))
				}
				named = append(named, cause)
				if review.ReviewedAt.After(at) {
					at = review.ReviewedAt
				}
				// A window is of one verdict: a start and an end of two people's are none.
				// One of a consequence is not the fault's. A start given alone is not taken,
				// but may contradict another.
				if l.FaultStart != nil || l.FaultEnd != nil || review.FaultStart == nil || !p.mayBeRoot(cause) {
					continue
				}
				start = cmp.Or(start, review.FaultStart)
				windowsDiffer = windowsDiffer || !start.Equal(*review.FaultStart)
				if review.FaultEnd == nil {
					continue
				}
				if trial.FaultStart == nil {
					trial.FaultStart, trial.FaultEnd = review.FaultStart, review.FaultEnd
				}
				windowsDiffer = windowsDiffer || !trial.FaultEnd.Equal(*review.FaultEnd)
			}
		}
		if at.IsZero() {
			return trial, fmt.Errorf("the candidates have no verdict of a person %q that names the cause", r.Name)
		}
		trial.Field.Reviews = append(trial.Field.Reviews, rca.EvalFieldReview{Reviewer: r.As, ReviewedAt: at, Independent: r.Independent})
	}
	if err := p.checkCauseAgreed(named); err != nil {
		return trial, err
	}
	for _, c := range named {
		if len(l.ExpectedSignatures) > 0 && c.signature != "" && !p.fits(c, l.ExpectedSignatures, named) {
			return trial, fmt.Errorf("%q named %s as the cause, which the trial or another reviewer contradicts: settle that first", c.reviewer, describeRCACause(c.signature, c.place))
		}
	}
	if err := p.checkOthersAgree(causes, named, seen); err != nil {
		return trial, err
	}
	if windowsDiffer {
		return trial, errors.New("the reviewers do not give one fault window: say in trial which fault_start and fault_end are right")
	}
	return trial, nil
}

// names are what must not be recorded.
func (p rcaTrialPromotion) names() rcaRemovedNames {
	out := rcaRemovedNames{removed: p.RemovedNames}
	for _, r := range p.Reviewers {
		out.reviewers = append(out.reviewers, r.Name)
	}
	return out
}

// expects reports whether a cause somebody named may be an expected one.
func (p rcaTrialPromotion) expects(s rca.EvalSignature, c rcaNamedCause) bool {
	return c.signature == s.Signature && (s.TargetEntity == "" || c.place == "" || rca.IsEntity(cmp.Or(p.Places[c.place], c.place), s.TargetEntity))
}

// mayBeRoot reports whether a cause somebody named may be a root of the trial's.
func (p rcaTrialPromotion) mayBeRoot(c rcaNamedCause) bool {
	return c.signature == "" || len(p.Trial.ExpectedSignatures) == 0 ||
		slices.ContainsFunc(p.Trial.ExpectedSignatures, func(s rca.EvalSignature) bool { return s.Role == rca.EvalRoleRoot && p.expects(s, c) })
}

// fits reports whether a cause somebody named is an expected one, and at no other
// place than a reviewer puts that root. Who gives a consequence as the cause says
// that the root is not it.
func (p rcaTrialPromotion) fits(c rcaNamedCause, expected []rca.EvalSignature, named []rcaNamedCause) bool {
	return slices.ContainsFunc(expected, func(s rca.EvalSignature) bool {
		if !p.expects(s, c) {
			return false
		}
		if s.Role == rca.EvalRoleConsequence {
			return !c.actual
		}
		here, elsewhere := map[string]bool{c.reviewer: true}, []string{}
		for _, other := range named {
			switch {
			case c.place == "" || other.place == "" || !p.expects(s, other):
			case other.place == c.place:
				here[other.reviewer] = true
			default:
				elsewhere = append(elsewhere, other.reviewer)
			}
		}
		return !slices.ContainsFunc(elsewhere, func(reviewer string) bool { return !here[reviewer] })
	})
}

// checkOthersAgree fails when somebody who is not listed as a reviewer names a cause
// that is not plainly the trial's: another, or one in their own words, which only a
// reader can tell from it.
func (p rcaTrialPromotion) checkOthersAgree(causes []rcaExportedCandidate, named []rcaNamedCause, listed map[string]bool) error {
	expected := p.Trial.ExpectedSignatures
	if len(expected) == 0 {
		expected = p.namedByAll(named)
	}
	for _, c := range causes {
		for _, review := range c.Reviews {
			if !review.byPerson() || listed[review.Reviewer] {
				continue
			}
			cause := c.namedBy(review.Reviewer, false)
			switch {
			case cause.words:
				return fmt.Errorf("%q says in their own words what the cause was: list them as a reviewer if it is the same, or settle that first", review.Reviewer)
			case !p.fits(cause, expected, named):
				return fmt.Errorf("%q, who is not listed as a reviewer, named %s, which is not the cause the trial expects or not where the reviewers put it: settle that first", review.Reviewer, describeRCACause(cause.signature, cause.place))
			}
		}
	}
	return nil
}

// namedByAll are the causes that every reviewer named, or may mean.
func (p rcaTrialPromotion) namedByAll(named []rcaNamedCause) []rca.EvalSignature {
	var out []rca.EvalSignature
	for _, c := range named {
		if s := (rca.EvalSignature{Signature: c.signature}); len(p.agreed(s, named)) == len(p.Reviewers) {
			out = append(out, s)
		}
	}
	return out
}

// agreed are the most reviewers who may all mean one expected cause, at one place, or
// none when fewer than enough of them judged on their own. Where the trial says the
// place, one of them has to.
func (p rcaTrialPromotion) agreed(s rca.EvalSignature, named []rcaNamedCause) map[string]bool {
	var most map[string]bool
	for _, at := range named {
		if at.signature != "" && !p.expects(s, at) {
			continue
		}
		people, independent, placed := map[string]bool{}, map[string]bool{}, s.TargetEntity == "" || at.place != ""
		for _, c := range named {
			if c.signature != "" && (c.signature != s.Signature || c.place != "" && c.place != at.place) {
				continue
			}
			people[c.reviewer] = true
			if c.independent {
				independent[c.reviewer] = true
			}
			placed = placed || c.words
		}
		if placed && len(independent) >= rca.MinFieldReviewers && len(people) > len(most) {
			most = people
		}
	}
	return most
}

// checkCauseAgreed fails unless enough people named each root the trial expects, or
// one of them where any is right. Where it expects none, all have to name one cause.
func (p rcaTrialPromotion) checkCauseAgreed(named []rcaNamedCause) error {
	var short []string
	roots := 0
	for _, s := range p.Trial.ExpectedSignatures {
		if s.Role != rca.EvalRoleRoot {
			continue
		}
		roots++
		if p.agreed(s, named) == nil {
			short = append(short, describeRCACause(s.Signature, s.TargetEntity))
		}
	}
	switch {
	case roots == 0:
		if len(p.namedByAll(named)) == 0 {
			return fmt.Errorf("a second reviewer who judged on their own is missing: the reviewers do not name one cause, %d of them independently", rca.MinFieldReviewers)
		}
		return nil
	case len(short) == 0 || p.Trial.ExpectedMatch == rca.EvalMatchAny && len(short) < roots:
		return nil
	}
	return fmt.Errorf("a second reviewer who judged on their own is missing: fewer than %d name %s", rca.MinFieldReviewers, strings.Join(short, ", "))
}

func describeRCACause(signature, place string) string {
	if place == "" {
		return signature
	}
	return fmt.Sprintf("%s at %q", signature, place)
}

// promoteRCATrial records a labelled field trial once its run's archive is seen to
// be there and whole, and to hold what the reviewed analysis read (its digest, or ""
// where the run is a copy or the candidate has none), and nothing that is written has a name that was removed.
func promoteRCATrial(ctx context.Context, client *ApiClient, corpus string, trial rca.EvalTrial, reviewed string, names rcaRemovedNames) (bool, rca.EvalTrial, error) {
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
	if reviewed != "" {
		if _, err := checkRCAEvidence(ctx, client, trial.RunID, reviewed); err != nil {
			return false, trial, fmt.Errorf("the archive is not the one the reviewers' analysis read: %w", err)
		}
	}
	return recordRCATrial(ctx, client, corpus, trial, func(analysis rcaTrialAnalysis) ([]byte, error) {
		body, err := fieldRCAAssessment(analysis)
		if err != nil {
			return nil, err
		}
		return body, checkRCANamesRemoved("the analysis of the archive", json.RawMessage(body), names)
	})
}

// reviewedRCADigest is the evidence the analysis a trial's reviewers judged read of
// the trial's own run, or "".
func reviewedRCADigest(candidates []rcaExportedCandidate, trial rca.EvalTrial) string {
	for _, c := range candidates {
		if c.AnalysisID == trial.Field.AnalysisID && c.RunID == trial.RunID && c.EvidenceDigest != "" {
			return c.EvidenceDigest
		}
	}
	return ""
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

// rcaRemovedNames are what is looked for in what is recorded. A reviewer's name is
// looked for as a word: it is not chosen, and a short one is in many others.
type rcaRemovedNames struct{ removed, reviewers []string }

// foundIn is the first of the names that a text has, in capitals or not.
func (n rcaRemovedNames) foundIn(text string) string {
	for _, name := range n.removed {
		if strings.Contains(strings.ToLower(text), strings.ToLower(strings.TrimSpace(name))) {
			return name
		}
	}
	for _, name := range n.reviewers {
		if hasWholeName(text, name) {
			return name
		}
	}
	return ""
}

// scriptsWithoutWordSpaces are those that write words, or a name and its particles,
// without a space between them.
var scriptsWithoutWordSpaces = []*unicode.RangeTable{unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Bopomofo, unicode.Hangul, unicode.Thai, unicode.Lao, unicode.Khmer, unicode.Myanmar, unicode.Tibetan}

// hasWholeName reports whether a text has a name that is no part of a longer word,
// in capitals or not. Beside a letter of a script without spaces between words,
// where a word ends cannot be told, and the name counts.
func hasWholeName(text, name string) bool {
	text, name = strings.ToLower(text), strings.ToLower(strings.TrimSpace(name))
	if name == "" {
		return false
	}
	inWord := func(r rune) bool {
		return (r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r)) && r != 'ー' && r != 'ｰ' && !unicode.In(r, scriptsWithoutWordSpaces...)
	}
	joined := func(a, b rune) bool { return inWord(a) && inWord(b) }
	first, _ := utf8.DecodeRuneInString(name)
	last, _ := utf8.DecodeLastRuneInString(name)
	for from := 0; ; {
		at := strings.Index(text[from:], name)
		if at < 0 {
			return false
		}
		start := from + at
		before, _ := utf8.DecodeLastRuneInString(text[:start])
		after, _ := utf8.DecodeRuneInString(text[start+len(name):])
		if !joined(before, first) && !joined(last, after) {
			return true
		}
		_, size := utf8.DecodeRuneInString(text[start:])
		from = start + size
	}
}

// checkRCANamesRemoved fails when a text or a key of a value has one of the names,
// in capitals or not.
func checkRCANamesRemoved(what string, value any, names rcaRemovedNames) error {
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
		if name := names.foundIn(text); name != "" {
			return fmt.Errorf("customers' identifiers are not removed: %s has %q in %q", what, name, text)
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
