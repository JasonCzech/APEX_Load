import { isLinkedDataset } from './linkedDatasetModel'
import type { ReplayPreflight, ScriptActionDefinition, ScriptDefinition } from '../types/scripts'
import { type LinkedReplayPools, linkedReplayReads, withLinkedDataPoolChecks } from './linkedDataPoolReplay'
import type { ProjectSecretStatus } from '../types/secrets'
import {
  actionExecutionBlockerDetails,
  actionMetadataBool,
} from './scriptActionHelpers'
import { analyzeVariableReadiness } from './variableFlow'
import { unsupportedDatabaseDriverIssue } from './protocolRuntimeOptions'
import { proxyCredentialBlockerText, withoutProxyCredentials } from './proxyCredentialSecrets'
import { activeProxyOnlySecretRefs, inactiveProxySecretCheckDetail, withoutInactiveProxySecretNames } from './scriptSecretReferenceModel'
import { parameterReadsDataset } from './dslParameterCatalog'

type ScriptWithPhases = ScriptDefinition & {
  init?: ScriptActionDefinition[]
  teardown?: ScriptActionDefinition[]
}

// Group 3 is the bound value name of a {{secret.NAME:field}} reference.
const REPLAY_TEMPLATE_REF_PATTERN = /\{\{\s*(var|env|data|param|secret)\.([a-zA-Z0-9_.-]+)(?::([A-Za-z][A-Za-z0-9_]{0,31}))?/g

/** The variables text uses as template values (`{{var.x}}`, `{{data.x}}` and the like; not secrets). */
export function templateVariableNames(text: string): Set<string> {
  const names = new Set<string>()
  for (const match of text.matchAll(REPLAY_TEMPLATE_REF_PATTERN)) {
    if (match[1] !== 'secret') names.add(match[2])
  }
  return names
}

const actionTemplateVariableNamesCache = new WeakMap<object, ReadonlySet<string>>()

function collectTemplateVariableNames(value: unknown, names: Set<string>): void {
  if (typeof value === 'string') {
    if (!value.includes('{{')) return
    for (const match of value.matchAll(REPLAY_TEMPLATE_REF_PATTERN)) {
      if (match[1] !== 'secret') names.add(match[2])
    }
    return
  }
  if (!value || typeof value !== 'object') return
  if (Array.isArray(value)) {
    for (let i = 0; i < value.length; i++) collectTemplateVariableNames(value[i], names)
    return
  }
  const record = value as Record<string, unknown>
  for (const key of Object.keys(record)) {
    if (key.includes('{{')) collectTemplateVariableNames(key, names)
    collectTemplateVariableNames(record[key], names)
  }
}

/**
 * Extracts template variable names across `action` without full JSON serialization,
 * memoized per action object identity for multi-thousand-step scripts.
 */
export function actionTemplateVariableNames(action: ScriptActionDefinition): ReadonlySet<string> {
  const cached = actionTemplateVariableNamesCache.get(action)
  if (cached) return cached
  const names = new Set<string>()
  collectTemplateVariableNames(action, names)
  actionTemplateVariableNamesCache.set(action, names)
  return names
}
const REPLAY_PREFLIGHT_MAX_CONTROL_DEPTH = 32
const REPLAY_REVIEW_GATE_MAX_CONTROL_DEPTH = 64
const DEDICATED_PROJECT_SECRET_FIELDS = new Set([
  'dsn_secret',
  'sasl_password_secret',
  'connection_string_secret',
  'ca_cert_secret',
])
const NON_EXECUTABLE_SCRIPT_ROOT_FIELDS = new Set([
  'id',
  'ref_key',
  'name',
  'version',
  'protocol',
  'project_id',
  'folder_id',
  'generated_by',
  'generated_from',
  'metadata',
  'created_at',
  'updated_at',
])

// A secret name as the controller compares it (upper case, `.`/`-` as `_`).
// A bound value key keeps its field lower case: CRM_LOGIN:username.
function canonicalProjectSecretName(value: string): string {
  const [name, field] = value.trim().split(':', 2)
  const canonical = name.trim().toUpperCase().replace(/[.-]/g, '_')
  return field === undefined ? canonical : `${canonical}:${field.trim().toLowerCase()}`
}

// The secrets and bound value keys a set of statuses shows as configured. A
// configured secret's status carries its bound values, so a required
// NAME:field key is configured when its secret is and the row holds the field;
// a status the controller answered for the key itself counts too.
/**
 * Splits missing secret names into secrets and bound value keys (NAME:field).
 * A bound value of a secret that is itself missing folds into that secret:
 * configuring the secret comes first.
 */
export function splitMissingBoundValues(missing: readonly string[]): { secrets: string[]; boundValues: string[] } {
  const secrets = missing.filter(name => !name.includes(':'))
  const missingSecrets = new Set(secrets.map(canonicalProjectSecretName))
  const boundValues = missing.filter(name => name.includes(':') && !missingSecrets.has(canonicalProjectSecretName(name.split(':')[0])))
  return { secrets, boundValues }
}

/** The controller's wording for bound values a run reads but no secret holds. */
export function missingBoundValuesText(boundValues: readonly string[]): string {
  if (boundValues.length === 0) return ''
  return `Bound value${boundValues.length === 1 ? '' : 's'} not set: ${boundValues.join(', ')} (add ${boundValues.length === 1 ? 'it' : 'them'} to the secret, or create the secret).`
}

// "2 project secrets configured.", counting a required bound value apart.
function configuredSecretsDetail(required: readonly string[]): string {
  const secrets = required.filter(name => !name.includes(':')).length
  const boundValues = required.length - secrets
  const parts = [
    secrets > 0 ? `${secrets} project secret${secrets === 1 ? '' : 's'}` : '',
    boundValues > 0 ? `${boundValues} bound value${boundValues === 1 ? '' : 's'}` : '',
  ].filter(Boolean)
  return `${parts.join(' and ')} configured.`
}

function configuredSecretKeys(statuses: readonly ProjectSecretStatus[]): Set<string> {
  const configured = new Set<string>()
  for (const status of statuses) {
    if (!status.configured) continue
    const name = canonicalProjectSecretName(status.name)
    configured.add(name)
    for (const bound of status.bound_values || []) configured.add(`${name}:${bound.name.toLowerCase()}`)
  }
  return configured
}

export function replayPreflightStatusLabel(preflight?: ReplayPreflight | null) {
  if (!preflight) return 'Not checked'
  if (!preflight.valid) return 'Needs attention'
  if ((preflight.checks || []).some(check => check.status === 'warn')) return 'Ready with notes'
  return 'Ready'
}

function phaseReplayActions(script: ScriptDefinition): ScriptActionDefinition[] {
  const phasedScript = script as ScriptWithPhases
  return [
    ...(phasedScript.init || []),
    ...(script.actions || []),
    ...(phasedScript.teardown || []),
  ]
}

function actionMetadataString(action: ScriptActionDefinition, key: string): string {
  const value = action.metadata?.[key]
  return typeof value === 'string' ? value.trim().toLowerCase() : ''
}

function reviewRequiredAction(action: ScriptActionDefinition): boolean {
  return actionMetadataBool(action, 'review_required')
    || actionMetadataBool(action, 'promotion_blocker')
    || actionMetadataString(action, 'review_gate') === 'bruno_javascript'
}

function durableImportReviewGateAction(action: ScriptActionDefinition): boolean {
  const gate = actionMetadataString(action, 'review_gate')
  const profile = actionMetadataString(action, 'source_profile')
  return gate.startsWith('bruno_') || (profile === 'bruno_native' && reviewRequiredAction(action))
}

function reviewGatedJavaScriptAction(action: ScriptActionDefinition): boolean {
  return action.type?.trim().toLowerCase() === 'browser_evaluate_js'
    && (
      actionMetadataString(action, 'review_gate') === 'javascript'
      || actionMetadataBool(action, 'review_required')
      || actionMetadataBool(action, 'promotion_blocker')
    )
}

function appendReviewGateIssues(
  action: ScriptActionDefinition,
  path: string,
  script: ScriptDefinition,
  issues: string[],
  enforceBrowserPolicy: boolean,
): void {
  const blockers = actionExecutionBlockerDetails(action)
  const name = action.name?.trim()
  const label = name ? `${path} "${name}"` : path
  if (blockers.length > 0) {
    issues.push(
      `${label}: execution blocker ${blockers.join(', ')} blocks replay until the imported behavior is resolved`,
    )
  }
  if (durableImportReviewGateAction(action)) {
    issues.push(`${label}: review-required action blocks replay until review metadata is removed`)
    return
  }
  if (!enforceBrowserPolicy || script.protocol?.trim().toLowerCase() !== 'browser') return
  const policy = script.config.browser?.review_policy
  if (reviewGatedJavaScriptAction(action)) {
    if (!policy?.allow_reviewed_javascript) {
      issues.push(
        `${label}: review-gated JavaScript requires config.browser.review_policy.allow_reviewed_javascript=true before replay`,
      )
    }
    return
  }
  if (reviewRequiredAction(action) && !policy?.allow_review_required) {
    issues.push(
      `${label}: review-required action requires config.browser.review_policy.allow_review_required=true before replay`,
    )
  }
}

function collectReviewGateIssues(
  actions: ScriptActionDefinition[],
  pathPrefix: string,
  depth: number,
  script: ScriptDefinition,
  issues: string[],
  enforceBrowserPolicy: boolean,
): void {
  if (depth > REPLAY_REVIEW_GATE_MAX_CONTROL_DEPTH) {
    issues.push(`${pathPrefix}: action nesting exceeds ${REPLAY_REVIEW_GATE_MAX_CONTROL_DEPTH} levels`)
    return
  }
  actions.forEach((action, index) => {
    const path = `${pathPrefix}[${index}]`
    appendReviewGateIssues(action, path, script, issues, enforceBrowserPolicy)

    if (action.type?.trim().toLowerCase() === 'http_sequence') {
      const requests = action.params && Array.isArray(action.params.requests)
        ? action.params.requests
        : []
      requests.forEach((request, requestIndex) => {
        if (!request || typeof request !== 'object' || Array.isArray(request)) return
        appendReviewGateIssues(
          request as ScriptActionDefinition,
          `${path}.params.requests[${requestIndex}]`,
          script,
          issues,
          enforceBrowserPolicy,
        )
      })
    }

    if (!action.control) return
    collectReviewGateIssues(action.control.steps || [], `${path}.control.steps`, depth + 1, script, issues, enforceBrowserPolicy)
    collectReviewGateIssues(action.control.else || [], `${path}.control.else`, depth + 1, script, issues, enforceBrowserPolicy)
	;(action.control.cases || []).forEach((switchCase, caseIndex) => {
		collectReviewGateIssues(switchCase.steps || [], `${path}.control.cases[${caseIndex}].steps`, depth + 1, script, issues, enforceBrowserPolicy)
	})
	collectReviewGateIssues(action.control.default || [], `${path}.control.default`, depth + 1, script, issues, enforceBrowserPolicy)
  })
}

/**
 * The review gates that refuse a replay of script, worded as the server words
 * them. With enforceBrowserPolicy false, a browser script's review_policy
 * gates are left out, as the server leaves them out when it judges a saved
 * script before a start (storedScriptReplayGateError): those a per-replay
 * override may still allow. Execution blockers and durable import gates stay.
 */
export function replayReviewGateIssues(script: ScriptDefinition, { enforceBrowserPolicy = true }: { enforceBrowserPolicy?: boolean } = {}): string[] {
  const phasedScript = script as ScriptWithPhases
  const issues: string[] = []
  collectReviewGateIssues(phasedScript.init || [], 'init', 1, script, issues, enforceBrowserPolicy)
  collectReviewGateIssues(script.actions || [], 'actions', 1, script, issues, enforceBrowserPolicy)
  collectReviewGateIssues(phasedScript.teardown || [], 'teardown', 1, script, issues, enforceBrowserPolicy)
  return issues.sort()
}

const controlShellActionCache = new WeakMap<ScriptActionDefinition, ScriptActionDefinition>()

function controlShellAction(action: ScriptActionDefinition): ScriptActionDefinition {
  if (!action.control) return action
  const cached = controlShellActionCache.get(action)
  if (cached) return cached
  const shell: ScriptActionDefinition = {
    ...action,
    control: {
      condition: action.control.condition,
      count: action.control.count,
      max_iterations: action.control.max_iterations,
      for_each: action.control.for_each,
      do_while: action.control.do_while,
      cases: action.control.cases?.map(switchCase => ({ condition: switchCase.condition, steps: [] })),
    },
  }
  controlShellActionCache.set(action, shell)
  return shell
}

function actionDefinitionCount(actions: ScriptActionDefinition[], depth: number): number {
  return actions.reduce((count, action) => {
    switch (action.type?.trim().toLowerCase()) {
      case 'control_if':
        if (!action.control || depth >= REPLAY_PREFLIGHT_MAX_CONTROL_DEPTH) return count
        return count
          + actionDefinitionCount(action.control.steps || [], depth + 1)
          + actionDefinitionCount(action.control.else || [], depth + 1)
      case 'control_loop':
        if (!action.control || depth >= REPLAY_PREFLIGHT_MAX_CONTROL_DEPTH) return count
        return count + actionDefinitionCount(action.control.steps || [], depth + 1)
	  case 'control_switch':
		if (!action.control || depth >= REPLAY_PREFLIGHT_MAX_CONTROL_DEPTH) return count
		return count
			+ (action.control.cases || []).reduce((total, switchCase) => total + actionDefinitionCount(switchCase.steps || [], depth + 1), 0)
			+ actionDefinitionCount(action.control.default || [], depth + 1)
      default:
        return count + 1
    }
  }, 0)
}

function expectedReplayActionCount(actions: ScriptActionDefinition[], depth: number): number {
  return actions.reduce((count, action) => {
    switch (action.type?.trim().toLowerCase()) {
      case 'control_if': {
        if (!action.control || depth >= REPLAY_PREFLIGHT_MAX_CONTROL_DEPTH) return count
        const thenCount = expectedReplayActionCount(action.control.steps || [], depth + 1)
        const elseCount = expectedReplayActionCount(action.control.else || [], depth + 1)
        return count + Math.max(thenCount, elseCount)
      }
      case 'control_loop': {
        if (!action.control || depth >= REPLAY_PREFLIGHT_MAX_CONTROL_DEPTH) return count
        const bodyCount = expectedReplayActionCount(action.control.steps || [], depth + 1)
        const passes = action.control.count && action.control.count > 0 ? action.control.count : 1
        return count + (bodyCount * passes)
      }
	  case 'control_switch': {
		if (!action.control || depth >= REPLAY_PREFLIGHT_MAX_CONTROL_DEPTH) return count
		const branchCounts = (action.control.cases || []).map(switchCase => expectedReplayActionCount(switchCase.steps || [], depth + 1))
		branchCounts.push(expectedReplayActionCount(action.control.default || [], depth + 1))
		return count + Math.max(0, ...branchCounts)
	  }
      default:
        return count + 1
    }
  }, 0)
}

function sortedValues(values: Set<string>): string[] {
  return Array.from(values).sort()
}

const templateRefsCache = new WeakMap<object, Map<string, readonly string[]>>()
const dedicatedSecretRefsCache = new WeakMap<object, readonly string[]>()

function extractTemplateRefsFromString(text: string, kind: string, refs: Set<string>): void {
  if (!text.includes('{{')) return
  for (const match of text.matchAll(REPLAY_TEMPLATE_REF_PATTERN)) {
    if (match[1] === kind && match[2]) {
      // A bound value reference needs the bound value (NAME:field), as the
      // controller's preflight lists it, not the secret's value.
      refs.add(kind === 'secret' ? canonicalProjectSecretName(match[3] ? `${match[2]}:${match[3]}` : match[2]) : match[2])
    }
  }
}

function collectTemplateRefsUncached(value: unknown, kind: string, refs: Set<string>): void {
  if (typeof value === 'string') {
    extractTemplateRefsFromString(value, kind, refs)
    return
  }
  if (!value || typeof value !== 'object') return
  if (typeof (value as { toJSON?: unknown }).toJSON === 'function') {
    extractTemplateRefsFromString(JSON.stringify(value) || '', kind, refs)
    return
  }
  if (Array.isArray(value)) {
    for (let i = 0; i < value.length; i++) collectTemplateRefsUncached(value[i], kind, refs)
    return
  }
  const record = value as Record<string, unknown>
  for (const key of Object.keys(record)) {
    if (key.includes('{{')) extractTemplateRefsFromString(key, kind, refs)
    collectTemplateRefsUncached(record[key], kind, refs)
  }
}

function collectTemplateRefs(value: unknown, kind: string): readonly string[] {
  if (value !== null && typeof value === 'object') {
    const byKind = templateRefsCache.get(value)
    const cached = byKind?.get(kind)
    if (cached) return cached
    const refs = new Set<string>()
    collectTemplateRefsUncached(value, kind, refs)
    const sorted = sortedValues(refs)
    const map = byKind || new Map<string, readonly string[]>()
    map.set(kind, sorted)
    if (!byKind) templateRefsCache.set(value, map)
    return sorted
  }
  const refs = new Set<string>()
  collectTemplateRefsUncached(value, kind, refs)
  return sortedValues(refs)
}

function isReviewOnlyAction(value: Record<string, unknown>): boolean {
  if (!('name' in value) || !('target' in value)) return false
  const type = typeof value.type === 'string' ? value.type.trim().toLowerCase() : ''
  return type === 'source_review' || type === 'review_required'
}

function collectDedicatedProjectSecretRefs(value: unknown, refs: Set<string>, root = false, dedicatedField = false): void {
  if (Array.isArray(value)) {
    value.forEach(item => collectDedicatedProjectSecretRefs(item, refs, false, dedicatedField))
    return
  }
  if (value && typeof value === 'object') {
    const record = value as Record<string, unknown>
    if (!root && !dedicatedField) {
      const cached = dedicatedSecretRefsCache.get(record)
      if (cached) {
        cached.forEach(name => refs.add(name))
        return
      }
      if (isReviewOnlyAction(record)) {
        dedicatedSecretRefsCache.set(record, [])
        return
      }
      const localRefs = new Set<string>()
      Object.entries(record).forEach(([key, child]) => {
        const normalizedKey = key.trim().toLowerCase()
        collectDedicatedProjectSecretRefs(child, localRefs, false, DEDICATED_PROJECT_SECRET_FIELDS.has(normalizedKey))
      })
      const collected = Array.from(localRefs)
      dedicatedSecretRefsCache.set(record, collected)
      collected.forEach(name => refs.add(name))
      return
    }
    if (isReviewOnlyAction(record)) return
    Object.entries(record).forEach(([key, child]) => {
      const normalizedKey = key.trim().toLowerCase()
      if (root && NON_EXECUTABLE_SCRIPT_ROOT_FIELDS.has(normalizedKey)) return
      collectDedicatedProjectSecretRefs(child, refs, false, DEDICATED_PROJECT_SECRET_FIELDS.has(normalizedKey))
    })
    return
  }
  if (!dedicatedField || typeof value !== 'string' || value.includes('{{')) return
  const name = canonicalProjectSecretName(value)
  if (/^[A-Z0-9_]{1,249}$/.test(name)) refs.add(name)
}

// The secrets check detail when nothing is required: secrets referenced only
// by proxy credentials that are not in use are named, as the server does.
function noRequiredSecretsDetail(script: ScriptDefinition | null | undefined): string {
  const inactive = inactiveProxySecretCheckDetail(script)
  return inactive ? `No required project secrets. ${inactive}` : 'No project secret references detected.'
}

// The secrets check detail when some secret is required: the server's
// ReplaySecretCheckDetail appends the not-in-use proxy secrets after the
// required/missing wording, so the dashboard names them on every surface.
function withInactiveProxySecretsDetail(detail: string, script: ScriptDefinition | null | undefined): string {
  const inactive = inactiveProxySecretCheckDetail(script)
  return inactive ? `${detail.replace(/\.$/, '')}; ${inactive}` : detail
}

export function reconcileReplayPreflightSecretStatus(
  preflight: ReplayPreflight,
  statuses: readonly ProjectSecretStatus[],
  statusKnown: boolean,
  statusUnavailable = false,
  // Display names for the secrets (secretBindingDisplayNames), by exact name.
  secretLabels: ReadonlyMap<string, string> = new Map(),
  // The script the preflight describes: a secret only a proxy credential that
  // is not in use references is not required, even where an older
  // controller's preflight lists it.
  script?: ScriptDefinition | null,
): ReplayPreflight {
  const required = withoutInactiveProxySecretNames(
    Array.from(new Set((preflight.required_secrets || []).map(canonicalProjectSecretName).filter(Boolean))).sort(),
    script,
  )
  if (!statusKnown) {
    return {
      ...preflight,
      valid: required.length === 0 ? preflight.valid : false,
      required_secrets: required,
      // A local draft preflight deliberately treats every reference as missing.
      // Until the project-scoped status probe returns, do not present that
      // pessimistic placeholder as an authoritative missing-secret result.
      missing_secrets: [],
      checks: (preflight.checks || []).map(check => check.id === 'secrets' && required.length > 0
        ? {
            ...check,
            status: 'warn' as const,
            detail: statusUnavailable
              ? 'Project secret status is temporarily unavailable.'
              : 'Checking project secret configuration…',
          }
        : check),
    }
  }

  const configured = configuredSecretKeys(statuses)
  const missing = required.filter(name => !configured.has(name))
  const checks = (preflight.checks || []).map(check => {
    if (check.id !== 'secrets') return check
    if (required.length === 0) {
      return { ...check, status: 'pass' as const, detail: noRequiredSecretsDetail(script) }
    }
    if (missing.length === 0) {
      return {
        ...check,
        status: 'pass' as const,
        detail: withInactiveProxySecretsDetail(configuredSecretsDetail(required), script),
      }
    }
    // A secret only an in-use proxy credential references is worded as the
    // proxy's problem, with both ways out.
    const proxyRefs = activeProxyOnlySecretRefs(script)
    // A missing NAME:field is a bound value the secret lacks (or a secret that
    // is missing altogether, which the secret's own line already names).
    const { secrets: missingSecrets, boundValues } = splitMissingBoundValues(missing)
    const generic = missingSecrets.filter(name => !proxyRefs.has(name))
    return {
      ...check,
      status: 'fail' as const,
      detail: withInactiveProxySecretsDetail([
        generic.length > 0 ? `Configure missing project secret${generic.length === 1 ? '' : 's'}: ${generic.map(name => secretLabels.get(name) || name).join(', ')}.` : '',
        missingBoundValuesText(boundValues),
        ...missingSecrets.filter(name => proxyRefs.has(name)).map(name => proxyCredentialBlockerText(name, proxyRefs.get(name) || []).description),
      ].filter(Boolean).join(' '), script),
    }
  })
  return {
    ...preflight,
    // Once project-scoped status is authoritative, a missing value is a hard
    // runtime prerequisite. The draft remains saveable, but launch must stop.
    valid: missing.length === 0 ? preflight.valid : false,
    required_secrets: required,
    missing_secrets: missing,
    checks,
  }
}

// collectReadinessSecretRefs gathers the project secrets replay steps use.
// Review-only steps are evidence and never run. A control contributes only its
// shell (condition) refs here; its bodies are walked on their own. Variable
// readiness is analyzeVariableReadiness's, the server's execution-order model.
function collectReadinessSecretRefs(actions: ScriptActionDefinition[], secrets: Set<string>, depth: number): void {
  if (depth > REPLAY_PREFLIGHT_MAX_CONTROL_DEPTH) return
  actions.forEach(action => {
    if (isReviewOnlyAction(action as unknown as Record<string, unknown>)) return
    const type = action.type?.trim().toLowerCase()
    const isIf = type === 'control_if'
    const isSwitch = type === 'control_switch'
    const isControl = isIf || isSwitch || type === 'control_loop'
    collectTemplateRefs(isControl ? controlShellAction(action) : action, 'secret').forEach(name => secrets.add(name))
    if (!isControl || !action.control) return
    collectReadinessSecretRefs(action.control.steps || [], secrets, depth + 1)
    if (isIf) collectReadinessSecretRefs(action.control.else || [], secrets, depth + 1)
    if (isSwitch) {
      ;(action.control.cases || []).forEach(switchCase => collectReadinessSecretRefs(switchCase.steps || [], secrets, depth + 1))
      collectReadinessSecretRefs(action.control.default || [], secrets, depth + 1)
    }
  })
}

function buildDataWarnings(script: ScriptDefinition): string[] {
  const sourceNames = new Set<string>()
  // A link holds no rows: replay reads the data pool's when it starts. Its own
  // check (withLinkedDataPoolChecks) says what it reads or why it cannot.
  const warnings: string[] = []

  ;(script.data_sources || []).forEach(source => {
    const name = source.name?.trim()
    if (name) sourceNames.add(name)
    // A data pool link or live table holds no rows of its own.
    if (isLinkedDataset(source) || (source.type || '').trim().toLowerCase() === 'live_table') return
    const hasInlineData = Boolean(source.inline_data?.trim())
    const hasPath = Boolean(source.path?.trim())
    const hasStorageRef = Boolean(source.storage_ref?.trim())
    if (!hasPath && !hasInlineData && !hasStorageRef) {
      const requirement = source.type === 'file' ? 'an uploaded governed asset' : 'a file path or inline data'
      warnings.push(`Data source ${name || 'unnamed'} needs ${requirement}.`)
    }
  })

  ;(script.parameters || []).forEach(parameter => {
    if (!parameterReadsDataset(parameter)) return
    const sourceName = parameter.data_source?.trim()
    if (sourceName && !sourceNames.has(sourceName)) {
      warnings.push(`Parameter ${parameter.name || 'unnamed'} references missing data source ${sourceName}.`)
    }
  })

  return warnings.sort()
}

function runtimePrerequisites(script: ScriptDefinition, browserRequired: boolean): string[] {
  if (!browserRequired) {
    if (script.protocol === 'sap_gui') return ['SAP GUI execution is unavailable: no bundled runtime adapter. Save a reference artifact for review.']
    if (script.protocol === 'java_vuser') return ['Java runner availability and authoring approval are not verified by static checks. Execution requires an approved draft and a compatible governed JVM runner.']
    return [`Required protocol: ${script.protocol}`, 'Runner availability and target connectivity are checked when debugging starts.']
  }
  return [
    `Browser engine: ${script.config.browser?.engine || 'chromium'}`,
    `Screenshot capture: ${script.config.browser?.capture_screenshots || 'on_error'}`,
  ]
}

function browserEvidenceCaptureCheck(script: ScriptDefinition) {
  const capture = script.config.browser?.capture_screenshots?.trim() || 'on_error'
  const captureDisabled = ['off', 'none', 'disabled'].includes(capture.toLowerCase())
  return {
    id: 'evidence_capture',
    label: 'Evidence capture',
    status: captureDisabled ? 'warn' : 'pass',
    detail: captureDisabled
      ? 'Screenshot capture is disabled; enable per_action or on_error before using replay as promotion evidence.'
      : 'Replay will capture screenshot, DOM, console, and network evidence for browser review.',
  }
}

/**
 * A preflight with the review gates a refused start named added to it, for a
 * refusal that lists only its gates (an older controller's bare text, or a
 * gate refusal without a preflight). Both sides word a gate alike, so a gate
 * the preflight already lists is not listed twice.
 */
export function withRefusedReviewGates(preflight: ReplayPreflight, gateIssues: readonly string[]): ReplayPreflight {
  const known = new Set((preflight.issues || []).map(issue => issue.trim()))
  const added = [...new Set(gateIssues.map(issue => issue.trim()).filter(issue => issue && !known.has(issue)))]
  if (added.length === 0) return preflight.valid ? { ...preflight, valid: false } : preflight
  const checks = preflight.checks || []
  const gateCheck = checks.find(check => check.id === 'review_gates')
  const detail = [...(gateCheck?.status === 'fail' && gateCheck.detail ? [gateCheck.detail] : []), ...added].join('; ')
  return {
    ...preflight,
    valid: false,
    issues: [...(preflight.issues || []), ...added],
    checks: gateCheck
      ? checks.map(check => check === gateCheck ? { ...check, status: 'fail' as const, detail } : check)
      : [...checks, { id: 'review_gates', label: 'Review gates', status: 'fail' as const, detail }],
  }
}

/**
 * The blocking variables no producer can help with: those an undeclared
 * {{param.*}} use blocks, which only a declared script parameter satisfies,
 * and those a protocol configuration reference blocks, which no step can
 * supply. A preflight lists them (the server's and the local one), as empty
 * lists when there are none; for one from an older controller, which omits
 * them, they are derived from the script it describes, as neither depends on
 * replay seeds. Without the script either, none is known. The editor words a
 * blocking value by them, and the import review lists the configuration ones,
 * so both tell one story.
 */
export function replayBlockingKinds(
  preflight: Pick<ReplayPreflight, 'blocking_variables' | 'param_blocking_variables' | 'config_blocking_variables'> | null | undefined,
  script?: ScriptDefinition,
): { param: Set<string>; config: Set<string> } {
  if (Array.isArray(preflight?.param_blocking_variables) || Array.isArray(preflight?.config_blocking_variables)) {
    return { param: new Set(preflight?.param_blocking_variables || []), config: new Set(preflight?.config_blocking_variables || []) }
  }
  if (!script || !(preflight?.blocking_variables || []).length) return { param: new Set(), config: new Set() }
  const readiness = analyzeVariableReadiness(script)
  return { param: new Set(readiness.paramBlocking), config: new Set(readiness.configBlocking) }
}

/**
 * The replay preflight the editor can tell before asking the controller.
 * linkedDataPools are the editor's reads of the linked data pools, when
 * loaded: each linked dataset is then checked and says which data pool and
 * rows it reads. Without them, only a link to choose again is judged.
 */
export function buildLocalReplayPreflight(script: ScriptDefinition, variables?: Record<string, string>, linkedDataPools?: LinkedReplayPools): ReplayPreflight {
  const phaseActions = phaseReplayActions(script)
  const definitionCount = actionDefinitionCount(phaseActions, 0)
  const expectedCount = expectedReplayActionCount(phaseActions, 0)
  // A proxy credential that is not in use (proxy mode none, system or PAC; a
  // browser proxy with no server) is never sent, so its secret is not required.
  const requiredSecrets = new Set<string>(collectTemplateRefs(withoutProxyCredentials(script, 'inactive').config, 'secret'))
  collectDedicatedProjectSecretRefs(script, requiredSecrets, true)
  collectReadinessSecretRefs(phaseActions, requiredSecrets, 0)
  // HTTP replay sends a missing variable as its placeholder text and warns, as
  // LoadRunner does; the rest refuse replay (see the API preflight).
  const readiness = analyzeVariableReadiness(script, variables)

  const dataWarnings = buildDataWarnings(script)
  const missingVariableList = readiness.missing
  const blockingVariableList = readiness.blocking
  const placeholderVariableList = missingVariableList.filter(name => !blockingVariableList.includes(name))
  const requiredSecretList = sortedValues(requiredSecrets)
  const browserRequired = script.protocol === 'browser'
  const prerequisites = runtimePrerequisites(script, browserRequired)
  const hasRequiredFields = Boolean(script.name && definitionCount > 0)
  const gateIssues = replayReviewGateIssues(script)

  const checks = [
    {
      id: 'validation',
      label: 'Script validation',
      status: hasRequiredFields ? 'pass' : 'fail',
      detail: hasRequiredFields ? 'Ready' : 'Script name and actions are required.',
    },
    {
      id: 'review_gates',
      label: 'Review gates',
      status: gateIssues.length > 0 ? 'fail' : 'pass',
      detail: gateIssues.length > 0 ? gateIssues.join('; ') : 'No review-gated actions block replay.',
    },
    {
      id: 'variables',
      label: 'Variable readiness',
      status: blockingVariableList.length > 0 ? 'fail' : (missingVariableList.length > 0 ? 'warn' : 'pass'),
      detail: missingVariableList.length > 0
        ? [blockingVariableList.length > 0 ? `Unresolved: ${blockingVariableList.join(', ')}` : '', placeholderVariableList.length > 0 ? `Sent as placeholder text: ${placeholderVariableList.join(', ')}` : ''].filter(Boolean).join('; ')
        : 'All replay variables are seeded or extracted before use.',
    },
    {
      id: 'secrets',
      label: 'Secret bindings',
      status: requiredSecretList.length > 0 ? 'warn' : 'pass',
      detail: requiredSecretList.length > 0 ? withInactiveProxySecretsDetail(requiredSecretList.join(', '), script) : noRequiredSecretsDetail(script),
    },
    {
      id: 'data_sources',
      label: 'Data source readiness',
      status: dataWarnings.length > 0 ? 'fail' : (script.data_sources?.length ? 'warn' : 'pass'),
      detail: dataWarnings.length > 0 ? dataWarnings.join('; ') : `${script.data_sources?.length || 0} data source${(script.data_sources?.length || 0) === 1 ? '' : 's'} configured.`,
    },
    {
      id: 'runtime',
      label: 'Runtime prerequisites',
      status: 'warn',
      detail: prerequisites.join('; '),
    },
  ]
  if (browserRequired) checks.push(browserEvidenceCaptureCheck(script))
  // As the server's database_driver check (importreview.ReplayMessagingPreflight):
  // a stored driver this build does not link refuses replay until it is changed.
  const driverIssue = unsupportedDatabaseDriverIssue(script)
  if (script.protocol === 'database') {
    checks.push({
      id: 'database_driver',
      label: 'Database driver',
      status: driverIssue ? 'fail' : 'pass',
      detail: driverIssue || 'The database driver is included in this build.',
    })
  }

  return withLinkedDataPoolChecks({
    valid: hasRequiredFields && gateIssues.length === 0 && blockingVariableList.length === 0 && dataWarnings.length === 0 && !driverIssue,
    action_count: definitionCount,
    expected_action_count: expectedCount,
    data_source_count: script.data_sources?.length || 0,
    parameter_count: script.parameters?.length || 0,
    browser_required: browserRequired,
    missing_variables: missingVariableList,
    blocking_variables: blockingVariableList,
    placeholder_variables: placeholderVariableList,
    late_produced_variables: readiness.lateProduced,
    param_blocking_variables: readiness.paramBlocking,
    config_blocking_variables: readiness.configBlocking,
    data_source_issues: dataWarnings,
    required_secrets: requiredSecretList,
    missing_secrets: requiredSecretList,
    runtime_prerequisites: prerequisites,
    issues: driverIssue ? [...gateIssues, driverIssue] : gateIssues,
    warnings: placeholderVariableList.length > 0
      ? [...dataWarnings, `variable(s) with no seed or preceding extractor are sent as placeholder text: ${placeholderVariableList.join(', ')}`]
      : dataWarnings,
    checks,
  }, linkedReplayReads(script, linkedDataPools))
}
