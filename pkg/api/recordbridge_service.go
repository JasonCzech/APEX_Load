package api

import (
	"context"
	"fmt"
	"strings"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/recordbridge"
)

// recordingHTTPService binds the shared recording workflow to controller policy
// and durable adapters. Managers and install state outlive this request view.
func (s *Server) recordingHTTPService() *recordbridge.Service {
	service := &recordbridge.Service{
		Recording:                       s.browserRecording,
		ListPeerBrowserRecordings:       s.listPeerBrowserRecordings,
		StartPeerBrowserRecorderInstall: s.startPeerBrowserRecorderInstall,
		AggregateBrowserRecorderInstall: s.aggregateBrowserRecorderInstall,
		BrowserHARArtifactDir: func() string {
			if s == nil || s.runner == nil {
				return ""
			}
			return strings.TrimSpace(s.runner.GetSystemSettingsDurable().ArchiveRetention.HARArtifactDir)
		},
		Recorder:            s.recorder,
		Retention:           defaultBrowserRecordingRetention,
		Availability:        s.browserRecordingAvailability,
		AuthorizedProject:   authorizedProjectOr,
		CanExportRaw:        s.canExportRawRecording,
		Audit:               s.recordAuditEvent,
		WriteError:          writeError,
		DecodeJSON:          decodeJSONBody,
		DecodeOptionalJSON:  decodeOptionalJSONBody,
		LogServerError:      logServerError,
		ExtendWriteDeadline: extendArtifactWriteDeadline,
		RecordReplayRedaction: func(sessionID string, secrets []string, scripts ...*dsl.Script) {
			var primary, secondary *dsl.Script
			if len(scripts) > 0 {
				primary = scripts[0]
			}
			if len(scripts) > 1 {
				secondary = scripts[1]
			}
			var secretMap map[string]string
			if len(secrets) > 0 {
				secretMap = make(map[string]string, len(secrets))
				for i, val := range secrets {
					secretMap[fmt.Sprintf("protected_%d", i)] = val
				}
			}
			s.recordReplaySupportRedaction(sessionID, primary, secondary, nil, secretMap, nil)
		},
	}
	// The session list also reports peers that did not answer (SO-72).
	service.ListPeerBrowserRecordingsDetailed = s.listPeerBrowserRecordingsDetailed
	service.ShowPeerControllerIDs = s.requestMaySeeControllerIDs
	// Saved browser login states are shared between controllers only with
	// scale-out on. Without it a state stays where it was saved, as before.
	if s.browserStorageStateSharingEnabled() {
		service.ReplicateBrowserStorageState = s.replicateBrowserStorageState
		service.ListSharedBrowserStorageStates = s.listSharedBrowserStorageStates
		service.MaterializeBrowserStorageState = s.materializeBrowserStorageState
	}
	if s.store != nil {
		// A listing error keeps the legacy login-state directory unread.
		service.ListProjectIDs = func(context.Context) ([]string, error) {
			projects, err := s.store.ListProjects()
			if err != nil {
				return nil, err
			}
			ids := make([]string, 0, len(projects))
			for _, project := range projects {
				if project != nil {
					ids = append(ids, project.ID)
				}
			}
			return ids, nil
		}
	}
	if s.replayArtifacts != nil {
		service.RetainedReplay = s.replayArtifacts
	}
	if s.browserReplay != nil {
		service.Replay = s.browserReplay.BrowserReplayManager
	}
	if s.browserInstall != nil {
		service.Install = s.browserInstall.InstallState
	}
	s.populateRecordingConversionPorts(service)
	return service
}
