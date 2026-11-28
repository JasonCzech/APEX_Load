import { useEffect, useMemo, useRef, useState } from 'react'
import { request } from '../hooks/apiClient'
import type { ScriptDefinition, ScriptParameterDefinition } from '../types/scripts'
import { canonicalParameterType, useDslParameterCatalog } from './dslParameterCatalog'
import {
  allocationPreviewBlocker,
  allocationPreviewSlice,
  allocationRowRange,
  allocatesUniqueRows,
} from './parameterAllocationModel'

interface ServerAllocationRow {
  name: string
  rows: number
  block_size: number
  population: number
}

const PREVIEW_DEBOUNCE_MS = 200

function parseWholeNumber(raw: string): number | null {
  const trimmed = raw.trim()
  if (!/^\d+$/.test(trimmed)) return null
  const value = Number(trimmed)
  return Number.isSafeInteger(value) ? value : null
}

function formatRange(
  kind: 'rows' | 'counter',
  range: { start: number; end: number },
  startBase: number,
  usableRows: number | null,
): string {
  if (kind === 'counter') {
    return `${range.start}–${range.end}`
  }
  const end = usableRows !== null ? Math.min(range.end, startBase + usableRows - 1) : range.end
  return end <= range.start ? `row ${range.start}` : `rows ${range.start}–${end}`
}

export default function ParameterAllocationPreview({
  script,
  parameter,
}: {
  script: ScriptDefinition
  parameter: ScriptParameterDefinition
}) {
  const { catalog } = useDslParameterCatalog()
  const allocated = allocatesUniqueRows(parameter)
  const scriptIterations = script.config.run_logic?.iterations || 0
  const [vusersInput, setVusersInput] = useState('10')
  const [iterationsInput, setIterationsInput] = useState(() => String(scriptIterations))
  const [inspectInput, setInspectInput] = useState('1')
  const lastScriptIterationsRef = useRef(scriptIterations)

  useEffect(() => {
    if (lastScriptIterationsRef.current !== scriptIterations) {
      lastScriptIterationsRef.current = scriptIterations
      setIterationsInput(String(scriptIterations))
    }
  }, [scriptIterations])

  const parsedVusers = allocated ? parseWholeNumber(vusersInput) : null
  const parsedIterations = allocated ? parseWholeNumber(iterationsInput) : null
  const parsedInspect = allocated ? parseWholeNumber(inspectInput) : null
  const validVusers = parsedVusers !== null && parsedVusers >= 1
  const validIterations = parsedIterations !== null && parsedIterations >= 0
  const validInspect =
    validVusers &&
    parsedInspect !== null &&
    parsedInspect >= 1 &&
    parsedInspect <= parsedVusers

  const preflightBlocker = useMemo(
    () => (allocated ? allocationPreviewBlocker(script, parameter, catalog) : ''),
    [allocated, catalog, parameter, script],
  )
  const slice = useMemo(
    () => (allocated && !preflightBlocker ? allocationPreviewSlice(script, parameter, catalog) : null),
    [allocated, catalog, parameter, preflightBlocker, script],
  )

  const canQueryServer = Boolean(
    allocated && !preflightBlocker && validVusers && validIterations && slice,
  )
  const requestBody = useMemo(() => {
    if (!canQueryServer || !slice || parsedVusers === null || parsedIterations === null) return ''
    return JSON.stringify({
      parameters: slice.parameters,
      data_sources: slice.dataSources,
      vusers: parsedVusers,
      iterations: parsedIterations,
    })
  }, [canQueryServer, parsedIterations, parsedVusers, slice])
  const requestKey = canQueryServer ? `${(parameter.name || '').trim().toLowerCase()}|${requestBody}` : ''

  const [serverBusy, setServerBusy] = useState(false)
  const [serverError, setServerError] = useState('')
  const [serverResult, setServerResult] = useState<{ key: string; row: ServerAllocationRow | null } | null>(null)
  const requestIdRef = useRef(0)

  useEffect(() => {
    if (!requestKey || !requestBody) {
      requestIdRef.current += 1
      setServerBusy(false)
      setServerError('')
      return
    }
    const reqId = ++requestIdRef.current
    const controller = new AbortController()
    setServerBusy(true)
    setServerError('')

    const timer = setTimeout(() => {
      void (async () => {
        try {
          const response = await request<{ allocation: ServerAllocationRow[] }>(
            '/dsl/parameter-allocation-preview',
            {
              method: 'POST',
              body: requestBody,
              signal: controller.signal,
            },
          )
          if (reqId !== requestIdRef.current || controller.signal.aborted) return
          const targetName = (parameter.name || '').trim().toLowerCase()
          const matched = (response.allocation || []).find(
            entry => (entry.name || '').trim().toLowerCase() === targetName,
          ) || null
          setServerResult({ key: requestKey, row: matched })
        } catch (cause) {
          if (reqId !== requestIdRef.current || controller.signal.aborted) return
          setServerResult(null)
          setServerError(cause instanceof Error ? cause.message : 'Allocation preview failed.')
        } finally {
          if (reqId === requestIdRef.current && !controller.signal.aborted) {
            setServerBusy(false)
          }
        }
      })()
    }, PREVIEW_DEBOUNCE_MS)

    return () => {
      clearTimeout(timer)
      controller.abort()
    }
  }, [parameter.name, requestBody, requestKey])

  if (!allocated) {
    return null
  }

  const activeServerRow = requestKey && serverResult?.key === requestKey ? serverResult.row : null
  const isCounter = canonicalParameterType(parameter.type || '', catalog) === 'counter'
  const startBase = isCounter ? (parameter.start ?? 0) : Math.max(1, parameter.start_row ?? 1)
  const blockSize = activeServerRow?.block_size ?? 0
  const usableRows = activeServerRow ? activeServerRow.rows : null
  const population = activeServerRow?.population ?? parsedVusers ?? 0
  const unusedRows =
    !isCounter && usableRows !== null && blockSize > 0
      ? Math.max(0, usableRows - blockSize * population)
      : null
  const lastVUserRows =
    !isCounter && usableRows !== null && blockSize > 0 && population > 0
      ? Math.max(0, Math.min(blockSize, usableRows - (population - 1) * blockSize))
      : null

  const firstRange = blockSize > 0 ? allocationRowRange(parameter, blockSize, 1, catalog) : null
  const inspectRange =
    blockSize > 0 && validInspect
      ? allocationRowRange(parameter, blockSize, parsedInspect!, catalog)
      : null
  const lastRange =
    blockSize > 0 && validVusers && parsedVusers! > 1
      ? allocationRowRange(parameter, blockSize, parsedVusers!, catalog)
      : null

  return (
    <section className="parameter-info-group parameter-allocation-preview" aria-label="Row allocation">
      <h5 className="parameter-info-group-title">Row allocation</h5>
      <p>
        Each VUser reserves its own {isCounter ? 'number block' : 'rows'} for the whole run. Enter
        a planned VUser count to check capacity.
      </p>
      <div className="parameter-workspace-actions">
        <label>
          Planned VUsers
          <input
            aria-label="Planned VUsers"
            type="number"
            min={1}
            value={vusersInput}
            onChange={event => setVusersInput(event.target.value)}
          />
        </label>
        <label>
          Iterations per VUser
          <input
            aria-label="Iterations per VUser"
            type="number"
            min={0}
            value={iterationsInput}
            onChange={event => setIterationsInput(event.target.value)}
          />
        </label>
        <label>
          Inspect VUser ordinal
          <input
            aria-label="Inspect VUser ordinal"
            type="number"
            min={1}
            max={validVusers ? parsedVusers! : undefined}
            value={inspectInput}
            onChange={event => setInspectInput(event.target.value)}
          />
        </label>
      </div>
      {!validVusers && <p role="alert">Enter a whole number of VUsers, 1 or more.</p>}
      {validVusers && !validIterations && (
        <p role="alert">Enter 0 or more iterations per VUser (use 0 for duration runs).</p>
      )}
      {validVusers && validIterations && preflightBlocker && <p role="status">{preflightBlocker}</p>}
      {validVusers && validIterations && !preflightBlocker && serverBusy && !activeServerRow && !serverError && (
        <p role="status">Checking allocation…</p>
      )}
      {validVusers && validIterations && !preflightBlocker && serverError && (
        <p role="alert">{serverError}</p>
      )}
      {validVusers && validIterations && !preflightBlocker && !serverError && activeServerRow && (
        <>
          <dl className="parameter-allocation-summary">
            {!isCounter ? (
              <>
                <dt>Usable rows</dt>
                <dd>{usableRows}</dd>
                <dt>Rows per VUser</dt>
                <dd>{blockSize}</dd>
                <dt>Unused rows</dt>
                <dd>{unusedRows}</dd>
                {firstRange && (
                  <>
                    <dt>VUser 1</dt>
                    <dd>{formatRange('rows', firstRange, startBase, usableRows)}</dd>
                  </>
                )}
                {!validInspect && (
                  <>
                    <dt>Inspected VUser</dt>
                    <dd>Enter a VUser ordinal from 1 to {parsedVusers}.</dd>
                  </>
                )}
                {inspectRange && parsedInspect !== 1 && parsedInspect !== parsedVusers && (
                  <>
                    <dt>VUser {parsedInspect}</dt>
                    <dd>{formatRange('rows', inspectRange, startBase, usableRows)}</dd>
                  </>
                )}
                {lastRange && (
                  <>
                    <dt>VUser {parsedVusers}</dt>
                    <dd>{formatRange('rows', lastRange, startBase, usableRows)}</dd>
                  </>
                )}
              </>
            ) : (
              <>
                <dt>Numbers per VUser</dt>
                <dd>{blockSize}</dd>
                {blockSize === 0 && (
                  <>
                    <dt>Status</dt>
                    <dd>Enter a block size to inspect per-VUser ranges.</dd>
                  </>
                )}
                {firstRange && (
                  <>
                    <dt>VUser 1</dt>
                    <dd>{formatRange('counter', firstRange, startBase, null)}</dd>
                  </>
                )}
                {!validInspect && (
                  <>
                    <dt>Inspected VUser</dt>
                    <dd>Enter a VUser ordinal from 1 to {parsedVusers}.</dd>
                  </>
                )}
                {inspectRange && parsedInspect !== 1 && parsedInspect !== parsedVusers && (
                  <>
                    <dt>VUser {parsedInspect}</dt>
                    <dd>{formatRange('counter', inspectRange, startBase, null)}</dd>
                  </>
                )}
                {lastRange && (
                  <>
                    <dt>VUser {parsedVusers}</dt>
                    <dd>{formatRange('counter', lastRange, startBase, null)}</dd>
                  </>
                )}
              </>
            )}
          </dl>
          {!isCounter && lastVUserRows !== null && lastVUserRows < blockSize && (
            <p role="status">
              The last VUser&apos;s block has {lastVUserRows} of {blockSize} rows.
            </p>
          )}
          <p className="parameter-allocation-note">
            {!isCounter
              ? `Row numbers count data rows, without the header.${
                  parsedIterations! > 0
                    ? ` Sized for ${parsedIterations} iterations per VUser.`
                    : ''
                }`
              : 'Number blocks are reserved sequentially across the planned VUser population.'}
          </p>
        </>
      )}
    </section>
  )
}
