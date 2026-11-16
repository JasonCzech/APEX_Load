// The Data and parameters document. It lives apart from
// ScriptEditorParameterFeatures so the editor loads it (with the dataset
// workspace, the parameter form and the allocation preview) when the document
// is first shown; the editor preloads it on mount.
import { ParameterValuePreview } from './ParameterValuePreview'
import ParameterAllocationPreview from './ParameterAllocationPreview'
import ParameterRenameInput from './ParameterRenameInput'
import { dataSourceColumns, hasHeaderRow, isDelimitedDataSource } from './inlineDataCodec'
import { parameterRemovalImpact, parameterUsages } from './parameterIntegrity'
import { confirmAction } from './ux/confirmAction'
import EmptyState from './ux/EmptyState'
import { buildDslDocument, lineRangeForTargetPath } from './dslJsonPointers'
import { parameterUsageActionName } from './scriptSidebarModel'
import { ParameterDatasetWorkspace } from './ParameterDatasetWorkspace'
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
  countUniqueColumnValues,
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
  getParameterDataColumnIndexes,
  getSameLineParameterOptions,
  hasUnreviewedRawDraft,
  type ParameterSourceMergeSummary,
  pruneDatasetRawDrafts,
  rawDraftKey,
} from './scriptEditorParameterDataModel'
import { ParameterDataEditor, type DatasetRawDraft } from './ScriptEditorParameterDataSources'
import { useEditorDialogRef } from './useEditorDialogRef'
import type { CreateParameterRequest, ParameterDetailTab } from './ScriptEditorParameterFeatures'

type ScriptData = ScriptDefinition
type DataSourceConfig = ScriptDataSource
type ParameterConfig = ScriptParameterDefinition

function getDataSourceFileName(source?: DataSourceConfig | null): string | null {
  if (!source) return null
  const path = (source.path || '').trim()
  if (path) {
    const parts = path.split(/[\\/]+/).filter(Boolean)
    return parts[parts.length - 1] || path
  }
  const sourceName = (source.name || '').trim()
  if (!sourceName) return null
  if (/\.[A-Za-z0-9]+$/.test(sourceName)) return sourceName
  const extension = (source.type || '').trim().toLowerCase()
  return extension === 'csv' || extension === 'dat' ? `${sourceName}.${extension}` : sourceName
}

function getExternalDataSourceReference(source?: DataSourceConfig | null): string | null {
  if (!source || source.inline_data?.trim()) return null
  return source.path?.trim()
    || source.storage_ref?.trim()
    || source.staged_asset?.trim()
    || null
}

function getSelectedParameterHeaderDetails(
  script: ScriptData,
  selectedParameter: ParameterConfig | null,
  selectedParameterIdx: number | null,
) {
  if (!selectedParameter || selectedParameterIdx === null) {
    return {
      title: 'Parameters',
      typeChip: '',
      token: '',
      inlineStats: '',
      hasDataRows: false,
      details: ['Select a parameter from the Parameters list.'],
    }
  }

  const parameterType = selectedParameter.type || 'list'
  const parameterName = selectedParameter.name || `Parameter ${selectedParameterIdx + 1}`
  const isDataBacked = parameterType === 'file' || parameterType === 'list'
  const selectedSourceIndex = isDataBacked
    ? findDataSourceIndexByName(script.data_sources, selectedParameter.data_source)
    : null
  const selectedSource = selectedSourceIndex !== null ? script.data_sources?.[selectedSourceIndex] || null : null
  const fileName = getDataSourceFileName(selectedSource)
  const usages = selectedParameter.name ? parameterUsages(script, selectedParameter.name) : []
  const actionCount = new Set(
    usages.map(u => /^(init|actions|teardown)\[\d+\]/.exec(u.path)?.[0] || u.path),
  ).size
  const refSummary = usages.length === 0
    ? '0 refs'
    : `${usages.length} ref${usages.length === 1 ? '' : 's'} · ${actionCount} action${actionCount === 1 ? '' : 's'}`
  const parsed = selectedSource ? parseInlineData(selectedSource) : null
  const summary = selectedSource ? summarizeInlineData(selectedSource) : null
  const columnIndexes = parsed ? getParameterDataColumnIndexes(selectedParameter, parsed.columns) : []
  const uniqueCount = parsed ? countUniqueColumnValues(parsed, columnIndexes) : 0
  const delimited = isDelimitedDataSource(selectedSource)
  const inlineStats = isDataBacked && selectedSource && delimited && !getExternalDataSourceReference(selectedSource) && summary
    ? `${summary.rows} record${summary.rows === 1 ? '' : 's'} · ${uniqueCount} distinct · ${summary.columns} col${summary.columns === 1 ? '' : 's'}`
    : ''
  const details = [
    refSummary,
    fileName,
    selectedSource?.name && selectedSource.name !== fileName ? `Source ${selectedSource.name}` : '',
    selectedParameter.column ? `Column ${selectedParameter.column}` : '',
  ].filter(Boolean)

  return {
    title: `Parameter: ${parameterName}`,
    typeChip: parameterType.toUpperCase(),
    token: selectedParameter.name ? `{{param.${selectedParameter.name}}}` : '',
    inlineStats,
    hasDataRows: isDataBacked && Boolean(selectedSource || (parameterType === 'list' && (selectedParameter.values?.length || 0) > 0)),
    details,
  }
}

export interface ParameterDataDialogProps {
  section?: DataWorkspaceSection
  onSectionChange?: (section: DataWorkspaceSection) => void
  selectedSharedAlias?: string | null
  onSelectSharedAlias?: (alias: string | null) => void
  sharedUsage?: DataAliasUsage[]
  dataUsage?: DataAliasUsage[]
  unboundAliases?: ReadonlySet<string>
  mismatchAliases?: ReadonlySet<string>
  /** Detail for the selected shared alias; the dialog only chooses which alias. */
  sharedDetail?: ((alias: string) => ReactNode) | null
  onMoveDatasetToPool?: (index: number) => void
  moveDatasetBlocker?: (index: number) => string
  onAddDataset?: () => void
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
  onAddDataRow: (idx: number) => void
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
  onRedoDataSource: (idx: number) => void
  onRemoveDataColumn: (idx: number, colIdx: number) => void
  onRemoveDataRow: (idx: number, rowIdx: number) => void
  onToggleDataEditorMode: (idx: number) => void
  onUndoDataSource: (idx: number) => void
  onUpdateDataCell: (idx: number, rowIdx: number, colIdx: number, value: string) => Promise<boolean | string | void> | boolean | string | void
  onUpdateDataColumnName: (idx: number, colIdx: number, value: string) => Promise<boolean | string | void> | boolean | string | void
  onPasteDataCells?: (idx: number, paste: DataGridPaste) => Promise<boolean | string | void> | boolean | string | void
  onUpdateDataSource: (idx: number, field: keyof DataSourceConfig, value: unknown, trackHistory?: boolean) => void
  onUpdateParameter: (idx: number, field: keyof ParameterConfig, value: unknown) => void
  onUpdateParameterDraftName: (value: string) => void
  onUpdateParameterDraftValue: (value: string) => void
  onSelectDataSource: (idx: number | null) => void
  onSelectParameter: (idx: number | null) => void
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
  mismatchAliases,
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
  onUpdateParameterDraftName,
  onUpdateParameterDraftValue,
  onSelectDataSource,
  onSelectParameter,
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
  const [userChoseSection, setUserChoseSection] = useState(false)
  const [parameterSearch, setParameterSearch] = useState('')
  const [copiedToken, setCopiedToken] = useState(false)
  const [fallbackDetailTab, setFallbackDetailTab] = useState<ParameterDetailTab | undefined>(undefined)
  const activeDetailTab = controlledDetailTab ?? fallbackDetailTab
  const handleDetailTabChange = (next: ParameterDetailTab) => {
    setFallbackDetailTab(next)
    onDetailTabChange?.(next)
  }
  const [internalRawDrafts, setInternalRawDrafts] = useState<Record<string, DatasetRawDraft>>({})
  const rawDrafts = controlledRawDrafts ?? internalRawDrafts
  const setRawDrafts = onRawDraftsChange ?? setInternalRawDrafts
  const activeSection = controlledSection ?? internalSection
  const setActiveSection = (next: DataWorkspaceSection, explicit = true) => {
    if (explicit) setUserChoseSection(true)
    if (onSectionChange) onSectionChange(next)
    else setInternalSection(next)
  }
  const activeSharedAlias = controlledSharedAlias !== undefined ? controlledSharedAlias : internalSharedAlias
  const setActiveSharedAlias = (alias: string | null) => {
    if (onSelectSharedAlias) onSelectSharedAlias(alias)
    else setInternalSharedAlias(alias)
  }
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
  useEffect(() => {
    setCopiedToken(false)
  }, [selectedParameterIdx, selectedParameter?.name])
  const previousSelectedSourceRef = useRef<{ index: number; source: string } | null>(null)
  const headerDetails = useMemo(
    () => getSelectedParameterHeaderDetails(script, selectedParameter, selectedParameterIdx),
    [script, selectedParameter, selectedParameterIdx],
  )
  useEffect(() => {
    if (openDataEditor === null) return
    const sourceName = script.data_sources?.[openDataEditor]?.name
    const currentParameter = selectedParameterIdx !== null ? script.parameters?.[selectedParameterIdx] : null
    const currentSource = normalizeParameterDataLookup(currentParameter?.data_source)
    const previousSource = previousSelectedSourceRef.current
    previousSelectedSourceRef.current = selectedParameterIdx === null
      ? null
      : { index: selectedParameterIdx, source: currentSource }

    // A data-source edit belongs to the currently selected parameter. Keep that
    // selection and move the open data editor with it; otherwise the old source
    // effect selects that source's first parameter and appears to undo the edit.
    if (currentParameter && previousSource?.index === selectedParameterIdx && previousSource.source !== currentSource) {
      const nextSourceIndex = findDataSourceIndexByName(script.data_sources, currentParameter.data_source)
      if (nextSourceIndex !== null && nextSourceIndex !== openDataEditor) onSelectDataSource(nextSourceIndex)
      return
    }

    const parameterIndex = findFirstParameterIndexByDataSource(script.parameters, sourceName)
    if (parameterIndex === null) return
    if (currentParameter && normalizeParameterDataLookup(currentParameter.data_source) === normalizeParameterDataLookup(sourceName)) {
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
    () => buildDataWorkspaceNav({ script, sharedUsage, unreviewedRawDatasets, unboundAliases, mismatchAliases }),
    [mismatchAliases, script, sharedUsage, unreviewedRawDatasets, unboundAliases],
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
      { preferNonEmpty: activeSection === 'parameters' && !userChoseSection },
    ),
    [activeSection, activeSharedAlias, nav, openDataEditor, selectedParameterIdx, userChoseSection],
  )
  const selectedSourceIndexForParameter = findDataSourceIndexByName(script.data_sources, selectedParameter?.data_source)

  const dialog = (
      <div
        ref={dialogRef}
        className={`editor-dialog parameter-data-dialog ${variant === 'document' ? 'parameter-data-document' : ''}`}
        role={variant === 'document' ? 'region' : 'dialog'}
        aria-modal={variant === 'document' ? undefined : true}
        aria-label="Data and parameters"
      >
        <div className="parameter-workspace-toolbar">
          <div className="parameter-workspace-toolbar-lead">
            <div><h3>Data and parameters</h3><p>Define parameters, edit this script&apos;s datasets, and see the shared data its scenarios supply.</p></div>
            <div className="ux-segmented-control" role="group" aria-label="Data workspace section">
              <button
                type="button"
                className="ux-segmented-item"
                aria-pressed={selection.section === 'parameters'}
                onClick={() => setActiveSection('parameters')}
              >
                Parameters ({nav.counts.parameters})
              </button>
              <button
                type="button"
                className="ux-segmented-item"
                aria-pressed={selection.section === 'datasets'}
                onClick={() => setActiveSection('datasets')}
              >
                Datasets ({nav.counts.datasets})
              </button>
              {nav.counts.shared > 0 && (
                <button
                  type="button"
                  className="ux-segmented-item"
                  aria-pressed={selection.section === 'shared'}
                  onClick={() => setActiveSection('shared')}
                >
                  Shared ({nav.counts.shared})
                </button>
              )}
            </div>
          </div>
          <div className="parameter-workspace-actions">
            {!readOnly ? (
              <>
                <button type="button" className="btn btn-sm btn-ghost" disabled={!props.canUndoStructure} onClick={props.onUndoStructure}>Undo structural edit</button>
                <button type="button" className="btn btn-sm btn-primary" onClick={openAddParameterModal}>+ Add parameter</button>
                {selection.section === 'datasets' && props.onAddDataset && (
                  <button type="button" className="btn btn-sm btn-secondary" onClick={() => { props.onAddDataset!(); setActiveSection('datasets') }}>
                    Add dataset
                  </button>
                )}
                {selection.section === 'datasets' && props.onMergeSources && (
                  <button type="button" className="btn btn-sm btn-secondary" disabled={!props.mergeSummary?.canMerge} onClick={props.onMergeSources}>Merge compatible sources</button>
                )}
                {props.toolbarActions}
              </>
            ) : (
              <>
                {props.onEditInAuthor && (
                  <button type="button" className="btn btn-sm btn-secondary" onClick={props.onEditInAuthor}>Edit in Author</button>
                )}
                {props.toolbarActions}
              </>
            )}
          </div>
        </div>
        <div className="parameter-workspace-layout">
          <div className="parameter-workspace-nav">
            <label>Find by name<input type="search" autoComplete="off" value={parameterSearch} onChange={event => setParameterSearch(event.target.value)} /></label>
            <nav aria-label="Parameter selection">
              <h4>Parameters <span className="data-workspace-count">{nav.counts.parameters}</span></h4>
              {shown.parameters.map(item => (
                <DataWorkspaceNavButton
                  key={item.key}
                  item={item}
                  current={selection.section === 'parameters' && selection.parameterIndex === item.index}
                  onClick={() => {
                    setActiveSection('parameters')
                    onSelectParameter(item.index!)
                    onSelectDataSource(findDataSourceIndexByName(script.data_sources, script.parameters?.[item.index!]?.data_source))
                  }}
                />
              ))}
              {nav.parameters.length === 0 ? <p>No parameters yet.</p> : shown.parameters.length === 0 && <p>No matching parameters.</p>}
            </nav>
            <nav aria-label="Dataset selection">
              <h4>Datasets <span className="data-workspace-count">{nav.counts.datasets}</span></h4>
              {shown.datasets.map(item => (
                <DataWorkspaceNavButton
                  key={item.key}
                  item={item}
                  current={selection.section === 'datasets' && selection.datasetIndex === item.index}
                  onClick={() => {
                    setActiveSection('datasets')
                    onSelectDataSource(item.index!)
                  }}
                />
              ))}
              {nav.datasets.length === 0 ? <p>No datasets yet.</p> : shown.datasets.length === 0 && <p>No matching datasets.</p>}
            </nav>
            <nav aria-label="Shared data selection">
              <h4>Shared data the script reads <span className="data-workspace-count">{nav.counts.shared}</span></h4>
              {shown.shared.map(item => (
                <DataWorkspaceNavButton
                  key={item.key}
                  item={item}
                  current={selection.section === 'shared' && selection.sharedAlias === item.alias}
                  onClick={() => {
                    setActiveSection('shared')
                    setActiveSharedAlias(item.alias ?? null)
                  }}
                />
              ))}
              {nav.shared.length === 0 ? <p>This script reads no shared data.</p> : shown.shared.length === 0 && <p>No matching shared data.</p>}
            </nav>
          </div>
          <div className="parameter-workspace-detail">
            {selection.section === 'parameters' && (
              <>
        <div className="editor-dialog-header">
          <div className="parameter-data-selected-heading">
            <h3 className="panel-title">
              <span>{headerDetails.title}</span>
              {headerDetails.typeChip && <span className="ux-type-chip">{headerDetails.typeChip}</span>}
              {headerDetails.token && (
                <button
                  type="button"
                  className="parameter-token-copy-chip"
                  title="Copy parameter token"
                  onClick={() => {
                    void navigator.clipboard?.writeText(headerDetails.token)
                    setCopiedToken(true)
                  }}
                >
                  {copiedToken ? 'Copied' : headerDetails.token}
                </button>
              )}
            </h3>
            <p className="editor-dialog-subtitle">
              {headerDetails.details.join(' · ')}
              {headerDetails.inlineStats && <span className="parameter-header-stats">{` · ${headerDetails.inlineStats}`}</span>}
              {headerDetails.hasDataRows && activeDetailTab !== 'data' && (
                <>
                  {' '}
                  <button type="button" className="link-button" onClick={() => handleDetailTabChange('data')}>View rows →</button>
                </>
              )}
            </p>
          </div>
          {!readOnly && selectedParameter && props.onRemoveParameter && (
            <div className="parameter-dialog-actions">
              <button type="button" className="btn btn-sm btn-danger" onClick={() => void requestRemoveParameter(selectedParameter.name, selectedParameterIdx ?? undefined)}>Delete parameter</button>
            </div>
          )}
          {onClose && (
            <div className="parameter-dialog-actions">
              <button className="btn btn-sm btn-ghost" onClick={onClose}>Close</button>
            </div>
          )}
        </div>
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
            readOnly={readOnly}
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
            rawDrafts={rawDrafts}
            onRawDraftChange={updateRawDraftForSource}
            onUpdateParameter={(field, value) => {
              if (selectedParameterIdx === null) return
              onUpdateParameter(selectedParameterIdx, field, value)
              if (field === 'data_source') {
                onSelectDataSource(findDataSourceIndexByName(script.data_sources, String(value || '')))
              }
            }}
            selectedParameterIdx={selectedParameterIdx}
            selectedParameter={selectedParameter}
            script={script}
          />
        </div>
              </>
            )}
            {selection.section === 'datasets' && (
              selection.datasetIndex === null
                ? (
                  <EmptyState
                    title="No datasets yet."
                    hint="A dataset is a table of rows stored in this script."
                    action={props.onAddDataset && <button type="button" className="btn btn-sm btn-primary" disabled={readOnly} onClick={props.onAddDataset}>Add dataset</button>}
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
                      onSelectParameter(index)
                      onSelectDataSource(findDataSourceIndexByName(script.data_sources, script.parameters?.[index]?.data_source))
                    }}
                  />
                )
            )}
            {selection.section === 'shared' && (
              !selection.sharedAlias || !sharedDetail
                ? (
                  <EmptyState
                    title="No shared data yet."
                    hint="Steps that read {{data.alias.column}} from a name this script does not hold, and table steps, appear here."
                  />
                )
                : sharedDetail(selection.sharedAlias)
            )}
          </div>
        </div>
        {!readOnly && showAddParameterDialog && (
          <AddParameterDialog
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
          />
        )}
      </div>
  )

  if (variant === 'document') return dialog

  return (
    <DialogLayer><div className="editor-dialog-backdrop" {...(onClose ? dialogBackdropProps(onClose) : {})}>
      <div>
        {dialog}
      </div>
    </div></DialogLayer>
  )
}

interface AddParameterDialogProps {
  canDeepScan?: boolean
  deepScanning?: boolean
  onClose: () => void
  onCreateParameter: (request: CreateParameterRequest) => void
  onDeepScan?: () => void
  onScanAutoParameters?: () => void
  script: ScriptData
}

function AddParameterDialog({
  canDeepScan,
  deepScanning,
  onClose,
  onCreateParameter,
  onDeepScan,
  onScanAutoParameters,
  script,
}: AddParameterDialogProps) {
  const dialogRef = useEditorDialogRef(onClose)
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

  const parameterType = draft.type || 'list'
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
      const rowType = nextType === 'file' || nextType === 'list'
      const importedColumns = importedSource ? dataSourceColumns(importedSource).filter(Boolean) : []
      const base = {
        name: prev.name,
        type: nextType,
        update: prev.update,
        ...(rowType
          ? {
            data_source: prev.data_source || importedSource?.name,
            column: prev.column || (importedSource ? (importedColumns[0] || '') : undefined),
          }
          : {}),
      } as ParameterConfig
      return pruneParameterForType(applyParameterTypeDefaults(base, nextType), catalog)
    })
  }

  const applyDraftPatch = (patch: ParameterPatch) => setDraft(prev => {
    const next: ParameterConfig = { ...prev, ...patch } as ParameterConfig
    if ('data_source' in patch && typeof patch.data_source === 'string') {
      const allSources = importedSource ? [...existingSources, importedSource] : existingSources
      const index = findDataSourceIndexByName(allSources, patch.data_source)
      const columns = index !== null && allSources[index] ? dataSourceColumns(allSources[index]).filter(Boolean) : []
      if (columns.length && !columns.includes(next.column || '')) next.column = columns[0]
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
        const nextType = prev.type === 'file' || prev.type === 'list' ? prev.type : 'file'
        return pruneParameterForType({
          ...applyParameterTypeDefaults({ ...prev, type: nextType }, nextType),
          type: nextType,
          data_source: uniqueSourceName,
          column: firstColumn,
        }, catalog)
      })
    } catch {
      setFileError('Failed to read parameter data file.')
    }
  }

  const handleClearImportedFile = () => {
    setImportedFileName('')
    setImportedSource(null)
    setFileError('')
    setDraft(prev => ({
      ...prev,
      data_source: undefined,
      column: undefined,
    }))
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
    <DialogLayer>
      <div className="editor-dialog-backdrop parameter-choice-backdrop" {...dialogBackdropProps(onClose)}>
        <div
          ref={dialogRef}
          className="editor-dialog parameter-choice-dialog add-parameter-dialog"
          role="dialog"
          aria-modal="true"
          aria-labelledby="add-parameter-dialog-title"
        >
          <div className="editor-dialog-header">
            <div>
              <h3 id="add-parameter-dialog-title" className="panel-title">Add parameter</h3>
              <p className="editor-dialog-subtitle">
                Configure parameter type, runtime behavior, data file mapping, or scan the script for parameter candidates.
              </p>
            </div>
            <button type="button" className="btn btn-sm btn-ghost" onClick={onClose}>Close</button>
          </div>
          <div className="editor-dialog-body add-parameter-dialog-body">
            <section className="parameter-info-group add-parameter-section">
              <div className="add-parameter-section-header">
                <h4 className="parameter-info-group-title">Identity and type</h4>
                <span className="cell-mono">{`{{param.${resolvedName}}}`}</span>
              </div>
              <div className="parameter-settings-grid">
                <label>
                  <span>Parameter name</span>
                  <input
                    aria-label="Parameter name"
                    value={draft.name}
                    onChange={event => setDraft(prev => ({ ...prev, name: sanitizeVarName(event.target.value) }))}
                    placeholder={defaultParameterName}
                  />
                </label>
                <label>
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
                <h4 className="parameter-info-group-title">Data file</h4>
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
                          {sourceSummary ? ` · ${sourceSummary.rows} row${sourceSummary.rows === 1 ? '' : 's'} · ${sourceSummary.columns} column${sourceSummary.columns === 1 ? '' : 's'}` : ''}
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
              parameterNames={[]}
              readOnlyFields={importedSource ? ['data_source'] : undefined}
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
          </div>
          <div className="editor-dialog-footer add-parameter-dialog-footer">
            <button type="button" className="btn btn-sm btn-ghost" onClick={onClose}>Cancel</button>
            <button type="button" className="btn btn-sm btn-primary" onClick={handleSubmit}>Create parameter</button>
          </div>
        </div>
      </div>
    </DialogLayer>
  )
}

interface ParameterDataDetailProps {
  onInspectUsage?: (path: string, parameterName?: string, line?: number) => void
  onShowUsesInSource?: (name: string) => void
  onOpenDataset?: () => void
  dataEditorMode: Record<number, 'grid' | 'raw'>
  dataSourceHistory: Record<number, DataSourceHistory>
  onAddDataColumn: (idx: number) => void
  onAddDataRow: (idx: number) => void
  onAddParameter: () => void
  onApplyDedupeHeaders: (idx: number) => void
  onApplyFillHeaders: (idx: number) => void
  onApplyNormalizeRows: (idx: number) => void
  onAutoFixDataSource: (idx: number) => void
  onExportDataSourceFile: (source: DataSourceConfig, idx: number) => void
  onImportDataSourceFile: (idx: number, file: File | null) => void
  onRedoDataSource: (idx: number) => void
  onRemoveDataColumn: (idx: number, colIdx: number) => void
  onRemoveDataRow: (idx: number, rowIdx: number) => void
  onToggleDataEditorMode: (idx: number) => void
  onUndoDataSource: (idx: number) => void
  onUpdateDataCell: (idx: number, rowIdx: number, colIdx: number, value: string) => Promise<boolean | string | void> | boolean | string | void
  onUpdateDataColumnName: (idx: number, colIdx: number, value: string) => Promise<boolean | string | void> | boolean | string | void
  onPasteDataCells?: (idx: number, paste: DataGridPaste) => Promise<boolean | string | void> | boolean | string | void
  rawDrafts?: Record<string, DatasetRawDraft>
  onRawDraftChange?: (sourceName: string, draft: DatasetRawDraft | null) => void
  onUpdateDataSource: (idx: number, field: keyof DataSourceConfig, value: unknown, trackHistory?: boolean) => void
  onUpdateParameter: (field: keyof ParameterConfig, value: unknown) => void
  script: ScriptData
  selectedParameter: ParameterConfig | null
  selectedParameterIdx: number | null
  readOnly?: boolean
  detailTab?: ParameterDetailTab
  onDetailTabChange?: (tab: ParameterDetailTab) => void
}

function ParameterDataDetail({
  onInspectUsage,
  onShowUsesInSource,
  onOpenDataset,
  dataEditorMode,
  dataSourceHistory,
  onAddDataColumn,
  onAddDataRow,
  onAddParameter,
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
  onUpdateParameter,
  script,
  selectedParameter,
  selectedParameterIdx,
  readOnly = false,
  detailTab: controlledDetailTab,
  onDetailTabChange,
}: ParameterDataDetailProps) {
  const [internalDetailTab, setInternalDetailTab] = useState<ParameterDetailTab>(() => (readOnly ? 'data' : 'info'))
  const [userChoseDetailTab, setUserChoseDetailTab] = useState(false)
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
          Select a parameter from the Parameters sidebar, or add one to start configuring runtime data.
        </div>
        <button type="button" className="btn btn-sm btn-primary" disabled={readOnly} onClick={onAddParameter}>+ Add parameter</button>
      </div>
    )
  }

  const parameterType = selectedParameter.type || 'list'
  const parameterName = selectedParameter.name || `Parameter ${selectedParameterIdx + 1}`
  const isDataBacked = parameterType === 'file' || parameterType === 'list'
  const selectedSourceIndex = isDataBacked
    ? findDataSourceIndexByName(script.data_sources, selectedParameter.data_source)
    : null
  const selectedSource = selectedSourceIndex !== null ? script.data_sources?.[selectedSourceIndex] || null : null
  const selectedParsed = selectedSource ? parseInlineData(selectedSource) : null
  const selectedSourceSummary = selectedSource ? summarizeInlineData(selectedSource) : null
  const selectedSourceWarnings = selectedSource ? validateInlineData(selectedSource) : []
  const selectedColumnIndexes = selectedParsed ? getParameterDataColumnIndexes(selectedParameter, selectedParsed.columns) : []
  const externalSourceReference = getExternalDataSourceReference(selectedSource)
  const hasInlineListValues = parameterType === 'list' && (selectedParameter.values?.length || 0) > 0 && !selectedParameter.data_source?.trim()

  const renderDataSourceDetail = () => {
    if (!isDataBacked) return null
    if (hasInlineListValues) {
      return (
        <div className="parameter-empty-state">
          {parameterName} uses inline list values. Edit those values in the Data mapping section above.
        </div>
      )
    }
    if (!selectedParameter.data_source?.trim()) {
      return (
        <div className="parameter-empty-state">
          {parameterName} is not mapped to a data source yet. Set Data source and Column above to display file data.
        </div>
      )
    }
    if (selectedSource && !isDelimitedDataSource(selectedSource)) {
      return <div className="parameter-empty-state">{selectedSource.type.toUpperCase()} data is read-only here. Edit this data source in the DSL tab.</div>
    }
    if (!selectedSource || selectedSourceIndex === null || !selectedParsed || !selectedSourceSummary) {
      return (
        <div className="parameter-empty-state">
          The mapped data source for {parameterName} could not be found. Update the Data source field above.
        </div>
      )
    }
    if (externalSourceReference) {
      return (
        <div className="parameter-empty-state">
          Data lives in <span className="cell-mono">{externalSourceReference}</span>; contents are not available for preview.
        </div>
      )
    }
    if (selectedColumnIndexes.length === 0) {
      return (
        <div className="parameter-empty-state">
          {parameterName} is mapped to {selectedParameter.data_source}, but its Column does not match this file. Update the Column field above.
        </div>
      )
    }

    return (
      <div className="parameter-data-selected-view">
        <p className="parameter-scope-note">
          Shared dataset: {selectedSource.name}. Edits affect {(script.parameters || []).filter(parameter => normalizeParameterDataLookup(parameter.data_source) === normalizeParameterDataLookup(selectedSource.name)).length} parameters. Selected column: <strong>{selectedParameter.column}</strong>.{' '}
          {onOpenDataset && (
            <button type="button" className="link-button" onClick={onOpenDataset}>Open the dataset</button>
          )}
        </p>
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
      {readOnly && <ParameterValuePreview key={selectedParameterIdx} script={script} name={parameterName} />}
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
        const dslRanges = buildDslDocument({ script }).ranges
        const usages = parameterUsages(script, parameterName).map(usage => ({
          ...usage,
          actionName: parameterUsageActionName(script, usage.path),
          line: lineRangeForTargetPath(dslRanges, `script.${usage.path}`)?.startLine,
        }))
        return (
          <section role="tabpanel" aria-label="Parameter usage">
            <h4>Usage of <code>{`{{param.${parameterName}}}`}</code></h4>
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
                                onClick={inspect}
                              >
                                <code>{usage.path}</code>
                              </button>
                            ) : (
                              <code>{usage.path}</code>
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
        {!readOnly && <ParameterValuePreview key={selectedParameterIdx} script={script} name={parameterName} />}
        <ParameterInfoPanel
          readOnly={readOnly}
          dataSources={script.data_sources || []}
          onOpenDataset={onOpenDataset}
          onUpdateParameter={onUpdateParameter}
          parameter={selectedParameter}
          parameters={script.parameters || []}
          selectedParameterIdx={selectedParameterIdx}
          selectedSource={selectedSource}
          selectedSourceIndex={selectedSourceIndex}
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
  dataSources: DataSourceConfig[]
  onOpenDataset?: () => void
  onUpdateParameter: (field: keyof ParameterConfig, value: unknown) => void
  parameter: ParameterConfig
  parameters?: ParameterConfig[]
  selectedParameterIdx: number | null
  selectedSource: DataSourceConfig | null
  selectedSourceIndex: number | null
  readOnly?: boolean
}

function ParameterInfoPanel({
  dataSources,
  onOpenDataset,
  onUpdateParameter,
  parameter,
  parameters = [],
  selectedParameterIdx,
  selectedSource,
  selectedSourceIndex,
  readOnly = false,
}: ParameterInfoPanelProps) {
  const { catalog } = useDslParameterCatalog()
  const parameterType = parameter.type || 'list'
  const isDataBacked = parameterType === 'file' || parameterType === 'list'
  const sameLineOptions = getSameLineParameterOptions(parameters, selectedParameterIdx)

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
                <dd>{selectedSource?.name || parameter.data_source || '—'}</dd>
              </div>
              <div>
                <dt>Column</dt>
                <dd>{parameter.column || '—'}</dd>
              </div>
              <div>
                <dt>Selection</dt>
                <dd>{formatParameterChoiceLabel('selection', parameter.selection || selectedSource?.strategy || 'sequential')}</dd>
              </div>
              <div>
                <dt>Update cadence</dt>
                <dd>{formatParameterChoiceLabel('update', parameter.update || 'each_iteration')}</dd>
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
          columnsForSource={dataSourceColumns}
          nameControl={<ParameterRenameInput key={parameter.name} name={parameter.name} disabled={readOnly} onRename={name => onUpdateParameter('name', name)} />}
          onChange={patch => {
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
    <div className="parameter-draft-panel">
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
        <label>
          <span>Name</span>
          <input
            value={draft.requestedName}
            onChange={event => onUpdateParameterDraftName(event.target.value)}
            placeholder="param_name"
          />
        </label>
        <label>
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
