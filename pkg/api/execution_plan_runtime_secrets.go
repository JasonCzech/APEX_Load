package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"unicode"

	"github.com/jasonczech/apexload/pkg/deviceprovider"
	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/javarunner"
	"github.com/jasonczech/apexload/pkg/scrub"
	"github.com/jasonczech/apexload/pkg/storage"
)

// Execution plan entries store runtime_overrides as written: a plan write has
// no protect/reconcile pass (a plan read masks only typed credentials of rows
// stored before this rule; maskExecutionPlanForResponse). So every
// secret-bearing field the run-side protect pass covers must be empty or hold
// only references to project credentials, never a typed value and never a
// controller-reserved APEX_RUNTIME_OVERRIDE_* name.
//
// The write rule and the run-side protect pass share one classifier per
// carrier: runtimeHeaderCarriesTypedCredential, runtimeEnvCarriesTypedCredential,
// runtimeRootURLCarriesTypedCredential and, for the native protocol sections,
// runtimeURLSecretBearing. A value they accept (one exact reference, an
// Authorization scheme followed by one, a Cookie of references, a URL whose
// every credential part is one) is stored and run verbatim; the engine
// resolves the embedded references and registers each resolved value for
// redaction. The dashboard's planEntryTypedCredentialPaths
// (executionPlanRuntimeSecrets.ts) mirrors this rule, pinned by the shared
// vectors in testdata/runtime_credential_vectors.json.

var executionPlanSchemedValuePattern = regexp.MustCompile(`(?i)^(bearer|basic|apikey|token|digest|negotiate|ntlm)\s+(.+)$`)
var executionPlanAuthorityPattern = regexp.MustCompile(`(?i)^(?:[a-z][a-z0-9+.-]*://)?([^/?#\s]*)@[^/?#\s]`)
var executionPlanReferenceParamPattern = regexp.MustCompile(`[?&#;][^=&#;?]*=\{\{\s*secret\.[^}]*\}\}`)

func isExecutionPlanSecretReference(value string) bool {
	trimmed := strings.TrimSpace(value)
	return runtimeOverrideExactSecretPattern.MatchString(trimmed) && !isReservedRuntimeOverrideSecretReference(trimmed)
}

// isExecutionPlanSchemedSecretReference accepts an exact reference, or an
// Authorization scheme followed by one ("Bearer {{secret.API_TOKEN}}").
func isExecutionPlanSchemedSecretReference(value string) bool {
	if isExecutionPlanSecretReference(value) {
		return true
	}
	match := executionPlanSchemedValuePattern.FindStringSubmatch(strings.TrimSpace(value))
	return len(match) == 3 && isExecutionPlanSecretReference(match[2])
}

func executionPlanCookieOfReferences(value string) bool {
	pairs, ok := parseCookieHeaderValue(value)
	if !ok {
		return false
	}
	for _, pair := range pairs {
		if !isExecutionPlanSecretReference(pair.value) {
			return false
		}
	}
	return true
}

// executionPlanURLCarriesTypedCredential reports a URL whose userinfo or
// credential-shaped query/fragment values are typed rather than references.
func executionPlanURLCarriesTypedCredential(raw string) bool {
	value := strings.TrimSpace(raw)
	if value == "" {
		return false
	}
	rest := value
	if match := executionPlanAuthorityPattern.FindStringSubmatchIndex(value); match != nil {
		userinfo := value[match[2]:match[3]]
		for _, part := range strings.Split(userinfo, ":") {
			decoded := part
			if unescaped, err := url.PathUnescape(part); err == nil {
				decoded = unescaped
			}
			if part != "" && !isExecutionPlanSecretReference(decoded) {
				return true
			}
		}
		// The userinfo holds only references: check the rest without it.
		rest = value[:match[2]] + value[match[3]+1:]
	}
	// Whatever the run-side mask would still redact, once each query or
	// fragment value that is a reference is set aside, is a typed credential.
	neutral := urlWithoutReferenceParams(rest)
	return maskURLSecrets(neutral) != neutral
}

// urlWithoutReferenceParams sets aside each query or fragment pair whose
// value is one exact non-reserved project reference. A pair is set aside only
// when its whole value, up to the next separator or the end, is the
// reference: "token={{secret.T}}hunter2" keeps its typed suffix and stays.
func urlWithoutReferenceParams(rest string) string {
	var neutral strings.Builder
	last := 0
	for _, match := range executionPlanReferenceParamPattern.FindAllStringIndex(rest, -1) {
		start, end := match[0], match[1]
		if end < len(rest) && !strings.ContainsRune("&;#", rune(rest[end])) {
			continue
		}
		pair := rest[start:end]
		separator := strings.IndexByte(pair, '=')
		if separator < 0 || !isExecutionPlanSecretReference(pair[separator+1:]) {
			continue
		}
		neutral.WriteString(rest[last:start])
		neutral.WriteString(pair[:1])
		last = end
	}
	neutral.WriteString(rest[last:])
	return neutral.String()
}

// runtimeHeaderCarriesTypedCredential reports an HTTP header (or gRPC
// metadata) value that holds credential material other than project
// references. It is the one header rule of the plan write check and the
// run-side protect pass. A Cookie holds none when it is one exact reference
// or every pair's value is one; any other credential-named or
// credential-shaped header when it is one exact reference or an
// Authorization scheme followed by one ("Bearer {{secret.API_TOKEN}}").
func runtimeHeaderCarriesTypedCredential(name, value string) bool {
	return runtimeHeaderCarriesTypedCredentialUnder(runtimeCredentialRuleCurrent, name, value)
}

// runtimeHeaderCarriesTypedCredentialUnder is
// runtimeHeaderCarriesTypedCredential with the name classified by rule.
func runtimeHeaderCarriesTypedCredentialUnder(rule runtimeCredentialRule, name, value string) bool {
	if strings.TrimSpace(value) == "" {
		return false
	}
	if strings.EqualFold(strings.TrimSpace(name), "Cookie") {
		return !isExecutionPlanSecretReference(value) && !executionPlanCookieOfReferences(value)
	}
	if runtimeHTTPHeaderSecretBearingUnder(rule, name, value) {
		return !isExecutionPlanSchemedSecretReference(value)
	}
	return false
}

// runtimeEnvCarriesTypedCredential reports an env value that holds credential
// material other than project references, by its key (under sensitiveKey,
// the rule the row is classified by) or its shape. One exact reference, or an
// Authorization scheme followed by one, holds none.
func runtimeEnvCarriesTypedCredential(key, value string, rule runtimeCredentialRule) bool {
	if strings.TrimSpace(value) == "" || isExecutionPlanSchemedSecretReference(value) {
		return false
	}
	return rule.envKey(key) || rule.envValue(value)
}

// runtimeRootURLCarriesTypedCredential reports a base_url, http.proxy.url or
// browser proxy server whose userinfo or credential query/fragment values
// (the parts maskURLSecrets redacts) hold material other than project
// references. A URL whose every such part is one exact non-reserved
// reference holds none.
func runtimeRootURLCarriesTypedCredential(value string) bool {
	return runtimeRootURLCarriesTypedCredentialUnder(runtimeCredentialRuleCurrent, value)
}

// runtimeRootURLCarriesTypedCredentialUnder is
// runtimeRootURLCarriesTypedCredential with query names classified by rule.
func runtimeRootURLCarriesTypedCredentialUnder(rule runtimeCredentialRule, value string) bool {
	return rule.maskURL(value) != value && executionPlanURLCarriesTypedCredential(value)
}

func executionPlanVMParameterNeedsReference(parameter string) bool {
	if value, ok := javaSystemPropertyAssignment(parameter); ok {
		if strings.TrimSpace(value) == "" || isExecutionPlanSchemedSecretReference(value) {
			return false
		}
		return javarunner.ContainsSensitiveVMParameterValue(parameter) || executionPlanVMValueCarriesTypedCredential(value)
	}
	return javarunner.ContainsSensitiveVMParameterValue(parameter)
}

// executionPlanVMValueCarriesTypedCredential is executionPlanURLCarriesTypedCredential
// for a -D value. Without a scheme, name@host is an address (a mail
// recipient, a Kerberos principal), not userinfo: it holds a credential only
// as user:password@host, the run-side rule (hasSchemeLessURLUserinfo). With a
// scheme any userinfo counts (https://token@host).
func executionPlanVMValueCarriesTypedCredential(raw string) bool {
	value := strings.TrimSpace(raw)
	if !strings.Contains(value, "://") {
		if match := executionPlanAuthorityPattern.FindStringSubmatchIndex(value); match != nil && !strings.Contains(value[match[2]:match[3]], ":") {
			value = value[:match[2]] + value[match[3]+1:]
		}
	}
	return executionPlanURLCarriesTypedCredential(value)
}

// executionPlanVMParameterCarriesCredential reports a JVM argument that holds
// a credential, typed or as a reference. JVM arguments bypass reference
// resolution (a template is refused when the run starts), so neither can run
// from a plan entry.
func executionPlanVMParameterCarriesCredential(parameter string) bool {
	return executionPlanVMParameterNeedsReference(parameter) || runtimeOverrideAnySecretPattern.MatchString(parameter)
}

// validateExecutionPlanJavaVMParameters applies the run's JVM argument rules
// to a plan entry row at save, so a row the run would refuse is never
// stored. A credential (typed or a {{secret.NAME}} reference) gets its own
// message: a reference cannot help there.
func validateExecutionPlanJavaVMParameters(overrides *RuntimeSettingsOverride) error {
	if overrides == nil || overrides.JavaVuser == nil || len(overrides.JavaVuser.AdditionalVMParameters) == 0 {
		return nil
	}
	parameters := overrides.JavaVuser.AdditionalVMParameters
	var credentials []string
	for index, parameter := range parameters {
		if executionPlanVMParameterCarriesCredential(parameter) {
			credentials = append(credentials, "java_vuser.additional_vm_parameters."+strconv.Itoa(index))
		}
	}
	if len(credentials) > 0 {
		return fmt.Errorf("runtime_overrides %s cannot hold a credential: JVM arguments are passed to the Java process as written, so neither a typed value nor a {{secret.NAME}} reference can run there; remove the argument or set the credential through the script", strings.Join(credentials, ", "))
	}
	// The first issue is reported; correcting it re-runs the check.
	issues := javarunner.ValidateVMParametersForExecution(parameters)
	if len(issues) == 0 {
		return nil
	}
	issue := issues[0]
	if issue.Index < 0 {
		return fmt.Errorf("runtime_overrides java_vuser.additional_vm_parameters is invalid (%s); correct or remove the argument list", issue.Category)
	}
	return fmt.Errorf("runtime_overrides java_vuser.additional_vm_parameters.%d is invalid (%s); correct or remove the argument", issue.Index, issue.Category)
}

// httpAuthUsernameIsSoleCredential reports an active http.auth block whose
// username is its only credential (no password, no token): an API that takes
// its key as the Basic username. There the username is the secret.
func httpAuthUsernameIsSoleCredential(auth dsl.AuthConfig) bool {
	authType := strings.ToLower(strings.TrimSpace(auth.Type))
	return strings.TrimSpace(auth.Username) != "" && authType != "" && authType != "none" &&
		strings.TrimSpace(auth.Password) == "" && strings.TrimSpace(auth.Token) == ""
}

// executionPlanRowInheritsHTTPAuthCredential reports a partial row that
// leaves http.auth's password or token to the scenario it layers over: the
// row's username is then not known to be the block's only credential, and the
// run judges the merged block.
func executionPlanRowInheritsHTTPAuthCredential(fields []string) bool {
	if len(fields) == 0 {
		return false
	}
	normalized, err := normalizeRuntimeOverrideFields(fields)
	if err != nil {
		return false
	}
	return !overrideFieldsCoverPath(normalized, "http.auth.password") || !overrideFieldsCoverPath(normalized, "http.auth.token")
}

// javaSystemPropertyAssignment returns the value of a -Dname=value parameter.
func javaSystemPropertyAssignment(parameter string) (string, bool) {
	trimmed := strings.TrimSpace(parameter)
	if len(trimmed) < 2 || !strings.EqualFold(trimmed[:2], "-D") {
		return "", false
	}
	equals := strings.IndexByte(trimmed, '=')
	if equals <= 2 {
		return "", false
	}
	return trimmed[equals+1:], true
}

// executionPlanMapKey is a location step that names a map entry (a header or
// env name): unlike a struct field's JSON key, it matches exactly.
type executionPlanMapKey string

// executionPlanTypedCredential is one field of a plan entry row that holds a
// typed credential instead of a project credential reference. location is its
// place in the row's JSON (struct field keys, map keys and array indices).
type executionPlanTypedCredential struct {
	path     string
	location []any
	value    string
	url      bool
}

// executionPlanTypedCredentials lists the fields of a plan entry row that hold
// a typed credential instead of a project credential reference. Empty means
// the row is safe to store. Usernames are identities, not secrets, and may be
// typed (as in the dashboard) and are run as typed; a username must be a
// reference only when it is credential-shaped or the only credential of an
// active http.auth block. A credential-shaped WebSocket subprotocol (a bearer
// token or JWT passed as the subprotocol) must be a reference too.
func executionPlanTypedCredentials(overrides *RuntimeSettingsOverride) []executionPlanTypedCredential {
	if overrides == nil {
		return nil
	}
	var found []executionPlanTypedCredential
	add := func(path string, value string, url bool, location ...any) {
		found = append(found, executionPlanTypedCredential{path: path, location: location, value: value, url: url})
	}
	requireReference := func(path, value string, location ...any) {
		if strings.TrimSpace(value) != "" && !isExecutionPlanSecretReference(value) {
			add(path, value, false, location...)
		}
	}
	requireCleanURL := func(path, value string, location ...any) {
		if runtimeRootURLCarriesTypedCredential(value) {
			add(path, value, true, location...)
		}
	}
	// requireIdentityReference holds a username to the reference rule when
	// it is credential-shaped or sole is set. Only one exact reference
	// satisfies it: the run seals or refuses a credential-shaped identity
	// that is anything else ("Bearer {{secret.X}}" is refused there as
	// mixing literal material with a reference), so the plan refuses it too.
	requireIdentityReference := func(path, value string, sole bool, location ...any) {
		if strings.TrimSpace(value) == "" || isExecutionPlanSecretReference(value) {
			return
		}
		if sole || sensitiveEnvValue(value) {
			add(path, value, false, location...)
		}
	}

	// requireCatalogSecrets holds the catalog Secret fields of one typed
	// section (runtimeCatalogSecretFields) to the reference rule.
	requireCatalogSecrets := func(section string, value any) {
		for _, field := range runtimeCatalogSecretFieldsOf(section) {
			if leaf := field.in(value); leaf != nil {
				requireReference(field.path, *leaf, slices.Clone(field.location)...)
			}
		}
	}

	if soap := overrides.SOAP; soap != nil && soap.WSSecurity != nil && soap.WSSecurity.UsernameToken != nil {
		requireIdentityReference("soap.ws_security.username_token.username", soap.WSSecurity.UsernameToken.Username, false, "soap", "ws_security", "username_token", "username")
	}
	requireCatalogSecrets("soap", overrides.SOAP)
	if http := overrides.HTTP; http != nil {
		soleUsername := httpAuthUsernameIsSoleCredential(http.Auth) && !executionPlanRowInheritsHTTPAuthCredential(overrides.OverrideFields)
		requireIdentityReference("http.auth.username", http.Auth.Username, soleUsername, "http", "auth", "username")
		requireIdentityReference("http.proxy.username", http.Proxy.Username, false, "http", "proxy", "username")
		requireCatalogSecrets("http", http)
		requireCleanURL("http.proxy.url", http.Proxy.URL, "http", "proxy", "url")
		requireCleanURL("http.proxy.pac_url", http.Proxy.PACURL, "http", "proxy", "pac_url")
		for name, value := range http.DefaultHeaders {
			if runtimeHeaderCarriesTypedCredential(name, value) {
				add("http.default_headers."+name, value, false, "http", "default_headers", executionPlanMapKey(name))
			}
		}
		for index, header := range http.DefaultHeaderList {
			if runtimeHeaderCarriesTypedCredential(header.Name, header.Value) {
				add("http.default_header_list."+header.Name, header.Value, false, "http", "default_header_list", index, "value")
			}
		}
	}
	requireCleanURL("base_url", overrides.BaseURL, "base_url")
	if browser := overrides.BrowserConfig; browser != nil {
		requireIdentityReference("browser_config.http_credentials.username", browser.HTTPCredentials.Username, false, "browser_config", "http_credentials", "username")
		requireIdentityReference("browser_config.proxy.username", browser.Proxy.Username, false, "browser_config", "proxy", "username")
		// The passwords, the Playwright cookies/localStorage snapshot and
		// the session JWT key are catalog Secret fields.
		requireCatalogSecrets("browser_config", browser)
		requireCleanURL("browser_config.proxy.server", browser.Proxy.Server, "browser_config", "proxy", "server")
		for index, certificate := range browser.ClientCertificates {
			requireReference("browser_config.client_certificates."+strconv.Itoa(index)+".passphrase", certificate.Passphrase, "browser_config", "client_certificates", index, "passphrase")
		}
		if session := browser.Session; session != nil {
			for index, identity := range session.Identities {
				requireReference("browser_config.session.identities."+strconv.Itoa(index)+".password", identity.Password, "browser_config", "session", "identities", index, "password")
				requireReference("browser_config.session.identities."+strconv.Itoa(index)+".storage_state", identity.StorageState, "browser_config", "session", "identities", index, "storage_state")
			}
		}
	}
	if java := overrides.JavaVuser; java != nil {
		for index, parameter := range java.AdditionalVMParameters {
			if executionPlanVMParameterNeedsReference(parameter) {
				add("java_vuser.additional_vm_parameters."+strconv.Itoa(index), parameter, false, "java_vuser", "additional_vm_parameters", index)
			}
		}
	}
	executionPlanProtocolCredentials(overrides, add)
	for _, leaf := range runtimeProtocolCredentialLeaves(overrides) {
		if leaf.kind == runtimeCredentialIdentity {
			requireIdentityReference(leaf.path, leaf.get(), false, leaf.location...)
		}
	}
	if websocket := overrides.WebSocket; websocket != nil {
		requireIdentityReference("websocket.subprotocol", websocket.Subprotocol, false, "websocket", "subprotocol")
	}
	for key, value := range overrides.Env {
		if runtimeEnvCarriesTypedCredential(key, value, runtimeCredentialRuleCurrent) {
			add("env."+key, value, false, "env", executionPlanMapKey(key))
		}
	}
	return found
}

func executionPlanTypedCredentialPaths(overrides *RuntimeSettingsOverride) []string {
	found := executionPlanTypedCredentials(overrides)
	paths := make([]string, 0, len(found))
	for _, credential := range found {
		paths = append(paths, credential.path)
	}
	return paths
}

// secretReferenceRequirement names the paths that must hold a project
// credential reference, in the number the path count calls for.
func secretReferenceRequirement(paths []string) string {
	if len(paths) == 1 {
		return paths[0] + " must be a {{secret.NAME}} reference to a project credential"
	}
	return strings.Join(paths, ", ") + " must be {{secret.NAME}} references to project credentials"
}

// validateExecutionPlanRuntimeOverrideSecrets keeps typed credentials out of
// plan entries, which are stored and returned verbatim.
// JVM arguments are checked first by validateExecutionPlanJavaVMParameters,
// whose message fits them (a reference cannot run there either).
func validateExecutionPlanRuntimeOverrideSecrets(overrides *RuntimeSettingsOverride) error {
	if err := validateExecutionPlanJavaVMParameters(overrides); err != nil {
		return err
	}
	paths := executionPlanTypedCredentialPaths(overrides)
	if len(paths) == 0 {
		// A plan row never holds a controller-reserved name, at a
		// credential place or any other: no read returns one to echo.
		return rejectAuthoredReservedRuntimeSecretReferences("entry", overrides, nil)
	}
	sort.Strings(paths)
	return fmt.Errorf("runtime_overrides %s; typed passwords, tokens, URL credentials and credential-shaped usernames are not stored in execution plans", secretReferenceRequirement(paths))
}

// validateExecutionPlanRuntimeOverrideApplies dry-runs a plan entry row the
// way its run applies it, so a row the run would refuse (an unknown or empty
// override_fields path, a value the script validation rejects) is refused
// when the plan is saved instead of when the entry runs. The row is applied
// to a minimal HTTP script and a minimal browser script, and only an issue
// the row adds to both is reported: the scenario's protocol is not known
// here, and a section that applies to one protocol only is judged by the run.
// Issues that weigh one setting against another the scenario may supply (an
// open workload's pacing, an iteration limit's workload) are left to the run
// too, and so is any issue of a partial row that names a setting the row
// does not set (a custom proxy mode's URL, an allow list's hosts): the row
// layers over the scenario, which may supply it. The stored row is never rewritten,
// and unknown top-level keys stay ignored as on every runtime settings
// endpoint.
func validateExecutionPlanRuntimeOverrideApplies(overrides *RuntimeSettingsOverride) error {
	if overrides == nil {
		return nil
	}
	var fields []string
	if len(overrides.OverrideFields) > 0 {
		normalized, err := normalizeRuntimeOverrideFields(overrides.OverrideFields)
		if err != nil {
			return fmt.Errorf("runtime_overrides %w", err)
		}
		fields = appendImplicitCompactOverrideFields(normalized, overrides)
	}
	dryRunProtocols := []string{"http", "browser"}
	added := make(map[string][]string, len(dryRunProtocols))
	applied := make(map[string]*dsl.Script, len(dryRunProtocols))
	for _, protocol := range dryRunProtocols {
		script, issues, err := executionPlanDryRun(protocol, nil, overrides)
		if err != nil {
			return err
		}
		if slaIssues := dsl.ValidateTransactionSLAOverrideIssues(script.Config.TransactionSLA); len(slaIssues) > 0 {
			return fmt.Errorf("runtime_overrides is invalid: %s", strings.Join(slaIssues, "; "))
		}
		applied[protocol] = script
		baseline := map[string]bool{}
		for _, issue := range dsl.ValidateScriptIssues(executionPlanDryRunScript(protocol)) {
			baseline[issue] = true
		}
		for _, issue := range issues {
			if !baseline[issue] && !executionPlanIssueDependsOnScenario(issue, fields) {
				added[protocol] = append(added[protocol], issue)
			}
		}
	}
	// An issue every dry run produces is the row's own. One only some dry runs
	// produce is the row's own too when it names only sections the other dry
	// runs never apply (applyRuntimeOverrides drops sections a protocol does
	// not read), every setting it names is a plain value the row sets, and
	// no value the scenario could give a setting the row leaves alone clears
	// it: an invalid browser value can only surface on the browser dry run,
	// yet it fails every browser group the entry runs.
	var refused []string
	for _, protocol := range dryRunProtocols {
		for _, issue := range added[protocol] {
			if slices.Contains(refused, issue) {
				continue
			}
			ownIssue := true
			for _, other := range dryRunProtocols {
				if other == protocol || slices.Contains(added[other], issue) {
					continue
				}
				if !executionPlanIssueSectionsUnreadBy(issue, other) ||
					!executionPlanIssueNamesOnlyRowScalars(issue, executionPlanDryRunScript(protocol), applied[protocol]) ||
					executionPlanIssueClearedByAnUnsetSetting(issue, protocol, overrides) {
					ownIssue = false
					break
				}
			}
			if ownIssue {
				refused = append(refused, issue)
			}
		}
	}
	if len(refused) == 0 {
		return nil
	}
	return fmt.Errorf("runtime_overrides is invalid: %s", strings.Join(refused, "; "))
}

// executionPlanDryRun applies a plan entry row to the minimal script of
// protocol, after setting each config path in preset on it (a value the
// scenario could supply), and returns the script and its issues (no script
// when preset cannot be set).
func executionPlanDryRun(protocol string, preset map[string]any, overrides *RuntimeSettingsOverride) (*dsl.Script, []string, error) {
	script := executionPlanDryRunScript(protocol)
	if len(preset) > 0 {
		var ok bool
		if script, ok = executionPlanScriptWith(script, preset); !ok {
			return nil, nil, nil
		}
	}
	if err := applyRuntimeOverrides(script, cloneRuntimeSettings(overrides)); err != nil {
		return nil, nil, fmt.Errorf("runtime_overrides cannot be applied: %w", err)
	}
	// Transaction SLA overrides are validated by ValidateTransactionSLAOverrideIssues
	// so empty non-disabled re-enable entries ({"disabled": false}) survive before
	// inheritance folds in scenario/script defaults.
	savedSLA := script.Config.TransactionSLA
	script.Config.TransactionSLA = nil
	issues := dsl.ValidateScriptIssues(script)
	script.Config.TransactionSLA = savedSLA
	return script, issues, nil
}

// executionPlanScriptWith returns a copy of script with each config path in
// values set, through the script's JSON form (config paths are its JSON
// keys).
func executionPlanScriptWith(script *dsl.Script, values map[string]any) (*dsl.Script, bool) {
	raw, err := json.Marshal(script)
	if err != nil {
		return nil, false
	}
	var tree map[string]any
	if json.Unmarshal(raw, &tree) != nil {
		return nil, false
	}
	for path, value := range values {
		parts := strings.Split(path, ".")
		node := tree
		for _, part := range parts[:len(parts)-1] {
			child, ok := node[part].(map[string]any)
			if !ok {
				child = map[string]any{}
				node[part] = child
			}
			node = child
		}
		node[parts[len(parts)-1]] = value
	}
	encoded, err := json.Marshal(tree)
	if err != nil {
		return nil, false
	}
	var out dsl.Script
	if json.Unmarshal(encoded, &out) != nil {
		return nil, false
	}
	return &out, true
}

// executionPlanScriptValue is the value at a config path (config.browser.
// orientation, config.web_runtime.content_checks[0].text) of a script's JSON
// form, and whether it is present.
func executionPlanScriptValue(tree map[string]any, path string) (any, bool) {
	var value any = tree
	for _, part := range strings.Split(path, ".") {
		key, index := part, -1
		if open := strings.IndexByte(part, '['); open > 0 {
			key = part[:open]
			if n, convErr := strconv.Atoi(strings.TrimSuffix(part[open+1:], "]")); convErr == nil {
				index = n
			}
		}
		object, ok := value.(map[string]any)
		if !ok {
			return nil, false
		}
		if value, ok = object[key]; !ok {
			return nil, false
		}
		if index >= 0 {
			list, isList := value.([]any)
			if !isList || index >= len(list) {
				return nil, false
			}
			value = list[index]
		}
	}
	return value, true
}

func executionPlanScriptTree(script *dsl.Script) map[string]any {
	raw, err := json.Marshal(script)
	if err != nil {
		return nil
	}
	var tree map[string]any
	if json.Unmarshal(raw, &tree) != nil {
		return nil
	}
	return tree
}

// executionPlanIssueNamesOnlyRowScalars reports an issue every config path of
// which the row itself sets to a plain scalar: the dry-run script the row was
// applied to (applied) holds a scalar there that the script without the row
// (base) does not. Reading the applied script rather than the row covers
// every block that writes a setting (browser_config and the compact browser
// block alike). A path the row leaves out, sets to an object or list (whose
// other members may come from the scenario or the script), or sets to a
// {{...}} reference resolved only at run time is left to the run.
func executionPlanIssueNamesOnlyRowScalars(issue string, base, applied *dsl.Script) bool {
	named := executionPlanIssueConfigPath.FindAllString(issue, -1)
	if len(named) == 0 || applied == nil {
		return false
	}
	baseTree, appliedTree := executionPlanScriptTree(base), executionPlanScriptTree(applied)
	if appliedTree == nil {
		return false
	}
	for _, path := range named {
		value, ok := executionPlanScriptValue(appliedTree, path)
		if !ok {
			return false
		}
		if prior, had := executionPlanScriptValue(baseTree, path); had && reflect.DeepEqual(prior, value) {
			return false
		}
		switch typed := value.(type) {
		case string:
			if strings.Contains(typed, "{{") {
				return false
			}
		case bool, float64:
		default:
			return false
		}
	}
	return true
}

// executionPlanIssueClearedByAnUnsetSetting reports an issue a value the
// scenario could supply would clear: one of the catalog's choice settings
// beside a path the issue names (config.browser.session.strategy beside
// config.browser.session.preflight_url), given one of its values before the
// row is applied, makes the dry run of protocol stop producing it. The row
// still wins wherever it sets that setting itself, so a value the row's own
// settings make invalid is never cleared this way.
func executionPlanIssueClearedByAnUnsetSetting(issue, protocol string, overrides *RuntimeSettingsOverride) bool {
	parents := map[string]bool{}
	for _, path := range executionPlanIssueConfigPath.FindAllString(issue, -1) {
		path = executionPlanIssueIndex.ReplaceAllString(path, "")
		if cut := strings.LastIndexByte(path, '.'); cut > 0 {
			parents[path[:cut]] = true
		}
	}
	for _, entry := range dsl.ConfigCatalogForFilter(protocol, "") {
		cut := strings.LastIndexByte(entry.Path, '.')
		if cut <= 0 || !parents[entry.Path[:cut]] || strings.ContainsAny(entry.Path, "[]") {
			continue
		}
		var candidates []any
		switch entry.Type {
		case dsl.ConfigFieldTypeSelect:
			for _, option := range entry.Options {
				if option != "" {
					candidates = append(candidates, option)
				}
			}
		case dsl.ConfigFieldTypeBoolean:
			candidates = []any{true, false}
		}
		for _, candidate := range candidates {
			script, issues, err := executionPlanDryRun(protocol, map[string]any{entry.Path: candidate}, overrides)
			if err == nil && script != nil && !slices.Contains(issues, issue) {
				return true
			}
		}
	}
	return false
}

// executionPlanIssueSectionsUnreadBy reports an issue that names config paths
// only in shared transport sections protocol does not read, so a dry run of
// protocol could never produce it.
func executionPlanIssueSectionsUnreadBy(issue, protocol string) bool {
	named := executionPlanIssueConfigPath.FindAllString(issue, -1)
	if len(named) == 0 {
		return false
	}
	for _, path := range named {
		section := overrideFieldTopSection(strings.TrimPrefix(executionPlanIssueIndex.ReplaceAllString(path, ""), "config."))
		if !slices.Contains(sharedTransportRuntimeOverrideSections, section) || runtimeTransportSectionRead(section, protocol) {
			return false
		}
	}
	return true
}

// executionPlanIssueDependsOnScenario reports a script issue that weighs one
// setting against another the scenario may supply. fields are a partial
// row's normalized override fields (empty for a whole-section row): such a
// row owns only the settings it lists, so an issue naming any other setting
// may be cleared by the scenario. An issue that names no config.* path is
// left to the run only when the settings it names by their own name
// (termination_mode) are all ones the row does not set; one naming a setting
// the row sets, or naming none, is the row's own and refused at save.
func executionPlanIssueDependsOnScenario(issue string, fields []string) bool {
	if strings.HasPrefix(issue, "open workloads require") || strings.HasPrefix(issue, "iteration termination requires") {
		return true
	}
	if len(fields) == 0 {
		return false
	}
	named := executionPlanIssueConfigPath.FindAllString(issue, -1)
	if len(named) == 0 {
		settings := executionPlanIssueBareSettingPaths(issue)
		if len(settings) == 0 {
			return false
		}
		for _, path := range settings {
			if overrideFieldsCoverPath(fields, path) {
				return false
			}
		}
		return true
	}
	for _, path := range named {
		path = executionPlanIssueIndex.ReplaceAllString(strings.TrimPrefix(path, "config."), "")
		if !overrideFieldsCoverPath(fields, path) {
			return true
		}
	}
	return false
}

// executionPlanIssueConfigPath matches a setting a script issue names
// (config.http.proxy.url, config.web_runtime.content_checks[0].text), and
// executionPlanIssueIndex an array index inside one.
var (
	executionPlanIssueConfigPath = regexp.MustCompile(`config(?:\.[A-Za-z0-9_]+(?:\[\d+\])?)+`)
	executionPlanIssueIndex      = regexp.MustCompile(`\[\d+\]`)
	// executionPlanIssueSettingName matches a setting named without its
	// config path: termination_mode, or run_logic.termination_mode.
	executionPlanIssueSettingName = regexp.MustCompile(`[a-z][a-z0-9]*(?:[._][a-z0-9]+)+`)
)

// executionPlanConfigLeafPaths maps a catalog setting's own name (and every
// dotted suffix of its path) to the catalog paths, without "config.", that
// end in it.
var executionPlanConfigLeafPaths = sync.OnceValue(func() map[string][]string {
	index := map[string][]string{}
	for _, entry := range dsl.ConfigCatalog() {
		path := strings.TrimPrefix(entry.Path, "config.")
		segments := strings.Split(path, ".")
		for start := range segments {
			suffix := strings.Join(segments[start:], ".")
			index[suffix] = append(index[suffix], path)
		}
	}
	return index
})

// executionPlanIssueBareSettingPaths lists the catalog settings an issue
// names by their own name or a path suffix, without config.
func executionPlanIssueBareSettingPaths(issue string) []string {
	index := executionPlanConfigLeafPaths()
	var paths []string
	for _, token := range executionPlanIssueSettingName.FindAllString(issue, -1) {
		paths = append(paths, index[token]...)
	}
	return paths
}

// executionPlanDryRunScript is a minimal script of protocol a plan entry row
// is dry-run against.
func executionPlanDryRunScript(protocol string) *dsl.Script {
	action := dsl.Action{Name: "request", Type: "request", Method: "GET", Target: "/"}
	if protocol == "browser" {
		action = dsl.Action{Name: "open", Type: "navigate", Target: "https://plan-entry-check.example.test/"}
	}
	return &dsl.Script{
		Name:     "execution plan entry check",
		Protocol: protocol,
		Config:   dsl.ScriptConfig{BaseURL: "https://plan-entry-check.example.test"},
		Actions:  []dsl.Action{action},
	}
}

// executionPlanRedactedPaths lists every string in a plan entry row that
// carries the redaction placeholder a masked plan read returns. Plans have no
// reconcile pass, so the placeholder would otherwise be stored and run as a
// literal value. A masked read writes the placeholder as a whole value,
// except in URLs and headers (a URL's userinfo or query value, a Cookie
// pair), so only those fields are checked for it inside a longer value
// (executionPlanPlaceholderInsideValue). A run shows a listed device's udid
// and name as [REDACTED:tag]. A redaction rule's replacement is
// the text a run writes over a match, the placeholder included, never a
// masked credential.
func executionPlanRedactedPaths(raw json.RawMessage) []string {
	var row any
	if len(raw) == 0 || json.Unmarshal(raw, &row) != nil {
		return nil
	}
	var paths []string
	var walk func(segments []string, node any)
	walk = func(segments []string, node any) {
		child := func(key string) []string {
			return append(append([]string(nil), segments...), key)
		}
		switch value := node.(type) {
		case map[string]any:
			for key, next := range value {
				walk(child(key), next)
			}
		case []any:
			for index, next := range value {
				walk(child(strconv.Itoa(index)), next)
			}
		case string:
			if executionPlanRedactionReplacement(segments) {
				return
			}
			if isRedactionSentinel(value) || executionPlanPlaceholderInsideValue(segments) && executionPlanValueCarriesRedaction(value) {
				paths = append(paths, strings.Join(segments, "."))
			} else if _, masked := deviceprovider.MaskedDeviceTag(value); masked && executionPlanDeviceText(segments) {
				paths = append(paths, strings.Join(segments, "."))
			}
		}
	}
	walk(nil, row)
	sort.Strings(paths)
	return paths
}

// executionPlanRedactionReplacement reports a redaction_rules[].replacement.
func executionPlanRedactionReplacement(segments []string) bool {
	return len(segments) == 3 && strings.EqualFold(segments[0], "redaction_rules") && strings.EqualFold(segments[2], "replacement")
}

// executionPlanPlaceholderInsideValue reports a field where a masked read
// can leave the placeholder inside a longer value: a root or proxy URL, an
// HTTP header, or a native protocol section (URLs, brokers, properties,
// metadata and capabilities).
func executionPlanPlaceholderInsideValue(segments []string) bool {
	if len(segments) == 0 {
		return false
	}
	at := func(index int, name string) bool {
		return len(segments) > index && strings.EqualFold(segments[index], name)
	}
	switch {
	case len(segments) == 1 && at(0, "base_url"):
		return true
	case isRuntimeProtocolOverrideSection(strings.ToLower(segments[0])):
		return true
	case at(0, "http"):
		return at(1, "default_headers") || at(1, "default_header_list") || at(1, "proxy") && (at(2, "url") || at(2, "pac_url"))
	case at(0, "browser_config"):
		return at(1, "proxy") && at(2, "server")
	}
	return false
}

func executionPlanValueCarriesRedaction(value string) bool {
	if strings.Contains(value, scrub.Redacted) {
		return true
	}
	lower := strings.ToLower(value)
	return strings.Contains(lower, strings.ToLower(url.QueryEscape(scrub.Redacted))) || strings.Contains(lower, strings.ToLower(url.PathEscape(scrub.Redacted)))
}

// validateExecutionPlanRuntimeOverrideRedactions rejects a row that sends the
// redaction placeholder back, so it can never be stored.
func validateExecutionPlanRuntimeOverrideRedactions(raw json.RawMessage) error {
	var paths, devices []string
	for _, path := range executionPlanRedactedPaths(raw) {
		if executionPlanDeviceText(strings.Split(path, ".")) {
			devices = append(devices, path)
		} else {
			paths = append(paths, path)
		}
	}
	if len(devices) > 0 {
		return fmt.Errorf("runtime_overrides %s came back masked from a run; enter the udid or name again", strings.Join(devices, ", "))
	}
	if len(paths) == 0 {
		return nil
	}
	return fmt.Errorf("runtime_overrides %s still hold the %s redaction placeholder from a masked read; enter a {{secret.NAME}} reference or clear the value", strings.Join(paths, ", "), scrub.Redacted)
}

// maskExecutionPlanForResponse masks the typed credentials in a stored entry
// row (one saved before every secret-bearing field was checked), so a plan
// read never returns them in plaintext. Only those fields are masked: the
// row's usernames, references and other values are returned as stored, and
// the row is edited as JSON so no field is lost to a struct round trip. The
// plan is not mutated.
func maskExecutionPlanForResponse(plan *storage.ExecutionPlan) *storage.ExecutionPlan {
	if plan == nil {
		return nil
	}
	var masked *storage.ExecutionPlan
	for index, entry := range plan.Entries {
		raw, changed := maskExecutionPlanRuntimeOverridesRow(entry.RuntimeOverrides)
		if !changed {
			continue
		}
		if masked == nil {
			clone := *plan
			clone.Entries = append([]storage.ExecutionPlanEntry(nil), plan.Entries...)
			masked = &clone
		}
		masked.Entries[index].RuntimeOverrides = raw
	}
	if masked == nil {
		return plan
	}
	return masked
}

// maskExecutionPlanRuntimeOverridesRow returns a copy of one plan or plan-run
// entry's runtime_overrides row with its typed credentials masked, and whether
// it masked anything. The input row is never mutated: a run's stored snapshot
// keeps its values, because resume replays it.
func maskExecutionPlanRuntimeOverridesRow(row json.RawMessage) (json.RawMessage, bool) {
	if len(row) == 0 {
		return row, false
	}
	var overrides *RuntimeSettingsOverride
	if err := json.Unmarshal(row, &overrides); err != nil {
		// The row no longer decodes into the override struct (a direct
		// storage write, a field whose type changed), so the scan cannot
		// say where its credentials are: fail closed, keeping only
		// references, or null when it is not JSON at all.
		return redactUndecodableExecutionPlanRow(row), true
	}
	credentials := executionPlanTypedCredentials(overrides)
	// A row that repeats a key (in any letter case) was decoded last-wins,
	// so the scan may not have seen an earlier typed value: the tree decode
	// redacts every object holding a repeated key, and the row is always
	// rewritten so no shadowed value is returned.
	decoded, duplicates, err := decodeExecutionPlanRowTree(row)
	if len(credentials) == 0 && len(duplicates) == 0 && err == nil {
		return row, false
	}
	if err != nil {
		decoded = nil
	}
	for _, credential := range credentials {
		replacement := scrub.Redacted
		if credential.url {
			replacement = maskURLSecrets(credential.value)
		}
		if !setExecutionPlanRowValue(decoded, credential.location, replacement) {
			// The struct saw a value the JSON walk cannot place: never
			// return the row in plaintext.
			decoded = nil
			break
		}
	}
	if decoded == nil {
		return maskExecutionPlanOverridesFallback(overrides, credentials), true
	}
	raw, err := json.Marshal(decoded)
	if err != nil {
		raw = []byte("null")
	}
	return raw, true
}

// redactUndecodableExecutionPlanRow redacts every string of a stored row
// that does not decode into RuntimeSettingsOverride, except empty values and
// project credential references; a row that is not valid JSON reads as null.
func redactUndecodableExecutionPlanRow(row json.RawMessage) json.RawMessage {
	tree, _, err := decodeExecutionPlanRowTree(row)
	if err != nil {
		return json.RawMessage("null")
	}
	if text, ok := tree.(string); ok {
		if strings.TrimSpace(text) != "" && !isExecutionPlanSchemedSecretReference(text) {
			tree = scrub.Redacted
		}
	}
	redactExecutionPlanRowStrings(tree)
	out, err := json.Marshal(tree)
	if err != nil {
		return json.RawMessage("null")
	}
	return out
}

// maskExecutionPlanOverridesFallback masks a row the JSON walk could not edit
// from its decoded struct. The editor mask does not cover every field the plan
// scan reports (session identities, the JWT key), so each reported location is
// also redacted on the struct's canonical JSON; a value that still cannot be
// placed fails closed.
func maskExecutionPlanOverridesFallback(overrides *RuntimeSettingsOverride, credentials []executionPlanTypedCredential) json.RawMessage {
	raw, err := json.Marshal(maskRuntimeSettingsForEditor(overrides))
	if err != nil {
		return json.RawMessage("null")
	}
	var decoded any
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if decoder.Decode(&decoded) != nil {
		return json.RawMessage("null")
	}
	for _, credential := range credentials {
		replacement := scrub.Redacted
		if credential.url {
			replacement = maskURLSecrets(credential.value)
		}
		setExecutionPlanRowValue(decoded, credential.location, replacement)
	}
	out, err := json.Marshal(decoded)
	if err != nil {
		return json.RawMessage("null")
	}
	for _, credential := range credentials {
		if credential.url {
			continue
		}
		encoded, _ := json.Marshal(credential.value)
		if bytes.Contains(out, encoded[1:len(encoded)-1]) {
			return json.RawMessage("null")
		}
	}
	return out
}

// executionPlanRowLevel is what a JSON object in a plan entry row decodes
// into, which decides whether two keys differing only in letter case collide.
type executionPlanRowLevel struct {
	// typ is the Go type at this place in RuntimeSettingsOverride; nil when
	// the row strays from it (an unknown key), which folds (fail closed).
	typ reflect.Type
	// path is the canonical dotted path of struct fields ("http.default_headers").
	path string
}

var executionPlanRowRoot = executionPlanRowLevel{typ: reflect.TypeOf(RuntimeSettingsOverride{})}

var jsonUnmarshalerType = reflect.TypeOf((*json.Unmarshaler)(nil)).Elem()

// executionPlanCaseInsensitiveMaps are maps whose keys the run treats in any
// letter case as one name (HTTP header names, gRPC metadata keys), so
// case-variant keys there collide like struct fields.
var executionPlanCaseInsensitiveMaps = map[string]bool{
	"http.default_headers":         true,
	"grpc.metadata":                true,
	"transaction_sla.transactions": true,
}

func (level executionPlanRowLevel) concrete() reflect.Type {
	typ := level.typ
	for typ != nil && typ.Kind() == reflect.Pointer {
		typ = typ.Elem()
	}
	if typ != nil && (typ.Implements(jsonUnmarshalerType) || reflect.PointerTo(typ).Implements(jsonUnmarshalerType)) {
		return nil
	}
	return typ
}

// foldsKeys reports whether keys of an object at this level collide in any
// letter case: struct fields (encoding/json matches their names
// case-insensitively), case-insensitive maps and unknown levels do; the keys
// of other maps (env names, properties, capabilities) are matched exactly,
// so only an exact repeat collides there.
func (level executionPlanRowLevel) foldsKeys() bool {
	typ := level.concrete()
	if typ == nil {
		return true
	}
	switch typ.Kind() {
	case reflect.Map:
		return executionPlanCaseInsensitiveMaps[level.path]
	case reflect.Interface:
		return false
	}
	return true
}

// member is the level of an object member named key.
func (level executionPlanRowLevel) member(key string) executionPlanRowLevel {
	typ := level.concrete()
	if typ == nil {
		return executionPlanRowLevel{}
	}
	switch typ.Kind() {
	case reflect.Struct:
		name, fieldType, ok := executionPlanJSONField(typ, key)
		if !ok {
			return executionPlanRowLevel{}
		}
		path := name
		if level.path != "" {
			path = level.path + "." + name
		}
		return executionPlanRowLevel{typ: fieldType, path: path}
	case reflect.Map:
		return executionPlanRowLevel{typ: typ.Elem(), path: level.path + ".*"}
	case reflect.Interface:
		return level
	}
	return executionPlanRowLevel{}
}

// element is the level of an array element.
func (level executionPlanRowLevel) element() executionPlanRowLevel {
	typ := level.concrete()
	if typ == nil {
		return executionPlanRowLevel{}
	}
	switch typ.Kind() {
	case reflect.Slice, reflect.Array:
		return executionPlanRowLevel{typ: typ.Elem(), path: level.path + ".*"}
	case reflect.Interface:
		return level
	}
	return executionPlanRowLevel{}
}

// executionPlanJSONField finds the struct field encoding/json decodes key
// into (an exact name first, then any case variant), with the fields of
// untagged embedded structs promoted, and returns its canonical name.
func executionPlanJSONField(typ reflect.Type, key string) (string, reflect.Type, bool) {
	fields := executionPlanJSONFields(typ)
	if fieldType, ok := fields[key]; ok {
		return key, fieldType, true
	}
	names := make([]string, 0, len(fields))
	for name := range fields {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if strings.EqualFold(name, key) {
			return name, fields[name], true
		}
	}
	return "", nil, false
}

func executionPlanJSONFields(typ reflect.Type) map[string]reflect.Type {
	fields := map[string]reflect.Type{}
	var collect func(reflect.Type, int)
	collect = func(structType reflect.Type, depth int) {
		var embedded []reflect.Type
		for index := 0; index < structType.NumField(); index++ {
			field := structType.Field(index)
			tag := field.Tag.Get("json")
			if tag == "-" {
				continue
			}
			name := strings.Split(tag, ",")[0]
			if field.Anonymous && name == "" {
				embeddedType := field.Type
				for embeddedType.Kind() == reflect.Pointer {
					embeddedType = embeddedType.Elem()
				}
				if embeddedType.Kind() == reflect.Struct {
					embedded = append(embedded, embeddedType)
					continue
				}
			}
			if field.PkgPath != "" {
				continue
			}
			if name == "" {
				name = field.Name
			}
			if _, taken := fields[name]; !taken {
				fields[name] = field.Type
			}
		}
		if depth < 8 {
			for _, embeddedType := range embedded {
				collect(embeddedType, depth+1)
			}
		}
	}
	collect(typ, 0)
	return fields
}

// executionPlanFoldKey maps a key to one representative of its case-folding
// class (the smallest rune of each rune's fold orbit), so two keys collide
// exactly when encoding/json could match them to the same struct field.
func executionPlanFoldKey(key string) string {
	var builder strings.Builder
	builder.Grow(len(key))
	for _, r := range key {
		least := r
		for folded := unicode.SimpleFold(r); folded != r; folded = unicode.SimpleFold(folded) {
			if folded < least {
				least = folded
			}
		}
		builder.WriteRune(least)
	}
	return builder.String()
}

// maxExecutionPlanRowDepth matches encoding/json's nesting limit.
const maxExecutionPlanRowDepth = 10000

// executionPlanRowNestsDeeperThan reports whether raw nests objects or
// arrays more than limit levels deep (or is not valid JSON, which other
// checks name), counting delimiters in one linear pass.
func executionPlanRowNestsDeeperThan(raw json.RawMessage, limit int) bool {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	depth := 0
	for {
		token, err := decoder.Token()
		if err != nil {
			return false
		}
		switch token {
		case json.Delim('{'), json.Delim('['):
			depth++
			if depth > limit {
				return true
			}
		case json.Delim('}'), json.Delim(']'):
			depth--
		}
	}
}

// maxExecutionPlanRowWriteDepth bounds how deeply a plan write may nest an
// entry row. The typed sections are a few levels deep; only free-form maps
// (Appium capabilities and their vendor option objects) nest further, and
// real ones stay well inside this. Reads apply no such limit: a stored row
// is always masked.
const maxExecutionPlanRowWriteDepth = 32

// decodeExecutionPlanRowTree decodes a plan entry row token by token, so a
// key repeated in the same object (exactly, or in another letter case where
// the object's keys fold: executionPlanRowLevel.foldsKeys), which a map or
// struct decode silently collapses, is seen. It returns the decoded
// tree (numbers as json.Number, later exact duplicates winning as in
// encoding/json) with every object that repeats a key redacted, plus the
// sorted paths of the repeated keys. The struct scan only saw the last of
// each repeated key, so this redaction fails closed on whatever it missed.
func decodeExecutionPlanRowTree(raw json.RawMessage) (any, []string, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var duplicates []string
	// segments is the path of the value being parsed, shared by every level
	// and joined only to name a repeated key, so the walk stays linear in
	// the nesting depth.
	var segments []string
	var parse func(level executionPlanRowLevel, depth int) (any, error)
	parse = func(level executionPlanRowLevel, depth int) (any, error) {
		if depth > maxExecutionPlanRowDepth {
			return nil, fmt.Errorf("runtime_overrides nests deeper than %d levels", maxExecutionPlanRowDepth)
		}
		join := func(key string) string {
			return strings.Join(append(segments[:len(segments):len(segments)], key), ".")
		}
		token, err := decoder.Token()
		if err != nil {
			return nil, err
		}
		switch delim := token.(type) {
		case json.Delim:
			switch delim {
			case '{':
				object := map[string]any{}
				seen := map[string]string{}
				fold := level.foldsKeys()
				// Keys of every repeated group, and whether any occurrence
				// of a repeated key held a scalar.
				repeatedKeys := map[string]bool{}
				members := map[string][]string{}
				scalarRepeat := false
				scalarFold := map[string]bool{}
				for decoder.More() {
					keyToken, err := decoder.Token()
					if err != nil {
						return nil, err
					}
					key, ok := keyToken.(string)
					if !ok {
						return nil, fmt.Errorf("runtime_overrides object key is not a string")
					}
					folded := key
					if fold {
						folded = executionPlanFoldKey(key)
					}
					earlier, repeat := seen[folded]
					if repeat {
						duplicates = append(duplicates, join(earlier)+" / "+join(key))
					} else {
						seen[folded] = key
					}
					members[folded] = append(members[folded], key)
					segments = append(segments, key)
					child, err := parse(level.member(key), depth+1)
					segments = segments[:len(segments)-1]
					if err != nil {
						return nil, err
					}
					switch child.(type) {
					case map[string]any, []any:
					default:
						scalarFold[folded] = true
					}
					if repeat {
						repeatedKeys[folded] = true
					}
					object[key] = child
				}
				if _, err := decoder.Token(); err != nil {
					return nil, err
				}
				for folded := range repeatedKeys {
					if scalarFold[folded] {
						scalarRepeat = true
					}
				}
				switch {
				case scalarRepeat:
					// A repeated scalar can change how its siblings read
					// (a header name, say): redact the whole object.
					redactExecutionPlanRowStrings(object)
				case len(repeatedKeys) > 0:
					// Repeated objects or arrays merge or replace one
					// another: redact every member of each group.
					for folded := range repeatedKeys {
						for _, key := range members[folded] {
							redactExecutionPlanRowStrings(object[key])
						}
					}
				}
				return object, nil
			case '[':
				array := []any{}
				for decoder.More() {
					segments = append(segments, strconv.Itoa(len(array)))
					child, err := parse(level.element(), depth+1)
					segments = segments[:len(segments)-1]
					if err != nil {
						return nil, err
					}
					array = append(array, child)
				}
				if _, err := decoder.Token(); err != nil {
					return nil, err
				}
				return array, nil
			}
			return nil, fmt.Errorf("runtime_overrides has an unexpected %q", delim)
		default:
			return token, nil
		}
	}
	tree, err := parse(executionPlanRowRoot, 0)
	if err != nil {
		return nil, duplicates, err
	}
	if _, err := decoder.Token(); err != io.EOF {
		return nil, duplicates, fmt.Errorf("runtime_overrides holds trailing data")
	}
	sort.Strings(duplicates)
	return tree, duplicates, nil
}

// redactExecutionPlanRowStrings replaces every string below node that is not
// empty or a project credential reference.
func redactExecutionPlanRowStrings(node any) {
	switch value := node.(type) {
	case map[string]any:
		for key, child := range value {
			if text, ok := child.(string); ok {
				if strings.TrimSpace(text) != "" && !isExecutionPlanSchemedSecretReference(text) {
					value[key] = scrub.Redacted
				}
				continue
			}
			redactExecutionPlanRowStrings(child)
		}
	case []any:
		for index, child := range value {
			if text, ok := child.(string); ok {
				if strings.TrimSpace(text) != "" && !isExecutionPlanSchemedSecretReference(text) {
					value[index] = scrub.Redacted
				}
				continue
			}
			redactExecutionPlanRowStrings(child)
		}
	}
}

// validateExecutionPlanRuntimeOverrideKeys rejects a row that repeats a key
// in one object, exactly or (for setting and header names) in another letter
// case: encoding/json keeps the last, so an earlier typed credential would be
// stored unchecked behind a later reference. Env names and other map keys are
// case-sensitive, so API_TOKEN and api_token are two variables, each checked
// by the reference rule.
func validateExecutionPlanRuntimeOverrideKeys(raw json.RawMessage) error {
	_, duplicates, err := decodeExecutionPlanRowTree(raw)
	if err != nil {
		return fmt.Errorf("runtime_overrides must be a valid runtime settings object")
	}
	if len(duplicates) == 0 {
		return nil
	}
	return fmt.Errorf("runtime_overrides repeats a key in the same object (setting names and header names may not differ only in letter case): %s", strings.Join(duplicates, ", "))
}

// setExecutionPlanRowValue replaces the string at location in a decoded JSON
// row. Struct field keys resolve the way encoding/json reads them, an exact
// key or any case variant, and every variant is replaced, since the struct
// scan saw whichever came last. Map keys match exactly. It reports false when
// no string was found at location.
func setExecutionPlanRowValue(row any, location []any, value string) bool {
	if len(location) == 0 {
		return false
	}
	last := len(location) == 1
	var children []any
	replaced := false
	switch key := location[0].(type) {
	case string, executionPlanMapKey:
		object, ok := row.(map[string]any)
		if !ok {
			return false
		}
		name, exact := "", false
		switch typed := key.(type) {
		case string:
			name = typed
		case executionPlanMapKey:
			name, exact = string(typed), true
		}
		for candidate, child := range object {
			if candidate != name && (exact || !strings.EqualFold(candidate, name)) {
				continue
			}
			if !last {
				children = append(children, child)
				continue
			}
			if _, isString := child.(string); isString {
				object[candidate] = value
				replaced = true
			}
		}
	case int:
		array, ok := row.([]any)
		if !ok || key < 0 || key >= len(array) {
			return false
		}
		if !last {
			children = append(children, array[key])
			break
		}
		if _, isString := array[key].(string); isString {
			array[key] = value
			replaced = true
		}
	default:
		return false
	}
	for _, child := range children {
		if setExecutionPlanRowValue(child, location[1:], value) {
			replaced = true
		}
	}
	return replaced
}

func maskExecutionPlansForResponse(plans []*storage.ExecutionPlan) []*storage.ExecutionPlan {
	out := make([]*storage.ExecutionPlan, len(plans))
	for index, plan := range plans {
		out[index] = maskExecutionPlanForResponse(plan)
	}
	return out
}

// executionPlanRuntimeOverridesSchema is the runtime-overrides schema a plan
// write records on each entry that has overrides. Schema 1 added the native
// protocol sections (runtimeProtocolOverrideSections) and the java_vuser
// startup_timeout_ms, action_timeout_ms, param_left_brace and
// param_right_brace fields. Schema 2 added transaction_sla. Rows written before
// a schema version were validated and executed with its keys ignored, and keep
// that meaning.
//
// soap and override_fields are deliberately not gated by the marker: they
// were added before it existed, so rows saved with them earlier in the
// program are legitimately schema 0 and still apply them.
const executionPlanRuntimeOverridesSchema = 2

// executionPlanSchema1JavaVuserFields are the java_vuser fields schema 1 added.
var executionPlanSchema1JavaVuserFields = []string{"startup_timeout_ms", "action_timeout_ms", "param_left_brace", "param_right_brace"}

// prepareExecutionPlanEntryRuntimeOverrides readies a decoded plan entry row
// for materialization. A schema-0 row drops the keys it was written without:
// its native protocol sections and the java_vuser fields schema 1 added, and
// an override_fields path naming them fails the entry as it did then. The
// row's native protocol sections must also still be reference-only: plan
// writes enforce that, and a row that reached storage another way never runs
// a typed credential. dropped names the keys a schema-0 row held that were
// dropped, so the caller can say so (such a row comes from a rollback rewrite
// or a hand-written API row, never from the dashboard).
func prepareExecutionPlanEntryRuntimeOverrides(overrides *RuntimeSettingsOverride, schema int) (dropped []string, err error) {
	if overrides == nil {
		return nil, nil
	}
	if schema > executionPlanRuntimeOverridesSchema {
		return nil, fmt.Errorf("entry runtime_overrides were saved under runtime overrides schema %d, newer than the schema %d this controller reads; run the plan on a controller of that version or save the entry again here", schema, executionPlanRuntimeOverridesSchema)
	}
	if schema < executionPlanRuntimeOverridesSchema {
		var unknown []string
		listsJavaSection := false
		for _, raw := range overrides.OverrideFields {
			canonical, err := normalizeOneRuntimeOverrideField(raw)
			if err != nil {
				// Refused by the create path exactly as before.
				continue
			}
			if schema < 1 {
				if canonical == "java_vuser" {
					listsJavaSection = true
				}
				javaField, isJava := strings.CutPrefix(canonical, "java_vuser.")
				if isRuntimeProtocolOverrideSection(overrideFieldTopSection(canonical)) ||
					isJava && slices.Contains(executionPlanSchema1JavaVuserFields, javaField) {
					unknown = append(unknown, canonical)
				}
			}
			if schema < 2 && overrideFieldTopSection(canonical) == "transaction_sla" {
				unknown = append(unknown, canonical)
			}
		}
		if len(unknown) > 0 {
			return nil, fmt.Errorf("entry runtime_overrides override_fields %s were not recognized when this plan entry was saved; save the plan again to use them", strings.Join(unknown, ", "))
		}
		// A partial row applies only the paths it lists, and listing one of
		// these keys by name was refused above, so a partial row loses a
		// native section value never and a java_vuser value only when it
		// lists the whole java_vuser section (which then applied without the
		// fields schema 1 added). A v1 row loses any value it holds.
		v1Row := len(overrides.OverrideFields) == 0
		if schema < 1 {
			for _, key := range runtimeProtocolOverrideSections {
				field := runtimeProtocolOverrideField(overrides, key)
				if v1Row && !field.IsZero() {
					dropped = append(dropped, key)
				}
				field.Set(reflect.Zero(field.Type()))
			}
			if jv := overrides.JavaVuser; jv != nil && (v1Row || listsJavaSection) {
				for name, set := range map[string]bool{
					"startup_timeout_ms": jv.StartupTimeoutMs != 0,
					"action_timeout_ms":  jv.ActionTimeoutMs != 0,
					"param_left_brace":   jv.ParamLeftBrace != "",
					"param_right_brace":  jv.ParamRightBrace != "",
				} {
					if set {
						dropped = append(dropped, "java_vuser."+name)
					}
				}
			}
			if jv := overrides.JavaVuser; jv != nil {
				jv.StartupTimeoutMs, jv.ActionTimeoutMs = 0, 0
				jv.ParamLeftBrace, jv.ParamRightBrace = "", ""
			}
		}
		if schema < 2 && overrides.TransactionSLA != nil {
			if v1Row {
				dropped = append(dropped, "transaction_sla")
			}
			overrides.TransactionSLA = nil
		}
		sort.Strings(dropped)
	}
	var paths []string
	executionPlanProtocolCredentials(overrides, func(path, _ string, _ bool, _ ...any) {
		if !slices.Contains(paths, path) {
			paths = append(paths, path)
		}
	})
	if len(paths) == 0 {
		return dropped, nil
	}
	sort.Strings(paths)
	return nil, fmt.Errorf("entry runtime_overrides %s; typed passwords, tokens and URL credentials are not run from execution plans", secretReferenceRequirement(paths))
}
