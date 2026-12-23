package api

import "github.com/jasonczech/apexload/pkg/internal/importreview"

// handlers_import_enterprise_decode — split from handlers_scripts.go (same package, behavior-preserving).

import (
	"encoding/json"
	"fmt"
	"reflect"
	"sort"
	"strings"

	"github.com/jasonczech/apexload/pkg/convert/agentforce"
	"github.com/jasonczech/apexload/pkg/convert/enterprisearchive"
	"github.com/jasonczech/apexload/pkg/convert/mulesoft"
	"github.com/jasonczech/apexload/pkg/convert/salesforce"
	"github.com/jasonczech/apexload/pkg/convert/trueclient"
)

var fidelityReportValue = importreview.FidelityReportValue

func salesforceReviewValue(value any) *salesforce.Review {
	if value == nil {
		return nil
	}
	if review, ok := value.(*salesforce.Review); ok {
		return review
	}
	data, err := json.Marshal(value)
	if err != nil {
		return nil
	}
	var review salesforce.Review
	if err := json.Unmarshal(data, &review); err != nil {
		return nil
	}
	return &review
}

func agentforceReviewValue(value any) *agentforce.Review {
	if value == nil {
		return nil
	}
	if review, ok := value.(*agentforce.Review); ok {
		return review
	}
	data, err := json.Marshal(value)
	if err != nil {
		return nil
	}
	var review agentforce.Review
	if err := json.Unmarshal(data, &review); err != nil {
		return nil
	}
	return &review
}

func mulesoftReviewValue(value any) *mulesoft.Review {
	if value == nil {
		return nil
	}
	if review, ok := value.(*mulesoft.Review); ok {
		return review
	}
	data, err := json.Marshal(value)
	if err != nil {
		return nil
	}
	var review mulesoft.Review
	if err := json.Unmarshal(data, &review); err != nil {
		return nil
	}
	return &review
}

var runtimeSettingsParityValue = importreview.RuntimeSettingsParityValue

var enterpriseArchiveMigrationReadinessValue = importreview.EnterpriseArchiveMigrationReadinessValue

func trueClientArchiveInspectionValue(value any) *trueclient.ArchiveInspection {
	switch typed := value.(type) {
	case *trueclient.ArchiveInspection:
		return typed
	case trueclient.ArchiveInspection:
		return &typed
	default:
		return nil
	}
}

var sourceReviewValue = importreview.SourceReviewValue

var sourceReviewFilesValue = importreview.SourceReviewFilesValue

var sourceReviewMappingsValue = importreview.SourceReviewMappingsValue

func intMapValue(value any) map[string]int {
	switch typed := value.(type) {
	case map[string]int:
		if len(typed) == 0 {
			return nil
		}
		clone := make(map[string]int, len(typed))
		for key, count := range typed {
			clone[key] = count
		}
		return clone
	case map[string]any:
		if len(typed) == 0 {
			return nil
		}
		clone := make(map[string]int, len(typed))
		for key, raw := range typed {
			switch count := raw.(type) {
			case int:
				clone[key] = count
			case float64:
				clone[key] = int(count)
			}
		}
		if len(clone) == 0 {
			return nil
		}
		return clone
	default:
		return nil
	}
}

var intValue = importreview.IntValue

var boolValue = importreview.BoolValue

var runtimeSettingStatusSliceValue = importreview.RuntimeSettingStatusSliceValue

var runtimeSettingPolicyStatuses = importreview.RuntimeSettingPolicyStatuses

func runtimeSettingsParitySeverity(entries []enterprisearchive.RuntimeSettingParityEntry) string {
	severity := "info"
	for _, entry := range entries {
		if enterprisearchive.RuntimeSettingEffectiveSourceState(entry) == enterprisearchive.RuntimeSettingSourceUnsetOrUnused {
			continue
		}
		switch entry.Status {
		case enterprisearchive.RuntimeSettingStatusBlocked:
			return "blocker"
		case enterprisearchive.RuntimeSettingStatusPartial, enterprisearchive.RuntimeSettingStatusCompatibilityOnly:
			severity = "warning"
		}
	}
	return severity
}

// runtimeSettingsBlockingUnusedIDs returns the unused/not-set entries that the
// selected block policy holds the import on. They are still left out of the
// score, but they are not without effect, so the review must not say so.
func runtimeSettingsBlockingUnusedIDs(readiness *enterprisearchive.RuntimeSettingMigrationReadiness) map[string]struct{} {
	if readiness == nil || !readiness.Blocked {
		return nil
	}
	var ids map[string]struct{}
	for _, entry := range readiness.BlockingSettings {
		if entry.Status != enterprisearchive.RuntimeSettingStatusNonApplicable {
			continue
		}
		if ids == nil {
			ids = make(map[string]struct{})
		}
		ids[entry.ID] = struct{}{}
	}
	return ids
}

// runtimeSettingsReviewSections builds the two runtime-settings review
// sections from the parity entries and readiness of one script.
func runtimeSettingsReviewSections(parity []enterprisearchive.RuntimeSettingParityEntry, counts map[string]int, readiness *enterprisearchive.RuntimeSettingMigrationReadiness) []scriptImportReviewSection {
	var sections []scriptImportReviewSection
	if len(parity) > 0 {
		blockingUnused := runtimeSettingsBlockingUnusedIDs(readiness)
		sections = append(sections, scriptImportReviewSection{
			Key:      "runtime_settings_parity",
			Title:    "Runtime settings parity",
			Severity: runtimeSettingsParitySeverity(parity),
			Summary:  runtimeSettingsParitySummary(counts, len(blockingUnused) > 0),
			Items:    runtimeSettingsParityItems(parity, blockingUnused),
		})
	}
	if readiness != nil {
		sections = append(sections, scriptImportReviewSection{
			Key:      "runtime_settings_migration_readiness",
			Title:    "Runtime settings coverage",
			Severity: migrationReadinessSeverity(readiness),
			Summary:  readiness.Summary,
			Items:    migrationReadinessItems(readiness),
		})
	}
	return sections
}

func runtimeSettingsParitySummary(counts map[string]int, unusedBlocks bool) string {
	unusedEffect := "no replay impact"
	if unusedBlocks {
		unusedEffect = "blocking under the selected policy"
	}
	if len(counts) == 0 {
		return "Imported runtime settings were classified against APEX Load's code-owned runtime compatibility matrix."
	}
	activeParts := make([]string, 0, 4)
	for _, status := range []string{
		string(enterprisearchive.RuntimeSettingStatusExecuted),
		string(enterprisearchive.RuntimeSettingStatusPartial),
		string(enterprisearchive.RuntimeSettingStatusCompatibilityOnly),
		string(enterprisearchive.RuntimeSettingStatusBlocked),
	} {
		if counts[status] == 0 {
			continue
		}
		activeParts = append(activeParts, fmt.Sprintf("%d %s", counts[status], strings.ReplaceAll(status, "_", "-")))
	}
	nonApplicable := counts[string(enterprisearchive.RuntimeSettingStatusNonApplicable)]
	if len(activeParts) == 0 && nonApplicable == 0 {
		return "Imported runtime settings were classified against APEX Load's code-owned runtime compatibility matrix."
	}
	if nonApplicable == 0 {
		return "Imported runtime settings were classified against APEX Load's code-owned runtime compatibility matrix: " + strings.Join(activeParts, ", ") + "."
	}
	if len(activeParts) == 0 {
		unusedNoun := "entries"
		if nonApplicable == 1 {
			unusedNoun = "entry"
		}
		return fmt.Sprintf("Imported runtime settings were classified against APEX Load's code-owned runtime compatibility matrix: %d unused/not-set source %s (%s).", nonApplicable, unusedNoun, unusedEffect)
	}
	return fmt.Sprintf("Imported runtime settings were classified against APEX Load's code-owned runtime compatibility matrix — active: %s; unused/not set in source (%s): %d non-applicable.", strings.Join(activeParts, ", "), unusedEffect, nonApplicable)
}

func runtimeSettingsParityItems(entries []enterprisearchive.RuntimeSettingParityEntry, blockingUnused map[string]struct{}) []string {
	activeDiffItems := make([]string, 0, len(entries))
	executedItems := make([]string, 0, len(entries))
	unusedItems := make([]string, 0, len(entries))
	formatItem := func(prefix string, entry enterprisearchive.RuntimeSettingParityEntry) string {
		item := fmt.Sprintf("%s: %s / %s", prefix, entry.Area, entry.Concept)
		if len(entry.RuntimeFiles) > 0 {
			item += " [" + strings.Join(entry.RuntimeFiles, ", ") + "]"
		}
		return item
	}
	for _, entry := range entries {
		if enterprisearchive.RuntimeSettingEffectiveSourceState(entry) == enterprisearchive.RuntimeSettingSourceUnsetOrUnused {
			prefix := "Unused / not set in source (no replay impact)"
			if _, blocks := blockingUnused[entry.ID]; blocks {
				prefix = "Unused / not set in source (blocks this import under the selected policy)"
			}
			unusedItems = append(unusedItems, formatItem(prefix, entry))
			continue
		}
		if entry.Status == enterprisearchive.RuntimeSettingStatusExecuted {
			executedItems = append(executedItems, formatItem(runtimeSettingStatusLabel(entry.Status), entry))
			continue
		}
		activeDiffItems = append(activeDiffItems, formatItem(runtimeSettingStatusLabel(entry.Status), entry))
	}
	items := make([]string, 0, len(entries))
	items = append(items, activeDiffItems...)
	items = append(items, executedItems...)
	items = append(items, unusedItems...)
	return items
}

func migrationReadinessSeverity(readiness *enterprisearchive.RuntimeSettingMigrationReadiness) string {
	if readiness == nil {
		return "info"
	}
	if readiness.Blocked {
		return "blocker"
	}
	if readiness.ScorePct < 85 {
		return "warning"
	}
	return "info"
}

// migrationReadinessScoreItem states the score with what it was computed over,
// for example "Score: 94% (12 of 13 active settings executed; 5 unused/not-set
// source entries excluded)". Readiness stored before the counts existed has
// none, and gets the bare score.
func migrationReadinessScoreItem(readiness *enterprisearchive.RuntimeSettingMigrationReadiness) string {
	score := fmt.Sprintf("Score: %d%%", readiness.ScorePct)
	if readiness.ApplicableCount <= 0 && readiness.ExcludedUnusedCount <= 0 {
		return score
	}
	detail := "no active settings"
	if readiness.ApplicableCount > 0 {
		activeNoun := "settings"
		if readiness.ApplicableCount == 1 {
			activeNoun = "setting"
		}
		executed := max(readiness.ApplicableCount-readiness.UnsupportedExplicitCount, 0)
		detail = fmt.Sprintf("%d of %d active %s executed", executed, readiness.ApplicableCount, activeNoun)
	}
	if readiness.ExcludedUnusedCount > 0 {
		unusedNoun := "entries"
		if readiness.ExcludedUnusedCount == 1 {
			unusedNoun = "entry"
		}
		detail += fmt.Sprintf("; %d unused/not-set source %s excluded", readiness.ExcludedUnusedCount, unusedNoun)
	}
	return score + " (" + detail + ")"
}

func migrationReadinessItems(readiness *enterprisearchive.RuntimeSettingMigrationReadiness) []string {
	if readiness == nil {
		return nil
	}
	items := []string{
		migrationReadinessScoreItem(readiness),
		"Block policy: " + runtimeSettingStatusLabels(readiness.Policy.BlockStatuses),
	}
	if readiness.Blocked {
		items = append(items, "Matched blocking statuses: "+runtimeSettingStatusLabels(readiness.BlockingStatuses))
		for _, entry := range readiness.BlockingSettings {
			items = append(items, fmt.Sprintf("Blocking setting: %s / %s", entry.Area, entry.Concept))
		}
	} else {
		items = append(items, "No imported runtime settings matched the selected block statuses.")
	}
	return items
}

func runtimeSettingStatusLabels(statuses []enterprisearchive.RuntimeSettingStatus) string {
	if len(statuses) == 0 {
		return "None"
	}
	labels := make([]string, 0, len(statuses))
	for _, status := range statuses {
		labels = append(labels, runtimeSettingStatusLabel(status))
	}
	return strings.Join(labels, ", ")
}

func runtimeSettingStatusLabel(status enterprisearchive.RuntimeSettingStatus) string {
	switch status {
	case enterprisearchive.RuntimeSettingStatusExecuted:
		return "Executed"
	case enterprisearchive.RuntimeSettingStatusPartial:
		return "Partial"
	case enterprisearchive.RuntimeSettingStatusCompatibilityOnly:
		return "Compatibility-only"
	case enterprisearchive.RuntimeSettingStatusBlocked:
		return "Blocked"
	case enterprisearchive.RuntimeSettingStatusNonApplicable:
		return "Non-applicable"
	default:
		label := strings.ReplaceAll(string(status), "_", " ")
		if label == "" {
			return "Unknown"
		}
		return strings.ToUpper(label[:1]) + label[1:]
	}
}

func sortedRecordKeys(value any) []string {
	v := reflect.ValueOf(value)
	if !v.IsValid() || v.Kind() != reflect.Map || v.Type().Key().Kind() != reflect.String {
		return nil
	}

	keys := make([]string, 0, v.Len())
	for _, key := range v.MapKeys() {
		keys = append(keys, key.String())
	}
	sort.Strings(keys)
	return keys
}
