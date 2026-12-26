package api

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/protocol"
	"github.com/jasonczech/apexload/pkg/rca"
	"github.com/jasonczech/apexload/pkg/rca/signatures"
	"github.com/jasonczech/apexload/pkg/storage"
)

// pageRow is a browser action that loaded resources of a shop, its CDN and a
// third party's tag host.
func pageRow(second float64, action string, entries ...protocol.NetworkEntry) *TransactionEvent {
	return &TransactionEvent{Timestamp: exemplarFixtureStart.Add(time.Duration(second * float64(time.Second))), Population: "action", ActionName: action, Success: true,
		PageURL: "https://shop.local/", NetworkEntries: entries}
}

func resource(address string, ms float64) protocol.NetworkEntry {
	return protocol.NetworkEntry{URL: address, StatusCode: 200, DurationMs: ms}
}

func newTestProtocolCollector(seconds int) *protocolCollector {
	return newProtocolCollector(&RunArchiveManifest{TransactionsFile: "transactions.jsonl"}, secondWindows(seconds),
		[]rca.LoadLevel{{Start: exemplarFixtureStart, End: exemplarFixtureStart.Add(time.Duration(seconds) * time.Second), VUsers: 5}})
}

// On windows of a second with a page load every few seconds, a page host that
// slows or begins to fail is found, and steady ones raise nothing.
func TestRCAPageHostsOnSecondWindows(t *testing.T) {
	const seconds = 3600
	for _, rate := range []float64{.3, 2} {
		falsely, slowed, failed := 0, 0, 0
		for seed := range int64(8) {
			for _, change := range []string{"", "slow", "fail"} {
				rng := rand.New(rand.NewSource(seed))
				c := newTestProtocolCollector(seconds)
				for at := rng.ExpFloat64() / rate; at < seconds; at += rng.ExpFloat64() / rate {
					tag, status := 40+rng.ExpFloat64()*60, 200
					if at >= 2400 && change == "slow" {
						tag += 900
					}
					if rng.Float64() < .02 || at >= 2400 && change == "fail" && rng.Float64() < .5 {
						status = 503
					}
					var entries []protocol.NetworkEntry
					// The resources of one page load fail together.
					for range 1 + rng.Intn(12) {
						entry := resource("https://tags.partner.local/t.js?user=ann", tag)
						entry.StatusCode = status
						entries = append(entries, entry)
					}
					c.add(pageRow(at, "Open shop", append(entries, resource("https://shop.local/", 80+rng.ExpFloat64()*40))...))
				}
				causes, _, limitations := c.series()
				if len(causes) != 4 || len(limitations) > 0 {
					t.Fatalf("%d series, %+v", len(causes), limitations)
				}
				anomalies, _, _ := rca.Detect(rca.DetectionInput{Series: causes, Levels: c.rows.levels}, rca.DefaultDetectParams, nil)
				for _, a := range anomalies {
					near := a.Direction == rca.DirectionIncrease && a.Onset.Sub(exemplarFixtureStart.Add(2400*time.Second)).Abs() <= 3*time.Minute
					switch {
					case change == "slow" && near && a.Series == "dependency/browser:tags.partner.local/browser/total_ms":
						slowed++
					case change == "fail" && near && a.Series == "dependency/browser:tags.partner.local/browser/error_rate":
						failed++
					default:
						falsely++
					}
				}
			}
		}
		if falsely > 3 || slowed < 7 || failed < 7 {
			t.Errorf("rate %v: %d false changes in 24 runs, slow found in %d of 8 and failing in %d of 8", rate, falsely, slowed, failed)
		}
	}
}

// Each protocol's own times are causes on its dependency, and what it counts
// is detail.
func TestRCAProtocolSeries(t *testing.T) {
	ptr := func(v float64) *float64 { return &v }
	status, size, encoded := int32(4), int64(300), int64(400)
	c := newTestProtocolCollector(600)
	for i := range 6000 {
		at := float64(i) / 10
		row := func(kind string, telemetry *protocol.ServerTelemetry) *TransactionEvent {
			tx := requestAt(at, "svc.local:9000", 20)
			tx.DependencyType, tx.TTFBMs, tx.ServerTelemetry = kind, 0, telemetry
			return tx
		}
		unary := &protocol.GRPCDiagnostics{Method: "/shop.Orders/Get", Mode: "unary", CallMs: 12, StatusCode: new(int32)}
		if i%10 == 0 {
			unary.StatusCode = &status
		}
		stream := &protocol.GRPCDiagnostics{Method: "/shop.Orders/Watch", Mode: "server_stream", CallMs: 60_000, FirstMessageMs: ptr(7), MessagesReceived: 3}
		c.add(row("grpc", &protocol.ServerTelemetry{GRPC: unary}))
		c.add(row("grpc", &protocol.ServerTelemetry{GRPC: stream}))
		c.add(row("grpc", nil))
		c.add(row("websocket", &protocol.ServerTelemetry{WebSocket: &protocol.WebSocketDiagnostics{Operation: "ws_send", WriteWaitMs: ptr(1), HandshakeMs: ptr(30), PingRTTMs: []float64{4, 6}, Reconnects: int64(i % 2)}}))
		java := &protocol.JavaHTTPDiagnostics{Version: 1, Mode: "embedded_opaque_bytes", InputState: "decoded", RequestEncodedBytes: 400, RequestDecodedBytes: &size, PreparedRequestBodyBytes: &size, AppliedRequestCompression: "none",
			ResponseState: "complete", ResponseRetainedBytes: &size, ResponseBase64Bytes: &encoded, Base64DecodeMs: ptr(2), Base64EncodeMs: ptr(3), EnclosingMs: 45, ObjectFootprint: "unavailable_embedded_opaque_bytes"}
		c.add(row("java_http", &protocol.ServerTelemetry{JavaHTTP: java}))
		c.add(row("database", nil))
	}
	causes, detail, limitations := c.series()
	byID := seriesByID(append(causes, detail...))
	for id, want := range map[string]struct {
		value    float64
		measures string
	}{
		"dependency/grpc:svc.local:9000/grpc/call_ms":                 {12, signatures.KindDownstreamLatency},
		"dependency/grpc:svc.local:9000/grpc/first_message_ms":        {7, signatures.KindDownstreamLatency},
		"dependency/websocket:svc.local:9000/websocket/handshake_ms":  {30, signatures.KindConnect},
		"dependency/websocket:svc.local:9000/websocket/ping_rtt_ms":   {5, signatures.KindDownstreamLatency},
		"dependency/websocket:svc.local:9000/websocket/write_wait_ms": {1, signatures.KindDownstreamLatency},
		"dependency/websocket:svc.local:9000/websocket/reconnects":    {50, ""},
		"dependency/java_http:svc.local:9000/java_http/enclosing_ms":  {45, signatures.KindDownstreamLatency},
		"dependency/java_http:svc.local:9000/java_http/encoding_ms":   {5, ""},
		"dependency/database:svc.local:9000/database/query_ms":        {20, signatures.KindDownstreamLatency},
		"dependency/grpc:svc.local:9000/grpc/deadline_exceeded_rate":  {10, ""},
	} {
		s := byID[id]
		if len(s.Points) == 0 || s.Points[len(s.Points)/2].Value != want.value || s.Measures != want.measures || (s.Role == rca.RoleDetail) != (want.measures == "") || len(s.Nodes) != 1 {
			t.Errorf("%s: %+v", id, s)
		}
	}
	if len(causes) != 7 || len(detail) != 3 || len(limitations) > 0 {
		t.Fatalf("%d causes, %d detail, %+v", len(causes), len(detail), limitations)
	}
}

// What a page gave up is no error and took no known time, but is told of, and
// its host is one the page used.
func TestRCAPageResourcesGivenUp(t *testing.T) {
	c := newTestProtocolCollector(60)
	given := func(address string) protocol.NetworkEntry {
		entry := resource(address, 900)
		entry.StatusCode, entry.FailureKind = 0, "canceled"
		return entry
	}
	for i := range 40 {
		c.add(pageRow(float64(i), "Open", resource("https://shop.local/", 10), given("https://tags.partner.local/t.js"), given("https://tags.partner.local/u.js"), given("https://shop.local/beacon")))
	}
	if !slices.Contains(c.pageHosts, "tags.partner.local") {
		t.Fatalf("%v", c.pageHosts)
	}
	causes, _, limitations := c.series()
	for _, s := range causes {
		if strings.Contains(s.ID, "tags.partner.local") || slices.ContainsFunc(s.Points, func(p rca.SeriesPoint) bool { return strings.Contains(s.ID, "error") && p.Value != 0 || p.Value > 100 }) {
			t.Errorf("%s: %+v", s.ID, s.Points)
		}
	}
	if len(limitations) == 0 || limitations[0].Code != limitationBrowserPartial || !strings.Contains(limitations[0].Detail, "120 resources were given up when the page was left (80 of tags.partner.local, 40 of shop.local)") {
		t.Fatalf("%+v", limitations)
	}
}

func TestRCAProtocolBounds(t *testing.T) {
	c := newTestProtocolCollector(600)
	for i := range 3000 {
		var entries []protocol.NetworkEntry
		for h := range 1 + i%80 {
			entries = append(entries, resource(fmt.Sprintf("https://h%02d.local/x", h), 10))
		}
		c.add(pageRow(float64(i)/5, "Open", entries...))
	}
	many := make([]protocol.NetworkEntry, rca.MaxBrowserRowEntries+50)
	for i := range many {
		many[i] = resource("https://late.local/", 1)
	}
	still := resource("https://h00.local/", 9)
	still.BrowserEvidence = &protocol.BrowserResourceEvidence{State: "censored"}
	c.add(pageRow(300, "Open", many...))
	c.add(pageRow(300, "Open", still, resource("data:image/png;base64,AAAA", 1)))
	c.add(pageRow(300, "Open"))
	causes, _, limitations := c.series()
	if len(causes) != 2*rca.MaxBrowserHosts || len(c.judgedHosts()) != rca.MaxBrowserHosts || !c.judgedHosts()["h00.local"] || c.judgedHosts()["h79.local"] ||
		limitationCodes(limitations) != limitationBrowserHostsCut+","+limitationBrowserPartial {
		t.Fatalf("%d series, %+v", len(causes), limitations)
	}
	for _, want := range []string{"1 loaded more than the 200", "1 archived none", "1 resources were still loading"} {
		if !strings.Contains(limitations[1].Detail, want) {
			t.Errorf("%q", limitations[1].Detail)
		}
	}
	c = newTestProtocolCollector(600)
	for i := range rca.MaxBrowserSymptomActions + 2 {
		c.add(pageRow(float64(i), fmt.Sprintf("Open %d", i), resource("https://h00.local/", 9)))
	}
	if _, _, said := c.series(); !slices.ContainsFunc(said, func(l rca.Limitation) bool {
		return l.Code == limitationBrowserPartial && strings.HasPrefix(l.Detail, "2 browser actions were of names past")
	}) {
		t.Fatalf("%+v", said)
	}
	// Over the memory bound the windows widen, then hosts give way.
	defer func(n int) { maxProtocolCells = n }(maxProtocolCells)
	maxProtocolCells = 400
	c = newTestProtocolCollector(3600)
	for i := range 3600 {
		var entries []protocol.NetworkEntry
		for h := range 1 + i%20 {
			entries = append(entries, resource(fmt.Sprintf("https://h%02d.local/x", h), 10))
		}
		c.add(pageRow(float64(i)+.5, "Open", entries...))
	}
	_, _, limitations = c.series()
	if codes := limitationCodes(limitations); c.cells > maxProtocolCells || c.targets["browser:h00.local"] == nil || !strings.Contains(codes, limitationBrowserHostsCut) || !strings.Contains(codes, limitationRowWindowsWidened) {
		t.Fatalf("%d cells: %+v", c.cells, limitations)
	}
}

// A slow third party's host is named as what slowed the page, by its host
// alone; a healthy run names none, and the console's errors are detail.
func TestRCASlowPageHostFromArchive(t *testing.T) {
	server, store := baselineTestServer(t)
	t.Setenv("APEXLOAD_RCA_V2_PROJECTS", storage.DefaultProjectID)
	for run, slow := range map[string]float64{"slow-tags": 800, "healthy-tags": 0} {
		tags := func(i int) float64 {
			if i >= 200 {
				return 50 + float64(i%7) + slow
			}
			return 50 + float64(i%7)
		}
		checkoutArchiveFixture(t, server, store, run, []checkoutStep{{action: "Open shop", ms: func(i int) float64 { return 200 + tags(i) }, mutate: func(i int, tx *TransactionEvent) {
			tx.DependencyType, tx.DependencyTarget, tx.TTFBMs, tx.PageURL = "", "", 0, "https://shop.local/"
			tx.NetworkEntries = []protocol.NetworkEntry{resource("https://ann:pw1@shop.local/cart", 90+float64(i%5)), resource("https://tags.partner.local/t.js?session=abc1", tags(i))}
			tx.ConsoleEntries = []protocol.ConsoleEntry{{Level: "error", Text: "tag failed", Timestamp: tx.Timestamp}}
		}}})
		a := completedRCAAssessment(t, server, run, nil)
		body, err := json.Marshal(a)
		if err != nil {
			t.Fatal(err)
		}
		for _, secret := range []string{"pw1", "abc1", "t.js", "/cart"} {
			if strings.Contains(string(body), secret) {
				t.Errorf("%s published %q", run, secret)
			}
		}
		h := rcaHypothesis(a, signatures.DownstreamSlowdown.Name)
		if slow == 0 {
			if len(a.Hypotheses) > 0 {
				t.Errorf("%+v", a.Hypotheses)
			}
			continue
		}
		if h == nil || h.Rank != 1 || h.Confidence == rca.ConfidenceLow || strings.Join(h.Nodes, ",") != rca.DependencyNodeID("browser:tags.partner.local") {
			t.Fatalf("%+v\n%+v", a.Hypotheses, a.Limitations)
		}
	}
}

// A decision made about a database under its driver's name, and a baseline
// archived so, follow the run's only database to its host.
func TestRCADatabaseDriverAlias(t *testing.T) {
	call := func(target string) rca.GraphCall {
		return rca.GraphCall{Action: "Query", DependencyType: "database", Target: target}
	}
	mapping := []rca.GraphMapping{{ID: "m1", Dependency: "database:pgx", Provider: "dynatrace", EntityID: "DB-1", Decision: rca.MappingApproved}}
	if out := aliasDatabaseMappings(mapping, []rca.GraphCall{call("db.shop.local"), call("db.shop.local")}); len(out) != 2 || out[1].Dependency != "database:db.shop.local" || out[1].EntityID != "DB-1" {
		t.Errorf("%+v", out)
	}
	for _, calls := range [][]rca.GraphCall{{call("a.local"), call("b.local")}, {call("pgx")}, {call("sqlite")}, nil} {
		if out := aliasDatabaseMappings(mapping, calls); len(out) != 1 {
			t.Errorf("%+v: %+v", calls, out)
		}
	}
	run := func(target string) *rcaRowCollectors {
		c := newRCARowCollectors(&RunArchiveManifest{}, secondWindows(120), "")
		for i := range 1200 {
			tx := requestAt(float64(i)/10, target, 20)
			tx.DependencyType, tx.TTFBMs = "database", 0
			c.add(tx)
		}
		return c
	}
	for _, c := range []struct{ run, baseline, want string }{{"db.shop.local", "pgx", "db.shop.local"}, {"pgx", "db.shop.local", "pgx"}, {"db.shop.local", "sqlite", "sqlite"}, {"a.local", "b.local", "b.local"}} {
		current, baseline := run(c.run), run(c.baseline)
		current.compareWith(baseline)
		causes, _, limitations := baseline.protocols.series()
		own, _, _ := baseline.dependencies.series()
		if len(causes) != 1 || causes[0].ID != "dependency/database:"+c.want+"/database/query_ms" || !strings.HasPrefix(own[0].ID, "dependency/database:"+c.want+"/") {
			t.Errorf("%+v: %+v", c, causes)
		}
		if unresolved := limitationCodes(limitations) == limitationDatabaseUnresolved; unresolved != (c.baseline == "pgx") {
			t.Errorf("%+v: %+v", c, limitations)
		}
	}
}

// Asking for page metrics as symptoms is another analysis of the same run.
func TestRCABrowserSymptomsOption(t *testing.T) {
	server, _ := rcaDetectionServer(t, map[string]func(int) float64{"run": func(i int) float64 { return 100 + float64(i%7) }})
	plain := completedRCAAssessment(t, server, "run", nil)
	asked := completedRCAAssessment(t, server, "run", map[string]any{"browser_symptoms": true})
	if plain.AnalysisID == asked.AnalysisID || plain.Inputs.BrowserSymptoms || !asked.Inputs.BrowserSymptoms || rcaLimitation(plain, rca.LimitationBrowserSymptomsUnused) || !rcaLimitation(asked, rca.LimitationBrowserSymptomsUnused) {
		t.Fatalf("%+v %+v", plain.Inputs, asked.Inputs)
	}
}
