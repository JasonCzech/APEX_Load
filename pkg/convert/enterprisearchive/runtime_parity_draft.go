package enterprisearchive

import (
	"strings"

	"github.com/jasonczech/apexload/pkg/dsl"
)

// ImportedRuntimeSettingsParityBaseline returns the importer's findings from a
// stored parity list: entries that exist only because of a draft edit are
// dropped, and an entry whose status a draft edit changed gets its import
// status and note back.
func ImportedRuntimeSettingsParityBaseline(stored []RuntimeSettingParityEntry) []RuntimeSettingParityEntry {
	if len(stored) == 0 {
		return nil
	}
	baseline := make([]RuntimeSettingParityEntry, 0, len(stored))
	for _, entry := range stored {
		if entry.DraftOnly {
			continue
		}
		if entry.ImportStatus != "" {
			entry.Status = entry.ImportStatus
			entry.Notes = entry.ImportNotes
		}
		entry.ImportStatus = ""
		entry.ImportNotes = ""
		entry.SourceState = RuntimeSettingEffectiveSourceState(entry)
		baseline = append(baseline, entry)
	}
	return baseline
}

// ReconcileUnderivedRuntimeSettingParity adjusts an import finding that the
// script's configuration no longer backs (BuildRTSParityReportFromScript has no
// entry for it). An executed finding whose destination field is unset or
// switched off has nothing left to execute, so it becomes non-applicable.
// Findings that need review are returned unchanged.
func ReconcileUnderivedRuntimeSettingParity(entry RuntimeSettingParityEntry, script *dsl.Script) RuntimeSettingParityEntry {
	if script == nil || entry.Status != RuntimeSettingStatusExecuted {
		return entry
	}
	switch entry.ID {
	case "runtime_error_log_buffer":
		if script.Config.Log.ErrorBufferBytes <= 0 || !script.Config.Log.OnErrorOnly || script.Config.Log.Level == "disabled" {
			entry.Status = RuntimeSettingStatusNonApplicable
			switch {
			case script.Config.Log.Level == "disabled":
				entry.Notes = "Error-log buffer size is dormant because logging is disabled."
			case !script.Config.Log.OnErrorOnly:
				entry.Notes = "Error-log buffer size is dormant because send-on-error logging is disabled."
			default:
				entry.Notes = "Error-log buffer size is unset or zero."
			}
		}
	case "browser_selection":
		if script.Config.BrowserEmulation == nil ||
			!strings.EqualFold(strings.TrimSpace(script.Config.BrowserEmulation.Mode), "specific") ||
			!dsl.BrowserEmulationTypeInCatalog(script.Config.BrowserEmulation.BrowserType) {
			entry.Status = RuntimeSettingStatusNonApplicable
			if script.Config.BrowserEmulation != nil &&
				strings.EqualFold(strings.TrimSpace(script.Config.BrowserEmulation.Mode), "custom") &&
				strings.TrimSpace(script.Config.BrowserEmulation.CustomUserAgent) != "" {
				entry.Notes = "Specific browser type/version/platform values are dormant because the selected custom User-Agent is authoritative."
			} else {
				entry.Notes = "Specific browser selection is unset or inactive."
			}
		}
	case "runtime_replay_snapshots":
		if script.Config.Results.MessageDetail == nil ||
			strings.TrimSpace(script.Config.Results.MessageDetail.Mode) == "" {
			entry.Status = RuntimeSettingStatusNonApplicable
			entry.Notes = "Replay snapshot capture is unset on the draft."
		}
	case "runtime_snapshot_resources":
		if script.Config.Results.MessageDetail == nil ||
			strings.TrimSpace(script.Config.Results.MessageDetail.Mode) == "" ||
			strings.EqualFold(strings.TrimSpace(script.Config.Results.MessageDetail.Mode), "off") {
			entry.Status = RuntimeSettingStatusNonApplicable
			entry.Notes = "Snapshot resource capture is dormant because replay snapshot capture is absent or disabled."
		} else if script.Config.Results.MessageDetail.IncludeResources == nil {
			entry.Status = RuntimeSettingStatusNonApplicable
			entry.Notes = "Snapshot resource capture is unset."
		}
	case "runtime_fail_error_message":
		if script.Config.ErrorHandling.FailTransactionOnErrorMessage == nil {
			entry.Status = RuntimeSettingStatusNonApplicable
			entry.Notes = "Open-transaction error-message failure policy is unset on the draft."
		}
	case "http_idle_timeout",
		"http_cache_eviction",
		"browser_cache_enabled",
		"browser_cache_content_urls",
		"browser_check_newer_versions",
		"http_new_user_cache":
		entry.Status = RuntimeSettingStatusNonApplicable
		entry.Notes = "Runtime setting is unset or inactive on the draft."
	}
	entry.SourceState = RuntimeSettingEffectiveSourceState(entry)
	return entry
}

// reconcileImportedRuntimeParity settles the stored import findings against the
// finished script, using the rule validation applies. Without it an import
// could report a setting as executed and the first validation of the untouched
// draft would report the same setting as unused, moving the readiness score.
func reconcileImportedRuntimeParity(script *dsl.Script) {
	if script == nil || script.Metadata == nil || script.Metadata.Import == nil {
		return
	}
	preserved := script.Metadata.Import.Preserved
	parity, ok := preserved["runtime_settings_parity"].([]RuntimeSettingParityEntry)
	if !ok || len(parity) == 0 {
		return
	}
	derived := make(map[string]struct{})
	for _, entry := range BuildRTSParityReportFromScript(script) {
		derived[entry.ID] = struct{}{}
	}
	changed := false
	for i := range parity {
		if _, ok := derived[parity[i].ID]; ok {
			continue
		}
		reconciled := ReconcileUnderivedRuntimeSettingParity(parity[i], script)
		if reconciled.Status != parity[i].Status {
			changed = true
		}
		parity[i] = reconciled
	}
	if !changed {
		return
	}
	preserved["runtime_settings_parity"] = parity
	preserved["runtime_settings_status_counts"] = RuntimeSettingStatusCounts(parity)
}
