// Disclosure-only dashboard mirror of pkg/credential. Keep the policy here so
// every client preview can share one conservative classifier without importing
// credential-bearing source data or duplicating regular expressions.
const sensitiveCredentialNames = new Set([
  'accesskey', 'accesskeyid', 'accesstoken', 'accountkey', 'acktoken', 'apikey', 'apitoken',
  'auth', 'authentication', 'authorization', 'basicauth',
  'clientsecret', 'connectionstring', 'cookie', 'credential', 'credentials', 'csrf',
  'csrftoken', 'deliverytag', 'dsn', 'idsecret', 'idtoken',
  'jmssettlementtoken', 'locktoken', 'password', 'pass', 'passcode', 'passcodekey', 'unlockkey', 'passphrase', 'passwd',
  'privatekey', 'proxyauthorization', 'pw', 'pwd', 'receipthandle',
  'refreshtoken', 'sas', 'saskey', 'sassignature', 'secret',
  'secretaccesskey', 'sharedaccesskey', 'sharedaccesssignature',
  'session', 'sessionid', 'sessiontoken', 'sid', 'storagestate',
  'settlementtoken', 'signature', 'token', 'xsrf', 'xsrftoken',
])

// A credential component followed by one of these final words describes the
// credential rather than holding it (session_feature_flags, token_type).
// URL words stay out: a sas_url can carry the credential itself.
const credentialPropertyWords = new Set([
  'count', 'duration', 'enabled', 'expiration', 'expires', 'expiry',
  'feature', 'features', 'flag', 'flags', 'length', 'method', 'mode',
  'timeout', 'ttl', 'type', 'version',
])

// A unit may follow a property word without changing what the name
// describes: session_timeout_ms is still a timeout. Keep in parity with
// pkg/credential credentialPropertyUnits.
const credentialPropertyUnits = new Set([
  'ms', 'millis', 'milliseconds', 's', 'sec', 'secs', 'seconds',
  'min', 'mins', 'minutes', 'us', 'ns',
])

const broadSensitiveHeaderNames = new Set([
  'authorization',
  'proxy-authorization',
  'cookie',
  'set-cookie',
  'x-api-key',
  'api-key',
])

const sensitiveHeaderFragments = [
  'authorization',
  'api-key',
  'apikey',
  'token',
  'secret',
  'credential',
  'csrf',
]

/** Keep this classifier in parity with pkg/credential.SensitiveName. */
export function normalizeCredentialPreviewName(value: string): string {
  let decoded = value.trim()
  for (let pass = 0; pass < 3; pass += 1) {
    try {
      const next = decodeURIComponent(decoded.replace(/\+/g, '%20'))
      if (next === decoded) break
      decoded = next
    } catch {
      break
    }
  }
  return decoded.toLowerCase().replace(/[^a-z0-9]+/g, '')
}

/**
 * Names of where a credential is used or which one it is, never the
 * credential: an OAuth token endpoint (the DSL's token_url, Kafka's
 * sasl.oauthbearer.token.endpoint.url) and the Event Hubs SAS policy name
 * (shared_access_key_name; the key itself is the connection string's
 * SharedAccessKey). Keep in parity with pkg/credential.NonCredentialName.
 * pkg/credential.SensitiveName (mirrored by isSensitiveCredentialPreviewName)
 * does not apply it; the disclosure projection (pkg/scriptdisclosure
 * isTokenEndpointKey and isNonSecretIdentifierKey) applies it to disclosed
 * field keys (isSensitiveCredentialPreviewKey), whose URL values it scans.
 */
export function isCredentialLocatorName(name: string): boolean {
  const normalized = normalizeCredentialPreviewName(name)
  return normalized === 'tokenurl' || normalized.endsWith('tokenendpointurl') || normalized === 'sharedaccesskeyname'
}

export function isSensitiveCredentialPreviewName(name: string): boolean {
  if (sensitiveCredentialNames.has(normalizeCredentialPreviewName(name))) return true
  const parts = name.trim().split(/[^A-Za-z0-9]+/).filter(Boolean)
  // The property word is the last part, or the one before a final unit
  // (session_timeout_ms, token_ttl_seconds).
  let propertyIndex = parts.length - 1
  if (propertyIndex > 1 && credentialPropertyUnits.has(normalizeCredentialPreviewName(parts[propertyIndex]))) propertyIndex -= 1
  const describesCredential = parts.length > 1 && credentialPropertyWords.has(normalizeCredentialPreviewName(parts[propertyIndex]))
  for (let start = 0; start < parts.length; start += 1) {
    let combined = ''
    for (let end = start; end < parts.length && end < start + 4; end += 1) {
      combined += normalizeCredentialPreviewName(parts[end])
      if (sensitiveCredentialNames.has(combined) && !(describesCredential && end < propertyIndex)) return true
    }
  }
  return false
}

/** Keep this classifier in parity with pkg/credential.SensitiveHeader. */
export function isSensitiveCredentialPreviewHeader(name: string): boolean {
  const lower = name.trim().toLowerCase()
  if (broadSensitiveHeaderNames.has(lower)) return true
  if (sensitiveHeaderFragments.some(fragment => lower.includes(fragment))) return true
  if (lower === 'key' || lower.endsWith('-key') || lower.endsWith('_key')) return true
  return lower.split(/[-_. ]+/).some(part => part === 'auth' || part === 'key')
}

// Keep these in parity with pkg/credential recordedStateWords and
// credentialWords.
const recordedStateWords = new Set([
  'session', 'sessionid', 'sessiontoken', 'sid',
  'csrf', 'csrftoken', 'xsrf', 'xsrftoken',
  'trace', 'traceid', 'traceparent', 'tracestate',
  'span', 'spanid', 'correlation', 'correlationid',
  'conversation', 'conversationid', 'idempotency',
])
const credentialWords = new Set([
  'auth', 'authorization', 'authtoken', 'apikey',
  'password', 'passwd', 'secret', 'clientsecret', 'privatekey',
])

function hasHeaderWord(words: string[], vocabulary: Set<string>): boolean {
  return words.some((word, index) =>
    vocabulary.has(word) || (index + 1 < words.length && vocabulary.has(word + words[index + 1])))
}

/**
 * Keep this classifier in parity with pkg/credential.RecordedStateHeader:
 * cookies, and session, anti-forgery and tracing headers with no credential
 * word, are state the source recorded rather than credentials.
 */
export function isRecordedStateHeader(name: string): boolean {
  const lower = name.trim().toLowerCase()
  if (!lower) return false
  if (lower === 'cookie' || lower === 'set-cookie') return true
  const words = lower.split(/[^\p{L}\p{N}]+/u).filter(Boolean)
  return hasHeaderWord(words, recordedStateWords) && !hasHeaderWord(words, credentialWords)
}

// A field key: a credential name or header, except a credential locator,
// which the header heuristic (any "token" or "key" part) would otherwise mask.
export function isSensitiveCredentialPreviewKey(name: string): boolean {
  if (isCredentialLocatorName(name)) return false
  return isSensitiveCredentialPreviewName(name) || isSensitiveCredentialPreviewHeader(name)
}
