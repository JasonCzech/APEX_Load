package engine

import (
	"crypto/sha1"
	"encoding/base64"
	"fmt"
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/protocol"
)

func wsseDigestBody(digest, nonce, created string) string {
	return `<soapenv:Envelope xmlns:soapenv="http://schemas.xmlsoap.org/soap/envelope/"><soapenv:Header>` +
		`<wsse:Security xmlns:wsse="x" xmlns:wsu="y"><wsse:UsernameToken><wsse:Username>svc</wsse:Username>` +
		`<wsse:Password Type="http://docs.oasis-open.org/wss/2004/01/oasis-200401-wss-username-token-profile-1.0#PasswordDigest">` + digest + `</wsse:Password>` +
		`<wsse:Nonce>` + nonce + `</wsse:Nonce><wsu:Created>` + created + `</wsu:Created></wsse:UsernameToken></wsse:Security>` +
		`</soapenv:Header><soapenv:Body><ping/></soapenv:Body></soapenv:Envelope>`
}

// The decision is by origin, never by placeholder shape. The SOAP adapter
// withholds a secret-store PasswordDigest and its Nonce itself, so the engine
// never sees that nonce. A script that authors a literal "[REDACTED]" digest
// (for example, imported from an already redacted HAR) beside a literal nonce
// keeps both visible with redact_run_evidence off, in request bodies and
// snapshot bodies alike; so does a script-literal digest.
func TestWSSecurityAuthoredPlaceholderDigestKeepsScriptNonce(t *testing.T) {
	const nonce = "6rLctRkpMUiv88DYd2XxMg=="
	const created = "2026-11-14T00:37:01Z"
	nonceBytes, _ := base64.StdEncoding.DecodeString(nonce)
	literalSum := sha1.Sum(append(append(append([]byte(nil), nonceBytes...), created...), "script-literal-pass"...))
	literalDigest := base64.StdEncoding.EncodeToString(literalSum[:])

	config := authoredEvidenceRootConfig(t, false)

	placeholder := wsseDigestBody(redactedPayloadValue, nonce, created)
	if got := maskPlatformDerivedWSSecurityDigests(placeholder, config); got != placeholder {
		t.Fatalf("authored placeholder digest masked its script-sourced nonce: %s", got)
	}

	literal := wsseDigestBody(literalDigest, nonce, created)
	if got := maskPlatformDerivedWSSecurityDigests(literal, config); got != literal {
		t.Fatalf("script-literal digest evidence changed: %s", got)
	}

	for _, body := range []string{placeholder, literal} {
		result := &protocol.Result{Snapshot: &protocol.ErrorSnapshot{RequestBody: body}}
		scrubSensitiveResultWithOptions(result, config, true)
		if !strings.Contains(result.Snapshot.RequestBody, "<wsse:Nonce>"+nonce+"</wsse:Nonce>") {
			t.Fatalf("snapshot masked a script-sourced nonce: %s", result.Snapshot.RequestBody)
		}
	}
	literalResult := &protocol.Result{Snapshot: &protocol.ErrorSnapshot{RequestBody: literal}}
	scrubSensitiveResultWithOptions(literalResult, config, true)
	if !strings.Contains(literalResult.Snapshot.RequestBody, literalDigest) {
		t.Fatalf("snapshot masked a script-literal digest: %s", literalResult.Snapshot.RequestBody)
	}
}

// wsseTestDigest is the PasswordDigest the SOAP adapter sends for password.
func wsseTestDigest(nonce, created, password string) string {
	nonceBytes, _ := base64.StdEncoding.DecodeString(nonce)
	sum := sha1.Sum(append(append(append([]byte(nil), nonceBytes...), created...), password...))
	return base64.StdEncoding.EncodeToString(sum[:])
}

// visibleWSSEDigestsDerivedFrom lists the PasswordDigest values in evidence
// text that are still visible and were computed from password with the Nonce
// and Created beside them. JSON-escaped markup is read as markup.
func visibleWSSEDigestsDerivedFrom(text, password string) []string {
	text = strings.ReplaceAll(jsonMarkupUnescaper.Replace(text), `\"`, `"`)
	var derived []string
	for _, match := range wsseDigestPasswordPattern.FindAllStringSubmatchIndex(text, -1) {
		digest := strings.TrimSpace(text[match[4]:match[5]])
		if digest == "" || digest == redactedPayloadValue {
			continue
		}
		window := wsseTokenWindow(text, match[0], match[1])
		nonce, created := "", ""
		if found := wsseNoncePattern.FindStringSubmatch(text[window.start:window.end]); found != nil {
			nonce = strings.TrimSpace(found[2])
		}
		if found := wsseCreatedPattern.FindStringSubmatch(text[window.start:window.end]); found != nil {
			created = strings.TrimSpace(found[1])
		}
		if digest == wsseTestDigest(nonce, created, password) {
			derived = append(derived, digest)
		}
	}
	return derived
}

// The engine recompute masks a digest (and its nonce) derived from a
// registered value, keeps Created and any digest not derived from one, and
// fails closed on a cut-off element, on a matcher too large to check and on a
// nonce that is not base64. The debugger mask runs the same recompute.
func TestWSSecurityDigestMaskingBranches(t *testing.T) {
	const (
		platformPass = "platform-digest-pass-5521"
		nonce        = "6rLctRkpMUiv88DYd2XxMg=="
		otherNonce   = "AAECAwQFBgcICQoLDA0ODw=="
		created      = "2026-11-14T00:37:01Z"
	)
	config, err := withRuntimeSecretValueOverlay(nil, []string{platformPass}, nil)
	if err != nil {
		t.Fatal(err)
	}
	derived := wsseTestDigest(nonce, created, platformPass)
	literal := wsseTestDigest(otherNonce, created, "script-literal-pass")

	t.Run("derived digest and nonce masked, created kept", func(t *testing.T) {
		got := maskPlatformDerivedWSSecurityDigests(wsseDigestBody(derived, nonce, created), config)
		if strings.Contains(got, derived) || strings.Contains(got, nonce) {
			t.Fatalf("derived digest or its nonce left visible: %s", got)
		}
		if strings.Count(got, redactedPayloadValue) != 2 || !strings.Contains(got, "<wsu:Created>"+created+"</wsu:Created>") {
			t.Fatalf("want digest and nonce masked and Created kept: %s", got)
		}
	})
	t.Run("only the derived token of two is masked", func(t *testing.T) {
		first := wsseDigestBody(derived, nonce, created)
		second := wsseDigestBody(literal, otherNonce, created)
		got := maskPlatformDerivedWSSecurityDigests(first+second, config)
		if strings.Contains(got, derived) || strings.Contains(got, ">"+nonce+"<") {
			t.Fatalf("derived token left visible: %s", got)
		}
		if !strings.Contains(got, literal) || !strings.Contains(got, ">"+otherNonce+"<") {
			t.Fatalf("script-literal token masked: %s", got)
		}
	})
	t.Run("unclosed password element fails closed", func(t *testing.T) {
		body := `<wsse:UsernameToken><wsse:Password Type="...#PasswordDigest">` + literal
		got := maskPlatformDerivedWSSecurityDigests(body, config)
		if strings.Contains(got, literal) {
			t.Fatalf("cut-off digest left visible: %s", got)
		}
	})
	t.Run("matcher too large to check fails closed", func(t *testing.T) {
		values := make([]string, 0, maxWSSecurityDigestCandidates+1)
		for i := 0; i <= maxWSSecurityDigestCandidates; i++ {
			values = append(values, fmt.Sprintf("bulk-platform-value-%05d", i))
		}
		large, err := withRuntimeSecretValueOverlay(nil, values, nil)
		if err != nil {
			t.Fatal(err)
		}
		got := maskPlatformDerivedWSSecurityDigests(wsseDigestBody(literal, otherNonce, created), large)
		if strings.Contains(got, literal) || strings.Contains(got, otherNonce) {
			t.Fatalf("digest beside an over-budget matcher left visible: %s", got)
		}
	})
	t.Run("non-base64 nonce fails closed", func(t *testing.T) {
		got := maskPlatformDerivedWSSecurityDigests(wsseDigestBody(literal, "not*base64", created), config)
		if strings.Contains(got, literal) {
			t.Fatalf("digest beside an undecodable nonce left visible: %s", got)
		}
	})
	t.Run("script-literal digest kept", func(t *testing.T) {
		body := wsseDigestBody(literal, otherNonce, created)
		if got := maskPlatformDerivedWSSecurityDigests(body, config); got != body {
			t.Fatalf("script-literal digest changed: %s", got)
		}
	})
	t.Run("debugger mask recomputes the digest", func(t *testing.T) {
		got := maskDebugSecretText(wsseDigestBody(derived, nonce, created), config)
		if strings.Contains(got, derived) || strings.Contains(got, nonce) {
			t.Fatalf("debugger mask left a derived digest visible: %s", got)
		}
	})
}
