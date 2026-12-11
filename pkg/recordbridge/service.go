// Package recordbridge owns the local recording workflow shared by controller
// routes and the standalone recording agent. Durable controller state is supplied
// through narrow ports; the service never imports the controller API or assets.
package recordbridge

import (
	"context"
	"net/http"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/recorder"
)

// BrowserStorageStateReplicatedEntry describes a saved Playwright login state
// stored in shared archive storage or on a peer controller replica.
type BrowserStorageStateReplicatedEntry struct {
	FileName string    `json:"file_name"`
	SavedAt  time.Time `json:"saved_at"`
}

// Reasons of a PeerControllerFailure that names no slot (Slot -1):
// PeerFailureRegistryUnavailable when the live controller list could not be
// read, PeerFailureLeaseStateUnavailable when some slot's lease could not be
// read (or the scan ran out of time), so a holder may have been missed.
const (
	PeerFailureRegistryUnavailable   = "controller_registry_unavailable"
	PeerFailureLeaseStateUnavailable = "lease_state_unavailable"
)

// PeerControllerFailure names a controller slot that did not answer a
// recording fan-out, so a list or status built without it is partial.
// ControllerID is shown only to system administrators
// (RedactPeerControllerFailures).
type PeerControllerFailure struct {
	Slot         int    `json:"slot"`
	ControllerID string `json:"controller_id,omitempty"`
	Reason       string `json:"reason,omitempty"`
}

// RedactPeerControllerFailures returns failures without controller IDs,
// which name internal pods, unless showIDs.
func RedactPeerControllerFailures(failures []PeerControllerFailure, showIDs bool) []PeerControllerFailure {
	if showIDs || len(failures) == 0 {
		return failures
	}
	out := make([]PeerControllerFailure, len(failures))
	for i, failure := range failures {
		failure.ControllerID = ""
		out[i] = failure
	}
	return out
}

// Service is a request-facing view of long-lived recording managers. Controller
// adapters supply project, audit and response policies; the local bridge supplies
// its paired-session policies. Constructing this view does not start goroutines.
type Service struct {
	RetainedReplay                  RetainedReplayReader
	Conversion                      ConversionPorts
	Library                         *MemoryScriptLibrary
	Recording                       *BrowserRecordingManager
	ListPeerBrowserRecordings       func(ctx context.Context, projectID string) []*BrowserRecordingSession
	BrowserHARArtifactDir           func() string
	ReplicateBrowserStorageState    func(ctx context.Context, projectDir, stateFile string, raw []byte, savedAt time.Time) (bool, error)
	ListSharedBrowserStorageStates  func(ctx context.Context, projectDir string, retention time.Duration) ([]BrowserStorageStateReplicatedEntry, error)
	MaterializeBrowserStorageState  func(ctx context.Context, projectDir, stateFile, destPath string, retention time.Duration) error
	StartPeerBrowserRecorderInstall func(ctx context.Context)
	AggregateBrowserRecorderInstall func(ctx context.Context, local InstallSnapshot) InstallSnapshot
	Replay                          *BrowserReplayManager
	Recorder                        *recorder.Recorder
	Install                         *InstallState
	Device                          *DeviceCapture
	Retention                       time.Duration
	Availability                    func() BrowserRecordingAvailability
	AuthorizedProject               func(*http.Request, string) string
	CanExportRaw                    func(*http.Request, string) bool
	Audit                           func(*http.Request, string, string, string, string, string, map[string]any)
	RecordReplayRedaction           func(sessionID string, secrets []string, scripts ...*dsl.Script)
	WriteError                      func(http.ResponseWriter, int, string)
	DecodeJSON                      func(http.ResponseWriter, *http.Request, any) bool
	DecodeOptionalJSON              func(http.ResponseWriter, *http.Request, any) bool
	LogServerError                  func(http.ResponseWriter, int, error, ...any) string
	ExtendWriteDeadline             func(http.ResponseWriter)

	// ListPeerBrowserRecordingsDetailed, when set, replaces
	// ListPeerBrowserRecordings in the session list and also reports the
	// controllers that did not answer.
	ListPeerBrowserRecordingsDetailed func(ctx context.Context, projectID string) ([]*BrowserRecordingSession, []PeerControllerFailure)
	// ShowPeerControllerIDs reports whether a request may see the internal
	// controller IDs of peers that did not answer; without it they are hidden.
	ShowPeerControllerIDs func(*http.Request) bool
	// ListProjectIDs lists every existing project ID. Saved login states in a
	// pre-hash legacy directory are read only when it is set and the project
	// is the only one that maps to that directory name.
	ListProjectIDs func(ctx context.Context) ([]string, error)
}

func (s *Service) availability() BrowserRecordingAvailability {
	if s.Availability != nil {
		return s.Availability()
	}
	return BrowserRecordingAvailability{Code: browserRecordingUnavailableDisabled, Reason: "browser recording is unavailable"}
}
func (s *Service) authorizedProject(r *http.Request, fallback string) string {
	if s.AuthorizedProject != nil {
		return s.AuthorizedProject(r, fallback)
	}
	return fallback
}
func (s *Service) canExportRaw(r *http.Request, project string) bool {
	return s.CanExportRaw != nil && s.CanExportRaw(r, project)
}
func (s *Service) audit(r *http.Request, action, outcome, kind, id, project string, metadata map[string]any) {
	if s.Audit != nil {
		s.Audit(r, action, outcome, kind, id, project, metadata)
	}
}
func (s *Service) recordReplayRedaction(sessionID string, secrets []string, scripts ...*dsl.Script) {
	if s.RecordReplayRedaction != nil {
		s.RecordReplayRedaction(sessionID, secrets, scripts...)
	}
}
func (s *Service) retention() time.Duration { return s.Retention }
func (s *Service) writeError(w http.ResponseWriter, status int, message string) {
	if s.WriteError != nil {
		s.WriteError(w, status, message)
		return
	}
	WriteError(w, status, message)
}
func (s *Service) decodeJSONBody(w http.ResponseWriter, r *http.Request, dst any) bool {
	if s.DecodeJSON != nil {
		return s.DecodeJSON(w, r, dst)
	}
	return DecodeJSONBody(w, r, dst)
}
func (s *Service) decodeOptionalJSONBody(w http.ResponseWriter, r *http.Request, dst any) bool {
	if s.DecodeOptionalJSON != nil {
		return s.DecodeOptionalJSON(w, r, dst)
	}
	return DecodeOptionalJSONBody(w, r, dst)
}
func (s *Service) logServerError(w http.ResponseWriter, status int, cause error, attrs ...any) string {
	if s.LogServerError != nil {
		return s.LogServerError(w, status, cause, attrs...)
	}
	return LogServerError(w, status, cause, attrs...)
}
func (s *Service) extendWriteDeadline(w http.ResponseWriter) {
	if s.ExtendWriteDeadline != nil {
		s.ExtendWriteDeadline(w)
		return
	}
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(ArtifactWriteTimeout()))
}
