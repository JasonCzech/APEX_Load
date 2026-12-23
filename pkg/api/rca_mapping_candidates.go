package api

import (
	"cmp"
	"encoding/json"
	"log/slog"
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
	ID         string `json:"id"`
	Dependency string `json:"dependency"`
	Target     string `json:"target"`
	Label      string `json:"label"`
	Type       string `json:"type,omitempty"`
	Provider   string `json:"provider,omitempty"`
	EntityID   string `json:"entity_id,omitempty"`
	NodeID     string `json:"node_id,omitempty"`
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
}

// RCAMappingCandidatesResponse lists the mappings awaiting a decision, those
// that would raise confidence most first.
type RCAMappingCandidatesResponse struct {
	Candidates []RCAMappingCandidate `json:"candidates"`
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
	Request    rcaAnalysisRequest `json:"request"`
	Assessment struct {
		Limitations []rca.Limitation `json:"limitations"`
		Graph       struct {
			Aliases map[string]string `json:"aliases"`
		} `json:"graph"`
		MappingOpportunities []rca.MappingOpportunity `json:"mapping_opportunities"`
	} `json:"assessment"`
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
	// The aliases only matter to what was offered.
	if len(offers.Assessment.MappingOpportunities) == 0 {
		offers.Assessment.Graph.Aliases = nil
	}
	offers.Assessment.Limitations = slices.DeleteFunc(offers.Assessment.Limitations, func(l rca.Limitation) bool { return l.Code != rca.LimitationGraphUnapproved })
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
	return m.Dependency + "\x00" + rcaMappingTarget(m.Provider, m.EntityID, m.NodeID)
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
		for _, offer := range offers.Assessment.MappingOpportunities {
			if offers.decided(offer, mappings) {
				continue
			}
			candidate := found[offer.ID]
			if candidate == nil {
				candidate = &RCAMappingCandidate{ID: offer.ID, Dependency: offer.Dependency, Target: offer.Target, Label: offer.Label, Type: offer.Type, Provider: offer.Provider, EntityID: offer.EntityID, NodeID: offer.NodeID}
				found[offer.ID] = candidate
			}
			candidate.Ambiguous = candidate.Ambiguous || offer.Ambiguous
			candidate.Gain = max(candidate.Gain, offer.Gain)
			candidate.RunCount++
			candidate.Runs = append(candidate.Runs, RCAMappingCandidateRun{TestID: analysis.TestID, AnalysisID: analysis.ID, CompletedAt: analysis.CompletedAt,
				BaselineTestID: offers.Request.BaselineTestID, BrowserSymptoms: offers.Request.BrowserSymptoms, Enrich: offers.Request.Enrich, Gain: offer.Gain, Impact: offer.Impact})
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
	for i := range response.Candidates {
		runs := response.Candidates[i].Runs
		// One where approval changes something without a gain comes before
		// those where it changes nothing.
		slices.SortStableFunc(runs, func(x, y RCAMappingCandidateRun) int {
			return cmp.Or(cmp.Compare(y.Gain, x.Gain), cmp.Compare(min(len(y.Impact), 1), min(len(x.Impact), 1)))
		})
		runs = runs[:min(len(runs), maxRCAMappingCandidateRuns)]
		for j := range runs {
			name, known := names[runs[j].TestID]
			if !known {
				if test, err := s.store.GetTest(runs[j].TestID); err == nil && test != nil {
					name = test.Name
				}
				names[runs[j].TestID] = name
			}
			runs[j].TestName = name
		}
		response.Candidates[i].Runs = runs
	}
	writeJSON(w, http.StatusOK, response)
}
