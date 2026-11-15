package api

import (
	"testing"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/engine"
)

func redactRunEvidenceFlag(value bool) *bool { return &value }

func scriptWithRunEvidenceRedaction(redact *bool) *dsl.Script {
	script := &dsl.Script{}
	script.Config.Log.Level = "standard"
	script.Config.Log.RedactRunEvidence = redact
	return script
}

// A whole log section that does not state redact_run_evidence leaves the
// layer below's choice in place; only an explicit false turns it off.
func TestWholeLogSectionWithoutRedactFlagKeepsScriptRunEvidenceRedaction(t *testing.T) {
	logWithout := func() *dsl.LogConfig { return &dsl.LogConfig{Level: "extended"} }
	logOff := func() *dsl.LogConfig {
		return &dsl.LogConfig{Level: "extended", RedactRunEvidence: redactRunEvidenceFlag(false)}
	}
	cases := []struct {
		name     string
		scenario *RuntimeSettingsOverride
		group    *RuntimeSettingsOverride
		script   *bool
		want     bool
	}{
		{name: "group v1 log section without the flag", group: &RuntimeSettingsOverride{Log: logWithout()}, script: redactRunEvidenceFlag(true), want: true},
		{name: "scenario v1 log section without the flag", scenario: &RuntimeSettingsOverride{Log: logWithout()}, script: redactRunEvidenceFlag(true), want: true},
		{name: "partial row listing log without the flag", group: &RuntimeSettingsOverride{OverrideFields: []string{"log"}, Log: logWithout()}, script: redactRunEvidenceFlag(true), want: true},
		{name: "scenario partial log under group v1 log", scenario: &RuntimeSettingsOverride{OverrideFields: []string{"log"}, Log: logWithout()}, group: &RuntimeSettingsOverride{Log: logWithout()}, script: redactRunEvidenceFlag(true), want: true},
		{name: "scenario turns it on, group v1 log section is silent", scenario: &RuntimeSettingsOverride{Log: &dsl.LogConfig{RedactRunEvidence: redactRunEvidenceFlag(true)}}, group: &RuntimeSettingsOverride{Log: logWithout()}, want: true},
		{name: "scenario partial turns it on, group partial log is silent", scenario: &RuntimeSettingsOverride{OverrideFields: []string{"log.redact_run_evidence"}, Log: &dsl.LogConfig{RedactRunEvidence: redactRunEvidenceFlag(true)}}, group: &RuntimeSettingsOverride{OverrideFields: []string{"log"}, Log: logWithout()}, want: true},
		{name: "group v1 log section with explicit false", group: &RuntimeSettingsOverride{Log: logOff()}, script: redactRunEvidenceFlag(true), want: false},
		{name: "scenario v1 log section with explicit false", scenario: &RuntimeSettingsOverride{Log: logOff()}, script: redactRunEvidenceFlag(true), want: false},
		{name: "partial row listing log with explicit false", group: &RuntimeSettingsOverride{OverrideFields: []string{"log"}, Log: logOff()}, script: redactRunEvidenceFlag(true), want: false},
		{name: "partial row listing log.level", group: &RuntimeSettingsOverride{OverrideFields: []string{"log.level"}, Log: logWithout()}, script: redactRunEvidenceFlag(true), want: true},
		{name: "log_level alias", group: &RuntimeSettingsOverride{LogLevel: "extended"}, script: redactRunEvidenceFlag(true), want: true},
		{name: "script off, silent section stays off", group: &RuntimeSettingsOverride{Log: logWithout()}, want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			script := scriptWithRunEvidenceRedaction(tc.script)
			if err := applyRuntimeOverrides(script, mergeRuntimeSettings(tc.scenario, tc.group)); err != nil {
				t.Fatalf("applyRuntimeOverrides: %v", err)
			}
			if got := engine.ScriptRedactsRunEvidence(script); got != tc.want {
				t.Fatalf("ScriptRedactsRunEvidence = %v, want %v", got, tc.want)
			}
			if tc.group != nil && tc.group.Log != nil && script.Config.Log.Level != tc.group.Log.Level {
				t.Fatalf("log level = %q, want the section's extended", script.Config.Log.Level)
			}
		})
	}
}
