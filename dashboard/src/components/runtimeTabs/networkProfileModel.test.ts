import { describe, expect, it } from 'vitest'
import { effectiveNetworkSimulationMode, withImpliedNetworkSimulationMode } from './networkProfileModel'

describe('networkProfileModel', () => {
  it('derives the network simulation mode the engine runs', () => {
    expect(effectiveNetworkSimulationMode(undefined)).toBe('')
    expect(effectiveNetworkSimulationMode({})).toBe('')
    expect(effectiveNetworkSimulationMode({ mode: 'max', latency_ms: 10 })).toBe('max')
    expect(effectiveNetworkSimulationMode({ preset: 't1' })).toBe('preset')
    expect(effectiveNetworkSimulationMode({ latency_ms: 200 })).toBe('custom')
    expect(effectiveNetworkSimulationMode({ jitter_ms: 5 })).toBe('custom')
    expect(effectiveNetworkSimulationMode({ packet_loss_pct: 1.5 })).toBe('custom')
  })

  it('writes the implied mode only for values that select one', () => {
    expect(withImpliedNetworkSimulationMode({ latency_ms: 300 })).toEqual({ mode: 'custom', latency_ms: 300 })
    expect(withImpliedNetworkSimulationMode({ preset: 'dsl' })).toEqual({ mode: 'preset', preset: 'dsl' })
    expect(withImpliedNetworkSimulationMode({ mode: 'max', latency_ms: 300 })).toEqual({ mode: 'max', latency_ms: 300 })
    expect(withImpliedNetworkSimulationMode({ jitter_ms: 5 })).toEqual({ jitter_ms: 5 })
  })
})
