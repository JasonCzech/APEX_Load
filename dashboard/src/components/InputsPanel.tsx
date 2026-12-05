import { Fragment, useCallback, useEffect, useId, useMemo, useRef, useState } from 'react'
import EmptyState from './ux/EmptyState'
import LoadingState from './ux/LoadingState'
import Notice from './ux/Notice'
import { formatParameterTypeLabel } from './parameterChoiceCopy'
import ParameterOverrideDialog, { type ParameterOverrideDataSource } from './ParameterOverrideDialog'
import ScenarioDataBindings from './ScenarioDataBindings'
import {
  applyBindingsToNeeds,
  applyParameterPatch,
  describeParameterPolicy,
  describeParameterValue,
  groupOverridesFor,
  hasParameterPatch,
  issueKey,
  issuesFor,
  LAYER_LABELS,
  normalizeGroupName,
  overrideProvenance,
  patchFor,
  SOURCE_LABELS,
  staleOverrideNames,
  winningLayer,
  withGroupOverrides,
  withParameterPatch,
} from './inputsModel'
import {
  bindingColumns,
  bindingForNeed,
  dataBindingMismatches,
  dataPoolColumnNames,
  formatDataSelectionStrategy,
  scenarioDataNeeds,
  type DataTableChoice,
  type ScenarioDataNeed,
} from './scenarioDataBindingModel'
import { isLinkedDataset } from './linkedDatasetModel'
import { useDataPools } from './useDataPools'
import { useProjectLiveTables } from './useProjectLiveTables'
import type { ScenarioDataPoolBinding } from '../types/dataPools'
import type {
  EffectiveDataNeed,
  EffectiveInputsGroup,
  EffectiveInputsIssue,
  EffectiveInputsResponse,
  EffectiveParameter,
  GroupParameterOverrides,
  InputLayer,
  ParameterPatch,
} from '../types/inputs'
import type { ScriptParameterDefinition } from '../types/scripts'
import type { StoredScript } from '../types/storedContent'
import './parityPanels.css'
import './InputsPanel.css'

export interface InputsPanelCapabilities {
  /** Bindings may be added, changed and removed at this layer. */
  editBindings: boolean
  /** The tables a binding may be at this layer. */
  tableChoices: DataTableChoice[]
  /** Parameters may be overridden at this layer. */
  editParameters: boolean
}

export type InputsPanelGroup = EffectiveInputsGroup

export interface InputsPanelProps {
  projectId?: string
  layer: InputLayer
  /** Effective inputs of everything below this layer (for a created run: its current effective inputs). */
  inherited?: EffectiveInputsResponse
  inheritedLoading?: boolean
  inheritedError?: string
  onRetryInherited?: () => void
  /** This layer's bindings. Scenario: all of its bindings. Plan entry and run: only the bindings this layer adds or replaces. */
  bindings: ScenarioDataPoolBinding[]
  onBindingsChange?: (bindings: ScenarioDataPoolBinding[]) => void
  /** This layer's sparse overrides: group key -> parameter -> patch. */
  parameterOverrides: GroupParameterOverrides
  onParameterOverridesChange?: (overrides: GroupParameterOverrides) => void
  /** The groups' scripts (list entries are enough; the binding editor loads details). */
  scripts: StoredScript[]
  capabilities: InputsPanelCapabilities
  /** May import rows, edit pool rows and configure live-table output. */
  canManageDataPools: boolean
  /** May import CSV rows into a pool from the preview. */
  canImportRows: boolean
  disabled?: boolean
  /** Server findings for this layer (WS3-07). */
  issues?: EffectiveInputsIssue[]
  /** Opens with this group expanded and scrolled into view. */
  focusGroup?: string
  /** Heading tag for group subsections (Data, Parameters) and bindings section. */
  sectionHeadingLevel?: 'h2' | 'h3' | 'h4' | 'h5'
  /** 'parameters' shows only each group's parameters: no data table and no bindings. */
  sections?: 'all' | 'parameters'
  /** Parameters mode: opens where data findings are fixed. */
  onOpenData?: () => void
  /** Parameters not editable here: opens where they are. */
  onEditParameters?: () => void
}

interface EditingParameterState {
  groupName: string
  inherited: ScriptParameterDefinition
  patch?: ParameterPatch
  parameterNames: string[]
  dataSources: ParameterOverrideDataSource[]
  readOnlyFields?: string[]
  editKey: string
}

const PARAMETERS_INTRO = "Adjust each group's parameters for this scenario. Runs, schedules and plan entries of the scenario start from these."

const INTRO: Record<InputLayer, string> = {
  scenario: 'Choose where each script group reads its data and adjust its parameters for this scenario. Runs, schedules and plan entries of the scenario start from these.',
  plan_entry: "Change the data and parameters this entry's run uses. Anything you do not change comes from the scenario and its scripts.",
  run: 'Change the data and parameters for this run only. Anything you do not change comes from the scenario and its scripts.',
}

const BINDINGS_HEADING: Record<InputLayer, string> = {
  scenario: 'Data bindings',
  plan_entry: 'Data bindings for this entry',
  run: 'Data bindings for this run',
}

const BINDINGS_HELP: Record<InputLayer, string> = {
  scenario: "A binding supplies one alias to every group. Reference a column as {{data.alias.column}}. A binding with the same alias as a script's own data source replaces that source.",
  plan_entry: "A binding here replaces the data a script supplies under the same name; the scripts' other data stays.",
  run: "A binding here replaces the data a script supplies under the same name; the scripts' other data stays for this run.",
}

const BINDINGS_EMPTY: Record<InputLayer, { title: string; hint: string } | undefined> = {
  scenario: undefined,
  plan_entry: {
    title: 'No data bindings changed for this entry.',
    hint: 'Scripts use their own data unless a binding here replaces it.',
  },
  run: {
    title: 'No data bindings changed for this run.',
    hint: 'Script data and execution plan bindings still apply unless replaced here.',
  },
}

const BINDINGS_READONLY: Record<InputLayer, string> = {
  scenario: 'You do not have permission to change data bindings.',
  plan_entry: 'You do not have permission to change data bindings for this execution plan entry.',
  run: 'Data bindings are fixed when a run is created. To use different data, revise the run.',
}

function normalizeKey(value: string): string {
  return value.trim().toLowerCase()
}

function escapeAttrValue(value: string): string {
  return value.replace(/\\/g, '\\\\').replace(/"/g, '\\"')
}

function buildScenarioNeedFallback(groupName: string, need: EffectiveDataNeed): ScenarioDataNeed {
  return {
    alias: need.alias,
    columns: need.columns || [],
    operations: [],
    nativeOperations: [],
    mutates: false,
    kinds: [],
    readsEachIteration: Boolean(need.reads_each_iteration),
    scripts: [groupName],
  }
}

function renderValueSummary(parameter: ScriptParameterDefinition, includePolicy = false): { text: string; full?: string } {
  const value = describeParameterValue(parameter)
  const policy = includePolicy ? describeParameterPolicy(parameter) : ''
  const summary = policy ? `${value} · ${policy}` : value
  if (summary.length <= 120) {
    return policy ? { text: summary, full: summary } : { text: summary }
  }
  return { text: `${summary.slice(0, 119)}…`, full: summary }
}

function groupReactKey(group: EffectiveInputsGroup, index: number): string {
  return `${index}:${group.group_index}:${group.name}`
}

function sharedIssueSignature(issue: EffectiveInputsIssue): string {
  return [
    issue.severity,
    issue.code || '',
    normalizeKey(issue.alias || ''),
    normalizeKey(issue.parameter || ''),
    issue.field || '',
    issue.message.trim(),
  ].join('|')
}

export default function InputsPanel({
  projectId,
  layer,
  inherited,
  inheritedLoading = false,
  inheritedError,
  onRetryInherited,
  bindings,
  onBindingsChange,
  parameterOverrides,
  onParameterOverridesChange,
  scripts,
  capabilities,
  canManageDataPools,
  canImportRows,
  disabled = false,
  issues,
  focusGroup,
  sectionHeadingLevel = 'h5',
  sections = 'all',
  onOpenData,
  onEditParameters,
}: InputsPanelProps) {
  const SectionHeading = sectionHeadingLevel
  const parametersOnly = sections === 'parameters'
  const id = useId()
  const panelRef = useRef<HTMLElement>(null)
  const bindingsRef = useRef<HTMLElement>(null)
  const focusedGroupRef = useRef<HTMLDetailsElement | null>(null)
  const pendingFocusAliasRef = useRef<string | null>(null)
  const pendingFocusEditRef = useRef<string | null>(null)

  const [focusTick, setFocusTick] = useState(0)
  const [announcement, setAnnouncement] = useState('')
  const [editing, setEditing] = useState<EditingParameterState | null>(null)
  const [closedGroups, setClosedGroups] = useState<Set<string>>(() => new Set())
  const [openedExtraGroups, setOpenedExtraGroups] = useState<Set<string>>(() => new Set())

  useEffect(() => {
    const el = panelRef.current
    if (!el) return
    const syncNarrow = (width: number) => {
      if (width > 0 && width <= 640) el.setAttribute('data-narrow', 'true')
      else el.removeAttribute('data-narrow')
    }
    syncNarrow(el.getBoundingClientRect().width)
    if (typeof ResizeObserver === 'undefined') return
    const observer = new ResizeObserver(entries => {
      for (const entry of entries) {
        syncNarrow(entry.contentRect.width || el.getBoundingClientRect().width)
      }
    })
    observer.observe(el)
    return () => observer.disconnect()
  }, [])

  const rawGroups = useMemo(() => inherited?.groups ?? [], [inherited?.groups])

  const openGroups = useMemo(() => {
    const next = new Set<string>()
    const normalizedFocus = focusGroup ? normalizeGroupName(focusGroup) : ''
    rawGroups.forEach((group, index) => {
      const key = groupReactKey(group, index)
      const defaultOpen = rawGroups.length <= 3 || index === 0
        || (Boolean(normalizedFocus) && normalizeGroupName(group.name) === normalizedFocus)
      if ((defaultOpen && !closedGroups.has(key)) || openedExtraGroups.has(key)) {
        next.add(key)
      }
    })
    return next
  }, [closedGroups, focusGroup, openedExtraGroups, rawGroups])

  const toggleGroup = useCallback((groupKey: string, isOpen: boolean, defaultOpen: boolean) => {
    setClosedGroups(prev => {
      const next = new Set(prev)
      if (!isOpen && defaultOpen) next.add(groupKey)
      else next.delete(groupKey)
      return next
    })
    setOpenedExtraGroups(prev => {
      const next = new Set(prev)
      if (isOpen && !defaultOpen) next.add(groupKey)
      else next.delete(groupKey)
      return next
    })
  }, [])

  // Parameters only: no data rows or bindings are shown, so no pool or table is loaded.
  const dataPools = useDataPools(parametersOnly ? undefined : projectId)
  const usesProjectTable = useMemo(
    () => !parametersOnly && (bindings.some(binding => binding.scope === 'project')
      || rawGroups.some(group => group.data.some(need => need.source === 'project_table' || Boolean(need.project_table_id)))),
    [bindings, parametersOnly, rawGroups],
  )
  const projectTables = useProjectLiveTables(projectId, usesProjectTable)

  const dedupedIssues = useMemo(() => {
    const sourceIssues = issues ?? inherited?.issues ?? []
    const seen = new Set<string>()
    const unique: EffectiveInputsIssue[] = []
    for (const issue of sourceIssues) {
      const key = issueKey(issue)
      if (seen.has(key)) continue
      seen.add(key)
      unique.push(issue)
    }
    return unique
  }, [inherited?.issues, issues])

  useEffect(() => {
    const targetAlias = pendingFocusAliasRef.current
    if (!targetAlias) return
    const container = bindingsRef.current
    if (!container) return
    const wanted = normalizeKey(targetAlias)
    const fieldsets = [...container.querySelectorAll<HTMLElement>('[data-binding-alias]')]
    const match = fieldsets.find(el => normalizeKey(el.getAttribute('data-binding-alias') || '') === wanted)
    if (!match) return
    pendingFocusAliasRef.current = null
    if (typeof match.scrollIntoView === 'function') {
      match.scrollIntoView({ block: 'nearest' })
    }
    const focusTarget = match.querySelector<HTMLElement>(
      'select:not(:disabled), input:not(:disabled), textarea:not(:disabled), button:not(:disabled)',
    )
    focusTarget?.focus()
  }, [bindings, focusTick])

  useEffect(() => {
    const targetEditKey = pendingFocusEditRef.current
    if (!targetEditKey || !panelRef.current) return
    pendingFocusEditRef.current = null
    const target = panelRef.current.querySelector<HTMLElement>(
      `[data-inputs-edit="${escapeAttrValue(targetEditKey)}"]`,
    )
    target?.focus()
  }, [parameterOverrides])

  useEffect(() => {
    if (focusGroup && focusedGroupRef.current && typeof focusedGroupRef.current.scrollIntoView === 'function') {
      focusedGroupRef.current.scrollIntoView({ block: 'nearest' })
    }
  }, [focusGroup])

  const computed = useMemo(() => {
    const handledKeys = new Set<string>()
    const handledSharedSignatures = new Set<string>()
    const markHandled = (issue: EffectiveInputsIssue) => {
      handledKeys.add(issueKey(issue))
      if (issue.alias || issue.code === 'unknown_parameter') {
        handledSharedSignatures.add(sharedIssueSignature(issue))
      }
    }
    const knownNormalizedGroups = new Set(rawGroups.map(group => normalizeGroupName(group.name)))
    const unknownGroupKeys = inherited
      ? Object.keys(parameterOverrides).filter(key => {
        if (knownNormalizedGroups.has(normalizeGroupName(key))) return false
        const groupMap = parameterOverrides[key]
        return Boolean(groupMap && Object.values(groupMap).some(hasParameterPatch))
      })
      : []

    for (const key of unknownGroupKeys) {
      const normalized = normalizeGroupName(key)
      for (const issue of dedupedIssues) {
        if (issue.code === 'unknown_group' && issue.group && normalizeGroupName(issue.group) === normalized) {
          markHandled(issue)
        }
      }
    }

    const configuredBindings = bindings.filter(binding =>
      Boolean(binding.alias?.trim())
      && Boolean(binding.pool_id || binding.project_table_id || binding.access_mode === 'live'),
    )

    const groupViews = rawGroups.map(group => {
      const matchingScript = scripts.find(script => script.id === group.script_id)
      const scriptSources = matchingScript?.script?.data_sources || []
      // The script's datasets that link a data pool, so an override names what it replaces.
      const scriptLinkSet = new Set<string>([
        ...scriptSources.filter(source => isLinkedDataset(source) || (source.type || '').trim().toLowerCase() === 'live_table').map(source => normalizeKey(source.name)),
        ...group.data
          .filter(need => need.source === 'data_pool' && need.layer === 'script')
          .map(need => normalizeKey(need.alias)),
      ])
      // A link is the script's own dataset too: a binding of its name replaces it.
      const scriptSourceSet = new Set<string>([
        ...scriptSources.map(source => normalizeKey(source.name)),
        ...group.data
          .filter(need => need.source === 'script' || need.replaces_script_source)
          .map(need => normalizeKey(need.alias)),
        ...scriptLinkSet,
      ])

      const needs = applyBindingsToNeeds(
        group.data,
        configuredBindings,
        layer,
        dataPools.nameOf,
        [...scriptSourceSet],
      )

      const parsedScenarioNeeds = matchingScript ? scenarioDataNeeds([matchingScript]) : []

      const dataRows = needs.map(need => {
        const aliasKey = normalizeKey(need.alias)
        const layerBinding = bindings.find(candidate => normalizeKey(candidate.alias) === aliasKey)
        const configuredBinding = configuredBindings.find(candidate => normalizeKey(candidate.alias) === aliasKey)
        const rowIssues = issuesFor(dedupedIssues, { group: group.name, alias: need.alias })
        for (const issue of rowIssues) {
          markHandled(issue)
        }

        const matchedScriptNeed = parsedScenarioNeeds.find(candidate => normalizeKey(candidate.alias) === aliasKey)
        const scenarioNeed = matchedScriptNeed || buildScenarioNeedFallback(group.script_name || group.name, need)
        const mismatches: string[] = []
        if (configuredBinding) {
          const pool = dataPools.pools.find(candidate => candidate.id === configuredBinding.pool_id)
          const projectTable = projectTables.tables.find(
            candidate => candidate.id === configuredBinding.project_table_id,
          )
          const availableCols = bindingColumns(
            configuredBinding,
            dataPoolColumnNames(pool),
            projectTable?.columns,
          )
          for (const msg of dataBindingMismatches(configuredBinding, scenarioNeed, {
            columns: availableCols,
            kind: projectTable?.profile,
          })) {
            if (!rowIssues.some(issue => issue.message === msg) && !mismatches.includes(msg)) {
              mismatches.push(msg)
            }
          }
        }

        return {
          need,
          scenarioNeed,
          layerBinding,
          rowIssues,
          mismatches,
          // The server names the replaced dataset's type; a binding added here has not been checked yet.
          overridesLink: Boolean(need.replaces_script_source) && (need.replaced_source_type === 'data_pool' || scriptLinkSet.has(aliasKey)),
        }
      })

      const groupOverrides = groupOverridesFor(parameterOverrides, group.name)
      const parameterViews = group.parameters.map((parameter: EffectiveParameter) => {
        const ownPatch = patchFor(groupOverrides, parameter.name)
        const useScriptBase = layer === 'scenario' && Boolean(parameter.script)
        const inheritedParameter = useScriptBase ? parameter.script! : parameter.effective
        const baseProvenance = useScriptBase ? {} : parameter.overridden_fields
        const effectiveParameter = applyParameterPatch(inheritedParameter, ownPatch)
        const provenance = overrideProvenance(baseProvenance, ownPatch, layer)
        const setBy = winningLayer(provenance)
        const provenanceTitle = Object.entries(provenance)
          .map(([field, owner]) => `${field}: ${LAYER_LABELS[owner]}`)
          .join('; ') || undefined
        const rowIssues = issuesFor(dedupedIssues, { group: group.name, parameter: parameter.name })
        for (const issue of rowIssues) {
          markHandled(issue)
        }
        return {
          inheritedParameter,
          parameter: effectiveParameter,
          ownPatch,
          provenance,
          provenanceTitle,
          setBy,
          rowIssues,
        }
      })

      const stale = staleOverrideNames(
        group.parameters.map(parameter => parameter.effective),
        groupOverrides,
      )
      for (const staleName of stale) {
        for (const issue of issuesFor(dedupedIssues, { group: group.name, parameter: staleName })) {
          if (issue.code === 'unknown_parameter') {
            markHandled(issue)
          }
        }
      }

      const overriddenCount = parameterViews.filter(row => row.setBy !== 'script').length
      const parameterSummary = `${parameterViews.length} parameter${parameterViews.length === 1 ? '' : 's'}${overriddenCount ? ` · ${overriddenCount} overridden` : ''}`
      const summary = parametersOnly
        ? parameterSummary
        : `${needs.length} data source${needs.length === 1 ? '' : 's'} · ${parameterSummary}`

      const dialogDataSources = needs.map(need => ({
        name: need.alias,
        columns: need.available_columns || [],
      }))

      return {
        group,
        dataRows,
        parameterViews,
        stale,
        summary,
        dialogDataSources,
      }
    })

    const seenPanelSignatures = new Set<string>()
    const panelIssues = dedupedIssues.filter(issue => {
      if (handledKeys.has(issueKey(issue))) return false
      // Data findings belong to the data view, which this mode does not show.
      if (parametersOnly && issue.alias && !issue.parameter) return false
      const signature = sharedIssueSignature(issue)
      if ((issue.alias || issue.code === 'unknown_parameter') && handledSharedSignatures.has(signature)) return false
      if (seenPanelSignatures.has(signature)) return false
      seenPanelSignatures.add(signature)
      return true
    })
    return { unknownGroupKeys, groupViews, panelIssues }
  }, [
    bindings,
    dataPools.nameOf,
    dataPools.pools,
    dedupedIssues,
    inherited,
    layer,
    parameterOverrides,
    parametersOnly,
    projectTables.tables,
    rawGroups,
    scripts,
  ])

  const bindNeed = useCallback((need: EffectiveDataNeed, scenarioNeed?: ScenarioDataNeed) => {
    const existing = bindings.find(binding => normalizeKey(binding.alias) === normalizeKey(need.alias))
    if (existing) {
      pendingFocusAliasRef.current = existing.alias
      setFocusTick(tick => tick + 1)
      return
    }
    if (!onBindingsChange) return
    pendingFocusAliasRef.current = need.alias
    setFocusTick(tick => tick + 1)
    setAnnouncement(`Binding added for ${need.alias}.`)
    const nextBinding: ScenarioDataPoolBinding = scenarioNeed && capabilities.tableChoices.includes('run')
      ? bindingForNeed(scenarioNeed)
      : {
          pool_id: '',
          alias: need.alias,
          access_mode: 'read_only',
          selection_strategy: 'sequential',
        }
    onBindingsChange([
      ...bindings,
      nextBinding,
    ])
  }, [bindings, capabilities.tableChoices, onBindingsChange])

  const applyParameterOverride = useCallback((groupName: string, paramName: string, nextPatch: ParameterPatch | undefined) => {
    if (!onParameterOverridesChange) return
    const currentGroup = groupOverridesFor(parameterOverrides, groupName)
    const nextGroup = withParameterPatch(currentGroup, paramName, nextPatch)
    onParameterOverridesChange(withGroupOverrides(parameterOverrides, groupName, nextGroup))
    if (nextPatch && hasParameterPatch(nextPatch)) {
      setAnnouncement(`${paramName} overridden for ${LAYER_LABELS[layer].toLowerCase()}.`)
    } else {
      setAnnouncement(`${paramName} reset.`)
    }
  }, [layer, onParameterOverridesChange, parameterOverrides])

  const resetParameterOverride = useCallback((
    groupName: string,
    paramName: string,
    returnFocusToEdit = true,
    targetEditKey?: string,
  ) => {
    if (returnFocusToEdit) {
      pendingFocusEditRef.current = targetEditKey || `${groupName}:${paramName}`
    }
    applyParameterOverride(groupName, paramName, undefined)
  }, [applyParameterOverride])

  const removeUnknownGroup = useCallback((groupKey: string) => {
    if (!onParameterOverridesChange) return
    onParameterOverridesChange(withGroupOverrides(parameterOverrides, groupKey, undefined))
    setAnnouncement(`${groupKey} overrides removed.`)
  }, [onParameterOverridesChange, parameterOverrides])

  const normalizedFocusGroup = focusGroup ? normalizeGroupName(focusGroup) : ''
  const firstFocusedIndex = normalizedFocusGroup
    ? computed.groupViews.findIndex(({ group }) => normalizeGroupName(group.name) === normalizedFocusGroup)
    : -1

  return (
    <section ref={panelRef} className="inputs-panel" aria-label="Inputs">
      <p className="inputs-panel-intro">{parametersOnly ? PARAMETERS_INTRO : INTRO[layer]}</p>

      <p className="sr-only" role="status" aria-live="polite">{announcement}</p>

      {inheritedLoading && !inherited && <LoadingState what="inputs" inline />}

      {inheritedError && (
        <Notice
          tone="error"
          action={onRetryInherited ? (
            <button type="button" className="btn btn-secondary btn-sm" onClick={onRetryInherited}>
              Retry
            </button>
          ) : undefined}
        >
          {inheritedError}
        </Notice>
      )}

      {computed.panelIssues.map(issue => (
        <Notice key={issueKey(issue)} tone={issue.severity === 'error' ? 'error' : 'warning'}>
          {issue.message}
        </Notice>
      ))}

      {computed.unknownGroupKeys.map(groupKey => (
        <Notice
          key={groupKey}
          tone="warning"
          action={capabilities.editParameters ? (
            <button
              type="button"
              className="btn btn-secondary btn-sm"
              disabled={disabled}
              onClick={() => removeUnknownGroup(groupKey)}
            >
              Remove overrides
            </button>
          ) : onEditParameters ? (
            <button type="button" className="btn btn-secondary btn-sm" aria-label={`Edit overrides for ${groupKey} in Run settings`} onClick={onEditParameters}>
              Edit in Run settings
            </button>
          ) : undefined}
        >
          Overrides for “{groupKey}” are not applied: this scenario has no group of that name.
        </Notice>
      ))}

      {inherited && inherited.groups.length === 0 && (
        <EmptyState
          compact
          title="No groups yet."
          hint="Add a script group to see the data and parameters it uses."
        />
      )}

      {computed.groupViews.map(({ group, dataRows, parameterViews, stale, summary, dialogDataSources }, index) => {
        const groupKey = groupReactKey(group, index)
        const isFocused = Boolean(normalizedFocusGroup && normalizeGroupName(group.name) === normalizedFocusGroup)
        const defaultOpen = rawGroups.length <= 3 || index === 0 || isFocused
        return (
          <details
            key={groupKey}
            ref={el => { if (index === firstFocusedIndex) focusedGroupRef.current = el }}
            className="inputs-group"
            open={openGroups.has(groupKey)}
            onToggle={event => toggleGroup(groupKey, event.currentTarget.open, defaultOpen)}
            data-inputs-group={group.name}
          >
            <summary>
              <strong>{group.name}</strong>
              <span>{group.script_name || group.script_id}</span>
              <small>{summary}</small>
            </summary>

            {!parametersOnly && <>
            <SectionHeading id={`${id}-data-${group.group_index}-${index}`}>Data</SectionHeading>
            {dataRows.length === 0 ? (
              <p className="inputs-empty">This script reads no data sources.</p>
            ) : (
              <div className="inputs-table-container">
              <table className="inputs-table" aria-labelledby={`${id}-data-${group.group_index}-${index}`}>
                <thead>
                  <tr>
                    <th scope="col">Alias</th>
                    <th scope="col">Columns needed</th>
                    <th scope="col">Source</th>
                    <th scope="col">Strategy</th>
                    <th scope="col"><span className="sr-only">Actions</span></th>
                  </tr>
                </thead>
                <tbody>
                  {dataRows.map(({ need, scenarioNeed, layerBinding, rowIssues, mismatches, overridesLink }) => {
                    const poolLabel = need.pool_name || (need.pool_id ? dataPools.nameOf(need.pool_id) : '')
                    const hasMessages = rowIssues.length > 0 || mismatches.length > 0
                    const actionLabel = layerBinding
                      ? 'Edit binding'
                      : need.source === 'missing' || need.source === 'script'
                        ? 'Bind'
                        : 'Override'
                    const scriptDataPool = need.source === 'data_pool' && need.layer === 'script'
                    const actionAriaLabel = layerBinding ? `Edit binding ${need.alias}` : `${actionLabel} ${need.alias}`
                    return (
                      <Fragment key={need.alias}>
                        <tr>
                          <td data-label="Alias">
                            <div className="inputs-cell-inline">
                              <code>{need.alias}</code>
                              {need.replaces_script_source && (
                                <span
                                  className="inputs-badge"
                                  title={overridesLink
                                    ? 'This binding replaces the data pool the script links under this name.'
                                    : "This binding replaces the script's own data source of the same name."}
                                >
                                  {overridesLink ? "Overrides the script's data pool" : 'Overrides script data'}
                                </span>
                              )}
                            </div>
                          </td>
                          <td data-label="Columns needed">
                            {need.columns?.length ? need.columns.join(', ') : '—'}
                          </td>
                          <td data-label="Source">
                            <div className="inputs-cell-inline">
                              {need.source === 'missing' ? (
                                <span className="inputs-missing">Missing — nothing supplies this alias</span>
                              ) : (
                                <span title={scriptDataPool ? 'The script links this data pool. A binding here replaces it.' : undefined}>
                                  {scriptDataPool ? 'From the script: data pool' : SOURCE_LABELS[need.source]}
                                  {need.source === 'data_pool' ? ` · ${poolLabel || 'Unavailable data pool'}` : ''}
                                  {scriptDataPool && <span className="sr-only">. The script links this data pool; a binding here replaces it.</span>}
                                </span>
                              )}
                              {need.layer && (
                                <span className={`inputs-chip inputs-chip-${need.layer}`}>
                                  {LAYER_LABELS[need.layer]}
                                </span>
                              )}
                            </div>
                          </td>
                          <td data-label="Strategy">{formatDataSelectionStrategy(need.strategy, need.source)}</td>
                          <td className="inputs-actions">
                            {capabilities.editBindings && (
                              layerBinding ? (
                                <button
                                  type="button"
                                  className="btn btn-sm btn-ghost"
                                  disabled={disabled}
                                  data-has-issue={hasMessages ? 'true' : undefined}
                                  aria-label={actionAriaLabel}
                                  onClick={() => bindNeed(need, scenarioNeed)}
                                >
                                  {actionLabel}
                                </button>
                              ) : (
                                <button
                                  type="button"
                                  className="btn btn-sm btn-secondary"
                                  disabled={disabled}
                                  data-has-issue={hasMessages ? 'true' : undefined}
                                  aria-label={actionAriaLabel}
                                  onClick={() => bindNeed(need, scenarioNeed)}
                                >
                                  {actionLabel}
                                </button>
                              )
                            )}
                          </td>
                        </tr>
                        {hasMessages && (
                          <tr className="inputs-row-messages">
                            <td colSpan={5}>
                              {mismatches.map(message => (
                                <p key={message} className="inputs-issue inputs-issue-warning" role="status">
                                  {message}
                                </p>
                              ))}
                              {rowIssues.map(issue => (
                                <p
                                  key={issueKey(issue)}
                                  className={`inputs-issue inputs-issue-${issue.severity}`}
                                  role={issue.severity === 'error' ? 'alert' : 'status'}
                                >
                                  {issue.message}
                                </p>
                              ))}
                            </td>
                          </tr>
                        )}
                      </Fragment>
                    )
                  })}
                </tbody>
              </table>
              </div>
            )}
            </>}

            <SectionHeading id={`${id}-params-${group.group_index}-${index}`}>Parameters</SectionHeading>
            {parameterViews.length === 0 ? (
              <p className="inputs-empty">This script defines no parameters.</p>
            ) : (
              <div className="inputs-table-container">
              <table className="inputs-table" aria-labelledby={`${id}-params-${group.group_index}-${index}`}>
                <thead>
                  <tr>
                    <th scope="col">Parameter</th>
                    <th scope="col">Type</th>
                    <th scope="col">Value</th>
                    <th scope="col">Set by</th>
                    <th scope="col"><span className="sr-only">Actions</span></th>
                  </tr>
                </thead>
                <tbody>
                  {parameterViews.map(({ inheritedParameter, parameter, ownPatch, provenanceTitle, setBy, rowIssues }) => {
                    const value = renderValueSummary(parameter, !capabilities.editParameters)
                    const editKey = `${index}:${group.group_index}:${group.name}:${parameter.name}`
                    return (
                      <Fragment key={parameter.name}>
                        <tr>
                          <td data-label="Parameter"><code>{parameter.name}</code></td>
                          <td data-label="Type">{formatParameterTypeLabel(parameter.type)}</td>
                          <td data-label="Value" title={value.full}>{value.text}</td>
                          <td data-label="Set by">
                            <span className={`inputs-chip inputs-chip-${setBy}`} title={provenanceTitle}>
                              {LAYER_LABELS[setBy]}
                            </span>
                          </td>
                          <td className="inputs-actions">
                            {capabilities.editParameters && (
                              <div className="inputs-action-buttons">
                                <button
                                  type="button"
                                  className="btn btn-sm btn-secondary"
                                  disabled={disabled}
                                  data-inputs-edit={editKey}
                                  data-has-issue={rowIssues.length > 0 ? 'true' : undefined}
                                  data-scenario-field="run.parameter_overrides"
                                  data-scenario-row-index={index}
                                  aria-label={`Edit ${parameter.name}`}
                                  onClick={() => {
                                    // A scenario adjusts a parameter but never repoints it to other data.
                                    const fields = layer === 'scenario' ? ['data_source', 'column'] : []
                                    if ((inheritedParameter.values || []).some(val => val.includes('[REDACTED]'))) fields.push('values')
                                    const readOnlyFields = fields.length ? fields : undefined
                                    setEditing({
                                      groupName: group.name,
                                      inherited: inheritedParameter,
                                      patch: ownPatch,
                                      parameterNames: group.parameters
                                        .filter(item => {
                                          const normalizedType = (item.effective.type || '').trim().toLowerCase()
                                          return normalizedType === 'file' || normalizedType === 'list'
                                        })
                                        .map(item => item.name),
                                      dataSources: dialogDataSources,
                                      readOnlyFields,
                                      editKey,
                                    })
                                  }}
                                >
                                  Edit
                                </button>
                                {ownPatch && hasParameterPatch(ownPatch) && (
                                  <button
                                    type="button"
                                    className="btn btn-sm btn-ghost"
                                    disabled={disabled}
                                    aria-label={`Reset ${parameter.name}`}
                                    onClick={() => resetParameterOverride(group.name, parameter.name, true, editKey)}
                                  >
                                    Reset
                                  </button>
                                )}
                              </div>
                            )}
                          </td>
                        </tr>
                        {rowIssues.length > 0 && (
                          <tr className="inputs-row-messages">
                            <td colSpan={5}>
                              {rowIssues.map(issue => (
                                <p
                                  key={issueKey(issue)}
                                  className={`inputs-issue inputs-issue-${issue.severity}`}
                                  role={issue.severity === 'error' ? 'alert' : 'status'}
                                >
                                  {issue.message}
                                  {/* A finding about the data a parameter reads is fixed where the data is bound. */}
                                  {parametersOnly && issue.alias && onOpenData && (
                                    <>
                                      {' '}
                                      <button type="button" className="btn btn-sm btn-ghost" aria-label={`Open Data for ${issue.alias}`} onClick={onOpenData}>Open Data</button>
                                    </>
                                  )}
                                </p>
                              ))}
                            </td>
                          </tr>
                        )}
                      </Fragment>
                    )
                  })}
                </tbody>
              </table>
              </div>
            )}

            {stale.map(name => (
              <p key={name} className="inputs-stale" role="status">
                Override for <code>{name}</code> is not applied: the script no longer defines that parameter.{' '}
                {capabilities.editParameters ? (
                  <button
                    type="button"
                    className="btn btn-sm btn-ghost"
                    disabled={disabled}
                    aria-label={`Remove override for ${name}`}
                    onClick={() => resetParameterOverride(group.name, name, false)}
                  >
                    Remove override
                  </button>
                ) : onEditParameters ? (
                  <button type="button" className="btn btn-sm btn-ghost" aria-label={`Edit override for ${name} in Run settings`} onClick={onEditParameters}>
                    Edit in Run settings
                  </button>
                ) : null}
              </p>
            ))}
          </details>
        )
      })}

      {!parametersOnly && <section className="inputs-bindings" aria-labelledby={`${id}-bindings`} ref={bindingsRef}>
        <SectionHeading id={`${id}-bindings`}>{BINDINGS_HEADING[layer]}</SectionHeading>
        <p>{BINDINGS_HELP[layer]}</p>
        {capabilities.editBindings ? (
          <>
            {dataPools.error && (
              <Notice tone="error" action={<button type="button" className="btn btn-secondary btn-sm" onClick={() => void dataPools.refresh()}>Retry</button>}>
                {dataPools.error}
              </Notice>
            )}
            <ScenarioDataBindings
              projectId={projectId}
              bindings={bindings}
              pools={dataPools.activePools}
              scripts={scripts}
              onChange={next => onBindingsChange?.(next)}
              canManage={canImportRows}
              canManageLiveOutput={canManageDataPools}
              onPoolsChanged={() => void dataPools.refresh()}
              tableChoices={capabilities.tableChoices}
              disabled={disabled}
              emptyText={BINDINGS_EMPTY[layer]?.title}
              emptyHint={BINDINGS_EMPTY[layer]?.hint}
              addLabel="Add data binding"
            />
          </>
        ) : (
          <p className="inputs-readonly-note">{BINDINGS_READONLY[layer]}</p>
        )}
      </section>}

      {editing && (
        <ParameterOverrideDialog
          key={editing.editKey}
          groupName={editing.groupName}
          layer={layer}
          inherited={editing.inherited}
          patch={editing.patch}
          dataSources={editing.dataSources}
          parameterNames={editing.parameterNames}
          readOnlyFields={editing.readOnlyFields}
          returnFocusSelector={`[data-inputs-edit="${escapeAttrValue(editing.editKey)}"]`}
          onApply={nextPatch => applyParameterOverride(editing.groupName, editing.inherited.name, nextPatch)}
          onClose={() => setEditing(null)}
        />
      )}
    </section>
  )
}
