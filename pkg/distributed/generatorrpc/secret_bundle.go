package generatorrpc

import (
	"fmt"
	"strings"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/engine"
)

const (
	MaxAssignmentSecrets          = 256
	MaxAssignmentSecretNameBytes  = engine.MaxLogicalSecretNameBytes
	MaxAssignmentSecretValueBytes = 64 << 10
	MaxAssignmentSecretBytes      = 1 << 20
)

// ValidateSecretBundle applies the same admission limits on both controller and
// generator boundaries. Errors identify only the logical name or index and
// never include credential values, lengths, hashes, or excerpts.
func ValidateSecretBundle(bundle map[string]string) error {
	if len(bundle) > MaxAssignmentSecrets {
		return fmt.Errorf("secret bundle exceeds %d entries", MaxAssignmentSecrets)
	}
	total := 0
	for name, value := range bundle {
		name = strings.TrimSpace(name)
		if name == "" || len(name) > MaxAssignmentSecretNameBytes || !validSecretBundleName(name) {
			return fmt.Errorf("secret bundle contains an invalid logical name")
		}
		if value == "" || len(value) > MaxAssignmentSecretValueBytes {
			return fmt.Errorf("secret bundle value for %q is empty or exceeds the runtime limit", name)
		}
		total += len(name) + len(value)
		if total > MaxAssignmentSecretBytes {
			return fmt.Errorf("secret bundle exceeds %d bytes", MaxAssignmentSecretBytes)
		}
	}
	return nil
}

// validSecretBundleName accepts a logical secret name or a bound value key
// (NAME:field). A generator without FeatureSecretBundleBoundValuesV1 rejects
// a bound value key here, which keeps an older generator failing closed.
func validSecretBundleName(name string) bool {
	if engine.ValidLogicalSecretName(name) {
		return true
	}
	return engine.IsSecretBoundValueKey(name)
}

func cloneSecretBundle(bundle map[string]string) map[string]string {
	if len(bundle) == 0 {
		return nil
	}
	cloned := make(map[string]string, len(bundle))
	for name, value := range bundle {
		cloned[name] = value
	}
	return cloned
}

// secretBundleValues lists the bundle values to register as platform-managed
// redaction material. A short sealed runtime-override value used only as an
// identity (a user name such as "app") is left out, exactly as the engine's
// own matcher leaves it out (engine.WithoutShortIdentityOverrideSecrets): the
// inbound redaction config is merged back into the engine's platform-managed
// set, so registering it here would undo that exemption on generators.
//
// Bound value keys (NAME:field) are skipped: bound values are plain values,
// such as a user name, and are never redaction material.
func secretBundleValues(script *dsl.Script, bundle map[string]string) []string {
	bundle = engine.WithoutShortIdentityOverrideSecrets(script, bundle)
	if len(bundle) == 0 {
		return nil
	}
	values := make([]string, 0, len(bundle))
	for name, value := range bundle {
		if value != "" && !engine.IsSecretBoundValueKey(name) {
			values = append(values, value)
		}
	}
	return values
}

func secretBundleResolver(bundle map[string]string) engine.SecretResolver {
	if len(bundle) == 0 {
		return nil
	}
	values := cloneSecretBundle(bundle)
	return engine.SecretResolverFunc(func(name string) (string, bool) {
		value, ok := values[name]
		return value, ok
	})
}

func validateAssignmentSecretReferences(referenced []string, bundle map[string]string) error {
	return validateAssignmentSecretBundle(referenced, referenced, bundle)
}

// validateAssignmentSecretBundle requires every required name
// (engine.RequiredSecretNames) and admits only referenced names. A referenced
// but not required name, such as a proxy credential the current proxy
// settings never send, may be present (the controller bundles a bound
// optional name so generators without secret_bundle_required_only_v1 still
// receive it) but is never demanded.
func validateAssignmentSecretBundle(required, referenced []string, bundle map[string]string) error {
	referenceSet := make(map[string]struct{}, len(referenced)+len(required))
	for _, name := range referenced {
		referenceSet[name] = struct{}{}
	}
	for _, name := range required {
		referenceSet[name] = struct{}{}
		if _, ok := bundle[name]; !ok {
			return fmt.Errorf("secret bundle is missing referenced logical secret %q", name)
		}
	}
	for name := range bundle {
		if _, ok := referenceSet[name]; !ok {
			return fmt.Errorf("secret bundle contains an unreferenced logical secret")
		}
	}
	return nil
}
