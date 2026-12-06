import { describe, expect, it } from 'vitest'

import { csiAnatomy } from './__fixtures__/csi2611'
import { anatomyPhaseAverage } from './phaseAveragesModel'

describe('anatomyPhaseAverage', () => {
  it('weights each request by its samples', () => {
    // 12 ms over 1,000 samples and 9 ms over 900.
    expect(anatomyPhaseAverage(csiAnatomy, 'download')).toBeCloseTo((12 * 1000 + 9 * 900) / 1900, 6)
    expect(anatomyPhaseAverage(csiAnatomy, 'unsplit')).toBe(0)
    expect(anatomyPhaseAverage(undefined, 'download')).toBeUndefined()
  })
})
