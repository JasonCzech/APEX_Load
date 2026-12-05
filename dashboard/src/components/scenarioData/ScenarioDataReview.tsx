// The scenario Data step: a read-only review of the data a scenario's
// scripts read. Data is set up in each script (or Shared assets › Test data);
// this view links there and never changes it.
import { useEffect, useId, useMemo, useRef, useState } from 'react'
import EmptyState from '../ux/EmptyState'
import LoadingState from '../ux/LoadingState'
import Notice from '../ux/Notice'
import { issueKey } from '../inputsModel'
import type { EffectiveInputsResponse } from '../../types/inputs'
import type { SharedDataPoolListEntry } from '../../types/dataPools'
import type { ProjectLiveTableView } from '../../types/projectLiveTables'
import type { StoredScript } from '../../types/storedContent'
import ScenarioDatasetRow, { type ScenarioDatasetLinks, type ScenarioDatasetPermissions } from './ScenarioDatasetRow'
import { buildScenarioDataView, filterDatasetRows, type ScenarioDatasetKindFilter } from './scenarioDataModel'
import './ScenarioDataReview.css'

export interface ScenarioDataReviewProps {
  /** The data check: effective inputs of the scenario's groups. */
  check: { data?: EffectiveInputsResponse | null; loading: boolean; error?: string; retry?: () => void }
  /** Groups that have a script (none: an empty state pointing to Start). */
  scriptGroupCount: number
  scriptsById: ReadonlyMap<string, StoredScript>
  /** Scripts whose details could not be loaded. */
  unavailableScripts?: number
  pools: readonly SharedDataPoolListEntry[]
  poolsLoaded: boolean
  projectTables: readonly ProjectLiveTableView[]
  permissions: ScenarioDatasetPermissions
  links: ScenarioDatasetLinks
  /** Bumped to reload rows after a link out returns. */
  refreshKey?: number | string
  onRefresh?: () => void
  onGoToStart?: () => void
}

const FILTER_THRESHOLD = 4

export default function ScenarioDataReview({
  check, scriptGroupCount, scriptsById, unavailableScripts = 0, pools, poolsLoaded, projectTables,
  permissions, links, refreshKey, onRefresh, onGoToStart,
}: ScenarioDataReviewProps) {
  const id = useId()
  const rootRef = useRef<HTMLElement>(null)
  const [query, setQuery] = useState('')
  const [kind, setKind] = useState<ScenarioDatasetKindFilter>('all')
  const [group, setGroup] = useState('')
  const [issuesOnly, setIssuesOnly] = useState(false)

  useEffect(() => {
    const el = rootRef.current
    if (!el) return
    const sync = (width: number) => {
      if (width > 0 && width <= 640) el.setAttribute('data-narrow', 'true')
      else el.removeAttribute('data-narrow')
    }
    sync(el.getBoundingClientRect().width)
    if (typeof ResizeObserver === 'undefined') return
    const observer = new ResizeObserver(entries => {
      for (const entry of entries) sync(entry.contentRect.width || el.getBoundingClientRect().width)
    })
    observer.observe(el)
    return () => observer.disconnect()
  }, [])

  const view = useMemo(() => buildScenarioDataView({
    response: check.data,
    scriptsById,
    pools,
    poolsLoaded,
    projectTables,
  }), [check.data, poolsLoaded, pools, projectTables, scriptsById])
  // Filters apply only while they are shown (four or more datasets), and a
  // group that is no longer in the scenario filters nothing.
  const filtersShown = view.rows.length >= FILTER_THRESHOLD
  const activeGroup = view.groupNames.includes(group) ? group : ''
  const rows = useMemo(
    () => filtersShown ? filterDatasetRows(view.rows, { query, kind, group: activeGroup, issuesOnly }) : view.rows,
    [activeGroup, filtersShown, issuesOnly, kind, query, view.rows],
  )
  const filtered = filtersShown && (query.trim() !== '' || kind !== 'all' || activeGroup !== '' || issuesOnly)
  const clearFilters = () => { setQuery(''); setKind('all'); setGroup(''); setIssuesOnly(false) }

  let body
  if (scriptGroupCount === 0) {
    body = <EmptyState title="No scripts yet." hint="Choose a script for each group to see the data it reads." action={onGoToStart ? <button type="button" className="btn btn-secondary btn-sm" onClick={onGoToStart}>Go to Start</button> : undefined} />
  } else if (check.loading && !check.data) {
    body = <LoadingState what="test data" inline />
  } else if (!check.data && check.error) {
    body = null
  } else if (view.rows.length === 0) {
    body = <EmptyState title="No test data yet." hint="These scripts read no data. Add a dataset in the script editor." />
  } else {
    const summary = view.summary
    body = <>
      <ul className="scenario-review-grid scenario-data-strip" aria-label="Test data summary">
        <li className="scenario-review-card"><span>Datasets</span><strong>{summary.datasets}</strong></li>
        <li className="scenario-review-card"><span>Script files</span><strong>{summary.scriptFiles}</strong></li>
        <li className="scenario-review-card"><span>Data pools</span><strong>{summary.dataPools}</strong></li>
        <li className="scenario-review-card"><span>Live tables</span><strong>{summary.liveTables}</strong></li>
        {summary.notSupplied > 0 && <li className="scenario-review-card scenario-data-strip-warning"><span>Not supplied</span><strong>{summary.notSupplied}</strong></li>}
        {summary.issues > 0 && <li className="scenario-review-card scenario-data-strip-warning"><span>Issues</span><strong>{summary.issues}</strong></li>}
      </ul>
      {/* One notice per severity, so several findings announce once. */}
      {(['error', 'warning'] as const).map(severity => {
        const issues = view.unattachedIssues.filter(issue => (issue.severity === 'error') === (severity === 'error'))
        if (issues.length === 0) return null
        return (
          <Notice key={severity} tone={severity}>
            {issues.length === 1 ? issues[0].message : <ul className="scenario-data-notice-list">{issues.map(issue => <li key={issueKey(issue)}>{issue.message}</li>)}</ul>}
          </Notice>
        )
      })}
      {filtersShown && (
        <div className="scenario-data-filters" role="search">
          <label>
            <span>Search datasets</span>
            <input type="search" autoComplete="off" value={query} onChange={event => setQuery(event.target.value)} />
          </label>
          <label>
            <span className="sr-only">Kind</span>
            <select aria-label="Dataset kind" value={kind} onChange={event => setKind(event.target.value as ScenarioDatasetKindFilter)}>
              <option value="all">All kinds</option>
              <option value="script_file">Script files</option>
              <option value="data_pool">Data pools</option>
              <option value="live_table">Live tables</option>
              <option value="not_supplied">Not supplied</option>
            </select>
          </label>
          <label>
            <span className="sr-only">Group</span>
            <select aria-label="Group" value={activeGroup} onChange={event => setGroup(event.target.value)}>
              <option value="">All groups</option>
              {view.groupNames.map(name => <option key={name} value={name}>{name}</option>)}
            </select>
          </label>
          <label className="scenario-data-filter-check">
            <input type="checkbox" checked={issuesOnly} onChange={event => setIssuesOnly(event.target.checked)} />
            <span>Issues only</span>
          </label>
        </div>
      )}
      {rows.length === 0 && filtered
        ? <EmptyState compact title="No datasets match." action={<button type="button" className="btn btn-secondary btn-sm" onClick={clearFilters}>Clear filters</button>} />
        : <div className="scenario-data-list" role="group" aria-labelledby={`${id}-heading`}>
            {rows.map(row => <ScenarioDatasetRow key={row.key} row={row} permissions={permissions} links={links} refreshKey={refreshKey} />)}
          </div>}
      {view.otherParameterCount > 0 && (
        <p className="scenario-data-other-parameters">
          {view.otherParameterCount === 1 ? '1 other parameter does not read a dataset.' : `${view.otherParameterCount} other parameters do not read a dataset.`}
          {links.onEditParameters && <>{' '}<button type="button" className="btn btn-sm btn-ghost" onClick={links.onEditParameters}>View in Run settings</button></>}
        </p>
      )}
    </>
  }

  return (
    <section ref={rootRef} className="scenario-data-review" aria-label="Test data review">
      <span id={`${id}-heading`} className="sr-only">Datasets</span>
      {onRefresh && (
        <div className="scenario-data-review-actions">
          <button type="button" className="btn btn-sm btn-secondary" onClick={onRefresh} disabled={check.loading}>Refresh</button>
        </div>
      )}
      {check.error && (
        <Notice tone="error" action={check.retry ? <button type="button" className="btn btn-sm btn-secondary" onClick={check.retry}>Retry</button> : undefined}>
          {check.error}
        </Notice>
      )}
      {unavailableScripts > 0 && (
        <Notice tone="warning">{unavailableScripts === 1 ? 'Details could not be loaded for 1 script.' : `Details could not be loaded for ${unavailableScripts} scripts.`}</Notice>
      )}
      {body}
    </section>
  )
}
