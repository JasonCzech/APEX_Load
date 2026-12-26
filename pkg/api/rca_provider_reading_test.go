package api

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/analysis"
	"github.com/jasonczech/apexload/pkg/dynatrace"
	"github.com/jasonczech/apexload/pkg/monitorprovider"
	"github.com/jasonczech/apexload/pkg/rca"
	"github.com/jasonczech/apexload/pkg/storage"
)

// A subscription's backlog belongs to its consumer, which the run reached
// under the subscription's path, and not to who publishes to its topic.
func TestRCABrokerSubscriptionBelongsToItsConsumer(t *testing.T) {
	bus := brokerPolls("bus-1", analysis.ManagementKindServiceBus, 60, func(int) []analysis.MessagingManagementRow {
		row := serviceBusRow("", 40, 0)
		row.Entity.ServiceBus = &analysis.ServiceBusManagementEntity{Topic: "orders", Subscription: "billing"}
		return []analysis.MessagingManagementRow{row}
	})
	consumer, publisher := messagingRow("Consume", "jms_topic", "orders/subscriptions/billing"), messagingRow("Publish", "jms_topic", "orders")
	series, limitations := readBrokers(t, bus, -1, consumer, publisher)
	if s, ok := series["dependency/jms_topic:orders/subscriptions/billing/broker/billing/depth"]; !ok || strings.Contains(limitationCodes(limitations), limitationBrokerEntityUnmatched) {
		t.Fatalf("%+v %+v %+v", s, series, limitations)
	}
	for id, s := range series {
		for _, node := range s.Nodes {
			if node == rca.DependencyNodeID("jms_topic:orders") {
				t.Errorf("%s is the publisher's", id)
			}
		}
	}
	// With no consumer of its own, the topic is all there is to go by.
	if series, _ := readBrokers(t, bus, -1, publisher); series["dependency/jms_topic:orders/broker/billing/depth"].ID == "" {
		t.Fatalf("%+v", series)
	}
}

// Identical labels on two Prometheus servers are two alerts, and on one server
// read by two sources one.
func TestRCAAlertsOfTwoPrometheusServersAreApart(t *testing.T) {
	read := func(east, west string) int {
		e := eventCollector(RunMonitorCoverage{SourceID: "prom-east", ConnectionID: east}, RunMonitorCoverage{SourceID: "prom-west", ConnectionID: west})
		for _, source := range []string{"prom-east", "prom-west"} {
			e.add(source, monitorprovider.Diagnostic{ID: "alert-1", Provider: monitorprovider.ProviderPrometheus, Kind: "alert", Status: "firing", Summary: "HighErrorRate", TimestampUTC: eventAt(1500),
				EntityIDs: map[string]string{"service": "checkout"}, Properties: map[string]string{"active_at": eventAt(1200).Format(time.RFC3339Nano)}})
		}
		return len(e.rare)
	}
	if apart, one := read("east", "west"), read("east", "east"); apart != 2 || one != 1 {
		t.Fatalf("%d of two servers, %d of one", apart, one)
	}
}

// A namespace read in part or refused leaves the counts lower bounds even when
// nothing of it was kept, and so does evidence dropped at the retention cap.
func TestRCAEventsNotReadAreSaidToBeSampled(t *testing.T) {
	for name, c := range map[string]struct {
		coverage RunMonitorCoverage
		says     string
	}{
		"truncated namespace": {RunMonitorCoverage{Pack: monitorprovider.PackKubernetes, ProviderCoverage: map[string]monitorprovider.Coverage{"events:shop": {Status: "partial", Truncated: true}, "events:load": {Status: "complete"}}}, "k (namespaces not read in full: shop)"},
		"refused namespace":   {RunMonitorCoverage{Pack: monitorprovider.PackKubernetes, ProviderCoverage: map[string]monitorprovider.Coverage{"events:shop": {Status: "unavailable"}}}, "shop"},
		"read whole":          {RunMonitorCoverage{Pack: monitorprovider.PackKubernetes, ProviderCoverage: map[string]monitorprovider.Coverage{"events:shop": {Status: "complete"}}}, ""},
		"dropped logs":        {RunMonitorCoverage{Pack: "dynatrace", ProviderCoverage: map[string]monitorprovider.Coverage{"retention": {Status: "partial", Truncated: true, Reason: storage.RetentionReasonEvidence}}}, "k"},
		"dropped series":      {RunMonitorCoverage{Pack: "dynatrace", ProviderCoverage: map[string]monitorprovider.Coverage{"retention": {Status: "partial", Truncated: true}}}, ""},
	} {
		c.coverage.SourceID = "k"
		_, limitations := eventCollector(c.coverage).series(-1)
		if said := len(limitations) == 1 && limitations[0].Code == limitationProviderEventSample && strings.Contains(limitations[0].Detail, c.says); said != (c.says != "") || c.says == "" && len(limitations) > 0 {
			t.Errorf("%s: %+v", name, limitations)
		}
	}
}

// A source is asked about from long enough before the window to tell a routine
// event from a new one, also where the run collected its events: one that live
// polling missed is new to the analysis.
func TestRCAEnrichmentAsksForTheHabitOfAWindow(t *testing.T) {
	asked := map[string]string{}
	server, _, job := enrichmentServer(t, dynatraceRoundTripFunc(func(r *http.Request) (*http.Response, error) {
		asked[r.URL.Path] = r.URL.Query().Get("from")
		return dynatraceReply(200, `{"problems":[],"events":[],"entities":[]}`)
	}))
	plan := rcaEnrichmentPlan{Of: "first", Windows: []rcaEnrichmentWindow{{From: eventAt(1200), To: eventAt(1500)}}}
	for name, c := range map[string]struct {
		selection dynatrace.Selection
		from      float64
	}{
		"collected":    {*job.Source.Dynatrace, 300},
		"metrics only": {dynatrace.Selection{ProjectID: job.ProjectID, EntitySelector: `type("SERVICE")`}, 300},
	} {
		job.Source.Dynatrace = &c.selection
		server.pullRCAEnrichment(context.Background(), "second", plan, []storage.RunMonitorJob{job})
		if want := eventAt(c.from).UTC().Format(time.RFC3339Nano); asked["/api/v2/events"] != want {
			t.Errorf("%s: asked from %s, want %s", name, asked["/api/v2/events"], want)
		}
	}
}

// One event object that keeps repeating leaves room for the others.
func TestKubernetesRepeatsLeaveRoomForOtherEvents(t *testing.T) {
	fake := newFakeKubernetes(t)
	at := time.Now().UTC().Truncate(time.Second).Add(-15 * time.Minute)
	s, store, job := apiKubernetesFixture(t, fake, "shop")
	page := func(first, last time.Time, n int, reason, uid string) []map[string]any {
		var out []map[string]any
		for i := range n {
			out = append(out, kubernetesEventObject(fmt.Sprintf("%s%d", uid, i), reason, "Pod", fmt.Sprintf("%s-%d", uid, i), "", first, last))
		}
		return out
	}
	const objects = 100
	for poll := range 6 {
		fake.pages["shop"] = [][]map[string]any{page(at, at.Add(time.Duration(poll+1)*time.Minute), objects, "FailedScheduling", "pending")}
		current, err := store.GetRunMonitorJob(job.ProjectID, job.ID)
		if err != nil {
			t.Fatal(err)
		}
		s.collectDirectKubernetes(context.Background(), *current)
	}
	if got := len(kubernetesEvidence(t, store, job)); got != storage.KubernetesMaxRepeatsPerRun {
		t.Fatalf("%d events kept of the repeats", got)
	}
	evicted := at.Add(8 * time.Minute)
	fake.pages["shop"] = [][]map[string]any{page(evicted, evicted, 5, "Evicted", "web")}
	current, _ := store.GetRunMonitorJob(job.ProjectID, job.ID)
	s.collectDirectKubernetes(context.Background(), *current)
	if got := len(kubernetesEvidence(t, store, job)); got != storage.KubernetesMaxRepeatsPerRun+5 {
		t.Fatalf("%d events kept", got)
	}
	if current, _ = store.GetRunMonitorJob(job.ProjectID, job.ID); !eventsSampled(runMonitorCoverageForJob(*current)) {
		t.Fatal("dropped repeats are not said")
	}
}
