package api

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/analysis"
	"github.com/jasonczech/apexload/pkg/dynatrace"
	"github.com/jasonczech/apexload/pkg/monitorprovider"
	"github.com/jasonczech/apexload/pkg/rca"
	"github.com/jasonczech/apexload/pkg/storage"
)

const (
	rcaMappingCandidatesPath = "/api/v1/analysis/rca-mapping-candidates?project_id=" + storage.DefaultProjectID
	rcaMappingsPath          = "/api/v1/analysis/rca-mappings?project_id=" + storage.DefaultProjectID
)

func rcaMappingCandidates(t *testing.T, server *Server) RCAMappingCandidatesResponse {
	t.Helper()
	reply := timeslotRequest(t, server, http.MethodGet, rcaMappingCandidatesPath, nil)
	var response RCAMappingCandidatesResponse
	if reply.Code != http.StatusOK || json.Unmarshal(reply.Body.Bytes(), &response) != nil {
		t.Fatalf("%d %s", reply.Code, reply.Body.String())
	}
	return response
}

func saveRCAMapping(t *testing.T, server *Server, definition map[string]any) storage.AnalysisDefinition {
	t.Helper()
	reply := timeslotRequest(t, server, http.MethodPost, rcaMappingsPath, map[string]any{"name": "mapping", "definition": definition})
	var saved storage.AnalysisDefinition
	if reply.Code != http.StatusOK || json.Unmarshal(reply.Body.Bytes(), &saved) != nil {
		t.Fatalf("%d %s", reply.Code, reply.Body.String())
	}
	return saved
}

// rcaMappingServer archives a run whose cart requests slow once a service's
// CPU rises: two provider services answer to the name its requests reach, and
// only one of them is measured.
func rcaMappingServer(t *testing.T) *Server {
	t.Helper()
	server, store := baselineTestServer(t)
	for _, run := range []string{"rca-run", "rca-second"} {
		record := exemplarArchiveFixture(t, server, store, run, func(i int, tx *TransactionEvent) {
			tx.DependencyTarget = "api.shop.local"
			tx.DurationMs = 100 + float64(i%7)
			// The second run stays steady.
			if i >= 200 && run == "rca-run" {
				tx.DurationMs += 300
			}
		})
		var points []analysis.MetricPoint
		for i := range 36 {
			value := 30 + float64(i%3)
			if i >= 15 {
				value += 60
			}
			points = append(points, analysis.MetricPoint{Source: "dt-src", MetricName: "builtin:service.cpu.time", Kind: analysis.KindGauge, Unit: "%", Quality: analysis.QualityValid,
				TimestampUTC: exemplarFixtureStart.Add(time.Duration(i) * 10 * time.Second), Value: &value,
				Provider: &analysis.ProviderMeasurement{Name: monitorprovider.ProviderDynatrace, ResolutionSeconds: 10, Statistic: "avg", EntityIDs: map[string]string{"dt.entity.service": "SERVICE-1"}}})
		}
		writeArchiveSidecar(t, record, "monitor_points.jsonl", points, func(m *RunArchiveManifest) {
			m.MonitorEvidenceFile = "monitor_points.jsonl"
			m.MonitorCoverage = []RunMonitorCoverage{{SourceID: "dt-src", Dynatrace: &dynatrace.Selection{}, Topology: []monitorprovider.Entity{
				{ID: "SERVICE-1", Name: "api.shop.local", Type: "SERVICE"}, {ID: "SERVICE-9", Name: "api.shop.local", Type: "SERVICE"}}}}
		})
	}
	t.Setenv("APEXLOAD_RCA_V2_PROJECTS", storage.DefaultProjectID)
	return server
}

func TestRCAMappingCandidatesLeadToTheDecisionThatHelpsMost(t *testing.T) {
	server := rcaMappingServer(t)
	if got := rcaMappingCandidates(t, server); got.AnalysesRead != 0 || got.Candidates == nil || len(got.Candidates) != 0 {
		t.Fatalf("before any analysis: %+v", got)
	}
	first := completedRCAAssessment(t, server, "rca-run", map[string]any{"baseline_test_id": "rca-second"})
	completedRCAAssessment(t, server, "rca-second", map[string]any{})
	pressure := rcaHypothesis(first, "resource_pressure")
	got := rcaMappingCandidates(t, server)
	if pressure == nil || got.AnalysesRead != 2 || len(got.Candidates) != 2 || got.Truncated || got.AnalysesUnjudged != 0 {
		t.Fatalf("%+v %+v", pressure, got)
	}
	best, other := got.Candidates[0], got.Candidates[1]
	// Validity caps the confidence at medium, before and after alike.
	if best.EntityID != "SERVICE-1" || best.Dependency != "http:api.shop.local" || !best.Ambiguous || best.Gain != 1 || best.RunCount != 2 || other.EntityID != "SERVICE-9" || other.Gain != 0 ||
		!slices.Equal(pressure.MappingOpportunityIDs, []string{best.ID}) {
		t.Fatalf("%+v\n%+v\n%v", best, other, pressure.MappingOpportunityIDs)
	}
	run := best.Runs[0]
	if run.TestID != "rca-run" || run.TestName == "" || run.BaselineTestID != "rca-second" || run.AnalysisID != first.AnalysisID || run.Gain != 1 || best.Runs[1].Gain != 0 ||
		!slices.ContainsFunc(run.Impact, func(i rca.MappingImpact) bool {
			return i.Hypothesis == pressure.ID && i.Before == rca.ConfidenceLow && i.After == rca.ConfidenceMedium && i.Connects
		}) {
		t.Fatalf("%+v", run)
	}

	// Rejecting one leaves the other; approving either ends the dependency's
	// search. Neither waits for the runs to be analyzed again.
	pair := func(entity, decision string) map[string]any {
		return map[string]any{"dependency": best.Dependency, "provider": best.Provider, "entity_id": entity, "decision": decision}
	}
	rejected := saveRCAMapping(t, server, pair("SERVICE-9", rca.MappingRejected))
	if got = rcaMappingCandidates(t, server); len(got.Candidates) != 1 || got.Candidates[0].ID != best.ID {
		t.Fatalf("after a rejection: %+v", got)
	}
	saveRCAMapping(t, server, pair("SERVICE-1", rca.MappingApproved))
	if got = rcaMappingCandidates(t, server); len(got.Candidates) != 0 || got.AnalysesRead != 2 {
		t.Fatalf("after an approval: %+v", got)
	}
	// Analyzed again, the approval does what the candidate said it would.
	again := rcaHypothesis(completedRCAAssessment(t, server, "rca-run", map[string]any{"baseline_test_id": "rca-second"}), "resource_pressure")
	if again == nil || again.ID != pressure.ID || again.Confidence != rca.ConfidenceMedium || len(again.MappingOpportunityIDs) != 0 {
		t.Fatalf("%+v", again)
	}

	// A pair has one decision: a second is refused, a stale revision too.
	if reply := timeslotRequest(t, server, http.MethodPost, rcaMappingsPath, map[string]any{"name": "again", "definition": pair("SERVICE-9", rca.MappingApproved)}); reply.Code != http.StatusConflict || !strings.Contains(reply.Body.String(), rejected.ID) {
		t.Fatalf("a second decision: %d %s", reply.Code, reply.Body.String())
	}
	item := strings.Replace(rcaMappingsPath, "?", "/"+rejected.ID+"?", 1)
	if reply := timeslotRequest(t, server, http.MethodPut, item, map[string]any{"name": "mapping", "revision": 7, "definition": pair("SERVICE-9", rca.MappingApproved)}); reply.Code != http.StatusConflict || !strings.Contains(reply.Body.String(), "revision conflict") {
		t.Fatalf("a stale revision: %d %s", reply.Code, reply.Body.String())
	}
	if reply := timeslotRequest(t, server, http.MethodPut, item, map[string]any{"name": "mapping", "revision": 1, "definition": pair("SERVICE-9", rca.MappingApproved)}); reply.Code != http.StatusOK {
		t.Fatalf("a revision: %d %s", reply.Code, reply.Body.String())
	}

	t.Setenv("APEXLOAD_RCA_V2_PROJECTS", "")
	if reply := timeslotRequest(t, server, http.MethodGet, rcaMappingCandidatesPath, nil); reply.Code != http.StatusConflict {
		t.Fatalf("gate off: %d", reply.Code)
	}
}

// A deleted decision leaves its pair undecided, and the pair can be decided
// again. The list still has it, marked.
func TestRCAMappingDeletedDecisionDecidesNothing(t *testing.T) {
	server := rcaMappingServer(t)
	completedRCAAssessment(t, server, "rca-run", map[string]any{})
	definition := map[string]any{"dependency": "http:api.shop.local", "provider": "dynatrace", "entity_id": "SERVICE-1", "decision": rca.MappingApproved}
	saved := saveRCAMapping(t, server, definition)
	if got := rcaMappingCandidates(t, server); len(got.Candidates) != 0 {
		t.Fatalf("%+v", got)
	}
	if reply := timeslotRequest(t, server, http.MethodDelete, strings.Replace(rcaMappingsPath, "?", "/"+saved.ID+"?revision=1&", 1), nil); reply.Code != http.StatusOK {
		t.Fatalf("%d %s", reply.Code, reply.Body.String())
	}
	if got := rcaMappingCandidates(t, server); len(got.Candidates) != 2 {
		t.Fatalf("%+v", got)
	}
	var rows []storage.AnalysisDefinition
	if reply := timeslotRequest(t, server, http.MethodGet, rcaMappingsPath, nil); json.Unmarshal(reply.Body.Bytes(), &rows) != nil || len(rows) != 1 || !rows[0].Deleted {
		t.Fatalf("%s", reply.Body.String())
	}
	if again := saveRCAMapping(t, server, definition); again.ID == saved.ID || again.Revision != 1 {
		t.Fatalf("%+v", again)
	}
}

// A decision made, turned round or deleted after a run was analyzed leaves that
// analysis outdated until the run is analyzed again.
func TestRCAMappingDecisionsOutdateTheAnalysesBeforeThem(t *testing.T) {
	server := rcaMappingServer(t)
	completedRCAAssessment(t, server, "rca-run", map[string]any{"baseline_test_id": "rca-second"})
	outdated := func(want ...string) {
		t.Helper()
		var got []string
		for _, run := range rcaMappingCandidates(t, server).Outdated {
			got = append(got, run.TestID)
			if run.TestName == "" || run.BaselineTestID != "rca-second" || !slices.Equal(run.Dependencies, []string{"http:api.shop.local"}) {
				t.Fatalf("%+v", run)
			}
		}
		if !slices.Equal(got, want) {
			t.Fatalf("outdated %v, want %v", got, want)
		}
	}
	again := func() { completedRCAAssessment(t, server, "rca-run", map[string]any{"baseline_test_id": "rca-second"}) }
	outdated()
	definition := map[string]any{"dependency": "http:api.shop.local", "provider": "dynatrace", "entity_id": "SERVICE-1", "decision": rca.MappingApproved}
	saved := saveRCAMapping(t, server, definition)
	outdated("rca-run")
	again()
	outdated()
	item := func(query string) string { return strings.Replace(rcaMappingsPath, "?", "/"+saved.ID+"?"+query, 1) }
	definition["decision"] = rca.MappingRejected
	if reply := timeslotRequest(t, server, http.MethodPut, item(""), map[string]any{"name": "mapping", "revision": 1, "definition": definition}); reply.Code != http.StatusOK {
		t.Fatalf("%d %s", reply.Code, reply.Body.String())
	}
	outdated("rca-run")
	again()
	outdated()
	if reply := timeslotRequest(t, server, http.MethodDelete, item("revision=2&"), nil); reply.Code != http.StatusOK {
		t.Fatalf("%d %s", reply.Code, reply.Body.String())
	}
	outdated("rca-run")
	again()
	outdated()
	saveRCAMapping(t, server, map[string]any{"dependency": "http:elsewhere", "provider": "dynatrace", "entity_id": "SERVICE-1", "decision": rca.MappingApproved})
	outdated()
}

// A decision undone before the run was analyzed again leaves nothing to analyze:
// the same request is answered by the analysis there is.
func TestRCAMappingDecisionUndoneOutdatesNothing(t *testing.T) {
	server := rcaMappingServer(t)
	completedRCAAssessment(t, server, "rca-run", map[string]any{})
	saved := saveRCAMapping(t, server, map[string]any{"dependency": "http:api.shop.local", "provider": "dynatrace", "entity_id": "SERVICE-1", "decision": rca.MappingApproved})
	if got := rcaMappingCandidates(t, server); len(got.Outdated) != 1 {
		t.Fatalf("%+v", got.Outdated)
	}
	path := "/api/v1/tests/rca-run/archive/root-cause/analyses"
	// One still to complete reads the approval, and no longer what there is once
	// that is deleted.
	if reply := timeslotRequest(t, server, http.MethodPost, path, map[string]any{}); reply.Code != http.StatusAccepted {
		t.Fatalf("%d %s", reply.Code, reply.Body.String())
	}
	if got := rcaMappingCandidates(t, server); len(got.Outdated) != 0 {
		t.Fatalf("while queued: %+v", got.Outdated)
	}
	if reply := timeslotRequest(t, server, http.MethodDelete, strings.Replace(rcaMappingsPath, "?", "/"+saved.ID+"?revision=1&", 1), nil); reply.Code != http.StatusOK {
		t.Fatalf("%d %s", reply.Code, reply.Body.String())
	}
	if got := rcaMappingCandidates(t, server); len(got.Outdated) != 1 {
		t.Fatalf("queued with a deleted decision: %+v", got.Outdated)
	}

	server = rcaMappingServer(t)
	completedRCAAssessment(t, server, "rca-run", map[string]any{})
	saved = saveRCAMapping(t, server, map[string]any{"dependency": "http:api.shop.local", "provider": "dynatrace", "entity_id": "SERVICE-1", "decision": rca.MappingApproved})
	if reply := timeslotRequest(t, server, http.MethodDelete, strings.Replace(rcaMappingsPath, "?", "/"+saved.ID+"?revision=1&", 1), nil); reply.Code != http.StatusOK {
		t.Fatalf("%d %s", reply.Code, reply.Body.String())
	}
	if reply := timeslotRequest(t, server, http.MethodPost, path, map[string]any{}); reply.Code != http.StatusOK {
		t.Fatalf("%d %s", reply.Code, reply.Body.String())
	}
	if got := rcaMappingCandidates(t, server); len(got.Outdated) != 0 {
		t.Fatalf("undone: %+v", got.Outdated)
	}
}

// Decisions are compared by what they decide: beside an approval of the
// dependency a rejection decides nothing, and without one it does.
func TestRCAMappingRejectionBesideAnApprovalOutdatesNothing(t *testing.T) {
	const api = "http:api.shop.local"
	mapping := func(entity, decision string) rca.GraphMapping {
		return rca.GraphMapping{Dependency: api, Provider: "dynatrace", EntityID: entity, Decision: decision}
	}
	approved, same, other := mapping("1", rca.MappingApproved), mapping("1", rca.MappingRejected), mapping("2", rca.MappingRejected)
	helps, idle := &rcaMappingOffers{dependencies: map[string]bool{api: true}}, &rcaMappingOffers{dependencies: map[string]bool{api: true}}
	idle.Assessment.MappingOpportunities = []rca.MappingOpportunity{{Dependency: api, Target: rca.EntityNodeID("dynatrace", "1")}}
	for name, c := range map[string]struct {
		offers    *rcaMappingOffers
		read, now []rca.GraphMapping
		changed   bool
	}{
		"a rejection of the approved pair deleted": {helps, []rca.GraphMapping{same, approved}, []rca.GraphMapping{approved}, false},
		"another target rejected":                  {helps, []rca.GraphMapping{approved}, []rca.GraphMapping{approved, other}, false},
		"the approval deleted":                     {helps, []rca.GraphMapping{approved, other}, []rca.GraphMapping{other}, true},
		"both deleted":                             {helps, []rca.GraphMapping{approved, other}, nil, true},
		"approved beside a rejection":              {helps, []rca.GraphMapping{other}, []rca.GraphMapping{approved, other}, true},
		"approved to no effect":                    {idle, []rca.GraphMapping{other}, []rca.GraphMapping{approved, other}, false},
		"a rejection alone deleted":                {helps, []rca.GraphMapping{other}, nil, true},
	} {
		if got := c.offers.changed(c.read, c.now); (len(got) > 0) != c.changed {
			t.Errorf("%s: %v", name, got)
		}
	}
}

// A decision or an older analysis that wrote the host otherwise is about the
// same dependency.
func TestRCAMappingLabelsFromBeforeAreTheSameDependency(t *testing.T) {
	server := rcaMappingServer(t)
	completedRCAAssessment(t, server, "rca-run", map[string]any{})
	store := server.store.(*storage.SQLiteStore)
	now := time.Now().UTC()
	created, _, err := store.CreateRCAAnalysis(storage.DefaultProjectID, "rca-second", strings.Repeat("a", 64), []byte(`{}`), now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.ClaimRCAAnalysis("w", now, time.Minute); err != nil {
		t.Fatal(err)
	}
	offer := `{"dependency":"http:API.shop.local:443","target":"entity:dynatrace:SERVICE-1","provider":"dynatrace","entity_id":"SERVICE-1","gain":0,"impact":[{"hypothesis_id":"h"}],"id":`
	payload := `{"assessment":{"graph":{"nodes":[{"kind":"dependency","label":"http:API.shop.local:443"}]},"mapping_opportunities":[` + offer + `"old"},` + strings.Replace(offer, ":443", ":80", 1) + `"older"}]}}`
	if ok, err := store.CompleteRCAAnalysisFenced(created.ID, "w", storage.RCAStateCompleted, []byte(payload), now, "", "", 0); err != nil || !ok {
		t.Fatal(ok, err)
	}
	// The run's report offers it by the label that decides it.
	analysis, err := store.GetRCAAnalysis(storage.DefaultProjectID, "rca-second", created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if offers := rcaAnalysisResponse(analysis, AnalysisGates{}).Assessment.MappingOpportunities; len(offers) != 2 || offers[0].Dependency != "http:api.shop.local" || offers[0].ID != "old" {
		t.Fatalf("%+v", offers)
	}
	got := rcaMappingCandidates(t, server)
	if len(got.Candidates) != 2 {
		t.Fatalf("%+v", got.Candidates)
	}
	// Whichever run it was read from first, each report's ID leads to it.
	for _, c := range got.Candidates {
		ids := append([]string{c.ID}, c.OtherIDs...)
		if c.EntityID == "SERVICE-1" && (len(ids) != 3 || !slices.Contains(ids, "old") || !slices.Contains(ids, "older")) || c.EntityID == "SERVICE-9" && len(ids) != 1 {
			t.Fatalf("%s: %v", c.EntityID, ids)
		}
	}
	for _, c := range got.Candidates {
		if c.Dependency != "http:api.shop.local" || c.RunCount != map[string]int{"SERVICE-1": 2, "SERVICE-9": 1}[c.EntityID] {
			t.Fatalf("%+v", c)
		}
	}
	definition := map[string]any{"dependency": "http:Api.shop.local:443", "provider": "dynatrace", "entity_id": "SERVICE-1", "decision": rca.MappingApproved}
	saved := saveRCAMapping(t, server, definition)
	var one storage.AnalysisDefinition
	var list []storage.AnalysisDefinition
	for path, into := range map[string]any{rcaMappingsPath: &list, strings.Replace(rcaMappingsPath, "?", "/"+saved.ID+"?", 1): &one} {
		if reply := timeslotRequest(t, server, http.MethodGet, path, nil); reply.Code != http.StatusOK || json.Unmarshal(reply.Body.Bytes(), into) != nil {
			t.Fatalf("%s: %d %s", path, reply.Code, reply.Body.String())
		}
	}
	for _, d := range append(list, one) {
		var m rcaMappingDefinition
		if json.Unmarshal(d.Definition, &m) != nil || m != (rcaMappingDefinition{Dependency: "http:api.shop.local", Provider: "dynatrace", EntityID: "SERVICE-1", Decision: rca.MappingApproved}) || len(list) != 1 {
			t.Fatalf("%s", d.Definition)
		}
	}
	got = rcaMappingCandidates(t, server)
	if len(got.Candidates) != 0 || len(got.Outdated) != 2 || !slices.Equal(got.Outdated[0].Dependencies, []string{"http:api.shop.local"}) || !slices.Equal(got.Outdated[1].Dependencies, []string{"http:api.shop.local"}) {
		t.Fatalf("%+v", got)
	}
	definition["dependency"], definition["decision"] = "http:api.shop.local", rca.MappingRejected
	if reply := timeslotRequest(t, server, http.MethodPost, rcaMappingsPath, map[string]any{"name": "again", "definition": definition}); reply.Code != http.StatusConflict {
		t.Fatalf("a second decision: %d %s", reply.Code, reply.Body.String())
	}
}

// A candidate's runs ask again as they were asked, an automatic baseline not
// being one that was asked for, and one where approval
// changes something comes before those where it changes nothing.
// An imported analysis says what it offered; what it was decided with stayed
// where it was made, so nobody can say that it is outdated.
func TestRCAMappingCandidatesOfAnImportedAnalysis(t *testing.T) {
	server := rcaMappingServer(t)
	store := server.store.(*storage.SQLiteStore)
	rejected := map[string]any{"dependency": "http:api.shop.local", "provider": monitorprovider.ProviderDynatrace, "entity_id": "SERVICE-9", "decision": rca.MappingRejected}
	saveRCAMapping(t, server, rejected)
	made := completedRCAAssessment(t, server, "rca-run", map[string]any{})
	analysis, err := store.GetRCAAnalysis(storage.DefaultProjectID, "rca-run", made.AnalysisID)
	if err != nil {
		t.Fatal(err)
	}
	if rcaAnalysisPayloadOf(analysis).Inputs.Mapping == "" {
		t.Fatal("made without a decision")
	}
	imported := *analysis
	imported.ID, imported.TestID = "imported", "rca-second"
	if err := store.ImportCompletedRCAAnalysis(&imported, nil); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if got := rcaMappingCandidates(t, server); got.AnalysesRead != 2 || len(got.Outdated) != 0 || len(got.Candidates) != 1 || got.Candidates[0].EntityID != "SERVICE-1" || got.Candidates[0].RunCount != 2 {
			t.Fatalf("%+v", got)
		}
	}
	// A revision of that number of another analysis is not its own.
	if _, err := rcaMappingsRead(store, &storage.RCAAnalysis{ProjectID: analysis.ProjectID, TestID: "rca-run"}, rca.InputDigests{Mapping: "another", EvidenceRevision: rcaAnalysisPayloadOf(analysis).Inputs.EvidenceRevision}); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	saveRCAMapping(t, server, map[string]any{"dependency": "http:api.shop.local", "provider": monitorprovider.ProviderDynatrace, "entity_id": "SERVICE-1", "decision": rca.MappingApproved})
	if got := rcaMappingCandidates(t, server); len(got.Candidates) != 0 || len(got.Outdated) != 1 || got.Outdated[0].TestID != "rca-run" {
		t.Fatalf("%+v", got)
	}
}

func TestRCAMappingCandidateRunsAskTheSameAgain(t *testing.T) {
	server := rcaMappingServer(t)
	store := server.store.(*storage.SQLiteStore)
	complete := func(run, payload string, at time.Time) {
		created, _, err := store.CreateRCAAnalysis(storage.DefaultProjectID, run, sha256BytesHex([]byte(payload)), []byte(`{}`), at)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := store.ClaimRCAAnalysis("w", at, time.Minute); err != nil {
			t.Fatal(err)
		}
		if ok, err := store.CompleteRCAAnalysisFenced(created.ID, "w", storage.RCAStateCompleted, []byte(payload), at, "", "", 0); err != nil || !ok {
			t.Fatal(ok, err)
		}
	}
	offer := `{"id":"m","dependency":"http:api.shop.local","target":"service:api","label":"api","node_id":"service:api","gain":0`
	now := time.Now().UTC()
	complete("rca-run", `{"request":{"enrich":true,"baseline_test_id":"rca-second"},"baseline_selection":{},"baseline_named":true,"assessment":{"mapping_opportunities":[`+offer+`,"impact":[{"hypothesis_id":"h","signature":"cpu","before":"low","after":"low","connects":true}]}]}}`, now)
	complete("rca-second", `{"request":{"enrich":false,"baseline_test_id":"rca-run"},"baseline_selection":{},"assessment":{"mapping_opportunities":[`+offer+`}]}}`, now.Add(time.Minute))
	got := rcaMappingCandidates(t, server)
	if len(got.Candidates) != 1 || len(got.Candidates[0].Runs) != 2 {
		t.Fatalf("%+v", got)
	}
	runs := got.Candidates[0].Runs
	if runs[0].TestID != "rca-run" || !runs[0].Enrich || runs[0].BaselineTestID != "rca-second" || len(runs[0].Impact) != 1 || runs[1].Enrich || runs[1].BaselineTestID != "" {
		t.Fatalf("%+v", runs)
	}
	// What the browser policy chose has to be chosen again, for its receipt.
	complete("rca-second", `{"request":{"baseline_test_id":"rca-run"},"browser_selection":{"status":"selected","selected_test_id":"rca-run"},"baseline_named":true,"assessment":{"mapping_opportunities":[`+offer+`}]}}`, now.Add(2*time.Minute))
	runs = rcaMappingCandidates(t, server).Candidates[0].Runs
	if len(runs) != 2 || runs[1].TestID != "rca-second" || runs[1].BaselineTestID != "" {
		t.Fatalf("%+v", runs)
	}
	// Each run's report says the same.
	for run, automatic := range map[string]bool{"rca-run": false, "rca-second": true} {
		latest, err := store.LatestRCAAnalyses(storage.DefaultProjectID, []string{run})
		if err != nil {
			t.Fatal(err)
		}
		analysis, err := store.GetRCAAnalysis(storage.DefaultProjectID, run, latest[run].Latest.ID)
		if err != nil {
			t.Fatal(err)
		}
		if out := rcaAnalysisResponse(analysis, AnalysisGates{}); out.BaselineAutomatic != automatic || out.Request.BaselineTestID == "" {
			t.Fatalf("%s: %v %+v", run, out.BaselineAutomatic, out.Request)
		}
	}
}

// An analysis made before opportunities were judged says it has undecided
// mappings, not that none matters.
func TestRCAMappingCandidatesCountUnjudgedAnalyses(t *testing.T) {
	server := rcaMappingServer(t)
	store := server.store.(*storage.SQLiteStore)
	now := time.Now().UTC()
	created, _, err := store.CreateRCAAnalysis(storage.DefaultProjectID, "rca-run", strings.Repeat("a", 64), []byte(`{}`), now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.ClaimRCAAnalysis("w", now, time.Minute); err != nil {
		t.Fatal(err)
	}
	if ok, err := store.CompleteRCAAnalysisFenced(created.ID, "w", storage.RCAStateCompleted, []byte(`{"assessment":{"limitations":[{"code":"graph_unapproved_mappings","detail":"2 dependencies"}]}}`), now, "", "", 0); err != nil || !ok {
		t.Fatal(ok, err)
	}
	if got := rcaMappingCandidates(t, server); got.AnalysesRead != 1 || got.AnalysesUnjudged != 1 || len(got.Candidates) != 0 {
		t.Fatalf("%+v", got)
	}
}

func TestRCAMappingViewersReadAndEditorsDecide(t *testing.T) {
	for route, viewer := range map[string]bool{
		"GET " + rcaMappingCandidatesPath: true, "GET " + rcaMappingsPath: true, "POST " + rcaMappingsPath: false,
		"PUT " + strings.Replace(rcaMappingsPath, "?", "/m?", 1): false, "DELETE " + strings.Replace(rcaMappingsPath, "?", "/m?", 1): false,
	} {
		method, path, _ := strings.Cut(route, " ")
		requirement, ok := accessRequirementForRequest(httptest.NewRequest(method, path, nil))
		if !ok || slices.Contains(requirement.ProjectRoles, RoleViewer) != viewer || !slices.Contains(requirement.ProjectRoles, RoleEditor) {
			t.Errorf("%s: %v %+v", route, ok, requirement)
		}
	}
}

func TestRCATrimCutsOpportunitiesBeforeTheGraph(t *testing.T) {
	stored := []rca.Hypothesis{{ID: "h", MappingOpportunityIDs: []string{"a", "b"}}}
	a := &rca.Assessment{Hypotheses: slices.Clone(stored), MappingOpportunities: []rca.MappingOpportunity{{ID: "a", Gain: 2}, {ID: "b", Gain: 1}}, Graph: rca.Graph{Edges: []rca.GraphEdge{{ID: "e"}}}}
	if !trimRCAAssessment(a, func() bool { return len(a.MappingOpportunities) <= 1 }) || len(a.Graph.Edges) != 1 || a.MappingOpportunities[0].ID != "a" || !slices.Equal(a.Hypotheses[0].MappingOpportunityIDs, []string{"a"}) {
		t.Fatalf("%+v", a)
	}
	if len(stored[0].MappingOpportunityIDs) != 2 || stored[0].MappingOpportunityIDs[1] != "b" {
		t.Fatalf("the stored assessment changed: %+v", stored)
	}
}
