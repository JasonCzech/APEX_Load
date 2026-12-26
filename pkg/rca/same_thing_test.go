package rca

import (
	"fmt"
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/rca/signatures"
)

// Every combination of what decides: how much the labels may differ for two
// series still to measure one thing; never where that is -1.
func TestOneThingByEveryCombination(t *testing.T) {
	const never = difference(-1)
	type row struct {
		place             place
		shared, oneSource bool
	}
	rows := map[row]difference{
		{noPlace, false, false}:      never,
		{noPlace, false, true}:       never,
		{noPlace, true, false}:       never,
		{noPlace, true, true}:        never,
		{sourcePlace, false, false}:  never,
		{sourcePlace, false, true}:   noDifference,
		{sourcePlace, true, false}:   never,
		{sourcePlace, true, true}:    noDifference,
		{severalPlace, false, false}: noDifference,
		{severalPlace, false, true}:  noDifference,
		{severalPlace, true, false}:  never,
		{severalPlace, true, true}:   noDifference,
		{onePlace, false, false}:     scraperDiffers,
		{onePlace, false, true}:      scraperDiffers,
		{onePlace, true, false}:      never,
		{onePlace, true, true}:       noDifference,
	}
	for p := noPlace; p <= onePlace; p++ {
		for i := range 4 {
			r := row{p, i&1 != 0, i&2 != 0}
			tolerated, listed := rows[r]
			if !listed {
				t.Fatalf("%+v is not listed", r)
			}
			for labels := noDifference; labels <= measuredDiffers; labels++ {
				l := likeness{place: p, shared: r.shared, oneSource: r.oneSource, labels: labels}
				if want := labels <= tolerated; l.one() != want {
					t.Errorf("%+v: not %v", l, want)
				}
				if l.apart = true; l.one() {
					t.Errorf("%+v: one thing", l)
				}
			}
		}
	}
}

// labels reads "key=value key=value".
func labels(s string) map[string]string {
	out := map[string]string{}
	for _, pair := range strings.Fields(s) {
		key, value, _ := strings.Cut(pair, "=")
		out[key] = value
	}
	return out
}

func TestSameThingReadsNodesAndLabels(t *testing.T) {
	const (
		exporter = "pod:mon/exp-1"
		db0      = "pod:shop/db-0"
		bare     = "pod:db-0"
		workload = "workload:shop/db"
		host     = "infrastructure:host:db1"
		service  = "service:db"
		entity1  = "entity:dynatrace:K8S_POD-1"
		entity2  = "entity:dynatrace:K8S_POD-2"
	)
	for name, c := range map[string]struct {
		nodes, others   string
		labels, against string
		// measured are pods seen besides; shared are names of two clusters.
		measured, shared string
		twoSources       bool
		one              bool
	}{
		// One pod or workload, several measured things.
		"two targets of one exporter":          {nodes: exporter, others: exporter, labels: "instance=orders:3306", against: "instance=billing:3306"},
		"one target of one exporter":           {nodes: exporter, others: exporter, labels: "instance=orders:3306", against: "instance=orders:3306", one: true},
		"two targets and ports, one job":       {nodes: exporter, others: exporter, labels: "job=db instance=orders:3306", against: "job=db instance=billing:3307"},
		"two targets without ports":            {nodes: exporter, others: exporter, labels: "instance=orders", against: "instance=billing"},
		"two targets the exporter reported":    {nodes: exporter, others: exporter, labels: "instance=exp:9104 exported_instance=orders:3306", against: "instance=exp:9104 exported_instance=billing:3306"},
		"two logical databases":                {nodes: db0, others: db0, labels: "datname=orders", against: "datname=billing"},
		"two schemas":                          {nodes: db0, others: db0, labels: "schema=orders", against: "schema=billing"},
		"two containers":                       {nodes: db0, others: db0, labels: "container=app", against: "container=proxy"},
		"two cloud databases":                  {nodes: exporter, others: exporter, labels: "dbinstance_identifier=orders", against: "dbinstance_identifier=billing"},
		"two containers of a workload":         {nodes: workload, others: workload, labels: "container=app", against: "container=proxy"},
		"a schema only one names":              {nodes: db0, others: db0, labels: "schema=orders", one: true},
		"two parts":                            {nodes: db0, others: db0, labels: "mode=user statistic=avg", against: "mode=system statistic=max", one: true},
		"two parts on a host":                  {nodes: host, others: host, labels: "mode=user", against: "mode=system", one: true},
		"two exporters of a pod":               {nodes: db0, others: db0, labels: "job=mysql instance=10.0.0.1:9104 service=a node=n1", against: "job=kubelet instance=n1:10250 service=b node=n2", one: true},
		"two ports of a pod, one job":          {nodes: db0, others: db0, labels: "job=pods instance=10.0.0.1:9104", against: "job=pods instance=10.0.0.1:9187", one: true},
		"a job the target reported":            {nodes: db0, others: db0, labels: "job=push exported_job=orders", against: "job=push exported_job=billing"},
		"the exporter of the same target":      {nodes: db0, others: db0, labels: "pod=exp-1 exported_pod=db-0", against: "pod=exp-2 exported_pod=db-0", one: true},
		"two replicas of a workload":           {nodes: workload, others: workload, labels: "instance=10.0.0.1:9187", against: "instance=10.0.0.2:9187"},
		"two nodes of a workload":              {nodes: workload, others: workload, labels: "node=n1", against: "node=n2"},
		"two ports of a workload":              {nodes: workload, others: workload, labels: "instance=10.0.0.1:9187", against: "instance=10.0.0.1:9104", one: true},
		"two workloads behind a service":       {nodes: workload + " " + service, others: "workload:shop/cache " + service},
		"two workload entities on a host":      {nodes: "entity:dynatrace:CLOUD_APPLICATION-1 " + host, others: "entity:dynatrace:CLOUD_APPLICATION-2 " + host},
		"a workload is no pod of its name":     {nodes: "workload:shop/db-0", others: bare},
		"a pod on a host, and only the host":   {nodes: db0 + " " + host, others: host, one: true},
		"something named, and nothing":         {nodes: db0},
		"nothing named, one source":            {one: true},
		"nothing named, two sources":           {twoSources: true},
		"nothing named, a label that differs":  {labels: "job=a", against: "job=b"},
		"a host, two exporters":                {nodes: host, others: host, labels: "instance=db1:9104", against: "instance=db1:9187"},
		"an entity and a name of the same pod": {nodes: entity1 + " " + workload, others: db0 + " " + workload, one: true},

		// Provider entities stand before names.
		"two entities of one name":            {nodes: entity1 + " " + bare, others: entity2 + " " + bare},
		"two entities of one qualified name":  {nodes: entity1 + " " + db0, others: entity2 + " " + db0},
		"one entity, a name of several":       {nodes: entity1 + " " + bare, others: entity1 + " " + bare, measured: "shop/db-0 test/db-0", twoSources: true, one: true},
		"one entity, the namespace once":      {nodes: entity1 + " " + db0, others: entity1 + " " + bare, measured: "test/db-0", one: true},
		"one entity's name, without entities": {nodes: entity1 + " " + db0, others: db0, one: true},

		// A name without its namespace.
		"a name of several namespaces, two exporters": {nodes: bare, others: bare, labels: "instance=10.0.0.1:9187", against: "instance=10.0.0.2:9104", measured: "shop/db-0 test/db-0"},
		"a name of several namespaces, two sources":   {nodes: bare, others: bare, measured: "shop/db-0 test/db-0", twoSources: true},
		"a name of several namespaces, no difference": {nodes: bare, others: bare, measured: "shop/db-0 test/db-0", one: true},
		"a name of one namespace, two exporters":      {nodes: bare, others: bare, labels: "instance=10.0.0.1:9187", against: "instance=10.0.0.1:9104", measured: "shop/db-0", one: true},
		"perhaps another namespace's, one service":    {nodes: db0 + " " + service, others: bare + " " + service, measured: "test/db-0"},
		"no other namespace's, one service":           {nodes: db0 + " " + service, others: bare + " " + service, one: true},
		"several namespaces', two sources, a service": {nodes: bare + " " + service, others: bare + " " + service, measured: "shop/db-0 test/db-0", twoSources: true},

		// Clusters, whatever their labels are called.
		"two clusters, one shared pod":           {nodes: db0, others: db0, labels: "cluster=east", against: "k8s_cluster=west", shared: db0},
		"two clusters, one shared host":          {nodes: host, others: host, labels: "cluster=east", against: "k8s_cluster_name=west", shared: host},
		"two clusters, one service":              {nodes: db0 + " " + service, others: bare + " " + service, labels: "cluster=east", against: "k8s_cluster=west"},
		"two clusters, nothing named":            {labels: "cluster=east", against: "k8s_cluster=west"},
		"one cluster, two keys, nothing named":   {labels: "cluster=east", against: "k8s_cluster=east", one: true},
		"two environments":                       {nodes: host, others: host, labels: "env=prod", against: "deployment.environment=test"},
		"two clusters the targets reported":      {nodes: db0, others: bare, labels: "cluster=central exported_cluster=east", against: "cluster=central exported_cluster=west"},
		"two reported under another key":         {nodes: db0, others: db0, labels: "cluster=central exported_k8s_cluster=east", against: "cluster=central exported_k8s_cluster=west"},
		"two under a second key":                 {nodes: db0, others: db0, labels: "cluster=central k8s_cluster=east", against: "cluster=central k8s_cluster=west"},
		"one cluster, once reported":             {nodes: db0, others: bare, labels: "cluster=east", against: "cluster=central exported_cluster=east", one: true},
		"one cluster, once reported, a host":     {nodes: host, others: host, labels: "cluster=east", against: "cluster=central exported_cluster=east", one: true},
		"a shared pod of one cluster, exporters": {nodes: db0, others: db0, labels: "cluster=east instance=10.0.0.1:9187", against: "cluster=east instance=n1:10250", shared: db0, one: true},
		"a shared pod of one cluster, sources":   {nodes: db0, others: db0, labels: "cluster=east", against: "k8s_cluster=east", shared: db0, twoSources: true, one: true},
		"a shared pod of one environment":        {nodes: db0, others: db0, labels: "env=prod", against: "env=prod", shared: db0, twoSources: true},
		"a shared pod, one cluster not known":    {nodes: db0, others: db0, labels: "cluster=east", shared: db0, twoSources: true},
		"a shared host of one cluster, sources":  {nodes: host, others: host, labels: "cluster=east", against: "cluster=east", shared: host, twoSources: true},
	} {
		infrastructure := map[string][]string{InfraPod: strings.Fields(c.measured)}
		for _, id := range strings.Fields(c.nodes + " " + c.others) {
			if kind, value, ok := infrastructureNode(id); ok {
				infrastructure[kind] = append(infrastructure[kind], value)
			}
		}
		graph, _ := BuildGraph(GraphInput{Observations: []GraphObservation{{SourceID: "prom", Provider: "prometheus", Infrastructure: infrastructure}}, SharedNames: strings.Fields(c.shared)}, nil)
		a := Series{Nodes: strings.Fields(c.nodes), Measured: &Measured{Source: "prom", Dimensions: labels(c.labels)}}
		b := Series{Nodes: strings.Fields(c.others), Measured: &Measured{Source: "prom", Dimensions: labels(c.against)}}
		if c.twoSources {
			b.Measured.Source = "other"
		}
		if sameThing(a, b, graph) != c.one || sameThing(b, a, graph) != c.one {
			t.Errorf("%s: not %v", name, c.one)
		}
	}
}

// One exporter's pod measured two databases: the other's waits say nothing.
func TestWaitsOfAnotherTargetOfTheExporterSayNothing(t *testing.T) {
	for _, to := range []float64{0, 0.9} {
		preset := func(kind, unit string, from, to float64, instance string) Series {
			s := presetSeries(kind, unit, "exp", 0, from, to, 45)
			s.Nodes = []string{InfrastructureNodeID(InfraPod, "mon/exp-1")}
			s.Measured = &Measured{Source: "prom", Dimensions: map[string]string{"namespace": "mon", "pod": "exp-1", "instance": instance}}
			return s
		}
		h, v := judgePresets(t, "slow_query", preset(signatures.KindDBQueryTime, "ms", 4, 50, "orders:3306"), preset(signatures.KindDBWait, "seconds/s", 0, to, "billing:3306"))
		if reasons := strings.Join(v.Reasons, "; "); confidenceOf(h) != ConfidenceMedium || !strings.Contains(reasons, "waits were not measured") || strings.Contains(reasons, "rose too") {
			t.Errorf("waits to %v: %q %q", to, confidenceOf(h), reasons)
		}
	}
}

// Another container's CPU says nothing of a throttled one's.
func TestThrottlingIsNotJudgedByAnotherContainersCPU(t *testing.T) {
	for container, reasons := range map[string]int{"app": 1, "proxy": 0} {
		preset := func(kind string, from, to float64, at int, container string) Series {
			s := presetSeries(kind, "%", "payments-0", 100, from, to, at)
			s.Nodes = []string{InfrastructureNodeID(InfraPod, "shop/payments-0")}
			s.Measured = &Measured{Source: "prom", Dimensions: map[string]string{"container": container}}
			return s
		}
		if _, v := judgePresets(t, "cpu_throttling", preset(signatures.KindCPUThrottle, 1, 60, 45, "app"), preset(signatures.KindCPU, 50, 10, 65, container)); len(v.Reasons) != reasons {
			t.Errorf("%s: %+v", container, v)
		}
	}
}

func TestNameScopesPreferWhatTheTargetReported(t *testing.T) {
	for given, want := range map[string]string{
		"cluster=east":                                   "map[cluster:east]",
		"cluster=central exported_cluster=east":          "map[cluster:east]",
		"cluster=central exported_cluster=west":          "map[cluster:west]",
		"cluster=a exported_k8s_cluster=west env=prod":   "map[cluster:west environment:prod]",
		"cluster=west k8s_cluster=east exported_pod=a-0": "map[cluster:east]",
	} {
		if got := fmt.Sprint(NameScopes(labels(given))); got != want {
			t.Errorf("%s: %s, want %s", given, got, want)
		}
	}
}
