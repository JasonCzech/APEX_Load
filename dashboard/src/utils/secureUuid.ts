// One version-4 UUID helper for request and session identities.
// crypto.randomUUID exists only in secure contexts (HTTPS, localhost);
// getRandomValues also works over plain HTTP.

/** Formats 16 random bytes as a version-4 UUID (sets the version and variant bits). */
export function uuidV4FromBytes(bytes: Uint8Array): string {
  bytes[6] = (bytes[6] & 0x0f) | 0x40
  bytes[8] = (bytes[8] & 0x3f) | 0x80
  const hex = Array.from(bytes, value => value.toString(16).padStart(2, '0')).join('')
  return `${hex.slice(0, 8)}-${hex.slice(8, 12)}-${hex.slice(12, 16)}-${hex.slice(16, 20)}-${hex.slice(20)}`
}

/** A random version-4 UUID from a cryptographically secure source, or '' when there is none. */
export function secureRandomUuid(cryptoSource: Crypto | null | undefined = typeof globalThis !== 'undefined' ? globalThis.crypto : undefined): string {
  if (typeof cryptoSource?.randomUUID === 'function') return cryptoSource.randomUUID()
  if (typeof cryptoSource?.getRandomValues === 'function') return uuidV4FromBytes(cryptoSource.getRandomValues(new Uint8Array(16)))
  return ''
}
