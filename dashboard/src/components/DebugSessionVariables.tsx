import { useEffect, useMemo, useRef, useState } from 'react'
import type { ScriptDefinition } from '../types/scripts'
import { isSensitiveCredentialPreviewName } from './credentialPreviewPolicy'
import {
  dataOverrideNames,
  mergeVariablesJson,
  rowsFromVariablesText,
  canonicalDataOverrideName,
  sessionVariableProblems,
  variablesTextFromRows,
  type SessionVariableRow,
} from './debugSessionVariablesModel'
import type { DataAliasUsage } from './scriptDataUsageModel'

export default function DebugSessionVariables({
  value,
  error,
  script,
  usage,
  resetVersion,
  hideHeading = false,
  onChange,
}: {
  /** replayOptions.variablesText */
  value: string
  /** sessionVariablesError(value), shown in both views. */
  error: string | null
  script: ScriptDefinition
  usage: DataAliasUsage[]
  resetVersion?: number
  hideHeading?: boolean
  onChange: (variablesText: string) => void
}) {
  const idRef = useRef(0)
  const nextId = () => {
    idRef.current += 1
    return idRef.current
  }
  const [rows, setRows] = useState<SessionVariableRow[]>(() => {
    const parsed = rowsFromVariablesText(value) ?? []
    idRef.current = parsed.reduce((max, row) => Math.max(max, row.id), 0)
    return parsed
  })
  const [view, setView] = useState<'table' | 'json'>(() => (rowsFromVariablesText(value) !== null ? 'table' : 'json'))
  const [revealed, setRevealed] = useState<ReadonlySet<number>>(() => new Set())
  const [notice, setNotice] = useState('')
  const emitted = useRef(value)

  const parsedValue = useMemo(() => rowsFromVariablesText(value), [value])
  const showJSON = view === 'json' || parsedValue === null
  const overrideNames = useMemo(() => dataOverrideNames(script, usage), [script, usage])
  const problems = useMemo(() => sessionVariableProblems(rows, overrideNames), [rows, overrideNames])
  const hasMaskedRow = rows.some(row => isSensitiveCredentialPreviewName(row.name) && !revealed.has(row.id))
  const lastResetVersion = useRef(resetVersion)

  useEffect(() => {
    if (resetVersion === lastResetVersion.current) return
    lastResetVersion.current = resetVersion
    emitted.current = value
    const nextRows = parsedValue ? parsedValue.map(row => ({ ...row, id: nextId() })) : []
    setRows(nextRows)
    setView(parsedValue === null ? 'json' : 'table')
    setRevealed(new Set())
    setNotice('')
  }, [parsedValue, resetVersion, value])

  useEffect(() => {
    if (value === emitted.current) return
    emitted.current = value
    if (parsedValue !== null) {
      setRows(parsedValue.map(row => ({ ...row, id: nextId() })))
      setRevealed(new Set())
      setNotice('')
    }
  }, [parsedValue, value])

  const update = (next: SessionVariableRow[]) => {
    setRows(next)
    setNotice('')
    const text = variablesTextFromRows(next, overrideNames)
    emitted.current = text
    if (text !== value) onChange(text)
  }

  const toggleReveal = (id: number) => {
    setRevealed(current => {
      const next = new Set(current)
      if (next.has(id)) next.delete(id)
      else next.add(id)
      return next
    })
  }

  const availableOverrideNames = useMemo(
    () => overrideNames.filter(name => !rows.some(row => canonicalDataOverrideName(row.name, overrideNames) === name)),
    [overrideNames, rows],
  )

  return (
    <div className="full-width replay-variables-field">
      {!hideHeading && <h3>Session variables</h3>}
      <p className="form-hint">
        Sets <code>{'{{var.<name>}}'}</code> (or <code>{'data.<dataset>.<column>'}</code>) before the first step. Parameters (<code>{'{{param.<name>}}'}</code>) follow parameter definitions.
      </p>
      <div className="settings-inline-actions">
        <button
          type="button"
          className="btn btn-sm btn-secondary"
          aria-label={showJSON ? 'Edit session variables as table' : 'Edit session variables as JSON'}
          disabled={parsedValue === null}
          onClick={() => setView(showJSON ? 'table' : 'json')}
        >
          {showJSON ? 'Edit as table' : 'Edit as JSON'}
        </button>
        {!showJSON && (
          <button
            type="button"
            className="btn btn-sm btn-secondary"
            onClick={() => update([...rows, { id: nextId(), name: '', value: '' }])}
          >
            Add variable
          </button>
        )}
        {!showJSON && overrideNames.length > 0 && (
          <label>
            Add data override
            <select
              aria-label="Add data override"
              value=""
              onChange={event => {
                if (event.target.value) update([...rows, { id: nextId(), name: event.target.value, value: '' }])
              }}
            >
              <option value="">Choose a column…</option>
              {availableOverrideNames.map(name => (
                <option key={name} value={name}>{name}</option>
              ))}
            </select>
          </label>
        )}
      </div>
      {showJSON ? (
        <>
          {hasMaskedRow && (
            <p className="debug-readonly-note" role="status">
              JSON view shows values in plain text.
            </p>
          )}
          <textarea
            aria-label="Session variables (JSON)"
            aria-invalid={Boolean(error)}
            aria-describedby={error ? 'debug-variables-error' : undefined}
            value={value}
            onChange={event => {
              const text = event.target.value
              emitted.current = text
              setNotice('')
              onChange(text)
              const nextRows = rowsFromVariablesText(text)
              if (nextRows !== null) {
                setRows(nextRows.map(row => ({ ...row, id: nextId() })))
                setRevealed(new Set())
              }
            }}
            rows={5}
          />
        </>
      ) : rows.length === 0 ? (
        <p>No session variables yet.</p>
      ) : (
        <div className="replay-variables-table-wrap">
        <table className="replay-variables-table" data-table-pagination="off" aria-label="Session variables">
          <thead>
            <tr>
              <th scope="col">Name</th>
              <th scope="col">Value</th>
              <th scope="col"><span className="sr-only">Actions</span></th>
            </tr>
          </thead>
          <tbody>
            {rows.map((row, at) => {
              const trimmedName = row.name.trim()
              const label = trimmedName || `variable ${at + 1}`
              const sensitive = isSensitiveCredentialPreviewName(row.name)
              const problem = problems[row.id]
              const canonicalDataName = canonicalDataOverrideName(row.name, overrideNames) || ''
              const isDataOverride = Boolean(canonicalDataName)
              const rowRevealed = revealed.has(row.id)
              return (
                <tr key={row.id}>
                  <td>
                    <input
                      aria-label={`Name of variable ${at + 1}`}
                      value={row.name}
                      aria-invalid={Boolean(problem) || undefined}
                      onChange={event => update(rows.map(item => (item.id === row.id ? { ...item, name: event.target.value } : item)))}
                      onPaste={event => {
                        const pasted = event.clipboardData.getData('text/plain')
                        const merged = mergeVariablesJson(
                          rows.filter(item => item.id !== row.id || item.name || item.value),
                          pasted,
                          nextId,
                        )
                        if (!merged) return
                        event.preventDefault()
                        update(merged.rows)
                        setNotice(`Imported ${merged.imported} variable${merged.imported === 1 ? '' : 's'}.`)
                      }}
                    />
                    {problem && <small role="alert">{problem}</small>}
                    {isDataOverride && (
                      <small>
                        Overrides <code>{`{{${canonicalDataName}}}`}</code>{row.value === '' ? ' with an empty value' : ''} for the whole debug session; row selection does not replace it.
                      </small>
                    )}
                  </td>
                  <td>
                    <input
                      aria-label={`Value of ${label}`}
                      type={sensitive && !rowRevealed ? 'password' : 'text'}
                      autoComplete="off"
                      value={row.value}
                      onChange={event => update(rows.map(item => (item.id === row.id ? { ...item, value: event.target.value } : item)))}
                    />
                  </td>
                  <td>
                    {sensitive && (
                      <button
                        type="button"
                        className="btn btn-sm btn-ghost"
                        aria-label={`${rowRevealed ? 'Hide' : 'Show'} ${label} value`}
                        onClick={() => toggleReveal(row.id)}
                      >
                        {rowRevealed ? 'Hide' : 'Show value'}
                      </button>
                    )}
                    <button
                      type="button"
                      className="btn btn-sm btn-ghost"
                      aria-label={`Remove ${label}`}
                      onClick={() => {
                        setRevealed(current => {
                          if (!current.has(row.id)) return current
                          const next = new Set(current)
                          next.delete(row.id)
                          return next
                        })
                        update(rows.filter(item => item.id !== row.id))
                      }}
                    >
                      Remove
                    </button>
                  </td>
                </tr>
              )
            })}
          </tbody>
        </table>
        </div>
      )}
      {notice && <p role="status">{notice}</p>}
      {error && (
        <small id="debug-variables-error" role="alert" style={{ color: 'var(--danger-text)', display: 'block', marginTop: '4px' }}>
          {error}
        </small>
      )}
    </div>
  )
}
