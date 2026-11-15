package dsl

import (
	"strings"
	"testing"
)

func soapValidationTestScript() *Script {
	return &Script{
		Name:     "soap",
		Protocol: "soap",
		Actions: []Action{{
			Name:   "Call",
			Type:   "soap",
			Target: "http://example.test/ws",
			Body:   `<soapenv:Envelope xmlns:soapenv="http://schemas.xmlsoap.org/soap/envelope/"><soapenv:Body><Ping/></soapenv:Body></soapenv:Envelope>`,
		}},
	}
}

func issuesContaining(issues []string, fragment string) []string {
	var out []string
	for _, issue := range issues {
		if strings.Contains(issue, fragment) {
			out = append(out, issue)
		}
	}
	return out
}

func TestSOAPScriptsAcceptPositionalSourceVerification(t *testing.T) {
	verification := Action{
		Name:   "Verify",
		Type:   "source_verification",
		Params: map[string]any{"operation": "register", "id": "no-error", "text": "Error", "fail_if_found": true},
	}
	script := soapValidationTestScript()
	script.Actions = append([]Action{verification}, script.Actions...)
	if got := issuesContaining(ValidateScriptIssues(script), "source verification"); len(got) != 0 {
		t.Fatalf("SOAP script with source_verification: unexpected issues %q", got)
	}

	grpc := &Script{Name: "grpc", Protocol: "grpc", Actions: []Action{verification}}
	if got := issuesContaining(ValidateScriptIssues(grpc), "positional source verification requires"); len(got) != 1 {
		t.Fatalf("gRPC script with source_verification: issues %q, want one protocol issue", got)
	}
}

func TestSOAPWSSecurityCredentialsRejectTemplatesThatAreNeverResolved(t *testing.T) {
	cases := []struct {
		name     string
		username string
		password string
		want     []string
	}{
		{name: "env username", username: "{{env.SOAP_USER}}", password: "pw", want: []string{"config.soap.ws_security.username_token.username: template {{env.SOAP_USER}}"}},
		{name: "parameter password", username: "svc", password: "{{param.pass}}", want: []string{"config.soap.ws_security.username_token.password: template {{param.pass}}"}},
		{name: "secret references", username: "{{secret.soap_user}}", password: "{{secret.soap_pass}}"},
		{name: "literals", username: "svc", password: "p{w}"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			script := soapValidationTestScript()
			script.Config.SOAP.WSSecurity = &SOAPWSSecurityConfig{UsernameToken: &SOAPUsernameTokenConfig{Username: tc.username, Password: tc.password}}
			got := issuesContaining(ValidateScriptIssues(script), "would be sent literally")
			if len(got) != len(tc.want) {
				t.Fatalf("issues %q, want %d matching %q", got, len(tc.want), tc.want)
			}
			for i, want := range tc.want {
				if !strings.HasPrefix(got[i], want) {
					t.Fatalf("issue %q, want prefix %q", got[i], want)
				}
			}
		})
	}
}

func TestSOAPNamespacePrefixesMustBeXMLNames(t *testing.T) {
	script := soapValidationTestScript()
	script.Config.SOAP.Namespaces = map[string]string{
		"tns":     "urn:orders",
		"ns-2.v1": "urn:v1",
		"a b":     "urn:space",
		"1abc":    "urn:digit",
		"x:y":     "urn:colon",
		"xmlns":   "urn:reserved",
		"empty":   " ",
	}
	got := issuesContaining(ValidateScriptIssues(script), "config.soap.namespaces")
	want := []string{
		`config.soap.namespaces: prefix "1abc" must be an XML name without spaces or colons`,
		`config.soap.namespaces: prefix "a b" must be an XML name without spaces or colons`,
		`config.soap.namespaces: prefix "empty" needs a namespace URI`,
		`config.soap.namespaces: prefix "x:y" must be an XML name without spaces or colons`,
		`config.soap.namespaces: prefix "xmlns" is reserved by XML`,
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("namespace issues:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// Namespaces are declared only on engine-generated envelopes (soap.go
// shapeSOAPBody); extractors take their own namespaces, so the catalog must
// not send readers to XPath extraction.
func TestSOAPNamespacesCatalogDescriptionNamesGeneratedEnvelopes(t *testing.T) {
	field, ok := ConfigFieldForPath("config.soap.namespaces")
	if !ok {
		t.Fatal("config.soap.namespaces missing from the catalog")
	}
	if strings.Contains(strings.ToLower(field.Description), "xpath") {
		t.Errorf("description mentions XPath extraction: %q", field.Description)
	}
	if !strings.Contains(field.Description, "generated") {
		t.Errorf("description does not say namespaces apply to generated envelopes: %q", field.Description)
	}
}
