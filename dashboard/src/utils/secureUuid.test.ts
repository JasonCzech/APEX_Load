import { describe, expect, it } from 'vitest'

import { secureRandomUuid, uuidV4FromBytes } from './secureUuid'

const V4 = /^[\da-f]{8}-[\da-f]{4}-4[\da-f]{3}-[89ab][\da-f]{3}-[\da-f]{12}$/

describe('secureRandomUuid', () => {
  it('uses randomUUID where it exists', () => {
    expect(secureRandomUuid({ randomUUID: () => 'from-random-uuid' } as unknown as Crypto)).toBe('from-random-uuid')
  })
  it('builds a version-4 UUID from getRandomValues without randomUUID', () => {
    const source = { getRandomValues: (bytes: Uint8Array) => bytes.fill(0xff) } as unknown as Crypto
    const value = secureRandomUuid(source)
    expect(value).toMatch(V4)
    expect(value).toBe('ffffffff-ffff-4fff-bfff-ffffffffffff')
  })
  it('returns nothing rather than a predictable identity without a secure source', () => {
    expect(secureRandomUuid(null)).toBe('')
    expect(secureRandomUuid({} as Crypto)).toBe('')
  })
  it('sets the version and variant bits', () => {
    expect(uuidV4FromBytes(new Uint8Array(16))).toBe('00000000-0000-4000-8000-000000000000')
  })
})
