package api

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/jasonczech/apexload/pkg/credential"
	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/scrub"
)

var runtimeOverrideEnvPattern = regexp.MustCompile(`\{\{\s*env\.([^{}\s]+)\s*\}\}`)

// runtimeOverrideExactSecretPattern matches one whole-value reference to a
// secret's value or to one of its bound values ({{secret.NAME:field}}).
// Group 1 is the secret name, group 2 the bound value name (empty for a
// value reference). A whole-value reference is kept verbatim, never sealed.
var runtimeOverrideExactSecretPattern = regexp.MustCompile(`^\{\{\s*secret\.(` + engine.LogicalSecretNameInputPattern + `)(?::(` + credential.BoundValueNameInputPattern + `))?\s*\}\}$`)

// runtimeOverrideSecretReferencePattern finds references in text; group 1 is
// the secret name (a bound value reference names its secret).
var runtimeOverrideSecretReferencePattern = regexp.MustCompile(`\{\{\s*secret\.\s*(` + engine.LogicalSecretNameInputPattern + `)` + engine.SecretBoundValueSuffixPattern + `\s*\}\}`)
var runtimeOverrideAnySecretPattern = regexp.MustCompile(`\{\{\s*secret\.`)

const runtimeOverrideSecretPrefix = engine.RuntimeOverrideSecretPrefix

// rejectReservedRuntimeOverrideSecretReferences keeps the controller-owned
// runtime-secret namespace out of user-authored settings. Those deterministic
// names may resolve governed credentials created for another protected field,
// so accepting one in an arbitrary executable value would let an editor
// retarget that credential. Command-center masked echoes use scrub.Redacted;
// same-path reconciliation restores the prior internal reference afterward.
func rejectReservedRuntimeOverrideSecretReferences(overrides *RuntimeSettingsOverride) error {
	if overrides == nil {
		return nil
	}
	payload, err := json.Marshal(overrides)
	if err != nil {
		return fmt.Errorf("inspect runtime secret references")
	}
	for _, match := range runtimeOverrideSecretReferencePattern.FindAllSubmatch(payload, -1) {
		if len(match) < 2 {
			continue
		}
		name, normalizeErr := engine.NormalizeLogicalSecretName(string(match[1]))
		if normalizeErr == nil && strings.HasPrefix(name, runtimeOverrideSecretPrefix) {
			return fmt.Errorf("runtime settings cannot author reserved internal secret references; keep masked credentials as %s or use a configured project secret with a non-reserved name", scrub.Redacted)
		}
	}
	return nil
}

// rejectAuthoredReservedRuntimeSecretReferences is the reserved-name rule for
// a row a client wrote (a scenario save, a run create): a controller-reserved
// reference is refused at any place unless prior (the stored row the request
// is reconciled against) holds that same value at the same place, which is an
// unchanged echo of a sealed leaf. Masked reads return such a leaf as
// scrub.Redacted, and reconcile restores it, so an editor never needs one.
// owner names the row in the refusal.
func rejectAuthoredReservedRuntimeSecretReferences(owner string, incoming, prior *RuntimeSettingsOverride) error {
	if incoming == nil {
		return nil
	}
	held := runtimeOverrideStringValues(prior)
	paths := make([]string, 0)
	for path, value := range runtimeOverrideStringValues(incoming) {
		if !textHasReservedRuntimeSecretReference(value) {
			continue
		}
		if priorValue, ok := held[path]; ok && priorValue == value {
			continue
		}
		paths = append(paths, path)
	}
	if len(paths) == 0 {
		return nil
	}
	sort.Strings(paths)
	return fmt.Errorf("%s runtime settings %s cannot author reserved internal secret references; keep masked credentials as %s or use a configured project secret with a non-reserved name", owner, strings.Join(paths, ", "), scrub.Redacted)
}

// runtimeOverrideStringValues lists every string of a row by its JSON place
// (object keys and array indices joined by dots).
func runtimeOverrideStringValues(overrides *RuntimeSettingsOverride) map[string]string {
	values := map[string]string{}
	if overrides == nil {
		return values
	}
	payload, err := json.Marshal(overrides)
	if err != nil {
		return values
	}
	var root any
	if json.Unmarshal(payload, &root) != nil {
		return values
	}
	var walk func(prefix string, node any)
	walk = func(prefix string, node any) {
		join := func(key string) string {
			if prefix == "" {
				return key
			}
			return prefix + "." + key
		}
		switch value := node.(type) {
		case map[string]any:
			for key, child := range value {
				walk(join(key), child)
			}
		case []any:
			for index, child := range value {
				walk(join(strconv.Itoa(index)), child)
			}
		case string:
			values[prefix] = value
		}
	}
	walk("", root)
	return values
}

func isReservedRuntimeOverrideSecretReference(value string) bool {
	trimmed := strings.TrimSpace(value)
	match := runtimeOverrideSecretReferencePattern.FindStringSubmatch(trimmed)
	if len(match) != 2 || match[0] != trimmed {
		return false
	}
	name, err := engine.NormalizeLogicalSecretName(match[1])
	return err == nil && strings.HasPrefix(name, runtimeOverrideSecretPrefix)
}

// protectRuntimeOverrideSecrets returns an execution-only override projection:
// secret-bearing values become deterministic {{secret.*}} references while
// their plaintext material is retained only in the returned in-memory map.
// The logical names depend on group/field identity, never on credential bytes,
// so script hashes and caches cannot fingerprint values.
func protectRuntimeOverrideSecrets(scope string, groupIndex int, script *dsl.Script, overrides *RuntimeSettingsOverride, rejectExistingRefs bool) (*RuntimeSettingsOverride, map[string]string, error) {
	protected, values, _, err := protectRuntimeOverrideSecretsWithOptions(scope, groupIndex, script, overrides, rejectExistingRefs, false, false)
	return protected, values, err
}

// protectPlanEntryRuntimeOverrideSecrets is protectRuntimeOverrideSecrets for
// an execution plan entry's row, which the plan write rule already holds to
// references. A plain username there is an identity the plan stores and
// shows as typed, so it stays a literal instead of being sealed into the
// project secret store (which a service account may not write). A username
// is still sealed when it is credential-shaped, or when it is the only
// credential of an active http.auth block (the cases the plan write rule
// requires a reference for, so only rows stored before that rule reach it).
func protectPlanEntryRuntimeOverrideSecrets(scope string, groupIndex int, script *dsl.Script, overrides *RuntimeSettingsOverride, rejectExistingRefs bool) (*RuntimeSettingsOverride, map[string]string, error) {
	protected, values, _, err := protectRuntimeOverrideSecretsSealingIdentities(scope, scope, groupIndex, script, overrides, rejectExistingRefs, false, false, true)
	return protected, values, err
}

// protectLegacyRuntimeOverrideSecrets has one deliberately narrower exception
// than the request-time validator: an already-persisted [REDACTED] sentinel is
// converted to a deterministic reference with no value. That makes the legacy
// row non-executable until an operator configures the secret, without treating
// the sentinel itself as credential material.
func protectLegacyRuntimeOverrideSecrets(scope string, groupIndex int, script *dsl.Script, overrides *RuntimeSettingsOverride) (*RuntimeSettingsOverride, map[string]string, bool, error) {
	return protectRuntimeOverrideSecretsWithOptions(scope, groupIndex, script, overrides, false, true, false)
}

// protectStoredRuntimeOverrideSecrets repairs a row loaded from storage. It
// classifies every carrier by the rule the row was written under
// (runtimeCredentialRuleStored), so a literal stored before a wider rule
// existed (a CRED_ID env value, a lower-case x-rapidapi-key header, a PAC URL
// query credential) is kept rather than replaced by an unattributed
// reference whose value the repair drops.
//
// A literal is sealed only when the current rule classifies it too. Where the
// current rule is narrower (protocol free-text and gRPC metadata names such
// as a session-affinity key, an auth scheme or a token endpoint URL), this
// build writes the literal on purpose, so the stored rule alone would drop a
// value a current write kept. A row written before the narrowing that the
// older rule sealed already holds a reference, which repair leaves as it is;
// a literal neither rule agrees on was legal under one of the rules the row
// can have been written with. A bare [REDACTED] sentinel is never a value and
// still becomes its deferred reference.
func protectStoredRuntimeOverrideSecrets(scope string, groupIndex int, script *dsl.Script, overrides *RuntimeSettingsOverride) (*RuntimeSettingsOverride, map[string]string, bool, error) {
	return protectStoredRuntimeOverrideSecretsIdentities(scope, groupIndex, script, overrides, false)
}

// protectStoredRuntimeOverrideSecretsIdentities is
// protectStoredRuntimeOverrideSecrets; literalIdentities keeps plain
// usernames literal, as the execution plan write path stored them
// (protectPlanEntryRuntimeOverrideSecrets), for a run created from a plan.
func protectStoredRuntimeOverrideSecretsIdentities(scope string, groupIndex int, script *dsl.Script, overrides *RuntimeSettingsOverride, literalIdentities bool) (*RuntimeSettingsOverride, map[string]string, bool, error) {
	return protectStoredRuleRuntimeOverrideSecrets(scope, groupIndex, script, overrides, true, literalIdentities)
}

// protectStoredRuleRuntimeOverrideSecrets classifies a stored row as
// protectStoredRuntimeOverrideSecrets does. deferRedacted false refuses a
// bare sentinel (a restored compiled snapshot's row, already repaired).
func protectStoredRuleRuntimeOverrideSecrets(scope string, groupIndex int, script *dsl.Script, overrides *RuntimeSettingsOverride, deferRedacted, literalIdentities bool) (*RuntimeSettingsOverride, map[string]string, bool, error) {
	// First pass: record the paths the current write rule would seal. It
	// seals nothing and records no value.
	current := make(map[string]struct{})
	_, _, _, currentErr := protectRuntimeOverrideSecretsFiltered(scope, scope, groupIndex, script, overrides, false, true, runtimeCredentialRuleCurrent, literalIdentities, func(path, _ string) bool {
		current[path] = struct{}{}
		return false
	})
	var sealable func(path, value string) bool
	if currentErr == nil {
		sealable = func(path, value string) bool {
			if isRedactionSentinel(value) {
				return true
			}
			_, ok := current[path]
			return ok
		}
	}
	// A row the current rule refuses outright (a typed credential in a list,
	// a credential in the Kafka token endpoint) carries something it holds to
	// be a credential; it is repaired by the stored rule alone, as before.
	return protectRuntimeOverrideSecretsFiltered(scope, scope, groupIndex, script, overrides, false, deferRedacted, runtimeCredentialRuleStored, literalIdentities, sealable)
}

// protectScenarioUpdateRuntimeOverrideSecrets seals the literals of a saved
// scenario's update. The governed store is create-only, so a value typed over
// a stored credential cannot reuse the name the stored value lives under:
// sealScope (unique to this save) mints names no existing governed value
// holds, and the superseded value is retired once the scenario commits.
// Deferred [REDACTED] sentinels keep the scenario-scoped name, which is where
// a previously stored value lives.
func protectScenarioUpdateRuntimeOverrideSecrets(scope, sealScope string, groupIndex int, overrides *RuntimeSettingsOverride) (*RuntimeSettingsOverride, map[string]string, bool, error) {
	// A scenario save's rows are the rows its client sent.
	if err := validateRuntimeOverrideFieldCount(overrides); err != nil {
		return nil, nil, false, err
	}
	return protectRuntimeOverrideSecretsSealing(scope, sealScope, groupIndex, nil, overrides, false, true, false)
}

// runtimeOverrideFieldsError is an override_fields list the protect step
// cannot read (an unknown or empty path). It is a request error about the
// path list, so callers report it as one (runtimeProtectError) rather than
// as a credential-protection failure.
type runtimeOverrideFieldsError struct{ err error }

func (e *runtimeOverrideFieldsError) Error() string {
	return "invalid override_fields: " + e.err.Error()
}

func (e *runtimeOverrideFieldsError) Unwrap() error { return e.err }

// runtimeProtectError wraps a protect-step failure of one row: an
// override_fields error is prefixed with the row's place (place), any other
// failure with the credential context the caller names.
func runtimeProtectError(place, credentialContext string, err error) error {
	var fieldsErr *runtimeOverrideFieldsError
	if errors.As(err, &fieldsErr) {
		return fmt.Errorf("%s: %w", place, fieldsErr)
	}
	return fmt.Errorf("%s: %w", credentialContext, err)
}

func protectRuntimeOverrideSecretsWithOptions(scope string, groupIndex int, script *dsl.Script, overrides *RuntimeSettingsOverride, rejectExistingRefs, deferRedacted, storedKeyRule bool) (*RuntimeSettingsOverride, map[string]string, bool, error) {
	return protectRuntimeOverrideSecretsSealing(scope, scope, groupIndex, script, overrides, rejectExistingRefs, deferRedacted, storedKeyRule)
}

func protectRuntimeOverrideSecretsSealing(scope, sealScope string, groupIndex int, script *dsl.Script, overrides *RuntimeSettingsOverride, rejectExistingRefs, deferRedacted, storedKeyRule bool) (*RuntimeSettingsOverride, map[string]string, bool, error) {
	return protectRuntimeOverrideSecretsSealingIdentities(scope, sealScope, groupIndex, script, overrides, rejectExistingRefs, deferRedacted, storedKeyRule, false)
}

// protectRuntimeOverrideSecretsSealingIdentities is
// protectRuntimeOverrideSecretsSealing; literalIdentities keeps plain
// usernames literal (protectPlanEntryRuntimeOverrideSecrets).
func protectRuntimeOverrideSecretsSealingIdentities(scope, sealScope string, groupIndex int, script *dsl.Script, overrides *RuntimeSettingsOverride, rejectExistingRefs, deferRedacted, storedKeyRule, literalIdentities bool) (*RuntimeSettingsOverride, map[string]string, bool, error) {
	rule := runtimeCredentialRuleCurrent
	if storedKeyRule {
		rule = runtimeCredentialRuleStored
	}
	return protectRuntimeOverrideSecretsFiltered(scope, sealScope, groupIndex, script, overrides, rejectExistingRefs, deferRedacted, rule, literalIdentities, nil)
}

// protectRuntimeOverrideSecretsFiltered is
// protectRuntimeOverrideSecretsSealingIdentities with the rule given
// directly. sealable, when set, is asked about every non-empty leaf the rule
// classifies as a credential; a leaf it declines keeps its value.
func protectRuntimeOverrideSecretsFiltered(scope, sealScope string, groupIndex int, script *dsl.Script, overrides *RuntimeSettingsOverride, rejectExistingRefs, deferRedacted bool, rule runtimeCredentialRule, literalIdentities bool, sealable func(path, value string) bool) (*RuntimeSettingsOverride, map[string]string, bool, error) {
	// The override_fields bound applies where a client sends a row
	// (validateRuntimeOverrideFieldCount), not here: this also protects rows
	// the controller merged itself (a scenario root under a plan entry row, a
	// stored group row under a Command Center edit), whose combined lists may
	// exceed the bound without any client having sent that many paths.
	protected := cloneRuntimeSettings(overrides)
	if protected == nil {
		return nil, nil, false, nil
	}
	if len(protected.OverrideFields) > 0 {
		if _, err := normalizeRuntimeOverrideFields(protected.OverrideFields); err != nil {
			return nil, nil, false, &runtimeOverrideFieldsError{err: err}
		}
		protected = mergeRuntimeSettingsPartial(nil, protected)
	}
	values := make(map[string]string)
	changed := false
	existing := make(map[string]struct{})
	if rejectExistingRefs && script != nil {
		names, err := engine.ReferencedSecretNames(script)
		if err != nil {
			return nil, nil, false, fmt.Errorf("inspect existing secret references")
		}
		for _, name := range names {
			existing[name] = struct{}{}
		}
	}
	// held lists the controller-reserved references the override already
	// carries at any leaf (a restored [REDACTED] echo, or a sealed value kept
	// verbatim). A literal is never sealed under one of those names: that
	// would point two leaves at one secret and overwrite the other leaf's
	// stored value.
	held := heldReservedRuntimeSecretNames(protected)
	sealName := func(path string) string {
		name := runtimeOverrideSecretName(sealScope, groupIndex, path)
		for attempt := 1; ; attempt++ {
			if _, taken := held[name]; !taken {
				return name
			}
			name = runtimeOverrideSecretName(sealScope, groupIndex, fmt.Sprintf("%s#%d", path, attempt))
		}
	}
	protect := func(path, value string, sensitive bool) (string, error) {
		if value == "" || !sensitive {
			return value, nil
		}
		if sealable != nil && !sealable(path, value) {
			return value, nil
		}
		if runtimeOverrideExactSecretPattern.MatchString(strings.TrimSpace(value)) {
			return value, nil
		}
		if runtimeOverrideAnySecretPattern.MatchString(value) {
			return "", fmt.Errorf("runtime override %s mixes literal material with a secret reference; enter only {{secret.NAME}} references (with at most a scheme such as Bearer, cookie names or URL parts around them) or a typed value", path)
		}
		if isRedactionSentinel(value) {
			if !deferRedacted {
				return "", fmt.Errorf("runtime override %s contains a redaction sentinel; enter or clear the credential", path)
			}
			// A deferred sentinel writes no value, so it cannot overwrite
			// another leaf's secret: keep the path's own name, which is
			// where any previously stored value lives. Diverting to a
			// path#N name would reference a secret that was never written.
			name := runtimeOverrideSecretName(scope, groupIndex, path)
			if _, collision := existing[name]; collision {
				return "", fmt.Errorf("runtime override %s conflicts with reserved secret reference %s", path, name)
			}
			changed = true
			return "{{secret." + name + "}}", nil
		}
		name := sealName(path)
		if _, collision := existing[name]; collision {
			return "", fmt.Errorf("runtime override %s conflicts with reserved secret reference %s", path, name)
		}
		values[name] = value
		changed = true
		return "{{secret." + name + "}}", nil
	}
	var err error
	// identity decides whether a username is sealed: by default beside an
	// active credential (or when credential-shaped); with literalIdentities
	// only when credential-shaped.
	identity := func(value string, active bool) bool {
		if literalIdentities {
			return rule.envValue(value)
		}
		return active || rule.envValue(value)
	}
	// protectCatalogSecrets seals the catalog Secret fields of one typed
	// section (runtimeCatalogSecretFields) under their catalog seal path.
	protectCatalogSecrets := func(section string, value any) error {
		for _, field := range runtimeCatalogSecretFieldsOf(section) {
			leaf := field.in(value)
			if leaf == nil {
				continue
			}
			sealed, err := protect(field.sealPath, *leaf, true)
			if err != nil {
				return err
			}
			*leaf = sealed
		}
		return nil
	}
	// Each carrier is classified by the rule the execution-plan write check
	// uses (execution_plan_runtime_secrets.go), so a value holding only
	// project references ("Bearer {{secret.T}}", a Cookie of references, a
	// URL whose credential parts are references) is kept verbatim rather than
	// refused as mixed: whatever a plan stores, a run accepts.
	for key, value := range protected.Env {
		protected.Env[key], err = protect("env."+key, value, runtimeEnvCarriesTypedCredential(key, value, rule))
		if err != nil {
			return nil, nil, false, err
		}
	}
	protected.BaseURL, err = protect("base_url", protected.BaseURL, runtimeRootURLCarriesTypedCredentialUnder(rule, protected.BaseURL))
	if err != nil {
		return nil, nil, false, err
	}
	if protected.HTTP != nil {
		http := protected.HTTP
		authActive := http.Auth.Type != "" || http.Auth.Password != "" || http.Auth.Token != ""
		// A credential-shaped username is sealed as the masked read hides
		// it, as for the SOAP UsernameToken. A stored row keeps one it was
		// written with.
		shapedUsername := rule == runtimeCredentialRuleCurrent && sensitiveEnvValue(http.Auth.Username)
		usernameSensitive := authActive || shapedUsername
		if literalIdentities {
			usernameSensitive = shapedUsername || httpAuthUsernameIsSoleCredential(http.Auth)
		}
		http.Auth.Username, err = protect("http.auth.username", http.Auth.Username, usernameSensitive)
		if err != nil {
			return nil, nil, false, err
		}
		http.Proxy.URL, err = protect("http.proxy.url", http.Proxy.URL, runtimeRootURLCarriesTypedCredentialUnder(rule, http.Proxy.URL))
		if err != nil {
			return nil, nil, false, err
		}
		// A PAC file URL carries proxy credentials in its query like the
		// proxy URL; the plan write rule refuses it typed too. A stored row
		// keeps a PAC URL it was written with.
		pacCredential := rule == runtimeCredentialRuleCurrent && runtimeRootURLCarriesTypedCredential(http.Proxy.PACURL)
		http.Proxy.PACURL, err = protect("http.proxy.pac_url", http.Proxy.PACURL, pacCredential)
		if err != nil {
			return nil, nil, false, err
		}
		http.Proxy.Username, err = protect("http.proxy.username", http.Proxy.Username, identity(http.Proxy.Username, true))
		if err != nil {
			return nil, nil, false, err
		}
		if err := protectCatalogSecrets("http", http); err != nil {
			return nil, nil, false, err
		}
		for name, value := range http.DefaultHeaders {
			http.DefaultHeaders[name], err = protect(
				"http.default_headers."+name,
				value,
				runtimeHeaderCarriesTypedCredentialUnder(rule, name, value),
			)
			if err != nil {
				return nil, nil, false, err
			}
		}
		for index := range http.DefaultHeaderList {
			header := &http.DefaultHeaderList[index]
			header.Value, err = protect(
				fmt.Sprintf("http.default_header_list.%d.%s", index, header.Name),
				header.Value,
				runtimeHeaderCarriesTypedCredentialUnder(rule, header.Name, header.Value),
			)
			if err != nil {
				return nil, nil, false, err
			}
		}
	}
	if protected.SOAP != nil && protected.SOAP.WSSecurity != nil && protected.SOAP.WSSecurity.UsernameToken != nil {
		token := protected.SOAP.WSSecurity.UsernameToken
		authActive := token.PasswordType != "" || token.Password != ""
		token.Username, err = protect("soap.ws_security.username_token.username", token.Username, identity(token.Username, authActive))
		if err != nil {
			return nil, nil, false, err
		}
	}
	if err := protectCatalogSecrets("soap", protected.SOAP); err != nil {
		return nil, nil, false, err
	}
	if protected.BrowserConfig != nil {
		browser := protected.BrowserConfig
		credentialsActive := browser.HTTPCredentials.Username != "" || browser.HTTPCredentials.Password != ""
		browser.HTTPCredentials.Username, err = protect("browser.http_credentials.username", browser.HTTPCredentials.Username, identity(browser.HTTPCredentials.Username, credentialsActive))
		if err != nil {
			return nil, nil, false, err
		}
		browser.Proxy.Server, err = protect("browser.proxy.server", browser.Proxy.Server, runtimeRootURLCarriesTypedCredentialUnder(rule, browser.Proxy.Server))
		if err != nil {
			return nil, nil, false, err
		}
		browser.Proxy.Username, err = protect("browser.proxy.username", browser.Proxy.Username, identity(browser.Proxy.Username, true))
		if err != nil {
			return nil, nil, false, err
		}
		// List elements have no catalog entry of their own (the catalog
		// lists client_certificates and session.identities whole), so their
		// credentials are named here.
		for index := range browser.ClientCertificates {
			path := fmt.Sprintf("browser.client_certificates.%d.passphrase", index)
			browser.ClientCertificates[index].Passphrase, err = protect(path, browser.ClientCertificates[index].Passphrase, true)
			if err != nil {
				return nil, nil, false, err
			}
		}
		if session := browser.Session; session != nil {
			for index := range session.Identities {
				identity := &session.Identities[index]
				identity.Password, err = protect(browserIdentitySecretPath(session, index, "password"), identity.Password, true)
				if err != nil {
					return nil, nil, false, err
				}
				identity.StorageState, err = protect(browserIdentitySecretPath(session, index, "storage_state"), identity.StorageState, true)
				if err != nil {
					return nil, nil, false, err
				}
			}
		}
		// The passwords, Playwright session state and session JWT key are
		// catalog Secret fields: sealing them lets a run register them as
		// platform secrets.
		if err := protectCatalogSecrets("browser_config", browser); err != nil {
			return nil, nil, false, err
		}
	}
	if err := protectRuntimeProtocolSecrets(protected, rule, literalIdentities, protect); err != nil {
		return nil, nil, false, err
	}
	return protected, values, changed, nil
}

// browserIdentitySecretPath names a session identity's sealed credential by
// the identity's username, the same key reconcileBrowserSessionSecrets
// restores a masked echo by, so inserting, deleting or reordering identities
// never seals one identity's new value under a name another identity still
// holds. An empty or duplicated username falls back to the list index; such an
// identity's mask is never restored, so it carries no prior reference.
func browserIdentitySecretPath(session *dsl.BrowserSessionConfig, index int, field string) string {
	username := session.Identities[index].Username
	if strings.TrimSpace(username) != "" {
		matches := 0
		for _, identity := range session.Identities {
			if identity.Username == username {
				matches++
			}
		}
		if matches == 1 {
			return "browser.session.identities[" + strconv.Quote(username) + "]." + field
		}
	}
	return fmt.Sprintf("browser.session.identities.%d.%s", index, field)
}

// heldReservedRuntimeSecretNames returns the normalized controller-reserved
// secret names referenced anywhere in o.
func heldReservedRuntimeSecretNames(o *RuntimeSettingsOverride) map[string]struct{} {
	held := map[string]struct{}{}
	if o == nil {
		return held
	}
	raw, err := json.Marshal(o)
	if err != nil {
		return held
	}
	for _, match := range runtimeOverrideSecretReferencePattern.FindAllSubmatch(raw, -1) {
		if len(match) < 2 {
			continue
		}
		if name, err := engine.NormalizeLogicalSecretName(string(match[1])); err == nil && strings.HasPrefix(name, runtimeOverrideSecretPrefix) {
			held[name] = struct{}{}
		}
	}
	return held
}

func runtimeOverrideSecretName(scope string, groupIndex int, path string) string {
	digest := sha256.Sum256([]byte(fmt.Sprintf("scope:%s:group:%d:%s", strings.TrimSpace(scope), groupIndex, path)))
	return fmt.Sprintf("%sG%d_%X", runtimeOverrideSecretPrefix, groupIndex+1, digest[:12])
}

func filterReferencedRuntimeSecretValues(script *dsl.Script, values map[string]string) (map[string]string, error) {
	if len(values) == 0 || script == nil {
		return nil, nil
	}
	names, err := engine.ReferencedSecretNames(script)
	if err != nil {
		return nil, err
	}
	referenced := make(map[string]string)
	for _, name := range names {
		if value, ok := values[name]; ok {
			referenced[name] = value
		}
	}
	if len(referenced) == 0 {
		return nil, nil
	}
	return referenced, nil
}

func runtimeSecretValueList(values map[string]string) []string {
	if len(values) == 0 {
		return nil
	}
	names := make([]string, 0, len(values))
	for name := range values {
		names = append(names, name)
	}
	sort.Strings(names)
	out := make([]string, 0, len(names))
	for _, name := range names {
		out = append(out, values[name])
	}
	return out
}

func cloneRuntimeSecretValues(values map[string]string) map[string]string {
	if len(values) == 0 {
		return nil
	}
	cloned := make(map[string]string, len(values))
	for name, value := range values {
		cloned[name] = value
	}
	return cloned
}

func overlayRuntimeSecretResolver(values map[string]string, fallback engine.SecretResolver) engine.SecretResolver {
	if len(values) == 0 {
		return fallback
	}
	snapshot := cloneRuntimeSecretValues(values)
	return engine.ContextSecretResolverFunc(func(ctx context.Context, name string) (string, bool) {
		if value, ok := snapshot[strings.TrimSpace(name)]; ok {
			return value, true
		}
		if fallback == nil {
			return "", false
		}
		return engine.ResolveSecret(ctx, fallback, name)
	})
}

func runtimeSecretValueAppearsInScript(script *dsl.Script, values map[string]string) bool {
	if script == nil || len(values) == 0 {
		return false
	}
	payload, err := json.Marshal(script)
	if err != nil {
		return true
	}
	var document any
	if err := json.Unmarshal(payload, &document); err != nil {
		return true
	}
	var inspect func(any) bool
	inspect = func(value any) bool {
		switch typed := value.(type) {
		case string:
			for _, secret := range values {
				if secret != "" && strings.Contains(typed, secret) {
					return true
				}
			}
		case []any:
			for _, item := range typed {
				if inspect(item) {
					return true
				}
			}
		case map[string]any:
			for _, item := range typed {
				if inspect(item) {
					return true
				}
			}
		}
		return false
	}
	return inspect(document)
}

// applyRuntimeOverrides merges test-level runtime settings into a script config,
// mirroring LoadRunner Controller's override behavior (test-level wins where specified).
func applyRuntimeOverrides(script *dsl.Script, overrides *RuntimeSettingsOverride) error {
	if script == nil || overrides == nil {
		return nil
	}
	// The HAR artifact directory is controller-managed (the run, replay and
	// debug paths pin it from system settings after the overrides). No
	// override shape may change it: a whole-section browser_config row keeps
	// v1 semantics for every other browser field but not this one.
	harArtifactDir := script.Config.Browser.HARArtifactDir
	// A section the script's protocol does not read (one owned by another
	// protocol, left behind when a group's script changed protocol, or a
	// shared transport section its adapter ignores) is inert for this script
	// and stays out of its compiled config; the row itself keeps it until the
	// author removes it.
	overrides = withoutInapplicableRuntimeProtocolSections(overrides, script.Protocol)
	if err := applyRuntimeOverridesLayer(script, overrides); err != nil {
		return err
	}
	script.Config.Browser.HARArtifactDir = harArtifactDir
	referenceRuntimeOverrideSecretNames(&script.Config, overrides)
	return nil
}

// protocolOwnedRuntimeOverrideSections are the override sections that only
// one script protocol reads: the native protocol sections and SOAP.
var protocolOwnedRuntimeOverrideSections = append([]string{"soap"}, runtimeProtocolOverrideSections...)

// sharedTransportRuntimeOverrideSections are the HTTP transport and browser
// sections several protocol families read (runtimeTransportSectionRead).
var sharedTransportRuntimeOverrideSections = []string{"http", "browser", "web_runtime", "browser_emulation"}

// knownRuntimeProtocolFamily reports whether protocol names a family this
// build's adapters implement, so what it reads is known.
func knownRuntimeProtocolFamily(protocol string) bool {
	if isHTTPProtocol(protocol) || protocolFamilyIsBrowser(protocol) {
		return true
	}
	switch dsl.ProtocolFamily(strings.ToLower(strings.TrimSpace(protocol))) {
	case "websocket", "grpc", "kafka", "jms", "eventhubs", "database", "network", "appium", "java_vuser":
		return true
	}
	return false
}

// runtimeTransportSectionRead reports whether protocol's adapter reads a
// shared transport section. It follows the copy applicability
// (fieldApplicableForProtocol) except for http: the WebSocket and gRPC
// adapters read its default headers, user agent and auth.
func runtimeTransportSectionRead(section, protocol string) bool {
	if section == "http" {
		family := dsl.ProtocolFamily(strings.ToLower(strings.TrimSpace(protocol)))
		if family == "websocket" || family == "grpc" {
			return true
		}
	}
	return fieldApplicableForProtocol(section, protocol)
}

// withoutInapplicableRuntimeProtocolSections returns overrides without the
// sections (and their override_fields paths) protocol does not read: the
// protocol-owned sections of other protocols and, for a known protocol
// family, the shared transport sections its adapter ignores. overrides is
// returned unchanged when nothing is dropped, and never modified.
func withoutInapplicableRuntimeProtocolSections(overrides *RuntimeSettingsOverride, protocol string) *RuntimeSettingsOverride {
	if overrides == nil || strings.TrimSpace(protocol) == "" {
		return overrides
	}
	drop := map[string]bool{}
	for _, section := range protocolOwnedRuntimeOverrideSections {
		if !fieldApplicableForProtocol(section, protocol) {
			drop[section] = true
		}
	}
	if knownRuntimeProtocolFamily(protocol) {
		for _, section := range sharedTransportRuntimeOverrideSections {
			if !runtimeTransportSectionRead(section, protocol) {
				drop[section] = true
			}
		}
	}
	pathTop := func(raw string) string {
		if canonical, err := normalizeOneRuntimeOverrideField(raw); err == nil {
			return overrideFieldTopSection(canonical)
		}
		return ""
	}
	present := func(section string) bool {
		switch section {
		case "soap":
			return overrides.SOAP != nil
		case "http":
			return overrides.HTTP != nil
		case "browser":
			return overrides.BrowserConfig != nil || overrides.Browser != nil
		case "web_runtime":
			return overrides.WebRuntime != nil
		case "browser_emulation":
			return overrides.BrowserEmulation != nil
		}
		return runtimeProtocolSectionPresent(overrides, section)
	}
	needed := false
	for section := range drop {
		if present(section) {
			needed = true
			break
		}
	}
	if !needed {
		for _, raw := range overrides.OverrideFields {
			if drop[pathTop(raw)] {
				needed = true
				break
			}
		}
	}
	if !needed {
		return overrides
	}
	pruned := cloneRuntimeSettings(overrides)
	for section := range drop {
		switch section {
		case "soap":
			pruned.SOAP = nil
		case "http":
			pruned.HTTP = nil
		case "browser":
			pruned.BrowserConfig = nil
			pruned.Browser = nil
		case "web_runtime":
			pruned.WebRuntime = nil
		case "browser_emulation":
			pruned.BrowserEmulation = nil
		default:
			replaceRuntimeProtocolSection(pruned, &RuntimeSettingsOverride{}, section)
		}
	}
	if len(overrides.OverrideFields) == 0 {
		return pruned
	}
	kept := make([]string, 0, len(pruned.OverrideFields))
	for _, raw := range pruned.OverrideFields {
		if !drop[pathTop(raw)] {
			kept = append(kept, raw)
		}
	}
	if len(kept) == 0 {
		// Every listed path belonged to a dropped section. An empty list
		// would read as a v1 row and apply any residual section whole, so
		// keep only what a partial row applies without listing it: env,
		// redaction rules and the compact aliases, which stay partial by
		// listing the paths they imply.
		if implicit := appendImplicitCompactOverrideFields(nil, pruned); len(implicit) > 0 {
			pruned.OverrideFields = implicit
			return pruned
		}
		return &RuntimeSettingsOverride{Env: pruned.Env, RedactionRules: pruned.RedactionRules}
	}
	pruned.OverrideFields = kept
	return pruned
}

// withoutUnsupportedInheritedMessageDetail drops an inherited row's (a
// scenario root or plan entry row's) sampled or adaptive
// results.message_detail, value and listed paths, for a script protocol that
// cannot capture exchanges (dsl.MessageDetailCaptureSupported). Such a row
// applies to every group, and the HTTP groups still capture, as apply-to-groups
// keeps a non-HTTP target's own capture setting. A group row that sets the
// mode itself is not pruned and is still refused. overrides is returned
// unchanged when nothing is dropped, and never modified.
func withoutUnsupportedInheritedMessageDetail(overrides *RuntimeSettingsOverride, protocol string) *RuntimeSettingsOverride {
	if overrides == nil || overrides.Results == nil || overrides.Results.MessageDetail == nil ||
		strings.TrimSpace(protocol) == "" || dsl.MessageDetailCaptureSupported(protocol) {
		return overrides
	}
	mode := strings.ToLower(strings.TrimSpace(overrides.Results.MessageDetail.Mode))
	if mode != "sampled" && mode != "adaptive" {
		return overrides
	}
	pruned := cloneRuntimeSettings(overrides)
	results := *pruned.Results
	results.MessageDetail = nil
	if reflect.ValueOf(results).IsZero() {
		pruned.Results = nil
	} else {
		pruned.Results = &results
	}
	if len(pruned.OverrideFields) == 0 {
		return pruned
	}
	isDetailPath := func(raw string) bool {
		path := raw
		if canonical, err := normalizeOneRuntimeOverrideField(raw); err == nil {
			path = canonical
		}
		return path == "results.message_detail" || strings.HasPrefix(path, "results.message_detail.")
	}
	kept := slices.DeleteFunc(slices.Clone(pruned.OverrideFields), isDetailPath)
	if len(kept) == 0 {
		// As in withoutInapplicableRuntimeProtocolSections: an empty list
		// would read as a v1 row, so keep only what a partial row applies
		// without listing it.
		if implicit := appendImplicitCompactOverrideFields(nil, pruned); len(implicit) > 0 {
			pruned.OverrideFields = implicit
			return pruned
		}
		return &RuntimeSettingsOverride{Env: pruned.Env, RedactionRules: pruned.RedactionRules}
	}
	pruned.OverrideFields = kept
	return pruned
}

// managedHARArtifactDirOverridePath is the browser leaf the controller owns:
// runs always write HAR files to the system-configured directory.
const managedHARArtifactDirOverridePath = "browser.har_artifact_dir"

var errManagedHARArtifactDirOverride = errors.New("the HAR artifact directory is managed by the controller (Settings > Archive retention); remove browser.har_artifact_dir from the runtime override")

// overrideFieldsNameManagedHARArtifactDir reports whether override_fields
// names the controller-managed HAR directory leaf under any accepted alias.
func overrideFieldsNameManagedHARArtifactDir(fields []string) bool {
	for _, raw := range fields {
		if canonical, err := normalizeOneRuntimeOverrideField(raw); err == nil && strings.EqualFold(canonical, managedHARArtifactDirOverridePath) {
			return true
		}
	}
	return false
}

// stripManagedHARArtifactDirOverride prepares a runtime override for storage:
// a new row may not name the managed HAR directory leaf, and the leaf is
// dropped from every row stored (withoutManagedHARArtifactDirOverride). A
// row naming the leaf is accepted (and stored without it) only when a row
// the saved scenario already holds names it: such a row was stored before
// the rule, and re-saving it unchanged must keep working. held are those
// saved rows. The returned override is a clone when it changes.
func stripManagedHARArtifactDirOverride(overrides *RuntimeSettingsOverride, held []*RuntimeSettingsOverride) (*RuntimeSettingsOverride, error) {
	if overrides == nil {
		return nil, nil
	}
	if overrideFieldsNameManagedHARArtifactDir(overrides.OverrideFields) && !runtimeRowsNameManagedHARArtifactDir(held) {
		return nil, errManagedHARArtifactDirOverride
	}
	return withoutManagedHARArtifactDirOverride(overrides), nil
}

func runtimeRowsNameManagedHARArtifactDir(rows []*RuntimeSettingsOverride) bool {
	for _, row := range rows {
		if row != nil && overrideFieldsNameManagedHARArtifactDir(row.OverrideFields) {
			return true
		}
	}
	return false
}

// withoutManagedHARArtifactDirOverride returns overrides without the
// controller-managed HAR directory: the browser_config value and every
// override_fields path naming the leaf. Runs pin the managed directory
// whatever a row says, so a stored row never carries a setting runs ignore.
// A partial row whose only listed path was the leaf stays partial (as
// withoutInapplicableRuntimeProtocolSections keeps one). overrides is never
// modified; the result is a clone when anything is dropped.
func withoutManagedHARArtifactDirOverride(overrides *RuntimeSettingsOverride) *RuntimeSettingsOverride {
	if overrides == nil {
		return nil
	}
	named := overrideFieldsNameManagedHARArtifactDir(overrides.OverrideFields)
	if !named && (overrides.BrowserConfig == nil || overrides.BrowserConfig.HARArtifactDir == "") {
		return overrides
	}
	stripped := cloneRuntimeSettings(overrides)
	if stripped.BrowserConfig != nil {
		stripped.BrowserConfig.HARArtifactDir = ""
	}
	if !named {
		return stripped
	}
	kept := make([]string, 0, len(stripped.OverrideFields))
	for _, raw := range stripped.OverrideFields {
		if !overrideFieldsNameManagedHARArtifactDir([]string{raw}) {
			kept = append(kept, raw)
		}
	}
	if len(kept) > 0 {
		stripped.OverrideFields = kept
		return stripped
	}
	stripped.OverrideFields = nil
	if implicit := appendImplicitCompactOverrideFields(nil, stripped); len(implicit) > 0 {
		stripped.OverrideFields = implicit
		return stripped
	}
	return &RuntimeSettingsOverride{Env: stripped.Env, RedactionRules: stripped.RedactionRules}
}

// rejectManagedHARArtifactDirOverride refuses a row stored verbatim (an
// execution plan entry) that names or sets the managed HAR directory.
func rejectManagedHARArtifactDirOverride(overrides *RuntimeSettingsOverride) error {
	if overrides == nil {
		return nil
	}
	if overrideFieldsNameManagedHARArtifactDir(overrides.OverrideFields) || (overrides.BrowserConfig != nil && strings.TrimSpace(overrides.BrowserConfig.HARArtifactDir) != "") {
		return errManagedHARArtifactDirOverride
	}
	return nil
}

// authorOnlyPixelsOverridePath is the D-K8 opt-in only a script's author
// sets. It still parses in an override (like config.think_time.force) but
// has no effect: applyRuntimeOverridesLayer keeps the authored value.
const authorOnlyPixelsOverridePath = "appium.evidence.keep_pixels_after_sensitive_input"

func applyRuntimeOverridesLayer(script *dsl.Script, overrides *RuntimeSettingsOverride) error {
	// keep_pixels_after_sensitive_input is the script author's alone (D-K8):
	// no runtime override changes it.
	if script != nil {
		var authored *bool
		if value := script.Config.Appium.Evidence.KeepPixelsAfterSecret; value != nil {
			copied := *value
			authored = &copied
		}
		defer func() { script.Config.Appium.Evidence.KeepPixelsAfterSecret = authored }()
	}
	return applyRuntimeOverridesLayerUnguarded(script, overrides)
}

func applyRuntimeOverridesLayerUnguarded(script *dsl.Script, overrides *RuntimeSettingsOverride) error {
	if len(overrides.OverrideFields) > 0 {
		return applyRuntimeOverridesPartial(script, overrides)
	}
	if len(overrides.Env) > 0 {
		overridden, err := applyRuntimeEnvOverrides(script, overrides.Env)
		if err != nil {
			return err
		}
		*script = *overridden
	}
	if overrides.BaseURL != "" {
		script.Config.BaseURL = overrides.BaseURL
	}
	if overrides.RunLogic != nil {
		script.Config.RunLogic = *cloneRunLogicConfig(overrides.RunLogic)
	} else if overrides.Iterations != nil {
		script.Config.RunLogic.Iterations = *overrides.Iterations
	}
	if overrides.Pacing != nil {
		script.Config.Pacing = *clonePacingConfig(overrides.Pacing)
	}
	if overrides.ThinkTime != nil {
		script.Config.ThinkTime = *overrides.ThinkTime
	}
	if overrides.ErrorHandling != nil {
		script.Config.ErrorHandling = *cloneErrorHandlingConfig(overrides.ErrorHandling)
	}
	if overrides.WebSocket != nil {
		script.Config.WebSocket = *cloneViaJSON(overrides.WebSocket)
	}
	if overrides.HTTP != nil {
		script.Config.HTTP = *cloneViaJSON(overrides.HTTP)
	}
	if overrides.WebRuntime != nil {
		script.Config.WebRuntime = mergeWebRuntime(script.Config.WebRuntime, *overrides.WebRuntime)
	}
	if overrides.SOAP != nil {
		script.Config.SOAP = *cloneViaJSON(overrides.SOAP)
	}
	if overrides.JavaVuser != nil {
		// Override JVM arguments get the same structural and process-control
		// checks as the durable script's (validateJavaVMParameterDisclosureSafety);
		// a literal credential-like value is accepted like any script value.
		overrideProbe := &dsl.Script{}
		overrideProbe.Config.JavaVuser.AdditionalVMParameters =
			append([]string(nil), overrides.JavaVuser.AdditionalVMParameters...)
		if err := validateJavaVMParameterDisclosureSafety(overrideProbe); err != nil {
			return err
		}
		applyJavaVuserRuntimeOverride(&script.Config.JavaVuser, overrides.JavaVuser)
	}
	if overrides.BrowserEmulation != nil {
		script.Config.BrowserEmulation = cloneViaJSON(overrides.BrowserEmulation)
	}
	applyRuntimeProtocolSections(&script.Config, overrides)
	if overrides.BrowserConfig != nil {
		script.Config.Browser = *cloneViaJSON(overrides.BrowserConfig)
	} else if overrides.Browser != nil {
		if overrides.Browser.Headless != nil {
			headless := *overrides.Browser.Headless
			script.Config.Browser.Headless = &headless
		}
		if overrides.Browser.DeviceProfile != "" {
			script.Config.Browser.DeviceProfile = overrides.Browser.DeviceProfile
		}
		if overrides.Browser.TouchMode != nil {
			touchMode := *overrides.Browser.TouchMode
			script.Config.Browser.TouchMode = &touchMode
		}
		if overrides.Browser.Orientation != "" {
			script.Config.Browser.Orientation = overrides.Browser.Orientation
		}
	}
	if overrides.Results != nil {
		script.Config.Results = *cloneViaJSON(overrides.Results)
	}
	if overrides.TransactionSLA != nil {
		script.Config.TransactionSLA = cloneViaJSON(overrides.TransactionSLA)
	}
	if overrides.Log != nil {
		script.Config.Log = replaceLogSection(script.Config.Log, overrides.Log)
	} else if overrides.LogLevel != "" {
		script.Config.Log.Level = overrides.LogLevel
	}
	if overrides.RunLogic == nil && overrides.AutoTransactions != "" {
		script.Config.RunLogic.AutoTransactions = overrides.AutoTransactions
	}
	return nil
}

func applyRuntimeEnvOverrides(script *dsl.Script, overrides map[string]string) (*dsl.Script, error) {
	payload, err := json.Marshal(script)
	if err != nil {
		return nil, fmt.Errorf("marshal runtime env overrides: %w", err)
	}
	var generic any
	if err := json.Unmarshal(payload, &generic); err != nil {
		return nil, fmt.Errorf("decode runtime env overrides: %w", err)
	}
	generic = replaceRuntimeEnvTemplates(generic, overrides)
	payload, err = json.Marshal(generic)
	if err != nil {
		return nil, fmt.Errorf("marshal overridden runtime script: %w", err)
	}
	var overridden dsl.Script
	if err := json.Unmarshal(payload, &overridden); err != nil {
		return nil, fmt.Errorf("decode overridden runtime script: %w", err)
	}
	return &overridden, nil
}

func replaceRuntimeEnvTemplates(value any, overrides map[string]string) any {
	switch typed := value.(type) {
	case string:
		return runtimeOverrideEnvPattern.ReplaceAllStringFunc(typed, func(token string) string {
			match := runtimeOverrideEnvPattern.FindStringSubmatch(token)
			if len(match) != 2 {
				return token
			}
			key := strings.TrimSpace(match[1])
			if replacement, ok := overrides[key]; ok {
				return replacement
			}
			return token
		})
	case []any:
		resolved := make([]any, len(typed))
		for i := range typed {
			resolved[i] = replaceRuntimeEnvTemplates(typed[i], overrides)
		}
		return resolved
	case map[string]any:
		resolved := make(map[string]any, len(typed))
		for key, item := range typed {
			resolved[key] = replaceRuntimeEnvTemplates(item, overrides)
		}
		return resolved
	default:
		return value
	}
}

func cloneRuntimeSettings(overrides *RuntimeSettingsOverride) *RuntimeSettingsOverride {
	if overrides == nil {
		return nil
	}
	clone := *overrides
	if overrides.Iterations != nil {
		iterations := *overrides.Iterations
		clone.Iterations = &iterations
	}
	clone.Pacing = clonePacingConfig(overrides.Pacing)
	if overrides.ThinkTime != nil {
		thinkTime := *overrides.ThinkTime
		clone.ThinkTime = &thinkTime
	}
	clone.ErrorHandling = cloneErrorHandlingConfig(overrides.ErrorHandling)
	clone.TransactionSLA = cloneViaJSON(overrides.TransactionSLA)
	clone.Results = cloneViaJSON(overrides.Results)
	clone.Log = cloneLogConfig(overrides.Log)
	clone.RunLogic = cloneRunLogicConfig(overrides.RunLogic)
	clone.WebSocket = cloneViaJSON(overrides.WebSocket)
	clone.HTTP = cloneViaJSON(overrides.HTTP)
	clone.WebRuntime = cloneViaJSON(overrides.WebRuntime)
	clone.SOAP = cloneViaJSON(overrides.SOAP)
	clone.BrowserConfig = cloneViaJSON(overrides.BrowserConfig)
	clone.BrowserEmulation = cloneViaJSON(overrides.BrowserEmulation)
	clone.JavaVuser = cloneViaJSON(overrides.JavaVuser)
	cloneRuntimeProtocolSections(&clone, overrides)
	if overrides.Browser != nil {
		browser := *overrides.Browser
		if overrides.Browser.Headless != nil {
			headless := *overrides.Browser.Headless
			browser.Headless = &headless
		}
		if overrides.Browser.TouchMode != nil {
			touchMode := *overrides.Browser.TouchMode
			browser.TouchMode = &touchMode
		}
		clone.Browser = &browser
	}
	if len(overrides.Env) > 0 {
		clone.Env = make(map[string]string, len(overrides.Env))
		for key, value := range overrides.Env {
			clone.Env[key] = value
		}
	}
	if len(overrides.RedactionRules) > 0 {
		clone.RedactionRules = make([]engine.RedactionRule, len(overrides.RedactionRules))
		copy(clone.RedactionRules, overrides.RedactionRules)
	}
	if len(overrides.OverrideFields) > 0 {
		clone.OverrideFields = append([]string(nil), overrides.OverrideFields...)
	}
	return &clone
}

// mergeWebRuntime overlays the non-zero fields of override onto a deep copy of
// base, returning the combined web-runtime config. Unlike a whole-section replace,
// this lets a runtime override that only sets e.g. source_ips (IP spoofing) reach
// the engine without wiping unrelated script settings such as network_simulation or
// content_checks. Each override section wins as a unit when it carries any value.
func mergeWebRuntime(base dsl.WebRuntimeConfig, override dsl.WebRuntimeConfig) dsl.WebRuntimeConfig {
	merged := base
	if clone := cloneViaJSON(&base); clone != nil {
		merged = *clone
	}
	// Copy the override side too, so the merged config never shares a map,
	// slice or pointer with the override row it was built from.
	if clone := cloneViaJSON(&override); clone != nil {
		override = *clone
	}
	if len(override.AdditionalAttributes) > 0 {
		merged.AdditionalAttributes = override.AdditionalAttributes
	}
	if override.DownloadFilters.Mode != "" || len(override.DownloadFilters.Hosts) > 0 {
		merged.DownloadFilters = override.DownloadFilters
	}
	if len(override.ContentChecks) > 0 {
		merged.ContentChecks = override.ContentChecks
	}
	if override.NetworkSimulation != (dsl.NetworkSimulationConfig{}) {
		merged.NetworkSimulation = override.NetworkSimulation
	}
	if override.Streaming != (dsl.StreamingConfig{}) {
		merged.Streaming = override.Streaming
	}
	if override.DataFormatting.AutoDetect || len(override.DataFormatting.Chain) > 0 {
		merged.DataFormatting = override.DataFormatting
	}
	if len(override.SourceIPs) > 0 {
		merged.SourceIPs = override.SourceIPs
	}
	if len(override.NetworkProfiles) > 0 {
		merged.NetworkProfiles = override.NetworkProfiles
	}
	return merged
}

// cloneViaJSON deep-copies a config section through JSON — the simplest safe deep
// clone for the nested maps/slices in the larger override sections (HTTP default
// headers, web-runtime profile mix, browser viewport, etc.). Returns nil for nil.
func cloneViaJSON[T any](v *T) *T {
	if v == nil {
		return nil
	}
	data, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	var out T
	if err := json.Unmarshal(data, &out); err != nil {
		return nil
	}
	return &out
}

// cloneLogConfig deep-copies a log override section (including ExtendedOptions).
func cloneLogConfig(c *dsl.LogConfig) *dsl.LogConfig {
	if c == nil {
		return nil
	}
	clone := *c
	if len(c.ExtendedOptions) > 0 {
		clone.ExtendedOptions = append([]string(nil), c.ExtendedOptions...)
	}
	// `clone := *c` copies the pointer, not the bool, so every clone would alias
	// one *bool and a later edit at any layer would leak across all of them.
	// Re-point it, the same way the group merge does for Browser.Headless.
	if c.RedactRunEvidence != nil {
		redact := *c.RedactRunEvidence
		clone.RedactRunEvidence = &redact
	}
	return &clone
}

// replaceLogSection applies a whole log section over the layer below it. The
// section replaces the lower layer field for field (v1 whole-section
// semantics), with one exception: redact_run_evidence is tri-state, and a
// section that leaves it nil has not stated it. The lower layer's value is
// kept, so a row written to raise the log level cannot silently turn off the
// run-evidence redaction the script (or scenario) asked for; only an explicit
// false turns it off. continue_on_error follows the same nil-is-silence rule.
func replaceLogSection(lower dsl.LogConfig, section *dsl.LogConfig) dsl.LogConfig {
	replaced := *cloneLogConfig(section)
	if replaced.RedactRunEvidence == nil && lower.RedactRunEvidence != nil {
		redact := *lower.RedactRunEvidence
		replaced.RedactRunEvidence = &redact
	}
	return replaced
}

// applyLogPreservingConfigOverrideField is applyConfigOverrideField with the
// whole-section `log` path routed through replaceLogSection. A listed leaf
// (log.redact_run_evidence) still copies exactly what the row holds.
func applyLogPreservingConfigOverrideField(dstCfg, srcCfg *dsl.ScriptConfig, canonicalPath string) error {
	if canonicalPath == "log" {
		dstCfg.Log = replaceLogSection(dstCfg.Log, &srcCfg.Log)
		return nil
	}
	return applyConfigOverrideField(dstCfg, srcCfg, canonicalPath)
}

// cloneRunLogicConfig deep-copies a run-logic override section (including ActionSequence).
func cloneRunLogicConfig(c *dsl.RunLogicConfig) *dsl.RunLogicConfig {
	if c == nil {
		return nil
	}
	clone := *c
	if len(c.ActionSequence) > 0 {
		clone.ActionSequence = append([]string(nil), c.ActionSequence...)
	}
	// Blocks nest through child pointers, so copy them through JSON.
	if len(c.Blocks) > 0 {
		if blocks := cloneViaJSON(&c.Blocks); blocks != nil {
			clone.Blocks = *blocks
		}
	}
	return &clone
}

// clonePacingConfig deep-copies a pacing section (seed, rate stages and
// their end rates, quota).
func clonePacingConfig(c *dsl.PacingConfig) *dsl.PacingConfig {
	if c == nil {
		return nil
	}
	clone := *c
	if c.Seed != nil {
		seed := *c.Seed
		clone.Seed = &seed
	}
	if c.RateStages != nil {
		clone.RateStages = make([]dsl.PacingRateStage, len(c.RateStages))
		copy(clone.RateStages, c.RateStages)
		for i := range clone.RateStages {
			if end := c.RateStages[i].EndTPS; end != nil {
				endTPS := *end
				clone.RateStages[i].EndTPS = &endTPS
			}
		}
	}
	if c.Quota != nil {
		quota := *c.Quota
		clone.Quota = &quota
	}
	return &clone
}

// cloneErrorHandlingConfig deep-copies an error-handling section (its *bool
// flags and the retry_on filter).
func cloneErrorHandlingConfig(c *dsl.ErrorHandlingConfig) *dsl.ErrorHandlingConfig {
	if c == nil {
		return nil
	}
	clone := *c
	if c.FailTransactionOnErrorMessage != nil {
		fail := *c.FailTransactionOnErrorMessage
		clone.FailTransactionOnErrorMessage = &fail
	}
	if c.ContinueOnError != nil {
		continueOnError := *c.ContinueOnError
		clone.ContinueOnError = &continueOnError
	}
	if c.RetryOn != nil {
		clone.RetryOn = append(make([]string, 0, len(c.RetryOn)), c.RetryOn...)
	}
	return &clone
}

// applyJavaVuserRuntimeOverride field-merges a scenario-level Java Env override
// onto the script's Java Vuser config with non-empty/non-nil-wins semantics
// (mirroring the importer's mergeJavaVuserVMSettings): an override that only
// sets one field must not wipe imported values such as the classpath. Operator
// fields (enablement, runner command, harness, work dir, capacity) have no
// override counterpart and are untouched.
func applyJavaVuserRuntimeOverride(dst *dsl.JavaVuserConfig, src *RuntimeJavaVuserOverride) {
	if dst == nil || src == nil {
		return
	}
	if src.JDKSelection != "" {
		dst.JDKSelection = src.JDKSelection
	}
	if src.JDKHome != "" {
		dst.JDKHome = src.JDKHome
	}
	if len(src.AdditionalVMParameters) > 0 {
		dst.AdditionalVMParameters = append([]string(nil), src.AdditionalVMParameters...)
	}
	if len(src.Classpath) > 0 {
		dst.Classpath = append([]string(nil), src.Classpath...)
	}
	if src.UseXBootClasspath != nil {
		useXBoot := *src.UseXBootClasspath
		dst.UseXBootClasspath = &useXBoot
	}
	if src.DedicatedClassLoader != nil {
		dedicated := *src.DedicatedClassLoader
		dst.DedicatedClassLoader = &dedicated
	}
	if src.SkipParameterEvaluation != nil {
		skip := *src.SkipParameterEvaluation
		dst.SkipParameterEvaluation = &skip
	}
	if src.JVMSharing != "" {
		dst.JVMSharing = src.JVMSharing
		if !dsl.JavaVuserSharesJVMs(src.JVMSharing) {
			dst.VUsersPerJVM = 0
		}
	}
	if src.VUsersPerJVM != 0 {
		dst.VUsersPerJVM = src.VUsersPerJVM
	}
	if src.StartupTimeoutMs != 0 {
		dst.StartupTimeoutMs = src.StartupTimeoutMs
	}
	if src.ActionTimeoutMs != 0 {
		dst.ActionTimeoutMs = src.ActionTimeoutMs
	}
	if src.ParamLeftBrace != "" {
		dst.ParamLeftBrace = src.ParamLeftBrace
	}
	if src.ParamRightBrace != "" {
		dst.ParamRightBrace = src.ParamRightBrace
	}
}

// mergeJavaVuserRuntimeOverride combines root- and group-level Java Env
// overrides at field granularity (group wins where specified), mirroring the
// Browser partial-merge precedent above.
func mergeJavaVuserRuntimeOverride(base *RuntimeJavaVuserOverride, group *RuntimeJavaVuserOverride) *RuntimeJavaVuserOverride {
	if base == nil {
		return cloneViaJSON(group)
	}
	merged := cloneViaJSON(base)
	if group == nil || merged == nil {
		return merged
	}
	if group.JDKSelection != "" {
		merged.JDKSelection = group.JDKSelection
	}
	if group.JDKHome != "" {
		merged.JDKHome = group.JDKHome
	}
	if len(group.AdditionalVMParameters) > 0 {
		merged.AdditionalVMParameters = append([]string(nil), group.AdditionalVMParameters...)
	}
	if len(group.Classpath) > 0 {
		merged.Classpath = append([]string(nil), group.Classpath...)
	}
	if group.UseXBootClasspath != nil {
		useXBoot := *group.UseXBootClasspath
		merged.UseXBootClasspath = &useXBoot
	}
	if group.DedicatedClassLoader != nil {
		dedicated := *group.DedicatedClassLoader
		merged.DedicatedClassLoader = &dedicated
	}
	if group.SkipParameterEvaluation != nil {
		skip := *group.SkipParameterEvaluation
		merged.SkipParameterEvaluation = &skip
	}
	if group.JVMSharing != "" {
		merged.JVMSharing = group.JVMSharing
		if !dsl.JavaVuserSharesJVMs(group.JVMSharing) {
			merged.VUsersPerJVM = 0
		}
	}
	if group.VUsersPerJVM != 0 {
		merged.VUsersPerJVM = group.VUsersPerJVM
	}
	if group.StartupTimeoutMs != 0 {
		merged.StartupTimeoutMs = group.StartupTimeoutMs
	}
	if group.ActionTimeoutMs != 0 {
		merged.ActionTimeoutMs = group.ActionTimeoutMs
	}
	if group.ParamLeftBrace != "" {
		merged.ParamLeftBrace = group.ParamLeftBrace
	}
	if group.ParamRightBrace != "" {
		merged.ParamRightBrace = group.ParamRightBrace
	}
	return merged
}

func mergeRuntimeSettings(base *RuntimeSettingsOverride, group *RuntimeSettingsOverride) *RuntimeSettingsOverride {
	if base == nil && group == nil {
		return nil
	}
	if (base != nil && len(base.OverrideFields) > 0) || (group != nil && len(group.OverrideFields) > 0) {
		return mergeRuntimeSettingsPartial(base, group)
	}
	if base == nil {
		return cloneRuntimeSettings(group)
	}
	merged := cloneRuntimeSettings(base)
	if group == nil {
		return merged
	}
	if merged == nil {
		merged = &RuntimeSettingsOverride{}
	}
	if group.Iterations != nil {
		iterations := *group.Iterations
		if group.RunLogic == nil && merged.RunLogic != nil {
			merged.RunLogic = cloneRunLogicConfig(merged.RunLogic)
			merged.RunLogic.Iterations = iterations
			merged.Iterations = nil
		} else {
			merged.Iterations = &iterations
		}
	}
	if group.Pacing != nil {
		merged.Pacing = clonePacingConfig(group.Pacing)
	}
	if group.ThinkTime != nil {
		thinkTime := *group.ThinkTime
		merged.ThinkTime = &thinkTime
	}
	if group.ErrorHandling != nil {
		merged.ErrorHandling = cloneErrorHandlingConfig(group.ErrorHandling)
	}
	if group.Log != nil {
		var inherited dsl.LogConfig
		if merged.Log != nil {
			inherited = *merged.Log
		}
		replaced := replaceLogSection(inherited, group.Log)
		merged.Log = &replaced
	}
	if group.RunLogic != nil {
		merged.RunLogic = cloneRunLogicConfig(group.RunLogic)
	}
	if group.HTTP != nil {
		merged.HTTP = cloneViaJSON(group.HTTP)
	}
	if group.SOAP != nil {
		merged.SOAP = cloneViaJSON(group.SOAP)
	}
	if group.Results != nil {
		merged.Results = cloneViaJSON(group.Results)
	}
	if group.TransactionSLA != nil {
		merged.TransactionSLA = cloneViaJSON(group.TransactionSLA)
	}
	if group.WebSocket != nil {
		merged.WebSocket = cloneViaJSON(group.WebSocket)
	}
	if group.WebRuntime != nil {
		if merged.WebRuntime != nil {
			combined := mergeWebRuntime(*merged.WebRuntime, *group.WebRuntime)
			merged.WebRuntime = &combined
		} else {
			merged.WebRuntime = cloneViaJSON(group.WebRuntime)
		}
	}
	if group.BrowserConfig != nil {
		merged.BrowserConfig = cloneViaJSON(group.BrowserConfig)
	}
	if group.BrowserEmulation != nil {
		merged.BrowserEmulation = cloneViaJSON(group.BrowserEmulation)
	}
	mergeRuntimeProtocolSections(merged, group)
	if group.Browser != nil {
		if group.BrowserConfig == nil && merged.BrowserConfig != nil {
			merged.BrowserConfig = cloneViaJSON(merged.BrowserConfig)
			if group.Browser.Headless != nil {
				headless := *group.Browser.Headless
				merged.BrowserConfig.Headless = &headless
			}
			if group.Browser.DeviceProfile != "" {
				merged.BrowserConfig.DeviceProfile = group.Browser.DeviceProfile
			}
			if group.Browser.TouchMode != nil {
				touchMode := *group.Browser.TouchMode
				merged.BrowserConfig.TouchMode = &touchMode
			}
			if group.Browser.Orientation != "" {
				merged.BrowserConfig.Orientation = group.Browser.Orientation
			}
			merged.Browser = nil
		} else {
			browser := RuntimeBrowserOverride{}
			if merged.Browser != nil {
				browser = *merged.Browser
				if merged.Browser.Headless != nil {
					headless := *merged.Browser.Headless
					browser.Headless = &headless
				}
				if merged.Browser.TouchMode != nil {
					touchMode := *merged.Browser.TouchMode
					browser.TouchMode = &touchMode
				}
			}
			if group.Browser.Headless != nil {
				headless := *group.Browser.Headless
				browser.Headless = &headless
			}
			if group.Browser.DeviceProfile != "" {
				browser.DeviceProfile = group.Browser.DeviceProfile
			}
			if group.Browser.TouchMode != nil {
				touchMode := *group.Browser.TouchMode
				browser.TouchMode = &touchMode
			}
			if group.Browser.Orientation != "" {
				browser.Orientation = group.Browser.Orientation
			}
			merged.Browser = &browser
		}
	}
	if group.LogLevel != "" {
		if group.Log == nil && merged.Log != nil {
			merged.Log = cloneLogConfig(merged.Log)
			merged.Log.Level = group.LogLevel
			merged.LogLevel = ""
		} else {
			merged.LogLevel = group.LogLevel
		}
	}
	if group.AutoTransactions != "" {
		if group.RunLogic == nil && merged.RunLogic != nil {
			merged.RunLogic = cloneRunLogicConfig(merged.RunLogic)
			merged.RunLogic.AutoTransactions = group.AutoTransactions
			merged.AutoTransactions = ""
		} else {
			merged.AutoTransactions = group.AutoTransactions
		}
	}
	if group.JavaVuser != nil {
		merged.JavaVuser = mergeJavaVuserRuntimeOverride(merged.JavaVuser, group.JavaVuser)
	}
	if group.BaseURL != "" {
		merged.BaseURL = group.BaseURL
	}
	if len(group.Env) > 0 {
		if merged.Env == nil {
			merged.Env = make(map[string]string, len(group.Env))
		}
		for key, value := range group.Env {
			merged.Env[key] = value
		}
	}
	if len(group.RedactionRules) > 0 {
		merged.RedactionRules = make([]engine.RedactionRule, len(group.RedactionRules))
		copy(merged.RedactionRules, group.RedactionRules)
	}
	return merged
}

var allowedScriptConfigOverrideSections = map[string]bool{
	"base_url":          true,
	"results":           true,
	"websocket":         true,
	"pacing":            true,
	"think_time":        true,
	"error_handling":    true,
	"transaction_sla":   true,
	"log":               true,
	"run_logic":         true,
	"http":              true,
	"web_runtime":       true,
	"soap":              true,
	"browser":           true,
	"browser_emulation": true,
	// Native protocol sections (runtimeProtocolOverrideSections).
	"kafka":     true,
	"jms":       true,
	"eventhubs": true,
	"grpc":      true,
	"database":  true,
	"network":   true,
	"appium":    true,
	"java_http": true,
}

// maxRuntimeOverrideFields bounds the override_fields list one request may
// send for one row. The dashboard lists one path per edited leaf (plus one
// per env key), far below this; the bound keeps a crafted list from turning
// every later merge and apply of the row into seconds of work.
const maxRuntimeOverrideFields = 1000

// validateRuntimeOverrideFieldCount refuses a request row whose
// override_fields exceeds maxRuntimeOverrideFields. It is enforced where a
// client sends a row (scenario saves, run creation, plan writes, replay and
// debug starts, Command Center edits), never on a row the controller merged
// from several layers or read back from storage.
func validateRuntimeOverrideFieldCount(o *RuntimeSettingsOverride) error {
	if o == nil || len(o.OverrideFields) <= maxRuntimeOverrideFields {
		return nil
	}
	return fmt.Errorf("override_fields lists %d paths; at most %d are allowed per row", len(o.OverrideFields), maxRuntimeOverrideFields)
}

// validateCreateTestRuntimeOverrideFieldCounts bounds the run root and group
// rows a run creation request carries, before they are layered over the
// scenario's rows.
func validateCreateTestRuntimeOverrideFieldCounts(req CreateTestRequest) error {
	if err := validateRuntimeOverrideFieldCount(req.RuntimeSettings); err != nil {
		return fmt.Errorf("run runtime_settings: %w", err)
	}
	for index, group := range req.Groups {
		if err := validateRuntimeOverrideFieldCount(group.RuntimeSettings); err != nil {
			return fmt.Errorf("group[%d] runtime_settings: %w", index, err)
		}
	}
	return nil
}

func normalizeRuntimeOverrideFields(fields []string) ([]string, error) {
	if len(fields) == 0 {
		return nil, nil
	}
	out := make([]string, 0, len(fields))
	seen := make(map[string]bool, len(fields))
	for _, raw := range fields {
		canonical, err := normalizeOneRuntimeOverrideField(raw)
		if err != nil {
			return nil, err
		}
		if !seen[canonical] {
			seen[canonical] = true
			out = append(out, canonical)
		}
	}
	return out, nil
}

func normalizeOneRuntimeOverrideField(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", fmt.Errorf("override_fields cannot contain empty field paths")
	}
	if strings.HasPrefix(strings.ToLower(trimmed), "config.") {
		trimmed = strings.TrimSpace(trimmed[len("config."):])
		if trimmed == "" {
			return "", fmt.Errorf("unknown runtime override field %q", raw)
		}
	}
	lower := strings.ToLower(trimmed)
	switch lower {
	case "iterations":
		return "run_logic.iterations", nil
	case "log_level":
		return "log.level", nil
	case "auto_transactions":
		return "run_logic.auto_transactions", nil
	case "browser_config":
		return "browser", nil
	case "env", "redaction_rules":
		return lower, nil
	}
	if strings.HasPrefix(lower, "browser_config.") {
		trimmed = "browser." + trimmed[len("browser_config."):]
		lower = strings.ToLower(trimmed)
	}
	if strings.HasPrefix(lower, "env.") {
		key := strings.TrimSpace(trimmed[len("env."):])
		if key == "" {
			return "", fmt.Errorf("unknown runtime override field %q", raw)
		}
		return "env." + key, nil
	}
	if lower == "java_vuser" {
		return "java_vuser", nil
	}
	if strings.HasPrefix(lower, "java_vuser.") {
		sub := strings.TrimSpace(lower[len("java_vuser."):])
		if sub == "" || strings.Contains(sub, ".") {
			return "", fmt.Errorf("unknown runtime override field %q", raw)
		}
		if _, ok := findStructFieldByJSONTag(reflect.TypeOf(RuntimeJavaVuserOverride{}), sub); !ok {
			return "", fmt.Errorf("unknown runtime override field %q", raw)
		}
		return "java_vuser." + sub, nil
	}
	segments := strings.Split(trimmed, ".")
	firstSeg := strings.ToLower(strings.TrimSpace(segments[0]))
	if !allowedScriptConfigOverrideSections[firstSeg] {
		return "", fmt.Errorf("unknown runtime override field %q", raw)
	}
	canonicalSegments := make([]string, 0, len(segments))
	currentType := reflect.TypeOf(dsl.ScriptConfig{})
	for i := 0; i < len(segments); i++ {
		seg := strings.TrimSpace(segments[i])
		if seg == "" {
			return "", fmt.Errorf("unknown runtime override field %q", raw)
		}
		for currentType.Kind() == reflect.Pointer {
			currentType = currentType.Elem()
		}
		if currentType.Kind() != reflect.Struct {
			return "", fmt.Errorf("unknown runtime override field %q", raw)
		}
		field, ok := findStructFieldByJSONTag(currentType, strings.ToLower(seg))
		if !ok {
			return "", fmt.Errorf("unknown runtime override field %q", raw)
		}
		tagName := jsonTagName(field)
		canonicalSegments = append(canonicalSegments, tagName)
		fieldType := field.Type
		for fieldType.Kind() == reflect.Pointer {
			fieldType = fieldType.Elem()
		}
		if i == len(segments)-1 {
			break
		}
		if fieldType.Kind() == reflect.Map {
			mapKey := strings.TrimSpace(strings.Join(segments[i+1:], "."))
			if mapKey == "" {
				return "", fmt.Errorf("unknown runtime override field %q", raw)
			}
			canonicalSegments = append(canonicalSegments, mapKey)
			break
		}
		if fieldType.Kind() != reflect.Struct {
			return "", fmt.Errorf("unknown runtime override field %q", raw)
		}
		currentType = fieldType
	}
	return strings.Join(canonicalSegments, "."), nil
}

func findStructFieldByJSONTag(structType reflect.Type, tag string) (reflect.StructField, bool) {
	for i := 0; i < structType.NumField(); i++ {
		field := structType.Field(i)
		if field.PkgPath != "" {
			continue
		}
		if jsonTagName(field) == tag {
			return field, true
		}
	}
	return reflect.StructField{}, false
}

func jsonTagName(field reflect.StructField) string {
	raw := field.Tag.Get("json")
	if raw == "" || raw == "-" {
		return ""
	}
	return strings.Split(raw, ",")[0]
}

func overrideFieldTopSection(canonicalPath string) string {
	if idx := strings.IndexByte(canonicalPath, '.'); idx > 0 {
		return canonicalPath[:idx]
	}
	return canonicalPath
}

func isCompactBrowserOverridePath(path string) bool {
	switch path {
	case "browser.headless", "browser.device_profile", "browser.touch_mode", "browser.orientation":
		return true
	default:
		return false
	}
}

func compactBrowserOverridePathsFromOverride(o *RuntimeSettingsOverride) []string {
	if o == nil {
		return nil
	}
	var b *RuntimeBrowserOverride
	if o.Browser != nil {
		b = o.Browser
	} else if o.BrowserConfig != nil {
		b = &RuntimeBrowserOverride{
			Headless:      o.BrowserConfig.Headless,
			DeviceProfile: o.BrowserConfig.DeviceProfile,
			TouchMode:     o.BrowserConfig.TouchMode,
			Orientation:   o.BrowserConfig.Orientation,
		}
	}
	if b == nil {
		return nil
	}
	var paths []string
	if b.Headless != nil {
		paths = append(paths, "browser.headless")
	}
	if b.DeviceProfile != "" {
		paths = append(paths, "browser.device_profile")
	}
	if b.TouchMode != nil {
		paths = append(paths, "browser.touch_mode")
	}
	if b.Orientation != "" {
		paths = append(paths, "browser.orientation")
	}
	return paths
}

// expandWholeRuntimeOverridePaths rewrites the two whole-section paths whose
// row value is not the section itself into the leaves that value carries:
//   - browser names the full browser section (browser_config). A row that sends
//     only the compact browser block lists the leaves that block sets, so the
//     compact fields apply and the rest of the script's browser section stays.
//   - java_vuser overlays only the leaves its section sets (all leaves when the
//     section is absent, which clears them), so it lists exactly those leaves.
//     Leaf paths then merge leaf over leaf with another layer, keeping a leaf
//     clear that a whole java_vuser path would swallow.
func expandWholeRuntimeOverridePaths(fields []string, o *RuntimeSettingsOverride) []string {
	if o == nil {
		return fields
	}
	expandBrowser := slices.Contains(fields, "browser") && o.BrowserConfig == nil && o.Browser != nil
	expandJava := slices.Contains(fields, "java_vuser")
	if !expandBrowser && !expandJava {
		return fields
	}
	out := make([]string, 0, len(fields))
	seen := make(map[string]struct{}, len(fields))
	add := func(path string) {
		if _, ok := seen[path]; !ok {
			seen[path] = struct{}{}
			out = append(out, path)
		}
	}
	for _, path := range fields {
		switch {
		case path == "browser" && expandBrowser:
			for _, leaf := range compactBrowserOverridePathsFromOverride(o) {
				add(leaf)
			}
		case path == "java_vuser":
			if o.JavaVuser == nil {
				for _, name := range javaVuserOverrideFieldNames {
					add("java_vuser." + name)
				}
			} else {
				for _, leaf := range javaVuserSetLeafPaths(o.JavaVuser) {
					add(leaf)
				}
			}
		default:
			add(path)
		}
	}
	return out
}

// runtimeOverridePathIsMapKey reports whether a canonical override path names
// one key of a map (env.KEY, kafka.properties.KEY). A map key is opaque: it may
// contain dots, so a key path covers only itself, never a longer key that
// happens to start with it.
func runtimeOverridePathIsMapKey(path string) bool {
	if strings.HasPrefix(path, "env.") {
		return true
	}
	if path == "env" || path == "redaction_rules" || path == "java_vuser" || strings.HasPrefix(path, "java_vuser.") {
		return false
	}
	segments := strings.Split(path, ".")
	current := reflect.TypeOf(dsl.ScriptConfig{})
	for i, seg := range segments {
		for current.Kind() == reflect.Pointer {
			current = current.Elem()
		}
		if current.Kind() != reflect.Struct {
			return false
		}
		field, ok := findStructFieldByJSONTag(current, seg)
		if !ok {
			return false
		}
		fieldType := field.Type
		for fieldType.Kind() == reflect.Pointer {
			fieldType = fieldType.Elem()
		}
		if fieldType.Kind() == reflect.Map {
			return i < len(segments)-1
		}
		current = fieldType
	}
	return false
}

// runtimeOverridePathCovers reports whether listing ancestor overrides path:
// the same path, or a path under a section, struct or map that ancestor names.
// Matching is by whole segments, and a map key covers only itself.
func runtimeOverridePathCovers(ancestor, path string) bool {
	if ancestor == path {
		return true
	}
	return strings.HasPrefix(path, ancestor+".") && !runtimeOverridePathIsMapKey(ancestor)
}

func appendImplicitCompactOverrideFields(fields []string, o *RuntimeSettingsOverride) []string {
	if o == nil {
		return fields
	}
	// Only the compact iterations alias implies its path. An unlisted
	// run_logic.iterations inside a run_logic section is not applied: with
	// override_fields only the listed paths replace the script's values.
	if o.Iterations != nil &&
		!slices.Contains(fields, "run_logic") && !slices.Contains(fields, "run_logic.iterations") {
		fields = append(fields, "run_logic.iterations")
	}
	if o.LogLevel != "" && !slices.Contains(fields, "log") && !slices.Contains(fields, "log.level") {
		fields = append(fields, "log.level")
	}
	if o.AutoTransactions != "" && !slices.Contains(fields, "run_logic") && !slices.Contains(fields, "run_logic.auto_transactions") {
		fields = append(fields, "run_logic.auto_transactions")
	}
	if o.Browser != nil && !slices.Contains(fields, "browser") {
		for _, bp := range compactBrowserOverridePathsFromOverride(o) {
			if !slices.Contains(fields, bp) {
				fields = append(fields, bp)
			}
		}
	}
	return fields
}

// requireListedRuntimeOverrideEnvValues rejects an override that lists
// env.KEY in override_fields without an env entry for KEY. A listed env key
// replaces the {{env.KEY}} template, so an absent entry would blank it
// silently; an explicit empty string remains a valid value. Env names are
// case-sensitive, so the lookup is exact.
func requireListedRuntimeOverrideEnvValues(normalizedFields []string, env map[string]string) error {
	for _, path := range normalizedFields {
		if !strings.HasPrefix(path, "env.") {
			continue
		}
		key := strings.TrimPrefix(path, "env.")
		if _, ok := env[key]; ok {
			continue
		}
		return fmt.Errorf("override_fields lists %q but env has no %q entry; send the value (an empty string clears it)", path, key)
	}
	return nil
}

func applyRuntimeOverridesPartial(script *dsl.Script, overrides *RuntimeSettingsOverride) error {
	normalized, err := normalizeRuntimeOverrideFields(overrides.OverrideFields)
	if err != nil {
		return err
	}
	normalized = expandWholeRuntimeOverridePaths(normalized, overrides)
	normalized = appendImplicitCompactOverrideFields(normalized, overrides)
	if clonedCfg := cloneViaJSON(&script.Config); clonedCfg != nil {
		script.Config = *clonedCfg
	}
	hasEnvAll := false
	var envKeys []string
	for _, path := range normalized {
		if path == "env" {
			hasEnvAll = true
		} else if strings.HasPrefix(path, "env.") {
			envKeys = append(envKeys, strings.TrimPrefix(path, "env."))
		}
	}
	if hasEnvAll || (len(envKeys) == 0 && len(overrides.Env) > 0) {
		if len(overrides.Env) > 0 {
			overridden, err := applyRuntimeEnvOverrides(script, overrides.Env)
			if err != nil {
				return err
			}
			*script = *overridden
		}
	} else if len(envKeys) > 0 {
		filteredEnv := make(map[string]string, len(envKeys))
		for _, k := range envKeys {
			filteredEnv[k] = overrides.Env[k]
		}
		overridden, err := applyRuntimeEnvOverrides(script, filteredEnv)
		if err != nil {
			return err
		}
		*script = *overridden
	}

	srcCfg := overrideToScriptConfig(overrides)
	scriptApp := namedDeviceApp(script.Config.Appium)
	for _, path := range normalized {
		if path == "env" || strings.HasPrefix(path, "env.") || path == "redaction_rules" {
			continue
		}
		if path == "java_vuser" || strings.HasPrefix(path, "java_vuser.") {
			if (path == "java_vuser" || path == "java_vuser.additional_vm_parameters") &&
				overrides.JavaVuser != nil && len(overrides.JavaVuser.AdditionalVMParameters) > 0 {
				overrideProbe := &dsl.Script{}
				overrideProbe.Config.JavaVuser.AdditionalVMParameters =
					append([]string(nil), overrides.JavaVuser.AdditionalVMParameters...)
				if err := validateJavaVMParameterDisclosureSafety(overrideProbe); err != nil {
					return err
				}
			}
			if err := applyJavaVuserOverrideField(&script.Config.JavaVuser, overrides.JavaVuser, path); err != nil {
				return err
			}
			continue
		}
		if strings.HasPrefix(path, "transaction_sla.transactions.") {
			applyTransactionSLAPathOverride(&script.Config, &srcCfg, path)
			continue
		}
		if err := applyLogPreservingConfigOverrideField(&script.Config, &srcCfg, path); err != nil {
			return err
		}
		reconcileDefaultHeaderOverride(&script.Config.HTTP, &srcCfg.HTTP, path)
		if path == "transaction_sla" || path == "transaction_sla.transactions" {
			reconcileTransactionSLACase(&script.Config.TransactionSLA, script)
		}
	}
	syncHTTPCacheOverrideToSimulateCache(&script.Config, &srcCfg, normalized)
	// Setting one half of a credential pair replaces the credential source,
	// so the script's other half cannot outrank it at run time.
	clearShadowedRuntimeCredentialSources(&script.Config, normalized, &srcCfg)
	clearReplacedDeviceApp(&script.Config.Appium, scriptApp, normalized, srcCfg.Appium.App)
	return nil
}

// reconcileDefaultHeaderOverride makes a partial header or user-agent override
// win over the script's own copies of that header. The ordered
// default_header_list shadows same-named default_headers map entries at run
// time, and header names are case-insensitive, so setting only the exact map
// key would leave the script's value on the wire (or create an ambiguous
// case-variant map). Only the partial path calls this; v1 whole-section rows
// replace the http section outright.
func reconcileDefaultHeaderOverride(dst, src *dsl.HTTPConfig, path string) {
	switch {
	case path == "http.default_headers":
		// Case-variant keys of one header in the override are ambiguous:
		// they are all kept, beside no script copy, so script validation
		// refuses the collision rather than one key deleting the other.
		variants := map[string][]string{}
		for name := range src.DefaultHeaders {
			lower := strings.ToLower(strings.TrimSpace(name))
			variants[lower] = append(variants[lower], name)
		}
		for name, value := range src.DefaultHeaders {
			if names := variants[strings.ToLower(strings.TrimSpace(name))]; len(names) > 1 {
				removeDefaultHeaderCopies(dst, strings.TrimSpace(name), "")
				if dst.DefaultHeaders == nil {
					dst.DefaultHeaders = map[string]string{}
				}
				for _, variant := range names {
					dst.DefaultHeaders[variant] = src.DefaultHeaders[variant]
				}
				continue
			}
			setDefaultHeaderOverride(dst, name, value, true)
		}
	case strings.HasPrefix(path, "http.default_headers."):
		name := strings.TrimPrefix(path, "http.default_headers.")
		value, present := src.DefaultHeaders[name]
		setDefaultHeaderOverride(dst, name, value, present)
	case path == "http.user_agent":
		if strings.TrimSpace(src.UserAgent) != "" {
			// The typed user agent only fills User-Agent when no default
			// header carries it, so the override must clear those copies.
			removeDefaultHeaderCopies(dst, "User-Agent", "")
		}
	}
}

// setDefaultHeaderOverride applies one overridden default header. With a
// value it rewrites the first same-named ordered-list entry in place (keeping
// the authored order) or, when the list does not carry it, keeps only the
// exact map key; without a value it removes the header from both forms.
func setDefaultHeaderOverride(dst *dsl.HTTPConfig, name, value string, present bool) {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return
	}
	if !present {
		removeDefaultHeaderCopies(dst, trimmed, "")
		return
	}
	rewritten := false
	list := dst.DefaultHeaderList[:0:0]
	for _, entry := range dst.DefaultHeaderList {
		if !strings.EqualFold(strings.TrimSpace(entry.Name), trimmed) {
			list = append(list, entry)
			continue
		}
		if rewritten {
			continue
		}
		rewritten = true
		list = append(list, dsl.HeaderEntry{Name: entry.Name, Value: value})
	}
	if rewritten {
		dst.DefaultHeaderList = list
		removeDefaultHeaderMapCopies(dst, trimmed, "")
		return
	}
	removeDefaultHeaderMapCopies(dst, trimmed, name)
}

func removeDefaultHeaderCopies(dst *dsl.HTTPConfig, name, keepMapKey string) {
	if len(dst.DefaultHeaderList) > 0 {
		list := dst.DefaultHeaderList[:0:0]
		for _, entry := range dst.DefaultHeaderList {
			if !strings.EqualFold(strings.TrimSpace(entry.Name), name) {
				list = append(list, entry)
			}
		}
		if len(list) == 0 {
			list = nil
		}
		dst.DefaultHeaderList = list
	}
	removeDefaultHeaderMapCopies(dst, name, keepMapKey)
}

// removeDefaultHeaderMapCopies deletes every default_headers key equal to name
// case-insensitively except keepMapKey (the exact key an override just set).
func removeDefaultHeaderMapCopies(dst *dsl.HTTPConfig, name, keepMapKey string) {
	for key := range dst.DefaultHeaders {
		if key == keepMapKey {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(key), name) {
			delete(dst.DefaultHeaders, key)
		}
	}
	if len(dst.DefaultHeaders) == 0 {
		dst.DefaultHeaders = nil
	}
}

// applyTransactionSLAPathOverride applies one "transaction_sla.transactions.<name>"
// path using field-level merging and case-insensitive key matching. When the
// source layer omits <name> from its map, that path means "this row no longer
// overrides that name" and leaves any lower layer's entry intact.
func applyTransactionSLAPathOverride(dstCfg, srcCfg *dsl.ScriptConfig, canonicalPath string) {
	if dstCfg == nil || srcCfg == nil {
		return
	}
	rawName := strings.TrimSpace(strings.TrimPrefix(canonicalPath, "transaction_sla.transactions."))
	if rawName == "" {
		return
	}
	if srcCfg.TransactionSLA == nil || len(srcCfg.TransactionSLA.Transactions) == 0 {
		return
	}
	var matchedKeys []string
	for k := range srcCfg.TransactionSLA.Transactions {
		if strings.EqualFold(strings.TrimSpace(k), rawName) {
			matchedKeys = append(matchedKeys, k)
		}
	}
	if len(matchedKeys) == 0 {
		// Listed path with no value clears this row's override so lower layers win.
		return
	}
	if dstCfg.TransactionSLA == nil {
		dstCfg.TransactionSLA = &dsl.TransactionSLAConfig{}
	}
	if dstCfg.TransactionSLA.Transactions == nil {
		dstCfg.TransactionSLA.Transactions = make(map[string]dsl.TransactionSLATarget)
	}
	if len(matchedKeys) > 1 {
		// Ambiguous case-variant keys in one override layer: remove any lower-layer
		// copy and preserve all variants verbatim so script validation rejects the
		// collision rather than one key overwriting the other.
		for k := range dstCfg.TransactionSLA.Transactions {
			if strings.EqualFold(strings.TrimSpace(k), rawName) {
				delete(dstCfg.TransactionSLA.Transactions, k)
			}
		}
		for _, k := range matchedKeys {
			dstCfg.TransactionSLA.Transactions[k] = cloneSLATarget(srcCfg.TransactionSLA.Transactions[k])
		}
		return
	}
	srcEntry := srcCfg.TransactionSLA.Transactions[matchedKeys[0]]
	targetKey := rawName
	var merged dsl.TransactionSLATarget
	for k, existing := range dstCfg.TransactionSLA.Transactions {
		if strings.EqualFold(strings.TrimSpace(k), rawName) {
			targetKey = k
			merged = cloneSLATarget(existing)
			break
		}
	}
	merged.Disabled = srcEntry.Disabled
	if srcEntry.ThresholdMs != nil {
		v := *srcEntry.ThresholdMs
		merged.ThresholdMs = &v
	}
	if srcEntry.RequiredMetPct != nil {
		v := *srcEntry.RequiredMetPct
		merged.RequiredMetPct = &v
	}
	dstCfg.TransactionSLA.Transactions[targetKey] = merged
}

// reconcileTransactionSLACase rewrites any transaction_sla.transactions map key
// whose lowercase spelling matches an emitting transaction in script to that
// script's canonical spelling. Colliding case variants in the same map are left
// verbatim so validation rejects them.
func reconcileTransactionSLACase(sla **dsl.TransactionSLAConfig, script *dsl.Script) {
	if sla == nil || *sla == nil || len((*sla).Transactions) == 0 || script == nil {
		return
	}
	emitting := dsl.EmittingTransactionNameSet(script)
	if len(emitting) == 0 {
		return
	}
	variants := make(map[string][]string, len((*sla).Transactions))
	for k := range (*sla).Transactions {
		lower := strings.ToLower(strings.TrimSpace(k))
		variants[lower] = append(variants[lower], k)
	}
	rewritten := make(map[string]dsl.TransactionSLATarget, len((*sla).Transactions))
	changed := false
	for k, v := range (*sla).Transactions {
		lower := strings.ToLower(strings.TrimSpace(k))
		if len(variants[lower]) > 1 {
			rewritten[k] = v
			continue
		}
		targetKey := k
		if canonical, ok := emitting[lower]; ok && canonical != k {
			targetKey = canonical
			changed = true
		}
		rewritten[targetKey] = v
	}
	if changed {
		(*sla).Transactions = rewritten
	}
}

func cloneSLATarget(target dsl.TransactionSLATarget) dsl.TransactionSLATarget {
	var cp dsl.TransactionSLATarget
	cp.Disabled = target.Disabled
	if target.ThresholdMs != nil {
		v := *target.ThresholdMs
		cp.ThresholdMs = &v
	}
	if target.RequiredMetPct != nil {
		v := *target.RequiredMetPct
		cp.RequiredMetPct = &v
	}
	return cp
}

// syncHTTPCacheOverrideToSimulateCache keeps a partial layer's HTTP cache
// override authoritative over a lower layer's browser_emulation simulate_cache.
// The engine lets a set simulate_cache replace http.cache_enabled, so a layer
// that lists http.cache_enabled but not simulate_cache (a scenario default or
// run-level mount has no script to know simulate_cache is set) would otherwise
// lose to the script. When the target already carries simulate_cache it takes
// the layer's cache value; a layer that lists simulate_cache itself keeps it.
// It keys on the http.cache_enabled leaf only, which partial rows list; v1
// whole-section rows (bare "http") are unchanged, even merged beside one.
func syncHTTPCacheOverrideToSimulateCache(target, src *dsl.ScriptConfig, fields []string) {
	if src.HTTP.CacheEnabled == nil {
		return
	}
	listsCache, listsSimulate := false, false
	for _, path := range fields {
		switch path {
		case "http.cache_enabled":
			// Only the leaf: a bare "http" section path is a v1 whole-section
			// row (or a merged row that carries one), which never syncs.
			listsCache = true
		case "browser_emulation", "browser_emulation.cache", "browser_emulation.cache.simulate_cache":
			listsSimulate = true
		}
	}
	if !listsCache || listsSimulate {
		return
	}
	emu := target.BrowserEmulation
	if emu == nil || emu.Cache == nil || emu.Cache.SimulateCache == nil {
		return
	}
	cache := *emu.Cache
	enabled := *src.HTTP.CacheEnabled
	cache.SimulateCache = &enabled
	emuCopy := *emu
	emuCopy.Cache = &cache
	target.BrowserEmulation = &emuCopy
}

// partialOverrideListsField reports whether a partial row (non-empty
// override_fields) lists exactly this canonical leaf path.
func partialOverrideListsField(overrides *RuntimeSettingsOverride, canonicalPath string) bool {
	if overrides == nil {
		return false
	}
	for _, raw := range overrides.OverrideFields {
		if path, err := normalizeOneRuntimeOverrideField(raw); err == nil && path == canonicalPath {
			return true
		}
	}
	return false
}

func overrideToScriptConfig(overrides *RuntimeSettingsOverride) dsl.ScriptConfig {
	var cfg dsl.ScriptConfig
	if overrides == nil {
		return cfg
	}
	cfg.BaseURL = overrides.BaseURL
	if overrides.Results != nil {
		cfg.Results = *cloneViaJSON(overrides.Results)
	}
	if overrides.TransactionSLA != nil {
		cfg.TransactionSLA = cloneViaJSON(overrides.TransactionSLA)
	}
	if overrides.WebSocket != nil {
		cfg.WebSocket = *cloneViaJSON(overrides.WebSocket)
	}
	if cfg.WebSocket.Reconnect == nil && partialOverrideListsField(overrides, "websocket.reconnect") {
		// reconnect was a plain omitempty bool, so a stored partial row that
		// chose Disabled kept the path and lost the false. A listed path with
		// no value is that explicit off (the editor reads it the same way).
		cfg.WebSocket.Reconnect = dsl.BoolPtr(false)
	}
	if overrides.Pacing != nil {
		cfg.Pacing = *overrides.Pacing
	}
	if overrides.ThinkTime != nil {
		cfg.ThinkTime = *overrides.ThinkTime
	}
	if overrides.ErrorHandling != nil {
		cfg.ErrorHandling = *overrides.ErrorHandling
	}
	if overrides.Log != nil {
		cfg.Log = *cloneLogConfig(overrides.Log)
	}
	if overrides.LogLevel != "" && (overrides.Log == nil || overrides.Log.Level == "") {
		cfg.Log.Level = overrides.LogLevel
	}
	if overrides.RunLogic != nil {
		cfg.RunLogic = *cloneRunLogicConfig(overrides.RunLogic)
	}
	if overrides.Iterations != nil && (overrides.RunLogic == nil || overrides.RunLogic.Iterations == 0) {
		cfg.RunLogic.Iterations = *overrides.Iterations
	}
	if overrides.AutoTransactions != "" && (overrides.RunLogic == nil || overrides.RunLogic.AutoTransactions == "") {
		cfg.RunLogic.AutoTransactions = overrides.AutoTransactions
	}
	if overrides.HTTP != nil {
		cfg.HTTP = *cloneViaJSON(overrides.HTTP)
	}
	if overrides.WebRuntime != nil {
		cfg.WebRuntime = *cloneViaJSON(overrides.WebRuntime)
	}
	if overrides.SOAP != nil {
		cfg.SOAP = *cloneViaJSON(overrides.SOAP)
	}
	if overrides.BrowserEmulation != nil {
		cfg.BrowserEmulation = cloneViaJSON(overrides.BrowserEmulation)
	}
	applyRuntimeProtocolSections(&cfg, overrides)
	if overrides.BrowserConfig != nil {
		cfg.Browser = *cloneViaJSON(overrides.BrowserConfig)
	}
	if overrides.Browser != nil {
		if overrides.BrowserConfig == nil || overrides.BrowserConfig.Headless == nil {
			if overrides.Browser.Headless != nil {
				headless := *overrides.Browser.Headless
				cfg.Browser.Headless = &headless
			}
		}
		if overrides.BrowserConfig == nil || overrides.BrowserConfig.DeviceProfile == "" {
			if overrides.Browser.DeviceProfile != "" {
				cfg.Browser.DeviceProfile = overrides.Browser.DeviceProfile
			}
		}
		if overrides.BrowserConfig == nil || overrides.BrowserConfig.TouchMode == nil {
			if overrides.Browser.TouchMode != nil {
				touchMode := *overrides.Browser.TouchMode
				cfg.Browser.TouchMode = &touchMode
			}
		}
		if overrides.BrowserConfig == nil || overrides.BrowserConfig.Orientation == "" {
			if overrides.Browser.Orientation != "" {
				cfg.Browser.Orientation = overrides.Browser.Orientation
			}
		}
	}
	return cfg
}

// javaVuserOverrideFieldNames lists the JSON names of RuntimeJavaVuserOverride,
// the java_vuser.<name> leaves an override may list.
var javaVuserOverrideFieldNames = func() []string {
	t := reflect.TypeOf(RuntimeJavaVuserOverride{})
	names := make([]string, 0, t.NumField())
	for i := 0; i < t.NumField(); i++ {
		name, _, _ := strings.Cut(t.Field(i).Tag.Get("json"), ",")
		if name != "" && name != "-" {
			names = append(names, name)
		}
	}
	return names
}()

func applyJavaVuserOverrideField(dst *dsl.JavaVuserConfig, src *RuntimeJavaVuserOverride, path string) error {
	if dst == nil {
		return nil
	}
	if path == "java_vuser" {
		if src == nil {
			// A listed section with no value clears what
			// RuntimeJavaVuserOverride can carry, leaf by leaf. The
			// operator-owned fields (enabled, runner, harness, classpath
			// assets) are not override surface and must survive.
			for _, name := range javaVuserOverrideFieldNames {
				if err := applyJavaVuserOverrideField(dst, nil, "java_vuser."+name); err != nil {
					return err
				}
			}
			return nil
		}
		applyJavaVuserRuntimeOverride(dst, src)
		return nil
	}
	var zeroSrc RuntimeJavaVuserOverride
	if src != nil {
		zeroSrc = *src
	}
	switch strings.TrimPrefix(path, "java_vuser.") {
	case "jdk_selection":
		dst.JDKSelection = zeroSrc.JDKSelection
	case "jdk_home":
		dst.JDKHome = zeroSrc.JDKHome
	case "additional_vm_parameters":
		if len(zeroSrc.AdditionalVMParameters) > 0 {
			dst.AdditionalVMParameters = append([]string(nil), zeroSrc.AdditionalVMParameters...)
		} else {
			dst.AdditionalVMParameters = nil
		}
	case "classpath":
		if len(zeroSrc.Classpath) > 0 {
			dst.Classpath = append([]string(nil), zeroSrc.Classpath...)
		} else {
			dst.Classpath = nil
		}
	case "use_xbootclasspath":
		dst.UseXBootClasspath = cloneBoolPointer(zeroSrc.UseXBootClasspath)
	case "dedicated_class_loader":
		dst.DedicatedClassLoader = cloneBoolPointer(zeroSrc.DedicatedClassLoader)
	case "skip_parameter_evaluation":
		dst.SkipParameterEvaluation = cloneBoolPointer(zeroSrc.SkipParameterEvaluation)
	case "jvm_sharing":
		dst.JVMSharing = zeroSrc.JVMSharing
		if !dsl.JavaVuserSharesJVMs(zeroSrc.JVMSharing) {
			dst.VUsersPerJVM = 0
		}
	case "vusers_per_jvm":
		dst.VUsersPerJVM = zeroSrc.VUsersPerJVM
	case "startup_timeout_ms":
		dst.StartupTimeoutMs = zeroSrc.StartupTimeoutMs
	case "action_timeout_ms":
		dst.ActionTimeoutMs = zeroSrc.ActionTimeoutMs
	case "param_left_brace":
		dst.ParamLeftBrace = zeroSrc.ParamLeftBrace
	case "param_right_brace":
		dst.ParamRightBrace = zeroSrc.ParamRightBrace
	default:
		// The normalizer accepts every RuntimeJavaVuserOverride field by
		// reflection; a field without a case here would be accepted and then
		// silently ignored.
		return fmt.Errorf("runtime override field %q is not applied by the Java VUser override", path)
	}
	return nil
}

func applyConfigOverrideField(dstCfg, srcCfg *dsl.ScriptConfig, canonicalPath string) error {
	segments := strings.Split(canonicalPath, ".")
	dstVal := reflect.ValueOf(dstCfg).Elem()
	srcVal := reflect.ValueOf(srcCfg).Elem()

	for i := 0; i < len(segments); i++ {
		seg := segments[i]
		// dst and src share a type at every level, so their pointers align.
		for dstVal.Kind() == reflect.Pointer {
			srcNil := srcVal.IsNil()
			if dstVal.IsNil() {
				if srcNil {
					// The parent block exists in neither layer: the listed
					// leaf copies that absence. Allocating it would turn an
					// absent block (no Kafka OAuth, no JMS TLS) into an
					// explicit empty one that validation and engines read
					// as configured.
					return nil
				}
				dstVal.Set(reflect.New(dstVal.Type().Elem()))
			}
			dstVal = dstVal.Elem()
			if srcNil {
				srcVal = reflect.Zero(srcVal.Type().Elem())
			} else {
				srcVal = srcVal.Elem()
			}
		}
		field, ok := findStructFieldByJSONTag(dstVal.Type(), strings.ToLower(seg))
		if !ok {
			return fmt.Errorf("unknown runtime override field %q", canonicalPath)
		}
		dstField := dstVal.FieldByIndex(field.Index)
		srcField := srcVal.FieldByIndex(field.Index)
		if i == len(segments)-1 {
			// A listed path with no value copies that absence: for the
			// tri-state continue_on_error a nil means "not set at this layer",
			// never an explicit opt-out.
			deepCopyReflectValue(dstField, srcField)
			return nil
		}
		if dstField.Kind() == reflect.Map {
			mapKey := strings.Join(segments[i+1:], ".")
			keyVal := reflect.ValueOf(mapKey)
			if srcField.IsValid() && !srcField.IsNil() {
				elemVal := srcField.MapIndex(keyVal)
				if elemVal.IsValid() {
					if dstField.IsNil() {
						dstField.Set(reflect.MakeMap(dstField.Type()))
					}
					clonedElem := reflect.New(dstField.Type().Elem()).Elem()
					deepCopyReflectValue(clonedElem, elemVal)
					dstField.SetMapIndex(keyVal, clonedElem)
					return nil
				}
			}
			if !dstField.IsNil() {
				dstField.SetMapIndex(keyVal, reflect.Value{})
			}
			return nil
		}
		dstVal = dstField
		srcVal = srcField
	}
	return nil
}

func deepCopyReflectValue(dst, src reflect.Value) {
	if !src.IsValid() {
		dst.Set(reflect.Zero(dst.Type()))
		return
	}
	switch src.Kind() {
	case reflect.Bool, reflect.String,
		reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64,
		reflect.Float32, reflect.Float64:
		// A scalar value holds no shared state; copy it as is.
		if src.Type() == dst.Type() {
			dst.Set(src)
			return
		}
	case reflect.Pointer, reflect.Map:
		if src.IsNil() {
			dst.Set(reflect.Zero(dst.Type()))
			return
		}
	case reflect.Slice:
		if src.IsNil() {
			dst.Set(reflect.Zero(dst.Type()))
			return
		}
		if src.Len() == 0 {
			dst.Set(reflect.MakeSlice(dst.Type(), 0, 0))
			return
		}
	}
	data, err := json.Marshal(src.Interface())
	if err != nil {
		dst.Set(src)
		return
	}
	ptr := reflect.New(dst.Type())
	if err := json.Unmarshal(data, ptr.Interface()); err != nil {
		dst.Set(src)
		return
	}
	dst.Set(ptr.Elem())
}

func effectiveLegacyOverrideFields(o *RuntimeSettingsOverride) []string {
	if o == nil {
		return nil
	}
	var fields []string
	if o.BaseURL != "" {
		fields = append(fields, "base_url")
	}
	if o.Results != nil {
		fields = append(fields, "results")
	}
	if o.WebSocket != nil {
		fields = append(fields, "websocket")
	}
	if o.Pacing != nil {
		fields = append(fields, "pacing")
	}
	if o.ThinkTime != nil {
		fields = append(fields, "think_time")
	}
	if o.ErrorHandling != nil {
		fields = append(fields, "error_handling")
	}
	if o.TransactionSLA != nil {
		fields = append(fields, "transaction_sla")
	}
	if o.Log != nil {
		fields = append(fields, "log")
	} else if o.LogLevel != "" {
		fields = append(fields, "log.level")
	}
	if o.RunLogic != nil {
		fields = append(fields, "run_logic")
	} else {
		if o.Iterations != nil {
			fields = append(fields, "run_logic.iterations")
		}
		if o.AutoTransactions != "" {
			fields = append(fields, "run_logic.auto_transactions")
		}
	}
	if o.HTTP != nil {
		fields = append(fields, "http")
	}
	if o.SOAP != nil {
		fields = append(fields, "soap")
	}
	if o.WebRuntime != nil {
		wr := o.WebRuntime
		if len(wr.AdditionalAttributes) > 0 {
			fields = append(fields, "web_runtime.additional_attributes")
		}
		if wr.DownloadFilters.Mode != "" || len(wr.DownloadFilters.Hosts) > 0 {
			fields = append(fields, "web_runtime.download_filters")
		}
		if len(wr.ContentChecks) > 0 {
			fields = append(fields, "web_runtime.content_checks")
		}
		if wr.NetworkSimulation != (dsl.NetworkSimulationConfig{}) {
			fields = append(fields, "web_runtime.network_simulation")
		}
		if wr.Streaming != (dsl.StreamingConfig{}) {
			fields = append(fields, "web_runtime.streaming")
		}
		if wr.DataFormatting.AutoDetect || len(wr.DataFormatting.Chain) > 0 {
			fields = append(fields, "web_runtime.data_formatting")
		}
		if len(wr.SourceIPs) > 0 {
			fields = append(fields, "web_runtime.source_ips")
		}
		if len(wr.NetworkProfiles) > 0 {
			fields = append(fields, "web_runtime.network_profiles")
		}
	}
	if o.BrowserEmulation != nil {
		fields = append(fields, "browser_emulation")
	}
	fields = append(fields, presentRuntimeProtocolSections(o)...)
	if o.BrowserConfig != nil {
		fields = append(fields, "browser")
	} else if o.Browser != nil {
		if o.Browser.Headless != nil {
			fields = append(fields, "browser.headless")
		}
		if o.Browser.DeviceProfile != "" {
			fields = append(fields, "browser.device_profile")
		}
		if o.Browser.TouchMode != nil {
			fields = append(fields, "browser.touch_mode")
		}
		if o.Browser.Orientation != "" {
			fields = append(fields, "browser.orientation")
		}
	}
	fields = append(fields, javaVuserSetLeafPaths(o.JavaVuser)...)
	if len(o.Env) > 0 {
		fields = append(fields, "env")
	}
	if len(o.RedactionRules) > 0 {
		fields = append(fields, "redaction_rules")
	}
	return fields
}

// javaVuserSetLeafPaths lists the java_vuser.<name> leaves jv sets, the leaves
// applyJavaVuserRuntimeOverride overlays (non-empty strings and lists, non-nil
// bools, non-zero counts).
func javaVuserSetLeafPaths(jv *RuntimeJavaVuserOverride) []string {
	if jv == nil {
		return nil
	}
	var fields []string
	if jv.JDKSelection != "" {
		fields = append(fields, "java_vuser.jdk_selection")
	}
	if jv.JDKHome != "" {
		fields = append(fields, "java_vuser.jdk_home")
	}
	if len(jv.AdditionalVMParameters) > 0 {
		fields = append(fields, "java_vuser.additional_vm_parameters")
	}
	if len(jv.Classpath) > 0 {
		fields = append(fields, "java_vuser.classpath")
	}
	if jv.UseXBootClasspath != nil {
		fields = append(fields, "java_vuser.use_xbootclasspath")
	}
	if jv.DedicatedClassLoader != nil {
		fields = append(fields, "java_vuser.dedicated_class_loader")
	}
	if jv.SkipParameterEvaluation != nil {
		fields = append(fields, "java_vuser.skip_parameter_evaluation")
	}
	if jv.JVMSharing != "" {
		fields = append(fields, "java_vuser.jvm_sharing")
	}
	if jv.VUsersPerJVM != 0 {
		fields = append(fields, "java_vuser.vusers_per_jvm")
	}
	if jv.StartupTimeoutMs != 0 {
		fields = append(fields, "java_vuser.startup_timeout_ms")
	}
	if jv.ActionTimeoutMs != 0 {
		fields = append(fields, "java_vuser.action_timeout_ms")
	}
	if jv.ParamLeftBrace != "" {
		fields = append(fields, "java_vuser.param_left_brace")
	}
	if jv.ParamRightBrace != "" {
		fields = append(fields, "java_vuser.param_right_brace")
	}
	return fields
}

func resolveEffectiveOverrideFields(o *RuntimeSettingsOverride) []string {
	if o == nil {
		return nil
	}
	if len(o.OverrideFields) > 0 {
		fields, err := normalizeRuntimeOverrideFields(o.OverrideFields)
		if err != nil {
			fields = append([]string(nil), o.OverrideFields...)
		}
		if len(o.Env) > 0 {
			hasEnv := false
			for _, f := range fields {
				if f == "env" || strings.HasPrefix(f, "env.") {
					hasEnv = true
					break
				}
			}
			if !hasEnv {
				fields = append(fields, "env")
			}
		}
		if len(o.RedactionRules) > 0 && !slices.Contains(fields, "redaction_rules") {
			fields = append(fields, "redaction_rules")
		}
		fields = expandWholeRuntimeOverridePaths(fields, o)
		fields = appendImplicitCompactOverrideFields(fields, o)
		return fields
	}
	return effectiveLegacyOverrideFields(o)
}

// combineOverrideFields keeps each base path no group path covers, then
// adds each group path no kept path covers, in that order. A path is covered
// by itself or by a dotted prefix that is not a map key
// (runtimeOverridePathCovers), so each path is checked against a set of the
// other side's paths, prefix by prefix, rather than scanned against the list.
func combineOverrideFields(baseFields, groupFields []string) []string {
	out := make([]string, 0, len(baseFields)+len(groupFields))
	groupSet := make(map[string]struct{}, len(groupFields))
	for _, gf := range groupFields {
		groupSet[gf] = struct{}{}
	}
	mapKey := map[string]bool{}
	for _, bf := range baseFields {
		if !overrideFieldSetCovers(groupSet, mapKey, bf) {
			out = append(out, bf)
		}
	}
	kept := make(map[string]struct{}, cap(out))
	for _, path := range out {
		kept[path] = struct{}{}
	}
	for _, gf := range groupFields {
		if !overrideFieldSetCovers(kept, mapKey, gf) {
			out = append(out, gf)
			kept[gf] = struct{}{}
		}
	}
	return out
}

// overrideFieldSetCovers reports whether any path in set covers path, by
// the runtimeOverridePathCovers rule. mapKey memoizes the map-key test.
func overrideFieldSetCovers(set map[string]struct{}, mapKey map[string]bool, path string) bool {
	if _, ok := set[path]; ok {
		return true
	}
	for i := 0; i < len(path); i++ {
		if path[i] != '.' {
			continue
		}
		ancestor := path[:i]
		if _, ok := set[ancestor]; !ok {
			continue
		}
		isKey, known := mapKey[ancestor]
		if !known {
			isKey = runtimeOverridePathIsMapKey(ancestor)
			mapKey[ancestor] = isKey
		}
		if !isKey {
			return true
		}
	}
	return false
}

// v1RowForPartialMerge returns o unchanged when it is nil or already partial,
// and otherwise a clone without the compact aliases v1 ignores beside their
// section, so the partial merge applies exactly what v1 applied. The caller's
// row is never modified.
func v1RowForPartialMerge(o *RuntimeSettingsOverride) *RuntimeSettingsOverride {
	if o == nil || len(o.OverrideFields) > 0 {
		return o
	}
	shadowed := (o.Log != nil && o.LogLevel != "") ||
		(o.RunLogic != nil && (o.Iterations != nil || o.AutoTransactions != "")) ||
		(o.BrowserConfig != nil && o.Browser != nil)
	if !shadowed {
		return o
	}
	clone := cloneRuntimeSettings(o)
	dropV1ShadowedRuntimeAliases(clone)
	return clone
}

func mergeRuntimeSettingsPartial(base, group *RuntimeSettingsOverride) *RuntimeSettingsOverride {
	// Either side may still be a v1 row (no override_fields) merged beside a
	// partial one. v1 lets a section win over its compact alias, while the
	// partial path fills a zero section value from the alias, so normalize a
	// v1 side the same way a converted row is normalized before reading it.
	base = v1RowForPartialMerge(base)
	group = v1RowForPartialMerge(group)
	baseFields := resolveEffectiveOverrideFields(base)
	groupFields := resolveEffectiveOverrideFields(group)

	baseSrcCfg := overrideToScriptConfig(base)
	groupSrcCfg := overrideToScriptConfig(group)
	var mergedCfg dsl.ScriptConfig

	var mergedJavaCfg dsl.JavaVuserConfig
	for _, path := range baseFields {
		if path == "env" || strings.HasPrefix(path, "env.") || path == "redaction_rules" {
			continue
		}
		if path == "java_vuser" || strings.HasPrefix(path, "java_vuser.") {
			if base != nil {
				_ = applyJavaVuserOverrideField(&mergedJavaCfg, base.JavaVuser, path)
			}
			continue
		}
		if strings.HasPrefix(path, "transaction_sla.transactions.") {
			applyTransactionSLAPathOverride(&mergedCfg, &baseSrcCfg, path)
			continue
		}
		_ = applyLogPreservingConfigOverrideField(&mergedCfg, &baseSrcCfg, path)
	}

	baseApp := namedDeviceApp(mergedCfg.Appium)
	for _, path := range groupFields {
		if path == "env" || strings.HasPrefix(path, "env.") || path == "redaction_rules" {
			continue
		}
		if path == "java_vuser" || strings.HasPrefix(path, "java_vuser.") {
			if group != nil {
				_ = applyJavaVuserOverrideField(&mergedJavaCfg, group.JavaVuser, path)
			}
			continue
		}
		if strings.HasPrefix(path, "transaction_sla.transactions.") {
			applyTransactionSLAPathOverride(&mergedCfg, &groupSrcCfg, path)
			continue
		}
		_ = applyLogPreservingConfigOverrideField(&mergedCfg, &groupSrcCfg, path)
	}
	if group != nil && len(group.OverrideFields) > 0 {
		syncHTTPCacheOverrideToSimulateCache(&mergedCfg, &groupSrcCfg, groupFields)
	}
	// The group's half of a credential pair replaces the base layer's other
	// half; the cleared path stays listed so applying the merge also clears
	// the script's.
	clearShadowedRuntimeCredentialSources(&mergedCfg, groupFields, &groupSrcCfg)
	clearReplacedDeviceApp(&mergedCfg.Appium, baseApp, groupFields, groupSrcCfg.Appium.App)

	combinedFields := combineOverrideFields(baseFields, groupFields)
	// A partial group's http.cache_enabled leaf collapses under a v1 base's
	// bare "http" section path. Keep the leaf listed so the cache sync, which
	// only runs for leaves from partial rows, still sees the group's value.
	if group != nil && len(group.OverrideFields) > 0 &&
		slices.Contains(groupFields, "http.cache_enabled") &&
		!slices.Contains(combinedFields, "http.cache_enabled") {
		combinedFields = append(combinedFields, "http.cache_enabled")
	}
	merged := &RuntimeSettingsOverride{
		OverrideFields: combinedFields,
	}
	touchedSections := make(map[string]bool, len(combinedFields))
	for _, path := range combinedFields {
		touchedSections[overrideFieldTopSection(path)] = true
	}

	if touchedSections["base_url"] {
		merged.BaseURL = mergedCfg.BaseURL
	}
	if touchedSections["results"] {
		merged.Results = cloneViaJSON(&mergedCfg.Results)
	}
	if touchedSections["websocket"] {
		merged.WebSocket = cloneViaJSON(&mergedCfg.WebSocket)
	}
	if touchedSections["pacing"] {
		pacing := mergedCfg.Pacing
		merged.Pacing = &pacing
	}
	if touchedSections["think_time"] {
		thinkTime := mergedCfg.ThinkTime
		merged.ThinkTime = &thinkTime
	}
	if touchedSections["error_handling"] {
		errorHandling := mergedCfg.ErrorHandling
		merged.ErrorHandling = &errorHandling
	}
	if touchedSections["transaction_sla"] && mergedCfg.TransactionSLA != nil {
		merged.TransactionSLA = cloneViaJSON(mergedCfg.TransactionSLA)
	}
	if touchedSections["log"] {
		merged.Log = cloneLogConfig(&mergedCfg.Log)
	}
	if touchedSections["run_logic"] {
		onlyAutoTransactions := true
		for _, path := range combinedFields {
			if overrideFieldTopSection(path) == "run_logic" && path != "run_logic.auto_transactions" {
				onlyAutoTransactions = false
				break
			}
		}
		if onlyAutoTransactions {
			merged.AutoTransactions = mergedCfg.RunLogic.AutoTransactions
		} else {
			merged.RunLogic = cloneRunLogicConfig(&mergedCfg.RunLogic)
		}
	}
	if touchedSections["http"] {
		merged.HTTP = cloneViaJSON(&mergedCfg.HTTP)
	}
	if touchedSections["web_runtime"] {
		merged.WebRuntime = cloneViaJSON(&mergedCfg.WebRuntime)
	}
	if touchedSections["soap"] {
		merged.SOAP = cloneViaJSON(&mergedCfg.SOAP)
	}
	if touchedSections["browser"] {
		merged.BrowserConfig = cloneViaJSON(&mergedCfg.Browser)
	}
	if touchedSections["browser_emulation"] {
		merged.BrowserEmulation = cloneViaJSON(mergedCfg.BrowserEmulation)
	}
	runtimeProtocolSectionsFromMergedConfig(merged, &mergedCfg, touchedSections)
	if touchedSections["java_vuser"] {
		merged.JavaVuser = &RuntimeJavaVuserOverride{
			JDKSelection:            mergedJavaCfg.JDKSelection,
			JDKHome:                 mergedJavaCfg.JDKHome,
			AdditionalVMParameters:  append([]string(nil), mergedJavaCfg.AdditionalVMParameters...),
			Classpath:               append([]string(nil), mergedJavaCfg.Classpath...),
			UseXBootClasspath:       cloneBoolPointer(mergedJavaCfg.UseXBootClasspath),
			DedicatedClassLoader:    cloneBoolPointer(mergedJavaCfg.DedicatedClassLoader),
			SkipParameterEvaluation: cloneBoolPointer(mergedJavaCfg.SkipParameterEvaluation),
			JVMSharing:              mergedJavaCfg.JVMSharing,
			VUsersPerJVM:            mergedJavaCfg.VUsersPerJVM,
			StartupTimeoutMs:        mergedJavaCfg.StartupTimeoutMs,
			ActionTimeoutMs:         mergedJavaCfg.ActionTimeoutMs,
			ParamLeftBrace:          mergedJavaCfg.ParamLeftBrace,
			ParamRightBrace:         mergedJavaCfg.ParamRightBrace,
		}
	}

	if base != nil {
		for _, path := range baseFields {
			if path == "env" {
				if len(base.Env) > 0 {
					if merged.Env == nil {
						merged.Env = make(map[string]string, len(base.Env))
					}
					for k, v := range base.Env {
						merged.Env[k] = v
					}
				}
			} else if strings.HasPrefix(path, "env.") {
				key := strings.TrimPrefix(path, "env.")
				if merged.Env == nil {
					merged.Env = make(map[string]string)
				}
				merged.Env[key] = base.Env[key]
			}
		}
	}
	if group != nil {
		for _, path := range groupFields {
			if path == "env" {
				if len(group.OverrideFields) > 0 && len(group.Env) == 0 {
					merged.Env = nil
				} else if len(group.Env) > 0 {
					if merged.Env == nil {
						merged.Env = make(map[string]string, len(group.Env))
					}
					for k, v := range group.Env {
						merged.Env[k] = v
					}
				}
			} else if strings.HasPrefix(path, "env.") {
				key := strings.TrimPrefix(path, "env.")
				if merged.Env == nil {
					merged.Env = make(map[string]string)
				}
				merged.Env[key] = group.Env[key]
			}
		}
	}
	if slices.Contains(baseFields, "redaction_rules") && base != nil && len(base.RedactionRules) > 0 {
		merged.RedactionRules = cloneRedactionRules(base.RedactionRules)
	}
	if slices.Contains(groupFields, "redaction_rules") && group != nil {
		merged.RedactionRules = cloneRedactionRules(group.RedactionRules)
	}
	return merged
}

// overridePathBelongsToRuntimeField reports whether a canonical
// override_fields path is owned by a Command Center / replace-style runtime
// field name (a section name or one of the compact aliases).
func overridePathBelongsToRuntimeField(path, field string) bool {
	top := overrideFieldTopSection(path)
	if top == "browser" {
		return field == "browser_config" || (field == "browser" && isCompactBrowserOverridePath(path))
	}
	switch field {
	case top:
		return true
	case "iterations":
		return path == "run_logic.iterations"
	case "log_level":
		return path == "log.level"
	case "auto_transactions":
		return path == "run_logic.auto_transactions"
	}
	return false
}

func reconcileReplacedOverrideFields(target, next, src *RuntimeSettingsOverride, replacedFields []string) []string {
	targetFields := resolveEffectiveOverrideFields(target)
	srcFields := resolveEffectiveOverrideFields(src)
	replacedSet := make(map[string]bool, len(replacedFields))
	for _, f := range replacedFields {
		replacedSet[f] = true
	}
	matchesReplaced := func(path string) bool {
		return slices.ContainsFunc(replacedFields, func(field string) bool {
			return overridePathBelongsToRuntimeField(path, field)
		})
	}
	var out []string
	seen := make(map[string]bool)
	addField := func(path string) {
		if path == "" || seen[path] {
			return
		}
		seen[path] = true
		out = append(out, path)
	}
	for _, path := range targetFields {
		if !matchesReplaced(path) {
			addField(path)
		}
	}
	for _, path := range srcFields {
		if matchesReplaced(path) {
			addField(path)
		}
	}
	if next != nil {
		if replacedSet["iterations"] && !seen["run_logic"] &&
			(next.Iterations != nil || (next.RunLogic != nil && next.RunLogic.Iterations > 0)) {
			addField("run_logic.iterations")
		}
		if replacedSet["log_level"] && !seen["log"] &&
			(next.LogLevel != "" || (next.Log != nil && next.Log.Level != "")) {
			addField("log.level")
		}
		if replacedSet["auto_transactions"] && !seen["run_logic"] &&
			(next.AutoTransactions != "" || (next.RunLogic != nil && next.RunLogic.AutoTransactions != "")) {
			addField("run_logic.auto_transactions")
		}
		if replacedSet["browser"] && !seen["browser"] {
			for _, bp := range compactBrowserOverridePathsFromOverride(next) {
				addField(bp)
			}
		}
	}
	return out
}

// runtimeOverrideAppliesField reports whether overrides applies canonicalPath
// at all. A legacy (v1) override with no override_fields applies every section
// it carries, so the caller's own section-presence check decides; a partial
// override applies only the listed paths (and the compact aliases it carries),
// exactly as applyRuntimeOverridesPartial and the save-time projection do.
func runtimeOverrideAppliesField(overrides *RuntimeSettingsOverride, canonicalPath string) bool {
	if overrides == nil {
		return false
	}
	if len(overrides.OverrideFields) == 0 {
		return true
	}
	for _, path := range resolveEffectiveOverrideFields(overrides) {
		if runtimeOverridePathCovers(path, canonicalPath) {
			return true
		}
	}
	return false
}

func runtimeOverridesSpecifiesIterations(overrides *RuntimeSettingsOverride) bool {
	if overrides == nil {
		return false
	}
	if len(overrides.OverrideFields) == 0 {
		return (overrides.RunLogic != nil && overrides.RunLogic.Iterations > 0) ||
			(overrides.Iterations != nil && *overrides.Iterations > 0)
	}
	// Partial overrides: iterations apply when run_logic.iterations is listed
	// (directly or via run_logic) or implied by a compact iterations alias,
	// exactly as applyRuntimeOverridesPartial applies them.
	return runtimeOverrideAppliesField(overrides, "run_logic.iterations")
}

func runtimeOverridesSpecifiesThinkTime(overrides *RuntimeSettingsOverride) bool {
	if overrides == nil {
		return false
	}
	if len(overrides.OverrideFields) == 0 {
		return overrides.ThinkTime != nil
	}
	normalized, err := normalizeRuntimeOverrideFields(overrides.OverrideFields)
	if err != nil {
		return false
	}
	for _, path := range normalized {
		if path == "think_time" || strings.HasPrefix(path, "think_time.") {
			return true
		}
	}
	return false
}

func buildRuntimeRedactionConfig(runtimeSettings *RuntimeSettingsOverride) (*engine.RedactionConfig, error) {
	if runtimeSettings == nil || len(runtimeSettings.RedactionRules) == 0 {
		return nil, nil
	}
	return engine.NewRedactionConfig(runtimeSettings.RedactionRules)
}

func cloneRedactionRules(rules []engine.RedactionRule) []engine.RedactionRule {
	if len(rules) == 0 {
		return nil
	}
	clone := make([]engine.RedactionRule, len(rules))
	copy(clone, rules)
	return clone
}

func nilIfNoRules(runtimeSettings *RuntimeSettingsOverride) []engine.RedactionRule {
	if runtimeSettings == nil {
		return nil
	}
	return runtimeSettings.RedactionRules
}
