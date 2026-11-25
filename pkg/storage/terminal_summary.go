package storage

import (
	"strings"

	"github.com/jasonczech/apexload/pkg/runcontract"
)

// tests.terminal_summary_json holds a finished run's summary (data-model
// remediation WP5.3). The API package builds the blob; storage only decides
// when it is written, and it is written in the same statement that records
// the terminal status, never by a separate update:
//
//   - a write that records a terminal status stores the summary it carries
//     only while the row has none, so the first terminal write wins and a
//     later save of the finished run (a note, a tag, a baseline pin through
//     the full row, a retried completion) cannot replace it;
//   - a provisional summary (one that begins with
//     TerminalSummaryProvisionalPrefix) is the exception: a later terminal
//     write that carries a summary replaces it, except that a full-row save
//     never replaces one that has metrics with one that has none (a replica
//     that could not decode the stored summary must not erase it). Often no
//     later terminal write comes (a run already terminal in memory does not
//     write its completion again), so a provisional summary is usually the
//     one the run keeps;
//   - a terminal write without a summary leaves the column as it is;
//   - a write that leaves the run non-terminal clears it: only a finished run
//     has a summary.

// TerminalSummaryProvisionalPrefix begins a provisional terminal summary: one
// written by a write that cannot know the run's final metrics (an execution
// plan ending a run that may still be publishing), which a later terminal
// write replaces.
const TerminalSummaryProvisionalPrefix = `{"provisional":true`

// terminalSummaryReplaceable is the SQL condition, on the stored column
// expression stored, under which a terminal write's summary is stored.
func terminalSummaryReplaceable(stored string) string {
	return `COALESCE(` + stored + `, '') = '' OR ` + stored + ` LIKE '` + TerminalSummaryProvisionalPrefix + `%'`
}

// terminalSummaryUpsertAssignment is the full-row upsert's assignment for
// terminal_summary_json. terminalSummarySaveValue binds NULL for a
// non-terminal run (clear) and the record's summary, possibly empty, for a
// terminal one (store it unless the row already has a final one).
var terminalSummaryUpsertAssignment = `terminal_summary_json=CASE
    WHEN excluded.terminal_summary_json IS NULL THEN NULL
    WHEN COALESCE(excluded.terminal_summary_json, '') = '' THEN tests.terminal_summary_json
    WHEN COALESCE(tests.terminal_summary_json, '') = '' THEN excluded.terminal_summary_json
    WHEN tests.terminal_summary_json LIKE '` + TerminalSummaryProvisionalPrefix + `%'
      AND (excluded.terminal_summary_json LIKE '` + terminalSummaryMetricsMarker + `' OR tests.terminal_summary_json NOT LIKE '` + terminalSummaryMetricsMarker + `')
      THEN excluded.terminal_summary_json
    ELSE tests.terminal_summary_json
  END`

// terminalSummaryMetricsMarker matches a summary that has a live point. The
// key appears only as the blob's own top-level key: inside a JSON string a
// quote is escaped, so a value cannot contain it.
const terminalSummaryMetricsMarker = `%"live_metrics":%`

// terminalSummarySaveValue is the terminal_summary_json value of a full-row
// write of test, whose Status is already canonical.
func terminalSummarySaveValue(test *TestRecord) any {
	if !runcontract.IsTerminalTestStatus(test.Status) {
		return nil
	}
	return strings.TrimSpace(test.TerminalSummaryJSON)
}

// terminalSummaryStatusAssignment is the SET fragment, with a leading comma,
// and its arguments that a narrow status write appends after its other
// assignments for status and summary.
func terminalSummaryStatusAssignment(status, summary string) (string, []any) {
	if !runcontract.IsTerminalTestStatus(status) {
		return `, terminal_summary_json = NULL`, nil
	}
	summary = strings.TrimSpace(summary)
	if summary == "" {
		return "", nil
	}
	return `, terminal_summary_json = CASE WHEN ` + terminalSummaryReplaceable("terminal_summary_json") + ` THEN ? ELSE terminal_summary_json END`, []any{summary}
}
