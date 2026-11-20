import type { SecretBoundValue } from '../types/secrets'

// Bound values are named, non-secret values stored with a secret, such as the
// user name that belongs to a password. Scripts read one as
// {{secret.NAME:field}}. These rules mirror the controller's
// (pkg/credential/bound_values.go, pkg/secretstore/bound_values.go); the
// controller stays authoritative and returns the same wording.

export const MAX_BOUND_VALUES = 16
export const MAX_BOUND_VALUE_BYTES = 1024
export const BOUND_VALUE_SEPARATOR = ':'

const boundValueNamePattern = /^[A-Za-z][A-Za-z0-9_]{0,31}$/
const secretNamePattern = /^[A-Za-z0-9_.-]{1,249}$/
const reservedBoundValueNames = new Set(['value', 'secret', 'name'])

// PARITY: pkg/credential (sensitiveNames, credentialPropertyWords,
// credentialPropertyUnits, PasswordLikeName, NonCredentialName) and
// pkg/credential/bound_values.go (boundValueCredentialWords). The shared table
// pkg/credential/testdata/bound_value_names.json pins both sides.
const sensitiveNames = new Set([
  'accesskey', 'accesskeyid', 'accesstoken', 'accountkey', 'acktoken', 'apikey', 'apitoken', 'auth',
  'authentication', 'authorization', 'basicauth', 'clientsecret', 'connectionstring', 'cookie', 'credential', 'credentials',
  'csrf', 'csrftoken', 'deliverytag', 'dsn', 'idsecret', 'idtoken', 'jmssettlementtoken', 'locktoken',
  'password', 'pass', 'passcode', 'passphrase', 'passwd', 'privatekey', 'proxyauthorization', 'pw',
  'pwd', 'receipthandle', 'refreshtoken', 'sas', 'saskey', 'sassignature', 'secret', 'secretaccesskey',
  'sharedaccesskey', 'sharedaccesssignature', 'session', 'sessionid', 'sessiontoken', 'sid', 'storagestate', 'settlementtoken',
  'signature', 'token', 'xsrf', 'xsrftoken',
])
const credentialPropertyWords = new Set(['count', 'duration', 'enabled', 'expiration', 'expires', 'expiry', 'feature', 'features', 'flag', 'flags', 'length', 'method', 'mode', 'timeout', 'ttl', 'type', 'version'])
const credentialPropertyUnits = new Set(['ms', 'millis', 'milliseconds', 's', 'sec', 'secs', 'seconds', 'min', 'mins', 'minutes', 'us', 'ns'])
// Credential words refused anywhere in a name, run together or not.
const boundValueCredentialWords = ['accesskey', 'apikey', 'bearer', 'cookie', 'credential', 'jwt', 'passcode', 'passphrase', 'passwd', 'password', 'privatekey', 'privkey', 'saskey', 'secret', 'signature', 'token']

function normalizeName(name: string): string {
  return name.toLowerCase().replace(/[^a-z0-9]/g, '')
}

// pkg/credential SensitiveName for a bound value name (ASCII, never encoded).
function sensitiveName(name: string): boolean {
  if (sensitiveNames.has(normalizeName(name))) return true
  const parts = name.split(/[^A-Za-z0-9]+/).filter(Boolean)
  // The property word is the last component, or the one before a final unit
  // (session_timeout_ms): a credential word before it names a property.
  let propertyIndex = parts.length - 1
  if (propertyIndex > 1 && credentialPropertyUnits.has(normalizeName(parts[propertyIndex]))) propertyIndex -= 1
  const describesCredential = parts.length > 1 && credentialPropertyWords.has(normalizeName(parts[propertyIndex]))
  for (let start = 0; start < parts.length; start += 1) {
    let combined = ''
    for (let end = start; end < parts.length && end < start + 4; end += 1) {
      combined += normalizeName(parts[end])
      if (sensitiveNames.has(combined) && !(describesCredential && end < propertyIndex)) return true
    }
  }
  return false
}

// pkg/credential PasswordLikeName.
function passwordLikeName(name: string): boolean {
  const normalized = normalizeName(name)
  if (normalized === 'pw') return true
  if (['password', 'passwd', 'passcode', 'passphrase', 'secret'].some(word => normalized.includes(word))) return true
  return ['pwd', 'pass', 'pin', 'otp'].some(word => normalized.endsWith(word))
}

// pkg/credential NonCredentialName.
function nonCredentialName(name: string): boolean {
  const normalized = normalizeName(name)
  return normalized === 'tokenurl' || normalized.endsWith('tokenendpointurl') || normalized === 'sharedaccesskeyname'
}

/** One editable bound value row; `id` keeps React keys stable while typing. */
export interface BoundValueDraft {
  id: string
  name: string
  value: string
}

let draftSequence = 0

export function newBoundValueDraft(name = '', value = ''): BoundValueDraft {
  draftSequence += 1
  return { id: `bound-value-${draftSequence}`, name, value }
}

export function boundValueDrafts(values: SecretBoundValue[] | undefined): BoundValueDraft[] {
  return (values || []).map(item => newBoundValueDraft(item.name, item.value))
}

/**
 * True when a bound value name reads like a credential, which must be its own
 * secret: pkg/credential/bound_values.go credentialLikeBoundValueName.
 * camelCase word breaks are kept (dbPassword is checked as db_password), and
 * run-together credential words are refused too.
 */
export function credentialLikeBoundValueName(name: string): boolean {
  if (nonCredentialName(name)) return false
  const words = name.replace(/([a-z0-9])([A-Z])/g, '$1_$2')
  if (sensitiveName(words) || passwordLikeName(name)) return true
  const normalized = normalizeName(name)
  return boundValueCredentialWords.some(word => normalized.includes(word))
}

/** The controller's message for a bound value name, or '' when it is accepted. */
export function boundValueNameIssue(raw: string): string {
  const name = raw.trim()
  if (!boundValueNamePattern.test(name)) return 'Bound value name must start with a letter and contain 1-32 letters, digits, or underscores.'
  const lower = name.toLowerCase()
  if (reservedBoundValueNames.has(lower)) return `Bound value name "${lower}" is reserved; choose another name.`
  if (credentialLikeBoundValueName(name)) return `Bound value "${lower}" looks like a credential; bound values are shown in clear, so store it as its own secret.`
  return ''
}

function byteLength(value: string): number {
  return new TextEncoder().encode(value).length
}

/** The controller's message for a bound value, or '' when it is accepted. */
export function boundValueValueIssue(name: string, value: string): string {
  const label = name.trim().toLowerCase() || 'value'
  const bytes = byteLength(value)
  if (bytes === 0 || bytes > MAX_BOUND_VALUE_BYTES) return `Bound value "${label}" must contain 1-${MAX_BOUND_VALUE_BYTES} bytes.`
  if (value !== value.trim()) return `Bound value "${label}" cannot start or end with whitespace.`
  // eslint-disable-next-line no-control-regex
  if (/[\u0000-\u001f\u007f]/.test(value)) return `Bound value "${label}" cannot contain control characters.`
  if (value.toLowerCase() === '[redacted]') return `Bound value "${label}" cannot be the [REDACTED] sentinel.`
  return ''
}

function isBlankDraft(draft: BoundValueDraft): boolean {
  return !draft.name.trim() && !draft.value
}

/**
 * The controller's message when a bound value is the secret's own value
 * (whitespace around the value aside), or ''. Bound values are shown in clear,
 * so a copy of the value there would expose it. Only a form that writes the
 * value checks this; editing bound values alone never can.
 */
export function boundValueRepeatingSecretValueIssue(values: SecretBoundValue[], secretValue: string): string {
  const value = secretValue.trim()
  if (!value) return ''
  const repeated = values.find(entry => entry.value === value)
  return repeated ? `Bound value "${repeated.name}" is the same as the secret value; bound values are shown in clear, so they cannot repeat it.` : ''
}

/**
 * The first problem with a set of drafts, or '' when they can be saved. Blank
 * rows are ignored. `secretValue` is the value the same form writes, if any.
 */
export function boundValueDraftsIssue(drafts: BoundValueDraft[], secretName = '', secretValue = ''): string {
  const filled = drafts.filter(draft => !isBlankDraft(draft))
  if (filled.length > MAX_BOUND_VALUES) return `A secret can carry at most ${MAX_BOUND_VALUES} bound values.`
  const seen = new Set<string>()
  for (const draft of filled) {
    const nameIssue = boundValueNameIssue(draft.name)
    if (nameIssue) return nameIssue
    const name = draft.name.trim().toLowerCase()
    if (seen.has(name)) return `Bound value "${name}" is listed more than once.`
    seen.add(name)
    const valueIssue = boundValueValueIssue(name, draft.value)
    if (valueIssue) return valueIssue
    if (secretName && secretName.length + 1 + name.length > 249) {
      return `Secret name and bound value name "${name}" together exceed 249 characters.`
    }
  }
  return boundValueRepeatingSecretValueIssue(toBoundValues(drafts), secretValue)
}

/** Canonical bound values: lower-case names, sorted, blank rows dropped. */
export function toBoundValues(drafts: BoundValueDraft[]): SecretBoundValue[] {
  return drafts
    .filter(draft => !isBlankDraft(draft))
    .map(draft => ({ name: draft.name.trim().toLowerCase(), value: draft.value }))
    // Code-unit order, as the controller stores them (Go byte order for these
    // ASCII names): a locale order would read an unchanged list as edited.
    .sort((left, right) => (left.name < right.name ? -1 : left.name > right.name ? 1 : 0))
}

export function sameBoundValues(left: SecretBoundValue[] | undefined, right: SecretBoundValue[] | undefined): boolean {
  return JSON.stringify(left || []) === JSON.stringify(right || [])
}

/** A secret reference target split into its secret name and optional bound value name. */
export interface SecretReferenceTarget {
  name: string
  field?: string
}

/**
 * Parses the text after "secret." in a template: NAME or NAME:field. Returns
 * null for anything the controller would refuse (whitespace around the
 * separator, a second separator, an empty half).
 */
export function parseSecretReferenceTarget(raw: string): SecretReferenceTarget | null {
  const target = raw.trim()
  const separator = target.indexOf(BOUND_VALUE_SEPARATOR)
  if (separator < 0) return secretNamePattern.test(target) ? { name: target } : null
  const name = target.slice(0, separator)
  const field = target.slice(separator + 1)
  if (field.includes(BOUND_VALUE_SEPARATOR) || !secretNamePattern.test(name) || !boundValueNamePattern.test(field)) return null
  if (target.length > 249) return null
  return { name, field: field.toLowerCase() }
}

/** The script reference for one bound value of a secret. */
export function secretBoundValueReference(secretName: string, field: string): string {
  return `{{secret.${secretName}${BOUND_VALUE_SEPARATOR}${field}}}`
}
