package api

import (
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/protocol/browser"
	"github.com/jasonczech/apexload/pkg/storage"
)

const (
	deadSlotReplaySessionSweepInterval    = 5 * time.Second
	deadReplaySessionTombstoneCacheTTL    = 2 * time.Hour
	deadReplaySessionTombstoneCachePrefix = "replay-session-host-lost:"
	maxPendingSweptTombstones             = 4096
)

type deadSlotReplaySessionSweeper interface {
	SweepDeadSlotReplaySessionLeasesContext(ctx context.Context) (int64, error)
}

type detailedDeadSlotReplaySessionSweeper interface {
	SweepDeadSlotReplaySessionLeasesDetailedContext(ctx context.Context) ([]storage.SweptReplaySessionTombstone, error)
}

func (s *Server) takePendingSweptTombstones(now time.Time, extra []storage.SweptReplaySessionTombstone) []storage.SweptReplaySessionTombstone {
	s.pendingSweptTombstonesMu.Lock()
	defer s.pendingSweptTombstonesMu.Unlock()
	merged := make([]storage.SweptReplaySessionTombstone, 0, len(s.pendingSweptTombstones)+len(extra))
	seen := make(map[string]struct{}, len(extra))
	for _, item := range extra {
		if item.SessionID == "" || !item.ExpiresAt.After(now) {
			continue
		}
		if s.pendingSweptTombstones != nil {
			delete(s.pendingSweptTombstones, item.SessionID)
		}
		if _, dup := seen[item.SessionID]; !dup {
			seen[item.SessionID] = struct{}{}
			merged = append(merged, item)
		}
	}
	for id, item := range s.pendingSweptTombstones {
		delete(s.pendingSweptTombstones, id)
		if !item.ExpiresAt.After(now) {
			continue
		}
		if _, dup := seen[id]; !dup {
			seen[id] = struct{}{}
			merged = append(merged, item)
		}
	}
	return merged
}

func (s *Server) requeuePendingSweptTombstones(now time.Time, failed []storage.SweptReplaySessionTombstone) {
	if len(failed) == 0 {
		return
	}
	s.pendingSweptTombstonesMu.Lock()
	defer s.pendingSweptTombstonesMu.Unlock()
	if s.pendingSweptTombstones == nil {
		s.pendingSweptTombstones = make(map[string]storage.SweptReplaySessionTombstone, len(failed))
	}
	for id, existing := range s.pendingSweptTombstones {
		if !existing.ExpiresAt.After(now) {
			delete(s.pendingSweptTombstones, id)
		}
	}
	for _, item := range failed {
		if item.SessionID == "" || !item.ExpiresAt.After(now) {
			continue
		}
		if len(s.pendingSweptTombstones) >= maxPendingSweptTombstones {
			for evictID := range s.pendingSweptTombstones {
				delete(s.pendingSweptTombstones, evictID)
				break
			}
		}
		s.pendingSweptTombstones[item.SessionID] = item
	}
}

func (s *Server) sweepDeadSlotReplaySessionLeases(ctx context.Context) (int64, error) {
	if s == nil || s.store == nil || !s.scaleOutEnabled || !s.isPrimaryExecutionLeader() {
		return 0, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	sweepCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if detailed, ok := s.store.(detailedDeadSlotReplaySessionSweeper); ok && detailed != nil {
		swept, err := detailed.SweepDeadSlotReplaySessionLeasesDetailedContext(sweepCtx)
		if err != nil {
			return 0, err
		}
		if s.cache != nil {
			now := time.Now().UTC()
			toPublish := s.takePendingSweptTombstones(now, swept)
			var retryLater []storage.SweptReplaySessionTombstone
			for _, item := range toPublish {
				encoded, mErr := json.Marshal(item)
				if mErr != nil {
					continue
				}
				ttl := time.Until(item.ExpiresAt)
				if ttl <= 0 {
					continue
				}
				if ttl > deadReplaySessionTombstoneCacheTTL {
					ttl = deadReplaySessionTombstoneCacheTTL
				}
				if setErr := s.cache.SetCollectorSnapshot(sweepCtx, deadReplaySessionTombstoneCachePrefix+item.SessionID, encoded, ttl); setErr != nil {
					slog.Warn("failed to publish swept replay-session tombstone to shared cache; queuing retry", "session_id", item.SessionID, "slot", item.ExecutionSlot, "err", setErr)
					retryLater = append(retryLater, item)
				}
			}
			s.requeuePendingSweptTombstones(now, retryLater)
		}
		return int64(len(swept)), nil
	}
	sweeper, ok := s.store.(deadSlotReplaySessionSweeper)
	if !ok {
		return 0, nil
	}
	return sweeper.SweepDeadSlotReplaySessionLeasesContext(sweepCtx)
}

func (s *Server) startReplayArtifactCleanup() {
	if s == nil || (s.replayArtifacts == nil && !s.scaleOutEnabled) || s.replayArtifactCleanupCancel != nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	if !s.launchBackground(func() {
		defer close(done)
		artifactTicker := time.NewTicker(time.Minute)
		defer artifactTicker.Stop()
		var sessionSweepC <-chan time.Time
		if s.scaleOutEnabled {
			sessionSweepTicker := time.NewTicker(deadSlotReplaySessionSweepInterval)
			defer sessionSweepTicker.Stop()
			sessionSweepC = sessionSweepTicker.C
		}
		sweepArtifacts := func() {
			if s.replayArtifacts != nil && s.isPrimaryExecutionLeader() {
				if err := s.replayArtifacts.Sweep(ctx); err != nil && ctx.Err() == nil {
					slog.Warn("replay artifact cleanup remains pending")
				}
			}
			envDir := strings.TrimSpace(os.Getenv("APEXLOAD_BROWSER_HAR_DIR"))
			_, _ = browser.ReclaimRuntimeHARWorking(ctx, envDir, 128)
			if s.runner != nil {
				if settingsDir := strings.TrimSpace(s.runner.GetSystemSettings().ArchiveRetention.HARArtifactDir); settingsDir != "" && settingsDir != envDir {
					_, _ = browser.ReclaimRuntimeHARWorking(ctx, settingsDir, 128)
				}
			}
		}
		sweepSessions := func() {
			if _, err := s.sweepDeadSlotReplaySessionLeases(ctx); err != nil && ctx.Err() == nil {
				slog.Warn("dead-slot replay session lease sweep failed", "error", err)
			}
		}
		sweepArtifacts()
		sweepSessions()
		for {
			select {
			case <-ctx.Done():
				return
			case <-artifactTicker.C:
				sweepArtifacts()
			case <-sessionSweepC:
				sweepSessions()
			}
		}
	}) {
		cancel()
		close(done)
		return
	}
	s.replayArtifactCleanupCancel = cancel
	s.replayArtifactCleanupDone = done
}
