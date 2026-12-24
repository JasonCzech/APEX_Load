package api

// Apply-to-groups for scenario runtime overrides.
//
// Copies one group's *effective* runtime profile (engine defaults, stored source
// script config, scenario-root defaults, then group overrides) onto other groups
// in the same scenario. The copy is performed entirely server-side from the
// stored, unmasked values, so masked secrets are never echoed by the client, and
// fields that are not applicable to a target group's script protocol are skipped
// (with an inline summary) rather than written. Env and redaction rules are never
// copied across groups.

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jasonczech/apexload/pkg/contentmutation"
	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/storage"
)

// ApplyRuntimeToGroupsRequest is the apply-to-groups request body.
type ApplyRuntimeToGroupsRequest struct {
	SourceGroup  int      `json:"source_group"`
	TargetGroups []int    `json:"target_groups"`
	Fields       []string `json:"fields"`
}

// ApplyRuntimeToGroupsSkip records fields skipped for a target group because they
// are not applicable to that group's script protocol.
type ApplyRuntimeToGroupsSkip struct {
	Group    int      `json:"group"`
	Protocol string   `json:"protocol,omitempty"`
	Fields   []string `json:"fields"`
}

// ApplyRuntimeToGroupsResponse is the apply-to-groups result: the updated (masked)
// scenario plus a summary of what was applied and skipped.
type ApplyRuntimeToGroupsResponse struct {
	Scenario *StoredScenario            `json:"scenario"`
	Applied  int                        `json:"applied"`
	Skipped  []ApplyRuntimeToGroupsSkip `json:"skipped,omitempty"`
	// WithheldCredentials names, per applied target, the credential fields
	// the copy left out: credentials are never copied between groups, so
	// that target keeps its own value or keeps inheriting it.
	WithheldCredentials []ApplyRuntimeToGroupsSkip `json:"withheld_credentials,omitempty"`
	// contentRevision is the revision a guarded write committed (its ETag).
	contentRevision string
	// fields is the normalized field list the request named (for the audit).
	fields []string
}

// runtimeOverrideFieldKeys is the set of override fields apply-to-groups can
// copy. Env/RedactionRules are intentionally excluded — secrets and PII rules stay
// per-group and are never copied across groups.
var runtimeOverrideFieldKeys = map[string]bool{
	"results":           true,
	"iterations":        true,
	"pacing":            true,
	"think_time":        true,
	"error_handling":    true,
	"transaction_sla":   true,
	"browser":           true,
	"log_level":         true,
	"auto_transactions": true,
	"base_url":          true,
	"log":               true,
	"run_logic":         true,
	"http":              true,
	"web_runtime":       true,
	"soap":              true,
	"websocket":         true,
	"browser_config":    true,
	"browser_emulation": true,
	"java_vuser":        true,
	// Native protocol sections (runtimeProtocolOverrideSections). Their
	// credential leaves are never copied (keepTargetProtocolCredentials).
	"kafka":     true,
	"jms":       true,
	"eventhubs": true,
	"grpc":      true,
	"database":  true,
	"network":   true,
	"appium":    true,
	"java_http": true,
}

// scenarioRuntimeApplyStoreError is a store failure while apply-to-groups
// persisted its result. It keeps the store error for errors.Is, so the
// writer's typed refusals (a stale precondition, an unknown outcome) are
// still reported as such; anything else is a server failure (500), not a
// bad request.
type scenarioRuntimeApplyStoreError struct{ err error }

func (e *scenarioRuntimeApplyStoreError) Error() string {
	return "persist applied runtime settings: " + e.err.Error()
}

func (e *scenarioRuntimeApplyStoreError) Unwrap() error { return e.err }

func (s *Server) handleApplyScenarioRuntimeToGroups(w http.ResponseWriter, r *http.Request) {
	// The mutation lookup keeps the cached updated_at so a raced HA write is
	// reported by the writer's CAS (409), not hidden as a 404.
	scenario, found := s.runner.getScenarioForMutation(r.PathValue("id"))
	if !found {
		writeError(w, http.StatusNotFound, "scenario not found")
		return
	}
	admission, admitted := s.admitScenarioWriter(w, r, scenario.ID, scenario.ProjectID)
	if !admitted {
		return
	}
	var req ApplyRuntimeToGroupsRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	var guard *storage.ScenarioWriterGuard
	if admission.guarded() {
		guard = &admission.guard
	}
	resp, ok, err := s.runner.ApplyScenarioRuntimeToGroups(scenario.ID, req, guard)
	// Failed attempts are audited too, with a reason code rather than the
	// error text, so no requested value reaches the audit row.
	auditFailure := func(reason string) {
		details := applyRuntimeToGroupsAuditDetails(req, nil, nil)
		details["reason"] = reason
		s.recordAuditEvent(r, "scenario.runtime.apply_to_groups", "failed", "scenario", scenario.ID, scenario.ProjectID, details)
	}
	if err != nil && writeScenarioWriterError(w, err) {
		if errors.Is(err, storage.ErrScenarioAuthoringOutcomeUnknown) {
			s.runner.refreshScenariosAfterDurableMismatch()
		}
		auditFailure("write_rejected")
		return
	}
	if err != nil {
		status := http.StatusBadRequest
		reason := "invalid_request"
		var storeErr *scenarioRuntimeApplyStoreError
		if errors.Is(err, errScenarioConcurrentChange) {
			status = http.StatusConflict
			reason = "concurrent_change"
		} else if errors.As(err, &storeErr) {
			status = http.StatusInternalServerError
			reason = "store_failure"
		}
		auditFailure(reason)
		writeError(w, status, err.Error())
		return
	}
	if !ok {
		auditFailure("not_found")
		writeError(w, http.StatusNotFound, "scenario not found")
		return
	}
	if resp.Applied == 0 && admission.guarded() {
		// Nothing was written, so no writer transaction enforced the
		// precondition: check it here and return the unchanged revision.
		revision, err := s.unchangedScenarioWriterRevision(scenario.ID, admission.guard)
		if err != nil {
			if !writeScenarioWriterError(w, err) {
				writeError(w, http.StatusServiceUnavailable, "durable scenario content revisions unavailable")
			}
			auditFailure("write_rejected")
			return
		}
		resp.contentRevision = revision
	}
	setScenarioWriterETag(w, resp.contentRevision)
	resp.Scenario = maskStoredScenarioForEditor(resp.Scenario)
	details := applyRuntimeToGroupsAuditDetails(req, resp.fields, resp.Skipped)
	details["applied"] = resp.Applied
	if resp.Applied == 0 {
		details["outcome"] = "no_changes"
	}
	s.recordAuditEvent(r, "scenario.runtime.apply_to_groups", "success", "scenario", resp.Scenario.ID, resp.Scenario.ProjectID, details)
	writeJSON(w, http.StatusOK, resp)
}

// unchangedScenarioWriterRevision applies a guarded writer's precondition to
// a request that wrote nothing: a presented tag must still be current, and
// an unconditioned request is refused under the project's strict save
// policy, as the writer's own transaction would have. It returns the current
// content revision for the response tag.
func (s *Server) unchangedScenarioWriterRevision(scenarioID string, guard storage.ScenarioWriterGuard) (string, error) {
	reader, ok := s.store.(storage.ScenarioAuthoringStore)
	if !ok {
		return "", storage.ErrScenarioAuthoringUnavailable
	}
	snapshot, err := reader.GetScenarioAuthoringSnapshot(scenarioID)
	if errors.Is(err, storage.ErrScenarioAuthoringNotFound) {
		return "", err
	}
	if err != nil || snapshot == nil || snapshot.Scenario == nil {
		return "", storage.ErrScenarioAuthoringUnavailable
	}
	if guard.Expected != nil {
		if guard.Expected.ContentRevision != snapshot.ContentRevision {
			return "", storage.ErrScenarioAuthoringConflict
		}
		return snapshot.ContentRevision, nil
	}
	project, err := s.store.GetProject(normalizeProjectID(snapshot.ProjectID))
	if err != nil || project == nil {
		return "", storage.ErrScenarioAuthoringUnavailable
	}
	if project.Settings.Authoring != nil && project.Settings.Authoring.RequireScenarioSaveIfMatch {
		return "", storage.ErrScenarioAuthoringPreconditionRequired
	}
	return snapshot.ContentRevision, nil
}

// maxApplyRuntimeAuditTargets bounds the target list one audit row records.
const maxApplyRuntimeAuditTargets = 256

// applyRuntimeToGroupsAuditDetails names what an apply-to-groups request
// touched: groups, field names and skips. It never carries a setting value.
func applyRuntimeToGroupsAuditDetails(req ApplyRuntimeToGroupsRequest, fields []string, skipped []ApplyRuntimeToGroupsSkip) map[string]any {
	targets := req.TargetGroups
	if len(targets) > maxApplyRuntimeAuditTargets {
		targets = targets[:maxApplyRuntimeAuditTargets]
	}
	details := map[string]any{
		"source_group":  req.SourceGroup,
		"target_groups": append([]int{}, targets...),
	}
	if fields != nil {
		details["fields"] = append([]string{}, fields...)
	}
	if len(skipped) > 0 {
		skips := make([]map[string]any, 0, len(skipped))
		for _, skip := range skipped {
			skips = append(skips, map[string]any{"group": skip.Group, "protocol": skip.Protocol, "fields": append([]string{}, skip.Fields...)})
		}
		details["skipped"] = skips
	}
	return details
}

// ApplyScenarioRuntimeToGroups copies the source group's effective runtime profile
// onto the requested target groups, persists the scenario, and returns the updated
// (unmasked) scenario plus an apply/skip summary. ok=false means the scenario was
// not found.
func (tr *TestRunner) ApplyScenarioRuntimeToGroups(id string, req ApplyRuntimeToGroupsRequest, guard ...*storage.ScenarioWriterGuard) (*ApplyRuntimeToGroupsResponse, bool, error) {
	tr.scenarioMutationMu.Lock()
	defer tr.scenarioMutationMu.Unlock()
	releaseProjectMutation := tr.acquireProjectTestMutation(tr.scenarioProjectIDForContentMutation(id))
	defer releaseProjectMutation()
	tr.mu.Lock()
	defer tr.mu.Unlock()
	id = tr.resolveRefKeyLocked(id)
	stored, ok := tr.scenarios[id]
	if !ok {
		return nil, false, nil
	}
	stored = cloneStoredScenarioForReadLocked(stored)
	if err := storedScenarioRuntimeSettingsUsable(stored); err != nil {
		return nil, true, err
	}
	n := len(stored.Scripts)
	if n == 0 {
		return nil, true, fmt.Errorf("scenario has no groups")
	}
	if req.SourceGroup < 0 || req.SourceGroup >= n {
		return nil, true, fmt.Errorf("source_group %d out of range [0,%d)", req.SourceGroup, n)
	}
	// Validate the complete target set before materializing or copying any
	// runtime fields. A request is one atomic copy operation: silently dropping
	// an invalid target would otherwise persist a partial update to the valid
	// targets that happened to precede it.
	for requestIndex, target := range req.TargetGroups {
		if target < 0 || target >= n {
			return nil, true, fmt.Errorf("target_groups[%d] %d out of range [0,%d)", requestIndex, target, n)
		}
	}
	fields, err := normalizeRuntimeFieldKeys(req.Fields)
	if err != nil {
		return nil, true, err
	}
	if len(fields) == 0 {
		return nil, true, fmt.Errorf("at least one applicable runtime field is required")
	}

	// Materialize the same effective source profile the dashboard previews and the
	// runtime executes: engine defaults -> stored source script -> scenario root ->
	// source group. Starting at the scenario layer would make an inheriting source
	// appear empty and either clear the target or leave it on the target script's
	// unrelated defaults.
	sourceRef := stored.Scripts[req.SourceGroup]
	sourceStored, scriptFound := tr.scripts[sourceRef.ScriptID]
	if !scriptFound || sourceStored == nil || sourceStored.Script == nil {
		return nil, true, fmt.Errorf("source group script not found: %s", sourceRef.ScriptID)
	}
	effective := runtimeSettingsFromScriptConfig(dsl.DefaultScriptConfig())
	effective = mergeRuntimeSettings(effective, runtimeSettingsFromScriptConfig(sourceStored.Script.Config))
	effective = mergeRuntimeSettings(effective, stored.RuntimeSettings)
	effective = mergeRuntimeSettings(effective, sourceRef.RuntimeSettings)

	refs := cloneScenarioScriptRefs(stored.Scripts)

	skipped := []ApplyRuntimeToGroupsSkip{}
	var withheldCredentials []ApplyRuntimeToGroupsSkip
	applied := 0
	seenTargets := map[int]bool{}
	for _, target := range req.TargetGroups {
		if target == req.SourceGroup || seenTargets[target] {
			continue
		}
		seenTargets[target] = true
		proto := refs[target].Protocol
		applicable := make([]string, 0, len(fields))
		var skippedFields []string
		for _, f := range fields {
			if fieldApplicableForProtocol(f, proto) {
				applicable = append(applicable, f)
			} else {
				skippedFields = append(skippedFields, f)
			}
		}
		if len(skippedFields) > 0 {
			skipped = append(skipped, ApplyRuntimeToGroupsSkip{Group: target, Protocol: proto, Fields: skippedFields})
		}
		if len(applicable) == 0 {
			continue
		}
		// Apply-to-groups is a copy operation, not an overlay. A selected field
		// that is absent from the source group's effective profile must therefore
		// clear a target override for that field. Using mergeRuntimeSettings here
		// retained stale target values because nil/empty source fields were skipped.
		priorTargetRuntime := refs[target].RuntimeSettings
		refs[target].RuntimeSettings = replaceRuntimeFields(priorTargetRuntime, effective, applicable)
		if slices.Contains(applicable, "results") && !fieldApplicableForProtocol("results.message_detail", proto) {
			// Results carry HTTP-only exchange capture beside the universal
			// property analytics: copy the analytics and keep the target's
			// own capture setting.
			if effective != nil && effective.Results != nil && effective.Results.MessageDetail != nil {
				if len(skipped) > 0 && skipped[len(skipped)-1].Group == target {
					skipped[len(skipped)-1].Fields = append(skipped[len(skipped)-1].Fields, "results.message_detail")
				} else {
					skipped = append(skipped, ApplyRuntimeToGroupsSkip{Group: target, Protocol: proto, Fields: []string{"results.message_detail"}})
				}
			}
			refs[target].RuntimeSettings = keepTargetMessageDetail(refs[target].RuntimeSettings, priorTargetRuntime)
		}
		if slices.Contains(applicable, "browser_emulation") && protocolFamilyIsBrowser(proto) {
			refs[target].RuntimeSettings = browserReadBrowserEmulation(refs[target].RuntimeSettings)
		}
		if slices.Contains(applicable, "http") && protocolFamilyIsBrowser(proto) {
			refs[target].RuntimeSettings = browserReadHTTP(refs[target].RuntimeSettings)
		}
		// The target's inherited layers name the map keys the copy must
		// clear when it lists a map key by key.
		var inheritedTargets []*RuntimeSettingsOverride
		if targetStored, ok := tr.scripts[refs[target].ScriptID]; ok && targetStored != nil && targetStored.Script != nil {
			inheritedTargets = append(inheritedTargets, runtimeSettingsFromScriptConfig(targetStored.Script.Config))
		}
		inheritedTargets = append(inheritedTargets, stored.RuntimeSettings)
		var withheld []string
		for _, field := range []string{"base_url", "http", "browser_config", "java_vuser"} {
			if !slices.Contains(applicable, field) {
				continue
			}
			var paths []string
			refs[target].RuntimeSettings, paths = keepTargetCopiedCredentials(refs[target].RuntimeSettings, priorTargetRuntime, field, inheritedTargets...)
			withheld = append(withheld, paths...)
		}
		for _, section := range runtimeProtocolOverrideSections {
			if !slices.Contains(applicable, section) {
				continue
			}
			if blocked := runtimeProtocolUncopyableCredentialPaths(refs[target].RuntimeSettings, section); len(blocked) > 0 {
				return nil, true, fmt.Errorf("source group %d %s carry credentials, which are never copied between groups; remove them from the source (use the section's secret fields) or leave %s out of the copy", req.SourceGroup, strings.Join(blocked, ", "), section)
			}
			if runtimeProtocolSectionPresent(refs[target].RuntimeSettings, section) {
				withheld = append(withheld, runtimeProtocolCredentialFieldPaths(refs[target].RuntimeSettings, section)...)
			}
			refs[target].RuntimeSettings = keepTargetProtocolCredentials(refs[target].RuntimeSettings, priorTargetRuntime, section, inheritedTargets...)
		}
		if slices.Contains(applicable, "soap") {
			withheld = append(withheld, runtimeCopyCredentialFieldPaths(refs[target].RuntimeSettings, "soap")...)
			sourceToken := soapUsernameTokenOf(refs[target].RuntimeSettings)
			refs[target].RuntimeSettings = keepTargetSOAPCredentials(refs[target].RuntimeSettings, priorTargetRuntime, inheritedTargets...)
			if sourceToken != nil && (sourceToken.Username != "" || sourceToken.Password != "") {
				targetToken := soapUsernameTokenOf(tr.effectiveGroupRuntimeLocked(stored, refs[target].ScriptID, refs[target].RuntimeSettings))
				if targetToken == nil || (targetToken.Username == "" && targetToken.Password == "") {
					return nil, true, fmt.Errorf("target group %d has no SOAP WS-Security credentials of its own; WS-Security credentials are not copied between groups, so enter them for that group first", target)
				}
			}
		}
		if len(withheld) > 0 {
			withheldCredentials = append(withheldCredentials, ApplyRuntimeToGroupsSkip{Group: target, Protocol: proto, Fields: withheld})
		}
		if slices.Contains(applicable, "run_logic") {
			// Run logic blocks (and the preserved action_sequence and
			// block_scheduling) name the script's own actions: they are
			// never copied, and are left unlisted so the target's script
			// supplies them.
			refs[target].RuntimeSettings = keepTargetRunLogicActions(refs[target].RuntimeSettings, priorTargetRuntime)
		}
		// The copied row is stored as a scenario save stores one: without the
		// controller-managed HAR directory a browser source's script carries.
		refs[target].RuntimeSettings = withoutManagedHARArtifactDirOverride(refs[target].RuntimeSettings)
		applied++
	}

	// Nothing was copied (every target is the source, or every field was
	// skipped as not applicable): leave the scenario, its updated_at and the
	// content revision untouched so another editor's next save does not
	// conflict with a write that changed nothing.
	if applied == 0 {
		return &ApplyRuntimeToGroupsResponse{
			Scenario: tr.enrichScenarioSummaryLocked(stored),
			Applied:  0,
			Skipped:  skipped,
			fields:   fields,
		}, true, nil
	}

	updated := *stored
	updated.Scripts = refs
	scriptObservation := tr.scriptMutationMu.Observe()
	snapshot, _, buildFence := tr.managedTestBuildSnapshotLocked(createTestRequestFromScenario(CreateTestRequest{}, &updated))
	projectStore := tr.projectStore
	if err := contentmutation.WriteOutsideLock(&tr.mu, func() error {
		projectQuotas := compileProjectQuotas(projectStore, updated.ProjectID, generatorAssignmentPoolID(updated.Assignment))
		snapshot.mu.Lock()
		defer snapshot.mu.Unlock()
		return snapshot.validateScenarioRuntimeMutationLocked(&updated, projectQuotas...)
	}); err != nil {
		return nil, true, fmt.Errorf("applied runtime settings are invalid: %w", err)
	}
	// Compilation used detached source scripts. A completed edit changes the
	// content revision; an in-flight edit may have committed without publishing
	// yet, so its mutation observation must also remain valid.
	if tr.contentRevision != buildFence.contentRevision || !tr.scriptMutationMu.CanPublish(scriptObservation) {
		return nil, true, errScenarioConcurrentChange
	}

	revision := ""
	if err := contentmutation.WriteOutsideLock(&tr.mu, func() error {
		if tr.scenarioStore != nil {
			toSave := storedScenarioToStorage(&updated)
			scripts := storedScenarioRefsToStorage(&updated)
			guardedStore, canGuard := tr.scenarioStore.(storage.ScenarioGuardedWriterStore)
			if len(guard) > 0 && guard[0] != nil && canGuard {
				persisted, committed, err := guardedStore.UpdateScenarioWithDataPoolBindingsGuarded(
					toSave,
					scripts,
					nil, // scenario data bindings are retired
					stored.UpdatedAt,
					*guard[0],
				)
				if err != nil {
					return err
				}
				if !persisted {
					return errScenarioConcurrentChange
				}
				revision = committed
			} else if store, ok := tr.scenarioStore.(conditionalScenarioPersistence); ok {
				persisted, err := store.UpdateScenarioWithDataPoolBindingsIfUnchanged(
					toSave,
					scripts,
					nil, // scenario data bindings are retired
					stored.UpdatedAt,
				)
				if err != nil {
					return err
				}
				if !persisted {
					return errScenarioConcurrentChange
				}
			} else if err := tr.scenarioStore.SaveScenario(toSave, scripts); err != nil {
				return err
			}
			updated.UpdatedAt = toSave.UpdatedAt
		} else {
			updated.UpdatedAt = time.Now().UTC()
		}
		return nil
	}); err != nil {
		if errors.Is(err, errScenarioConcurrentChange) {
			return nil, true, err
		}
		return nil, true, &scenarioRuntimeApplyStoreError{err: err}
	}
	// Schedule transitions can complete while content persistence is in flight.
	// They own their own durable revisions and must survive this content publish.
	if current := tr.scenarios[id]; current != nil {
		updated.Schedules = make([]*storage.ScenarioSchedule, 0, len(current.Schedules))
		for _, schedule := range current.Schedules {
			updated.Schedules = append(updated.Schedules, cloneScenarioSchedule(schedule))
		}
	}

	tr.scenarios[id] = &updated
	tr.contentRevision++

	return &ApplyRuntimeToGroupsResponse{
		contentRevision:     revision,
		Scenario:            tr.enrichScenarioSummaryLocked(&updated),
		Applied:             applied,
		Skipped:             skipped,
		WithheldCredentials: withheldCredentials,
		fields:              fields,
	}, true, nil
}

// effectiveGroupRuntimeLocked materializes a group's effective runtime profile
// (engine defaults -> group script -> scenario root -> group override), the
// same layering ApplyScenarioRuntimeToGroups uses for the source group.
func (tr *TestRunner) effectiveGroupRuntimeLocked(scenario *StoredScenario, scriptID string, group *RuntimeSettingsOverride) *RuntimeSettingsOverride {
	effective := runtimeSettingsFromScriptConfig(dsl.DefaultScriptConfig())
	if stored, ok := tr.scripts[scriptID]; ok && stored != nil && stored.Script != nil {
		effective = mergeRuntimeSettings(effective, runtimeSettingsFromScriptConfig(stored.Script.Config))
	}
	if scenario != nil {
		effective = mergeRuntimeSettings(effective, scenario.RuntimeSettings)
	}
	return mergeRuntimeSettings(effective, group)
}

// runLogicScriptActionPaths are the run logic fields that name a script's own
// actions. Apply to groups never copies them.
var runLogicScriptActionPaths = []string{"run_logic.blocks", "run_logic.action_sequence", "run_logic.block_scheduling"}

// keepTargetRunLogicActions writes a row carrying a copied run_logic section
// as the equivalent partial row with the run logic action fields unlisted,
// so the target's script supplies them at run time and later script edits
// still apply. A v1 row is converted by listing every path of each whole
// section it carries (effectiveLegacyOverrideFields, split by
// overrideFieldsWithoutPaths), which applies exactly what the v1 row did for
// every other field. A value the target's own row (prior) already set for
// one of those fields is kept, listed.
func keepTargetRunLogicActions(next, prior *RuntimeSettingsOverride) *RuntimeSettingsOverride {
	if next == nil || next.RunLogic == nil {
		return next
	}
	next = cloneRuntimeSettings(next)
	var fields []string
	if len(next.OverrideFields) == 0 {
		dropV1ShadowedRuntimeAliases(next)
		fields = effectiveLegacyOverrideFields(next)
	} else {
		normalized, err := normalizeRuntimeOverrideFields(next.OverrideFields)
		if err != nil {
			return next
		}
		fields = normalized
	}
	var priorRunLogic *dsl.RunLogicConfig
	if prior != nil && prior.RunLogic != nil {
		priorRunLogic = prior.RunLogic
	}
	priorSets := func(path string) bool {
		if priorRunLogic == nil {
			return false
		}
		if len(prior.OverrideFields) > 0 {
			listed, err := normalizeRuntimeOverrideFields(prior.OverrideFields)
			if err != nil || !overrideFieldsCoverPath(listed, path) {
				return false
			}
		}
		switch path {
		case "run_logic.blocks":
			return len(priorRunLogic.Blocks) > 0
		case "run_logic.action_sequence":
			return len(priorRunLogic.ActionSequence) > 0
		default:
			return priorRunLogic.BlockScheduling != ""
		}
	}
	own := cloneRunLogicConfig(priorRunLogic)
	runLogic := cloneRunLogicConfig(next.RunLogic)
	runLogic.Blocks, runLogic.ActionSequence, runLogic.BlockScheduling = nil, nil, ""
	var drop, keep []string
	for _, path := range runLogicScriptActionPaths {
		if !priorSets(path) {
			drop = append(drop, path)
			continue
		}
		keep = append(keep, path)
		switch path {
		case "run_logic.blocks":
			runLogic.Blocks = own.Blocks
		case "run_logic.action_sequence":
			runLogic.ActionSequence = own.ActionSequence
		default:
			runLogic.BlockScheduling = own.BlockScheduling
		}
	}
	next.RunLogic = runLogic
	kept, _, _ := overrideFieldsWithoutPaths(next, fields, drop)
	for _, path := range keep {
		if !overrideFieldsCoverPath(kept, path) {
			kept = append(kept, path)
		}
	}
	if len(kept) == 0 {
		// Nothing else is listed: an empty list would make it a v1 row.
		return nil
	}
	next.OverrideFields = kept
	return next
}

// soapCredentialFieldPaths are the WS-Security UsernameToken credential leaves
// that apply-to-groups never copies from the source group.
var soapCredentialFieldPaths = []string{
	"soap.ws_security.username_token.username",
	"soap.ws_security.username_token.password",
}

func soapUsernameTokenOf(o *RuntimeSettingsOverride) *dsl.SOAPUsernameTokenConfig {
	if o == nil || o.SOAP == nil || o.SOAP.WSSecurity == nil {
		return nil
	}
	return o.SOAP.WSSecurity.UsernameToken
}

// keepTargetSOAPCredentials keeps WS-Security UsernameToken credentials out of
// an apply-to-groups copy, as Env secrets are. Copying them would either store
// the source script's literal unsealed in the target row or hand the target the
// source group's controller-owned APEX_RUNTIME_OVERRIDE_G<n>_* reference, which
// couples rotation and lifetime across groups. The rest of the SOAP section is
// copied.
//
// A credential the target's own prior group override set is kept in the row:
// it was sealed for this group when that override was stored. Any other
// credential (from the target's script or the scenario root) is never written
// into the row, because this path does not run StoreScenario's seal pass and
// writing it would also pin it. The row instead records override_fields that
// cover the copied SOAP settings but leave those credential leaves out, so the
// target keeps inheriting them from its script or the scenario root. A listed
// leaf is one the copied section sets or one a target layer (its prior row,
// inheritedTargets: its script and the scenario root, or the engine default)
// sets, which the copy clears; a leaf no layer sets is left out, since
// listing it changes nothing.
func keepTargetSOAPCredentials(next, prior *RuntimeSettingsOverride, inheritedTargets ...*RuntimeSettingsOverride) *RuntimeSettingsOverride {
	sourceToken := soapUsernameTokenOf(next)
	if sourceToken == nil {
		// The copied section has no UsernameToken, so it carries no credential.
		return next
	}
	priorFields := resolveEffectiveOverrideFields(prior)
	priorToken := soapUsernameTokenOf(prior)
	ownCredential := func(path string) string {
		if priorToken == nil || !overrideFieldsCoverPath(priorFields, path) {
			return ""
		}
		if strings.HasSuffix(path, ".username") {
			return priorToken.Username
		}
		return priorToken.Password
	}
	token := *sourceToken
	token.Username = ownCredential(soapCredentialFieldPaths[0])
	token.Password = ownCredential(soapCredentialFieldPaths[1])
	inherited := map[string]bool{}
	if token.Username == "" {
		inherited[soapCredentialFieldPaths[0]] = true
	}
	if token.Password == "" {
		inherited[soapCredentialFieldPaths[1]] = true
	}
	security := *next.SOAP.WSSecurity
	security.UsernameToken = &token
	soap := *next.SOAP
	soap.WSSecurity = &security
	next.SOAP = &soap
	if len(inherited) == 0 {
		return next
	}
	if len(next.OverrideFields) == 0 {
		// The row is about to switch from v1 to partial semantics. Drop the
		// compact aliases v1 ignores when their section is present, so the
		// partial row applies exactly what the v1 row applied.
		dropV1ShadowedRuntimeAliases(next)
	}
	fields := make([]string, 0, 8)
	for _, path := range resolveEffectiveOverrideFields(next) {
		if overrideFieldTopSection(path) != "soap" {
			fields = append(fields, path)
		}
	}
	soapFields := overrideFieldPathsExcluding(reflect.TypeOf(dsl.SOAPConfig{}), "soap", inherited)
	layers := []*dsl.SOAPConfig{next.SOAP}
	for _, layer := range append([]*RuntimeSettingsOverride{prior, runtimeSettingsFromScriptConfig(dsl.DefaultScriptConfig())}, inheritedTargets...) {
		if layer != nil && layer.SOAP != nil {
			layers = append(layers, layer.SOAP)
		}
	}
	set := make([]string, 0, len(soapFields))
	for _, path := range soapFields {
		for _, layer := range layers {
			if jsonPathValueSet(reflect.ValueOf(layer), strings.TrimPrefix(path, "soap.")) {
				set = append(set, path)
				break
			}
		}
	}
	if len(set) == 0 && len(fields) == 0 {
		// An empty list would read as a v1 row and replace the target's SOAP
		// section, credentials included.
		set = soapFields
	}
	next.OverrideFields = append(fields, set...)
	return next
}

// jsonPathValueSet reports whether the value at a dotted JSON-tag path below
// value is set (non-zero). A nil pointer on the way means unset.
func jsonPathValueSet(value reflect.Value, path string) bool {
	for _, segment := range strings.Split(path, ".") {
		for value.Kind() == reflect.Pointer || value.Kind() == reflect.Interface {
			if value.IsNil() {
				return false
			}
			value = value.Elem()
		}
		if value.Kind() != reflect.Struct {
			return false
		}
		found := false
		for i := 0; i < value.NumField(); i++ {
			if name, _, _ := strings.Cut(value.Type().Field(i).Tag.Get("json"), ","); name == segment {
				value = value.Field(i)
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return value.IsValid() && !value.IsZero()
}

// dropV1ShadowedRuntimeAliases removes the compact aliases a v1 row carries
// alongside their section. v1 applyRuntimeOverrides lets the section win
// (log over log_level, run_logic over iterations/auto_transactions, the full
// browser section over the compact browser override), while the partial path
// fills a zero section value from the alias. Call it only on a v1 row before
// giving it override_fields.
func dropV1ShadowedRuntimeAliases(o *RuntimeSettingsOverride) {
	if o == nil || len(o.OverrideFields) > 0 {
		return
	}
	if o.Log != nil {
		o.LogLevel = ""
	}
	if o.RunLogic != nil {
		o.Iterations = nil
		o.AutoTransactions = ""
	}
	if o.BrowserConfig != nil {
		o.Browser = nil
	}
}

// overrideFieldsCoverPath reports whether an override_fields list owns path,
// either exactly or through an ancestor section.
func overrideFieldsCoverPath(fields []string, path string) bool {
	for _, field := range fields {
		if runtimeOverridePathCovers(field, path) {
			return true
		}
	}
	return false
}

// overrideFieldPathsExcluding lists override field paths that together cover
// every field of t under prefix except the excluded leaves. Only structs on the
// way to an excluded leaf are expanded; every other field stays one path.
func overrideFieldPathsExcluding(t reflect.Type, prefix string, excluded map[string]bool) []string {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	var paths []string
	for i := 0; i < t.NumField(); i++ {
		name, _, _ := strings.Cut(t.Field(i).Tag.Get("json"), ",")
		if name == "" || name == "-" {
			continue
		}
		path := prefix + "." + name
		if excluded[path] {
			continue
		}
		expand := false
		for leaf := range excluded {
			if strings.HasPrefix(leaf, path+".") {
				expand = true
				break
			}
		}
		if expand {
			paths = append(paths, overrideFieldPathsExcluding(t.Field(i).Type, path, excluded)...)
		} else {
			paths = append(paths, path)
		}
	}
	return paths
}

// runtimeSettingsFromScriptConfig projects concrete DSL configuration sections
// into the runtime-override shape used by mergeRuntimeSettings. A zero section is
// omitted because it means "use engine behavior" in ScriptConfig; the engine
// layer itself is projected from dsl.DefaultScriptConfig and therefore supplies
// every concrete default. Canonical sections are emitted without their legacy
// aliases so section precedence remains unambiguous.
func runtimeSettingsFromScriptConfig(config dsl.ScriptConfig) *RuntimeSettingsOverride {
	projected := &RuntimeSettingsOverride{BaseURL: config.BaseURL}
	if !reflect.ValueOf(config.Pacing).IsZero() {
		pacing := config.Pacing
		projected.Pacing = &pacing
	}
	if !reflect.ValueOf(config.ThinkTime).IsZero() {
		thinkTime := config.ThinkTime
		projected.ThinkTime = &thinkTime
	}
	if !reflect.ValueOf(config.ErrorHandling).IsZero() {
		errorHandling := config.ErrorHandling
		projected.ErrorHandling = &errorHandling
	}
	if config.TransactionSLA != nil {
		projected.TransactionSLA = cloneViaJSON(config.TransactionSLA)
	}
	if !reflect.ValueOf(config.Results).IsZero() {
		projected.Results = cloneViaJSON(&config.Results)
	}
	if !reflect.ValueOf(config.Log).IsZero() {
		projected.Log = cloneLogConfig(&config.Log)
	}
	if !reflect.ValueOf(config.RunLogic).IsZero() {
		projected.RunLogic = cloneRunLogicConfig(&config.RunLogic)
	}
	if !reflect.ValueOf(config.HTTP).IsZero() {
		projected.HTTP = cloneViaJSON(&config.HTTP)
	}
	if !reflect.ValueOf(config.WebSocket).IsZero() {
		projected.WebSocket = cloneViaJSON(&config.WebSocket)
	}
	if !reflect.ValueOf(config.WebRuntime).IsZero() {
		projected.WebRuntime = cloneViaJSON(&config.WebRuntime)
	}
	if !reflect.ValueOf(config.SOAP).IsZero() {
		projected.SOAP = cloneViaJSON(&config.SOAP)
	}
	projected.JavaVuser = runtimeJavaVuserOverrideFromConfig(config.JavaVuser)
	if !reflect.ValueOf(config.Browser).IsZero() {
		projected.BrowserConfig = cloneViaJSON(&config.Browser)
	}
	// Pointer section: nil check instead of reflect.IsZero.
	if config.BrowserEmulation != nil {
		projected.BrowserEmulation = cloneViaJSON(config.BrowserEmulation)
	}
	runtimeProtocolSectionsFromScriptConfig(projected, &config)
	if runtimeSettingsOverrideEmpty(projected) {
		return nil
	}
	return projected
}

func runtimeJavaVuserOverrideFromConfig(java dsl.JavaVuserConfig) *RuntimeJavaVuserOverride {
	projected := &RuntimeJavaVuserOverride{
		JDKSelection:            java.JDKSelection,
		JDKHome:                 java.JDKHome,
		AdditionalVMParameters:  append([]string(nil), java.AdditionalVMParameters...),
		Classpath:               append([]string(nil), java.Classpath...),
		UseXBootClasspath:       cloneBoolPointer(java.UseXBootClasspath),
		DedicatedClassLoader:    cloneBoolPointer(java.DedicatedClassLoader),
		SkipParameterEvaluation: cloneBoolPointer(java.SkipParameterEvaluation),
		JVMSharing:              java.JVMSharing,
		VUsersPerJVM:            java.VUsersPerJVM,
		StartupTimeoutMs:        java.StartupTimeoutMs,
		ActionTimeoutMs:         java.ActionTimeoutMs,
		ParamLeftBrace:          java.ParamLeftBrace,
		ParamRightBrace:         java.ParamRightBrace,
	}
	if projected.JDKSelection == "" && projected.JDKHome == "" &&
		len(projected.AdditionalVMParameters) == 0 && len(projected.Classpath) == 0 &&
		projected.UseXBootClasspath == nil && projected.DedicatedClassLoader == nil &&
		projected.SkipParameterEvaluation == nil && projected.JVMSharing == "" && projected.VUsersPerJVM == 0 &&
		projected.StartupTimeoutMs == 0 && projected.ActionTimeoutMs == 0 &&
		projected.ParamLeftBrace == "" && projected.ParamRightBrace == "" {
		return nil
	}
	return projected
}

// validateScenarioRuntimeMutationLocked compiles the complete post-copy scenario
// before persistence. Applicability filtering alone cannot catch coupled settings
// such as open workload requiring TPS pacing or browser recorded-resource policy.
func (tr *TestRunner) validateScenarioRuntimeMutationLocked(scenario *StoredScenario, projectQuotas ...projectQuotaSnapshot) error {
	if scenario == nil {
		return fmt.Errorf("scenario is required")
	}
	entries := make([]CreateGroupEntry, 0, len(scenario.Scripts))
	for _, ref := range scenario.Scripts {
		entries = append(entries, CreateGroupEntry{
			Name:            ref.Name,
			ScriptID:        ref.ScriptID,
			Role:            ref.Role,
			VUsers:          ref.VUsers,
			RampUp:          ref.RampUp,
			RampDown:        ref.RampDown,
			StartOffset:     ref.StartOffset,
			Stages:          cloneLoadStages(ref.Stages),
			Iterations:      ref.Iterations,
			InitStrategy:    ref.Initialization,
			RuntimeSettings: cloneRuntimeSettings(ref.RuntimeSettings),
			Assignment:      cloneGeneratorAssignmentSettings(ref.Assignment),

			storedVUserCount:    true,
			stagesFromLoadShape: scenarioHasLoadShape(scenario.WorkloadShapeID, scenario.GoalConfig),
		})
	}
	groups, err := normalizeCreateTestGroups(CreateTestRequest{Groups: entries})
	if err != nil {
		return err
	}
	duration, err := parseTerminationDuration(scenario.Duration, scenario.TerminationMode)
	if err != nil {
		return fmt.Errorf("invalid scenario duration %q", scenario.Duration)
	}
	for index := range groups {
		groups[index].runtimeSecretScope = scenario.ID
		groups[index].iterationCompletion = scenario.TerminationMode == dsl.TerminationIterations
	}
	testGroups, engineGroups, _, err := tr.compileManagedTestGroupsForModeWithDataSourcesLocked(
		groups,
		scenario.RuntimeSettings,
		nil,
		normalizeScenarioMode(scenario.ScenarioMode),
		projectQuotas...,
	)
	if err != nil {
		return err
	}
	if err := validateDeviceGroups(scenario.TrafficProfile, scenario.GoalConfig, scenario.ScenarioMode, testGroups); err != nil {
		return err
	}
	if err := validateIterationEngineGroups(scenario.TerminationMode, engineGroups); err != nil {
		return err
	}
	// A runtime change that drops a promoted property category the
	// scenario's joint evidence groups by would make every later run fail.
	if err := validateJointEvidenceCategories(scenario.JointEvidence, testGroups); err != nil {
		return err
	}
	for index, group := range engineGroups {
		if scenario.TerminationMode != "iterations" && group.StartOffset > duration {
			return fmt.Errorf("group[%d]: start_offset %s begins after the %s scenario deadline", index, group.StartOffset, duration)
		}
	}
	if review := buildRuntimeSettingsScenarioReview(testGroups, engineGroups); review != nil && review.Status == "blocked" {
		return fmt.Errorf("runtime settings blocked: %s", review.Summary)
	}
	return nil
}

// normalizeRuntimeFieldKeys lower-cases and de-dupes the requested field list,
// and refuses a name that is not a copyable override field: env and
// redaction rules are never copied between groups, and an unknown name is an
// error rather than a silent no-op (the Command Center PATCH rule).
func normalizeRuntimeFieldKeys(fields []string) ([]string, error) {
	out := make([]string, 0, len(fields))
	seen := map[string]bool{}
	for _, f := range fields {
		key := strings.TrimSpace(strings.ToLower(f))
		if key == "" || seen[key] {
			continue
		}
		if key == "env" || key == "redaction_rules" {
			return nil, fmt.Errorf("field %q is never copied between groups", key)
		}
		if !runtimeOverrideFieldKeys[key] {
			return nil, fmt.Errorf("unknown runtime settings field %q", key)
		}
		out = append(out, key)
		seen[key] = true
	}
	return out, nil
}

// replaceRuntimeFields returns a deep copy of target with each selected field
// replaced by the corresponding field from source. Unlike mergeRuntimeSettings,
// this intentionally copies nil and empty values so an inherited/default source
// value clears a stale target override. Env and redaction rules are not selectable
// and consequently remain local to the target group.
func replaceRuntimeFields(target, source *RuntimeSettingsOverride, fields []string) *RuntimeSettingsOverride {
	if len(fields) == 0 {
		return cloneRuntimeSettings(target)
	}

	next := cloneRuntimeSettings(target)
	if next == nil {
		next = &RuntimeSettingsOverride{}
	}
	src := cloneRuntimeSettings(source)
	if src == nil {
		src = &RuntimeSettingsOverride{}
	}

	// A partial source (non-empty override_fields) applies only the paths it
	// lists, so a section value it carries without listing any of that
	// section's paths is inert. Copying it would turn the residual value into
	// a live override, or into a v1 whole-section row once the reconciled
	// paths come out empty; the copy clears that section instead. A v1 source
	// keeps whole-section copy semantics.
	var srcPaths []string
	if len(src.OverrideFields) > 0 {
		srcPaths = resolveEffectiveOverrideFields(src)
	}
	cleared := &RuntimeSettingsOverride{}
	for _, field := range fields {
		from := src
		if len(src.OverrideFields) > 0 && runtimeFieldIsWholeSection(field) &&
			!slices.ContainsFunc(srcPaths, func(path string) bool { return overridePathBelongsToRuntimeField(path, field) }) {
			from = cleared
		}
		switch field {
		case "iterations":
			replaceRuntimeIterations(next, src)
		case "pacing":
			next.Pacing = from.Pacing
		case "think_time":
			next.ThinkTime = from.ThinkTime
		case "error_handling":
			next.ErrorHandling = from.ErrorHandling
		case "transaction_sla":
			next.TransactionSLA = from.TransactionSLA
		case "browser":
			replaceRuntimeBrowser(next, src)
		case "log_level":
			replaceRuntimeLogLevel(next, src)
		case "auto_transactions":
			replaceRuntimeAutoTransactions(next, src)
		case "base_url":
			next.BaseURL = from.BaseURL
		case "results":
			next.Results = from.Results
		case "log":
			next.Log = from.Log
		case "run_logic":
			next.RunLogic = from.RunLogic
		case "http":
			next.HTTP = from.HTTP
		case "websocket":
			next.WebSocket = from.WebSocket
		case "web_runtime":
			next.WebRuntime = from.WebRuntime
		case "soap":
			next.SOAP = from.SOAP
		case "browser_config":
			next.BrowserConfig = from.BrowserConfig
		case "browser_emulation":
			next.BrowserEmulation = from.BrowserEmulation
		case "java_vuser":
			next.JavaVuser = from.JavaVuser
		default:
			if isRuntimeProtocolOverrideSection(field) {
				replaceRuntimeProtocolSection(next, from, field)
			}
		}
	}

	if len(next.OverrideFields) > 0 || len(src.OverrideFields) > 0 {
		reconcileTarget := target
		if len(next.OverrideFields) == 0 {
			// A v1 target row is about to switch to partial semantics. Drop
			// the compact aliases v1 ignores beside their section (log_level
			// beside log, iterations/auto_transactions beside run_logic, the
			// compact browser override beside browser_config) so the
			// converted row applies exactly what the v1 row applied for every
			// field that was not copied.
			dropV1ShadowedRuntimeAliases(next)
			reconcileTarget = v1RowForPartialMerge(target)
		}
		next.OverrideFields = reconcileReplacedOverrideFields(reconcileTarget, next, src, fields)
	}

	if runtimeSettingsOverrideEmpty(next) {
		return nil
	}
	return next
}

// runtimeFieldIsWholeSection reports whether an editable runtime field is a
// whole override section (its override_fields paths share its name as the top
// segment). The compact aliases (iterations, log_level, auto_transactions and
// the compact browser override) live inside another section and are reconciled
// from their copied value instead.
func runtimeFieldIsWholeSection(field string) bool {
	switch field {
	case "iterations", "log_level", "auto_transactions", "browser":
		return false
	}
	return true
}

// The compact fields below have legacy top-level aliases plus canonical section
// representations. A section wins during execution, so copying only the alias can
// be a no-op when either side already carries that section. These helpers copy the
// effective value into the representation that will actually execute while keeping
// unselected section siblings intact.
func replaceRuntimeIterations(target, source *RuntimeSettingsOverride) {
	value := 0
	present := false
	if source.RunLogic != nil {
		value = source.RunLogic.Iterations
		present = value > 0
	} else if source.Iterations != nil {
		value = *source.Iterations
		present = true
	}
	if target.RunLogic != nil {
		target.RunLogic = cloneRunLogicConfig(target.RunLogic)
		target.RunLogic.Iterations = value
		target.Iterations = nil
		return
	}
	if present {
		target.Iterations = &value
	} else {
		target.Iterations = nil
	}
}

func replaceRuntimeLogLevel(target, source *RuntimeSettingsOverride) {
	value := source.LogLevel
	if source.Log != nil {
		value = source.Log.Level
	}
	if target.Log != nil {
		target.Log = cloneLogConfig(target.Log)
		target.Log.Level = value
		target.LogLevel = ""
		return
	}
	target.LogLevel = value
}

func replaceRuntimeAutoTransactions(target, source *RuntimeSettingsOverride) {
	value := source.AutoTransactions
	if source.RunLogic != nil {
		value = source.RunLogic.AutoTransactions
	}
	if target.RunLogic != nil {
		target.RunLogic = cloneRunLogicConfig(target.RunLogic)
		target.RunLogic.AutoTransactions = value
		target.AutoTransactions = ""
		return
	}
	target.AutoTransactions = value
}

func replaceRuntimeBrowser(target, source *RuntimeSettingsOverride) {
	var effective *RuntimeBrowserOverride
	if source.BrowserConfig != nil {
		effective = &RuntimeBrowserOverride{
			Headless:      cloneBoolPointer(source.BrowserConfig.Headless),
			DeviceProfile: source.BrowserConfig.DeviceProfile,
			TouchMode:     cloneBoolPointer(source.BrowserConfig.TouchMode),
			Orientation:   source.BrowserConfig.Orientation,
		}
	} else if source.Browser != nil {
		effective = cloneRuntimeSettings(&RuntimeSettingsOverride{Browser: source.Browser}).Browser
	}
	if effective != nil && effective.Headless == nil && effective.DeviceProfile == "" && effective.TouchMode == nil && effective.Orientation == "" {
		effective = nil
	}
	if target.BrowserConfig != nil {
		target.BrowserConfig = cloneViaJSON(target.BrowserConfig)
		if effective == nil {
			target.BrowserConfig.Headless = nil
			target.BrowserConfig.DeviceProfile = ""
			target.BrowserConfig.TouchMode = nil
			target.BrowserConfig.Orientation = ""
		} else {
			target.BrowserConfig.Headless = cloneBoolPointer(effective.Headless)
			target.BrowserConfig.DeviceProfile = effective.DeviceProfile
			target.BrowserConfig.TouchMode = cloneBoolPointer(effective.TouchMode)
			target.BrowserConfig.Orientation = effective.Orientation
		}
		target.Browser = nil
		return
	}
	target.Browser = effective
}

func cloneBoolPointer(value *bool) *bool {
	if value == nil {
		return nil
	}
	cloned := *value
	return &cloned
}

func runtimeSettingsOverrideEmpty(settings *RuntimeSettingsOverride) bool {
	return settings == nil ||
		(settings.Iterations == nil && settings.Pacing == nil && settings.ThinkTime == nil &&
			settings.ErrorHandling == nil && settings.TransactionSLA == nil && settings.Browser == nil && settings.LogLevel == "" &&
			settings.AutoTransactions == "" && settings.BaseURL == "" && settings.Log == nil &&
			settings.Results == nil && settings.RunLogic == nil && settings.WebSocket == nil && settings.HTTP == nil && settings.WebRuntime == nil &&
			settings.SOAP == nil && settings.BrowserConfig == nil && settings.BrowserEmulation == nil &&
			settings.JavaVuser == nil && len(presentRuntimeProtocolSections(settings)) == 0 &&
			len(settings.Env) == 0 && len(settings.RedactionRules) == 0 && len(settings.OverrideFields) == 0)
}

// fieldApplicableForProtocol reports whether a runtime override field is meaningful
// for a group running the given script protocol. Native protocol sections apply
// only to their protocol family and browser device/runtime settings only to the
// browser protocol; every other field is universal. Both the apply path here and
// the editor's "Not applicable" rows must consume the same predicate to avoid
// drift.
func fieldApplicableForProtocol(field, protocol string) bool {
	if applies, ok := runtimeProtocolFieldApplies(field, protocol); ok {
		return applies
	}
	switch field {
	case "browser", "browser_config":
		return protocolFamilyIsBrowser(protocol)
	case "http":
		// HTTP transport applies to HTTP-family protocols. The browser adapter
		// reads only the section's browser-catalogued rows (HTTP errors as
		// warnings, browserReadHTTP); its proxy, credentials, certificates and
		// timeouts come from browser_config.
		return isHTTPProtocol(protocol) || protocolFamilyIsBrowser(protocol)
	case "soap":
		return strings.EqualFold(strings.TrimSpace(protocol), "soap")
	case "browser_emulation":
		// Browser emulation drives the HTTP replay engine; the browser adapter
		// reads only its new-user cache rows (browserReadBrowserEmulation), and
		// the browser protocol's emulation home stays browser_config.
		return isHTTPProtocol(protocol) || protocolFamilyIsBrowser(protocol)
	case "base_url":
		// The protocols whose adapter targets config.base_url (the catalog's
		// protocol tags); messaging, database, network, Appium and Java VUser
		// scripts have none.
		return catalogPathAppliesToProtocol("config.base_url", protocol)
	case "results", "results.property_analytics":
		// Property analytics and CSV exports run for every protocol.
		return true
	case "results.message_detail":
		// Exchange capture records HTTP-family exchanges; the engine refuses
		// sampled and adaptive capture for any other protocol, the legacy
		// https, web and web_http spellings included (no engine protocol is
		// registered under them).
		return dsl.MessageDetailCaptureSupported(protocol)
	case "websocket":
		// WebSocket scripts, and HTTP scripts whose ws_* steps run on the
		// same settings (the ws_* actions accept both protocols).
		family := dsl.ProtocolFamily(strings.ToLower(strings.TrimSpace(protocol)))
		return family == "websocket" || family == "http" || family == "https" || family == "web" || family == "web_http"
	case "web_runtime":
		return protocolFamilyIsBrowser(protocol) || isHTTPProtocol(protocol)
	case "java_vuser":
		return strings.EqualFold(strings.TrimSpace(protocol), "java_vuser")
	default:
		// iterations, pacing, think_time, error_handling, log, run_logic, log_level
		// and auto_transactions are universal.
		return true
	}
}

// catalogPathAppliesToProtocol reports whether the config catalog lists path
// for the protocol (an empty protocol lists every row).
func catalogPathAppliesToProtocol(path, protocol string) bool {
	for _, entry := range dsl.ConfigCatalogForFilter(protocol, "") {
		if entry.Path == path {
			return true
		}
	}
	return false
}

// browserReadBrowserEmulation trims a copied browser emulation section to the
// rows the browser adapter reads (the new-user cache rows), for a copy onto a
// browser group; the HTTP replay identity and cache simulation stay off it.
func browserReadBrowserEmulation(next *RuntimeSettingsOverride) *RuntimeSettingsOverride {
	if next == nil {
		return nil
	}
	if next.BrowserEmulation != nil {
		var trimmed *dsl.BrowserEmulationConfig
		if cache := next.BrowserEmulation.Cache; cache != nil && (cache.NewUserEachIteration != nil || cache.ClearCacheForNewUser != nil) {
			trimmed = &dsl.BrowserEmulationConfig{Cache: &dsl.BrowserCacheSimulationConfig{
				NewUserEachIteration: cache.NewUserEachIteration,
				ClearCacheForNewUser: cache.ClearCacheForNewUser,
			}}
		}
		next.BrowserEmulation = trimmed
	}
	if len(next.OverrideFields) > 0 {
		next.OverrideFields = slices.DeleteFunc(slices.Clone(next.OverrideFields), func(path string) bool {
			if !strings.HasPrefix(path, "browser_emulation.") {
				return false
			}
			switch path {
			case "browser_emulation.cache", "browser_emulation.cache.new_user_each_iteration", "browser_emulation.cache.clear_cache_for_new_user":
				return false
			}
			return true
		})
	}
	if runtimeSettingsOverrideEmpty(next) {
		return nil
	}
	return next
}

// browserHonoredHTTPLeaves are the config.http leaves the browser adapter
// reads: the rows the config catalog lists for the browser protocol (HTTP
// errors as warnings). Every other HTTP row is inert on a browser script.
var browserHonoredHTTPLeaves = sync.OnceValue(func() map[string]bool {
	leaves := map[string]bool{}
	for _, entry := range dsl.ConfigCatalogForFilter("browser", "") {
		if leaf, ok := strings.CutPrefix(entry.Path, "config.http."); ok && slices.Contains(entry.Protocols, "browser") {
			leaves[leaf] = true
		}
	}
	return leaves
})

// browserHTTPPathHonored reports whether an http override path (http.LEAF)
// is one the browser adapter reads, or the whole section that holds it.
func browserHTTPPathHonored(path string) bool {
	if path == "http" {
		return true
	}
	leaf, ok := strings.CutPrefix(path, "http.")
	if !ok {
		return true
	}
	for honored := range browserHonoredHTTPLeaves() {
		if leaf == honored || strings.HasPrefix(leaf, honored+".") {
			return true
		}
	}
	return false
}

// browserReadHTTP trims a copied HTTP section to the leaves the browser
// adapter reads, for a copy onto a browser group (mirrors the dashboard
// browserReadHTTP); the HTTP replay's proxy, TLS, auth and timeouts stay off it.
func browserReadHTTP(next *RuntimeSettingsOverride) *RuntimeSettingsOverride {
	if next == nil {
		return nil
	}
	if next.HTTP != nil {
		var full map[string]any
		trimmed := map[string]any{}
		if raw, err := json.Marshal(next.HTTP); err == nil && json.Unmarshal(raw, &full) == nil {
			for key, value := range full {
				if browserHonoredHTTPLeaves()[key] {
					trimmed[key] = value
				}
			}
		}
		next.HTTP = nil
		if len(trimmed) > 0 {
			var kept dsl.HTTPConfig
			if raw, err := json.Marshal(trimmed); err == nil && json.Unmarshal(raw, &kept) == nil {
				next.HTTP = &kept
			}
		}
	}
	if len(next.OverrideFields) > 0 {
		next.OverrideFields = slices.DeleteFunc(slices.Clone(next.OverrideFields), func(path string) bool {
			return !browserHTTPPathHonored(path)
		})
	}
	if runtimeSettingsOverrideEmpty(next) {
		return nil
	}
	return next
}

// keepTargetMessageDetail restores the target's own exchange capture setting
// (value and override path) after a results copy onto a group whose protocol
// does not capture exchanges.
func keepTargetMessageDetail(next, prior *RuntimeSettingsOverride) *RuntimeSettingsOverride {
	var priorDetail *dsl.MessageDetailConfig
	if prior != nil && prior.Results != nil && prior.Results.MessageDetail != nil {
		priorDetail = cloneViaJSON(prior.Results.MessageDetail)
	}
	if next == nil {
		if priorDetail == nil {
			return nil
		}
		next = &RuntimeSettingsOverride{}
	}
	if next.Results != nil {
		results := *next.Results
		results.MessageDetail = priorDetail
		next.Results = &results
	} else if priorDetail != nil {
		next.Results = &dsl.ResultsConfig{MessageDetail: priorDetail}
	}
	if next.Results != nil && reflect.ValueOf(*next.Results).IsZero() {
		next.Results = nil
	}
	if len(next.OverrideFields) > 0 {
		isDetailPath := func(path string) bool {
			return path == "results.message_detail" || strings.HasPrefix(path, "results.message_detail.")
		}
		fields := slices.DeleteFunc(slices.Clone(next.OverrideFields), isDetailPath)
		if priorDetail != nil {
			priorFields := resolveEffectiveOverrideFields(prior)
			added := false
			for _, path := range priorFields {
				if isDetailPath(path) {
					fields = append(fields, path)
					added = true
				}
			}
			if !added && !slices.Contains(fields, "results") {
				fields = append(fields, "results.message_detail")
			}
		}
		next.OverrideFields = fields
	}
	if runtimeSettingsOverrideEmpty(next) {
		return nil
	}
	return next
}

func protocolFamilyIsBrowser(protocol string) bool {
	return strings.EqualFold(strings.TrimSpace(protocol), "browser")
}

// isHTTPProtocol reports whether a script protocol uses HTTP transport, so the HTTP
// and web-runtime override sections are applicable. It accepts the engine's
// HTTP family (http and its versioned aliases http/1.1, http/2, http/3, soap,
// java_http) plus the legacy https, web_http and web spellings.
func isHTTPProtocol(protocol string) bool {
	if dsl.IsHTTPFamilyProtocol(protocol) {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(protocol)) {
	case "https", "web_http", "web":
		return true
	}
	return false
}
