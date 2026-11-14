package api

// Apply to groups never copies credentials between groups (decision R3). The
// native protocol sections (keepTargetProtocolCredentials) and SOAP
// (keepTargetSOAPCredentials) have their own helpers; this file covers the
// remaining sections that hold credentials: http, base_url, browser_config and
// java_vuser. Each copied credential leaf is left out: the target keeps the
// value its own prior override set, or keeps inheriting it from its script or
// the scenario root. The paths left out are reported to the caller.

import (
	"fmt"
	"reflect"
	"slices"
	"strings"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/javarunner"
)

// runtimeCredentialCarrierGroups are the leaves that together carry one
// credential. A copy withholds a group as a unit: when the source holds any
// of its credential carriers, every member is left out, so a target whose own
// credential sits in a sibling field (a Kafka secret name where the source
// has an inline password) keeps it instead of having that field cleared by
// the copy, and a target's username is never paired with the source's
// password.
var runtimeCredentialCarrierGroups = [][]string{
	{"kafka.sasl_username", "kafka.sasl_password", "kafka.sasl_password_secret"},
	{"kafka.oauth.client_secret", "kafka.oauth.client_secret_ref"},
	{"database.dsn", "database.dsn_secret"},
	{"eventhubs.connection_string", "eventhubs.connection_string_secret"},
	{"jms.username", "jms.password"},
	{"network.username", "network.password"},
	{"http.auth.username", "http.auth.password", "http.auth.token"},
	{"http.proxy.username", "http.proxy.password"},
	{"browser.http_credentials.username", "browser.http_credentials.password"},
	{"browser.proxy.username", "browser.proxy.password"},
}

// withRuntimeCredentialCarrierGroups adds every member of a carrier group to
// paths when a member is already a credential path or a non-identity member
// holds a value (a valid secret name names the source's credential).
func withRuntimeCredentialCarrierGroups(paths []string, leaves []runtimeCredentialLeaf) []string {
	byPath := map[string]runtimeCredentialLeaf{}
	for _, leaf := range leaves {
		byPath[leaf.fieldPath] = leaf
	}
	for _, group := range runtimeCredentialCarrierGroups {
		triggered := false
		for _, member := range group {
			if slices.Contains(paths, member) {
				triggered = true
				break
			}
			if leaf, ok := byPath[member]; ok && leaf.kind != runtimeCredentialIdentity && strings.TrimSpace(leaf.get()) != "" {
				triggered = true
				break
			}
		}
		if !triggered {
			continue
		}
		for _, member := range group {
			if _, ok := byPath[member]; ok && !slices.Contains(paths, member) {
				paths = append(paths, member)
			}
		}
	}
	return paths
}

// runtimeCredentialCarrierParents are the carrier groups whose parent struct
// holds that credential and the settings that only describe it (the auth type,
// domain and hosts; the origin it is sent to): when the source holds no
// credential there, the target keeps the whole parent, so the source's auth
// type is never paired with the target's credential.
var runtimeCredentialCarrierParents = map[string]struct {
	path string
	typ  reflect.Type
}{
	"http.auth.username":                {"http.auth", reflect.TypeOf(dsl.AuthConfig{})},
	"browser.http_credentials.username": {"browser.http_credentials", reflect.TypeOf(dsl.BrowserHTTPCredentials{})},
}

// runtimeCredentialCarrierSettings are the settings that travel with a
// carrier group in an empty-source keep: a target that keeps its SASL
// credentials keeps the mechanism they log in with.
var runtimeCredentialCarrierSettings = map[string][]string{
	"kafka.sasl_username":       {"kafka.sasl_mechanism"},
	"kafka.oauth.client_secret": {"kafka.sasl_mechanism"},
}

// runtimeEmptySourceCredentialKeepPaths lists the credentials of a copied
// section (prefix) that the source leaves empty but the target holds: a
// carrier group of which the copy (nextCfg) holds no member and paths names
// none. Copying the empty group would clear the target's credential, so the
// group and the settings that describe it are kept like a withheld
// credential: priorCovers reports a path the target's own prior row sets
// (kept when it holds a value), and a path the prior row does not set is kept
// when an inherited layer holds a value. A parent the prior row lists leaf by
// leaf is kept leaf by leaf, so the target keeps its own leaves and keeps
// inheriting the others.
func runtimeEmptySourceCredentialKeepPaths(prefix string, paths []string, nextCfg dsl.ScriptConfig, priorCovers func(string) bool, priorCfg dsl.ScriptConfig, inheritedCfgs []dsl.ScriptConfig) []string {
	targetHolds := func(path string) bool {
		if priorCovers(path) {
			return runtimeConfigPathHasValue(priorCfg, path)
		}
		for _, cfg := range inheritedCfgs {
			if runtimeConfigPathHasValue(cfg, path) {
				return true
			}
		}
		return false
	}
	var keep []string
	for _, group := range runtimeCredentialCarrierGroups {
		if overrideFieldTopSection(group[0]) != prefix {
			continue
		}
		sourceHolds, targetHoldsCredential := false, false
		for _, member := range group {
			if slices.Contains(paths, member) || runtimeConfigPathHasValue(nextCfg, member) {
				sourceHolds = true
				break
			}
			targetHoldsCredential = targetHoldsCredential || targetHolds(member)
		}
		if sourceHolds || !targetHoldsCredential {
			continue
		}
		candidates := append(slices.Clone(group), runtimeCredentialCarrierSettings[group[0]]...)
		if parent, ok := runtimeCredentialCarrierParents[group[0]]; ok {
			candidates = []string{parent.path}
			if !priorCovers(parent.path) {
				leaves := overrideFieldPathsExcluding(parent.typ, parent.path, nil)
				if slices.ContainsFunc(leaves, priorCovers) {
					candidates = leaves
				}
			}
		}
		for _, path := range candidates {
			if targetHolds(path) && !slices.Contains(keep, path) {
				keep = append(keep, path)
			}
		}
	}
	return keep
}

// runtimeInheritedConfigs projects the target's inherited layers into script
// configs for runtimeEmptySourceCredentialKeepPaths.
func runtimeInheritedConfigs(targets []*RuntimeSettingsOverride) []dsl.ScriptConfig {
	cfgs := make([]dsl.ScriptConfig, 0, len(targets))
	for _, target := range targets {
		if target != nil {
			cfgs = append(cfgs, overrideToScriptConfig(target))
		}
	}
	return cfgs
}

// runtimeCopyCredentialPrefix is the override_fields section a copied field's
// credential leaves live under.
var runtimeCopyCredentialPrefix = map[string]string{
	"http":           "http",
	"base_url":       "base_url",
	"browser_config": "browser",
}

// runtimeCopyCredentialLeaves lists the credential-capable strings of a
// copied http, base_url or browser_config field, classified like the native
// protocol leaves and matching what the protect pass seals and the masked
// read hides. A list element's fieldPath is the whole list: override_fields
// cannot address one element.
func runtimeCopyCredentialLeaves(o *RuntimeSettingsOverride, field string) []runtimeCredentialLeaf {
	if o == nil {
		return nil
	}
	var leaves []runtimeCredentialLeaf
	switch field {
	case "base_url":
		leaves = append(leaves, stringLeaf("base_url", runtimeCredentialURL, &o.BaseURL, "base_url"))
	case "http":
		h := o.HTTP
		if h == nil {
			return nil
		}
		username := stringLeaf("http.auth.username", runtimeCredentialIdentity, &h.Auth.Username, "http", "auth", "username")
		username.active = h.Auth.Type != "" || h.Auth.Password != "" || h.Auth.Token != ""
		leaves = append(leaves,
			username,
			stringLeaf("http.auth.password", runtimeCredentialSecret, &h.Auth.Password, "http", "auth", "password"),
			stringLeaf("http.auth.token", runtimeCredentialSecret, &h.Auth.Token, "http", "auth", "token"),
			stringLeaf("http.proxy.url", runtimeCredentialURL, &h.Proxy.URL, "http", "proxy", "url"),
			stringLeaf("http.proxy.pac_url", runtimeCredentialURL, &h.Proxy.PACURL, "http", "proxy", "pac_url"),
			stringLeaf("http.proxy.username", runtimeCredentialSecret, &h.Proxy.Username, "http", "proxy", "username"),
			stringLeaf("http.proxy.password", runtimeCredentialSecret, &h.Proxy.Password, "http", "proxy", "password"),
		)
		leaves = append(leaves, stringMapLeaves("http.default_headers", runtimeCredentialHeader, h.DefaultHeaders, "http", "default_headers")...)
		for index := range h.DefaultHeaderList {
			header := &h.DefaultHeaderList[index]
			leaf := stringLeaf(fmt.Sprintf("http.default_header_list.%d", index), runtimeCredentialHeader, &header.Value, "http", "default_header_list", index, "value")
			leaf.fieldPath = "http.default_header_list"
			leaf.key = header.Name
			leaves = append(leaves, leaf)
		}
	case "browser_config":
		b := o.BrowserConfig
		if b == nil {
			return nil
		}
		leaves = append(leaves,
			stringLeaf("browser.http_credentials.username", runtimeCredentialSecret, &b.HTTPCredentials.Username, "browser_config", "http_credentials", "username"),
			stringLeaf("browser.http_credentials.password", runtimeCredentialSecret, &b.HTTPCredentials.Password, "browser_config", "http_credentials", "password"),
			stringLeaf("browser.proxy.server", runtimeCredentialURL, &b.Proxy.Server, "browser_config", "proxy", "server"),
			stringLeaf("browser.proxy.username", runtimeCredentialSecret, &b.Proxy.Username, "browser_config", "proxy", "username"),
			stringLeaf("browser.proxy.password", runtimeCredentialSecret, &b.Proxy.Password, "browser_config", "proxy", "password"),
			stringLeaf("browser.storage_state", runtimeCredentialSecret, &b.StorageState, "browser_config", "storage_state"),
		)
		for index := range b.ClientCertificates {
			leaf := stringLeaf(fmt.Sprintf("browser.client_certificates.%d.passphrase", index), runtimeCredentialSecret, &b.ClientCertificates[index].Passphrase, "browser_config", "client_certificates", index, "passphrase")
			leaf.fieldPath = "browser.client_certificates"
			leaves = append(leaves, leaf)
		}
		if session := b.Session; session != nil {
			for index := range session.Identities {
				identity := &session.Identities[index]
				for _, part := range []struct {
					name  string
					value *string
				}{{"password", &identity.Password}, {"storage_state", &identity.StorageState}} {
					leaf := stringLeaf(fmt.Sprintf("browser.session.identities.%d.%s", index, part.name), runtimeCredentialSecret, part.value, "browser_config", "session", "identities", index, part.name)
					leaf.fieldPath = "browser.session.identities"
					leaves = append(leaves, leaf)
				}
			}
			if session.JWT != nil {
				leaves = append(leaves, stringLeaf("browser.session.jwt.private_key", runtimeCredentialSecret, &session.JWT.PrivateKey, "browser_config", "session", "jwt", "private_key"))
			}
		}
	}
	return leaves
}

// runtimeCopyCredentialFieldPaths lists the override_fields paths of the
// credentials a copied field of o holds, which apply-to-groups never copies.
func runtimeCopyCredentialFieldPaths(o *RuntimeSettingsOverride, field string) []string {
	if isRuntimeProtocolOverrideSection(field) {
		return runtimeProtocolCredentialFieldPaths(o, field)
	}
	switch field {
	case "soap":
		var paths []string
		if token := soapUsernameTokenOf(o); token != nil {
			if token.Username != "" {
				paths = append(paths, soapCredentialFieldPaths[0])
			}
			if token.Password != "" {
				paths = append(paths, soapCredentialFieldPaths[1])
			}
		}
		return paths
	case "java_vuser":
		if o == nil || o.JavaVuser == nil {
			return nil
		}
		for _, parameter := range o.JavaVuser.AdditionalVMParameters {
			if javaVMParameterCarriesCredential(parameter) {
				return []string{"java_vuser.additional_vm_parameters"}
			}
		}
		return nil
	}
	if _, ok := runtimeCopyCredentialPrefix[field]; !ok {
		return nil
	}
	return runtimeCredentialFieldPathsOf(runtimeCopyCredentialLeaves(o, field))
}

// javaVMParameterCarriesCredential reports a JVM argument the masked read
// hides: a credential-named system property (whatever its value, references
// included) or credential material in the value.
func javaVMParameterCarriesCredential(parameter string) bool {
	return javarunner.ContainsSensitiveVMParameterValue(parameter) || textHasReservedRuntimeSecretReference(parameter)
}

// runtimeCopySectionConfig projects a copied field of o into a ScriptConfig
// holding only that section, so override_fields paths address it.
func runtimeCopySectionConfig(o *RuntimeSettingsOverride, field string) (dsl.ScriptConfig, bool) {
	var cfg dsl.ScriptConfig
	if o == nil {
		return cfg, false
	}
	switch field {
	case "base_url":
		cfg.BaseURL = o.BaseURL
		return cfg, true
	case "http":
		if o.HTTP == nil {
			return cfg, false
		}
		cfg.HTTP = *cloneViaJSON(o.HTTP)
		return cfg, true
	case "browser_config":
		if o.BrowserConfig == nil {
			return cfg, false
		}
		cfg.Browser = *cloneViaJSON(o.BrowserConfig)
		return cfg, true
	}
	return cfg, false
}

// runtimeCopySectionValue is the section of cfg a copied field owns.
func runtimeCopySectionValue(cfg *dsl.ScriptConfig, field string) reflect.Value {
	switch field {
	case "http":
		return reflect.ValueOf(&cfg.HTTP).Elem()
	case "browser_config":
		return reflect.ValueOf(&cfg.Browser).Elem()
	}
	return reflect.Value{}
}

// keepTargetCopiedCredentials keeps the credential leaves of a copied http,
// base_url, browser_config or java_vuser field out of an apply-to-groups copy,
// as keepTargetProtocolCredentials does for the native protocol sections. A
// credential the target's own prior override set is kept: it was sealed for
// this group. Every other credential leaf is left out of the row, whose
// override_fields then cover the copied section except those leaves, so the
// target keeps inheriting them from its script or the scenario root. A list
// holding a credential (default_header_list, client_certificates, session
// identities, JVM arguments) is left out whole. inheritedTargets (the target's
// script and the scenario root) name the map keys the copy must clear when it
// lists a map key by key. It returns the paths left out of the copy.
func keepTargetCopiedCredentials(next, prior *RuntimeSettingsOverride, field string, inheritedTargets ...*RuntimeSettingsOverride) (*RuntimeSettingsOverride, []string) {
	if next == nil {
		return next, nil
	}
	paths := runtimeCopyCredentialFieldPaths(next, field)
	if field == "java_vuser" {
		if len(paths) == 0 {
			return next, nil
		}
		return keepTargetJavaVMParameters(next, prior), paths
	}
	prefix, copiesCredentials := runtimeCopyCredentialPrefix[field]
	nextCfg, present := runtimeCopySectionConfig(next, field)
	if !copiesCredentials || !present {
		return next, nil
	}
	priorCfg, priorOwns := runtimeCopySectionConfig(prior, field)
	priorFields := resolveEffectiveOverrideFields(prior)
	priorCovers := func(path string) bool { return priorOwns && overrideFieldsCoverPath(priorFields, path) }
	kept := runtimeEmptySourceCredentialKeepPaths(prefix, paths, nextCfg, priorCovers, priorCfg, runtimeInheritedConfigs(inheritedTargets))
	if len(paths) == 0 && len(kept) == 0 {
		return next, nil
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
	switch field {
	case "base_url":
		next.BaseURL = nextCfg.BaseURL
	case "http":
		next.HTTP = cloneViaJSON(&nextCfg.HTTP)
	case "browser_config":
		next.BrowserConfig = cloneViaJSON(&nextCfg.Browser)
	}
	if len(inherited) == 0 {
		return next, paths
	}
	if field == "base_url" {
		// An empty v1 base_url inherits; a partial row inherits a path it
		// does not list.
		if len(next.OverrideFields) > 0 {
			next.OverrideFields = slices.DeleteFunc(resolveEffectiveOverrideFields(next), func(path string) bool { return path == "base_url" })
		}
		return next, paths
	}
	if len(next.OverrideFields) == 0 {
		// The row switches from v1 to partial semantics: drop the compact
		// aliases v1 ignores beside their section so it applies exactly what
		// the v1 row applied.
		dropV1ShadowedRuntimeAliases(next)
	}
	fields := make([]string, 0, 8)
	for _, path := range resolveEffectiveOverrideFields(next) {
		if overrideFieldTopSection(path) != prefix {
			fields = append(fields, path)
		}
	}
	targets := make([]reflect.Value, 0, len(inheritedTargets)+1)
	for _, target := range append([]*RuntimeSettingsOverride{prior}, inheritedTargets...) {
		if targetCfg, ok := runtimeCopySectionConfig(target, field); ok {
			targets = append(targets, runtimeCopySectionValue(&targetCfg, field))
		}
	}
	next.OverrideFields = append(fields, overrideFieldPathsExcludingValue(runtimeCopySectionValue(&nextCfg, field), prefix, inherited, targets...)...)
	return next, paths
}

// keepTargetJavaVMParameters leaves JVM arguments that carry a credential out
// of a java_vuser copy: the target keeps the arguments its own prior override
// set, or keeps inheriting its script's. A v1 java_vuser row merges field by
// field and an empty list inherits, so only a partial row lists the fields.
func keepTargetJavaVMParameters(next, prior *RuntimeSettingsOverride) *RuntimeSettingsOverride {
	const path = "java_vuser.additional_vm_parameters"
	java := *next.JavaVuser
	java.AdditionalVMParameters = nil
	priorOwns := prior != nil && prior.JavaVuser != nil && len(prior.JavaVuser.AdditionalVMParameters) > 0 &&
		overrideFieldsCoverPath(resolveEffectiveOverrideFields(prior), path)
	if priorOwns {
		java.AdditionalVMParameters = append([]string(nil), prior.JavaVuser.AdditionalVMParameters...)
	}
	next.JavaVuser = &java
	if len(next.OverrideFields) == 0 || priorOwns {
		return next
	}
	fields := make([]string, 0, 8)
	for _, field := range resolveEffectiveOverrideFields(next) {
		switch {
		case field == "java_vuser":
			fields = append(fields, overrideFieldPathsExcluding(reflect.TypeOf(RuntimeJavaVuserOverride{}), "java_vuser", map[string]bool{path: true})...)
		case field == path:
		default:
			fields = append(fields, field)
		}
	}
	next.OverrideFields = fields
	return next
}
