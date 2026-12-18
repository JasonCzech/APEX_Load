import { useEffect, useId, useMemo, useRef, useState, type FormEvent } from 'react'

import { useScriptApi } from '../hooks/api/useScriptApi'
import { useMaybeApi } from '../hooks/useMaybeApi'
import type { SharedDataPool, SharedDataPoolListEntry } from '../types/dataPools'
import type { ScriptDataSource, ScriptDefinition } from '../types/scripts'
import { getErrorMessage } from '../utils/errorUtils'
import {
  dataPoolColumns,
  datasetNameForPool,
  datasetReadColumns,
  linkColumnProblems,
  linkedDatasetFor,
  linkNameProblem,
  linkPickerVerdict,
  linkRunReadColumns,
  linkedSourceColumns,
  runColumnFacts,
  tableStepNameProblem,
  type RunColumnFacts,
} from './linkedDatasetModel'
import { isLiveTableDataset } from './liveTableDatasetLabels'
import { datasetRemovalImpact } from './parameterIntegrity'
import {
  analyzeParameterTableSwitch,
  findExistingPoolLinkIndex,
  formatColumnMappingSummary,
  scriptWithoutParameterSourceBindings,
} from './parameterTableSwitchModel'
import { parameterReadsDataset } from './dslParameterCatalog'
import { findDataSourceIndexByName } from './scriptEditorImportModel'
import { STRATEGY_OPTION_LABELS } from './scriptEditorParameterDataModel'
import { DATA_POOL_ACCESS_REASON } from './useCanManageDataPools'
import { useDataPools } from './useDataPools'
import { linkedReadAfter, readLinkedDataPoolPreview } from './useLinkedDataPool'
import ModalDialog from './ux/ModalDialog'
import './LinkDataPoolDialog.css'
import EmptyState from './ux/EmptyState'
import LoadingState from './ux/LoadingState'
import { groupThousands } from '../utils/numberFormat'

/**
 * What the link is for: a new dataset (for a parameter, which then reads it);
 * a name the script reads but does not hold; a dataset whose own rows the
 * data pool replaces; or a link that moves to another data pool. `expected`
 * is the dataset the action started from. `then` runs with the new link once
 * it is in the script (a parameter draft picks it up, say).
 */
export type LinkDataPoolMode = (
  | { kind: 'add'; parameter?: { index: number; name: string }; onRefused?: (message: string) => void }
  | { kind: 'alias'; alias: string }
  | { kind: 'replace'; index: number; expected: ScriptDataSource; name: string; rows: number; strategy?: string; preselectPoolId?: string }
  | { kind: 'change'; index: number; expected: ScriptDataSource; name: string; poolId: string; strategy?: string }
) & { then?: (source: ScriptDataSource) => void }

/** The dataset name a mode links under, or '' when the author names it. */
function fixedName(mode: LinkDataPoolMode): string {
  if (mode.kind === 'alias') return mode.alias
  if (mode.kind === 'replace' || mode.kind === 'change') return mode.name
  return ''
}

const STRATEGIES = ['sequential', 'random', 'unique', 'pop']

export type LinkDataPoolParameterResolution =
  | { kind: 'replace_local'; localIndex: number; expected: ScriptDataSource; columnsComplete?: boolean; facts?: RunColumnFacts }
  | {
    kind: 'reuse_existing_all'
    localIndex: number
    expected: ScriptDataSource
    existingIndex: number
    existingExpected: ScriptDataSource
    removeLocalSource: boolean
    columnsComplete?: boolean
  }
  | (
    { kind: 'single_parameter'; expectedLocalName?: string; columnsComplete?: boolean }
    & (
      | { removeLocalSource: true; localIndex: number; expectedLocal: ScriptDataSource }
      | { removeLocalSource?: false; localIndex?: undefined; expectedLocal?: undefined }
    )
    & (
      | { reuseExistingIndex: number; existingExpected: ScriptDataSource }
      | { reuseExistingIndex?: undefined; existingExpected?: undefined }
    )
  )

export default function LinkDataPoolDialog({
  projectId,
  script,
  mode,
  onLink,
  onClose,
  onCreateDataPool,
  createDataPoolBlocker = '',
  onRetryAccess,
  onExportRows,
  onExportLocalRows,
  replaceBlocker,
  exportFormat = 'CSV',
  refreshKey = 0,
}: {
  projectId: string
  script: ScriptDefinition
  mode: LinkDataPoolMode
  /** Called with the new link; the editor adds it to the script. */
  onLink: (source: ScriptDataSource, resolution?: LinkDataPoolParameterResolution) => void
  onClose: () => void
  /** Opens Test data to create a data pool. */
  onCreateDataPool?: () => void
  /** Why the viewer cannot create a data pool now (no permission, still checking, check failed), or ''. */
  createDataPoolBlocker?: string
  /** Checks the viewer's access again after a failed check. */
  onRetryAccess?: () => void
  /** Replace mode: downloads the rows the script holds now, before they are removed. */
  onExportRows?: () => void
  /** Parameter-scoped local-to-shared replacement: exports a specific local dataset's rows first. */
  onExportLocalRows?: (index: number, expected: ScriptDataSource) => void
  /** Why a local dataset at index cannot currently be replaced or removed (pending edits), or ''. */
  replaceBlocker?: (index: number) => string
  /** The format onExportRows saves the rows in (the dataset's own: CSV, DAT, JSONL). */
  exportFormat?: string
  /** The editor's data pool refresh key: the dialog's read is the one the new link's views reuse. */
  refreshKey?: number
}) {
  const parameterContext = mode.kind === 'add' && mode.parameter ? mode.parameter : null
  const rawParameter = parameterContext ? script.parameters?.[parameterContext.index] || null : null
  const activeParameter = rawParameter && rawParameter.name === parameterContext?.name ? rawParameter : null
  const localIndex = parameterContext && activeParameter && parameterReadsDataset(activeParameter) && activeParameter.data_source?.trim()
    ? findDataSourceIndexByName(script.data_sources, activeParameter.data_source)
    : null
  const candidateLocalSource = localIndex !== null ? script.data_sources?.[localIndex] || null : null
  const localSource = candidateLocalSource
    && (candidateLocalSource.type || '').trim().toLowerCase() !== 'data_pool'
    && !isLiveTableDataset(candidateLocalSource)
    ? candidateLocalSource
    : null
  const localPendingBlocker = localSource && localIndex !== null ? (replaceBlocker?.(localIndex) || '') : ''
  const tableStepProblem = localSource ? tableStepNameProblem(script, localSource.name) : ''
  const replaceLocalBlockedReason = localPendingBlocker || tableStepProblem
  const localStepReferences = useMemo(
    () => (localSource ? datasetRemovalImpact(script, localSource.name).stepPaths : []),
    [localSource, script],
  )

  const api = useMaybeApi()
  const { getDataPool: scriptGetDataPool } = useScriptApi()
  const getDataPool = api?.getDataPool ?? scriptGetDataPool
  const titleId = useId()
  const pools = useDataPools(projectId)
  const [search, setSearch] = useState('')
  const [selectedId, setSelectedId] = useState(mode.kind === 'replace' ? mode.preselectPoolId || '' : '')
  const [name, setName] = useState(fixedName(mode))
  const [nameTouched, setNameTouched] = useState(false)
  const normalizedLocalStrategy = (localSource?.strategy || '').trim().toLowerCase()
  const defaultLocalStrategy = STRATEGIES.includes(normalizedLocalStrategy) ? normalizedLocalStrategy : 'sequential'
  const [strategy, setStrategy] = useState(
    (mode.kind === 'replace' || mode.kind === 'change') && mode.strategy
      ? mode.strategy
      : defaultLocalStrategy,
  )
  const [parameterScope, setParameterScope] = useState<'all' | 'single'>(() => (replaceLocalBlockedReason ? 'single' : 'all'))
  const [removeUnusedLocal, setRemoveUnusedLocal] = useState(() => !replaceLocalBlockedReason)
  const [reuseExistingAlias, setReuseExistingAlias] = useState(true)
  const [busy, setBusy] = useState(false)
  // What a run reads of the chosen data pool's columns, once read.
  const [chosen, setChosen] = useState<{ poolId: string; facts: RunColumnFacts } | null>(null)
  const [chosenError, setChosenError] = useState<{ poolId: string; message: string } | null>(null)
  const [retry, setRetry] = useState(0)
  const [error, setError] = useState('')
  // Replace: the data pool passed every check; the author confirms that the script's own rows go.
  const [confirming, setConfirming] = useState<ScriptDataSource | null>(null)
  // The confirm step replaces the form: focus moves to its heading, so it is read out.
  const confirmHeadingRef = useRef<HTMLSpanElement | null>(null)
  useEffect(() => {
    if (confirming) confirmHeadingRef.current?.focus()
  }, [confirming])
  const mountedRef = useRef(true)
  // Set in the setup too: StrictMode runs the cleanup once before the dialog stays mounted.
  useEffect(() => {
    mountedRef.current = true
    return () => { mountedRef.current = false }
  }, [])

  const safeClose = () => { if (!busy) onClose() }

  // A replaced or moved dataset keeps its name, so every step and parameter
  // that reads it reads the data pool; a column it lacks would break them.
  const keepsName = mode.kind === 'replace' || mode.kind === 'change'
  // The columns a run checks for the dataset name, by the controller's rule.
  const runRead = useMemo(() => (fixedName(mode) ? linkRunReadColumns(script, fixedName(mode)) : []), [mode, script])
  // The columns each data pool's verdict counts: for a kept name the ones
  // Continue judges, so the list and the button agree; else every column the
  // editor sees the script read.
  const read = useMemo(() => (keepsName ? runRead : fixedName(mode) ? datasetReadColumns(script, fixedName(mode)) : []), [keepsName, mode, runRead, script])
  const currentPoolId = mode.kind === 'change' ? mode.poolId : ''
  const shown = useMemo(() => {
    const query = search.trim().toLowerCase()
    return pools.activePools.filter(pool => pool.id !== currentPoolId && (!query || pool.name.toLowerCase().includes(query)))
  }, [currentPoolId, pools.activePools, search])
  const selected = pools.activePools.find(pool => pool.id === selectedId && pool.id !== currentPoolId) || null
  const selectedFacts = chosen && chosen.poolId === selectedId ? chosen.facts : null

  // The chosen data pool's columns as a run reads them, through the reader the
  // linked dataset views share: the read is reused once the link is made.
  const readRunColumns = async (poolId: string): Promise<RunColumnFacts> => {
    const { response } = await readLinkedDataPoolPreview(getDataPool, poolId, linkedReadAfter(poolId, refreshKey))
    const rows = response.rows || []
    return runColumnFacts(response.data_pool, rows, response.total ?? response.count ?? rows.length, response.run_columns)
  }
  useEffect(() => {
    if (!selectedId) return undefined
    let cancelled = false
    setChosenError(null)
    readRunColumns(selectedId)
      .then(facts => { if (!cancelled) setChosen({ poolId: selectedId, facts }) })
      .catch(cause => { if (!cancelled) setChosenError({ poolId: selectedId, message: getErrorMessage(cause, 'Could not read the data pool.') }) })
    return () => { cancelled = true }
  }, [selectedId, retry]) // eslint-disable-line react-hooks/exhaustive-deps
  const selectedError = chosenError && chosenError.poolId === selectedId ? chosenError.message : ''
  const activeReadsDataset = Boolean(activeParameter && parameterReadsDataset(activeParameter))
  const existingPoolLinkIndex = mode.kind === 'add' && parameterContext && activeReadsDataset && selectedId
    ? findExistingPoolLinkIndex(script.data_sources, selectedId, localIndex ?? undefined)
    : -1
  const existingPoolLink = existingPoolLinkIndex >= 0 ? script.data_sources?.[existingPoolLinkIndex] || null : null
  const effectiveParameterScope: 'all' | 'single' = replaceLocalBlockedReason ? 'single' : parameterScope
  const replacesLocalInPlace = Boolean(
    parameterContext
    && activeReadsDataset
    && localSource
    && effectiveParameterScope === 'all'
    && !replaceLocalBlockedReason
    && !(existingPoolLink && localStepReferences.length === 0),
  )
  const reusesExistingForAll = Boolean(
    parameterContext
    && activeReadsDataset
    && localSource
    && effectiveParameterScope === 'all'
    && !replaceLocalBlockedReason
    && existingPoolLink
    && localStepReferences.length === 0,
  )
  const reusesExistingForSingle = Boolean(
    parameterContext
    && activeReadsDataset
    && (!localSource || effectiveParameterScope === 'single')
    && existingPoolLink
    && reuseExistingAlias,
  )
  const usesExistingLink = reusesExistingForAll || reusesExistingForSingle
  const needsNewDatasetName = mode.kind === 'add' && !replacesLocalInPlace && !usesExistingLink
  const nameProblem = needsNewDatasetName ? linkNameProblem(script, name) : ''
  const parameterSwitchPlan = useMemo(() => {
    if (!parameterContext || !activeParameter || !parameterReadsDataset(activeParameter)) return null
    const rawPreviewCols = selectedFacts
      ? selectedFacts.columns
      : selected
        ? dataPoolColumns(selected)
        : []
    const previewCols = usesExistingLink && existingPoolLink && selected
      ? (selectedFacts
        ? linkedSourceColumns(existingPoolLink, { pool: selected, facts: selectedFacts })
        : Array.from(new Set([...(existingPoolLink.columns || []), ...rawPreviewCols])))
      : rawPreviewCols
    const columnsComplete = !selected || !selectedFacts || selectedFacts.complete
    let previewTargetSource: ScriptDataSource | null = null
    if (usesExistingLink && existingPoolLink) {
      previewTargetSource = {
        ...existingPoolLink,
        columns: previewCols.length ? previewCols : existingPoolLink.columns,
      }
    } else if (selected) {
      const aliasName = replacesLocalInPlace && localSource
        ? localSource.name
        : (name.trim() || datasetNameForPool(script, selected.name))
      previewTargetSource = linkedDatasetFor(selected, aliasName, previewCols, strategy)
    }
    return analyzeParameterTableSwitch(
      script,
      parameterContext.index,
      previewTargetSource?.name || '',
      previewCols,
      { targetSourceOverride: previewTargetSource, columnsComplete },
    )
  }, [
    activeParameter,
    existingPoolLink,
    localSource,
    name,
    parameterContext,
    replacesLocalInPlace,
    script,
    selected,
    selectedFacts,
    strategy,
    usesExistingLink,
  ])
  const localSiblings = parameterSwitchPlan?.siblingParameters || []
  const activeDetachedSameLine = parameterContext && selected
    ? (effectiveParameterScope === 'all' && localSource
      ? parameterSwitchPlan?.detachedSameLineOnAllSwitch || []
      : parameterSwitchPlan?.detachedSameLineOnSingleSwitch || [])
    : []
  const shownColumnMappings = useMemo(() => {
    if (!parameterContext || !selected || !parameterSwitchPlan) return []
    const allMoving = effectiveParameterScope === 'all' && Boolean(localSource) && !replaceLocalBlockedReason
    return allMoving
      ? parameterSwitchPlan.columnMappings
      : parameterSwitchPlan.columnMappings.filter(mapping => mapping.parameterIndex === parameterSwitchPlan.parameterIndex)
  }, [effectiveParameterScope, localSource, parameterContext, parameterSwitchPlan, replaceLocalBlockedReason, selected])
  const directStepRunRead = useMemo(
    () => (localSource ? linkRunReadColumns(scriptWithoutParameterSourceBindings(script), localSource.name) : []),
    [localSource, script],
  )
  const localExportable = Boolean(
    localSource
    && (localSource.inline_data || '').trim()
    && !(localSource.encoding || '').trim(),
  )
  const localExportFormat = localSource ? (localSource.type || 'csv').trim().toUpperCase() : 'CSV'

  const choose = (pool: SharedDataPool) => {
    setSelectedId(pool.id)
    setError('')
    if (mode.kind === 'add' && !nameTouched) setName(datasetNameForPool(script, pool.name))
  }

  const submit = async (event: FormEvent) => {
    event.preventDefault()
    if (!selected || busy || nameProblem) return
    setBusy(true)
    setError('')
    // The columns a run reads: the declared ones and every active row's keys.
    let facts = selectedFacts
    if (!facts) {
      try {
        facts = await readRunColumns(selected.id)
      } catch (cause) {
        if (mountedRef.current) {
          setError(getErrorMessage(cause, 'Could not read the data pool.'))
          setBusy(false)
        }
        return
      }
    }
    if (!mountedRef.current) return
    setBusy(false)
    if (keepsName && runRead.length > 0) {
      // A kept name: every step and parameter that reads it reads the data
      // pool, judged as a run judges it; a column the data pool does not
      // have stops it whether or not the data pool has active rows.
      const refusals = linkColumnProblems(runRead, facts)
      if (refusals.length > 0) {
        setError(`${refusals.join(' ')} Choose another data pool, or add the column in Test data.`)
        return
      }
    }
    if (replacesLocalInPlace && localSource && localIndex !== null) {
      if (directStepRunRead.length > 0) {
        const refusals = linkColumnProblems(directStepRunRead, facts)
        if (refusals.length > 0) {
          setError(`${refusals.join(' ')} Choose another data pool, or add the column in Test data.`)
          return
        }
      }
      const link = linkedDatasetFor(selected, localSource.name, facts.columns, strategy)
      onLink(link, { kind: 'replace_local', localIndex, expected: localSource, columnsComplete: facts.complete, facts })
      return
    }
    if (reusesExistingForAll && localSource && localIndex !== null && existingPoolLink) {
      const reusedCols = linkedSourceColumns(existingPoolLink, { pool: selected, facts })
      const link = linkedDatasetFor(selected, existingPoolLink.name, reusedCols, existingPoolLink.strategy || 'sequential')
      onLink(link, {
        kind: 'reuse_existing_all',
        localIndex,
        expected: localSource,
        existingIndex: existingPoolLinkIndex,
        existingExpected: existingPoolLink,
        removeLocalSource: removeUnusedLocal && !replaceLocalBlockedReason && localStepReferences.length === 0,
        columnsComplete: facts.complete,
      })
      return
    }
    if (parameterContext) {
      const linkForConcurrent = linkedDatasetFor(selected, name.trim(), facts.columns, strategy)
      if (!activeParameter) {
        onLink(linkForConcurrent)
        return
      }
      if (!activeReadsDataset) {
        onLink(linkForConcurrent, {
          kind: 'single_parameter',
          expectedLocalName: activeParameter.data_source || '',
          columnsComplete: facts.complete,
          removeLocalSource: false,
        })
        return
      }
      const expectedLocalName = activeParameter.data_source || ''
      const canRemoveSingle = Boolean(
        localSource
        && localIndex !== null
        && localSiblings.length === 0
        && localStepReferences.length === 0
        && !replaceLocalBlockedReason
        && removeUnusedLocal,
      )
      const localRemovalProps = canRemoveSingle && localSource && localIndex !== null
        ? { localIndex, expectedLocal: localSource, removeLocalSource: true as const }
        : { removeLocalSource: false as const }
      if (reusesExistingForSingle && existingPoolLink) {
        const reusedCols = linkedSourceColumns(existingPoolLink, { pool: selected, facts })
        const link = linkedDatasetFor(selected, existingPoolLink.name, reusedCols, existingPoolLink.strategy || 'sequential')
        onLink(link, {
          kind: 'single_parameter',
          reuseExistingIndex: existingPoolLinkIndex,
          existingExpected: existingPoolLink,
          expectedLocalName,
          columnsComplete: facts.complete,
          ...localRemovalProps,
        })
        return
      }
      const link = linkedDatasetFor(selected, name.trim(), facts.columns, strategy)
      onLink(link, {
        kind: 'single_parameter',
        expectedLocalName,
        columnsComplete: facts.complete,
        ...localRemovalProps,
      })
      return
    }
    const link = linkedDatasetFor(selected, name.trim(), facts.columns, strategy)
    if (mode.kind === 'replace') {
      setConfirming(link)
      return
    }
    onLink(link)
  }

  const title = mode.kind === 'alias'
    ? `Link a data pool for ${mode.alias}`
    : mode.kind === 'add' && mode.parameter
      ? `Link a data pool for the parameter ${mode.parameter.name}`
    : mode.kind === 'replace'
      ? `Use a data pool for ${mode.name}`
      : mode.kind === 'change'
        ? `Change the data pool ${mode.name} links`
        : 'Link a data pool'
  // Creating a data pool is offered disabled, with the reason, when the viewer may not (or it is not known yet).
  const createReasonId = `${titleId}-create-reason`
  const createAction = onCreateDataPool && (
    <span>
      <button type="button" className="btn btn-sm btn-secondary" disabled={Boolean(createDataPoolBlocker)} aria-describedby={createDataPoolBlocker ? createReasonId : undefined} onClick={onCreateDataPool}>Create a data pool</button>
      {createDataPoolBlocker && <small id={createReasonId} tabIndex={-1}> {createDataPoolBlocker}</small>}
      {/* The button goes while the check runs: focus stays on the reason, which says so. */}
      {onRetryAccess && <>{' '}<button type="button" className="btn btn-sm btn-ghost" onClick={() => { document.getElementById(createReasonId)?.focus(); onRetryAccess() }}>Try again</button></>}
    </span>
  )
  // Only a viewer known to lack the permission is told to ask someone else.
  const createHint = createDataPoolBlocker && createDataPoolBlocker === DATA_POOL_ACCESS_REASON.denied ? 'Ask a project editor to create one in Test data.' : undefined
  const rowsLabel = (pool: SharedDataPool) => {
    const count = (pool as SharedDataPoolListEntry).row_count
    return typeof count === 'number' ? `${groupThousands(count)} stored row${count === 1 ? '' : 's'}` : ''
  }

  if (confirming && mode.kind === 'replace') {
    return (
      <ModalDialog
        open
        busy={busy}
        title={<span ref={confirmHeadingRef} tabIndex={-1}>Replace the rows of {mode.name}?</span>}
        headerTag="h3"
        size="md"
        className="link-data-pool-dialog"
        onClose={safeClose}
        footer={(
          <>
            <button type="button" className="btn btn-ghost" onClick={() => setConfirming(null)}>Back</button>
            <button type="button" className="btn btn-primary" onClick={() => onLink(confirming)}>Replace rows with the data pool</button>
          </>
        )}
      >
        <p>
          {mode.name} will read the data pool {confirming.pool_name}.{' '}
          {(mode.expected.encoding || '').trim()
            ? 'The rows stored in this script (encoded) are removed from it; Undo structural edit restores them.'
            : mode.rows > 0
              ? `The ${groupThousands(mode.rows)} row${mode.rows === 1 ? '' : 's'} stored in this script are removed from it; Undo structural edit restores them.`
              : 'It holds no rows in this script; where it reads its rows from now is removed, and Undo structural edit restores that.'}
        </p>
        {onExportRows && (
          <p>
            Keep a copy first:{' '}
            <button type="button" className="btn btn-sm btn-secondary" onClick={onExportRows}>Export rows as {exportFormat}</button>
          </p>
        )}
      </ModalDialog>
    )
  }

  return (
    <ModalDialog
      open
      busy={busy}
      title={title}
      headerTag="h3"
      size="md"
      className="link-data-pool-dialog"
      bodyClassName="link-data-pool-form"
      onClose={safeClose}
      onSubmit={event => void submit(event)}
      footer={(
        <>
          <button type="button" className="btn btn-ghost" disabled={busy} onClick={safeClose}>Cancel</button>
          <button type="submit" className="btn btn-primary" disabled={busy || !selected || Boolean(nameProblem)}>
            {busy ? (mode.kind === 'replace' ? 'Checking…' : 'Linking…') : mode.kind === 'replace' ? 'Continue' : mode.kind === 'change' ? 'Change data pool' : 'Link data pool'}
          </button>
        </>
      )}
    >
              <p>
                A test copies the data pool&apos;s active rows when it is created, and a replay reads its first rows when it
                starts. A scenario can still supply different data under the same name.
              </p>
              {mode.kind === 'replace' && (
                <p>{mode.name} keeps its name, so the steps and parameters that read it read the data pool.</p>
              )}
              {pools.loading && pools.pools.length === 0 ? (
                <LoadingState what="data pools" inline />
              ) : pools.error && pools.pools.length === 0 ? (
                <p role="alert">
                  Could not load data pools.{' '}
                  <button type="button" className="btn btn-sm btn-secondary" onClick={() => void pools.refresh()}>Try again</button>
                </p>
              ) : mode.kind === 'change' && pools.activePools.length > 0 && pools.activePools.every(pool => pool.id === currentPoolId) ? (
                <EmptyState compact title="No other data pool to link." hint={createHint} action={createAction} />
              ) : pools.activePools.length === 0 ? (
                <EmptyState
                  compact
                  title={pools.pools.length > 0 ? 'Every data pool in this project is archived.' : 'No data pools yet.'}
                  hint={createHint}
                  action={createAction}
                />
              ) : (
                <>
                  <label>Find a data pool<input type="search" autoComplete="off" value={search} disabled={busy} onChange={event => setSearch(event.target.value)} /></label>
                  <div className="link-data-pool-list" role="radiogroup" aria-label="Data pools">
                    {shown.length === 0 && <p role="status">No data pool matches.</p>}
                    {shown.map(pool => {
                      const columns = dataPoolColumns(pool)
                      // The chosen data pool is judged by its read, as Continue judges it.
                      const verdict = linkPickerVerdict(read, pool, pool.id === selectedId ? selectedFacts : null)
                      const facts = [rowsLabel(pool), columns.length ? `${columns.length} column${columns.length === 1 ? '' : 's'}` : ''].filter(Boolean).join(' · ')
                      return (
                        <label key={pool.id} className={`link-data-pool-option${pool.id === selectedId ? ' is-selected' : ''}`}>
                          <input type="radio" name={`${titleId}-pool`} checked={pool.id === selectedId} disabled={busy} onChange={() => choose(pool)} />
                          <span>
                            <strong>{pool.name}</strong>
                            {facts && <small> {facts}</small>}
                            {verdict && <small className="link-data-pool-verdict"> · {verdict}</small>}
                          </span>
                        </label>
                      )
                    })}
                  </div>
                </>
              )}
              {selected && selectedError && (
                <p role="alert">
                  Could not check the columns of {selected.name}: {selectedError.replace(/\.+$/, '')}.{' '}
                  <button type="button" className="btn btn-sm btn-secondary" onClick={() => setRetry(value => value + 1)}>Try again</button>
                </p>
              )}
              {selected && read.length > 0 && selectedFacts && (() => {
                // What a run would refuse, by the controller's rules over every row, and a column the data pool lacks.
                const notes = linkColumnProblems(runRead, selectedFacts)
                return notes.length > 0
                  ? <ul className="new-test-inline-note" role="status">{notes.map(note => <li key={note}>{note}</li>)}</ul>
                  : null
              })()}
              {replacesLocalInPlace && directStepRunRead.length > 0 && selectedFacts && (() => {
                const notes = linkColumnProblems(directStepRunRead, selectedFacts)
                return notes.length > 0
                  ? <ul className="new-test-inline-note" role="status">{notes.map(note => <li key={note}>{note}</li>)}</ul>
                  : null
              })()}
              {parameterContext && localSource && (
                <fieldset
                  style={{
                    display: 'grid',
                    gap: '0.25rem',
                    margin: 0,
                    padding: '0.25rem 0.375rem',
                    border: '1px solid var(--border)',
                    borderRadius: 6,
                  }}
                  disabled={busy}
                >
                  <legend className="setting-label" style={{ padding: '0 4px' }}>
                    {localSiblings.length > 0
                      ? `Parameters sharing ${localSource.name}`
                      : `Replace ${localSource.name} or add separate link`}
                  </legend>
                  <label className={`link-data-pool-option${effectiveParameterScope === 'all' && !replaceLocalBlockedReason ? ' is-selected' : ''}`}>
                    <input
                      type="radio"
                      name={`${titleId}-param-scope`}
                      checked={effectiveParameterScope === 'all' && !replaceLocalBlockedReason}
                      disabled={busy || Boolean(replaceLocalBlockedReason)}
                      onChange={() => { setParameterScope('all'); setRemoveUnusedLocal(true) }}
                    />
                    <span>
                      <strong>
                        {localSiblings.length > 0
                          ? `Switch dataset ${localSource.name} (${1 + localSiblings.length} parameters)`
                          : existingPoolLink && localStepReferences.length === 0
                            ? `Use existing link "${existingPoolLink.name}"`
                            : `Replace local dataset ${localSource.name} in place`}
                      </strong>
                      <small style={{ display: 'block' }}>
                        {(() => {
                          const detachedOnAll = new Set((parameterSwitchPlan?.detachedSameLineOnAllSwitch || []).map(item => item.parameterIndex))
                          const hasKeptIntraTableSameLine = (
                            Boolean(activeParameter?.same_line_as?.trim()) && !detachedOnAll.has(parameterContext.index)
                          ) || localSiblings.some(item => Boolean(item.parameter.same_line_as?.trim()) && !detachedOnAll.has(item.index))
                          const keepClause = hasKeptIntraTableSameLine
                            ? (detachedOnAll.size > 0
                              ? 'intra-table Same row as settings'
                              : 'Same row as settings')
                            : ''
                          if (existingPoolLink && localStepReferences.length === 0) {
                            return `Uses existing link "${existingPoolLink.name}" for ${localSiblings.length > 0 ? `all ${1 + localSiblings.length} parameters` : parameterContext.name}${localSiblings.length > 0 && keepClause ? ` and keeps ${keepClause} intact` : ''}.`
                          }
                          if (localSiblings.length > 0) {
                            return `Replaces ${localSource.name} in place for ${parameterContext.name} and ${localSiblings.map(item => item.name).join(', ')}${keepClause ? `, keeping ${keepClause} intact` : ''}.`
                          }
                          return `Replaces ${localSource.name}'s local rows with this data pool. Undo structural edit restores its rows.`
                        })()}
                      </small>
                    </span>
                  </label>
                  <label className={`link-data-pool-option${effectiveParameterScope === 'single' ? ' is-selected' : ''}`}>
                    <input
                      type="radio"
                      name={`${titleId}-param-scope`}
                      checked={effectiveParameterScope === 'single'}
                      disabled={busy}
                      onChange={() => { setParameterScope('single'); setRemoveUnusedLocal(false) }}
                    />
                    <span>
                      <strong>Switch only {parameterContext.name}</strong>
                      <small style={{ display: 'block' }}>
                        {localSiblings.length > 0
                          ? `Leaves ${localSiblings.map(item => item.name).join(', ')} on local dataset ${localSource.name}.`
                          : (effectiveParameterScope === 'single' && localStepReferences.length === 0 && !replaceLocalBlockedReason && removeUnusedLocal
                            ? `Switches ${parameterContext.name} and removes unused local dataset ${localSource.name}.`
                            : `Keeps local dataset ${localSource.name} separate.`)}
                      </small>
                    </span>
                  </label>
                  {replaceLocalBlockedReason && (
                    <p className="new-test-inline-note" role="status" style={{ margin: '4px 6px' }}>{replaceLocalBlockedReason}</p>
                  )}
                  {((reusesExistingForAll && localStepReferences.length === 0)
                    || (effectiveParameterScope === 'single' && localSiblings.length === 0 && localStepReferences.length === 0))
                    && !replaceLocalBlockedReason && (
                    <label className="link-data-pool-option" style={{ alignItems: 'center' }}>
                      <input
                        type="checkbox"
                        checked={removeUnusedLocal}
                        disabled={busy}
                        onChange={event => setRemoveUnusedLocal(event.target.checked)}
                      />
                      <span>Remove unused local dataset {localSource.name}</span>
                    </label>
                  )}
                  {(replacesLocalInPlace
                    || (((reusesExistingForAll && localStepReferences.length === 0)
                      || (effectiveParameterScope === 'single' && localSiblings.length === 0 && localStepReferences.length === 0))
                      && !replaceLocalBlockedReason
                      && removeUnusedLocal))
                    && onExportLocalRows && localExportable && localIndex !== null && (
                    <div style={{ padding: '4px 6px' }}>
                      Keep a copy first:{' '}
                      <button
                        type="button"
                        className="btn btn-sm btn-secondary"
                        disabled={busy}
                        onClick={() => onExportLocalRows(localIndex, localSource)}
                      >
                        Export rows as {localExportFormat}
                      </button>
                    </div>
                  )}
                </fieldset>
              )}
              {parameterContext && activeDetachedSameLine.length > 0 && (
                <p className="new-test-inline-note" role="alert">
                  {effectiveParameterScope === 'all' && localSource
                    ? 'Linking this dataset resets '
                    : `Switching only ${parameterContext.name} resets `}
                  <strong>Same row as</strong> to Sequential on{' '}
                  {activeDetachedSameLine.map(item => item.parameterName).join(', ')}.
                </p>
              )}
              {shownColumnMappings.length > 0 && selectedFacts && (
                <div>
                  <strong className="setting-label" style={{ display: 'block', marginBottom: 4 }}>Column mapping</strong>
                  <ul style={{ margin: 0, paddingLeft: '1.25rem' }}>
                    {shownColumnMappings.map(mapping => (
                      <li key={mapping.parameterIndex}>
                        <strong>{mapping.parameterName}</strong>: {formatColumnMappingSummary(mapping)}
                      </li>
                    ))}
                  </ul>
                </div>
              )}
              {parameterContext && activeReadsDataset && existingPoolLink && (!localSource || effectiveParameterScope === 'single') && (
                <div className="new-test-inline-note" role="status">
                  <span>
                    This script already links <strong>{existingPoolLink.pool_name || existingPoolLink.name}</strong> as <code>{existingPoolLink.name}</code>.
                  </span>
                  <label className="link-data-pool-option" style={{ alignItems: 'center', marginTop: 4 }}>
                    <input
                      type="checkbox"
                      checked={reuseExistingAlias}
                      disabled={busy}
                      onChange={event => setReuseExistingAlias(event.target.checked)}
                    />
                    <span>Use {existingPoolLink.name} (keeps Same row as compatible across parameters)</span>
                  </label>
                </div>
              )}
              {needsNewDatasetName && (
                <label>
                  Dataset name
                  <input value={name} disabled={busy} onChange={event => { setName(event.target.value); setNameTouched(true) }} aria-invalid={Boolean(name && nameProblem)} aria-describedby={name && nameProblem ? `${titleId}-name-problem` : undefined} />
                  <small>Steps read it as <code>{`{{data.${name.trim() || '<name>'}.<column>}}`}</code>.</small>
                </label>
              )}
              {needsNewDatasetName && name && nameProblem && <p id={`${titleId}-name-problem`} role="alert">{nameProblem}</p>}
              {!usesExistingLink && (
                <label>
                  Row strategy
                  <select value={strategy} disabled={busy} onChange={event => setStrategy(event.target.value)}>
                    {STRATEGIES.map(option => <option key={option} value={option}>{STRATEGY_OPTION_LABELS[option] || option}</option>)}
                  </select>
                  <small>How steps take rows from the copy a test makes of the data pool&apos;s active rows. Rows are not used up across runs or scripts.</small>
                </label>
              )}
              {error && <p role="alert">{error}</p>}
    </ModalDialog>
  )
}
