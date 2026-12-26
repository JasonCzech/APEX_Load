package api

import (
	"cmp"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/jasonczech/apexload/pkg/rca"
	"github.com/jasonczech/apexload/pkg/storage"
)

const (
	// rcaMappingCandidateRuns bounds the runs whose newest completed analysis
	// the candidates come from.
	rcaMappingCandidateRuns = 50
	// maxRCAMappingCandidates bounds the candidates listed, best first.
	maxRCAMappingCandidates = 200
	// maxRCAMappingCandidateRuns bounds the runs one candidate names, those it
	// would help most first.
	maxRCAMappingCandidateRuns = 10
	// rcaMappingOffersCacheLimit bounds the analyses whose offers are kept.
	rcaMappingOffersCacheLimit = 500
)

// RCAMappingCandidate is a mapping recent analyses offered that nobody has
// decided: the dependency, what it may be, and what approving it would do in
// each run that saw it.
type RCAMappingCandidate struct {
	ID string `json:"id"`
	// OtherIDs are what other runs' reports call it, where they wrote the
	// dependency otherwise.
	OtherIDs   []string `json:"other_ids,omitempty"`
	Dependency string   `json:"dependency"`
	Target     string   `json:"target"`
	Label      string   `json:"label"`
	Type       string   `json:"type,omitempty"`
	Provider   string   `json:"provider,omitempty"`
	EntityID   string   `json:"entity_id,omitempty"`
	NodeID     string   `json:"node_id,omitempty"`
	// Ambiguous says a run offered more than one target for the dependency.
	Ambiguous bool `json:"ambiguous"`
	// Gain is the most levels of confidence approval would add to a hypothesis
	// in any run.
	Gain int `json:"gain"`
	// RunCount counts the runs that saw it; Runs names the first of them.
	RunCount int                      `json:"run_count"`
	Runs     []RCAMappingCandidateRun `json:"runs"`
}

// RCAMappingCandidateRun is one run's analysis and what the approval would
// change in it. Its request fields are what analyzing the run again needs to
// ask the same question.
type RCAMappingCandidateRun struct {
	TestID          string              `json:"test_id"`
	TestName        string              `json:"test_name,omitempty"`
	AnalysisID      string              `json:"analysis_id"`
	CompletedAt     *time.Time          `json:"completed_at,omitempty"`
	BaselineTestID  string              `json:"baseline_test_id,omitempty"`
	BrowserSymptoms bool                `json:"browser_symptoms,omitempty"`
	Enrich          bool                `json:"enrich,omitempty"`
	Gain            int                 `json:"gain"`
	Impact          []rca.MappingImpact `json:"impact,omitempty"`
	// Dependencies are, for an outdated run, those of its dependencies the
	// decisions about which are not those it was analyzed with.
	Dependencies []string `json:"dependencies,omitempty"`
}

// RCAMappingCandidatesResponse lists the mappings awaiting a decision, those
// that would raise confidence most first.
type RCAMappingCandidatesResponse struct {
	Candidates []RCAMappingCandidate `json:"candidates"`
	// Outdated are the recent runs whose analysis was made with other decisions
	// about their dependencies than there are now, so that analyzing them again
	// may change it.
	Outdated []RCAMappingCandidateRun `json:"outdated,omitempty"`
	// AnalysesRead counts the analyses the candidates come from, and
	// AnalysesUnjudged those with undecided mappings that do not say what they
	// would do: made before this was judged, or cut short.
	AnalysesRead     int `json:"analyses_read"`
	AnalysesUnjudged int `json:"analyses_unjudged,omitempty"`
	// Truncated says more candidates exist than are listed.
	Truncated bool `json:"truncated,omitempty"`
}

// rcaMappingOffers is what the candidates take from a completed analysis. A
// completed analysis never changes, so it is kept by analysis ID.
type rcaMappingOffers struct {
	Request           rcaAnalysisRequest            `json:"request"`
	Inputs            rca.InputDigests              `json:"inputs"`
	BrowserSelection  *rca.BrowserBaselineSelection `json:"browser_selection"`
	BaselineSelection *rca.RunBaselineSelection     `json:"baseline_selection"`
	BaselineNamed     bool                          `json:"baseline_named"`
	Assessment        struct {
		Limitations []rca.Limitation `json:"limitations"`
		Graph       struct {
			Aliases map[string]string `json:"aliases"`
			Nodes   []struct {
				Kind  string `json:"kind"`
				Label string `json:"label"`
			} `json:"nodes"`
		} `json:"graph"`
		MappingOpportunities []rca.MappingOpportunity `json:"mapping_opportunities"`
	} `json:"assessment"`
	dependencies map[string]bool
	// ids are the offers' IDs by rcaMappingPair, more than one where the analysis
	// wrote a dependency in several ways.
	ids map[string][]string
	// read are the decisions the analysis was made with. unread says they are not
	// known, as of an imported analysis, whose evidence stays where it was made.
	read   []rca.GraphMapping
	unread bool
}

var (
	rcaMappingOffersMu    sync.Mutex
	rcaMappingOffersCache = map[string]*rcaMappingOffers{}
)

func rcaAnalysisMappingOffers(store storage.RCAStore, analysis *storage.RCAAnalysis) (*rcaMappingOffers, error) {
	rcaMappingOffersMu.Lock()
	cached := rcaMappingOffersCache[analysis.ID]
	rcaMappingOffersMu.Unlock()
	if cached != nil {
		return cached, nil
	}
	full, err := store.GetRCAAnalysis(analysis.ProjectID, analysis.TestID, analysis.ID)
	if err != nil {
		return nil, err
	}
	offers := &rcaMappingOffers{}
	if err := json.Unmarshal(full.Payload, offers); err != nil {
		return nil, err
	}
	if !rcaBaselineAsked(offers.BrowserSelection, offers.BaselineSelection, offers.BaselineNamed) {
		offers.Request.BaselineTestID = ""
	}
	offers.BrowserSelection, offers.BaselineSelection = nil, nil
	offers.read, err = rcaMappingsRead(store, analysis, offers.Inputs)
	offers.unread = err != nil
	lasting := err == nil || errors.Is(err, sql.ErrNoRows)
	if !lasting {
		slog.Warn("root-cause mapping candidates: the decisions of an analysis are unavailable", "analysis", analysis.ID, "err", err)
	}
	// Labels are compared with those of decisions and of other analyses, so ones
	// from before are read as they are given now. Two that are one then keep the
	// offer that helps more, which is listed first.
	offers.ids = map[string][]string{}
	offers.Assessment.MappingOpportunities = slices.DeleteFunc(offers.Assessment.MappingOpportunities, func(offer rca.MappingOpportunity) bool {
		pair := rcaMappingPair(offer.Dependency, offer.Target)
		offers.ids[pair] = append(offers.ids[pair], offer.ID)
		return len(offers.ids[pair]) > 1
	})
	for i := range offers.Assessment.MappingOpportunities {
		offer := &offers.Assessment.MappingOpportunities[i]
		offer.Dependency = rca.CanonicalDependency(offer.Dependency)
	}
	offers.dependencies = map[string]bool{}
	for _, node := range offers.Assessment.Graph.Nodes {
		if node.Kind == rca.NodeDependency {
			offers.dependencies[rca.CanonicalDependency(node.Label)] = true
		}
	}
	offers.Assessment.Graph.Nodes = nil
	// The aliases only matter to what was offered.
	if len(offers.Assessment.MappingOpportunities) == 0 {
		offers.Assessment.Graph.Aliases = nil
	}
	offers.Assessment.Limitations = slices.DeleteFunc(offers.Assessment.Limitations, func(l rca.Limitation) bool { return l.Code != rca.LimitationGraphUnapproved })
	if !lasting {
		return offers, nil
	}
	rcaMappingOffersMu.Lock()
	defer rcaMappingOffersMu.Unlock()
	if len(rcaMappingOffersCache) >= rcaMappingOffersCacheLimit {
		clear(rcaMappingOffersCache)
	}
	rcaMappingOffersCache[analysis.ID] = offers
	return offers, nil
}

// decided reports whether a decision made since answers an offer: about that
// pair, or approving another target for the dependency, which ends its search.
func (o *rcaMappingOffers) decided(offer rca.MappingOpportunity, mappings []rca.GraphMapping) bool {
	return slices.ContainsFunc(mappings, func(m rca.GraphMapping) bool {
		if m.Dependency != offer.Dependency {
			return false
		}
		target := rcaMappingTarget(m.Provider, m.EntityID, m.NodeID)
		if resolved, ok := o.Assessment.Graph.Aliases[target]; ok {
			target = resolved
		}
		return m.Decision == rca.MappingApproved || target == offer.Target
	})
}

// changed are the run's dependencies the decisions about which are now others
// than those read, but for an approval said to change nothing in it, and
// rejections beside an approval of the dependency, which decide nothing. A
// decision made and undone since changes nothing.
func (o *rcaMappingOffers) changed(read, now []rca.GraphMapping) []string {
	approved := map[string]bool{}
	for _, m := range now {
		if m.Decision == rca.MappingApproved {
			approved[m.Dependency] = true
		}
	}
	type decision struct{ dependency, target, verdict string }
	set := func(mappings []rca.GraphMapping) map[decision]bool {
		out := map[decision]bool{}
		for _, m := range mappings {
			if o.dependencies[m.Dependency] && (m.Decision == rca.MappingApproved || !approved[m.Dependency]) {
				out[decision{m.Dependency, rcaMappingTarget(m.Provider, m.EntityID, m.NodeID), m.Decision}] = true
			}
		}
		return out
	}
	before, after := set(read), set(now)
	dependencies := map[string]bool{}
	for d := range before {
		if !after[d] {
			dependencies[d.dependency] = true
		}
	}
	for d := range after {
		if !before[d] && !(d.verdict == rca.MappingApproved && slices.ContainsFunc(o.Assessment.MappingOpportunities, func(offer rca.MappingOpportunity) bool {
			return offer.Dependency == d.dependency && offer.Target == firstNonEmpty(o.Assessment.Graph.Aliases[d.target], d.target) && len(offer.Impact) == 0
		})) {
			dependencies[d.dependency] = true
		}
	}
	return slices.Sorted(maps.Keys(dependencies))
}

// rcaMappingsRead are the decisions in the evidence an analysis froze, their
// dependencies labeled as they are now.
func rcaMappingsRead(store storage.RCAStore, analysis *storage.RCAAnalysis, inputs rca.InputDigests) ([]rca.GraphMapping, error) {
	if inputs.Mapping == "" {
		return nil, nil
	}
	revision, err := store.GetRCAEvidenceRevision(analysis.ProjectID, analysis.TestID, inputs.EvidenceRevision)
	if err != nil {
		return nil, err
	}
	var evidence struct {
		Mappings []rca.GraphMapping `json:"mappings"`
		Digest   string             `json:"mapping_digest"`
	}
	if err := json.Unmarshal(revision.Payload, &evidence); err != nil {
		return nil, err
	}
	if evidence.Digest != inputs.Mapping {
		// The revision is another analysis's: an imported one keeps the number
		// its own had where it was made.
		return nil, sql.ErrNoRows
	}
	for i := range evidence.Mappings {
		evidence.Mappings[i].Dependency = rca.CanonicalDependency(evidence.Mappings[i].Dependency)
	}
	return evidence.Mappings, nil
}

// rcaPendingMappings are the decisions an analysis still to complete reads. The
// list it comes from leaves its payload out.
func rcaPendingMappings(store storage.RCAStore, listed *storage.RCAAnalysis) ([]rca.GraphMapping, error) {
	analysis, err := store.GetRCAAnalysis(listed.ProjectID, listed.TestID, listed.ID)
	if err != nil {
		return nil, err
	}
	return rcaMappingsRead(store, analysis, rcaAnalysisPayloadOf(analysis).Inputs)
}

// rcaMappingTarget is the graph node a decision names.
func rcaMappingTarget(provider, entityID, nodeID string) string {
	if nodeID != "" {
		return nodeID
	}
	return rca.EntityNodeID(provider, entityID)
}

// rcaMappingSubject is the pair a stored mapping decides, so that a project
// keeps one decision for each.
func rcaMappingSubject(raw json.RawMessage) string {
	var m rcaMappingDefinition
	_ = json.Unmarshal(raw, &m)
	return rcaMappingPair(m.Dependency, rcaMappingTarget(m.Provider, m.EntityID, m.NodeID))
}

// relabelRCAMapping gives a stored mapping's dependency the label it has now, by
// which whoever reads the decision compares it with what analyses offer.
func relabelRCAMapping(d *storage.AnalysisDefinition) {
	var m rcaMappingDefinition
	if json.Unmarshal(d.Definition, &m) != nil || rca.CanonicalDependency(m.Dependency) == m.Dependency {
		return
	}
	m.Dependency = rca.CanonicalDependency(m.Dependency)
	if raw, err := json.Marshal(m); err == nil {
		d.Definition = raw
	}
}

// rcaMappingPair is one key for a dependency, however its label was written, and
// what it may be.
func rcaMappingPair(dependency, target string) string {
	return rca.CanonicalDependency(dependency) + "\x00" + target
}

// handleRCAMappingCandidates lists the mappings a project's recent root-cause
// analyses offered and nobody has decided since.
func (s *Server) handleRCAMappingCandidates(w http.ResponseWriter, r *http.Request) {
	project := r.URL.Query().Get("project_id")
	if !rcaV2ProjectEnabled(s.store, project) {
		writeError(w, http.StatusConflict, errRCADisabled.Error())
		return
	}
	store, ok := s.rcaStore(w)
	if !ok {
		return
	}
	mappings, _, err := loadRCAMappings(s.store, project)
	if err != nil {
		slog.Warn("root-cause mapping candidates: decisions unavailable", "project", project, "err", err)
		writeError(w, http.StatusInternalServerError, "cannot read the project's mapping decisions")
		return
	}
	analyses, err := store.RecentCompletedRCAAnalyses(project, rcaMappingCandidateRuns)
	if err != nil {
		slog.Warn("root-cause mapping candidates: analyses unavailable", "project", project, "err", err)
		writeError(w, http.StatusInternalServerError, "cannot read the project's root-cause analyses")
		return
	}
	tests := make([]string, 0, len(analyses))
	for _, analysis := range analyses {
		tests = append(tests, analysis.TestID)
	}
	latest, err := store.LatestRCAAnalyses(project, tests)
	if err != nil {
		slog.Warn("root-cause mapping candidates: newest analyses unavailable", "project", project, "err", err)
		writeError(w, http.StatusInternalServerError, "cannot read the project's root-cause analyses")
		return
	}
	response := RCAMappingCandidatesResponse{}
	found := map[string]*RCAMappingCandidate{}
	for _, analysis := range analyses {
		offers, err := rcaAnalysisMappingOffers(store, analysis)
		if err != nil {
			// Deleted since it was listed, or unreadable; the others still say
			// what they offer, and the count says one is missing.
			slog.Warn("root-cause mapping candidates: analysis unavailable", "analysis", analysis.ID, "err", err)
			continue
		}
		response.AnalysesRead++
		if len(offers.Assessment.MappingOpportunities) == 0 && len(offers.Assessment.Limitations) > 0 {
			response.AnalysesUnjudged++
		}
		again := RCAMappingCandidateRun{TestID: analysis.TestID, AnalysisID: analysis.ID, CompletedAt: analysis.CompletedAt,
			BaselineTestID: offers.Request.BaselineTestID, BrowserSymptoms: offers.Request.BrowserSymptoms, Enrich: offers.Request.Enrich}
		read, unread := offers.read, offers.unread
		if newest := latest[analysis.TestID].Latest; newest != nil && (newest.State == storage.RCAStateQueued || newest.State == storage.RCAStateRunning) {
			// What is still to complete will replace this one.
			if pending, err := rcaPendingMappings(store, newest); err != nil {
				slog.Warn("root-cause mapping candidates: pending analysis unavailable", "analysis", newest.ID, "err", err)
			} else {
				read, unread = pending, false
			}
		}
		if !unread {
			if changed := offers.changed(read, mappings); len(changed) > 0 {
				outdated := again
				outdated.Dependencies = changed
				response.Outdated = append(response.Outdated, outdated)
			}
		}
		for _, offer := range offers.Assessment.MappingOpportunities {
			if offers.decided(offer, mappings) {
				continue
			}
			pair := rcaMappingPair(offer.Dependency, offer.Target)
			candidate := found[pair]
			if candidate == nil {
				candidate = &RCAMappingCandidate{ID: offer.ID, Dependency: offer.Dependency, Target: offer.Target, Label: offer.Label, Type: offer.Type, Provider: offer.Provider, EntityID: offer.EntityID, NodeID: offer.NodeID}
				found[pair] = candidate
			}
			for _, id := range offers.ids[pair] {
				if id != candidate.ID && !slices.Contains(candidate.OtherIDs, id) {
					candidate.OtherIDs = append(candidate.OtherIDs, id)
				}
			}
			candidate.Ambiguous = candidate.Ambiguous || offer.Ambiguous
			candidate.Gain = max(candidate.Gain, offer.Gain)
			candidate.RunCount++
			seen := again
			seen.Gain, seen.Impact = offer.Gain, offer.Impact
			candidate.Runs = append(candidate.Runs, seen)
		}
	}
	response.Candidates = make([]RCAMappingCandidate, 0, len(found))
	for _, candidate := range found {
		response.Candidates = append(response.Candidates, *candidate)
	}
	slices.SortFunc(response.Candidates, func(x, y RCAMappingCandidate) int {
		return cmp.Or(cmp.Compare(y.Gain, x.Gain), cmp.Compare(y.RunCount, x.RunCount), cmp.Compare(x.Dependency, y.Dependency), cmp.Compare(x.Target, y.Target))
	})
	if len(response.Candidates) > maxRCAMappingCandidates {
		response.Candidates, response.Truncated = response.Candidates[:maxRCAMappingCandidates], true
	}
	names := map[string]string{}
	nameOf := func(run string) string {
		name, known := names[run]
		if !known {
			if test, err := s.store.GetTest(run); err == nil && test != nil {
				name = test.Name
			}
			names[run] = name
		}
		return name
	}
	for i := range response.Outdated {
		response.Outdated[i].TestName = nameOf(response.Outdated[i].TestID)
	}
	for i := range response.Candidates {
		runs := response.Candidates[i].Runs
		// One where approval changes something without a gain comes before
		// those where it changes nothing.
		slices.SortStableFunc(runs, func(x, y RCAMappingCandidateRun) int {
			return cmp.Or(cmp.Compare(y.Gain, x.Gain), cmp.Compare(min(len(y.Impact), 1), min(len(x.Impact), 1)))
		})
		runs = runs[:min(len(runs), maxRCAMappingCandidateRuns)]
		for j := range runs {
			runs[j].TestName = nameOf(runs[j].TestID)
		}
		response.Candidates[i].Runs = runs
	}
	writeJSON(w, http.StatusOK, response)
}
