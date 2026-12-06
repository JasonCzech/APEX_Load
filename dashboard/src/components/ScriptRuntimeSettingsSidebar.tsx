import { useState } from 'react'
import {
  RUNTIME_CONFIG_GROUPS,
  runtimeConfigField,
  runtimeConfigFieldDisplayLabel,
  type RuntimeConfigFieldMeta,
} from '../types/generated/runtimeConfigCatalog'
import {
  lookupConfigRichHelp,
  lookupKeywordHelp,
  useDslHelpCatalog,
} from './dslHelpCatalog'
import type { ScriptDefinition } from '../types/scripts'
import { scriptUsesWebSocketSteps } from './runtimeSettingsModel'
import {
  canonicalRuntimeGroupDescription,
  catalogFieldsForScript,
  getCanonicalGroupForSection,
  type CanonicalRuntimeGroupId,
} from './runtime-settings/canonicalRuntimeTaxonomy'
import { catalogFieldDisplayValue, isWholeValueSensitiveCatalogField } from './runtime-settings/effectiveRuntimeConfigModel'
import { runtimeSelectOptionLabel } from './runtime-settings/scenarioOverrideOptions'
import type { HTTPTransportTabId, RuntimeSettingsSectionId } from './scriptEditorRuntimeSettingsModel'
import { readConfigValueAtPath, withScriptFieldValue } from './scriptFieldPath'
import type { ReplayOptionsState } from './scriptEditorState'
import { useEngineConfigDefaults } from './debugEngineDefaults'
import { concurrencyDebugProtocolUnsupportedReason } from './debugConcurrencyModel'
import {
  DEBUG_MULTI_VUSER_PACING_LABEL,
  DEBUG_OPTION_OWNED_PATHS,
  DEBUG_PACING_SKIPPED_LABEL,
  DEBUG_SESSION_PRECEDENCE,
  browserEmulationUserAgent,
  effectiveDebugValue,
  hasPacingSessionOverride,
  isSessionOverridden,
  sessionOverridePaths,
  sessionOverrideValue,
} from './debugSessionOverrides'
import { isMapKeyOverridePath, normalizeRuntimeOverrideFieldPath } from './runtimeSettingsModel'
import { debugContinuesAfterFailure } from './scriptSidebarModel'
import { RuntimeSettingsAgentPanel } from './RuntimeSettingsAgentPanel'
import type { ScriptCompanionAgentSession } from './useScriptCompanionAgentSession'
import type { RuntimeAgentPromptSeed, RuntimeSettingsCompanionTab } from './useRuntimeSettingsCompanionState'
import './ScriptRuntimeSettingsSidebar.css'

export interface RuntimeParityEntry {
  area: string
  id: string
  status: string
}

export interface ScriptRuntimeSettingsSidebarProps {
  script: Pick<ScriptDefinition, 'config'> & Partial<Pick<ScriptDefinition, 'protocol' | 'init' | 'actions' | 'teardown' | 'name' | 'version' | 'parameters' | 'data_sources'>>
  scriptId?: string | null
  projectId?: string | null
  session?: ScriptCompanionAgentSession
  activeTab?: RuntimeSettingsCompanionTab
  onSelectTab?: (tab: RuntimeSettingsCompanionTab) => void
  pendingPromptSeed?: RuntimeAgentPromptSeed | null
  onAskAgentAboutSetting?: (promptText: string) => void
  selectedFieldPath?: string | null
  activeGroupId?: CanonicalRuntimeGroupId
  activeSection?: RuntimeSettingsSectionId
  activeHTTPTransportTab?: HTTPTransportTabId
  onClearSelection?: () => void
  onSelectField?: (path: string) => void
  onUpdateField?: (path: string, value: unknown) => void
  draftEditBlockedReason?: string
  parityEntries?: RuntimeParityEntry[]
  paritySummary?: string
  /** Opens the Imported Source Runtime Settings section for the full per-key list. */
  onOpenImportedSource?: () => void
}

function isUnsetConfigValue(value: unknown): boolean {
  if (value === undefined || value === null || value === '') return true
  if (Array.isArray(value)) return value.length === 0
  if (typeof value === 'object') return Object.keys(value).length === 0
  return false
}

function formatHelpValue(value: unknown, unit?: string, emptyLabel = 'Not set'): string {
  if (value === undefined || value === null || value === '') return emptyLabel
  if (typeof value === 'string' && value.trim() === '') return JSON.stringify(value)
  if (typeof value === 'boolean') return value ? 'Enabled' : 'Disabled'
  if (Array.isArray(value)) return value.length === 0 ? emptyLabel : `${value.length} item${value.length === 1 ? '' : 's'}`
  if (typeof value === 'object') return `${Object.keys(value).length} key${Object.keys(value).length === 1 ? '' : 's'}`
  const raw = String(value)
  if (unit === 'pct') return `${raw}%`
  return unit ? `${raw} ${unit}` : raw
}

function formatRangeBounds(field: RuntimeConfigFieldMeta): string | null {
  if (field.min === undefined && field.max === undefined) return null
  const unitSuffix = field.unit ? (field.unit === 'pct' ? '%' : ` ${field.unit}`) : ''
  const minText = field.min !== undefined
    ? `${field.exclusive_min ? '>' : '≥'} ${field.min}${unitSuffix}`
    : undefined
  const maxText = field.max !== undefined
    ? `${field.exclusive_max ? '<' : '≤'} ${field.max}${unitSuffix}`
    : undefined
  if (minText && maxText) return `${minText} to ${maxText}`
  return minText ?? maxText ?? null
}

function resolveActiveOptionValue(
  field: RuntimeConfigFieldMeta,
  rawValue: unknown,
  sensitive: boolean,
): string | undefined {
  const options = field.options ?? []
  if (options.length === 0 || sensitive) return undefined
  if (typeof rawValue === 'string' && options.includes(rawValue)) return rawValue
  if (typeof rawValue === 'boolean' && options.includes(String(rawValue))) return String(rawValue)
  if (rawValue === undefined || rawValue === null || rawValue === '') {
    if (field.default !== undefined && options.includes(String(field.default))) return String(field.default)
    if (options.includes('')) return ''
  }
  return undefined
}

const GROUP_GUIDANCE_NOTES: Readonly<Partial<Record<CanonicalRuntimeGroupId, string>>> = {
  run_logic_pacing:
    'Lifecycle executes init -> actions (or configured run blocks) -> teardown. Iteration pacing TPS controls group iteration rate (not HTTP RPS): open workloads schedule arrivals, while closed workloads share a token bucket.',
  think_time:
    'Think time pauses between actions (mean/distribution with multiplier and hard limit); iteration pacing controls when the next iteration begins.',
  protocol_behavior_session:
    'Default request headers and pinned cookies apply to every authored request unless overridden on an action. Cookie jar cleanup never removes pinned cookies.',
  errors_logging_diagnostics:
    'Configure iteration failure policy, log verbosity, run evidence redaction, protocol-mix health ratios, and per-transaction SLAs vs CLI aggregate goal rules.',
}

function SidebarSubsection({ title, text }: { title: string; text: string }) {
  return (
    <div className="utility-subsection">
      <strong>{title}</strong>
      <p className="runtime-help-copy">{text}</p>
    </div>
  )
}

function renderSidebarOptionChoices(
  fieldPath: string | undefined,
  options: readonly string[] | undefined,
  activeOption: string | undefined,
  notes: Readonly<Record<string, string>> | undefined,
) {
  if (!options || options.length === 0) return null
  return (
    <div className="utility-subsection">
      <strong>Available choices</strong>
      <div className="utility-stack" data-testid="runtime-help-options">
        {options.map(option => {
          const isCurrent = activeOption === option
          const optionLabel = option === ''
            ? 'Unset (default)'
            : ((fieldPath ? runtimeSelectOptionLabel(fieldPath, option) : undefined) ?? option)
          const note = notes && Object.prototype.hasOwnProperty.call(notes, option) ? notes[option] : undefined
          return (
            <div
              key={option || '__empty__'}
              className={`utility-suggestion-card runtime-help-option${isCurrent ? ' current' : ''}`}
              data-testid={`runtime-help-option-${option || 'unset'}`}
              data-current={isCurrent ? 'true' : undefined}
            >
              <div className="runtime-help-option-head">
                <strong>{optionLabel}</strong>
                {isCurrent && <span className="ux-type-chip">Active</span>}
              </div>
              {note && <p>{note}</p>}
            </div>
          )
        })}
      </div>
    </div>
  )
}

export interface RuntimeSettingsConfigHelpBodyProps {
  script: Pick<ScriptDefinition, 'config'> & Partial<Pick<ScriptDefinition, 'protocol' | 'version' | 'init' | 'actions' | 'teardown'>>
  selectedFieldPath?: string | null
  activeGroupId?: CanonicalRuntimeGroupId
  activeSection?: RuntimeSettingsSectionId
  activeHTTPTransportTab?: HTTPTransportTabId
  onClearSelection?: () => void
  onSelectField?: (path: string) => void
  onAskAgent: (promptText: string) => void
  parityEntries?: RuntimeParityEntry[]
  paritySummary?: string
  onOpenImportedSource?: () => void
  /** Optional provenance indicator for Debug session overrides vs inherited draft values. */
  provenanceLabel?: string
  provenanceNote?: string
}

/**
 * Shared contextual help body for Runtime settings in both Author and Debug.
 * Displays the active group overview or rich documentation for the selected config field.
 */
export function RuntimeSettingsConfigHelpBody({
  script,
  selectedFieldPath,
  activeGroupId,
  activeSection = 'script_config',
  activeHTTPTransportTab = 'request_defaults',
  onClearSelection,
  onSelectField,
  onAskAgent,
  parityEntries = [],
  paritySummary,
  onOpenImportedSource,
  provenanceLabel,
  provenanceNote,
}: RuntimeSettingsConfigHelpBodyProps) {
  const { catalog: helpCatalog } = useDslHelpCatalog()
  const [overviewMode, setOverviewMode] = useState<'guide' | 'configured'>('guide')
  const [configuredQuery, setConfiguredQuery] = useState('')

  const selectedField = selectedFieldPath ? runtimeConfigField(selectedFieldPath) : undefined
  const scriptKeywordPath = !selectedField && (selectedFieldPath === 'protocol' || selectedFieldPath === 'version' || selectedFieldPath === 'script.protocol' || selectedFieldPath === 'script.version')
    ? selectedFieldPath.replace(/^script\./, '')
    : null
  const scriptKeywordHelp = scriptKeywordPath ? lookupKeywordHelp(helpCatalog, 'script', scriptKeywordPath) : undefined
  const resolvedGroupId = activeGroupId ?? getCanonicalGroupForSection(activeSection, activeHTTPTransportTab)
  const group = RUNTIME_CONFIG_GROUPS.find(candidate => candidate.id === resolvedGroupId) ?? RUNTIME_CONFIG_GROUPS[0]
  const parityNotice = parityEntries.length > 0 ? (
    <div className="utility-subsection" data-testid="runtime-help-parity-notice">
      <div className="utility-card-header">
        <strong>Runtime parity</strong>
        <span>{paritySummary || `${parityEntries.length} imported entries`}</span>
      </div>
      {onOpenImportedSource && (
        <div className="utility-inline-actions">
          <button type="button" className="btn btn-sm btn-secondary" onClick={onOpenImportedSource}>
            View imported source settings
          </button>
        </div>
      )}
    </div>
  ) : null

  if (!selectedField && !scriptKeywordPath) {
    const isImported = activeSection === 'imported_source'
    const applicableFields = catalogFieldsForScript(script.protocol || 'http', 'author', {
      webSocketSteps: scriptUsesWebSocketSteps({
        init: script.init ?? [],
        actions: script.actions ?? [],
        teardown: script.teardown ?? [],
      }),
    })
    const applicableCount = isImported
      ? 0
      : applicableFields.filter(field => field.group === group.id).length
    const configuredEntries = applicableFields.flatMap(field => {
      const meta = runtimeConfigField(field.path)
      if (!meta) return []
      const authoredVal = readConfigValueAtPath(script.config, meta.path)
      if (isUnsetConfigValue(authoredVal)) return []
      const fieldSensitive = isWholeValueSensitiveCatalogField(meta)
      const displayVal = fieldSensitive ? authoredVal : catalogFieldDisplayValue(meta, authoredVal)
      const selectLabel = !fieldSensitive && typeof displayVal === 'string'
        ? runtimeSelectOptionLabel(meta.path, displayVal)
        : undefined
      const valueText = fieldSensitive
        ? 'Set'
        : selectLabel ?? formatHelpValue(displayVal, meta.unit)
      const label = runtimeConfigFieldDisplayLabel(meta.path) ?? meta.label
      return [{ field: meta, label, valueText }]
    })
    const needle = configuredQuery.trim().toLowerCase()
    const matchingConfigured = needle
      ? configuredEntries.filter(item =>
          item.label.toLowerCase().includes(needle)
          || item.field.path.toLowerCase().includes(needle)
          || item.valueText.toLowerCase().includes(needle))
      : configuredEntries
    const groupedConfigured = RUNTIME_CONFIG_GROUPS
      .map(candidateGroup => ({
        group: candidateGroup,
        items: matchingConfigured.filter(item => item.field.group === candidateGroup.id),
      }))
      .filter(bucket => bucket.items.length > 0)

    return (
      <div className="runtime-overview-stack">
        <div className="ux-segmented-control" role="group" aria-label="Runtime overview mode">
          <button
            type="button"
            className="ux-segmented-item"
            data-testid="runtime-help-view-guide"
            aria-pressed={overviewMode === 'guide'}
            onClick={() => setOverviewMode('guide')}
          >
            Guide
          </button>
          <button
            type="button"
            className="ux-segmented-item"
            data-testid="runtime-help-view-configured"
            aria-pressed={overviewMode === 'configured'}
            onClick={() => setOverviewMode('configured')}
          >
            Configured ({configuredEntries.length})
          </button>
        </div>

        {overviewMode === 'configured' ? (
          <div className="utility-card runtime-help-card" data-testid="runtime-configured-summary">
            <div className="utility-card-header">
              <strong>Configured settings</strong>
              <span className="ux-type-chip">
                {configuredEntries.length} {configuredEntries.length === 1 ? 'setting' : 'settings'}
              </span>
            </div>
            <input
              type="search"
              className="settings-input"
              aria-label="Filter configured settings"
              placeholder="Filter configured settings…"
              autoComplete="off"
              value={configuredQuery}
              onChange={event => setConfiguredQuery(event.target.value)}
            />
            {configuredEntries.length === 0 ? (
              <p className="utility-empty-state">No runtime settings override engine defaults yet.</p>
            ) : groupedConfigured.length === 0 ? (
              <p className="utility-empty-state">No configured runtime settings match this filter.</p>
            ) : (
              <div className="runtime-configured-groups">
                {groupedConfigured.map(bucket => (
                  <section key={bucket.group.id} className="runtime-configured-group" aria-label={bucket.group.label}>
                    <h4 className="runtime-configured-group-title">{bucket.group.label}</h4>
                    <ul className="runtime-configured-list">
                      {bucket.items.map(item => (
                        <li key={item.field.path} className="runtime-configured-item">
                          <div className="runtime-configured-item-head">
                            {onSelectField ? (
                              <button
                                type="button"
                                className="link-button runtime-configured-link"
                                onClick={() => onSelectField(item.field.path)}
                              >
                                {item.label}
                              </button>
                            ) : (
                              <strong>{item.label}</strong>
                            )}
                            <span className="runtime-configured-value">{item.valueText}</span>
                          </div>
                          <div className="runtime-help-path"><code>{item.field.path}</code></div>
                        </li>
                      ))}
                    </ul>
                  </section>
                ))}
              </div>
            )}
          </div>
        ) : (
          <div className="utility-card runtime-help-card" data-testid="runtime-help-overview">
            <div className="utility-card-header">
              <strong>{isImported ? 'Imported source settings' : group.label}</strong>
              <span className="ux-type-chip">
                {isImported
                  ? `${parityEntries.length} ${parityEntries.length === 1 ? 'entry' : 'entries'}`
                  : `${applicableCount} ${applicableCount === 1 ? 'setting' : 'settings'}`}
              </span>
            </div>
            <p className="runtime-help-copy">
              {isImported
                ? 'Compares runtime configuration extracted from the imported source bundle against APEX Load runtime settings. Preserved block scheduling and action sequences are migration evidence unless explicit run blocks drive execution.'
                : canonicalRuntimeGroupDescription(group)}
            </p>
            {!isImported && GROUP_GUIDANCE_NOTES[group.id] && (
              <SidebarSubsection title="How this group behaves" text={GROUP_GUIDANCE_NOTES[group.id]!} />
            )}
            <p className="utility-empty-state">
              {isImported
                ? 'Review preserved source attributes here and select any editable APEX Load section or setting to configure runtime behavior.'
                : 'Select or focus any setting in the main panel to view what it controls, its engine default, and the trade-offs of its options.'}
            </p>
            {parityNotice}
          </div>
        )}
      </div>
    )
  }

  // Mask whole values only for fields that are always credentials; a conditionally
  // sealed field (base URL, proxy URL, header map) shows its script value with only
  // the credential-shaped parts hidden, as the Debug runtime workspace does.
  const sensitive = !scriptKeywordPath && Boolean(selectedField && isWholeValueSensitiveCatalogField(selectedField))
  const rawScriptValue = scriptKeywordPath === 'protocol' ? script.protocol : script.version
  const authoredValue = selectedField ? readConfigValueAtPath(script.config, selectedField.path) : undefined
  const rawValue = selectedField && !sensitive ? catalogFieldDisplayValue(selectedField, authoredValue) : authoredValue
  const richHelp = selectedField ? lookupConfigRichHelp(helpCatalog, selectedField.path) : undefined

  const title = scriptKeywordPath
    ? (scriptKeywordHelp?.label || (scriptKeywordPath === 'protocol' ? 'Protocol' : 'DSL schema version'))
    : (runtimeConfigFieldDisplayLabel(selectedField!.path) ?? selectedField!.label)
  const codePath = scriptKeywordPath ? `script.${scriptKeywordPath}` : selectedField!.path
  const currentValueDisplay = scriptKeywordPath
    ? (rawScriptValue || 'Unset')
    : sensitive
      ? (isUnsetConfigValue(rawValue) ? 'Not set' : 'Set')
      : (typeof rawValue === 'string' && rawValue !== '' ? runtimeSelectOptionLabel(selectedField!.path, rawValue) : undefined)
        ?? formatHelpValue(rawValue, selectedField!.unit, 'Unset (uses default)')
  const defaultLabel = scriptKeywordPath ? 'Default' : 'Engine default'
  const defaultValueDisplay = scriptKeywordPath
    ? (scriptKeywordPath === 'version' ? '1.0' : 'http')
    : sensitive
      ? 'None (sensitive)'
      : selectedField!.default !== undefined
        ? (typeof selectedField!.default === 'string' && selectedField!.default !== ''
          ? runtimeSelectOptionLabel(selectedField!.path, selectedField!.default)
          : undefined) ?? formatHelpValue(selectedField!.default, selectedField!.unit)
        : 'Protocol / automatic default'
  const rangeBounds = selectedField ? formatRangeBounds(selectedField) : null
  const whatItDoes = scriptKeywordPath
    ? (scriptKeywordHelp?.what_it_does || scriptKeywordHelp?.summary || `Configures top-level script ${scriptKeywordPath}.`)
    : (richHelp?.what_it_does || selectedField!.description || 'Configures this runtime setting for script execution.')
  const implications = scriptKeywordPath ? scriptKeywordHelp?.implications : richHelp?.implications
  const choiceOptions = scriptKeywordPath
    ? (scriptKeywordHelp?.option_notes ? Object.keys(scriptKeywordHelp.option_notes) : [])
    : selectedField!.options
  const choiceActive = scriptKeywordPath
    ? rawScriptValue
    : resolveActiveOptionValue(selectedField!, rawValue, sensitive)
  const choiceNotes = scriptKeywordPath ? scriptKeywordHelp?.option_notes : richHelp?.option_notes
  const askPrompt = scriptKeywordPath
    ? `Explain script ${scriptKeywordPath} (${rawScriptValue || 'unset'}) and how it affects this script.`
    : `Explain ${title} (${selectedField!.path}) and the trade-offs of its options for this ${script.protocol || 'http'} script.`

  return (
    <div className="utility-card runtime-help-card" data-testid="runtime-field-help">
      <div className="utility-card-header">
        <div>
          <strong>{title}</strong>
          <div className="runtime-help-path">
            <code>{codePath}</code>
          </div>
        </div>
        {!scriptKeywordPath && provenanceLabel && (
          <span className="ux-type-chip" data-testid="runtime-help-provenance-chip">{provenanceLabel}</span>
        )}
        {onClearSelection && (
          <button type="button" className="btn btn-sm btn-ghost" onClick={onClearSelection}>
            Group overview
          </button>
        )}
      </div>

      {!scriptKeywordPath && provenanceNote && (
        <p className="runtime-help-copy" data-testid="runtime-help-provenance-note">{provenanceNote}</p>
      )}

      <dl className="runtime-help-kv">
        <div>
          <dt>Current value</dt>
          <dd data-testid="runtime-help-current-value">{currentValueDisplay}</dd>
        </div>
        {!sensitive && (
          <div>
            <dt>{defaultLabel}</dt>
            <dd data-testid="runtime-help-engine-default">{defaultValueDisplay}</dd>
          </div>
        )}
        {rangeBounds && (
          <div>
            <dt>Bounds</dt>
            <dd>{rangeBounds}</dd>
          </div>
        )}
      </dl>

      <SidebarSubsection title="What it does" text={whatItDoes} />

      {implications && <SidebarSubsection title="Implications" text={implications} />}

      {renderSidebarOptionChoices(scriptKeywordPath ? undefined : selectedField!.path, choiceOptions, choiceActive, choiceNotes)}

      <div className="utility-subsection">
        <div className="utility-inline-actions">
          <button
            type="button"
            className="btn btn-sm btn-secondary"
            data-testid="runtime-help-ask-agent"
            onClick={() => onAskAgent(askPrompt)}
          >
            Ask agent about this setting
          </button>
        </div>
      </div>
    </div>
  )
}

export function ScriptRuntimeSettingsSidebar({
  script,
  scriptId,
  projectId,
  session,
  activeTab: controlledActiveTab,
  onSelectTab,
  pendingPromptSeed: controlledPromptSeed,
  onAskAgentAboutSetting,
  selectedFieldPath,
  activeGroupId,
  activeSection = 'script_config',
  activeHTTPTransportTab = 'request_defaults',
  onClearSelection,
  onSelectField,
  onUpdateField,
  draftEditBlockedReason,
  parityEntries = [],
  paritySummary,
  onOpenImportedSource,
}: ScriptRuntimeSettingsSidebarProps) {
  const [internalTab, setInternalTab] = useState<RuntimeSettingsCompanionTab>('help')
  const [internalPromptSeed, setInternalPromptSeed] = useState<RuntimeAgentPromptSeed | null>(null)
  const activeTab = controlledActiveTab ?? internalTab
  const effectivePromptSeed = controlledPromptSeed ?? internalPromptSeed

  const resolvedGroupId = activeGroupId ?? getCanonicalGroupForSection(activeSection, activeHTTPTransportTab)
  const group = RUNTIME_CONFIG_GROUPS.find(candidate => candidate.id === resolvedGroupId) ?? RUNTIME_CONFIG_GROUPS[0]

  const triggerAskAgent = (promptText: string) => {
    if (onAskAgentAboutSetting) {
      onAskAgentAboutSetting(promptText)
      return
    }
    onSelectTab?.('agent')
    setInternalTab('agent')
    setInternalPromptSeed(prev => ({ nonce: (prev?.nonce ?? 0) + 1, text: promptText }))
  }

  return (
    <>
      <div
        id="runtime-companion-panel-help"
        role="tabpanel"
        aria-labelledby="runtime-companion-tab-help"
        hidden={activeTab !== 'help'}
      >
        <RuntimeSettingsConfigHelpBody
          script={script}
          selectedFieldPath={selectedFieldPath}
          activeGroupId={activeGroupId}
          activeSection={activeSection}
          activeHTTPTransportTab={activeHTTPTransportTab}
          onClearSelection={onClearSelection}
          onSelectField={onSelectField}
          onAskAgent={triggerAskAgent}
          parityEntries={parityEntries}
          paritySummary={paritySummary}
          onOpenImportedSource={onOpenImportedSource}
        />
      </div>
      <div
        id="runtime-companion-panel-agent"
        role="tabpanel"
        aria-labelledby="runtime-companion-tab-agent"
        hidden={activeTab !== 'agent'}
        className="runtime-agent-tabpanel"
      >
        <RuntimeSettingsAgentPanel
          active={activeTab === 'agent'}
          session={session}
          script={{
            name: script.name || 'Untitled script',
            version: script.version || '1.0.0',
            protocol: script.protocol || 'http',
            config: script.config,
            init: script.init,
            actions: script.actions ?? [],
            teardown: script.teardown,
            parameters: script.parameters,
            data_sources: script.data_sources,
          }}
          scriptId={scriptId}
          projectId={projectId}
          activeGroupId={group.id}
          activeGroupLabel={group.label}
          activeSection={activeSection}
          selectedFieldPath={selectedFieldPath}
          pendingPromptSeed={effectivePromptSeed}
          onUpdateField={onUpdateField}
          draftEditBlockedReason={draftEditBlockedReason}
        />
      </div>
    </>
  )
}

export interface DebugRuntimeConfigHelpPanelProps {
  script: ScriptDefinition
  replayOptions: Pick<ReplayOptionsState, 'ignoreThinkTime' | 'afterFailure' | 'logLevel' | 'runtimeOverrides'>
  selectedFieldPath?: string | null
  activeGroupId?: CanonicalRuntimeGroupId
  activeSection?: RuntimeSettingsSectionId
  activeHTTPTransportTab?: HTTPTransportTabId
  onClearSelection?: () => void
  onSelectField?: (path: string) => void
  onAskAgent: (promptText: string) => void
  parityEntries?: RuntimeParityEntry[]
  paritySummary?: string
  onOpenImportedSource?: () => void
  multiVUser?: boolean
}

const FORBIDDEN_OVERRIDE_KEYS = new Set(['__proto__', 'constructor', 'prototype'])

function cloneSafeRecord(raw: unknown): Record<string, unknown> {
  const out: Record<string, unknown> = Object.create(null)
  if (raw && typeof raw === 'object' && !Array.isArray(raw)) {
    for (const [k, v] of Object.entries(raw as Record<string, unknown>)) {
      if (!FORBIDDEN_OVERRIDE_KEYS.has(k)) {
        Object.defineProperty(out, k, { value: v, enumerable: true, writable: true, configurable: true })
      }
    }
  }
  return out
}

function resolveDebugRuntimeFieldOverlay(
  script: ScriptDefinition,
  replayOptions: Pick<ReplayOptionsState, 'ignoreThinkTime' | 'afterFailure' | 'logLevel' | 'runtimeOverrides'>,
  engineDefaults: ReturnType<typeof useEngineConfigDefaults>,
  field: RuntimeConfigFieldMeta,
  multiVUser = false,
): { updated: boolean; value?: unknown; provenanceLabel: string; provenanceNote: string } {
  const rawOverridePath = field.path.replace(/^config\./, '')
  const overridePath = normalizeRuntimeOverrideFieldPath(rawOverridePath) ?? rawOverridePath
  const allowPacing = multiVUser || (!concurrencyDebugProtocolUnsupportedReason(script.protocol) && hasPacingSessionOverride(replayOptions.runtimeOverrides))
  const ownedOption = DEBUG_OPTION_OWNED_PATHS[overridePath]

  if (ownedOption) {
    const note = `Controlled by the "${ownedOption}" Debug option for this session. ${DEBUG_SESSION_PRECEDENCE}`
    if (overridePath === 'think_time.ignore' && replayOptions.ignoreThinkTime) {
      return { updated: true, value: true, provenanceLabel: 'Debug option', provenanceNote: note }
    }
    if (overridePath === 'error_handling.continue_on_error' && replayOptions.afterFailure !== 'test-run') {
      return {
        updated: true,
        value: debugContinuesAfterFailure(replayOptions, script),
        provenanceLabel: 'Debug option',
        provenanceNote: note,
      }
    }
    return { updated: false, provenanceLabel: 'Debug option', provenanceNote: note }
  }

  if (
    (overridePath === 'pacing' || overridePath.startsWith('pacing.'))
    && !multiVUser
    && !isSessionOverridden(replayOptions.runtimeOverrides, overridePath, allowPacing)
  ) {
    return {
      updated: false,
      provenanceLabel: 'Debug skipped',
      provenanceNote: `${DEBUG_PACING_SKIPPED_LABEL}. Pacing settings are authored for multi-VUser load runs.`,
    }
  }

  if (overridePath === 'http.user_agent' && browserEmulationUserAgent(script.config)) {
    const emulated = browserEmulationUserAgent(script.config)!
    return { updated: true, value: emulated.value, provenanceLabel: 'Script value', provenanceNote: emulated.note }
  }

  if (isSessionOverridden(replayOptions.runtimeOverrides, overridePath, allowPacing)) {
    return {
      updated: true,
      value: sessionOverrideValue(replayOptions.runtimeOverrides, overridePath, allowPacing),
      provenanceLabel: 'Session override',
      provenanceNote: (overridePath === 'pacing' || overridePath.startsWith('pacing.'))
        ? `Pacing: ${DEBUG_MULTI_VUSER_PACING_LABEL}${multiVUser ? '.' : '; single-VUser debug replay still skips pacing.'}`
        : 'Overridden for this Debug session only; the script draft is unchanged.',
    }
  }

  const childOverridePaths = sessionOverridePaths(replayOptions.runtimeOverrides, allowPacing)
    .filter(candidate => candidate.startsWith(`${overridePath}.`))
  if (childOverridePaths.length > 0) {
    const merged = cloneSafeRecord(readConfigValueAtPath(script.config, field.path))
    for (const childPath of childOverridePaths) {
      const suffix = childPath.slice(overridePath.length + 1)
      const childVal = sessionOverrideValue(replayOptions.runtimeOverrides, childPath, allowPacing)
      if (field.type === 'key_value_map' || isMapKeyOverridePath(childPath) || !suffix.includes('.')) {
        if (!FORBIDDEN_OVERRIDE_KEYS.has(suffix)) {
          if (childVal === undefined) {
            delete merged[suffix]
          } else {
            Object.defineProperty(merged, suffix, { value: childVal, enumerable: true, writable: true, configurable: true })
          }
        }
      } else {
        const segments = suffix.split('.')
        if (segments.some(seg => FORBIDDEN_OVERRIDE_KEYS.has(seg))) continue
        let cursor: Record<string, unknown> = merged
        for (let i = 0; i < segments.length - 1; i++) {
          const seg = segments[i]
          cursor[seg] = cloneSafeRecord(cursor[seg])
          cursor = cursor[seg] as Record<string, unknown>
        }
        const leaf = segments[segments.length - 1]
        if (childVal === undefined) {
          delete cursor[leaf]
        } else {
          Object.defineProperty(cursor, leaf, { value: childVal, enumerable: true, writable: true, configurable: true })
        }
      }
    }
    return {
      updated: true,
      value: Object.keys(merged).length > 0 ? merged : undefined,
      provenanceLabel: 'Session override',
      provenanceNote: 'Includes session overrides for this Debug session; the script draft is unchanged.',
    }
  }

  const rawScriptVal = readConfigValueAtPath(script.config, field.path)
  const inherited = effectiveDebugValue(overridePath, { script: script.config, engine: engineDefaults }, allowPacing)
  if (inherited.provenance === 'script' || (rawScriptVal !== undefined && rawScriptVal !== null && rawScriptVal !== '')) {
    return {
      updated: false,
      provenanceLabel: 'Script value',
      provenanceNote: 'Inherited from the script runtime settings.',
    }
  }
  return {
    updated: false,
    provenanceLabel: 'Engine default',
    provenanceNote: 'Unset in session overrides and script defaults; uses the engine default.',
  }
}

/**
 * Contextual Runtime settings help wrapper for Debug mode.
 * Resolves effective values and provenance across Debug options, session
 * overrides, script defaults, and engine defaults before rendering the shared body.
 */
export function DebugRuntimeConfigHelpPanel({
  script,
  replayOptions,
  selectedFieldPath,
  multiVUser = false,
  ...bodyProps
}: DebugRuntimeConfigHelpPanelProps) {
  const engineDefaults = useEngineConfigDefaults()
  const selectedField = selectedFieldPath ? runtimeConfigField(selectedFieldPath) : undefined

  let effectiveScript = script
  let provenanceLabel: string | undefined
  let provenanceNote: string | undefined

  if (selectedField) {
    const resolved = resolveDebugRuntimeFieldOverlay(script, replayOptions, engineDefaults, selectedField, multiVUser)
    provenanceLabel = resolved.provenanceLabel
    provenanceNote = resolved.provenanceNote
    if (resolved.updated) {
      effectiveScript = withScriptFieldValue(script, selectedField.path, resolved.value)
    }
  } else {
    const applicableFields = catalogFieldsForScript(script.protocol || 'http', 'author', {
      webSocketSteps: scriptUsesWebSocketSteps({
        init: script.init ?? [],
        actions: script.actions ?? [],
        teardown: script.teardown ?? [],
      }),
    })
    for (const field of applicableFields) {
      const meta = runtimeConfigField(field.path)
      if (!meta) continue
      const resolved = resolveDebugRuntimeFieldOverlay(script, replayOptions, engineDefaults, meta, multiVUser)
      if (resolved.updated) {
        effectiveScript = withScriptFieldValue(effectiveScript, meta.path, resolved.value)
      }
    }
  }

  return (
    <RuntimeSettingsConfigHelpBody
      script={effectiveScript}
      selectedFieldPath={selectedFieldPath}
      provenanceLabel={provenanceLabel}
      provenanceNote={provenanceNote}
      {...bodyProps}
    />
  )
}

export default ScriptRuntimeSettingsSidebar
