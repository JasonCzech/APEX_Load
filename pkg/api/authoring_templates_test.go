package api

import "testing"

// Every SOAP starter stamps fault_handling.fail_on_fault explicitly true, so a
// script made from it fails an action that returns a SOAP Fault (the runtime
// default, nil, passes it).
func TestAuthoringTemplateSOAPStampsFailOnFault(t *testing.T) {
	soapTemplates := 0
	for _, template := range authoringTemplateCatalog() {
		if template.Script.Protocol != "soap" {
			continue
		}
		soapTemplates++
		if failOnFault := template.Script.Config.SOAP.FaultHandling.FailOnFault; failOnFault == nil || !*failOnFault {
			t.Errorf("%s: fault_handling.fail_on_fault = %v, want explicit true", template.ID, failOnFault)
		}
	}
	if soapTemplates == 0 {
		t.Fatal("the authoring catalog has no SOAP template")
	}
}
