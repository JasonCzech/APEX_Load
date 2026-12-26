package protocol

import (
	"context"
	"os"
	"sync"
	"sync/atomic"
)

// DeviceEvidenceShare is a virtual user's device evidence state that every
// device session it drives shares: the parent's and each parallel branch's.
// A secret-store value sent to any of its devices withholds pixels for all
// of them from that moment, and the byte budget (the run limit, D-K3) is
// the virtual user's whole, across session renewals. Safe for concurrent
// use.
type DeviceEvidenceShare struct {
	mu          sync.Mutex
	withheld    string
	keptDespite string
	bytes       int64
	// exhausted is sticky: once the budget was spent (Exhaust), no refund
	// gives any of it back.
	exhausted bool
	// videoStopped is sticky: the virtual user records no more video
	// (StopVideo); screenshots go on within the budget.
	videoStopped bool
}

// NewDeviceEvidenceShare returns an empty share.
func NewDeviceEvidenceShare() *DeviceEvidenceShare { return &DeviceEvidenceShare{} }

// Withheld is why pixels are no longer kept ("" while they are).
func (s *DeviceEvidenceShare) Withheld() string {
	if s == nil {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.withheld
}

// Withhold stops keeping pixels for reason; the first reason stays.
func (s *DeviceEvidenceShare) Withhold(reason string) {
	if s == nil || reason == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.withheld == "" {
		s.withheld = reason
	}
}

// KeptDespite is why a secret reached a device whose pixels were kept
// under the script's opt-in ("" if none did).
func (s *DeviceEvidenceShare) KeptDespite() string {
	if s == nil {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.keptDespite
}

// NoteKeptDespite records that a secret reached a device under the opt-in;
// the first reason stays.
func (s *DeviceEvidenceShare) NoteKeptDespite(reason string) {
	if s == nil || reason == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.keptDespite == "" {
		s.keptDespite = reason
	}
}

// Absorb takes over another share's state (a session that recorded before
// the virtual user bound its share).
func (s *DeviceEvidenceShare) Absorb(other *DeviceEvidenceShare) {
	if s == nil || other == nil || s == other {
		return
	}
	other.mu.Lock()
	withheld, kept, bytes, exhausted, videoStopped := other.withheld, other.keptDespite, other.bytes, other.exhausted, other.videoStopped
	other.mu.Unlock()
	s.Withhold(withheld)
	s.NoteKeptDespite(kept)
	s.mu.Lock()
	s.bytes = min(MaxDeviceEvidenceRunBytes, s.bytes+bytes)
	if exhausted {
		s.bytes, s.exhausted = MaxDeviceEvidenceRunBytes, true
	}
	s.videoStopped = s.videoStopped || videoStopped
	s.mu.Unlock()
}

// Remaining is what is left of the virtual user's byte budget.
func (s *DeviceEvidenceShare) Remaining() int64 {
	if s == nil {
		return MaxDeviceEvidenceRunBytes
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return max(0, MaxDeviceEvidenceRunBytes-s.bytes)
}

// Use counts kept bytes against the budget; false (nothing counted) when
// they do not fit.
func (s *DeviceEvidenceShare) Use(n int64) bool {
	if s == nil {
		return true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if n < 0 || s.exhausted || s.bytes+n > MaxDeviceEvidenceRunBytes {
		return false
	}
	s.bytes += n
	return true
}

// Refund gives back bytes counted by Use (an artifact dropped before it
// was handed off); once the budget is exhausted it gives back nothing.
func (s *DeviceEvidenceShare) Refund(n int64) {
	if s == nil || n <= 0 {
		return
	}
	s.mu.Lock()
	if !s.exhausted {
		s.bytes = max(0, s.bytes-n)
	}
	s.mu.Unlock()
}

// Exhaust spends the rest of the budget for good (a pull that ran past it,
// or a run-wide refusal by the archive): the virtual user records nothing
// more, whatever is refunded later.
func (s *DeviceEvidenceShare) Exhaust() {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.bytes, s.exhausted = MaxDeviceEvidenceRunBytes, true
	s.mu.Unlock()
}

// StopVideo stops the virtual user's video for good (the archive's room
// for optional evidence refused a segment, so every later one would be
// refused too): no further segment is recorded or pulled, and no further
// device cloud video fetched (the teardown hands each one off as soon as
// it is fetched, so a refusal stops the rest). Screenshots go on within
// the budget.
func (s *DeviceEvidenceShare) StopVideo() {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.videoStopped = true
	s.mu.Unlock()
}

// VideoStopped reports that StopVideo was called.
func (s *DeviceEvidenceShare) VideoStopped() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.videoStopped
}

// deviceScratchInUse is the generator-wide scratch space device evidence
// holds: the files waiting to be handed to the run archive.
var deviceScratchInUse atomic.Int64

// DeviceScratchLimit bounds deviceScratchInUse (the run limit; tests lower
// it).
var DeviceScratchLimit = MaxDeviceEvidenceRunBytes

// ReserveDeviceScratch reserves up to want bytes of scratch space and
// returns how many it got (0 when none is left).
func ReserveDeviceScratch(want int64) int64 {
	if want <= 0 {
		return 0
	}
	for {
		used := deviceScratchInUse.Load()
		free := DeviceScratchLimit - used
		if free <= 0 {
			return 0
		}
		got := min(want, free)
		if deviceScratchInUse.CompareAndSwap(used, used+got) {
			return got
		}
	}
}

// ReleaseDeviceScratch gives reserved scratch space back.
func ReleaseDeviceScratch(n int64) {
	if n > 0 {
		deviceScratchInUse.Add(-n)
	}
}

// DeviceScratchInUse is the scratch space reserved now (tests).
func DeviceScratchInUse() int64 { return deviceScratchInUse.Load() }

// DiscardDeviceArtifact removes an artifact's scratch file and gives its
// scratch space back; the receiver calls it once the archive has the file
// (or will not take it).
func DiscardDeviceArtifact(artifact *DeviceArtifact) {
	if artifact == nil {
		return
	}
	if artifact.Path != "" {
		_ = os.Remove(artifact.Path)
		artifact.Path = ""
	}
	ReleaseDeviceScratch(artifact.ScratchReserved)
	artifact.ScratchReserved = 0
}

// DeviceArtifactHandoff receives finished device artifacts. It owns them:
// it calls DiscardDeviceArtifact on each once the archive has its file.
// It may run on any goroutine.
type DeviceArtifactHandoff func([]DeviceArtifact)

// DeviceEvidenceBinder is implemented by a protocol that keeps device
// evidence: the engine binds the virtual user's share and, when the run
// has an archive to keep them, the handoff that takes finished artifacts.
// Without a handoff the protocol records nothing.
type DeviceEvidenceBinder interface {
	BindDeviceEvidence(share *DeviceEvidenceShare, handoff DeviceArtifactHandoff)
}

// DeviceVideoCollector is a protocol whose device cloud records each session
// itself and serves the recording only some time after the session ended.
// Once the virtual user's last Teardown returned, or ran out of time, the
// engine asks DeviceVideosWanted: whether recordings may be left to fetch,
// and the run's hard-stop context the instance is bound to. If so it calls
// CollectDeviceVideos once, in the background of that run and outside the
// teardown's deadline and slot, so waiting holds neither a device nor the
// virtual user; the implementation bounds the wait. ctx is cancelled when
// the run is stopped; one whose deadline passed asks for nothing more. AdoptDeviceVideos takes over what a parallel branch's closed
// instance still waits for; it is called from the branch's goroutine.
type DeviceVideoCollector interface {
	DeviceVideosWanted() (runHardStop context.Context, wanted bool)
	CollectDeviceVideos(ctx context.Context)
	AdoptDeviceVideos(from DeviceVideoCollector)
}

// DeviceArtifactAbandoner is implemented by a protocol that holds finished
// device artifacts until its Teardown hands them off. When the teardown
// cannot start at all, the engine calls AbandonDeviceArtifacts instead:
// every file is removed and its scratch reservation released, and each
// artifact is handed off as omitted (run_stopped), so the run counts it.
type DeviceArtifactAbandoner interface {
	AbandonDeviceArtifacts()
}

// RunHardStopObserver is implemented by a protocol whose device evidence
// work must stop at once on an explicit hard stop or abort of the run, but
// not when its virtual user is shed (a duration end, a ramp-down or a
// scale-down cancels the step's context, not this one).
type RunHardStopObserver interface {
	BindRunHardStop(ctx context.Context)
}

// DeviceArtifactProvider finishes a protocol's device evidence: the
// recording in progress is stopped while the session is open; every
// artifact not yet handed off goes to the bound handoff at the protocol's
// Teardown, after the session was closed. ctx bounds the work: the teardown's time on a
// graceful stop; a hard stop cancels it at once (a segment being pulled is
// then counted run_stopped). The session is closed afterwards under its own
// fresh deadline either way.
type DeviceArtifactProvider interface {
	FinishDeviceArtifacts(ctx context.Context)
}

// TeardownStepsObserver is told, while its session is open and no step runs,
// that the script's teardown steps come next. It is not told of a script
// without any. The time it takes counts in no step or transaction.
type TeardownStepsObserver interface {
	BeginTeardownSteps()
}

// StepAttemptObserver is told, before each Execute, which attempt of the
// step it is (1 for the first; more for the engine's retries of it).
type StepAttemptObserver interface {
	BeginStepAttempt(attempt int)
}
