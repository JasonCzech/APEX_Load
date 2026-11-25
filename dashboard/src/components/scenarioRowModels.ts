import type { StoredScenario } from '../types'

export function scenarioScripts(scenario: StoredScenario) {
  const scripts = scenario.scripts || []
  if (scripts.length === 0) return 'No scripts assigned'
  return scripts.map(script => script.script_name || script.name || script.script_id).join(', ')
}

/** The sum of each group's peak VUsers: the most the scenario can run at once. */
export function peakVUsers(scenario: StoredScenario) {
  return (scenario.scripts || []).reduce(
    (total, group) => total + Math.max(group.vusers || 0, ...((group.stages || []).map(stage => stage.target_vusers || 0))),
    0,
  )
}

export function hostTargets(scenario: StoredScenario) {
  if (scenario.assignment?.mode !== 'specific_hosts') return null
  const targets = scenario.assignment.selected_targets || []
  return targets.length ? targets.join(', ') : 'No hosts selected'
}

export function dataPoolList(scenario: StoredScenario) {
  return (scenario.data_pools || []).map(pool => `${pool.alias} (${pool.pool_name || pool.pool_id})`).join(', ')
}

export function resultCount(scenario: StoredScenario) {
  const count = scenario.result_count || 0
  return `${count} result${count === 1 ? '' : 's'}`
}
