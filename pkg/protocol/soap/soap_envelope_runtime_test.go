package soap

import (
	"context"
	"encoding/xml"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/protocol"
)

const soap11EnvelopeNS = "http://schemas.xmlsoap.org/soap/envelope/"

func newSOAPTestAdapter(t *testing.T, cfg map[string]any) *SOAP {
	t.Helper()
	s := &SOAP{}
	if err := s.Init(context.Background(), cfg); err != nil {
		t.Fatalf("Init: %v", err)
	}
	t.Cleanup(func() { _ = s.Teardown(context.Background()) })
	return s
}

// SOAP 1.1 must send a SOAPAction authored in the script default headers or
// the action header list when soap.action is empty, as it already does for
// Content-Type and Accept; soap.action still wins, and with no authored value
// the required header is sent empty.
func TestSOAP11SendsSOAPActionFromAuthoredHeadersWhenActionIsEmpty(t *testing.T) {
	enabled := true
	disabled := false
	cases := []struct {
		name       string
		initConfig map[string]any
		action     protocol.Action
		want       string
	}{
		{
			name:       "config default_headers map",
			initConfig: map[string]any{"default_headers": map[string]string{"soapaction": "urn:FromDefaults"}},
			want:       "urn:FromDefaults",
		},
		{
			name: "config default_header_list",
			initConfig: map[string]any{"default_header_list": protocol.HeaderList{
				{Name: "SOAPAction", Value: `"urn:FromDefaultList"`, Enabled: &enabled},
			}},
			want: `"urn:FromDefaultList"`,
		},
		{
			name: "action header_list",
			action: protocol.Action{HeaderList: protocol.HeaderList{
				{Name: "SOAPAction", Value: "urn:FromActionList", Enabled: &enabled},
			}},
			want: "urn:FromActionList",
		},
		{
			name:       "soap.action wins over a default",
			initConfig: map[string]any{"default_headers": map[string]string{"SOAPAction": "urn:FromDefaults"}},
			action:     protocol.Action{SOAP: &protocol.SOAPActionConfig{Action: "urn:FromAction"}},
			want:       `"urn:FromAction"`,
		},
		{
			name: "disabled default_header_list entry",
			initConfig: map[string]any{"default_header_list": protocol.HeaderList{
				{Name: "SOAPAction", Value: "urn:Disabled", Enabled: &disabled},
			}},
			want: `""`,
		},
		{
			name: "no authored SOAPAction",
			want: `""`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got []string
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				got = r.Header.Values("SOAPAction")
				w.Header().Set("Content-Type", "text/xml")
				_, _ = io.WriteString(w, `<Envelope><Body><Pong/></Body></Envelope>`)
			}))
			defer ts.Close()
			cfg := map[string]any{"base_url": ts.URL}
			for k, v := range tc.initConfig {
				cfg[k] = v
			}
			s := newSOAPTestAdapter(t, cfg)
			action := tc.action
			action.Name = "Call"
			action.Target = "/ws"
			action.Body = []byte(`<Envelope><Body><Ping/></Body></Envelope>`)
			result, err := s.Execute(context.Background(), &action)
			if err != nil || !result.Success {
				t.Fatalf("Execute: err=%v result=%#v", err, result)
			}
			if len(got) != 1 || got[0] != tc.want {
				t.Fatalf("SOAPAction on the wire = %q, want [%q]", got, tc.want)
			}
		})
	}
}

// A default-namespace (unprefixed) envelope gets the WS-Security header in an
// unprefixed Header; a payload element named Header inside the Body is not
// used as the envelope header.
func TestSOAPWSSecurityIsInsertedIntoUnprefixedEnvelopes(t *testing.T) {
	cases := []struct {
		name string
		body string
	}{
		{name: "no header", body: `<Envelope xmlns="` + soap11EnvelopeNS + `"><Body><Ping/></Body></Envelope>`},
		{name: "self-closing header", body: `<Envelope xmlns="` + soap11EnvelopeNS + `"><Header/><Body><Ping/></Body></Envelope>`},
		{name: "payload Header element only", body: `<Envelope xmlns="` + soap11EnvelopeNS + `"><Body><Order><Header>x</Header></Order></Body></Envelope>`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var wire string
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				b, _ := io.ReadAll(r.Body)
				wire = string(b)
				w.Header().Set("Content-Type", "text/xml")
				_, _ = io.WriteString(w, `<Envelope><Body><Pong/></Body></Envelope>`)
			}))
			defer ts.Close()
			s := newSOAPTestAdapter(t, map[string]any{
				"base_url":                  ts.URL,
				"soap_ws_security_username": "svc",
				"soap_ws_security_password": "pw",
			})
			result, err := s.Execute(context.Background(), &protocol.Action{Name: "Call", Target: "/ws", Body: []byte(tc.body)})
			if err != nil || !result.Success {
				t.Fatalf("Execute: err=%v result=%#v", err, result)
			}
			if !strings.Contains(wire, `<Header><wsse:Security`) || strings.Index(wire, "<wsse:Security") > strings.Index(wire, "<Body") {
				t.Fatalf("wire body lacks an envelope Header with wsse:Security before the Body: %s", wire)
			}
			if strings.Count(wire, "<wsse:Security") != 1 {
				t.Fatalf("wsse:Security inserted %d times: %s", strings.Count(wire, "<wsse:Security"), wire)
			}
			if err := xml.Unmarshal([]byte(wire), new(struct{})); err != nil {
				t.Fatalf("wire body is not well-formed XML: %v: %s", err, wire)
			}
		})
	}
}

// When WS-Security is configured but the header cannot be added, the action
// fails with an explicit message and no request is sent.
func TestSOAPWSSecurityFailsTheActionWhenTheHeaderCannotBeAdded(t *testing.T) {
	cases := []struct {
		name   string
		action protocol.Action
		nonce  func() ([]byte, error)
		want   string
	}{
		{name: "non-envelope raw body", action: protocol.Action{Body: []byte(`<Ping/>`)}, want: "not a SOAP envelope"},
		{name: "empty generated body", action: protocol.Action{SOAP: &protocol.SOAPActionConfig{BodyMode: "generated"}}, want: "not a SOAP envelope"},
		{name: "envelope without a Body", action: protocol.Action{Body: []byte(`<soapenv:Envelope xmlns:soapenv="` + soap11EnvelopeNS + `"></soapenv:Envelope>`)}, want: "not a SOAP envelope"},
		{
			name:   "nonce source fails",
			action: protocol.Action{Body: []byte(`<soapenv:Envelope xmlns:soapenv="` + soap11EnvelopeNS + `"><soapenv:Body><Ping/></soapenv:Body></soapenv:Envelope>`)},
			nonce:  func() ([]byte, error) { return nil, errors.New("entropy unavailable") },
			want:   "WS-Security header could not be built",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			requests := 0
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests++
				_, _ = io.WriteString(w, `<Envelope><Body><Pong/></Body></Envelope>`)
			}))
			defer ts.Close()
			s := &SOAP{nonceGenerator: tc.nonce}
			if err := s.Init(context.Background(), map[string]any{
				"base_url":                       ts.URL,
				"soap_ws_security_username":      "svc",
				"soap_ws_security_password":      "pw",
				"soap_ws_security_password_type": "digest",
			}); err != nil {
				t.Fatalf("Init: %v", err)
			}
			defer func() { _ = s.Teardown(context.Background()) }()
			action := tc.action
			action.Name = "Call"
			action.Target = "/ws"
			result, err := s.Execute(context.Background(), &action)
			if err != nil {
				t.Fatalf("Execute: %v", err)
			}
			if result.Success || !strings.Contains(result.ErrorMessage, tc.want) {
				t.Fatalf("result = success %v, message %q; want a failure naming %q", result.Success, result.ErrorMessage, tc.want)
			}
			if requests != 0 {
				t.Fatalf("server received %d requests, want none", requests)
			}
		})
	}
}

// The engine always supplies RedactedBody (equal to Body when nothing is
// redacted) and, with authored headers, RedactedHeaders. The redacted error
// snapshot must still show the envelope that was sent, with the evidence
// WS-Security header and the SOAP default headers.
func TestSOAPRedactedSnapshotShowsTheShapedEnvelope(t *testing.T) {
	cases := []struct {
		name   string
		action protocol.Action
	}{
		{
			name: "generated fragment",
			action: protocol.Action{
				Body:            []byte(`<tns:id>42</tns:id>`),
				RedactedBody:    []byte(`<tns:id>42</tns:id>`),
				Headers:         map[string]string{"X-Trace": "abc"},
				RedactedHeaders: map[string]string{"X-Trace": "abc"},
				SOAP:            &protocol.SOAPActionConfig{BodyMode: "generated", Action: "urn:GetOrder", Operation: "tns:GetOrder"},
			},
		},
		{
			name: "raw_xml envelope",
			action: protocol.Action{
				Body:            []byte(`<soapenv:Envelope xmlns:soapenv="` + soap11EnvelopeNS + `"><soapenv:Body><GetOrder/></soapenv:Body></soapenv:Envelope>`),
				RedactedBody:    []byte(`<soapenv:Envelope xmlns:soapenv="` + soap11EnvelopeNS + `"><soapenv:Body><GetOrder/></soapenv:Body></soapenv:Envelope>`),
				Headers:         map[string]string{"X-Trace": "abc"},
				RedactedHeaders: map[string]string{"X-Trace": "abc"},
				SOAP:            &protocol.SOAPActionConfig{BodyMode: "raw_xml", Action: "urn:GetOrder"},
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/xml")
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = io.WriteString(w, `<soapenv:Envelope xmlns:soapenv="`+soap11EnvelopeNS+`"><soapenv:Body><soapenv:Fault><faultcode>soapenv:Server</faultcode><faultstring>boom</faultstring></soapenv:Fault></soapenv:Body></soapenv:Envelope>`)
			}))
			defer ts.Close()
			s := newSOAPTestAdapter(t, map[string]any{
				"base_url":                       ts.URL,
				"soap_fault_fail_on_fault":       true,
				"soap_namespaces":                map[string]string{"tns": "urn:orders"},
				"soap_ws_security_username":      "svc",
				"soap_ws_security_password":      "store-secret",
				SecretStorePasswordConfigKey:     true,
				"soap_ws_security_password_type": "text",
			})
			action := tc.action
			action.Name = "GetOrder"
			action.Target = "/ws"
			result, err := s.Execute(context.Background(), &action)
			if err != nil {
				t.Fatalf("Execute: %v", err)
			}
			if result.Success || result.Snapshot == nil {
				t.Fatalf("want a failed result with a snapshot, got %#v", result)
			}
			body := result.Snapshot.RequestBody
			if !strings.Contains(body, ":Envelope") || !strings.Contains(body, "<wsse:Security") {
				t.Fatalf("snapshot body lacks the envelope or WS-Security header: %s", body)
			}
			if strings.Contains(body, "store-secret") || !strings.Contains(body, ">"+redactedSOAPPassword+"</wsse:Password>") {
				t.Fatalf("snapshot body must withhold the secret-store password: %s", body)
			}
			headers := map[string]string{}
			for k, v := range result.Snapshot.RequestHeaders {
				headers[strings.ToLower(k)] = v
			}
			if headers["soapaction"] != `"urn:GetOrder"` || !strings.HasPrefix(headers["content-type"], "text/xml") || headers["x-trace"] != "abc" {
				t.Fatalf("snapshot headers lack the SOAP defaults or the authored header: %#v", result.Snapshot.RequestHeaders)
			}
		})
	}
}

// The engine's whole-body evidence placeholder is never wrapped in an
// envelope.
func TestSOAPRedactedSnapshotKeepsTheWithheldBodyPlaceholder(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = io.WriteString(w, `oops`)
	}))
	defer ts.Close()
	s := newSOAPTestAdapter(t, map[string]any{"base_url": ts.URL})
	result, err := s.Execute(context.Background(), &protocol.Action{
		Name:         "Call",
		Target:       "/ws",
		Body:         []byte(`<tns:id>42</tns:id>`),
		RedactedBody: []byte(protocol.WithheldRequestBodyEvidence),
		SOAP:         &protocol.SOAPActionConfig{BodyMode: "generated"},
	})
	if err != nil || result.Snapshot == nil {
		t.Fatalf("Execute: err=%v result=%#v", err, result)
	}
	if result.Snapshot.RequestBody != protocol.WithheldRequestBodyEvidence {
		t.Fatalf("snapshot body = %q, want the withheld placeholder", result.Snapshot.RequestBody)
	}
}

// Fault detection is anchored to a Fault element directly inside the
// envelope Body, and failed samples carry a message that matches the cause.
func TestSOAPFaultDetectionIsAnchoredToTheEnvelopeBody(t *testing.T) {
	const faultEnvelope = `<soapenv:Envelope xmlns:soapenv="` + soap11EnvelopeNS + `"><soapenv:Body><soapenv:Fault><faultcode>soapenv:Server</faultcode><faultstring>backend down</faultstring></soapenv:Fault></soapenv:Body></soapenv:Envelope>`
	cases := []struct {
		name        string
		status      int
		contentType string
		response    string
		failOnFault bool
		wantSuccess bool
		wantMessage string
	}{
		{
			name:        "nested business Fault element passes",
			status:      200,
			response:    `<soapenv:Envelope xmlns:soapenv="` + soap11EnvelopeNS + `"><soapenv:Body><OrderResponse><Fault>none</Fault></OrderResponse></soapenv:Body></soapenv:Envelope>`,
			failOnFault: true,
			wantSuccess: true,
		},
		{
			name:        "Fault in a header block passes",
			status:      200,
			response:    `<soapenv:Envelope xmlns:soapenv="` + soap11EnvelopeNS + `"><soapenv:Header><soapenv:Fault>x</soapenv:Fault></soapenv:Header><soapenv:Body><Ok/></soapenv:Body></soapenv:Envelope>`,
			failOnFault: true,
			wantSuccess: true,
		},
		{
			name:        "empty Fault in Body fails",
			status:      200,
			response:    `<soapenv:Envelope xmlns:soapenv="` + soap11EnvelopeNS + `"><soapenv:Body><soapenv:Fault/></soapenv:Body></soapenv:Envelope>`,
			failOnFault: true,
			wantSuccess: false,
			wantMessage: "soap fault",
		},
		{
			name:        "503 HTML is not labelled a SOAP fault",
			status:      503,
			contentType: "text/html",
			response:    `<html><body>maintenance</body></html>`,
			failOnFault: true,
			wantSuccess: false,
		},
		{
			name:        "500 fault without fail_on_fault names the fault",
			status:      500,
			response:    faultEnvelope,
			failOnFault: false,
			wantSuccess: false,
			wantMessage: "soap fault: soapenv:Server: backend down",
		},
		{
			name:        "200 fault without fail_on_fault passes",
			status:      200,
			response:    faultEnvelope,
			failOnFault: false,
			wantSuccess: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				contentType := tc.contentType
				if contentType == "" {
					contentType = "text/xml"
				}
				w.Header().Set("Content-Type", contentType)
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.response)
			}))
			defer ts.Close()
			s := newSOAPTestAdapter(t, map[string]any{"base_url": ts.URL, "soap_fault_fail_on_fault": tc.failOnFault})
			result, err := s.Execute(context.Background(), &protocol.Action{
				Name:   "Call",
				Target: "/ws",
				Body:   []byte(`<soapenv:Envelope xmlns:soapenv="` + soap11EnvelopeNS + `"><soapenv:Body><Ping/></soapenv:Body></soapenv:Envelope>`),
			})
			if err != nil {
				t.Fatalf("Execute: %v", err)
			}
			if result.Success != tc.wantSuccess {
				t.Fatalf("Success = %v, want %v (message %q)", result.Success, tc.wantSuccess, result.ErrorMessage)
			}
			if tc.wantMessage != "" && result.ErrorMessage != tc.wantMessage {
				t.Fatalf("ErrorMessage = %q, want %q", result.ErrorMessage, tc.wantMessage)
			}
			if strings.Contains(strings.ToLower(result.ErrorMessage), "soap fault") && tc.wantMessage == "" {
				t.Fatalf("ErrorMessage = %q, want no SOAP fault label", result.ErrorMessage)
			}
			if !tc.wantSuccess && result.ErrorMessage == "" {
				t.Fatal("a failed sample must carry an error message")
			}
		})
	}
}

// Configured namespace URIs are XML-escaped on the generated envelope.
func TestSOAPGeneratedEnvelopeEscapesNamespaceURIs(t *testing.T) {
	body, _ := shapeSOAPBody(&protocol.Action{
		Body: []byte(`<tns:Ping/>`),
		SOAP: &protocol.SOAPActionConfig{BodyMode: "generated"},
	}, "1.1", map[string]string{"tns": `urn:a&b"c`})
	if err := xml.Unmarshal(body, new(struct{})); err != nil {
		t.Fatalf("generated envelope is not well-formed: %v: %s", err, body)
	}
	if !strings.Contains(string(body), `xmlns:tns="urn:a&amp;b&quot;c"`) {
		t.Fatalf("namespace URI not escaped: %s", body)
	}
}

// A redacted SOAP action (a secret in soap.action) is masked in the
// snapshot's SOAPAction header even when the action has no authored headers.
func TestSOAPRedactedSnapshotMasksARedactedSOAPAction(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = io.WriteString(w, `oops`)
	}))
	defer ts.Close()
	s := newSOAPTestAdapter(t, map[string]any{"base_url": ts.URL})
	body := []byte(`<soapenv:Envelope xmlns:soapenv="` + soap11EnvelopeNS + `"><soapenv:Body><Ping/></soapenv:Body></soapenv:Envelope>`)
	result, err := s.Execute(context.Background(), &protocol.Action{
		Name:         "Call",
		Target:       "/ws",
		Body:         body,
		RedactedBody: body,
		SOAP:         &protocol.SOAPActionConfig{Action: "urn:op-store-secret"},
		RedactedSOAP: &protocol.SOAPActionConfig{Action: "urn:op-[REDACTED]"},
	})
	if err != nil || result.Snapshot == nil {
		t.Fatalf("Execute: err=%v result=%#v", err, result)
	}
	for name, value := range result.Snapshot.RequestHeaders {
		if strings.Contains(value, "store-secret") {
			t.Fatalf("snapshot header %s leaks the secret: %q", name, value)
		}
	}
}
