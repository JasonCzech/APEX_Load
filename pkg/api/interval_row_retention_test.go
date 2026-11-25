package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/analysis"
	"github.com/jasonczech/apexload/pkg/protocol"
	"github.com/jasonczech/apexload/pkg/storage"
)

const prunedRunID = "pruned-run"

// prunedRunFixture stores a finished run with five interval rows and writes
// its complete archive (the same intervals, plus transaction rows), with the
// archive completed 40 days before now. The rows are still in the database.
type prunedRunFixture struct {
	store   *storage.SQLiteStore
	record  *storage.RunArchiveRecord
	started time.Time
	now     time.Time
}

func newPrunedRunFixture(t *testing.T, open func(*testing.T) *storage.SQLiteStore) prunedRunFixture {
	t.Helper()
	store := open(t)
	started := time.Date(2026, 9, 1, 9, 0, 0, 0, time.UTC)
	now := started.Add(40 * 24 * time.Hour)
	record := &storage.TestRecord{ID: prunedRunID, Name: prunedRunID, Status: "RUNNING", ProjectID: storage.DefaultProjectID, StartTime: started, StartedAt: &started, Groups: []any{}}
	if err := store.SaveTest(record); err != nil {
		t.Fatal(err)
	}
	parent := t.TempDir()
	root := filepath.Join(parent, prunedRunID)
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	summaries, err := os.Create(filepath.Join(root, "interval_summaries.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 5; i++ {
		at := started.Add(time.Duration(i) * time.Second)
		live := &LiveMetrics{Timestamp: at, ActiveVUsers: int64(i), TPS: float64(10 * i), TotalTx: int64(100 * i), P95Ms: float64(i), SampleWindowSeconds: 1,
			Transactions: map[string]*TxMetrics{"login": {Name: "login", TPS: float64(i), Count: int64(i), AvgMs: 2}}}
		if err := store.SaveHistory(prunedRunID, at, live); err != nil {
			t.Fatal(err)
		}
		row := IntervalSummaryRecord{Timestamp: at, TestID: prunedRunID, ActiveVUsers: live.ActiveVUsers, TPS: live.TPS, TotalTx: live.TotalTx, P95Ms: live.P95Ms, SampleWindowSeconds: 1, Transactions: intervalTransactionsFromLive(live.Transactions)}
		if err := json.NewEncoder(summaries).Encode(row); err != nil {
			t.Fatal(err)
		}
	}
	_ = summaries.Close()
	transactions, err := os.Create(filepath.Join(root, "transactions.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	for i, ms := range []float64{10, 20, 30} {
		event := TransactionEvent{Timestamp: started.Add(time.Duration(i+1) * time.Second), Population: "action", ActionName: "Checkout", DurationMs: ms, Success: true, DependencyType: "http", BytesSent: int64(100 * (i + 1)), ByteEvidence: protocol.ByteEvidenceHTTPBody}
		if err := json.NewEncoder(transactions).Encode(event); err != nil {
			t.Fatal(err)
		}
	}
	_ = transactions.Close()
	if err := os.WriteFile(filepath.Join(root, intervalDistributionsArchiveFileName), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	completed := started.Add(time.Minute)
	manifest := RunArchiveManifest{TestID: prunedRunID, CompletedAt: completed, TransactionsFile: "transactions.jsonl", IntervalSummariesFile: "interval_summaries.jsonl", IntervalSummaryCount: 5, IntervalDistributionsFile: intervalDistributionsArchiveFileName, Provenance: RunArchiveProvenance{StartedAt: &started}}
	body, _ := json.Marshal(manifest)
	if err := os.WriteFile(filepath.Join(root, "manifest.json"), body, 0o600); err != nil {
		t.Fatal(err)
	}
	ended := completed
	record.Status, record.EndTime = "COMPLETE", &ended
	if err := store.SaveTest(record); err != nil {
		t.Fatal(err)
	}
	archive := &storage.RunArchiveRecord{TestID: prunedRunID, SchemaVersion: archiveSchemaVersion, ArchiveBackend: archiveBackendFilesystem, ArchivePath: root, ManifestPath: filepath.Join(root, "manifest.json"), ManifestSHA256: sha256BytesHex(body), IntervalSummaryCount: 5, CreatedAt: completed, CompletedAt: completed}
	if err := store.SaveRunArchive(archive); err != nil {
		t.Fatal(err)
	}
	admitArchiveForTest(t, archive)
	return prunedRunFixture{store: store, record: archive, started: started, now: now}
}

// rewriteManifest changes the archive manifest and records its new checksum.
func (f prunedRunFixture) rewriteManifest(t *testing.T, change func(*RunArchiveManifest)) {
	t.Helper()
	manifest, err := loadRunArchiveManifestFromRecord(f.record)
	if err != nil {
		t.Fatal(err)
	}
	change(manifest)
	body, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f.record.ManifestPath, body, 0o600); err != nil {
		t.Fatal(err)
	}
	f.record.ManifestSHA256 = sha256BytesHex(body)
	if err := f.store.SaveRunArchive(f.record); err != nil {
		t.Fatal(err)
	}
}

func (f prunedRunFixture) prune(t *testing.T) {
	t.Helper()
	pruned, err := f.store.PruneRunIntervalRows(context.Background(), prunedRunID, f.now.Add(-30*24*time.Hour), f.now)
	if err != nil || !pruned {
		t.Fatalf("prune: %v %v", pruned, err)
	}
	if history, err := f.store.GetHistory(prunedRunID); err != nil || len(history) != 0 {
		t.Fatalf("pruned run still has %d database rows (%v)", len(history), err)
	}
}

// historyShape is what the readers must keep across the prune.
type historyPoint struct {
	At     time.Time
	TPS    float64
	VUsers int64
	P95    float64
	Login  float64
}

func historyShape(history []*LiveMetrics) []historyPoint {
	out := make([]historyPoint, 0, len(history))
	for _, point := range history {
		if point == nil {
			continue
		}
		var login float64
		if tx := point.Transactions["login"]; tx != nil {
			login = tx.TPS
		}
		out = append(out, historyPoint{At: point.Timestamp.UTC(), TPS: point.TPS, VUsers: point.ActiveVUsers, P95: point.P95Ms, Login: login})
	}
	return out
}

// readMetricsWindows reads the run through a fresh runner (no cache carried
// over): the unbounded window (attachStoredTerminalHistory) and a bounded one.
func readMetricsWindows(t *testing.T, store *storage.SQLiteStore) ([]historyPoint, []historyPoint) {
	t.Helper()
	runner := NewTestRunner(2, NewHub(), store)
	unbounded, ok := runner.GetTestMetricsWindow(prunedRunID, nil, 0)
	if !ok {
		t.Fatal("run not found")
	}
	bounded, ok := runner.GetTestMetricsWindow(prunedRunID, nil, 2)
	if !ok {
		t.Fatal("run not found")
	}
	return historyShape(unbounded.History), historyShape(bounded.History)
}

func TestPrunedRunServesMetricsFromArchive(t *testing.T) {
	exercisePrunedRunServesMetricsFromArchive(t, openSetBasedBootSQLite)
}

// exercisePrunedRunServesMetricsFromArchive: GetTestMetricsWindow (bounded
// and unbounded, the latter through attachStoredTerminalHistory) returns the
// same history before and after the prune; after it the points come from
// the archive's interval file.
func exercisePrunedRunServesMetricsFromArchive(t *testing.T, open func(*testing.T) *storage.SQLiteStore) {
	f := newPrunedRunFixture(t, open)
	wantAll, wantBounded := readMetricsWindows(t, f.store)
	if len(wantAll) != 5 || len(wantBounded) != 2 || wantBounded[1].TPS != 50 {
		t.Fatalf("database history = %+v / %+v", wantAll, wantBounded)
	}
	f.prune(t)
	gotAll, gotBounded := readMetricsWindows(t, f.store)
	if !reflect.DeepEqual(gotAll, wantAll) || !reflect.DeepEqual(gotBounded, wantBounded) {
		t.Fatalf("archive-backed history differs:\n got %+v / %+v\nwant %+v / %+v", gotAll, gotBounded, wantAll, wantBounded)
	}
	// Without the archive the read fails rather than inventing an empty run.
	if err := os.Remove(filepath.Join(f.record.ArchivePath, "interval_summaries.jsonl")); err != nil {
		t.Fatal(err)
	}
	runner := NewTestRunner(2, NewHub(), f.store)
	if err := runner.loadStoredTestHistoryLimit(&ManagedTest{ID: prunedRunID}, 0); err == nil {
		t.Fatal("a pruned run without its interval file loaded an empty history")
	}
}

func TestPrunedRunServesMetricsEndpointsFromArchive(t *testing.T) {
	exercisePrunedRunServesMetricsEndpointsFromArchive(t, openSetBasedBootSQLite)
}

func prunedRunServer(t *testing.T, store *storage.SQLiteStore) *Server {
	t.Helper()
	server := NewServer(ServerConfig{Store: store, MaxConcurrent: 2, Addr: ":8080"})
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = server.Shutdown(ctx)
	})
	return server
}

func serveJSON(t *testing.T, server *Server, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatal(err)
		}
	}
	request := httptest.NewRequest(method, path, &buf)
	request.Header.Set("Content-Type", "application/json")
	recorder := httptest.NewRecorder()
	server.mux.ServeHTTP(recorder, request)
	return recorder
}

// exercisePrunedRunServesMetricsEndpointsFromArchive covers the HTTP readers:
// the metrics route, dependency evidence, native evidence (live mode falls
// back to the archive) and byte series (archive-backed for a finished run).
func exercisePrunedRunServesMetricsEndpointsFromArchive(t *testing.T, open func(*testing.T) *storage.SQLiteStore) {
	f := newPrunedRunFixture(t, open)
	t.Setenv("APEXLOAD_DIAGNOSTICS_PROJECTS", storage.DefaultProjectID)
	type reads struct {
		metrics    []historyPoint
		dependency time.Time
		bytes      []analysis.MetricPoint
	}
	read := func(server *Server) reads {
		t.Helper()
		var out reads
		reply := serveJSON(t, server, http.MethodGet, "/api/v1/tests/"+prunedRunID+"/metrics", nil)
		var metrics struct {
			History []*LiveMetrics `json:"history"`
		}
		if reply.Code != http.StatusOK || json.Unmarshal(reply.Body.Bytes(), &metrics) != nil {
			t.Fatalf("metrics: %d %s", reply.Code, reply.Body.String())
		}
		out.metrics = historyShape(metrics.History)
		at := f.started.Add(5 * time.Second).Format(time.RFC3339Nano)
		reply = serveJSON(t, server, http.MethodGet, "/api/v1/tests/"+prunedRunID+"/dependency-evidence?at="+at, nil)
		var dependency DependencyEvidenceResponse
		if reply.Code != http.StatusOK || json.Unmarshal(reply.Body.Bytes(), &dependency) != nil {
			t.Fatalf("dependency evidence: %d %s", reply.Code, reply.Body.String())
		}
		out.dependency = dependency.Timestamp.UTC()
		points, _, err := server.loadRunByteAnalysisSelection(context.Background(), storage.DefaultProjectID, AnalysisSeriesSelection{RunID: prunedRunID, Metric: "bytes_sent"}, AnalysisComparisonRequest{From: f.started, To: f.started.Add(10 * time.Second), BucketSeconds: 10})
		if err != nil {
			t.Fatalf("byte series: %v", err)
		}
		out.bytes = points
		return out
	}
	before := read(prunedRunServer(t, f.store))
	if len(before.metrics) != 5 || !before.dependency.Equal(f.started.Add(5*time.Second)) || len(before.bytes) != 1 || before.bytes[0].Value == nil || *before.bytes[0].Value != 600 {
		t.Fatalf("before the prune: %+v", before)
	}
	f.prune(t)
	server := prunedRunServer(t, f.store)
	after := read(server)
	if !reflect.DeepEqual(after, before) {
		t.Fatalf("after the prune:\n got %+v\nwant %+v", after, before)
	}

	// Native evidence: a live-mode query of a pruned run is answered from the
	// archive, with a warning, exactly as archive mode answers it.
	archiveReply := serveJSON(t, server, http.MethodPost, "/api/v1/tests/"+prunedRunID+"/native-series", nativeEvidenceQuery("archive"))
	liveReply := serveJSON(t, server, http.MethodPost, "/api/v1/tests/"+prunedRunID+"/native-series", nativeEvidenceQuery("live"))
	var archived, live NativeEvidenceResponse
	if archiveReply.Code != http.StatusOK || json.Unmarshal(archiveReply.Body.Bytes(), &archived) != nil {
		t.Fatalf("archive native series: %d %s", archiveReply.Code, archiveReply.Body.String())
	}
	if liveReply.Code != http.StatusOK || json.Unmarshal(liveReply.Body.Bytes(), &live) != nil {
		t.Fatalf("live native series of a pruned run: %d %s", liveReply.Code, liveReply.Body.String())
	}
	if len(archived.Series) != 1 || !reflect.DeepEqual(live.Series, archived.Series) {
		t.Fatalf("live native series of a pruned run = %+v, want the archive's %+v", live.Series, archived.Series)
	}
	warned := false
	for _, warning := range live.Warnings {
		warned = warned || strings.Contains(warning, "removed by retention")
	}
	if !warned {
		t.Fatalf("no retention warning: %v", live.Warnings)
	}
}

// A pruned run's archive adjuncts that re-read the database rows refuse
// with ErrIntervalRowsPruned and write nothing; before the prune they are
// written.
func TestAdjunctRefreshRefusesPrunedRun(t *testing.T) {
	f := newPrunedRunFixture(t, openSetBasedBootSQLite)
	runner := NewTestRunner(2, NewHub(), f.store)
	manifest, err := loadRunArchiveManifestFromRecord(f.record)
	if err != nil {
		t.Fatal(err)
	}
	manifest.IntervalDistributionsFile = "" // never written
	if err := os.Remove(filepath.Join(f.record.ArchivePath, intervalDistributionsArchiveFileName)); err != nil {
		t.Fatal(err)
	}
	f.prune(t)
	err = runner.persistIntervalDistributionArchive(context.Background(), prunedRunID, f.record, manifest)
	if !errors.Is(err, ErrIntervalRowsPruned) || !strings.Contains(err.Error(), "not refreshable") {
		t.Fatalf("interval distributions of a pruned run: %v", err)
	}
	if manifest.IntervalDistributionsFile != "" {
		t.Fatal("refused sidecar recorded in the manifest")
	}
	if _, err := os.Stat(filepath.Join(f.record.ArchivePath, intervalDistributionsArchiveFileName)); !os.IsNotExist(err) {
		t.Fatalf("refused sidecar written: %v", err)
	}
	manifest.Provenance.JointEvidence = jointTestProjection.Clone()
	err = runner.persistJointIntervalArchive(context.Background(), &ManagedTest{ID: prunedRunID}, f.record, manifest)
	if !errors.Is(err, ErrIntervalRowsPruned) {
		t.Fatalf("joint intervals of a pruned run: %v", err)
	}
	if _, err := os.Stat(filepath.Join(f.record.ArchivePath, jointIntervalsFileName)); !os.IsNotExist(err) {
		t.Fatalf("refused joint sidecar written: %v", err)
	}
	// A sidecar already written is kept, so a refresh of it is no work.
	manifest.IntervalDistributionsFile = intervalDistributionsArchiveFileName
	if err := runner.persistIntervalDistributionArchive(context.Background(), prunedRunID, f.record, manifest); err != nil {
		t.Fatalf("existing sidecar: %v", err)
	}
}

func TestAdjunctRefreshProceedsBeforePrune(t *testing.T) {
	f := newPrunedRunFixture(t, openSetBasedBootSQLite)
	runner := NewTestRunner(2, NewHub(), f.store)
	manifest, err := loadRunArchiveManifestFromRecord(f.record)
	if err != nil {
		t.Fatal(err)
	}
	manifest.IntervalDistributionsFile = "" // never written
	if err := runner.persistIntervalDistributionArchive(context.Background(), prunedRunID, f.record, manifest); err != nil {
		t.Fatalf("interval distributions before the prune: %v", err)
	}
	if manifest.IntervalDistributionsFile == "" {
		t.Fatal("sidecar not written")
	}
}

func TestRetentionIsOffByDefault(t *testing.T) {
	f := newPrunedRunFixture(t, openSetBasedBootSQLite)
	server := prunedRunServer(t, f.store)
	for _, value := range []string{"", "0", "-3", "soon"} {
		t.Setenv(envIntervalRowRetentionDays, value)
		if days := intervalRowRetentionDays(); days != 0 {
			t.Fatalf("%q: retention %d days, want off", value, days)
		}
		server.pruneIntervalRowRetention(context.Background(), f.now)
		server.startIntervalRowRetentionCadence()
		if server.intervalRowRetentionCancel != nil {
			t.Fatalf("%q started the retention cadence", value)
		}
		if history, err := f.store.GetHistory(prunedRunID); err != nil || len(history) != 5 {
			t.Fatalf("%q pruned the run: %d rows (%v)", value, len(history), err)
		}
	}
	// Switched on, the same pass prunes the run, and only a run past the
	// retention window.
	t.Setenv(envIntervalRowRetentionDays, "60")
	server.pruneIntervalRowRetention(context.Background(), f.now)
	if history, _ := f.store.GetHistory(prunedRunID); len(history) != 5 {
		t.Fatal("a run inside the retention window was pruned")
	}
	t.Setenv(envIntervalRowRetentionDays, "30")
	server.pruneIntervalRowRetention(context.Background(), f.now)
	if history, _ := f.store.GetHistory(prunedRunID); len(history) != 0 {
		t.Fatalf("retention on: %d rows left", len(history))
	}
	if prunedAt, err := f.store.IntervalRowsPrunedAt(context.Background(), prunedRunID); err != nil || prunedAt == nil {
		t.Fatalf("no prune stamp (%v)", err)
	}
}

// runRetentionPass runs one leader pass with 30-day retention and reports
// whether it stamped the fixture run.
func runRetentionPass(t *testing.T, f prunedRunFixture) bool {
	t.Helper()
	t.Setenv(envIntervalRowRetentionDays, "30")
	server := prunedRunServer(t, f.store)
	server.pruneIntervalRowRetention(context.Background(), f.now)
	prunedAt, err := f.store.IntervalRowsPrunedAt(context.Background(), prunedRunID)
	if err != nil {
		t.Fatal(err)
	}
	return prunedAt != nil
}

func TestRetentionPassPrunesVerifiedArchive(t *testing.T) {
	f := newPrunedRunFixture(t, openSetBasedBootSQLite)
	if !runRetentionPass(t, f) {
		t.Fatal("a complete, verified archive was not pruned")
	}
	if history, _ := f.store.GetHistory(prunedRunID); len(history) != 0 {
		t.Fatalf("%d rows left", len(history))
	}
}

// The archive's interval file holds 1 of the 5 rows the database holds (a
// truncated archive): the pass keeps the only complete copy.
func TestRetentionSkipsPartialArchiveIntervalFile(t *testing.T) {
	f := newPrunedRunFixture(t, openSetBasedBootSQLite)
	path := filepath.Join(f.record.ArchivePath, "interval_summaries.jsonl")
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, body[:bytes.IndexByte(body, '\n')+1], 0o600); err != nil {
		t.Fatal(err)
	}
	if runRetentionPass(t, f) {
		t.Fatal("pruned a run whose archive holds 1 of 5 intervals")
	}
}

func TestRetentionSkipsMissingArchiveIntervalFile(t *testing.T) {
	f := newPrunedRunFixture(t, openSetBasedBootSQLite)
	if err := os.Remove(filepath.Join(f.record.ArchivePath, "interval_summaries.jsonl")); err != nil {
		t.Fatal(err)
	}
	if runRetentionPass(t, f) {
		t.Fatal("pruned a run whose archive interval file does not exist")
	}
}

// The archive must verify: a manifest that no longer matches its catalog
// checksum, a catalog row without one, an uncollected generator source, or a
// missing sidecar the run calls for each keep the rows.
func TestRetentionSkipsUnverifiedArchive(t *testing.T) {
	cases := map[string]func(*testing.T, prunedRunFixture){
		"checksum mismatch": func(t *testing.T, f prunedRunFixture) {
			body, err := os.ReadFile(f.record.ManifestPath)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(f.record.ManifestPath, append(body, ' '), 0o600); err != nil {
				t.Fatal(err)
			}
		},
		"no checksum": func(t *testing.T, f prunedRunFixture) {
			f.record.ManifestSHA256 = ""
			if err := f.store.SaveRunArchive(f.record); err != nil {
				t.Fatal(err)
			}
		},
		"uncollected source": func(t *testing.T, f prunedRunFixture) {
			f.rewriteManifest(t, func(m *RunArchiveManifest) {
				m.SourceCoverage = &RunArchiveSourceCoverage{Mode: "required", Sources: []RunArchiveSource{{Target: "gen-a", Collected: true}, {Target: "gen-b", Collected: false}}}
			})
		},
		"no distributions sidecar": func(t *testing.T, f prunedRunFixture) {
			f.rewriteManifest(t, func(m *RunArchiveManifest) { m.IntervalDistributionsFile = "" })
		},
		"no joint sidecar": func(t *testing.T, f prunedRunFixture) {
			f.rewriteManifest(t, func(m *RunArchiveManifest) { m.Provenance.JointEvidence = jointTestProjection.Clone() })
		},
		"manifest count above file": func(t *testing.T, f prunedRunFixture) {
			f.rewriteManifest(t, func(m *RunArchiveManifest) { m.IntervalSummaryCount = 6 })
		},
	}
	for name, breakArchive := range cases {
		t.Run(name, func(t *testing.T) {
			f := newPrunedRunFixture(t, openSetBasedBootSQLite)
			breakArchive(t, f)
			if runRetentionPass(t, f) {
				t.Fatal("pruned a run whose archive did not verify")
			}
			if history, _ := f.store.GetHistory(prunedRunID); len(history) != 5 {
				t.Fatalf("rows deleted: %d left", len(history))
			}
		})
	}
}

// A sidecar never written is not rebuildable after a prune, so the pass
// leaves such a run alone, and the refusal stays for a stamped run.
func TestRetentionSkipsRunWithoutDistributionSidecar(t *testing.T) {
	f := newPrunedRunFixture(t, openSetBasedBootSQLite)
	f.rewriteManifest(t, func(m *RunArchiveManifest) { m.IntervalDistributionsFile = "" })
	if runRetentionPass(t, f) {
		t.Fatal("pruned a run whose distributions sidecar was never written")
	}
}

// A controller that is not the execution leader prunes nothing.
func TestRetentionStopsOnFollower(t *testing.T) {
	f := newPrunedRunFixture(t, openSetBasedBootSQLite)
	follower := NewTestRunner(2, NewHub(), f.store, WithExecutionLeadership(newExecutionLeadership(f.store, "retention-follower")))
	pruned, err := follower.pruneRunIntervalRows(context.Background(), f.store, prunedRunID, f.now.Add(-30*24*time.Hour), f.now)
	if pruned || !errors.Is(err, errNotExecutionLeader) {
		t.Fatalf("follower prune = %v (%v)", pruned, err)
	}
	if history, _ := f.store.GetHistory(prunedRunID); len(history) != 5 {
		t.Fatalf("follower deleted rows: %d left", len(history))
	}
}

// The stamp survives a non-terminal round trip, so the run stays
// archive-served and its sidecars stay unrebuildable from the database.
func TestPrunedRunStaysArchiveServedAfterStatusRoundTrip(t *testing.T) {
	f := newPrunedRunFixture(t, openSetBasedBootSQLite)
	f.prune(t)
	if err := f.store.UpdateTestStatusWithSummary(prunedRunID, "RUNNING", nil, "", ""); err != nil {
		t.Fatal(err)
	}
	ended := f.started.Add(2 * time.Minute)
	if err := f.store.UpdateTestStatusWithSummary(prunedRunID, "COMPLETE", &ended, "", ""); err != nil {
		t.Fatal(err)
	}
	if all, _ := readMetricsWindows(t, f.store); len(all) != 5 {
		t.Fatalf("after a status round trip the pruned run shows %d of 5 intervals", len(all))
	}
	manifest, err := loadRunArchiveManifestFromRecord(f.record)
	if err != nil {
		t.Fatal(err)
	}
	manifest.IntervalDistributionsFile = ""
	runner := NewTestRunner(2, NewHub(), f.store)
	if err := runner.persistIntervalDistributionArchive(context.Background(), prunedRunID, f.record, manifest); !errors.Is(err, ErrIntervalRowsPruned) {
		t.Fatalf("distributions sidecar of a pruned run: %v", err)
	}
}

func prunedRunMetrics(t *testing.T, server *Server, query string) (int, []historyPoint, string) {
	t.Helper()
	reply := serveJSON(t, server, http.MethodGet, "/api/v1/tests/"+prunedRunID+"/metrics"+query, nil)
	var body struct {
		History []*LiveMetrics `json:"history"`
	}
	_ = json.Unmarshal(reply.Body.Bytes(), &body)
	return reply.Code, historyShape(body.History), reply.Body.String()
}

// A pruned run whose archive cannot be read answers 503, never a 200 with
// an empty history: the metrics route (bounded and unbounded) and dependency
// evidence.
func TestPrunedRunWithoutReadableArchiveIsUnavailable(t *testing.T) {
	t.Setenv("APEXLOAD_DIAGNOSTICS_PROJECTS", storage.DefaultProjectID)
	for name, lose := range map[string]func(*testing.T, prunedRunFixture){
		"interval file removed": func(t *testing.T, f prunedRunFixture) {
			if err := os.Remove(filepath.Join(f.record.ArchivePath, "interval_summaries.jsonl")); err != nil {
				t.Fatal(err)
			}
		},
		"archive deleted": func(t *testing.T, f prunedRunFixture) {
			if err := f.store.DeleteRunArchive(prunedRunID); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newPrunedRunFixture(t, openSetBasedBootSQLite)
			f.prune(t)
			lose(t, f)
			for _, query := range []string{"", "?limit=2"} {
				code, history, body := prunedRunMetrics(t, prunedRunServer(t, f.store), query)
				if code != http.StatusServiceUnavailable || !strings.Contains(body, "interval history unavailable") {
					t.Errorf("metrics%s = %d with %d points: %s", query, code, len(history), body)
				}
			}
			reply := serveJSON(t, prunedRunServer(t, f.store), http.MethodGet, "/api/v1/tests/"+prunedRunID+"/dependency-evidence", nil)
			if reply.Code != http.StatusServiceUnavailable {
				t.Errorf("dependency evidence = %d: %s", reply.Code, reply.Body.String())
			}
		})
	}
}

// The bounded window is the newest rows by timestamp, as GetHistoryLimit
// keeps them, even when the archive file is not in time order.
func TestPrunedRunBoundedWindowIsNewestByTimestamp(t *testing.T) {
	f := newPrunedRunFixture(t, openSetBasedBootSQLite)
	f.prune(t)
	file, err := os.OpenFile(filepath.Join(f.record.ArchivePath, "interval_summaries.jsonl"), os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	late := IntervalSummaryRecord{Timestamp: f.started.Add(500 * time.Millisecond), TestID: prunedRunID, TPS: 1}
	if err := json.NewEncoder(file).Encode(late); err != nil {
		t.Fatal(err)
	}
	_ = file.Close()
	runner := NewTestRunner(2, NewHub(), f.store)
	loaded := &ManagedTest{ID: prunedRunID}
	if err := runner.loadStoredTestHistoryLimit(loaded, 2); err != nil {
		t.Fatal(err)
	}
	got := historyShape(loaded.History)
	if len(got) != 2 || !got[0].At.Equal(f.started.Add(4*time.Second)) || !got[1].At.Equal(f.started.Add(5*time.Second)) {
		t.Fatalf("newest-2 window = %+v, want t+4s and t+5s", got)
	}
}

// The archive-derived window is cached per run and archive version: a later
// read does not open the archive again.
func TestPrunedRunHistoryIsCached(t *testing.T) {
	f := newPrunedRunFixture(t, openSetBasedBootSQLite)
	f.prune(t)
	runner := NewTestRunner(2, NewHub(), f.store)
	first := &ManagedTest{ID: prunedRunID}
	if err := runner.loadStoredTestHistoryLimit(first, 0); err != nil || len(first.History) != 5 {
		t.Fatalf("first read: %d points (%v)", len(first.History), err)
	}
	if err := os.Remove(filepath.Join(f.record.ArchivePath, "interval_summaries.jsonl")); err != nil {
		t.Fatal(err)
	}
	second := &ManagedTest{ID: prunedRunID}
	if err := runner.loadStoredTestHistoryLimit(second, 3); err != nil || len(second.History) != 3 {
		t.Fatalf("cached read: %d points (%v)", len(second.History), err)
	}
	if !reflect.DeepEqual(historyShape(second.History), historyShape(first.History)[2:]) {
		t.Fatalf("cached window %+v", historyShape(second.History))
	}
}

// Archive retention keeps the archive of a pruned run, the only copy of its
// interval history, unless the operator includes them.
func TestArchiveRetentionKeepsPrunedRunArchives(t *testing.T) {
	f := newPrunedRunFixture(t, openSetBasedBootSQLite)
	server := prunedRunServer(t, f.store)
	candidates := []ArchivePruneCandidate{{TestID: prunedRunID, ArchivePath: f.record.ArchivePath}, {TestID: "other-run", ArchivePath: "/elsewhere"}}
	if remaining, kept := server.keepPrunedHistoryArchives(context.Background(), candidates); len(remaining) != 2 || len(kept) != 0 {
		t.Fatalf("unpruned run kept: %+v %+v", remaining, kept)
	}
	f.prune(t)
	remaining, kept := server.keepPrunedHistoryArchives(context.Background(), candidates)
	if len(remaining) != 1 || remaining[0].TestID != "other-run" || len(kept) != 1 || kept[0].Reason != archiveRetentionKeptPrunedHistory {
		t.Fatalf("pruned run's archive planned for deletion: %+v %+v", remaining, kept)
	}
	t.Setenv(envArchiveRetentionIncludePrunedHistory, "1")
	if remaining, kept := server.keepPrunedHistoryArchives(context.Background(), candidates); len(remaining) != 2 || len(kept) != 0 {
		t.Fatalf("included pruned history not planned: %+v %+v", remaining, kept)
	}
}
