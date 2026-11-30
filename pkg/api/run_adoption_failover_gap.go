package api

import (
	"context"
	"encoding/json"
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
//     lost before its first sample.
//  3. The live metrics this replica holds in memory, which can only matter
//     when the history could not be read.
//  4. When the history could not be read: checkpoint.ArmedAt, which the
//     caller sets to the lost term's own arm (lostTermArmedAt), the last
//     moment that term is known to have observed the run. It is never later
//     than the last sample that term persisted, so it is a candidate only
//     when the history could not be read; an unreadable history otherwise
//     brings the HA-02 overstatement back. Never an armed_at a successor
//     stamped (an evacuation it promoted, rolled forward or restarted): that
//     is this pass or an earlier successor's planning, seconds before the
//     adoption, and would understate the gap.
//  5. The run's start: a run lost before its first sample was persisted.
//
// The history is read under ctx, the adoption pass's context, bounded to
// failoverGapHistoryReadBudget (or a quarter of what is left of the pass): a
// slow store cannot hold the pass. A read that fails or runs out of time is
// logged with the start it fell back to, which is then an estimate.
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
func (tr *TestRunner) failoverGapStart(ctx context.Context, test *ManagedTest, checkpoint runContinuityCheckpoint, adoptedAt time.Time) time.Time {
	var start time.Time
	consider := func(at time.Time) {
		if !at.IsZero() && at.After(start) {
			start = at
		}
	}
	historyErr := error(nil)
	if tr.historyStore != nil {
		var newest time.Time
		newest, historyErr = tr.newestDurableRunSample(ctx, test.ID)
		consider(newest)
		if historyErr != nil {
			consider(checkpoint.ArmedAt)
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
		start = adoptedAt
	}
	if historyErr != nil {
		slog.Warn("failed to read an adopted run's newest history sample; its failover gap is an estimate from an earlier known observation",
			"test_id", test.ID, "gap_start", start.UTC(), "gap_seconds", adoptedAt.Sub(start).Seconds(), "error", historyErr)
	}
	return start.UTC()
}

// adoptedRunFailoverGapStart is failoverGapStart for an adoption candidate:
// the armed_at it considers is the lost term's own (lostTermArmedAt), not the
// one on the checkpoint the candidate adopts.
func (tr *TestRunner) adoptedRunFailoverGapStart(ctx context.Context, candidate *runAdoptionCandidate, adoptedAt time.Time) time.Time {
	checkpoint := candidate.checkpoint
	checkpoint.ArmedAt = lostTermArmedAt(candidate.continuityRecord)
	return tr.failoverGapStart(ctx, candidate.test, checkpoint, adoptedAt)
}

// lostTermArmedAt is the armed_at that the arm of the term the run was lost
// with wrote, read from the continuity record a candidate was prepared from
// (before a committed evacuation's journal was promoted): an ordinary
// checkpoint's own armed_at, and an evacuation journal's prior checkpoint's,
// which the term that began the evacuation armed. A journal's roll-forward or
// restart checkpoint is a successor's planned adoption, and an older release
// stamped its armed_at with that successor's planning time, so it is never
// read; nor is the checkpoint this pass builds from the journal. Zero when the
// record holds neither.
//
// One case cannot be told apart: an ordinary checkpoint that an older
// release's successor promoted from a journal carries that successor's
// planning time (the older promotion re-stamped armed_at). If that successor
// was lost before it adopted and the history read then fails, the gap starts
// at its planning time and is understated. Only a rolling upgrade from such a
// release meets it, and only with a failed history read.
func lostTermArmedAt(record string) time.Time {
	if checkpoint, present, err := decodeRunContinuityCheckpoint(record); err == nil {
		if !present {
			return time.Time{}
		}
		return checkpoint.ArmedAt
	}
	var guard runEvacuationCheckpoint
	if json.Unmarshal([]byte(record), &guard) != nil || guard.Prior.Version != runContinuityCheckpointVersion {
		return time.Time{}
	}
	return guard.Prior.ArmedAt
}

// failoverGapHistoryReadBudget bounds failoverGapStart's history read inside
// the adoption pass.
const failoverGapHistoryReadBudget = 2 * time.Second

// newestHistoryTimestampStore reads a run's newest history sample time
// under a context (storage.SQLiteStore).
type newestHistoryTimestampStore interface {
	NewestTestHistoryTimestamp(ctx context.Context, testID string) (time.Time, bool, error)
}

// newestDurableRunSample is the time of the run's newest persisted history
// sample (zero when it has none), read under ctx bounded to
// failoverGapHistoryReadBudget or a quarter of ctx's remaining time.
func (tr *TestRunner) newestDurableRunSample(ctx context.Context, testID string) (time.Time, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	budget := failoverGapHistoryReadBudget
	if deadline, ok := ctx.Deadline(); ok {
		budget = min(budget, time.Until(deadline)/4)
	}
	if budget <= 0 {
		return time.Time{}, context.DeadlineExceeded
	}
	readCtx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	if reader, ok := tr.historyStore.(newestHistoryTimestampStore); ok {
		at, found, err := reader.NewestTestHistoryTimestamp(readCtx, testID)
		if err != nil || !found {
			return time.Time{}, err
		}
		return at, nil
	}
	newest := &ManagedTest{ID: testID}
	if err := tr.loadStoredTestHistoryLimitContext(readCtx, newest, 1); err != nil {
		return time.Time{}, err
	}
	if err := readCtx.Err(); err != nil {
		return time.Time{}, err
	}
	if newest.LiveMetrics == nil {
		return time.Time{}, nil
	}
	return newest.LiveMetrics.Timestamp, nil
}
