package api

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/rca"
	"github.com/jasonczech/apexload/pkg/storage"
)

const rcaHandoffRun = "handoff-run"

// rcaHandoffAssessment is the impact fixture's in the exemplar fixture's slow
// two minutes, about a component whose name is Markdown.
func rcaHandoffAssessment() *rca.Assessment {
	a := impactTestAssessment()
	a.Acceptance.Status = rca.AcceptanceBreached
	onset := exemplarFixtureStart.Add(2 * time.Minute)
	moved := onset.Sub(a.Anomalies[1].Onset)
	for i := range a.Anomalies {
		x := &a.Anomalies[i]
		x.Onset = x.Onset.Add(moved)
		if !x.End.IsZero() {
			x.End = x.End.Add(moved)
		}
	}
	a.Anomalies[1].End = onset.Add(2 * time.Minute)
	severity, reach := a.Hypotheses[0].Impact.Severity, a.Hypotheses[0].Impact.Reach
	a.Hypotheses[0].Impact = rca.ImpactOf(a, a.Hypotheses[0])
	a.Hypotheses[0].Impact.Severity, a.Hypotheses[0].Impact.Reach = severity, reach
	service, checkout, action := rca.EntityNodeID("dynatrace", "SERVICE-1"), rca.TransactionNodeID("Checkout"), rca.ActionNodeID("GET /cart")
	a.Graph.Nodes = append(a.Graph.Nodes, rca.GraphNode{ID: service, Kind: rca.NodeProviderEntity, Provider: "dynatrace", Label: "cart](https://evil.example) <b>|*svc*"},
		rca.GraphNode{ID: checkout, Kind: rca.NodeTransaction, Label: "Checkout"}, rca.GraphNode{ID: action, Kind: rca.NodeAction, Label: "GET /cart"})
	a.Graph.Edges = append(a.Graph.Edges, rca.GraphEdge{Kind: rca.EdgeContains, From: checkout, To: action, Used: true})
	a.Hypotheses[0].Nodes = append(a.Hypotheses[0].Nodes, service)
	a.Hypotheses[0].Path = []string{checkout, action, service}
	return a
}

// rcaHandoffServer stores the assessment for a run whose script redacts run
// evidence or not, and returns the hand-off's path.
func rcaHandoffServer(t *testing.T, a *rca.Assessment, exemplars, redact bool) (*Server, *storage.SQLiteStore, string) {
	t.Helper()
	t.Setenv("APEXLOAD_PUBLIC_URL", "https://load.example.test/")
	server, store := baselineTestServer(t)
	linkFixtureConnections(t, store)
	record := exemplarArchiveFixture(t, server, store, rcaHandoffRun, func(i int, tx *TransactionEvent) {
		if i == 150 || i == 20 {
			tx.Success, tx.StatusCode, tx.ErrorMessage = false, 503, "service unavailable"
		}
	})
	manifest, err := loadRunArchiveManifestFromRecord(record)
	if err != nil {
		t.Fatal(err)
	}
	manifest.Provenance.DeviceApps = []RunArchiveDeviceApp{{AppID: "com.example.shop", Version: "4.2.0", Build: "120", Source: "device", Sessions: 1}}
	if exemplars {
		admitArchiveForTest(t, record)
		if err := server.runner.persistExemplarArchive(context.Background(), record, manifest); err != nil {
			t.Fatal(err)
		}
	}
	data, _ := json.Marshal(manifest)
	if err := os.WriteFile(record.ManifestPath, data, 0o600); err != nil {
		t.Fatal(err)
	}
	server.runner.mu.Lock()
	server.runner.tests[rcaHandoffRun] = &ManagedTest{ID: rcaHandoffRun, Name: "Nightly *soak*", ProjectID: storage.DefaultProjectID, Status: "COMPLETE", DynatraceCapture: &DynatraceCaptureConfig{ConnectionID: "dt-links"},
		Groups: []TestGroup{{Name: "shop", script: &dsl.Script{Config: dsl.ScriptConfig{Log: dsl.LogConfig{RedactRunEvidence: &redact}}}}}}
	// A run's analysis follows its end, by when it dropped its scripts.
	compactTerminalManagedTestLocked(server.runner.tests[rcaHandoffRun])
	server.runner.mu.Unlock()
	created, _, err := store.CreateRCAAnalysis(storage.DefaultProjectID, rcaHandoffRun, strings.Repeat("a", 64), []byte(`{}`), exemplarFixtureStart)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.ClaimRCAAnalysis("w", exemplarFixtureStart, time.Minute); err != nil {
		t.Fatal(err)
	}
	a.AnalysisID, a.Revision = created.ID, created.Revision
	payload, err := json.Marshal(rcaAnalysisPayload{Assessment: a, rcaDeviceEvidence: rcaDeviceEvidence{
		DeviceExcerpts: []RCADeviceExcerpt{{RCADeviceMoment: RCADeviceMoment{Device: "Pixel 9", AnomalyID: "slow"}, OmittedLines: 3, Lines: []RCADeviceLogLine{{Text: "FATAL EXCEPTION of a.person", Crash: true}}}}}})
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := store.CompleteRCAAnalysisFenced(created.ID, "w", storage.RCAStateCompleted, payload, exemplarFixtureStart, "", "", 0); err != nil || !ok {
		t.Fatal(ok, err)
	}
	return server, store, "/api/v1/tests/" + rcaHandoffRun + "/archive/root-cause/analyses/" + created.ID + "/handoff"
}

func rcaHandoffOf(t *testing.T, server *Server, path string) (RCAHandoff, string) {
	t.Helper()
	var out RCAHandoff
	reply := timeslotRequest(t, server, http.MethodGet, path+"?format=json", nil)
	if err := json.Unmarshal(reply.Body.Bytes(), &out); err != nil || reply.Code != http.StatusOK {
		t.Fatalf("%d %s", reply.Code, reply.Body.String())
	}
	page := timeslotRequest(t, server, http.MethodGet, path, nil)
	if page.Code != http.StatusOK || !strings.HasPrefix(page.Header().Get("Content-Type"), "text/markdown") || page.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("%d %v", page.Code, page.Header())
	}
	return out, page.Body.String()
}

// TestRCAHandoffGoldens keeps the tickets as testdata/rca_handoff_*.md:
// APEXLOAD_UPDATE_RCA_HANDOFF=1 rewrites them.
func TestRCAHandoffGoldens(t *testing.T) {
	for name, exemplars := range map[string]bool{"exemplars": true, "no_exemplars": false} {
		server, _, path := rcaHandoffServer(t, rcaHandoffAssessment(), exemplars, false)
		out, page := rcaHandoffOf(t, server, path)
		page = strings.ReplaceAll(page, out.AnalysisID, "ANALYSIS")
		golden := filepath.Join("testdata", "rca_handoff_"+name+".md")
		if os.Getenv("APEXLOAD_UPDATE_RCA_HANDOFF") == "1" {
			if err := os.WriteFile(golden, []byte(page), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		want, err := os.ReadFile(golden)
		if err != nil || page != string(want) {
			t.Errorf("%s: %v\n%s", name, err, page)
		}
		if strings.Contains(page, "](https://evil") || strings.Contains(page, "<b>") || strings.Contains(page, "a.person") {
			t.Errorf("%s: a name is markup, or a log line is in the ticket\n%s", name, page)
		}
		if out.ReportURL != "https://load.example.test"+out.ReportPath || !strings.HasPrefix(out.ReportPath, "/#/report/"+rcaHandoffRun+"?") {
			t.Errorf("%s: %q %q", name, out.ReportURL, out.ReportPath)
		}
		if !exemplars {
			continue
		}
		if len(out.Exemplars) != maxRCAHandoffExemplars || out.Exemplars[0].Success || out.ExemplarNote != "" {
			t.Fatalf("%q %+v", out.ExemplarNote, out.Exemplars)
		}
		for i, x := range out.Exemplars {
			if x.At.Before(*out.When.Onset) || x.At.After(*out.When.End) || x.TraceID == "" || len(x.Links) != 1 || !strings.Contains(x.Links[0].URL, x.TraceID) || i > 1 && x.DurationMs > out.Exemplars[i-1].DurationMs {
				t.Errorf("%+v", x)
			}
		}
	}
}

// The actions of a transaction inside the one that changed are its too.
func TestRCAHandoffOfANestedTransaction(t *testing.T) {
	a := rcaHandoffAssessment()
	inner := "transaction:Pay"
	a.Graph.Nodes = append(a.Graph.Nodes, rca.GraphNode{ID: inner, Kind: rca.NodeTransaction, Label: "Pay"})
	for i, edge := range a.Graph.Edges {
		if edge.Kind == rca.EdgeContains && strings.HasPrefix(edge.To, "action:") {
			a.Graph.Edges[i].From = inner
			a.Graph.Edges = append(a.Graph.Edges, rca.GraphEdge{Kind: rca.EdgeContains, From: edge.From, To: inner, Used: true},
				rca.GraphEdge{Kind: rca.EdgeContains, From: inner, To: edge.From, Used: true})
			break
		}
	}
	server, _, path := rcaHandoffServer(t, a, true, false)
	if out, _ := rcaHandoffOf(t, server, path); len(out.Exemplars) != maxRCAHandoffExemplars {
		t.Fatalf("%q", out.ExemplarNote)
	}
}

func TestRCAHandoffRedactsTraces(t *testing.T) {
	server, _, path := rcaHandoffServer(t, rcaHandoffAssessment(), true, true)
	out, page := rcaHandoffOf(t, server, path)
	if len(out.Exemplars) != maxRCAHandoffExemplars || !strings.Contains(out.ExemplarNote, "redacts run evidence") || strings.Contains(page, "traceId") {
		t.Fatalf("%q\n%s", out.ExemplarNote, page)
	}
	for _, x := range out.Exemplars {
		if x.TraceID != "" || len(x.Links) != 0 {
			t.Errorf("%+v", x)
		}
	}
}

func TestRCAHandoffWithoutPublicURLOrArchive(t *testing.T) {
	server, store, path := rcaHandoffServer(t, rcaHandoffAssessment(), true, false)
	for _, base := range []string{"", "load.example.test"} {
		t.Setenv("APEXLOAD_PUBLIC_URL", base)
		out, page := rcaHandoffOf(t, server, path)
		if out.ReportURL != "" || !strings.Contains(page, "public address is not configured") || !strings.Contains(page, "**Report path:** /\\#/report/") {
			t.Errorf("%q: %q\n%s", base, out.ReportURL, page)
		}
	}
	server.runner.mu.Lock()
	delete(server.runner.archives, rcaHandoffRun)
	server.runner.mu.Unlock()
	if err := store.DeleteRunArchive(rcaHandoffRun); err != nil {
		t.Fatal(err)
	}
	out, page := rcaHandoffOf(t, server, path)
	if len(out.Exemplars) != 0 || !strings.Contains(out.ExemplarNote, "no longer available") || !strings.Contains(page, "## Evidence") {
		t.Fatalf("%q\n%s", out.ExemplarNote, page)
	}
}

func TestRCAHandoffRequests(t *testing.T) {
	server, store, path := rcaHandoffServer(t, rcaHandoffAssessment(), false, false)
	for query, want := range map[string]int{"?format=pdf": http.StatusBadRequest, "?hypothesis=missing": http.StatusNotFound, "?hypothesis=h2&format=json": http.StatusOK} {
		if reply := timeslotRequest(t, server, http.MethodGet, path+query, nil); reply.Code != want {
			t.Errorf("%s: %d %s", query, reply.Code, reply.Body.String())
		}
	}
	queued, _, err := store.CreateRCAAnalysis(storage.DefaultProjectID, rcaHandoffRun, strings.Repeat("b", 64), []byte(`{}`), exemplarFixtureStart)
	if err != nil {
		t.Fatal(err)
	}
	if reply := timeslotRequest(t, server, http.MethodGet, "/api/v1/tests/"+rcaHandoffRun+"/archive/root-cause/analyses/"+queued.ID+"/handoff", nil); reply.Code != http.StatusConflict {
		t.Errorf("queued: %d", reply.Code)
	}
}

func TestRCASeriesPopulation(t *testing.T) {
	for id, want := range map[string]string{"transaction/a/b/p95_ms": "transaction a/b", "action/GET /cart/errors/timeout": "action GET /cart", "dependency/x/p95_ms": "", "transaction/x": ""} {
		population, name, ok := rcaSeriesPopulation(id)
		if got := strings.TrimSpace(population + " " + name); got != want || ok != (want != "") {
			t.Errorf("%s: %q", id, got)
		}
	}
}

func TestRCAHandoffURL(t *testing.T) {
	for raw, want := range map[string]string{"/#/report/x": "", "javascript:alert(1)": "", "https://a.example/x(y) z": "https://a.example/x%28y%29%20z"} {
		if got := rcaHandoffURL(raw); got != want {
			t.Errorf("%q: %q", raw, got)
		}
	}
}
