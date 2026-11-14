package engine

import (
	"testing"

	"github.com/jasonczech/apexload/pkg/protocol"
)

func evidenceWarnings(evidence map[string]any) []string {
	switch typed := evidence["warnings"].(type) {
	case []string:
		return typed
	case []any:
		out := make([]string, 0, len(typed))
		for _, item := range typed {
			if text, ok := item.(string); ok {
				out = append(out, text)
			}
		}
		return out
	}
	return nil
}

// A debugger event whose screenshot is dropped because the run holds secret
// material says why in its evidence warnings; an event without a screenshot,
// or a run without secret material, gets no such warning.
func TestReplayEventScreenshotWithheldForRunSecretsReportsWhy(t *testing.T) {
	config, err := WithSecretValueRedactionChecked(nil, []string{"PLATFORM-SCREEN-SECRET-77"})
	if err != nil {
		t.Fatal(err)
	}
	shared := map[string]any{"protocol": "browser", "warnings": []string{"browser_network_tasks_dropped"}}
	event := &ReplayActionEvent{Screenshot: "iVBORw0KGgo=", ProtocolEvidence: shared}
	scrubReplayActionEvent(event, config)
	if event.Screenshot != "" {
		t.Fatal("screenshot kept in a run with secret material")
	}
	warnings := evidenceWarnings(event.ProtocolEvidence)
	if len(warnings) != 2 || warnings[0] != "browser_network_tasks_dropped" || warnings[1] != protocol.WarningBrowserScreenshotUnavailableRuntimeSecrets {
		t.Fatalf("warnings = %v", warnings)
	}
	if got := evidenceWarnings(shared); len(got) != 1 {
		t.Fatalf("the source evidence map was changed: %v", got)
	}

	noScreenshot := &ReplayActionEvent{}
	scrubReplayActionEvent(noScreenshot, config)
	if len(evidenceWarnings(noScreenshot.ProtocolEvidence)) != 0 {
		t.Fatalf("an event without a screenshot reports one withheld: %v", noScreenshot.ProtocolEvidence)
	}

	plain := &ReplayActionEvent{Screenshot: "iVBORw0KGgo="}
	scrubReplayActionEvent(plain, nil)
	if plain.Screenshot == "" || len(evidenceWarnings(plain.ProtocolEvidence)) != 0 {
		t.Fatalf("a run without secret material lost its screenshot or got a warning: %+v", plain.ProtocolEvidence)
	}
}
