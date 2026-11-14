package jmeter

import (
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/dsl"
)

// soapSamplerBlock is the SOAP sampler (and its hashTree) of sampleSOAPJMX.
func soapSamplerBlock(t *testing.T) string {
	t.Helper()
	start := strings.Index(sampleSOAPJMX, "<HTTPSamplerProxy")
	end := strings.Index(sampleSOAPJMX, "</HTTPSamplerProxy>")
	if start < 0 || end < 0 {
		t.Fatal("fixture has no SOAP sampler")
	}
	block := sampleSOAPJMX[start : end+len("</HTTPSamplerProxy>")]
	return block + "\n\t\t\t\t<hashTree/>"
}

func loopControllerAround(body string) string {
	return `<LoopController testname="Repeat" enabled="true">
					<stringProp name="LoopController.loops">2</stringProp>
				</LoopController>
				<hashTree>
				` + body + `
				</hashTree>`
}

func TestSOAPSamplersInsideLoopControllerPromoteToSOAP(t *testing.T) {
	sampler := soapSamplerBlock(t)
	cases := map[string]string{
		"loop only":         loopControllerAround(sampler),
		"loop next to flat": sampler + "\n\t\t\t\t" + loopControllerAround(sampler),
	}
	for name, replacement := range cases {
		t.Run(name, func(t *testing.T) {
			source := strings.Replace(sampleSOAPJMX, sampler, replacement, 1)
			if source == sampleSOAPJMX {
				t.Fatal("fixture edit did not apply")
			}
			result, err := ConvertJMX([]byte(source), ConvertOptions{FileName: "soap.jmx", IncludeAssertions: true})
			if err != nil {
				t.Fatal(err)
			}
			script := result.Scripts[0]
			hasLoop := false
			for _, action := range script.Actions {
				hasLoop = hasLoop || action.Type == "control_loop"
			}
			if !hasLoop {
				t.Fatalf("fixture: want a control_loop action: %+v", script.Actions)
			}
			if script.Protocol != "soap" {
				t.Fatalf("protocol = %q, want soap (warnings %q)", script.Protocol, result.Warnings)
			}
			if script.Config.SOAP.FaultHandling.FailOnFault == nil || !*script.Config.SOAP.FaultHandling.FailOnFault {
				t.Fatalf("fail_on_fault = %v, want explicit true", script.Config.SOAP.FaultHandling.FailOnFault)
			}
			for _, warning := range result.Warnings {
				if strings.Contains(warning, "non-SOAP samplers") {
					t.Fatalf("unexpected mixed warning: %q", warning)
				}
			}
		})
	}
}

func TestSOAPPromotionCountsNestedNonSOAPSamplers(t *testing.T) {
	soap := dsl.Action{Name: "soap", Type: "POST", SOAP: &dsl.SOAPActionConfig{Action: "urn:Op"}, Body: "<soapenv:Envelope/>"}
	plain := dsl.Action{Name: "plain", Type: "GET"}
	cases := map[string]*dsl.Script{
		"loop body": {Protocol: "http", Actions: []dsl.Action{{
			Name: "Repeat", Type: "control_loop",
			Control: &dsl.ControlFlow{Count: 2, Steps: []dsl.Action{soap, plain}},
		}}},
		"if else branch": {Protocol: "http", Actions: []dsl.Action{soap, {
			Name: "Branch", Type: "control_if",
			Control: &dsl.ControlFlow{Condition: &dsl.Condition{Left: "a", Op: "eq", Right: "a"}, Else: []dsl.Action{plain}},
		}}},
		"once-only init": {Protocol: "http", Init: []dsl.Action{plain}, Actions: []dsl.Action{soap}},
	}
	for name, script := range cases {
		t.Run(name, func(t *testing.T) {
			var warnings []string
			applySOAPProtocolHints(script, &warnings, "Group")
			if script.Protocol != "http" {
				t.Fatalf("protocol = %q, want http for a mixed group", script.Protocol)
			}
			if len(warnings) != 1 || !strings.Contains(warnings[0], "1 SOAP-style samplers and 1 non-SOAP samplers") {
				t.Fatalf("warnings = %q, want one mixed warning counting 1 non-SOAP sampler", warnings)
			}
		})
	}
}
