package api

import (
	"context"
	"fmt"
	"log/slog"
	"maps"
	"sync"
	"time"

	"github.com/jasonczech/apexload/pkg/monitorprovider"
	"github.com/jasonczech/apexload/pkg/storage"
)

// endedMonitorsInterval is how often runs that are over are looked for whose
// monitors still collect, and endedMonitorsLimit how many are put right at once. One
// that cannot be is tried again after longer and longer, up to endedMonitorsMaxWait.
const (
	endedMonitorsInterval = 10 * time.Second
	endedMonitorsLimit    = 64
	endedMonitorsMaxWait  = 10 * time.Minute
)

// endedMonitorRetry is when a run whose monitors could not be ended is tried again,
// and how long that was after the last time.
type endedMonitorRetry struct {
	at   time.Time
	wait time.Duration
}

// endMonitorsOfEndedRuns has the monitors of runs that ended by a status write
// alone reconcile. Finalizing the run's archive does so too, but that may be much
// later, or never: a run may leave no archive, and its sources would be asked for
// good. Runs that keep failing do not hold up those listed after them.
func (s *Server) endMonitorsOfEndedRuns(now time.Time) {
	store, ok := s.store.(interface {
		ListEndedRunsCollecting(storage.EndedRun, int) ([]storage.EndedRun, error)
		CloseExpiredProviderMonitors(string, string, time.Time) error
	})
	if !ok {
		return
	}
	if s.endedMonitorRetries == nil {
		s.endedMonitorRetries = map[storage.EndedRun]endedMonitorRetry{}
	}
	listed := map[storage.EndedRun]bool{}
	var last storage.EndedRun
	for tried := 0; ; {
		runs, err := store.ListEndedRunsCollecting(last, endedMonitorsLimit)
		if err != nil {
			slog.Warn("could not look for ended runs whose monitors still collect", "error", err)
			return
		}
		for _, run := range runs {
			last, listed[run] = run, true
			retry := s.endedMonitorRetries[run]
			if now.Before(retry.at) {
				continue
			}
			if tried == endedMonitorsLimit {
				// The rest have their turn next time: those tried now are ended, or wait.
				return
			}
			tried++
			if err := store.CloseExpiredProviderMonitors(run.ProjectID, run.RunID, now); err != nil {
				retry.wait = min(max(2*retry.wait, 2*endedMonitorsInterval), endedMonitorsMaxWait)
				retry.at = now.Add(retry.wait)
				s.endedMonitorRetries[run] = retry
				slog.Warn("could not end the monitors of an ended run", "run", run.RunID, "retry_in", retry.wait, "error", err)
			}
		}
		if len(runs) < endedMonitorsLimit {
			// Those no longer listed were ended, or are gone.
			maps.DeleteFunc(s.endedMonitorRetries, func(run storage.EndedRun, _ endedMonitorRetry) bool { return !listed[run] })
			return
		}
	}
}

func (s *Server) startProviderMonitoring() {
	if s == nil || s.runner == nil || s.store == nil || s.providerMonitoringCancel != nil {
		return
	}
	store, ok := s.store.(providerMonitorStore)
	if !ok {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	if !s.launchBackground(func() {
		ticker := time.NewTicker(2 * time.Second)
		defer ticker.Stop()
		retiredEpoch := ""
		var endedChecked time.Time
		var mu sync.Mutex
		busy := map[string]bool{}
		next := map[string]time.Time{}
		slots := make(chan struct{}, 2)
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
			if !s.runner.isExecutionLeader() {
				continue
			}
			if s.isPrimaryExecutionLeader() {
				term, err := s.runner.captureExecutionLeaseTerm()
				if err != nil {
					continue
				}
				epoch := fmt.Sprintf("%s:%d", term.ownerID, term.generation)
				if retiredEpoch != epoch {
					if err := s.runner.retireAppDynamicsMonitoring(); err != nil {
						slog.Warn("retired monitoring reconciliation failed", "error", err)
						continue
					}
					retiredEpoch = epoch
				}
				if time.Since(endedChecked) >= endedMonitorsInterval {
					endedChecked = time.Now()
					s.endMonitorsOfEndedRuns(endedChecked.UTC())
				}
				s.resumePrometheusInspections(ctx)
				s.resumeDynatraceOperations(ctx)
				s.resumeElasticInspections(ctx)
				if cancellations, ok := s.store.(dynatraceCancellationStore); ok {
					abandoned, _ := cancellations.PollDynatraceCancellationJobs(time.Now().UTC(), 2)
					for _, job := range abandoned {
						mu.Lock()
						ready := !busy[job.ID] && !time.Now().Before(next[job.ID])
						if ready {
							select {
							case slots <- struct{}{}:
								busy[job.ID] = true
							default:
								ready = false
							}
						}
						mu.Unlock()
						if !ready {
							continue
						}
						work := job
						if !s.launchBackground(func() {
							defer func() {
								<-slots
								mu.Lock()
								delete(busy, work.ID)
								next[work.ID] = time.Now().Add(30 * time.Second)
								mu.Unlock()
							}()
							s.cancelAbandonedDirectDynatrace(ctx, cancellations, work)
						}) {
							<-slots
							mu.Lock()
							delete(busy, job.ID)
							mu.Unlock()
						}
					}
				}
			}
			var (
				jobs []storage.RunMonitorJob
				err  error
			)
			if s.scaleOutEnabled {
				slotStore, ok := s.store.(interface {
					PollDirectRunMonitorJobsForSlot(time.Time, int) ([]storage.RunMonitorJob, error)
				})
				if !ok {
					continue
				}
				jobs, err = slotStore.PollDirectRunMonitorJobsForSlot(time.Now().UTC(), s.runner.runnerExecutionSlot())
			} else {
				jobs, err = store.PollDirectRunMonitorJobs(time.Now().UTC())
			}
			if err != nil {
				continue
			}
			mu.Lock()
			for id, at := range next {
				if !busy[id] && time.Since(at) > 10*time.Minute {
					delete(next, id)
				}
			}
			mu.Unlock()
			for _, job := range jobs {
				provider, governed := lookupProvider(job.Source.Pack)
				if !governed {
					continue
				}
				if job.State == "reconciling" && !job.ExpiresAt.After(time.Now()) {
					_ = store.CloseExpiredProviderMonitors(job.ProjectID, job.RunID, time.Now().UTC())
					continue
				}
				mu.Lock()
				ready := !busy[job.ID] && !time.Now().Before(next[job.ID])
				if ready {
					select {
					case slots <- struct{}{}:
						busy[job.ID] = true
					default:
						ready = false
					}
				}
				mu.Unlock()
				if !ready {
					continue
				}
				work := job
				if !s.launchBackground(func() {
					defer func() {
						<-slots
						mu.Lock()
						delete(busy, work.ID)
						current, _ := store.GetRunMonitorJob(work.ProjectID, work.ID)
						if current != nil && current.ProviderCursor != "" {
							next[work.ID] = time.Now().Add(5 * time.Second)
						} else if current != nil && (current.QueryOffset > 0 || current.QueryTime != nil) {
							next[work.ID] = time.Now()
						} else if current != nil && current.State == "reconciling" && provider.Scheduling == monitorprovider.SchedulingCursor {
							// A cursor provider reconciles on its next full interval.
							next[work.ID] = time.Now().Add(time.Duration(max(provider.MinIntervalSeconds, work.Source.IntervalSeconds)) * time.Second)
						} else if current != nil && current.State == "reconciling" {
							next[work.ID] = time.Now().Add(15 * time.Second)
						} else {
							next[work.ID] = time.Now().Add(time.Duration(max(provider.MinIntervalSeconds, work.Source.IntervalSeconds)) * time.Second)
						}
						mu.Unlock()
					}()
					provider.CollectDirect(s, ctx, work)
				}) {
					<-slots
					mu.Lock()
					delete(busy, job.ID)
					mu.Unlock()
				}
			}
		}
	}) {
		cancel()
		return
	}
	s.providerMonitoringCancel = cancel
	s.startElasticCleanup(ctx)
}
