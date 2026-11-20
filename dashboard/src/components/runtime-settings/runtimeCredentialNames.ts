import { isCredentialLocatorName, isSensitiveCredentialPreviewName, normalizeCredentialPreviewName } from '../credentialPreviewPolicy'

// Client mirror of the controller's runtime-override name rules, which decide
// which header, metadata, env and property names hold a credential when a
// scenario or plan row is saved and run:
//   - isRuntimeSensitiveName: pkg/scrub.SensitiveName (pkg/credential's
//     vocabulary plus camelCase and concatenated credential suffixes).
//   - isRuntimeSensitiveHeader: scrub.Policy{}.SensitiveHeader (the narrow
//     header rule: always-sensitive names, qualified API-key names, cookies,
//     then SensitiveName). The broad import-time header heuristic
//     (isSensitiveCredentialPreviewHeader) is deliberately not used: it
//     flags Idempotency-Key or X-Auth-Mode, which the controller stores as typed.
//   - isRuntimeSensitiveEnvKey: pkg/api sensitiveEnvKey.
//   - isRuntimeSensitivePropertyName: a native protocol property or Appium
//     capability name (pkg/api runtimeSettingNameCarriesCredential over
//     sensitiveEnvKey): bare session and auth words and credential locators
//     are not credentials there (Solace_JMS_Authentication_Scheme).
//   - isRuntimeSensitiveMetadataName: a gRPC metadata name (pkg/api
//     runtimeMetadataNameCarriesCredential): the listed credential headers,
//     then the header rule narrowed the same way (x-session-affinity).
// pkg/api/testdata/runtime_credential_vectors.json pins both sides.

const TERMINAL_CAMEL_CREDENTIAL_NOUNS = new Set([
  'password', 'passwd', 'passphrase', 'passcode', 'pwd',
  'token', 'secret',
  'apikey', 'apitoken', 'clientsecret', 'apisecret',
  'privatekey', 'secretkey', 'accesskey', 'sharedaccesskey',
  'accesstoken', 'refreshtoken', 'sessiontoken', 'idtoken',
  'csrftoken', 'xsrftoken', 'authtoken', 'authenticationtoken',
  'confirmationtoken', 'securitytoken', 'bearertoken',
])

const CONCATENATED_CREDENTIAL_SUFFIXES = [
  'password', 'passwd', 'passphrase', 'passcode',
  'authtoken', 'authenticationtoken', 'confirmationtoken',
  'accesstoken', 'refreshtoken', 'sessiontoken', 'securitytoken',
  'bearertoken', 'idtoken', 'csrftoken', 'xsrftoken', 'apitoken',
  'apikey', 'clientsecret', 'apisecret', 'privatekey', 'secretkey',
  'accesskey', 'sharedaccesskey',
]

/** pkg/credential alwaysSensitiveHeaders. */
const ALWAYS_SENSITIVE_HEADERS = new Set([
  'authorization', 'proxy-authorization', 'x-api-key', 'api-key', 'x-auth-token',
  'x-access-token', 'x-csrf-token', 'x-xsrf-token', 'x-session-id', 'x-amz-security-token',
  'x-jwt-assertion',
])

/** pkg/credential qualifiedKeyHeaderWords. */
const QUALIFIED_KEY_HEADER_WORDS = new Set([
  'subscription', 'functions', 'function', 'license', 'signing', 'encryption', 'master', 'account', 'shared',
])

/** pkg/credential credentialPropertyWords (a final word that describes a credential). */
const CREDENTIAL_PROPERTY_WORDS = new Set([
  'count', 'duration', 'enabled', 'expiration', 'expires', 'expiry',
  'feature', 'features', 'flag', 'flags', 'length', 'method', 'mode',
  'timeout', 'ttl', 'type', 'version',
])

/** legacySensitiveEnvKey's database, cache and broker DSN names. */
const DSN_KEY_MARKERS = ['database_url', 'db_url', 'jdbc_url', 'redis_url', 'cache_url', 'broker_url', 'amqp_url', 'dsn', 'connection_string']

function queryUnescape(value: string): string {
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
  return decoded
}

const isUpper = (char: string) => /\p{Lu}/u.test(char)
const isLowerOrDigit = (char: string) => /[\p{Ll}\p{Nd}]/u.test(char)
const isLower = (char: string) => /\p{Ll}/u.test(char)

/** scrub splitSensitiveIdentifierParts: separators, then camelCase boundaries. */
function identifierParts(name: string): string[] {
  const chunks = queryUnescape(name).split(/[^\p{L}\p{Nd}]+/u).filter(Boolean)
  const parts: string[] = []
  for (const chunk of chunks) {
    const runes = Array.from(chunk)
    let start = 0
    for (let index = 1; index < runes.length; index += 1) {
      const prev = runes[index - 1]
      const curr = runes[index]
      const split = (isLowerOrDigit(prev) && isUpper(curr))
        || (isUpper(prev) && isUpper(curr) && index + 1 < runes.length && isLower(runes[index + 1]))
      if (split) {
        parts.push(runes.slice(start, index).join(''))
        start = index
      }
    }
    parts.push(runes.slice(start).join(''))
  }
  return parts
}

/** pkg/credential.APIKeyQualifier: the part before a final "key" that makes the name an API key. */
function apiKeyQualifier(word: string): boolean {
  const lower = word.trim().toLowerCase()
  return QUALIFIED_KEY_HEADER_WORDS.has(lower) || lower.endsWith('api')
}

/**
 * pkg/scrub.SensitiveName: the stored-row rule (LegacySensitiveName), then
 * a qualified final "key" and a credential suffix spanning the last two
 * parts, so a separated name is classified alike in every letter case.
 */
export function isRuntimeSensitiveName(name: string): boolean {
  if (isSensitiveCredentialPreviewName(name)) return true
  if (isCredentialLocatorName(name)) return false
  const parts = identifierParts(name)
  if (parts.length === 0) return false
  const last = parts[parts.length - 1].toLowerCase()
  if (TERMINAL_CAMEL_CREDENTIAL_NOUNS.has(last)) return true
  if (parts.length < 2) return CONCATENATED_CREDENTIAL_SUFFIXES.some(suffix => last.endsWith(suffix))
  const previous = parts[parts.length - 2].toLowerCase()
  if (TERMINAL_CAMEL_CREDENTIAL_NOUNS.has(previous + last)) return true
  if (CONCATENATED_CREDENTIAL_SUFFIXES.some(suffix => last.endsWith(suffix))) return true
  if (last === 'key' && apiKeyQualifier(previous)) return true
  return CONCATENATED_CREDENTIAL_SUFFIXES.some(suffix => (previous + last).endsWith(suffix))
}

/** pkg/credential qualifiedKeyHeader: Ocp-Apim-Subscription-Key, x-functions-key, x-rapidapi-key. */
function qualifiedKeyHeader(lower: string): boolean {
  const parts = lower.split(/[-_. ]+/).filter(Boolean)
  if (parts.length < 2 || parts[parts.length - 1] !== 'key') return false
  return apiKeyQualifier(parts[parts.length - 2])
}

/** pkg/credential.RuntimeCredentialEnvName: GITHUB_PAT, AUTH_JWT, DB_CREDS, SQL_CONN_STR. */
export function isRuntimeCredentialEnvName(name: string): boolean {
  const parts = name.trim().toUpperCase().split(/[-_. ]+/).filter(Boolean)
  if (parts.length === 0) return false
  const last = parts[parts.length - 1]
  if (['PAT', 'JWT', 'BEARER', 'CREDS'].includes(last)) return true
  return last === 'STR' && parts.length >= 2 && parts[parts.length - 2] === 'CONN'
}

/** scrub.Policy{}.SensitiveHeader, in any letter case. */
export function isRuntimeSensitiveHeader(name: string): boolean {
  const lower = name.trim().toLowerCase()
  if (!lower) return false
  if (ALWAYS_SENSITIVE_HEADERS.has(lower)) return true
  if (lower === 'cookie' || lower === 'set-cookie') return true
  return qualifiedKeyHeader(lower) || isRuntimeSensitiveName(name)
}

/** pkg/credential.ReadableCredentialEnvName: API_TKN, DB_PW, CRED_ID. */
export function isReadableCredentialEnvName(name: string): boolean {
  const parts = name.trim().toUpperCase().split(/[-_. ]+/).filter(Boolean)
  const describesCredential = parts.length > 1
    && CREDENTIAL_PROPERTY_WORDS.has(parts[parts.length - 1].toLowerCase().replace(/[^a-z0-9]+/g, ''))
  return parts.some((part, index) =>
    ['TKN', 'SCRT', 'PRIVKEY', 'CRED', 'PW'].includes(part) && !(describesCredential && index < parts.length - 1))
}

/** pkg/api sensitiveEnvKey: a credential name, a readable one, or a DSN/connection-string name. */
export function isRuntimeSensitiveEnvKey(name: string): boolean {
  if (isRuntimeSensitiveName(name) || isReadableCredentialEnvName(name) || isRuntimeCredentialEnvName(name)) return true
  const normalized = name.trim().toLowerCase().replace(/[-. ]/g, '_')
  return DSN_KEY_MARKERS.some(marker => normalized === marker || normalized.endsWith(`_${marker}`))
}

/**
 * pkg/api bareSessionAuthNameParts: words that, in a property key or metadata
 * name, name a session or auth setting rather than credential material.
 */
const BARE_SESSION_AUTH_NAME_PARTS = new Set(['session', 'sessionid', 'sid', 'auth', 'authentication'])

/**
 * pkg/api runtimeSettingNameCarriesCredential: rule (a credential name rule)
 * applied to a free-text property key or metadata name, narrowed for such
 * names. A credential locator name is not one, and the bare session and auth
 * words count only beside a credential noun (session_token still is one).
 */
export function runtimeSettingNameCarriesCredential(name: string, rule: (name: string) => boolean): boolean {
  if (isCredentialLocatorName(name) || !rule(name)) return false
  const parts = name.split(/[^\p{L}\p{Nd}]+/u).filter(Boolean)
  const kept = parts.filter(part => !BARE_SESSION_AUTH_NAME_PARTS.has(normalizeCredentialPreviewName(part)))
  if (kept.length === parts.length) return true
  return kept.length > 0 && rule(kept.join('_'))
}

/** pkg/api runtimeCredentialRule.freeTextKey: a credential protocol property or capability name. */
export function isRuntimeSensitivePropertyName(name: string): boolean {
  return runtimeSettingNameCarriesCredential(name, isRuntimeSensitiveEnvKey)
}

/** pkg/api runtimeMetadataNameCarriesCredential: a credential gRPC metadata name, in any letter case. */
export function isRuntimeSensitiveMetadataName(name: string): boolean {
  return ALWAYS_SENSITIVE_HEADERS.has(name.trim().toLowerCase()) || runtimeSettingNameCarriesCredential(name, isRuntimeSensitiveHeader)
}
