import { lazy, Suspense, useState } from 'react'
import type { StoredScript, TestSummary } from '../types'
import { LibraryCatalogItem } from '../types/library'
import { type ScriptSecretStatus } from '../types/secrets'
import type { IssueDetail } from './IssueDetailsDialog'
import LazyLoadBoundary from './LazyLoadBoundary'
import { assignmentSummary } from './libraryAssignmentModel'
import { HealthCountBadge, ScriptHealthBadge, type SecretState } from './LibraryRowBadges'
import ActorAttributionValue from './ActorAttributionValue'
import ObjectArchiveControls from './ObjectArchiveControls'
import ObjectHistory from './ObjectHistory'
import {
  formatRailActorText,
  resolveCreatorAttribution,
  resolveLastEditorAttribution,
  resolveRunByAttribution,
} from './objectAttribution'
import { formatDateTime } from '../utils/dateTime'
import { formatLibraryDateTime, shortLibraryHash } from './libraryFederationUtils'
import { prioritizeHealthInputs } from './authoringHealthInputs'
import { preserveWorkspaceScopeHref } from './helpRouteKey'
import ReferenceKeyBadge from './ReferenceKeyBadge'
import { isAddressableScriptId } from './scriptIdentity'
import {
  authoringHealthSummary,
  buildMissingSecretIssuePayload,
  buildWarningIssuePayload,
  formatScriptDate,
  githubStatusClass,
  githubStatusLabel,
  remoteItemMetadata,
  resolveScriptBlockerIssues,
} from './scriptLibraryModels'
import { scriptContainsSecretReferences } from './scriptSecretReferenceModel'
import { secretBindingDisplayNames, secretDisplayName } from './secretBindingUtils'
import StatusBadge from './StatusBadge'
import { resolveTestStatus } from '../utils/testStatusUtils'
import type { ScriptLibraryFederation, ScriptLibraryGitHub } from './ScriptsLibraryTable'
import type { ScriptValidationResponse } from '../types/scripts'

const IssueDetailsDialog = lazy(() => import('./IssueDetailsDialog'))

interface Props {
  script: StoredScript | null
  remoteItem?: LibraryCatalogItem | null
  folderPathById: Record<string, string>
  duplicateName?: boolean
  canManageScripts: boolean
  movingScriptIds: Set<string>
  deletingScriptIds: Set<string>
  secretStatus?: ScriptSecretStatus
  secretStatusState?: 'loading' | 'ready' | 'error'
  github?: ScriptLibraryGitHub
  federation?: ScriptLibraryFederation
  currentHash?: string
  scriptRuns?: TestSummary[]
  loadingRuns?: boolean
  runsError?: string
  onRetryRuns?: (script: StoredScript) => void
  onSelectRun?: (runId: string) => void
  onEdit: (id: string) => void
  onMove?: (script: StoredScript) => void
  onChangeAssignment?: (script: StoredScript) => void
  onConfigureSecrets?: (script: StoredScript) => void
  onRetrySecretStatus?: (script: StoredScript) => void
  onArchiveChanged?: () => void | Promise<void>
  onDelete: (id: string) => void
  onValidateScriptDetails?: (id: string) => Promise<ScriptValidationResponse>
}

export default function ScriptLibraryDetailsPanel({
  script,
  remoteItem,
  folderPathById,
  duplicateName = false,
  canManageScripts,
  movingScriptIds,
  deletingScriptIds,
  secretStatus,
  secretStatusState,
  github,
  federation,
  currentHash = '',
  scriptRuns = [],
  loadingRuns = false,
  runsError = '',
  onRetryRuns,
  onSelectRun,
  onEdit,
  onMove,
  onChangeAssignment,
  onConfigureSecrets,
  onRetrySecretStatus,
  onArchiveChanged,
  onDelete,
  onValidateScriptDetails,
}: Props) {
  const [issueDialog, setIssueDialog] = useState<{ title: string; issues: IssueDetail[] } | null>(null)
  if (remoteItem) {
    const syncStatus = remoteItem.sync_status || 'host only'
    const conflict = syncStatus === 'conflict'
    const href = federation?.remoteItemHref(remoteItem)
    const meta = remoteItemMetadata(remoteItem)
    return (
      <>
        <div className="settings-companion-card">
          <div className="settings-companion-card-header">
            <div className="settings-companion-card-heading">
              <h3 className="settings-companion-eyebrow">Remote script</h3>
              <strong>{remoteItem.name || remoteItem.id}</strong>
            </div>
            <div className="settings-companion-badges">
              <span className="script-health-token">Remote</span>
              {remoteItem.protocol && <span className="protocol-badge">{remoteItem.protocol}</span>}
              {remoteItem.version && <span className="script-health-token script-version-token">v{remoteItem.version}</span>}
              {remoteItem.has_archive && <span className="script-health-token healthy">Archive</span>}
            </div>
          </div>

          <dl className="settings-help-kv">
            <div><dt>Source project</dt><dd>{remoteItem.project_id || 'Unmapped'}</dd></div>
            <div><dt>Sync status</dt><dd>{syncStatus}</dd></div>
            <div><dt>Content hash</dt><dd>{shortLibraryHash(remoteItem.content_hash)}</dd></div>
            <div><dt>Updated</dt><dd>{formatLibraryDateTime(remoteItem.updated_at)}</dd></div>
            {meta.length > 0 && <div><dt>Summary</dt><dd>{meta.join(' · ')}</dd></div>}
          </dl>

          {canManageScripts && federation ? (
            <>
              <div className="settings-inline-actions">
                <button
                  type="button"
                  className="btn btn-sm btn-primary"
                  onClick={() => federation.onPullRemote(remoteItem)}
                  disabled={federation.actionBlocked || conflict}
                  title={conflict ? 'Compare this conflict before transferring.' : federation.actionBlockedReason}
                  aria-describedby={conflict || (federation.actionBlocked && federation.actionBlockedReason) ? `pull-blocked-${remoteItem.id}` : undefined}
                >
                  Pull
                </button>
                {remoteItem.local_item_id && (
                  <button type="button" className="btn btn-sm btn-secondary" onClick={() => federation.onCompare(remoteItem.local_item_id!, remoteItem)}>
                    Compare
                  </button>
                )}
                {href && (
                  <a className="btn btn-sm btn-ghost" href={href} target="_blank" rel="noreferrer">
                    Open in remote workspace
                  </a>
                )}
              </div>
              {(conflict || (federation.actionBlocked && federation.actionBlockedReason)) && (
                <p id={`pull-blocked-${remoteItem.id}`} className="settings-help-copy">
                  {conflict ? 'Compare this conflict before transferring.' : federation.actionBlockedReason}
                </p>
              )}
            </>
          ) : (
            <p className="settings-help-copy">Read-only access: remote transfer actions require script management permission.</p>
          )}
        </div>
      </>
    )
  }

  if (!script) return null

  const scriptId = script.id || ''
  const scriptAddressable = isAddressableScriptId(script.id)
  const busy = scriptAddressable && (movingScriptIds.has(scriptId) || deletingScriptIds.has(scriptId))
  const healthSummary = authoringHealthSummary(script)
  const prioritizedInputs = prioritizeHealthInputs(script.authoring_health?.inputs || [])
  const missingSecrets = secretStatus?.missing || []
  const secretLabels = secretBindingDisplayNames([...(secretStatus?.required || []), ...missingSecrets], script.script)
  const requiresSecrets = (secretStatus?.required.length || 0) > 0 || scriptContainsSecretReferences(script)
  const secretStatusUnknown = !scriptAddressable || (requiresSecrets && secretStatusState !== undefined && secretStatusState !== 'ready')
  const secretBadgeState: SecretState = !scriptAddressable
    ? 'unaddressable'
    : !secretStatusUnknown
      ? 'ready'
      : secretStatusState === 'loading'
        ? 'loading'
        : 'error'
  const configureSecretsAvailable = scriptAddressable && Boolean(onConfigureSecrets) && requiresSecrets
  const hostItem = scriptAddressable ? federation?.hostItemForLocal(scriptId) : undefined
  const syncStatus = scriptAddressable ? federation?.syncStatusForLocal(scriptId) || 'local only' : 'unavailable'
  const conflict = syncStatus === 'conflict'
  const ghStatus = scriptAddressable ? github?.statusByScript?.[scriptId] : undefined
  const ghLabel = githubStatusLabel(ghStatus)
  const folderLabel = script.folder_id ? folderPathById[script.folder_id] || script.folder_id : 'Unfiled'
  const associatedReleases = (script.associated_releases || []).map(release => release.name).join(', ')
  const runReleases = (script.scenario_run_releases || []).map(release => release.name).join(', ')
  const scenarioRefs = script.associated_scenarios || []
  const creator = resolveCreatorAttribution(script.activity, { createdAt: script.created_at })
  const lastEditor = resolveLastEditorAttribution(script.activity, script.script?.updated_at)
  const latestRunActor = scriptRuns.length > 0 ? resolveRunByAttribution(scriptRuns[0]) : null
  const scenarioHref = (scenarioId: string) => {
    const base = `#/tests?view=builder&scenarioId=${encodeURIComponent(scenarioId)}`
    return currentHash ? preserveWorkspaceScopeHref(base, currentHash) : base
  }
  const runHref = (run: TestSummary) => {
    const status = resolveTestStatus(run)
    const isTerminal = status === 'COMPLETE' || status === 'FAILED' || status === 'STOPPED' || status === 'ERROR' || status === 'COMPLETED' || status === 'ABORTED' || status === 'CANCELLED'
    const base = isTerminal ? `#/report/${encodeURIComponent(run.id)}` : `#/test/${encodeURIComponent(run.id)}`
    return currentHash ? preserveWorkspaceScopeHref(base, currentHash) : base
  }

  return (
    <>
      <div className="settings-companion-card">
        <div className="settings-companion-card-header">
          <div className="settings-companion-card-heading">
            <h3 className="settings-companion-eyebrow">Script details</h3>
            <strong>{script.name}</strong>
          </div>
          <div className="settings-companion-badges">
            <span className="protocol-badge">{script.protocol}</span>
            <span className="script-health-token script-version-token">v{script.version || '—'}</span>
            {script.archived_at && <span className="script-health-token">Archived</span>}
            {duplicateName && (
              <span className="script-health-token warning" title="Another script in this folder has the same name.">
                Duplicate name
              </span>
            )}
            {ghLabel && (
              <span className={`script-health-token ${githubStatusClass(ghStatus)}`} title={ghStatus?.html_url}>
                {ghLabel}
              </span>
            )}
          </div>
        </div>

        {!scriptAddressable && (
          <p className="settings-help-copy">
            This legacy script has no addressable ID and must be repaired before it can be opened, moved, or checked for secrets.
          </p>
        )}

        {scriptAddressable && canManageScripts && (
          <div className="settings-inline-actions">
            <button type="button" className="btn btn-sm btn-primary" disabled={busy} onClick={() => onEdit(scriptId)}>
              {script.archived_at ? 'View' : 'Edit'}
            </button>
            {!script.archived_at && onMove && (
              <button type="button" className="btn btn-sm btn-secondary" disabled={busy} onClick={() => onMove(script)}>
                Move to folder…
              </button>
            )}
            {!script.archived_at && onChangeAssignment && (
              <button type="button" className="btn btn-sm btn-secondary" disabled={busy} onClick={() => onChangeAssignment(script)}>
                Change application/releases…
              </button>
            )}
            {!script.archived_at && configureSecretsAvailable && (
              <button type="button" className="btn btn-sm btn-secondary" onClick={() => onConfigureSecrets?.(script)}>
                Configure secrets
              </button>
            )}
            {github?.enabled && (
              <button type="button" className="btn btn-sm btn-secondary" disabled={busy} onClick={() => github.onPush(script)}>
                GitHub
              </button>
            )}
            <ObjectArchiveControls
              resourceType="script"
              resourceId={scriptId}
              resourceName={script.name}
              archivedAt={script.archived_at}
              updatedAt={script.script?.updated_at}
              canManage={canManageScripts}
              onChanged={onArchiveChanged || (() => undefined)}
            />
            <button type="button" className="btn btn-sm btn-danger" disabled={busy} onClick={() => onDelete(scriptId)}>
              {deletingScriptIds.has(scriptId) ? 'Deleting…' : 'Delete'}
            </button>
          </div>
        )}

        {scriptAddressable && canManageScripts && federation && (
          <>
            <div className="settings-inline-actions">
              <button
                type="button"
                className="btn btn-sm btn-secondary"
                onClick={() => federation.onPushScript(script)}
                disabled={federation.actionBlocked || conflict}
                title={conflict ? 'Compare this conflict before transferring.' : federation.actionBlockedReason}
                aria-describedby={conflict || (federation.actionBlocked && federation.actionBlockedReason) ? `push-blocked-${scriptId}` : undefined}
              >
                Push
              </button>
              {hostItem?.local_item_id && (
                <button type="button" className="btn btn-sm btn-ghost" onClick={() => federation.onCompare(scriptId, hostItem)}>
                  Compare
                </button>
              )}
            </div>
            {(conflict || (federation.actionBlocked && federation.actionBlockedReason)) && (
              <p id={`push-blocked-${scriptId}`} className="settings-help-copy">
                {conflict ? 'Compare this conflict before transferring.' : federation.actionBlockedReason}
              </p>
            )}
          </>
        )}
      </div>

      <div className="settings-companion-card">
        <div className="settings-companion-card-heading">
          <h3 className="settings-companion-eyebrow">Identity &amp; organization</h3>
        </div>
        <dl className="settings-help-kv">
          <div>
            <dt>Reference key</dt>
            <dd>{script.ref_key ? <ReferenceKeyBadge value={script.ref_key} /> : 'Not assigned'}</dd>
          </div>
          <div><dt>Folder</dt><dd>{folderLabel}</dd></div>
          <div><dt>Assignment</dt><dd>{assignmentSummary(script.library_assignment)}</dd></div>
          <div><dt>Associated releases</dt><dd>{associatedReleases || 'None'}</dd></div>
          <div><dt>Scenario run releases</dt><dd>{runReleases || 'None'}</dd></div>
          <div><dt>Created by</dt><dd><ActorAttributionValue actor={creator} fallbackDate={script.created_at} /></dd></div>
          <div><dt>Last edited by</dt><dd><ActorAttributionValue actor={lastEditor} fallbackDate={script.script?.updated_at} emptyLabel="No edits recorded" /></dd></div>
          <div>
            <dt>Last run</dt>
            <dd>
              {latestRunActor?.subject || latestRunActor?.displayName ? (
                <ActorAttributionValue actor={latestRunActor} fallbackDate={script.last_run_at} />
              ) : (
                formatScriptDate(script.last_run_at)
              )}
            </dd>
          </div>
          {federation && <div><dt>Sync status</dt><dd>{syncStatus}</dd></div>}
        </dl>
      </div>

      <div className="settings-companion-card">
        <div className="settings-companion-card-header">
          <div className="settings-companion-card-heading">
            <h3 className="settings-companion-eyebrow">Authoring health &amp; secrets</h3>
          </div>
          <div className="script-health-badges">
            <ScriptHealthBadge
              name={script.name}
              health={script.authoring_health}
              inputs={prioritizedInputs}
              secretState={secretBadgeState}
              missingSecrets={missingSecrets.map(name => secretDisplayName(secretLabels, name))}
              onConfigureSecrets={configureSecretsAvailable ? () => onConfigureSecrets?.(script) : undefined}
              onRetrySecretCheck={onRetrySecretStatus && scriptAddressable ? () => onRetrySecretStatus(script) : undefined}
            />
            {!secretStatusUnknown && healthSummary.blockers > 0 && (
              <HealthCountBadge
                tone="danger"
                icon="cross"
                count={healthSummary.blockers}
                label={`View ${healthSummary.blockers} blocker ${healthSummary.blockers === 1 ? 'detail' : 'details'} for ${script.name}`}
                onOpen={() => {
                  void resolveScriptBlockerIssues(script, onValidateScriptDetails, setIssueDialog)
                }}
              />
            )}
            {!secretStatusUnknown && healthSummary.warnings > 0 && (
              <HealthCountBadge
                tone="warning"
                icon="alert"
                count={healthSummary.warnings}
                label={`View ${healthSummary.warnings} warning ${healthSummary.warnings === 1 ? 'detail' : 'details'} for ${script.name}`}
                onOpen={() => setIssueDialog(buildWarningIssuePayload(script))}
              />
            )}
            {missingSecrets.length > 0 && (
              <HealthCountBadge
                tone="warning"
                icon="key"
                count={missingSecrets.length}
                label={`View ${missingSecrets.length} missing secret ${missingSecrets.length === 1 ? 'detail' : 'details'} for ${script.name}`}
                onOpen={() => {
                  if (onConfigureSecrets) {
                    onConfigureSecrets(script)
                    return
                  }
                  setIssueDialog(buildMissingSecretIssuePayload(script, missingSecrets, secretLabels))
                }}
              />
            )}
          </div>
        </div>

        {script.authoring_health?.inputs?.length ? (
          <div className="script-health-detail">
            <span className="results-compare-label">Authoring health inputs</span>
            <div className="archive-report-badges">
              {healthSummary.detailInputs.map(input => (
                <span key={`${input.key}-${input.status}`} className={`archive-chip ${input.status === 'blocker' ? 'danger' : ''}`}>
                  {input.key.replace(/_/g, ' ')} · {input.status}{input.count !== undefined ? ` · ${input.count}` : ''}
                </span>
              ))}
            </div>
            {healthSummary.summaryInput?.summary && <div className="cell-muted">{healthSummary.summaryInput.summary}</div>}
          </div>
        ) : null}

        {missingSecrets.length > 0 && (
          <div className="script-health-detail">
            <span className="results-compare-label">Missing project secrets</span>
            <div className="archive-report-badges">
              {missingSecrets.map(name => {
                const label = secretDisplayName(secretLabels, name)
                return <span key={name} className="archive-chip danger" title={label === name ? undefined : name}>{label}</span>
              })}
            </div>
            {onConfigureSecrets && (
              <button className="btn btn-secondary btn-sm" type="button" onClick={() => onConfigureSecrets(script)}>
                Configure secrets
              </button>
            )}
          </div>
        )}

        {secretStatusUnknown && (
          <div className="script-health-detail" role="status">
            <span className="results-compare-label">
              {secretStatusState === 'loading' ? 'Checking project secrets' : 'Project secret status unavailable'}
            </span>
            <div className="cell-muted">
              {secretStatusState === 'loading'
                ? 'Credential configuration is still being checked. This script is not considered ready until the check completes.'
                : 'Credential configuration could not be verified. Retry the check or open Shared assets → Secrets to configure values.'}
            </div>
            <div className="settings-inline-actions">
              {onConfigureSecrets && (
                <button className="btn btn-secondary btn-sm" type="button" onClick={() => onConfigureSecrets(script)}>
                  Configure secrets
                </button>
              )}
              {secretStatusState === 'error' && onRetrySecretStatus && (
                <button className="btn btn-secondary btn-sm" type="button" onClick={() => onRetrySecretStatus(script)}>
                  Retry secret check
                </button>
              )}
            </div>
          </div>
        )}
      </div>

      <div className="settings-companion-card">
        <div className="settings-companion-card-heading">
          <h3 className="settings-companion-eyebrow">Linked scenarios &amp; recent runs</h3>
        </div>
        {scenarioRefs.length > 0 ? (
          <div className="settings-companion-links">
            {scenarioRefs.map(sc => (
              <a key={sc.id} className="related-link" href={scenarioHref(sc.id)}>
                {sc.name || sc.id}
              </a>
            ))}
          </div>
        ) : (
          <p className="settings-help-copy">
            {(script.scenario_count || 0) > 0
              ? `Referenced by ${script.scenario_count} scenario${script.scenario_count === 1 ? '' : 's'}.`
              : 'Not linked to any saved scenario yet.'}
          </p>
        )}

        {scriptAddressable && (
          <div className="settings-help-subsection">
            <h4>Linked scenario runs {loadingRuns ? '(loading…)' : `(${scriptRuns.length})`}</h4>
            {runsError ? (
              <div className="script-health-detail" role="alert">
                <span className="results-compare-label">Linked runs unavailable</span>
                <div className="cell-muted">{runsError}</div>
                {onRetryRuns && (
                  <button className="btn btn-secondary btn-sm" type="button" onClick={() => onRetryRuns(script)}>
                    Retry
                  </button>
                )}
              </div>
            ) : loadingRuns ? (
              <p className="cell-muted" role="status">Loading linked scenario runs…</p>
            ) : scriptRuns.length === 0 ? (
              <p className="cell-muted">No linked scenario runs for this script yet.</p>
            ) : (
              <ul className="workspace-details-list">
                {scriptRuns.slice(0, 10).map(run => {
                  const runBy = resolveRunByAttribution(run)
                  const runByLabel = runBy?.subject || runBy?.displayName ? `Run by ${formatRailActorText(runBy)}` : ''
                  return (
                    <li key={run.id} className="workspace-details-list-item">
                      <div className="workspace-details-list-main">
                        {onSelectRun ? (
                          <a
                            href={runHref(run)}
                            className="script-run-link"
                            onClick={event => {
                              if (event.metaKey || event.ctrlKey || event.shiftKey || event.altKey || event.button !== 0) return
                              event.preventDefault()
                              onSelectRun(run.id)
                            }}
                          >
                            {run.name}
                          </a>
                        ) : (
                          <strong>{run.name}</strong>
                        )}
                        <span>
                          {[run.ref_key, runByLabel, formatDateTime(run.start_time || run.created_at), run.duration].filter(Boolean).join(' · ')}
                        </span>
                      </div>
                      <StatusBadge status={run.status} stoppedByOperator={Boolean(run.stopped_by_subject)} />
                    </li>
                  )
                })}
              </ul>
            )}
          </div>
        )}
      </div>

      {scriptAddressable && (
        <div className="settings-companion-card">
          <ObjectHistory key={scriptId} projectId={script.project_id} resourceType="script" resourceId={scriptId} activity={script.activity} compact />
        </div>
      )}

      {issueDialog && (
        <LazyLoadBoundary dialog title="The script issue details dialog could not be loaded." onDismiss={() => setIssueDialog(null)}>
          <Suspense fallback={null}>
            <IssueDetailsDialog
              title={issueDialog.title}
              issues={issueDialog.issues}
              onClose={() => setIssueDialog(null)}
            />
          </Suspense>
        </LazyLoadBoundary>
      )}
    </>
  )
}
