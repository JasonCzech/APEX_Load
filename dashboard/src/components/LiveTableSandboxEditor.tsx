import { useEffect, useRef, useState } from 'react'
import type { LiveTableSandboxSeed } from '../types/replay'
import DataRowGrid from './ux/DataRowGrid'
import { liveTableSandboxError, parseLiveTableSandboxSeeds, sandboxSeedsForScript } from './liveTableSandboxModel'
import { LIVE_TABLE_KIND_LABELS, usesTableSteps, type DataAliasUsage, type LiveTableKind } from './scriptDataUsageModel'

const SANDBOX_MAX_COLUMNS = 32

// One parse gives both the tables and, for invalid text, why it is invalid.
function readSeeds(value: string | undefined): { seeds: LiveTableSandboxSeed[] | null; error: string | null } {
  try { return { seeds: parseLiveTableSandboxSeeds(value), error: null } } catch (cause) { return { seeds: null, error: (cause as Error).message } }
}

export default function LiveTableSandboxEditor({ value, onChange, usage = [], hideHeading = false, resetVersion }: {
  value?: string
  onChange: (value: string) => void
  /** The data the script uses; its table-step aliases can become tables here. */
  usage?: DataAliasUsage[]
  hideHeading?: boolean
  resetVersion?: number
}) {
  const { seeds, error } = readSeeds(value)
  const [created, setCreated] = useState('')
  const [aliasDrafts, setAliasDrafts] = useState<Record<number, string>>({})
  const [structureError, setStructureError] = useState<{ index: number; message: string } | null>(null)
  const emittedRef = useRef(value)
  const lastResetVersionRef = useRef(resetVersion)
  const fromScript = seeds ? sandboxSeedsForScript(seeds, usage) : null
  // Tables once there are seeds to show; the view only changes on request,
  // so text being typed never turns into a table under the cursor.
  const [view, setView] = useState<'tables' | 'json'>(() => seeds?.length ? 'tables' : 'json')
  // Invalid text can only be fixed as text, and there is no table to show
  // until a seed declares one.
  const showJSON = view === 'json' || !seeds?.length

  useEffect(() => {
    if (value === emittedRef.current) return
    emittedRef.current = value
    setAliasDrafts({})
    setStructureError(null)
    setCreated('')
  }, [value])

  useEffect(() => {
    if (lastResetVersionRef.current === resetVersion) return
    lastResetVersionRef.current = resetVersion
    setAliasDrafts({})
    setStructureError(null)
    setCreated('')
    setView('json')
  }, [resetVersion])

  const emitChange = (text: string) => {
    emittedRef.current = text
    onChange(text)
  }

  const update = (index: number, change: (seed: LiveTableSandboxSeed) => LiveTableSandboxSeed) => {
    if (!seeds) return
    emitChange(JSON.stringify(seeds.map((seed, position) => position === index ? change(seed) : seed), null, 2))
  }

  // A structural change is applied only if the result still fits the replay limits.
  const apply = (index: number, change: (seed: LiveTableSandboxSeed) => LiveTableSandboxSeed): boolean => {
    if (!seeds) return false
    const text = JSON.stringify(seeds.map((seed, position) => position === index ? change(seed) : seed), null, 2)
    const problem = liveTableSandboxError(text)
    if (problem) {
      setStructureError({ index, message: problem })
      return false
    }
    setStructureError(null)
    emitChange(text)
    return true
  }

  const commitAlias = (index: number) => {
    const draft = aliasDrafts[index]
    if (draft === undefined || !seeds) return
    const next = draft.trim()
    if (next === seeds[index].alias) {
      setStructureError(current => current?.index === index ? null : current)
      setAliasDrafts(current => { const rest = { ...current }; delete rest[index]; return rest })
      return
    }
    if (apply(index, seed => ({ ...seed, alias: next }))) {
      setAliasDrafts(current => { const rest = { ...current }; delete rest[index]; return rest })
    }
  }

  return <div className="full-width replay-variables-field">
    {!hideHeading && <h3>Isolated live tables</h3>}
    <p className="form-hint">Starting rows for live-table aliases (up to 4 tables, 32 columns/256 rows each, 64 KiB seed total). Every replay starts fresh in isolation; do not paste managed secrets.</p>
    {(() => {
      const derived = usage.filter(item => item.suppliedByLiveTable).map(item => item.alias)
      return derived.length > 0 ? <p className="form-hint" role="note">Derived from the script: {derived.join(', ')}. Each replay builds an isolated table from the declaration (up to 256 rows sampled from its data pool; a project live table&apos;s rows are never read). A table you add here under the same name replaces it.</p> : null
    })()}
    <div className="settings-inline-actions">
      <button
        type="button"
        className="btn btn-sm btn-secondary"
        aria-label={showJSON ? 'Edit sandbox tables as tables' : 'Edit sandbox tables as JSON'}
        disabled={!seeds?.length}
        onClick={() => { setAliasDrafts({}); setStructureError(null); setView(showJSON ? 'tables' : 'json') }}
      >
        {showJSON ? 'Edit as tables' : 'Edit as JSON'}
      </button>
      {usage.some(usesTableSteps) && <button type="button" className="btn btn-sm btn-secondary" disabled={!fromScript?.added.length} onClick={() => {
        if (!fromScript) return
        setAliasDrafts({})
        setStructureError(null)
        emitChange(JSON.stringify(fromScript.seeds, null, 2))
        setView('tables')
        setCreated(`Added ${fromScript.added.join(', ')}, with the columns the script uses. Add starting rows for steps that read or take rows.${fromScript.left.length ? ` Replay takes at most four tables, so ${fromScript.left.join(', ')} ${fromScript.left.length === 1 ? 'was' : 'were'} left out.` : ''}`)
      }}>Create tables from this script</button>}
      <button type="button" className="btn btn-sm btn-secondary" disabled={Boolean(value?.trim() && value.trim() !== '[]')} onClick={() => { setAliasDrafts({}); setStructureError(null); emitChange(JSON.stringify([{ alias: 'work', profile: 'native_queue', columns: ['id'], rows: [] }], null, 2)); setView('tables') }}>Add empty sandbox example</button>
    </div>
    {created && <p role="status">{created}</p>}
    {showJSON ? <label><span>Sandbox seeds (JSON)</span><textarea aria-label="Sandbox seeds (JSON)" aria-invalid={Boolean(error)} value={value || ''} onChange={event => emitChange(event.target.value)} rows={4} placeholder={'[{"alias":"work","profile":"native_queue","columns":["id"],"rows":[{"values":{"id":"sample-1"}}]}]'} /></label>
      : seeds.map((seed, index) => <section key={index} aria-label={`Sandbox table ${seed.alias}`}>
          {hideHeading ? <h3>{seed.alias}</h3> : <h4>{seed.alias}</h4>}
          <div className="settings-inline-actions">
            <label>Alias<input aria-label={`Alias of sandbox table ${seed.alias}`} maxLength={64} value={aliasDrafts[index] ?? seed.alias}
              aria-invalid={(structureError?.index === index && index in aliasDrafts) || undefined}
              onChange={event => setAliasDrafts(current => ({ ...current, [index]: event.target.value }))}
              onBlur={() => commitAlias(index)}
              onKeyDown={event => { if (event.key === 'Enter') { event.preventDefault(); commitAlias(index) } else if (event.key === 'Escape') { setAliasDrafts(current => { const rest = { ...current }; delete rest[index]; return rest }); setStructureError(current => current?.index === index ? null : current) } }} /></label>
            <label>Kind<select aria-label={`Kind of sandbox table ${seed.alias}`} value={seed.profile || 'native_queue'} onChange={event => { apply(index, current => ({ ...current, profile: event.target.value as LiveTableKind })) }}>
              {(Object.keys(LIVE_TABLE_KIND_LABELS) as LiveTableKind[]).map(kind => <option key={kind} value={kind}>{LIVE_TABLE_KIND_LABELS[kind].charAt(0).toUpperCase() + LIVE_TABLE_KIND_LABELS[kind].slice(1)}</option>)}
            </select></label>
          </div>
          {structureError?.index === index && <p role="alert">{structureError.message}</p>}
          {(() => { const needed = usage.find(item => item.alias.toLowerCase() === seed.alias.toLowerCase())?.kinds || []; return needed.length === 1 && needed[0] !== (seed.profile || 'native_queue') ? <p role="status">This script&apos;s steps for {seed.alias} need a {LIVE_TABLE_KIND_LABELS[needed[0]]} table.</p> : null })()}
          <DataRowGrid
            label={`Starting rows for ${seed.alias}`}
            columns={seed.columns}
            rows={seed.rows.map((row, position) => ({ id: String(position), values: row.values }))}
            markEmpty
            maxColumns={SANDBOX_MAX_COLUMNS}
            emptyMessage="No starting rows; producers add them during the replay."
            onCellCommit={(row, column, cellValue) => update(index, current => ({ ...current, rows: current.rows.map((candidate, position) => String(position) === row.id ? { values: { ...candidate.values, [column]: cellValue } } : candidate) }))}
            onAddRows={added => update(index, current => ({ ...current, rows: [...current.rows, ...added.map(values => ({ values }))] }))}
            onAddColumn={name => update(index, current => ({ ...current, columns: [...current.columns, name] }))}
            rowActions={(row, rowNumber) => <button type="button" className="btn btn-sm btn-ghost" aria-label={`Remove row ${rowNumber} from ${seed.alias}`} onClick={() => update(index, current => ({ ...current, rows: current.rows.filter((_candidate, position) => String(position) !== row.id) }))}>Remove</button>}
          />
        </section>)}
    {!showJSON && <p className="form-hint">To add or remove a table, edit as JSON.</p>}
    {error && <p role="alert">{error}</p>}
  </div>
}
