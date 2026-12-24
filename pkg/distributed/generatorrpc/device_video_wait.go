package generatorrpc

import (
	"context"
	"strings"
	"sync"
	"time"

	pb "github.com/jasonczech/apexload/api/proto"
	"github.com/jasonczech/apexload/pkg/engine"
)

// deviceVideoWaits keeps the engines of a run whose device cloud
// recordings were not all fetched when their group ended. The run's archive
// waits for them in its finalizing phase: every execution has drained and
// the run's end is taken, so the wait is not load and counts in no rate.
type deviceVideoWaits struct {
	mu      sync.Mutex
	closed  bool
	grace   time.Duration // deviceVideoStopWait when zero
	engines map[terminalBatchKey][]*engine.MultiGroupEngine
	cancels map[terminalBatchKey]context.CancelFunc
	// stopped holds the stops that came before the wait began: true for a
	// graceful one.
	stopped map[terminalBatchKey]bool
}

// deviceVideoStopWait is what a stopped or failed run leaves the wait.
const deviceVideoStopWait = 5 * time.Second

func (w *deviceVideoWaits) stopGrace() time.Duration {
	if w.grace > 0 {
		return w.grace
	}
	return deviceVideoStopWait
}

// add keeps an ended group's engine. The caller holds the service's lock,
// which an adoption changes the execution's generation under.
func (w *deviceVideoWaits) add(testID string, exec *groupExecution) {
	if exec == nil || exec.engine == nil || !exec.engine.DeviceVideosPending() {
		return
	}
	key := terminalBatchKey{testID: testID, generation: exec.executionGeneration}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.engines == nil {
		w.engines = make(map[terminalBatchKey][]*engine.MultiGroupEngine)
	}
	w.engines[key] = append(w.engines[key], exec.engine)
}

// adopt moves what a run's earlier term left to the adopting one.
func (w *deviceVideoWaits) adopt(testID string, prior, generation uint64) {
	from, to := terminalBatchKey{testID: testID, generation: prior}, terminalBatchKey{testID: testID, generation: generation}
	if from == to {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if engines := w.engines[from]; len(engines) > 0 {
		w.engines[to] = append(w.engines[to], engines...)
		delete(w.engines, from)
	}
	if graceful, stopped := w.stopped[from]; stopped {
		w.stopped[to] = graceful
		delete(w.stopped, from)
	}
}

// begin takes a run's engines, with a context that stop and close end.
func (w *deviceVideoWaits) begin(key terminalBatchKey, limit time.Duration) (context.Context, context.CancelFunc, []*engine.MultiGroupEngine) {
	var ctx context.Context
	var cancel context.CancelFunc
	if limit > 0 {
		ctx, cancel = context.WithTimeout(context.Background(), limit)
	} else {
		ctx, cancel = context.WithCancel(context.Background())
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if graceful, stopped := w.stopped[key]; stopped && !graceful {
		cancel()
	} else if stopped {
		time.AfterFunc(w.stopGrace(), cancel)
	}
	engines := w.engines[key]
	delete(w.engines, key)
	if len(engines) > 0 {
		if w.cancels == nil {
			w.cancels = make(map[terminalBatchKey]context.CancelFunc)
		}
		w.cancels[key] = cancel
	}
	if w.closed {
		cancel()
	}
	return ctx, cancel, engines
}

// stop ends a run's wait: at once, or for a graceful stop after a moment.
func (w *deviceVideoWaits) stop(testID string, generation uint64, graceful bool) {
	key := terminalBatchKey{testID: testID, generation: generation}
	w.mu.Lock()
	cancel := w.cancels[key]
	if cancel == nil {
		if w.stopped == nil {
			w.stopped = make(map[terminalBatchKey]bool)
		}
		earlier, again := w.stopped[key]
		w.stopped[key] = graceful && (!again || earlier)
	}
	w.mu.Unlock()
	switch {
	case cancel == nil:
	case graceful:
		time.AfterFunc(w.stopGrace(), cancel)
	default:
		cancel()
	}
}

func (w *deviceVideoWaits) forget(testID string, generation uint64) {
	key := terminalBatchKey{testID: testID, generation: generation}
	w.mu.Lock()
	defer w.mu.Unlock()
	delete(w.engines, key)
	delete(w.cancels, key)
	delete(w.stopped, key)
}

// close ends every wait, and those that would begin: the generator shuts
// down.
func (w *deviceVideoWaits) close() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.closed = true
	for _, cancel := range w.cancels {
		cancel()
	}
}

// collectDeviceVideos waits for the run's device cloud recordings, before
// its archive is finalized. A run that was stopped or failed waits only
// deviceVideoStopWait in all.
func (s *Service) collectDeviceVideos(testID string, assignment assignedTest, finalState string) {
	var limit time.Duration
	if assignment.terminalCause == pb.RunTerminalCause_RUN_TERMINAL_CAUSE_CONTROLLER_STOP || !strings.EqualFold(finalState, "COMPLETE") {
		limit = deviceVideoStopWait
	}
	ctx, cancel, engines := s.deviceVideoWaits.begin(terminalBatchKey{testID: testID, generation: assignment.executionGeneration}, limit)
	defer cancel()
	for _, collecting := range engines {
		collecting.CollectDeviceVideos(ctx)
	}
}
