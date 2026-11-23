package engine

import (
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"sync"

	"github.com/jasonczech/apexload/pkg/dsl"
)

// Script-sourced run-evidence redaction.
//
// Nothing an import writes into a stored script is ever rewritten, masked, or
// replaced by a stub: the durable script stays byte-exact and runnable. This file
// governs only the OTHER half — whether the values that script carries are also
// scrubbed out of the run's OUTPUT (logs, snapshots, reports, archives). The
// interactive (unredacted) debugger shows script-sourced values regardless and
// masks only platform-managed values (see ReplayScript's debugSecretMask).
//
// The operator owns that choice through script.Config.Log.RedactRunEvidence,
// which defaults to leaving script-sourced values visible. A nil pointer means
// "not set", so read it as off.
//
// Two invariants hold regardless of the setting:
//
//   - Platform-managed values (anything a {{secret.NAME}} reference resolves to
//     through the project secret store, plus the composite spellings derived from
//     them) are ALWAYS registered. The setting never reaches them.
//   - The setting never fails a run. Script-sourced values are best effort: when
//     they would exceed a matcher bound, the script-sourced contribution is
//     dropped and the drop is recorded on the run (RunResult.Warnings,
//     MultiGroupRunResult.Warnings, and the engines' drop accessors), while every
//     platform-managed value keeps its existing fail-closed behaviour.

// scriptSourcedRedactionDroppedWarning is the operator-facing explanation used
// wherever a bound forces the best-effort contribution to be abandoned.
const scriptSourcedRedactionDroppedWarning = "script-sourced run-evidence redaction was dropped: " +
	"the credential values retained by this script exceed the runtime matcher limit; " +
	"platform-managed secrets remain redacted"

// ScriptRedactsRunEvidence exposes the explicit operator setting
// script.Config.Log.RedactRunEvidence (default false when nil). It gates every
// script-sourced credential contribution to run-output redaction (literal DSL
// values, imported credentials, resolved action credentials) and non-secret
// run-evidence policy consumers such as business-key digest-only archiving.
// Platform-managed secret-store values are redacted regardless of this flag.
func ScriptRedactsRunEvidence(script *dsl.Script) bool {
	return scriptRedactsRunEvidence(script)
}

// scriptRedactsRunEvidence reports whether script-sourced credential values
// participate in run-output redaction: only when the operator explicitly set
// config.log.redact_run_evidence to true.
func scriptRedactsRunEvidence(script *dsl.Script) bool {
	return script != nil && logConfigRedactsRunEvidence(script.Config.Log)
}

func logConfigRedactsRunEvidence(logCfg dsl.LogConfig) bool {
	return logCfg.RedactRunEvidence != nil && *logCfg.RedactRunEvidence
}

// RuntimeProtocolAuthCompositeValues exposes derived protocol auth composite
// spellings (such as Basic auth, SASL PLAIN/LOGIN, DSN passwords, and browser
// storage-state secrets) so distributed staging can attach them to preflight
// redaction before building VUsers.
func RuntimeProtocolAuthCompositeValues(script *dsl.Script, resolver SecretResolver) []string {
	return runtimeProtocolAuthCompositeValues(script, resolver)
}

// runtimeSecretValuesForScript is the one static, per-run credential chokepoint.
// engine.New, NewMultiGroup, ReplayScript, and RunScriptShakeoutWithSecretResolver
// were four byte-identical copies of this sequence; they now all call it.
//
// platformManaged carries whatever the caller already snapshotted from the secret
// resolver. The returned platform-managed slice adds the composite spellings that
// only exist once protocol config is built. The returned script-sourced slice
// holds the literal credentials extracted from the script, and is nil unless
// the script sets config.log.redact_run_evidence to true.
//
// The third return is the value-free result of the same locator walk, and every
// caller MUST pass it to each VUser it builds (VUser.importedCredentialInspection).
// The walk is the only source of the authored template expressions that the
// run-time producers resolve, and a VUser that is not handed it would repeat the
// whole walk per VUser.
func runtimeSecretValuesForScript(
	script *dsl.Script,
	resolver SecretResolver,
	platformManaged []string,
) ([]string, []string, *importedCredentialInspection, error) {
	// A short typed override user name is identity, not a secret: it stays
	// sealed for storage but is not matched as a bare substring. Its pair
	// composites below are still registered.
	platformManaged = dropShortIdentityOverrideSecretValues(script, resolver, platformManaged)
	platformManaged = append(platformManaged, runtimeProtocolAuthCompositeValues(script, resolver)...)
	scriptSourced, plan, err := inspectImportedCredentials(script)
	if err != nil {
		return nil, nil, nil, err
	}
	inspection := &importedCredentialInspection{plan: plan}
	if !scriptRedactsRunEvidence(script) {
		return platformManaged, nil, inspection, nil
	}
	return platformManaged, scriptSourced, inspection, nil
}

// buildRuntimeSecretRedaction installs the platform-managed matcher first, then
// layers the best-effort script-sourced values onto it.
//
// Ordering is load-bearing twice over: a literal registered by both origins stays
// platform-managed, and a script-sourced overflow can be abandoned without
// disturbing the platform-managed matcher that was already built. The bool
// reports that the script-sourced contribution was dropped.
func buildRuntimeSecretRedaction(
	base *RedactionConfig,
	platformManaged []string,
	scriptSourced []string,
) (*RedactionConfig, bool, error) {
	config, err := WithSecretValueRedactionChecked(base, platformManaged)
	if err != nil {
		return nil, false, err
	}
	if len(scriptSourced) == 0 {
		return config, false, nil
	}
	extended, err := WithScriptSourcedSecretValueRedaction(config, scriptSourced)
	if err != nil {
		return config, true, nil //nolint:nilerr // script-sourced values that do not fit are dropped and reported by the bool
	}
	return extended, false, nil
}

// buildBoundedRuntimeSecretRedaction is the multi-group form. The aggregate
// matcher budget shared by every group still fails NewMultiGroup closed for
// platform-managed values; script-sourced values are dropped instead, because
// turning the opt-in redact_run_evidence setting on must never turn a run that
// passes today into a failure.
func buildBoundedRuntimeSecretRedaction(
	platformManaged []string,
	scriptSourced []string,
	remainingBytes int,
) (*RedactionConfig, bool, error) {
	config, err := WithSecretValueRedactionChecked(nil, platformManaged)
	if err != nil {
		return nil, false, err
	}
	if config != nil && config.runtimePatternBytes > remainingBytes {
		return nil, false, errors.New("multi-group runtime secret redaction exceeds the aggregate matcher limit")
	}
	if len(scriptSourced) == 0 {
		return config, false, nil
	}
	extended, err := WithScriptSourcedSecretValueRedaction(config, scriptSourced)
	if err != nil || (extended != nil && extended.runtimePatternBytes > remainingBytes) {
		return config, true, nil //nolint:nilerr // script-sourced values that do not fit are dropped and reported by the bool
	}
	return extended, false, nil
}

// warnScriptSourcedRedactionDropped writes the drop to the process log. The
// values themselves are never logged; only the fact and the scope are. Run
// paths also record it in their scriptSourcedRedactionNotices so the run result
// carries it.
func warnScriptSourcedRedactionDropped(attrs ...any) {
	slog.Warn(scriptSourcedRedactionDroppedWarning, attrs...)
}

// scriptSourcedRedactionNotices is one run's record of the scopes (groups)
// whose script-sourced run-evidence redaction was dropped on a matcher bound,
// whether while building the run matcher or later in a VUser. It is shared by
// the engine and every VUser it builds, deduplicated per scope, and safe for
// concurrent use. A nil receiver records nothing.
type scriptSourcedRedactionNotices struct {
	mu sync.Mutex
	// singleScope folds every scope into one: a single-script Engine has no
	// groups to name.
	singleScope bool
	seen        map[string]struct{}
	// onRecord, when set, is told each scope the first time it is recorded, so
	// a caller (a run's live status, a generator's archive) learns of a drop
	// that happens mid-run without polling. It is called without n.mu held.
	onRecord func(scope string)
}

func newScriptSourcedRedactionNotices(singleScope bool) *scriptSourcedRedactionNotices {
	return &scriptSourcedRedactionNotices{singleScope: singleScope, seen: map[string]struct{}{}}
}

func (n *scriptSourcedRedactionNotices) record(scope string) {
	if n == nil {
		return
	}
	if n.singleScope {
		scope = ""
	}
	n.mu.Lock()
	_, known := n.seen[scope]
	n.seen[scope] = struct{}{}
	onRecord := n.onRecord
	n.mu.Unlock()
	if !known && onRecord != nil {
		onRecord(scope)
	}
}

// scopes returns the recorded scopes, sorted.
func (n *scriptSourcedRedactionNotices) scopes() []string {
	if n == nil {
		return nil
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if len(n.seen) == 0 {
		return nil
	}
	out := make([]string, 0, len(n.seen))
	for scope := range n.seen {
		out = append(out, scope)
	}
	sort.Strings(out)
	return out
}

// warnings renders the recorded drops as run warnings.
func (n *scriptSourcedRedactionNotices) warnings() []string {
	return ScriptSourcedRedactionDroppedWarnings(n.scopes())
}

// ScriptSourcedRedactionDroppedWarnings renders one operator-facing run warning
// per group whose script-sourced run-evidence redaction was dropped. An empty
// group name means the run's only script.
func ScriptSourcedRedactionDroppedWarnings(groups []string) []string {
	if len(groups) == 0 {
		return nil
	}
	out := make([]string, 0, len(groups))
	for _, group := range groups {
		scope := ""
		if group != "" {
			scope = fmt.Sprintf(" for group %q", group)
		}
		out = append(out, "Run-evidence redaction of script values was not applied"+scope+
			": the script's credential values exceed the redaction matcher limit, so they may appear in logs, snapshots and reports. "+
			"Secret-store values remain redacted.")
	}
	return out
}

// BuildForcedSupportBundleRedaction constructs a fail-closed RedactionConfig for
// administrator support diagnostic bundles. Regardless of whether any script
// leaves config.log.redact_run_evidence unset or false, it registers all
// platform-managed secrets, derived protocol auth composite values, and every
// script-sourced literal, imported, recorded-state, and protected-import-source
// credential across scripts. Unlike live run execution, any nil script,
// corrupted credential locator, malformed protected envelope, or matcher bound
// overflow returns a non-nil error so the caller withholds diagnostics rather
// than emitting partially scrubbed output.
func BuildForcedSupportBundleRedaction(
	base *RedactionConfig,
	scripts []*dsl.Script,
	resolver SecretResolver,
	platformSecrets []string,
) (*RedactionConfig, error) {
	if base.publicationUnavailable() {
		return nil, errors.New("support bundle redaction base configuration is unavailable")
	}

	platformManaged := append([]string(nil), platformSecrets...)
	var scriptSourced []string

	for index, script := range scripts {
		if script == nil {
			return nil, fmt.Errorf("support bundle redaction script[%d] is nil", index)
		}
		platformManaged = append(platformManaged, runtimeProtocolAuthCompositeValues(script, resolver)...)

		runtimeValues, _, err := inspectImportedCredentialsWithOptions(script, false, false)
		if err != nil {
			return nil, fmt.Errorf("support bundle inspect script[%d] credentials: %w", index, err)
		}
		strictValues, _, err := inspectImportedCredentialsWithOptions(script, false, true)
		if err != nil {
			return nil, fmt.Errorf("support bundle verify script[%d] credential locators: %w", index, err)
		}
		protectedCollector := importedCredentialCollector{
			resolved:       true,
			strictLocators: true,
			seen:           make(map[string]struct{}),
		}
		if err := protectedCollector.collectProtectedImportSourceCredentials(script); err != nil {
			return nil, fmt.Errorf("support bundle inspect script[%d] protected import credentials: %w", index, err)
		}

		scriptSourced = append(scriptSourced, runtimeValues...)
		scriptSourced = append(scriptSourced, strictValues...)
		scriptSourced = append(scriptSourced, protectedCollector.values...)
	}

	mergedPlatform, mergedScript := mergedRuntimeSecretValuesByOrigin(base, platformManaged, scriptSourced, true)
	cleanBase := cloneRedactionPolicy(base)
	cleanBase.authoredEvidenceVisible = false
	cleanBase.consoleShapesVisible = false

	config, err := WithSecretValueRedactionChecked(cleanBase, mergedPlatform)
	if err != nil {
		return nil, fmt.Errorf("support bundle platform secret redaction: %w", err)
	}
	if len(mergedScript) > 0 {
		config, err = WithScriptSourcedSecretValueRedaction(config, mergedScript)
		if err != nil {
			return nil, fmt.Errorf("support bundle script-sourced credential redaction: %w", err)
		}
	}
	return config, nil
}
