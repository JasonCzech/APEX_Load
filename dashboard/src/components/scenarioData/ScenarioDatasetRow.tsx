// One dataset of the scenario Data step: a header line, then what uses it,
// its columns, how rows are chosen, the parameters that read it, links to
// where it is edited, and (for files and data pools) its rows.
import type { ReactNode } from 'react'
import { formatDataSelectionStrategy } from '../dataSelectionStrategy'
import { LAYER_LABELS, issueKey } from '../inputsModel'
import ScenarioDatasetRows from './ScenarioDatasetRows'
import { SCENARIO_DATASET_KIND_LABELS, type ScenarioDatasetRow as DatasetRow } from './scenarioDataModel'

export const SCRIPT_EDIT_PERMISSION_REASON = 'Script editing requires script-management permission. Ask a project administrator to review or update this script.'

export interface ScenarioDatasetPermissions {
  canManageScripts: boolean
  canManageDataPools: boolean
  canManageTests: boolean
}

export interface ScenarioDatasetLinks {
  /** Opens the script editor on this dataset (the builder's detour). */
  onEditScript?: (target: { scriptId: string; dataSource: string }) => void
  /** Without onEditScript: a link to the script editor (Inspect). */
  scriptHref?: (target: { scriptId: string; dataSource: string }) => string
  /** Opens Shared assets › Test data on a data pool or project live table. */
  onOpenTestData?: (target: { kind: 'data_pool' | 'project_live_table'; id: string }) => void
  /** Opens Run settings › Parameters (hidden when absent). */
  onEditParameters?: () => void
}

const PROFILE_LABELS: Record<string, string> = { native_queue: 'Work queue', vts_columns: 'Shared columns' }
const END_MODE_LABELS: Record<string, string> = { discard: 'Discarded when the run ends', save_as_new: 'Saved as a new data pool when the run ends', write_back: 'Written back to the data pool when the run ends' }
const EMPTY_POLICY_LABELS: Record<string, string> = { error: 'An empty table fails the step', skip: 'An empty table skips the step', wait: 'An empty table waits for a row' }
const DURABILITY_LABELS: Record<string, string> = { memory: 'Kept in memory', durable: 'Durable (survives a controller restart)' }

const plural = (count: number, one: string, many = `${one}s`) => `${count.toLocaleString()} ${count === 1 ? one : many}`

function uniqueScripts(row: DatasetRow) {
  const seen = new Map<string, { scriptId: string; scriptName: string; alias: string }>()
  for (const use of row.usedBy) if (!seen.has(use.scriptId)) seen.set(use.scriptId, { scriptId: use.scriptId, scriptName: use.scriptName, alias: use.alias })
  return [...seen.values()]
}

function headerParts(row: DatasetRow): string[] {
  const groups = new Set(row.usedBy.map(use => use.groupIndex)).size
  const groupText = plural(groups, 'group')
  const scripts = uniqueScripts(row)
  switch (row.kind) {
    case 'script_file':
      return [`in ${scripts.map(script => script.scriptName).join(', ')}`, ...(row.rowCount !== null ? [plural(row.rowCount, 'row')] : []), groupText]
    case 'data_pool': {
      const parts: string[] = []
      if (!row.poolId) parts.push('No data pool chosen')
      else if (row.poolUnavailable) parts.push('Not in the loaded pool list')
      else if (row.pool && row.pool.name !== row.name) parts.push(row.pool.name)
      if (row.rowCount !== null) parts.push(plural(row.rowCount, 'row'))
      const listed = row.pool?.columns?.length ?? row.columnsAvailable.length
      if (listed > 0) parts.push(`${row.columnsRead.length} of ${listed} columns read`)
      parts.push(groupText)
      return parts
    }
    case 'run_live_table': {
      const parts = [PROFILE_LABELS[row.live?.profile || 'native_queue'] || row.live?.profile || 'Work queue']
      parts.push(row.live?.seed_policy === 'empty' ? 'starts empty' : row.live?.seedPoolName ? `seeded from ${row.live.seedPoolName}` : 'seeded from a data pool')
      parts.push(groupText)
      return parts
    }
    case 'project_live_table': {
      const parts: string[] = []
      if (row.projectTable) {
        parts.push(row.projectTable.name)
        parts.push(PROFILE_LABELS[row.projectTable.profile] || row.projectTable.profile)
        if (row.projectTable.state !== 'active') parts.push(row.projectTable.state)
      } else if (!row.projectTableId) parts.push('No project live table chosen')
      parts.push(groupText)
      return parts
    }
    default:
      return [`read by ${scripts.map(script => script.scriptName).join(', ')} in ${groupText}`]
  }
}

function DetailRow({ label, children }: { label: string; children: ReactNode }) {
  return <div className="scenario-data-detail"><dt>{label}</dt><dd>{children}</dd></div>
}

export default function ScenarioDatasetRow({ row, permissions, links, refreshKey }: {
  row: DatasetRow
  permissions: ScenarioDatasetPermissions
  links: ScenarioDatasetLinks
  refreshKey?: number | string
}) {
  const scripts = uniqueScripts(row)
  const archived = Boolean(row.pool?.archived_at)
  // No pool chosen blocks; a pool missing only from this browser's (cached)
  // pool list is a warning: the server's own finding says whether it is gone.
  const noPoolChosen = row.kind === 'data_pool' && !row.poolId
  const notListed = row.kind === 'data_pool' && Boolean(row.poolId) && Boolean(row.poolUnavailable)
  const unavailable = noPoolChosen || notListed
  const strategies = [...new Set(row.usedBy.map(use => formatDataSelectionStrategy(use.strategy, row.kind === 'data_pool' ? 'data_pool' : undefined)))]
  const alsoAvailable = row.columnsAvailable.filter(column => !row.columnsRead.some(read => read.toLowerCase() === column.toLowerCase()))

  const scriptLink = (script: { scriptId: string; scriptName: string; alias: string }, label: string) => {
    const target = { scriptId: script.scriptId, dataSource: script.alias }
    const ariaLabel = `${label}: ${row.name} in ${script.scriptName}`
    if (!permissions.canManageScripts) {
      return <button key={script.scriptId} type="button" className="btn btn-sm btn-secondary" disabled title={SCRIPT_EDIT_PERMISSION_REASON} aria-label={ariaLabel}>{label}</button>
    }
    if (links.onEditScript) {
      return <button key={script.scriptId} type="button" className="btn btn-sm btn-secondary" aria-label={ariaLabel} onClick={() => links.onEditScript?.(target)}>{label}</button>
    }
    if (links.scriptHref) {
      return <a key={script.scriptId} className="btn btn-sm btn-secondary" href={links.scriptHref(target)} aria-label={ariaLabel}>{label}</a>
    }
    return null
  }

  const testDataTarget = row.kind === 'data_pool' && row.poolId && !unavailable
    ? { kind: 'data_pool' as const, id: row.poolId }
    : row.kind === 'run_live_table' && row.live?.seedPoolId
      ? { kind: 'data_pool' as const, id: row.live.seedPoolId }
      : row.kind === 'project_live_table' && row.projectTableId && row.projectTable
        ? { kind: 'project_live_table' as const, id: row.projectTableId }
        : null
  const testDataLabel = permissions.canManageDataPools ? 'Edit in Test data' : 'Open in Test data'

  return (
    <details className={`scenario-data-row pp-row scenario-data-row-${row.state}`} data-dataset-key={row.key}>
      <summary>
        <strong className="scenario-data-row-name">{row.name}</strong>
        <span className={`pp-pill scenario-data-kind scenario-data-kind-${row.kind}`}>{SCENARIO_DATASET_KIND_LABELS[row.kind]}</span>
        {archived && <span className="pp-pill scenario-data-pill-warning">Archived</span>}
        {noPoolChosen && <span className="pp-pill scenario-data-pill-error">No data pool</span>}
        {notListed && <span className="pp-pill scenario-data-pill-warning">Not listed</span>}
        <span className="scenario-data-row-line">{headerParts(row).join(' · ')}</span>
        {row.issues.length > 0 && <span className={`pp-pill scenario-data-pill-${row.state === 'error' ? 'error' : 'warning'}`}>{plural(row.issues.length, 'issue')}</span>}
      </summary>
      <div className="scenario-data-row-body">
        {row.issues.map(issue => (
          <div key={issueKey(issue)} className={`scenario-data-issue scenario-data-issue-${issue.severity}`}>
            <span>{issue.message}</span>
            {(() => {
              // The script of the group the finding names, else the first user.
              const use = (issue.group && row.usedBy.find(item => item.groupName.toLowerCase() === issue.group!.toLowerCase())) || row.usedBy[0]
              return use ? scriptLink({ scriptId: use.scriptId, scriptName: use.scriptName, alias: use.alias }, 'Fix in script editor') : null
            })()}
          </div>
        ))}
        {archived && <p className="scenario-data-issue scenario-data-issue-warning">This data pool is archived. Restore it in Test data or link another in the script.</p>}
        {noPoolChosen && <p className="scenario-data-issue scenario-data-issue-error">This script links no data pool here yet. Choose one in the script.</p>}
        {notListed && <p className="scenario-data-issue scenario-data-issue-warning">This data pool is not in the loaded pool list. Refresh to check it again.</p>}
        {row.kind === 'not_supplied' && <p className="scenario-data-note">A plan entry or run can supply this name.</p>}
        <dl className="scenario-data-details">
          <DetailRow label="Used by">
            <ul className="scenario-data-uses">
              {row.usedBy.map(use => (
                <li key={`${use.groupIndex}:${use.alias}`}>
                  {use.groupName} → script {use.scriptName}{use.alias.toLowerCase() !== row.name.toLowerCase() ? ` (as ${use.alias})` : ''}
                  {strategies.length > 1 && use.strategy ? ` · ${formatDataSelectionStrategy(use.strategy, row.kind === 'data_pool' ? 'data_pool' : undefined)}` : ''}
                </li>
              ))}
            </ul>
          </DetailRow>
          {(row.columnsRead.length > 0 || alsoAvailable.length > 0 || (row.projectTable?.columns.length ?? 0) > 0) && (
            <DetailRow label="Columns">
              {row.columnsRead.length > 0 ? `read: ${row.columnsRead.join(', ')}` : 'none read by name'}
              {alsoAvailable.length > 0 ? ` · also available: ${alsoAvailable.join(', ')}` : ''}
              {row.kind === 'project_live_table' && row.projectTable && row.columnsAvailable.length === 0 ? ` · table columns: ${row.projectTable.columns.join(', ')}` : ''}
            </DetailRow>
          )}
          {(row.kind === 'script_file' || row.kind === 'data_pool') && strategies.length === 1 && (
            <DetailRow label="Rows">{strategies[0]}</DetailRow>
          )}
          {(row.kind === 'run_live_table' || row.kind === 'project_live_table') && row.live && (
            <>
              {row.kind === 'run_live_table' && (
                <DetailRow label="Seed">{row.live.seed_policy === 'empty' ? 'Starts empty' : row.live.seedPoolName ? `Copied from ${row.live.seedPoolName} when the run starts` : 'Copied from a data pool when the run starts'}</DetailRow>
              )}
              <DetailRow label="Options">
                {[
                  row.live.empty_policy ? EMPTY_POLICY_LABELS[row.live.empty_policy] || row.live.empty_policy : '',
                  row.kind === 'run_live_table' && row.live.durability ? DURABILITY_LABELS[row.live.durability] || row.live.durability : '',
                  row.kind === 'run_live_table' && row.live.end_mode ? `${END_MODE_LABELS[row.live.end_mode] || row.live.end_mode}${row.live.output_pool_name ? ` (${row.live.output_pool_name})` : ''}` : '',
                  strategies.length === 1 ? strategies[0] : '',
                ].filter(Boolean).join(' · ') || 'Defaults'}
              </DetailRow>
            </>
          )}
          {row.parameters.length > 0 && (
            <DetailRow label="Parameters">
              <div className="scenario-data-table-wrap">
                <table className="scenario-data-parameters">
                  <thead><tr><th scope="col">Group</th><th scope="col">Parameter</th><th scope="col">Column</th><th scope="col">Policy</th><th scope="col">Set by</th></tr></thead>
                  <tbody>
                    {row.parameters.map(parameter => (
                      <tr key={`${parameter.groupName}:${parameter.name}`}>
                        <td>{parameter.groupName}</td>
                        <td><code>{parameter.name}</code></td>
                        <td>{parameter.column || '—'}</td>
                        <td>{parameter.policy || '—'}</td>
                        <td>{LAYER_LABELS[parameter.setBy]}</td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
              {links.onEditParameters && (
                <button type="button" className="btn btn-sm btn-secondary" aria-label={`${permissions.canManageTests ? 'Edit' : 'View'} parameters of ${row.name} in Run settings`} onClick={links.onEditParameters}>{permissions.canManageTests ? 'Edit in Run settings' : 'View in Run settings'}</button>
              )}
            </DetailRow>
          )}
        </dl>
        <div className="scenario-data-actions">
          {scripts.map(script => scriptLink(script, scripts.length > 1 ? `Edit in script editor (${script.scriptName})` : 'Edit in script editor'))}
          {testDataTarget && links.onOpenTestData && (
            <button type="button" className="btn btn-sm btn-secondary" aria-label={`${testDataLabel}: ${row.name}`} onClick={() => links.onOpenTestData?.(testDataTarget)}>{testDataLabel}</button>
          )}
        </div>
        <ScenarioDatasetRows row={row} refreshKey={refreshKey} />
      </div>
    </details>
  )
}
