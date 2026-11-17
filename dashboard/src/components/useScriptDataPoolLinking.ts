import { useCallback, useEffect, useMemo, useRef, useState } from 'react'

import { useScriptApi } from '../hooks/api/useScriptApi'
import { useMaybeApi } from '../hooks/useMaybeApi'
import type { SharedDataPool } from '../types/dataPools'
import type { ScriptDataSource, ScriptDefinition } from '../types/scripts'
import { getErrorMessage } from '../utils/errorUtils'
import { summarizeInlineData } from './inlineDataCodec'
import type { LinkDataPoolMode } from './LinkDataPoolDialog'
import type { LinkDataPoolDialogMountProps } from './LinkDataPoolDialogMount'
import type { DataPoolLinking } from './LinkedDatasetWorkspace'
import {
  dataPoolColumns,
  isActiveDataPoolRow,
  isLinkedDataset,
  parameterColumnForLink,
  sameDataset,
  tableStepNameProblem,
} from './linkedDatasetModel'
import type { DataPoolManageAccess } from './useCanManageDataPools'
import { rowsToCSV } from './ux/dataRowGridModel'
import { confirmAction } from './ux/confirmAction'

/** The most a dataset copied into a script may hold, as the editor's own file import allows. */
export const COPY_INTO_SCRIPT_MAX_BYTES = 8 * 1024 * 1024
const COPY_PAGE_ROWS = 100

const CHANGED_MESSAGE = 'The datasets changed while this was running, so nothing was replaced. Try again.'

function isConflict(error: unknown): boolean {
  return typeof error === 'object' && error !== null && (error as { status?: unknown }).status === 409
}

/** "the data pool Users", or "the data pool" when the link has no name. */
const namedPool = (source: Pick<ScriptDataSource, 'pool_name'>) => {
  const name = (source.pool_name || '').trim()
  return name ? `the data pool ${name}` : 'the data pool'
}
const NamedPool = (source: Pick<ScriptDataSource, 'pool_name'>) => `T${namedPool(source).slice(1)}`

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
  /** Reports an edit done where the author is (a parameter was pointed at a new link). */
  onNotice?: (message: string) => void
  /** Why the dataset at index cannot be replaced now (edits not applied yet), or ''. */
  replaceBlocker?: (index: number) => string
  /** Why no structural edit can land now (unapplied Source edits), or ''. Checked when a background copy finishes. */
  editBlocker?: () => string
  openDataPool: (poolId: string) => void
  /** Changes when a data pool may have changed; linked views read again. */
  refreshKey?: number
  /** Opens Test data to create a data pool, for viewers who may. */
  createDataPool?: () => void
  /** Downloads the rows a local dataset holds (before a data pool replaces them). */
  exportRows?: (source: ScriptDataSource, index: number) => void
  /** The script being edited (its id, or its project when new): data pools noted as created belong to it. */
  scope?: string
  /** Whether the viewer may change data pools (create one, add a column). */
  manageAccess?: DataPoolManageAccess
  /** Reports a failure the editor shows. */
  onError?: (message: string) => void
}

/** The editor's linking of datasets to project data pools: what the data dialog offers, and the dialog itself. */
export function useScriptDataPoolLinking({
  projectId,
  readOnly,
  script,
  replaceScript,
  onLinked,
  onReplaced,
  onNotice,
  replaceBlocker,
  editBlocker,
  openDataPool,
  refreshKey = 0,
  createDataPool,
  exportRows,
  scope = '',
  manageAccess = 'denied',
  onError,
}: ScriptDataPoolLinkingOptions): {
  linking: DataPoolLinking | undefined
  dialog: LinkDataPoolDialogMountProps | null
  /** Records a data pool made while editing (Move rows), so its link says so. */
  noteCreatedDataPool: (poolId: string) => void
  /**
   * Turns the dataset at index into source, in place, when it is still the
   * dataset `expected` names. Returns false (and reports why, as changedMessage
   * when given) when it is not.
   */
  replaceWithLink: (index: number, expected: ScriptDataSource, source: ScriptDataSource, message: string, changedMessage?: string, navigate?: boolean) => boolean
} {
  const api = useMaybeApi()
  const { getDataPool: scriptGetDataPool } = useScriptApi()
  const getDataPool = api?.getDataPool ?? scriptGetDataPool
  const [mode, setMode] = useState<LinkDataPoolMode | null>(null)
  // Data pools created while editing this script; another script starts with none.
  const [createdState, setCreatedState] = useState<{ scope: string; ids: ReadonlySet<string> }>({ scope, ids: new Set() })
  const created = useMemo<ReadonlySet<string>>(() => (createdState.scope === `${projectId || ''}:${scope}` ? createdState.ids : new Set()), [createdState, projectId, scope])
  // The copy running, and the script it started in: another script shows none.
  const [copying, setCopying] = useState<{ scope: string; index: number } | null>(null)
  // The script a running copy started in, if any: a copy in another script does not hold this one up.
  const copyingRef = useRef<string | null>(null)
  const mountedRef = useRef(true)
  useEffect(() => {
    mountedRef.current = true
    return () => { mountedRef.current = false }
  }, [])
  const scriptRef = useRef(script)
  scriptRef.current = script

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

  const createdScope = `${projectId || ''}:${scope}`
  const scopeRef = useRef(createdScope)
  scopeRef.current = createdScope
  const noteCreatedDataPool = useCallback((poolId: string) => {
    setCreatedState(previous => ({ scope: createdScope, ids: new Set([...(previous.scope === createdScope ? previous.ids : []), poolId]) }))
  }, [createdScope])

  const copyIntoScript = useCallback(async (index: number) => {
    if (copyingRef.current === scopeRef.current) return
    const source = scriptRef.current.data_sources?.[index]
    if (!source || !isLinkedDataset(source) || !source.pool_id) return
    const poolId = source.pool_id
    const accepted = await confirmAction(
      `Copy the active rows of ${namedPool(source)} into this script as ${source.name}? The dataset stops following the data pool: later changes to it will not reach this script.`,
      { title: 'Copy into this script?', confirmLabel: 'Copy rows' },
    )
    if (!accepted || copyingRef.current === scopeRef.current) return
    const startBlocker = editBlocker?.()
    if (startBlocker) {
      onError?.(startBlocker)
      return
    }
    const startedIn = scopeRef.current
    copyingRef.current = startedIn
    setCopying({ scope: startedIn, index })
    try {
      // The rows a test would copy: every active row, read page by page.
      const tooLarge = () => onError?.(`${NamedPool(source)} is too large to copy into a script (limit 8 MB). Keep the link, or export it from Test data.`)
      const encoder = new TextEncoder()
      const active: Array<Record<string, string>> = []
      let bytes = 0
      let pool: SharedDataPool | null = null
      let cursor = ''
      for (;;) {
        const page = await getDataPool(poolId, { limit: COPY_PAGE_ROWS, cursor })
        // The editor closed or moved to another script: stop reading.
        if (!mountedRef.current || scopeRef.current !== startedIn) return
        pool = page.data_pool
        for (const row of page.rows || []) {
          if (!isActiveDataPoolRow(row)) continue
          const data = row.data || {}
          // A running estimate stops early; the file itself is measured below.
          bytes += Object.values(data).reduce((size, value) => size + encoder.encode(value).length + 1, 1)
          if (bytes > COPY_INTO_SCRIPT_MAX_BYTES) {
            tooLarge()
            return
          }
          active.push(data)
        }
        if (!page.has_more) break
        // More rows with no way to ask for them: stop rather than copy part of the data pool.
        if (!page.next_cursor) throw new Error(`${NamedPool(source)} did not say how to read its next rows. Try again.`)
        cursor = page.next_cursor
      }
      if (active.length === 0) {
        onError?.(`${NamedPool(source)} has no active rows to copy. Keep the link, or add rows in Test data.`)
        return
      }
      const columns = dataPoolColumns(pool, active.map(data => ({ data })))
      const text = rowsToCSV(columns, active)
      if (encoder.encode(text).length > COPY_INTO_SCRIPT_MAX_BYTES) {
        tooLarge()
        return
      }
      // The copy lands where the author is now: the same script, no Source edits waiting, and the link's strategy as it is now.
      if (scopeRef.current !== startedIn) return
      const blocker = editBlocker?.()
      if (blocker) {
        onError?.(`The rows of ${namedPool(source)} were not copied: ${blocker}`)
        return
      }
      const now = scriptRef.current.data_sources?.[index]
      const copy: ScriptDataSource = { name: source.name, type: 'csv', strategy: now?.strategy || source.strategy || 'sequential', first_row_header: true, inline_data: text }
      const rows = active.length
      replaceWithLink(index, source, copy, `Copied ${rows.toLocaleString()} row${rows === 1 ? '' : 's'} of ${namedPool(source)} into ${source.name}. Undo structural edit links it again.`, undefined, false)
    } catch (error) {
      // A copy from a script the editor no longer shows reports nothing here.
      if (!mountedRef.current || scopeRef.current !== startedIn) return
      onError?.(isConflict(error)
        ? `${NamedPool(source)} changed while its rows were being read. Try again.`
        : getErrorMessage(error, 'Could not copy the data pool\'s rows.'))
    } finally {
      if (copyingRef.current === startedIn) copyingRef.current = null
      if (mountedRef.current) setCopying(current => (current?.scope === startedIn ? null : current))
    }
  }, [editBlocker, getDataPool, onError, replaceWithLink])

  const linking = useMemo<DataPoolLinking | undefined>(() => {
    if (!projectId) return undefined
    const sources = script.data_sources || []
    return {
      projectId,
      refreshKey,
      createdDataPools: created,
      manageAccess,
      copyingIndex: copying && copying.scope === createdScope ? copying.index : null,
      onLinkNew: readOnly ? undefined : then => setMode({ kind: 'add', then }),
      onLinkForParameter: readOnly ? undefined : parameterIndex => {
        const parameter = scriptRef.current.parameters?.[parameterIndex]
        if (!parameter) return
        setMode({ kind: 'add', parameter: { index: parameterIndex, name: parameter.name } })
      },
      onLinkAlias: readOnly ? undefined : alias => setMode({ kind: 'alias', alias }),
      onReplaceWithDataPool: readOnly ? undefined : (index, preselectPoolId) => {
        const source = sources[index]
        if (!source || isLinkedDataset(source)) return
        const blocker = replaceBlocker?.(index) || tableStepNameProblem(script, source.name)
        if (blocker) {
          onError?.(blocker)
          return
        }
        setMode({ kind: 'replace', index, expected: source, name: source.name, rows: summarizeInlineData(source).rows, strategy: source.strategy, preselectPoolId })
      },
      onChangeDataPool: readOnly ? undefined : index => {
        const source = sources[index]
        if (!source || !isLinkedDataset(source)) return
        setMode({ kind: 'change', index, expected: source, name: source.name, poolId: source.pool_id || '', strategy: source.strategy })
      },
      onCopyIntoScript: readOnly ? undefined : index => { void copyIntoScript(index) },
      onOpenDataPool: openDataPool,
      onUpdateLink: readOnly ? undefined : (index, patch, options) => {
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
  }, [copyIntoScript, copying, createdScope, created, manageAccess, onError, openDataPool, projectId, readOnly, refreshKey, replaceBlocker, replaceScript, script])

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
    onClose: () => setMode(null),
    onCreateDataPool: createDataPool ? () => { setMode(null); createDataPool() } : undefined,
    onExportRows: mode.kind === 'replace' && exportRows && exportable ? () => exportExpected(mode.index, mode.expected) : undefined,
    onLink: source => {
      setMode(null)
      if (mode.kind === 'replace') {
        if (!replaceWithLink(mode.index, mode.expected, source, `${source.name} now reads ${namedPool(source)}. Undo structural edit restores its own rows. Save the script to keep the link.`)) return
      } else if (mode.kind === 'change') {
        if (!replaceWithLink(mode.index, mode.expected, source, `${source.name} now links ${namedPool(source)}. Save the script to keep the change.`)) return
      } else {
        const current = scriptRef.current
        const sources = current.data_sources || []
        if (sources.some(existing => existing.name.trim().toLowerCase() === source.name.trim().toLowerCase())) {
          onError?.(`The script already has a dataset named ${source.name}. Choose another name.`)
          return
        }
        const parameterAt = mode.kind === 'add' && mode.parameter ? mode.parameter : null
        const parameter = parameterAt ? current.parameters?.[parameterAt.index] : undefined
        if (parameterAt && parameter && parameter.name === parameterAt.name) {
          // One edit: the link and the parameter that reads it, so one Undo takes both back.
          const column = parameterColumnForLink(source.columns || [], parameter.column, parameter.name)
          replaceScript({
            ...current,
            data_sources: [...sources, source],
            parameters: (current.parameters || []).map((item, at) => (at === parameterAt.index ? { ...item, data_source: source.name, column } : item)),
          }, current)
          onNotice?.(`Linked ${source.name} to ${namedPool(source)}; ${parameter.name} reads ${column ? `its column ${column}` : 'it'}. Save the script to keep the link.`)
          return
        }
        if (parameterAt) {
          onError?.(`The parameter ${parameterAt.name} was renamed or removed while the dialog was open, so nothing was linked. Try again.`)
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

  return { linking, dialog, noteCreatedDataPool, replaceWithLink }
}
