package api

import (
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"strings"

	"github.com/jasonczech/apexload/pkg/deeplink"
	"github.com/jasonczech/apexload/pkg/rca"
	"github.com/jasonczech/apexload/pkg/rca/signatures"
)

// The kinds of next step, in the order they are listed.
const (
	rcaStepCheck = "check"
	rcaStepLink  = "link"
	rcaStepFix   = "fix"
)

const (
	// maxRCANextSteps bounds the steps of one hypothesis, maxRCAPlaybookChecks
	// those of its playbook's checks among them.
	maxRCANextSteps      = 5
	maxRCAPlaybookChecks = 2
	// maxRCAStepNames bounds the places one step names.
	maxRCAStepNames = 2
)

// ReportNextStep is one thing to do about a hypothesis. Text says all of it; a
// link also has the URL it opens. Links depend on who asks and when, so they are
// made for a response and in no export.
type ReportNextStep struct {
	// Kind is check, link or fix.
	Kind         string `json:"kind"`
	Text         string `json:"text"`
	Provider     string `json:"provider,omitempty"`
	ConnectionID string `json:"connection_id,omitempty"`
	URL          string `json:"url,omitempty"`
}

// rcaDisproofTexts begin what is said of a hypothesis's falsification check,
// after its label "Disproof check".
var rcaDisproofTexts = map[string]string{
	signatures.FalsificationHolds:      "what would disprove it was not seen. ",
	signatures.FalsificationFails:      "met, as what would disprove it was seen. ",
	signatures.FalsificationNotChecked: "not checked: ",
}

// rcaDisproofReason is why a falsification check came out as it did, its kinds
// and series in words.
func rcaDisproofReason(f *rca.FalsificationResult, words rcaSeriesWords, say func(string) string) string {
	return words.say(f.Reason, func(text string) string {
		for _, kind := range f.Kinds {
			text = regexp.MustCompile(`\b`+regexp.QuoteMeta(kind)+`\b`).ReplaceAllLiteralString(text, guidanceKindLabel(kind))
		}
		return say(text)
	})
}

// rcaDisproofText says what became of a hypothesis's falsification check, "" for
// an analysis from before the engine made it.
func rcaDisproofText(f *rca.FalsificationResult, words rcaSeriesWords) string {
	if f == nil {
		return ""
	}
	say := rcaSentence
	if f.Status == signatures.FalsificationNotChecked {
		say = strings.TrimSpace
	}
	return rcaDisproofTexts[f.Status] + rcaFullStop(rcaDisproofReason(f, words, say))
}

// rcaPlan is what there is to do about a hypothesis, before links.
type rcaPlan struct {
	// disproved asks to settle the check that was met, before anything else.
	disproved string
	checks    []string
	// connect is what would connect the evidence or measure a competing cause.
	connect string
	fixes   []string
	owner   string
}

// rcaUnnamedRoles stand for what plays a role where the analysis does not name it.
var rcaUnnamedRoles = map[string]string{
	signatures.RoleEvidence:  "what was deployed",
	signatures.RoleDevice:    "the device this was seen on",
	signatures.RoleGenerator: "this run used",
	signatures.RoleResource:  "what ran out",
}

// rcaPlanOf makes a hypothesis's plan from its signature's playbook, naming what
// the hypothesis is about.
func rcaPlanOf(a *rca.Assessment, h rca.Hypothesis) rcaPlan {
	book := signatures.PlaybookOf(h.Signature)
	plan := rcaPlan{owner: book.Owner}
	for _, check := range book.Checks {
		text := capitalizeFirst(check.Text)
		names := rcaRoleNames(a, h, check.Role)
		if strings.Contains(check.Text, signatures.PlaybookNamed) {
			text = strings.ReplaceAll(text, signatures.PlaybookNamed, firstNonEmpty(names, rcaUnnamedRoles[check.Role]))
		} else if names != "" {
			on := "On "
			if check.Role == signatures.RoleTransaction {
				on = "For "
			}
			text = on + names + ", " + check.Text
		}
		plan.checks = append(plan.checks, rcaFullStop(text))
	}
	plan.checks = plan.checks[:min(len(plan.checks), maxRCAPlaybookChecks)]
	if count := len(h.MappingOpportunityIDs); count > 0 {
		plan.connect = rcaReviewMappingsText(count) + "."
	} else {
		plan.connect = rcaConnectHint(a, h)
	}
	if f := h.FalsificationResult; f != nil && f.Status == signatures.FalsificationFails {
		// What to do about a cause that was disproved is no advice.
		plan.disproved = "Settle why its disproof check was met before acting on it."
		return plan
	}
	for _, fix := range book.Fixes {
		plan.fixes = append(plan.fixes, "Likely fix: "+rcaFullStop(rcaLowerFirst(fix)))
	}
	return plan
}

func rcaReviewMappingsText(count int) string {
	return fmt.Sprintf("Review %s that would connect its evidence or raise its confidence", reportCountNoun(int64(count), "proposed dependency mapping", "proposed dependency mappings"))
}

// rcaConnectHint is what would measure a cause that competes with a hypothesis
// and that nothing measured, "" without one.
func rcaConnectHint(a *rca.Assessment, h rca.Hypothesis) string {
	competing := func(name, with string) bool {
		return slices.ContainsFunc(signatures.All(), func(s signatures.Signature) bool { return s.Name == name && slices.Contains(s.Competing, with) })
	}
	for _, g := range a.CoverageGuidance {
		if text := rcaSuggestionToFollow(g); text != "" && (competing(h.Signature, g.Signature) || competing(g.Signature, h.Signature)) {
			return "To judge " + rcaCauseNoun(g.Signature) + " too: " + rcaFullStop(rcaLowerFirst(text))
		}
	}
	return ""
}

// rcaSuggestionToFollow is the first way to measure what a cause lacked, "" when
// there is none: what iOS does not offer is no step to take.
func rcaSuggestionToFollow(g rca.CoverageGuidance) string {
	for _, s := range g.Suggestions {
		if !strings.HasPrefix(s.Text, runEvidenceNotOnIOS) {
			return s.Text
		}
	}
	return ""
}

// rcaDeviceChecks are what can be looked at when a device got slower and no cause is
// supported. step is the authored step it was seen in, "" when none changed.
func rcaDeviceChecks(a *rca.Assessment, step string) []string {
	checks := []string{"Compare the app's build and its last changes with those of the last run that was as fast as expected"}
	if step != "" {
		checks[0] = "Repeat the step " + step + " by hand on a device of the same kind, and see what the screen waits for"
		checks = append(checks, "Compare the app's build and its last changes with those of the last run that was as fast as expected")
	}
	if !slices.ContainsFunc(a.Anomalies, func(x rca.Anomaly) bool { return strings.HasPrefix(x.Series, "monitor/") }) &&
		!slices.ContainsFunc(a.Graph.Nodes, func(n rca.GraphNode) bool { return n.Kind == rca.NodeProviderEntity }) {
		checks = append(checks, "Connect the monitoring of the services the app calls, so that a slow one can be told from a slow app")
	}
	return checks
}

// rcaRoleNames names what plays a role in a hypothesis, "" when the analysis
// does not tell.
func rcaRoleNames(a *rca.Assessment, h rca.Hypothesis, role string) string {
	is := func(kinds ...string) func(rca.GraphNode) bool {
		return func(n rca.GraphNode) bool { return slices.Contains(kinds, n.Kind) }
	}
	from, plays := h.Nodes, func(n rca.GraphNode) bool { return n.Kind != rca.NodeMonitorSource }
	switch role {
	case signatures.RoleTransaction:
		from, plays = h.Path, is(rca.NodeTransaction, rca.NodeAction)
	case signatures.RoleDependency:
		from, plays = slices.Concat(h.Nodes, h.Path), is(rca.NodeDependency)
	case signatures.RoleDevice:
		plays = is(rca.NodeDevice)
	case signatures.RoleGenerator:
		plays = is(rca.NodeGenerator)
	}
	var names []string
	if role == signatures.RoleResource {
		for _, e := range a.StateEvidence {
			if slices.Contains(h.States, e.ID) {
				names = appendUniqueStrings(names, rcaSeriesTitle(e.Series))
			}
		}
		for _, x := range a.Anomalies {
			if slices.ContainsFunc(h.Chain, func(step rca.ChainStep) bool { return step.From == x.ID }) {
				names = appendUniqueStrings(names, rcaSeriesTitle(x.Series))
			}
		}
		from = nil
	}
	for _, id := range from {
		i := slices.IndexFunc(a.Graph.Nodes, func(n rca.GraphNode) bool { return n.ID == id })
		if i >= 0 && plays(a.Graph.Nodes[i]) && !slices.Contains(names, a.Graph.Nodes[i].Label) {
			names = append(names, a.Graph.Nodes[i].Label)
		}
	}
	if role == signatures.RoleTransaction {
		// The way in is enough.
		names = names[:min(len(names), 1)]
	}
	if more := len(names) - maxRCAStepNames; more > 0 {
		return strings.Join(names[:maxRCAStepNames], ", ") + fmt.Sprintf(" and %d more", more)
	}
	return strings.Join(names, " and ")
}

// steps are the plan's, the checks first, then links, then fixes: at most
// maxRCANextSteps, of which a fix always is one when there is any.
func (p rcaPlan) steps(links ...ReportNextStep) []ReportNextStep {
	var steps, fixes []ReportNextStep
	for _, text := range slices.Concat([]string{p.disproved}, p.checks, []string{p.connect}) {
		if text != "" {
			steps = append(steps, ReportNextStep{Kind: rcaStepCheck, Text: text})
		}
	}
	for _, text := range p.fixes {
		fixes = append(fixes, ReportNextStep{Kind: rcaStepFix, Text: text})
	}
	steps = steps[:min(len(steps), maxRCANextSteps)]
	room := maxRCANextSteps - len(steps) - min(len(fixes), 1)
	steps = append(steps, links[:max(0, min(len(links), room))]...)
	return append(steps, fixes[:min(len(fixes), maxRCANextSteps-len(steps))]...)
}

// attachRCANextStepLinks adds to an analysis's hypotheses the links that open
// what they are about in the run's monitoring products, for this response alone:
// a monitored entity where the connection has a template for one, and the
// hypothesis's window. Links are secondary, so an analysis is shown without them
// when the link settings cannot be read, and it says which connection's template
// gives none.
func (s *Server) attachRCANextStepLinks(testID string, out *RCAAnalysisResponse) {
	if out.Assessment == nil || out.View == nil || len(out.View.Hypotheses) == 0 {
		return
	}
	test, ok := s.archiveDomainService().GetTestSummary(testID)
	if !ok || test == nil {
		return
	}
	connections, err := s.runLinkConnections(test)
	if err != nil {
		slog.Warn("root-cause next-step links unavailable", "test_id", testID, "error", err)
		return
	}
	out.LinkProblems = runLinkProblems(connections)
	windows := compileRunLinkTargets(connections, func(c runLinkConnection) string { return c.target.windowTemplate(c.settings) })
	entities := compileRunLinkTargets(connections, func(c runLinkConnection) string { return c.settings.EntityTemplate })
	if len(windows)+len(entities) == 0 {
		return
	}
	of := map[string]int{}
	for _, c := range connections {
		of[c.provider]++
	}
	for i := range out.View.Hypotheses {
		view := &out.View.Hypotheses[i]
		at := slices.IndexFunc(out.Assessment.Hypotheses, func(h rca.Hypothesis) bool { return h.ID == view.ID })
		if at < 0 || view.windowStart == nil || view.WindowEnd == nil || view.WindowEnd.Before(*view.windowStart) {
			continue
		}
		h := out.Assessment.Hypotheses[at]
		// A cause may begin up to the lead margin before its symptom.
		values := deeplink.Values{From: view.windowStart.Add(-rca.DefaultParams.LeadMargin), To: view.WindowEnd.Add(exemplarLinkWindow)}
		if values.To.Sub(values.From) > maxRCAWindowLinkSpan {
			continue
		}
		var links []ReportNextStep
		add := func(t traceLinkTarget, values deeplink.Values, text string) {
			if link, err := t.template.Expand(values); err == nil {
				links = append(links, ReportNextStep{Kind: rcaStepLink, Text: text, Provider: t.provider, ConnectionID: t.connectionID, URL: link})
			}
		}
		for _, node := range out.Assessment.Graph.Nodes {
			// The evidence does not say which of a provider's connections an
			// entity is of.
			id, found := strings.CutPrefix(node.ID, rca.EntityNodeID(node.Provider, ""))
			if !found || node.Provider == "" || of[node.Provider] != 1 || !slices.Contains(h.Nodes, node.ID) {
				continue
			}
			for _, t := range entities {
				if t.provider == node.Provider {
					values.EntityID = id
					add(t, values, "Open "+node.Label+" in "+rcaProviderTitle(t.provider)+".")
				}
			}
		}
		values.EntityID = ""
		for _, t := range windows {
			add(t, values, "Open the time around this in "+rcaProviderTitle(t.provider)+".")
		}
		view.NextSteps = rcaPlanOf(out.Assessment, h).steps(links...)
	}
}
