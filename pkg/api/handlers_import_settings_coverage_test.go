package api

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/convert/enterprisearchive"
	"github.com/jasonczech/apexload/pkg/dsl"
)

func importSettingsCoverageDraft(t *testing.T, entry enterprisearchive.RuntimeSettingParityEntry) *dsl.Script {
	t.Helper()
	draft := settingsTestScript()
	ensureScriptImportPreserved(draft, enterpriseArchiveSaveProfile)
	parity := []enterprisearchive.RuntimeSettingParityEntry{entry}
	policy := enterprisearchive.RuntimeSettingMigrationPolicy{BlockStatuses: []enterprisearchive.RuntimeSettingStatus{
		enterprisearchive.RuntimeSettingStatusBlocked, enterprisearchive.RuntimeSettingStatusNonApplicable,
	}}
	draft.Metadata.Import.Preserved["runtime_settings_parity"] = parity
	draft.Metadata.Import.Preserved["runtime_settings_status_counts"] = enterprisearchive.RuntimeSettingStatusCounts(parity)
	draft.Metadata.Import.Preserved["runtime_settings_migration_readiness"] = enterprisearchive.BuildRTSMigrationReadiness(parity, policy)
	return draft
}

func applyImportSettingsForCoverage(t *testing.T, draft *dsl.Script, changes ...ImportSettingsChange) ImportSettingsResponse {
	t.Helper()
	payload, err := json.Marshal(ImportSettingsRequest{Script: draft, Category: "HTTP", Changes: changes})
	if err != nil {
		t.Fatal(err)
	}
	response := httptest.NewRecorder()
	NewServer(ServerConfig{}).handleImportSettings(response, httptest.NewRequest("POST", "/api/v1/scripts/import/settings", bytes.NewReader(payload)))
	if response.Code != 200 {
		t.Fatalf("apply %d: %s", response.Code, response.Body.String())
	}
	var result ImportSettingsResponse
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	return result
}

func importSettingsCoverageSection(t *testing.T, result ImportSettingsResponse, key string) scriptImportReviewSection {
	t.Helper()
	for _, section := range result.ReviewSections {
		if section.Key == key {
			return section
		}
	}
	t.Fatalf("response has no %q review section: %+v", key, result.ReviewSections)
	return scriptImportReviewSection{}
}

// The import review gates saving on the migration readiness it got at import.
// A settings edit changes that readiness, so the response carries it.
func TestImportSettingsReturnsCoverageThatAnEditUnblocks(t *testing.T) {
	draft := importSettingsCoverageDraft(t, enterprisearchive.RuntimeSettingParityEntry{
		ID: "http_idle_timeout", Area: "HTTP", Concept: "Keep-alive idle timeout", Fields: []string{"config.http.idle_timeout_ms"},
		Status: enterprisearchive.RuntimeSettingStatusNonApplicable, Notes: "KeepAliveTimeout is unset in the source.",
	})
	if before := enterpriseArchiveMigrationReadinessValue(draft.Metadata.Import.Preserved["runtime_settings_migration_readiness"]); before == nil || !before.Blocked {
		t.Fatalf("import readiness = %+v, want blocked by the non-applicable policy", before)
	}

	result := applyImportSettingsForCoverage(t, draft, settingChange("config.http.idle_timeout_ms", "5000"))

	if len(result.RuntimeSettingsParity) != 1 {
		t.Fatalf("runtime_settings_parity = %+v, want the one refreshed entry", result.RuntimeSettingsParity)
	}
	entry := result.RuntimeSettingsParity[0]
	if entry.Status != enterprisearchive.RuntimeSettingStatusExecuted || entry.ImportStatus != enterprisearchive.RuntimeSettingStatusNonApplicable || entry.ImportNotes != "KeepAliveTimeout is unset in the source." {
		t.Fatalf("refreshed entry = %+v, want executed with the import finding kept beside it", entry)
	}
	if result.RuntimeSettingsStatusCounts["executed"] != 1 || result.RuntimeSettingsStatusCounts["non_applicable"] != 0 {
		t.Fatalf("runtime_settings_status_counts = %v", result.RuntimeSettingsStatusCounts)
	}
	readiness := result.MigrationReadiness
	if readiness == nil || readiness.Blocked || readiness.ApplicableCount != 1 || readiness.ExcludedUnusedCount != 0 {
		t.Fatalf("migration_readiness = %+v, want unblocked with one active setting", readiness)
	}
	if len(readiness.Policy.BlockStatuses) != 2 || readiness.Policy.BlockStatuses[1] != enterprisearchive.RuntimeSettingStatusNonApplicable {
		t.Fatalf("migration_readiness policy = %+v, want the policy chosen at import", readiness.Policy)
	}
	if section := importSettingsCoverageSection(t, result, "runtime_settings_migration_readiness"); section.Severity == "blocker" ||
		len(section.Items) == 0 || section.Items[0] != "Score: 100% (1 of 1 active setting executed)" {
		t.Fatalf("readiness section = %+v", section)
	}
	if section := importSettingsCoverageSection(t, result, "runtime_settings_parity"); len(section.Items) != 1 || !strings.HasPrefix(section.Items[0], "Executed: HTTP / Keep-alive idle timeout") {
		t.Fatalf("parity section = %+v", section)
	}
	stored := enterpriseArchiveMigrationReadinessValue(result.Script.Metadata.Import.Preserved["runtime_settings_migration_readiness"])
	if stored == nil || stored.Blocked {
		t.Fatalf("returned script still stores blocked readiness: %+v", stored)
	}
}

func TestImportSettingsReturnsCoverageThatAnEditBlocks(t *testing.T) {
	draft := importSettingsCoverageDraft(t, enterprisearchive.RuntimeSettingParityEntry{
		ID: "http_idle_timeout", Area: "HTTP", Concept: "Keep-alive idle timeout", Fields: []string{"config.http.idle_timeout_ms"},
		Status: enterprisearchive.RuntimeSettingStatusExecuted,
	})
	draft.Config.HTTP.IdleTimeoutMs = 5000
	if before := enterpriseArchiveMigrationReadinessValue(draft.Metadata.Import.Preserved["runtime_settings_migration_readiness"]); before == nil || before.Blocked {
		t.Fatalf("import readiness = %+v, want unblocked", before)
	}

	result := applyImportSettingsForCoverage(t, draft, settingChange("config.http.keep_alive", "false"))

	if result.MigrationReadiness == nil || !result.MigrationReadiness.Blocked || result.MigrationReadiness.ExcludedUnusedCount != 1 {
		t.Fatalf("migration_readiness = %+v, want blocked on the now-unused idle timeout", result.MigrationReadiness)
	}
	// Switching keep-alive off also configures the transport, which the
	// importer never reported: that entry is marked as coming from the draft.
	if len(result.RuntimeSettingsParity) != 2 {
		t.Fatalf("runtime_settings_parity = %+v, want the idle timeout and the draft's transport entry", result.RuntimeSettingsParity)
	}
	for _, entry := range result.RuntimeSettingsParity {
		switch entry.ID {
		case "http_idle_timeout":
			if entry.Status != enterprisearchive.RuntimeSettingStatusNonApplicable || entry.ImportStatus != enterprisearchive.RuntimeSettingStatusExecuted || entry.DraftOnly {
				t.Fatalf("idle timeout = %+v, want non_applicable that remembers the executed import finding", entry)
			}
		case "http_transport":
			if !entry.DraftOnly || entry.ImportStatus != "" {
				t.Fatalf("transport = %+v, want draft_only", entry)
			}
		default:
			t.Fatalf("unexpected parity entry %+v", entry)
		}
	}
	readinessSection := importSettingsCoverageSection(t, result, "runtime_settings_migration_readiness")
	if readinessSection.Severity != "blocker" || !strings.Contains(strings.Join(readinessSection.Items, "\n"), "Blocking setting: HTTP / Keep-alive idle timeout") {
		t.Fatalf("readiness section = %+v", readinessSection)
	}
	paritySection := importSettingsCoverageSection(t, result, "runtime_settings_parity")
	if strings.Contains(paritySection.Summary+strings.Join(paritySection.Items, "\n"), "no replay impact") {
		t.Fatalf("parity section says a blocking entry has no replay impact: %+v", paritySection)
	}
	if !strings.Contains(paritySection.Summary, "blocking under the selected policy") ||
		len(paritySection.Items) != 2 || !strings.HasPrefix(paritySection.Items[1], "Unused / not set in source (blocks this import under the selected policy): HTTP / Keep-alive idle timeout") {
		t.Fatalf("parity section = %+v", paritySection)
	}
}

func TestImportSettingsOmitsCoverageForDraftWithoutSourceParity(t *testing.T) {
	draft := settingsTestScript()
	ensureScriptImportPreserved(draft, enterpriseArchiveSaveProfile)
	result := applyImportSettingsForCoverage(t, draft, settingChange("config.http.request_timeout_ms", "6500"))
	if result.RuntimeSettingsParity != nil || result.RuntimeSettingsStatusCounts != nil || result.MigrationReadiness != nil || result.ReviewSections != nil {
		t.Fatalf("draft without source parity got coverage: %+v", result)
	}
}

func TestMigrationReadinessScoreItemStatesWhatWasScored(t *testing.T) {
	for want, readiness := range map[string]enterprisearchive.RuntimeSettingMigrationReadiness{
		"Score: 94% (12 of 13 active settings executed; 5 unused/not-set source entries excluded)": {ScorePct: 94, ApplicableCount: 13, UnsupportedExplicitCount: 1, ExcludedUnusedCount: 5},
		"Score: 94% (12 of 13 active settings executed)":                                           {ScorePct: 94, ApplicableCount: 13, UnsupportedExplicitCount: 1},
		"Score: 100% (1 of 1 active setting executed; 1 unused/not-set source entry excluded)":     {ScorePct: 100, ApplicableCount: 1, ExcludedUnusedCount: 1},
		"Score: 100% (no active settings; 3 unused/not-set source entries excluded)":               {ScorePct: 100, ExcludedUnusedCount: 3},
		"Score: 71%": {ScorePct: 71},
	} {
		if got := migrationReadinessItems(&readiness)[0]; got != want {
			t.Errorf("score item = %q, want %q", got, want)
		}
	}
}
