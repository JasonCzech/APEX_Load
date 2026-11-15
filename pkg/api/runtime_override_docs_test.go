package api

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

const runtimeOverrideReferenceAnchor = "RUNTIME_SETTINGS_PARITY.md#runtime-override-rows"

func readRepoDoc(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", path))
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(raw)
}

// docSection returns the Markdown from heading up to the next heading of the
// same or a higher level.
func docSection(t *testing.T, doc, heading string) string {
	t.Helper()
	start := strings.Index(doc, heading+"\n")
	if start < 0 {
		t.Fatalf("missing heading %q", heading)
	}
	level := strings.Count(strings.Fields(heading)[0], "#")
	rest := doc[start+len(heading):]
	for offset := 0; offset < len(rest); {
		next := strings.Index(rest[offset:], "\n#")
		if next < 0 {
			break
		}
		lineStart := offset + next + 1
		marks := len(rest[lineStart:]) - len(strings.TrimLeft(rest[lineStart:], "#"))
		if marks <= level && strings.HasPrefix(rest[lineStart+marks:], " ") {
			return rest[:lineStart]
		}
		offset = lineStart
	}
	return rest
}

// The runtime override row reference must name every override_fields section
// and alias the controller accepts, so a new section cannot ship undocumented.
func TestRuntimeOverrideReferenceNamesEveryAcceptedSectionAndAlias(t *testing.T) {
	reference := docSection(t, readRepoDoc(t, "docs/RUNTIME_SETTINGS_PARITY.md"), "## Runtime Override Rows")
	names := []string{"java_vuser", "env", "redaction_rules", "iterations", "log_level", "auto_transactions", "browser_config", "override_fields", "ignored_runtime_fields", "runtime_overrides_partial"}
	for section := range allowedScriptConfigOverrideSections {
		names = append(names, section)
	}
	sort.Strings(names)
	for _, name := range names {
		if !strings.Contains(reference, "`"+name+"`") {
			t.Errorf("runtime override reference does not name `%s`", name)
		}
	}
	for _, phrase := range []string{"v1 row", "unknown runtime override field", "Layer order", "web_runtime", "{{secret.NAME}}", "/api/v1/dsl/config-catalog"} {
		if !strings.Contains(reference, phrase) {
			t.Errorf("runtime override reference does not cover %q", phrase)
		}
	}
	if !strings.Contains(runtimeOverrideFieldsDescription, "docs/"+runtimeOverrideReferenceAnchor) {
		t.Errorf("the OpenAPI override_fields description must point to the reference")
	}
}

// Every guide that describes a place a runtime override row is written links
// the one reference instead of restating it.
func TestRuntimeOverrideGuidesLinkTheReference(t *testing.T) {
	for _, path := range []string{
		"README.md",
		"AGENTS.md",
		"docs/API_USER_GUIDE.md",
		"docs/APPLICATION_USER_GUIDE.md",
		"docs/SCRIPT_DEBUGGER_GUIDE.md",
		"docs/CICD_INTEGRATION.md",
		"docs/ENTERPRISE_PLATFORM_RUNBOOK.md",
		"docs/HELP_CENTER.md",
		"mcp/apexload_mcp/tools.py",
	} {
		if !strings.Contains(readRepoDoc(t, path), runtimeOverrideReferenceAnchor) {
			t.Errorf("%s does not link %s", path, runtimeOverrideReferenceAnchor)
		}
	}
}

// The guides describe the newer override surfaces: session runtime overrides
// in the debugger, plan entry overrides and their credential rules, and the
// runtime_overrides start field.
func TestRuntimeOverrideGuidesDescribeSessionAndPlanEntryOverrides(t *testing.T) {
	debugger := readRepoDoc(t, "docs/SCRIPT_DEBUGGER_GUIDE.md")
	if strings.Contains(debugger, "that setting governs test-run evidence only") {
		t.Errorf("SCRIPT_DEBUGGER_GUIDE.md says config.log.redact_run_evidence governs test-run evidence only; it also governs apexctl's own text")
	}
	for _, phrase := range []string{"governs test-run evidence and the text apexctl prints itself", "## Session runtime overrides", "**Promote session overrides to script**", "Debug options win over session runtime overrides", "Native browser replay applies the overrides"} {
		if !strings.Contains(debugger, phrase) {
			t.Errorf("SCRIPT_DEBUGGER_GUIDE.md does not say %q", phrase)
		}
	}
	apiGuide := readRepoDoc(t, "docs/API_USER_GUIDE.md")
	for _, phrase := range []string{"`runtime_overrides`", "`expected_content_revision`", "debug_script_revision_changed", "repeats a key in one object", "`[REDACTED]`"} {
		if !strings.Contains(apiGuide, phrase) {
			t.Errorf("API_USER_GUIDE.md does not say %q", phrase)
		}
	}
	plans := docSection(t, readRepoDoc(t, "docs/APPLICATION_USER_GUIDE.md"), "## Chaining Runs With Execution Plans")
	for _, phrase := range []string{"**Runtime settings**", "**Entry runtime overrides**", "{{secret.NAME}}"} {
		if !strings.Contains(plans, phrase) {
			t.Errorf("the execution plans section of APPLICATION_USER_GUIDE.md does not say %q", phrase)
		}
	}
	launching := docSection(t, readRepoDoc(t, "docs/APPLICATION_USER_GUIDE.md"), "## Launching A Test")
	if !strings.Contains(launching, "**Effective runtime settings**") {
		t.Errorf("the launching section of APPLICATION_USER_GUIDE.md does not describe Effective runtime settings")
	}
}

// Retained replay reports decode strictly, so an older controller cannot read
// one a newer build wrote; the runbook must say so where it gives upgrade order.
func TestRunbookNotesRetainedReplayReportsAreUnreadableAfterRollback(t *testing.T) {
	runbook := readRepoDoc(t, "docs/ENTERPRISE_PLATFORM_RUNBOOK.md")
	for _, phrase := range []string{"authored_request_retained", "retained native replay evidence is unavailable"} {
		if !strings.Contains(runbook, phrase) {
			t.Errorf("ENTERPRISE_PLATFORM_RUNBOOK.md does not say %q", phrase)
		}
	}
}

// The reference states where a listed env.KEY without an env entry is refused
// (session starts only) and what stored rows do with it, and its layer-order
// summary names the parts that merge between two v1 rows.
func TestRuntimeOverrideReferenceStatesListedEnvKeyAndV1PairMergeRules(t *testing.T) {
	reference := docSection(t, readRepoDoc(t, "docs/RUNTIME_SETTINGS_PARITY.md"), "## Runtime Override Rows")
	flat := strings.Join(strings.Fields(reference), " ")
	for _, phrase := range []string{
		"A listed `env.KEY` needs an `env` entry for `KEY`",
		"Every write refuses a row without one with 400",
		"Send `\"\"` to clear it on purpose",
		"A row stored before this rule still runs",
		// A refused import item aborts the whole import (abort rolls back the journal).
		"the whole import is rolled back, so nothing in the bundle",
	} {
		if !strings.Contains(flat, phrase) {
			t.Errorf("runtime override reference does not say %q", phrase)
		}
	}
	if strings.Contains(flat, "accept such a row") {
		t.Errorf("runtime override reference still says stored writes accept a listed env.KEY without a value; every write refuses it")
	}
	layerOrder := strings.Join(strings.Fields(docSection(t, reference, "### Layer order")), " ")
	for _, phrase := range []string{"When both rows of a pair are v1 rows", "`web_runtime`", "`java_vuser`", "the compact `browser` block", "`log` (`redact_run_evidence`)"} {
		if !strings.Contains(layerOrder, phrase) {
			t.Errorf("layer order section does not say %q", phrase)
		}
	}
}

// An echoed [REDACTED] value keeps the saved credential on scenario, run and
// Command Center writes (reconcileGroupRuntimeSecretsReporting), so the
// reference must not say every write refuses it.
func TestRuntimeOverrideReferenceStatesEchoedMaskKeepsSavedCredential(t *testing.T) {
	reference := docSection(t, readRepoDoc(t, "docs/RUNTIME_SETTINGS_PARITY.md"), "## Runtime Override Rows")
	flat := strings.Join(strings.Fields(reference), " ")
	if strings.Contains(flat, "Every write refuses a `[REDACTED]` value") {
		t.Errorf("runtime override reference says every write refuses an echoed [REDACTED] value; scenario, run and Command Center writes keep the saved credential")
	}
	for _, phrase := range []string{
		"keeps the credential saved at that place",
		"refuses it when nothing is saved there",
		// A copy create restores masked credentials from its source (scenarioCopySourceLocked).
		"`source_scenario_id` restores each echoed `[REDACTED]` value from the source's row of the same group",
		"Execution plan entry rows and runs apexctl creates refuse",
		"Every write refuses a reserved `{{secret.APEX_RUNTIME_OVERRIDE_*}}` reference",
	} {
		if !strings.Contains(flat, phrase) {
			t.Errorf("runtime override reference does not say %q", phrase)
		}
	}
}
