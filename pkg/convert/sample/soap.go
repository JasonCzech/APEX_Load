package sample

// soap.go — split from converter.go (same package, behavior-preserving).

import (
	"fmt"

	"github.com/jasonczech/apexload/pkg/convert/convertutil"
	"github.com/jasonczech/apexload/pkg/dsl"
)

func applySOAPSampleProtocol(script *dsl.Script, warnings *[]string) {
	if script == nil || len(script.Actions) == 0 {
		return
	}
	soapCount := 0
	soapVersion := ""
	for _, action := range script.Actions {
		if action.SOAP == nil {
			continue
		}
		soapCount++
		if version := convertutil.SOAPMessageVersion(action.Headers, action.Body); version == "1.2" {
			soapVersion = "1.2"
		} else if soapVersion == "" {
			soapVersion = "1.1"
		}
	}
	if soapCount == 0 {
		return
	}
	if soapCount != len(script.Actions) {
		*warnings = append(*warnings, fmt.Sprintf("detected %d SOAP-style samples and %d non-SOAP samples; keeping HTTP protocol because the imported sample set is mixed", soapCount, len(script.Actions)-soapCount))
		return
	}
	if soapVersion == "" {
		soapVersion = "1.1"
	}
	script.Protocol = "soap"
	script.Config.SOAP = dsl.SOAPConfig{
		Version: soapVersion,
		FaultHandling: dsl.SOAPFaultHandlingConfig{
			FailOnFault: dsl.BoolPtr(true),
		},
	}
}
