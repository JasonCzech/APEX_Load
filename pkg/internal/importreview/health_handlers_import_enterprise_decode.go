package importreview

import (
	"encoding/json"
	"github.com/jasonczech/apexload/pkg/convert/enterprisearchive"
)

// FidelityReportValue decodes a stored fidelity report. Blocker lines that
// only restate an advisory callout, which a converter that predates the
// advisory rule listed, are dropped (WithoutAdvisoryBlockers), so a stored
// report never holds promotion, launch or validation over one.
func FidelityReportValue(value any) *enterprisearchive.ImportFidelityReport {
	if value == nil {
		return nil
	}
	if report, ok := value.(*enterprisearchive.ImportFidelityReport); ok {
		return report.WithoutAdvisoryBlockers()
	}
	payload, err := json.Marshal(value)
	if err != nil {
		return nil
	}
	var report enterprisearchive.ImportFidelityReport
	if err := json.Unmarshal(payload, &report); err != nil {
		return nil
	}
	return report.WithoutAdvisoryBlockers()
}

func cloneSlicePreserveNil[T any](src []T) []T {
	if src == nil {
		return nil
	}
	if len(src) == 0 {
		return []T{}
	}
	out := make([]T, len(src))
	copy(out, src)
	return out
}

func RuntimeSettingsParityValue(value any) []enterprisearchive.RuntimeSettingParityEntry {
	switch typed := value.(type) {
	case []enterprisearchive.RuntimeSettingParityEntry:
		if typed == nil {
			return nil
		}
		if len(typed) == 0 {
			return []enterprisearchive.RuntimeSettingParityEntry{}
		}
		entries := make([]enterprisearchive.RuntimeSettingParityEntry, len(typed))
		copy(entries, typed)
		for index := range entries {
			entries[index].Fields = cloneSlicePreserveNil(entries[index].Fields)
			entries[index].RuntimeFiles = cloneSlicePreserveNil(entries[index].RuntimeFiles)
			entries[index].SourceState = enterprisearchive.RuntimeSettingEffectiveSourceState(entries[index])
		}
		return entries
	case []any:
		entries := make([]enterprisearchive.RuntimeSettingParityEntry, 0, len(typed))
		for _, item := range typed {
			mapping, ok := item.(map[string]any)
			if !ok {
				continue
			}
			entry := enterprisearchive.RuntimeSettingParityEntry{
				ID:           StringValue(mapping["id"]),
				Area:         StringValue(mapping["area"]),
				Concept:      StringValue(mapping["concept"]),
				Fields:       StringSliceValue(mapping["fields"]),
				Status:       enterprisearchive.RuntimeSettingStatus(StringValue(mapping["status"])),
				Notes:        StringValue(mapping["notes"]),
				RuntimeFiles: StringSliceValue(mapping["runtime_files"]),
				ImportStatus: enterprisearchive.RuntimeSettingStatus(StringValue(mapping["import_status"])),
				ImportNotes:  StringValue(mapping["import_notes"]),
			}
			if draftOnly, ok := mapping["draft_only"].(bool); ok {
				entry.DraftOnly = draftOnly
			}
			if entry.ID == "" {
				continue
			}
			entry.SourceState = enterprisearchive.RuntimeSettingEffectiveSourceState(entry)
			entries = append(entries, entry)
		}
		return entries
	default:
		return nil
	}
}

func cloneAndNormalizeMigrationReadiness(src enterprisearchive.RuntimeSettingMigrationReadiness) *enterprisearchive.RuntimeSettingMigrationReadiness {
	clone := src
	clone.BlockingStatuses = cloneSlicePreserveNil(src.BlockingStatuses)
	clone.BlockingSettings = RuntimeSettingsParityValue(src.BlockingSettings)
	clone.Policy.BlockStatuses = cloneSlicePreserveNil(src.Policy.BlockStatuses)
	return &clone
}

func EnterpriseArchiveMigrationReadinessValue(value any) *enterprisearchive.RuntimeSettingMigrationReadiness {
	switch typed := value.(type) {
	case *enterprisearchive.RuntimeSettingMigrationReadiness:
		if typed == nil {
			return nil
		}
		return cloneAndNormalizeMigrationReadiness(*typed)
	case enterprisearchive.RuntimeSettingMigrationReadiness:
		return cloneAndNormalizeMigrationReadiness(typed)
	case map[string]any:
		readiness := &enterprisearchive.RuntimeSettingMigrationReadiness{
			ScorePct:                 IntValue(typed["score_pct"]),
			Blocked:                  BoolValue(typed["blocked"]),
			ApplicableCount:          IntValue(typed["applicable_count"]),
			ExcludedUnusedCount:      IntValue(typed["excluded_unused_count"]),
			UnsupportedExplicitCount: IntValue(typed["unsupported_explicit_count"]),
			Summary:                  StringValue(typed["summary"]),
			BlockingStatuses:         RuntimeSettingStatusSliceValue(typed["blocking_statuses"]),
			BlockingSettings:         RuntimeSettingsParityValue(typed["blocking_settings"]),
			Policy: enterprisearchive.RuntimeSettingMigrationPolicy{
				BlockStatuses: RuntimeSettingPolicyStatuses(typed["policy"]),
			},
		}
		if readiness.ScorePct == 0 && !readiness.Blocked &&
			readiness.ApplicableCount == 0 && readiness.ExcludedUnusedCount == 0 && readiness.UnsupportedExplicitCount == 0 &&
			readiness.Summary == "" && len(readiness.BlockingStatuses) == 0 && len(readiness.BlockingSettings) == 0 && len(readiness.Policy.BlockStatuses) == 0 {
			return nil
		}
		return readiness
	default:
		return nil
	}
}

func RuntimeSettingStatusSliceValue(value any) []enterprisearchive.RuntimeSettingStatus {
	switch typed := value.(type) {
	case []enterprisearchive.RuntimeSettingStatus:
		return cloneSlicePreserveNil(typed)
	case []any:
		statuses := make([]enterprisearchive.RuntimeSettingStatus, 0, len(typed))
		for _, item := range typed {
			status := enterprisearchive.RuntimeSettingStatus(StringValue(item))
			if status == "" {
				continue
			}
			statuses = append(statuses, status)
		}
		return statuses
	default:
		return nil
	}
}

func RuntimeSettingPolicyStatuses(value any) []enterprisearchive.RuntimeSettingStatus {
	mapping, ok := value.(map[string]any)
	if !ok {
		return nil
	}
	return RuntimeSettingStatusSliceValue(mapping["block_statuses"])
}
