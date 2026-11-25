package api

import (
	"log/slog"
	"time"
)

// The run change log (data-model remediation WP5.4) gets a row for every run
// write followers must see, on every install, so the leader prunes it on a
// fixed cadence. A follower whose cursor falls behind the pruned horizon
// reloads in full.
const (
	runChangeLogRetention     = 24 * time.Hour
	runChangeLogPruneBatch    = 5000
	runChangeLogPruneInterval = 10 * time.Minute
)

// runChangeLogPruner is the optional store capability behind the prune.
type runChangeLogPruner interface {
	PruneRunChangeLog(cutoff time.Time, batch int) (int64, error)
}

// pruneRunChangeLog deletes log rows older than runChangeLogRetention, in
// batches of runChangeLogPruneBatch.
func (s *Server) pruneRunChangeLog(now time.Time) {
	if s == nil || s.store == nil {
		return
	}
	pruner, ok := s.store.(runChangeLogPruner)
	if !ok {
		return
	}
	pruned, err := pruner.PruneRunChangeLog(now.UTC().Add(-runChangeLogRetention), runChangeLogPruneBatch)
	if err != nil {
		slog.Warn("run change log prune failed", "pruned", pruned, "error", err)
		return
	}
	if pruned > 0 {
		slog.Debug("run change log pruned", "pruned", pruned)
	}
}

// startRunChangeLogPruneCadence launches the leader-gated prune loop.
func (s *Server) startRunChangeLogPruneCadence() {
	if s == nil || s.store == nil || s.runChangeLogPruneCancel != nil {
		return
	}
	if _, ok := s.store.(runChangeLogPruner); !ok {
		return
	}
	s.runChangeLogPruneCancel = s.startLeaderPeriodicTask(runChangeLogPruneInterval, s.pruneRunChangeLog)
}
