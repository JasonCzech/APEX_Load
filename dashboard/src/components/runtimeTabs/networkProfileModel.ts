import { type NetworkProfileWeight, type NetworkSimulationConfig } from '../../types/scripts'

/**
 * The mode a network profile runs with, as the engine derives it
 * (dsl.EffectiveNetworkProfileMode): an explicit mode wins; a mode-less row with
 * a preset runs as preset, one with bandwidth or latency as custom; anything
 * else inherits the script-level network simulation ('').
 */
export function effectiveNetworkProfileMode(profile: NetworkSimulationConfig): string {
  const mode = (profile.mode || '').trim()
  if (mode) return mode
  if ((profile.preset || '').trim()) return 'preset'
  if ((profile.bandwidth_kbps ?? 0) > 0 || (profile.latency_ms ?? 0) > 0) return 'custom'
  return ''
}

/** A new profile row shapes as entered: custom mode until a preset is picked. */
export const NEW_NETWORK_PROFILE: NetworkProfileWeight = { name: '', weight: 1, mode: 'custom' }

/**
 * The mode the script-level network_simulation block runs with, as the engine
 * derives it (dsl.EffectiveNetworkSimulationMode): the profile rule, plus jitter
 * or packet loss alone implying custom, since nothing below it is inherited.
 */
export function effectiveNetworkSimulationMode(sim?: NetworkSimulationConfig | null): string {
  if (!sim) return ''
  const mode = effectiveNetworkProfileMode(sim)
  if (mode) return mode
  if ((sim.jitter_ms ?? 0) > 0 || (sim.packet_loss_pct ?? 0) > 0) return 'custom'
  return ''
}

/**
 * A preset, bandwidth or latency typed while the mode inherits writes the mode
 * it implies, so the stored override says how it shapes. Jitter and packet loss
 * alone keep inheriting: they layer onto whatever mode the script runs.
 *
 * Given the block before the edit, a mode those earlier values implied is
 * treated as implied, not chosen: it follows the new values, and goes away
 * (back to Inherit) once nothing implies a mode. A mode picked in the Mode
 * select that the values did not imply is kept.
 */
export function withImpliedNetworkSimulationMode(sim: NetworkSimulationConfig, previous?: NetworkSimulationConfig | null): NetworkSimulationConfig {
  const mode = (sim.mode || '').trim()
  const impliedBy = (values?: NetworkSimulationConfig | null) => (values ? effectiveNetworkProfileMode({ ...values, mode: undefined }) : '')
  if (mode && (!previous || mode !== impliedBy(previous))) return sim
  const implied = impliedBy(sim)
  if (implied) return { ...sim, mode: implied }
  const rest = { ...sim }
  delete rest.mode
  return rest
}
