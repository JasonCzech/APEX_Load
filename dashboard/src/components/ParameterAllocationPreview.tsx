import { useEffect, useRef, useState } from 'react'
import { request } from '../hooks/apiClient'
import type { ScriptDefinition, ScriptParameterDefinition } from '../types/scripts'
import {
  allocationRowRange,
  allocatesUniqueRows,
  previewUniqueAllocation,
} from './parameterAllocationModel'

interface ServerAllocationRow {
  name: string
  rows: number
  block_size: number
  population: number
}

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

  const [serverBusy, setServerBusy] = useState(false)
  const [serverError, setServerError] = useState('')
  const [serverResult, setServerResult] = useState<{ key: string; row: ServerAllocationRow | null } | null>(null)
  const requestIdRef = useRef(0)

  const currentKey = JSON.stringify([
    parameter.name,
    script.parameters,
    script.data_sources,
    vusersInput,
    iterationsInput,
  ])
  const currentKeyRef = useRef(currentKey)
  currentKeyRef.current = currentKey

  useEffect(() => {
    requestIdRef.current += 1
    setServerBusy(false)
    setServerError('')
    setServerResult(null)
  }, [currentKey])

  if (!allocatesUniqueRows(parameter)) {
    return null
  }

  const parsedVusers = parseWholeNumber(vusersInput)
  const parsedIterations = parseWholeNumber(iterationsInput)
  const parsedInspect = parseWholeNumber(inspectInput)
  const validVusers = parsedVusers !== null && parsedVusers >= 1
  const validIterations = parsedIterations !== null && parsedIterations >= 0
  const validInspect =
    validVusers &&
    parsedInspect !== null &&
    parsedInspect >= 1 &&
    parsedInspect <= parsedVusers

  const preview =
    validVusers && validIterations
      ? previewUniqueAllocation(script, parameter, parsedVusers, parsedIterations)
      : null

  const activeServerRow = serverResult?.key === currentKey ? serverResult.row : null

  async function verifyOnServer() {
    if (!validVusers || !validIterations || serverBusy) return
    const reqId = ++requestIdRef.current
    const requestKey = currentKey
    setServerBusy(true)
    setServerError('')
    try {
      const response = await request<{ allocation: ServerAllocationRow[] }>(
        '/dsl/parameter-allocation-preview',
        {
          method: 'POST',
          body: JSON.stringify({
            parameters: script.parameters || [],
            data_sources: script.data_sources || [],
            vusers: parsedVusers,
            iterations: parsedIterations,
          }),
        },
      )
      if (reqId !== requestIdRef.current || currentKeyRef.current !== requestKey) return
      const targetName = (parameter.name || '').trim().toLowerCase()
      const matched = (response.allocation || []).find(
        entry => (entry.name || '').trim().toLowerCase() === targetName,
      ) || null
      setServerResult({ key: requestKey, row: matched })
    } catch (cause) {
      if (reqId !== requestIdRef.current || currentKeyRef.current !== requestKey) return
      setServerError(cause instanceof Error ? cause.message : 'Server allocation preview failed.')
    } finally {
      if (reqId === requestIdRef.current) setServerBusy(false)
    }
  }

  const isCounter = (parameter.type || '').trim().toLowerCase() === 'counter'
  const startBase = isCounter ? (parameter.start ?? 0) : Math.max(1, parameter.start_row ?? 1)
  const firstRange =
    preview && !preview.error ? allocationRowRange(parameter, preview.blockSize, 1) : null
  const inspectRange =
    preview && !preview.error && validInspect
      ? allocationRowRange(parameter, preview.blockSize, parsedInspect)
      : null
  const lastRange =
    preview && !preview.error && validVusers && parsedVusers > 1
      ? allocationRowRange(parameter, preview.blockSize, parsedVusers)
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
            max={validVusers ? parsedVusers : undefined}
            value={inspectInput}
            onChange={event => setInspectInput(event.target.value)}
          />
        </label>
        <button
          type="button"
          className="btn btn-sm btn-secondary"
          disabled={!validVusers || !validIterations || serverBusy}
          onClick={() => void verifyOnServer()}
        >
          {serverBusy ? 'Verifying…' : 'Verify on server'}
        </button>
      </div>
      {!validVusers && <p role="alert">Enter a whole number of VUsers, 1 or more.</p>}
      {validVusers && !validIterations && (
        <p role="alert">Enter 0 or more iterations per VUser (use 0 for duration runs).</p>
      )}
      {validVusers && validIterations && preview?.error && (
        <p role="alert">{preview.error}</p>
      )}
      {validVusers && validIterations && preview && !preview.error && (
        <>
          <dl className="parameter-allocation-summary">
            {preview.kind === 'rows' ? (
              <>
                <dt>Usable rows</dt>
                <dd>{preview.usableRows}</dd>
                <dt>Rows per VUser</dt>
                <dd>{preview.blockSize}</dd>
                <dt>Unused rows</dt>
                <dd>{preview.unusedRows}</dd>
                {firstRange && (
                  <>
                    <dt>VUser 1</dt>
                    <dd>{formatRange('rows', firstRange, startBase, preview.usableRows)}</dd>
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
                    <dd>{formatRange('rows', inspectRange, startBase, preview.usableRows)}</dd>
                  </>
                )}
                {lastRange && (
                  <>
                    <dt>VUser {parsedVusers}</dt>
                    <dd>{formatRange('rows', lastRange, startBase, preview.usableRows)}</dd>
                  </>
                )}
              </>
            ) : (
              <>
                <dt>Numbers per VUser</dt>
                <dd>{preview.blockSize}</dd>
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
          {preview.kind === 'rows' &&
            preview.lastVUserRows !== null &&
            preview.lastVUserRows < preview.blockSize && (
              <p role="status">
                The last VUser's block has {preview.lastVUserRows} of {preview.blockSize} rows.
              </p>
            )}
          <p className="parameter-allocation-note">
            {preview.kind === 'rows'
              ? `Row numbers count data rows, without the header.${
                  parsedIterations > 0
                    ? ` Sized for ${parsedIterations} iterations per VUser.`
                    : ''
                }`
              : 'Number blocks are reserved sequentially across the planned VUser population.'}
          </p>
        </>
      )}
      {serverError && <p role="alert">{serverError}</p>}
      {activeServerRow && (
        <p role="status">
          Engine verified: {activeServerRow.population} VUsers · {activeServerRow.block_size}{' '}
          {isCounter ? 'numbers' : 'rows'} per VUser
          {preview?.kind === 'rows' ? ` (${activeServerRow.rows} usable rows)` : ''}.
        </p>
      )}
    </section>
  )
}
