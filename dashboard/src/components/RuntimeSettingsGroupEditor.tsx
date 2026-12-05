import { useEffect, useMemo, useRef, useState, type ReactNode } from 'react'

import { type RuntimeSettingsOverride, type ScenarioRuntimeSettingsDraft } from '../types'
import { type ScriptActionDefinition, type ScriptConfig, type TransactionSLATarget } from '../types/scripts'
import {
  EMPTY_RUNTIME_DRAFT,
  applyRuntimeOverrideDiff,
  applyRuntimeOverrideEdit,
  isBaseURLApplicable,
  isPartialRuntimeDraft,
  isRuntimeProtocolSectionApplicable,
  RUNTIME_PROTOCOL_OVERRIDE_SECTIONS,
  isRuntimeDraftEmpty,
  isBrowserEmulationTabApplicable,
  isExchangeCaptureApplicable,
  isHttpTransportTabApplicable,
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
  unrecognizedRuntimeOverrideFields,
  type RuntimeFieldKey,
  type RuntimeFieldSource,
} from './runtimeSettingsModel'
import { materializeRuntimeSettingsForApply, type RuntimeApplyReport } from './runtimeSettingsApply'
import { sameRuntimeOverrideRow } from './scenarioDraftUtils'
import { useBrowserEmulationCatalog } from '../hooks/useBrowserEmulationCatalog'
import WebHttpTab from './runtimeTabs/WebHttpTab'
import { JavaEnvSettingsFields, type JavaEnvSettingsValue } from './JavaEnvSettingsFields'
import { type RuntimeJavaVuserSettings } from '../types'
import SoapOverrideTab from './runtimeTabs/SoapOverrideTab'
import ErrorsLoggingOverrideTab from './runtimeTabs/ErrorsLoggingOverrideTab'
import TransactionSlaOverrideTab, { type TransactionSlaMemberGroupInfo } from './runtimeTabs/TransactionSlaOverrideTab'
import BrowserEmulationOverrideTab from './runtimeTabs/BrowserEmulationOverrideTab'
import HttpTransportOverrideTab, { type HttpSubTabId } from './runtimeTabs/HttpTransportOverrideTab'
import { SCENARIO_BROWSER_CONTROL_GROUPS, SCENARIO_BROWSER_CONTROL_PATHS } from './runtimeTabs/scenarioBrowserControls'
import { PacingOverrideTab, RunLogicOverrideTab, type ExtendedPacing } from './runtimeTabs/RunLogicPacingOverrideTabs'
import TargetIdentityOverrideTab from './runtimeTabs/TargetIdentityOverrideTab'
import ThinkTimeOverrideTab from './runtimeTabs/ThinkTimeOverrideTab'
import { HTTP_CACHE_PATHS, type RuntimeOverrideTabContext } from './runtimeTabs/runtimeOverrideTabContext'
import { protocolOverrideSectionGroups, renderProtocolOverrideFields } from './runtimeTabs/ProtocolOverrideTab'
import { PROTOCOL_OVERRIDE_FIELD_SPECS, PROTOCOL_OVERRIDE_TAB_LABELS, SCENARIO_BROWSER_SCRIPT_ONLY, protocolOverrideSpecShown, type ProtocolOverrideFieldSpec } from './runtime-settings/protocolOverrideFieldSpecs'
import MapOverrideEditor from './runtimeTabs/MapOverrideEditor'
import RedactionRulesOverrideEditor from './runtimeTabs/RedactionRulesOverrideEditor'
import { RUNTIME_CONFIG_FIELDS, runtimeConfigField } from '../types/generated/runtimeConfigCatalog'
import { type RedactionRule, type RuntimeProtocolSectionKey } from '../types/runtimeSettings'
import { canonicalWorkloadModel } from './runtimeWorkspaceModel'
import { baseUrlFieldLabel, collectScriptTransactionNames, formatScriptProtocolLabel, scriptHasLLMActions, type HTTPTransportTabId } from './scriptEditorRuntimeSettingsModel'
import { MAX_TRANSACTION_SLA_ENTRIES } from './scriptTransactionSlaModel'
import { CanonicalRuntimeGroupRail } from './runtime-settings/CanonicalRuntimeGroupRail'
import { focusRuntimeSettingControl } from './runtime-settings/focusRuntimeSettingControl'
import {
  catalogFieldsForProtocol,
  getCanonicalGroupForPath,
  getCanonicalRuntimeGroup,
  getRuntimeFieldLocation,
  isHttpLikeRuntimeProtocol,
  normalizeRuntimeProtocol,
  runtimeCatalogPathAppliesToProtocol,
  type CanonicalCatalogFieldRef,
  type CanonicalRuntimeGroupId,
  type RuntimeValueProvenance,
} from './runtime-settings/canonicalRuntimeTaxonomy'
import { describeEffectiveRuntimeSection, effectiveRuntimeFieldLabel } from './runtime-settings/effectiveRuntimeSummaryModel'
import {
  ResetToInheritedButton,
  RuntimeOverrideField,
  RuntimeOverridePanelList,
  TriStateOverrideSelect,
} from './runtime-settings/ScenarioOverrideFields'
import { provenanceLabel } from './runtime-settings/scenarioOverrideValues'
import { InheritedScriptValueProvider } from './runtime-settings/inheritedScriptValue'
import { TypingRecordContext, typingRecordScopePrefix, type TypingRecord } from './runtime-settings/useValueBeforeTyping'
import { CredentialReferencesOnlyContext } from './runtime-settings/credentialEntryMode'
import { INHERIT_SCRIPT_VALUE } from './runtime-settings/inheritedScriptValueState'
import { inheritLabel, parseIntegerInput } from './runtimeFieldParsers'
import { AfterInlineFields } from './runtime-settings/AfterInlineFields'
import { RuntimeSubheadingProvider } from './runtimeTabs/RuntimeHeadingContext'
import { createInlineOverridePaths } from './runtime-settings/inlineOverridePaths'
import { protocolsAreAllSoap } from './runtime-settings/soapInactiveSettings'
import { editorRuntimeFieldLabel as catalogLabel } from './runtime-settings/effectiveRuntimeSummaryModel'
// The editor's layout rules (field grid, sub-panels, summary, source badges,
// apply panel, HTTP and Java sub-sections) live in these sheets. The editor
// imports them itself so every host (New test, Create test, plans, Command
// center, Test Hub) renders it styled, whichever page loaded first.
import './TestHub.css'
import './ScriptEditor.css'
import { useRuntimeCompanionRail } from './runtime-settings/RuntimeCompanionRailContext'
import { browserReadsRuntimePath, browserSharedSectionLeaves, runtimeOverrideValueIsEmpty } from './runtime-settings/browserSharedRuntimePaths'

export interface RuntimeEditorGroup {
  name: string
  scriptId: string
  protocol?: string
  /** The group's script DSL config, used to resolve actual script-default values. */
  scriptConfig?: ScriptConfig
  /** Script requests (init, actions and teardown) used by the effective-header precedence
   *  inspector and to gate the LLM quota editor. Unset means unknown: the quota editor is offered. */
  scriptActions?: ScriptActionDefinition[]
  /** Trimmed emitting transaction names resolved from the script (bounded to 256). */
  emittingTransactionNames?: string[]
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
   *  "Script value", since each group's script still applies. */
  inheritedDefaultLabel?: string
  /** The focus group's script settings are not known (still loading, or the
   *  read failed): an inheriting field then resolves to a script value this
   *  editor cannot show, as on a scope-wide mount. */
  scriptLayerUnknown?: boolean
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
  /** The canonical group the editor opens on; Summary when unset. */
  initialView?: RuntimeEditorView
  /**
   * Credentials on this mount must be {{secret.NAME}} references (an execution
   * plan entry): credential fields are visible text with a reference
   * placeholder, and a typed credential is flagged beside its field.
   */
  credentialReferencesOnly?: boolean
  /**
   * Offers the scenario environment variables (Target & identity) and
   * redaction rules (Errors, logging & diagnostics). Off on a mount whose save
   * cannot carry them (the run view's PATCH refuses both); a value set
   * elsewhere is then only listed.
   */
  editsEnvAndRedaction?: boolean
  /**
   * Opens the group showing the first of these paths and focuses its control;
   * a new object asks again (a host pointing at a field it refused).
   */
  focusRequest?: { paths: readonly string[] }
  /** Heading tag for the editor panel title (`h3` inside h2 dialogs, `h4` in sections). */
  headingLevel?: 'h3' | 'h4'
  /** Scenario Builder compact header mode: moves scope control inline into canonical header and hides duplicate title/copy. */
  compactChrome?: boolean
  scopeSelectorControl?: ReactNode
  onActiveViewChange?: (view: RuntimeEditorView) => void
  /** Scenario- or test-wide mounts: member groups used to compute "Used by N of M groups". */
  memberGroups?: readonly TransactionSlaMemberGroupInfo[]
  /** Legacy GoalConfig.transaction_response_time_sla_ms (when present alongside runtime settings). */
  legacyScenarioBlanketMs?: number
  /** Legacy TestGroup.transaction_response_time_sla_ms (when present alongside runtime settings). */
  legacyGroupBlanketMs?: number
  /** Reports active draft validation errors from nested override editors (e.g. invalid SLA numbers). */
  onValidationChange?: (error: string | null) => void
}

/** What the editor shows: the Summary of effective values, or one canonical group's settings. */
export type RuntimeEditorView = 'summary' | CanonicalRuntimeGroupId

/** One sub-section of a canonical group: a panel of its settings (the HTTP panel heads its own parts). */
interface OverridePanel {
  key: string
  heading?: string
  render: () => ReactNode
}

/** The group whose WebSocket sub-section holds the callback interval (its compact row shows everywhere else). */
const WEBSOCKET_CALLBACK_GROUP = runtimeConfigField('config.websocket.callback_interval_ms')?.group ?? 'transport_connections'

/** Catalog rows by path, for the canonical group of an overridden path. */
const CATALOG_GROUP_REFS: readonly CanonicalCatalogFieldRef[] = RUNTIME_CONFIG_FIELDS.map(field => ({ path: field.path, group: field.group }))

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

/**
 * Override roots a reset-all leaves alone on a host that cannot save them
 * (editsEnvAndRedaction off): the layer only lists them there.
 */
const RESET_ALL_KEPT_ROOTS = ['env', 'redaction_rules'] as const

/** What a host that cannot save environment variables and redaction rules says beside them. */
const ENV_REDACTION_EDITED_ELSEWHERE = 'Edit in the scenario editor'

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
  | 'transaction_sla'
  | 'http_transport'
  | 'browser_emulation'
  | 'web_http'
  | 'soap'
  | 'java_env'
  | 'websocket'
  | RuntimeProtocolSectionKey

/** Nested sub-tabs within the HTTP Transport tab (mirrors the Script Editor). */
export type { HttpSubTabId }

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



/** A section's value at a path under its root (java_vuser.use_xbootclasspath reads use_xbootclasspath). */
function pathValueIn(section: object, path: string): unknown {
  return path.split('.').slice(1).reduce<unknown>((node, key) =>
    (node && typeof node === 'object' ? (node as Record<string, unknown>)[key] : undefined), section)
}

/** The tab (and HTTP sub-tab) whose controls render an override path, for its panel list. */
const TAB_PATH_ROOTS: Partial<Record<RuntimeTabId, readonly string[]>> = {
  target: ['base_url'],
  think_time: ['think_time'],
  pacing: ['pacing'],
  run_logic: ['run_logic'],
  error_handling: ['error_handling', 'log', 'results'],
  transaction_sla: ['transaction_sla'],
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

/**
 * Whether a panel shared by several groups lists an overridden path while one
 * group is shown: a path its catalog row (or the row holding it) files in that
 * group. A path above every row (a v1 section listed whole, such as kafka) has
 * no group of its own, so each group showing the panel lists it.
 */
function overridePathInGroup(path: string, groupId: CanonicalRuntimeGroupId): boolean {
  const group = getCanonicalGroupForPath(path, CATALOG_GROUP_REFS)
  return group === null || group === groupId
}

/**
 * The group whose Browser (Playwright) sub-section lists a browser override:
 * the catalog group of the field, of every field under a struct path when
 * they share one, else Protocol behavior & session (the whole section).
 */
function browserOverrideGroup(path: string): CanonicalRuntimeGroupId {
  const own = getCanonicalGroupForPath(path, CATALOG_GROUP_REFS)
  if (own) return own
  const prefix = `config.${path}.`
  const groups = new Set(RUNTIME_CONFIG_FIELDS.filter(field => field.path.startsWith(prefix)).map(field => field.group))
  return groups.size === 1 ? [...groups][0] as CanonicalRuntimeGroupId : 'protocol_behavior_session'
}

/** The scenario editor's search offers the browser settings it has a control for (the rest are edited on the script). */
const SCENARIO_BROWSER_CONTROL_PATH_SET: ReadonlySet<string> = new Set(SCENARIO_BROWSER_CONTROL_PATHS.map(path => `config.${path}`))
/** The protocol section settings the override editor renders (jms.provider, fixed by the script protocol, has no control). */
const PROTOCOL_OVERRIDE_SPEC_PATH_SET: ReadonlySet<string> = new Set(Object.values(PROTOCOL_OVERRIDE_FIELD_SPECS).flat().map(spec => `config.${spec.path}`))
const PROTOCOL_OVERRIDE_SECTION_PREFIXES = RUNTIME_PROTOCOL_OVERRIDE_SECTIONS.map(section => `config.${section}.`)
function scenarioSearchable(field: CanonicalCatalogFieldRef): boolean {
  if (PROTOCOL_OVERRIDE_SECTION_PREFIXES.some(prefix => field.path.startsWith(prefix)) && !PROTOCOL_OVERRIDE_SPEC_PATH_SET.has(field.path)) return false
  return !field.path.startsWith('config.browser.') || SCENARIO_BROWSER_CONTROL_PATH_SET.has(field.path)
}

/**
 * The groups that render the scenario-only editors (environment variables,
 * redaction rules), which have no catalog row: a host that edits them counts
 * their overrides on these pills, finds them in search and opens them on a
 * focus request.
 */
const ENV_REDACTION_OVERRIDE_GROUPS: ReadonlyArray<[string, CanonicalRuntimeGroupId]> = [
  ['env', 'target_identity'],
  ['redaction_rules', 'errors_logging_diagnostics'],
]
function envRedactionOverrideGroup(path: string): CanonicalRuntimeGroupId | null {
  return ENV_REDACTION_OVERRIDE_GROUPS.find(([root]) => pathUnder(path, root))?.[1] ?? null
}

function pathUnder(path: string, root: string): boolean {
  return path === root || path.startsWith(`${root}.`)
}

/** The scenario environment variables, edited key by key (`env.NAME`); credential-named values are typed hidden. */
const ENV_OVERRIDE_SPEC: ProtocolOverrideFieldSpec = { path: 'env', label: catalogLabel('env'), kind: 'map', credentialKeys: 'setting' }

function plainRecord(value: unknown): Record<string, unknown> {
  return value !== null && typeof value === 'object' && !Array.isArray(value) ? value as Record<string, unknown> : {}
}

/** Values no row sets on a mount whose groups' scripts decide them (each group's script value, else the engine default). */
const MULTI_GROUP_INHERITED_LABEL = RUNTIME_FIELD_SOURCE_LABEL.script
/** The rail's protocol badge on a mount whose groups run more than one protocol. */
const MULTI_PROTOCOL_BADGE_LABEL = 'Multiple protocols'

/** Whether two drafts of one row apply the same settings (the same object, or a host's rebuild of it). */
function sameTypingRow(left: ScenarioRuntimeSettingsDraft | undefined, right: ScenarioRuntimeSettingsDraft | undefined): boolean {
  return left === right || sameRuntimeOverrideRow(overrideFromRuntimeDraft(left), overrideFromRuntimeDraft(right))
}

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
  scriptLayerUnknown,
  applicableProtocols,
  scopeUsesLLMActions,
  scopeUsesWebSocketSteps,
  fieldErrors,
  initialView,
  credentialReferencesOnly = false,
  editsEnvAndRedaction = true,
  focusRequest,
  headingLevel = 'h4',
  compactChrome = false,
  scopeSelectorControl,
  onActiveViewChange,
  memberGroups,
  legacyScenarioBlanketMs,
  legacyGroupBlanketMs,
  onValidationChange,
}: RuntimeSettingsGroupEditorProps) {
  const companionRail = useRuntimeCompanionRail()
  const Heading = headingLevel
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
  const [view, setView] = useState<RuntimeEditorView>(initialView ?? 'summary')
  useEffect(() => {
    onActiveViewChange?.(view)
  }, [onActiveViewChange, view])
  // The group the rail keeps in its description while the Summary is shown.
  const [lastGroup, setLastGroup] = useState<CanonicalRuntimeGroupId>(initialView && initialView !== 'summary' ? initialView : 'target_identity')
  const [resetAllPending, setResetAllPending] = useState(false)
  // The config paths a clicked pill stood for (search hits, else overridden
  // paths); once its group renders, the first one's control takes focus.
  // An empty list moves focus to the view the pill opened, so keyboard and
  // screen reader users land on its settings instead of staying on the rail.
  const [railFocusPaths, setRailFocusPaths] = useState<string[] | null>(null)
  const editorRootRef = useRef<HTMLDivElement>(null)
  const viewRef = useRef<HTMLDivElement>(null)
  useEffect(() => {
    if (!railFocusPaths) return
    if (!focusRuntimeSettingControl(editorRootRef.current, railFocusPaths)) viewRef.current?.focus()
    setRailFocusPaths(null)
  }, [railFocusPaths])

  // Derived above the empty-groups early return below, because the catalog hook
  // that depends on them must run on every render (Rules of Hooks).
  const index = groups.length > 0 ? Math.min(focusedIndex, groups.length - 1) : 0
  const focusGroup = groups[index]
  // What each credential control typed, held before typing, and saw stored,
  // kept here per group row and path: a control unmounts while another
  // group is open, and erasing text typed over a stored secret must still
  // send the stored secret back. A row that applies something other than
  // what this editor emitted or was last given (a reload, Apply to groups,
  // another entry) drops its records. Rows are compared by what they apply,
  // not by object: some hosts rebuild or deep-clone the row on every render.
  const typingRecords = useRef(new Map<string, TypingRecord>())
  const typingRows = useRef(new Map<string, ScenarioRuntimeSettingsDraft | undefined>())
  const typingScope = `${draftScope ?? ''}\u0000${index}`
  const typingRow = overrides[index]
  if (typingRows.current.has(typingScope) && !sameTypingRow(typingRows.current.get(typingScope), typingRow)) {
    const prefix = typingRecordScopePrefix(typingScope)
    for (const key of [...typingRecords.current.keys()]) if (key.startsWith(prefix)) typingRecords.current.delete(key)
  }
  typingRows.current.set(typingScope, typingRow)
  const typingStore = useMemo(() => ({ scope: typingScope, records: typingRecords.current }), [typingScope])
  const emitRow = (next: ScenarioRuntimeSettingsDraft | undefined) => {
    typingRows.current.set(typingScope, next)
    onChange(index, next)
  }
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
  const railSearchFields = useMemo(() => [
    ...railCatalogFields.filter(scenarioSearchable),
    ...(editsEnvAndRedaction
      ? ENV_REDACTION_OVERRIDE_GROUPS.map(([path, group]) => ({ path: `config.${path}`, group, label: catalogLabel(path) }))
      : []),
  ], [editsEnvAndRedaction, railCatalogFields])
  // A browser override counts on the pill of the group whose Browser
  // (Playwright) sub-section lists it: a whole v1 browser section and a
  // struct path such as browser.review_policy have no catalog row of their own.
  const railOverrideGroup = useMemo(
    () => (path: string) => {
      if (pathUnder(path, 'browser')) return browserOverrideGroup(path)
      const envRedaction = envRedactionOverrideGroup(path)
      if (envRedaction) return editsEnvAndRedaction ? envRedaction : null
      return getCanonicalGroupForPath(path, railCatalogFields)
    },
    [editsEnvAndRedaction, railCatalogFields],
  )
  // A host's focus request opens the field's group, as a rail search hit does.
  const [seenFocusRequest, setSeenFocusRequest] = useState(focusRequest)
  if (seenFocusRequest !== focusRequest) {
    setSeenFocusRequest(focusRequest)
    const target = focusRequest?.paths.find(path => railOverrideGroup(path))
    const targetGroup = target ? railOverrideGroup(target) : null
    if (targetGroup) {
      setView(targetGroup)
      setLastGroup(targetGroup)
      setRailFocusPaths([...focusRequest!.paths])
    }
  }
  const railLayerProvenance: RuntimeValueProvenance = overrideLabel === RUNTIME_FIELD_SOURCE_LABEL.scenario ? 'scenario_default' : 'group_override'
  const focusOverrideRow = groups.length > 0 ? overrides[index] : undefined
  const railProvenance = useMemo(() => {
    const out: Record<string, RuntimeValueProvenance> = {}
    for (const path of runtimeOverrideFieldPaths(focusOverrideRow)) out[path] = railLayerProvenance
    return out
  }, [focusOverrideRow, railLayerProvenance])

  // Resolve the inherited profile through the same precedence rules as the Go
  // controller, once per change of its inputs: a scenario-default layer that
  // lists hundreds of paths is laid over the script on every keystroke
  // otherwise. Most runtime sections replace as a whole; web_runtime is the
  // sole section whose populated top-level units overlay the lower layer.
  const focusScriptConfig = focusGroup?.scriptConfig
  // Keyed by content: the scenario builder and Create Test build the row
  // afresh on every render, and serializing it is cheaper than laying it over.
  const scenarioDefaultKey = JSON.stringify(scenarioDefault ?? null)
  const scenarioDefaultDraft = useMemo(() => runtimeDraftFromOverride(scenarioDefault), [scenarioDefaultKey]) // eslint-disable-line react-hooks/exhaustive-deps
  const scenarioListedPaths = useMemo(() => runtimeOverrideFieldPaths(scenarioDefaultDraft), [scenarioDefaultDraft])
  const inheritedOverride = useMemo(
    () => overrideFromRuntimeDraft(materializeRuntimeSettingsForApply(engineDefaults, focusScriptConfig, scenarioDefaultDraft)),
    [engineDefaults, focusScriptConfig, scenarioDefaultDraft],
  )

  if (groups.length === 0) {
    return (
      <div className="scenario-subpanel">
        <div className="scenario-assignment-header">
          <div>
            <Heading>Per-group runtime overrides</Heading>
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
  // Every protocol here is SOAP (POST XML): the GET/HTML cache and resource settings say they do not apply.
  const soapOnly = protocolsAreAllSoap(applicableProtocols && applicableProtocols.length > 0 ? applicableProtocols : [focusGroup.protocol])
  // The Browser Emulation tab is the HTTP replay identity; a browser group
  // edits the new-user cache toggle under HTTP Transport.
  const browserEmulationApplicable = fieldApplicable('browser_emulation')
    && (scopeMount ? applicableProtocols! : [focusGroup.protocol]).some(protocol => isBrowserEmulationTabApplicable(protocol))

  const inheritedBrowserEmulation: BrowserEmulationSettings = structuredClone(inheritedOverride?.browser_emulation ?? {})
  const effectiveBrowserEmulation: BrowserEmulationSettings =
    overlayRuntimeOverrideSection(inheritedBrowserEmulation, focusLayer, 'browser_emulation') ?? {}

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
  // No script value is known below the override rows: each member group's
  // script (or the one still loading) decides what an inheriting field runs with.
  const scriptValueUnknown = !focusGroup.scriptConfig && (multiGroupWithoutScript || Boolean(scriptLayerUnknown))
  const engineBadgeLabel = inheritedDefaultLabel
    || (scriptValueUnknown ? MULTI_GROUP_INHERITED_LABEL : RUNTIME_FIELD_SOURCE_LABEL.engine)
  // The paths the scenario row (the layer below this one) states: there the
  // inherited value is known; elsewhere it is the script's, when unknown.
  const inheritsUnknownScriptValue = (paths: readonly string[]): boolean => scriptValueUnknown
    && !paths.some(path => scenarioListedPaths.some(listed => pathUnder(path, listed) || pathUnder(listed, path)))
  const badgeLabelFor = (provenance: RuntimeValueProvenance): string | undefined => {
    if (provenance === groupProvenance) return groupBadgeLabel
    if (provenance === 'scenario_default') return scenarioBadgeLabel
    if (provenance === 'engine_default') return engineBadgeLabel
    return undefined
  }
  // Where no row sets a field and the script is unknown, the engine value
  // applies only to groups whose script leaves it unset.
  const summaryValueText = (effective: { value: string; source: RuntimeFieldSource }): string =>
    scriptValueUnknown && effective.source === 'engine' ? `Script value, else ${effective.value}` : effective.value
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
  const overrideValue = (path: string) => focusReader.value(path)
  const listedPaths = focusReader.fields
  // Provider- and mode-specific protocol fields (Solace message VPN, Event
  // Hubs processor fields, SMTP recipients) show where they apply. The mode
  // is read from the group's script; a mount without one (scenario, plan or
  // test wide) shows them all, since each member group's script decides.
  const knownScopeProtocols = scopeProtocols.filter((protocol): protocol is string => Boolean(protocol))
  const protocolValuesKnown = Boolean(focusGroup.scriptConfig)
  const protocolSpecShownContext = { effectiveAt, protocols: knownScopeProtocols, valuesKnown: protocolValuesKnown, overridden }
  // The rail search offers only fields a panel renders here.
  const hiddenProtocolSpecPaths = new Set(Object.values(PROTOCOL_OVERRIDE_FIELD_SPECS).flat()
    .filter(spec => !protocolOverrideSpecShown(spec, protocolSpecShownContext))
    .map(spec => `config.${spec.path}`))
  const shownSearchFields = hiddenProtocolSpecPaths.size === 0
    ? railSearchFields
    : railSearchFields.filter(field => !hiddenProtocolSpecPaths.has(field.path))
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
  const inlinePaths = createInlineOverridePaths()
  /** `alsoPaths` are further override paths the control writes: the field reads
   *  as overridden (with this layer's provenance) when any of them is listed,
   *  and the panel list does not show them again. */
  const field = (path: string, label: string, control: ReactNode, wide?: boolean, onReset?: () => void, alsoPaths: string[] = []) => {
    inlinePaths.add(path)
    for (const also of alsoPaths) inlinePaths.add(also)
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
        alsoPaths={alsoPaths}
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
    emitRow(isRuntimeDraftEmpty(next) ? undefined : next)
  }
  const editSection = (section: string, next: object) => {
    commit(applyRuntimeOverrideEdit(overrides[index], section, next as Record<string, unknown>))
  }
  const resetPaths = (...paths: string[]) => {
    commit(paths.reduce<ScenarioRuntimeSettingsDraft | undefined>((current, path) => resetOverrideField(current, path), overrides[index]) ?? { ...EMPTY_RUNTIME_DRAFT })
  }
  // What each tab component reads and writes on this layer.
  const tabContext: RuntimeOverrideTabContext = {
    row: overrides[index],
    draft,
    commit,
    editSection,
    resetPaths,
    overridden,
    overrideValue,
    boolOverride,
    stringOverride,
    triInherited,
    field,
  }

  const httpSettingsValue: HTTPSettings = {
    ...effectiveHttp,
    cache_enabled: effectiveBrowserEmulation.cache?.simulate_cache ?? effectiveHttp.cache_enabled,
  }
  // Where the effective value of some override paths comes from: the nearest
  // layer that sets any of them, in this mount's words. The request-defaults
  // chip and header preview name the layer of their own paths, so a group that
  // overrides only a timeout does not label inherited headers as its own.
  const originLabelFor = (...paths: string[]): string => {
    const sources = new Set(paths.map(fieldSource))
    const nearest = ([groupProvenance, 'scenario_default', 'script'] as RuntimeValueProvenance[]).find(provenance => sources.has(provenance)) ?? 'engine_default'
    return badgeLabelFor(nearest) ?? RUNTIME_FIELD_SOURCE_LABEL.script
  }
  // The whole HTTP section's source: a layer's whole (v1) section is that
  // layer's; a row that lists some of its fields leaves the rest inherited.
  const httpSectionSource = runtimeSectionSource('http', summaryLayers)
  const httpOriginLabel = httpSectionSource
    ? httpSectionSource.whole
      ? (httpSectionSource.layer === 0 ? groupBadgeLabel : scenarioBadgeLabel)
      : RUNTIME_FIELD_SOURCE_LABEL.mixed
    : focusGroup.scriptConfig?.http && Object.keys(focusGroup.scriptConfig.http).length > 0
      ? RUNTIME_FIELD_SOURCE_LABEL.script
      : engineBadgeLabel
  const webOriginLabel = originLabelFor('web_runtime.additional_attributes')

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
    { root: 'transaction_sla', label: 'Transaction SLAs' },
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
    return { value: text ?? (root === 'transaction_sla' ? 'None' : RUNTIME_FIELD_SOURCE_LABEL.engine), source }
  }

  // The environment variables the layers set, by name only (a value may be a
  // credential). The scenario's names are laid under this layer's: a name this
  // layer lists with no value is removed for it.
  const envPaths = listedPaths.filter(path => pathUnder(path, 'env'))
  const envNames = (() => {
    // A whole env listed here replaces the scenario's.
    const names = new Set(envPaths.includes('env') ? [] : Object.keys(scenarioDefault?.env ?? {}))
    const listedHere = [...Object.keys(draft.env ?? {}), ...envPaths.filter(path => path !== 'env').map(path => path.slice('env.'.length))]
    for (const name of listedHere) {
      if (overrideValue(`env.${name}`) === undefined) names.delete(name)
      else names.add(name)
    }
    return [...names].sort()
  })()
  // A row that lists env whole overlays its own names on the layers below, so
  // it carries only those: an inherited name (a masked credential included)
  // still comes from below until this layer edits it.
  const ownsEnvName = (name: string) => overridden(`env.${name}`)
    && (!envPaths.includes('env') || Object.prototype.hasOwnProperty.call(groupOverride?.env ?? {}, name))
  const envLowerMapKeys = (mapPath: string) => Object.keys(plainRecord(inheritedAt(mapPath)))
  const envSource: RuntimeFieldSource = envPaths.length === 0
    ? 'scenario'
    : envNames.some(name => !overridden(`env.${name}`)) ? 'mixed' : 'group'

  // The redaction rules the layers set: this layer's replace the scenario's.
  const redactionRulesValue: unknown = overridden('redaction_rules') ? overrideValue('redaction_rules') : scenarioDefault?.redaction_rules
  const redactionRulesShown: unknown[] = Array.isArray(redactionRulesValue) ? redactionRulesValue : []
  const redactionSource: RuntimeFieldSource = overridden('redaction_rules') ? 'group' : 'scenario'

  // Reset all returns every path this layer lists to inherited. A host that
  // cannot save environment variables and redaction rules keeps them.
  const resetAllKeptRoots: readonly string[] = editsEnvAndRedaction ? [] : RESET_ALL_KEPT_ROOTS
  const resetAllPaths = listedPaths.filter(path => !resetAllKeptRoots.some(root => pathUnder(path, root)))
  const keptRootsListed = resetAllKeptRoots.some(root => listedPaths.some(path => pathUnder(path, root)))
  const resetAll = () => {
    setResetAllPending(false)
    if (keptRootsListed) {
      resetPaths(...resetAllPaths)
      return
    }
    emitRow(undefined)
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
        const fields = blocked.paths.map(effectiveRuntimeFieldLabel).join(', ')
        const carry = blocked.paths.length === 1 ? 'carries a credential, which is' : 'carry credentials, which are'
        notices.push(`Not applied to ${nameOf(blocked.target)}: ${fields} ${carry} never copied between groups. Use the section's secret fields in ${groupLabel(focusGroup, index)}, then apply again.`)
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
        notices.push(`Credentials are not copied between groups: ${nameOf(withheld.target)} keeps its own ${withheld.paths.map(effectiveRuntimeFieldLabel).join(', ')}.`)
      }
    }
    const notice = notices.length > 0 ? notices.join(' ') : null
    setApplyNotice(notice)
    setApplyOpen(false)
    setApplyTargets([])
  }

  const pacingIsOpenWorkload = canonicalWorkloadModel(effectiveRunLogic.workload_model) === 'open'
  // The engine builds the quota pacer whenever pacing.quota is set, whatever
  // pacing.type is, and it throttles only LLM actions.
  // A scenario- or test-wide mount has no actions of its own: it offers the
  // quota editor unless the host says no member group runs LLM actions.
  const groupUsesLLMActions = multiGroupWithoutScript
    ? scopeUsesLLMActions ?? true
    // A host that does not know the script's actions (unset) offers the editor too.
    : focusGroup.scriptActions === undefined || scriptHasLLMActions({ actions: focusGroup.scriptActions })

  // Sections this row overrides that the group's protocol never reads, such as
  // a SOAP or Kafka section left behind when the group's script changed
  // protocol. Their tabs are hidden and the script never reads them (runs
  // also leave SOAP and native protocol sections out of the compiled config),
  // so the notice is the only place the author sees and removes them.
  const scopeProtocolKnown = scopeProtocols.some(protocol => (protocol || '').trim() !== '')
  const staleSectionCandidates: Array<{ root: string; label: string; applicable: boolean }> = [
    { root: 'http', label: 'HTTP transport', applicable: httpApplicable || browserApplicable },
    { root: 'browser', label: 'Browser', applicable: browserApplicable },
    // A browser group reads the new-user cache rows of browser emulation; the
    // rows it does not read are listed one by one below.
    { root: 'browser_emulation', label: 'Browser emulation', applicable: fieldApplicable('browser_emulation') },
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
  // Inside a section that applies, the settings no group protocol in scope
  // reads: a browser group's HTTP proxy, TLS or timeouts (it reads only HTTP
  // errors as warnings and the new-user cache rows of these sections).
  const pathReadBy = (path: string, protocol?: string) => runtimeProtocolFamily(protocol) === 'browser'
    ? browserReadsRuntimePath(path)
    : isRuntimeFieldApplicable(path.split('.')[0] as RuntimeFieldKey, protocol)
  const inSharedHttpSection = (path: string) => pathUnder(path, 'http') || pathUnder(path, 'browser_emulation')
  const unreadInScope = (path: string) => !scopeProtocols.some(protocol => pathReadBy(path, protocol))
  // A whole v1 section a browser group reads in part (its http section holds
  // HTTP errors as warnings) stands for each key it sets, so its proxy or
  // timeout is listed and reset on its own.
  const staleLeafPaths = scopeProtocolKnown
    ? [...new Set(listedPaths
      .filter(path => inSharedHttpSection(path) && !staleSections.some(section => pathUnder(path, section.root)))
      .flatMap(path => browserSharedSectionLeaves(path, overrideValue(path))))]
      .filter(unreadInScope)
    : []
  const staleEntries: Array<{ key: string; label: string; paths: string[] }> = [
    ...staleSections.map(section => ({ key: section.root, label: section.label, paths: [section.root] })),
    ...staleLeafPaths.map(path => ({ key: path, label: catalogLabel(path), paths: [path] })),
  ]
  // Resetting one key of a whole v1 section lists the section's other keys
  // (so they keep their meaning). The ones that set nothing (unset or the
  // zero value) and that no group in scope reads change nothing, so they go
  // with it rather than turning up here as settings to reset.
  const resetStalePaths = (...paths: string[]) => {
    let next = paths.reduce<ScenarioRuntimeSettingsDraft | undefined>((current, path) => resetOverrideField(current, path), overrides[index])
    const reader = prepareRuntimeOverrideReader(next)
    const inert = reader.fields.filter(path => inSharedHttpSection(path) && unreadInScope(path)
      && runtimeOverrideValueIsEmpty(reader.value(path)))
    next = inert.reduce<ScenarioRuntimeSettingsDraft | undefined>((current, path) => resetOverrideField(current, path), next)
    commit(next ?? { ...EMPTY_RUNTIME_DRAFT })
  }
  const removeStaleSections = () => resetStalePaths(...staleEntries.flatMap(entry => entry.paths))
  // Entries a newer build (or a since-renamed field) left in this layer's
  // override_fields: the API refuses to save or run the layer until they go.
  const unrecognizedPaths = unrecognizedRuntimeOverrideFields(overrides[index])
  // config.base_url reads as the Author view names it for the script's
  // protocol (WebSocket URL, gRPC target); a mount spanning protocols that name
  // it differently uses the catalog's Base URL.
  const baseUrlLabels = new Set(scopeProtocols.map(protocol => baseUrlFieldLabel(protocol)))
  const baseUrlLabel = baseUrlLabels.size === 1 ? [...baseUrlLabels][0] : catalogLabel('base_url')
  // The legend lists the kinds this mount's fields can carry, in its own words.
  // A field reads as Script value only when the mount has a script to read
  // (fieldSource); scope-wide mounts fold it into their inherited label. The
  // scenario-row kind shows only where that row is this layer or the host
  // passes one below it (fieldSource reads no other).
  const railProvenanceKinds: RuntimeValueProvenance[] = [
    ...(groupProvenance === 'scenario_default' ? [] : ['group_override' as const]),
    ...(groupProvenance === 'scenario_default' || scenarioDefault !== undefined ? ['scenario_default' as const] : []),
    ...(focusGroup.scriptConfig ? ['script' as const] : []),
    'engine_default',
  ]
  const railProvenanceLabels: Partial<Record<RuntimeValueProvenance, string>> = {
    [groupProvenance]: groupBadgeLabel,
    ...(groupProvenance === 'scenario_default' ? {} : { scenario_default: scenarioBadgeLabel }),
    engine_default: engineBadgeLabel,
  }
  // The canonical groups are the navigation: a pill shows every setting of its
  // group, and a search hit or override it stands for takes focus there.
  const selectCanonicalGroup = (groupId: CanonicalRuntimeGroupId, focusPaths: string[]) => {
    setView(groupId)
    setLastGroup(groupId)
    setRailFocusPaths(focusPaths)
  }

  // The panel's overridden paths that no control on it shows (sub-editor
  // fields, checkbox cards, whole v1 sections), each with its own reset action.
  // A panel shared by several groups lists only the paths of the group shown,
  // and an HTTP panel only the paths of its own sub-sections. The list is
  // built when React renders it, after every field() call of this render, so
  // it may sit anywhere in a panel.
  const panelOverrides = (tab: RuntimeTabId, groupId?: CanonicalRuntimeGroupId, httpSubTabs?: readonly HttpSubTabId[]) => (
    <AfterInlineFields>
      {() => {
        const roots = TAB_PATH_ROOTS[tab] ?? []
        const entries = listedPaths
          .filter(path => roots.some(root => pathUnder(path, root)))
          .filter(path => {
            if (!httpSubTabs) return true
            const location = pathUnder(path, 'browser') ? 'browser_emulation' : httpSubTabForTransport(getRuntimeFieldLocation(path, 'http')?.httpTransportTab)
            return httpSubTabs.includes(location)
          })
          .filter(path => !groupId || (pathUnder(path, 'browser') ? browserOverrideGroup(path) === groupId : overridePathInGroup(path, groupId)))
          .filter(path => !inlinePaths.has(path))
          .map(path => ({ path, value: overrideValue(path) }))
        return <RuntimeOverridePanelList entries={entries} provenance={groupProvenance} badgeLabel={groupBadgeLabel} onReset={path => resetPaths(path)} />
      }}
    </AfterInlineFields>
  )

  const protocolField = (path: string, label: string, control: ReactNode, wide?: boolean, onReset?: () => void, ownsChildren?: boolean, alsoPaths?: string[]) => {
    if (ownsChildren) inlinePaths.addPrefix(path)
    return field(path, label, control, wide, onReset, alsoPaths)
  }
  const protocolTab = (section: RuntimeProtocolSectionKey | 'websocket', groupId: CanonicalRuntimeGroupId) => (
    <>
      {renderProtocolOverrideFields({
        section,
        effectiveAt,
        inheritedAt,
        overridden,
        overrideValue,
        edit: update => commit(update(overrides[index])),
        renderField: protocolField,
        groupId,
        protocols: knownScopeProtocols,
        valuesKnown: protocolValuesKnown,
        companionRail,
      })}
      {panelOverrides(section, groupId)}
    </>
  )

  // The panels each canonical group shows, in order. A protocol's own settings
  // are one sub-section per group they belong to (Kafka TLS and SASL under
  // Security, its timeouts under Transport).
  // The HTTP transport panels are for HTTP-family groups: a browser group
  // takes its proxy, TLS, credentials and timeouts from its browser settings,
  // and edits the shared rows it honors in its Browser (Playwright) sub-section.
  const httpTransportApplicable = httpApplicable && scopeProtocols.some(protocol => isHttpTransportTabApplicable(protocol))
  const protocolSections: Array<RuntimeProtocolSectionKey | 'websocket'> = [
    ...(fieldApplicable('websocket') ? ['websocket' as const] : []),
    ...RUNTIME_PROTOCOL_OVERRIDE_SECTIONS.filter(section => protocolSectionApplicable(section)),
  ]
  const protocolPanels = (groupId: CanonicalRuntimeGroupId): OverridePanel[] => protocolSections
    .filter(section => protocolOverrideSectionGroups(section).includes(groupId))
    .map(section => ({ key: section, heading: PROTOCOL_OVERRIDE_TAB_LABELS[section], render: () => protocolTab(section, groupId) }))
  const httpPanel = (subTabs: HttpSubTabId[]): OverridePanel[] => {
    const shown = subTabs.filter(id => id !== 'browser_emulation' || browserApplicable)
    if (!httpTransportApplicable || shown.length === 0) return []
    return [{
      key: 'http',
      render: () => (
        <HttpTransportOverrideTab
          ctx={tabContext}
          subTabs={shown}
          protocol={focusGroup.protocol}
          scriptActions={focusGroup.scriptActions}
          scriptBaseURL={focusGroup.scriptConfig?.base_url}
          browserApplicable={browserApplicable}
          clearCacheForNewUserShown={browserApplicable && !browserEmulationApplicable}
          effectiveHttp={effectiveHttp}
          inheritedHttp={inheritedHttp}
          effectiveSoap={effectiveSoap}
          inheritedSoap={inheritedSoap}
          effectiveBrowser={effectiveBrowser}
          inheritedBrowser={inheritedBrowser}
          effectiveBrowserEmulation={effectiveBrowserEmulation}
          inheritedBrowserEmulation={inheritedBrowserEmulation}
          effectiveWebRuntime={effectiveWebRuntimeForHTTP3}
          httpSettingsValue={httpSettingsValue}
          httpOriginLabel={httpOriginLabel}
          webOriginLabel={webOriginLabel}
          originLabelFor={originLabelFor}
          soapOnly={soapOnly}
        >
          {panelOverrides('http_transport', undefined, shown)}
        </HttpTransportOverrideTab>
      ),
    }]
  }
  // The browser settings of a group the scenario editor leaves to the script, said where they would sit.
  const browserScriptOnlyNote = (groupId: CanonicalRuntimeGroupId): ReactNode => {
    const labels = SCENARIO_BROWSER_SCRIPT_ONLY
      .filter(entry => RUNTIME_CONFIG_FIELDS.some(field => pathUnder(field.path, `config.${entry.prefix}`) && field.group === groupId && field.scopes.includes('scenario')))
      .map(entry => entry.label)
    if (labels.length === 0) return null
    const list = labels.length === 1 ? labels[0] : `${labels.slice(0, -1).join(', ')} and ${labels[labels.length - 1]}`
    return <p className="form-hint" data-testid={`browser-script-only-note-${groupId}`}>{`Browser ${list} ${labels.length === 1 && !labels[0].endsWith('s') ? 'is' : 'are'} edited on the script.`}</p>
  }
  // The Playwright browser's settings, in the group the catalog files each
  // under; a group with no browser control holds the sub-section only while
  // the layer overrides one of its browser settings (listed with its reset).
  const browserPanel = (groupId: CanonicalRuntimeGroupId): OverridePanel[] => {
    if (!browserApplicable) return []
    const listed = listedPaths.some(path => pathUnder(path, 'browser') && browserOverrideGroup(path) === groupId)
    if (!SCENARIO_BROWSER_CONTROL_GROUPS.has(groupId) && !listed) return []
    return [{
      key: 'browser',
      render: () => (
        <HttpTransportOverrideTab
          ctx={tabContext}
          subTabs={['browser_emulation']}
          browserGroup={groupId}
          browserSharedControls={!httpTransportApplicable}
          protocol={focusGroup.protocol}
          scriptActions={focusGroup.scriptActions}
          scriptBaseURL={focusGroup.scriptConfig?.base_url}
          browserApplicable={browserApplicable}
          effectiveHttp={effectiveHttp}
          inheritedHttp={inheritedHttp}
          effectiveSoap={effectiveSoap}
          inheritedSoap={inheritedSoap}
          effectiveBrowser={effectiveBrowser}
          inheritedBrowser={inheritedBrowser}
          effectiveBrowserEmulation={effectiveBrowserEmulation}
          inheritedBrowserEmulation={inheritedBrowserEmulation}
          effectiveWebRuntime={effectiveWebRuntimeForHTTP3}
          httpSettingsValue={httpSettingsValue}
          httpOriginLabel={httpOriginLabel}
          webOriginLabel={webOriginLabel}
          originLabelFor={originLabelFor}
        >
          {renderProtocolOverrideFields({
            section: 'browser',
            effectiveAt,
            inheritedAt,
            overridden,
            overrideValue,
            edit: update => commit(update(overrides[index])),
            renderField: protocolField,
            groupId,
            companionRail,
          })}
          {browserScriptOnlyNote(groupId)}
          {panelOverrides('http_transport', groupId, ['browser_emulation'])}
        </HttpTransportOverrideTab>
      ),
    }]
  }
  const soapPanel = (part: 'envelope' | 'ws_security', groupId: CanonicalRuntimeGroupId): OverridePanel[] => soapApplicable ? [{
    key: 'soap',
    heading: 'SOAP',
    render: () => (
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
          part={part}
        />
        {panelOverrides('soap', groupId)}
      </>
    ),
  }] : []
  // Both Java VUser sub-sections (behavior, JVM sharing) say when this layer
  // overrides the script's Java VUser settings, with the action that clears it.
  const javaOverrideBanner = draft.java_vuser ? (
    <div className="runtime-override-active-banner">
      <span>Overriding the script's Java VUser settings.</span>
      <button type="button" className="link-button" aria-label="Reset to inherited (Java VUser settings)" onClick={() => clearField('java_vuser')}>
        Reset to inherited
      </button>
    </div>
  ) : null
  // A Java VUser on/off setting: Inherit, or this layer's Enabled / Disabled.
  const javaBooleanField = (path: string, label: string) => field(path, label, (
    <TriStateOverrideSelect
      label={label}
      value={boolOverride(path)}
      inheritedValue={triInherited(path, Boolean(pathValueIn(inheritedJava, path)), Boolean(pathValueIn(effectiveJava, path)))}
      onChange={next => (next === undefined ? resetPaths(path) : editSection('java_vuser', { [path.slice('java_vuser.'.length)]: next }))}
    />
  ))
  const javaSharingField = () => {
    inlinePaths.add('java_vuser.vusers_per_jvm')
    return field(
      'java_vuser.jvm_sharing',
      'JVM sharing',
      <JavaEnvSettingsFields
        idPrefix={`group-${index}-java-vuser`}
        part="sharing"
        value={effectiveJava}
        onChange={patchJavaVuser}
        listOverrideInherits
      />,
      true,
      () => resetPaths('java_vuser.jvm_sharing', 'java_vuser.vusers_per_jvm'),
      ['java_vuser.vusers_per_jvm'],
    )
  }
  const javaSpecFields = (groupId: CanonicalRuntimeGroupId) => renderProtocolOverrideFields({
    section: 'java_vuser',
    paths: JAVA_ENV_SPEC_PATHS,
    effectiveAt,
    inheritedAt,
    overridden,
    overrideValue,
    edit: update => commit(update(overrides[index])),
    renderField: protocolField,
    groupId,
    companionRail,
  })
  const groupPanels: Record<CanonicalRuntimeGroupId, OverridePanel[]> = {
    target_identity: [
      {
        key: 'target',
        heading: 'Script target',
        render: () => (
          <TargetIdentityOverrideTab
            ctx={tabContext}
            baseURLApplicable={baseURLApplicable}
            baseUrlLabel={baseUrlLabel}
            inheritedBaseURL={inheritedBaseURL}
            browserEmulationApplicable={browserEmulationApplicable}
            httpTransportApplicable={httpTransportApplicable}
          >
            {panelOverrides('target')}
          </TargetIdentityOverrideTab>
        ),
      },
      ...(editsEnvAndRedaction ? [{
        key: 'env',
        heading: 'Environment variables',
        // One field for the whole map: it reads as overridden while this layer lists any name, and its reset returns every name.
        render: () => protocolField('env', ENV_OVERRIDE_SPEC.label, (
          <div data-testid="scenario-env-overrides">
            <MapOverrideEditor
              spec={ENV_OVERRIDE_SPEC}
              effective={plainRecord(effectiveAt('env'))}
              inherited={plainRecord(inheritedAt('env'))}
              overridden={overridden}
              owns={ownsEnvName}
              hideLabel
              setPath={(path, value) => commit(setOverrideField(overrides[index], path, value, { lowerMapKeys: envLowerMapKeys }))}
              resetPath={path => commit(resetOverrideField(overrides[index], path, { lowerMapKeys: envLowerMapKeys }))}
            />
            {!companionRail && (
              <small className="form-hint">Scripts read these as {'{{env.NAME}}'}. Names are case-sensitive. {credentialReferencesOnly
                ? 'A credential-named variable takes a {{secret.NAME}} reference to a project secret; a typed value is refused.'
                : 'A credential value is stored as a project secret.'} Removing an inherited variable runs it empty for this layer.</small>
            )}
          </div>
        ), true, () => resetPaths(...envPaths), true, envPaths),
      }] : []),
      ...browserPanel('target_identity'),
      ...protocolPanels('target_identity'),
    ],
    run_logic_pacing: [
      {
        key: 'run_logic',
        heading: 'Run logic',
        render: () => (
          <RunLogicOverrideTab
            ctx={tabContext}
            effective={effectiveRunLogic}
            inherited={inheritedRunLogic}
            inheritedIterations={inheritedIterations}
            effectivePacing={effectivePacing}
            effectiveAt={effectiveAt}
            javaVuserApplicable={javaVuserApplicable}
            openWorkload={pacingIsOpenWorkload}
          >
            {panelOverrides('run_logic')}
          </RunLogicOverrideTab>
        ),
      },
      {
        key: 'pacing',
        heading: 'Iteration pacing',
        render: () => (
          <PacingOverrideTab
            ctx={tabContext}
            effective={effectivePacing}
            inherited={inheritedPacingExt}
            openWorkload={pacingIsOpenWorkload}
            usesLLMActions={groupUsesLLMActions}
          >
            {panelOverrides('pacing')}
          </PacingOverrideTab>
        ),
      },
      ...browserPanel('run_logic_pacing'),
    ],
    think_time: [{
      key: 'think_time',
      heading: 'Think time',
      render: () => (
        <ThinkTimeOverrideTab
          ctx={tabContext}
          effective={effectiveThink}
          inherited={inheritedThink}
          draftScope={`${draftScope ?? ''}:${index}:${focusGroup.scriptId}`}
        >
          {panelOverrides('think_time')}
        </ThinkTimeOverrideTab>
      ),
    }],
    transport_connections: [
      ...httpPanel(['connection', 'timeouts']),
      ...browserPanel('transport_connections'),
      ...protocolPanels('transport_connections'),
      ...(javaVuserApplicable ? [{
        key: 'java_env',
        heading: 'Java VUser',
        render: () => (
          <>
            {javaOverrideBanner}
            {/* JVM sharing is a Transport & connections setting in the catalog:
                one control with its badge and reset, never also a list row. */}
            {javaSharingField()}
            {javaSpecFields('transport_connections')}
            {panelOverrides('java_env', 'transport_connections')}
          </>
        ),
      }] : []),
    ],
    security_proxy_auth: [
      ...httpPanel(['tls', 'proxy', 'authentication']),
      ...browserPanel('security_proxy_auth'),
      ...soapPanel('ws_security', 'security_proxy_auth'),
      ...protocolPanels('security_proxy_auth'),
    ],
    protocol_behavior_session: [
      ...httpPanel(['request_defaults', 'session_cache']),
      ...browserPanel('protocol_behavior_session'),
      ...(browserEmulationApplicable ? [{
        key: 'browser_emulation',
        heading: 'Browser emulation',
        render: () => (
          <BrowserEmulationOverrideTab
            ctx={tabContext}
            catalog={browserEmulationCatalog}
            effective={effectiveBrowserEmulation}
            inherited={inheritedBrowserEmulation}
            httpSettingsValue={httpSettingsValue}
            onClearOverride={() => clearField('browser_emulation')}
            onOpenSessionCache={() => setRailFocusPaths(['http.cache_enabled'])}
            soapOnly={soapOnly}
          >
            {panelOverrides('browser_emulation')}
          </BrowserEmulationOverrideTab>
        ),
      }] : []),
      ...(webRuntimeApplicable ? [{
        key: 'web_http',
        heading: 'Web HTTP/HTML compatibility',
        render: () => (
          <>
            <WebHttpTab key={`web-http-${index}`} web={draft.web_runtime} inheritedWeb={inheritedWeb} setWeb={setWebRuntime} overridden={overridden} resetPath={path => resetPaths(path)} soapOnly={soapOnly}
              // A list or map is one override unit: the field owns the paths under it.
              renderField={(path, label, control, wide) => protocolField(path, label, control, wide, undefined, true)} />
            {panelOverrides('web_http')}
          </>
        ),
      }] : []),
      ...soapPanel('envelope', 'protocol_behavior_session'),
      ...(javaVuserApplicable ? [{
        key: 'java_env',
        heading: 'Java VUser',
        render: () => (
          <>
            {javaOverrideBanner}
            <JavaEnvSettingsFields
              idPrefix={`group-${index}-java-vuser`}
              part="behavior"
              value={effectiveJava}
              importedVMParameters={focusGroup.importedJavaVMParameters}
              onChange={patchJavaVuser}
              listOverrideInherits
              // A control that writes several paths resets them together.
              renderField={(path, label, control, wide, _onReset, alsoPaths = []) => field(path, label, control, wide, () => resetPaths(path, ...alsoPaths), alsoPaths)}
              renderBoolean={javaBooleanField}
              dedicatedClassLoaderNote="Each Java VUser keeps its own Actions instance and child loader for its full lifecycle when enabled, and its own JVM unless the group uses shared JVMs."
            />
            {javaSpecFields('protocol_behavior_session')}
            {panelOverrides('java_env', 'protocol_behavior_session')}
          </>
        ),
      }] : []),
      ...protocolPanels('protocol_behavior_session'),
    ],
    errors_logging_diagnostics: [
      {
        key: 'error_handling',
        heading: 'Error handling and logging',
        render: () => (
          <ErrorsLoggingOverrideTab
            draft={draft}
            inheritedResults={inheritedOverride?.results}
            showMessageDetail={fieldApplicable('results') && Boolean(exchangeCaptureApplicable)}
            showPropertyAnalytics={fieldApplicable('results')}
            showProtocolMix={fieldApplicable('results') && scopeProtocols.some(protocol => runtimeCatalogPathAppliesToProtocol('results.protocol_mix.min_samples', protocol))}
            inheritedError={inheritedError}
            effectiveError={effectiveError}
            inheritedLog={inheritedLog}
            effectiveLog={effectiveLog}
            explicitInheritedContinueOnError={explicitInheritedContinueOnError}
            overridden={overridden}
            overrideValue={overrideValue}
            boolOverride={boolOverride}
            triInherited={triInherited}
            editSection={editSection}
            setPath={(path, value) => commit(setOverrideField(overrides[index], path, value))}
            resetPaths={resetPaths}
            renderField={field}
          >
            {panelOverrides('error_handling')}
          </ErrorsLoggingOverrideTab>
        ),
      },
      {
        key: 'transaction_sla',
        heading: 'Transaction SLAs',
        render: () => {
          inlinePaths.addPrefix('transaction_sla.transactions')
          const focusEmittingNames = focusGroup.emittingTransactionNames
            ?? (focusGroup.scriptActions !== undefined
              ? collectScriptTransactionNames({
                  init: [],
                  actions: focusGroup.scriptActions,
                  teardown: [],
                  config: focusGroup.scriptConfig,
                }).slice(0, MAX_TRANSACTION_SLA_ENTRIES)
              : undefined)
          return (
            <TransactionSlaOverrideTab
              ctx={tabContext}
              draftScope={`${draftScope ?? ''}:${index}:${focusGroup.scriptId}`}
              scriptConfig={focusGroup.scriptConfig}
              emittingTransactionNames={focusEmittingNames}
              scenarioRow={scenarioDefault}
              groupRow={overrides[index]}
              editingScenarioRow={groupProvenance === 'scenario_default'}
              multiGroupWithoutScript={multiGroupWithoutScript}
              scriptValueUnknown={scriptValueUnknown}
              memberGroups={memberGroups}
              legacyScenarioBlanketMs={legacyScenarioBlanketMs}
              legacyGroupBlanketMs={legacyGroupBlanketMs}
              groupBadgeLabel={groupBadgeLabel}
              scenarioBadgeLabel={scenarioBadgeLabel}
              fieldErrors={fieldErrors}
              onSaveTransaction={(txName: string, target: TransactionSLATarget, existingFocusKey?: string) => {
                const key = existingFocusKey ?? txName
                const path = `transaction_sla.transactions.${key}`
                if (!target.disabled && target.threshold_ms === undefined && target.required_met_pct === undefined) {
                  resetPaths(path)
                  return
                }
                commit(setOverrideField(overrides[index], path, target))
              }}
              onResetTransaction={(txName: string, existingFocusKey?: string) => {
                resetPaths(`transaction_sla.transactions.${existingFocusKey ?? txName}`)
              }}
              onSetDefaultThresholdMs={thresholdMs => {
                if (thresholdMs === undefined) resetPaths('transaction_sla.default_threshold_ms')
                else commit(setOverrideField(overrides[index], 'transaction_sla.default_threshold_ms', thresholdMs))
              }}
              onSetDefaultRequiredMetPct={pct => {
                if (pct === undefined) resetPaths('transaction_sla.default_required_met_pct')
                else commit(setOverrideField(overrides[index], 'transaction_sla.default_required_met_pct', pct))
              }}
              onValidationChange={onValidationChange}
            >
              {panelOverrides('transaction_sla')}
            </TransactionSlaOverrideTab>
          )
        },
      },
      ...(editsEnvAndRedaction ? [{
        key: 'redaction_rules',
        heading: 'Redaction rules',
        render: () => field('redaction_rules', catalogLabel('redaction_rules'), (
          <RedactionRulesOverrideEditor
            // One editor per group row: the rows it holds on screen (a rule
            // whose pattern was cleared) belong to this group only.
            key={`redaction-rules-${typingScope}`}
            hideHeadingLabel
            effective={Array.isArray(effectiveAt('redaction_rules')) ? effectiveAt('redaction_rules') as RedactionRule[] : []}
            inheritsRules={Array.isArray(inheritedAt('redaction_rules')) && (inheritedAt('redaction_rules') as RedactionRule[]).length > 0}
            onRules={rules => commit(setOverrideField(overrides[index], 'redaction_rules', rules))}
            onReset={() => resetPaths('redaction_rules')}
          />
        ), true),
      }] : []),
      ...browserPanel('errors_logging_diagnostics'),
      ...protocolPanels('errors_logging_diagnostics'),
    ],
  }
  const viewGroup = view === 'summary' ? null : getCanonicalRuntimeGroup(view)
  const viewPanels = view === 'summary' ? [] : groupPanels[view]
  const headedPanels = viewPanels.length > 1 || viewPanels.some(panel => panel.key === 'http' || panel.key === 'browser')
  const scopeProtocolLabel = railProtocolBadge ?? formatScriptProtocolLabel(railProtocol)

  const resetAllButton = resetAllPaths.length > 0 && !resetAllPending ? (
    <button type="button" className="btn btn-secondary btn-sm" onClick={() => setResetAllPending(true)} data-testid="runtime-reset-all">
      Reset all to inherited
    </button>
  ) : null

  const applyPanelAvailable = !hideApplyPanel && groups.length > 1
  return (
    <InheritedScriptValueProvider unknown={inheritsUnknownScriptValue}>
    <TypingRecordContext.Provider value={typingStore}>
    <CredentialReferencesOnlyContext.Provider value={credentialReferencesOnly}>
    <div className="scenario-subpanel" data-runtime-editor-mode="scenario" data-runtime-compact={compactChrome ? 'true' : undefined} ref={editorRootRef}>
      {compactChrome ? (
        <Heading className="sr-only">{title || 'Per-group runtime overrides'}</Heading>
      ) : (
        <div className="scenario-assignment-header">
          <div>
            <Heading>{title || 'Per-group runtime overrides'}</Heading>
            <p>{description || 'Set runtime for one group; unset fields inherit the script default. Use “Apply to groups” to copy a group’s settings to the others.'}</p>
          </div>
          {resetAllButton}
        </div>
      )}
      {resetAllPending && resetAllPaths.length > 0 && (
        <div className="form-hint" role="group" aria-label="Reset all overrides" data-testid="runtime-reset-all-confirm">
          <p>
            Reset {resetAllPaths.length} {resetAllPaths.length === 1 ? 'override' : 'overrides'} in this layer to inherited?
            {keptRootsListed ? ' Environment variables and redaction rules are kept.' : ''}
          </p>
          <ul data-testid="runtime-reset-all-paths">
            {resetAllPaths.map(path => <li key={path}>{effectiveRuntimeFieldLabel(path)}</li>)}
          </ul>
          <button type="button" className="btn btn-ghost btn-sm" onClick={() => setResetAllPending(false)}>
            Cancel
          </button>
          {' '}
          <button type="button" className="btn btn-sm btn-danger" onClick={resetAll} data-testid="runtime-reset-all-confirm-button">
            Reset all
          </button>
        </div>
      )}

      {!hideGroupSelector && groups.length > 1 && (
        <div className="scenario-browser-grid">
          <label>
            <span>Script group</span>
            <select
              className="settings-input"
              value={index}
              onChange={event => onFocusChange(Number(event.target.value))}
              aria-label="Script group"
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

      {unrecognizedPaths.length > 0 && (
        <div className="form-hint" role="note" data-testid="runtime-unrecognized-paths-notice">
          <p>
            Settings this version does not recognize: {unrecognizedPaths.join(', ')}.
            {' '}Runs of this layer are refused, and it cannot be saved, until they are removed.
          </p>
          <div className="runtime-override-notice-actions">
            {unrecognizedPaths.map(path => (
              <button key={path} type="button" className="link-button runtime-override-unrecognized-remove" onClick={() => resetPaths(path)} data-testid="runtime-unrecognized-path-remove" data-path={path}>
                Remove {path}
              </button>
            ))}
          </div>
        </div>
      )}

      {staleEntries.length > 0 && (
        <div className="form-hint" role="note" data-testid="runtime-stale-sections-notice">
          <p>
            Settings that no longer apply: {staleEntries.map(entry => entry.label).join(', ')}.
            {' '}{focusGroup.protocol && !(applicableProtocols && applicableProtocols.length > 0) ? `This group's ${formatScriptProtocolLabel(focusGroup.protocol)} script` : 'No group in this scope'} does not use them, so they have no effect on its runs.
          </p>
          <ul className="runtime-stale-settings-list">
            {staleEntries.map(entry => (
              <li key={entry.key} data-stale-path={entry.key}>
                <span>{entry.label}</span>{' '}
                <button type="button" className="link-button" onClick={() => resetStalePaths(...entry.paths)} aria-label={`Reset (${entry.label})`} data-testid={`runtime-stale-reset-${entry.key}`}>
                  Reset
                </button>
              </li>
            ))}
          </ul>
          {staleEntries.length > 1 && (
            <div className="runtime-override-notice-actions">
              <button type="button" className="link-button runtime-stale-sections-remove" onClick={removeStaleSections} data-testid="runtime-stale-sections-remove">
                Remove settings that no longer apply
              </button>
            </div>
          )}
        </div>
      )}

      <CanonicalRuntimeGroupRail
        mode="scenario"
        compact={compactChrome}
        leadingControl={compactChrome ? scopeSelectorControl : undefined}
        trailingControl={compactChrome ? resetAllButton : undefined}
        modeBadgeLabel={overrideLabel ? `${overrideLabel}s` : undefined}
        protocol={railProtocol}
        protocolBadgeLabel={railProtocolBadge}
        currentGroupId={view === 'summary' ? lastGroup : view}
        onSelectGroup={selectCanonicalGroup}
        catalogFields={railCatalogFields}
        searchFields={shownSearchFields}
        provenance={railProvenance}
        overrideGroupForPath={railOverrideGroup}
        provenanceKinds={railProvenanceKinds}
        provenanceLabels={railProvenanceLabels}
        leadingEntry={{ label: 'Summary', active: view === 'summary', onSelect: () => { setView('summary'); setRailFocusPaths([]) }, testId: 'runtime-editor-summary-entry' }}
      />

      <div
        ref={viewRef}
        tabIndex={-1}
        className="scenario-run-settings-tab-panel runtime-override-tab-panel runtime-override-group-view"
        role="region"
        aria-label={viewGroup ? viewGroup.label : 'Summary'}
        data-runtime-view={view}
      >
        {view === 'summary' && (
          // The table scrolls inside its own keyboard stop at narrow widths,
          // so the view stays a focus target only (tabIndex -1).
          <div className="runtime-override-summary-wrap" tabIndex={0} role="region" aria-label="Runtime settings summary table">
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
              {/* The HTTP transport row (version, TLS, proxy, timeout) is for HTTP-family groups:
                  a browser group takes those from its browser settings. */}
              {SUMMARY_FIELDS.filter(field => fieldApplicable(field) && (field !== 'http' || httpTransportApplicable)).map(field => {
                const effective = summaryField(field)
                return (
                  <tr key={field} className="runtime-override-row">
                    <td>{FIELD_LABELS[field]}</td>
                    <td>{summaryValueText(effective)}</td>
                    <td><span className={`runtime-source-badge source-${effective.source}`}>{summarySourceLabel(effective.source)}</span></td>
                    <td>
                      {fieldHasOverride(field) && (
                        <ResetToInheritedButton fieldLabel={FIELD_LABELS[field]} onReset={() => clearField(field)} />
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
                    <td>{summaryValueText(effective)}</td>
                    <td><span className={`runtime-source-badge source-${effective.source}`}>{summarySourceLabel(effective.source)}</span></td>
                    <td>
                      {overridden(root) && (
                        <ResetToInheritedButton fieldLabel={label} onReset={() => resetPaths(root)} />
                      )}
                    </td>
                  </tr>
                )
              })}
              {(envNames.length > 0 || envPaths.length > 0) && (
                <tr className="runtime-override-row" data-summary-section="env" data-testid="runtime-summary-row-env">
                  <td>Environment variables</td>
                  <td>{envNames.length > 0 ? envNames.join(', ') : 'None'}</td>
                  <td><span className={`runtime-source-badge source-${envSource}`}>{summarySourceLabel(envSource)}</span></td>
                  <td>
                    {envPaths.length > 0 && (editsEnvAndRedaction
                      ? <ResetToInheritedButton fieldLabel="Environment variables" onReset={() => resetPaths(...envPaths)} />
                      : <span className="form-hint">{ENV_REDACTION_EDITED_ELSEWHERE}</span>)}
                  </td>
                </tr>
              )}
              {(redactionRulesShown.length > 0 || overridden('redaction_rules')) && (
                <tr className="runtime-override-row" data-summary-section="redaction_rules" data-testid="runtime-summary-row-redaction_rules">
                  <td>{catalogLabel('redaction_rules')}</td>
                  <td>{redactionRulesShown.length > 0 ? `${redactionRulesShown.length} ${redactionRulesShown.length === 1 ? 'rule' : 'rules'}` : 'None'}</td>
                  <td><span className={`runtime-source-badge source-${redactionSource}`}>{summarySourceLabel(redactionSource)}</span></td>
                  <td>
                    {overridden('redaction_rules') && (editsEnvAndRedaction
                      ? <ResetToInheritedButton fieldLabel={catalogLabel('redaction_rules')} onReset={() => resetPaths('redaction_rules')} />
                      : <span className="form-hint">{ENV_REDACTION_EDITED_ELSEWHERE}</span>)}
                  </td>
                </tr>
              )}
            </tbody>
          </table>
          </div>
        )}

        {viewGroup && viewPanels.length === 0 && (
          <p className="form-hint" role="status" data-testid="runtime-override-group-empty">
            No {viewGroup.label.toLowerCase()} settings apply to {scopeProtocolLabel} {scopeMount ? 'groups in this scope' : 'scripts'}.
          </p>
        )}
        {viewPanels.map(panel => {
          const panelHasHeading = headedPanels && (Boolean(panel.heading) || panel.key === 'http' || panel.key === 'browser')
          const subheadingLevel = headingLevel === 'h3' && !panelHasHeading ? 'h4' : 'h5'
          return (
            <section key={panel.key} className="runtime-group-subsection runtime-override-subsection" data-override-panel={panel.key}>
              {headedPanels && panel.heading && <h4 className="runtime-group-subsection-heading">{panel.heading}</h4>}
              <RuntimeSubheadingProvider level={subheadingLevel}>{panel.render()}</RuntimeSubheadingProvider>
            </section>
          )
        })}
      </div>

      {/* The callback interval keeps its compact row beside the groups (the run settings dialog edits it there); a group showing the WebSocket settings holds it. */}
      {fieldApplicable('websocket') && !(view === WEBSOCKET_CALLBACK_GROUP && viewPanels.some(panel => panel.key === 'websocket')) && <div className="runtime-apply-row">{field('websocket.callback_interval_ms', catalogLabel('websocket.callback_interval_ms'), <label><span>{catalogLabel('websocket.callback_interval_ms')}</span><input className="settings-input" type="number" min={0} max={60000} step={1} value={draft.websocket?.callback_interval_ms ?? ''} placeholder={inheritsUnknownScriptValue(['websocket.callback_interval_ms']) ? INHERIT_SCRIPT_VALUE : inheritLabel(inheritedOverride?.websocket?.callback_interval_ms ?? runtimeConfigField('config.websocket.callback_interval_ms')?.default)} onChange={event => editSection('websocket', { callback_interval_ms: parseIntegerInput(event.target.value, 0, 60000) })} /></label>)}</div>}
      {applyPanelAvailable && (
      <div className="runtime-apply-row">
        <button type="button" className="btn btn-sm btn-secondary" onClick={() => setApplyOpen(open => !open)} disabled={groups.length < 2}>
          Apply to groups…
        </button>
        {applyNotice && <div className="form-hint" role="status" data-testid="runtime-apply-notice">{applyNotice}</div>}
        {applyOpen && (
          <div className="runtime-apply-panel">
            <p>Copy {groupLabel(focusGroup, index)}’s effective runtime to:</p>
            <p className="form-hint" data-testid="runtime-apply-replace-hint">Each selected group’s runtime overrides are replaced, and values it inherited from the source become group overrides. Env, redaction rules, credentials and run logic blocks stay with each group.</p>
            {groups.map((group, groupIndex) => {
              if (groupIndex === index) return null
              return (
                <label key={`apply-${group.scriptId}-${groupIndex}`} className="runtime-apply-target">
                  <input type="checkbox" checked={applyTargets.includes(groupIndex)} onChange={() => toggleTarget(groupIndex)} />
                  <span>{groupLabel(group, groupIndex)}{group.protocol ? ` · ${group.protocol}` : ''}</span>
                </label>
              )
            })}
            <button type="button" className="btn btn-sm btn-primary" onClick={applyNow} disabled={!applyTargets.some(target => target !== index && target < groups.length)}>
              Apply
            </button>
          </div>
        )}
      </div>
      )}
    </div>
    </CredentialReferencesOnlyContext.Provider>
    </TypingRecordContext.Provider>
    </InheritedScriptValueProvider>
  )
}
