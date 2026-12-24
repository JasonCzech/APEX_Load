package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/protocol"
	"github.com/jasonczech/apexload/pkg/storage"
)

// storedTestGroup extends the public group snapshot with the exact compiled
// runtime inputs that are otherwise process-private. Persisting these fields in
// the existing groups_json column makes a queued/scheduled run restart-safe:
// object-ref resolution, data-pool snapshots, runtime overrides, and effective
// redaction policy must not disappear when a different controller materializes
// the run. Older rows decode with nil RuntimeScript and are rebuilt from their
// current durable script as a compatibility fallback.
type storedTestGroup struct {
	BrowserAuthoredDefinition protocol.BrowserAuthoredDefinition `json:"browser_authored_definition,omitzero"`
	TestGroup
	ParameterOverrides map[string]dsl.ParameterPatch `json:"parameter_overrides,omitempty"`
	RuntimeScript      *dsl.Script                   `json:"runtime_script,omitempty"`
	BaseScript         *dsl.Script                   `json:"base_script,omitempty"`
	ScriptRuntime      *groupScriptRuntime           `json:"script_runtime,omitempty"`
	SharedDataSources  []dsl.DataSource              `json:"shared_data_sources,omitempty"`
	RedactionRules     []engine.RedactionRule        `json:"redaction_rules,omitempty"`
	// LiteralRuntimeIdentities persists TestGroup.literalRuntimeIdentities.
	LiteralRuntimeIdentities bool `json:"literal_runtime_identities,omitempty"`
	// EarlyEnd persists TestGroup.earlyEnd, in nanoseconds.
	EarlyEnd time.Duration `json:"early_end,omitempty"`
}

func encodeStoredGroups(groups []TestGroup) any {
	if len(groups) == 0 {
		return []storedTestGroup{}
	}
	stored := make([]storedTestGroup, 0, len(groups))
	for _, group := range groups {
		entry := storedTestGroup{
			TestGroup:                 group,
			BrowserAuthoredDefinition: group.browserAuthoredDefinition,
			ParameterOverrides:        dsl.CloneParameterPatches(group.ParameterOverrides),
			RuntimeScript:             cloneScriptForStoredGroup(group.script),
			BaseScript:                cloneScriptForStoredGroup(group.baseScript),
			ScriptRuntime:             cloneGroupScriptRuntime(group.scriptRuntime),
			SharedDataSources:         cloneDataSources(group.sharedDataSources),
			RedactionRules:            cloneRedactionRules(group.redactionRules),
			LiteralRuntimeIdentities:  group.literalRuntimeIdentities,
			EarlyEnd:                  group.earlyEnd,
		}
		stored = append(stored, entry)
	}
	return stored
}

func cloneScriptForStoredGroup(script *dsl.Script) *dsl.Script {
	if script == nil {
		return nil
	}
	payload, err := json.Marshal(script)
	if err != nil {
		return nil
	}
	var cloned dsl.Script
	if err := json.Unmarshal(payload, &cloned); err != nil {
		return nil
	}
	return &cloned
}

func decodeStoredGroups(value any) []TestGroup {
	if value == nil {
		return nil
	}
	data, err := json.Marshal(value)
	if err != nil {
		return nil
	}
	var stored []storedTestGroup
	if err := json.Unmarshal(data, &stored); err != nil {
		return nil
	}
	groups := make([]TestGroup, 0, len(stored))
	for _, entry := range stored {
		group := entry.TestGroup
		group.browserAuthoredDefinition = entry.BrowserAuthoredDefinition
		group.ParameterOverrides = dsl.CloneParameterPatches(entry.ParameterOverrides)
		group.script = cloneScriptForStoredGroup(entry.RuntimeScript)
		group.baseScript = cloneScriptForStoredGroup(entry.BaseScript)
		group.scriptRuntime = cloneGroupScriptRuntime(entry.ScriptRuntime)
		group.sharedDataSources = cloneDataSources(entry.SharedDataSources)
		group.redactionRules = cloneRedactionRules(entry.RedactionRules)
		group.literalRuntimeIdentities = entry.LiteralRuntimeIdentities
		group.earlyEnd = entry.EarlyEnd
		groups = append(groups, group)
	}
	return groups
}

// runtimeSettingsForStorage boxes a runtime override into the storage layer's
// `any` field, returning a true nil interface (not a typed-nil pointer) when there
// is no override — so it marshals to JSON null and decodes back to nil rather than
// an empty &RuntimeSettingsOverride{}.
func runtimeSettingsForStorage(rs *RuntimeSettingsOverride) any {
	if rs == nil {
		return nil
	}
	return rs
}

// storedRuntimeSettingsForRewrite boxes rs for storage like
// runtimeSettingsForStorage, except that a record whose stored row this build
// cannot use (unreadable holds that row as stored) keeps the row as stored
// while the rewrite leaves it alone: rs is nil (the row could not be decoded,
// or the write sent none), or rs is still exactly what the row decodes to (it
// names an override path this build does not know, whose values decoding
// dropped). Rewriting the record for another reason must not replace the row
// with null or with this build's reading of it.
func storedRuntimeSettingsForRewrite(rs *RuntimeSettingsOverride, unreadable json.RawMessage) any {
	if len(unreadable) > 0 && (rs == nil || runtimeSettingsDecodeTo(unreadable, rs)) {
		return append(json.RawMessage(nil), unreadable...)
	}
	return runtimeSettingsForStorage(rs)
}

// runtimeSettingsDecodeTo reports whether the stored row decodes to rs.
func runtimeSettingsDecodeTo(row json.RawMessage, rs *RuntimeSettingsOverride) bool {
	var decoded RuntimeSettingsOverride
	if err := json.Unmarshal(row, &decoded); err != nil {
		return false
	}
	want, err := json.Marshal(&decoded)
	if err != nil {
		return false
	}
	got, err := json.Marshal(rs)
	return err == nil && bytes.Equal(got, want)
}

// unusableStoredRuntimeRow is the row as stored when storedRuntimeSettingsIssue
// found it unusable, so a rewrite can keep it (see
// storedRuntimeSettingsForRewrite); nil for a usable row.
func unusableStoredRuntimeRow(stored any, unreadable json.RawMessage, issue string) json.RawMessage {
	if issue == "" {
		return nil
	}
	if len(unreadable) > 0 {
		return unreadable
	}
	encoded, err := json.Marshal(stored)
	if err != nil {
		return nil
	}
	return encoded
}

// decodeStoredRuntimeSettings reads a stored runtime settings row, treating a
// row it cannot read as no override. Load paths use
// decodeStoredRuntimeSettingsChecked so such a row is reported, not dropped.
func decodeStoredRuntimeSettings(value any) *RuntimeSettingsOverride {
	settings, _, _ := decodeStoredRuntimeSettingsChecked(value)
	return settings
}

// decodeStoredRuntimeSettingsChecked reads a stored runtime settings row. A
// row this build cannot decode (hand-edited, or written by a build with a
// different field type) returns nil settings, the error, and the row's JSON
// so the caller can report it and keep it on a rewrite.
func decodeStoredRuntimeSettingsChecked(value any) (*RuntimeSettingsOverride, json.RawMessage, error) {
	if value == nil {
		return nil, nil, nil
	}
	if rs, ok := value.(*RuntimeSettingsOverride); ok && rs == nil {
		return nil, nil, nil
	}
	data, err := json.Marshal(value)
	if err != nil {
		return nil, nil, fmt.Errorf("encode stored runtime settings: %w", err)
	}
	var overrides RuntimeSettingsOverride
	if err := json.Unmarshal(data, &overrides); err != nil {
		return nil, json.RawMessage(data), err
	}
	return cloneRuntimeSettings(&overrides), nil, nil
}

// storedScenarioRuntimeSettingsUsable refuses to run or copy from a scenario
// whose stored runtime settings rows this build cannot use, instead of running
// it without them.
func storedScenarioRuntimeSettingsUsable(scenario *StoredScenario) error {
	if scenario == nil || len(scenario.RuntimeSettingsIssues) == 0 {
		return nil
	}
	return fmt.Errorf("scenario %s cannot run: %s; save the scenario's runtime settings again to replace the rows this controller cannot use", scenario.ID, strings.Join(scenario.RuntimeSettingsIssues, "; "))
}

// storedRuntimeRowIssue is storedRuntimeSettingsIssue for one stored row.
func storedRuntimeRowIssue(owner string, stored any) string {
	settings, _, err := decodeStoredRuntimeSettingsChecked(stored)
	return storedRuntimeSettingsIssue(owner, settings, err)
}

// storedRuntimeSettingsIssue describes why a stored runtime settings row
// cannot be used: it could not be decoded, or its override_fields name a path
// this build does not know (a row from a newer build, or a renamed field).
// owner names the row ("scenario", "group[1]"). It returns "" for a usable row.
func storedRuntimeSettingsIssue(owner string, settings *RuntimeSettingsOverride, decodeErr error) string {
	if decodeErr != nil {
		return fmt.Sprintf("%s runtime settings could not be read: %v", owner, decodeErr)
	}
	if settings != nil && len(settings.OverrideFields) > 0 {
		if _, err := normalizeRuntimeOverrideFields(settings.OverrideFields); err != nil {
			return fmt.Sprintf("%s runtime settings: %v", owner, err)
		}
	}
	return ""
}

func decodeStoredELKCapture(value any) *ELKCaptureConfig {
	if value == nil {
		return nil
	}
	if typed, ok := value.(*ELKCaptureConfig); ok {
		return cloneELKCaptureConfig(typed)
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return nil
	}
	var stored storedELKCapture
	if err := json.Unmarshal(encoded, &stored); err != nil || strings.TrimSpace(stored.ConnectionID) == "" {
		return nil
	}
	return &ELKCaptureConfig{ConnectionID: stored.ConnectionID, ConnectionName: stored.ConnectionName, Endpoint: stored.Endpoint,
		IndexPattern: stored.IndexPattern, TimestampField: stored.TimestampField, LevelField: stored.LevelField,
		MessageField: stored.MessageField, TestIDField: stored.TestIDField, TraceIDField: stored.TraceIDField,
		BaseFilter: stored.BaseFilter, ErrorFilter: stored.ErrorFilter, MetricAggregations: append([]storage.ELKMetricAggregation(nil), stored.MetricAggregations...),
		ProjectID: stored.ProjectID, AuthType: stored.AuthType, APIKeySecretName: stored.APIKeySecretName,
		UsernameSecretName: stored.UsernameSecretName, PasswordSecretName: stored.PasswordSecretName}
}

func decodeStoredDynatraceCapture(value any) *DynatraceCaptureConfig {
	if value == nil {
		return nil
	}
	if typed, ok := value.(*DynatraceCaptureConfig); ok {
		return cloneDynatraceCaptureConfig(typed)
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return nil
	}
	var stored storedDynatraceCapture
	if err := json.Unmarshal(encoded, &stored); err != nil || strings.TrimSpace(stored.ConnectionID) == "" {
		return nil
	}
	return &DynatraceCaptureConfig{ConnectionID: stored.ConnectionID, ConnectionName: stored.ConnectionName, ProjectID: stored.ProjectID,
		EnvironmentURL: stored.EnvironmentURL, PlatformURL: stored.PlatformURL, MetricsEnabled: stored.MetricsEnabled,
		ProblemsEnabled: stored.ProblemsEnabled, LogsEnabled: stored.LogsEnabled, EnvironmentTokenSecret: stored.EnvironmentTokenSecret,
		PlatformAuthType: stored.PlatformAuthType, PlatformTokenSecret: stored.PlatformTokenSecret, OAuthClientIDSecret: stored.OAuthClientIDSecret,
		OAuthClientSecretSecret: stored.OAuthClientSecretSecret, OAuthResource: stored.OAuthResource, OAuthScopes: append([]string(nil), stored.OAuthScopes...),
		MetricQueries: append([]storage.DynatraceMetricQuery(nil), stored.MetricQueries...), ProblemSelector: stored.ProblemSelector,
		ProblemEntitySelector: stored.ProblemEntitySelector, LogBaseFilter: stored.LogBaseFilter, LogTestIDField: stored.LogTestIDField,
		LogTimestampField: stored.LogTimestampField, LogStatusField: stored.LogStatusField, LogMessageField: stored.LogMessageField,
		LogTraceIDField: stored.LogTraceIDField, PollIntervalSeconds: stored.PollIntervalSeconds}
}

func goalConfigForStorage(config *GoalConfig) any {
	if config == nil {
		return nil
	}
	return cloneGoalConfig(config)
}

func decodeStoredGoalConfig(value any) *GoalConfig {
	if value == nil {
		return nil
	}
	if config, ok := value.(*GoalConfig); ok && config == nil {
		return nil
	}
	data, err := json.Marshal(value)
	if err != nil {
		return nil
	}
	var config GoalConfig
	if err := json.Unmarshal(data, &config); err != nil {
		return nil
	}
	return cloneGoalConfig(&config)
}

func initialProvenanceForStorage(provenance *RunArchiveProvenance) any {
	if provenance == nil {
		return nil
	}
	masked := maskRunArchiveProvenance(*provenance)
	return &masked
}

func decodeStoredInitialProvenance(value any) *RunArchiveProvenance {
	if value == nil {
		return nil
	}
	if provenance, ok := value.(*RunArchiveProvenance); ok && provenance == nil {
		return nil
	}
	data, err := json.Marshal(value)
	if err != nil {
		return nil
	}
	var provenance RunArchiveProvenance
	if err := json.Unmarshal(data, &provenance); err != nil {
		return nil
	}
	masked := maskRunArchiveProvenance(provenance)
	return &masked
}

func isEmptyQueuedStartAuthorization(authorization *QueuedStartAuthorization) bool {
	return authorization == nil ||
		(authorization.CapacityShortfall == nil &&
			authorization.ScriptShakeout == nil &&
			authorization.ScriptShakeoutPass == nil &&
			authorization.GrantStartOptions == nil &&
			authorization.LastGrantOutcome == nil &&
			strings.TrimSpace(authorization.PendingReason) == "")
}

func startAuthorizationForStorage(authorization *QueuedStartAuthorization) any {
	if isEmptyQueuedStartAuthorization(authorization) {
		return nil
	}
	return cloneQueuedStartAuthorization(authorization)
}

func decodeStoredStartAuthorization(value any) *QueuedStartAuthorization {
	if value == nil {
		return nil
	}
	data, err := json.Marshal(value)
	if err != nil {
		return nil
	}
	var authorization QueuedStartAuthorization
	if err := json.Unmarshal(data, &authorization); err != nil {
		return nil
	}
	if isEmptyQueuedStartAuthorization(&authorization) {
		return nil
	}
	return cloneQueuedStartAuthorization(&authorization)
}

func cloneQueuedStartAuthorization(authorization *QueuedStartAuthorization) *QueuedStartAuthorization {
	if authorization == nil {
		return nil
	}
	cloned := *authorization
	if authorization.CapacityShortfall != nil {
		capacity := *authorization.CapacityShortfall
		cloned.CapacityShortfall = &capacity
	}
	if authorization.ScriptShakeout != nil {
		shakeout := *authorization.ScriptShakeout
		cloned.ScriptShakeout = &shakeout
	}
	if authorization.ScriptShakeoutPass != nil {
		pass := *authorization.ScriptShakeoutPass
		cloned.ScriptShakeoutPass = &pass
	}
	if authorization.GrantStartOptions != nil {
		grantOpts := *authorization.GrantStartOptions
		cloned.GrantStartOptions = &grantOpts
	}
	if authorization.LastGrantOutcome != nil {
		lastOutcome := *authorization.LastGrantOutcome
		lastOutcome.BlockingConflicts = append([]LaunchConflict(nil), authorization.LastGrantOutcome.BlockingConflicts...)
		lastOutcome.CapacityAdvisory = cloneCapacityAdvisory(authorization.LastGrantOutcome.CapacityAdvisory)
		cloned.LastGrantOutcome = &lastOutcome
	}
	return &cloned
}

func decodeStoredExecutionPlanApproval(value any) *RunArchiveExecutionPlanApprovalSnapshot {
	if value == nil {
		return nil
	}
	data, err := json.Marshal(value)
	if err != nil {
		return nil
	}
	var snapshot RunArchiveExecutionPlanApprovalSnapshot
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return nil
	}
	if snapshot.ID == "" && snapshot.PlanID == "" && snapshot.Policy == "" && snapshot.Status == "" {
		return nil
	}
	return cloneRunArchiveExecutionPlanApprovalSnapshot(&snapshot)
}

// generatorAssignmentForStorage boxes a generator assignment into the storage
// layer's `any` field, returning a true nil interface (not a typed-nil pointer)
// when there is no override — mirroring runtimeSettingsForStorage. Without this,
// a nil *GeneratorAssignmentSettings boxed into `any` becomes a non-nil interface
// that decodeStoredGeneratorAssignment would normalize into {Mode:"auto"}, silently
// turning an inheriting group into an explicit-auto (fleet-wide) one.
func generatorAssignmentForStorage(a *GeneratorAssignmentSettings) any {
	if a == nil {
		return nil
	}
	return cloneGeneratorAssignmentSettings(a)
}

func decodeStoredGeneratorAssignment(value any) *GeneratorAssignmentSettings {
	if value == nil {
		return nil
	}
	// Defense in depth against a typed-nil *GeneratorAssignmentSettings boxed into
	// the `any` field (interface is non-nil but the pointer is nil): treat it as
	// "no assignment" rather than marshalling it to JSON null and normalizing the
	// resulting empty struct into {Mode:"auto"}.
	if a, ok := value.(*GeneratorAssignmentSettings); ok && a == nil {
		return nil
	}
	data, err := json.Marshal(value)
	if err != nil {
		return nil
	}
	var assignment GeneratorAssignmentSettings
	if err := json.Unmarshal(data, &assignment); err != nil {
		return nil
	}
	normalized, err := normalizeGeneratorAssignmentSettingsBase(&assignment)
	if err != nil {
		return nil
	}
	return normalized
}
