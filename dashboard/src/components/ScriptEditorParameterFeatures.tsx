import { ParameterValuePreview } from './ParameterValuePreview'
import ParameterAllocationPreview from './ParameterAllocationPreview'
import ParameterRenameInput from './ParameterRenameInput'
import { hasHeaderRow, isDelimitedDataSource } from './inlineDataCodec'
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
import { Fragment, useEffect, useMemo, useRef, useState, type MouseEvent as ReactMouseEvent, type ReactNode } from 'react'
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
  type JsonStringOccurrence,
} from './scriptEditorUtils'
import {
  PARAMETER_CHOICE_DEFINITIONS,
  type MutableParameterChoiceField,
  type ParameterChoiceDefinition,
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
  ParameterCandidate,
} from './scriptEditorState'
import {
  findDataSourceIndexByName,
  findFirstParameterIndexByDataSource,
  normalizeParameterDataLookup,
} from './scriptEditorImportModel'
import {
  formatDataSourceColumnLabel,
  getParameterDataColumnIndexes,
  getSameLineParameterOptions,
  getSameLineParameterSelectOptions,
  type ParameterSameLineOption,
  type ParameterSourceMergeSummary,
  rawDraftKey,
} from './scriptEditorParameterDataModel'
import { ParameterDataEditor, type DatasetRawDraft } from './ScriptEditorParameterDataSources'
import { useEditorDialogRef } from './useEditorDialogRef'

type ScriptData = ScriptDefinition
type DataSourceConfig = ScriptDataSource
type ParameterConfig = ScriptParameterDefinition

export interface JsonParameterOccurrenceReviewState {
  draft: ActionEditorParameterDraft
  occurrences: JsonStringOccurrence[]
}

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
      token: '',
      details: ['Select a parameter from the Parameters sidebar.'],
    }
  }

  const parameterType = selectedParameter.type || 'list'
  const parameterName = selectedParameter.name || `Parameter ${selectedParameterIdx + 1}`
  const selectedSourceIndex = parameterType === 'file' || parameterType === 'list'
    ? findDataSourceIndexByName(script.data_sources, selectedParameter.data_source)
    : null
  const selectedSource = selectedSourceIndex !== null ? script.data_sources?.[selectedSourceIndex] || null : null
  const fileName = getDataSourceFileName(selectedSource)
  const details = [
    fileName,
    selectedSource?.name && selectedSource.name !== fileName ? `Source ${selectedSource.name}` : '',
    selectedParameter.column ? `Column ${selectedParameter.column}` : '',
  ].filter(Boolean)

  if (details.length === 0) {
    details.push(formatParameterChoiceLabel('type', parameterType))
  }

  return {
    title: `Parameter: ${parameterName}`,
    token: selectedParameter.name ? `{{param.${selectedParameter.name}}}` : '',
    details,
  }
}

export interface CreateParameterRequest {
  parameter: ParameterConfig
  importedDataSource?: DataSourceConfig | null
}

export interface ParameterDataDialogProps {
  section?: DataWorkspaceSection
  onSectionChange?: (section: DataWorkspaceSection) => void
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
  /** Deletes the named parameter. The dialog confirms first when it is referenced. */
  onRemoveParameter?: (name: string) => void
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
  return (
    <button type="button" aria-current={current ? 'true' : undefined} onClick={onClick}>
      <strong>{item.label}</strong>
      <small>{item.subtitle}</small>
      {item.badge && <small role="status">{item.badge}</small>}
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
} = props
  const [showAddParameterDialog, setShowAddParameterDialog] = useState(false)
  const [internalSection, setInternalSection] = useState<DataWorkspaceSection>('parameters')
  const [internalSharedAlias, setInternalSharedAlias] = useState<string | null>(null)
  const [userChoseSection, setUserChoseSection] = useState(false)
  const [parameterSearch, setParameterSearch] = useState('')
  const [rawDrafts, setRawDrafts] = useState<Record<string, DatasetRawDraft>>({})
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
  const requestRemoveParameter = async (name: string) => {
    const impact = parameterRemovalImpact(script, name)
    if (impact.stepPaths.length > 0 || impact.sameRowParameters.length > 0) {
      const used = [
        impact.stepPaths.length ? `${plural(impact.stepPaths.length, 'step field')} (${impact.stepPaths.slice(0, 3).join(', ')}${impact.stepPaths.length > 3 ? ', …' : ''})` : '',
        impact.sameRowParameters.length ? `the same-row setting of ${impact.sameRowParameters.join(', ')}` : '',
      ].filter(Boolean).join(' and ')
      const accepted = await confirmAction(`"${name}" is used by ${used}. Those references will stop resolving until you fix them. Undo structural edit restores the parameter.`, { title: 'Delete parameter?', confirmLabel: 'Delete parameter', destructive: true })
      if (!accepted) return
    }
    latestProps.current.onRemoveParameter?.(name)
  }
  const selectedParameter = selectedParameterIdx !== null ? script.parameters?.[selectedParameterIdx] || null : null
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

  useEffect(() => {
    const sources = script.data_sources || []
    setRawDrafts(current => {
      let changed = false
      const next: Record<string, DatasetRawDraft> = {}
      for (const [key, draft] of Object.entries(current)) {
        const source = sources.find(candidate => rawDraftKey(candidate.name) === key)
        const currentSourceBase = source ? (source.inline_data || '') : null
        const expectedSourceBase = draft.sourceBase ?? draft.base
        if (!source || currentSourceBase !== expectedSourceBase || draft.value === draft.base) {
          changed = true
          continue
        }
        next[key] = draft
      }
      return changed ? next : current
    })
  }, [script.data_sources])

  const unreviewedRawDatasets = useMemo(() => {
    const sources = script.data_sources || []
    const dirty = new Set<number>()
    sources.forEach((source, idx) => {
      const key = rawDraftKey(source.name)
      if (!key) return
      const draft = rawDrafts[key]
      if (draft && (source.inline_data || '') === (draft.sourceBase ?? draft.base) && draft.value !== draft.base) {
        dirty.add(idx)
      }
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
          <div><h3>Data and parameters</h3><p>Define parameters, edit this script&apos;s datasets, and see the shared data its scenarios supply.</p></div>
          <div className="parameter-workspace-actions">
            <button type="button" className="btn btn-sm btn-secondary" disabled={readOnly || !props.canUndoStructure} onClick={props.onUndoStructure}>Undo structural edit</button>
            <button type="button" className="btn btn-sm btn-primary" disabled={readOnly} onClick={openAddParameterModal}>+ Add Parameter</button>
            {props.onAddDataset && (
              <button type="button" className="btn btn-sm btn-secondary" disabled={readOnly} onClick={() => { props.onAddDataset!(); setActiveSection('datasets') }}>
                Add dataset
              </button>
            )}
            {props.onMergeSources && <button type="button" className="btn btn-sm btn-secondary" disabled={readOnly || !props.mergeSummary?.canMerge} onClick={props.onMergeSources}>Merge compatible sources</button>}
            {props.toolbarActions}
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
              {headerDetails.token && <span className="cell-mono">{headerDetails.token}</span>}
            </h3>
            <p className="editor-dialog-subtitle">{headerDetails.details.join(' · ')}</p>
          </div>
          {selectedParameter && props.onRemoveParameter && (
            <div className="parameter-dialog-actions">
              <button type="button" className="btn btn-sm btn-danger" disabled={readOnly} onClick={() => void requestRemoveParameter(selectedParameter.name)}>Delete parameter</button>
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
      const base = {
        name: prev.name,
        type: nextType,
        update: prev.update,
        ...(rowType ? { data_source: prev.data_source, column: prev.column } : {}),
      } as ParameterConfig
      return pruneParameterForType(applyParameterTypeDefaults(base, nextType), catalog)
    })
  }

  const applyDraftPatch = (patch: ParameterPatch) => setDraft(prev => {
    const next: ParameterConfig = { ...prev, ...patch } as ParameterConfig
    if ('data_source' in patch && typeof patch.data_source === 'string') {
      const allSources = importedSource ? [...existingSources, importedSource] : existingSources
      const index = findDataSourceIndexByName(allSources, patch.data_source)
      const columns = index !== null && allSources[index] ? parseInlineData(allSources[index]).columns : []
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
      const parsed = parseInlineData(nextSource)
      const firstColumn = parsed.columns[0] || ''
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
    const parsed = parseInlineData(nextSource)
    setImportedSource(nextSource)
    setDraft(prev => ({
      ...prev,
      column: parsed.columns.includes(prev.column || '') ? prev.column : (parsed.columns[0] || ''),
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
                      Auto Params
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
                      {deepScanning ? 'Scanning…' : 'Deep Scan'}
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
}: ParameterDataDetailProps) {
  const [detailTab, setDetailTab] = useState<'info' | 'data' | 'usage'>('info')
  if (!selectedParameter || selectedParameterIdx === null) {
    return (
      <div className="parameter-detail-panel empty">
        <div className="parameter-empty-state">
          Select a parameter from the Parameters sidebar, or add one to start configuring runtime data.
        </div>
        <button type="button" className="btn btn-sm btn-primary" disabled={readOnly} onClick={onAddParameter}>+ Add Parameter</button>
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
          {parameterName} uses inline list values. Edit those values in the Data Mapping section above.
        </div>
      )
    }
    if (!selectedParameter.data_source?.trim()) {
      return (
        <div className="parameter-empty-state">
          {parameterName} is not mapped to a data source yet. Set Data Source and Column above to display file data.
        </div>
      )
    }
    if (selectedSource && !isDelimitedDataSource(selectedSource)) {
      return <div className="parameter-empty-state">{selectedSource.type.toUpperCase()} data is read-only here. Edit this data source in the DSL tab.</div>
    }
    if (!selectedSource || selectedSourceIndex === null || !selectedParsed || !selectedSourceSummary) {
      return (
        <div className="parameter-empty-state">
          The mapped data source for {parameterName} could not be found. Update the Data Source field above.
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

  const activeTab = detailTab === 'usage' ? 'usage' : detailTab === 'data' && isDataBacked ? 'data' : 'info'

  return (
    <div className="parameter-detail-panel">
      {(
        <TabList className="parameter-detail-tabs" role="tablist" aria-label="Parameter detail tabs" onKeyDown={handleTabKey}>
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
        <ParameterValuePreview key={selectedParameterIdx} script={script} name={parameterName} />
        <ParameterInfoPanel
          readOnly={readOnly}
          columnIndexes={selectedColumnIndexes}
          dataSources={script.data_sources || []}
          onOpenDataset={onOpenDataset}
          onUpdateParameter={onUpdateParameter}
          parameter={selectedParameter}
          parameters={script.parameters || []}
          parsed={selectedParsed}
          selectedParameterIdx={selectedParameterIdx}
          selectedSource={selectedSource}
          selectedSourceIndex={selectedSourceIndex}
          summary={selectedSourceSummary}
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
  columnIndexes: number[]
  dataSources: DataSourceConfig[]
  onOpenDataset?: () => void
  onUpdateParameter: (field: keyof ParameterConfig, value: unknown) => void
  parameter: ParameterConfig
  parameters?: ParameterConfig[]
  parsed: { columns: string[]; rows: string[][] } | null
  selectedParameterIdx: number | null
  selectedSource: DataSourceConfig | null
  selectedSourceIndex: number | null
  summary: { rows: number; columns: number } | null
  readOnly?: boolean
}

function ParameterInfoPanel({
  columnIndexes,
  dataSources,
  onOpenDataset,
  onUpdateParameter,
  parameter,
  parameters = [],
  parsed,
  selectedParameterIdx,
  selectedSource,
  selectedSourceIndex,
  summary,
  readOnly = false,
}: ParameterInfoPanelProps) {
  const { catalog } = useDslParameterCatalog()
  const parameterType = parameter.type || 'list'
  const isDataBacked = parameterType === 'file' || parameterType === 'list'
  const hasSource = Boolean(selectedSource && selectedSourceIndex !== null)
  const delimited = isDelimitedDataSource(selectedSource)
  const showsStats = isDataBacked && hasSource && Boolean(parsed && summary)
  const statsUnavailable = Boolean(getExternalDataSourceReference(selectedSource)) || !delimited
  const uniqueCount = parsed ? countUniqueColumnValues(parsed, columnIndexes) : 0
  const mappedColumnLabel = parsed && columnIndexes.length
    ? columnIndexes.map(idx => formatDataSourceColumnLabel(parsed.columns[idx], idx)).join(', ')
    : '—'
  const sourceFileLabel = selectedSource?.path || selectedSource?.storage_ref || selectedSource?.staged_asset || selectedSource?.name || parameter.data_source || '—'
  const sameLineOptions = getSameLineParameterOptions(parameters, selectedParameterIdx)

  return (
    <div className="parameter-info-panel">
      <ParameterForm
        mode="author"
        disabled={readOnly}
        parameter={parameter}
        catalog={catalog}
        dataSources={dataSources}
        parameterNames={sameLineOptions.map(option => option.value)}
        columnsForSource={source => parseInlineData(source).columns}
        nameControl={<ParameterRenameInput key={parameter.name} name={parameter.name} disabled={readOnly} onRename={name => onUpdateParameter('name', name)} />}
        onChange={patch => {
          for (const [field, value] of Object.entries(patch)) {
            onUpdateParameter(field as keyof ParameterConfig, value)
          }
        }}
      />

      <section className="parameter-info-group" aria-label="Reference">
        <h5 className="parameter-info-group-title">Reference</h5>
        <table className="parameter-info-table">
          <tbody>
            <tr>
              <th scope="row">Template token</th>
              <td><span className="parameter-info-readonly cell-mono">{parameter.name ? `{{param.${parameter.name}}}` : 'Name this parameter to generate a template token'}</span></td>
            </tr>
            {isDataBacked && (
              <tr>
                <th scope="row">Source file</th>
                <td><span className="parameter-info-readonly cell-mono">{sourceFileLabel}</span></td>
              </tr>
            )}
          </tbody>
        </table>
      </section>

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
      {showsStats && (
        <section className="parameter-info-group">
          <h5 className="parameter-info-group-title">Data Statistics</h5>
          <table className="parameter-info-table parameter-info-stats-table">
            <tbody>
              <tr><th scope="row">Record Count</th><td className="cell-mono parameter-info-stat-value">{statsUnavailable ? '—' : (summary?.rows ?? 0)}</td></tr>
              <tr><th scope="row">Distinct mapped values</th><td className="cell-mono parameter-info-stat-value">{statsUnavailable ? '—' : uniqueCount}</td></tr>
              <tr><th scope="row">Columns</th><td className="cell-mono parameter-info-stat-value">{statsUnavailable ? '—' : (summary?.columns ?? 0)}</td></tr>
              <tr><th scope="row">Mapped Column</th><td className="cell-mono">{mappedColumnLabel}</td></tr>
            </tbody>
          </table>
        </section>
      )}
    </div>
  )
}

interface ParameterSidebarProps {
  mergeSummary: ParameterSourceMergeSummary
  onAddParameter: () => void
  onMergeParameterSources: () => void
  onSelectParameter: (idx: number) => void
  parameters: ParameterConfig[]
  selectedParameterIdx: number | null
}

export function ParameterSidebar({
  mergeSummary,
  onAddParameter,
  onMergeParameterSources,
  onSelectParameter,
  parameters,
  selectedParameterIdx,
}: ParameterSidebarProps) {
  const groups = useMemo(() => {
    const orderedTypes = PARAMETER_CHOICE_DEFINITIONS.type.options.map(option => option.value)
    const typeLabels = new Map(PARAMETER_CHOICE_DEFINITIONS.type.options.map(option => [option.value, option.label]))
    const grouped = new Map<string, Array<{ index: number; parameter: ParameterConfig }>>()
    parameters.forEach((parameter, index) => {
      const type = parameter.type || 'list'
      const bucket = grouped.get(type) || []
      bucket.push({ index, parameter })
      grouped.set(type, bucket)
    })
    const knownGroups = orderedTypes
      .map(type => ({ type, label: typeLabels.get(type) || type, parameters: grouped.get(type) || [] }))
      .filter(group => group.parameters.length > 0)
    const unknownGroups = Array.from(grouped.entries())
      .filter(([type]) => !orderedTypes.includes(type))
      .map(([type, items]) => ({ type, label: type, parameters: items }))
    return [...knownGroups, ...unknownGroups]
  }, [parameters])

  return (
    <div className="utility-card parameter-sidebar-card">
      <div className="utility-card-header">
        <strong>Parameters</strong>
      </div>
      <div className="parameter-sidebar-actions">
        <button type="button" className="btn btn-sm btn-primary" onClick={onAddParameter}>+ Add Parameter</button>
        <button
          className="btn btn-sm btn-ghost"
          disabled={!mergeSummary.canMerge}
          onClick={onMergeParameterSources}
          title={mergeSummary.canMerge
            ? `Merge ${mergeSummary.sourceCount} source files for ${mergeSummary.parameterCount} parameters`
            : 'Requires at least two compatible .dat or .csv sources with equal row counts and no unbound or directly referenced columns'}
          type="button"
        >
          Merge Source Files
        </button>
      </div>
      {parameters.length === 0 ? (
        <div className="utility-empty-state">No parameters defined yet.</div>
      ) : (
        <div className="parameter-sidebar-list" role="listbox" aria-label="Parameters">
          {groups.map(group => (
            <section className="parameter-sidebar-group" key={group.type}>
              <div className="parameter-sidebar-group-title">
                <strong>{group.label}</strong>
                <span>{group.parameters.length}</span>
              </div>
              {group.parameters.map(({ index, parameter }) => {
                const selected = selectedParameterIdx === index
                const parameterName = parameter.name || `Parameter ${index + 1}`
                const sourceSummary = parameter.type === 'file' || parameter.type === 'list'
                  ? [parameter.data_source, parameter.column].filter(Boolean).join(' / ') || 'No source mapped'
                  : summarizeParameterSettings(parameter)
                return (
                  <button
                    type="button"
                    className={`parameter-sidebar-item ${selected ? 'selected' : ''}`}
                    aria-selected={selected}
                    key={`${parameterName}-${index}`}
                    onClick={() => onSelectParameter(index)}
                    role="option"
                  >
                    <span>
                      <strong>{parameterName}</strong>
                      <small>{sourceSummary}</small>
                    </span>
                    <span className="cell-mono">{parameter.name ? `{{param.${parameter.name}}}` : 'unnamed'}</span>
                  </button>
                )
              })}
            </section>
          ))}
        </div>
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
          <strong style={{ display: 'block', marginBottom: 4 }}>Parameterize Selection</strong>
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

interface AutoParameterizationSidebarProps {
  activeCandidateId: string | null
  activeOccurrenceIndex: number
  activeOccurrenceLabel: string
  candidateMatchCount: number
  onApplyAutoParameterization: () => void
  onNextOccurrence: () => void
  onPreviousOccurrence: () => void
  onSelectCandidate: (id: string) => void
  onUpdateParameterCandidate: (id: string, patch: Partial<ParameterCandidate>) => void
  parameterCandidates: ParameterCandidate[]
  seedRows: number
  onSeedRowsChange: (rows: number) => void
}

interface SelectedParameterDetailsProps {
  parameter: ParameterConfig
  referenceLines: number[]
  usages?: { path: string; label?: string; line: number }[]
  dataInfo: { fileName: string; rows: number | null; unique: number | null } | null
  onJumpToLine: (line: number, path?: string) => void
  onEditInDataTab: () => void
}

export function SelectedParameterDetails({ parameter, referenceLines, usages, dataInfo, onJumpToLine, onEditInDataTab }: SelectedParameterDetailsProps) {
  return <section className="selected-parameter-details" aria-label={`Parameter ${parameter.name}`}>
    <h3 tabIndex={-1} data-inspector-focus>{parameter.name} <small>{parameter.type}</small></h3>
    <p>Current draft definition</p>
    <dl className="sidebar-definition">
      <dt>Value source</dt><dd>{parameter.data_source ? `${parameter.data_source}.${parameter.column || ''}` : parameter.values?.length ? `${parameter.values.length} inline values` : `${parameter.type} generator`}</dd>
      <dt>Refresh cadence</dt><dd>{parameter.update === 'once' ? 'Once per virtual user' : parameter.update === 'each_occurrence' ? 'Every template reference' : 'Each iteration'}</dd>
      <dt>Allocation</dt><dd>{parameter.same_line_as ? `Same row as ${parameter.same_line_as}` : parameter.selection || 'Sequential'}</dd>
      {dataInfo && <><dt>Dataset</dt><dd>{dataInfo.fileName}{dataInfo.rows !== null ? ` · ${dataInfo.rows} rows` : ''}</dd></>}
    </dl>
    <button type="button" className="btn btn-sm btn-primary" onClick={onEditInDataTab}>Edit in Parameters →</button>
    <h4>Usages ({referenceLines.length})</h4>
    {!referenceLines.length && <p>No references in the current source.</p>}
    {(usages?.length ? usages : referenceLines.map(line => ({ line, path: 'Full script', label: 'Full script' }))).map(({ line, path, label }, index) => <button key={`${path}:${index}`} type="button" className="selected-parameter-ref" onClick={() => onJumpToLine(line, path)} aria-label={`Open ${parameter.name} usage in ${path} at line ${line}`}>{label || path} · line {line}</button>)}
  </section>
}

export function AutoParameterizationSidebar({
  activeCandidateId,
  activeOccurrenceIndex,
  activeOccurrenceLabel,
  candidateMatchCount,
  onApplyAutoParameterization,
  onNextOccurrence,
  onPreviousOccurrence,
  onSelectCandidate,
  onUpdateParameterCandidate,
  parameterCandidates,
  seedRows,
  onSeedRowsChange,
}: AutoParameterizationSidebarProps) {
  const selectedCount = parameterCandidates.filter(candidate => candidate.selected && sanitizeVarName(candidate.varName).length > 0).length
  const activeCandidate = parameterCandidates.find(candidate => candidate.id === activeCandidateId) || parameterCandidates[0] || null
  const occurrenceCount = activeCandidate?.occurrences.length || 0

  if (parameterCandidates.length === 0) {
    return (
      <div className="utility-card auto-parameter-sidebar-card">
        <div className="utility-card-header">
          <strong>Suggested Fields</strong>
          <span>0</span>
        </div>
        <div className="utility-empty-state">
          No strong parameterization candidates were detected.
        </div>
      </div>
    )
  }

  return (
    <div className="auto-parameter-sidebar">
      <div className="utility-card auto-parameter-sidebar-card">
        <div className="utility-card-header">
          <strong>Suggested Fields</strong>
          <span>{parameterCandidates.length}</span>
        </div>
        <div className="auto-parameter-sidebar-summary">
          <span>{selectedCount} selected</span>
          <span>{parameterCandidates.reduce((total, candidate) => total + candidate.occurrences.length, 0)} occurrence(s)</span>
        </div>
        <div className="auto-parameter-navigation" aria-label="Auto parameterization occurrence navigation">
          <button type="button" className="btn btn-sm btn-ghost" onClick={onPreviousOccurrence} disabled={!activeCandidate || occurrenceCount === 0}>
            Back
          </button>
          <span className="auto-parameter-location">
            {occurrenceCount > 0 ? `${activeOccurrenceIndex + 1} / ${occurrenceCount}` : '0 / 0'}
            <small>{activeOccurrenceLabel}{candidateMatchCount === 0 ? ' · no literal match' : ''}</small>
          </span>
          <button type="button" className="btn btn-sm btn-ghost" onClick={onNextOccurrence} disabled={!activeCandidate || occurrenceCount === 0}>
            Next
          </button>
        </div>
        <label className="auto-parameter-seed-rows">
          <span>Seed rows</span>
          <input
            type="number"
            min={1}
            max={1000}
            value={seedRows}
            onChange={event => {
              const parsed = Number.parseInt(event.target.value, 10)
              onSeedRowsChange(Number.isFinite(parsed) ? Math.min(1000, Math.max(1, parsed)) : 1)
            }}
          />
          <small>First row holds the detected value; fill the rest to vary data per VUser.</small>
        </label>
        <button
          type="button"
          className="btn btn-sm btn-primary auto-parameter-apply"
          onClick={onApplyAutoParameterization}
          disabled={selectedCount === 0}
        >
          Apply Selected
        </button>
      </div>

      <div className="auto-parameter-candidate-list" role="list" aria-label="Suggested parameterization fields">
        {parameterCandidates.map(candidate => {
          const active = candidate.id === activeCandidate?.id
          return (
            <section
              key={candidate.id}
              className={`auto-parameter-candidate ${active ? 'active' : ''}`}
              role="listitem"
            >
              <div className="auto-parameter-candidate-main">
                <label className="auto-parameter-check">
                  <input
                    type="checkbox"
                    checked={candidate.selected}
                    onChange={event => onUpdateParameterCandidate(candidate.id, { selected: event.target.checked })}
                  />
                  <span>Use</span>
                </label>
                <button
                  type="button"
                  className="auto-parameter-candidate-select"
                  onClick={() => onSelectCandidate(candidate.id)}
                >
                  <strong>{candidate.keyHint}</strong>
                  <small>{candidate.occurrences.length} hit{candidate.occurrences.length === 1 ? '' : 's'}</small>
                </button>
              </div>
              <code className="auto-parameter-value">{candidate.value}</code>
              <label className="auto-parameter-name-field">
                <span>Suggested name</span>
                <input
                  value={candidate.varName}
                  onChange={event => onUpdateParameterCandidate(candidate.id, { varName: sanitizeVarName(event.target.value) })}
                  onFocus={() => onSelectCandidate(candidate.id)}
                  placeholder="parameter_name"
                />
              </label>
            </section>
          )
        })}
      </div>
    </div>
  )
}

interface ParameterDefinitionsSectionProps {
  focusedSourceName?: string | null
  isOpen: boolean
  onAddParameter: () => void
  onRemoveParameter: (idx: number) => void
  onSelectParameter: (idx: number, parameter: ParameterConfig) => void
  onToggleOpen: () => void
  onUpdateParameter: (idx: number, field: keyof ParameterConfig, value: unknown) => void
  selectedParameterIdx: number | null
  script: ScriptData
}

interface ParameterDefinitionGroup {
  key: string
  sourceFile: string
  sourceName: string
  sourceType: string
  rowCount: number | null
  hasDataSource: boolean
  parameters: Array<{ index: number; parameter: ParameterConfig }>
}

const PARAMETER_DEFINITION_COLUMN_COUNT = 8

function buildParameterDefinitionGroups(parameters: ParameterConfig[], dataSources: ScriptDataSource[] = []): ParameterDefinitionGroup[] {
  const dataSourceByName = new Map(dataSources.map(source => [source.name, source]))
  const groups: ParameterDefinitionGroup[] = []
  const groupByKey = new Map<string, ParameterDefinitionGroup>()

  parameters.forEach((parameter, index) => {
    const sourceName = (parameter.data_source || '').trim()
    const matchedSource = sourceName ? dataSourceByName.get(sourceName) : undefined
    const sourceFile = (matchedSource?.path || matchedSource?.name || sourceName || formatGeneratedParameterSource(parameter)).trim()
    const sourceType = (matchedSource?.type || parameter.type || 'list').trim()
    // A path/storage_ref/staged_asset source has no inline preview, so its row
    // count is unknown ('—') rather than zero.
    const rowCount = matchedSource && !getExternalDataSourceReference(matchedSource)
      ? summarizeInlineData(matchedSource).rows
      : null
    const key = matchedSource?.name || sourceName || `type:${sourceType || sourceFile}`
    let group = groupByKey.get(key)

    if (!group) {
      group = {
        key,
        sourceFile,
        sourceName: matchedSource?.name || sourceName,
        sourceType,
        rowCount,
        hasDataSource: Boolean(matchedSource),
        parameters: [],
      }
      groupByKey.set(key, group)
      groups.push(group)
    }

    group.parameters.push({ index, parameter })
  })

  return groups
}

function isUserDefinedParameterFileGroup(group: ParameterDefinitionGroup): boolean {
  if (!group.hasDataSource) return false
  const sourceType = (group.sourceType || '').trim().toLowerCase()
  const sourceFile = (group.sourceFile || '').trim().toLowerCase()
  return sourceType === 'csv' || sourceType === 'dat' || sourceFile.endsWith('.csv') || sourceFile.endsWith('.dat')
}

interface ParameterDefinitionSectionGroup {
  key: string
  groups: ParameterDefinitionGroup[]
  summary: string
  title: string
}

function buildParameterDefinitionSections(groups: ParameterDefinitionGroup[]): ParameterDefinitionSectionGroup[] {
  const userDefinedFiles = groups.filter(isUserDefinedParameterFileGroup)
  const builtInTypes = groups.filter(group => !isUserDefinedParameterFileGroup(group))
  return [
    {
      key: 'user-defined-files',
      title: 'User-Defined Files (.dat / .csv)',
      summary: `${userDefinedFiles.length} source${userDefinedFiles.length === 1 ? '' : 's'}`,
      groups: userDefinedFiles,
    },
    {
      key: 'built-in-parameters',
      title: 'Built-In / Generated Parameters',
      summary: `${builtInTypes.length} type${builtInTypes.length === 1 ? '' : 's'}`,
      groups: builtInTypes,
    },
  ].filter(section => section.groups.length > 0)
}

function formatParameterRowCount(rowCount?: number | null): string {
  return rowCount === null || rowCount === undefined ? '—' : String(rowCount)
}

function formatParameterTypeLabel(value?: string | null): string {
  const normalized = (value || 'list').trim()
  switch (normalized) {
    case 'date_time':
      return 'Date/Time'
    case 'current_iteration':
      return 'Current Iteration'
    case 'random_number':
      return 'Random Number'
    case 'random_string':
      return 'Random String'
    default:
      return normalized.replace(/_/g, ' ').replace(/\b\w/g, char => char.toUpperCase())
  }
}


function formatGeneratedParameterSource(parameter: ParameterConfig): string {
  return formatParameterTypeLabel(parameter.type)
}

function normalizeParameterSourceIdentity(value?: string | null): string {
  return (value || '').trim().toLowerCase()
}

function findParameterDefinitionGroupBySource(groups: ParameterDefinitionGroup[], sourceName?: string | null): ParameterDefinitionGroup | null {
  const normalizedSource = normalizeParameterSourceIdentity(sourceName)
  if (!normalizedSource) return null
  return groups.find(group => [
    group.key,
    group.sourceName,
    group.sourceFile,
  ].some(candidate => normalizeParameterSourceIdentity(candidate) === normalizedSource)) || null
}

function summarizeParameterValues(values: string[], fallback = '—'): string {
  const unique = Array.from(new Set(values.map(value => value.trim()).filter(Boolean)))
  if (unique.length === 0) return fallback
  if (unique.length === 1) return unique[0]
  return `${unique.length} values`
}

function summarizeParameterGroupSelection(group: ParameterDefinitionGroup): string {
  return summarizeParameterValues(group.parameters.map(({ parameter }) => {
    if (parameter.type !== 'file' && parameter.type !== 'list') return ''
    const sync = parameter.same_line_as ? `same row as ${parameter.same_line_as}` : ''
    return [sync, `${parameter.selection || 'sequential'} / ${parameter.on_exhaustion || 'wrap'}`]
      .filter(Boolean)
      .join(' · ')
  }))
}

function summarizeParameterGroupColumns(group: ParameterDefinitionGroup): string {
  const columns = summarizeParameterValues(group.parameters.map(({ parameter }) => parameter.column || ''))
  return columns === '—' ? '—' : `Columns: ${columns}`
}

const SAME_ROW_SELECTION_VALUE = 'same_line_as'
const SAME_ROW_SELECTION_OPTION: ParameterChoiceOption = {
  value: SAME_ROW_SELECTION_VALUE,
  label: 'Same Row As Parameter',
  description: 'Use the row selected by another parameter in this source file, keeping related random or unique values together.',
}

function getParameterSelectionOptions(includeSameRow = false): ParameterChoiceOption[] {
  if (!includeSameRow) return PARAMETER_CHOICE_DEFINITIONS.selection.options
  return [...PARAMETER_CHOICE_DEFINITIONS.selection.options, SAME_ROW_SELECTION_OPTION]
}

function getParameterSelectionDefinition(includeSameRow = false): ParameterChoiceDefinition {
  if (!includeSameRow) return PARAMETER_CHOICE_DEFINITIONS.selection
  return {
    ...PARAMETER_CHOICE_DEFINITIONS.selection,
    options: getParameterSelectionOptions(true),
  }
}

function getParameterSelectionControlValue(parameter: ParameterConfig): string {
  return parameter.same_line_as?.trim() ? SAME_ROW_SELECTION_VALUE : getParameterChoiceValue(parameter, 'selection')
}

function getParameterChoiceValue(parameter: ParameterConfig, field: ParameterChoiceField): string {
  if (field === 'type') return parameter.type || 'list'
  if (field === 'update') return parameter.update || 'each_iteration'
  if (field === 'selection') return parameter.selection || 'sequential'
  return parameter.on_exhaustion || 'wrap'
}

function formatParameterChoiceLabel(field: ParameterChoiceField, value: string): string {
  const option = PARAMETER_CHOICE_DEFINITIONS[field].options.find(candidate => candidate.value === value)
    || (field === 'selection' && value === SAME_ROW_SELECTION_VALUE ? SAME_ROW_SELECTION_OPTION : null)
  return option?.label || value
}

export function ParameterDefinitionsSection({
  focusedSourceName,
  isOpen,
  onAddParameter,
  onRemoveParameter,
  onSelectParameter,
  onToggleOpen,
  onUpdateParameter,
  selectedParameterIdx,
  script,
}: ParameterDefinitionsSectionProps) {
  const [expandedParameterSources, setExpandedParameterSources] = useState<Set<string>>(() => new Set())
  const [activeParameterChoice, setActiveParameterChoice] = useState<{ field: MutableParameterChoiceField; idx: number } | null>(null)
  const [activeSelectionSettingsIdx, setActiveSelectionSettingsIdx] = useState<number | null>(null)
  const [activeParameterSettingsIdx, setActiveParameterSettingsIdx] = useState<number | null>(null)
  const previousParameterCountRef = useRef(script.parameters?.length || 0)
  const parameterGroups = useMemo(
    () => buildParameterDefinitionGroups(script.parameters || [], script.data_sources || []),
    [script.data_sources, script.parameters],
  )
  const parameterSections = useMemo(
    () => buildParameterDefinitionSections(parameterGroups),
    [parameterGroups],
  )
  const focusedParameterSourceKey = useMemo(
    () => findParameterDefinitionGroupBySource(parameterGroups, focusedSourceName)?.key || null,
    [focusedSourceName, parameterGroups],
  )
  const selectedParameterSourceKey = useMemo(
    () => parameterGroups.find(group => group.parameters.some(({ index }) => index === selectedParameterIdx))?.key || null,
    [parameterGroups, selectedParameterIdx],
  )
  const activeChoiceParameter = activeParameterChoice ? (script.parameters || [])[activeParameterChoice.idx] : null
  const activeSelectionSettingsParameter = activeSelectionSettingsIdx !== null ? (script.parameters || [])[activeSelectionSettingsIdx] : null
  const activeSameLineOptions = useMemo(
    () => getSameLineParameterOptions(script.parameters || [], activeSelectionSettingsIdx),
    [activeSelectionSettingsIdx, script.parameters],
  )
  const activeParameterSettingsParameter = activeParameterSettingsIdx !== null ? (script.parameters || [])[activeParameterSettingsIdx] : null
  useEffect(() => {
    if (!focusedParameterSourceKey) return
    setExpandedParameterSources(previous => {
      if (previous.has(focusedParameterSourceKey)) return previous
      const next = new Set(previous)
      next.add(focusedParameterSourceKey)
      return next
    })
  }, [focusedParameterSourceKey])
  useEffect(() => {
    if (!selectedParameterSourceKey) return
    setExpandedParameterSources(previous => {
      if (previous.has(selectedParameterSourceKey)) return previous
      const next = new Set(previous)
      next.add(selectedParameterSourceKey)
      return next
    })
  }, [selectedParameterSourceKey])
  useEffect(() => {
    const nextCount = script.parameters?.length || 0
    const previousCount = previousParameterCountRef.current
    previousParameterCountRef.current = nextCount
    if (nextCount <= previousCount) return

    const addedParameterIndex = nextCount - 1
    const addedParameterSourceKey = parameterGroups.find(group =>
      group.parameters.some(({ index }) => index === addedParameterIndex),
    )?.key
    if (!addedParameterSourceKey) return

    setExpandedParameterSources(previous => {
      if (previous.has(addedParameterSourceKey)) return previous
      const next = new Set(previous)
      next.add(addedParameterSourceKey)
      return next
    })
  }, [parameterGroups, script.parameters])
  const toggleParameterSource = (sourceKey: string) => {
    setExpandedParameterSources(previous => {
      const next = new Set(previous)
      if (next.has(sourceKey)) next.delete(sourceKey)
      else next.add(sourceKey)
      return next
    })
  }
  const applyParameterChoice = (value: string) => {
    if (!activeParameterChoice) return
    onUpdateParameter(activeParameterChoice.idx, activeParameterChoice.field, value)
    setActiveParameterChoice(null)
  }
  const selectParameter = (idx: number, parameter: ParameterConfig) => {
    onSelectParameter(idx, parameter)
  }
  const handleAddParameter = () => {
    if (!isOpen) onToggleOpen()
    onAddParameter()
  }
  const renderParameterGroup = (group: ParameterDefinitionGroup) => {
    const isExpanded = expandedParameterSources.has(group.key)
    return (
      <Fragment key={group.key}>
        <tr className="parameter-source-row">
          <td>
            <button
              type="button"
              className="parameter-source-toggle"
              aria-expanded={isExpanded}
              aria-label={`${isExpanded ? 'Collapse' : 'Expand'} source ${group.sourceFile}`}
              onClick={() => toggleParameterSource(group.key)}
            >
              <span aria-hidden="true" className="parameter-section-chevron">{isExpanded ? '▾' : '▸'}</span>
              <span className="parameter-source-label">
                <strong>{group.sourceFile}</strong>
                <small>
                  {[group.sourceType, group.sourceName && group.sourceName !== group.sourceFile ? group.sourceName : '']
                    .filter(Boolean)
                    .join(' · ')}
                </small>
              </span>
            </button>
          </td>
          <td>{group.parameters.length} parameter{group.parameters.length === 1 ? '' : 's'}</td>
          <td className="cell-mono">{formatParameterRowCount(group.rowCount)}</td>
          <td>{summarizeParameterValues(group.parameters.map(({ parameter }) => parameter.update || 'each_iteration'))}</td>
          <td>{summarizeParameterGroupSelection(group)}</td>
          <td>{summarizeParameterGroupColumns(group)}</td>
          <td className="cell-mono">—</td>
          <td className="parameter-cell-empty" style={{ textAlign: 'right' }}>{isExpanded ? 'Expanded' : 'Select to edit'}</td>
        </tr>
        {isExpanded && group.parameters.map(({ index: idx, parameter }) => (
          <ParameterDefinitionRow
            idx={idx}
            key={`${group.key}-${parameter.name || 'parameter'}-${idx}`}
            isSelected={selectedParameterIdx === idx}
            onOpenChoice={setActiveParameterChoice}
            onOpenSettings={setActiveParameterSettingsIdx}
            onOpenSelectionSettings={setActiveSelectionSettingsIdx}
            onRemoveParameter={onRemoveParameter}
            onSelectParameter={selectParameter}
            onUpdateParameter={onUpdateParameter}
            parameter={parameter}
            rowCount={group.rowCount}
          />
        ))}
      </Fragment>
    )
  }

  return (
    <>
      <div className="panel-title-row parameter-section-header" style={{ marginBottom: 12 }}>
        <button
          type="button"
          className="parameter-section-toggle"
          aria-expanded={isOpen}
          aria-label={`${isOpen ? 'Collapse' : 'Expand'} Parameters`}
          onClick={onToggleOpen}
        >
          <span aria-hidden="true" className="parameter-section-chevron">{isOpen ? '▾' : '▸'}</span>
          <span>
            <strong style={{ display: 'block', marginBottom: 4 }}>Parameters</strong>
            <span style={{ fontSize: 12, color: 'var(--text-muted)' }}>Define parameters with source-style update cadence and generated values.</span>
          </span>
        </button>
        <button type="button" className="btn btn-sm btn-primary" onClick={handleAddParameter}>+ Add Parameter</button>
      </div>

      {isOpen && ((script.parameters?.length || 0) === 0 ? (
        <div className="parameter-empty-state" style={{ marginBottom: 20 }}>No parameters defined. Add one for random, date/time, host, counter, file, or list-driven values.</div>
      ) : (
        <div className="parameter-table-wrap parameter-definitions-wrap" style={{ marginBottom: 20 }}>
          <table className="parameter-table parameter-definitions-table">
            <thead>
              <tr>
                <th className="parameter-source-type-column">Source File / Type</th>
                <th>Parameter Name</th>
                <th>Rows</th>
                <th>Update</th>
                <th>Selection</th>
                <th>Settings</th>
                <th>Template</th>
                <th style={{ textAlign: 'right' }}>Actions</th>
              </tr>
            </thead>
            <tbody>
              {parameterSections.map(section => (
                <Fragment key={section.key}>
                  <tr className="parameter-category-row">
                    <td colSpan={PARAMETER_DEFINITION_COLUMN_COUNT}>
                      <span>{section.title}</span>
                      <small>{section.summary}</small>
                    </td>
                  </tr>
                  {section.groups.map(renderParameterGroup)}
                </Fragment>
              ))}
            </tbody>
          </table>
          {activeParameterChoice && activeChoiceParameter && (
            <ParameterChoiceDialog
              definition={PARAMETER_CHOICE_DEFINITIONS[activeParameterChoice.field]}
              onClose={() => setActiveParameterChoice(null)}
              onSelect={applyParameterChoice}
              selectedValue={getParameterChoiceValue(activeChoiceParameter, activeParameterChoice.field)}
            />
          )}
          {activeSelectionSettingsIdx !== null && activeSelectionSettingsParameter && (
            <ParameterSelectionSettingsDialog
              onClose={() => setActiveSelectionSettingsIdx(null)}
              onUpdate={(field, value) => onUpdateParameter(activeSelectionSettingsIdx, field, value)}
              parameter={activeSelectionSettingsParameter}
              sameLineOptions={activeSameLineOptions}
            />
          )}
          {activeParameterSettingsIdx !== null && activeParameterSettingsParameter && (
            <ParameterSettingsDialog
              onClose={() => setActiveParameterSettingsIdx(null)}
              onUpdate={(field, value) => onUpdateParameter(activeParameterSettingsIdx, field, value)}
              parameter={activeParameterSettingsParameter}
            />
          )}
        </div>
      ))}
    </>
  )
}

interface ParameterDefinitionRowProps {
  idx: number
  isSelected: boolean
  onOpenChoice: (choice: { field: MutableParameterChoiceField; idx: number }) => void
  onOpenSettings: (idx: number) => void
  onOpenSelectionSettings: (idx: number) => void
  onRemoveParameter: (idx: number) => void
  onSelectParameter: (idx: number, parameter: ParameterConfig) => void
  onUpdateParameter: (idx: number, field: keyof ParameterConfig, value: unknown) => void
  parameter: ParameterConfig
  rowCount: number | null
}

function ParameterDefinitionRow({
  idx,
  isSelected,
  onOpenChoice,
  onOpenSettings,
  onOpenSelectionSettings,
  onRemoveParameter,
  onSelectParameter,
  onUpdateParameter,
  parameter,
  rowCount,
}: ParameterDefinitionRowProps) {
  const parameterName = parameter.name || `Parameter ${idx + 1}`
  const selectParameter = () => onSelectParameter(idx, parameter)
  return (
    <tr
      className={`parameter-child-row ${isSelected ? 'selected' : ''}`}
      onClick={selectParameter}
      onFocus={selectParameter}
    >
      <td className="parameter-source-type-cell" aria-label="Source file or type inherited from expanded row" />
      <td>
        <ParameterRenameInput key={parameter.name} name={parameter.name} onRename={name => onUpdateParameter(idx, 'name', name)} />
      </td>
      <td className="cell-mono">{formatParameterRowCount(rowCount)}</td>
      <td>
        <ParameterChoiceButton
          field="update"
          onClick={() => onOpenChoice({ field: 'update', idx })}
          parameterName={parameterName}
          value={getParameterChoiceValue(parameter, 'update')}
        />
      </td>
      <td>
        <div className="parameter-selection-controls">
          {(parameter.type === 'file' || parameter.type === 'list') ? (
            <ParameterSelectionSettingsButton
              onClick={() => onOpenSelectionSettings(idx)}
              parameter={parameter}
              parameterName={parameterName}
            />
          ) : (
            <span className="parameter-cell-empty">—</span>
          )}
        </div>
      </td>
      <td>
        <ParameterSettingsButton
          onClick={(event) => {
            event.stopPropagation()
            onOpenSettings(idx)
          }}
          parameter={parameter}
          parameterName={parameterName}
        />
      </td>
      <td className="cell-mono">{parameter.name ? `{{param.${parameter.name}}}` : '—'}</td>
              <td aria-label="Parameter actions" style={{ textAlign: 'right' }}>
        <button
          className="btn btn-sm btn-ghost"
          style={{ color: 'var(--danger-text)' }}
          onClick={(event: ReactMouseEvent<HTMLButtonElement>) => {
            event.stopPropagation()
            onRemoveParameter(idx)
          }}
        >
          Remove
        </button>
      </td>
    </tr>
  )
}

interface ParameterChoiceButtonProps {
  field: ParameterChoiceField
  onClick: () => void
  parameterName: string
  value: string
}

function ParameterChoiceButton({
  field,
  onClick,
  parameterName,
  value,
}: ParameterChoiceButtonProps) {
  const fieldLabel = PARAMETER_CHOICE_DEFINITIONS[field].title
  return (
    <button
      type="button"
      className="parameter-choice-button"
      aria-label={`Change ${fieldLabel} for ${parameterName}`}
      onClick={onClick}
    >
      <strong>{formatParameterChoiceLabel(field, value)}</strong>
      <small>{value}</small>
    </button>
  )
}

interface ParameterSelectionSettingsButtonProps {
  onClick: () => void
  parameter: ParameterConfig
  parameterName: string
}

function ParameterSelectionSettingsButton({
  onClick,
  parameter,
  parameterName,
}: ParameterSelectionSettingsButtonProps) {
  return (
    <button
      type="button"
      className="parameter-choice-button parameter-settings-button"
      aria-label={`Open Selection settings for ${parameterName}`}
      onClick={onClick}
    >
      <strong>Settings</strong>
      <small>
        {parameter.same_line_as ? 'Same Row As Parameter' : formatParameterChoiceLabel('selection', getParameterChoiceValue(parameter, 'selection'))}
        {' / '}
        {formatParameterChoiceLabel('on_exhaustion', getParameterChoiceValue(parameter, 'on_exhaustion'))}
        {parameter.same_line_as ? ` · Same row as ${parameter.same_line_as}` : ''}
      </small>
    </button>
  )
}

interface ParameterSettingsButtonProps {
  onClick: (event: ReactMouseEvent<HTMLButtonElement>) => void
  parameter: ParameterConfig
  parameterName: string
}

function summarizeParameterSettings(parameter: ParameterConfig): string {
  const details: string[] = []
  if (parameter.data_source) details.push(`Source: ${parameter.data_source}`)
  if (parameter.column) details.push(`Column: ${parameter.column}`)
  if (parameter.values?.length) details.push(`${parameter.values.length} values`)
  if (parameter.type === 'random_number') details.push(`${parameter.min ?? 0}-${parameter.max ?? 100}`)
  if (parameter.type === 'random_string') details.push(`Length ${parameter.length ?? 12}`)
  if (parameter.type === 'counter' || parameter.type === 'current_iteration') details.push(`Step ${parameter.step ?? 1}`)
  if (parameter.format) details.push(`Format: ${parameter.format}`)
  if (parameter.timezone) details.push(parameter.timezone)
  if (parameter.seed !== undefined) details.push(`Seed ${parameter.seed}`)
  return details.slice(0, 2).join(' • ') || 'Configure fields'
}

function ParameterSettingsButton({
  onClick,
  parameter,
  parameterName,
}: ParameterSettingsButtonProps) {
  return (
    <button
      type="button"
      className="parameter-choice-button parameter-settings-button"
      aria-label={`Open settings for ${parameterName}`}
      onClick={onClick}
    >
      <strong>Configure</strong>
      <small>{summarizeParameterSettings(parameter)}</small>
    </button>
  )
}

// Built-in (runtime-generated) parameter types — every type except the data-backed file/list.
const BUILTIN_PARAMETER_TYPE_OPTIONS = PARAMETER_CHOICE_DEFINITIONS.type.options.filter(
  option => option.value !== 'list' && option.value !== 'file',
)


interface ExistingParameterDialogProps {
  draft: ActionEditorParameterDraft
  onClose: () => void
  onSelect: (parameterName: string) => void
  parameters: ParameterConfig[]
}

export function ExistingParameterDialog({
  draft,
  onClose,
  onSelect,
  parameters,
}: ExistingParameterDialogProps) {
  const dialogRef = useEditorDialogRef(onClose)
  const [query, setQuery] = useState('')
  const normalizedQuery = query.trim().toLowerCase()
  const filteredParameters = useMemo(() => parameters.filter(parameter => {
    const haystack = [parameter.name, parameter.type, parameter.data_source, parameter.column]
      .filter(Boolean)
      .join(' ')
      .toLowerCase()
    return !normalizedQuery || haystack.includes(normalizedQuery)
  }), [normalizedQuery, parameters])

  return (
    <DialogLayer><div className="editor-dialog-backdrop parameter-choice-backdrop" {...dialogBackdropProps(onClose)}>
      <div
        ref={dialogRef}
        className="editor-dialog parameter-choice-dialog parameter-existing-dialog"
        role="dialog"
        aria-modal="true"
        aria-label="Use Existing Parameter"
      >
        <div className="editor-dialog-header">
          <div>
            <h3 className="panel-title">Use Existing Parameter</h3>
            <p className="editor-dialog-subtitle">
              Replace <span className="cell-mono">{draft.selectedText}</span> with an existing parameter token.
            </p>
          </div>
          <button className="btn btn-sm btn-ghost" onClick={onClose}>Close</button>
        </div>
        <div className="editor-dialog-body parameter-choice-dialog-body">
          <label className="parameterize-name-field">
            <span>Find Parameter</span>
            <input value={query} onChange={event => setQuery(event.target.value)} placeholder="Search by name, type, or source" />
          </label>
          {parameters.length === 0 ? (
            <p className="parameter-settings-empty">No parameters exist yet. Create a new parameter for this selection first.</p>
          ) : filteredParameters.length === 0 ? (
            <p className="parameter-settings-empty">No parameters match this search.</p>
          ) : (
            <div className="parameter-existing-list">
              {filteredParameters.map((parameter, index) => {
                const name = parameter.name || `Parameter ${index + 1}`
                const summary = summarizeParameterSettings(parameter)
                return (
                  <button
                    type="button"
                    className="parameter-choice-option"
                    key={`${name}-${index}`}
                    onClick={() => onSelect(name)}
                  >
                    <span className="parameter-choice-option-heading">
                      <strong>{name}</strong>
                      <span className="cell-mono">{parameter.type || 'list'}</span>
                    </span>
                    <span>{summary}</span>
                    <span className="cell-mono">{`{{param.${name}}}`}</span>
                  </button>
                )
              })}
            </div>
          )}
        </div>
      </div>
    </div></DialogLayer>
  )
}

interface JsonOccurrenceReviewDialogProps {
  onClose: () => void
  onCreateNew: (ranges: Array<{ from: number; to: number }>) => void
  onUseExisting: (parameterName: string, ranges: Array<{ from: number; to: number }>) => void
  parameters: ParameterConfig[]
  review: JsonParameterOccurrenceReviewState
}

export function JsonOccurrenceReviewDialog({
  onClose,
  onCreateNew,
  onUseExisting,
  parameters,
  review,
}: JsonOccurrenceReviewDialogProps) {
  const dialogRef = useEditorDialogRef(onClose)
  const optionalOccurrences = useMemo(
    () => review.occurrences.filter(occurrence => !occurrence.isOriginal),
    [review.occurrences],
  )
  const [selectedIds, setSelectedIds] = useState<Set<string>>(() => new Set(optionalOccurrences.map(occurrence => occurrence.id)))
  const [existingName, setExistingName] = useState(() => parameters[0]?.name || '')

  useEffect(() => {
    setSelectedIds(new Set(optionalOccurrences.map(occurrence => occurrence.id)))
  }, [optionalOccurrences])

  useEffect(() => {
    if (!existingName && parameters[0]?.name) {
      setExistingName(parameters[0].name)
    }
  }, [existingName, parameters])

  const selectedRanges = optionalOccurrences
    .filter(occurrence => selectedIds.has(occurrence.id))
    .map(occurrence => ({ from: occurrence.from, to: occurrence.to }))
  const selectedCount = selectedRanges.length + 1

  const toggleOccurrence = (id: string, checked: boolean) => {
    setSelectedIds(prev => {
      const next = new Set(prev)
      if (checked) next.add(id)
      else next.delete(id)
      return next
    })
  }

  return (
    <DialogLayer><div className="editor-dialog-backdrop parameter-choice-backdrop" {...dialogBackdropProps(onClose)}>
      <div
        ref={dialogRef}
        className="editor-dialog parameter-choice-dialog parameter-occurrence-dialog"
        role="dialog"
        aria-modal="true"
        aria-label="Review Matching Occurrences"
      >
        <div className="editor-dialog-header">
          <div>
            <h3 className="panel-title">Review Matching Occurrences</h3>
            <p className="editor-dialog-subtitle">
              The original selection is always replaced. Choose which matching JSON string values should also use the parameter.
            </p>
          </div>
          <button className="btn btn-sm btn-ghost" onClick={onClose}>Close</button>
        </div>
        <div className="editor-dialog-body parameter-choice-dialog-body">
          <div className="parameter-occurrence-summary">
            <strong className="cell-mono">{review.draft.selectedText}</strong>
            <span>{selectedCount} replacement{selectedCount === 1 ? '' : 's'} selected</span>
          </div>
          {optionalOccurrences.length === 0 ? (
            <p className="parameter-settings-empty">No additional exact string-value matches were found in the Script JSON.</p>
          ) : (
            <div className="parameter-occurrence-list">
              {optionalOccurrences.map(occurrence => (
                <label className="parameter-occurrence-item" key={occurrence.id}>
                  <input
                    aria-label={`Include occurrence at ${occurrence.path}, line ${occurrence.line}`}
                    type="checkbox"
                    checked={selectedIds.has(occurrence.id)}
                    onChange={event => toggleOccurrence(occurrence.id, event.target.checked)}
                  />
                  <span>
                    <strong>{occurrence.path}</strong>
                    <small>Line {occurrence.line}</small>
                    <code>{occurrence.preview}</code>
                  </span>
                </label>
              ))}
            </div>
          )}
          <div className="parameter-occurrence-actions">
            <button type="button" className="btn btn-sm btn-primary" onClick={() => onCreateNew(selectedRanges)}>
              Create new parameter
            </button>
            <label>
              <span>Existing Parameter</span>
              <select value={existingName} onChange={event => setExistingName(event.target.value)} disabled={parameters.length === 0}>
                {parameters.map((parameter, index) => {
                  const name = parameter.name || `Parameter ${index + 1}`
                  return <option key={`${name}-${index}`} value={name}>{name}</option>
                })}
              </select>
            </label>
            <button
              type="button"
              className="btn btn-sm btn-secondary"
              disabled={!existingName || parameters.length === 0}
              onClick={() => onUseExisting(existingName, selectedRanges)}
            >
              Use existing parameter
            </button>
          </div>
        </div>
      </div>
    </div></DialogLayer>
  )
}

interface ParameterizeDialogProps {
  draft: ActionEditorParameterDraft
  onClose: () => void
  onChooseFile: () => void
  onConfirmBuiltin: (name: string, type: string, typeConfig: Partial<ParameterConfig>) => void
}

// ParameterizeDialog forks the right-click → Parameterize flow: pick a File/Data parameter (which
// continues to the existing Parameter Data editor) or a Built-in Function, which expands in place
// to a type picker plus that type's key configuration fields.
export function ParameterizeDialog({ draft, onClose, onChooseFile, onConfirmBuiltin }: ParameterizeDialogProps) {
  const dialogRef = useEditorDialogRef(onClose)
  const { catalog } = useDslParameterCatalog()
  const [mode, setMode] = useState<'choose' | 'builtin'>('choose')
  const [name, setName] = useState(() => sanitizeVarName(draft.requestedName || draft.seedValue))
  const [typeParam, setTypeParam] = useState<ParameterConfig | null>(null)

  const selectType = (type: string) => {
    setTypeParam(prev => pruneParameterForType(
      applyParameterTypeDefaults({ ...(prev || {}), name, type }, type),
      catalog,
    ))
  }
  const canCreate = Boolean(name.trim() && typeParam?.type)
  const create = () => {
    if (!typeParam?.type || !name.trim()) return
    onConfirmBuiltin(sanitizeVarName(name), typeParam.type, pruneParameterForType(typeParam, catalog))
  }

  return (
    <DialogLayer><div className="editor-dialog-backdrop parameter-choice-backdrop" {...dialogBackdropProps(onClose)}>
      <div
        ref={dialogRef}
        className="editor-dialog parameter-choice-dialog parameterize-dialog"
        role="dialog"
        aria-modal="true"
        aria-label="Parameterize Selection"
      >
        <div className="editor-dialog-header">
          <div>
            <h3 className="panel-title">Parameterize Selection</h3>
            <p className="editor-dialog-subtitle">
              Replace <span className="cell-mono">{draft.selectedText}</span> with a parameter.
            </p>
          </div>
          <button className="btn btn-sm btn-ghost" onClick={onClose}>Close</button>
        </div>
        <div className="editor-dialog-body parameter-choice-dialog-body">
          {mode === 'choose' ? (
            <>
              <button type="button" className="parameter-choice-option" onClick={onChooseFile}>
                <span className="parameter-choice-option-heading"><strong>File / Data</strong><span className="cell-mono">file</span></span>
                <span>Use inline values or a data source file/column, advancing per the selection rule.</span>
              </button>
              <button type="button" className="parameter-choice-option" onClick={() => setMode('builtin')}>
                <span className="parameter-choice-option-heading"><strong>Built-in Function</strong><span className="cell-mono">fn</span></span>
                <span>Generate the value at runtime — random number, iteration number, time, UUID, and more.</span>
              </button>
            </>
          ) : (
            <div className="parameterize-builtin">
              <label className="parameterize-name-field">
                <span>Parameter Name</span>
                <input value={name} onChange={event => setName(sanitizeVarName(event.target.value))} placeholder="param_name" />
              </label>
              <div className="parameterize-type-grid">
                {BUILTIN_PARAMETER_TYPE_OPTIONS.map(option => {
                  const selected = typeParam?.type === option.value
                  return (
                    <button
                      type="button"
                      key={option.value}
                      className={`parameter-choice-option ${selected ? 'selected' : ''}`}
                      aria-pressed={selected}
                      onClick={() => selectType(option.value)}
                    >
                      <span className="parameter-choice-option-heading"><strong>{option.label}</strong><span className="cell-mono">{option.value}</span></span>
                      <span>{option.description}</span>
                    </button>
                  )
                })}
              </div>
              {typeParam && (
                <ParameterForm
                  mode="author"
                  groups={['generation', 'format']}
                  parameter={{ ...typeParam, name: name || 'parameter' }}
                  catalog={catalog}
                  dataSources={[]}
                  parameterNames={[]}
                  onChange={patch => setTypeParam(prev => (prev ? { ...prev, ...patch } as ParameterConfig : prev))}
                />
              )}
              <div className="parameter-draft-actions">
                <button type="button" className="btn btn-sm btn-primary" onClick={create} disabled={!canCreate}>Create Parameter</button>
                <button type="button" className="btn btn-sm btn-ghost" onClick={() => setMode('choose')}>Back</button>
                <button type="button" className="btn btn-sm btn-ghost" onClick={onClose}>Cancel</button>
              </div>
            </div>
          )}
        </div>
      </div>
    </div></DialogLayer>
  )
}

interface ParameterChoiceDialogProps {
  definition: ParameterChoiceDefinition
  onClose: () => void
  onSelect: (value: string) => void
  selectedValue: string
}

function ParameterChoiceDialog({
  definition,
  onClose,
  onSelect,
  selectedValue,
}: ParameterChoiceDialogProps) {
  const dialogRef = useEditorDialogRef(onClose)
  return (
    <DialogLayer><div className="editor-dialog-backdrop parameter-choice-backdrop" {...dialogBackdropProps(onClose)}>
      <div
        ref={dialogRef}
        className="editor-dialog parameter-choice-dialog"
        role="dialog"
        aria-modal="true"
        aria-label={definition.title}
      >
        <div className="editor-dialog-header">
          <div>
            <h3 className="panel-title">{definition.title}</h3>
            <p className="editor-dialog-subtitle">{definition.description}</p>
          </div>
          <button className="btn btn-sm btn-ghost" onClick={onClose}>Close</button>
        </div>
        <div className="editor-dialog-body parameter-choice-dialog-body">
          {definition.options.map(option => {
            const selected = option.value === selectedValue
            return (
              <button
                type="button"
                className={`parameter-choice-option ${selected ? 'selected' : ''}`}
                aria-pressed={selected}
                key={option.value}
                onClick={() => onSelect(option.value)}
              >
                <span className="parameter-choice-option-heading">
                  <strong>{option.label}</strong>
                  <span className="cell-mono">{option.value}</span>
                </span>
                <span>{option.description}</span>
              </button>
            )
          })}
        </div>
      </div>
    </div></DialogLayer>
  )
}

interface ParameterSettingsDialogProps {
  onClose: () => void
  onUpdate: (field: keyof ParameterConfig, value: unknown) => void
  parameter: ParameterConfig
}

function ParameterSettingsDialog({
  onClose,
  onUpdate,
  parameter,
}: ParameterSettingsDialogProps) {
  const dialogRef = useEditorDialogRef(onClose)
  const { catalog } = useDslParameterCatalog()
  const parameterName = parameter.name || 'Parameter'
  const applyPatch = (patch: ParameterPatch) => {
    for (const [field, value] of Object.entries(patch)) {
      onUpdate(field as keyof ParameterConfig, value)
    }
  }

  return (
    <DialogLayer><div className="editor-dialog-backdrop parameter-choice-backdrop" {...dialogBackdropProps(onClose)}>
      <div
        ref={dialogRef}
        className="editor-dialog parameter-choice-dialog parameter-settings-dialog"
        role="dialog"
        aria-modal="true"
        aria-label={`Settings for ${parameterName}`}
      >
        <div className="editor-dialog-header">
          <div>
            <h3 className="panel-title">Parameter settings</h3>
            <p className="editor-dialog-subtitle">Edit advanced settings for {parameterName} without crowding the Parameters table.</p>
          </div>
          <button className="btn btn-sm btn-ghost" onClick={onClose}>Close</button>
        </div>
        <div className="editor-dialog-body parameter-settings-dialog-body">
          <ParameterForm
            mode="author"
            parameter={parameter}
            catalog={catalog}
            dataSources={[]}
            parameterNames={[]}
            onChange={applyPatch}
          />
        </div>
      </div>
    </div></DialogLayer>
  )
}

interface ParameterSelectionSettingsDialogProps {
  onClose: () => void
  onUpdate: (field: 'selection' | 'on_exhaustion' | 'same_line_as', value: string | undefined) => void
  parameter: ParameterConfig
  sameLineOptions: ParameterSameLineOption[]
}

function ParameterSelectionSettingsDialog({
  onClose,
  onUpdate,
  parameter,
  sameLineOptions,
}: ParameterSelectionSettingsDialogProps) {
  const dialogRef = useEditorDialogRef(onClose)
  const parameterName = parameter.name || 'Parameter'
  const selectionValue = getParameterSelectionControlValue(parameter)
  const exhaustionValue = getParameterChoiceValue(parameter, 'on_exhaustion')
  const sameLineSelectOptions = getSameLineParameterSelectOptions(parameter, sameLineOptions)
  const sameLineDisabledValues = sameLineSelectOptions.length === 0 ? [SAME_ROW_SELECTION_VALUE] : []
  const handleSelectionUpdate = (value: string) => {
    if (value === SAME_ROW_SELECTION_VALUE) {
      const nextSameLine = sameLineSelectOptions[0]?.value || ''
      onUpdate('same_line_as', nextSameLine || undefined)
      return
    }
    if (parameter.same_line_as) onUpdate('same_line_as', undefined)
    onUpdate('selection', value)
  }

  return (
    <DialogLayer><div className="editor-dialog-backdrop parameter-choice-backdrop" {...dialogBackdropProps(onClose)}>
      <div
        ref={dialogRef}
        className="editor-dialog parameter-choice-dialog parameter-selection-settings-dialog"
        role="dialog"
        aria-modal="true"
        aria-label={`Selection Settings for ${parameterName}`}
      >
        <div className="editor-dialog-header">
          <div>
            <h3 className="panel-title">Selection Settings</h3>
            <p className="editor-dialog-subtitle">Configure how this parameter selects rows and what happens when the source runs out of values.</p>
          </div>
          <button className="btn btn-sm btn-ghost" onClick={onClose}>Close</button>
        </div>
        <div className="editor-dialog-body parameter-choice-dialog-body">
          <ParameterSelectionChoiceGroup
            definition={getParameterSelectionDefinition(true)}
            disabledValues={sameLineDisabledValues}
            onSelect={handleSelectionUpdate}
            selectedValue={selectionValue}
          />
          <ParameterSelectionChoiceGroup
            definition={PARAMETER_CHOICE_DEFINITIONS.on_exhaustion}
            onSelect={value => onUpdate('on_exhaustion', value)}
            selectedValue={exhaustionValue}
          />
          <section className="parameter-selection-choice-group">
            <div>
              <h4>Same Row Sync</h4>
              <p>Use the row selected by another parameter from the same source file, so random or unique row selection keeps related columns together.</p>
            </div>
            <label className="parameter-settings-wide">
              <span>Sync Row With</span>
              <select
                aria-label={`Same Row Sync for ${parameterName}`}
                disabled={sameLineSelectOptions.length === 0}
                value={parameter.same_line_as || ''}
                onChange={event => onUpdate('same_line_as', event.target.value || undefined)}
              >
                <option value="">Independent row selection</option>
                {sameLineSelectOptions.map(option => (
                  <option key={option.value} value={option.value}>{option.label}</option>
                ))}
              </select>
            </label>
            {sameLineSelectOptions.length === 0 && (
              <p className="parameter-settings-empty">No other parameters are mapped to this source file.</p>
            )}
          </section>
        </div>
      </div>
    </div></DialogLayer>
  )
}

interface ParameterSelectionChoiceGroupProps {
  definition: ParameterChoiceDefinition
  disabledValues?: string[]
  onSelect: (value: string) => void
  selectedValue: string
}

function ParameterSelectionChoiceGroup({
  definition,
  disabledValues = [],
  onSelect,
  selectedValue,
}: ParameterSelectionChoiceGroupProps) {
  const disabledValueSet = new Set(disabledValues)
  return (
    <section className="parameter-selection-choice-group">
      <div>
        <h4>{definition.title}</h4>
        <p>{definition.description}</p>
      </div>
      <div className="parameter-choice-dialog-body">
        {definition.options.map(option => {
          const selected = option.value === selectedValue
          const disabled = disabledValueSet.has(option.value)
          return (
            <button
              type="button"
              className={`parameter-choice-option ${selected ? 'selected' : ''}`}
              disabled={disabled}
              aria-pressed={selected}
              key={option.value}
              onClick={() => onSelect(option.value)}
            >
              <span className="parameter-choice-option-heading">
                <strong>{option.label}</strong>
                <span className="cell-mono">{option.value}</span>
              </span>
              <span>{option.description}</span>
            </button>
          )
        })}
      </div>
    </section>
  )
}
