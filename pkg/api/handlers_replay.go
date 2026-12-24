package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jasonczech/apexload/pkg/config"
	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/recordbridge"
	"github.com/jasonczech/apexload/pkg/storage"
)

const (
	maxReplaySessionReservations           = 1024
	maxReplaySessionReservationsPerProject = 100
	defaultReplaySessionLeaseTTL           = 30 * time.Second
	defaultReplaySessionLeaseTimeout       = 5 * time.Second
	classicReplayRequestTimeout            = 5 * time.Minute
	classicReplayErrorWriteGrace           = 5 * time.Second
)

var (
	errReplaySessionIDConflict       = errors.New("replay_session_id is already in use")
	errReplaySessionCapacity         = errors.New("too many replay sessions are in flight")
	errReplaySessionProjectCapacity  = errors.New("project replay session capacity is exhausted")
	errReplaySessionLeaseUnavailable = errors.New("distributed replay session reservation is unavailable")
	errReplaySessionLeaseLost        = errors.New("distributed replay session reservation was lost")
)

type replaySessionReservation struct {
	ownerToken string
	projectID  string
	state      string
	expiresAt  time.Time
}

const (
	replaySessionReservationPending  = "pending"
	replaySessionReservationActive   = "active"
	replaySessionReservationRetained = "retained"
)

type ReplayScriptRequest struct {
	LiveTableSeeds   []engine.LiveTableSandboxSeed `json:"live_table_seeds,omitempty"`
	GroupName        string                        `json:"group_name,omitempty"`
	ProjectID        string                        `json:"project_id,omitempty"`
	ReplaySessionID  string                        `json:"replay_session_id,omitempty"`
	StartPaused      bool                          `json:"start_paused,omitempty"`
	Variables        map[string]string             `json:"variables,omitempty"`
	RedactionRules   []engine.RedactionRule        `json:"redaction_rules,omitempty"`
	IgnoreThinkTime  *bool                         `json:"ignore_think_time,omitempty"`
	RuntimeOverrides *RuntimeSettingsOverride      `json:"runtime_overrides,omitempty"`
	Script           *dsl.Script                   `json:"script,omitempty"`
	// ExpectedContentRevision, on a stored-script replay without a script
	// body, is the stored revision the client shows. A different stored
	// revision answers 409, as on the debug and replay session routes.
	ExpectedContentRevision string `json:"expected_content_revision,omitempty"`
	// trustedPreservedImport is server-owned provenance. It is set only when
	// replaying the unchanged durable script; JSON cannot opt into it.
	trustedPreservedImport bool
	storedBaseScript       *dsl.Script
	// auditRequest is the HTTP request a route handler audits the replay
	// against; nil (an internal caller) records no audit event.
	auditRequest *http.Request
}

// decodeReplayStartBody decodes a replay or debug start body. The top-level
// body stays tolerant (bodies may come from other replicas or a dashboard a
// version ahead), but the runtime_overrides object is decoded strictly: an
// unknown or misplaced key there would otherwise be dropped, and with
// override_fields a listed path whose value was dropped clears the script's
// setting instead of overriding it.
func decodeReplayStartBody(w http.ResponseWriter, r *http.Request, dst any) bool {
	if r == nil || r.Body == nil {
		return true
	}
	body, err := io.ReadAll(r.Body)
	_ = r.Body.Close()
	if err != nil {
		var maxBytesErr *http.MaxBytesError
		if errors.As(err, &maxBytesErr) {
			writeError(w, http.StatusRequestEntityTooLarge, "request body exceeds the configured size limit")
			return false
		}
		writeError(w, http.StatusBadRequest, fmt.Sprintf("invalid request body: %v", err))
		return false
	}
	if len(bytes.TrimSpace(body)) == 0 {
		return true
	}
	if err := decodeSingleJSONValue(json.NewDecoder(bytes.NewReader(body)), dst, false); err != nil {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("invalid request body: %v", err))
		return false
	}
	if keyRecorder, ok := dst.(interface {
		setRawJSONKeys(map[string]json.RawMessage)
	}); ok {
		if trimmed := bytes.TrimSpace(body); len(trimmed) > 0 && trimmed[0] == '{' {
			var keys map[string]json.RawMessage
			if json.Unmarshal(trimmed, &keys) == nil {
				normalized := make(map[string]json.RawMessage, len(keys))
				for k, v := range keys {
					normalized[strings.ToLower(k)] = v
				}
				keyRecorder.setRawJSONKeys(normalized)
			}
		}
	}
	var probe struct {
		RuntimeOverrides json.RawMessage `json:"runtime_overrides"`
	}
	if err := json.Unmarshal(body, &probe); err != nil {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("invalid request body: %v", err))
		return false
	}
	raw := bytes.TrimSpace(probe.RuntimeOverrides)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return true
	}
	var strict RuntimeSettingsOverride
	if err := decodeStrictJSONDecoder(json.NewDecoder(bytes.NewReader(raw)), &strict); err != nil {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("invalid runtime_overrides: %v", err))
		return false
	}
	return true
}

func requireNonEmptyReplayBody(w http.ResponseWriter, r *http.Request) bool {
	if r.Body == nil || r.ContentLength == 0 {
		writeError(w, http.StatusBadRequest, "request body is required")
		return false
	}
	return true
}

func bindDraftReplayRequestScript(w http.ResponseWriter, script *dsl.Script, projectID string) bool {
	if script == nil {
		writeError(w, http.StatusBadRequest, "script is required")
		return false
	}
	if err := bindDraftScriptProject(script, projectID); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return false
	}
	return true
}

func (s *Server) loadAuthorizedReplayStoredScript(w http.ResponseWriter, r *http.Request) (*StoredScript, bool) {
	id := r.PathValue("id")
	if s.runner != nil {
		s.runner.refreshScriptsForHARead(true)
	}
	stored, ok := s.runner.GetScript(id)
	if !ok {
		writeError(w, http.StatusNotFound, "script not found")
		return nil, false
	}
	if !requireAuthorizedProjectMatch(w, r, stored.ProjectID) {
		return nil, false
	}
	if err := s.runner.checkArchivedExecution("", []string{stored.ID}); err != nil {
		writeError(w, http.StatusConflict, err.Error())
		return nil, false
	}
	if err := storedScriptReplayGateError(stored.Script); err != nil {
		s.writeStoredScriptReplayGate(w, stored.Script, err)
		return nil, false
	}
	return stored, true
}

func (s *Server) bindStoredReplayRequestScript(
	w http.ResponseWriter,
	stored *StoredScript,
	candidate *dsl.Script,
	requestProjectID string,
) (*dsl.Script, bool, bool) {
	script := stored.Script
	var trustedPreservedImport bool
	if candidate != nil {
		script = candidate
		if script.ID == "" {
			script.ID = stored.ID
		}
		if script.Name == "" {
			script.Name = stored.Name
		}
		var resolveErr error
		script, trustedPreservedImport, resolveErr = resolveStoredReplayImportScript(script, stored.Script, s.runner.preservedImportEditOptions())
		if resolveErr != nil {
			writeError(w, http.StatusBadRequest, resolveErr.Error())
			return nil, false, false
		}
	} else {
		trustedPreservedImport = isCredentialPreservingImport(stored.Script)
	}
	if err := bindStoredScriptProject(script, stored.Script.ProjectID, requestProjectID); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return nil, false, false
	}
	return script, trustedPreservedImport, true
}

type replayExecutionPrepOptions struct {
	ScriptID               string
	Script                 *dsl.Script
	ReplaySessionID        string
	RunID                  string
	ValidateRunID          bool
	TrustedPreservedImport bool
	LiveTableSeeds         []engine.LiveTableSandboxSeed
	Variables              map[string]string
	RuntimeSecretValues    map[string]string
	ComputeActionDigest    bool
	ExtraWarnings          func(*dsl.Script) []string
	RequireBrowserProtocol bool
	CheckArchivedScript    bool
}

type preparedReplayExecution struct {
	Script *dsl.Script
	// LiveTableSeeds are the isolated tables the session runs: the request's
	// seeds plus those derived from the script's live table declarations.
	LiveTableSeeds    []engine.LiveTableSandboxSeed
	Issues            []string
	Warnings          []string
	Preflight         *ReplayPreflight
	SecretResolver    engine.SecretResolver
	ActionGraphDigest string
}

// stripReplayManagedHARArtifactDir drops the controller-managed HAR directory
// from a replay or debug session's runtime overrides in place: the session
// pins it, so a row may not name it and a value it sets is dropped (also from
// what the session reports as applied), as a scenario save does. It writes
// the refusal and returns false when the row names the leaf.
func stripReplayManagedHARArtifactDir(w http.ResponseWriter, overrides **RuntimeSettingsOverride) bool {
	stripped, err := stripManagedHARArtifactDirOverride(*overrides, nil)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return false
	}
	*overrides = stripped
	return true
}

func (s *Server) applyReplayOrDebugRuntimeOverrides(
	w http.ResponseWriter,
	id string,
	storedBase *dsl.Script,
	script *dsl.Script,
	overrides *RuntimeSettingsOverride,
	existingRedactionRules []engine.RedactionRule,
) (*dsl.Script, map[string]string, []engine.RedactionRule, bool) {
	if overrides == nil {
		return script, nil, existingRedactionRules, true
	}
	if script == nil {
		writeError(w, http.StatusBadRequest, "script is required")
		return nil, nil, nil, false
	}
	if err := rejectReservedRuntimeOverrideSecretReferences(overrides); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return nil, nil, nil, false
	}
	if err := validateRuntimeOverrideFieldCount(overrides); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return nil, nil, nil, false
	}
	if len(overrides.OverrideFields) > 0 {
		normalized, err := normalizeRuntimeOverrideFields(overrides.OverrideFields)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return nil, nil, nil, false
		}
		if err := requireListedRuntimeOverrideEnvValues(normalized, overrides.Env); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return nil, nil, nil, false
		}
	}
	// A body-less stored start runs the stored script itself (the same
	// pointer). Only then is there a Java VUser approval to preserve: it is
	// verified on the unmutated stored script here and re-stamped on the
	// overridden clone below when the override leaves the executable surface
	// alone. A start that sends a body runs that body, which carries no
	// approval to keep, so it is judged the same with or without overrides.
	bodylessStoredStart := storedBase != nil && script == storedBase
	javaApprovalApplies := bodylessStoredStart && scriptRequiresJavaVuserAuthoringApproval(storedBase)
	if javaApprovalApplies {
		if conflict := s.runner.javaVuserApprovalConflict(storedBase); conflict != "" {
			writeError(w, http.StatusConflict, conflict)
			return nil, nil, nil, false
		}
	}
	scope := "replay:" + firstNonEmpty(id, script.ID, script.Name)
	protectedOverrides, runtimeSecretValues, _, err := protectRuntimeOverrideSecretsWithOptions(
		scope,
		0,
		script,
		overrides,
		true,
		false,
		false,
	)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return nil, nil, nil, false
	}
	scriptClone := cloneScriptDefinition(script)
	if scriptClone == nil {
		writeError(w, http.StatusBadRequest, "script is required")
		return nil, nil, nil, false
	}
	if err := applyRuntimeOverrides(scriptClone, protectedOverrides); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return nil, nil, nil, false
	}
	referencedSecrets, err := filterReferencedRuntimeSecretValues(scriptClone, runtimeSecretValues)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return nil, nil, nil, false
	}
	// Imported values are not secrets (standing product decision), so an
	// override on a credential-preserving import (base_url, proxy, TLS, auth)
	// runs with the import's trust intact; no retained-credential edit check
	// applies. Java VUser executable-surface changes are still refused below.
	if javaApprovalApplies {
		if javaVuserOverrideChangedExecutableSurface(script, scriptClone) {
			writeError(w, http.StatusBadRequest, "runtime overrides changed the approved Java Vuser classpath, JDK, VM parameters, or actions, or moved it into LoadRunner thread mode; apply these changes in the script and re-approve it through authoring review")
			return nil, nil, nil, false
		}
		if evidence, ok := readJavaVuserAuthoringApproval(script); ok {
			stampJavaVuserAuthoringApproval(scriptClone, evidence.SessionID)
		}
	}
	combinedRedactionRules := cloneRedactionRules(existingRedactionRules)
	if len(protectedOverrides.RedactionRules) > 0 {
		if _, err := buildRuntimeRedactionConfig(protectedOverrides); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return nil, nil, nil, false
		}
		combinedRedactionRules = append(combinedRedactionRules, protectedOverrides.RedactionRules...)
	}
	// Sealed override values need no redaction rule of their own: they reach
	// the engine through the overlay secret resolver, which registers every
	// resolved value in the exact-value matcher and the debugger secret mask.
	// A rule per value would also fail the run for a value over the rule
	// pattern limit (a storage state, a large token) or one that is blank.
	return scriptClone, referencedSecrets, combinedRedactionRules, true
}

func (s *Server) prepareReplayOrDebugExecution(
	ctx context.Context,
	w http.ResponseWriter,
	opts replayExecutionPrepOptions,
) (*preparedReplayExecution, bool) {
	if !s.requireExecutionLeader(w) {
		return nil, false
	}
	if err := validateExternalReplaySessionID(opts.ReplaySessionID); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return nil, false
	}
	if opts.ValidateRunID {
		if err := validateDebugRunIdentity(opts.RunID); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return nil, false
		}
	}
	script, issues, warnings, actionGraphDigest, linkChecks, prepared := s.prepareClassicReplayScriptWithDigest(
		w,
		opts.Script,
		opts.ComputeActionDigest,
		opts.TrustedPreservedImport,
	)
	if !prepared {
		return nil, false
	}
	// Debug and replay HAR captures go to the controller-managed directory,
	// as a run's do: no script value may point HAR output elsewhere. The
	// prepared script is this session's own copy.
	script.Config.Browser.HARArtifactDir = strings.TrimSpace(s.runner.GetSystemSettingsDurable().ArchiveRetention.HARArtifactDir)
	if opts.ExtraWarnings != nil {
		warnings = append(warnings, opts.ExtraWarnings(script)...)
	}
	liveTables, ok := s.prepareReplayLiveTables(ctx, w, script, opts.LiveTableSeeds)
	if !ok {
		return nil, false
	}
	script = liveTables.Script
	linkChecks = append(linkChecks, liveTables.Checks...)
	secretResolver := overlayRuntimeSecretResolver(opts.RuntimeSecretValues, s.runner.secretResolverForScript(script))
	preflight := withoutSealedSessionSecretNames(script, buildReplayPreflight(script, opts.Variables, issues, warnings, secretResolver))
	preflight.Checks = append(preflight.Checks, linkChecks...)
	if !preflight.Valid {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"script_id": opts.ScriptID,
			"valid":     preflight.Valid,
			"issues":    issues,
			"warnings":  warnings,
			"preflight": preflight,
		})
		return nil, false
	}
	if opts.RequireBrowserProtocol && script.Protocol != "browser" {
		writeError(w, http.StatusBadRequest, "browser replay requires script.protocol to be browser")
		return nil, false
	}
	if opts.CheckArchivedScript && opts.ScriptID != "" {
		if err := s.runner.checkArchivedExecution("", []string{opts.ScriptID}); err != nil {
			writeError(w, http.StatusConflict, err.Error())
			return nil, false
		}
	}
	return &preparedReplayExecution{
		Script:            script,
		LiveTableSeeds:    liveTables.Seeds,
		Issues:            issues,
		Warnings:          warnings,
		Preflight:         preflight,
		SecretResolver:    secretResolver,
		ActionGraphDigest: actionGraphDigest,
	}, true
}

func (s *Server) handleReplayDraftScript(w http.ResponseWriter, r *http.Request) {
	var req ReplayScriptRequest
	if !requireNonEmptyReplayBody(w, r) {
		return
	}
	if !decodeReplayStartBody(w, r, &req) {
		return
	}
	if !bindDraftReplayRequestScript(w, req.Script, req.ProjectID) {
		return
	}
	req.auditRequest = r
	s.handleReplayRequestContext(r.Context(), w, "", req.Script, req)
}

func (s *Server) handleReplayScript(w http.ResponseWriter, r *http.Request) {
	stored, ok := s.loadAuthorizedReplayStoredScript(w, r)
	if !ok {
		return
	}

	var req ReplayScriptRequest
	if !decodeReplayStartBody(w, r, &req) {
		return
	}
	if stored, ok = s.pinStoredScriptRevision(w, stored, req.ExpectedContentRevision, req.Script != nil); !ok {
		return
	}

	script, trustedPreservedImport, ok := s.bindStoredReplayRequestScript(w, stored, req.Script, req.ProjectID)
	if !ok {
		return
	}
	req.trustedPreservedImport = trustedPreservedImport
	req.storedBaseScript = stored.Script
	req.auditRequest = r

	s.handleReplayRequestContext(r.Context(), w, stored.ID, script, req)
}

func (s *Server) handleReplayRequest(w http.ResponseWriter, id string, script *dsl.Script, req ReplayScriptRequest) {
	s.handleReplayRequestContext(context.Background(), w, id, script, req)
}

func (s *Server) handleReplayRequestContext(requestCtx context.Context, w http.ResponseWriter, id string, script *dsl.Script, req ReplayScriptRequest) {
	// The server-wide WriteTimeout is shorter than a governed classic replay.
	// Extend this route's connection deadline to the replay budget plus enough
	// grace to deliver its timeout/error response.
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(classicReplayRequestTimeout + classicReplayErrorWriteGrace))
	if requestCtx == nil {
		requestCtx = context.Background()
	}
	clientCtx := requestCtx
	requestCtx, cancelRequest := context.WithTimeout(clientCtx, classicReplayRequestTimeout)
	defer cancelRequest()
	if err := requestCtx.Err(); err != nil {
		writeError(w, http.StatusRequestTimeout, "classic replay request was canceled")
		return
	}
	storedBase := req.storedBaseScript
	if storedBase == nil && id != "" {
		if stored, ok := s.runner.GetScript(id); ok && stored != nil {
			storedBase = stored.Script
		}
	}
	var runtimeSecretValues map[string]string
	if req.RuntimeOverrides != nil {
		if !stripReplayManagedHARArtifactDir(w, &req.RuntimeOverrides) {
			return
		}
		var ok bool
		script, runtimeSecretValues, req.RedactionRules, ok = s.applyReplayOrDebugRuntimeOverrides(
			w,
			id,
			storedBase,
			script,
			req.RuntimeOverrides,
			req.RedactionRules,
		)
		if !ok {
			return
		}
	}
	preparedExec, ok := s.prepareReplayOrDebugExecution(requestCtx, w, replayExecutionPrepOptions{
		ScriptID:               id,
		Script:                 script,
		ReplaySessionID:        req.ReplaySessionID,
		TrustedPreservedImport: req.trustedPreservedImport,
		LiveTableSeeds:         req.LiveTableSeeds,
		Variables:              req.Variables,
		RuntimeSecretValues:    runtimeSecretValues,
	})
	if !ok {
		return
	}
	script = preparedExec.Script
	warnings := preparedExec.Warnings
	secretResolver := preparedExec.SecretResolver
	preflight := preparedExec.Preflight

	// Classic replay runs one iteration regardless of the script's own config;
	// a runtime override that names the iteration count is the only thing that
	// changes it. Its debugger log level is always info: a log.level override
	// sets the VUser log level (config.log.level) only.
	ignoreThinkTime := replayIgnoreThinkTime(script, req.RuntimeOverrides, req.IgnoreThinkTime)
	iterations, err := replayIterations(script, req.RuntimeOverrides, 0)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if _, uploads := deviceAppFile(script); uploads {
		if err := replayReviewGateError(script); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		if script, err = deviceAppForRequest(clientCtx, w, script, secretResolver); err != nil {
			writeDeviceAppUploadError(w, err)
			return
		}
		// The replay's own time starts now.
		cancelRequest()
		requestCtx, cancelRequest = context.WithTimeout(clientCtx, classicReplayRequestTimeout)
		defer cancelRequest()
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(classicReplayRequestTimeout + classicReplayErrorWriteGrace))
	}
	executionCtx, releaseExecutionCtx := s.runner.executionOperationContext(requestCtx)
	defer releaseExecutionCtx()
	replaySessionID, releaseReplaySessionID, leaseSignal, err := s.reserveReplaySessionIDContext(executionCtx, req.ReplaySessionID, script.ProjectID)
	if err != nil {
		if errors.Is(err, errReplaySessionIDConflict) {
			writeError(w, http.StatusConflict, err.Error())
		} else {
			writeError(w, http.StatusServiceUnavailable, err.Error())
		}
		return
	}
	defer releaseReplaySessionID()
	replayCtx, cancelReplay := context.WithCancel(executionCtx)
	defer cancelReplay()
	leaseFailure := watchReplaySessionLease(replayCtx, cancelReplay, leaseSignal)

	if id != "" {
		if err := s.runner.checkArchivedExecution("", []string{id}); err != nil {
			writeError(w, http.StatusConflict, err.Error())
			return
		}
	}
	if req.auditRequest != nil {
		s.recordAuditEvent(req.auditRequest, "script.replay", "success", "script", firstNonEmpty(id, script.ID), normalizeProjectID(script.ProjectID), map[string]any{
			"script_id":               id,
			"script_name":             script.Name,
			"replay_session_id":       replaySessionID,
			"runtime_override_fields": runtimeOverrideAppliedPaths(req.RuntimeOverrides),
		})
	}
	report, err := s.runner.replayScriptDefinitionContext(replayCtx, script, engine.ReplayOptions{
		ReplaySessionID: replaySessionID,
		LiveTableSeeds:  preparedExec.LiveTableSeeds,
		GroupName:       req.GroupName,
		Iterations:      iterations,
		RuntimeProfile:  &engine.ReplayRuntimeProfile{Name: "classic replay", CaptureMode: "diagnostic", LogLevel: "info", IgnoreThinkTime: ignoreThinkTime},
		Variables:       req.Variables,
		RedactionRules:  req.RedactionRules,
		SecretResolver:  secretResolver,
		IgnoreThinkTime: ignoreThinkTime,
		RunID:           debugRunIdentity("", replaySessionID),
		// Classic replays offer no HAR: one the script's own capture policy
		// recorded is retired rather than left in the HAR directory.
		DiscardHAR: retireReplayHARArtifacts,
		OnProgress: func(event engine.ReplayProgressEvent) {
			if replayCtx.Err() != nil {
				return
			}
			if leaseFailure.failureOrExpired(time.Now()) != nil {
				cancelReplay()
				return
			}
			s.broadcastReplayProgress(replaySessionID, id, normalizeProjectID(script.ProjectID), event)
		},
	}, req.trustedPreservedImport)
	if report != nil {
		retireReplayHARArtifacts(report.TakeHARArtifacts())
	}
	if requestErr := requestCtx.Err(); requestErr != nil {
		status := http.StatusRequestTimeout
		message := "classic replay request was canceled"
		if errors.Is(requestErr, context.DeadlineExceeded) {
			status = http.StatusGatewayTimeout
			message = "classic replay exceeded its request deadline"
		}
		writeError(w, status, message)
		return
	}
	if fenceErr := replayExecutionFenceError(executionCtx, leaseFailure); fenceErr != nil {
		writeError(w, http.StatusServiceUnavailable, fenceErr.Error())
		return
	}
	if errors.Is(err, errRedactionPolicyUnavailable) {
		writeError(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if report != nil {
		s.persistSelfHealToRepository(executionCtx, script.ProjectID, script, report)
		// Repository persistence is an execution-epoch operation too. A lease
		// loss during the write must suppress the successful response, even when
		// the context-aware store correctly rejected the stale mutation.
		if fenceErr := replayExecutionFenceError(executionCtx, leaseFailure); fenceErr != nil {
			writeError(w, http.StatusServiceUnavailable, fenceErr.Error())
			return
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"script_id":         id,
		"replay_session_id": replaySessionID,
		"preflight":         preflight,
		"report":            report,
		"warnings":          warnings,
	})
}

// prepareClassicReplayScript applies the same project-scoped object-repository
// resolution boundary as the session replay paths. Keeping this as an explicit
// preparation stage makes it impossible for the synchronous endpoint to hand
// an object_ref-only browser action to a protocol adapter without a concrete
// selector, while unresolved refs still participate in the normal preflight
// response instead of failing later at runtime.
func (s *Server) prepareClassicReplayScript(
	w http.ResponseWriter,
	script *dsl.Script,
	trustedPreservedImport ...bool,
) (*dsl.Script, []string, []string, bool) {
	trusted := len(trustedPreservedImport) > 0 && trustedPreservedImport[0]
	preparedScript, issues, warnings, _, _, ok := s.prepareClassicReplayScriptWithDigest(w, script, false, trusted)
	return preparedScript, issues, warnings, ok
}

// prepareClassicReplayScriptWithDigest also returns one preflight check per
// linked data pool, saying which of its rows the replay reads.
func (s *Server) prepareClassicReplayScriptWithDigest(
	w http.ResponseWriter,
	script *dsl.Script,
	computeDigest bool,
	trusted bool,
) (*dsl.Script, []string, []string, string, []ReplayPreflightCheck, bool) {
	preparedScript, prepared := prepareTransientExecutableScript(
		w,
		script,
		trusted,
	)
	if !prepared {
		return nil, nil, nil, "", nil, false
	}
	var actionGraphDigest string
	if computeDigest {
		var digestErr error
		actionGraphDigest, digestErr = scriptCorrelationActionGraphDigest(preparedScript)
		if digestErr != nil {
			writeError(w, http.StatusInternalServerError, "failed to identify replay action graph")
			return nil, nil, nil, "", nil, false
		}
	}
	resolvedScript, refWarnings, refIssues := resolveObjectRefs(s.store, preparedScript)
	if resolvedScript != nil {
		preparedScript = resolvedScript
	}
	preparedScript, prepared = prepareTransientExecutableScript(
		w,
		preparedScript,
		trusted,
	)
	if !prepared {
		return nil, nil, nil, "", nil, false
	}
	if strings.EqualFold(strings.TrimSpace(preparedScript.Protocol), "java_vuser") && config.JavaClasspathUploadEnabled() {
		for i := range preparedScript.Config.JavaVuser.ClasspathAssets {
			s.materializeJavaClasspathCapabilityIfMissing(preparedScript.ProjectID, &preparedScript.Config.JavaVuser.ClasspathAssets[i])
		}
	}
	// Linked data pools become rows here, so classic replay, debug sessions
	// and browser replay all read the same bounded sample. This runs after the
	// author-input checks above: the rows are controller-supplied data, not
	// script content, so their values (even "[REDACTED]") are not judged as
	// masked script secrets.
	var linkStore dataPoolPersistence
	if s.store != nil {
		linkStore = s.store
	}
	linked := resolveReplayDataPoolLinksDetailed(linkStore, preparedScript)
	preparedScript = linked.script
	refWarnings = append(refWarnings, linked.warnings...)
	refIssues = append(refIssues, linked.issues...)
	issues := append(
		s.transientStaticIssues(script, preparedScript, trusted),
		refIssues...,
	)
	warnings := append(validationWarnings(preparedScript), refWarnings...)
	return preparedScript, issues, warnings, actionGraphDigest, linked.checks, true
}

// applyLinkedDataPoolReplayReadiness makes a script validation's replay
// preflight judge the script's linked data pools as a replay start would
// refuse them, without reading their rows: the dashboard's JSON editor
// validates its draft on edits, so this check reads only each data pool's
// record and an active-row count. A link that must be chosen again, a data
// pool that is missing, in another project, archived or without active rows
// fails the data source check and the preflight; the columns the script
// reads are checked against the rows when the replay starts. Validity of the
// script itself is unchanged: an unservable link blocks replays and runs,
// not saves.
//
// It judges the script as validated, not the copy a replay prepares: that
// preparation resolves object-repository selectors and checks script
// content, and changes none of what is judged here (the data sources, their
// data pool ids and the script's project).
func (s *Server) applyLinkedDataPoolReplayReadiness(response *scriptValidationResponse, script *dsl.Script) {
	if s == nil || response == nil || response.Preflight == nil || script == nil || !dsl.ScriptHasDataPoolLinks(script) {
		return
	}
	var linkStore dataPoolPersistence
	if s.store != nil {
		linkStore = s.store
	}
	issues, checks := linkedDataPoolReadiness(linkStore, script)
	preflight := response.Preflight
	if len(issues) > 0 {
		preflight.Valid = false
		preflight.Issues = appendUniqueStrings(preflight.Issues, issues...)
		preflight.DataSourceIssues = appendUniqueStrings(preflight.DataSourceIssues, issues...)
		for index := range preflight.Checks {
			if preflight.Checks[index].ID == "data_sources" {
				preflight.Checks[index].Status = "fail"
				preflight.Checks[index].Detail = replayDataSourceDetail(script, preflight.DataSourceIssues)
			}
		}
	}
	preflight.Checks = append(preflight.Checks, checks...)
}

// replayExecutionFenceError preserves the more specific replay-session lease
// failure when its watcher also canceled the derived worker context. Execution
// leadership is checked second so callers are not told to retry a session ID
// whose integrity reservation was actually lost.
func replayExecutionFenceError(executionCtx context.Context, leaseSignal *replaySessionLeaseSignal) error {
	if leaseErr := leaseSignal.failureOrExpired(time.Now()); leaseErr != nil {
		return leaseErr
	}
	if executionCtx != nil && executionCtx.Err() != nil {
		return errNotExecutionLeader
	}
	return nil
}

func (s *Server) configureReplaySessionReservations() {
	if s == nil {
		return
	}
	s.replaySessionMu.Lock()
	if s.replaySessionReservations == nil {
		s.replaySessionReservations = make(map[string]replaySessionReservation)
	}
	s.replaySessionMu.Unlock()
	if s.browserReplay != nil {
		s.browserReplay.setSessionIDReserver(s.reserveReplaySessionIDContext)
	}
	// Only scale-out leases browser recording sessions durably (SO-04): HA
	// without scale-out keeps recordings process-local, as before.
	if s.browserRecording != nil && s.scaleOutEnabled {
		s.browserRecording.SetSessionIDReserver(func(ctx context.Context, requested, projectID string) (string, func(), recordbridge.SessionLease, error) {
			id, release, signal, err := s.reserveReplaySessionIDContext(ctx, requested, projectID)
			if signal == nil {
				return id, release, nil, err
			}
			return id, release, signal, err
		})
	}
	if s.scriptDebug != nil {
		s.scriptDebug.setSessionIDReserver(s.reserveReplaySessionIDContext)
	}
}

// reserveReplaySessionID claims a session ID in two phases so the process-wide
// replaySessionMu is never held across the durable lease store's network round-trips:
// the ID is first reserved locally as a pending entry under the mutex (which
// keeps two concurrent local callers from claiming the same ID and counts the
// caller against capacity), then the durable lease is acquired with the mutex
// released, and finally the pending entry is activated — or fully removed when
// the durable acquire fails.
func (s *Server) reserveReplaySessionID(requested, projectID string) (string, func(), *replaySessionLeaseSignal, error) {
	return s.reserveReplaySessionIDContext(context.Background(), requested, projectID)
}

func (s *Server) reserveReplaySessionIDContext(executionCtx context.Context, requested, projectID string) (string, func(), *replaySessionLeaseSignal, error) {
	if executionCtx == nil {
		executionCtx = context.Background()
	}
	projectID = normalizeProjectID(projectID)
	generated := requested == ""
	for {
		sessionID, ownerToken, err := s.pendReplaySessionIDLocally(requested, projectID)
		if err != nil {
			return "", nil, nil, err
		}
		claimedID, release, leaseSignal, err := s.activatePendingReplaySessionID(executionCtx, sessionID, ownerToken, projectID)
		if err != nil {
			if generated && errors.Is(err, errReplaySessionIDConflict) {
				// Another controller owns this generated UUID durably; roll a new one.
				continue
			}
			return "", nil, nil, err
		}
		return claimedID, release, leaseSignal, nil
	}
}

// pendReplaySessionIDLocally inserts a pending reservation for the requested
// (or a freshly generated) session ID while holding only the in-memory mutex.
// Pending entries participate in conflict detection and capacity counting
// exactly like active ones, and are removed only by their owner.
func (s *Server) pendReplaySessionIDLocally(requested, projectID string) (string, string, error) {
	ownerToken := uuid.New().String()
	s.replaySessionMu.Lock()
	defer s.replaySessionMu.Unlock()
	if s.replaySessionReservations == nil {
		s.replaySessionReservations = make(map[string]replaySessionReservation)
	}
	s.pruneExpiredReplaySessionReservationsLocked(time.Now())
	if requested != "" {
		if _, exists := s.replaySessionReservations[requested]; exists {
			return "", "", errReplaySessionIDConflict
		}
	}
	if s.replaySessionProjectCountLocked(projectID) >= maxReplaySessionReservationsPerProject {
		return "", "", errReplaySessionProjectCapacity
	}
	if s.replaySessionActiveCountLocked() >= maxReplaySessionReservations {
		return "", "", errReplaySessionCapacity
	}
	sessionID := requested
	if sessionID == "" {
		for {
			sessionID = uuid.New().String()
			if _, exists := s.replaySessionReservations[sessionID]; !exists {
				break
			}
		}
	}
	s.replaySessionReservations[sessionID] = replaySessionReservation{
		ownerToken: ownerToken,
		projectID:  projectID,
		state:      replaySessionReservationPending,
	}
	return sessionID, ownerToken, nil
}

func (s *Server) removePendingReplaySessionID(sessionID, ownerToken string) {
	s.replaySessionMu.Lock()
	reservation, ok := s.replaySessionReservations[sessionID]
	if ok && reservation.ownerToken == ownerToken && reservation.state == replaySessionReservationPending {
		delete(s.replaySessionReservations, sessionID)
	}
	s.replaySessionMu.Unlock()
}

// replaySessionReservationCountsAgainstCapacity reports whether a reservation
// consumes an in-flight slot. Pending entries count so a burst of concurrent
// callers cannot exceed capacity while their durable acquires are in flight.
func replaySessionReservationCountsAgainstCapacity(reservation replaySessionReservation) bool {
	return reservation.state == replaySessionReservationActive || reservation.state == replaySessionReservationPending
}

func (s *Server) replaySessionProjectCountLocked(projectID string) int {
	projectID = normalizeProjectID(projectID)
	count := 0
	for _, reservation := range s.replaySessionReservations {
		if reservation.projectID == projectID && replaySessionReservationCountsAgainstCapacity(reservation) {
			count++
		}
	}
	return count
}

func (s *Server) replaySessionActiveCountLocked() int {
	count := 0
	for _, reservation := range s.replaySessionReservations {
		if replaySessionReservationCountsAgainstCapacity(reservation) {
			count++
		}
	}
	return count
}

func (s *Server) pruneExpiredReplaySessionReservationsLocked(now time.Time) {
	for id, reservation := range s.replaySessionReservations {
		if reservation.state == replaySessionReservationRetained && !reservation.expiresAt.IsZero() && !now.Before(reservation.expiresAt) {
			delete(s.replaySessionReservations, id)
		}
	}
}

// activatePendingReplaySessionID performs durable lease acquisition, when supported, for
// a locally pended session ID without holding replaySessionMu across the store
// round-trips, then flips the pending entry to active. Every failure path
// removes the pending entry so a failed acquire leaves no local residue.
func (s *Server) activatePendingReplaySessionID(executionCtx context.Context, sessionID, ownerToken, projectID string) (string, func(), *replaySessionLeaseSignal, error) {
	ttl := s.replaySessionLeaseTTL
	if ttl <= 0 {
		ttl = defaultReplaySessionLeaseTTL
	}
	var (
		leaseStore               replaySessionLeaseStore
		leaseSignal              *replaySessionLeaseSignal
		renewStop                context.CancelFunc
		renewDone                chan struct{}
		leadershipCtx            context.Context
		releaseLeadershipContext context.CancelFunc
	)
	// A retained artifact outlives its controller and protects the same namespace
	// in both HA and single-controller deployments. Use durable ownership whenever
	// the store supports it; local-only adapters retain their existing behavior.
	availableStore, supportsDurable := s.store.(replaySessionLeaseStore)
	useDurable := s.haExecution || (supportsDurable && availableStore != nil)
	if useDurable {
		leadershipCtx, releaseLeadershipContext = context.WithCancel(executionCtx)
	}
	fail := func(err error) (string, func(), *replaySessionLeaseSignal, error) {
		if releaseLeadershipContext != nil {
			releaseLeadershipContext()
			releaseLeadershipContext = nil
		}
		s.removePendingReplaySessionID(sessionID, ownerToken)
		return "", nil, nil, err
	}
	leaseStartedAt := time.Now()
	if useDurable {
		leaseStore = availableStore
		if !supportsDurable || leaseStore == nil {
			return fail(errReplaySessionLeaseUnavailable)
		}
		executionSlot := 0
		executionLeaseOwner := ""
		if s.leadership != nil {
			executionSlot, _, executionLeaseOwner, _ = s.leadership.executionLeaseSlotAndTermWithName()
		} else if s.runner != nil {
			executionSlot = s.runner.runnerExecutionSlot()
		}
		if !s.haExecution {
			executionLeaseOwner = ""
		}
		ctx, cancel := context.WithTimeout(leadershipCtx, replaySessionLeaseOperationTimeout(ttl))
		var (
			result storage.ReplaySessionLeaseAcquireResult
			err    error
		)
		if slotStore, ok := leaseStore.(slotAwareReplaySessionLeaseStore); ok && (executionSlot > 0 || executionLeaseOwner != "") {
			result, err = slotStore.TryAcquireReplaySessionLeaseWithSlot(ctx, sessionID, ownerToken, projectID, ttl, maxReplaySessionReservations, maxReplaySessionReservationsPerProject, executionSlot, executionLeaseOwner)
		} else {
			result, err = leaseStore.TryAcquireReplaySessionLease(ctx, sessionID, ownerToken, projectID, ttl, maxReplaySessionReservations, maxReplaySessionReservationsPerProject)
		}
		cancel()
		if err != nil {
			slog.Error("distributed replay session reservation failed", "session_id", sessionID, "project_id", projectID, "error", err)
			return fail(errReplaySessionLeaseUnavailable)
		}
		switch result {
		case storage.ReplaySessionLeaseAcquired:
		case storage.ReplaySessionLeaseConflict:
			return fail(errReplaySessionIDConflict)
		case storage.ReplaySessionLeaseGlobalCapacity:
			return fail(errReplaySessionCapacity)
		case storage.ReplaySessionLeaseProjectCapacity:
			return fail(errReplaySessionProjectCapacity)
		default:
			return fail(errReplaySessionLeaseUnavailable)
		}
		if leadershipCtx.Err() != nil {
			releaseCtx, releaseCancel := context.WithTimeout(context.Background(), replaySessionLeaseOperationTimeout(ttl))
			_, _ = leaseStore.ReleaseReplaySessionLease(releaseCtx, sessionID, ownerToken, projectID)
			releaseCancel()
			if !s.haExecution {
				return fail(leadershipCtx.Err())
			}
			return fail(errNotExecutionLeader)
		}
		if !time.Now().Before(leaseStartedAt.Add(ttl)) {
			releaseCtx, releaseCancel := context.WithTimeout(context.Background(), replaySessionLeaseOperationTimeout(ttl))
			_, _ = leaseStore.ReleaseReplaySessionLease(releaseCtx, sessionID, ownerToken, projectID)
			releaseCancel()
			return fail(errReplaySessionLeaseUnavailable)
		}
		leaseSignal = newReplaySessionLeaseSignal()
		leaseSignal.setValidUntil(leaseStartedAt.Add(ttl))
		renewCtx, cancelRenewal := context.WithCancel(leadershipCtx)
		renewStop = cancelRenewal
		renewDone = make(chan struct{})
		go s.renewReplaySessionLease(renewCtx, leadershipCtx, renewDone, leaseSignal, leaseStore, sessionID, ownerToken, projectID, ttl, leaseStartedAt)
	}

	if leaseSignal == nil {
		leaseSignal = newReplaySessionLeaseSignal()
	}
	s.replaySessionMu.Lock()
	reservation, ok := s.replaySessionReservations[sessionID]
	if ok && reservation.ownerToken == ownerToken && reservation.state == replaySessionReservationPending {
		reservation.state = replaySessionReservationActive
		s.replaySessionReservations[sessionID] = reservation
	} else {
		ok = false
	}
	s.replaySessionMu.Unlock()
	if !ok {
		// Defensive: nothing else removes a pending entry, but if it vanished the
		// durable lease must not leak.
		if renewStop != nil {
			renewStop()
			<-renewDone
		}
		if leaseStore != nil {
			releaseCtx, releaseCancel := context.WithTimeout(context.Background(), replaySessionLeaseOperationTimeout(ttl))
			_, _ = leaseStore.ReleaseReplaySessionLease(releaseCtx, sessionID, ownerToken, projectID)
			releaseCancel()
		}
		if releaseLeadershipContext != nil {
			releaseLeadershipContext()
		}
		return "", nil, nil, errReplaySessionLeaseUnavailable
	}
	var lifecycleMu sync.Mutex
	lifecycleState := replaySessionReservationActive
	stopRenewal := func() {
		if renewStop != nil {
			renewStop()
			<-renewDone
			renewStop = nil
		}
	}
	detachLeadership := func() {
		if releaseLeadershipContext != nil {
			releaseLeadershipContext()
			releaseLeadershipContext = nil
		}
	}
	deleteLocal := func(state string) {
		s.replaySessionMu.Lock()
		reservation, ok := s.replaySessionReservations[sessionID]
		if ok && reservation.ownerToken == ownerToken && reservation.state == state {
			delete(s.replaySessionReservations, sessionID)
		}
		s.replaySessionMu.Unlock()
	}
	release := func() {
		lifecycleMu.Lock()
		defer lifecycleMu.Unlock()
		if lifecycleState != replaySessionReservationActive {
			return
		}
		stopRenewal()
		if leaseStore != nil {
			ctx, cancel := context.WithTimeout(context.Background(), replaySessionLeaseOperationTimeout(ttl))
			_, err := leaseStore.ReleaseReplaySessionLease(ctx, sessionID, ownerToken, projectID)
			cancel()
			if err != nil {
				slog.Error("distributed replay session release failed", "session_id", sessionID, "project_id", projectID, "error", err)
			}
		}
		detachLeadership()
		deleteLocal(replaySessionReservationActive)
		lifecycleState = "released"
	}
	leaseSignal.retainForTerminalFn = func(retentionTTL time.Duration) error {
		lifecycleMu.Lock()
		defer lifecycleMu.Unlock()
		if lifecycleState == replaySessionReservationRetained {
			return nil
		}
		if lifecycleState != replaySessionReservationActive {
			leaseSignal.fail(errReplaySessionLeaseLost)
			return errReplaySessionLeaseLost
		}
		stopRenewal()
		if leadershipCtx != nil && leadershipCtx.Err() != nil {
			leaseSignal.fail(errReplaySessionLeaseLost)
			if leaseStore != nil {
				ctx, cancel := context.WithTimeout(context.Background(), replaySessionLeaseOperationTimeout(ttl))
				_, _ = leaseStore.ReleaseReplaySessionLease(ctx, sessionID, ownerToken, projectID)
				cancel()
			}
			detachLeadership()
			deleteLocal(replaySessionReservationActive)
			lifecycleState = "released"
			return errReplaySessionLeaseLost
		}
		if err := leaseSignal.failureOrExpired(time.Now()); err != nil {
			if leaseStore != nil {
				ctx, cancel := context.WithTimeout(context.Background(), replaySessionLeaseOperationTimeout(ttl))
				_, _ = leaseStore.ReleaseReplaySessionLease(ctx, sessionID, ownerToken, projectID)
				cancel()
			}
			deleteLocal(replaySessionReservationActive)
			detachLeadership()
			lifecycleState = "released"
			return err
		}
		retentionTTL = replaySessionTerminalTTL(retentionTTL)
		// Anchor the local publication fence before the durable operation. The
		// database writes its expiry later than this instant, so this deadline is
		// conservative even when the controller and database wall clocks differ.
		retentionStartedAt := time.Now()
		if leaseStore != nil {
			retainParent := context.Background()
			if leadershipCtx != nil {
				retainParent = context.WithoutCancel(leadershipCtx)
			}
			ctx, cancel := context.WithTimeout(retainParent, replaySessionLeaseOperationTimeout(ttl))
			retained, err := leaseStore.RetainReplaySessionLease(ctx, sessionID, ownerToken, projectID, retentionTTL)
			cancel()
			if err != nil || !retained || (leadershipCtx != nil && leadershipCtx.Err() != nil) {
				leaseSignal.fail(errReplaySessionLeaseLost)
				releaseCtx, releaseCancel := context.WithTimeout(context.Background(), replaySessionLeaseOperationTimeout(ttl))
				_, _ = leaseStore.ReleaseReplaySessionLease(releaseCtx, sessionID, ownerToken, projectID)
				releaseCancel()
				deleteLocal(replaySessionReservationActive)
				detachLeadership()
				lifecycleState = "released"
				if err != nil {
					slog.Error("distributed replay session retention failed", "session_id", sessionID, "project_id", projectID, "error", err)
				}
				return errReplaySessionLeaseLost
			}
		}
		expiresAt := retentionStartedAt.Add(retentionTTL)
		s.replaySessionMu.Lock()
		reservation, ok := s.replaySessionReservations[sessionID]
		if ok && reservation.ownerToken == ownerToken && reservation.state == replaySessionReservationActive {
			reservation.state = replaySessionReservationRetained
			reservation.expiresAt = expiresAt
			s.replaySessionReservations[sessionID] = reservation
		}
		s.replaySessionMu.Unlock()
		leaseSignal.setValidUntil(expiresAt)
		detachLeadership()
		lifecycleState = replaySessionReservationRetained
		return nil
	}
	leaseSignal.releaseRetainedIDFn = func() {
		lifecycleMu.Lock()
		defer lifecycleMu.Unlock()
		if lifecycleState != replaySessionReservationRetained {
			return
		}
		if leaseStore != nil {
			ctx, cancel := context.WithTimeout(context.Background(), replaySessionLeaseOperationTimeout(ttl))
			_, err := leaseStore.ReleaseRetainedReplaySessionLease(ctx, sessionID, ownerToken, projectID)
			cancel()
			if err != nil {
				slog.Error("distributed replay session tombstone release failed", "session_id", sessionID, "project_id", projectID, "error", err)
			}
		}
		deleteLocal(replaySessionReservationRetained)
		lifecycleState = "released"
	}
	leaseSignal.releaseAllFn = func() {
		lifecycleMu.Lock()
		defer lifecycleMu.Unlock()
		if lifecycleState == "released" {
			return
		}
		stopRenewal()
		state := lifecycleState
		if leaseStore != nil {
			ctx, cancel := context.WithTimeout(context.Background(), replaySessionLeaseOperationTimeout(ttl))
			var err error
			switch state {
			case replaySessionReservationActive:
				_, err = leaseStore.ReleaseReplaySessionLease(ctx, sessionID, ownerToken, projectID)
			case replaySessionReservationRetained:
				_, err = leaseStore.ReleaseRetainedReplaySessionLease(ctx, sessionID, ownerToken, projectID)
			}
			cancel()
			if err != nil {
				slog.Error("distributed replay session shutdown release failed", "session_id", sessionID, "project_id", projectID, "state", state, "error", err)
			}
		}
		deleteLocal(state)
		leaseSignal.clearValidUntil()
		detachLeadership()
		lifecycleState = "released"
	}
	if leaseStore != nil && s.replayArtifacts != nil {
		leaseSignal.artifactPublisher = &boundReplayArtifactPublisher{runtime: s.replayArtifacts, id: sessionID, project: projectID, owner: ownerToken}
	}
	return sessionID, release, leaseSignal, nil
}

func (s *Server) renewReplaySessionLease(
	ctx context.Context,
	leadershipCtx context.Context,
	done chan<- struct{},
	leaseSignal *replaySessionLeaseSignal,
	store replaySessionLeaseStore,
	sessionID, ownerToken, projectID string,
	ttl time.Duration,
	leaseStartedAt time.Time,
) {
	defer close(done)
	validUntil := leaseStartedAt.Add(ttl)
	nextRenewal := leaseStartedAt.Add(ttl / 3)
	for {
		delay := time.Until(nextRenewal)
		if delay < 0 {
			delay = 0
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			if leadershipCtx != nil && leadershipCtx.Err() != nil {
				leaseSignal.fail(errReplaySessionLeaseLost)
			}
			return
		case <-timer.C:
		}

		renewalStartedAt := time.Now()
		renewCtx, cancel := context.WithDeadline(ctx, validUntil)
		renewed, err := store.RenewReplaySessionLease(renewCtx, sessionID, ownerToken, projectID, ttl)
		cancel()
		if ctx.Err() != nil {
			if leadershipCtx != nil && leadershipCtx.Err() != nil {
				leaseSignal.fail(errReplaySessionLeaseLost)
			}
			return
		}
		if err == nil && renewed && time.Now().Before(validUntil) {
			// Anchoring to the start of the confirmed renewal request is
			// conservative: the database expiry was written later than this local
			// monotonic deadline, never earlier because of controller clock skew.
			validUntil = renewalStartedAt.Add(ttl)
			leaseSignal.setValidUntil(validUntil)
			nextRenewal = renewalStartedAt.Add(ttl / 3)
			continue
		}
		if err != nil && time.Now().Before(validUntil) {
			// A store error is indistinguishable from a network blip; while the
			// previously confirmed lease still has local validity headroom, retry
			// instead of irreversibly fencing the session. Only a confirmed
			// ownership loss (renewed=false) or exhausted validity is terminal.
			slog.Warn("distributed replay session lease renewal failed; retrying within the validity window",
				"session_id", sessionID, "project_id", projectID, "valid_until", validUntil, "error", err)
			nextRenewal = time.Now().Add(replaySessionLeaseRenewRetryInterval(ttl))
			continue
		}
		if err == nil && !renewed {
			err = errors.New("lease ownership or expiry fence no longer matches")
		} else if err == nil {
			err = errors.New("lease renewal completed after the local validity deadline")
		} else {
			err = fmt.Errorf("lease renewal still failing at the local validity deadline: %w", err)
		}
		slog.Error("distributed replay session lease lost", "session_id", sessionID, "project_id", projectID, "error", err)
		leaseSignal.fail(fmt.Errorf("%w", errReplaySessionLeaseLost))
		return
	}
}

// replaySessionLeaseRenewRetryInterval spaces transient-failure retries so
// several attempts fit inside the remaining validity window (renewal first
// fires at ttl/3, leaving 2*ttl/3 of headroom).
func replaySessionLeaseRenewRetryInterval(ttl time.Duration) time.Duration {
	interval := ttl / 12
	if interval > 2*time.Second {
		interval = 2 * time.Second
	}
	if interval < 25*time.Millisecond {
		interval = 25 * time.Millisecond
	}
	return interval
}

func replaySessionLeaseOperationTimeout(ttl time.Duration) time.Duration {
	timeout := defaultReplaySessionLeaseTimeout
	if half := ttl / 2; half > 0 && half < timeout {
		timeout = half
	}
	if timeout <= 0 {
		return time.Millisecond
	}
	return timeout
}

// prepareTransientExecutableScript clones and sanitizes a replay, debugger, or
// browser draft before execution while preserving literal DSL credentials
// without forcing pre-execution secret bindings: nothing a script carries is a
// secret. Runtime redaction scrubs those literals from outputs, traces, HARs,
// and logs only when the script sets config.log.redact_run_evidence to true;
// secret-store values are always scrubbed.
func prepareTransientExecutableScript(
	w http.ResponseWriter,
	script *dsl.Script,
	trustedPreservedImport ...bool,
) (*dsl.Script, bool) {
	trusted := len(trustedPreservedImport) > 0 && trustedPreservedImport[0]
	candidate := cloneScriptDefinition(script)
	if candidate == nil {
		writeError(w, http.StatusBadRequest, "failed to prepare script for replay")
		return nil, false
	}
	stripImportDraftAttestation(candidate)
	if err := sanitizePersistentImportReviewSurfaces(candidate); err != nil {
		writeError(w, http.StatusBadRequest, "failed to sanitize imported script review evidence")
		return nil, false
	}
	if err := reconcileMaskedScriptSecretsWithTrust(candidate, nil, trusted); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return nil, false
	}
	return candidate, true
}

func (s *Server) broadcastReplayProgress(replaySessionID string, scriptID string, projectID string, event engine.ReplayProgressEvent) {
	message := map[string]any{
		"type":              event.Type,
		"event_id":          event.EventID,
		"replay_session_id": replaySessionID,
		"script_id":         scriptID,
		"project_id":        projectID,
		"timestamp":         event.Timestamp,
	}
	if event.EventIndex >= 0 {
		message["event_index"] = event.EventIndex
	}
	if event.Event != nil {
		message["event"] = event.Event
	}
	if event.Action != nil {
		message["action"] = event.Action
	}
	if event.Report != nil {
		message["report"] = event.Report
	}
	s.hub.BroadcastJSON(message)
}

// replayIgnoreThinkTime is whether a replay or debug start skips think time.
// An explicit request value wins; a runtime override that names think time
// takes the overridden script's setting (type none skips); otherwise the debug
// default skips it.
func replayIgnoreThinkTime(script *dsl.Script, overrides *RuntimeSettingsOverride, explicit *bool) bool {
	if explicit != nil {
		return *explicit
	}
	if script != nil && runtimeOverridesSpecifiesThinkTime(overrides) {
		return strings.EqualFold(strings.TrimSpace(script.Config.ThinkTime.Type), "none")
	}
	return true
}

// replayIterations is the action-phase iteration count a replay or debug
// start runs (0 runs one). An explicit request value wins; a runtime override
// that names the iteration count takes the overridden script's count. A count
// outside 0..maxScriptDebugIterations is refused.
func replayIterations(script *dsl.Script, overrides *RuntimeSettingsOverride, explicit int) (int, error) {
	iterations := explicit
	if iterations == 0 && script != nil && runtimeOverridesSpecifiesIterations(overrides) && script.Config.RunLogic.Iterations > 0 {
		iterations = script.Config.RunLogic.Iterations
	}
	if iterations < 0 || iterations > maxScriptDebugIterations {
		return 0, errors.New(scriptDebugIterationsError)
	}
	return iterations, nil
}

// runtimeOverrideAppliedPaths lists the paths a replay or debug runtime
// override applies (override_fields, or the sections a v1 row sets), for the
// audit trail and the session record. Values never appear.
func runtimeOverrideAppliedPaths(overrides *RuntimeSettingsOverride) []string {
	paths := resolveEffectiveOverrideFields(overrides)
	if len(paths) == 0 {
		return nil
	}
	return slices.Clone(paths)
}
