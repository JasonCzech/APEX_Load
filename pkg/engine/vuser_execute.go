package engine

// vuser_execute.go — split from vuser.go (same package, behavior-preserving).

import (
	"bytes"
	"context"
	cryptorand "crypto/rand"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"runtime/debug"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/protocol"
	"github.com/jasonczech/apexload/pkg/protocol/messaging"
	apptelemetry "github.com/jasonczech/apexload/pkg/telemetry"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

// interruptedByStop reports whether the run is stopping under this VUser: a
// graceful or hard stop, an abort, the end of the run, or ramp-down shedding
// the VUser. Replay keeps its own record of a stop.
func (vu *VUser) interruptedByStop() bool {
	if vu == nil || vu.replayRuntime != nil {
		return false
	}
	return (vu.HardStopCtx != nil && vu.HardStopCtx.Err() != nil) ||
		(vu.ActionBoundaryCtx != nil && vu.ActionBoundaryCtx.Err() != nil)
}

// hardStopped reports whether the run's hard-stop context has ended: an
// abort, a hard stop or the end of the run, which cut in-flight work off.
// A graceful stop or scale-down only ends the action boundary; the current
// action keeps running under HardStopCtx and its outcome is real.
func (vu *VUser) hardStopped() bool {
	return vu != nil && vu.HardStopCtx != nil && vu.HardStopCtx.Err() != nil
}

// cutOffByStop reports whether a failure is only the stop ending the request
// in flight. Timeouts are failures of the system under test, and a deadline
// counts as the stop only when the run's own hard-stop context ran out.
func (vu *VUser) cutOffByStop(message string) bool {
	if !vu.interruptedByStop() {
		return false
	}
	message = strings.ToLower(message)
	if strings.Contains(message, "timeout") {
		return false
	}
	if strings.Contains(message, "context canceled") ||
		strings.Contains(message, "request canceled") ||
		strings.Contains(message, "operation was canceled") {
		return true
	}
	return strings.Contains(message, "context deadline exceeded") && vu.hardStopped()
}

func (vu *VUser) recordResult(result *protocol.Result, errCfg dsl.ErrorHandlingConfig, logCfg dsl.LogConfig) error {
	return vu.recordResultWithDebugMeta(result, errCfg, logCfg, nil)
}

func (vu *VUser) recordResultWithDebugMeta(result *protocol.Result, errCfg dsl.ErrorHandlingConfig, logCfg dsl.LogConfig, debugMeta *debugActionMeta) error {
	if result == nil {
		return nil
	}
	// A request cut off by the run stopping is not an error of the system
	// under test; counting it put a burst of errors (often 100% of a final,
	// otherwise empty sample) at the end of every stopped run. LoadRunner
	// likewise leaves work caught in progress at stop out of the results.
	if !result.Success && vu.cutOffByStop(result.ErrorMessage) {
		if result.ProtocolEvidence != nil {
			delete(result.ProtocolEvidence, "__llm_assistant_text")
			if len(result.ProtocolEvidence) == 0 {
				result.ProtocolEvidence = nil
			}
		}
		if !result.BusinessTransaction && result.SampleKind != "child" && result.DependencyType != "websocket" {
			vu.lastLLMConversationAction = nil
			vu.lastLLMConversationTurn = nil
		}
		return nil
	}
	if vu.Script != nil && len(vu.Script.Config.Results.CSVExports) > 0 {
		result.CSVExportIDs = []string{}
		for _, export := range vu.Script.Config.Results.CSVExports {
			if result.ActionName == export.ActionName {
				result.CSVExportIDs = append(result.CSVExportIDs, export.ID)
			}
		}
	}
	declaredTransactionName := ""
	if result.BusinessTransaction {
		declaredTransactionName = result.ActionName
	}
	// CorrelationEvidence is a replay-only, pre-scrub side channel. No metrics or
	// ResultSink implementation may retain it, even accidentally in-process.
	result.CorrelationEvidence = nil
	result.AuthoredStep = result.AuthoredStep.Clone()
	result.Group = vu.Group
	result.VUserID, result.Iteration, result.VUserLifetime = vu.ID, vu.currentIteration.Load(), vu.lifetime
	if result.ClientMetrics != nil && result.ClientMetrics.Device != nil {
		result.ClientMetrics.Device.Sampler = vu.deviceSampler
	}
	if result.Region == "" {
		result.Region = vu.Region
	}
	if result.Phase == "" {
		result.Phase = vu.resultPhase
	}
	if result.NetworkProfile == "" && vu.Script != nil {
		result.NetworkProfile = networkProfileLabel(vu.Script.Config.WebRuntime.NetworkSimulation)
	}
	if vu.asyncDispatchActive() {
		// Async-dispatch work (callback steps, and parallel branches started
		// from a callback) is marked so the report's time anatomy keeps it out
		// of the script's transactions, as it never joins one that was open
		// when the dispatch began (sourceTransactionTakes).
		if result.ProtocolEvidence == nil {
			result.ProtocolEvidence = map[string]any{}
		}
		result.ProtocolEvidence["async_dispatch"] = true
		// The epoch names the dispatch, so the report lets only a
		// transaction opened in the same dispatch claim this row.
		if vu.asyncDispatchEpoch > 0 {
			result.ProtocolEvidence[asyncDispatchEpochEvidence] = int64(vu.asyncDispatchEpoch)
		}
	}
	vu.noteSourceTransactionLLM(result)
	convErr := vu.appendLLMConversationTurn(result)
	extractionErr := vu.mergeExtractions(result)
	if extractionErr == nil && convErr != nil {
		extractionErr = convErr
	}
	if err := extractionErr; err != nil {
		result.Success = false
		result.ExtractionsIncomplete = true
		result.Extractions = nil
		if result.ErrorMessage == "" {
			result.ErrorMessage = "extraction retention failed: " + err.Error()
		} else {
			result.ErrorMessage += "; extraction retention failed: " + err.Error()
		}
	}
	// Phases and the trace exemplar are noted once Success is final: a
	// retention failure above fails this request, and the exemplar's failed
	// flag must see that, as a parallel branch's sink (which records after
	// recordResult) already does.
	vu.noteSourceTransactionPhases(result)
	if vu.runtimeCredentialRedactionError() != nil {
		clearUnredactableResultEvidence(result)
	}
	retainResponseBody := shouldRetainResultResponseBody(result, logCfg)
	publicationConfig := vu.resultPublicationRedactionConfig()
	// Concurrent workers retain exact raw outputs until source-ordered merge.
	// A complete joined matcher governs their public projection independently;
	// failed joined admission cannot publish neutral replicas of unseen tokens.
	if vu.resultPublicationUnavailable() {
		result.Extractions = nil
		result.ExtractionsIncomplete = true
		if result.ProtocolEvidence == nil {
			result.ProtocolEvidence = make(map[string]any)
		}
		result.ProtocolEvidence["concurrent_group_extractions_omitted"] = true
	}
	scrubSensitiveStructuredResult(result, publicationConfig)
	scrubSensitiveResultWithOptions(result, publicationConfig, retainResponseBody)
	boundResultEvidence(result)
	result.PropertyDimensions = withDeviceTransition(vu.resultPropertyDimensions(result.Extractions), result)
	// A failure the target did not cause is interrupted: one recorded once the
	// VUser was stopping, or the generator's own resource limit closing or
	// refusing a browser context to protect itself.
	result.Interrupted = !result.Success && (vu.interruptedFailure() || ClassifyError(result.StatusCode, result.ErrorMessage, false) == ErrorClassResourceLimit)
	metricResult := vu.metricResultWithDeclaredIdentity(result, declaredTransactionName)
	if result.BusinessTransaction {
		// Streamed adapters (notably java_vuser) emit completed business
		// transactions as child results. Route those through the same cumulative
		// transaction accounting as synthetic transactions while retaining the
		// ordinary ResultSink call below exactly once. Some sinks already interpret
		// BusinessTransaction in RecordResult, so also calling TransactionSink here
		// would duplicate their transaction records.
		vu.Metrics.RecordTransactionResult(metricResult)
		vu.noteIterationTransaction(metricResult)
	} else {
		vu.Metrics.Record(metricResult)
	}
	vu.handleSnapshot(result, errCfg)
	if vu.ResultSink != nil {
		_ = vu.ResultSink.RecordResult(result)
	}
	if vu.debugSink != nil && !result.BusinessTransaction && (debugMeta == nil || !debugMeta.SuppressDebugEvent) && (vu.debugSampled || !result.Success) {
		vu.emitDebugActionEvent(result, debugMeta)
	}
	return extractionErr
}

// Explicit aggregation keys remain internal metric identity even when public
// runtime evidence is unavailable. No request/source detail is restored.
func (vu *VUser) metricResultWithDeclaredIdentity(result *protocol.Result, transactionName string) *protocol.Result {
	if result == nil || !vu.resultPublicationUnavailable() {
		return result
	}
	copy := *result
	copy.Group = vu.Group
	if result.BusinessTransaction && transactionName != "" {
		copy.ActionName = transactionName
	}
	return &copy
}

// clearUnredactableResultEvidence omits a result's public evidence when no
// complete redaction matcher exists. The structural markers the phase rollup
// and the report's claim rule read survive the wipe, as fixed enum / bool /
// epoch values that no adapter or authored text can shape: the cache-hit
// marker (resultResolvedLocally), so a cache hit is not counted unsplit and
// does not discard its transaction's TTFB, and the async markers
// (resultOutsideSourceTransactions, async_dispatch_epoch), so the archived row
// is claimed exactly as the engine already rolled it up. The conversation id
// is withheld; only its presence is kept, which is all either reader uses.
func clearUnredactableResultEvidence(result *protocol.Result) {
	if result == nil {
		return
	}
	// omitConcurrentPublicEvidence keeps the structural markers itself.
	omitConcurrentPublicEvidence(result)
	result.Success = false
	result.ActionName = "Action evidence unavailable"
	result.ErrorMessage = "runtime credential redaction failed"
	result.CorrelationEvidence = nil
	result.ExtractionsIncomplete = true
	result.Extractions = nil
}

// unredactableStructuralEvidence returns the non-sensitive structural
// protocol_evidence markers clearUnredactableResultEvidence carries over.
func unredactableStructuralEvidence(result *protocol.Result) map[string]any {
	kept := map[string]any{}
	evidence := result.ProtocolEvidence
	if source, ok := evidence["response_content_source"].(string); ok && strings.EqualFold(strings.TrimSpace(source), "cache") {
		kept["response_content_source"] = "cache"
	}
	if dispatch, ok := evidence["async_dispatch"].(bool); ok && dispatch {
		kept["async_dispatch"] = true
	}
	if epoch, ok := evidence[asyncDispatchEpochEvidence].(int64); ok && epoch > 0 {
		kept[asyncDispatchEpochEvidence] = epoch
	}
	if _, ok := evidence["async_conversation"]; ok {
		kept["async_conversation"] = true
	}
	if background, ok := evidence["background_request"].(bool); ok && background {
		kept["background_request"] = true
	}
	return kept
}

func shouldRetainResultResponseBody(result *protocol.Result, logCfg dsl.LogConfig) bool {
	if result == nil || result.ResponseBody == "" {
		return false
	}
	if !result.Success || result.Snapshot != nil {
		return true
	}
	return logConfigRetainsSuccessfulResponseBody(logCfg)
}

func logConfigRetainsSuccessfulResponseBody(logCfg dsl.LogConfig) bool {
	if strings.ToLower(strings.TrimSpace(logCfg.Level)) != logLevelExtended {
		return false
	}
	for _, option := range logCfg.ExtendedOptions {
		if strings.TrimSpace(option) == "data_returned" {
			return true
		}
	}
	return false
}

// newVUserLifetime is a random, non-zero identity for one VUser lifetime
// (63 bits, so it survives signed storage).
func newVUserLifetime() uint64 {
	var raw [8]byte
	for {
		if _, err := cryptorand.Read(raw[:]); err != nil {
			return uint64(time.Now().UnixNano()) >> 1
		}
		if value := binary.BigEndian.Uint64(raw[:]) >> 1; value != 0 {
			return value
		}
	}
}

// recordTransactionSpan is recordTransaction for a transaction whose
// duration excludes time (think time inside it): the row starts at its real
// start and carries its wall-clock span.
func (vu *VUser) recordTransactionSpan(name string, duration time.Duration, success bool, source *protocol.Result, startedAt time.Time) *protocol.Result {
	if startedAt.IsZero() {
		return vu.recordTransaction(name, duration, success, source)
	}
	vu.transactionSpanStart = startedAt
	defer func() { vu.transactionSpanStart = time.Time{} }()
	return vu.recordTransaction(name, duration, success, source)
}

func (vu *VUser) recordTransaction(name string, duration time.Duration, success bool, source *protocol.Result) *protocol.Result {
	// A transaction the stop cut off is incomplete, not failed (its requests up
	// to the stop are still recorded). Without a failure message, only a hard
	// stop explains it: during a graceful stop the action runs to completion,
	// so its failure is real and still counts.
	if !success && vu.interruptedByStop() {
		if source != nil && source.ErrorMessage != "" {
			if vu.cutOffByStop(source.ErrorMessage) {
				return nil
			}
		} else if vu.hardStopped() {
			return nil
		}
	}
	name = strings.TrimSpace(name)
	if name == "" {
		name = "transaction"
	}
	if duration < 0 {
		duration = 0
	}
	tx := &protocol.Result{
		ActionName:          name,
		BusinessTransaction: true,
		Group:               vu.Group,
		Region:              vu.Region,
		Phase:               vu.resultPhase,
		StartTime:           time.Now().Add(-duration),
		Duration:            duration,
		Success:             success,
		VUserID:             vu.ID,
		Iteration:           vu.currentIteration.Load(),
		VUserLifetime:       vu.lifetime,
	}
	if source != nil {
		tx.WorkerDuration = source.WorkerDuration
		tx.StartTime = source.StartTime
		if tx.StartTime.IsZero() {
			tx.StartTime = time.Now().Add(-duration)
		}
		// A source synthesized for a transaction (a failure, a phase or LLM
		// rollup) never went through recordResult, so it may carry no region
		// or network profile; keep the VUser's rather than blanking them.
		if source.Region != "" {
			tx.Region = source.Region
		}
		tx.CorrelationID = source.CorrelationID
		tx.TraceContext = source.TraceContext
		tx.TraceLinks, tx.TraceLinksTruncated = source.TraceLinks, source.TraceLinksTruncated
		if source.NetworkProfile != "" {
			tx.NetworkProfile = source.NetworkProfile
		}
		tx.DependencyType = source.DependencyType
		tx.DependencyTarget = source.DependencyTarget
		// A source's phases are bounded to the transaction's duration: an
		// aggregate of overlapping requests (a concurrent http_sequence) sums
		// serial phase time that can exceed the group's wall time. The rule is
		// the authored rollups' (sourceTransactionPhaseRollup.boundedTo):
		// scale, never clamp in phase order. A single request already fits.
		// An aggregate whose children include one that took time without a
		// first byte (a timeout, a TTFB-less protocol step) reports no TTFB,
		// as an authored rollup does (sequenceUnsplitChildren).
		phases := sourceTransactionPhaseRollup{dns: source.DNSTime, connect: source.ConnectTime, tls: source.TLSTime, ttfb: source.TTFB, unsplit: sequenceUnsplitChildren(source)}
		tx.DNSTime, tx.ConnectTime, tx.TLSTime, tx.TTFB = phases.boundedTo(duration)
		tx.BytesSent = source.BytesSent
		tx.BytesReceived = source.BytesReceived
		tx.StatusCode = source.StatusCode
		tx.ErrorMessage = source.ErrorMessage
		tx.Extractions = source.Extractions
		tx.PropertyDimensions = source.PropertyDimensions
		tx.ServerTelemetry = source.ServerTelemetry
		if source.ServerTelemetry != nil && source.ServerTelemetry.JavaHTTP != nil {
			telemetry := *source.ServerTelemetry
			telemetry.JavaHTTP = nil // Keep versioned action diagnostics out of the wrapper population.
			tx.ServerTelemetry = &telemetry
		}
		tx.DeviceTransition = source.DeviceTransition
		tx.DeviceTransitions = source.DeviceTransitions
		tx.DeviceNotTimed = source.DeviceNotTimed
		tx.DeviceIdleWait = source.DeviceIdleWait
		tx.DeviceLaunch = source.DeviceLaunch
		tx.DeviceLaunches = source.DeviceLaunches
		tx.SourceStepID = source.SourceStepID
		tx.SourceStepIndex = source.SourceStepIndex
		tx.SourceAction = source.SourceAction
		tx.SourceActionName = source.SourceActionName
		tx.SourceTransaction = source.SourceTransaction
		tx.SourceProfile = source.SourceProfile
		tx.SourcePath = source.SourcePath
		tx.Hierarchy = source.Hierarchy
		tx.AuthoredStep = source.AuthoredStep.Clone()
		if source.Phase != "" {
			tx.Phase = source.Phase
		}
	}
	if tx.AuthoredStep == nil {
		tx.AuthoredStep = vu.currentBrowserAuthoredStep()
	}
	if tx.NetworkProfile == "" && vu.Script != nil {
		tx.NetworkProfile = networkProfileLabel(vu.Script.Config.WebRuntime.NetworkSimulation)
	}
	if !success && tx.ErrorMessage == "" {
		tx.ErrorMessage = "transaction failed"
	}
	if epoch := vu.transactionDispatchEpoch(); epoch > 0 {
		tx.ProtocolEvidence = map[string]any{asyncDispatchEpochEvidence: int64(epoch)}
	}
	if start := vu.transactionSpanStart; !start.IsZero() {
		tx.StartTime = start
		if elapsed := time.Since(start); elapsed > duration {
			tx.WallElapsed = elapsed
		}
	}
	// Transaction-only execution paths (notably http_sequence aggregates) do
	// not pass through recordResult. Apply the same detach, exact-secret
	// redaction, and evidence bounds before either metrics or archive sinks can
	// retain adapter-controlled metadata or error text.
	var debugTransaction *protocol.Result
	if vu.unredactedDebug {
		detached := *tx
		debugTransaction = &detached
	}
	if vu.runtimePublicationUnavailable() {
		clearUnredactableResultEvidence(tx)
	} else if vu.concurrentPublicationUnavailable {
		omitConcurrentPublicEvidence(tx)
		tx.Extractions = nil
		tx.ExtractionsIncomplete = true
		if tx.ProtocolEvidence == nil {
			tx.ProtocolEvidence = make(map[string]any)
		}
		tx.ProtocolEvidence["concurrent_group_extractions_omitted"] = true
	}
	publicationConfig := vu.resultPublicationRedactionConfig()
	scrubSensitiveStructuredResult(tx, publicationConfig)
	scrubSensitiveResultWithOptions(tx, publicationConfig, false)
	boundResultEvidence(tx)
	if vu.markIterationNotTimed {
		tx.DeviceNotTimed = true
	}
	tx.PropertyDimensions = withDeviceTransition(vu.resultPropertyDimensions(tx.Extractions), tx)
	vu.markTransactionIdleWait(tx)
	tx.Interrupted = !tx.Success && vu.interruptedFailure()
	tx.EndsIteration = vu.endingIteration && !tx.Interrupted
	if vu.Metrics != nil {
		vu.Metrics.RecordTransactionResult(vu.metricResultWithDeclaredIdentity(tx, name))
		vu.noteIterationTransaction(tx)
	}
	if sink, ok := vu.ResultSink.(TransactionSink); ok {
		_ = sink.RecordTransaction(tx)
	}
	if debugTransaction != nil {
		return debugTransaction
	}
	return tx
}

// interruptedFailure reports whether a failure being recorded may be the
// stop's rather than the target's: the in-flight action's context was
// cancelled (a hard stop, or Run's context when there is no hard-stop
// context), or a stop or goal boundary is abandoning the iteration.
func (vu *VUser) interruptedFailure() bool {
	if vu.abandoning {
		return true
	}
	ctx := vu.HardStopCtx
	if ctx == nil {
		ctx = vu.runCtx
	}
	return ctx != nil && ctx.Err() != nil
}

// recordAbandonedTransaction records the failed transaction a stop or goal
// boundary leaves behind; it is marked interrupted.
func (vu *VUser) recordAbandonedTransaction(name string, duration time.Duration, source *protocol.Result) *protocol.Result {
	vu.abandoning = true
	defer func() { vu.abandoning = false }()
	return vu.recordTransaction(name, duration, false, source)
}

func (vu *VUser) iterationTransactionName() string {
	if vu != nil && vu.Script != nil {
		if name := strings.TrimSpace(vu.Script.Name); name != "" {
			return name
		}
	}
	return "script_iteration"
}

// The config.run_logic.auto_transactions modes the runtime acts on; any other
// value behaves as none. The catalog offers exactly these.
const (
	autoTransactionsNone         = "none"
	autoTransactionsPerAction    = "per_action"
	autoTransactionsPerIteration = "per_iteration"
)

// The config.log.level values the runtime acts on: disabled discards VUser
// logs, extended adds per-action detail, and anything else logs as standard.
const (
	logLevelDisabled = "disabled"
	logLevelStandard = "standard"
	logLevelExtended = "extended"
)

func normalizeAutoTransactionMode(value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	if value == "" {
		return autoTransactionsNone
	}
	return value
}

func scriptHasExplicitTransactions(script *dsl.Script) bool {
	if script == nil {
		return false
	}
	return actionsHaveExplicitTransactions(script.Init) ||
		actionsHaveExplicitTransactions(script.Actions) ||
		actionsHaveExplicitTransactions(script.Teardown)
}

// actionsHaveExplicitTransactions recurses into control-flow bodies
// (control_if/control_loop steps and else branches) so a transaction-emitting
// action wrapped in a loop still suppresses the automatic whole-iteration
// transaction, matching the sibling persistent-lifecycle detectors.
func actionsHaveExplicitTransactions(actions []dsl.Action) bool {
	for _, action := range actions {
		switch dsl.CanonicalActionType(strings.ToLower(strings.TrimSpace(action.Type))) {
		case "source_transaction", "transaction":
			return true
		case "java_vuser_run":
			// Java Vuser imports execute LoadRunner transaction calls inside the
			// governed JVM runner. The importer marks actions whose source contains
			// those calls so their streamed business-transaction samples do not also
			// acquire an automatic whole-iteration transaction.
			if emits, _ := action.Metadata["emits_business_transactions"].(bool); emits {
				return true
			}
		case "http_sequence":
			// Every sequence emits a logical aggregate transaction unless an
			// actually-open source transaction owns it at runtime. Treating only
			// metadata-bearing sequences as explicit lets the default automatic
			// iteration transaction consume the same goal slot first and either
			// double-count or suppress the sequence aggregate. A transparent
			// group records none, so it leaves the iteration transaction alone.
			if dsl.HTTPSequenceRecordsTransaction(action) {
				return true
			}
		}
		if action.Control != nil {
			for _, branch := range action.Control.ActionBranches() {
				if actionsHaveExplicitTransactions(branch.Actions) {
					return true
				}
			}
		}
	}
	return false
}

// actionsMayEmitBusinessTransactions reports whether an action can stream
// adapter-owned business transactions. The first emitted transaction reserves
// capacity before pacing, just like action/source/sequence transactions, so an
// exact goal cannot leave a VUser sleeping before work it is already entitled
// to finish.
func actionsMayEmitBusinessTransactions(actions []dsl.Action) bool {
	for _, action := range actions {
		if actionEmitsBusinessTransactions(action) {
			return true
		}
		if action.Control != nil {
			for _, branch := range action.Control.ActionBranches() {
				if actionsMayEmitBusinessTransactions(branch.Actions) {
					return true
				}
			}
		}
	}
	return false
}

func actionEmitsBusinessTransactions(action dsl.Action) bool {
	emits, _ := action.Metadata["emits_business_transactions"].(bool)
	return emits
}

// actionsMayRecordActionTransaction reports whether an iteration can reach an
// action that acquires a per-action transaction slot. It is used only to decide
// whether the next iteration can safely carry one atomic reservation across
// pacing; engine-only actions never consume such a reservation.
func actionsMayRecordActionTransaction(actions []dsl.Action) bool {
	for _, action := range actions {
		actionType := strings.TrimSpace(action.Type)
		switch strings.ToLower(actionType) {
		case "control_if", "control_switch", "control_loop":
			if action.Control != nil {
				for _, branch := range action.Control.ActionBranches() {
					if actionsMayRecordActionTransaction(branch.Actions) {
						return true
					}
				}
			}
			continue
		case "http_sequence":
			return true
		}
		if spec, ok := dsl.SpecForActionType(dsl.CanonicalActionType(actionType)); ok && spec.EngineAction() {
			continue
		}
		return true
	}
	return false
}

// actionsMayRecordHTTPSequenceTransaction reports whether an iteration can
// reach a logical HTTP sequence. A sequence records its own aggregate
// transaction unless a matching source transaction is actually open at
// runtime, so it must reserve goal capacity before TPS/final-iteration pacing
// even when auto_transactions is "none".
func actionsMayRecordHTTPSequenceTransaction(actions []dsl.Action) bool {
	for _, action := range actions {
		if strings.EqualFold(strings.TrimSpace(action.Type), "http_sequence") && dsl.HTTPSequenceRecordsTransaction(action) {
			return true
		}
		if action.Control != nil {
			for _, branch := range action.Control.ActionBranches() {
				if actionsMayRecordHTTPSequenceTransaction(branch.Actions) {
					return true
				}
			}
		}
	}
	return false
}

// actionsMayRecordSourceTransaction reports whether an iteration can reach an
// explicit LoadRunner transaction boundary or an immediate lr_set_transaction.
// Starts normally claim the slot; ends also need a reservation when their
// matching start ran in init.
func actionsMayRecordSourceTransaction(actions []dsl.Action) bool {
	for _, action := range actions {
		if sourceTransactionStarts(action) || sourceTransactionEnds(action) ||
			sourceTransactionRecordsImmediate(action) {
			return true
		}
		if action.Control != nil {
			for _, branch := range action.Control.ActionBranches() {
				if actionsMayRecordSourceTransaction(branch.Actions) {
					return true
				}
			}
		}
	}
	return false
}

// sourceTransactionName extracts the transaction name from action or result
// metadata, accepting the legacy "loadrunner_transaction" key so scripts
// persisted before the enterprise-archive rename keep their transaction
// grouping.
func sourceTransactionName(metadata map[string]any) string {
	if name := sourceMetadataString(metadata, "source_transaction"); name != "" {
		return name
	}
	return sourceMetadataString(metadata, "loadrunner_transaction")
}

func networkProfileLabel(config dsl.NetworkSimulationConfig) string {
	switch strings.TrimSpace(config.Mode) {
	case "preset":
		if config.Preset != "" {
			return "preset:" + config.Preset
		}
		return "preset"
	case "custom":
		parts := make([]string, 0, 4)
		if config.BandwidthKbps > 0 {
			parts = append(parts, fmt.Sprintf("bandwidth=%dkbps", config.BandwidthKbps))
		}
		if config.LatencyMs > 0 {
			parts = append(parts, fmt.Sprintf("latency=%dms", config.LatencyMs))
		}
		if config.JitterMs > 0 {
			parts = append(parts, fmt.Sprintf("jitter=%dms", config.JitterMs))
		}
		if config.PacketLossPct > 0 {
			parts = append(parts, fmt.Sprintf("loss=%.2g%%", config.PacketLossPct))
		}
		if len(parts) == 0 {
			return "custom"
		}
		return "custom:" + strings.Join(parts, ",")
	case "max":
		return "max"
	default:
		return ""
	}
}

func (vu *VUser) waitAtRendezvous(ctx context.Context, action dsl.Action) error {
	spec, err := dsl.ParseDistributedRendezvous(action)
	if err != nil {
		return err
	}
	if spec != nil {
		return vu.waitAtDistributedRendezvous(ctx, *spec)
	}
	participants := vu.TotalVUsers
	if participants <= 0 {
		participants = 1
	}
	if count, ok := actionParamInt(action.Params, "count"); ok {
		participants = count
	}
	timeout := time.Duration(0)
	if action.Params != nil {
		if timeoutValue, present := action.Params["timeout_ms"]; present {
			var err error
			timeout, err = protocol.BoundedMilliseconds(timeoutValue, 0, dsl.MaxConfiguredProtocolTimeout)
			if err != nil {
				return fmt.Errorf("rendezvous timeout_ms %w", err)
			}
		}
	}
	key := action.Name
	if configuredKey, ok := actionParamString(action.Params, "key"); ok {
		key = configuredKey
	}
	return vu.Rendezvous.Wait(ctx, key, participants, timeout)
}

// safeProtoExecute invokes the protocol adapter's Execute, converting a panic
// into an error. A buggy adapter (nil dereference, index out of range, …) thus
// fails the action — flowing through the normal error / continue-on-error path,
// at worst aborting the current iteration to teardown — instead of unwinding the
// goroutine and crashing the whole generator process along with every other
// concurrent VUser and test on the pod.
func (vu *VUser) safeProtoExecute(ctx context.Context, action *protocol.Action) (result *protocol.Result, err error) {
	return vu.safeProtoExecuteStream(ctx, action, nil)
}

func (vu *VUser) safeProtoExecuteStream(ctx context.Context, action *protocol.Action, emit func(*protocol.Result) error) (result *protocol.Result, err error) {
	if vu.bodyResolutionError != nil {
		return nil, fmt.Errorf("refusing to execute action with invalid structured body: %w", vu.bodyResolutionError)
	}
	if len(vu.unresolvedParameterRefs) > 0 || actionContainsUnresolvedParameterExceptBody(action, vu.structuredBodyResolvedAction == action) {
		// Name the offending reference when resolveAction recorded one, so the
		// diagnostic points at the specific binding instead of only the action.
		if refs := dedupeTemplateRefs(vu.unresolvedParameterRefs); len(refs) > 0 {
			return nil, fmt.Errorf("refusing to execute action %q with an unresolved {{param.*}} reference: %s (check the parameter data source and column binding)",
				action.Name, strings.Join(refs, ", "))
		}
		return nil, fmt.Errorf("refusing to execute action %q with an unresolved {{param.*}} reference", action.Name)
	}
	defer func() {
		if r := recover(); r != nil {
			result = nil
			actionName := ""
			if action != nil {
				actionName = action.Name
			}
			protoName := ""
			if vu.Script != nil {
				protoName = vu.Script.Protocol
			}
			err = fromAdapterPanic(deviceScript(vu.Script), fmt.Sprintf("protocol %q executing action %q", protoName, actionName),
				fmt.Errorf("protocol %q panicked executing action %q: %v\n%s", protoName, actionName, r, debug.Stack()))
		}
	}()
	if streaming, ok := vu.Proto.(protocol.StreamingProtocol); ok {
		if emit == nil {
			emit = func(*protocol.Result) error { return nil }
		}
		return streaming.ExecuteStream(ctx, action, emit)
	}
	result, err = vu.Proto.Execute(ctx, action)
	return result, fromAdapter(err != nil && deviceScript(vu.Script), err)
}

const unresolvedParamToken = "{{param."

// containsUnresolvedParamToken reports whether s contains "{{param." in any
// letter case. Allocation-free by design: this runs on every action of every
// iteration of every VUser, so the obvious strings.Contains(strings.ToLower(s))
// would copy each multi-KB request body on the hot path.
func containsUnresolvedParamToken(s string) bool {
	for i := 0; i+len(unresolvedParamToken) <= len(s); {
		next := strings.Index(s[i:], "{{")
		if next < 0 {
			return false
		}
		i += next
		if i+len(unresolvedParamToken) <= len(s) && strings.EqualFold(s[i:i+len(unresolvedParamToken)], unresolvedParamToken) {
			return true
		}
		i += 2
	}
	return false
}

var (
	unresolvedParamOpenBytes  = []byte("{{")
	unresolvedParamTokenBytes = []byte(unresolvedParamToken)
)

// bytesContainUnresolvedParamToken is the []byte twin of the scan above, used
// for request bodies so the hot path never converts a multi-KB body to string.
func bytesContainUnresolvedParamToken(b []byte) bool {
	for i := 0; i+len(unresolvedParamTokenBytes) <= len(b); {
		next := bytes.Index(b[i:], unresolvedParamOpenBytes)
		if next < 0 {
			return false
		}
		i += next
		if i+len(unresolvedParamTokenBytes) <= len(b) && bytes.EqualFold(b[i:i+len(unresolvedParamTokenBytes)], unresolvedParamTokenBytes) {
			return true
		}
		i += 2
	}
	return false
}

func anyStringContainsUnresolvedParam(values ...string) bool {
	for _, value := range values {
		if containsUnresolvedParamToken(value) {
			return true
		}
	}
	return false
}

func stringMapContainsUnresolvedParam(values map[string]string) bool {
	for key, value := range values {
		if containsUnresolvedParamToken(key) || containsUnresolvedParamToken(value) {
			return true
		}
	}
	return false
}

// anyValueContainsUnresolvedParam walks the dynamically-typed params/metadata
// containers. Depth is bounded by the DSL's own nesting limits.
func anyValueContainsUnresolvedParam(value any) bool {
	switch typed := value.(type) {
	case nil:
		return false
	case string:
		return containsUnresolvedParamToken(typed)
	case []byte:
		return containsUnresolvedParamToken(string(typed))
	case map[string]any:
		for key, item := range typed {
			if containsUnresolvedParamToken(key) || anyValueContainsUnresolvedParam(item) {
				return true
			}
		}
	case map[string]string:
		return stringMapContainsUnresolvedParam(typed)
	case []any:
		for _, item := range typed {
			if anyValueContainsUnresolvedParam(item) {
				return true
			}
		}
	case []string:
		return anyStringContainsUnresolvedParam(typed...)
	}
	return false
}

// actionContainsUnresolvedParameter fails an action closed when interpolation
// left a literal {{param.*}} reference behind, rather than sending the template
// text to the target.
//
// Every string-bearing field is walked explicitly. The previous json.Marshal
// catch-all was both slower (a full encode plus two whole-body lowercase copies
// per action — measured at ~15.7us and 21KB allocated for a 3KB body) and
// blind to the nine `json:"-"` fields, so unresolved refs in RedactedHeaders /
// RedactedParams / RedactedAuth / RedactedSOAP slipped through. Coverage is
// held to the struct by TestActionUnresolvedParameterScanCoversEveryStringField,
// which fails if protocol.Action grows a string-bearing field this misses.
func actionContainsUnresolvedParameter(action *protocol.Action) bool {
	return actionContainsUnresolvedParameterExceptBody(action, false)
}

func actionContainsUnresolvedParameterExceptBody(action *protocol.Action, skipResolvedBody bool) bool {
	if action == nil {
		return false
	}
	if anyStringContainsUnresolvedParam(
		action.Name, action.Type, action.Method, action.BodyEncoding,
		action.Target, action.RedactedTarget,
		action.Selector, action.RedactedSelector,
		action.Value, action.RedactedValue,
		action.HierarchyPath, action.PageName,
		action.MessageDetailMode,
		action.ThinkTime.Type,
	) {
		return true
	}
	if !skipResolvedBody && (bytesContainUnresolvedParamToken(action.Body) || bytesContainUnresolvedParamToken(action.RedactedBody)) {
		return true
	}
	if stringMapContainsUnresolvedParam(action.Headers) ||
		stringMapContainsUnresolvedParam(action.RedactedHeaders) ||
		stringMapContainsUnresolvedParam(action.DefaultHeaders) {
		return true
	}
	for _, list := range []protocol.HeaderList{
		action.HeaderList,
		action.RedactedHeaderList,
		action.DefaultHeaderList,
	} {
		for _, entry := range list {
			if anyStringContainsUnresolvedParam(entry.Name, entry.Value) {
				return true
			}
		}
	}
	for _, values := range []map[string]any{action.Params, action.RedactedParams} {
		for key, item := range values {
			if containsUnresolvedParamToken(key) || anyValueContainsUnresolvedParam(item) {
				return true
			}
		}
	}
	for key, item := range action.Metadata {
		// Import evidence keeps the source text it recorded and is never
		// sent (interpolateActionMetadata), so an old reference there is not
		// an unresolved value. The key is checked only when the value holds
		// one, which keeps the common path allocation-free.
		if containsUnresolvedParamToken(key) || anyValueContainsUnresolvedParam(item) && !messaging.MetadataKeyIsEvidence(key) {
			return true
		}
	}
	if action.WaitFor != nil && anyStringContainsUnresolvedParam(action.WaitFor.Type, action.WaitFor.Value) {
		return true
	}
	if action.Sync != nil && anyStringContainsUnresolvedParam(action.Sync.Type, action.Sync.Value) {
		return true
	}
	for _, auth := range []*protocol.AuthConfig{action.Auth, action.RedactedAuth} {
		if auth != nil && anyStringContainsUnresolvedParam(auth.Type, auth.Username, auth.Password, auth.Token, auth.Domain) {
			return true
		}
	}
	for _, soap := range []*protocol.SOAPActionConfig{action.SOAP, action.RedactedSOAP} {
		if soap != nil && anyStringContainsUnresolvedParam(soap.Action, soap.Operation, soap.BodyMode) {
			return true
		}
	}
	for _, extractor := range action.Extractors {
		if anyStringContainsUnresolvedParam(extractor.Name, extractor.Source, extractor.Type,
			extractor.Expression, extractor.OnMiss, extractor.Mode, extractor.Convert) {
			return true
		}
	}
	for _, assertion := range action.Assertions {
		if anyStringContainsUnresolvedParam(assertion.Type, assertion.Value) || anyValueContainsUnresolvedParam(assertion.Expected) {
			return true
		}
	}
	// BrowserCaptureOptions is all bools — nothing to scan.
	return false
}

// executeWithRetry wraps a single action execution with retry logic.
func (vu *VUser) executeWithRetry(ctx context.Context, action *protocol.Action, errCfg dsl.ErrorHandlingConfig) (*protocol.Result, error) {
	return vu.executeWithRetryStream(ctx, action, errCfg, nil)
}

func (vu *VUser) executeWithRetryStream(
	ctx context.Context,
	action *protocol.Action,
	errCfg dsl.ErrorHandlingConfig,
	emit func(*protocol.Result) error,
) (finalResult *protocol.Result, finalErr error) {
	return vu.executeRetryInternal(ctx, action, errCfg, emit, nil)
}

func (vu *VUser) executeRetryInternal(ctx context.Context, action *protocol.Action, errCfg dsl.ErrorHandlingConfig, emit func(*protocol.Result) error, classification *httpRetryClassificationHistory) (finalResult *protocol.Result, finalErr error) {
	var releasePause func()
	ctx, releasePause, finalErr = vu.admitRuntimePauseAction(ctx)
	if finalErr != nil {
		return nil, finalErr
	}
	defer releasePause()
	prepared := classification != nil
	ctx, endTransactionRoot := vu.correlationContext(ctx, action)
	defer endTransactionRoot()
	var actionSpan trace.Span
	attemptCount := 0
	if apptelemetry.ShouldStartActionSpan(ctx) {
		attributes := []attribute.KeyValue{
			attribute.String("apexload.action.type", apptelemetry.BoundedIdentifier(actionTypeForTrace(action))),
		}
		if vu.Script != nil {
			attributes = append(attributes,
				attribute.String("apexload.protocol", apptelemetry.BoundedIdentifier(vu.Script.Protocol)),
			)
		}
		ctx, actionSpan = otel.Tracer("github.com/jasonczech/apexload/pkg/engine").Start(
			ctx,
			"apexload.action",
			trace.WithSpanKind(trace.SpanKindInternal),
			trace.WithAttributes(attributes...),
		)
		defer func() {
			actionSpan.SetAttributes(attribute.Int("apexload.action.attempts", attemptCount))
			if finalResult != nil && finalResult.ServerTelemetry != nil && finalResult.ServerTelemetry.LLM != nil {
				llmDiag := finalResult.ServerTelemetry.LLM
				if llmDiag.Model != "" {
					actionSpan.SetAttributes(
						attribute.String("gen_ai.request.model", apptelemetry.BoundedIdentifier(llmDiag.Model)),
						attribute.String("gen_ai.response.model", apptelemetry.BoundedIdentifier(llmDiag.Model)),
					)
				}
				if llmDiag.PromptTokens > 0 {
					actionSpan.SetAttributes(attribute.Int("gen_ai.usage.input_tokens", llmDiag.PromptTokens))
				}
				if llmDiag.CompletionTokens > 0 {
					actionSpan.SetAttributes(attribute.Int("gen_ai.usage.output_tokens", llmDiag.CompletionTokens))
				}
				if llmDiag.FinishReason != "" {
					actionSpan.SetAttributes(attribute.StringSlice("gen_ai.response.finish_reasons", []string{apptelemetry.BoundedIdentifier(llmDiag.FinishReason)}))
				}
				if llmDiag.TTFTMs > 0 {
					actionSpan.SetAttributes(attribute.Float64("gen_ai.server.time_to_first_token", llmDiag.TTFTMs/1000.0))
				}
			}
			if finalErr != nil {
				actionSpan.SetAttributes(attribute.String("error.type", apptelemetry.BoundedIdentifier(fmt.Sprintf("%T", finalErr))))
				actionSpan.SetStatus(codes.Error, "protocol action failed")
			} else if finalResult == nil || !finalResult.Success {
				actionSpan.SetAttributes(attribute.Bool("apexload.action.success", false))
				if finalResult != nil && finalResult.StatusCode > 0 {
					actionSpan.SetAttributes(attribute.Int("apexload.action.status_code", finalResult.StatusCode))
				}
				actionSpan.SetStatus(codes.Error, "protocol action was unsuccessful")
			} else {
				actionSpan.SetAttributes(attribute.Bool("apexload.action.success", true))
				if finalResult.StatusCode > 0 {
					actionSpan.SetAttributes(attribute.Int("apexload.action.status_code", finalResult.StatusCode))
				}
				actionSpan.SetStatus(codes.Ok, "")
			}
			actionSpan.End()
		}()
	}
	if !prepared {
		if err := vu.checkResolvedSecrets(); err != nil {
			return nil, err
		}
		if err := vu.runtimeCredentialRedactionError(); err != nil {
			return nil, err
		}
		if err := vu.extendRuntimeRedactionForResolvedAction(action); err != nil {
			return nil, err
		}
	}
	if errCfg.MaxRetries < 0 || errCfg.MaxRetries > dsl.MaxErrorRetries {
		return nil, fmt.Errorf("max_retries must be between 0 and %d", dsl.MaxErrorRetries)
	}
	if errCfg.RetryDelayMs < 0 || errCfg.RetryDelayMs > dsl.MaxConfiguredProtocolTimeoutMS {
		return nil, fmt.Errorf("retry_delay_ms must be between 0 and %d", dsl.MaxConfiguredProtocolTimeoutMS)
	}
	retryBackoff := strings.ToLower(strings.TrimSpace(errCfg.RetryBackoff))
	if retryBackoff != "" && retryBackoff != "fixed" && retryBackoff != "exponential" && retryBackoff != "retry_after" {
		return nil, fmt.Errorf("retry_backoff must be fixed, exponential, or retry_after")
	}
	maxAttempts := 1 + errCfg.MaxRetries
	// Persistent Java Vuser lifecycle calls are stateful boundaries, not
	// idempotent protocol requests. Re-running a failed init/action/end on the
	// same Actions object can execute HTTP, JDBC, JMS, or SOAP side effects
	// twice and violates LoadRunner's once-per-lifecycle/iteration semantics.
	// Keep the legacy full_lifecycle one-shot retry contract unchanged because
	// every such attempt owns a fresh JVM and Actions instance.
	if javaVuserPersistentAction(action) {
		maxAttempts = 1
	}

	baseRetryDelay := time.Duration(errCfg.RetryDelayMs) * time.Millisecond
	if baseRetryDelay == 0 {
		baseRetryDelay = time.Second
	}

	// Copy browser actions only: retries share one logical invocation while
	// repeated authored steps in loops receive a new invocation. Exhaustion
	// leaves execution identity unavailable instead of reusing an old number.
	var invocation uint64
	if action != nil && action.BrowserAuthoredStep.Valid() {
		copy := *action
		action = &copy
		action.BrowserActionExecution = nil
		if vu.browserInvocation < 1<<53-1 {
			vu.browserInvocation++
			invocation = vu.browserInvocation
		}
	}
	var lastResult *protocol.Result
	throttledAttempts := 0
	var totalRetryWaitMs float64
	// One step is one screen transition (or app launch), however many
	// attempts it took.
	var deviceCounted stepDeviceCount
	for attempt := 0; attempt < maxAttempts; attempt++ {
		attemptCount = attempt + 1
		if invocation != 0 {
			action.BrowserActionExecution = &protocol.BrowserActionExecution{Invocation: invocation, Attempt: uint32(attempt + 1)}
		}
		if attempt > 0 {
			// Apply backoff
			delay := baseRetryDelay
			if retryBackoff == "exponential" {
				delay = boundedRetryBackoff(baseRetryDelay, attempt)
			}
			if (errCfg.HonorRetryAfter || retryBackoff == "retry_after") && lastResult != nil && lastResult.RetryAfter > 0 {
				ra := min(lastResult.RetryAfter, retryAfterCap(errCfg))
				if ra > delay {
					delay = ra
				}
			}
			waitStart := time.Now()
			timer := time.NewTimer(delay)
			select {
			case <-ctx.Done():
				// Since Go 1.23 timer channels are synchronous and a receive after
				// Stop returns is guaranteed to block. The legacy Stop-then-drain
				// pattern can therefore deadlock when cancellation wins at expiry.
				timer.Stop()
				return lastResult, ctx.Err()
			case <-timer.C:
			}
			totalRetryWaitMs += float64(time.Since(waitStart)) / float64(time.Millisecond)
			// The failed attempt will never be returned once its backoff completes.
			// Zero the raw replay-only exchange before the next protocol call can
			// overwrite lastResult and leave the discarded evidence reachable.
			discardCorrelationEvidence(lastResult)
		}

		streaming := false
		if _, ok := vu.Proto.(protocol.StreamingProtocol); ok {
			streaming = true
		}
		childEmitter := emit
		if streaming {
			childEmitter = func(child *protocol.Result) error {
				if child == nil {
					return nil
				}
				if child.SampleKind == "" {
					child.SampleKind = "child"
				}
				if child.ParentActionName == "" && action != nil {
					child.ParentActionName = action.Name
				}
				child.Attempt = attempt + 1
				applyProtocolResultSourceMetadata(child, action.Metadata)
				applyProtocolResultAttribution(child, action)
				applyMessageDetailRequest(child, action)
				if emit == nil {
					return nil
				}
				return emit(child)
			}
		}
		quotaStart := time.Now()
		reservedQuotaTokens, quotaOK := vu.waitLLMQuota(ctx, action)
		if vu.QuotaPacer != nil && protocol.IsLLMAction(action) {
			waited := time.Since(quotaStart)
			vu.llmQuotaWait += waited
			// Only waits that queued are worth an interval; the cap would
			// otherwise fill with admissions that took no time.
			if vu.trackQuotaWaitIntervals && waited >= time.Millisecond {
				vu.noteQuotaWaitIntervals(timeInterval{quotaStart, quotaStart.Add(waited)})
			}
		}
		if !quotaOK {
			return lastResult, ctx.Err()
		}
		vu.noteStepAttempt(attempt + 1)
		result, err := vu.safeProtoExecuteStream(ctx, action, childEmitter)
		vu.observeLLMQuota(action, reservedQuotaTokens, result)
		vu.noteProtocolTiming(result, &deviceCounted)
		if err != nil {
			if vu.unredactedDebug && result != nil {
				vu.captureFailedRetryDebug(result)
				vu.debugRetryError = fmt.Errorf("%s", cloneBoundedResultString(err.Error(), min(maxResultErrorBytes, maxConcurrentRichEvidenceBytes/max(1, vu.debugRetryGroupCount)/16)))
			}
			if result != nil && (result.ExtractionsIncomplete || len(result.Extractions) != 0) {
				// Diagnostic outputs will be discarded without a variable merge.
				// Their classification cannot silently disappear while an earlier
				// sibling/alias or the opaque error remains publicly observable.
				// Prepared workers own this error; the join propagates it before
				// any source-ordered parent publication.
				vu.failRuntimeCredentialRedaction(fmt.Errorf("runtime credential diagnostic extraction classification unavailable"))
				if vu.debugRetryEvidence != nil {
					vu.debugRetryEvidence.CredentialClassificationError = vu.runtimeCredentialRedactionError().Error()
				}
				err = fmt.Errorf("runtime credential diagnostic extraction classification unavailable")
			}
			// Adapters are permitted to return diagnostic Result data alongside an
			// error. The caller intentionally discards that result, so detach and zero
			// the replay-only raw exchange before an adapter-retained pointer can outlive
			// this execution boundary. A discarded business transaction (a
			// transport failure: a timeout, a reset) was still an attempt on the
			// target, so the error says so and the caller records it as a failed
			// transaction (see erroredBusinessTransaction).
			businessTransaction := result != nil && result.BusinessTransaction
			discardCorrelationEvidence(result)
			if businessTransaction {
				err = &erroredBusinessTransaction{err: err}
			}
			return nil, err
		}
		if result == nil {
			actionName := ""
			if action != nil {
				actionName = action.Name
			}
			return nil, fmt.Errorf("protocol returned no result for action %q", actionName)
		}
		if streaming {
			if result.SampleKind == "" {
				result.SampleKind = "aggregate"
			}
			result.Attempt = attempt + 1
		}
		if result.StatusCode == 429 || (result.ServerTelemetry != nil && result.ServerTelemetry.LLM != nil && result.ServerTelemetry.LLM.Throttled) {
			throttledAttempts++
		}
		// A retried attempt is not published: the device samples it
		// carried go with this one, whichever way it returns.
		protocol.CarryDeviceSamples(lastResult, result)
		result.Attempts = attemptCount
		result.ThrottledAttempts = throttledAttempts
		result.RetryWaitMs = totalRetryWaitMs
		applyProtocolResultSourceMetadata(result, action.Metadata)
		applyProtocolResultAttribution(result, action)
		applyMessageDetailRequest(result, action)
		if prepared {
			if err := classification.observe(vu, result); err != nil {
				vu.captureFailedRetryDebug(result)
				clearUnredactableResultEvidence(result)
				return result, nil
			}
		} else {
			if err := vu.observeExtractionClassification(result); err != nil {
				vu.captureFailedRetryDebug(result)
				clearUnredactableResultEvidence(result)
				// A complete matcher cannot be recovered by another retry. No
				// further traffic/publication may use the discarded output.
				return result, nil
			}
		}
		lastResult = result

		if result.Success {
			return result, nil
		}

		// If no retries configured, return immediately; a step whose action
		// already took effect is never repeated, whatever the policy.
		if errCfg.MaxRetries == 0 || result.NotRetryable {
			return result, nil
		}
		if len(errCfg.RetryOn) > 0 && !shouldRetryResultOn(result, errCfg.RetryOn) {
			return result, nil
		}
	}

	return lastResult, nil
}

func shouldRetryResultOn(result *protocol.Result, retryOn []string) bool {
	if result == nil || result.NotRetryable {
		return false
	}
	lowerErr := strings.ToLower(result.ErrorMessage)
	for _, raw := range retryOn {
		switch strings.ToLower(strings.TrimSpace(raw)) {
		case "429":
			if result.StatusCode == 429 || (result.ServerTelemetry != nil && result.ServerTelemetry.LLM != nil && result.ServerTelemetry.LLM.Throttled) {
				return true
			}
		case "5xx":
			if result.StatusCode >= 500 && result.StatusCode <= 599 {
				return true
			}
		case "timeout":
			if result.StatusCode == 408 || result.StatusCode == 504 || strings.Contains(lowerErr, "timeout") || strings.Contains(lowerErr, "deadline exceeded") {
				return true
			}
		case "network":
			if result.StatusCode == 0 && (strings.Contains(lowerErr, "connection") || strings.Contains(lowerErr, "eof") || strings.Contains(lowerErr, "reset") || strings.Contains(lowerErr, "dial") || strings.Contains(lowerErr, "network")) {
				return true
			}
		}
	}
	return false
}

// Capture only for debugger replay before credential classification clears the
// result. The worker owns this bounded copy; it never enters result sinks.
func (vu *VUser) captureFailedRetryDebug(result *protocol.Result) {
	if !vu.unredactedDebug || result == nil {
		return
	}
	vu.debugRetryEvidence = captureUnredactedConcurrentResult(result, max(1, vu.debugRetryGroupCount))
	if vu.runtimeCredentialRedactionError() != nil {
		vu.debugRetryEvidence.CredentialClassificationError = vu.runtimeCredentialRedactionError().Error()
	}
	moveUnappliedReplayExtractions(vu.debugRetryEvidence)
}

func applyMessageDetailRequest(result *protocol.Result, action *protocol.Action) {
	if result == nil || action == nil || !action.CaptureMessageDetail {
		return
	}
	result.MessageDetailRequested = true
	result.MessageDetailMode = action.MessageDetailMode
	result.MessageDetailPriority = messageDetailPriority(result, action)
	result.MessageDetailMaxItems = action.MessageDetailMaxItems
	result.MessageDetailMaxItemBytes = action.MessageDetailMaxItemBytes
	result.MessageDetailMaxTotalBytes = action.MessageDetailMaxTotalBytes
}

func messageDetailPriority(result *protocol.Result, action *protocol.Action) int {
	if result == nil || action == nil || !action.CaptureMessageDetail {
		return 0
	}
	if !result.Success {
		return 4
	}
	if result.StatusCode >= 300 || result.ServerTelemetry != nil && (result.ServerTelemetry.SOAPFaultCode != "" || result.ServerTelemetry.SendFailureCount > 0) {
		return 3
	}
	if result.Duration >= time.Second || result.TTFB >= 750*time.Millisecond || result.ConnectTime >= 500*time.Millisecond {
		return 2
	}
	return 1
}

func javaVuserPersistentAction(action *protocol.Action) bool {
	if action == nil || !strings.EqualFold(strings.TrimSpace(action.Type), "java_vuser_run") {
		return false
	}
	method := ""
	if action.Params != nil {
		if value, exists := action.Params["method"]; exists && value != nil {
			method = strings.TrimSpace(fmt.Sprint(value))
		}
	}
	return method != "" && !strings.EqualFold(method, "full_lifecycle")
}

func discardCorrelationEvidence(result *protocol.Result) {
	if result == nil || result.CorrelationEvidence == nil {
		return
	}
	*result.CorrelationEvidence = protocol.CorrelationEvidence{}
	result.CorrelationEvidence = nil
}

func actionTypeForTrace(action *protocol.Action) string {
	if action == nil {
		return ""
	}
	if action.Type != "" {
		return strings.ToLower(strings.TrimSpace(action.Type))
	}
	return strings.ToLower(strings.TrimSpace(action.Method))
}

// defaultRetryAfterCap bounds a server's Retry-After when the script sets no
// retry_after_max_ms.
const defaultRetryAfterCap = 60 * time.Second

// retryAfterCap is the longest wait a Retry-After header can impose, on the
// retry path and as a quota pacer cooldown alike.
func retryAfterCap(errCfg dsl.ErrorHandlingConfig) time.Duration {
	if errCfg.RetryAfterMaxMs > 0 {
		return time.Duration(errCfg.RetryAfterMaxMs) * time.Millisecond
	}
	return defaultRetryAfterCap
}

func boundedRetryBackoff(base time.Duration, attempt int) time.Duration {
	maximum := dsl.MaxConfiguredProtocolTimeout
	if base <= 0 {
		base = time.Second
	}
	if base >= maximum {
		return maximum
	}
	delay := base
	for step := 1; step < attempt; step++ {
		if delay >= maximum/2 {
			return maximum
		}
		delay *= 2
	}
	return min(delay, maximum)
}

// executeHTTPSequenceAction runs a sequence. claimTransaction claims one
// transaction-goal slot for each per-request transaction a concurrent group
// records (see dsl.HTTPSequenceRequestTransactions).
func (vu *VUser) executeHTTPSequenceAction(ctx context.Context, action dsl.Action, errCfg dsl.ErrorHandlingConfig, claimTransaction func() bool) (*protocol.Result, error) {
	// A sequence is one logical transaction, so its children share one trace.
	ctx, endTransactionRoot := vu.correlationContext(ctx, &protocol.Action{Name: action.Name})
	defer endTransactionRoot()
	mode, _, modeErr := dsl.HTTPSequenceExecutionSettings(action)
	if modeErr == nil && mode == dsl.HTTPSequenceConcurrent {
		return vu.executeConcurrentHTTPSequence(ctx, action, errCfg, claimTransaction)
	}
	children, err := httpSequenceChildActions(action)
	if modeErr != nil {
		err = modeErr
	}
	start := time.Now()
	aggregate := &protocol.Result{
		ActionName:          action.Name,
		StartTime:           start,
		Success:             true,
		BusinessTransaction: true,
		Group:               vu.Group,
		Extractions:         make(map[string]string),
	}
	var measuredDuration time.Duration
	if len(action.Metadata) > 0 {
		applyProtocolResultSourceMetadata(aggregate, vu.interpolateAnyMap(action.Metadata))
	}
	if action.Attribution != nil {
		aggregate.Hierarchy = strings.TrimSpace(vu.interpolate(action.Attribution.HierarchyPath))
		aggregate.PageName = strings.TrimSpace(vu.interpolate(action.Attribution.PageName))
	}
	if err != nil {
		aggregate.Success = false
		aggregate.ErrorMessage = err.Error()
		aggregate.Duration = time.Since(start)
		vu.emitDebugActionFailure(action.Name, action.Type, start, aggregate.Duration, err, vu.newDebugSequenceActionMeta(action, nil, "", false, 0, 0))
		return aggregate, nil
	}
	for index, child := range children {
		if ctx.Err() != nil {
			aggregate.Success = false
			aggregate.ErrorMessage = ctx.Err().Error()
			aggregate.Duration = sequenceAggregateDuration(measuredDuration, start)
			return aggregate, ctx.Err()
		}
		resolved := vu.resolveAction(child)
		childStart := time.Now()
		result, execErr := vu.executeWithRetry(ctx, resolved, errCfg)
		if execErr != nil {
			if ctx.Err() != nil {
				vu.emitDebugActionFailure(child.Name, child.Type, childStart, time.Since(childStart), execErr, vu.newDebugSequenceActionMeta(child, resolved, action.Name, true, index, len(children)))
				aggregate.Success = false
				aggregate.ErrorMessage = ctx.Err().Error()
				aggregate.Duration = sequenceAggregateDuration(measuredDuration, start)
				return aggregate, ctx.Err()
			}
			aggregate.Success = false
			aggregate.ErrorMessage = execErr.Error()
			if result != nil {
				vu.logDiagnosticResult("sequence action", child.Name, resolved, result)
				vu.recordResultWithDebugMeta(result, errCfg, vu.Script.Config.Log, vu.newDebugSequenceActionMeta(child, resolved, action.Name, true, index, len(children)))
				measuredDuration += result.Duration
				copySequenceSourceResult(aggregate, result)
			} else {
				vu.emitDebugActionFailure(child.Name, child.Type, childStart, time.Since(childStart), execErr, vu.newDebugSequenceActionMeta(child, resolved, action.Name, true, index, len(children)))
			}
			aggregate.Duration = sequenceAggregateDuration(measuredDuration, start)
			if !errCfg.ContinueOnErrorEnabled() {
				return aggregate, nil
			}
			if !vu.applyActionThinkTimeConfig(ctx, child.ThinkTimeAfter, &child.ThinkTime) {
				interruptErr := actionThinkTimeInterruptedError(ctx)
				aggregate.Success = false
				aggregate.ErrorMessage = interruptErr.Error()
				aggregate.Duration = sequenceAggregateDuration(measuredDuration, start)
				return aggregate, interruptErr
			}
			continue
		}
		if result == nil {
			continue
		}
		vu.logDiagnosticResult("sequence action", child.Name, resolved, result)
		rawExtractions := cloneStringMap(result.Extractions)
		vu.recordResultWithDebugMeta(result, errCfg, vu.Script.Config.Log, vu.newDebugSequenceActionMeta(child, resolved, action.Name, true, index, len(children)))
		measuredDuration += result.Duration
		copySequenceSourceResult(aggregate, result)
		for key, value := range rawExtractions {
			if err := protocol.StoreExtraction(aggregate, key, value); err != nil {
				aggregate.Success = false
				aggregate.Extractions = nil
				aggregate.ErrorMessage = fmt.Sprintf("http_sequence extraction retention failed: %v", err)
				aggregate.Duration = sequenceAggregateDuration(measuredDuration, start)
				vu.emitDebugActionFailure(action.Name, action.Type, start, aggregate.Duration, fmt.Errorf("%s", aggregate.ErrorMessage), vu.newDebugSequenceActionMeta(action, nil, "", false, 0, 0))
				return aggregate, nil
			}
		}
		if !result.Success {
			aggregate.Success = false
			aggregate.ErrorMessage = firstEngineValue(result.ErrorMessage, fmt.Sprintf("http_sequence child %d failed", index+1))
			if !errCfg.ContinueOnErrorEnabled() {
				break
			}
		}
		if !vu.applyActionThinkTimeConfig(ctx, child.ThinkTimeAfter, &child.ThinkTime) {
			interruptErr := actionThinkTimeInterruptedError(ctx)
			aggregate.Success = false
			aggregate.ErrorMessage = interruptErr.Error()
			aggregate.Duration = sequenceAggregateDuration(measuredDuration, start)
			return aggregate, interruptErr
		}
	}
	aggregate.Duration = measuredDuration
	return aggregate, nil
}

// sequenceAggregateDuration reports the duration of an http_sequence aggregate
// that is being returned as a failure. The success path reports the sum of the
// children's measured durations so think time is excluded from response time,
// but a sequence that fails before any child produced a result has no
// measurement to sum. Reporting zero there is not "instant": it pins
// ActionMetrics.MinDuration to 0 and feeds a 0 sample into the latency digest,
// silently skewing P50/P90 for the whole action. Fall back to elapsed wall time,
// which is what the pre-measurement implementation reported and what the
// parse-failure path above still reports.
func sequenceAggregateDuration(measured time.Duration, start time.Time) time.Duration {
	if measured > 0 {
		return measured
	}
	return time.Since(start)
}

func httpSequenceChildActions(action dsl.Action) ([]dsl.Action, error) {
	if action.Params == nil {
		return nil, fmt.Errorf("http_sequence %q requires params.requests", action.Name)
	}
	rawRequests, ok := action.Params["requests"]
	if !ok {
		return nil, fmt.Errorf("http_sequence %q requires params.requests", action.Name)
	}
	var values []any
	switch typed := rawRequests.(type) {
	case []any:
		values = typed
	case []dsl.Action:
		values = make([]any, len(typed))
		for i := range typed {
			values[i] = typed[i]
		}
	case []map[string]any:
		values = make([]any, len(typed))
		for i := range typed {
			values[i] = typed[i]
		}
	default:
		return nil, fmt.Errorf("http_sequence %q params.requests must be an array", action.Name)
	}
	if len(values) == 0 {
		return nil, fmt.Errorf("http_sequence %q requires at least one child request", action.Name)
	}
	children := make([]dsl.Action, 0, len(values))
	for index, value := range values {
		child, err := httpSequenceChildAction(value)
		if err != nil {
			return nil, fmt.Errorf("http_sequence %q child %d: %w", action.Name, index+1, err)
		}
		if child.Name == "" {
			child.Name = fmt.Sprintf("%s_%d", action.Name, index+1)
		}
		if child.Type == "" {
			child.Type = child.Method
		}
		if child.Method == "" {
			if strings.EqualFold(strings.TrimSpace(child.Type), "llm_request") {
				child.Method = "POST"
			} else {
				child.Method = child.Type
			}
		}
		childMetadata := make(map[string]any, len(child.Metadata)+2)
		for key, metadataValue := range child.Metadata {
			childMetadata[key] = metadataValue
		}
		child.Metadata = childMetadata
		for _, key := range []string{"source_transaction", "loadrunner_transaction"} {
			if child.Metadata[key] == nil && action.Metadata != nil && action.Metadata[key] != nil {
				child.Metadata[key] = action.Metadata[key]
			}
		}
		children = append(children, child)
	}
	return children, nil
}

func httpSequenceChildAction(value any) (dsl.Action, error) {
	if action, ok := value.(dsl.Action); ok {
		return validateHTTPSequenceChildAction(action)
	}
	payload, err := json.Marshal(value)
	if err != nil {
		return dsl.Action{}, err
	}
	var action dsl.Action
	if err := json.Unmarshal(payload, &action); err != nil {
		return dsl.Action{}, err
	}
	return validateHTTPSequenceChildAction(action)
}

func validateHTTPSequenceChildAction(action dsl.Action) (dsl.Action, error) {
	if strings.TrimSpace(action.Target) == "" {
		return dsl.Action{}, fmt.Errorf("missing target")
	}
	return action, nil
}

func copySequenceSourceResult(target *protocol.Result, source *protocol.Result) {
	if target == nil || source == nil {
		return
	}
	target.Region = source.Region
	target.CorrelationID = source.CorrelationID
	target.TraceContext = source.TraceContext
	target.TraceLinks, target.TraceLinksTruncated = source.TraceLinks, source.TraceLinksTruncated
	target.NetworkProfile = source.NetworkProfile
	target.DependencyType = source.DependencyType
	target.DependencyTarget = source.DependencyTarget
	target.DNSTime += source.DNSTime
	target.ConnectTime += source.ConnectTime
	target.TLSTime += source.TLSTime
	target.TTFB += source.TTFB
	if sample, ok := sourceTransactionPhaseSample(source); ok && sample.unsplit > 0 {
		noteSequenceUnsplitChild(target)
	}
	target.BytesSent += source.BytesSent
	target.BytesReceived += source.BytesReceived
	target.StatusCode = source.StatusCode
	var prevLLM *protocol.LLMDiagnostics
	if target.ServerTelemetry != nil && target.ServerTelemetry.LLM != nil {
		prevLLM = target.ServerTelemetry.LLM
	}
	target.ServerTelemetry = source.ServerTelemetry
	if prevLLM != nil || (source.ServerTelemetry != nil && source.ServerTelemetry.LLM != nil) {
		var merged *protocol.LLMDiagnostics
		if prevLLM != nil {
			protocol.MergeLLMHopDiagnostics(&merged, prevLLM)
		}
		if source.ServerTelemetry != nil && source.ServerTelemetry.LLM != nil {
			protocol.MergeLLMHopDiagnostics(&merged, source.ServerTelemetry.LLM)
		}
		if target.ServerTelemetry == nil {
			target.ServerTelemetry = &protocol.ServerTelemetry{LLM: merged}
		} else {
			stCopy := *target.ServerTelemetry
			stCopy.LLM = merged
			target.ServerTelemetry = &stCopy
		}
	}
	target.SourceStepID = source.SourceStepID
	target.SourceStepIndex = source.SourceStepIndex
	target.SourceAction = source.SourceAction
	target.SourceActionName = source.SourceActionName
	target.SourceTransaction = firstEngineValue(target.SourceTransaction, source.SourceTransaction)
	target.SourceProfile = source.SourceProfile
	target.SourcePath = source.SourcePath
	target.Hierarchy = source.Hierarchy
	target.Phase = source.Phase
	if source.ErrorMessage != "" {
		target.ErrorMessage = source.ErrorMessage
	}
}

// sequenceUnsplitChildrenEvidence counts, on an http_sequence aggregate, the
// children that took time without a first byte (sourceTransactionPhaseSample's
// unsplit rule). recordTransaction reads it to bound the aggregate's phases;
// the transaction row it records does not carry it.
const sequenceUnsplitChildrenEvidence = "sequence_unsplit_children"

// noteSequenceUnsplitChild counts one unsplit child on an aggregate.
func noteSequenceUnsplitChild(target *protocol.Result) {
	if target == nil {
		return
	}
	if target.ProtocolEvidence == nil {
		target.ProtocolEvidence = map[string]any{}
	}
	count, _ := target.ProtocolEvidence[sequenceUnsplitChildrenEvidence].(int64)
	target.ProtocolEvidence[sequenceUnsplitChildrenEvidence] = count + 1
}

// sequenceUnsplitChildren returns an aggregate's unsplit child count.
func sequenceUnsplitChildren(source *protocol.Result) int64 {
	if source == nil || source.ProtocolEvidence == nil {
		return 0
	}
	count, _ := source.ProtocolEvidence[sequenceUnsplitChildrenEvidence].(int64)
	return max(0, count)
}

func applyProtocolResultSourceMetadata(result *protocol.Result, metadata map[string]any) {
	if result == nil || len(metadata) == 0 {
		return
	}
	if result.SourceStepID == "" {
		result.SourceStepID = sourceMetadataString(metadata, "source_step_id")
	}
	if result.SourceStepIndex == 0 {
		result.SourceStepIndex = sourceMetadataInt(metadata, "source_step_index")
	}
	if result.SourceAction == "" {
		result.SourceAction = sourceMetadataString(metadata, "source_action")
	}
	if result.SourceActionName == "" {
		result.SourceActionName = sourceMetadataString(metadata, "source_action_name")
	}
	if result.SourceTransaction == "" {
		result.SourceTransaction = sourceTransactionName(metadata)
	}
	if result.SourceProfile == "" {
		result.SourceProfile = sourceMetadataString(metadata, "source_profile")
	}
	if result.SourcePath == "" {
		result.SourcePath = sourceMetadataString(metadata, "source_path")
	}
	if result.Hierarchy == "" {
		result.Hierarchy = sourceMetadataString(metadata, "hierarchy")
	}
}

func applyProtocolResultAttribution(result *protocol.Result, action *protocol.Action) {
	if result == nil || action == nil {
		return
	}
	if result.AuthoredStep == nil && action.BrowserAuthoredStep.Valid() {
		result.AuthoredStep = action.BrowserAuthoredStep.Clone()
	}
	if result.Hierarchy == "" {
		result.Hierarchy = action.HierarchyPath
	}
	if result.PageName == "" {
		result.PageName = action.PageName
	}
}

// handleSnapshot stores an error snapshot if configured and the result is a failure.
func (vu *VUser) handleSnapshot(result *protocol.Result, errCfg dsl.ErrorHandlingConfig) {
	if errCfg.SnapshotOnError && !result.Success && result.Snapshot != nil && vu.SnapshotStore != nil {
		vu.SnapshotStore.Add(result.Snapshot)
	}
}

// withPerRequestTransactions names a transaction for every request of a
// concurrent group that does not name one (dsl.HTTPConcurrentRequestTransactionMetadataKey),
// after the request, so the group records each request's own transaction.
// The action is returned unchanged when its requests do not decode.
func withPerRequestTransactions(action dsl.Action) dsl.Action {
	children, err := httpSequenceChildActions(action)
	if err != nil {
		return action
	}
	for index := range children {
		if name, _ := children[index].Metadata[dsl.HTTPConcurrentRequestTransactionMetadataKey].(string); strings.TrimSpace(name) != "" {
			continue
		}
		metadata := make(map[string]any, len(children[index].Metadata)+1)
		for key, value := range children[index].Metadata {
			metadata[key] = value
		}
		metadata[dsl.HTTPConcurrentRequestTransactionMetadataKey] = perRequestTransactionName(action.Name, index, children[index].Name)
		children[index].Metadata = metadata
	}
	params := make(map[string]any, len(action.Params))
	for key, value := range action.Params {
		params[key] = value
	}
	params["requests"] = children
	action.Params = params
	return action
}

// perRequestTransactionName is a request's transaction name: its own,
// trimmed and cut to the DSL's limit on a rune boundary, or the group's name
// with the request's position when it has none.
func perRequestTransactionName(group string, index int, name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		name = fmt.Sprintf("%s_%d", strings.TrimSpace(group), index+1)
	}
	if len(name) > dsl.MaxHTTPConcurrentRequestTransactionBytes {
		cut := dsl.MaxHTTPConcurrentRequestTransactionBytes
		for cut > 0 && !utf8.RuneStart(name[cut]) {
			cut--
		}
		name = name[:cut]
	}
	return name
}
