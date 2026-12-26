package rca

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/jasonczech/apexload/pkg/rca/signatures"
)

// Kinds of change between a run and its baseline, the likeliest to explain a
// regression first.
const (
	ChangeScript = "script"
	// ChangeAppBuild is the build of the mobile app the devices ran, and
	// ChangeBuild the commit a CI job started the run for.
	ChangeAppBuild       = "app_build"
	ChangeBuild          = "build"
	ChangeRelease        = "release"
	ChangeEnvironment    = "environment"
	ChangeRuntimeSetting = "runtime_setting"
	ChangePacing         = "pacing"
	ChangeWorkload       = "workload"
	ChangeData           = "data"
	ChangeGenerators     = "generators"
)

var changeOrder = []string{ChangeScript, ChangeAppBuild, ChangeBuild, ChangeRelease, ChangeEnvironment, ChangeRuntimeSetting, ChangePacing, ChangeWorkload, ChangeData, ChangeGenerators}

// ChangeSubjectDevices is the subject of a workload change that says other devices
// ran a group.
const ChangeSubjectDevices = "devices"

// ChangeUnrecorded stands for what a run did not record.
const ChangeUnrecorded = "unrecorded"

// ChangeNone says a run had none of something, as opposed to not saying.
const ChangeNone = "none"

// ChangeScopeRun is the scope of what holds for the whole run.
const ChangeScopeRun = "run"

// EvidenceRunProvenance is evidence of how a run was set up: its manifest.
const EvidenceRunProvenance = "run_provenance"

const (
	// MaxRunChanges bounds the changes listed, and MaxChangesNamed those a
	// hypothesis names.
	MaxRunChanges   = 64
	MaxChangesNamed = 5
	// Scores of a change since the baseline, below those of anything measured
	// in the run.
	scoreOneChange  = 0.4
	scoreManyChange = 0.2
)

// LimitationChangesTruncated: more changed than is listed.
const LimitationChangesTruncated = "run_changes_truncated"

// RunChange is one difference in how a run and its baseline were set up. It
// never holds a runtime setting's value: only which setting it was.
type RunChange struct {
	Kind string `json:"kind"`
	// Scope is the load groups it is of, or "run".
	Scope string `json:"scope"`
	// Subject names what changed within its kind: a setting's path or a
	// dataset.
	Subject string `json:"subject,omitempty"`
	Before  string `json:"before,omitempty"`
	After   string `json:"after,omitempty"`
	// Uncertain says a difference was recorded that may be of no consequence,
	// or another change listed here seen twice; of an app build, that nothing
	// confirms what the devices ran.
	Uncertain bool `json:"uncertain,omitempty"`
	// Unlisted says, of an app build, that not all the apps of both runs may be listed,
	// so an app only one of them lists may have been in both.
	Unlisted bool `json:"unlisted,omitempty"`
	// Context says it cannot be behind a difference in what the group
	// measured, so it is listed and no hypothesis names it.
	Context  bool          `json:"context,omitempty"`
	Evidence []EvidenceRef `json:"evidence"`
	// Versions tells one change of the subject from the next where Before and After
	// are not said, by digests. Only the evidence's ID shows it.
	Versions string `json:"-"`
	// groups are the load groups it is of, none for the whole run.
	groups []string
}

// elsewhere reports whether a change is only of load groups that did not run what
// a symptom is of. ran are those that did, none when that is not known.
func (c RunChange) elsewhere(ran []string) bool {
	return len(ran) > 0 && len(c.groups) > 0 && !shareAny(c.groups, ran)
}

// unrecorded reports that one of the runs did not say, so it is not known
// whether anything changed.
func (c RunChange) unrecorded() bool {
	return c.Before == ChangeUnrecorded || c.After == ChangeUnrecorded
}

// name is what changed, for a sentence. Reports quote it, so it leaves a
// build's commit to Changes.
func (c RunChange) name() string {
	out := strings.ReplaceAll(c.Kind, "_", " ")
	if c.Subject != "" {
		out += " " + c.Subject
	}
	if c.Scope != ChangeScopeRun && c.Scope != "" {
		out += " of " + c.Scope
	}
	if c.Kind != ChangeBuild && c.Before != "" && c.After != "" {
		out += " (" + c.Before + " to " + c.After + ")"
	}
	return out
}

// OrderRunChanges lists each change once, the likeliest cause first and what
// was not recorded, or cannot be one, last. One difference found in several groups is one change.
func OrderRunChanges(changes []RunChange) []RunChange {
	type key struct {
		kind, subject, before, after string
		uncertain, unlisted, context bool
	}
	scopes, versions, first := map[key][]string{}, map[key][]string{}, []RunChange{}
	keyOf := func(c RunChange) key {
		return key{c.Kind, c.Subject, c.Before, c.After, c.Uncertain, c.Unlisted, c.Context}
	}
	for _, c := range changes {
		k := keyOf(c)
		if _, seen := scopes[k]; !seen {
			first = append(first, c)
		}
		scopes[k] = append(scopes[k], c.Scope)
		if c.Versions != "" {
			versions[k] = append(versions[k], c.Versions)
		}
	}
	for i := range first {
		c := &first[i]
		c.groups = uniqueSorted(scopes[keyOf(*c)])
		c.Scope = strings.Join(c.groups, ", ")
		if slices.Contains(c.groups, ChangeScopeRun) {
			c.Scope, c.groups = ChangeScopeRun, nil
		}
		locator := "manifest.json#provenance/" + c.Kind + "/" + c.Scope
		if c.Subject != "" {
			locator += "/" + c.Subject
		}
		told := append([]string{locator, c.Before, c.After}, uniqueSorted(versions[keyOf(*c)])...)
		c.Evidence = []EvidenceRef{{ID: stableID("evidence", told...), Kind: EvidenceRunProvenance, Locator: locator}}
	}
	weak := func(c RunChange) int {
		switch {
		case c.Context:
			return 3
		case c.unrecorded():
			return 2
		case c.Uncertain:
			return 1
		}
		return 0
	}
	slices.SortFunc(first, func(a, b RunChange) int {
		return cmp.Or(cmp.Compare(weak(a), weak(b)), cmp.Compare(slices.Index(changeOrder, a.Kind), slices.Index(changeOrder, b.Kind)),
			cmp.Compare(a.Scope, b.Scope), cmp.Compare(a.Subject, b.Subject), cmp.Compare(a.Before, b.Before), cmp.Compare(a.After, b.After))
	})
	return first
}

// listChanges keeps what changed since the baseline.
func (a *Assessment) listChanges(changes []RunChange) {
	a.allChanges = OrderRunChanges(changes)
	if total := len(a.allChanges); total > MaxRunChanges {
		a.Changes = a.allChanges[:MaxRunChanges]
		a.Limitations = append(a.Limitations, Limitation{Code: LimitationChangesTruncated, Detail: fmt.Sprintf("kept %d of %d changes since the baseline run", MaxRunChanges, total)})
	} else if total > 0 {
		a.Changes = a.allChanges
	}
}

// introduce names what changed since the baseline as the cause of the
// differences from it that nothing in the run explains. All of them get one
// hypothesis, for the same changes are behind them. ranIn are the load groups that
// ran each transaction and action, as AnalysisInput.LoadGroups.
func (a *Assessment) introduce(series []Series, ranIn map[string][]string) {
	changes := slices.DeleteFunc(slices.Clone(a.allChanges), func(c RunChange) bool { return c.Context })
	total := len(changes)
	if total == 0 {
		return
	}
	symptoms := a.unexplainedShifts(series)
	known := slices.IndexFunc(changes, RunChange.unrecorded)
	if known < 0 {
		known = total
	}
	if len(symptoms) == 0 || known == 0 {
		return
	}
	if len(a.Hypotheses) >= MaxHypotheses {
		a.Limitations = append(a.Limitations, Limitation{Code: LimitationHypothesesTruncated, Detail: fmt.Sprintf("what changed since the baseline run may be behind %d differences from it that nothing else explains, but is no hypothesis: the %d kept fill the list", len(symptoms), MaxHypotheses)})
		return
	}
	history := !slices.ContainsFunc(symptoms, func(s Anomaly) bool { return s.Baseline.Runs < RollingMinRuns })
	// Rows loaded into a data pool again are told from others only by their revision,
	// so of a run that also differs in something that is certain they hold nothing up.
	weighed := slices.DeleteFunc(slices.Clone(changes), func(c RunChange) bool { return c.Kind == ChangeData && c.Uncertain })
	alone := len(weighed) == 1 && !weighed[0].Uncertain
	// The change that earns the confidence is the one that must be of what slowed.
	counted := changes
	if alone {
		counted = weighed
	}
	sig, score, confidence := signatures.ChangeIntroduced, scoreManyChange, ConfidenceLow
	if alone {
		score = scoreOneChange
		if history {
			confidence = ConfidenceMedium
		}
	}
	named := changes[:min(known, MaxChangesNamed)]
	reasons := []string{}
	result := signatures.Result{Signature: sig.Name, Verdict: signatures.Supported, Score: score}
	var evidence []EvidenceRef
	for _, c := range named {
		text := c.name() + " changed since the baseline run"
		switch {
		case c.Uncertain && c.Kind == ChangeAppBuild:
			text += ", though nothing confirms that these are what the devices ran"
		case c.Uncertain:
			text += ", though it may be of no consequence"
		}
		reasons = append(reasons, text)
		evidence = append(evidence, c.Evidence...)
		result.States = append(result.States, signatures.State{Series: c.Evidence[0].Locator})
	}
	if more := known - len(named); more > 0 {
		reasons = append(reasons, fmt.Sprintf("so did %d more", more))
	}
	switch {
	case known > 1 && !alone:
		reasons = append(reasons, "several things changed, and any of them may be behind it")
	case total > known:
		reasons = append(reasons, fmt.Sprintf("%d more may have changed that a run did not record", total-known))
	}
	if history {
		reasons = append(reasons, "the run is outside how much earlier runs differ from each other")
	} else {
		reasons = append(reasons, "too few earlier runs compare to tell it from how much runs differ by themselves")
	}
	reasons = append(reasons, "nothing measured in the run explains it")

	merged, became := map[string]*Hypothesis{}, ""
	seriesOf := map[string]string{}
	const nothingChanged, onlyReloaded = "nothing", "nothing but data that was loaded again"
	// What ran only in load groups of which nothing changed, or only such data.
	var untouched []string
	reloaded := false
	for _, symptom := range symptoms {
		h := newHypothesis(sig, result, symptom.ID)
		seriesOf[symptom.ID] = symptom.Series
		h.Confidence, h.ConfidenceReasons, h.Supporting = confidence, slices.Clone(reasons), slices.Clone(evidence)
		of, name, _ := splitSeriesID(symptom.Series)
		if ran := ranIn[of+"/"+name]; !slices.ContainsFunc(counted, func(c RunChange) bool { return !c.elsewhere(ran) }) {
			// It may still have cost what the groups share.
			h.Confidence, h.Score = ConfidenceLow, scoreManyChange
			what := nothingChanged
			if slices.ContainsFunc(changes, func(c RunChange) bool { return !c.elsewhere(ran) }) {
				what, reloaded = onlyReloaded, true
			}
			h.ConfidenceReasons = append(h.ConfidenceReasons, what+" changed in the load groups that ran "+name+" ("+strings.Join(ran, ", ")+")")
			untouched = append(untouched, name)
		}
		h.capByValidity(&a.Validity, symptom)
		became = mergeHypothesis(merged, h, result)
	}
	var h *Hypothesis
	for _, h = range merged { // The same evidence made one of them.
		h.tidy()
		a.ConfidenceModel.judge(h)
		h.sayBreadth(seriesOf)
		if len(untouched) > 0 && h.Confidence != ConfidenceLow {
			// It is as sure as for the symptom that says most for it.
			what := nothingChanged
			if reloaded {
				what = onlyReloaded
			}
			h.Limitations = append(h.Limitations, "for "+nameSome(uniqueSorted(untouched))+" the confidence is low: "+what+" changed in the load groups that ran it")
		}
	}
	// After every one no less certain: a cause is put before the slow dependency it
	// is behind however certain it is.
	at := len(a.Hypotheses)
	for at > 0 && confidenceOrder(a.Hypotheses[at-1].Confidence) > confidenceOrder(h.Confidence) {
		at--
	}
	// Never between a cause and what follows from it.
	for at < len(a.Hypotheses) && a.Hypotheses[at].SecondaryTo != "" {
		at++
	}
	a.Hypotheses = slices.Insert(a.Hypotheses, at, *h)
	for i := range a.Hypotheses {
		a.Hypotheses[i].Rank = i + 1
	}
	a.Outcome = OutcomeSupported
	explained := map[string]bool{}
	for _, id := range h.Symptoms {
		explained[id] = true
	}
	for i := range a.Verdicts {
		v := &a.Verdicts[i]
		if !explained[v.Symptom] {
			continue
		}
		v.NotApplicable = slices.DeleteFunc(v.NotApplicable, func(name string) bool { return name == sig.Name })
		v.Signatures = slices.Insert(v.Signatures, 0, SignatureVerdict{Signature: sig.Name, Verdict: signatures.Supported, Reasons: slices.Clone(reasons[:len(named)]), Score: score, HypothesisID: became})
	}
}

// unexplainedShifts are the unexplained changes found against the baseline run.
// One that run already had, though those before it did not, came of nothing that
// changed since.
func (a *Assessment) unexplainedShifts(series []Series) []Anomaly {
	return slices.DeleteFunc(a.unexplainedChanges(series), func(x Anomaly) bool { return x.Scope != ScopeLoad || x.asBaseline })
}

// unexplainedChanges are the symptoms that no hypothesis explains, nor the same
// change of the series found otherwise.
func (a *Assessment) unexplainedChanges(series []Series) []Anomaly {
	byID := make(map[string]Series, len(series))
	for _, s := range series {
		byID[s.ID] = s
	}
	explained := map[string]bool{}
	for _, h := range a.Hypotheses {
		for _, id := range h.Symptoms {
			explained[id] = true
		}
	}
	type change struct{ series, direction string }
	explaining := map[change][]Anomaly{}
	for _, x := range a.Anomalies {
		if explained[x.ID] {
			explaining[change{x.Series, x.Direction}] = append(explaining[change{x.Series, x.Direction}], x)
		}
	}
	var out []Anomaly
	for _, x := range a.Anomalies {
		if explained[x.ID] || symptomKind(x, byID[x.Series]) == "" ||
			slices.ContainsFunc(explaining[change{x.Series, x.Direction}], func(o Anomaly) bool { return x.Onset.Before(o.End) && o.Onset.Before(x.End) }) {
			continue
		}
		out = append(out, x)
	}
	return out
}
