package api

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"

	"github.com/jasonczech/apexload/pkg/rca"
	"github.com/jasonczech/apexload/pkg/storage"
)

// limitationAssessmentTrimmed: the stored assessment was cut to fit the
// stored payload limit.
const limitationAssessmentTrimmed = rca.LimitationAssessmentTrimmed

// rcaTrimHeadroom leaves room for the trimming limitation itself.
const rcaTrimHeadroom = 1 << 10

// rcaTrimKeptTargets are the breached targets without a change that are kept
// until nothing else is left to cut.
const rcaTrimKeptTargets = 5

// trimRCAAssessment cuts an assessment until fits reports true, the least
// load-bearing parts first: how long detection judged and what the changed causes measure, which only its evaluation reads, the runs refused as a baseline, coverage's source lists, coverage guidance, validity windows, spikes, how near their limits resources no hypothesis rests on and no load response names stayed, the changes since the baseline no hypothesis rests on, signature verdicts,
// what the load did to each series, capacity results,
// browser baseline results, what each change's added time was spent on, what approving each mapping would do, the graph's unused edges and then its weakest edges and uncited nodes,
// the symptoms no hypothesis explains, the smallest step contributions, the kinds of failure that rose least, anomalies no hypothesis cites that breached no target, the breached targets beyond the first few, the other uncited anomalies, the lowest-ranked hypotheses,
// whose anomalies and levels go with them, and last what breached targets are left without a change. A kept hypothesis's anomalies and nodes are
// never cut. It reports whether it cut anything.
func trimRCAAssessment(a *rca.Assessment, fits func() bool) bool {
	cut := false
	halveTo := func(least, n int, apply func(int)) {
		for !fits() && n > least {
			n = max(n/2, least)
			apply(n)
			cut = true
		}
	}
	halve := func(n int, apply func(int)) { halveTo(0, n, apply) }
	// First, so that an assessment that says how long it judged lists every
	// change it found. The anomalies are copied, as a bundle shares the stored
	// ones.
	if a.Detection.JudgedSeriesSeconds != nil && !fits() {
		a.Detection.JudgedSeriesSeconds, cut = nil, true
	}
	if !fits() && slices.ContainsFunc(a.Anomalies, func(x rca.Anomaly) bool { return len(x.Nodes) > 0 }) {
		a.Anomalies, cut = slices.Clone(a.Anomalies), true
		for i := range a.Anomalies {
			a.Anomalies[i].Nodes = nil
		}
	}
	// Never the selected run, nor those of the rolling baseline. The section
	// is copied first: the payload keeps the receipt its digest is of.
	if selection := a.BaselineSelection; selection != nil && len(selection.Rejected) > 0 && !fits() {
		trimmed := *selection
		a.BaselineSelection = &trimmed
		halve(len(trimmed.Rejected), func(n int) { trimmed.Rejected = trimmed.Rejected[:n] })
	}
	for index := range a.Coverage {
		halve(len(a.Coverage[index].Sources), func(n int) { a.Coverage[index].Sources = a.Coverage[index].Sources[:n] })
	}
	// What to connect for a later run explains nothing of this one.
	halve(len(a.CoverageGuidance), func(n int) { a.CoverageGuidance = a.CoverageGuidance[:n] })
	// Verdicts restate judgements, so they go before evidence. They are
	// kept largest symptom first.
	halve(len(a.Verdicts), func(n int) { a.Verdicts = a.Verdicts[:n] })
	halve(len(a.Validity.Windows), func(n int) { a.Validity.Windows = a.Validity.Windows[:n] })
	if len(a.Detection.Spikes) > 0 && !fits() {
		// Largest first, detail last, then back in time order.
		ranked := slices.Clone(a.Detection.Spikes)
		slices.SortStableFunc(ranked, func(x, y rca.Spike) int {
			return cmp.Or(cmp.Compare(rcaRoleRank(x.Role), rcaRoleRank(y.Role)), cmp.Compare(math.Abs(y.Z), math.Abs(x.Z)))
		})
		halve(len(ranked), func(n int) {
			kept := slices.Clone(ranked[:n])
			slices.SortStableFunc(kept, func(x, y rca.Spike) int { return cmp.Or(x.At.Compare(y.At), cmp.Compare(x.Series, y.Series)) })
			a.Detection.Spikes = kept
		})
	}
	// Levels are stored nearest their limit first.
	namedStates := citedStates(a)
	cited, others := splitCited(a.StateEvidence, namedStates, func(e rca.StateEvidence) string { return e.ID })
	halve(len(others), func(n int) { a.StateEvidence = append(slices.Clone(cited), others[:n]...) })
	// Changes are stored the likeliest cause first.
	named := citedEvidence(a)
	citedChanges, otherChanges := splitCited(a.Changes, named, func(c rca.RunChange) string {
		for _, ref := range c.Evidence {
			return ref.ID
		}
		return ""
	})
	halve(len(otherChanges), func(n int) { a.Changes = append(slices.Clone(citedChanges), otherChanges[:n]...) })
	halve(max(len(a.Capacity), len(a.LittlesLaw), len(a.LoadResponse)), func(n int) {
		a.Capacity, a.LittlesLaw = a.Capacity[:min(n, len(a.Capacity))], a.LittlesLaw[:min(n, len(a.LittlesLaw))]
		a.LoadResponse = a.LoadResponse[:min(n, len(a.LoadResponse))]
		// The levels only the responses cut named go with them.
		still := citedStates(a)
		a.StateEvidence = slices.DeleteFunc(slices.Clone(a.StateEvidence), func(e rca.StateEvidence) bool { return namedStates[e.ID] && !still[e.ID] })
	})
	// Browser baseline results are advisory and never cited, so they go
	// before the graph, anomalies and hypotheses (anomalies first are kept).
	// The section is copied first: a bundle shares the stored assessment's.
	if baseline := a.BrowserBaseline; baseline != nil && len(baseline.Results) > 0 && !fits() {
		trimmed := *baseline
		trimmed.Results, trimmed.Limitations = slices.Clone(baseline.Results), slices.Clone(baseline.Limitations)
		a.BrowserBaseline = &trimmed
		before := len(trimmed.Results)
		halve(before, func(n int) { trimmed.Results = trimmed.Results[:n] })
		trimmed.Status = rca.DetectionPartial
		trimmed.Limitations = append(trimmed.Limitations, rca.Limitation{Code: rca.BrowserBaselineResultsTruncated, Detail: fmt.Sprintf("kept %d of %d browser baseline results to fit the assessment's size limit", len(trimmed.Results), before)})
	}
	// Attributions keep their phases longest; the components they lose go to
	// their remainder. Then the smallest changes go.
	components := 0
	for _, x := range a.Attributions {
		components = max(components, len(x.Components))
	}
	halve(components, func(n int) { a.Attributions = rca.KeepAttributionComponents(a.Attributions, n) })
	if len(a.Attributions) > 0 && !fits() {
		ranked := slices.Clone(a.Attributions)
		slices.SortStableFunc(ranked, func(x, y rca.Attribution) int { return cmp.Compare(y.ChangeMs, x.ChangeMs) })
		halve(len(ranked), func(n int) { a.Attributions = ranked[:n] })
	}
	trimMappingOpportunities(a, halve)
	if !fits() && len(a.Graph.Edges) > 0 {
		used := a.Graph.Edges[:0:0]
		for _, e := range a.Graph.Edges {
			if e.Used {
				used = append(used, e)
			}
		}
		a.Graph.Edges, cut = used, true
		// Edges are stored strongest first.
		halve(len(a.Graph.Edges), func(n int) { a.Graph.Edges = a.Graph.Edges[:n] })
	}
	if !fits() && len(a.Graph.Nodes) > 0 {
		cited, other := splitCited(a.Graph.Nodes, citedNodes(a), func(n rca.GraphNode) string { return n.ID })
		halve(len(other), func(n int) { a.Graph.Nodes = append(slices.Clone(cited), other[:n]...) })
	}
	// Unexplained symptoms are listed the most telling first, and only name
	// what is listed elsewhere.
	halve(len(a.UnexplainedSymptoms), func(n int) { a.UnexplainedSymptoms = a.UnexplainedSymptoms[:n] })
	// Step contributions go smallest first, into their anomaly's remainder;
	// the anomalies are copied, as a bundle shares the stored ones.
	contributions := 0
	for _, anomaly := range a.Anomalies {
		contributions += len(anomaly.Contributions)
	}
	halve(contributions, func(n int) { a.Anomalies = rca.KeepContributions(a.Anomalies, n) })
	classes := 0
	for _, anomaly := range a.Anomalies {
		classes = max(classes, len(anomaly.Errors))
	}
	halve(classes, func(n int) { a.Anomalies = rca.KeepErrorClasses(a.Anomalies, n) })
	trimUncitedAnomalies(a, fits, true, &cut)
	// Targets go last to first, warnings before failures. They are small, and
	// what the run failed is not left unsaid to keep anything else.
	// What a hypothesis explains stays while it does.
	explained := citedAnomalies(a)
	breached := a.StateSymptoms
	halveTo(rcaTrimKeptTargets, len(breached), func(n int) {
		a.StateSymptoms = slices.Clone(breached[:n])
		for _, s := range breached[n:] {
			if explained[s.Target.ID] {
				a.StateSymptoms = append(a.StateSymptoms, s)
			}
		}
	})
	listed := 0
	for _, anomaly := range a.Anomalies {
		listed = max(listed, len(anomaly.Targets))
	}
	halveTo(1, listed, func(n int) { a.Anomalies = rca.KeepTargets(a.Anomalies, n) })
	trimUncitedAnomalies(a, fits, false, &cut)
	// Hypotheses are stored best first; each cut frees the anomalies only
	// the dropped ones cited.
	for !fits() && len(a.Hypotheses) > 0 {
		a.KeepHypotheses(len(a.Hypotheses) / 2)
		cut = true
		a.StateEvidence, _ = splitCited(a.StateEvidence, citedStates(a), func(e rca.StateEvidence) string { return e.ID })
		trimUncitedAnomalies(a, fits, false, &cut)
	}
	halve(len(a.StateSymptoms), func(n int) { a.StateSymptoms = a.StateSymptoms[:n] })
	if cut {
		listed := map[string]bool{}
		for _, x := range a.Anomalies {
			listed[x.ID] = true
		}
		for _, s := range a.StateSymptoms {
			listed[s.Target.ID] = true
		}
		a.UnexplainedSymptoms = slices.DeleteFunc(slices.Clone(a.UnexplainedSymptoms), func(id string) bool { return !listed[id] })
	}
	return cut
}

// trimMappingOpportunities drops the mapping opportunities that would help
// least, and what names them. The hypotheses are copied, as a bundle shares
// the stored ones.
func trimMappingOpportunities(a *rca.Assessment, halve func(int, func(int))) {
	before := len(a.MappingOpportunities)
	halve(before, func(n int) { a.MappingOpportunities = a.MappingOpportunities[:n] })
	if len(a.MappingOpportunities) == before {
		return
	}
	kept := make(map[string]bool, len(a.MappingOpportunities))
	for _, o := range a.MappingOpportunities {
		kept[o.ID] = true
	}
	a.Hypotheses = slices.Clone(a.Hypotheses)
	for i := range a.Hypotheses {
		a.Hypotheses[i].MappingOpportunityIDs = slices.DeleteFunc(slices.Clone(a.Hypotheses[i].MappingOpportunityIDs), func(id string) bool { return !kept[id] })
	}
}

// trimRCADetails cuts the SLA details, which come from the manifest
// unbounded; it is the last resort.
func trimRCADetails(a *rca.Assessment, fits func() bool) bool {
	cut := false
	for !fits() && len(a.Acceptance.Details) > 0 {
		a.Acceptance.Details, cut = a.Acceptance.Details[:len(a.Acceptance.Details)/2], true
	}
	return cut
}

// rcaRoleRank orders what an anomaly or spike is about by what depends on it:
// symptoms, then causes, then the detail and context no conclusion rests on.
func rcaRoleRank(role string) int {
	switch role {
	case rca.RoleSymptom:
		return 0
	case rca.RoleDetail, rca.RoleContext:
		return 2
	}
	return 1
}

// trimUncitedAnomalies drops anomalies no hypothesis cites, those chance
// explains first, then bursts that keep coming back, then detail, symptoms last, the weakest of each first, keeping the rest in onset order.
// keepBreaches spares those that breached a target.
func trimUncitedAnomalies(a *rca.Assessment, fits func() bool, keepBreaches bool, cut *bool) {
	if fits() {
		return
	}
	spared := citedAnomalies(a)
	for _, x := range a.Anomalies {
		spared[x.ID] = spared[x.ID] || keepBreaches && len(x.Targets) > 0
	}
	cited, other := splitCited(a.Anomalies, spared, func(x rca.Anomaly) string { return x.ID })
	rank := func(x rca.Anomaly) int {
		if x.FDRRejected {
			return 4
		}
		if x.Recurring {
			return 3 // after every role: however large, it is no news
		}
		return rcaRoleRank(x.Role)
	}
	slices.SortStableFunc(other, func(x, y rca.Anomaly) int {
		return cmp.Or(cmp.Compare(rank(x), rank(y)), cmp.Compare(math.Abs(y.PeakZ), math.Abs(x.PeakZ)))
	})
	for !fits() && len(other) > 0 {
		other = other[:len(other)/2]
		kept := append(slices.Clone(cited), other...)
		slices.SortStableFunc(kept, func(x, y rca.Anomaly) int {
			if c := x.Onset.Compare(y.Onset); c != 0 {
				return c
			}
			return cmp.Compare(x.ID, y.ID)
		})
		a.Anomalies, *cut = kept, true
	}
}

// citedEvidence is what hypotheses rest on, by the evidence's ID.
func citedEvidence(a *rca.Assessment) map[string]bool {
	cited := map[string]bool{}
	for _, h := range a.Hypotheses {
		for _, e := range h.Supporting {
			cited[e.ID] = true
		}
	}
	return cited
}

func citedAnomalies(a *rca.Assessment) map[string]bool {
	cited, evidence := map[string]bool{}, map[string]bool{}
	for _, h := range a.Hypotheses {
		for _, step := range h.Chain {
			cited[step.From], cited[step.To] = true, true
		}
		for _, s := range h.Symptoms {
			cited[s] = true
		}
		for _, e := range slices.Concat(h.Supporting, h.Contradicting) {
			evidence[e.ID] = true
		}
	}
	// Evidence for or against a hypothesis need not be a step of its chain.
	for _, x := range a.Anomalies {
		cited[x.ID] = cited[x.ID] || slices.ContainsFunc(x.Evidence, func(e rca.EvidenceRef) bool { return evidence[e.ID] })
	}
	return cited
}

// citedStates are the levels a hypothesis rests on or a load response names.
func citedStates(a *rca.Assessment) map[string]bool {
	cited := map[string]bool{}
	for _, h := range a.Hypotheses {
		for _, id := range h.States {
			cited[id] = true
		}
	}
	for _, r := range a.LoadResponse {
		cited[r.State] = true
	}
	delete(cited, "")
	return cited
}

func citedNodes(a *rca.Assessment) map[string]bool {
	cited := map[string]bool{}
	for _, h := range a.Hypotheses {
		for _, n := range slices.Concat(h.Nodes, h.Path) {
			cited[n] = true
		}
	}
	return cited
}

// splitCited separates the items whose key is cited from the rest, keeping
// order.
func splitCited[T any](items []T, cited map[string]bool, key func(T) string) ([]T, []T) {
	var in, out []T
	for _, item := range items {
		if cited[key(item)] {
			in = append(in, item)
		} else {
			out = append(out, item)
		}
	}
	return in, out
}

// boundStoredRCAPayload encodes an analysis payload within the stored limit,
// trimming its assessment rather than failing it.
func boundStoredRCAPayload(payload *rcaAnalysisPayload) ([]byte, error) {
	body, err := json.Marshal(payload)
	if err != nil || len(body) <= storage.MaxRCAPayloadBytes || payload.Assessment == nil {
		return body, err
	}
	fits := func() bool {
		b, err := json.Marshal(payload)
		return err == nil && len(b) <= storage.MaxRCAPayloadBytes-rcaTrimHeadroom
	}
	offered := len(body)
	// Nothing rests on what the devices logged and showed.
	cutDevice := payload.rcaDeviceEvidence.trim(fits)
	// A chart can still be drawn from the excerpts, more coarsely.
	cutCharts := halveRCACharts(&payload.Charts, fits)
	// Excerpts no hypothesis cites go first; the excerpts of anomalies the
	// cut assessment drops go with them, and the rest go before the SLA
	// details.
	cutExcerpts := dropUncitedRCAExcerpts(payload.Assessment, &payload.Excerpts, fits)
	cutAssessment := trimRCAAssessment(payload.Assessment, fits)
	payload.Excerpts = citedExcerpts(payload.Assessment, payload.Excerpts)
	cutExcerpts = halveRCAExcerpts(&payload.Excerpts, fits) || cutExcerpts
	cutDetails := trimRCADetails(payload.Assessment, fits)
	if cutDevice || cutCharts || cutExcerpts || cutAssessment || cutDetails {
		payload.Assessment.Limitations = append(payload.Assessment.Limitations, rca.Limitation{Code: limitationAssessmentTrimmed,
			Detail: fmt.Sprintf("the assessment, its charts and its evidence excerpts were %d bytes and were cut to the stored limit of %d; the least load-bearing parts went first", offered, storage.MaxRCAPayloadBytes)})
	}
	if body, err = json.Marshal(payload); err == nil && len(body) > storage.MaxRCAPayloadBytes {
		err = errors.New("assessment exceeds the stored size limit")
	}
	return body, err
}
