package api

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/runcontract"
)

// Authoring-time calibration probes one stored script from the goal worksheet
// so its author sees the receipt before saving the scenario. It is the
// pre-run probe with short steps (about 4 s and 5 s, at most about 15 s), run
// on the controller like the script debugger, under the same script
// preparation, outbound policy and secrets, at most a few at a time.
// goalCalibrationAuthoringTimeout bounds one editor probe, after its app
// upload.
const goalCalibrationAuthoringTimeout = 2 * time.Minute

var (
	goalCalibrationAuthoringTiming = goalCalibrationTiming{Step1: 4 * time.Second, Step1Max: 10 * time.Second, Step2: 5 * time.Second, HeadroomPct: goalCalibrationDefaultHeadroomPct}
	// goalCalibrationAuthoringSlots bounds concurrent authoring probes on a
	// controller; a full controller answers 503 with Retry-After.
	goalCalibrationAuthoringSlots = make(chan struct{}, 2)
)

// goalCalibrationAuthoringMaxPeakTPS bounds the peak a probe is sized for:
// the probe itself never exceeds 50 TPS, but the fit is only meaningful for
// plausible targets.
const goalCalibrationAuthoringMaxPeakTPS = 1_000_000

// GoalCalibrationProbeRequest asks to calibrate one stored script for a goal
// group.
type GoalCalibrationProbeRequest struct {
	// Group names the scenario group the receipt is for (optional).
	Group string `json:"group,omitempty"`
	// PeakTPS is the group's peak throughput target, in transactions/s.
	PeakTPS float64 `json:"peak_tps"`
	// MaxVUsers is the group's share of the run's VUser limit (0: none).
	MaxVUsers int `json:"max_vusers,omitempty"`
	// HeadroomPct is the scenario's calibration headroom (0–200; omitted:
	// 25), so the receipt fits the run that will use it.
	HeadroomPct *float64 `json:"headroom_pct,omitempty"`
	// DryRun returns what the probe would do, and which hosts it would send
	// traffic to, without sending any.
	DryRun bool `json:"dry_run,omitempty"`
	// ExpectedContentRevision is the content_revision a dry run returned.
	// A probe requires it, so it sends traffic only to the hosts that dry run
	// listed: a script changed since answers 409.
	ExpectedContentRevision *string `json:"expected_content_revision,omitempty"`
	// ExpectedTargetHosts are the target_hosts the dry run listed and the
	// author confirmed. A probe requires them and answers 409 when the hosts
	// it would contact differ (for example, after a host secret changed).
	ExpectedTargetHosts []string `json:"expected_target_hosts,omitempty"`
}

// GoalCalibrationProbeStep is one probe step a calibration would run.
type GoalCalibrationProbeStep struct {
	Step    int     `json:"step"`
	TPS     float64 `json:"tps"`
	Seconds int     `json:"seconds"`
}

// GoalCalibrationProbeResponse is a dry run's plan or a probe's receipt.
type GoalCalibrationProbeResponse struct {
	ScriptID string `json:"script_id"`
	DryRun   bool   `json:"dry_run,omitempty"`
	// ContentRevision is the stored script revision planned and probed.
	ContentRevision string `json:"content_revision"`
	// TargetHosts are the hosts the probe sends traffic to; HostsIncomplete
	// is set when some targets are only known at run time.
	TargetHosts     []string                   `json:"target_hosts"`
	HostsIncomplete bool                       `json:"hosts_incomplete,omitempty"`
	Steps           []GoalCalibrationProbeStep `json:"steps,omitempty"`
	// DeferredReason says why the script cannot be probed here; it is then
	// calibrated, if at all, when a run starts.
	DeferredReason string                            `json:"deferred_reason,omitempty"`
	Receipt        *runcontract.GoalGroupCalibration `json:"receipt,omitempty"`
}

func (s *Server) runGoalCalibrationProbe(w http.ResponseWriter, r *http.Request) {
	if !s.requireExecutionLeader(w) {
		return
	}
	stored, ok := s.loadAuthorizedReplayStoredScript(w, r)
	if !ok {
		return
	}
	var req GoalCalibrationProbeRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	if !(req.PeakTPS > 0) || math.IsInf(req.PeakTPS, 0) || req.PeakTPS > goalCalibrationAuthoringMaxPeakTPS {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("peak_tps must be greater than 0 and at most %d", goalCalibrationAuthoringMaxPeakTPS))
		return
	}
	if err := validateGoalCalibrationConfig(&runcontract.GoalCalibrationConfig{HeadroomPct: req.HeadroomPct}); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if req.MaxVUsers < 0 {
		writeError(w, http.StatusBadRequest, "max_vusers must not be negative")
		return
	}
	req.Group = strings.TrimSpace(req.Group)
	if len(req.Group) > 200 {
		writeError(w, http.StatusBadRequest, "group must be at most 200 characters")
		return
	}
	if !req.DryRun && (req.ExpectedContentRevision == nil || req.ExpectedTargetHosts == nil) {
		writeError(w, http.StatusBadRequest, "expected_content_revision and expected_target_hosts are required: send the content_revision and target_hosts a dry run returned")
		return
	}
	// The plan and the probe each work from one durable revision: a dry run
	// lists the hosts of the revision it returns, and a probe runs only the
	// revision the author confirmed.
	revision, err := s.goalCalibrationContentRevision(stored)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "the stored script revision could not be confirmed")
		return
	}
	if !req.DryRun {
		expected := strings.TrimSpace(*req.ExpectedContentRevision)
		if expected != revision {
			writeJSON(w, http.StatusConflict, AuthoringIdempotencyError{Error: "the stored script changed since calibration was planned; plan it again", Code: scriptDebugRevisionChangedCode})
			return
		}
	}
	if revision != "" {
		if stored, ok = s.pinStoredScriptRevision(w, stored, revision, false); !ok {
			return
		}
	}
	response := GoalCalibrationProbeResponse{ScriptID: stored.ID, DryRun: req.DryRun, ContentRevision: revision, TargetHosts: []string{}}
	groupName := firstNonEmptyString(req.Group, stored.Name)

	// A script the probe cannot run is answered before it is prepared, so
	// nothing (live tables, runners) is attached for it.
	if response.DeferredReason = goalCalibrationDeferReason(engine.GroupConfig{Name: groupName, Script: stored.Script}); response.DeferredReason == "" && goalCalibrationAuthoringNeedsRun(stored.Script.Protocol) {
		response.DeferredReason = "this protocol's runners start only with a run, so it is calibrated when the run starts"
	}
	if response.DeferredReason != "" {
		writeJSON(w, http.StatusOK, response)
		return
	}

	script, trusted, ok := s.bindStoredReplayRequestScript(w, stored, nil, "")
	if !ok {
		return
	}
	prepared, ok := s.prepareReplayOrDebugExecution(r.Context(), w, replayExecutionPrepOptions{
		ScriptID:               stored.ID,
		Script:                 script,
		TrustedPreservedImport: trusted,
		CheckArchivedScript:    true,
	})
	if !ok {
		return
	}
	hosts, hostsIncomplete, hostErr := collectCITargetHosts(prepared.Script, "", prepared.SecretResolver)
	if hostErr != nil {
		response.DeferredReason = "its target hosts are known only while it runs, so it is calibrated when the run starts"
		writeJSON(w, http.StatusOK, response)
		return
	}
	sort.Strings(hosts)
	if hosts != nil {
		response.TargetHosts = hosts
	}
	response.HostsIncomplete = hostsIncomplete
	if !req.DryRun && !slices.Equal(response.TargetHosts, goalCalibrationSortedHosts(req.ExpectedTargetHosts)) {
		writeJSON(w, http.StatusConflict, AuthoringIdempotencyError{Error: "the script's target hosts changed since calibration was planned; plan it again", Code: scriptDebugRevisionChangedCode})
		return
	}
	group := engine.GroupConfig{Name: groupName, Script: prepared.Script, SecretResolver: engine.CacheSecretResolverForRun(prepared.SecretResolver)}
	step1TPS, step2TPS := goalCalibrationStepRates(req.PeakTPS)
	timing := goalCalibrationAuthoringTiming
	timing.HeadroomPct = goalCalibrationHeadroomPct(&runcontract.GoalCalibrationConfig{HeadroomPct: req.HeadroomPct})
	response.Steps = []GoalCalibrationProbeStep{
		// Step 0 is the single warm-up iteration; it ends sooner when the
		// iteration does.
		{Step: 0, TPS: step1TPS, Seconds: int(max(timing.Step1Max, goalCalibrationStep1Length(prepared.Script, step1TPS, timing)).Round(time.Second) / time.Second)},
		{Step: 1, TPS: step1TPS, Seconds: int(goalCalibrationStep1Length(prepared.Script, step1TPS, goalCalibrationAuthoringTiming).Round(time.Second) / time.Second)},
		{Step: 2, TPS: step2TPS, Seconds: int(goalCalibrationAuthoringTiming.Step2 / time.Second)},
	}
	if req.DryRun {
		writeJSON(w, http.StatusOK, response)
		return
	}

	// Before a slot is taken: a long upload must not keep other scripts from
	// being calibrated.
	if _, uploads := deviceAppFile(group.Script); uploads {
		if group.Script, err = deviceAppForRequest(r.Context(), w, group.Script, group.SecretResolver); err != nil {
			writeDeviceAppUploadError(w, err)
			return
		}
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(goalCalibrationAuthoringTimeout + classicReplayErrorWriteGrace))
	}
	select {
	case goalCalibrationAuthoringSlots <- struct{}{}:
		defer func() { <-goalCalibrationAuthoringSlots }()
	default:
		w.Header().Set("Retry-After", "10")
		writeError(w, http.StatusServiceUnavailable, "the controller is already running its limit of calibration probes; try again shortly")
		return
	}
	ctx, release := s.runner.executionOperationContext(r.Context())
	defer release()
	ctx, cancel := context.WithTimeout(ctx, goalCalibrationAuthoringTimeout)
	defer cancel()
	receipt, err := calibrateGoalGroupWithTiming(ctx, group, "authoring-calibration/"+stored.ID, req.PeakTPS, req.MaxVUsers, time.Now, nil, timing)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "calibration was interrupted: "+err.Error())
		return
	}
	// Runs match a worksheet receipt by the library script it measured.
	receipt.ScriptFingerprint = goalCalibrationScriptFingerprint(stored.Script)
	receipt.MeasuredBy = "editor"
	response.Receipt = &receipt
	response.DeferredReason = receipt.DeferredReason
	s.recordAuditEvent(r, "goal_calibration.probe", "success", "script", stored.ID, normalizeProjectID(stored.ProjectID), map[string]any{
		"group":            group.Name,
		"peak_tps":         req.PeakTPS,
		"target_hosts":     response.TargetHosts,
		"content_revision": response.ContentRevision,
		"deferred":         receipt.Deferred,
	})
	writeJSON(w, http.StatusOK, response)
}

// goalCalibrationAuthoringNeedsRun reports protocols whose runners exist only
// for a run (an external JVM, a browser pool), so the worksheet cannot probe
// them.
func goalCalibrationAuthoringNeedsRun(protocol string) bool {
	switch strings.ToLower(strings.TrimSpace(protocol)) {
	case "java_vuser", "browser":
		return true
	}
	return false
}

// goalCalibrationContentRevision is the stored script's durable content
// revision, or "" where the controller keeps no durable revision. A store
// that keeps revisions but cannot be read is an error, never "no revision".
func (s *Server) goalCalibrationContentRevision(stored *StoredScript) (string, error) {
	durable, found, err := s.runner.GetScriptAuthoringDurable(stored.ID)
	if errors.Is(err, errScriptAuthoringUnsupported) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if !found || durable == nil {
		return "", nil
	}
	return durable.ContentRevision, nil
}

func goalCalibrationSortedHosts(hosts []string) []string {
	sorted := slices.Clone(hosts)
	if sorted == nil {
		sorted = []string{}
	}
	sort.Strings(sorted)
	return sorted
}
