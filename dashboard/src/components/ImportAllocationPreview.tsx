import { useEffect, useMemo, useRef, useState } from 'react'
import { request } from '../hooks/apiClient'
import type { ScriptDefinition } from '../types/scripts'
import { canonicalParameterType, parameterReadsDataset, useDslParameterCatalog } from './dslParameterCatalog'
import ImportReviewSectionHeader from './ImportReviewSectionHeader'
import { allocatesUniqueRows, allocationRowRange } from './parameterAllocationModel'
import { normalizeParameterDataLookup } from './scriptEditorImportModel'

interface AllocationRow {
  name: string
  rows: number
  block_size: number
  population: number
}

export default function ImportAllocationPreview({
  script,
  disabled = false,
}: {
  script: ScriptDefinition
  disabled?: boolean
}) {
  const { catalog } = useDslParameterCatalog()
  const [users, setUsers] = useState(2)
  const [runMode, setRunMode] = useState('duration')
  const [iterations, setIterations] = useState(1)
  const [inspectUser, setInspectUser] = useState(1)
  const [result, setResult] = useState<AllocationRow[] | null>(null)
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const requestIdRef = useRef(0)

  const uniqueParameters = useMemo(
    () => (script.parameters || []).filter(allocatesUniqueRows),
    [script.parameters],
  )
  const uniqueDataSources = useMemo(() => {
    const neededSources = new Set(
      uniqueParameters
        .filter(parameter => parameterReadsDataset(parameter, catalog))
        .map(parameter => normalizeParameterDataLookup(parameter.data_source))
        .filter(Boolean),
    )
    return (script.data_sources || []).filter(source =>
      neededSources.has(normalizeParameterDataLookup(source.name)),
    )
  }, [catalog, script.data_sources, uniqueParameters])

  useEffect(() => {
    requestIdRef.current += 1
    setResult(null)
    setError('')
    setBusy(false)
  }, [script.parameters, script.data_sources])

  if (uniqueParameters.length === 0) {
    return <p className="import-settings-hint">No parameters reserve unique rows, so there is nothing to allocate.</p>
  }

  const invalid = !Number.isInteger(users) || users < 1 || (runMode === 'iterations' && (!Number.isInteger(iterations) || iterations < 1))

  async function preview() {
    if (disabled || busy || invalid) return
    const requestId = ++requestIdRef.current
    setBusy(true)
    setError('')
    try {
      const response = await request<{ allocation: AllocationRow[] }>('/dsl/parameter-allocation-preview', {
        method: 'POST',
        body: JSON.stringify({
          parameters: uniqueParameters,
          data_sources: uniqueDataSources,
          vusers: users,
          iterations: runMode === 'duration' ? 0 : iterations,
        }),
      })
      if (requestId !== requestIdRef.current) return
      setResult(response.allocation || [])
    } catch (e) {
      if (requestId !== requestIdRef.current) return
      setError(e instanceof Error ? e.message : 'Allocation preview failed')
    } finally {
      if (requestId === requestIdRef.current) setBusy(false)
    }
  }

  return (
    <section className="lr-issue-workspace" aria-label="Preview unique data allocation">
      <ImportReviewSectionHeader
        title="Preview unique data allocation"
        description="Check row capacity for the planned run without changing settings or launching a test. Edit rules in Parameters."
      />
      <fieldset className="lr-repair-form lr-allocation-form" disabled={disabled || busy}>
        <legend>Planned run</legend>
        <label>
          Planned VUsers
          <input
            type="number"
            min={1}
            value={users}
            onChange={e => {
              setUsers(Number(e.target.value))
              setResult(null)
              setInspectUser(1)
            }}
          />
        </label>
        <label>
          Run mode
          <select
            value={runMode}
            onChange={e => {
              setRunMode(e.target.value)
              setResult(null)
            }}
          >
            <option value="duration">Duration</option>
            <option value="iterations">Iterations</option>
          </select>
        </label>
        {runMode === 'iterations' && (
          <label>
            Iterations per VUser
            <input
              type="number"
              min={1}
              value={iterations}
              onChange={e => {
                setIterations(Number(e.target.value))
                setResult(null)
              }}
            />
          </label>
        )}
        <button
          className="btn btn-secondary"
          type="button"
          disabled={disabled || busy || invalid}
          onClick={() => void preview()}
        >
          {busy ? 'Calculating allocation…' : 'Preview allocation'}
        </button>
      </fieldset>
      {result && (
        <section aria-label="Allocation result" className="lr-repair-preview">
          <h4>
            Capacity preview: {users} VUsers · {runMode === 'duration' ? 'duration run' : `${iterations} iterations per VUser`}
          </h4>
          <p role="status">
            {result.length
              ? 'Capacity available for the planned population. This does not check script structure or other replay blockers.'
              : 'No uniquely allocated parameters in this draft.'}
          </p>
          {result.length > 0 && (
            <>
              <label>
                Inspect VUser ordinal
                <input
                  type="number"
                  min={1}
                  max={users}
                  value={inspectUser}
                  onChange={e => setInspectUser(Math.max(1, Math.min(users, Number(e.target.value) || 1)))}
                />
              </label>
              <div className="lr-table-wrap">
                <table className="lr-parameter-table">
                  <thead>
                    <tr>
                      <th>Parameter</th>
                      <th>Usable rows</th>
                      <th>Rows per VUser</th>
                      <th>Unused rows</th>
                      <th>VUser {inspectUser} row range</th>
                    </tr>
                  </thead>
                  <tbody>
                    {result.map(p => {
                      const param = uniqueParameters.find(x => normalizeParameterDataLookup(x.name) === normalizeParameterDataLookup(p.name))
                        ?? script.parameters?.find(x => normalizeParameterDataLookup(x.name) === normalizeParameterDataLookup(p.name))
                      const isCounter = canonicalParameterType(param?.type || '', catalog) === 'counter'
                      const startBase = isCounter ? (param?.start ?? 0) : Math.max(1, param?.start_row ?? 1)
                      const range = param
                        ? allocationRowRange(param, p.block_size, inspectUser, catalog)
                        : p.block_size > 0
                          ? { start: startBase + (inspectUser - 1) * p.block_size, end: startBase + inspectUser * p.block_size - 1 }
                          : null
                      const clampedEnd = range
                        ? (isCounter ? range.end : Math.min(range.end, startBase + p.rows - 1))
                        : null
                      const rangeText = range && clampedEnd !== null && clampedEnd >= range.start
                        ? `${range.start}–${clampedEnd}`
                        : '—'
                      return (
                        <tr key={p.name}>
                          <th scope="row">{p.name}</th>
                          <td>{isCounter ? '—' : p.rows}</td>
                          <td>{p.block_size}</td>
                          <td>{isCounter ? '—' : Math.max(0, p.rows - p.block_size * p.population)}</td>
                          <td>{rangeText}</td>
                        </tr>
                      )
                    })}
                  </tbody>
                </table>
              </div>
              <p>Row numbers refer to data rows, excluding a header. Allocation is reserved across the whole planned population, including ramps.</p>
            </>
          )}
        </section>
      )}
      {error && <p className="lr-warnings" role="alert">{error}</p>}
    </section>
  )
}
