import { useEffect, useState } from 'react'
import {
  RUNTIME_CONFIG_GROUPS,
  runtimeConfigField,
  runtimeConfigFieldDisplayLabel,
  type RuntimeConfigFieldMeta,
} from '../types/generated/runtimeConfigCatalog'
import type { RuntimeConfigFieldRichHelp } from '../types/generated/runtimeConfigHelp'
import type { ScriptDefinition } from '../types/scripts'
import { scriptUsesWebSocketSteps } from './runtimeSettingsModel'
import {
  catalogFieldsForScript,
  getCanonicalGroupForSection,
  type CanonicalRuntimeGroupId,
} from './runtime-settings/canonicalRuntimeTaxonomy'
import { isSensitiveCatalogField } from './runtime-settings/effectiveRuntimeConfigModel'
import type { HTTPTransportTabId, RuntimeSettingsSectionId } from './scriptEditorRuntimeSettingsModel'
import { readConfigValueAtPath, withScriptFieldValue } from './scriptFieldPath'
import type { ReplayOptionsState } from './scriptEditorState'
import { useEngineConfigDefaults } from './debugEngineDefaults'
import {
  DEBUG_OPTION_OWNED_PATHS,
  DEBUG_PACING_SKIPPED_LABEL,
  DEBUG_SESSION_PRECEDENCE,
  browserEmulationUserAgent,
  effectiveDebugValue,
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

type RichHelpLookup = (path: string) => RuntimeConfigFieldRichHelp | undefined

let cachedRichHelpLookup: RichHelpLookup | null = null
let pendingRichHelpLookup: Promise<RichHelpLookup> | null = null

function loadRichHelpLookup(): Promise<RichHelpLookup> {
  if (cachedRichHelpLookup) return Promise.resolve(cachedRichHelpLookup)
  if (!pendingRichHelpLookup) {
    pendingRichHelpLookup = import('../types/generated/runtimeConfigHelp').then(module => {
      cachedRichHelpLookup = module.runtimeConfigRichHelp
      return cachedRichHelpLookup
    })
  }
  return pendingRichHelpLookup
}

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

export interface RuntimeSettingsConfigHelpBodyProps {
  script: Pick<ScriptDefinition, 'config'> & Partial<Pick<ScriptDefinition, 'protocol' | 'init' | 'actions' | 'teardown'>>
  selectedFieldPath?: string | null
  activeGroupId?: CanonicalRuntimeGroupId
  activeSection?: RuntimeSettingsSectionId
  activeHTTPTransportTab?: HTTPTransportTabId
  onClearSelection?: () => void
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
  onAskAgent,
  parityEntries = [],
  paritySummary,
  onOpenImportedSource,
  provenanceLabel,
  provenanceNote,
}: RuntimeSettingsConfigHelpBodyProps) {
  const [richHelpLookup, setRichHelpLookup] = useState<RichHelpLookup | null>(() => cachedRichHelpLookup)

  useEffect(() => {
    if (richHelpLookup) return
    let active = true
    void loadRichHelpLookup()
      .then(lookup => {
        if (active) setRichHelpLookup(() => lookup)
      })
      .catch(() => {})
    return () => {
      active = false
    }
  }, [richHelpLookup])

  const selectedField = selectedFieldPath ? runtimeConfigField(selectedFieldPath) : undefined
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

  if (!selectedField) {
    const protocol = script.protocol || 'http'
    const webSocketSteps = scriptUsesWebSocketSteps({
      init: script.init ?? [],
      actions: script.actions ?? [],
      teardown: script.teardown ?? [],
    })
    const applicableCount = catalogFieldsForScript(protocol, 'author', { webSocketSteps })
      .filter(field => field.group === group.id)
      .length

    return (
      <div className="utility-card runtime-help-card" data-testid="runtime-help-overview">
        <div className="utility-card-header">
          <strong>{group.label}</strong>
          <span className="ux-type-chip">{applicableCount} {applicableCount === 1 ? 'setting' : 'settings'}</span>
        </div>
        <p className="runtime-help-copy">{group.description}</p>
        <p className="utility-empty-state">
          Select or focus any setting in the main panel to view what it controls, its engine default, and the trade-offs of its options.
        </p>
        {parityNotice}
      </div>
    )
  }

  const sensitive = isSensitiveCatalogField(selectedField)
  const rawValue = readConfigValueAtPath(script.config, selectedField.path)
  const currentValueDisplay = sensitive
    ? (isUnsetConfigValue(rawValue) ? 'Not set' : 'Set')
    : formatHelpValue(rawValue, selectedField.unit, 'Unset (uses default)')
  const defaultValueDisplay = sensitive
    ? 'None (sensitive)'
    : selectedField.default !== undefined
      ? formatHelpValue(selectedField.default, selectedField.unit)
      : 'Protocol / automatic default'
  const richHelp = richHelpLookup?.(selectedField.path)
  const whatItDoes = richHelp?.what_it_does || selectedField.description || 'Configures this runtime setting for script execution.'
  const activeOption = resolveActiveOptionValue(selectedField, rawValue, sensitive)
  const rangeBounds = formatRangeBounds(selectedField)
  const title = runtimeConfigFieldDisplayLabel(selectedField.path) ?? selectedField.label
  const askPrompt = `Explain ${title} (${selectedField.path}) and the trade-offs of its options for this ${script.protocol || 'http'} script.`

  return (
    <div className="utility-card runtime-help-card" data-testid="runtime-field-help">
      <div className="utility-card-header">
        <div>
          <strong>{title}</strong>
          <div className="runtime-help-path">
            <code>{selectedField.path}</code>
          </div>
        </div>
        {provenanceLabel && (
          <span className="ux-type-chip" data-testid="runtime-help-provenance-chip">{provenanceLabel}</span>
        )}
        {onClearSelection && (
          <button type="button" className="btn btn-sm btn-ghost" onClick={onClearSelection}>
            Group overview
          </button>
        )}
      </div>

      {provenanceNote && (
        <p className="runtime-help-copy" data-testid="runtime-help-provenance-note">{provenanceNote}</p>
      )}

      <dl className="runtime-help-kv">
        <div>
          <dt>Current value</dt>
          <dd data-testid="runtime-help-current-value">{currentValueDisplay}</dd>
        </div>
        {!sensitive && (
          <div>
            <dt>Engine default</dt>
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

      <div className="utility-subsection">
        <strong>What it does</strong>
        <p className="runtime-help-copy">{whatItDoes}</p>
      </div>

      {richHelp?.implications && (
        <div className="utility-subsection">
          <strong>Implications</strong>
          <p className="runtime-help-copy">{richHelp.implications}</p>
        </div>
      )}

      {selectedField.options && selectedField.options.length > 0 && (
        <div className="utility-subsection">
          <strong>Available choices</strong>
          <div className="utility-stack" data-testid="runtime-help-options">
            {selectedField.options.map(option => {
              const isCurrent = activeOption === option
              const optionLabel = option === '' ? 'Unset (default)' : option
              const note = richHelp?.option_notes?.[option]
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
      )}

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

      {parityNotice}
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

  const selectedField = selectedFieldPath ? runtimeConfigField(selectedFieldPath) : undefined
  const resolvedGroupId = activeGroupId ?? getCanonicalGroupForSection(activeSection, activeHTTPTransportTab)
  const group = RUNTIME_CONFIG_GROUPS.find(candidate => candidate.id === resolvedGroupId) ?? RUNTIME_CONFIG_GROUPS[0]
  const selectedFieldTitle = selectedField
    ? (runtimeConfigFieldDisplayLabel(selectedField.path) ?? selectedField.label)
    : undefined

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
          selectedFieldTitle={selectedFieldTitle}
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
  onAskAgent: (promptText: string) => void
  parityEntries?: RuntimeParityEntry[]
  paritySummary?: string
  onOpenImportedSource?: () => void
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
  activeGroupId,
  activeSection = 'script_config',
  activeHTTPTransportTab = 'request_defaults',
  onClearSelection,
  onAskAgent,
  parityEntries = [],
  paritySummary,
  onOpenImportedSource,
}: DebugRuntimeConfigHelpPanelProps) {
  const engineDefaults = useEngineConfigDefaults()
  const selectedField = selectedFieldPath ? runtimeConfigField(selectedFieldPath) : undefined

  let effectiveScript = script
  let provenanceLabel: string | undefined
  let provenanceNote: string | undefined

  if (selectedField) {
    const rawOverridePath = selectedField.path.replace(/^config\./, '')
    const overridePath = normalizeRuntimeOverrideFieldPath(rawOverridePath) ?? rawOverridePath
    const ownedOption = DEBUG_OPTION_OWNED_PATHS[overridePath]

    if (ownedOption) {
      provenanceLabel = 'Debug option'
      provenanceNote = `Controlled by the "${ownedOption}" Debug option for this session. ${DEBUG_SESSION_PRECEDENCE}`
      if (overridePath === 'think_time.ignore' && replayOptions.ignoreThinkTime) {
        effectiveScript = withScriptFieldValue(script, selectedField.path, true)
      } else if (overridePath === 'error_handling.continue_on_error' && replayOptions.afterFailure !== 'test-run') {
        effectiveScript = withScriptFieldValue(script, selectedField.path, debugContinuesAfterFailure(replayOptions, script))
      }
    } else if (overridePath === 'pacing' || overridePath.startsWith('pacing.')) {
      provenanceLabel = 'Debug skipped'
      provenanceNote = `${DEBUG_PACING_SKIPPED_LABEL}. Pacing settings are authored for multi-VUser load runs.`
    } else if (overridePath === 'http.user_agent' && browserEmulationUserAgent(script.config)) {
      const emulated = browserEmulationUserAgent(script.config)!
      provenanceLabel = 'Script default'
      provenanceNote = emulated.note
      effectiveScript = withScriptFieldValue(script, selectedField.path, emulated.value)
    } else if (isSessionOverridden(replayOptions.runtimeOverrides, overridePath)) {
      const sessionVal = sessionOverrideValue(replayOptions.runtimeOverrides, overridePath)
      provenanceLabel = 'Session override'
      provenanceNote = 'Overridden for this Debug session only; the script draft is unchanged.'
      effectiveScript = withScriptFieldValue(script, selectedField.path, sessionVal)
    } else {
      const childOverridePaths = sessionOverridePaths(replayOptions.runtimeOverrides)
        .filter(field => field.startsWith(`${overridePath}.`))
      if (childOverridePaths.length > 0) {
        provenanceLabel = 'Session override'
        provenanceNote = 'Includes session overrides for this Debug session; the script draft is unchanged.'
        const forbiddenKeys = new Set(['__proto__', 'constructor', 'prototype'])
        const cloneSafeRecord = (raw: unknown): Record<string, unknown> => {
          const out: Record<string, unknown> = Object.create(null)
          if (raw && typeof raw === 'object' && !Array.isArray(raw)) {
            for (const [k, v] of Object.entries(raw as Record<string, unknown>)) {
              if (!forbiddenKeys.has(k)) {
                Object.defineProperty(out, k, { value: v, enumerable: true, writable: true, configurable: true })
              }
            }
          }
          return out
        }
        const merged = cloneSafeRecord(readConfigValueAtPath(script.config, selectedField.path))
        for (const childPath of childOverridePaths) {
          const suffix = childPath.slice(overridePath.length + 1)
          const childVal = sessionOverrideValue(replayOptions.runtimeOverrides, childPath)
          if (selectedField.type === 'key_value_map' || isMapKeyOverridePath(childPath) || !suffix.includes('.')) {
            if (!forbiddenKeys.has(suffix)) {
              if (childVal === undefined) {
                delete merged[suffix]
              } else {
                Object.defineProperty(merged, suffix, { value: childVal, enumerable: true, writable: true, configurable: true })
              }
            }
          } else {
            const segments = suffix.split('.')
            if (segments.some(seg => forbiddenKeys.has(seg))) continue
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
        effectiveScript = withScriptFieldValue(
          script,
          selectedField.path,
          Object.keys(merged).length > 0 ? merged : undefined,
        )
      } else {
        const rawScriptVal = readConfigValueAtPath(script.config, selectedField.path)
        const inherited = effectiveDebugValue(overridePath, { script: script.config, engine: engineDefaults })
        if (inherited.provenance === 'script' || (rawScriptVal !== undefined && rawScriptVal !== null && rawScriptVal !== '')) {
          provenanceLabel = 'Script default'
          provenanceNote = 'Inherited from the script runtime settings.'
        } else {
          provenanceLabel = 'Engine default'
          provenanceNote = 'Unset in session overrides and script defaults; uses the engine default.'
        }
      }
    }
  }

  return (
    <RuntimeSettingsConfigHelpBody
      script={effectiveScript}
      selectedFieldPath={selectedFieldPath}
      activeGroupId={activeGroupId}
      activeSection={activeSection}
      activeHTTPTransportTab={activeHTTPTransportTab}
      onClearSelection={onClearSelection}
      onAskAgent={onAskAgent}
      parityEntries={parityEntries}
      paritySummary={paritySummary}
      onOpenImportedSource={onOpenImportedSource}
      provenanceLabel={provenanceLabel}
      provenanceNote={provenanceNote}
    />
  )
}

export default ScriptRuntimeSettingsSidebar
