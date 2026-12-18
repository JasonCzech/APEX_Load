import { useCallback, useEffect, useMemo, useRef, useState } from 'react'

import { useScriptApi } from '../hooks/api/useScriptApi'
import { useMaybeApi } from '../hooks/useMaybeApi'
import type { ScriptDataSource, ScriptDefinition } from '../types/scripts'
import { getErrorMessage } from '../utils/errorUtils'
import { datasetPoolCSV } from './datasetPoolMoveModel'
import { summarizeInlineData } from './inlineDataCodec'
import type { LinkDataPoolMode, LinkDataPoolParameterResolution } from './LinkDataPoolDialog'
import type { LinkDataPoolDialogMountProps } from './LinkDataPoolDialogMount'
import type { LinkLiveTableMode } from './LinkLiveTableDialog'
import type { LinkLiveTableDialogMountProps } from './LinkLiveTableDialogMount'
import { isLiveTableDataset } from './liveTableDatasetLabels'
import type { DataPoolLinking } from './LinkedDatasetWorkspace'
import {
  isLinkedDataset,
  linkColumnProblems,
  linkedDatasetFor,
  linkRunReadColumns,
  sameDataset,
  tableStepNameProblem,
  type RunColumnFacts,
} from './linkedDatasetModel'
import type { MoveDatasetToPoolDialogProps } from './MoveDatasetToPoolDialog'
import {
  analyzeParameterTableSwitch,
  applyParameterTableSwitch,
  scriptWithoutParameterSourceBindings,
} from './parameterTableSwitchModel'
import { canonicalParameterType, parameterReadsDataset, parameterUsesInlineValues } from './dslParameterCatalog'
import { findDataSourceIndexByName, normalizeParameterDataLookup } from './scriptEditorImportModel'
import type { LinkedColumns } from './referenceScopeModel'
import { DATA_POOL_ACCESS_REASON, type DataPoolManageAccess } from './useCanManageDataPools'
import { invalidateDataPools } from './useDataPools'
import { useLinkedDataPools } from './useLinkedDataPools'
import type { ScriptPoolSessionLedger } from './useScriptPoolSessionLedger'
import { confirmAction } from './ux/confirmAction'
import { groupThousands } from '../utils/numberFormat'


const CHANGED_MESSAGE = 'The datasets changed while this was running, so nothing was replaced. Try again.'

/** "the data pool Users", or "the data pool" when the link has no name. */
const namedPool = (source: Pick<ScriptDataSource, 'pool_name'>) => {
  const name = (source.pool_name || '').trim()
  return name ? `the data pool ${name}` : 'the data pool'
}

const datasetCapableInlineValues = (parameter: { type?: string | null; values?: readonly string[] | null }): boolean => {
  const canonical = canonicalParameterType(parameter.type)
  return (canonical === '' || canonical === 'file' || canonical === 'list') && parameterUsesInlineValues(parameter)
}

export interface ScriptDataPoolLinkingOptions {
  projectId: string | null | undefined
  /** Debug and other read-only views can open a data pool but not link one. */
  readOnly: boolean
  script: ScriptDefinition
  /** Applies a structural edit with undo history; before is the script the edit started from. */
  replaceScript: (next: ScriptDefinition, before: ScriptDefinition) => void
  /** A link was added at index; show it. */
  onLinked: (index: number, source: ScriptDataSource) => void
  /**
   * The dataset at index was swapped for another kind (a link or rows); clear its editing state.
   * `navigate` is false for a copy that finished in the background: the author may be elsewhere.
   */
  onReplaced?: (index: number, source: ScriptDataSource, message: string, navigate: boolean) => void
  /** Called after an unused local dataset was removed during a parameter switch so positional dataset state can reset. */
  onRemovedDataset?: (removedIndex: number, nextOpenDatasetIndex: number | null, removedName: string) => void
  /** Reports an edit done where the author is (a parameter was pointed at a new link). */
  onNotice?: (message: string) => void
  /** Why the dataset at index cannot be replaced now (data edits not applied yet), or ''. */
  replaceBlocker?: (index: number) => string
  /**
   * Why no structural edit can land now (unapplied Source edits would be
   * overwritten), or ''. Checked before every action starts, before it
   * changes shared data, and again when it lands.
   */
  editBlocker?: () => string
  openDataPool: (poolId: string) => void
  /** Changes when a data pool may have changed; linked views read again. */
  refreshKey?: number
  /** Opens Test data to create a data pool. Offered disabled, with the reason, when the viewer may not. */
  createDataPool?: () => void
  /** Downloads the rows a local dataset holds (before a data pool replaces them). */
  exportRows?: (source: ScriptDataSource, index: number) => void
  /** The script being edited: its id, or '' for a new one. */
  scope?: string
  /** Whether the viewer may change data pools (create one, add a column). */
  manageAccess?: DataPoolManageAccess
  /** Checks the viewer's access again after a failed check. */
  retryManageAccess?: () => void
  /** The shared data this unsaved edit changed: data pools created, columns added. */
  ledger?: ScriptPoolSessionLedger
  /** Reports a failure the editor shows. */
  onError?: (message: string) => void
}

export interface ScriptDataPoolLinkingResult {
  linking: DataPoolLinking | undefined
  dialog: LinkDataPoolDialogMountProps | null
  /** The Link a live table dialog while it is open. */
  liveDialog: LinkLiveTableDialogMountProps | null
  /** The Move rows dialog while it is open. */
  moveDialog: MoveDatasetToPoolDialogProps | null
  /** Opens Move rows for the dataset at index. */
  startMove: (index: number) => void
  /**
   * Turns the dataset at index into source, in place, when it is still the
   * dataset `expected` names. Returns false (and reports why, as changedMessage
   * when given) when it is not.
   */
  replaceWithLink: (index: number, expected: ScriptDataSource, source: ScriptDataSource, message: string, changedMessage?: string, navigate?: boolean) => boolean
  /** What steps can read from each link's data pool now, for autocomplete and checks. */
  linkedColumns: LinkedColumns
}

/** The editor's linking of datasets to project data pools: what the data dialog offers, and its dialogs. */
export function useScriptDataPoolLinking({
  projectId,
  readOnly,
  script,
  refreshKey = 0,
  scope = '',
  manageAccess = 'denied',
  ledger,
  ...callbackOptions
}: ScriptDataPoolLinkingOptions): ScriptDataPoolLinkingResult {
  // The editor's callbacks are new every render: read through a ref, so what the views get stays stable.
  const callbacks = useRef(callbackOptions)
  callbacks.current = callbackOptions
  const onError = useCallback((message: string) => callbacks.current.onError?.(message), [])
  const onNotice = useCallback((message: string) => callbacks.current.onNotice?.(message), [])
  const onLinked = useCallback((index: number, source: ScriptDataSource) => callbacks.current.onLinked(index, source), [])
  const onReplaced = useCallback((index: number, source: ScriptDataSource, message: string, navigate: boolean) => callbacks.current.onReplaced?.(index, source, message, navigate), [])
  const onRemovedDataset = useCallback((removedIndex: number, nextOpenDatasetIndex: number | null, removedName: string) => callbacks.current.onRemovedDataset?.(removedIndex, nextOpenDatasetIndex, removedName), [])
  const replaceScript = useCallback((next: ScriptDefinition, before: ScriptDefinition) => callbacks.current.replaceScript(next, before), [])
  const replaceBlocker = useCallback((index: number) => callbacks.current.replaceBlocker?.(index) || '', [])
  const editBlocker = useCallback(() => callbacks.current.editBlocker?.() || '', [])
  const openDataPool = useCallback((poolId: string) => callbacks.current.openDataPool(poolId), [])
  const retryManageAccess = useCallback(() => callbacks.current.retryManageAccess?.(), [])
  const hasRetry = Boolean(callbackOptions.retryManageAccess)
  const createDataPool = callbackOptions.createDataPool
  const exportRows = callbackOptions.exportRows
  const api = useMaybeApi()
  const { getDataPool: scriptGetDataPool } = useScriptApi()
  const getDataPool = api?.getDataPool ?? scriptGetDataPool
  const [mode, setMode] = useState<LinkDataPoolMode | null>(null)
  const [liveMode, setLiveMode] = useState<LinkLiveTableMode | null>(null)
  // The dataset Move rows started from, and the script it started in.
  const [moving, setMoving] = useState<{ index: number; source: ScriptDataSource; scope: string; projectId: string } | null>(null)
  // What steps can read from each link's data pool now, for autocomplete and checks.
  const linkedColumns = useLinkedDataPools(projectId, script.data_sources, refreshKey)
  const copyScope = `${projectId || ''}:${scope}`
  // The copy running: the script it started in and the dataset it copies. Another script shows none.
  const [copying, setCopying] = useState<{ scope: string; source: ScriptDataSource } | null>(null)
  // The script a running copy started in, if any: a copy in another script does not hold this one up.
  const copyingRef = useRef<string | null>(null)
  const mountedRef = useRef(true)
  useEffect(() => {
    mountedRef.current = true
    return () => { mountedRef.current = false }
  }, [])
  const scriptRef = useRef(script)
  scriptRef.current = script
  const readOnlyRef = useRef(readOnly)
  readOnlyRef.current = readOnly
  const scopeRef = useRef(copyScope)
  scopeRef.current = copyScope
  const editBlockerRef = useRef(editBlocker)
  editBlockerRef.current = editBlocker
  const ledgerRef = useRef(ledger)
  ledgerRef.current = ledger

  /** Reports (to report, or the editor) and answers true when unapplied Source edits would be overwritten. */
  const blocked = useCallback((prefix = '', report?: (message: string) => void) => {
    const blocker = editBlockerRef.current?.() || ''
    if (blocker) (report ?? onError)(`${prefix}${blocker}`)
    return Boolean(blocker)
  }, [onError])

  // Another script (or project) now: a flow started in the last one does not carry over.
  useEffect(() => {
    setMode(null)
    setLiveMode(null)
    setMoving(null)
  }, [copyScope])

  const replaceWithLink = useCallback((index: number, expected: ScriptDataSource, source: ScriptDataSource, message: string, changedMessage?: string, navigate = true) => {
    const current = scriptRef.current
    const sources = current.data_sources || []
    // The index came from when the action started; the datasets may have changed since.
    if (!sameDataset(sources[index], expected)) {
      onError?.(changedMessage || CHANGED_MESSAGE)
      return false
    }
    replaceScript({ ...current, data_sources: sources.map((existing, at) => (at === index ? source : existing)) }, current)
    onReplaced?.(index, source, message, navigate)
    return true
  }, [onError, onReplaced, replaceScript])

  const copyIntoScript = useCallback(async (index: number) => {
    if (copyingRef.current === scopeRef.current) return
    const source = scriptRef.current.data_sources?.[index]
    if (!source || !isLinkedDataset(source) || !source.pool_id) return
    if (blocked()) return
    const accepted = await confirmAction(
      `Copy the active rows of ${namedPool(source)} into this script as ${source.name}? The dataset stops following the data pool: later changes to it will not reach this script.`,
      { title: 'Copy into this script?', confirmLabel: 'Copy rows' },
    )
    if (!accepted || copyingRef.current === scopeRef.current) return
    if (blocked()) return
    const startedIn = scopeRef.current
    copyingRef.current = startedIn
    setCopying({ scope: startedIn, source })
    try {
      // The copy itself loads on first use: most edits never copy rows.
      const { copyLinkedRowsIntoScript } = await import('./linkedRowsCopy')
      await copyLinkedRowsIntoScript({
        index, source, startedIn, getDataPool, blocked, replaceWithLink,
        scope: () => scopeRef.current,
        onError: message => onError?.(message),
        mounted: () => mountedRef.current,
        readOnly: () => readOnlyRef.current,
        sources: () => scriptRef.current.data_sources || [],
      })
    } catch (error) {
      // The copy could not load: said only in the script it started in.
      if (!mountedRef.current || scopeRef.current !== startedIn) return
      onError?.(getErrorMessage(error, 'Could not copy the data pool\'s rows.'))
    } finally {
      if (copyingRef.current === startedIn) copyingRef.current = null
      if (mountedRef.current) setCopying(current => (current?.scope === startedIn ? null : current))
    }
  }, [blocked, getDataPool, onError, replaceWithLink])

  const createBlocker = manageAccess === 'allowed' ? '' : DATA_POOL_ACCESS_REASON[manageAccess]

  const linking = useMemo<DataPoolLinking | undefined>(() => {
    if (!projectId) return undefined
    const sources = script.data_sources || []
    return {
      projectId,
      refreshKey,
      linkedColumns,
      manageAccess,
      retryManageAccess: hasRetry ? retryManageAccess : undefined,
      editBlocker,
      copyingSource: copying && copying.scope === copyScope ? copying.source : null,
      linkNotSaved: ledger?.linkNotSaved,
      recordAddedColumn: ledger?.recordAddedColumn,
      sessionOffers: ledger?.offers,
      onDeleteSessionPool: ledger ? poolId => { void ledger.deletePool(poolId) } : undefined,
      onKeepSessionPool: ledger?.keepPool,
      onRecheckSessionPool: ledger?.recheckPool,
      // A refusal goes to onRefused when the caller shows it itself (the Add parameter dialog), else to the editor.
      onLinkNew: readOnly ? undefined : (then, onRefused) => { if (!blocked('', onRefused)) setMode({ kind: 'add', then, onRefused }) },
      onLinkForParameter: readOnly ? undefined : parameterIndex => {
        const parameter = scriptRef.current.parameters?.[parameterIndex]
        if (!parameter || blocked()) return
        if (!parameterReadsDataset(parameter)) {
          onError?.(
            datasetCapableInlineValues(parameter)
              ? `${parameter.name} uses inline values rather than a dataset. Clear its inline values first to link a data pool.`
              : `${parameter.name} is a ${parameter.type || 'non-dataset'} parameter and does not read a dataset.`,
          )
          return
        }
        setMode({ kind: 'add', parameter: { index: parameterIndex, name: parameter.name } })
      },
      onLinkAlias: readOnly ? undefined : alias => { if (!blocked()) setMode({ kind: 'alias', alias }) },
      onReplaceWithDataPool: readOnly ? undefined : (index, preselectPoolId) => {
        const source = sources[index]
        if (!source || isLinkedDataset(source)) return
        const blocker = editBlockerRef.current?.() || replaceBlocker?.(index) || tableStepNameProblem(script, source.name)
        if (blocker) {
          onError?.(blocker)
          return
        }
        setMode({ kind: 'replace', index, expected: source, name: source.name, rows: summarizeInlineData(source).rows, strategy: source.strategy, preselectPoolId })
      },
      onChangeDataPool: readOnly ? undefined : index => {
        const source = sources[index]
        if (!source || !isLinkedDataset(source) || blocked()) return
        setMode({ kind: 'change', index, expected: source, name: source.name, poolId: source.pool_id || '', strategy: source.strategy })
      },
      onCopyIntoScript: readOnly ? undefined : index => { void copyIntoScript(index) },
      onOpenDataPool: openDataPool,
      onLinkLiveTableNew: readOnly ? undefined : () => { if (!blocked()) setLiveMode({ kind: 'add' }) },
      onLinkLiveTableAlias: readOnly ? undefined : alias => { if (!blocked()) setLiveMode({ kind: 'alias', alias }) },
      onChangeLiveTable: readOnly ? undefined : index => {
        const source = sources[index]
        if (!source || !isLiveTableDataset(source) || blocked()) return
        setLiveMode({ kind: 'change', index, expected: source })
      },
      onUpdateLink: readOnly ? undefined : (index, patch, options) => {
        if (blocked()) return false
        const current = scriptRef.current
        const currentSources = current.data_sources || []
        if (!currentSources[index]) return false
        if (options?.expected && !sameDataset(currentSources[index], options.expected)) return false
        const target = options?.parameter
        const parameters = current.parameters || []
        if (target && parameters[target.index]?.name !== target.name) return false
        // One edit, so one Undo takes back the link and the parameter together.
        replaceScript({
          ...current,
          data_sources: currentSources.map((source, at) => (at === index ? { ...source, ...patch } : source)),
          ...(target ? { parameters: parameters.map((item, at) => (at === target.index ? { ...item, column: target.column } : item)) } : {}),
        }, current)
        return true
      },
    }
  }, [blocked, copyIntoScript, copying, copyScope, editBlocker, hasRetry, ledger, linkedColumns, manageAccess, onError, openDataPool, projectId, readOnly, refreshKey, replaceBlocker, replaceScript, retryManageAccess, script])

  // Rows stored as text can be exported; encoded rows cannot be saved as a file here.
  const exportable = mode?.kind === 'replace' && Boolean((mode.expected.inline_data || '').trim()) && !(mode.expected.encoding || '').trim()
  // Exports the rows the dialog will remove: the dataset it started from, if it is still there.
  const exportExpected = (index: number, expected: ScriptDataSource) => {
    if (!sameDataset(scriptRef.current.data_sources?.[index], expected)) {
      onError?.(CHANGED_MESSAGE.replace('nothing was replaced', 'nothing was exported'))
      return
    }
    exportRows?.(scriptRef.current.data_sources![index], index)
  }
  const dialog: LinkDataPoolDialogMountProps | null = mode && projectId ? {
    projectId,
    script,
    mode,
    refreshKey,
    onClose: () => setMode(null),
    onCreateDataPool: createDataPool ? () => { setMode(null); createDataPool() } : undefined,
    createDataPoolBlocker: createBlocker,
    onRetryAccess: manageAccess === 'failed' && hasRetry ? retryManageAccess : undefined,
    exportFormat: (mode.kind === 'replace' ? (mode.expected.type || 'csv') : 'csv').trim().toUpperCase(),
    onExportRows: mode.kind === 'replace' && exportRows && exportable ? () => exportExpected(mode.index, mode.expected) : undefined,
    onExportLocalRows: mode.kind === 'add' && mode.parameter && exportRows
      ? (index, expected) => exportExpected(index, expected)
      : undefined,
    replaceBlocker: mode.kind === 'add' && mode.parameter ? replaceBlocker : undefined,
    onLink: (source: ScriptDataSource, resolution?: LinkDataPoolParameterResolution) => {
      setMode(null)
      const report = (mode.kind === 'add' && mode.onRefused) || onError
      // The Source pane may have been edited while the dialog was open.
      if (blocked('Nothing was linked: ', report)) return
      if (mode.kind === 'replace') {
        if (!replaceWithLink(mode.index, mode.expected, source, `${source.name} now reads ${namedPool(source)}. Undo structural edit restores its own rows. Save the script to keep the link.`)) return
      } else if (mode.kind === 'change') {
        if (!replaceWithLink(mode.index, mode.expected, source, `${source.name} now links ${namedPool(source)}. Save the script to keep the change.`)) return
      } else {
        const current = scriptRef.current
        const sources = current.data_sources || []
        const parameterAt = mode.kind === 'add' && mode.parameter ? mode.parameter : null
        const parameter = parameterAt ? current.parameters?.[parameterAt.index] : undefined
        if (parameterAt && (!parameter || parameter.name !== parameterAt.name)) {
          onError?.(`The parameter ${parameterAt.name} was renamed or removed while the dialog was open, so nothing was linked. Try again.`)
          return
        }
        if (parameterAt && parameter && !parameterReadsDataset(parameter)) {
          onError?.(
            !resolution && datasetCapableInlineValues(parameter)
              ? `${parameter.name} uses inline values rather than a dataset. Clear its inline values first to link a data pool.`
              : CHANGED_MESSAGE,
          )
          return
        }

        const unusedLocalRemovalBlocker = (index: number, sourceName: string): string => (
          replaceBlocker(index) || (sourceName ? tableStepNameProblem(current, sourceName) : '')
        )
        const matchesExpectedPoolLink = (existingLink: ScriptDataSource | undefined, expectedLink?: ScriptDataSource): existingLink is ScriptDataSource => Boolean(
          existingLink
          && isLinkedDataset(existingLink)
          && (!expectedLink || (
            sameDataset(existingLink, expectedLink)
            && JSON.stringify(existingLink.columns || []) === JSON.stringify(expectedLink.columns || [])
          ))
          && (existingLink.pool_id || '').trim() === (source.pool_id || '').trim(),
        )

        if (parameterAt && resolution?.kind === 'replace_local') {
          const { localIndex, expected } = resolution
          if (
            !sameDataset(sources[localIndex], expected)
            || normalizeParameterDataLookup(parameter?.data_source) !== normalizeParameterDataLookup(expected.name)
          ) {
            onError?.(CHANGED_MESSAGE)
            return
          }
          const blocker = unusedLocalRemovalBlocker(localIndex, expected.name)
          if (blocker) {
            onError?.(blocker)
            return
          }
          const liveDirectRead = linkRunReadColumns(scriptWithoutParameterSourceBindings(current), expected.name)
          const checkFacts: RunColumnFacts | null = resolution.facts || (source.columns
            ? {
              columns: source.columns,
              row_columns: source.columns,
              empty_columns: [],
              active_rows: 1,
              scanned_rows: 1,
              complete: resolution.columnsComplete ?? true,
            }
            : null)
          if (liveDirectRead.length > 0 && checkFacts) {
            const refusals = linkColumnProblems(liveDirectRead, checkFacts)
            if (refusals.length > 0) {
              onError?.(`${refusals.join(' ')} Choose another data pool, or add the column in Test data.`)
              return
            }
          }
          const nextSource: ScriptDataSource = { ...source, name: expected.name }
          const withReplacedSource: ScriptDefinition = {
            ...current,
            data_sources: sources.map((existing, at) => (at === localIndex ? nextSource : existing)),
          }
          const plan = analyzeParameterTableSwitch(withReplacedSource, parameterAt.index, expected.name, source.columns || [], {
            columnsComplete: resolution.columnsComplete ?? true,
          })
          const result = applyParameterTableSwitch(withReplacedSource, plan, { scope: 'all', removeUnusedSource: false })
          replaceScript(result.script, current)
          const movedNames = [plan.selectedParameter?.name, ...plan.siblingParameters.map(item => item.name)].filter(Boolean)
          const movedIndices = [parameterAt.index, ...plan.siblingParameters.map(item => item.index)]
          const keptSameLine = movedIndices.some(idx => Boolean(result.script.parameters?.[idx]?.same_line_as?.trim()))
          const detachedSuffix = result.detachedNames.length > 0
            ? ` Reset Same row as to Sequential on ${result.detachedNames.join(', ')}.`
            : ''
          const fallbackNotices = plan.columnMappings
            .filter(mapping => mapping.match === 'fallback')
            .map(mapping => `Mapped ${mapping.parameterName} to ${mapping.nextColumn} (column "${mapping.previousColumn || 'none'}" was not found in ${expected.name}).`)
          const fallbackSuffix = fallbackNotices.length > 0 ? ` ${fallbackNotices.join(' ')}` : ''
          const nextCol = result.script.parameters?.[parameterAt.index]?.column
          const notice = movedNames.length > 1
            ? `Linked ${expected.name} to ${namedPool(nextSource)} for ${movedNames.length} parameters (${movedNames.join(', ')})${result.detachedNames.length === 0 && keptSameLine ? ', preserving Same row as settings' : ''}.${detachedSuffix}${fallbackSuffix} Save the script to keep the link.`
            : `Linked ${expected.name} to ${namedPool(nextSource)}; ${parameter!.name} reads ${nextCol ? `its column ${nextCol}` : 'it'}.${detachedSuffix}${fallbackSuffix} Save the script to keep the link.`
          onReplaced?.(localIndex, nextSource, notice, false)
          mode.then?.(nextSource)
          return
        }

        if (parameterAt && resolution?.kind === 'reuse_existing_all') {
          const { localIndex, expected, existingIndex, existingExpected, removeLocalSource } = resolution
          const existingLink = sources[existingIndex]
          if (
            !sameDataset(sources[localIndex], expected)
            || normalizeParameterDataLookup(parameter?.data_source) !== normalizeParameterDataLookup(expected.name)
            || !matchesExpectedPoolLink(existingLink, existingExpected)
          ) {
            onError?.(CHANGED_MESSAGE)
            return
          }
          const blocker = removeLocalSource ? unusedLocalRemovalBlocker(localIndex, expected.name) : ''
          if (blocker) {
            onError?.(blocker)
            return
          }
          const refreshedLink: ScriptDataSource = {
            ...existingLink,
            pool_name: source.pool_name || existingLink.pool_name,
            columns: source.columns !== undefined ? source.columns : existingLink.columns,
          }
          const withRefreshedLink: ScriptDefinition = {
            ...current,
            data_sources: sources.map((item, at) => (at === existingIndex ? refreshedLink : item)),
          }
          const plan = analyzeParameterTableSwitch(withRefreshedLink, parameterAt.index, refreshedLink.name, refreshedLink.columns || [], {
            columnsComplete: resolution.columnsComplete ?? true,
          })
          const result = applyParameterTableSwitch(withRefreshedLink, plan, { scope: 'all', removeUnusedSource: removeLocalSource })
          replaceScript(result.script, current)
          if (result.removedSourceIndex !== null) {
            onRemovedDataset(
              result.removedSourceIndex,
              findDataSourceIndexByName(result.script.data_sources, refreshedLink.name),
              result.removedSourceName || expected.name,
            )
          }
          onNotice?.(result.notice)
          mode.then?.(refreshedLink)
          return
        }

        const verifySingleLocalRemoval = (): string | null => {
          if (!parameter) {
            onError?.(CHANGED_MESSAGE)
            return null
          }
          if (resolution?.kind === 'single_parameter' && resolution.expectedLocalName !== undefined) {
            if (normalizeParameterDataLookup(parameter.data_source) !== normalizeParameterDataLookup(resolution.expectedLocalName)) {
              onError?.(CHANGED_MESSAGE)
              return null
            }
          }
          if (resolution?.kind !== 'single_parameter' || !resolution.removeLocalSource) return ''
          if (
            resolution.localIndex === undefined
            || !resolution.expectedLocal
            || !sameDataset(sources[resolution.localIndex], resolution.expectedLocal)
            || normalizeParameterDataLookup(parameter.data_source) !== normalizeParameterDataLookup(resolution.expectedLocal.name)
          ) {
            onError?.(CHANGED_MESSAGE)
            return null
          }
          return unusedLocalRemovalBlocker(resolution.localIndex, resolution.expectedLocal.name)
        }

        if (parameterAt && resolution?.kind === 'single_parameter' && resolution.reuseExistingIndex !== undefined) {
          const existingIndex = resolution.reuseExistingIndex
          const existingLink = sources[existingIndex]
          if (!matchesExpectedPoolLink(existingLink, resolution.existingExpected)) {
            onError?.(CHANGED_MESSAGE)
            return
          }
          const removeBlocker = verifySingleLocalRemoval()
          if (removeBlocker === null) return
          if (removeBlocker) {
            onError?.(removeBlocker)
            return
          }
          const refreshedLink: ScriptDataSource = {
            ...existingLink,
            pool_name: source.pool_name || existingLink.pool_name,
            columns: source.columns !== undefined ? source.columns : existingLink.columns,
          }
          const withRefreshedLink: ScriptDefinition = {
            ...current,
            data_sources: sources.map((item, at) => (at === existingIndex ? refreshedLink : item)),
          }
          const plan = analyzeParameterTableSwitch(withRefreshedLink, parameterAt.index, refreshedLink.name, refreshedLink.columns || [], {
            columnsComplete: resolution.columnsComplete ?? true,
          })
          const result = applyParameterTableSwitch(withRefreshedLink, plan, {
            scope: 'single',
            removeUnusedSource: Boolean(resolution.removeLocalSource),
          })
          replaceScript(result.script, current)
          if (result.removedSourceIndex !== null) {
            onRemovedDataset(
              result.removedSourceIndex,
              findDataSourceIndexByName(result.script.data_sources, refreshedLink.name),
              result.removedSourceName || '',
            )
          }
          onNotice?.(result.notice)
          mode.then?.(refreshedLink)
          return
        }

        if (sources.some(existing => existing.name.trim().toLowerCase() === source.name.trim().toLowerCase())) {
          report(`The script already has a dataset named ${source.name}. Choose another name.`)
          return
        }
        if (parameterAt && parameter) {
          const removeLocal = Boolean(resolution?.kind === 'single_parameter' && resolution.removeLocalSource)
          const removeBlocker = verifySingleLocalRemoval()
          if (removeBlocker === null) return
          if (removeBlocker) {
            onError?.(removeBlocker)
            return
          }
          // One edit: the link and the parameter that reads it, detaching any crossed same_line_as link cleanly.
          const withNewSource: ScriptDefinition = { ...current, data_sources: [...sources, source] }
          const columnsComplete = resolution?.kind === 'single_parameter' ? (resolution.columnsComplete ?? true) : true
          const plan = analyzeParameterTableSwitch(withNewSource, parameterAt.index, source.name, source.columns || [], { columnsComplete })
          const result = applyParameterTableSwitch(withNewSource, plan, { scope: 'single', removeUnusedSource: removeLocal })
          replaceScript(result.script, current)
          if (result.removedSourceIndex !== null) {
            onRemovedDataset(
              result.removedSourceIndex,
              findDataSourceIndexByName(result.script.data_sources, source.name),
              result.removedSourceName || '',
            )
          }
          const column = result.script.parameters?.[parameterAt.index]?.column || ''
          const baseMessage = `Linked ${source.name} to ${namedPool(source)}; ${parameter.name} reads ${column ? `its column ${column}` : 'it'}. Save the script to keep the link.`
          const detachedSuffix = result.detachedNames.length > 0
            ? ` Reset Same row as to Sequential on ${result.detachedNames.join(', ')}.`
            : ''
          const removedSuffix = result.removedSourceName
            ? ` Removed unused local dataset ${result.removedSourceName}.`
            : ''
          onNotice?.(`${baseMessage}${detachedSuffix}${removedSuffix}`)
          mode.then?.(source)
          return
        }
        replaceScript({ ...current, data_sources: [...sources, source] }, current)
        if (mode.then) {
          onNotice?.(`Linked ${source.name} to ${namedPool(source)}. The dataset stays in the script even if you cancel this parameter; Undo structural edit removes it.`)
        } else {
          onLinked(sources.length, source)
        }
      }
      mode.then?.(source)
    },
  } : null

  const startMove = useCallback((index: number) => {
    const source = scriptRef.current.data_sources?.[index]
    if (!source || readOnlyRef.current || blocked()) return
    // The rows the author sees now: the structured dataset, with no Source edits waiting.
    setMoving({ index, source, scope: scopeRef.current, projectId: projectId || '' })
  }, [blocked, projectId])

  const moveDialog: MoveDatasetToPoolDialogProps | null = moving && projectId ? {
    source: moving.source,
    projectId,
    editBlocker: () => editBlockerRef.current?.() || '',
    onClose: () => setMoving(null),
    // Deleted again by the dialog that made it: not pending any more.
    onDeleted: poolId => ledgerRef.current?.forgetPool(poolId),
    // The data pool exists (and holds the rows it says): recorded even when the link cannot land, once,
    // in the script the move started in; when the editor moved on or closed, the next editor is told.
    onCreated: entry => {
      invalidateDataPools(moving.projectId)
      // The editor moved on or closed: the dialog tells the next editor, under the owner it opened under.
      if (!mountedRef.current || scopeRef.current !== moving.scope) return false
      ledgerRef.current?.recordCreatedPool(entry)
      return true
    },
    onMoved: (pool, columns) => {
      const { index, source } = moving
      setMoving(null)
      const rows = datasetPoolCSV(source).rows
      const notLinked = `The data pool ${pool.name} was created with the ${groupThousands(rows)} row${rows === 1 ? '' : 's'}, but ${source.name} was not linked to it`
      if (blocked(`${notLinked}: `)) return
      replaceWithLink(
        index,
        source,
        linkedDatasetFor(pool, source.name, columns, source.strategy || 'sequential'),
        `Moved ${groupThousands(rows)} row${rows === 1 ? '' : 's'} to the new data pool ${pool.name} and linked ${source.name} to it. Save the script to keep the link; Undo structural edit restores the script's rows, and the data pool stays.`,
        `${notLinked} because the datasets changed meanwhile. Use "Use a data pool instead" on the dataset to link ${pool.name}.`,
      )
    },
    onLinkExisting: pool => {
      const { index, source } = moving
      setMoving(null)
      if (!sameDataset(scriptRef.current.data_sources?.[index], source)) {
        onError?.('The datasets changed while this was open, so nothing was replaced. Try again.')
        return
      }
      linking?.onReplaceWithDataPool?.(index, pool.id)
    },
  } : null

  const liveDialog: LinkLiveTableDialogMountProps | null = liveMode && projectId ? {
    projectId,
    script,
    mode: liveMode,
    manageAccess,
    onClose: () => setLiveMode(null),
    onLink: source => {
      const current = liveMode
      setLiveMode(null)
      if (blocked('Nothing was linked: ')) return
      if (current.kind === 'change') {
        replaceWithLink(current.index, current.expected, source, `${source.name} now uses the changed live table. Save the script to keep the change.`)
        return
      }
      const script = scriptRef.current
      const sources = script.data_sources || []
      if (sources.some(existing => existing.name.trim().toLowerCase() === source.name.trim().toLowerCase())) {
        onError?.(`The script already has a dataset named ${source.name}. Choose another name.`)
        return
      }
      replaceScript({ ...script, data_sources: [...sources, source] }, script)
      onLinked(sources.length, source)
    },
  } : null

  return { linking, dialog, liveDialog, moveDialog, startMove, replaceWithLink, linkedColumns }
}
