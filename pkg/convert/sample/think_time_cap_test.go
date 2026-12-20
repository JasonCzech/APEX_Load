package sample

import (
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/dsl"
)

// Folded background requests and socket steps add to a step's pause after
// the per-step pause is set, so the cap runs over the whole script, nested
// steps included.
func TestCapRecordedPausesCoversEveryStep(t *testing.T) {
	long := dsl.ThinkTimeConfig{Type: "fixed", MeanMs: 2 * maxRecordedPauseMs}
	script := &dsl.Script{
		Init:     []dsl.Action{{Name: "init", ThinkTime: long}},
		Actions:  []dsl.Action{{Name: "ok", ThinkTime: dsl.ThinkTimeConfig{Type: "fixed", MeanMs: 1500}}, {Name: "loop", Control: &dsl.ControlFlow{Steps: []dsl.Action{{Name: "inner", ThinkTime: long}}, Cases: []dsl.SwitchCase{{Steps: []dsl.Action{{Name: "case", ThinkTime: long}}}}}}},
		Teardown: []dsl.Action{{Name: "teardown", ThinkTime: long}},
	}
	if got := capRecordedPauses(script); got != 4 {
		t.Fatalf("capped = %d, want 4", got)
	}
	if script.Init[0].ThinkTime.MeanMs != maxRecordedPauseMs || script.Actions[1].Control.Steps[0].ThinkTime.MeanMs != maxRecordedPauseMs || script.Actions[1].Control.Cases[0].Steps[0].ThinkTime.MeanMs != maxRecordedPauseMs || script.Teardown[0].ThinkTime.MeanMs != maxRecordedPauseMs {
		t.Fatalf("script = %#v, want every long pause capped", script)
	}
	if script.Actions[0].ThinkTime.MeanMs != 1500 {
		t.Fatal("a short pause changed")
	}
	if warning := cappedPausesWarning(4); !strings.Contains(warning, "4 recorded pauses longer than an hour") {
		t.Fatalf("warning = %q", warning)
	}
	if cappedPausesWarning(0) != "" {
		t.Fatal("warning with nothing capped")
	}
}
