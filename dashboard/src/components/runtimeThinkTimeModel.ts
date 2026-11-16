import type { ScriptActionDefinition, ScriptConfig, ScriptDefinition } from '../types/scripts'
import { effectiveThinkTimeLabel } from './runtimeWorkspaceModel'

export type ScriptStepPhase = 'init' | 'action' | 'teardown'

export interface ActionThinkTimeEntry {
  path: string
  phase: ScriptStepPhase
  actionIndex: number
  actionName: string
  active: boolean
  label: string
}

function collectPhaseThinkTimeEntries(
  actions: ScriptActionDefinition[],
  phase: ScriptStepPhase,
  prefix: string,
  config: ScriptConfig,
  ownerActionIndex?: number,
): ActionThinkTimeEntry[] {
  return actions.flatMap((action, index) => {
    const path = `${prefix}[${index}]`
    const topActionIndex = ownerActionIndex ?? index
    const actionName = action.name || action.type || path
    const entries: ActionThinkTimeEntry[] = []
    if (action.think_time && Object.keys(action.think_time).length > 0) {
      const active = Boolean(action.think_time_after)
      const label = !active
        ? 'Inactive: this action does not wait after completion'
        : effectiveThinkTimeLabel({
            base_url: '',
            think_time: action.think_time.type
              ? {
                  ...action.think_time,
                  ...(config.think_time?.type === 'random_percentage' && ['fixed', 'recorded'].includes(action.think_time.type)
                    ? { type: 'random_percentage', min_percent: config.think_time.min_percent, max_percent: config.think_time.max_percent }
                    : {}),
                  multiplier: action.think_time.multiplier || config.think_time?.multiplier,
                  limit_ms: action.think_time.limit_ms || config.think_time?.limit_ms,
                  ignore: action.think_time.ignore || config.think_time?.ignore,
                }
              : config.think_time,
          })
      entries.push({ path, phase, actionIndex: topActionIndex, actionName, active, label })
    }
    return [
      ...entries,
      ...collectPhaseThinkTimeEntries(action.control?.steps || [], phase, `${path}.control.steps`, config, topActionIndex),
      ...collectPhaseThinkTimeEntries(action.control?.else || [], phase, `${path}.control.else`, config, topActionIndex),
      ...collectPhaseThinkTimeEntries(action.control?.default || [], phase, `${path}.control.default`, config, topActionIndex),
      ...(action.control?.cases || []).flatMap((item, caseIndex) =>
        collectPhaseThinkTimeEntries(item.steps || [], phase, `${path}.control.cases[${caseIndex}].steps`, config, topActionIndex),
      ),
    ]
  })
}

/** Collects per-step think-time entries split into active overrides vs inactive waits. */
export function collectActionThinkTimeEntries(script: ScriptDefinition): {
  active: ActionThinkTimeEntry[]
  inactive: ActionThinkTimeEntry[]
  all: ActionThinkTimeEntry[]
} {
  const all = [
    ...collectPhaseThinkTimeEntries(script.init || [], 'init', 'init', script.config),
    ...collectPhaseThinkTimeEntries(script.actions, 'action', 'actions', script.config),
    ...collectPhaseThinkTimeEntries(script.teardown || [], 'teardown', 'teardown', script.config),
  ]
  return {
    active: all.filter(entry => entry.active),
    inactive: all.filter(entry => !entry.active),
    all,
  }
}
