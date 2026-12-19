import { type RuntimeSettingsOverride, type ScenarioRuntimeSettingsDraft, type StoredScript } from '../types'
import { type ScriptConfig, type TransactionSLAConfig, type TransactionSLATarget } from '../types/scripts'
import { type PartialRuntimeSettingsOverride, type RuntimeProtocolSectionKey } from '../types/runtimeSettings'
import {
  RUNTIME_PROTOCOL_OVERRIDE_SECTIONS,
  browserReadBrowserEmulation,
  effectiveRuntimeValue,
  isPartialRuntimeDraft,
  isRuntimeProtocolSectionApplicable,
  isExchangeCaptureApplicable,
  isRuntimeDraftEmpty,
  isRuntimeFieldApplicable,
  overrideFieldValue,
  resetOverrideField,
  runtimeDraftFromOverride,
  prepareRuntimeOverrideReader,
  runtimeOverrideFieldPaths,
  runtimeOverridePathWireSegments,
  runtimeOverrideFromScriptConfig,
  runtimeOverrideMapParent,
  runtimeOverrideRowFromDraft,
  runtimeRowCoversPath,
  runtimeRowMapKeys,
  setOverrideField,
  upgradeRuntimeDraftToPartial,
} from './runtimeSettingsModel'
import {
  CREDENTIAL_CARRIER_GROUPS,
  protocolCredentialFieldPaths,
  protocolUncopyableCredentialPaths,
} from './runtime-settings/protocolCredentialLeaves'
import { browserReadHTTP, isBrowserSharedRuntimePath } from './runtime-settings/browserSharedRuntimePaths'
import { COPY_CREDENTIAL_FIELDS, copyCredentialFieldPaths, type CopyCredentialField } from './runtime-settings/copyCredentialLeaves'

/** Copies a runtime profile while removing every section the target protocol cannot execute. */
export function copyRuntimeSettingsForProtocol(
  source: ScenarioRuntimeSettingsDraft,
  protocol?: string,
): ScenarioRuntimeSettingsDraft {
  const copy = structuredClone(source)
  if (!isRuntimeFieldApplicable('browser', protocol)) copy.browser = undefined
  if (!isRuntimeFieldApplicable('browser_config', protocol)) copy.browser_config = undefined
  if (!isRuntimeFieldApplicable('browser_emulation', protocol)) {
    copy.browser_emulation = undefined
  } else if ((protocol || '').trim().toLowerCase() === 'browser') {
    // The browser adapter reads only the new-user cache rows.
    copy.browser_emulation = browserReadBrowserEmulation(copy.browser_emulation)
    if (copy.override_fields) {
      copy.override_fields = copy.override_fields.filter(path => !path.startsWith('browser_emulation.')
        || path === 'browser_emulation.cache'
        || path === 'browser_emulation.cache.new_user_each_iteration'
        || path === 'browser_emulation.cache.clear_cache_for_new_user')
    }
  }
  if (!isRuntimeFieldApplicable('http', protocol)) {
    copy.http = undefined
  } else if ((protocol || '').trim().toLowerCase() === 'browser') {
    // The browser reads only HTTP errors as warnings from the HTTP section;
    // its proxy, credentials, certificates and timeouts are config.browser's.
    copy.http = browserReadHTTP(copy.http)
    if (copy.override_fields) {
      copy.override_fields = copy.override_fields.filter(path => !path.startsWith('http.') || isBrowserSharedRuntimePath(path))
    }
  }
  if (!isRuntimeFieldApplicable('websocket', protocol)) copy.websocket = undefined
  if (!isRuntimeFieldApplicable('web_runtime', protocol)) copy.web_runtime = undefined
  if (!isRuntimeFieldApplicable('java_vuser', protocol)) copy.java_vuser = undefined
  if (copy.results?.message_detail !== undefined && !isExchangeCaptureApplicable(protocol)) {
    // Exchange capture is HTTP-family only; the universal property analytics
    // and CSV exports of the section still copy.
    const results = { ...copy.results }
    delete results.message_detail
    copy.results = Object.keys(results).length > 0 ? results : undefined
  }
  // runtimeProtocolFieldApplies: a native protocol section reaches only its own protocol.
  for (const section of RUNTIME_PROTOCOL_OVERRIDE_SECTIONS) {
    if (!isRuntimeProtocolSectionApplicable(section, protocol)) copy[section] = undefined
  }
  if ((protocol || '').trim().toLowerCase() !== 'soap') {
    copy.soap = undefined
  } else if (copy.soap?.ws_security?.username_token) {
    // Like keepTargetSOAPCredentials: a copy never carries another group's
    // WS-Security credentials (a masked value would not reconcile against the
    // target's own row). keepTargetSOAPCredentials below decides what the
    // target row lists, so the target keeps its own credentials.
    const token = { ...copy.soap.ws_security.username_token }
    delete token.username
    delete token.password
    copy.soap = { ...copy.soap, ws_security: { ...copy.soap.ws_security, username_token: token } }
  }
  return copy
}

const RUN_LOGIC_SCRIPT_ACTION_PATHS = ['run_logic.blocks', 'run_logic.action_sequence', 'run_logic.block_scheduling'] as const

/**
 * Like keepTargetRunLogicActions (handlers_scenario_runtime.go): run logic blocks,
 * action_sequence and block_scheduling name a script's own actions, so a copy
 * carrying run_logic is written as the equivalent partial row with them
 * unlisted, and the target's script supplies them (later script edits still
 * apply). A value the target's own row (prior) already set is kept, listed.
 */
function keepTargetRunLogicActions(
  copy: ScenarioRuntimeSettingsDraft | undefined,
  prior: ScenarioRuntimeSettingsDraft | undefined,
): ScenarioRuntimeSettingsDraft | undefined {
  if (!copy?.run_logic) return copy
  let partial = upgradeRuntimeDraftToPartial(copy)
  for (const path of RUN_LOGIC_SCRIPT_ACTION_PATHS) {
    const own = prior && (!isPartialRuntimeDraft(prior) || runtimeRowCoversPath(prior, path))
      ? overrideFieldValue(prior, path)
      : undefined
    const set = Array.isArray(own) ? own.length > 0 : typeof own === 'string' && own !== ''
    partial = set ? setOverrideField(partial, path, structuredClone(own)) : resetOverrideField(partial, path)
  }
  return partial
}

const SOAP_CREDENTIAL_FIELD_PATHS = [
  'soap.ws_security.username_token.username',
  'soap.ws_security.username_token.password',
] as const

/**
 * keepTargetSOAPCredentials mirrors the backend helper of the same name
 * (handlers_scenario_runtime.go). A copied row whose SOAP section carries a
 * UsernameToken keeps only the credentials the target's own prior row listed.
 * Every other credential stays inherited from the target's script or the
 * scenario root: the row is converted to a partial row whose SOAP paths leave
 * those credential leaves out, because a v1 SOAP section replaces the
 * inherited section whole and would send an empty UsernameToken.
 */
function keepTargetSOAPCredentials(
  row: ScenarioRuntimeSettingsDraft,
  prior: ScenarioRuntimeSettingsDraft | undefined,
): ScenarioRuntimeSettingsDraft {
  const token = row.soap?.ws_security?.username_token
  if (!row.soap || !token) return row
  const ownCredential = (path: string) => {
    const value = overrideFieldValue(prior, path)
    return typeof value === 'string' ? value : ''
  }
  const [usernamePath, passwordPath] = SOAP_CREDENTIAL_FIELD_PATHS
  const username = ownCredential(usernamePath)
  const password = ownCredential(passwordPath)
  const nextToken = { ...token }
  delete nextToken.username
  delete nextToken.password
  if (username) nextToken.username = username
  if (password) nextToken.password = password
  let next: ScenarioRuntimeSettingsDraft = {
    ...row,
    soap: { ...row.soap, ws_security: { ...row.soap.ws_security, username_token: nextToken } },
  }
  const inherited = [...(username ? [] : [usernamePath]), ...(password ? [] : [passwordPath])]
  if (inherited.length === 0) return next
  // upgradeRuntimeDraftToPartial lists what the v1 row applied (dropping the
  // aliases v1 shadows); each reset splits the listed SOAP section into its
  // remaining leaves, as overrideFieldPathsExcluding does.
  next = upgradeRuntimeDraftToPartial(next)
  for (const path of inherited) next = resetOverrideField(next, path)
  return next
}

/**
 * keepTargetProtocolCredentials mirrors the backend helper of the same name
 * (runtime_protocol_sections.go): a copied native protocol section never
 * carries the source's credential leaves. A credential path the target's own
 * prior row set is kept; every other one is left out of the row (which then
 * lists the section's remaining paths), so the target keeps inheriting it
 * from its script or the scenario root.
 */
function keepTargetProtocolCredentials(
  row: ScenarioRuntimeSettingsDraft,
  prior: ScenarioRuntimeSettingsDraft | undefined,
  section: RuntimeProtocolSectionKey,
  inheritedTargets: InheritedTargets,
): { row: ScenarioRuntimeSettingsDraft; withheld: string[] } {
  if (row[section] === undefined) return { row, withheld: [] }
  const paths = protocolCredentialFieldPaths(row, section)
  const kept = emptySourceCredentialKeepPaths(row, prior, section, paths, inheritedTargets)
  return { row: keepTargetCredentialPaths(row, prior, [...paths, ...kept], inheritedTargets), withheld: paths }
}

/**
 * keepTargetCopiedCredentials mirrors the backend helper of the same name
 * (runtime_apply_credentials.go) for the http, base_url, browser_config and
 * java_vuser fields: their credential leaves (a whole list when a list holds
 * one) are never copied; the target keeps its own or keeps inheriting them.
 */
function keepTargetCopiedCredentials(
  row: ScenarioRuntimeSettingsDraft,
  prior: ScenarioRuntimeSettingsDraft | undefined,
  field: CopyCredentialField,
  inheritedTargets: InheritedTargets,
): { row: ScenarioRuntimeSettingsDraft; withheld: string[] } {
  if (row[field] === undefined || row[field] === '') return { row, withheld: [] }
  const paths = copyCredentialFieldPaths(row, field)
  const prefix = COPY_CREDENTIAL_PREFIX[field]
  const kept = prefix ? emptySourceCredentialKeepPaths(row, prior, prefix, paths, inheritedTargets) : []
  return { row: keepTargetCredentialPaths(row, prior, [...paths, ...kept], inheritedTargets), withheld: paths }
}

type InheritedTargets = { script?: ScriptConfig; scenario?: ScenarioRuntimeSettingsDraft }

/** The override_fields section a copied field's carrier groups live under. */
const COPY_CREDENTIAL_PREFIX: Partial<Record<CopyCredentialField, string>> = { http: 'http', browser_config: 'browser' }

/**
 * runtimeCredentialCarrierParents: a parent holding a credential and the
 * settings that only describe it (auth type, domain, hosts; the origin it is
 * sent to) is kept whole, or leaf by leaf when the target's own row lists it so.
 */
const CREDENTIAL_CARRIER_PARENTS: Record<string, { path: string; leaves: readonly string[] }> = {
  'http.auth.username': { path: 'http.auth', leaves: ['type', 'username', 'password', 'token', 'domain', 'hosts'] },
  'browser.http_credentials.username': { path: 'browser.http_credentials', leaves: ['username', 'password', 'origin', 'send'] },
}

/** runtimeCredentialCarrierSettings: settings kept with a carrier group (a SASL login keeps its mechanism). */
const CREDENTIAL_CARRIER_SETTINGS: Record<string, readonly string[]> = {
  'kafka.sasl_username': ['kafka.sasl_mechanism'],
  'kafka.oauth.client_secret': ['kafka.sasl_mechanism'],
}

function holdsRuntimeValue(value: unknown): boolean {
  if (value === undefined || value === null || value === '' || value === false || value === 0) return false
  if (Array.isArray(value)) return value.length > 0
  if (typeof value === 'object') return Object.values(value as Record<string, unknown>).some(holdsRuntimeValue)
  return true
}

/**
 * runtimeEmptySourceCredentialKeepPaths mirrors the backend helper: a carrier
 * group the copy holds no member of is kept too (the target's own value, or
 * what it inherits), so copying the source's empty group never clears the
 * target's credential. These paths are not reported: the source had none.
 */
function emptySourceCredentialKeepPaths(
  row: ScenarioRuntimeSettingsDraft,
  prior: ScenarioRuntimeSettingsDraft | undefined,
  prefix: string,
  paths: readonly string[],
  inheritedTargets: InheritedTargets,
): string[] {
  const targetHolds = (path: string) => holdsRuntimeValue(runtimeRowCoversPath(prior, path)
    ? overrideFieldValue(prior, path)
    : effectiveRuntimeValue(path, { script: inheritedTargets.script, scenario: inheritedTargets.scenario }).value)
  const keep: string[] = []
  for (const group of CREDENTIAL_CARRIER_GROUPS) {
    if (group[0].split('.')[0] !== prefix) continue
    if (group.some(member => paths.includes(member) || holdsRuntimeValue(overrideFieldValue(row, member)))) continue
    if (!group.some(targetHolds)) continue
    let candidates: readonly string[] = [...group, ...(CREDENTIAL_CARRIER_SETTINGS[group[0]] ?? [])]
    const parent = CREDENTIAL_CARRIER_PARENTS[group[0]]
    if (parent) {
      const leaves = parent.leaves.map(leaf => `${parent.path}.${leaf}`)
      candidates = !runtimeRowCoversPath(prior, parent.path) && leaves.some(leaf => runtimeRowCoversPath(prior, leaf))
        ? leaves
        : [parent.path]
    }
    for (const path of candidates) {
      if (targetHolds(path) && !keep.includes(path)) keep.push(path)
    }
  }
  return keep
}

function keepTargetCredentialPaths(
  row: ScenarioRuntimeSettingsDraft,
  prior: ScenarioRuntimeSettingsDraft | undefined,
  paths: string[],
  inheritedTargets: InheritedTargets,
): ScenarioRuntimeSettingsDraft {
  if (paths.length === 0) return row
  let next = upgradeRuntimeDraftToPartial(row)
  const inherited: string[] = []
  for (const path of paths) {
    const own = overrideFieldValue(prior, path)
    if (own !== undefined && own !== '') {
      next = setOverrideField(next, path, own)
    } else {
      next = resetOverrideField(next, path)
      inherited.push(path)
    }
  }
  // The copy still replaces every other value of a map it now lists key by key
  // (overrideFieldPathsExcludingValue): each key the target's prior row, its
  // script or the scenario root holds there, and the copy does not, is listed
  // with no value, so it is cleared exactly as the whole-section copy clears it.
  const maps = new Set(inherited.map(runtimeOverrideMapParent).filter((map): map is string => Boolean(map)))
  for (const map of maps) {
    const copied = new Set(runtimeRowMapKeys(next, map))
    const scriptMap = effectiveRuntimeValue(map, { script: inheritedTargets.script }).value
    const targetKeys = [
      ...runtimeRowMapKeys(prior, map),
      ...(scriptMap !== null && typeof scriptMap === 'object' && !Array.isArray(scriptMap) ? Object.keys(scriptMap) : []),
      ...runtimeRowMapKeys(inheritedTargets.scenario, map),
    ]
    for (const key of new Set(targetKeys)) {
      const keyPath = `${map}.${key}`
      if (copied.has(key) || inherited.includes(keyPath)) continue
      next = setOverrideField(next, keyPath, undefined)
    }
  }
  return next
}

type MaterializedWebSettings = NonNullable<RuntimeSettingsOverride['web_runtime']>

function hasNonZeroNetworkSimulation(value: MaterializedWebSettings['network_simulation']): boolean {
  return Boolean(value && (
    value.mode ||
    value.preset ||
    (value.bandwidth_kbps ?? 0) !== 0 ||
    (value.download_kbps ?? 0) !== 0 ||
    (value.upload_kbps ?? 0) !== 0 ||
    (value.latency_ms ?? 0) !== 0 ||
    (value.jitter_ms ?? 0) !== 0 ||
    (value.packet_loss_pct ?? 0) !== 0
  ))
}

function hasNonZeroStreaming(value: MaterializedWebSettings['streaming']): boolean {
  return Boolean(value && (
    value.mode ||
    (value.buffer_size_seconds ?? 0) !== 0 ||
    (value.fixed_bitrate_kbps ?? 0) !== 0 ||
    value.bandwidth_estimation
  ))
}

function mergeMaterializedWeb(base?: MaterializedWebSettings, override?: MaterializedWebSettings): MaterializedWebSettings | undefined {
  if (!base && !override) return undefined
  const merged: MaterializedWebSettings = base ? structuredClone(base) : {}
  if (!override) return merged
  if (override.additional_attributes && Object.keys(override.additional_attributes).length > 0) {
    merged.additional_attributes = structuredClone(override.additional_attributes)
  }
  if (override.download_filters?.mode || (override.download_filters?.hosts?.length ?? 0) > 0) {
    merged.download_filters = structuredClone(override.download_filters)
  }
  if ((override.content_checks?.length ?? 0) > 0) merged.content_checks = structuredClone(override.content_checks)
  if (hasNonZeroNetworkSimulation(override.network_simulation)) {
    merged.network_simulation = structuredClone(override.network_simulation)
  }
  if (hasNonZeroStreaming(override.streaming)) merged.streaming = structuredClone(override.streaming)
  // mergeWebRuntime: a v1 data_formatting applies only when it turns auto-detect on or
  // carries a chain; a false is dropped on store and overrides nothing.
  if (override.data_formatting?.auto_detect || (override.data_formatting?.chain?.length ?? 0) > 0) {
    merged.data_formatting = structuredClone(override.data_formatting)
  }
  if ((override.source_ips?.length ?? 0) > 0) merged.source_ips = structuredClone(override.source_ips)
  if ((override.network_profiles?.length ?? 0) > 0) merged.network_profiles = structuredClone(override.network_profiles)
  return merged
}

type MaterializedJavaVuser = NonNullable<RuntimeSettingsOverride['java_vuser']>

// mergeJavaVuserLayer mirrors the Go applyJavaVuserRuntimeOverride/
// mergeJavaVuserRuntimeOverride non-empty-field-wins semantics (pkg/api/
// runtime_overrides.go): an override that only sets one field must overlay onto
// the lower layer, not wipe the script's classpath/VM params. Empty lists never
// propagate a clear (matching the backend's `len(src) > 0` guard).
function mergeJavaVuserLayer(base?: MaterializedJavaVuser, override?: MaterializedJavaVuser): MaterializedJavaVuser | undefined {
  if (!base && !override) return undefined
  const merged: MaterializedJavaVuser = base ? structuredClone(base) : {}
  if (!override) return merged
  if (override.jdk_selection) merged.jdk_selection = override.jdk_selection
  if (override.jdk_home) merged.jdk_home = override.jdk_home
  if (override.additional_vm_parameters && override.additional_vm_parameters.length > 0) {
    merged.additional_vm_parameters = structuredClone(override.additional_vm_parameters)
  }
  if (override.classpath && override.classpath.length > 0) {
    merged.classpath = structuredClone(override.classpath)
  }
  if (override.use_xbootclasspath !== undefined) merged.use_xbootclasspath = override.use_xbootclasspath
  if (override.dedicated_class_loader !== undefined) merged.dedicated_class_loader = override.dedicated_class_loader
  if (override.skip_parameter_evaluation !== undefined) merged.skip_parameter_evaluation = override.skip_parameter_evaluation
  // Mirrors applyJavaVuserRuntimeOverride: choosing dedicated also drops the
  // per-JVM count, which applies only to shared JVMs and thread mode.
  if (override.jvm_sharing) {
    merged.jvm_sharing = override.jvm_sharing
    if (override.jvm_sharing === 'dedicated') delete merged.vusers_per_jvm
  }
  if (override.vusers_per_jvm) merged.vusers_per_jvm = override.vusers_per_jvm
  if (override.startup_timeout_ms) merged.startup_timeout_ms = override.startup_timeout_ms
  if (override.action_timeout_ms) merged.action_timeout_ms = override.action_timeout_ms
  if (override.param_left_brace) merged.param_left_brace = override.param_left_brace
  if (override.param_right_brace) merged.param_right_brace = override.param_right_brace
  return merged
}

function overlayBrowserLegacy(
  base: NonNullable<RuntimeSettingsOverride['browser_config']>,
  legacy: NonNullable<RuntimeSettingsOverride['browser']>,
) {
  const merged = structuredClone(base)
  if (legacy.headless !== undefined) merged.headless = legacy.headless
  if (legacy.device_profile) merged.device_profile = legacy.device_profile
  if (legacy.touch_mode !== undefined) merged.touch_mode = legacy.touch_mode
  if (legacy.orientation) merged.orientation = legacy.orientation
  return merged
}

function setNested(target: Record<string, unknown>, segments: string[], value: unknown) {
  let current = target
  for (const segment of segments.slice(0, -1)) {
    const child = current[segment]
    // applyConfigOverrideField: a listed leaf with no value under a block no
    // layer has (no Kafka OAuth, no JMS TLS) copies that absence instead of
    // allocating an empty block that validation would read as configured.
    if (value === undefined && (child === undefined || child === null)) return
    if (child === null || typeof child !== 'object' || Array.isArray(child)) current[segment] = {}
    current = current[segment] as Record<string, unknown>
  }
  const leaf = segments[segments.length - 1]
  if (value === undefined) delete current[leaf]
  else current[leaf] = structuredClone(value)
}

function applyTransactionSLAPartialPath(
  next: PartialRuntimeSettingsOverride,
  path: string,
  value: unknown,
): void {
  if (path === 'transaction_sla') {
    if (value && typeof value === 'object' && !Array.isArray(value)) {
      next.transaction_sla = structuredClone(value as TransactionSLAConfig)
    } else {
      delete next.transaction_sla
    }
    return
  }
  if (path === 'transaction_sla.default_threshold_ms') {
    if (typeof value === 'number') {
      next.transaction_sla = { ...next.transaction_sla, default_threshold_ms: value }
    } else if (next.transaction_sla) {
      const updated = { ...next.transaction_sla }
      delete updated.default_threshold_ms
      next.transaction_sla = Object.keys(updated).length > 0 ? updated : undefined
    }
    return
  }
  if (path === 'transaction_sla.default_required_met_pct') {
    if (typeof value === 'number') {
      next.transaction_sla = { ...next.transaction_sla, default_required_met_pct: value }
    } else if (next.transaction_sla) {
      const updated = { ...next.transaction_sla }
      delete updated.default_required_met_pct
      next.transaction_sla = Object.keys(updated).length > 0 ? updated : undefined
    }
    return
  }
  if (path === 'transaction_sla.transactions') {
    if (value && typeof value === 'object' && !Array.isArray(value)) {
      next.transaction_sla = {
        ...next.transaction_sla,
        transactions: structuredClone(value as Record<string, TransactionSLATarget>),
      }
    } else if (next.transaction_sla) {
      const updated = { ...next.transaction_sla }
      delete updated.transactions
      next.transaction_sla = Object.keys(updated).length > 0 ? updated : undefined
    }
    return
  }
  if (path.startsWith('transaction_sla.transactions.')) {
    const rawName = path.slice('transaction_sla.transactions.'.length).trim()
    if (!rawName || !value || typeof value !== 'object' || Array.isArray(value)) {
      // Listed path with no value clears this row's override so lower layers win.
      return
    }
    const srcEntry = value as TransactionSLATarget
    const existingMap = { ...(next.transaction_sla?.transactions ?? {}) }
    const existingKey = Object.keys(existingMap).find(k => k.trim().toLowerCase() === rawName.toLowerCase())
    const targetKey = existingKey ?? rawName
    const priorEntry = existingKey ? existingMap[existingKey] : undefined
    const merged: TransactionSLATarget = {}
    if (srcEntry.disabled) merged.disabled = true
    const threshold = srcEntry.threshold_ms ?? priorEntry?.threshold_ms
    const pct = srcEntry.required_met_pct ?? priorEntry?.required_met_pct
    if (threshold !== undefined) merged.threshold_ms = threshold
    if (pct !== undefined) merged.required_met_pct = pct
    existingMap[targetKey] = merged
    next.transaction_sla = { ...next.transaction_sla, transactions: existingMap }
  }
}

/**
 * Lay a partial (override_fields) layer over the accumulated profile: only the
 * paths it lists replace what lower layers supplied, mirroring
 * applyRuntimeOverridesPartial. A listed path with no value overrides to empty.
 */
function applyPartialRuntimeLayer(base: RuntimeSettingsOverride, layer: PartialRuntimeSettingsOverride): RuntimeSettingsOverride {
  const next = structuredClone(base) as PartialRuntimeSettingsOverride
  // The layer is read once: a per-path overrideFieldValue rebuilds its partial
  // state (a clone of every section) for each of the paths it lists.
  const reader = prepareRuntimeOverrideReader(layer)
  const fields = reader.fields
  // Fold the compact aliases a lower layer carries into their sections, so a
  // listed leaf lands where it executes (the section wins in v1 layers).
  const foldAliases = (section: string) => {
    if (section === 'run_logic' && (next.iterations !== undefined || next.auto_transactions)) {
      next.run_logic = {
        ...(next.iterations !== undefined ? { iterations: next.iterations } : {}),
        ...(next.auto_transactions ? { auto_transactions: next.auto_transactions } : {}),
        ...next.run_logic,
      }
      next.iterations = undefined
      next.auto_transactions = undefined
    }
    if (section === 'log' && next.log_level) {
      next.log = { level: next.log_level, ...next.log }
      next.log_level = undefined
    }
    if (section === 'browser' && next.browser) {
      next.browser_config = next.browser_config ? overlayBrowserLegacy(next.browser_config, next.browser) : { ...next.browser }
      next.browser = undefined
    }
  }
  for (const path of fields) {
    const value = reader.value(path)
    if (path === 'env') {
      // A listed env with no keys drops the lower layers' env (mergeRuntimeSettingsPartial
      // sets merged.Env to nil for it); otherwise the keys merge over them.
      if (value && Object.keys(value as object).length > 0) next.env = { ...next.env, ...(value as Record<string, string>) }
      else next.env = undefined
      continue
    }
    if (path.startsWith('env.')) {
      const key = path.slice('env.'.length)
      const env = { ...next.env }
      if (value === undefined) delete env[key]
      else env[key] = value as string
      next.env = env
      continue
    }
    if (path === 'redaction_rules') {
      next.redaction_rules = structuredClone(value as RuntimeSettingsOverride['redaction_rules'])
      continue
    }
    if (path === 'java_vuser') {
      // A listed java_vuser with no value resets the JVM settings to zero
      // (applyJavaVuserOverrideField); a value overlays field by field.
      next.java_vuser = value === undefined ? {} : mergeJavaVuserLayer(next.java_vuser, value as MaterializedJavaVuser) ?? next.java_vuser
      continue
    }
    if (path.startsWith('java_vuser.')) {
      const field = path.slice('java_vuser.'.length) as keyof MaterializedJavaVuser
      const java: Record<string, unknown> = { ...next.java_vuser }
      if (value === undefined) delete java[field]
      else java[field] = structuredClone(value)
      if (field === 'jvm_sharing' && value !== 'shared' && value !== 'threads') delete java.vusers_per_jvm
      next.java_vuser = java as MaterializedJavaVuser
      continue
    }
    if (path === 'transaction_sla' || path.startsWith('transaction_sla.')) {
      applyTransactionSLAPartialPath(next, path, value)
      continue
    }
    const section = path.split('.')[0]
    foldAliases(section)
    if (section === 'base_url') {
      next.base_url = value as string | undefined
      continue
    }
    if ((section === 'pacing' || section === 'think_time' || section === 'error_handling') && next[section] === null) {
      next[section] = undefined
    }
    const segments = runtimeOverridePathWireSegments(path)
    if (segments) setNested(next as Record<string, unknown>, segments, value)
  }
  return next
}

/** Mirror mergeRuntimeSettings/applyRuntimeOverrides section precedence. */
function applyEffectiveRuntimeLayer(base: RuntimeSettingsOverride, layer: RuntimeSettingsOverride): RuntimeSettingsOverride {
  if (isPartialRuntimeDraft(layer as PartialRuntimeSettingsOverride)) {
    return applyPartialRuntimeLayer(base, layer as PartialRuntimeSettingsOverride)
  }
  const next = structuredClone(base)

  if (layer.run_logic) {
    next.run_logic = structuredClone(layer.run_logic)
    next.iterations = undefined
    next.auto_transactions = undefined
  } else {
    if (layer.iterations !== undefined) {
      if (next.run_logic) {
        next.run_logic = { ...next.run_logic, iterations: layer.iterations }
        next.iterations = undefined
      } else {
        next.iterations = layer.iterations
      }
    }
    if (layer.auto_transactions) {
      if (next.run_logic) {
        next.run_logic = { ...next.run_logic, auto_transactions: layer.auto_transactions }
        next.auto_transactions = undefined
      } else {
        next.auto_transactions = layer.auto_transactions
      }
    }
  }
  if (layer.pacing) next.pacing = structuredClone(layer.pacing)
  if (layer.think_time) next.think_time = structuredClone(layer.think_time)
  if (layer.error_handling) next.error_handling = structuredClone(layer.error_handling)
  if (layer.transaction_sla) next.transaction_sla = structuredClone(layer.transaction_sla)
  if (layer.results) next.results = structuredClone(layer.results)
  if (layer.websocket) next.websocket = structuredClone(layer.websocket)
  if (layer.http) next.http = structuredClone(layer.http)
  const soap = (layer as PartialRuntimeSettingsOverride).soap
  if (soap) (next as PartialRuntimeSettingsOverride).soap = structuredClone(soap)
  // Whole-section replace, mirroring the Go controller's browser_emulation merge.
  if (layer.browser_emulation) next.browser_emulation = structuredClone(layer.browser_emulation)
  if (layer.web_runtime) next.web_runtime = mergeMaterializedWeb(next.web_runtime, layer.web_runtime)
  if (layer.java_vuser) next.java_vuser = mergeJavaVuserLayer(next.java_vuser, layer.java_vuser)
  // applyRuntimeProtocolSections: each native protocol section a v1 layer carries replaces the lower one whole.
  for (const section of RUNTIME_PROTOCOL_OVERRIDE_SECTIONS) {
    const value = (layer as PartialRuntimeSettingsOverride)[section]
    if (value !== undefined && value !== null) Object.assign(next, { [section]: structuredClone(value) })
  }

  if (layer.browser_config) {
    next.browser_config = structuredClone(layer.browser_config)
    next.browser = undefined
  } else if (layer.browser) {
    if (next.browser_config) {
      next.browser_config = overlayBrowserLegacy(next.browser_config, layer.browser)
      next.browser = undefined
    } else {
      next.browser = { ...next.browser, ...structuredClone(layer.browser) }
    }
  }

  if (layer.log) {
    next.log = structuredClone(layer.log)
    next.log_level = undefined
  } else if (layer.log_level) {
    if (next.log) {
      next.log = { ...next.log, level: layer.log_level }
      next.log_level = undefined
    } else {
      next.log_level = layer.log_level
    }
  }
  if (layer.base_url) next.base_url = layer.base_url
  if (layer.env && Object.keys(layer.env).length > 0) next.env = { ...next.env, ...layer.env }
  if (layer.redaction_rules && layer.redaction_rules.length > 0) next.redaction_rules = structuredClone(layer.redaction_rules)
  return next
}

/** Resolve engine → source script → scenario → source group into one portable profile. */
export function materializeRuntimeSettingsForApply(
  engineDefaults?: ScriptConfig,
  sourceScriptConfig?: ScriptConfig,
  scenarioDraft?: ScenarioRuntimeSettingsDraft,
  sourceDraft?: ScenarioRuntimeSettingsDraft,
  sourceIterations?: number,
): ScenarioRuntimeSettingsDraft | undefined {
  const layers = [
    runtimeOverrideFromScriptConfig(engineDefaults),
    runtimeOverrideFromScriptConfig(sourceScriptConfig),
    // The rows the drafts are stored as, so a v1 section applied whole (an untyped
    // pacing, `{}` error_handling) pins its zero value here exactly as it does in
    // partialRuntimeState and at run time.
    runtimeOverrideRowFromDraft(scenarioDraft) as RuntimeSettingsOverride | undefined,
    runtimeOverrideRowFromDraft(sourceDraft) as RuntimeSettingsOverride | undefined,
    // The compact group field is applied after merged runtime settings by the
    // controller. Keep it as the final layer here so Apply to groups copies the
    // source group's true effective iteration value.
    sourceIterations === undefined ? undefined : { iterations: sourceIterations },
  ].filter((layer): layer is RuntimeSettingsOverride => Boolean(layer))

  const materialized = layers.reduce(applyEffectiveRuntimeLayer, {} as RuntimeSettingsOverride)
  const draft = runtimeDraftFromOverride(materialized)
  return draft && !isRuntimeDraftEmpty(draft) ? draft : undefined
}

interface RuntimeApplyGroup {
  script_id: string
  iterations?: number
  runtimeSettings?: ScenarioRuntimeSettingsDraft
}

type RuntimeApplyResult<T extends RuntimeApplyGroup> = Omit<T, 'runtimeSettings'> & RuntimeApplyGroup

function findScriptById(scripts: StoredScript[], scriptId?: string) {
  if (!scriptId) return undefined
  return scripts.find(script => script.id === scriptId)
}

/** What Apply to groups did not copy, so the apply panel can say why. */
export interface RuntimeApplyReport {
  /** Targets left unchanged: the source runs with SOAP WS-Security credentials,
   * the target has none of its own, and credentials are never copied. */
  missingSOAPCredentialTargets: number[]
  /** Targets left unchanged because a copied protocol section keeps a
   * credential inside a list (a Kafka broker with userinfo): leaving it out
   * would drop the whole list, and credentials are never copied. */
  uncopyableCredentialTargets?: Array<{ target: number; paths: string[] }>
  /** Targets whose protocol records no exchanges: the source's exchange
   * capture (results.message_detail) was not copied and they keep their own. */
  exchangeCaptureNotCopiedTargets?: number[]
  /** Applied targets and the credential fields the copy left out: each keeps
   * its own value or keeps inheriting it (ApplyRuntimeToGroupsResponse
   * withheld_credentials). */
  withheldCredentialTargets?: Array<{ target: number; paths: string[] }>
  /** Targets the copy was written to. */
  appliedTargets?: number[]
}

function hasSOAPCredentials(settings?: ScenarioRuntimeSettingsDraft): boolean {
  const token = settings?.soap?.ws_security?.username_token
  return Boolean(token && (token.username || token.password))
}

/**
 * applyEffectiveRuntimeSettingsToGroupsWithReport copies the source group's
 * effective runtime to each target, mirroring the backend applyRuntimeToGroups
 * (handlers_scenario_runtime.go): when the source runs with a SOAP UsernameToken
 * and a target would end up with no credentials of its own (row, script or
 * scenario root), that target is left unchanged and reported instead of being
 * written with an empty UsernameToken that fails auth at run time.
 */
export function applyEffectiveRuntimeSettingsToGroupsWithReport<T extends RuntimeApplyGroup>(
  groups: T[],
  scripts: StoredScript[],
  engineDefaults: ScriptConfig | undefined,
  scenarioDraft: ScenarioRuntimeSettingsDraft | undefined,
  sourceIndex: number,
  targetIndexes: number[],
): { groups: RuntimeApplyResult<T>[]; report: RuntimeApplyReport } {
  const report: RuntimeApplyReport = { missingSOAPCredentialTargets: [], uncopyableCredentialTargets: [], exchangeCaptureNotCopiedTargets: [], withheldCredentialTargets: [], appliedTargets: [] }
  const sourceGroup = groups[sourceIndex]
  if (!sourceGroup) return { groups, report }
  const sourceScriptConfig = findScriptById(scripts, sourceGroup.script_id)?.script?.config
  const effectiveSource = materializeRuntimeSettingsForApply(
    engineDefaults,
    sourceScriptConfig,
    scenarioDraft,
    sourceGroup.runtimeSettings,
    sourceGroup.iterations,
  )
  const sourceHasSOAPCredentials = hasSOAPCredentials(effectiveSource)
  // The base URL names a script's host, so the source script's (or the scenario's, which
  // every group inherits anyway) is not pinned onto a target: only a base URL the source
  // group row overrides itself is copied; otherwise the target keeps its own.
  const sourceRowBaseURL = (runtimeOverrideRowFromDraft(sourceGroup.runtimeSettings) as RuntimeSettingsOverride | undefined)?.base_url || undefined

  const next = groups.map<RuntimeApplyResult<T>>((group, groupIndex) => {
    // A group is never its own target: copying onto itself would pin its inherited values.
    if (groupIndex === sourceIndex || !targetIndexes.includes(groupIndex)) return group
    const targetRowBaseURL = (runtimeOverrideRowFromDraft(group.runtimeSettings) as RuntimeSettingsOverride | undefined)?.base_url || undefined
    const appliedBaseURL = sourceRowBaseURL ?? targetRowBaseURL
    const targetScript = findScriptById(scripts, group.script_id)
    const protocol = targetScript?.protocol
    const targetEnv = group.runtimeSettings?.env
    const targetRedactionRules = group.runtimeSettings?.redaction_rules
    const copiedProfile = effectiveSource ? copyRuntimeSettingsForProtocol(effectiveSource, protocol) : undefined
    const copied = copiedProfile ? { ...copiedProfile, base_url: appliedBaseURL } : undefined
    const protectedTargetFields = targetEnv !== undefined || targetRedactionRules !== undefined
      ? {
          log_level: '',
          auto_transactions: '',
          env: targetEnv === undefined ? undefined : structuredClone(targetEnv),
          redaction_rules: targetRedactionRules === undefined ? undefined : structuredClone(targetRedactionRules),
        }
      : undefined
    const ownExchangeCapture = !isExchangeCaptureApplicable(protocol) ? group.runtimeSettings?.results?.message_detail : undefined
    const copiedWithOwnCapture = copied && ownExchangeCapture !== undefined
      ? { ...copied, results: { ...copied.results, message_detail: structuredClone(ownExchangeCapture) } }
      : copied
    let runtimeSettings: ScenarioRuntimeSettingsDraft | undefined = copiedWithOwnCapture
      ? keepTargetSOAPCredentials(
          { ...copiedWithOwnCapture, env: protectedTargetFields?.env, redaction_rules: protectedTargetFields?.redaction_rules },
          group.runtimeSettings,
        )
      : protectedTargetFields
    // A partial target lists its env keys (and redaction rules) as paths, an env.KEY with no
    // value removing a lower layer's key. Re-protecting them as plain v1 values would merge the
    // removed key back in, so the copy is upgraded and the target's own paths re-applied.
    const targetEnvPaths = isPartialRuntimeDraft(group.runtimeSettings)
      ? runtimeOverrideFieldPaths(group.runtimeSettings).filter(path => path === 'env' || path.startsWith('env.') || path === 'redaction_rules')
      : []
    const withheld: string[] = []
    if (copied?.soap?.ws_security?.username_token) {
      const token = effectiveSource?.soap?.ws_security?.username_token
      if (token?.username) withheld.push(SOAP_CREDENTIAL_FIELD_PATHS[0])
      if (token?.password) withheld.push(SOAP_CREDENTIAL_FIELD_PATHS[1])
    }
    if (runtimeSettings) {
      const blocked = RUNTIME_PROTOCOL_OVERRIDE_SECTIONS.flatMap(section => protocolUncopyableCredentialPaths(runtimeSettings, section))
      if (blocked.length > 0) {
        report.uncopyableCredentialTargets?.push({ target: groupIndex, paths: blocked })
        return group
      }
      const inheritedTargets = { script: targetScript?.script?.config, scenario: scenarioDraft }
      for (const field of COPY_CREDENTIAL_FIELDS) {
        const kept = keepTargetCopiedCredentials(runtimeSettings, group.runtimeSettings, field, inheritedTargets)
        runtimeSettings = kept.row
        withheld.push(...kept.withheld)
      }
      for (const section of RUNTIME_PROTOCOL_OVERRIDE_SECTIONS) {
        const kept = keepTargetProtocolCredentials(runtimeSettings, group.runtimeSettings, section, inheritedTargets)
        runtimeSettings = kept.row
        withheld.push(...kept.withheld)
      }
    }
    if (targetEnvPaths.length > 0) {
      let partial = upgradeRuntimeDraftToPartial(runtimeSettings ? { ...runtimeSettings, env: undefined, redaction_rules: undefined } : undefined)
      partial = resetOverrideField(resetOverrideField(partial, 'env'), 'redaction_rules')
      for (const path of targetEnvPaths) partial = setOverrideField(partial, path, overrideFieldValue(group.runtimeSettings, path))
      runtimeSettings = partial
    }
    if (sourceHasSOAPCredentials && copied?.soap) {
      const targetEffective = materializeRuntimeSettingsForApply(
        engineDefaults,
        targetScript?.script?.config,
        scenarioDraft,
        runtimeSettings,
      )
      if (!hasSOAPCredentials(targetEffective)) {
        report.missingSOAPCredentialTargets.push(groupIndex)
        return group
      }
    }
    if (effectiveSource?.results?.message_detail !== undefined && !isExchangeCaptureApplicable(protocol)) {
      report.exchangeCaptureNotCopiedTargets?.push(groupIndex)
    }
    runtimeSettings = keepTargetRunLogicActions(runtimeSettings, group.runtimeSettings)
    report.appliedTargets?.push(groupIndex)
    if (withheld.length > 0) report.withheldCredentialTargets?.push({ target: groupIndex, paths: withheld })
    return {
      ...group,
      // The copied runtime profile now owns the effective iteration value.
      // Clear the compact target field so serialization cannot emit two
      // conflicting representations.
      iterations: undefined,
      runtimeSettings,
    }
  })
  return { groups: next, report }
}

