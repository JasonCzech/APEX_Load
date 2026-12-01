import { useEffect, useState, type ReactNode } from 'react'
import { countLabel as plural } from '../utils/numberFormat'
import { testOutcomeStatus } from '../utils/testStatusUtils'
import { formatDateTime } from '../utils/dateTime'
import type { Project, StoredScenario, TestSummary } from '../types'
import ReferenceKeyBadge from './ReferenceKeyBadge'
import ActorAttributionValue from './ActorAttributionValue'
import { formatRailActorText, resolveRunByAttribution } from './objectAttribution'
import { preserveWorkspaceScopeHref } from '../workspaceScopeHref'
import { repositoryDataPoolHref } from './repositoryAssetNavigation'
import { formatCatalogStatus, repositoryKindLabel, type RepositoryAssetRow, type RepositoryStructureSelection } from './repositoryCatalogUtils'
import { settingsHref } from './settingsNavigation'

interface Props {
  row: RepositoryAssetRow | null
  structureSelection: RepositoryStructureSelection | null
  domainName?: string
  activeProjectId?: string
  repositoryOrigin: string
  statusBadge?: ReactNode
  inspectedScenario?: StoredScenario
  relatedScenarios: StoredScenario[]
  relatedRuns: TestSummary[]
  canArchive: boolean
  canDelete: boolean
  canOpenSettings: boolean
  busy: boolean
  onOpenScript?: (scriptId: string, projectId: string) => void
  onOpenTest?: (testId: string, projectId: string) => void
  onOpenCommandCenter?: (testId: string, projectId: string) => void
  onCreateTestFromScenario?: (scenarioId: string, projectId: string) => void
  onOpenStructure: (projectId: string) => void
  onJumpToScenario: (scenario: StoredScenario) => void
  onSelectProjectStructure?: (project: Project) => void
  onSetActiveProject?: (project: Project) => void
  onFilterToProject?: (projectId: string) => void
  onArchiveRow?: (row: RepositoryAssetRow) => void
  onDeleteRow?: (row: RepositoryAssetRow) => void
}

const READINESS_NOTE = 'Validation, debug and approval evidence must be checked before execution.'

export default function RepositoryDetailsPanel({
  row,
  structureSelection,
  domainName = 'Default',
  activeProjectId,
  repositoryOrigin,
  statusBadge,
  inspectedScenario,
  relatedScenarios,
  relatedRuns,
  canArchive,
  canDelete,
  canOpenSettings,
  busy,
  onOpenScript,
  onOpenTest,
  onOpenCommandCenter,
  onCreateTestFromScenario,
  onOpenStructure,
  onJumpToScenario,
  onSelectProjectStructure,
  onSetActiveProject,
  onFilterToProject,
  onArchiveRow,
  onDeleteRow,
}: Props) {
  const [copiedId, setCopiedId] = useState('')
  const currentId = row?.id || (structureSelection?.kind === 'project' ? structureSelection.project.id : structureSelection?.categoryId) || ''

  useEffect(() => {
    setCopiedId('')
  }, [currentId])

  const copyId = async (value: string) => {
    if (!value) return
    try {
      await navigator.clipboard?.writeText(value)
      setCopiedId(value)
    } catch {
      setCopiedId('')
    }
  }

  if (structureSelection) {
    if (structureSelection.kind === 'category') {
      return (
        <>
          <div className="settings-companion-card" data-testid="repository-structure-details">
            <div className="settings-companion-card-header">
              <div className="settings-companion-card-heading">
                <h3 className="settings-companion-eyebrow">Category details</h3>
                <strong>{structureSelection.name}</strong>
              </div>
              <div className="settings-companion-badges">
                <span className="repository-kind-pill">{plural(structureSelection.projects.length, 'project')}</span>
              </div>
            </div>

            <dl className="settings-help-kv">
              <div><dt>Domain</dt><dd>{domainName}</dd></div>
              <div>
                <dt>Identifier</dt>
                <dd>
                  <code>{structureSelection.categoryId}</code>{' '}
                  <button type="button" className="btn btn-sm btn-ghost" onClick={() => { void copyId(structureSelection.categoryId) }}>
                    {copiedId === structureSelection.categoryId ? 'Copied' : 'Copy ID'}
                  </button>
                </dd>
              </div>
              <div><dt>Description</dt><dd>{structureSelection.description || 'No description'}</dd></div>
            </dl>
          </div>

          <div className="settings-companion-card">
            <div className="settings-companion-card-heading">
              <h3 className="settings-companion-eyebrow">Projects ({structureSelection.projects.length})</h3>
            </div>
            {structureSelection.projects.length === 0 ? (
              <p className="settings-help-copy">No projects in this category yet.</p>
            ) : (
              <ul className="workspace-details-list">
                {structureSelection.projects.map(project => (
                  <li key={project.id} className="workspace-details-list-item">
                    <div className="workspace-details-list-main">
                      <strong>{project.name}</strong>
                      <span>{project.id}</span>
                    </div>
                    {onSelectProjectStructure && (
                      <button type="button" className="btn btn-sm btn-ghost" onClick={() => onSelectProjectStructure(project)}>
                        Inspect
                      </button>
                    )}
                  </li>
                ))}
              </ul>
            )}
          </div>
        </>
      )
    }

    const { project, categoryName, releases, counts } = structureSelection
    const settings = project.settings
    const isActiveProject = activeProjectId === project.id

    return (
      <>
        <div className="settings-companion-card" data-testid="repository-structure-details">
          <div className="settings-companion-card-header">
            <div className="settings-companion-card-heading">
              <h3 className="settings-companion-eyebrow">Project details</h3>
              <strong>{project.name}</strong>
            </div>
            <div className="settings-companion-badges">
              {isActiveProject && <span className="script-health-token healthy">Active project</span>}
              <span className="repository-kind-pill">{plural(releases.length, 'release')}</span>
            </div>
          </div>

          <div className="settings-inline-actions">
            {onSetActiveProject && !isActiveProject && (
              <button type="button" className="btn btn-sm btn-primary" onClick={() => onSetActiveProject(project)}>
                Set as active
              </button>
            )}
            {onFilterToProject && (
              <button type="button" className="btn btn-sm btn-secondary" onClick={() => onFilterToProject(project.id)}>
                View catalog assets
              </button>
            )}
            {canOpenSettings && (
              <a
                className="btn btn-sm btn-ghost"
                href={preserveWorkspaceScopeHref(
                  settingsHref('projects', repositoryOrigin),
                  `#/repository?projectId=${encodeURIComponent(project.id)}`,
                )}
              >
                Manage project settings
              </a>
            )}
          </div>

          <dl className="settings-help-kv">
            <div><dt>Domain</dt><dd>{domainName}</dd></div>
            <div><dt>Category</dt><dd>{categoryName}</dd></div>
            <div>
              <dt>Identifier</dt>
              <dd>
                <code>{project.id}</code>{' '}
                <button type="button" className="btn btn-sm btn-ghost" onClick={() => { void copyId(project.id) }}>
                  {copiedId === project.id ? 'Copied' : 'Copy ID'}
                </button>
              </dd>
            </div>
            {project.created_at && <div><dt>Created</dt><dd>{formatDateTime(project.created_at)}</dd></div>}
            {project.updated_at && <div><dt>Updated</dt><dd>{formatDateTime(project.updated_at)}</dd></div>}
          </dl>
        </div>

        <div className="settings-companion-card">
          <div className="settings-companion-card-heading">
            <h3 className="settings-companion-eyebrow">Governance &amp; limits</h3>
          </div>
          <dl className="settings-help-kv">
            <div><dt>Concurrent runs</dt><dd>{settings?.max_concurrent_tests ?? 'Platform default'}</dd></div>
            <div><dt>VUser ceiling</dt><dd>{settings?.max_vusers ?? 'Platform default'}</dd></div>
            <div><dt>Per-run VUsers</dt><dd>{settings?.max_vusers_per_test ?? 'Platform default'}</dd></div>
            <div><dt>Duration limit</dt><dd>{settings?.max_test_duration_minutes ? `${settings.max_test_duration_minutes}m` : 'Platform default'}</dd></div>
            <div><dt>Redaction entries</dt><dd>{settings?.redaction_rules?.length ?? 0}</dd></div>
            <div><dt>GitHub sync</dt><dd>{settings?.github ? 'Configured' : 'Not configured'}</dd></div>
          </dl>
        </div>

        <div className="settings-companion-card">
          <div className="settings-companion-card-heading">
            <h3 className="settings-companion-eyebrow">Catalog summary &amp; releases</h3>
          </div>
          <dl className="settings-help-kv">
            <div><dt>Releases</dt><dd>{counts.release}</dd></div>
            <div><dt>Scripts</dt><dd>{counts.script}</dd></div>
            <div><dt>Scenarios</dt><dd>{counts.scenario}</dd></div>
            <div><dt>Runs</dt><dd>{counts.test}</dd></div>
            <div><dt>Data pools</dt><dd>{counts.data_pool}</dd></div>
          </dl>
          {releases.length > 0 && (
            <div className="settings-companion-badges">
              {releases.map(release => (
                <span key={release.id} className={`script-health-token${release.archived_at ? '' : ' healthy'}`}>
                  {release.name}{release.archived_at ? ' · archived' : ''}
                </span>
              ))}
            </div>
          )}
        </div>
      </>
    )
  }

  if (!row) return null

  return (
    <>
      <div className="settings-companion-card">
        <div className="settings-companion-card-header">
          <div className="settings-companion-card-heading">
            <h3 className="settings-companion-eyebrow">{row.kindLabel} details</h3>
            <strong>{row.name}</strong>
          </div>
          <div className="settings-companion-badges">
            <span className="repository-kind-pill">{repositoryKindLabel(row.kind)}</span>
            {statusBadge}
            {row.archived && <span className="script-health-token">Archived</span>}
          </div>
        </div>

        <div className="settings-inline-actions">
          {row.kind === 'script' && onOpenScript && (
            <button type="button" className="btn btn-sm btn-primary" onClick={() => onOpenScript(row.id, row.projectId)}>
              Edit
            </button>
          )}
          {row.kind === 'scenario' && onCreateTestFromScenario && (
            <button type="button" className="btn btn-sm btn-primary" onClick={() => onCreateTestFromScenario(row.id, row.projectId)}>
              New run
            </button>
          )}
          {row.kind === 'scenario' && (
            <a
              className="btn btn-sm btn-secondary"
              href={preserveWorkspaceScopeHref(
                `#/tests?view=builder&scenarioId=${encodeURIComponent(row.id)}&returnTo=${encodeURIComponent(repositoryOrigin)}`,
                `#/repository?projectId=${encodeURIComponent(row.projectId)}`,
              )}
            >
              Edit scenario
            </a>
          )}
          {row.kind === 'test' && onOpenTest && (
            <button type="button" className="btn btn-sm btn-primary" onClick={() => onOpenTest(row.id, row.projectId)}>
              Open
            </button>
          )}
          {row.kind === 'test' && onOpenCommandCenter && (
            <button type="button" className="btn btn-sm btn-secondary" aria-label={`Open ${row.name} in Command Center`} onClick={() => onOpenCommandCenter(row.id, row.projectId)}>
              Command Center
            </button>
          )}
          {(row.kind === 'project' || row.kind === 'release') && (
            <button type="button" className="btn btn-sm btn-primary" onClick={() => onOpenStructure(row.projectId)}>
              Open structure
            </button>
          )}
          {row.kind === 'data_pool' && (
            <a className="btn btn-sm btn-primary" href={repositoryDataPoolHref(row.id, row.projectId, repositoryOrigin)}>
              Open data pool
            </a>
          )}
          {canArchive && !row.archived && onArchiveRow && (
            <button type="button" className="btn btn-sm btn-ghost" disabled={busy} onClick={() => onArchiveRow(row)}>
              Archive
            </button>
          )}
          {canDelete && onDeleteRow && (
            <button type="button" className="btn btn-sm btn-danger" disabled={busy} onClick={() => onDeleteRow(row)}>
              Delete
            </button>
          )}
        </div>

        <dl className="settings-help-kv">
          <div><dt>Type</dt><dd>{repositoryKindLabel(row.kind)}</dd></div>
          <div><dt>Domain</dt><dd>{domainName}</dd></div>
          <div><dt>Category</dt><dd>{row.categoryName || 'Uncategorized'}</dd></div>
          <div><dt>Project</dt><dd>{row.projectName || row.projectId}</dd></div>
          {row.applicationName && <div><dt>Application</dt><dd>{row.applicationName}</dd></div>}
          {(row.kind === 'script' || row.kind === 'scenario') && (
            <div><dt>Assigned releases</dt><dd>{row.assignedReleaseNames?.length ? row.assignedReleaseNames.join(', ') : 'None'}</dd></div>
          )}
          {(row.kind === 'script' || row.kind === 'scenario' || row.kind === 'test' || row.kind === 'release') && (
            <div>
              <dt>{row.kind === 'release' ? 'Release' : 'Run releases'}</dt>
              <dd>{row.runReleaseNames?.length ? row.runReleaseNames.join(', ') : (row.releaseNames.join(', ') || row.releaseName || 'None')}</dd>
            </div>
          )}
          {row.scenarioId && (
            <div>
              <dt>Scenario</dt>
              <dd>
                <a
                  href={preserveWorkspaceScopeHref(
                    `#/tests?view=inspect&scenarioId=${encodeURIComponent(row.scenarioId)}&returnTo=${encodeURIComponent(repositoryOrigin)}`,
                    `#/repository?projectId=${encodeURIComponent(row.projectId)}`,
                  )}
                >
                  {row.scenarioName || row.scenarioId}
                </a>
              </dd>
            </div>
          )}
          {row.protocol && <div><dt>Protocol</dt><dd>{row.protocol}</dd></div>}
          <div><dt>Summary</dt><dd>{row.summary}</dd></div>
          {row.description && <div><dt>Description</dt><dd>{row.description}</dd></div>}
          {(row.kind === 'script' || row.kind === 'scenario') && (
            <div><dt>Before running</dt><dd>{READINESS_NOTE}</dd></div>
          )}
          {row.refKey && (
            <div><dt>Reference key</dt><dd><ReferenceKeyBadge value={row.refKey} /></dd></div>
          )}
          <div>
            <dt>Identifier</dt>
            <dd>
              <code>{row.id}</code>{' '}
              <button type="button" className="btn btn-sm btn-ghost" onClick={() => { void copyId(row.id) }}>
                {copiedId === row.id ? 'Copied' : 'Copy ID'}
              </button>
            </dd>
          </div>
          {(row.kind === 'script' || row.kind === 'scenario' || row.kind === 'test') ? (
            <>
              <div>
                <dt>Created by</dt>
                <dd>
                  <ActorAttributionValue
                    actor={row.createdBy}
                    fallbackDate={row.createdAt}
                    emptyLabel={row.kind === 'test' ? 'System' : 'Not recorded'}
                    emptyActorWithDateLabel={row.kind === 'test' ? 'System' : 'Not recorded'}
                  />
                </dd>
              </div>
              {row.kind === 'test' ? (
                <>
                  <div>
                    <dt>Run by</dt>
                    <dd>
                      <ActorAttributionValue
                        actor={row.runBy || row.createdBy}
                        fallbackDate={row.createdAt}
                        emptyLabel="System"
                        emptyActorWithDateLabel="System"
                      />
                    </dd>
                  </div>
                  {row.stoppedBy && (
                    <div>
                      <dt>Stopped by</dt>
                      <dd><ActorAttributionValue actor={row.stoppedBy} fallbackDate={row.updatedAt} /></dd>
                    </div>
                  )}
                  {row.lastEditedBy && (
                    <div>
                      <dt>Last edited by</dt>
                      <dd><ActorAttributionValue actor={row.lastEditedBy} /></dd>
                    </div>
                  )}
                </>
              ) : (
                <div>
                  <dt>Last edited by</dt>
                  <dd>
                    <ActorAttributionValue
                      actor={row.lastEditedBy}
                      fallbackDate={row.updatedAt}
                      emptyLabel="No edits recorded"
                    />
                  </dd>
                </div>
              )}
            </>
          ) : (
            <>
              {row.createdAt && <div><dt>Created</dt><dd>{formatDateTime(row.createdAt)}</dd></div>}
              {row.updatedAt && <div><dt>Updated</dt><dd>{formatDateTime(row.updatedAt)}</dd></div>}
            </>
          )}
          {row.lastActivityAt && <div><dt>Last activity</dt><dd>{formatDateTime(row.lastActivityAt)}</dd></div>}
        </dl>
      </div>

      {inspectedScenario && (
        <div className="settings-companion-card">
          <div className="settings-companion-card-heading">
            <h3 className="settings-companion-eyebrow">Scenario scripts ({inspectedScenario.scripts.length})</h3>
          </div>
          <ul className="workspace-details-list">
            {inspectedScenario.scripts.map((script, idx) => (
              <li key={`${script.script_id}-${idx}`} className="workspace-details-list-item">
                <button
                  type="button"
                  className="btn btn-sm btn-secondary"
                  disabled={!onOpenScript}
                  onClick={() => onOpenScript?.(script.script_id, row.projectId)}
                >
                  {script.script_name || script.script_id}
                </button>
              </li>
            ))}
          </ul>
        </div>
      )}

      {row.kind === 'script' && (
        <div className="settings-companion-card">
          <div className="settings-companion-card-heading">
            <h3 className="settings-companion-eyebrow">Used by scenarios ({relatedScenarios.length})</h3>
          </div>
          {relatedScenarios.length > 0 ? (
            <ul className="workspace-details-list">
              {relatedScenarios.map(scenario => (
                <li key={scenario.id} className="workspace-details-list-item">
                  <button type="button" className="btn btn-sm btn-secondary" onClick={() => onJumpToScenario(scenario)}>
                    {scenario.name}
                  </button>
                </li>
              ))}
            </ul>
          ) : (
            <p className="settings-help-copy">No scenarios in the loaded catalog reference this script.</p>
          )}
        </div>
      )}

      {(row.kind === 'scenario' || row.kind === 'script') && (
        <div className="settings-companion-card">
          <div className="settings-companion-card-heading">
            <h3 className="settings-companion-eyebrow">Run history ({relatedRuns.length})</h3>
          </div>
          {relatedRuns.length > 0 ? (
            <ul className="workspace-details-list">
              {relatedRuns.map(test => {
                const runBy = resolveRunByAttribution(test)
                const runByText = runBy?.subject || runBy?.displayName ? `Run by ${formatRailActorText(runBy)}` : ''
                return (
                  <li key={test.id} className="workspace-details-list-item">
                    <button
                      type="button"
                      className="btn btn-sm btn-secondary"
                      disabled={!onOpenTest}
                      onClick={() => onOpenTest?.(test.id, row.projectId)}
                    >
                      {[
                        test.name,
                        test.ref_key || test.id,
                        formatCatalogStatus(testOutcomeStatus(test.status, Boolean(test.stopped_by_subject))),
                        runByText,
                        formatDateTime(test.start_time || test.created_at),
                      ].filter(Boolean).join(' · ')}
                    </button>
                  </li>
                )
              })}
            </ul>
          ) : (
            <p className="settings-help-copy">No runs in the loaded catalog reference this asset.</p>
          )}
        </div>
      )}
    </>
  )
}
