package engine

import (
	"context"
	"fmt"

	"github.com/jasonczech/apexload/pkg/dsl"
)

// RunScriptShakeout executes one init-and-action pass for a single script instance.
// Any protocol initialization failure, init failure, or unsuccessful action fails the shakeout.
func RunScriptShakeout(ctx context.Context, groupName string, script *dsl.Script) error {
	return RunScriptShakeoutWithSecretResolver(ctx, groupName, script, nil)
}

// RunScriptShakeoutWithSecretResolver executes a shakeout with an explicitly
// governed secret source. A nil resolver preserves the standalone CLI/runtime
// behavior and resolves from the script's default project-scoped providers.
func RunScriptShakeoutWithSecretResolver(ctx context.Context, groupName string, script *dsl.Script, resolver SecretResolver) error {
	return RunScriptShakeoutWithRunIDAndSecretResolver(ctx, groupName, script, "", resolver)
}

// RunScriptShakeoutWithRunIDAndSecretResolver binds a managed test identity to
// one dry execution pass. Direct callers use RunScriptShakeoutWithSecretResolver
// and leave run.id unavailable, matching their lack of a managed test.
func RunScriptShakeoutWithRunIDAndSecretResolver(ctx context.Context, groupName string, script *dsl.Script, runID string, resolver SecretResolver) error {
	return runScriptShakeout(ctx, groupName, script, runID, resolver, nil)
}

// RunScriptShakeoutWithWarnings is RunScriptShakeoutWithRunIDAndSecretResolver
// that also returns the operator-facing warnings the pass raised without
// failing it, such as script-sourced run-evidence redaction dropped on a
// matcher bound. The warnings are returned whether or not the pass failed and
// never carry credential values.
func RunScriptShakeoutWithWarnings(ctx context.Context, groupName string, script *dsl.Script, runID string, resolver SecretResolver) ([]string, error) {
	notices := newScriptSourcedRedactionNotices(false)
	err := runScriptShakeout(ctx, groupName, script, runID, resolver, notices)
	return notices.warnings(), err
}

func runScriptShakeout(ctx context.Context, groupName string, script *dsl.Script, runID string, resolver SecretResolver, notices *scriptSourcedRedactionNotices) error {
	if script == nil {
		return fmt.Errorf("script is required")
	}
	if err := importExecutionGateError(script, "shakeout"); err != nil {
		return err
	}
	secretResolver := resolver
	if secretResolver == nil {
		secretResolver = defaultSecretResolverForScript(script)
	}
	resolutionCtx, resolutionCancel := WithSecretResolutionBudget(ctx)
	secretResolver, secretValues, err := snapshotReferencedSecretsContext(resolutionCtx, script, secretResolver)
	resolutionCancel()
	if err != nil {
		return fmt.Errorf("inspect script secret references: %s", scrubSensitiveText(err.Error()))
	}
	// One shared chokepoint with engine.New, NewMultiGroup, and ReplayScript; see
	// script_sourced_run_evidence.go.
	secretValues, scriptSourcedValues, importedCredentials, err := runtimeSecretValuesForScript(script, secretResolver, secretValues)
	if err != nil {
		return fmt.Errorf("inspect retained import credentials: %s", scrubSensitiveText(err.Error()))
	}
	redactionConfig, scriptSourcedDropped, err := buildRuntimeSecretRedaction(nil, secretValues, scriptSourcedValues)
	if err != nil {
		return fmt.Errorf("prepare runtime secret redaction: %s", scrubSensitiveText(err.Error()))
	}
	if scriptSourcedDropped {
		warnScriptSourcedRedactionDropped("group", groupName, "script", script.Name)
		notices.record(groupName)
	}
	redactionConfig = ensureDynamicSecretRegistry(redactionConfig)

	proto, err := getProtocolSafely(script.Protocol, redactionConfig)
	if err != nil {
		return fmt.Errorf("protocol init: %s", scrubSensitiveTextWithConfig(err.Error(), redactionConfig))
	}

	// A shakeout runs on the first device of a device list.
	protoConfig, err := withDeviceConfig(buildProtoConfigForRunModeWithSecretResolver(script, "replay", secretResolver), script, 0)
	if err != nil {
		return fmt.Errorf("device list: %s", scrubSensitiveTextWithConfig(err.Error(), redactionConfig))
	}
	bindProtocolRuntimeRedaction(proto, func() *RedactionConfig { return redactionConfig })
	if err := callProtocolInit(ctx, proto, protoConfig, redactionConfig); err != nil {
		runProtocolTeardown(proto, func() *RedactionConfig { return redactionConfig })
		return fmt.Errorf("protocol init: %s", err)
	}
	var vu *VUser
	defer runProtocolTeardown(proto, func() *RedactionConfig {
		if vu != nil {
			return vu.resultPublicationRedactionConfig()
		}
		return redactionConfig
	})

	vu = &VUser{
		ID:                           0,
		Group:                        groupName,
		RunID:                        runID,
		Proto:                        proto,
		Script:                       script,
		Metrics:                      NewMetricsCollector(16),
		Variables:                    make(map[string]string),
		SecretResolver:               secretResolver,
		RedactionConfig:              redactionConfig,
		importedCredentialInspection: importedCredentials,
		redactionNotices:             notices,
	}
	vu.bindRuntimeTextRedactor()
	// Register DSL cleanup as soon as the protocol-backed VUser exists. It runs
	// before the already-deferred protocol teardown and uses an independent,
	// bounded context even when data-source startup, init, or a main action
	// failed/cancelled.
	defer func() {
		teardownCtx, teardownCancel := teardownContext()
		defer teardownCancel()
		for _, action := range script.Teardown {
			_ = runShakeoutAction(teardownCtx, vu, action, "teardown")
		}
	}()

	dataProvider, err := NewDataProvider(script.DataSources)
	if err != nil {
		return fmt.Errorf("data source init: %s", scrubSensitiveTextWithConfig(err.Error(), redactionConfig))
	}
	vu.DataProvider = dataProvider
	vu.ParameterAllocation = &ParameterAllocation{Population: 1, Offset: 0, Iterations: 1}
	if err := vu.prepareRuntimeState(); err != nil {
		return fmt.Errorf("prepare shakeout data: %s", scrubSensitiveTextWithConfig(err.Error(), vu.resultPublicationRedactionConfig()))
	}
	defer vu.closeLiveTables()
	vu.startLiveTableRenewal(ctx)
	if err := vu.refreshImportedCredentialRuntimeValues(); err != nil {
		return fmt.Errorf("prepare shakeout credential redaction: %s", scrubSensitiveTextWithConfig(err.Error(), vu.resultPublicationRedactionConfig()))
	}

	for _, action := range script.Init {
		if err := runShakeoutAction(ctx, vu, action, "init"); err != nil {
			return err
		}
	}

	for _, action := range script.Actions {
		if err := runShakeoutAction(ctx, vu, action, "action"); err != nil {
			return err
		}
	}

	return nil
}

func runShakeoutAction(ctx context.Context, vu *VUser, action dsl.Action, phase string) error {
	if handled, err := vu.handleEngineAction(ctx, action); handled {
		if err == nil {
			return nil
		}
		if vu.resultPublicationUnavailable() {
			return fmt.Errorf("%s error detail unavailable", phase)
		}
		return fmt.Errorf("%s", scrubSensitiveTextWithConfig(err.Error(), vu.resultPublicationRedactionConfig()))
	}
	resolved := vu.resolveAction(action)
	result, err := vu.executeWithRetry(ctx, resolved, vu.Script.Config.ErrorHandling)
	if err != nil {
		if vu.resultPublicationUnavailable() {
			return fmt.Errorf("%s error detail unavailable", phase)
		}
		return fmt.Errorf("%s", scrubSensitiveTextWithConfig(fmt.Sprintf("%s %q error: %s", phase, action.Name, err), vu.resultPublicationRedactionConfig()))
	}
	if result == nil {
		return fmt.Errorf("%s %q returned no result", phase, action.Name)
	}
	if err := vu.mergeExtractions(result); err != nil {
		if vu.resultPublicationUnavailable() {
			return fmt.Errorf("%s extraction retention failed: error detail unavailable", phase)
		}
		return fmt.Errorf("%s", scrubSensitiveTextWithConfig(fmt.Sprintf("%s %q extraction retention failed: %s", phase, action.Name, err), vu.resultPublicationRedactionConfig()))
	}
	scrubSensitiveResultWithOptions(result, vu.resultPublicationRedactionConfig(), logConfigRetainsSuccessfulResponseBody(vu.Script.Config.Log))
	if !result.Success {
		if vu.resultPublicationUnavailable() {
			return fmt.Errorf("%s failed: error detail unavailable", phase)
		}
		reason := result.ErrorMessage
		if reason == "" {
			reason = fmt.Sprintf("status %d", result.StatusCode)
		}
		return fmt.Errorf("%s", scrubSensitiveTextWithConfig(fmt.Sprintf("%s %q failed: %s", phase, action.Name, reason), vu.resultPublicationRedactionConfig()))
	}
	return nil
}
