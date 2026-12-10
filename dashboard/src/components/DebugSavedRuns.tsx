import { useEffect, useId, useLayoutEffect, useMemo, useRef, useState } from 'react'
import type { ScriptDebugSavedRunHeader } from '../types/replay'
import { formatDateTime as formatDisplayDateTime } from '../utils/dateTime'
import EmptyState from './ux/EmptyState'
import LoadingState from './ux/LoadingState'
import {
  classifySavedRunRevision,
  DEFAULT_SAVED_RUN_FILTER,
  extractConcurrencyHeader,
  extractSingleUserHeader,
  filterAndSortSavedRuns,
  formatConcurrencyTrimmedEvidenceNotice,
  formatSavedRunBytes,
  formatSavedRunDuration,
  formatSavedRunExpiry,
  formatSavedRunKindLabel,
  formatSavedRunMetricsSummary,
  formatSavedRunOutcomeLabel,
  formatSavedRunRevisionLabel,
  formatTrimmedEvidenceNotice,
  hasOpenModalDialog,
  savedRunDurationMs,
  type SavedRunFilterState,
  type SavedRunSortDirection,
  type SavedRunSortField,
} from './savedDebugRunModel'
import './DebugSavedRuns.css'

function isWorkspaceVisible(workspace: HTMLElement | null): boolean {
  if (!workspace || !workspace.isConnected) return false
  const panel = workspace.closest('.center-tab-panel')
  if (panel && !panel.classList.contains('active')) return false
  if (hasOpenModalDialog()) {
    return false
  }
  return true
}

function isFocusOrphaned(workspace: HTMLElement | null): boolean {
  if (typeof document === 'undefined') return false
  const active = document.activeElement
  if (!active || active === document.body || active === document.documentElement) return true
  return active instanceof HTMLButtonElement && active.disabled && Boolean(workspace?.contains(active))
}

export interface DebugSavedRunsProps {
  scriptId?: string | null
  scopeResetVersion?: number
  focusRequest?: { id: number; runId?: string | null } | null
  onFocusRequestConsumed?: (id: number) => void
  runs: readonly ScriptDebugSavedRunHeader[]
  loading?: boolean
  error?: string
  canEdit?: boolean
  baselineRevision?: string | null
  scriptDirty?: boolean
  activeRunId?: string | null
  openingRunId?: string | null
  deletingRunId?: string | null
  deletingRunIds?: ReadonlySet<string>
  exportingRunKey?: string | null
  exportingRunKeys?: ReadonlySet<string>
  onOpenRun: (run: ScriptDebugSavedRunHeader) => Promise<void> | void
  onOpenActiveSummary?: () => void
  onCloseActiveRun?: () => void
  onExportRun?: (run: ScriptDebugSavedRunHeader, format: 'json' | 'csv') => Promise<void> | void
  onDeleteRun: (run: ScriptDebugSavedRunHeader) => Promise<void> | void
  onRefresh?: () => void
}

const MAX_SAVED_RUNS_PER_SCRIPT = 20

const SORT_LABELS: Record<SavedRunSortField, string> = {
  name: 'Run',
  outcome: 'Outcome',
  mode: 'Mode',
  duration: 'Duration',
  created_at: 'Saved',
}

export default function DebugSavedRuns({
  scriptId = 'script',
  scopeResetVersion = 0,
  focusRequest = null,
  onFocusRequestConsumed,
  runs,
  loading = false,
  error = '',
  canEdit = true,
  baselineRevision = null,
  scriptDirty = false,
  activeRunId = null,
  openingRunId = null,
  deletingRunId = null,
  deletingRunIds,
  exportingRunKey = null,
  exportingRunKeys,
  onOpenRun,
  onOpenActiveSummary,
  onCloseActiveRun,
  onExportRun,
  onDeleteRun,
  onRefresh,
}: DebugSavedRunsProps) {
  const searchId = useId()
  const outcomeId = useId()
  const modeId = useId()
  const revisionId = useId()
  const tableCaptionId = useId()

  const [filter, setFilter] = useState<SavedRunFilterState>(DEFAULT_SAVED_RUN_FILTER)
  const [sortField, setSortField] = useState<SavedRunSortField>('created_at')
  const [sortDirection, setSortDirection] = useState<SavedRunSortDirection>('desc')
  const [sortAnnouncement, setSortAnnouncement] = useState('')
  const [selectedRunId, setSelectedRunId] = useState<string | null>(null)
  const [confirmDeleteId, setConfirmDeleteId] = useState<string | null>(null)
  const [actionError, setActionError] = useState('')
  const [focusRecoveryTick, setFocusRecoveryTick] = useState(0)
  const workspaceRef = useRef<HTMLElement | null>(null)
  const headingRef = useRef<HTMLHeadingElement | null>(null)
  const searchInputRef = useRef<HTMLInputElement | null>(null)
  const refreshBtnRef = useRef<HTMLButtonElement | null>(null)
  const selectTriggerRefs = useRef<Record<string, HTMLButtonElement | null>>({})
  const deleteTriggerRefs = useRef<Record<string, HTMLButtonElement | null>>({})
  const cancelTriggerRefs = useRef<Record<string, HTMLButtonElement | null>>({})
  const actionTriggerRefs = useRef<Record<string, HTMLButtonElement | null>>({})
  const scopeResetVersionRef = useRef(scopeResetVersion)
  scopeResetVersionRef.current = scopeResetVersion
  const lastScopeResetVersionRef = useRef(scopeResetVersion)
  const lastFocusRequestIdRef = useRef(0)
  const onFocusRequestConsumedRef = useRef(onFocusRequestConsumed)
  onFocusRequestConsumedRef.current = onFocusRequestConsumed
  const selectedRunRef = useRef<ScriptDebugSavedRunHeader | null>(null)
  const confirmDeleteIdRef = useRef<string | null>(confirmDeleteId)
  confirmDeleteIdRef.current = confirmDeleteId
  const focusTokenRef = useRef(0)
  const pendingFocusRef = useRef<
    | { kind: 'confirm-cancel'; token: number; runId: string }
    | { kind: 'delete-trigger'; token: number; runId: string }
    | { kind: 'after-refresh'; token: number; sawLoading: boolean }
    | { kind: 'restore-trigger'; token: number; runId: string; triggerKey: string; exportFormat?: 'json' | 'csv'; settled: boolean }
    | { kind: 'after-delete'; token: number; removedId: string; index: number }
    | { kind: 'after-delete-error'; token: number; runId: string }
    | { kind: 'after-close-active'; token: number; runId: string; source: 'banner' | 'detail' }
    | { kind: 'after-clear-filters'; token: number }
    | null
  >(null)

  useEffect(() => {
    if (!scriptId || runs.length === 0) {
      setActionError('')
    }
  }, [runs.length, scriptId])

  const isExportingFormat = (runId: string, format: 'json' | 'csv') => {
    const key = `${runId}:${format}`
    return Boolean(exportingRunKeys?.has(key) || exportingRunKey === key)
  }

  const isDeletingRun = (runId: string) => Boolean(deletingRunIds?.has(runId) || deletingRunId === runId)

  const revisionCtx = useMemo(
    () => ({ baselineRevision, scriptDirty }),
    [baselineRevision, scriptDirty],
  )

  const outcomeCounts = useMemo(() => {
    let passed = 0
    let failed = 0
    let stopped = 0
    for (const run of runs) {
      const normalized = formatSavedRunOutcomeLabel(run.outcome)
      if (normalized === 'Failed') failed += 1
      else if (normalized === 'Stopped') stopped += 1
      else passed += 1
    }
    return { passed, failed, stopped }
  }, [runs])

  const filteredRuns = useMemo(
    () => filterAndSortSavedRuns(runs, filter, { field: sortField, direction: sortDirection }, revisionCtx),
    [filter, revisionCtx, runs, sortDirection, sortField],
  )

  const hasActiveFilters =
    filter.query.trim() !== '' ||
    filter.outcome !== 'all' ||
    filter.mode !== 'all' ||
    filter.revision !== 'all'

  const activeRun = useMemo(
    () => (activeRunId ? runs.find(run => run.id === activeRunId) ?? null : null),
    [activeRunId, runs],
  )

  const selectedRun = useMemo(() => {
    if (selectedRunId) {
      const explicit = filteredRuns.find(run => run.id === selectedRunId)
      if (explicit) return explicit
    }
    if (activeRunId) {
      const active = filteredRuns.find(run => run.id === activeRunId)
      if (active) return active
    }
    return filteredRuns[0] ?? null
  }, [activeRunId, filteredRuns, selectedRunId])
  selectedRunRef.current = selectedRun

  useLayoutEffect(() => {
    if (scopeResetVersion === lastScopeResetVersionRef.current) return
    lastScopeResetVersionRef.current = scopeResetVersion
    const active = typeof document !== 'undefined' ? document.activeElement : null
    const hadConfirmFocus = Boolean(
      confirmDeleteIdRef.current &&
      active instanceof Element &&
      Boolean(workspaceRef.current?.contains(active)) &&
      Boolean(active.closest('.debug-saved-run-confirm')),
    )
    focusTokenRef.current += 1
    setConfirmDeleteId(null)
    setActionError('')
    pendingFocusRef.current = null
    if (isWorkspaceVisible(workspaceRef.current) && (hadConfirmFocus || isFocusOrphaned(workspaceRef.current))) {
      const currentSelected = selectedRunRef.current
      const fallback = (currentSelected ? selectTriggerRefs.current[currentSelected.id] : null) ?? headingRef.current
      fallback?.focus()
    }
  }, [scopeResetVersion])

  useLayoutEffect(() => {
    if (!focusRequest || focusRequest.id === lastFocusRequestIdRef.current) return
    lastFocusRequestIdRef.current = focusRequest.id
    onFocusRequestConsumedRef.current?.(focusRequest.id)
    const panel = workspaceRef.current?.closest('.center-tab-panel')
    if (panel && !panel.classList.contains('active')) {
      return
    }
    if (panel && panel.hasAttribute('inert')) {
      panel.removeAttribute('inert')
    }
    focusTokenRef.current += 1
    pendingFocusRef.current = null
    if (!isWorkspaceVisible(workspaceRef.current)) return
    const active = typeof document !== 'undefined' ? document.activeElement : null
    const fromInactivePanel = Boolean(active?.closest('.center-tab-panel:not(.active)'))
    if (!isFocusOrphaned(workspaceRef.current) && !fromInactivePanel) return
    const target = (focusRequest.runId ? selectTriggerRefs.current[focusRequest.runId] : null) ?? headingRef.current
    target?.focus()
  }, [focusRequest])

  useLayoutEffect(() => {
    const pending = pendingFocusRef.current
    if (!pending) return
    if (pending.kind === 'confirm-cancel') {
      if (confirmDeleteId !== pending.runId) return
      const target = cancelTriggerRefs.current[pending.runId]
      pendingFocusRef.current = null
      if (isWorkspaceVisible(workspaceRef.current)) {
        target?.focus()
      }
      return
    }
    if (pending.kind === 'delete-trigger') {
      if (confirmDeleteId === pending.runId) return
      const target = deleteTriggerRefs.current[pending.runId]
      pendingFocusRef.current = null
      if (isWorkspaceVisible(workspaceRef.current)) {
        target?.focus()
      }
      return
    }
    if (pending.kind === 'after-refresh') {
      if (loading) {
        pending.sawLoading = true
        return
      }
      if (!pending.sawLoading) return
      pendingFocusRef.current = null
      if (!isWorkspaceVisible(workspaceRef.current) || !isFocusOrphaned(workspaceRef.current)) {
        return
      }
      const target = refreshBtnRef.current ?? headingRef.current
      target?.focus()
      return
    }
    if (pending.kind === 'after-clear-filters') {
      if (hasActiveFilters) return
      pendingFocusRef.current = null
      if (!isWorkspaceVisible(workspaceRef.current) || !isFocusOrphaned(workspaceRef.current)) {
        return
      }
      const target = searchInputRef.current ?? headingRef.current
      target?.focus()
      return
    }
    if (pending.kind === 'after-close-active') {
      if (activeRunId === pending.runId) return
      pendingFocusRef.current = null
      if (!isWorkspaceVisible(workspaceRef.current) || !isFocusOrphaned(workspaceRef.current)) {
        return
      }
      const target =
        (pending.source === 'detail' ? actionTriggerRefs.current[`detail-open:${pending.runId}`] : null) ??
        selectTriggerRefs.current[pending.runId] ??
        headingRef.current
      target?.focus()
      return
    }
    if (pending.kind === 'restore-trigger') {
      const jsonKey = `${pending.runId}:json`
      const csvKey = `${pending.runId}:csv`
      const stillBusy =
        openingRunId === pending.runId ||
        deletingRunIds?.has(pending.runId) ||
        deletingRunId === pending.runId ||
        (pending.exportFormat === 'json' && (exportingRunKeys?.has(jsonKey) || exportingRunKey === jsonKey)) ||
        (pending.exportFormat === 'csv' && (exportingRunKeys?.has(csvKey) || exportingRunKey === csvKey))
      if (!pending.settled || stillBusy) return
      pendingFocusRef.current = null
      if (!isWorkspaceVisible(workspaceRef.current) || !isFocusOrphaned(workspaceRef.current)) {
        return
      }
      const target =
        actionTriggerRefs.current[pending.triggerKey] ??
        selectTriggerRefs.current[pending.runId] ??
        headingRef.current
      target?.focus()
      return
    }
    if (pending.kind === 'after-delete-error') {
      if (deletingRunIds?.has(pending.runId) || deletingRunId === pending.runId) return
      pendingFocusRef.current = null
      if (!isWorkspaceVisible(workspaceRef.current) || !isFocusOrphaned(workspaceRef.current)) {
        return
      }
      const target =
        (confirmDeleteId === pending.runId ? cancelTriggerRefs.current[pending.runId] : null) ??
        deleteTriggerRefs.current[pending.runId] ??
        selectTriggerRefs.current[pending.runId] ??
        headingRef.current
      target?.focus()
      return
    }
    if (filteredRuns.some(item => item.id === pending.removedId)) {
      return
    }
    pendingFocusRef.current = null
    if (!isWorkspaceVisible(workspaceRef.current) || !isFocusOrphaned(workspaceRef.current)) {
      return
    }
    if (filteredRuns.length > 0) {
      const neighbor = filteredRuns[Math.min(pending.index, filteredRuns.length - 1)]
      const target = selectTriggerRefs.current[neighbor.id] ?? deleteTriggerRefs.current[neighbor.id]
      target?.focus()
      return
    }
    headingRef.current?.focus()
  }, [
    actionError,
    activeRunId,
    confirmDeleteId,
    deletingRunId,
    deletingRunIds,
    exportingRunKey,
    exportingRunKeys,
    filteredRuns,
    focusRecoveryTick,
    hasActiveFilters,
    loading,
    openingRunId,
  ])

  const handleSort = (field: SavedRunSortField) => {
    focusTokenRef.current += 1
    pendingFocusRef.current = null
    const nextDirection: SavedRunSortDirection =
      sortField === field
        ? (sortDirection === 'asc' ? 'desc' : 'asc')
        : (field === 'created_at' || field === 'duration' ? 'desc' : 'asc')
    setSortField(field)
    setSortDirection(nextDirection)
    const dirLabel = nextDirection === 'asc' ? 'ascending' : 'descending'
    setSortAnnouncement(
      `Sorted by ${SORT_LABELS[field]}, ${dirLabel}, ${filteredRuns.length} ${filteredRuns.length === 1 ? 'row' : 'rows'}`,
    )
  }

  const handleOpen = async (run: ScriptDebugSavedRunHeader, triggerKey: string) => {
    const token = ++focusTokenRef.current
    const versionAtStart = scopeResetVersionRef.current
    pendingFocusRef.current = null
    setActionError('')
    setSelectedRunId(run.id)
    try {
      await onOpenRun(run)
    } catch (err: unknown) {
      if (scopeResetVersionRef.current !== versionAtStart) return
      if (focusTokenRef.current === token) {
        pendingFocusRef.current = { kind: 'restore-trigger', token, runId: run.id, triggerKey, settled: true }
      }
      setActionError(err instanceof Error && err.message ? err.message : 'Failed to open saved run.')
    }
  }

  const handleExport = async (run: ScriptDebugSavedRunHeader, format: 'json' | 'csv', triggerKey: string) => {
    if (!onExportRun) return
    const token = ++focusTokenRef.current
    const versionAtStart = scopeResetVersionRef.current
    pendingFocusRef.current = {
      kind: 'restore-trigger',
      token,
      runId: run.id,
      triggerKey,
      exportFormat: format,
      settled: false,
    }
    setActionError('')
    setSelectedRunId(run.id)
    try {
      await onExportRun(run, format)
      if (scopeResetVersionRef.current !== versionAtStart) return
    } catch (err: unknown) {
      if (scopeResetVersionRef.current !== versionAtStart) return
      setActionError(err instanceof Error && err.message ? err.message : 'Failed to export saved run.')
    } finally {
      if (
        scopeResetVersionRef.current === versionAtStart &&
        pendingFocusRef.current?.kind === 'restore-trigger' &&
        pendingFocusRef.current.token === token
      ) {
        pendingFocusRef.current.settled = true
        setFocusRecoveryTick(prev => prev + 1)
      }
    }
  }

  const handleConfirmDelete = async (run: ScriptDebugSavedRunHeader) => {
    const token = ++focusTokenRef.current
    const versionAtStart = scopeResetVersionRef.current
    setActionError('')
    const rowIndex = filteredRuns.findIndex(item => item.id === run.id)
    pendingFocusRef.current = {
      kind: 'after-delete',
      token,
      removedId: run.id,
      index: rowIndex >= 0 ? rowIndex : 0,
    }
    try {
      await onDeleteRun(run)
      if (scopeResetVersionRef.current !== versionAtStart) return
      setConfirmDeleteId(prev => (prev === run.id ? null : prev))
    } catch (err: unknown) {
      if (scopeResetVersionRef.current !== versionAtStart) return
      if (pendingFocusRef.current?.kind === 'after-delete' && pendingFocusRef.current.token === token) {
        pendingFocusRef.current = { kind: 'after-delete-error', token, runId: run.id }
      }
      setActionError(err instanceof Error && err.message ? err.message : 'Failed to delete saved run.')
    }
  }

  const renderSortableHeader = (field: SavedRunSortField, label: string) => {
    const isSorted = sortField === field
    const ariaSort = isSorted ? (sortDirection === 'asc' ? 'ascending' : 'descending') : undefined
    return (
      <th scope="col" aria-sort={ariaSort}>
        <button type="button" className="debug-saved-runs-sort-btn" onClick={() => handleSort(field)}>
          <span>{label}</span>
          <span className="debug-saved-runs-sort-icon" aria-hidden="true" />
        </button>
      </th>
    )
  }

  const selectedSingleHeader = selectedRun?.mode === 'script_debug' ? extractSingleUserHeader(selectedRun.header) : null
  const selectedConcurrencyHeader = selectedRun?.mode === 'concurrency' ? extractConcurrencyHeader(selectedRun.header) : null
  const selectedTrimmedNotice = selectedSingleHeader?.evidence_trimmed
    ? formatTrimmedEvidenceNotice(selectedSingleHeader.trimmed_counts)
    : selectedConcurrencyHeader?.evidence_trimmed
      ? formatConcurrencyTrimmedEvidenceNotice(selectedConcurrencyHeader.trimmed_counts)
      : ''
  const selectedRevisionStatus = selectedRun ? classifySavedRunRevision(selectedRun, revisionCtx) : 'unknown'
  const selectedOutcomeLabel = selectedRun ? formatSavedRunOutcomeLabel(selectedRun.outcome) : 'Passed'
  const selectedOutcomeClass = selectedOutcomeLabel.toLowerCase()
  const selectedIsActive = Boolean(selectedRun && activeRunId === selectedRun.id)
  const selectedIsBusy = Boolean(
    selectedRun && (
      confirmDeleteId === selectedRun.id ||
      openingRunId === selectedRun.id ||
      isDeletingRun(selectedRun.id) ||
      isExportingFormat(selectedRun.id, 'json') ||
      isExportingFormat(selectedRun.id, 'csv')
    ),
  )

  return (
    <section ref={workspaceRef} className="debug-saved-runs-workspace" aria-label="Saved debug runs">
      <header className="debug-saved-runs-header">
        <div className="debug-saved-runs-heading">
          <h2 ref={headingRef} tabIndex={-1}>Saved runs</h2>
          <p className="debug-saved-runs-subtitle">
            {scriptId
              ? `${runs.length} of ${MAX_SAVED_RUNS_PER_SCRIPT} saved · Retained for 90 days`
              : 'Save this script to keep up to 20 debug runs for 90 days.'}
          </p>
        </div>
        {scriptId && onRefresh && (
          <div className="debug-saved-runs-header-actions">
            <button
              ref={refreshBtnRef}
              type="button"
              className="btn btn-secondary btn-sm"
              disabled={loading}
              onClick={() => {
                const token = ++focusTokenRef.current
                pendingFocusRef.current = { kind: 'after-refresh', token, sawLoading: false }
                setActionError('')
                onRefresh()
              }}
            >
              {loading ? 'Refreshing…' : 'Refresh'}
            </button>
          </div>
        )}
      </header>

      {activeRun && (
        <div className="debug-saved-runs-active-banner" role="status">
          <div className="debug-saved-runs-active-copy">
            <span className="ux-type-chip ux-type-chip--accent">Opened</span>
            <span>Viewing saved run: <strong>{activeRun.name}</strong></span>
          </div>
          <div className="debug-saved-runs-active-actions">
            {onOpenActiveSummary && (
              <button type="button" className="btn btn-secondary btn-sm" onClick={onOpenActiveSummary}>
                View summary
              </button>
            )}
            {onCloseActiveRun && (
              <button
                type="button"
                className="btn btn-ghost btn-sm"
                onClick={() => {
                  const token = ++focusTokenRef.current
                  pendingFocusRef.current = { kind: 'after-close-active', token, runId: activeRun.id, source: 'banner' }
                  onCloseActiveRun()
                }}
              >
                Close saved run
              </button>
            )}
          </div>
        </div>
      )}

      {!canEdit && scriptId && (
        <p className="debug-saved-runs-viewer-note">
          Project editors can open, export, or delete saved runs.
        </p>
      )}

      {error && <p className="error-message" role="alert">{error}</p>}
      {actionError && <p className="error-message" role="alert">{actionError}</p>}

      {!scriptId ? (
        <EmptyState
          title="Save this script to keep debug runs."
          hint="Stored scripts can retain up to 20 single-user and multi-VUser debug snapshots for 90 days. Export is still available from the Summary tab."
        />
      ) : loading && runs.length === 0 ? (
        <LoadingState what="saved debug runs" />
      ) : !error && runs.length === 0 ? (
        <EmptyState
          title="No saved debug runs yet."
          hint="Run a single-user or multi-VUser debug session, then click Save run on the Summary tab to keep a snapshot for 90 days."
        />
      ) : runs.length > 0 && (
        <>
          <div className="debug-saved-runs-toolbar" role="search" aria-label="Filter saved debug runs">
            <div className="debug-saved-runs-field debug-saved-runs-field--search">
              <label htmlFor={searchId}>Find saved run</label>
              <input
                ref={searchInputRef}
                id={searchId}
                type="search"
                autoComplete="off"
                placeholder="Name, note, creator, protocol, or revision"
                value={filter.query}
                onChange={event => {
                  focusTokenRef.current += 1
                  pendingFocusRef.current = null
                  setFilter(prev => ({ ...prev, query: event.target.value }))
                }}
              />
            </div>
            <div className="debug-saved-runs-field">
              <label htmlFor={outcomeId}>Outcome</label>
              <select
                id={outcomeId}
                value={filter.outcome}
                onChange={event => {
                  focusTokenRef.current += 1
                  pendingFocusRef.current = null
                  setFilter(prev => ({ ...prev, outcome: event.target.value as SavedRunFilterState['outcome'] }))
                }}
              >
                <option value="all">All ({runs.length})</option>
                <option value="passed">Passed ({outcomeCounts.passed})</option>
                <option value="failed">Failed ({outcomeCounts.failed})</option>
                <option value="stopped">Stopped ({outcomeCounts.stopped})</option>
              </select>
            </div>
            <div className="debug-saved-runs-field">
              <label htmlFor={modeId}>Mode</label>
              <select
                id={modeId}
                value={filter.mode}
                onChange={event => {
                  focusTokenRef.current += 1
                  pendingFocusRef.current = null
                  setFilter(prev => ({ ...prev, mode: event.target.value as SavedRunFilterState['mode'] }))
                }}
              >
                <option value="all">All modes</option>
                <option value="script_debug">1 VUser</option>
                <option value="concurrency">Multi-VUser</option>
              </select>
            </div>
            <div className="debug-saved-runs-field">
              <label htmlFor={revisionId}>Revision</label>
              <select
                id={revisionId}
                value={filter.revision}
                onChange={event => {
                  focusTokenRef.current += 1
                  pendingFocusRef.current = null
                  setFilter(prev => ({ ...prev, revision: event.target.value as SavedRunFilterState['revision'] }))
                }}
              >
                <option value="all">All revisions</option>
                <option value="current">Matches current script</option>
              </select>
            </div>
            {hasActiveFilters && (
              <button
                type="button"
                className="btn btn-ghost btn-sm"
                onClick={() => {
                  const token = ++focusTokenRef.current
                  pendingFocusRef.current = { kind: 'after-clear-filters', token }
                  setFilter(DEFAULT_SAVED_RUN_FILTER)
                }}
              >
                Clear filters
              </button>
            )}
          </div>

          <p className="sr-only" role="status" aria-live="polite">{sortAnnouncement}</p>

          {filteredRuns.length === 0 ? (
            <EmptyState
              compact
              title="No saved runs match these filters."
              hint="Adjust the search query or filters to view other retained runs."
              action={(
                <button
                  type="button"
                  className="btn btn-secondary btn-sm"
                  onClick={() => {
                    const token = ++focusTokenRef.current
                    pendingFocusRef.current = { kind: 'after-clear-filters', token }
                    setFilter(DEFAULT_SAVED_RUN_FILTER)
                  }}
                >
                  Clear filters
                </button>
              )}
            />
          ) : (
            <div className="debug-saved-runs-body">
              <div
                className="debug-saved-runs-table-wrap"
                tabIndex={0}
                role="region"
                aria-labelledby={tableCaptionId}
              >
                <table className="debug-saved-runs-table" data-table-pagination="off">
                  <caption id={tableCaptionId} className="sr-only">
                    Saved debug runs for this script
                  </caption>
                  <thead>
                    <tr>
                      {renderSortableHeader('name', 'Run')}
                      {renderSortableHeader('outcome', 'Outcome')}
                      {renderSortableHeader('mode', 'Mode')}
                      <th scope="col">Summary</th>
                      <th scope="col">Revision</th>
                      {renderSortableHeader('duration', 'Duration')}
                      {renderSortableHeader('created_at', 'Saved')}
                      {canEdit && <th scope="col">Actions</th>}
                    </tr>
                  </thead>
                  <tbody>
                    {filteredRuns.map(run => {
                      const singleHeader = run.mode === 'script_debug' ? extractSingleUserHeader(run.header) : null
                      const concurrencyHeader = run.mode === 'concurrency' ? extractConcurrencyHeader(run.header) : null
                      const isTrimmed = Boolean(singleHeader?.evidence_trimmed || concurrencyHeader?.evidence_trimmed)
                      const outcomeLabel = formatSavedRunOutcomeLabel(run.outcome)
                      const outcomeClass = outcomeLabel.toLowerCase()
                      const revisionStatus = classifySavedRunRevision(run, revisionCtx)
                      const revisionLabel = formatSavedRunRevisionLabel(revisionStatus)
                      const isActive = activeRunId === run.id
                      const isSelected = selectedRun?.id === run.id
                      const isConfirming = confirmDeleteId === run.id
                      const exportingJson = isExportingFormat(run.id, 'json')
                      const exportingCsv = isExportingFormat(run.id, 'csv')
                      const isDeleting = isDeletingRun(run.id)
                      const isBusy =
                        openingRunId === run.id ||
                        isDeleting ||
                        exportingJson ||
                        exportingCsv
                      const canOpenRow = canEdit && (run.mode === 'script_debug' || run.mode === 'concurrency')

                      return (
                        <tr
                          key={run.id}
                          className="debug-saved-run-item"
                          data-saved-run-id={run.id}
                          data-active={isActive ? 'true' : undefined}
                          data-selected={isSelected ? 'true' : undefined}
                          onClick={() => {
                            focusTokenRef.current += 1
                            pendingFocusRef.current = null
                            setSelectedRunId(run.id)
                          }}
                        >
                          <th scope="row" className="debug-saved-run-row-name-cell">
                            <button
                              ref={el => { selectTriggerRefs.current[run.id] = el }}
                              type="button"
                              className="debug-saved-run-select-btn"
                              title={run.name}
                              aria-pressed={isSelected}
                              onClick={event => {
                                event.stopPropagation()
                                focusTokenRef.current += 1
                                pendingFocusRef.current = null
                                setSelectedRunId(run.id)
                              }}
                            >
                              <span className="debug-saved-run-name-text">{run.name}</span>
                            </button>
                            {(isActive || isTrimmed) && (
                              <div className="debug-saved-run-subchips">
                                {isActive && <span className="ux-type-chip ux-type-chip--accent">Opened</span>}
                                {isTrimmed && <span className="ux-type-chip ux-type-chip--changed">Trimmed</span>}
                              </div>
                            )}
                            {run.note && <p className="debug-saved-run-note-snippet" title={run.note}>{run.note}</p>}
                          </th>
                          <td data-label="Outcome">
                            <span className={`debug-saved-run-outcome outcome-${outcomeClass}`}>{outcomeLabel}</span>
                          </td>
                          <td data-label="Mode">
                            <span className="ux-type-chip">{formatSavedRunKindLabel(run)}</span>
                          </td>
                          <td data-label="Summary">{formatSavedRunMetricsSummary(run)}</td>
                          <td data-label="Revision">
                            <span className={`debug-saved-run-revision-pill rev-${revisionStatus}`}>
                              {revisionStatus === 'current'
                                ? 'Current'
                                : revisionStatus === 'modified'
                                  ? 'Edited'
                                  : revisionStatus === 'older'
                                    ? 'Earlier'
                                    : 'Unknown'}
                            </span>
                            <span className="sr-only"> {revisionLabel}</span>
                          </td>
                          <td data-label="Duration" className="debug-saved-run-num">
                            {formatSavedRunDuration(savedRunDurationMs(run))}
                          </td>
                          <td data-label="Saved" className="debug-saved-run-date">
                            {formatDisplayDateTime(run.created_at, { milliseconds: false })}
                          </td>
                          {canEdit && (
                            <td
                              data-label="Actions"
                              className="debug-saved-run-actions-cell"
                              onClick={event => event.stopPropagation()}
                            >
                              <div className="debug-saved-run-actions">
                                {canOpenRow && (
                                  <button
                                    ref={el => { actionTriggerRefs.current[`row-open:${run.id}`] = el }}
                                    type="button"
                                    className="btn btn-secondary btn-sm"
                                    aria-label={`Open ${run.name}`}
                                    disabled={isBusy || isConfirming}
                                    onClick={() => { void handleOpen(run, `row-open:${run.id}`) }}
                                  >
                                    {openingRunId === run.id ? 'Opening…' : 'Open'}
                                  </button>
                                )}
                                {onExportRun && (
                                  <button
                                    ref={el => { actionTriggerRefs.current[`row-json:${run.id}`] = el }}
                                    type="button"
                                    className="btn btn-ghost btn-sm"
                                    aria-label={`JSON export for ${run.name}`}
                                    disabled={isBusy || isConfirming}
                                    onClick={() => { void handleExport(run, 'json', `row-json:${run.id}`) }}
                                  >
                                    {exportingJson ? 'Exporting…' : 'JSON'}
                                  </button>
                                )}
                                {onExportRun && run.mode === 'concurrency' && (
                                  <button
                                    ref={el => { actionTriggerRefs.current[`row-csv:${run.id}`] = el }}
                                    type="button"
                                    className="btn btn-ghost btn-sm"
                                    aria-label={`CSV export for ${run.name}`}
                                    disabled={isBusy || isConfirming}
                                    onClick={() => { void handleExport(run, 'csv', `row-csv:${run.id}`) }}
                                  >
                                    {exportingCsv ? 'Exporting…' : 'CSV'}
                                  </button>
                                )}
                                {isConfirming ? (
                                  <div className="debug-saved-run-confirm" role="group" aria-label={`Confirm delete ${run.name}`}>
                                    <button
                                      type="button"
                                      className="btn btn-danger btn-sm"
                                      aria-label={`Confirm delete ${run.name}`}
                                      disabled={isBusy}
                                      onClick={() => { void handleConfirmDelete(run) }}
                                    >
                                      {isDeleting ? 'Deleting…' : 'Confirm delete'}
                                    </button>
                                    <button
                                      ref={el => { cancelTriggerRefs.current[run.id] = el }}
                                      type="button"
                                      className="btn btn-ghost btn-sm"
                                      aria-label={`Cancel delete ${run.name}`}
                                      disabled={isBusy}
                                      onClick={() => {
                                        const token = ++focusTokenRef.current
                                        pendingFocusRef.current = { kind: 'delete-trigger', token, runId: run.id }
                                        setConfirmDeleteId(null)
                                      }}
                                    >
                                      Cancel
                                    </button>
                                  </div>
                                ) : (
                                  <button
                                    ref={el => { deleteTriggerRefs.current[run.id] = el }}
                                    type="button"
                                    className="btn btn-ghost btn-sm"
                                    aria-label={`Delete ${run.name}`}
                                    disabled={isBusy}
                                    onClick={() => {
                                      const token = ++focusTokenRef.current
                                      pendingFocusRef.current = { kind: 'confirm-cancel', token, runId: run.id }
                                      setActionError('')
                                      setConfirmDeleteId(run.id)
                                    }}
                                  >
                                    {isDeleting ? 'Deleting…' : 'Delete'}
                                  </button>
                                )}
                              </div>
                            </td>
                          )}
                        </tr>
                      )
                    })}
                  </tbody>
                </table>
              </div>

              {selectedRun && (
                <aside className="debug-saved-run-detail" aria-label="Selected run details">
                  <div className="debug-saved-run-detail-head">
                    <p className="debug-saved-run-detail-kicker">Selected run details</p>
                    <h3>{selectedRun.name}</h3>
                    <div className="debug-saved-run-badges">
                      <span className="ux-type-chip">{formatSavedRunKindLabel(selectedRun)}</span>
                      <span className={`debug-saved-run-outcome outcome-${selectedOutcomeClass}`}>{selectedOutcomeLabel}</span>
                      <span className={`debug-saved-run-revision-pill rev-${selectedRevisionStatus}`}>
                        {formatSavedRunRevisionLabel(selectedRevisionStatus)}
                      </span>
                      {selectedIsActive && <span className="ux-type-chip ux-type-chip--accent">Opened</span>}
                    </div>
                  </div>

                  <p className={`debug-saved-run-detail-note${selectedRun.note ? '' : ' empty'}`}>
                    {selectedRun.note || 'No note recorded.'}
                  </p>

                  {selectedTrimmedNotice && (
                    <p className="warning-message" role="status">{selectedTrimmedNotice}</p>
                  )}

                  <dl className="debug-saved-run-detail-list">
                    <dt>Metrics</dt>
                    <dd>{formatSavedRunMetricsSummary(selectedRun)}</dd>
                    <dt>Protocol</dt>
                    <dd>{selectedRun.protocol || 'http'}</dd>
                    <dt>Duration</dt>
                    <dd>{formatSavedRunDuration(savedRunDurationMs(selectedRun))}</dd>
                    {selectedRun.stop_mode && (
                      <>
                        <dt>Stop condition</dt>
                        <dd>{selectedRun.stop_mode}</dd>
                      </>
                    )}
                    <dt>Saved by</dt>
                    <dd>{selectedRun.created_by || 'Not recorded'}</dd>
                    <dt>Saved at</dt>
                    <dd>{formatDisplayDateTime(selectedRun.created_at, { milliseconds: false })}</dd>
                    <dt>Run window</dt>
                    <dd>
                      {formatDisplayDateTime(selectedRun.started_at, { milliseconds: false })}
                      {selectedRun.completed_at ? ` – ${formatDisplayDateTime(selectedRun.completed_at, { milliseconds: false })}` : ''}
                    </dd>
                    <dt>Expires</dt>
                    <dd>
                      {formatDisplayDateTime(selectedRun.expires_at, { milliseconds: false })}
                      {(() => {
                        const rel = formatSavedRunExpiry(selectedRun.expires_at)
                        return rel ? ` (${rel})` : ''
                      })()}
                    </dd>
                    <dt>Snapshot size</dt>
                    <dd>{formatSavedRunBytes(selectedRun.evidence_bytes)}</dd>
                    <dt>Script revision</dt>
                    <dd>{selectedRun.script_content_revision || 'Not recorded'}</dd>
                  </dl>

                  {canEdit && (
                    <div className="debug-saved-run-detail-actions">
                      {selectedIsActive && onOpenActiveSummary ? (
                        <button type="button" className="btn btn-primary btn-sm" onClick={onOpenActiveSummary}>
                          View summary
                        </button>
                      ) : (selectedRun.mode === 'script_debug' || selectedRun.mode === 'concurrency') && (
                        <button
                          ref={el => { actionTriggerRefs.current[`detail-open:${selectedRun.id}`] = el }}
                          type="button"
                          className="btn btn-primary btn-sm"
                          aria-label={`Open in summary: ${selectedRun.name}`}
                          disabled={selectedIsBusy}
                          onClick={() => { void handleOpen(selectedRun, `detail-open:${selectedRun.id}`) }}
                        >
                          {openingRunId === selectedRun.id ? 'Opening…' : 'Open in summary'}
                        </button>
                      )}
                      {selectedIsActive && onCloseActiveRun && (
                        <button
                          type="button"
                          className="btn btn-ghost btn-sm"
                          onClick={() => {
                            const token = ++focusTokenRef.current
                            pendingFocusRef.current = { kind: 'after-close-active', token, runId: selectedRun.id, source: 'detail' }
                            onCloseActiveRun()
                          }}
                        >
                          Close saved run
                        </button>
                      )}
                      {onExportRun && (
                        <button
                          ref={el => { actionTriggerRefs.current[`detail-json:${selectedRun.id}`] = el }}
                          type="button"
                          className="btn btn-secondary btn-sm"
                          aria-label={`Export JSON for ${selectedRun.name}`}
                          disabled={selectedIsBusy}
                          onClick={() => { void handleExport(selectedRun, 'json', `detail-json:${selectedRun.id}`) }}
                        >
                          {isExportingFormat(selectedRun.id, 'json') ? 'Exporting…' : 'Export JSON'}
                        </button>
                      )}
                      {onExportRun && selectedRun.mode === 'concurrency' && (
                        <button
                          ref={el => { actionTriggerRefs.current[`detail-csv:${selectedRun.id}`] = el }}
                          type="button"
                          className="btn btn-secondary btn-sm"
                          aria-label={`Export CSV for ${selectedRun.name}`}
                          disabled={selectedIsBusy}
                          onClick={() => { void handleExport(selectedRun, 'csv', `detail-csv:${selectedRun.id}`) }}
                        >
                          {isExportingFormat(selectedRun.id, 'csv') ? 'Exporting…' : 'Export CSV'}
                        </button>
                      )}
                    </div>
                  )}
                </aside>
              )}
            </div>
          )}
        </>
      )}
    </section>
  )
}
