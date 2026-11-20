package storage

import (
	"context"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// historyTrimInterval is how many inserts into one run's history table pass
// between trims, so a run keeps at most maxPersistedTestHistoryPoints +
// historyTrimInterval rows (plus rows that tie the cutoff timestamp).
const historyTrimInterval = 60

// maxTrackedHistoryTrimKeys bounds the in-memory counters. A run's keys are
// dropped when it ends; keys of runs that end elsewhere (another replica, a
// deleted run, a late write after the end) are cleared together once the map
// is full. A cleared key costs one extra trim on that run's next insert.
const maxTrackedHistoryTrimKeys = 4096

// historyTrimTables are the tables SaveHistory writes and trims.
var historyTrimTables = [...]string{"test_interval_summaries", "test_history"}

type historyTrimKey struct {
	table  string
	testID string
}

// historyTrimCounters counts inserts per run and table since the last trim.
// The zero value is ready to use. Counts live only in this process: a key this
// process has not seen (first insert, restart, cleared map) is due at once, so
// a restart cannot push a run past the bound.
type historyTrimCounters struct {
	mu     sync.Mutex
	counts map[historyTrimKey]int
}

// recordInsert records one insert into table for testID and reports whether
// the caller must trim now.
func (c *historyTrimCounters) recordInsert(table, testID string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	key := historyTrimKey{table: table, testID: testID}
	count, tracked := c.counts[key]
	if !tracked {
		if c.counts == nil || len(c.counts) >= maxTrackedHistoryTrimKeys {
			c.counts = make(map[historyTrimKey]int)
		}
		c.counts[key] = 0
		return true
	}
	count++
	if count >= historyTrimInterval {
		c.counts[key] = 0
		return true
	}
	c.counts[key] = count
	return false
}

// forgetTable makes the next insert into table for testID due again. It is
// used after a failed trim so the bound does not slip by a whole interval.
func (c *historyTrimCounters) forgetTable(table, testID string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.counts, historyTrimKey{table: table, testID: testID})
}

// forgetRun drops every counter the run holds.
func (c *historyTrimCounters) forgetRun(testID string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, table := range historyTrimTables {
		delete(c.counts, historyTrimKey{table: table, testID: testID})
	}
}

func (c *historyTrimCounters) tracked() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.counts)
}

// trimHistoryAfterInsert applies the pacing in historyTrimCounters to one
// insert SaveHistory has just made.
func (s *SQLiteStore) trimHistoryAfterInsert(table, testID string) error {
	if !s.historyTrims.recordInsert(table, testID) {
		return nil
	}
	if err := s.trimPersistedTestHistory(table, testID, maxPersistedTestHistoryPoints); err != nil {
		s.historyTrims.forgetTable(table, testID)
		return err
	}
	return nil
}

// isTerminalRunStatus matches the terminal set recordUnconfirmedTerminalArchive
// and runcontract.IsTerminalTestStatus use.
func isTerminalRunStatus(status string) bool {
	switch strings.ToUpper(strings.TrimSpace(status)) {
	case "COMPLETE", "FAILED", "ABORTED":
		return true
	default:
		return false
	}
}

// finishPersistedTestHistory starts the end-of-run trim once a status change
// to a terminal status has committed. It runs in the background so the status
// writers, which pkg/api calls under the runner lock, do not wait for it. The
// status change is already durable, so a failed or lost trim (an error, a
// crash, Close) is logged rather than returned: the run then keeps at most
// one interval of extra rows, which the history readers' window hides.
func (s *SQLiteStore) finishPersistedTestHistory(testID, status string) {
	if !isTerminalRunStatus(status) {
		return
	}
	s.historyFinishers.start(func(ctx context.Context) {
		if hook := historyFinishTestHook.Load(); hook != nil {
			(*hook)(ctx, testID)
		}
		for _, table := range historyTrimTables {
			if err := s.trimPersistedTestHistoryContext(ctx, table, testID, maxPersistedTestHistoryPoints); err != nil {
				slog.Warn("failed to trim persisted test history at run end", "test_id", testID, "table", table, "error", err)
			}
		}
		s.historyTrims.forgetRun(testID)
	})
}

// historyFinishTestHook, when set, runs at the start of every end-of-run trim.
// Tests use it to hold a trim in flight; production never sets it.
var historyFinishTestHook atomic.Pointer[func(context.Context, string)]

// defaultHistoryFinishCloseWait bounds how long Close waits for end-of-run
// trims in flight before it cancels them.
const defaultHistoryFinishCloseWait = 5 * time.Second

// historyFinishers tracks the background end-of-run trims of one store. The
// zero value is ready to use. After close no trim starts, and close returns
// only once every started trim has returned, so none touches a closed
// database.
type historyFinishers struct {
	mu      sync.Mutex
	closed  bool
	ctx     context.Context
	cancel  context.CancelFunc
	running sync.WaitGroup
	// closeWait overrides defaultHistoryFinishCloseWait (tests only).
	closeWait time.Duration
}

// start runs fn in a tracked goroutine, unless the store is closing.
func (f *historyFinishers) start(fn func(context.Context)) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed {
		return false
	}
	if f.ctx == nil {
		f.ctx, f.cancel = context.WithCancel(context.Background())
	}
	ctx := f.ctx
	f.running.Add(1)
	go func() {
		defer f.running.Done()
		fn(ctx)
	}()
	return true
}

// wait blocks until every started trim has returned.
func (f *historyFinishers) wait() {
	f.running.Wait()
}

// close stops new trims, waits a bounded time for those in flight, then
// cancels the rest and waits for them to return.
func (f *historyFinishers) close() {
	f.mu.Lock()
	f.closed = true
	cancel := f.cancel
	limit := f.closeWait
	f.mu.Unlock()
	if limit <= 0 {
		limit = defaultHistoryFinishCloseWait
	}
	done := make(chan struct{})
	go func() {
		f.running.Wait()
		close(done)
	}()
	timer := time.NewTimer(limit)
	defer timer.Stop()
	select {
	case <-done:
	case <-timer.C:
		if cancel != nil {
			cancel()
		}
		<-done
	}
	if cancel != nil {
		cancel()
	}
}

// waitForHistoryFinishers blocks until the store's end-of-run trims in flight
// have returned. Tests call it after a terminal status change.
func (s *SQLiteStore) waitForHistoryFinishers() {
	s.historyFinishers.wait()
}
