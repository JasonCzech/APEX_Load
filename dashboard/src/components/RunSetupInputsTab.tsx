import { lazy, Suspense, useEffect, useMemo, useRef } from 'react'

import type { TestRunManifest, TestSummary } from '../types'
import LazyLoadBoundary from './LazyLoadBoundary'
import RunInputsSummary from './RunInputsSummary'
import { sharedAssetsHrefWithReturn } from './sharedAssetsNavigation'
import {
  collectConfiguredLiveTableBindings,
  collectLinkedDataPools,
  collectReferencedSecrets,
} from './runSetupDetailsModel'
import EmptyState from './ux/EmptyState'
import LoadingState from './ux/LoadingState'
import './RunSetupDetails.css'

const TestExecutionInputsCard = lazy(() => import('./TestExecutionInputsCard'))

interface Props {
  test: TestSummary
  manifest: TestRunManifest | null
  canManageTests: boolean
  currentHash?: string
  focusLiveTables?: boolean
  onFocusLiveTablesHandled?: () => void
  onOpenCommandCenter?: (testId: string) => void
}

export default function RunSetupInputsTab({
  test,
  manifest,
  canManageTests,
  currentHash,
  focusLiveTables = false,
  onFocusLiveTablesHandled,
  onOpenCommandCenter,
}: Props) {
  const liveTablesRef = useRef<HTMLElement | null>(null)

  useEffect(() => {
    if (!focusLiveTables) return
    const target = liveTablesRef.current
    if (!target) return
    target.scrollIntoView?.({ block: 'start' })
    target.focus({ preventScroll: true })
    onFocusLiveTablesHandled?.()
  }, [focusLiveTables, onFocusLiveTablesHandled])
  const routeHash = currentHash || (typeof window !== 'undefined' ? window.location.hash : '') || `#/test/${encodeURIComponent(test.id)}?tab=inputs`
  const projectId = manifest?.identity?.project_id || test.project_id
  const linkedPools = useMemo(() => collectLinkedDataPools(test.groups), [test.groups])
  const liveTableBindings = useMemo(() => collectConfiguredLiveTableBindings(test), [test])
  const referencedSecrets = useMemo(() => collectReferencedSecrets(manifest?.inputs, manifest), [manifest])
  const replacedSources = useMemo(
    () => (test.groups || []).flatMap(group => (group.replaced_script_sources || []).map(source => ({ group: group.name, source, type: group.replaced_script_source_types?.[source.toLowerCase()] || 'dataset' }))),
    [test.groups],
  )

  return (
    <div className="run-setup-stack">
      <section className="run-setup-card" aria-label="Effective inputs and parameters">
        <header className="run-setup-card-header">
          <div>
            <h3>Effective parameters &amp; data sources</h3>
            <p>Bound parameters, CSV data sources, selection strategies, and queue-time overrides across all groups.</p>
          </div>
        </header>
        <LazyLoadBoundary title="Run inputs could not be loaded.">
          <Suspense fallback={<LoadingState what="run inputs" inline />}>
            <TestExecutionInputsCard testId={test.id} status={test.status} canManage={canManageTests} />
          </Suspense>
        </LazyLoadBoundary>
        {manifest?.inputs && (
          <RunInputsSummary inputs={manifest.inputs} headingLevel={4} className="run-setup-subsection" currentHash={routeHash} />
        )}
      </section>

      <section className="run-setup-card" aria-label="Linked data pools">
        <header className="run-setup-card-header">
          <div>
            <h3>Linked data pools &amp; script dataset replacements</h3>
            <p>Snapshot rows copied from Shared assets data pools when the run was queued.</p>
          </div>
          {projectId && (
            <a className="btn btn-secondary btn-sm" href={sharedAssetsHrefWithReturn('test-data', routeHash, undefined, 'snapshot')}>
              Browse project data pools
            </a>
          )}
        </header>

        {linkedPools.length > 0 ? (
          <div className="run-setup-table-wrap" role="region" aria-label="Linked data pools table" tabIndex={0}>
            <table className="run-setup-table">
              <thead>
                <tr>
                  <th scope="col">Group</th>
                  <th scope="col">Dataset alias</th>
                  <th scope="col">Data pool</th>
                  <th scope="col">Copied rows</th>
                  <th scope="col">Columns</th>
                  <th scope="col">Rows revision</th>
                </tr>
              </thead>
              <tbody>
                {linkedPools.map(pool => (
                  <tr key={`${pool.groupName}-${pool.dataset}-${pool.pool_id}`}>
                    <th scope="row">{pool.groupName}</th>
                    <td><code>{pool.dataset}</code></td>
                    <td>
                      <a href={sharedAssetsHrefWithReturn('test-data', routeHash, pool.pool_id, 'snapshot')}>
                        {pool.pool_name || pool.pool_id}
                      </a>
                      {pool.empty_columns && pool.empty_columns.length > 0 && (
                        <span className="run-setup-cell-sub">Empty columns: {pool.empty_columns.join(', ')}</span>
                      )}
                    </td>
                    <td>{pool.row_count.toLocaleString()}</td>
                    <td>{pool.columns.join(', ') || '—'}</td>
                    <td><code>{pool.rows_revision || '—'}</code></td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        ) : (
          <EmptyState compact title="No linked static data pools bound to this run." />
        )}

        {replacedSources.length > 0 && (
          <div className="run-setup-subsection">
            <h4>Replaced script data sources</h4>
            <div className="run-setup-pill-list">
              {replacedSources.map(entry => (
                <span className="run-setup-badge" key={`${entry.group}-${entry.source}`}>
                  {entry.group}: {entry.source} ({entry.type})
                </span>
              ))}
            </div>
          </div>
        )}
      </section>

      <section id="live-tables-config" ref={liveTablesRef} className="run-setup-card" tabIndex={-1} aria-label="Configured live table bindings">
        <header className="run-setup-card-header">
          <div>
            <h3>Configured live-table bindings</h3>
            <p>Static bindings for run-scoped queues and shared cross-run project live tables. Live row values stay in Command Center.</p>
          </div>
          <div className="run-setup-card-actions">
            {projectId && (
              <a className="btn btn-secondary btn-sm" href={sharedAssetsHrefWithReturn('test-data', routeHash, undefined, 'live')}>
                Open Shared assets live tables
              </a>
            )}
            {onOpenCommandCenter && liveTableBindings.length > 0 && (
              <button type="button" className="btn btn-primary btn-sm" onClick={() => onOpenCommandCenter(test.id)}>
                Inspect live rows in Command Center
              </button>
            )}
          </div>
        </header>

        {liveTableBindings.length > 0 ? (
          <div className="run-setup-table-wrap" role="region" aria-label="Configured live table bindings table" tabIndex={0}>
            <table className="run-setup-table">
              <thead>
                <tr>
                  <th scope="col">Alias</th>
                  <th scope="col">Scope</th>
                  <th scope="col">Source table</th>
                  <th scope="col">Groups</th>
                  <th scope="col">Selection strategy</th>
                  <th scope="col">Provenance</th>
                </tr>
              </thead>
              <tbody>
                {liveTableBindings.map(item => (
                  <tr key={item.key}>
                    <th scope="row"><code>{item.alias}</code></th>
                    <td>{item.scope}</td>
                    <td>
                      {item.scope === 'project' && item.sourceId !== '—' ? (
                        <a href={sharedAssetsHrefWithReturn('test-data', routeHash, item.sourceId, 'live')}>
                          {item.sourceName}
                        </a>
                      ) : item.sourceName}
                      {item.sourceId !== '—' && <span className="run-setup-cell-sub"><code>{item.sourceId}</code></span>}
                    </td>
                    <td>{item.groups.join(', ') || 'All groups'}</td>
                    <td>{item.selectionStrategy}</td>
                    <td>{item.provenance}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        ) : (
          <EmptyState compact title="No live tables bound to this run." />
        )}
      </section>

      <section className="run-setup-card" aria-label="Secrets and redaction posture">
        <header className="run-setup-card-header">
          <div>
            <h3>Secret references &amp; redaction posture</h3>
            <p>Secret bindings referenced by scripts, inputs, or runtime overrides. Secret values are never exposed or stored in clear text.</p>
          </div>
          {projectId && (
            <a className="btn btn-secondary btn-sm" href={sharedAssetsHrefWithReturn('secrets', routeHash)}>
              Open Shared assets secrets
            </a>
          )}
        </header>

        {test.script_sourced_redaction_dropped_groups && test.script_sourced_redaction_dropped_groups.length > 0 && (
          <p className="advanced-inline-warning" role="status">
            Credential redaction matcher limit exceeded for groups: {test.script_sourced_redaction_dropped_groups.join(', ')}.
          </p>
        )}

        {referencedSecrets.length > 0 ? (
          <div className="run-setup-table-wrap" role="region" aria-label="Referenced secret bindings" tabIndex={0}>
            <table className="run-setup-table">
              <thead>
                <tr>
                  <th scope="col">Secret name</th>
                  <th scope="col">Scope</th>
                  <th scope="col">Bound location</th>
                </tr>
              </thead>
              <tbody>
                {referencedSecrets.map(secret => (
                  <tr key={`${secret.scope}-${secret.name}-${secret.detail}`}>
                    <th scope="row"><code>{`{{secret.${secret.name}}}`}</code></th>
                    <td>{secret.scope}</td>
                    <td>{secret.detail}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        ) : (
          <EmptyState compact title="No project secret references detected in the run manifest." />
        )}
      </section>
    </div>
  )
}
