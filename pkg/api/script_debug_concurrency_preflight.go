package api

import (
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/engine"
)

type resolvedConcurrencyPlan struct {
	Options                 ScriptDebugConcurrencyOptions
	TerminationMode         string
	Duration                time.Duration
	IterationsPerVUser      int
	SampledVUsers           int
	ThinkTimeIgnore         bool
	IterationCapOverride    bool
	Limits                  ScriptDebugConcurrencyLimits
	Preflight               ScriptDebugConcurrencyPreflightResponse
	GlobalCapacityReached   bool
	ProjectCapacityReached  bool
	AdmissionConflictReason string
}

func effectiveConcurrencyLogLevel(requested string, script *dsl.Script) string {
	if trimmed := strings.TrimSpace(requested); trimmed != "" {
		return normalizeDebugLogLevel(trimmed)
	}
	if script == nil {
		return "info"
	}
	switch strings.ToLower(strings.TrimSpace(script.Config.Log.Level)) {
	case "":
		return "info"
	case "disabled":
		return "error"
	case "standard":
		return "info"
	case "extended":
		return "debug"
	default:
		return normalizeDebugLogLevel(script.Config.Log.Level)
	}
}

func evaluateScriptDebugConcurrencyPreflight(
	manager *ScriptDebugManager,
	projectID string,
	script *dsl.Script,
	req ScriptDebugConcurrencyOptions,
	overrideFields []string,
	logLevel string,
	continueOnError *bool,
	basePreflight *ReplayPreflight,
) resolvedConcurrencyPlan {
	limits := currentScriptDebugConcurrencyLimits()
	resp := ScriptDebugConcurrencyPreflightResponse{
		Valid:     true,
		Preflight: basePreflight,
		Limits:    limits,
	}
	if basePreflight != nil {
		resp.Warnings = appendUniqueStrings(resp.Warnings, basePreflight.Warnings...)
		resp.Issues = appendUniqueStrings(resp.Issues, basePreflight.Issues...)
		if !basePreflight.Valid {
			resp.Valid = false
		}
	}

	addIssue := func(msg string) {
		msg = strings.TrimSpace(msg)
		if msg == "" {
			return
		}
		resp.Valid = false
		resp.Issues = appendUniqueStrings(resp.Issues, msg)
	}
	addWarning := func(msg string) {
		msg = strings.TrimSpace(msg)
		if msg == "" {
			return
		}
		resp.Warnings = appendUniqueStrings(resp.Warnings, msg)
	}

	plan := resolvedConcurrencyPlan{
		Limits: limits,
	}
	if script == nil {
		addIssue("Script is required")
		plan.Preflight = resp
		return plan
	}

	// 1. Protocol compatibility (D4).
	if !isConcurrencyDebugProtocolSupported(script.Protocol) {
		addIssue(fmt.Sprintf("Multi-VUser debug supports HTTP, SOAP, WebSocket, and gRPC scripts (got %q)", script.Protocol))
	}

	// 2. Open workload (S2).
	if strings.EqualFold(dsl.CanonicalWorkloadModel(script.Config.RunLogic.WorkloadModel), "open") {
		addIssue("Open-model workloads require a managed load test and cannot run in multi-VUser debug")
	}

	// 3. Distributed rendezvous and shared live tables (S2).
	if specs, err := dsl.ScriptDistributedRendezvous(script); err != nil {
		addIssue(err.Error())
	} else if len(specs) > 0 {
		addIssue("Distributed rendezvous barriers require a managed multi-generator load test")
	}
	if aliases, err := dsl.ScriptLiveTableAliases(script); err != nil {
		addIssue(err.Error())
	} else if len(aliases) > 0 || dsl.ScriptHasLiveTableLinks(script) {
		addIssue("Live tables are not supported in multi-VUser debug runs; use a script shakeout run to exercise them with several VUsers")
	}

	// 4. VUsers (S4: 2 .. max_vusers).
	if req.VUsers < defaultScriptDebugConcurrencyMinVUsers {
		addIssue(fmt.Sprintf("concurrency.vusers must be between %d and %d", defaultScriptDebugConcurrencyMinVUsers, limits.MaxVUsers))
	} else if req.VUsers > limits.MaxVUsers {
		addIssue(fmt.Sprintf("concurrency.vusers %d exceeds the multi-VUser debug limit of %d", req.VUsers, limits.MaxVUsers))
	}

	// 5. Stop configuration.
	stopMode := strings.ToLower(strings.TrimSpace(req.Stop.Mode))
	switch stopMode {
	case dsl.TerminationDuration:
		if req.Stop.DurationSeconds < 1 || req.Stop.DurationSeconds > limits.MaxDurationSeconds {
			addIssue(fmt.Sprintf("concurrency.stop.duration_seconds must be between 1 and %d", limits.MaxDurationSeconds))
		}
		if req.Stop.IterationsPerVUser != 0 {
			addIssue("concurrency.stop.iterations_per_vuser must be omitted in duration mode")
		}
		plan.TerminationMode = dsl.TerminationDuration
		if req.Stop.DurationSeconds > 0 {
			plan.Duration = time.Duration(req.Stop.DurationSeconds) * time.Second
		}
	case dsl.TerminationIterations:
		if req.Stop.IterationsPerVUser < 1 || req.Stop.IterationsPerVUser > limits.MaxIterations {
			addIssue(fmt.Sprintf("concurrency.stop.iterations_per_vuser must be between 1 and %d", limits.MaxIterations))
		}
		if req.Stop.DurationSeconds != 0 {
			addIssue("concurrency.stop.duration_seconds must be omitted in iterations mode")
		}
		if script.Config.RunLogic.GlobalIterations != 0 || script.Config.RunLogic.MaxTransactions != 0 {
			addIssue("Iteration termination cannot combine with run_logic.global_iterations or run_logic.max_transactions")
		}
		plan.TerminationMode = dsl.TerminationIterations
		plan.IterationsPerVUser = req.Stop.IterationsPerVUser
	default:
		addIssue("concurrency.stop.mode must be duration or iterations")
	}

	// 6. Ramp-up bounds.
	if req.RampUpSeconds < 0 || req.RampUpSeconds > defaultScriptDebugConcurrencyMaxRampUpSeconds {
		addIssue(fmt.Sprintf("concurrency.ramp_up_seconds must be between 0 and %d", defaultScriptDebugConcurrencyMaxRampUpSeconds))
	} else if stopMode == dsl.TerminationDuration && req.Stop.DurationSeconds > 0 && req.RampUpSeconds >= req.Stop.DurationSeconds {
		addIssue("concurrency.ramp_up_seconds must be strictly less than stop.duration_seconds in duration mode")
	}

	// 7. Think-time policy ("script" default | "ignore").
	thinkMode := strings.ToLower(strings.TrimSpace(req.ThinkTime))
	if thinkMode == "" {
		thinkMode = "script"
	}
	if thinkMode != "script" && thinkMode != "ignore" {
		addIssue("concurrency.think_time must be script or ignore")
	}
	thinkIgnore := thinkMode == "ignore" || script.Config.ThinkTime.Ignore || strings.EqualFold(strings.TrimSpace(script.Config.ThinkTime.Type), "none")
	plan.ThinkTimeIgnore = thinkIgnore

	// 8. Sampled VUsers (1..10 and <= vusers, default min(3, vusers)).
	var sampledVUsers int
	if req.Capture.SampledVUsers == nil {
		if req.VUsers >= defaultScriptDebugConcurrencyMinVUsers {
			sampledVUsers = min(req.VUsers, defaultScriptDebugConcurrencyDefaultSampled)
		}
	} else {
		requested := *req.Capture.SampledVUsers
		if requested < defaultScriptDebugConcurrencyMinSampled || requested > defaultScriptDebugConcurrencyMaxSampled {
			addIssue(fmt.Sprintf("concurrency.capture.sampled_vusers must be between %d and %d", defaultScriptDebugConcurrencyMinSampled, defaultScriptDebugConcurrencyMaxSampled))
		} else if req.VUsers > 0 && requested > req.VUsers {
			addIssue(fmt.Sprintf("concurrency.capture.sampled_vusers (%d) cannot exceed vusers (%d)", requested, req.VUsers))
		} else {
			sampledVUsers = requested
		}
	}
	plan.SampledVUsers = sampledVUsers

	// 9. Active concurrency admission check (project and global limits).
	if manager != nil {
		if reason, globalCap, projectCap := manager.concurrencyAdmissionProblem(projectID, limits); reason != "" {
			plan.GlobalCapacityReached = globalCap
			plan.ProjectCapacityReached = projectCap
			plan.AdmissionConflictReason = reason
			addIssue(reason)
		}
	}

	// 10. Effective settings & duration override notice (S1).
	effectiveIterationCap := script.Config.RunLogic.Iterations
	if stopMode == dsl.TerminationDuration {
		if script.Config.RunLogic.Iterations > 0 {
			plan.IterationCapOverride = true
			addWarning(fmt.Sprintf("Duration mode ignores the script's %d-iteration cap per VUser so VUsers continue iterating until the duration ends.", script.Config.RunLogic.Iterations))
		}
		effectiveIterationCap = 0
	} else if stopMode == dsl.TerminationIterations && req.Stop.IterationsPerVUser > 0 {
		effectiveIterationCap = req.Stop.IterationsPerVUser
	}
	if thinkMode == "ignore" && !script.Config.ThinkTime.Ignore && !strings.EqualFold(strings.TrimSpace(script.Config.ThinkTime.Type), "none") {
		addWarning("Think time is ignored for this multi-VUser debug run.")
	} else if script.Config.ThinkTime.Ignore || strings.EqualFold(strings.TrimSpace(script.Config.ThinkTime.Type), "none") {
		addWarning("Script think time is disabled.")
	}
	if stopMode == dsl.TerminationDuration && req.Stop.DurationSeconds > 0 {
		if pacingMs := estimatedMaxPacingMs(script.Config.Pacing); pacingMs > int64(req.Stop.DurationSeconds)*1000 {
			addWarning(fmt.Sprintf("Configured pacing (%d ms) exceeds the %ds debug duration; VUsers may execute only one iteration.", pacingMs, req.Stop.DurationSeconds))
		}
	}
	if scriptHasRandomParameterOrSource(script) {
		addWarning("Script uses random parameter or data-source selection; multi-VUser debug runs are not reproducibly seeded.")
	}

	// 11. Unique data allocation feasibility & data requirements.
	if (len(script.Parameters) > 0 || len(script.DataSources) > 0) && req.VUsers > 0 {
		dataProvider, dpErr := engine.NewDataProvider(script.DataSources)
		if dpErr != nil {
			addIssue(fmt.Sprintf("Data sources cannot be loaded: %v", dpErr))
		} else {
			evalIterations := req.Stop.IterationsPerVUser
			if stopMode != dsl.TerminationIterations || evalIterations <= 0 {
				evalIterations = 1
			}
			effectiveUpdateOf := engine.EffectiveParameterUpdateLookup(script.Parameters)
			for _, p := range script.Parameters {
				if !dsl.AllocatesUniqueRows(p) || dsl.CanonicalParameterType(p.Type) == "counter" {
					continue
				}
				rowsAvail := availableRowsForParameter(p, dataProvider)
				exhaustionPolicy := effectivePreflightExhaustionPolicy(p)
				updatePolicy := strings.ToLower(strings.TrimSpace(effectiveUpdateOf(p)))
				isEachIteration := updatePolicy == "" || updatePolicy == "each_iteration"
				effectiveBlockSize, autoEachOccErr := effectiveUniqueBlockSize(p, updatePolicy, req.VUsers, evalIterations, rowsAvail, stopMode)
				var rowsNeededField any = "unbounded"
				blockTooSmall := stopMode == dsl.TerminationIterations && updatePolicy != "once" && effectiveBlockSize > 0 && effectiveBlockSize < evalIterations
				if stopMode == dsl.TerminationIterations {
					minStartRows := minUniqueStartRows(req.VUsers, effectiveBlockSize)
					zeroExhaustRows := zeroExhaustionRowsForUniqueParameter(updatePolicy, req.VUsers, evalIterations, effectiveBlockSize)
					needed := zeroExhaustRows
					if updatePolicy == "once" {
						needed = minStartRows
					}
					rowsNeededField = needed
					if !autoEachOccErr {
						if exhaustionPolicy == "error" && updatePolicy != "once" {
							if rowsAvail < needed {
								addIssue(fmt.Sprintf(
									"Parameter %q needs %d unique row(s) for %d VUsers (%d iteration(s) per VUser), but only %d row(s) are available in this run's data sample.",
									p.Name, needed, req.VUsers, evalIterations, rowsAvail,
								))
							} else if !isEachIteration && blockTooSmall {
								addWarning(fmt.Sprintf(
									"Parameter %q has block size %d smaller than %d planned iteration(s); drawing it every iteration will trigger exhaustion policy %q.",
									p.Name, effectiveBlockSize, evalIterations, exhaustionPolicy,
								))
							}
						} else if rowsAvail < minStartRows {
							addIssue(fmt.Sprintf(
								"Parameter %q needs at least %d unique row(s) to assign each VUser a non-empty block, but only %d row(s) are available.",
								p.Name, minStartRows, rowsAvail,
							))
						} else if blockTooSmall {
							addWarning(fmt.Sprintf(
								"Parameter %q has block size %d smaller than %d planned iteration(s); each VUser will trigger exhaustion policy %q.",
								p.Name, effectiveBlockSize, evalIterations, exhaustionPolicy,
							))
						} else if updatePolicy != "once" && rowsAvail < zeroExhaustRows {
							addWarning(fmt.Sprintf(
								"Parameter %q has %d row(s) for %d planned iteration draw(s); excess iterations will use exhaustion policy %q.",
								p.Name, rowsAvail, zeroExhaustRows, exhaustionPolicy,
							))
						}
					}
				} else {
					if !autoEachOccErr && effectiveBlockSize > 0 && rowsAvail >= minUniqueStartRows(req.VUsers, effectiveBlockSize) {
						addWarning(fmt.Sprintf(
							"Duration mode uses unbounded iterations with unique parameter %q (%d rows available; on exhaustion: %s).",
							p.Name, rowsAvail, exhaustionPolicy,
						))
					}
				}
				if !(autoEachOccErr || (isEachIteration && blockTooSmall && exhaustionPolicy == "error")) {
					reqDataSource := strings.TrimSpace(p.DataSource)
					if len(p.Values) > 0 {
						reqDataSource = ""
					}
					resp.DataRequirements = append(resp.DataRequirements, ScriptDebugConcurrencyDataRequirement{
						Parameter:        p.Name,
						DataSource:       reqDataSource,
						RowsNeeded:       rowsNeededField,
						RowsAvailable:    rowsAvail,
						ExhaustionPolicy: exhaustionPolicy,
					})
				}
			}
			// Run engine's own topology and allocation compilers for shared/parallel and counter bounds.
			if topoErr := engine.ValidateParameterAllocationTopology(script); topoErr != nil {
				addIssue(topoErr.Error())
			}
			allocIterations := 0
			if stopMode == dsl.TerminationIterations {
				allocIterations = evalIterations
			}
			if _, _, allocErr := engine.CompileParameterAllocation(script.Parameters, dataProvider, engine.ParameterAllocation{
				Population: req.VUsers,
				Iterations: allocIterations,
			}); allocErr != nil {
				addIssue(allocErr.Error())
			}
		}
	}

	resp.EffectiveSettings = ScriptDebugConcurrencyEffectiveSettings{
		Pacing:                 describePacingConfig(script.Config.Pacing),
		ThinkTime:              describeThinkTimeConfig(script.Config.ThinkTime, thinkIgnore),
		IterationCap:           effectiveIterationCap,
		IterationCapOverridden: plan.IterationCapOverride,
		ErrorHandling:          debugFailurePolicy(debugContinueOnError(continueOnError, script)),
		LogLevel:               effectiveConcurrencyLogLevel(logLevel, script),
		NetworkProfile:         describeNetworkSimulation(script.Config.WebRuntime.NetworkSimulation),
		RuntimeOverrideFields:  append([]string(nil), overrideFields...),
	}

	// Build canonical options echo.
	sampledCopy := sampledVUsers
	canonicalOpts := ScriptDebugConcurrencyOptions{
		VUsers:        req.VUsers,
		Stop:          ScriptDebugConcurrencyStop{Mode: stopMode},
		RampUpSeconds: req.RampUpSeconds,
		ThinkTime:     thinkMode,
		Capture:       ScriptDebugConcurrencyCapture{SampledVUsers: &sampledCopy},
	}
	if stopMode == dsl.TerminationDuration {
		canonicalOpts.Stop.DurationSeconds = req.Stop.DurationSeconds
	} else if stopMode == dsl.TerminationIterations {
		canonicalOpts.Stop.IterationsPerVUser = req.Stop.IterationsPerVUser
	}

	plan.Options = canonicalOpts
	plan.Preflight = resp
	return plan
}

func availableRowsForParameter(p dsl.Parameter, d *engine.DataProvider) int {
	if len(p.Values) > 0 {
		return max(0, len(p.Values)-max(0, p.StartRow-1))
	}
	if d == nil {
		return 0
	}
	vals, ok := d.GetColumnValues(p.DataSource, p.Column)
	if !ok {
		return 0
	}
	return max(0, len(vals)-max(0, p.StartRow-1))
}

func effectiveUniqueBlockSize(p dsl.Parameter, updatePolicy string, vusers, evalIterations, rowsAvail int, stopMode string) (int, bool) {
	size := p.BlockSize
	update := strings.ToLower(strings.TrimSpace(updatePolicy))
	if dsl.AutoAllocatesUniqueRows(p) && size == 0 {
		switch {
		case update == "once":
			size = 1
		case update == "each_occurrence":
			return 0, true
		case stopMode == dsl.TerminationIterations && evalIterations > 0:
			size = evalIterations
		default:
			if vusers > 0 {
				size = rowsAvail / vusers
			}
		}
	}
	return size, false
}

func minUniqueStartRows(vusers, effectiveBlockSize int) int {
	if vusers <= 0 {
		return 0
	}
	if effectiveBlockSize > 1 {
		return (vusers-1)*effectiveBlockSize + 1
	}
	return vusers
}

func zeroExhaustionRowsForUniqueParameter(updatePolicy string, vusers, iterations, effectiveBlockSize int) int {
	if vusers <= 0 {
		return 0
	}
	iters := max(1, iterations)
	update := strings.ToLower(strings.TrimSpace(updatePolicy))
	if update == "once" {
		return minUniqueStartRows(vusers, effectiveBlockSize)
	}
	if effectiveBlockSize > 0 {
		if update == "each_occurrence" {
			return (vusers-1)*effectiveBlockSize + min(effectiveBlockSize, iters)
		}
		return (vusers-1)*effectiveBlockSize + iters
	}
	return vusers * iters
}

func effectivePreflightExhaustionPolicy(p dsl.Parameter) string {
	switch strings.ToLower(strings.TrimSpace(p.OnExhaustion)) {
	case "wrap", "empty", "error", "last", "abort":
		return strings.ToLower(strings.TrimSpace(p.OnExhaustion))
	default:
		return "wrap"
	}
}

func scriptHasRandomParameterOrSource(script *dsl.Script) bool {
	if script == nil {
		return false
	}
	for _, p := range script.Parameters {
		if strings.EqualFold(strings.TrimSpace(p.Selection), "random") {
			return true
		}
		switch strings.ToLower(strings.TrimSpace(p.Type)) {
		case "random_number", "random_string", "uuid":
			return true
		}
	}
	for _, ds := range script.DataSources {
		if strings.EqualFold(strings.TrimSpace(ds.Strategy), "random") {
			return true
		}
	}
	return false
}

func estimatedMaxPacingMs(cfg dsl.PacingConfig) int64 {
	switch strings.ToLower(strings.TrimSpace(cfg.Type)) {
	case "fixed_delay":
		return int64(cfg.DelayMs)
	case "random_delay":
		return int64(max(cfg.MinDelayMs, cfg.MaxDelayMs))
	case "fixed_interval":
		return int64(cfg.IntervalMs)
	case "random_interval":
		return int64(max(cfg.MinIntervalMs, cfg.MaxIntervalMs))
	default:
		return 0
	}
}

func describePacingConfig(cfg dsl.PacingConfig) string {
	typ := strings.ToLower(strings.TrimSpace(cfg.Type))
	if typ == "" || typ == "none" {
		return "none"
	}
	switch typ {
	case "fixed_delay":
		return fmt.Sprintf("fixed_delay (%d ms)", cfg.DelayMs)
	case "random_delay":
		return fmt.Sprintf("random_delay (%d..%d ms)", cfg.MinDelayMs, cfg.MaxDelayMs)
	case "fixed_interval":
		return fmt.Sprintf("fixed_interval (%d ms)", cfg.IntervalMs)
	case "random_interval":
		return fmt.Sprintf("random_interval (%d..%d ms)", cfg.MinIntervalMs, cfg.MaxIntervalMs)
	case "tps":
		return fmt.Sprintf("tps (%.2f TPS)", cfg.TPS)
	default:
		return typ
	}
}

func describeThinkTimeConfig(cfg dsl.ThinkTimeConfig, ignored bool) string {
	if ignored {
		return "ignored"
	}
	typ := strings.ToLower(strings.TrimSpace(cfg.Type))
	if typ == "" {
		return "script (fixed/recorded)"
	}
	return fmt.Sprintf("script (%s)", typ)
}

func describeNetworkSimulation(cfg dsl.NetworkSimulationConfig) string {
	mode := strings.ToLower(strings.TrimSpace(cfg.Mode))
	if mode == "" || mode == "none" || mode == "unlimited" {
		return "unlimited"
	}
	if preset := strings.TrimSpace(cfg.Preset); preset != "" {
		return mode + ":" + preset
	}
	return mode
}

func (s *Server) handleScriptDebugConcurrencyPreflightDraft(w http.ResponseWriter, r *http.Request) {
	var req ScriptDebugStartRequest
	if !requireNonEmptyReplayBody(w, r) {
		return
	}
	if !decodeReplayStartBody(w, r, &req) {
		return
	}
	if !bindDraftReplayRequestScript(w, req.Script, req.ProjectID) {
		return
	}
	var resp ScriptDebugConcurrencyPreflightResponse
	var ok bool
	if resp, ok = s.handleScriptDebugConcurrencyPreflightRequest(w, r, "", nil, req.Script, req); !ok {
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleScriptDebugConcurrencyPreflightStored(w http.ResponseWriter, r *http.Request) {
	stored, ok := s.loadAuthorizedReplayStoredScript(w, r)
	if !ok {
		return
	}
	if !requireNonEmptyReplayBody(w, r) {
		return
	}
	var req ScriptDebugStartRequest
	if !decodeReplayStartBody(w, r, &req) {
		return
	}
	script, trustedPreservedImport, ok := s.bindStoredReplayRequestScript(w, stored, req.Script, req.ProjectID)
	if !ok {
		return
	}
	req.trustedPreservedImport = trustedPreservedImport
	req.storedBaseScript = stored.Script
	var resp ScriptDebugConcurrencyPreflightResponse
	if resp, ok = s.handleScriptDebugConcurrencyPreflightRequest(w, r, stored.ID, stored.Script, script, req); !ok {
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleScriptDebugConcurrencyPreflightRequest(
	w http.ResponseWriter,
	r *http.Request,
	scriptID string,
	storedBase *dsl.Script,
	script *dsl.Script,
	req ScriptDebugStartRequest,
) (ScriptDebugConcurrencyPreflightResponse, bool) {
	if req.Concurrency == nil {
		writeError(w, http.StatusBadRequest, "concurrency configuration is required")
		return ScriptDebugConcurrencyPreflightResponse{}, false
	}
	if err := validateConcurrencyStartRequest(&req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return ScriptDebugConcurrencyPreflightResponse{}, false
	}
	if req.RuntimeProfile != nil && req.RuntimeProfile.HAROptions != nil {
		normalized, err := req.RuntimeProfile.HAROptions.Normalize()
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return ScriptDebugConcurrencyPreflightResponse{}, false
		}
		profile := *req.RuntimeProfile
		profile.HAROptions = &normalized
		req.RuntimeProfile = &profile
	}
	if storedBase == nil && scriptID != "" {
		if stored, ok := s.runner.GetScript(scriptID); ok && stored != nil {
			storedBase = stored.Script
		}
	}
	effectiveRedactionRules := req.RedactionRules
	var runtimeSecretValues map[string]string
	if req.RuntimeOverrides != nil {
		if !stripReplayManagedHARArtifactDir(w, &req.RuntimeOverrides) {
			return ScriptDebugConcurrencyPreflightResponse{}, false
		}
		var ok bool
		script, runtimeSecretValues, effectiveRedactionRules, ok = s.applyReplayOrDebugRuntimeOverrides(w, scriptID, storedBase, script, req.RuntimeOverrides, req.RedactionRules)
		if !ok {
			return ScriptDebugConcurrencyPreflightResponse{}, false
		}
	}
	if _, err := engine.NewRedactionConfig(effectiveRedactionRules); err != nil {
		writeError(w, http.StatusBadRequest, "redaction config: "+err.Error())
		return ScriptDebugConcurrencyPreflightResponse{}, false
	}
	preparedScript, issues, warnings, _, linkChecks, ok := s.prepareClassicReplayScriptWithDigest(w, script, false, req.trustedPreservedImport)
	if !ok {
		return ScriptDebugConcurrencyPreflightResponse{}, false
	}
	secretResolver := overlayRuntimeSecretResolver(runtimeSecretValues, s.runner.secretResolverForScript(preparedScript))
	// MultiGroupEngine does not inject single-user Variables overrides into VUsers;
	// evaluate {{var.*}} resolution identically (nil seed vars) and warn if sent.
	preflightWarnings := append([]string(nil), warnings...)
	if len(req.Variables) > 0 {
		preflightWarnings = appendUniqueStrings(preflightWarnings, "Debugger seed variables do not apply to multi-VUser runs.")
	}
	basePreflight := withoutSealedSessionSecretNames(preparedScript, buildReplayPreflight(preparedScript, nil, issues, preflightWarnings, secretResolver))
	basePreflight.Checks = append(basePreflight.Checks, linkChecks...)
	projectID := ""
	if preparedScript != nil {
		projectID = normalizeProjectID(preparedScript.ProjectID)
	}
	plan := evaluateScriptDebugConcurrencyPreflight(
		s.scriptDebug,
		projectID,
		preparedScript,
		*req.Concurrency,
		runtimeOverrideAppliedPaths(req.RuntimeOverrides),
		req.LogLevel,
		req.ContinueOnError,
		basePreflight,
	)
	return plan.Preflight, true
}
