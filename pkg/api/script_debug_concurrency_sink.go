package api

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/protocol"
)

const (
	maxConcurrencyErrorGroups         = 100
	maxConcurrencyTrackedErrorGroups  = maxConcurrencyErrorGroups * 2
	maxConcurrencyErrorGroupSampleIDs = 3
	concurrencyExactSampleBatchSize   = 64
	maxConcurrencyErrorMessageBytes   = 256
)

type concurrencyMetricKey struct {
	phase string
	name  string
}

type concurrencyErrorGroupKey struct {
	class      string
	phase      string
	action     string
	statusCode int
	message    string
}

type concurrencyPendingResult struct {
	phase         string
	iteration     int
	rawActionName string
	interrupted   bool
	groupKey      concurrencyErrorGroupKey
}

type concurrencyFirstError struct {
	offsetMs float64
	action   string
	phase    string
	message  string
	ts       time.Time
}

type concurrencyRowAccumulator struct {
	count          int64
	failures       int64
	interrupted    int64
	bytes          int64
	hasMinMax      bool
	minMs          float64
	maxMs          float64
	sumMs          float64
	errorBreakdown map[string]int64
	exactMs        []float64
	exactReserved  int
	sketch         *engine.DurationSketch
}

func (a *concurrencyRowAccumulator) spillExactToSketch(durationMs float64) {
	sketch := engine.NewDurationSketch()
	for _, v := range a.exactMs {
		sketch.Add(v)
	}
	sketch.Add(durationMs)
	a.exactMs = nil
	a.exactReserved = 0
	a.sketch = sketch
}

func (a *concurrencyRowAccumulator) record(durationMs float64, bytes int64, success bool, interrupted bool, errClass string, reserveFn func() int) {
	if interrupted {
		a.interrupted++
		return
	}
	a.count++
	a.bytes += bytes
	if durationMs < 0 || math.IsNaN(durationMs) || math.IsInf(durationMs, 0) {
		durationMs = 0
	}
	if !a.hasMinMax {
		a.minMs = durationMs
		a.maxMs = durationMs
		a.hasMinMax = true
	} else {
		if durationMs < a.minMs {
			a.minMs = durationMs
		}
		if durationMs > a.maxMs {
			a.maxMs = durationMs
		}
	}
	a.sumMs += durationMs
	if a.sketch != nil {
		a.sketch.Add(durationMs)
	} else if len(a.exactMs) < archiveGateExactQuantileLimit {
		if a.exactReserved <= 0 && reserveFn != nil {
			a.exactReserved = reserveFn()
		}
		if a.exactReserved > 0 || reserveFn == nil {
			if a.exactReserved > 0 {
				a.exactReserved--
			}
			a.exactMs = append(a.exactMs, durationMs)
		} else {
			a.spillExactToSketch(durationMs)
		}
	} else {
		a.spillExactToSketch(durationMs)
	}
	if !success {
		a.failures++
		if errClass != "" {
			if a.errorBreakdown == nil {
				a.errorBreakdown = make(map[string]int64, 4)
			}
			a.errorBreakdown[errClass]++
		}
	}
}

type concurrencyErrorShardAccum struct {
	count           int64
	firstSeenOffset float64
	lastSeenOffset  float64
}

type concurrencyVUserShard struct {
	mu sync.Mutex

	startedAt  time.Time
	finishedAt time.Time
	started    bool
	initFailed bool
	initError  string

	iterationsCompleted int64
	iterationsFailed    int64
	iterationDurSumMs   float64
	iterationDurCount   int64

	actionRequests   int64
	actionReqFail    int64
	actionReqInt     int64
	actionTx         int64
	actionTxFail     int64
	actionTxInt      int64
	actionBytesSent  int64
	actionBytesRecv  int64
	steadyRequests   int64
	allPhaseTxTotal  int64
	allPhaseTxErrors int64

	requests     map[concurrencyMetricKey]*concurrencyRowAccumulator
	transactions map[concurrencyMetricKey]*concurrencyRowAccumulator
	errorGroups  map[concurrencyErrorGroupKey]*concurrencyErrorShardAccum
	firstError   *concurrencyFirstError

	// pendingResults pairs synchronous RecordResult failures/interruptions with
	// the immediately following RecordDebugActionEvent so (nil, err) engine
	// paths without a protocol.Result are counted once without double-counting,
	// interrupted actions stay excluded, and SampleEventIDs match errorGroups.
	pendingResults []concurrencyPendingResult
}

type concurrencyTimelineBucket struct {
	requests     int64
	failures     int64
	transactions int64
	durations    *archiveQuantileAccumulator
}

// scriptDebugConcurrencySink captures live multi-VUser progress, per-VUser
// exact/sketched metrics, bounded retention events/logs, and error sample links.
type scriptDebugConcurrencySink struct {
	manager   *ScriptDebugManager
	session   *ScriptDebugSession
	sessionID string
	logLevel  string

	plannedVUsers int
	sampledVUsers int
	runStartedAt  time.Time
	rampUp        time.Duration
	steadyStart   time.Time
	redaction     atomic.Pointer[engine.RedactionConfig]

	evidenceUnavailable atomic.Bool
	stoppedByOperator   atomic.Bool
	summaryReleased     atomic.Bool

	startedVUsers       atomic.Int64
	activeVUsers        atomic.Int64
	peakActiveVUsers    atomic.Int64
	initFailures        atomic.Int64
	iterationsStarted   atomic.Int64
	iterationsCompleted atomic.Int64
	iterationsPassed    atomic.Int64
	iterationsFailed    atomic.Int64
	iterationsAbortInt  atomic.Int64
	liveRequests        atomic.Int64
	liveFailures        atomic.Int64
	liveTransactions    atomic.Int64

	shards                []concurrencyVUserShard
	lifecycleShard        concurrencyVUserShard
	exactSamplesRemaining atomic.Int64

	timelineMu      sync.Mutex
	timelineBuckets map[int]*concurrencyTimelineBucket
	timelineBudget  *archiveQuantileBudget

	progressMu           sync.Mutex
	lastProgressAt       time.Time
	lastProgressRequests int64
	lastProgressFailures int64

	retentionMu    sync.Mutex
	retention      *concurrencyRetentionBuffer
	errorSampleIDs map[concurrencyErrorGroupKey][]string
}

func newScriptDebugConcurrencySink(
	manager *ScriptDebugManager,
	session *ScriptDebugSession,
	plannedVUsers int,
	sampledVUsers int,
	runStartedAt time.Time,
	rampUp time.Duration,
	logLevel string,
	redaction *engine.RedactionConfig,
	retention *concurrencyRetentionBuffer,
) *scriptDebugConcurrencySink {
	if retention == nil {
		retention = newConcurrencyRetentionBuffer(
			defaultScriptDebugConcurrencyMaxEvents,
			defaultScriptDebugConcurrencyMaxEventBytes,
			defaultScriptDebugConcurrencyFailureReserve,
			defaultScriptDebugConcurrencyMaxLogs,
			defaultScriptDebugConcurrencyMaxLogBytes,
		)
	}
	if runStartedAt.IsZero() {
		runStartedAt = time.Now()
	}
	sink := &scriptDebugConcurrencySink{
		manager:         manager,
		session:         session,
		sessionID:       session.ID,
		logLevel:        normalizeDebugLogLevel(logLevel),
		plannedVUsers:   plannedVUsers,
		sampledVUsers:   sampledVUsers,
		runStartedAt:    runStartedAt,
		rampUp:          rampUp,
		steadyStart:     runStartedAt.Add(rampUp),
		shards:          make([]concurrencyVUserShard, max(0, plannedVUsers)),
		timelineBuckets: make(map[int]*concurrencyTimelineBucket),
		timelineBudget:  newArchiveQuantileBudget(),
		lastProgressAt:  runStartedAt,
		retention:       retention,
		errorSampleIDs:  make(map[concurrencyErrorGroupKey][]string),
	}
	sink.exactSamplesRemaining.Store(archiveGateQuantileBudgetBytes / archiveGateExactSampleBytes)
	if redaction != nil {
		sink.redaction.Store(redaction)
	}
	return sink
}

func (s *scriptDebugConcurrencySink) setRedactionConfig(cfg *engine.RedactionConfig) {
	if s == nil || cfg == nil {
		return
	}
	s.redaction.Store(cfg)
}

func (s *scriptDebugConcurrencySink) scrubText(text string) string {
	if text == "" {
		return ""
	}
	var cfg *engine.RedactionConfig
	if s != nil {
		cfg = s.redaction.Load()
	}
	return engine.ScrubSensitiveTextWithConfig(text, cfg)
}

func (s *scriptDebugConcurrencySink) setExecutionStart(startedAt time.Time) {
	if s == nil || startedAt.IsZero() {
		return
	}
	s.runStartedAt = startedAt
	s.steadyStart = startedAt.Add(s.rampUp)
	s.lastProgressAt = startedAt
}

func (s *scriptDebugConcurrencySink) reserveExactSampleBatch() int {
	if s == nil {
		return 0
	}
	for {
		cur := s.exactSamplesRemaining.Load()
		if cur <= 0 {
			return 0
		}
		take := min(int64(concurrencyExactSampleBatchSize), cur)
		if s.exactSamplesRemaining.CompareAndSwap(cur, cur-take) {
			return int(take)
		}
	}
}

func (s *scriptDebugConcurrencySink) shardForVUser(vuserID int) (*concurrencyVUserShard, bool) {
	if vuserID >= 0 && vuserID < len(s.shards) {
		return &s.shards[vuserID], true
	}
	return &s.lifecycleShard, false
}

func canonicalConcurrencyPhase(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "init":
		return "init"
	case "teardown":
		return "teardown"
	default:
		return "action"
	}
}

func (s *scriptDebugConcurrencySink) offsetMsAt(ts time.Time) (float64, time.Time) {
	if ts.IsZero() {
		ts = time.Now()
	}
	diff := float64(ts.Sub(s.runStartedAt).Microseconds()) / 1000.0
	if diff < 0 {
		diff = 0
	}
	return diff, ts
}

func truncateUTF8Bytes(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s
	}
	n := maxBytes
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

func (s *scriptDebugConcurrencySink) normalizedErrorMessage(statusCode int, msg string) string {
	trimmed := strings.TrimSpace(msg)
	if trimmed == "" {
		trimmed = fmt.Sprintf("status %d", statusCode)
	}
	if trimmed != "" {
		trimmed = s.scrubText(trimmed)
	}
	if idx := strings.IndexByte(trimmed, '\n'); idx >= 0 {
		trimmed = strings.TrimSpace(trimmed[:idx])
	}
	if len(trimmed) > maxConcurrencyErrorMessageBytes {
		trimmed = truncateUTF8Bytes(trimmed, maxConcurrencyErrorMessageBytes)
	}
	return trimmed
}

func (s *scriptDebugConcurrencySink) recordTimelineSample(ts time.Time, isTx bool, durationMs float64, failed bool, interrupted bool) {
	if interrupted {
		return
	}
	if ts.IsZero() {
		ts = time.Now()
	}
	sec := int(ts.Sub(s.runStartedAt) / time.Second)
	if sec < 0 {
		sec = 0
	}
	s.timelineMu.Lock()
	if s.summaryReleased.Load() || s.timelineBuckets == nil {
		s.timelineMu.Unlock()
		return
	}
	b := s.timelineBuckets[sec]
	if b == nil {
		b = &concurrencyTimelineBucket{}
		s.timelineBuckets[sec] = b
	}
	if isTx {
		b.transactions++
	} else {
		b.requests++
		if failed {
			b.failures++
		}
		if b.durations == nil {
			b.durations = newArchiveGateQuantileAccumulator(s.timelineBudget)
		}
		if durationMs >= 0 && !math.IsNaN(durationMs) && !math.IsInf(durationMs, 0) {
			b.durations.Add(durationMs)
		}
	}
	s.timelineMu.Unlock()
}

// RecordTransaction implements engine.TransactionSink.
func (s *scriptDebugConcurrencySink) RecordTransaction(result *protocol.Result) error {
	if s == nil || result == nil {
		return nil
	}
	s.recordResultInternal(result, true)
	return nil
}

// RecordResult implements engine.ResultSink.
func (s *scriptDebugConcurrencySink) RecordResult(result *protocol.Result) error {
	if s == nil || result == nil {
		return nil
	}
	s.recordResultInternal(result, result.BusinessTransaction)
	return nil
}

func (s *scriptDebugConcurrencySink) recordResultInternal(result *protocol.Result, isTransaction bool) {
	phase := canonicalConcurrencyPhase(result.Phase)
	rawActionName := strings.TrimSpace(result.ActionName)
	actionName := rawActionName
	if actionName == "" {
		if isTransaction {
			actionName = "transaction"
		} else {
			actionName = "action"
		}
	}
	durationMs := float64(result.Duration.Microseconds()) / 1000.0
	if durationMs < 0 {
		durationMs = 0
	}
	endTs := result.StartTime
	if endTs.IsZero() {
		endTs = time.Now()
	} else if result.Duration > 0 {
		endTs = endTs.Add(result.Duration)
	}
	offsetMs, _ := s.offsetMsAt(endTs)

	errClass := ""
	errMsg := ""
	if !result.Success && !result.Interrupted {
		errMsg = s.normalizedErrorMessage(result.StatusCode, result.ErrorMessage)
		errClass = engine.ClassifyError(result.StatusCode, errMsg, false)
	}

	shard, isWorkerVUser := s.shardForVUser(result.VUserID)
	shard.mu.Lock()
	if s.summaryReleased.Load() {
		shard.mu.Unlock()
		return
	}
	if isTransaction {
		shard.allPhaseTxTotal++
		if !result.Success {
			shard.allPhaseTxErrors++
		}
		key := concurrencyMetricKey{phase: phase, name: actionName}
		acc := shard.transactions[key]
		if acc == nil {
			acc = &concurrencyRowAccumulator{}
			if shard.transactions == nil {
				shard.transactions = make(map[concurrencyMetricKey]*concurrencyRowAccumulator)
			}
			shard.transactions[key] = acc
		}
		acc.record(durationMs, 0, result.Success, result.Interrupted, errClass, s.reserveExactSampleBatch)
		if phase == "action" {
			if result.Interrupted {
				shard.actionTxInt++
			} else {
				shard.actionTx++
				s.liveTransactions.Add(1)
				if !result.Success {
					shard.actionTxFail++
				}
			}
		}
	} else {
		bytesTotal := result.BytesSent + result.BytesReceived
		key := concurrencyMetricKey{phase: phase, name: actionName}
		acc := shard.requests[key]
		if acc == nil {
			acc = &concurrencyRowAccumulator{}
			if shard.requests == nil {
				shard.requests = make(map[concurrencyMetricKey]*concurrencyRowAccumulator)
			}
			shard.requests[key] = acc
		}
		acc.record(durationMs, bytesTotal, result.Success, result.Interrupted, errClass, s.reserveExactSampleBatch)
		if phase == "action" {
			if result.Interrupted {
				shard.actionReqInt++
			} else {
				shard.actionRequests++
				shard.actionBytesSent += result.BytesSent
				shard.actionBytesRecv += result.BytesReceived
				s.liveRequests.Add(1)
				if !endTs.Before(s.steadyStart) {
					shard.steadyRequests++
				}
				if !result.Success {
					shard.actionReqFail++
					s.liveFailures.Add(1)
				}
			}
		}
		if !result.Success {
			entry := concurrencyPendingResult{
				phase:         phase,
				iteration:     int(result.Iteration),
				rawActionName: rawActionName,
				interrupted:   result.Interrupted,
			}
			if !result.Interrupted {
				entry.groupKey = s.recordShardErrorLocked(shard, concurrencyErrorGroupKey{
					class:      errClass,
					phase:      phase,
					action:     actionName,
					statusCode: result.StatusCode,
					message:    errMsg,
				}, offsetMs, endTs)
			}
			shard.pushPendingResult(entry)
		}
		_ = isWorkerVUser
	}
	shard.mu.Unlock()

	if phase == "action" {
		s.recordTimelineSample(endTs, isTransaction, durationMs, !result.Success, result.Interrupted)
	}
}

const maxConcurrencyFailedResultKeys = 64

func (sh *concurrencyVUserShard) pushPendingResult(entry concurrencyPendingResult) {
	if len(sh.pendingResults) >= maxConcurrencyFailedResultKeys {
		copy(sh.pendingResults, sh.pendingResults[1:])
		sh.pendingResults[len(sh.pendingResults)-1] = entry
		return
	}
	sh.pendingResults = append(sh.pendingResults, entry)
}

func (sh *concurrencyVUserShard) consumePendingResult(phase string, iteration int, actionName string, publicationOmitted bool) (concurrencyPendingResult, bool) {
	for pass := 0; pass < 3; pass++ {
		if pass == 2 && !publicationOmitted {
			continue
		}
		for i := range sh.pendingResults {
			p := sh.pendingResults[i]
			if p.phase != phase || p.iteration != iteration {
				continue
			}
			matched := (pass == 0 && p.rawActionName == actionName) ||
				(pass == 1 && p.rawActionName == "") ||
				(pass == 2)
			if !matched {
				continue
			}
			copy(sh.pendingResults[i:], sh.pendingResults[i+1:])
			sh.pendingResults[len(sh.pendingResults)-1] = concurrencyPendingResult{}
			sh.pendingResults = sh.pendingResults[:len(sh.pendingResults)-1]
			return p, true
		}
	}
	return concurrencyPendingResult{}, false
}

const overflowErrorGroupAction = "other_errors"
const overflowErrorGroupMessage = "Additional distinct error messages truncated"

func (s *scriptDebugConcurrencySink) recordShardErrorLocked(shard *concurrencyVUserShard, key concurrencyErrorGroupKey, offsetMs float64, ts time.Time) concurrencyErrorGroupKey {
	if shard.errorGroups == nil {
		shard.errorGroups = make(map[concurrencyErrorGroupKey]*concurrencyErrorShardAccum, 4)
	}
	if shard.errorGroups[key] == nil && len(shard.errorGroups) >= maxConcurrencyTrackedErrorGroups {
		key = concurrencyErrorGroupKey{
			class:   key.class,
			phase:   key.phase,
			action:  overflowErrorGroupAction,
			message: overflowErrorGroupMessage,
		}
	}
	eg := shard.errorGroups[key]
	if eg == nil {
		shard.errorGroups[key] = &concurrencyErrorShardAccum{
			count:           1,
			firstSeenOffset: offsetMs,
			lastSeenOffset:  offsetMs,
		}
	} else {
		eg.count++
		if offsetMs < eg.firstSeenOffset {
			eg.firstSeenOffset = offsetMs
		}
		if offsetMs > eg.lastSeenOffset {
			eg.lastSeenOffset = offsetMs
		}
	}
	if shard.firstError == nil || ts.Before(shard.firstError.ts) {
		shard.firstError = &concurrencyFirstError{
			offsetMs: offsetMs,
			action:   key.action,
			phase:    key.phase,
			message:  key.message,
			ts:       ts,
		}
	}
	return key
}

// RecordDebugActionEvent implements engine.DebugEvidenceSink.
func (s *scriptDebugConcurrencySink) RecordDebugActionEvent(ev engine.ReplayActionEvent) {
	if s == nil || s.summaryReleased.Load() {
		return
	}
	vuID := -1
	if ev.VUserID != nil {
		vuID = *ev.VUserID
	}
	phase := canonicalConcurrencyPhase(ev.Phase)
	actionName := strings.TrimSpace(ev.ActionName)
	if actionName == "" {
		actionName = "action"
	}

	var (
		sampleGroupKey     concurrencyErrorGroupKey
		hasSampleGroupKey  bool
		publicationOmitted = actionName == "Action evidence unavailable"
	)

	if !ev.Success {
		shard, _ := s.shardForVUser(vuID)
		shard.mu.Lock()
		if s.summaryReleased.Load() {
			shard.mu.Unlock()
			return
		}
		pending, matchedRecordedResult := shard.consumePendingResult(phase, ev.RunIteration, actionName, publicationOmitted)
		if matchedRecordedResult {
			shard.mu.Unlock()
			if pending.interrupted {
				return
			}
			sampleGroupKey = pending.groupKey
			hasSampleGroupKey = true
		} else {
			errMsg := s.normalizedErrorMessage(ev.StatusCode, ev.ErrorMessage)
			errClass := engine.ClassifyError(ev.StatusCode, errMsg, false)
			if errClass == engine.ErrorClassResourceLimit {
				// Match Result.Interrupted semantics: resource-limit failures do not enter ErrorGroups/totals.
				shard.mu.Unlock()
				goto retainAndLog
			}
			// (nil, err) action failure path that never reached ResultSink.RecordResult.
			key := concurrencyMetricKey{phase: phase, name: actionName}
			acc := shard.requests[key]
			if acc == nil {
				acc = &concurrencyRowAccumulator{}
				if shard.requests == nil {
					shard.requests = make(map[concurrencyMetricKey]*concurrencyRowAccumulator)
				}
				shard.requests[key] = acc
			}
			acc.record(ev.DurationMs, 0, false, false, errClass, s.reserveExactSampleBatch)
			offsetMs, ts := s.offsetMsAt(ev.CompletedAt)
			if phase == "action" {
				shard.actionRequests++
				shard.actionReqFail++
				s.liveRequests.Add(1)
				s.liveFailures.Add(1)
				if !ts.Before(s.steadyStart) {
					shard.steadyRequests++
				}
			}
			sampleGroupKey = s.recordShardErrorLocked(shard, concurrencyErrorGroupKey{
				class:      errClass,
				phase:      phase,
				action:     actionName,
				statusCode: ev.StatusCode,
				message:    errMsg,
			}, offsetMs, ts)
			hasSampleGroupKey = true
			shard.mu.Unlock()
			if phase == "action" {
				s.recordTimelineSample(ev.CompletedAt, false, ev.DurationMs, true, false)
			}
		}
	}

retainAndLog:
	if s.evidenceUnavailable.Load() || s.summaryReleased.Load() {
		return
	}

	s.retentionMu.Lock()
	if s.evidenceUnavailable.Load() || s.summaryReleased.Load() {
		s.retentionMu.Unlock()
		return
	}
	retainedEv, retained := s.retention.recordEvent(s.sessionID, ev, !ev.Success)
	level := "info"
	if !ev.Success {
		level = "error"
	}
	if retained {
		raw := formatDebugEventRawForLogLevel(s.logLevel, retainedEv)
		evForLog := &retainedEv
		s.retention.appendLog(s.logLevel, level, "action", debugActionResultMessage(retainedEv), raw, retainedEv.VUserID, retainedEv.RunIteration, evForLog, retainedEv.CompletedAt)
	}
	if !ev.Success && retained && retainedEv.EventID != "" && hasSampleGroupKey && !publicationOmitted && s.errorSampleIDs != nil && !s.summaryReleased.Load() {
		ids, exists := s.errorSampleIDs[sampleGroupKey]
		if (exists || len(s.errorSampleIDs) < maxConcurrencyTrackedErrorGroups) && len(ids) < maxConcurrencyErrorGroupSampleIDs {
			s.errorSampleIDs[sampleGroupKey] = append(ids, retainedEv.EventID)
		}
	}
	s.retentionMu.Unlock()

	if retained && s.manager != nil && s.session != nil && !s.evidenceUnavailable.Load() && !s.summaryReleased.Load() {
		evCopy := retainedEv
		s.manager.broadcastIfCurrent("script_debug_event", s.session, evCopy.EventIndex, &evCopy, nil, nil)
	}
}

// OnVUserStarted implements engine.IterationSink.
func (s *scriptDebugConcurrencySink) OnVUserStarted(vuserID int) {
	if s == nil {
		return
	}
	if vuserID >= 0 && vuserID < len(s.shards) {
		shard := &s.shards[vuserID]
		now := time.Now()
		shard.mu.Lock()
		firstStart := !shard.started
		if firstStart {
			shard.started = true
			shard.startedAt = now
		}
		shard.mu.Unlock()
		if firstStart {
			s.startedVUsers.Add(1)
			active := int(s.activeVUsers.Add(1))
			for {
				peak := s.peakActiveVUsers.Load()
				if int64(active) <= peak || s.peakActiveVUsers.CompareAndSwap(peak, int64(active)) {
					break
				}
			}
		}
	}
}

// OnVUserInitFailed implements engine.IterationSink.
func (s *scriptDebugConcurrencySink) OnVUserInitFailed(vuserID int, err error) {
	if s == nil || vuserID < 0 || vuserID >= len(s.shards) {
		return
	}
	msg := "vuser initialization failed"
	if err != nil {
		trimmed := s.scrubText(strings.TrimSpace(err.Error()))
		if trimmed != "" {
			msg = trimmed
		}
	}
	shard := &s.shards[vuserID]
	shard.mu.Lock()
	firstInitFail := !shard.initFailed
	shard.initFailed = true
	if shard.initError == "" {
		shard.initError = msg
	}
	shard.mu.Unlock()
	if firstInitFail {
		s.initFailures.Add(1)
	}
}

// OnIterationStarted implements engine.IterationSink.
func (s *scriptDebugConcurrencySink) OnIterationStarted(vuserID int, iteration int64, startedAt time.Time) {
	if s == nil {
		return
	}
	s.iterationsStarted.Add(1)
}

// OnIterationCompleted implements engine.IterationSink.
func (s *scriptDebugConcurrencySink) OnIterationCompleted(ev engine.IterationEvent) {
	if s == nil {
		return
	}
	s.iterationsCompleted.Add(1)
	switch {
	case ev.Interrupted:
		s.iterationsAbortInt.Add(1)
	case ev.Passed:
		s.iterationsPassed.Add(1)
	default:
		s.iterationsFailed.Add(1)
	}
	if ev.VUserID >= 0 && ev.VUserID < len(s.shards) {
		shard := &s.shards[ev.VUserID]
		durMs := float64(ev.Duration.Microseconds()) / 1000.0
		if durMs < 0 {
			durMs = 0
		}
		shard.mu.Lock()
		shard.iterationsCompleted++
		if !ev.Passed && !ev.Interrupted {
			shard.iterationsFailed++
		}
		if !ev.Interrupted {
			shard.iterationDurSumMs += durMs
			shard.iterationDurCount++
		}
		shard.mu.Unlock()
	}
}

// OnIterationAborted implements engine.IterationSink.
func (s *scriptDebugConcurrencySink) OnIterationAborted(vuserID int, iteration int64, startedAt time.Time, duration time.Duration, interrupted bool) {
	if s == nil {
		return
	}
	if interrupted {
		s.iterationsAbortInt.Add(1)
		return
	}
	s.iterationsFailed.Add(1)
	if vuserID >= 0 && vuserID < len(s.shards) {
		shard := &s.shards[vuserID]
		shard.mu.Lock()
		shard.iterationsFailed++
		shard.mu.Unlock()
	}
}

// OnVUserFinished implements engine.IterationSink.
func (s *scriptDebugConcurrencySink) OnVUserFinished(vuserID int) {
	if s == nil || vuserID < 0 || vuserID >= len(s.shards) {
		return
	}
	shard := &s.shards[vuserID]
	now := time.Now()
	shard.mu.Lock()
	wasRunning := shard.started && shard.finishedAt.IsZero()
	if wasRunning {
		shard.finishedAt = now
	}
	shard.mu.Unlock()
	if wasRunning {
		for {
			cur := s.activeVUsers.Load()
			if cur <= 0 {
				break
			}
			if s.activeVUsers.CompareAndSwap(cur, cur-1) {
				break
			}
		}
	}
}

func (s *scriptDebugConcurrencySink) markEvidenceUnavailable() {
	if s == nil {
		return
	}
	s.evidenceUnavailable.Store(true)
	s.retentionMu.Lock()
	s.retention.failureEvents = nil
	s.retention.sampledEvents = nil
	s.retention.failureBytes = 0
	s.retention.sampledBytes = 0
	s.retention.logs = nil
	s.retention.logBytes = 0
	s.errorSampleIDs = make(map[concurrencyErrorGroupKey][]string)
	s.retentionMu.Unlock()
}

func (s *scriptDebugConcurrencySink) snapshotProgress(phase string, durationMs float64, engineActiveVUsers *int) *ScriptDebugConcurrencyProgress {
	if s == nil {
		return nil
	}
	now := time.Now()
	elapsedMs := float64(now.Sub(s.runStartedAt).Microseconds()) / 1000.0
	if elapsedMs < 0 {
		elapsedMs = 0
	}
	reqs := s.liveRequests.Load()
	fails := s.liveFailures.Load()

	s.progressMu.Lock()
	windowSec := now.Sub(s.lastProgressAt).Seconds()
	deltaReqs := reqs - s.lastProgressRequests
	deltaFails := fails - s.lastProgressFailures
	if deltaReqs < 0 {
		deltaReqs = 0
	}
	if deltaFails < 0 {
		deltaFails = 0
	}
	if windowSec > 0.05 {
		s.lastProgressAt = now
		s.lastProgressRequests = reqs
		s.lastProgressFailures = fails
	}
	s.progressMu.Unlock()

	rps := 0.0
	errRate := 0.0
	if windowSec > 0.05 {
		rps = float64(deltaReqs) / windowSec
		errRate = float64(deltaFails) / windowSec
	} else if elapsedMs > 0 {
		rps = float64(reqs) / (elapsedMs / 1000.0)
		errRate = float64(fails) / (elapsedMs / 1000.0)
	}
	active := int(s.activeVUsers.Load())
	if engineActiveVUsers != nil && *engineActiveVUsers >= 0 {
		active = *engineActiveVUsers
	}
	return &ScriptDebugConcurrencyProgress{
		Phase:               phase,
		ElapsedMs:           round2(elapsedMs),
		DurationMs:          durationMs,
		PlannedVUsers:       s.plannedVUsers,
		StartedVUsers:       int(s.startedVUsers.Load()),
		ActiveVUsers:        active,
		IterationsCompleted: s.iterationsCompleted.Load(),
		Requests:            reqs,
		Failures:            fails,
		Transactions:        s.liveTransactions.Load(),
		RequestsPerSec:      round2(rps),
		ErrorsPerSec:        round2(errRate),
	}
}

func (s *scriptDebugConcurrencySink) BuildSummary(
	plan resolvedConcurrencyPlan,
	scriptID string,
	scriptName string,
	contentRevision string,
	contentHash string,
	completedAt time.Time,
	runRes *engine.MultiGroupRunResult,
	engineCompletedIterations int64,
	workerErr error,
	extraWarnings []string,
) *ScriptDebugConcurrencySummary {
	if s == nil {
		return nil
	}
	if completedAt.IsZero() {
		completedAt = time.Now()
	}
	elapsed := completedAt.Sub(s.runStartedAt)
	if elapsed < 0 {
		elapsed = 0
	}
	elapsedMs := float64(elapsed.Microseconds()) / 1000.0
	elapsedSec := elapsed.Seconds()

	rampUpMs := float64(plan.Options.RampUpSeconds) * 1000.0
	if rampUpMs > elapsedMs {
		rampUpMs = elapsedMs
	}
	steadyMs := elapsedMs - rampUpMs
	if steadyMs < 0 {
		steadyMs = 0
	}

	reqShardsByKey := make(map[concurrencyMetricKey][]*concurrencyRowAccumulator)
	txShardsByKey := make(map[concurrencyMetricKey][]*concurrencyRowAccumulator)
	errAggMap := make(map[concurrencyErrorGroupKey]*concurrencyErrorAggregate)

	var (
		totals                ScriptDebugConcurrencyTotals
		steadyRequests        int64
		allPhaseTxTotal       int64
		allPhaseTxErrors      int64
		lifecycleReqFailures  int64
		lifecycleTxFailures   int64
		overflowedErrorGroups bool
		vuserRows             = make([]ScriptDebugConcurrencyVUserRow, 0, len(s.shards))
		sampledIDs            = make([]int, 0, s.sampledVUsers)
		vuIntervals           = make([]struct{ start, finish time.Time }, 0, len(s.shards))
	)
	for i := 0; i < s.sampledVUsers && i < s.plannedVUsers; i++ {
		sampledIDs = append(sampledIDs, i)
	}

	mergeShard := func(shard *concurrencyVUserShard, vuID int, isWorker bool) {
		shard.mu.Lock()
		defer shard.mu.Unlock()

		steadyRequests += shard.steadyRequests
		allPhaseTxTotal += shard.allPhaseTxTotal
		allPhaseTxErrors += shard.allPhaseTxErrors
		totals.Requests += shard.actionRequests
		totals.RequestFailures += shard.actionReqFail
		totals.RequestInterrupted += shard.actionReqInt
		totals.Transactions += shard.actionTx
		totals.TransactionFailures += shard.actionTxFail
		totals.TransactionInterrupted += shard.actionTxInt
		totals.BytesSent += shard.actionBytesSent
		totals.BytesReceived += shard.actionBytesRecv

		for k, acc := range shard.requests {
			if k.phase != "action" && acc.failures > 0 {
				lifecycleReqFailures += acc.failures
			}
			reqShardsByKey[k] = append(reqShardsByKey[k], acc)
		}
		for k, acc := range shard.transactions {
			if k.phase != "action" && acc.failures > 0 {
				lifecycleTxFailures += acc.failures
			}
			txShardsByKey[k] = append(txShardsByKey[k], acc)
		}
		for k, eg := range shard.errorGroups {
			if k.action == overflowErrorGroupAction && k.message == overflowErrorGroupMessage {
				overflowedErrorGroups = true
			}
			agg := errAggMap[k]
			if agg == nil {
				agg = &concurrencyErrorAggregate{
					firstSeenOffset: eg.firstSeenOffset,
					lastSeenOffset:  eg.lastSeenOffset,
				}
				errAggMap[k] = agg
			}
			agg.count += eg.count
			if eg.firstSeenOffset < agg.firstSeenOffset {
				agg.firstSeenOffset = eg.firstSeenOffset
			}
			if eg.lastSeenOffset > agg.lastSeenOffset {
				agg.lastSeenOffset = eg.lastSeenOffset
			}
			if isWorker {
				agg.vusers = appendUniqueInt(agg.vusers, vuID)
			}
		}
		if isWorker {
			avgIterMs := 0.0
			if shard.iterationDurCount > 0 {
				avgIterMs = round2(shard.iterationDurSumMs / float64(shard.iterationDurCount))
			}
			var firstErr *ScriptDebugConcurrencyVUserFirstError
			if shard.firstError != nil {
				firstErr = &ScriptDebugConcurrencyVUserFirstError{
					OffsetMs: round2(shard.firstError.offsetMs),
					Action:   shard.firstError.action,
					Phase:    shard.firstError.phase,
					Message:  shard.firstError.message,
				}
			}
			vuserRows = append(vuserRows, ScriptDebugConcurrencyVUserRow{
				VUserID:             vuID,
				Sampled:             vuID < s.sampledVUsers,
				InitFailed:          shard.initFailed,
				InitError:           shard.initError,
				IterationsCompleted: shard.iterationsCompleted,
				IterationsFailed:    shard.iterationsFailed,
				Requests:            shard.actionRequests,
				Failures:            shard.actionReqFail,
				AvgIterationMs:      avgIterMs,
				FirstError:          firstErr,
			})
			finish := shard.finishedAt
			if shard.started && finish.IsZero() {
				finish = completedAt
			}
			vuIntervals = append(vuIntervals, struct{ start, finish time.Time }{start: shard.startedAt, finish: finish})
		}
	}

	for i := range s.shards {
		mergeShard(&s.shards[i], i, true)
	}
	mergeShard(&s.lifecycleShard, -1, false)

	if totals.Requests > 0 {
		totals.ErrorRate = float64(totals.RequestFailures) / float64(totals.Requests)
	}
	if elapsedSec > 0 {
		totals.ThroughputRPS = round2(float64(totals.Requests) / elapsedSec)
	}
	if steadyMs > 0 {
		totals.SteadyStateRPS = round2(float64(steadyRequests) / (steadyMs / 1000.0))
	} else {
		totals.SteadyStateRPS = totals.ThroughputRPS
	}

	txRows := finalizeConcurrencyMetricRows(txShardsByKey)
	reqRows := finalizeConcurrencyMetricRows(reqShardsByKey)

	// Attach retained failure sample IDs to aggregated error groups.
	s.retentionMu.Lock()
	errorGroups := make([]ScriptDebugConcurrencyErrorGroup, 0, len(errAggMap))
	for k, agg := range errAggMap {
		sort.Ints(agg.vusers)
		sampleIDs := append([]string(nil), s.errorSampleIDs[k]...)
		errorGroups = append(errorGroups, ScriptDebugConcurrencyErrorGroup{
			Class:             k.class,
			Action:            k.action,
			Phase:             k.phase,
			StatusCode:        k.statusCode,
			Message:           k.message,
			Count:             agg.count,
			VUsersAffected:    agg.vusers,
			FirstSeenOffsetMs: round2(agg.firstSeenOffset),
			LastSeenOffsetMs:  round2(agg.lastSeenOffset),
			SampleEventIDs:    sampleIDs,
		})
	}
	evidenceStats := ScriptDebugConcurrencyEvidenceStats{
		SampledVUserIDs:       sampledIDs,
		EventsRetained:        len(s.retention.failureEvents) + len(s.retention.sampledEvents),
		EventsDropped:         s.retention.failureEventsDropped + s.retention.sampledEventsDropped,
		FailureEventsRetained: len(s.retention.failureEvents),
		FailureEventsDropped:  s.retention.failureEventsDropped,
		LogsRetained:          len(s.retention.logs),
		LogsDropped:           s.retention.logsDropped,
	}
	s.retentionMu.Unlock()

	sort.Slice(errorGroups, func(i, j int) bool {
		if errorGroups[i].Count != errorGroups[j].Count {
			return errorGroups[i].Count > errorGroups[j].Count
		}
		if errorGroups[i].FirstSeenOffsetMs != errorGroups[j].FirstSeenOffsetMs {
			return errorGroups[i].FirstSeenOffsetMs < errorGroups[j].FirstSeenOffsetMs
		}
		if errorGroups[i].Phase != errorGroups[j].Phase {
			return phaseOrder(errorGroups[i].Phase) < phaseOrder(errorGroups[j].Phase)
		}
		return errorGroups[i].Action < errorGroups[j].Action
	})
	errorsTruncated := overflowedErrorGroups
	if len(errorGroups) > maxConcurrencyErrorGroups {
		errorGroups = errorGroups[:maxConcurrencyErrorGroups]
		errorsTruncated = true
	}

	timeline := s.buildTimeline(elapsed, vuIntervals)

	iterStats := ScriptDebugConcurrencyIterationStats{
		Started:     s.iterationsStarted.Load(),
		Completed:   s.iterationsCompleted.Load(),
		Passed:      s.iterationsPassed.Load(),
		Failed:      s.iterationsFailed.Load(),
		Interrupted: s.iterationsAbortInt.Load(),
	}
	if plan.TerminationMode == "iterations" && plan.IterationsPerVUser > 0 {
		iterStats.Expected = int64(s.plannedVUsers) * int64(plan.IterationsPerVUser)
	}

	vuserStats := ScriptDebugConcurrencyVUserStats{
		Planned:      s.plannedVUsers,
		Started:      int(s.startedVUsers.Load()),
		PeakActive:   int(s.peakActiveVUsers.Load()),
		InitFailures: int(s.initFailures.Load()),
	}

	var engineTx, engineTxErrors, engineDropped int64
	if runRes != nil {
		engineTx = runRes.TotalTransactions + runRes.TotalErrors
		engineTxErrors = runRes.TotalErrors
		if runRes.FinalSnapshot.Telemetry != nil {
			engineDropped = runRes.FinalSnapshot.Telemetry.DroppedResults
		}
	}
	reconciliation := ScriptDebugConcurrencyReconciliation{
		Status:                    "consistent",
		SinkTransactions:          allPhaseTxTotal,
		EngineTransactions:        engineTx,
		SinkTransactionFailures:   allPhaseTxErrors,
		EngineTransactionErrors:   engineTxErrors,
		SinkIterationsCompleted:   iterStats.Completed,
		EngineIterationsCompleted: engineCompletedIterations,
		EngineDroppedResults:      engineDropped,
	}
	if engineDropped > 0 {
		reconciliation.Status = "engine_metrics_dropped"
		reconciliation.Note = fmt.Sprintf(
			"Engine metrics channel dropped %d buffered sample(s), while synchronous sink counters remain exact (%d transactions, %d iterations).",
			engineDropped, allPhaseTxTotal, iterStats.Completed,
		)
	} else if allPhaseTxTotal != engineTx || allPhaseTxErrors != engineTxErrors || iterStats.Completed != engineCompletedIterations {
		reconciliation.Status = "inconsistent"
		reconciliation.Note = fmt.Sprintf(
			"Sink recorded %d transactions (%d errors) / %d completed iterations while engine reported %d transactions (%d errors) / %d completed iterations.",
			allPhaseTxTotal, allPhaseTxErrors, iterStats.Completed, engineTx, engineTxErrors, engineCompletedIterations,
		)
	}

	stopped := s.stoppedByOperator.Load()
	var outcome string
	var reasons []string
	if stopped {
		outcome = ScriptDebugStopped
		reasons = append(reasons, fmt.Sprintf("Stopped by operator after %.2fs (%d iterations completed)", elapsedSec, iterStats.Completed))
	} else {
		if vuserStats.Started != vuserStats.Planned {
			reasons = append(reasons, fmt.Sprintf("Only %d of %d planned VUsers started", vuserStats.Started, vuserStats.Planned))
		}
		if vuserStats.InitFailures > 0 {
			reasons = append(reasons, fmt.Sprintf("%d VUser(s) failed initialization", vuserStats.InitFailures))
		}
		if totals.RequestFailures > 0 || lifecycleReqFailures > 0 {
			totalReqFail := totals.RequestFailures + lifecycleReqFailures
			if lifecycleReqFailures > 0 {
				reasons = append(reasons, fmt.Sprintf("%d failed request action(s) (%d in init/teardown)", totalReqFail, lifecycleReqFailures))
			} else {
				reasons = append(reasons, fmt.Sprintf("%d failed request action(s)", totals.RequestFailures))
			}
		}
		if totals.TransactionFailures > 0 || lifecycleTxFailures > 0 {
			totalTxFail := totals.TransactionFailures + lifecycleTxFailures
			if lifecycleTxFailures > 0 {
				reasons = append(reasons, fmt.Sprintf("%d failed transaction(s) (%d in init/teardown)", totalTxFail, lifecycleTxFailures))
			} else {
				reasons = append(reasons, fmt.Sprintf("%d failed transaction(s)", totals.TransactionFailures))
			}
		}
		if iterStats.Failed > 0 {
			reasons = append(reasons, fmt.Sprintf("%d failed iteration(s)", iterStats.Failed))
		}
		if plan.TerminationMode == "iterations" && iterStats.Completed != iterStats.Expected {
			reasons = append(reasons, fmt.Sprintf("Completed %d of %d expected iterations", iterStats.Completed, iterStats.Expected))
		}
		if reconciliation.Status == "inconsistent" {
			reasons = append(reasons, "Sink and engine metric reconciliation is inconsistent")
		}
		if workerErr != nil && len(reasons) == 0 {
			msg := s.scrubText(strings.TrimSpace(workerErr.Error()))
			reasons = append(reasons, msg)
		}
		if len(reasons) > 0 || workerErr != nil {
			outcome = "failed"
		} else {
			outcome = "passed"
			reasons = append(reasons, fmt.Sprintf("All %d iteration(s) and %d action(s) succeeded", iterStats.Completed, totals.Requests))
		}
	}

	caveats := []string{
		"closed_model",
	}
	if plan.Options.RampUpSeconds > 0 {
		caveats = append(caveats, "ramp_included")
	}
	usedSketch := false
	for _, row := range txRows {
		if row.PercentileQuality == percentileQualityApproximate {
			usedSketch = true
			break
		}
	}
	if !usedSketch {
		for _, row := range reqRows {
			if row.PercentileQuality == percentileQualityApproximate {
				usedSketch = true
				break
			}
		}
	}
	if !usedSketch {
		for _, pt := range timeline {
			if pt.PercentileQuality == percentileQualityApproximate {
				usedSketch = true
				break
			}
		}
	}
	if usedSketch {
		caveats = append(caveats, "sketch_percentiles")
	}
	if totals.RequestInterrupted > 0 || totals.TransactionInterrupted > 0 || iterStats.Interrupted > 0 || plan.TerminationMode == "duration" || stopped {
		caveats = append(caveats, "in_flight_excluded")
	}
	caveats = append(caveats, "controller_executed", "standard_redaction", "not_reproducible")

	warnings := appendUniqueStrings(nil, plan.Preflight.Warnings...)
	if runRes != nil {
		warnings = appendUniqueStrings(warnings, runRes.Warnings...)
	}
	warnings = appendUniqueStrings(warnings, extraWarnings...)

	startedCopy := s.runStartedAt
	completedCopy := completedAt
	return &ScriptDebugConcurrencySummary{
		Schema:          defaultScriptDebugConcurrencySummarySchema,
		Outcome:         outcome,
		OutcomeReasons:  reasons,
		Config:          plan.Options,
		ScriptID:        scriptID,
		ScriptName:      scriptName,
		ContentRevision: contentRevision,
		ContentHash:     contentHash,
		StartedAt:       &startedCopy,
		CompletedAt:     &completedCopy,
		ElapsedMs:       round2(elapsedMs),
		RampUpMs:        round2(rampUpMs),
		SteadyStateMs:   round2(steadyMs),
		VUsers:          vuserStats,
		Iterations:      iterStats,
		Totals:          totals,
		Transactions:    txRows,
		Requests:        reqRows,
		VUserRows:       vuserRows,
		ErrorGroups:     errorGroups,
		ErrorsTruncated: errorsTruncated,
		Timeline:        timeline,
		Evidence:        evidenceStats,
		Reconciliation:  reconciliation,
		Caveats:         caveats,
		Warnings:        warnings,
	}
}

// releaseSummaryAccumulators frees per-VUser and timeline statistical
// accumulators after BuildSummary completes while keeping shard slice lengths
// and bounded retention evidence intact for subsequent reads.
func (s *scriptDebugConcurrencySink) releaseSummaryAccumulators() {
	if s == nil {
		return
	}
	s.summaryReleased.Store(true)
	clearShard := func(shard *concurrencyVUserShard) {
		shard.mu.Lock()
		shard.requests = nil
		shard.transactions = nil
		shard.errorGroups = nil
		shard.pendingResults = nil
		shard.firstError = nil
		shard.mu.Unlock()
	}
	for i := range s.shards {
		clearShard(&s.shards[i])
	}
	clearShard(&s.lifecycleShard)

	s.timelineMu.Lock()
	s.timelineBuckets = nil
	s.timelineBudget = nil
	s.timelineMu.Unlock()

	s.retentionMu.Lock()
	s.errorSampleIDs = nil
	s.retentionMu.Unlock()
}

type concurrencyErrorAggregate struct {
	count           int64
	vusers          []int
	firstSeenOffset float64
	lastSeenOffset  float64
}

func (s *scriptDebugConcurrencySink) buildTimeline(
	elapsed time.Duration,
	vuIntervals []struct{ start, finish time.Time },
) []ScriptDebugConcurrencyTimelinePoint {
	s.timelineMu.Lock()
	defer s.timelineMu.Unlock()

	maxSec := int(elapsed / time.Second)
	for sec := range s.timelineBuckets {
		if sec > maxSec {
			maxSec = sec
		}
	}
	out := make([]ScriptDebugConcurrencyTimelinePoint, maxSec+1)
	for sec := 0; sec <= maxSec; sec++ {
		t0 := s.runStartedAt.Add(time.Duration(sec) * time.Second)
		t1 := t0.Add(time.Second)
		active := 0
		for _, iv := range vuIntervals {
			if !iv.start.IsZero() && iv.start.Before(t1) && (iv.finish.IsZero() || !iv.finish.Before(t0)) {
				active++
			}
		}
		pt := ScriptDebugConcurrencyTimelinePoint{
			SecondOffset: sec,
			Timestamp:    t0.UTC(),
			ActiveVUsers: active,
		}
		if b := s.timelineBuckets[sec]; b != nil {
			pt.Requests = b.requests
			pt.Failures = b.failures
			pt.Transactions = b.transactions
			if b.durations != nil {
				pt.RequestP95Ms = round2(b.durations.Quantile(0.95))
				pt.PercentileQuality = b.durations.PercentileQuality()
			}
		}
		out[sec] = pt
	}
	return out
}

func finalizeConcurrencyMetricRows(shardsByKey map[concurrencyMetricKey][]*concurrencyRowAccumulator) []ScriptDebugConcurrencyMetricRow {
	if len(shardsByKey) == 0 {
		return nil
	}
	rows := make([]ScriptDebugConcurrencyMetricRow, 0, len(shardsByKey))
	budget := newArchiveQuantileBudget()
	for key, shards := range shardsByKey {
		var (
			count       int64
			failures    int64
			interrupted int64
			bytes       int64
			sumMs       float64
			hasMinMax   bool
			minMs       float64
			maxMs       float64
			anySketch   bool
			errBreak    map[string]int64
		)
		for _, sh := range shards {
			count += sh.count
			failures += sh.failures
			interrupted += sh.interrupted
			bytes += sh.bytes
			sumMs += sh.sumMs
			if sh.hasMinMax {
				if !hasMinMax {
					minMs = sh.minMs
					maxMs = sh.maxMs
					hasMinMax = true
				} else {
					if sh.minMs < minMs {
						minMs = sh.minMs
					}
					if sh.maxMs > maxMs {
						maxMs = sh.maxMs
					}
				}
			}
			if sh.sketch != nil {
				anySketch = true
			}
			for errClass, c := range sh.errorBreakdown {
				if errBreak == nil {
					errBreak = make(map[string]int64, len(sh.errorBreakdown))
				}
				errBreak[errClass] += c
			}
		}
		var (
			p50, p90, p95, p99 float64
			quality            string
		)
		if count > 0 {
			if anySketch {
				merged := engine.NewDurationSketch()
				for _, sh := range shards {
					if sh.sketch != nil {
						merged.Merge(sh.sketch)
					}
					for _, ms := range sh.exactMs {
						merged.Add(ms)
					}
				}
				p50 = merged.Quantile(0.50)
				p90 = merged.Quantile(0.90)
				p95 = merged.Quantile(0.95)
				p99 = merged.Quantile(0.99)
				quality = percentileQualityApproximate
			} else {
				acc := newArchiveGateQuantileAccumulator(budget)
				for _, sh := range shards {
					for _, ms := range sh.exactMs {
						acc.Add(ms)
					}
				}
				p50 = acc.Quantile(0.50)
				p90 = acc.Quantile(0.90)
				p95 = acc.Quantile(0.95)
				p99 = acc.Quantile(0.99)
				quality = acc.PercentileQuality()
			}
		}
		avgMs := 0.0
		if count > 0 {
			avgMs = sumMs / float64(count)
		}
		rows = append(rows, ScriptDebugConcurrencyMetricRow{
			Name:              key.name,
			Phase:             key.phase,
			Count:             count,
			Failures:          failures,
			Interrupted:       interrupted,
			MinMs:             round2(minMs),
			AvgMs:             round2(avgMs),
			P50Ms:             round2(p50),
			P90Ms:             round2(p90),
			P95Ms:             round2(p95),
			P99Ms:             round2(p99),
			MaxMs:             round2(maxMs),
			Bytes:             bytes,
			PercentileQuality: quality,
			ErrorBreakdown:    errBreak,
		})
	}
	sort.Slice(rows, func(i, j int) bool {
		pi, pj := phaseOrder(rows[i].Phase), phaseOrder(rows[j].Phase)
		if pi != pj {
			return pi < pj
		}
		if rows[i].Count != rows[j].Count {
			return rows[i].Count > rows[j].Count
		}
		return rows[i].Name < rows[j].Name
	})
	return rows
}

func phaseOrder(phase string) int {
	switch phase {
	case "init":
		return 0
	case "action":
		return 1
	case "teardown":
		return 2
	default:
		return 3
	}
}

func appendUniqueInt(slice []int, v int) []int {
	for _, item := range slice {
		if item == v {
			return slice
		}
	}
	return append(slice, v)
}

func round2(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return math.Round(v*100) / 100
}

// NewLogHandler returns an slog.Handler routing engine/VUser logs into the
// concurrency retention buffer with level filtering and [VU N] tagging.
func (s *scriptDebugConcurrencySink) NewLogHandler() slog.Handler {
	return &concurrencySlogHandler{sink: s}
}

type concurrencySlogHandler struct {
	sink   *scriptDebugConcurrencySink
	attrs  []slog.Attr
	groups []string
}

func (h *concurrencySlogHandler) Enabled(_ context.Context, level slog.Level) bool {
	if h == nil || h.sink == nil || h.sink.evidenceUnavailable.Load() || h.sink.summaryReleased.Load() {
		return false
	}
	return debugLogLevelWeight(slogLevelToDebugLevel(level)) <= debugLogLevelWeight(h.sink.logLevel)
}

func (h *concurrencySlogHandler) Handle(_ context.Context, record slog.Record) error {
	if h == nil || h.sink == nil || h.sink.evidenceUnavailable.Load() || h.sink.summaryReleased.Load() {
		return nil
	}
	lvl := slogLevelToDebugLevel(record.Level)
	if debugLogLevelWeight(lvl) > debugLogLevelWeight(h.sink.logLevel) {
		return nil
	}
	var (
		vuID     *int
		iter     int
		category = "engine"
		kvParts  = make([]string, 0, len(h.attrs)+record.NumAttrs())
	)
	inspectAttr := func(attr slog.Attr) {
		key := attr.Key
		val := attr.Value.Resolve()
		switch key {
		case "vuser", "vuser_id":
			if val.Kind() == slog.KindInt64 {
				id := int(val.Int64())
				vuID = &id
			} else if val.Kind() == slog.KindUint64 {
				id := int(val.Uint64())
				vuID = &id
			}
			return
		case "iteration", "run_iteration":
			if val.Kind() == slog.KindInt64 {
				iter = int(val.Int64())
			}
		case "phase":
			if s := strings.TrimSpace(val.String()); s != "" {
				category = s
			}
		}
		if key == "group" && strings.TrimSpace(category) == "engine" {
			return
		}
		valStr := h.sink.scrubText(val.String())
		kvParts = append(kvParts, key+"="+valStr)
	}
	for _, a := range h.attrs {
		inspectAttr(a)
	}
	record.Attrs(func(a slog.Attr) bool {
		inspectAttr(a)
		return true
	})

	msg := h.sink.scrubText(strings.TrimSpace(record.Message))
	raw := strings.Join(kvParts, " ")

	h.sink.retentionMu.Lock()
	if !h.sink.evidenceUnavailable.Load() && !h.sink.summaryReleased.Load() {
		h.sink.retention.appendLog(h.sink.logLevel, lvl, category, msg, raw, vuID, iter, nil, record.Time)
	}
	h.sink.retentionMu.Unlock()
	return nil
}

func (h *concurrencySlogHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	if len(attrs) == 0 {
		return h
	}
	c := *h
	c.attrs = make([]slog.Attr, len(h.attrs)+len(attrs))
	copy(c.attrs, h.attrs)
	copy(c.attrs[len(h.attrs):], attrs)
	return &c
}

func (h *concurrencySlogHandler) WithGroup(name string) slog.Handler {
	if name == "" {
		return h
	}
	c := *h
	c.groups = append(append([]string(nil), h.groups...), name)
	return &c
}

func slogLevelToDebugLevel(level slog.Level) string {
	switch {
	case level < slog.LevelInfo:
		return "debug"
	case level < slog.LevelWarn:
		return "info"
	case level < slog.LevelError:
		return "warn"
	default:
		return "error"
	}
}
