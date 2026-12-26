package rca

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
)

// MaxMappingOpportunities bounds the mappings one analysis judges: each costs
// judging every hypothesis again.
const MaxMappingOpportunities = 50

// LimitationMappingOpportunitiesTruncated: more mappings await a decision than
// were judged.
const LimitationMappingOpportunitiesTruncated = "mapping_opportunities_truncated"

// MappingOpportunity is a mapping awaiting a decision and what approving it,
// and nothing else, would do to this run's hypotheses. Its ID depends only on
// the dependency and the target, so it is the same in every run.
type MappingOpportunity struct {
	ID         string `json:"id"`
	Dependency string `json:"dependency"`
	// Target is the graph node the dependency may be. A decision names it by
	// Provider and EntityID, or by NodeID.
	Target    string `json:"target"`
	Label     string `json:"label"`
	Type      string `json:"type,omitempty"`
	Provider  string `json:"provider,omitempty"`
	EntityID  string `json:"entity_id,omitempty"`
	NodeID    string `json:"node_id,omitempty"`
	Ambiguous bool   `json:"ambiguous,omitempty"`
	// Gain is the most levels of confidence any hypothesis would gain: from
	// none to low, medium and high.
	Gain int `json:"gain"`
	// Impact lists the hypotheses approval would change, best first; those of
	// every other hypothesis stay as they are.
	Impact []MappingImpact `json:"impact,omitempty"`
}

// MappingImpact is one hypothesis's confidence before and after an approval.
// Before is empty when only the approval supports it, After when it no longer
// would be.
type MappingImpact struct {
	Hypothesis string `json:"hypothesis_id"`
	Signature  string `json:"signature"`
	Before     string `json:"before,omitempty"`
	After      string `json:"after,omitempty"`
	// Connects says the graph would lead from the symptom to its evidence,
	// where nothing does now.
	Connects bool `json:"connects,omitempty"`
}

// gain is how many levels of confidence an approval adds, negative for a loss.
func (i MappingImpact) gain() int { return confidenceLevel(i.After) - confidenceLevel(i.Before) }

func confidenceLevel(confidence string) int {
	if confidence == "" {
		return 0
	}
	return 3 - confidenceOrder(confidence)
}

// mappingOffer is an inferred maps_to edge and what its ends are.
type mappingOffer struct {
	edge       GraphEdge
	dependency string
	target     GraphNode
}

func (o mappingOffer) opportunity() MappingOpportunity {
	out := MappingOpportunity{ID: stableID("mapping", o.dependency, o.target.ID), Dependency: o.dependency, Target: o.target.ID, Label: o.target.Label, Type: o.target.Type, Ambiguous: o.edge.Ambiguous}
	if id, ok := strings.CutPrefix(o.target.ID, entityNodePrefix+o.target.Provider+":"); ok {
		out.Provider, out.EntityID = o.target.Provider, id
	} else {
		out.NodeID = o.target.ID
	}
	return out
}

// approving is the graph with one offered mapping used.
func (g Graph) approving(o mappingOffer) Graph {
	walk := *g.walk
	edge := o.edge
	edge.Used, edge.Ambiguous, edge.Confidence = true, false, ConfidenceExplicit
	walk.edges = append(slices.Clone(walk.edges), edge)
	sortEdges(walk.edges)
	g.walk = &walk
	return g
}

// mappingImpact judges the hypotheses again with each offered mapping approved
// by itself, says what that changes, and names on each hypothesis the mappings
// that would help it. One that leads to nothing judged changes nothing and is
// listed without being judged.
func mappingImpact(a *Assessment, input AnalysisInput, params Params, changes map[string]*stepChange, states runStates, budgeter *Budgeter) ([]MappingOpportunity, []Limitation) {
	if a.Graph.walk == nil || len(a.Graph.walk.offers) == 0 {
		return nil, nil
	}
	walker := newGraphWalker(a.Graph)
	// What each offer leads to: 0 a change or
	// something at its limit, 1 something judged that did not
	// change, 2 neither.
	changed := map[string]bool{}
	for _, anomaly := range a.Anomalies {
		changed[anomaly.Series] = true
	}
	measured := map[string]int{}
	for _, s := range input.Detection.Series {
		held := states.series[s.ID].levels
		if s.role() != RoleCause || len(held) == 0 && !a.Detection.Judged.Judged(ScopeTime, s.ID) && !a.Detection.Judged.Judged(ScopeLoad, s.ID) && !a.Detection.Judged.Judged(ScopeLevel, s.ID) {
			continue
		}
		rank := 1
		if changed[s.ID] || slices.ContainsFunc(held, func(e StateEvidence) bool { return e.State == StateSaturated }) {
			rank = 0
		}
		for _, n := range seriesNodes(s) {
			n = a.Graph.Resolve(n)
			if known, has := measured[n]; !has || rank < known {
				measured[n] = rank
			}
		}
	}
	type ranked struct {
		mappingOffer
		leads int
	}
	offers := make([]ranked, 0, len(a.Graph.walk.offers))
	for _, o := range a.Graph.walk.offers {
		leads := 2
		for id := range walker.reach([]string{o.target.ID}) {
			if rank, has := measured[id]; has {
				leads = min(leads, rank)
			}
		}
		offers = append(offers, ranked{o, leads})
	}
	slices.SortStableFunc(offers, func(x, y ranked) int { return cmp.Compare(x.leads, y.leads) })
	var limitations []Limitation
	if len(offers) > MaxMappingOpportunities {
		limitations = append(limitations, Limitation{Code: LimitationMappingOpportunitiesTruncated, Detail: fmt.Sprintf("%d mappings await a decision; the %d that lead to the most evidence were judged", len(offers), MaxMappingOpportunities)})
		offers = offers[:MaxMappingOpportunities]
	}
	before := make(map[string]Hypothesis, len(a.Hypotheses))
	for _, h := range a.Hypotheses {
		before[h.ID] = h
	}
	out := make([]MappingOpportunity, 0, len(offers))
	helps := map[string][]string{}
	for i, o := range offers {
		opportunity := o.opportunity()
		if o.leads < 2 {
			if budgeter.Exhausted() {
				limitations = append(limitations, Limitation{Code: LimitationStageSkipped, Detail: fmt.Sprintf("mapping impact: the analysis budget ran out after %d of %d mappings", i, len(offers))})
				break
			}
			after, _, _, _ := hypothesize(a.Anomalies, input.Detection.Series, a.Detection.Judged, a.Graph.approving(o.mappingOffer), a.Detection.Levels, params, input.Phases, changes, &a.Validity, states)
			opportunity.Impact = compareHypotheses(before, a.Hypotheses, after)
			for _, impact := range opportunity.Impact {
				opportunity.Gain = max(opportunity.Gain, impact.gain())
				if impact.Before != "" && (impact.gain() > 0 || impact.Connects) {
					helps[impact.Hypothesis] = append(helps[impact.Hypothesis], opportunity.ID)
				}
			}
		}
		out = append(out, opportunity)
	}
	slices.SortStableFunc(out, func(x, y MappingOpportunity) int {
		return cmp.Or(cmp.Compare(y.Gain, x.Gain), cmp.Compare(len(y.Impact), len(x.Impact)), cmp.Compare(x.Dependency, y.Dependency), cmp.Compare(x.Target, y.Target))
	})
	for i := range a.Hypotheses {
		if ids := helps[a.Hypotheses[i].ID]; len(ids) > 0 {
			a.Hypotheses[i].MappingOpportunityIDs = uniqueSorted(ids)
		}
	}
	return out, limitations
}

// compareHypotheses lists the hypotheses whose confidence, or connection to
// their symptom, differs. A hypothesis's ID follows its evidence, so one that
// gained or lost some under an approval is matched by its signature, a symptom
// and evidence it kept, and listed under the ID it has now. A list cut at
// MaxHypotheses does not say that one is new or gone.
func compareHypotheses(before map[string]Hypothesis, listed, after []Hypothesis) []MappingImpact {
	cut := len(listed) >= MaxHypotheses || len(after) >= MaxHypotheses
	var out []MappingImpact
	kept := make(map[string]bool, len(after))
	for _, h := range after {
		if _, had := before[h.ID]; had {
			kept[h.ID] = true
		}
	}
	at := map[string]int{}
	for _, h := range after {
		was, had := before[h.ID]
		if !had {
			if was, had = grownFrom(h, listed, kept); had {
				kept[was.ID] = true
			}
		}
		if !had && cut {
			continue
		}
		impact := MappingImpact{Hypothesis: cmp.Or(was.ID, h.ID), Signature: h.Signature, Before: was.Confidence, After: h.Confidence, Connects: len(was.Path) == 0 && len(h.Path) > 0}
		if impact.gain() == 0 && !impact.Connects {
			continue
		}
		// One hypothesis may become several, for its symptoms apart: the best
		// is what approval gives it.
		if i, listed := at[impact.Hypothesis]; !listed {
			at[impact.Hypothesis] = len(out)
			out = append(out, impact)
		} else if impact.gain() > out[i].gain() {
			out[i] = impact
		}
	}
	for _, h := range listed {
		if !kept[h.ID] && !cut {
			out = append(out, MappingImpact{Hypothesis: h.ID, Signature: h.Signature, Before: h.Confidence})
		}
	}
	slices.SortStableFunc(out, func(x, y MappingImpact) int {
		return cmp.Or(cmp.Compare(y.gain(), x.gain()), cmp.Compare(confidenceLevel(y.After), confidenceLevel(x.After)), cmp.Compare(x.Hypothesis, y.Hypothesis))
	})
	return out
}

// grownFrom is the listed hypothesis a new one is, on other evidence: of its
// signature, for a symptom and with evidence they share; one that is otherwise
// gone first, then the one that shares the most.
func grownFrom(h Hypothesis, listed []Hypothesis, kept map[string]bool) (Hypothesis, bool) {
	var best Hypothesis
	most, found := 0, false
	for _, was := range listed {
		if was.Signature != h.Signature || !slices.ContainsFunc(was.Symptoms, func(id string) bool { return slices.Contains(h.Symptoms, id) }) {
			continue
		}
		shared := 0
		for _, e := range was.Supporting {
			if slices.ContainsFunc(h.Supporting, func(other EvidenceRef) bool { return other.ID == e.ID && other.Locator == e.Locator }) {
				shared++
			}
		}
		if shared == 0 || found && (kept[was.ID] && !kept[best.ID] || kept[was.ID] == kept[best.ID] && shared <= most) {
			continue
		}
		best, most, found = was, shared, true
	}
	return best, found
}
