import { describe, expect, it } from 'vitest'

import { applyParameterTypeDefaults } from './scriptParameterFormat'

describe('applyParameterTypeDefaults', () => {
  it('seeds a 0–100 range for a new random number', () => {
    const result = applyParameterTypeDefaults(
      { name: 'n', type: 'list' },
      'random_number',
    )
    expect(result.min).toBe(0)
    expect(result.max).toBe(100)
  })

  it('keeps an existing range untouched', () => {
    const result = applyParameterTypeDefaults(
      { name: 'n', type: 'random_number', min: 5, max: 9 },
      'random_number',
    )
    expect(result.min).toBe(5)
    expect(result.max).toBe(9)

    const partial = applyParameterTypeDefaults(
      { name: 'n', type: 'random_number', min: 5 },
      'random_number',
    )
    expect(partial.min).toBe(5)
    expect(partial.max).toBeUndefined()
  })
})
