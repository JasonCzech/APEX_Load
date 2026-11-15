import { describe, expect, it } from 'vitest'

import { defaultValueLabel, runtimeFieldEffectiveDefault } from './runtimeEffectiveDefaults'

describe('runtimeFieldEffectiveDefault', () => {
  it('names the built-in value of a zero-sentinel field, not its 0 catalog default', () => {
    expect(runtimeFieldEffectiveDefault('error_handling.retry_after_max_ms')).toBe(60000)
    expect(runtimeFieldEffectiveDefault('config.error_handling.retry_after_max_ms')).toBe(60000)
    expect(runtimeFieldEffectiveDefault('log.max_response_bytes')).toBe('engine bound')
  })

  it('uses the catalog default elsewhere', () => {
    expect(runtimeFieldEffectiveDefault('think_time.multiplier')).toBe(1)
    expect(defaultValueLabel('config.think_time.multiplier')).toBe('Default (1)')
    expect(defaultValueLabel('config.base_url')).toBe('Default')
  })
})
