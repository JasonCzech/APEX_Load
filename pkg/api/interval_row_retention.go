package api

// interval_row_retention.go — interval-row retention for finished runs
// (data-model remediation WP5.7, decision D5: shipped switched off).
//
// A finished run's interval rows duplicate its archive's interval file once
// the archive is complete. With APEXLOAD_INTERVAL_ROW_RETENTION_DAYS set to a
// positive number of days, the execution leader prunes the rows of finished
// runs whose archive completed that long ago, a bounded number of runs per
// pass. Unset, 0 or invalid, nothing is pruned.
//
// Before a run is stamped its archive is opened through the normal
// materializing reader and verified (verifyArchiveHoldsIntervalRows); the
// store then checks its own conditions in the stamping statement
// (storage.IntervalRowRetentionStore). Rows go in bounded chunks after the
// stamp. A stamped run's history is read from the archive's interval file
// (loadPrunedRunHistoryFromArchive); archive adjuncts that would re-read the
// database rows refuse with ErrIntervalRowsPruned.

import (
	"bytes"
	"container/heap"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/protocol"
	"github.com/jasonczech/apexload/pkg/storage"
)

const (
	envIntervalRowRetentionDays     = "APEXLOAD_INTERVAL_ROW_RETENTION_DAYS"
	envIntervalRowRetentionInterval = "APEXLOAD_INTERVAL_ROW_RETENTION_INTERVAL"
	// intervalRowRetentionRunsPerPass bounds one pass; a backlog drains over
	// later passes.
	intervalRowRetentionRunsPerPass = 25
	intervalRowRetentionDefaultTick = time.Hour
	// prunedHistoryCacheEntries bounds the archive-derived windows kept in
	// memory; each holds at most maxManagedTestHistory points.
	prunedHistoryCacheEntries = 16
)

// ErrIntervalRowsPruned refuses work that would rebuild archive evidence from
// interval rows retention removed.
var ErrIntervalRowsPruned = errors.New("interval rows of this run were removed by retention")

// errIntervalHistoryUnavailable marks a pruned run whose archive could not be
// read: its history is gone from the database, so readers fail rather than
// answer with an empty history.
var errIntervalHistoryUnavailable = errors.New("interval history unavailable")

// intervalRowRetentionDays is the configured retention, or 0 (off).
func intervalRowRetentionDays() int {
	raw := strings.TrimSpace(os.Getenv(envIntervalRowRetentionDays))
	if raw == "" {
		return 0
	}
	days, err := strconv.Atoi(raw)
	if err != nil || days < 0 {
		slog.Warn("invalid "+envIntervalRowRetentionDays+"; interval row retention disabled", "value", raw)
		return 0
	}
	if _, ok := checkedDuration(days, 24*time.Hour); !ok {
		slog.Warn("invalid "+envIntervalRowRetentionDays+"; interval row retention disabled", "value", raw)
		return 0
	}
	return days
}

func intervalRowRetentionInterval() time.Duration {
	return firstConfiguredDuration(intervalRowRetentionDefaultTick, envIntervalRowRetentionInterval)
}

// pruneIntervalRowRetention runs one bounded pass: it first finishes runs a
// stopped pass stamped, then verifies and prunes new candidates. It is a
// no-op while retention is off, and it stops as soon as this controller is
// no longer the execution leader.
func (s *Server) pruneIntervalRowRetention(ctx context.Context, now time.Time) {
	if s == nil || s.store == nil || s.runner == nil {
		return
	}
	days := intervalRowRetentionDays()
	if days <= 0 {
		return
	}
	store, ok := s.store.(storage.IntervalRowRetentionStore)
	if !ok {
		return
	}
	retention, ok := checkedDuration(days, 24*time.Hour)
	if !ok || retention <= 0 {
		return
	}
	cutoff := now.UTC().Add(-retention)
	pending, err := store.ListPrunedRunsWithIntervalRows(ctx, intervalRowRetentionRunsPerPass)
	if err != nil {
		slog.Warn("interval row retention: list stamped runs failed", "error", err)
		return
	}
	for _, testID := range pending {
		if ctx.Err() != nil || !s.isPrimaryExecutionLeader() {
			return
		}
		if err := s.runner.deletePrunedIntervalRows(ctx, store, testID); err != nil {
			slog.Warn("interval row retention: delete failed", "test_id", testID, "error", err)
		}
	}
	candidates, err := store.ListIntervalRowRetentionCandidates(ctx, cutoff, intervalRowRetentionRunsPerPass)
	if err != nil {
		slog.Warn("interval row retention: list candidates failed", "error", err)
		return
	}
	pruned := 0
	for _, testID := range candidates {
		if ctx.Err() != nil || !s.isPrimaryExecutionLeader() {
			break
		}
		done, err := s.runner.pruneRunIntervalRows(ctx, store, testID, cutoff, now.UTC())
		if err != nil {
			slog.Warn("interval row retention: run skipped", "test_id", testID, "error", err)
			continue
		}
		if done {
			pruned++
		}
	}
	if pruned > 0 {
		slog.Info("interval row retention prune", "retention_days", days, "runs_pruned", pruned, "cutoff", cutoff.Format(time.RFC3339))
	}
}

// startIntervalRowRetentionCadence launches the leader-gated loop; it starts
// nothing while retention is off.
func (s *Server) startIntervalRowRetentionCadence() {
	if s == nil || s.store == nil || s.intervalRowRetentionCancel != nil {
		return
	}
	if intervalRowRetentionDays() <= 0 {
		return
	}
	if _, ok := s.store.(storage.IntervalRowRetentionStore); !ok {
		return
	}
	s.intervalRowRetentionCancel = s.startLeaderPeriodicTaskContext(intervalRowRetentionInterval(), s.pruneIntervalRowRetention)
}

// intervalRowRetentionHeld keeps a run this controller still treats as live
// out of a pass, beside the durable conditions the store checks.
func (tr *TestRunner) intervalRowRetentionHeld(testID string) bool {
	if tr == nil {
		return false
	}
	tr.mu.RLock()
	defer tr.mu.RUnlock()
	test := tr.tests[testID]
	return test != nil && !isTerminalTestStatus(test.Status)
}

// pruneRunIntervalRows verifies one candidate's archive, stamps it and
// deletes its rows. The run's archive commit fence is held throughout, so no
// archive publication, refresh or cleanup of this controller interleaves, and
// the work runs under the execution lease: a demoted controller stops.
func (tr *TestRunner) pruneRunIntervalRows(parent context.Context, store storage.IntervalRowRetentionStore, testID string, cutoff, now time.Time) (bool, error) {
	if tr.intervalRowRetentionHeld(testID) {
		return false, nil
	}
	unlock := tr.lockArchiveCommitFence(testID)
	defer unlock()
	ctx, cancel := tr.archiveOperationContext(parent)
	defer cancel()
	if !tr.isPrimaryExecutionLeader() {
		return false, errNotExecutionLeader
	}
	if err := tr.verifyArchiveHoldsIntervalRows(ctx, store, testID); err != nil {
		return false, err
	}
	stamped, err := store.StampIntervalRowsPruned(ctx, testID, cutoff, now)
	if err != nil || !stamped {
		return false, err
	}
	tr.prunedHistory.invalidate(testID)
	return true, tr.deletePrunedIntervalRowsLocked(ctx, store, testID)
}

// deletePrunedIntervalRows finishes a stamped run's deletion.
func (tr *TestRunner) deletePrunedIntervalRows(parent context.Context, store storage.IntervalRowRetentionStore, testID string) error {
	unlock := tr.lockArchiveCommitFence(testID)
	defer unlock()
	ctx, cancel := tr.archiveOperationContext(parent)
	defer cancel()
	return tr.deletePrunedIntervalRowsLocked(ctx, store, testID)
}

func (tr *TestRunner) deletePrunedIntervalRowsLocked(ctx context.Context, store storage.IntervalRowRetentionStore, testID string) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !tr.isPrimaryExecutionLeader() {
			return errNotExecutionLeader
		}
		deleted, err := store.DeletePrunedIntervalRows(ctx, testID, storage.IntervalRowDeleteBatch)
		if err != nil || deleted == 0 {
			return err
		}
	}
}

// verifyArchiveHoldsIntervalRows opens the run's archive and checks that it
// is the complete copy of the rows about to be deleted:
//   - the catalog names a manifest checksum and the manifest matches it;
//   - the interval file exists and holds exactly the manifest's interval
//     count, which is no fewer than the database's rows;
//   - every expected generator source was collected (a partial fleet merge
//     is not complete);
//   - the interval-distribution sidecar, and the joint-interval sidecar when
//     the run has a joint evidence projection, are in the manifest: both are
//     copied from the database rows and cannot be rebuilt after the prune.
func (tr *TestRunner) verifyArchiveHoldsIntervalRows(ctx context.Context, store storage.IntervalRowRetentionStore, testID string) error {
	if tr.archiveStore == nil {
		return errors.New("no archive store")
	}
	record, err := tr.archiveStore.GetRunArchive(testID)
	if err != nil {
		return fmt.Errorf("load archive record: %w", err)
	}
	if record == nil {
		return errors.New("run has no archive")
	}
	if strings.TrimSpace(record.ManifestSHA256) == "" {
		return errors.New("archive record has no manifest checksum")
	}
	// An archive with a pending cleanup is going away (retention or a
	// publication change queued it): it is not a copy to prune against.
	if cleanup, ok := tr.archiveStore.(interface {
		GetArchiveCleanupJob(string) (*storage.ArchiveCleanupJob, error)
	}); ok {
		if _, err := cleanup.GetArchiveCleanupJob(testID); err == nil {
			return errors.New("archive cleanup is pending")
		} else if !errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("check archive cleanup: %w", err)
		}
	}
	lease, err := acquireArchiveMaterialized(ctx, record)
	if err != nil {
		return fmt.Errorf("open archive: %w", err)
	}
	defer lease.Release()
	manifest, err := loadRunArchiveManifestFromRecord(record)
	if err != nil {
		return fmt.Errorf("verify archive manifest: %w", err)
	}
	if manifest.TestID != testID {
		return fmt.Errorf("archive manifest names run %q", manifest.TestID)
	}
	if manifest.SourceCoverage != nil {
		for _, source := range manifest.SourceCoverage.Sources {
			if !source.Collected {
				return fmt.Errorf("archive lacks generator source %s", source.Label())
			}
		}
	}
	if manifest.IntervalDistributionsFile == "" {
		return errors.New("archive has no interval distributions sidecar")
	}
	if manifest.Provenance.JointEvidence != nil && manifest.JointIntervalsFile == "" {
		return errors.New("archive has no joint interval sidecar")
	}
	if manifest.IntervalSummariesFile == "" || manifest.IntervalSummaryCount <= 0 {
		return errors.New("archive has no interval file")
	}
	archived, archivedLatency, err := countArchiveIntervalRows(ctx, record, manifest)
	if err != nil {
		return err
	}
	if archived != manifest.IntervalSummaryCount {
		return fmt.Errorf("archive interval file holds %d rows, manifest counts %d", archived, manifest.IntervalSummaryCount)
	}
	stored, err := store.CountRunIntervalRows(ctx, testID)
	if err != nil {
		return fmt.Errorf("count interval rows: %w", err)
	}
	if archived < stored {
		return fmt.Errorf("archive holds %d intervals, the database %d", archived, stored)
	}
	// The latency probe series exists only in the rows and in archives
	// written since the archive recorded it: an older archive is not a copy.
	storedLatency, err := store.CountRunIntervalRowsWithLatency(ctx, testID)
	if err != nil {
		return fmt.Errorf("count interval latency probes: %w", err)
	}
	if archivedLatency < storedLatency {
		return fmt.Errorf("archive holds %d interval latency probes, the database %d", archivedLatency, storedLatency)
	}
	return nil
}

// archiveIntervalLatencyProbe decodes only whether an archived interval
// carries a latency probe.
type archiveIntervalLatencyProbe struct {
	Latency *json.RawMessage `json:"latency,omitempty"`
}

// countArchiveIntervalRows counts the interval file's records, and those that
// carry a latency probe; the caller holds the materialization lease.
func countArchiveIntervalRows(ctx context.Context, record *storage.RunArchiveRecord, manifest *RunArchiveManifest) (int64, int64, error) {
	file, _, err := openArchiveArtifactForRead(record.ArchivePath, manifest.IntervalSummariesFile)
	if err != nil {
		return 0, 0, fmt.Errorf("open archive interval file: %w", err)
	}
	defer file.Close()
	scanner := newArchiveJSONLScanner(file)
	var count, latency int64
	for scanner.Scan() {
		if count%4096 == 0 {
			if err := ctx.Err(); err != nil {
				return 0, 0, err
			}
		}
		line := scanner.Bytes()
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		count++
		// Most rows have no probe: decode only rows that name the key.
		if !bytes.Contains(line, []byte(`"latency"`)) {
			continue
		}
		var probe archiveIntervalLatencyProbe
		if err := json.Unmarshal(line, &probe); err != nil {
			return 0, 0, fmt.Errorf("decode archived interval %d: %w", count, err)
		}
		if probe.Latency != nil && string(*probe.Latency) != "null" {
			latency++
		}
	}
	if err := scanner.Err(); err != nil {
		return 0, 0, fmt.Errorf("read archive interval file: %w", err)
	}
	return count, latency, nil
}

// intervalRowsPrunedAt reports when retention pruned the run's interval rows
// (nil: not pruned, or the store cannot tell).
func (tr *TestRunner) intervalRowsPrunedAt(ctx context.Context, testID string) (*time.Time, error) {
	if tr == nil {
		return nil, nil
	}
	for _, candidate := range []any{tr.historyStore, tr.testStore} {
		if reader, ok := candidate.(storage.IntervalRowsPrunedReader); ok {
			return reader.IntervalRowsPrunedAt(ctx, testID)
		}
	}
	return nil, nil
}

// refuseIfIntervalRowsPruned returns ErrIntervalRowsPruned, wrapped with the
// adjunct and the prune time, when the run's interval rows were pruned. An
// unreadable stamp also refuses: the rows may be gone.
func (tr *TestRunner) refuseIfIntervalRowsPruned(ctx context.Context, testID, adjunct string) error {
	prunedAt, err := tr.intervalRowsPrunedAt(ctx, testID)
	if err != nil {
		return fmt.Errorf("%s: check interval row retention: %w", adjunct, err)
	}
	if prunedAt == nil {
		return nil
	}
	return fmt.Errorf("%w on %s; %s cannot be rebuilt from the database and the run is not refreshable", ErrIntervalRowsPruned, prunedAt.UTC().Format(time.RFC3339), adjunct)
}

// prunedHistoryCache keeps the archive-derived window (the newest
// maxManagedTestHistory points) of recently read pruned runs. A window is
// immutable for its key: the run, its archive version and its prune stamp.
type prunedHistoryCache struct {
	mu      sync.Mutex
	order   []string
	entries map[string][]*LiveMetrics
}

func (c *prunedHistoryCache) get(key string) ([]*LiveMetrics, bool) {
	if c == nil {
		return nil, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	history, ok := c.entries[key]
	return history, ok
}

func (c *prunedHistoryCache) put(key string, history []*LiveMetrics) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = map[string][]*LiveMetrics{}
	}
	if _, ok := c.entries[key]; !ok {
		c.order = append(c.order, key)
	}
	c.entries[key] = history
	for len(c.order) > prunedHistoryCacheEntries {
		delete(c.entries, c.order[0])
		c.order = c.order[1:]
	}
}

func (c *prunedHistoryCache) invalidate(testID string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	kept := c.order[:0]
	for _, key := range c.order {
		if strings.HasPrefix(key, testID+"\x00") {
			delete(c.entries, key)
			continue
		}
		kept = append(kept, key)
	}
	c.order = kept
}

// loadPrunedRunHistoryFromArchive serves a stamped run's history from its
// archive's interval file: the newest limit points by timestamp (at most
// maxManagedTestHistory), the window the database kept before the prune. It
// reports false, with no error, when the run is not stamped. Any failure to
// read the archive of a stamped run is errIntervalHistoryUnavailable.
func (tr *TestRunner) loadPrunedRunHistoryFromArchive(ctx context.Context, test *ManagedTest, limit int) (bool, error) {
	if tr == nil || test == nil {
		return false, nil
	}
	prunedAt, err := tr.intervalRowsPrunedAt(ctx, test.ID)
	if err != nil {
		return false, err
	}
	if prunedAt == nil {
		return false, nil
	}
	unavailable := func(err error) (bool, error) {
		return true, fmt.Errorf("%w: run %s: %v", errIntervalHistoryUnavailable, test.ID, err)
	}
	if tr.archiveStore == nil {
		return unavailable(errors.New("no archive store"))
	}
	record, err := tr.archiveStore.GetRunArchive(test.ID)
	if err != nil {
		return unavailable(err)
	}
	if record == nil {
		return unavailable(errors.New("its interval rows were removed by retention and it has no archive"))
	}
	if limit <= 0 || limit > maxManagedTestHistory {
		limit = maxManagedTestHistory
	}
	key := test.ID + "\x00" + record.ManifestSHA256 + "\x00" + record.CompletedAt.UTC().Format(time.RFC3339Nano) + "\x00" + prunedAt.Format(time.RFC3339Nano)
	window, ok := tr.prunedHistory.get(key)
	if !ok {
		window, err = readArchiveHistoryWindow(ctx, record, maxManagedTestHistory)
		if err != nil {
			return unavailable(err)
		}
		tr.prunedHistory.put(key, window)
	}
	if len(window) > limit {
		window = window[len(window)-limit:]
	}
	for _, point := range window {
		appendManagedTestHistoryWithLimits(test, cloneLiveMetrics(point), limit, maxManagedTestHistoryBytes)
	}
	if len(test.History) > 0 {
		test.LiveMetrics = test.History[len(test.History)-1]
	}
	return true, nil
}

// archiveHistoryRow decodes only the interval fields history restores
// (archiveHistoryRowToLiveMetrics); group metrics, load-level distributions
// and the other heavy fields of an archived interval are skipped.
type archiveHistoryRow struct {
	LLM                 *LiveLLMMetrics                        `json:"llm,omitempty"`
	JavaHTTP            *protocol.JavaHTTPActions              `json:"java_http,omitempty"`
	MessagingProgress   *protocol.MessagingProgressSnapshot    `json:"messaging_progress,omitempty"`
	Messaging           map[string]*protocol.MessagingSummary  `json:"messaging,omitempty"`
	CompletedIterations int64                                  `json:"completed_iterations,omitempty"`
	Timestamp           time.Time                              `json:"timestamp"`
	ActiveVUsers        int64                                  `json:"active_vusers"`
	TPS                 float64                                `json:"tps"`
	AvgResponseMs       float64                                `json:"avg_response_ms"`
	ErrorPct            float64                                `json:"error_pct"`
	TotalTx             int64                                  `json:"total_transactions"`
	TotalErrors         int64                                  `json:"total_errors"`
	SLAEligible         *int64                                 `json:"sla_eligible,omitempty"`
	SLAMissed           *int64                                 `json:"sla_missed,omitempty"`
	NotTimed            int64                                  `json:"not_timed,omitempty"`
	NotTimedErrors      int64                                  `json:"not_timed_errors,omitempty"`
	PercentileQuality   string                                 `json:"percentile_quality,omitempty"`
	P50Ms               float64                                `json:"p50_ms"`
	P90Ms               float64                                `json:"p90_ms"`
	P95Ms               float64                                `json:"p95_ms"`
	P99Ms               float64                                `json:"p99_ms"`
	SampleWindowSeconds float64                                `json:"sample_window_seconds,omitempty"`
	AvgDNSMs            float64                                `json:"avg_dns_ms,omitempty"`
	AvgConnectMs        float64                                `json:"avg_connect_ms,omitempty"`
	AvgTLSMs            float64                                `json:"avg_tls_ms,omitempty"`
	AvgTTFBMs           float64                                `json:"avg_ttfb_ms,omitempty"`
	AvgWaitMs           float64                                `json:"avg_wait_ms,omitempty"`
	PhaseObserved       *engine.PhaseObservations              `json:"phase_observed,omitempty"`
	PhasePercentiles    *engine.PhasePercentileSet             `json:"phase_percentiles,omitempty"`
	AvgServerMs         *float64                               `json:"avg_server_ms,omitempty"`
	AvgNoResponseMs     *float64                               `json:"avg_no_response_ms,omitempty"`
	Transactions        map[string]*IntervalTransactionMetrics `json:"transactions,omitempty"`
	ByRegion            map[string]*IntervalTransactionMetrics `json:"by_region,omitempty"`
	Browser             *BrowserLiveMetrics                    `json:"browser,omitempty"`
	BrowserByDevice     map[string]*BrowserDeviceLiveMetrics   `json:"browser_by_device,omitempty"`
	Device              *protocol.DeviceSummary                `json:"device,omitempty"`
	Telemetry           *TelemetryHealth                       `json:"telemetry,omitempty"`
	Latency             *NetworkLatency                        `json:"latency,omitempty"`
}

// archiveHistoryHeap is a min-heap by timestamp of the newest rows seen.
type archiveHistoryHeap []*LiveMetrics

func (h archiveHistoryHeap) Len() int           { return len(h) }
func (h archiveHistoryHeap) Less(i, j int) bool { return h[i].Timestamp.Before(h[j].Timestamp) }
func (h archiveHistoryHeap) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }
func (h *archiveHistoryHeap) Push(x any)        { *h = append(*h, x.(*LiveMetrics)) }
func (h *archiveHistoryHeap) Pop() any {
	old := *h
	last := old[len(old)-1]
	*h = old[:len(old)-1]
	return last
}

// readArchiveHistoryWindow streams the archive's interval file and keeps the
// newest limit points by timestamp, oldest first. It is bounded by the
// window, not by the archive query budget: the file is read to its end, but
// only limit decoded points are held.
func readArchiveHistoryWindow(ctx context.Context, record *storage.RunArchiveRecord, limit int) ([]*LiveMetrics, error) {
	lease, err := acquireArchiveMaterialized(ctx, record)
	if err != nil {
		return nil, err
	}
	defer lease.Release()
	manifest, err := loadRunArchiveManifestFromRecord(record)
	if err != nil {
		return nil, err
	}
	if manifest.IntervalSummariesFile == "" {
		return nil, errors.New("archive has no interval file")
	}
	file, _, err := openArchiveArtifactForRead(record.ArchivePath, manifest.IntervalSummariesFile)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	scanner := newArchiveJSONLScanner(file)
	newest := make(archiveHistoryHeap, 0, min(limit, 1024))
	lines := 0
	for scanner.Scan() {
		if lines%1024 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		lines++
		if len(strings.TrimSpace(scanner.Text())) == 0 {
			continue
		}
		var row archiveHistoryRow
		if err := json.Unmarshal(scanner.Bytes(), &row); err != nil {
			return nil, fmt.Errorf("decode archived interval %d: %w", lines, err)
		}
		if len(newest) == limit {
			if !row.Timestamp.After(newest[0].Timestamp) {
				continue
			}
			heap.Pop(&newest)
		}
		heap.Push(&newest, archiveHistoryRowToLiveMetrics(&row))
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	// heap.Pop yields the oldest kept point first.
	ordered := make([]*LiveMetrics, len(newest))
	for i := range ordered {
		ordered[i] = heap.Pop(&newest).(*LiveMetrics)
	}
	return ordered, nil
}

// archiveHistoryRowToLiveMetrics restores an archived interval as the
// database row would have (intervalSummaryRecordToLiveMetrics), latency probe
// included. The archive row keeps no native interval evidence; it stays
// absent, and native evidence of a finished run is read from the archive's
// own evidence files.
func archiveHistoryRowToLiveMetrics(row *archiveHistoryRow) *LiveMetrics {
	live := &LiveMetrics{
		LLM:                 row.LLM,
		JavaHTTP:            row.JavaHTTP.Retained(),
		MessagingProgress:   row.MessagingProgress,
		Messaging:           row.Messaging,
		CompletedIterations: row.CompletedIterations,
		Timestamp:           row.Timestamp,
		ActiveVUsers:        row.ActiveVUsers,
		TPS:                 row.TPS,
		AvgResponseMs:       row.AvgResponseMs,
		ErrorPct:            row.ErrorPct,
		TotalTx:             row.TotalTx,
		TotalErrors:         row.TotalErrors,
		SLAEligible:         cloneInt64Ptr(row.SLAEligible),
		SLAMissed:           cloneInt64Ptr(row.SLAMissed),
		NotTimed:            row.NotTimed,
		NotTimedErrors:      row.NotTimedErrors,
		P50Ms:               row.P50Ms,
		P90Ms:               row.P90Ms,
		P95Ms:               row.P95Ms,
		P99Ms:               row.P99Ms,
		AvgDNSMs:            row.AvgDNSMs,
		AvgConnectMs:        row.AvgConnectMs,
		AvgTLSMs:            row.AvgTLSMs,
		AvgTTFBMs:           row.AvgTTFBMs,
		AvgWaitMs:           row.AvgWaitMs,
		PhaseObserved:       row.PhaseObserved,
		PhasePercentiles:    row.PhasePercentiles,
		AvgServerMs:         row.AvgServerMs,
		AvgNoResponseMs:     row.AvgNoResponseMs,
		SampleWindowSeconds: row.SampleWindowSeconds,
		Transactions:        archiveIntervalTransactionsToLive(row.Transactions),
		ByRegion:            archiveIntervalTransactionsToLive(row.ByRegion),
		Browser:             row.Browser,
		BrowserByDevice:     row.BrowserByDevice,
		Device:              row.Device.Sanitized(),
		Latency:             row.Latency,
	}
	if row.NotTimed > 0 && !archivePercentileAvailable(row.PercentileQuality) {
		live.PercentileQuality = archivePercentileQualityUnavailable
	}
	if telemetry := row.Telemetry; telemetry != nil {
		live.Telemetry = &TelemetryHealth{
			DroppedResultsAvailable:  telemetry.DroppedResultsAvailable,
			DroppedResults:           telemetry.DroppedResults,
			WebsocketClients:         telemetry.WebsocketClients,
			WebsocketDroppedMessages: telemetry.WebsocketDroppedMessages,
			WebsocketDroppedEvents:   telemetry.WebsocketDroppedEvents,
			GeneratorPublishedAt:     telemetry.GeneratorPublishedAt,
			ControllerReceivedAt:     telemetry.ControllerReceivedAt,
			CollectedAt:              telemetry.CollectedAt,
			PublishedAt:              telemetry.PublishedAt,
			GeneratorProcessingLagMs: telemetry.GeneratorProcessingLagMs,
			TransportLagMs:           telemetry.TransportLagMs,
			ControllerFanoutLagMs:    telemetry.ControllerFanoutLagMs,
			SampleAgeMs:              telemetry.SampleAgeMs,
			restoredFromHistory:      true,
		}
	}
	return live
}

func archiveIntervalTransactionsToLive(records map[string]*IntervalTransactionMetrics) map[string]*TxMetrics {
	if len(records) == 0 {
		return nil
	}
	transactions := make(map[string]*TxMetrics, len(records))
	for name, record := range records {
		if record == nil {
			continue
		}
		transactions[name] = &TxMetrics{
			Name:        record.Name,
			TPS:         record.TPS,
			Count:       record.Count,
			Errors:      record.Errors,
			SLAEligible: cloneInt64Ptr(record.SLAEligible),
			SLAMissed:   cloneInt64Ptr(record.SLAMissed),
			AvgMs:       record.AvgMs,
			NotTimed:    record.NotTimed,

			PercentileQuality: notTimedQuality("", record.Count, record.NotTimed),
		}
	}
	if len(transactions) == 0 {
		return nil
	}
	return transactions
}

// intervalHistoryUnavailableMessage is the client text for a pruned run whose
// archive cannot be read; the detail (paths, driver text) is only logged.
const intervalHistoryUnavailableMessage = "interval history unavailable: the run's interval rows were removed by retention and its archive could not be read"

// writeIntervalHistoryUnavailable answers 503 with that text and a reference
// to the logged detail.
func writeIntervalHistoryUnavailable(w http.ResponseWriter, err error) {
	writeJSON(w, http.StatusServiceUnavailable, map[string]string{
		"error": intervalHistoryUnavailableMessage,
		"ref":   logServerErrorDetail(w, http.StatusServiceUnavailable, err.Error()),
	})
}
