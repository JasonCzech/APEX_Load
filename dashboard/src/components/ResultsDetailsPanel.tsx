import { useEffect, useState } from 'react'
import { formatDateTime } from '../utils/dateTime'
import { formatElapsedSeconds } from './runReport/executionPresentation'
import type { TestSummary } from '../types'
import type { LibraryCatalogItem } from '../types/library'
import DesktopApiResourceLink from './DesktopApiResourceLink'
import { formatLibraryDateTime, shortLibraryHash } from './libraryFederationUtils'
import ActorAttributionValue from './ActorAttributionValue'
import {
  resolveCreatorAttribution,
  resolveLastEditorAttribution,
  resolveRunByAttribution,
  resolveStartedByAttribution,
  resolveStoppedByAttribution,
} from './objectAttribution'
import ObjectHistory from './ObjectHistory'
import ReferenceKeyBadge from './ReferenceKeyBadge'
import ResultHeadline from './ResultHeadline'
import { formatBaselinePin, type ResultSourceRow, resultSourceStatusTone } from './resultsModels'
import { formatImportProvenanceSummary } from '../utils/importProvenance'
import StatusBadge from './StatusBadge'

interface Props {
  row: ResultSourceRow | null
  applicationName?: string
  releaseName?: string
  resolvedStatus?: string
  isSelectedForCompare: boolean
  canSelectForCompare: boolean
  deleting: boolean
  exportingDataset?: boolean
  canManageTests: boolean
  hostItem?: LibraryCatalogItem
  pushItem?: LibraryCatalogItem
  remoteItemHref?: string
  federationActionBlocked: boolean
  federationActionBlockedReason?: string
  pullDestination: { applicationId?: string; releaseId?: string }
  onOpenReport?: (id: string) => void
  onExportDataset?: (test: TestSummary) => void
  onOpenCommandCenter?: (id: string) => void
  onToggleCompare?: (id: string) => void
  onToggleBaselinePin?: (test: TestSummary) => void
  onDelete?: (test: TestSummary) => void
  onPushLocal?: (item: LibraryCatalogItem) => void
  onPullRemote?: (item: LibraryCatalogItem, dest: { applicationId?: string; releaseId?: string }) => void
  onCompareFederation?: (localId: string, hostItem: LibraryCatalogItem) => void
}

export default function ResultsDetailsPanel({
  row,
  applicationName,
  releaseName,
  resolvedStatus,
  isSelectedForCompare,
  canSelectForCompare,
  deleting,
  exportingDataset = false,
  canManageTests,
  hostItem,
  pushItem,
  remoteItemHref,
  federationActionBlocked,
  federationActionBlockedReason,
  pullDestination,
  onOpenReport,
  onExportDataset,
  onOpenCommandCenter,
  onToggleCompare,
  onToggleBaselinePin,
  onDelete,
  onPushLocal,
  onPullRemote,
  onCompareFederation,
}: Props) {
  const [copiedId, setCopiedId] = useState('')
  const currentId = row?.test?.id || row?.externalImport?.id || row?.item?.id || ''

  useEffect(() => {
    setCopiedId('')
  }, [currentId])

  if (!row) return null

  const copyIdentifier = async (value: string) => {
    if (!value) return
    try {
      await navigator.clipboard?.writeText(value)
      setCopiedId(value)
    } catch {
      setCopiedId('')
    }
  }

  const transferConflict = row.syncStatus === 'conflict'
  const transferDisabled = federationActionBlocked || transferConflict
  const transferTitle = transferConflict ? 'Compare this conflict before transferring.' : federationActionBlockedReason

  if (row.source === 'Remote' && row.item) {
    const remoteItem = row.item
    return (
      <div className="settings-companion-card">
        <div className="settings-companion-card-header">
          <div className="settings-companion-card-heading">
            <h3 className="settings-companion-eyebrow">Remote result</h3>
            <strong>{row.name}</strong>
          </div>
          <div className="settings-companion-badges">
            <span className="script-health-token">Remote</span>
            <span className={`script-health-token ${resultSourceStatusTone(row.status)}`}>{row.status}</span>
          </div>
        </div>

        <dl className="settings-help-kv">
          <div>
            <dt>Remote ID</dt>
            <dd>
              <code>{remoteItem.id}</code>{' '}
              <button type="button" className="btn btn-sm btn-ghost" onClick={() => { void copyIdentifier(remoteItem.id) }}>
                {copiedId === remoteItem.id ? 'Copied' : 'Copy ID'}
              </button>
            </dd>
          </div>
          <div><dt>Release</dt><dd>{row.releaseName || row.releaseId || 'Unmapped'}</dd></div>
          <div><dt>Sync status</dt><dd>{row.syncStatus}</dd></div>
          <div><dt>Content hash</dt><dd>{shortLibraryHash(remoteItem.content_hash)}</dd></div>
          <div><dt>Archive</dt><dd>{row.hasArchive ? 'Ready' : 'Unavailable'}</dd></div>
          <div><dt>Updated</dt><dd>{formatLibraryDateTime(remoteItem.updated_at || row.startedAt)}</dd></div>
        </dl>

        <div className="settings-inline-actions">
          {canManageTests && onPullRemote && (
            <button
              type="button"
              className="btn btn-sm btn-primary"
              disabled={transferDisabled}
              title={transferTitle}
              aria-describedby={transferDisabled && transferTitle ? `pull-blocked-${remoteItem.id}` : undefined}
              onClick={() => onPullRemote(remoteItem, pullDestination)}
            >
              Pull
            </button>
          )}
          {remoteItem.local_item_id && onCompareFederation && (
            <button type="button" className="btn btn-sm btn-secondary" onClick={() => onCompareFederation(remoteItem.local_item_id!, remoteItem)}>
              Compare
            </button>
          )}
          {remoteItemHref && (
            <a className="btn btn-sm btn-ghost" href={remoteItemHref} target="_blank" rel="noreferrer">
              Open in remote workspace
            </a>
          )}
        </div>
        {canManageTests && transferDisabled && transferTitle && (
          <p id={`pull-blocked-${remoteItem.id}`} className="settings-help-copy">{transferTitle}</p>
        )}
        {!canManageTests && (
          <p className="settings-help-copy">Read-only access: pulling remote results requires test management permission.</p>
        )}
      </div>
    )
  }

  if (row.externalImport) {
    const imported = row.externalImport
    const resolvedImportPushItem = pushItem ?? row.item
    const importLastEditedBy = resolveLastEditorAttribution(imported.activity)
    const archiveHref = imported.has_archive
      ? `/api/v1/library/results/${encodeURIComponent(imported.id)}/archive`
      : ''
    return (
      <>
        <div className="settings-companion-card">
          <div className="settings-companion-card-header">
            <div className="settings-companion-card-heading">
              <h3 className="settings-companion-eyebrow">Imported result</h3>
              <strong>{row.name}</strong>
            </div>
            <div className="settings-companion-badges">
              <span className="script-health-token">Local</span>
              <span className="protocol-badge">{imported.provider}</span>
              <span className={`script-health-token ${resultSourceStatusTone(row.status)}`}>{row.status}</span>
            </div>
          </div>

          <div className="settings-inline-actions">
            {archiveHref && (
              <DesktopApiResourceLink
                className="btn btn-sm btn-primary"
                href={archiveHref}
                filename={`${imported.name || imported.id}-${imported.id}.zip`}
                target="_blank"
                rel="noreferrer"
              >
                Open Archive
              </DesktopApiResourceLink>
            )}
            {canManageTests && resolvedImportPushItem && onPushLocal && (
              <button
                type="button"
                className="btn btn-sm btn-secondary"
                disabled={transferDisabled}
                title={transferTitle}
                aria-describedby={transferDisabled && transferTitle ? `push-blocked-${imported.id}` : undefined}
                onClick={() => onPushLocal(resolvedImportPushItem)}
              >
                Push
              </button>
            )}
            {hostItem?.local_item_id && onCompareFederation && (
              <button type="button" className="btn btn-sm btn-ghost" onClick={() => onCompareFederation(imported.id, hostItem)}>
                Compare
              </button>
            )}
          </div>
          {canManageTests && resolvedImportPushItem && transferDisabled && transferTitle && (
            <p id={`push-blocked-${imported.id}`} className="settings-help-copy">{transferTitle}</p>
          )}

          <dl className="settings-help-kv">
            <div>
              <dt>Import ID</dt>
              <dd>
                <code>{imported.id}</code>{' '}
                <button type="button" className="btn btn-sm btn-ghost" onClick={() => { void copyIdentifier(imported.id) }}>
                  {copiedId === imported.id ? 'Copied' : 'Copy ID'}
                </button>
              </dd>
            </div>
            <div><dt>Provider</dt><dd>{imported.provider}</dd></div>
            <div><dt>Origin</dt><dd>{imported.source || 'Uploaded bundle'}</dd></div>
            <div><dt>Application</dt><dd>{applicationName || imported.application_id || 'Unassigned'}</dd></div>
            <div><dt>Release</dt><dd>{releaseName || row.releaseName || imported.release_id || 'Unassigned'}</dd></div>
            <div><dt>Peak VUsers</dt><dd>{row.totalVusers ?? 'Unknown'}</dd></div>
            <div><dt>Archive</dt><dd>{row.archiveCount !== undefined ? `${row.archiveCount.toLocaleString()} transactions` : row.hasArchive ? 'Ready' : 'Unavailable'}</dd></div>
            <div><dt>Content hash</dt><dd>{shortLibraryHash(imported.content_hash)}</dd></div>
            <div><dt>Imported by</dt><dd><ActorAttributionValue actor={resolveCreatorAttribution(imported.activity, { createdAt: imported.created_at })} fallbackDate={imported.created_at} /></dd></div>
            {importLastEditedBy && (
              <div><dt>Last edited by</dt><dd><ActorAttributionValue actor={importLastEditedBy} /></dd></div>
            )}
            <div><dt>Sync status</dt><dd>{row.syncStatus}</dd></div>
          </dl>
        </div>

        <div className="settings-companion-card">
          <ObjectHistory
            key={imported.id}
            compact
            projectId={imported.project_id}
            resourceType="external_result_import"
            resourceId={imported.id}
            activity={imported.activity}
          />
        </div>
      </>
    )
  }

  const test = row.test
  if (!test) return null
  const resolvedPushItem = pushItem ?? row.item
  const displayStatus = resolvedStatus || row.status
  const pauseSeconds = test.cumulative_pause_ns ? Math.round(test.cumulative_pause_ns / 1_000_000_000) : 0
  const planLink = test.execution_plan
  const lastEditedBy = resolveLastEditorAttribution(test.activity)

  return (
    <>
      <div className="settings-companion-card">
        <div className="settings-companion-card-header">
          <div className="settings-companion-card-heading">
            <h3 className="settings-companion-eyebrow">Run details</h3>
            <strong>{test.name}</strong>
          </div>
          <div className="settings-companion-badges">
            <StatusBadge status={displayStatus} stoppedByOperator={Boolean(test.stopped_by_subject)} />
            {test.imported_from && (
              <span className="script-health-token" title={formatImportProvenanceSummary(test.imported_from)}>
                Imported
              </span>
            )}
            {test.baseline_pinned && <span className="script-health-token healthy">Baseline</span>}
            {test.script_shakeout && <span className="script-health-token">Shakeout</span>}
          </div>
        </div>

        {test.error && (
          <div className="settings-error-inline" role="note">
            {test.error}
          </div>
        )}

        <div className="settings-inline-actions">
          {onOpenReport && (
            <button type="button" className="btn btn-sm btn-primary" onClick={() => onOpenReport(test.id)}>
              View results
            </button>
          )}
          {test.archive && onExportDataset && (
            <button
              type="button"
              className="btn btn-sm btn-secondary"
              disabled={exportingDataset}
              onClick={() => onExportDataset(test)}
            >
              {exportingDataset ? 'Exporting dataset…' : 'Export dataset'}
            </button>
          )}
          {onOpenCommandCenter && (
            <button type="button" className="btn btn-sm btn-secondary" onClick={() => onOpenCommandCenter(test.id)}>
              Open in Command Center
            </button>
          )}
          {onToggleCompare && (
            <button
              type="button"
              className="btn btn-sm btn-ghost"
              disabled={!isSelectedForCompare && !canSelectForCompare}
              onClick={() => onToggleCompare(test.id)}
            >
              {isSelectedForCompare ? 'Remove from comparison' : 'Add to comparison'}
            </button>
          )}
          {canManageTests && onToggleBaselinePin && (
            <button type="button" className="btn btn-sm btn-ghost" onClick={() => onToggleBaselinePin(test)}>
              {test.baseline_pinned ? 'Unpin Baseline' : 'Pin Baseline'}
            </button>
          )}
          {canManageTests && resolvedPushItem && onPushLocal && (
            <button
              type="button"
              className="btn btn-sm btn-ghost"
              disabled={transferDisabled}
              title={transferTitle}
              aria-describedby={transferDisabled && transferTitle ? `push-blocked-${test.id}` : undefined}
              onClick={() => onPushLocal(resolvedPushItem)}
            >
              Push
            </button>
          )}
          {hostItem?.local_item_id && onCompareFederation && (
            <button type="button" className="btn btn-sm btn-ghost" onClick={() => onCompareFederation(test.id, hostItem)}>
              Compare
            </button>
          )}
          {canManageTests && onDelete && (
            <button type="button" className="btn btn-sm btn-danger" disabled={deleting} onClick={() => onDelete(test)}>
              {deleting ? 'Deleting…' : 'Delete'}
            </button>
          )}
        </div>
        {canManageTests && resolvedPushItem && transferDisabled && transferTitle && (
          <p id={`push-blocked-${test.id}`} className="settings-help-copy">{transferTitle}</p>
        )}

        <dl className="settings-help-kv">
          <div>
            <dt>Reference key</dt>
            <dd>{test.ref_key ? <ReferenceKeyBadge value={test.ref_key} /> : 'Not assigned'}</dd>
          </div>
          <div>
            <dt>Run ID</dt>
            <dd>
              <code>{test.id}</code>{' '}
              <button type="button" className="btn btn-sm btn-ghost" onClick={() => { void copyIdentifier(test.id) }}>
                {copiedId === test.id ? 'Copied' : 'Copy ID'}
              </button>
            </dd>
          </div>
          <div><dt>Application</dt><dd>{applicationName || test.application_id || 'Unassigned'}</dd></div>
          <div><dt>Release</dt><dd>{releaseName || row.releaseName || test.release_id || 'Unassigned'}</dd></div>
          <div>
            <dt>Execution plan</dt>
            <dd>
              {planLink
                ? `${planLink.plan_name || planLink.plan_id} (step ${planLink.entry_number ?? planLink.entry_order}${planLink.entry_count ? ` of ${planLink.entry_count}` : ''})`
                : 'Standalone run'}
            </dd>
          </div>
          <div><dt>Sync status</dt><dd>{row.syncStatus}</dd></div>
          {test.imported_from && (
            <>
              <div>
                <dt>Import provenance</dt>
                <dd>{formatImportProvenanceSummary(test.imported_from)}</dd>
              </div>
              {test.imported_from.imported_by && (
                <div>
                  <dt>Imported by</dt>
                  <dd>{test.imported_from.imported_by}</dd>
                </div>
              )}
            </>
          )}
        </dl>
      </div>

      <div className="settings-companion-card" data-testid="results-details-assessment">
        <div className="settings-companion-card-heading">
          <h3 className="settings-companion-eyebrow">Run assessment &amp; archive</h3>
        </div>
        {test.archive ? (
          <ResultHeadline key={test.id} testId={test.id} />
        ) : (
          <p className="settings-help-copy">Archive unavailable for this run.</p>
        )}
        <dl className="settings-help-kv">
          <div>
            <dt>Archive rows</dt>
            <dd>
              {test.archive
                ? `${(test.archive.transaction_count ?? 0).toLocaleString()} rows${typeof test.archive.resource_sample_count === 'number' || typeof test.archive.interval_summary_count === 'number' ? ` (${(test.archive.resource_sample_count ?? 0).toLocaleString()} resource, ${(test.archive.interval_summary_count ?? 0).toLocaleString()} interval)` : ''}`
                : 'Unavailable'}
            </dd>
          </div>
          {test.archive?.completed_at && <div><dt>Archive completed</dt><dd>{formatDateTime(test.archive.completed_at)}</dd></div>}
          {test.baseline_pinned && <div><dt>Pinned on</dt><dd>{formatBaselinePin(test.baseline_pinned_at)}</dd></div>}
          {test.archive_recovery?.state && <div><dt>Archive recovery</dt><dd>{test.archive_recovery.state}</dd></div>}
          {test.archive_failure?.reason && <div><dt>Archive warning</dt><dd>{test.archive_failure.reason}</dd></div>}
        </dl>
      </div>

      <div className="settings-companion-card">
        <div className="settings-companion-card-heading">
          <h3 className="settings-companion-eyebrow">Workload &amp; script groups ({(test.groups || []).length})</h3>
        </div>
        <dl className="settings-help-kv">
          <div><dt>Peak VUsers</dt><dd>{test.total_vusers}</dd></div>
          <div><dt>Configured duration</dt><dd>{test.duration || 'Not set'}</dd></div>
          <div><dt>Elapsed</dt><dd>{row.duration || 'Unavailable'}</dd></div>
          {test.scenario_mode && <div><dt>Execution mode</dt><dd>{test.scenario_mode}</dd></div>}
          {pauseSeconds > 0 && <div><dt>Paused duration</dt><dd>{formatElapsedSeconds(pauseSeconds)}</dd></div>}
        </dl>
        {(test.groups || []).length > 0 && (
          <ul className="workspace-details-list">
            {(test.groups || []).map((group, idx) => {
              const title = group.name || group.script_name || group.script_id || `Group ${idx + 1}`
              return (
                <li key={`${group.name}-${idx}`} className="workspace-details-list-item">
                  <div className="workspace-details-list-main">
                    <strong>{title}</strong>
                    <span>
                      {[group.script_name && group.script_name !== title ? group.script_name : '', `${group.vusers} VUsers`, group.protocol || ''].filter(Boolean).join(' · ')}
                    </span>
                  </div>
                </li>
              )
            })}
          </ul>
        )}
        {(test.generator_shards || []).length > 0 && (
          <div className="settings-help-subsection">
            <span className="settings-companion-eyebrow">Generator shards ({test.generator_shards!.length})</span>
            <ul className="workspace-details-list">
              {test.generator_shards!.map((shard, idx) => (
                <li key={`${shard.target}-${shard.group}-${idx}`} className="workspace-details-list-item">
                  <div className="workspace-details-list-main">
                    <strong>{shard.target}</strong>
                    <span>
                      {[shard.group, `${shard.vusers} VUsers`, shard.shard_strategy || ''].filter(Boolean).join(' · ')}
                    </span>
                  </div>
                </li>
              ))}
            </ul>
          </div>
        )}
      </div>

      <div className="settings-companion-card">
        <div className="settings-companion-card-heading">
          <h3 className="settings-companion-eyebrow">Timeline &amp; activity</h3>
        </div>
        <dl className="settings-help-kv">
          <div><dt>Started</dt><dd>{formatDateTime(test.start_time || test.started_at || test.created_at)}</dd></div>
          {test.ended_at && <div><dt>Ended</dt><dd>{formatDateTime(test.ended_at)}</dd></div>}
          <div>
            <dt>Created by</dt>
            <dd>
              <ActorAttributionValue
                actor={resolveCreatorAttribution(test.activity, {
                  subject: test.created_by_subject,
                  displayName: test.created_by_display_name,
                  createdAt: test.created_at,
                })}
                fallbackDate={test.created_at}
                emptyLabel="System"
                emptyActorWithDateLabel="System"
              />
            </dd>
          </div>
          {(test.started_by_display_name || test.started_by_subject || test.start_time || test.started_at) && (
            <div>
              <dt>Run by</dt>
              <dd>
                <ActorAttributionValue
                  actor={resolveStartedByAttribution(test) || resolveRunByAttribution(test)}
                  fallbackDate={test.start_time || test.started_at}
                  emptyLabel="System"
                  emptyActorWithDateLabel="System"
                />
              </dd>
            </div>
          )}
          {(test.stopped_by_display_name || test.stopped_by_subject) && (
            <div>
              <dt>Stopped by</dt>
              <dd>
                <ActorAttributionValue actor={resolveStoppedByAttribution(test)} fallbackDate={test.ended_at} />
              </dd>
            </div>
          )}
          {lastEditedBy && (
            <div>
              <dt>Last edited by</dt>
              <dd>
                <ActorAttributionValue actor={lastEditedBy} />
              </dd>
            </div>
          )}
        </dl>
        <ObjectHistory
          key={test.id}
          compact
          projectId={test.project_id}
          resourceType="test"
          resourceId={test.id}
          activity={test.activity}
        />
      </div>
    </>
  )
}
