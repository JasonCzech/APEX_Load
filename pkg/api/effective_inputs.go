package api

import (
	"context"
	"crypto/sha256"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"reflect"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/scrub"
	"github.com/jasonczech/apexload/pkg/storage"
)

const (
	maxManifestInputsParameters     = 256
	maxManifestInputsDataNeeds      = 64
	maxManifestParameterValues      = 20
	maxManifestInlinePreviewLen     = 256
	effectiveInputsIssueScript      = "script_unavailable"
	effectiveInputsIssueGroup       = "unknown_group"
	effectiveInputsIssueInvalid     = "invalid_value"
	effectiveInputsIssueCred        = "credential_shaped"
	effectiveInputsIssueJavaVuser   = "java_vuser_approval"
	effectiveInputsIssueFileSrc     = "binding_replaces_file_source"
	effectiveInputsIssueMissCol     = "binding_missing_column"
	effectiveInputsIssueLiveParam   = "live_binding_file_parameter"
	effectiveInputsIssueLiveForEach = "live_binding_for_each"
	// A script dataset that links a data pool cannot be served: the link must
	// be chosen again; the data pool is gone or in another project (one code,
	// so an issue never reveals that an id exists elsewhere); it is archived,
	// has no active rows (or rows with no columns), could not be read, or
	// cannot serve a column the script reads.
	effectiveInputsIssueLinkUnresolved = "data_pool_link_unresolved"
	effectiveInputsIssueLinkMissing    = "data_pool_link_unavailable"
	effectiveInputsIssueLinkArchived   = "data_pool_link_archived"
	effectiveInputsIssueLinkEmpty      = "data_pool_link_empty"
	effectiveInputsIssueLinkUnreadable = "data_pool_link_unreadable"
	effectiveInputsIssueLinkMissCol    = "data_pool_link_missing_column"
	// A binding's data pool has no value in any active row for a column the
	// script reads.
	effectiveInputsIssueBindingEmptyCol = "binding_empty_column"
	// Two scripts of a run declare one live table name differently, or one
	// declares a name another holds as its own dataset.
	effectiveInputsIssueScriptLiveConflict = "script_live_table_conflict"
	// A script's live table declaration has no data pool or project live table
	// chosen.
	effectiveInputsIssueScriptLiveUnresolved = "script_live_table_unresolved"
	effectiveInputsSeverityError             = "error"
	effectiveInputsSeverityWarning           = "warning"
	// parameterPatchLayerScript labels a binding a script's own live table
	// declaration supplies; it is the lowest data layer.
	parameterPatchLayerScript    = "script"
	parameterPatchLayerScenario  = "scenario"
	parameterPatchLayerPlanEntry = "plan_entry"
	parameterPatchLayerRun       = "run"
)

// EffectiveInputsRequest evaluates merged data needs, parameter overrides, and
// actionable input issues across scenario, execution plan entry, and run layers
// without saving anything. Unlike POST /api/v1/tests (where a non-nil data_pools
// array replaces scenario bindings wholesale), plan_entry.data_pools and
// run.data_pools overlay base bindings by alias for preview convenience.
type EffectiveInputsRequest struct {
	ProjectID  string                        `json:"project_id,omitempty"`
	ScenarioID string                        `json:"scenario_id,omitempty"`
	Groups     []EffectiveInputsGroupRequest `json:"groups,omitempty"`
	// DataPools overrides base bindings wholesale when scenario_id is set
	// (including [] to evaluate with no base bindings), or supplies draft base
	// bindings when evaluating without scenario_id.
	DataPools []storage.ScenarioDataPoolBinding `json:"data_pools,omitempty"`
	// PlanEntry overlays base bindings and parameter overrides for previewing an
	// execution plan entry (plan_entry.data_pools overlays by alias).
	PlanEntry *EffectiveInputsLayer `json:"plan_entry,omitempty"`
	// Run overlays scenario and plan-entry bindings and parameter overrides for
	// preview convenience (run.data_pools overlays by alias).
	Run *EffectiveInputsLayer `json:"run,omitempty"`
}

// EffectiveInputsGroupRequest identifies a draft scenario group and optional
// scenario-layer parameter overrides for evaluation.
type EffectiveInputsGroupRequest struct {
	Name               string                        `json:"name,omitempty"`
	ScriptID           string                        `json:"script_id"`
	ParameterOverrides map[string]dsl.ParameterPatch `json:"parameter_overrides,omitempty"`
}

// EffectiveInputsLayer carries data-pool bindings and parameter overrides for
// one execution layer (plan_entry or run).
type EffectiveInputsLayer struct {
	DataPools          []storage.ScenarioDataPoolBinding        `json:"data_pools,omitempty"`
	ParameterOverrides map[string]map[string]dsl.ParameterPatch `json:"parameter_overrides,omitempty"`
}

// EffectiveInputsResponse is the unified disclosure-safe evaluation view
// returned by POST /api/v1/scenarios/effective-inputs and GET /api/v1/tests/{id}/inputs.
type EffectiveInputsResponse struct {
	TestID      string                 `json:"test_id,omitempty"`
	Status      string                 `json:"status,omitempty"`
	Editable    bool                   `json:"editable"`
	Snapshot    bool                   `json:"snapshot,omitempty"`
	Fingerprint string                 `json:"fingerprint,omitempty"`
	Groups      []EffectiveInputsGroup `json:"groups"`
	Issues      []EffectiveInputsIssue `json:"issues,omitempty"`
}

// EffectiveInputsGroup describes the merged data needs and parameter definitions
// of one workload group after applying all active layers.
type EffectiveInputsGroup struct {
	Name          string               `json:"name"`
	GroupIndex    int                  `json:"group_index"`
	ScriptID      string               `json:"script_id"`
	ScriptName    string               `json:"script_name,omitempty"`
	ScriptVersion string               `json:"script_version,omitempty"`
	Revision      string               `json:"revision,omitempty"`
	Data          []EffectiveDataNeed  `json:"data"`
	Parameters    []EffectiveParameter `json:"parameters"`
}

// EffectiveDataNeed describes one logical data alias required or bound for a
// group together with the resolved backing source and columns.
type EffectiveDataNeed struct {
	Alias                string   `json:"alias"`
	Columns              []string `json:"columns,omitempty"`
	AvailableColumns     []string `json:"available_columns,omitempty"`
	Source               string   `json:"source"`
	Strategy             string   `json:"strategy,omitempty"`
	ReplacesScriptSource bool     `json:"replaces_script_source,omitempty"`
	Layer                string   `json:"layer,omitempty"`
	PoolID               string   `json:"pool_id,omitempty"`
	PoolName             string   `json:"pool_name,omitempty"`
	ProjectTableID       string   `json:"project_table_id,omitempty"`
	ReadsEachIteration   bool     `json:"reads_each_iteration,omitempty"`
	UsesTableSteps       bool     `json:"uses_table_steps,omitempty"`
	// ReplacedSourceType is the DSL type of the script dataset a binding
	// replaces ("data_pool" for a link, "live_table" for a declaration), so a
	// view can say what it overrides.
	ReplacedSourceType string `json:"replaced_source_type,omitempty"`
	// LiveTable summarizes a live table need at any layer.
	LiveTable *EffectiveLiveTableSummary `json:"live_table,omitempty"`
}

// EffectiveLiveTableSummary describes the live table behind a data need.
type EffectiveLiveTableSummary struct {
	Scope          string `json:"scope"`
	Profile        string `json:"profile,omitempty"`
	SeedPolicy     string `json:"seed_policy,omitempty"`
	EndMode        string `json:"end_mode,omitempty"`
	Durability     string `json:"durability,omitempty"`
	OutputPoolName string `json:"output_pool_name,omitempty"`
	EmptyPolicy    string `json:"empty_policy,omitempty"`
	// DeclaredInGroups names the groups whose scripts declare this live table.
	DeclaredInGroups []string `json:"declared_in_groups,omitempty"`
}

func effectiveLiveTableSummary(binding storage.ScenarioDataPoolBinding) *EffectiveLiveTableSummary {
	summary := &EffectiveLiveTableSummary{Scope: canonicalLiveTableScope(binding.Scope)}
	if options := binding.LiveOptions; options != nil {
		summary.Profile = options.Profile
		summary.SeedPolicy = options.SeedPolicy
		summary.EndMode = options.EndMode
		summary.Durability = options.Durability
		summary.OutputPoolName = options.OutputPoolName
		summary.EmptyPolicy = options.EmptyPolicy
	}
	return summary
}

// annotateDeclaredLiveTables names, on each live table need, the groups whose
// scripts declare it.
func annotateDeclaredLiveTables(groups []EffectiveInputsGroup, declaredIn map[string][]string) {
	for gi := range groups {
		for ni := range groups[gi].Data {
			need := &groups[gi].Data[ni]
			if need.LiveTable == nil {
				continue
			}
			if names := declaredIn[strings.ToLower(strings.TrimSpace(need.Alias))]; len(names) > 0 {
				need.LiveTable.DeclaredInGroups = append([]string(nil), names...)
			}
		}
	}
}

// EffectiveParameter describes the baseline script definition (when present),
// effective definition after layers, and per-field override provenance.
type EffectiveParameter struct {
	Name             string            `json:"name"`
	Script           *dsl.Parameter    `json:"script,omitempty"`
	Effective        dsl.Parameter     `json:"effective"`
	OverriddenFields map[string]string `json:"overridden_fields,omitempty"`
}

// RunInputsSnapshot freezes the bounded disclosure-safe effective inputs of a
// run for provenance and test manifests.
type RunInputsSnapshot struct {
	CapturedAt time.Time              `json:"captured_at"`
	Groups     []EffectiveInputsGroup `json:"groups"`
	Truncated  bool                   `json:"truncated,omitempty"`
}

var errTestInputsUnavailable = errors.New("inputs are no longer retained for this run")

type effectiveInputsNotFoundError struct {
	message string
}

func (e *effectiveInputsNotFoundError) Error() string {
	return e.message
}

type layeredDataBinding struct {
	layer   string
	binding storage.ScenarioDataPoolBinding
}

type evaluateGroupInputsSpec struct {
	GroupIndex       int
	GroupName        string
	ScriptID         string
	Script           *dsl.Script
	RuntimeSettings  *RuntimeSettingsOverride
	Layers           []dsl.ParameterPatchLayer
	Bindings         []layeredDataBinding
	BindingAliases   []string
	CheckBindings    bool
	ValidatePoolRefs bool
	AllowMissingPool bool
	PoolStore        dataPoolPersistence
	ProjectID        string
	// Shapes memoizes data pool reads across the groups of one request.
	Shapes *dataPoolShapeCache
	// CheckBindingValues reports a bound column no active row has a value
	// for, as test creation refuses it.
	CheckBindingValues bool
}

type groupInputsEvalResult struct {
	Group               EffectiveInputsGroup
	EffectiveParameters []dsl.Parameter
	Sources             map[string]map[string]string
	Issues              []EffectiveInputsIssue
}

// EvaluateEffectiveInputs computes merged data needs, effective parameter
// definitions, and actionable input issues across scenario, plan_entry, and
// run layers.
func (tr *TestRunner) EvaluateEffectiveInputs(req EffectiveInputsRequest, poolStore dataPoolPersistence) (*EffectiveInputsResponse, error) {
	if tr == nil {
		return nil, fmt.Errorf("test runner is required")
	}
	if poolStore == nil {
		poolStore = tr.dataPoolStore
	}

	var scenario *StoredScenario
	projectID := ""
	if scenarioID := strings.TrimSpace(req.ScenarioID); scenarioID != "" {
		loaded, ok := tr.GetScenario(scenarioID)
		if !ok || loaded == nil {
			return nil, &effectiveInputsNotFoundError{message: fmt.Sprintf("scenario %q not found", scenarioID)}
		}
		scenario = loaded
		projectID = normalizeProjectID(loaded.ProjectID)
		if strings.TrimSpace(req.ProjectID) != "" && normalizeProjectID(req.ProjectID) != projectID {
			return nil, &effectiveInputsNotFoundError{message: fmt.Sprintf("scenario %q not found", scenarioID)}
		}
	} else if strings.TrimSpace(req.ProjectID) != "" {
		projectID = normalizeProjectID(req.ProjectID)
	}

	groupReqs, scenarioBindings := resolveScenarioDraftForEffectiveInputs(req, scenario)
	if len(groupReqs) > maxManagedTestGroups {
		return nil, fmt.Errorf("too many workload groups (%d exceeds limit %d)", len(groupReqs), maxManagedTestGroups)
	}

	var planEntryOverrides map[string]map[string]dsl.ParameterPatch
	if req.PlanEntry != nil && len(req.PlanEntry.ParameterOverrides) > 0 {
		normalized, err := normalizeGroupParameterOverrides("plan_entry parameter_overrides", req.PlanEntry.ParameterOverrides)
		if err != nil {
			return nil, err
		}
		planEntryOverrides = normalized
	}
	var runOverrides map[string]map[string]dsl.ParameterPatch
	if req.Run != nil && len(req.Run.ParameterOverrides) > 0 {
		normalized, err := normalizeGroupParameterOverrides("run parameter_overrides", req.Run.ParameterOverrides)
		if err != nil {
			return nil, err
		}
		runOverrides = normalized
	}

	type resolvedGroupInput struct {
		req        EffectiveInputsGroupRequest
		script     *dsl.Script
		name       string
		scriptName string
	}
	resolvedGroups := make([]resolvedGroupInput, len(groupReqs))
	groupNames := make([]string, len(groupReqs))
	byNormName := make(map[string]struct{}, len(groupReqs))

	hasMissingScript := false
	for index, grp := range groupReqs {
		if _, err := normalizeParameterOverrides("group parameter_overrides", grp.ParameterOverrides); err != nil {
			return nil, fmt.Errorf("group[%d]: %w", index, err)
		}
		var script *dsl.Script
		scriptName := strings.TrimSpace(grp.Name)
		if id := strings.TrimSpace(grp.ScriptID); id != "" {
			stored, ok := tr.GetScript(id)
			if ok && stored != nil && stored.Script != nil && normalizeProjectID(stored.ProjectID) != projectID &&
				(strings.TrimSpace(req.ProjectID) != "" || strings.TrimSpace(req.ScenarioID) != "") {
				// A script of another project is answered as a missing one,
				// so a viewer cannot learn which ids exist elsewhere.
				ok = false
			}
			if ok && stored != nil && stored.Script != nil {
				candidateProjectID := normalizeProjectID(stored.ProjectID)
				if projectID == "" {
					projectID = candidateProjectID
				}
				if candidateProjectID != projectID {
					return nil, fmt.Errorf("group scripts span multiple projects")
				}
				script = stored.Script
				if stored.Name != "" {
					scriptName = stored.Name
				} else if script.Name != "" {
					scriptName = script.Name
				}
			} else {
				hasMissingScript = true
			}
		}
		name := effectiveGroupName(grp.Name, scriptName, index, len(groupReqs))
		groupNames[index] = name
		byNormName[normalizeEffectiveGroupName(name)] = struct{}{}
		resolvedGroups[index] = resolvedGroupInput{
			req:        grp,
			script:     script,
			name:       name,
			scriptName: scriptName,
		}
	}
	if projectID == "" {
		if hasMissingScript {
			return nil, &effectiveInputsNotFoundError{message: "script not found"}
		}
		return nil, fmt.Errorf("project_id or scenario_id is required")
	}

	var allIssues []EffectiveInputsIssue
	allIssues = append(allIssues, collectUnmatchedLayerGroupIssues(planEntryOverrides, byNormName, groupNames, "plan_entry")...)
	allIssues = append(allIssues, collectUnmatchedLayerGroupIssues(runOverrides, byNormName, groupNames, "run")...)

	scriptLiveGroups := make([]scriptLiveTableGroup, 0, len(resolvedGroups))
	for index, rg := range resolvedGroups {
		scriptLiveGroups = append(scriptLiveGroups, scriptLiveTableGroup{Index: index, GroupName: rg.name, ScriptName: rg.scriptName, Script: rg.script})
	}
	scriptLiveBindings, declaredLive, liveConflicts, liveErr := deriveScriptLiveTableBindings(scriptLiveGroups)
	if liveErr != nil {
		allIssues = append(allIssues, EffectiveInputsIssue{Severity: effectiveInputsSeverityError, Code: effectiveInputsIssueInvalid, Layer: parameterPatchLayerScript, Message: liveErr.Error()})
	}
	overriddenByHigherLayer := map[string]bool{}
	for _, layer := range [][]storage.ScenarioDataPoolBinding{scenarioBindings, layerBindings(req.PlanEntry), layerBindings(req.Run)} {
		for _, binding := range layer {
			overriddenByHigherLayer[strings.ToLower(strings.TrimSpace(binding.Alias))] = true
		}
	}
	for _, conflict := range liveConflicts {
		if overriddenByHigherLayer[strings.ToLower(conflict.Alias)] {
			continue
		}
		code := effectiveInputsIssueScriptLiveConflict
		if conflict.Kind == scriptLiveTableConflictUnresolved {
			code = effectiveInputsIssueScriptLiveUnresolved
		}
		allIssues = append(allIssues, EffectiveInputsIssue{Severity: effectiveInputsSeverityError, Code: code, Alias: conflict.Alias, Layer: parameterPatchLayerScript, Message: conflict.Message})
	}
	declaredLiveIn := map[string][]string{}
	for index, rg := range resolvedGroups {
		for _, declaration := range declaredLive[index] {
			key := strings.ToLower(strings.TrimSpace(declaration.Source.Name))
			declaredLiveIn[key] = append(declaredLiveIn[key], rg.name)
		}
	}

	layeredBindings, bindingIssues := collectLayeredDataBindings(
		bindingLayerInput{layer: parameterPatchLayerScript, bindings: scriptLiveBindings},
		bindingLayerInput{layer: parameterPatchLayerScenario, bindings: scenarioBindings},
		bindingLayerInput{layer: parameterPatchLayerPlanEntry, bindings: layerBindings(req.PlanEntry)},
		bindingLayerInput{layer: parameterPatchLayerRun, bindings: layerBindings(req.Run)},
	)
	allIssues = append(allIssues, bindingIssues...)
	// A higher layer's binding that is exactly what the scripts declare is
	// the script's own, as test creation records it.
	scriptLiveByAlias := map[string]storage.ScenarioDataPoolBinding{}
	for _, binding := range scriptLiveBindings {
		scriptLiveByAlias[strings.ToLower(binding.Alias)] = binding
	}
	for i := range layeredBindings {
		if declaredBinding, ok := scriptLiveByAlias[strings.ToLower(strings.TrimSpace(layeredBindings[i].binding.Alias))]; ok && layeredBindings[i].layer != parameterPatchLayerScript && sameLiveTableBinding(layeredBindings[i].binding, declaredBinding) {
			layeredBindings[i].layer = parameterPatchLayerScript
		}
	}

	// Each data pool is read once for the whole request.
	shapes := newDataPoolShapeCache(poolStore)
	outGroups := make([]EffectiveInputsGroup, 0, len(resolvedGroups))
	for index, rg := range resolvedGroups {
		layers := []dsl.ParameterPatchLayer{
			{Name: parameterPatchLayerScenario, Patches: rg.req.ParameterOverrides},
			{Name: parameterPatchLayerPlanEntry, Patches: matchingPlanEntryParameterPatches(planEntryOverrides, rg.name)},
			{Name: parameterPatchLayerRun, Patches: matchingPlanEntryParameterPatches(runOverrides, rg.name)},
		}
		res, err := evaluateGroupInputs(evaluateGroupInputsSpec{
			GroupIndex:         index,
			GroupName:          rg.name,
			ScriptID:           strings.TrimSpace(rg.req.ScriptID),
			Script:             rg.script,
			Layers:             layers,
			Bindings:           layeredBindings,
			CheckBindings:      true,
			ValidatePoolRefs:   true,
			PoolStore:          poolStore,
			ProjectID:          projectID,
			Shapes:             shapes,
			CheckBindingValues: true,
		})
		if err != nil {
			return nil, err
		}
		outGroups = append(outGroups, res.Group)
		allIssues = append(allIssues, res.Issues...)
	}

	annotateDeclaredLiveTables(outGroups, declaredLiveIn)
	return &EffectiveInputsResponse{
		Editable:    true,
		Fingerprint: fingerprintEffectiveInputs(outGroups, allIssues),
		Groups:      outGroups,
		Issues:      allIssues,
	}, nil
}

// GetTestEffectiveInputs returns the effective inputs of a stored or running
// test, using the frozen snapshot once started/completed when available.
func (tr *TestRunner) GetTestEffectiveInputs(id string, poolStore dataPoolPersistence) (*EffectiveInputsResponse, error) {
	if tr == nil {
		return nil, fmt.Errorf("test runner is required")
	}
	if poolStore == nil {
		poolStore = tr.dataPoolStore
	}

	tr.refreshTestsForHARead()
	test, durable, err := tr.durableTestGroupSettingsSnapshotForHARead(id)
	if err != nil {
		return nil, err
	}
	var locked bool
	if !durable {
		tr.mu.RLock()
		locked = true
		resolvedID := tr.resolveRefKeyLocked(id)
		var ok bool
		test, ok = tr.tests[resolvedID]
		if !ok || test == nil {
			tr.mu.RUnlock()
			return nil, errTestGroupSettingsTestNotFound
		}
	}

	testID := test.ID
	status := test.Status
	projectID := normalizeProjectID(test.ProjectID)
	scenarioID := strings.TrimSpace(test.ScenarioID)
	editableVal := testGroupSettingsEditableStatus(status)
	var frozenInputs *RunInputsSnapshot
	if !editableVal && test.initialArchiveProvenance != nil && test.initialArchiveProvenance.Inputs != nil {
		frozenInputs = cloneRunInputsSnapshot(test.initialArchiveProvenance.Inputs)
	}
	dataPools := cloneScenarioDataPoolBindings(test.DataPools)
	scenarioDataPools := cloneScenarioDataPoolBindings(test.scenarioDataPools)
	groups := cloneTestGroupInputSnapshotsLocked(test.Groups)
	if locked {
		tr.mu.RUnlock()
	}

	if !editableVal && frozenInputs == nil {
		frozenInputs = tr.loadArchivedRunInputsSnapshot(testID, projectID)
	}
	if !editableVal && frozenInputs != nil {
		masked := maskRunInputsSnapshot(frozenInputs)
		return &EffectiveInputsResponse{
			TestID:      testID,
			Status:      status,
			Editable:    editableVal,
			Snapshot:    true,
			Fingerprint: fingerprintEffectiveInputs(masked.Groups, nil),
			Groups:      masked.Groups,
		}, nil
	}
	if !editableVal && frozenInputs == nil && anyGroupScriptMissing(groups) {
		return nil, errTestInputsUnavailable
	}

	scenarioBindings := scenarioDataPools
	if len(scenarioBindings) == 0 && scenarioID != "" {
		if scenario, ok := tr.GetScenario(scenarioID); ok && scenario != nil && normalizeProjectID(scenario.ProjectID) == projectID {
			scenarioBindings = scenario.DataPools
		}
	}

	resGroups, issues, usedLibraryErr := tr.evaluateManagedTestGroupsInputs(
		projectID,
		groups,
		dataPools,
		scenarioBindings,
		poolStore,
		editableVal,
	)
	if usedLibraryErr != nil {
		return nil, usedLibraryErr
	}
	return &EffectiveInputsResponse{
		TestID:      testID,
		Status:      status,
		Editable:    editableVal,
		Snapshot:    false,
		Fingerprint: fingerprintEffectiveInputs(resGroups, issues),
		Groups:      resGroups,
		Issues:      issues,
	}, nil
}

func (tr *TestRunner) loadArchivedRunInputsSnapshot(testID, projectID string) *RunInputsSnapshot {
	if tr == nil {
		return nil
	}
	if record, err := tr.storedTestRecord(testID); err == nil && record != nil && normalizeProjectID(record.ProjectID) == normalizeProjectID(projectID) {
		if initial := decodeStoredInitialProvenance(record.InitialProvenance); initial != nil && initial.Inputs != nil {
			return cloneRunInputsSnapshot(initial.Inputs)
		}
	}
	if archiveRecord, ok := tr.GetRunArchive(testID); ok && archiveRecord != nil {
		if manifest, err := loadRunArchiveManifestFromRecord(archiveRecord); err == nil && manifest != nil {
			if projectID != "" && normalizeProjectID(manifest.Provenance.ProjectID) != normalizeProjectID(projectID) {
				return nil
			}
			if manifest.Provenance.Inputs != nil {
				return cloneRunInputsSnapshot(manifest.Provenance.Inputs)
			}
			if manifest.InitialProvenance != nil && manifest.InitialProvenance.Inputs != nil {
				return cloneRunInputsSnapshot(manifest.InitialProvenance.Inputs)
			}
		}
	}
	return nil
}

type bindingLayerInput struct {
	layer    string
	bindings []storage.ScenarioDataPoolBinding
}

func collectLayeredDataBindings(layers ...bindingLayerInput) ([]layeredDataBinding, []EffectiveInputsIssue) {
	var out []layeredDataBinding
	posByAlias := map[string]int{}
	var issues []EffectiveInputsIssue
	for _, layer := range layers {
		seenInLayer := map[string]struct{}{}
		for _, original := range layer.bindings {
			normalized, err := normalizeDataPoolBindingIntentWithLegacy([]storage.ScenarioDataPoolBinding{original}, false)
			if err != nil {
				issues = append(issues, EffectiveInputsIssue{
					Severity: effectiveInputsSeverityError,
					Code:     effectiveInputsIssueInvalid,
					Alias:    strings.TrimSpace(original.Alias),
					Layer:    layer.layer,
					Message:  err.Error(),
				})
				continue
			}
			b := normalized[0]
			key := strings.ToLower(b.Alias)
			if _, dup := seenInLayer[key]; dup {
				issues = append(issues, EffectiveInputsIssue{
					Severity: effectiveInputsSeverityError,
					Code:     effectiveInputsIssueInvalid,
					Alias:    b.Alias,
					Layer:    layer.layer,
					Message:  fmt.Sprintf("duplicate data pool binding alias %q", b.Alias),
				})
				continue
			}
			seenInLayer[key] = struct{}{}
			entry := layeredDataBinding{layer: layer.layer, binding: b}
			if idx, exists := posByAlias[key]; exists {
				out[idx] = entry
			} else {
				posByAlias[key] = len(out)
				out = append(out, entry)
			}
		}
	}
	return out, issues
}

func resolveScenarioDraftForEffectiveInputs(req EffectiveInputsRequest, scenario *StoredScenario) ([]EffectiveInputsGroupRequest, []storage.ScenarioDataPoolBinding) {
	var groups []EffectiveInputsGroupRequest
	if len(req.Groups) > 0 {
		groups = req.Groups
	} else if scenario != nil {
		groups = make([]EffectiveInputsGroupRequest, len(scenario.Scripts))
		for i, ref := range scenario.Scripts {
			groups[i] = EffectiveInputsGroupRequest{
				Name:               ref.Name,
				ScriptID:           ref.ScriptID,
				ParameterOverrides: ref.ParameterOverrides,
			}
		}
	}
	var bindings []storage.ScenarioDataPoolBinding
	if req.DataPools != nil {
		bindings = req.DataPools
	} else if scenario != nil {
		bindings = scenario.DataPools
	}
	return groups, bindings
}

func layerBindings(layer *EffectiveInputsLayer) []storage.ScenarioDataPoolBinding {
	if layer == nil {
		return nil
	}
	return layer.DataPools
}

func collectUnmatchedLayerGroupIssues(
	byGroup map[string]map[string]dsl.ParameterPatch,
	validGroups map[string]struct{},
	groupNames []string,
	layerName string,
) []EffectiveInputsIssue {
	if len(byGroup) == 0 {
		return nil
	}
	keys := make([]string, 0, len(byGroup))
	for key := range byGroup {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	var issues []EffectiveInputsIssue
	for _, key := range keys {
		if _, ok := validGroups[normalizeEffectiveGroupName(key)]; !ok {
			issues = append(issues, EffectiveInputsIssue{
				Severity: effectiveInputsSeverityError,
				Code:     effectiveInputsIssueGroup,
				Group:    key,
				Layer:    layerName,
				Message: fmt.Sprintf(
					"%s parameter_overrides names group %q, which the scenario does not have (groups: %s)",
					parameterPatchLayerLabel(layerName), key, strings.Join(groupNames, ", "),
				),
			})
		}
	}
	return issues
}

func evaluateGroupInputs(spec evaluateGroupInputsSpec) (groupInputsEvalResult, error) {
	out := groupInputsEvalResult{
		Group: EffectiveInputsGroup{
			Name:       spec.GroupName,
			GroupIndex: spec.GroupIndex,
			ScriptID:   spec.ScriptID,
			Data:       []EffectiveDataNeed{},
			Parameters: []EffectiveParameter{},
		},
	}
	if spec.Script == nil {
		out.Issues = append(out.Issues, EffectiveInputsIssue{
			Severity: effectiveInputsSeverityError,
			Code:     effectiveInputsIssueScript,
			Group:    spec.GroupName,
			Message:  fmt.Sprintf("script %q is unavailable", spec.ScriptID),
		})
		return out, nil
	}

	out.Group.ScriptName = spec.Script.Name
	out.Group.ScriptVersion = spec.Script.Version

	aliases := make([]string, 0, len(spec.BindingAliases)+len(spec.Bindings))
	seenAlias := map[string]struct{}{}
	for _, raw := range spec.BindingAliases {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		lower := strings.ToLower(trimmed)
		if _, exists := seenAlias[lower]; !exists {
			seenAlias[lower] = struct{}{}
			aliases = append(aliases, trimmed)
		}
	}
	for _, lb := range spec.Bindings {
		trimmed := strings.TrimSpace(lb.binding.Alias)
		if trimmed == "" {
			continue
		}
		lower := strings.ToLower(trimmed)
		if _, exists := seenAlias[lower]; !exists {
			seenAlias[lower] = struct{}{}
			aliases = append(aliases, trimmed)
		}
	}

	prevParams := cloneScriptParameters(spec.Script.Parameters)
	var appliedLayers []dsl.ParameterPatchLayer
	protectedIdx, protectedIdxErr := newProtectedParameterIndex(spec.Script)
	var sources map[string]map[string]string
	for _, layer := range spec.Layers {
		if len(layer.Patches) == 0 {
			continue
		}
		appliedLayers = append(appliedLayers, layer)
		if scriptRequiresJavaVuserAuthoringApproval(spec.Script) {
			out.Issues = append(out.Issues, EffectiveInputsIssue{
				Severity: effectiveInputsSeverityError,
				Code:     effectiveInputsIssueJavaVuser,
				Group:    spec.GroupName,
				Layer:    layer.Name,
				Message: fmt.Sprintf(
					"%q runs an approval-gated Java Vuser script; parameter overrides alter the approved content — change the parameters in the script and re-approve it",
					spec.GroupName,
				),
			})
		}
		stepRes := dsl.ApplyParameterPatchLayers(spec.Script.Parameters, appliedLayers)
		sources = stepRes.Sources
		for _, issue := range stepRes.Issues {
			if issue.Layer != layer.Name {
				continue
			}
			sev := effectiveInputsSeverityError
			if issue.Code == dsl.ParameterPatchUnknownParameter {
				sev = effectiveInputsSeverityWarning
			}
			out.Issues = append(out.Issues, EffectiveInputsIssue{
				Severity:  sev,
				Code:      issue.Code,
				Group:     spec.GroupName,
				Parameter: issue.Parameter,
				Field:     issue.Field,
				Layer:     issue.Layer,
				Message:   issue.Message,
			})
		}

		// Attribute credential and validation-probe failures to the layer that changed each parameter.
		prevByLower := indexParametersByLower(prevParams)
		if protectedIdxErr != nil {
			out.Issues = append(out.Issues, EffectiveInputsIssue{
				Severity: effectiveInputsSeverityError,
				Code:     effectiveInputsIssueCred,
				Group:    spec.GroupName,
				Layer:    layer.Name,
				Message:  protectedIdxErr.Error(),
			})
		}
		for _, nextParam := range stepRes.Parameters {
			key := strings.ToLower(strings.TrimSpace(nextParam.Name))
			prior, existed := prevByLower[key]
			if existed && reflect.DeepEqual(prior, nextParam) {
				continue
			}
			var singleBefore []dsl.Parameter
			if existed {
				singleBefore = []dsl.Parameter{prior}
			}
			if protectedIdxErr == nil {
				if _, credField, credErr := protectedIdx.check(singleBefore, []dsl.Parameter{nextParam}, "parameter overrides"); credErr != nil {
					out.Issues = append(out.Issues, EffectiveInputsIssue{
						Severity:  effectiveInputsSeverityError,
						Code:      effectiveInputsIssueCred,
						Group:     spec.GroupName,
						Parameter: nextParam.Name,
						Field:     credField,
						Layer:     layer.Name,
						Message:   credErr.Error(),
					})
				}
			}
		}
		if probeErr := validatePatchedParametersWithProbe(spec.Script, prevParams, stepRes.Parameters, aliases); probeErr != nil {
			out.Issues = append(out.Issues, EffectiveInputsIssue{
				Severity:  effectiveInputsSeverityError,
				Code:      effectiveInputsIssueInvalid,
				Group:     spec.GroupName,
				Parameter: matchParameterNameFromValidationError(probeErr.Error(), stepRes.Parameters),
				Layer:     layer.Name,
				Message:   probeErr.Error(),
			})
		}
		prevParams = stepRes.Parameters
	}

	out.EffectiveParameters = cloneScriptParameters(prevParams)
	out.Sources = cloneParameterOverrideSources(sources)

	if spec.CheckBindings {
		dataNeeds, bindingIssues := evaluateBindingDataNeeds(
			spec.PoolStore,
			spec.ProjectID,
			spec.GroupName,
			spec.Script,
			prevParams,
			spec.Bindings,
			nil,
			nil,
			spec.ValidatePoolRefs,
			spec.AllowMissingPool,
			dataPoolLinkMode{shapes: spec.Shapes, checkBindingValues: spec.CheckBindingValues},
		)
		out.Group.Data = dataNeeds
		out.Issues = append(out.Issues, bindingIssues...)
	}

	effectiveScript := cloneScriptWithParameters(spec.Script, prevParams)
	projectedParams, projErr := buildEffectiveParameters(spec.Script, effectiveScript, out.Sources)
	if projErr != nil {
		return groupInputsEvalResult{}, projErr
	}
	out.Group.Parameters = projectedParams
	return out, nil
}

func evaluateBindingDataNeeds(
	poolStore dataPoolPersistence,
	projectID string,
	groupName string,
	script *dsl.Script,
	parameters []dsl.Parameter,
	bindings []layeredDataBinding,
	sharedFallback []dsl.DataSource,
	// replacedSourcesOverride, for a created test, names the script datasets
	// its bindings replaced (lower-cased) and each one's DSL type when known.
	replacedSourcesOverride map[string]string,
	validatePoolRefs bool,
	allowMissingPool bool,
	links dataPoolLinkMode,
) ([]EffectiveDataNeed, []EffectiveInputsIssue) {
	if script == nil {
		return []EffectiveDataNeed{}, nil
	}
	// Callers that evaluate several groups share one cache, built on the same
	// store they pass here.
	shapes := links.shapes
	if shapes == nil {
		shapes = newDataPoolShapeCache(poolStore)
	}

	effectiveScript := cloneScriptWithParameters(script, parameters)
	refs := dsl.ScriptDataReferences(effectiveScript)
	refByLower := make(map[string]dsl.DataAliasReference, len(refs))
	for _, ref := range refs {
		lower := strings.ToLower(strings.TrimSpace(ref.Alias))
		if lower != "" {
			refByLower[lower] = ref
		}
	}

	bindingByLower := make(map[string]layeredDataBinding, len(bindings))
	for _, lb := range bindings {
		alias := strings.TrimSpace(lb.binding.Alias)
		if alias == "" {
			continue
		}
		lower := strings.ToLower(alias)
		bindingByLower[lower] = layeredDataBinding{layer: lb.layer, binding: lb.binding}
	}

	sharedByLower := make(map[string]dsl.DataSource, len(sharedFallback))
	for _, src := range sharedFallback {
		if name := strings.TrimSpace(src.Name); name != "" {
			sharedByLower[strings.ToLower(name)] = src
		}
	}

	type resolvedBindingMeta struct {
		lb             layeredDataBinding
		poolName       string
		cols           []string
		known          bool
		projectInvalid bool
		// foreign: the data pool is another project's, which a request that
		// checks pool references answers as a missing one.
		foreign      bool
		checkedExact bool
		sourceKind   string
	}
	metaCache := make(map[string]*resolvedBindingMeta, len(bindingByLower))
	resolveBinding := func(lower string) *resolvedBindingMeta {
		if m, cached := metaCache[lower]; cached {
			return m
		}
		lb, ok := bindingByLower[lower]
		if !ok {
			return nil
		}
		m := &resolvedBindingMeta{lb: lb}
		metaCache[lower] = m
		b := lb.binding
		m.poolName = strings.TrimSpace(b.PoolName)
		if b.Scope == "project" || b.ProjectTableID != "" {
			m.sourceKind = "project_table"
			cols, known, tableName := resolveProjectTableMeta(poolStore, projectID, b)
			m.poolName = tableName
			m.cols = cols
			m.known = known
			if !known {
				if sharedSrc, hasShared := sharedByLower[lower]; hasShared {
					if sharedCols := scriptDataSourceColumns(sharedSrc); len(sharedCols) > 0 {
						m.cols = sharedCols
						m.known = true
					}
				}
			}
			return m
		}
		if b.AccessMode == "live" {
			m.sourceKind = "live_table"
			if b.LiveOptions != nil && len(b.LiveOptions.Columns) > 0 {
				seen := map[string]bool{}
				m.cols = appendUniqueColumns(nil, seen, b.LiveOptions.Columns...)
				m.known = len(m.cols) > 0
			}
		} else {
			m.sourceKind = "data_pool"
		}
		if poolStore == nil {
			if !m.known {
				if sharedSrc, hasShared := sharedByLower[lower]; hasShared {
					m.cols = scriptDataSourceColumns(sharedSrc)
					m.known = len(m.cols) > 0
				}
			}
			return m
		}
		pool, err := poolStore.GetDataPool(b.PoolID)
		if err == nil && pool != nil && validatePoolRefs && projectID != "" && normalizeProjectID(pool.ProjectID) != normalizeProjectID(projectID) {
			// Answered exactly as a data pool that does not exist, so a
			// viewer cannot learn which pool ids exist in another project.
			m.foreign = true
			pool = nil
		}
		if err != nil || pool == nil {
			if !m.known {
				if sharedSrc, hasShared := sharedByLower[lower]; hasShared {
					m.cols = scriptDataSourceColumns(sharedSrc)
					m.known = len(m.cols) > 0
				}
			}
			// A missing pool leaves its columns unknown; missing-pool errors are
			// reported only where they are explicitly requested.
			return m
		}
		if projectID != "" && normalizeProjectID(pool.ProjectID) != normalizeProjectID(projectID) {
			m.projectInvalid = true
			return m
		}
		if strings.TrimSpace(pool.Name) != "" {
			m.poolName = pool.Name
		}
		cols, known := resolveDataPoolBindingColumnsFromPool(pool, b)
		if !known {
			if len(m.cols) > 0 {
				cols = m.cols
				known = true
			} else if sharedSrc, hasShared := sharedByLower[lower]; hasShared {
				if sharedCols := scriptDataSourceColumns(sharedSrc); len(sharedCols) > 0 {
					cols = sharedCols
					known = true
				}
			}
		} else if len(m.cols) > 0 {
			seen := make(map[string]bool, len(m.cols)+len(cols))
			merged := appendUniqueColumns(nil, seen, m.cols...)
			merged = appendUniqueColumns(merged, seen, cols...)
			cols = merged
		}
		m.cols = cols
		m.known = known
		return m
	}
	// readColumnsOf lists the columns the script reads through an alias, in
	// its templates and its parameters: the ones an exact read of the bound
	// data pool's rows must answer for, so it need not read every row.
	readColumnsOf := func(lower string) []string {
		var columns []string
		if ref, reads := refByLower[lower]; reads {
			columns = append(columns, ref.Columns...)
			columns = append(columns, ref.ColumnSpellings...)
			columns = append(columns, ref.ParameterColumns...)
		}
		for _, param := range parameters {
			if len(param.Values) > 0 {
				continue
			}
			canonicalType := dsl.CanonicalParameterType(param.Type)
			if canonicalType != "" && canonicalType != "file" && canonicalType != "list" {
				continue
			}
			if strings.ToLower(strings.TrimSpace(param.DataSource)) != lower {
				continue
			}
			if column := strings.TrimSpace(param.Column); column != "" {
				columns = append(columns, column)
			}
		}
		return columns
	}
	confirmExactForReadOnly := func(lower string, m *resolvedBindingMeta) {
		if m == nil || m.projectInvalid || m.foreign || m.checkedExact || m.lb.binding.Scope == "project" || m.lb.binding.AccessMode == "live" {
			return
		}
		m.checkedExact = true
		if exactCols, exactKnown, complete := shapes.exactColumns(m.lb.binding.PoolID, readColumnsOf(lower), m.cols); exactKnown {
			if !complete {
				// The read stopped once it had answered for every column the
				// script reads here, so a column only later rows carry is
				// not in it: the columns already known stay on offer.
				seen := map[string]bool{}
				exactCols = appendUniqueColumns(appendUniqueColumns(nil, seen, exactCols...), seen, m.cols...)
			}
			m.cols = exactCols
			m.known = true
		} else if sharedSrc, hasShared := sharedByLower[lower]; hasShared {
			if cols := scriptDataSourceColumns(sharedSrc); len(cols) > 0 {
				m.cols = cols
				m.known = true
			}
		}
	}

	var issues []EffectiveInputsIssue
	replacedLower := map[string]string{}
	fileReplacedLower := map[string]bool{}

	for _, lb := range bindings {
		lower := strings.ToLower(strings.TrimSpace(lb.binding.Alias))
		m := resolveBinding(lower)
		if m == nil {
			continue
		}
		if m.projectInvalid {
			issues = append(issues, EffectiveInputsIssue{
				Severity: effectiveInputsSeverityError,
				Code:     effectiveInputsIssueInvalid,
				Group:    groupName,
				Alias:    lb.binding.Alias,
				Layer:    lb.layer,
				Message:  fmt.Sprintf("data pool %q does not belong to project", lb.binding.PoolID),
			})
			continue
		}
		if validatePoolRefs && poolStore != nil {
			if lb.binding.Scope == "project" || strings.TrimSpace(lb.binding.ProjectTableID) != "" {
				if tableStore, hasTableStore := poolStore.(storage.ProjectLiveTableStore); hasTableStore && strings.TrimSpace(lb.binding.ProjectTableID) != "" && !allowMissingPool {
					ctx, cancel := context.WithTimeout(context.Background(), projectLiveTableServiceTimeout)
					table, err := tableStore.GetProjectLiveTable(ctx, normalizeProjectID(projectID), strings.TrimSpace(lb.binding.ProjectTableID))
					cancel()
					if err != nil || table == nil {
						issues = append(issues, EffectiveInputsIssue{
							Severity: effectiveInputsSeverityError,
							Code:     effectiveInputsIssueInvalid,
							Group:    groupName,
							Alias:    lb.binding.Alias,
							Layer:    lb.layer,
							Message:  fmt.Sprintf("project live table %q was not found", lb.binding.ProjectTableID),
						})
					}
				}
			} else if strings.TrimSpace(lb.binding.PoolID) != "" {
				if pool, err := poolStore.GetDataPool(lb.binding.PoolID); err == nil && pool != nil && !m.foreign {
					if pool.ArchivedAt != nil && !allowMissingPool {
						issues = append(issues, EffectiveInputsIssue{
							Severity: effectiveInputsSeverityError,
							Code:     effectiveInputsIssueInvalid,
							Group:    groupName,
							Alias:    lb.binding.Alias,
							Layer:    lb.layer,
							Message:  fmt.Sprintf("data pool %q is archived; restore it before binding or running it", pool.Name),
						})
					} else if pool.ArchivedAt == nil && !allowMissingPool && links.checkBindingValues && !isLiveDataBinding(lb.binding) {
						// Test creation refuses a read-only data pool with no
						// active rows, or one it cannot read. Only a draft is
						// judged on the data pool now: a created test runs the
						// rows it copied.
						if _, shapeErr := shapes.shape(strings.TrimSpace(lb.binding.PoolID), pool.ProjectID, nil); errors.Is(shapeErr, errDataPoolRowsEmpty) || errors.Is(shapeErr, errDataPoolRowsNoColumns) || errors.Is(shapeErr, errDataPoolRowsUnreadable) {
							issues = append(issues, EffectiveInputsIssue{
								Severity: effectiveInputsSeverityError,
								Code:     effectiveInputsIssueInvalid,
								Group:    groupName,
								Alias:    lb.binding.Alias,
								Layer:    lb.layer,
								Message:  dataPoolBindingError(lb.binding, pool, shapeErr).Error(),
							})
						}
					}
				} else if !allowMissingPool {
					issues = append(issues, EffectiveInputsIssue{
						Severity: effectiveInputsSeverityError,
						Code:     effectiveInputsIssueInvalid,
						Group:    groupName,
						Alias:    lb.binding.Alias,
						Layer:    lb.layer,
						Message:  fmt.Sprintf("data pool %q was not found", lb.binding.PoolID),
					})
				}
			}
		}
	}

	for _, ds := range script.DataSources {
		dsName := strings.TrimSpace(ds.Name)
		if dsName == "" {
			continue
		}
		lower := strings.ToLower(dsName)
		m := resolveBinding(lower)
		if m == nil {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(ds.Type), "file") {
			fileReplacedLower[lower] = true
			alias := strings.TrimSpace(m.lb.binding.Alias)
			issues = append(issues, EffectiveInputsIssue{
				Severity: effectiveInputsSeverityError,
				Code:     effectiveInputsIssueFileSrc,
				Group:    groupName,
				Alias:    alias,
				Layer:    m.lb.layer,
				Message: fmt.Sprintf(
					"data binding %q cannot replace script data source %q: it is a file data source read with {{file.%s}}; rename the binding alias",
					alias, ds.Name, ds.Name,
				),
			})
			continue
		}
		replacedLower[lower] = ds.Name
	}

	for _, param := range parameters {
		if len(param.Values) > 0 {
			continue
		}
		canonicalType := dsl.CanonicalParameterType(param.Type)
		if canonicalType != "" && canonicalType != "file" && canonicalType != "list" {
			continue
		}
		ds := strings.TrimSpace(param.DataSource)
		if ds == "" {
			continue
		}
		lower := strings.ToLower(ds)
		m := resolveBinding(lower)
		if m == nil || m.projectInvalid {
			continue
		}
		alias := strings.TrimSpace(m.lb.binding.Alias)
		if m.lb.binding.AccessMode == "live" {
			displayType := canonicalType
			if displayType == "" {
				displayType = "list"
			}
			issues = append(issues, EffectiveInputsIssue{
				Severity:  effectiveInputsSeverityError,
				Code:      effectiveInputsIssueLiveParam,
				Group:     groupName,
				Parameter: param.Name,
				Alias:     alias,
				Layer:     m.lb.layer,
				Message: fmt.Sprintf(
					"parameter %q reads %q as a %s parameter, but the data binding %q is a live table; bind a read-only data pool or read the table with {{data.%s.<column>}}",
					param.Name, param.DataSource, displayType, alias, alias,
				),
			})
			continue
		}
		col := strings.TrimSpace(param.Column)
		if col == "" {
			continue
		}
		if !m.known || !containsColumnExact(m.cols, col) {
			confirmExactForReadOnly(lower, m)
		}
		if m.known && !containsColumnExact(m.cols, col) {
			issues = append(issues, EffectiveInputsIssue{
				Severity:  effectiveInputsSeverityError,
				Code:      effectiveInputsIssueMissCol,
				Group:     groupName,
				Parameter: param.Name,
				Alias:     alias,
				Layer:     m.lb.layer,
				Message:   boundColumnProblem(alias, param.Column, param.Name, m.cols),
			})
		}
	}

	for _, src := range dsl.ScriptForEachSources(effectiveScript) {
		lower := strings.ToLower(strings.TrimSpace(src))
		m := resolveBinding(lower)
		if m == nil || m.projectInvalid {
			continue
		}
		if !isLiveDataBinding(m.lb.binding) {
			continue
		}
		alias := strings.TrimSpace(m.lb.binding.Alias)
		issues = append(issues, EffectiveInputsIssue{
			Severity: effectiveInputsSeverityError,
			Code:     effectiveInputsIssueLiveForEach,
			Group:    groupName,
			Alias:    alias,
			Layer:    m.lb.layer,
			Field:    "for_each",
			Message: fmt.Sprintf(
				"for_each loop reads %q as a static data source, but the data binding %q is a live table; bind a read-only data pool or read the table with live_table steps or {{data.%s.<column>}}",
				src, alias, alias,
			),
		})
	}

	for _, ref := range refs {
		if !ref.ReadsEachIteration {
			continue
		}
		lower := strings.ToLower(strings.TrimSpace(ref.Alias))
		m := resolveBinding(lower)
		if m == nil || m.projectInvalid {
			continue
		}
		alias := strings.TrimSpace(m.lb.binding.Alias)
		if !m.known {
			confirmExactForReadOnly(lower, m)
		}
		if !m.known {
			continue
		}
		// The engine reads a column exactly, so every spelling the script
		// uses must be one the binding has.
		for _, column := range ref.ColumnSpellings {
			if containsColumnExact(m.cols, column) {
				continue
			}
			confirmExactForReadOnly(lower, m)
			if containsColumnExact(m.cols, column) {
				continue
			}
			if replacedSource, isReplaced := replacedLower[lower]; isReplaced {
				message := fmt.Sprintf(
					"data binding %q replaces script data source %q but has no column %q, which the script reads as {{data.%s.%s}} (columns: %s)",
					alias, replacedSource, column, ref.Alias, column, strings.Join(m.cols, ", "),
				)
				if have := columnSpelledOtherwise(m.cols, column); have != "" {
					message = fmt.Sprintf(
						"data binding %q replaces script data source %q; the script reads {{data.%s.%s}}, but the data pool spells it %q",
						alias, replacedSource, ref.Alias, column, have,
					)
				}
				issues = append(issues, EffectiveInputsIssue{
					Severity: effectiveInputsSeverityError,
					Code:     effectiveInputsIssueMissCol,
					Group:    groupName,
					Alias:    alias,
					Layer:    m.lb.layer,
					Message:  message,
				})
				continue
			}
			message := fmt.Sprintf(
				"%s has no column %q, which the script reads as {{data.%s.%s}}.",
				alias, column, ref.Alias, column,
			)
			if have := columnSpelledOtherwise(m.cols, column); have != "" {
				message = fmt.Sprintf(
					"the script reads {{data.%s.%s}}, but the data pool bound as %s spells it %q.",
					ref.Alias, column, alias, have,
				)
			}
			issues = append(issues, EffectiveInputsIssue{
				Severity: effectiveInputsSeverityWarning,
				Code:     effectiveInputsIssueMissCol,
				Group:    groupName,
				Alias:    alias,
				Layer:    m.lb.layer,
				Message:  message,
			})
		}
	}

	// A read-only data pool binding serves a column only if some active row
	// has a value for it; test creation refuses one none fills, as for a link.
	if links.checkBindingValues && poolStore != nil {
		judged := make(map[string]bool, len(bindings))
		for _, lb := range bindings {
			lower := strings.ToLower(strings.TrimSpace(lb.binding.Alias))
			if lower == "" || judged[lower] {
				continue
			}
			judged[lower] = true
			m := resolveBinding(lower)
			if m == nil || m.projectInvalid || m.sourceKind != "data_pool" || strings.TrimSpace(m.lb.binding.PoolID) == "" {
				continue
			}
			ref, reads := refByLower[lower]
			if !reads || len(ref.ColumnSpellings) == 0 {
				continue
			}
			pool, err := shapes.shape(strings.TrimSpace(m.lb.binding.PoolID), projectID, ref.ColumnSpellings)
			if err != nil {
				// A missing, archived, empty or unreadable data pool is
				// reported above when the caller asks for those checks.
				continue
			}
			values := boundDataPoolValues{poolName: pool.pool.Name, columns: pool.columns, emptyColumns: pool.emptyColumns}
			columns := append([]string(nil), ref.ColumnSpellings...)
			sort.Strings(columns)
			alias := strings.TrimSpace(m.lb.binding.Alias)
			for _, column := range columns {
				if _, empty := values.emptyColumnServing(column); !empty {
					continue
				}
				issues = append(issues, EffectiveInputsIssue{
					Severity: effectiveInputsSeverityError,
					Code:     effectiveInputsIssueBindingEmptyCol,
					Group:    groupName,
					Alias:    alias,
					Layer:    m.lb.layer,
					Message:  boundDataPoolEmptyColumnProblem(alias, pool.pool.Name, column),
				})
			}
		}
	}

	// Build EffectiveDataNeed list across non-file script sources and script-referenced aliases.
	scriptSourceByLower := make(map[string]dsl.DataSource, len(script.DataSources))
	for _, ds := range script.DataSources {
		if strings.EqualFold(strings.TrimSpace(ds.Type), "file") {
			continue
		}
		if name := strings.TrimSpace(ds.Name); name != "" {
			lower := strings.ToLower(name)
			if _, exists := scriptSourceByLower[lower]; !exists {
				scriptSourceByLower[lower] = ds
			}
		}
	}

	seenNeed := map[string]bool{}
	needs := make([]EffectiveDataNeed, 0, len(script.DataSources)+len(refs))
	appendNeed := func(lower string) {
		if lower == "" || seenNeed[lower] {
			return
		}
		seenNeed[lower] = true
		ref, hasRef := refByLower[lower]
		ds, hasDS := scriptSourceByLower[lower]
		if !hasDS && !hasRef {
			return
		}
		m := resolveBinding(lower)

		need := EffectiveDataNeed{
			Columns:            append([]string(nil), ref.Columns...),
			ReadsEachIteration: ref.ReadsEachIteration,
			UsesTableSteps:     ref.UsesTableSteps,
		}
		if m != nil && !fileReplacedLower[lower] {
			b := m.lb.binding
			need.Alias = strings.TrimSpace(b.Alias)
			need.Source = m.sourceKind
			need.Strategy = b.SelectionStrategy
			replacedType := ""
			if replacedSourcesOverride != nil {
				replacedType, need.ReplacesScriptSource = replacedSourcesOverride[lower]
			} else {
				need.ReplacesScriptSource = hasDS
			}
			if need.ReplacesScriptSource {
				// A created test recorded the replaced dataset's type when its
				// binding replaced it: without a base script, a dataset of that
				// name is the binding's compiled rows, not the script's. Else the
				// script's own dataset says.
				if strings.TrimSpace(replacedType) == "" && hasDS {
					replacedType = ds.Type
				}
				need.ReplacedSourceType = strings.ToLower(strings.TrimSpace(replacedType))
			}
			need.Layer = m.lb.layer
			if m.lb.layer == parameterPatchLayerScript {
				// The script's own declaration supplies the name; it replaces
				// nothing.
				need.ReplacesScriptSource = false
				need.ReplacedSourceType = ""
			}
			if b.AccessMode == "live" {
				need.LiveTable = effectiveLiveTableSummary(b)
			}
			need.PoolID = b.PoolID
			need.PoolName = m.poolName
			need.ProjectTableID = b.ProjectTableID
			if !m.known && !m.projectInvalid && m.lb.binding.AccessMode != "live" && m.lb.binding.Scope != "project" {
				confirmExactForReadOnly(lower, m)
			}
			if !m.projectInvalid {
				need.AvailableColumns = append([]string(nil), m.cols...)
			}
		} else if hasDS && ds.IsLiveTableLink() {
			// A declaration with no binding: its data pool or project live
			// table is not chosen (reported with the derivation's issues).
			need.Alias = ds.Name
			need.Source = "live_table"
			need.Layer = parameterPatchLayerScript
			declaration := storage.ScenarioDataPoolBinding{Scope: "", AccessMode: "live"}
			if ds.ReferencesProjectLiveTable() {
				need.Source = "project_table"
				declaration.Scope = dsl.LiveTableScopeProject
			}
			need.LiveTable = effectiveLiveTableSummary(declaration)
			need.PoolName = strings.TrimSpace(ds.PoolName)
			need.AvailableColumns = append([]string(nil), ds.Columns...)
		} else if hasDS && ds.IsDataPoolLink() {
			need.Alias = ds.Name
			need.Source = "data_pool"
			need.Layer = "script"
			need.Strategy = ds.Strategy
			need.PoolID = strings.TrimSpace(ds.PoolID)
			need.PoolName = strings.TrimSpace(ds.PoolName)
			if !links.skip {
				available, linkIssues := evaluateDataPoolLinkNeed(shapes, projectID, groupName, ds, ref.ColumnSpellings, &need, links.frozenFor(ds.Name))
				need.AvailableColumns = available
				issues = append(issues, linkIssues...)
			}
		} else if hasDS {
			need.Alias = ds.Name
			need.Source = "script"
			need.Strategy = ds.Strategy
			need.ReplacesScriptSource = false
			need.AvailableColumns = scriptDataSourceColumns(ds)
		} else {
			need.Alias = ref.Alias
			need.Source = "missing"
		}
		needs = append(needs, need)
	}

	for _, ds := range script.DataSources {
		if strings.EqualFold(strings.TrimSpace(ds.Type), "file") {
			continue
		}
		appendNeed(strings.ToLower(strings.TrimSpace(ds.Name)))
	}
	for _, ref := range refs {
		appendNeed(strings.ToLower(strings.TrimSpace(ref.Alias)))
	}
	sort.SliceStable(needs, func(i, j int) bool {
		li := strings.ToLower(needs[i].Alias)
		lj := strings.ToLower(needs[j].Alias)
		if li != lj {
			return li < lj
		}
		return needs[i].Alias < needs[j].Alias
	})

	return needs, issues
}

func resolveProjectTableMeta(poolStore dataPoolPersistence, projectID string, binding storage.ScenarioDataPoolBinding) (cols []string, known bool, tableName string) {
	seen := map[string]bool{}
	if binding.LiveOptions != nil {
		cols = appendUniqueColumns(cols, seen, binding.LiveOptions.Columns...)
	}
	tableStore, hasTableStore := poolStore.(storage.ProjectLiveTableStore)
	if hasTableStore && strings.TrimSpace(binding.ProjectTableID) != "" {
		ctx, cancel := context.WithTimeout(context.Background(), projectLiveTableServiceTimeout)
		table, err := tableStore.GetProjectLiveTable(ctx, normalizeProjectID(projectID), strings.TrimSpace(binding.ProjectTableID))
		cancel()
		if err == nil && table != nil {
			tableName = table.Name
			cols = appendUniqueColumns(cols, seen, table.Config.Columns...)
		}
	}
	return cols, len(cols) > 0, tableName
}

func resolveDataPoolBindingColumnsFromPool(pool *storage.SharedDataPool, binding storage.ScenarioDataPoolBinding) ([]string, bool) {
	seen := map[string]bool{}
	var cols []string
	if binding.AccessMode == "live" {
		if binding.LiveOptions != nil {
			cols = appendUniqueColumns(cols, seen, binding.LiveOptions.Columns...)
		}
		if liveTableBindingUsesFrozenSeed(binding) || liveTableBindingHasNoPool(binding) {
			return cols, len(cols) > 0
		}
	}
	if pool == nil {
		return cols, len(cols) > 0
	}
	cols = appendUniqueColumns(cols, seen, pool.Columns...)
	if len(pool.Schema) > 0 {
		keys := make([]string, 0, len(pool.Schema))
		for k := range pool.Schema {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		cols = appendUniqueColumns(cols, seen, keys...)
	}
	return cols, len(cols) > 0
}

func scriptDataSourceColumns(ds dsl.DataSource) []string {
	isInlineDelimited := !ds.IsControllerSupplied() &&
		!strings.EqualFold(strings.TrimSpace(ds.Type), "jsonl") &&
		!strings.EqualFold(strings.TrimSpace(ds.Type), "file") &&
		!strings.EqualFold(strings.TrimSpace(ds.Encoding), "base64") &&
		strings.TrimSpace(ds.InlineData) != ""
	if ds.FirstRowHeader && isInlineDelimited {
		reader := csv.NewReader(strings.NewReader(ds.InlineData))
		delimiter := dsl.ResolveDataSourceDelimiter(ds, ds.InlineData)
		reader.Comma = delimiter
		reader.LazyQuotes = true
		reader.TrimLeadingSpace = !unicode.IsSpace(delimiter)
		record, err := reader.Read()
		if err != nil && !errors.Is(err, io.EOF) {
			return nil
		}
		out := make([]string, 0, len(record))
		for i, cell := range record {
			if i == 0 {
				cell = strings.TrimPrefix(cell, "\ufeff")
			}
			if trimmed := strings.TrimSpace(cell); trimmed != "" {
				out = append(out, trimmed)
			}
		}
		return out
	}
	if len(ds.Columns) > 0 {
		out := make([]string, 0, len(ds.Columns))
		for _, col := range ds.Columns {
			if trimmed := strings.TrimSpace(col); trimmed != "" {
				out = append(out, trimmed)
			}
		}
		return out
	}
	return nil
}

func buildEffectiveParameters(
	baselineScript *dsl.Script,
	effectiveScript *dsl.Script,
	sources map[string]map[string]string,
) ([]EffectiveParameter, error) {
	if effectiveScript == nil {
		return []EffectiveParameter{}, nil
	}
	projectedEffective, err := projectTestGroupParameters(effectiveScript)
	if err != nil {
		return nil, fmt.Errorf("project effective parameters: %w", err)
	}
	var projectedBase []dsl.Parameter
	if baselineScript != nil {
		projectedBase, err = projectTestGroupParameters(baselineScript)
		if err != nil {
			return nil, fmt.Errorf("project baseline parameters: %w", err)
		}
	}
	baseByLower := indexParametersByLower(projectedBase)
	out := make([]EffectiveParameter, 0, len(projectedEffective))
	for _, eff := range projectedEffective {
		key := strings.ToLower(strings.TrimSpace(eff.Name))
		var basePtr *dsl.Parameter
		if baseParam, ok := baseByLower[key]; ok {
			copied := cloneSingleParameter(baseParam)
			basePtr = &copied
		}
		effCopy := cloneSingleParameter(eff)
		var fieldMap map[string]string
		if srcFields := lookupParameterSourcesFold(sources, eff.Name); len(srcFields) > 0 {
			fieldMap = make(map[string]string, len(srcFields))
			for k, v := range srcFields {
				if v != "" {
					fieldMap[k] = v
				}
			}
			if len(fieldMap) == 0 {
				fieldMap = nil
			}
		}
		out = append(out, EffectiveParameter{
			Name:             eff.Name,
			Script:           basePtr,
			Effective:        effCopy,
			OverriddenFields: fieldMap,
		})
	}
	return out, nil
}

func lookupParameterSourcesFold(sources map[string]map[string]string, name string) map[string]string {
	if len(sources) == 0 {
		return nil
	}
	if exact, ok := sources[name]; ok {
		return exact
	}
	trimmed := strings.TrimSpace(name)
	var matchedKey string
	var matchedVal map[string]string
	found := false
	for k, v := range sources {
		if strings.EqualFold(strings.TrimSpace(k), trimmed) && (!found || k < matchedKey) {
			matchedKey = k
			matchedVal = v
			found = true
		}
	}
	return matchedVal
}

func (tr *TestRunner) evaluateManagedTestGroupsInputs(
	projectID string,
	groups []TestGroup,
	dataPools []storage.ScenarioDataPoolBinding,
	scenarioBindings []storage.ScenarioDataPoolBinding,
	poolStore dataPoolPersistence,
	editable bool,
) ([]EffectiveInputsGroup, []EffectiveInputsIssue, error) {
	declaredLiveIn := map[string][]string{}
	for _, group := range groups {
		for _, use := range group.DeclaredLiveTables {
			if use.Overridden {
				continue
			}
			key := strings.ToLower(strings.TrimSpace(use.Alias))
			declaredLiveIn[key] = append(declaredLiveIn[key], group.Name)
		}
	}
	layeredBindings := layeredBindingsForTest(dataPools, scenarioBindings, declaredLiveIn)
	shapes := newDataPoolShapeCache(poolStore)
	outGroups := make([]EffectiveInputsGroup, 0, len(groups))
	var issues []EffectiveInputsIssue
	for index, group := range groups {
		effectiveScript := group.script
		var libraryScript *dsl.Script
		if tr != nil && strings.TrimSpace(group.ScriptID) != "" {
			if stored, ok := tr.GetScript(group.ScriptID); ok && stored != nil && stored.Script != nil {
				if projectID == "" || normalizeProjectID(stored.ProjectID) == normalizeProjectID(projectID) {
					libraryScript = stored.Script
				}
			}
		}
		if effectiveScript == nil {
			effectiveScript = libraryScript
		}
		if effectiveScript == nil {
			issues = append(issues, EffectiveInputsIssue{
				Severity: effectiveInputsSeverityError,
				Code:     effectiveInputsIssueScript,
				Group:    group.Name,
				Message:  fmt.Sprintf("script %q is unavailable", group.ScriptID),
			})
			outGroups = append(outGroups, EffectiveInputsGroup{
				Name:       group.Name,
				GroupIndex: index,
				ScriptID:   group.ScriptID,
				ScriptName: group.ScriptName,
				Data:       []EffectiveDataNeed{},
				Parameters: []EffectiveParameter{},
			})
			continue
		}

		// Reconstruct pre-replacement data sources from baseScript so ReplacedScriptSources
		// stays visible in the effective view.
		dataScript := cloneScriptWithParameters(effectiveScript, effectiveScript.Parameters)
		if group.baseScript != nil {
			dataScript.DataSources = cloneDataSources(group.baseScript.DataSources)
		} else {
			// Without a base script the compiled sources stand in; show the
			// datasets the test copied from data pools as the links they are.
			dataScript.DataSources = linkedDataSourcesFromUses(dataScript.DataSources, group.LinkedDataPools)
		}
		replacedSet := make(map[string]string, len(group.ReplacedScriptSources))
		for _, srcName := range group.ReplacedScriptSources {
			if key := strings.ToLower(strings.TrimSpace(srcName)); key != "" {
				replacedSet[key] = group.ReplacedScriptSourceTypes[key]
			}
		}
		dataNeeds, dataIssues := evaluateBindingDataNeeds(
			poolStore,
			projectID,
			group.Name,
			dataScript,
			effectiveScript.Parameters,
			layeredBindings,
			group.sharedDataSources,
			replacedSet,
			editable,
			!editable,
			// A created test reads the rows it copied, not the data pool now.
			dataPoolLinkMode{frozen: group.LinkedDataPools, shapes: shapes},
		)
		issues = append(issues, dataIssues...)

		projectedParams, projErr := buildEffectiveParameters(nil, effectiveScript, group.ParameterOverrideSources)
		if projErr != nil {
			return nil, nil, projErr
		}
		rev := ""
		if editable {
			rev, _ = testGroupEditableSettingsRevision(group.RuntimeSettings, effectiveScript)
		}
		outGroups = append(outGroups, EffectiveInputsGroup{
			Name:          group.Name,
			GroupIndex:    index,
			ScriptID:      group.ScriptID,
			ScriptName:    effectiveScript.Name,
			ScriptVersion: effectiveScript.Version,
			Revision:      rev,
			Data:          dataNeeds,
			Parameters:    projectedParams,
		})
	}
	annotateDeclaredLiveTables(outGroups, declaredLiveIn)
	return outGroups, issues, nil
}

// A binding a group's script declared, and no plan entry or run binding
// overrode, is labelled script; one equal to the scenario's binding of the same
// name is labelled scenario; any other is the run's.
func layeredBindingsForTest(dataPools, scenarioBindings []storage.ScenarioDataPoolBinding, declaredLiveIn map[string][]string) []layeredDataBinding {
	if len(dataPools) == 0 {
		return nil
	}
	scenarioByAlias := make(map[string]storage.ScenarioDataPoolBinding, len(scenarioBindings))
	for _, sb := range scenarioBindings {
		if key := strings.ToLower(strings.TrimSpace(sb.Alias)); key != "" {
			scenarioByAlias[key] = sb
		}
	}
	out := make([]layeredDataBinding, 0, len(dataPools))
	for _, b := range dataPools {
		layer := parameterPatchLayerRun
		if len(declaredLiveIn[strings.ToLower(strings.TrimSpace(b.Alias))]) > 0 && b.AccessMode == "live" {
			layer = parameterPatchLayerScript
		} else if sb, ok := scenarioByAlias[strings.ToLower(strings.TrimSpace(b.Alias))]; ok &&
			sb.PoolID == b.PoolID &&
			sb.Scope == b.Scope &&
			sb.ProjectTableID == b.ProjectTableID &&
			sb.AccessMode == b.AccessMode &&
			sb.SelectionStrategy == b.SelectionStrategy {
			layer = parameterPatchLayerScenario
		}
		out = append(out, layeredDataBinding{layer: layer, binding: b})
	}
	return out
}

func cloneTestGroupInputSnapshotsLocked(groups []TestGroup) []TestGroup {
	if len(groups) == 0 {
		return nil
	}
	cloned := make([]TestGroup, len(groups))
	for i, g := range groups {
		copyGroup := g
		copyGroup.RuntimeSettings = cloneRuntimeSettings(g.RuntimeSettings)
		copyGroup.ParameterOverrides = dsl.CloneParameterPatches(g.ParameterOverrides)
		copyGroup.ParameterOverrideSources = cloneParameterOverrideSources(g.ParameterOverrideSources)
		copyGroup.ReplacedScriptSources = append([]string(nil), g.ReplacedScriptSources...)
		copyGroup.ReplacedScriptSourceTypes = maps.Clone(g.ReplacedScriptSourceTypes)
		copyGroup.LinkedDataPools = cloneLinkedDataPoolUses(g.LinkedDataPools)
		copyGroup.DeclaredLiveTables = append([]DeclaredLiveTableUse(nil), g.DeclaredLiveTables...)
		copyGroup.sharedDataSources = cloneDataSources(g.sharedDataSources)
		if g.script != nil {
			s := *g.script
			s.Parameters = cloneScriptParameters(g.script.Parameters)
			s.DataSources = cloneDataSources(g.script.DataSources)
			copyGroup.script = &s
		}
		if g.baseScript != nil {
			b := *g.baseScript
			b.Parameters = cloneScriptParameters(g.baseScript.Parameters)
			b.DataSources = cloneDataSources(g.baseScript.DataSources)
			copyGroup.baseScript = &b
		}
		cloned[i] = copyGroup
	}
	return cloned
}

func (tr *TestRunner) boundRunInputsSnapshotFromTest(test *ManagedTest) *RunInputsSnapshot {
	if test == nil {
		return nil
	}
	return tr.boundRunInputsSnapshotFromParts(
		test.ProjectID,
		test.ScenarioID,
		test.Groups,
		test.DataPools,
		test.scenarioDataPools,
	)
}

func (tr *TestRunner) boundRunInputsSnapshotFromParts(
	projectID string,
	scenarioID string,
	groups []TestGroup,
	dataPools []storage.ScenarioDataPoolBinding,
	scenarioDataPools []storage.ScenarioDataPoolBinding,
) *RunInputsSnapshot {
	if len(groups) == 0 || anyGroupScriptMissing(groups) {
		return nil
	}
	normalizedProjectID := normalizeProjectID(projectID)
	var poolStore dataPoolPersistence
	scenarioBindings := cloneScenarioDataPoolBindings(scenarioDataPools)
	if tr != nil {
		poolStore = tr.dataPoolStore
		if len(scenarioBindings) == 0 {
			if id := strings.TrimSpace(scenarioID); id != "" {
				if sc, ok := tr.GetScenario(id); ok && sc != nil && normalizeProjectID(sc.ProjectID) == normalizedProjectID {
					scenarioBindings = sc.DataPools
				}
			}
		}
	}
	evalGroups, _, err := tr.evaluateManagedTestGroupsInputs(
		normalizedProjectID,
		groups,
		dataPools,
		scenarioBindings,
		poolStore,
		false,
	)
	if err != nil {
		return nil
	}
	return boundRunInputsSnapshot(&RunInputsSnapshot{
		CapturedAt: time.Now().UTC(),
		Groups:     evalGroups,
	})
}

func anyGroupScriptMissing(groups []TestGroup) bool {
	if len(groups) == 0 {
		return false
	}
	for _, g := range groups {
		if g.script == nil {
			return true
		}
	}
	return false
}

func runInputsSnapshotFromSnapshot(test *ManagedTest) *RunInputsSnapshot {
	if test == nil || len(test.Groups) == 0 || anyGroupScriptMissing(test.Groups) {
		return nil
	}
	var runner *TestRunner
	groups, _, err := runner.evaluateManagedTestGroupsInputs(
		normalizeProjectID(test.ProjectID),
		test.Groups,
		test.DataPools,
		test.scenarioDataPools,
		nil,
		false,
	)
	if err != nil {
		return nil
	}
	return boundRunInputsSnapshot(&RunInputsSnapshot{
		CapturedAt: time.Now().UTC(),
		Groups:     groups,
	})
}

func runInputsSnapshotFromTestRecord(record *storage.TestRecord, groups []TestGroup) *RunInputsSnapshot {
	if record == nil || len(groups) == 0 || anyGroupScriptMissing(groups) {
		return nil
	}
	var runner *TestRunner
	evalGroups, _, err := runner.evaluateManagedTestGroupsInputs(
		normalizeProjectID(record.ProjectID),
		groups,
		cloneScenarioDataPoolBindings(record.DataPools),
		nil,
		nil,
		false,
	)
	if err != nil {
		return nil
	}
	capturedAt := record.StartTime.UTC()
	if record.StartedAt != nil && !record.StartedAt.IsZero() {
		capturedAt = record.StartedAt.UTC()
	}
	return boundRunInputsSnapshot(&RunInputsSnapshot{
		CapturedAt: capturedAt,
		Groups:     evalGroups,
	})
}

func boundRunInputsSnapshot(snapshot *RunInputsSnapshot) *RunInputsSnapshot {
	if snapshot == nil {
		return nil
	}
	cloned := cloneRunInputsSnapshot(snapshot)
	truncated := cloned.Truncated

	for i := range cloned.Groups {
		group := &cloned.Groups[i]
		if len(group.Data) > maxManifestInputsDataNeeds {
			group.Data = group.Data[:maxManifestInputsDataNeeds]
			truncated = true
		}
		if len(group.Parameters) > maxManifestInputsParameters {
			group.Parameters = group.Parameters[:maxManifestInputsParameters]
			truncated = true
		}
		for j := range group.Parameters {
			param := &group.Parameters[j]
			param.Script = nil
			if boundParameterValuesInline(&param.Effective) {
				truncated = true
			}
		}
	}
	cloned.Truncated = truncated
	return cloned
}

func boundParameterValuesInline(param *dsl.Parameter) bool {
	if param == nil || len(param.Values) == 0 {
		return false
	}
	clipped := false
	if len(param.Values) > maxManifestParameterValues {
		param.Values = param.Values[:maxManifestParameterValues]
		clipped = true
	}
	for i, val := range param.Values {
		if len(val) <= maxManifestInlinePreviewLen {
			continue
		}
		param.Values[i] = truncateUTF8Preview(val, maxManifestInlinePreviewLen)
		clipped = true
	}
	return clipped
}

func truncateUTF8Preview(value string, maxBytes int) string {
	const suffix = "…"
	if len(value) <= maxBytes {
		return value
	}
	limit := maxBytes - len(suffix)
	if limit <= 0 {
		return suffix
	}
	prefix := value[:limit]
	for len(prefix) > 0 && !utf8.ValidString(prefix) {
		prefix = prefix[:len(prefix)-1]
	}
	return strings.ToValidUTF8(prefix, "") + suffix
}

func cloneRunInputsSnapshot(snapshot *RunInputsSnapshot) *RunInputsSnapshot {
	if snapshot == nil {
		return nil
	}
	out := &RunInputsSnapshot{
		CapturedAt: snapshot.CapturedAt,
		Truncated:  snapshot.Truncated,
		Groups:     make([]EffectiveInputsGroup, len(snapshot.Groups)),
	}
	for i, g := range snapshot.Groups {
		copyGroup := g
		copyGroup.Data = make([]EffectiveDataNeed, len(g.Data))
		for j, d := range g.Data {
			copyNeed := d
			copyNeed.Columns = append([]string(nil), d.Columns...)
			copyNeed.AvailableColumns = append([]string(nil), d.AvailableColumns...)
			copyGroup.Data[j] = copyNeed
		}
		copyGroup.Parameters = make([]EffectiveParameter, len(g.Parameters))
		for j, p := range g.Parameters {
			copyParam := p
			copyParam.Effective = cloneSingleParameter(p.Effective)
			if p.Script != nil {
				base := cloneSingleParameter(*p.Script)
				copyParam.Script = &base
			}
			if len(p.OverriddenFields) > 0 {
				copyParam.OverriddenFields = make(map[string]string, len(p.OverriddenFields))
				for k, v := range p.OverriddenFields {
					copyParam.OverriddenFields[k] = v
				}
			}
			copyGroup.Parameters[j] = copyParam
		}
		out.Groups[i] = copyGroup
	}
	return out
}

func maskRunInputsSnapshot(snapshot *RunInputsSnapshot) *RunInputsSnapshot {
	if snapshot == nil {
		return nil
	}
	masked := cloneRunInputsSnapshot(snapshot)
	for i := range masked.Groups {
		for j := range masked.Groups[i].Parameters {
			param := &masked.Groups[i].Parameters[j]
			if param.Script != nil {
				maskEffectiveParameterValues(param.Script)
			}
			maskEffectiveParameterValues(&param.Effective)
		}
	}
	return boundRunInputsSnapshot(masked)
}

// maskEffectiveParameterValues masks a snapshot's parameter values by the
// rule the editable projection (projectTestGroupParameters) applies before
// the run: a script credential name, or a value shaped like a credential.
// It is a second, fail-closed pass over values that projection already
// produced, so a value it already projected (such as "Bearer ********") is
// left as it is, and a name the runtime env-name rule alone calls
// sensitive (database_url, LICENSE_KEY) does not hide a script value.
func maskEffectiveParameterValues(param *dsl.Parameter) {
	if param == nil || len(param.Values) == 0 {
		return
	}
	sensitiveName := isSensitiveScriptKey(param.Name) || isSensitiveScriptKey(param.Column)
	for i, val := range param.Values {
		if val == "" || val == scrub.Redacted || isPortableTemplateBinding(val) || strings.Contains(val, maskedScriptSecret) {
			continue
		}
		if sensitiveName || sensitiveEnvValue(val) {
			param.Values[i] = projectSensitiveScriptValue(val)
		}
	}
}

func fingerprintEffectiveInputs(groups []EffectiveInputsGroup, issues []EffectiveInputsIssue) string {
	payload, err := json.Marshal(struct {
		Groups []EffectiveInputsGroup `json:"groups"`
		Issues []EffectiveInputsIssue `json:"issues,omitempty"`
	}{
		Groups: groups,
		Issues: issues,
	})
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(payload)
	return fmt.Sprintf("sha256:%x", sum[:])
}

func cloneScriptWithParameters(script *dsl.Script, params []dsl.Parameter) *dsl.Script {
	if script == nil {
		return nil
	}
	cloned := *script
	cloned.Parameters = cloneScriptParameters(params)
	return &cloned
}

func cloneSingleParameter(param dsl.Parameter) dsl.Parameter {
	return cloneScriptParameters([]dsl.Parameter{param})[0]
}

func indexParametersByLower(params []dsl.Parameter) map[string]dsl.Parameter {
	byLower := make(map[string]dsl.Parameter, len(params))
	for _, p := range params {
		if key := strings.ToLower(strings.TrimSpace(p.Name)); key != "" {
			if _, exists := byLower[key]; !exists {
				byLower[key] = p
			}
		}
	}
	return byLower
}

func matchParameterNameFromValidationError(msg string, params []dsl.Parameter) string {
	for _, p := range params {
		if p.Name != "" && strings.Contains(msg, fmt.Sprintf("%q", p.Name)) {
			return p.Name
		}
	}
	return ""
}
