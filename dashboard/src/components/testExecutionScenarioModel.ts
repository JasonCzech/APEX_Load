import { TestSummary } from '../types'
import { parseDurationToSeconds } from '../utils/timeUtils'
import { buildRunLoadProfilePreview, type RunLoadProfilePreview, type ScenarioScriptGroup } from './newTestRunModel'

export interface ScenarioScriptDetail {
  id: string
  name: string
  protocol: string
  version?: string
  /**
   * Where the script settings come from: the copy the controller compiled when the run was
   * queued (the one the run executes), or the library script as it is now.
   */
  source?: 'run_snapshot' | 'library'
  script?: {
    config?: {
      base_url?: string
      think_time?: {
        type?: string
        mean_ms?: number
        ignore?: boolean
      }
      pacing?: {
        type?: string
        delay_ms?: number
        min_delay_ms?: number
        max_delay_ms?: number
        interval_ms?: number
        min_interval_ms?: number
        max_interval_ms?: number
        tps?: number
      }
      run_logic?: {
        iterations?: number
        auto_transactions?: string
      }
      log?: {
        level?: string
      }
      error_handling?: {
        continue_on_error?: boolean
        snapshot_on_error?: boolean
        max_retries?: number
      }
      http?: {
        version?: string
        max_conns_per_host?: number
      }
    }
    data_sources?: Array<{ name?: string; type?: string; strategy?: string }>
    init?: unknown[]
    actions?: unknown[]
    teardown?: unknown[]
  }
}

type ScenarioGroup = NonNullable<TestSummary['groups']>[number]

/** A queued run's load preview: the shared run projection, plus its configured totals. */
export interface QueuedScenarioPreview extends RunLoadProfilePreview {
  totalVUsers: number
  startDelaySeconds: number
}

export interface QueuedScenarioRow {
  group: ScenarioGroup
  detail?: ScenarioScriptDetail
  libraryDetail?: ScenarioScriptDetail
  actionCount: number | null
  initCount: number | null
  teardownCount: number | null
  dataSourceCount: number | null
}

/**
 * The load preview of a queued run's configuration, from the projection the
 * scenario editors and the launch page use (AUTH-3): group start offsets,
 * stages, baselines, traffic profiles and goal TPS are drawn as the run will
 * execute them.
 *
 * A run that ends when its iterations do has no deadline to plan to. Given
 * horizonSeconds (how long it has run, from its start), it is drawn ramping
 * and holding its level through then, with no ramp-down; without one it has
 * no plan.
 */
export function buildQueuedScenarioPreview(test: TestSummary | null | undefined, horizonSeconds?: number): QueuedScenarioPreview {
  const openEnded = test?.termination_mode === 'iterations'
  const project = (duration: string) => {
    const groups: ScenarioScriptGroup[] = (test?.groups || []).map((group, order) => ({
      order,
      name: group.name,
      script_id: group.script_id,
      vusers: group.vusers,
      ramp_up: group.ramp_up,
      ramp_down: openEnded ? undefined : group.ramp_down,
      start_offset: group.start_offset,
      stages: group.stages,
      initialization: group.initialization,
      ...(group.role ? { role: group.role } : {}),
    }))
    return buildRunLoadProfilePreview(
      groups,
      duration,
      test?.start_delay,
      Boolean(test?.resource_baseline),
      // A traffic-profile run's summary carries its profile: drawn from it,
      // the preview shows the planned TPS steps rather than configured ramps.
      test?.traffic_profile,
      test?.scenario_mode,
      test?.goal_config?.target_average_tps,
    )
  }
  let preview = project(test?.duration || '')
  if (openEnded && horizonSeconds !== undefined && horizonSeconds > 0) {
    // The load window is what is left of the horizon after the start delay
    // and resource baseline; the level reached holds through the horizon.
    const window = Math.max(1, Math.ceil(horizonSeconds - preview.preBaselineSeconds))
    preview = project(`${window}s`)
    const horizon = preview.preBaselineSeconds + preview.steadySeconds
    const held = preview.points.filter(point => point.second < horizon)
    const last = held[held.length - 1]
    preview = { ...preview, points: last ? [...held, { ...last, second: horizon }] : held, totalSeconds: horizon, postBaselineSeconds: 0 }
  }
  return {
    ...preview,
    totalVUsers: test?.total_vusers ?? 0,
    startDelaySeconds: parseDurationToSeconds(test?.start_delay),
  }
}

export function buildQueuedScenarioRows(
  test: TestSummary | null | undefined,
  scriptDetails: Record<string, ScenarioScriptDetail>,
  runScriptDetails: Record<string, ScenarioScriptDetail> = {},
): QueuedScenarioRow[] {
  if (!test?.groups?.length) {
    return []
  }

  return test.groups.map((group) => {
    // Settings come from the queue-time copy the run executes when it was read; step counts
    // only exist on the library script (the queue-time settings view carries no steps).
    const library = scriptDetails[group.script_id]
    const detail = runScriptDetails[group.name] ?? library
    return {
      group,
      detail,
      libraryDetail: library,
      actionCount: library ? library.script?.actions?.length ?? 0 : null,
      initCount: library ? library.script?.init?.length ?? 0 : null,
      teardownCount: library ? library.script?.teardown?.length ?? 0 : null,
      dataSourceCount: library ? library.script?.data_sources?.length ?? 0 : null,
    }
  })
}

const GROUP_INITIALIZATION_LABELS: Readonly<Record<string, string>> = {
  at_runtime: 'At runtime',
  at_once: 'At once',
}

/** A group's VUser initialization as the group editors name it ("At runtime", not at_runtime); undefined when unset. */
export function formatGroupInitialization(value?: string): string | undefined {
  const trimmed = (value || '').trim()
  if (!trimmed) return undefined
  const words = trimmed.replace(/_/g, ' ')
  return GROUP_INITIALIZATION_LABELS[trimmed.toLowerCase()] ?? words.charAt(0).toUpperCase() + words.slice(1)
}
