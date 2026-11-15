package convertutil

import (
	"testing"

	"github.com/jasonczech/apexload/pkg/dsl"
)

func TestSOAPMessageDetectionAndVersion(t *testing.T) {
	for _, tc := range []struct {
		name    string
		headers map[string]string
		body    string
		want    string
	}{
		{"soapaction header any case", map[string]string{"soapaction": `"urn:Get"`}, "", "1.1"},
		{"blank soapaction is not soap", map[string]string{"SOAPAction": "  "}, "", ""},
		{"soap 1.2 content type", map[string]string{"Content-Type": "application/soap+xml; charset=utf-8"}, "", "1.2"},
		{"prefixed envelope", nil, `<soapenv:Envelope xmlns:soapenv="http://schemas.xmlsoap.org/soap/envelope/"/>`, "1.1"},
		{"unprefixed envelope", nil, `<Envelope/>`, "1.1"},
		{"soap 1.2 namespace", nil, `<env:Envelope xmlns:env="http://www.w3.org/2003/05/soap-envelope"/>`, "1.2"},
		{"text/xml naming soap", map[string]string{"Content-Type": "text/xml"}, `<x>soap</x>`, "1.1"},
		{"plain text/xml", map[string]string{"Content-Type": "text/xml"}, `<order/>`, ""},
		{"json", map[string]string{"Content-Type": "application/json"}, `{"soap":1}`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := SOAPMessageVersion(tc.headers, tc.body); got != tc.want {
				t.Fatalf("SOAPMessageVersion = %q, want %q", got, tc.want)
			}
			if got := IsSOAPMessage(tc.headers, tc.body); got != (tc.want != "") {
				t.Fatalf("IsSOAPMessage = %v, want %v", got, tc.want != "")
			}
		})
	}
}

func TestApplySOAPActionHints(t *testing.T) {
	action := &dsl.Action{Name: "fallback", Method: "GET", Type: "GET", Headers: map[string]string{"SOAPAction": `"urn:GetQuote"`}, Body: `<x/>`}
	ApplySOAPActionHints(action)
	if action.Method != "POST" || action.Type != "POST" {
		t.Fatalf("method/type = %q/%q, want POST", action.Method, action.Type)
	}
	if action.SOAP == nil || action.SOAP.Action != "urn:GetQuote" || action.SOAP.Operation != "urn:GetQuote" || action.SOAP.BodyMode != "raw_xml" {
		t.Fatalf("soap = %#v", action.SOAP)
	}
	if action.Headers["Content-Type"] != "text/xml" {
		t.Fatalf("content type = %q, want text/xml", action.Headers["Content-Type"])
	}

	v12 := &dsl.Action{Name: "Op", Method: "PUT", Body: `<e:Envelope xmlns:e="http://www.w3.org/2003/05/soap-envelope"/>`}
	ApplySOAPActionHints(v12)
	if v12.Method != "PUT" || v12.SOAP == nil || v12.SOAP.Operation != "Op" || v12.Headers["Content-Type"] != "application/soap+xml" {
		t.Fatalf("soap 1.2 action = %#v", v12)
	}

	plain := &dsl.Action{Name: "json", Method: "GET", Headers: map[string]string{"Content-Type": "application/json"}}
	ApplySOAPActionHints(plain)
	if plain.SOAP != nil || plain.Method != "GET" {
		t.Fatalf("non-SOAP action changed: %#v", plain)
	}
}
