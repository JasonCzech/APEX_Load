package api

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

func buildConcurrencySessionExportJSON(session *ScriptDebugSession) ([]byte, string) {
	if session == nil {
		return []byte("{}"), "application/json"
	}
	var config *ScriptDebugConcurrencyOptions
	var summary *ScriptDebugConcurrencySummary
	if session.Concurrency != nil {
		cfgCopy := session.Concurrency.Config
		config = &cfgCopy
		summary = session.Concurrency.Summary
	}
	reportCopy := cloneBrowserReplayReport(session.FinalReport)
	if reportCopy != nil {
		reportCopy.Events = nil
	} else if session.FinalReport != nil {
		reportCopy = session.FinalReport
	}
	sessionMeta := &ScriptDebugSession{
		SessionIncarnation:         session.SessionIncarnation,
		StateRevision:              session.StateRevision,
		RuntimeState:               session.RuntimeState,
		RuntimeEvidenceUnavailable: session.RuntimeEvidenceUnavailable,
		HAR:                        session.HAR,
		ID:                         session.ID,
		Mode:                       session.Mode,
		ScriptID:                   session.ScriptID,
		ProjectID:                  session.ProjectID,
		Status:                     session.Status,
		Group:                      session.Group,
		Protocol:                   session.Protocol,
		LogLevel:                   session.LogLevel,
		RuntimeOverrideFields:      session.RuntimeOverrideFields,
		RuntimeProfile:             session.RuntimeProfile,
		Preflight:                  session.Preflight,
		StartedAt:                  session.StartedAt,
		CompletedAt:                session.CompletedAt,
		CurrentEventIndex:          session.CurrentEventIndex,
		CurrentAction:              session.CurrentAction,
		CurrentEvent:               session.CurrentEvent,
		Breakpoints:                session.Breakpoints,
		BreakOnFailure:             session.BreakOnFailure,
		RunID:                      session.RunID,
		ContinueOnError:            session.ContinueOnError,
		DroppedEventCount:          session.DroppedEventCount,
		FinalReport:                reportCopy,
		Error:                      session.Error,
		ConditionEvidence:          session.ConditionEvidence,
	}
	payload := map[string]any{
		"schema":  defaultScriptDebugConcurrencyExportRunSchema,
		"session": sessionMeta,
		"config":  config,
		"summary": summary,
		"events":  session.Events,
		"logs":    session.Logs,
	}
	data, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return []byte("{}"), "application/json"
	}
	return data, "application/json"
}

// buildConcurrencySessionExportCSV formats the concurrency summary into UTF-8 CSV
// with formula-injection-safe cells across Overview, Transactions, Requests,
// VUsers, Error Groups, and Timeline sections.
func buildConcurrencySessionExportCSV(session *ScriptDebugSession) []byte {
	var buf bytes.Buffer
	w := csv.NewWriter(&buf)

	writeRow := func(cols ...string) {
		safe := make([]string, len(cols))
		for i, c := range cols {
			safe[i] = spreadsheetSafeCSVCell(c)
		}
		_ = w.Write(safe)
	}

	var summary *ScriptDebugConcurrencySummary
	if session != nil && session.Concurrency != nil {
		summary = session.Concurrency.Summary
	}
	if summary == nil {
		writeRow("Section", "Key", "Value")
		if session != nil {
			writeRow("Overview", "session_id", session.ID)
			writeRow("Overview", "status", session.Status)
		}
		w.Flush()
		return buf.Bytes()
	}

	// 1. Overview
	writeRow("Section", "Key", "Value")
	writeRow("Overview", "schema", summary.Schema)
	writeRow("Overview", "outcome", summary.Outcome)
	writeRow("Overview", "outcome_reasons", strings.Join(summary.OutcomeReasons, "; "))
	writeRow("Overview", "script_id", summary.ScriptID)
	writeRow("Overview", "script_name", summary.ScriptName)
	writeRow("Overview", "elapsed_ms", fmt.Sprintf("%.2f", summary.ElapsedMs))
	writeRow("Overview", "vusers_planned", strconv.Itoa(summary.VUsers.Planned))
	writeRow("Overview", "vusers_started", strconv.Itoa(summary.VUsers.Started))
	writeRow("Overview", "vusers_peak_active", strconv.Itoa(summary.VUsers.PeakActive))
	writeRow("Overview", "vusers_init_failures", strconv.Itoa(summary.VUsers.InitFailures))
	writeRow("Overview", "iterations_completed", strconv.FormatInt(summary.Iterations.Completed, 10))
	writeRow("Overview", "iterations_passed", strconv.FormatInt(summary.Iterations.Passed, 10))
	writeRow("Overview", "iterations_failed", strconv.FormatInt(summary.Iterations.Failed, 10))
	writeRow("Overview", "iterations_interrupted", strconv.FormatInt(summary.Iterations.Interrupted, 10))
	writeRow("Overview", "requests_total", strconv.FormatInt(summary.Totals.Requests, 10))
	writeRow("Overview", "request_failures", strconv.FormatInt(summary.Totals.RequestFailures, 10))
	writeRow("Overview", "transactions_total", strconv.FormatInt(summary.Totals.Transactions, 10))
	writeRow("Overview", "transaction_failures", strconv.FormatInt(summary.Totals.TransactionFailures, 10))
	writeRow("Overview", "error_rate_pct", fmt.Sprintf("%.2f", summary.Totals.ErrorRate*100))
	writeRow("Overview", "throughput_rps", fmt.Sprintf("%.3f", summary.Totals.ThroughputRPS))
	writeRow("Overview", "steady_state_rps", fmt.Sprintf("%.3f", summary.Totals.SteadyStateRPS))
	writeRow("Overview", "reconciliation_status", summary.Reconciliation.Status)
	writeRow()

	writeMetricSection := func(sectionName string, rows []ScriptDebugConcurrencyMetricRow) {
		writeRow(sectionName, "Phase", "Name", "Count", "Failures", "Interrupted", "MinMs", "AvgMs", "P50Ms", "P90Ms", "P95Ms", "P99Ms", "MaxMs", "Bytes", "PercentileQuality")
		for _, r := range rows {
			writeRow(
				sectionName,
				r.Phase,
				r.Name,
				strconv.FormatInt(r.Count, 10),
				strconv.FormatInt(r.Failures, 10),
				strconv.FormatInt(r.Interrupted, 10),
				fmt.Sprintf("%.2f", r.MinMs),
				fmt.Sprintf("%.2f", r.AvgMs),
				fmt.Sprintf("%.2f", r.P50Ms),
				fmt.Sprintf("%.2f", r.P90Ms),
				fmt.Sprintf("%.2f", r.P95Ms),
				fmt.Sprintf("%.2f", r.P99Ms),
				fmt.Sprintf("%.2f", r.MaxMs),
				strconv.FormatInt(r.Bytes, 10),
				r.PercentileQuality,
			)
		}
		writeRow()
	}

	writeMetricSection("Transactions", summary.Transactions)
	writeMetricSection("Requests", summary.Requests)

	writeRow("VUsers", "VUserID", "Sampled", "InitFailed", "IterationsCompleted", "IterationsFailed", "Requests", "Failures", "AvgIterationMs", "FirstError")
	for _, vu := range summary.VUserRows {
		firstErr := ""
		if vu.FirstError != nil {
			firstErr = fmt.Sprintf("[%s] %s", vu.FirstError.Action, vu.FirstError.Message)
		}
		writeRow(
			"VUsers",
			strconv.Itoa(vu.VUserID),
			strconv.FormatBool(vu.Sampled),
			strconv.FormatBool(vu.InitFailed),
			strconv.FormatInt(vu.IterationsCompleted, 10),
			strconv.FormatInt(vu.IterationsFailed, 10),
			strconv.FormatInt(vu.Requests, 10),
			strconv.FormatInt(vu.Failures, 10),
			fmt.Sprintf("%.2f", vu.AvgIterationMs),
			firstErr,
		)
	}
	writeRow()

	writeRow("ErrorGroups", "Class", "Phase", "Action", "StatusCode", "Message", "Count", "VUsersAffected", "FirstSeenOffsetMs", "LastSeenOffsetMs", "SampleEventIDs")
	for _, eg := range summary.ErrorGroups {
		vuIDs := make([]string, len(eg.VUserIDsAffectedSlice()))
		for i, id := range eg.VUserIDsAffectedSlice() {
			vuIDs[i] = strconv.Itoa(id)
		}
		writeRow(
			"ErrorGroups",
			eg.Class,
			eg.Phase,
			eg.Action,
			strconv.Itoa(eg.StatusCode),
			eg.Message,
			strconv.FormatInt(eg.Count, 10),
			strings.Join(vuIDs, ","),
			fmt.Sprintf("%.2f", eg.FirstSeenOffsetMs),
			fmt.Sprintf("%.2f", eg.LastSeenOffsetMs),
			strings.Join(eg.SampleEventIDs, ","),
		)
	}
	writeRow()

	writeRow("Timeline", "SecondOffset", "Timestamp", "ActiveVUsers", "Requests", "Failures", "Transactions", "RequestP95Ms", "PercentileQuality")
	for _, pt := range summary.Timeline {
		writeRow(
			"Timeline",
			strconv.Itoa(pt.SecondOffset),
			pt.Timestamp.UTC().Format("2006-01-02T15:04:05Z"),
			strconv.Itoa(pt.ActiveVUsers),
			strconv.FormatInt(pt.Requests, 10),
			strconv.FormatInt(pt.Failures, 10),
			strconv.FormatInt(pt.Transactions, 10),
			fmt.Sprintf("%.2f", pt.RequestP95Ms),
			pt.PercentileQuality,
		)
	}

	w.Flush()
	return buf.Bytes()
}

func (g ScriptDebugConcurrencyErrorGroup) VUserIDsAffectedSlice() []int {
	return g.VUsersAffected
}
