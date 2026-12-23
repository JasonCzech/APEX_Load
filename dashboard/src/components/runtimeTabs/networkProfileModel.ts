import { type NetworkProfileWeight, type NetworkSimulationConfig } from '../../types/scripts'

/**
 * The network presets, in the order of httpcontract.NetworkPresetNames (the
 * catalog's preset options, checked by WebHttpTab.test.tsx). Every preset adds
 * latency, so a known preset always shapes.
 */
export const NETWORK_PRESET_OPTIONS: ReadonlyArray<{ value: string; label: string }> = [
  { value: '56k', label: '56k modem' },
  { value: 'dsl', label: 'DSL' },
  { value: 't1', label: 'T1' },
  { value: '10mbps', label: '10 Mbps' },
  { value: '3g', label: '3G (1.6 Mbps down / 768 kbps up)' },
  { value: '4g', label: '4G (9 Mbps)' },
  { value: 'lte', label: 'LTE (12 Mbps)' },
  { value: '5g_sub6', label: '5G sub-6 (100 / 20 Mbps)' },
  { value: '5g_mmwave', label: '5G mmWave (1 Gbps / 50 Mbps)' },
  { value: 'fiber', label: 'Fiber (1 Gbps)' },
]

/** Whether a preset name is one of NETWORK_PRESET_OPTIONS, matched as the runtime does. */
export function knownNetworkPreset(preset?: string): boolean {
  const name = (preset ?? '').trim().toLowerCase()
  return NETWORK_PRESET_OPTIONS.some(option => option.value === name)
}

/**
 * The mode a network profile runs with, as the engine derives it
 * (dsl.EffectiveNetworkProfileMode): an explicit mode wins; a mode-less row with
 * a preset runs as preset, one with a rate or latency as custom; anything
 * else inherits the script-level network simulation ('').
 */
export function effectiveNetworkProfileMode(profile: NetworkSimulationConfig): string {
  const mode = (profile.mode || '').trim()
  if (mode) return mode
  if ((profile.preset || '').trim()) return 'preset'
  if ((profile.bandwidth_kbps ?? 0) > 0 || (profile.download_kbps ?? 0) > 0 || (profile.upload_kbps ?? 0) > 0 || (profile.latency_ms ?? 0) > 0) return 'custom'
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

/** The mode a block's values imply, ignoring its stored mode. */
function impliedNetworkSimulationMode(values: NetworkSimulationConfig): string {
  return effectiveNetworkProfileMode({ ...values, mode: undefined })
}

/**
 * Whether a stored block's mode reads as picked in the Mode select: its values
 * do not imply it (a Custom mode with no values yet, say).
 */
export function networkSimulationModeChosen(sim?: NetworkSimulationConfig | null): boolean {
  const mode = (sim?.mode || '').trim()
  return Boolean(mode) && mode !== impliedNetworkSimulationMode(sim!)
}

/**
 * A preset, bandwidth or latency typed while the mode inherits writes the mode
 * it implies, so the stored override says how it shapes. Jitter and packet loss
 * alone keep inheriting: they layer onto whatever mode the script runs.
 *
 * Given the block before the edit, a mode those earlier values implied is
 * treated as implied, not chosen: it follows the new values, and goes away
 * (back to Inherit) once nothing implies a mode. A mode picked in the Mode
 * select (`modeChosen`), or one the values did not imply, is kept.
 */
export function withImpliedNetworkSimulationMode(sim: NetworkSimulationConfig, previous?: NetworkSimulationConfig | null, modeChosen = false): NetworkSimulationConfig {
  const mode = (sim.mode || '').trim()
  if (mode && (modeChosen || !previous || mode !== impliedNetworkSimulationMode(previous))) return sim
  const implied = impliedNetworkSimulationMode(sim)
  if (implied) return { ...sim, mode: implied }
  const rest = { ...sim }
  delete rest.mode
  return rest
}
