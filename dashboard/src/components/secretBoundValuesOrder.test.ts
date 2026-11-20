import { describe, expect, it } from 'vitest'

import { boundValueDrafts, newBoundValueDraft, sameBoundValues, toBoundValues } from './secretBoundValues'

// The server (pkg/secretstore/bound_values.go CanonicalBoundValues) sorts bound
// value names by byte order and returns them in that stored order.
const serverOrder = (names: string[]) => [...names].sort((a, b) => (a < b ? -1 : a > b ? 1 : 0))

describe('bound value ordering', () => {
  it('treats server-ordered bound values as unchanged when nothing was edited', () => {
    const server = serverOrder(['host_name', 'host2']).map(name => ({ name, value: `v-${name}` }))
    expect(server.map(item => item.name)).toEqual(['host2', 'host_name'])
    // Opening the editor seeds drafts from the server list, then dirty = !sameBoundValues(toBoundValues(drafts), server)
    const drafts = boundValueDrafts(server)
    expect(toBoundValues(drafts).map(item => item.name)).toEqual(['host2', 'host_name'])
    expect(sameBoundValues(toBoundValues(drafts), server)).toBe(true)
  })

  it('compares a drafted list with the stored one in stored order', () => {
    expect(sameBoundValues(
      toBoundValues([newBoundValueDraft('host2', 'a'), newBoundValueDraft('host_name', 'b')]),
      [{ name: 'host2', value: 'a' }, { name: 'host_name', value: 'b' }],
    )).toBe(true)
  })
})
