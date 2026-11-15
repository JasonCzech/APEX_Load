package api

import (
	"os"
	"strings"
	"testing"
)

// override_fields switches an override between v1 whole-section and partial
// semantics, so the published contract must explain it wherever it appears.
func TestOpenAPIDocumentsRuntimeOverrideFieldsSemantics(t *testing.T) {
	raw, err := os.ReadFile("../../docs/swagger.yaml")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(string(raw), "\n")
	found := 0
	for i, line := range lines {
		if strings.TrimSpace(line) != "override_fields:" {
			continue
		}
		found++
		block := strings.Join(lines[i:min(i+4, len(lines))], "\n")
		if !strings.Contains(block, runtimeOverrideFieldsDescription) {
			t.Errorf("override_fields at line %d has no semantics description:\n%s", i+1, block)
		}
	}
	if found == 0 {
		t.Fatal("swagger lists no override_fields property")
	}
	for _, phrase := range []string{"v1", "whole section", "only the listed paths", "config. prefix is optional", "does not name is ignored", "ignored_runtime_fields", "env.KEY needs an env entry", `"" clears`} {
		if !strings.Contains(runtimeOverrideFieldsDescription, phrase) {
			t.Errorf("description must mention %q", phrase)
		}
	}
}

// source_scenario_id changes how a create restores masked credentials, so the
// published contract explains it.
func TestOpenAPIDocumentsScenarioCopySource(t *testing.T) {
	raw, err := os.ReadFile("../../docs/swagger.yaml")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(string(raw), "\n")
	found := 0
	for i, line := range lines {
		if strings.TrimSpace(line) != "source_scenario_id:" {
			continue
		}
		found++
		block := strings.Join(lines[i:min(i+4, len(lines))], "\n")
		// YAML single-quoted scalars double each apostrophe.
		if !strings.Contains(block, strings.ReplaceAll(sourceScenarioIDDescription, "'", "''")) {
			t.Errorf("source_scenario_id at line %d has no description:\n%s", i+1, block)
		}
	}
	if found == 0 {
		t.Fatal("swagger lists no source_scenario_id property")
	}
}
