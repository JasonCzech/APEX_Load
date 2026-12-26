import DialogLayer from './ux/DialogLayer'
import { dialogBackdropProps } from './dialogBackdropProps'
import { useCallback, useEffect, useId, useMemo, useRef, useState } from 'react'

import { useTestApi } from '../hooks/api/useTestApi'
import { ApiError } from '../hooks/apiClient'
import { useModalDialog } from '../hooks/useModalDialog'
import type { RuntimeAdjustmentPreview, RuntimeAdjustmentRequest, TestSummary } from '../types'
import { formatDateTime } from '../utils/dateTime'
import { getErrorMessage } from '../utils/errorUtils'
import { formatPercentValue } from '../utils/numberFormat'
import { formatRunClock, isValidDurationInput, parseDurationToSeconds } from '../utils/timeUtils'
import { CommandGroupActionsMenu, type GroupActionsMenuRequest, type GroupSettingsDialogKind } from './CommandGroupActionsMenu'
import { CommandTargetIndicator } from './CommandTargetIndicator'
import { maxVisibleVuserLoad } from './commandTargetIndicatorModel'
import { isBrowserGroup, type CommandGroup } from './commandCenterScenarioRows'
import { formatGapToTarget } from './goalThroughputModel'
import { DEVICE_GROUP_FIXED_COUNT_NOTE } from './deviceGroupModel'
import { maxVUsersForRole } from './observerGroupModel'
import { proportionalVUserTargets } from './runtimeAdjustmentModel'
import './RuntimeAdjustmentDialog.css'

interface Props {
  test: TestSummary
  liveGroups?: CommandGroup[]
  rateColumnLabel?: string
  errorColumnLabel?: string
  guardrailNote?: string
  initialStagedTargets?: Record<string, number>
  initialTransition?: 'immediate' | 'gradual'
  initialRampDuration?: string
  prototypeMode?: boolean
  onDraftStateChange?: (draft: {
    targets: Record<string, number>
    transition: 'immediate' | 'gradual'
    rampDuration: string
  }) => void
  onOpenGroupSettings?: (groupName: string, kind: GroupSettingsDialogKind) => void
  onEditScript?: (scriptId: string) => void
  onClose: () => void
  onApplied: (preview: RuntimeAdjustmentPreview, transition?: 'immediate' | 'gradual') => void
  /** Where focus returns when the opener has unmounted (menus, re-rendered shelves). */
  returnFocusSelector?: string
}

interface GroupDraft {
  name: string
  selected: boolean
  role?: 'load' | 'observer'
  protocol?: string
  /** The group runs one VUser per listed device: only its duration can change. */
  fixedCount: boolean
  stageDriven: boolean
  duration: string
  vusers: number | ''
  targetTps?: number | ''
}

function numericOrFallback(value: number | '' | undefined, fallback: number): number {
  return typeof value === 'number' && Number.isFinite(value) ? value : fallback
}

function formatDurationSeconds(value: number) {
  const seconds = Math.max(1, Math.round(value))
  if (seconds % 3600 === 0) return `${seconds / 3600}h`
  if (seconds % 60 === 0) return `${seconds / 60}m`
  return `${seconds}s`
}

function formatOptionalMs(value?: number) {
  if (typeof value !== 'number' || !Number.isFinite(value)) return '—'
  return `${Math.round(value).toLocaleString()} ms`
}

function metricTone(value: number, warning: number, danger: number) {
  if (value >= danger) return 'danger'
  if (value >= warning) return 'warning'
  return 'healthy'
}

function initialDrafts(
  test: TestSummary,
  liveGroups?: CommandGroup[],
  stagedTargets?: Record<string, number>,
): GroupDraft[] {
  const goalMode = test.scenario_mode === 'goal_oriented'
  return test.groups.map(group => {
    const liveGroup = liveGroups?.find(candidate => candidate.name === group.name)
    const staged = stagedTargets?.[group.name]
    const committedVusers = test.vuser_ramps?.[group.name]?.target_vusers ?? group.vusers
    const committedTps = liveGroup?.committedTargetTps ?? test.goal_targets?.[group.name]?.target_tps ?? liveGroup?.targetTps
    return {
      name: group.name,
      selected: true,
      role: group.role,
      protocol: group.protocol,
      fixedCount: Boolean(group.device_count),
      stageDriven: Boolean(group.stages?.length),
      duration: group.target_duration || test.duration,
      vusers: !goalMode && !group.device_count && typeof staged === 'number' && Number.isFinite(staged) ? staged : committedVusers,
      targetTps: goalMode && typeof staged === 'number' && Number.isFinite(staged) ? staged : committedTps,
    }
  })
}

function buildBaselineDrafts(test: TestSummary, liveGroups?: CommandGroup[]): GroupDraft[] {
  return initialDrafts(test, liveGroups, undefined)
}

function buildLocalPrototypePreview(
  test: TestSummary,
  groups: GroupDraft[],
  request: RuntimeAdjustmentRequest,
  goalMode: boolean,
): RuntimeAdjustmentPreview {
  const maxDurationSeconds = groups.reduce((maxSec, group) => {
    const reqGroup = request.groups.find(candidate => candidate.name === group.name)
    const dur = reqGroup?.target_duration || group.duration || test.duration
    return Math.max(maxSec, parseDurationToSeconds(dur))
  }, parseDurationToSeconds(test.duration))
  const peakVUsers = groups.reduce((sum, group) => {
    const reqGroup = request.groups.find(candidate => candidate.name === group.name)
    const fallbackVusers = numericOrFallback(group.vusers, 0)
    return sum + (goalMode ? fallbackVusers : reqGroup?.target_vusers ?? fallbackVusers)
  }, 0)
  const scenarioDuration = formatDurationSeconds(maxDurationSeconds || 60)
  return {
    test_id: test.id,
    decision: 'allowed',
    revision: 'prototype',
    groups: groups.map(group => {
      const reqGroup = request.groups.find(candidate => candidate.name === group.name)
      const targetDuration = reqGroup?.target_duration || group.duration || test.duration
      const fallbackVusers = numericOrFallback(group.vusers, 0)
      const fallbackTps = typeof group.targetTps === 'number' && Number.isFinite(group.targetTps) ? group.targetTps : undefined
      const targetVUsers = goalMode ? fallbackVusers : reqGroup?.target_vusers ?? fallbackVusers
      const targetTps = goalMode ? reqGroup?.target_tps ?? fallbackTps : undefined
      return {
        name: group.name,
        current_duration: group.duration,
        target_duration: targetDuration,
        current_vusers: fallbackVusers,
        target_vusers: targetVUsers,
        current_target_tps: fallbackTps,
        target_tps: targetTps,
        effective_end_at: new Date(Date.now() + parseDurationToSeconds(targetDuration) * 1000).toISOString(),
        runtime_state: 'running',
      }
    }),
    impact: {
      scenario_duration: scenarioDuration,
      scenario_end_at: new Date(Date.now() + maxDurationSeconds * 1000).toISOString(),
      peak_vusers: Math.max(test.total_vusers, peakVUsers),
      recommended_generators: Math.max(1, Math.ceil(peakVUsers / 10000)),
    },
    conflicts: [],
  }
}

function serializePreviewRequest(req: RuntimeAdjustmentRequest, durationPinned: boolean, goalMode: boolean): string {
  const transition = goalMode ? 'immediate' : req.transition
  return JSON.stringify({
    groups: req.groups.map(group => ({
      name: group.name,
      target_duration: durationPinned ? undefined : group.target_duration,
      ...(goalMode ? { target_tps: group.target_tps } : { target_vusers: group.target_vusers }),
    })),
    transition,
    ramp_duration: transition === 'gradual' ? req.ramp_duration : undefined,
  })
}

export default function RuntimeAdjustmentDialog({
  test,
  liveGroups,
  rateColumnLabel,
  errorColumnLabel,
  guardrailNote,
  initialStagedTargets,
  initialTransition,
  initialRampDuration,
  prototypeMode = false,
  onDraftStateChange,
  onOpenGroupSettings,
  onEditScript,
  onClose,
  onApplied,
  returnFocusSelector,
}: Props) {
  const api = useTestApi()
  const dialogRef = useRef<HTMLDivElement | null>(null)
  const closeRef = useRef<HTMLButtonElement | null>(null)
  const titleId = useId()
  const goalMode = test.scenario_mode === 'goal_oriented'
  const durationPinned = Boolean(test.stop_at)
  const [groups, setGroups] = useState(() => initialDrafts(test, liveGroups, initialStagedTargets))
  const [initialGroups, setInitialGroups] = useState(() => buildBaselineDrafts(test, liveGroups))
  const [durationDirection, setDurationDirection] = useState<'extend' | 'shorten'>('extend')
  const [durationDelta, setDurationDelta] = useState('5m')
  const [loadPercent, setLoadPercent] = useState('10')
  const [transition, setTransition] = useState<'immediate' | 'gradual'>(initialTransition ?? 'gradual')
  const [rampDuration, setRampDuration] = useState(initialRampDuration ?? '1m')
  const [preview, setPreview] = useState<RuntimeAdjustmentPreview | null>(null)
  const [previewRequestKey, setPreviewRequestKey] = useState('')
  const [previewLoading, setPreviewLoading] = useState(false)
  const [applying, setApplying] = useState(false)
  const [error, setError] = useState('')
  const [groupMenu, setGroupMenu] = useState<GroupActionsMenuRequest | null>(null)
  const loading = previewLoading || applying
  const previewSeqRef = useRef(0)
  const debounceTimerRef = useRef<number | null>(null)
  const didMountDraftRef = useRef(false)
  const mountedRef = useRef(true)
  const prevTestIdRef = useRef(test.id)
  const previewAbortRef = useRef<AbortController | null>(null)
  const applyAbortRef = useRef<AbortController | null>(null)
  const skipNextDebounceRef = useRef(false)
  const closeGroupMenu = useCallback(() => setGroupMenu(null), [])

  useModalDialog({ dialogRef, initialFocusRef: closeRef, onClose: loading ? undefined : onClose, returnFocusSelector })

  useEffect(() => {
    mountedRef.current = true
    return () => {
      mountedRef.current = false
      if (debounceTimerRef.current !== null) {
        window.clearTimeout(debounceTimerRef.current)
        debounceTimerRef.current = null
      }
      previewAbortRef.current?.abort()
      previewAbortRef.current = null
      applyAbortRef.current?.abort()
      applyAbortRef.current = null
    }
  }, [])

  useEffect(() => {
    if (!didMountDraftRef.current) {
      didMountDraftRef.current = true
      return
    }
    const entries: Array<[string, number]> = []
    for (const group of groups) {
      const value = goalMode ? group.targetTps : group.vusers
      if (typeof value === 'number' && Number.isFinite(value)) {
        entries.push([group.name, value])
      }
    }
    onDraftStateChange?.({
      targets: Object.fromEntries(entries),
      transition: goalMode ? 'immediate' : transition,
      rampDuration,
    })
  }, [goalMode, groups, onDraftStateChange, rampDuration, transition])

  const request = useMemo<RuntimeAdjustmentRequest>(() => ({
    groups: groups.filter(group => group.selected).map(group => ({
      name: group.name,
      ...(durationPinned ? {} : { target_duration: group.duration }),
      ...(group.fixedCount ? {} : goalMode
        ? (typeof group.targetTps === 'number' ? { target_tps: group.targetTps } : {})
        : (typeof group.vusers === 'number' ? { target_vusers: group.vusers } : {})),
    })),
    transition: goalMode ? 'immediate' : transition,
    ...(!goalMode && transition === 'gradual' ? { ramp_duration: rampDuration } : {}),
  }), [durationPinned, goalMode, groups, rampDuration, transition])
  const currentRequestKey = useMemo(
    () => serializePreviewRequest(request, durationPinned, goalMode),
    [durationPinned, goalMode, request],
  )
  const previewMatchesCurrent = preview !== null && previewRequestKey === currentRequestKey

  const requestValid = request.groups.length > 0
    && (durationPinned || request.groups.every(group => isValidDurationInput(group.target_duration || '')))
    && request.groups.every(group => {
      const draft = groups.find(candidate => candidate.name === group.name)
      if (draft?.fixedCount) return true
      return goalMode
        ? typeof group.target_tps === 'number' && Number.isFinite(group.target_tps) && group.target_tps > 0
        : typeof group.target_vusers === 'number'
          && Number.isInteger(group.target_vusers)
          && group.target_vusers >= 0
          && group.target_vusers <= maxVUsersForRole(draft?.role, draft?.protocol)
    })
    && (goalMode || transition === 'immediate' || isValidDurationInput(rampDuration))

  const durationDeltaError = durationPinned
    ? ''
    : !isValidDurationInput(durationDelta)
      ? 'Enter a duration such as 5m or 1h30m.'
      : parseDurationToSeconds(durationDelta) > 24 * 3600
        ? 'Change the duration by at most 24h at a time.'
        : durationDirection === 'shorten' && groups.some(group => group.selected && parseDurationToSeconds(group.duration) - parseDurationToSeconds(durationDelta) < 1)
          ? 'That would shorten a selected group to nothing; use Stop to end the run instead.'
          : ''
  const loadPercentNumber = Number(loadPercent)
  const loadPercentError = loadPercent.trim() === '' || !Number.isFinite(loadPercentNumber)
    ? 'Enter a percentage, for example 10 or -25.'
    : loadPercentNumber < -100
      ? 'Load cannot drop by more than 100%.'
      : ''
  const groupFieldInvalid = (group: GroupDraft) => group.selected && (
    (!durationPinned && !isValidDurationInput(group.duration))
    || (!group.fixedCount && (goalMode
      ? !(typeof group.targetTps === 'number' && Number.isFinite(group.targetTps) && group.targetTps > 0)
      : !(typeof group.vusers === 'number' && Number.isInteger(group.vusers) && group.vusers >= 0 && group.vusers <= maxVUsersForRole(group.role, group.protocol))))
  )
  const planUnchanged = groups.every(group => {
    const original = initialGroups.find(candidate => candidate.name === group.name)
    return !group.selected || !original || (
      (durationPinned || group.duration === original.duration)
      && (goalMode ? group.targetTps === original.targetTps : group.vusers === original.vusers)
    )
  })
  const reviewBlockedReason = request.groups.length === 0
    ? 'Select at least one group.'
    : groups.some(groupFieldInvalid)
      ? 'Fix the highlighted group values before reviewing.'
      : !goalMode && transition === 'gradual' && !isValidDurationInput(rampDuration)
        ? 'Enter a valid duration such as 1m or 30s for the ramp.'
        : planUnchanged
          ? 'Nothing to change yet: stage a duration or load change, or edit a group.'
          : ''

  const wouldShortenBelowOneSecond = (deltaText: string) => (
    isValidDurationInput(deltaText)
    && groups.some(group => group.selected && parseDurationToSeconds(group.duration) - parseDurationToSeconds(deltaText) < 1)
  )

  const invalidatePreview = () => {
    setPreview(null)
    setPreviewRequestKey('')
    setError('')
  }

  const applyDurationDelta = (overrideDelta?: string, overrideDirection?: 'extend' | 'shorten') => {
    if (durationPinned || applying) return
    const deltaText = overrideDelta ?? durationDelta
    const dir = overrideDirection ?? durationDirection
    if (!overrideDelta && durationDeltaError) return
    if (!isValidDurationInput(deltaText)) return
    const deltaSeconds = parseDurationToSeconds(deltaText)
    if (deltaSeconds > 24 * 3600) return
    if (dir === 'shorten' && wouldShortenBelowOneSecond(deltaText)) {
      setError('That would shorten a selected group to nothing; use Stop to end the run instead.')
      return
    }
    const delta = deltaSeconds * (dir === 'extend' ? 1 : -1)
    setGroups(current => current.map(group => group.selected
      ? { ...group, duration: formatDurationSeconds(parseDurationToSeconds(group.duration) + delta) }
      : group))
    invalidatePreview()
  }

  const applyLoadPercent = (overridePercent?: number) => {
    if (applying) return
    const percent = overridePercent ?? loadPercentNumber
    if (overridePercent === undefined && loadPercentError) return
    const factor = Math.max(0, 1 + percent / 100)
    const normalizedGroups = groups.map(group => ({
      ...group,
      vusers: numericOrFallback(
        group.vusers,
        numericOrFallback(initialGroups.find(candidate => candidate.name === group.name)?.vusers, 0),
      ),
    }))
    const vuserTargets = goalMode ? null : proportionalVUserTargets(normalizedGroups.filter(group => !group.fixedCount), factor)
    setGroups(current => current.map(group => {
      if (!group.selected || group.role === 'observer' || group.fixedCount) return group
      if (goalMode) {
        const baselineTps = numericOrFallback(
          group.targetTps,
          numericOrFallback(initialGroups.find(candidate => candidate.name === group.name)?.targetTps, 0.1),
        )
        return { ...group, targetTps: Math.max(0.1, Math.round(baselineTps * factor * 10) / 10) }
      }
      return { ...group, vusers: vuserTargets?.get(group.name) ?? group.vusers }
    }))
    invalidatePreview()
  }

  const resetDrafts = () => {
    if (applying) return
    setGroups(buildBaselineDrafts(test, liveGroups))
    invalidatePreview()
  }

  const clearPendingDebounce = useCallback(() => {
    if (debounceTimerRef.current !== null) {
      window.clearTimeout(debounceTimerRef.current)
      debounceTimerRef.current = null
    }
  }, [])

  useEffect(() => {
    if (prevTestIdRef.current === test.id) return
    prevTestIdRef.current = test.id
    clearPendingDebounce()
    previewAbortRef.current?.abort()
    previewAbortRef.current = null
    applyAbortRef.current?.abort()
    applyAbortRef.current = null
    previewSeqRef.current += 1
    skipNextDebounceRef.current = false
    setGroups(initialDrafts(test, liveGroups, initialStagedTargets))
    setInitialGroups(buildBaselineDrafts(test, liveGroups))
    setTransition(initialTransition ?? 'gradual')
    setRampDuration(initialRampDuration ?? '1m')
    setPreview(null)
    setPreviewRequestKey('')
    setPreviewLoading(false)
    setApplying(false)
    setError('')
    setGroupMenu(null)
  }, [clearPendingDebounce, initialRampDuration, initialStagedTargets, initialTransition, liveGroups, test])

  const runPreview = useCallback(async (nextRequest: RuntimeAdjustmentRequest = request) => {
    clearPendingDebounce()
    previewAbortRef.current?.abort()
    const seq = ++previewSeqRef.current
    const nextRequestKey = serializePreviewRequest(nextRequest, durationPinned, goalMode)
    if (prototypeMode) {
      setPreview(buildLocalPrototypePreview(test, groups, nextRequest, goalMode))
      setPreviewRequestKey(nextRequestKey)
      setError('')
      return
    }
    const controller = new AbortController()
    previewAbortRef.current = controller
    setPreviewLoading(true)
    setError('')
    try {
      const result = await api.previewRuntimeAdjustment(test.id, nextRequest, { signal: controller.signal })
      if (!mountedRef.current || controller.signal.aborted || previewSeqRef.current !== seq) return
      setPreview(result)
      setPreviewRequestKey(nextRequestKey)
    } catch (cause: unknown) {
      if (!mountedRef.current || controller.signal.aborted || previewSeqRef.current !== seq) return
      setError(getErrorMessage(cause, 'Unable to preview runtime adjustment'))
      setPreview(null)
      setPreviewRequestKey('')
    } finally {
      if (previewAbortRef.current === controller) previewAbortRef.current = null
      if (mountedRef.current && previewSeqRef.current === seq) setPreviewLoading(false)
    }
  }, [api, clearPendingDebounce, durationPinned, goalMode, groups, prototypeMode, request, test])

  const runPreviewRef = useRef(runPreview)
  runPreviewRef.current = runPreview
  const prototypePreviewSnapshotRef = useRef({ test, groups, goalMode })
  prototypePreviewSnapshotRef.current = { test, groups, goalMode }

  // Debounced auto-preview when staged changes become valid so engineers see capacity impact without extra clicks.
  useEffect(() => {
    clearPendingDebounce()
    if (skipNextDebounceRef.current) {
      skipNextDebounceRef.current = false
      return undefined
    }
    // Supersede any earlier in-flight preview whenever the staged request changes so an older revision cannot unlock Apply.
    previewAbortRef.current?.abort()
    previewAbortRef.current = null
    previewSeqRef.current += 1
    setPreviewLoading(false)
    if (!requestValid || Boolean(reviewBlockedReason)) {
      return undefined
    }
    if (prototypeMode) {
      const snap = prototypePreviewSnapshotRef.current
      setPreview(buildLocalPrototypePreview(snap.test, snap.groups, request, snap.goalMode))
      setPreviewRequestKey(currentRequestKey)
      return undefined
    }
    debounceTimerRef.current = window.setTimeout(() => {
      debounceTimerRef.current = null
      void runPreviewRef.current(request)
    }, 300)
    return clearPendingDebounce
  }, [clearPendingDebounce, currentRequestKey, prototypeMode, request, requestValid, reviewBlockedReason])

  const effectiveTransition: 'immediate' | 'gradual' = goalMode ? 'immediate' : transition

  const useSafeMaximum = () => {
    if (applying || !preview?.safe_proposal) return
    const safe = preview.safe_proposal
    const nextTransition: 'immediate' | 'gradual' = goalMode ? 'immediate' : (safe.transition || transition)
    const nextRampDuration = safe.ramp_duration || rampDuration
    const safeRequest: RuntimeAdjustmentRequest = {
      groups: safe.groups.map(group => groups.find(candidate => candidate.name === group.name)?.fixedCount
        ? { name: group.name, target_duration: group.target_duration }
        : group),
      transition: nextTransition,
      ...(!goalMode && nextTransition === 'gradual' ? { ramp_duration: nextRampDuration } : {}),
    }
    skipNextDebounceRef.current = true
    const nextGroups = groups.map(group => {
      const replacement = safe.groups.find(candidate => candidate.name === group.name)
      return replacement ? {
        ...group,
        selected: true,
        duration: replacement.target_duration || group.duration,
        vusers: replacement.target_vusers ?? group.vusers,
        targetTps: replacement.target_tps ?? group.targetTps,
      } : group
    })
    setGroups(nextGroups)
    setTransition(nextTransition)
    if (!goalMode && safe.ramp_duration) setRampDuration(safe.ramp_duration)
    invalidatePreview()
    if (prototypeMode) {
      setPreview(buildLocalPrototypePreview(test, nextGroups, safeRequest, goalMode))
      setPreviewRequestKey(serializePreviewRequest(safeRequest, durationPinned, goalMode))
      return
    }
    void runPreview(safeRequest)
  }

  const apply = async () => {
    if (applying || !previewMatchesCurrent || preview.decision !== 'allowed' || !requestValid || Boolean(reviewBlockedReason)) return
    clearPendingDebounce()
    previewAbortRef.current?.abort()
    previewAbortRef.current = null
    if (prototypeMode) {
      onApplied(preview, effectiveTransition)
      onClose()
      return
    }
    applyAbortRef.current?.abort()
    const controller = new AbortController()
    applyAbortRef.current = controller
    setGroupMenu(null)
    setApplying(true)
    setError('')
    try {
      const result = await api.applyRuntimeAdjustment(
        test.id,
        { ...request, expected_revision: preview.revision },
        { signal: controller.signal },
      )
      if (!mountedRef.current || controller.signal.aborted) return
      onApplied(result, request.transition)
      onClose()
    } catch (cause: unknown) {
      if (!mountedRef.current || controller.signal.aborted) return
      setError(getErrorMessage(cause, 'Unable to apply runtime adjustment'))
      const refreshed = cause instanceof ApiError
        && typeof cause.payload === 'object'
        && cause.payload !== null
        && 'preview' in cause.payload
        ? (cause.payload as { preview?: RuntimeAdjustmentPreview }).preview
        : undefined
      setPreview(refreshed || null)
      setPreviewRequestKey(refreshed ? currentRequestKey : '')
    } finally {
      if (applyAbortRef.current === controller) applyAbortRef.current = null
      if (mountedRef.current) setApplying(false)
    }
  }

  const sharedVuserIndicatorMax = useMemo(() => {
    if (goalMode) return 1
    const fromLive = maxVisibleVuserLoad(liveGroups || [])
    const fromDrafts = groups.reduce((maxVal, g) => Math.max(maxVal, numericOrFallback(g.vusers, 0)), 0)
    return Math.max(1, Math.ceil(Math.max(fromLive, fromDrafts) * 1.5))
  }, [goalMode, groups, liveGroups])

  return (
    <DialogLayer><div className="runtime-adjustment-backdrop" {...dialogBackdropProps(() => { if (!loading) onClose() })}>
      <div ref={dialogRef} className="runtime-adjustment-dialog" role="dialog" aria-modal="true" aria-labelledby={titleId}>
        <header>
          <div>
            <h2 id={titleId}>Adjust run</h2>
            <p>Change the duration and load of this running scenario without changing its saved definition. Stage changes, review their impact, then apply.</p>
            {guardrailNote && <p className="runtime-adjustment-guardrail">{guardrailNote}</p>}
            {durationPinned && (
              <p className="runtime-adjustment-guardrail">
                Duration is pinned to the scheduled stop time ({formatDateTime(test.stop_at!, { seconds: true })}); load targets can still be adjusted.
              </p>
            )}
          </div>
          <button ref={closeRef} type="button" className="btn btn-sm btn-ghost" onClick={onClose} disabled={loading} aria-label="Close runtime adjustment">×</button>
        </header>

        <section className="runtime-adjustment-tools" aria-label="Bulk runtime changes">
          <div className="runtime-adjustment-tool">
            <strong>Duration</strong>
            <select aria-label="Duration change direction" value={durationDirection} disabled={durationPinned || applying} onChange={event => setDurationDirection(event.target.value as 'extend' | 'shorten')}>
              <option value="extend">Extend by</option><option value="shorten">Shorten by</option>
            </select>
            <input aria-label="Duration change amount" value={durationDelta} disabled={durationPinned || applying} onChange={event => setDurationDelta(event.target.value)} aria-invalid={Boolean(durationDeltaError) || undefined} aria-describedby={durationDeltaError ? `${titleId}-duration-error` : undefined} />
            <button type="button" className="btn btn-sm btn-secondary" onClick={() => applyDurationDelta()} disabled={durationPinned || applying || Boolean(durationDeltaError)}>Stage duration</button>
            <div className="runtime-adjustment-quick-steps" role="group" aria-label="Quick duration steps">
              <button type="button" className="btn btn-sm btn-ghost" disabled={durationPinned || applying} onClick={() => applyDurationDelta('5m', 'extend')}>+5m</button>
              <button type="button" className="btn btn-sm btn-ghost" disabled={durationPinned || applying} onClick={() => applyDurationDelta('15m', 'extend')}>+15m</button>
              <button type="button" className="btn btn-sm btn-ghost" disabled={durationPinned || applying || wouldShortenBelowOneSecond('5m')} onClick={() => applyDurationDelta('5m', 'shorten')}>-5m</button>
            </div>
            {durationDeltaError && <p id={`${titleId}-duration-error`} className="runtime-adjustment-error" role="alert">{durationDeltaError}</p>}
          </div>
          <div className="runtime-adjustment-tool">
            <strong>{goalMode ? 'TPS goals' : 'Scenario load'}</strong>
            <input type="number" aria-label="Scenario load percentage" value={loadPercent} disabled={applying} onChange={event => setLoadPercent(event.target.value)} aria-invalid={Boolean(loadPercentError) || undefined} aria-describedby={loadPercentError ? `${titleId}-load-error` : undefined} />
            <span>%</span>
            <button type="button" className="btn btn-sm btn-secondary" onClick={() => applyLoadPercent()} disabled={applying || Boolean(loadPercentError)}>Stage load</button>
            <div className="runtime-adjustment-quick-steps" role="group" aria-label="Quick load steps">
              <button type="button" className="btn btn-sm btn-ghost" disabled={applying} onClick={() => applyLoadPercent(-25)}>-25%</button>
              <button type="button" className="btn btn-sm btn-ghost" disabled={applying} onClick={() => applyLoadPercent(-10)}>-10%</button>
              <button type="button" className="btn btn-sm btn-ghost" disabled={applying} onClick={() => applyLoadPercent(10)}>+10%</button>
              <button type="button" className="btn btn-sm btn-ghost" disabled={applying} onClick={() => applyLoadPercent(25)}>+25%</button>
              {!planUnchanged && <button type="button" className="btn btn-sm btn-ghost" disabled={applying} onClick={resetDrafts}>Reset</button>}
            </div>
            {loadPercentError && <p id={`${titleId}-load-error`} className="runtime-adjustment-error" role="alert">{loadPercentError}</p>}
          </div>
        </section>

        <div className="runtime-adjustment-table-wrap">
          <table className="runtime-adjustment-table">
            <thead>
              <tr>
                <th scope="col">Use</th>
                <th scope="col">Group</th>
                <th scope="col" className="numeric">Current VUsers</th>
                <th scope="col" className="numeric">{rateColumnLabel || (goalMode ? 'TPS' : 'Requests/s')}</th>
                <th scope="col" className="numeric">ART · P95</th>
                <th scope="col" className="numeric">{errorColumnLabel || 'Error rate'}</th>
                <th scope="col">{goalMode ? 'Target TPS' : 'Target VUsers'}</th>
                <th scope="col">Target duration</th>
                <th scope="col">Planned end</th>
              </tr>
            </thead>
            <tbody>{groups.map((group, index) => {
              const result = preview?.groups?.find(candidate => candidate.name === group.name)
              const liveGroup = liveGroups?.find(candidate => candidate.name === group.name)
              const original = initialGroups.find(candidate => candidate.name === group.name)
              const testGroup = test.groups.find(candidate => candidate.name === group.name)
              const currentValue = goalMode ? (liveGroup?.rate ?? 0) : (liveGroup?.current ?? numericOrFallback(group.vusers, 0))
              const committedFallback = goalMode
                ? numericOrFallback(liveGroup?.committedTargetTps ?? original?.targetTps, 0)
                : numericOrFallback(original?.vusers, 0)
              const targetValue = goalMode ? numericOrFallback(group.targetTps, committedFallback) : numericOrFallback(group.vusers, committedFallback)
              const committedValue = goalMode
                ? numericOrFallback(liveGroup?.committedTargetTps ?? original?.targetTps, targetValue)
                : numericOrFallback(original?.vusers, targetValue)
              const activeRamp = test.vuser_ramps?.[group.name] ?? liveGroup?.activeVuserRamp
              const indicatorMax = goalMode
                ? Math.max(100, Math.ceil(Math.max(targetValue, currentValue, committedValue) * 2))
                : Math.min(maxVUsersForRole(group.role, group.protocol), sharedVuserIndicatorMax)
              const suggested = goalMode && liveGroup?.suggestedVusers !== undefined
                ? `suggested ${liveGroup.suggestedVusers.toLocaleString()} VU`
                : ''
              const profileText = goalMode && liveGroup?.profile
                ? `profile point ${liveGroup.profile.point} of ${liveGroup.profile.points}${liveGroup.profile.next ? `, next ${liveGroup.profile.next.target.toFixed(1)} TPS in ${formatRunClock(liveGroup.profile.next.inSeconds)}` : ', last point'}`
                : ''
              const gapText = goalMode ? formatGapToTarget(liveGroup?.throughputGapPct) ?? '' : ''
              const groupScriptId = testGroup?.script_id ?? liveGroup?.scriptId
              const rowHasMenu = Boolean(onOpenGroupSettings || (onEditScript && groupScriptId))

              return <tr
                key={group.name}
                onContextMenu={rowHasMenu ? (event) => {
                  event.preventDefault()
                  if (applying) return
                  setGroupMenu({
                    group: group.name,
                    scriptId: groupScriptId,
                    x: event.clientX,
                    y: event.clientY,
                    anchor: event.currentTarget.querySelector<HTMLElement>('.command-group-name'),
                  })
                } : undefined}
              >
                <td><input type="checkbox" aria-label={`Select ${group.name}`} checked={group.selected} disabled={applying} onChange={event => { setGroups(current => current.map((item, itemIndex) => itemIndex === index ? { ...item, selected: event.target.checked } : item)); invalidatePreview() }} /></td>
                <td>
                  {rowHasMenu ? (
                    <button
                      type="button"
                      className="command-group-name"
                      aria-label={`${group.name} group actions`}
                      aria-haspopup="menu"
                      disabled={applying}
                      onClick={(event) => {
                        if (applying) return
                        const rect = event.currentTarget.getBoundingClientRect()
                        setGroupMenu({
                          group: group.name,
                          scriptId: groupScriptId,
                          x: rect.left + 16,
                          y: rect.bottom + 4,
                          anchor: event.currentTarget,
                        })
                      }}
                    >
                      {liveGroup?.color && <i style={{ background: liveGroup.color }} />}
                      <span>
                        <strong>{group.name} <span aria-hidden="true">⌄</span></strong>
                        <small>{[testGroup?.protocol ?? liveGroup?.protocol, profileText, suggested].filter(Boolean).join(' / ')}</small>
                      </span>
                    </button>
                  ) : (
                    <strong>{group.name}</strong>
                  )}
                  {group.role === 'observer' && <small>Observer · max {maxVUsersForRole(group.role, group.protocol)} VUs</small>}
                  {group.fixedCount && <small>{DEVICE_GROUP_FIXED_COUNT_NOTE}{durationPinned ? '' : ' Shorten its duration to end it early.'}</small>}
                  {group.stageDriven && <small>Future stages may replace a manual load target.</small>}
                </td>
                <td className="numeric">{liveGroup ? liveGroup.current.toLocaleString() : '—'}</td>
                <td className={`numeric ${liveGroup?.throughputTargetMissed ? 'warning' : ''}`}>
                  {liveGroup ? (
                    <div className="runtime-adjustment-rate-cell command-tps-stack">
                      <strong>{liveGroup.rate.toLocaleString(undefined, { minimumFractionDigits: 1, maximumFractionDigits: 1 })}</strong>
                      {liveGroup.journeysPerMin !== undefined && isBrowserGroup(liveGroup) && (
                        <small>{liveGroup.journeysPerMin.toFixed(1)} journeys/min</small>
                      )}
                      {goalMode && (
                        <small>
                          {liveGroup.goalWindowTargetTps !== undefined
                            ? `10 s target ${liveGroup.goalWindowTargetTps.toFixed(1)}`
                            : `target ${committedValue.toFixed(1)}`} TPS{gapText ? ` / ${gapText}` : ''}
                        </small>
                      )}
                    </div>
                  ) : '—'}
                </td>
                <td className="numeric">{liveGroup ? `${formatOptionalMs(liveGroup.art)} · ${formatOptionalMs(liveGroup.p95)}` : '—'}</td>
                <td className={`numeric ${liveGroup && liveGroup.attempts > 0 ? metricTone(liveGroup.errorPct, 0.75, 1.5) : ''}`}>
                  {liveGroup && liveGroup.attempts > 0 ? formatPercentValue(liveGroup.errorPct) : '—'}
                </td>
                <td className="runtime-adjustment-target-cell">
                  <input
                    type="number"
                    min={goalMode ? 0.1 : 0}
                    max={goalMode ? 100000 : maxVUsersForRole(group.role, group.protocol)}
                    step={goalMode ? 0.1 : 1}
                    aria-label={`${group.name} ${goalMode ? 'target TPS' : 'target VUsers'}`}
                    value={goalMode ? (group.targetTps ?? '') : group.vusers}
                    disabled={!group.selected || applying || group.fixedCount}
                    aria-invalid={groupFieldInvalid(group) || undefined}
                    onChange={event => {
                      const raw = event.target.value
                      const parsed: number | '' = raw.trim() === '' ? '' : Number(raw)
                      setGroups(current => current.map((item, itemIndex) => itemIndex === index ? goalMode ? { ...item, targetTps: parsed } : { ...item, vusers: parsed } : item))
                      invalidatePreview()
                    }}
                  />
                  <CommandTargetIndicator
                    mode={goalMode ? 'tps' : 'vusers'}
                    min={goalMode ? 0.1 : 0}
                    max={indicatorMax}
                    currentValue={currentValue}
                    targetValue={targetValue}
                    committedValue={committedValue}
                    activeRamp={activeRamp}
                  />
                  {!goalMode && !group.fixedCount && (
                    <button
                      type="button"
                      className="btn btn-sm btn-ghost runtime-adjustment-stop-group"
                      aria-label={`Stop ${group.name} group`}
                      title={`Stop ${group.name}: ramp its target to 0 VUsers and apply with the other changes`}
                      disabled={applying || group.vusers === 0}
                      onClick={() => {
                        setGroups(current => current.map((item, itemIndex) => itemIndex === index ? { ...item, selected: true, vusers: 0 } : item))
                        invalidatePreview()
                      }}
                    >
                      Stop group
                    </button>
                  )}
                </td>
                <td><input aria-label={`${group.name} target duration`} value={group.duration} disabled={!group.selected || durationPinned || applying} aria-invalid={(!durationPinned && group.selected && !isValidDurationInput(group.duration)) || undefined} onChange={event => { setGroups(current => current.map((item, itemIndex) => itemIndex === index ? { ...item, duration: event.target.value } : item)); invalidatePreview() }} /></td>
                <td>{result?.effective_end_at ? formatDateTime(result.effective_end_at, { seconds: true }) : durationPinned && test.stop_at ? formatDateTime(test.stop_at, { seconds: true }) : 'Preview required'}</td>
              </tr>
            })}</tbody>
          </table>
        </div>

        {!goalMode && <section className="runtime-adjustment-transition" aria-label="Load transition">
          <strong>Load transition</strong>
          <div className="command-segmented-control" role="group" aria-label="Load transition mode">
            <button
              type="button"
              className={transition === 'immediate' ? 'active' : ''}
              aria-pressed={transition === 'immediate'}
              disabled={applying}
              onClick={() => { setTransition('immediate'); invalidatePreview() }}
            >
              Immediate
            </button>
            <button
              type="button"
              className={transition === 'gradual' ? 'active' : ''}
              aria-pressed={transition === 'gradual'}
              disabled={applying}
              onClick={() => { setTransition('gradual'); invalidatePreview() }}
            >
              Gradual
            </button>
          </div>
          <label className="runtime-adjustment-ramp-label">
            <span>Ramp</span>
            <input aria-label="Runtime adjustment ramp duration" value={rampDuration} disabled={applying || transition !== 'gradual'} onChange={event => { setRampDuration(event.target.value); invalidatePreview() }} />
          </label>
        </section>}

        {error && <p className="runtime-adjustment-error" role="alert">{error}</p>}
        {previewMatchesCurrent && <section className={`runtime-adjustment-impact ${preview.decision}`} aria-label="Runtime adjustment impact">
          <strong>{preview.decision === 'allowed' ? 'Ready to apply' : 'Adjustment conflicts with scheduled capacity'}</strong>
          <p>Scenario duration {preview.impact.scenario_duration} · peak {preview.impact.peak_vusers.toLocaleString()} VUsers · {preview.impact.recommended_generators} generators · ends {preview.impact.scenario_end_at ? formatDateTime(preview.impact.scenario_end_at, { seconds: true }) : 'n/a'}.</p>
          {preview.conflicts?.map(conflict => <p key={`${conflict.code}-${conflict.message}`}>{conflict.message}</p>)}
          {preview.decision === 'blocked' && preview.safe_proposal && <button type="button" className="btn btn-sm btn-secondary" disabled={applying} onClick={useSafeMaximum}>Use safe maximum</button>}
        </section>}

        {reviewBlockedReason && !loading && <p className="runtime-adjustment-hint" id={`${titleId}-review-hint`} role="status">{reviewBlockedReason}</p>}
        <footer>
          <button type="button" className="btn btn-sm btn-secondary" onClick={onClose} disabled={loading}>Cancel</button>
          <button type="button" className="btn btn-sm btn-secondary" onClick={() => void runPreview()} disabled={loading || !requestValid || Boolean(reviewBlockedReason)} aria-describedby={reviewBlockedReason ? `${titleId}-review-hint` : undefined}>{previewLoading ? 'Checking…' : 'Review changes'}</button>
          <button type="button" className="btn btn-sm btn-primary" onClick={() => void apply()} disabled={loading || !requestValid || Boolean(reviewBlockedReason) || !previewMatchesCurrent || preview.decision !== 'allowed'}>{applying ? 'Applying…' : 'Apply changes'}</button>
        </footer>
        <CommandGroupActionsMenu
          request={groupMenu}
          portalContainer={dialogRef.current}
          onClose={closeGroupMenu}
          onOpenGroupSettings={onOpenGroupSettings}
          onEditScript={onEditScript}
        />
      </div>
    </div></DialogLayer>
  )
}
