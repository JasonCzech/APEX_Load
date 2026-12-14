package recordbridge

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/jasonczech/apexload/pkg/protocol/browsercontract"
	recbrowser "github.com/jasonczech/apexload/pkg/recorder/browser"
	"github.com/jasonczech/apexload/pkg/scrub"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

const browserStorageStateDir = "browser-recorder-state"
const browserStorageStateFileSuffix = "-state.json"

var browserStorageStateIDSuffix = regexp.MustCompile(`-[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
var browserNavigationErrorCode = regexp.MustCompile(`net::(ERR_[A-Z_]+)`)

type browserStorageStateSummary struct {
	Path        string     `json:"path"`
	Name        string     `json:"name"`
	RecordingID string     `json:"recording_id,omitempty"`
	SavedAt     time.Time  `json:"saved_at"`
	ExpiresAt   *time.Time `json:"expires_at,omitempty"`
}
type BrowserRecordingBridgeConnectionSeed struct {
	Origin           string `json:"origin"`
	Token            string `json:"token"`
	SessionID        string `json:"session_id"`
	PairedOrigin     string `json:"paired_origin,omitempty"`
	PairedAt         string `json:"paired_at,omitempty"`
	PairingExpiresAt string `json:"pairing_expires_at,omitempty"`
	SessionExpiresAt string `json:"session_expires_at,omitempty"`
}
type browserRecordingControlPanelRequest struct {
	URL              string                                `json:"url"`
	BridgeConnection *BrowserRecordingBridgeConnectionSeed `json:"bridge_connection,omitempty"`
}

func isCanonicalBrowserStorageStateProjectSlug(projectID string) bool {
	if projectID == "" {
		return false
	}
	for i := 0; i < len(projectID); i++ {
		c := projectID[i]
		if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-') {
			return false
		}
	}
	return sanitizeDownloadName(projectID) == projectID
}

func browserStorageStateProjectDir(projectID string) string {
	norm := normalizeProjectID(projectID)
	if norm == "" {
		return "unassigned"
	}
	if isCanonicalBrowserStorageStateProjectSlug(norm) {
		return norm
	}
	slug := sanitizeDownloadName(norm)
	if slug == "" {
		slug = "proj"
	}
	sum := sha256.Sum256([]byte(norm))
	return slug + "_" + hex.EncodeToString(sum[:8])
}

// legacyStorageStateDirName is the directory segment releases before the
// hashed form used for a project ID. Distinct IDs can share it (Team_Alpha and
// team_alpha both map to team-alpha).
func legacyStorageStateDirName(projectID string) string {
	dir := sanitizeDownloadName(normalizeProjectID(projectID))
	if dir == "" {
		dir = "unassigned"
	}
	return dir
}

// legacyStorageStateProjectDir is the pre-hash directory of a project ID
// outside [a-z0-9-]. Login states saved there stay listable and reusable in
// place; new saves go to the current directory. It returns "" when the two
// names are the same, when projects cannot be listed, and when any other
// existing project maps to that name (as its legacy or its current
// directory), so a state is never read across projects.
func (s *Service) legacyStorageStateProjectDir(ctx context.Context, projectID string) string {
	dir := legacyStorageStateDirName(projectID)
	if dir == browserStorageStateProjectDir(projectID) || s == nil || s.ListProjectIDs == nil {
		return ""
	}
	projectIDs, err := s.ListProjectIDs(ctx)
	if err != nil {
		return ""
	}
	for _, other := range projectIDs {
		if other == projectID {
			continue
		}
		if legacyStorageStateDirName(other) == dir || browserStorageStateProjectDir(other) == dir {
			return ""
		}
	}
	return dir
}

func writeAtomicStorageStateFile(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".storage-state-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

// ValidBrowserStorageStateFileName validates that name is a confined
// saved Playwright login-state filename ending in -state.json.
func ValidBrowserStorageStateFileName(name string) bool {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" || strings.ContainsAny(trimmed, "/\\") || trimmed == "." || trimmed == ".." || !strings.HasSuffix(trimmed, browserStorageStateFileSuffix) {
		return false
	}
	return true
}

func confineStorageStatePath(raw, projectID string) (string, error) {
	return (*Service)(nil).confineStorageStatePathContext(context.Background(), raw, projectID)
}

func (s *Service) confineStorageStatePathContext(ctx context.Context, raw, projectID string) (string, error) {
	cleaned := strings.ReplaceAll(strings.TrimSpace(raw), "\\", "/")
	if cleaned == "" || strings.HasPrefix(cleaned, "/") || filepath.IsAbs(cleaned) {
		return "", fmt.Errorf("storage_state_path is not allowed: absolute paths are not permitted")
	}
	cleaned = strings.Trim(cleaned, "/")
	cleaned = strings.TrimPrefix(cleaned, browserStorageStateDir+"/")
	for _, part := range strings.Split(cleaned, "/") {
		if part == "" || part == "." || part == ".." {
			return "", fmt.Errorf("storage_state_path is not allowed: path traversal is not permitted")
		}
	}
	// Reject a storage state belonging to a different project (the path is
	// project-scoped as browserStorageStateDir/<project>/<file>).
	if segments := strings.Split(cleaned, "/"); len(segments) < 2 || (segments[0] != browserStorageStateProjectDir(projectID) && (len(segments) != 2 || segments[0] != s.legacyStorageStateProjectDir(ctx, projectID))) {
		return "", fmt.Errorf("storage_state_path is not allowed: it must belong to this recording's project")
	}
	dir, file := filepathSplitForward(cleaned)
	resolved, err := resolveConfinedExportPath(exportBaseDir(), filepath.Join(browserStorageStateDir, dir), file)
	if err != nil {
		return "", fmt.Errorf("storage_state_path is not allowed: %w", err)
	}
	statInfo, statErr := os.Stat(resolved)
	if statErr == nil && s != nil && s.retention() > 0 && (statInfo.ModTime().IsZero() || statInfo.ModTime().Before(time.Now().Add(-s.retention()))) {
		_ = os.Remove(resolved)
		statErr = os.ErrNotExist
	}
	if statErr != nil {
		if errors.Is(statErr, os.ErrNotExist) && s != nil && s.MaterializeBrowserStorageState != nil && ValidBrowserStorageStateFileName(file) && dir == browserStorageStateProjectDir(projectID) {
			if matErr := s.MaterializeBrowserStorageState(ctx, dir, file, resolved, s.retention()); matErr == nil {
				if reInfo, reStatErr := os.Stat(resolved); reStatErr == nil {
					if s.retention() <= 0 || (!reInfo.ModTime().IsZero() && !reInfo.ModTime().Before(time.Now().Add(-s.retention()))) {
						return resolved, nil
					}
					_ = os.Remove(resolved)
				}
			}
		}
		return "", fmt.Errorf("storage_state_path %q not found under the export directory", raw)
	}
	return resolved, nil
}

func filepathSplitForward(p string) (dir, file string) {
	p = filepath.ToSlash(p)
	idx := strings.LastIndex(p, "/")
	if idx < 0 {
		return "", p
	}
	return p[:idx], p[idx+1:]
}

func browserStorageStateExportLocation(info *BrowserRecordingSession) (relativePath, stateFile string) {
	projectDir := browserStorageStateProjectDir(info.ProjectID)
	filename := sanitizeDownloadName(info.Name)
	if filename == "" {
		filename = "browser-recording"
	}
	if sessionID := sanitizeDownloadName(info.ID); sessionID != "" {
		filename += "-" + sessionID
	}
	stateFile = filename + browserStorageStateFileSuffix
	relativePath = filepath.ToSlash(filepath.Join(browserStorageStateDir, projectDir, stateFile))
	return relativePath, stateFile
}

func (s *Service) HandleListBrowserRecordingStorageStates(w http.ResponseWriter, r *http.Request) {
	projectID := s.authorizedProject(r, strings.TrimSpace(r.URL.Query().Get("project_id")))
	now := time.Now()
	pruneBrowserStorageStateExports(now, s.retention())
	projectDir := browserStorageStateProjectDir(projectID)
	states := []browserStorageStateSummary{}
	// The directory a save writes into (handleExportBrowserRecordingStorageState).
	probe, err := resolveConfinedExportPath(exportBaseDir(), filepath.Join(browserStorageStateDir, projectDir), "probe.json")
	if err != nil {
		s.writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	entries, err := os.ReadDir(filepath.Dir(probe))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		s.writeError(w, http.StatusInternalServerError, "list saved login states: "+err.Error())
		return
	}
	// Name each state by the recording it came from while that recording is kept.
	recordings := map[string]*BrowserRecordingSession{}
	if s.ListPeerBrowserRecordings != nil {
		for _, session := range s.ListPeerBrowserRecordings(r.Context(), projectID) {
			if session != nil {
				if key := sanitizeDownloadName(session.ID); key != "" {
					recordings[key] = session
				}
			}
		}
	}
	for _, session := range s.Recording.List(projectID) {
		if session != nil {
			recordings[sanitizeDownloadName(session.ID)] = session
		}
	}
	byFile := make(map[string]time.Time)
	// fileDir names the directory of a state found only in the legacy one.
	fileDir := make(map[string]string)
	if legacyDir := s.legacyStorageStateProjectDir(r.Context(), projectID); legacyDir != "" {
		if legacyProbe, legacyErr := resolveConfinedExportPath(exportBaseDir(), filepath.Join(browserStorageStateDir, legacyDir), "probe.json"); legacyErr == nil {
			legacyEntries, _ := os.ReadDir(filepath.Dir(legacyProbe))
			for _, entry := range legacyEntries {
				if entry.IsDir() || !ValidBrowserStorageStateFileName(entry.Name()) {
					continue
				}
				if info, infoErr := entry.Info(); infoErr == nil {
					byFile[entry.Name()] = info.ModTime().UTC()
					fileDir[entry.Name()] = legacyDir
				}
			}
		}
	}
	for _, entry := range entries {
		if entry.IsDir() || !ValidBrowserStorageStateFileName(entry.Name()) {
			continue
		}
		info, infoErr := entry.Info()
		if infoErr != nil {
			continue
		}
		byFile[entry.Name()] = info.ModTime().UTC()
		delete(fileDir, entry.Name())
	}
	if s.ListSharedBrowserStorageStates != nil {
		if sharedEntries, sharedErr := s.ListSharedBrowserStorageStates(r.Context(), projectDir, s.retention()); sharedErr == nil {
			cutoff := time.Time{}
			if s.retention() > 0 {
				cutoff = now.Add(-s.retention())
			}
			for _, shared := range sharedEntries {
				if !ValidBrowserStorageStateFileName(shared.FileName) {
					continue
				}
				savedAt := shared.SavedAt.UTC()
				if !cutoff.IsZero() && (savedAt.IsZero() || savedAt.Before(cutoff)) {
					continue
				}
				if existing, ok := byFile[shared.FileName]; !ok || savedAt.After(existing) {
					byFile[shared.FileName] = savedAt
					delete(fileDir, shared.FileName)
				}
			}
		}
	}
	for fileName, savedAt := range byFile {
		stem := strings.TrimSuffix(fileName, browserStorageStateFileSuffix)
		dir := projectDir
		if legacyDir, ok := fileDir[fileName]; ok {
			dir = legacyDir
		}
		state := browserStorageStateSummary{Path: dir + "/" + fileName, Name: stem, SavedAt: savedAt}
		if name := browserStorageStateIDSuffix.ReplaceAllString(stem, ""); name != "" {
			state.Name = name
		}
		if s.retention() > 0 {
			expires := savedAt.Add(s.retention()).UTC()
			state.ExpiresAt = &expires
		}
		for id, session := range recordings {
			if id != "" && strings.HasSuffix(stem, "-"+id) {
				state.RecordingID = session.ID
				if name := strings.TrimSpace(session.Name); name != "" {
					state.Name = name
				}
				break
			}
		}
		states = append(states, state)
	}
	sort.SliceStable(states, func(i, j int) bool {
		if !states[i].SavedAt.Equal(states[j].SavedAt) {
			return states[i].SavedAt.After(states[j].SavedAt)
		}
		return states[i].Path < states[j].Path
	})
	writeJSON(w, http.StatusOK, map[string]any{"states": states, "count": len(states)})
}

func pruneBrowserStorageStateExports(now time.Time, retention time.Duration) {
	if retention <= 0 {
		return
	}
	root := filepath.Join(exportBaseDir(), browserStorageStateDir)
	cutoff := now.Add(-retention)
	_ = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || filepath.Ext(d.Name()) != ".json" {
			return nil //nolint:nilerr // a best-effort prune skips entries it cannot read
		}
		info, statErr := d.Info()
		if statErr != nil {
			return nil //nolint:nilerr // a best-effort prune skips entries it cannot read
		}
		if info.ModTime().IsZero() || info.ModTime().Before(cutoff) {
			_ = os.Remove(path)
		}
		return nil
	})
}

func scrubBrowserStorageState(data []byte) ([]byte, error) {
	var doc any
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, err
	}
	scrubBrowserStorageStateNode(doc, "")
	return json.Marshal(doc)
}

func scrubBrowserStorageStateNode(node any, parentKey string) {
	switch typed := node.(type) {
	case []any:
		for _, item := range typed {
			scrubBrowserStorageStateNode(item, parentKey)
		}
	case map[string]any:
		if value, ok := typed["value"].(string); ok {
			name, _ := typed["name"].(string)
			switch {
			case parentKey == "cookies":
				typed["value"] = scrub.Redacted
			case browserStorageStateSensitiveName(name):
				typed["value"] = scrub.Redacted
			default:
				typed["value"] = scrub.Value(value, scrub.Policy{})
			}
		}
		for key, value := range typed {
			if text, ok := value.(string); ok {
				if browserStorageStateSensitiveName(key) {
					typed[key] = scrub.Redacted
				} else {
					typed[key] = scrub.Value(text, scrub.Policy{})
				}
				continue
			}
			scrubBrowserStorageStateNode(value, key)
		}
	}
}

func browserStorageStateSensitiveName(name string) bool {
	normalized := strings.ToLower(strings.TrimSpace(name))
	normalized = strings.NewReplacer("-", "_", " ", "_").Replace(normalized)
	if normalized == "" {
		return false
	}
	for _, marker := range []string{
		"authorization", "password", "passwd", "secret", "token", "access_token",
		"refresh_token", "id_token", "api_key", "apikey", "session", "session_id",
		"sessionid", "auth", "csrf", "xsrf", "client_secret", "private_key",
		"jwt", "bearer", "cookie",
	} {
		if normalized == marker || strings.Contains(normalized, marker) {
			return true
		}
	}
	return false
}

func validateBrowserRecordingStartURL(raw string) error {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed.Host == "" {
		return fmt.Errorf("start_url must be an absolute http(s) URL")
	}
	switch strings.ToLower(parsed.Scheme) {
	case "http", "https":
		return nil
	default:
		return fmt.Errorf("start_url scheme %q is not allowed; use http or https", parsed.Scheme)
	}
}

func (s *Service) HandleStartBrowserRecording(w http.ResponseWriter, r *http.Request) {
	if s.Conversion.RequireExecutionLeader != nil && !s.Conversion.RequireExecutionLeader(w) {
		return
	}
	s.extendWriteDeadline(w)
	availability := s.availability()
	if !availability.Available {
		s.writeError(w, http.StatusServiceUnavailable, availability.Reason)
		return
	}

	var req BrowserRecordingStartRequest
	if !s.decodeJSONBody(w, r, &req) {
		return
	}
	if err := validateBrowserRecordingStartURL(req.StartURL); err != nil {
		s.writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if !ValidBrowserRecordingQUICMode(req.QUICMode) {
		s.writeError(w, http.StatusBadRequest, "quic_mode must be auto or off")
		return
	}
	// A storage-state path is a server-side file Playwright will read; confine
	// it to the export directory so a client cannot point it at arbitrary host
	// files (path traversal / absolute paths).
	if strings.TrimSpace(req.StorageStatePath) != "" {
		confined, err := s.confineStorageStatePathContext(r.Context(), req.StorageStatePath, req.ProjectID)
		if err != nil {
			s.writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		req.StorageStatePath = confined
	}

	if s.BrowserHARArtifactDir != nil && s.Recording != nil {
		s.Recording.SetHARArtifactDir(s.BrowserHARArtifactDir())
	}
	executionCtx, releaseExecutionCtx := s.executionContext()
	req.ExecutionContext = executionCtx
	req.ReleaseExecutionContext = releaseExecutionCtx
	session, err := s.Recording.Start(req)
	if err != nil {
		releaseExecutionCtx()
		if errors.Is(err, ErrBrowserRecordingActive) {
			s.writeError(w, http.StatusConflict, err.Error())
			return
		}
		if s.Conversion.WriteSessionReservationError != nil && s.Conversion.WriteSessionReservationError(w, err) {
			return
		}
		if availability, ok := browserRecordingAvailabilityFromStartError(err); ok {
			ref := s.logServerError(w, http.StatusServiceUnavailable, err, "code", availability.Code)
			writeJSON(w, http.StatusServiceUnavailable, map[string]any{
				"error":        availability.Reason,
				"availability": availability,
				"ref":          ref,
			})
			return
		}
		if reason, ok := browserRecordingNavigationFailure(err, req.StartURL); ok {
			s.writeError(w, http.StatusUnprocessableEntity, reason)
			return
		}
		s.writeError(w, http.StatusInternalServerError, "failed to start browser recording: "+err.Error())
		return
	}

	s.audit(r, "browser_recording.start", "success", "browser_recording", session.ID, session.ProjectID,
		map[string]any{"name": session.Name, "start_url": scrub.ValueURL(session.StartURL, scrub.Policy{}), "capture_har": session.CaptureHAR})
	writeJSON(w, http.StatusCreated, map[string]any{"session": s.sanitizeBrowserRecordingSessionIfNeeded(r, session)})
}

func (s *Service) HandleGetBrowserRecording(w http.ResponseWriter, r *http.Request) {
	session, ok := s.Recording.Get(r.PathValue("id"))
	if !ok {
		s.writeError(w, http.StatusNotFound, "browser recording session not found")
		return
	}
	raw := rawRecordingExportRequested(r)
	if raw && !s.canExportRaw(r, session.ProjectID) {
		s.audit(r, "browser_recording.read_raw", "denied", "browser_recording", session.ID, session.ProjectID, map[string]any{"reason": "insufficient_role"})
		s.writeError(w, http.StatusForbidden, "raw browser recording view requires editor, project_admin, or system_admin access")
		return
	}
	scrubRequested := strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("scrub")), "true")
	if scrubRequested || (!raw && (session.ScrubSensitive || !s.canExportRaw(r, session.ProjectID))) {
		session = SanitizeBrowserRecordingSessionForResponse(session)
		w.Header().Set("X-APEXLoad-Sensitivity", scrub.SensitivityScrubbed)
	} else {
		w.Header().Set("X-APEXLoad-Sensitivity", scrub.SensitivityRaw)
	}
	writeJSON(w, http.StatusOK, map[string]any{"session": session})
}

func (s *Service) HandleListBrowserRecordings(w http.ResponseWriter, r *http.Request) {
	projectID := s.authorizedProject(r, strings.TrimSpace(r.URL.Query().Get("project_id")))
	sessions := s.Recording.List(projectID)
	var peerFailures []PeerControllerFailure
	if s.ListPeerBrowserRecordingsDetailed != nil || s.ListPeerBrowserRecordings != nil {
		var peerSessions []*BrowserRecordingSession
		if s.ListPeerBrowserRecordingsDetailed != nil {
			peerSessions, peerFailures = s.ListPeerBrowserRecordingsDetailed(r.Context(), projectID)
		} else {
			peerSessions = s.ListPeerBrowserRecordings(r.Context(), projectID)
		}
		if len(peerSessions) > 0 {
			seen := make(map[string]struct{}, len(sessions))
			for _, sess := range sessions {
				if sess != nil && sess.ID != "" {
					seen[sess.ID] = struct{}{}
				}
			}
			for _, sess := range peerSessions {
				if sess == nil || sess.ID == "" {
					continue
				}
				if projectID != "" && normalizeProjectID(sess.ProjectID) != normalizeProjectID(projectID) {
					continue
				}
				if _, dup := seen[sess.ID]; dup {
					continue
				}
				seen[sess.ID] = struct{}{}
				sessions = append(sessions, sess)
			}
			sort.SliceStable(sessions, func(i, j int) bool {
				return sessions[i].StartedAt.After(sessions[j].StartedAt)
			})
		}
	}
	for index := range sessions {
		sessions[index] = s.sanitizeBrowserRecordingSessionIfNeeded(r, sessions[index])
	}
	resp := map[string]any{"sessions": sessions, "count": len(sessions)}
	if len(peerFailures) > 0 {
		// Recordings hosted on these controllers are missing from the list.
		resp["partial"] = true
		resp["failed_controllers"] = RedactPeerControllerFailures(peerFailures, s.ShowPeerControllerIDs != nil && s.ShowPeerControllerIDs(r))
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Service) sanitizeBrowserRecordingSessionIfNeeded(r *http.Request, session *BrowserRecordingSession) *BrowserRecordingSession {
	if session == nil {
		return nil
	}
	raw := r != nil && rawRecordingExportRequested(r)
	scrubRequested := r != nil && strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("scrub")), "true")
	canExport := r == nil || s.canExportRaw(r, session.ProjectID)
	if !canExport || scrubRequested || (!raw && session.ScrubSensitive) {
		return SanitizeBrowserRecordingSessionForResponse(session)
	}
	return session
}

func (s *Service) HandleDeleteBrowserRecording(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	session, ok, err := s.Recording.Delete(id)
	if !ok {
		s.writeError(w, http.StatusNotFound, "browser recording session not found")
		return
	}
	if err != nil {
		s.writeError(w, http.StatusConflict, err.Error())
		return
	}
	s.audit(r, "browser_recording.delete", "success", "browser_recording", session.ID, session.ProjectID,
		map[string]any{"status": session.Status, "step_count": session.StepCount})
	writeJSON(w, http.StatusOK, map[string]any{"deleted": id, "session": s.sanitizeBrowserRecordingSessionIfNeeded(r, session)})
}

func (s *Service) HandleStopBrowserRecording(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	session, ok := s.Recording.Stop(id)
	if !ok {
		s.writeError(w, http.StatusNotFound, "browser recording session not found")
		return
	}
	s.audit(r, "browser_recording.stop", "success", "browser_recording", session.ID, session.ProjectID,
		map[string]any{"stop_reason": session.StopReason, "step_count": session.StepCount})
	writeJSON(w, http.StatusOK, map[string]any{"session": s.sanitizeBrowserRecordingSessionIfNeeded(r, session)})
}

func (s *Service) HandleForceStopBrowserRecording(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	session, ok, err := s.Recording.ForceStop(id)
	if !ok {
		s.writeError(w, http.StatusNotFound, "browser recording session not found")
		return
	}
	if err != nil {
		s.writeError(w, http.StatusConflict, err.Error())
		return
	}
	s.audit(r, "browser_recording.force_stop", "success", "browser_recording", session.ID, session.ProjectID,
		map[string]any{"stop_reason": session.StopReason, "step_count": session.StepCount})
	writeJSON(w, http.StatusOK, map[string]any{"session": s.sanitizeBrowserRecordingSessionIfNeeded(r, session)})
}

func (s *Service) HandlePauseBrowserRecording(w http.ResponseWriter, r *http.Request) {
	session, ok, err := s.Recording.Pause(r.PathValue("id"))
	s.WriteBrowserRecordingControlResult(w, s.sanitizeBrowserRecordingSessionIfNeeded(r, session), ok, err)
}

func (s *Service) HandleResumeBrowserRecording(w http.ResponseWriter, r *http.Request) {
	session, ok, err := s.Recording.Resume(r.PathValue("id"))
	s.WriteBrowserRecordingControlResult(w, s.sanitizeBrowserRecordingSessionIfNeeded(r, session), ok, err)
}

func (s *Service) HandleNavigateBrowserRecording(w http.ResponseWriter, r *http.Request) {
	var req struct {
		URL string `json:"url"`
	}
	if !s.decodeJSONBody(w, r, &req) {
		return
	}
	// Same scheme allow-list as the start URL: the panel must not be able to
	// point the recording browser at local files or other schemes.
	if err := validateBrowserRecordingStartURL(req.URL); err != nil {
		s.writeError(w, http.StatusBadRequest, strings.Replace(err.Error(), "start_url", "url", 1))
		return
	}
	id := r.PathValue("id")
	session, ok, err := s.Recording.Navigate(id, req.URL)
	if ok && err == nil {
		s.audit(r, "browser_recording.navigate", "success", "browser_recording", id, session.ProjectID,
			map[string]any{"url": scrub.ValueURL(req.URL, scrub.Policy{})})
	}
	s.WriteBrowserRecordingControlResult(w, s.sanitizeBrowserRecordingSessionIfNeeded(r, session), ok, err)
}

func (s *Service) HandleFocusBrowserRecording(w http.ResponseWriter, r *http.Request) {
	session, ok, err := s.Recording.Focus(r.PathValue("id"))
	s.WriteBrowserRecordingControlResult(w, s.sanitizeBrowserRecordingSessionIfNeeded(r, session), ok, err)
}

func (s *Service) HandleOpenBrowserRecordingControlPanel(w http.ResponseWriter, r *http.Request) {
	var req browserRecordingControlPanelRequest
	if !s.decodeJSONBody(w, r, &req) {
		return
	}
	if err := recbrowser.ValidateControlPanelURL(req.URL); err != nil {
		s.writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	panelOrigin, err := absoluteHTTPOrigin(req.URL)
	if err != nil {
		s.writeError(w, http.StatusBadRequest, "control panel url origin is invalid: "+err.Error())
		return
	}
	if requestOrigin := strings.TrimSpace(r.Header.Get("Origin")); requestOrigin != "" {
		normalizedRequestOrigin, err := absoluteHTTPOrigin(requestOrigin)
		if err != nil {
			s.writeError(w, http.StatusBadRequest, "request Origin is invalid: "+err.Error())
			return
		}
		if normalizedRequestOrigin != panelOrigin {
			s.writeError(w, http.StatusBadRequest, "control panel url must use the requesting dashboard origin")
			return
		}
	}
	localStorage := map[string]string{}
	if req.BridgeConnection != nil {
		key, value, err := req.BridgeConnection.localStorageEntry(req.URL)
		if err != nil {
			s.writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		localStorage[key] = value
	}

	id := r.PathValue("id")
	session, ok, err := s.Recording.OpenControlPanel(id, req.URL, localStorage)
	if ok && err == nil {
		s.audit(r, "browser_recording.control_panel", "success", "browser_recording", id, session.ProjectID,
			map[string]any{"url": scrub.ValueURL(req.URL, scrub.Policy{})})
	}
	s.WriteBrowserRecordingControlResult(w, s.sanitizeBrowserRecordingSessionIfNeeded(r, session), ok, err)
}

func (b *BrowserRecordingBridgeConnectionSeed) localStorageEntry(panelURL string) (string, string, error) {
	if b == nil {
		return "", "", fmt.Errorf("bridge_connection is required")
	}
	remoteOrigin, err := absoluteHTTPOrigin(panelURL)
	if err != nil {
		return "", "", fmt.Errorf("control panel url origin is invalid: %w", err)
	}
	bridgeOrigin, err := absoluteHTTPOrigin(b.Origin)
	if err != nil {
		return "", "", fmt.Errorf("bridge_connection.origin is invalid: %w", err)
	}
	b.Origin = bridgeOrigin
	b.Token = strings.TrimSpace(b.Token)
	b.SessionID = strings.TrimSpace(b.SessionID)
	if b.Token == "" || b.SessionID == "" {
		return "", "", fmt.Errorf("bridge_connection token and session_id are required")
	}
	encoded, err := json.Marshal(b)
	if err != nil {
		return "", "", fmt.Errorf("encode bridge_connection: %w", err)
	}
	return recbrowser.BrowserRecorderBridgeStoragePrefix + remoteOrigin, string(encoded), nil
}

func absoluteHTTPOrigin(raw string) (string, error) {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return "", fmt.Errorf("must be an absolute http(s) URL")
	}
	switch strings.ToLower(parsed.Scheme) {
	case "http", "https":
		return parsed.Scheme + "://" + parsed.Host, nil
	default:
		return "", fmt.Errorf("scheme %q is not allowed; use http or https", parsed.Scheme)
	}
}

func (s *Service) HandleStartBrowserRecordingTransaction(w http.ResponseWriter, r *http.Request) {
	s.HandleBrowserRecordingMarker(w, r, recbrowser.MarkerTransactionStart)
}

func (s *Service) HandleEndBrowserRecordingTransaction(w http.ResponseWriter, r *http.Request) {
	s.HandleBrowserRecordingMarker(w, r, recbrowser.MarkerTransactionEnd)
}

func (s *Service) HandleAddBrowserRecordingNote(w http.ResponseWriter, r *http.Request) {
	s.HandleBrowserRecordingMarker(w, r, recbrowser.MarkerNote)
}

func (s *Service) HandleBrowserRecordingMarker(w http.ResponseWriter, r *http.Request, kind string) {
	var req struct {
		Name      string `json:"name,omitempty"`
		Text      string `json:"text,omitempty"`
		AtStepSeq int    `json:"at_step_seq,omitempty"`
	}
	if !s.decodeOptionalJSONBody(w, r, &req) {
		return
	}

	session, marker, ok, err := s.Recording.AddMarker(r.PathValue("id"), kind, req.Name, req.Text, req.AtStepSeq)
	if !ok {
		s.writeError(w, http.StatusNotFound, "browser recording session not found")
		return
	}
	if err != nil {
		status := http.StatusBadRequest
		if strings.Contains(err.Error(), "not live") {
			status = http.StatusConflict
		}
		s.writeError(w, status, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"session": s.sanitizeBrowserRecordingSessionIfNeeded(r, session), "marker": marker})
}

func (s *Service) WriteBrowserRecordingControlResult(w http.ResponseWriter, session *BrowserRecordingSession, ok bool, err error) {
	if !ok {
		s.writeError(w, http.StatusNotFound, "browser recording session not found")
		return
	}
	if err != nil {
		if strings.Contains(err.Error(), "not found") {
			s.writeError(w, http.StatusNotFound, err.Error())
			return
		}
		if strings.Contains(err.Error(), "not live") || strings.Contains(err.Error(), "no stopped artifact") {
			// Both are client-state preconditions (session not live / not yet
			// stopped), not backend failures — 409, not 502.
			s.writeError(w, http.StatusConflict, err.Error())
			return
		}
		s.writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	// Callers project the session through sanitizeBrowserRecordingSessionIfNeeded
	// first, so an explicit ?raw=true or ?scrub=true is honored the same way
	// as the GET, marker, stop and delete responses; scrubbing again here would
	// override that decision.
	writeJSON(w, http.StatusOK, map[string]any{"session": session})
}

func (s *Service) HandleSetBrowserRecordingSection(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Section string `json:"section"`
	}
	if !s.decodeJSONBody(w, r, &req) {
		return
	}
	session, ok, err := s.Recording.SetSection(r.PathValue("id"), req.Section)
	s.WriteBrowserRecordingControlResult(w, s.sanitizeBrowserRecordingSessionIfNeeded(r, session), ok, err)
}

func (s *Service) HandleSetBrowserRecordingPickMode(w http.ResponseWriter, r *http.Request) {
	var req struct {
		On bool `json:"on"`
	}
	if !s.decodeJSONBody(w, r, &req) {
		return
	}
	session, ok, err := s.Recording.SetAssertMode(r.PathValue("id"), req.On)
	s.WriteBrowserRecordingControlResult(w, s.sanitizeBrowserRecordingSessionIfNeeded(r, session), ok, err)
}

func (s *Service) HandleDeleteLastBrowserRecordingStep(w http.ResponseWriter, r *http.Request) {
	session, ok, err := s.Recording.DeleteLastStep(r.PathValue("id"))
	s.WriteBrowserRecordingControlResult(w, s.sanitizeBrowserRecordingSessionIfNeeded(r, session), ok, err)
}

func (s *Service) HandleUpdateBrowserRecordingStep(w http.ResponseWriter, r *http.Request) {
	seq, err := strconv.Atoi(r.PathValue("seq"))
	if err != nil || seq <= 0 {
		s.writeError(w, http.StatusBadRequest, "invalid step sequence")
		return
	}
	var req struct {
		Excluded        *bool   `json:"excluded,omitempty"`
		Secret          *bool   `json:"mark_secret,omitempty"`
		Param           *bool   `json:"mark_param,omitempty"`
		PromoteSelector *string `json:"promote_selector,omitempty"`
	}
	if !s.decodeJSONBody(w, r, &req) {
		return
	}
	id := r.PathValue("id")
	if req.Excluded != nil {
		session, ok, err := s.Recording.SetStepExcluded(id, seq, *req.Excluded)
		s.WriteBrowserRecordingControlResult(w, s.sanitizeBrowserRecordingSessionIfNeeded(r, session), ok, err)
		return
	}
	if req.Secret != nil || req.Param != nil {
		session, ok, err := s.Recording.PatchStepMark(id, seq, req.Secret, req.Param)
		s.WriteBrowserRecordingControlResult(w, s.sanitizeBrowserRecordingSessionIfNeeded(r, session), ok, err)
		return
	}
	if req.PromoteSelector != nil {
		selector := strings.TrimSpace(*req.PromoteSelector)
		if selector == "" {
			s.writeError(w, http.StatusBadRequest, "promote_selector cannot be empty")
			return
		}
		session, ok, err := s.Recording.PromoteStepSelector(id, seq, selector)
		s.WriteBrowserRecordingControlResult(w, s.sanitizeBrowserRecordingSessionIfNeeded(r, session), ok, err)
		return
	}
	s.writeError(w, http.StatusBadRequest, "no step update provided (excluded, mark_secret, mark_param, or promote_selector)")
}

func (s *Service) HandleSuggestBrowserRecordingTransactions(w http.ResponseWriter, r *http.Request) {
	suggestions, ok := s.Recording.SuggestTransactions(r.PathValue("id"))
	if !ok {
		s.writeError(w, http.StatusNotFound, "browser recording session not found")
		return
	}
	if suggestions == nil {
		suggestions = []recbrowser.TransactionSuggestion{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"suggestions": suggestions})
}

func (s *Service) HandleListBrowserRecorderDevices(w http.ResponseWriter, r *http.Request) {
	devices := browsercontract.ListDevices()
	out := make([]map[string]any, 0, len(devices))
	for _, d := range devices {
		out = append(out, map[string]any{
			"name":                d.Name,
			"platform":            d.Platform,
			"width":               d.Width,
			"height":              d.Height,
			"device_scale_factor": d.DeviceScaleFactor,
			"mobile":              d.Mobile,
			"has_touch":           d.HasTouch,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"devices": out})
}

func (s *Service) HandleExportBrowserRecordingStorageState(w http.ResponseWriter, r *http.Request) {
	artifact, info, ok := s.Recording.Artifact(r.PathValue("id"))
	if !ok {
		s.writeError(w, http.StatusNotFound, "browser recording session not found")
		return
	}
	if artifact == nil || len(artifact.StorageState) == 0 {
		s.writeError(w, http.StatusConflict, "no storage state is available (the recording is still running or captured none)")
		return
	}
	// persist_only=true keeps the state for later recordings without sending
	// even the scrubbed copy; it fails unless the state was kept.
	persistOnly := r.URL.Query().Get("persist_only") == "true"
	var data []byte
	if !persistOnly {
		scrubbed, err := scrubBrowserStorageState(artifact.StorageState)
		if err != nil {
			s.writeError(w, http.StatusInternalServerError, "failed to scrub storage state: "+err.Error())
			return
		}
		data = scrubbed
	}
	relativePath, stateFile := browserStorageStateExportLocation(info)
	// Persist a confined copy under the export dir so it can be supplied as a
	// storage_state_path on a later recording. This copy MUST be the RAW storage
	// state: it is read only server-side to seed a Playwright context (login
	// reuse), never served to a client — seeding a context with the scrubbed
	// [REDACTED] cookie values silently breaks session restore. The client
	// download below still receives the scrubbed state. For a download the copy
	// is best effort (a failure still allows the download); persist_only fails
	// unless it was kept.
	savedAt := time.Now().UTC()
	pruneBrowserStorageStateExports(savedAt, s.retention())
	const maxExportBrowserStorageStateBytes = 16 << 20
	if len(artifact.StorageState) > maxExportBrowserStorageStateBytes {
		if persistOnly {
			s.writeError(w, http.StatusRequestEntityTooLarge, "browser storage state exceeds size bounds")
			return
		}
	}
	persisted := false
	shared := false
	if len(artifact.StorageState) <= maxExportBrowserStorageStateBytes {
		if confined, err := resolveConfinedExportPath(exportBaseDir(), filepath.Dir(relativePath), filepath.Base(relativePath)); err == nil {
			if mkErr := os.MkdirAll(filepath.Dir(confined), 0o700); mkErr == nil {
				if writeErr := writeAtomicStorageStateFile(confined, artifact.StorageState); writeErr == nil {
					_ = os.Chtimes(confined, savedAt, savedAt)
					persisted = true
				}
			}
		}
		// Replication (scale-out only) shares the state with the other
		// controllers. It is best effort on top of the local save: a refusal or
		// failure leaves the local copy in place and reports the state as not
		// shared, never fails the save that already succeeded.
		if s.ReplicateBrowserStorageState != nil {
			repOK, repErr := s.ReplicateBrowserStorageState(r.Context(), browserStorageStateProjectDir(info.ProjectID), stateFile, artifact.StorageState, savedAt)
			switch {
			case repErr != nil:
				slog.Warn("browser storage state was saved locally but not shared with other controllers", "recording_id", info.ID, "error", repErr)
			case repOK:
				shared = true
				persisted = true
			}
		}
	}
	if persisted {
		w.Header().Set("X-APEXLoad-StorageState-Path", relativePath)
	}
	if s.ReplicateBrowserStorageState != nil {
		w.Header().Set("X-APEXLoad-StorageState-Shared", strconv.FormatBool(shared))
	}
	if persistOnly {
		if !persisted {
			s.writeError(w, http.StatusInternalServerError, "the login state could not be kept on this recorder")
			return
		}
		// The path in the form the saved-state list and a recording start use.
		body := map[string]any{"path": browserStorageStateProjectDir(info.ProjectID) + "/" + stateFile}
		if s.ReplicateBrowserStorageState != nil {
			body["shared"] = shared
		}
		writeJSON(w, http.StatusOK, body)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, stateFile))
	w.Header().Set("X-APEXLoad-Sensitivity", scrub.SensitivityScrubbed)
	w.WriteHeader(http.StatusOK)
	w.Write(data)
}

func (s *Service) HandleBrowserRecorderInstall(w http.ResponseWriter, r *http.Request) {
	availability := s.availability()
	if !availability.Available {
		switch availability.Code {
		case browserRecordingUnavailableDisabled, browserRecordingUnavailableProductionDisabled:
			writeJSON(w, http.StatusForbidden, map[string]any{
				"error":        availability.Reason,
				"availability": availability,
			})
			return
		}
	}
	state := s.Install.Start(func() error { return recbrowser.EnsureBrowsers() })
	if s.StartPeerBrowserRecorderInstall != nil {
		s.StartPeerBrowserRecorderInstall(r.Context())
	}
	if s.AggregateBrowserRecorderInstall != nil {
		state = s.AggregateBrowserRecorderInstall(r.Context(), state)
	}
	s.audit(r, "browser_recording.install", "pending", "browser_recording", "", "", map[string]any{"status": state.Status})
	writeJSON(w, http.StatusAccepted, map[string]any{"install": state})
}

func (s *Service) HandleGetBrowserRecorderInstall(w http.ResponseWriter, r *http.Request) {
	state := s.Install.Snapshot()
	if s.AggregateBrowserRecorderInstall != nil {
		state = s.AggregateBrowserRecorderInstall(r.Context(), state)
	}
	writeJSON(w, http.StatusOK, map[string]any{"install": state})
}

func (s *Service) HandleExportBrowserRecording(w http.ResponseWriter, r *http.Request) {
	s.extendWriteDeadline(w)
	artifact, info, ok := s.Recording.Artifact(r.PathValue("id"))
	if !ok {
		s.writeError(w, http.StatusNotFound, "browser recording session not found")
		return
	}
	format := strings.ToLower(r.URL.Query().Get("format"))
	if format == "" {
		format = "har"
	}
	if format != "har" {
		s.writeError(w, http.StatusBadRequest, "unsupported browser recording export format: "+format)
		return
	}
	if artifact == nil || len(artifact.HAR) == 0 {
		s.writeError(w, http.StatusConflict, "no side-car HAR is available for this recording (HAR capture disabled or recording still running)")
		return
	}

	data := artifact.HAR
	raw := rawRecordingExportRequested(r)
	if raw && !s.canExportRaw(r, info.ProjectID) {
		s.audit(r, "browser_recording.export_har_raw", "denied", "browser_recording", info.ID, info.ProjectID, map[string]any{"reason": "insufficient_role"})
		s.writeError(w, http.StatusForbidden, "raw browser recording export requires editor, project_admin, or system_admin access")
		return
	}

	scrubRequested := strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("scrub")), "true")
	sensitivity := scrub.SensitivityRaw
	if scrubRequested || (!raw && (info.ScrubSensitive || !s.canExportRaw(r, info.ProjectID))) {
		scrubbed, err := scrub.HAR(data, scrub.Policy{})
		if err != nil {
			s.writeError(w, http.StatusInternalServerError, "failed to scrub HAR: "+err.Error())
			return
		}
		data = scrubbed
		sensitivity = scrub.SensitivityScrubbed
	}
	s.audit(r, "browser_recording.export_har", "success", "browser_recording", info.ID, info.ProjectID, map[string]any{"sensitivity": sensitivity, "raw": raw})

	filename := sanitizeDownloadName(info.Name)
	if filename == "" {
		filename = "browser-recording"
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s.har"`, filename))
	w.Header().Set("X-APEXLoad-Sensitivity", sensitivity)
	w.WriteHeader(http.StatusOK)
	w.Write(data)
}

func browserRecordingNavigationFailure(err error, startURL string) (string, bool) {
	match := browserNavigationErrorCode.FindStringSubmatch(err.Error())
	if match == nil {
		return "", false
	}
	code := match[1]
	var why string
	switch {
	case code == "ERR_NAME_NOT_RESOLVED":
		why = "its host name could not be resolved"
	case code == "ERR_CONNECTION_REFUSED":
		why = "the connection was refused"
	case code == "ERR_SSL_PROTOCOL_ERROR" || strings.HasPrefix(code, "ERR_CERT_") || strings.HasPrefix(code, "ERR_SSL_"):
		why = "the secure (TLS) connection failed"
	case code == "ERR_CONNECTION_TIMED_OUT" || code == "ERR_TIMED_OUT":
		why = "the connection timed out"
	case code == "ERR_ADDRESS_UNREACHABLE" || code == "ERR_INTERNET_DISCONNECTED" || code == "ERR_NETWORK_CHANGED":
		why = "the address is unreachable from the recording machine"
	default:
		why = "the page did not load"
	}
	return fmt.Sprintf("The recording browser could not open %s: %s (%s). Check the address and that the recording machine can reach it, then start again.", scrub.ValueURL(startURL, scrub.Policy{}), why, code), true
}

func browserRecordingAvailabilityFromStartError(err error) (browserRecordingAvailability, bool) {
	if err == nil {
		return browserRecordingAvailability{}, false
	}
	msg := strings.ToLower(err.Error())
	if strings.Contains(msg, "please install") ||
		strings.Contains(msg, "playwright install") ||
		strings.Contains(msg, "executable doesn't exist") ||
		strings.Contains(msg, "executable does not exist") ||
		strings.Contains(msg, "browser has not been installed") {
		return browserRecordingAvailability{
			Code:   browserRecordingUnavailableBrowsersNotInstalled,
			Reason: "Playwright Chromium is not installed on the controller host; install the recording browser and retry",
		}, true
	}
	return browserRecordingAvailability{}, false
}
