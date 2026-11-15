import type { PartialRuntimeSettingsOverride } from '../types/runtimeSettings'
import { planEntryTypedCredentialPaths } from './executionPlanRuntimeSecrets'

/**
 * Drafts keep runtime override rows as written, so the rows inside one are
 * checked with the typed-credential classifier execution plan rows use
 * (planEntryTypedCredentialPaths; the server applies the same rule to
 * scenario drafts, pkg/api/scenario_draft_credentials.go): every credential
 * leaf, header, env value, URL and native protocol credential must be a
 * {{secret.NAME}} reference.
 */

/** One runtime override row of a draft and where it sits. */
export interface DraftRuntimeRow { path: string, row: Record<string, unknown> }

const record = (value: unknown): value is Record<string, unknown> => !!value && typeof value === 'object' && !Array.isArray(value)

const MASK = /\[REDACTED\]|%5BREDACTED%5D/i

/**
 * A copy of a draft without the value-free redaction placeholder a masked
 * read returns: an object member whose string carries it is dropped, an array
 * string that carries it becomes empty (so indices stay).
 */
export function withoutRedactionMasks<T>(value: T): T {
  if (Array.isArray(value)) return value.map(item => typeof item === 'string' && MASK.test(item) ? '' : withoutRedactionMasks(item)) as T
  if (!record(value)) return value
  const out: Record<string, unknown> = {}
  for (const [name, child] of Object.entries(value)) {
    if (typeof child === 'string' && MASK.test(child)) continue
    out[name] = withoutRedactionMasks(child)
  }
  return out as T
}

/**
 * Stands in for a masked http.auth password or token when a row is classified
 * without its placeholders: the placeholder stands for a stored credential, so
 * the block's username is not its only credential (server:
 * scenarioDraftStoredCredentialStandIn).
 */
const STORED_CREDENTIAL_STAND_IN = '{{secret.REDACTED}}'

const MASK_ALL = /\[REDACTED\]|%5BREDACTED%5D/gi

/**
 * The string with each placeholder inside it replaced by a reference stand-in,
 * or undefined when the string is only the placeholder (dropped, as
 * withoutRedactionMasks drops it).
 */
function partialMaskAsReference(text: string): string | undefined {
  const replaced = text.replace(MASK_ALL, STORED_CREDENTIAL_STAND_IN)
  return replaced.trim() === STORED_CREDENTIAL_STAND_IN ? undefined : replaced
}

/**
 * A copy of a row with each placeholder inside a longer string (a masked URL
 * user info or query value, a masked cookie pair) replaced by a reference
 * stand-in, so the rest of the string, which the user may have typed into,
 * is still classified (server: withPartialMasksAsReferences).
 */
function withPartialMasksAsReferences<T>(value: T): T {
  if (Array.isArray(value)) return value.map(item => typeof item === 'string' && MASK.test(item) ? partialMaskAsReference(item) ?? '' : withPartialMasksAsReferences(item)) as T
  if (!record(value)) return value
  const out: Record<string, unknown> = {}
  for (const [name, child] of Object.entries(value)) {
    if (typeof child === 'string' && MASK.test(child)) {
      const replaced = partialMaskAsReference(child)
      if (replaced !== undefined) out[name] = replaced
      continue
    }
    out[name] = withPartialMasksAsReferences(child)
  }
  return out as T
}

/**
 * withoutRedactionMasks of one runtime override row for the credential
 * classifier: a masked http.auth password or token is kept as a reference
 * stand-in instead of dropped, and a placeholder inside a longer string is
 * replaced by one, so a typed credential beside it is found (server:
 * scenarioDraftRowWithoutMasks).
 */
export function rowWithoutRedactionMasks(row: Record<string, unknown>): Record<string, unknown> {
  const stripped = withPartialMasksAsReferences(row)
  const auth = record(row.http) && record(row.http.auth) ? row.http.auth : undefined // runtime-row-v1-write: every carried auth leaf is classified, listed or not
  const strippedAuth = record(stripped.http) && record(stripped.http.auth) ? stripped.http.auth : undefined
  if (!auth || !strippedAuth) return stripped
  for (const key of ['password', 'token']) {
    const value = auth[key]
    if (typeof value === 'string' && MASK.test(value)) strippedAuth[key] = STORED_CREDENTIAL_STAND_IN
  }
  return stripped
}

/** The rows a scenario form keeps: the scenario's and each group's. */
export function scenarioFormRuntimeRows(form: unknown): DraftRuntimeRow[] {
  if (!record(form)) return []
  const rows: DraftRuntimeRow[] = []
  if (record(form.runtime_settings)) rows.push({ path: 'scenario', row: form.runtime_settings })
  if (Array.isArray(form.groups)) {
    form.groups.forEach((group, index) => {
      if (record(group) && record(group.runtimeSettings)) {
        const name = typeof group.name === 'string' && group.name.trim() ? ` “${group.name.trim()}”` : ''
        rows.push({ path: `group ${index + 1}${name}`, row: group.runtimeSettings })
      }
    })
  }
  return rows
}

/** The row's typed credential paths. A row of another shape fails closed. */
export function runtimeRowTypedCredentialPaths(row: Record<string, unknown>): string[] {
  try {
    return planEntryTypedCredentialPaths(row as PartialRuntimeSettingsOverride)
  } catch {
    return ['runtime settings']
  }
}

/** Each row's typed credentials, as "path (where)". */
export function draftTypedCredentialPaths(rows: DraftRuntimeRow[], options: { allowMasks?: boolean } = {}): string[] {
  const found: string[] = []
  for (const { path, row } of rows) {
    const checked = options.allowMasks ? rowWithoutRedactionMasks(row) : row
    for (const leaf of runtimeRowTypedCredentialPaths(checked)) found.push(`${leaf} (${path})`)
  }
  return found
}

/**
 * Clears one typed credential the classifier reported, by its dotted path
 * (map keys may themselves hold dots; a default header list entry is named by
 * its header). Says whether it cleared a string.
 */
export function clearRuntimeRowPath(row: Record<string, unknown>, path: string): boolean {
  const segments = path.split('.')
  const visit = (node: unknown, at: number): boolean => {
    if (at >= segments.length) return false
    for (let end = segments.length; end > at; end--) {
      const key = segments.slice(at, end).join('.')
      if (Array.isArray(node)) {
        const index = /^\d+$/.test(key) ? Number(key) : -1
        if (index >= 0 && index < node.length) {
          if (end === segments.length && typeof node[index] === 'string') { node[index] = ''; return true }
          if (visit(node[index], end)) return true
        }
        // A default header list entry is reported by its header name.
        if (end === segments.length) {
          const entry = node.find(item => record(item) && item.name === key)
          if (record(entry) && typeof entry.value === 'string') { entry.value = ''; return true }
        }
        continue
      }
      if (!record(node) || !Object.prototype.hasOwnProperty.call(node, key)) continue
      if (end === segments.length) {
        if (typeof node[key] === 'string') { node[key] = ''; return true }
        continue
      }
      if (visit(node[key], end)) return true
    }
    return false
  }
  return visit(row, 0)
}

/**
 * Clears the typed credentials of each row in place (a draft stored before
 * drafts refused them) and returns what was cleared, as "path (where)".
 * Placeholders are left as they are.
 */
export function withholdDraftTypedCredentials(rows: DraftRuntimeRow[]): string[] {
  const withheld: string[] = []
  for (const { path, row } of rows) {
    for (const leaf of runtimeRowTypedCredentialPaths(rowWithoutRedactionMasks(row))) {
      if (clearRuntimeRowPath(row, leaf)) withheld.push(`${leaf} (${path})`)
    }
  }
  return withheld
}
