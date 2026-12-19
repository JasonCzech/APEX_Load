import { describe, expect, it } from 'vitest'
import { runtimeConfigField } from '../../types/generated/runtimeConfigCatalog'
import { effectiveNetworkSimulationMode, knownNetworkPreset, NETWORK_PRESET_OPTIONS, withImpliedNetworkSimulationMode } from './networkProfileModel'

describe('networkProfileModel', () => {
  it('derives the network simulation mode the engine runs', () => {
    expect(effectiveNetworkSimulationMode(undefined)).toBe('')
    expect(effectiveNetworkSimulationMode({})).toBe('')
    expect(effectiveNetworkSimulationMode({ mode: 'max', latency_ms: 10 })).toBe('max')
    expect(effectiveNetworkSimulationMode({ preset: 't1' })).toBe('preset')
    expect(effectiveNetworkSimulationMode({ latency_ms: 200 })).toBe('custom')
    expect(effectiveNetworkSimulationMode({ upload_kbps: 768 })).toBe('custom')
    expect(effectiveNetworkSimulationMode({ download_kbps: 1600 })).toBe('custom')
    expect(effectiveNetworkSimulationMode({ jitter_ms: 5 })).toBe('custom')
    expect(effectiveNetworkSimulationMode({ packet_loss_pct: 1.5 })).toBe('custom')
  })

  it('writes the implied mode only for values that select one', () => {
    expect(withImpliedNetworkSimulationMode({ latency_ms: 300 })).toEqual({ mode: 'custom', latency_ms: 300 })
    expect(withImpliedNetworkSimulationMode({ preset: 'dsl' })).toEqual({ mode: 'preset', preset: 'dsl' })
    expect(withImpliedNetworkSimulationMode({ mode: 'max', latency_ms: 300 })).toEqual({ mode: 'max', latency_ms: 300 })
    expect(withImpliedNetworkSimulationMode({ jitter_ms: 5 })).toEqual({ jitter_ms: 5 })
  })

  it('removes an implied mode again when the value that implied it is cleared', () => {
    expect(withImpliedNetworkSimulationMode({ mode: 'custom' }, { mode: 'custom', latency_ms: 300 })).toEqual({})
    expect(withImpliedNetworkSimulationMode({ mode: 'preset', preset: undefined }, { mode: 'preset', preset: 'dsl' })).toEqual({ preset: undefined })
    expect(withImpliedNetworkSimulationMode({ mode: 'custom', latency_ms: 300 }, { mode: 'custom', latency_ms: 300, bandwidth_kbps: 512 })).toEqual({ mode: 'custom', latency_ms: 300 })
    // A mode the previous values did not imply was chosen in the Mode select: keep it.
    expect(withImpliedNetworkSimulationMode({ mode: 'custom', latency_ms: 300 }, { mode: 'custom' })).toEqual({ mode: 'custom', latency_ms: 300 })
    expect(withImpliedNetworkSimulationMode({ mode: 'max' }, { mode: 'max', latency_ms: 300 })).toEqual({ mode: 'max' })
    // A mode picked explicitly stays, even where later values would have implied it.
    expect(withImpliedNetworkSimulationMode({ mode: 'custom' }, { mode: 'custom', latency_ms: 300 }, true)).toEqual({ mode: 'custom' })
  })

  it('lists the runtime presets in catalog order', () => {
    // The generated catalog carries httpcontract.NetworkPresetNames().
    expect(NETWORK_PRESET_OPTIONS.map(option => option.value)).toEqual(runtimeConfigField('web_runtime.network_simulation.preset')?.options?.filter(Boolean))
    expect(NETWORK_PRESET_OPTIONS.map(option => option.value)).toEqual(['56k', 'dsl', 't1', '10mbps', '3g', '4g', 'lte', '5g_sub6', '5g_mmwave', 'fiber'])
    expect(knownNetworkPreset(' LTE ')).toBe(true)
    expect(knownNetworkPreset('5g')).toBe(false)
  })
})
