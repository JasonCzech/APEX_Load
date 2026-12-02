import './Access.css'
import { useCallback, useEffect, useId, useRef, useState } from 'react'
import { useApi } from '../hooks/useApi'
import type { Domain, Project, DashboardAuditEventFilter, DashboardUserActivityResponse } from '../types'
import { downloadBlob } from '../utils/fileUtils'
import { getErrorMessage } from '../utils/errorUtils'
import { csvBlob, activityDateError } from './accessReporting'
import { formatDurationSeconds, formatNumber, formatTimestamp } from './accessUtils'
import EmptyState from './ux/EmptyState'
import LoadingState from './ux/LoadingState'
import { useInfiniteScrollTrigger } from './ux/useInfiniteScrollTrigger'

type Filter = { project: string; domain: string; actor: string; after: string; before: string }
/** The parent keys this report by workspace so a scope change discards pending results and filters. */
export default function AccessUsagePanel({
  projects,
  domains,
  activeProject,
  activeDomain,
  canQuery = true,
  onFilterSummaryChange,
}: {
  projects: Project[]
  domains: Domain[]
  activeProject?: Project | null
  activeDomain?: Domain | null
  canQuery?: boolean
  onFilterSummaryChange?: (summary: string) => void
}) {
  const api = useApi()
  const initial = {
    project: activeProject?.id || '',
    domain: activeDomain?.id || '',
    actor: '',
    after: '',
    before: '',
  }
  const [draft, setDraft] = useState<Filter>(initial)
  const [filter, setFilter] = useState<Filter>(initial)
  const [data, setData] = useState<DashboardUserActivityResponse | null>(null)
  const [runs, setRuns] = useState<NonNullable<DashboardUserActivityResponse['usage_runs']>>([])
  const [runsHasMore, setRunsHasMore] = useState(false)
  const [runsLoadingMore, setRunsLoadingMore] = useState(false)
  const [error, setError] = useState('')
  const [notice, setNotice] = useState('')
  const [revision, setRevision] = useState(0)
  const [exporting, setExporting] = useState(false)
  const [sort, setSort] = useState<'user' | 'runs' | 'vusers' | 'duration' | 'seconds'>('seconds')
  const [ascending, setAscending] = useState(false)
  const generationRef = useRef(0)
  const runsLoadingMoreRef = useRef(false)
  const baseId = useId().replace(/:/g, '')
  const dateErrorId = `${baseId}-usage-date-error`
  const usageCaptionId = `${baseId}-usage-caption`
  const runsCaptionId = `${baseId}-usage-runs-caption`
  const validation = activityDateError(draft.after, draft.before)
  useEffect(() => {
    if (!onFilterSummaryChange) return
    const parts: string[] = []
    if (filter.domain) {
      parts.push(`Domain: ${domains.find(domain => domain.id === filter.domain)?.name || filter.domain}`)
    }
    if (filter.project) {
      parts.push(`Project: ${projects.find(project => project.id === filter.project)?.name || filter.project}`)
    }
    if (filter.actor.trim()) {
      parts.push(`Actor: ${filter.actor.trim()}`)
    }
    if (filter.after || filter.before) {
      parts.push(`${filter.after || 'Any start'} to ${filter.before || 'Any end'}`)
    }
    onFilterSummaryChange(parts.length > 0 ? parts.join(' · ') : 'All recorded activity')
  }, [domains, filter.actor, filter.after, filter.before, filter.domain, filter.project, onFilterSummaryChange, projects])
  useEffect(() => {
    const generation = ++generationRef.current
    runsLoadingMoreRef.current = false
    setRunsLoadingMore(false)
    if (!canQuery) {
      setData(null)
      setRuns([])
      setRunsHasMore(false)
      setError('')
      return
    }
    let cancelled = false
    setData(null)
    setRuns([])
    setRunsHasMore(false)
    setError('')
    const query: DashboardAuditEventFilter = {
      report: 'usage',
      project_id: filter.project || undefined,
      domain_id: filter.domain || undefined,
      actor_subject: filter.actor.trim() || undefined,
      created_after: filter.after ? new Date(filter.after).toISOString() : undefined,
      created_before: filter.before ? new Date(filter.before).toISOString() : undefined,
      limit: 25,
      offset: 0,
    }
    void api
      .getAuthUserActivity(query)
      .then((result) => {
        if (!cancelled && generationRef.current === generation) {
          setData(result)
          setRuns(result.usage_runs || [])
          setRunsHasMore(Boolean(result.has_more))
        }
      })
      .catch((error) => {
        if (!cancelled && generationRef.current === generation) setError(getErrorMessage(error, 'Unable to load usage'))
      })
    return () => {
      cancelled = true
    }
  }, [api, canQuery, filter, revision])
  const loadMoreRuns = useCallback(() => {
    if (!canQuery || !data || !runsHasMore || runsLoadingMoreRef.current) return
    const generation = generationRef.current
    runsLoadingMoreRef.current = true
    setRunsLoadingMore(true)
    const query: DashboardAuditEventFilter = {
      report: 'usage',
      project_id: filter.project || undefined,
      domain_id: filter.domain || undefined,
      actor_subject: filter.actor.trim() || undefined,
      created_after: filter.after ? new Date(filter.after).toISOString() : undefined,
      created_before: filter.before ? new Date(filter.before).toISOString() : undefined,
      limit: 25,
      offset: runs.length,
    }
    void api
      .getAuthUserActivity(query)
      .then((result) => {
        if (generationRef.current !== generation) return
        const nextRuns = result.usage_runs || []
        setRuns((current) => {
          const seen = new Set(current.map((item) => item.id))
          return [...current, ...nextRuns.filter((item) => !seen.has(item.id))]
        })
        setRunsHasMore(Boolean(result.has_more) && nextRuns.length > 0)
      })
      .catch((err) => {
        if (generationRef.current === generation) {
          setNotice(getErrorMessage(err, 'Unable to load more matching runs'))
        }
      })
      .finally(() => {
        if (generationRef.current === generation) {
          runsLoadingMoreRef.current = false
          setRunsLoadingMore(false)
        }
      })
  }, [api, canQuery, data, filter, runs.length, runsHasMore])
  const { scrollRef: runsScrollRef, handleScroll: handleRunsScroll } = useInfiniteScrollTrigger<HTMLDivElement>({
    hasMore: runsHasMore,
    loading: !data || runsLoadingMore,
    onLoadMore: loadMoreRuns,
    contentCount: runs.length,
  })
  const rows = [...(data?.usage.by_user || [])].sort((a, b) => {
    const values = {
      user: (a.key || '').localeCompare(b.key || ''),
      runs: a.run_count - b.run_count,
      vusers: a.total_vusers - b.total_vusers,
      duration: a.duration_seconds - b.duration_seconds,
      seconds: a.vuser_seconds - b.vuser_seconds,
    }
    return values[sort] * (ascending ? 1 : -1)
  })
  const exportUsage = async () => {
    if (!data || exporting) return
    setExporting(true)
    setNotice('')
    try {
      const outcome = await downloadBlob(
        csvBlob([
          [
            'user',
            'runs',
            'total_vusers',
            'duration_seconds',
            'vuser_seconds',
            'project',
            'domain',
            'run_created_after',
            'run_created_before',
            'generated_at',
          ],
          ...rows.map((row) => [
            row.key,
            row.run_count,
            row.total_vusers,
            row.duration_seconds,
            row.vuser_seconds,
            filter.project,
            filter.domain,
            filter.after ? new Date(filter.after).toISOString() : '',
            filter.before ? new Date(filter.before).toISOString() : '',
            data.usage.generated_at,
          ]),
        ]),
        'apexload-usage-by-user.csv',
      )
      if (outcome !== 'cancelled') setNotice('Usage export downloaded.')
    } catch (error) {
      setNotice(getErrorMessage(error, 'Unable to export usage'))
    } finally {
      setExporting(false)
    }
  }
  const apply = (next: Filter) => {
    setFilter(next)
    setRevision((value) => value + 1)
  }
  return (
    <section aria-label="Usage report">
      <p>
        Usage covers retained runs, selected by <strong>run creation time</strong> (local dates). Duration is
        active elapsed time; VUser seconds is configured VUsers × active duration, not billed usage. A run is
        attributed to its starter, then creator; otherwise it is unattributed.
      </p>
      <form
        className="access-table-toolbar"
        aria-label="Usage filters"
        noValidate
        onSubmit={(event) => {
          event.preventDefault()
          if (!validation) apply(draft)
        }}
      >
        <label>
          <span>Usage domain</span>
          <select
            value={draft.domain}
            onChange={(event) => setDraft({ ...draft, domain: event.target.value, project: '' })}
          >
            <option value="">All authorized domains</option>
            {domains.map((domain) => (
              <option key={domain.id} value={domain.id}>
                {domain.name}
              </option>
            ))}
          </select>
        </label>
        <label>
          <span>Usage project</span>
          <select
            value={draft.project}
            onChange={(event) => setDraft({ ...draft, project: event.target.value })}
          >
            <option value="">All authorized projects</option>
            {projects
              .filter((project) => !draft.domain || project.domain_id === draft.domain)
              .map((project) => (
                <option key={project.id} value={project.id}>
                  {project.name}
                </option>
              ))}
          </select>
        </label>
        <label>
          <span>Usage actor subject</span>
          <input
            value={draft.actor}
            onChange={(event) => setDraft({ ...draft, actor: event.target.value })}
            placeholder="Subject or unattributed"
            autoCorrect="off"
            autoCapitalize="none"
            spellCheck={false}
          />
        </label>
        <label>
          <span>Run created after (local time)</span>
          <input
            type="datetime-local"
            value={draft.after}
            onChange={(event) => setDraft({ ...draft, after: event.target.value })}
            aria-invalid={validation ? 'true' : 'false'}
            aria-describedby={validation ? dateErrorId : undefined}
          />
        </label>
        <label>
          <span>Run created before (local time)</span>
          <input
            type="datetime-local"
            value={draft.before}
            onChange={(event) => setDraft({ ...draft, before: event.target.value })}
            aria-invalid={validation ? 'true' : 'false'}
            aria-describedby={validation ? dateErrorId : undefined}
          />
        </label>
        <button className="btn btn-primary" type="submit" disabled={!!validation}>
          Apply usage filters
        </button>
      </form>
      {validation && <p id={dateErrorId} role="alert">{validation}</p>}
      <p>
        Applied scope:{' '}
        {domains.find((domain) => domain.id === filter.domain)?.name || 'All authorized domains'} /{' '}
        {projects.find((project) => project.id === filter.project)?.name || 'All authorized projects'} ·
        Actor: {filter.actor || 'All'} · Created: {filter.after || 'Any start'} to{' '}
        {filter.before || 'Any end'}.
      </p>
      {error ? (
        <p role="alert">
          {error} <button type="button" className="btn btn-secondary btn-sm" onClick={() => setRevision((value) => value + 1)}>Retry usage</button>
        </p>
      ) : !data ? (
        <LoadingState inline what="usage" />
      ) : (
        <>
          <div className="access-panel-header">
            <p>
              {data.usage.totals.run_count} matching runs · As of {formatTimestamp(data.usage.generated_at)}
            </p>
            <button className="btn btn-secondary" type="button" disabled={exporting} onClick={() => void exportUsage()}>
              Export usage CSV
            </button>
          </div>
          <div className="access-table-wrap" data-table-pagination="off" tabIndex={0} role="region" aria-labelledby={usageCaptionId}>
            <table className="access-data-table access-usage-table">
              <caption id={usageCaptionId} className="sr-only">Usage by user</caption>
              <thead>
                <tr>
                  {(
                    [
                      ['user', 'User'],
                      ['runs', 'Runs'],
                      ['vusers', 'Total VUsers'],
                      ['duration', 'Duration'],
                      ['seconds', 'VUser seconds'],
                    ] as const
                  ).map(([key, label]) => (
                    <th
                      key={key}
                      scope="col"
                      className="sortable"
                      aria-sort={sort === key ? (ascending ? 'ascending' : 'descending') : undefined}
                    >
                      <button
                        type="button"
                        onClick={() => {
                          setSort(key)
                          setAscending(sort === key ? !ascending : key === 'user')
                        }}
                      >
                        {label}
                      </button>
                    </th>
                  ))}
                </tr>
              </thead>
              <tbody>
                {rows.map((row) => (
                  <tr key={row.key || 'unattributed'}>
                    <td>
                      <button
                        type="button"
                        className="access-row-primary"
                        aria-label={`Show runs for ${row.key || 'unattributed'}`}
                        onClick={() => {
                          const next = { ...filter, actor: row.key || 'unattributed' }
                          setDraft(next)
                          apply(next)
                        }}
                      >
                        {row.key || 'unattributed'}
                      </button>
                    </td>
                    <td>{formatNumber(row.run_count)}</td>
                    <td>{formatNumber(row.total_vusers)}</td>
                    <td>{formatDurationSeconds(row.duration_seconds)}</td>
                    <td>{formatNumber(row.vuser_seconds)}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
          {!rows.length && (
            <EmptyState compact title="No runs match these filters." hint="Clear the actor or broaden the creation dates." />
          )}
          <h4>Matching runs</h4>
          <div ref={runsScrollRef} onScroll={handleRunsScroll} className="access-table-wrap" data-table-pagination="off" tabIndex={0} role="region" aria-labelledby={runsCaptionId}>
            <table className="access-data-table">
              <caption id={runsCaptionId} className="sr-only">Matching runs</caption>
              <thead>
                <tr>
                  <th scope="col">Run</th>
                  <th scope="col">Actor</th>
                  <th scope="col">Created</th>
                  <th scope="col">Status</th>
                </tr>
              </thead>
              <tbody>
                {runs.map((run) => (
                  <tr key={run.id}>
                    <td>
                      <a
                        href={`#/test/${encodeURIComponent(run.id)}?projectId=${encodeURIComponent(run.project_id)}`}
                      >
                        {run.name}
                      </a>
                    </td>
                    <td>{run.actor}</td>
                    <td>{formatTimestamp(run.created_at)}</td>
                    <td>{run.status}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
          <p role="status">
            {runsLoadingMore
              ? `Showing ${runs.length.toLocaleString()} matching run${runs.length === 1 ? '' : 's'} · Loading more…`
              : runsHasMore
                ? `Showing ${runs.length.toLocaleString()} matching run${runs.length === 1 ? '' : 's'} · scroll for more`
                : `Showing ${runs.length.toLocaleString()} matching run${runs.length === 1 ? '' : 's'}`}
          </p>
        </>
      )}
      {notice && <p role="status">{notice}</p>}
    </section>
  )
}
