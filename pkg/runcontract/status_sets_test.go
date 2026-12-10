package runcontract

import (
	"regexp"
	"testing"
)

var canonicalStatusWord = regexp.MustCompile(`^[A-Z][A-Z_]*$`)

// TestRunStatusSetsAreCanonicalAndDistinct pins the registry's shape: storage
// compares tests.status to these values directly, so every value must already
// be in canonical form, and names must be unique so errors identify a set.
func TestRunStatusSetsAreCanonicalAndDistinct(t *testing.T) {
	names := map[string]bool{}
	for _, set := range RegisteredRunStatusSets() {
		if set.Name() == "" || names[set.Name()] {
			t.Fatalf("status set name %q is empty or duplicated", set.Name())
		}
		names[set.Name()] = true
		values := set.Values()
		if len(values) == 0 {
			t.Fatalf("status set %s is empty", set.Name())
		}
		seen := map[string]bool{}
		for _, value := range values {
			if !canonicalStatusWord.MatchString(value) || CanonicalTestStatus(value) != value {
				t.Fatalf("status set %s value %q is not canonical", set.Name(), value)
			}
			if seen[value] {
				t.Fatalf("status set %s repeats %q", set.Name(), value)
			}
			seen[value] = true
		}
	}
}

func TestStatusSetValuesAreACopy(t *testing.T) {
	values := TerminalRunStatuses.Values()
	values[0] = "RUNNING"
	if TerminalRunStatuses.Contains("RUNNING") || !TerminalRunStatuses.Contains("COMPLETE") {
		t.Fatal("mutating Values() changed the registered set")
	}
}

func TestStatusSetContainsIsCaseInsensitive(t *testing.T) {
	for _, status := range []string{"COMPLETE", "complete", " Failed ", "ABORTED\t"} {
		if !IsTerminalTestStatus(status) {
			t.Fatalf("IsTerminalTestStatus(%q) = false", status)
		}
	}
	for _, status := range []string{"", "RUNNING", "STOPPED", "COMPLETED"} {
		if IsTerminalTestStatus(status) {
			t.Fatalf("IsTerminalTestStatus(%q) = true", status)
		}
	}
	if got := CanonicalTestStatus("  running\n"); got != "RUNNING" {
		t.Fatalf("CanonicalTestStatus = %q", got)
	}
}

// TestRunStatusSetRelationships pins the documented relations between sets so
// an edit to one is noticed where another was defined in its terms.
func TestRunStatusSetRelationships(t *testing.T) {
	subset := func(inner, outer StatusSet) {
		t.Helper()
		for _, value := range inner.Values() {
			if !outer.Contains(value) {
				t.Fatalf("%s value %s is not in %s", inner.Name(), value, outer.Name())
			}
		}
	}
	subset(ExecutingRunStatuses, LoadGeneratingRunStatuses)
	subset(LoadGeneratingRunStatuses, ActiveRunStatuses)
	subset(PreExecutionRunStatuses, ActiveRunStatuses)
	subset(CollectingRunStatuses, ExecutingRunStatuses)
	subset(MonitorReferenceHoldingRunStatuses, ExecutingRunStatuses)
	subset(TerminalRunStatuses, ThresholdIncidentClosingRunStatuses)
	subset(TerminalRunStatuses, CapacityReleasingRunStatuses)
	subset(TerminalRunStatuses, IdleLeaseReleasableRunStatuses)
	for _, value := range PreExecutionRunStatuses.Values() {
		if LoadGeneratingRunStatuses.Contains(value) {
			t.Fatalf("pre-execution status %s overlaps load-generating", value)
		}
	}
	if len(PreExecutionRunStatuses.Values())+len(LoadGeneratingRunStatuses.Values()) != len(ActiveRunStatuses.Values()) {
		t.Fatal("ActiveRunStatuses must partition into PreExecutionRunStatuses + LoadGeneratingRunStatuses")
	}
	for _, value := range TerminalRunStatuses.Values() {
		if ActiveRunStatuses.Contains(value) {
			t.Fatalf("terminal status %s is also active", value)
		}
	}
	if len(LoadGeneratingRunStatuses.Values()) != len(ExecutingRunStatuses.Values())+1 || !LoadGeneratingRunStatuses.Contains("SHAKEOUT") {
		t.Fatal("load-generating must be executing plus SHAKEOUT")
	}
}
