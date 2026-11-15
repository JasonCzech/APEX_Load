package api

import (
	"strings"
	"testing"
)

func TestArchiveReportsDroppedScriptSourcedRedaction(t *testing.T) {
	writer := &runArchiveWriter{manifest: RunArchiveManifest{}}
	writer.SetScriptSourcedRedactionDropped([]string{"checkout", "browse"})
	writer.SetScriptSourcedRedactionDropped([]string{"checkout"})
	manifest := writer.manifest
	if got := strings.Join(manifest.ScriptSourcedRedactionDroppedGroups, ","); got != "browse,checkout" {
		t.Fatalf("manifest dropped groups = %q", got)
	}
	report := &RunArchiveReport{Manifest: &manifest, Overview: RunArchiveOverview{Transactions: 2, Telemetry: &RunArchiveTelemetrySummary{Samples: 1}}}
	score := buildRunArchiveCompletenessScoreFromCounts(&manifest, report, 0, 0, 1)
	var messages []string
	for _, finding := range score.Findings {
		if finding.Dimension == "redaction" {
			if finding.Severity != "warning" {
				t.Fatalf("redaction finding severity = %q, want warning", finding.Severity)
			}
			messages = append(messages, finding.Message)
		}
	}
	if len(messages) != 2 || !strings.Contains(messages[0], `group "browse"`) || !strings.Contains(messages[1], "Secret-store values remain redacted") {
		t.Fatalf("redaction findings = %q", messages)
	}

	clean := RunArchiveManifest{}
	for _, finding := range buildRunArchiveCompletenessScoreFromCounts(&clean, &RunArchiveReport{Manifest: &clean}, 0, 0, 1).Findings {
		if finding.Dimension == "redaction" {
			t.Fatalf("a run without a drop reported %q", finding.Message)
		}
	}
}
