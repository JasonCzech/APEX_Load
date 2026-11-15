package soap

import (
	"context"
	"crypto/rand"
	"crypto/sha1"
	"encoding/base64"
	"encoding/xml"
	"fmt"
	"html"
	"io"
	stdhttp "net/http"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/internal/boundedcache"
	"github.com/jasonczech/apexload/pkg/protocol"
	httpproto "github.com/jasonczech/apexload/pkg/protocol/http"
)

func init() {
	protocol.Register("soap", func() protocol.Protocol {
		return &SOAP{}
	})
}

type SOAP struct {
	unredactedDebugSnapshots bool
	http                     *httpproto.HTTP
	baseURL                  string
	version                  string
	failOnFault              bool
	defaultCharset           string
	namespaces               map[string]string
	security                 soapSecurityConfig
	now                      func() time.Time
	nonceGenerator           func() ([]byte, error)
	// authoredRedactor is forwarded to the HTTP transport, which may bind it
	// before Init creates that transport.
	authoredRedactor protocol.TextRedactor
	// platformProbe is forwarded the same way (unredacted debugger only).
	platformProbe protocol.PlatformValueProbe
}

var (
	_ protocol.RuntimeAuthoredTextRedactorSetter = (*SOAP)(nil)
	_ protocol.RuntimePlatformValueProbeSetter   = (*SOAP)(nil)
)

// SetRuntimePlatformValueProbe forwards the debugger's platform-value probe
// to the HTTP transport (Digest auth evidence relies on it).
func (s *SOAP) SetRuntimePlatformValueProbe(probe protocol.PlatformValueProbe) {
	s.platformProbe = probe
	if s.http != nil {
		s.http.SetRuntimePlatformValueProbe(probe)
	}
}

// SetRuntimeAuthoredTextRedactor forwards the engine's exact-match authored
// redactor to the HTTP transport (Digest auth evidence relies on it).
func (s *SOAP) SetRuntimeAuthoredTextRedactor(redactor protocol.TextRedactor) {
	s.authoredRedactor = redactor
	if s.http != nil {
		s.http.SetRuntimeAuthoredTextRedactor(redactor)
	}
}

type soapSecurityConfig struct {
	username       string
	password       string
	passwordType   string
	includeNonce   bool
	includeCreated bool
	timestamp      bool
	timestampTTL   time.Duration
	// passwordFromSecretStore marks a password authored as a {{secret.NAME}}
	// reference and resolved from the project secret store. Its Password
	// element (text or digest, plus a digest's Nonce) is withheld from
	// snapshots and evidence, in unredacted debug too; a script-sourced
	// password is never withheld here.
	passwordFromSecretStore bool
}

// SecretStorePasswordConfigKey marks, in the protocol config, that
// soap_ws_security_password was authored as a secret-store reference.
const SecretStorePasswordConfigKey = "soap_ws_security_password_secret_store"

// redactedSOAPPassword replaces a secret-store Password element value in
// snapshots and evidence.
const redactedSOAPPassword = "[REDACTED]"

var envelopePrefixPattern = regexp.MustCompile(`<([A-Za-z_][A-Za-z0-9_.-]*):Envelope\b`)
var soapNamespaceDeclPattern = regexp.MustCompile(`xmlns:([A-Za-z_][A-Za-z0-9_.-]*)\s*=\s*['"][^'"]+['"]`)
var soapElementPrefixPattern = regexp.MustCompile(`</?([A-Za-z_][A-Za-z0-9_.-]*):[A-Za-z_][A-Za-z0-9_.-]*\b`)
var soapAttributePrefixPattern = regexp.MustCompile(`\s([A-Za-z_][A-Za-z0-9_.-]*):[A-Za-z_][A-Za-z0-9_.-]*\s*=`)
var soapGeneratedPatternCache = boundedcache.NewStringCache[*regexp.Regexp](0, 0, 0)

func compileGeneratedSOAPPattern(key string, pattern string) *regexp.Regexp {
	if cached, ok := soapGeneratedPatternCache.Load(key); ok {
		return cached
	}
	re := regexp.MustCompile(pattern)
	actual, _ := soapGeneratedPatternCache.LoadOrStore(key, re)
	return actual
}

var (
	_ protocol.CookieController                 = (*SOAP)(nil)
	_ protocol.CookieSetter                     = (*SOAP)(nil)
	_ protocol.CacheController                  = (*SOAP)(nil)
	_ protocol.ConnectionController             = (*SOAP)(nil)
	_ protocol.VerificationController           = (*SOAP)(nil)
	_ protocol.VerificationSnapshotter          = (*SOAP)(nil)
	_ protocol.ParallelSafetyProvider           = (*SOAP)(nil)
	_ protocol.SharedSessionConcurrencyProvider = (*SOAP)(nil)
)

func (s *SOAP) Name() string { return "soap" }

func (s *SOAP) ParallelSafe() bool {
	if s != nil && s.http != nil {
		return s.http.ParallelSafe()
	}
	return (*httpproto.HTTP)(nil).ParallelSafe()
}

func (s *SOAP) SharedSessionConcurrentSafe() bool {
	return s != nil && s.http != nil && s.http.SharedSessionConcurrentSafe()
}

func (s *SOAP) ValidateSharedSessionAction(action *protocol.Action) error {
	if !s.SharedSessionConcurrentSafe() {
		return fmt.Errorf("HTTP session is not initialized")
	}
	if action == nil {
		return fmt.Errorf("soap action is required")
	}
	prepared := *action
	prepared.Method = stdhttp.MethodPost
	prepared.Headers = cloneHeaders(action.Headers)
	preparedBody, _ := shapeSOAPBody(action, s.version, s.namespaces)
	securedBody, err := s.applySecurity(preparedBody)
	if err != nil {
		return err
	}
	prepared.Body = securedBody
	s.applyDefaults(&prepared)
	return s.http.ValidateSharedSessionAction(&prepared)
}

func (s *SOAP) Init(ctx context.Context, config map[string]any) error {
	s.unredactedDebugSnapshots, _ = config[protocol.ReplayUnredactedDebugConfigKey].(bool)
	if s.now == nil {
		s.now = time.Now
	}
	if s.nonceGenerator == nil {
		s.nonceGenerator = defaultNonceGenerator
	}
	s.version = "1.1"
	if version, ok := config["soap_version"].(string); ok && strings.TrimSpace(version) != "" {
		s.version = strings.TrimSpace(version)
	}
	s.failOnFault, _ = config["soap_fault_fail_on_fault"].(bool)
	s.defaultCharset = "utf-8"
	if baseURL, ok := config["base_url"].(string); ok {
		s.baseURL = strings.TrimSpace(baseURL)
	}
	s.namespaces = readNamespaces(config)
	s.security = readSecurityConfig(config)
	s.http = &httpproto.HTTP{}
	s.http.SetRuntimeAuthoredTextRedactor(s.authoredRedactor)
	s.http.SetRuntimePlatformValueProbe(s.platformProbe)
	return s.http.Init(ctx, config)
}

func (s *SOAP) Execute(ctx context.Context, action *protocol.Action) (*protocol.Result, error) {
	if action == nil {
		return &protocol.Result{
			StartTime:    time.Now(),
			ErrorMessage: "soap action is required",
		}, nil
	}

	prepared := *action
	prepared.Method = stdhttp.MethodPost
	prepared.Headers = cloneHeaders(action.Headers)
	prepared.RedactedTarget = action.RedactedTarget
	prepared.RedactedHeaders = cloneHeaders(action.RedactedHeaders)
	prepared.RedactedSOAP = action.RedactedSOAP
	// SOAP fault handling is an application-layer concern. Keep successful
	// response bytes through the HTTP adapter so a 2xx SOAP Fault cannot be
	// mistaken for a passing sample, then re-apply the caller's retention policy
	// after fault detection and protocol evidence have been built.
	discardSuccessfulBody := prepared.DiscardResponseBodyOnSuccess
	prepared.DiscardResponseBodyOnSuccess = false
	preparedBody, namespaceConflict := shapeSOAPBody(action, s.version, s.namespaces)
	// Build the WS-Security header once per request so the evidence/redacted
	// body carries the same Created/Expires (and Nonce, unless it belongs to a
	// secret-store digest) the server actually received.
	// The decision is by origin, never by shape: a script-sourced password is
	// not a secret and stays in the evidence header (it is redacted from run
	// evidence only through the engine's gated imported-credential matcher).
	// A password resolved from the secret store has its Password element value
	// (PasswordText, or a PasswordDigest the exact-value secret matcher cannot
	// recognize) replaced in every evidence copy, including unredacted debug;
	// a PasswordDigest's Nonce is withheld with it, Created is kept. The wire
	// body is never altered.
	securityXML, evidenceSecurityXML, securityErr := s.securityHeaders()
	securedBody, inserted := insertSOAPSecurityHeader(preparedBody, securityXML)
	if failure := soapSecurityFailure(securityErr, inserted); failure != "" {
		// Fail the sample rather than send a request the server can only
		// reject for missing credentials; nothing goes on the wire. A
		// WS-Security configuration problem is the sample's failure, reported
		// on the result like any other failed step, not an adapter error.
		return &protocol.Result{
			StartTime:      time.Now(),
			DependencyType: "soap",
			ErrorMessage:   failure,
		}, nil
	}
	prepared.Body = securedBody
	s.applyDefaults(&prepared)
	// The redacted copy goes through the same envelope path as the wire body
	// (generated-body wrapping, the evidence WS-Security header, the SOAP
	// default headers), so a snapshot shows the request that was sent. The
	// engine always supplies RedactedBody, equal to Body when nothing is
	// redacted; the withheld-body sentinel is kept as is.
	redactedPrepared := *action
	redactedPrepared.Method = stdhttp.MethodPost
	redactedPrepared.Headers = cloneHeaders(action.Headers)
	if len(action.RedactedHeaders) > 0 {
		redactedPrepared.Headers = cloneHeaders(action.RedactedHeaders)
	}
	redactedPrepared.SOAP = action.SOAP
	if action.RedactedSOAP != nil {
		redactedPrepared.SOAP = action.RedactedSOAP
	}
	if len(action.RedactedBody) > 0 {
		redactedPrepared.Body = action.RedactedBody
	}
	if string(redactedPrepared.Body) == protocol.WithheldRequestBodyEvidence {
		prepared.RedactedBody = redactedPrepared.Body
	} else {
		redactedPreparedBody, _ := shapeSOAPBody(&redactedPrepared, s.version, s.namespaces)
		redactedPreparedBody, _ = insertSOAPSecurityHeader(redactedPreparedBody, evidenceSecurityXML)
		prepared.RedactedBody = redactedPreparedBody
	}
	// Without authored redacted headers, or a redacted SOAP action that
	// differs from the wire one (its SOAPAction header must be masked), the
	// snapshot keeps the wire headers, which already carry the SOAP defaults
	// and the transport's own headers.
	redactedSOAPDiffers := action.RedactedSOAP != nil && (action.SOAP == nil || *action.RedactedSOAP != *action.SOAP)
	if len(action.RedactedHeaders) > 0 || redactedSOAPDiffers {
		s.applyDefaults(&redactedPrepared)
		prepared.RedactedHeaders = cloneHeaders(redactedPrepared.Headers)
	}
	// Evidence copies of the wire body are rebuilt from the shaped body with
	// the evidence header rather than derived by text matching, so a
	// secret-store password is withheld regardless of its bytes. Any other
	// copy (for example a truncated or re-encoded HAR body) that carries
	// neither the wire header verbatim nor the evidence header is withheld
	// entirely: fail closed.
	wireBodyText := string(prepared.Body)
	evidenceWireBody, _ := insertSOAPSecurityHeader(preparedBody, evidenceSecurityXML)
	evidenceWireBodyText := string(evidenceWireBody)
	maskWireSecurity := func(text string) string {
		if evidenceSecurityXML == securityXML || securityXML == "" || text == "" {
			return text
		}
		if text == wireBodyText {
			return evidenceWireBodyText
		}
		if strings.Contains(text, securityXML) {
			return strings.ReplaceAll(text, securityXML, evidenceSecurityXML)
		}
		if strings.Contains(text, evidenceSecurityXML) || text == string(prepared.RedactedBody) {
			// Already an evidence copy (the redacted snapshot body).
			return text
		}
		return ""
	}
	targetURL := resolveSOAPURL(s.baseURL, prepared.Target)
	envelopeOverheadKB := soapEnvelopeOverheadKB(action, prepared.Body)

	result, err := s.http.Execute(ctx, &prepared)
	if err != nil || result == nil {
		return result, err
	}
	// The HTTP adapter's unredacted debug snapshot and replay HAR copy the
	// wire body; withhold a secret-store password there too.
	if result.Snapshot != nil {
		result.Snapshot.RequestBody = maskWireSecurity(result.Snapshot.RequestBody)
	}
	for i := range result.NetworkEntries {
		if har := result.NetworkEntries[i].HAR; har != nil && har.RequestBody != nil {
			har.RequestBody.Text = maskWireSecurity(har.RequestBody.Text)
		}
	}
	result.DependencyType = "soap"
	storeExtraction := func(key, value string) bool {
		if storeErr := protocol.StoreExtraction(result, key, value); storeErr != nil {
			result.Success = false
			result.Extractions = nil
			result.ErrorMessage = fmt.Sprintf("SOAP metadata extraction %q rejected: %v", key, storeErr)
			return false
		}
		return true
	}
	if !storeExtraction("soap_version", s.version) || !storeExtraction("soap_endpoint", targetURL) {
		return result, nil
	}
	if envelopeOverheadKB > 0 {
		if result.ServerTelemetry == nil {
			result.ServerTelemetry = &protocol.ServerTelemetry{}
		}
		result.ServerTelemetry.EnvelopeOverheadKB = envelopeOverheadKB
	}
	if namespaceConflict != "" {
		if result.ServerTelemetry == nil {
			result.ServerTelemetry = &protocol.ServerTelemetry{}
		}
		result.ServerTelemetry.SOAPNamespaceConflict = namespaceConflict
		if !storeExtraction("soap_namespace_conflict", namespaceConflict) {
			return result, nil
		}
	}
	if operation := resolveSOAPOperation(action, prepared.Body); operation != "" {
		result.DependencyTarget = appendSOAPOperationTarget(result.DependencyTarget, operation)
		if !storeExtraction("soap_operation", operation) {
			return result, nil
		}
	}

	if faultCode, faultCategory, fault, ok := detectSOAPFault(result.ResponseBody); ok {
		if result.ServerTelemetry == nil {
			result.ServerTelemetry = &protocol.ServerTelemetry{}
		}
		result.ServerTelemetry.SOAPFaultCode = faultCode
		result.ServerTelemetry.SOAPFaultCategory = faultCategory
		if !storeExtraction("soap_fault_code", faultCode) || !storeExtraction("soap_fault_category", faultCategory) {
			return result, nil
		}
		if s.failOnFault {
			result.Success = false
			if result.Snapshot == nil {
				result.Snapshot = buildSOAPSnapshot(&prepared, targetURL, result, s.unredactedDebugSnapshots)
				result.Snapshot.RequestBody = maskWireSecurity(result.Snapshot.RequestBody)
			}
		}
		// A failed sample names the parsed fault, whether fail_on_fault or
		// the HTTP status failed it; fail_on_fault alone decides whether a
		// fault fails a 2xx sample.
		if !result.Success && result.ErrorMessage == "" {
			result.ErrorMessage = fault
		}
	} else if !result.Success && result.StatusCode >= 500 && result.ErrorMessage == "" {
		result.ErrorMessage = soapHTTPStatusMessage(result.StatusCode)
	}
	evidenceAction := prepared
	if s.unredactedDebugSnapshots {
		evidenceAction.RedactedTarget = ""
		evidenceAction.RedactedHeaders = nil
		evidenceAction.RedactedParams = nil
		evidenceAction.RedactedSOAP = nil
		evidenceAction.RedactedBody = []byte(maskWireSecurity(string(prepared.Body)))
	}
	result.ProtocolEvidence = protocol.BuildProtocolEvidence(&evidenceAction, result)
	if discardSuccessfulBody && result.Success {
		result.ResponseBody = ""
	}

	return result, nil
}

// soapHTTPStatusMessage describes a failed status that carried no SOAP fault.
func soapHTTPStatusMessage(status int) string {
	if text := stdhttp.StatusText(status); text != "" {
		return fmt.Sprintf("HTTP %d %s", status, text)
	}
	return fmt.Sprintf("HTTP %d", status)
}

func soapEnvelopeOverheadKB(action *protocol.Action, preparedBody []byte) float64 {
	preparedText := strings.TrimSpace(string(preparedBody))
	if preparedText != "" && looksLikeSOAPEnvelope(preparedText) {
		innerBody := strings.TrimSpace(firstSOAPTagInnerXML(preparedText, "Body"))
		overheadBytes := len(preparedText) - len(innerBody)
		if overheadBytes > 0 {
			return float64(overheadBytes) / 1024.0
		}
	}
	if action == nil {
		return 0
	}
	payloadBytes := len(action.Body)
	overheadBytes := len(preparedBody) - payloadBytes
	if overheadBytes <= 0 {
		return 0
	}
	return float64(overheadBytes) / 1024.0
}

func (s *SOAP) Teardown(ctx context.Context) error {
	if s.http == nil {
		return nil
	}
	return s.http.Teardown(ctx)
}

// ClearCookies / ClearCache delegate to the wrapped HTTP protocol so that
// browser-emulation's "simulate a new user on each iteration" (and the
// cookie_clear action) actually reset SOAP session state — the wrapped HTTP
// instance holds the cookie jar and response cache.
func (s *SOAP) ClearCookies(ctx context.Context) error {
	if s.http == nil {
		return nil
	}
	return s.http.ClearCookies(ctx)
}

func (s *SOAP) ClearCache(ctx context.Context) error {
	if s == nil || s.http == nil {
		return nil
	}
	return s.http.ClearCache(ctx)
}

func (s *SOAP) SetCookie(ctx context.Context, cookie protocol.ScriptCookie) error {
	if s == nil || s.http == nil {
		return nil
	}
	return s.http.SetCookie(ctx, cookie)
}

func (s *SOAP) CloseIdleConnections(ctx context.Context) error {
	if s == nil || s.http == nil {
		return nil
	}
	return s.http.CloseIdleConnections(ctx)
}

func (s *SOAP) ConfigureVerification(v protocol.Verification) error {
	if s == nil || s.http == nil {
		return fmt.Errorf("soap protocol is not initialized")
	}
	return s.http.ConfigureVerification(v)
}

func (s *SOAP) VerificationSnapshot() []protocol.Verification {
	if s == nil || s.http == nil {
		return nil
	}
	return s.http.VerificationSnapshot()
}

func (s *SOAP) OAuthHTTPClient(allowedTargetHosts []string) (*stdhttp.Client, error) {
	if s == nil || s.http == nil {
		if len(allowedTargetHosts) > 0 {
			return nil, fmt.Errorf("cannot enforce the CI runtime target policy for uninitialized protocol %T", s)
		}
		return nil, nil
	}
	client := s.http.OAuthHTTPClient()
	if client == nil {
		if len(allowedTargetHosts) > 0 {
			return nil, fmt.Errorf("cannot enforce the CI runtime target policy for uninitialized protocol %T", s)
		}
		return nil, nil
	}
	if len(allowedTargetHosts) > 0 && client.Transport != nil {
		client.Transport = protocol.NewTargetPolicyRoundTripper(client.Transport, allowedTargetHosts)
	}
	return client, nil
}

func (s *SOAP) HealthCheck(ctx context.Context) error {
	if s.http == nil {
		return nil
	}
	return s.http.HealthCheck(ctx)
}

func cloneHeaders(headers map[string]string) map[string]string {
	if len(headers) == 0 {
		return map[string]string{}
	}
	cloned := make(map[string]string, len(headers))
	for key, value := range headers {
		cloned[key] = value
	}
	return cloned
}

func resolveSOAPURL(baseURL, target string) string {
	return httpproto.ResolveURL(baseURL, target)
}

func resolveSOAPOperation(action *protocol.Action, body []byte) string {
	if action == nil {
		return ""
	}
	if action.SOAP != nil {
		if operation := strings.TrimSpace(action.SOAP.Operation); operation != "" {
			return operation
		}
		if operation := soapOperationFromAction(strings.TrimSpace(action.SOAP.Action)); operation != "" {
			return operation
		}
	}
	return soapOperationFromBody(body)
}

func soapOperationFromAction(action string) string {
	if action == "" {
		return ""
	}
	for _, separator := range []string{"#", "/", ":"} {
		if idx := strings.LastIndex(action, separator); idx >= 0 && idx < len(action)-1 {
			return strings.TrimSpace(action[idx+1:])
		}
	}
	return strings.TrimSpace(action)
}

func soapOperationFromBody(body []byte) string {
	text := string(body)
	bodyStart := strings.Index(strings.ToLower(text), "<body")
	if bodyStart == -1 {
		return ""
	}
	segment := text[bodyStart:]
	gt := strings.Index(segment, ">")
	if gt == -1 || gt == len(segment)-1 {
		return ""
	}
	segment = segment[gt+1:]
	start := strings.Index(segment, "<")
	if start == -1 || start == len(segment)-1 {
		return ""
	}
	segment = segment[start+1:]
	end := strings.IndexAny(segment, " >/\t\r\n")
	if end == -1 {
		end = len(segment)
	}
	name := strings.TrimSpace(segment[:end])
	if idx := strings.Index(name, ":"); idx >= 0 && idx < len(name)-1 {
		name = name[idx+1:]
	}
	return name
}

func appendSOAPOperationTarget(target string, operation string) string {
	if operation == "" {
		return target
	}
	if target == "" {
		return operation
	}
	return target + "#" + operation
}

func classifySOAPFaultCategory(fault string) string {
	lower := strings.ToLower(fault)
	switch {
	case strings.Contains(lower, "client") || strings.Contains(lower, "sender"):
		return "client"
	case strings.Contains(lower, "server") || strings.Contains(lower, "receiver"):
		return "server"
	case strings.Contains(lower, "version"):
		return "version"
	case strings.Contains(lower, "mustunderstand"):
		return "mustunderstand"
	default:
		return "unknown"
	}
}

func buildSOAPSnapshot(action *protocol.Action, targetURL string, result *protocol.Result, unredactedDebug ...bool) *protocol.ErrorSnapshot {
	raw := len(unredactedDebug) > 0 && unredactedDebug[0]
	if action == nil || result == nil {
		return nil
	}
	requestURL := targetURL
	if !raw && action.RedactedTarget != "" {
		requestURL = action.RedactedTarget
	}
	headers := cloneHeaders(action.Headers)
	if !raw && len(action.RedactedHeaders) > 0 {
		headers = cloneHeaders(action.RedactedHeaders)
	}
	body := string(action.Body)
	if !raw && len(action.RedactedBody) > 0 {
		body = string(action.RedactedBody)
	}
	return &protocol.ErrorSnapshot{
		RequestMethod:  action.Method,
		RequestURL:     requestURL,
		RequestHeaders: headers,
		RequestBody:    body,
		ResponseStatus: result.StatusCode,
		ResponseBody:   result.ResponseBody,
	}
}

func readSecurityConfig(config map[string]any) soapSecurityConfig {
	security := soapSecurityConfig{}
	if username, ok := config["soap_ws_security_username"].(string); ok {
		security.username = username
	}
	if password, ok := config["soap_ws_security_password"].(string); ok {
		security.password = password
	}
	if passwordType, ok := config["soap_ws_security_password_type"].(string); ok {
		security.passwordType = strings.TrimSpace(passwordType)
	}
	if security.passwordType == "" && (security.username != "" || security.password != "") {
		security.passwordType = "text"
	}
	security.passwordFromSecretStore, _ = config[SecretStorePasswordConfigKey].(bool)
	security.includeNonce, _ = config["soap_ws_security_nonce"].(bool)
	security.includeCreated, _ = config["soap_ws_security_created"].(bool)
	if ttl, ok := config["soap_ws_security_timestamp_ttl_seconds"].(float64); ok {
		security.timestamp = true
		security.timestampTTL = time.Duration(ttl) * time.Second
	}
	if security.timestamp && security.timestampTTL <= 0 {
		security.timestampTTL = 5 * time.Minute
	}
	if security.passwordType == "digest" {
		security.includeNonce = true
		security.includeCreated = true
	}
	return security
}

func readNamespaces(config map[string]any) map[string]string {
	raw, ok := config["soap_namespaces"]
	if !ok {
		return nil
	}
	namespaces, ok := raw.(map[string]string)
	if !ok || len(namespaces) == 0 {
		return nil
	}
	cloned := make(map[string]string, len(namespaces))
	for key, value := range namespaces {
		if strings.TrimSpace(key) == "" || strings.TrimSpace(value) == "" {
			continue
		}
		cloned[key] = value
	}
	if len(cloned) == 0 {
		return nil
	}
	return cloned
}

func shapeSOAPBody(action *protocol.Action, version string, namespaces map[string]string) ([]byte, string) {
	if action == nil || action.SOAP == nil {
		if action == nil {
			return nil, ""
		}
		return action.Body, ""
	}
	if strings.TrimSpace(action.SOAP.BodyMode) != "generated" {
		return action.Body, ""
	}

	body := strings.TrimSpace(string(action.Body))
	if body == "" || looksLikeSOAPEnvelope(body) {
		return action.Body, ""
	}

	envelopePrefix, allNamespaces, namespaceConflict := mergeSOAPNamespaces(version, namespaces)
	body = wrapSOAPOperation(body, action.SOAP.Operation)
	if bodyConflict := detectSOAPBodyNamespaceConflict(body, allNamespaces); bodyConflict != "" {
		namespaceConflict = joinSOAPNamespaceConflicts(namespaceConflict, bodyConflict)
	}

	var attrs []string
	keys := make([]string, 0, len(allNamespaces))
	for key := range allNamespaces {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		attrs = append(attrs, fmt.Sprintf(`xmlns:%s="%s"`, key, xmlEscape(allNamespaces[key])))
	}

	envelope := fmt.Sprintf(
		`<%[1]s:Envelope %[2]s><%[1]s:Body>%[3]s</%[1]s:Body></%[1]s:Envelope>`,
		envelopePrefix,
		strings.Join(attrs, " "),
		body,
	)
	return []byte(envelope), namespaceConflict
}

func (s *SOAP) applySecurity(body []byte) ([]byte, error) {
	wire, _, err := s.securityHeaders()
	if err != nil {
		return body, err
	}
	secured, ok := insertSOAPSecurityHeader(body, wire)
	if !ok {
		return body, errSOAPSecurityNotInsertable
	}
	return secured, nil
}

// errSOAPSecurityNotInsertable reports a request that must carry the
// configured WS-Security header but whose body has no SOAP envelope to put
// it in. Sending it without the header would only surface as an
// authentication fault from the server.
var errSOAPSecurityNotInsertable = fmt.Errorf("WS-Security is configured but the request body is not a SOAP envelope with a Body element, so the security header cannot be added")

// securityHeaders builds one WS-Security header (fresh Nonce/Created) for the
// wire and its evidence copy, or "" for both when security is disabled. The
// evidence copy equals the wire header except that a secret-store password's
// Password element value is withheld. An error means security is configured
// but the header could not be built (for example the nonce source failed).
func (s *SOAP) securityHeaders() (wire, evidence string, err error) {
	if !s.security.enabled() {
		return "", "", nil
	}
	wire, evidence, err = buildSecurityHeaders(s.security, s.now().UTC(), s.nonceGenerator)
	if err != nil {
		return "", "", fmt.Errorf("WS-Security header could not be built: %w", err)
	}
	return wire, evidence, nil
}

// insertSOAPSecurityHeader places a prebuilt WS-Security header into the
// envelope's Header (creating one before the Body when there is none). It
// reports false when a header is required but the body is not an envelope
// with a Body element; an empty header needs no insertion and reports true.
// The envelope prefix is the one the Envelope element is written with, and an
// unprefixed (default-namespace) envelope gets an unprefixed Header. Only the
// part before the Body is searched for an existing Header, so a payload
// element named Header is never mistaken for the envelope's.
func insertSOAPSecurityHeader(body []byte, securityXML string) ([]byte, bool) {
	if securityXML == "" {
		return body, true
	}
	bodyStr := strings.TrimSpace(string(body))
	if bodyStr == "" || !looksLikeSOAPEnvelope(bodyStr) {
		return body, false
	}
	prefix := detectEnvelopePrefix(bodyStr)
	qualified := func(local string) string {
		if prefix == "" {
			return local
		}
		return prefix + ":" + local
	}
	quotedName := func(local string) string {
		return regexp.QuoteMeta(qualified(local))
	}

	bodyOpenPattern := compileGeneratedSOAPPattern("body-open:"+prefix, fmt.Sprintf(`(?is)<%s\b[^>]*>`, quotedName("Body")))
	bodyOpenLoc := bodyOpenPattern.FindStringIndex(bodyStr)
	if bodyOpenLoc == nil {
		return body, false
	}
	beforeBody := bodyStr[:bodyOpenLoc[0]]

	// The header is spliced in literally: a regexp replacement template would
	// expand '$' sequences inside a password (or any other header text) and
	// put a different value on the wire than the one configured.
	headerClosePattern := compileGeneratedSOAPPattern("header-close:"+prefix, fmt.Sprintf(`(?is)</%s\s*>`, quotedName("Header")))
	if loc := headerClosePattern.FindStringIndex(beforeBody); loc != nil {
		return []byte(bodyStr[:loc[0]] + securityXML + bodyStr[loc[0]:]), true
	}
	selfClosingHeaderPattern := compileGeneratedSOAPPattern("header-self-close:"+prefix, fmt.Sprintf(`(?is)<%s\b([^>]*)/>`, quotedName("Header")))
	if sub := selfClosingHeaderPattern.FindStringSubmatchIndex(beforeBody); sub != nil {
		attrs := beforeBody[sub[2]:sub[3]]
		replacement := "<" + qualified("Header") + attrs + ">" + securityXML + "</" + qualified("Header") + ">"
		return []byte(bodyStr[:sub[0]] + replacement + bodyStr[sub[1]:]), true
	}
	header := "<" + qualified("Header") + ">" + securityXML + "</" + qualified("Header") + ">"
	return []byte(bodyStr[:bodyOpenLoc[0]] + header + bodyStr[bodyOpenLoc[0]:]), true
}

func looksLikeSOAPEnvelope(body string) bool {
	trimmed := strings.TrimSpace(body)
	return strings.Contains(trimmed, ":Envelope") || strings.Contains(trimmed, "<Envelope")
}

func detectEnvelopePrefix(body string) string {
	matches := envelopePrefixPattern.FindStringSubmatch(body)
	if len(matches) == 2 {
		return matches[1]
	}
	return ""
}

func mergeSOAPNamespaces(version string, namespaces map[string]string) (string, map[string]string, string) {
	allNamespaces := make(map[string]string, len(namespaces)+1)
	for key, value := range namespaces {
		allNamespaces[key] = value
	}
	envelopeURI := soapEnvelopeURI(version)
	namespaceConflict := ""
	if configuredURI, ok := allNamespaces["soapenv"]; ok && configuredURI != envelopeURI {
		namespaceConflict = fmt.Sprintf("prefix soapenv already mapped to %s", configuredURI)
	}
	for key, value := range allNamespaces {
		if value == envelopeURI {
			return key, allNamespaces, namespaceConflict
		}
	}
	allNamespaces["soapenv"] = envelopeURI
	return "soapenv", allNamespaces, namespaceConflict
}

func detectSOAPBodyNamespaceConflict(body string, namespaces map[string]string) string {
	declared := map[string]struct{}{"xml": {}}
	for key := range namespaces {
		declared[key] = struct{}{}
	}
	for _, match := range soapNamespaceDeclPattern.FindAllStringSubmatch(body, -1) {
		if len(match) == 2 {
			declared[match[1]] = struct{}{}
		}
	}

	missing := make(map[string]struct{})
	for _, match := range soapElementPrefixPattern.FindAllStringSubmatch(body, -1) {
		if len(match) == 2 {
			prefix := match[1]
			if _, ok := declared[prefix]; !ok {
				missing[prefix] = struct{}{}
			}
		}
	}
	for _, match := range soapAttributePrefixPattern.FindAllStringSubmatch(body, -1) {
		if len(match) == 2 {
			prefix := match[1]
			if prefix == "xmlns" {
				continue
			}
			if _, ok := declared[prefix]; !ok {
				missing[prefix] = struct{}{}
			}
		}
	}
	if len(missing) == 0 {
		return ""
	}
	prefixes := make([]string, 0, len(missing))
	for prefix := range missing {
		prefixes = append(prefixes, prefix)
	}
	sort.Strings(prefixes)
	return "undeclared prefixes: " + strings.Join(prefixes, ", ")
}

func joinSOAPNamespaceConflicts(existing string, next string) string {
	if existing == "" {
		return next
	}
	if next == "" {
		return existing
	}
	return existing + "; " + next
}

func soapEnvelopeURI(version string) string {
	if version == "1.2" {
		return "http://www.w3.org/2003/05/soap-envelope"
	}
	return "http://schemas.xmlsoap.org/soap/envelope/"
}

func wrapSOAPOperation(body, operation string) string {
	operation = strings.TrimSpace(operation)
	if operation == "" {
		return body
	}
	if strings.Contains(body, "<"+operation) || strings.Contains(body, ":"+operation) {
		return body
	}
	return fmt.Sprintf("<%s>%s</%s>", operation, body, operation)
}

func buildSecurityHeaderXML(security soapSecurityConfig, now time.Time, nonceGenerator func() ([]byte, error)) (string, error) {
	wire, _, err := buildSecurityHeaders(security, now, nonceGenerator)
	return wire, err
}

// buildSecurityHeaders returns the wire header and its evidence copy, built
// from the same Nonce/Created values (a secret-store PasswordDigest's Nonce is
// withheld in the evidence copy).
func buildSecurityHeaders(security soapSecurityConfig, now time.Time, nonceGenerator func() ([]byte, error)) (string, string, error) {
	parts := make([]string, 0, 2)
	evidenceParts := make([]string, 0, 2)
	created := now.UTC().Format(time.RFC3339)

	if security.timestamp {
		expires := now.UTC().Add(security.timestampTTL).Format(time.RFC3339)
		timestamp := `<wsu:Timestamp>` +
			`<wsu:Created>` + xmlEscape(created) + `</wsu:Created>` +
			`<wsu:Expires>` + xmlEscape(expires) + `</wsu:Expires>` +
			`</wsu:Timestamp>`
		parts = append(parts, timestamp)
		evidenceParts = append(evidenceParts, timestamp)
	}

	if security.username != "" || security.password != "" {
		nonceBytes := []byte(nil)
		nonceText := ""
		if security.includeNonce {
			var err error
			nonceBytes, err = nonceGenerator()
			if err != nil {
				return "", "", err
			}
			nonceText = base64.StdEncoding.EncodeToString(nonceBytes)
		}

		passwordValue, passwordURI := security.passwordValue(now, created, nonceBytes)
		usernameToken := func(password, nonce string) string {
			token := `<wsse:UsernameToken>` +
				`<wsse:Username>` + xmlEscape(security.username) + `</wsse:Username>` +
				`<wsse:Password Type="` + passwordURI + `">` + password + `</wsse:Password>`
			if security.includeNonce {
				token += `<wsse:Nonce>` + nonce + `</wsse:Nonce>`
			}
			if security.includeCreated {
				token += `<wsu:Created>` + xmlEscape(created) + `</wsu:Created>`
			}
			return token + `</wsse:UsernameToken>`
		}
		wireToken := usernameToken(xmlEscape(passwordValue), nonceText)
		parts = append(parts, wireToken)
		if security.passwordFromSecretStore && passwordValue != "" {
			// The adapter knows the origin, so it withholds by origin: the
			// Password element, and for a PasswordDigest also the Nonce it
			// was computed from. The engine never infers origin from the
			// placeholder's shape, so an authored "[REDACTED]" digest keeps
			// its script-sourced nonce.
			evidenceNonce := nonceText
			if security.passwordType == "digest" {
				evidenceNonce = redactedSOAPPassword
			}
			evidenceParts = append(evidenceParts, usernameToken(redactedSOAPPassword, evidenceNonce))
		} else {
			evidenceParts = append(evidenceParts, wireToken)
		}
	}

	if len(parts) == 0 {
		return "", "", nil
	}

	const open = `<wsse:Security xmlns:wsse="http://docs.oasis-open.org/wss/2004/01/oasis-200401-wss-wssecurity-secext-1.0.xsd" xmlns:wsu="http://docs.oasis-open.org/wss/2004/01/oasis-200401-wss-wssecurity-utility-1.0.xsd">`
	return open + strings.Join(parts, "") + `</wsse:Security>`, open + strings.Join(evidenceParts, "") + `</wsse:Security>`, nil
}

func (security soapSecurityConfig) enabled() bool {
	return security.timestamp || security.username != "" || security.password != ""
}

func (security soapSecurityConfig) passwordValue(now time.Time, created string, nonce []byte) (string, string) {
	if security.passwordType == "digest" {
		hash := sha1.Sum(append(append(nonce, []byte(created)...), []byte(security.password)...))
		return base64.StdEncoding.EncodeToString(hash[:]), "http://docs.oasis-open.org/wss/2004/01/oasis-200401-wss-username-token-profile-1.0#PasswordDigest"
	}
	return security.password, "http://docs.oasis-open.org/wss/2004/01/oasis-200401-wss-username-token-profile-1.0#PasswordText"
}

func defaultNonceGenerator() ([]byte, error) {
	nonce := make([]byte, 16)
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	return nonce, nil
}

func xmlEscape(value string) string {
	replacer := strings.NewReplacer(
		"&", "&amp;",
		"<", "&lt;",
		">", "&gt;",
		`"`, "&quot;",
		"'", "&apos;",
	)
	return replacer.Replace(value)
}

func detectSOAPFault(body string) (string, string, string, bool) {
	if !looksLikeSOAPEnvelope(body) {
		return "", "", "", false
	}
	faultXML, ok := envelopeBodyFaultInnerXML(body)
	if !ok {
		return "", "", "", false
	}
	reason := firstSOAPTagText(faultXML, "faultstring")
	if reason == "" {
		reason = firstSOAPTagText(faultXML, "Text")
	}
	code := firstSOAPTagText(faultXML, "faultcode")
	if code == "" {
		code = firstSOAPTagText(faultXML, "Value")
	}
	message := "soap fault"
	switch {
	case code != "" && reason != "":
		message = fmt.Sprintf("soap fault: %s: %s", code, reason)
	case reason != "":
		message = fmt.Sprintf("soap fault: %s", reason)
	case code != "":
		message = fmt.Sprintf("soap fault: %s", code)
	}
	return code, classifySOAPFaultCategory(code), message, true
}

// envelopeBodyFaultInnerXML finds a Fault element that is a direct child of
// the envelope's Body, in the envelope's namespace, and returns its inner
// XML (empty for an empty Fault). A payload element named Fault at any other
// depth, or in another namespace, is not a SOAP fault. A body that does not
// parse as XML up to that point has no detectable fault.
func envelopeBodyFaultInnerXML(body string) (string, bool) {
	decoder := xml.NewDecoder(strings.NewReader(body))
	decoder.Strict = false
	decoder.CharsetReader = func(_ string, input io.Reader) (io.Reader, error) { return input, nil }
	depth := 0
	envelopeSpace := ""
	inBody := false
	for {
		token, err := decoder.Token()
		if err != nil {
			return "", false
		}
		switch element := token.(type) {
		case xml.StartElement:
			depth++
			switch {
			case depth == 1:
				if element.Name.Local != "Envelope" {
					return "", false
				}
				envelopeSpace = element.Name.Space
			case depth == 2 && element.Name.Local == "Body" && element.Name.Space == envelopeSpace:
				inBody = true
			case depth == 3 && inBody:
				// An unqualified Fault is accepted too: some servers omit
				// the envelope namespace on it.
				if element.Name.Local != "Fault" || (element.Name.Space != envelopeSpace && element.Name.Space != "") {
					continue
				}
				innerStart := decoder.InputOffset()
				if err := decoder.Skip(); err != nil {
					return "", false
				}
				end := decoder.InputOffset()
				inner := body[innerStart:end]
				if closeAt := strings.LastIndex(inner, "</"); closeAt >= 0 {
					inner = inner[:closeAt]
				} else {
					// A self-closing <Fault/>: the decoder reports the
					// element's end at the start tag itself.
					inner = ""
				}
				return inner, true
			}
		case xml.EndElement:
			if depth == 2 && inBody {
				// The Body closed without a Fault child.
				return "", false
			}
			depth--
		}
	}
}

func firstSOAPTagText(body, tag string) string {
	inner := firstSOAPTagInnerXML(body, tag)
	if inner == "" {
		return ""
	}
	text := strings.TrimSpace(stripXMLTags(inner))
	if text == "" {
		return ""
	}
	return html.UnescapeString(text)
}

func firstSOAPTagInnerXML(body, tag string) string {
	pattern := fmt.Sprintf(`(?is)<(?:[A-Za-z_][A-Za-z0-9_.-]*:)?%s\b[^>]*>(.*?)</(?:[A-Za-z_][A-Za-z0-9_.-]*:)?%s>`, regexp.QuoteMeta(tag), regexp.QuoteMeta(tag))
	re := compileGeneratedSOAPPattern("tag-inner:"+tag, pattern)
	matches := re.FindStringSubmatch(body)
	if len(matches) != 2 {
		return ""
	}
	return matches[1]
}

func stripXMLTags(value string) string {
	var builder strings.Builder
	inTag := false
	for _, r := range value {
		switch r {
		case '<':
			inTag = true
		case '>':
			inTag = false
		default:
			if !inTag {
				builder.WriteRune(r)
			}
		}
	}
	return builder.String()
}

func (s *SOAP) applyDefaults(action *protocol.Action) {
	var defaultHeaders map[string]string
	var defaultHeaderList protocol.HeaderList
	if s != nil && s.http != nil {
		defaultHeaders, defaultHeaderList = s.http.EffectiveDefaultHeaders(action)
	} else if action != nil && action.ResolvedDefaultHeaders {
		defaultHeaders = action.DefaultHeaders
		defaultHeaderList = action.DefaultHeaderList
	}
	version := "1.1"
	charset := "utf-8"
	if s != nil {
		if s.version != "" {
			version = s.version
		}
		if s.defaultCharset != "" {
			charset = s.defaultCharset
		}
	}
	applySOAPDefaultsWithDefaultHeaders(action, version, charset, defaultHeaders, defaultHeaderList)
}

func applySOAPDefaults(action *protocol.Action, version, charset string) {
	var defaultHeaders map[string]string
	var defaultHeaderList protocol.HeaderList
	if action != nil && action.ResolvedDefaultHeaders {
		defaultHeaders = action.DefaultHeaders
		defaultHeaderList = action.DefaultHeaderList
	}
	applySOAPDefaultsWithDefaultHeaders(action, version, charset, defaultHeaders, defaultHeaderList)
}

func applySOAPDefaultsWithDefaultHeaders(action *protocol.Action, version, charset string, defaultHeaders map[string]string, defaultHeaderList protocol.HeaderList) {
	if action == nil {
		return
	}
	if action.Headers == nil {
		action.Headers = make(map[string]string)
	}

	soapAction := ""
	if action.SOAP != nil {
		soapAction = strings.TrimSpace(action.SOAP.Action)
	}

	if !hasConfiguredHeader("Content-Type", action.Headers, action.HeaderList, defaultHeaders, defaultHeaderList) {
		setHeaderCanonical(action.Headers, "Content-Type", defaultSOAPContentType(version, charset, soapAction))
	}
	if version == "1.1" {
		_, actionMapHasSOAPAction := getHeaderValue(action.Headers, "SOAPAction")
		if soapAction == "" && actionMapHasSOAPAction {
			existing, _ := getHeaderValue(action.Headers, "SOAPAction")
			soapAction = strings.Trim(existing, `"`)
		}
		// SOAP 1.1 requires the header, so an unset action is sent as "".
		// A SOAPAction authored in the action header list or the script
		// default headers is left to the HTTP transport instead: writing the
		// empty value into the action map would shadow it.
		if soapAction != "" || actionMapHasSOAPAction || !hasConfiguredHeader("SOAPAction", nil, action.HeaderList, defaultHeaders, defaultHeaderList) {
			setHeaderCanonical(action.Headers, "SOAPAction", quoteSOAPAction(soapAction))
		}
	} else {
		deleteHeaderCanonical(action.Headers, "SOAPAction")
		if soapAction != "" {
			addSOAP12ActionParameter(action, soapAction, defaultHeaders, defaultHeaderList)
		}
	}
	if !hasConfiguredHeader("Accept", action.Headers, action.HeaderList, defaultHeaders, defaultHeaderList) {
		setHeaderCanonical(action.Headers, "Accept", "text/xml, application/soap+xml")
	}
}

// soapSecurityFailure is the failed-sample message for a WS-Security header
// that could not be built or inserted, or "" when the request can be sent.
func soapSecurityFailure(buildErr error, inserted bool) string {
	switch {
	case buildErr != nil:
		return buildErr.Error()
	case !inserted:
		return errSOAPSecurityNotInsertable.Error()
	default:
		return ""
	}
}

// addSOAP12ActionParameter carries the SOAP 1.2 action on an authored
// application/soap+xml Content-Type that has no action parameter. SOAP 1.2
// has no SOAPAction header, so without the parameter a configured action
// would be sent nowhere. The header list is copied, never edited in place.
// A Content-Type that comes only from the script default headers is copied
// onto the action with the parameter added.
func addSOAP12ActionParameter(action *protocol.Action, soapAction string, defaultHeaders map[string]string, defaultHeaderList protocol.HeaderList) {
	if !hasConfiguredHeader("Content-Type", action.Headers, action.HeaderList, nil, nil) {
		if value, ok := effectiveDefaultHeader("Content-Type", defaultHeaders, defaultHeaderList); ok {
			if updated, changed := soap12ContentTypeWithAction(value, soapAction); changed {
				setHeaderCanonical(action.Headers, "Content-Type", updated)
			}
		}
		return
	}
	for key, value := range action.Headers {
		if strings.EqualFold(key, "Content-Type") {
			if updated, ok := soap12ContentTypeWithAction(value, soapAction); ok {
				action.Headers[key] = updated
			}
		}
	}
	action.HeaderList = soap12HeaderListWithAction(action.HeaderList, soapAction)
	// The evidence copy of the list (a snapshot's request headers) gets the
	// parameter the wire list got, with the redacted action when it differs.
	if len(action.RedactedHeaderList) > 0 {
		redactedAction := soapAction
		if action.RedactedSOAP != nil {
			redactedAction = strings.TrimSpace(action.RedactedSOAP.Action)
		}
		if redactedAction != "" {
			action.RedactedHeaderList = soap12HeaderListWithAction(action.RedactedHeaderList, redactedAction)
		}
	}
}

// soap12HeaderListWithAction returns list with the SOAP 1.2 action parameter
// added to each application/soap+xml Content-Type entry that lacks one: a copy
// when anything changes, list itself otherwise.
func soap12HeaderListWithAction(list protocol.HeaderList, soapAction string) protocol.HeaderList {
	var updatedList protocol.HeaderList
	for i, entry := range list {
		if !strings.EqualFold(strings.TrimSpace(entry.Name), "Content-Type") {
			continue
		}
		updated, ok := soap12ContentTypeWithAction(entry.Value, soapAction)
		if !ok {
			continue
		}
		if updatedList == nil {
			updatedList = append(protocol.HeaderList(nil), list...)
		}
		updatedList[i].Value = updated
	}
	if updatedList != nil {
		return updatedList
	}
	return list
}

// effectiveDefaultHeader returns the script default header value the HTTP
// transport would send: an enabled header-list entry wins, and the map only
// counts when the list does not name the header.
func effectiveDefaultHeader(name string, defaultHeaders map[string]string, defaultHeaderList protocol.HeaderList) (string, bool) {
	value, found := "", false
	for _, entry := range defaultHeaderList {
		if entry.Enabled != nil && !*entry.Enabled {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(entry.Name), name) {
			value, found = entry.Value, true
		}
	}
	if found {
		return value, true
	}
	if hasAnyHeaderInList(defaultHeaderList, name) {
		return "", false
	}
	return getHeaderValue(defaultHeaders, name)
}

func soap12ContentTypeWithAction(value, soapAction string) (string, bool) {
	parts := strings.Split(value, ";")
	if !strings.EqualFold(strings.TrimSpace(parts[0]), "application/soap+xml") {
		return value, false
	}
	for _, param := range parts[1:] {
		name, _, _ := strings.Cut(param, "=")
		if strings.EqualFold(strings.TrimSpace(name), "action") {
			return value, false
		}
	}
	return strings.TrimRight(strings.TrimSpace(value), "; ") + "; action=\"" + strings.Trim(soapAction, `"`) + "\"", true
}

func hasConfiguredHeader(name string, actionHeaders map[string]string, actionHeaderList protocol.HeaderList, defaultHeaders map[string]string, defaultHeaderList protocol.HeaderList) bool {
	if hasEnabledHeaderInList(actionHeaderList, name) {
		return true
	}
	if _, ok := getHeaderValue(actionHeaders, name); ok {
		return true
	}
	if hasEnabledHeaderInList(defaultHeaderList, name) {
		return true
	}
	if !hasAnyHeaderInList(defaultHeaderList, name) {
		if _, ok := getHeaderValue(defaultHeaders, name); ok {
			return true
		}
	}
	return false
}

func hasEnabledHeaderInList(headers protocol.HeaderList, name string) bool {
	for _, entry := range headers {
		if entry.Enabled != nil && !*entry.Enabled {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(entry.Name), name) {
			return true
		}
	}
	return false
}

func hasAnyHeaderInList(headers protocol.HeaderList, name string) bool {
	for _, entry := range headers {
		if strings.EqualFold(strings.TrimSpace(entry.Name), name) {
			return true
		}
	}
	return false
}

func quoteSOAPAction(value string) string {
	value = strings.TrimSpace(value)
	value = strings.Trim(value, `"`)
	return `"` + value + `"`
}

func getHeaderValue(headers map[string]string, name string) (string, bool) {
	for key, value := range headers {
		if strings.EqualFold(key, name) {
			return value, true
		}
	}
	return "", false
}

func setHeaderCanonical(headers map[string]string, name string, value string) {
	for key := range headers {
		if strings.EqualFold(key, name) && key != name {
			delete(headers, key)
		}
	}
	headers[name] = value
}

func deleteHeaderCanonical(headers map[string]string, name string) {
	for key := range headers {
		if strings.EqualFold(key, name) {
			delete(headers, key)
		}
	}
}

func defaultSOAPContentType(version, charset, soapAction string) string {
	if version == "1.2" {
		contentType := "application/soap+xml"
		if charset != "" {
			contentType += "; charset=" + charset
		}
		if soapAction != "" {
			contentType += "; action=\"" + soapAction + "\""
		}
		return contentType
	}

	contentType := "text/xml"
	if charset != "" {
		contentType += "; charset=" + charset
	}
	return contentType
}

// BeginIteration delegates cache aging to the shared HTTP runtime.
func (s *SOAP) BeginIteration(ctx context.Context) error {
	if s.http == nil {
		return nil
	}
	return s.http.BeginIteration(ctx)
}
