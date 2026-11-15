package convertutil

import (
	"strings"

	"github.com/jasonczech/apexload/pkg/dsl"
)

// HeaderValue returns the value of a header whose name matches key without
// regard to case, or "" when none does.
func HeaderValue(headers map[string]string, key string) string {
	for headerKey, value := range headers {
		if strings.EqualFold(headerKey, key) {
			return value
		}
	}
	return ""
}

// IsSOAPMessage reports whether an imported request's headers and body look
// like a SOAP message: a SOAPAction header, a SOAP 1.2 content type, an
// Envelope element, or an XML body that names SOAP.
func IsSOAPMessage(headers map[string]string, body string) bool {
	if strings.TrimSpace(HeaderValue(headers, "SOAPAction")) != "" {
		return true
	}
	contentType := strings.ToLower(strings.TrimSpace(HeaderValue(headers, "Content-Type")))
	if strings.Contains(contentType, "application/soap+xml") {
		return true
	}
	lowered := strings.ToLower(strings.TrimSpace(body))
	if strings.Contains(lowered, ":envelope") || strings.Contains(lowered, "<envelope") {
		return true
	}
	if strings.Contains(contentType, "text/xml") && lowered != "" {
		return strings.Contains(lowered, "soap")
	}
	return false
}

// SOAPMessageVersion returns "1.2" for a SOAP 1.2 content type or envelope
// namespace, "1.1" for any other SOAP message (IsSOAPMessage) and "" for a
// request that is not SOAP.
func SOAPMessageVersion(headers map[string]string, body string) string {
	contentType := strings.ToLower(strings.TrimSpace(HeaderValue(headers, "Content-Type")))
	if strings.Contains(contentType, "application/soap+xml") {
		return "1.2"
	}
	if strings.Contains(strings.ToLower(body), "http://www.w3.org/2003/05/soap-envelope") {
		return "1.2"
	}
	if IsSOAPMessage(headers, body) {
		return "1.1"
	}
	return ""
}

// ApplySOAPActionHints turns an imported HTTP request that IsSOAPMessage
// recognises into a SOAP action: a GET (or no method) becomes POST, the
// SOAPAction header, when sent, names the operation (the action name otherwise), a body
// is sent as raw XML (an empty one is generated), and a missing Content-Type
// gets the one the SOAP version expects.
func ApplySOAPActionHints(action *dsl.Action) {
	if action == nil || !IsSOAPMessage(action.Headers, action.Body) {
		return
	}
	if action.Method == "" || strings.EqualFold(action.Method, "GET") {
		action.Method = "POST"
		action.Type = "POST"
	}
	header := strings.TrimSpace(HeaderValue(action.Headers, "SOAPAction"))
	soapAction := strings.Trim(header, `"`)
	operation := action.Name
	if header != "" {
		operation = soapAction
	}
	bodyMode := "generated"
	if strings.TrimSpace(action.Body) != "" {
		bodyMode = "raw_xml"
	}
	action.SOAP = &dsl.SOAPActionConfig{
		Action:    soapAction,
		Operation: operation,
		BodyMode:  bodyMode,
	}
	if action.Headers == nil {
		action.Headers = map[string]string{}
	}
	if HeaderValue(action.Headers, "Content-Type") == "" {
		if SOAPMessageVersion(action.Headers, action.Body) == "1.2" {
			action.Headers["Content-Type"] = "application/soap+xml"
		} else {
			action.Headers["Content-Type"] = "text/xml"
		}
	}
}
