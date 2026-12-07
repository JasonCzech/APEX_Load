package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/protocol"
	"github.com/jasonczech/apexload/pkg/storage"
)

const (
	maxSaveDebugRunRequestBytes = 512 << 10
	maxSavedDebugRunNameLen     = 256
	maxSavedDebugRunNoteLen     = 4096
	maxClientCtxTransactions    = 2000
	maxClientCtxDepth           = 32
	maxClientCtxSeedVarNames    = 1000
	maxClientCtxOverridePaths   = 500
	maxClientCtxInputs          = 500
)

var errSavedDebugRunEvidenceTooLarge = errors.New("saved debug evidence exceeds byte cap")

type ScriptDebugSavedRunLocation struct {
	Phase       string   `json:"phase"`
	ActionIndex int      `json:"actionIndex"`
	Path        []string `json:"path"`
}

type ScriptDebugSavedRunTransactionDef struct {
	Key       string                              `json:"key"`
	Name      string                              `json:"name"`
	Kind      string                              `json:"kind"`
	Mode      string                              `json:"mode"`
	Phase     string                              `json:"phase"`
	LoopDepth int                                 `json:"loopDepth"`
	Location  *ScriptDebugSavedRunLocation        `json:"location,omitempty"`
	Start     *ScriptDebugSavedRunLocation        `json:"start,omitempty"`
	End       *ScriptDebugSavedRunLocation        `json:"end,omitempty"`
	Children  []ScriptDebugSavedRunTransactionDef `json:"children"`
}

type ScriptDebugSavedRunInputRef struct {
	Name      string `json:"name"`
	Source    string `json:"source"`
	Selection string `json:"selection"`
	Update    string `json:"update,omitempty"`
	StartRow  *int   `json:"startRow,omitempty"`
	Seed      *int   `json:"seed,omitempty"`
}

// ScriptDebugSavedRunClientContext stores non-sensitive editor metadata needed
// to reconstruct a saved debug summary without storing variable values, override
// values, breakpoints, or script bodies.
type ScriptDebugSavedRunClientContext struct {
	ScriptName           string                              `json:"script_name,omitempty"`
	Target               string                              `json:"target,omitempty"`
	FailurePolicy        string                              `json:"failure_policy,omitempty"`
	Iterations           int                                 `json:"iterations,omitempty"`
	DataSourceCount      int                                 `json:"data_source_count,omitempty"`
	Capture              string                              `json:"capture,omitempty"`
	NetworkTrace         *bool                               `json:"network_trace,omitempty"`
	IgnoreThinkTime      *bool                               `json:"ignore_think_time,omitempty"`
	AfterFailure         string                              `json:"after_failure,omitempty"`
	SeedVariableNames    []string                            `json:"seed_variable_names,omitempty"`
	RuntimeOverridePaths []string                            `json:"runtime_override_paths,omitempty"`
	Transactions         []ScriptDebugSavedRunTransactionDef `json:"transactions,omitempty"`
	Inputs               []ScriptDebugSavedRunInputRef       `json:"inputs,omitempty"`
}

type ScriptDebugSavedRunSaveRequest struct {
	Name          string          `json:"name"`
	Note          string          `json:"note,omitempty"`
	ClientContext json.RawMessage `json:"client_context,omitempty"`
}

type ScriptDebugTrimmedCounts struct {
	Screenshots          int `json:"screenshots,omitempty"`
	HTML                 int `json:"html,omitempty"`
	NetworkBodies        int `json:"network_bodies,omitempty"`
	Snapshots            int `json:"snapshots,omitempty"`
	RawOutputLines       int `json:"raw_output_lines,omitempty"`
	DebugLogs            int `json:"debug_logs,omitempty"`
	CompactedEvents      int `json:"compacted_events,omitempty"`
	DroppedPassingEvents int `json:"dropped_passing_events,omitempty"`
	DroppedFailedEvents  int `json:"dropped_failed_events,omitempty"`
	DroppedLogs          int `json:"dropped_logs,omitempty"`
}

func (c ScriptDebugTrimmedCounts) any() bool {
	return c.Screenshots > 0 || c.HTML > 0 || c.NetworkBodies > 0 || c.Snapshots > 0 || c.RawOutputLines > 0 ||
		c.DebugLogs > 0 || c.CompactedEvents > 0 || c.DroppedPassingEvents > 0 ||
		c.DroppedFailedEvents > 0 || c.DroppedLogs > 0
}

type ScriptDebugSingleUserHeader struct {
	Outcome         string                    `json:"outcome"`
	Protocol        string                    `json:"protocol"`
	Iterations      int                       `json:"iterations"`
	PassedActions   int                       `json:"passed_actions"`
	FailedActions   int                       `json:"failed_actions"`
	ElapsedMS       int64                     `json:"elapsed_ms"`
	StartedAt       time.Time                 `json:"started_at"`
	CompletedAt     time.Time                 `json:"completed_at"`
	EvidenceTrimmed bool                      `json:"evidence_trimmed"`
	TrimmedCounts   *ScriptDebugTrimmedCounts `json:"trimmed_counts,omitempty"`
}

type ScriptDebugSavedRunSaveResponse struct {
	Run     storage.ScriptDebugRunMeta `json:"run"`
	Created bool                       `json:"created"`
}

type ScriptDebugSavedRunListResponse struct {
	ScriptID string                         `json:"script_id"`
	Runs     []storage.ScriptDebugRunHeader `json:"runs"`
	Count    int                            `json:"count"`
	Limit    int                            `json:"limit"`
}

type ScriptDebugSavedRunDetailResponse struct {
	Run storage.ScriptDebugRunMeta `json:"run"`
}

type ScriptDebugSavedRunEvidenceResponse struct {
	RunID         string          `json:"run_id"`
	ScriptID      string          `json:"script_id"`
	ProjectID     string          `json:"project_id"`
	Mode          string          `json:"mode"`
	Header        json.RawMessage `json:"header"`
	Evidence      json.RawMessage `json:"evidence"`
	ClientContext json.RawMessage `json:"client_context"`
}

type scriptDebugSavedSessionPayload struct {
	Session *ScriptDebugSession `json:"session"`
}

type ScriptDebugConcurrencyTrimmedCounts struct {
	DroppedSampledSuccessEvents   int `json:"dropped_sampled_success_events,omitempty"`
	DroppedInfoDebugLogs          int `json:"dropped_info_debug_logs,omitempty"`
	DroppedNonSampleFailureEvents int `json:"dropped_non_sample_failure_events,omitempty"`
	DroppedErrorWarnLogs          int `json:"dropped_error_warn_logs,omitempty"`
	DroppedSampleFailureEvents    int `json:"dropped_sample_failure_events,omitempty"`
}

func (c ScriptDebugConcurrencyTrimmedCounts) any() bool {
	return c.DroppedSampledSuccessEvents > 0 || c.DroppedInfoDebugLogs > 0 ||
		c.DroppedNonSampleFailureEvents > 0 || c.DroppedErrorWarnLogs > 0 ||
		c.DroppedSampleFailureEvents > 0
}

type ScriptDebugConcurrencySavedHeader struct {
	Outcome          string                               `json:"outcome"`
	Protocol         string                               `json:"protocol"`
	VUsers           int                                  `json:"vusers"`
	StopMode         string                               `json:"stop_mode"`
	DurationSeconds  int                                  `json:"duration_seconds,omitempty"`
	TargetIterations int                                  `json:"target_iterations,omitempty"`
	Iterations       int64                                `json:"iterations"`
	ErrorRate        float64                              `json:"error_rate"`
	ElapsedMS        int64                                `json:"elapsed_ms"`
	StartedAt        time.Time                            `json:"started_at"`
	CompletedAt      time.Time                            `json:"completed_at"`
	EvidenceTrimmed  bool                                 `json:"evidence_trimmed"`
	TrimmedCounts    *ScriptDebugConcurrencyTrimmedCounts `json:"trimmed_counts,omitempty"`
}

type scriptDebugSavedConcurrencyEvidencePayload struct {
	Session *ScriptDebugSession        `json:"session"`
	Events  []engine.ReplayActionEvent `json:"events,omitempty"`
	Logs    []ScriptDebugLogEntry      `json:"logs,omitempty"`
}

func (s *Server) configureSavedScriptDebugRunPruner(store storage.Store) {
	if s == nil || s.scriptDebug == nil || store == nil {
		return
	}
	runStore, ok := store.(storage.ScriptDebugRunStore)
	if !ok {
		return
	}
	s.scriptDebug.SetSavedRunPruner(func(now time.Time) {
		if s.leadership != nil && !s.leadership.IsLeader() {
			return
		}
		baseCtx := s.startupContext
		if baseCtx == nil {
			baseCtx = context.Background()
		}
		ctx, cancel := context.WithTimeout(baseCtx, defaultCacheWriteTimeout)
		defer cancel()
		if _, err := runStore.PruneExpiredScriptDebugRuns(ctx, now); err != nil && ctx.Err() == nil {
			slog.Warn("prune expired saved script debug runs", "error", err)
		}
	})
}

func (s *Server) scriptDebugRunStore() (storage.ScriptDebugRunStore, bool) {
	if s == nil || s.store == nil {
		return nil, false
	}
	rs, ok := s.store.(storage.ScriptDebugRunStore)
	return rs, ok
}

func validateClientContextTransactions(nodes []ScriptDebugSavedRunTransactionDef, depth int, total *int) error {
	if depth > maxClientCtxDepth {
		return fmt.Errorf("client_context.transactions exceeds max nesting depth %d", maxClientCtxDepth)
	}
	for _, node := range nodes {
		*total++
		if *total > maxClientCtxTransactions {
			return fmt.Errorf("client_context.transactions exceeds max node count %d", maxClientCtxTransactions)
		}
		if err := validateClientContextTransactions(node.Children, depth+1, total); err != nil {
			return err
		}
	}
	return nil
}

func hasControlChars(value string) bool {
	for _, r := range value {
		if r < 0x20 || unicode.IsControl(r) {
			return true
		}
	}
	return false
}

func validateSavedRunClientContext(raw json.RawMessage) (json.RawMessage, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return json.RawMessage(`{}`), nil
	}
	if len(trimmed) > storage.MaxSavedDebugRunClientContextBytes {
		return nil, fmt.Errorf("client_context exceeds %d bytes", storage.MaxSavedDebugRunClientContextBytes)
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	var parsed ScriptDebugSavedRunClientContext
	if err := dec.Decode(&parsed); err != nil {
		return nil, fmt.Errorf("invalid client_context: %w", err)
	}
	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		return nil, errors.New("invalid client_context: unexpected trailing data")
	}
	if len(parsed.ScriptName) > maxSavedDebugRunNameLen || len(parsed.Target) > 2048 || len(parsed.FailurePolicy) > 128 {
		return nil, errors.New("invalid client_context: string field exceeds limit")
	}
	if parsed.Iterations < 0 || parsed.DataSourceCount < 0 {
		return nil, errors.New("invalid client_context: negative count")
	}
	switch parsed.Capture {
	case "", "diagnostic", "errors", "script":
	default:
		return nil, errors.New("invalid client_context.capture")
	}
	switch parsed.AfterFailure {
	case "", "test-run", "continue", "stop":
	default:
		return nil, errors.New("invalid client_context.after_failure")
	}
	if len(parsed.SeedVariableNames) > maxClientCtxSeedVarNames {
		return nil, fmt.Errorf("client_context.seed_variable_names exceeds %d entries", maxClientCtxSeedVarNames)
	}
	for _, name := range parsed.SeedVariableNames {
		if strings.TrimSpace(name) == "" || len(name) > 256 || hasControlChars(name) {
			return nil, errors.New("invalid entry in client_context.seed_variable_names")
		}
	}
	if len(parsed.RuntimeOverridePaths) > maxClientCtxOverridePaths {
		return nil, fmt.Errorf("client_context.runtime_override_paths exceeds %d entries", maxClientCtxOverridePaths)
	}
	for _, path := range parsed.RuntimeOverridePaths {
		if strings.TrimSpace(path) == "" || len(path) > 256 || hasControlChars(path) {
			return nil, errors.New("invalid entry in client_context.runtime_override_paths")
		}
	}
	if len(parsed.Inputs) > maxClientCtxInputs {
		return nil, fmt.Errorf("client_context.inputs exceeds %d entries", maxClientCtxInputs)
	}
	totalTx := 0
	if err := validateClientContextTransactions(parsed.Transactions, 1, &totalTx); err != nil {
		return nil, err
	}
	normalized, err := json.Marshal(parsed)
	if err != nil {
		return nil, err
	}
	if len(normalized) > storage.MaxSavedDebugRunClientContextBytes {
		return nil, fmt.Errorf("client_context exceeds %d bytes", storage.MaxSavedDebugRunClientContextBytes)
	}
	return json.RawMessage(normalized), nil
}

func isDebugSummaryExcludedContainerType(actionType string) bool {
	switch actionType {
	case "http_sequence", "control_if", "control_switch", "control_loop", "control_parallel":
		return true
	default:
		return false
	}
}

func sessionOutcomeLabel(session *ScriptDebugSession) string {
	if session == nil {
		return "passed"
	}
	if session.Status == ScriptDebugStopped || (session.FinalReport != nil && session.FinalReport.Stopped) {
		return "stopped"
	}
	if session.Status == ScriptDebugFailed || (session.FinalReport != nil && !session.FinalReport.Success) {
		return "failed"
	}
	return "passed"
}

func singleUserEventKey(event engine.ReplayActionEvent) string {
	if event.EventID != "" {
		return "id:" + event.EventID
	}
	return fmt.Sprintf("idx:%d:%s:%d:%s", event.EventIndex, event.Phase, event.ActionIndex, event.StartedAt.Format(time.RFC3339Nano))
}

func truncateUTF8ToMaxBytes(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(s) <= maxBytes && utf8.ValidString(s) {
		return s
	}
	var b strings.Builder
	b.Grow(min(len(s), maxBytes))
	for _, r := range s {
		n := utf8.RuneLen(r)
		if n < 0 {
			continue
		}
		if b.Len()+n > maxBytes {
			break
		}
		b.WriteRune(r)
	}
	return strings.TrimSpace(b.String())
}

// ComputeSingleUserSavedRunHeader derives the viewer-safe summary header matching
// debugSummaryModel (dashboard/src/components/debugCompletionModel.ts:48-111).
func ComputeSingleUserSavedRunHeader(session *ScriptDebugSession, iterations int, trimmedCounts ScriptDebugTrimmedCounts) ScriptDebugSingleUserHeader {
	var rawEvents []engine.ReplayActionEvent
	if session != nil {
		if session.FinalReport != nil && session.FinalReport.Events != nil {
			rawEvents = session.FinalReport.Events
		} else {
			rawEvents = session.Events
		}
	}
	seen := make(map[string]struct{}, len(rawEvents))
	passed, failed := 0, 0
	if session != nil && !session.RuntimeEvidenceUnavailable && (session.FinalReport == nil || !session.FinalReport.RuntimeEvidenceUnavailable) {
		for _, event := range rawEvents {
			key := singleUserEventKey(event)
			if _, exists := seen[key]; exists || isDebugSummaryExcludedContainerType(event.ActionType) {
				continue
			}
			seen[key] = struct{}{}
			if event.Success {
				passed++
			} else {
				failed++
			}
		}
	}
	var startedAt, completedAt time.Time
	protocolName := ""
	if session != nil {
		protocolName = session.Protocol
		if session.FinalReport != nil && !session.FinalReport.StartedAt.IsZero() {
			startedAt = session.FinalReport.StartedAt
		} else if session.StartedAt != nil {
			startedAt = *session.StartedAt
		}
		if session.FinalReport != nil && !session.FinalReport.CompletedAt.IsZero() {
			completedAt = session.FinalReport.CompletedAt
		} else if session.CompletedAt != nil {
			completedAt = *session.CompletedAt
		}
		if session.FinalReport != nil && session.FinalReport.Protocol != "" && protocolName == "" {
			protocolName = session.FinalReport.Protocol
		}
	}
	startedAt = startedAt.UTC()
	completedAt = completedAt.UTC()
	var elapsedMS int64
	if !startedAt.IsZero() && !completedAt.IsZero() {
		if delta := completedAt.Sub(startedAt).Milliseconds(); delta > 0 {
			elapsedMS = delta
		}
	}
	if iterations <= 0 {
		iterations = 1
	}
	header := ScriptDebugSingleUserHeader{
		Outcome:         sessionOutcomeLabel(session),
		Protocol:        protocolName,
		Iterations:      iterations,
		PassedActions:   passed,
		FailedActions:   failed,
		ElapsedMS:       elapsedMS,
		StartedAt:       startedAt,
		CompletedAt:     completedAt,
		EvidenceTrimmed: trimmedCounts.any(),
	}
	if header.EvidenceTrimmed {
		cp := trimmedCounts
		header.TrimmedCounts = &cp
	}
	return header
}

func marshalSingleUserEvidence(session *ScriptDebugSession) ([]byte, error) {
	return json.Marshal(scriptDebugSavedSessionPayload{Session: session})
}

func allSessionEventSlices(session *ScriptDebugSession) []*[]engine.ReplayActionEvent {
	var slices []*[]engine.ReplayActionEvent
	if session != nil {
		if session.FinalReport != nil && len(session.FinalReport.Events) > 0 {
			slices = append(slices, &session.FinalReport.Events)
		}
		if len(session.Events) > 0 {
			slices = append(slices, &session.Events)
		}
	}
	return slices
}

func visitSessionSnapshots(session *ScriptDebugSession, fn func(*protocol.ErrorSnapshot)) {
	if session == nil {
		return
	}
	seen := make(map[*protocol.ErrorSnapshot]struct{})
	visit := func(snap *protocol.ErrorSnapshot) {
		if snap == nil {
			return
		}
		if _, ok := seen[snap]; ok {
			return
		}
		seen[snap] = struct{}{}
		fn(snap)
	}
	if session.CurrentEvent != nil {
		visit(session.CurrentEvent.Snapshot)
	}
	for _, evSlice := range allSessionEventSlices(session) {
		for i := range *evSlice {
			visit((*evSlice)[i].Snapshot)
		}
	}
	if session.FinalReport != nil {
		for _, snap := range session.FinalReport.Snapshots {
			visit(snap)
		}
	}
}

func visitSessionEvents(session *ScriptDebugSession, fn func(*engine.ReplayActionEvent)) {
	if session == nil {
		return
	}
	if session.CurrentEvent != nil {
		fn(session.CurrentEvent)
	}
	for _, evSlice := range allSessionEventSlices(session) {
		for i := range *evSlice {
			fn(&(*evSlice)[i])
		}
	}
}

func snapshotRetentionSignature(snap *protocol.ErrorSnapshot) string {
	if snap == nil {
		return ""
	}
	return fmt.Sprintf("%s|%s|%d|%s|%s", snap.RequestMethod, snap.RequestURL, snap.ResponseStatus, snap.PageURL, snap.PageTitle)
}

func collectRetainedSnapshotRefs(session *ScriptDebugSession) (
	allPtrs map[*protocol.ErrorSnapshot]struct{},
	allSigs map[string]struct{},
	failurePtrs map[*protocol.ErrorSnapshot]struct{},
	failureSigs map[string]struct{},
) {
	allPtrs = make(map[*protocol.ErrorSnapshot]struct{})
	allSigs = make(map[string]struct{})
	failurePtrs = make(map[*protocol.ErrorSnapshot]struct{})
	failureSigs = make(map[string]struct{})
	record := func(ev *engine.ReplayActionEvent) {
		if ev == nil || ev.Snapshot == nil {
			return
		}
		snap := ev.Snapshot
		allPtrs[snap] = struct{}{}
		sig := snapshotRetentionSignature(snap)
		allSigs[sig] = struct{}{}
		if !ev.Success {
			failurePtrs[snap] = struct{}{}
			failureSigs[sig] = struct{}{}
		}
	}
	visitSessionEvents(session, record)
	return allPtrs, allSigs, failurePtrs, failureSigs
}

func pruneDetachedReportSnapshots(session *ScriptDebugSession, detached []*protocol.ErrorSnapshot, counts *ScriptDebugTrimmedCounts) {
	if session == nil || session.FinalReport == nil || len(session.FinalReport.Snapshots) == 0 || len(detached) == 0 {
		return
	}
	detachedPtrs := make(map[*protocol.ErrorSnapshot]struct{}, len(detached))
	detachedSigs := make(map[string]struct{}, len(detached))
	for _, snap := range detached {
		if snap == nil {
			continue
		}
		detachedPtrs[snap] = struct{}{}
		detachedSigs[snapshotRetentionSignature(snap)] = struct{}{}
	}
	allPtrs, allSigs, _, _ := collectRetainedSnapshotRefs(session)
	kept := make([]*protocol.ErrorSnapshot, 0, len(session.FinalReport.Snapshots))
	for _, snap := range session.FinalReport.Snapshots {
		if snap == nil {
			continue
		}
		if _, referenced := allPtrs[snap]; referenced {
			kept = append(kept, snap)
			continue
		}
		if _, wasDetached := detachedPtrs[snap]; wasDetached {
			counts.Snapshots++
			continue
		}
		sig := snapshotRetentionSignature(snap)
		if _, sigDetached := detachedSigs[sig]; sigDetached {
			if _, sigReferenced := allSigs[sig]; !sigReferenced {
				counts.Snapshots++
				continue
			}
		}
		kept = append(kept, snap)
	}
	session.FinalReport.Snapshots = kept
}

func stripPassingReportSnapshots(session *ScriptDebugSession, maxBytes int, counts *ScriptDebugTrimmedCounts) ([]byte, error) {
	encoded, err := marshalSingleUserEvidence(session)
	if err != nil || len(encoded) <= maxBytes || session == nil || session.FinalReport == nil || len(session.FinalReport.Snapshots) == 0 {
		return encoded, err
	}
	allPtrs, allSigs, failurePtrs, failureSigs := collectRetainedSnapshotRefs(session)
	kept := make([]*protocol.ErrorSnapshot, 0, len(session.FinalReport.Snapshots))
	removed := 0
	for _, snap := range session.FinalReport.Snapshots {
		if snap == nil {
			continue
		}
		sig := snapshotRetentionSignature(snap)
		if _, failPtr := failurePtrs[snap]; failPtr {
			kept = append(kept, snap)
			continue
		}
		if _, failSig := failureSigs[sig]; failSig {
			kept = append(kept, snap)
			continue
		}
		_, anyPtr := allPtrs[snap]
		_, anySig := allSigs[sig]
		isPassingStatus := snap.ResponseStatus > 0 && snap.ResponseStatus < 400
		isUnreferencedZero := snap.ResponseStatus == 0 && !anyPtr && !anySig
		if isPassingStatus || isUnreferencedZero {
			removed++
			continue
		}
		kept = append(kept, snap)
	}
	if removed == 0 {
		return encoded, nil
	}
	session.FinalReport.Snapshots = kept
	counts.Snapshots += removed
	return marshalSingleUserEvidence(session)
}

func stripSingleUserScreenshots(session *ScriptDebugSession, counts *ScriptDebugTrimmedCounts) {
	countedEvents := make(map[string]bool)
	visitSessionEvents(session, func(ev *engine.ReplayActionEvent) {
		if ev.Screenshot != "" {
			ev.Screenshot = ""
			ev.ScreenshotOmitted = true
			key := singleUserEventKey(*ev)
			if !countedEvents[key] {
				countedEvents[key] = true
				counts.Screenshots++
			}
		}
	})
	visitSessionSnapshots(session, func(snap *protocol.ErrorSnapshot) {
		if snap.ScreenshotBase64 != "" {
			snap.ScreenshotBase64 = ""
			snap.ScreenshotOmitted = true
			counts.Screenshots++
		}
	})
}

func stripSingleUserHTML(session *ScriptDebugSession, counts *ScriptDebugTrimmedCounts) {
	countedEvents := make(map[string]bool)
	visitSessionEvents(session, func(ev *engine.ReplayActionEvent) {
		if ev.HTML != "" {
			ev.HTML = ""
			key := singleUserEventKey(*ev)
			if !countedEvents[key] {
				countedEvents[key] = true
				counts.HTML++
			}
		}
	})
	visitSessionSnapshots(session, func(snap *protocol.ErrorSnapshot) {
		if snap.HTML != "" {
			snap.HTML = ""
			counts.HTML++
		}
	})
}

func stripSingleUserNetworkBodies(session *ScriptDebugSession, counts *ScriptDebugTrimmedCounts) {
	countedEntries := make(map[string]bool)
	stripEntries := func(keyPrefix string, countDup bool, entries []protocol.NetworkEntry) {
		for i := range entries {
			cleared := false
			if entries[i].RequestBody != "" {
				entries[i].RequestBody = ""
				cleared = true
			}
			if entries[i].HAR != nil {
				if entries[i].HAR.RequestBody != nil {
					entries[i].HAR.RequestBody = nil
					cleared = true
				}
				if entries[i].HAR.ResponseBody != nil {
					entries[i].HAR.ResponseBody = nil
					cleared = true
				}
			}
			if cleared {
				if !countDup {
					entryKey := fmt.Sprintf("%s#%d", keyPrefix, i)
					if countedEntries[entryKey] {
						continue
					}
					countedEntries[entryKey] = true
				}
				counts.NetworkBodies++
			}
		}
	}
	visitSessionEvents(session, func(ev *engine.ReplayActionEvent) {
		stripEntries(singleUserEventKey(*ev), false, ev.Network)
	})
	visitSessionSnapshots(session, func(snap *protocol.ErrorSnapshot) {
		stripEntries("", true, snap.NetworkEntries)
		for i := range snap.Resources {
			if snap.Resources[i].ResponseBody != "" {
				snap.Resources[i].ResponseBody = ""
				counts.NetworkBodies++
			}
		}
	})
}

func compactOrDropSingleUserEvents(session *ScriptDebugSession, passing bool, drop bool, maxBytes int, counts *ScriptDebugTrimmedCounts) ([]byte, error) {
	encoded, err := marshalSingleUserEvidence(session)
	if err != nil || len(encoded) <= maxBytes {
		return encoded, err
	}
	countedKeys := make(map[string]bool)
	droppedKeys := make(map[string]bool)
	for _, evSlice := range allSessionEventSlices(session) {
		if !drop {
			for i := 0; i < len(*evSlice) && len(encoded) > maxBytes; {
				if (*evSlice)[i].Success != passing {
					i++
					continue
				}
				// Compact in batches so large traces remain linear-time.
				excess := len(encoded) - maxBytes
				saved := 0
				var detached []*protocol.ErrorSnapshot
				for i < len(*evSlice) && saved < excess {
					if (*evSlice)[i].Success != passing {
						i++
						continue
					}
					prevSnap := (*evSlice)[i].Snapshot
					beforeBytes := engine.ReplayActionEventRetentionBytes((*evSlice)[i])
					compact := engine.BoundReplayActionEventForRetention((*evSlice)[i], false)
					afterBytes := engine.ReplayActionEventRetentionBytes(compact)
					if afterBytes < beforeBytes {
						key := singleUserEventKey((*evSlice)[i])
						(*evSlice)[i] = compact
						if prevSnap != nil && compact.Snapshot == nil {
							detached = append(detached, prevSnap)
						}
						if !countedKeys[key] {
							countedKeys[key] = true
							counts.CompactedEvents++
						}
						saved += beforeBytes - afterBytes
					}
					i++
				}
				pruneDetachedReportSnapshots(session, detached, counts)
				encoded, err = marshalSingleUserEvidence(session)
				if err != nil {
					return nil, err
				}
			}
			continue
		}

		// Drop oldest matching events in batches estimated from current excess.
		for len(encoded) > maxBytes {
			excess := len(encoded) - maxBytes
			freed := 0
			kept := make([]engine.ReplayActionEvent, 0, len(*evSlice))
			droppedInBatch := 0
			mutated := false
			var detached []*protocol.ErrorSnapshot
			for idx, ev := range *evSlice {
				key := singleUserEventKey(ev)
				if droppedKeys[key] {
					if ev.Snapshot != nil {
						detached = append(detached, ev.Snapshot)
					}
					mutated = true
					continue
				}
				if ev.Success == passing && freed < excess {
					freed += max(128, engine.ReplayActionEventRetentionBytes(ev))
					droppedKeys[key] = true
					if ev.Snapshot != nil {
						detached = append(detached, ev.Snapshot)
					}
					if !countedKeys[key] {
						countedKeys[key] = true
						droppedInBatch++
					}
					mutated = true
					continue
				}
				kept = append(kept, (*evSlice)[idx])
			}
			if !mutated {
				break
			}
			*evSlice = kept
			if passing {
				counts.DroppedPassingEvents += droppedInBatch
			} else {
				counts.DroppedFailedEvents += droppedInBatch
			}
			pruneDetachedReportSnapshots(session, detached, counts)
			encoded, err = marshalSingleUserEvidence(session)
			if err != nil {
				return nil, err
			}
		}
	}
	if session != nil && session.CurrentEvent != nil && session.CurrentEvent.Success == passing && len(encoded) > maxBytes {
		prevSnap := session.CurrentEvent.Snapshot
		key := singleUserEventKey(*session.CurrentEvent)
		if !drop {
			compact := engine.BoundReplayActionEventForRetention(*session.CurrentEvent, false)
			if engine.ReplayActionEventRetentionBytes(compact) < engine.ReplayActionEventRetentionBytes(*session.CurrentEvent) {
				*session.CurrentEvent = compact
				if prevSnap != nil && compact.Snapshot == nil {
					pruneDetachedReportSnapshots(session, []*protocol.ErrorSnapshot{prevSnap}, counts)
				}
				if !countedKeys[key] {
					countedKeys[key] = true
					counts.CompactedEvents++
				}
				encoded, err = marshalSingleUserEvidence(session)
			}
		} else {
			session.CurrentEvent = nil
			if prevSnap != nil {
				pruneDetachedReportSnapshots(session, []*protocol.ErrorSnapshot{prevSnap}, counts)
			}
			if !countedKeys[key] {
				countedKeys[key] = true
				if passing {
					counts.DroppedPassingEvents++
				} else {
					counts.DroppedFailedEvents++
				}
			}
			encoded, err = marshalSingleUserEvidence(session)
		}
	}
	return encoded, err
}

func dropSingleUserLogs(session *ScriptDebugSession, debugOnly bool, maxBytes int, counts *ScriptDebugTrimmedCounts) ([]byte, error) {
	if session == nil || len(session.Logs) == 0 {
		return marshalSingleUserEvidence(session)
	}
	encoded, err := marshalSingleUserEvidence(session)
	if err != nil || len(encoded) <= maxBytes {
		return encoded, err
	}
	if debugOnly {
		kept := make([]ScriptDebugLogEntry, 0, len(session.Logs))
		removed := 0
		for _, entry := range session.Logs {
			if strings.EqualFold(entry.Level, "debug") || strings.EqualFold(entry.Level, "trace") {
				removed++
				continue
			}
			kept = append(kept, entry)
		}
		session.Logs = kept
		counts.DebugLogs += removed
		return marshalSingleUserEvidence(session)
	}

	for len(session.Logs) > 0 && len(encoded) > maxBytes {
		excess := len(encoded) - maxBytes
		dropCount := max(1, min(len(session.Logs), (excess+127)/128))
		session.Logs = session.Logs[dropCount:]
		counts.DroppedLogs += dropCount
		encoded, err = marshalSingleUserEvidence(session)
		if err != nil {
			return nil, err
		}
	}
	return encoded, nil
}

func trimSingleUserEvidenceToCap(session *ScriptDebugSession, maxBytes int) ([]byte, ScriptDebugTrimmedCounts, error) {
	var counts ScriptDebugTrimmedCounts
	encoded, err := marshalSingleUserEvidence(session)
	if err != nil || len(encoded) <= maxBytes {
		return encoded, counts, err
	}

	stripSingleUserScreenshots(session, &counts)
	if encoded, err = marshalSingleUserEvidence(session); err != nil || len(encoded) <= maxBytes {
		return encoded, counts, err
	}

	stripSingleUserHTML(session, &counts)
	if encoded, err = marshalSingleUserEvidence(session); err != nil || len(encoded) <= maxBytes {
		return encoded, counts, err
	}

	stripSingleUserNetworkBodies(session, &counts)
	if encoded, err = marshalSingleUserEvidence(session); err != nil || len(encoded) <= maxBytes {
		return encoded, counts, err
	}

	if len(session.RawOutput) > 0 {
		counts.RawOutputLines = len(session.RawOutput)
		session.RawOutput = nil
		if encoded, err = marshalSingleUserEvidence(session); err != nil || len(encoded) <= maxBytes {
			return encoded, counts, err
		}
	}

	if encoded, err = dropSingleUserLogs(session, true, maxBytes, &counts); err != nil || len(encoded) <= maxBytes {
		return encoded, counts, err
	}

	// Compact then drop oldest passing events.
	if encoded, err = compactOrDropSingleUserEvents(session, true, false, maxBytes, &counts); err != nil || len(encoded) <= maxBytes {
		return encoded, counts, err
	}
	if encoded, err = compactOrDropSingleUserEvents(session, true, true, maxBytes, &counts); err != nil || len(encoded) <= maxBytes {
		return encoded, counts, err
	}
	if encoded, err = stripPassingReportSnapshots(session, maxBytes, &counts); err != nil || len(encoded) <= maxBytes {
		return encoded, counts, err
	}

	// Failed events and their logs go last.
	if encoded, err = dropSingleUserLogs(session, false, maxBytes, &counts); err != nil || len(encoded) <= maxBytes {
		return encoded, counts, err
	}
	if encoded, err = compactOrDropSingleUserEvents(session, false, false, maxBytes, &counts); err != nil || len(encoded) <= maxBytes {
		return encoded, counts, err
	}
	if encoded, err = compactOrDropSingleUserEvents(session, false, true, maxBytes, &counts); err != nil || len(encoded) <= maxBytes {
		return encoded, counts, err
	}
	if session.FinalReport != nil && len(session.FinalReport.Snapshots) > 0 && len(encoded) > maxBytes {
		counts.Snapshots += len(session.FinalReport.Snapshots)
		session.FinalReport.Snapshots = nil
		if encoded, err = marshalSingleUserEvidence(session); err != nil || len(encoded) <= maxBytes {
			return encoded, counts, err
		}
	}
	if session.FinalReport != nil && len(session.FinalReport.FinalVariables) > 0 && len(encoded) > maxBytes {
		session.FinalReport.FinalVariables = nil
		if encoded, err = marshalSingleUserEvidence(session); err != nil || len(encoded) <= maxBytes {
			return encoded, counts, err
		}
	}
	if len(encoded) > maxBytes {
		return nil, counts, fmt.Errorf("saved debug evidence exceeds %d byte cap: %w", maxBytes, errSavedDebugRunEvidenceTooLarge)
	}
	return encoded, counts, nil
}

func scrubConcurrencySavedLog(entry ScriptDebugLogEntry, redaction *engine.RedactionConfig) ScriptDebugLogEntry {
	out := cloneScriptDebugLogEntry(entry)
	out.Category = engine.ScrubSensitiveTextWithConfig(entry.Category, redaction)
	out.Phase = engine.ScrubSensitiveTextWithConfig(entry.Phase, redaction)
	out.ActionName = engine.ScrubSensitiveTextWithConfig(entry.ActionName, redaction)
	out.Message = engine.ScrubSensitiveTextWithConfig(entry.Message, redaction)
	out.Raw = engine.ScrubSensitiveTextWithConfig(entry.Raw, redaction)
	return out
}

func scrubConcurrencySummaryForSave(summary *ScriptDebugConcurrencySummary, redaction *engine.RedactionConfig) {
	if summary == nil {
		return
	}
	summary.ScriptName = engine.ScrubSensitiveTextWithConfig(summary.ScriptName, redaction)
	for i := range summary.OutcomeReasons {
		summary.OutcomeReasons[i] = engine.ScrubSensitiveTextWithConfig(summary.OutcomeReasons[i], redaction)
	}
	for i := range summary.Warnings {
		summary.Warnings[i] = engine.ScrubSensitiveTextWithConfig(summary.Warnings[i], redaction)
	}
	for i := range summary.Requests {
		summary.Requests[i].Name = engine.ScrubSensitiveTextWithConfig(summary.Requests[i].Name, redaction)
	}
	for i := range summary.ErrorGroups {
		summary.ErrorGroups[i].Action = engine.ScrubSensitiveTextWithConfig(summary.ErrorGroups[i].Action, redaction)
		summary.ErrorGroups[i].Message = engine.ScrubSensitiveTextWithConfig(summary.ErrorGroups[i].Message, redaction)
	}
	for i := range summary.VUserRows {
		summary.VUserRows[i].InitError = engine.ScrubSensitiveTextWithConfig(summary.VUserRows[i].InitError, redaction)
		if summary.VUserRows[i].FirstError != nil {
			summary.VUserRows[i].FirstError.Action = engine.ScrubSensitiveTextWithConfig(summary.VUserRows[i].FirstError.Action, redaction)
			summary.VUserRows[i].FirstError.Message = engine.ScrubSensitiveTextWithConfig(summary.VUserRows[i].FirstError.Message, redaction)
		}
	}
	summary.Reconciliation.Note = engine.ScrubSensitiveTextWithConfig(summary.Reconciliation.Note, redaction)
}

func buildCompactConcurrencySessionMeta(session *ScriptDebugSession, redaction *engine.RedactionConfig) *ScriptDebugSession {
	if session == nil {
		return nil
	}
	var reportCopy *engine.ReplayReport
	if session.FinalReport != nil {
		reportCopy = cloneBrowserReplayReport(session.FinalReport)
		if reportCopy != nil {
			reportCopy.Events = nil
			reportCopy.FinalVariables = nil
			reportCopy.Snapshots = nil
			reportCopy.Group = engine.ScrubSensitiveTextWithConfig(reportCopy.Group, redaction)
			reportCopy.Error = engine.ScrubSensitiveTextWithConfig(reportCopy.Error, redaction)
			reportCopy.RuntimeProfile.Name = engine.ScrubSensitiveTextWithConfig(reportCopy.RuntimeProfile.Name, redaction)
		}
	}
	profileCopy := cloneEngineReplayRuntimeProfile(&session.RuntimeProfile)
	profileCopy.Name = engine.ScrubSensitiveTextWithConfig(profileCopy.Name, redaction)
	return &ScriptDebugSession{
		SessionIncarnation:         session.SessionIncarnation,
		StateRevision:              session.StateRevision,
		RuntimeState:               session.RuntimeState,
		RuntimeEvidenceUnavailable: session.RuntimeEvidenceUnavailable,
		HAR:                        session.HAR,
		ID:                         session.ID,
		Mode:                       storage.ScriptDebugRunModeConcurrency,
		ScriptID:                   session.ScriptID,
		ProjectID:                  session.ProjectID,
		ContentHash:                session.ContentHash,
		Status:                     session.Status,
		Group:                      engine.ScrubSensitiveTextWithConfig(session.Group, redaction),
		Protocol:                   session.Protocol,
		LogLevel:                   session.LogLevel,
		RuntimeOverrideFields:      append([]string(nil), session.RuntimeOverrideFields...),
		RuntimeProfile:             profileCopy,
		Preflight:                  cloneReplayPreflight(session.Preflight),
		StartedAt:                  cloneReplaySessionTime(session.StartedAt),
		CompletedAt:                cloneReplaySessionTime(session.CompletedAt),
		CurrentEventIndex:          session.CurrentEventIndex,
		Breakpoints:                append([]ScriptDebugBreakpoint(nil), session.Breakpoints...),
		BreakOnFailure:             session.BreakOnFailure,
		RunID:                      session.RunID,
		ContinueOnError:            session.ContinueOnError,
		DroppedEventCount:          session.DroppedEventCount,
		FinalReport:                reportCopy,
		Error:                      engine.ScrubSensitiveTextWithConfig(session.Error, redaction),
	}
}

// trimConcurrencyEventsPass drops oldest matching events in batches until the
// payload fits within maxBytes or no matching events remain.
func trimConcurrencyEventsPass(
	payload *scriptDebugSavedConcurrencyEvidencePayload,
	encoded []byte,
	maxBytes int,
	match func(engine.ReplayActionEvent) bool,
) ([]byte, int, error) {
	if len(encoded) <= maxBytes || payload == nil || len(payload.Events) == 0 {
		return encoded, 0, nil
	}
	var err error
	dropped := 0
	for len(encoded) > maxBytes && len(payload.Events) > 0 {
		excess := len(encoded) - maxBytes
		freed := 0
		kept := make([]engine.ReplayActionEvent, 0, len(payload.Events))
		batchDropped := 0
		for i, ev := range payload.Events {
			if match(ev) && freed < excess {
				freed += max(128, engine.ReplayActionEventRetentionBytes(ev))
				batchDropped++
				continue
			}
			kept = append(kept, payload.Events[i])
		}
		if batchDropped == 0 {
			break
		}
		payload.Events = kept
		if payload.Session != nil {
			payload.Session.DroppedEventCount += batchDropped
		}
		dropped += batchDropped
		encoded, err = json.Marshal(payload)
		if err != nil {
			return nil, dropped, err
		}
	}
	return encoded, dropped, nil
}

// trimConcurrencyLogsPass drops oldest matching log entries in batches until the
// payload fits within maxBytes or no matching logs remain.
func trimConcurrencyLogsPass(
	payload *scriptDebugSavedConcurrencyEvidencePayload,
	encoded []byte,
	maxBytes int,
	match func(ScriptDebugLogEntry) bool,
) ([]byte, int, error) {
	if len(encoded) <= maxBytes || payload == nil || len(payload.Logs) == 0 {
		return encoded, 0, nil
	}
	var err error
	dropped := 0
	for len(encoded) > maxBytes && len(payload.Logs) > 0 {
		excess := len(encoded) - maxBytes
		freed := 0
		kept := make([]ScriptDebugLogEntry, 0, len(payload.Logs))
		batchDropped := 0
		for i, entry := range payload.Logs {
			if match(entry) && freed < excess {
				est := max(160, len(entry.Message)+len(entry.Raw)+128)
				freed += est
				batchDropped++
				continue
			}
			kept = append(kept, payload.Logs[i])
		}
		if batchDropped == 0 {
			break
		}
		payload.Logs = kept
		dropped += batchDropped
		encoded, err = json.Marshal(payload)
		if err != nil {
			return nil, dropped, err
		}
	}
	return encoded, dropped, nil
}

func isConcurrencyInfoOrDebugLog(entry ScriptDebugLogEntry) bool {
	lvl := strings.ToLower(strings.TrimSpace(entry.Level))
	return lvl == "" || lvl == "trace" || lvl == "debug" || lvl == "info"
}

func buildAndTrimConcurrencyEvidenceForSave(
	session *ScriptDebugSession,
	redaction *engine.RedactionConfig,
	maxEvidenceBytes int,
) (scriptDebugSavedConcurrencyEvidencePayload, []byte, *ScriptDebugConcurrencySummary, ScriptDebugConcurrencyTrimmedCounts, error) {
	var counts ScriptDebugConcurrencyTrimmedCounts
	if session == nil || session.Concurrency == nil || session.Concurrency.Summary == nil {
		return scriptDebugSavedConcurrencyEvidencePayload{}, nil, nil, counts, errScriptDebugEvidenceUnavailable
	}
	clonedConc := cloneScriptDebugSessionConcurrency(session.Concurrency, false)
	summary := clonedConc.Summary
	scrubConcurrencySummaryForSave(summary, redaction)

	sampleFailureIDs := make(map[string]struct{})
	for _, eg := range summary.ErrorGroups {
		for _, id := range eg.SampleEventIDs {
			if id != "" {
				sampleFailureIDs[id] = struct{}{}
			}
		}
	}

	var events []engine.ReplayActionEvent
	if len(session.Events) > 0 {
		events = make([]engine.ReplayActionEvent, len(session.Events))
		for i, ev := range session.Events {
			events[i] = engine.ScrubReplayActionEvent(ev, redaction)
		}
	}
	var logs []ScriptDebugLogEntry
	if len(session.Logs) > 0 {
		logs = make([]ScriptDebugLogEntry, len(session.Logs))
		for i, entry := range session.Logs {
			logs[i] = scrubConcurrencySavedLog(entry, redaction)
		}
	}

	payload := scriptDebugSavedConcurrencyEvidencePayload{
		Session: buildCompactConcurrencySessionMeta(session, redaction),
		Events:  events,
		Logs:    logs,
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		return payload, nil, summary, counts, err
	}

	// WP5 multi-VUser trim order:
	// 1. Sampled-VUser success events (oldest first)
	if len(encoded) > maxEvidenceBytes {
		var dropped int
		encoded, dropped, err = trimConcurrencyEventsPass(&payload, encoded, maxEvidenceBytes, func(ev engine.ReplayActionEvent) bool {
			return ev.Success
		})
		counts.DroppedSampledSuccessEvents += dropped
		if err != nil {
			return payload, nil, summary, counts, err
		}
	}
	// 2. Info / debug / trace logs (oldest first)
	if len(encoded) > maxEvidenceBytes {
		var dropped int
		encoded, dropped, err = trimConcurrencyLogsPass(&payload, encoded, maxEvidenceBytes, isConcurrencyInfoOrDebugLog)
		counts.DroppedInfoDebugLogs += dropped
		if err != nil {
			return payload, nil, summary, counts, err
		}
	}
	// 3. Failure events not referenced as error group samples (oldest first)
	if len(encoded) > maxEvidenceBytes {
		var dropped int
		encoded, dropped, err = trimConcurrencyEventsPass(&payload, encoded, maxEvidenceBytes, func(ev engine.ReplayActionEvent) bool {
			if ev.Success {
				return false
			}
			_, isSample := sampleFailureIDs[ev.EventID]
			return !isSample
		})
		counts.DroppedNonSampleFailureEvents += dropped
		if err != nil {
			return payload, nil, summary, counts, err
		}
	}
	// 4. Last resort: remaining warn/error logs and sample failure events (oldest first)
	if len(encoded) > maxEvidenceBytes {
		var dropped int
		encoded, dropped, err = trimConcurrencyLogsPass(&payload, encoded, maxEvidenceBytes, func(ScriptDebugLogEntry) bool { return true })
		counts.DroppedErrorWarnLogs += dropped
		if err != nil {
			return payload, nil, summary, counts, err
		}
	}
	if len(encoded) > maxEvidenceBytes {
		var dropped int
		encoded, dropped, err = trimConcurrencyEventsPass(&payload, encoded, maxEvidenceBytes, func(ev engine.ReplayActionEvent) bool {
			return !ev.Success
		})
		counts.DroppedSampleFailureEvents += dropped
		if err != nil {
			return payload, nil, summary, counts, err
		}
	}
	if len(encoded) > maxEvidenceBytes && payload.Session != nil && payload.Session.FinalReport != nil {
		payload.Session.FinalReport = nil
		encoded, err = json.Marshal(payload)
		if err != nil {
			return payload, nil, summary, counts, err
		}
	}
	if len(encoded) > maxEvidenceBytes {
		return payload, nil, summary, counts, fmt.Errorf("saved debug evidence exceeds %d byte cap: %w", maxEvidenceBytes, errSavedDebugRunEvidenceTooLarge)
	}

	remainingFailures := 0
	if counts.DroppedSampleFailureEvents > 0 {
		retainedIDs := make(map[string]struct{}, len(payload.Events))
		for _, ev := range payload.Events {
			if ev.EventID != "" {
				retainedIDs[ev.EventID] = struct{}{}
			}
			if !ev.Success {
				remainingFailures++
			}
		}
		for i := range summary.ErrorGroups {
			if len(summary.ErrorGroups[i].SampleEventIDs) == 0 {
				continue
			}
			keptIDs := summary.ErrorGroups[i].SampleEventIDs[:0]
			for _, id := range summary.ErrorGroups[i].SampleEventIDs {
				if _, ok := retainedIDs[id]; ok {
					keptIDs = append(keptIDs, id)
				}
			}
			if len(keptIDs) == 0 {
				summary.ErrorGroups[i].SampleEventIDs = nil
			} else {
				summary.ErrorGroups[i].SampleEventIDs = keptIDs
			}
		}
	} else {
		for _, ev := range payload.Events {
			if !ev.Success {
				remainingFailures++
			}
		}
	}
	summary.Evidence.EventsRetained = len(payload.Events)
	summary.Evidence.FailureEventsRetained = remainingFailures
	summary.Evidence.LogsRetained = len(payload.Logs)
	summary.Evidence.EventsDropped += counts.DroppedSampledSuccessEvents + counts.DroppedNonSampleFailureEvents + counts.DroppedSampleFailureEvents
	summary.Evidence.FailureEventsDropped += counts.DroppedNonSampleFailureEvents + counts.DroppedSampleFailureEvents
	summary.Evidence.LogsDropped += counts.DroppedInfoDebugLogs + counts.DroppedErrorWarnLogs

	return payload, encoded, summary, counts, nil
}

// ComputeConcurrencySavedRunHeader derives the viewer-safe header for a saved multi-VUser debug run.
func ComputeConcurrencySavedRunHeader(session *ScriptDebugSession, summary *ScriptDebugConcurrencySummary, trimmedCounts ScriptDebugConcurrencyTrimmedCounts) ScriptDebugConcurrencySavedHeader {
	var (
		outcome          = sessionOutcomeLabel(session)
		protocolName     string
		vusers           = 1
		stopMode         = "duration"
		durationSeconds  int
		targetIterations int
		iterations       int64
		errorRate        float64
		elapsedMS        int64
		startedAt        time.Time
		completedAt      time.Time
	)
	if session != nil {
		protocolName = session.Protocol
		if session.StartedAt != nil {
			startedAt = *session.StartedAt
		}
		if session.CompletedAt != nil {
			completedAt = *session.CompletedAt
		}
	}
	if summary != nil {
		if strings.TrimSpace(summary.Outcome) != "" {
			outcome = strings.TrimSpace(summary.Outcome)
		}
		if summary.Config.VUsers > 0 {
			vusers = summary.Config.VUsers
		}
		if strings.TrimSpace(summary.Config.Stop.Mode) != "" {
			stopMode = strings.TrimSpace(summary.Config.Stop.Mode)
		}
		durationSeconds = summary.Config.Stop.DurationSeconds
		targetIterations = summary.Config.Stop.IterationsPerVUser
		iterations = summary.Iterations.Completed
		errorRate = summary.Totals.ErrorRate
		if summary.StartedAt != nil && !summary.StartedAt.IsZero() {
			startedAt = *summary.StartedAt
		}
		if summary.CompletedAt != nil && !summary.CompletedAt.IsZero() {
			completedAt = *summary.CompletedAt
		}
		if summary.ElapsedMs > 0 {
			elapsedMS = int64(summary.ElapsedMs)
		}
	}
	startedAt = startedAt.UTC()
	completedAt = completedAt.UTC()
	if elapsedMS <= 0 && !startedAt.IsZero() && !completedAt.IsZero() {
		if delta := completedAt.Sub(startedAt).Milliseconds(); delta > 0 {
			elapsedMS = delta
		}
	}
	header := ScriptDebugConcurrencySavedHeader{
		Outcome:          outcome,
		Protocol:         protocolName,
		VUsers:           vusers,
		StopMode:         stopMode,
		DurationSeconds:  durationSeconds,
		TargetIterations: targetIterations,
		Iterations:       iterations,
		ErrorRate:        errorRate,
		ElapsedMS:        elapsedMS,
		StartedAt:        startedAt,
		CompletedAt:      completedAt,
		EvidenceTrimmed:  trimmedCounts.any(),
	}
	if header.EvidenceTrimmed {
		cp := trimmedCounts
		header.TrimmedCounts = &cp
	}
	return header
}

func writeSnapshotSaveError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, errScriptDebugReplayNotSavable),
		errors.Is(err, errScriptDebugSessionNotTerminalOrFenced),
		errors.Is(err, errScriptDebugDraftNotSavable),
		errors.Is(err, errScriptDebugEvidenceUnavailable):
		writeError(w, http.StatusConflict, err.Error())
	default:
		writeError(w, http.StatusConflict, err.Error())
	}
}

func (s *Server) handleSaveScriptDebugSession(w http.ResponseWriter, r *http.Request) {
	runStore, ok := s.scriptDebugRunStore()
	if !ok {
		writeError(w, http.StatusServiceUnavailable, "saved debug runs store is not available")
		return
	}
	sessionID := r.PathValue("session_id")
	r.Body = http.MaxBytesReader(w, r.Body, maxSaveDebugRunRequestBytes)
	var req ScriptDebugSavedRunSaveRequest
	if !decodeOptionalJSONBody(w, r, &req) {
		return
	}

	req.Name = strings.TrimSpace(req.Name)
	req.Note = strings.TrimSpace(req.Note)
	if len(req.Name) > maxSavedDebugRunNameLen {
		writeError(w, http.StatusBadRequest, "name exceeds 256 characters")
		return
	}
	if len(req.Note) > maxSavedDebugRunNoteLen {
		writeError(w, http.StatusBadRequest, "note exceeds 4096 characters")
		return
	}

	clientCtxJSON, err := validateSavedRunClientContext(req.ClientContext)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	authorizedProjectID, _ := authorizedProjectFromRequest(r)
	snap, found, err := s.scriptDebug.SnapshotForSave(sessionID, authorizedProjectID)
	if !found {
		writeError(w, http.StatusNotFound, "script debug session not found")
		return
	}
	if err != nil {
		writeSnapshotSaveError(w, err)
		return
	}

	stored, storedFound := s.runner.GetScript(snap.Session.ScriptID)
	if (!storedFound || stored == nil || stored.Script == nil) && s.runner != nil {
		s.runner.refreshScriptsForHARead(true)
		stored, storedFound = s.runner.GetScript(snap.Session.ScriptID)
	}
	if !storedFound || stored == nil || stored.Script == nil {
		writeError(w, http.StatusConflict, "save the script to keep runs; export is available")
		return
	}
	if normalizeProjectID(stored.ProjectID) != normalizeProjectID(snap.Session.ProjectID) {
		writeError(w, http.StatusNotFound, "script not found")
		return
	}
	if !requireAuthorizedProjectMatch(w, r, stored.ProjectID) {
		return
	}

	maxEvidenceBytes := resolveScriptDebugSavedRunMaxBytes()
	mode := normalizeReplaySessionMode(snap.Session.Mode)
	contentRevision := strings.TrimSpace(snap.ContentRevision)

	var (
		storageMode     = storage.ScriptDebugRunModeSingle
		outcome         string
		protocolName    string
		vusers          = 1
		stopMode        = "natural"
		iterations      int
		durationMS      int64
		startedAt       time.Time
		completedAt     time.Time
		scriptHash      string
		evidenceTrimmed bool
		headerJSON      []byte
		configObj       map[string]any
		summaryJSON     json.RawMessage
		evidenceJSON    []byte
	)

	if mode == storage.ScriptDebugRunModeConcurrency {
		concPayload, trimmedEvidenceJSON, concSummary, concTrimmedCounts, trimErr := buildAndTrimConcurrencyEvidenceForSave(snap.Session, snap.Redaction, maxEvidenceBytes)
		if trimErr != nil {
			switch {
			case errors.Is(trimErr, errSavedDebugRunEvidenceTooLarge):
				writeError(w, http.StatusRequestEntityTooLarge, trimErr.Error())
			case errors.Is(trimErr, errScriptDebugEvidenceUnavailable):
				writeError(w, http.StatusConflict, trimErr.Error())
			default:
				writeError(w, http.StatusInternalServerError, "failed to encode saved concurrency evidence")
			}
			return
		}
		summaryBytes, marshalErr := json.Marshal(concSummary)
		if marshalErr != nil {
			writeError(w, http.StatusInternalServerError, "failed to encode saved concurrency summary")
			return
		}
		if len(summaryBytes) > storage.MaxSavedDebugRunSummaryBytes {
			writeError(w, http.StatusRequestEntityTooLarge, fmt.Sprintf("saved debug summary exceeds %d byte cap", storage.MaxSavedDebugRunSummaryBytes))
			return
		}
		concHeader := ComputeConcurrencySavedRunHeader(snap.Session, concSummary, concTrimmedCounts)
		headerJSON, err = json.Marshal(concHeader)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to encode saved run header")
			return
		}
		if contentRevision == "" {
			contentRevision = strings.TrimSpace(concSummary.ContentRevision)
		}
		storageMode = storage.ScriptDebugRunModeConcurrency
		outcome = concHeader.Outcome
		protocolName = concHeader.Protocol
		vusers = concHeader.VUsers
		stopMode = concHeader.StopMode
		iterations = int(concHeader.Iterations)
		durationMS = concHeader.ElapsedMS
		startedAt = concHeader.StartedAt
		completedAt = concHeader.CompletedAt
		scriptHash = strings.TrimSpace(concSummary.ContentHash)
		if scriptHash == "" {
			scriptHash = strings.TrimSpace(snap.Session.ContentHash)
		}
		evidenceTrimmed = concHeader.EvidenceTrimmed
		summaryJSON = json.RawMessage(summaryBytes)
		evidenceJSON = trimmedEvidenceJSON
		groupName := snap.Session.Group
		if concPayload.Session != nil && concPayload.Session.Group != "" {
			groupName = concPayload.Session.Group
		}
		configObj = map[string]any{
			"group":                   groupName,
			"protocol":                concHeader.Protocol,
			"iterations":              concHeader.Iterations,
			"vusers":                  concHeader.VUsers,
			"stop_mode":               concHeader.StopMode,
			"concurrency":             concSummary.Config,
			"log_level":               snap.Session.LogLevel,
			"continue_on_error":       snap.Session.ContinueOnError,
			"runtime_override_fields": snap.Session.RuntimeOverrideFields,
			"script_content_revision": contentRevision,
		}
	} else {
		headerObj := ComputeSingleUserSavedRunHeader(snap.Session, snap.Iterations, ScriptDebugTrimmedCounts{})
		var trimmedCounts ScriptDebugTrimmedCounts
		evidenceJSON, trimmedCounts, err = trimSingleUserEvidenceToCap(snap.Session, maxEvidenceBytes)
		if err != nil {
			if errors.Is(err, errSavedDebugRunEvidenceTooLarge) {
				writeError(w, http.StatusRequestEntityTooLarge, err.Error())
			} else {
				writeError(w, http.StatusInternalServerError, "failed to encode saved debug evidence")
			}
			return
		}
		if trimmedCounts.any() {
			headerObj.EvidenceTrimmed = true
			countsCopy := trimmedCounts
			headerObj.TrimmedCounts = &countsCopy
		}
		headerJSON, err = json.Marshal(headerObj)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to encode saved run header")
			return
		}
		outcome = headerObj.Outcome
		protocolName = headerObj.Protocol
		iterations = headerObj.Iterations
		durationMS = headerObj.ElapsedMS
		startedAt = headerObj.StartedAt
		completedAt = headerObj.CompletedAt
		evidenceTrimmed = headerObj.EvidenceTrimmed
		scriptHash = strings.TrimSpace(snap.Session.ContentHash)
		if scriptHash == "" && snap.Session.FinalReport != nil {
			scriptHash = strings.TrimSpace(snap.Session.FinalReport.ScriptHash)
		}
		configObj = map[string]any{
			"group":                   snap.Session.Group,
			"protocol":                headerObj.Protocol,
			"iterations":              headerObj.Iterations,
			"log_level":               snap.Session.LogLevel,
			"continue_on_error":       snap.Session.ContinueOnError,
			"runtime_override_fields": snap.Session.RuntimeOverrideFields,
			"script_content_revision": contentRevision,
		}
	}

	configJSON, err := json.Marshal(configObj)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to encode saved run config")
		return
	}

	now := time.Now().UTC()
	name := req.Name
	if name == "" {
		baseName := strings.TrimSpace(stored.Name)
		if baseName == "" {
			baseName = "Script debug run"
		}
		name = fmt.Sprintf("%s · %s", baseName, now.Format("2006-01-02 15:04"))
		name = truncateUTF8ToMaxBytes(name, maxSavedDebugRunNameLen)
	}

	_, actorSubject, _ := s.resolveAuditActor(r)
	record := storage.ScriptDebugRun{
		ScriptDebugRunMeta: storage.ScriptDebugRunMeta{
			ScriptDebugRunHeader: storage.ScriptDebugRunHeader{
				ID:                    uuid.New().String(),
				ProjectID:             normalizeProjectID(stored.ProjectID),
				ScriptID:              stored.ID,
				SourceSessionID:       snap.Session.ID,
				Name:                  name,
				Note:                  req.Note,
				Mode:                  storageMode,
				Outcome:               outcome,
				Protocol:              protocolName,
				ScriptContentRevision: contentRevision,
				ScriptContentHash:     scriptHash,
				VUsers:                vusers,
				StopMode:              stopMode,
				Iterations:            iterations,
				DurationMS:            durationMS,
				StartedAt:             startedAt,
				CompletedAt:           completedAt,
				Header:                json.RawMessage(headerJSON),
				EvidenceBytes:         int64(len(evidenceJSON)),
				CreatedBy:             actorSubject,
				CreatedAt:             now,
				ExpiresAt:             now.Add(storage.DefaultSavedDebugRunTTL),
			},
			Config:  json.RawMessage(configJSON),
			Summary: summaryJSON,
		},
		Evidence:      json.RawMessage(evidenceJSON),
		ClientContext: clientCtxJSON,
	}

	saved, created, err := runStore.SaveScriptDebugRun(r.Context(), record)
	if err != nil {
		switch {
		case errors.Is(err, storage.ErrScriptDebugRunLimit):
			writeError(w, http.StatusConflict, "this script already has the maximum 20 saved debug runs; delete an older run before saving another")
		case errors.Is(err, storage.ErrScriptDebugRunScriptNotFound):
			writeError(w, http.StatusNotFound, "script not found")
		case errors.Is(err, storage.ErrScriptDebugRunInvalid):
			writeError(w, http.StatusBadRequest, err.Error())
		default:
			writeError(w, http.StatusInternalServerError, "failed to persist saved debug run")
		}
		return
	}

	s.recordAuditEvent(r, "script_debug.run.save", "success", "script_debug_run", saved.ID, saved.ProjectID, map[string]any{
		"script_id":         saved.ScriptID,
		"source_session_id": saved.SourceSessionID,
		"mode":              saved.Mode,
		"evidence_bytes":    saved.EvidenceBytes,
		"trimmed":           evidenceTrimmed,
		"created":           created,
	})
	resp := ScriptDebugSavedRunSaveResponse{
		Run:     saved.ScriptDebugRunMeta,
		Created: created,
	}
	if created {
		writeJSON(w, http.StatusCreated, resp)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) resolveAuthorizedSavedDebugScript(w http.ResponseWriter, r *http.Request) (storage.ScriptDebugRunStore, *StoredScript, bool) {
	runStore, ok := s.scriptDebugRunStore()
	if !ok {
		writeError(w, http.StatusServiceUnavailable, "saved debug runs store is not available")
		return nil, nil, false
	}
	stored, found := s.runner.GetScript(r.PathValue("id"))
	if !found || stored == nil || stored.Script == nil {
		writeError(w, http.StatusNotFound, "script not found")
		return nil, nil, false
	}
	if !requireAuthorizedProjectMatch(w, r, stored.ProjectID) {
		return nil, nil, false
	}
	return runStore, stored, true
}

func (s *Server) handleListScriptDebugRuns(w http.ResponseWriter, r *http.Request) {
	runStore, stored, ok := s.resolveAuthorizedSavedDebugScript(w, r)
	if !ok {
		return
	}
	mode := strings.TrimSpace(r.URL.Query().Get("mode"))
	if mode != "" && mode != storage.ScriptDebugRunModeSingle && mode != storage.ScriptDebugRunModeConcurrency {
		writeError(w, http.StatusBadRequest, "invalid mode filter")
		return
	}
	limit := storage.MaxListedSavedDebugRuns
	if rawLimit := strings.TrimSpace(r.URL.Query().Get("limit")); rawLimit != "" {
		parsed, err := strconv.Atoi(rawLimit)
		if err != nil || parsed < 1 || parsed > storage.MaxListedSavedDebugRuns {
			writeError(w, http.StatusBadRequest, "invalid limit")
			return
		}
		limit = parsed
	}
	runs, err := runStore.ListScriptDebugRuns(r.Context(), normalizeProjectID(stored.ProjectID), stored.ID, mode, limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list saved debug runs")
		return
	}
	writeJSON(w, http.StatusOK, ScriptDebugSavedRunListResponse{
		ScriptID: stored.ID,
		Runs:     runs,
		Count:    len(runs),
		Limit:    limit,
	})
}

func (s *Server) handleGetScriptDebugRun(w http.ResponseWriter, r *http.Request) {
	runStore, stored, ok := s.resolveAuthorizedSavedDebugScript(w, r)
	if !ok {
		return
	}
	meta, err := runStore.GetScriptDebugRunMeta(r.Context(), normalizeProjectID(stored.ProjectID), stored.ID, r.PathValue("run_id"))
	if err != nil {
		if errors.Is(err, storage.ErrScriptDebugRunNotFound) {
			writeError(w, http.StatusNotFound, "saved debug run not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to load saved debug run")
		return
	}
	writeJSON(w, http.StatusOK, ScriptDebugSavedRunDetailResponse{Run: *meta})
}

func (s *Server) handleGetScriptDebugRunEvidence(w http.ResponseWriter, r *http.Request) {
	runStore, stored, ok := s.resolveAuthorizedSavedDebugScript(w, r)
	if !ok {
		return
	}
	run, err := runStore.GetScriptDebugRunFull(r.Context(), normalizeProjectID(stored.ProjectID), stored.ID, r.PathValue("run_id"))
	if err != nil {
		if errors.Is(err, storage.ErrScriptDebugRunNotFound) {
			writeError(w, http.StatusNotFound, "saved debug run not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to load saved debug run evidence")
		return
	}
	if run.Mode == storage.ScriptDebugRunModeSingle {
		s.recordAuditEvent(r, "script_debug.run.evidence_read", "success", "script_debug_run", run.ID, run.ProjectID, map[string]any{
			"script_id": run.ScriptID,
			"mode":      run.Mode,
			"surface":   "evidence",
		})
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, ScriptDebugSavedRunEvidenceResponse{
		RunID:         run.ID,
		ScriptID:      run.ScriptID,
		ProjectID:     run.ProjectID,
		Mode:          run.Mode,
		Header:        run.Header,
		Evidence:      run.Evidence,
		ClientContext: run.ClientContext,
	})
}

func (s *Server) handleExportScriptDebugRun(w http.ResponseWriter, r *http.Request) {
	runStore, stored, ok := s.resolveAuthorizedSavedDebugScript(w, r)
	if !ok {
		return
	}
	format := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("format")))
	if format == "" {
		format = "json"
	}
	if format != "json" && format != "csv" {
		writeError(w, http.StatusBadRequest, "format must be json or csv")
		return
	}
	run, err := runStore.GetScriptDebugRunFull(r.Context(), normalizeProjectID(stored.ProjectID), stored.ID, r.PathValue("run_id"))
	if err != nil {
		if errors.Is(err, storage.ErrScriptDebugRunNotFound) {
			writeError(w, http.StatusNotFound, "saved debug run not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to load saved debug run")
		return
	}
	if run.Mode == storage.ScriptDebugRunModeSingle {
		if format == "csv" {
			writeError(w, http.StatusConflict, errScriptDebugCSVConcurrencyOnly.Error())
			return
		}
		var decoded struct {
			Session json.RawMessage `json:"session"`
		}
		if len(run.Evidence) > 0 {
			if unmarshalErr := json.Unmarshal(run.Evidence, &decoded); unmarshalErr != nil {
				writeError(w, http.StatusInternalServerError, "failed to decode saved debug evidence")
				return
			}
		}
		payload, marshalErr := json.MarshalIndent(map[string]any{
			"schema_version": "apexload.script_debug_saved_export.v1",
			"saved_run":      run.ScriptDebugRunMeta,
			"client_context": run.ClientContext,
			"session":        decoded.Session,
		}, "", "  ")
		if marshalErr != nil {
			writeError(w, http.StatusInternalServerError, "failed to encode saved debug export")
			return
		}
		s.recordAuditEvent(r, "script_debug.run.evidence_read", "success", "script_debug_run", run.ID, run.ProjectID, map[string]any{
			"script_id": run.ScriptID,
			"mode":      run.Mode,
			"surface":   "export",
			"format":    format,
		})
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=\"script-debug-run-%s.json\"", sanitizeHeaderFilename(run.ID)))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(payload)
		return
	}

	var summary ScriptDebugConcurrencySummary
	if len(run.Summary) > 0 {
		if unmarshalErr := json.Unmarshal(run.Summary, &summary); unmarshalErr != nil {
			writeError(w, http.StatusInternalServerError, "failed to decode saved concurrency summary")
			return
		}
	}
	if format == "csv" {
		exportSess := &ScriptDebugSession{
			ID:     run.SourceSessionID,
			Status: run.Outcome,
			Concurrency: &ScriptDebugSessionConcurrency{
				Config:  summary.Config,
				Summary: &summary,
			},
		}
		csvBytes := buildConcurrencySessionExportCSV(exportSess)
		s.recordAuditEvent(r, "script_debug.run.evidence_read", "success", "script_debug_run", run.ID, run.ProjectID, map[string]any{
			"script_id": run.ScriptID,
			"mode":      run.Mode,
			"surface":   "export",
			"format":    format,
		})
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=\"script-debug-run-%s.csv\"", sanitizeHeaderFilename(run.ID)))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(csvBytes)
		return
	}

	var decoded scriptDebugSavedConcurrencyEvidencePayload
	if len(run.Evidence) > 0 {
		if unmarshalErr := json.Unmarshal(run.Evidence, &decoded); unmarshalErr != nil {
			writeError(w, http.StatusInternalServerError, "failed to decode saved concurrency evidence")
			return
		}
	}
	payload, marshalErr := json.MarshalIndent(map[string]any{
		"schema_version": "apexload.script_debug_saved_export.v1",
		"schema":         defaultScriptDebugConcurrencyExportRunSchema,
		"saved_run":      run.ScriptDebugRunMeta,
		"client_context": run.ClientContext,
		"session":        decoded.Session,
		"config":         summary.Config,
		"summary":        summary,
		"events":         decoded.Events,
		"logs":           decoded.Logs,
	}, "", "  ")
	if marshalErr != nil {
		writeError(w, http.StatusInternalServerError, "failed to encode saved concurrency export")
		return
	}
	s.recordAuditEvent(r, "script_debug.run.evidence_read", "success", "script_debug_run", run.ID, run.ProjectID, map[string]any{
		"script_id": run.ScriptID,
		"mode":      run.Mode,
		"surface":   "export",
		"format":    format,
	})
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=\"script-debug-run-%s.json\"", sanitizeHeaderFilename(run.ID)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(payload)
}

func (s *Server) handleDeleteScriptDebugRun(w http.ResponseWriter, r *http.Request) {
	runStore, stored, ok := s.resolveAuthorizedSavedDebugScript(w, r)
	if !ok {
		return
	}
	projectID := normalizeProjectID(stored.ProjectID)
	runID := r.PathValue("run_id")
	if err := runStore.DeleteScriptDebugRun(r.Context(), projectID, stored.ID, runID); err != nil {
		if errors.Is(err, storage.ErrScriptDebugRunNotFound) {
			writeError(w, http.StatusNotFound, "saved debug run not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to delete saved debug run")
		return
	}
	s.recordAuditEvent(r, "script_debug.run.delete", "success", "script_debug_run", runID, projectID, map[string]any{
		"script_id": stored.ID,
	})
	w.WriteHeader(http.StatusNoContent)
}

func sanitizeHeaderFilename(value string) string {
	var b strings.Builder
	for _, r := range value {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		}
	}
	if b.Len() == 0 {
		return "run"
	}
	return b.String()
}
