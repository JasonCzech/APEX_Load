package api

import (
	"log/slog"

	"github.com/jasonczech/apexload/pkg/storage"
)

// Boot and HA reload hydrate runs and scenarios from set-based store reads
// when the store offers them: a fixed number of statements per
// storedHydrationBatchSize rows instead of several per row. A store without a
// capability, or a set-based read that fails, falls back to the per-row reads,
// which then fail or log exactly as they always have.

// batchedHistoryPersistence is the set-based form of
// limitedHistoryPersistence.GetHistoryLimit(id, 1).
type batchedHistoryPersistence interface {
	ListLatestHistoryByTestIDs(testIDs []string) (map[string][]any, error)
}

// batchedRunArchivePersistence is the set-based form of GetRunArchive.
type batchedRunArchivePersistence interface {
	ListRunArchivesByTestIDs(testIDs []string) (map[string]*storage.RunArchiveRecord, error)
}

// batchedScenarioPartsPersistence is the set-based form of the scripts half of
// GetScenario and of ListScenarioDataPoolBindings. Schedules come from
// scenarioPersistence.ListAllScenarioSchedules.
type batchedScenarioPartsPersistence interface {
	ListScenarioScriptsByScenarioIDs(scenarioIDs []string) (map[string][]storage.ScenarioScript, error)
	ListScenarioDataPoolBindingsByScenarioIDs(scenarioIDs []string) (map[string][]storage.ScenarioDataPoolBinding, error)
}

// storedHydrationBatchSize bounds the rows one prefetch covers.
const storedHydrationBatchSize = 500

// storedRunPrefetch holds one batch's set-based reads: each unfinished run's
// newest history point and each run's archive catalog row. A nil prefetch, or a run it does
// not cover, reads per row.
//
// It never holds a live history window. An active run loads its window (up
// to maxManagedTestHistory points) per row when its turn comes, so a batch
// keeps at most one decoded point per run however many of its runs are
// active, and each point is dropped from the prefetch once it is taken.
type storedRunPrefetch struct {
	// newest is GetHistoryLimit(id, 1) for every covered unfinished run: nil
	// when the run has no history.
	newest map[string][]any
	// archives is the catalog row of every covered run that has one; a covered
	// run without a row has none.
	archives map[string]*storage.RunArchiveRecord
	// archiveCovered lists the runs whose catalog read is in archives.
	archiveCovered map[string]struct{}
}

// prefetchStoredRunHydration reads, for records, each unfinished run's newest
// history point and every run's archive catalog row. A finished run reads no
// history: its live point and sparkline are its stored terminal summary
// (WP5.3). An interrupted run that startup reconciliation fails before it is
// hydrated builds its summary from its newest point; any other unfinished run
// reads its live window per row.
func (tr *TestRunner) prefetchStoredRunHydration(records []*storage.TestRecord) *storedRunPrefetch {
	if tr == nil || len(records) == 0 {
		return nil
	}
	ids := make([]string, 0, len(records))
	var unfinished []string
	for _, record := range records {
		if record != nil {
			ids = append(ids, record.ID)
			if !isTerminalTestStatus(record.Status) {
				unfinished = append(unfinished, record.ID)
			}
		}
	}
	if len(ids) == 0 {
		return nil
	}
	prefetch := &storedRunPrefetch{}
	if batched, ok := tr.historyStore.(batchedHistoryPersistence); ok && len(unfinished) > 0 {
		newest, err := batched.ListLatestHistoryByTestIDs(unfinished)
		if err != nil {
			slog.Warn("set-based history read failed; reading per run", "runs", len(unfinished), "error", err)
		} else {
			prefetch.newest = make(map[string][]any, len(unfinished))
			for _, id := range unfinished {
				prefetch.newest[id] = newest[id]
			}
		}
	}
	if batched, ok := tr.archiveStore.(batchedRunArchivePersistence); ok {
		archives, err := batched.ListRunArchivesByTestIDs(ids)
		if err != nil {
			slog.Warn("set-based archive catalog read failed; reading per run", "runs", len(ids), "error", err)
		} else {
			prefetch.archives = archives
			prefetch.archiveCovered = make(map[string]struct{}, len(ids))
			for _, id := range ids {
				prefetch.archiveCovered[id] = struct{}{}
			}
		}
	}
	return prefetch
}

// takeHistory returns what GetHistoryLimit(testID, limit) returned when the
// batch was read, if the batch covers it. It serves only the newest-point
// read (limit 1). A run is hydrated once per batch, so its point is dropped
// from the prefetch by the first read of either kind.
func (p *storedRunPrefetch) takeHistory(testID string, limit int) ([]any, bool) {
	if p == nil {
		return nil, false
	}
	entries, ok := p.newest[testID]
	if !ok {
		return nil, false
	}
	delete(p.newest, testID)
	if limit != 1 {
		return nil, false
	}
	return entries, true
}

// heldHistoryPoints counts the decoded history points the prefetch holds.
func (p *storedRunPrefetch) heldHistoryPoints() int {
	if p == nil {
		return 0
	}
	held := 0
	for _, entries := range p.newest {
		held += len(entries)
	}
	return held
}

// archiveFor returns the run's catalog row as GetRunArchive found it (nil when
// it has none), if the batch covers the run.
func (p *storedRunPrefetch) archiveFor(testID string) (*storage.RunArchiveRecord, bool) {
	if p == nil {
		return nil, false
	}
	if _, ok := p.archiveCovered[testID]; !ok {
		return nil, false
	}
	return p.archives[testID], true
}

// storedScenarioParts is one batch read of every listed scenario's scripts,
// data-pool bindings and schedules.
type storedScenarioParts struct {
	scripts   map[string][]storage.ScenarioScript
	bindings  map[string][]storage.ScenarioDataPoolBinding
	schedules map[string][]*storage.ScenarioSchedule
}

// readStoredScenarioParts reads the parts of scenarios set-based, in the
// order the per-row reload reads them (scripts, bindings, schedules). It
// reports false when the store cannot, or a read fails; the caller then reads
// per row.
func (tr *TestRunner) readStoredScenarioParts(scenarios []*storage.Scenario) (*storedScenarioParts, bool) {
	if tr == nil || tr.scenarioStore == nil {
		return nil, false
	}
	batched, ok := tr.scenarioStore.(batchedScenarioPartsPersistence)
	if !ok {
		return nil, false
	}
	ids := make([]string, 0, len(scenarios))
	for _, scenario := range scenarios {
		if scenario != nil {
			ids = append(ids, scenario.ID)
		}
	}
	parts := &storedScenarioParts{schedules: map[string][]*storage.ScenarioSchedule{}}
	if len(ids) == 0 {
		return parts, true
	}
	var err error
	if parts.scripts, err = batched.ListScenarioScriptsByScenarioIDs(ids); err != nil {
		slog.Warn("set-based scenario script read failed; reading per scenario", "scenarios", len(ids), "error", err)
		return nil, false
	}
	if parts.bindings, err = batched.ListScenarioDataPoolBindingsByScenarioIDs(ids); err != nil {
		slog.Warn("set-based scenario data pool read failed; reading per scenario", "scenarios", len(ids), "error", err)
		return nil, false
	}
	schedules, err := tr.scenarioStore.ListAllScenarioSchedules()
	if err != nil {
		slog.Warn("scenario schedule read failed; reading per scenario", "scenarios", len(ids), "error", err)
		return nil, false
	}
	for _, schedule := range schedules {
		if schedule != nil {
			parts.schedules[schedule.ScenarioID] = append(parts.schedules[schedule.ScenarioID], schedule)
		}
	}
	return parts, true
}

// cloneStoredScenarioSchedules copies schedules into the non-nil slice the
// per-row scenario build produces.
func cloneStoredScenarioSchedules(schedules []*storage.ScenarioSchedule) []*storage.ScenarioSchedule {
	out := make([]*storage.ScenarioSchedule, 0, len(schedules))
	for _, schedule := range schedules {
		out = append(out, cloneScenarioSchedule(schedule))
	}
	return out
}
