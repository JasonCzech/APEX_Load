import { type NetworkProfileWeight } from '../../types/scripts'

/**
 * The mode a network profile runs with, as the engine derives it
 * (dsl.EffectiveNetworkProfileMode): an explicit mode wins; a mode-less row with
 * a preset runs as preset, one with bandwidth or latency as custom; anything
 * else inherits the script-level network simulation ('').
 */
export function effectiveNetworkProfileMode(profile: NetworkProfileWeight): string {
  const mode = (profile.mode || '').trim()
  if (mode) return mode
  if ((profile.preset || '').trim()) return 'preset'
  if ((profile.bandwidth_kbps ?? 0) > 0 || (profile.latency_ms ?? 0) > 0) return 'custom'
  return ''
}

/** A new profile row shapes as entered: custom mode until a preset is picked. */
export const NEW_NETWORK_PROFILE: NetworkProfileWeight = { name: '', weight: 1, mode: 'custom' }
