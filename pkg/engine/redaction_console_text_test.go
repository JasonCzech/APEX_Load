package engine

import (
	"strings"
	"testing"
)

// apexctl reads ConsoleTextShapeScrubbing for the text it prints itself; the
// mark must survive the layers apexctl derives (runtime override credentials,
// script literals) and never change what the config scrubs.
func TestConsoleTextShapeScrubbingFollowsTheMarkThroughDerivedConfigs(t *testing.T) {
	var unmarked *RedactionConfig
	if !unmarked.ConsoleTextShapeScrubbing() {
		t.Fatal("a nil config must keep the console shape pass")
	}
	if got := WithConsoleTextShapeScrubbing(nil, true); got != nil {
		t.Fatalf("setting on must leave a nil config nil, got %#v", got)
	}
	marked := WithConsoleTextShapeScrubbing(nil, false)
	if marked == nil || marked.ConsoleTextShapeScrubbing() {
		t.Fatal("setting off must return a config that skips the console shape pass")
	}
	if !marked.scrubsAuthoredEvidence() {
		t.Fatal("the console mark must not change run evidence scrubbing")
	}
	const overrideSecret = "synth-console-override-4417"
	withCredentials, err := WithSecretValueRedactionChecked(marked, []string{overrideSecret})
	if err != nil {
		t.Fatalf("WithSecretValueRedactionChecked: %v", err)
	}
	if withCredentials.ConsoleTextShapeScrubbing() {
		t.Fatal("a config derived for runtime override credentials lost the console mark")
	}
	if out := withCredentials.ScrubText("auth failed for " + overrideSecret); strings.Contains(out, overrideSecret) {
		t.Fatalf("runtime override credential leaked under the console mark: %s", out)
	}
	withLiterals, err := WithScriptSourcedSecretValueRedaction(withCredentials, []string{"synth-console-literal-9921"})
	if err != nil {
		t.Fatalf("WithScriptSourcedSecretValueRedaction: %v", err)
	}
	if withLiterals.ConsoleTextShapeScrubbing() {
		t.Fatal("a config derived for script literals lost the console mark")
	}
	plain, err := WithSecretValueRedactionChecked(nil, []string{overrideSecret})
	if err != nil {
		t.Fatalf("WithSecretValueRedactionChecked(nil): %v", err)
	}
	if !plain.ConsoleTextShapeScrubbing() {
		t.Fatal("an unmarked derived config must keep the console shape pass")
	}
}
