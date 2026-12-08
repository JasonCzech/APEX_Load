import DialogLayer from './ux/DialogLayer'
import { settingsHref } from './settingsNavigation'
import { useCallback, useEffect, useId, useLayoutEffect, useMemo, useRef, useState } from 'react'

import { useScriptApi } from '../hooks/api/useScriptApi'
import { useCapacityApi } from '../hooks/api/useCapacityApi'
import { useFleetApi } from '../hooks/api/useFleetApi'
import { ApiError } from '../hooks/apiClient'
import { useNavigationGuard, useNavigationGuardRunner, type NavigationGuard } from '../hooks/NavigationGuardProvider'
import { useModalDialog } from '../hooks/useModalDialog'
import { CapacityTimeslot, FleetPool } from '../types'
import { confirmAction } from './ux/confirmAction'
import { listAllFleetPools } from './fleetCatalogModel'
import { listAllCapacityTimeslots } from './schedulingCatalogModel'
import { zonedLocalToISO } from './timeslotTimezoneModel'
import './parityPanels.css'
import TimezoneSelect from './ux/TimezoneSelect'
import { formatDateTime as formatDisplayDateTime } from '../utils/dateTime'
import LoadingState from './ux/LoadingState'
import EmptyState from './ux/EmptyState'

interface Props {
  projectId?: string
  canManage?: boolean
  currentHash?: string
  onSummaryChange?: (summary: { total: number; approved: number; pending: number; loading: boolean; error: string; noProject?: boolean }) => void
}

function approvalPill(state: string): string {
  switch (state) {
    case 'approved':
      return 'pp-pill pp-pill-success'
    case 'rejected':
      return 'pp-pill pp-pill-danger'
    default:
      return 'pp-pill pp-pill-warning'
  }
}

// Reservation windows are rendered in the slot's own IANA zone so the printed
// wall-clock agrees with the zone name shown next to it.
function fmt(value?: string, timezone?: string): string {
  return formatDisplayDateTime(value, { timeZone: timezone })
}

function buildSlotLabelMap(
  slots: CapacityTimeslot[],
  canManage: boolean,
  getPoolName: (id: string) => string,
): Map<string, { windowLabel: string; actionLabel: string }> {
  const windows = slots.map(s => `${fmt(s.start_at, s.timezone)} → ${fmt(s.end_at, s.timezone)}`)
  const windowCounts = new Map<string, number>()
  for (const win of windows) {
    windowCounts.set(win, (windowCounts.get(win) ?? 0) + 1)
  }
  const qualified = slots.map((s, index) => {
    const windowLabel = windows[index]
    const poolQualifier = s.requested_capacity?.pool_id
      ? (canManage ? getPoolName(s.requested_capacity.pool_id) : 'fleet pool')
      : ''
    const contextQualifier = [poolQualifier, s.scenario_id || ''].filter(Boolean).join(' · ')
    const needsQualifier = (windowCounts.get(windowLabel) ?? 0) > 1 || windowLabel === '— → —'
    const baseLabel = needsQualifier && contextQualifier ? `${windowLabel} (${contextQualifier})` : windowLabel
    return { id: s.id, windowLabel, baseLabel, needsQualifier }
  })
  const qualifiedCounts = new Map<string, number>()
  for (const entry of qualified) {
    qualifiedCounts.set(entry.baseLabel, (qualifiedCounts.get(entry.baseLabel) ?? 0) + 1)
  }
  return new Map(qualified.map(entry => {
    const actionLabel =
      ((qualifiedCounts.get(entry.baseLabel) ?? 0) > 1 || (entry.needsQualifier && entry.baseLabel === entry.windowLabel)) &&
      entry.baseLabel !== entry.id
        ? `${entry.baseLabel} (${entry.id})`
        : entry.baseLabel
    return [entry.id, { windowLabel: entry.windowLabel, actionLabel }]
  }))
}

type Draft = {
  scenario_id: string
  start_local: string
  end_local: string
  timezone: string
  generators: string
  vusers: string
  pool_id: string
	baseline: string
}

type DraftFields = Omit<Draft, 'baseline'>

function draftSnapshot(draft: DraftFields | Draft): string {
	const fields = { ...draft } as Partial<Draft>
	delete fields.baseline
	return JSON.stringify(fields)
}

function withDraftBaseline(fields: DraftFields): Draft {
	return { ...fields, baseline: draftSnapshot(fields) }
}

function emptyDraft(): Draft {
  let tz = 'UTC'
  try {
    tz = Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC'
  } catch {
    tz = 'UTC'
  }
	return withDraftBaseline({ scenario_id: '', start_local: '', end_local: '', timezone: tz, generators: '', vusers: '', pool_id: '' })
}

export default function TimeslotsPanel({ projectId, canManage = false, currentHash, onSummaryChange }: Props) {
  const onSummaryChangeRef = useRef(onSummaryChange)
  onSummaryChangeRef.current = onSummaryChange
  const api = useCapacityApi()
  const { listScenarios } = useScriptApi()
  const [scenarios, setScenarios] = useState<{ id: string; name: string }[]>([])
  const [scenarioError, setScenarioError] = useState('')
  useEffect(() => {
    let current = true
    setScenarios([])
    if (projectId) listScenarios(projectId).then(result => { if (current) { setScenarios(result.scenarios || []); setScenarioError('') } }).catch(() => { if (current) setScenarioError('Scenario catalog unavailable. You can book capacity without a scenario.') })
    return () => { current = false }
  }, [projectId, listScenarios])
  const fleetApi = useFleetApi()
	const { runGuarded } = useNavigationGuardRunner()
  const [timeslots, setTimeslots] = useState<CapacityTimeslot[]>([])
  const [pools, setPools] = useState<FleetPool[]>([])
  const [loading, setLoading] = useState(false)
  const [hasLoadedOnce, setHasLoadedOnce] = useState(false)
  const [listError, setListError] = useState('')
  const [error, setError] = useState<string | null>(null)
  const [draft, setDraft] = useState<Draft | null>(null)
  const [draftValidation, setDraftValidation] = useState({ startDirty: false, startTouched: false, endDirty: false, endTouched: false, submitAttempted: false })
  const [availability, setAvailability] = useState<string | null>(null)
  const [availabilityError, setAvailabilityError] = useState(false)
  const [bindFor, setBindFor] = useState<{ slot: CapacityTimeslot; testId: string; dirty: boolean; touched: boolean; submitAttempted: boolean } | null>(null)
  const [conflictOverride, setConflictOverride] = useState<{ slot: CapacityTimeslot; reason: string; dirty: boolean; touched: boolean; submitAttempted: boolean; error: string | null } | null>(null)
  const [busy, setBusy] = useState(false)
  const scopeRef = useRef({ projectId, generation: 0 })
  const loadGenerationRef = useRef(0)
  if (scopeRef.current.projectId !== projectId) {
    scopeRef.current = { projectId, generation: scopeRef.current.generation + 1 }
  }
  const isCurrentScope = useCallback((scope: { projectId?: string; generation: number }) => (
    scopeRef.current.projectId === scope.projectId && scopeRef.current.generation === scope.generation
  ), [])
  const draftDialogRef = useRef<HTMLDivElement | null>(null)
  const startInputRef = useRef<HTMLInputElement | null>(null)
  const endInputRef = useRef<HTMLInputElement | null>(null)
  const generatorsInputRef = useRef<HTMLInputElement | null>(null)
  const bindDialogRef = useRef<HTMLDivElement | null>(null)
  const bindTestInputRef = useRef<HTMLInputElement | null>(null)
  const conflictDialogRef = useRef<HTMLDivElement | null>(null)
  const conflictReasonRef = useRef<HTMLTextAreaElement | null>(null)
  const reservationTitleId = useId()
  const bindTitleId = useId()
  const bindErrorId = useId()
  const conflictTitleId = useId()
  const conflictReasonErrorId = useId()

	const discardDraft = useCallback(() => {
		setDraft(null)
		setDraftValidation({ startDirty: false, startTouched: false, endDirty: false, endTouched: false, submitAttempted: false })
		setAvailability(null)
		setAvailabilityError(false)
		setError(null)
	}, [])
	const discardBind = useCallback(() => {
		setBindFor(null)
		setError(null)
	}, [])
	const closeDraft = useCallback(() => runGuarded(discardDraft), [discardDraft, runGuarded])
	const closeBind = useCallback(() => runGuarded(discardBind), [discardBind, runGuarded])
	const closeConflictOverride = useCallback(() => { if (!busy) setConflictOverride(null) }, [busy])
  useModalDialog({
    dialogRef: draftDialogRef,
    enabled: Boolean(draft),
    initialFocusRef: startInputRef,
		onClose: busy ? undefined : closeDraft,
  })
  useModalDialog({
    dialogRef: bindDialogRef,
    enabled: Boolean(bindFor),
    initialFocusRef: bindTestInputRef,
		onClose: busy ? undefined : closeBind,
  })
  useModalDialog({
    dialogRef: conflictDialogRef,
    enabled: Boolean(conflictOverride),
    initialFocusRef: conflictReasonRef,
    onClose: busy ? undefined : closeConflictOverride,
  })

  useLayoutEffect(() => {
    loadGenerationRef.current += 1
    setTimeslots([])
    setLoading(false)
    setHasLoadedOnce(false)
    setListError('')
    setError(null)
    setDraft(null)
    setDraftValidation({ startDirty: false, startTouched: false, endDirty: false, endTouched: false, submitAttempted: false })
    setAvailability(null)
    setAvailabilityError(false)
    setBindFor(null)
    setConflictOverride(null)
    setBusy(false)
  }, [projectId])

  const load = useCallback(async () => {
    const scope = { ...scopeRef.current }
    const requestGeneration = ++loadGenerationRef.current
    if (!projectId) {
      if (isCurrentScope(scope)) {
        setTimeslots([])
        setListError('')
        setHasLoadedOnce(false)
      }
      return
    }
    setLoading(true)
    setListError('')
    try {
      const nextTimeslots = await listAllCapacityTimeslots(api.listTimeslots, projectId)
      if (!isCurrentScope(scope) || requestGeneration !== loadGenerationRef.current) return
      setTimeslots(nextTimeslots)
    } catch (err) {
      if (!isCurrentScope(scope) || requestGeneration !== loadGenerationRef.current) return
      setListError(err instanceof ApiError ? err.message : 'Failed to load timeslots.')
    } finally {
      if (isCurrentScope(scope) && requestGeneration === loadGenerationRef.current) {
        setLoading(false)
        setHasLoadedOnce(true)
      }
    }
  }, [api, isCurrentScope, projectId])

  useEffect(() => {
    void load()
  }, [load])

  const timeslotTotal = timeslots.length
  const timeslotApproved = timeslots.filter(s => s.approval_state === 'approved').length
  const timeslotPending = timeslots.filter(s => s.approval_state === 'pending').length
  const summaryLoading = Boolean(projectId) && !hasLoadedOnce && !listError
  useEffect(() => {
    onSummaryChangeRef.current?.({
      total: timeslotTotal,
      approved: timeslotApproved,
      pending: timeslotPending,
      loading: summaryLoading,
      error: listError,
      noProject: !projectId,
    })
  }, [listError, projectId, summaryLoading, timeslotApproved, timeslotPending, timeslotTotal])

  // Fleet pools power the optional pool-scoping selector (reserve within one pool's
  // capacity envelope instead of the global pool). Pools are an administrator's
  // view, as reserving is, so others are not asked for a list they are refused.
  useEffect(() => {
    if (!canManage) {
      setPools([])
      return undefined
    }
    let cancelled = false
    listAllFleetPools(fleetApi.listFleetPools).then(nextPools => {
      if (!cancelled) setPools(nextPools)
    }).catch(() => {
      if (!cancelled) setPools([])
    })
    return () => { cancelled = true }
  }, [canManage, fleetApi])

  const poolName = useCallback((id?: string) => {
    if (!id) return ''
    return pools.find(p => p.id === id)?.name || id
  }, [pools])
	const applyCommittedTimeslot = useCallback((saved: CapacityTimeslot) => {
		setTimeslots(current => {
			const existing = current.find(timeslot => timeslot.id === saved.id)
			const committed = existing ? { ...existing, ...saved } : saved
			return [...current.filter(timeslot => timeslot.id !== saved.id), committed]
		})
	}, [])

  const draftValid = useMemo(
    () => Boolean(draft && (() => {
      const start = zonedLocalToISO(draft.start_local, draft.timezone)
      const end = zonedLocalToISO(draft.end_local, draft.timezone)
      return start && end && new Date(start) < new Date(end)
    })()),
    [draft],
  )
  // Say why booking is unavailable next to the fields, not just by disabling buttons.
  const draftStartError = draft && (draftValidation.startTouched || draftValidation.submitAttempted) && !draft.start_local ? 'Start is required.' : ''
  const draftEndError = draft && (draftValidation.endTouched || draftValidation.submitAttempted) && !draft.end_local ? 'End is required.' : ''
  const draftRangeError = draft && draft.start_local && draft.end_local && !draftValid ? 'End must be after Start.' : ''
  const draftGeneratorsError = draft && draft.generators !== '' && !(Number.isInteger(Number(draft.generators)) && Number(draft.generators) >= 1) ? 'Enter a whole number of generators, 1 or more.' : ''
  const bindError = bindFor && (bindFor.touched || bindFor.submitAttempted) && !bindFor.testId.trim() ? 'Enter a test id.' : ''
  const conflictReasonError = conflictOverride && (conflictOverride.touched || conflictOverride.submitAttempted) && !conflictOverride.reason.trim() ? 'Enter an override reason.' : ''
  const reservationActionDisabled = !canManage || !projectId
  const reservationActionTitle = !canManage
    ? 'Admin access required to create reservations'
    : projectId ? undefined : 'Select a project'

  const checkAvailability = useCallback(async () => {
    if (!draft || !projectId || !draftValid) return
    const scope = { ...scopeRef.current }
    setBusy(true)
    setAvailability(null)
    setAvailabilityError(false)
    try {
      const res = await api.checkTimeslotAvailability({ project_id: projectId, start_at: zonedLocalToISO(draft.start_local, draft.timezone), end_at: zonedLocalToISO(draft.end_local, draft.timezone) })
      if (!isCurrentScope(scope)) return
      setAvailability(res.available ? 'Window is available — no conflicting reservations.' : res.summary || `${res.count} conflicting reservation(s) in this window.`)
    } catch (err) {
      if (isCurrentScope(scope)) {
        setAvailability(err instanceof ApiError ? err.message : 'Availability check failed.')
        setAvailabilityError(true)
      }
    } finally {
      if (isCurrentScope(scope)) setBusy(false)
    }
  }, [api, draft, draftValid, isCurrentScope, projectId])

	const submitDraft = useCallback(async (): Promise<boolean> => {
		setDraftValidation(v => ({ ...v, submitAttempted: true }))
		if (!draft || !projectId || !draftValid || draftGeneratorsError) return false
    const scope = { ...scopeRef.current }
    setBusy(true)
    setError(null)
    const requested =
      draft.generators || draft.vusers || draft.pool_id
        ? {
            generators: draft.generators ? Number(draft.generators) : undefined,
            vusers: draft.vusers ? Number(draft.vusers) : undefined,
            pool_id: draft.pool_id || undefined,
          }
        : undefined
    try {
			const saved = await api.createTimeslot({
        project_id: projectId,
        scenario_id: draft.scenario_id.trim() || undefined,
        start_at: zonedLocalToISO(draft.start_local, draft.timezone),
        end_at: zonedLocalToISO(draft.end_local, draft.timezone),
        timezone: draft.timezone.trim() || undefined,
        requested_capacity: requested,
      })
			if (!isCurrentScope(scope)) return false
			applyCommittedTimeslot(saved)
      setDraft(null)
      setDraftValidation({ startDirty: false, startTouched: false, endDirty: false, endTouched: false, submitAttempted: false })
      setAvailability(null)
      setAvailabilityError(false)
      await load()
			return true
    } catch (err) {
      if (isCurrentScope(scope)) setError(err instanceof ApiError ? err.message : 'Failed to create timeslot.')
			return false
    } finally {
      if (isCurrentScope(scope)) setBusy(false)
    }
	}, [api, applyCommittedTimeslot, draft, draftGeneratorsError, draftValid, isCurrentScope, load, projectId])

  const act = useCallback(
		async (fn: () => Promise<unknown>, failMsg: string, applyCommitted?: (result: unknown) => void): Promise<boolean> => {
      const scope = { ...scopeRef.current }
      setBusy(true)
      setError(null)
      try {
				const result = await fn()
        if (!isCurrentScope(scope)) return false
				applyCommitted?.(result)
        await load()
        return true
      } catch (err) {
        if (isCurrentScope(scope)) setError(err instanceof ApiError ? err.message : failMsg)
        return false
      } finally {
        if (isCurrentScope(scope)) setBusy(false)
      }
    },
    [isCurrentScope, load],
  )

  // Reservations are named by their window: retyping an internal id added
  // friction without protecting anything a named confirmation does not.
  const deleteReservation = async (slot: CapacityTimeslot) => {
    const window = `${fmt(slot.start_at, slot.timezone)} → ${fmt(slot.end_at, slot.timezone)}${slot.timezone ? ` (${slot.timezone})` : ''}`
    if (!(await confirmAction(`Permanently delete the capacity reservation for ${window}?`, { title: 'Delete capacity reservation', confirmLabel: 'Delete reservation', destructive: true }))) return
    await act(
      () => api.deleteTimeslot(slot.id),
      'Failed to delete.',
      () => setTimeslots(current => current.filter(timeslot => timeslot.id !== slot.id)),
    )
  }

  const approveSlot = useCallback(async (slot: CapacityTimeslot) => {
    const scope = { ...scopeRef.current }
    setBusy(true)
    setError(null)
    try {
      const saved = await api.approveTimeslot(slot.id)
      if (!isCurrentScope(scope)) return
      applyCommittedTimeslot(saved)
      await load()
    } catch (err) {
      if (!isCurrentScope(scope)) return
      if (err instanceof ApiError && err.status === 409 && err.message.includes('conflict_override')) {
        setConflictOverride({ slot, reason: '', dirty: false, touched: false, submitAttempted: false, error: null })
        return
      }
      setError(err instanceof ApiError ? err.message : 'Failed to approve.')
    } finally {
      if (isCurrentScope(scope)) setBusy(false)
    }
  }, [api, applyCommittedTimeslot, isCurrentScope, load])

  const submitConflictOverride = useCallback(async () => {
    if (!conflictOverride || busy) return
    const reason = conflictOverride.reason.trim()
    setConflictOverride(c => (c ? { ...c, submitAttempted: true } : c))
    if (!reason) {
      conflictReasonRef.current?.focus()
      return
    }
    const targetSlot = conflictOverride.slot
    const scope = { ...scopeRef.current }
    setBusy(true)
    setError(null)
    setConflictOverride(c => (c ? { ...c, error: null } : c))
    try {
      const saved = await api.approveTimeslot(targetSlot.id, { conflict_override: true, reason })
      if (!isCurrentScope(scope)) return
      applyCommittedTimeslot(saved)
      setConflictOverride(null)
      await load()
    } catch (overrideErr) {
      if (isCurrentScope(scope)) {
        setConflictOverride(c => (c ? { ...c, error: overrideErr instanceof ApiError ? overrideErr.message : 'Failed to approve with override.' } : c))
      }
    } finally {
      if (isCurrentScope(scope)) setBusy(false)
    }
  }, [api, applyCommittedTimeslot, busy, conflictOverride, isCurrentScope, load])

	const submitBind = useCallback(async (): Promise<boolean> => {
		if (!bindFor || !bindFor.testId.trim()) return false
		const succeeded = await act(
			() => api.bindTimeslot(bindFor.slot.id, bindFor.testId.trim()),
			'Failed to bind timeslot.',
			result => applyCommittedTimeslot(result as CapacityTimeslot),
		)
    if (succeeded) setBindFor(null)
		return succeeded
	}, [act, api, applyCommittedTimeslot, bindFor])

	const draftDirty = Boolean(draft && draftSnapshot(draft) !== draft.baseline)
	const bindDirty = Boolean(bindFor?.testId.trim())
	const editorDirty = draftDirty || bindDirty
	const editorDirtyRef = useRef(editorDirty)
	editorDirtyRef.current = editorDirty
	const saveEditorRef = useRef<() => Promise<boolean>>(async () => false)
	saveEditorRef.current = async () => {
		if (draftDirty) return submitDraft()
		if (bindDirty) return submitBind()
		return true
	}
	const discardEditor = useCallback(() => {
		discardDraft()
		discardBind()
	}, [discardBind, discardDraft])
	const editorGuard = useMemo<NavigationGuard>(() => ({
		id: 'capacity-timeslot-draft',
		label: 'Capacity reservation editor',
		isDirty: () => editorDirtyRef.current,
		save: () => saveEditorRef.current(),
		discard: discardEditor,
	}), [discardEditor])
	useNavigationGuard(editorGuard, editorDirty)

  const slotLabels = buildSlotLabelMap(timeslots, canManage, poolName)

  return (
    <div className="pp-panel" data-monitor-help="monitoring.timeslots">
      <nav aria-label="Schedule configuration" className="settings-inline-actions timeslot-config-links">
        <a className="related-link" href={settingsHref('scheduling', currentHash)}>Schedule defaults</a>
        <a className="related-link" href={settingsHref('allocations', currentHash)}>Capacity commitments and standing allocations</a>
      </nav>
      <div className="pp-toolbar">
        <span className="pp-toolbar-title">
          {timeslots.length} reservation{timeslots.length === 1 ? '' : 's'} — scheduled capacity windows with approval. Standing allocations are managed separately in Settings.
        </span>
        <button
          type="button"
          className="btn btn-primary btn-sm"
          disabled={reservationActionDisabled}
          title={reservationActionTitle}
          onClick={() => { setDraft(emptyDraft()); setDraftValidation({ startDirty: false, startTouched: false, endDirty: false, endTouched: false, submitAttempted: false }); setAvailability(null); setAvailabilityError(false) }}
        >
          New booking
        </button>
      </div>

      {(error || listError) && <div className="pp-error" role="alert">{error || listError}</div>}

      {!projectId ? (
        <EmptyState title="No project selected." hint="Select a project to view its capacity reservations." />
      ) : loading ? (
        <LoadingState what="reservations" className="pp-loading" />
      ) : timeslots.length === 0 ? (
        <EmptyState title="No capacity reservations yet." hint="Reserve a future window of generator capacity for a planned run." />
      ) : (
        <div className="pp-list" tabIndex={0} role="region" aria-label="Capacity reservations">
          {timeslots.map(slot => {
            const labels = slotLabels.get(slot.id) ?? {
              windowLabel: `${fmt(slot.start_at, slot.timezone)} → ${fmt(slot.end_at, slot.timezone)}`,
              actionLabel: slot.id,
            }
            return (
            <div className="pp-row" key={slot.id}>
              <div className="pp-row-main">
                <div className="pp-row-title">
                  {labels.windowLabel}
                  <span className={approvalPill(slot.approval_state)}>{slot.approval_state}</span>
                  {slot.bound_test_id ? <span className="pp-pill pp-pill-info">bound</span> : null}
                </div>
                <div className="pp-row-meta">
                  {slot.timezone ? <span>{slot.timezone}</span> : null}
                  {slot.scenario_id ? <span>scenario: {slot.scenario_id}</span> : null}
                  {slot.requested_capacity?.generators ? <span>{slot.requested_capacity.generators} gen</span> : null}
                  {/* Pool names and settings are an administrator's; others see that the slot is pool-scoped. */}
                  {slot.requested_capacity?.pool_id ? canManage
                    ? <a className="related-link" href={settingsHref('pools', currentHash, slot.requested_capacity.pool_id)}>Pool: {poolName(slot.requested_capacity.pool_id)}</a>
                    : <span className="pp-pill pp-pill-muted" title={`Fleet pool ${slot.requested_capacity.pool_id}`}>in a fleet pool</span> : null}
                  {slot.conflict_summary ? <span>{slot.conflict_summary}</span> : null}
                </div>
              </div>
              {canManage && (
                <div className="pp-row-actions">
                  {slot.approval_state === 'pending' && (
                    <>
                      <button type="button" className="btn btn-secondary btn-sm" disabled={busy} aria-label={`Approve reservation ${labels.actionLabel}`} onClick={() => void approveSlot(slot)}>
                        Approve
                      </button>
												<button type="button" className="btn btn-ghost btn-sm" disabled={busy} aria-label={`Reject reservation ${labels.actionLabel}`} onClick={() => void act(
													() => api.rejectTimeslot(slot.id),
													'Failed to reject.',
													result => applyCommittedTimeslot(result as CapacityTimeslot),
												)}>
                        Reject
                      </button>
                    </>
                  )}
                  {slot.approval_state === 'approved' && !slot.bound_test_id && (
                    <button type="button" className="btn btn-secondary btn-sm" disabled={busy} aria-label={`Bind test to reservation ${labels.actionLabel}`} onClick={() => setBindFor({ slot, testId: '', dirty: false, touched: false, submitAttempted: false })}>
                      Bind test
                    </button>
                  )}
                  <button type="button" className="btn btn-danger btn-sm" disabled={busy} aria-label={`Delete reservation ${labels.actionLabel}`} onClick={() => void deleteReservation(slot)}>
                    Delete
                  </button>
                </div>
              )}
            </div>
            )
          })}
        </div>
      )}

      {draft && (
        <DialogLayer><div
          className="pp-modal-overlay"
          role="presentation"
          onPointerDown={event => {
            if (!busy && event.target === event.currentTarget) closeDraft()
          }}
        >
          <div ref={draftDialogRef} className="pp-modal" role="dialog" aria-modal="true" aria-labelledby={reservationTitleId}>
            <div className="pp-modal-header">
              <h3 id={reservationTitleId}>New scheduled booking</h3>
              <button type="button" className="btn btn-ghost btn-sm" onClick={closeDraft} disabled={busy}>Close</button>
            </div>
            <form
              noValidate
              onSubmit={event => {
                event.preventDefault()
                setDraftValidation(v => ({ ...v, submitAttempted: true }))
                if (!draft.start_local) {
                  startInputRef.current?.focus()
                  return
                }
                if (!draft.end_local || draftRangeError) {
                  endInputRef.current?.focus()
                  return
                }
                if (draftGeneratorsError) {
                  generatorsInputRef.current?.focus()
                  return
                }
                if (!busy) void submitDraft()
              }}
            >
              <div className="pp-modal-form">
                <div className="pp-field-row">
                  <label className="pp-field">
                    <span>Start</span>
                    <input
                      ref={startInputRef}
                      type="datetime-local"
                      value={draft.start_local}
                      aria-invalid={Boolean(draftStartError) || undefined}
                      aria-describedby={draftStartError ? 'timeslot-start-error' : undefined}
                      onBlur={() => setDraftValidation(v => (v.startDirty ? { ...v, startTouched: true } : v))}
                      onChange={e => {
                        setDraftValidation(v => ({ ...v, startDirty: true }))
                        setDraft(d => (d ? { ...d, start_local: e.target.value } : d))
                        setAvailability(null)
                        setAvailabilityError(false)
                      }}
                    />
                    {draftStartError && <small id="timeslot-start-error" className="pp-field-error" role="alert">{draftStartError}</small>}
                  </label>
                  <label className="pp-field">
                    <span>End</span>
                    <input
                      ref={endInputRef}
                      type="datetime-local"
                      value={draft.end_local}
                      aria-invalid={Boolean(draftEndError || draftRangeError) || undefined}
                      aria-describedby={draftRangeError ? 'timeslot-range-error' : draftEndError ? 'timeslot-end-error' : undefined}
                      onBlur={() => setDraftValidation(v => (v.endDirty ? { ...v, endTouched: true } : v))}
                      onChange={e => {
                        setDraftValidation(v => ({ ...v, endDirty: true }))
                        setDraft(d => (d ? { ...d, end_local: e.target.value } : d))
                        setAvailability(null)
                        setAvailabilityError(false)
                      }}
                    />
                    {draftEndError && <small id="timeslot-end-error" className="pp-field-error" role="alert">{draftEndError}</small>}
                  </label>
                </div>
                {draftRangeError && <p id="timeslot-range-error" className="field-error" role="alert">{draftRangeError}</p>}
                <div className="pp-field-row">
                  <label className="pp-field">
                    <span>Time zone</span>
                    <TimezoneSelect ariaLabel="Time zone" value={draft.timezone} onChange={timezone => setDraft(d => (d ? { ...d, timezone } : d))} />
                  </label>
                  <label className="pp-field">
                    <span>Scenario (optional)</span>
                    <select value={draft.scenario_id} onChange={e => setDraft(d => (d ? { ...d, scenario_id: e.target.value } : d))}><option value="">No scenario</option>{scenarios.map(scenario => <option key={scenario.id} value={scenario.id}>{scenario.name}</option>)}</select>{scenarioError && <span role="status">{scenarioError}</span>}
                  </label>
                </div>
                <div className="pp-field-row">
                  <label className="pp-field">
                    <span>Generators (optional)</span>
                    <input ref={generatorsInputRef} type="number" min={1} step={1} value={draft.generators} aria-invalid={Boolean(draftGeneratorsError) || undefined} aria-describedby="timeslot-generators-note" onChange={e => setDraft(d => (d ? { ...d, generators: e.target.value } : d))} />
                    <small id="timeslot-generators-note" className={draftGeneratorsError ? 'field-error' : 'field-advisory'} role={draftGeneratorsError ? 'alert' : undefined}>{draftGeneratorsError || 'Requests above the configured fleet go to an approver; Check availability shows conflicts.'}</small>
                  </label>
                  <label className="pp-field">
                    <span>VUsers (optional)</span>
                    <input type="number" min={0} value={draft.vusers} onChange={e => setDraft(d => (d ? { ...d, vusers: e.target.value } : d))} />
                  </label>
                </div>
                <label className="pp-field">
                  <span>Fleet pool (optional)</span>
                  <select value={draft.pool_id} onChange={e => setDraft(d => (d ? { ...d, pool_id: e.target.value } : d))}>
                    <option value="">Global capacity (any pool)</option>
                    {pools.map(pool => (
                      <option key={pool.id} value={pool.id}>
                        {pool.name}{pool.status && pool.status !== 'active' ? ` (${pool.status})` : ''}
                      </option>
                    ))}
                  </select>
                </label>
                <div className="pp-toolbar">
                  <button type="button" className="btn btn-ghost btn-sm" disabled={!draftValid || Boolean(draftGeneratorsError) || busy} onClick={() => void checkAvailability()}>
                    Check availability
                  </button>
                  {availability && (
                    <span
                      className="pp-muted"
                      role={availabilityError ? 'alert' : 'status'}
                      aria-live={availabilityError ? undefined : 'polite'}
                    >
                      {availability}
                    </span>
                  )}
                </div>
              </div>
              <div className="pp-modal-actions">
                <button type="button" className="btn btn-secondary" onClick={closeDraft} disabled={busy}>Cancel</button>
                <button type="submit" className="btn btn-primary" disabled={busy}>
                  {busy ? 'Reserving…' : 'Reserve'}
                </button>
              </div>
            </form>
          </div>
        </div></DialogLayer>
      )}

      {bindFor && (
        <DialogLayer><div
          className="pp-modal-overlay"
          role="presentation"
          onPointerDown={event => {
            if (!busy && event.target === event.currentTarget) closeBind()
          }}
        >
          <div ref={bindDialogRef} className="pp-modal" role="dialog" aria-modal="true" aria-labelledby={bindTitleId}>
            <div className="pp-modal-header">
              <h3 id={bindTitleId}>Bind a test to this reservation</h3>
              <button type="button" className="btn btn-ghost btn-sm" onClick={closeBind} disabled={busy}>Close</button>
            </div>
            <form
              noValidate
              onSubmit={event => {
                event.preventDefault()
                setBindFor(b => (b ? { ...b, submitAttempted: true } : b))
                if (!bindFor.testId.trim()) {
                  bindTestInputRef.current?.focus()
                  return
                }
                if (!busy) void submitBind()
              }}
            >
              <div className="pp-modal-form">
                <label className="pp-field">
                  <span>Test id</span>
                  <input
                    ref={bindTestInputRef}
                    value={bindFor.testId}
                    aria-invalid={Boolean(bindError) || undefined}
                    aria-describedby={bindError ? bindErrorId : undefined}
                    onBlur={() => setBindFor(b => (b && b.dirty ? { ...b, touched: true } : b))}
                    onChange={e => setBindFor(b => (b ? { ...b, testId: e.target.value, dirty: true } : b))}
                    placeholder="test id to bind"
                  />
                  {bindError && <span id={bindErrorId} className="pp-field-error" role="alert">{bindError}</span>}
                </label>
              </div>
              <div className="pp-modal-actions">
                <button type="button" className="btn btn-secondary" onClick={closeBind} disabled={busy}>Cancel</button>
                <button type="submit" className="btn btn-primary" disabled={busy}>
                  {busy ? 'Binding…' : 'Bind'}
                </button>
              </div>
            </form>
          </div>
        </div></DialogLayer>
      )}

      {conflictOverride && (
        <DialogLayer><div
          className="pp-modal-overlay"
          role="presentation"
          onPointerDown={event => {
            if (!busy && event.target === event.currentTarget) closeConflictOverride()
          }}
        >
          <div ref={conflictDialogRef} className="pp-modal" role="dialog" aria-modal="true" aria-labelledby={conflictTitleId}>
            <div className="pp-modal-header">
              <h3 id={conflictTitleId}>Approve overlapping reservation</h3>
              <button type="button" className="btn btn-ghost btn-sm" onClick={closeConflictOverride} disabled={busy}>Close</button>
            </div>
            <form
              noValidate
              onSubmit={event => {
                event.preventDefault()
                void submitConflictOverride()
              }}
            >
              <div className="pp-modal-form">
                <p className="pp-muted">
                  Reservation {fmt(conflictOverride.slot.start_at, conflictOverride.slot.timezone)} → {fmt(conflictOverride.slot.end_at, conflictOverride.slot.timezone)} overlaps existing capacity. Enter an override reason to approve anyway.
                </p>
                {conflictOverride.error && <div className="pp-error" role="alert">{conflictOverride.error}</div>}
                <label className="pp-field">
                  <span>Override reason</span>
                  <textarea
                    ref={conflictReasonRef}
                    rows={3}
                    value={conflictOverride.reason}
                    aria-invalid={Boolean(conflictReasonError) || undefined}
                    aria-describedby={conflictReasonError ? conflictReasonErrorId : undefined}
                    onBlur={() => setConflictOverride(c => (c && c.dirty ? { ...c, touched: true } : c))}
                    onChange={event => setConflictOverride(c => (c ? { ...c, reason: event.target.value, dirty: true, error: null } : c))}
                    placeholder="e.g. Approved maintenance window"
                  />
                  {conflictReasonError && <span id={conflictReasonErrorId} className="pp-field-error" role="alert">{conflictReasonError}</span>}
                </label>
              </div>
              <div className="pp-modal-actions">
                <button type="button" className="btn btn-secondary" onClick={closeConflictOverride} disabled={busy}>Cancel</button>
                <button type="submit" className="btn btn-primary" disabled={busy}>
                  {busy ? 'Approving…' : 'Override & approve'}
                </button>
              </div>
            </form>
          </div>
        </div></DialogLayer>
      )}

    </div>
  )
}
