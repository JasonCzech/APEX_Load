import { useEffect, useId, useMemo, useRef, type ReactNode } from 'react'
import {
  runtimeConfigField,
  runtimeConfigFieldDisplayLabel,
  type RuntimeConfigFieldMeta,
} from '../types/generated/runtimeConfigCatalog'
import { lookupConfigRichHelp, useDslHelpCatalog } from './dslHelpCatalog'
import {
  getScenarioStepHelp,
  parseSelectedScenarioField,
  RUNTIME_CONFIG_EXTRA_NOTES,
  RUNTIME_UNCATALOGED_FIELD_HELP,
  SCENARIO_FIELD_HELP,
  type ConfiguredScenarioItem,
  type RuntimeViewHelpId,
  type ScenarioRightRailTab,
  type ScenarioRunHelpSection,
  type ScenarioRuntimeHelpScope,
} from './scenarioContextualHelp'
import { runtimeFieldEffectiveDefault } from './runtime-settings/runtimeEffectiveDefaults'
import { isWholeValueSensitiveCatalogField } from './runtime-settings/effectiveRuntimeConfigModel'
import type { SelectedSettingTarget } from './settingsHelpCatalog'
import type { ScenarioSourceMode, ScenarioWizardStep } from './scenarioWizardUtils'
import EmptyState from './ux/EmptyState'
import PanelToggle from './ux/PanelToggle'
import TabList from './ux/TabList'
import { useViewportMaxHeight } from './ux/useSectionListKeys'
import './SettingsRightRail.css'

export interface ScenarioFieldValueInfo {
  currentValueText: string
  defaultValueText?: string
  statusBadge?: 'Configured' | 'Override' | 'Default' | 'Inherited' | 'Needs attention'
  activeOptionValue?: string
  activeOptionValues?: readonly string[]
  scopeLabelOverride?: string
}

export interface ScenarioRightRailProps {
  open: boolean
  activeTab: ScenarioRightRailTab
  onToggleOpen: () => void
  onSelectTab: (tab: ScenarioRightRailTab) => void
  step: ScenarioWizardStep
  runSection?: ScenarioRunHelpSection
  runtimeView?: RuntimeViewHelpId
  runtimeScope?: ScenarioRuntimeHelpScope
  sourceMode: ScenarioSourceMode
  isGoalDriven: boolean
  showModelPreview: boolean
  sourcePending: boolean
  previewNode?: ReactNode
  configuredItems: readonly ConfiguredScenarioItem[]
  onJumpToStep: (step: ScenarioWizardStep, runSection?: ScenarioRunHelpSection) => void
  selectedField?: SelectedSettingTarget | null
  onClearSelection?: () => void
  describeFieldValue?: (target: SelectedSettingTarget) => ScenarioFieldValueInfo | null
}

function tabStatusLabel(status: ConfiguredScenarioItem['status']): string {
  switch (status) {
    case 'attention':
      return 'Needs attention'
    case 'configured':
      return 'Set'
    case 'default':
    default:
      return 'Default'
  }
}

function formatRuntimeFieldBounds(meta: RuntimeConfigFieldMeta): string | undefined {
  if (meta.min === undefined && meta.max === undefined) return undefined
  const unitSuffix = meta.unit ? (meta.unit === 'pct' ? '%' : ` ${meta.unit}`) : ''
  const minText = meta.min !== undefined ? `${meta.exclusive_min ? '>' : '≥'} ${meta.min}${unitSuffix}` : undefined
  const maxText = meta.max !== undefined ? `${meta.exclusive_max ? '<' : '≤'} ${meta.max}${unitSuffix}` : undefined
  if (minText && maxText) return `${minText} to ${maxText}`
  return minText ?? maxText
}

function formatRuntimeDefaultValue(meta: RuntimeConfigFieldMeta, path: string): string {
  if (meta.secret || isWholeValueSensitiveCatalogField(meta)) return 'None (sensitive)'
  const eff = runtimeFieldEffectiveDefault(path)
  if (eff === undefined || eff === null || eff === '') return 'Protocol / automatic default'
  if (typeof eff === 'boolean') return eff ? 'Enabled' : 'Disabled'
  if (Array.isArray(eff)) return eff.length === 0 ? 'Empty list' : `${eff.length} item${eff.length === 1 ? '' : 's'}`
  if (typeof eff === 'object') return `${Object.keys(eff).length} key${Object.keys(eff).length === 1 ? '' : 's'}`
  if (typeof eff === 'number') {
    if (meta.unit === 'pct') return `${eff}%`
    return meta.unit ? `${eff} ${meta.unit}` : String(eff)
  }
  return String(eff)
}

export default function ScenarioRightRail({
  open,
  activeTab,
  onToggleOpen,
  onSelectTab,
  step,
  runSection,
  runtimeView,
  runtimeScope,
  sourceMode,
  isGoalDriven,
  showModelPreview,
  sourcePending,
  previewNode,
  configuredItems,
  onJumpToStep,
  selectedField,
  onClearSelection,
  describeFieldValue,
}: ScenarioRightRailProps) {
  const railId = useId()
  const previewTabId = useId()
  const helpTabId = useId()
  const configuredTabId = useId()
  const previewTabRef = useRef<HTMLButtonElement>(null)
  const helpTabRef = useRef<HTMLButtonElement>(null)
  const configuredTabRef = useRef<HTMLButtonElement>(null)
  const viewportRef = useViewportMaxHeight({
    maxHeightProperty: '--settings-right-rail-max-height',
    minWidthPx: 1321,
  })

  const parsedSelectedField = useMemo(() => parseSelectedScenarioField(selectedField), [selectedField])
  const needsRuntimeCatalog = activeTab === 'help' && parsedSelectedField?.kind === 'runtime-config'
  const { catalog: helpCatalog } = useDslHelpCatalog(needsRuntimeCatalog)

  useEffect(() => {
    if (!open) return
    const ref = activeTab === 'preview'
      ? previewTabRef.current
      : activeTab === 'help'
        ? helpTabRef.current
        : configuredTabRef.current
    ref?.scrollIntoView?.({ block: 'nearest', inline: 'nearest' })
  }, [activeTab, open])

  const helpTopic = getScenarioStepHelp(step, { runSection, runtimeView, runtimeScope, sourceMode, isGoalDriven })
  const configuredCount = configuredItems.filter(item => item.status === 'configured').length
  const attentionCount = configuredItems.filter(item => item.status === 'attention').length

  const resolvedFieldCard = useMemo(() => {
    if (!selectedField || !parsedSelectedField) return null
    const live = describeFieldValue?.(selectedField) ?? null

    if (parsedSelectedField.kind === 'runtime-config') {
      const meta = runtimeConfigField(`config.${parsedSelectedField.path}`)
      if (!meta) {
        const fallback = RUNTIME_UNCATALOGED_FIELD_HELP[parsedSelectedField.path]
        if (!fallback) return null
        return {
          label: fallback.label,
          codePath: parsedSelectedField.path,
          rowIndex: undefined as number | undefined,
          statusBadge: live?.statusBadge ?? 'Inherited',
          currentValueText: live?.currentValueText ?? 'Inherited',
          defaultValueText: live?.defaultValueText ?? fallback.defaultValue,
          bounds: fallback.bounds,
          scopeLabel: live?.scopeLabelOverride ?? (runtimeScope === 'group' ? 'Group runtime override' : 'Scenario runtime default'),
          whatItDoes: fallback.whatItDoes,
          implications: fallback.implications,
          options: fallback.options,
          activeOptionValue: live?.activeOptionValue,
          activeOptionValues: live?.activeOptionValues,
          isRuntimeSettings: true,
        }
      }
      const rich = lookupConfigRichHelp(helpCatalog, parsedSelectedField.path)
      const extraNote = RUNTIME_CONFIG_EXTRA_NOTES[parsedSelectedField.path]
      const label = runtimeConfigFieldDisplayLabel(parsedSelectedField.path) ?? meta.label
      const defaultValueText = live?.defaultValueText ?? formatRuntimeDefaultValue(meta, parsedSelectedField.path)
      const currentValueText = live?.currentValueText ?? `Inherited (${defaultValueText})`
      const scopeLabel = live?.scopeLabelOverride ?? (runtimeScope === 'group' ? 'Group runtime override' : 'Scenario runtime default')
      const baseWhat = rich?.what_it_does || meta.description || 'Configures this runtime setting for script execution.'
      const whatItDoes = extraNote && !baseWhat.includes(extraNote) ? `${baseWhat} ${extraNote}` : baseWhat
      const optionNotes = rich?.option_notes
      const options = meta.options?.map(value => ({
        value,
        label: value === '' ? 'Unset (inherit / default)' : value,
        description: (optionNotes && Object.prototype.hasOwnProperty.call(optionNotes, value) ? optionNotes[value] : undefined) || '',
      }))
      return {
        label,
        codePath: parsedSelectedField.path,
        rowIndex: undefined as number | undefined,
        statusBadge: live?.statusBadge ?? 'Inherited',
        currentValueText,
        defaultValueText,
        bounds: formatRuntimeFieldBounds(meta),
        scopeLabel,
        whatItDoes,
        implications: rich?.implications,
        options,
        activeOptionValue: live?.activeOptionValue,
        activeOptionValues: live?.activeOptionValues,
        isRuntimeSettings: true,
      }
    }

    const entry = SCENARIO_FIELD_HELP[parsedSelectedField.key]
    if (!entry) return null
    return {
      label: entry.label,
      codePath: entry.key,
      rowIndex: parsedSelectedField.rowIndex,
      statusBadge: live?.statusBadge ?? 'Configured',
      currentValueText: live?.currentValueText ?? 'Configured in builder',
      defaultValueText: live?.defaultValueText ?? entry.defaultValue,
      bounds: entry.bounds,
      scopeLabel: live?.scopeLabelOverride ?? entry.scopeLabel,
      whatItDoes: entry.whatItDoes,
      implications: entry.implications,
      options: entry.options,
      activeOptionValue: live?.activeOptionValue,
      activeOptionValues: live?.activeOptionValues,
      isRuntimeSettings: step === 'run' && runSection === 'runtime',
    }
  }, [describeFieldValue, helpCatalog, parsedSelectedField, runSection, runtimeScope, selectedField, step])

  const fieldHelpIndicator = Boolean(selectedField && resolvedFieldCard && activeTab !== 'help')

  if (!open) {
    return (
      <PanelToggle
        side="end"
        expanded={false}
        panelName="scenario companion panel"
        collapsedLabel="Preview, help & configured"
        controls={railId}
        className="settings-right-rail-restore ux-panel-rail"
        onToggle={onToggleOpen}
      />
    )
  }

  return (
    <aside
      ref={viewportRef}
      id={railId}
      className="settings-right-rail scenario-right-rail"
      aria-label="Scenario companion"
      data-testid="scenario-right-rail"
    >
      <div className="settings-right-rail-header">
        <TabList className="settings-right-rail-tabs ux-underline-tabs" aria-label="Scenario companion views">
          <button
            ref={previewTabRef}
            id={previewTabId}
            type="button"
            role="tab"
            aria-selected={activeTab === 'preview'}
            tabIndex={activeTab === 'preview' ? 0 : -1}
            className="settings-right-rail-tab ux-underline-tab"
            onClick={() => onSelectTab('preview')}
          >
            Preview
          </button>
          <button
            ref={helpTabRef}
            id={helpTabId}
            type="button"
            role="tab"
            aria-selected={activeTab === 'help'}
            tabIndex={activeTab === 'help' ? 0 : -1}
            className="settings-right-rail-tab ux-underline-tab"
            onClick={() => onSelectTab('help')}
          >
            <span>Contextual help</span>
            {fieldHelpIndicator && (
              <span className="settings-right-rail-count" data-testid="scenario-field-help-indicator">
                Field
              </span>
            )}
          </button>
          <button
            ref={configuredTabRef}
            id={configuredTabId}
            type="button"
            role="tab"
            aria-selected={activeTab === 'configured'}
            tabIndex={activeTab === 'configured' ? 0 : -1}
            className="settings-right-rail-tab ux-underline-tab"
            onClick={() => onSelectTab('configured')}
          >
            <span>Configured</span>
            <span className="settings-right-rail-count">{configuredCount}</span>
          </button>
        </TabList>
        <PanelToggle
          side="end"
          expanded={true}
          panelName="scenario companion panel"
          controls={railId}
          onToggle={onToggleOpen}
        />
      </div>

      <section
        role="tabpanel"
        aria-labelledby={previewTabId}
        hidden={activeTab !== 'preview'}
      >
        {activeTab === 'preview' && (
          <div className="settings-right-rail-panel-body" data-testid="scenario-rail-preview-panel">
            {showModelPreview && previewNode ? (
              <div className="scenario-builder-preview">
                {previewNode}
              </div>
            ) : (
              <EmptyState
                title={sourcePending ? 'Apply a workload source to preview' : 'Preview waiting on scripts and load shape'}
                hint={sourcePending
                  ? sourceMode === 'existing'
                    ? 'Select a scenario to copy so its load curve and run settings can be previewed here.'
                    : 'Previous load settings stay active until you apply a replacement workload source.'
                  : 'Choose at least one script in Start and pick a load shape in Model & shape to plot the demand curve.'}
              />
            )}
          </div>
        )}
      </section>

      <section
        role="tabpanel"
        aria-labelledby={helpTabId}
        hidden={activeTab !== 'help'}
      >
        {activeTab === 'help' && (
          <div className="settings-right-rail-panel-body" data-testid="scenario-rail-help-panel">
            {resolvedFieldCard ? (
              <div className="settings-companion-card" data-testid="scenario-field-help">
                <div className="settings-companion-card-header">
                  <div className="settings-companion-card-heading">
                    <h3>{resolvedFieldCard.label}</h3>
                    <div className="settings-help-path">
                      <code>
                        {resolvedFieldCard.rowIndex !== undefined
                          ? `${resolvedFieldCard.codePath} #${resolvedFieldCard.rowIndex + 1}`
                          : resolvedFieldCard.codePath}
                      </code>
                    </div>
                  </div>
                  {onClearSelection && (
                    <button
                      type="button"
                      className="btn btn-sm btn-ghost"
                      onClick={onClearSelection}
                    >
                      {resolvedFieldCard.isRuntimeSettings ? 'Subtab overview' : 'Step overview'}
                    </button>
                  )}
                </div>

                <div className="settings-companion-badges">
                  <span
                    className={`settings-companion-chip ${
                      resolvedFieldCard.statusBadge === 'Needs attention'
                        ? 'unsaved'
                        : resolvedFieldCard.statusBadge === 'Configured' || resolvedFieldCard.statusBadge === 'Override'
                          ? 'changed'
                          : ''
                    }`}
                  >
                    {resolvedFieldCard.statusBadge}
                  </span>
                </div>

                <dl className="settings-help-kv">
                  <div>
                    <dt>Current value</dt>
                    <dd data-testid="scenario-help-current-value">{resolvedFieldCard.currentValueText}</dd>
                  </div>
                  {resolvedFieldCard.defaultValueText !== undefined && (
                    <div>
                      <dt>Default</dt>
                      <dd data-testid="scenario-help-default-value">{resolvedFieldCard.defaultValueText}</dd>
                    </div>
                  )}
                  {resolvedFieldCard.bounds && (
                    <div>
                      <dt>Bounds</dt>
                      <dd>{resolvedFieldCard.bounds}</dd>
                    </div>
                  )}
                  <div>
                    <dt>Applies to</dt>
                    <dd>{resolvedFieldCard.scopeLabel}</dd>
                  </div>
                </dl>

                <div className="settings-help-subsection">
                  <h4>What it does</h4>
                  <p className="settings-help-copy">{resolvedFieldCard.whatItDoes}</p>
                </div>

                {resolvedFieldCard.implications && (
                  <div className="settings-help-subsection">
                    <h4>Implications</h4>
                    <p className="settings-help-copy">{resolvedFieldCard.implications}</p>
                  </div>
                )}

                {resolvedFieldCard.options && resolvedFieldCard.options.length > 0 && (
                  <div className="settings-help-subsection">
                    <h4>Options</h4>
                    <ul className="settings-help-options">
                      {resolvedFieldCard.options.map(option => {
                        const isCurrent = resolvedFieldCard.activeOptionValues !== undefined
                          ? resolvedFieldCard.activeOptionValues.includes(option.value)
                          : resolvedFieldCard.activeOptionValue === option.value
                        return (
                          <li
                            key={option.value || '__empty__'}
                            className={`settings-help-option${isCurrent ? ' current' : ''}`}
                          >
                            <div className="settings-help-option-head">
                              <strong>{option.label}</strong>
                              {isCurrent && (
                                <span className="settings-companion-chip changed">Active</span>
                              )}
                            </div>
                            {option.description && <p className="settings-help-copy">{option.description}</p>}
                          </li>
                        )
                      })}
                    </ul>
                  </div>
                )}
              </div>
            ) : (
              <div className="settings-companion-card">
                <div className="settings-companion-card-header">
                  <div className="settings-companion-card-heading">
                    <h3 className="settings-companion-eyebrow">{helpTopic.eyebrow}</h3>
                    <strong>{helpTopic.title}</strong>
                  </div>
                </div>
                <p className="scenario-rail-copy">{helpTopic.summary}</p>
                <ul className="scenario-rail-points">
                  {helpTopic.points.map(point => (
                    <li key={point}>{point}</li>
                  ))}
                </ul>
                <a className="scenario-rail-doc-link" href={helpTopic.docsHash}>
                  {helpTopic.docsLabel}
                </a>
                <p className="settings-companion-hint">
                  Focus or select any field in the builder to view field-level guidance, defaults, and current values here.
                </p>
              </div>
            )}
          </div>
        )}
      </section>

      <section
        role="tabpanel"
        aria-labelledby={configuredTabId}
        hidden={activeTab !== 'configured'}
      >
        {activeTab === 'configured' && (
          <div className="settings-right-rail-panel-body" data-testid="scenario-rail-configured-panel">
            <div className="settings-companion-card">
              <div className="settings-companion-card-header">
                <div className="settings-companion-card-heading">
                  <h3 className="settings-companion-eyebrow">Scenario summary</h3>
                  <strong>{configuredCount} configured section{configuredCount === 1 ? '' : 's'}</strong>
                </div>
                {attentionCount > 0 && (
                  <span className="settings-companion-chip unsaved">{attentionCount} to check</span>
                )}
              </div>
              <ul className="scenario-rail-configured-list">
                {configuredItems.map(item => (
                  <li key={item.id} className="scenario-rail-configured-item">
                    <div className="scenario-rail-configured-meta">
                      <span className="scenario-rail-configured-label">{item.label}</span>
                      <span className={`settings-companion-chip ${item.status === 'attention' ? 'unsaved' : item.status === 'configured' ? 'changed' : ''}`}>
                        {tabStatusLabel(item.status)}
                      </span>
                    </div>
                    <p className="scenario-rail-configured-value">{item.value}</p>
                    <button
                      type="button"
                      className="link-button scenario-rail-jump"
                      onClick={() => onJumpToStep(item.step, item.runSection)}
                    >
                      {item.jumpLabel}
                    </button>
                  </li>
                ))}
              </ul>
            </div>
          </div>
        )}
      </section>
    </aside>
  )
}
