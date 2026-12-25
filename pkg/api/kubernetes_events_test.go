package api

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/kubeops"
	"github.com/jasonczech/apexload/pkg/monitorprovider"
	"github.com/jasonczech/apexload/pkg/rca"
	"github.com/jasonczech/apexload/pkg/rca/signatures"
	"github.com/jasonczech/apexload/pkg/storage"
)

// kubernetesEventObject is a core/v1 Event as an API server returns it.
func kubernetesEventObject(uid, reason, kind, name, message string, first, last time.Time) map[string]any {
	return map[string]any{
		"metadata": map[string]any{"uid": uid, "creationTimestamp": first.Format(time.RFC3339)}, "type": "Warning", "reason": reason, "message": message,
		"involvedObject": map[string]any{"kind": kind, "namespace": "shop", "name": name}, "source": map[string]any{"component": "kubelet", "host": "node-7"},
		"firstTimestamp": first.Format(time.RFC3339), "lastTimestamp": last.Format(time.RFC3339), "eventTime": nil,
	}
}

type fakeKubernetes struct {
	t     *testing.T
	pages map[string][][]map[string]any
	// answers replace a namespace's pages; their requests are not in paths.
	answers map[string]http.HandlerFunc
	paths   []string
	server  *httptest.Server
}

func newFakeKubernetes(t *testing.T) *fakeKubernetes {
	f := &fakeKubernetes{t: t, pages: map[string][][]map[string]any{}, answers: map[string]http.HandlerFunc{}}
	f.server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		namespace := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/v1/namespaces/"), "/")[0]
		if answer := f.answers[namespace]; answer != nil {
			answer(w, r)
			return
		}
		f.paths = append(f.paths, r.Method+" "+r.URL.Path)
		if r.Header.Get("Authorization") != "Bearer fixture-token" {
			w.WriteHeader(401)
			return
		}
		pages, ok := f.pages[namespace]
		if !ok {
			w.WriteHeader(403)
			_, _ = w.Write([]byte(`{"message":"secret-looking server text"}`))
			return
		}
		page := 0
		if token := r.URL.Query().Get("continue"); token != "" {
			_, _ = fmt.Sscanf(token, "p%d", &page)
		}
		metadata := map[string]any{}
		if page+1 < len(pages) {
			metadata["continue"] = fmt.Sprintf("p%d", page+1)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"metadata": metadata, "items": pages[page]})
	}))
	t.Cleanup(f.server.Close)
	return f
}

func apiKubernetesFixture(t *testing.T, fake *fakeKubernetes, namespaces ...string) (*Server, providerMonitorStore, storage.RunMonitorJob) {
	t.Helper()
	server, db := newTimeslotServer(t)
	if server.providerMonitoringCancel != nil {
		server.providerMonitoringCancel()
	}
	t.Setenv("APEXLOAD_RUN_MONITOR_PROJECTS", "proj-a")
	t.Setenv("APEXLOAD_MONITOR_SIGNING_SEED", "")
	ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: fake.server.Certificate().Raw})
	cluster := &storage.ClusterConnection{ID: "cluster-1", Name: "Shop", Kind: storage.ClusterKindGeneric, APIServerURL: fake.server.URL, Namespace: "load", CACertificatePEM: string(ca), TLSMode: kubeops.TLSModeCustomCA, AuthMode: storage.ClusterAuthStaticToken, StaticTokenCiphertext: "admin-token", StaticTokenWrappedKey: "wrapped"}
	if err := db.(storage.ClusterConnectionStore).CreateClusterConnection(cluster); err != nil {
		t.Fatal(err)
	}
	server.clusterStore = db.(storage.ClusterConnectionStore)
	server.runner.projectSecretStore = &devSecretStore{value: "fixture-token"}
	monitors := db.(providerMonitorStore)
	source := storage.MonitorSource{ID: "k8s", ProjectID: "proj-a", Name: "Shop cluster", Enabled: true, Pack: monitorprovider.PackKubernetes, ConnectionID: cluster.ID,
		Kubernetes: &storage.KubernetesSelection{ProjectID: "proj-a", Namespaces: namespaces, TokenSecretName: "shop-events-token"}}
	saved, err := monitors.SaveMonitorSource(source, 0)
	if err != nil || saved.ExecutorMode != "direct" || saved.IntervalSeconds != 60 {
		t.Fatal(saved, err)
	}
	start := time.Now().UTC().Add(-20 * time.Minute)
	record := &storage.TestRecord{ID: "k8s-run", ProjectID: "proj-a", Name: "Run", Status: "RUNNING", StartTime: start, StartedAt: &start, MonitorBindings: &storage.MonitorBindings{Sources: []storage.MonitorBinding{{SourceID: source.ID}}}}
	if err := db.SaveTest(record); err != nil {
		t.Fatal(err)
	}
	jobs, err := monitors.StartRunMonitors("proj-a", record.ID, "", start, time.Now().UTC().Add(time.Hour))
	if err != nil || len(jobs) != 1 || jobs[0].CoverageReason != "" {
		t.Fatal(jobs, err)
	}
	return server, monitors, jobs[0]
}

func kubernetesEvidence(t *testing.T, store providerMonitorStore, job storage.RunMonitorJob) map[string]monitorprovider.Diagnostic {
	t.Helper()
	page, err := loadCanonicalMonitorData(context.Background(), store, job.ProjectID, job.RunID, job.Source.ID, "diagnostic", "", 500)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]monitorprovider.Diagnostic{}
	for _, d := range page.Evidence {
		out[d.ID] = d
	}
	return out
}

func TestKubernetesEventsAreCollectedByReasonWithoutTheirMessages(t *testing.T) {
	fake := newFakeKubernetes(t)
	at := time.Now().UTC().Truncate(time.Second).Add(-10 * time.Minute)
	fake.pages["shop"] = [][]map[string]any{
		{
			kubernetesEventObject("u1", "Evicted", "Pod", "web-1", "password=hunter2", at, at),
			kubernetesEventObject("u2", "Pulled", "Pod", "web-1", "pulled", at, at),
			kubernetesEventObject("u3", "Evicted", "Pod", "old-1", "", at.Add(-time.Hour), at.Add(-time.Hour)),
		},
		{
			kubernetesEventObject("u4", "FailedScheduling", "Pod", "web-2", "0/3 nodes", at.Add(-time.Hour), at.Add(time.Minute)),
			kubernetesEventObject("u5", "ScalingReplicaSet", "Deployment", "web", "Scaled up replica set web-6d to 1", at, at),
			kubernetesEventObject("u6", "ScalingReplicaSet", "Deployment", "web", "Scaled down replica set web-5c to 0 from 1", at.Add(time.Minute), at.Add(time.Minute)),
			kubernetesEventObject("u7", "ScalingReplicaSet", "Deployment", "cart", "Scaled up replica set cart-77 to 4 from 2", at, at),
			kubernetesEventObject("u8", "TaintManagerEviction", "Pod", "web-3", "Cancelling deletion of Pod shop/web-3", at, at),
		},
	}
	s, store, job := apiKubernetesFixture(t, fake, "shop", "private")
	s.collectDirectKubernetes(context.Background(), job)
	got := kubernetesEvidence(t, store, job)
	var said []string
	for _, d := range got {
		said = append(said, d.Properties["event_type"]+" "+d.Summary)
	}
	slices.Sort(said)
	want := []string{"EVICTION Evicted: Pod shop/web-1", "ROLLOUT ScalingReplicaSet: Deployment shop/web", "ROLLOUT ScalingReplicaSet: Deployment shop/web", "SCALING ScalingReplicaSet: Deployment shop/cart", "SCHEDULING FailedScheduling: Pod shop/web-2"}
	if !slices.Equal(said, want) {
		t.Fatalf("got %q", said)
	}
	raw, _ := json.Marshal(got)
	if strings.Contains(string(raw), "hunter2") || strings.Contains(string(raw), "fixture-token") {
		t.Fatal("an event's message or the token was archived")
	}
	current, err := store.GetRunMonitorJob(job.ProjectID, job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if c := current.Coverage["events:shop"]; c.Status != "complete" || c.Evidence != 5 {
		t.Fatalf("%+v", c)
	}
	// One forbidden namespace is a gap of its own, in this project's words.
	if c := current.Coverage["events:private"]; c.Status != "unavailable" || c.Message != "the token may not list events in this namespace" || !current.QueryWatermark.IsZero() {
		t.Fatalf("%+v %v", c, current.QueryWatermark)
	}
	for _, path := range fake.paths {
		if path != "GET /api/v1/namespaces/shop/events" && path != "GET /api/v1/namespaces/private/events" {
			t.Fatalf("read %s", path)
		}
	}
	// Reading them again changes nothing.
	s.collectDirectKubernetes(context.Background(), *current)
	if again := kubernetesEvidence(t, store, job); len(again) != len(got) {
		t.Fatalf("%d events after a second poll", len(again))
	}
}

// A slow rollout is one from its first event, once its second says so.
func TestKubernetesSlowRolloutIsReadAgain(t *testing.T) {
	fake := newFakeKubernetes(t)
	now := time.Now().UTC().Truncate(time.Second)
	up := kubernetesEventObject("u1", "ScalingReplicaSet", "Deployment", "web", "Scaled up replica set web-6d to 1", now.Add(-9*time.Minute), now.Add(-9*time.Minute))
	fake.pages["shop"] = [][]map[string]any{{up}}
	s, store, job := apiKubernetesFixture(t, fake, "shop")
	s.collectDirectKubernetes(context.Background(), job)
	types := func() (out []string) {
		for _, d := range kubernetesEvidence(t, store, job) {
			out = append(out, d.Properties["event_type"])
		}
		return out
	}
	if got := types(); !slices.Equal(got, []string{"SCALING"}) {
		t.Fatal(got)
	}
	current, err := store.GetRunMonitorJob(job.ProjectID, job.ID)
	if err != nil {
		t.Fatal(err)
	}
	at := now.Add(-time.Minute)
	fake.pages["shop"] = [][]map[string]any{{up, kubernetesEventObject("u2", "ScalingReplicaSet", "Deployment", "web", "Scaled down replica set web-5c to 0 from 1", at, at)}}
	s.collectDirectKubernetes(context.Background(), *current)
	if got := types(); !slices.Equal(got, []string{"ROLLOUT", "ROLLOUT"}) {
		t.Fatal(got)
	}
}

func TestKubernetesEventsAreCappedPerRun(t *testing.T) {
	fake := newFakeKubernetes(t)
	at := time.Now().UTC().Truncate(time.Second).Add(-10 * time.Minute)
	pages := [][]map[string]any{{}, {}}
	for i := range storage.KubernetesMaxEventsPerRun + 40 {
		pages[i%2] = append(pages[i%2], kubernetesEventObject(fmt.Sprintf("u%d", i), "Evicted", "Pod", fmt.Sprintf("web-%d", i), "", at.Add(time.Duration(i)*time.Second/2), at.Add(time.Duration(i)*time.Second/2)))
	}
	fake.pages["shop"] = pages
	s, store, job := apiKubernetesFixture(t, fake, "shop")
	s.collectDirectKubernetes(context.Background(), job)
	if got := kubernetesEvidence(t, store, job); len(got) != storage.KubernetesMaxEventsPerRun {
		t.Fatalf("%d events kept", len(got))
	}
	current, _ := store.GetRunMonitorJob(job.ProjectID, job.ID)
	if !current.Coverage["retention"].Truncated {
		t.Fatalf("%+v", current.Coverage)
	}
	if !eventsSampled(runMonitorCoverageForJob(*current)) {
		t.Fatal("a capped source's events read as all there were")
	}
}

// The dial guard registered clusters have applies: in production, one on the
// controller's own loopback address is not contacted.
func TestKubernetesEventsKeepTheClusterDialGuard(t *testing.T) {
	fake := newFakeKubernetes(t)
	fake.pages["shop"] = [][]map[string]any{{}}
	s, _, job := apiKubernetesFixture(t, fake, "shop")
	t.Setenv("APEXLOAD_ENV", "production")
	_, coverage := s.readKubernetesEvents(context.Background(), job.Source, job.StartedAt, time.Now().UTC())
	if c := coverage["events:shop"]; c.Status != "unavailable" || len(fake.paths) != 0 {
		t.Fatalf("%+v %v", c, fake.paths)
	}
}

func TestKubernetesSourcesAreBounded(t *testing.T) {
	fake := newFakeKubernetes(t)
	_, store, job := apiKubernetesFixture(t, fake, "shop")
	many := []string{}
	for i := range storage.KubernetesMaxNamespaces + 1 {
		many = append(many, fmt.Sprintf("ns-%d", i))
	}
	for name, change := range map[string]func(*storage.MonitorSource){
		"no namespace":  func(m *storage.MonitorSource) { m.Kubernetes.Namespaces = nil },
		"wildcard":      func(m *storage.MonitorSource) { m.Kubernetes.Namespaces = []string{"*"} },
		"path":          func(m *storage.MonitorSource) { m.Kubernetes.Namespaces = []string{"../nodes"} },
		"too many":      func(m *storage.MonitorSource) { m.Kubernetes.Namespaces = many },
		"no token":      func(m *storage.MonitorSource) { m.Kubernetes.TokenSecretName = "" },
		"no cluster":    func(m *storage.MonitorSource) { m.ConnectionID = "cluster-9" },
		"collector":     func(m *storage.MonitorSource) { m.ExecutorMode, m.CollectorID = "collector", "agent" },
		"other project": func(m *storage.MonitorSource) { m.Kubernetes.ProjectID = "proj-b" },
	} {
		source := job.Source
		selection := *job.Source.Kubernetes
		source.ID, source.Kubernetes = "k8s-2", &selection
		change(&source)
		if _, err := store.SaveMonitorSource(source, 0); err == nil {
			t.Errorf("%s: saved", name)
		}
	}
}

// Events of a cluster are evidence of the causes they name, on the pod or node
// the graph knows, whatever namespace it shares with others.
func TestRCAKubernetesEventsMeasureTheirCauses(t *testing.T) {
	e := eventCollector(RunMonitorCoverage{SourceID: "k8s", Pack: monitorprovider.PackKubernetes})
	at := eventAt(1200)
	records := []kubeops.EventRecord{
		{UID: "a", Reason: "Evicted", Kind: "Pod", Name: "web-1", Host: "node-7", First: at, Last: at},
		{UID: "b", Reason: "NodeHasDiskPressure", Kind: "Node", Name: "node-7", First: at, Last: at},
		{UID: "c", Reason: "OOMKilling", Kind: "Node", Name: "node-7", First: at, Last: at},
		{UID: "d", Reason: "SuccessfulRescale", Kind: "HorizontalPodAutoscaler", Name: "web", First: at, Last: at},
	}
	for _, d := range kubernetesDiagnostics(records, "shop", eventAt(0), eventAt(3600)) {
		e.add("k8s", d)
	}
	series, _ := e.series(-1)
	got := seriesByID(series)
	for id, want := range map[string]struct{ measures, node string }{
		"event/k8s/shop/web-1/eviction":   {signatures.KindEviction, rca.InfrastructureNodeID(rca.InfraPod, "shop/web-1")},
		"event/k8s/node-7/node_condition": {signatures.KindNodeCondition, rca.InfrastructureNodeID(rca.InfraNode, "node-7")},
		"event/k8s/node-7/event":          {signatures.KindProviderEvent, rca.InfrastructureNodeID(rca.InfraNode, "node-7")},
		"event/k8s/shop/web/change_event": {signatures.KindProviderEvent, ""},
	} {
		s := got[id]
		if s.Measures != want.measures || want.node != "" && !slices.Contains(s.Nodes, want.node) {
			t.Errorf("%s: %+v", id, s)
		}
		if len(s.Records) != 1 || s.Records[0].Ref.Title == "" {
			t.Errorf("%s cites %+v", id, s.Records)
		}
	}
}
