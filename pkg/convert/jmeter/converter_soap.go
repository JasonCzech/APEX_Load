package jmeter

// converter_soap.go — split from converter.go (same package, behavior-preserving).

import (
	"fmt"
	"strings"

	"github.com/jasonczech/apexload/pkg/dsl"
)

func applySOAPProtocolHints(script *dsl.Script, warnings *[]string, threadName string) {
	if script == nil || len(script.Actions) == 0 {
		return
	}
	counts := soapSamplerCounts{}
	// Once Only Controller children import into init, and control containers
	// (Loop, If, While) hold their samplers in nested steps: every sampler
	// the script can send decides whether the group is SOAP-only.
	counts.visit(script.Init)
	counts.visit(script.Actions)
	counts.visit(script.Teardown)
	soapCount, samplerCount, soapVersion := counts.soap, counts.samplers, counts.version
	if soapCount == 0 {
		return
	}
	if soapCount != samplerCount {
		*warnings = append(*warnings, fmt.Sprintf("%s: detected %d SOAP-style samplers and %d non-SOAP samplers; keeping HTTP protocol because the imported thread group is mixed", threadName, soapCount, samplerCount-soapCount))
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

type soapSamplerCounts struct {
	soap     int
	samplers int
	version  string
}

func (counts *soapSamplerCounts) visit(actions []dsl.Action) {
	for _, action := range actions {
		if action.Control != nil || strings.HasPrefix(action.Type, "control_") {
			// A control container is not a sampler; its branches are.
			for _, branch := range action.Control.ActionBranches() {
				counts.visit(branch.Actions)
			}
			continue
		}
		// Import review placeholders (thread-group error policy, shaping and
		// other source-review gates) are not samplers and never dispatch, so
		// they must not make a SOAP-only thread group look mixed. A placeholder
		// that stands for a sampler (an unsupported sampler, or scripting that
		// did not translate) is a non-SOAP sampler and still counts.
		if action.Type == "review_required" && !jmeterSamplerPlaceholder(action) {
			continue
		}
		counts.samplers++
		if action.SOAP == nil {
			continue
		}
		counts.soap++
		if version := detectSOAPVersionFromAction(action); version == "1.2" {
			counts.version = "1.2"
		} else if counts.version == "" {
			counts.version = "1.1"
		}
	}
}

// jmeterSamplerPlaceholder reports whether a review placeholder stands in for
// a source sampler rather than for a non-sampler gate.
func jmeterSamplerPlaceholder(action dsl.Action) bool {
	actions := []dsl.Action{action}
	for _, reason := range []string{"unsupported_jmeter_sampler", "unsupported_source_script", "partially_translated_source_script"} {
		if hasJMeterReviewReason(actions, reason) {
			return true
		}
	}
	return false
}

func applySOAPSamplerHints(action *dsl.Action) {
	if action == nil || !isSOAPAction(action) {
		return
	}
	if action.Method == "" || strings.EqualFold(action.Method, "GET") {
		action.Method = "POST"
		action.Type = "POST"
	}
	soapAction := strings.TrimSpace(firstHeaderValue(action.Headers, "SOAPAction"))
	operation := action.Name
	if soapAction != "" {
		operation = strings.Trim(soapAction, `"`)
	}
	bodyMode := "generated"
	if strings.TrimSpace(action.Body) != "" {
		bodyMode = "raw_xml"
	}
	action.SOAP = &dsl.SOAPActionConfig{
		Action:    strings.Trim(soapAction, `"`),
		Operation: operation,
		BodyMode:  bodyMode,
	}
	if action.Headers == nil {
		action.Headers = map[string]string{}
	}
	if firstHeaderValue(action.Headers, "Content-Type") == "" {
		if detectSOAPVersionFromAction(*action) == "1.2" {
			action.Headers["Content-Type"] = "application/soap+xml"
		} else {
			action.Headers["Content-Type"] = "text/xml"
		}
	}
}

func isSOAPAction(action *dsl.Action) bool {
	if action == nil {
		return false
	}
	if strings.TrimSpace(firstHeaderValue(action.Headers, "SOAPAction")) != "" {
		return true
	}
	contentType := strings.ToLower(strings.TrimSpace(firstHeaderValue(action.Headers, "Content-Type")))
	if strings.Contains(contentType, "application/soap+xml") {
		return true
	}
	body := strings.ToLower(strings.TrimSpace(action.Body))
	if strings.Contains(body, ":envelope") || strings.Contains(body, "<envelope") {
		return true
	}
	if strings.Contains(contentType, "text/xml") && body != "" {
		return strings.Contains(body, "soap") || strings.Contains(body, "<envelope")
	}
	return false
}

func detectSOAPVersionFromAction(action dsl.Action) string {
	contentType := strings.ToLower(strings.TrimSpace(firstHeaderValue(action.Headers, "Content-Type")))
	if strings.Contains(contentType, "application/soap+xml") {
		return "1.2"
	}
	body := strings.ToLower(strings.TrimSpace(action.Body))
	if strings.Contains(body, "http://www.w3.org/2003/05/soap-envelope") {
		return "1.2"
	}
	if isSOAPAction(&action) {
		return "1.1"
	}
	return ""
}

func firstHeaderValue(headers map[string]string, key string) string {
	for headerKey, value := range headers {
		if strings.EqualFold(headerKey, key) {
			return value
		}
	}
	return ""
}
