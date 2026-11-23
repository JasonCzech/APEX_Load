package engine

import (
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/protocol"
)

// DebugEvidenceSink receives scrubbed, bounded action events emitted by a
// group configured with DebugEvidence. Callers must handle concurrent calls
// from multiple VUser goroutines.
type DebugEvidenceSink interface {
	RecordDebugActionEvent(event ReplayActionEvent)
}

// DebugEvidenceOptions enables bounded per-action capture for a group's first
// SampledVUsers (by local ordinal) plus failures from any VUser.
type DebugEvidenceOptions struct {
	SampledVUsers int
	HAROptions    protocol.ReplayHAROptions
	Sink          DebugEvidenceSink
}

// IterationEvent describes a completed action-phase iteration recorded beside
// MetricsCollector.RecordCompletedIteration.
type IterationEvent struct {
	VUserID     int
	Iteration   int64
	StartedAt   time.Time
	Duration    time.Duration
	Passed      bool
	Interrupted bool
}

// IterationSink receives per-VUser lifecycle and iteration-boundary events for
// a group. Callers must handle concurrent calls from multiple VUser goroutines.
type IterationSink interface {
	OnVUserStarted(vuserID int)
	OnVUserInitFailed(vuserID int, err error)
	OnIterationStarted(vuserID int, iteration int64, startedAt time.Time)
	OnIterationCompleted(ev IterationEvent)
	OnIterationAborted(vuserID int, iteration int64, startedAt time.Time, duration time.Duration, interrupted bool)
	OnVUserFinished(vuserID int)
}

type debugActionMeta struct {
	ActionIndex               int
	Authored                  *dsl.Action
	Resolved                  *protocol.Action
	ParentActionName          string
	ParentBusinessTransaction bool
	RequestIndex              *int
	RequestCount              int
	SuppressDebugEvent        bool
}

func (vu *VUser) newDebugActionMeta(authored *dsl.Action, resolved *protocol.Action, parentActionName string, requestIndex *int, requestCount int) *debugActionMeta {
	if vu == nil || vu.debugSink == nil {
		return nil
	}
	if requestIndex == nil {
		return vu.newDebugActionMetaIdx(authored, resolved, parentActionName, false, 0, requestCount)
	}
	return vu.newDebugActionMetaIdx(authored, resolved, parentActionName, true, *requestIndex, requestCount)
}

func (vu *VUser) newDebugActionMetaIdx(authored *dsl.Action, resolved *protocol.Action, parentActionName string, hasRequestIndex bool, requestIndex, requestCount int) *debugActionMeta {
	if vu == nil || vu.debugSink == nil {
		return nil
	}
	var reqIdx *int
	if hasRequestIndex {
		idx := requestIndex
		reqIdx = &idx
	}
	return &debugActionMeta{
		ActionIndex:               vu.debugActionIndex,
		Authored:                  authored,
		Resolved:                  resolved,
		ParentActionName:          parentActionName,
		ParentBusinessTransaction: parentActionName != "",
		RequestIndex:              reqIdx,
		RequestCount:              requestCount,
	}
}

func (vu *VUser) newDebugSequenceActionMeta(authored dsl.Action, resolved *protocol.Action, parentActionName string, hasRequestIndex bool, requestIndex, requestCount int) *debugActionMeta {
	if vu == nil || vu.debugSink == nil {
		return nil
	}
	authoredCopy := authored
	return vu.newDebugActionMetaIdx(&authoredCopy, resolved, parentActionName, hasRequestIndex, requestIndex, requestCount)
}

func (vu *VUser) baseLogHandler() slog.Handler {
	if vu != nil && vu.logHandler != nil {
		return vu.logHandler
	}
	return slog.Default().Handler()
}

func groupLogger(group GroupConfig) *slog.Logger {
	if group.LogHandler != nil {
		return slog.New(group.LogHandler)
	}
	return slog.Default()
}

func withDebugEvidenceProtoConfig(config map[string]any, group GroupConfig, localOrdinal int) map[string]any {
	if group.DebugEvidence == nil || localOrdinal < 0 || localOrdinal >= group.DebugEvidence.SampledVUsers {
		return config
	}
	return injectDebugEvidenceProtoConfig(config, group.debugHARCapture)
}

func injectDebugEvidenceProtoConfig(config map[string]any, harCapture *protocol.ReplayHARCapture) map[string]any {
	cloned := make(map[string]any, len(config)+3)
	for k, v := range config {
		cloned[k] = v
	}
	cloned[protocol.ReplayNetworkCaptureConfigKey] = true
	cloned[protocol.ReplayNetworkTraceConfigKey] = true
	if harCapture != nil {
		cloned[protocol.ReplayHARCaptureConfigKey] = harCapture
	}
	return cloned
}

// emitDebugActionEvent builds and publishes a redacted, bounded action event to
// vu.debugSink. Kept out-of-line so calling paths on the parked-VUser stack
// do not retain a ReplayActionEvent frame.
//
//go:noinline
func (vu *VUser) emitDebugActionEvent(result *protocol.Result, meta *debugActionMeta) {
	if vu == nil || vu.debugSink == nil || result == nil || result.BusinessTransaction {
		return
	}
	if meta != nil && meta.SuppressDebugEvent {
		return
	}
	if !result.Success && vu.cutOffByStop(result.ErrorMessage) {
		return
	}
	if !vu.debugSampled && result.Success {
		return
	}
	event, ok := buildDebugReplayActionEvent(vu, result, meta)
	if !ok {
		return
	}
	vu.debugSink.RecordDebugActionEvent(event)
}

func buildDebugReplayActionEvent(vu *VUser, result *protocol.Result, meta *debugActionMeta) (ReplayActionEvent, bool) {
	if vu == nil || result == nil {
		return ReplayActionEvent{}, false
	}
	authored := vu.currentAuthoredAction
	var resolved *protocol.Action
	actionIndex := vu.debugActionIndex
	if meta != nil {
		if meta.Authored != nil {
			authored = meta.Authored
		}
		resolved = meta.Resolved
		if meta.ActionIndex >= 0 {
			actionIndex = meta.ActionIndex
		}
	}
	if actionIndex < 0 {
		actionIndex = 0
	}

	phase := strings.TrimSpace(result.Phase)
	if phase == "" {
		phase = "action"
	}
	actionName := result.ActionName
	if actionName == "" && authored != nil {
		actionName = authored.Name
	}
	if actionName == "" && resolved != nil {
		actionName = resolved.Name
	}
	actionType := ""
	if authored != nil && strings.TrimSpace(authored.Type) != "" {
		actionType = dsl.CanonicalActionType(authored.Type)
	} else if resolved != nil && strings.TrimSpace(resolved.Type) != "" {
		actionType = dsl.CanonicalActionType(resolved.Type)
	} else if result.DependencyType != "" {
		actionType = strings.TrimSpace(result.DependencyType)
	}

	startedAt := result.StartTime
	if startedAt.IsZero() {
		startedAt = time.Now()
	}
	completedAt := startedAt.Add(result.Duration)
	durationMs := float64(result.Duration.Microseconds()) / 1000
	vuserID := vu.ID

	event := ReplayActionEvent{
		ActionIndex:       actionIndex,
		VUserID:           &vuserID,
		Phase:             phase,
		ActionName:        actionName,
		ActionType:        actionType,
		StartedAt:         startedAt,
		CompletedAt:       completedAt,
		DurationMs:        durationMs,
		StatusCode:        result.StatusCode,
		Success:           result.Success,
		ErrorMessage:      result.ErrorMessage,
		ResponseBodyState: "not_captured",
	}
	if result.Iteration > 0 {
		event.RunIteration = int(result.Iteration)
	}
	if meta != nil {
		if meta.ParentActionName != "" {
			event.ParentActionName = meta.ParentActionName
			event.parentBusinessTransaction = meta.ParentBusinessTransaction
		}
		if meta.RequestIndex != nil {
			idx := *meta.RequestIndex
			event.RequestIndex = &idx
			event.RequestCount = meta.RequestCount
			event.StepPath = []string{fmt.Sprintf("requests[%d]", idx)}
		}
	}

	publicationConfig := vu.resultPublicationRedactionConfig()
	if vu.resultPublicationUnavailable() || publicationConfig.publicationUnavailable() {
		omitUnredactableReplayActionEvent(&event)
		event.CorrelationEvidence = nil
		event.Snapshot = nil
		event.Diagnosis = nil
		event.RepairSuggestions = nil
		return BoundReplayActionEventForRetention(event, true), true
	}

	if resolved != nil {
		event.Method = resolved.Method
		event.Target = scrubReplayTarget(resolved, publicationConfig)
		event.Selector = scrubReplaySelector(resolved, publicationConfig)
		event.Value = scrubReplayValue(resolved, publicationConfig)
		event.Headers = scrubReplayHeaders(resolved, publicationConfig)
		event.Body = scrubReplayBody(resolved, publicationConfig)
	}
	if authored != nil && len(authored.Metadata) > 0 {
		applyReplaySourceMetadata(&event, authored.Metadata)
	} else if resolved != nil && len(resolved.Metadata) > 0 {
		applyReplaySourceMetadata(&event, resolved.Metadata)
	}

	event.Extractions = cloneStringMap(result.Extractions)
	event.PageURL = result.PageURL
	event.PageTitle = result.PageTitle
	event.Console = cloneConsoleEntries(result.ConsoleEntries)
	event.Network = cloneNetworkEntries(result.NetworkEntries)
	event.ClientMetrics = cloneClientMetrics(result.ClientMetrics)
	event.ProtocolEvidence = cloneAnyMap(result.ProtocolEvidence)
	event.ProtocolEvidenceOmittedCount = result.ProtocolEvidenceOmittedCount
	if len(event.ProtocolEvidence) == 0 && resolved != nil {
		evidenceResult := *result
		evidenceResult.ProtocolEvidenceOmittedCount = 0
		event.ProtocolEvidence = protocol.BuildProtocolEvidence(resolved, &evidenceResult)
		event.ProtocolEvidenceOmittedCount += evidenceResult.ProtocolEvidenceOmittedCount
	}
	if !event.Success && event.ErrorMessage == "" {
		event.ErrorMessage = fmt.Sprintf("status %d", result.StatusCode)
	}
	scrubReplayActionEvent(&event, publicationConfig)
	event.CorrelationEvidence = nil
	event.Snapshot = nil
	event.Diagnosis = nil
	event.RepairSuggestions = nil
	event.HTML = ""
	event.Screenshot = ""
	event.ScreenshotOmitted = false
	event.DOMSummary = nil

	return BoundReplayActionEventForRetention(event, true), true
}

// emitDebugActionFailure publishes a failed ReplayActionEvent when protocol
// execution returned an error without a recorded protocol.Result.
//
//go:noinline
func (vu *VUser) emitDebugActionFailure(actionName, actionType string, start time.Time, duration time.Duration, err error, meta *debugActionMeta) {
	if vu == nil || vu.debugSink == nil || err == nil || errors.Is(err, errTransactionGoalReached) || vu.cutOffByStop(err.Error()) {
		return
	}
	if start.IsZero() {
		start = time.Now()
	}
	if duration < 0 {
		duration = 0
	}
	phase := strings.TrimSpace(vu.resultPhase)
	if phase == "" {
		phase = "action"
	}
	res := &protocol.Result{
		ActionName:   actionName,
		StartTime:    start,
		Duration:     duration,
		Phase:        phase,
		Iteration:    vu.currentIteration.Load(),
		VUserID:      vu.ID,
		Success:      false,
		ErrorMessage: scrubSensitiveTextWithConfig(err.Error(), vu.resultPublicationRedactionConfig()),
	}
	if actionType != "" {
		res.DependencyType = strings.TrimSpace(actionType)
	}
	event, ok := buildDebugReplayActionEvent(vu, res, meta)
	if !ok {
		return
	}
	vu.debugSink.RecordDebugActionEvent(event)
}

func (vu *VUser) notifyVUserInitFailed(err error) {
	if vu == nil || vu.iterationSink == nil || vu.initFailedNotified {
		return
	}
	vu.initFailedNotified = true
	publicationConfig := vu.resultPublicationRedactionConfig()
	if vu.resultPublicationUnavailable() || publicationConfig.publicationUnavailable() {
		vu.iterationSink.OnVUserInitFailed(vu.ID, errors.New("vuser initialization failed"))
		return
	}
	vu.iterationSink.OnVUserInitFailed(vu.ID, scrubSensitiveError(err, publicationConfig))
}
