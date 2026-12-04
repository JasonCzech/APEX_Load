package api

import (
	"context"
	"log/slog"
	"os"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/protocol/browser"
)

const deadSlotReplaySessionSweepInterval = 5 * time.Second

type deadSlotReplaySessionSweeper interface {
	SweepDeadSlotReplaySessionLeasesContext(ctx context.Context) (int64, error)
}

func (s *Server) sweepDeadSlotReplaySessionLeases(ctx context.Context) (int64, error) {
	if s == nil || s.store == nil || !s.scaleOutEnabled || !s.isPrimaryExecutionLeader() {
		return 0, nil
	}
	sweeper, ok := s.store.(deadSlotReplaySessionSweeper)
	if !ok {
		return 0, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	sweepCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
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
