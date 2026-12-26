package storage

import (
	"encoding/json"
	"fmt"
)

// Promoted run_monitor_jobs fields (data-model remediation WP5.6). The
// Dynatrace cancellation poll and the Elastic cleanup backpressure filter
// read pack, has_provider_cursor and retired_continuations_pending instead of
// matching text in payload. Every write of payload goes through
// runMonitorJobPayloadValues, which derives the three columns from the
// payload it writes, so they cannot drift from it
// (TestRunMonitorJobPayloadWritersUseTheHelper fails on a writer that sets
// payload any other way).

// runMonitorJobPayloadSet is the SET list of a payload write, in the order
// of runMonitorJobPayloadValues.
const runMonitorJobPayloadSet = `payload=?,pack=?,has_provider_cursor=?,retired_continuations_pending=?`

// runMonitorJobPayloadColumns are the INSERT columns of a payload write, in
// the order of runMonitorJobPayloadValues.
const runMonitorJobPayloadColumns = `payload, pack, has_provider_cursor, retired_continuations_pending`

// runMonitorJobDerivedColumns are the columns derived from a payload.
type runMonitorJobDerivedColumns struct {
	pack                        string
	hasProviderCursor           bool
	retiredContinuationsPending bool
}

// deriveRunMonitorJobColumns reads the promoted fields from a stored payload
// as RunMonitorJob's JSON spells them: source.pack, provider_cursor and
// abandoned_cursor (private, omitted when empty) and retired_continuations (private, omitted when
// empty).
func deriveRunMonitorJobColumns(payload string) (runMonitorJobDerivedColumns, error) {
	var head struct {
		Source struct {
			Pack string `json:"pack"`
		} `json:"source"`
		ProviderCursor       string            `json:"provider_cursor"`
		AbandonedCursor      string            `json:"abandoned_cursor"`
		RetiredContinuations []json.RawMessage `json:"retired_continuations"`
	}
	if err := json.Unmarshal([]byte(payload), &head); err != nil {
		return runMonitorJobDerivedColumns{}, fmt.Errorf("decode run monitor job payload for its promoted fields: %w", err)
	}
	return runMonitorJobDerivedColumns{
		pack:                        head.Source.Pack,
		hasProviderCursor:           head.ProviderCursor != "" || head.AbandonedCursor != "",
		retiredContinuationsPending: len(head.RetiredContinuations) > 0,
	}, nil
}

// runMonitorJobPayloadValues are the values of runMonitorJobPayloadSet (or
// runMonitorJobPayloadColumns) for a payload: the payload, then the columns
// derived from it.
func runMonitorJobPayloadValues(payload string) ([]any, error) {
	derived, err := deriveRunMonitorJobColumns(payload)
	if err != nil {
		return nil, err
	}
	return []any{payload, derived.pack, derived.hasProviderCursor, derived.retiredContinuationsPending}, nil
}
