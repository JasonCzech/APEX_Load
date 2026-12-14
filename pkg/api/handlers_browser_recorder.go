package api

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/jasonczech/apexload/pkg/keywrap"
	"github.com/jasonczech/apexload/pkg/recordbridge"
	recbrowser "github.com/jasonczech/apexload/pkg/recorder/browser"
	"github.com/jasonczech/apexload/pkg/storage"
	"gocloud.dev/blob"
)

// browserRecordingAvailability reports whether this controller can launch a
// headed recording browser, with a human-readable reason when it cannot.
type browserRecordingAvailability = recordbridge.BrowserRecordingAvailability

const (
	browserRecordingUnavailableDisabled             = "disabled"
	browserRecordingUnavailableProductionDisabled   = "production_disabled"
	browserRecordingUnavailableDisplayMissing       = "display_missing"
	browserRecordingUnavailableBrowsersNotInstalled = "browsers_not_installed"
)

var browserRecordingDependencyProbe = recbrowser.CheckChromiumInstalled

// browserRecordingAvailability gates the feature server-side (the UI hint is
// advisory; POST /sessions fails closed on this check). Headed recording is
// off in production posture unless explicitly enabled, and needs a display.
func (s *Server) browserRecordingAvailability() browserRecordingAvailability {
	if s.recordingRuntime != nil {
		return s.recordingRuntime.Availability()
	}
	return recordbridge.RecordingAvailability(s.desktopMode || s.bridgeMode, productionMode(), browserRecordingDependencyProbe)
}

func browserRecordingAvailabilityFromStartError(err error) (browserRecordingAvailability, bool) {
	return recordbridge.BrowserRecordingAvailabilityFromStartError(err)
}

// browserStorageStateDir is the confined subdirectory (under the export base)
// where recording storage states are persisted and read back for login reuse.
const browserStorageStateDir = "browser-recorder-state"

// browserStorageStateFileSuffix ends every saved login state's file name.
const browserStorageStateFileSuffix = "-state.json"

// browserStorageStateProjectDir is the project-scoped directory segment used by
// browserStorageStateExportLocation; a nil/empty project maps to "unassigned".
func browserStorageStateProjectDir(projectID string) string {
	return recordbridge.BrowserStorageStateProjectDir(projectID)
}

// confineStorageStatePath resolves a client-supplied storage-state path to an
// absolute path guaranteed to live under the export base dir, rejecting
// traversal/absolute escapes. The file must already exist. It is also scoped to
// the requesting recording's project: the persisted reuse copy contains a RAW,
// unscrubbed Playwright storage state (live session cookies), so without this
// check a user could seed a new recording with another project's live session by
// pointing storage_state_path at that project's export subdirectory.
func confineStorageStatePath(raw, projectID string) (string, error) {
	return recordbridge.ConfineStorageStatePath(raw, projectID)
}

func filepathSplitForward(p string) (dir, file string) { return recordbridge.FilepathSplitForward(p) }

func browserStorageStateExportLocation(info *BrowserRecordingSession) (relativePath, stateFile string) {
	return recordbridge.BrowserStorageStateExportLocation(info)
}

// browserStorageStateSummary is a login state saved from one of a project's
// browser recordings. Path is what a recording start takes as
// storage_state_path; the file itself is never served.
type browserStorageStateSummary struct {
	Path        string     `json:"path"`
	Name        string     `json:"name"`
	RecordingID string     `json:"recording_id,omitempty"`
	SavedAt     time.Time  `json:"saved_at"`
	ExpiresAt   *time.Time `json:"expires_at,omitempty"`
}

// browserStorageStateIDSuffix is the recording ID a saved state's file name
// ends with; a state whose recording is gone is named without it.
var browserStorageStateIDSuffix = regexp.MustCompile(`-[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// handleListBrowserRecordingStorageStates lists the login states saved from
// the project's browser recordings, newest first, so a recording can start
// signed in. Expired states are pruned first, as a save does.
func (s *Server) handleListBrowserRecordingStorageStates(w http.ResponseWriter, r *http.Request) {
	s.recordingHTTPService().HandleListBrowserRecordingStorageStates(w, r)
}

func pruneBrowserStorageStateExports(now time.Time) {
	recordbridge.PruneBrowserStorageStateExports(now, defaultBrowserRecordingRetention)
}

func scrubBrowserStorageState(data []byte) ([]byte, error) {
	return recordbridge.ScrubBrowserStorageState(data)
}

func scrubBrowserStorageStateNode(node any, parentKey string) {
	recordbridge.ScrubBrowserStorageStateNode(node, parentKey)
}

func browserStorageStateSensitiveName(name string) bool {
	return recordbridge.BrowserStorageStateSensitiveName(name)
}

// validateBrowserRecordingStartURL restricts recording targets to absolute
// http(s) URLs so the controller-driven browser cannot be pointed at local
// files or other schemes. Private/loopback hosts are intentionally allowed:
// recording apps on localhost is the local-first use case.
func validateBrowserRecordingStartURL(raw string) error {
	return recordbridge.ValidateBrowserRecordingStartURL(raw)
}

func (s *Server) handleStartBrowserRecording(w http.ResponseWriter, r *http.Request) {
	s.recordingHTTPService().HandleStartBrowserRecording(w, r)
}

func (s *Server) handleGetBrowserRecording(w http.ResponseWriter, r *http.Request) {
	s.recordingHTTPService().HandleGetBrowserRecording(w, r)
}

func (s *Server) handleListBrowserRecordings(w http.ResponseWriter, r *http.Request) {
	s.recordingHTTPService().HandleListBrowserRecordings(w, r)
}

const peerListBrowserRecordingsMaxRespBytes = 4 << 20

type internalListBrowserRecordingsRequest struct {
	ProjectID string `json:"project_id,omitempty"`
}

type internalListBrowserRecordingsResponse struct {
	Sessions []*BrowserRecordingSession `json:"sessions"`
}

func (s *Server) handleInternalListBrowserRecordings(w http.ResponseWriter, r *http.Request) {
	var req internalListBrowserRecordingsRequest
	if !decodeOptionalJSONBody(w, r, &req) {
		return
	}
	var sessions []*BrowserRecordingSession
	if s != nil && s.browserRecording != nil {
		sessions = s.browserRecording.List(req.ProjectID)
	}
	writeJSON(w, http.StatusOK, internalListBrowserRecordingsResponse{Sessions: sessions})
}

// browserRecorderPeerFanoutTimeout bounds one recorder fan-out to the worker
// slots. A status call runs its list and install fan-outs concurrently under
// this one deadline.
var browserRecorderPeerFanoutTimeout = 3 * time.Second

func (s *Server) listPeerBrowserRecordings(ctx context.Context, projectID string) []*BrowserRecordingSession {
	sessions, _ := s.listPeerBrowserRecordingsDetailed(ctx, projectID)
	return sessions
}

// listPeerBrowserRecordingsDetailed lists the worker slots' recordings and
// names the controllers that did not answer, so a list without them can be
// marked partial instead of silently missing their recordings (SO-72).
func (s *Server) listPeerBrowserRecordingsDetailed(ctx context.Context, projectID string) ([]*BrowserRecordingSession, []recordbridge.PeerControllerFailure) {
	sessions, failures, err := s.listPeerBrowserRecordingsWithMode(ctx, projectID, false)
	if (err != nil || len(failures) > 0) && s.allowPeerRecordingDiscoveryWarn(time.Now()) {
		slog.Warn("peer browser recording discovery partial", "failed_controllers", failures, "err", err)
	}
	return sessions, failures
}

// peerRecordingDiscoveryWarnInterval limits the partial-discovery warning:
// every open Recording Studio tab polls the list and the status, so a peer
// that stays down would otherwise log twice every poll per tab.
const peerRecordingDiscoveryWarnInterval = time.Minute

func (s *Server) allowPeerRecordingDiscoveryWarn(now time.Time) bool {
	if s == nil {
		return false
	}
	for {
		last := s.peerRecordingDiscoveryWarnAt.Load()
		if last != 0 && now.Sub(time.Unix(0, last)) < peerRecordingDiscoveryWarnInterval {
			return false
		}
		if s.peerRecordingDiscoveryWarnAt.CompareAndSwap(last, now.UnixNano()) {
			return true
		}
	}
}

// peerControllerRegistryUnavailable is the failure entry for a recorder
// fan-out that could not read the live controller list, so it cannot tell
// which controllers it missed.
func peerControllerRegistryUnavailable() recordbridge.PeerControllerFailure {
	return recordbridge.PeerControllerFailure{Slot: -1, Reason: recordbridge.PeerFailureRegistryUnavailable}
}

func (s *Server) listPeerBrowserRecordingsChecked(ctx context.Context, projectID string) ([]*BrowserRecordingSession, error) {
	sessions, _, err := s.listPeerBrowserRecordingsWithMode(ctx, projectID, true)
	return sessions, err
}

func (s *Server) listPeerBrowserRecordingsWithMode(ctx context.Context, projectID string, strictLiveWorkers bool) ([]*BrowserRecordingSession, []recordbridge.PeerControllerFailure, error) {
	if s == nil || !s.scaleOutEnabled || s.runner == nil || !s.runner.isPrimaryExecutionLeader() {
		return nil, nil, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	// The ordinary list bounds its whole fan-out, the slot scan included, by
	// one deadline. Strict verification keeps its own: it scans under the
	// caller's context and gives the calls a fresh deadline afterwards.
	scanCtx := ctx
	var fanoutCtx context.Context
	if !strictLiveWorkers {
		var cancelFanout context.CancelFunc
		fanoutCtx, cancelFanout = context.WithTimeout(ctx, browserRecorderPeerFanoutTimeout)
		defer cancelFanout()
		scanCtx = fanoutCtx
	}
	ownSlot := s.runner.runnerExecutionSlot()
	slots := make(map[int]struct{})
	liveWorkerSlots := make(map[int]struct{})
	instanceSlots := make(map[int]struct{})
	candidateSlots := make(map[int]struct{})
	instanceIDs := make(map[int]string)
	registryFailed := false
	leaseUnreadable := false
	type instanceLister interface {
		ListLiveControllerInstancesContext(ctx context.Context) ([]storage.ControllerInstanceRecord, error)
	}
	if lister, ok := s.store.(instanceLister); ok && lister != nil {
		if instances, err := lister.ListLiveControllerInstancesContext(scanCtx); err == nil {
			for _, inst := range instances {
				if inst.ExecutionSlot != nil && *inst.ExecutionSlot >= 1 && *inst.ExecutionSlot != ownSlot {
					candidateSlots[*inst.ExecutionSlot] = struct{}{}
					if strings.TrimSpace(inst.ID) != s.controllerID {
						instanceSlots[*inst.ExecutionSlot] = struct{}{}
						instanceIDs[*inst.ExecutionSlot] = strings.TrimSpace(inst.ID)
					}
				}
			}
		} else if strictLiveWorkers {
			return nil, nil, fmt.Errorf("list live controller instances for recording verification: %w", err)
		} else {
			registryFailed = true
		}
	}
	maxSlots := max(s.effectiveMaxSlots(), s.maxTrackedScaleOutSlots())
	for slot := 1; slot < maxSlots; slot++ {
		if slot != ownSlot {
			candidateSlots[slot] = struct{}{}
		}
	}
	for slot := range candidateSlots {
		_, inInst := instanceSlots[slot]
		if err := scanCtx.Err(); err != nil {
			if strictLiveWorkers {
				return nil, nil, fmt.Errorf("observe worker slot execution leases for recording verification: %w", err)
			}
			// Out of time: slots not yet scanned may have holders.
			leaseUnreadable = true
			break
		}
		if strictLiveWorkers {
			obs := s.observeExecutionLeaseForSlotFresh(slot)
			if obs == nil || obs.State == executionLeaseStateUnavailable {
				return nil, nil, fmt.Errorf("observe worker slot %d execution lease for recording verification: lease state unavailable", slot)
			}
			if obs.State == executionLeaseStateHeld && strings.TrimSpace(obs.Holder) != "" && strings.TrimSpace(obs.Holder) != s.controllerID {
				slots[slot] = struct{}{}
				liveWorkerSlots[slot] = struct{}{}
			}
			continue
		}
		obs := s.observeExecutionLeaseForSlot(slot)
		if obs != nil && obs.State == executionLeaseStateHeld && obs.Holder != "" && obs.Holder != s.controllerID {
			slots[slot] = struct{}{}
			liveWorkerSlots[slot] = struct{}{}
		}
		if inInst {
			slots[slot] = struct{}{}
		} else if obs != nil && obs.State == executionLeaseStateUnavailable {
			// A slot whose lease cannot be read may have a holder. A
			// lease-store outage makes every slot unreadable, so this is one
			// failure entry, not one per slot.
			leaseUnreadable = true
		}
	}
	failures := recorderPeerSlotScan{registryFailed: registryFailed, leaseUnreadable: leaseUnreadable}.failures()
	if len(slots) == 0 {
		return nil, failures, nil
	}
	orderedSlots := make([]int, 0, len(slots))
	for slot := range slots {
		orderedSlots = append(orderedSlots, slot)
	}
	sort.Ints(orderedSlots)

	caller := s.runner.peerCommandCaller
	if caller == nil {
		caller = s.postInternalPeerCommand
	}
	reqBody := internalListBrowserRecordingsRequest{ProjectID: projectID}
	if strictLiveWorkers {
		var cancelFanout context.CancelFunc
		fanoutCtx, cancelFanout = context.WithTimeout(ctx, browserRecorderPeerFanoutTimeout)
		defer cancelFanout()
	}
	now := time.Now()
	perSlot := make([][]*BrowserRecordingSession, len(orderedSlots))
	slotErrs := make([]error, len(orderedSlots))
	// Every slot asked here is listed by a live instance row or held by a
	// live lease, so any slot that does not answer (including one skipped as
	// unreachable or whose owner could not be resolved) makes the list
	// partial. The install fan-out uses the same rule
	// (recorderFanoutFailures).
	slotFailed := make([]bool, len(orderedSlots))
	slotController := make([]string, len(orderedSlots))
	var wg sync.WaitGroup
	for i, slot := range orderedSlots {
		target, ok := s.resolveSlotOwner(fanoutCtx, slot, false)
		_, isLiveWorker := liveWorkerSlots[slot]
		slotController[i] = instanceIDs[slot]
		if ok && target.ControllerID != "" {
			slotController[i] = target.ControllerID
		}
		if !strictLiveWorkers && ok && !target.Local && !target.Unavailable && target.PeerAddr != "" && s.isPeerMarkedUnreachable(target.ControllerID, target.PeerAddr, now) {
			slotFailed[i] = true
			continue
		}
		wg.Add(1)
		go func(idx, targetSlot int, liveWorker bool) {
			defer wg.Done()
			var resp internalListBrowserRecordingsResponse
			status, err := caller(fanoutCtx, targetSlot, "list-browser-recordings", reqBody, &resp, peerListBrowserRecordingsMaxRespBytes)
			if err == nil && status == http.StatusOK {
				perSlot[idx] = resp.Sessions
				return
			}
			slotFailed[idx] = true
			if liveWorker {
				if err != nil {
					slotErrs[idx] = fmt.Errorf("worker slot %d recording lookup failed: %w", targetSlot, err)
				} else {
					slotErrs[idx] = fmt.Errorf("worker slot %d recording lookup returned status %d", targetSlot, status)
				}
			}
		}(i, slot, isLiveWorker)
	}
	wg.Wait()
	var out []*BrowserRecordingSession
	for _, batch := range perSlot {
		out = append(out, batch...)
	}
	failures = append(failures, recorderFanoutFailures(orderedSlots, slotFailed, slotController)...)
	if strictLiveWorkers {
		for _, slotErr := range slotErrs {
			if slotErr != nil {
				return out, failures, slotErr
			}
		}
	}
	return out, failures, nil
}

func (s *Server) handleDeleteBrowserRecording(w http.ResponseWriter, r *http.Request) {
	s.recordingHTTPService().HandleDeleteBrowserRecording(w, r)
}

func (s *Server) handleStopBrowserRecording(w http.ResponseWriter, r *http.Request) {
	s.recordingHTTPService().HandleStopBrowserRecording(w, r)
}

func (s *Server) handleForceStopBrowserRecording(w http.ResponseWriter, r *http.Request) {
	s.recordingHTTPService().HandleForceStopBrowserRecording(w, r)
}

func (s *Server) handlePauseBrowserRecording(w http.ResponseWriter, r *http.Request) {
	s.recordingHTTPService().HandlePauseBrowserRecording(w, r)
}

func (s *Server) handleResumeBrowserRecording(w http.ResponseWriter, r *http.Request) {
	s.recordingHTTPService().HandleResumeBrowserRecording(w, r)
}

func (s *Server) handleNavigateBrowserRecording(w http.ResponseWriter, r *http.Request) {
	s.recordingHTTPService().HandleNavigateBrowserRecording(w, r)
}

func (s *Server) handleFocusBrowserRecording(w http.ResponseWriter, r *http.Request) {
	s.recordingHTTPService().HandleFocusBrowserRecording(w, r)
}

type browserRecordingControlPanelRequest struct {
	URL              string                                `json:"url"`
	BridgeConnection *browserRecordingBridgeConnectionSeed `json:"bridge_connection,omitempty"`
}

type browserRecordingBridgeConnectionSeed struct {
	Origin           string `json:"origin"`
	Token            string `json:"token"`
	SessionID        string `json:"session_id"`
	PairedOrigin     string `json:"paired_origin,omitempty"`
	PairedAt         string `json:"paired_at,omitempty"`
	PairingExpiresAt string `json:"pairing_expires_at,omitempty"`
	SessionExpiresAt string `json:"session_expires_at,omitempty"`
}

func (s *Server) handleOpenBrowserRecordingControlPanel(w http.ResponseWriter, r *http.Request) {
	s.recordingHTTPService().HandleOpenBrowserRecordingControlPanel(w, r)
}

func (b *browserRecordingBridgeConnectionSeed) localStorageEntry(panelURL string) (string, string, error) {
	return (*recordbridge.BrowserRecordingBridgeConnectionSeed)(b).LocalStorageEntry(panelURL)
}

func absoluteHTTPOrigin(raw string) (string, error) { return recordbridge.AbsoluteHTTPOrigin(raw) }

func (s *Server) handleStartBrowserRecordingTransaction(w http.ResponseWriter, r *http.Request) {
	s.recordingHTTPService().HandleStartBrowserRecordingTransaction(w, r)
}

func (s *Server) handleEndBrowserRecordingTransaction(w http.ResponseWriter, r *http.Request) {
	s.recordingHTTPService().HandleEndBrowserRecordingTransaction(w, r)
}

func (s *Server) handleAddBrowserRecordingNote(w http.ResponseWriter, r *http.Request) {
	s.recordingHTTPService().HandleAddBrowserRecordingNote(w, r)
}

func (s *Server) handleBrowserRecordingMarker(w http.ResponseWriter, r *http.Request, kind string) {
	s.recordingHTTPService().HandleBrowserRecordingMarker(w, r, kind)
}

// writeBrowserRecordingControlResult maps the shared (session, found, error)
// control-method result onto HTTP: 404 unknown id, 409 not-live, 502 backend
// failures (the browser refused the command), 200 with the fresh snapshot.
func (s *Server) writeBrowserRecordingControlResult(w http.ResponseWriter, session *BrowserRecordingSession, ok bool, err error) {
	s.recordingHTTPService().WriteBrowserRecordingControlResult(w, session, ok, err)
}

type browserRecordingConvertRequest = recordbridge.BrowserRecordingConvertRequest

// browserRecordingPreviewRequest deliberately excludes save-only secret
// bindings. Keeping a separate wire type makes the generated API contract
// truthful and lets DisallowUnknownFields reject a binding sent to preview.
type browserRecordingPreviewRequest = recordbridge.BrowserRecordingPreviewRequest

type browserRecordingSecretBinding = recordbridge.BrowserRecordingSecretBinding

type browserRecordingParameterizationSelection = recordbridge.BrowserRecordingParameterizationSelection

func (s *Server) handleSetBrowserRecordingSection(w http.ResponseWriter, r *http.Request) {
	s.recordingHTTPService().HandleSetBrowserRecordingSection(w, r)
}

func (s *Server) handleSetBrowserRecordingPickMode(w http.ResponseWriter, r *http.Request) {
	s.recordingHTTPService().HandleSetBrowserRecordingPickMode(w, r)
}

func (s *Server) handleDeleteLastBrowserRecordingStep(w http.ResponseWriter, r *http.Request) {
	s.recordingHTTPService().HandleDeleteLastBrowserRecordingStep(w, r)
}

func (s *Server) handleUpdateBrowserRecordingStep(w http.ResponseWriter, r *http.Request) {
	s.recordingHTTPService().HandleUpdateBrowserRecordingStep(w, r)
}

func (s *Server) handleSuggestBrowserRecordingTransactions(w http.ResponseWriter, r *http.Request) {
	s.recordingHTTPService().HandleSuggestBrowserRecordingTransactions(w, r)
}

// handleListBrowserRecorderDevices returns the device presets available for
// emulated recording.
func (s *Server) handleListBrowserRecorderDevices(w http.ResponseWriter, r *http.Request) {
	s.recordingHTTPService().HandleListBrowserRecorderDevices(w, r)
}

// handleExportBrowserRecordingStorageState writes the recording's exported
// Playwright storage state to a confined export path so it can be reused to
// skip login on a later recording.
func (s *Server) handleExportBrowserRecordingStorageState(w http.ResponseWriter, r *http.Request) {
	s.recordingHTTPService().HandleExportBrowserRecordingStorageState(w, r)
}

type browserRecordingVerifyRequest = recordbridge.BrowserRecordingVerifyRequest

type browserRecordingVerifyResponse = recordbridge.BrowserRecordingVerifyResponse

// handleVerifyBrowserRecording converts the stopped recording in-memory and
// replays it immediately through the browser-replay engine so the user can see
// per-step pass/fail and self-heal suggestions without saving anything.
// OpenAPI-Responses: 409, 500, 503
func (s *Server) handleVerifyBrowserRecording(w http.ResponseWriter, r *http.Request) {
	s.recordingHTTPService().HandleVerifyBrowserRecording(w, r)
}

// handleBrowserRecorderInstall provisions the Playwright driver/Chromium in the
// background so a controller without browsers can become recording-capable.
func (s *Server) handleBrowserRecorderInstall(w http.ResponseWriter, r *http.Request) {
	s.recordingHTTPService().HandleBrowserRecorderInstall(w, r)
}

func (s *Server) handleGetBrowserRecorderInstall(w http.ResponseWriter, r *http.Request) {
	s.recordingHTTPService().HandleGetBrowserRecorderInstall(w, r)
}

func (s *Server) handleExportBrowserRecording(w http.ResponseWriter, r *http.Request) {
	s.recordingHTTPService().HandleExportBrowserRecording(w, r)
}

var browserNavigationErrorCode = regexp.MustCompile(`net::(ERR_[A-Z_]+)`)

// browserRecordingNavigationFailure turns a start page that would not load
// (net::ERR_* from the browser) into a reason the operator can act on,
// instead of a 500 carrying the browser engine's call log.
func browserRecordingNavigationFailure(err error, startURL string) (string, bool) {
	return recordbridge.BrowserRecordingNavigationFailure(err, startURL)
}

const (
	browserStorageStateEnvelopeHeader       = "APEXBSS1:"
	maxBrowserStorageStateBytes             = 16 << 20
	maxBrowserStorageStateEnvelopeBytes     = 24 << 20
	maxBrowserStorageStatePeerResponseBytes = ((maxBrowserStorageStateEnvelopeBytes+2)/3)*4 + 4096
)

type sealedBrowserStorageStateEnvelope struct {
	Nonce       string             `json:"nonce"`
	Wrapped     keywrap.WrappedKey `json:"wrapped"`
	Ciphertext  string             `json:"ciphertext"`
	SavedAtUnix int64              `json:"saved_at_unix,omitempty"`
}

func validBrowserStorageStateDirAndFile(projectDir, stateFile string) bool {
	trimmedDir := strings.TrimSpace(projectDir)
	trimmedFile := strings.TrimSpace(stateFile)
	if trimmedDir == "" || safeImportAssetSegment(trimmedDir) != trimmedDir {
		return false
	}
	return recordbridge.ValidBrowserStorageStateFileName(trimmedFile)
}

func (s *Server) browserStorageStateKeyWrapper() keywrap.KeyWrapper {
	if s == nil {
		return nil
	}
	if s.brunoArtifactWrapper != nil {
		return s.brunoArtifactWrapper
	}
	return s.clusterSecretWrapper
}

func browserStorageStateAAD(projectDir, stateFile string, savedAtUnix int64) []byte {
	return []byte(fmt.Sprintf("apexload/browser-storage-state/v1\x00%s\x00%s\x00%d", projectDir, stateFile, savedAtUnix))
}

func (s *Server) sealBrowserStorageStatePayload(ctx context.Context, projectDir, stateFile string, raw []byte, savedAt ...time.Time) ([]byte, error) {
	if len(raw) == 0 || len(raw) > maxBrowserStorageStateBytes {
		return nil, fmt.Errorf("browser storage state exceeds size bounds")
	}
	wrapper := s.browserStorageStateKeyWrapper()
	if wrapper == nil {
		if productionMode() || keywrap.WrappingKeyConfigured() {
			return nil, fmt.Errorf("browser storage state wrapping key is unavailable")
		}
		return append([]byte(nil), raw...), nil
	}
	key := make([]byte, 32)
	if _, err := io.ReadFull(rand.Reader, key); err != nil {
		return nil, err
	}
	defer func() {
		for i := range key {
			key[i] = 0
		}
	}()
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, err
	}
	var savedAtUnix int64
	if len(savedAt) > 0 && !savedAt[0].IsZero() {
		savedAtUnix = savedAt[0].UTC().Unix()
	}
	aad := browserStorageStateAAD(projectDir, stateFile, savedAtUnix)
	sealed := aead.Seal(nil, nonce, raw, aad)
	wrapped, err := wrapper.WrapKey(ctx, key, aad)
	if err != nil {
		return nil, err
	}
	envBytes, err := json.Marshal(sealedBrowserStorageStateEnvelope{
		Nonce:       base64.RawStdEncoding.EncodeToString(nonce),
		Wrapped:     wrapped,
		Ciphertext:  base64.RawStdEncoding.EncodeToString(sealed),
		SavedAtUnix: savedAtUnix,
	})
	if err != nil {
		return nil, err
	}
	return append([]byte(browserStorageStateEnvelopeHeader), envBytes...), nil
}

func (s *Server) openBrowserStorageStatePayload(ctx context.Context, projectDir, stateFile string, stored []byte) ([]byte, time.Time, error) {
	if len(stored) > maxBrowserStorageStateEnvelopeBytes {
		return nil, time.Time{}, fmt.Errorf("browser storage state payload exceeds bounds")
	}
	wrapper := s.browserStorageStateKeyWrapper()
	if !bytes.HasPrefix(stored, []byte(browserStorageStateEnvelopeHeader)) {
		if wrapper != nil || productionMode() || keywrap.WrappingKeyConfigured() {
			return nil, time.Time{}, fmt.Errorf("unencrypted browser storage state payload is rejected")
		}
		if len(stored) > maxBrowserStorageStateBytes {
			return nil, time.Time{}, fmt.Errorf("browser storage state exceeds size bounds")
		}
		return stored, time.Time{}, nil
	}
	if wrapper == nil {
		return nil, time.Time{}, fmt.Errorf("browser storage state wrapping key is unavailable")
	}
	var env sealedBrowserStorageStateEnvelope
	if err := json.Unmarshal(bytes.TrimPrefix(stored, []byte(browserStorageStateEnvelopeHeader)), &env); err != nil {
		return nil, time.Time{}, err
	}
	nonce, err := base64.RawStdEncoding.DecodeString(env.Nonce)
	if err != nil {
		return nil, time.Time{}, err
	}
	ciphertext, err := base64.RawStdEncoding.DecodeString(env.Ciphertext)
	if err != nil {
		return nil, time.Time{}, err
	}
	aad := browserStorageStateAAD(projectDir, stateFile, env.SavedAtUnix)
	key, err := wrapper.UnwrapKey(ctx, env.Wrapped, aad)
	if err != nil {
		return nil, time.Time{}, err
	}
	defer func() {
		for i := range key {
			key[i] = 0
		}
	}()
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, time.Time{}, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, time.Time{}, err
	}
	if len(nonce) != aead.NonceSize() {
		return nil, time.Time{}, fmt.Errorf("invalid browser storage state nonce length")
	}
	plain, err := aead.Open(nil, nonce, ciphertext, aad)
	if err != nil {
		return nil, time.Time{}, err
	}
	if len(plain) > maxBrowserStorageStateBytes {
		return nil, time.Time{}, fmt.Errorf("browser storage state exceeds size bounds")
	}
	var savedAt time.Time
	if env.SavedAtUnix > 0 {
		savedAt = time.Unix(env.SavedAtUnix, 0).UTC()
	}
	return plain, savedAt, nil
}

func (s *Server) browserRecorderPeerSlots(ctx context.Context, includePrimary bool) []int {
	return s.browserRecorderPeerSlotsDetailed(ctx, includePrimary).slots
}

// recorderPeerSlotScan is the outcome of enumerating the peer slots of a
// recorder fan-out.
type recorderPeerSlotScan struct {
	slots []int
	// instanceIDs names a slot by its live instance row when no lease owner
	// resolves.
	instanceIDs map[int]string
	// registryFailed: the live controller list could not be read.
	registryFailed bool
	// leaseUnreadable: some slot's lease could not be read, or the scan ran
	// out of time, so a holder may have been missed.
	leaseUnreadable bool
}

// failures is the scan's own failure entries: one for an unreadable
// controller list and one for unreadable lease state (not one per slot, so a
// lease-store outage does not list every slot).
func (scan recorderPeerSlotScan) failures() []recordbridge.PeerControllerFailure {
	var failures []recordbridge.PeerControllerFailure
	if scan.registryFailed {
		failures = append(failures, peerControllerRegistryUnavailable())
	}
	if scan.leaseUnreadable {
		failures = append(failures, recordbridge.PeerControllerFailure{Slot: -1, Reason: recordbridge.PeerFailureLeaseStateUnavailable})
	}
	return failures
}

// browserRecorderPeerSlotsDetailed enumerates the slots held by other
// controllers: live instance rows and held leases. The serial lease scan
// stops at ctx's deadline.
func (s *Server) browserRecorderPeerSlotsDetailed(ctx context.Context, includePrimary bool) recorderPeerSlotScan {
	scan := recorderPeerSlotScan{instanceIDs: make(map[int]string)}
	if s == nil || !s.scaleOutEnabled || s.runner == nil {
		return scan
	}
	ownSlot := s.runner.runnerExecutionSlot()
	slots := make(map[int]struct{})
	type instanceLister interface {
		ListLiveControllerInstancesContext(ctx context.Context) ([]storage.ControllerInstanceRecord, error)
	}
	if lister, ok := s.store.(instanceLister); ok && lister != nil {
		if instances, err := lister.ListLiveControllerInstancesContext(ctx); err == nil {
			for _, inst := range instances {
				if inst.ExecutionSlot == nil || *inst.ExecutionSlot == ownSlot {
					continue
				}
				if *inst.ExecutionSlot == 0 && !includePrimary {
					continue
				}
				if *inst.ExecutionSlot >= 0 {
					slots[*inst.ExecutionSlot] = struct{}{}
					if id := strings.TrimSpace(inst.ID); id != "" && id != s.controllerID {
						scan.instanceIDs[*inst.ExecutionSlot] = id
					}
				}
			}
		} else {
			scan.registryFailed = true
		}
	}
	minSlot := 1
	if includePrimary {
		minSlot = 0
	}
	maxSlots := max(s.effectiveMaxSlots(), s.maxTrackedScaleOutSlots())
	for slot := minSlot; slot < maxSlots; slot++ {
		if slot == ownSlot {
			continue
		}
		if ctx.Err() != nil {
			scan.leaseUnreadable = true
			break
		}
		obs := s.observeExecutionLeaseForSlot(slot)
		if obs != nil && obs.State == executionLeaseStateHeld && obs.Holder != "" && obs.Holder != s.controllerID {
			slots[slot] = struct{}{}
		}
		if obs != nil && obs.State == executionLeaseStateUnavailable {
			if _, listed := slots[slot]; !listed {
				scan.leaseUnreadable = true
			}
		}
	}
	scan.slots = make([]int, 0, len(slots))
	for slot := range slots {
		scan.slots = append(scan.slots, slot)
	}
	sort.Ints(scan.slots)
	return scan
}

// browserStorageStateSharingEnabled reports whether saved browser login states
// are shared between controllers. Only scale-out shares them; every other
// install keeps a saved state on the controller that saved it.
func (s *Server) browserStorageStateSharingEnabled() bool {
	return s != nil && (s.scaleOutEnabled || (s.runner != nil && s.runner.scaleOutEnabled))
}

func (s *Server) browserStorageStateSharedFilesystemMirrorEnabled(backend archiveBackendRuntime) bool {
	if backend.Backend != archiveBackendFilesystem || strings.TrimSpace(backend.LocalRoot) == "" {
		return false
	}
	return s.browserStorageStateSharingEnabled()
}

// browserStorageStateSharingReady reports whether this controller may hand a
// saved login state to a peer: sharing must be on and the state must leave
// sealed under a wrapping key.
func (s *Server) browserStorageStateSharingReady() bool {
	return s.browserStorageStateSharingEnabled() && s.browserStorageStateKeyWrapper() != nil
}

// errBrowserStorageStateSharingNeedsWrappingKey refuses to share a login
// state that could only be stored unencrypted.
var errBrowserStorageStateSharingNeedsWrappingKey = errors.New("browser login states are not shared between controllers without a configured wrapping key")

func (s *Server) replicateBrowserStorageState(ctx context.Context, projectDir, stateFile string, raw []byte, savedAt time.Time) (bool, error) {
	if s == nil || !validBrowserStorageStateDirAndFile(projectDir, stateFile) {
		return false, fmt.Errorf("invalid browser storage state location")
	}
	if !s.browserStorageStateSharingEnabled() {
		return false, nil
	}
	backend := currentArchiveBackend()
	if backend.Backend == archiveBackendFilesystem && !s.browserStorageStateSharedFilesystemMirrorEnabled(backend) {
		return false, nil
	}
	// Session cookies leave this controller only encrypted.
	if s.browserStorageStateKeyWrapper() == nil {
		return false, errBrowserStorageStateSharingNeedsWrappingKey
	}
	payload, err := s.sealBrowserStorageStatePayload(ctx, projectDir, stateFile, raw, savedAt)
	if err != nil {
		return false, err
	}
	if !bytes.HasPrefix(payload, []byte(browserStorageStateEnvelopeHeader)) {
		return false, errBrowserStorageStateSharingNeedsWrappingKey
	}
	if backend.Backend != archiveBackendFilesystem {
		opCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		bucket, openErr := backend.openBucket(opCtx)
		if openErr != nil {
			return false, openErr
		}
		defer bucket.Close()
		key := joinArchiveURI(backend.Prefix, "browser-storage-states", "v1", projectDir, stateFile)
		opts := &blob.WriterOptions{ContentType: "application/octet-stream"}
		if !savedAt.IsZero() {
			opts.Metadata = map[string]string{"saved_at": savedAt.UTC().Format(time.RFC3339)}
		}
		if err := bucket.WriteAll(opCtx, key, payload, opts); err != nil {
			return false, err
		}
		s.pruneExpiredSharedBrowserStorageStates(opCtx, bucket, joinArchiveURI(backend.Prefix, "browser-storage-states", "v1", projectDir)+"/", key)
		return true, nil
	}
	mirrorPath := filepath.Join(backend.LocalRoot, "_browser_storage_states", projectDir, stateFile)
	if err := writeAtomicFileBytes(mirrorPath, payload, 0o600); err != nil {
		return false, err
	}
	if !savedAt.IsZero() {
		_ = os.Chtimes(mirrorPath, savedAt, savedAt)
	}
	s.pruneExpiredMirroredBrowserStorageStates(filepath.Dir(mirrorPath), mirrorPath)
	return true, nil
}

// pruneExpiredSharedBrowserStorageStates removes a project's expired shared
// login states. It runs only on the save path, never on a read: listing or
// loading a state does not change the shared store.
// sharedBrowserStorageStateObjectSealed reports whether a shared-store object
// starts with the sealed envelope header. Objects written unencrypted by
// earlier builds are never listed or imported, and the save path prunes them.
func sharedBrowserStorageStateObjectSealed(ctx context.Context, bucket *blob.Bucket, key string) bool {
	r, err := bucket.NewRangeReader(ctx, key, 0, int64(len(browserStorageStateEnvelopeHeader)), nil)
	if err != nil {
		return false
	}
	defer r.Close()
	head, err := io.ReadAll(r)
	return err == nil && bytes.Equal(head, []byte(browserStorageStateEnvelopeHeader))
}

// mirroredBrowserStorageStateFileSealed is sharedBrowserStorageStateObjectSealed
// for the filesystem mirror.
func mirroredBrowserStorageStateFileSealed(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	head := make([]byte, len(browserStorageStateEnvelopeHeader))
	if _, err := io.ReadFull(f, head); err != nil {
		return false
	}
	return bytes.Equal(head, []byte(browserStorageStateEnvelopeHeader))
}

func (s *Server) pruneExpiredSharedBrowserStorageStates(ctx context.Context, bucket *blob.Bucket, prefix, keep string) {
	retention := s.browserStorageStateRetention()
	if retention <= 0 || bucket == nil {
		return
	}
	cutoff := time.Now().Add(-retention)
	iter := bucket.List(&blob.ListOptions{Prefix: prefix})
	for {
		obj, err := iter.Next(ctx)
		if err != nil {
			return
		}
		if obj.Key == keep || !recordbridge.ValidBrowserStorageStateFileName(strings.TrimPrefix(obj.Key, prefix)) {
			continue
		}
		ts := obj.ModTime.UTC()
		if attrs, attrErr := bucket.Attributes(ctx, obj.Key); attrErr == nil {
			ts = browserStorageStateSavedAtFromAttrs(attrs)
		}
		if ts.IsZero() || ts.Before(cutoff) || !sharedBrowserStorageStateObjectSealed(ctx, bucket, obj.Key) {
			_ = bucket.Delete(ctx, obj.Key)
		}
	}
}

func (s *Server) pruneExpiredMirroredBrowserStorageStates(dir, keep string) {
	retention := s.browserStorageStateRetention()
	if retention <= 0 {
		return
	}
	cutoff := time.Now().Add(-retention)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, de := range entries {
		path := filepath.Join(dir, de.Name())
		if de.IsDir() || path == keep || !recordbridge.ValidBrowserStorageStateFileName(de.Name()) {
			continue
		}
		if info, infoErr := de.Info(); infoErr == nil && info.Mode().IsRegular() && (info.ModTime().IsZero() || info.ModTime().Before(cutoff) || !mirroredBrowserStorageStateFileSealed(path)) {
			_ = os.Remove(path)
		}
	}
}

type internalListBrowserStorageStatesRequest struct {
	ProjectDir string `json:"project_dir"`
}

type internalListBrowserStorageStatesResponse struct {
	Entries []recordbridge.BrowserStorageStateReplicatedEntry `json:"entries"`
}

type internalGetBrowserStorageStateRequest struct {
	ProjectDir string `json:"project_dir"`
	StateFile  string `json:"state_file"`
}

type internalGetBrowserStorageStateResponse struct {
	DataBase64 string    `json:"data_base64"`
	SavedAt    time.Time `json:"saved_at"`
}

type internalBrowserRecorderInstallResponse struct {
	Install   recordbridge.InstallSnapshot `json:"install"`
	Available bool                         `json:"available"`
}

func (s *Server) handleInternalListBrowserStorageStates(w http.ResponseWriter, r *http.Request) {
	var req internalListBrowserStorageStatesRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	projectDir := strings.TrimSpace(req.ProjectDir)
	if projectDir == "" || safeImportAssetSegment(projectDir) != projectDir {
		writeError(w, http.StatusBadRequest, "invalid project_dir")
		return
	}
	probe, err := resolveConfinedExportPath(exportBaseDir(), filepath.Join(browserStorageStateDir, projectDir), "probe.json")
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	dirPath := filepath.Dir(probe)
	retention := s.browserStorageStateRetention()
	cutoff := time.Now().Add(-retention)
	var out []recordbridge.BrowserStorageStateReplicatedEntry
	// Nothing is offered to peers unless it could be handed over sealed.
	dirEntries, readErr := os.ReadDir(dirPath)
	if readErr == nil && s.browserStorageStateSharingReady() {
		for _, de := range dirEntries {
			if de.IsDir() || !recordbridge.ValidBrowserStorageStateFileName(de.Name()) {
				continue
			}
			info, infoErr := de.Info()
			if infoErr != nil {
				continue
			}
			if retention > 0 && (info.ModTime().IsZero() || info.ModTime().Before(cutoff)) {
				// A peer read never deletes local files; retention
				// cleanup belongs to the controller that owns them.
				continue
			}
			out = append(out, recordbridge.BrowserStorageStateReplicatedEntry{
				FileName: de.Name(),
				SavedAt:  info.ModTime().UTC(),
			})
		}
	}
	writeJSON(w, http.StatusOK, internalListBrowserStorageStatesResponse{Entries: out})
}

func (s *Server) browserStorageStateRetention() time.Duration {
	if s != nil {
		if svc := s.recordingHTTPService(); svc != nil && svc.Retention > 0 {
			return svc.Retention
		}
	}
	return defaultBrowserRecordingRetention
}

func (s *Server) handleInternalGetBrowserStorageState(w http.ResponseWriter, r *http.Request) {
	var req internalGetBrowserStorageStateRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	if !validBrowserStorageStateDirAndFile(req.ProjectDir, req.StateFile) {
		writeError(w, http.StatusBadRequest, "invalid browser storage state reference")
		return
	}
	if !s.browserStorageStateSharingReady() {
		// Login states are handed to peers only sealed, and only when
		// sharing is on.
		writeError(w, http.StatusNotFound, "browser storage state not found")
		return
	}
	resolved, err := resolveConfinedExportPath(exportBaseDir(), filepath.Join(browserStorageStateDir, req.ProjectDir), req.StateFile)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	info, statErr := os.Stat(resolved)
	if statErr != nil || !info.Mode().IsRegular() {
		writeError(w, http.StatusNotFound, "browser storage state not found")
		return
	}
	retention := s.browserStorageStateRetention()
	if retention > 0 && (info.ModTime().IsZero() || info.ModTime().Before(time.Now().Add(-retention))) {
		writeError(w, http.StatusNotFound, "browser storage state not found")
		return
	}
	if info.Size() > maxBrowserStorageStateBytes {
		writeError(w, http.StatusBadGateway, "browser storage state exceeds size bounds")
		return
	}
	raw, _, readErr := readRegularFileBounded(resolved, maxBrowserStorageStateBytes)
	if readErr != nil {
		if strings.Contains(readErr.Error(), "exceeds size bounds") {
			writeError(w, http.StatusBadGateway, "browser storage state exceeds size bounds")
			return
		}
		writeError(w, http.StatusNotFound, "browser storage state not found")
		return
	}
	payload, sealErr := s.sealBrowserStorageStatePayload(r.Context(), req.ProjectDir, req.StateFile, raw, info.ModTime().UTC())
	if sealErr != nil {
		writeError(w, http.StatusInternalServerError, sealErr.Error())
		return
	}
	if !bytes.HasPrefix(payload, []byte(browserStorageStateEnvelopeHeader)) {
		writeError(w, http.StatusNotFound, "browser storage state not found")
		return
	}
	writeJSON(w, http.StatusOK, internalGetBrowserStorageStateResponse{
		DataBase64: base64.StdEncoding.EncodeToString(payload),
		SavedAt:    info.ModTime().UTC(),
	})
}

func readRegularFileBounded(path string, maxBytes int64) ([]byte, os.FileInfo, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, nil, fmt.Errorf("file is not a regular file")
	}
	if info.Size() > maxBytes {
		return nil, nil, fmt.Errorf("browser storage state exceeds size bounds")
	}
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, nil, fmt.Errorf("browser storage state exceeds size bounds")
	}
	return data, info, nil
}

func (s *Server) handleInternalBrowserRecorderInstall(w http.ResponseWriter, r *http.Request) {
	availability := s.browserRecordingAvailability()
	if !availability.Available {
		switch availability.Code {
		case browserRecordingUnavailableDisabled, browserRecordingUnavailableProductionDisabled:
			writeError(w, http.StatusForbidden, availability.Reason)
			return
		}
	}
	if s.browserInstall == nil || s.browserInstall.InstallState == nil {
		writeError(w, http.StatusServiceUnavailable, "browser install manager is unavailable")
		return
	}
	snap := s.browserInstall.InstallState.Start(func() error { return recbrowser.EnsureBrowsers() })
	writeJSON(w, http.StatusAccepted, internalBrowserRecorderInstallResponse{
		Install:   snap,
		Available: availability.Available,
	})
}

func (s *Server) handleInternalGetBrowserRecorderInstall(w http.ResponseWriter, r *http.Request) {
	if s.browserInstall == nil || s.browserInstall.InstallState == nil {
		writeJSON(w, http.StatusOK, internalBrowserRecorderInstallResponse{
			Install:   recordbridge.InstallSnapshot{Status: "idle"},
			Available: false,
		})
		return
	}
	writeJSON(w, http.StatusOK, internalBrowserRecorderInstallResponse{
		Install:   s.browserInstall.InstallState.Snapshot(),
		Available: s.browserRecordingAvailability().Available,
	})
}

func (s *Server) listSharedBrowserStorageStates(ctx context.Context, projectDir string, retention time.Duration) ([]recordbridge.BrowserStorageStateReplicatedEntry, error) {
	if s == nil || !s.browserStorageStateSharingReady() || projectDir == "" || safeImportAssetSegment(projectDir) != projectDir {
		return nil, nil
	}
	cutoff := time.Time{}
	if retention > 0 {
		cutoff = time.Now().Add(-retention)
	}
	byFile := make(map[string]time.Time)
	recordEntry := func(fileName string, savedAt time.Time) {
		if !recordbridge.ValidBrowserStorageStateFileName(fileName) {
			return
		}
		ts := savedAt.UTC()
		if !cutoff.IsZero() && (ts.IsZero() || ts.Before(cutoff)) {
			return
		}
		if existing, ok := byFile[fileName]; !ok || ts.After(existing) {
			byFile[fileName] = ts
		}
	}
	backend := currentArchiveBackend()
	if backend.Backend != archiveBackendFilesystem {
		opCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		if bucket, openErr := backend.openBucket(opCtx); openErr == nil {
			defer bucket.Close()
			prefix := joinArchiveURI(backend.Prefix, "browser-storage-states", "v1", projectDir) + "/"
			iter := bucket.List(&blob.ListOptions{Prefix: prefix})
			for {
				obj, iterErr := iter.Next(opCtx)
				if iterErr != nil {
					break
				}
				name := strings.TrimPrefix(obj.Key, prefix)
				if !recordbridge.ValidBrowserStorageStateFileName(name) {
					continue
				}
				ts := obj.ModTime.UTC()
				if attrs, attrErr := bucket.Attributes(opCtx, obj.Key); attrErr == nil {
					ts = browserStorageStateSavedAtFromAttrs(attrs)
				}
				// Expired and unsealed (legacy plaintext) objects are skipped
				// here and removed on the save path: a read never changes the
				// shared store.
				if !sharedBrowserStorageStateObjectSealed(opCtx, bucket, obj.Key) {
					continue
				}
				recordEntry(name, ts)
			}
		}
	} else if s.browserStorageStateSharedFilesystemMirrorEnabled(backend) {
		mirrorDir := filepath.Join(backend.LocalRoot, "_browser_storage_states", projectDir)
		if dirEntries, readErr := os.ReadDir(mirrorDir); readErr == nil {
			for _, de := range dirEntries {
				if de.IsDir() {
					continue
				}
				if info, infoErr := de.Info(); infoErr == nil {
					if !info.Mode().IsRegular() || !mirroredBrowserStorageStateFileSealed(filepath.Join(mirrorDir, de.Name())) {
						continue
					}
					recordEntry(de.Name(), info.ModTime().UTC())
				}
			}
		}
	}
	peerSlots := s.browserRecorderPeerSlots(ctx, true)
	if len(peerSlots) > 0 && s.runner != nil {
		caller := s.runner.peerCommandCaller
		if caller == nil {
			caller = s.postInternalPeerCommand
		}
		fanoutCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		now := time.Now()
		perSlot := make([][]recordbridge.BrowserStorageStateReplicatedEntry, len(peerSlots))
		var wg sync.WaitGroup
		for i, slot := range peerSlots {
			target, ok := s.resolveSlotOwner(fanoutCtx, slot, false)
			if ok && !target.Local && !target.Unavailable && target.PeerAddr != "" && s.isPeerMarkedUnreachable(target.ControllerID, target.PeerAddr, now) {
				continue
			}
			wg.Add(1)
			go func(idx, targetSlot int) {
				defer wg.Done()
				var resp internalListBrowserStorageStatesResponse
				status, err := caller(fanoutCtx, targetSlot, "list-browser-storage-states", internalListBrowserStorageStatesRequest{ProjectDir: projectDir}, &resp, peerListBrowserRecordingsMaxRespBytes)
				if err == nil && status == http.StatusOK {
					perSlot[idx] = resp.Entries
				}
			}(i, slot)
		}
		wg.Wait()
		for _, batch := range perSlot {
			for _, entry := range batch {
				recordEntry(entry.FileName, entry.SavedAt)
			}
		}
	}
	out := make([]recordbridge.BrowserStorageStateReplicatedEntry, 0, len(byFile))
	for name, ts := range byFile {
		out = append(out, recordbridge.BrowserStorageStateReplicatedEntry{FileName: name, SavedAt: ts})
	}
	return out, nil
}

func (s *Server) materializeBrowserStorageState(ctx context.Context, projectDir, stateFile, destPath string, retention time.Duration) error {
	if s == nil || !validBrowserStorageStateDirAndFile(projectDir, stateFile) || strings.TrimSpace(destPath) == "" {
		return fmt.Errorf("invalid browser storage state target")
	}
	// Shared login states are only accepted sealed, so without a wrapping
	// key there is nothing this controller may import.
	if !s.browserStorageStateSharingReady() {
		return os.ErrNotExist
	}
	cutoff := time.Time{}
	if retention > 0 {
		cutoff = time.Now().Add(-retention)
	}
	var (
		raw     []byte
		savedAt time.Time
		found   bool
	)
	backend := currentArchiveBackend()
	if backend.Backend != archiveBackendFilesystem {
		opCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		if bucket, openErr := backend.openBucket(opCtx); openErr == nil {
			defer bucket.Close()
			key := joinArchiveURI(backend.Prefix, "browser-storage-states", "v1", projectDir, stateFile)
			if attrs, attrErr := bucket.Attributes(opCtx, key); attrErr == nil {
				savedAt = browserStorageStateSavedAtFromAttrs(attrs)
				if !cutoff.IsZero() && (savedAt.IsZero() || savedAt.Before(cutoff)) {
					return os.ErrNotExist
				}
				if attrs.Size > maxBrowserStorageStateEnvelopeBytes {
					return fmt.Errorf("browser storage state payload exceeds bounds")
				}
				if r, readErr := bucket.NewReader(opCtx, key, nil); readErr == nil {
					data, copyErr := io.ReadAll(io.LimitReader(r, maxBrowserStorageStateEnvelopeBytes+1))
					closeErr := r.Close()
					if copyErr == nil && closeErr == nil {
						plain, envSavedAt, openPayloadErr := s.openBrowserStorageStatePayload(opCtx, projectDir, stateFile, data)
						if openPayloadErr != nil {
							slog.Warn("failed to decrypt or decode shared browser storage state", "project_dir", projectDir, "state_file", stateFile, "error", openPayloadErr)
							return openPayloadErr
						}
						if !envSavedAt.IsZero() && (savedAt.IsZero() || envSavedAt.Before(savedAt)) {
							savedAt = envSavedAt
						}
						if !cutoff.IsZero() && (savedAt.IsZero() || savedAt.Before(cutoff)) {
							return os.ErrNotExist
						}
						raw = plain
						found = true
					}
				}
			}
		}
	} else if s.browserStorageStateSharedFilesystemMirrorEnabled(backend) {
		mirrorPath := filepath.Join(backend.LocalRoot, "_browser_storage_states", projectDir, stateFile)
		if info, statErr := os.Stat(mirrorPath); statErr == nil && info.Mode().IsRegular() {
			savedAt = info.ModTime().UTC()
			if !cutoff.IsZero() && (savedAt.IsZero() || savedAt.Before(cutoff)) {
				return os.ErrNotExist
			}
			if data, _, readErr := readRegularFileBounded(mirrorPath, maxBrowserStorageStateEnvelopeBytes); readErr == nil {
				plain, envSavedAt, openPayloadErr := s.openBrowserStorageStatePayload(ctx, projectDir, stateFile, data)
				if openPayloadErr != nil {
					slog.Warn("failed to decrypt or decode mirrored browser storage state", "project_dir", projectDir, "state_file", stateFile, "error", openPayloadErr)
					return openPayloadErr
				}
				if !envSavedAt.IsZero() && (savedAt.IsZero() || envSavedAt.Before(savedAt)) {
					savedAt = envSavedAt
				}
				if !cutoff.IsZero() && (savedAt.IsZero() || savedAt.Before(cutoff)) {
					return os.ErrNotExist
				}
				raw = plain
				found = true
			} else if strings.Contains(readErr.Error(), "exceeds") {
				return readErr
			}
		}
	}
	if !found {
		peerSlots := s.browserRecorderPeerSlots(ctx, true)
		if len(peerSlots) > 0 && s.runner != nil {
			caller := s.runner.peerCommandCaller
			if caller == nil {
				caller = s.postInternalPeerCommand
			}
			fanoutCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
			defer cancel()
			now := time.Now()
			type peerStorageStateResult struct {
				raw     []byte
				savedAt time.Time
			}
			resCh := make(chan peerStorageStateResult, len(peerSlots))
			var wg sync.WaitGroup
			for _, slot := range peerSlots {
				slot := slot
				target, ok := s.resolveSlotOwner(fanoutCtx, slot, false)
				if ok && !target.Local && !target.Unavailable && target.PeerAddr != "" && s.isPeerMarkedUnreachable(target.ControllerID, target.PeerAddr, now) {
					continue
				}
				wg.Add(1)
				go func() {
					defer wg.Done()
					var resp internalGetBrowserStorageStateResponse
					status, err := caller(fanoutCtx, slot, "get-browser-storage-state", internalGetBrowserStorageStateRequest{
						ProjectDir: projectDir,
						StateFile:  stateFile,
					}, &resp, maxBrowserStorageStatePeerResponseBytes)
					if err != nil || status != http.StatusOK || strings.TrimSpace(resp.DataBase64) == "" {
						return
					}
					decoded, decErr := base64.StdEncoding.DecodeString(resp.DataBase64)
					if decErr != nil || len(decoded) > maxBrowserStorageStateEnvelopeBytes {
						return
					}
					// Peers hand login states over sealed only.
					if !bytes.HasPrefix(decoded, []byte(browserStorageStateEnvelopeHeader)) {
						return
					}
					plain, envSavedAt, openErr := s.openBrowserStorageStatePayload(fanoutCtx, projectDir, stateFile, decoded)
					if openErr != nil {
						return
					}
					peerSavedAt := resp.SavedAt.UTC()
					if !envSavedAt.IsZero() && (peerSavedAt.IsZero() || envSavedAt.Before(peerSavedAt)) {
						peerSavedAt = envSavedAt
					}
					if !cutoff.IsZero() && (peerSavedAt.IsZero() || peerSavedAt.Before(cutoff)) {
						return
					}
					select {
					case resCh <- peerStorageStateResult{raw: plain, savedAt: peerSavedAt}:
					default:
					}
				}()
			}
			go func() {
				wg.Wait()
				close(resCh)
			}()
			if res, ok := <-resCh; ok {
				raw = res.raw
				savedAt = res.savedAt
				found = true
				cancel()
			}
			wg.Wait()
		}
	}
	if !found {
		return os.ErrNotExist
	}
	if !cutoff.IsZero() && (savedAt.IsZero() || savedAt.Before(cutoff)) {
		return os.ErrNotExist
	}
	if err := writeAtomicFileBytes(destPath, raw, 0o600); err != nil {
		return err
	}
	if !savedAt.IsZero() {
		_ = os.Chtimes(destPath, savedAt, savedAt)
	}
	return nil
}

func browserStorageStateSavedAtFromAttrs(attrs *blob.Attributes) time.Time {
	if attrs == nil {
		return time.Time{}
	}
	if raw := strings.TrimSpace(attrs.Metadata["saved_at"]); raw != "" {
		if parsed, err := time.Parse(time.RFC3339, raw); err == nil {
			return parsed.UTC()
		}
	}
	return attrs.ModTime.UTC()
}

func (s *Server) startPeerBrowserRecorderInstall(ctx context.Context) {
	peerSlots := s.browserRecorderPeerSlots(ctx, true)
	if len(peerSlots) == 0 || s == nil || s.runner == nil {
		return
	}
	caller := s.runner.peerCommandCaller
	if caller == nil {
		caller = s.postInternalPeerCommand
	}
	fanoutCtx, cancel := context.WithTimeout(ctx, browserRecorderPeerFanoutTimeout)
	defer cancel()
	now := time.Now()
	var wg sync.WaitGroup
	for _, slot := range peerSlots {
		target, ok := s.resolveSlotOwner(fanoutCtx, slot, false)
		if ok && !target.Local && !target.Unavailable && target.PeerAddr != "" && s.isPeerMarkedUnreachable(target.ControllerID, target.PeerAddr, now) {
			continue
		}
		wg.Add(1)
		go func(targetSlot int) {
			defer wg.Done()
			var resp internalBrowserRecorderInstallResponse
			_, _ = caller(fanoutCtx, targetSlot, "browser-recorder-install", struct{}{}, &resp, 64*1024)
		}(slot)
	}
	wg.Wait()
}

// recorderFanoutFailures turns the slots of a recorder fan-out that did not
// answer into failure entries. Both recorder fan-outs ask only slots that a
// live instance row or a held lease lists (or whose lease could not be read),
// so each slot asked has, or may have, a holder and any miss counts.
func recorderFanoutFailures(slots []int, failed []bool, controllers []string) []recordbridge.PeerControllerFailure {
	var failures []recordbridge.PeerControllerFailure
	for i, miss := range failed {
		if miss {
			failures = append(failures, recordbridge.PeerControllerFailure{Slot: slots[i], ControllerID: controllers[i]})
		}
	}
	return failures
}

func (s *Server) aggregateBrowserRecorderInstall(ctx context.Context, local recordbridge.InstallSnapshot) recordbridge.InstallSnapshot {
	snapshot, _ := s.aggregateBrowserRecorderInstallDetailed(ctx, local)
	return snapshot
}

// aggregateBrowserRecorderInstallDetailed also names the peer controllers
// whose install state could not be read (SO-72).
func (s *Server) aggregateBrowserRecorderInstallDetailed(ctx context.Context, local recordbridge.InstallSnapshot) (recordbridge.InstallSnapshot, []recordbridge.PeerControllerFailure) {
	// One deadline covers the slot scan and the calls.
	fanoutCtx, cancel := context.WithTimeout(ctx, browserRecorderPeerFanoutTimeout)
	defer cancel()
	scan := s.browserRecorderPeerSlotsDetailed(fanoutCtx, true)
	peerSlots := scan.slots
	if len(peerSlots) == 0 || s == nil || s.runner == nil {
		return local, scan.failures()
	}
	caller := s.runner.peerCommandCaller
	if caller == nil {
		caller = s.postInternalPeerCommand
	}
	now := time.Now()
	perSlot := make([]*internalBrowserRecorderInstallResponse, len(peerSlots))
	slotFailed := make([]bool, len(peerSlots))
	slotController := make([]string, len(peerSlots))
	var wg sync.WaitGroup
	for i, slot := range peerSlots {
		target, ok := s.resolveSlotOwner(fanoutCtx, slot, false)
		slotController[i] = scan.instanceIDs[slot]
		if ok && target.ControllerID != "" {
			slotController[i] = target.ControllerID
		}
		if ok && !target.Local && !target.Unavailable && target.PeerAddr != "" && s.isPeerMarkedUnreachable(target.ControllerID, target.PeerAddr, now) {
			slotFailed[i] = true
			continue
		}
		wg.Add(1)
		go func(idx, targetSlot int) {
			defer wg.Done()
			var resp internalBrowserRecorderInstallResponse
			status, err := caller(fanoutCtx, targetSlot, "get-browser-recorder-install", struct{}{}, &resp, 64*1024)
			if err == nil && status == http.StatusOK {
				perSlot[idx] = &resp
				return
			}
			slotFailed[idx] = true
		}(i, slot)
	}
	wg.Wait()
	failures := scan.failures()
	failures = append(failures, recorderFanoutFailures(peerSlots, slotFailed, slotController)...)

	hasInstalling := local.Status == "installing"
	var firstFailure *recordbridge.InstallSnapshot
	if local.Status == "failed" {
		cp := local
		firstFailure = &cp
	}
	hasIdleUnavailablePeer := local.Status == "idle" && !s.browserRecordingAvailability().Available
	for _, peer := range perSlot {
		if peer == nil {
			continue
		}
		switch peer.Install.Status {
		case "installing":
			hasInstalling = true
		case "failed":
			if firstFailure == nil {
				cp := peer.Install
				firstFailure = &cp
			}
		case "idle":
			if !peer.Available {
				hasIdleUnavailablePeer = true
			}
		}
	}
	if hasInstalling {
		return recordbridge.InstallSnapshot{Status: "installing"}, failures
	}
	if firstFailure != nil {
		return *firstFailure, failures
	}
	if local.Status == "installed" && hasIdleUnavailablePeer {
		return recordbridge.InstallSnapshot{Status: "idle"}, failures
	}
	return local, failures
}
