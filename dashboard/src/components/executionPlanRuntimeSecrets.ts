import type { PartialRuntimeSettingsOverride } from '../types/runtimeSettings'
import {
  hasCredentialShapedText,
  headerNeedsReference,
  isCredentialShapedValue,
  isProjectSecretReference as isPlanSecretReference,
  isSchemedProjectSecretReference as isSchemedSecretReference,
  isSensitiveSettingName,
  protocolCredentialLeaves,
  protocolPlanTypedCredentialPaths,
  urlCarriesTypedCredential,
} from './runtime-settings/protocolCredentialLeaves'
import { isRuntimeSensitiveName } from './runtime-settings/runtimeCredentialNames'
import { effectiveRuntimeFieldLabel } from './runtime-settings/effectiveRuntimeSummaryModel'

/**
 * Execution plan entries store runtime_overrides as written: plans have no
 * protect/reconcile pass (pkg/api/execution_plan_service.go), and a read only
 * masks typed credentials an older row still holds (maskExecutionPlanForResponse
 * in pkg/api/execution_plan_runtime_secrets.go). So every secret-bearing field
 * the run-side protect pass covers must hold only references to project
 * credentials, never a typed value and never a controller-reserved
 * APEX_RUNTIME_OVERRIDE_* name. A value of references only (one exact
 * reference, "Bearer {{secret.T}}", a Cookie of references, a URL whose
 * credential parts are references) is stored and run as written. The
 * reference, header, cookie and URL checks are the shared ones the native
 * protocol sections use (protocolCredentialLeaves), and the server's own
 * vectors (pkg/api/testdata/runtime_credential_vectors.json) pin both sides.
 */

/**
 * executionPlanVMValueCarriesTypedCredential: without a scheme, name@host is
 * an address (a mail recipient, a Kerberos principal), so it holds a
 * credential only as user:password@host; with a scheme any userinfo counts.
 */
function vmValueCarriesTypedCredential(raw: string): boolean {
  let value = raw.trim()
  if (!value.includes('://')) {
    const authority = /^([^/?#\s]*)@[^/?#\s]/.exec(value)
    if (authority && !authority[1].includes(':')) value = value.slice(authority[1].length + 1)
  }
  return urlCarriesTypedCredential(value)
}

/** A -Dname=value VM parameter whose name or value carries a credential. */
function vmParameterNeedsReference(parameter: string): boolean {
  const property = /^-D([^=]+)=(.*)$/i.exec(parameter.trim())
  if (property) {
    const [, name, value] = property
    if (!value.trim() || isSchemedSecretReference(value)) return false
    return isRuntimeSensitiveName(name) || hasCredentialShapedText(value) || vmValueCarriesTypedCredential(value)
  }
  return hasCredentialShapedText(parameter)
}

/**
 * The JVM arguments of a plan entry row that hold a credential, typed or as a
 * {{secret.NAME}} reference: JVM arguments are passed to the Java process as
 * written, so neither can run (validateExecutionPlanJavaVMParameters).
 */
export function planEntryJVMCredentialPaths(overrides?: PartialRuntimeSettingsOverride | null): string[] {
  const paths: string[] = []
  overrides?.java_vuser?.additional_vm_parameters?.forEach((parameter, index) => {
    if (vmParameterNeedsReference(parameter) || /\{\{\s*secret\./.test(parameter)) paths.push(`java_vuser.additional_vm_parameters.${index}`)
  })
  return paths
}

/**
 * httpAuthUsernameIsSoleCredential: an active http.auth block whose username
 * is its only credential (an API that takes its key as the Basic username).
 */
function httpAuthUsernameIsSoleCredential(auth?: { type?: string, username?: string, password?: string, token?: string }): boolean {
  const type = (auth?.type ?? '').trim().toLowerCase()
  return Boolean(auth?.username?.trim()) && type !== '' && type !== 'none' && !auth?.password?.trim() && !auth?.token?.trim()
}

/**
 * executionPlanRowInheritsHTTPAuthCredential: a partial row that leaves
 * http.auth's password or token to the scenario it layers over, so its
 * username is not known to be the block's only credential (the run judges
 * the merged block).
 */
function rowInheritsHTTPAuthCredential(fields?: string[]): boolean {
  if (!fields?.length) return false
  const normalized = fields.map((field) => field.trim().replace(/^config\./i, ''))
  const covers = (path: string) => normalized.some((field) => field === path || path.startsWith(`${field}.`))
  return !covers('http.auth.password') || !covers('http.auth.token')
}

/**
 * The paths of a plan entry row that hold a typed credential instead of a
 * project credential reference. Empty means the row is safe to store.
 */
export function planEntryTypedCredentialPaths(overrides?: PartialRuntimeSettingsOverride | null): string[] {
  if (!overrides) return []
  const paths: string[] = []
  const requireReference = (path: string, value?: string) => {
    if (value && value.trim() && !isPlanSecretReference(value)) paths.push(path)
  }
  const requireCleanURL = (path: string, value?: string) => {
    if (value && urlCarriesTypedCredential(value)) paths.push(path)
  }
  // A plain username is an identity and may be typed; it must be a reference
  // only when it is credential-shaped or the only credential of its block,
  // and then one exact reference (the run refuses "Bearer {{secret.X}}" there).
  const requireIdentityReference = (path: string, value: string | undefined, sole = false) => {
    if (!value || !value.trim() || isPlanSecretReference(value)) return
    if (sole || isCredentialShapedValue(value)) paths.push(path)
  }

  requireIdentityReference('soap.ws_security.username_token.username', overrides.soap?.ws_security?.username_token?.username)
  requireReference('soap.ws_security.username_token.password', overrides.soap?.ws_security?.username_token?.password)

  const http = overrides.http
  if (http) {
    requireIdentityReference('http.auth.username', http.auth?.username, httpAuthUsernameIsSoleCredential(http.auth) && !rowInheritsHTTPAuthCredential(overrides.override_fields))
    requireIdentityReference('http.proxy.username', http.proxy?.username)
    requireReference('http.auth.password', http.auth?.password)
    requireReference('http.auth.token', http.auth?.token)
    requireReference('http.proxy.password', http.proxy?.password)
    requireCleanURL('http.proxy.url', http.proxy?.url)
    requireCleanURL('http.proxy.pac_url', http.proxy?.pac_url)
    for (const [name, value] of Object.entries(http.default_headers ?? {})) {
      if (headerNeedsReference(name, value ?? '')) paths.push(`http.default_headers.${name}`)
    }
    for (const header of http.default_header_list ?? []) {
      if (headerNeedsReference(header.name ?? '', header.value ?? '')) paths.push(`http.default_header_list.${header.name}`)
    }
  }

  requireCleanURL('base_url', overrides.base_url)

  const browser = overrides.browser_config
  if (browser) {
    requireIdentityReference('browser_config.http_credentials.username', browser.http_credentials?.username)
    requireIdentityReference('browser_config.proxy.username', browser.proxy?.username)
    requireReference('browser_config.http_credentials.password', browser.http_credentials?.password)
    requireReference('browser_config.proxy.password', browser.proxy?.password)
    requireCleanURL('browser_config.proxy.server', browser.proxy?.server)
    // A Playwright cookies/localStorage snapshot is a session credential.
    requireReference('browser_config.storage_state', browser.storage_state)
    browser.client_certificates?.forEach((certificate, index) =>
      requireReference(`browser_config.client_certificates.${index}.passphrase`, certificate.passphrase))
    browser.session?.identities?.forEach((identity, index) => {
      requireReference(`browser_config.session.identities.${index}.password`, identity.password)
      requireReference(`browser_config.session.identities.${index}.storage_state`, identity.storage_state)
    })
    requireReference('browser_config.session.jwt.private_key', browser.session?.jwt?.private_key)
  }

  overrides.java_vuser?.additional_vm_parameters?.forEach((parameter, index) => {
    if (vmParameterNeedsReference(parameter)) paths.push(`java_vuser.additional_vm_parameters.${index}`)
  })

  // The native protocol sections' credential leaves (executionPlanProtocolCredentials).
  paths.push(...protocolPlanTypedCredentialPaths(overrides))
  for (const leaf of protocolCredentialLeaves(overrides)) {
    if (leaf.kind === 'identity') requireIdentityReference(leaf.path, leaf.value)
  }
  requireIdentityReference('websocket.subprotocol', overrides.websocket?.subprotocol)

  for (const [key, value] of Object.entries(overrides.env ?? {})) {
    if (!value || !value.trim() || isSchemedSecretReference(value)) continue
    if (isSensitiveSettingName(key) || isCredentialShapedValue(value)) paths.push(`env.${key}`)
  }
  return paths
}

/** The error shown when a plan entry row would store a typed credential. */
/** A setting as the editors name it; a list entry reads by its one-based position ("Additional JVM arguments, entry 2"). */
function credentialFieldLabel(path: string): string {
  const index = /^(.*)\.(\d+)$/.exec(path)
  return index ? `${effectiveRuntimeFieldLabel(index[1])}, entry ${Number(index[2]) + 1}` : effectiveRuntimeFieldLabel(path)
}

export function planEntryRuntimeSecretError(overrides?: PartialRuntimeSettingsOverride | null): string {
  const jvm = planEntryJVMCredentialPaths(overrides)
  if (jvm.length > 0) {
    return `Remove the credential from ${jvm.map(credentialFieldLabel).join(', ')}. JVM arguments are passed to the Java process as written, so neither a typed value nor a {{secret.NAME}} reference can run there.`
  }
  const paths = planEntryTypedCredentialPaths(overrides)
  if (paths.length === 0) return ''
  return `Use a {{secret.NAME}} reference to a project credential for ${paths.map(credentialFieldLabel).join(', ')}. Execution plans store runtime overrides as written, so typed passwords, tokens, URL credentials and credential-shaped usernames are not accepted.`
}

/** The reason shown beside a field whose typed value the server refused as a credential. */
export const PLAN_ENTRY_SERVER_CREDENTIAL_REASON = 'The server refused this value as a credential (it has the shape of a token or key). Use a {{secret.NAME}} reference to a project credential.'

/**
 * The entry and fields a plan save's 400 names when the server refuses typed
 * credentials ("entry 2 (Checkout): runtime_overrides http.auth.username, env.BUILD_SHA
 * must be {{secret.NAME}} references ...", or "... http.auth.username must be a
 * {{secret.NAME}} reference ..." for one field; validateExecutionPlanRuntimeOverrideSecrets),
 * or null for any other error. The server also refuses shapes the dashboard
 * does not mirror (a JWT, a high-entropy token), so its paths are mapped back
 * to the fields.
 */
export function planEntryServerCredentialRefusal(message: string): { entryIndex: number, paths: string[] } | null {
  const match = /^entry (\d+) \(.*\): runtime_overrides (.+?) must be (?:a )?\{\{secret\.NAME\}\} reference/s.exec(message)
  if (!match) return null
  const paths = match[2].split(', ').map(path => path.trim()).filter(Boolean)
  return paths.length > 0 ? { entryIndex: Number(match[1]) - 1, paths } : null
}

const PROTOCOL_SECTIONS = new Set(['kafka', 'jms', 'eventhubs', 'grpc', 'database', 'network', 'appium', 'java_http'])

/**
 * executionPlanPlaceholderInsideValue: the fields where a masked read can
 * leave the placeholder inside a longer value (URLs, headers, native protocol
 * sections). Elsewhere a masked read writes it as the whole value.
 */
function placeholderInsideValue(segments: string[]): boolean {
  const at = (index: number, name: string) => segments[index]?.toLowerCase() === name
  if (segments.length === 1 && at(0, 'base_url')) return true
  if (PROTOCOL_SECTIONS.has(segments[0]?.toLowerCase() ?? '')) return true
  if (at(0, 'http')) return at(1, 'default_headers') || at(1, 'default_header_list') || (at(1, 'proxy') && (at(2, 'url') || at(2, 'pac_url')))
  if (at(0, 'browser_config')) return at(1, 'proxy') && at(2, 'server')
  return false
}

/**
 * executionPlanRedactedPaths: the paths of a plan entry row that still hold
 * the [REDACTED] placeholder of a masked read, which the server refuses to
 * store. A redaction rule's replacement text is not a masked credential.
 */
export function planEntryRedactedPaths(row: unknown): string[] {
  const paths: string[] = []
  const walk = (segments: string[], node: unknown) => {
    if (Array.isArray(node)) {
      node.forEach((child, index) => walk([...segments, String(index)], child))
    } else if (node && typeof node === 'object') {
      for (const [key, child] of Object.entries(node)) walk([...segments, key], child)
    } else if (typeof node === 'string') {
      if (segments.length === 3 && /^redaction_rules$/i.test(segments[0]) && /^replacement$/i.test(segments[2])) return
      const whole = node.trim().toUpperCase() === '[REDACTED]'
      if (whole || (placeholderInsideValue(segments) && /\[REDACTED\]|%5BREDACTED%5D/i.test(node))) paths.push(segments.join('.'))
    }
  }
  walk([], row)
  return paths.sort()
}

/**
 * java_vuser fields plan entry rows gained with runtime overrides schema 1.
 * PARITY: executionPlanSchema1JavaVuserFields in pkg/api/execution_plan_runtime_secrets.go.
 */
export const SCHEMA1_JAVA_VUSER_FIELDS = ['startup_timeout_ms', 'action_timeout_ms', 'param_left_brace', 'param_right_brace']

const legacyOverrideFields = (row: unknown): string[] => {
  if (!row || typeof row !== 'object' || Array.isArray(row)) return []
  const fields = (row as Record<string, unknown>).override_fields
  return Array.isArray(fields) ? fields.filter((field): field is string => typeof field === 'string' && field.trim() !== '') : []
}

/** Whether an override_fields path names a setting schema 1 added (a native protocol section or a newer java_vuser field). */
function namesSchema1Setting(field: string): boolean {
  const segments = field.trim().split('.')
  const top = segments[0]?.toLowerCase() ?? ''
  if (PROTOCOL_SECTIONS.has(top)) return true
  return top === 'java_vuser' && SCHEMA1_JAVA_VUSER_FIELDS.includes(segments[1]?.toLowerCase() ?? '')
}

/**
 * planEntryLegacyIgnoredPaths: the settings a stored plan entry row saved
 * before runtime overrides schema 1 (schema 0 or omitted) holds that its runs
 * ignore: the native protocol sections and the java_vuser fields schema 1
 * added (prepareExecutionPlanEntryRuntimeOverrides in
 * pkg/api/execution_plan_runtime_secrets.go). Saving the plan again stamps
 * the current schema, and the run then applies them. A partial row (one with
 * override_fields) applies only the fields it names, and one naming such a
 * setting is refused (planEntryLegacyRefusedFields), so it ignores only the
 * newer java_vuser fields, and only when it names the whole java_vuser section.
 */
export function planEntryLegacyIgnoredPaths(row: unknown, schema: number | undefined): string[] {
  if ((schema ?? 0) > 0 || !row || typeof row !== 'object' || Array.isArray(row)) return []
  const fields = legacyOverrideFields(row)
  const partial = fields.length > 0
  const listsJavaSection = fields.some(field => /^(config\.)?java_vuser$/i.test(field.trim()))
  if (partial && !listsJavaSection) return []
  const paths: string[] = []
  if (!partial) {
    for (const [key, value] of Object.entries(row as Record<string, unknown>)) {
      if (PROTOCOL_SECTIONS.has(key) && value !== null && value !== undefined) paths.push(key)
    }
  }
  const java = (row as Record<string, unknown>).java_vuser
  if (java && typeof java === 'object' && !Array.isArray(java)) {
    for (const field of SCHEMA1_JAVA_VUSER_FIELDS) {
      const value = (java as Record<string, unknown>)[field]
      if (value !== null && value !== undefined && value !== '' && value !== 0) paths.push(`java_vuser.${field}`)
    }
  }
  return paths.sort()
}

/**
 * planEntryLegacyRefusedFields: the override_fields of a legacy partial row
 * (schema 0 or omitted) that name a setting schema 1 added. The run refuses
 * such a row (prepareExecutionPlanEntryRuntimeOverrides) until the plan is
 * saved again under the current schema.
 */
export function planEntryLegacyRefusedFields(row: unknown, schema: number | undefined): string[] {
  if ((schema ?? 0) > 0) return []
  return legacyOverrideFields(row).filter(namesSchema1Setting).map(field => field.trim()).sort()
}

export function planEntryLegacyIgnoredMessage(paths: readonly string[]): string {
  return `This entry was saved before plan runs applied ${paths.join(', ')}, so its runs ignore ${paths.length === 1 ? 'that setting' : 'those settings'}. Save the plan to apply ${paths.length === 1 ? 'it' : 'them'}.`
}

export function planEntryLegacyRefusedMessage(fields: readonly string[]): string {
  return `This entry was saved before plan runs applied ${fields.join(', ')}, so plan runs refuse it while it sets ${fields.length === 1 ? 'that setting' : 'those settings'}. Save the plan to apply ${fields.length === 1 ? 'it' : 'them'}.`
}
