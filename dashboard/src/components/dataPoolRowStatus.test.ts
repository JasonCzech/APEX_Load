import { describe, expect, it } from 'vitest'

import { isActiveDataPoolRowStatus } from './dataPoolRowStatus'

describe('isActiveDataPoolRowStatus', () => {
  it('blocks only the statuses runs skip, trimmed and in any case, as the controller does', () => {
    for (const status of [undefined, null, '', 'active', 'Active', 'ready', 'available', ' tagged ']) expect(isActiveDataPoolRowStatus(status)).toBe(true)
    for (const status of ['consumed', 'used', 'disabled', ' disabled ', 'Inactive', 'EXHAUSTED']) expect(isActiveDataPoolRowStatus(status)).toBe(false)
  })
})
