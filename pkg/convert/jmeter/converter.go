package jmeter

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/convert/convertresult"
	"github.com/jasonczech/apexload/pkg/convert/convertutil"
	"github.com/jasonczech/apexload/pkg/convert/credentialpolicy"
	"github.com/jasonczech/apexload/pkg/convert/diag"
	"github.com/jasonczech/apexload/pkg/convert/importreview"
	"github.com/jasonczech/apexload/pkg/convert/requestimport"
	"github.com/jasonczech/apexload/pkg/convert/sourceview"
	"github.com/jasonczech/apexload/pkg/convert/uniquify"
	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/dslwalk"
	httpprotocol "github.com/jasonczech/apexload/pkg/protocol/httpcontract"
)

type ConvertOptions struct {
	TimeMode          string
	Timezone          string
	VariableBindings  map[string]string
	ScriptName        string
	BaseURL           string
	IncludeAssertions bool
	ScenarioDraft     bool
	FileName          string
	SidecarFiles      map[string][]byte
	// CredentialRegistry lets a multi-document caller allocate logical secret
	// names across the complete batch instead of restarting identity per JMX.
	CredentialRegistry *credentialpolicy.NameRegistry
}

type ConvertResult struct {
	Diagnostics         diag.Diagnostics               `json:"diagnostics"`
	ReviewSummary       *ReviewSummary                 `json:"review_summary,omitempty"`
	ReviewOutcomes      []ReviewOutcome                `json:"-"`
	Scripts             []*dsl.Script                  `json:"scripts"`
	Script              *dsl.Script                    `json:"script,omitempty"`
	ScenarioDraft       *ScenarioDraft                 `json:"scenario_draft,omitempty"`
	Warnings            []string                       `json:"warnings,omitempty"`
	UnsupportedElements []string                       `json:"unsupported_elements"`
	Unsupported         diag.Diagnostics               `json:"unsupported,omitempty"`
	Assumptions         []string                       `json:"assumptions,omitempty"`
	Findings            []importreview.Finding         `json:"findings,omitempty"`
	SecretRequirements  []credentialpolicy.Requirement `json:"secret_requirements,omitempty"`
	Stats               ConvertStats                   `json:"stats"`
	Summary             ImportSummary                  `json:"summary"`
	SourceReview        *sourceview.Review             `json:"source_review,omitempty"`

	// ScriptWarnings lists, for each script in Scripts, the entries of
	// Warnings that apply to it: those its own thread group produced plus the
	// plan-level ones no thread group owns (Run Thread Groups consecutively,
	// View Results Tree, the completeness guard). Warnings stays the whole
	// plan's list; a per-script surface such as replay preflight should use
	// this instead, so one group's "Counter p_X is retained but unused" does
	// not appear on a sibling that never declared p_X. Keys are the script
	// pointers, which survive in-place renaming.
	ScriptWarnings map[*dsl.Script][]string `json:"-"`

	// ProtectedRequirements transfers the credential requirements with their
	// source values to trusted API workflows (source-secret migration) without
	// placing them in the public conversion payload; SecretRequirements is the
	// value-free copy. Take it once; ConvertResult must not be copied after.
	ProtectedRequirements credentialpolicy.ProtectedRequirements `json:"-"`
}

type ConvertStats struct {
	EnabledWorkloadSamplers  int `json:"enabled_workload_samplers"`
	DisabledWorkloadSamplers int `json:"disabled_workload_samplers"`
	// ConvertedWorkloadSamplers counts enabled samplers that have a draft
	// action, replay-ready or review-gated. BlockedWorkloadSamplers counts
	// enabled samplers that cannot replay as imported: review-gated drafts
	// plus samplers with no draft. The two overlap by the review-gated drafts,
	// so they do not sum to EnabledWorkloadSamplers; the three disjoint counts
	// below do (ReplayReady + ReviewGated + Unconverted = Enabled).
	ConvertedWorkloadSamplers   int `json:"converted_workload_samplers"`
	BlockedWorkloadSamplers     int `json:"blocked_workload_samplers"`
	ReplayReadyWorkloadSamplers int `json:"replay_ready_workload_samplers"`
	ReviewGatedWorkloadSamplers int `json:"review_gated_workload_samplers"`
	UnconvertedWorkloadSamplers int `json:"unconverted_workload_samplers"`
	ConfigurationContributors   int `json:"configuration_contributors"`
	IgnoredReportingElements    int `json:"ignored_reporting_elements"`
	ThreadGroups                int `json:"thread_groups"`
	Samplers                    int `json:"samplers"`
	TotalSamplers               int `json:"total_samplers,omitempty"`
	SkippedSamplers             int `json:"skipped_samplers,omitempty"`
	ConvertedActions            int `json:"converted_actions"`
	Headers                     int `json:"headers"`
	// Variables counts source variables: User Defined Variables plus the
	// variables JMeter config elements and functions generate, which become
	// counter, random_number and date_time parameters (GeneratedParameters,
	// each counted once per plan however many scripts carry it).
	// Summary.VariablesDiscovered lists only the declared ones.
	Variables           int `json:"variables"`
	GeneratedParameters int `json:"generated_parameters"`
	CSVSources          int `json:"csv_sources"`
	Assertions          int `json:"assertions"`
	Timers              int `json:"timers"`
	Unsupported         int `json:"unsupported"`
	// Four-way classification of converted JMeter elements (samplers and
	// top-level controllers), derived from the source mappings. Contributors
	// (config, extractors/assertions/timers, generated parameters and result
	// exports) and informational elements (listeners, DebugSampler) are not
	// counted here.
	Mapped          int `json:"mapped"`
	ReviewRequired  int `json:"review_required"`
	AdapterRequired int `json:"adapter_required"`
}

type ImportSummary struct {
	FileName             string   `json:"file_name,omitempty"`
	ThreadGroupCount     int      `json:"thread_group_count"`
	SamplerCount         int      `json:"sampler_count"`
	VariablesDiscovered  []string `json:"variables_discovered,omitempty"` // declared variables only; Stats.Variables also counts generated ones
	CSVSourcesDiscovered []string `json:"csv_sources_discovered,omitempty"`
}

type ScenarioDraft struct {
	GeneratorAffinity string                 `json:"generator_affinity,omitempty"`
	TerminationMode   string                 `json:"termination_mode,omitempty"`
	Name              string                 `json:"name"`
	Duration          string                 `json:"duration"`
	ScenarioMode      string                 `json:"scenario_mode"`
	Groups            []ScenarioDraftGroup   `json:"groups"`
	Metadata          map[string]interface{} `json:"metadata,omitempty"`
}

type ScenarioDraftGroup struct {
	SourceGroupID    string                `json:"source_group_id,omitempty"`
	SamplerSchedules []dsl.SamplerSchedule `json:"sampler_schedules,omitempty"`
	Iterations       int                   `json:"iterations,omitempty"`
	Name             string                `json:"name"`
	ScriptName       string                `json:"script_name"`
	VUsers           int                   `json:"vusers"`
	RampUp           string                `json:"ramp_up,omitempty"`
	Initialization   string                `json:"initialization"`
}

type SupportMatrix struct {
	Supported   []string `json:"supported"`
	Partial     []string `json:"partial"`
	Unsupported []string `json:"unsupported"`
	Notes       []string `json:"notes,omitempty"`
}

type xmlNode struct {
	StartOffset int
	Name        string
	Attrs       map[string]string
	Text        string
	Children    []*xmlNode
	StartLine   int
	EndLine     int
}

type treeNode struct {
	Element  *xmlNode
	Children []*treeNode
}

type convertContext struct {
	contributors           []*treeNode
	defaultProtocol        string
	defaultDomain          string
	defaultPort            string
	defaultPath            string
	defaultConnectTimeout  string
	defaultResponseTimeout string
	// samplerTimeouts counts the HTTP samplers whose JMeter timeouts do not
	// become an action timeout, by reason, for the thread group's disclosure.
	samplerTimeouts        *jmeterSamplerTimeoutStats
	endpoint               *jmeterEndpointState
	headers                dsl.HeaderList
	variableScope          *jmeterVariableScope
	provenVariables        map[string]struct{}
	actionNames            map[string]int
	csvSources             []dsl.DataSource
	timerMs                int
	oneShotTimerMs         int
	assertions             []dsl.Assertion
	auths                  []jmeterAuth
	defaultAuthSeen        bool
	requestReports         *[]requestimport.Report
	credentialNames        *credentialpolicy.NameRegistry
	credentialRequirements []credentialpolicy.Requirement
	importErr              *error
	transaction            string
	// scriptProtocol is the protocol resolved for the owning thread group from
	// its sampler mix. Native sampler converters only emit executable actions
	// when the script protocol matches; otherwise the sampler is review-gated.
	scriptProtocol string
	databaseConfig *dsl.DatabaseConfig
	networkConfig  *dsl.NetworkConfig
}

type jmeterEndpointState struct{ baseURL string }

type jmeterAuth struct {
	URL        string
	Username   string
	Password   string
	Domain     string
	Mechanism  string
	Config     dsl.AuthConfig
	ReviewCode string
	SourceRef  string
}

func ConvertJMX(data []byte, opts ConvertOptions) (*ConvertResult, error) {
	root, err := parseXML(data)
	if err != nil {
		return nil, err
	}
	hashTree := firstChild(root, "hashTree")
	if hashTree == nil {
		return nil, fmt.Errorf("jmeter plan does not contain a root hashTree")
	}
	trees := buildTree(hashTree)
	if len(trees) == 0 {
		return nil, fmt.Errorf("jmeter plan is empty")
	}

	timeValues, err := prepareTimeValues(trees, opts)
	if err != nil {
		return nil, err
	}
	result := &ConvertResult{
		Scripts:     []*dsl.Script{},
		Warnings:    []string{},
		Assumptions: []string{"JMeter controller structure was flattened into script action order where safe."},
		Summary:     ImportSummary{FileName: opts.FileName},
	}
	importedAt := time.Now().UTC().Format(time.RFC3339)
	unsupported := map[string]struct{}{}
	variableNames := map[string]struct{}{}
	csvNames := map[string]struct{}{}
	var diagnostics diag.Collector
	sourceFileName := convertutil.FirstNonEmpty(opts.FileName, "import.jmx")
	sourceMappings := make([]sourceview.Mapping, 0)
	allRequirements := make([]credentialpolicy.Requirement, 0)
	allFindings := make([]importreview.Finding, 0)
	credentialNames := opts.CredentialRegistry
	if credentialNames == nil {
		credentialNames = credentialpolicy.NewNameRegistry()
	}
	variableReview := newJMeterVariableReview()
	type variableSet struct {
		values map[string]string
		source credentialpolicy.SourceRef
	}
	planVariableSets := make([]variableSet, 0)
	appendDisabledJMeterSelectionMappings(trees, sourceFileName, &sourceMappings)
	enabledPlans := findEnabledTreeNodes(trees, "TestPlan")
	for _, plan := range enabledPlans {
		values := parseArguments(plan.Element)
		if len(values) == 0 {
			continue
		}
		planVariableSets = append(planVariableSets, variableSet{
			values: values,
			source: credentialpolicy.SourceRef{
				Format:  "jmeter",
				Path:    sourceFileName,
				Pointer: jmeterElementLocation(plan.Element),
			},
		})
		for name := range values {
			variableNames[name] = struct{}{}
			result.Stats.Variables++
		}
	}

	threadGroups := findEnabledTreeNodes(trees, "ThreadGroup")
	if len(threadGroups) == 0 {
		threadGroups = enabledPlans
		if len(threadGroups) == 0 {
			threadGroups = enabledJMeterTreeRoots(trees)
		}
		if len(threadGroups) > 0 {
			result.Assumptions = append(result.Assumptions, "No enabled Thread Group was found; the enabled plan was converted into a single script.")
		} else {
			result.Warnings = append(result.Warnings, "No enabled JMeter plan or Thread Group was found; disabled source elements were retained only for review.")
		}
	}
	result.Stats.ThreadGroups = len(threadGroups)
	result.Stats.TotalSamplers, result.Stats.SkippedSamplers = countJMeterSamplerElements(trees)
	result.Summary.ThreadGroupCount = len(threadGroups)
	inheritedTimerMs := make(map[*treeNode]int, len(threadGroups))
	countedAncestorTimers := make(map[*treeNode]struct{})
	countedAncestorConfigs := make(map[*treeNode]struct{})
	// Plan-level contributors (ancestor-scope config and the Test Plan) carry
	// no target path, so they are mapped once per plan, by the first group
	// that becomes a script, instead of once per thread group.
	mappedPlanContributors := make(map[*xmlNode]struct{})
	for _, threadGroup := range threadGroups {
		ancestorTimers, _ := jmeterAncestorScopeTimers(trees, threadGroup)
		for _, timer := range ancestorTimers {
			if delayMs := parseTimerMs(timer.Element, timer.Element.Name); delayMs > 0 {
				inheritedTimerMs[threadGroup] += delayMs
			}
			if _, counted := countedAncestorTimers[timer]; counted {
				continue
			}
			countedAncestorTimers[timer] = struct{}{}
			result.Stats.Timers++
			if isThroughputTimer(timer.Element.Name) {
				diagnostics.Add(diag.Info, "JMeter "+timer.Element.Name, jmeterElementLocation(timer.Element), "throughput timer was approximated as fixed think time")
			}
		}
	}

	planDocument, planDeclared := jmeterSourceDocument(enabledPlans, opts.FileName)
	scriptNames := jmeterScriptNames(threadGroups, opts.ScriptName)
	threadGroupNames := make(map[string]int, len(threadGroups))
	// scriptWarnings[i] holds the warnings result.Scripts[i]'s own thread
	// group produced; see ConvertResult.ScriptWarnings.
	var scriptWarnings [][]string
	// droppedWarnings holds those of thread groups that became no script.
	var droppedWarnings []string
	// counterSources maps each script's Counter-element parameters to the
	// element they came from, so stats count source counters, not names.
	counterSources := make(map[*dsl.Script]map[string]*xmlNode)
	// ownWarnings returns the warnings reported since a group's marks.
	ownWarnings := func(warningStart, diagnosticMark int) []string {
		own := append([]string(nil), result.Warnings[warningStart:]...)
		for _, item := range diagnostics.ReportedSince(diagnosticMark) {
			if item.Severity == diag.Warning {
				own = append(own, item.Detail)
			}
		}
		return own
	}
	for i, tg := range threadGroups {
		mappingStart := len(sourceMappings)
		var groupPlanContributors []*xmlNode
		mapPlanContributor := func(element *xmlNode) {
			if _, mapped := mappedPlanContributors[element]; mapped {
				return
			}
			mappedPlanContributors[element] = struct{}{}
			groupPlanContributors = append(groupPlanContributors, element)
			appendJMeterContributorMapping(&sourceMappings, sourceFileName, element, "", jmeterElementLocation(element))
		}
		warningStart, diagnosticMark := len(result.Warnings), diagnostics.Mark()
		groupProtocol, heterogeneous := classifyThreadGroupProtocol(tg)
		requestReports := make([]requestimport.Report, 0)
		var importErr error
		variableScope := newJMeterVariableScope(variableReview)
		for _, set := range planVariableSets {
			variableScope = variableScope.withDefinitions(set.values, set.source, &diagnostics)
		}
		if tg.Element.Name != "TestPlan" {
			threadVariables := parseArguments(tg.Element)
			if len(threadVariables) > 0 {
				variableScope = variableScope.withDefinitions(threadVariables, credentialpolicy.SourceRef{
					Format:  "jmeter",
					Path:    sourceFileName,
					Pointer: jmeterElementLocation(tg.Element),
				}, &diagnostics)
				for name := range threadVariables {
					variableNames[name] = struct{}{}
					result.Stats.Variables++
				}
			}
		}
		ctx := convertContext{
			endpoint:        &jmeterEndpointState{},
			variableScope:   variableScope,
			provenVariables: make(map[string]struct{}),
			actionNames:     make(map[string]int),
			timerMs:         inheritedTimerMs[tg],
			scriptProtocol:  groupProtocol,
			requestReports:  &requestReports,
			samplerTimeouts: &jmeterSamplerTimeoutStats{},
			credentialNames: credentialNames,
			importErr:       &importErr,
		}
		ancestorTimerSources, _ := jmeterAncestorScopeTimers(trees, tg)
		ctx.contributors = append(ctx.contributors, ancestorTimerSources...)
		threadName := attrOr(tg.Element, "testname", fmt.Sprintf("Thread Group %d", i+1))
		scriptName := scriptNames[i]
		script := &dsl.Script{
			Name:          scriptName,
			Version:       "1.0.0",
			Protocol:      nativeScriptProtocol(groupProtocol),
			GeneratedBy:   "jmeter-import",
			GeneratedFrom: "jmeter",
			Config: dsl.ScriptConfig{
				HTTP:     dsl.HTTPConfig{DefaultHeaders: map[string]string{}},
				RunLogic: dsl.RunLogicConfig{AutoTransactions: "per_action"},
			},
			Actions: []dsl.Action{},
			Metadata: &dsl.ScriptMetadata{Import: &dsl.ImportMetadata{
				Source:           "jmeter",
				SourceScriptName: threadName,
				Preserved: map[string]any{
					"source_plan_id":     sourcePlanID(data),
					"source_group_id":    messagingNodeID(sourcePlanID(data), tg.Element),
					"source_group_line":  tg.Element.StartLine,
					"file_name":          opts.FileName,
					"original_file_name": opts.FileName,
					"imported_at":        importedAt,
				},
			}},
		}
		// A thread group name repeated in the plan (JMeter's default "Thread
		// Group") is told apart by its place among the groups so named.
		threadGroupNames[threadName]++
		threadItem := threadName
		if repeat := threadGroupNames[threadName]; repeat > 1 {
			threadItem = fmt.Sprintf("%s #%d", threadName, repeat)
		}
		dsl.SetImportSourceIdentity(script, planDocument, planDeclared, threadItem)
		ancestorConfigs, _ := jmeterAncestorScopeConfigs(trees, tg)
		for _, config := range ancestorConfigs {
			_, counted := countedAncestorConfigs[config]
			applyJMeterScopeConfig(
				config,
				&ctx,
				script,
				opts,
				result,
				variableNames,
				csvNames,
				&diagnostics,
				sourceFileName,
				!counted,
			)
			countedAncestorConfigs[config] = struct{}{}
			ctx.contributors = append(ctx.contributors, config)
			mapPlanContributor(config.Element)
		}
		if heterogeneous {
			result.Warnings = append(result.Warnings, fmt.Sprintf("%s: mixed-protocol thread group converted as %s; samplers from other protocols were review-gated. Split them into separate scripts to run natively.", threadName, script.Protocol))
			result.Assumptions = append(result.Assumptions, "Mixed-protocol thread groups are not interleaved in one script; the dominant protocol is converted and other-protocol samplers are review-gated.")
		}

		messagingAncestors, _ := messagingAncestorNodes(trees, tg)
		ctx.contributors = append(ctx.contributors, messagingAncestors...)
		walkThreadGroup(tg, &ctx, script, opts, result, unsupported, variableNames, csvNames, &diagnostics, sourceFileName, &sourceMappings)
		if script.Protocol != "kafka" && script.Protocol != "eventhubs" {
			counterSources[script] = attachJMeterCounterParameters(script, jmeterThreadGroupCounters(trees, tg), parseInt(prop(tg.Element, "ThreadGroup.num_threads")), &diagnostics, &sourceMappings, sourceFileName)
			applyJMeterThroughputShaping(script, trees, tg, &diagnostics, &sourceMappings, sourceFileName)
		}
		for j := range script.Config.Results.CSVExports {
			script.Config.Results.CSVExports[j].ID = fmt.Sprintf("jmeter_csv_%d", j+1)
		}
		applyThreadGroupTermination(tg, script, &diagnostics, sourceFileName, &sourceMappings)
		if len(script.Actions) > 0 {
			applyJMeterThreadGroupErrorPolicy(tg, script, &diagnostics, sourceFileName, &sourceMappings)
		}
		if population := jmeterThreadGroupPopulation(tg); population != nil {
			script.Metadata.Import.Preserved["source_population"] = population
		}
		// JMeter's per-element Comments field is documentation only, but plans
		// use it for business context ("Billing System = TLG"); keep it with
		// the script it describes instead of dropping it silently.
		if comment := jmeterElementComment(tg.Element); comment != "" {
			script.Metadata.Import.Preserved["source_comments"] = comment
		}
		// A group with no actions is dropped below and must not leave mappings
		// or diagnostics for a script that never exists. Its own mapping takes
		// the group's script identity, so a repeated group name still resolves
		// the group's diagnostics to the group.
		if tg.Element.Name == "ThreadGroup" && len(script.Actions) > 0 {
			appendJMeterContributorMapping(&sourceMappings, sourceFileName, tg.Element, "config.run_logic", threadItem)
		}
		if plan := jmeterEnabledPlanFor(enabledPlans, tg); plan != nil && len(script.Actions) > 0 {
			mapPlanContributor(plan.Element)
		}
		timeValues.apply(script, &diagnostics, sourceFileName)
		if opts.TimeMode != "" {
			script.Metadata.Import.Preserved["time_resolution"] = map[string]string{"mode": opts.TimeMode, "timezone": opts.Timezone}
		}
		if len(opts.VariableBindings) > 0 {
			script.Metadata.Import.Preserved["variable_bindings"] = opts.VariableBindings
		}
		if importErr != nil {
			return nil, importErr
		}
		if script.Protocol == "http" {
			if script.Config.BaseURL == "" {
				script.Config.BaseURL = opts.BaseURL
			}
			if script.Config.BaseURL == "" {
				script.Config.BaseURL = ctx.endpoint.baseURL
			}
			if script.Config.BaseURL == "" {
				script.Config.BaseURL = detectBaseURL(script.Actions)
			}
			if script.Config.BaseURL == "" && ctx.defaultDomain != "" {
				script.Config.BaseURL = buildBaseURL(ctx.defaultProtocol, ctx.defaultDomain, ctx.defaultPort)
			}
			if resolution := ctx.variableScope.resolve(nil); resolution != nil {
				script.Config.BaseURL, _ = resolution.expandRuntimeValue(script.Config.BaseURL, nil)
			}
			if len(ctx.headers) > 0 {
				for _, header := range ctx.headers {
					setJMeterHeaderSummary(script.Config.HTTP.DefaultHeaders, header.Name, convertVariables(header.Value))
				}
			}
			if len(script.Actions) > 0 {
				applyJMeterHTTPClientParity(script, tg, threadItem, jmeterCookieManagersInScope(trees, tg), *ctx.samplerTimeouts, &diagnostics)
			}
		}
		if len(script.Config.HTTP.DefaultHeaders) == 0 {
			script.Config.HTTP.DefaultHeaders = nil
		}
		finalizeNativeProtocolScript(script, &ctx, &diagnostics, &sourceMappings, sourceFileName, threadName)
		allRequirements = append(allRequirements, ctx.credentialRequirements...)
		attachJMeterDynamicFunctionParameters(script, &diagnostics, &sourceMappings, sourceFileName)
		if len(ctx.csvSources) > 0 {
			script.DataSources = append(script.DataSources, ctx.csvSources...)
		}
		if len(script.Actions) == 0 {
			result.Warnings = append(result.Warnings, fmt.Sprintf("%s: no executable samplers were converted", threadName))
			// The group became no script, so its warnings belong to none.
			droppedWarnings = append(droppedWarnings, ownWarnings(warningStart, diagnosticMark)...)
			// Nor its configuration-contributor mappings (a later group maps
			// the plan-level ones); its sampler outcomes stay in the review.
			kept := sourceMappings[:mappingStart]
			for _, mapping := range sourceMappings[mappingStart:] {
				if mapping.TargetKind != "config" {
					kept = append(kept, mapping)
				}
			}
			sourceMappings = kept
			for _, element := range groupPlanContributors {
				delete(mappedPlanContributors, element)
			}
			continue
		}
		if script.Protocol == "http" {
			applySOAPProtocolHints(script, &result.Warnings, threadName)
			draftReport, draftErr := prepareJMeterHTTPDraft(script, sourceFileName)
			if draftErr != nil {
				return nil, draftErr
			}
			if len(draftReport.Findings) > 0 {
				requestReports = append(requestReports, draftReport)
			}
			configReport, configErr := projectJMeterHTTPConfigCredentials(script, &ctx, sourceFileName)
			if configErr != nil {
				return nil, configErr
			}
			if len(configReport.Requirements) > 0 || len(configReport.Findings) > 0 {
				requestReports = append(requestReports, configReport)
			}
			finalized, finalizeErr := requestimport.FinalizeScript(script, requestReports, requestimport.FinalizeOptions{
				UnresolvedBindings: unresolvedJMeterCredentialBindings(requestReports),
			})
			if finalizeErr != nil {
				return nil, fmt.Errorf("finalize JMeter HTTP script %q: %w", script.Name, finalizeErr)
			}
			script = finalized.Script
			allRequirements = append(allRequirements, finalized.Requirements...)
			allFindings = append(allFindings, finalized.Findings...)
			for _, item := range finalized.Diagnostics {
				diagnostics.Add(item.Severity, item.Element, item.Location, item.Detail)
			}
		}
		if script.Config.JMeter != nil {
			_ = dslwalk.WalkActions(script, func(ref dslwalk.ActionRef) error {
				gateJMeterAction(ref.Action, "jmeter_messaging_compatibility_unverified", ref.Path)
				return nil
			})
		}
		reconcileJMeterReviewMappings(script, sourceMappings[mappingStart:])
		if script.Config.JMeter != nil {
			script.Config.JMeter.Timezone = opts.Timezone
			if opts.TimeMode == "utc" {
				script.Config.JMeter.Timezone = "UTC"
			}
			script.Metadata.Import.Preserved["reference_context"] = map[string]any{"proposed_timezone": "UTC", "proposed_property_overrides": map[string]string{}, "confirmed": false, "strict_parity": "unverified"}
			messagingAdvisories(script, result)
			if len(script.Config.SamplerSchedules) > 0 {
				// One plan-wide statement (it de-duplicates across scripts): the
				// per-action gates list codes, which read as "resolve these and it
				// runs" although the engine still refuses sampler pacing.
				diagnostics.Add(diag.Warning, "JMeter sampler schedules", "", jmeterSamplerScheduleUnavailable)
			}
		}
		rebaseJMeterBatchMappingPaths(sourceMappings[mappingStart:], len(result.Scripts))
		result.Scripts = append(result.Scripts, script)
		scriptWarnings = append(scriptWarnings, ownWarnings(warningStart, diagnosticMark))
	}
	if len(result.Scripts) == 1 {
		unbaseJMeterSingleScriptMappingPaths(sourceMappings)
	}

	if len(result.Scripts) > 1 {
		for _, plan := range enabledPlans {
			if strings.EqualFold(prop(plan.Element, "TestPlan.serialize_threadgroups"), "true") {
				diagnostics.Add(diag.Warning, "JMeter TestPlan", jmeterElementLocation(plan.Element), "the plan runs its thread groups one after another (Run Thread Groups consecutively), but the scenario draft starts every group at once; run the groups as separate tests, or delay each group's start, to keep them apart")
				break
			}
		}
	}
	scenarioName := ""
	if planDeclared {
		scenarioName = planDocument
	}
	draft := buildScenarioDraft(threadGroups, result.Scripts, scenarioName)
	for _, plan := range enabledPlans {
		if comment := jmeterElementComment(plan.Element); comment != "" {
			draft.Metadata["source_comments"] = comment
			break
		}
	}
	for i, script := range result.Scripts {
		prefix := fmt.Sprintf("scripts[%d].", i)
		for j := range sourceMappings {
			if len(result.Scripts) > 1 {
				sourceMappings[j].TargetPath = strings.TrimPrefix(sourceMappings[j].TargetPath, prefix)
			}
		}
		reconcileJMeterReviewMappings(script, sourceMappings)
		for j := range sourceMappings {
			if len(result.Scripts) > 1 && sourceMappings[j].TargetPath != "" && !strings.HasPrefix(sourceMappings[j].TargetPath, "scripts[") {
				sourceMappings[j].TargetPath = prefix + sourceMappings[j].TargetPath
			}
		}
	}
	for name := range unsupported {
		result.UnsupportedElements = append(result.UnsupportedElements, name)
	}
	sort.Strings(result.UnsupportedElements)
	result.Stats.Unsupported = len(result.UnsupportedElements)
	// Counter, Random Variable and __time() values are JMeter variables too;
	// they arrive as generated parameters rather than User Defined Variables,
	// and leaving them out reported "0 variables" for a plan with five.
	// A config element above the thread groups (a Test Plan-scope Counter, say)
	// is attached to every script it covers, so each generated variable is
	// counted once per plan, by name and source element, not once per script;
	// sibling thread groups' own same-named Counters each count.
	type generatedKey struct {
		kind, name, scope string
		source            *xmlNode
	}
	generated := map[generatedKey]struct{}{}
	for _, script := range result.Scripts {
		for _, parameter := range script.Parameters {
			switch parameter.Type {
			case "counter", "random_number", "date_time":
				key := generatedKey{kind: parameter.Type, name: parameter.Name, scope: parameter.ScopeID}
				if parameter.Type == "counter" {
					key.source = counterSources[script][parameter.Name]
				}
				if _, counted := generated[key]; !counted {
					generated[key] = struct{}{}
					result.Stats.GeneratedParameters++
				}
			}
		}
	}
	result.Stats.Variables += result.Stats.GeneratedParameters
	result.Summary.SamplerCount = result.Stats.Samplers
	result.Summary.VariablesDiscovered = sortedKeys(variableNames)
	result.Summary.CSVSourcesDiscovered = sortedKeys(csvNames)
	if gap := result.Stats.TotalSamplers - result.Stats.ConvertedActions - result.Stats.SkippedSamplers; gap > 0 {
		diagnostics.Add(diag.Warning, "JMeter completeness guard", convertutil.FirstNonEmpty(opts.FileName, "JMX plan"), fmt.Sprintf("%d sampler(s) were detected but not converted or explicitly skipped", gap))
	}
	result.Unsupported = diagnostics.Items()
	for _, diagnostic := range result.Unsupported {
		if diagnostic.Severity == diag.Warning {
			result.Warnings = append(result.Warnings, diagnostic.Detail)
		}
	}
	for _, node := range findEnabledTreeNodes(trees, "ResultCollector") {
		if strings.Contains(node.Element.Attrs["guiclass"], "ViewResults") {
			result.Warnings = append(result.Warnings, "View Results Tree is enabled in the source; it is reporting-only and may affect reference-generator overhead.")
		}
	}
	result.Warnings = uniqueJMeterStrings(result.Warnings)
	result.ScriptWarnings = attributeJMeterScriptWarnings(result.Warnings, result.Scripts, scriptWarnings, droppedWarnings)
	result.Stats.Mapped, result.Stats.ReviewRequired, result.Stats.AdapterRequired = tallyJMeterCategories(sourceMappings)
	for _, script := range result.Scripts {
		if script.Metadata == nil {
			script.Metadata = &dsl.ScriptMetadata{}
		}
		if script.Metadata.Import == nil {
			script.Metadata.Import = &dsl.ImportMetadata{}
		}
		if script.Metadata.Import.Preserved == nil {
			script.Metadata.Import.Preserved = map[string]any{}
		}
		script.Metadata.Import.Preserved["warning_count"] = len(result.Warnings)
		script.Metadata.Import.Preserved["unsupported_count"] = len(result.UnsupportedElements)
	}
	if len(result.Scripts) > 0 {
		result.Script = result.Scripts[0]
	}
	if opts.ScenarioDraft && len(result.Scripts) > 0 {
		result.ScenarioDraft = draft
	}
	for _, script := range result.Scripts {
		uniquify.DeduplicateActionNames(script)
		_ = dslwalk.WalkActions(script, func(ref dslwalk.ActionRef) error {
			if indices, ok := ref.Action.Metadata["jmeter_csv_export_indices"].([]int); ok {
				for _, index := range indices {
					script.Config.Results.CSVExports[index].ActionName = ref.Action.Name
				}
				delete(ref.Action.Metadata, "jmeter_csv_export_indices")
			}
			return nil
		})
	}
	reconcileJMeterBatchSourceMappingNames(result.Scripts, sourceMappings)
	result.Findings = importreview.NormalizeFindings(allFindings)
	result.ProtectedRequirements.Store(allRequirements)
	result.SecretRequirements = publicJMeterCredentialRequirements(allRequirements)
	populateJMeterWorkloadAccounting(trees, sourceMappings, &result.Stats)
	for _, script := range result.Scripts {
		if script.Config.JMeter != nil {
			// Batch imports can contain different plans with the same filename and
			// XML offsets. Keep their review identities distinct and repeatable.
			for i := range sourceMappings {
				sourceMappings[i].ID = sourcePlanID(data) + ":" + sourceMappings[i].ID
			}
			break
		}
	}
	result.SourceReview = sourceview.Build(map[string]string{sourceFileName: string(data)}, sourceMappings)
	result.NormalizeReviewEvidence()
	for _, script := range result.Scripts {
		convertutil.SanitizeScriptDSLTemplates(script, nil)
	}
	return result, nil
}

// attributeJMeterScriptWarnings orders each script's warnings as the
// plan-wide list orders them. own[i] belongs to scripts[i].
func attributeJMeterScriptWarnings(warnings []string, scripts []*dsl.Script, own [][]string, dropped []string) map[*dsl.Script][]string {
	if len(scripts) == 0 {
		return nil
	}
	owned := make(map[string]bool)
	// A dropped thread group's warnings are owned, by a group with no script.
	for _, warning := range dropped {
		owned[warning] = true
	}
	sets := make([]map[string]bool, len(scripts))
	for i := range scripts {
		sets[i] = make(map[string]bool)
		if i < len(own) {
			for _, warning := range own[i] {
				sets[i][warning] = true
				owned[warning] = true
			}
		}
	}
	out := make(map[*dsl.Script][]string, len(scripts))
	for i, script := range scripts {
		list := []string{}
		for _, warning := range warnings {
			if sets[i][warning] || !owned[warning] {
				list = append(list, warning)
			}
		}
		out[script] = list
	}
	return out
}

// maxJMeterCommentBytes bounds a retained element comment; comments are
// free text and are kept as review context, not as a document store.
const maxJMeterCommentBytes = 4096

// jmeterElementComment returns the element's own TestPlan.comments value.
// Only direct properties are read, so a nested element's comment is never
// attributed to its parent.
func jmeterElementComment(element *xmlNode) string {
	if element == nil {
		return ""
	}
	for _, child := range element.Children {
		if child.Attrs["name"] == "TestPlan.comments" {
			comment := strings.TrimSpace(child.Text)
			if len(comment) > maxJMeterCommentBytes {
				comment = strings.ToValidUTF8(comment[:maxJMeterCommentBytes], "")
			}
			return comment
		}
	}
	return ""
}

// jmeterScriptNames names one script per thread group. A positional suffix is
// added only to names that collide (case-insensitively, after sanitizing):
// suffixing every group made script names, and the secret names suggested from
// them, change whenever another group was added, removed, reordered or
// disabled. Colliding names are numbered in plan order among themselves.
func jmeterScriptNames(threadGroups []*treeNode, requested string) []string {
	base := make([]string, len(threadGroups))
	counts := make(map[string]int, len(threadGroups))
	for i, tg := range threadGroups {
		base[i] = strings.TrimSpace(requested)
		if base[i] == "" {
			base[i] = sanitizeName(attrOr(tg.Element, "testname", fmt.Sprintf("Thread Group %d", i+1)))
		}
		counts[strings.ToLower(base[i])]++
	}
	used := make(map[string]bool, len(threadGroups))
	for _, name := range base {
		if counts[strings.ToLower(name)] == 1 {
			used[strings.ToLower(name)] = true
		}
	}
	names := make([]string, len(threadGroups))
	ordinal := make(map[string]int, len(threadGroups))
	for i, name := range base {
		key := strings.ToLower(name)
		if counts[key] == 1 {
			names[i] = name
			continue
		}
		for {
			ordinal[key]++
			candidate := fmt.Sprintf("%s_%d", name, ordinal[key])
			if !used[strings.ToLower(candidate)] {
				used[strings.ToLower(candidate)] = true
				names[i] = candidate
				break
			}
		}
	}
	return names
}

func rebaseJMeterBatchMappingPaths(mappings []sourceview.Mapping, scriptIndex int) {
	prefix := fmt.Sprintf("scripts[%d].", scriptIndex)
	for index := range mappings {
		path := strings.TrimSpace(mappings[index].TargetPath)
		if path == "" || strings.HasPrefix(path, "scripts[") {
			continue
		}
		mappings[index].TargetPath = prefix + path
	}
}

func unbaseJMeterSingleScriptMappingPaths(mappings []sourceview.Mapping) {
	const prefix = "scripts[0]."
	for index := range mappings {
		if strings.HasPrefix(mappings[index].TargetPath, prefix) {
			mappings[index].TargetPath = strings.TrimPrefix(mappings[index].TargetPath, prefix)
		}
	}
}

func reconcileJMeterBatchSourceMappingNames(
	scripts []*dsl.Script,
	mappings []sourceview.Mapping,
) {
	if len(scripts) == 0 || len(mappings) == 0 {
		return
	}
	namesByPath := make(map[string]string)
	for scriptIndex, script := range scripts {
		if script == nil {
			continue
		}
		prefix := ""
		if len(scripts) > 1 {
			prefix = fmt.Sprintf("scripts[%d].", scriptIndex)
		}
		_ = dslwalk.Walk(script, func(ref dslwalk.SurfaceRef) error {
			if ref.Action != nil {
				namesByPath[prefix+ref.Path] = ref.Action.Name
			}
			return nil
		})
	}
	for index := range mappings {
		if mappings[index].TargetKind != "action" {
			continue
		}
		if name := namesByPath[strings.TrimSpace(mappings[index].TargetPath)]; name != "" {
			mappings[index].TargetName = name
		}
	}
}

var jmeterDynamicParameterPattern = regexp.MustCompile(`\{\{param\.(jmeter_(?:(?:global_)?counter(?:_[A-Za-z0-9_]+)?|thread_num))\}\}`)

func attachJMeterDynamicFunctionParameters(script *dsl.Script, diagnostics *diag.Collector, sourceMappings *[]sourceview.Mapping, sourceFileName string) {
	if script == nil {
		return
	}
	encoded, err := json.Marshal(script)
	if err != nil {
		return
	}
	existing := make(map[string]struct{}, len(script.Parameters))
	for _, parameter := range script.Parameters {
		existing[parameter.Name] = struct{}{}
	}
	names := make(map[string]struct{})
	for _, match := range jmeterDynamicParameterPattern.FindAllSubmatch(encoded, -1) {
		name := string(match[1])
		if _, exists := existing[name]; !exists {
			names[name] = struct{}{}
		}
	}
	ordered := make([]string, 0, len(names))
	globalCounter := false
	for name := range names {
		ordered = append(ordered, name)
		globalCounter = globalCounter || strings.HasPrefix(name, "jmeter_global_counter")
	}
	sort.Strings(ordered)
	for _, name := range ordered {
		if name == "jmeter_thread_num" {
			script.Parameters = append(script.Parameters, dsl.Parameter{Name: name, Type: "vuser_id", Update: "once"})
			continue
		}
		parameter := dsl.Parameter{Name: name, Type: "counter", Update: "each_occurrence", Start: 1, Step: 1}
		if strings.HasPrefix(name, "jmeter_global_counter") {
			// __counter(FALSE, ...) is one unbounded sequence shared by every
			// thread; unique-number blocks keep its values distinct across VUsers.
			parameter.Selection, parameter.BlockSize = "unique", defaultJMeterSharedCounterBlock
			if sourceMappings != nil {
				*sourceMappings = append(*sourceMappings, jmeterSourceMapping(sourceFileName, nil, "__counter(FALSE, ...)", fmt.Sprintf("parameters[%d]", len(script.Parameters)), name, "dynamic_function", "converted", "JMeter cross-thread counter became a unique-number counter parameter."))
			}
		}
		script.Parameters = append(script.Parameters, parameter)
	}
	if globalCounter {
		setJMeterRuntimeParity(script, "dynamicFunctions.globalCounter", "partial")
		if diagnostics != nil {
			diagnostics.Add(diag.Warning, "JMeter __counter", convertutil.FirstNonEmpty(sourceFileName, "JMX plan"), fmt.Sprintf("cross-thread __counter(FALSE, ...) became a unique-number counter: each VUser draws from its own block of %d values, so values stay distinct across VUsers but are not issued in JMeter's global order", defaultJMeterSharedCounterBlock))
		}
	}
}

func jmeterPreservedCredentialFinding(findings []importreview.Finding) bool {
	for _, finding := range findings {
		if strings.TrimSpace(finding.Code) == "import_credential_preserved" {
			return true
		}
	}
	return false
}

func jmeterJDBCCredentialSourceRetained(scripts []*dsl.Script) bool {
	for _, script := range scripts {
		if script == nil || script.Metadata == nil ||
			script.Metadata.Import == nil {
			continue
		}
		sources, _ := script.Metadata.Import.Preserved[dsl.ImportPreservedJMeterJDBCSourcesKey].([]map[string]string)
		for _, source := range sources {
			if source["password"] != "" ||
				hasJDBCInlineCredentials(source["db_url"]) {
				return true
			}
			for _, property := range parseJMeterJDBCConnectionProperties(
				source["connection_properties"],
			) {
				if jmeterJDBCSensitivePropertyName(property.Name) &&
					property.Value != "" {
					return true
				}
			}
		}
	}
	return false
}

func walkThreadGroup(node *treeNode, ctx *convertContext, script *dsl.Script, opts ConvertOptions, result *ConvertResult, unsupported map[string]struct{}, variableNames map[string]struct{}, csvNames map[string]struct{}, diagnostics *diag.Collector, sourceFileName string, sourceMappings *[]sourceview.Mapping) {
	if ctx != nil && ctx.importErr != nil && *ctx.importErr != nil {
		return
	}
	// JMeter timers are configuration elements: every enabled timer directly in
	// this tree scope applies to every sampler in the scope, independent of where
	// the timer appears relative to the sampler. Add the scope total up front and
	// remove it on return so nested scopes inherit it without leaking it to later
	// siblings. Flow Control/TestAction pauses remain positional one-shot state.
	previousContributors := ctx.contributors
	ctx.contributors = append(append([]*treeNode(nil), ctx.contributors...), node.Children...)
	defer func() { ctx.contributors = previousContributors }()
	scopeTimerMs := jmeterDirectScopeTimerMs(node)
	ctx.timerMs += scopeTimerMs
	defer func() {
		ctx.timerMs -= scopeTimerMs
	}()
	// JMeter configuration elements apply to their entire tree scope regardless
	// of whether they appear before or after a sampler in the serialized JMX.
	// Preload them once before walking executable children. Ancestor scope is
	// bootstrapped separately when conversion starts directly at a selected
	// ThreadGroup.
	for _, config := range jmeterDirectScopeConfigs(node) {
		appendJMeterContributorMapping(sourceMappings, sourceFileName, config.Element, "", jmeterElementLocation(config.Element))
		applyJMeterScopeConfig(
			config,
			ctx,
			script,
			opts,
			result,
			variableNames,
			csvNames,
			diagnostics,
			sourceFileName,
			true,
		)
	}
	for _, child := range node.Children {
		if child == nil || child.Element == nil {
			continue
		}
		if !jmeterElementEnabled(child.Element) {
			appendJMeterDisabledMapping(sourceMappings, sourceFileName, child.Element)
			continue
		}
		if isJMeterDirectScopeConfig(child.Element.Name) {
			continue
		}
		switch child.Element.Name {
		case diKafkaSampler, pnopEventHubsSampler:
			handleJMeterMessagingSampler(child, ctx, script, result, diagnostics, sourceFileName, sourceMappings)
			continue
		case diKafkaConfig, "CounterConfig", "RandomVariableConfig", throughputShapingTimer:
			continue
		case "TestAction":
			if pauseMs := parseTestActionPauseMs(child); pauseMs > 0 {
				ctx.oneShotTimerMs += pauseMs
				result.Stats.Timers++
				setJMeterRuntimeParity(script, "testActionPause", "executed")
				diagnostics.Add(diag.Info, "JMeter TestAction", jmeterElementLocation(child.Element), "pause action was mapped to think time on the next converted sampler")
			}
			continue
		case "ConstantTimer", "UniformRandomTimer", "GaussianRandomTimer", "PoissonRandomTimer", "ConstantThroughputTimer", "PreciseThroughputTimer":
			if isThroughputTimer(child.Element.Name) {
				diagnostics.Add(diag.Info, "JMeter "+child.Element.Name, jmeterElementLocation(child.Element), "throughput timer was approximated as fixed think time")
			}
			result.Stats.Timers++
		case "HTTPSamplerProxy":
			// A HeaderManager nested under a sampler's own hashTree applies to
			// that sampler alone in JMeter. Sampler children are not walked (see
			// the recursion guard at the end of this loop), and HeaderManager is
			// in the known-supported set, so it produced no diagnostic either:
			// the headers were silently dropped and the imported request went out
			// without them, auth headers included.
			samplerCtx := ctx
			scopedHeaders, scopedTimerMs, scopedTimerCount, scopedAssertions := jmeterSamplerScope(child, diagnostics)
			if len(scopedHeaders) > 0 || scopedTimerCount > 0 || ctx.oneShotTimerMs > 0 || len(scopedAssertions) > 0 {
				next := *ctx
				next.headers = overlayJMeterHeaders(ctx.headers, scopedHeaders)
				next.timerMs = ctx.timerMs + ctx.oneShotTimerMs + scopedTimerMs
				next.oneShotTimerMs = 0
				next.assertions = append(append([]dsl.Assertion(nil), ctx.assertions...), scopedAssertions...)
				samplerCtx = &next
				result.Stats.Headers += len(scopedHeaders)
				result.Stats.Assertions += len(scopedAssertions)
				result.Stats.Timers += scopedTimerCount
			}
			action, warnings, convertErr := convertHTTPSampler(child, samplerCtx, opts, diagnostics)
			if convertErr != nil {
				if ctx.importErr != nil {
					*ctx.importErr = convertErr
				}
				return
			}
			result.Warnings = append(result.Warnings, warnings...)
			result.Stats.Samplers++
			if action != nil {
				actionIndex := len(script.Actions)
				script.Actions = append(script.Actions, *action)
				reviewSamplerChildren(child.Children, &script.Actions[actionIndex], script, diagnostics, unsupported, sourceFileName, sourceMappings, actionIndex)
				sourceNode := *child
				sourceNode.Children = append(append([]*treeNode(nil), ctx.contributors...), child.Children...)
				appendJMeterActionSourceMappings(sourceMappings, sourceFileName, &sourceNode, actionIndex, &script.Actions[actionIndex])
				result.Stats.ConvertedActions++
			}
			ctx.oneShotTimerMs = 0
		case "ThreadGroup", "TestPlan":
			walkThreadGroup(child, ctx, script, opts, result, unsupported, variableNames, csvNames, diagnostics, sourceFileName, sourceMappings)
			continue
		case "GenericController":
			// A Simple Controller only groups its children: they import in
			// source order, and its config elements and timers stay scoped to
			// them, as a Transaction Controller's do.
			next := *ctx
			next.csvSources = append([]dsl.DataSource(nil), ctx.csvSources...)
			walkThreadGroup(child, &next, script, opts, result, unsupported, variableNames, csvNames, diagnostics, sourceFileName, sourceMappings)
			ctx.oneShotTimerMs = next.oneShotTimerMs
			var csvConflicts []jmeterCSVSourceConflict
			ctx.csvSources, csvConflicts = mergeJMeterCSVSources(ctx.csvSources, next.csvSources)
			applyJMeterCSVSourceConflicts(script, result, diagnostics, sourceFileName, jmeterElementLocation(child.Element), csvConflicts)
			*sourceMappings = append(*sourceMappings, jmeterSourceMapping(sourceFileName, child.Element, child.Element.Name, "", jmeterElementLocation(child.Element), "controller", "converted", "JMeter Simple Controller only groups requests; its children were imported in source order."))
			continue
		case "TransactionController":
			next := *ctx
			next.csvSources = append([]dsl.DataSource(nil), ctx.csvSources...)
			txName := attrOr(child.Element, "testname", "Transaction")
			if ctx.transaction != "" {
				txName = ctx.transaction + " / " + txName
			}
			next.transaction = txName
			walkThreadGroup(child, &next, script, opts, result, unsupported, variableNames, csvNames, diagnostics, sourceFileName, sourceMappings)
			// TestAction is positional rather than controller-scoped. If the first
			// sampler lived inside this controller, propagate its consumption so the
			// pause is not replayed again by the next sibling sampler.

			ctx.oneShotTimerMs = next.oneShotTimerMs
			var csvConflicts []jmeterCSVSourceConflict
			ctx.csvSources, csvConflicts = mergeJMeterCSVSources(ctx.csvSources, next.csvSources)
			applyJMeterCSVSourceConflicts(script, result, diagnostics, sourceFileName, jmeterElementLocation(child.Element), csvConflicts)
			continue
		case "OnceOnlyController":
			steps, childMappings := collectJMeterChildActions(child, ctx, script, opts, result, unsupported, variableNames, csvNames, diagnostics, sourceFileName)
			if len(steps) == 0 {
				diagnostics.Add(diag.Info, "JMeter OnceOnlyController", jmeterElementLocation(child.Element), "OnceOnlyController contained no converted child samplers")
				continue
			}
			start := len(script.Init)
			script.Init = append(script.Init, steps...)
			*sourceMappings = append(*sourceMappings, rebaseJMeterChildMappings(childMappings, func(index int) string {
				return fmt.Sprintf("init[%d]", start+index)
			})...)
			setJMeterRuntimeParity(script, "onceOnlyController", "executed")
			targetPath := fmt.Sprintf("init[%d]", start)
			if len(steps) > 1 {
				targetPath = fmt.Sprintf("init[%d:%d]", start, len(script.Init)-1)
			}
			*sourceMappings = append(*sourceMappings, jmeterSourceMapping(sourceFileName, child.Element, child.Element.Name, targetPath, jmeterElementLocation(child.Element), "controller", "converted", fmt.Sprintf("JMeter OnceOnlyController was mapped to %d init action(s).", len(steps))))
			continue
		case "LoopController":
			loopCountStr := prop(child.Element, "LoopController.loops")
			if loopCountStr == "" {
				loopCountStr = attrOr(child.Element, "loops", "1")
			}
			if val, err := strconv.Atoi(loopCountStr); err == nil && val > 0 {
				steps, childMappings := collectJMeterChildActions(child, ctx, script, opts, result, unsupported, variableNames, csvNames, diagnostics, sourceFileName)
				actionIndex := len(script.Actions)
				script.Actions = append(script.Actions, dsl.Action{
					Name: strings.TrimSpace(convertutil.FirstNonEmpty(attrOr(child.Element, "testname", ""), "Loop")),
					Type: "control_loop",
					Control: &dsl.ControlFlow{
						Count: val,
						Steps: steps,
					},
					Metadata: map[string]any{
						"source":      "jmeter",
						"source_type": "LoopController",
					},
				})
				*sourceMappings = append(*sourceMappings, rebaseJMeterChildMappings(childMappings, func(index int) string {
					return fmt.Sprintf("actions[%d].control.steps[%d]", actionIndex, index)
				})...)
				*sourceMappings = append(*sourceMappings, jmeterSourceMapping(sourceFileName, child.Element, child.Element.Name, fmt.Sprintf("actions[%d]", actionIndex), jmeterElementLocation(child.Element), "controller", "converted", fmt.Sprintf("JMeter LoopController was mapped to control_loop with count %d.", val)))
			} else if loopCountStr == "-1" || loopCountStr == "0" {
				diagnostics.Add(diag.Warning, "JMeter LoopController", jmeterElementLocation(child.Element), "infinite loops (-1) remain review-gated; children were imported once for review")
				actionIndex := appendJMeterSourceReviewPlaceholder(script, child.Element.Name, jmeterElementLocation(child.Element), sourceFileName, "flattened_infinite_loop")
				*sourceMappings = append(*sourceMappings, jmeterSourceMapping(sourceFileName, child.Element, child.Element.Name, fmt.Sprintf("actions[%d]", actionIndex), jmeterElementLocation(child.Element), "controller", "review_only", "JMeter LoopController infinite loop was flattened as one review iteration."))
				if len(child.Children) > 0 {
					walkThreadGroup(child, ctx, script, opts, result, unsupported, variableNames, csvNames, diagnostics, sourceFileName, sourceMappings)
				}
			} else {
				diagnostics.Add(diag.Warning, "JMeter LoopController", jmeterElementLocation(child.Element), "dynamic loop count cannot be statically unrolled; children were imported once into a blocked draft")
				actionIndex := appendJMeterSourceReviewPlaceholder(script, child.Element.Name, jmeterElementLocation(child.Element), sourceFileName, "flattened_dynamic_loop")
				*sourceMappings = append(*sourceMappings, jmeterSourceMapping(sourceFileName, child.Element, child.Element.Name, fmt.Sprintf("actions[%d]", actionIndex), jmeterElementLocation(child.Element), "controller", "review_only", "JMeter LoopController dynamic count was omitted and its children were flattened as one review iteration."))
				if len(child.Children) > 0 {
					walkThreadGroup(child, ctx, script, opts, result, unsupported, variableNames, csvNames, diagnostics, sourceFileName, sourceMappings)
				}
			}
			continue
		case "IfController":
			condition := prop(child.Element, "IfController.condition")
			if cond, ok := simpleJMeterCondition(condition); ok {
				steps, childMappings := collectJMeterChildActions(child, ctx, script, opts, result, unsupported, variableNames, csvNames, diagnostics, sourceFileName)
				actionIndex := len(script.Actions)
				script.Actions = append(script.Actions, dsl.Action{
					Name:    strings.TrimSpace(convertutil.FirstNonEmpty(attrOr(child.Element, "testname", ""), "If")),
					Type:    "control_if",
					Control: &dsl.ControlFlow{Condition: &cond, Steps: steps},
					Metadata: map[string]any{
						"source":             "jmeter",
						"source_type":        "IfController",
						"source_condition":   condition,
						"condition_original": condition,
					},
				})
				*sourceMappings = append(*sourceMappings, rebaseJMeterChildMappings(childMappings, func(index int) string {
					return fmt.Sprintf("actions[%d].control.steps[%d]", actionIndex, index)
				})...)
				*sourceMappings = append(*sourceMappings, jmeterSourceMapping(sourceFileName, child.Element, child.Element.Name, fmt.Sprintf("actions[%d]", actionIndex), jmeterElementLocation(child.Element), "controller", "converted", "JMeter IfController was mapped to control_if."))
			} else {
				diagnostics.Add(diag.Warning, "JMeter IfController", jmeterElementLocation(child.Element), "conditional execution could not be translated safely; the condition was omitted and children were flattened into a blocked draft")
				actionIndex := appendJMeterSourceReviewPlaceholder(script, child.Element.Name, jmeterElementLocation(child.Element), sourceFileName, "flattened_dynamic_condition")
				*sourceMappings = append(*sourceMappings, jmeterSourceMapping(sourceFileName, child.Element, child.Element.Name, fmt.Sprintf("actions[%d]", actionIndex), jmeterElementLocation(child.Element), "controller", "review_only", "JMeter IfController condition was omitted and its children were flattened for review."))
				if len(child.Children) > 0 {
					walkThreadGroup(child, ctx, script, opts, result, unsupported, variableNames, csvNames, diagnostics, sourceFileName, sourceMappings)
				}
			}
			continue
		case "WhileController":
			condition := prop(child.Element, "WhileController.condition")
			if cond, ok := simpleJMeterCondition(condition); ok {
				steps, childMappings := collectJMeterChildActions(child, ctx, script, opts, result, unsupported, variableNames, csvNames, diagnostics, sourceFileName)
				actionIndex := len(script.Actions)
				script.Actions = append(script.Actions, dsl.Action{
					Name: strings.TrimSpace(convertutil.FirstNonEmpty(attrOr(child.Element, "testname", ""), "While")),
					Type: "control_loop",
					Control: &dsl.ControlFlow{
						Condition: &cond,
						Steps:     steps,
						// JMeter while loops have no intrinsic bound; cap the
						// converted loop so a stale condition cannot hang VUsers.
						MaxIterations: jmeterWhileLoopSafetyCap,
					},
					Metadata: map[string]any{
						"source":             "jmeter",
						"source_type":        "WhileController",
						"source_condition":   condition,
						"condition_original": condition,
					},
				})
				*sourceMappings = append(*sourceMappings, rebaseJMeterChildMappings(childMappings, func(index int) string {
					return fmt.Sprintf("actions[%d].control.steps[%d]", actionIndex, index)
				})...)
				diagnostics.Add(diag.Info, "JMeter WhileController", jmeterElementLocation(child.Element), fmt.Sprintf("while loop was mapped to a condition-driven control_loop with a %d-iteration safety cap", jmeterWhileLoopSafetyCap))
				*sourceMappings = append(*sourceMappings, jmeterSourceMapping(sourceFileName, child.Element, child.Element.Name, fmt.Sprintf("actions[%d]", actionIndex), jmeterElementLocation(child.Element), "controller", "converted", "JMeter WhileController was mapped to a condition-driven control_loop."))
				continue
			}
			diagnostics.Add(diag.Warning, "JMeter WhileController", jmeterElementLocation(child.Element), "while condition could not be translated safely; the condition was omitted and children were flattened into a blocked draft")
			actionIndex := appendJMeterSourceReviewPlaceholder(script, child.Element.Name, jmeterElementLocation(child.Element), sourceFileName, "flattened_dynamic_condition")
			*sourceMappings = append(*sourceMappings, jmeterSourceMapping(sourceFileName, child.Element, child.Element.Name, fmt.Sprintf("actions[%d]", actionIndex), jmeterElementLocation(child.Element), "controller", "review_only", "JMeter WhileController condition was omitted and its children were flattened for review."))
		case "ForeachController", "ForEachController", "InterleaveControl", "RandomController", "ThroughputController":
			diagnostics.Add(diag.Warning, "JMeter "+child.Element.Name, jmeterElementLocation(child.Element), "controller logic was flattened; child requests are imported in source order without original conditions or transaction semantics")
			actionIndex := appendJMeterSourceReviewPlaceholder(script, child.Element.Name, jmeterElementLocation(child.Element), sourceFileName, "flattened_controller_behavior")
			*sourceMappings = append(*sourceMappings, jmeterSourceMapping(sourceFileName, child.Element, child.Element.Name, fmt.Sprintf("actions[%d]", actionIndex), jmeterElementLocation(child.Element), "controller", "review_only", "JMeter controller logic was omitted; child requests are imported in source order for review."))
		case "DebugSampler":
			diagnostics.Add(diag.Info, "JMeter DebugSampler", jmeterElementLocation(child.Element), "DebugSampler was preserved as diagnostic metadata and does not block executable HTTP import")
			*sourceMappings = append(*sourceMappings, jmeterSourceMapping(sourceFileName, child.Element, child.Element.Name, "", jmeterElementLocation(child.Element), "diagnostic", "ignored", "JMeter DebugSampler does not generate an executable APEX Load action."))
		case "JSR223Sampler", "BeanShellSampler", "BSFSampler":
			handleJMeterScriptSampler(child, script, result, diagnostics, sourceFileName, sourceMappings)
			continue
		case "JDBCSampler":
			actionStart := len(script.Actions)
			handleJMeterJDBCSampler(child, ctx, script, result, diagnostics, sourceFileName, sourceMappings)
			applyJMeterNativeSamplerTiming(child, appendedJMeterSamplerAction(script, actionStart), ctx, result, diagnostics)
			continue
		case "FTPSampler", "TCPSampler":
			actionStart := len(script.Actions)
			handleJMeterNetworkSampler(child, ctx, script, result, diagnostics, sourceFileName, sourceMappings)
			applyJMeterNativeSamplerTiming(child, appendedJMeterSamplerAction(script, actionStart), ctx, result, diagnostics)
			continue
		case "JMSSampler", "JMSPublisher", "JMSSubscriber", "PublisherSampler", "SubscriberSampler":
			handleJMeterJMSSampler(child, script, result, diagnostics, sourceFileName, sourceMappings)
			// JMS remains review-only until a provider is selected, but it is still
			// the positional target of a preceding TestAction. Consume that pause so
			// it cannot leak to a later executable sampler.
			applyJMeterNativeSamplerTiming(child, nil, ctx, result, diagnostics)
			continue
		case "hashTree":
		default:
			if name := strings.TrimSpace(child.Element.Name); name != "" {
				if isJMeterListenerElement(name) {
					diagnostics.Add(diag.Info, "JMeter "+name, jmeterElementLocation(child.Element), "listener is reporting-only and does not affect replay; preserved as metadata")
					*sourceMappings = append(*sourceMappings, jmeterSourceMapping(sourceFileName, child.Element, child.Element.Name, "", jmeterElementLocation(child.Element), "diagnostic", "ignored", "JMeter listener is reporting-only and was preserved as metadata."))
				} else {
					unsupported[child.Element.Name] = struct{}{}
					diagnoseJMeterElement(child.Element, diagnostics)
					targetPath := ""
					if isJMeterSamplerElement(child.Element.Name) {
						index := appendJMeterSourceReviewPlaceholder(script, child.Element.Name, jmeterElementLocation(child.Element), sourceFileName, "unsupported_jmeter_sampler")
						targetPath = fmt.Sprintf("actions[%d]", index)
					}
					*sourceMappings = append(*sourceMappings, jmeterSourceMapping(sourceFileName, child.Element, child.Element.Name, targetPath, jmeterElementLocation(child.Element), "unsupported", "review_only", "JMeter element was retained for review; no executable equivalent was generated."))
				}
			}
		}
		if len(child.Children) > 0 && child.Element.Name != "HTTPSamplerProxy" {
			walkThreadGroup(child, ctx, script, opts, result, unsupported, variableNames, csvNames, diagnostics, sourceFileName, sourceMappings)
		}
	}
}

// applyJMeterScopeConfig applies one in-scope config element to a thread
// group's script. An ancestor-scope element is applied once per thread group
// it covers; countStats is true only for the first, so plan statistics count
// the element once. Diagnostics are reported on every application, never
// under countStats: the collector lists a repeat once but credits it to each
// group's window, so the warning reaches every script the element covers
// (see ConvertResult.ScriptWarnings).
func applyJMeterScopeConfig(
	config *treeNode,
	ctx *convertContext,
	script *dsl.Script,
	opts ConvertOptions,
	result *ConvertResult,
	variableNames map[string]struct{},
	csvNames map[string]struct{},
	diagnostics *diag.Collector,
	sourceFileName string,
	countStats bool,
) bool {
	if config == nil || config.Element == nil || ctx == nil || script == nil || result == nil {
		return false
	}
	element := config.Element
	switch element.Name {
	case "ConfigTestElement":
		applyHTTPDefaults(element, ctx)
	case "HeaderManager":
		headers := parseHeaders(element)
		ctx.headers = overlayJMeterHeaders(ctx.headers, headers)
		if countStats {
			result.Stats.Headers += len(headers)
		}
	case "CookieManager":
		enabled := true
		script.Config.HTTP.CookiesEnabled = &enabled
		setJMeterRuntimeParity(script, "cookieManager", "executed")
	case "CacheManager":
		applyJMeterCacheManager(element, script)
	case "AuthManager":
		auths := parseAuthManager(element, diagnostics)
		resolution := ctx.variableScope.resolve(diagnostics)
		provenVariables := jmeterProvenVariables(ctx)
		for index := range auths {
			auths[index].URL, _ = resolution.expandRuntimeValue(auths[index].URL, provenVariables)
		}
		ctx.auths = append(ctx.auths, auths...)
		for _, auth := range auths {
			if auth.URL == "" && !ctx.defaultAuthSeen {
				ctx.defaultAuthSeen = true
				if auth.Config.Type != "" &&
					authCapabilityFromJMeterMechanism(auth.Mechanism).Support == httpprotocol.AuthExecutable {
					script.Config.HTTP.Auth = auth.Config
				}
			}
		}
	case "Arguments":
		vars := parseArguments(element)
		ctx.variableScope = ctx.variableScope.withDefinitions(vars, credentialpolicy.SourceRef{
			Format:  "jmeter",
			Path:    sourceFileName,
			Pointer: jmeterElementLocation(element),
		}, diagnostics)
		for name := range vars {
			variableNames[name] = struct{}{}
			if countStats {
				result.Stats.Variables++
			}
		}
	case "CSVDataSet":
		source := parseCSVDataSet(element, opts.SidecarFiles)
		if source.Name != "" {
			ctx.csvSources = append(ctx.csvSources, source)
			csvNames[source.Name] = struct{}{}
			if countStats {
				result.Stats.CSVSources++
			}
		}
		if shareMode := strings.TrimSpace(prop(element, "shareMode")); shareMode != "" &&
			!strings.EqualFold(shareMode, "shareMode.all") && !strings.EqualFold(shareMode, "all") {
			diagnostics.Add(diag.Warning, "JMeter CSVDataSet", jmeterElementLocation(element), "CSV shareMode has no equivalent and requires review")
		}
		// stopThread only affects what happens after a finite CSV reaches EOF. With
		// recycling enabled EOF is never reached, so stopThread=true alone is not a
		// semantic gap and must not gate an otherwise runnable plan.
		if strings.EqualFold(strings.TrimSpace(prop(element, "recycle")), "false") {
			setJMeterRuntimeParity(script, "csvDataSet.eof", "review_required")
			diagnostics.Add(diag.Blocker, "JMeter CSVDataSet", jmeterElementLocation(element), "recycle=false EOF behavior (including the configured stopThread disposition) has no exact APEX data-source equivalent; execution is review-gated")
			if !hasJMeterReviewReason(script.Actions, "unsupported_csv_eof_semantics") {
				appendJMeterSourceReviewPlaceholder(script, "CSVDataSet EOF behavior", jmeterElementLocation(element), sourceFileName, "unsupported_csv_eof_semantics")
			}
		}
	case "ResponseAssertion":
		assertions := parseResponseAssertions(element, diagnostics)
		ctx.assertions = append(ctx.assertions, assertions...)
		if countStats {
			result.Stats.Assertions += len(assertions)
		}
	case "JDBCDataSource":
		if cfg, credentialRetained, ok := parseJMeterJDBCConnection(element); ok {
			credentialUnavailable, projectionErr := projectJMeterJDBCUnavailableCredential(
				cfg,
				element,
				ctx,
				sourceFileName,
				script.Name,
			)
			if projectionErr != nil {
				if ctx.importErr != nil && *ctx.importErr == nil {
					*ctx.importErr = projectionErr
				}
				return true
			}
			ctx.databaseConfig = cfg
			// Keep the complete authored JDBC source record even when every
			// property could be projected into the native DSN. Some JDBC driver
			// properties have no portable database/sql equivalent; retaining the
			// exact source lets an operator repair the already-gated adapter without
			// re-importing or re-entering a password.
			preserveJMeterJDBCSource(script, element)
			// The source driver is preserved, but the build links only postgres
			// and sqlite; say so now rather than leaving the run to fail at start.
			if driver := strings.TrimSpace(cfg.Driver); driver != "" && !dsl.DatabaseDriverInBuild(driver) {
				diagnostics.Add(diag.Warning, "JMeter JDBCDataSource", jmeterElementLocation(element), dsl.UnsupportedDatabaseDriverMessage(driver)+" before replay")
			}
			if credentialUnavailable {
				diagnostics.Add(diag.Blocker, "JMeter JDBCDataSource", jmeterElementLocation(element), "the JDBC source is missing a database connection URL; configure the generated database connection-string secret before replay")
			} else if credentialRetained {
				diagnostics.Add(diag.Warning, "JMeter JDBCDataSource", jmeterElementLocation(element), "database credentials were retained in the imported connection; review the connection settings before replay")
			}
		}
	default:
		return false
	}
	return true
}

func isJMeterDirectScopeConfig(name string) bool {
	switch name {
	case "ConfigTestElement", "HeaderManager", "CookieManager", "CacheManager", "AuthManager", "Arguments", "CSVDataSet", "ResponseAssertion", "JDBCDataSource":
		return true
	default:
		return false
	}
}

func jmeterDirectScopeConfigs(node *treeNode) []*treeNode {
	if node == nil {
		return nil
	}
	configs := make([]*treeNode, 0)
	for _, child := range node.Children {
		if child == nil || child.Element == nil || !jmeterElementEnabled(child.Element) ||
			!isJMeterDirectScopeConfig(child.Element.Name) {
			continue
		}
		configs = append(configs, child)
	}
	return configs
}

func jmeterAncestorScopeConfigs(nodes []*treeNode, target *treeNode) ([]*treeNode, bool) {
	for _, node := range nodes {
		if node == nil || node.Element == nil || !jmeterElementEnabled(node.Element) {
			continue
		}
		if node == target {
			return nil, true
		}
		childConfigs, found := jmeterAncestorScopeConfigs(node.Children, target)
		if !found {
			continue
		}
		return append(jmeterDirectScopeConfigs(node), childConfigs...), true
	}
	return nil, false
}

func jmeterDirectScopeTimerMs(node *treeNode) int {
	if node == nil {
		return 0
	}
	total := 0
	for _, child := range node.Children {
		if child == nil || child.Element == nil || !jmeterElementEnabled(child.Element) {
			continue
		}
		switch child.Element.Name {
		case "ConstantTimer", "UniformRandomTimer", "GaussianRandomTimer", "PoissonRandomTimer", "ConstantThroughputTimer", "PreciseThroughputTimer":
			if delayMs := parseTimerMs(child.Element, child.Element.Name); delayMs > 0 {
				total += delayMs
			}
		}
	}
	return total
}

func jmeterAncestorScopeTimers(nodes []*treeNode, target *treeNode) ([]*treeNode, bool) {
	for _, node := range nodes {
		if node == nil || node.Element == nil || !jmeterElementEnabled(node.Element) {
			continue
		}
		if node == target {
			return nil, true
		}
		childTimers, found := jmeterAncestorScopeTimers(node.Children, target)
		if !found {
			continue
		}
		return append(jmeterDirectScopeTimers(node), childTimers...), true
	}
	return nil, false
}

func jmeterDirectScopeTimers(node *treeNode) []*treeNode {
	if node == nil {
		return nil
	}
	var timers []*treeNode
	for _, child := range node.Children {
		if child == nil || child.Element == nil || !jmeterElementEnabled(child.Element) {
			continue
		}
		switch child.Element.Name {
		case "ConstantTimer", "UniformRandomTimer", "GaussianRandomTimer", "PoissonRandomTimer", "ConstantThroughputTimer", "PreciseThroughputTimer":
			timers = append(timers, child)
		}
	}
	return timers
}

func collectJMeterChildActions(node *treeNode, ctx *convertContext, parentScript *dsl.Script, opts ConvertOptions, result *ConvertResult, unsupported map[string]struct{}, variableNames map[string]struct{}, csvNames map[string]struct{}, diagnostics *diag.Collector, sourceFileName string) ([]dsl.Action, []sourceview.Mapping) {
	if node == nil || len(node.Children) == 0 {
		return nil, nil
	}
	next := *ctx
	next.csvSources = append([]dsl.DataSource(nil), ctx.csvSources...)
	next.provenVariables = jmeterProvenVariables(ctx)
	tempScript := &dsl.Script{Name: parentScript.Name, Protocol: parentScript.Protocol, Metadata: parentScript.Metadata, Config: dsl.ScriptConfig{HTTP: dsl.HTTPConfig{DefaultHeaders: map[string]string{}}}}
	if parentScript.Protocol == "kafka" || parentScript.Protocol == "eventhubs" || parentScript.Config.JMeter != nil {
		tempScript.Config = parentScript.Config
		tempScript.Parameters = append([]dsl.Parameter(nil), parentScript.Parameters...)
	}
	var tempMappings []sourceview.Mapping
	walkThreadGroup(node, &next, tempScript, opts, result, unsupported, variableNames, csvNames, diagnostics, sourceFileName, &tempMappings)
	if tempScript.Config.JMeter != nil {
		parentScript.Config.JMeter = tempScript.Config.JMeter
		parentScript.Config.Kafka = tempScript.Config.Kafka
		parentScript.Config.EventHubs = tempScript.Config.EventHubs
		parentScript.Config.SamplerSchedules = tempScript.Config.SamplerSchedules
		parentScript.Parameters = tempScript.Parameters
	}
	ctx.oneShotTimerMs = next.oneShotTimerMs
	var csvConflicts []jmeterCSVSourceConflict
	ctx.csvSources, csvConflicts = mergeJMeterCSVSources(ctx.csvSources, next.csvSources)
	applyJMeterCSVSourceConflicts(parentScript, result, diagnostics, sourceFileName, jmeterElementLocation(node.Element), csvConflicts)
	exportOffset := len(parentScript.Config.Results.CSVExports)
	_ = dslwalk.WalkActions(tempScript, func(ref dslwalk.ActionRef) error {
		if indices, ok := ref.Action.Metadata["jmeter_csv_export_indices"].([]int); ok {
			for i := range indices {
				indices[i] += exportOffset
			}
		}
		return nil
	})
	parentScript.Config.Results.CSVExports = append(parentScript.Config.Results.CSVExports, tempScript.Config.Results.CSVExports...)
	for i := range tempMappings {
		var index int
		if _, err := fmt.Sscanf(tempMappings[i].TargetPath, "config.results.csv_exports[%d]", &index); err == nil {
			tempMappings[i].TargetPath = fmt.Sprintf("config.results.csv_exports[%d]", exportOffset+index)
		}
	}
	mergeJMeterRuntimeParity(parentScript, tempScript)
	if len(tempScript.Init) > 0 {
		gateIndex := len(parentScript.Init)
		parentScript.Init = append(parentScript.Init, jmeterNestedOnceReviewGate(node.Element, sourceFileName))
		result.Stats.ReviewRequired++
		start := len(parentScript.Init)
		parentScript.Init = append(parentScript.Init, tempScript.Init...)
		tempMappings = rebaseJMeterInitMappings(tempMappings, func(index int) string {
			return fmt.Sprintf("init[%d]", start+index)
		})
		tempMappings = append(tempMappings, jmeterSourceMapping(
			sourceFileName,
			node.Element,
			"Nested OnceOnlyController",
			fmt.Sprintf("init[%d]", gateIndex),
			jmeterElementLocation(node.Element),
			"controller",
			"review_only",
			"Nested OnceOnlyController actions were hoisted to init behind a durable execution gate because ordering inside repeated control flow cannot be reproduced exactly.",
		))
		setJMeterRuntimeParity(parentScript, "onceOnlyController", "partial")
		diagnostics.Add(diag.Warning, "JMeter nested OnceOnlyController", jmeterElementLocation(node.Element), "nested OnceOnlyController children were preserved in script init because the DSL has no once-per-VUser controller nested inside repeated control flow; review ordering relative to sibling steps")
	}
	return append([]dsl.Action(nil), tempScript.Actions...), tempMappings
}

func jmeterNestedOnceReviewGate(element *xmlNode, sourceFileName string) dsl.Action {
	location := jmeterElementLocation(element)
	action := dsl.Action{
		Name:  "Review nested OnceOnlyController ordering",
		Type:  "review_required",
		Value: "Review the hoisted once-only init actions and their ordering, then remove this gate before replay.",
		Metadata: map[string]any{
			"source":      "jmeter",
			"source_type": "OnceOnlyController",
		},
	}
	importreview.ApplyToAction(&action, []importreview.Finding{{
		Code:       "import_review_required",
		Severity:   diag.Blocker,
		Element:    "JMeter nested OnceOnlyController",
		Detail:     "nested once-only actions were preserved in script init, but their ordering relative to repeated sibling actions cannot be reproduced exactly",
		Location:   location,
		Source:     "jmeter",
		ReasonCode: "nested_once_only_ordering",
		SourceRef:  sourceFileName + "#" + location,
		Resolution: "verify_hoisted_once_only_ordering_and_remove_gate",
		Gate:       importreview.GateExecution,
	}})
	return action
}

type jmeterCSVSourceConflict struct {
	OriginalName string
	RenamedName  string
}

func mergeJMeterCSVSources(destination, additional []dsl.DataSource) ([]dsl.DataSource, []jmeterCSVSourceConflict) {
	out := append([]dsl.DataSource(nil), destination...)
	var conflicts []jmeterCSVSourceConflict
	for _, source := range additional {
		if jmeterCSVSourceExists(out, source) {
			continue
		}
		if !jmeterCSVSourceNameExists(out, source.Name) {
			out = append(out, source)
			continue
		}
		// A nested scope can legally shadow a CSVDataSet with a differently
		// configured source of the same test name. The flat APEX data-source
		// model cannot express that scope. Preserve both records under stable,
		// unique names and review-gate execution instead of silently collapsing
		// the nested source into the outer one.
		originalName := source.Name
		for suffix := 2; ; suffix++ {
			candidate := fmt.Sprintf("%s_scoped_%d", originalName, suffix)
			source.Name = candidate
			if jmeterCSVSourceExists(out, source) {
				break
			}
			if jmeterCSVSourceNameExists(out, candidate) {
				continue
			}
			out = append(out, source)
			conflicts = append(conflicts, jmeterCSVSourceConflict{OriginalName: originalName, RenamedName: candidate})
			break
		}
	}
	return out, conflicts
}

func jmeterCSVSourceNameExists(sources []dsl.DataSource, name string) bool {
	for _, existing := range sources {
		if existing.Name == name {
			return true
		}
	}
	return false
}

func jmeterCSVSourceExists(sources []dsl.DataSource, candidate dsl.DataSource) bool {
	for _, existing := range sources {
		if existing.Name != candidate.Name {
			continue
		}
		if existing.Type == candidate.Type &&
			existing.Path == candidate.Path &&
			existing.InlineData == candidate.InlineData &&
			existing.Encoding == candidate.Encoding &&
			existing.FileName == candidate.FileName &&
			existing.ContentType == candidate.ContentType &&
			existing.StorageRef == candidate.StorageRef &&
			existing.StagedAsset == candidate.StagedAsset &&
			existing.Strategy == candidate.Strategy &&
			existing.Delimiter == candidate.Delimiter &&
			existing.FirstRowHeader == candidate.FirstRowHeader &&
			slices.Equal(existing.Columns, candidate.Columns) {
			return true
		}
	}
	return false
}

func applyJMeterCSVSourceConflicts(script *dsl.Script, result *ConvertResult, diagnostics *diag.Collector, sourceFileName, location string, conflicts []jmeterCSVSourceConflict) {
	if script == nil || len(conflicts) == 0 {
		return
	}
	setJMeterRuntimeParity(script, "csvDataSet.scope", "review_required")
	if hasJMeterReviewReason(script.Actions, "conflicting_csv_data_source_scope") {
		return
	}
	pairs := make([]string, 0, len(conflicts))
	for _, conflict := range conflicts {
		pairs = append(pairs, fmt.Sprintf("%q as %q", conflict.OriginalName, conflict.RenamedName))
	}
	diagnostics.Add(diag.Blocker, "JMeter CSVDataSet scoped name conflict", location, "nested CSVDataSet definitions with the same name have different runtime semantics; preserved "+strings.Join(pairs, ", ")+" but the flat data-source model cannot reproduce JMeter scope")
	appendJMeterSourceReviewPlaceholder(script, "CSVDataSet scoped name conflict", location, sourceFileName, "conflicting_csv_data_source_scope")
	if result != nil {
		result.Stats.ReviewRequired++
	}
}

func rebaseJMeterChildMappings(mappings []sourceview.Mapping, target func(int) string) []sourceview.Mapping {
	return rebaseJMeterSectionMappings(mappings, "actions[", target)
}

func rebaseJMeterInitMappings(mappings []sourceview.Mapping, target func(int) string) []sourceview.Mapping {
	return rebaseJMeterSectionMappings(mappings, "init[", target)
}

func rebaseJMeterSectionMappings(mappings []sourceview.Mapping, prefix string, target func(int) string) []sourceview.Mapping {
	rebased := append([]sourceview.Mapping(nil), mappings...)
	for index := range rebased {
		path := rebased[index].TargetPath
		if !strings.HasPrefix(path, prefix) {
			continue
		}
		end := strings.IndexByte(path, ']')
		if end < len(prefix) {
			continue
		}
		actionIndex, err := strconv.Atoi(path[len(prefix):end])
		if err != nil {
			continue
		}
		rebased[index].TargetPath = target(actionIndex) + path[end+1:]
	}
	return rebased
}

func hasJMeterReviewReason(actions []dsl.Action, reason string) bool {
	for _, action := range actions {
		if action.Metadata == nil {
			continue
		}
		if review, ok := action.Metadata["import_review"].(map[string]any); ok {
			if review["reason_code"] == reason {
				return true
			}
			switch reasons := review["reason_codes"].(type) {
			case []string:
				if slices.Contains(reasons, reason) {
					return true
				}
			case []any:
				for _, value := range reasons {
					if value == reason {
						return true
					}
				}
			}
		}
	}
	return false
}

func setJMeterRuntimeParity(script *dsl.Script, key string, status string) {
	if script == nil || strings.TrimSpace(key) == "" || strings.TrimSpace(status) == "" {
		return
	}
	if script.Metadata == nil {
		script.Metadata = &dsl.ScriptMetadata{}
	}
	if script.Metadata.Import == nil {
		script.Metadata.Import = &dsl.ImportMetadata{Source: "jmeter", Preserved: map[string]any{}}
	}
	if script.Metadata.Import.Preserved == nil {
		script.Metadata.Import.Preserved = map[string]any{}
	}
	parity, ok := script.Metadata.Import.Preserved["runtime_parity"].(map[string]string)
	if !ok {
		parity = map[string]string{}
	}
	parity[key] = status
	script.Metadata.Import.Preserved["runtime_parity"] = parity
}

func mergeJMeterRuntimeParity(parent *dsl.Script, child *dsl.Script) {
	if parent == nil || child == nil || child.Metadata == nil || child.Metadata.Import == nil || child.Metadata.Import.Preserved == nil {
		return
	}
	switch parity := child.Metadata.Import.Preserved["runtime_parity"].(type) {
	case map[string]string:
		for key, status := range parity {
			setJMeterRuntimeParity(parent, key, status)
		}
	case map[string]any:
		for key, status := range parity {
			if text, ok := status.(string); ok {
				setJMeterRuntimeParity(parent, key, text)
			}
		}
	}
}

func simpleJMeterCondition(raw string) (dsl.Condition, bool) {
	condition := strings.TrimSpace(raw)
	if condition == "" {
		return dsl.Condition{}, false
	}
	if match := regexp.MustCompile(`^\$\{([A-Za-z_][A-Za-z0-9_]*)\}$`).FindStringSubmatch(condition); len(match) == 2 {
		return dsl.Condition{Left: "{{var." + match[1] + "}}", Op: "exists"}, true
	}
	if match := regexp.MustCompile(`^\$\{([A-Za-z_][A-Za-z0-9_]*)\}\s*={2}\s*(.+)$`).FindStringSubmatch(condition); len(match) == 3 {
		return dsl.Condition{Left: "{{var." + match[1] + "}}", Op: "eq", Right: strings.Trim(strings.TrimSpace(match[2]), `"'`)}, true
	}
	if match := regexp.MustCompile(`^\$\{([A-Za-z_][A-Za-z0-9_]*)\}\s*!=\s*(.+)$`).FindStringSubmatch(condition); len(match) == 3 {
		return dsl.Condition{Left: "{{var." + match[1] + "}}", Op: "ne", Right: strings.Trim(strings.TrimSpace(match[2]), `"'`)}, true
	}
	return dsl.Condition{}, false
}

// jmeterWhileLoopSafetyCap bounds converted WhileController loops: JMeter
// whiles are unbounded, but a replayed loop whose exit condition never fires
// must not hang a VUser.
const jmeterWhileLoopSafetyCap = 100

// jmeterSamplerScope collects the HeaderManager, timer and ResponseAssertion
// entries nested beneath one sampler. In JMeter such an element placed inside a
// sampler's hashTree applies to that sampler only, unlike a thread-group-level
// element which applies to every sampler beneath it. Nested controllers are not
// descended into: their samplers are converted separately and would inherit the
// wrong scope. Disabled children are skipped so an element JMeter would never
// run cannot alter the imported request.
func jmeterSamplerScope(sampler *treeNode, diagnostics *diag.Collector) (dsl.HeaderList, int, int, []dsl.Assertion) {
	if sampler == nil {
		return nil, 0, 0, nil
	}
	var headers dsl.HeaderList
	timerMs, timerCount := jmeterSamplerTimerScope(sampler, diagnostics)
	var assertions []dsl.Assertion
	for _, child := range sampler.Children {
		if child == nil || child.Element == nil || !jmeterElementEnabled(child.Element) {
			continue
		}
		switch child.Element.Name {
		case "HeaderManager":
			headers = append(headers, parseHeaders(child.Element)...)
		case "ResponseAssertion":
			assertions = append(assertions, parseResponseAssertions(child.Element, diagnostics)...)
		}
	}
	return headers, timerMs, timerCount, assertions
}

func jmeterSamplerTimerScope(sampler *treeNode, diagnostics *diag.Collector) (int, int) {
	if sampler == nil {
		return 0, 0
	}
	var timerMs int
	var timerCount int
	for _, child := range sampler.Children {
		if child == nil || child.Element == nil || !jmeterElementEnabled(child.Element) {
			continue
		}
		switch child.Element.Name {
		case "ConstantTimer", "UniformRandomTimer", "GaussianRandomTimer", "PoissonRandomTimer", "ConstantThroughputTimer", "PreciseThroughputTimer":
			if delayMs := parseTimerMs(child.Element, child.Element.Name); delayMs > 0 {
				timerMs += delayMs
			}
			timerCount++
			if diagnostics != nil && isThroughputTimer(child.Element.Name) {
				diagnostics.Add(diag.Info, "JMeter "+child.Element.Name, jmeterElementLocation(child.Element), "throughput timer was approximated as fixed think time")
			}
		}
	}
	return timerMs, timerCount
}

func appendedJMeterSamplerAction(script *dsl.Script, actionStart int) *dsl.Action {
	if script == nil || actionStart < 0 || len(script.Actions) != actionStart+1 {
		return nil
	}
	return &script.Actions[actionStart]
}

func applyJMeterNativeSamplerTiming(sampler *treeNode, action *dsl.Action, ctx *convertContext, result *ConvertResult, diagnostics *diag.Collector) {
	scopedTimerMs, scopedTimerCount := jmeterSamplerTimerScope(sampler, diagnostics)
	if result != nil {
		result.Stats.Timers += scopedTimerCount
	}
	if ctx == nil {
		return
	}
	if action != nil {
		totalTimerMs := ctx.timerMs + ctx.oneShotTimerMs + scopedTimerMs
		if totalTimerMs > 0 {
			action.ThinkTime = dsl.ThinkTimeConfig{Type: "fixed", MeanMs: float64(totalTimerMs)}
			action.ThinkTimeAfter = true
		}
	}
	ctx.oneShotTimerMs = 0
}

func overlayJMeterHeaders(inherited, local dsl.HeaderList) dsl.HeaderList {
	if len(local) == 0 {
		return append(dsl.HeaderList(nil), inherited...)
	}
	localNames := make(map[string]struct{}, len(local))
	for _, header := range local {
		localNames[strings.ToLower(strings.TrimSpace(header.Name))] = struct{}{}
	}
	result := make(dsl.HeaderList, 0, len(inherited)+len(local))
	for _, header := range inherited {
		if _, shadowed := localNames[strings.ToLower(strings.TrimSpace(header.Name))]; !shadowed {
			result = append(result, header)
		}
	}
	// Keep every occurrence from the winning manager. Repeated header fields can
	// be wire-significant; only entries inherited from an outer scope are
	// shadowed.
	result = append(result, local...)
	return result
}

func jmeterElementEnabled(element *xmlNode) bool {
	if element == nil {
		return false
	}
	return !strings.EqualFold(strings.TrimSpace(element.Attrs["enabled"]), "false")
}

// Accounting reports this conversion's completeness in the terms every importer
// shares. See convertresult.Accounting.
func (result *ConvertResult) Accounting() convertresult.Accounting {
	if result == nil {
		return convertresult.Accounting{}
	}
	return convertresult.New(
		result.Stats.TotalSamplers,
		result.Stats.ConvertedActions,
		result.Stats.SkippedSamplers,
		result.SourceReview.ReviewOnlyActionCount(),
	)
}

// jmeterSourceDocument names the test plan a re-import matches: its own name,
// unless that is a default such as JMeter's "Test Plan", which unrelated
// plans share; then the file name, which is not a declared identity.
func jmeterSourceDocument(plans []*treeNode, fileName string) (string, bool) {
	for _, plan := range plans {
		if plan == nil || plan.Element == nil {
			continue
		}
		name := strings.TrimSpace(attrOr(plan.Element, "testname", ""))
		if name != "" && !dsl.GenericImportSourceName(name) {
			return name, true
		}
	}
	return strings.TrimSpace(fileName), false
}
