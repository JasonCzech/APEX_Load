import { lazy, Suspense, useMemo, useRef, useState } from 'react'

import { Folder, GitHubScriptStatus, StoredScript, TestSummary } from '../types'
import { LibraryCatalogItem, LibrarySourceFilter } from '../types/library'
import type { ScriptValidationResponse } from '../types/scripts'
import { type ScriptSecretStatus } from '../types/secrets'
import { prioritizeHealthInputs } from './authoringHealthInputs'
import { brunoDestinationFolderOptions } from './brunoFolderOptions'
import type { IssueDetail } from './IssueDetailsDialog'
import LazyLoadBoundary from './LazyLoadBoundary'
import { assignmentSummary } from './libraryAssignmentModel'
import { HealthCountBadge, ScriptHealthBadge } from './LibraryRowBadges'
import ObjectArchiveControls from './ObjectArchiveControls'
import { isAddressableScriptId } from './scriptIdentity'
import {
  authoringHealthSummary,
  buildMissingSecretIssuePayload,
  buildWarningIssuePayload,
  formatRemoteScriptActivity,
  formatScriptDate,
  remoteItemMetadata,
  resolveScriptBlockerIssues,
} from './scriptLibraryModels'
import { scriptContainsSecretReferences } from './scriptSecretReferenceModel'
import { secretBindingDisplayNames, secretDisplayName } from './secretBindingUtils'
import SelectAllCheckbox from './SelectAllCheckbox'
import { SortHeader } from './SortHeader'
import type { ScriptLibrarySortField, ScriptRunSortField } from './useScriptsLibraryModel'
import RowActions from './ux/RowActions'
import { useViewportMaxHeight } from './ux/useSectionListKeys'
import './ux/WorkspaceDataTable.css'

const IssueDetailsDialog = lazy(() => import('./IssueDetailsDialog'))
const ScriptsLibraryVirtualizer = lazy(() => import('./ScriptsLibraryVirtualizer'))

export interface ScriptLibraryFederation {
  sourceFilter: LibrarySourceFilter
  remoteRows: LibraryCatalogItem[]
  actionBlocked: boolean
  actionBlockedReason?: string
  onPushScript: (script: StoredScript) => void
  onPullRemote: (item: LibraryCatalogItem) => void
  onCompare: (localId: string, remoteItem: LibraryCatalogItem) => void
  hostItemForLocal: (localId: string) => LibraryCatalogItem | undefined
  syncStatusForLocal: (localId: string) => string
  remoteItemHref: (item: LibraryCatalogItem) => string
}

export interface ScriptLibraryGitHub {
  enabled: boolean
  onPush: (script: StoredScript) => void
  statusByScript?: Record<string, GitHubScriptStatus>
}

interface Props {
  paginationScope?: string
  onArchiveChanged?: () => void | Promise<void>
  scripts: StoredScript[]
  folders?: Folder[]
  folderPathById?: Record<string, string>
  sortField: ScriptLibrarySortField
  sortDirection: 'asc' | 'desc'
  onSort: (field: ScriptLibrarySortField) => void
  inspectedScriptId?: string | null
  inspectedRemoteKey?: string | null
  onInspectScript?: (script: StoredScript) => void
  onInspectRemoteItem?: (item: LibraryCatalogItem) => void
  expandedScriptId?: string | null
  onToggleScriptRuns?: (script: StoredScript) => void
  loadingRunsFor?: string | null
  scriptRuns?: Record<string, TestSummary[]>
  scriptRunErrors?: Record<string, string>
  onRetryScriptRuns?: (script: StoredScript) => void
  innerSortField?: ScriptRunSortField
  innerSortDirection?: 'asc' | 'desc'
  onInnerSort?: (field: ScriptRunSortField) => void
  getSortedInnerRuns?: (runs: TestSummary[]) => TestSummary[]
  onSelectScenario?: (id: string) => void
  onEdit: (id: string) => void
  onChangeAssignment?: (script: StoredScript) => void
  onMove?: (script: StoredScript) => void
  movingScriptIds?: Set<string>
  onDelete: (id: string) => void
  selectedScriptIds?: Set<string>
  onToggleScriptSelection?: (id: string) => void
  onToggleAllVisibleScripts?: (checked: boolean) => void
  deletingScriptIds?: Set<string>
  canManageScripts?: boolean
  emptyMessage?: string
  onCreate?: () => void
  onImport?: () => void
  federation?: ScriptLibraryFederation
  github?: ScriptLibraryGitHub
  secretStatusByScript?: Record<string, ScriptSecretStatus>
  secretStatusStateByScript?: Record<string, 'loading' | 'ready' | 'error'>
  onConfigureSecrets?: (script: StoredScript) => void
  onRetrySecretStatus?: (script: StoredScript) => void
  onValidateScriptDetails?: (id: string) => Promise<ScriptValidationResponse>
}

type TableRowEntry =
  | { kind: 'local'; script: StoredScript; key: string }
  | { kind: 'remote'; item: LibraryCatalogItem; key: string }

function formatScenarioCount(script: StoredScript) {
  const count = script.scenario_count || 0
  return `${count} scenario${count === 1 ? '' : 's'}`
}

const VIRTUALIZE_THRESHOLD = 100

function isInteractiveRowTarget(target: EventTarget | null) {
  return target instanceof Element && Boolean(target.closest('.library-selection-target, .script-health-badges, .library-row-actions-cell, button, a, input, select, summary, [role="dialog"], .ux-row-actions'))
}

export default function ScriptsLibraryTable({
  onArchiveChanged,
  scripts,
  folders = [],
  folderPathById,
  sortField,
  sortDirection,
  onSort,
  inspectedScriptId = null,
  inspectedRemoteKey = null,
  onInspectScript,
  onInspectRemoteItem,
  onToggleScriptRuns,
  onEdit,
  onDelete,
  onMove,
  onChangeAssignment,
  movingScriptIds = new Set(),
  selectedScriptIds = new Set(),
  onToggleScriptSelection,
  onToggleAllVisibleScripts,
  deletingScriptIds = new Set(),
  canManageScripts = true,
  emptyMessage = 'No scripts yet.',
  onCreate,
  onImport,
  federation,
  secretStatusByScript = {},
  secretStatusStateByScript = {},
  onConfigureSecrets,
  onRetrySecretStatus,
  onValidateScriptDetails,
  github,
}: Props) {
  const [issueDialog, setIssueDialog] = useState<{ title: string; issues: IssueDetail[] } | null>(null)
  const localTableWrapRef = useRef<HTMLDivElement | null>(null)
  const viewportRef = useViewportMaxHeight({
    maxHeightProperty: '--workspace-table-max-height',
    minWidthPx: 0,
    bottomGapPx: 36,
    minHeightPx: 220,
  })

  const setTableWrapRef = (node: HTMLDivElement | null) => {
    localTableWrapRef.current = node
    viewportRef(node)
  }

  const resolvedFolderPathById = useMemo(() => {
    if (folderPathById) return folderPathById
    return Object.fromEntries(brunoDestinationFolderOptions(folders).map(({ folder, label }) => [folder.id, label]))
  }, [folderPathById, folders])

  const openBlockerIssues = (script: StoredScript) => {
    void resolveScriptBlockerIssues(script, onValidateScriptDetails, setIssueDialog)
  }

  const showLocal = !federation || federation.sourceFilter !== 'host'
  const allLocalScripts = useMemo(() => (showLocal ? scripts : []), [scripts, showLocal])
  const allRemoteRows = useMemo(
    () => (federation && federation.sourceFilter !== 'local' ? federation.remoteRows : []),
    [federation],
  )
  // Every row is local unless a remote workspace contributes rows, so the Source column only appears then.
  const showSource = allRemoteRows.length > 0

  const combinedRows = useMemo<TableRowEntry[]>(() => {
    const entries: TableRowEntry[] = allLocalScripts.map((script, index) => ({
      kind: 'local',
      script,
      key: isAddressableScriptId(script.id)
        ? script.id
        : `legacy-unaddressable:${script.ref_key || script.name}:${index}`,
    }))
    for (const item of allRemoteRows) {
      entries.push({
        kind: 'remote',
        item,
        key: `remote:${item.kind}:${item.id}`,
      })
    }
    return entries
  }, [allLocalScripts, allRemoteRows])

  const selectableScriptCount = allLocalScripts.filter(script => isAddressableScriptId(script.id)).length
  const selectedVisibleScriptCount = allLocalScripts.filter(script => isAddressableScriptId(script.id) && selectedScriptIds.has(script.id!)).length
  const showSelection = canManageScripts && Boolean(onToggleScriptSelection) && Boolean(onToggleAllVisibleScripts)
  const columnCount = (showSelection ? 1 : 0) + (showSource ? 1 : 0) + 8
  const isEmpty = combinedRows.length === 0

  const virtualizeRows = combinedRows.length > VIRTUALIZE_THRESHOLD

  const sortState = { field: sortField, direction: sortDirection }

  if (isEmpty && onCreate && canManageScripts) {
    return (
      <div className="empty-card">
        <p>{emptyMessage}</p>
        <p className="empty-hint">Create or import a script to begin building your test library.</p>
        <div className="settings-inline-actions empty-card-actions">
          <button type="button" className="btn btn-primary" onClick={onCreate}>Create your first script</button>
          {onImport && <button type="button" className="btn btn-secondary" onClick={onImport}>Import scripts</button>}
        </div>
      </div>
    )
  }

  const tableHead = (
    <thead>
      <tr>
        {showSelection && (
          <th className="workspace-col-select library-selection-column">
            <SelectAllCheckbox
              selectedCount={selectedVisibleScriptCount}
              visibleCount={selectableScriptCount}
              ariaLabel="Select all scripts on this page"
              onChange={checked => {
                if (onToggleAllVisibleScripts && selectedVisibleScriptCount === 0 && !checked) return
                allLocalScripts.forEach(script => {
                  if (isAddressableScriptId(script.id) && selectedScriptIds.has(script.id!) !== checked) {
                    onToggleScriptSelection?.(script.id!)
                  }
                })
              }}
            />
          </th>
        )}
        {showSource && <th data-help-topic="col-source">Source</th>}
        <SortHeader field="name" label="Script" sort={sortState} onSort={onSort} helpTopic="col-name" />
        <SortHeader field="protocol" label="Protocol" sort={sortState} onSort={onSort} helpTopic="col-protocol" />
        <SortHeader field="folder" label="Folder" sort={sortState} onSort={onSort} helpTopic="col-folder" />
        <SortHeader field="authoring_health" label="Authoring health" sort={sortState} onSort={onSort} helpTopic="col-health" />
        <SortHeader field="scenario_count" label="Usage" sort={sortState} onSort={onSort} numeric helpTopic="col-scenarios" />
        <SortHeader field="assignment" label="Assignment" sort={sortState} onSort={onSort} helpTopic="col-assignment" />
        <SortHeader field="last_run_at" label="Last run" sort={sortState} onSort={onSort} helpTopic="col-last-run" />
        <th className="workspace-col-actions" data-help-topic="col-actions" style={{ textAlign: 'right' }}>Actions</th>
      </tr>
    </thead>
  )

  const renderEntryRows = (entries: TableRowEntry[]) => entries.map(entry => {
    if (entry.kind === 'local') {
                const { script } = entry
                const scriptId = script.id || ''
                const scriptAddressable = isAddressableScriptId(script.id)
                const healthSummary = authoringHealthSummary(script)
                const secretStatus = scriptAddressable ? secretStatusByScript[scriptId] : undefined
                const secretStatusState = scriptAddressable ? secretStatusStateByScript[scriptId] : 'error'
                const missingSecrets = secretStatus?.missing || []
                const secretLabels = secretBindingDisplayNames([...(secretStatus?.required || []), ...missingSecrets], script.script)
                const requiresSecrets = (secretStatus?.required.length || 0) > 0 || scriptContainsSecretReferences(script)
                const secretStatusUnknown = !scriptAddressable
                  || (requiresSecrets && secretStatusState !== undefined && secretStatusState !== 'ready')
                const configureSecretsAvailable = scriptAddressable && Boolean(onConfigureSecrets) && requiresSecrets
                const hostItem = scriptAddressable ? federation?.hostItemForLocal(scriptId) : undefined
                const syncStatus = scriptAddressable ? federation?.syncStatusForLocal(scriptId) || 'local only' : 'unavailable'
                const conflict = syncStatus === 'conflict'
                const folderLabel = script.folder_id ? resolvedFolderPathById[script.folder_id] || script.folder_id : ''
                const assignmentLabel = assignmentSummary(script.library_assignment)
                const blockers = !secretStatusUnknown ? healthSummary.blockers : 0
                const warnings = !secretStatusUnknown ? healthSummary.warnings : 0
                const missingCount = missingSecrets.length
                const totalIssues = blockers + warnings + missingCount
                const isInspected = scriptAddressable && inspectedScriptId === scriptId
                const isSelected = selectedScriptIds.has(scriptId)
                const rowClass = [
                  isSelected ? 'selected' : '',
                  isInspected ? 'is-inspected' : '',
                ].filter(Boolean).join(' ') || undefined

                const inspectRow = () => {
                  if (onInspectScript) {
                    onInspectScript(script)
                    return
                  }
                  if (scriptAddressable) onToggleScriptRuns?.(script)
                }

                const issueAriaLabel = (() => {
                  if (totalIssues === 0) return ''
                  if (blockers > 0 && warnings === 0 && missingCount === 0) {
                    return `View ${blockers} blocker ${blockers === 1 ? 'detail' : 'details'} for ${script.name}`
                  }
                  if (warnings > 0 && blockers === 0 && missingCount === 0) {
                    return `View ${warnings} warning ${warnings === 1 ? 'detail' : 'details'} for ${script.name}`
                  }
                  if (missingCount > 0 && blockers === 0 && warnings === 0) {
                    return `View ${missingCount} missing secret ${missingCount === 1 ? 'detail' : 'details'} for ${script.name}`
                  }
                  return `View ${totalIssues} authoring issues for ${script.name}`
                })()

                const handleOpenCombinedIssues = () => {
                  if (missingCount > 0 && blockers === 0 && warnings === 0) {
                    if (onConfigureSecrets) {
                      onConfigureSecrets(script)
                      return
                    }
                    setIssueDialog(buildMissingSecretIssuePayload(script, missingSecrets, secretLabels))
                    return
                  }
                  if (warnings > 0 && blockers === 0 && missingCount === 0) {
                    setIssueDialog(buildWarningIssuePayload(script))
                    return
                  }
                  if (blockers > 0) {
                    openBlockerIssues(script)
                    return
                  }
                  inspectRow()
                }

                return (
                  <tr
                    key={entry.key}
                    className={rowClass}
                    onClick={event => {
                      if (isInteractiveRowTarget(event.target)) return
                      inspectRow()
                    }}
                    onDoubleClick={event => {
                      if (isInteractiveRowTarget(event.target)) return
                      if (canManageScripts && scriptAddressable) onEdit(scriptId)
                    }}
                  >
                    {showSelection && (
                      <td className="workspace-col-select library-selection-column">
                        {scriptAddressable ? (
                          <label className="library-selection-target">
                            <input
                              type="checkbox"
                              aria-label={`Select ${script.name}`}
                              checked={isSelected}
                              disabled={deletingScriptIds.has(scriptId)}
                              onClick={event => event.stopPropagation()}
                              onChange={() => onToggleScriptSelection?.(scriptId)}
                            />
                          </label>
                        ) : <span className="cell-muted">—</span>}
                      </td>
                    )}
                    {showSource && (
                      <td>
                        <span className="script-health-token">Local</span>
                      </td>
                    )}
                    <td className="cell-name">
                      <div className="workspace-row-primary-wrap">
                        <button
                          type="button"
                          className="workspace-row-primary script-row-toggle"
                          disabled={!scriptAddressable}
                          aria-pressed={isInspected}
                          title={scriptAddressable ? script.name : 'This legacy script has no addressable ID and must be repaired before it can be opened.'}
                          onClick={(event) => {
                            event.stopPropagation()
                            inspectRow()
                          }}
                        >
                          <span className="workspace-cell-truncate">{script.name}</span>
                        </button>
                        {script.archived_at && <span className="script-health-token">Archived</span>}
                      </div>
                    </td>
                    <td>
                      <span className="protocol-badge">{script.protocol}</span>
                    </td>
                    <td>
                      {script.folder_id ? (
                        <span className="workspace-cell-truncate" title={folderLabel}>{folderLabel}</span>
                      ) : (
                        <span className="cell-muted">Unfiled</span>
                      )}
                    </td>
                    <td aria-label="Authoring health">
                      <div className="script-health-badges">
                        <ScriptHealthBadge
                          name={script.name}
                          health={script.authoring_health}
                          inputs={prioritizeHealthInputs(script.authoring_health?.inputs || [])}
                          secretState={!scriptAddressable ? 'unaddressable' : !secretStatusUnknown ? 'ready' : secretStatusState === 'loading' ? 'loading' : 'error'}
                          missingSecrets={missingSecrets.map(name => secretDisplayName(secretLabels, name))}
                          onConfigureSecrets={configureSecretsAvailable ? () => onConfigureSecrets?.(script) : undefined}
                          onRetrySecretCheck={onRetrySecretStatus && scriptAddressable ? () => onRetrySecretStatus(script) : undefined}
                        />
                        {totalIssues > 0 && (
                          <HealthCountBadge
                            tone={blockers > 0 ? 'danger' : 'warning'}
                            icon={blockers > 0 ? 'cross' : missingCount > 0 && warnings === 0 ? 'key' : 'alert'}
                            count={totalIssues}
                            label={issueAriaLabel}
                            onOpen={handleOpenCombinedIssues}
                          />
                        )}
                      </div>
                    </td>
                    <td className="num" aria-label="Scenario usage">
                      {formatScenarioCount(script)}
                    </td>
                    <td aria-label="Assignment">
                      <span className="workspace-cell-truncate" title={assignmentLabel}>{assignmentLabel}</span>
                    </td>
                    <td className="cell-muted">
                      {formatScriptDate(script.last_run_at)}
                    </td>
                    <td className="workspace-col-actions library-row-actions-cell" style={{ textAlign: 'right' }}>
                      {!scriptAddressable ? (
                        <span className="cell-muted" title="This legacy row has no script ID. Repair it before using script actions.">
                          Unavailable
                        </span>
                      ) : canManageScripts ? (
                        <>
                          <button
                            type="button"
                            className="btn btn-sm btn-ghost"
                            disabled={movingScriptIds.has(scriptId)}
                            aria-label={`${script.archived_at ? 'View' : 'Edit'} ${script.name}`}
                            onClick={() => onEdit(scriptId)}
                          >
                            {script.archived_at ? 'View' : 'Edit'}
                          </button>
                          <RowActions className="library-more-actions" label={script.name}>
                            {!script.archived_at && onChangeAssignment && (
                              <button
                                type="button"
                                className="btn btn-sm btn-ghost"
                                disabled={deletingScriptIds.has(scriptId) || movingScriptIds.has(scriptId)}
                                onClick={() => onChangeAssignment(script)}
                              >
                                Change application/releases…
                              </button>
                            )}
                            {!script.archived_at && onMove && (
                              <button
                                type="button"
                                className="btn btn-sm btn-ghost"
                                disabled={deletingScriptIds.has(scriptId) || movingScriptIds.has(scriptId)}
                                onClick={() => onMove(script)}
                              >
                                Move to folder…
                              </button>
                            )}
                            {!script.archived_at && configureSecretsAvailable && (
                              <button
                                type="button"
                                className="btn btn-sm btn-secondary"
                                onClick={() => onConfigureSecrets?.(script)}
                              >
                                Configure secrets
                              </button>
                            )}
                            {secretStatusUnknown && secretStatusState === 'error' && onRetrySecretStatus && (
                              <button
                                type="button"
                                className="btn btn-sm btn-ghost"
                                onClick={() => onRetrySecretStatus(script)}
                              >
                                Retry secret check
                              </button>
                            )}
                            <ObjectArchiveControls
                              inMenu
                              resourceType="script"
                              resourceId={scriptId}
                              resourceName={script.name}
                              archivedAt={script.archived_at}
                              updatedAt={script.script?.updated_at}
                              canManage={!!canManageScripts}
                              onChanged={onArchiveChanged || (() => undefined)}
                            />
                            <button
                              type="button"
                              className="btn btn-sm btn-ghost"
                              style={{ color: 'var(--danger-text)' }}
                              disabled={deletingScriptIds.has(scriptId) || movingScriptIds.has(scriptId)}
                              onClick={() => onDelete(scriptId)}
                            >
                              {deletingScriptIds.has(scriptId) ? 'Deleting…' : 'Delete'}
                            </button>
                            {github?.enabled && (
                              <button
                                type="button"
                                className="btn btn-sm btn-ghost"
                                onClick={() => github.onPush(script)}
                                title="Push this script to GitHub"
                              >
                                GitHub
                              </button>
                            )}
                            {federation && (
                              <>
                                <button
                                  type="button"
                                  className="btn btn-sm btn-secondary"
                                  onClick={() => federation.onPushScript(script)}
                                  disabled={federation.actionBlocked || conflict}
                                  aria-describedby={conflict || (federation.actionBlocked && federation.actionBlockedReason) ? `push-blocked-${scriptId}` : undefined}
                                >
                                  Push
                                </button>
                                {(conflict || (federation.actionBlocked && federation.actionBlockedReason)) && (
                                  <p id={`push-blocked-${scriptId}`} className="ux-row-actions-note">
                                    {conflict ? 'Compare this conflict before transferring.' : federation.actionBlockedReason}
                                  </p>
                                )}
                                {hostItem?.local_item_id && (
                                  <button type="button" className="btn btn-sm btn-ghost" onClick={() => federation.onCompare(scriptId, hostItem)}>
                                    Compare
                                  </button>
                                )}
                              </>
                            )}
                          </RowActions>
                        </>
                      ) : (
                        <span className="cell-muted">Read-only</span>
                      )}
                    </td>
                  </tr>
                )
              }

              const { item } = entry
              const syncStatus = item.sync_status || 'host only'
              const conflict = syncStatus === 'conflict'
              const href = federation?.remoteItemHref(item)
              const remoteMeta = remoteItemMetadata(item).join(' · ')
              const remoteInspected = inspectedRemoteKey === entry.key

              return (
                <tr
                  key={entry.key}
                  className={remoteInspected ? 'is-inspected' : undefined}
                  onClick={event => {
                    if (isInteractiveRowTarget(event.target)) return
                    onInspectRemoteItem?.(item)
                  }}
                >
                  {showSelection && (
                    <td className="workspace-col-select library-selection-column">
                      <span className="cell-muted">—</span>
                    </td>
                  )}
                  {showSource && (
                    <td>
                      <span className="script-health-token">Remote</span>
                    </td>
                  )}
                  <td className="cell-name">
                    <div className="workspace-row-primary-wrap">
                      <button
                        type="button"
                        className="workspace-row-primary"
                        aria-pressed={remoteInspected}
                        title={item.name || item.id}
                        onClick={(event) => {
                          event.stopPropagation()
                          onInspectRemoteItem?.(item)
                        }}
                      >
                        <span className="workspace-cell-truncate">{item.name || item.id}</span>
                      </button>
                      {item.has_archive && <span className="script-health-token healthy">Archive</span>}
                    </div>
                  </td>
                  <td>
                    {item.protocol ? <span className="protocol-badge">{item.protocol}</span> : <span className="cell-muted">—</span>}
                  </td>
                  <td className="cell-muted">—</td>
                  <td>
                    <span className="workspace-cell-truncate" title={remoteMeta}>{syncStatus}</span>
                  </td>
                  <td className="num cell-muted">—</td>
                  <td>
                    <span className="workspace-cell-truncate cell-muted" title={remoteMeta}>
                      {item.project_id ? `Project ${item.project_id}` : '—'}
                    </span>
                  </td>
                  <td className="cell-muted">{formatRemoteScriptActivity(item.updated_at)}</td>
                  <td className="workspace-col-actions library-row-actions-cell" style={{ textAlign: 'right' }} onClick={event => event.stopPropagation()}>
                    {canManageScripts && federation ? (
                      <>
                        <button
                          type="button"
                          className="btn btn-sm btn-secondary"
                          onClick={() => federation.onPullRemote(item)}
                          disabled={federation.actionBlocked || conflict}
                          title={conflict ? 'Compare this conflict before transferring.' : federation.actionBlockedReason}
                        >
                          Pull
                        </button>
                        {(item.local_item_id || href) && (
                          <RowActions className="library-more-actions" label={item.name || item.id}>
                            {item.local_item_id && (
                              <button type="button" className="btn btn-sm btn-ghost" onClick={() => federation.onCompare(item.local_item_id!, item)}>
                                Compare
                              </button>
                            )}
                            {href && (
                              <a className="btn btn-sm btn-ghost" href={href} target="_blank" rel="noreferrer">
                                Open in remote workspace
                              </a>
                            )}
                          </RowActions>
                        )}
                      </>
                    ) : (
                      <span className="cell-muted">Read-only</span>
                    )}
                  </td>
                </tr>
              )
            })

  return (
    <>
      <div
        ref={setTableWrapRef}
        className="workspace-table-wrap"
        tabIndex={0}
        role="region"
        aria-label="Script library"
      >
        <table data-table-pagination="off" className="workspace-data-table scripts-library-table">
          {tableHead}
          <tbody>
            {!isEmpty && (virtualizeRows ? (
              <LazyLoadBoundary title="The script list could not be loaded." tableRowColSpan={columnCount}>
                <Suspense fallback={<>{renderEntryRows(combinedRows.slice(0, 50))}</>}>
                  <ScriptsLibraryVirtualizer
                    count={combinedRows.length}
                    getScrollElement={() => localTableWrapRef.current}
                    getItemKey={index => combinedRows[index]?.key ?? index}
                  >
                    {({ virtualRows, paddingTop, paddingBottom }) => (
                      <>
                        {paddingTop > 0 && (
                          <tr aria-hidden="true" className="no-hover">
                            <td aria-hidden="true" colSpan={columnCount} style={{ height: paddingTop, padding: 0, border: 0 }} />
                          </tr>
                        )}
                        {renderEntryRows(virtualRows.map(virtualItem => combinedRows[virtualItem.index]))}
                        {paddingBottom > 0 && (
                          <tr aria-hidden="true" className="no-hover">
                            <td aria-hidden="true" colSpan={columnCount} style={{ height: paddingBottom, padding: 0, border: 0 }} />
                          </tr>
                        )}
                      </>
                    )}
                  </ScriptsLibraryVirtualizer>
                </Suspense>
              </LazyLoadBoundary>
            ) : (
              renderEntryRows(combinedRows)
            ))}
            {isEmpty && (
              <tr className="no-hover">
                <td colSpan={columnCount}>
                  <div className="settings-inline-actions script-library-empty-actions">
                    <span className="cell-muted">{emptyMessage}</span>
                    {onCreate && canManageScripts && (
                      <button type="button" className="btn btn-primary btn-sm" onClick={onCreate}>Create your first script</button>
                    )}
                    {onCreate && onImport && canManageScripts && (
                      <button type="button" className="btn btn-secondary btn-sm" onClick={onImport}>Import scripts</button>
                    )}
                  </div>
                </td>
              </tr>
            )}
          </tbody>
        </table>
      </div>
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
