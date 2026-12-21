package engine

import (
	"context"
	"log/slog"
	"time"

	"github.com/jasonczech/apexload/pkg/protocol"
)

// DeviceArtifactSink keeps a device session's evidence artifact (a screen
// recording segment or a screenshot, protocol.DeviceArtifact) in the run
// archive. The sink copies the artifact's scratch file before it returns;
// the engine removes the scratch file afterwards. An artifact with an
// OmittedReason carries no file: the sink counts the omission. It may be
// called from any goroutine.
type DeviceArtifactSink interface {
	RecordDeviceArtifact(protocol.DeviceArtifact) error
}

// deviceEvidenceShare is the virtual user's device evidence share: its
// parallel branches' devices bind the same one, so a secret sent to any of
// them withholds pixels for all, and they spend one byte budget.
func (vu *VUser) deviceEvidenceShare() *protocol.DeviceEvidenceShare {
	if share := vu.deviceShare.Load(); share != nil {
		return share
	}
	vu.deviceShare.CompareAndSwap(nil, protocol.NewDeviceEvidenceShare())
	return vu.deviceShare.Load()
}

// deviceArtifactSink is where the virtual user's device artifacts go: its
// result sink when that keeps them (a branch uses its parent's).
func (vu *VUser) deviceArtifactSink() DeviceArtifactSink {
	if vu.deviceArtifactTarget != nil {
		return vu.deviceArtifactTarget
	}
	sink, _ := vu.ResultSink.(DeviceArtifactSink)
	return sink
}

// bindDeviceEvidence binds the virtual user's share and, when the run
// keeps device artifacts, the handoff that takes them as they are ready
// (each cut segment, each screenshot). Without such a sink (a replay, a
// shakeout) the protocol records nothing.
func (vu *VUser) bindDeviceEvidence() {
	if vu == nil || vu.Proto == nil {
		return
	}
	binder, ok := vu.Proto.(protocol.DeviceEvidenceBinder)
	if !ok {
		return
	}
	var handoff protocol.DeviceArtifactHandoff
	if sink := vu.deviceArtifactSink(); sink != nil {
		handoff = vu.deviceArtifactHandoff(sink)
	}
	binder.BindDeviceEvidence(vu.deviceEvidenceShare(), handoff)
	if observer, ok := vu.Proto.(protocol.RunHardStopObserver); ok && vu.RunHardStopCtx != nil {
		observer.BindRunHardStop(vu.RunHardStopCtx)
	}
}

// deviceArtifactHandoff gives a protocol's finished device artifacts to
// the sink. The pixels were already judged by the protocol (the pixel
// rule); what the engine scrubs here is the text that rides with them: the
// session record and the step index's action names. While runtime
// credentials cannot be redacted, no artifact leaves: each is counted as
// omitted (handoff_failed), which marks the run's device evidence
// incomplete; omissions the protocol already counted are passed on under
// their own reason. An artifact the sink refused for itself (too large, a
// duplicate) gives its bytes back to the virtual user's budget; a run-wide
// refusal (the run's artifact or byte limit, the archive's room) spends
// the rest of it, so the virtual user stops recording. Every scratch file is removed, and its scratch
// space given back, once the sink returns. It runs on the protocol's
// goroutines, so it reads only the published redaction snapshot and the
// virtual user's fixed identity.
func (vu *VUser) deviceArtifactHandoff(sink DeviceArtifactSink) protocol.DeviceArtifactHandoff {
	group, id, share := vu.Group, vu.ID, vu.deviceEvidenceShare()
	return func(artifacts []protocol.DeviceArtifact) {
		defer func() {
			for i := range artifacts {
				protocol.DiscardDeviceArtifact(&artifacts[i])
			}
		}()
		config := vu.runtimeRedaction.Load()
		if config == nil || config.publicationUnavailable() {
			slog.Warn("device evidence was dropped: runtime credentials cannot be redacted", "vuser", id, "artifacts", len(artifacts))
			for _, artifact := range artifacts {
				reason := artifact.OmittedReason
				if reason == "" {
					reason = protocol.DeviceEvidenceOmittedHandoff
					share.Refund(artifact.Bytes)
				}
				// The omission carries no text: neither the session record
				// nor the index can be scrubbed now.
				omitted := protocol.DeviceArtifact{Kind: artifact.Kind, Recording: artifact.Recording, Group: group, VUserID: id, OmittedReason: reason}
				if err := sink.RecordDeviceArtifact(omitted); err != nil {
					slog.Warn("a dropped device artifact could not be counted", "vuser", id, "err", err)
				}
			}
			return
		}
		for _, artifact := range artifacts {
			artifact.Group, artifact.VUserID = group, id
			artifact.Session = publishableDeviceSessionRecordWith(artifact.Session, config)
			if len(artifact.Index) > 0 {
				index := make([]protocol.DeviceVideoIndexEntry, len(artifact.Index))
				for i, entry := range artifact.Index {
					entry.Action = scrubSensitiveTextWithConfig(entry.Action, config)
					index[i] = entry
				}
				artifact.Index = index
			}
			if err := sink.RecordDeviceArtifact(artifact); err != nil {
				// The sink counted why (or is gone). A run-wide refusal
				// stops the virtual user's recording; otherwise the bytes
				// are free for its next artifact.
				if protocol.DeviceEvidenceRunFull(err) {
					share.Exhaust()
				} else if artifact.OmittedReason == "" {
					share.Refund(artifact.Bytes)
				}
				slog.Warn("device evidence was not retained in the run archive", "vuser", id, "kind", artifact.Kind, "err", err)
			}
		}
	}
}

// deviceEvidenceContext bounds finishing the virtual user's device
// evidence by limit. Only an explicit hard stop or abort of the run
// (RunHardStopCtx) cuts it short at once (a segment being pulled is then
// counted run_stopped); a duration end, a ramp-down or a scale-down that
// sheds the virtual user keeps the bound, so its last segment is pulled.
// The session's teardown that follows always gets a fresh context.
func (vu *VUser) deviceEvidenceContext(limit time.Duration) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	if vu == nil || vu.RunHardStopCtx == nil {
		return ctx, cancel
	}
	if vu.RunHardStopCtx.Err() != nil {
		// Already stopped hard: cut at once, not when AfterFunc runs.
		cancel()
		return ctx, cancel
	}
	stopWatching := context.AfterFunc(vu.RunHardStopCtx, cancel)
	return ctx, func() {
		stopWatching()
		cancel()
	}
}

// finishDeviceArtifacts stops the protocol's recording and pulls its last
// segment while the session is still open; ctx bounds it. The protocol
// hands off what is left at its Teardown, after the session was deleted.
func (vu *VUser) finishDeviceArtifacts(ctx context.Context) {
	if vu == nil {
		return
	}
	provider, ok := vu.Proto.(protocol.DeviceArtifactProvider)
	if !ok {
		return
	}
	defer func() {
		if recovered := recover(); recovered != nil {
			slog.Warn("device evidence could not be finished", "vuser", vu.ID, "panic", recovered)
		}
	}()
	provider.FinishDeviceArtifacts(ctx)
}

// noteStepAttempt tells a protocol that watches attempts which attempt of
// the step it runs next.
func (vu *VUser) noteStepAttempt(attempt int) {
	if observer, ok := vu.Proto.(protocol.StepAttemptObserver); ok {
		observer.BeginStepAttempt(attempt)
	}
}
