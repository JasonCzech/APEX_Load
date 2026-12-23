package api

// Masked-secret protocol for runtime overrides.
//
// RuntimeSettingsOverride contains secret-bearing environment, URL, HTTP,
// browser, authentication, proxy, and header fields. This file keeps stored
// secrets from leaking on read and keeps a client that echoes the redaction
// sentinel back on write from clobbering the stored value:
//
//   - maskRuntimeSettings / maskStoredScenario redact sensitive Env values
//     (scrub.Redacted) on every scenario read, operating on clones so stored
//     state is never mutated.
//   - reconcileGroupRuntimeSecrets folds an incoming (possibly masked) override
//     against the prior stored one before persist: a value equal to the sentinel
//     means "unchanged" (keep stored), "" means "clear", anything else is a real
//     new value.
//   - existingGroupRuntime/existingRootRuntime locate the prior stored override by
//     a STABLE key (ScriptID+Name), not array index, so reorder/insert/delete on
//     update never misroutes a preserved secret to the wrong group.
//
// The override contract — and therefore this masking surface — widens with the
// secret-bearing sections (auth/proxy/TLS) added in Phase 2.

import (
	"fmt"
	"net/url"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/analysis"
	"github.com/jasonczech/apexload/pkg/credential"
	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/javarunner"
	"github.com/jasonczech/apexload/pkg/scrub"
	"github.com/jasonczech/apexload/pkg/storage"
)

const defaultManagedTestSparklinePoints = 60

type managedTestMaskOptions struct {
	IncludeHistory   bool
	HistorySince     *time.Time
	HistoryLimit     int
	IncludeSparkline bool
}

// sensitiveEnvKey reports whether a runtime Env variable name looks secret-bearing
// and so its value must be redacted before it leaves the server.
func sensitiveEnvKey(name string) bool {
	// A readable name an import wrote for a credential (API_TKN for
	// API_TOKEN), an env-only abbreviation (GITHUB_PAT, SQL_CONN_STR) and a
	// qualified key (LICENSE_KEY) are ones too.
	return credential.SensitiveEnvName(name) || credential.RuntimeCredentialEnvName(name) ||
		scrub.SensitiveName(name) || legacySensitiveEnvKey(name)
}

// legacySensitiveEnvKey is the rule stored rows were classified by before
// readable credential names existed. Repairing a legacy row moves a literal
// it matches into an unattributed secret reference and drops the value, so
// that repair keeps this rule: a stored CRED_ID or API_TKN literal written
// under it is kept, while new saves use sensitiveEnvKey.
func legacySensitiveEnvKey(name string) bool {
	if scrub.LegacySensitiveName(name) {
		return true
	}
	normalized := strings.NewReplacer("-", "_", ".", "_", " ", "_").Replace(strings.ToLower(strings.TrimSpace(name)))
	// URL-shaped deployment variables frequently embed credentials while their
	// names contain none of the traditional password/token markers. Mask these
	// database/cache/broker DSN aliases as a class; public runtime projections do
	// not need controller-internal connection topology even when a particular
	// value happens to be passwordless.
	for _, marker := range []string{
		"database_url", "db_url", "jdbc_url", "redis_url", "cache_url",
		"broker_url", "amqp_url", "dsn", "connection_string",
	} {
		if normalized == marker || strings.HasSuffix(normalized, "_"+marker) {
			return true
		}
	}
	return false
}

// runtimeCredentialRule selects the classifier a runtime override is read by.
//
// runtimeCredentialRuleCurrent is the rule new saves, runs, plan writes and
// editor reads use. runtimeCredentialRuleStored is frozen: it is the rule
// stored rows were written under, before qualified API-key names
// (x-rapidapi-key, Ocp-Apim-Subscription-Key, LICENSE_KEY), env-only
// abbreviations (GITHUB_PAT), the appium:unlockKey capability, the PAC URL
// leaf and the credential-shaped HTTP auth username were credentials.
// Stored-row repair moves what it classifies into an unattributed reference
// and drops the value, and the library hash form must not move for stored
// content, so both read a stored row by the rule it was written under: a
// literal it kept is kept and keeps its hash. A run still seals such a
// literal under the current rule, in memory, from the value it holds.
type runtimeCredentialRule bool

const (
	runtimeCredentialRuleCurrent runtimeCredentialRule = false
	runtimeCredentialRuleStored  runtimeCredentialRule = true
)

// header reports a credential header (or gRPC metadata) name.
func (r runtimeCredentialRule) header(name string) bool {
	if r == runtimeCredentialRuleStored {
		return scrub.LegacySensitiveHeader(name)
	}
	return scrub.Policy{}.SensitiveHeader(name)
}

// envKey reports a credential env variable name.
func (r runtimeCredentialRule) envKey(name string) bool {
	if r == runtimeCredentialRuleStored {
		return legacySensitiveEnvKey(name)
	}
	return sensitiveEnvKey(name)
}

// metadataKey reports a credential gRPC metadata name. The current rule narrows bare session and auth words
// (runtimeMetadataNameCarriesCredential); the stored rule is the header rule
// stored rows were written under.
func (r runtimeCredentialRule) metadataKey(name string) bool {
	if r == runtimeCredentialRuleStored {
		return scrub.LegacySensitiveHeader(name)
	}
	return runtimeMetadataNameCarriesCredential(name)
}

// freeTextKey reports a credential protocol property, metadata or
// capability name. The current rule narrows bare session and auth words and
// credential locator names (runtimeSettingNameCarriesCredential).
func (r runtimeCredentialRule) freeTextKey(name string) bool {
	if r == runtimeCredentialRuleStored {
		return credential.SensitiveEnvName(name) || legacySensitiveEnvKey(name)
	}
	return runtimeSettingNameCarriesCredential(name, sensitiveEnvKey)
}

// capabilityKey reports an Appium capability credential name.
func (r runtimeCredentialRule) capabilityKey(name string) bool {
	if r == runtimeCredentialRuleStored {
		switch credentialCapabilityTail(name) {
		case "unlockkey", "passcodekey", "llmapikey":
			return false
		}
	}
	return credentialCapabilityKey(name)
}

// maskURL is maskURLSecrets under the rule. Under the current rule a URL leaf
// that is one controller-reserved reference (a credentialed URL sealed whole)
// reads as the sentinel: the internal name is not the user's to see or echo,
// and a masked echo restores the stored reference. The stored rule keeps the
// form library hashes of stored content were taken from.
func (r runtimeCredentialRule) maskURL(raw string) string {
	if r == runtimeCredentialRuleStored {
		masked := maskURLUserinfo(raw)
		if masked == scrub.Redacted {
			return masked
		}
		return scrub.LegacyValueURL(masked)
	}
	if isReservedRuntimeOverrideSecretReference(raw) {
		return scrub.Redacted
	}
	return maskURLSecrets(raw)
}

// envValue reports a credential-shaped value under the rule.
func (r runtimeCredentialRule) envValue(value string) bool {
	return sensitiveEnvValueUnder(r, value)
}

func sensitiveEnvValue(value string) bool {
	return sensitiveEnvValueUnder(runtimeCredentialRuleCurrent, value)
}

// credentialShapedEnvText reports the shape rules sensitiveEnvValue applies
// first: an Authorization scheme prefix, a connection-string key marker, or
// an AWS access key id (16 bytes or more). The dashboard mirrors exactly these
// (hasCredentialShapedText); testdata/runtime_credential_vectors.json
// credential_shaped_text pins both sides.
func credentialShapedEnvText(value string) bool {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return false
	}
	lower := strings.ToLower(trimmed)
	if strings.HasPrefix(lower, "bearer ") || strings.HasPrefix(lower, "basic ") || strings.HasPrefix(lower, "apikey ") ||
		strings.Contains(lower, "sharedaccesskey=") || strings.Contains(lower, "accountkey=") || strings.Contains(lower, "sig=") {
		return true
	}
	return (strings.HasPrefix(trimmed, "AKIA") || strings.HasPrefix(trimmed, "ASIA")) && len(trimmed) >= 16
}

// sensitiveEnvValueUnder is sensitiveEnvValue with the names inside the value
// (query parameters, JSON fields, name=value assignments) classified by rule.
func sensitiveEnvValueUnder(rule runtimeCredentialRule, value string) bool {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return false
	}
	if credentialShapedEnvText(trimmed) {
		return true
	}
	scrubbed := scrub.Value(trimmed, scrub.Policy{})
	if rule == runtimeCredentialRuleStored {
		scrubbed = scrub.LegacyValue(trimmed)
	}
	if scrubbed != trimmed {
		return true
	}
	// net/url represents scheme-less userinfo strings such as
	// "user:password@example.test" as opaque URLs with no parsed User field.
	// They are still credential-bearing and maskURLUserinfo deliberately treats
	// them fail-closed. Reuse that boundary for Env projections too.
	if maskURLUserinfo(trimmed) != trimmed {
		return true
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return false
	}
	if parsed.User != nil {
		return true
	}
	for key, values := range parsed.Query() {
		normalized := strings.ToLower(strings.TrimSpace(key))
		named := scrub.SensitiveName(key)
		if rule == runtimeCredentialRuleStored {
			named = scrub.LegacySensitiveName(key)
		}
		if !named && normalized != "sig" && !strings.HasSuffix(normalized, "signature") {
			continue
		}
		for _, candidate := range values {
			if strings.TrimSpace(candidate) != "" {
				return true
			}
		}
	}
	return false
}

// maskRuntimeSettings returns a clone of the override with sensitive Env values
// replaced by scrub.Redacted. The input is never mutated; a nil input returns nil.
// Import-claim recovery hashes, manifests and provenance use this form, so it
// never changes for stored content. Library export and sync-link hashes use
// maskRuntimeSettingsPortable (this form with project-secret references kept)
// and still accept a hash taken with this form.
//
// Its env keys are classified by legacySensitiveEnvKey, the rule stored rows
// were written under: a literal a stored row keeps (CRED_ID) keeps its hash.
// New saves store readable credential names as secret references, so the
// wider rule adds nothing here. Other carriers are masked by the current rule,
// so a read never shows a credential a new save would seal; a hash recorded
// under the earlier rule still matches (maskRuntimeSettingsUnderStoredRule).
func maskRuntimeSettings(o *RuntimeSettingsOverride) *RuntimeSettingsOverride {
	return maskRuntimeSettingsWithRule(o, false, runtimeCredentialRuleCurrent, runtimeCredentialRuleStored)
}

// maskRuntimeSettingsUnderStoredRule is maskRuntimeSettings with every carrier
// classified by runtimeCredentialRuleStored: the form library hashes took
// before the qualified API-key names and the PAC URL leaf. A hash recorded
// then (a sync link's local hash, an import claim's intended hash) is matched
// against this form too, so stored content does not drift on upgrade.
func maskRuntimeSettingsUnderStoredRule(o *RuntimeSettingsOverride) *RuntimeSettingsOverride {
	return maskRuntimeSettingsWithRule(o, false, runtimeCredentialRuleStored, runtimeCredentialRuleStored)
}

// maskRuntimeSettingsForEditor is maskRuntimeSettings for a scenario response
// the editor loads. A value that is only a project-secret reference names a
// secret rather than holding one, so it stays readable, as in a script, and a
// reopened scenario shows which secret it binds; a controller-owned runtime
// reference stays masked, since an editor cannot author it.
func maskRuntimeSettingsForEditor(o *RuntimeSettingsOverride) *RuntimeSettingsOverride {
	return maskRuntimeSettingsShowingReferences(o, true)
}

func maskRuntimeSettingsShowingReferences(o *RuntimeSettingsOverride, showReferences bool) *RuntimeSettingsOverride {
	return maskRuntimeSettingsWithRule(o, showReferences, runtimeCredentialRuleCurrent, runtimeCredentialRuleCurrent)
}

// maskRuntimeSettingsWithRule masks env keys by envRule and every other
// carrier by rule.
func maskRuntimeSettingsWithRule(o *RuntimeSettingsOverride, showReferences bool, rule, envRule runtimeCredentialRule) *RuntimeSettingsOverride {
	if o == nil {
		return nil
	}
	clone := cloneRuntimeSettings(o)
	for key, value := range clone.Env {
		if showReferences && isProjectSecretReference(value) {
			continue
		}
		// A value sealed to a controller-reserved reference was a
		// credential (by key or by shape); its internal name stays hidden.
		if value != "" && (envRule.envKey(key) || rule.envValue(value) ||
			(rule == runtimeCredentialRuleCurrent && isReservedRuntimeOverrideSecretReference(value))) {
			clone.Env[key] = scrub.Redacted
		}
	}
	clone.BaseURL = rule.maskURL(clone.BaseURL)
	maskHTTPSecrets(clone.HTTP, showReferences, rule)
	maskSOAPSecrets(clone.SOAP, showReferences)
	maskBrowserSecrets(clone.BrowserConfig, showReferences, rule)
	maskJavaVuserRuntimeSecrets(clone.JavaVuser)
	maskRuntimeProtocolSecrets(clone, showReferences, rule)
	if !showReferences {
		maskAppiumDevices(clone.Appium)
	}
	return clone
}

// maskCredentialLeaf redacts a non-empty credential leaf. With showReferences
// (the editor projection) a leaf that is one exact project-secret reference
// names a secret rather than holding one, so it stays readable; a
// controller-reserved reference is always redacted.
func maskCredentialLeaf(value *string, showReferences bool) {
	if *value == "" || (showReferences && isProjectSecretReference(*value)) {
		return
	}
	*value = scrub.Redacted
}

func maskSOAPSecrets(soap *dsl.SOAPConfig, showReferences bool) {
	if soap == nil || soap.WSSecurity == nil || soap.WSSecurity.UsernameToken == nil {
		return
	}
	token := soap.WSSecurity.UsernameToken
	authActive := token.PasswordType != "" || token.Password != ""
	if token.Username != "" &&
		(authActive ||
			isReservedRuntimeOverrideSecretReference(token.Username) ||
			sensitiveEnvValue(token.Username)) {
		maskCredentialLeaf(&token.Username, showReferences)
	}
	maskCatalogSecretFields("soap", soap, showReferences)
}

// maskCatalogSecretFields redacts the catalog Secret fields of one typed
// section in place (runtimeCatalogSecretFields).
func maskCatalogSecretFields(section string, value any, showReferences bool) {
	for _, field := range runtimeCatalogSecretFieldsOf(section) {
		leaf := field.in(value)
		if leaf == nil {
			continue
		}
		if field.referenceOnly {
			maskBrowserSessionLeaf(leaf)
			continue
		}
		maskCredentialLeaf(leaf, showReferences)
	}
}

func maskJavaVuserRuntimeSecrets(java *RuntimeJavaVuserOverride) {
	if java == nil {
		return
	}
	for index, parameter := range java.AdditionalVMParameters {
		if javarunner.ContainsSensitiveVMParameterValue(parameter) {
			java.AdditionalVMParameters[index] = scrub.Redacted
		}
	}
}

// maskHTTPSecrets redacts the secret-bearing fields and header values of an HTTP
// override section in place on a cloned section.
func maskHTTPSecrets(http *dsl.HTTPConfig, showReferences bool, rule runtimeCredentialRule) {
	if http == nil {
		return
	}
	authActive := http.Auth.Type != "" || http.Auth.Password != "" || http.Auth.Token != ""
	if http.Auth.Username != "" &&
		(authActive ||
			isReservedRuntimeOverrideSecretReference(http.Auth.Username) ||
			rule.envValue(http.Auth.Username)) {
		maskCredentialLeaf(&http.Auth.Username, showReferences)
	}
	maskCredentialLeaf(&http.Proxy.Username, showReferences)
	maskCatalogSecretFields("http", http, showReferences)
	http.Proxy.URL = rule.maskURL(http.Proxy.URL)
	if rule == runtimeCredentialRuleCurrent || textHasReservedRuntimeSecretReference(http.Proxy.PACURL) {
		http.Proxy.PACURL = rule.maskURL(http.Proxy.PACURL)
	}
	// The editor projection keeps a header that is a project-secret
	// reference, alone or after an Authorization scheme, readable.
	headerReference := func(value string) bool {
		return showReferences && isExecutionPlanSchemedSecretReference(value)
	}
	for name, value := range http.DefaultHeaders {
		if value != "" && !headerReference(value) && runtimeHTTPHeaderSecretBearingUnder(rule, name, value) {
			if strings.EqualFold(strings.TrimSpace(name), "Cookie") {
				if masked, ok := maskCookieHeaderValue(value); ok {
					http.DefaultHeaders[name] = masked
					continue
				}
			}
			http.DefaultHeaders[name] = scrub.Redacted
		}
	}
	for index := range http.DefaultHeaderList {
		header := &http.DefaultHeaderList[index]
		if header.Value != "" && !headerReference(header.Value) && runtimeHTTPHeaderSecretBearingUnder(rule, header.Name, header.Value) {
			if strings.EqualFold(strings.TrimSpace(header.Name), "Cookie") {
				if masked, ok := maskCookieHeaderValue(header.Value); ok {
					header.Value = masked
					continue
				}
			}
			header.Value = scrub.Redacted
		}
	}
}

// runtimeHTTPHeaderSecretBearing covers both semantic header names and
// credential-shaped values. The reserved-reference case is the protected form
// of a credential-shaped plaintext value: it must remain masked after the
// plaintext has moved into governed secret storage.
func runtimeHTTPHeaderSecretBearing(name, value string) bool {
	return runtimeHTTPHeaderSecretBearingUnder(runtimeCredentialRuleCurrent, name, value)
}

// runtimeHTTPHeaderSecretBearingUnder is runtimeHTTPHeaderSecretBearing with
// the header name classified by rule.
func runtimeHTTPHeaderSecretBearingUnder(rule runtimeCredentialRule, name, value string) bool {
	return rule.header(name) ||
		rule.envValue(value) ||
		isReservedRuntimeOverrideSecretReference(value)
}

type cookieHeaderPair struct {
	name  string
	value string
}

func parseCookieHeaderValue(value string) ([]cookieHeaderPair, bool) {
	parts := strings.Split(value, ";")
	pairs := make([]cookieHeaderPair, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		separator := strings.IndexByte(part, '=')
		if separator <= 0 {
			return nil, false
		}
		name := strings.TrimSpace(part[:separator])
		if name == "" || strings.ContainsAny(name, "\r\n") {
			return nil, false
		}
		pairs = append(pairs, cookieHeaderPair{
			name:  name,
			value: strings.TrimSpace(part[separator+1:]),
		})
	}
	return pairs, len(pairs) > 0
}

func formatCookieHeaderValue(pairs []cookieHeaderPair) string {
	values := make([]string, 0, len(pairs))
	for _, pair := range pairs {
		values = append(values, pair.name+"="+pair.value)
	}
	return strings.Join(values, "; ")
}

func maskCookieHeaderValue(value string) (string, bool) {
	pairs, ok := parseCookieHeaderValue(value)
	if !ok {
		return "", false
	}
	for index := range pairs {
		pairs[index].value = scrub.Redacted
	}
	return formatCookieHeaderValue(pairs), true
}

func maskBrowserSecrets(browser *dsl.BrowserConfig, showReferences bool, rule runtimeCredentialRule) {
	if browser == nil {
		return
	}
	maskCredentialLeaf(&browser.HTTPCredentials.Username, showReferences)
	maskCredentialLeaf(&browser.Proxy.Username, showReferences)
	browser.Proxy.Server = rule.maskURL(browser.Proxy.Server)
	// List elements have no catalog entry of their own (the catalog lists
	// client_certificates and session.identities whole), so their
	// credentials are named here.
	for index := range browser.ClientCertificates {
		maskCredentialLeaf(&browser.ClientCertificates[index].Passphrase, showReferences)
	}
	// The session leaves held only whole project-secret references before
	// they were masked (the DSL requires that), so such a reference stays
	// byte-identical in every form: library hashes of stored content do not
	// change and an export keeps its binding. A controller-owned sealed
	// reference, or anything else, is redacted.
	if session := browser.Session; session != nil {
		for index := range session.Identities {
			identity := &session.Identities[index]
			maskBrowserSessionLeaf(&identity.Password)
			maskBrowserSessionLeaf(&identity.StorageState)
		}
	}
	maskCatalogSecretFields("browser_config", browser, showReferences)
}

func maskBrowserSessionLeaf(value *string) {
	if *value == "" || isProjectSecretReference(*value) {
		return
	}
	*value = scrub.Redacted
}

// isProjectSecretReference reports one exact {{secret.NAME}} reference to a
// project secret: it names a secret rather than holding one. A
// controller-reserved APEX_RUNTIME_OVERRIDE_* reference is not one.
func isProjectSecretReference(value string) bool {
	return runtimeOverrideExactSecretPattern.MatchString(strings.TrimSpace(value)) && !isReservedRuntimeOverrideSecretReference(value)
}

func maskURLUserinfo(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return raw
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		if hasSchemeLessURLUserinfo(trimmed) {
			return scrub.Redacted
		}
		return raw
	}
	if parsed.User == nil {
		if hasSchemeLessURLUserinfo(trimmed) {
			return scrub.Redacted
		}
		return raw
	}
	parsed.User = url.User(scrub.Redacted)
	return parsed.String()
}

// url.Parse treats a scheme-less value as a path, so recognize only the
// credential shape user:password@host. A bare '@' is common in email addresses
// and URL paths and is not evidence that the whole value is secret.
func hasSchemeLessURLUserinfo(raw string) bool {
	at := strings.LastIndex(raw, "@")
	if at <= 0 || at == len(raw)-1 {
		return false
	}
	colon := strings.Index(raw[:at], ":")
	if colon <= 0 || colon >= at-1 {
		return false
	}
	// Opaque URI schemes can legitimately contain an email address after their
	// colon. They are not scheme-less authorities and must remain visible.
	switch strings.ToLower(raw[:colon]) {
	case "mailto", "tel", "urn", "data":
		return false
	}
	// In an absolute URL, the colon belongs to the scheme rather than a
	// username/password pair (for example /users/@me after https://host).
	if strings.HasPrefix(raw[colon+1:], "//") {
		return false
	}
	// Userinfo belongs to an authority, so it cannot contain path, query, or
	// fragment delimiters and it must be followed by a real host. Parsing with
	// a synthetic authority prefix also validates bracketed IPv6 and ports.
	if strings.ContainsAny(raw[:at], "/?# \t\r\n") {
		return false
	}
	parsed, err := url.Parse("//" + raw)
	return err == nil && parsed.User != nil && parsed.User.Username() != "" && parsed.Hostname() != ""
}

// maskURLSecrets redacts both authority userinfo and credential-shaped query or
// fragment values. Query credentials are common in generated service URLs, and
// runtime overrides are returned to project viewers and persisted in archives.
func maskURLSecrets(raw string) string {
	masked := maskURLUserinfo(raw)
	if masked == scrub.Redacted {
		return masked
	}
	return scrub.ValueURLWithNames(masked, runtimeURLCredentialQueryName)
}

// runtimeURLCredentialQueryName reports a URL query or fragment name whose
// value is a credential: a credential name (token, subscription-key, ...) or
// a signature (a SAS sig=, X-Amz-Signature), the shapes the env value rule
// recognizes. A bare code= stays readable (OAuth callbacks).
func runtimeURLCredentialQueryName(name string) bool {
	normalized := strings.ToLower(strings.TrimSpace(name))
	return scrub.SensitiveName(name) || normalized == "sig" || strings.HasSuffix(normalized, "signature")
}

func isMaskedURLUserinfo(raw string) bool {
	if isRedactionSentinel(raw) {
		return true
	}
	parsed, err := parseURLWithMaskedUserinfo(strings.TrimSpace(raw))
	return err == nil && parsed.User != nil && isRedactionSentinel(parsed.User.Username())
}

// isRedactionSentinel reports whether value is the redaction sentinel. The
// reconcile and seal passes both use it, so a padded or lower-case echo is
// restored like the canonical one rather than skipping reconcile and being
// sealed as a reference with no value.
func isRedactionSentinel(value string) bool {
	return strings.EqualFold(strings.TrimSpace(value), scrub.Redacted)
}

// containsRedactionSentinel reports whether value carries the sentinel
// anywhere, raw or percent-encoded, in any case.
func containsRedactionSentinel(value string) bool {
	upper := strings.ToUpper(value)
	return strings.Contains(upper, scrub.Redacted) || strings.Contains(upper, redactionSentinelEscaped)
}

// redactionSentinelEscaped is the sentinel as it appears percent-encoded in a
// URL component.
const redactionSentinelEscaped = "%5BREDACTED%5D"

// isURLComponentSentinel reports a URL query/fragment value or userinfo part
// that is the sentinel, raw or percent-encoded.
func isURLComponentSentinel(value string) bool {
	if isRedactionSentinel(value) {
		return true
	}
	decoded, err := url.QueryUnescape(value)
	return err == nil && isRedactionSentinel(decoded)
}

// maskedURLUserinfoPattern finds the authority sentinel (alone or as
// sentinel:sentinel) in any case, so it can be encoded before parsing.
var maskedURLUserinfoPattern = regexp.MustCompile(`(?i)\[redacted\](:\[redacted\])?@`)

// runtimeReconcileReport collects the paths of masked credentials reconcile
// could not restore: the client echoed the sentinel but no saved value exists
// at that place (a renamed group or key, a changed script, a copied row). A
// request write refuses them rather than storing an empty credential.
type runtimeReconcileReport struct {
	unresolved []string
	// inheritedDevices are the device lists the row may take over from the
	// layers below it (inheritedDeviceLists): an editor may send one of them
	// back masked. unknownDevices
	// names the masked entries that match no saved one; they are kept apart
	// from unresolved, since a device list is never dropped for one.
	inheritedDevices [][]dsl.AppiumDevice
	// inheritedCapabilities are those layers' capabilities, which may name a
	// device too.
	inheritedCapabilities []map[string]any
	unknownDevices        []string
}

func (r *runtimeReconcileReport) unmatched(path string) {
	if r == nil || slices.Contains(r.unresolved, path) {
		return
	}
	r.unresolved = append(r.unresolved, path)
}

// err names the unresolved masked credentials of owner ("scenario", or
// `group "name"`), or returns nil when every sentinel was restored.
func (r *runtimeReconcileReport) err(owner string) error {
	if r == nil {
		return nil
	}
	if len(r.unresolved) == 0 {
		if len(r.unknownDevices) > 0 {
			return unknownDevicesError(owner, r.unknownDevices)
		}
		return nil
	}
	return fmt.Errorf("%s runtime override %s: the masked credential has no saved value to keep (the group, its script or the key changed, or the row was copied); re-enter or clear the credential", owner, strings.Join(r.unresolved, ", "))
}

// parseURLWithMaskedUserinfo accepts the display-safe raw sentinel emitted by
// scrub.ValueURL in an authority. net/url correctly rejects raw '[' and ']'
// inside userinfo, so encode only the authority sentinel before parsing; query
// and fragment sentinels must remain byte-identical for component reconciliation.
func parseURLWithMaskedUserinfo(raw string) (*url.URL, error) {
	escapedUser := url.User(scrub.Redacted).String()
	escapedPassword := url.UserPassword(scrub.Redacted, scrub.Redacted).String()
	raw = maskedURLUserinfoPattern.ReplaceAllStringFunc(raw, func(match string) string {
		if strings.Contains(match, ":") {
			return escapedPassword + "@"
		}
		return escapedUser + "@"
	})
	return url.Parse(raw)
}

// reconcileMaskedURL restores only redacted URL components from the prior
// stored value. Non-secret edits to the host, path, or other query parameters
// survive an ordinary read/edit/write cycle, while an orphaned sentinel is
// removed rather than persisted as a runnable credential.
func reconcileMaskedURL(incoming, prior string) string {
	reconciled, _ := reconcileMaskedURLChecked(incoming, prior)
	return reconciled
}

// reconcileMaskedURLChecked is reconcileMaskedURL that also reports whether
// every sentinel was restored. A sentinel with no prior component, a
// placeholder password beside a different typed user name, or a value that no
// longer parses reports false.
func reconcileMaskedURLChecked(incoming, prior string) (string, bool) {
	if !containsRedactionSentinel(incoming) && !isMaskedURLUserinfo(incoming) {
		return incoming, true
	}
	if isRedactionSentinel(incoming) {
		return prior, strings.TrimSpace(prior) != ""
	}
	parsed, err := parseURLWithMaskedUserinfo(strings.TrimSpace(incoming))
	if err != nil {
		return prior, false
	}
	var previous *url.URL
	if strings.TrimSpace(prior) != "" {
		previous, err = url.Parse(strings.TrimSpace(prior))
		if err != nil {
			return prior, false
		}
	}
	resolved := true
	if parsed.User != nil {
		password, hasPassword := parsed.User.Password()
		switch {
		case isURLComponentSentinel(parsed.User.Username()):
			parsed.User = nil
			if previous != nil && previous.User != nil {
				parsed.User = previous.User
			} else {
				resolved = false
			}
		case hasPassword && isURLComponentSentinel(password):
			// A placeholder password beside a typed user name keeps the
			// saved password only for the same user; any other user name
			// is a new credential whose password was never entered.
			priorPassword, priorHasPassword := "", false
			if previous != nil && previous.User != nil {
				priorPassword, priorHasPassword = previous.User.Password()
			}
			if priorHasPassword && previous.User.Username() == parsed.User.Username() {
				parsed.User = url.UserPassword(parsed.User.Username(), priorPassword)
			} else {
				parsed.User = url.User(parsed.User.Username())
				resolved = false
			}
		}
	}
	priorQuery := ""
	priorFragment := ""
	if previous != nil {
		priorQuery = previous.RawQuery
		priorFragment = previous.Fragment
	}
	var queryResolved, fragmentResolved bool
	parsed.RawQuery, queryResolved = reconcileMaskedURLSegment(parsed.RawQuery, priorQuery)
	parsed.Fragment, fragmentResolved = reconcileMaskedURLSegment(parsed.Fragment, priorFragment)
	parsed.RawFragment = ""
	return parsed.String(), resolved && queryResolved && fragmentResolved
}

func reconcileMaskedURLSegment(incoming, prior string) (string, bool) {
	if !containsRedactionSentinel(incoming) {
		return incoming, true
	}
	priorValues := make(map[string][]string)
	for _, part := range strings.Split(prior, "&") {
		key, value, hasValue := strings.Cut(part, "=")
		if !hasValue {
			priorValues[""] = append(priorValues[""], part)
			continue
		}
		priorValues[normalizedURLParamKey(key)] = append(priorValues[normalizedURLParamKey(key)], value)
	}
	occurrences := make(map[string]int)
	parts := strings.Split(incoming, "&")
	out := make([]string, 0, len(parts))
	resolved := true
	for _, part := range parts {
		key, value, hasValue := strings.Cut(part, "=")
		lookupKey := ""
		if hasValue {
			lookupKey = normalizedURLParamKey(key)
		}
		index := occurrences[lookupKey]
		occurrences[lookupKey] = index + 1
		if (hasValue && isURLComponentSentinel(value)) || (!hasValue && isURLComponentSentinel(part)) {
			values := priorValues[lookupKey]
			if index >= len(values) || values[index] == "" {
				resolved = false
				continue
			}
			if hasValue {
				out = append(out, key+"="+values[index])
			} else {
				out = append(out, values[index])
			}
			continue
		}
		out = append(out, part)
	}
	return strings.Join(out, "&"), resolved
}

func normalizedURLParamKey(raw string) string {
	if decoded, err := url.QueryUnescape(raw); err == nil {
		raw = decoded
	}
	return strings.ToLower(raw)
}

// maskRunArchiveRecord preserves portable run facts while removing controller
// filesystem and object-store topology from viewer-facing test representations.
func maskRunArchiveRecord(record *storage.RunArchiveRecord) *storage.RunArchiveRecord {
	if record == nil {
		return nil
	}
	masked := *record
	masked.ArchiveBackend = ""
	masked.ArchivePath = ""
	masked.ManifestPath = ""
	masked.ArchiveURI = ""
	masked.ManifestURI = ""
	return &masked
}

// maskStoredScenario returns a shallow copy of the scenario with root and
// per-group runtime Env secrets redacted, so stored secrets never leak. It is
// the form library export and content hashes use; responses use
// maskStoredScenarioForEditor. The original scenario (and its overrides) are
// left untouched.
func maskStoredScenario(scenario *StoredScenario) *StoredScenario {
	return maskStoredScenarioWith(scenario, maskRuntimeSettings)
}

// maskStoredScenarioUnderStoredRule is maskStoredScenario in the form library
// hashes took before the current credential rule
// (maskRuntimeSettingsUnderStoredRule).
func maskStoredScenarioUnderStoredRule(scenario *StoredScenario) *StoredScenario {
	return maskStoredScenarioWith(scenario, maskRuntimeSettingsUnderStoredRule)
}

// maskStoredScenarioForEditor is maskStoredScenario for a scenario response,
// which shows project-secret references (maskRuntimeSettingsForEditor).
func maskStoredScenarioForEditor(scenario *StoredScenario) *StoredScenario {
	return maskStoredScenarioWith(scenario, maskRuntimeSettingsForEditor)
}

func maskStoredScenarioWith(scenario *StoredScenario, mask func(*RuntimeSettingsOverride) *RuntimeSettingsOverride) *StoredScenario {
	if scenario == nil {
		return nil
	}
	masked := *scenario
	masked.RuntimeSettings = mask(scenario.RuntimeSettings)
	masked.InputWarnings = cloneEffectiveInputsIssues(scenario.InputWarnings)
	if len(scenario.Scripts) > 0 {
		refs := cloneScenarioScriptRefs(scenario.Scripts)
		for i := range refs {
			refs[i].RuntimeSettings = mask(refs[i].RuntimeSettings)
			refs[i].ParameterOverrides = maskParameterOverridesSecrets(refs[i].ParameterOverrides)
		}
		masked.Scripts = refs
	}
	return &masked
}

func maskParameterOverridesSecrets(overrides map[string]dsl.ParameterPatch) map[string]dsl.ParameterPatch {
	if len(overrides) == 0 {
		return nil
	}
	out := dsl.CloneParameterPatches(overrides)
	for paramName, patch := range out {
		sensitiveKey := sensitiveEnvKey(paramName)
		if patch.Values != nil {
			vals := *patch.Values
			for i, val := range vals {
				if val != "" && !isPortableTemplateBinding(val) && (sensitiveKey || sensitiveEnvValue(val)) {
					vals[i] = scrub.Redacted
				}
			}
		}
		// The other fields (charset, format, column, data_source...) say how
		// a value is made, not what it is; the save path never refuses them as
		// credentials, so a read that masked one by its shape would make
		// every save of the read refuse its own placeholder.
	}
	return out
}

// maskStoredScenarios masks each scenario in a list response.
func maskStoredScenarios(scenarios []*StoredScenario) []*StoredScenario {
	if scenarios == nil {
		return nil
	}
	masked := make([]*StoredScenario, len(scenarios))
	for i, scenario := range scenarios {
		masked[i] = maskStoredScenarioForEditor(scenario)
	}
	return masked
}

// maskManagedTest returns a shallow copy of a test with its runtime-override secrets
// (root and per-group) redacted, so test reads never leak stored secrets. The
// unexported compiled-script field is not JSON-serialized, so only RuntimeSettings
// needs masking.
func maskManagedTest(test *ManagedTest) *ManagedTest {
	return maskManagedTestWithOptions(test, managedTestMaskOptions{IncludeSparkline: true})
}

func maskManagedTestWithOptions(test *ManagedTest, opts managedTestMaskOptions) *ManagedTest {
	if test == nil {
		return nil
	}
	masked := *test
	if opts.IncludeHistory {
		masked.History = selectLiveMetricsHistory(test.History, opts.HistorySince, opts.HistoryLimit)
	} else {
		masked.History = nil
	}
	if opts.IncludeSparkline {
		if len(test.History) == 0 && len(test.Sparkline) > 0 {
			masked.Sparkline = append([]TestSparklinePoint(nil), test.Sparkline...)
		} else {
			masked.Sparkline = buildManagedTestSparkline(test.History, test.LiveMetrics, defaultManagedTestSparklinePoints)
		}
	} else {
		masked.Sparkline = nil
	}
	masked.RuntimeSettings = maskRuntimeSettingsOn(test.RuntimeSettings, runDeviceProvider(test.Groups))
	masked.Archive = maskRunArchiveRecord(test.Archive)
	masked.ImportedFrom = cloneRunArchiveImportProvenance(test.ImportedFrom)
	if masked.GoalAttainment == nil && test.Archive != nil {
		// A run loaded from storage carries its goal attainment only in its
		// archive's trend point.
		masked.GoalAttainment = goalAttainmentSummaryFromArchive(test.Archive.TrendPointJSON)
	}
	if len(test.Groups) > 0 {
		groups := make([]TestGroup, len(test.Groups))
		copy(groups, test.Groups)
		for i := range groups {
			groups[i].RuntimeSettings = maskRuntimeSettingsOn(groups[i].RuntimeSettings, groups[i].DeviceProvider)
			groups[i].DeviceApp = deviceAppForReaders(groups[i].DeviceApp)
		}
		masked.Groups = groups
	}
	return &masked
}

// maskManagedTests masks each test in a list (used by the test list endpoints).
func maskManagedTests(tests []*ManagedTest) []*ManagedTest {
	if tests == nil {
		return nil
	}
	masked := make([]*ManagedTest, len(tests))
	for i, t := range tests {
		masked[i] = maskManagedTestWithOptions(t, managedTestMaskOptions{IncludeSparkline: true})
	}
	return masked
}

// maskTestGroupsRuntimeSettings clones test groups and redacts every runtime
// secret-bearing field. Archive and manifest surfaces use this helper because
// they serialize TestGroup directly instead of going through maskManagedTest.
func maskTestGroupsRuntimeSettings(groups []TestGroup) []TestGroup {
	masked := cloneArchiveTestGroups(groups)
	for i := range masked {
		masked[i].RuntimeSettings = maskRuntimeSettingsOn(masked[i].RuntimeSettings, masked[i].DeviceProvider)
		masked[i].DeviceApp = deviceAppForReaders(masked[i].DeviceApp)
	}
	return masked
}

// maskRunArchiveProvenance returns a copy safe to persist or return to readers.
// Provenance is long-lived evidence and may be downloaded by project viewers,
// so it must never retain runnable credentials.
func maskRunArchiveProvenance(provenance RunArchiveProvenance) RunArchiveProvenance {
	provenance.BrowserAuthoredSources = cloneBrowserAuthoredDefinitions(provenance.BrowserAuthoredSources)
	provenance.LiveTables = cloneLiveTableArchiveSummaries(provenance.LiveTables)
	provenance.ProjectLiveTables = append([]RunArchiveProjectLiveTableAttachment(nil), provenance.ProjectLiveTables...)
	provenance.TelemetryPolicy = cloneTelemetryBudgetPolicy(provenance.TelemetryPolicy)
	provenance.PolicyPins = cloneRunPolicyPins(provenance.PolicyPins)
	provenance.TelemetryAcceptancePolicy = cloneTelemetryAcceptancePolicySnapshot(provenance.TelemetryAcceptancePolicy)
	provenance.MetricSLAs = analysis.CloneRunMetricSLAFreeze(provenance.MetricSLAs)
	provenance.ExecutionSettings.Thresholds = cloneThresholdSettings(provenance.ExecutionSettings.Thresholds)
	provenance.TrafficProfile = cloneTrafficProfile(provenance.TrafficProfile)
	provenance.RuntimeSettings = maskRuntimeSettingsOn(provenance.RuntimeSettings, runDeviceProvider(provenance.Groups))
	provenance.ELKCapture = cloneELKCaptureConfig(provenance.ELKCapture)
	provenance.DynatraceCapture = cloneDynatraceCaptureConfig(provenance.DynatraceCapture)
	provenance.Groups = maskTestGroupsRuntimeSettings(provenance.Groups)
	provenance.Inputs = maskRunInputsSnapshot(provenance.Inputs)
	provenance.ImportedFrom = cloneRunArchiveImportProvenance(provenance.ImportedFrom)
	provenance.DeviceApps = cloneRunDeviceApps(provenance.DeviceApps)
	return provenance
}

func maskRunArchiveManifest(manifest *RunArchiveManifest) *RunArchiveManifest {
	if manifest == nil {
		return nil
	}
	// Telemetry text is scrubbed with the run's own redaction rules, read
	// before the provenance holding them is masked (TEL-B).
	masked := *scrubTelemetryText(manifest, newTelemetryTextScrubber(manifest))
	masked.Provenance = maskRunArchiveProvenance(masked.Provenance)
	if masked.InitialProvenance != nil {
		initial := maskRunArchiveProvenance(*masked.InitialProvenance)
		masked.InitialProvenance = &initial
	}
	return &masked
}

func selectLiveMetricsHistory(history []*LiveMetrics, since *time.Time, limit int) []*LiveMetrics {
	if len(history) == 0 {
		return nil
	}
	start := 0
	if since != nil && !since.IsZero() {
		start = len(history)
		for i, point := range history {
			if point != nil && point.Timestamp.After(*since) {
				start = i
				break
			}
		}
	}
	selected := history[start:]
	if limit > 0 && len(selected) > limit {
		selected = selected[len(selected)-limit:]
	}
	if len(selected) == 0 {
		return nil
	}
	return append([]*LiveMetrics(nil), selected...)
}

func buildManagedTestSparkline(history []*LiveMetrics, live *LiveMetrics, limit int) []TestSparklinePoint {
	if limit <= 0 {
		return nil
	}
	points := history
	if len(points) == 0 && live != nil {
		points = []*LiveMetrics{live}
	}
	if len(points) == 0 {
		return nil
	}
	count := len(points)
	if count > limit {
		count = limit
	}
	out := make([]TestSparklinePoint, 0, count)
	if count == 1 {
		if point := points[len(points)-1]; point != nil {
			out = append(out, TestSparklinePoint{Timestamp: point.Timestamp, TPS: point.TPS})
		}
		return out
	}
	last := len(points) - 1
	for i := 0; i < count; i++ {
		index := i * last / (count - 1)
		point := points[index]
		if point == nil {
			continue
		}
		out = append(out, TestSparklinePoint{Timestamp: point.Timestamp, TPS: point.TPS})
	}
	return out
}

// reconcileGroupRuntimeSecrets folds an incoming (possibly client-masked) override
// against the prior stored override for the same group before persist. Per Env key:
//
//	value == scrub.Redacted -> keep the prior stored value (client echoed the mask)
//	value == ""             -> clear (drop the key)
//	any other value         -> persist verbatim (a real new value); the
//	                           scenario save seals it under a fresh governed
//	                           name and retires the superseded one after commit
//	                           (the governed store is create-only)
//
// Non-Env fields pass through unchanged. The returned override is a clone; inputs
// are never mutated.
func reconcileGroupRuntimeSecrets(incoming, prior *RuntimeSettingsOverride) *RuntimeSettingsOverride {
	return reconcileGroupRuntimeSecretsReporting(incoming, prior, nil)
}

// reconcileGroupRuntimeSecretsReporting is reconcileGroupRuntimeSecrets that
// records in report every sentinel it could not restore from prior.
func reconcileGroupRuntimeSecretsReporting(incoming, prior *RuntimeSettingsOverride, report *runtimeReconcileReport) *RuntimeSettingsOverride {
	if incoming == nil {
		return nil
	}
	result := cloneRuntimeSettings(incoming)
	if result.HTTP != nil {
		var priorHTTP *dsl.HTTPConfig
		if prior != nil {
			priorHTTP = prior.HTTP
		}
		reconcileHTTPSecrets(result.HTTP, priorHTTP, report)
	}
	if result.SOAP != nil {
		var priorSOAP *dsl.SOAPConfig
		if prior != nil {
			priorSOAP = prior.SOAP
		}
		reconcileSOAPSecrets(result.SOAP, priorSOAP, report)
	}
	if result.BrowserConfig != nil {
		var priorBrowser *dsl.BrowserConfig
		if prior != nil {
			priorBrowser = prior.BrowserConfig
		}
		reconcileBrowserSecrets(result.BrowserConfig, priorBrowser, report)
	}
	if result.JavaVuser != nil {
		var priorJava *RuntimeJavaVuserOverride
		if prior != nil {
			priorJava = prior.JavaVuser
		}
		reconcileJavaVuserRuntimeSecrets(result.JavaVuser, priorJava)
		if slices.ContainsFunc(result.JavaVuser.AdditionalVMParameters, isRedactionSentinel) {
			report.unmatched("java_vuser.additional_vm_parameters")
		}
	}
	reconcileRuntimeProtocolSecretsReporting(result, prior, report)
	if result.Appium != nil {
		restoreAppiumDevices(result.Appium.Devices, prior, report)
		restoreAppiumCapabilities(result.Appium, prior, report)
	}
	priorBaseURL := ""
	if prior != nil {
		priorBaseURL = prior.BaseURL
	}
	var baseURLResolved bool
	if result.BaseURL, baseURLResolved = reconcileMaskedURLChecked(result.BaseURL, priorBaseURL); !baseURLResolved {
		report.unmatched("base_url")
	}
	if len(result.Env) > 0 {
		var priorEnv map[string]string
		if prior != nil {
			priorEnv = prior.Env
		}
		for key, value := range result.Env {
			switch {
			case isRedactionSentinel(value):
				if priorValue, ok := priorEnv[key]; ok {
					result.Env[key] = priorValue
				} else {
					delete(result.Env, key)
					report.unmatched("env." + key)
				}
			case value == "":
				delete(result.Env, key)
			}
		}
		if len(result.Env) == 0 {
			result.Env = nil
		}
	}
	return result
}

// reconcileJavaVuserRuntimeSecrets restores a masked JVM argument only at the
// same list position. Positional matching is intentionally strict: restoring
// by a neighboring value after a reorder could copy a credential into a
// different system property. Cardinality changes are ambiguous even when the
// remaining sentinel occupies a formerly sensitive position (for example,
// deleting one of two adjacent masked arguments), so every sentinel is left
// unresolved in that case; the caller reports it, so a request write refuses
// it rather than storing the sentinel as a JVM argument.
func reconcileJavaVuserRuntimeSecrets(incoming, prior *RuntimeJavaVuserOverride) {
	if incoming == nil || prior == nil ||
		len(incoming.AdditionalVMParameters) != len(prior.AdditionalVMParameters) {
		return
	}
	for index, parameter := range incoming.AdditionalVMParameters {
		if !isRedactionSentinel(parameter) {
			continue
		}
		priorParameter := prior.AdditionalVMParameters[index]
		if !javarunner.ContainsSensitiveVMParameterValue(priorParameter) {
			continue
		}
		incoming.AdditionalVMParameters[index] = priorParameter
	}
}

// reconcileHTTPSecrets restores HTTP secret fields the client echoed back as the
// redaction sentinel from the prior stored section; "" clears, any other value
// persists. A sentinel with no prior value is cleared and recorded in report.
func reconcileHTTPSecrets(incoming, prior *dsl.HTTPConfig, report *runtimeReconcileReport) {
	if incoming == nil {
		return
	}
	priorAuthUsername, priorProxyUsername := "", ""
	if prior != nil {
		priorAuthUsername = prior.Auth.Username
		priorProxyUsername = prior.Proxy.Username
	}
	restoreSecret(&incoming.Auth.Username, priorAuthUsername, "http.auth.username", report)
	restoreSecret(&incoming.Proxy.Username, priorProxyUsername, "http.proxy.username", report)
	restoreCatalogSecretFields("http", incoming, prior, report)
	priorProxyURL, priorPACURL := "", ""
	if prior != nil {
		priorProxyURL, priorPACURL = prior.Proxy.URL, prior.Proxy.PACURL
	}
	restoreURL(&incoming.Proxy.URL, priorProxyURL, "http.proxy.url", report)
	restoreURL(&incoming.Proxy.PACURL, priorPACURL, "http.proxy.pac_url", report)
	for name, value := range incoming.DefaultHeaders {
		priorValue, hasPrior := caseInsensitiveMapValue(priorDefaultHeaders(prior), name)
		if strings.EqualFold(strings.TrimSpace(name), "Cookie") && !isRedactionSentinel(value) && value != "" {
			reconciled, keep, resolved := reconcileMaskedCookieHeaderChecked(value, []string{priorValue})
			if keep {
				incoming.DefaultHeaders[name] = reconciled
			} else {
				delete(incoming.DefaultHeaders, name)
			}
			if !resolved {
				report.unmatched("http.default_headers." + name)
			}
			continue
		}
		switch {
		case isRedactionSentinel(value):
			// A sentinel is a preservation request, never a literal header
			// value. Restore only a unique secret-bearing value at the same
			// case-insensitive header path; otherwise discard it fail-closed.
			if hasPrior && runtimeHTTPHeaderSecretBearing(name, priorValue) {
				incoming.DefaultHeaders[name] = priorValue
			} else {
				delete(incoming.DefaultHeaders, name)
				report.unmatched("http.default_headers." + name)
			}
		case value == "":
			if runtimeHTTPHeaderSecretBearing(name, value) ||
				(hasPrior && runtimeHTTPHeaderSecretBearing(name, priorValue)) {
				delete(incoming.DefaultHeaders, name)
			}
		default:
			// Plaintext credential-shaped values remain in the candidate long
			// enough for protectRuntimeOverrideSecrets to project them. The
			// command center then rejects their execution-only overlay because
			// it cannot durably provision new secret material.
		}
	}
	if len(incoming.DefaultHeaders) == 0 {
		incoming.DefaultHeaders = nil
	}
	priorOccurrences := orderedHeaderOccurrenceCounts(prior)
	incomingOccurrences := orderedHeaderOccurrenceCounts(incoming)
	priorCookieValues := priorOrderedCookieHeaderValues(prior)
	occurrences := make(map[string]int)
	filtered := incoming.DefaultHeaderList[:0]
	for _, header := range incoming.DefaultHeaderList {
		canonical := strings.ToLower(strings.TrimSpace(header.Name))
		ordinal := occurrences[canonical]
		occurrences[canonical]++
		priorValue, hasPrior := priorDefaultHeaderListValue(prior, header.Name, ordinal)
		priorSecretBearing := hasPrior && runtimeHTTPHeaderSecretBearing(header.Name, priorValue)
		if isRedactionSentinel(header.Value) {
			// Header names plus ordinals are only stable while the number of
			// same-name rows is unchanged. This prevents a remaining sentinel
			// from adopting a deleted sibling's credential.
			countStable := priorOccurrences[canonical] == 1 ||
				priorOccurrences[canonical] == incomingOccurrences[canonical]
			if priorSecretBearing && countStable {
				header.Value = priorValue
				filtered = append(filtered, header)
			} else {
				report.unmatched("http.default_header_list." + strings.TrimSpace(header.Name))
			}
			continue
		}
		secretBearing := runtimeHTTPHeaderSecretBearing(header.Name, header.Value)
		if !secretBearing {
			if header.Value == "" && priorSecretBearing {
				continue
			}
			filtered = append(filtered, header)
			continue
		}
		if canonical == "cookie" && header.Value != "" {
			reconciled, keep, resolved := reconcileMaskedCookieHeaderChecked(header.Value, priorCookieValues)
			if keep {
				header.Value = reconciled
				filtered = append(filtered, header)
			}
			if !resolved {
				report.unmatched("http.default_header_list." + strings.TrimSpace(header.Name))
			}
			continue
		}
		switch header.Value {
		case "":
			// Empty sensitive values explicitly remove the occurrence.
		default:
			filtered = append(filtered, header)
		}
	}
	if len(filtered) == 0 {
		incoming.DefaultHeaderList = nil
	} else {
		incoming.DefaultHeaderList = filtered
	}
}

// reconcileSOAPSecrets restores SOAP WS-Security UsernameToken secret fields the
// client echoed back as the redaction sentinel from the prior stored section;
// "" clears, any other value persists.
func reconcileSOAPSecrets(incoming, prior *dsl.SOAPConfig, report *runtimeReconcileReport) {
	if incoming == nil || incoming.WSSecurity == nil || incoming.WSSecurity.UsernameToken == nil {
		return
	}
	priorUsername := ""
	if prior != nil && prior.WSSecurity != nil && prior.WSSecurity.UsernameToken != nil {
		priorUsername = prior.WSSecurity.UsernameToken.Username
	}
	restoreSecret(&incoming.WSSecurity.UsernameToken.Username, priorUsername, "soap.ws_security.username_token.username", report)
	restoreCatalogSecretFields("soap", incoming, prior, report)
}

// restoreCatalogSecretFields restores the catalog Secret fields of one typed
// section (runtimeCatalogSecretFields) from the prior section. incoming and
// prior are pointers to the section struct; prior may be nil.
func restoreCatalogSecretFields(section string, incoming, prior any, report *runtimeReconcileReport) {
	for _, field := range runtimeCatalogSecretFieldsOf(section) {
		leaf := field.in(incoming)
		if leaf == nil {
			continue
		}
		priorValue := ""
		if priorLeaf := field.in(prior); priorLeaf != nil {
			priorValue = *priorLeaf
		}
		restoreSecret(leaf, priorValue, field.path, report)
	}
}

// restoreSecret replaces a sentinel leaf with its prior value, recording the
// path when there is none (the leaf is then cleared).
func restoreSecret(value *string, prior, path string, report *runtimeReconcileReport) {
	if !isRedactionSentinel(*value) {
		return
	}
	*value = prior
	if prior == "" {
		report.unmatched(path)
	}
}

// restoreURL reconciles a URL leaf, recording the path when a sentinel in it
// could not be restored.
func restoreURL(value *string, prior, path string, report *runtimeReconcileReport) {
	var resolved bool
	if *value, resolved = reconcileMaskedURLChecked(*value, prior); !resolved {
		report.unmatched(path)
	}
}

// reconcileMaskedCookieHeaderChecked restores masked cookie pairs by name. It
// returns the header, whether to keep it, and whether every masked pair was
// restored.
func reconcileMaskedCookieHeaderChecked(incoming string, priorValues []string) (string, bool, bool) {
	pairs, ok := parseCookieHeaderValue(incoming)
	if !ok {
		return incoming, incoming != "", true
	}
	hasSentinel := false
	for _, pair := range pairs {
		if isRedactionSentinel(pair.value) {
			hasSentinel = true
			break
		}
	}
	if !hasSentinel {
		return incoming, true, true
	}
	priorByName := make(map[string][]string)
	for _, value := range priorValues {
		priorPairs, parsed := parseCookieHeaderValue(value)
		if !parsed {
			continue
		}
		for _, pair := range priorPairs {
			key := strings.TrimSpace(pair.name)
			priorByName[key] = append(priorByName[key], pair.value)
		}
	}
	filtered := pairs[:0]
	resolved := true
	for _, pair := range pairs {
		if !isRedactionSentinel(pair.value) {
			filtered = append(filtered, pair)
			continue
		}
		// Cookie names provide a stable reconciliation key. Duplicate stored
		// names are ambiguous without row IDs, so their sentinels are removed.
		values := priorByName[strings.TrimSpace(pair.name)]
		if len(values) == 1 {
			pair.value = values[0]
			filtered = append(filtered, pair)
		} else {
			resolved = false
		}
	}
	if len(filtered) == 0 {
		return "", false, resolved
	}
	return formatCookieHeaderValue(filtered), true, resolved
}

func priorDefaultHeaders(prior *dsl.HTTPConfig) map[string]string {
	if prior == nil {
		return nil
	}
	return prior.DefaultHeaders
}

func priorDefaultHeaderListValue(prior *dsl.HTTPConfig, name string, ordinal int) (string, bool) {
	if prior == nil {
		return "", false
	}
	match := 0
	for _, header := range prior.DefaultHeaderList {
		if !strings.EqualFold(strings.TrimSpace(header.Name), strings.TrimSpace(name)) {
			continue
		}
		if match == ordinal {
			return header.Value, true
		}
		match++
	}
	return "", false
}

func orderedHeaderOccurrenceCounts(prior *dsl.HTTPConfig) map[string]int {
	counts := make(map[string]int)
	if prior == nil {
		return counts
	}
	for _, header := range prior.DefaultHeaderList {
		counts[strings.ToLower(strings.TrimSpace(header.Name))]++
	}
	return counts
}

func priorOrderedCookieHeaderValues(prior *dsl.HTTPConfig) []string {
	if prior == nil {
		return nil
	}
	values := make([]string, 0)
	for _, header := range prior.DefaultHeaderList {
		if strings.EqualFold(strings.TrimSpace(header.Name), "Cookie") {
			values = append(values, header.Value)
		}
	}
	return values
}

func caseInsensitiveMapValue(values map[string]string, key string) (string, bool) {
	var matched string
	found := false
	for candidate, value := range values {
		if strings.EqualFold(candidate, key) {
			if found {
				return "", false
			}
			matched = value
			found = true
		}
	}
	return matched, found
}

func reconcileBrowserSecrets(incoming, prior *dsl.BrowserConfig, report *runtimeReconcileReport) {
	if incoming == nil {
		return
	}
	var priorHTTPCredentials dsl.BrowserHTTPCredentials
	var priorProxy dsl.BrowserProxyConfig
	if prior != nil {
		priorHTTPCredentials, priorProxy = prior.HTTPCredentials, prior.Proxy
	}
	restoreSecret(&incoming.HTTPCredentials.Username, priorHTTPCredentials.Username, "browser_config.http_credentials.username", report)
	restoreSecret(&incoming.Proxy.Username, priorProxy.Username, "browser_config.proxy.username", report)
	restoreCatalogSecretFields("browser_config", incoming, prior, report)
	restoreURL(&incoming.Proxy.Server, priorProxy.Server, "browser_config.proxy.server", report)
	for index := range incoming.ClientCertificates {
		if !isRedactionSentinel(incoming.ClientCertificates[index].Passphrase) {
			continue
		}
		priorPassphrase := ""
		if priorCertificate := matchingPriorBrowserCertificate(prior, incoming.ClientCertificates[index]); priorCertificate != nil {
			priorPassphrase = priorCertificate.Passphrase
		}
		restoreSecret(&incoming.ClientCertificates[index].Passphrase, priorPassphrase, fmt.Sprintf("browser_config.client_certificates.%d.passphrase", index), report)
	}
	reconcileBrowserSessionSecrets(incoming.Session, priorBrowserSession(prior), report)
}

func priorBrowserSession(prior *dsl.BrowserConfig) *dsl.BrowserSessionConfig {
	if prior == nil {
		return nil
	}
	return prior.Session
}

// reconcileBrowserSessionSecrets restores masked session credentials from
// the prior row: identities by their (unique) username, so a reordered or
// shortened list never moves a credential to another identity, and the JWT
// private key from the prior JWT block. A sentinel with no prior leaf clears
// and is recorded in report.
func reconcileBrowserSessionSecrets(incoming, prior *dsl.BrowserSessionConfig, report *runtimeReconcileReport) {
	if incoming == nil {
		return
	}
	for index := range incoming.Identities {
		identity := &incoming.Identities[index]
		priorPassword, priorStorageState := "", ""
		if priorIdentity := matchingPriorBrowserIdentity(prior, identity.Username); priorIdentity != nil {
			priorPassword, priorStorageState = priorIdentity.Password, priorIdentity.StorageState
		}
		restoreSecret(&identity.Password, priorPassword, fmt.Sprintf("browser_config.session.identities.%d.password", index), report)
		restoreSecret(&identity.StorageState, priorStorageState, fmt.Sprintf("browser_config.session.identities.%d.storage_state", index), report)
	}
	// The JWT private key is a catalog Secret field, restored with the
	// browser section's others (restoreCatalogSecretFields).
}

func matchingPriorBrowserIdentity(prior *dsl.BrowserSessionConfig, username string) *dsl.BrowserIdentity {
	if prior == nil || strings.TrimSpace(username) == "" {
		return nil
	}
	var match *dsl.BrowserIdentity
	for index := range prior.Identities {
		if prior.Identities[index].Username != username {
			continue
		}
		if match != nil {
			return nil
		}
		match = &prior.Identities[index]
	}
	return match
}

func matchingPriorBrowserCertificate(prior *dsl.BrowserConfig, incoming dsl.BrowserClientCertificate) *dsl.BrowserClientCertificate {
	if prior == nil {
		return nil
	}
	var match *dsl.BrowserClientCertificate
	for index := range prior.ClientCertificates {
		candidate := &prior.ClientCertificates[index]
		if candidate.Origin != incoming.Origin || candidate.CertPath != incoming.CertPath || candidate.KeyPath != incoming.KeyPath || candidate.PfxPath != incoming.PfxPath {
			continue
		}
		if match != nil {
			return nil
		}
		match = candidate
	}
	return match
}

// existingRootRuntime returns the prior stored scenario-root runtime override.
func existingRootRuntime(existing *StoredScenario) *RuntimeSettingsOverride {
	if existing == nil {
		return nil
	}
	return existing.RuntimeSettings
}

// existingGroupRuntime finds the prior stored per-group runtime override for
// groups[index], matched by a stable identity (ScriptID+Name, then ScriptID
// alone when unambiguous on both sides and neither group's name is still in
// use on the other side) rather than array index, so
// reorder/insert/delete on update never misroutes a preserved secret.
func existingGroupRuntime(existing *StoredScenario, groups []CreateGroupEntry, index int) *RuntimeSettingsOverride {
	if ref := existingGroupRef(existing, groups, index); ref != nil {
		return ref.RuntimeSettings
	}
	return nil
}

// existingGroupRef is the prior stored group existingGroupRuntime matches
// groups[index] to, or nil.
func existingGroupRef(existing *StoredScenario, groups []CreateGroupEntry, index int) *ScenarioScriptRef {
	if existing == nil || index < 0 || index >= len(groups) {
		return nil
	}
	group := groups[index]
	groupName := strings.TrimSpace(group.Name)
	for refIndex := range existing.Scripts {
		ref := &existing.Scripts[refIndex]
		if ref.ScriptID == group.ScriptID && strings.TrimSpace(ref.Name) == groupName {
			return ref
		}
	}
	// Fall back to ScriptID-only when the script slot is unambiguous (name
	// changed or absent): exactly one stored group and exactly one requested
	// group use the script. A group switched onto another group's script is
	// then a second requested group on it and never adopts that group's
	// credentials. With no match a masked value finds no prior; a request
	// write refuses it (runtimeReconcileReport) rather than storing an empty
	// credential or another group's.
	// A name still present on the other side is another group's identity:
	// group A moved onto a deleted group B's script keeps the name A, so it
	// is not B renamed and never adopts B's credentials.
	requested := 0
	for _, candidate := range groups {
		if candidate.ScriptID == group.ScriptID {
			requested++
		}
	}
	if requested != 1 || storedScenarioHasGroupName(existing, groupName) {
		return nil
	}
	var match *ScenarioScriptRef
	count := 0
	matchName := ""
	for refIndex := range existing.Scripts {
		ref := &existing.Scripts[refIndex]
		if ref.ScriptID == group.ScriptID {
			match = ref
			matchName = strings.TrimSpace(ref.Name)
			count++
		}
	}
	if count != 1 {
		return nil
	}
	for _, candidate := range groups {
		if strings.TrimSpace(candidate.Name) == matchName {
			return nil
		}
	}
	return match
}

func storedScenarioHasGroupName(existing *StoredScenario, name string) bool {
	for _, ref := range existing.Scripts {
		if strings.TrimSpace(ref.Name) == name {
			return true
		}
	}
	return false
}

// reconcileScenarioRequestRuntimeSecrets restores the masked credentials of a
// scenario write's root and group rows from existing (nil for a create) and
// refuses a sentinel that has no saved value to keep, naming its row.
func reconcileScenarioRequestRuntimeSecrets(req *CreateScenarioRequest, existing *StoredScenario) error {
	report := &runtimeReconcileReport{}
	req.RuntimeSettings = reconcileGroupRuntimeSecretsReporting(req.RuntimeSettings, existingRootRuntime(existing), report)
	if err := report.err("scenario"); err != nil {
		return err
	}
	for i := range req.Groups {
		report := &runtimeReconcileReport{}
		req.Groups[i].RuntimeSettings = reconcileGroupRuntimeSecretsReporting(req.Groups[i].RuntimeSettings, existingGroupRuntime(existing, req.Groups, i), report)
		if err := report.err(runtimeReconcileGroupOwner(req.Groups[i].Name, i)); err != nil {
			return err
		}
	}
	return nil
}

// rejectAuthoredReservedScenarioRuntimeReferences applies the reserved-name
// rule to a client-written scenario's root and group rows, against the rows
// reconcileScenarioRequestRuntimeSecrets restores them from.
func rejectAuthoredReservedScenarioRuntimeReferences(req *CreateScenarioRequest, existing *StoredScenario) error {
	if err := rejectAuthoredReservedRuntimeSecretReferences("scenario", req.RuntimeSettings, existingRootRuntime(existing)); err != nil {
		return err
	}
	for i := range req.Groups {
		if err := rejectAuthoredReservedRuntimeSecretReferences(runtimeReconcileGroupOwner(req.Groups[i].Name, i), req.Groups[i].RuntimeSettings, existingGroupRuntime(existing, req.Groups, i)); err != nil {
			return err
		}
	}
	return nil
}

// runtimeReconcileGroupOwner names a group row in a reconcile refusal.
func runtimeReconcileGroupOwner(name string, index int) string {
	if strings.TrimSpace(name) == "" {
		return fmt.Sprintf("group[%d]", index)
	}
	return fmt.Sprintf("group %q", strings.TrimSpace(name))
}

// dropUnresolvedRuntimeSentinels removes from req every masked credential
// that has no saved value in existing, instead of refusing the write: a
// partial row stops listing the path so the script's own value applies. It
// returns one line per row naming the paths to re-enter. Library import uses
// it, where a bundle carries the source's masked credentials.
func dropUnresolvedRuntimeSentinels(req *CreateScenarioRequest, existing *StoredScenario) []string {
	var notes []string
	drop := func(row *RuntimeSettingsOverride, prior *RuntimeSettingsOverride, owner string) *RuntimeSettingsOverride {
		report := &runtimeReconcileReport{}
		reconciled := reconcileGroupRuntimeSecretsReporting(row, prior, report)
		if len(report.unresolved) == 0 {
			return row
		}
		// A v1 row would let its section replace the script's credentials
		// with the cleared leaf, so it becomes a partial row listing what
		// the v1 row overrides (each whole section, which
		// overrideFieldsWithoutPaths expands to every path below it but
		// the unresolved ones, so the row still resets what its sections
		// reset); either way the unresolved paths stop being listed and
		// the script's own values apply there.
		fields := reconciled.OverrideFields
		convertedV1 := len(fields) == 0
		if convertedV1 {
			fields = effectiveLegacyOverrideFields(reconciled)
		} else if normalized, err := normalizeRuntimeOverrideFields(fields); err == nil {
			fields = normalized
		}
		kept, lists, maps := overrideFieldsWithoutPaths(reconciled, fields, report.unresolved)
		if reconciled.JavaVuser != nil && !slices.Contains(kept, "java_vuser.additional_vm_parameters") && !slices.Contains(kept, "java_vuser") {
			if len(reconciled.JavaVuser.AdditionalVMParameters) > 1 {
				lists = append(lists, "java_vuser.additional_vm_parameters")
			}
			reconciled.JavaVuser.AdditionalVMParameters = nil
		}
		if len(kept) == 0 {
			// Nothing else was listed: an empty list would turn the
			// row into a whole-section (v1) override.
			reconciled = nil
		} else {
			reconciled.OverrideFields = kept
		}
		note := fmt.Sprintf("%s: masked credential %s was not imported; re-enter it", owner, strings.Join(report.unresolved, ", "))
		if convertedV1 && reconciled != nil {
			note += ". The row's other settings were imported, and the rest of each section it replaced is still reset; the script's own value applies only where the credential was"
		}
		if len(maps) > 0 && reconciled != nil {
			// The map still replaces the script's whole map, so the
			// script's own value for the dropped key does not apply.
			note += fmt.Sprintf(". %s still replaces the script's whole map, so the script's own value for that key does not apply either; the key is not sent until it is re-entered", strings.Join(maps, ", "))
		}
		if len(lists) > 0 {
			// A list element cannot be left out on its own, so the list's
			// other entries were not imported either.
			note += fmt.Sprintf(". The whole list %s was left out with it; re-enter its other entries too", strings.Join(lists, ", "))
		}
		notes = append(notes, note)
		return reconciled
	}
	req.RuntimeSettings = drop(req.RuntimeSettings, existingRootRuntime(existing), "scenario runtime defaults")
	for i := range req.Groups {
		req.Groups[i].RuntimeSettings = drop(req.Groups[i].RuntimeSettings, existingGroupRuntime(existing, req.Groups, i), runtimeReconcileGroupOwner(req.Groups[i].Name, i))
	}
	return notes
}

// overrideFieldsWithoutPaths returns fields with every reconcile report path
// in drop removed. A listed field that holds a dropped path deeper down (a
// whole section, a struct) is replaced by every field below it, zero ones
// included, so the row still resets what the section reset. A map whose
// dropped paths are only keys the row no longer holds (a masked header the
// reconcile removed) stays listed whole, so it still replaces the script's
// map as the section did, without the dropped key; those maps are returned
// third. Any other map holding a dropped path is replaced by the keys the row
// sets. A list holding a dropped path is dropped as a whole, since a list
// element cannot be listed on its own; those lists are returned second.
func overrideFieldsWithoutPaths(row *RuntimeSettingsOverride, fields, drop []string) ([]string, []string, []string) {
	canonical := make([]string, 0, len(drop))
	for _, path := range drop {
		path = strings.TrimSpace(path)
		if strings.HasPrefix(strings.ToLower(path), "browser_config.") {
			path = "browser." + path[len("browser_config."):]
		}
		canonical = append(canonical, path)
	}
	cfg := overrideToScriptConfig(row)
	var out, lists, maps []string
	var walk func(field string, value reflect.Value)
	walk = func(field string, value reflect.Value) {
		exact, below := false, false
		for _, path := range canonical {
			switch {
			case strings.EqualFold(path, field):
				exact = true
			case len(path) > len(field) && strings.EqualFold(path[:len(field)], field) && (path[len(field)] == '.' || path[len(field)] == '['):
				below = true
			}
		}
		if exact {
			return
		}
		if !below {
			out = append(out, field)
			return
		}
		for value.IsValid() && (value.Kind() == reflect.Pointer || value.Kind() == reflect.Interface) {
			if value.IsNil() {
				return
			}
			value = value.Elem()
		}
		switch value.Kind() {
		case reflect.Struct:
			for i := 0; i < value.NumField(); i++ {
				sf := value.Type().Field(i)
				tag := jsonTagName(sf)
				if sf.PkgPath != "" || tag == "" {
					continue
				}
				child := field + "." + tag
				if _, err := normalizeRuntimeOverrideFields([]string{child}); err != nil {
					// Not an override field on its own (an alias or
					// a script-only leaf): leave it out.
					continue
				}
				walk(child, value.Field(i))
			}
		case reflect.Map:
			if value.Type().Key().Kind() != reflect.String {
				return
			}
			keys := value.MapKeys()
			slices.SortFunc(keys, func(a, b reflect.Value) int { return strings.Compare(a.String(), b.String()) })
			holdsDropped := func(key string) bool {
				child := field + "." + key
				return slices.ContainsFunc(canonical, func(path string) bool {
					return strings.EqualFold(path, anyMapLeafPath(field, key)) ||
						strings.HasPrefix(strings.ToLower(path), strings.ToLower(child)+".") ||
						strings.HasPrefix(strings.ToLower(path), strings.ToLower(anyMapLeafPath(field, key))+"[")
				})
			}
			if !slices.ContainsFunc(keys, func(key reflect.Value) bool { return holdsDropped(key.String()) }) {
				// Every dropped path is a key the row no longer holds:
				// the map stays listed whole and still replaces the
				// script's map, now without that key.
				out = append(out, field)
				maps = append(maps, field)
				return
			}
			for _, key := range keys {
				if holdsDropped(key.String()) {
					// A map element cannot be listed below its key.
					continue
				}
				walk(field+"."+key.String(), value.MapIndex(key))
			}
		case reflect.Slice, reflect.Array:
			// A list holds the dropped path: drop it whole.
			lists = append(lists, field)
		}
	}
	for _, field := range fields {
		switch {
		case field == "env":
			keys := make([]string, 0, len(row.Env))
			for key := range row.Env {
				keys = append(keys, key)
			}
			slices.Sort(keys)
			below := slices.ContainsFunc(canonical, func(path string) bool { return strings.HasPrefix(path, "env.") })
			if !below {
				out = append(out, field)
				continue
			}
			for _, key := range keys {
				if !slices.Contains(canonical, "env."+key) {
					out = append(out, "env."+key)
				}
			}
		case field == "java_vuser" || strings.HasPrefix(field, "java_vuser."):
			if row.JavaVuser == nil {
				out = append(out, field)
				continue
			}
			value := reflect.ValueOf(*row.JavaVuser)
			if field == "java_vuser" {
				walk(field, value)
				continue
			}
			sf, ok := findStructFieldByJSONTag(value.Type(), strings.TrimPrefix(field, "java_vuser."))
			if !ok {
				out = append(out, field)
				continue
			}
			walk(field, value.FieldByIndex(sf.Index))
		default:
			walk(field, configFieldValue(reflect.ValueOf(cfg), field))
		}
	}
	return out, lists, maps
}

// configFieldValue follows a canonical override path through a ScriptConfig
// value, returning the invalid Value when the path leaves the struct tree.
func configFieldValue(value reflect.Value, path string) reflect.Value {
	segments := strings.Split(path, ".")
	for i, seg := range segments {
		for value.IsValid() && value.Kind() == reflect.Pointer {
			if value.IsNil() {
				return reflect.Value{}
			}
			value = value.Elem()
		}
		switch value.Kind() {
		case reflect.Struct:
			sf, ok := findStructFieldByJSONTag(value.Type(), strings.ToLower(seg))
			if !ok {
				return reflect.Value{}
			}
			value = value.FieldByIndex(sf.Index)
		case reflect.Map:
			if value.Type().Key().Kind() != reflect.String {
				return reflect.Value{}
			}
			return value.MapIndex(reflect.ValueOf(strings.Join(segments[i:], ".")).Convert(value.Type().Key()))
		default:
			return reflect.Value{}
		}
	}
	return value
}
