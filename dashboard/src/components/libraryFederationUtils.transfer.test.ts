import { describe, expect, it } from 'vitest'

import { libraryTransferSummary } from './libraryFederationUtils'

describe('libraryTransferSummary', () => {
  it('says what needs attention, at most three items and a count of the rest', () => {
    expect(libraryTransferSummary('pull', { import: { items: [{ kind: 'script', source_instance_id: 's', source_item_id: 'a', local_item_id: 'a', action: 'created' }] } })).toBe('Pulled 1 item.')
    const warnings = ['one', 'two', 'three', 'four', 'five']
    expect(libraryTransferSummary('push', { import: { items: [], warnings } })).toBe('Pushed 0 items. On the remote instance, needs attention: one · two · three · and 2 more')
  })
})
