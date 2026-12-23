package api

// Native protocol runtime-override sections.
//
// The kafka, jms, eventhubs, grpc, database, network, appium and java_http
// sections share one shape: RuntimeSettingsOverride carries a pointer to the
// same dsl type ScriptConfig holds by value, under the same JSON key. Without
// override_fields a non-nil pointer replaces the script's whole section (v1);
// with override_fields the reflective partial path addresses their leaves. The
// helpers below wire every section through clone/apply/merge/projection by that
// shared key, so a section can never be wired into one path and missed by
// another.
//
// Their credential leaves follow the http/soap lifecycle: protected into
// controller-owned {{secret.*}} references for execution, masked on every read,
// reconciled against the stored row when a client echoes the mask, kept out of
// apply-to-groups copies, and required to be references in execution plans.
// The secret-bearing leaves are the catalog Secret paths
// (config.kafka.sasl_password, config.kafka.oauth.client_secret,
// config.jms.password, config.eventhubs.connection_string,
// config.database.dsn, config.network.password) plus the shapes the run-side
// credential collectors treat as credentials: usernames beside an active
// credential, credential-bearing URLs, and credential-named or
// credential-shaped property, metadata and capability values.

import (
	"fmt"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"unicode"

	"github.com/jasonczech/apexload/pkg/credential"
	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/scrub"
)

// runtimeProtocolOverrideSections lists the native protocol sections in a
// stable order. Each name is the JSON key on both RuntimeSettingsOverride and
// dsl.ScriptConfig, the override_fields top section and the apply-to-groups
// field key. PARITY: pkg/dsl scenarioOverridableConfigSections.
var runtimeProtocolOverrideSections = []string{"kafka", "jms", "eventhubs", "grpc", "database", "network", "appium", "java_http"}

type runtimeProtocolSectionIndex struct {
	override []int
	config   []int
}

var runtimeProtocolSectionFields = func() map[string]runtimeProtocolSectionIndex {
	out := make(map[string]runtimeProtocolSectionIndex, len(runtimeProtocolOverrideSections))
	overrideType := reflect.TypeOf(RuntimeSettingsOverride{})
	configType := reflect.TypeOf(dsl.ScriptConfig{})
	for _, key := range runtimeProtocolOverrideSections {
		overrideField, ok := findStructFieldByJSONTag(overrideType, key)
		if !ok {
			panic("RuntimeSettingsOverride has no " + key + " section")
		}
		configField, ok := findStructFieldByJSONTag(configType, key)
		if !ok {
			panic("dsl.ScriptConfig has no " + key + " section")
		}
		if overrideField.Type.Kind() != reflect.Pointer || overrideField.Type.Elem() != configField.Type {
			panic("RuntimeSettingsOverride." + overrideField.Name + " must be *" + configField.Type.String())
		}
		out[key] = runtimeProtocolSectionIndex{override: overrideField.Index, config: configField.Index}
	}
	return out
}()

func isRuntimeProtocolOverrideSection(key string) bool {
	_, ok := runtimeProtocolSectionFields[key]
	return ok
}

// runtimeProtocolOverrideField returns the settable pointer field of o.
func runtimeProtocolOverrideField(o *RuntimeSettingsOverride, key string) reflect.Value {
	return reflect.ValueOf(o).Elem().FieldByIndex(runtimeProtocolSectionFields[key].override)
}

// runtimeProtocolConfigField returns the settable value field of cfg.
func runtimeProtocolConfigField(cfg *dsl.ScriptConfig, key string) reflect.Value {
	return reflect.ValueOf(cfg).Elem().FieldByIndex(runtimeProtocolSectionFields[key].config)
}

func runtimeProtocolSectionPresent(o *RuntimeSettingsOverride, key string) bool {
	return o != nil && !runtimeProtocolOverrideField(o, key).IsNil()
}

// runtimeProtocolSectionValue is the section as an untyped value for change
// detection: nil when absent, the typed pointer otherwise.
func runtimeProtocolSectionValue(o *RuntimeSettingsOverride, key string) any {
	if !runtimeProtocolSectionPresent(o, key) {
		return nil
	}
	return runtimeProtocolOverrideField(o, key).Interface()
}

// cloneRuntimeProtocolSections deep-copies every native protocol section of
// src into dst (absent sections become nil).
func cloneRuntimeProtocolSections(dst, src *RuntimeSettingsOverride) {
	for _, key := range runtimeProtocolOverrideSections {
		deepCopyReflectValue(runtimeProtocolOverrideField(dst, key), runtimeProtocolOverrideField(src, key))
	}
}

// replaceRuntimeProtocolSection copies one section from src to dst, nil
// included (apply-to-groups copy semantics).
func replaceRuntimeProtocolSection(dst, src *RuntimeSettingsOverride, key string) {
	deepCopyReflectValue(runtimeProtocolOverrideField(dst, key), runtimeProtocolOverrideField(src, key))
}

// mergeRuntimeProtocolSections lets each section the group carries replace
// the merged one (v1 group-wins, as http and soap).
func mergeRuntimeProtocolSections(merged, group *RuntimeSettingsOverride) {
	for _, key := range runtimeProtocolOverrideSections {
		if runtimeProtocolSectionPresent(group, key) {
			replaceRuntimeProtocolSection(merged, group, key)
		}
	}
}

// applyRuntimeProtocolSections replaces each script section the override
// carries with a deep copy (v1 whole-section semantics), and is also how
// overrideToScriptConfig projects the sections for the partial path.
func applyRuntimeProtocolSections(cfg *dsl.ScriptConfig, o *RuntimeSettingsOverride) {
	if cfg == nil || o == nil {
		return
	}
	for _, key := range runtimeProtocolOverrideSections {
		src := runtimeProtocolOverrideField(o, key)
		if src.IsNil() {
			continue
		}
		deepCopyReflectValue(runtimeProtocolConfigField(cfg, key), src.Elem())
	}
}

// setRuntimeProtocolSectionFromConfig stores a deep copy of cfg's section as
// the override's section pointer.
func setRuntimeProtocolSectionFromConfig(o *RuntimeSettingsOverride, cfg *dsl.ScriptConfig, key string) {
	section := runtimeProtocolConfigField(cfg, key)
	pointer := reflect.New(section.Type())
	deepCopyReflectValue(pointer.Elem(), section)
	runtimeProtocolOverrideField(o, key).Set(pointer)
}

// runtimeProtocolSectionsFromMergedConfig fills each touched section of a
// partial merge result from the merged ScriptConfig.
func runtimeProtocolSectionsFromMergedConfig(merged *RuntimeSettingsOverride, cfg *dsl.ScriptConfig, touched map[string]bool) {
	for _, key := range runtimeProtocolOverrideSections {
		if touched[key] {
			setRuntimeProtocolSectionFromConfig(merged, cfg, key)
		}
	}
}

// runtimeProtocolSectionsFromScriptConfig projects each non-zero script
// section into the override shape (runtimeSettingsFromScriptConfig).
func runtimeProtocolSectionsFromScriptConfig(projected *RuntimeSettingsOverride, cfg *dsl.ScriptConfig) {
	for _, key := range runtimeProtocolOverrideSections {
		if !runtimeProtocolConfigField(cfg, key).IsZero() {
			setRuntimeProtocolSectionFromConfig(projected, cfg, key)
		}
	}
}

// presentRuntimeProtocolSections lists the sections o carries, in order.
func presentRuntimeProtocolSections(o *RuntimeSettingsOverride) []string {
	var keys []string
	for _, key := range runtimeProtocolOverrideSections {
		if runtimeProtocolSectionPresent(o, key) {
			keys = append(keys, key)
		}
	}
	return keys
}

// runtimeProtocolFieldApplies reports whether a native protocol section key
// applies to a group running protocol; ok is false for other keys.
func runtimeProtocolFieldApplies(field, protocol string) (applies, ok bool) {
	if !isRuntimeProtocolOverrideSection(field) {
		return false, false
	}
	return dsl.ProtocolFamily(strings.ToLower(strings.TrimSpace(protocol))) == field, true
}

// ---- credential leaves ---------------------------------------------------

type runtimeCredentialKind int

const (
	// runtimeCredentialSecret is always secret material (catalog Secret).
	runtimeCredentialSecret runtimeCredentialKind = iota
	// runtimeCredentialIdentity is a username: secret only beside an active
	// credential (or when credential-shaped), as http.auth.username. Whether
	// the credential is active is read from the override row alone, never
	// from the script it is applied to: a username alone is an identity, not
	// a secret, so a row that lists only the username (its password staying
	// in the script) keeps it readable, and a row that also carries the
	// password or mechanism seals it with that credential. An execution plan
	// entry keeps a plain username literal whatever the row's shape
	// (protectPlanEntryRuntimeOverrideSecrets).
	runtimeCredentialIdentity
	// runtimeCredentialURL is a URL whose userinfo or credential query and
	// fragment values are secret, as http.proxy.url.
	runtimeCredentialURL
	// runtimeCredentialSecretName is a dedicated field that names a secret
	// (a logical name or one exact {{secret.NAME}} reference). It is never a
	// value, so it is not protected; a literal or a controller-reserved name
	// is refused instead.
	runtimeCredentialSecretName
	// runtimeCredentialFreeText is a property or capability value: secret
	// when its key is credential-named or its text carries credential
	// material (JAAS password=, DSN userinfo, SharedAccessKey=, ...).
	runtimeCredentialFreeText
	// runtimeCredentialHeader is a gRPC metadata value, classified like an
	// HTTP default header.
	runtimeCredentialHeader
)

// runtimeCredentialLeaf is one credential-capable string of a native protocol
// section. path is unique within the override and names the leaf in errors
// and in the derived runtime secret name; fieldPath is the override_fields
// path that owns it; location is its place in the override's JSON.
type runtimeCredentialLeaf struct {
	path      string
	fieldPath string
	location  []any
	kind      runtimeCredentialKind
	key       string
	active    bool
	get       func() string
	set       func(string)
	// remove deletes a map entry; nil for struct fields and list elements.
	remove func()
	// inAnyList marks a string inside a capability array, where a typed
	// credential is refused (see protectRuntimeProtocolSecrets).
	inAnyList bool
	// capability marks an Appium capability value, whose credential-named
	// keys include device-cloud spellings (browserstack.key) that the env
	// key rule does not recognize.
	capability bool
}

// runtimeCatalogSecretPaths is the set of override paths whose config
// catalog field is flagged Secret (config.<section>.<leaf> is the override's
// <section>.<leaf>; the script's browser section is browser_config).
var runtimeCatalogSecretPaths = sync.OnceValue(func() map[string]bool {
	paths := make(map[string]bool)
	for _, entry := range dsl.ConfigCatalog() {
		rest, ok := strings.CutPrefix(entry.Path, "config.")
		if !entry.Secret || !ok {
			continue
		}
		if tail, isBrowser := strings.CutPrefix(rest, "browser."); isBrowser {
			rest = "browser_config." + tail
		}
		paths[rest] = true
	}
	return paths
})

// stringLeaf binds one string field of a protocol section. A leaf whose
// catalog field is flagged Secret is a secret whatever kind the caller
// names, so the catalog flag alone makes seal, mask, reconcile and the plan
// rule treat it as a credential.
func stringLeaf(path string, kind runtimeCredentialKind, value *string, location ...any) runtimeCredentialLeaf {
	if runtimeCatalogSecretPaths()[path] {
		kind = runtimeCredentialSecret
	}
	return runtimeCredentialLeaf{
		path:      path,
		fieldPath: path,
		location:  location,
		kind:      kind,
		get:       func() string { return *value },
		set:       func(next string) { *value = next },
	}
}

func stringMapLeaves(prefix string, kind runtimeCredentialKind, values map[string]string, location ...any) []runtimeCredentialLeaf {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	leaves := make([]runtimeCredentialLeaf, 0, len(keys))
	for _, key := range keys {
		mapKey := key
		leaves = append(leaves, runtimeCredentialLeaf{
			path:      prefix + "." + mapKey,
			fieldPath: prefix + "." + mapKey,
			location:  append(slices.Clone(location), executionPlanMapKey(mapKey)),
			kind:      kind,
			key:       mapKey,
			get:       func() string { return values[mapKey] },
			set:       func(next string) { values[mapKey] = next },
			remove:    func() { delete(values, mapKey) },
		})
	}
	return leaves
}

// anyMapLeafPath appends one map key to a leaf path. A key that contains a
// path delimiter is quoted (path["lt:options.accessKey"]), so a flat dotted
// capability name and the nested spelling it joins to never share a path and
// therefore never share a derived runtime secret or a reconcile match.
func anyMapLeafPath(path, key string) string {
	return path + anyMapLeafSegment(key)
}

// anyMapLeafSegment is the path text anyMapLeafPath appends for key.
func anyMapLeafSegment(key string) string {
	if strings.ContainsAny(key, `.[]"\`) {
		return "[" + strconv.Quote(key) + "]"
	}
	return "." + key
}

// anyMapLeaves walks a map[string]any (Appium capabilities, which nest
// vendor option objects) and returns every string it holds. fieldPath is the
// top-level key, the finest path override_fields can address.
//
// The walk is linear in the nesting depth: one path buffer and one location
// stack are shared by every level and copied only when a string is emitted,
// so a deeply nested stored row costs no more than its size to mask.
func anyMapLeaves(prefix string, values map[string]any, location ...any) []runtimeCredentialLeaf {
	var leaves []runtimeCredentialLeaf
	path := []byte(prefix)
	stack := slices.Clone(location)
	var walk func(fieldPath string, key string, node any, set func(any), remove func(), inList bool)
	walk = func(fieldPath string, key string, node any, set func(any), remove func(), inList bool) {
		switch typed := node.(type) {
		case string:
			current := typed
			leaves = append(leaves, runtimeCredentialLeaf{
				path:      string(path),
				fieldPath: fieldPath,
				location:  slices.Clone(stack),
				kind:      runtimeCredentialFreeText,
				key:       key,
				get:       func() string { return current },
				set: func(next string) {
					current = next
					set(next)
				},
				remove:     remove,
				inAnyList:  inList,
				capability: true,
			})
		case map[string]any:
			keys := make([]string, 0, len(typed))
			for childKey := range typed {
				keys = append(keys, childKey)
			}
			sort.Strings(keys)
			for _, childKey := range keys {
				mapKey := childKey
				pathLen := len(path)
				path = append(path, anyMapLeafSegment(mapKey)...)
				stack = append(stack, executionPlanMapKey(mapKey))
				walk(fieldPath, mapKey, typed[mapKey],
					func(next any) { typed[mapKey] = next },
					func() { delete(typed, mapKey) }, inList)
				path = path[:pathLen]
				stack = stack[:len(stack)-1]
			}
		case []any:
			for index := range typed {
				position := index
				pathLen := len(path)
				path = append(append(path, '.'), strconv.Itoa(position)...)
				stack = append(stack, position)
				walk(fieldPath, key, typed[position],
					func(next any) { typed[position] = next },
					nil, true)
				path = path[:pathLen]
				stack = stack[:len(stack)-1]
			}
		}
	}
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		mapKey := key
		pathLen := len(path)
		path = append(path, anyMapLeafSegment(mapKey)...)
		stack = append(stack, executionPlanMapKey(mapKey))
		walk(prefix+"."+mapKey, mapKey, values[mapKey],
			func(next any) { values[mapKey] = next },
			func() { delete(values, mapKey) }, false)
		path = path[:pathLen]
		stack = stack[:len(stack)-1]
	}
	return leaves
}

// runtimeProtocolCredentialLeaves lists the credential-capable strings of
// o's native protocol sections, bound to o so callers can rewrite them in
// place. Only sections in keys are walked (all when keys is empty).
func runtimeProtocolCredentialLeaves(o *RuntimeSettingsOverride, keys ...string) []runtimeCredentialLeaf {
	if o == nil {
		return nil
	}
	want := func(key string) bool { return len(keys) == 0 || slices.Contains(keys, key) }
	var leaves []runtimeCredentialLeaf
	if k := o.Kafka; k != nil && want("kafka") {
		active := k.SASLMechanism != "" || k.SASLPassword != "" || k.SASLPasswordSecret != ""
		username := stringLeaf("kafka.sasl_username", runtimeCredentialIdentity, &k.SASLUsername, "kafka", "sasl_username")
		username.active = active
		leaves = append(leaves,
			username,
			stringLeaf("kafka.sasl_password", runtimeCredentialSecret, &k.SASLPassword, "kafka", "sasl_password"),
			stringLeaf("kafka.sasl_password_secret", runtimeCredentialSecretName, &k.SASLPasswordSecret, "kafka", "sasl_password_secret"),
			stringLeaf("kafka.schema_registry_url", runtimeCredentialURL, &k.SchemaRegistryURL, "kafka", "schema_registry_url"),
		)
		if k.OAuth != nil {
			leaves = append(leaves,
				stringLeaf("kafka.oauth.client_secret", runtimeCredentialSecret, &k.OAuth.ClientSecret, "kafka", "oauth", "client_secret"),
				stringLeaf("kafka.oauth.client_secret_ref", runtimeCredentialSecretName, &k.OAuth.ClientSecretRef, "kafka", "oauth", "client_secret_ref"),
				// The token endpoint refuses userinfo at validation but
				// allows a query, which can carry a client secret.
				stringLeaf("kafka.oauth.token_url", runtimeCredentialURL, &k.OAuth.TokenURL, "kafka", "oauth", "token_url"),
			)
		}
		for index := range k.Brokers {
			leaf := stringLeaf("kafka.brokers."+strconv.Itoa(index), runtimeCredentialURL, &k.Brokers[index], "kafka", "brokers", index)
			leaf.fieldPath = "kafka.brokers"
			leaves = append(leaves, leaf)
		}
		leaves = append(leaves, stringMapLeaves("kafka.properties", runtimeCredentialFreeText, k.Properties, "kafka", "properties")...)
	}
	if j := o.JMS; j != nil && want("jms") {
		username := stringLeaf("jms.username", runtimeCredentialIdentity, &j.Username, "jms", "username")
		username.active = j.Password != ""
		leaves = append(leaves,
			username,
			stringLeaf("jms.password", runtimeCredentialSecret, &j.Password, "jms", "password"),
			stringLeaf("jms.broker_url", runtimeCredentialURL, &j.BrokerURL, "jms", "broker_url"),
		)
		if j.TLS != nil {
			leaves = append(leaves, stringLeaf("jms.tls.ca_cert_secret", runtimeCredentialSecretName, &j.TLS.CACertSecret, "jms", "tls", "ca_cert_secret"))
		}
		leaves = append(leaves, stringMapLeaves("jms.properties", runtimeCredentialFreeText, j.Properties, "jms", "properties")...)
	}
	if e := o.EventHubs; e != nil && want("eventhubs") {
		leaves = append(leaves,
			stringLeaf("eventhubs.connection_string", runtimeCredentialSecret, &e.ConnectionString, "eventhubs", "connection_string"),
			stringLeaf("eventhubs.connection_string_secret", runtimeCredentialSecretName, &e.ConnectionStringSecret, "eventhubs", "connection_string_secret"),
			stringLeaf("eventhubs.checkpoint_container_url", runtimeCredentialURL, &e.CheckpointContainerURL, "eventhubs", "checkpoint_container_url"),
		)
	}
	if g := o.GRPC; g != nil && want("grpc") {
		leaves = append(leaves, stringMapLeaves("grpc.metadata", runtimeCredentialHeader, g.Metadata, "grpc", "metadata")...)
	}
	if d := o.Database; d != nil && want("database") {
		leaves = append(leaves,
			stringLeaf("database.dsn", runtimeCredentialSecret, &d.DSN, "database", "dsn"),
			stringLeaf("database.dsn_secret", runtimeCredentialSecretName, &d.DSNSecret, "database", "dsn_secret"),
		)
	}
	if n := o.Network; n != nil && want("network") {
		username := stringLeaf("network.username", runtimeCredentialIdentity, &n.Username, "network", "username")
		username.active = n.Password != ""
		leaves = append(leaves,
			username,
			stringLeaf("network.password", runtimeCredentialSecret, &n.Password, "network", "password"),
			stringLeaf("network.address", runtimeCredentialURL, &n.Address, "network", "address"),
		)
	}
	if a := o.Appium; a != nil && want("appium") {
		leaves = append(leaves, stringLeaf("appium.server_url", runtimeCredentialURL, &a.ServerURL, "appium", "server_url"))
		leaves = append(leaves, stringLeaf("appium.app.ref", runtimeCredentialURL, &a.App.Ref, "appium", "app", "ref"))
		leaves = append(leaves, anyMapLeaves("appium.capabilities", a.Capabilities, "appium", "capabilities")...)
		leaves = append(leaves, anyMapLeaves("appium.provider.options", a.Provider.Options, "appium", "provider", "options")...)
	}
	return leaves
}

// runtimeFreeTextSecretBearing classifies a property, metadata-like or
// capability value. A value that only combines {{secret.*}} references with
// non-credential text (a JAAS template whose password is a reference) is not
// secret material; literal credential material beside a reference is.
// capability selects the Appium capability key rule.
func runtimeFreeTextSecretBearing(key, value string, capability bool) bool {
	return runtimeFreeTextSecretBearingUnder(runtimeCredentialRuleCurrent, key, value, capability)
}

// runtimeFreeTextSecretBearingUnder is runtimeFreeTextSecretBearing with the
// key classified by rule.
func runtimeFreeTextSecretBearingUnder(rule runtimeCredentialRule, key, value string, capability bool) bool {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return false
	}
	sensitiveKey := rule.freeTextKey(key) || (capability && rule.capabilityKey(key))
	if runtimeOverrideExactSecretPattern.MatchString(trimmed) {
		return sensitiveKey
	}
	if runtimeOverrideAnySecretPattern.MatchString(value) {
		return importSettingTextCarriesCredential(value)
	}
	return sensitiveKey || rule.envValue(value) || importSettingTextCarriesCredential(value)
}

// bareSessionAuthNameParts are credential-vocabulary words that, in a
// property key or metadata name, name a session or auth setting (session_id,
// session.timeout.ms, Solace_JMS_Authentication_Scheme, x-session-affinity,
// x-auth-request-email) rather than credential material. A name made of
// one of them plus a credential noun (session_token, auth_token, sessionToken)
// is still a credential name.
var bareSessionAuthNameParts = map[string]struct{}{
	"session": {}, "sessionid": {}, "sid": {}, "auth": {}, "authentication": {},
}

// runtimeSettingNameCarriesCredential applies rule (a credential name rule) to
// a free-text property key or metadata name, narrowed for such names: a
// credential locator name (credential.NonCredentialName) is not one, and the
// bare session and auth words count only beside a credential noun.
func runtimeSettingNameCarriesCredential(name string, rule func(string) bool) bool {
	if credential.NonCredentialName(name) || !rule(name) {
		return false
	}
	parts := strings.FieldsFunc(name, func(r rune) bool {
		return !(unicode.IsLetter(r) || unicode.IsDigit(r))
	})
	kept := make([]string, 0, len(parts))
	for _, part := range parts {
		if _, bare := bareSessionAuthNameParts[credential.NormalizeName(part)]; !bare {
			kept = append(kept, part)
		}
	}
	if len(kept) == len(parts) {
		return true
	}
	return len(kept) > 0 && rule(strings.Join(kept, "_"))
}

// runtimeMetadataNameCarriesCredential is the gRPC metadata form: the listed
// credential header names (x-session-id among them) keep their rule, the rest
// are narrowed.
func runtimeMetadataNameCarriesCredential(name string) bool {
	return credential.ListedSensitiveHeader(name) || runtimeSettingNameCarriesCredential(name, scrub.Policy{}.SensitiveHeader)
}

// credentialCapabilityTails are the final name parts of the Appium
// capabilities device clouds read credentials from: BrowserStack's legacy
// browserstack.key, Sauce/LambdaTest accessKey, TestObject's
// testobject_api_key, token, secret and password forms, the Appium device
// unlock secret (appium:unlockKey), and Kobiton's device passcode and model
// key (kobiton:passcodeKey, kobiton:llmApiKey).
var credentialCapabilityTails = map[string]bool{
	"key": true, "accesskey": true, "apikey": true, "token": true, "accesstoken": true,
	"authtoken": true, "secret": true, "password": true, "passwd": true, "pwd": true,
	"unlockkey": true, "passcodekey": true, "llmapikey": true,
}

// credentialCapabilityKey reports a capability name whose final dotted or
// colon segment (or that segment's last _/- part) names a credential. The
// mirror is cmd/apexctl cliCredentialCapabilityKey.
func credentialCapabilityKey(key string) bool {
	return credentialCapabilityTail(key) != ""
}

// credentialCapabilityTail returns the credentialCapabilityTails entry a
// capability name ends in, or "" when it names no credential.
func credentialCapabilityTail(key string) string {
	name := strings.ToLower(strings.TrimSpace(key))
	if index := strings.LastIndexAny(name, ".:"); index >= 0 {
		name = name[index+1:]
	}
	if credentialCapabilityTails[name] {
		return name
	}
	if index := strings.LastIndexAny(name, "_-"); index >= 0 && credentialCapabilityTails[name[index+1:]] {
		return name[index+1:]
	}
	return ""
}

// runtimeURLSecretBearing reports a URL with userinfo or a credential query
// or fragment value, including the SAS signature (sig=) shapes the env rule
// recognizes. A URL whose every such credential is one exact non-reserved
// {{secret.NAME}} reference (the documented device-cloud form
// https://{{secret.USER}}:{{secret.KEY}}@hub/...) holds no secret material,
// the same rule the execution-plan check applies; literal material beside a
// reference, or a reserved reference, is still secret-bearing. A literal
// signature stays secret-bearing when another pair is a reference
// (?sv=..&sig=LITERAL&st={{secret.X}}): reference pairs are set aside before
// the signature check, not the whole URL.
func runtimeURLSecretBearing(value string) bool {
	return runtimeURLSecretBearingUnder(runtimeCredentialRuleCurrent, value)
}

// runtimeURLSecretBearingUnder is runtimeURLSecretBearing with query names
// classified by rule. The stored rule keeps a URL that also carries a
// reference as it was written, as before a literal signature beside one was
// told apart.
func runtimeURLSecretBearingUnder(rule runtimeCredentialRule, value string) bool {
	if rule.maskURL(value) != value {
		return executionPlanURLCarriesTypedCredential(value)
	}
	if runtimeOverrideAnySecretPattern.MatchString(value) {
		if rule == runtimeCredentialRuleStored {
			return false
		}
		literal := runtimeOverrideSecretReferencePattern.ReplaceAllString(urlWithoutReferenceParams(value), "")
		literal = runtimeOverrideAnySecretPattern.ReplaceAllString(literal, "")
		return rule.envValue(literal)
	}
	return rule.envValue(value)
}

// textHasReservedRuntimeSecretReference reports a controller-reserved
// APEX_RUNTIME_OVERRIDE_* reference anywhere in text.
func textHasReservedRuntimeSecretReference(text string) bool {
	for _, match := range runtimeOverrideSecretReferencePattern.FindAllStringSubmatch(text, -1) {
		if len(match) < 2 {
			continue
		}
		if name, err := engine.NormalizeLogicalSecretName(match[1]); err == nil && strings.HasPrefix(name, runtimeOverrideSecretPrefix) {
			return true
		}
	}
	return false
}

// runtimeSecretNameFieldIssue validates a dedicated secret-name field: empty,
// a logical secret name, or one exact {{secret.NAME}} reference, and never a
// controller-reserved name. The engine uses a value that is neither as the
// literal credential, so such a value is refused rather than stored.
func runtimeSecretNameFieldIssue(path, value string) error {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return nil
	}
	name := trimmed
	notAName := func() error {
		if path == "jms.tls.ca_cert_secret" {
			// A script may give a CA file path or inline PEM here; an
			// override takes only a project secret name, since a typed
			// value would be used as given on every generator.
			return fmt.Errorf("runtime override %s accepts only a project secret name (NAME or {{secret.NAME}}), not a CA certificate path or PEM; store the CA certificate as a project secret and name it here", path)
		}
		return fmt.Errorf("runtime override %s must name a secret (NAME or {{secret.NAME}}); enter the credential itself in the Credentials store", path)
	}
	if match := runtimeOverrideExactSecretPattern.FindStringSubmatch(trimmed); len(match) == 3 {
		if match[2] != "" {
			// A bound value is not a secret: a secret-name field takes a name.
			return notAName()
		}
		name = match[1]
	} else if strings.Contains(trimmed, "{{") || !engine.ValidLogicalSecretName(trimmed) {
		return notAName()
	}
	normalized, err := engine.NormalizeLogicalSecretName(name)
	if err != nil {
		return notAName()
	}
	if strings.HasPrefix(normalized, runtimeOverrideSecretPrefix) {
		return fmt.Errorf("runtime override %s cannot name a reserved internal secret; use a configured project secret with a non-reserved name", path)
	}
	return nil
}

// runtimeCredentialLeafSecretBearing reports whether the leaf's current value
// is credential material that the controller turns into a runtime secret.
func runtimeCredentialLeafSecretBearing(leaf runtimeCredentialLeaf) bool {
	return runtimeCredentialLeafSecretBearingUnder(runtimeCredentialRuleCurrent, leaf)
}

// runtimeCredentialLeafSecretBearingUnder is runtimeCredentialLeafSecretBearing
// with names and URLs classified by rule.
func runtimeCredentialLeafSecretBearingUnder(rule runtimeCredentialRule, leaf runtimeCredentialLeaf) bool {
	value := leaf.get()
	if strings.TrimSpace(value) == "" {
		return false
	}
	switch leaf.kind {
	case runtimeCredentialSecret:
		return true
	case runtimeCredentialIdentity:
		return leaf.active || rule.envValue(value)
	case runtimeCredentialURL:
		return runtimeURLSecretBearingUnder(rule, value)
	case runtimeCredentialFreeText:
		return runtimeFreeTextSecretBearingUnder(rule, leaf.key, value, leaf.capability)
	case runtimeCredentialHeader:
		if strings.HasPrefix(leaf.path, "grpc.metadata.") {
			return rule.metadataKey(leaf.key) || rule.envValue(value)
		}
		return rule.header(leaf.key) || rule.envValue(value)
	}
	return false
}

// protectRuntimeProtocolSecrets moves every secret-bearing leaf into a
// controller-owned reference through protect (the caller's closure, which
// records the value) and refuses literals in secret-name fields. rule
// classifies the leaves (runtimeCredentialRuleStored for stored-row repair).
// literalIdentities keeps a plain (not credential-shaped) username literal,
// as for an execution plan entry (protectPlanEntryRuntimeOverrideSecrets).
func protectRuntimeProtocolSecrets(o *RuntimeSettingsOverride, rule runtimeCredentialRule, literalIdentities bool, protect func(path, value string, sensitive bool) (string, error)) error {
	for _, leaf := range runtimeProtocolCredentialLeaves(o) {
		value := leaf.get()
		if leaf.kind == runtimeCredentialSecretName {
			if err := runtimeSecretNameFieldIssue(leaf.path, value); err != nil {
				return err
			}
			continue
		}
		if leaf.fieldPath == "kafka.brokers" && maskedRuntimeBroker(value) {
			return fmt.Errorf("runtime override %s: the broker list changed, so the saved broker credentials can no longer be matched; re-enter the broker addresses that include credentials", leaf.path)
		}
		sensitive := runtimeCredentialLeafSecretBearingUnder(rule, leaf)
		if leaf.kind == runtimeCredentialIdentity && literalIdentities {
			sensitive = rule.envValue(value)
		}
		if leaf.kind == runtimeCredentialHeader {
			// The plan write rule's header classifier: an Authorization
			// scheme followed by one project reference is stored verbatim.
			// A gRPC metadata name is first read by the narrowed metadata
			// rule (a bare session or auth word is not a credential name).
			typed := runtimeHeaderCarriesTypedCredentialUnder(rule, leaf.key, value)
			if strings.HasPrefix(leaf.path, "grpc.metadata.") {
				typed = typed && sensitive
			}
			sensitive = typed
		}
		if sensitive && leaf.inAnyList && !runtimeOverrideExactSecretPattern.MatchString(strings.TrimSpace(value)) {
			// A list element has no stable name to restore a masked echo
			// by once the list is edited, so a typed credential there is
			// refused. An exact {{secret.NAME}} reference in a list is kept
			// and resolved by the engine.
			return fmt.Errorf("runtime override %s: a typed credential is not supported inside a list; use an exact {{secret.NAME}} reference to a project credential", leaf.path)
		}
		if sensitive && leaf.path == "kafka.oauth.token_url" && rule == runtimeCredentialRuleCurrent {
			// Sealing the whole endpoint would leave a value the token
			// endpoint validation cannot read as an HTTPS URL. Stored rows
			// (the stored rule) keep sealing and stay masked.
			return fmt.Errorf("runtime override %s carries a credential %s; remove it from the URL and set kafka.oauth.client_secret or kafka.oauth.client_secret_ref instead", leaf.path, runtimeURLCredentialPlace(value))
		}
		next, err := protect(leaf.path, value, sensitive)
		if err != nil {
			return err
		}
		if next != value {
			leaf.set(next)
		}
	}
	return nil
}

// runtimeURLCredentialPlace names where a credential URL carries its typed
// credential (user info, query, or both) for a refusal message.
func runtimeURLCredentialPlace(raw string) string {
	value := strings.TrimSpace(raw)
	rest := value
	userinfo := false
	if match := executionPlanAuthorityPattern.FindStringSubmatchIndex(value); match != nil {
		userinfo = executionPlanURLCarriesTypedCredential(value[:match[3]+1] + "host")
		rest = value[:match[2]] + value[match[3]+1:]
	}
	beforeFragment, fragment, hasFragment := strings.Cut(rest, "#")
	query := executionPlanURLCarriesTypedCredential(beforeFragment)
	inFragment := false
	if hasFragment {
		base, _, _ := strings.Cut(beforeFragment, "?")
		inFragment = executionPlanURLCarriesTypedCredential(base + "#" + fragment)
	}
	if !query && !inFragment && executionPlanURLCarriesTypedCredential(rest) {
		query = true
	}
	var places []string
	for _, place := range []struct {
		name    string
		carries bool
	}{{"user info", userinfo}, {"query", query}, {"fragment", inFragment}} {
		if place.carries {
			places = append(places, place.name)
		}
	}
	switch len(places) {
	case 0:
		return "in its text"
	case 1:
		return "in its " + places[0]
	default:
		return "in its " + strings.Join(places[:len(places)-1], ", ") + " and " + places[len(places)-1]
	}
}

// maskedRuntimeBroker reports whether a kafka broker is (or carries) the
// editor's redaction sentinel.
func maskedRuntimeBroker(broker string) bool {
	return containsRedactionSentinel(broker) || isMaskedURLUserinfo(broker)
}

// maskRuntimeProtocolSecrets redacts the secret-bearing leaves of a cloned
// override in place, plus any leaf holding a controller-reserved reference
// (the protected form of a value that was credential-shaped). With
// showReferences (the editor projection) a leaf that is one exact project
// secret reference stays readable, so a reopened scenario shows which secret
// it binds; the hash form masks it, as for http.
func maskRuntimeProtocolSecrets(o *RuntimeSettingsOverride, showReferences bool, rule runtimeCredentialRule) {
	for _, leaf := range runtimeProtocolCredentialLeaves(o) {
		value := leaf.get()
		if value == "" {
			continue
		}
		if showReferences && leaf.kind != runtimeCredentialURL && isProjectSecretReference(value) {
			continue
		}
		switch leaf.kind {
		case runtimeCredentialURL:
			if masked := rule.maskURL(value); masked != value {
				leaf.set(masked)
			} else if runtimeURLSecretBearingUnder(rule, value) || textHasReservedRuntimeSecretReference(value) {
				// A credential the URL masker does not place (a SAS sig=
				// value) redacts the whole URL.
				leaf.set(scrub.Redacted)
			}
		case runtimeCredentialSecretName:
			if isReservedRuntimeOverrideSecretReference(value) || runtimeSecretNameFieldIssue(leaf.path, value) != nil {
				leaf.set(scrub.Redacted)
			}
		default:
			if runtimeCredentialLeafSecretBearingUnder(rule, leaf) || textHasReservedRuntimeSecretReference(value) {
				leaf.set(scrub.Redacted)
			}
		}
	}
}

// reconcileRuntimeProtocolSecrets restores leaves a client echoed back as the
// redaction sentinel from the prior stored override at the same path. A
// sentinel with no secret-bearing prior value is dropped (fail closed).
//
// A masked kafka broker is a bare sentinel that names no host, so it is
// matched by position only while the rest of the list is exactly the prior
// list: same length, and every unmasked element equal to the prior element at
// its index. Any other edit (delete-and-add, reorder, an in-place replacement
// beside a masked element) leaves the sentinel unmatched; when the prior list
// held a credential broker the sentinel is kept so protect refuses the save
// (the user re-enters the credential brokers) rather than restoring a deleted
// broker or dropping a kept one.
//
// A header leaf (gRPC metadata and other header maps) whose exact path has no
// prior falls back to a unique case-insensitive match of the key, as for http
// default headers. Every other sentinel that finds no prior value is recorded
// in report (brokers keep the positional rule above).
func reconcileRuntimeProtocolSecrets(incoming, prior *RuntimeSettingsOverride) {
	reconcileRuntimeProtocolSecretsReporting(incoming, prior, nil)
}

func reconcileRuntimeProtocolSecretsReporting(incoming, prior *RuntimeSettingsOverride, report *runtimeReconcileReport) {
	if incoming == nil {
		return
	}
	priorLeaves := map[string]runtimeCredentialLeaf{}
	priorHeaderLeaves := []runtimeCredentialLeaf{}
	priorCredentialBroker := false
	for _, leaf := range runtimeProtocolCredentialLeaves(prior) {
		priorLeaves[leaf.path] = leaf
		if leaf.kind == runtimeCredentialHeader {
			priorHeaderLeaves = append(priorHeaderLeaves, leaf)
		}
		if leaf.fieldPath == "kafka.brokers" && (runtimeCredentialLeafSecretBearing(leaf) || textHasReservedRuntimeSecretReference(leaf.get())) {
			priorCredentialBroker = true
		}
	}
	brokersMatchByPosition := incoming.Kafka != nil && prior != nil && prior.Kafka != nil &&
		len(incoming.Kafka.Brokers) == len(prior.Kafka.Brokers)
	if brokersMatchByPosition {
		for index, broker := range incoming.Kafka.Brokers {
			if !maskedRuntimeBroker(broker) && broker != prior.Kafka.Brokers[index] {
				brokersMatchByPosition = false
				break
			}
		}
	}
	droppedBroker := false
	for _, leaf := range runtimeProtocolCredentialLeaves(incoming) {
		value := leaf.get()
		priorLeaf, hasPrior := priorLeaves[leaf.path]
		if !hasPrior && leaf.kind == runtimeCredentialHeader {
			priorLeaf, hasPrior = uniqueCaseInsensitiveHeaderLeaf(priorHeaderLeaves, leaf)
		}
		priorValue := ""
		if hasPrior {
			priorValue = priorLeaf.get()
		}
		isBroker := leaf.fieldPath == "kafka.brokers"
		if isBroker && !brokersMatchByPosition {
			// The list changed, so a sentinel cannot be matched safely.
			hasPrior, priorValue = false, ""
		}
		switch leaf.kind {
		case runtimeCredentialSecret, runtimeCredentialIdentity, runtimeCredentialSecretName:
			if isRedactionSentinel(value) {
				leaf.set(priorValue)
				if priorValue == "" {
					report.unmatched(leaf.path)
				}
			}
		case runtimeCredentialURL:
			if !containsRedactionSentinel(value) && !isMaskedURLUserinfo(value) {
				continue
			}
			if isBroker && !hasPrior {
				if priorCredentialBroker {
					// Kept for protect to refuse: see the function comment.
					continue
				}
				leaf.set("")
				droppedBroker = true
				continue
			}
			reconciled, resolved := reconcileMaskedURLChecked(value, priorValue)
			leaf.set(reconciled)
			if !resolved {
				report.unmatched(leaf.path)
			}
		case runtimeCredentialFreeText, runtimeCredentialHeader:
			priorSecret := hasPrior && (runtimeCredentialLeafSecretBearing(priorLeaf) || textHasReservedRuntimeSecretReference(priorValue))
			switch {
			case isRedactionSentinel(value) && priorSecret:
				leaf.set(priorValue)
			case isRedactionSentinel(value):
				if leaf.remove != nil {
					leaf.remove()
				} else {
					leaf.set("")
				}
				report.unmatched(leaf.path)
			case value == "" && priorSecret && leaf.remove != nil:
				leaf.remove()
			}
		}
	}
	if droppedBroker {
		incoming.Kafka.Brokers = slices.DeleteFunc(incoming.Kafka.Brokers, func(broker string) bool { return broker == "" })
	}
}

// uniqueCaseInsensitiveHeaderLeaf finds the one prior header leaf in the same
// map whose key matches leaf's key ignoring case. Two candidates are
// ambiguous and match nothing.
func uniqueCaseInsensitiveHeaderLeaf(prior []runtimeCredentialLeaf, leaf runtimeCredentialLeaf) (runtimeCredentialLeaf, bool) {
	mapPath := strings.TrimSuffix(leaf.path, "."+leaf.key)
	var match runtimeCredentialLeaf
	found := false
	for _, candidate := range prior {
		if strings.TrimSuffix(candidate.path, "."+candidate.key) != mapPath || !strings.EqualFold(strings.TrimSpace(candidate.key), strings.TrimSpace(leaf.key)) {
			continue
		}
		if found {
			return runtimeCredentialLeaf{}, false
		}
		match, found = candidate, true
	}
	return match, found
}

// runtimeProtocolCredentialFieldPaths lists the override_fields paths of the
// secret-bearing leaves (and secret-name fields) a section of o holds, which
// apply-to-groups never copies between groups.
func runtimeProtocolCredentialFieldPaths(o *RuntimeSettingsOverride, section string) []string {
	return runtimeCredentialFieldPathsOf(runtimeProtocolCredentialLeaves(o, section))
}

// runtimeCredentialFieldPathsOf classifies leaves as
// runtimeProtocolCredentialFieldPaths does, then widens the result to whole
// credential carrier groups (runtimeCredentialCarrierGroups).
func runtimeCredentialFieldPathsOf(leaves []runtimeCredentialLeaf) []string {
	var paths []string
	for _, leaf := range leaves {
		value := leaf.get()
		if strings.TrimSpace(value) == "" {
			continue
		}
		credential := runtimeCredentialLeafSecretBearing(leaf) || textHasReservedRuntimeSecretReference(value) ||
			isReservedRuntimeOverrideSecretReference(value)
		if leaf.kind == runtimeCredentialSecretName && runtimeSecretNameFieldIssue(leaf.path, value) != nil {
			// A script's secret-name field holding a literal is the literal
			// credential to the engine; copying it would store the source
			// script's credential in the target row.
			credential = true
		}
		if leaf.kind == runtimeCredentialIdentity && !leaf.active {
			// An identity beside no credential is copied like any setting,
			// unless it is itself credential-shaped.
			credential = sensitiveEnvValue(value) || isReservedRuntimeOverrideSecretReference(value)
		}
		if credential && !slices.Contains(paths, leaf.fieldPath) {
			paths = append(paths, leaf.fieldPath)
		}
	}
	return withRuntimeCredentialCarrierGroups(paths, leaves)
}

// runtimeConfigPathHasValue reports whether cfg holds a non-zero value at a
// canonical override_fields path.
func runtimeConfigPathHasValue(cfg dsl.ScriptConfig, path string) bool {
	var probe dsl.ScriptConfig
	if err := applyConfigOverrideField(&probe, &cfg, path); err != nil {
		return false
	}
	var empty dsl.ScriptConfig
	_ = applyConfigOverrideField(&empty, &dsl.ScriptConfig{}, path)
	return !reflect.DeepEqual(probe, empty)
}

// keepTargetProtocolCredentials keeps a native protocol section's credential
// leaves out of an apply-to-groups copy, as keepTargetSOAPCredentials does
// for WS-Security: copying them would store the source script's literal in
// the target row or hand the target the source group's controller-owned
// reference. A credential the target's own prior override set is kept; every
// other credential leaf is left out of the row, whose override_fields then
// cover the copied section except those leaves, so the target keeps
// inheriting them from its script or the scenario root.
//
// The copy still replaces every other value: a map that keeps a credential key
// out is listed key by key, and each key only the target's inherited layers
// (inheritedTargets: its script and the scenario root) hold is listed too, so
// it is cleared exactly as the whole-section copy clears it.
func keepTargetProtocolCredentials(next, prior *RuntimeSettingsOverride, section string, inheritedTargets ...*RuntimeSettingsOverride) *RuntimeSettingsOverride {
	if !runtimeProtocolSectionPresent(next, section) {
		return next
	}
	paths := runtimeProtocolCredentialFieldPaths(next, section)
	nextCfg := overrideToScriptConfig(next)
	priorFields := resolveEffectiveOverrideFields(prior)
	priorCfg := overrideToScriptConfig(prior)
	priorOwns := runtimeProtocolSectionPresent(prior, section)
	priorCovers := func(path string) bool { return priorOwns && overrideFieldsCoverPath(priorFields, path) }
	// A credential the source leaves empty is kept too, so the copy does not
	// clear the target's own (runtimeEmptySourceCredentialKeepPaths).
	kept := runtimeEmptySourceCredentialKeepPaths(section, paths, nextCfg, priorCovers, priorCfg, runtimeInheritedConfigs(inheritedTargets))
	if len(paths) == 0 && len(kept) == 0 {
		return next
	}
	var empty dsl.ScriptConfig
	inherited := map[string]bool{}
	for _, path := range append(slices.Clone(paths), kept...) {
		if priorCovers(path) && runtimeConfigPathHasValue(priorCfg, path) {
			_ = applyConfigOverrideField(&nextCfg, &priorCfg, path)
			continue
		}
		_ = applyConfigOverrideField(&nextCfg, &empty, path)
		inherited[path] = true
	}
	setRuntimeProtocolSectionFromConfig(next, &nextCfg, section)
	if len(inherited) == 0 {
		return next
	}
	if len(next.OverrideFields) == 0 {
		dropV1ShadowedRuntimeAliases(next)
	}
	fields := make([]string, 0, 8)
	for _, path := range resolveEffectiveOverrideFields(next) {
		if overrideFieldTopSection(path) != section {
			fields = append(fields, path)
		}
	}
	targets := make([]reflect.Value, 0, len(inheritedTargets)+1)
	for _, target := range append([]*RuntimeSettingsOverride{prior}, inheritedTargets...) {
		if runtimeProtocolSectionPresent(target, section) {
			targets = append(targets, runtimeProtocolOverrideField(target, section))
		}
	}
	next.OverrideFields = append(fields, overrideFieldPathsExcludingValue(runtimeProtocolConfigField(&nextCfg, section), section, inherited, targets...)...)
	return next
}

// runtimeProtocolUncopyableCredentialPaths lists the credential paths of a
// section that apply-to-groups cannot leave out without changing what the
// copy means: a credential inside a list (a Kafka broker with userinfo) would
// drop the whole list, so the target would silently keep its own brokers.
func runtimeProtocolUncopyableCredentialPaths(o *RuntimeSettingsOverride, section string) []string {
	credentialPaths := runtimeProtocolCredentialFieldPaths(o, section)
	var paths []string
	for _, leaf := range runtimeProtocolCredentialLeaves(o, section) {
		if len(leaf.location) == 0 || !slices.Contains(credentialPaths, leaf.fieldPath) || slices.Contains(paths, leaf.fieldPath) {
			continue
		}
		if _, listElement := leaf.location[len(leaf.location)-1].(int); listElement && leaf.fieldPath != leaf.path {
			paths = append(paths, leaf.fieldPath)
		}
	}
	return paths
}

// overrideFieldPathsExcludingValue is overrideFieldPathsExcluding for a
// concrete section value: a map with an excluded key is expanded into one
// path per remaining key it or any of targets (the same section in the
// layers the copy replaces) holds.
func overrideFieldPathsExcludingValue(value reflect.Value, prefix string, excluded map[string]bool, targets ...reflect.Value) []string {
	value = derefReflectValue(value)
	for index := range targets {
		targets[index] = derefReflectValue(targets[index])
	}
	t := value.Type()
	var paths []string
	for i := 0; i < t.NumField(); i++ {
		name, _, _ := strings.Cut(t.Field(i).Tag.Get("json"), ",")
		if name == "" || name == "-" {
			continue
		}
		path := prefix + "." + name
		if excluded[path] {
			continue
		}
		expand := false
		for leaf := range excluded {
			if strings.HasPrefix(leaf, path+".") {
				expand = true
				break
			}
		}
		if !expand {
			paths = append(paths, path)
			continue
		}
		field := derefReflectValue(value.Field(i))
		targetFields := make([]reflect.Value, 0, len(targets))
		for _, target := range targets {
			if target.IsValid() && target.Type() == t {
				targetFields = append(targetFields, target.Field(i))
			}
		}
		if field.Kind() == reflect.Map {
			seen := map[string]bool{}
			var keys []string
			for _, source := range append([]reflect.Value{field}, targetFields...) {
				source = derefReflectValue(source)
				if source.Kind() != reflect.Map {
					continue
				}
				for _, key := range source.MapKeys() {
					if name := key.String(); !seen[name] {
						seen[name] = true
						keys = append(keys, name)
					}
				}
			}
			sort.Strings(keys)
			for _, key := range keys {
				if keyPath := path + "." + key; !excluded[keyPath] {
					paths = append(paths, keyPath)
				}
			}
			continue
		}
		paths = append(paths, overrideFieldPathsExcludingValue(value.Field(i), path, excluded, targetFields...)...)
	}
	return paths
}

// derefReflectValue follows pointers, using the zero element for nil.
func derefReflectValue(value reflect.Value) reflect.Value {
	for value.IsValid() && value.Kind() == reflect.Pointer {
		if value.IsNil() {
			return reflect.Zero(value.Type().Elem())
		}
		value = value.Elem()
	}
	return value
}

// referenceRuntimeOverrideSecretNames makes every secret-name field an
// override supplied resolve only as a secret reference: a bare logical name
// becomes {{secret.NAME}} in the applied config. The engine otherwise uses a
// bare name that names no project secret as the credential text itself, so a
// password typed into a name field would authenticate. Script-sourced values
// are untouched; only the fields the override owns (its whole section under
// v1, the listed leaves with override_fields) are rewritten.
func referenceRuntimeOverrideSecretNames(cfg *dsl.ScriptConfig, overrides *RuntimeSettingsOverride) {
	if cfg == nil || overrides == nil {
		return
	}
	var fields []string
	if len(overrides.OverrideFields) > 0 {
		normalized, err := normalizeRuntimeOverrideFields(overrides.OverrideFields)
		if err != nil {
			return
		}
		fields = normalized
	}
	owned := func(leaf runtimeCredentialLeaf) bool {
		if len(overrides.OverrideFields) == 0 {
			return true
		}
		return overrideFieldsCoverPath(fields, leaf.fieldPath)
	}
	ownedNames := map[string]bool{}
	for _, leaf := range runtimeProtocolCredentialLeaves(overrides) {
		if leaf.kind == runtimeCredentialSecretName && strings.TrimSpace(leaf.get()) != "" && owned(leaf) {
			ownedNames[leaf.path] = true
		}
	}
	if len(ownedNames) == 0 {
		return
	}
	// Bind leaves to cfg's own sections so they rewrite it in place.
	view := &RuntimeSettingsOverride{}
	for _, key := range runtimeProtocolOverrideSections {
		runtimeProtocolOverrideField(view, key).Set(runtimeProtocolConfigField(cfg, key).Addr())
	}
	for _, leaf := range runtimeProtocolCredentialLeaves(view) {
		if !ownedNames[leaf.path] || leaf.kind != runtimeCredentialSecretName {
			continue
		}
		name := strings.TrimSpace(leaf.get())
		if name != "" && !strings.Contains(name, "{{") && engine.ValidLogicalSecretName(name) {
			leaf.set("{{secret." + name + "}}")
		}
	}
}

// executionPlanProtocolCredentials adds the native protocol leaves of a plan
// entry row that hold a typed credential (or a literal in a secret-name
// field) instead of a project credential reference.
func executionPlanProtocolCredentials(overrides *RuntimeSettingsOverride, add func(path, value string, url bool, location ...any)) {
	for _, leaf := range runtimeProtocolCredentialLeaves(overrides) {
		value := leaf.get()
		if strings.TrimSpace(value) == "" {
			continue
		}
		switch leaf.kind {
		case runtimeCredentialSecret:
			if !isExecutionPlanSecretReference(value) {
				add(leaf.path, value, false, leaf.location...)
			}
		case runtimeCredentialURL:
			// The run-side rule (runtimeURLSecretBearing), so a URL the plan
			// stores is one test creation accepts.
			if runtimeURLSecretBearing(value) || textHasReservedRuntimeSecretReference(value) {
				// Mask component-wise only where the URL masker places the
				// credential; otherwise redact the whole value.
				add(leaf.path, value, maskURLSecrets(value) != value, leaf.location...)
			}
		case runtimeCredentialSecretName:
			if runtimeSecretNameFieldIssue(leaf.path, value) != nil {
				add(leaf.path, value, false, leaf.location...)
			}
		case runtimeCredentialHeader:
			if (runtimeCredentialLeafSecretBearing(leaf) && runtimeHeaderCarriesTypedCredential(leaf.key, value)) || textHasReservedRuntimeSecretReference(value) {
				add(leaf.path, value, false, leaf.location...)
			}
		case runtimeCredentialFreeText:
			if textHasReservedRuntimeSecretReference(value) ||
				(!isExecutionPlanSchemedSecretReference(value) && runtimeFreeTextSecretBearing(leaf.key, value, leaf.capability)) {
				add(leaf.path, value, false, leaf.location...)
			}
		}
	}
}
