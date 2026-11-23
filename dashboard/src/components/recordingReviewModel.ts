import type { ScriptActionDefinition, ScriptDefinition } from '../types/scripts'
import { rawHttpSequenceRequest } from './scriptActionHelpers'
import { buildScriptPhaseActionRows, containerChildSteps, debugContainerKind } from './scriptEditorWorkbench'

// The steps a converted recording replays, in order, for review before it is
// saved: every leaf action of every phase, with containers (HTTP sequences,
// control flow) opened up.
export interface RecordedStepRow {
  index: number
  name: string
  method: string
  target: string
  transaction: string
  thinkTime: string
  checks: number
  extracts: number
}

// A converted recording's review shows at most this many steps; the editor
// shows the rest.
export const RECORDING_REVIEW_STEP_LIMIT = 200

export function recordedScriptSteps(script: ScriptDefinition | null | undefined): RecordedStepRow[] {
  if (!script) return []
  const rows: RecordedStepRow[] = []
  // raw is an HTTP sequence's own request object: the child view of it drops
  // the think time.
  const visit = (action: ScriptActionDefinition, raw?: ScriptActionDefinition | null) => {
    const kind = debugContainerKind(action)
    if (kind) {
      containerChildSteps(action, kind).forEach(child =>
        visit(child.action, child.requestIndex === undefined ? null : rawHttpSequenceRequest(action, child.requestIndex)),
      )
      return
    }
    rows.push({
      index: rows.length + 1,
      name: action.name || action.type,
      method: (action.method || action.type || '').toUpperCase(),
      target: action.target || '',
      transaction: typeof action.metadata?.source_transaction === 'string' ? action.metadata.source_transaction : '',
      thinkTime: formatStepThinkTime(raw || action),
      checks: action.assertions?.length || 0,
      extracts: action.extractors?.length || 0,
    })
  }
  buildScriptPhaseActionRows(script).forEach(row => visit(row.action))
  return rows
}

// formatStepThinkTime words a step's own pause ("1.5 s after"); blank when
// the step uses the script's think time.
export function formatStepThinkTime(action: ScriptActionDefinition): string {
  const thinkTime = action.think_time
  if (!thinkTime || thinkTime.ignore) return ''
  const ms = thinkTime.mean_ms ?? thinkTime.min_ms
  if (typeof ms !== 'number' || !Number.isFinite(ms) || ms <= 0) return ''
  const amount = ms < 1000 ? `${Math.round(ms)} ms` : `${(ms / 1000).toFixed(1)} s`
  return action.think_time_after ? `${amount} after` : `${amount} before`
}

// sentenceCaseNote capitalizes a server note that starts with a plain
// lowercase word; one that starts with an identifier, URL or code
// (aura.token, http://…) is left as written.
export function sentenceCaseNote(note: string): string {
  const trimmed = note.trim()
  return /^[a-z]+(\s|$)/.test(trimmed) ? trimmed.charAt(0).toUpperCase() + trimmed.slice(1) : trimmed
}

/**
 * Applies an updated save-time base script name across single, transaction-split
 * (`${baseName} — ${txnName}`), and dual-output HTTP companion (`${baseName} (HTTP)`)
 * recording scripts without mutating conversion provenance or attestation metadata.
 */
export function applyRecordingBaseScriptName(
  scripts: ScriptDefinition[],
  baseName: string,
  previousBaseName?: string,
  fallbackBaseName = 'Recorded Browser Script',
): ScriptDefinition[] {
  const nextBase = baseName.trim() || fallbackBaseName.trim() || 'Recorded Browser Script'
  const prevBase = (previousBaseName || '').trim()
  if (!nextBase || nextBase === prevBase) return scripts
  const browserCount = scripts.filter(script => script.protocol === 'browser').length
  return scripts.map(script => {
    let nextName = script.name
    if (script.protocol !== 'browser') {
      if ((prevBase && script.name === prevBase) || scripts.length === 1) {
        nextName = nextBase
      } else if (prevBase && script.name === `${prevBase} (HTTP)`) {
        nextName = `${nextBase} (HTTP)`
      } else if (script.name.endsWith(' (HTTP)')) {
        nextName = `${nextBase} (HTTP)`
      } else {
        nextName = `${nextBase} (HTTP)`
      }
    } else if (prevBase && script.name.startsWith(`${prevBase} — `)) {
      nextName = `${nextBase} — ${script.name.slice(prevBase.length + 3)}`
    } else if (!prevBase && browserCount > 1 && script.name.includes(' — ')) {
      nextName = `${nextBase} — ${script.name.slice(script.name.indexOf(' — ') + 3)}`
    } else {
      nextName = nextBase
    }
    return nextName === script.name ? script : { ...script, name: nextName }
  })
}

/**
 * Counts active requirements selected for project-secret binding using the
 * filtered `destState` when populated for active IDs, falling back to
 * `prepared.selectedBindingCount` or `fallbackCount` before child effects run.
 */
export function activeSelectedSecretBindingCount(
  requirements: readonly { id: string }[] | null | undefined,
  prepared: { selectedBindingCount?: number } | null | undefined,
  destState: Record<string, { usesProjectSecret: boolean }> | null | undefined,
  fallbackCount = 0,
): number {
  if (!requirements || requirements.length === 0) return 0
  const activeIds = new Set(requirements.map(requirement => requirement.id))
  const activeEntries = Object.entries(destState ?? {}).filter(([id]) => activeIds.has(id))
  if (activeEntries.length > 0) {
    return activeEntries.filter(([, state]) => state.usesProjectSecret).length
  }
  return prepared?.selectedBindingCount ?? fallbackCount
}

/**
 * Builds a deterministic, disclosure-safe signature of user-selected credential
 * binding choices for the active `requirements`, intentionally excluding
 * background secret-store probe fields (`configureLaterCount`,
 * `readyForExecution`, `guidance`) so `window.focus` / `visibilitychange` status
 * refreshes never falsely invalidate a saved draft, and filtering resolved
 * requirement IDs out of `destState` so pre-render and post-render signatures
 * stay identical when `applySecretBindings` strips bound requirements.
 */
export function buildSecretBindingSignature(
  requirements: readonly { id: string }[] | null | undefined,
  prepared: { valid?: boolean; selectedBindingCount?: number } | null | undefined,
  destState: Record<string, { usesProjectSecret: boolean; secretName: string }> | null | undefined,
  configuredSeq: number,
): string {
  if (!requirements || requirements.length === 0) return 'none'
  const activeIds = new Set(requirements.map(requirement => requirement.id))
  const sortedActiveDest = Object.entries(destState ?? {})
    .filter(([id]) => activeIds.has(id))
    .sort(([left], [right]) => left.localeCompare(right))
    .map(([id, state]): [string, boolean, string] => [id, state.usesProjectSecret, state.secretName])
  const activeSelectedCount = sortedActiveDest.length > 0
    ? sortedActiveDest.filter(([, usesProjectSecret]) => usesProjectSecret).length
    : (prepared?.selectedBindingCount ?? null)
  return JSON.stringify({
    valid: prepared?.valid ?? null,
    selectedBindingCount: activeSelectedCount,
    configuredSeq,
    dest: sortedActiveDest,
  })
}

/**
 * True when the controller definitively rejected an import draft's attestation
 * (`409 import_draft_attestation_invalid` after receipt replay found no stored
 * batch receipt), requiring a fresh conversion even after an uncertain attempt.
 */
export function isDraftAttestationRejectedError(error: unknown): boolean {
  if (!error || typeof error !== 'object') return false
  const status = (error as { status?: unknown }).status
  if (status !== 409) return false
  const code = (error as { code?: unknown }).code
  const message = error instanceof Error
    ? error.message
    : typeof (error as { message?: unknown }).message === 'string'
      ? (error as { message: string }).message
      : ''
  return (
    code === 'import_draft_attestation_invalid'
    || /^imported script \d+ (?:draft is invalid or expired|is missing its server capability); run the conversion again$/i.test(message)
  )
}

/**
 * True for first-attempt validation/permission refusals (`400`, `403`, `404`,
 * `422`) before an operation becomes uncertain.
 */
export function isPreClaimValidationError(error: unknown): boolean {
  if (!error || typeof error !== 'object') return false
  const status = (error as { status?: unknown }).status
  return typeof status === 'number' && [400, 403, 404, 422].includes(status)
}

export interface NormalizedRecordingCorrelation {
  name: string
  extractType?: string
  source?: string
  foundInSeq?: number
  usedInSeqs: number[]
  confidence?: number
  ruleId?: string
  reasons: string[]
  sampleValue?: string
  preApplied: boolean
  reviewAction?: string
}

/**
 * Normalizes conversion correlations across proxy (`found_in_seq`/`used_in_seqs`),
 * device capture, and Salesforce rewrite responses where fields like
 * `used_in_seqs`, `extract_type`, or `sample_value` may be omitted or null.
 */
export function normalizeRecordingCorrelations(items: unknown): NormalizedRecordingCorrelation[] {
  if (!Array.isArray(items)) return []
  return items.flatMap((item): NormalizedRecordingCorrelation[] => {
    if (!item || typeof item !== 'object') return []
    const record = item as Record<string, unknown>
    if (typeof record.name !== 'string' || !record.name) return []
    const usedRaw = Array.isArray(record.used_in_seqs)
      ? record.used_in_seqs
      : Array.isArray(record.used_in_steps)
        ? record.used_in_steps
        : []
    return [{
      name: record.name,
      extractType: typeof record.extract_type === 'string' && record.extract_type ? record.extract_type : undefined,
      source: typeof record.source === 'string' && record.source ? record.source : undefined,
      foundInSeq: typeof record.found_in_seq === 'number' && Number.isFinite(record.found_in_seq)
        ? record.found_in_seq
        : typeof record.found_in_step === 'number' && Number.isFinite(record.found_in_step)
          ? record.found_in_step
          : undefined,
      usedInSeqs: usedRaw.filter((seq): seq is number => typeof seq === 'number' && Number.isFinite(seq)),
      confidence: typeof record.confidence === 'number' && Number.isFinite(record.confidence) ? record.confidence : undefined,
      ruleId: typeof record.rule_id === 'string' && record.rule_id ? record.rule_id : undefined,
      reasons: Array.isArray(record.reasons)
        ? record.reasons.filter((reason): reason is string => typeof reason === 'string' && reason.length > 0)
        : [],
      sampleValue: typeof record.sample_value === 'string' && record.sample_value ? record.sample_value : undefined,
      preApplied: record.pre_applied === true,
      reviewAction: typeof record.review_action === 'string' && record.review_action ? record.review_action : undefined,
    }]
  })
}
