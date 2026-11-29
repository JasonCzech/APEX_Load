package api

import (
	"log/slog"
	"time"
)

// failoverGapStart is the start of a failover's unobserved gap (HA-02): the
// latest moment at which a controller is known to have observed the run,
// never after adoptedAt. It is read from what the lost term made durable, not
// from this replica's memory: a replica that followed the run keeps the copy
// from its first hydration, which is near the run's start.
//
// The candidates, each a moment some controller was observing the run, and
// the latest one wins:
//
//  1. The run's newest persisted history sample. The leader writes one on
//     every metrics tick, so it is at most one tick before the leader was
//     lost. This is the start in every ordinary failover, a SIGTERM hand-over
//     and a leader lost while it was collecting archives (its last sample is
//     the end of the load).
//  2. The adoption time of the run's previous failover, from the failover
//     history its checkpoint carries: a term that adopted the run and was
//     lost before its first sample. (The checkpoint's armed_at is not used:
//     an evacuation the successor promotes or rolls forward re-stamps it.)
//  3. The live metrics this replica holds in memory, which can only matter
//     when the history could not be read.
//  4. The run's start: a run lost before its first sample was persisted.
//
// The prior term's last lease renewal is not a candidate. The successor's
// acquisition has replaced the lease row by the time it adopts (the store
// keeps no record of earlier terms), and a renewal proves the leader alive,
// not that it observed the run: a leader cut off from its generators keeps
// renewing.
//
// A candidate after adoptedAt (the lost leader's clock ahead of this one) is
// capped at adoptedAt, a zero gap. Only a run with none of these candidates
// at all starts its gap at adoptedAt. So an adopted run always records a
// start, and its gap.
func (tr *TestRunner) failoverGapStart(test *ManagedTest, checkpoint runContinuityCheckpoint, adoptedAt time.Time) time.Time {
	var start time.Time
	consider := func(at time.Time) {
		if !at.IsZero() && at.After(start) {
			start = at
		}
	}
	if tr.historyStore != nil {
		newest := &ManagedTest{ID: test.ID}
		if err := tr.loadStoredTestHistoryLimit(newest, 1); err != nil {
			slog.Warn("failed to read an adopted run's newest history sample; its failover gap starts at an earlier known observation", "test_id", test.ID, "error", err)
		} else if newest.LiveMetrics != nil {
			consider(newest.LiveMetrics.Timestamp)
		}
	}
	for _, failover := range checkpoint.Failovers {
		consider(failover.AdoptedAt)
	}
	tr.mu.RLock()
	for _, failover := range test.continuityFailovers {
		consider(failover.AdoptedAt)
	}
	if test.LiveMetrics != nil {
		consider(test.LiveMetrics.Timestamp)
	}
	if test.StartedAt != nil {
		consider(*test.StartedAt)
	}
	tr.mu.RUnlock()
	if start.IsZero() || start.After(adoptedAt) {
		return adoptedAt
	}
	return start.UTC()
}
