package api

import (
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/storage"
)

type LoadModelValidationReport struct {
	Status                   string                     `json:"status"`
	StatusCounts             map[string]int             `json:"status_counts"`
	Items                    []LoadModelValidationItem  `json:"items"`
	TotalVUsers              int                        `json:"total_vusers"`
	PeakTargetTPS            float64                    `json:"peak_target_tps,omitempty"`
	CapacityAdvisory         *CapacityAdvisory          `json:"capacity_advisory,omitempty"`
	AssignmentRecommendation *AssignmentRecommendation  `json:"assignment_recommendation,omitempty"`
	RuntimeSettingsReview    *RuntimeSettingsReview     `json:"runtime_settings_review,omitempty"`
	ValidationContext        *ScenarioValidationContext `json:"validation_context,omitempty"`
}

type LoadModelValidationItem struct {
	Dimension     string  `json:"dimension"`
	Group         string  `json:"group,omitempty"`
	Status        string  `json:"status"`
	Summary       string  `json:"summary"`
	RequiredRows  int     `json:"required_rows,omitempty"`
	AvailableRows int     `json:"available_rows,omitempty"`
	TargetVUsers  int     `json:"target_vusers,omitempty"`
	TargetTPS     float64 `json:"target_tps,omitempty"`
}

func (tr *TestRunner) ValidateScenarioLoadModel(req CreateScenarioRequest) (*LoadModelValidationReport, error) {
	// Apply the same canonical binding defaults and duplicate/enum checks as a
	// scenario save before any pool lookup. This also gives the ownership gate a
	// normalized pool ID/alias set and prevents validation from becoming a row
	// read primitive for another project.
	bindings, err := normalizeScenarioDataPoolBindings("draft-load-model-validation", req.DataPools)
	if err != nil {
		return nil, err
	}
	req.DataPools = bindings

	testReq := createTestRequestFromScenarioDraft(req)
	testReq.skipTelemetryPolicyCheck = true
	preview, snapshot, buildRevision, err := tr.buildManagedTestFromSnapshot(testReq, "draft-load-model-validation", "DRAFT")
	if err != nil {
		return nil, err
	}

	recommendation := snapshot.buildAssignmentRecommendation(preview)
	report := &LoadModelValidationReport{
		Items:                    make([]LoadModelValidationItem, 0, 8),
		TotalVUsers:              preview.TotalVUsers,
		CapacityAdvisory:         cloneCapacityAdvisory(preview.CapacityAdvisory),
		AssignmentRecommendation: recommendation,
		RuntimeSettingsReview:    cloneRuntimeSettingsReview(preview.RuntimeSettingsReview),
	}

	report.Items = append(report.Items, validateModeledDemand(preview.Groups)...)
	report.Items = append(report.Items, validateRuntimeSettingsReview(preview.RuntimeSettingsReview)...)
	report.Items = append(report.Items, validateClosedWorkloadIgnoredSettings(preview.Groups)...)
	report.Items = append(report.Items, validateRendezvousDemand(preview.Groups)...)
	report.Items = append(report.Items, validateCapacityAdvisory(preview.CapacityAdvisory)...)
	report.Items = append(report.Items, validateBrowserCanaryDemand(preview.CapacityAdvisory)...)
	report.Items = append(report.Items, validateAssignmentPlacement(preview, recommendation)...)
	snapshot.mu.RLock()
	report.Items = append(report.Items, snapshot.validateGroupPlacementLocked(preview)...)
	poolStore := snapshot.dataPoolStore
	checkGeneratorBudget := snapshot.dispatchesToGeneratorsLocked()
	snapshot.mu.RUnlock()
	if !tr.managedTestBuildFenceCurrent(buildRevision) {
		return nil, fmt.Errorf("controller content changed while load-model validation was being compiled; retry")
	}

	// Pool ownership and row reads are durable I/O and may wait on a remote SQL
	// transaction. The compiled preview above is request-local, so release the
	// global runner lock before touching the store while preserving the security
	// rule that ownership is checked before any row is read.
	if err := validateDataPoolProjects(poolStore, preview.ProjectID, bindings); err != nil {
		return nil, err
	}
	var draftOverrides []map[string]dsl.ParameterPatch
	if len(req.Groups) == len(preview.Groups) {
		draftOverrides = make([]map[string]dsl.ParameterPatch, len(req.Groups))
		for i := range req.Groups {
			draftOverrides[i] = req.Groups[i].ParameterOverrides
		}
	}
	dataSourceItems, peakTPS := validateLoadModelDataSourcesForPlacement(poolStore, preview.ProjectID, req.DataPools, preview.Groups, draftOverrides, checkGeneratorBudget, preview.Assignment)
	report.PeakTargetTPS = peakTPS
	report.Items = append(report.Items, dataSourceItems...)
	if !tr.managedTestBuildFenceCurrent(buildRevision) {
		return nil, fmt.Errorf("controller content changed while load-model validation was being evaluated; retry")
	}

	finalizeLoadModelValidationReport(report)
	return report, nil
}

func createTestRequestFromScenarioDraft(req CreateScenarioRequest) CreateTestRequest {
	groups := append([]CreateGroupEntry(nil), req.Groups...)
	for i := range groups {
		groups[i].deferParameterOverrides = true
		groups[i].deferDataPoolLinks = true
	}
	shapeID := ""
	if req.WorkloadShapeID != nil {
		shapeID = strings.TrimSpace(*req.WorkloadShapeID)
	}
	return CreateTestRequest{
		workloadShapeID:  shapeID,
		Name:             req.Name,
		Duration:         req.Duration,
		StartDelay:       req.StartDelay,
		ScenarioMode:     req.ScenarioMode,
		ScriptShakeout:   req.ScriptShakeout,
		ResourceBaseline: req.ResourceBaseline,
		Assignment:       cloneGeneratorAssignmentSettings(req.Assignment),
		GoalConfig:       cloneGoalConfig(req.GoalConfig),
		TrafficProfile:   cloneTrafficProfile(req.TrafficProfile),
		RuntimeSettings:  cloneRuntimeSettings(req.RuntimeSettings),
		Groups:           groups,
	}
}

func validateModeledDemand(groups []TestGroup) []LoadModelValidationItem {
	items := make([]LoadModelValidationItem, 0, len(groups))
	for _, group := range groups {
		maxStageVUsers := 0
		maxStageTPS := 0.0
		for _, stage := range group.Stages {
			if stage.TargetVUsers > maxStageVUsers {
				maxStageVUsers = stage.TargetVUsers
			}
			if stage.TargetTPS != nil && *stage.TargetTPS > maxStageTPS {
				maxStageTPS = *stage.TargetTPS
			}
		}
		if len(group.Stages) == 0 {
			items = append(items, LoadModelValidationItem{
				Dimension:    "modeled_demand",
				Group:        group.Name,
				Status:       "ready",
				Summary:      fmt.Sprintf("Closed workload uses %d VUser%s.", group.VUsers, pluralSuffix(group.VUsers)),
				TargetVUsers: group.VUsers,
			})
			continue
		}
		summary := fmt.Sprintf("Staged workload preserves %d segment%s with peak %d VUser%s.", len(group.Stages), pluralSuffix(len(group.Stages)), maxStageVUsers, pluralSuffix(maxStageVUsers))
		if maxStageTPS > 0 {
			summary = fmt.Sprintf("%s Peak target throughput is %.2f TPS.", summary, maxStageTPS)
		}
		items = append(items, LoadModelValidationItem{
			Dimension:    "modeled_demand",
			Group:        group.Name,
			Status:       "ready",
			Summary:      summary,
			TargetVUsers: maxStageVUsers,
			TargetTPS:    roundCapacityValue(maxStageTPS),
		})
	}
	return items
}

func validateRuntimeSettingsReview(review *RuntimeSettingsReview) []LoadModelValidationItem {
	if review == nil {
		return []LoadModelValidationItem{{
			Dimension: "runtime_settings",
			Status:    "ready",
			Summary:   "No non-default runtime settings require review.",
		}}
	}
	status := "ready"
	switch review.Status {
	case "blocked":
		status = "blocked"
	case "needs_review":
		status = "needs_review"
	}
	summary := review.Summary
	if strings.TrimSpace(summary) == "" {
		summary = "Runtime settings are executable for the selected scripts and overrides."
	}
	return []LoadModelValidationItem{{
		Dimension: "runtime_settings",
		Status:    status,
		Summary:   summary,
	}}
}

// validateClosedWorkloadIgnoredSettings flags open-model-only settings that a
// group's effective (post-override) script carries on a closed workload, so an
// API- or YAML-authored override learns they are ignored. Review, not block.
func validateClosedWorkloadIgnoredSettings(groups []TestGroup) []LoadModelValidationItem {
	items := make([]LoadModelValidationItem, 0)
	for _, group := range groups {
		if group.script == nil {
			continue
		}
		ignored := dsl.ClosedWorkloadIgnoredSettings(group.script.Config)
		if len(ignored) == 0 {
			continue
		}
		items = append(items, LoadModelValidationItem{
			Dimension: "workload_settings",
			Group:     group.Name,
			Status:    "needs_review",
			Summary:   fmt.Sprintf("Closed workload ignores open-workload settings: %s. Switch the workload model to open or clear them.", strings.Join(ignored, ", ")),
		})
	}
	return items
}

func validateRendezvousDemand(groups []TestGroup) []LoadModelValidationItem {
	items := make([]LoadModelValidationItem, 0)
	for _, group := range groups {
		if group.script == nil {
			continue
		}
		count := 0
		for _, action := range group.script.Actions {
			if strings.EqualFold(strings.TrimSpace(action.Type), "rendezvous") {
				count++
			}
		}
		if count == 0 {
			continue
		}
		items = append(items, LoadModelValidationItem{
			Dimension:    "rendezvous",
			Group:        group.Name,
			Status:       "ready",
			Summary:      fmt.Sprintf("Script contains %d rendezvous point%s for synchronized VUser release.", count, pluralSuffix(count)),
			TargetVUsers: group.VUsers,
		})
	}
	return items
}

func validateCapacityAdvisory(advisory *CapacityAdvisory) []LoadModelValidationItem {
	if advisory == nil {
		return []LoadModelValidationItem{{Dimension: "capacity", Status: "needs_review", Summary: "Capacity advisory could not be computed for this scenario draft."}}
	}
	status := "ready"
	summary := fmt.Sprintf("Recommended %d generator%s with %d available.", advisory.RecommendedGenerators, pluralSuffix(advisory.RecommendedGenerators), advisory.AvailableGenerators)
	if advisory.RequiresOverride {
		status = "blocked"
		summary = fmt.Sprintf("Capacity shortfall of %d generator%s requires override before execution.", advisory.ShortfallGenerators, pluralSuffix(advisory.ShortfallGenerators))
	}
	return []LoadModelValidationItem{{Dimension: "capacity", Status: status, Summary: summary}}
}

func validateBrowserCanaryDemand(advisory *CapacityAdvisory) []LoadModelValidationItem {
	if advisory == nil || advisory.BrowserVUsers == 0 {
		return nil
	}
	status := "ready"
	availableBrowserSlots := advisory.AvailableGenerators * advisory.MaxBrowserVUsersPerGenerator
	summary := fmt.Sprintf("Browser canary demand uses %d VUser%s across a %d VUser/generator density envelope.", advisory.BrowserVUsers, pluralSuffix(advisory.BrowserVUsers), advisory.MaxBrowserVUsersPerGenerator)
	if advisory.MaxBrowserVUsersPerGenerator == 0 {
		status = "needs_review"
		summary = "Browser canary density could not be resolved; verify generator host class before execution."
	} else if advisory.BrowserVUsers > availableBrowserSlots {
		status = "blocked"
		summary = fmt.Sprintf("Browser canary demand needs %d browser slot%s but current placement exposes %d.", advisory.BrowserVUsers, pluralSuffix(advisory.BrowserVUsers), availableBrowserSlots)
	}
	return []LoadModelValidationItem{{Dimension: "browser_canary", Status: status, Summary: summary, TargetVUsers: advisory.BrowserVUsers}}
}

func validateAssignmentPlacement(test *ManagedTest, recommendation *AssignmentRecommendation) []LoadModelValidationItem {
	if recommendation == nil {
		return nil
	}
	status := "ready"
	summary := recommendation.Summary
	if strings.TrimSpace(summary) == "" {
		summary = "Generator placement can be resolved automatically."
	}
	if len(recommendation.Warnings) > 0 {
		status = "needs_review"
		summary = strings.Join(recommendation.Warnings, " ")
	}
	if test != nil && test.CapacityAdvisory != nil && test.CapacityAdvisory.RequiresOverride {
		status = "blocked"
	}
	return []LoadModelValidationItem{{Dimension: "generator_placement", Status: status, Summary: summary}}
}

// validateGroupPlacementLocked surfaces per-group placement eligibility in the
// scenario-builder load-model report using the SAME evaluation as launch preflight
// (M1), so a group pinned to an incompatible/ineligible host is reported "blocked"
// here instead of silently showing "ready" until launch preflight blocks it.
func (tr *TestRunner) validateGroupPlacementLocked(test *ManagedTest) []LoadModelValidationItem {
	conflicts := tr.evaluateGeneratorPlacementConflictsLocked(test)
	if len(conflicts) == 0 {
		return nil
	}
	items := make([]LoadModelValidationItem, 0, len(conflicts))
	for _, conflict := range conflicts {
		items = append(items, LoadModelValidationItem{
			Dimension: "generator_placement",
			Group:     conflict.Group,
			Status:    "blocked",
			Summary:   conflict.Message,
		})
	}
	return items
}

func validateLoadModelDataSources(poolStore dataPoolPersistence, projectID string, bindings []storage.ScenarioDataPoolBinding, groups []TestGroup, overrides []map[string]dsl.ParameterPatch, checkGeneratorBudget bool) ([]LoadModelValidationItem, float64) {
	return validateLoadModelDataSourcesForPlacement(poolStore, projectID, bindings, groups, overrides, checkGeneratorBudget, nil)
}

// validateLoadModelDataSourcesForPlacement is validateLoadModelDataSources
// with the test-level generator assignment, which says which groups one load
// generator may have to run together.
func validateLoadModelDataSourcesForPlacement(poolStore dataPoolPersistence, projectID string, bindings []storage.ScenarioDataPoolBinding, groups []TestGroup, overrides []map[string]dsl.ParameterPatch, checkGeneratorBudget bool, assignment *GeneratorAssignmentSettings) ([]LoadModelValidationItem, float64) {
	items := make([]LoadModelValidationItem, 0)
	// What one load generator would hold of this test: every group's
	// compiled script, measured only when some group carries data pool rows.
	type sizedGroup struct {
		group       TestGroup
		script      dsl.Script
		carriesRows bool
		// bytes is the script's size when the per-group check measured it,
		// else negative.
		bytes int64
	}
	var sizedGroups []sizedGroup
	// One reader for bindings and links, as a test build uses: each data pool
	// is read once.
	linkResolver := newDataPoolLinkResolver(poolStore, projectID)
	sharedSources, poolItems, poolRowCounts := validateLoadModelDataPoolBindings(linkResolver, bindings)
	items = append(items, poolItems...)
	bindingAliases := dataBindingAliases(bindings)

	peakTPS := 0.0
	for i, group := range groups {
		for _, stage := range group.Stages {
			if stage.TargetTPS != nil {
				peakTPS = math.Max(peakTPS, *stage.TargetTPS)
			}
		}
		if group.script == nil {
			continue
		}
		var groupOverrides map[string]dsl.ParameterPatch
		if i < len(overrides) {
			groupOverrides = overrides[i]
		}
		if len(groupOverrides) > 0 {
			overrideWarnings, overrideErr := validateGroupParameterOverridesForSave(i, group.Name, group.script, groupOverrides, bindingAliases)
			for _, w := range overrideWarnings {
				items = append(items, LoadModelValidationItem{
					Dimension: "parameter_overrides",
					Group:     group.Name,
					Status:    "needs_review",
					Summary:   w.Message,
				})
			}
			if overrideErr != nil {
				items = append(items, LoadModelValidationItem{
					Dimension: "parameter_overrides",
					Group:     group.Name,
					Status:    "blocked",
					Summary:   overrideErr.Error(),
				})
			}
		}
		scriptCopy := *group.script
		scriptCopy.Parameters, _ = dsl.ApplyParameterPatches(scriptCopy.Parameters, groupOverrides)
		if len(sharedSources) > 0 || len(bindings) > 0 {
			kept, _, replErr := replaceBoundScriptDataSources(scriptCopy.DataSources, bindings, sharedSources)
			if replErr != nil {
				items = append(items, LoadModelValidationItem{
					Dimension: "data_source_fit",
					Group:     group.Name,
					Status:    "blocked",
					Summary:   replErr.Error(),
				})
				continue
			}
			scriptCopy.DataSources = append(kept, sharedSources...)
		}
		// Links a binding did not replace are read as a run would read them, so
		// the fit report below counts their real rows.
		// A link it cannot serve is one blocked item; the group's other checks
		// still run, on the script with the link left in place.
		resolved, linked, linkErr := resolveDataPoolLinks(scriptCopy.DataSources, linkResolver, nil)
		if linkErr == nil {
			linkErr = validateLinkedDataPoolColumns(&scriptCopy, linked)
		}
		if linkErr == nil {
			linkErr = checkDataSourceBudget(resolved, linked)
		}
		carriesRows := len(linked) > 0 || len(sharedSources) > 0
		sized := scriptCopy
		sized.DataSources = resolved
		sizedBytes := int64(-1)
		if linkErr == nil && checkGeneratorBudget && carriesRows {
			sizedBytes, linkErr = measureGeneratorScriptBudget(&sized)
		}
		if linkErr == nil && checkGeneratorBudget {
			// A group already blocked is left out: the others' total stands.
			sizedGroups = append(sizedGroups, sizedGroup{group: group, script: sized, carriesRows: carriesRows, bytes: sizedBytes})
		}
		if linkErr != nil {
			items = append(items, LoadModelValidationItem{
				Dimension: "data_source_fit",
				Group:     group.Name,
				Status:    "blocked",
				Summary:   linkErr.Error(),
			})
		} else {
			scriptCopy.DataSources = resolved
		}
		// A bound column no row has a value for blocks a run, as for a link.
		if len(bindings) > 0 {
			if valueErr := validateBoundDataPoolValues(&scriptCopy, bindings, sharedSources, linkResolver); valueErr != nil {
				items = append(items, LoadModelValidationItem{
					Dimension: "data_source_fit",
					Group:     group.Name,
					Status:    "blocked",
					Summary:   valueErr.Error(),
				})
			}
		}
		if len(sharedSources) > 0 {
			items = append(items, dataPoolStrategyItems(
				group.Name,
				dataPoolStrategyVUsers(group),
				scriptCopy.Config.RunLogic.Iterations,
				scriptCopy.Config.RunLogic.GlobalIterations,
				sharedSources,
				poolRowCounts,
			)...)
		}
		maxVUsers := dataPoolStrategyVUsers(group)
		scriptCopy.GoalConfig = cloneDSLGoalConfig(scriptCopy.GoalConfig)
		if scriptCopy.GoalConfig == nil {
			scriptCopy.GoalConfig = &dsl.GoalConfig{}
		}
		if scriptCopy.GoalConfig.MaxVUsers == nil || *scriptCopy.GoalConfig.MaxVUsers < maxVUsers {
			scriptCopy.GoalConfig.MaxVUsers = &maxVUsers
		}
		report := buildDataSourceFitReport(&scriptCopy)
		if report != nil {
			for _, item := range report.Items {
				items = append(items, LoadModelValidationItem{
					Dimension:     "data_source_fit",
					Group:         group.Name,
					Status:        item.Status,
					Summary:       item.Summary,
					RequiredRows:  item.RequiredRows,
					AvailableRows: item.AvailableRows,
				})
			}
		}
		checkIssues, checkErr := checkScenarioBindingReplacement(poolStore, projectID, group.Name, group.script, scriptCopy.Parameters, bindings)
		if checkErr != nil {
			items = append(items, LoadModelValidationItem{
				Dimension: "data_source_fit",
				Group:     group.Name,
				Status:    "blocked",
				Summary:   checkErr.Error(),
			})
		}
		for _, issue := range checkIssues {
			items = append(items, LoadModelValidationItem{
				Dimension: "data_source_fit",
				Group:     group.Name,
				Status:    "needs_review",
				Summary:   issue.Message,
			})
		}
	}
	if len(sizedGroups) > 1 {
		carried := false
		for _, sized := range sizedGroups {
			carried = carried || sized.carriesRows
		}
		if carried {
			loads := make([]generatorScriptLoad, 0, len(sizedGroups))
			var totalErr error
			for index := range sizedGroups {
				load, err := newGeneratorScriptLoad(sizedGroups[index].group, &sizedGroups[index].script, sizedGroups[index].bytes, assignment, sizedGroups[index].carriesRows)
				if err != nil {
					totalErr = err
					break
				}
				loads = append(loads, load)
			}
			if totalErr == nil {
				totalErr = checkGeneratorScriptTotalBudget(loads)
			}
			if totalErr != nil {
				items = append(items, LoadModelValidationItem{Dimension: "data_source_fit", Status: "blocked", Summary: totalErr.Error()})
			}
		}
	}
	if len(bindings) == 0 && !hasDataSourceFitItem(items) {
		items = append(items, LoadModelValidationItem{Dimension: "data_pool_rows", Status: "ready", Summary: "No shared data pools are bound to this scenario."})
	}
	return items, roundCapacityValue(peakTPS)
}

func dataPoolStrategyVUsers(group TestGroup) int {
	vusers := group.VUsers
	for _, stage := range group.Stages {
		if stage.TargetVUsers > vusers {
			vusers = stage.TargetVUsers
		}
	}
	return vusers
}

func validateLoadModelDataPoolBindings(pools *dataPoolLinkResolver, bindings []storage.ScenarioDataPoolBinding) ([]dsl.DataSource, []LoadModelValidationItem, map[string]int) {
	if len(bindings) == 0 {
		return nil, nil, nil
	}
	sources := make([]dsl.DataSource, 0, len(bindings))
	items := make([]LoadModelValidationItem, 0, len(bindings))
	rowCounts := make(map[string]int, len(bindings))
	if pools == nil || pools.store == nil {
		return nil, []LoadModelValidationItem{{Dimension: "data_pool_rows", Status: "blocked", Summary: "Data pool storage is not configured for this controller."}}, nil
	}
	poolStore := pools.store
	for _, binding := range bindings {
		alias := strings.TrimSpace(binding.Alias)
		if alias == "" {
			alias = strings.TrimSpace(binding.PoolID)
		}
		// Live rows are shared mutable state. Empty and frozen seeds do not
		// depend on a current pool, and snapshot row-demand calculations cannot
		// predict data supplied or consumed by concurrent scripts.
		liveItem := LoadModelValidationItem{Dimension: "data_pool_rows", Group: alias, Status: "ready", Summary: "Live table is initialized at run start; row availability is governed by its producers, consumers and empty-table policy."}
		if liveTableBindingHasNoPool(binding) || liveTableBindingUsesFrozenSeed(binding) {
			items = append(items, liveItem)
			continue
		}
		if binding.AccessMode == "live" {
			pool, err := poolStore.GetDataPool(binding.PoolID)
			if err != nil {
				items = append(items, LoadModelValidationItem{Dimension: "data_pool_rows", Group: alias, Status: "blocked", Summary: fmt.Sprintf("Could not load data pool: %v", err)})
				continue
			}
			if archivedErr := errDataPoolArchived(pool); archivedErr != nil {
				items = append(items, LoadModelValidationItem{Dimension: "data_pool_rows", Group: alias, Status: "blocked", Summary: "Data pool is archived; restore it before running this scenario."})
				continue
			}
			items = append(items, liveItem)
			continue
		}
		pool, err := pools.load(strings.TrimSpace(binding.PoolID))
		if err != nil {
			summary := dataPoolBindingError(binding, pool.pool, err).Error()
			switch {
			case errors.Is(err, errDataPoolRowsArchived):
				summary = "Data pool is archived; restore it before running this scenario."
			case errors.Is(err, errDataPoolRowsEmpty):
				summary = "Data pool has no active rows, so no rows are available for scenario execution; inactive rows are excluded from runs."
			}
			items = append(items, LoadModelValidationItem{Dimension: "data_pool_rows", Group: alias, Status: "blocked", Summary: summary})
			continue
		}
		strategy := binding.SelectionStrategy
		if strategy == "" {
			strategy = "sequential"
		}
		sources = append(sources, dataPoolCSVSource(alias, strategy, pool.inlineData, pool.columns))
		rowCounts[alias] = pool.rowCount
		items = append(items, LoadModelValidationItem{Dimension: "data_pool_rows", Group: alias, Status: "ready", Summary: fmt.Sprintf("Data pool exposes %d active row%s for load-model validation.", pool.rowCount, pluralSuffix(pool.rowCount)), AvailableRows: pool.rowCount})
	}
	return sources, items, rowCounts
}

// dataPoolStrategyItems surfaces selection-strategy shortfalls the engine
// degrades silently today: unique assigns duplicate rows once VUsers exceed the
// pool, and pop stops yielding rows entirely after exhaustion.
func dataPoolStrategyItems(groupName string, vusers, iterations, globalIterations int, sources []dsl.DataSource, rowCounts map[string]int) []LoadModelValidationItem {
	if len(sources) == 0 || len(rowCounts) == 0 {
		return nil
	}
	items := make([]LoadModelValidationItem, 0)
	for _, source := range sources {
		available, known := rowCounts[source.Name]
		if !known {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(source.Strategy)) {
		case "unique":
			if vusers > available {
				items = append(items, LoadModelValidationItem{
					Dimension:     "data_pool_rows",
					Group:         groupName,
					Status:        "blocked",
					Summary:       fmt.Sprintf("Data pool %q uses unique row selection but provides %d active row%s for %d VUsers; VUsers beyond the row count receive duplicate rows.", source.Name, available, pluralSuffix(available), vusers),
					RequiredRows:  vusers,
					AvailableRows: available,
				})
			}
		case "pop":
			if demand, bounded := boundedDataPoolPopDemand(vusers, iterations, globalIterations); bounded {
				if demand > available {
					items = append(items, LoadModelValidationItem{
						Dimension:     "data_pool_rows",
						Group:         groupName,
						Status:        "needs_review",
						Summary:       fmt.Sprintf("Data pool %q consumes rows once (pop) and the load model draws %d rows against %d active row%s; VUsers stop receiving rows after exhaustion.", source.Name, demand, available, pluralSuffix(available)),
						RequiredRows:  demand,
						AvailableRows: available,
					})
				}
			} else {
				items = append(items, LoadModelValidationItem{
					Dimension:     "data_pool_rows",
					Group:         groupName,
					Status:        "needs_review",
					Summary:       fmt.Sprintf("Data pool %q consumes rows once (pop) under a duration-based load model; the pool exhausts after %d active row%s and VUsers stop receiving rows.", source.Name, available, pluralSuffix(available)),
					AvailableRows: available,
				})
			}
		}
	}
	return items
}

// boundedDataPoolPopDemand returns the conservative maximum number of rows the
// engine can consume when either the per-VUser iteration count or shared global
// iteration goal makes the run finite. Every VUser eagerly loads its first row
// before acquiring a global-iteration reservation; later rows load before
// iterations 2..N. Consequently a global cap is not simply min(VUsers×per-user,
// global): global=1 can still pop one initial row per started VUser.
// Saturation keeps diagnostics correct for hostile/legacy inputs that bypass
// normal DSL limits.
func boundedDataPoolPopDemand(vusers, iterations, globalIterations int) (int, bool) {
	if iterations <= 0 && globalIterations <= 0 {
		return 0, false
	}
	if vusers <= 0 {
		return 0, true
	}
	if globalIterations <= 0 {
		return saturatingDataPoolDemandProduct(vusers, iterations), true
	}
	if iterations <= 0 {
		return saturatingDataPoolDemandAdd(vusers, globalIterations-1), true
	}

	totalIterations := saturatingDataPoolDemandProduct(vusers, iterations)
	if globalIterations < totalIterations {
		totalIterations = globalIterations
	}
	// Concentrating the globally bounded iterations onto as few VUsers as the
	// per-user cap permits maximizes later-iteration row loads.
	activeVUsers := totalIterations / iterations
	if totalIterations%iterations != 0 {
		activeVUsers++
	}
	extraRows := totalIterations - activeVUsers
	return saturatingDataPoolDemandAdd(vusers, extraRows), true
}

func saturatingDataPoolDemandProduct(left, right int) int {
	if left <= 0 || right <= 0 {
		return 0
	}
	if left > math.MaxInt/right {
		return math.MaxInt
	}
	return left * right
}

func saturatingDataPoolDemandAdd(left, right int) int {
	if left <= 0 {
		return max(0, right)
	}
	if right <= 0 {
		return left
	}
	if left > math.MaxInt-right {
		return math.MaxInt
	}
	return left + right
}

func cloneDSLGoalConfig(in *dsl.GoalConfig) *dsl.GoalConfig {
	if in == nil {
		return nil
	}
	out := *in
	out.TransactionRules = append([]dsl.TransactionSLARule(nil), in.TransactionRules...)
	return &out
}

func hasDataSourceFitItem(items []LoadModelValidationItem) bool {
	for _, item := range items {
		if item.Dimension == "data_source_fit" {
			return true
		}
	}
	return false
}

func finalizeLoadModelValidationReport(report *LoadModelValidationReport) {
	counts := map[string]int{"ready": 0, "needs_review": 0, "blocked": 0}
	for _, item := range report.Items {
		status := strings.TrimSpace(item.Status)
		if status == "" {
			status = "needs_review"
		}
		counts[status]++
	}
	report.StatusCounts = counts
	report.Status = "ready"
	if counts["blocked"] > 0 {
		report.Status = "blocked"
	} else if counts["needs_review"] > 0 {
		report.Status = "needs_review"
	}
	sort.SliceStable(report.Items, func(i, j int) bool {
		if report.Items[i].Dimension == report.Items[j].Dimension {
			return report.Items[i].Group < report.Items[j].Group
		}
		return report.Items[i].Dimension < report.Items[j].Dimension
	})
}
