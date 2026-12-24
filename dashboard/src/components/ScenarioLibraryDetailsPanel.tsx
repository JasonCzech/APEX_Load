import type { ReactNode } from 'react'
import type { StoredScenario } from '../types'
import { LibraryCatalogItem } from '../types/library'
import { formatBrowserRuntimeSummary } from './browserRuntimeSummary'
import { deviceCountText } from './deviceGroupModel'
import { assignmentSummary } from './libraryAssignmentModel'
import { formatLibraryDateTime, shortLibraryHash } from './libraryFederationUtils'
import ObjectArchiveControls from './ObjectArchiveControls'
import ObjectHistory from './ObjectHistory'
import ActorAttributionValue from './ActorAttributionValue'
import { type ActorAttribution, resolveCreatorAttribution, resolveLastEditorAttribution } from './objectAttribution'
import ReferenceKeyBadge from './ReferenceKeyBadge'
import { runtimeBrowserSettings } from './runtimeSettingsModel'
import { hostTargets, peakVUsers, resultCount } from './scenarioRowModels'
import { formatDateTime } from '../utils/dateTime'
import BadgeIcon from './ux/BadgeIcon'
import { preserveWorkspaceScopeHref } from '../workspaceScopeHref'

interface Props {
  scenario: StoredScenario | null
  /** The scenario with its device groups sized by their lists (storedScenarioAsRun), for display only. */
  sizedScenario?: StoredScenario
  remoteItem?: LibraryCatalogItem | null
  duplicateName?: boolean
  shapeName?: string
  scriptNamesById?: Map<string, string>
  scriptReadinessById?: Map<string, { blocked?: boolean; summary?: string }>
  canManageTests: boolean
  openingScenarioId: string
  deletingScenarioIds: Set<string>
  assigningScenarioIds: Set<string>
  syncStatus?: string
  conflict?: boolean
  hostItem?: LibraryCatalogItem
  federationActionBlocked?: boolean
  federationActionBlockedReason?: string
  remoteItemHref?: string
  latestRunActor?: ActorAttribution | null
  runsContent?: ReactNode
  onNewRun?: (id: string) => void
  onEdit: (scenario: StoredScenario, step?: 'run' | 'data') => void
  onInspect: (scenario: StoredScenario) => void
  onDuplicate: (scenario: StoredScenario) => void
  onAddToPlan: (scenarioId: string) => void
  onChangeAssignment: (scenario: StoredScenario) => void
  onArchiveChanged: () => void | Promise<void>
  onDelete: (scenario: StoredScenario) => void
  onPushScenario?: (scenario: StoredScenario) => void
  onCompareScenario?: (localId: string, hostItem: LibraryCatalogItem) => void
  onPullRemote?: (item: LibraryCatalogItem) => void
  onCloseDetails?: () => void
}

export default function ScenarioLibraryDetailsPanel({
  scenario,
  sizedScenario,
  remoteItem,
  duplicateName = false,
  shapeName,
  scriptNamesById,
  scriptReadinessById,
  canManageTests,
  openingScenarioId,
  deletingScenarioIds,
  assigningScenarioIds,
  syncStatus = 'local only',
  conflict = false,
  hostItem,
  federationActionBlocked = false,
  federationActionBlockedReason,
  remoteItemHref,
  latestRunActor = null,
  runsContent,
  onNewRun,
  onEdit,
  onInspect,
  onDuplicate,
  onAddToPlan,
  onChangeAssignment,
  onArchiveChanged,
  onDelete,
  onPushScenario,
  onCompareScenario,
  onPullRemote,
  onCloseDetails,
}: Props) {
  if (remoteItem) {
    const remoteSync = remoteItem.sync_status || 'host only'
    const remoteConflict = remoteSync === 'conflict'
    return (
      <div className="settings-companion-card">
        <div className="settings-companion-card-header">
          <div className="settings-companion-card-heading">
            <h3 className="settings-companion-eyebrow">Remote scenario</h3>
            <strong>{remoteItem.name || remoteItem.id}</strong>
          </div>
          <div className="settings-companion-badges">
            <span className="script-health-token">Remote</span>
          </div>
        </div>

        <dl className="settings-help-kv">
          <div><dt>Source project</dt><dd>{remoteItem.project_id || 'Unmapped'}</dd></div>
          <div><dt>Sync status</dt><dd>{remoteSync}</dd></div>
          <div><dt>Content hash</dt><dd>{shortLibraryHash(remoteItem.content_hash)}</dd></div>
          <div><dt>Dependencies</dt><dd>{remoteItem.dependencies?.length ? `${remoteItem.dependencies.length} referenced script${remoteItem.dependencies.length === 1 ? '' : 's'}` : 'None'}</dd></div>
          <div><dt>Updated</dt><dd>{formatLibraryDateTime(remoteItem.updated_at)}</dd></div>
        </dl>

        {canManageTests ? (
          <>
            <div className="settings-inline-actions">
              {onPullRemote && (
                <button
                  type="button"
                  className="btn btn-sm btn-primary"
                  disabled={federationActionBlocked || remoteConflict}
                  title={remoteConflict ? 'Compare this conflict before transferring.' : federationActionBlockedReason}
                  aria-describedby={remoteConflict || (federationActionBlocked && federationActionBlockedReason) ? `pull-blocked-${remoteItem.id}` : undefined}
                  onClick={() => onPullRemote(remoteItem)}
                >
                  Pull
                </button>
              )}
              {remoteItem.local_item_id && onCompareScenario && (
                <button type="button" className="btn btn-sm btn-secondary" onClick={() => onCompareScenario(remoteItem.local_item_id!, remoteItem)}>
                  Compare
                </button>
              )}
              {remoteItemHref && (
                <a className="btn btn-sm btn-ghost" href={remoteItemHref} target="_blank" rel="noreferrer">
                  Open in remote workspace
                </a>
              )}
            </div>
            {(remoteConflict || (federationActionBlocked && federationActionBlockedReason)) && (
              <p id={`pull-blocked-${remoteItem.id}`} className="settings-help-copy">
                {remoteConflict ? 'Compare this conflict before transferring.' : federationActionBlockedReason}
              </p>
            )}
          </>
        ) : (
          <p className="settings-help-copy">Read-only access: remote transfer actions require scenario management permission.</p>
        )}
      </div>
    )
  }

  if (!scenario) return null

  const busy = openingScenarioId === scenario.id || deletingScenarioIds.has(scenario.id) || assigningScenarioIds.has(scenario.id)
  const sized = sizedScenario ?? scenario
  const hosts = hostTargets(scenario)
  const browserSummary = formatBrowserRuntimeSummary(runtimeBrowserSettings(scenario.runtime_settings))
  const repairIssues = scenario.runtime_settings_issues ?? []
  const scriptsNeedReview = (scenario.scripts || []).some(group => scriptReadinessById?.get(group.script_id)?.blocked)
  const associatedReleases = Array.from(new Set((scenario.associated_releases || []).map(release => release.name))).join(', ')

  return (
    <>
      <div className="settings-companion-card">
        <div className="settings-companion-card-header">
          <div className="settings-companion-card-heading">
            <h3 className="settings-companion-eyebrow">Scenario details</h3>
            <strong>{scenario.name}</strong>
          </div>
          <div className="settings-companion-badges">
            {scenario.archived_at && <span className="script-health-token">Archived</span>}
            {duplicateName && (
              <span className="script-health-token warning" title="Another scenario in this project has the same name.">
                Duplicate name
              </span>
            )}
            {hosts && <span className="script-health-token" title={`Specific hosts: ${hosts}`}>Specific Hosts</span>}
            {browserSummary && <span className="script-health-token" title={`Browser: ${browserSummary}`}>Browser</span>}
            {repairIssues.length > 0 && (
              <span className="script-health-token warning" data-testid="scenario-details-runtime-issues">
                Runtime settings need repair
              </span>
            )}
            {scriptsNeedReview && (
              <span className="script-health-token danger">
                <BadgeIcon kind="ban" />
                Script review required
              </span>
            )}
          </div>
        </div>

        <div className="settings-inline-actions">
          {canManageTests ? (
            <>
              {onNewRun && (
                scenario.archived_at ? (
                  <button type="button" className="btn btn-sm btn-primary" disabled>
                    New run
                  </button>
                ) : (
                  <a
                    href={preserveWorkspaceScopeHref(`#/new-test?scenarioId=${encodeURIComponent(scenario.id)}`, typeof window !== 'undefined' ? window.location.hash : '')}
                    className="btn btn-sm btn-primary"
                    onClick={event => {
                      if (event.metaKey || event.ctrlKey || event.shiftKey || event.altKey || event.button !== 0) return
                      event.preventDefault()
                      onNewRun(scenario.id)
                    }}
                  >
                    New run
                  </a>
                )
              )}
              <button
                type="button"
                className="btn btn-sm btn-secondary"
                disabled={!!scenario.archived_at || busy}
                aria-label={openingScenarioId === scenario.id ? `Opening… (${scenario.name})` : `Edit ${scenario.name}`}
                onClick={() => onEdit(scenario)}
              >
                {openingScenarioId === scenario.id ? 'Opening…' : 'Edit'}
              </button>
              <button type="button" className="btn btn-sm btn-ghost" disabled={!!scenario.archived_at || busy} onClick={() => onEdit(scenario, 'run')}>
                Edit run settings
              </button>
              <button type="button" className="btn btn-sm btn-ghost" disabled={!!scenario.archived_at || busy} onClick={() => onEdit(scenario, 'data')}>
                Review data
              </button>
              <button type="button" className="btn btn-sm btn-ghost" disabled={!!scenario.archived_at || busy} onClick={() => onChangeAssignment(scenario)}>
                Change application/releases…
              </button>
              <button type="button" className="btn btn-sm btn-ghost" disabled={busy} onClick={() => onDuplicate(scenario)}>
                Duplicate
              </button>
              <button type="button" className="btn btn-sm btn-ghost" disabled={!!scenario.archived_at} onClick={() => onAddToPlan(scenario.id)}>
                Add to plan
              </button>
              <ObjectArchiveControls
                resourceType="scenario"
                resourceId={scenario.id}
                resourceName={scenario.name}
                archivedAt={scenario.archived_at}
                updatedAt={scenario.updated_at}
                canManage={canManageTests}
                onChanged={onArchiveChanged}
              />
              <button type="button" className="btn btn-sm btn-danger" disabled={busy} onClick={() => onDelete(scenario)}>
                {deletingScenarioIds.has(scenario.id) ? 'Deleting…' : 'Delete'}
              </button>
              {onPushScenario && (
                <button
                  type="button"
                  className="btn btn-sm btn-ghost"
                  disabled={federationActionBlocked || conflict}
                  title={conflict ? 'Compare this conflict before transferring.' : federationActionBlockedReason}
                  aria-describedby={conflict || (federationActionBlocked && federationActionBlockedReason) ? `push-blocked-${scenario.id}` : undefined}
                  onClick={() => onPushScenario(scenario)}
                >
                  Push
                </button>
              )}
              {hostItem?.local_item_id && onCompareScenario && (
                <button type="button" className="btn btn-sm btn-ghost" onClick={() => onCompareScenario(scenario.id, hostItem)}>
                  Compare
                </button>
              )}
              {onCloseDetails && (
                <button type="button" className="btn btn-sm btn-ghost" onClick={onCloseDetails}>
                  Close details
                </button>
              )}
            </>
          ) : (
            <>
              <button type="button" className="btn btn-sm btn-secondary" disabled={openingScenarioId === scenario.id} onClick={() => onInspect(scenario)}>
                {openingScenarioId === scenario.id ? 'Opening…' : 'Inspect'}
              </button>
              {onCloseDetails && (
                <button type="button" className="btn btn-sm btn-ghost" onClick={onCloseDetails}>
                  Close details
                </button>
              )}
            </>
          )}
        </div>
        {canManageTests && onPushScenario && (conflict || (federationActionBlocked && federationActionBlockedReason)) && (
          <p id={`push-blocked-${scenario.id}`} className="settings-help-copy">
            {conflict ? 'Compare this conflict before transferring.' : federationActionBlockedReason}
          </p>
        )}
      </div>

      <div className="settings-companion-card">
        <div className="settings-companion-card-heading">
          <h3 className="settings-companion-eyebrow">Workload &amp; placement</h3>
        </div>
        <dl className="settings-help-kv">
          <div>
            <dt>Reference key</dt>
            <dd>{scenario.ref_key ? <ReferenceKeyBadge value={scenario.ref_key} /> : 'Not assigned'}</dd>
          </div>
          <div><dt>Load model</dt><dd>{shapeName || 'Custom model'}</dd></div>
          <div><dt>Peak VUsers</dt><dd>{peakVUsers(sized)}</dd></div>
          <div><dt>Duration</dt><dd>{scenario.duration}{scenario.start_delay ? ` (delay ${scenario.start_delay})` : ''}</dd></div>
          {scenario.termination_mode && <div><dt>Termination</dt><dd>{scenario.termination_mode}</dd></div>}
          <div><dt>Assignment</dt><dd>{assignmentSummary(scenario.library_assignment)}</dd></div>
          <div><dt>Generator placement</dt><dd>{hosts || 'Automatic'}</dd></div>
          {browserSummary && <div><dt>Browser</dt><dd>{browserSummary}</dd></div>}
          <div><dt>Run releases</dt><dd>{associatedReleases || 'None'}</dd></div>
          <div><dt>Results count</dt><dd>{resultCount(scenario)}</dd></div>
          <div><dt>Created by</dt><dd><ActorAttributionValue actor={resolveCreatorAttribution(scenario.activity, { createdAt: scenario.created_at })} fallbackDate={scenario.created_at} /></dd></div>
          <div><dt>Last edited by</dt><dd><ActorAttributionValue actor={resolveLastEditorAttribution(scenario.activity, scenario.updated_at)} fallbackDate={scenario.updated_at} emptyLabel="No edits recorded" /></dd></div>
          {(scenario.last_run_at || latestRunActor) && (
            <div>
              <dt>Last run</dt>
              <dd>
                {latestRunActor?.subject || latestRunActor?.displayName ? (
                  <ActorAttributionValue actor={latestRunActor} fallbackDate={scenario.last_run_at} />
                ) : (
                  formatDateTime(scenario.last_run_at)
                )}
              </dd>
            </div>
          )}
          <div><dt>Sync status</dt><dd>{syncStatus}</dd></div>
        </dl>
      </div>

      <div className="settings-companion-card">
        <div className="settings-companion-card-heading">
          <h3 className="settings-companion-eyebrow">Script groups ({(scenario.scripts || []).length})</h3>
        </div>
        {(scenario.scripts || []).length === 0 ? (
          <p className="settings-help-copy">No script groups attached.</p>
        ) : (
          <ul className="workspace-details-list">
            {(sized.scripts || []).map((group, idx) => {
              const scriptTitle = group.script_name || scriptNamesById?.get(group.script_id) || group.name || group.script_id
              const blocked = scriptReadinessById?.get(group.script_id)?.blocked
              return (
                <li key={`${group.script_id}-${idx}`} className="workspace-details-list-item">
                  <div className="workspace-details-list-main">
                    {group.script_id ? (
                      <a href={preserveWorkspaceScopeHref(`#/scripts?mode=edit&scriptId=${encodeURIComponent(group.script_id)}`, typeof window !== 'undefined' ? window.location.hash : '')}>
                        <strong>{scriptTitle}</strong>
                      </a>
                    ) : (
                      <strong>{scriptTitle}</strong>
                    )}
                    <span>
                      {[group.name && group.name !== scriptTitle ? group.name : '', group.device_count ? deviceCountText(group.device_count) : `${group.vusers} VUsers`, group.protocol || '', group.role === 'observer' ? 'observer' : ''].filter(Boolean).join(' · ')}
                    </span>
                  </div>
                  {blocked && <span className="script-health-token danger">Needs review</span>}
                </li>
              )
            })}
          </ul>
        )}
      </div>

      {runsContent && (
        <div className="settings-companion-card">
          {runsContent}
        </div>
      )}

      <div className="settings-companion-card">
        <ObjectHistory key={scenario.id} projectId={scenario.project_id} resourceType="scenario" resourceId={scenario.id} activity={scenario.activity} compact />
      </div>
    </>
  )
}
