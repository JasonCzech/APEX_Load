// The Data and parameters document. It lives apart from
// ScriptEditorParameterFeatures so the editor loads it (with the dataset
// workspace, the parameter form and the allocation preview) when the document
// is first shown; the editor preloads it on mount.
import { isLiveTableDataset } from './liveTableDatasetLabels'
import { ParameterValuePreview } from './ParameterValuePreview'
import DebugReadOnlyBanner from './DebugReadOnlyBanner'
import ParameterAllocationPreview from './ParameterAllocationPreview'
import ParameterRenameInput from './ParameterRenameInput'
import { dataSourceColumns, hasHeaderRow, isDelimitedDataSource } from './inlineDataCodec'
import { referenceColumns, type LinkedColumns } from './referenceScopeModel'
import AddDatasetMenu from './AddDatasetMenu'
import { parameterRemovalImpact, parameterUsages } from './parameterIntegrity'
import { confirmAction } from './ux/confirmAction'
import EmptyState from './ux/EmptyState'
import { buildDslDocument, lineRangeForTargetPath } from './dslJsonPointers'
import { parameterUsageActionName } from './scriptSidebarModel'
import { ParameterDatasetWorkspace } from './ParameterDatasetWorkspace'
import type { DataPoolLinking } from './LinkedDatasetWorkspace'
import { isLinkedDataset, linkedSourceLabel, parameterColumnForLink } from './linkedDatasetModel'
import { AddDataPoolColumnButton, LinkDataPoolForParameterButton } from './ParameterDataPoolActions'
import {
  buildDataWorkspaceNav,
  filterDataWorkspaceNav,
  resolveDataWorkspaceSelection,
  type DataWorkspaceNavItem,
  type DataWorkspaceSection,
} from './dataWorkspaceModel'
import type { DataAliasUsage } from './scriptDataUsageModel'
import TabList from './ux/TabList'
import DialogLayer from './ux/DialogLayer'
import ModalDialog from './ux/ModalDialog'
import FieldHelpTip from './ux/FieldHelpTip'
import { SuppressWorkspaceFieldHelpContext } from './ux/fieldHelpContext'
import { handleTabKey } from './tabKeyboard'
import { useEffect, useMemo, useRef, useState, type Dispatch, type ReactNode, type SetStateAction } from 'react'
import { useModalDialog } from '../hooks/useModalDialog'
import type {
  ScriptDefinition,
  ScriptDataSource,
  ScriptParameterDefinition,
} from '../types/scripts'
import { dialogBackdropProps } from './dialogBackdropProps'
import {
  EMPTY_DATA_SOURCE,
  ensureUniqueParameterName,
  parseInlineData,
  sanitizeVarName,
  summarizeInlineData,
  validateInlineData,
} from './scriptEditorUtils'
import {
  PARAMETER_CHOICE_DEFINITIONS,
  type ParameterChoiceField,
  type ParameterChoiceOption,
} from './parameterChoiceCopy'
import ParameterForm, { type ParameterPatch } from './ParameterForm'
import type { DataGridPaste } from './ux/DataRowGrid'
import {
  canonicalParameterType,
  parameterReadsDataset,
  parameterTypeMeta,
  pruneParameterForType,
  useDslParameterCatalog,
} from './dslParameterCatalog'
import { applyParameterTypeDefaults } from './scriptParameterFormat'
import type {
  ActionEditorParameterDraft,
  DataSourceHistory,
} from './scriptEditorState'
import {
  findDataSourceIndexByName,
  findFirstParameterIndexByDataSource,
  normalizeParameterDataLookup,
} from './scriptEditorImportModel'
import {
  effectiveParameterUpdate,
  findParameterByName,
  getExactParameterDataColumnIndexes,
  getSameLineParameterOptions,
  hasUnreviewedRawDraft,
  type ParameterSourceMergeSummary,
  pruneDatasetRawDrafts,
  rawDraftKey,
} from './scriptEditorParameterDataModel'
import { ParameterDataEditor, type DatasetRawDraft } from './ScriptEditorParameterDataSources'
import { groupThousands } from '../utils/numberFormat'
import {
  analyzeParameterTableSwitch,
  applyParameterTableSwitch,
} from './parameterTableSwitchModel'
import ParameterTableSwitchDialog from './ParameterTableSwitchDialog'
import type { CreateParameterRequest, ParameterDetailTab } from './ScriptEditorParameterFeatures'

export interface ParameterTableSwitchCommit {
  script: ScriptDefinition
  removedSourceIndex: number | null
  removedSourceName: string | null
  targetSourceName: string
  notice: string
}

type ScriptData = ScriptDefinition
type DataSourceConfig = ScriptDataSource
type ParameterConfig = ScriptParameterDefinition

function getExternalDataSourceReference(source?: DataSourceConfig | null): string | null {
  if (!source || source.inline_data?.trim()) return null
  return source.path?.trim()
    || source.storage_ref?.trim()
    || source.staged_asset?.trim()
    || null
}

export interface ParameterDataDialogProps {
  section?: DataWorkspaceSection
  onSectionChange?: (section: DataWorkspaceSection) => void
  userChoseSection?: boolean
  onUserChoseSectionChange?: (chose: boolean) => void
  selectedSharedAlias?: string | null
  onSelectSharedAlias?: (alias: string | null) => void
  sharedUsage?: DataAliasUsage[]
  dataUsage?: DataAliasUsage[]
  unboundAliases?: ReadonlySet<string>
  /** Detail for the selected shared alias; the dialog only chooses which alias. */
  sharedDetail?: ((alias: string) => ReactNode) | null
  onMoveDatasetToPool?: (index: number) => void
  moveDatasetBlocker?: (index: number) => string
  onAddDataset?: () => void
  /** Linking datasets to project data pools; absent without a project. */
  dataPoolLinking?: DataPoolLinking
  /** Why a dataset cannot currently be removed (e.g., pending cell/raw edits), or ''. */
  replaceDatasetBlocker?: (index: number) => string
  /** Atomically commits a parameter data-source switch (single or all table parameters). */
  onCommitParameterTableSwitch?: (commit: ParameterTableSwitchCommit) => void
  /** Deletes the named parameter. The dialog confirms first when it is referenced. */
  onRemoveParameter?: (name: string, index?: number) => void
  /** Deletes the named dataset. The dialog confirms first when it is referenced. */
  onRemoveDataSource?: (name: string) => void
  onCreateParameter?: (request: CreateParameterRequest) => void
  onScanAutoParameters?: () => void
  onDeepScan?: () => void
  deepScanning?: boolean
  canDeepScan?: boolean
  onInspectUsage?: (path: string, parameterName?: string, line?: number) => void
  /** Show every use of the named parameter in DSL. */
  onShowUsesInSource?: (name: string) => void
  /** Further workspace tools (scans, imported parameter files), after Add Parameter. */
  toolbarActions?: ReactNode
  onUndoStructure?: () => void
  canUndoStructure?: boolean
  onMergeSources?: () => void
  mergeSummary?: ParameterSourceMergeSummary
  dataEditorMode: Record<number, 'grid' | 'raw'>
  dataSourceHistory: Record<number, DataSourceHistory>
  onAddDataColumn: (idx: number) => void
  onAddDataRow: (idx: number, focusedColumnIndexes?: number[]) => void
  onAddParameter: (type?: string) => void
  onApplyDedupeHeaders: (idx: number) => void
  onApplyFillHeaders: (idx: number) => void
  onApplyNormalizeRows: (idx: number) => void
  onApplyPendingParameterDraft: () => void
  onAutoFixDataSource: (idx: number) => void
  onClearPendingParameterDraft: () => void
  onClose?: () => void
  onExportDataSourceFile: (source: DataSourceConfig, idx: number) => void
  onImportDataSourceFile: (idx: number, file: File | null) => void
  onRedoDataSource: (idx: number) => boolean | void
  onRemoveDataColumn: (idx: number, colIdx: number) => void
  onRemoveDataRow: (idx: number, rowIdx: number, focusedColumnIndexes?: number[]) => boolean | void
  onToggleDataEditorMode: (idx: number) => void
  onUndoDataSource: (idx: number) => boolean | void
  onUpdateDataCell: (idx: number, rowIdx: number, colIdx: number, value: string) => Promise<boolean | string | void> | boolean | string | void
  onUpdateDataColumnName: (idx: number, colIdx: number, value: string) => Promise<boolean | string | void> | boolean | string | void
  onPasteDataCells?: (idx: number, paste: DataGridPaste, focusedColumnIndexes?: number[]) => Promise<boolean | string | void> | boolean | string | void
  onUpdateDataSource: (idx: number, field: keyof DataSourceConfig, value: unknown, trackHistory?: boolean) => void
  onReplaceDataSource?: (idx: number, next: DataSourceConfig, trackHistory?: boolean, validationError?: string) => void
  onUpdateParameter: (idx: number, field: keyof ParameterConfig, value: unknown) => void
  onUpdateParameterPatch?: (idx: number, patch: Partial<Record<keyof ParameterConfig, unknown>>) => void
  onUpdateParameterDraftName: (value: string) => void
  onUpdateParameterDraftValue: (value: string) => void
  onSelectDataSource: (idx: number | null) => void
  onSelectParameter: (idx: number | null) => void
  /** The author picked a section, parameter, dataset or shared name (not the dialog keeping its selection valid). */
  onAuthorPick?: () => void
  openDataEditor: number | null
  pendingParameterDraft: ActionEditorParameterDraft | null
  selectedParameterIdx: number | null
  script: ScriptData
  variant?: 'modal' | 'document'
  /** Show the saved draft without any way to change it (Debug). */
  readOnly?: boolean
  onEditInAuthor?: () => void
  rawDrafts?: Record<string, DatasetRawDraft>
  onRawDraftsChange?: Dispatch<SetStateAction<Record<string, DatasetRawDraft>>>
  detailTab?: ParameterDetailTab
  onDetailTabChange?: (tab: ParameterDetailTab) => void
}

function DataWorkspaceNavButton({
  item,
  current,
  onClick,
}: {
  item: DataWorkspaceNavItem
  current: boolean
  onClick: () => void
}) {
  const badges = item.badges ?? (item.badge ? [item.badge] : [])
  return (
    <button type="button" aria-current={current ? 'true' : undefined} onClick={onClick}>
      <span className="data-workspace-nav-top">
        <strong>{item.label}</strong>
        {item.typeChip && <span className="ux-type-chip">{item.typeChip}</span>}
      </span>
      <small>{item.subtitle}</small>
      {badges.map(badge => <small key={badge} role="status">{badge}</small>)}
    </button>
  )
}

export function ParameterDataDialog(props: ParameterDataDialogProps) {
  const {
  section: controlledSection,
  onSectionChange,
  selectedSharedAlias: controlledSharedAlias,
  onSelectSharedAlias,
  sharedUsage = [],
  unboundAliases,
  sharedDetail = null,
  dataEditorMode,
  dataSourceHistory,
  onAddDataColumn,
  onAddDataRow,
  onAddParameter,
  onCreateParameter,
  onScanAutoParameters,
  onDeepScan,
  deepScanning,
  canDeepScan,
  onApplyDedupeHeaders,
  onApplyFillHeaders,
  onApplyNormalizeRows,
  onApplyPendingParameterDraft,
  onAutoFixDataSource,
  onClearPendingParameterDraft,
  onClose,
  onExportDataSourceFile,
  onImportDataSourceFile,
  onRedoDataSource,
  onRemoveDataColumn,
  onRemoveDataRow,
  onToggleDataEditorMode,
  onUndoDataSource,
  onUpdateDataCell,
  onUpdateDataColumnName,
  onPasteDataCells,
  onUpdateDataSource,
  onUpdateParameter,
  onUpdateParameterPatch,
  onUpdateParameterDraftName,
  onUpdateParameterDraftValue,
  onSelectDataSource,
  onSelectParameter,
  onAuthorPick,
  openDataEditor,
  pendingParameterDraft,
  selectedParameterIdx,
  script,
  variant = 'modal',
  readOnly = false,
  rawDrafts: controlledRawDrafts,
  onRawDraftsChange,
  detailTab: controlledDetailTab,
  onDetailTabChange,
} = props
  const [showAddParameterDialog, setShowAddParameterDialog] = useState(false)
  const [internalSection, setInternalSection] = useState<DataWorkspaceSection>('parameters')
  const [internalSharedAlias, setInternalSharedAlias] = useState<string | null>(null)
  const [internalUserChoseSection, setInternalUserChoseSection] = useState(false)
  const effectiveUserChoseSection = props.userChoseSection ?? internalUserChoseSection
  const [parameterSearch, setParameterSearch] = useState('')
  const [fallbackDetailTab, setFallbackDetailTab] = useState<ParameterDetailTab | undefined>(undefined)
  const activeDetailTab = onDetailTabChange ? controlledDetailTab : (controlledDetailTab ?? fallbackDetailTab)
  const handleDetailTabChange = (next: ParameterDetailTab) => {
    setFallbackDetailTab(next)
    onDetailTabChange?.(next)
  }
  const [internalRawDrafts, setInternalRawDrafts] = useState<Record<string, DatasetRawDraft>>({})
  const rawDrafts = controlledRawDrafts ?? internalRawDrafts
  const setRawDrafts = onRawDraftsChange ?? setInternalRawDrafts
  const activeSection = controlledSection ?? internalSection
  const setActiveSection = (next: DataWorkspaceSection, explicit = true) => {
    if (explicit) {
      setInternalUserChoseSection(true)
      props.onUserChoseSectionChange?.(true)
    }
    if (onSectionChange) onSectionChange(next)
    else setInternalSection(next)
  }
  const activeSharedAlias = controlledSharedAlias !== undefined ? controlledSharedAlias : internalSharedAlias
  const setActiveSharedAlias = (alias: string | null) => {
    if (onSelectSharedAlias) onSelectSharedAlias(alias)
    else setInternalSharedAlias(alias)
  }
  const [pendingSwitchRequest, setPendingSwitchRequest] = useState<{
    parameterIndex: number
    parameterName: string
    fromSourceName: string
    targetSourceName: string
  } | null>(null)
  const pendingTableSwitchPlan = useMemo(() => {
    if (!pendingSwitchRequest || readOnly) return null
    const paramAt = script.parameters?.[pendingSwitchRequest.parameterIndex]
    if (!paramAt || paramAt.name !== pendingSwitchRequest.parameterName) return null
    if (normalizeParameterDataLookup(paramAt.data_source) !== normalizeParameterDataLookup(pendingSwitchRequest.fromSourceName)) {
      return null
    }
    const targetIdx = findDataSourceIndexByName(script.data_sources, pendingSwitchRequest.targetSourceName)
    const targetSource = targetIdx !== null ? script.data_sources?.[targetIdx] || null : null
    if (!targetSource) return null
    const targetColumns = referenceColumns(targetSource, props.dataPoolLinking?.linkedColumns).columns
    const targetKey = normalizeParameterDataLookup(targetSource.name)
    const targetComplete = isLinkedDataset(targetSource)
      ? (props.dataPoolLinking?.linkedColumns?.[targetKey]?.complete ?? true)
      : true
    const plan = analyzeParameterTableSwitch(script, pendingSwitchRequest.parameterIndex, pendingSwitchRequest.targetSourceName, targetColumns, {
      columnsComplete: targetComplete,
    })
    if (!plan.isLocalFromSource || !plan.isSharedTargetSource) return null
    return plan
  }, [pendingSwitchRequest, props.dataPoolLinking?.linkedColumns, readOnly, script])
  useEffect(() => {
    if (pendingSwitchRequest && !pendingTableSwitchPlan) {
      setPendingSwitchRequest(null)
    }
  }, [pendingSwitchRequest, pendingTableSwitchPlan])
  const dialogRef = useRef<HTMLDivElement | null>(null)
  useModalDialog({
    dialogRef,
    enabled: variant !== 'document',
    onClose,
  })
  const latestProps = useRef(props)
  latestProps.current = props
  const plural = (count: number, word: string) => `${count} ${word}${count === 1 ? '' : 's'}`
  const requestRemoveParameter = async (name: string, index?: number) => {
    const duplicateExists = (script.parameters || []).some((parameter, otherIndex) =>
      otherIndex !== index && normalizeParameterDataLookup(parameter.name) === normalizeParameterDataLookup(name),
    )
    if (!duplicateExists) {
      const impact = parameterRemovalImpact(script, name)
      if (impact.stepPaths.length > 0 || impact.sameRowParameters.length > 0) {
        const used = [
          impact.stepPaths.length ? `${plural(impact.stepPaths.length, 'step field')} (${impact.stepPaths.slice(0, 3).join(', ')}${impact.stepPaths.length > 3 ? ', …' : ''})` : '',
          impact.sameRowParameters.length ? `the same-row setting of ${impact.sameRowParameters.join(', ')}` : '',
        ].filter(Boolean).join(' and ')
        const accepted = await confirmAction(`"${name}" is used by ${used}. Those references will stop resolving until you fix them. Undo structural edit restores the parameter.`, { title: 'Delete parameter?', confirmLabel: 'Delete parameter', destructive: true })
        if (!accepted) return
      }
    }
    latestProps.current.onRemoveParameter?.(name, index)
  }
  const selectedParameter = selectedParameterIdx !== null ? script.parameters?.[selectedParameterIdx] || null : null
  const previousSelectedSourceRef = useRef<{ index: number; source: string } | null>(null)
  useEffect(() => {
    if (openDataEditor === null) {
      previousSelectedSourceRef.current = null
      return
    }
    const sourceName = script.data_sources?.[openDataEditor]?.name
    const currentParameter = selectedParameterIdx !== null ? script.parameters?.[selectedParameterIdx] : null
    const currentReadsDataset = parameterReadsDataset(currentParameter)
    const currentSource = currentReadsDataset ? normalizeParameterDataLookup(currentParameter?.data_source) : ''
    const previousSource = previousSelectedSourceRef.current
    previousSelectedSourceRef.current = selectedParameterIdx === null
      ? null
      : { index: selectedParameterIdx, source: currentSource }

    // A data-source edit belongs to the currently selected parameter. Keep that
    // selection and move the open data editor with it; otherwise the old source
    // effect selects that source's first parameter and appears to undo the edit.
    if (currentParameter && previousSource?.index === selectedParameterIdx && previousSource.source !== currentSource) {
      const nextSourceIndex = currentReadsDataset ? findDataSourceIndexByName(script.data_sources, currentParameter.data_source) : null
      if (nextSourceIndex !== null && nextSourceIndex !== openDataEditor) onSelectDataSource(nextSourceIndex)
      return
    }

    const parameterIndex = findFirstParameterIndexByDataSource(script.parameters, sourceName)
    if (parameterIndex === null) return
    if (currentParameter && currentReadsDataset && normalizeParameterDataLookup(currentParameter.data_source) === normalizeParameterDataLookup(sourceName)) {
      return
    }
    onSelectParameter(parameterIndex)
  }, [onSelectDataSource, onSelectParameter, openDataEditor, script.data_sources, script.parameters, selectedParameterIdx])
  useEffect(() => {
    if (selectedParameterIdx === null) return
    if (script.parameters?.[selectedParameterIdx]) return
    onSelectParameter(null)
  }, [onSelectParameter, script.parameters, selectedParameterIdx])
  useEffect(() => {
    if (selectedParameterIdx !== null) return
    if ((script.parameters?.length || 0) === 0) return
    onSelectParameter(0)
  }, [onSelectParameter, script.parameters, selectedParameterIdx])

  const openAddParameterModal = () => {
    setActiveSection('parameters')
    setShowAddParameterDialog(true)
  }

  const setRawDraftsRef = useRef(setRawDrafts)
  setRawDraftsRef.current = setRawDrafts

  useEffect(() => {
    setRawDraftsRef.current(current => pruneDatasetRawDrafts(current, script.data_sources))
  }, [script.data_sources])

  const unreviewedRawDatasets = useMemo(() => {
    const sources = script.data_sources || []
    const dirty = new Set<number>()
    sources.forEach((source, idx) => {
      if (hasUnreviewedRawDraft(source, rawDrafts)) dirty.add(idx)
    })
    return dirty
  }, [rawDrafts, script.data_sources])

  const updateRawDraftForSource = (sourceName: string, next: DatasetRawDraft | null) => {
    const key = rawDraftKey(sourceName)
    if (!key) return
    setRawDrafts(current => {
      if (!next || next.value === next.base) {
        if (!(key in current)) return current
        const copy = { ...current }
        delete copy[key]
        return copy
      }
      return { ...current, [key]: next }
    })
  }

  const nav = useMemo(
    () => buildDataWorkspaceNav({ script, sharedUsage, unreviewedRawDatasets, unboundAliases }),
    [script, sharedUsage, unreviewedRawDatasets, unboundAliases],
  )
  const shown = useMemo(() => filterDataWorkspaceNav(nav, parameterSearch), [nav, parameterSearch])
  const selection = useMemo(
    () => resolveDataWorkspaceSelection(
      {
        section: activeSection,
        parameterIndex: selectedParameterIdx,
        datasetIndex: openDataEditor,
        sharedAlias: activeSharedAlias,
      },
      nav,
      { preferNonEmpty: activeSection === 'parameters' && !effectiveUserChoseSection },
    ),
    [activeSection, activeSharedAlias, effectiveUserChoseSection, nav, openDataEditor, selectedParameterIdx],
  )
  const selectedSourceIndexForParameter = parameterReadsDataset(selectedParameter)
    ? findDataSourceIndexByName(script.data_sources, selectedParameter?.data_source)
    : null

  const dialog = (
      <div
        ref={dialogRef}
        className={`editor-dialog parameter-data-dialog ${variant === 'document' ? 'parameter-data-document' : ''}`}
        role={variant === 'document' ? 'region' : 'dialog'}
        aria-modal={variant === 'document' ? undefined : true}
        aria-label="Data and parameters"
      >
        {readOnly && props.onEditInAuthor && (
          <DebugReadOnlyBanner onEditInAuthor={props.onEditInAuthor} />
        )}
        <div className="parameter-workspace-toolbar">
          <div className="parameter-workspace-toolbar-lead">
            {variant === 'document' && <h2 className="sr-only">Data and parameters</h2>}
            <div className="ux-segmented-control" role="group" aria-label="Data workspace section">
              <button
                type="button"
                className="ux-segmented-item"
                aria-pressed={selection.section === 'parameters'}
                onClick={() => { onAuthorPick?.(); setActiveSection('parameters') }}
              >
                Parameters ({nav.counts.parameters})
              </button>
              <button
                type="button"
                className="ux-segmented-item"
                aria-pressed={selection.section === 'datasets'}
                onClick={() => { onAuthorPick?.(); setActiveSection('datasets') }}
              >
                Datasets ({nav.counts.datasets})
              </button>
              {nav.counts.shared > 0 && (
                <button
                  type="button"
                  className="ux-segmented-item"
                  aria-pressed={selection.section === 'shared'}
                  onClick={() => { onAuthorPick?.(); setActiveSection('shared') }}
                >
                  Supplied at run time ({nav.counts.shared})
                </button>
              )}
            </div>
          </div>
          <div className="parameter-workspace-actions">
            {!readOnly ? (
              <>
                <button type="button" className="btn btn-sm btn-ghost" disabled={!props.canUndoStructure} onClick={props.onUndoStructure}>Undo structural edit</button>
                <button type="button" className="btn btn-sm btn-primary" onClick={openAddParameterModal}>+ Add parameter</button>
                {selection.section === 'parameters' && selectedParameter && props.onRemoveParameter && (
                  <button
                    type="button"
                    className="btn btn-sm btn-danger"
                    onClick={() => void requestRemoveParameter(selectedParameter.name, selectedParameterIdx ?? undefined)}
                  >
                    Delete parameter
                  </button>
                )}
                <AddDatasetMenu
                  onNew={props.onAddDataset ? () => { props.onAddDataset!(); setActiveSection('datasets') } : undefined}
                  onLink={props.dataPoolLinking?.onLinkNew ? () => props.dataPoolLinking?.onLinkNew?.() : undefined}
                  onLinkLiveTable={props.dataPoolLinking?.onLinkLiveTableNew}
                />
                {selection.section === 'datasets' && props.onMergeSources && (
                  <button
                    type="button"
                    className="btn btn-sm btn-secondary"
                    disabled={!props.mergeSummary?.canMerge}
                    onClick={props.onMergeSources}
                    title={props.mergeSummary?.canMerge
                      ? `Merge ${props.mergeSummary.sourceCount} source files for ${props.mergeSummary.parameterCount} parameters`
                      : 'Requires at least two compatible inline .dat or .csv sources with matching strategies and no unbound or directly referenced columns'}
                  >
                    Merge compatible sources
                  </button>
                )}
                {props.toolbarActions}
              </>
            ) : (
              props.toolbarActions
            )}
            {onClose && (
              <button type="button" className="btn btn-sm btn-ghost" onClick={onClose}>Close</button>
            )}
          </div>
        </div>
        <div className="parameter-workspace-layout">
          <div className="parameter-workspace-nav">
            <label>Find by name<input type="search" autoComplete="off" value={parameterSearch} onChange={event => setParameterSearch(event.target.value)} /></label>
            {(parameterSearch.trim() !== '' || selection.section === 'parameters') && (
            <nav aria-label="Parameter selection">
              <h3>Parameters <span className="data-workspace-count">{nav.counts.parameters}</span></h3>
              {shown.parameters.map(item => (
                <DataWorkspaceNavButton
                  key={item.key}
                  item={item}
                  current={selection.section === 'parameters' && selection.parameterIndex === item.index}
                  onClick={() => {
                    setActiveSection('parameters')
                    onAuthorPick?.()
                    onSelectParameter(item.index!)
                    const clickedParam = script.parameters?.[item.index!]
                    onSelectDataSource(parameterReadsDataset(clickedParam) ? findDataSourceIndexByName(script.data_sources, clickedParam?.data_source) : null)
                  }}
                />
              ))}
              {nav.parameters.length === 0 ? <p>No parameters yet.</p> : shown.parameters.length === 0 && <p>No matching parameters.</p>}
            </nav>
            )}
            {(parameterSearch.trim() !== '' || selection.section === 'datasets') && (
            <nav aria-label="Dataset selection">
              <h3>Datasets <span className="data-workspace-count">{nav.counts.datasets}</span></h3>
              {shown.datasets.map(item => (
                <DataWorkspaceNavButton
                  key={item.key}
                  item={item}
                  current={selection.section === 'datasets' && selection.datasetIndex === item.index}
                  onClick={() => {
                    onAuthorPick?.()
                    setActiveSection('datasets')
                    onSelectDataSource(item.index!)
                  }}
                />
              ))}
              {nav.datasets.length === 0 ? <p>No datasets yet.</p> : shown.datasets.length === 0 && <p>No matching datasets.</p>}
            </nav>
            )}
            {(parameterSearch.trim() !== '' || selection.section === 'shared') && (
            <nav aria-label="Run-time data selection">
              <div className="parameter-nav-heading-row">
                <div className="field-label-with-help">
                  <h3>Data supplied at run time</h3>
                  <FieldHelpTip label="About data supplied at run time" title="Data supplied at run time">
                    Names this script uses but does not hold. Link a data pool or a live table here, or let a plan entry or run supply them.
                  </FieldHelpTip>
                </div>
                <span className="data-workspace-count">{nav.counts.shared}</span>
              </div>
              {shown.shared.map(item => (
                <DataWorkspaceNavButton
                  key={item.key}
                  item={item}
                  current={selection.section === 'shared' && selection.sharedAlias === item.alias}
                  onClick={() => {
                    onAuthorPick?.()
                    setActiveSection('shared')
                    setActiveSharedAlias(item.alias ?? null)
                  }}
                />
              ))}
              {nav.shared.length === 0 ? <p>No data supplied at run time yet.</p> : shown.shared.length === 0 && <p>No matching data.</p>}
            </nav>
            )}
          </div>
          <div className="parameter-workspace-detail">
            {selection.section === 'parameters' && (
              <div className="editor-dialog-body">
          {!readOnly && pendingParameterDraft && (
            <ParameterDraftPanel
              draft={pendingParameterDraft}
              onApplyPendingParameterDraft={onApplyPendingParameterDraft}
              onClearPendingParameterDraft={onClearPendingParameterDraft}
              onUpdateParameterDraftName={onUpdateParameterDraftName}
              onUpdateParameterDraftValue={onUpdateParameterDraftValue}
            />
          )}
          <ParameterDataDetail
            dataPoolLinking={props.dataPoolLinking}
            readOnly={readOnly}
            linkedColumns={props.dataPoolLinking?.linkedColumns}
            detailTab={activeDetailTab}
            onDetailTabChange={handleDetailTabChange}
            onInspectUsage={props.onInspectUsage}
            onShowUsesInSource={props.onShowUsesInSource}
            onOpenDataset={() => {
              setActiveSection('datasets')
              if (selectedSourceIndexForParameter !== null) onSelectDataSource(selectedSourceIndexForParameter)
            }}
            dataEditorMode={dataEditorMode}
            dataSourceHistory={dataSourceHistory}
            onAddParameter={openAddParameterModal}
            onAddDataColumn={onAddDataColumn}
            onAddDataRow={onAddDataRow}
            onApplyDedupeHeaders={onApplyDedupeHeaders}
            onApplyFillHeaders={onApplyFillHeaders}
            onApplyNormalizeRows={onApplyNormalizeRows}
            onAutoFixDataSource={onAutoFixDataSource}
            onExportDataSourceFile={onExportDataSourceFile}
            onImportDataSourceFile={onImportDataSourceFile}
            onRedoDataSource={onRedoDataSource}
            onRemoveDataColumn={onRemoveDataColumn}
            onRemoveDataRow={onRemoveDataRow}
            onToggleDataEditorMode={onToggleDataEditorMode}
            onUndoDataSource={onUndoDataSource}
            onUpdateDataCell={onUpdateDataCell}
            onUpdateDataColumnName={onUpdateDataColumnName}
            onPasteDataCells={onPasteDataCells}
            onUpdateDataSource={onUpdateDataSource}
            onReplaceDataSource={props.onReplaceDataSource}
            rawDrafts={rawDrafts}
            onRawDraftChange={updateRawDraftForSource}
            onUpdateParameter={(field, value) => {
              if (selectedParameterIdx === null) return
              if (
                field === 'data_source'
                && props.onCommitParameterTableSwitch
                && (script.data_sources?.length || 0) > 0
                && (!selectedParameter || parameterReadsDataset(selectedParameter))
              ) {
                const nextSourceName = typeof value === 'string' ? value : ''
                const targetIdx = findDataSourceIndexByName(script.data_sources, nextSourceName)
                const targetSource = targetIdx !== null ? script.data_sources?.[targetIdx] || null : null
                const targetColumns = targetSource ? referenceColumns(targetSource, props.dataPoolLinking?.linkedColumns).columns : []
                const targetKey = normalizeParameterDataLookup(targetSource?.name)
                const targetComplete = targetSource && isLinkedDataset(targetSource)
                  ? (props.dataPoolLinking?.linkedColumns?.[targetKey]?.complete ?? true)
                  : true
                const plan = analyzeParameterTableSwitch(script, selectedParameterIdx, nextSourceName, targetColumns, {
                  columnsComplete: targetComplete,
                })
                if (plan.fromSource || plan.targetSource || selectedParameter?.same_line_as?.trim()) {
                  if (
                    plan.isLocalFromSource
                    && plan.isSharedTargetSource
                    && (plan.siblingParameters.length > 0 || plan.detachedSameLineOnSingleSwitch.length > 0 || plan.canRemoveFromSource)
                  ) {
                    setPendingSwitchRequest({
                      parameterIndex: selectedParameterIdx,
                      parameterName: selectedParameter?.name || '',
                      fromSourceName: plan.fromSource?.name || selectedParameter?.data_source || '',
                      targetSourceName: plan.targetSourceName,
                    })
                    return
                  }
                  const applied = applyParameterTableSwitch(script, plan, { scope: 'single', removeUnusedSource: false })
                  const primaryMapping = plan.columnMappings[0]
                  const fallbackNotice = applied.movedCount > 0 && primaryMapping?.match === 'fallback'
                    ? `Mapped ${primaryMapping.parameterName} to ${primaryMapping.nextColumn} (column "${primaryMapping.previousColumn || 'none'}" was not found in ${plan.targetSourceName}).`
                    : ''
                  props.onCommitParameterTableSwitch({
                    script: applied.script,
                    removedSourceIndex: applied.removedSourceIndex,
                    removedSourceName: applied.removedSourceName,
                    targetSourceName: plan.targetSourceName,
                    notice: [applied.detachedNames.length > 0 ? applied.notice : '', fallbackNotice].filter(Boolean).join(' '),
                  })
                  return
                }
              }
              onUpdateParameter(selectedParameterIdx, field, value)
              if (field === 'data_source') {
                onSelectDataSource(findDataSourceIndexByName(script.data_sources, String(value || '')))
              }
            }}
            onUpdateParameterPatch={patch => {
              if (selectedParameterIdx === null) return
              if ('data_source' in patch || !onUpdateParameterPatch) {
                for (const [field, value] of Object.entries(patch)) {
                  onUpdateParameter(selectedParameterIdx, field as keyof ParameterConfig, value)
                }
                return
              }
              onUpdateParameterPatch(selectedParameterIdx, patch)
            }}
            selectedParameterIdx={selectedParameterIdx}
            selectedParameter={selectedParameter}
            script={script}
          />
        </div>
            )}
            {selection.section === 'datasets' && (
              selection.datasetIndex === null
                ? (
                  <EmptyState
                    title="No datasets yet."
                    hint="A dataset is a table of rows this script reads: stored in the script, linked from a project data pool, or a live table."
                    action={(props.onAddDataset || props.dataPoolLinking?.onLinkNew) && (
                      <AddDatasetMenu
                        primary
                        disabled={readOnly}
                        onNew={props.onAddDataset}
                        onLink={props.dataPoolLinking?.onLinkNew ? () => props.dataPoolLinking?.onLinkNew?.() : undefined}
                        onLinkLiveTable={props.dataPoolLinking?.onLinkLiveTableNew}
                      />
                    )}
                  />
                )
                : (
                  <ParameterDatasetWorkspace
                    {...props}
                    readOnly={readOnly}
                    onPasteDataCells={onPasteDataCells}
                    rawDrafts={rawDrafts}
                    onRawDraftChange={updateRawDraftForSource}
                    index={selection.datasetIndex}
                    onShowParameter={index => {
                      setActiveSection('parameters')
                      onAuthorPick?.()
                      onSelectParameter(index)
                      const targetParam = script.parameters?.[index]
                      onSelectDataSource(parameterReadsDataset(targetParam) ? findDataSourceIndexByName(script.data_sources, targetParam?.data_source) : null)
                    }}
                  />
                )
            )}
            {selection.section === 'shared' && (
              !selection.sharedAlias || !sharedDetail
                ? (
                  <EmptyState
                    title="No data supplied at run time yet."
                    hint="Steps that read {{data.alias.column}} from a name this script does not hold, and table steps, appear here."
                  />
                )
                : sharedDetail(selection.sharedAlias)
            )}
          </div>
        </div>
        {!readOnly && showAddParameterDialog && (
          <AddParameterDialog
            dataPoolLinking={readOnly ? undefined : props.dataPoolLinking}
            canDeepScan={canDeepScan}
            deepScanning={deepScanning}
            onClose={() => setShowAddParameterDialog(false)}
            onCreateParameter={request => {
              if (onCreateParameter) {
                onCreateParameter(request)
              } else {
                onAddParameter(request.parameter.type)
              }
              setShowAddParameterDialog(false)
            }}
            onDeepScan={onDeepScan}
            onScanAutoParameters={onScanAutoParameters}
            script={script}
            linkedColumns={props.dataPoolLinking?.linkedColumns}
          />
        )}
        {!readOnly && pendingTableSwitchPlan && props.onCommitParameterTableSwitch && (
          <ParameterTableSwitchDialog
            open
            plan={pendingTableSwitchPlan}
            fromSourceBlocker={
              pendingTableSwitchPlan.fromSourceIndex !== null
                ? props.replaceDatasetBlocker?.(pendingTableSwitchPlan.fromSourceIndex) || ''
                : ''
            }
            onCancel={() => setPendingSwitchRequest(null)}
            onConfirm={options => {
              const plan = pendingTableSwitchPlan
              setPendingSwitchRequest(null)
              if (!plan?.selectedParameter || !plan.targetSource) return
              const blocked = plan.fromSourceIndex !== null
                && Boolean(props.replaceDatasetBlocker?.(plan.fromSourceIndex))
              const applied = applyParameterTableSwitch(script, plan, {
                ...options,
                removeUnusedSource: options.removeUnusedSource && !blocked,
              })
              props.onCommitParameterTableSwitch!({
                script: applied.script,
                removedSourceIndex: applied.removedSourceIndex,
                removedSourceName: applied.removedSourceName,
                targetSourceName: plan.targetSourceName,
                notice: applied.notice,
              })
            }}
          />
        )}
      </div>
  )

  if (variant === 'document') return dialog

  return (
    <SuppressWorkspaceFieldHelpContext.Provider value={false}>
      <DialogLayer><div className="editor-dialog-backdrop" {...(onClose ? dialogBackdropProps(onClose) : {})}>
        {dialog}
      </div></DialogLayer>
    </SuppressWorkspaceFieldHelpContext.Provider>
  )
}

interface AddParameterDialogProps {
  dataPoolLinking?: DataPoolLinking
  canDeepScan?: boolean
  deepScanning?: boolean
  onClose: () => void
  onCreateParameter: (request: CreateParameterRequest) => void
  onDeepScan?: () => void
  onScanAutoParameters?: () => void
  script: ScriptData
  /** A link's data pool columns now; a link left out offers its saved list. */
  linkedColumns?: LinkedColumns
}

function AddParameterDialog({
  dataPoolLinking,
  canDeepScan,
  deepScanning,
  onClose,
  onCreateParameter,
  onDeepScan,
  onScanAutoParameters,
  script,
  linkedColumns,
}: AddParameterDialogProps) {
  const { catalog } = useDslParameterCatalog()
  const existingParameters = useMemo(() => script.parameters || [], [script.parameters])
  const defaultParameterName = useMemo(
    () => ensureUniqueParameterName(`param_${existingParameters.length + 1}`, existingParameters),
    [existingParameters],
  )
  const [draft, setDraft] = useState<ParameterConfig>(() =>
    pruneParameterForType(
      applyParameterTypeDefaults({ name: defaultParameterName, type: 'list' } as ParameterConfig, 'list'),
      catalog,
    ),
  )
  const [importedFileName, setImportedFileName] = useState('')
  const [importedSource, setImportedSource] = useState<DataSourceConfig | null>(null)
  const [fileError, setFileError] = useState('')
  const [linkRefusal, setLinkRefusal] = useState('')

  const parameterType = canonicalParameterType(draft.type, catalog) || 'list'
  const isDataBacked = parameterType === 'file' || parameterType === 'list'
  const typeSummary = parameterTypeMeta(parameterType, catalog)?.summary

  const existingSources = useMemo(() => script.data_sources || [], [script.data_sources])
  const activeDataSource = useMemo(() => {
    if (importedSource) return importedSource
    if (!draft.data_source) return null
    const index = findDataSourceIndexByName(existingSources, draft.data_source)
    return index !== null ? existingSources[index] || null : null
  }, [draft.data_source, existingSources, importedSource])

  const sourceSummary = useMemo(
    () => (activeDataSource ? summarizeInlineData(activeDataSource) : null),
    [activeDataSource],
  )

  const handleTypeChange = (nextType: string) => {
    setDraft(prev => {
      const canonicalNext = canonicalParameterType(nextType, catalog) || 'list'
      const rowType = canonicalNext === 'file' || canonicalNext === 'list'
      const importedColumns = importedSource ? dataSourceColumns(importedSource).filter(Boolean) : []
      const base = {
        name: prev.name,
        type: canonicalNext,
        update: prev.update,
        ...(rowType
          ? {
            data_source: prev.data_source || importedSource?.name,
            column: prev.column || (importedSource ? (importedColumns[0] || '') : undefined),
          }
          : {}),
      } as ParameterConfig
      return pruneParameterForType(applyParameterTypeDefaults(base, canonicalNext), catalog)
    })
  }

  const applyDraftPatch = (patch: ParameterPatch, extraSource?: DataSourceConfig) => setDraft(prev => {
    const next: ParameterConfig = { ...prev, ...patch } as ParameterConfig
    if ('data_source' in patch) {
      const nextSourceName = typeof patch.data_source === 'string' ? patch.data_source : ''
      const baseSources = importedSource ? [...existingSources, importedSource] : existingSources
      const allSources = extraSource && !baseSources.some(source => source.name.toLowerCase() === extraSource.name.toLowerCase())
        ? [...baseSources, extraSource]
        : baseSources
      if (nextSourceName) {
        const index = findDataSourceIndexByName(allSources, nextSourceName)
        const columns = index !== null && allSources[index] ? referenceColumns(allSources[index], linkedColumns).columns : []
        if (columns.length && !columns.includes(next.column || '')) next.column = columns[0]
      }
      if (next.same_line_as?.trim()) {
        const nextType = canonicalParameterType(next.type, catalog) || 'list'
        const compat = nextSourceName
          ? getSameLineParameterOptions(
            [...existingParameters, { ...next, name: ensureUniqueParameterName(next.name?.trim() || defaultParameterName, existingParameters), type: nextType }],
            existingParameters.length,
            allSources,
          )
          : []
        if (!compat.some(opt => opt.value.toLowerCase() === next.same_line_as?.trim().toLowerCase())) {
          delete next.same_line_as
          delete next.auto_allocate
          next.selection = 'sequential'
        }
      }
    }
    return next
  })

  const handleFileChange = async (file: File | null) => {
    if (!file) return
    if (file.size > 8 * 1024 * 1024) {
      setFileError('Inline dataset imports are limited to 8 MB.')
      return
    }
    try {
      const text = await file.text()
      const rawBaseName = file.name.replace(/\.[^.]+$/, '') || 'dataset'
      const baseSourceName = sanitizeVarName(rawBaseName)
      let uniqueSourceName = baseSourceName
      let suffix = 2
      while (existingSources.some(source => source.name.toLowerCase() === uniqueSourceName.toLowerCase())) {
        uniqueSourceName = `${baseSourceName}_${suffix}`
        suffix += 1
      }
      const ext = file.name.toLowerCase().endsWith('.dat') ? 'dat' : 'csv'
      const nextSource: DataSourceConfig = {
        ...EMPTY_DATA_SOURCE,
        name: uniqueSourceName,
        type: ext,
        delimiter: 'auto',
        first_row_header: true,
        inline_data: text,
      }
      const columns = dataSourceColumns(nextSource).filter(Boolean)
      const firstColumn = columns[0] || ''
      setImportedFileName(file.name)
      setImportedSource(nextSource)
      setFileError('')
      setDraft(prev => {
        const prevCanonical = canonicalParameterType(prev.type, catalog) || 'list'
        const nextType = prevCanonical === 'file' || prevCanonical === 'list' ? prevCanonical : 'file'
        const cleaned = pruneParameterForType({
          ...applyParameterTypeDefaults({ ...prev, type: nextType }, nextType),
          type: nextType,
          data_source: uniqueSourceName,
          column: firstColumn,
        }, catalog)
        if (cleaned.same_line_as?.trim()) {
          delete cleaned.same_line_as
          delete cleaned.auto_allocate
          cleaned.selection = 'sequential'
        }
        return cleaned
      })
    } catch {
      setFileError('Failed to read parameter data file.')
    }
  }

  const handleClearImportedFile = () => {
    setImportedFileName('')
    setImportedSource(null)
    setFileError('')
    setDraft(prev => {
      const next: ParameterConfig = {
        ...prev,
        data_source: undefined,
        column: undefined,
      }
      if (next.same_line_as?.trim()) {
        delete next.same_line_as
        delete next.auto_allocate
        next.selection = 'sequential'
      }
      return next
    })
  }

  const handleImportedHeaderToggle = (firstRowHeader: boolean) => {
    if (!importedSource) return
    const nextSource: DataSourceConfig = {
      ...importedSource,
      first_row_header: firstRowHeader,
    }
    const columns = dataSourceColumns(nextSource).filter(Boolean)
    setImportedSource(nextSource)
    setDraft(prev => ({
      ...prev,
      column: columns.includes(prev.column || '') ? prev.column : (columns[0] || ''),
    }))
  }

  const resolvedName = ensureUniqueParameterName(draft.name?.trim() || defaultParameterName, existingParameters)

  const handleSubmit = () => {
    onCreateParameter({
      parameter: pruneParameterForType({
        ...draft,
        name: resolvedName,
        type: parameterType,
      }, catalog),
      importedDataSource: isDataBacked ? importedSource : null,
    })
  }

  return (
    <SuppressWorkspaceFieldHelpContext.Provider value={false}>
      <ModalDialog
        open
        title="Add parameter"
      subtitle="Configure parameter type, runtime behavior, data file mapping, or scan the script for parameter candidates."
      headerTag="h3"
      size="lg"
      className="parameter-choice-dialog add-parameter-dialog"
      bodyClassName="add-parameter-dialog-body"
      onClose={onClose}
      footer={(
        <>
          <button type="button" className="btn btn-sm btn-ghost" onClick={onClose}>Cancel</button>
          <button type="button" className="btn btn-sm btn-primary" onClick={handleSubmit}>Create parameter</button>
        </>
      )}
    >
            <section className="parameter-info-group add-parameter-section">
              <div className="add-parameter-section-header">
                <h4 className="parameter-info-group-title">Identity and type</h4>
                <span className="cell-mono">{`{{param.${resolvedName}}}`}</span>
              </div>
              <div className="parameter-settings-grid">
                <label data-parameter-field="name">
                  <span>Parameter name</span>
                  <input
                    aria-label="Parameter name"
                    value={draft.name}
                    onChange={event => setDraft(prev => ({ ...prev, name: sanitizeVarName(event.target.value) }))}
                    placeholder={defaultParameterName}
                  />
                </label>
                <label data-parameter-field="type">
                  <span>New parameter type</span>
                  <select
                    aria-label="New parameter type"
                    value={parameterType}
                    onChange={event => handleTypeChange(event.target.value)}
                  >
                    {catalog.types.map(option => (
                      <option key={option.type} value={option.type}>{option.label}</option>
                    ))}
                  </select>
                </label>
              </div>
              {typeSummary && (
                <p className="parameter-info-help">{typeSummary}</p>
              )}
            </section>

            {isDataBacked && (
              <section className="parameter-info-group add-parameter-section">
                <h4 className="parameter-info-group-title">Data</h4>
                {dataPoolLinking?.onLinkNew && !importedSource && (
                  <p>
                    <LinkDataPoolForParameterButton
                      onLink={() => {
                        setLinkRefusal('')
                        // A refusal shows here, not in the editor's banner behind this dialog.
                        dataPoolLinking.onLinkNew!(source => applyDraftPatch({
                          data_source: source.name,
                          column: parameterColumnForLink(source.columns || [], draft.column, resolvedName),
                        }, source), setLinkRefusal)
                      }}
                    />{' '}
                    <small>or import a file into the script below.</small>
                  </p>
                )}
                {linkRefusal && <p role="alert">{linkRefusal}</p>}
                <div className="add-parameter-import-box">
                  <label className="add-parameter-file-label">
                    <span>Import data file</span>
                    <input
                      type="file"
                      aria-label="Import data file"
                      accept=".csv,.dat,.txt,text/csv,text/plain"
                      onChange={event => {
                        const file = event.target.files?.[0] || null
                        void handleFileChange(file)
                        event.target.value = ''
                      }}
                    />
                  </label>
                  {fileError && <p className="add-parameter-file-error" role="alert">{fileError}</p>}
                  {importedSource && (
                    <div className="add-parameter-import-summary">
                      <div>
                        <strong>{importedFileName || `${importedSource.name}.${importedSource.type}`}</strong>
                        <small>
                          Dataset <span className="cell-mono">{importedSource.name}</span>
                          {sourceSummary ? ` · ${groupThousands(sourceSummary.rows)} row${sourceSummary.rows === 1 ? '' : 's'} · ${sourceSummary.columns} column${sourceSummary.columns === 1 ? '' : 's'}` : ''}
                        </small>
                      </div>
                      <div className="add-parameter-import-controls">
                        <label className="checkbox-label compact">
                          <input
                            type="checkbox"
                            checked={hasHeaderRow(importedSource)}
                            onChange={event => handleImportedHeaderToggle(event.target.checked)}
                          />
                          <span>First row is header</span>
                        </label>
                        <button type="button" className="btn btn-sm btn-ghost" onClick={handleClearImportedFile}>
                          Clear file
                        </button>
                      </div>
                    </div>
                  )}
                </div>
              </section>
            )}

            <ParameterForm
              mode="author"
              groups={['selection', 'allocation', 'generation', 'format']}
              parameter={{ ...draft, name: resolvedName, type: parameterType }}
              catalog={catalog}
              dataSources={importedSource ? [...existingSources, importedSource] : existingSources}
              parameterNames={getSameLineParameterOptions(
                [...existingParameters, { ...draft, name: resolvedName, type: parameterType }],
                existingParameters.length,
                importedSource ? [...existingSources, importedSource] : existingSources,
              ).map(option => option.value)}
              readOnlyFields={importedSource ? ['data_source'] : undefined}
              columnsForSource={source => referenceColumns(source, linkedColumns).columns}
              sourceLabel={linkedSourceLabel}
              fieldActions={(() => {
                const draftSource = (draft.data_source || '').trim().toLowerCase()
                const linkIndex = draftSource ? (script.data_sources || []).findIndex(source => source.name.trim().toLowerCase() === draftSource && isLinkedDataset(source)) : -1
                const link = linkIndex >= 0 ? script.data_sources![linkIndex] : null
                return dataPoolLinking && link ? {
                  column: <AddDataPoolColumnButton key={`${linkIndex}:${link.pool_id || ''}`} linking={dataPoolLinking} source={link} sourceIndex={linkIndex} defaultColumn={resolvedName} currentColumn={draft.column || ''} onAdded={column => applyDraftPatch({ column })} />,
                } : undefined
              })()}
              onChange={applyDraftPatch}
            />

            <ParameterValuePreview
              key={`${resolvedName}:${parameterType}`}
              name={resolvedName}
              script={{
                ...script,
                parameters: [
                  ...existingParameters,
                  pruneParameterForType({ ...draft, name: resolvedName, type: parameterType }, catalog),
                ],
                data_sources: importedSource ? [...existingSources, importedSource] : existingSources,
              }}
            />

            {(onScanAutoParameters || (canDeepScan && onDeepScan)) && (
              <section className="parameter-info-group add-parameter-section add-parameter-scan-section">
                <div className="add-parameter-scan-copy">
                  <h4 className="parameter-info-group-title">Automated discovery</h4>
                  <p className="parameter-info-help">
                    Scan the script to automatically detect hardcoded values and externalize them into parameters.
                  </p>
                </div>
                <div className="add-parameter-scan-actions">
                  {onScanAutoParameters && (
                    <button
                      type="button"
                      className="btn btn-sm btn-secondary"
                      onClick={() => {
                        onClose()
                        onScanAutoParameters()
                      }}
                      title="Quick scan for hardcoded values to externalize"
                    >
                      Auto params
                    </button>
                  )}
                  {canDeepScan && onDeepScan && (
                    <button
                      type="button"
                      className="btn btn-sm btn-secondary"
                      disabled={deepScanning}
                      onClick={() => {
                        onClose()
                        onDeepScan()
                      }}
                      title="Server scan of the saved script; also flags secrets"
                    >
                      {deepScanning ? 'Scanning…' : 'Deep scan'}
                    </button>
                  )}
                </div>
              </section>
            )}
      </ModalDialog>
    </SuppressWorkspaceFieldHelpContext.Provider>
  )
}

interface ParameterDataDetailProps {
  dataPoolLinking?: DataPoolLinking
  onInspectUsage?: (path: string, parameterName?: string, line?: number) => void
  onShowUsesInSource?: (name: string) => void
  onOpenDataset?: () => void
  dataEditorMode: Record<number, 'grid' | 'raw'>
  dataSourceHistory: Record<number, DataSourceHistory>
  onAddDataColumn: (idx: number) => void
  onAddDataRow: (idx: number, focusedColumnIndexes?: number[]) => void
  onAddParameter?: () => void
  onApplyDedupeHeaders: (idx: number) => void
  onApplyFillHeaders: (idx: number) => void
  onApplyNormalizeRows: (idx: number) => void
  onAutoFixDataSource: (idx: number) => void
  onExportDataSourceFile: (source: DataSourceConfig, idx: number) => void
  onImportDataSourceFile: (idx: number, file: File | null) => void
  onRedoDataSource: (idx: number) => boolean | void
  onRemoveDataColumn: (idx: number, colIdx: number) => void
  onRemoveDataRow: (idx: number, rowIdx: number, focusedColumnIndexes?: number[]) => boolean | void
  onToggleDataEditorMode: (idx: number) => void
  onUndoDataSource: (idx: number) => boolean | void
  onUpdateDataCell: (idx: number, rowIdx: number, colIdx: number, value: string) => Promise<boolean | string | void> | boolean | string | void
  onUpdateDataColumnName: (idx: number, colIdx: number, value: string) => Promise<boolean | string | void> | boolean | string | void
  onPasteDataCells?: (idx: number, paste: DataGridPaste, focusedColumnIndexes?: number[]) => Promise<boolean | string | void> | boolean | string | void
  rawDrafts?: Record<string, DatasetRawDraft>
  onRawDraftChange?: (sourceName: string, draft: DatasetRawDraft | null) => void
  onUpdateDataSource: (idx: number, field: keyof DataSourceConfig, value: unknown, trackHistory?: boolean) => void
  onReplaceDataSource?: (idx: number, next: DataSourceConfig, trackHistory?: boolean, validationError?: string) => void
  onUpdateParameter: (field: keyof ParameterConfig, value: unknown) => void
  onUpdateParameterPatch?: (patch: Partial<Record<keyof ParameterConfig, unknown>>) => void
  script: ScriptData
  selectedParameter: ParameterConfig | null
  selectedParameterIdx: number | null
  readOnly?: boolean
  detailTab?: ParameterDetailTab
  onDetailTabChange?: (tab: ParameterDetailTab) => void
  /** A link's data pool columns now; a link left out offers its saved list. */
  linkedColumns?: LinkedColumns
}

function ParameterDataDetail({
  dataPoolLinking,
  onInspectUsage,
  onShowUsesInSource,
  onOpenDataset,
  dataEditorMode,
  dataSourceHistory,
  onAddDataColumn,
  onAddDataRow,
  onApplyDedupeHeaders,
  onApplyFillHeaders,
  onApplyNormalizeRows,
  onAutoFixDataSource,
  onExportDataSourceFile,
  onImportDataSourceFile,
  onRedoDataSource,
  onRemoveDataColumn,
  onRemoveDataRow,
  onToggleDataEditorMode,
  onUndoDataSource,
  onUpdateDataCell,
  onUpdateDataColumnName,
  onPasteDataCells,
  rawDrafts,
  onRawDraftChange,
  onUpdateDataSource,
  onReplaceDataSource,
  onUpdateParameter,
  onUpdateParameterPatch,
  script,
  selectedParameter,
  selectedParameterIdx,
  readOnly = false,
  detailTab: controlledDetailTab,
  onDetailTabChange,
  linkedColumns,
}: ParameterDataDetailProps) {
  const { catalog } = useDslParameterCatalog()
  const [internalDetailTab, setInternalDetailTab] = useState<ParameterDetailTab>(() => (readOnly ? 'data' : 'info'))
  const [userChoseDetailTab, setUserChoseDetailTab] = useState(false)
  useEffect(() => {
    setUserChoseDetailTab(false)
  }, [readOnly, selectedParameterIdx])
  const detailTab = controlledDetailTab ?? internalDetailTab
  const setDetailTab = (next: ParameterDetailTab) => {
    setUserChoseDetailTab(true)
    if (onDetailTabChange) onDetailTabChange(next)
    else setInternalDetailTab(next)
  }
  if (!selectedParameter || selectedParameterIdx === null) {
    return (
      <div className="parameter-detail-panel empty">
        <div className="parameter-empty-state">
          Select a parameter from the Parameters sidebar, or use + Add parameter above to start configuring runtime data.
        </div>
      </div>
    )
  }

  const parameterType = canonicalParameterType(selectedParameter.type, catalog) || 'list'
  const parameterName = selectedParameter.name || `Parameter ${selectedParameterIdx + 1}`
  const isDataBacked = parameterType === 'file' || parameterType === 'list'
  const hasInlineListValues = isDataBacked && (selectedParameter.values?.length || 0) > 0
  const selectedSourceIndex = parameterReadsDataset(selectedParameter, catalog)
    ? findDataSourceIndexByName(script.data_sources, selectedParameter.data_source)
    : null
  const selectedSource = selectedSourceIndex !== null ? script.data_sources?.[selectedSourceIndex] || null : null
  const selectedParsed = selectedSource ? parseInlineData(selectedSource) : null
  const selectedSourceSummary = selectedSource ? summarizeInlineData(selectedSource) : null
  const selectedSourceWarnings = selectedSource ? validateInlineData(selectedSource) : []
  const selectedColumnIndexes = selectedParsed ? getExactParameterDataColumnIndexes(selectedParameter, selectedParsed.columns) : []
  const externalSourceReference = getExternalDataSourceReference(selectedSource)

  const emptyState = (children: ReactNode) => <div className="parameter-empty-state">{children}</div>
  const renderDataSourceDetail = () => {
    if (!isDataBacked) return null
    if (hasInlineListValues) {
      return emptyState(`${parameterName} uses inline list values. Edit those values in the Data mapping section above.`)
    }
    if (!selectedParameter.data_source?.trim()) {
      return emptyState(`${parameterName} is not mapped to a data source yet. Set Data source and Column above to display file data.`)
    }
    if (selectedSource && isLiveTableDataset(selectedSource)) {
      return emptyState(<>
        Rows come from the live table {selectedSource.name} when a run starts.{' '}
        {onOpenDataset && <button type="button" className="link-button" onClick={onOpenDataset}>Open the dataset</button>}
      </>)
    }
    if (selectedSource && isLinkedDataset(selectedSource)) {
      return emptyState(<>
        Rows come from the data pool {selectedSource.pool_name || 'this dataset links'}.{' '}
        {onOpenDataset && <button type="button" className="link-button" onClick={onOpenDataset}>Open the dataset</button>}
      </>)
    }
    if (selectedSource && !isDelimitedDataSource(selectedSource)) {
      return emptyState(`${selectedSource.type.toUpperCase()} data is read-only here. Edit this data source in the DSL tab.`)
    }
    if (!selectedSource || selectedSourceIndex === null || !selectedParsed || !selectedSourceSummary) {
      return emptyState(`The mapped data source for ${parameterName} could not be found. Update the Data source field above.`)
    }
    if (externalSourceReference) {
      return emptyState(<>Data lives in <span className="cell-mono">{externalSourceReference}</span>; contents are not available for preview.</>)
    }
    if (selectedColumnIndexes.length === 0) {
      return emptyState(`${parameterName} is mapped to ${selectedParameter.data_source}, but its Column does not match this file. Update the Column field above.`)
    }

    return (
      <div className="parameter-data-selected-view">
        <p className="parameter-scope-note">
          {(() => {
            const mappingCount = (script.parameters || []).filter(parameter => (
              parameterReadsDataset(parameter, catalog) && normalizeParameterDataLookup(parameter.data_source) === normalizeParameterDataLookup(selectedSource.name)
            )).length
            return (
              <>
                Shared dataset: {selectedSource.name}. Edits affect {mappingCount} {mappingCount === 1 ? 'parameter' : 'parameters'}. Selected column: <strong>{selectedParameter.column}</strong>.{' '}
              </>
            )
          })()}
          {onOpenDataset && (
            <button type="button" className="link-button" onClick={onOpenDataset}>Open the dataset</button>
          )}
        </p>
        {/* Parameters -> Data renders the shared dataset in full with highlightedColumnIndexes
            so same-row sibling columns stay visible and rawDrafts stay keyed per dataset. */}
        <ParameterDataEditor
          readOnly={readOnly}
          dataEditorMode={dataEditorMode[selectedSourceIndex] || 'grid'}
          history={dataSourceHistory[selectedSourceIndex]}
          index={selectedSourceIndex}
          key={`${selectedSource.name || 'source'}-${selectedSourceIndex}`}
          onAddDataColumn={onAddDataColumn}
          onAddDataRow={onAddDataRow}
          onApplyDedupeHeaders={onApplyDedupeHeaders}
          onApplyFillHeaders={onApplyFillHeaders}
          onApplyNormalizeRows={onApplyNormalizeRows}
          onAutoFixDataSource={onAutoFixDataSource}
          onExportDataSourceFile={onExportDataSourceFile}
          onImportDataSourceFile={onImportDataSourceFile}
          onRedoDataSource={onRedoDataSource}
          onRemoveDataColumn={onRemoveDataColumn}
          onRemoveDataRow={onRemoveDataRow}
          onToggleDataEditorMode={onToggleDataEditorMode}
          onUndoDataSource={onUndoDataSource}
          onUpdateDataCell={onUpdateDataCell}
          onUpdateDataColumnName={onUpdateDataColumnName}
          onPasteDataCells={onPasteDataCells}
          onUpdateDataSource={onUpdateDataSource}
          onReplaceDataSource={onReplaceDataSource}
          rawDraft={rawDrafts?.[rawDraftKey(selectedSource.name)] ?? null}
          onRawDraftChange={next => onRawDraftChange?.(selectedSource.name, next)}
          parsed={selectedParsed}
          highlightedColumnIndexes={selectedColumnIndexes}
          selectedParameterName={parameterName}
          showHeaderTitle={false}
          source={selectedSource}
          summary={selectedSourceSummary}
          warnings={selectedSourceWarnings}
        />
      </div>
    )
  }

  const effectiveTab = readOnly && !controlledDetailTab && !userChoseDetailTab && isDataBacked ? 'data' : detailTab
  const activeTab = effectiveTab === 'usage' ? 'usage' : effectiveTab === 'data' && isDataBacked ? 'data' : 'info'

  return (
    <div className="parameter-detail-panel">
      {(
        <TabList className="parameter-detail-tabs ux-underline-tabs" role="tablist" aria-label="Parameter detail tabs" onKeyDown={handleTabKey}>
          <button
            type="button"
            role="tab"
            aria-selected={activeTab === 'info'}
            className={activeTab === 'info' ? 'active' : ''}
            onClick={() => setDetailTab('info')} tabIndex={(activeTab === 'info') ? 0 : -1}
          >
            Settings
          </button>
          {isDataBacked && <button
            type="button"
            role="tab"
            aria-selected={activeTab === 'data'}
            className={activeTab === 'data' ? 'active' : ''}
            onClick={() => setDetailTab('data')} tabIndex={(activeTab === 'data') ? 0 : -1}
          >
            Data
          </button>}
          <button type="button" role="tab" aria-selected={activeTab === 'usage'} tabIndex={activeTab === 'usage' ? 0 : -1} onClick={() => setDetailTab('usage')}>Usage</button>
        </TabList>
      )}
      {activeTab === 'usage' && (() => {
        const dslRanges = buildDslDocument({ script }, { skipMetadataDescendants: true }).ranges
        const usages = parameterUsages(script, parameterName).map(usage => ({
          ...usage,
          actionName: parameterUsageActionName(script, usage.path),
          line: lineRangeForTargetPath(dslRanges, `script.${usage.path}`)?.startLine,
        }))
        return (
          <section role="tabpanel" aria-label="Parameter usage">
            <h3>Usage of <code>{`{{param.${parameterName}}}`}</code></h3>
            {onShowUsesInSource && (
              <button type="button" className="btn btn-sm btn-ghost" onClick={() => onShowUsesInSource(parameterName)}>
                Show uses in DSL
              </button>
            )}
            {usages.length > 0 ? (
              <div className="parameter-usage-table-wrap">
                <table className="parameter-usage-table" data-table-pagination="off">
                  <thead>
                    <tr>
                      <th scope="col">Action</th>
                      <th scope="col">Reference</th>
                      <th scope="col">Line</th>
                    </tr>
                  </thead>
                  <tbody>
                    {usages.map((usage, index) => {
                      const inspect = onInspectUsage
                        ? () => onInspectUsage(usage.path, parameterName, usage.line)
                        : undefined
                      return (
                        <tr key={`${usage.path}:${index}`}>
                          <th scope="row">
                            {inspect ? (
                              <button
                                type="button"
                                className="btn btn-sm btn-ghost parameter-usage-cell-btn"
                                aria-label={`Open ${parameterName} usage in ${usage.path}${usage.line ? ` at line ${usage.line}` : ''}`}
                                onClick={inspect}
                              >
                                {usage.actionName}
                              </button>
                            ) : (
                              usage.actionName
                            )}
                          </th>
                          <td>
                            {inspect ? (
                              <button
                                type="button"
                                className="btn btn-sm btn-ghost parameter-usage-cell-btn"
                                title={usage.path}
                                onClick={inspect}
                              >
                                <code>{usage.path}</code>
                              </button>
                            ) : (
                              <code title={usage.path}>{usage.path}</code>
                            )}
                          </td>
                          <td>
                            {inspect ? (
                              <button
                                type="button"
                                className="btn btn-sm btn-ghost parameter-usage-cell-btn"
                                onClick={inspect}
                              >
                                {usage.line ? `Line ${usage.line}` : '—'}
                              </button>
                            ) : (
                              usage.line ? `Line ${usage.line}` : '—'
                            )}
                          </td>
                        </tr>
                      )
                    })}
                  </tbody>
                </table>
              </div>
            ) : (
              <p>This parameter is not referenced by the script yet.</p>
            )}
          </section>
        )
      })()}
      <section className="parameter-detail-info" aria-label="Parameter settings" role="tabpanel" hidden={activeTab !== 'info'}>
        <ParameterValuePreview key={selectedParameterIdx} script={script} name={parameterName} />
        <ParameterInfoPanel
          dataPoolLinking={dataPoolLinking}
          readOnly={readOnly}
          dataSources={script.data_sources || []}
          onOpenDataset={onOpenDataset}
          onUpdateParameter={onUpdateParameter}
          onUpdateParameterPatch={onUpdateParameterPatch}
          parameter={selectedParameter}
          parameters={script.parameters || []}
          selectedParameterIdx={selectedParameterIdx}
          selectedSource={selectedSource}
          selectedSourceIndex={selectedSourceIndex}
          linkedColumns={linkedColumns}
        />
        <ParameterAllocationPreview key={`${selectedParameterIdx}:allocation`} script={script} parameter={selectedParameter} />
      </section>
      {isDataBacked && (
        <section className="parameter-detail-data" aria-label="Parameter data" role="tabpanel" hidden={activeTab !== 'data'}>
          {renderDataSourceDetail()}
        </section>
      )}
    </div>
  )
}

interface ParameterInfoPanelProps {
  dataPoolLinking?: DataPoolLinking
  dataSources: DataSourceConfig[]
  onOpenDataset?: () => void
  onUpdateParameter: (field: keyof ParameterConfig, value: unknown) => void
  onUpdateParameterPatch?: (patch: Partial<Record<keyof ParameterConfig, unknown>>) => void
  parameter: ParameterConfig
  parameters?: ParameterConfig[]
  selectedParameterIdx: number | null
  selectedSource: DataSourceConfig | null
  selectedSourceIndex: number | null
  readOnly?: boolean
  linkedColumns?: LinkedColumns
}

function ParameterInfoPanel({
  dataPoolLinking,
  dataSources,
  onOpenDataset,
  onUpdateParameter,
  onUpdateParameterPatch,
  parameter,
  parameters = [],
  selectedParameterIdx,
  selectedSource,
  selectedSourceIndex,
  readOnly = false,
  linkedColumns,
}: ParameterInfoPanelProps) {
  const { catalog } = useDslParameterCatalog()
  const parameterType = canonicalParameterType(parameter.type, catalog) || 'list'
  const isDataBacked = parameterType === 'file' || parameterType === 'list'
  const readsDataset = parameterReadsDataset(parameter, catalog)
  const sameLineOptions = getSameLineParameterOptions(parameters, selectedParameterIdx, dataSources)
  const sameRowAs = parameter.same_line_as?.trim()
    ? findParameterByName(parameters, parameter.same_line_as)?.name || parameter.same_line_as.trim()
    : ''

  return (
    <div className="parameter-info-panel">
      {readOnly ? (
        <dl className="parameter-debug-policy-strip" aria-label="Parameter policy summary">
          <div>
            <dt>Type</dt>
            <dd>{formatParameterChoiceLabel('type', parameterType)}</dd>
          </div>
          {isDataBacked && (
            <>
              <div>
                <dt>Data source</dt>
                <dd>{readsDataset ? (selectedSource?.name || parameter.data_source || '—') : '—'}</dd>
              </div>
              <div>
                <dt>Column</dt>
                <dd>{readsDataset ? (parameter.column || '—') : '—'}</dd>
              </div>
              <div>
                <dt>Selection</dt>
                {/* As the run picks rows: a parameter's own selection, else
                    sequential (never the data source's strategy). */}
                <dd>{sameRowAs ? `Same row as ${sameRowAs}` : formatParameterChoiceLabel('selection', parameter.selection || 'sequential')}</dd>
              </div>
              <div>
                <dt>Update cadence</dt>
                <dd>{formatParameterChoiceLabel('update', effectiveParameterUpdate(parameter, parameters))}</dd>
              </div>
              <div>
                <dt>Exhaustion</dt>
                <dd>{formatParameterChoiceLabel('on_exhaustion', parameter.on_exhaustion || 'wrap')}</dd>
              </div>
            </>
          )}
        </dl>
      ) : (
        <ParameterForm
          mode="author"
          disabled={readOnly}
          parameter={parameter}
          catalog={catalog}
          dataSources={dataSources}
          parameterNames={sameLineOptions.map(option => option.value)}
          columnsForSource={source => referenceColumns(source, linkedColumns).columns}
          sourceLabel={linkedSourceLabel}
          fieldActions={dataPoolLinking && !readOnly && readsDataset ? {
            data_source: <LinkDataPoolForParameterButton
              onLink={dataPoolLinking.onLinkForParameter && selectedParameterIdx !== null ? () => dataPoolLinking.onLinkForParameter!(selectedParameterIdx) : undefined}
            />,
            column: selectedSource && selectedSourceIndex !== null && isLinkedDataset(selectedSource)
              ? <AddDataPoolColumnButton
                key={`${selectedSourceIndex}:${selectedSource.pool_id || ''}:${parameter.name}`}
                linking={dataPoolLinking}
                source={selectedSource}
                sourceIndex={selectedSourceIndex}
                defaultColumn={parameter.name}
                currentColumn={parameter.column || ''}
                parameter={selectedParameterIdx !== null ? { index: selectedParameterIdx, name: parameter.name } : undefined}
                onAdded={selectedParameterIdx === null ? column => onUpdateParameter('column', column) : undefined}
              />
              : null,
          } : undefined}
          nameControl={<ParameterRenameInput key={parameter.name} name={parameter.name} disabled={readOnly} onRename={name => onUpdateParameter('name', name)} />}
          onChange={patch => {
            if (!('data_source' in patch) && onUpdateParameterPatch) {
              onUpdateParameterPatch(patch)
              return
            }
            for (const [field, value] of Object.entries(patch)) {
              onUpdateParameter(field as keyof ParameterConfig, value)
            }
          }}
        />
      )}

      {isDataBacked && selectedSource && selectedSourceIndex !== null && (
        <p className="parameter-scope-note">
          File type, delimiter, header row and row selection belong to the dataset <code>{selectedSource.name}</code> and apply to every parameter that reads it.
          {onOpenDataset && (
            <>
              {' '}
              <button type="button" className="link-button" onClick={onOpenDataset}>Open the dataset</button>
            </>
          )}
        </p>
      )}
    </div>
  )
}

interface ParameterDraftPanelProps {
  draft: ActionEditorParameterDraft
  onApplyPendingParameterDraft: () => void
  onClearPendingParameterDraft: () => void
  onUpdateParameterDraftName: (value: string) => void
  onUpdateParameterDraftValue: (value: string) => void
}

function ParameterDraftPanel({
  draft,
  onApplyPendingParameterDraft,
  onClearPendingParameterDraft,
  onUpdateParameterDraftName,
  onUpdateParameterDraftValue,
}: ParameterDraftPanelProps) {
  return (
    <div className="parameter-draft-panel" data-parameter-draft="true">
      <div className="panel-title-row" style={{ marginBottom: 8 }}>
        <div>
          <strong style={{ display: 'block', marginBottom: 4 }}>Parameterize selection</strong>
          <span style={{ fontSize: 12, color: 'var(--text-muted)' }}>
            {draft.source === 'json'
              ? 'This selection came from Source. Add it as a parameter, then pick the parameter type (data file, time, random, uuid, …) below.'
              : 'This selection came from the Action editor. Review it here with the rest of the parameter configuration.'}
          </span>
        </div>
      </div>
      <div className="parameter-draft-grid">
        <label data-parameter-field="name">
          <span>Name</span>
          <input
            value={draft.requestedName}
            onChange={event => onUpdateParameterDraftName(event.target.value)}
            placeholder="param_name"
          />
        </label>
        <label data-parameter-field="values">
          <span>Value</span>
          <input
            value={draft.seedValue}
            onChange={event => onUpdateParameterDraftValue(event.target.value)}
            placeholder="Selected value"
          />
        </label>
      </div>
      <div className="parameter-draft-actions">
        <button type="button" className="btn btn-sm btn-primary" onClick={onApplyPendingParameterDraft} disabled={!draft.requestedName.trim()}>
          Add parameter
        </button>
        <button type="button" className="btn btn-sm btn-ghost" onClick={onClearPendingParameterDraft}>
          Cancel
        </button>
      </div>
    </div>
  )
}

const SAME_ROW_SELECTION_VALUE = 'same_line_as'
const SAME_ROW_SELECTION_OPTION: ParameterChoiceOption = {
  value: SAME_ROW_SELECTION_VALUE,
  label: 'Same row as parameter',
  description: 'Use the row selected by another parameter in this source file, keeping related random or unique values together.',
}

function formatParameterChoiceLabel(field: ParameterChoiceField, value: string): string {
  const option = PARAMETER_CHOICE_DEFINITIONS[field].options.find(candidate => candidate.value === value)
    || (field === 'selection' && value === SAME_ROW_SELECTION_VALUE ? SAME_ROW_SELECTION_OPTION : null)
  return option?.label || value
}
