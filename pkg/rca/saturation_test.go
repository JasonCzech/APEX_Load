package rca

import (
	"cmp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/rca/signatures"
)

// presetSeries is what one preset said of a node: from until a bucket, then to.
func presetSeries(kind, unit, node string, bound, from, to float64, at int) Series {
	s := workloadReplicas(kind, node, from, to, at)
	s.Unit, s.Nodes = unit, []string{InfrastructureNodeID(InfraHost, node)}
	s.ID = "monitor/prometheus/prom/" + kind + "-" + strings.ReplaceAll(unit, "/", "_per_") + "/" + node
	s.Semantics = signatures.Semantics{Kind: kind, Polarity: signatures.HigherIsWorse, Unit: unit}
	if bound > 0 {
		s.Semantics.Bound = signatures.Bound{Value: bound, Source: signatures.BoundDeclared}
	}
	if kind == signatures.KindCacheHit {
		s.Semantics.Polarity = signatures.LowerIsWorse
	}
	return s
}

// judgePresets finds the changes of what a source bound to the checkout's
// dependency measured, whose latency rises at bucket 60, and judges them.
func judgePresets(t *testing.T, signature string, series ...Series) (*Hypothesis, SignatureVerdict) {
	t.Helper()
	return judgeSharedPresets(t, signature, nil, series...)
}

// judgeSharedPresets is judgePresets where several things have some names. A
// series measured by a source of its own is not the dependency's.
func judgeSharedPresets(t *testing.T, signature string, shared []string, series ...Series) (*Hypothesis, SignatureVerdict) {
	t.Helper()
	const onset = 60
	anomalies, base, _ := hypothesisFixture(7*time.Minute, 10*time.Second, true)
	anomalies = anomalies[:1]
	anomalies[0].Onset, anomalies[0].End = detectStart.Add(onset*detectBucket), detectStart.Add(200*detectBucket)
	found, _, _ := detect(t, DetectionInput{Levels: oneLevel(200), Series: series})
	for i := range series {
		source := "prom"
		if series[i].Measured != nil {
			source = series[i].Measured.Source
		}
		series[i].Nodes = append(series[i].Nodes, SourceNodeID(source))
	}
	graph, _ := BuildGraph(GraphInput{
		Calls:        []GraphCall{{Transaction: "checkout", Action: "GET /cart", DependencyType: "http", Target: "api.shop.local"}},
		Sources:      []GraphSource{{ID: "prom", Provider: "prometheus", Label: "metrics", Service: "http:api.shop.local"}},
		Observations: []GraphObservation{{SourceID: "prom", Provider: "prometheus", Infrastructure: map[string][]string{InfraHost: {"localhost"}}}},
		SharedNames:  shared,
	}, nil)
	all := append(base[:1:1], series...)
	hypotheses, verdicts, _, _ := hypothesize(append(anomalies, found...), all, allJudged(all), graph, oneLevel(200), DefaultParams, nil, nil, nil, runStates{})
	i := slices.IndexFunc(verdicts[0].Signatures, func(v SignatureVerdict) bool { return v.Signature == signature })
	return hypothesisFor(hypotheses, signature), verdicts[0].Signatures[i]
}

func TestSaturationNeedsAResourceRunningOut(t *testing.T) {
	const before = 45
	averaged := func(s Series) Series {
		s.Semantics.Blended = true
		return s
	}
	for name, c := range map[string]struct {
		signature  string
		series     Series
		confidence string
	}{
		"a busy disk":                {"disk_io_saturation", presetSeries(signatures.KindDiskBusy, "%", "db", 100, 12, 97, before), ConfidenceHigh},
		"an idle disk":               {"disk_io_saturation", presetSeries(signatures.KindDiskBusy, "%", "db", 100, 2, 6, before), ConfidenceLow},
		"a disk with no bound":       {"disk_io_saturation", presetSeries(signatures.KindDiskBusy, "%", "db", 0, 2, 6, before), ConfidenceMedium},
		"a pool filled":              {"pool_exhaustion", presetSeries(signatures.KindPool, "%", "db", 100, 20, 98, before), ConfidenceHigh},
		"a pool hardly used":         {"pool_exhaustion", presetSeries(signatures.KindPool, "connections", "db", 100, 2, 10, before), ConfidenceLow},
		"a pool with no bound":       {"pool_exhaustion", presetSeries(signatures.KindPool, "connections", "db", 0, 2, 10, before), ConfidenceHigh},
		"an average of pools":        {"pool_exhaustion", averaged(presetSeries(signatures.KindPool, "%", "db", 100, 10, 40, before)), ConfidenceMedium},
		"an average of disks":        {"disk_io_saturation", averaged(presetSeries(signatures.KindDiskBusy, "%", "db", 100, 2, 12, before)), ConfidenceMedium},
		"an average of containers":   {"cpu_throttling", averaged(presetSeries(signatures.KindCPUThrottle, "%", "api", 100, 0, 8, before)), ConfidenceMedium},
		"an average of thread pools": {"thread_exhaustion", averaged(presetSeries(signatures.KindThreads, "%", "api", 100, 20, 35, before)), ConfidenceMedium},
		"an average of replicas":     {"replication_lag", averaged(presetSeries(signatures.KindDBReplicationLag, "seconds", "db", 0, 0.02, 0.8, before)), ConfidenceMedium},
		"disks all busy on average":  {"disk_io_saturation", averaged(presetSeries(signatures.KindDiskBusy, "%", "db", 100, 12, 97, before)), ConfidenceHigh},
		"one pool of threads":        {"thread_exhaustion", presetSeries(signatures.KindThreads, "%", "api", 100, 20, 35, before), ""},
		"a busy CPU":                 {"resource_pressure", presetSeries(signatures.KindCPU, "%", "db", 100, 30, 92, before), ConfidenceHigh},
		"an idle CPU":                {"resource_pressure", presetSeries(signatures.KindCPU, "%", "db", 100, 3, 25, before), ConfidenceLow},
		"held back":                  {"cpu_throttling", presetSeries(signatures.KindCPUThrottle, "%", "api", 100, 0, 60, before), ConfidenceHigh},
		"hardly held back":           {"cpu_throttling", presetSeries(signatures.KindCPUThrottle, "%", "api", 100, 0, 3, before), ConfidenceLow},
		"replicas behind":            {"replication_lag", presetSeries(signatures.KindDBReplicationLag, "seconds", "db", 0, 0.02, 30, before), ConfidenceHigh},
		"replicas hardly behind":     {"replication_lag", presetSeries(signatures.KindDBReplicationLag, "seconds", "db", 0, 0.02, 0.1, before), ConfidenceLow},
		"hardly behind, in ms":       {"replication_lag", presetSeries(signatures.KindDBReplicationLag, "ms", "db", 0, 20, 300, before), ConfidenceLow},
		"behind by bytes":            {"replication_lag", presetSeries(signatures.KindDBReplicationLag, "bytes", "db", 0, 20, 3000, before), ConfidenceMedium},
		"one evicted pod":            {"node_pressure", presetSeries(signatures.KindEviction, "pods", "shop", 0, 0, 1, before), ConfidenceHigh},
		"a cache's misses trebled":   {"cache_miss_storm", presetSeries(signatures.KindCacheHit, "%", "cache", 0, 99, 97, before), ConfidenceHigh},
		"the same as a ratio":        {"cache_miss_storm", presetSeries(signatures.KindCacheHit, "ratio", "cache", 0, 0.99, 0.97, before), ConfidenceHigh},
		"a cache that hardly moved":  {"cache_miss_storm", presetSeries(signatures.KindCacheHit, "%", "cache", 0, 99, 98.8, before), ""},
	} {
		h, v := judgePresets(t, c.signature, c.series)
		if got := confidenceOf(h); got != c.confidence {
			t.Errorf("%s: %q, want %q: %+v %+v", name, got, c.confidence, h, v)
		}
	}
}

func confidenceOf(h *Hypothesis) string {
	if h == nil {
		return ""
	}
	return h.Confidence
}

// A slow query is told from a waiting one by its own database's waits, timed.
func TestSlowQueryNeedsItsDatabasesTimedWaits(t *testing.T) {
	statements := func() Series {
		return presetSeries(signatures.KindDBQueryTime, "ms", "mysql", 0, 4, 50, 45)
	}
	wait := func(unit, node string, to float64) Series {
		return presetSeries(signatures.KindDBWait, unit, node, 0, 0, to, 45)
	}
	for name, c := range map[string]struct {
		waits        []Series
		slow, waited string
	}{
		"not measured":           {nil, ConfidenceMedium, signatures.MissingEvidence},
		"timed, none":            {[]Series{wait("seconds/s", "mysql", 0)}, ConfidenceHigh, signatures.Contradicted},
		"timed, one session":     {[]Series{wait("seconds/s", "mysql", 0.9)}, ConfidenceMedium, signatures.Supported},
		"counted, few long":      {[]Series{wait("waits/s", "mysql", 0.2)}, ConfidenceMedium, signatures.MissingEvidence},
		"counted, no deadlock":   {[]Series{wait("count", "mysql", 0)}, ConfidenceMedium, signatures.MissingEvidence},
		"another database's":     {[]Series{wait("seconds/s", "oracle", 0)}, ConfidenceMedium, signatures.Contradicted},
		"counted and timed":      {[]Series{wait("waits/s", "mysql", 0), wait("seconds/s", "mysql", 0)}, ConfidenceHigh, signatures.Contradicted},
		"counted, and very many": {[]Series{wait("waits/s", "mysql", 90)}, ConfidenceMedium, signatures.Supported},
	} {
		if h, v := judgePresets(t, "slow_query", append([]Series{statements()}, c.waits...)...); confidenceOf(h) != c.slow {
			t.Errorf("%s: %+v %+v", name, h, v)
		}
		if _, v := judgePresets(t, "database_wait", append([]Series{statements()}, c.waits...)...); v.Verdict != c.waited {
			t.Errorf("%s: %+v", name, v)
		}
	}
}

// The CPU of a host that idles because of the throttling says nothing of the
// throttled container.
func TestThrottlingReadsItsOwnContainersCPU(t *testing.T) {
	throttled := func() Series {
		return presetSeries(signatures.KindCPUThrottle, "%", "payments", 100, 1, 60, 45)
	}
	if h, v := judgePresets(t, "cpu_throttling", throttled(), presetSeries(signatures.KindCPU, "%", "database", 100, 50, 10, 65)); confidenceOf(h) != ConfidenceHigh || len(v.Reasons) != 0 {
		t.Errorf("another's CPU fell: %+v %+v", h, v)
	}
	if h, v := judgePresets(t, "cpu_throttling", throttled(), presetSeries(signatures.KindCPU, "%", "payments", 100, 50, 10, 65)); confidenceOf(h) != ConfidenceMedium || len(v.Reasons) != 1 {
		t.Errorf("its own CPU fell: %+v %+v", h, v)
	}
}

// Two servers each have an exporter their own source scrapes on localhost.
func TestWaitsOfAnotherDatabaseOfTheSameNameSayNothing(t *testing.T) {
	const flat, rising = 0, 0.9
	preset := func(kind, unit string, from, to float64, source string, labels map[string]string) Series {
		s := presetSeries(kind, unit, "localhost", 0, from, to, 45)
		s.ID += "/" + source + labels["cluster"]
		s.Measured = &Measured{Source: source, Dimensions: labels}
		return s
	}
	const notMeasured, rose = "waits were not measured", "waits rose too"
	for name, c := range map[string]struct {
		shared             bool
		source             string
		cluster            string
		to                 float64
		confidence, reason string
	}{
		"another's are flat":            {true, "other", "", flat, ConfidenceMedium, notMeasured},
		"another's rose":                {true, "other", "", rising, ConfidenceMedium, notMeasured},
		"its own are flat":              {true, "prom", "east", flat, ConfidenceHigh, ""},
		"its own rose":                  {true, "prom", "east", rising, ConfidenceMedium, rose},
		"another cluster's, one source": {true, "prom", "west", flat, ConfidenceMedium, notMeasured},
		"one of the name, two sources":  {false, "other", "", flat, ConfidenceHigh, ""},
		// The name is one source's only, so nothing says that several have it.
		"another cluster's, unshared name": {false, "prom", "west", flat, ConfidenceMedium, notMeasured},
		"its own, unshared name":           {false, "prom", "east", flat, ConfidenceHigh, ""},
	} {
		var shared []string
		if c.shared {
			shared = []string{InfrastructureNodeID(InfraHost, "localhost")}
		}
		labels := map[string]string{"instance": "localhost:9104"}
		if c.cluster != "" {
			labels["cluster"] = c.cluster
		}
		h, v := judgeSharedPresets(t, "slow_query", shared,
			preset(signatures.KindDBQueryTime, "ms", 4, 50, "prom", map[string]string{"instance": "localhost:9104", "cluster": "east"}),
			preset(signatures.KindDBWait, "seconds/s", 0, c.to, c.source, labels))
		reasons := strings.Join(v.Reasons, "; ")
		if confidenceOf(h) != c.confidence || !strings.Contains(reasons, c.reason) || c.reason == "" && reasons != "" {
			t.Errorf("%s: %q %q %+v", name, confidenceOf(h), reasons, h)
		}
	}
}

// Two databases' exporters on one host differ only in the port, which no
// host's name has.
func TestWaitsOfAnotherDatabaseOnTheHostSayNothing(t *testing.T) {
	for _, host := range []string{"localhost", "db1.shop.local", ""} {
		preset := func(kind, unit string, from, to float64, port string) Series {
			s := presetSeries(kind, unit, cmp.Or(host, "none"), 0, from, to, 45)
			s.ID += port
			s.Measured = &Measured{Source: "prom", Dimensions: map[string]string{"instance": host + port}}
			if host == "" {
				s.Nodes = nil
			}
			return s
		}
		statements := preset(signatures.KindDBQueryTime, "ms", 4, 50, ":9187")
		deadlocks := preset(signatures.KindDBWait, "count", 0, 0, ":9187")
		locks := preset(signatures.KindDBWait, "seconds/s", 0, 0, ":9104")
		if h, v := judgePresets(t, "slow_query", statements, locks); confidenceOf(h) != ConfidenceMedium || !strings.Contains(strings.Join(v.Reasons, "; "), "waits were not measured") {
			t.Errorf("%q: %+v %+v", host, h, v)
		}
		if _, v := judgePresets(t, "database_wait", deadlocks, locks); v.Verdict != signatures.MissingEvidence {
			t.Errorf("%q: %+v", host, v)
		}
	}
}

// Whatever kind of node two databases have in common, what tells their series
// apart does so there too. Only a pod, and a workload whose pods are not named,
// are one thing whichever of their ports was scraped.
func TestWaitsOfAnotherDatabaseOnACommonNodeSayNothing(t *testing.T) {
	for node, several := range map[string]bool{
		InfrastructureNodeID(InfraHost, "db1"):                       true,
		InfrastructureNodeID(InfraNode, "db1"):                       true,
		InfrastructureNodeID(InfraService, "databases"):              true,
		InfrastructureNodeID(InfraQueue, "orders"):                   true,
		InfrastructureNodeID("rack", "r1"):                           true,
		EntityNodeID("dynatrace", "HOST-1A2B"):                       true,
		EntityNodeID("dynatrace", "KUBERNETES_NODE-1A2B"):            true,
		EntityNodeID("dynatrace", "SERVICE-1A2B"):                    true,
		EntityNodeID("dynatrace", "PROCESS_GROUP-1A2B"):              true,
		EntityNodeID("dynatrace", "opaque"):                          true,
		EntityNodeID("appdynamics", "application_id:12"):             true,
		DependencyNodeID("http:db1"):                                 true,
		GeneratorNodeID("db1"):                                       true,
		InfrastructureNodeID(InfraPod, "shop/db-0"):                  false,
		InfrastructureNodeID(InfraWorkload, "shop/db"):               false,
		EntityNodeID("dynatrace", "CLOUD_APPLICATION_INSTANCE-1A2B"): false,
		EntityNodeID("dynatrace", "CLOUD_APPLICATION-1A2B"):          false,
		EntityNodeID("dynatrace", "K8S_POD-1A2B"):                    false,
		EntityNodeID("dynatrace", "K8S_STATEFULSET-1A2B"):            false,
	} {
		preset := func(kind, unit string, from, to float64, port string) Series {
			s := presetSeries(kind, unit, "db1", 0, from, to, 45)
			s.ID += port
			s.Nodes = []string{node}
			s.Measured = &Measured{Source: "prom", Dimensions: map[string]string{"instance": "db1" + port, "node": "db1"}}
			return s
		}
		for port, own := range map[string]bool{":9187": true, ":9104": !several} {
			statements := preset(signatures.KindDBQueryTime, "ms", 4, 50, ":9187")
			deadlocks := preset(signatures.KindDBWait, "count", 0, 0, ":9187")
			locks := preset(signatures.KindDBWait, "seconds/s", 0, 0, port)
			confidence, reason, waited := ConfidenceMedium, "waits were not measured", signatures.MissingEvidence
			if own {
				confidence, reason, waited = ConfidenceHigh, "", signatures.Contradicted
			}
			h, v := judgePresets(t, "slow_query", statements, locks)
			if reasons := strings.Join(v.Reasons, "; "); confidenceOf(h) != confidence || !strings.Contains(reasons, reason) || own && reasons != "" {
				t.Errorf("%s, waits of %s: %q %q", node, port, confidenceOf(h), reasons)
			}
			if _, v := judgePresets(t, "database_wait", deadlocks, locks); v.Verdict != waited {
				t.Errorf("%s, waits of %s: %+v", node, port, v)
			}
		}
	}
}

// The replicas of a workload are several databases: another's waits say nothing
// of this one's, whatever node both have in common. A pod only one of them
// names, or names in another way, tells nothing apart.
func TestWaitsOfAnotherReplicaSayNothing(t *testing.T) {
	workload, service := InfrastructureNodeID(InfraWorkload, "shop/db"), InfrastructureNodeID(InfraService, "db")
	pod := func(name string) string { return InfrastructureNodeID(InfraPod, "shop/"+name) }
	entity := func(id string) string { return EntityNodeID("dynatrace", id) }
	const notMeasured, rose = "waits were not measured", "waits rose too"
	for name, c := range map[string]struct {
		statements, waits []string
		own               bool
	}{
		"another replica":               {[]string{pod("db-0"), workload}, []string{pod("db-1"), workload}, false},
		"its own":                       {[]string{pod("db-0"), workload}, []string{pod("db-0"), workload}, true},
		"of the workload":               {[]string{pod("db-0"), workload}, []string{workload}, true},
		"of several, its own too":       {[]string{pod("db-0"), workload}, []string{pod("db-1"), pod("db-0"), workload}, true},
		"another behind the service":    {[]string{pod("db-0"), service}, []string{pod("db-1"), service}, false},
		"another replica's entity":      {[]string{entity("CLOUD_APPLICATION_INSTANCE-1"), entity("CLOUD_APPLICATION-9")}, []string{entity("CLOUD_APPLICATION_INSTANCE-2"), entity("CLOUD_APPLICATION-9")}, false},
		"another replica on the host":   {[]string{entity("K8S_POD-1"), entity("HOST-9")}, []string{entity("K8S_POD-2"), entity("HOST-9")}, false},
		"its pod named in another way":  {[]string{pod("db-0"), workload}, []string{entity("K8S_POD-1"), workload}, true},
		"its pod's other type of names": {[]string{entity("CLOUD_APPLICATION_INSTANCE-1"), workload}, []string{entity("K8S_POD-2"), workload}, true},
	} {
		preset := func(kind, unit string, from, to float64, nodes []string, instance string) Series {
			s := presetSeries(kind, unit, "db", 0, from, to, 45)
			s.ID += instance
			s.Nodes = nodes
			s.Measured = &Measured{Source: "prom", Dimensions: map[string]string{"instance": instance}}
			return s
		}
		for to, own := range map[float64]string{0: "", 0.9: rose} {
			confidence, reason := ConfidenceMedium, notMeasured
			if c.own {
				if reason = own; own == "" {
					confidence = ConfidenceHigh
				}
			}
			// Whichever exporter measured it.
			h, v := judgePresets(t, "slow_query", preset(signatures.KindDBQueryTime, "ms", 4, 50, c.statements, "10.0.0.1:9187"), preset(signatures.KindDBWait, "seconds/s", 0, to, c.waits, "10.0.0.1:9104"))
			if reasons := strings.Join(v.Reasons, "; "); confidenceOf(h) != confidence || !strings.Contains(reasons, reason) || reason == "" && reasons != "" || reason == notMeasured && strings.Contains(reasons, rose) {
				t.Errorf("%s, waits to %v: %q %q", name, to, confidenceOf(h), reasons)
			}
		}
		if _, v := judgePresets(t, "database_wait", preset(signatures.KindDBWait, "count", 0, 0, c.statements, ":9187"), preset(signatures.KindDBWait, "seconds/s", 0, 0, c.waits, ":9104")); (v.Verdict == signatures.Contradicted) != c.own {
			t.Errorf("%s: %+v", name, v)
		}
	}
}

// A query may drop the namespace label: a pod's name without one is not another
// pod's than the same name with one, so what else both name decides.
func TestAPodNamedWithoutItsNamespaceIsNoOtherPod(t *testing.T) {
	service := InfrastructureNodeID(InfraService, "db")
	for _, c := range []struct {
		statements, waits string
		own               bool
	}{
		{"shop/db-0", "db-0", true},
		{"db-0", "shop/db-0", true},
		{"db-0", "db-0", true},
		{"shop/db-0", "db-1", false},
		{"db-0", "shop/db-1", false},
		{"shop/db-0", "test/db-0", false},
	} {
		preset := func(kind, unit string, from, to float64, pod string) Series {
			s := presetSeries(kind, unit, "db", 0, from, to, 45)
			s.Nodes = []string{InfrastructureNodeID(InfraPod, pod), service}
			// The labels that tell pods apart are in the nodes here.
			s.Measured = &Measured{Source: "prom", Dimensions: map[string]string{"service_name": "db"}}
			return s
		}
		for _, to := range []float64{0, 0.9} {
			confidence, reason := ConfidenceMedium, "waits were not measured"
			if c.own && to == 0 {
				confidence, reason = ConfidenceHigh, ""
			} else if c.own {
				reason = "waits rose too"
			}
			h, v := judgePresets(t, "slow_query", preset(signatures.KindDBQueryTime, "ms", 4, 50, c.statements), preset(signatures.KindDBWait, "seconds/s", 0, to, c.waits))
			if reasons := strings.Join(v.Reasons, "; "); confidenceOf(h) != confidence || !strings.Contains(reasons, reason) || reason == "" && reasons != "" {
				t.Errorf("%s and %s, waits to %v: %q %q", c.statements, c.waits, to, confidenceOf(h), reasons)
			}
		}
	}
}

// The pod alone, named with its namespace by one query and without by the other,
// is the one thing both measured, whichever exporters did. A name without a
// namespace shows nothing where pods of several namespaces or clusters have it.
func TestAPodNamedWithoutItsNamespaceIsThatPod(t *testing.T) {
	const qualified, bare = "shop/db-0", "db-0"
	east, west := map[string]string{"cluster": "east"}, map[string]string{"exported_k8s_cluster": "west"}
	service := InfrastructureNodeID(InfraService, "db")
	for name, c := range map[string]struct {
		statements, waits   string
		of, waitsOf         map[string]string
		common              []string
		source              string
		shared, alsoRunning []string
		own                 bool
	}{
		"waits without":             {statements: qualified, waits: bare, own: true},
		"statements without":        {statements: bare, waits: qualified, own: true},
		"two exporters, a service":  {statements: qualified, waits: bare, of: map[string]string{"instance": "a:1"}, waitsOf: map[string]string{"instance": "b:2"}, common: []string{service}, own: true},
		"two sources":               {statements: qualified, waits: bare, source: "other", own: true},
		"another pod of the name":   {statements: qualified, waits: bare, alsoRunning: []string{"test/db-0"}},
		"another pod":               {statements: qualified, waits: bare, alsoRunning: []string{"test/db-1", bare, qualified}, own: true},
		"a pod of another name":     {statements: qualified, waits: "db-1"},
		"another namespace's":       {statements: qualified, waits: "test/db-0"},
		"another cluster's":         {statements: qualified, waits: bare, of: east, waitsOf: west},
		"the same cluster's":        {statements: qualified, waits: bare, of: east, waitsOf: map[string]string{"k8s_cluster": "east"}, own: true},
		"a shared name, one source": {statements: qualified, waits: bare, shared: []string{bare}, own: true},
		"a shared name, two":        {statements: qualified, waits: bare, shared: []string{bare}, source: "other"},
		"a shared pod, two sources": {statements: qualified, waits: bare, shared: []string{qualified}, source: "other"},
	} {
		preset := func(kind, unit string, from, to float64, pod, source string, labels map[string]string) Series {
			s := presetSeries(kind, unit, "db", 0, from, to, 45)
			s.Nodes = append([]string{InfrastructureNodeID(InfraPod, pod)}, c.common...)
			s.Measured = &Measured{Source: source, Dimensions: labels}
			return s
		}
		graph, _ := BuildGraph(GraphInput{Observations: []GraphObservation{{SourceID: "prom", Provider: "prometheus",
			Infrastructure: map[string][]string{InfraPod: append([]string{c.statements, c.waits}, c.alsoRunning...)}}},
			SharedNames: podNodes(c.shared)}, nil)
		statements := preset(signatures.KindDBQueryTime, "ms", 4, 50, c.statements, "prom", c.of)
		waits := preset(signatures.KindDBWait, "seconds/s", 0, 0, c.waits, cmp.Or(c.source, "prom"), c.waitsOf)
		if sameThing(statements, waits, graph) != c.own || sameThing(waits, statements, graph) != c.own {
			t.Errorf("%s: not %v", name, c.own)
		}
	}
	for to, want := range map[float64]string{0: "", 0.9: "waits rose too"} {
		statements, waits := presetSeries(signatures.KindDBQueryTime, "ms", "db", 0, 4, 50, 45), presetSeries(signatures.KindDBWait, "seconds/s", "db", 0, 0, to, 45)
		statements.Nodes, waits.Nodes = podNodes([]string{qualified}), podNodes([]string{bare})
		h, v := judgePresets(t, "slow_query", statements, waits)
		confidence := ConfidenceHigh
		if want != "" {
			confidence = ConfidenceMedium
		}
		if reasons := strings.Join(v.Reasons, "; "); confidenceOf(h) != confidence || !strings.Contains(reasons, want) || want == "" && reasons != "" {
			t.Errorf("waits to %v: %q %q", to, confidenceOf(h), reasons)
		}
	}
}

func podNodes(names []string) []string {
	var out []string
	for _, name := range names {
		out = append(out, InfrastructureNodeID(InfraPod, name))
	}
	return out
}

// A pod is one thing whoever measured it, though each exporter is another.
func TestAPodsCPUIsItsOwnFromAnotherExporter(t *testing.T) {
	pod := func(kind string, from, to float64, at int, instance string) Series {
		s := presetSeries(kind, "%", "payments-0", 100, from, to, at)
		s.Nodes = []string{InfrastructureNodeID(InfraPod, "payments-0")}
		s.Measured = &Measured{Source: "prom", Dimensions: map[string]string{"pod": "payments-0", "instance": instance}}
		return s
	}
	if h, v := judgePresets(t, "cpu_throttling", pod(signatures.KindCPUThrottle, 1, 60, 45, "node-1:10250"), pod(signatures.KindCPU, 50, 10, 65, "10.0.0.5:8080")); confidenceOf(h) != ConfidenceMedium || len(v.Reasons) != 1 {
		t.Errorf("%+v %+v", h, v)
	}
}

// One database's timed waits do not vouch for another whose waits are counted.
func TestACountedDatabaseIsNotClearedByAnothersTime(t *testing.T) {
	deadlocks := presetSeries(signatures.KindDBWait, "count", "postgres", 0, 0, 0, 45)
	locks := presetSeries(signatures.KindDBWait, "seconds/s", "mysql", 0, 0, 0, 45)
	for name, series := range map[string][]Series{"counted first": {deadlocks, locks}, "timed first": {locks, deadlocks}} {
		if _, v := judgePresets(t, "database_wait", slices.Clone(series)...); v.Verdict != signatures.MissingEvidence || len(v.Reasons) != 1 || !strings.Contains(v.Reasons[0], "only counted") {
			t.Errorf("%s: %+v", name, v)
		}
	}
}
