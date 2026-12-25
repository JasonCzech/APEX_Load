package api

import (
	"context"
	"encoding/pem"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/kubeops"
	"github.com/jasonczech/apexload/pkg/monitorprovider"
	"github.com/jasonczech/apexload/pkg/rca"
	"github.com/jasonczech/apexload/pkg/storage"
)

// clusterAsOf is a registration last changed at a time of the test's choosing.
type clusterAsOf struct {
	storage.ClusterConnectionStore
	at time.Time
}

func (c clusterAsOf) GetClusterConnection(id string) (*storage.ClusterConnection, error) {
	connection, err := c.ClusterConnectionStore.GetClusterConnection(id)
	if connection != nil {
		connection.UpdatedAt = c.at
	}
	return connection, err
}

func enrichmentPlanAround(times ...time.Time) rcaEnrichmentPlan {
	plan := rcaEnrichmentPlan{Of: "first"}
	for _, at := range times {
		plan.Windows = append(plan.Windows, rcaEnrichmentWindow{From: at.Add(-time.Minute), To: at.Add(time.Minute)})
	}
	return plan
}

func endedKubernetesFixture(t *testing.T, fake *fakeKubernetes, namespaces ...string) (*Server, storage.RunMonitorJob) {
	t.Helper()
	server, _, job := apiKubernetesFixture(t, fake, namespaces...)
	ended := time.Now().UTC()
	job.LoadEndedAt = &ended
	return server, job
}

// An event that live polling missed is found by the enriched analysis, which
// is the only one that asks the cluster.
func TestRCAEnrichmentReadsKubernetesEvents(t *testing.T) {
	t.Setenv("APEXLOAD_RCA_V2_PROJECTS", storage.DefaultProjectID)
	fake := newFakeKubernetes(t)
	fake.pages["shop"] = [][]map[string]any{{
		kubernetesEventObject("old", "Pulled", "Pod", "web-0", "", eventAt(-600), eventAt(-600)),
		kubernetesEventObject("u1", "Evicted", "Pod", "payments-1", "password=hunter2", eventAt(199), eventAt(199)),
		kubernetesEventObject("u2", "Evicted", "Pod", "payments-2", "", eventAt(-300), eventAt(-300)),
	}}
	server, store := baselineTestServer(t)
	record := checkoutArchiveFixture(t, server, store, "rca-run", checkoutSteps(900))
	ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: fake.server.Certificate().Raw})
	if err := store.CreateClusterConnection(&storage.ClusterConnection{ID: "cluster-1", Name: "Shop", Kind: storage.ClusterKindGeneric, APIServerURL: fake.server.URL, Namespace: "load", CACertificatePEM: string(ca), TLSMode: kubeops.TLSModeCustomCA, AuthMode: storage.ClusterAuthStaticToken, StaticTokenCiphertext: "admin-token", StaticTokenWrappedKey: "wrapped"}); err != nil {
		t.Fatal(err)
	}
	server.clusterStore = clusterAsOf{store, eventAt(-3600)}
	server.runner.projectSecretStore = &devSecretStore{value: "fixture-token"}
	if _, err := store.SaveMonitorSource(storage.MonitorSource{ID: "k8s", ProjectID: storage.DefaultProjectID, Name: "Shop cluster", Enabled: true, Pack: monitorprovider.PackKubernetes, ConnectionID: "cluster-1",
		Kubernetes: &storage.KubernetesSelection{ProjectID: storage.DefaultProjectID, Namespaces: []string{"shop"}, TokenSecretName: "shop-events-token"}}, 0); err != nil {
		t.Fatal(err)
	}
	run, err := store.GetTest("rca-run")
	if err != nil {
		t.Fatal(err)
	}
	run.MonitorBindings = &storage.MonitorBindings{Sources: []storage.MonitorBinding{{SourceID: "k8s"}}}
	if err := store.SaveTest(run); err != nil {
		t.Fatal(err)
	}
	if jobs, err := store.StartRunMonitors(storage.DefaultProjectID, "rca-run", "", exemplarFixtureStart, exemplarFixtureStart.Add(time.Hour)); err != nil || len(jobs) != 1 {
		t.Fatal(jobs, err)
	}
	writeArchiveSidecar(t, record, "monitor_diagnostics.v1.jsonl", []RunMonitorDiagnostic{}, func(m *RunArchiveManifest) {
		m.MonitorCoverage = []RunMonitorCoverage{{SourceID: "k8s", Pack: monitorprovider.PackKubernetes}}
	})
	first := decodeRCAResponse(t, timeslotRequest(t, server, "POST", rcaEnrichPath+"/analyses", map[string]any{"enrich": true}).Body.Bytes())
	if !runRCA(t, server) || len(fake.paths) != 0 {
		t.Fatalf("requests during the first analysis: %v", fake.paths)
	}
	if !runRCA(t, server) || runRCA(t, server) {
		t.Fatal("one enriched analysis, and no more")
	}
	analysis, payload := latestRCA(t, store)
	if analysis.ID == first.AnalysisID || len(fake.paths) != 1 || rcaLimitation(payload.Assessment, limitationEnrichmentPartial) || rcaLimitation(payload.Assessment, limitationEnrichmentUnavailable) {
		t.Fatalf("%v %+v", fake.paths, payload.Assessment.Limitations)
	}
	if row := rcaCoverageRow(payload.Assessment, "enrichment"); row == nil || row.Status != rca.CoverageComplete || !strings.Contains(row.Detail, "1 diagnostics") {
		t.Fatalf("%+v", row)
	}
	if !slices.ContainsFunc(payload.Assessment.Anomalies, func(a rca.Anomaly) bool { return a.Series == "event/k8s/shop/payments-1/eviction" }) {
		t.Fatalf("no eviction in %+v", payload.Assessment.Anomalies)
	}
	if strings.Contains(string(analysis.Payload), "hunter2") {
		t.Fatal("an event's message was kept")
	}
}

// A cluster is listed once for every window, each of which takes the events of
// its own time, and what the archive has counts once.
func TestRCAEnrichmentListsAClusterOnce(t *testing.T) {
	fake := newFakeKubernetes(t)
	now := time.Now().UTC().Truncate(time.Second)
	a, between, b := now.Add(-15*time.Minute), now.Add(-10*time.Minute), now.Add(-5*time.Minute)
	fake.pages["shop"] = [][]map[string]any{
		{kubernetesEventObject("u1", "Evicted", "Pod", "web-1", "", a, a), kubernetesEventObject("u2", "Evicted", "Pod", "web-2", "", between, between)},
		{kubernetesEventObject("u3", "NodeNotReady", "Pod", "web-3", "", b, b)},
	}
	s, job := endedKubernetesFixture(t, fake, "shop", "private")
	got := s.pullRCAEnrichment(context.Background(), "second", enrichmentPlanAround(a, b), []storage.RunMonitorJob{job})
	var ids []string
	for _, d := range got.Diagnostics {
		ids = append(ids, strings.Split(d.Diagnostic.ID, "@")[0])
	}
	// Two pages, and the forbidden namespace, which is asked twice.
	if !slices.Equal(ids, []string{"u1", "u3"}) || len(fake.paths) != 4 || got.Calls != len(fake.paths) || got.Stopped != "" {
		t.Fatalf("%v after %d requests, %d counted: %+v", ids, len(fake.paths), got.Calls, got.Sources)
	}
	if source := got.Sources[0]; source.State != enrichmentPartial || source.Reason != "namespace private: the token may not list events in this namespace" {
		t.Fatalf("%+v", source)
	}
	live, _ := s.readKubernetesEvents(context.Background(), job.Source, job.StartedAt, now)
	if len(live) != 3 || live[0].ID != got.Diagnostics[0].Diagnostic.ID {
		t.Fatalf("live %+v", live)
	}
}

func TestRCAEnrichmentKubernetesFailures(t *testing.T) {
	at := time.Now().UTC().Add(-10 * time.Minute)
	pull := func(t *testing.T, s *Server, job storage.RunMonitorJob, times ...time.Time) *rcaEnrichment {
		t.Helper()
		got := s.pullRCAEnrichment(context.Background(), "second", enrichmentPlanAround(times...), []storage.RunMonitorJob{job})
		if len(got.Sources) != 1 {
			t.Fatalf("%+v", got)
		}
		return got
	}
	t.Run("a namespace without events in a window is no failure of the others", func(t *testing.T) {
		fake := newFakeKubernetes(t)
		later := at.Add(5 * time.Minute)
		fake.pages["shop"] = [][]map[string]any{{kubernetesEventObject("u1", "Evicted", "Pod", "web-1", "", later, later)}}
		s, job := endedKubernetesFixture(t, fake, "private", "shop")
		if got := pull(t, s, job, at, later); got.Sources[0].State != enrichmentPartial || len(got.Diagnostics) != 1 {
			t.Fatalf("%+v", got)
		}
	})
	t.Run("nothing could be read", func(t *testing.T) {
		fake := newFakeKubernetes(t)
		s, job := endedKubernetesFixture(t, fake, "private")
		if got := pull(t, s, job, at, at.Add(5*time.Minute)); got.Sources[0].State != enrichmentUnavailable || !strings.Contains(got.Sources[0].Reason, "may not list events") || got.Calls != 2 || strings.Contains(got.Sources[0].Reason, "secret-looking") {
			t.Fatalf("%+v", got)
		}
	})
	t.Run("an unreachable cluster is tried once", func(t *testing.T) {
		fake := newFakeKubernetes(t)
		s, job := endedKubernetesFixture(t, fake, "shop", "cart", "stock")
		fake.server.Close()
		if got := pull(t, s, job, at); got.Sources[0].State != enrichmentUnavailable || got.Calls != 1 {
			t.Fatalf("%+v", got)
		}
	})
	t.Run("the registration changed after the run", func(t *testing.T) {
		fake := newFakeKubernetes(t)
		fake.pages["shop"] = [][]map[string]any{{}}
		s, job := endedKubernetesFixture(t, fake, "shop")
		s.clusterStore = clusterAsOf{s.clusterStore, job.LoadEndedAt.Add(time.Second)}
		if got := pull(t, s, job, at); got.Sources[0].State != enrichmentUnavailable || got.Calls != 0 || len(fake.paths) != 0 {
			t.Fatalf("%+v", got)
		}
	})
	t.Run("times the cluster may have forgotten", func(t *testing.T) {
		fake := newFakeKubernetes(t)
		fake.pages["shop"] = [][]map[string]any{{kubernetesEventObject("u1", "Evicted", "Pod", "web-1", "", at, at)}}
		s, job := endedKubernetesFixture(t, fake, "shop")
		job.StartedAt = at.Add(-5 * time.Hour)
		long := at.Add(-3 * time.Hour)
		if got := pull(t, s, job, long); got.Sources[0].State != enrichmentPartial || !strings.Contains(got.Sources[0].Reason, "about an hour") {
			t.Fatalf("%+v", got)
		}
		// One that holds an older event has not forgotten.
		old := long.Add(-time.Hour)
		fake.pages["shop"][0] = append(fake.pages["shop"][0], kubernetesEventObject("u2", "Pulled", "Pod", "web-2", "", old, old))
		if got := pull(t, s, job, long); got.Sources[0].State != enrichmentComplete {
			t.Fatalf("%+v", got)
		}
	})
}

// Clusters may take only part of the requests, however many namespaces and
// pages they have.
func TestRCAEnrichmentLeavesRequestsForOtherProviders(t *testing.T) {
	fake := newFakeKubernetes(t)
	at := time.Now().UTC().Truncate(time.Second).Add(-10 * time.Minute)
	var namespaces []string
	for i := range 20 {
		name := fmt.Sprintf("shop-%02d", i)
		namespaces = append(namespaces, name)
		fake.pages[name] = [][]map[string]any{{kubernetesEventObject("u-"+name, "Evicted", "Pod", "web-1", "", at, at)}}
	}
	s, job := endedKubernetesFixture(t, fake, namespaces...)
	other := job
	other.Source.ID = "k8s-2"
	got := s.pullRCAEnrichment(context.Background(), "second", enrichmentPlanAround(at), []storage.RunMonitorJob{job, other})
	if len(fake.paths) != kubernetesEnrichmentCalls || got.Calls != kubernetesEnrichmentCalls || got.Stopped != "" || len(got.Diagnostics) != kubernetesEnrichmentCalls {
		t.Fatalf("%d requests, %+v", len(fake.paths), got)
	}
	if got.Sources[0].State != enrichmentPartial || !strings.Contains(got.Sources[0].Reason, errKubernetesCalls.Error()) || got.Sources[1].State != enrichmentUnavailable {
		t.Fatalf("%+v", got.Sources)
	}
}
