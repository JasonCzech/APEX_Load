import {
  type AuthoringComponent,
} from '../types'
import {
  type ScriptActionDefinition,
  type ScriptCondition,
  type ScriptConfig,
  type ScriptDataSource,
  type ScriptDefinition,
  type ScriptParameterDefinition,
} from '../types/scripts'
import { dslActionNeedsExplicitTarget, getCachedDslActionCatalog, normalizeLegacyHttpProtocol } from './dslActionCatalog'
import { headerListToCompatibilityMap } from './scriptActionHelpers'
import { canonicalThinkTimeType, thinkTimeConfigForType } from './thinkTimeConfig'
import { formatMillisecondsAsSecondsDuration } from './runtimeTiming'

export type AuthoringIssueSeverity = 'error' | 'warning'
export type AuthoringIssuePhase = 'init' | 'action' | 'teardown'

export interface AuthoringIssue {
  id: string
  severity: AuthoringIssueSeverity
  message: string
  phase?: AuthoringIssuePhase
  actionIndex?: number
  stepPath?: string[]
}

export interface ActionTemplateDefinition {
  key: string
  label: string
  description: string
  action: ScriptActionDefinition
}

export {
  buildImportedDraftDiffSummary,
  type ImportedDraftDiffSummary,
} from './scriptEditorImportModel'

export interface MigrationAssistantSuggestion {
  key: 'normalize_action_names' | 'normalize_think_time' | 'apply_gentle_pacing' | 'apply_per_action_transactions'
  title: string
  description: string
  applyLabel: string
}

export interface MigrationAssistantResult {
  script: ScriptDefinition
  summary: string
}

export interface AuthoringComponentApplyResult {
  script: ScriptDefinition
  summary: string
}

export type ScriptRepairSuggestionKey =
  | 'parameterize_hard_coded_tokens'
  | 'create_missing_data_source'
  | 'add_default_assertions'
  | 'stabilize_browser_waits'
  | 'stabilize_browser_selectors'

export interface ScriptRepairSuggestion {
  key: ScriptRepairSuggestionKey
  title: string
  description: string
  applyLabel: string
}

export interface ScriptRepairResult {
  script: ScriptDefinition
  summary: string
}

const PARAM_TOKEN = /{{\s*param\.([a-zA-Z0-9_]+)\s*}}/g
const DATA_TOKEN = /{{\s*data\.([a-zA-Z0-9_]+)\.([a-zA-Z0-9_]+)\s*}}/g
const TOKENISH_KEY = /(access[_-]?token|auth[_-]?token|api[_-]?key|client[_-]?secret|password|passwd|bearer|session[_-]?id|csrf|xsrf|jwt)/i
const TOKENISH_JSON_KEY_SOURCE = String.raw`access[_-]?token|auth[_-]?token|api[_-]?key|client[_-]?secret|password|passwd|bearer|session[_-]?id|csrf|xsrf|jwt`

function hardCodedSensitiveJSONFieldPattern(global = false): RegExp {
  return new RegExp(
    String.raw`"([^"]*(?:${TOKENISH_JSON_KEY_SOURCE})[^"]*)"\s*:\s*"([^"]+)"`,
    global ? 'gi' : 'i',
  )
}

function hasHardCodedSensitiveJSONField(value: string): boolean {
  const pattern = hardCodedSensitiveJSONFieldPattern(true)
  let match = pattern.exec(value)
  while (match) {
    if (!match[2].includes('{{')) return true
    match = pattern.exec(value)
  }
  return false
}

function cloneScript<T>(value: T): T {
  if (value === undefined) return value
  return JSON.parse(JSON.stringify(value)) as T
}

function normalizeTokenName(value: string): string {
  return value.trim().toLowerCase()
}

function pushIssue(issues: AuthoringIssue[], issue: AuthoringIssue) {
  issues.push(issue)
}

function actionIssuePhasePrefix(phase: AuthoringIssuePhase): string {
  return phase === 'action' ? 'action' : phase
}

function scriptActionEntries(script: ScriptDefinition): Array<{ phase: AuthoringIssuePhase; actionIndex: number; action: ScriptActionDefinition }> {
  const entries: Array<{ phase: AuthoringIssuePhase; actionIndex: number; action: ScriptActionDefinition }> = []
  ;([
    ['init', script.init || []],
    ['action', script.actions || []],
    ['teardown', script.teardown || []],
  ] as Array<[AuthoringIssuePhase, ScriptActionDefinition[]]>).forEach(([phase, actions]) => {
    actions.forEach((action, actionIndex) => {
      entries.push({ phase, actionIndex, action })
    })
  })
  return entries
}

function collectActionStrings(action: ScriptActionDefinition): string[] {
  return [
    action.target || '',
    action.selector || '',
    action.value || '',
    action.body || '',
    ...Object.values(action.headers || {}),
    ...(action.header_list || []).map(header => header.value),
  ]
}

function normalizeActionName(value: string, fallback: string): string {
  const normalized = value
    .trim()
    .replace(/[^a-zA-Z0-9]+/g, '_')
    .replace(/^_+|_+$/g, '')
  return normalized || fallback
}

function buildUniqueActionName(baseName: string, seen: Set<string>): string {
  let nextName = baseName
  let suffix = 2
  while (seen.has(nextName.toLowerCase())) {
    nextName = `${baseName}_${suffix}`
    suffix += 1
  }
  seen.add(nextName.toLowerCase())
  return nextName
}

// Pre-catalog heuristic, used only while the action catalog has not loaded (or
// if GET /api/v1/dsl/actions never resolves). The excluded types carry no
// `target` field in the catalog (pkg/dsl/catalog_engine.go source-function/
// control/sequence specs, catalog_*.go health/transaction ops) — keep this list
// in sync so an importer-produced target-less action is never wrongly flagged
// "target required" during the catalog-load window.
function legacyActionNeedsExplicitTarget(actionType: string): boolean {
  return ![
    'jms_ack',
    'jms_commit',
    'jms_rollback',
    'db_begin',
    'db_commit',
    'db_rollback',
    'db_health',
    'database_begin',
    'database_commit',
    'database_rollback',
    'database_health',
    'network_health',
    // Importer-produced composite/source/control steps: targets live in
    // params.requests (http_sequence) or are absent by design (source_*,
    // custom_call, control flow, rendezvous, error_message, review_required).
    'http_sequence',
    'source_transaction',
    'source_runtime',
    'source_timer',
    'source_metric',
    'source_parameter',
    'source_message',
    'source_json',
    'source_xml',
    'source_database',
    'source_secret',
    'source_external',
    'source_review',
    'custom_call',
    'control_if',
	'control_switch',
    'control_loop',
	'control_parallel',
    'control_break',
    'control_continue',
    'rendezvous',
    'error_message',
    'review_required',
    'cookie_clear',
    'cookie_set',
    'http_async_start',
    'http_async_stop',
    'http_sync',
    'ws_send',
    'ws_receive',
    'ws_close',
    'ws_ping',
    'ws_on_message',
    'ws_dispatch',
    'cache_clear',
    'http_connections_close',
  ].includes(actionType)
}

function actionNeedsExplicitTarget(action: ScriptActionDefinition): boolean {
  // Browser element actions accept locator alternatives; the generic catalog
  // target helper deliberately cannot inspect those values. Validate them below.
  if (action.type?.startsWith('browser_')) {
    return action.type === 'browser_navigate' && !action.selector?.trim()
  }
  return dslActionNeedsExplicitTarget(action.type || '', legacyActionNeedsExplicitTarget)
}

// Only element actions require a locator. Page navigation, WebSocket waits,
// dialogs, and response waits have their own server-validated parameters.
function browserActionMissingLocator(action: ScriptActionDefinition): boolean {
  const type = action.type || ''
  if (!type.startsWith('browser_')) return false
  const spec = getCachedDslActionCatalog()?.actions.find(entry => entry.type === type)
  const requiresElement = spec
    ? spec.require_one_of?.some(fields => fields.includes('object_ref') && fields.includes('selector'))
    : ['browser_click', 'browser_download', 'browser_check', 'browser_dblclick',
      'browser_hover', 'browser_fill', 'browser_select', 'browser_set_files',
      'browser_tap', 'browser_long_press', 'browser_swipe', 'browser_drag_and_drop'].includes(type)
  if (action.selector?.trim() || action.target?.trim()) return false
  if (requiresElement) return !action.object_ref?.trim()
  return type === 'browser_wait' && !action.wait_for
}

function browserLocatorIssueMessage(actionType: string): string {
  return actionType === 'browser_wait'
    ? 'browser_wait needs wait_for, a selector, or a target.'
    : `${actionType} needs a selector, target, or object reference.`
}

function deepMerge(base: Record<string, unknown>, patch?: Record<string, unknown>): Record<string, unknown> {
  if (!patch) return cloneScript(base)
  const next = cloneScript(base)
  Object.entries(patch).forEach(([key, value]) => {
    if (value && typeof value === 'object' && !Array.isArray(value)) {
      const current = next[key]
      next[key] = deepMerge(
        current && typeof current === 'object' && !Array.isArray(current) ? current as Record<string, unknown> : {},
        value as Record<string, unknown>,
      )
      return
    }
    next[key] = cloneScript(value)
  })
  return next
}

function normalizedNames<T extends { name?: string | null }>(items?: T[]): Set<string> {
  return new Set((items || []).map(item => normalizeTokenName(item.name || '')).filter(Boolean))
}

function cloneActionForInsertion(action: ScriptActionDefinition, phase?: 'init' | 'teardown'): ScriptActionDefinition {
  const next = cloneScript(action)
  if (!phase) return next
  return {
    ...next,
    metadata: {
      ...(next.metadata || {}),
      phase,
    },
  }
}

interface ActionRepairSummary {
  dataRefs: ReadonlyArray<readonly [string, string]>
  missingAssertions: boolean
  tokenLiterals: boolean
  missingBrowserWaits: boolean
  unstableBrowserSelector: boolean
}

const actionRepairSummaryCache = new WeakMap<ScriptActionDefinition, ActionRepairSummary>()

function summarizeActionForRepair(action: ScriptActionDefinition): ActionRepairSummary {
  const cached = actionRepairSummaryCache.get(action)
  if (cached) return cached
  const dataRefs: Array<readonly [string, string]> = []
  for (const value of collectActionStrings(action)) {
    for (const match of value.matchAll(DATA_TOKEN)) {
      const sourceName = match[1] || ''
      const columnName = match[2] || ''
      if (sourceName) dataRefs.push([sourceName, columnName])
    }
  }
  const missingAssertions = isHttpLikeAction(action) && (!action.assertions || action.assertions.length === 0)
  let tokenLiterals = false
  for (const [key, value] of Object.entries(action.headers || {})) {
    const text = String(value || '')
    if ((TOKENISH_KEY.test(key) && text.trim() && !text.includes('{{')) || (/^Bearer\s+\S+/i.test(text) && !text.includes('{{'))) {
      tokenLiterals = true
      break
    }
  }
  if (!tokenLiterals && action.header_list) {
    for (const header of action.header_list) {
      const text = String(header.value || '')
      if ((TOKENISH_KEY.test(header.name) && text.trim() && !text.includes('{{')) || (/^Bearer\s+\S+/i.test(text) && !text.includes('{{'))) {
        tokenLiterals = true
        break
      }
    }
  }
  if (!tokenLiterals && action.body) {
    tokenLiterals = hasHardCodedSensitiveJSONField(action.body)
  }
  const actionType = action.type || ''
  const missingBrowserWaits = actionType.startsWith('browser_')
    && (actionType === 'browser_click' || actionType === 'browser_fill' || actionType === 'browser_navigate')
    && !action.wait_for
  const unstableBrowserSelector = actionType.startsWith('browser_') && isUnstableSelector(action.selector || action.target)
  const summary: ActionRepairSummary = {
    dataRefs,
    missingAssertions,
    tokenLiterals,
    missingBrowserWaits,
    unstableBrowserSelector,
  }
  actionRepairSummaryCache.set(action, summary)
  return summary
}

function collectMissingDataReferences(script: ScriptDefinition): Map<string, Set<string>> {
  const knownSources = normalizedNames(script.data_sources || [])
  const missing = new Map<string, Set<string>>()

  scriptActionEntries(script).forEach(({ action }) => {
    for (const [sourceName, columnName] of summarizeActionForRepair(action).dataRefs) {
      if (knownSources.has(normalizeTokenName(sourceName))) continue
      if (!missing.has(sourceName)) missing.set(sourceName, new Set())
      if (columnName) missing.get(sourceName)?.add(columnName)
    }
  })

  return missing
}

function isHttpLikeAction(action: ScriptActionDefinition): boolean {
  return Boolean(action.method || ['GET', 'POST', 'PUT', 'PATCH', 'DELETE', 'HEAD', 'OPTIONS', 'request'].includes(action.type))
}

export function isUnstableSelector(selector?: string): boolean {
  const value = selector?.trim()
  if (!value) return false
  return /nth-child|nth-of-type|>\s*[^>]+>|#[a-z]+_[a-z0-9]{8,}|#[a-z]+-\d{5,}/i.test(value)
}

function sanitizeRepairName(value: string, fallback: string): string {
  const normalized = value
    .trim()
    .replace(/{{.*?}}/g, '')
    .replace(/[^a-zA-Z0-9]+/g, '_')
    .replace(/^_+|_+$/g, '')
    .toLowerCase()
  return normalized || fallback
}

interface RelativeAuthoringIssue {
  idSuffix: string
  severity: AuthoringIssueSeverity
  message: string
  stepPath?: string[]
}

interface ActionTemplateTokenRef {
  kind: 'param' | 'data'
  rawName: string
  normalized: string
}

interface CachedActionIssueFacts {
  catalog: ReturnType<typeof getCachedDslActionCatalog>
  intrinsicIssues: RelativeAuthoringIssue[]
  tokenRefs: ActionTemplateTokenRef[]
}

const actionIssueFactsCache = new WeakMap<ScriptActionDefinition, CachedActionIssueFacts>()

// collectControlFlowIssues mirrors the server control-flow rules (validate.go):
// a control_loop needs a positive count, a condition, or a for_each source; a
// control_if needs then-steps or else-steps, while control_switch requires
// ordered, conditioned, non-empty cases. Nested control blocks are checked
// recursively and reported against the enclosing top-level action.
function collectRelativeControlFlowIssues(action: ScriptActionDefinition, issues: RelativeAuthoringIssue[]): void {
  const conditionPresent = (condition?: ScriptCondition): boolean =>
    !!condition && (!!(condition.expr || '').trim() || !!(condition.left || '').trim())

  const recurse = (node: ScriptActionDefinition, pathKey: string, pathLabel: string, stepPath: string[] = []): void => {
    const emit = (issue: RelativeAuthoringIssue) => issues.push({ ...issue, ...(stepPath.length ? { stepPath } : {}) })
    if (stepPath.length > 32) { emit({ idSuffix: 'depth', severity: 'error', message: 'Control nesting exceeds the authoring limit of 32 levels.' }); return }
    if (stepPath.length) {
      if (!node.name?.trim()) emit({ idSuffix: `${pathKey}:name`, severity: 'error', message: 'Action name is required.' })
      if (actionNeedsExplicitTarget(node) && !node.target?.trim()) emit({ idSuffix: `${pathKey}:target`, severity: 'error', message: 'Action target is required for this protocol step.' })
      if (browserActionMissingLocator(node)) emit({ idSuffix: `${pathKey}:selector`, severity: 'error', message: browserLocatorIssueMessage(node.type || '') })
    }
    const control = node.control || {}
    if (node.type === 'control_loop') {
      const hasForEachSource = !!(control.for_each && (control.for_each.source || '').trim())
      const hasCount = (control.count ?? 0) > 0
      if (!hasForEachSource && !hasCount && !conditionPresent(control.condition)) {
        emit({
          idSuffix: `control:${pathKey}:loop-mode`,
          severity: 'error',
          message: `${pathLabel}control_loop needs a count, a condition, or a for-each data source.`,
        })
      }
      if (control.for_each && !(control.for_each.source || '').trim()) {
        emit({
          idSuffix: `control:${pathKey}:foreach-source`,
          severity: 'error',
          message: `${pathLabel}for-each loop requires a data source.`,
        })
      }
    } else if (node.type === 'control_if') {
      const stepCount = (control.steps || []).length
      const elseCount = (control.else || []).length
      if (stepCount === 0 && elseCount === 0) {
        emit({
          idSuffix: `control:${pathKey}:if-empty`,
          severity: 'error',
          message: `${pathLabel}control_if needs then-steps or else-steps.`,
        })
      }
    } else if (node.type === 'control_switch') {
      const cases = control.cases || []
      if (cases.length === 0) {
        emit({
          idSuffix: `control:${pathKey}:switch-empty`,
          severity: 'error',
          message: `${pathLabel}control_switch needs at least one case.`,
        })
      }
      cases.forEach((switchCase, caseIndex) => {
        if (!conditionPresent(switchCase.condition)) {
          emit({
            idSuffix: `control:${pathKey}:case-${caseIndex}-condition`,
            severity: 'error',
            message: `${pathLabel}control_switch case ${caseIndex + 1} needs a condition.`,
          })
        }
        if ((switchCase.steps || []).length === 0) {
          emit({
            idSuffix: `control:${pathKey}:case-${caseIndex}-steps`,
            severity: 'error',
            message: `${pathLabel}control_switch case ${caseIndex + 1} needs at least one step.`,
          })
        }
      })
    } else if (node.type === 'control_parallel') {
      const branches = control.branches || []
      if (branches.length < 2) {
        emit({
          idSuffix: `control:${pathKey}:parallel-branches`,
          severity: 'error',
          message: `${pathLabel}control_parallel needs at least two named branches.`,
        })
      }
      const names = new Set<string>()
      branches.forEach((branch, branchIndex) => {
        const name = (branch.name || '').trim()
        if (!name || names.has(name) || (branch.steps || []).length === 0) {
          emit({
            idSuffix: `control:${pathKey}:parallel-${branchIndex}`,
            severity: 'error',
            message: `${pathLabel}parallel branch ${branchIndex + 1} needs a unique name and at least one step.`,
          })
        }
        names.add(name)
      })
    }
    const children: Array<{ action: ScriptActionDefinition; segment: string }> = [
      ...(control.steps || []).map((action, index) => ({ action, segment: `${node.type === 'control_loop' ? 'loop' : 'then'}[${index}]` })),
      ...(control.else || []).map((action, index) => ({ action, segment: `else[${index}]` })),
      ...(control.cases || []).flatMap((branch, branchIndex) => (branch.steps || []).map((action, index) => ({ action, segment: `case[${branchIndex}][${index}]` }))),
      ...(control.default || []).map((action, index) => ({ action, segment: `default[${index}]` })),
      ...(control.branches || []).flatMap((branch, branchIndex) => (branch.steps || []).map((action, index) => ({ action, segment: `branches[${branchIndex}].steps[${index}]` }))),
    ]
    children.forEach(({ action: child, segment }, childIndex) => {
      if (child) recurse(child, `${pathKey}.${childIndex}`, `${pathLabel}${child.name || `Step ${childIndex + 1}`} → `, [...stepPath, segment])
    })
  }

  if (action.type === 'control_if' || action.type === 'control_switch' || action.type === 'control_loop' || action.type === 'control_parallel') {
    recurse(action, '0', '')
  }
}

function getActionIssueFacts(action: ScriptActionDefinition): CachedActionIssueFacts {
  const catalog = getCachedDslActionCatalog()
  const cached = actionIssueFactsCache.get(action)
  if (cached && cached.catalog === catalog) return cached

  const intrinsicIssues: RelativeAuthoringIssue[] = []
  const actionName = action.name || ''
  const actionTarget = action.target || ''
  const actionType = action.type || ''
  if (!actionName.trim()) {
    intrinsicIssues.push({
      idSuffix: 'name',
      severity: 'error',
      message: 'Action name is required.',
    })
  }

  if (actionNeedsExplicitTarget(action) && !actionTarget.trim()) {
    intrinsicIssues.push({
      idSuffix: 'target',
      severity: 'error',
      message: 'Action target is required for this protocol step.',
    })
  }

  if (actionType === 'browser_fill' || actionType === 'browser_select') {
    if (!String(action.value || '').trim()) {
      intrinsicIssues.push({
        idSuffix: 'value',
        severity: 'warning',
        message: `${actionType} is missing a value.`,
      })
    }
  }

  if (browserActionMissingLocator(action)) {
    intrinsicIssues.push({
      idSuffix: 'selector',
      severity: 'error',
      message: browserLocatorIssueMessage(actionType),
    })
  }

  ;(action.extractors || []).forEach((extractor, extractorIndex) => {
    if (!extractor.name.trim() || !extractor.expression.trim()) {
      intrinsicIssues.push({
        idSuffix: `extractor:${extractorIndex}`,
        severity: 'warning',
        message: `Extractor ${extractorIndex + 1} is missing a name or expression.`,
      })
    }
  })

  collectRelativeControlFlowIssues(action, intrinsicIssues)

  const tokenRefs: ActionTemplateTokenRef[] = []
  for (const value of collectActionStrings(action)) {
    for (const match of value.matchAll(PARAM_TOKEN)) {
      const rawName = match[1] || ''
      tokenRefs.push({ kind: 'param', rawName, normalized: normalizeTokenName(rawName) })
    }
    for (const match of value.matchAll(DATA_TOKEN)) {
      const rawName = match[1] || ''
      tokenRefs.push({ kind: 'data', rawName, normalized: normalizeTokenName(rawName) })
    }
  }

  const facts: CachedActionIssueFacts = { catalog, intrinsicIssues, tokenRefs }
  actionIssueFactsCache.set(action, facts)
  return facts
}

/** Mirrors the controller's protocolAllowsEmptyBaseURL contract. */
export function requiresScriptBaseURL(protocol: string): boolean {
  const family = protocol.trim().startsWith('jms-') ? 'jms' : protocol.trim()
  return protocol !== '' && !['browser', 'bruno', 'database', 'network', 'jms', 'kafka', 'eventhubs', 'sap_gui', 'java_vuser', 'appium'].includes(family)
}

const HTTP_BASE_URL_PROTOCOLS = new Set(['', 'http', 'https', 'web', 'rest', 'soap', 'graphql', 'openapi'])

/** Why a set Base URL cannot be used, or '' when it is usable (or unset). */
export function scriptBaseURLError(script: Pick<ScriptDefinition, 'protocol' | 'config'>): string {
  const value = script.config?.base_url?.trim() || ''
  if (!value || !HTTP_BASE_URL_PROTOCOLS.has((script.protocol || '').trim())) return ''
  // Parameterized ({{host}}, {base_url}) and relative (/api) values resolve later.
  if (value.includes('{') || (value.startsWith('/') && !/\s/.test(value))) return ''
  try {
    const url = new URL(value)
    if (url.protocol === 'http:' || url.protocol === 'https:') return ''
  } catch { /* reported below */ }
  return 'Base URL must be an absolute http(s) URL, for example https://shop.example.com.'
}

export function collectScriptHeaderAuthoringIssues(script: ScriptDefinition): AuthoringIssue[] {
  const issues: AuthoringIssue[] = []

  if (!script.name.trim()) {
    pushIssue(issues, {
      id: 'script:name',
      severity: 'error',
      message: 'Script name is required before validation, replay, or save.',
    })
  }

  if (requiresScriptBaseURL(script.protocol) && !script.config.base_url?.trim()) {
    pushIssue(issues, { id: 'script:base_url', severity: 'error', message: 'Base URL is required. Set the target in Runtime settings › Target & identity.' })
  } else if (scriptBaseURLError(script)) {
    pushIssue(issues, { id: 'script:base_url', severity: 'error', message: scriptBaseURLError(script) })
  }

  const authType = script.config.http?.auth?.type || ''
  if (['basic', 'ntlm', 'negotiate', 'negotiate_any'].includes(authType) && (!script.config.http?.auth?.username || !script.config.http?.auth?.password)) {
    pushIssue(issues, {
      id: 'script:http-auth',
      severity: 'warning',
      message: `${authType.toUpperCase()} authentication is missing a username or password.`,
    })
  }
  if (authType === 'bearer' && !script.config.http?.auth?.token) {
    pushIssue(issues, {
      id: 'script:bearer-auth',
      severity: 'warning',
      message: 'Bearer authentication is enabled without a token value.',
    })
  }

  return issues
}

function collectDuplicateActionNameIssues(
  actionEntries: ReturnType<typeof scriptActionEntries>,
): AuthoringIssue[] {
  const seenActionNames = new Map<string, Array<{ phase: AuthoringIssuePhase; actionIndex: number; action: ScriptActionDefinition }>>()
  actionEntries.forEach(({ phase, actionIndex, action }) => {
    const normalizedName = normalizeTokenName(action.name || '')
    if (!normalizedName) return
    let existing = seenActionNames.get(normalizedName)
    if (!existing) {
      existing = []
      seenActionNames.set(normalizedName, existing)
    }
    existing.push({ phase, actionIndex, action })
  })
  const duplicateIssues: AuthoringIssue[] = []
  for (const [name, entries] of seenActionNames.entries()) {
    if (entries.length <= 1) continue
    entries.forEach(({ phase, actionIndex, action }) => {
      const phasePrefix = actionIssuePhasePrefix(phase)
      pushIssue(duplicateIssues, {
        id: `${phasePrefix}:${actionIndex}:duplicate-name:${name}`,
        severity: 'warning',
        phase,
        actionIndex,
        message: `Action name "${action.name || name}" is duplicated.`,
      })
    })
  }
  return duplicateIssues
}

export function collectAuthoringIssues(script: ScriptDefinition): AuthoringIssue[] {
  const issues: AuthoringIssue[] = collectScriptHeaderAuthoringIssues(script)
  const parameterNames = new Set((script.parameters || []).map((parameter) => normalizeTokenName(parameter.name || '')).filter(Boolean))
  const dataSources = new Set((script.data_sources || []).map((source) => normalizeTokenName(source.name || '')).filter(Boolean))
  const actionEntries = scriptActionEntries(script)

  actionEntries.forEach(({ phase, actionIndex, action }) => {
    const phasePrefix = actionIssuePhasePrefix(phase)
    const facts = getActionIssueFacts(action)

    for (const item of facts.intrinsicIssues) {
      pushIssue(issues, {
        id: `${phasePrefix}:${actionIndex}:${item.idSuffix}`,
        severity: item.severity,
        phase,
        actionIndex,
        message: item.message,
        ...(item.stepPath ? { stepPath: item.stepPath } : {}),
      })
    }

    for (const ref of facts.tokenRefs) {
      if (ref.kind === 'param') {
        if (!parameterNames.has(ref.normalized)) {
          pushIssue(issues, {
            id: `${phasePrefix}:${actionIndex}:param:${ref.rawName}`,
            severity: 'error',
            phase,
            actionIndex,
            message: `Referenced parameter "${ref.rawName}" is not defined.`,
          })
        }
      } else if (!dataSources.has(ref.normalized)) {
        pushIssue(issues, {
          id: `${phasePrefix}:${actionIndex}:data:${ref.rawName}`,
          severity: 'warning',
          phase,
          actionIndex,
          message: `"${ref.rawName}" is not a data source of this script. Bind it in a scenario before running.`,
        })
      }
    }
  })

  for (const issue of collectDuplicateActionNameIssues(actionEntries)) {
    pushIssue(issues, issue)
  }

  return issues
}

/**
 * Computes immediate validation issues for a single root action using the same
 * rules as `collectAuthoringIssues`, keeping large-script typing responsive.
 */
export function collectSingleActionAuthoringIssues(
  script: ScriptDefinition,
  phase: AuthoringIssuePhase,
  actionIndex: number,
): AuthoringIssue[] {
  const sourceList = phase === 'init'
    ? (script.init || [])
    : phase === 'teardown'
      ? (script.teardown || [])
      : (script.actions || [])
  const action = sourceList[actionIndex]
  if (!action) return []
  const slice: ScriptDefinition = {
    ...script,
    init: phase === 'init' ? [action] : [],
    actions: phase === 'action' ? [action] : [],
    teardown: phase === 'teardown' ? [action] : [],
  }
  const phasePrefix = actionIssuePhasePrefix(phase)
  const slicePrefix = `${phasePrefix}:0:`
  const targetPrefix = `${phasePrefix}:${actionIndex}:`
  return collectAuthoringIssues(slice).flatMap(issue => {
    if (issue.phase !== phase || issue.actionIndex !== 0) return []
    const rewrittenId = issue.id.startsWith(slicePrefix)
      ? `${targetPrefix}${issue.id.slice(slicePrefix.length)}`
      : issue.id
    return [{ ...issue, id: rewrittenId, actionIndex }]
  })
}

const MAX_INCREMENTAL_CHANGED_ACTIONS = 3

/**
 * Computes authoring validation issues incrementally while typing in large
 * scripts so keystrokes avoid rescanning thousands of unchanged actions.
 * Returns `null` when structure, parameters, data sources, or protocol changed
 * and a full scan is required to keep action indices and cross-step checks exact.
 */
export function collectIncrementalAuthoringIssues(
  currentScript: ScriptDefinition,
  debouncedScript: ScriptDefinition,
  debouncedIssues: readonly AuthoringIssue[],
): AuthoringIssue[] | null {
  if (currentScript === debouncedScript) return [...debouncedIssues]
  if (
    currentScript.protocol !== debouncedScript.protocol
    || currentScript.parameters !== debouncedScript.parameters
    || currentScript.data_sources !== debouncedScript.data_sources
  ) {
    return null
  }
  const phases: Array<{
    phase: AuthoringIssuePhase
    current: ScriptActionDefinition[]
    debounced: ScriptActionDefinition[]
  }> = [
    { phase: 'init', current: currentScript.init || [], debounced: debouncedScript.init || [] },
    { phase: 'action', current: currentScript.actions || [], debounced: debouncedScript.actions || [] },
    { phase: 'teardown', current: currentScript.teardown || [], debounced: debouncedScript.teardown || [] },
  ]
  const changed: Array<{ phase: AuthoringIssuePhase; actionIndex: number }> = []
  for (const entry of phases) {
    if (entry.current.length !== entry.debounced.length) return null
    for (let index = 0; index < entry.current.length; index += 1) {
      if (entry.current[index] !== entry.debounced[index]) {
        changed.push({ phase: entry.phase, actionIndex: index })
        if (changed.length > MAX_INCREMENTAL_CHANGED_ACTIONS) return null
      }
    }
  }
  const headerIssues = collectScriptHeaderAuthoringIssues(currentScript)
  if (changed.length === 0) {
    return [...headerIssues, ...debouncedIssues.filter(issue => typeof issue.actionIndex === 'number')]
  }
  const changedKeys = new Set(changed.map(item => `${item.phase}:${item.actionIndex}`))
  const duplicateNameIssuePattern = /^(?:init|action|teardown):\d+:duplicate-name:/
  const preservedActionIssues = debouncedIssues.filter(
    issue =>
      typeof issue.actionIndex === 'number'
      && !changedKeys.has(`${issue.phase || 'action'}:${issue.actionIndex}`)
      && !duplicateNameIssuePattern.test(issue.id),
  )
  const refreshedChangedIssues = changed.flatMap(item =>
    collectSingleActionAuthoringIssues(currentScript, item.phase, item.actionIndex),
  )
  const result = [...headerIssues, ...preservedActionIssues, ...refreshedChangedIssues]
  for (const dup of collectDuplicateActionNameIssues(scriptActionEntries(currentScript))) {
    pushIssue(result, dup)
  }
  return result
}

export function applyAuthoringComponentToScript(
  script: ScriptDefinition,
  component: AuthoringComponent,
  insertAfterActionIndex?: number | null,
): AuthoringComponentApplyResult {
  const nextScript = cloneScript(script)
  const inserted: string[] = []

  nextScript.config = deepMerge(nextScript.config as unknown as Record<string, unknown>, component.config) as unknown as ScriptConfig
  if (component.config && Object.keys(component.config).length > 0) {
    inserted.push('runtime/config settings')
  }

  const sourceNames = normalizedNames(nextScript.data_sources || [])
  const nextDataSources = [...(nextScript.data_sources || [])]
  ;(component.data_sources || []).forEach(source => {
    const normalized = normalizeTokenName(source.name || '')
    if (!normalized || sourceNames.has(normalized)) return
    nextDataSources.push(cloneScript(source))
    sourceNames.add(normalized)
  })
  if (nextDataSources.length !== (nextScript.data_sources || []).length) {
    nextScript.data_sources = nextDataSources
    inserted.push(`${nextDataSources.length - (script.data_sources || []).length} data source${nextDataSources.length - (script.data_sources || []).length === 1 ? '' : 's'}`)
  }

  const parameterNames = normalizedNames(nextScript.parameters || [])
  const nextParameters = [...(nextScript.parameters || [])]
  ;(component.parameters || []).forEach(parameter => {
    const normalized = normalizeTokenName(parameter.name || '')
    if (!normalized || parameterNames.has(normalized)) return
    nextParameters.push(cloneScript(parameter))
    parameterNames.add(normalized)
  })
  if (nextParameters.length !== (nextScript.parameters || []).length) {
    nextScript.parameters = nextParameters
    inserted.push(`${nextParameters.length - (script.parameters || []).length} parameter${nextParameters.length - (script.parameters || []).length === 1 ? '' : 's'}`)
  }

  const actionNameSet = normalizedNames(nextScript.actions || [])
  const buildActions = (actions: ScriptActionDefinition[] | undefined, phase?: 'init' | 'teardown') =>
    (actions || []).map(action => {
      const nextAction = cloneActionForInsertion(action, phase)
      const fallback = `${nextAction.type || 'action'}_${nextScript.actions.length + 1}`
      nextAction.name = buildUniqueActionName(normalizeActionName(nextAction.name || '', fallback), actionNameSet)
      return nextAction
    })

  const initActions = buildActions(component.init, 'init')
  const mainActions = buildActions(component.actions)
  const teardownActions = buildActions(component.teardown, 'teardown')
  const allActions = [...initActions, ...mainActions, ...teardownActions]
  if (allActions.length > 0) {
    // When a valid insertion point is supplied (editing an existing script), splice the main
    // actions in right after the selected action so the block lands where the user is working.
    // init/teardown actions stay appended — they carry a metadata.phase tag and are grouped by
    // phase in the outline regardless of array position. With no/invalid index, append as before.
    const canTarget =
      typeof insertAfterActionIndex === 'number' &&
      Number.isInteger(insertAfterActionIndex) &&
      insertAfterActionIndex >= 0 &&
      insertAfterActionIndex < nextScript.actions.length &&
      mainActions.length > 0
    if (canTarget) {
      const base = [...nextScript.actions]
      base.splice((insertAfterActionIndex as number) + 1, 0, ...mainActions)
      nextScript.actions = [...base, ...initActions, ...teardownActions]
    } else {
      nextScript.actions = [...nextScript.actions, ...allActions]
    }
    if (initActions.length > 0) inserted.push(`${initActions.length} init action${initActions.length === 1 ? '' : 's'}`)
    if (mainActions.length > 0) inserted.push(`${mainActions.length} action${mainActions.length === 1 ? '' : 's'}`)
    if (teardownActions.length > 0) inserted.push(`${teardownActions.length} teardown action${teardownActions.length === 1 ? '' : 's'}`)
  }

  return {
    script: nextScript,
    summary: inserted.length > 0
      ? `Inserted ${component.name}: ${inserted.join(', ')}.`
      : `${component.name} was already represented in this draft.`,
  }
}

export function groupIssuesByAction(issues: AuthoringIssue[], actionCount: number): AuthoringIssue[][] {
  const grouped = Array.from({ length: actionCount }, () => [] as AuthoringIssue[])
  issues.forEach((issue) => {
    const phase = issue.phase || 'action'
    if (phase === 'action' && typeof issue.actionIndex === 'number' && issue.actionIndex >= 0 && issue.actionIndex < grouped.length) {
      grouped[issue.actionIndex].push(issue)
    }
  })
  return grouped
}

export type AuthoringIssueBucketsByPhase = Record<AuthoringIssuePhase, AuthoringIssue[][]>

export function groupIssuesByPhaseAction(issues: AuthoringIssue[], script: Pick<ScriptDefinition, 'init' | 'actions' | 'teardown'>): AuthoringIssueBucketsByPhase {
  const grouped: AuthoringIssueBucketsByPhase = {
    init: Array.from({ length: script.init?.length || 0 }, () => [] as AuthoringIssue[]),
    action: Array.from({ length: script.actions?.length || 0 }, () => [] as AuthoringIssue[]),
    teardown: Array.from({ length: script.teardown?.length || 0 }, () => [] as AuthoringIssue[]),
  }
  issues.forEach((issue) => {
    const phase = issue.phase || 'action'
    if (typeof issue.actionIndex !== 'number' || issue.actionIndex < 0) return
    grouped[phase]?.[issue.actionIndex]?.push(issue)
  })
  return grouped
}

export function buildProtocolStarterTemplates(protocol: string, nextIndex: number): ActionTemplateDefinition[] {
  const sequence = nextIndex + 1
  const normalized = normalizeLegacyHttpProtocol(protocol)
  switch (normalized) {
    case 'browser':
      return [
        {
          key: 'browser-navigate',
          label: 'Navigate',
          description: 'Start a browser journey with a page visit.',
          action: { name: `Navigate_${sequence}`, type: 'browser_navigate', target: '/login', selector: '', value: '', capture: { screenshot: false, full_page: false, html: false }, think_time_after: true },
        },
        {
          key: 'browser-fill',
          label: 'Fill Form Field',
          description: 'Pre-wire a selector plus a parameter-friendly value.',
          action: { name: `Fill_${sequence}`, type: 'browser_fill', target: '#email', selector: '#email', value: '{{param.user_email}}', capture: { screenshot: false, full_page: false, html: false }, think_time_after: true },
        },
        {
          key: 'browser-click',
          label: 'Click CTA',
          description: 'Click a primary control and continue the flow.',
          action: { name: `Click_${sequence}`, type: 'browser_click', target: '#submit', selector: '#submit', value: '', capture: { screenshot: false, full_page: false, html: false }, think_time_after: true },
        },
        {
          key: 'browser-screenshot',
          label: 'Capture Screenshot',
          description: 'Drop a quick visual checkpoint into the draft.',
          action: { name: `Screenshot_${sequence}`, type: 'browser_screenshot', target: '', selector: 'body', value: '', capture: { screenshot: true, full_page: true, html: false }, think_time_after: true },
        },
      ]
    case 'soap':
      return [
        {
          key: 'soap-request',
          label: 'SOAP Request',
          description: 'Seed a SOAP envelope request with a response assertion.',
          action: { name: `SOAP_Request_${sequence}`, type: 'POST', method: 'POST', target: '/service', headers: { 'Content-Type': 'text/xml; charset=utf-8' }, body: '<soapenv:Envelope></soapenv:Envelope>', extractors: [], assertions: [{ type: 'status_code', expected: 200 }], think_time_after: true, soap: { action: '', operation: '', body_mode: 'raw_xml' } },
        },
      ]
    case 'java_http':
      return [
        {
          key: 'java-http-post',
          label: 'Serialized POST',
          description: 'Create an opaque Java-over-HTTP transport step.',
          action: { name: `Java_HTTP_Request_${sequence}`, type: 'POST', method: 'POST', target: '/gateway', headers: { 'Content-Type': 'application/x-java-serialized-object' }, body: '', extractors: [], assertions: [{ type: 'status_code', expected: 200 }], think_time_after: true },
        },
      ]
    case 'jms':
      return [
        {
          key: 'jms-publish',
          label: 'Publish message',
          description: 'Push a message to a queue or topic.',
          action: { name: `Publish_${sequence}`, type: 'jms_publish', target: 'orders.in', headers: {}, body: '{"event":"created"}', params: {}, metadata: {}, extractors: [], assertions: [{ type: 'message_received' }], think_time_after: true },
        },
        {
          key: 'jms-request-reply',
          label: 'Request / reply',
          description: 'Seed a request-reply exchange with correlation metadata.',
          action: { name: `Request_Reply_${sequence}`, type: 'jms_request_reply', target: 'orders.rpc', headers: {}, body: '{"command":"ping"}', params: {}, metadata: { reply_to: 'orders.reply' }, extractors: [], assertions: [{ type: 'message_received' }], think_time_after: true },
        },
      ]
    case 'kafka':
      return [
        {
          key: 'kafka-produce',
          label: 'Produce record',
          description: 'Publish a keyed record to a Kafka topic.',
          action: { name: `Produce_${sequence}`, type: 'kafka_produce', target: 'events', headers: {}, body: '{"id":"{{fn.uuid()}}"}', params: { key: '{{fn.uuid()}}' }, metadata: {}, extractors: [], assertions: [{ type: 'offset_advanced' }], think_time_after: true },
        },
        {
          key: 'kafka-consume',
          label: 'Consume record',
          description: 'Read the next record from a topic and check arrival.',
          action: { name: `Consume_${sequence}`, type: 'kafka_consume', target: 'events', headers: {}, body: '', params: { timeout_ms: 5000 }, metadata: {}, extractors: [], assertions: [{ type: 'message_received' }], think_time_after: true },
        },
        {
          key: 'kafka-request-reply',
          label: 'Request / reply',
          description: 'Produce a request record and wait for the correlated reply.',
          action: { name: `Kafka_RPC_${sequence}`, type: 'kafka_request_reply', target: 'requests', headers: {}, body: '{"command":"ping"}', params: { reply_to: 'replies', timeout_ms: 5000 }, metadata: {}, extractors: [], assertions: [{ type: 'message_received' }], think_time_after: true },
        },
      ]
    case 'eventhubs':
      return [
        {
          key: 'eventhubs-produce',
          label: 'Produce event',
          description: 'Publish an event to an Azure Event Hub.',
          action: { name: `Produce_Event_${sequence}`, type: 'eventhubs_produce', target: '', headers: {}, body: '{"event":"created"}', params: {}, metadata: {}, extractors: [], assertions: [], think_time_after: true },
        },
        {
          key: 'eventhubs-consume',
          label: 'Observe event',
          description: 'Read the next event using the configured consumer mode.',
          action: { name: `Observe_Event_${sequence}`, type: 'eventhubs_consume', target: '', headers: {}, body: '', params: { timeout_ms: 5000 }, metadata: {}, extractors: [], assertions: [], think_time_after: true },
        },
      ]
    case 'websocket':
      return [
        {
          key: 'websocket-connect',
          label: 'Connect',
          description: 'Open a persistent WebSocket connection.',
          action: { name: `WS_Connect_${sequence}`, type: 'ws_connect', target: '/ws', headers: {}, params: {}, extractors: [], assertions: [], think_time_after: true },
        },
        {
          key: 'websocket-send',
          label: 'Send message',
          description: 'Send a text message on the open connection.',
          action: { name: `WS_Send_${sequence}`, type: 'ws_send', target: '', body: '{"type":"ping"}', headers: {}, params: { type: 'text' }, extractors: [], assertions: [], think_time_after: true },
        },
        {
          key: 'websocket-receive',
          label: 'Receive message',
          description: 'Wait for a message and assert it arrived.',
          action: { name: `WS_Receive_${sequence}`, type: 'ws_receive', target: '', headers: {}, params: { timeout_ms: 30000 }, extractors: [], assertions: [{ type: 'message_received' }], think_time_after: true },
        },
      ]
    case 'grpc':
      return [
        {
          key: 'grpc-unary',
          label: 'Unary call',
          description: 'Invoke one reflected gRPC method with a JSON protobuf body.',
          action: { name: `gRPC_Unary_${sequence}`, type: 'grpc_unary', target: 'package.Service/Method', body: '{}', headers: {}, params: { timeout_ms: 30000 }, extractors: [], assertions: [{ type: 'grpc_status', expected: 0 }], think_time_after: true },
        },
        {
          key: 'grpc-bidi',
          label: 'Bidirectional stream',
          description: 'Seed a bidirectional streaming call with one JSON message.',
          action: { name: `gRPC_Stream_${sequence}`, type: 'grpc_bidi_stream', target: 'package.Service/Stream', body: '', headers: {}, params: { max_messages: 1, messages: ['{}'] }, extractors: [], assertions: [{ type: 'grpc_status', expected: 0 }], think_time_after: true },
        },
      ]
    case 'database':
      return [
        {
          key: 'database-query',
          label: 'Query rows',
          description: 'Run a parameterized SELECT and capture row/scalar evidence.',
          action: { name: `DB_Query_${sequence}`, type: 'db_query', target: 'select id, name from users where id = ?', body: '', headers: {}, params: { binds: ['{{param.user_id}}'], max_rows: 10 }, extractors: [{ name: 'first_name', source: 'body', type: 'jsonpath', expression: '$.rows[0].name' }], assertions: [{ type: 'row_count', expected: 1 }], think_time_after: true },
        },
        {
          key: 'database-transaction',
          label: 'Transaction block',
          description: 'Seed a transaction boundary that can wrap later query/exec actions.',
          action: { name: `DB_Begin_${sequence}`, type: 'db_begin', target: '', headers: {}, params: {}, extractors: [], assertions: [], think_time_after: true },
        },
        {
          key: 'database-exec',
          label: 'Exec statement',
          description: 'Execute a write with bind parameters and affected-row checks.',
          action: { name: `DB_Exec_${sequence}`, type: 'db_exec', target: 'update users set last_seen = current_timestamp where id = ?', body: '', headers: {}, params: { binds: ['{{param.user_id}}'] }, extractors: [], assertions: [{ type: 'rows_affected', expected: 1 }], think_time_after: true },
        },
      ]
    case 'network':
      return [
        {
          key: 'network-dns',
          label: 'DNS lookup',
          description: 'Resolve a deterministic host and retain record evidence.',
          action: { name: `DNS_Query_${sequence}`, type: 'dns_query', target: 'localhost', headers: {}, params: { record_type: 'A' }, extractors: [{ name: 'record_count', source: 'record_count', type: 'jsonpath', expression: '$.record_count' }], assertions: [{ type: 'record_count', expected: 1 }], think_time_after: true },
        },
        {
          key: 'network-tcp',
          label: 'TCP request',
          description: 'Send bytes to an endpoint and capture the response transcript.',
          action: { name: `TCP_Request_${sequence}`, type: 'tcp_request', target: 'localhost:8080', body: 'ping', headers: {}, params: { read: true, read_bytes: 4096 }, extractors: [{ name: 'tcp_response', source: 'response', type: 'jsonpath', expression: '$.response' }], assertions: [{ type: 'body_contains', value: 'pong' }], think_time_after: true },
        },
        {
          key: 'network-ftp',
          label: 'FTP command',
          description: 'Run a protocol command and preserve command/response evidence.',
          action: { name: `FTP_Command_${sequence}`, type: 'ftp_command', target: 'localhost:21', body: 'NOOP', headers: {}, params: {}, extractors: [], assertions: [{ type: 'body_contains', value: 'ok' }], think_time_after: true },
        },
      ]
    case 'appium':
      return [
        {
          key: 'appium-tap',
          label: 'Tap element',
          description: 'Wait for a device element and tap it.',
          action: { name: `Tap_${sequence}`, type: 'appium_tap', target: 'submit-button', params: {}, metadata: {}, extractors: [], assertions: [], think_time_after: true },
        },
        {
          key: 'appium-type',
          label: 'Type text',
          description: 'Wait for a text field and type into it.',
          action: { name: `Type_${sequence}`, type: 'appium_type', target: 'email-input', value: '{{param.user_email}}', params: { clear: true }, metadata: {}, extractors: [], assertions: [], think_time_after: true },
        },
        {
          key: 'appium-wait',
          label: 'Wait for element',
          description: 'Wait until a device element appears.',
          action: { name: `Wait_${sequence}`, type: 'appium_wait', target: 'home-screen', params: {}, metadata: {}, extractors: [], assertions: [], think_time_after: true },
        },
      ]
    case 'java_vuser':
      return [
        {
          key: 'java-vuser-run',
          label: 'Run Java Vuser lifecycle',
          description: 'Invoke a LoadRunner Java Vuser lifecycle method via the governed JVM runner.',
          action: { name: `Java_Vuser_${sequence}`, type: 'java_vuser_run', target: 'Actions', params: { method: 'action' }, metadata: {}, extractors: [], assertions: [], think_time_after: true },
        },
      ]
    case 'sap_gui':
      return []
    case 'http':
      return [
        {
          key: 'http-get',
          label: 'GET request',
          description: 'Start with a simple resource fetch.',
          action: { name: `GET_${sequence}`, type: 'GET', method: 'GET', target: '/health', headers: {}, body: '', extractors: [], assertions: [{ type: 'status_code', expected: 200 }], think_time_after: true },
        },
        {
          key: 'http-post-json',
          label: 'POST JSON',
          description: 'Seed a JSON write request with content headers.',
          action: { name: `POST_${sequence}`, type: 'POST', method: 'POST', target: '/orders', headers: { 'Content-Type': 'application/json' }, body: '{\n  "id": "{{param.order_id}}"\n}', extractors: [], assertions: [{ type: 'status_code', expected: 200 }], think_time_after: true },
        },
        {
          key: 'http-poll',
          label: 'Poll status',
          description: 'Add a follow-up request pattern for eventual consistency.',
          action: { name: `Poll_${sequence}`, type: 'GET', method: 'GET', target: '/orders/{{param.order_id}}', headers: {}, body: '', extractors: [], assertions: [{ type: 'status_code', expected: 200 }], think_time_after: true },
        },
      ]
    default:
      return []
  }
}

export function buildMigrationAssistantSuggestions(script: ScriptDefinition): MigrationAssistantSuggestion[] {
  if (!script.metadata?.import) {
    return []
  }

  const suggestions: MigrationAssistantSuggestion[] = []
  const seenNames = new Set<string>()
  const namesNeedNormalization = script.actions.some((action, index) => {
    const fallback = `${action.type || 'action'}_${index + 1}`
    const normalized = normalizeActionName(action.name || '', fallback)
    const deduped = buildUniqueActionName(normalized, seenNames)
    return deduped !== (action.name || '')
  })

  if (namesNeedNormalization) {
    suggestions.push({
      key: 'normalize_action_names',
      title: 'Normalize Action Names',
      description: 'Clean up imported action names so the outline, replay output, and saved diffs stay readable.',
      applyLabel: 'Normalize Names',
    })
  }

  const thinkTime = script.config.think_time
  const thinkTimeType = canonicalThinkTimeType(thinkTime?.type)
  if (
    thinkTimeType !== 'none' &&
    thinkTimeType !== 'recorded' &&
    (thinkTime?.ignore || (thinkTime?.mean_ms || 0) <= 0)
  ) {
    suggestions.push({
      key: 'normalize_think_time',
      title: 'Normalize think time',
      description: 'Re-enable draft think time with a stable fixed default so replay and runtime review match.',
      applyLabel: 'Apply think time defaults',
    })
  }

  if (!script.config.pacing || script.config.pacing.type === 'none') {
    suggestions.push({
      key: 'apply_gentle_pacing',
      title: 'Apply Gentle Pacing',
      description: 'Seed the draft with a predictable fixed delay instead of running flat out during early review.',
      applyLabel: 'Apply Gentle Pacing',
    })
  }

  if (!script.config.run_logic?.auto_transactions || script.config.run_logic.auto_transactions === 'none') {
    suggestions.push({
      key: 'apply_per_action_transactions',
      title: 'Apply Per-Action Transactions',
      description: 'Wrap action timing consistently so imported runs produce usable transaction slices right away.',
      applyLabel: 'Apply Per-Action Transactions',
    })
  }

  return suggestions
}

export function buildScriptRepairSuggestions(script: ScriptDefinition, issues: AuthoringIssue[] = collectAuthoringIssues(script)): ScriptRepairSuggestion[] {
  const suggestions: ScriptRepairSuggestion[] = []
  const hasMissingData = collectMissingDataReferences(script).size > 0 || issues.some(issue => issue.id.includes(':data:'))
  let hasMissingAssertions = false
  let hasTokenLiterals = false
  let hasMissingBrowserWaits = false
  let hasUnstableBrowserSelectors = false
  for (const action of script.actions) {
    const summary = summarizeActionForRepair(action)
    if (summary.missingAssertions) hasMissingAssertions = true
    if (summary.tokenLiterals) hasTokenLiterals = true
    if (summary.missingBrowserWaits) hasMissingBrowserWaits = true
    if (summary.unstableBrowserSelector) hasUnstableBrowserSelectors = true
    if (hasMissingAssertions && hasTokenLiterals && hasMissingBrowserWaits && hasUnstableBrowserSelectors) break
  }

  if (hasMissingData) {
    suggestions.push({
      key: 'create_missing_data_source',
      title: 'Create Missing Data Sources',
      description: 'Add CSV seed data sources for unresolved {{data.source.column}} references so validation and scenario fit checks have concrete rows to inspect.',
      applyLabel: 'Create Data Sources',
    })
  }
  if (hasTokenLiterals) {
    suggestions.push({
      key: 'parameterize_hard_coded_tokens',
      title: 'Parameterize Hard-Coded Tokens',
      description: 'Remove bearer/session/token literals from the draft and replace them with project-secret references.',
      applyLabel: 'Externalize Tokens',
    })
  }
  if (hasMissingAssertions) {
    suggestions.push({
      key: 'add_default_assertions',
      title: 'Add Default Assertions',
      description: 'Add response assertions to request actions that currently replay without pass/fail evidence.',
      applyLabel: 'Add Assertions',
    })
  }
  if (hasMissingBrowserWaits) {
    suggestions.push({
      key: 'stabilize_browser_waits',
      title: 'Add Browser Waits',
      description: 'Attach page-ready waits to browser navigation and interaction steps that are likely to race during replay.',
      applyLabel: 'Add Waits',
    })
  }
  if (hasUnstableBrowserSelectors) {
    suggestions.push({
      key: 'stabilize_browser_selectors',
      title: 'Review Selectors',
      description: 'Review brittle selectors against captured DOM or the application. Replacement selectors must exist in the target page.',
      applyLabel: 'Review Selectors',
    })
  }

  return suggestions
}

export function applyMigrationAssistantSuggestion(script: ScriptDefinition, key: MigrationAssistantSuggestion['key']): MigrationAssistantResult {
  switch (key) {
    case 'normalize_action_names':
      return normalizeImportedActionNames(script)
    case 'normalize_think_time':
      return normalizeImportedThinkTime(script)
    case 'apply_gentle_pacing':
      return applyGentlePacing(script)
    case 'apply_per_action_transactions':
      return applyPerActionTransactions(script)
  }
}

export function applyScriptRepairSuggestion(script: ScriptDefinition, key: ScriptRepairSuggestionKey): ScriptRepairResult {
  switch (key) {
    case 'create_missing_data_source':
      return createMissingDataSources(script)
    case 'parameterize_hard_coded_tokens':
      return parameterizeHardCodedTokens(script)
    case 'add_default_assertions':
      return addDefaultAssertions(script)
    case 'stabilize_browser_waits':
      return stabilizeBrowserWaits(script)
    case 'stabilize_browser_selectors':
      return stabilizeBrowserSelectors(script)
  }
}

function createMissingDataSources(script: ScriptDefinition): ScriptRepairResult {
  const nextScript = cloneScript(script)
  const missing = collectMissingDataReferences(nextScript)
  if (missing.size === 0) {
    return { script: nextScript, summary: 'No missing data-source references were found.' }
  }

  nextScript.data_sources = [...(nextScript.data_sources || [])]
  missing.forEach((columns, sourceName) => {
    const resolvedColumns = Array.from(columns).filter(Boolean)
    const finalColumns = resolvedColumns.length > 0 ? resolvedColumns : ['value']
    nextScript.data_sources?.push({
      name: sourceName,
      type: 'csv',
      path: '',
      strategy: 'sequential',
      delimiter: ',',
      first_row_header: true,
      columns: [],
      inline_data: `${finalColumns.join(',')}\n${finalColumns.map(column => `sample_${column}`).join(',')}`,
    })
  })

  return {
    script: nextScript,
    summary: `Created ${missing.size} missing data source${missing.size === 1 ? '' : 's'} from unresolved data references.`,
  }
}

function parameterizeHardCodedTokens(script: ScriptDefinition): ScriptRepairResult {
  const nextScript = cloneScript(script)
  const secretNames = new Map<string, string>()
  const usedSecretNames = new Set<string>()
  let replacements = 0

  const secretNameFor = (base: string, rawValue: string) => {
    const identity = `${base}\u0000${rawValue}`
    const existing = secretNames.get(identity)
    if (existing) return existing
    let name = base
    let suffix = 2
    while (usedSecretNames.has(name)) {
      name = `${base}_${suffix}`
      suffix += 1
    }
    usedSecretNames.add(name)
    secretNames.set(identity, name)
    return name
  }

  const externalizeHeader = (name: string, value: string) => {
    const rawValue = String(value || '').trim()
    if (!rawValue || rawValue.includes('{{')) return value
    if (!TOKENISH_KEY.test(name) && !/^Bearer\s+\S+/i.test(rawValue)) return value
    const base = sanitizeRepairName(name.replace(/^authorization$/i, 'access_token'), 'access_token')
    const literal = rawValue.replace(/^Bearer\s+/i, '')
    const secretName = secretNameFor(base, literal)
    replacements += 1
    return /^Bearer\s+\S+/i.test(rawValue) ? `Bearer {{secret.${secretName}}}` : `{{secret.${secretName}}}`
  }

  nextScript.actions = nextScript.actions.map(action => {
    const updated = {
      ...action,
      headers: { ...(action.headers || {}) },
      header_list: action.header_list?.map(header => ({ ...header })),
    }
    const orderedHeaderNames = new Set(
      (updated.header_list || []).map(header => header.name.trim().toLowerCase()).filter(Boolean),
    )
    Object.entries(updated.headers || {})
      .filter(([key]) => !orderedHeaderNames.has(key.trim().toLowerCase()))
      .forEach(([key, value]) => {
        updated.headers![key] = externalizeHeader(key, value)
      })
    if (updated.header_list?.length) {
      updated.header_list = updated.header_list.map(header => ({
        ...header,
        value: externalizeHeader(header.name, header.value),
      }))
      updated.headers = headerListToCompatibilityMap(updated.header_list, updated.headers)
    }

    if (updated.body && TOKENISH_KEY.test(updated.body)) {
      updated.body = updated.body.replace(hardCodedSensitiveJSONFieldPattern(true), (match, keyName, tokenValue) => {
        if (tokenValue.includes('{{')) return match
        const base = sanitizeRepairName(keyName, 'token_value')
        const secretName = secretNameFor(base, tokenValue)
        replacements += 1
        return `"${keyName}":"{{secret.${secretName}}}"`
      })
    }

    return updated
  })

  return {
    script: nextScript,
    summary: replacements > 0
      ? `Externalized ${replacements} hard-coded token value${replacements === 1 ? '' : 's'} as project-secret references.`
      : 'No hard-coded token literals needed repair.',
  }
}

function addDefaultAssertions(script: ScriptDefinition): ScriptRepairResult {
  const nextScript = cloneScript(script)
  let updatedCount = 0
  nextScript.actions = nextScript.actions.map(action => {
    if (!isHttpLikeAction(action) || (action.assertions || []).length > 0) return action
    updatedCount += 1
    const expected = action.method === 'POST' || action.type === 'POST' ? 201 : 200
    return {
      ...action,
      assertions: [{ type: 'status_code', expected }],
    }
  })
  return {
    script: nextScript,
    summary: updatedCount > 0
      ? `Added default response assertions to ${updatedCount} request action${updatedCount === 1 ? '' : 's'}.`
      : 'Every request action already had assertions.',
  }
}

function stabilizeBrowserWaits(script: ScriptDefinition): ScriptRepairResult {
  const nextScript = cloneScript(script)
  let updatedCount = 0
  nextScript.actions = nextScript.actions.map(action => {
    if (!action.type.startsWith('browser_') || action.wait_for) return action
    if (action.type !== 'browser_click' && action.type !== 'browser_fill' && action.type !== 'browser_navigate') return action
    updatedCount += 1
    return {
      ...action,
      wait_for: action.type === 'browser_navigate'
        ? { type: 'load_state', value: 'networkidle', timeout_ms: 10000 }
        : { type: 'selector', value: action.selector || action.target || 'body', timeout_ms: 10000 },
    }
  })
  return {
    script: nextScript,
    summary: updatedCount > 0
      ? `Added replay waits to ${updatedCount} browser action${updatedCount === 1 ? '' : 's'}.`
      : 'Browser waits were already present.',
  }
}

function stabilizeBrowserSelectors(script: ScriptDefinition): ScriptRepairResult {
  // A generated attribute name is not evidence that an element exists.
  // Retain this key for callers with saved suggestions, but never mutate selectors.
  return { script, summary: 'Review selectors against the captured DOM. No selectors changed; choose a verified element before editing.' }
}

export function normalizeImportedActionNames(script: ScriptDefinition): MigrationAssistantResult {
  const nextScript = cloneScript(script)
  const renamed: string[] = []
  const seen = new Set<string>()

  nextScript.actions = nextScript.actions.map((action, index) => {
    const fallback = `${action.type || 'action'}_${index + 1}`
    const nextName = buildUniqueActionName(normalizeActionName(action.name || '', fallback), seen)
    if (nextName !== action.name) {
      renamed.push(`${action.name || fallback} -> ${nextName}`)
    }
    return {
      ...action,
      name: nextName,
    }
  })

  return {
    script: nextScript,
    summary: renamed.length > 0
      ? `Normalized ${renamed.length} imported action name${renamed.length === 1 ? '' : 's'}: ${renamed.slice(0, 3).join(', ')}${renamed.length > 3 ? ', ...' : ''}`
      : 'Action names were already normalized.',
  }
}

export function normalizeImportedThinkTime(script: ScriptDefinition): MigrationAssistantResult {
  const nextScript = cloneScript(script)
  const thinkTimeType = canonicalThinkTimeType(nextScript.config.think_time?.type)
  if (thinkTimeType === 'none' || thinkTimeType === 'recorded') {
    nextScript.config.think_time = thinkTimeConfigForType(nextScript.config.think_time, thinkTimeType)
    return {
      script: nextScript,
      summary: thinkTimeType === 'none'
        ? 'Think time is explicitly disabled and its policy controls were preserved.'
        : 'Recorded think time already preserves source timing and policy controls.',
    }
  }
  nextScript.config.think_time = {
    ...(nextScript.config.think_time || { type: 'fixed', mean_ms: 1000 }),
    type: nextScript.config.think_time?.type || 'fixed',
    mean_ms: (nextScript.config.think_time?.mean_ms || 0) > 0 ? (nextScript.config.think_time?.mean_ms || 1000) : 1000,
    ignore: false,
  }

  return {
    script: nextScript,
    summary: 'Applied imported think time defaults with think time enabled.',
  }
}

export function applyGentlePacing(script: ScriptDefinition): MigrationAssistantResult {
  const nextScript = cloneScript(script)
  nextScript.config.pacing = {
    ...(nextScript.config.pacing || { type: 'fixed_delay', delay_ms: 1000 }),
    type: 'fixed_delay',
    delay_ms: nextScript.config.pacing?.delay_ms && nextScript.config.pacing.delay_ms > 0
      ? nextScript.config.pacing.delay_ms
      : 1000,
  }

  return {
    script: nextScript,
    summary: `Applied fixed-delay pacing at ${formatMillisecondsAsSecondsDuration(nextScript.config.pacing.delay_ms)} per iteration.`,
  }
}

export function applyPerActionTransactions(script: ScriptDefinition): MigrationAssistantResult {
  const nextScript = cloneScript(script)
  nextScript.config.run_logic = {
    ...(nextScript.config.run_logic || {}),
    auto_transactions: 'per_action',
  }

  return {
    script: nextScript,
    summary: 'Enabled per-action transactions for imported draft review.',
  }
}

export function summarizeParameters(parameters: ScriptParameterDefinition[]): string[] {
  return parameters.map((parameter) => `${parameter.name || 'unnamed'} • ${parameter.type || 'list'}`)
}

export function summarizeDataSources(dataSources: ScriptDataSource[]): string[] {
  return dataSources.map((source) => `${source.name || 'unnamed'} • ${source.type || 'csv'}`)
}
