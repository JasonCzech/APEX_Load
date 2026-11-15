import PropertyAnalyticsFields from './PropertyAnalyticsFields'
import { MessageDetailFields } from './MessageDetailFields'
import { HTTPReplayPolicyFields } from './HTTPReplayPolicyFields'
import ThinkTimePercentageInputs from './ThinkTimePercentageInputs'
import TabList from './ux/TabList'
import { handleTabKey } from './tabKeyboard'
import { useEffect, useId, useMemo, useRef, useState, type ReactNode } from 'react'

import { type RuntimeSettingsOverride, type ScenarioRuntimeSettingsDraft } from '../types'
import { type PacingRateStage as ScriptPacingRateStage, type QuotaPacingConfig, type ScriptActionDefinition, type ScriptConfig } from '../types/scripts'
import { inheritedPlaceholder as inh } from './runtimeFieldParsers'
import {
  EMPTY_RUNTIME_DRAFT,
  HTTP_VERSION_OPTIONS,
  formatHTTPVersion,
  applyRuntimeOverrideDiff,
  applyRuntimeOverrideEdit,
  isBaseURLApplicable,
  isPartialRuntimeDraft,
  isRuntimeProtocolSectionApplicable,
  RUNTIME_PROTOCOL_OVERRIDE_SECTIONS,
  isRuntimeDraftEmpty,
  isBrowserEmulationTabApplicable,
  isExchangeCaptureApplicable,
  isRuntimeFieldApplicable,
  overlayRuntimeOverrideSection,
  overrideFromRuntimeDraft,
  prepareEffectiveRuntimeFieldFormatter,
  prepareRuntimeLayer,
  prepareRuntimeOverrideReader,
  prepareRuntimeRows,
  resetOverrideField,
  resolveRuntimeRowsValue,
  effectiveRuntimeValue,
  runtimeOverrideFieldPaths,
  runtimeDraftFromOverride,
  runtimeOverrideFromScriptConfig,
  runtimeOverrideRowFromDraft,
  runtimeProtocolFamily,
  scriptUsesWebSocketSteps,
  RUNTIME_FIELD_SOURCE_LABEL,
  effectiveRuntimeSection,
  runtimeSectionSource,
  setOverrideField,
  type RuntimeFieldKey,
  type RuntimeFieldSource,
} from './runtimeSettingsModel'
import { materializeRuntimeSettingsForApply, type RuntimeApplyReport } from './runtimeSettingsApply'
import { HTTP3ExecutionNote } from './HTTP3ExecutionNote'
import { HTTPQUICSettingsFields } from './HTTPQUICSettingsFields'
import { http3PolicyIssues, quicPanelDisabledReason } from './httpQUICModel'
import { useBrowserEmulationCatalog } from '../hooks/useBrowserEmulationCatalog'
import WebHttpTab from './runtimeTabs/WebHttpTab'
import { JavaEnvSettingsFields, type JavaEnvSettingsValue } from './JavaEnvSettingsFields'
import { type RuntimeJavaVuserSettings } from '../types'
import {
  canonicalThinkTimeType,
  normalizeThinkTimeMultiplier,
  thinkTimeConfigForType,
  thinkTimeUsesBounds,
  thinkTimeUsesMean,
  thinkTimeUsesStdDeviation,
} from './thinkTimeConfig'
import ThinkTimeMultiplierInput from './ThinkTimeMultiplierInput'
import { formatMillisecondsAsSecondsValue } from './runtimeTiming'
import SecondsFromMillisecondsInput from './SecondsFromMillisecondsInput'
import HttpRequestDefaultsEditor, {
  SocketCompatibilityPanel,
} from './HttpRequestDefaultsEditor'
import {
  countHTTPDefaultHeaders,
  countHTTPDefaultHeaderErrors,
  countPinnedCookies,
  countPinnedCookieErrors,
  formatHTTPSettingsSummary,
} from './httpRequestDefaultsModel'
import AuthHostsField from './AuthHostsField'
import SoapOverrideTab from './runtimeTabs/SoapOverrideTab'
import { renderProtocolOverrideFields } from './runtimeTabs/ProtocolOverrideTab'
import { PROTOCOL_OVERRIDE_TAB_LABELS } from './runtime-settings/protocolOverrideFieldSpecs'
import { runtimeConfigField } from '../types/generated/runtimeConfigCatalog'
import { type RuntimeProtocolSectionKey } from '../types/runtimeSettings'
import { canonicalPacingType, canonicalWorkloadModel } from './runtimeWorkspaceModel'
import { baseUrlFieldLabel, formatScriptProtocolLabel, scriptHasLLMActions, type HTTPTransportTabId, type RuntimeSettingsSectionId } from './scriptEditorRuntimeSettingsModel'
import { CanonicalRuntimeGroupRail } from './runtime-settings/CanonicalRuntimeGroupRail'
import { focusRuntimeSettingControl, scrollToCanonicalGroupBlock } from './runtime-settings/focusRuntimeSettingControl'
import {
  catalogFieldsForProtocol,
  getCanonicalGroupDestinationForPaths,
  getCanonicalGroupForSection,
  getRuntimeFieldLocation,
  getTlsMaxVersionHttp3Warning,
  isHttpLikeRuntimeProtocol,
  isSharedRuntimePanel,
  normalizeRuntimeProtocol,
  type CanonicalCatalogFieldRef,
  type CanonicalRuntimeGroupId,
  type RuntimeValueProvenance,
} from './runtime-settings/canonicalRuntimeTaxonomy'
import { describeEffectiveRuntimeSection } from './runtime-settings/effectiveRuntimeSummaryModel'
import {
  MaskedTextOverrideInput,
  RuntimeOverrideField,
  RuntimeOverridePanelList,
  SecretOverrideInput,
  TriStateOverrideSelect,
} from './runtime-settings/ScenarioOverrideFields'
import { provenanceLabel } from './runtime-settings/scenarioOverrideValues'
import { RUN_EVIDENCE_REDACTION_LABEL, RUN_EVIDENCE_REDACTION_NOTE } from './runEvidenceRedactionCopy'
import {
  ARRIVAL_PROCESS_OPTIONS,
  AUTH_TYPE_OPTIONS,
  LOG_LEVEL_OPTIONS,
  LOG_MAX_RESPONSE_BYTES,
  MAX_ARRIVAL_BURSTINESS,
  MAX_HTTP_CONNS_PER_HOST,
  MAX_HTTP_REDIRECTS,
  MAX_HTTP_TIMEOUT_MS,
  PACING_TYPE_OPTIONS,
  PROXY_MODE_OPTIONS,
  RETRY_BACKOFF_OPTIONS,
  RETRY_ON_OPTIONS,
  TERMINATION_MODE_OPTIONS,
  THINK_TIME_DISTRIBUTION_OPTIONS,
  THINK_TIME_TYPE_OPTIONS,
  TLS_VERSION_OPTIONS,
} from './runtime-settings/scenarioOverrideOptions'
import { editorRuntimeFieldLabel as catalogLabel } from './runtime-settings/effectiveRuntimeSummaryModel'

export interface RuntimeEditorGroup {
  name: string
  scriptId: string
  protocol?: string
  /** The group's script DSL config, used to resolve actual script-default values. */
  scriptConfig?: ScriptConfig
  /** Script requests (init, actions and teardown) used by the effective-header precedence
   *  inspector and to gate the LLM quota editor. Unset means unknown: the quota editor is offered. */
  scriptActions?: ScriptActionDefinition[]
  /** VM-parameter tokens captured from an imported LoadRunner Java script, offered as a picker. */
  importedJavaVMParameters?: string[]
}

export interface RuntimeSettingsGroupEditorProps {
  /** Identity of the surrounding project/scenario resource. */
  draftScope?: string
  groups: RuntimeEditorGroup[]
  focusedIndex: number
  onFocusChange: (index: number) => void
  /** Scenario-wide defaults (the baseline every group inherits). */
  scenarioDefault?: RuntimeSettingsOverride
  /** Engine config defaults (from GET /api/v1/dsl/config-defaults) — the lowest
   *  inherited layer, so the effective value is shown even for unset fields. */
  engineDefaults?: ScriptConfig
  /** Per-group overrides, aligned to `groups`. */
  overrides: Array<ScenarioRuntimeSettingsDraft | undefined>
  onChange: (index: number, next: ScenarioRuntimeSettingsDraft | undefined) => void
  /** May return what it did not copy, which the apply panel then reports. */
  onApplyToGroups: (sourceIndex: number, targetIndexes: number[]) => void | RuntimeApplyReport
  /** Overrides the panel heading (single-target mounts such as the scenario root). */
  title?: string
  description?: string
  /** Hides the Apply-to-groups panel — for mounts that edit one settings object. */
  hideApplyPanel?: boolean
  hideGroupSelector?: boolean
  /** Badge label for the layer this mount edits (e.g. "Test override", "Run override"). */
  overrideLabel?: string
  /** Badge label for the `scenarioDefault` row (e.g. "Test override" when the
   *  Command Center passes the test's runtime settings there). */
  scenarioDefaultLabel?: string
  /** Badge label for values no override row sets. A mount that stands for many
   *  groups with no single script (test- or scenario-wide) defaults to
   *  "Script or engine default", since each group's script still applies. */
  inheritedDefaultLabel?: string
  /** Section applicability protocols. A scenario- or test-wide mount passes every
   *  member protocol so a section applicable to at least one group stays editable;
   *  unset falls back to the focus group's own protocol. */
  applicableProtocols?: readonly string[]
  /** Scenario- or test-wide mounts: whether any member group runs LLM actions,
   *  which gates the LLM quota editor. Unset offers the editor. */
  scopeUsesLLMActions?: boolean
  /** Scenario- or test-wide mounts: whether any member HTTP group runs ws_*
   *  steps, which gates the WebSocket section. Unset offers the section. */
  scopeUsesWebSocketSteps?: boolean
  /** Server refusals keyed by override path, each shown beside its field. */
  fieldErrors?: Readonly<Record<string, string>>
  /** The tab (and HTTP Transport sub-tab) the editor opens on; Summary when unset or not shown for the group. */
  initialTab?: RuntimeTabId
  initialHttpSubTab?: HttpSubTabId
}

// A summary row that stands for one setting carries that setting's catalog
// label; a row for a section names the section.
const FIELD_LABELS: Record<RuntimeFieldKey, string> = {
  results: 'Diagnostics',
  iterations: catalogLabel('run_logic.iterations'),
  pacing: 'Pacing',
  think_time: 'Think time',
  browser: 'Browser device',
  log_level: catalogLabel('log.level'),
  auto_transactions: catalogLabel('run_logic.auto_transactions'),
  error_handling: 'Error handling',
  log: 'Logging',
  run_logic: 'Run logic',
  http: 'HTTP transport',
  websocket: 'WebSocket',
  web_runtime: 'Web runtime',
  browser_config: 'Browser config',
  browser_emulation: 'Browser emulation',
  java_vuser: 'Java VUser',
}

const SUMMARY_FIELDS: RuntimeFieldKey[] = [
  'results',
  'iterations',
  'pacing',
  'think_time',
  'log_level',
  'auto_transactions',
  'error_handling',
  'browser',
  'log',
  'run_logic',
  'http',
  'websocket',
  'web_runtime',
  'browser_config',
  'browser_emulation',
  'java_vuser',
]

/** Override roots a reset-all leaves alone: hosts edit or protect them apart from these tabs. */
const RESET_ALL_KEPT_ROOTS = ['env', 'redaction_rules'] as const

/**
 * The horizontal tabs shown below the Focus-group dropdown. Tab 1 (Summary) is the
 * effective-value table; the rest mirror the Script Editor's Runtime Settings tabs.
 * `summary` plus the universal sections always show; `http_transport`/`web_http` are
 * gated by protocol applicability and hidden when not applicable.
 */
export type RuntimeTabId =
  | 'summary'
  | 'target'
  | 'think_time'
  | 'pacing'
  | 'run_logic'
  | 'error_handling'
  | 'http_transport'
  | 'browser_emulation'
  | 'web_http'
  | 'soap'
  | 'java_env'
  | 'websocket'
  | RuntimeProtocolSectionKey

/** Nested sub-tabs within the HTTP Transport tab (mirrors the Script Editor). */
export type HttpSubTabId = 'request_defaults' | 'session_cache' | 'timeouts' | 'connection' | 'tls' | 'proxy' | 'authentication' | 'browser_emulation'

const HTTP_SUBTAB_TRANSPORT: Record<HttpSubTabId, HTTPTransportTabId> = {
  request_defaults: 'request_defaults',
  session_cache: 'session_cache',
  timeouts: 'timeouts',
  connection: 'connection',
  tls: 'tls',
  proxy: 'proxy',
  authentication: 'authentication',
  browser_emulation: 'browser',
}

function httpSubTabForTransport(tab?: HTTPTransportTabId): HttpSubTabId {
  return (Object.keys(HTTP_SUBTAB_TRANSPORT) as HttpSubTabId[]).find(id => HTTP_SUBTAB_TRANSPORT[id] === tab) ?? 'request_defaults'
}

type HTTPSettings = NonNullable<ScenarioRuntimeSettingsDraft['http']>
type BrowserSettings = NonNullable<ScenarioRuntimeSettingsDraft['browser_config']>
type BrowserEmulationSettings = NonNullable<ScenarioRuntimeSettingsDraft['browser_emulation']>
type ErrorHandlingSettings = NonNullable<RuntimeSettingsOverride['error_handling']>
type LogSettings = NonNullable<RuntimeSettingsOverride['log']>
type RunLogicSettings = NonNullable<RuntimeSettingsOverride['run_logic']>
type ThinkTimeSettings = NonNullable<RuntimeSettingsOverride['think_time']>
type PacingSettings = NonNullable<RuntimeSettingsOverride['pacing']>
type SOAPSettings = NonNullable<ScenarioRuntimeSettingsDraft['soap']>

/** Pacing fields the open-workload scheduler and LLM quota read (pkg/dsl PacingConfig). */
type PacingRateStage = ScriptPacingRateStage
type PacingQuota = QuotaPacingConfig
type ExtendedPacing = Partial<PacingSettings> & {
  arrival_process?: string
  burstiness?: number
  seed?: number
  rate_stages?: PacingRateStage[]
  quota?: PacingQuota
}

/**
 * The leaves that belong to the pacing type, which Pacing: Inherit returns to
 * inherited. The LLM quota and open-workload arrival leaves apply in every
 * pacing mode and keep their own reset actions.
 */
const PACING_TYPE_PATHS = [
  'pacing.type',
  'pacing.delay_ms',
  'pacing.min_delay_ms',
  'pacing.max_delay_ms',
  'pacing.interval_ms',
  'pacing.min_interval_ms',
  'pacing.max_interval_ms',
  'pacing.tps',
] as const

/**
 * Tri-state override paths whose Go field is a plain bool under a pointer block
 * (pacing.quota). The model reads every other listed plain leaf with no stored
 * value as its zero (withListedZeroValues); under a pointer block a listed leaf
 * with no value is false or (when no layer has the block) absent, so it reads
 * back as Disabled here.
 */
const PLAIN_BOOL_OVERRIDE_PATHS: ReadonlySet<string> = new Set([
  'pacing.quota.adaptive_aimd',
])

/** The select value standing for "override with the empty value" (auto-negotiate, no auth), apart from Inherit. */
const EXPLICIT_EMPTY_OPTION = '__explicit_empty__'

/** An Inherit option that names what it inherits, as the TLS max version select does. */
function inheritLabel(inherited?: string): string {
  return inherited ? `Inherit (${inherited})` : 'Inherit'
}

/** An Inherit option naming the inherited value by its option label (NTLM, PAC script), not the stored value. */
function inheritOptionLabel(options: ReadonlyArray<{ value: string; label: string }>, inherited?: string): string {
  if (!inherited) return inheritLabel()
  const wanted = inherited.trim().toLowerCase()
  return inheritLabel(options.find(option => option.value.toLowerCase() === wanted)?.label ?? inherited)
}

/** A typed timeout: 0 (or less) means "no timeout override" to every protocol, so it returns the field to inherited. */
function timeoutPatchValue(raw: string): number | undefined {
  if (raw === '') return undefined
  const value = Math.trunc(Number(raw))
  return Number.isFinite(value) && value >= 1 ? value : undefined
}

/**
 * The leaves that belong to the think time type, which Distribution: Inherit
 * returns to inherited. The multiplier, limit and ignore leaves apply to every
 * type and keep their own reset actions; the random distribution is reset only
 * where the type change forced it (see thinkTimeTypeResetPaths).
 */
const THINK_TIME_TYPE_PATHS = [
  'think_time.type',
  'think_time.mean_ms',
  'think_time.std_ms',
  'think_time.min_ms',
  'think_time.max_ms',
  'think_time.min_percent',
  'think_time.max_percent',
] as const

/** The Author section each tab edits, so the canonical rail tracks and opens the right tab. */
const TAB_SECTION: Record<RuntimeTabId, RuntimeSettingsSectionId> = {
  summary: 'script_config',
  target: 'script_config',
  think_time: 'think',
  pacing: 'pacing',
  run_logic: 'runlogic',
  error_handling: 'errors',
  http_transport: 'http',
  browser_emulation: 'browser_emulation',
  web_http: 'web_runtime',
  soap: 'soap',
  java_env: 'java_vuser',
  websocket: 'websocket',
  kafka: 'kafka',
  jms: 'jms',
  eventhubs: 'eventhubs',
  grpc: 'grpc',
  database: 'database',
  network: 'network',
  appium: 'appium',
  java_http: 'java_http',
}

const SECTION_TAB: Partial<Record<RuntimeSettingsSectionId, RuntimeTabId>> = {
  script_config: 'target',
  imported_source: 'target',
  runlogic: 'run_logic',
  pacing: 'pacing',
  think: 'think_time',
  errors: 'error_handling',
  log: 'error_handling',
  http: 'http_transport',
  browser_emulation: 'browser_emulation',
  web_runtime: 'web_http',
  soap: 'soap',
  java_vuser: 'java_env',
  websocket: 'websocket',
  kafka: 'kafka',
  jms: 'jms',
  eventhubs: 'eventhubs',
  grpc: 'grpc',
  database: 'database',
  network: 'network',
  appium: 'appium',
  java_http: 'java_http',
}

/** The tab (and HTTP sub-tab) whose controls render an override path, for its panel list. */
const TAB_PATH_ROOTS: Partial<Record<RuntimeTabId, readonly string[]>> = {
  target: ['base_url'],
  think_time: ['think_time'],
  pacing: ['pacing'],
  run_logic: ['run_logic'],
  error_handling: ['error_handling', 'log', 'results'],
  http_transport: ['http', 'browser'],
  browser_emulation: ['browser_emulation'],
  web_http: ['web_runtime'],
  soap: ['soap'],
  java_env: ['java_vuser'],
  websocket: ['websocket'],
  kafka: ['kafka'],
  jms: ['jms'],
  eventhubs: ['eventhubs'],
  grpc: ['grpc'],
  database: ['database'],
  network: ['network'],
  appium: ['appium'],
  java_http: ['java_http'],
}

/** The Java Env fields its own editor lacks, rendered from the catalog specs below it. */
const JAVA_ENV_SPEC_PATHS = [
  'java_vuser.startup_timeout_ms',
  'java_vuser.action_timeout_ms',
  'java_vuser.param_left_brace',
  'java_vuser.param_right_brace',
] as const

const QUOTA_NUMBER_FIELDS: ReadonlyArray<[keyof Omit<PacingQuota, 'adaptive_aimd'>, string, number | undefined]> = [
  ['tpm', 'Tokens per minute (TPM)', undefined],
  ['rpm', 'Requests per minute (RPM)', undefined],
  ['estimated_tokens_per_request', 'Estimated tokens per request', undefined],
  ['burst_tokens', 'Burst tokens', undefined],
  ['default_tokens', 'Default tokens', undefined],
  ['headroom_ratio', 'Headroom ratio', 1],
]

function hasValue(value: unknown): boolean {
  return value !== undefined && value !== null && value !== '' && !(Array.isArray(value) && value.length === 0)
}

function pathUnder(path: string, root: string): boolean {
  return path === root || path.startsWith(`${root}.`)
}

/** Mode select value for a mode this group overrides to empty (Browser > Engine default). */
const BROWSER_IDENTITY_LEAVES = ['mode', 'browser_type', 'browser_version', 'platform', 'custom_user_agent'] as const
type BrowserIdentityLeaf = (typeof BROWSER_IDENTITY_LEAVES)[number]
const ENGINE_DEFAULT_MODE_OPTION = '__engine_default__'
const MULTI_GROUP_INHERITED_LABEL = 'Script or engine default'
/** The rail's protocol badge on a mount whose groups run more than one protocol. */
const MULTI_PROTOCOL_BADGE_LABEL = 'Multiple protocols'
/** The HTTP cache toggle writes both switches once browser emulation sets simulate_cache. */
const HTTP_CACHE_PATHS = ['http.cache_enabled', 'browser_emulation.cache.simulate_cache'] as const

function groupLabel(group: RuntimeEditorGroup, index: number): string {
  return group.name || `Group ${index + 1}`
}

export default function RuntimeSettingsGroupEditor({
  draftScope,
  groups,
  focusedIndex,
  onFocusChange,
  scenarioDefault,
  engineDefaults,
  overrides,
  onChange,
  onApplyToGroups,
  title,
  description,
  hideApplyPanel,
  hideGroupSelector,
  overrideLabel,
  scenarioDefaultLabel,
  inheritedDefaultLabel,
  applicableProtocols,
  scopeUsesLLMActions,
  scopeUsesWebSocketSteps,
  fieldErrors,
  initialTab,
  initialHttpSubTab,
}: RuntimeSettingsGroupEditorProps) {
  const tabPrefix = useId()
  const [applyOpen, setApplyOpen] = useState(false)
  const [applyTargets, setApplyTargets] = useState<number[]>([])
  const [applyNotice, setApplyNotice] = useState<string | null>(null)
  // The apply panel belongs to one source group: a focus change closes it and drops its
  // ticked targets, so Apply never copies onto the newly focused group or a stale pick.
  const [applySource, setApplySource] = useState(focusedIndex)
  if (applySource !== focusedIndex) {
    setApplySource(focusedIndex)
    setApplyOpen(false)
    setApplyTargets([])
    setApplyNotice(null)
  }
  const [rawActiveTab, setRawActiveTab] = useState<RuntimeTabId>(initialTab ?? 'summary')
  const [rawHttpSubTab, setRawHttpSubTab] = useState<HttpSubTabId>(initialHttpSubTab ?? 'request_defaults')
  const [resetAllPending, setResetAllPending] = useState(false)
  // The canonical group pill the user clicked and the tab it opened; it stays
  // active while that tab is shown (a tab shared by two groups keeps the pill).
  const [railPin, setRailPin] = useState<{ groupId: CanonicalRuntimeGroupId; tab: RuntimeTabId; sub: HttpSubTabId } | null>(null)
  // The config paths a clicked pill stood for (search hits, else overridden
  // paths); once the tab they live on renders, the first one's control takes focus.
  const [railFocusPaths, setRailFocusPaths] = useState<string[] | null>(null)
  // A pill that opens a panel shared by several groups (a protocol tab) with
  // no field to focus brings its group's sub-group into view instead.
  const [railFocusGroup, setRailFocusGroup] = useState<CanonicalRuntimeGroupId | null>(null)
  const editorRootRef = useRef<HTMLDivElement>(null)
  useEffect(() => {
    if (!railFocusPaths) return
    focusRuntimeSettingControl(editorRootRef.current, railFocusPaths)
    setRailFocusPaths(null)
  }, [railFocusPaths])
  useEffect(() => {
    if (!railFocusGroup) return
    scrollToCanonicalGroupBlock(editorRootRef.current, railFocusGroup)
    setRailFocusGroup(null)
  }, [railFocusGroup])

  // Derived above the empty-groups early return below, because the catalog hook
  // that depends on them must run on every render (Rules of Hooks).
  const index = groups.length > 0 ? Math.min(focusedIndex, groups.length - 1) : 0
  const focusGroup = groups[index]
  // Scenario-/test-wide mounts pass every member protocol; per-group mounts use
  // the focus group's own protocol.
  const scopeMount = Boolean(applicableProtocols && applicableProtocols.length > 0)
  const fieldApplicable = (field: RuntimeFieldKey): boolean => {
    const protocols = scopeMount ? applicableProtocols! : [focusGroup?.protocol]
    if (!protocols.some(protocol => isRuntimeFieldApplicable(field, protocol))) return false
    if (field === 'websocket' && !protocols.some(protocol => runtimeProtocolFamily(protocol) === 'websocket')) {
      // HTTP scripts use the WebSocket settings only through ws_* steps: offer
      // the section when a value is set, when the scope's or the group's
      // script runs them, or when the host does not know the script's steps.
      const setHere = overrides[index]?.websocket !== undefined || scenarioDefault?.websocket !== undefined || focusGroup?.scriptConfig?.websocket !== undefined
      if (setHere) return true
      if (scopeMount) return scopeUsesWebSocketSteps ?? true
      return focusGroup?.scriptActions === undefined || scriptUsesWebSocketSteps({ actions: focusGroup.scriptActions })
    }
    return true
  }
  // The base URL applies where a member protocol's adapter targets it (the
  // catalog's config.base_url protocols); elsewhere the server drops it.
  const baseURLApplicable = (scopeMount ? applicableProtocols! : [focusGroup?.protocol]).some(protocol => isBaseURLApplicable(protocol))
  // Exchange capture inside the results section records HTTP-family exchanges
  // only; property analytics applies to every protocol.
  const exchangeCaptureApplicable = applicableProtocols && applicableProtocols.length > 0
    ? applicableProtocols.some(protocol => isExchangeCaptureApplicable(protocol))
    : isExchangeCaptureApplicable(focusGroup?.protocol)
  // Live catalog (bundled fallback until it resolves) so this editor offers the
  // same browsers the engine can actually resolve — see useBrowserEmulationCatalog.
  const browserEmulationCatalog = useBrowserEmulationCatalog(
    fieldApplicable('browser_emulation') && (scopeMount ? applicableProtocols! : [focusGroup?.protocol]).some(protocol => isBrowserEmulationTabApplicable(protocol)),
  )

  // The canonical rail's inputs, memoized so typing elsewhere in the editor
  // (or in the rail's own search) does not regroup its override paths. The
  // rail protocol is the focus group's; a scope mount with no protocol of its
  // own uses an HTTP-family member (all seven pills) and badges the scope.
  const scopeProtocolList = (scopeMount ? applicableProtocols! : [focusGroup?.protocol])
    .map(protocol => normalizeRuntimeProtocol(protocol))
  const railProtocol = normalizeRuntimeProtocol(
    focusGroup?.protocol
      || (applicableProtocols?.includes('http') ? 'http' : applicableProtocols?.find(isHttpLikeRuntimeProtocol) ?? applicableProtocols?.[0])
      || 'http',
  )
  const railProtocolBadge = !focusGroup?.protocol && scopeMount && new Set(scopeProtocolList.map(runtimeProtocolFamily)).size > 1
    ? MULTI_PROTOCOL_BADGE_LABEL
    : undefined
  const railProtocolsKey = [...new Set([railProtocol, ...scopeProtocolList])].join('|')
  // Every protocol this mount spans contributes its catalog rows, so a native
  // protocol override (kafka.topic on a scenario-wide mount) is counted on its
  // pill and its on-screen label is searchable.
  const railCatalogFields = useMemo(() => {
    const fields: CanonicalCatalogFieldRef[] = []
    const seen = new Set<string>()
    for (const protocol of railProtocolsKey.split('|')) {
      for (const field of catalogFieldsForProtocol(protocol, 'scenario')) {
        if (!seen.has(field.path)) {
          seen.add(field.path)
          fields.push(field)
        }
      }
    }
    return fields
  }, [railProtocolsKey])
  const railLayerProvenance: RuntimeValueProvenance = overrideLabel === RUNTIME_FIELD_SOURCE_LABEL.scenario ? 'scenario_default' : 'group_override'
  const focusOverrideRow = groups.length > 0 ? overrides[index] : undefined
  const railProvenance = useMemo(() => {
    const out: Record<string, RuntimeValueProvenance> = {}
    for (const path of runtimeOverrideFieldPaths(focusOverrideRow)) out[path] = railLayerProvenance
    return out
  }, [focusOverrideRow, railLayerProvenance])

  if (groups.length === 0) {
    return (
      <div className="scenario-subpanel">
        <div className="scenario-assignment-header">
          <div>
            <h4>Per-group runtime overrides</h4>
            <p>Add a script group to layer per-group runtime overrides on top of the scenario defaults.</p>
          </div>
        </div>
      </div>
    )
  }

  const draft = overrides[index] ?? EMPTY_RUNTIME_DRAFT
  // The stored row the group draft describes (an untyped pacing and `{}` sections
  // kept), so the Summary reads it the way the backend applies it.
  const groupOverride = runtimeOverrideRowFromDraft(overrides[index]) as RuntimeSettingsOverride | undefined
  // Each layer is read once per render: the field helpers, the protocol tabs and
  // the Summary query it per field, and rebuilding a row's partial state per
  // query grows with the paths it lists.
  const focusLayer = prepareRuntimeLayer(overrides[index])
  const scenarioLayer = prepareRuntimeLayer(scenarioDefault)
  const summaryLayers = [prepareRuntimeLayer(groupOverride), scenarioLayer]
  const scriptDefault = runtimeOverrideFromScriptConfig(focusGroup.scriptConfig)
  const engineDefault = runtimeOverrideFromScriptConfig(engineDefaults)
  const summaryField = prepareEffectiveRuntimeFieldFormatter(groupOverride, scenarioDefault, scriptDefault, engineDefault)

  // Resolve the inherited profile through the same precedence rules as the Go
  // controller. Most runtime sections replace as a whole; web_runtime is the sole
  // section whose populated top-level units overlay the lower layer.
  const inheritedDraft = materializeRuntimeSettingsForApply(
    engineDefaults,
    focusGroup.scriptConfig,
    runtimeDraftFromOverride(scenarioDefault),
  )
  const inheritedOverride = overrideFromRuntimeDraft(inheritedDraft)
  const inheritedHttp: HTTPSettings = structuredClone(inheritedOverride?.http ?? {})
  const inheritedBrowser: BrowserSettings = structuredClone(
    inheritedOverride?.browser_config ?? inheritedOverride?.browser ?? {},
  )
  const inheritedThink: Partial<ThinkTimeSettings> = structuredClone(inheritedOverride?.think_time ?? {})
  const inheritedPacing: Partial<PacingSettings> = structuredClone(inheritedOverride?.pacing ?? {})
  const inheritedError: ErrorHandlingSettings = structuredClone(inheritedOverride?.error_handling ?? {})
  // Continue-on-error follows the scenario policy rather than the collapsed
  // inheritance chain: inside a scenario it is enabled unless a layer explicitly
  // disables it, so the engine's stop-on-error default never applies here. Only
  // keep an explicit scenario or script setting on inheritedError so editing
  // sibling error_handling fields does not force continue_on_error to a boolean.
  const explicitInheritedContinueOnError =
    scenarioDefault?.error_handling?.continue_on_error
    ?? focusGroup.scriptConfig?.error_handling?.continue_on_error
  if (explicitInheritedContinueOnError === undefined) {
    delete inheritedError.continue_on_error
  } else {
    inheritedError.continue_on_error = explicitInheritedContinueOnError
  }
  const inheritedLog: LogSettings = structuredClone(
    inheritedOverride?.log ?? (inheritedOverride?.log_level ? { level: inheritedOverride.log_level } : {}),
  )
  const inheritedRunLogic: RunLogicSettings = structuredClone(
    inheritedOverride?.run_logic ?? {
      iterations: inheritedOverride?.iterations,
      auto_transactions: inheritedOverride?.auto_transactions,
    },
  )
  const inheritedWeb = structuredClone(inheritedOverride?.web_runtime ?? {})
  const inheritedIterations = inheritedRunLogic.iterations ?? inheritedOverride?.iterations

  // Each section's effective value is the inherited section with the paths this
  // layer overrides laid over it (a v1 whole-section override replaces it).
  const effectiveThink: Partial<ThinkTimeSettings> = overlayRuntimeOverrideSection(inheritedThink, focusLayer, 'think_time') ?? {}
  const effectiveError: ErrorHandlingSettings = overlayRuntimeOverrideSection(inheritedError, focusLayer, 'error_handling') ?? {}
  const effectiveLog: LogSettings = overlayRuntimeOverrideSection(inheritedLog, focusLayer, 'log') ?? {}
  const effectiveHttp: HTTPSettings = overlayRuntimeOverrideSection(inheritedHttp, focusLayer, 'http') ?? {}
  const effectiveBrowser: BrowserSettings = overlayRuntimeOverrideSection(inheritedBrowser, focusLayer, 'browser') ?? {}
  // web_runtime overlays populated top-level units on the lower layer, so the
  // shaping a group runs with is its own unit where set, else the inherited one.
  const effectiveWebRuntimeForHTTP3: typeof inheritedWeb = overlayRuntimeOverrideSection(inheritedWeb, focusLayer, 'web_runtime') ?? {}

  const browserApplicable = fieldApplicable('browser')
  const httpApplicable = fieldApplicable('http')
  const webRuntimeApplicable = fieldApplicable('web_runtime')
  const javaVuserApplicable = fieldApplicable('java_vuser')
  const soapApplicable = (applicableProtocols && applicableProtocols.length > 0 ? applicableProtocols : [focusGroup.protocol])
    .some(protocol => normalizeRuntimeProtocol(protocol) === 'soap')
  // The Browser Emulation tab is the HTTP replay identity; a browser group
  // edits the new-user cache toggle under HTTP Transport.
  const browserEmulationApplicable = fieldApplicable('browser_emulation')
    && (scopeMount ? applicableProtocols! : [focusGroup.protocol]).some(protocol => isBrowserEmulationTabApplicable(protocol))

  const inheritedBrowserEmulation: BrowserEmulationSettings = structuredClone(inheritedOverride?.browser_emulation ?? {})
  const effectiveBrowserEmulation: BrowserEmulationSettings =
    overlayRuntimeOverrideSection(inheritedBrowserEmulation, focusLayer, 'browser_emulation') ?? {}
  const selectedEmulationBrowser = browserEmulationCatalog.browsers.find(
    browser => browser.type === effectiveBrowserEmulation.browser_type,
  )
  // An effective version or platform the selected browser does not offer (a lower
  // layer changed its browser under this group's pick) is shown as itself, marked
  // unavailable, rather than as 'Latest' / 'Browser default'.
  const unavailableEmulationVersion = selectedEmulationBrowser && effectiveBrowserEmulation.browser_version
    && !(selectedEmulationBrowser.versions || []).includes(effectiveBrowserEmulation.browser_version)
    ? effectiveBrowserEmulation.browser_version
    : ''
  const unavailableEmulationPlatform = selectedEmulationBrowser && effectiveBrowserEmulation.platform
    && !(selectedEmulationBrowser.platforms || []).includes(effectiveBrowserEmulation.platform)
    ? effectiveBrowserEmulation.platform
    : ''

  const inheritedJava: RuntimeJavaVuserSettings = structuredClone(inheritedOverride?.java_vuser ?? {})
  const effectiveJava: JavaEnvSettingsValue = overlayRuntimeOverrideSection(inheritedJava, focusLayer, 'java_vuser') ?? {}

  const inheritedSoap: SOAPSettings = structuredClone((inheritedOverride as { soap?: SOAPSettings } | undefined)?.soap ?? {})
  const effectiveSoap: SOAPSettings = overlayRuntimeOverrideSection(inheritedSoap, focusLayer, 'soap') ?? {}
  // The protocol, websocket and Java Env spec tabs read every value through the
  // shared resolver (effectiveRuntimeValue) that execution uses: group row,
  // scenario row, script, engine default.
  const resolverLayers = {
    scenario: scenarioLayer,
    script: focusGroup.scriptConfig,
    engine: engineDefaults,
  }
  // A map edited key by key at any layer resolves with each layer's listed keys
  // laid over the layers below it (layerPathValue), so inherited per-key edits show.
  const inheritedAt = (path: string) => effectiveRuntimeValue(path, resolverLayers).value
  const effectiveAt = (path: string) => effectiveRuntimeValue(path, { ...resolverLayers, group: focusLayer }).value
  const scopeProtocols = applicableProtocols && applicableProtocols.length > 0 ? applicableProtocols : [focusGroup.protocol]
  // Shown per group protocol; a scenario- or test-wide mount shows a section
  // when any member group runs it.
  const protocolSectionApplicable = (section: RuntimeProtocolSectionKey) =>
    scopeProtocols.some(protocol => isRuntimeProtocolSectionApplicable(section, protocol))
  const inheritedPacingExt = inheritedPacing as ExtendedPacing
  const effectivePacing: ExtendedPacing = overlayRuntimeOverrideSection(inheritedPacingExt, focusLayer, 'pacing') ?? {}
  const effectiveRunLogic: Partial<RunLogicSettings> = overlayRuntimeOverrideSection(inheritedRunLogic, focusLayer, 'run_logic') ?? {}
  const inheritedBaseURL = scenarioDefault?.base_url || focusGroup.scriptConfig?.base_url || engineDefaults?.base_url || ''

  // Provenance of one field: this layer when it lists the path, else the
  // scenario default row, else the script, else the engine default. The
  // scenario-defaults mount edits the scenario row itself, so its own layer
  // reads as Scenario default.
  const groupProvenance: RuntimeValueProvenance = railLayerProvenance
  const groupBadgeLabel = overrideLabel || provenanceLabel(groupProvenance)
  const scenarioBadgeLabel = scenarioDefaultLabel || RUNTIME_FIELD_SOURCE_LABEL.scenario
  // A test- or scenario-wide mount has no script of its own: an unset field
  // resolves to each member group's script default, else the engine default.
  const multiGroupWithoutScript = !focusGroup.scriptConfig && Boolean(applicableProtocols && applicableProtocols.length > 0)
  const engineBadgeLabel = inheritedDefaultLabel
    || (multiGroupWithoutScript ? MULTI_GROUP_INHERITED_LABEL : RUNTIME_FIELD_SOURCE_LABEL.engine)
  const badgeLabelFor = (provenance: RuntimeValueProvenance): string | undefined => {
    if (provenance === groupProvenance) return groupBadgeLabel
    if (provenance === 'scenario_default') return scenarioBadgeLabel
    if (provenance === 'engine_default') return engineBadgeLabel
    return undefined
  }
  const summarySourceLabel = (source: keyof typeof RUNTIME_FIELD_SOURCE_LABEL): string => {
    if (source === 'group') return groupBadgeLabel
    if (source === 'scenario') return scenarioBadgeLabel
    if (source === 'engine') return engineBadgeLabel
    return RUNTIME_FIELD_SOURCE_LABEL[source]
  }
  // Each row is read once per render: the field helpers below query it per
  // field, and rebuilding a row's partial state per query grows with its paths.
  const overrideRows = prepareRuntimeRows([groupOverride, scenarioDefault])
  const fieldSource = (path: string): RuntimeValueProvenance => {
    const row = resolveRuntimeRowsValue(path, overrideRows).index
    if (row === 0) return groupProvenance
    if (row === 1) return 'scenario_default'
    return effectiveRuntimeValue(path, { script: focusGroup.scriptConfig, engine: engineDefaults }).provenance
  }
  const focusReader = prepareRuntimeOverrideReader(focusLayer)
  const overridden = (path: string) => focusReader.isOverridden(path)
  const baseURLOverridden = overridden('base_url')
  const overrideValue = (path: string) => focusReader.value(path)
  const listedPaths = focusReader.fields
  /** This layer's boolean override, or undefined when it sets no value. A
   *  covered path with no value (a v1 section that omits it, or a listed path
   *  left empty) on a *bool field is applied as nil, which is the field's
   *  default, not false: several fields (keep-alive, continue on error...)
   *  default on. A plain bool field has no nil: the server drops false
   *  (omitempty), so a covered path with no value is an explicit Disabled. */
  const boolOverride = (path: string): boolean | undefined => {
    if (!overridden(path)) return undefined
    const value = overrideValue(path)
    if (value === undefined) return PLAIN_BOOL_OVERRIDE_PATHS.has(path) ? false : undefined
    return Boolean(value)
  }
  /** This layer covers `path` (a v1 whole section, or a listed path) without
   *  setting it: the field takes its default, not the lower layers' value. */
  const coveredWithoutValue = (path: string): boolean =>
    overridden(path) && overrideValue(path) === undefined
  /** What a tri-state's Inherit resolves to: the lower layers, or (when this
   *  layer covers the field with no value) what the effective section yields. */
  const triInherited = (paths: string | string[], inheritedValue: boolean, sectionValue: boolean): boolean =>
    ([] as string[]).concat(paths).some(coveredWithoutValue) ? sectionValue : inheritedValue
  /** This layer's string override, or undefined while it inherits. A covered
   *  path with no value (a v1 whole section that omits it, or a listed path or
   *  section ancestor that leaves it empty) is applied as "", so it reads as an
   *  explicit clear, as in SoapOverrideTab and coveredWithoutValue. */
  const stringOverride = (path: string): string | undefined => {
    if (!overridden(path)) return undefined
    const value = overrideValue(path)
    return value === undefined || value === null ? '' : String(value)
  }
  // Paths a tab renders with its own control; the tab's panel list shows the
  // rest of its overridden fields, so every override has a reset action.
  const inlinePaths = new Set<string>()
  // Controls that also render every path under theirs (key-by-key map editors).
  const inlinePrefixes = new Set<string>()
  /** `alsoPaths` are further override paths the control writes: the field reads
   *  as overridden (with this layer's provenance) when any of them is listed. */
  const field = (path: string, label: string, control: ReactNode, wide?: boolean, onReset?: () => void, alsoPaths: string[] = []) => {
    inlinePaths.add(path)
    const overriddenPath = [path, ...alsoPaths].find(candidate => overridden(candidate))
    const provenance = fieldSource(overriddenPath ?? path)
    return (
      <RuntimeOverrideField
        key={path}
        path={path}
        label={label}
        provenance={provenance}
        badgeLabel={badgeLabelFor(provenance)}
        overridden={overriddenPath !== undefined}
        onReset={onReset ?? (() => resetPaths(path))}
        wide={wide}
        error={fieldErrors?.[path]}
      >
        {control}
      </RuntimeOverrideField>
    )
  }

  // Every edit goes through the runtime settings model, which lists exactly the
  // paths a control changes in override_fields (converting a stored v1 row
  // first, without changing its meaning). The backend then applies only those
  // paths, so editing one field never pins — or wipes — the rest of a section
  // the group inherits from its script.
  const commit = (next: ScenarioRuntimeSettingsDraft) => {
    onChange(index, isRuntimeDraftEmpty(next) ? undefined : next)
  }
  const editSection = (section: string, next: object) => {
    commit(applyRuntimeOverrideEdit(overrides[index], section, next as Record<string, unknown>))
  }
  const resetPaths = (...paths: string[]) => {
    commit(paths.reduce<ScenarioRuntimeSettingsDraft | undefined>((current, path) => resetOverrideField(current, path), overrides[index]) ?? { ...EMPTY_RUNTIME_DRAFT })
  }

  const patchHttp = (next: Partial<HTTPSettings>) => {
    const leaves: Record<string, unknown> = { ...next }
    // The request-defaults editor folds the default_headers map into the
    // ordered list and clears the map; that clear is an explicit empty map,
    // not a return to the inherited headers (which the list now carries).
    const clearsHeaderMap = Object.prototype.hasOwnProperty.call(next, 'default_headers')
      && next.default_headers === undefined
      && next.default_header_list !== undefined
    if (clearsHeaderMap) delete leaves.default_headers
    // Removing the last header (or pinned cookie) emits both leaves undefined. Over
    // inherited headers that is an explicit empty list, not a reset: a reset would
    // bring every inherited header back.
    const removesEveryHeader = Object.prototype.hasOwnProperty.call(next, 'default_header_list')
      && next.default_header_list === undefined
      && Object.prototype.hasOwnProperty.call(next, 'default_headers')
      && next.default_headers === undefined
      && ((inheritedHttp.default_header_list?.length ?? 0) > 0 || Object.keys(inheritedHttp.default_headers ?? {}).length > 0)
    if (removesEveryHeader) {
      delete leaves.default_header_list
      delete leaves.default_headers
    }
    let updated = applyRuntimeOverrideEdit(overrides[index], 'http', leaves)
    if (clearsHeaderMap) updated = setOverrideField(updated, 'http.default_headers', undefined)
    if (removesEveryHeader) {
      updated = setOverrideField(updated, 'http.default_header_list', [])
      updated = setOverrideField(updated, 'http.default_headers', {})
    }
    commit(updated)
  }

  const patchQuic = (next: Record<string, unknown>) => {
    const leaves: Record<string, unknown> = {}
    for (const [key, value] of Object.entries(next)) leaves[key] = value === '' ? undefined : value
    editSection('http.quic', leaves)
  }

  // A distribution change normalizes the effective think time for that type
  // (default percentages, dropping fields the type does not use); only the
  // leaves that change are overridden.
  const patchThinkTime = (next: Partial<ThinkTimeSettings>) => {
    if (next.type === undefined) {
      editSection('think_time', next)
      return
    }
    const normalized = thinkTimeConfigForType({ ...effectiveThink, ...next }, next.type || 'fixed') as unknown as Record<string, unknown>
    const before = effectiveThink as Record<string, unknown>
    const leaves: Record<string, unknown> = { ...next }
    for (const key of new Set([...Object.keys(before), ...Object.keys(normalized)])) {
      if (key in leaves || key === 'distribution') continue
      if (JSON.stringify(before[key]) !== JSON.stringify(normalized[key])) leaves[key] = normalized[key]
    }
    // The engine samples exponentially whenever distribution is exponential,
    // whatever the type, so a type change drops the distribution as the Author
    // editor does: only uniform keeps a uniform distribution. A distribution
    // from a lower layer is cleared with an explicit empty; this layer's resets.
    const nextType = canonicalThinkTimeType(next.type)
    const effectiveDistribution = String(before.distribution ?? '').trim().toLowerCase()
    const keepsDistribution = 'distribution' in leaves
      || effectiveDistribution === ''
      || nextType === 'exponential'
      || (nextType === 'uniform' && effectiveDistribution === 'uniform')
    let updated = applyRuntimeOverrideEdit(overrides[index], 'think_time', leaves)
    if (!keepsDistribution) {
      const inheritedDistribution = (inheritedThink as { distribution?: string }).distribution
      updated = hasValue(inheritedDistribution)
        ? setOverrideField(updated, 'think_time.distribution', undefined)
        : resetOverrideField(updated, 'think_time.distribution')
    }
    commit(updated)
  }

  // Distribution: Inherit resets the type leaves. A type change forced the
  // random distribution when it cleared it (an explicit empty) or paired it with
  // the exponential type; a distribution the user chose on its own is kept.
  const thinkTimeTypeResetPaths = (): string[] => {
    const paths: string[] = [...THINK_TIME_TYPE_PATHS]
    if (overridden('think_time.distribution')) {
      const distribution = String(overrideValue('think_time.distribution') ?? '').trim().toLowerCase()
      const type = canonicalThinkTimeType(String(overrideValue('think_time.type') ?? ''))
      if (distribution === '' || (distribution === 'exponential' && type === 'exponential')) paths.push('think_time.distribution')
    }
    return paths
  }

  const patchPacing = (next: Partial<PacingSettings>) => editSection('pacing', next)

  const toggleLogOption = (option: string, on: boolean) => {
    const current = effectiveLog.extended_options ?? []
    const nextOptions = on ? Array.from(new Set([...current, option])) : current.filter(o => o !== option)
    patchLog({ extended_options: nextOptions })
  }

  const patchLog = (next: Partial<LogSettings>) => editSection('log', next)
  const patchRunLogic = (next: Partial<RunLogicSettings>) => editSection('run_logic', next)
  // Open workloads require TPS pacing at a positive rate, so choosing Open
  // also overrides pacing to TPS where the effective pacing is not.
  const setWorkloadModel = (model: string | undefined) => {
    let next = applyRuntimeOverrideEdit(overrides[index], 'run_logic', { workload_model: model })
    if (model === 'open') {
      const pacingPatch: Record<string, unknown> = {}
      if (canonicalPacingType(effectivePacing.type) !== 'tps') pacingPatch.type = 'tps'
      if (!(Number.isFinite(effectivePacing.tps) && (effectivePacing.tps ?? 0) > 0)) pacingPatch.tps = 1
      if (Object.keys(pacingPatch).length > 0) next = applyRuntimeOverrideEdit(next, 'pacing', pacingPatch)
    }
    commit(next)
  }
  const patchErrorHandling = (next: Partial<ErrorHandlingSettings>) => editSection('error_handling', next)
  // retry_on is one override leaf: a toggle writes the whole effective list. An
  // empty list is no filter (the engine retries every failed step), so the last
  // ticked condition cannot be unticked on its own: the user picks
  // 'Any error (no filter)' explicitly, or sets Max retries to 0 to stop retrying.
  const effectiveRetryOn = (effectiveError.retry_on ?? []).map(condition => condition.trim().toLowerCase())
  const retryOnAnyError = effectiveRetryOn.length === 0
  const writeRetryOn = (next: string[]) => {
    if (next.length === 0 && !(inheritedError.retry_on?.length)) resetPaths('error_handling.retry_on')
    else commit(setOverrideField(overrides[index], 'error_handling.retry_on', next))
  }
  const toggleRetryOn = (condition: string, on: boolean) => {
    const next = on ? Array.from(new Set([...effectiveRetryOn, condition])) : effectiveRetryOn.filter(item => item !== condition)
    if (next.length === 0) return
    writeRetryOn(next)
  }
  const patchBrowserConfig = (next: Partial<BrowserSettings>) => editSection('browser', next)
  const patchBrowserEmulation = (next: Partial<BrowserEmulationSettings>) => editSection('browser_emulation', next)
  // Language > 'Engine default': a lower layer's language (e.g. the script's
  // de-DE) would otherwise come back through a reset, so write an explicit empty
  // whenever something below would supply a value.
  const emptyBrowserEmulationChoice = (field: 'language') =>
    (inheritedBrowserEmulation[field] ? '' : undefined)
  // Version, Platform and Custom User-Agent are only valid together with the mode
  // and browser they were chosen for (the DSL rejects e.g. Safari on android, or a
  // custom User-Agent in specific mode). Editing one alone while the rest is
  // inherited would let a later lower-layer change pair it with another browser,
  // so the edit pins the whole identity at its current effective values. An edit
  // that lands back on exactly the inherited identity inherits it again.
  const patchBrowserIdentityLeaf = (field: 'browser_version' | 'platform' | 'custom_user_agent', value: string) => {
    const identityMode = (emulation: BrowserEmulationSettings) =>
      emulation.mode || (emulation.browser_type ? 'specific' : emulation.custom_user_agent ? 'custom' : '')
    const next: Record<BrowserIdentityLeaf, string> = {
      mode: identityMode(effectiveBrowserEmulation) || (field === 'custom_user_agent' ? 'custom' : 'specific'),
      browser_type: effectiveBrowserEmulation.browser_type || '',
      browser_version: effectiveBrowserEmulation.browser_version || '',
      platform: effectiveBrowserEmulation.platform || '',
      custom_user_agent: effectiveBrowserEmulation.custom_user_agent || '',
      [field]: value,
    }
    const inheritedIdentity: Record<BrowserIdentityLeaf, string> = {
      mode: identityMode(inheritedBrowserEmulation),
      browser_type: inheritedBrowserEmulation.browser_type || '',
      browser_version: inheritedBrowserEmulation.browser_version || '',
      platform: inheritedBrowserEmulation.platform || '',
      custom_user_agent: inheritedBrowserEmulation.custom_user_agent || '',
    }
    if (BROWSER_IDENTITY_LEAVES.every(leaf => next[leaf] === inheritedIdentity[leaf])) {
      resetPaths(...BROWSER_IDENTITY_LEAVES.map(leaf => `browser_emulation.${leaf}`))
      return
    }
    const patch: Partial<BrowserEmulationSettings> = { [field]: value }
    for (const leaf of BROWSER_IDENTITY_LEAVES) {
      if (leaf !== field && !overridden(`browser_emulation.${leaf}`)) (patch as Record<string, string>)[leaf] = next[leaf]
    }
    patchBrowserEmulation(patch)
  }
  const customUserAgentOverridden = overridden('browser_emulation.custom_user_agent')
  // A lower layer in custom mode supplies a User-Agent this group can inherit.
  const inheritedCustomUserAgent = inheritedBrowserEmulation.mode === 'custom' ? inheritedBrowserEmulation.custom_user_agent || '' : ''
  // Mode overridden to empty (after Browser > Engine default) is shown apart from
  // Inherit, so Inherit can be picked to return the identity to the lower layer.
  const modeOverriddenEmpty = overridden('browser_emulation.mode') && !draft.browser_emulation?.mode
  const engineDefaultIdentity: Partial<BrowserEmulationSettings> = { mode: '', browser_type: '', browser_version: '', platform: '', custom_user_agent: '' }

  const httpSettingsValue: HTTPSettings = {
    ...effectiveHttp,
    cache_enabled: effectiveBrowserEmulation.cache?.simulate_cache ?? effectiveHttp.cache_enabled,
  }
  const httpOriginLabel = draft.http
    ? groupBadgeLabel
    : scenarioDefault?.http
      ? scenarioBadgeLabel
      : focusGroup.scriptConfig?.http && Object.keys(focusGroup.scriptConfig.http).length > 0
        ? RUNTIME_FIELD_SOURCE_LABEL.script
        : engineBadgeLabel
  const webOriginLabel = draft.web_runtime?.additional_attributes
    ? groupBadgeLabel
    : scenarioDefault?.web_runtime?.additional_attributes
      ? scenarioBadgeLabel
      : focusGroup.scriptConfig?.web_runtime?.additional_attributes
        ? RUNTIME_FIELD_SOURCE_LABEL.script
        : engineBadgeLabel
  // additional_attributes is one override unit: a layer that sets it replaces
  // the inherited map whole (the run never merges it key by key).
  const effectiveSocketAttributes = effectiveWebRuntimeForHTTP3.additional_attributes ?? {}
  const requestDefaultErrorCount = countHTTPDefaultHeaderErrors(httpSettingsValue)
  const pinnedCookieErrorCount = countPinnedCookieErrors(httpSettingsValue)
  const patchHTTPSettings = (next: Partial<HTTPSettings>) => {
    if (!Object.prototype.hasOwnProperty.call(next, 'cache_enabled') || effectiveBrowserEmulation.cache?.simulate_cache === undefined) {
      patchHttp(next)
      return
    }
    // Browser emulation's simulate_cache is the canonical cache switch once it
    // is set, so the HTTP cache toggle writes both.
    const cachePatch = next.cache_enabled
      ? { simulate_cache: true }
      : {
          simulate_cache: false,
          cache_content_urls: undefined,
          check_newer_versions: undefined,
        }
    let updated = applyRuntimeOverrideEdit(overrides[index], 'http', next as Record<string, unknown>)
    updated = applyRuntimeOverrideEdit(updated, 'browser_emulation', { cache: cachePatch })
    commit(updated)
  }

  const browserBoolValue = (a?: boolean, b?: boolean): string => {
    const value = a ?? b
    return value === undefined ? '' : value ? 'true' : 'false'
  }

  /** Canonical override paths behind each summary row. */
  const FIELD_PATHS: Record<RuntimeFieldKey, string[]> = {
    results: ['results'],
    iterations: ['run_logic.iterations'],
    pacing: ['pacing'],
    think_time: ['think_time'],
    browser: ['browser.headless', 'browser.device_profile', 'browser.touch_mode', 'browser.orientation'],
    log_level: ['log.level'],
    auto_transactions: ['run_logic.auto_transactions'],
    error_handling: ['error_handling'],
    log: ['log'],
    run_logic: ['run_logic'],
    // The HTTP cache toggle writes both cache paths (HTTP_CACHE_PATHS); the
    // transport row owns simulate_cache only where that toggle wrote it
    // (httpRowPaths), never because a whole browser_emulation section covers it.
    http: ['http'],
    websocket: ['websocket'],
    web_runtime: ['web_runtime'],
    browser_config: ['browser'],
    browser_emulation: ['browser_emulation'],
    java_vuser: ['java_vuser'],
  }

  // The HTTP transport row also owns simulate_cache when a partial row lists
  // that leaf, or overrides http.cache_enabled beside it (what the HTTP cache
  // toggle writes). A v1 row's browser_emulation section is whole: its own row
  // counts and clears it, and Clear on HTTP must not rewrite it as partial.
  const rowPaths = (field: RuntimeFieldKey): string[] => {
    const draftRow = overrides[index]
    if (field !== 'http' || !isPartialRuntimeDraft(draftRow)) return FIELD_PATHS[field]
    const leaf = HTTP_CACHE_PATHS[1]
    const listed = listedPaths
    const listsLeaf = listed.some(path => path === leaf || path.startsWith(`${leaf}.`))
    // Only an explicitly listed cache toggle leaf counts: a whole listed http
    // section does not make the HTTP row own browser_emulation's cache.
    const listsCacheToggle = listed.includes(HTTP_CACHE_PATHS[0])
    return listsLeaf || listsCacheToggle ? [...FIELD_PATHS.http, leaf] : FIELD_PATHS.http
  }

  // Clear returns the row's paths to inherited; every other overridden field —
  // including siblings in the same section — keeps its override.
  const clearField = (field: RuntimeFieldKey) => resetPaths(...rowPaths(field))

  const fieldHasOverride = (field: RuntimeFieldKey): boolean =>
    rowPaths(field).some(path => overridden(path))

  // Summary rows for the base URL and the protocol-scoped sections: the effective
  // value is the section with each layer's listed paths laid over the script (else
  // engine) section, in the read-only summary's words, so credentials never show.
  const sectionSummaryRows: Array<{ root: string; label: string }> = [
    { root: 'base_url', label: catalogLabel('base_url') },
    ...(soapApplicable ? [{ root: 'soap', label: 'SOAP' }] : []),
    ...RUNTIME_PROTOCOL_OVERRIDE_SECTIONS
      .filter(section => protocolSectionApplicable(section))
      .map(section => ({ root: section as string, label: PROTOCOL_OVERRIDE_TAB_LABELS[section] })),
  ]
  const sectionSummary = (root: string): { value: string; source: RuntimeFieldSource } => {
    const layered = runtimeSectionSource(root, summaryLayers)
    const lower = effectiveRuntimeValue(root, { script: focusGroup.scriptConfig, engine: engineDefaults })
    const value = root === 'base_url'
      ? effectiveAt(root)
      : effectiveRuntimeSection<unknown>(root, summaryLayers, lower.value)
    const text = describeEffectiveRuntimeSection(root, value)
    const source: RuntimeFieldSource = layered
      ? (layered.whole ? (layered.layer === 0 ? 'group' : 'scenario') : 'mixed')
      : lower.provenance === 'script' && text !== null ? 'script' : 'engine'
    return { value: text ?? RUNTIME_FIELD_SOURCE_LABEL.engine, source }
  }

  // Reset all returns every path this layer lists to inherited, except the
  // environment variables and redaction rules a host edits or protects apart.
  const resetAllPaths = listedPaths.filter(path => !RESET_ALL_KEPT_ROOTS.some(root => pathUnder(path, root)))
  const keptRootsListed = RESET_ALL_KEPT_ROOTS.some(root => listedPaths.some(path => pathUnder(path, root)))
  const resetAll = () => {
    setResetAllPending(false)
    if (keptRootsListed) {
      resetPaths(...resetAllPaths)
      return
    }
    onChange(index, undefined)
  }

  // The Java Env editor hands back the whole effective section; only the fields
  // that changed are overridden (a field set back to empty inherits again).
  const patchJavaVuser = (next: JavaEnvSettingsValue) => {
    commit(applyRuntimeOverrideDiff(overrides[index], 'java_vuser', effectiveJava, next))
  }

  // The Web/HTTP tab hands back this layer's whole web_runtime section.
  const setWebRuntime = (next: ScenarioRuntimeSettingsDraft['web_runtime']) => {
    commit(applyRuntimeOverrideDiff(overrides[index], 'web_runtime', draft.web_runtime, next))
  }

  const toggleTarget = (target: number) => {
    setApplyTargets(prev => (prev.includes(target) ? prev.filter(t => t !== target) : [...prev, target]))
  }

  const applyNow = () => {
    const notices: string[] = []
    const nameOf = (target: number) => (groups[target] ? groupLabel(groups[target], target) : `Group ${target + 1}`)
    const targets = applyTargets.filter(target => target !== index && target >= 0 && target < groups.length)
    if (targets.length > 0) {
      const report = onApplyToGroups(index, targets)
      const missing = report?.missingSOAPCredentialTargets ?? []
      if (missing.length > 0) {
        notices.push(`Not applied to ${missing.map(nameOf).join(', ')}: no SOAP WS-Security credentials of its own. Credentials are not copied between groups, so enter them for that group first.`)
      }
      for (const blocked of report?.uncopyableCredentialTargets ?? []) {
        notices.push(`Not applied to ${nameOf(blocked.target)}: ${blocked.paths.join(', ')} carry credentials, which are never copied between groups. Use the section's secret fields in ${groupLabel(focusGroup, index)}, then apply again.`)
      }
      const keptCapture = report?.exchangeCaptureNotCopiedTargets ?? []
      if (keptCapture.length > 0) {
        notices.push(`Exchange capture not copied to ${keptCapture.map(nameOf).join(', ')}: it records HTTP exchanges only, so ${keptCapture.length === 1 ? 'that group keeps its own setting' : 'those groups keep their own setting'}.`)
      }
      // A caller that does not report what it wrote (older callers) is
      // treated as having applied every target it did not report as skipped.
      const skippedTargets = new Set([...missing, ...(report?.uncopyableCredentialTargets ?? []).map(blocked => blocked.target)])
      const applied = report?.appliedTargets ?? applyTargets.filter(target => !skippedTargets.has(target))
      if (applied.length > 0) notices.unshift(`Applied to ${applied.map(nameOf).join(', ')}.`)
      for (const withheld of report?.withheldCredentialTargets ?? []) {
        notices.push(`Credentials are not copied between groups: ${nameOf(withheld.target)} keeps its own ${withheld.paths.join(', ')}.`)
      }
    }
    const notice = notices.length > 0 ? notices.join(' ') : null
    setApplyNotice(notice)
    setApplyOpen(false)
    setApplyTargets([])
  }

  const pacingType = draft.pacing?.type || ''
  const effectivePacingType = canonicalPacingType(effectivePacing.type)
  const pacingIsOpenWorkload = canonicalWorkloadModel(effectiveRunLogic.workload_model) === 'open'
  const effectiveArrivalProcess = (effectivePacing.arrival_process ?? '').trim().toLowerCase()
  const inheritedArrivalProcess = (inheritedPacingExt.arrival_process ?? '').trim().toLowerCase()
  const closedWorkloadHasOpenArrivalSettings = Boolean(
    effectivePacing.arrival_process || effectivePacing.burstiness !== undefined || effectivePacing.seed !== undefined || effectivePacing.rate_stages?.length,
  )
  // The engine builds the quota pacer whenever pacing.quota is set, whatever
  // pacing.type is, and it throttles only LLM actions.
  // A scenario- or test-wide mount has no actions of its own: it offers the
  // quota editor unless the host says no member group runs LLM actions.
  const groupUsesLLMActions = multiGroupWithoutScript
    ? scopeUsesLLMActions ?? true
    // A host that does not know the script's actions (unset) offers the editor too.
    : focusGroup.scriptActions === undefined || scriptHasLLMActions({ actions: focusGroup.scriptActions })
  const showQuotaEditor = groupUsesLLMActions || effectivePacing.quota !== undefined || effectivePacingType === 'quota'
  // Clearing is an explicit empty where a lower layer supplies the value, so
  // the script's leftover arrival settings stop applying; otherwise a reset.
  const clearOpenArrivalSettings = () => {
    let next = overrides[index]
    for (const leaf of ['arrival_process', 'burstiness', 'seed', 'rate_stages'] as const) {
      const path = `pacing.${leaf}`
      next = hasValue(inheritedPacingExt[leaf]) ? setOverrideField(next, path, undefined) : resetOverrideField(next, path)
    }
    commit(next ?? { ...EMPTY_RUNTIME_DRAFT })
  }
  // Rate stages are one override leaf: an edit writes the whole effective list.
  const writeRateStages = (stages: PacingRateStage[]) => {
    if (stages.length === 0 && !(inheritedPacingExt.rate_stages?.length)) {
      resetPaths('pacing.rate_stages')
      return
    }
    commit(setOverrideField(overrides[index], 'pacing.rate_stages', stages))
  }
  const patchRateStage = (stageIndex: number, patch: Partial<PacingRateStage>) => {
    writeRateStages((effectivePacing.rate_stages ?? []).map((stage, position) => (position === stageIndex ? { ...stage, ...patch } : stage)))
  }

  // Tab set: universal tabs always show; HTTP Transport (browser device folds in here)
  // and Web/HTTP are gated by protocol applicability and hidden when not applicable.
  const tabs: Array<{ id: RuntimeTabId; label: string; show: boolean }> = [
    { id: 'summary', label: 'Summary', show: true },
    { id: 'target', label: 'Target & identity', show: true },
    { id: 'think_time', label: 'Think Time', show: true },
    { id: 'pacing', label: 'Iteration Pacing', show: true },
    { id: 'run_logic', label: 'Run Logic', show: true },
    { id: 'error_handling', label: 'Error Handling', show: true },
    { id: 'http_transport', label: 'HTTP Transport', show: httpApplicable || browserApplicable },
    { id: 'browser_emulation', label: 'Browser Emulation', show: browserEmulationApplicable },
    { id: 'web_http', label: 'Web/HTTP', show: webRuntimeApplicable },
    { id: 'soap', label: 'SOAP', show: soapApplicable },
    { id: 'java_env', label: 'Java VUser', show: javaVuserApplicable },
    { id: 'websocket', label: PROTOCOL_OVERRIDE_TAB_LABELS.websocket, show: fieldApplicable('websocket') },
    ...RUNTIME_PROTOCOL_OVERRIDE_SECTIONS.map(section => ({ id: section, label: PROTOCOL_OVERRIDE_TAB_LABELS[section], show: protocolSectionApplicable(section) })),
  ]
  const visibleTabs = tabs.filter(tab => tab.show)

  // Sections this row overrides that the group's protocol never reads, such as
  // a SOAP or Kafka section left behind when the group's script changed
  // protocol. Their tabs are hidden and the script never reads them (runs
  // also leave SOAP and native protocol sections out of the compiled config),
  // so the notice is the only place the author sees and removes them.
  const scopeProtocolKnown = scopeProtocols.some(protocol => (protocol || '').trim() !== '')
  const staleSectionCandidates: Array<{ root: string; label: string; applicable: boolean }> = [
    { root: 'http', label: 'HTTP transport', applicable: httpApplicable || browserApplicable },
    { root: 'browser', label: 'Browser', applicable: browserApplicable },
    { root: 'browser_emulation', label: 'Browser emulation', applicable: browserEmulationApplicable },
    { root: 'web_runtime', label: 'Web/HTTP', applicable: webRuntimeApplicable },
    { root: 'results', label: 'Results', applicable: fieldApplicable('results') },
    { root: 'soap', label: 'SOAP', applicable: soapApplicable },
    { root: 'java_vuser', label: 'Java VUser', applicable: javaVuserApplicable },
    { root: 'websocket', label: 'WebSocket', applicable: fieldApplicable('websocket') },
    ...RUNTIME_PROTOCOL_OVERRIDE_SECTIONS.map(section => ({ root: section as string, label: PROTOCOL_OVERRIDE_TAB_LABELS[section], applicable: protocolSectionApplicable(section) })),
  ]
  const staleSections = scopeProtocolKnown
    ? staleSectionCandidates.filter(candidate => !candidate.applicable && listedPaths.some(path => pathUnder(path, candidate.root)))
    : []
  const removeStaleSections = () => resetPaths(...staleSections.map(section => section.root))
  // Clamp the active tab to a visible one so switching focus to a group that hides the
  // current tab (e.g. HTTP Transport on a non-HTTP group) falls back to Summary.
  const activeTab: RuntimeTabId = visibleTabs.some(tab => tab.id === rawActiveTab) ? rawActiveTab : 'summary'

  // HTTP Transport nested sub-tabs; Browser emulation only for browser groups.
  const httpSubTabs: Array<{ id: HttpSubTabId; label: string; show: boolean }> = [
    { id: 'request_defaults', label: 'Request Defaults', show: true },
    { id: 'session_cache', label: 'Session & Cache', show: true },
    { id: 'connection', label: 'Connection', show: true },
    { id: 'timeouts', label: 'Timeouts', show: true },
    { id: 'tls', label: 'TLS / SSL', show: true },
    { id: 'proxy', label: 'Proxy', show: true },
    { id: 'authentication', label: 'Authentication', show: true },
    { id: 'browser_emulation', label: 'Browser (Playwright)', show: browserApplicable },
  ]
  const visibleHttpSubTabs = httpSubTabs.filter(st => st.show)
  const httpSubTab: HttpSubTabId = visibleHttpSubTabs.some(st => st.id === rawHttpSubTab) ? rawHttpSubTab : 'request_defaults'

  // Canonical 7-group rail. Each pill opens the tab (and HTTP sub-tab) holding
  // its fields; the active pill follows the tab shown.
  const railPinActive = railPin && railPin.tab === activeTab && (activeTab !== 'http_transport' || railPin.sub === httpSubTab)
  const railGroupId: CanonicalRuntimeGroupId = railPinActive
    ? railPin.groupId
    : getCanonicalGroupForSection(TAB_SECTION[activeTab], activeTab === 'http_transport' ? HTTP_SUBTAB_TRANSPORT[httpSubTab] : undefined)
  // config.base_url reads as the Author view names it for the script's
  // protocol (WebSocket URL, gRPC target); a mount spanning protocols that name
  // it differently uses the catalog's Base URL.
  const baseUrlLabels = new Set(scopeProtocols.map(protocol => baseUrlFieldLabel(protocol)))
  const baseUrlLabel = baseUrlLabels.size === 1 ? [...baseUrlLabels][0] : catalogLabel('base_url')
  // The legend lists the kinds this mount's fields can carry, in its own words.
  // A field reads as Script default only when the mount has a script to read
  // (fieldSource); scope-wide mounts fold it into their inherited label.
  const railProvenanceKinds: RuntimeValueProvenance[] = [
    ...(groupProvenance === 'scenario_default' ? [] : ['group_override' as const]),
    'scenario_default',
    ...(focusGroup.scriptConfig ? ['script' as const] : []),
    'engine_default',
  ]
  const railProvenanceLabels: Partial<Record<RuntimeValueProvenance, string>> = {
    [groupProvenance]: groupBadgeLabel,
    ...(groupProvenance === 'scenario_default' ? {} : { scenario_default: scenarioBadgeLabel }),
    engine_default: engineBadgeLabel,
  }
  const selectCanonicalGroup = (groupId: CanonicalRuntimeGroupId, focusPaths: string[]) => {
    const destination = getCanonicalGroupDestinationForPaths(groupId, railProtocol, focusPaths, { webSocketSteps: fieldApplicable('websocket') })
    const destinationTab = SECTION_TAB[destination.section]
    const tab = destinationTab && visibleTabs.some(candidate => candidate.id === destinationTab) ? destinationTab : 'summary'
    const sub = tab === 'http_transport' ? httpSubTabForTransport(destination.httpTransportTab) : httpSubTab
    setRawActiveTab(tab)
    if (tab === 'http_transport') setRawHttpSubTab(sub)
    setRailPin({ groupId, tab, sub })
    setRailFocusPaths(focusPaths.length > 0 ? focusPaths : null)
    setRailFocusGroup(focusPaths.length === 0 && isSharedRuntimePanel(destination) ? groupId : null)
  }

  // The tab's overridden paths that no control on it shows (sub-editor fields,
  // checkbox cards, whole v1 sections), each with its own reset action. Rendered
  // last in a tab, after the tab's own field() calls have run.
  const panelOverrides = (tab: RuntimeTabId) => {
    const roots = TAB_PATH_ROOTS[tab] ?? []
    const entries = listedPaths
      .filter(path => roots.some(root => pathUnder(path, root)))
      .filter(path => !(tab === 'http_transport' && pathUnder(path, 'browser_emulation')))
      .filter(path => {
        if (tab !== 'http_transport') return true
        const location = pathUnder(path, 'browser') ? 'browser_emulation' : httpSubTabForTransport(getRuntimeFieldLocation(path, 'http')?.httpTransportTab)
        return location === httpSubTab
      })
      .filter(path => !inlinePaths.has(path) && ![...inlinePrefixes].some(prefix => pathUnder(path, prefix)))
      .map(path => ({ path, value: overrideValue(path) }))
    return <RuntimeOverridePanelList entries={entries} provenance={groupProvenance} badgeLabel={groupBadgeLabel} onReset={path => resetPaths(path)} />
  }

  const protocolField = (path: string, label: string, control: ReactNode, wide?: boolean, onReset?: () => void, ownsChildren?: boolean) => {
    if (ownsChildren) inlinePrefixes.add(path)
    return field(path, label, control, wide, onReset)
  }
  const protocolTab = (section: RuntimeProtocolSectionKey | 'websocket') => (
    <>
      {renderProtocolOverrideFields({
        section,
        effectiveAt,
        inheritedAt,
        overridden,
        overrideValue,
        edit: update => commit(update(overrides[index])),
        renderField: protocolField,
      })}
      {panelOverrides(section)}
    </>
  )

  const patchProxy = (next: Partial<NonNullable<NonNullable<ScenarioRuntimeSettingsDraft['http']>['proxy']>>) => {
    patchHttp({ proxy: next })
  }
  const tlsMaxVersionWarning = getTlsMaxVersionHttp3Warning(effectiveHttp.version, effectiveHttp.tls?.max_version, focusGroup.protocol)
  const patchTls = (next: Partial<NonNullable<NonNullable<ScenarioRuntimeSettingsDraft['http']>['tls']>>) => {
    patchHttp({ tls: next })
  }
  const patchAuth = (next: Partial<NonNullable<NonNullable<ScenarioRuntimeSettingsDraft['http']>['auth']>>) => {
    patchHttp({ auth: next })
  }

  const applyPanelAvailable = !hideApplyPanel && groups.length > 1
  return (
    <div className="scenario-subpanel" data-runtime-editor-mode="scenario" ref={editorRootRef}>
      <div className="scenario-assignment-header">
        <div>
          <h4>{title || 'Per-group runtime overrides'}</h4>
          <p>{description || 'Set runtime for one group; unset fields inherit the script default. Use “Apply to groups” to copy a group’s settings to the others.'}</p>
        </div>
        {resetAllPaths.length > 0 && !resetAllPending && (
          <button type="button" className="btn btn-sm" onClick={() => setResetAllPending(true)} data-testid="runtime-reset-all">
            Reset all to inherited
          </button>
        )}
      </div>
      {resetAllPending && resetAllPaths.length > 0 && (
        <div className="form-hint" role="group" aria-label="Reset all overrides" data-testid="runtime-reset-all-confirm">
          <p>
            Reset {resetAllPaths.length} {resetAllPaths.length === 1 ? 'override' : 'overrides'} in this layer to inherited?
            {keptRootsListed ? ' Environment variables and redaction rules are kept.' : ''}
          </p>
          <button type="button" className="btn btn-sm btn-danger" onClick={resetAll} data-testid="runtime-reset-all-confirm-button">
            Reset all
          </button>
          {' '}
          <button type="button" className="btn btn-sm" onClick={() => setResetAllPending(false)}>
            Cancel
          </button>
        </div>
      )}

      {!hideGroupSelector && groups.length > 1 && (
        <div className="scenario-browser-grid">
          <label>
            <span>Focus group</span>
            <select
              className="settings-input"
              value={index}
              onChange={event => onFocusChange(Number(event.target.value))}
              aria-label="Focus group"
            >
              {groups.map((group, groupIndex) => (
                <option key={`${group.scriptId}-${groupIndex}`} value={groupIndex}>
                  {groupLabel(group, groupIndex)}
                  {group.protocol ? ` · ${formatScriptProtocolLabel(group.protocol)}` : ''}
                </option>
              ))}
            </select>
          </label>
        </div>
      )}

      {staleSections.length > 0 && (
        <div className="form-hint" role="note" data-testid="runtime-stale-sections-notice">
          <p>
            Settings that no longer apply: {staleSections.map(section => section.label).join(', ')}.
            {' '}{focusGroup.protocol && !(applicableProtocols && applicableProtocols.length > 0) ? `This group's ${formatScriptProtocolLabel(focusGroup.protocol)} script` : 'No group in this scope'} does not use them, so they have no effect on its runs.
          </p>
          <button type="button" className="link-button" onClick={removeStaleSections} data-testid="runtime-stale-sections-remove">
            Remove settings that no longer apply
          </button>
        </div>
      )}

      <CanonicalRuntimeGroupRail
        mode="scenario"
        protocol={railProtocol}
        protocolBadgeLabel={railProtocolBadge}
        currentGroupId={railGroupId}
        onSelectGroup={selectCanonicalGroup}
        catalogFields={railCatalogFields}
        provenance={railProvenance}
        provenanceKinds={railProvenanceKinds}
        provenanceLabels={railProvenanceLabels}
      />

      <TabList className="scenario-run-settings-tabs runtime-override-tabs" role="tablist" aria-label={`${title || "Group runtime"} sections`} onKeyDown={handleTabKey}>
        {visibleTabs.map(tab => (
          <button
            key={tab.id}
            type="button"
            role="tab"
            id={`${tabPrefix}-runtime-tab-${tab.id}`}
            aria-selected={activeTab === tab.id}
            aria-controls={`${tabPrefix}-runtime-tab-panel-${tab.id}`}
            className={`scenario-run-settings-tab ${activeTab === tab.id ? 'active' : ''}`}
            onClick={() => setRawActiveTab(tab.id)} tabIndex={(activeTab === tab.id) ? 0 : -1}
          >
            {tab.label}
          </button>
        ))}
      </TabList>

      <div
        className="scenario-run-settings-tab-panel runtime-override-tab-panel"
        role="tabpanel"
        id={`${tabPrefix}-runtime-tab-panel-${activeTab}`}
        aria-labelledby={`${tabPrefix}-runtime-tab-${activeTab}`}
      >
        {activeTab === 'summary' && (
          <table className="runtime-override-summary" data-table-pagination="off">
            <thead>
              <tr>
                <th>Setting</th>
                <th>Effective value</th>
                <th>Source</th>
              <th><span className="sr-only">Actions</span></th>
              </tr>
            </thead>
            <tbody>
              {SUMMARY_FIELDS.filter(field => fieldApplicable(field)).map(field => {
                const applicable = fieldApplicable(field)
                if (!applicable) {
                  return (
                    <tr key={field} className="runtime-override-row not-applicable">
                      <td>{FIELD_LABELS[field]}</td>
                      <td colSpan={3}><span className="runtime-source-badge muted">Not applicable for {focusGroup.protocol ? formatScriptProtocolLabel(focusGroup.protocol) : 'this'} protocol</span></td>
                    </tr>
                  )
                }
                const effective = summaryField(field)
                return (
                  <tr key={field} className="runtime-override-row">
                    <td>{FIELD_LABELS[field]}</td>
                    <td>{effective.value}</td>
                    <td><span className={`runtime-source-badge source-${effective.source}`}>{summarySourceLabel(effective.source)}</span></td>
                    <td>
                      {fieldHasOverride(field) && (
                        <button type="button" className="link-button" onClick={() => clearField(field)} aria-label={`Clear ${FIELD_LABELS[field]} override`}>
                          Clear
                        </button>
                      )}
                    </td>
                  </tr>
                )
              })}
              {sectionSummaryRows.map(({ root, label }) => {
                const effective = sectionSummary(root)
                return (
                  <tr key={root} className="runtime-override-row" data-summary-section={root} data-testid={`runtime-summary-row-${root}`}>
                    <td>{label}</td>
                    <td>{effective.value}</td>
                    <td><span className={`runtime-source-badge source-${effective.source}`}>{summarySourceLabel(effective.source)}</span></td>
                    <td>
                      {overridden(root) && (
                        <button type="button" className="link-button" onClick={() => resetPaths(root)} aria-label={`Clear ${label} override`}>
                          Clear
                        </button>
                      )}
                    </td>
                  </tr>
                )
              })}
            </tbody>
          </table>
        )}

        {activeTab === 'target' && (
          <>
            {!baseURLApplicable && (
              <p className="form-hint">{baseURLOverridden
                ? 'This protocol has no base URL, so the run ignores this override. Reset it to clear it.'
                : 'This protocol has no base URL: its scripts address their own brokers, databases or hosts.'}</p>
            )}
            {(baseURLApplicable || baseURLOverridden) && <div className="scenario-browser-grid">
              {field('base_url', baseUrlLabel, (
                <label className="scenario-browser-grid-wide">
                  <span>{baseUrlLabel}</span>
                  <input
                    className="settings-input"
                    type="url"
                    value={String(overrideValue('base_url') ?? '')}
                    placeholder={inh(inheritedBaseURL)}
                    onChange={event => {
                      const value = event.target.value.trim()
                      if (value) commit(setOverrideField(overrides[index], 'base_url', value))
                      else resetPaths('base_url')
                    }}
                  />
                </label>
              ), true)}
            </div>}
            {baseURLApplicable && <p className="form-hint">Requests with relative URLs resolve against this base URL. User agent and language are under HTTP Transport → Request Defaults{browserEmulationApplicable ? '; the emulated browser identity is under Browser Emulation' : ''}.</p>}
            {panelOverrides('target')}
          </>
        )}

        {activeTab === 'think_time' && (
          <>
            <div className="scenario-browser-grid">
              {field('think_time.type', catalogLabel('think_time.type'), (
                <label>
                  <span>{catalogLabel('think_time.type')}</span>
                  <select
                    className="settings-input"
                    value={effectiveThink.ignore ? '' : canonicalThinkTimeType(draft.think_time?.type)}
                    disabled={Boolean(effectiveThink.ignore)}
                    onChange={event => {
                      const type = event.target.value
                      if (!type) {
                        resetPaths(...thinkTimeTypeResetPaths())
                        return
                      }
                      // Exponential think time samples from the exponential distribution.
                      patchThinkTime(type === 'exponential' ? { type, distribution: 'exponential' } as Partial<ThinkTimeSettings> : { type })
                    }}
                  >
                    <option value="">Inherit</option>
                    {THINK_TIME_TYPE_OPTIONS.map(option => <option key={option.value} value={option.value}>{option.label}</option>)}
                  </select>
                </label>
              ), false, () => resetPaths(...thinkTimeTypeResetPaths()))}
              {field('think_time.distribution', catalogLabel('think_time.distribution'), (
                <label>
                  <span>{catalogLabel('think_time.distribution')}</span>
                  <select
                    className="settings-input"
                    value={overridden('think_time.distribution') ? String(overrideValue('think_time.distribution') ?? '') : ''}
                    disabled={Boolean(effectiveThink.ignore)}
                    onChange={event => (event.target.value ? patchThinkTime({ distribution: event.target.value } as Partial<ThinkTimeSettings>) : resetPaths('think_time.distribution'))}
                  >
                    <option value="">Inherit ({THINK_TIME_DISTRIBUTION_OPTIONS.find(option => option.value === ((inheritedThink as { distribution?: string }).distribution || 'uniform'))?.label ?? (inheritedThink as { distribution?: string }).distribution})</option>
                    {THINK_TIME_DISTRIBUTION_OPTIONS.map(option => <option key={option.value} value={option.value}>{option.label}</option>)}
                  </select>
                </label>
              ))}
              {effectiveThink.type === 'random_percentage' && <ThinkTimePercentageInputs value={effectiveThink} disabled={Boolean(effectiveThink.ignore)} onChange={patchThinkTime} />}
              {thinkTimeUsesMean(effectiveThink.type) && field('think_time.mean_ms', catalogLabel('think_time.mean_ms'), (
                <label>
                  <span>{catalogLabel('think_time.mean_ms')}</span>
                  <input className="settings-input" type="number" min={0} value={draft.think_time?.mean_ms ?? ''} disabled={Boolean(effectiveThink.ignore)} onChange={event => patchThinkTime({ mean_ms: event.target.value === '' ? undefined : Number(event.target.value) })} placeholder={inh(inheritedThink.mean_ms)} />
                </label>
              ))}
              {thinkTimeUsesStdDeviation(effectiveThink.type) && field('think_time.std_ms', catalogLabel('think_time.std_ms'), (
                <label>
                  <span>{catalogLabel('think_time.std_ms')}</span>
                  <input className="settings-input" type="number" min={0} value={draft.think_time?.std_ms ?? ''} onChange={event => patchThinkTime({ std_ms: event.target.value === '' ? undefined : Number(event.target.value) })} placeholder={inh(inheritedThink.std_ms)} />
                </label>
              ))}
              {thinkTimeUsesBounds(effectiveThink.type) && (
                <>
                  {field('think_time.min_ms', catalogLabel('think_time.min_ms'), (
                    <label>
                      <span>{catalogLabel('think_time.min_ms')}</span>
                      <input className="settings-input" type="number" min={0} value={draft.think_time?.min_ms ?? ''} onChange={event => patchThinkTime({ min_ms: event.target.value === '' ? undefined : Number(event.target.value) })} placeholder={inh(inheritedThink.min_ms)} />
                    </label>
                  ))}
                  {field('think_time.max_ms', catalogLabel('think_time.max_ms'), (
                    <label>
                      <span>{catalogLabel('think_time.max_ms')}</span>
                      <input className="settings-input" type="number" min={0} value={draft.think_time?.max_ms ?? ''} onChange={event => patchThinkTime({ max_ms: event.target.value === '' ? undefined : Number(event.target.value) })} placeholder={inh(inheritedThink.max_ms)} />
                    </label>
                  ))}
                </>
              )}
              {field('think_time.multiplier', catalogLabel('think_time.multiplier'), (
                <ThinkTimeMultiplierInput
                  draftScope={`${draftScope ?? ''}:${index}:${focusGroup.scriptId}`}
                  label={catalogLabel('think_time.multiplier')}
                  className="settings-input"
                  value={draft.think_time?.multiplier}
                  fallbackValue=""
                  onValueChange={multiplier => patchThinkTime({ multiplier })}
                  placeholder={inh(normalizeThinkTimeMultiplier(inheritedThink.multiplier))}
                />
              ))}
              {field('think_time.limit_ms', catalogLabel('think_time.limit_ms'), (
                <label>
                  <span>{catalogLabel('think_time.limit_ms')}</span>
                  <input className="settings-input" type="number" min={0} value={draft.think_time?.limit_ms ?? ''} onChange={event => patchThinkTime({ limit_ms: event.target.value === '' ? undefined : Number(event.target.value) })} placeholder={inh(inheritedThink.limit_ms)} />
                </label>
              ))}
            </div>
            <div className="scenario-option-grid">
              <label className={`scenario-option-card ${effectiveThink.ignore ? 'selected' : ''}`}>
                <input
                  type="checkbox"
                  checked={Boolean(effectiveThink.ignore)}
                  onChange={event => patchThinkTime({ ignore: event.target.checked })}
                />
                <div><strong>Ignore think time</strong><span>Bypass scripted think times for this group.</span></div>
              </label>
            </div>
            {panelOverrides('think_time')}
          </>
        )}

        {activeTab === 'pacing' && (
          <>
            <p>TPS sets the group iteration rate, not HTTP requests per second. Open workloads schedule arrivals; closed workloads share a limiter across VUsers.</p>
            {pacingIsOpenWorkload && <p role="note" data-testid="pacing-open-workload-notice">Open workloads require TPS pacing. Change the workload model in Run Logic to choose a delay or interval mode.</p>}
            <div className="scenario-browser-grid">
              {field('pacing.type', catalogLabel('pacing.type'), (
                <label>
                  <span>{catalogLabel('pacing.type')}</span>
                  <select
                    className="settings-input"
                    value={pacingType}
                    disabled={pacingIsOpenWorkload && effectivePacingType === 'tps'}
                    onChange={event => {
                      const type = event.target.value as NonNullable<ScenarioRuntimeSettingsDraft['pacing']>['type'] | ''
                      if (type) patchPacing({ type })
                      else resetPaths(...PACING_TYPE_PATHS)
                    }}
                  >
                    <option value="">Inherit ({PACING_TYPE_OPTIONS.find(option => option.value === canonicalPacingType(inheritedPacing.type))?.label ?? inheritedPacing.type})</option>
                    {PACING_TYPE_OPTIONS.filter(option => option.value !== 'quota' || effectivePacingType === 'quota').map(option => (
                      <option key={option.value} value={option.value}>{option.label}</option>
                    ))}
                  </select>
                </label>
              ), false, () => resetPaths(...PACING_TYPE_PATHS))}
              {pacingType === 'fixed_delay' && field('pacing.delay_ms', catalogLabel('pacing.delay_ms', 'seconds'), (
                <label>
                  <span>{catalogLabel('pacing.delay_ms', 'seconds')}</span>
                  <SecondsFromMillisecondsInput className="settings-input" valueMs={draft.pacing?.delay_ms} emptyWhenUndefined onChangeMs={delayMs => patchPacing({ delay_ms: delayMs })} placeholder={formatMillisecondsAsSecondsValue(inheritedPacing.delay_ms)} />
                </label>
              ))}
              {pacingType === 'random_delay' && (
                <>
                  {field('pacing.min_delay_ms', catalogLabel('pacing.min_delay_ms', 'seconds'), (
                    <label>
                      <span>{catalogLabel('pacing.min_delay_ms', 'seconds')}</span>
                      <SecondsFromMillisecondsInput className="settings-input" valueMs={draft.pacing?.min_delay_ms} emptyWhenUndefined onChangeMs={minDelayMs => patchPacing({ min_delay_ms: minDelayMs })} placeholder={formatMillisecondsAsSecondsValue(inheritedPacing.min_delay_ms)} />
                    </label>
                  ))}
                  {field('pacing.max_delay_ms', catalogLabel('pacing.max_delay_ms', 'seconds'), (
                    <label>
                      <span>{catalogLabel('pacing.max_delay_ms', 'seconds')}</span>
                      <SecondsFromMillisecondsInput className="settings-input" valueMs={draft.pacing?.max_delay_ms} emptyWhenUndefined onChangeMs={maxDelayMs => patchPacing({ max_delay_ms: maxDelayMs })} placeholder={formatMillisecondsAsSecondsValue(inheritedPacing.max_delay_ms)} />
                    </label>
                  ))}
                </>
              )}
              {pacingType === 'fixed_interval' && field('pacing.interval_ms', catalogLabel('pacing.interval_ms', 'seconds'), (
                <label>
                  <span>{catalogLabel('pacing.interval_ms', 'seconds')}</span>
                  <SecondsFromMillisecondsInput className="settings-input" valueMs={draft.pacing?.interval_ms} emptyWhenUndefined onChangeMs={intervalMs => patchPacing({ interval_ms: intervalMs })} placeholder={formatMillisecondsAsSecondsValue(inheritedPacing.interval_ms)} />
                </label>
              ))}
              {pacingType === 'random_interval' && (
                <>
                  {field('pacing.min_interval_ms', catalogLabel('pacing.min_interval_ms', 'seconds'), (
                    <label>
                      <span>{catalogLabel('pacing.min_interval_ms', 'seconds')}</span>
                      <SecondsFromMillisecondsInput className="settings-input" valueMs={draft.pacing?.min_interval_ms} emptyWhenUndefined onChangeMs={minIntervalMs => patchPacing({ min_interval_ms: minIntervalMs })} placeholder={formatMillisecondsAsSecondsValue(inheritedPacing.min_interval_ms)} />
                    </label>
                  ))}
                  {field('pacing.max_interval_ms', catalogLabel('pacing.max_interval_ms', 'seconds'), (
                    <label>
                      <span>{catalogLabel('pacing.max_interval_ms', 'seconds')}</span>
                      <SecondsFromMillisecondsInput className="settings-input" valueMs={draft.pacing?.max_interval_ms} emptyWhenUndefined onChangeMs={maxIntervalMs => patchPacing({ max_interval_ms: maxIntervalMs })} placeholder={formatMillisecondsAsSecondsValue(inheritedPacing.max_interval_ms)} />
                    </label>
                  ))}
                </>
              )}
              {(pacingType === 'tps' || (!pacingType && effectivePacingType === 'tps')) && field('pacing.tps', catalogLabel('pacing.tps'), (
                <label>
                  <span>{catalogLabel('pacing.tps')}</span>
                  <input className="settings-input" type="number" min={0} value={draft.pacing?.tps ?? ''} onChange={event => patchPacing({ tps: event.target.value === '' ? undefined : Number(event.target.value) })} placeholder={inh(inheritedPacing.tps, '0')} />
                </label>
              ))}
            </div>
            {/* Validation checks leftover arrival settings in every pacing mode,
                so a closed workload offers to clear them whatever its mode. */}
            {!pacingIsOpenWorkload && closedWorkloadHasOpenArrivalSettings && (
              <p role="note" data-testid="pacing-open-only-settings-notice">
                Arrival process, burstiness, arrival seed and rate stages apply only to open workloads. {effectivePacingType === 'tps'
                  ? 'This closed workload paces at a constant Target TPS and ignores them.'
                  : 'This closed workload ignores them, but invalid leftover values still fail validation.'}{' '}
                <button type="button" className="btn btn-sm btn-ghost" onClick={clearOpenArrivalSettings}>Clear open-workload settings</button>
              </p>
            )}
            {!pacingIsOpenWorkload && !closedWorkloadHasOpenArrivalSettings && effectivePacingType === 'tps' && (
              <p className="form-hint" data-testid="pacing-open-only-settings-hint">
                Arrival process, arrival seed and rate stages are available when Run Logic uses the open arrival-rate workload model.
              </p>
            )}
            {pacingIsOpenWorkload && effectivePacingType === 'tps' && (
              <>
                <div className="scenario-browser-grid">
                  {field('pacing.arrival_process', catalogLabel('pacing.arrival_process'), (
                    <label>
                      <span>{catalogLabel('pacing.arrival_process')}</span>
                      <select
                        className="settings-input"
                        aria-label={catalogLabel('pacing.arrival_process')}
                        value={overridden('pacing.arrival_process') ? String(overrideValue('pacing.arrival_process') ?? '').trim().toLowerCase() : ''}
                        onChange={event => {
                          const process = event.target.value
                          if (!process) {
                            resetPaths('pacing.arrival_process')
                            return
                          }
                          // Gamma arrivals fail validation without a burstiness above 0.
                          const needsBurstiness = process === 'gamma' && !((effectivePacing.burstiness ?? 0) > 0)
                          patchPacing({ arrival_process: process, ...(needsBurstiness ? { burstiness: 1 } : {}) } as Partial<PacingSettings>)
                        }}
                      >
                        <option value="">Inherit ({ARRIVAL_PROCESS_OPTIONS.find(option => option.value === (inheritedArrivalProcess || 'uniform'))?.label ?? inheritedArrivalProcess})</option>
                        {ARRIVAL_PROCESS_OPTIONS.map(option => <option key={option.value} value={option.value}>{option.label}</option>)}
                      </select>
                    </label>
                  ))}
                  {effectiveArrivalProcess === 'gamma' && field('pacing.burstiness', catalogLabel('pacing.burstiness'), (
                    <label>
                      <span>{catalogLabel('pacing.burstiness')}</span>
                      <input
                        className="settings-input"
                        type="number"
                        min={0.1}
                        max={MAX_ARRIVAL_BURSTINESS}
                        step={0.1}
                        aria-label="Arrival burstiness"
                        value={overridden('pacing.burstiness') ? String(overrideValue('pacing.burstiness') ?? '') : ''}
                        placeholder={inh(inheritedPacingExt.burstiness, 'Required: above 0, up to 1000')}
                        onChange={event => {
                          const parsed = Number(event.target.value)
                          patchPacing({ burstiness: event.target.value === '' || !Number.isFinite(parsed) ? undefined : parsed } as Partial<PacingSettings>)
                        }}
                      />
                    </label>
                  ))}
                  {field('pacing.seed', catalogLabel('pacing.seed'), (
                    <label>
                      <span>{catalogLabel('pacing.seed')}</span>
                      <input
                        className="settings-input"
                        type="number"
                        step={1}
                        aria-label={catalogLabel('pacing.seed')}
                        value={overridden('pacing.seed') ? String(overrideValue('pacing.seed') ?? '') : ''}
                        placeholder={inh(inheritedPacingExt.seed, 'Random each run')}
                        onChange={event => {
                          // Any number, 0 included, fixes the arrival sequence.
                          const parsed = Math.trunc(Number(event.target.value))
                          patchPacing({ seed: event.target.value === '' || !Number.isFinite(parsed) ? undefined : parsed } as Partial<PacingSettings>)
                        }}
                      />
                    </label>
                  ))}
                </div>
                {field('pacing.rate_stages', catalogLabel('pacing.rate_stages'), (
                  <div className="runtime-override-kv-table" role="group" aria-label={catalogLabel('pacing.rate_stages')} data-testid="pacing-rate-stages-editor">
                    <span>{catalogLabel('pacing.rate_stages')}</span>
                    {(effectivePacing.rate_stages ?? []).map((stage, stageIndex) => (
                      <div key={stageIndex} className="runtime-override-kv-row">
                        <input className="settings-input" type="number" min={1} max={3600} aria-label={`Rate stage ${stageIndex + 1} duration`} placeholder="Duration (s)" value={stage.duration_seconds ?? ''} onChange={event => patchRateStage(stageIndex, { duration_seconds: event.target.value === '' ? undefined : Math.min(3600, Math.max(1, Number(event.target.value) || 1)) })} />
                        <input className="settings-input" type="number" min={0} step={0.1} aria-label={`Rate stage ${stageIndex + 1} target TPS`} placeholder="Target TPS" value={stage.target_tps ?? ''} onChange={event => patchRateStage(stageIndex, { target_tps: event.target.value === '' ? undefined : Math.max(0, Number(event.target.value) || 0) })} />
                        <input className="settings-input" type="number" min={0} step={0.1} aria-label={`Rate stage ${stageIndex + 1} end TPS`} placeholder="End TPS (optional)" value={stage.end_tps ?? ''} onChange={event => patchRateStage(stageIndex, { end_tps: event.target.value === '' ? undefined : Math.max(0, Number(event.target.value) || 0) })} />
                        <button type="button" className="btn btn-sm btn-ghost" aria-label={`Remove rate stage ${stageIndex + 1}`} onClick={() => writeRateStages((effectivePacing.rate_stages ?? []).filter((_, position) => position !== stageIndex))}>Remove</button>
                      </div>
                    ))}
                    <div>
                      <button type="button" className="btn btn-sm btn-secondary" onClick={() => writeRateStages([...(effectivePacing.rate_stages ?? []), { duration_seconds: 30, target_tps: effectivePacing.tps ?? 10 }])}>Add rate stage</button>
                    </div>
                  </div>
                ), true)}
              </>
            )}
            {showQuotaEditor && (
              <div className="runtime-override-kv-table" data-testid="pacing-quota-editor">
                <h5>LLM request quota</h5>
                <p>Applies in every pacing mode, and only to LLM actions: llm_request steps and HTTP steps marked with params.llm, llm_dialect or stream_profile.</p>
                <div className="scenario-browser-grid">
                  {QUOTA_NUMBER_FIELDS.map(([leaf, label, max]) => field(`pacing.quota.${leaf}`, label, (
                    <label>
                      <span>{label}</span>
                      <input
                        className="settings-input"
                        type="number"
                        min={0}
                        max={max}
                        step={leaf === 'headroom_ratio' ? 0.05 : 1}
                        value={overridden(`pacing.quota.${leaf}`) ? String(overrideValue(`pacing.quota.${leaf}`) ?? '') : ''}
                        placeholder={inh(inheritedPacingExt.quota?.[leaf])}
                        onChange={event => {
                          const parsed = Number(event.target.value)
                          const value = event.target.value === '' || !Number.isFinite(parsed) ? undefined : Math.min(max ?? Infinity, Math.max(0, parsed))
                          editSection('pacing', { quota: { [leaf]: value } })
                        }}
                      />
                    </label>
                  )))}
                  {field('pacing.quota.adaptive_aimd', catalogLabel('pacing.quota.adaptive_aimd'), (
                    <TriStateOverrideSelect
                      label={catalogLabel('pacing.quota.adaptive_aimd')}
                      value={boolOverride('pacing.quota.adaptive_aimd')}
                      inheritedValue={triInherited('pacing.quota.adaptive_aimd', Boolean(inheritedPacingExt.quota?.adaptive_aimd), Boolean(effectivePacing.quota?.adaptive_aimd))}
                      onChange={next => editSection('pacing', { quota: { adaptive_aimd: next } })}
                    />
                  ))}
                </div>
              </div>
            )}
            {panelOverrides('pacing')}
          </>
        )}

        {activeTab === 'run_logic' && (
          <>
            <div className="scenario-browser-grid">
              {field('run_logic.iterations', catalogLabel('run_logic.iterations'), (
                <label>
                  <span>{catalogLabel('run_logic.iterations')}</span>
                  <input
                    className="settings-input"
                    type="number"
                    min={0}
                    value={draft.run_logic?.iterations ?? draft.iterations ?? ''}
                    onChange={event => patchRunLogic({ iterations: event.target.value === '' ? undefined : Number(event.target.value) })}
                    placeholder={inh(inheritedIterations, 'Duration-driven')}
                  />
                </label>
              ))}
              {field('run_logic.auto_transactions', catalogLabel('run_logic.auto_transactions'), (
                <label>
                  <span>{catalogLabel('run_logic.auto_transactions')}</span>
                  <select className="settings-input" value={draft.run_logic?.auto_transactions ?? draft.auto_transactions ?? ''} onChange={event => patchRunLogic({ auto_transactions: event.target.value || undefined })}>
                    <option value="">Inherit</option>
                    <option value="none">None</option>
                    <option value="per_action">Per action</option>
                    <option value="per_iteration">Per iteration</option>
                  </select>
                </label>
              ))}
              {field('run_logic.workload_model', catalogLabel('run_logic.workload_model'), (
                <label>
                  <span>{catalogLabel('run_logic.workload_model')}</span>
                  <select className="settings-input" value={draft.run_logic?.workload_model || ''} onChange={event => setWorkloadModel(event.target.value || undefined)}>
                    <option value="">Inherit</option>
                    <option value="closed">Closed</option>
                    <option value="open">Open</option>
                  </select>
                </label>
              ))}
              {pacingIsOpenWorkload && field('run_logic.max_in_flight', catalogLabel('run_logic.max_in_flight'), (
                <label>
                  <span>{catalogLabel('run_logic.max_in_flight')}</span>
                  <input
                    className="settings-input"
                    type="number"
                    min={0}
                    value={overridden('run_logic.max_in_flight') ? String(overrideValue('run_logic.max_in_flight') ?? '') : ''}
                    placeholder={inh(inheritedRunLogic.max_in_flight, '0 (engine-derived limit)')}
                    onChange={event => patchRunLogic({ max_in_flight: event.target.value === '' ? undefined : Math.max(0, Math.trunc(Number(event.target.value) || 0)) })}
                  />
                </label>
              ))}
              {field('run_logic.termination_mode', catalogLabel('run_logic.termination_mode'), (
                <label>
                  <span>{catalogLabel('run_logic.termination_mode')}</span>
                  <select
                    className="settings-input"
                    aria-label={catalogLabel('run_logic.termination_mode')}
                    value={overridden('run_logic.termination_mode') ? String(overrideValue('run_logic.termination_mode') ?? '') : ''}
                    onChange={event => patchRunLogic({ termination_mode: (event.target.value || undefined) as RunLogicSettings['termination_mode'] })}
                  >
                    <option value="">Inherit ({TERMINATION_MODE_OPTIONS.find(option => option.value === (inheritedRunLogic.termination_mode || 'duration'))?.label ?? inheritedRunLogic.termination_mode})</option>
                    {TERMINATION_MODE_OPTIONS.map(option => <option key={option.value} value={option.value}>{option.label}</option>)}
                  </select>
                </label>
              ))}
              {field('run_logic.block_scheduling', catalogLabel('run_logic.block_scheduling'), (
                <div data-testid="run-logic-block-scheduling-preserved">
                  <span>{catalogLabel('run_logic.block_scheduling')}</span>
                  <p className="import-setting-value">{String(effectiveAt('run_logic.block_scheduling') || 'sequential')}</p>
                  <p className="form-hint">Preserved from the script&apos;s source. It does not change execution order: run logic blocks set the order.</p>
                  {javaVuserApplicable && String(effectiveAt('run_logic.block_scheduling') || 'sequential') !== 'sequential' && (
                    <>
                      <p className="form-hint">On Java VUsers a value other than sequential turns off shared-JVM pooling.</p>
                      <button type="button" className="link-button" onClick={() => patchRunLogic({ block_scheduling: 'sequential' })}>Set to sequential</button>
                    </>
                  )}
                </div>
              ))}
              {field('run_logic.global_iterations', catalogLabel('run_logic.global_iterations'), (
                <label>
                  <span>{catalogLabel('run_logic.global_iterations')}</span>
                  <input className="settings-input" type="number" min={0} value={draft.run_logic?.global_iterations ?? ''} onChange={event => patchRunLogic({ global_iterations: event.target.value === '' ? undefined : Number(event.target.value) })} placeholder={inh(inheritedRunLogic.global_iterations)} />
                </label>
              ))}
              {field('run_logic.max_transactions', catalogLabel('run_logic.max_transactions'), (
                <label>
                  <span>{catalogLabel('run_logic.max_transactions')}</span>
                  <input className="settings-input" type="number" min={0} value={draft.run_logic?.max_transactions ?? ''} onChange={event => patchRunLogic({ max_transactions: event.target.value === '' ? undefined : Number(event.target.value) })} placeholder={inh(inheritedRunLogic.max_transactions)} />
                </label>
              ))}
              {field('run_logic.action_sequence', catalogLabel('run_logic.action_sequence'), (
                <div data-testid="run-logic-action-sequence-preserved">
                  <span>{catalogLabel('run_logic.action_sequence')}</span>
                  <p className="import-setting-value">{(effectiveAt('run_logic.action_sequence') as string[] | undefined)?.join(', ') || 'Not set'}</p>
                  <p className="form-hint">
                    Preserved from the script&apos;s source. It does not change execution order.
                    {javaVuserApplicable ? ' On Java VUsers a non-empty sequence turns off shared-JVM pooling.' : ''}
                  </p>
                </div>
              ))}
            </div>
            {effectiveRunLogic.termination_mode === 'iterations' && (
              <p className="form-hint" data-testid="run-logic-termination-iterations-hint">
                Iteration termination needs positive per-VUser iterations, the closed workload model, and no global iterations or max transactions. This group's VUsers stop after their iterations; the run itself ends by the scenario's own termination setting.
              </p>
            )}
            {field('run_logic.blocks', catalogLabel('run_logic.blocks'), (
              <div className="runtime-override-kv-table" data-testid="run-logic-blocks-summary">
                <span>{catalogLabel('run_logic.blocks')}</span>
                {(effectiveRunLogic.blocks ?? []).length === 0
                  ? <p className="form-hint">No run logic blocks; iterations follow the action sequence.</p>
                  : (
                    <ul>
                      {(effectiveRunLogic.blocks ?? []).map((block, blockIndex) => (
                        <li key={blockIndex}>{block.name || `Block ${blockIndex + 1}`} · {block.mode || 'sequential'}{block.iterations ? ` · ${block.iterations} iterations` : ''} · {block.children.length} {block.children.length === 1 ? 'step' : 'steps'}</li>
                      ))}
                    </ul>
                  )}
                <p className="form-hint">Run logic blocks are read-only here; edit them in the script&apos;s Run Logic.</p>
              </div>
            ), true)}
            {panelOverrides('run_logic')}
          </>
        )}

        {activeTab === 'error_handling' && (
          <>
            {fieldApplicable('results') && exchangeCaptureApplicable && <MessageDetailFields value={draft.results?.message_detail ?? inheritedOverride?.results?.message_detail} onChange={value => (value === undefined ? resetPaths('results.message_detail') : commit(setOverrideField(overrides[index], 'results.message_detail', value)))} />}
            {fieldApplicable('results') && <PropertyAnalyticsFields value={draft.results?.property_analytics ?? inheritedOverride?.results?.property_analytics} onChange={value => (value === undefined ? resetPaths('results.property_analytics') : commit(setOverrideField(overrides[index], 'results.property_analytics', value)))} />}
            <div className="scenario-browser-grid">
              {field('error_handling.continue_on_error', catalogLabel('error_handling.continue_on_error'), (
                <TriStateOverrideSelect
                  label={catalogLabel('error_handling.continue_on_error')}
                  value={boolOverride('error_handling.continue_on_error')}
                  // Inside a scenario continue-on-error is on unless a layer disables it.
                  inheritedValue={triInherited('error_handling.continue_on_error', explicitInheritedContinueOnError ?? true, effectiveError.continue_on_error ?? true)}
                  onChange={next => (next === undefined ? resetPaths('error_handling.continue_on_error') : patchErrorHandling({ continue_on_error: next }))}
                />
              ))}
              {field('error_handling.fail_transaction_on_error_message', catalogLabel('error_handling.fail_transaction_on_error_message'), (
                <TriStateOverrideSelect
                  label={catalogLabel('error_handling.fail_transaction_on_error_message')}
                  value={boolOverride('error_handling.fail_transaction_on_error_message')}
                  inheritedValue={triInherited('error_handling.fail_transaction_on_error_message', Boolean(inheritedError.fail_transaction_on_error_message), Boolean(effectiveError.fail_transaction_on_error_message))}
                  onChange={next => patchErrorHandling({ fail_transaction_on_error_message: next })}
                />
              ))}
            </div>
            <div className="scenario-option-grid">
              <label className={`scenario-option-card ${effectiveError.snapshot_on_error ? 'selected' : ''}`}>
                <input type="checkbox" checked={effectiveError.snapshot_on_error ?? false} onChange={event => patchErrorHandling({ snapshot_on_error: event.target.checked })} />
                <div><strong>Snapshot on error</strong><span>Capture diagnostics when a step fails.</span></div>
              </label>
            </div>
            <div className="scenario-browser-grid">
              {field('log.level', catalogLabel('log.level'), (
                <label>
                  <span>{catalogLabel('log.level')}</span>
                  <select className="settings-input" value={draft.log?.level ?? draft.log_level ?? ''} onChange={event => patchLog({ level: event.target.value || undefined })}>
                    <option value="">Inherit</option>
                    {LOG_LEVEL_OPTIONS.map(option => <option key={option.value} value={option.value}>{option.label}</option>)}
                  </select>
                </label>
              ))}
              {field('error_handling.max_retries', catalogLabel('error_handling.max_retries'), (
                <label>
                  <span>{catalogLabel('error_handling.max_retries')}</span>
                  <input
                    className="settings-input"
                    type="number"
                    min={0}
                    value={draft.max_retries ?? ''}
                    onChange={event => patchErrorHandling({ max_retries: event.target.value === '' ? undefined : Number(event.target.value) })}
                    placeholder={inh(inheritedError.max_retries, '0')}
                  />
                </label>
              ))}
              {field('error_handling.retry_delay_ms', catalogLabel('error_handling.retry_delay_ms'), (
                <label>
                  <span>{catalogLabel('error_handling.retry_delay_ms')}</span>
                  <input
                    className="settings-input"
                    type="number"
                    min={0}
                    value={draft.retry_delay_ms ?? ''}
                    onChange={event => patchErrorHandling({ retry_delay_ms: event.target.value === '' ? undefined : Number(event.target.value) })}
                    placeholder={inh(inheritedError.retry_delay_ms)}
                  />
                </label>
              ))}
              {field('error_handling.retry_backoff', catalogLabel('error_handling.retry_backoff'), (
                <label>
                  <span>{catalogLabel('error_handling.retry_backoff')}</span>
                  <select
                    className="settings-input"
                    value={draft.retry_backoff || ''}
                    onChange={event => patchErrorHandling({ retry_backoff: event.target.value || undefined })}
                  >
                    <option value="">Inherit</option>
                    {RETRY_BACKOFF_OPTIONS.map(option => <option key={option.value} value={option.value}>{option.label}</option>)}
                  </select>
                </label>
              ))}
              {field('error_handling.honor_retry_after', catalogLabel('error_handling.honor_retry_after'), (
                <TriStateOverrideSelect
                  label={catalogLabel('error_handling.honor_retry_after')}
                  value={boolOverride('error_handling.honor_retry_after')}
                  inheritedValue={triInherited('error_handling.honor_retry_after', Boolean(inheritedError.honor_retry_after), Boolean(effectiveError.honor_retry_after))}
                  onChange={next => patchErrorHandling({ honor_retry_after: next })}
                />
              ))}
              {field('error_handling.retry_after_max_ms', catalogLabel('error_handling.retry_after_max_ms'), (
                <label>
                  <span>{catalogLabel('error_handling.retry_after_max_ms')}</span>
                  <input
                    className="settings-input"
                    type="number"
                    min={0}
                    value={overridden('error_handling.retry_after_max_ms') ? String(overrideValue('error_handling.retry_after_max_ms') ?? '') : ''}
                    onChange={event => patchErrorHandling({ retry_after_max_ms: event.target.value === '' ? undefined : Math.max(0, Number(event.target.value) || 0) })}
                    placeholder={inh(inheritedError.retry_after_max_ms)}
                  />
                </label>
              ))}
              {field('error_handling.retry_on', catalogLabel('error_handling.retry_on'), (
                <fieldset className="runtime-override-checkbox-row" aria-label={catalogLabel('error_handling.retry_on')}>
                  <legend>{catalogLabel('error_handling.retry_on')}</legend>
                  <label>
                    <input
                      type="checkbox"
                      aria-label="Any error (no filter)"
                      checked={retryOnAnyError}
                      // Leaving 'Any error' means ticking a specific condition.
                      disabled={retryOnAnyError}
                      onChange={event => { if (event.target.checked) writeRetryOn([]) }}
                    />
                    <span>Any error (no filter)</span>
                  </label>
                  {RETRY_ON_OPTIONS.map(option => {
                    const checked = effectiveRetryOn.includes(option.value)
                    const onlyCondition = checked && effectiveRetryOn.length === 1
                    return (
                      <label key={option.value}>
                        <input
                          type="checkbox"
                          checked={checked}
                          disabled={onlyCondition}
                          title={onlyCondition ? 'Choose Any error (no filter) to retry on every error' : undefined}
                          onChange={event => toggleRetryOn(option.value, event.target.checked)}
                        />
                        <span>{option.label}</span>
                      </label>
                    )
                  })}
                  <p className="form-hint" data-testid="retry-on-hint">
                    No ticked condition means no filter: every failed step is retried, including 4xx and assertion failures. To stop retries, set Max retries to 0.
                  </p>
                </fieldset>
              ), true)}
              {field('log.max_response_bytes', catalogLabel('log.max_response_bytes'), (
                <label>
                  <span>{catalogLabel('log.max_response_bytes')}</span>
                  <input
                    className="settings-input"
                    type="number"
                    min={0}
                    max={LOG_MAX_RESPONSE_BYTES}
                    value={overridden('log.max_response_bytes') ? String(overrideValue('log.max_response_bytes') ?? '') : ''}
                    onChange={event => patchLog({ max_response_bytes: event.target.value === '' ? undefined : Math.min(LOG_MAX_RESPONSE_BYTES, Math.max(0, Math.trunc(Number(event.target.value) || 0))) })}
                    placeholder={inh(inheritedLog.max_response_bytes)}
                  />
                </label>
              ))}
            </div>
            <div className="scenario-option-grid">
              <label><span>Error history buffer (bytes)</span><input type="number" min={0} max={1048576} value={effectiveLog.error_buffer_bytes ?? ''} placeholder="102400 by default" onChange={event => patchLog({ error_buffer_bytes: event.target.value === '' ? undefined : Number(event.target.value) })} /></label>
              <label className={`scenario-option-card ${effectiveLog.on_error_only ? 'selected' : ''}`}>
                <input type="checkbox" checked={Boolean(effectiveLog.on_error_only)} onChange={event => patchLog({ on_error_only: event.target.checked })} />
                <div><strong>Extended logging on error only</strong><span>Use extended logging only when a step fails.</span></div>
              </label>
              {/* Defaults OFF: an absent value reads as unchecked. Governs run output only — the script keeps
                  its literal credential values either way. */}
              <label className={`scenario-option-card ${effectiveLog.redact_run_evidence ? 'selected' : ''}`}>
                <input type="checkbox" checked={Boolean(effectiveLog.redact_run_evidence)} onChange={event => patchLog({ redact_run_evidence: event.target.checked })} />
                <div><strong>{RUN_EVIDENCE_REDACTION_LABEL}</strong><span>{RUN_EVIDENCE_REDACTION_NOTE}</span></div>
              </label>
              <label className={`scenario-option-card ${effectiveLog.extended_options?.includes('parameter_substitution') ? 'selected' : ''}`}>
                <input type="checkbox" checked={Boolean(effectiveLog.extended_options?.includes('parameter_substitution'))} onChange={event => toggleLogOption('parameter_substitution', event.target.checked)} />
                <div><strong>Parameter substitution</strong><span>Log each parameter substitution.</span></div>
              </label>
              <label className={`scenario-option-card ${effectiveLog.extended_options?.includes('data_returned') ? 'selected' : ''}`}>
                <input type="checkbox" checked={Boolean(effectiveLog.extended_options?.includes('data_returned'))} onChange={event => toggleLogOption('data_returned', event.target.checked)} />
                <div><strong>Data returned</strong><span>Log the data returned by the server.</span></div>
              </label>
              <label className={`scenario-option-card ${effectiveLog.extended_options?.includes('advanced_trace') ? 'selected' : ''}`}>
                <input type="checkbox" checked={Boolean(effectiveLog.extended_options?.includes('advanced_trace'))} onChange={event => toggleLogOption('advanced_trace', event.target.checked)} />
                <div><strong>Advanced trace</strong><span>Capture DNS/connect/TLS/TTFB timings, socket reuse, TLS cipher/ALPN, compression ratios, and cookie counts.</span></div>
              </label>
            </div>
            {panelOverrides('error_handling')}
          </>
        )}

        {activeTab === 'http_transport' && (
          <>
            <div className="http-settings-persistent-summary" role="status">
              <strong>Effective HTTP settings</strong>
              <span>{formatHTTPSettingsSummary(
                httpSettingsValue,
                Boolean(effectiveBrowserEmulation.cache?.new_user_each_iteration),
              )}</span>
              <span className="http-setting-origin">{httpOriginLabel}</span>
            </div>
            <label className="http-transport-mobile-select">
              <span>HTTP settings group</span>
              <select value={httpSubTab} onChange={event => setRawHttpSubTab(event.target.value as HttpSubTabId)}>
                {visibleHttpSubTabs.map(st => <option value={st.id} key={st.id}>{st.label}</option>)}
              </select>
            </label>
            <TabList className="http-transport-tabs" role="tablist" aria-label="HTTP transport sections" onKeyDown={handleTabKey}>
              {visibleHttpSubTabs.map(st => (
                <button
                  key={st.id}
                  type="button"
                  role="tab"
                  aria-selected={httpSubTab === st.id}
                  className={`http-transport-tab ${httpSubTab === st.id ? 'active' : ''}`}
                  onClick={() => setRawHttpSubTab(st.id)} tabIndex={(httpSubTab === st.id) ? 0 : -1}
                >
                  <span>{st.label}</span>
                  {st.id === 'request_defaults' && (
                    <>
                      <span className="http-tab-count">{countHTTPDefaultHeaders(httpSettingsValue)}</span>
                      {requestDefaultErrorCount > 0 && <span className="http-tab-error" aria-label={`${requestDefaultErrorCount} request default errors`}>{requestDefaultErrorCount} errors</span>}
                    </>
                  )}
                  {st.id === 'session_cache' && (
                    <>
                      <span className="http-tab-count">{countPinnedCookies(httpSettingsValue)}</span>
                      {pinnedCookieErrorCount > 0 && <span className="http-tab-error" aria-label={`${pinnedCookieErrorCount} pinned cookie errors`}>{pinnedCookieErrorCount} errors</span>}
                    </>
                  )}
                </button>
              ))}
            </TabList>

            <div className="http-transport-tab-panel">
              {httpSubTab === 'request_defaults' && (
                <HttpRequestDefaultsEditor
                  actions={focusGroup.scriptActions}
                  newUserEachIteration={Boolean(effectiveBrowserEmulation.cache?.new_user_each_iteration)}
                  onChange={patchHTTPSettings}
                  onNewUserEachIterationChange={enabled => patchBrowserEmulation({ cache: { new_user_each_iteration: enabled } })}
                  originLabel={httpOriginLabel}
                  hideBooleanPolicyControls
                  section="request"
                  value={httpSettingsValue}
                />
              )}
              {httpSubTab === 'request_defaults' && (
                <div className="scenario-browser-grid" aria-label="Trace context overrides">
                  {field('http.traceparent', catalogLabel('http.traceparent'), (
                    <TriStateOverrideSelect label={catalogLabel('http.traceparent')} value={boolOverride('http.traceparent')} inheritedValue={triInherited('http.traceparent', inheritedHttp.traceparent !== false, effectiveHttp.traceparent !== false)} enabledLabel="Generate / propagate" disabledLabel="Disabled" onChange={next => patchHttp({ traceparent: next })} />
                  ))}
                  {field('http.traceparent_sampled', catalogLabel('http.traceparent_sampled'), (
                    <TriStateOverrideSelect label={catalogLabel('http.traceparent_sampled')} value={boolOverride('http.traceparent_sampled')} inheritedValue={triInherited('http.traceparent_sampled', inheritedHttp.traceparent_sampled !== false, effectiveHttp.traceparent_sampled !== false)} enabledLabel="Sampled" disabledLabel="Not sampled" onChange={next => patchHttp({ traceparent_sampled: next })} />
                  ))}
                </div>
              )}

              {httpSubTab === 'session_cache' && (
                <>
                <HttpRequestDefaultsEditor
                  actions={focusGroup.scriptActions}
                  newUserEachIteration={Boolean(effectiveBrowserEmulation.cache?.new_user_each_iteration)}
                  onChange={patchHTTPSettings}
                  onNewUserEachIterationChange={enabled => patchBrowserEmulation({ cache: { new_user_each_iteration: enabled } })}
                  originLabel={draft.http ? groupBadgeLabel : 'Inherited'}
                  hideBooleanPolicyControls
                  section="session"
                  value={httpSettingsValue}
                />
                <div className="scenario-browser-grid" aria-label="Cookie jar and cache overrides">
                  {field('http.cookies_enabled', catalogLabel('http.cookies_enabled'), (
                    <TriStateOverrideSelect label={catalogLabel('http.cookies_enabled')} value={boolOverride('http.cookies_enabled')} inheritedValue={triInherited('http.cookies_enabled', inheritedHttp.cookies_enabled !== false, effectiveHttp.cookies_enabled !== false)} onChange={next => patchHttp({ cookies_enabled: next })} />
                  ))}
                  {field('http.clear_cookies_per_iteration', catalogLabel('http.clear_cookies_per_iteration'), (
                    <TriStateOverrideSelect label={catalogLabel('http.clear_cookies_per_iteration')} value={boolOverride('http.clear_cookies_per_iteration')} inheritedValue={triInherited('http.clear_cookies_per_iteration', Boolean(inheritedHttp.clear_cookies_per_iteration), Boolean(effectiveHttp.clear_cookies_per_iteration))} disabled={Boolean(effectiveBrowserEmulation.cache?.new_user_each_iteration)} onChange={next => patchHttp({ clear_cookies_per_iteration: next })} />
                  ))}
                  {field('http.cache_enabled', catalogLabel('http.cache_enabled'), (
                    <TriStateOverrideSelect
                      label={catalogLabel('http.cache_enabled')}
                      value={boolOverride('browser_emulation.cache.simulate_cache') ?? boolOverride('http.cache_enabled')}
                      inheritedValue={triInherited([...HTTP_CACHE_PATHS], Boolean(inheritedBrowserEmulation.cache?.simulate_cache ?? inheritedHttp.cache_enabled), Boolean(effectiveBrowserEmulation.cache?.simulate_cache ?? effectiveHttp.cache_enabled))}
                      onChange={next => (next === undefined ? resetPaths(...HTTP_CACHE_PATHS) : patchHTTPSettings({ cache_enabled: next }))}
                    />
                  ), false, () => resetPaths(...HTTP_CACHE_PATHS), [HTTP_CACHE_PATHS[1]])}
                </div>
                <div className="scenario-browser-grid"><HTTPReplayPolicyFields section="session" value={draft.http} inherited={inheritedHttp} onChange={patchHttp} /></div>
                </>
              )}

              {httpSubTab === 'timeouts' && (
                <div className="scenario-browser-grid">
                  <HTTPReplayPolicyFields section="timeouts" value={draft.http} inherited={inheritedHttp} onChange={patchHttp} />
                  <p className="form-hint full-width">Timeouts are at least 1 ms; clearing a timeout (or entering 0) returns it to the inherited value.</p>
                  {field('http.connect_timeout_ms', catalogLabel('http.connect_timeout_ms'), <label><span>{catalogLabel('http.connect_timeout_ms')}</span><input className="settings-input" type="number" min={1} max={MAX_HTTP_TIMEOUT_MS} step={1} value={draft.http?.connect_timeout_ms || ''} onChange={event => patchHttp({ connect_timeout_ms: timeoutPatchValue(event.target.value) })} placeholder={overridden('http.connect_timeout_ms') && !draft.http?.connect_timeout_ms ? 'Engine default' : inh(inheritedHttp.connect_timeout_ms)} /></label>)}
                  {field('http.request_timeout_ms', catalogLabel('http.request_timeout_ms'), <label><span>{catalogLabel('http.request_timeout_ms')}</span><input className="settings-input" type="number" min={1} max={MAX_HTTP_TIMEOUT_MS} step={1} value={draft.http?.request_timeout_ms || ''} onChange={event => patchHttp({ request_timeout_ms: timeoutPatchValue(event.target.value) })} placeholder={overridden('http.request_timeout_ms') && !draft.http?.request_timeout_ms ? 'Engine default' : inh(inheritedHttp.request_timeout_ms)} /></label>)}
                  {field('http.tls_timeout_ms', catalogLabel('http.tls_timeout_ms'), <label><span>{catalogLabel('http.tls_timeout_ms')}</span><input className="settings-input" type="number" min={1} max={MAX_HTTP_TIMEOUT_MS} step={1} value={draft.http?.tls_timeout_ms || ''} onChange={event => patchHttp({ tls_timeout_ms: timeoutPatchValue(event.target.value) })} placeholder={overridden('http.tls_timeout_ms') && !draft.http?.tls_timeout_ms ? 'Engine default' : inh(inheritedHttp.tls_timeout_ms)} /></label>)}
                  {field('http.idle_timeout_ms', catalogLabel('http.idle_timeout_ms'), <label><span>{catalogLabel('http.idle_timeout_ms')}</span><input className="settings-input" type="number" min={1} max={MAX_HTTP_TIMEOUT_MS} step={1} value={draft.http?.idle_timeout_ms || ''} onChange={event => patchHttp({ idle_timeout_ms: timeoutPatchValue(event.target.value) })} placeholder={overridden('http.idle_timeout_ms') && !draft.http?.idle_timeout_ms ? 'Engine default' : inh(inheritedHttp.idle_timeout_ms)} /></label>)}
                </div>
              )}

              {httpSubTab === 'connection' && (
                <div className="scenario-browser-grid">
                  <HTTPReplayPolicyFields section="connection" value={draft.http} inherited={inheritedHttp} onChange={patchHttp} />
                  {field('http.version', catalogLabel('http.version'), (
                    <label>
                      <span>{catalogLabel('http.version')}</span>
                      <select className="settings-input" value={overridden('http.version') && !draft.http?.version ? EXPLICIT_EMPTY_OPTION : draft.http?.version || ''} onChange={event => (event.target.value === EXPLICIT_EMPTY_OPTION ? commit(setOverrideField(overrides[index], 'http.version', '')) : patchHttp({ version: event.target.value || undefined }))}>
                        <option value="">{inheritLabel(inheritedHttp.version ? formatHTTPVersion(inheritedHttp.version) : undefined)}</option>
                        <option value={EXPLICIT_EMPTY_OPTION}>{HTTP_VERSION_OPTIONS[0].label}</option>
                        {HTTP_VERSION_OPTIONS.slice(1).map(option => (
                          <option key={option.value} value={option.value}>{option.label}</option>
                        ))}
                      </select>
                    </label>
                  ))}
                  {http3PolicyIssues(effectiveHttp.version, { http: effectiveHttp, web: effectiveWebRuntimeForHTTP3, target: focusGroup.scriptConfig?.base_url }).map(issue => <p key={issue} className="http3-policy-issue" role="alert">{issue}</p>)}
                  <div className="form-hint">
                    Inherit uses the next configured layer; an effective empty value auto-negotiates. Explicit versions are exact, and required HTTP/2 never falls back to HTTP/1.1.
                    <HTTP3ExecutionNote policy={effectiveHttp.version} />
                  </div>
                  <HTTPQUICSettingsFields value={draft.http?.quic} inherited={inheritedHttp.quic}
                    disabledReason={quicPanelDisabledReason(effectiveHttp, effectiveWebRuntimeForHTTP3)}
                    onChange={patch => patchQuic(patch as Record<string, unknown>)} />
                  {field('http.max_conns_per_host', catalogLabel('http.max_conns_per_host'), <label><span>{catalogLabel('http.max_conns_per_host')}</span><input className="settings-input" type="number" min={0} max={MAX_HTTP_CONNS_PER_HOST} value={draft.http?.max_conns_per_host ?? ''} onChange={event => patchHttp({ max_conns_per_host: event.target.value === '' ? undefined : Number(event.target.value) })} placeholder={inh(inheritedHttp.max_conns_per_host)} /></label>)}
                  {field('http.max_idle_conns', catalogLabel('http.max_idle_conns'), <label><span>{catalogLabel('http.max_idle_conns')}</span><input className="settings-input" type="number" min={0} value={draft.http?.max_idle_conns ?? ''} onChange={event => patchHttp({ max_idle_conns: event.target.value === '' ? undefined : Number(event.target.value) })} placeholder={inh(inheritedHttp.max_idle_conns)} /></label>)}
                  {field('http.max_redirects', catalogLabel('http.max_redirects'), <label><span>{catalogLabel('http.max_redirects')}</span><input className="settings-input" type="number" min={0} max={MAX_HTTP_REDIRECTS} value={draft.http?.max_redirects ?? ''} onChange={event => patchHttp({ max_redirects: event.target.value === '' ? undefined : Number(event.target.value) })} placeholder={inh(inheritedHttp.max_redirects)} /></label>)}
                  {field('http.keep_alive', catalogLabel('http.keep_alive'), (
                    <TriStateOverrideSelect label={catalogLabel('http.keep_alive')} value={boolOverride('http.keep_alive')} inheritedValue={triInherited('http.keep_alive', inheritedHttp.keep_alive !== false, effectiveHttp.keep_alive !== false)} onChange={next => patchHttp({ keep_alive: next })} />
                  ))}
                  <details className="http-advanced-options">
                    <summary>Advanced connection guidance</summary>
                    <p>Connection-specific headers require exact HTTP/1.1. Unsupported imported socket options remain review-only compatibility metadata.</p>
                  </details>
                  <SocketCompatibilityPanel
                    additionalAttributes={effectiveSocketAttributes}
                    originLabel={webOriginLabel}
                  />
                </div>
              )}

              {httpSubTab === 'tls' && (
                <>
                  <div className="scenario-browser-grid">
                    {field('http.tls.min_version', catalogLabel('http.tls.min_version'), (
                      <label>
                        <span>{catalogLabel('http.tls.min_version')}</span>
                        <select className="settings-input" value={draft.http?.tls?.min_version || ''} onChange={event => patchTls({ min_version: event.target.value || undefined })}>
                          <option value="">{inheritOptionLabel(TLS_VERSION_OPTIONS, inheritedHttp.tls?.min_version)}</option>
                          {TLS_VERSION_OPTIONS.map(option => <option key={option.value} value={option.value}>{option.label}</option>)}
                        </select>
                      </label>
                    ))}
                    {field('http.tls.max_version', catalogLabel('http.tls.max_version'), (
                      <label>
                        <span>{catalogLabel('http.tls.max_version')}</span>
                        <select className="settings-input" value={overridden('http.tls.max_version') ? String(overrideValue('http.tls.max_version') ?? '') : ''} onChange={event => patchTls({ max_version: event.target.value || undefined })}>
                          <option value="">{inheritOptionLabel(TLS_VERSION_OPTIONS, inheritedHttp.tls?.max_version)}</option>
                          {TLS_VERSION_OPTIONS.map(option => <option key={option.value} value={option.value}>{option.label}</option>)}
                        </select>
                      </label>
                    ))}
                    {tlsMaxVersionWarning && <p className="http3-policy-issue" role="alert" data-testid="tls-max-version-http3-warning">{tlsMaxVersionWarning}</p>}
                    {field('http.tls.client_cert_file', catalogLabel('http.tls.client_cert_file'), <label><span>{catalogLabel('http.tls.client_cert_file')}</span><input className="settings-input" type="text" value={draft.http?.tls?.client_cert_file || ''} onChange={event => patchTls({ client_cert_file: event.target.value || undefined })} placeholder={inh(inheritedHttp.tls?.client_cert_file)} /></label>)}
                    {field('http.tls.client_key_file', catalogLabel('http.tls.client_key_file'), <label><span>{catalogLabel('http.tls.client_key_file')}</span><input className="settings-input" type="text" value={draft.http?.tls?.client_key_file || ''} onChange={event => patchTls({ client_key_file: event.target.value || undefined })} placeholder={inh(inheritedHttp.tls?.client_key_file)} /></label>)}
                    {field('http.tls.ca_cert_file', catalogLabel('http.tls.ca_cert_file'), <label><span>{catalogLabel('http.tls.ca_cert_file')}</span><input className="settings-input" type="text" value={draft.http?.tls?.ca_cert_file || ''} onChange={event => patchTls({ ca_cert_file: event.target.value || undefined })} placeholder={inh(inheritedHttp.tls?.ca_cert_file)} /></label>)}
                    {field('http.tls.insecure_skip_verify', catalogLabel('http.tls.insecure_skip_verify'), (
                      <TriStateOverrideSelect label={catalogLabel('http.tls.insecure_skip_verify')} value={boolOverride('http.tls.insecure_skip_verify')} inheritedValue={triInherited('http.tls.insecure_skip_verify', Boolean(inheritedHttp.tls?.insecure_skip_verify), Boolean(effectiveHttp.tls?.insecure_skip_verify))} onChange={next => patchTls({ insecure_skip_verify: next })} />
                    ))}
                  </div>
                  <p className="form-hint">Skipping TLS verification does not validate the server certificate (test environments only).</p>
                </>
              )}

              {httpSubTab === 'proxy' && (
                <div className="scenario-browser-grid">
                  {field('http.proxy_mode', catalogLabel('http.proxy_mode'), <label>
                    <span>{catalogLabel('http.proxy_mode')}</span>
                    <select className="settings-input" value={draft.http?.proxy_mode || ''} onChange={event => patchHttp({ proxy_mode: event.target.value || undefined })}>
                      <option value="">{inheritOptionLabel(PROXY_MODE_OPTIONS, inheritedHttp.proxy_mode)}</option>
                      {PROXY_MODE_OPTIONS.map(option => <option key={option.value} value={option.value}>{option.label}</option>)}
                    </select>
                  </label>)}
                  {field('http.proxy.pac_url', catalogLabel('http.proxy.pac_url'), <label><span>{catalogLabel('http.proxy.pac_url')}</span><input className="settings-input" value={draft.http?.proxy?.pac_url || ''} onChange={event => patchProxy({ pac_url: event.target.value || undefined })} placeholder={inh(inheritedHttp.proxy?.pac_url)} /></label>)}
                  {field('http.proxy.url', catalogLabel('http.proxy.url'), <label><span>{catalogLabel('http.proxy.url')}</span><input className="settings-input" type="text" value={draft.http?.proxy?.url || ''} onChange={event => patchProxy({ url: event.target.value || undefined })} placeholder={inh(inheritedHttp.proxy?.url, 'http://proxy:8080')} /></label>)}
                  {field('http.proxy.username', catalogLabel('http.proxy.username'), (
                    <MaskedTextOverrideInput label={catalogLabel('http.proxy.username')} value={stringOverride('http.proxy.username')} inheritPlaceholder={inh(inheritedHttp.proxy?.username)} onChange={next => patchProxy({ username: next })} />
                  ))}
                  {field('http.proxy.password', catalogLabel('http.proxy.password'), (
                    <SecretOverrideInput label={catalogLabel('http.proxy.password')} value={stringOverride('http.proxy.password')} inheritsValue={Boolean(inheritedHttp.proxy?.password)} onChange={next => patchProxy({ password: next })} />
                  ))}
                  {field('http.proxy.no_proxy', catalogLabel('http.proxy.no_proxy'), <label>
                    <span>{catalogLabel('http.proxy.no_proxy')}</span>
                    <input className="settings-input" type="text" value={draft.http?.proxy?.no_proxy?.join(', ') || ''} onChange={event => {
                      const hosts = event.target.value.split(',').map(value => value.trim()).filter(Boolean)
                      patchProxy({ no_proxy: hosts.length ? hosts : undefined })
                    }} placeholder={inh(inheritedHttp.proxy?.no_proxy?.join(', '), 'localhost, 127.0.0.1')} />
                  </label>)}
                </div>
              )}

              {httpSubTab === 'authentication' && (
                <div className="scenario-browser-grid">
                  {field('http.auth.type', catalogLabel('http.auth.type'), <label>
                    <span>{catalogLabel('http.auth.type')}</span>
                    <select className="settings-input" value={overridden('http.auth.type') && !draft.http?.auth?.type ? EXPLICIT_EMPTY_OPTION : draft.http?.auth?.type || ''} onChange={event => (event.target.value === EXPLICIT_EMPTY_OPTION ? commit(setOverrideField(overrides[index], 'http.auth.type', '')) : patchAuth({ type: event.target.value || undefined }))}>
                      <option value="">{inheritOptionLabel(AUTH_TYPE_OPTIONS, inheritedHttp.auth?.type)}</option>
                      <option value={EXPLICIT_EMPTY_OPTION}>None</option>
                      {AUTH_TYPE_OPTIONS.map(option => <option key={option.value} value={option.value}>{option.label}</option>)}
                    </select>
                  </label>)}
                  {field('http.auth.username', catalogLabel('http.auth.username'), (
                    <MaskedTextOverrideInput label={catalogLabel('http.auth.username')} value={stringOverride('http.auth.username')} inheritPlaceholder={inh(inheritedHttp.auth?.username)} onChange={next => patchAuth({ username: next })} />
                  ))}
                  {field('http.auth.password', catalogLabel('http.auth.password'), (
                    <SecretOverrideInput label={catalogLabel('http.auth.password')} value={stringOverride('http.auth.password')} inheritsValue={Boolean(inheritedHttp.auth?.password)} onChange={next => patchAuth({ password: next })} />
                  ))}
                  {field('http.auth.token', catalogLabel('http.auth.token'), (
                    <SecretOverrideInput label={catalogLabel('http.auth.token')} value={stringOverride('http.auth.token')} inheritsValue={Boolean(inheritedHttp.auth?.token)} onChange={next => patchAuth({ token: next })} />
                  ))}
                  {field('http.auth.domain', catalogLabel('http.auth.domain'), <label><span>{catalogLabel('http.auth.domain')}</span><input className="settings-input" type="text" value={String(overrideValue('http.auth.domain') ?? '')} onChange={event => patchAuth({ domain: event.target.value || undefined })} placeholder={inh(inheritedHttp.auth?.domain, 'NTLM / Negotiate domain')} /></label>)}
                  {field('http.auth.hosts', catalogLabel('http.auth.hosts'), (
                    <AuthHostsField
                      hosts={effectiveHttp.auth?.hosts}
                      // Clearing the list over inherited hosts sends credentials to every host.
                      onChange={hosts => (hosts === undefined && !(inheritedHttp.auth?.hosts?.length) ? resetPaths('http.auth.hosts') : patchAuth({ hosts: hosts ?? [] }))}
                    />
                  ), true)}
                </div>
              )}

              {httpSubTab === 'browser_emulation' && browserApplicable && (
                <>
                  <div className="scenario-browser-grid">
                    {field('browser.device_profile', catalogLabel('browser.device_profile'), (
                    <label>
                      <span>{catalogLabel('browser.device_profile')}</span>
                      <select className="settings-input" value={draft.browser_config?.device_profile ?? draft.browser?.device_profile ?? ''} onChange={event => patchBrowserConfig({ device_profile: event.target.value || undefined })}>
                        <option value="">Inherit</option>
                        <option value="desktop_1080p">desktop_1080p</option>
                        <option value="galaxy_s24">galaxy_s24</option>
                        <option value="pixel_8">pixel_8</option>
                        <option value="ipad_air">ipad_air (WebKit)</option>
                        <option value="iphone_15_pro">iphone_15_pro (WebKit)</option>
                        <option value="iphone_se">iphone_se (WebKit)</option>
                      </select>
                    </label>
                    ))}
                    {field('browser.orientation', catalogLabel('browser.orientation'), (
                    <label>
                      <span>{catalogLabel('browser.orientation')}</span>
                      <select className="settings-input" value={draft.browser_config?.orientation ?? draft.browser?.orientation ?? ''} onChange={event => patchBrowserConfig({ orientation: event.target.value || undefined })}>
                        <option value="">Inherit</option>
                        <option value="portrait">Portrait</option>
                        <option value="landscape">Landscape</option>
                      </select>
                    </label>
                    ))}
                    {field('browser.headless', catalogLabel('browser.headless'), (
                    <label>
                      <span>{catalogLabel('browser.headless')}</span>
                      <select className="settings-input" value={browserBoolValue(draft.browser_config?.headless, draft.browser?.headless)} onChange={event => patchBrowserConfig({ headless: event.target.value === '' ? undefined : event.target.value === 'true' })}>
                        <option value="">Inherit</option>
                        <option value="true">Headless</option>
                        <option value="false">Headed</option>
                      </select>
                    </label>
                    ))}
                    {field('browser.touch_mode', catalogLabel('browser.touch_mode'), (
                    <label>
                      <span>{catalogLabel('browser.touch_mode')}</span>
                      <select className="settings-input" value={browserBoolValue(draft.browser_config?.touch_mode, draft.browser?.touch_mode)} onChange={event => patchBrowserConfig({ touch_mode: event.target.value === '' ? undefined : event.target.value === 'true' })}>
                        <option value="">Inherit</option>
                        <option value="true">Enabled</option>
                        <option value="false">Disabled</option>
                      </select>
                    </label>
                    ))}
                    {field('browser.engine', catalogLabel('browser.engine'), (
                    <label>
                      <span>{catalogLabel('browser.engine')}</span>
                      <select className="settings-input" value={draft.browser_config?.engine || ''} onChange={event => patchBrowserConfig({ engine: event.target.value || undefined })}>
                        <option value="">Inherit</option>
                        <option value="chromium">Chromium</option>
                        <option value="webkit">WebKit</option>
                        {/* Script validation accepts only Chromium and WebKit; a stored Firefox override stays visible so it can be changed. */}
                        {draft.browser_config?.engine && !['chromium', 'webkit'].includes(draft.browser_config.engine) && (
                          <option value={draft.browser_config.engine}>{`Unsupported engine (${draft.browser_config.engine})`}</option>
                        )}
                      </select>
                    </label>
                    ))}
                    {field('browser.user_agent', catalogLabel('browser.user_agent'), <label><span>{catalogLabel('browser.user_agent')}</span><input className="settings-input" type="text" value={draft.browser_config?.user_agent || ''} onChange={event => patchBrowserConfig({ user_agent: event.target.value || undefined })} placeholder={inh(inheritedBrowser.user_agent)} /></label>)}
                    {field('browser.slow_mo_ms', catalogLabel('browser.slow_mo_ms'), <label><span>{catalogLabel('browser.slow_mo_ms')}</span><input className="settings-input" type="number" min={0} value={draft.browser_config?.slow_mo_ms ?? ''} onChange={event => patchBrowserConfig({ slow_mo_ms: event.target.value === '' ? undefined : Number(event.target.value) })} placeholder={inh(inheritedBrowser.slow_mo_ms)} /></label>)}
                    {field('browser.system_language', catalogLabel('browser.system_language'), <label><span>{catalogLabel('browser.system_language')}</span><input className="settings-input" value={draft.browser_config?.system_language || ''} onChange={event => patchBrowserConfig({system_language: event.target.value || undefined})} placeholder={inh(inheritedBrowser.system_language)} /></label>)}
                    {(['available_screen_width', 'available_screen_height'] as const).map(leaf => field(`browser.${leaf}`, leaf === 'available_screen_width' ? 'Available screen width' : 'Available screen height', <label><span>{leaf === 'available_screen_width' ? 'Available screen width' : 'Available screen height'}</span><input className="settings-input" type="number" min={0} max={8192} value={draft.browser_config?.[leaf] ?? ''} onChange={event => patchBrowserConfig({ [leaf]: event.target.value === '' ? undefined : Number(event.target.value) })} placeholder={inh(inheritedBrowser[leaf])} /></label>))}
                    {field('browser.viewport.width', catalogLabel('browser.viewport.width'), <label><span>{catalogLabel('browser.viewport.width')}</span><input className="settings-input" type="number" min={0} value={draft.browser_config?.viewport?.width ?? ''} onChange={event => patchBrowserConfig({ viewport: { width: event.target.value === '' ? undefined : Number(event.target.value) } })} placeholder={inh(inheritedBrowser.viewport?.width)} /></label>)}
                    {field('browser.viewport.height', catalogLabel('browser.viewport.height'), <label><span>{catalogLabel('browser.viewport.height')}</span><input className="settings-input" type="number" min={0} value={draft.browser_config?.viewport?.height ?? ''} onChange={event => patchBrowserConfig({ viewport: { height: event.target.value === '' ? undefined : Number(event.target.value) } })} placeholder={inh(inheritedBrowser.viewport?.height)} /></label>)}
                    {field('browser.capture_screenshots', catalogLabel('browser.capture_screenshots'), (
                    <label>
                      <span>{catalogLabel('browser.capture_screenshots')}</span>
                      <select className="settings-input" value={draft.browser_config?.capture_screenshots || ''} onChange={event => patchBrowserConfig({ capture_screenshots: event.target.value || undefined })}>
                        <option value="">{inheritedBrowser.capture_screenshots ? `Inherit (${inheritedBrowser.capture_screenshots})` : 'Inherit'}</option>
                        <option value="off">Off</option>
                        <option value="on_error">On error</option>
                        <option value="per_action">Per action</option>
                      </select>
                    </label>
                    ))}
                    {field('browser.download_resources', catalogLabel('browser.download_resources'), (
                    <label>
                      <span>{catalogLabel('browser.download_resources')}</span>
                      <select className="settings-input" value={draft.browser_config?.download_resources || ''} onChange={event => patchBrowserConfig({ download_resources: event.target.value || undefined })}>
                        <option value="">{inheritedBrowser.download_resources ? `Inherit (${inheritedBrowser.download_resources})` : 'Inherit'}</option>
                        <option value="none">HTML only</option>
                        <option value="recorded">Recorded resources</option>
                        <option value="all">All resources</option>
                      </select>
                    </label>
                    ))}
                    {field('browser.quic', catalogLabel('browser.quic'), (
                    <label>
                      <span>{catalogLabel('browser.quic')}</span>
                      <select className="settings-input" value={draft.browser_config?.quic || ''} onChange={event => patchBrowserConfig({ quic: event.target.value === 'auto' || event.target.value === 'off' ? event.target.value : undefined })}>
                        <option value="">{inheritedBrowser.quic === 'off' ? 'Inherit (off)' : 'Inherit (browser default)'}</option>
                        <option value="auto">Browser default</option>
                        <option value="off">Off (launch with QUIC disabled)</option>
                      </select>
                    </label>
                    ))}
                    {effectiveBrowser.engine === 'webkit' && effectiveBrowser.quic === 'off' && (
                      <div className="form-hint">WebKit cannot launch with QUIC disabled. Choose Browser default, or another engine to keep HTTP/3 off.</div>
                    )}
                  </div>
                  <div className="scenario-option-grid">
                    <label className={`scenario-option-card ${effectiveBrowser.client_metrics ? 'selected' : ''}`}>
                      <input type="checkbox" checked={Boolean(effectiveBrowser.client_metrics)} onChange={event => patchBrowserConfig({ client_metrics: event.target.checked })} />
                      <div><strong>Client metrics</strong><span>Collect browser client-side metrics.</span></div>
                    </label>
                    <label className={`scenario-option-card ${effectiveBrowser.capture_document_metrics ? 'selected' : ''}`}>
                      <input type="checkbox" checked={Boolean(effectiveBrowser.capture_document_metrics)} onChange={event => patchBrowserConfig({ capture_document_metrics: event.target.checked })} />
                      <div><strong>Page timings and Web Vitals</strong><span>TTFB, FCP, LCP, INP and CLS per page, for Command Center and the report&apos;s Browser tab. Needs generators that support browser evidence.</span></div>
                    </label>
                    <label className={`scenario-option-card ${effectiveBrowser.capture_interactions ? 'selected' : ''}`}>
                      <input type="checkbox" checked={Boolean(effectiveBrowser.capture_interactions)} onChange={event => patchBrowserConfig({ capture_interactions: event.target.checked })} />
                      <div><strong>Interaction evidence</strong><span>Where each click and gesture landed, never typed values, for the report&apos;s Browser tab.</span></div>
                    </label>
                    <label className={`scenario-option-card ${effectiveBrowser.cache_enabled ? 'selected' : ''}`}>
                      <input type="checkbox" checked={Boolean(effectiveBrowser.cache_enabled)} onChange={event => patchBrowserConfig({ cache_enabled: event.target.checked })} />
                      <div><strong>Cache enabled</strong><span>Allow the browser cache during replay.</span></div>
                    </label>
                    <label className={`scenario-option-card ${effectiveBrowser.cache_content_urls ? 'selected' : ''}`}>
                      <input type="checkbox" checked={Boolean(effectiveBrowser.cache_content_urls)} onChange={event => patchBrowserConfig({ cache_content_urls: event.target.checked })} />
                      <div><strong>Cache content URLs</strong><span>Cache static content URLs.</span></div>
                    </label>
                    <label className={`scenario-option-card ${effectiveBrowser.check_newer_versions ? 'selected' : ''}`}>
                      <input type="checkbox" checked={Boolean(effectiveBrowser.check_newer_versions)} onChange={event => patchBrowserConfig({ check_newer_versions: event.target.checked })} />
                      <div><strong>Check newer versions</strong><span>Check for newer resource versions.</span></div>
                    </label>
                    <label className={`scenario-option-card ${effectiveBrowser.new_user_per_iteration ? 'selected' : ''}`}>
                      <input type="checkbox" checked={Boolean(effectiveBrowser.new_user_per_iteration)} onChange={event => patchBrowserConfig({ new_user_per_iteration: event.target.checked })} />
                      <div><strong>New user per iteration</strong><span>Start each iteration with a fresh browser profile.</span></div>
                    </label>
                    <label className={`scenario-option-card ${effectiveBrowser.review_policy?.allow_reviewed_javascript ? 'selected' : ''}`}>
                      <input type="checkbox" checked={Boolean(effectiveBrowser.review_policy?.allow_reviewed_javascript)} onChange={event => patchBrowserConfig({ review_policy: { allow_reviewed_javascript: event.target.checked } })} />
                      <div><strong>Allow reviewed JavaScript</strong><span>Permit JavaScript steps that passed review.</span></div>
                    </label>
                    <label className={`scenario-option-card ${effectiveBrowser.review_policy?.allow_review_required ? 'selected' : ''}`}>
                      <input type="checkbox" checked={Boolean(effectiveBrowser.review_policy?.allow_review_required)} onChange={event => patchBrowserConfig({ review_policy: { allow_review_required: event.target.checked } })} />
                      <div><strong>Allow review-required</strong><span>Permit steps still pending review.</span></div>
                    </label>
                  </div>
                </>
              )}
              {panelOverrides('http_transport')}
            </div>
          </>
        )}

        {activeTab === 'browser_emulation' && (
          <>
            {draft.browser_emulation && (
              <div className="runtime-override-active-banner">
                <span>Overriding the script's browser emulation for this group.</span>
                <button type="button" className="link-button" onClick={() => clearField('browser_emulation')}>
                  Clear override
                </button>
              </div>
            )}
            <div className="scenario-browser-grid">
              {field('browser_emulation.mode', catalogLabel('browser_emulation.mode'), (
              <label>
                <span>Mode</span>
                <select
                  className="settings-input"
                  value={modeOverriddenEmpty ? ENGINE_DEFAULT_MODE_OPTION : draft.browser_emulation?.mode ?? ''}
                  aria-label={catalogLabel('browser_emulation.mode')}
                  onChange={event => {
                    const mode = event.target.value
                    if (mode === ENGINE_DEFAULT_MODE_OPTION) {
                      patchBrowserEmulation(engineDefaultIdentity)
                      return
                    }
                    if (!mode) {
                      // Inherit browser identity, but keep this group's cache AND
                      // language overrides. Neither is mode-dependent at replay —
                      // the engine derives Accept-Language from `language` whether
                      // or not a mode is set — so only the identity fields reset.
                      resetPaths(
                        'browser_emulation.mode',
                        'browser_emulation.browser_type',
                        'browser_emulation.browser_version',
                        'browser_emulation.platform',
                        'browser_emulation.custom_user_agent',
                      )
                      return
                    }
                    // The identity fields the new mode forbids are written as
                    // explicit empties, not reset: a reset would inherit the
                    // script's browser (or User-Agent) into a mode the DSL
                    // rejects it in, with the control disabled to clear it.
                    if (mode === 'custom') {
                      // An earlier Specific (or Engine default) left the User-Agent
                      // overridden to empty; over an inherited custom User-Agent that
                      // empty would fail validation, so it inherits again.
                      const inheritUserAgent = customUserAgentOverridden && !draft.browser_emulation?.custom_user_agent && Boolean(inheritedCustomUserAgent)
                      patchBrowserEmulation({
                        mode: 'custom',
                        browser_type: '',
                        browser_version: '',
                        platform: '',
                        ...(inheritUserAgent ? { custom_user_agent: undefined } : {}),
                      })
                    } else {
                      patchBrowserEmulation({ mode: 'specific', custom_user_agent: '' })
                    }
                  }}
                >
                  <option value="">Inherit{inheritedBrowserEmulation.mode ? ` (${inheritedBrowserEmulation.mode})` : ''}</option>
                  {modeOverriddenEmpty && <option value={ENGINE_DEFAULT_MODE_OPTION}>None (engine default)</option>}
                  <option value="specific">Specific browser</option>
                  <option value="custom">Custom browser</option>
                </select>
              </label>
              ))}
              {field('browser_emulation.browser_type', catalogLabel('browser_emulation.browser_type'), (
              <label>
                <span>Browser</span>
                <select
                  className="settings-input"
                  value={effectiveBrowserEmulation.browser_type || ''}
                  disabled={effectiveBrowserEmulation.mode === 'custom'}
                  aria-label={catalogLabel('browser_emulation.browser_type')}
                  onChange={event => patchBrowserEmulation(event.target.value
                    // A new browser starts from its own latest version and default
                    // platform: the previous browser's may not exist for it.
                    ? { mode: 'specific', browser_type: event.target.value, browser_version: '', platform: '' }
                    // Engine default overrides the browser identity to empty, so the
                    // script's browser no longer applies; Mode > Inherit inherits it
                    // (the Mode select then shows None (engine default), not Inherit).
                    : engineDefaultIdentity)}
                >
                  <option value="">Engine default</option>
                  {browserEmulationCatalog.browsers.map(browser => (
                    <option key={browser.type} value={browser.type}>{browser.label}</option>
                  ))}
                </select>
              </label>
              ))}
              {field('browser_emulation.browser_version', catalogLabel('browser_emulation.browser_version'), (
              <label>
                <span>Version</span>
                <select
                  className="settings-input"
                  value={effectiveBrowserEmulation.browser_version || ''}
                  disabled={effectiveBrowserEmulation.mode === 'custom' || !effectiveBrowserEmulation.browser_type}
                  aria-label={catalogLabel('browser_emulation.browser_version')}
                  onChange={event => patchBrowserIdentityLeaf('browser_version', event.target.value)}
                >
                  <option value="">Latest</option>
                  {unavailableEmulationVersion && (
                    <option value={unavailableEmulationVersion}>{unavailableEmulationVersion} (not available for {selectedEmulationBrowser?.label})</option>
                  )}
                  {(selectedEmulationBrowser?.versions || []).map(version => (
                    <option key={version} value={version}>{version}</option>
                  ))}
                </select>
              </label>
              ))}
              {field('browser_emulation.platform', catalogLabel('browser_emulation.platform'), (
              <label>
                <span>Platform</span>
                <select
                  className="settings-input"
                  value={effectiveBrowserEmulation.platform || ''}
                  disabled={effectiveBrowserEmulation.mode === 'custom' || !effectiveBrowserEmulation.browser_type}
                  aria-label={catalogLabel('browser_emulation.platform')}
                  onChange={event => patchBrowserIdentityLeaf('platform', event.target.value)}
                >
                  <option value="">Browser default</option>
                  {unavailableEmulationPlatform && (
                    <option value={unavailableEmulationPlatform}>
                      {browserEmulationCatalog.platforms.find(candidate => candidate.id === unavailableEmulationPlatform)?.label || unavailableEmulationPlatform}
                      {' '}(not available for {selectedEmulationBrowser?.label})
                    </option>
                  )}
                  {(selectedEmulationBrowser?.platforms || []).map(platform => (
                    <option key={platform} value={platform}>
                      {browserEmulationCatalog.platforms.find(candidate => candidate.id === platform)?.label || platform}
                    </option>
                  ))}
                </select>
              </label>
              ))}
              {field('browser_emulation.language', catalogLabel('browser_emulation.language'), (
              <label>
                <span>Language</span>
                <select
                  className="settings-input"
                  value={effectiveBrowserEmulation.language || ''}
                  aria-label={catalogLabel('browser_emulation.language')}
                  onChange={event => patchBrowserEmulation({ language: event.target.value || emptyBrowserEmulationChoice('language') })}
                >
                  <option value="">Engine default</option>
                  {browserEmulationCatalog.languages.map(language => (
                    <option key={language.tag} value={language.tag}>{language.label}</option>
                  ))}
                </select>
              </label>
              ))}
              {field('browser_emulation.custom_user_agent', catalogLabel('browser_emulation.custom_user_agent'), (
              <label className="scenario-browser-grid-wide">
                <span>{catalogLabel('browser_emulation.custom_user_agent')}</span>
                <input
                  className="settings-input"
                  value={effectiveBrowserEmulation.custom_user_agent || ''}
                  disabled={effectiveBrowserEmulation.mode !== 'custom'}
                  placeholder={customUserAgentOverridden ? undefined : inh(inheritedBrowserEmulation.custom_user_agent)}
                  aria-label={catalogLabel('browser_emulation.custom_user_agent')}
                  onChange={event => {
                    // Clearing the field inherits a lower layer's custom User-Agent
                    // again rather than overriding it to an empty one custom mode rejects.
                    if (!event.target.value && inheritedCustomUserAgent) {
                      resetPaths('browser_emulation.custom_user_agent')
                      return
                    }
                    patchBrowserIdentityLeaf('custom_user_agent', event.target.value)
                  }}
                />
              </label>
              ), true)}
            </div>
            <div className="http-cache-canonical-note" role="note">
              Cache enablement and per-iteration cleanup are configured in HTTP Transport → Session &amp; Cache.
              <button type="button" className="link-button" onClick={() => {
                setRawActiveTab('http_transport')
                setRawHttpSubTab('session_cache')
              }}>Open Session &amp; Cache</button>
            </div>
            <div className="scenario-browser-checkboxes" aria-label="Browser cache simulation">
              <label>
                <input
                  type="checkbox"
                  checked={effectiveBrowserEmulation.cache?.cache_content_urls || false}
                  disabled={!httpSettingsValue.cache_enabled}
                  onChange={event => patchBrowserEmulation({ cache: { cache_content_urls: event.target.checked } })}
                />
                <span>Cache URLs requiring content (HTMLs)</span>
              </label>
              <label>
                <input
                  type="checkbox"
                  checked={effectiveBrowserEmulation.cache?.check_newer_versions || false}
                  disabled={!httpSettingsValue.cache_enabled}
                  onChange={event => patchBrowserEmulation({ cache: { check_newer_versions: event.target.checked } })}
                />
                <span>Check for newer versions of stored pages on every visit</span>
              </label>
              <label>
                <input
                  type="checkbox"
                  checked={effectiveBrowserEmulation.cache?.download_non_html_resources || false}
                  onChange={event => patchBrowserEmulation({ cache: { download_non_html_resources: event.target.checked } })}
                />
                <span>Download non-HTML resources</span>
              </label>
              <label>
                <input
                  type="checkbox"
                  checked={effectiveBrowserEmulation.cache?.simulate_prefetch || false}
                  onChange={event => patchBrowserEmulation({ cache: { simulate_prefetch: event.target.checked } })}
                />
                <span>Simulate prefetch and prerender</span>
              </label>
            </div>
            <div className="scenario-browser-grid">
              {field('browser_emulation.cache.clear_cache_for_new_user', catalogLabel('browser_emulation.cache.clear_cache_for_new_user'), (
                <TriStateOverrideSelect
                  label={catalogLabel('browser_emulation.cache.clear_cache_for_new_user')}
                  value={boolOverride('browser_emulation.cache.clear_cache_for_new_user')}
                  // Unset clears the cache for a new user (dsl BrowserCacheSimulationConfig).
                  inheritedValue={triInherited('browser_emulation.cache.clear_cache_for_new_user', inheritedBrowserEmulation.cache?.clear_cache_for_new_user ?? true, effectiveBrowserEmulation.cache?.clear_cache_for_new_user ?? true)}
                  onChange={next => patchBrowserEmulation({ cache: { clear_cache_for_new_user: next } })}
                />
              ))}
            </div>
            {panelOverrides('browser_emulation')}
          </>
        )}

        {activeTab === 'web_http' && (
          <>
            <WebHttpTab key={`web-http-${index}`} web={draft.web_runtime} inheritedWeb={inheritedWeb} setWeb={setWebRuntime} overridden={overridden} resetPath={path => resetPaths(path)} />
            {panelOverrides('web_http')}
          </>
        )}

        {activeTab === 'soap' && (
          <>
            <SoapOverrideTab
              effective={effectiveSoap}
              inherited={inheritedSoap}
              overridden={overridden}
              overrideValue={overrideValue}
              edit={update => commit(update(overrides[index]))}
              renderField={protocolField}
              scriptless={!focusGroup.scriptConfig}
              namespacesListedWhole={listedPaths.some(path => path === 'soap' || path === 'soap.namespaces')}
            />
            {panelOverrides('soap')}
          </>
        )}

        {activeTab === 'java_env' && (
          <>
            {draft.java_vuser && (
              <div className="runtime-override-active-banner">
                <span>Overriding the script's Java VUser settings for this group.</span>
                <button type="button" className="link-button" onClick={() => clearField('java_vuser')}>
                  Clear override
                </button>
              </div>
            )}
            <JavaEnvSettingsFields
              idPrefix={`group-${index}-java-vuser`}
              value={effectiveJava}
              importedVMParameters={focusGroup.importedJavaVMParameters}
              onChange={patchJavaVuser}
              listOverrideInherits
              dedicatedClassLoaderNote="Each Java VUser keeps its own Actions instance and child loader for its full lifecycle when enabled, and its own JVM unless the group uses shared JVMs."
            />
            {renderProtocolOverrideFields({
              section: 'java_vuser',
              paths: JAVA_ENV_SPEC_PATHS,
              effectiveAt,
              inheritedAt,
              overridden,
              overrideValue,
              edit: update => commit(update(overrides[index])),
              renderField: protocolField,
            })}
            {panelOverrides('java_env')}
          </>
        )}

        {activeTab === 'websocket' && protocolTab('websocket')}
        {RUNTIME_PROTOCOL_OVERRIDE_SECTIONS.map(section => (
          activeTab === section ? <div key={section}>{protocolTab(section)}</div> : null
        ))}
      </div>

      {/* The callback interval keeps its compact row beside the tabs (the run settings dialog edits it there); the WebSocket tab holds the whole section. */}
      {fieldApplicable('websocket') && activeTab !== 'websocket' && <label className="runtime-apply-row"><span>{catalogLabel('websocket.callback_interval_ms')}</span><input className="settings-input" type="number" min={0} max={60000} value={draft.websocket?.callback_interval_ms ?? ''} placeholder={String(inheritedOverride?.websocket?.callback_interval_ms ?? runtimeConfigField('config.websocket.callback_interval_ms')?.default ?? '')} onChange={event => editSection('websocket', { callback_interval_ms: event.target.value === '' ? undefined : Number(event.target.value) })} /></label>}
      {applyPanelAvailable && (
      <div className="runtime-apply-row">
        <button type="button" className="btn btn-sm btn-secondary" onClick={() => setApplyOpen(open => !open)} disabled={groups.length < 2}>
          Apply to groups…
        </button>
        {applyNotice && <div className="form-hint" role="status" data-testid="runtime-apply-notice">{applyNotice}</div>}
        {applyOpen && (
          <div className="runtime-apply-panel">
            <p>Copy {groupLabel(focusGroup, index)}’s effective runtime to:</p>
            <p className="form-hint" data-testid="runtime-apply-replace-hint">Each selected group’s runtime overrides are replaced, and values it inherited from the source become group overrides. Env, redaction rules and credentials stay with each group.</p>
            {groups.map((group, groupIndex) => {
              if (groupIndex === index) return null
              return (
                <label key={`apply-${group.scriptId}-${groupIndex}`} className="runtime-apply-target">
                  <input type="checkbox" checked={applyTargets.includes(groupIndex)} onChange={() => toggleTarget(groupIndex)} />
                  <span>{groupLabel(group, groupIndex)}{group.protocol ? ` · ${group.protocol}` : ''}</span>
                </label>
              )
            })}
            <button type="button" className="primary-button" onClick={applyNow} disabled={!applyTargets.some(target => target !== index && target < groups.length)}>
              Apply
            </button>
          </div>
        )}
      </div>
      )}
    </div>
  )
}
