package engine

import (
	"strings"

	"github.com/jasonczech/apexload/pkg/dsl"
)

// RuntimeOverrideSecretPrefix starts every controller-reserved secret name the
// API seals a typed runtime-override credential under. pkg/api uses the same
// constant.
const RuntimeOverrideSecretPrefix = "APEX_RUNTIME_OVERRIDE_"

// MinBareIdentityRedactionBytes is the shortest typed override user name the
// exact-value matcher registers on its own. The controller seals a user name
// typed as an override together with its password, so the value stays out of
// stored state, but a user name is identity, not a secret: registered as a
// bare substring, "app" or "admin" rewrites "application/json" and every
// "admin" in a URL. The Basic, SASL and integrated-auth composites built from
// the pair are registered regardless, and so is the password.
const MinBareIdentityRedactionBytes = 8

// runtimeIdentitySecretPaths are the slash paths (as the secret-reference walk
// spells them) of the user-name fields a runtime override writes.
var runtimeIdentitySecretPaths = []string{
	"/config/http/auth/username",
	dsl.HTTPProxyUsernamePath,
	"/config/soap/ws_security/username_token/username",
	"/config/browser/http_credentials/username",
	dsl.BrowserProxyUsernamePath,
	"/config/kafka/sasl_username",
	"/config/jms/username",
	"/config/network/username",
}

// shortIdentityOnlyOverrideSecretValues returns the resolved values of the
// controller-reserved names the script references only in user-name fields and
// that are shorter than MinBareIdentityRedactionBytes. A value that any other
// referenced name also resolves to (a password equal to the user name, a
// project secret) is never returned. Project-secret names are never exempt:
// secret-store values are always hidden.
func shortIdentityOnlyOverrideSecretValues(script *dsl.Script, resolve func(string) (string, bool)) map[string]struct{} {
	if script == nil || resolve == nil {
		return nil
	}
	required, err := RequiredSecretNames(script)
	if err != nil || len(required) == 0 {
		return nil
	}
	elsewhere, err := executableSecretNames(script, append(dsl.InactiveProxyCredentialPaths(script), runtimeIdentitySecretPaths...), secretValueKeys)
	if err != nil {
		return nil
	}
	usedElsewhere := make(map[string]struct{}, len(elsewhere))
	for _, name := range elsewhere {
		usedElsewhere[name] = struct{}{}
	}
	short := map[string]struct{}{}
	kept := map[string]struct{}{}
	for _, name := range required {
		value, ok := resolve(name)
		if !ok || value == "" {
			continue
		}
		_, otherUse := usedElsewhere[name]
		if !otherUse && strings.HasPrefix(name, RuntimeOverrideSecretPrefix) && len(value) < MinBareIdentityRedactionBytes {
			short[value] = struct{}{}
			continue
		}
		kept[value] = struct{}{}
	}
	for value := range kept {
		delete(short, value)
	}
	if len(short) == 0 {
		return nil
	}
	return short
}

// WithoutShortIdentityOverrideSecrets returns values (logical name to
// resolved value) without the entries shortIdentityOnlyOverrideSecretValues
// exempts, for callers that register sealed override values in a matcher of
// their own. The input map is not modified.
func WithoutShortIdentityOverrideSecrets(script *dsl.Script, values map[string]string) map[string]string {
	if len(values) == 0 {
		return values
	}
	short := shortIdentityOnlyOverrideSecretValues(script, func(name string) (string, bool) {
		value, ok := values[name]
		return value, ok
	})
	if len(short) == 0 {
		return values
	}
	filtered := make(map[string]string, len(values))
	for name, value := range values {
		if _, exempt := short[value]; exempt {
			continue
		}
		filtered[name] = value
	}
	return filtered
}

// dropShortIdentityOverrideSecretValues removes the exempt values from a
// snapshotted platform-managed value list.
func dropShortIdentityOverrideSecretValues(script *dsl.Script, resolver SecretResolver, values []string) []string {
	if resolver == nil || len(values) == 0 {
		return values
	}
	short := shortIdentityOnlyOverrideSecretValues(script, resolver.Resolve)
	if len(short) == 0 {
		return values
	}
	kept := make([]string, 0, len(values))
	for _, value := range values {
		if _, exempt := short[value]; !exempt {
			kept = append(kept, value)
		}
	}
	return kept
}
