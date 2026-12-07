import { lazy, Suspense, useMemo, useState } from 'react'
import type { ScriptDebugLogLevel } from '../types/replay'
import type { ScriptConfig, ScriptDefinition } from '../types/scripts'
import type { ReplayOptionsState } from './scriptEditorState'
import type { HTTPTransportTabId, RuntimeSettingsSectionId } from './scriptEditorRuntimeSettingsModel'
import type { CanonicalRuntimeGroupId } from './runtime-settings/canonicalRuntimeTaxonomy'
import { runtimeConfigField } from '../types/generated/runtimeConfigCatalog'
import { useEngineConfigDefaults } from './debugEngineDefaults'
import { concurrencyDebugProtocolUnsupportedReason } from './debugConcurrencyModel'
import { hasPacingSessionOverride, promoteSessionOverrides, resetSessionOverride, sessionOverrideCount } from './debugSessionOverrides'
import { debugContinuesAfterFailure } from './scriptSidebarModel'
import LazyLoadBoundary from './LazyLoadBoundary'
import FieldHelpTip from './ux/FieldHelpTip'
import LoadingState from './ux/LoadingState'
import {
  buildEffectiveRuntimeConfigModel,
  formatEffectiveRuntimeValue,
} from './runtime-settings/effectiveRuntimeConfigModel'
import './DebugRuntimeSettingsWorkspace.css'

const DebugSessionOverridesPanel = lazy(() => import('./DebugSessionOverridesPanel'))
const ScriptRuntimeSettingsView = lazy(() => import('./ScriptRuntimeSettingsView'))

const DEBUG_LOG_LEVEL_LABELS: Record<ScriptDebugLogLevel, string> = {
  error: 'Error',
  warn: 'Warn',
  info: 'Info',
  debug: 'Debug',
  trace: 'Trace',
}

export interface DebugRuntimeSettingsWorkspaceProps {
  projectId?: string | null
  scriptId?: string | null
  script: ScriptDefinition
  replayOptions: ReplayOptionsState
  onChangeReplayOptions: (updater: ReplayOptionsState | ((prev: ReplayOptionsState) => ReplayOptionsState)) => void
  disabled: boolean
  storedUnmodified: boolean
  activeSection: RuntimeSettingsSectionId
  activeHTTPTransportTab: HTTPTransportTabId
  draftScope?: string
  baselineConfig?: ScriptConfig
  baselineGoalConfig?: ScriptDefinition['goal_config']
  onSelectSection: (section: RuntimeSettingsSectionId) => void
  onSelectHTTPTransportTab: (tab: HTTPTransportTabId) => void
  onOpenDataAlias?: (alias: string) => void
  onOpenSourceMapping?: () => void
  onOpenDebugOptions?: () => void
  onEditInAuthor: () => void
  onPromoteSessionOverrides?: (update: (config: ScriptConfig) => ScriptConfig) => void
  promoteSessionOverridesBlockedReason?: string
  onSelectField?: (path: string | null) => void
  onActiveGroupChange?: (group: CanonicalRuntimeGroupId) => void
  concurrencyVUsers?: number | null
}

/**
 * Debug-mode Runtime settings center workspace separating ephemeral session
 * overrides and effective comparison from read-only script defaults.
 */
export default function DebugRuntimeSettingsWorkspace({
  projectId,
  scriptId,
  script,
  replayOptions,
  onChangeReplayOptions,
  disabled,
  storedUnmodified,
  activeSection,
  activeHTTPTransportTab,
  draftScope,
  baselineConfig,
  baselineGoalConfig,
  onSelectSection,
  onSelectHTTPTransportTab,
  onOpenDataAlias,
  onOpenSourceMapping,
  onOpenDebugOptions,
  onEditInAuthor,
  onPromoteSessionOverrides,
  promoteSessionOverridesBlockedReason,
  onSelectField,
  onActiveGroupChange,
  concurrencyVUsers,
}: DebugRuntimeSettingsWorkspaceProps) {
  const [view, setView] = useState<'effective' | 'defaults'>('effective')
  const engineDefaults = useEngineConfigDefaults()
  const pacingProtocolSupported = !concurrencyDebugProtocolUnsupportedReason(script.protocol)
  const multiVUser = Boolean(concurrencyVUsers && concurrencyVUsers >= 2)
  const allowPacingOverrides = multiVUser || (pacingProtocolSupported && hasPacingSessionOverride(replayOptions.runtimeOverrides))
  const sessionOverrides = sessionOverrideCount(replayOptions.runtimeOverrides, allowPacingOverrides)
  const testRunContinues = debugContinuesAfterFailure({ afterFailure: 'test-run' }, script)

  const handleCatalogSelection = (target: EventTarget | null) => {
    if (!onSelectField) return
    const element = target instanceof HTMLElement ? target : null
    const tagged = element?.closest<HTMLElement>('[data-catalog-path], [data-override-path]')
    if (tagged?.dataset.catalogPath) {
      const raw = tagged.dataset.catalogPath
      if (raw === 'protocol' || raw === 'version') {
        onSelectField(raw)
        return
      }
      const field = runtimeConfigField(raw)
      onSelectField(field ? field.path : null)
      return
    }
    if (tagged?.dataset.overridePath) {
      const raw = tagged.dataset.overridePath
      if (raw === 'http.headers' || raw.startsWith('http.headers.')) {
        onSelectField(runtimeConfigField('config.http.default_headers') ? 'config.http.default_headers' : null)
        return
      }
      let candidate = raw.startsWith('config.') ? raw : `config.${raw}`
      while (candidate.includes('.')) {
        if (runtimeConfigField(candidate)) {
          onSelectField(candidate)
          return
        }
        const dot = candidate.lastIndexOf('.')
        if (dot <= 'config'.length) break
        candidate = candidate.slice(0, dot)
      }
      onSelectField(null)
      return
    }
    if (element?.closest('.debug-session-override-fields input, .debug-session-override-fields select, .debug-session-override-fields textarea, .debug-runtime-quick-summary button, [role="radio"], [role="checkbox"], [role="switch"]')) {
      onSelectField(null)
    }
  }

  const effectiveModel = useMemo(
    () => buildEffectiveRuntimeConfigModel({ script, debugOptions: replayOptions, engineDefaults, multiVUser: allowPacingOverrides }),
    [allowPacingOverrides, script, replayOptions, engineDefaults],
  )

  const handlePromote = onPromoteSessionOverrides
    ? () => {
        if (promoteSessionOverridesBlockedReason) return 0
        const draft = replayOptions.runtimeOverrides
        const { promoted } = promoteSessionOverrides(script.config, draft, allowPacingOverrides)
        if (promoted.length === 0) return 0
        onPromoteSessionOverrides(config => promoteSessionOverrides(config, draft, allowPacingOverrides).config)
        onChangeReplayOptions(prev => ({
          ...prev,
          runtimeOverrides: promoted.reduce(resetSessionOverride, prev.runtimeOverrides),
        }))
        return promoted.length
      }
    : undefined

  return (
    <section
      className="debug-runtime-workspace"
      aria-label="Runtime settings"
      data-testid="debug-runtime-workspace"
      onFocusCapture={event => handleCatalogSelection(event.target)}
      onClickCapture={event => handleCatalogSelection(event.target)}
    >
      <div className="debug-runtime-workspace-header">
        <div className="debug-runtime-workspace-header-left">
          <div className="ux-segmented-control" role="group" aria-label="Debug runtime view">
            <button
              type="button"
              className="ux-segmented-item"
              aria-pressed={view === 'effective'}
              data-testid="debug-runtime-view-effective"
              onClick={() => { setView('effective'); onSelectField?.(null) }}
            >
              Session overrides &amp; effective{effectiveModel.totalOverriddenCount > 0 ? ` (${effectiveModel.totalOverriddenCount})` : ''}
            </button>
            <button
              type="button"
              className="ux-segmented-item"
              aria-pressed={view === 'defaults'}
              data-testid="debug-runtime-view-defaults"
              onClick={() => { setView('defaults'); onSelectField?.(null) }}
            >
              Script defaults (read-only)
            </button>
          </div>
          <span className="ux-type-chip" data-testid="debug-single-vuser-contract">
            {multiVUser ? `${concurrencyVUsers} VUsers · concurrent run` : '1 VUser · sequential step replay'}
          </span>
        </div>

        <div className="debug-runtime-workspace-header-actions">
          {view === 'effective' && (
            <button
              type="button"
              className="btn btn-sm btn-ghost"
              disabled={disabled || sessionOverrides === 0}
              onClick={() => onChangeReplayOptions(prev => ({ ...prev, runtimeOverrides: undefined }))}
            >
              Reset session overrides
            </button>
          )}
          <button
            type="button"
            className="btn btn-sm btn-secondary"
            data-testid="debug-runtime-edit-author"
            onClick={onEditInAuthor}
          >
            Edit script defaults in Author →
          </button>
        </div>
      </div>

      {view === 'effective' ? (
        <>
          <div className="debug-runtime-quick-summary" role="region" aria-label="Debug session replay options">
            <div className="debug-runtime-quick-summary-items">
              <strong>Debug options</strong>
              <span className="ux-type-chip" data-testid="debug-runtime-summary-think-time">
                {replayOptions.ignoreThinkTime ? 'Ignore think time' : 'Use script think time'}
              </span>
              <span className="ux-type-chip" data-testid="debug-runtime-summary-log-level">
                {`${DEBUG_LOG_LEVEL_LABELS[replayOptions.logLevel] ?? replayOptions.logLevel} log`}
              </span>
              <span className="ux-type-chip" data-testid="debug-runtime-summary-failure-policy">
                {replayOptions.afterFailure === 'continue'
                  ? 'Continue on failure'
                  : replayOptions.afterFailure === 'stop'
                    ? 'Stop iteration on failure'
                    : testRunContinues
                      ? 'As test run (continue)'
                      : 'As test run (stop)'}
              </span>
            </div>
            <button
              type="button"
              className="btn btn-sm btn-secondary"
              data-testid="debug-runtime-change-options"
              data-debug-options-trigger
              disabled={disabled || !onOpenDebugOptions}
              onClick={onOpenDebugOptions}
            >
              Change debug options
            </button>
          </div>

          <section className="debug-runtime-effective-card" aria-label="Effective vs. script defaults">
            <div className="debug-runtime-effective-card-header">
              <div className="field-label-with-help">
                <strong>Effective vs. script defaults</strong>
                <FieldHelpTip label="About session override precedence" title="Session override precedence">
                  Temporary session settings apply to the next replay without editing script defaults until promoted.
                </FieldHelpTip>
              </div>
              <span>Script value → Effective</span>
            </div>
            {effectiveModel.overriddenFields.length === 0 ? (
              <p className="debug-runtime-effective-calm" role="status">
                Effective replay settings match the script&apos;s defaults (0 active session overrides).
              </p>
            ) : (
              <div className="debug-runtime-effective-list">
                {effectiveModel.overriddenFields.map(entry => (
                  <div key={entry.path} className="debug-runtime-effective-row" data-catalog-path={entry.path} data-testid={`effective-override-row-${entry.overridePath}`}>
                    <div className="debug-runtime-effective-setting">
                      <strong>{entry.label}</strong>
                      <code>{entry.overridePath}</code>
                    </div>
                    <span className="debug-runtime-effective-badges">
                      <span className="ux-type-chip ux-type-chip--override">
                        {entry.source === 'debug-option' ? 'Debug option' : 'Session override'}
                      </span>
                      {!multiVUser && (entry.overridePath === 'pacing' || entry.overridePath.startsWith('pacing.')) && (
                        <span className="ux-type-chip">Multi-VUser only</span>
                      )}
                    </span>
                    <span className="debug-runtime-effective-baseline" title="Script value">
                      {formatEffectiveRuntimeValue(entry.baselineValue, entry.sensitive)}
                    </span>
                    <span className="debug-runtime-effective-arrow" aria-hidden="true">→</span>
                    <span className="debug-runtime-effective-value" title="Effective replay value">
                      {formatEffectiveRuntimeValue(entry.effectiveValue, entry.sensitive)}
                    </span>
                    {entry.source === 'session-override' ? (
                      <button
                        type="button"
                        className="btn btn-sm btn-ghost"
                        disabled={disabled}
                        onClick={() => onChangeReplayOptions(prev => ({
                          ...prev,
                          runtimeOverrides: resetSessionOverride(prev.runtimeOverrides, entry.overridePath),
                        }))}
                      >
                        Reset
                      </button>
                    ) : <span />}
                  </div>
                ))}
              </div>
            )}
          </section>

          <LazyLoadBoundary title="Session overrides could not be loaded.">
            <Suspense fallback={<LoadingState what="session overrides" />}>
              <DebugSessionOverridesPanel
                key={`${projectId || ''}:${scriptId || 'draft'}`}
                script={script}
                overrides={replayOptions.runtimeOverrides}
                onChange={next => onChangeReplayOptions(prev => ({ ...prev, runtimeOverrides: next }))}
                disabled={disabled}
                storedUnmodified={storedUnmodified}
                ignoreThinkTime={replayOptions.ignoreThinkTime}
                multiVUser={multiVUser}
                hideResetButton
                engineDefaults={engineDefaults}
                onPromote={handlePromote}
                promoteDisabledReason={promoteSessionOverridesBlockedReason}
                onSelectField={onSelectField}
                onActiveGroupChange={onActiveGroupChange}
              />
            </Suspense>
          </LazyLoadBoundary>
        </>
      ) : (
        <LazyLoadBoundary title="Script defaults could not be loaded.">
          <Suspense fallback={<LoadingState what="runtime settings" />}>
            <ScriptRuntimeSettingsView
              hideSave
              readOnly
              editorMode="author"
              omitSectionLandmark
              debugContext={replayOptions}
              baselineConfig={baselineConfig}
              baselineGoalConfig={baselineGoalConfig}
              activeHTTPTransportTab={activeHTTPTransportTab}
              activeSection={activeSection}
              canEditProtocol={false}
              draftScope={draftScope}
              onSave={() => {}}
              onActiveGroupChange={onActiveGroupChange}
              onSelectField={onSelectField}
              onSelectHTTPTransportTab={onSelectHTTPTransportTab}
              onSelectSection={onSelectSection}
              onOpenSourceMapping={onOpenSourceMapping}
              onOpenDataAlias={onOpenDataAlias}
              onUpdateField={() => {}}
              onUpdateProtocol={() => {}}
              saveDisabled
              saveTitle="Switch to Author to save runtime setting changes."
              saving={false}
              script={script}
            />
          </Suspense>
        </LazyLoadBoundary>
      )}
    </section>
  )
}
