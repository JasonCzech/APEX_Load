import { useCallback, useEffect, useMemo, useRef, useState } from 'react'

import { useApi } from '../hooks/useApi'
import { TestSummary } from '../types'
import { getErrorMessage } from '../utils/errorUtils'
import { buildLiveControlPreview, LiveControlPreview, VUserGroupAction } from './testExecutionLiveControlModel'
import { deviceGroupLiveControlNote, runningDeviceGroupNames } from './deviceGroupModel'
import { clampVUsersForRole, maxVUsersForRole } from './observerGroupModel'

interface ExecutionLiveControlsModel {
  showControls: boolean
  onToggleControls: () => void
  vuserTargets: Record<string, number>
  onVuserTargetChange: (groupName: string, value: number) => void
  vuserGroupActions: Record<string, VUserGroupAction>
  onVuserGroupActionChange: (groupName: string, value: VUserGroupAction) => void
  vuserRampEnabled: boolean
  onVuserRampEnabledChange: (value: boolean) => void
  vuserRampDuration: string
  onVuserRampDurationChange: (value: string) => void
  durationInput: string
  onDurationInputChange: (value: string) => void
  onScaleVUsers: (groupName: string) => Promise<void>
  onPauseAllVUsers: () => Promise<void>
  onAdjustDuration: () => Promise<void>
  liveControlPreview: LiveControlPreview
}

export function useExecutionLiveControls(
  testId: string,
  test: TestSummary | null,
  showControlFeedback: (message: string) => void,
): ExecutionLiveControlsModel {
  const api = useApi()
  const [showControls, setShowControls] = useState(false)
  const [vuserTargets, setVuserTargets] = useState<Record<string, number>>({})
  const [vuserGroupActions, setVuserGroupActions] = useState<Record<string, VUserGroupAction>>({})
  const syncedVuserTargetsRef = useRef<Record<string, number>>({})
  const syncedDurationRef = useRef('')
  const syncedTestIdRef = useRef<string | null>(null)
  const autoOpenedLiveTestIdRef = useRef<string | null>(null)
  const [vuserRampEnabled, setVuserRampEnabled] = useState(false)
  const [vuserRampDuration, setVuserRampDuration] = useState('1m')
  const [durationInput, setDurationInput] = useState('')
  const [pausedStopAtNowMs, setPausedStopAtNowMs] = useState(() => Date.now())
  const autoOpenTestId = test?.id
  const autoOpenStatus = test?.status
  const pausedWithStopAt = autoOpenStatus === 'PAUSED' && Boolean(test?.stop_at)

  useEffect(() => {
    if (!pausedWithStopAt) return undefined
    setPausedStopAtNowMs(Date.now())
    const timer = window.setInterval(() => {
      setPausedStopAtNowMs(Date.now())
    }, 1000)
    return () => window.clearInterval(timer)
  }, [pausedWithStopAt])

  useEffect(() => {
    if (!autoOpenTestId || !autoOpenStatus) return

    const isLiveRun = autoOpenStatus === 'RUNNING' || autoOpenStatus === 'PAUSED'
    if (!isLiveRun) {
      if (autoOpenedLiveTestIdRef.current === autoOpenTestId) {
        autoOpenedLiveTestIdRef.current = null
      }
      return
    }

    if (autoOpenedLiveTestIdRef.current !== autoOpenTestId) {
      setShowControls(true)
      autoOpenedLiveTestIdRef.current = autoOpenTestId
    }
  }, [autoOpenStatus, autoOpenTestId])

  useEffect(() => {
    if (!test?.groups) return

    const isNewTest = syncedTestIdRef.current !== test.id
    setVuserTargets((prev) => {
      const next: Record<string, number> = {}
      const nextSynced: Record<string, number> = {}
      test.groups.forEach((group) => {
        const syncedTarget = clampVUsersForRole(
          test.vuser_ramps?.[group.name]?.target_vusers ?? group.vusers,
          group.role,
          group.protocol,
        )
        const previousValue = isNewTest ? undefined : prev[group.name]
        const previousSyncedValue = isNewTest ? undefined : syncedVuserTargetsRef.current[group.name]
        nextSynced[group.name] = syncedTarget
        next[group.name] = previousValue === undefined || previousValue === previousSyncedValue
          ? syncedTarget
          : previousValue
      })
      syncedVuserTargetsRef.current = nextSynced
      syncedTestIdRef.current = test.id
      return next
    })
    setVuserGroupActions((prev) => {
      const next: Record<string, VUserGroupAction> = {}
      test.groups.forEach((group) => {
        next[group.name] = isNewTest ? 'run' : prev[group.name] ?? 'run'
      })
      return next
    })
    const nextDuration = test.duration || ''
    setDurationInput(previous => isNewTest || previous === syncedDurationRef.current ? nextDuration : previous)
    syncedDurationRef.current = nextDuration
  }, [test?.duration, test?.groups, test?.id, test?.vuser_ramps])

  const onScaleVUsers = useCallback(async (groupName: string) => {
    const action = vuserGroupActions[groupName] ?? 'run'
    const configuredTarget = vuserTargets[groupName]
    if (action === 'run' && (configuredTarget === undefined || configuredTarget < 0)) return
    const group = test?.groups?.find(candidate => candidate.name === groupName)
    if (group?.device_count) {
      showControlFeedback(`Error: ${groupName}: ${deviceGroupLiveControlNote(test?.termination_mode === 'iterations' || Boolean(test?.stop_at))}`)
      return
    }
    const maximum = maxVUsersForRole(group?.role, group?.protocol)
    if (action === 'run' && configuredTarget > maximum) {
      showControlFeedback(`Error: ${groupName} cannot exceed ${maximum} VUsers`)
      return
    }
    const target = action === 'run' ? configuredTarget : 0

    try {
      const rampDuration = vuserRampEnabled ? vuserRampDuration.trim() : ''
      const options = {
        action,
        ...(rampDuration ? { ramp_duration: rampDuration } : {}),
      }
      await api.scaleVUsers(testId, groupName, target, options)
      if (action === 'pause') {
        showControlFeedback(rampDuration
          ? `Pausing ${groupName} VUsers over ${rampDuration}`
          : `Paused ${groupName} VUsers`)
      } else {
        showControlFeedback(rampDuration
          ? `Ramping ${groupName} to ${target} VUsers over ${rampDuration}`
          : `Scaled ${groupName} to ${target} VUsers`)
      }
    } catch (error: unknown) {
      showControlFeedback(`Error: ${getErrorMessage(error, 'Unable to scale VUsers')}`)
    }
  }, [api, showControlFeedback, test?.groups, test?.stop_at, test?.termination_mode, testId, vuserGroupActions, vuserRampDuration, vuserRampEnabled, vuserTargets])

  const onPauseAllVUsers = useCallback(async () => {
    if (!test?.groups?.length) return

    // The controller refuses to change a device group's VUsers, so pausing leaves it running.
    const activeGroups = test.groups.filter((group) => {
      if (group.device_count) return false
      const currentVUsers = test.live_metrics?.groups?.[group.name]?.vusers ?? group.vusers
      return currentVUsers > 0 || (test.vuser_ramps?.[group.name]?.target_vusers ?? 0) > 0
    })
    if (activeGroups.length === 0) return

    try {
      const rampDuration = vuserRampEnabled ? vuserRampDuration.trim() : ''
      // Same option-assembly shape as onScaleVUsers: ramp_duration is omitted entirely
      // (rather than sent as undefined) when gradual ramping is off.
      const options = {
        action: 'pause' as const,
        ...(rampDuration ? { ramp_duration: rampDuration } : {}),
      }
      await Promise.all(activeGroups.map((group) => api.scaleVUsers(testId, group.name, 0, options)))
      setVuserTargets((prev) => {
        const next = { ...prev }
        activeGroups.forEach((group) => {
          next[group.name] = 0
        })
        return next
      })
      const deviceGroups = runningDeviceGroupNames(test)
      const except = deviceGroups.length > 0 ? ` except ${deviceGroups.join(', ')} (device list)` : ''
      showControlFeedback(rampDuration
        ? `Pausing all VUsers${except} over ${rampDuration}`
        : `Paused all VUsers${except}`)
    } catch (error: unknown) {
      showControlFeedback(`Error: ${getErrorMessage(error, 'Unable to pause VUsers')}`)
    }
  }, [api, showControlFeedback, test, testId, vuserRampDuration, vuserRampEnabled])

  const onAdjustDuration = useCallback(async () => {
    if (!durationInput) return

    try {
      await api.adjustDuration(testId, durationInput)
      showControlFeedback(`Duration adjusted to ${durationInput}`)
    } catch (error: unknown) {
      showControlFeedback(`Error: ${getErrorMessage(error, 'Unable to adjust duration')}`)
    }
  }, [api, durationInput, showControlFeedback, testId])

  const liveControlPreview = useMemo(() => {
    return buildLiveControlPreview({
      test,
      durationInput,
      vuserTargets,
      vuserGroupActions,
      vuserRampEnabled,
      vuserRampDurationInput: vuserRampDuration,
      nowMs: pausedWithStopAt ? pausedStopAtNowMs : Date.now(),
    })
  }, [durationInput, pausedStopAtNowMs, pausedWithStopAt, test, vuserGroupActions, vuserRampDuration, vuserRampEnabled, vuserTargets])

  const onToggleControls = useCallback(() => {
    setShowControls((current) => !current)
  }, [])

  const onVuserTargetChange = useCallback((groupName: string, value: number) => {
    const group = test?.groups?.find(candidate => candidate.name === groupName)
    setVuserTargets((prev) => ({ ...prev, [groupName]: clampVUsersForRole(value, group?.role, group?.protocol) }))
  }, [test?.groups])

  const onVuserGroupActionChange = useCallback((groupName: string, value: VUserGroupAction) => {
    setVuserGroupActions((prev) => ({ ...prev, [groupName]: value }))
  }, [])

  return {
    showControls,
    onToggleControls,
    vuserTargets,
    onVuserTargetChange,
    vuserGroupActions,
    onVuserGroupActionChange,
    vuserRampEnabled,
    onVuserRampEnabledChange: setVuserRampEnabled,
    vuserRampDuration,
    onVuserRampDurationChange: setVuserRampDuration,
    durationInput,
    onDurationInputChange: setDurationInput,
    onScaleVUsers,
    onPauseAllVUsers,
    onAdjustDuration,
    liveControlPreview,
  }
}
