import type { ReactNode } from 'react'
import { dataSourceColumns, summarizeColumnRowRange } from './inlineDataCodec'
import {
  runtimeConfigField,
  runtimeConfigFieldDisplayLabel,
  type RuntimeConfigFieldMeta,
} from '../types/generated/runtimeConfigCatalog'
import { catalogFieldDisplayValue, isWholeValueSensitiveCatalogField } from './runtime-settings/effectiveRuntimeConfigModel'
import { readConfigValueAtPath, readOwnPropertyPath, readOwnSegments } from './scriptFieldPath'
import {
  dslProtocolFamily,
  dslSpecForActionType,
  useDslActionCatalog,
  type DslActionCatalog,
  type DslCatalogAction,
  type DslCatalogField,
  type DslCatalogVariant,
} from './dslActionCatalog'
import {
  lookupConfigRichHelp,
  lookupKeywordHelp,
  lookupTemplateHelp,
  useDslHelpCatalog,
  type DslHelpCatalogDoc,
} from './dslHelpCatalog'
import { canonicalParameterType, parameterReadsDataset, parameterUsesInlineValues, useDslParameterCatalog, type DslParameterCatalog } from './dslParameterCatalog'
import {
  cursorOwnsOuterSelectedAction,
  isSensitiveFieldKey,
  normalizeActionFieldTarget,
  resolveConfigPathWithMapParent,
  type DslCursorContext,
} from './dslCursorContext'
import type { DataWorkspaceSection } from './dataWorkspaceModel'
import { liveTableDatasetSubtitle } from './liveTableDatasetLabels'
import type { BrowserReplayEvent } from '../types/replay'
import type {
  ScriptActionDefinition,
  ScriptDataSource,
  ScriptDefinition,
  ScriptParameterDefinition,
  SourceReviewMapping,
} from '../types/scripts'
import './ScriptRuntimeSettingsSidebar.css'

export type ContextualHelpSurface =
  | 'action-list'
  | 'source'
  | 'parameter-data'
  | 'imported-metadata'
  | 'object-descriptors'
  | 'http-conversion'
  | 'browser-replay'
  | 'debug-replay'

export interface ScriptContextualHelpPanelProps {
  surface: ContextualHelpSurface
  script: Pick<ScriptDefinition, 'protocol' | 'actions' | 'init' | 'teardown' | 'parameters' | 'data_sources'> & Partial<Pick<ScriptDefinition, 'version' | 'config'>>
  selectedAction?: ScriptActionDefinition | null
  selectedActionPath?: string | null
  selectedActionIsSubAction?: boolean
  selectedParameter?: ScriptParameterDefinition | null
  dataWorkspaceSection?: DataWorkspaceSection
  selectedDataSource?: ScriptDataSource | null
  selectedSharedAlias?: string | null
  replayEvent?: BrowserReplayEvent | null
  dslCursorContext?: DslCursorContext | null
  focusedActionField?: string | null
  focusedActionNested?: boolean
  focusedActionTypeHint?: string | null
  bodyTemplateToken?: string | null
  focusedDataField?: { kind: 'parameter' | 'data_source'; name: string; draft?: boolean } | null
  selectedSourceMapping?: SourceReviewMapping | null
  sourceMappingViewMode?: 'mapping' | 'runtime-archive'
  debugActiveSubTab?: string
  focusedDebugOption?: string | null
  concurrencySummary?: boolean
  onClearFieldSelection?: () => void
  onClearDebugOption?: () => void
  onAskAgent?: (promptText: string) => void
}

const DEBUG_OPTION_HELP: Readonly<Record<string, {
  title: string
  badge: string
  summary: string
  tips: readonly string[]
  askPrompt: string
}>> = {
  start_paused: {
    title: 'Step through (start paused)',
    badge: 'Debug option',
    summary: 'Starts the debug session paused on the first eligible step so you can inspect requests and step one action at a time.',
    tips: [
      'Use Step (F10) to execute one step at a time or Continue (F5) to run until the next breakpoint or failure.',
      'Only applies to single-VUser debug replay.',
    ],
    askPrompt: 'When should I use Step through (start paused) vs breakpoints during debug replay?',
  },
  break_on_failure: {
    title: 'Break on failure',
    badge: 'Debug option',
    summary: 'Automatically pauses single-VUser debug execution on the first failed step so you can inspect variables and response evidence immediately.',
    tips: [
      'Once paused on the failing step, inspect Response, Headers, and Live variables before resuming.',
      'Not available during multi-VUser runs.',
    ],
    askPrompt: 'Explain how Break on failure interacts with the After a failure setting.',
  },
  ignore_think_time: {
    title: 'Ignore think time',
    badge: 'Debug option',
    summary: 'Skips authored think-time waits during debug runs so you can verify functional correlation and assertions without waiting.',
    tips: [
      'Disable this option when debugging session timeouts, token expiry, or pacing timing.',
      'Does not mutate the script; test-run scenarios still use your authored think-time configuration.',
    ],
    askPrompt: 'When should I turn off Ignore think time during script debugging?',
  },
  after_failure: {
    title: 'After a failure',
    badge: 'Debug option',
    summary: 'Controls whether single-VUser debug replay continues to the next action or stops the iteration when a step fails.',
    tips: [
      'Use "As a test run" to match your authored Runtime settings error-handling policy.',
      'Switch temporarily to "Stop this iteration" to halt at downstream cascade failures.',
    ],
    askPrompt: 'How does After a failure in Debug options compare to Runtime settings error handling?',
  },
  log_level: {
    title: 'Debugger log level',
    badge: 'Debug option',
    summary: 'Filters what detail level is captured in the debugger Output console for this session without changing the script config.',
    tips: [
      'Set Debug or Trace to capture parameter substitution and response header diagnostics.',
      'Session overrides apply VUser engine log level separately if needed.',
    ],
    askPrompt: 'Which debugger log level captures parameter substitution and correlation details?',
  },
  capture: {
    title: 'Evidence capture',
    badge: 'Debug option',
    summary: 'Choose whether debug replay captures bounded request/response payloads for every step, failures only, or defers to saved Runtime settings.',
    tips: [
      'Diagnostic captures up to 100 messages (64 KiB each, 4 MiB total) and per-action screenshots for browser scripts.',
      'Switch to Failures only to keep large payloads lightweight.',
    ],
    askPrompt: 'How much request/response evidence is retained under Diagnostic vs Failures only capture?',
  },
  har_capture: {
    title: 'HAR trace & payload capture',
    badge: 'Debug option',
    summary: 'Controls request/response body capture, redirect hops, and detailed network timings recorded into debug HAR exports.',
    tips: [
      'Enable request and/or response bodies when exporting a HAR for offline replay comparison.',
      'Disable heavy body capture when debugging high-throughput multi-VUser runs.',
    ],
    askPrompt: 'When should I enable HAR request and response body capture during debugging?',
  },
  session_variables: {
    title: 'Session variables',
    badge: 'Debug option',
    summary: 'Pre-seeds temporary {{var.*}} values at the start of this debug session without editing the saved script.',
    tips: [
      'Useful for injecting temporary session tokens or environment overrides during single-step debugging.',
    ],
    askPrompt: 'How do Session variables interact with script parameters and extractors?',
  },
  live_tables: {
    title: 'Isolated live tables',
    badge: 'Debug option',
    summary: 'Seeds in-memory sandbox data for Shared columns / live-table actions so debug runs never mutate shared test data pools.',
    tips: [
      'Supply sandbox seed rows here to keep debug iterations deterministic and isolated.',
    ],
    askPrompt: 'How do Isolated live tables prevent debug runs from mutating shared data pools?',
  },
  run_identity: {
    title: 'Run identity & profiles',
    badge: 'Debug option',
    summary: 'Customizes the debugger group name and {{run.id}} token value, or applies a debug execution profile for this session.',
    tips: [
      'Useful when correlated endpoints partition logs or server state by {{run.id}}.',
    ],
    askPrompt: 'When should I override Run identity {{run.id}} in Debug options?',
  },
  'inspector_tab.response': {
    title: 'Response body inspector',
    badge: 'Trace inspector',
    summary: 'Inspects status code, response body formatting, matched assertions, and inline parameter/correlation creation directly from the captured payload.',
    tips: [
      'Highlight any server-returned dynamic ID in the response body to create a correlation extractor.',
    ],
    askPrompt: 'How do I create a correlation extractor from a captured Response body in the debugger?',
  },
  'inspector_tab.request': {
    title: 'Request payload inspector',
    badge: 'Trace inspector',
    summary: 'Shows the exact resolved request target, method, and payload body sent on the wire with substituted parameter and variable tokens.',
    tips: [
      'Compare resolved template values against unresolved {{var.*}} references when diagnosing 4xx/5xx failures.',
    ],
    askPrompt: 'How can I verify that parameters and extracted variables resolved properly in the Request tab?',
  },
  'inspector_tab.headers': {
    title: 'Headers & cookies inspector',
    badge: 'Trace inspector',
    summary: 'Compares sent request headers and received response headers (including Set-Cookie and sensitive header masking controls).',
    tips: [
      'Check Content-Type, Authorization, and cookie propagation between steps.',
    ],
    askPrompt: 'How should I debug missing cookies or authentication headers in the Headers tab?',
  },
  'inspector_tab.correlations': {
    title: 'Correlations & checks inspector',
    badge: 'Trace inspector',
    summary: 'Shows every extractor and assertion evaluated for this step, including extracted variable values or boundary mismatch reasons.',
    tips: [
      'If an extractor returned empty, verify its Left/Right boundary, JSONPath, or Regex against the Response tab.',
    ],
    askPrompt: 'Why did an extractor or assertion fail in the Correlations & checks tab?',
  },
  'inspector_tab.timings': {
    title: 'Step timings breakdown',
    badge: 'Trace inspector',
    summary: 'Displays DNS lookup, TCP connect, TLS handshake, TTFB, and content download breakdown for the selected HTTP step.',
    tips: [
      'Use high TTFB vs TLS/connect splits to separate backend latency from connection overhead.',
    ],
    askPrompt: 'How do I interpret DNS, TLS, and TTFB timings in the debugger?',
  },
}

const HTTP_METHOD_FALLBACK_TYPES = new Set([
  'request',
  'http_request',
  'soap_request',
  'java_http_request',
])

type SurfaceGuideTuple = readonly [
  title: string,
  badge: string,
  summary: string,
  guidance: readonly string[],
  askPrompt: string,
]

const SURFACE_GUIDES: Record<ContextualHelpSurface, SurfaceGuideTuple> = {
  'action-list': [
    'Action editor',
    'Actions',
    'Edit init, main, and teardown steps, request payloads, extractors, checks, and think time.',
    ['Select a step in the outline for its DSL fields, or use {{var.name}} and {{param.name}} templates.'],
    'Summarize this script and flag fragile steps or missing checks.',
  ],
  'source': [
    'DSL view',
    'JSON DSL',
    'Inspect or edit the JSON script definition backed by the protocol catalog.',
    ['Click any keyword, config key, or {{...}} token to inspect its schema contract.'],
    'Explain the DSL structure of this script and flag schema or correlation issues.',
  ],
  'parameter-data': [
    'Data and parameters',
    'Data',
    'Bind inputs to inline lists, CSV datasets, generators, or shared scenario tables.',
    ['Select a parameter, dataset, or field control to inspect refresh cadence and allocation rules.'],
    'Review the parameter and dataset setup in this script.',
  ],
  'imported-metadata': [
    'Source Mapping',
    'Import review',
    'Verify how imported steps, transactions, and runtime rules mapped to APEX Load DSL.',
    ['Select a mapping row to inspect conversion status, notes, and target DSL path.'],
    'Summarize remaining Source Mapping items that need manual verification.',
  ],
  'object-descriptors': [
    'Object Descriptors',
    'Browser selectors',
    'Inspect UI element locators, object_ref targets, and fallback selectors.',
    ['Prefer semantic roles, labels, or test attributes over brittle DOM paths.'],
    'Review browser selectors in this script and suggest sturdier locators.',
  ],
  'http-conversion': [
    'HTTP conversion',
    'Browser → HTTP',
    'Convert captured browser network traces into a high-scale HTTP draft.',
    ['Run a debug replay first when live network evidence is needed, then correlate dynamic tokens.'],
    'Explain what is needed to convert this browser script into HTTP cleanly.',
  ],
  'browser-replay': [
    'Browser Replay',
    'Evidence',
    'Review Chromium replay traces, DOM snapshots, console logs, and network timings.',
    ['Inspect status codes and screenshots from Debug to isolate selector or auth issues.'],
    'Help interpret the latest Browser Replay evidence.',
  ],
  'debug-replay': [
    'Debug replay',
    '1-VUser trace',
    'Step through a 1-VUser run to verify ordering, extraction, checks, and timing.',
    ['Select a step in the timeline or outline for its DSL contract and failure diagnosis.'],
    'Help interpret this 1-VUser debug session before running load.',
  ],
}

function resolveCatalogSpec(
  catalog: DslActionCatalog | null,
  actionType?: string,
  method?: string,
): DslCatalogAction | null {
  if (!actionType) return null
  const direct = dslSpecForActionType(actionType, catalog)
  if (direct) return direct
  const normalized = actionType.toLowerCase()
  if (HTTP_METHOD_FALLBACK_TYPES.has(normalized)) {
    const fallbackMethod = (method || (normalized === 'soap_request' ? 'POST' : 'GET')).toUpperCase()
    return dslSpecForActionType(fallbackMethod, catalog)
  }
  return null
}

function resolveActiveVariant(
  spec: DslCatalogAction | null,
  action: ScriptActionDefinition,
): DslCatalogVariant | null {
  if (!spec?.discriminator || !spec.variants?.length) return null
  const directValue = readOwnPropertyPath(action, spec.discriminator)
  const params = action.params as Record<string, unknown> | undefined
  const paramValue = params && Object.prototype.hasOwnProperty.call(params, spec.discriminator)
    ? params[spec.discriminator]
    : undefined
  const raw = directValue ?? paramValue
  if (typeof raw !== 'string' || !raw) return null
  return spec.variants.find(variant => variant.value === raw) ?? null
}

function isActionFieldRequired(field: DslCatalogField, variant: DslCatalogVariant | null): boolean {
  return Boolean(field.required || variant?.required?.includes(field.name))
}

function pickKeyFields(spec: DslCatalogAction | null, variant: DslCatalogVariant | null): DslCatalogField[] {
  const fields = spec?.fields ?? []
  if (!fields.length) return []
  const allowed = variant?.allowed?.length ? new Set(variant.allowed) : null
  const filtered = allowed ? fields.filter(field => allowed.has(field.name) || variant?.required?.includes(field.name)) : fields
  const sorted = [...filtered].sort((a, b) => Number(isActionFieldRequired(b, variant)) - Number(isActionFieldRequired(a, variant)))
  return sorted.slice(0, 6)
}

function parameterSourceSummary(parameter: ScriptParameterDefinition): string {
  if (parameterUsesInlineValues(parameter)) {
    const count = canonicalParameterType(parameter.type) === 'host' ? 1 : parameter.values!.length
    return `Inline list (${count} value${count === 1 ? '' : 's'})`
  }
  if (parameterReadsDataset(parameter) && parameter.data_source) {
    const col = parameter.column?.trim()
    return col ? `${parameter.data_source}.${col}` : parameter.data_source
  }
  return `${parameter.type || 'list'} generator`
}

function parameterRefreshDetail(update?: string): { label: string; description: string } {
  if (update === 'once') {
    return {
      label: 'Once per virtual user',
      description: 'Draws one value when a VUser starts and reuses it across every iteration and action.',
    }
  }
  if (update === 'each_occurrence') {
    return {
      label: 'Every template reference',
      description: 'Draws a fresh value each time {{param.name}} is evaluated, even within the same iteration or step.',
    }
  }
  return {
    label: 'Each iteration',
    description: 'Draws a new value at the start of each iteration and keeps that value consistent throughout the iteration.',
  }
}

function parameterAllocationDetail(parameter: ScriptParameterDefinition): string {
  if (parameter.same_line_as) return `Same row as ${parameter.same_line_as}`
  const base = parameter.block_size
    ? `${parameter.block_size} rows per VUser`
    : parameter.value_for_each_vuser
      ? 'One unique row per VUser'
      : parameter.selection || 'sequential'
  return parameter.start_row ? `${base} · starts at row ${parameter.start_row}` : base
}

function datasetRowDisplayValue(source: ScriptDataSource): ReactNode {
  const raw = source.inline_data || ''
  if (!raw.trim()) {
    const sourceType = (source.type || '').trim().toLowerCase()
    const isExternal = sourceType === 'file' || Boolean(source.path || source.storage_ref || source.staged_asset)
    return isExternal ? 'External file' : 0
  }
  const range = summarizeColumnRowRange(source)
  return range.jagged ? `${range.min}–${range.max}` : range.max
}

function AskAgentCta({
  prompt,
  onAskAgent,
}: {
  prompt: string
  onAskAgent: (promptText: string) => void
}) {
  return (
    <div className="utility-subsection">
      <div className="utility-inline-actions">
        <button
          type="button"
          className="btn btn-sm btn-secondary"
          data-testid="contextual-help-ask-agent"
          onClick={() => onAskAgent(prompt)}
        >
          Ask agent
        </button>
      </div>
    </div>
  )
}

function HelpKvRow({ label, value }: { label: string; value: ReactNode }) {
  return (
    <div>
      <dt>{label}</dt>
      <dd>{value}</dd>
    </div>
  )
}

function HelpSection({ title, text, code }: { title: string; text: ReactNode; code?: boolean }) {
  return (
    <div className="utility-subsection">
      <strong>{title}</strong>
      <p className="runtime-help-copy">{code ? <code>{text}</code> : text}</p>
    </div>
  )
}

function HelpTips({ tips }: { tips: readonly string[] }) {
  return (
    <div className="utility-subsection">
      <strong>Tips</strong>
      <div className="utility-stack">
        {tips.map((tip, index) => (
          <p key={index} className="runtime-help-copy">{tip}</p>
        ))}
      </div>
    </div>
  )
}

function HelpCard({
  title,
  subtitle,
  badge,
  focused,
  onClear,
  askPrompt,
  onAskAgent,
  children,
}: {
  title: ReactNode
  subtitle?: ReactNode
  badge?: ReactNode
  focused?: boolean
  onClear?: () => void
  askPrompt: string
  onAskAgent?: (promptText: string) => void
  children: ReactNode
}) {
  const body = (
    <>
      <div className="utility-card-header">
        {subtitle || focused ? (
          <div>
            <strong>{title}</strong>
            {subtitle && <div className="runtime-help-path">{subtitle}</div>}
          </div>
        ) : (
          <strong>{title}</strong>
        )}
        {badge ? <span className="ux-type-chip">{badge}</span> : null}
        {onClear && (
          <button type="button" className="btn btn-sm btn-ghost" data-testid="contextual-help-clear-selection" onClick={onClear}>
            Overview
          </button>
        )}
      </div>
      {children}
    </>
  )
  return (
    <div className="utility-card runtime-help-card" data-testid="contextual-help-card">
      {focused ? <div data-testid="contextual-help-focused-item">{body}</div> : body}
      {onAskAgent && <AskAgentCta prompt={askPrompt} onAskAgent={onAskAgent} />}
    </div>
  )
}

function FocusedHelpCard({
  codePath,
  ...rest
}: {
  title: ReactNode
  codePath?: string
  badge: ReactNode
  onClear?: () => void
  askPrompt: string
  onAskAgent?: (promptText: string) => void
  children: ReactNode
}) {
  return <HelpCard {...rest} focused subtitle={codePath ? <code>{codePath}</code> : undefined} />
}

function formatFieldPreview(value: unknown, sensitive = false): string {
  if (value === undefined || value === null || value === '') return 'Not set'
  if (Array.isArray(value)) return value.length === 0 ? 'Not set' : (sensitive ? 'Set (masked)' : `${value.length} item${value.length === 1 ? '' : 's'}`)
  if (typeof value === 'object') {
    const n = Object.keys(value as object).length
    return n === 0 ? 'Not set' : (sensitive ? 'Set (masked)' : `${n} key${n === 1 ? '' : 's'}`)
  }
  if (sensitive) return 'Set (masked)'
  if (typeof value === 'boolean') return value ? 'Enabled' : 'Disabled'
  if (typeof value === 'number') return String(value)
  if (typeof value === 'string') return value.length > 96 ? `${value.slice(0, 93)}...` : value
  return String(value)
}

function renderOptionNotes(
  options: readonly string[] | undefined,
  notes: Readonly<Record<string, string>> | undefined,
  activeValue?: string,
  restrictToOptions = false,
): ReactNode {
  const orderedKeys = restrictToOptions
    ? (options ? [...options] : [])
    : (options && options.length > 0
        ? [...options, ...(notes ? Object.keys(notes).filter(k => !options.includes(k)) : [])]
        : (notes ? Object.keys(notes) : []))
  if (orderedKeys.length === 0) return null
  return (
    <div className="utility-subsection">
      <strong>Available choices</strong>
      <div className="utility-stack" data-testid="contextual-help-options">
        {orderedKeys.map(opt => {
          const note = notes && Object.prototype.hasOwnProperty.call(notes, opt) ? notes[opt] : undefined
          const isCurrent = activeValue !== undefined && activeValue === opt
          return (
            <div
              key={opt || '__empty__'}
              className={`utility-suggestion-card runtime-help-option${isCurrent ? ' current' : ''}`}
              data-current={isCurrent ? 'true' : undefined}
            >
              <div className="runtime-help-option-head">
                <strong>{opt === '' ? 'Unset (default)' : opt}</strong>
                {isCurrent && <span className="ux-type-chip">Active</span>}
              </div>
              {note && <p>{note}</p>}
            </div>
          )
        })}
      </div>
    </div>
  )
}

function renderTemplateHelpCard(
  templateToken: string,
  helpCatalog: DslHelpCatalogDoc,
  enclosingLabel: string | null,
  onClear: (() => void) | undefined,
  onAskAgent?: (promptText: string) => void,
): ReactNode | null {
  const tpl = lookupTemplateHelp(helpCatalog, templateToken)
  if (!tpl) return null
  const safeDisplayToken = tpl.key === 'secret' ? tpl.syntax : templateToken
  return (
    <FocusedHelpCard
      title={tpl.syntax}
      codePath={safeDisplayToken}
      badge={tpl.category === 'function' ? 'Function' : 'Namespace'}
      onClear={onClear}
      askPrompt={`Explain template expression ${tpl.syntax} and any caveats when using it here.`}
      onAskAgent={onAskAgent}
    >
      {enclosingLabel && (
        <dl className="runtime-help-kv">
          <HelpKvRow label="Context" value={enclosingLabel} />
        </dl>
      )}
      <HelpSection title="What it does" text={tpl.what_it_does} />
      {tpl.implications && <HelpSection title="Implications" text={tpl.implications} />}
      {tpl.example && <HelpSection title="Example" text={tpl.example} code />}
    </FocusedHelpCard>
  )
}

function renderConfigHelpFromMeta(
  field: RuntimeConfigFieldMeta,
  script: ScriptContextualHelpPanelProps['script'],
  helpCatalog: DslHelpCatalogDoc,
  onClear: (() => void) | undefined,
  onAskAgent?: (promptText: string) => void,
  scalarValueOverride?: string | number | boolean | null,
): ReactNode {
  // A conditionally sealed field (a Base URL, a proxy URL) shows the script's
  // value with only its credential-shaped parts hidden.
  // (formatFieldPreview masks a whole-value sensitive one itself.)
  const sensitive = isWholeValueSensitiveCatalogField(field)
  const scriptValue = scalarValueOverride !== undefined
    ? scalarValueOverride
    : (script.config ? readConfigValueAtPath(script.config, field.path) : undefined)
  const rawValue = sensitive ? scriptValue : catalogFieldDisplayValue(field, scriptValue)
  const richHelp = lookupConfigRichHelp(helpCatalog, field.path)
  const title = runtimeConfigFieldDisplayLabel(field.path) ?? field.label
  const currentValueDisplay = formatFieldPreview(rawValue, sensitive)
  const defaultValueDisplay = sensitive
    ? 'None (sensitive)'
    : field.default !== undefined
      ? formatFieldPreview(field.default)
      : 'Protocol / automatic default'
  return (
    <FocusedHelpCard
      title={title}
      codePath={field.path}
      badge="Config"
      onClear={onClear}
      askPrompt={`Explain ${title} (${field.path}) and the trade-offs of its options for this ${script.protocol || 'http'} script.`}
      onAskAgent={onAskAgent}
    >
      <dl className="runtime-help-kv">
        <HelpKvRow label="Current value" value={currentValueDisplay} />
        {!sensitive && <HelpKvRow label="Engine default" value={defaultValueDisplay} />}
        <HelpKvRow label="Type" value={field.unit ? `${field.type} (${field.unit})` : field.type} />
      </dl>
      <HelpSection title="What it does" text={richHelp?.what_it_does || field.description || 'Configures this runtime setting.'} />
      {richHelp?.implications && <HelpSection title="Implications" text={richHelp.implications} />}
      {renderOptionNotes(
        field.options,
        richHelp?.option_notes,
        !sensitive && rawValue !== undefined && rawValue !== null ? String(rawValue) : undefined,
      )}
    </FocusedHelpCard>
  )
}

function readActionFieldValue(
  action: ScriptActionDefinition,
  fieldPath: string,
  jsonPath?: readonly string[],
): unknown {
  const direct = jsonPath && !jsonPath.includes('[]')
    ? readOwnSegments(action, jsonPath)
    : readOwnPropertyPath(action, fieldPath)
  if (direct !== undefined) return direct
  if (
    fieldPath === 'control.expr' ||
    fieldPath === 'control.left' ||
    fieldPath === 'control.op' ||
    fieldPath === 'control.right'
  ) {
    const leaf = fieldPath.slice('control.'.length)
    return readOwnPropertyPath(action, `control.condition.${leaf}`) ?? readOwnPropertyPath(action, `control.for_each.condition.${leaf}`)
  }
  return undefined
}

function renderActionFieldHelpCard({
  fieldPath,
  jsonPath,
  scopeHint,
  actionTypeHint,
  stringValueHint,
  scalarValueHint,
  sensitiveHint,
  scriptProtocol,
  selectedAction,
  actionCatalog,
  helpCatalog,
  onClear,
  onAskAgent,
}: {
  fieldPath: string
  jsonPath?: readonly string[]
  scopeHint?: string
  actionTypeHint?: string | null
  stringValueHint?: string | null
  scalarValueHint?: string | number | boolean | null
  sensitiveHint?: boolean
  scriptProtocol: string
  selectedAction?: ScriptActionDefinition | null
  actionCatalog: DslActionCatalog | null
  helpCatalog: DslHelpCatalogDoc
  onClear?: () => void
  onAskAgent?: (promptText: string) => void
}): ReactNode | null {
  const effectiveType = actionTypeHint || selectedAction?.type || ''
  const spec = effectiveType ? resolveCatalogSpec(actionCatalog, effectiveType, selectedAction?.method) : null
  const { lookupScope, lookupKey, topKey } = normalizeActionFieldTarget(fieldPath, scopeHint || 'action')

  let specField = spec?.fields?.find(f => f.name === fieldPath || (lookupScope === 'action' && f.name === lookupKey))
  let directKwHelp = lookupKeywordHelp(helpCatalog, lookupScope, lookupKey)
  if (!specField && !directKwHelp && topKey) {
    specField = lookupScope === 'action' ? spec?.fields?.find(f => f.name === topKey) : undefined
    directKwHelp = lookupKeywordHelp(helpCatalog, lookupScope, topKey)
  }
  const isGenericParamsFallback = !specField && !directKwHelp && lookupKey !== 'params' && fieldPath.startsWith('params.')
  const kwHelp = directKwHelp
    || (isGenericParamsFallback
      ? lookupKeywordHelp(helpCatalog, 'action', 'params')
      : undefined)
  if (!specField && !kwHelp) return null

  const humanizedFallbackLabel = fieldPath.startsWith('params.')
    ? fieldPath.slice('params.'.length).replace(/_/g, ' ').replace(/\b\w/g, ch => ch.toUpperCase())
    : fieldPath
  const label = specField?.label || directKwHelp?.label || (isGenericParamsFallback ? humanizedFallbackLabel : (kwHelp?.label || humanizedFallbackLabel))
  const whatItDoes = specField?.doc || kwHelp?.what_it_does || kwHelp?.summary || ''
  const actionTypeCandidate = typeof scalarValueHint === 'string' ? scalarValueHint : stringValueHint
  const actionTypeSpec = lookupScope === 'action' && lookupKey === 'type' && actionTypeCandidate
    ? dslSpecForActionType(actionTypeCandidate, actionCatalog)
    : null
  const mergedOptions = specField?.enum?.length ? specField.enum : (kwHelp?.option_notes ? Object.keys(kwHelp.option_notes) : undefined)
  const mergedNotes: Record<string, string> | undefined = (kwHelp?.option_notes || specField?.enum_labels)
    ? { ...(specField?.enum_labels || {}), ...(kwHelp?.option_notes || {}) }
    : undefined
  const hasScalarHint = scalarValueHint !== undefined
  const isArrayNestedField =
    Boolean(jsonPath?.includes('[]')) ||
    lookupScope === 'extractor' ||
    lookupScope === 'extractor_scope' ||
    lookupScope === 'assertion' ||
    fieldPath.startsWith('header_list.') ||
    fieldPath.startsWith('body_multipart.parts.') ||
    fieldPath.startsWith('control.cases.') ||
    fieldPath.startsWith('control.branches.')
  const rawActionFieldVal = hasScalarHint
    ? scalarValueHint
    : isArrayNestedField
      ? (stringValueHint ?? undefined)
      : (selectedAction ? readActionFieldValue(selectedAction, fieldPath, jsonPath) : undefined)
  const activeVal = typeof rawActionFieldVal === 'string' || typeof rawActionFieldVal === 'number' || typeof rawActionFieldVal === 'boolean'
    ? String(rawActionFieldVal)
    : undefined

  return (
    <FocusedHelpCard
      title={label}
      codePath={fieldPath}
      badge={specField?.required ? 'Required' : (kwHelp?.type || specField?.kind || lookupScope)}
      onClear={onClear}
      askPrompt={`Explain the "${fieldPath}" field${effectiveType ? ` on action type "${effectiveType}"` : ''} in this ${scriptProtocol} script and how to configure it safely.`}
      onAskAgent={onAskAgent}
    >
      {(effectiveType || (selectedAction && !isArrayNestedField) || hasScalarHint || (isArrayNestedField && rawActionFieldVal !== undefined)) && (
        <dl className="runtime-help-kv">
          {effectiveType && <HelpKvRow label="Step type" value={effectiveType} />}
          {((selectedAction && !isArrayNestedField) || hasScalarHint || (isArrayNestedField && rawActionFieldVal !== undefined)) && (
            <HelpKvRow
              label="Current value"
              value={formatFieldPreview(rawActionFieldVal, sensitiveHint ?? isSensitiveFieldKey(fieldPath))}
            />
          )}
        </dl>
      )}
      <HelpSection title="What it does" text={whatItDoes} />
      {actionTypeSpec && <HelpSection title={`Selected operation: ${actionTypeSpec.type}`} text={actionTypeSpec.summary} />}
      {kwHelp?.implications && <HelpSection title="Implications" text={kwHelp.implications} />}
      {kwHelp?.example && <HelpSection title="Example" text={kwHelp.example} code />}
      {renderOptionNotes(mergedOptions, mergedNotes, activeVal)}
    </FocusedHelpCard>
  )
}

function renderDataFieldHelpCard({
  focusedDataField,
  selectedParameter,
  selectedDataSource,
  scalarValueHint,
  paramCatalog,
  helpCatalog,
  onClear,
  onAskAgent,
}: {
  focusedDataField: { kind: 'parameter' | 'data_source'; name: string }
  selectedParameter?: ScriptParameterDefinition | null
  selectedDataSource?: ScriptDataSource | null
  scalarValueHint?: string | number | boolean | null
  paramCatalog: DslParameterCatalog
  helpCatalog: DslHelpCatalogDoc
  onClear?: () => void
  onAskAgent?: (promptText: string) => void
}): ReactNode | null {
  const isParam = focusedDataField.kind === 'parameter'
  const paramMeta = isParam ? paramCatalog.fields.find(f => f.name === focusedDataField.name) : undefined
  const dsMeta = !isParam ? paramCatalog.data_source_fields.find(f => f.name === focusedDataField.name) : undefined
  const kwHelp = lookupKeywordHelp(helpCatalog, focusedDataField.kind, focusedDataField.name)
  if (!paramMeta && !dsMeta && !kwHelp) return null

  const label = paramMeta?.label || dsMeta?.label || kwHelp?.label || focusedDataField.name
  const currentRecord = isParam
    ? (selectedParameter as unknown as Record<string, unknown> | undefined)
    : (selectedDataSource as unknown as Record<string, unknown> | undefined)
  const hasScalarHint = scalarValueHint !== undefined
  const rawVal = hasScalarHint
    ? scalarValueHint
    : (currentRecord && Object.prototype.hasOwnProperty.call(currentRecord, focusedDataField.name)
        ? currentRecord[focusedDataField.name]
        : undefined)
  const sensitiveDataField = isSensitiveFieldKey(focusedDataField.name)
  const canonicalParamType =
    isParam && selectedParameter?.type
      ? canonicalParameterType(selectedParameter.type, paramCatalog)
      : ''
  const typeNarrowedMap = isParam && canonicalParamType ? paramMeta?.type_options : undefined
  const narrowedList =
    typeNarrowedMap && Object.prototype.hasOwnProperty.call(typeNarrowedMap, canonicalParamType)
      ? typeNarrowedMap[canonicalParamType]
      : undefined
  const hasTypeNarrowedOptions = narrowedList !== undefined
  const typeNarrowedOptions = narrowedList ?? (paramMeta?.options || dsMeta?.options)
  const activeOptionValue =
    rawVal !== undefined && rawVal !== null
      ? (isParam && focusedDataField.name === 'type'
          ? canonicalParameterType(String(rawVal), paramCatalog)
          : String(rawVal))
      : undefined
  const whatItDoes = kwHelp?.what_it_does || paramMeta?.description || dsMeta?.description || ''

  return (
    <FocusedHelpCard
      title={label}
      codePath={`${focusedDataField.kind}.${focusedDataField.name}`}
      badge={isParam ? 'Parameter field' : 'Dataset field'}
      onClear={onClear}
      askPrompt={`Explain ${focusedDataField.kind} field "${focusedDataField.name}"${isParam && selectedParameter ? ` on parameter "${selectedParameter.name}"` : !isParam && selectedDataSource ? ` on dataset "${selectedDataSource.name}"` : ''} and its options.`}
      onAskAgent={onAskAgent}
    >
      <dl className="runtime-help-kv">
        {(currentRecord || hasScalarHint) && <HelpKvRow label="Current value" value={formatFieldPreview(rawVal, sensitiveDataField)} />}
        <HelpKvRow label="Type" value={paramMeta?.kind || dsMeta?.kind || kwHelp?.type || 'string'} />
        {isParam && paramMeta && <HelpKvRow label="Scenario override" value={paramMeta.overridable ? 'Allowed' : 'Script-only'} />}
      </dl>
      <HelpSection title="What it does" text={whatItDoes} />
      {kwHelp?.implications && <HelpSection title="Implications" text={kwHelp.implications} />}
      {renderOptionNotes(
        typeNarrowedOptions,
        kwHelp?.option_notes,
        activeOptionValue,
        hasTypeNarrowedOptions,
      )}
    </FocusedHelpCard>
  )
}

function renderDslCursorHelpCard({
  cursor,
  script,
  selectedAction,
  actionCatalog,
  paramCatalog,
  helpCatalog,
  onClear,
  onAskAgent,
}: {
  cursor: DslCursorContext
  script: ScriptContextualHelpPanelProps['script']
  selectedAction?: ScriptActionDefinition | null
  actionCatalog: DslActionCatalog | null
  paramCatalog: DslParameterCatalog
  helpCatalog: DslHelpCatalogDoc
  onClear?: () => void
  onAskAgent?: (promptText: string) => void
}): ReactNode | null {
  const ownsOuterAction = cursorOwnsOuterSelectedAction(cursor)

  if (cursor.templateToken) {
    const tplCard = renderTemplateHelpCard(
      cursor.templateToken,
      helpCatalog,
      cursor.configPath || cursor.actionFieldPath || cursor.propertyKey,
      onClear,
      onAskAgent,
    )
    if (tplCard) return tplCard
  }

  if (cursor.configPath) {
    const resolvedConfig = resolveConfigPathWithMapParent(cursor.configPath, runtimeConfigField)
    if (resolvedConfig) {
      const { field, isDirect } = resolvedConfig
      let effectiveScript = script
      if (cursor.actionFieldPath?.startsWith('think_time.')) {
        const ttFromScalar =
          cursor.scalarValue !== undefined && cursor.propertyKey
            ? { [cursor.propertyKey]: cursor.scalarValue }
            : undefined
        const ttSource =
          (ttFromScalar as NonNullable<NonNullable<ScriptContextualHelpPanelProps['script']['config']>['think_time']> | undefined)
          ?? (ownsOuterAction ? selectedAction?.think_time : undefined)
        effectiveScript = {
          ...script,
          config: { base_url: script.config?.base_url ?? '', ...(script.config || {}), think_time: ttSource },
        }
      }
      return renderConfigHelpFromMeta(
        field,
        effectiveScript,
        helpCatalog,
        onClear,
        onAskAgent,
        // Keep child values hidden on !isDirect container lookups (maps, objects, object_lists).
        isDirect ? cursor.scalarValue : undefined,
      )
    }
    if (cursor.scope === 'config_section' && cursor.propertyKey) {
      const secKw = lookupKeywordHelp(helpCatalog, 'config_section', cursor.propertyKey)
      if (secKw) {
        return (
          <FocusedHelpCard
            title={secKw.label}
            codePath={`config.${secKw.key}`}
            badge="Config section"
            onClear={onClear}
            askPrompt={`Explain what config.${secKw.key} controls in this script.`}
            onAskAgent={onAskAgent}
          >
            <HelpSection title="What it does" text={secKw.what_it_does} />
            {secKw.implications && <HelpSection title="Implications" text={secKw.implications} />}
          </FocusedHelpCard>
        )
      }
    }
  }

  if (
    cursor.scope === 'action' ||
    cursor.scope === 'control' ||
    cursor.scope === 'extractor' ||
    cursor.scope === 'extractor_scope' ||
    cursor.scope === 'assertion'
  ) {
    const fieldPath = cursor.actionFieldPath || cursor.propertyKey
    if (fieldPath) {
      const card = renderActionFieldHelpCard({
        fieldPath,
        jsonPath: cursor.jsonPath,
        scopeHint: cursor.scope,
        actionTypeHint: cursor.actionTypeHint,
        stringValueHint: cursor.stringValue,
        scalarValueHint: cursor.scalarValue,
        sensitiveHint: cursor.sensitiveHint,
        scriptProtocol: script.protocol || 'http',
        selectedAction: ownsOuterAction ? selectedAction : null,
        actionCatalog,
        helpCatalog,
        onClear,
        onAskAgent,
      })
      if (card) return card
    }
  }

  if ((cursor.scope === 'parameter' || cursor.scope === 'data_source') && cursor.propertyKey) {
    const dataCard = renderDataFieldHelpCard({
      focusedDataField: { kind: cursor.scope, name: cursor.propertyKey },
      scalarValueHint: cursor.scalarValue,
      paramCatalog,
      helpCatalog,
      onClear,
      onAskAgent,
    })
    if (dataCard) return dataCard
  }

  if (cursor.propertyKey && !cursor.actionFieldPath) {
    const kw = lookupKeywordHelp(helpCatalog, cursor.scope, cursor.propertyKey)
    if (kw) {
      const optionActiveValue = cursor.scalarValue !== undefined && cursor.scalarValue !== null
        ? String(cursor.scalarValue)
        : (cursor.stringValue ?? undefined)
      return (
        <FocusedHelpCard
          title={kw.label}
          codePath={`${kw.scope}.${kw.key}`}
          badge={kw.type}
          onClear={onClear}
          askPrompt={`Explain DSL keyword "${kw.key}" (${kw.scope}) for this ${script.protocol || 'http'} script.`}
          onAskAgent={onAskAgent}
        >
          <HelpSection title="What it does" text={kw.what_it_does} />
          {kw.implications && <HelpSection title="Implications" text={kw.implications} />}
          {kw.example && <HelpSection title="Example" text={kw.example} code />}
          {renderOptionNotes(undefined, kw.option_notes, optionActiveValue)}
        </FocusedHelpCard>
      )
    }
  }

  return null
}

function renderSourceMappingHelpCard(
  mapping: SourceReviewMapping | null | undefined,
  viewMode: 'mapping' | 'runtime-archive' | undefined,
  onClear: (() => void) | undefined,
  onAskAgent?: (promptText: string) => void,
): ReactNode | null {
  if (viewMode === 'runtime-archive') {
    return (
      <HelpCard
        title="Runtime archive"
        badge="Source settings"
        askPrompt="Review the imported runtime settings archive and summarize any preserved settings that still need attention."
        onAskAgent={onAskAgent}
      >
        <p className="runtime-help-copy">
          Inspects preserved legacy runtime configuration files and shows how each source setting maps into canonical APEX Load Runtime settings.
        </p>
        <HelpSection
          title="Tips"
          text="Click a mapped APEX Load field link in the center panel to jump directly to and highlight that control in Runtime settings."
        />
      </HelpCard>
    )
  }
  if (!mapping) return null
  const title = mapping.function || `${mapping.source_file}:${mapping.start_line}`
  const statusGuidance = mapping.status === 'converted'
    ? 'Converted automatically into APEX Load DSL. Spot-check dynamic parameters and assertions before running at scale.'
    : mapping.status === 'preserved'
      ? 'Preserved for traceability or compatibility review; check whether any native replacement step is recommended.'
      : 'Requires manual review or completion before running full load tests.'
  return (
    <FocusedHelpCard
      title={title}
      codePath={`${mapping.source_file}:${mapping.start_line}`}
      badge={mapping.status}
      onClear={onClear}
      askPrompt={`Explain source mapping "${title}" (status: ${mapping.status}${mapping.target_path ? `, target: ${mapping.target_path}` : ''}) and what should be verified.`}
      onAskAgent={onAskAgent}
    >
      <dl className="runtime-help-kv">
        {mapping.support_mode && <HelpKvRow label="Support" value={mapping.support_mode} />}
        {mapping.target_path && <HelpKvRow label="Target DSL" value={<code>{mapping.target_path}</code>} />}
      </dl>
      {mapping.notes && <HelpSection title="Conversion notes" text={mapping.notes} />}
      <HelpSection title="Review guidance" text={statusGuidance} />
    </FocusedHelpCard>
  )
}

/**
 * Selection-aware contextual Help panel shared across non-runtime Author center tabs
 * and the Debug replay workspace. Reads the live DSL action catalog when rendering
 * step documentation and hands off tailored prompt seeds to the companion Agent.
 */
export function ScriptContextualHelpPanel({
  surface,
  script,
  selectedAction,
  selectedActionPath,
  selectedActionIsSubAction,
  selectedParameter,
  dataWorkspaceSection = 'parameters',
  selectedDataSource,
  selectedSharedAlias,
  replayEvent,
  dslCursorContext,
  focusedActionField,
  focusedActionNested,
  focusedActionTypeHint,
  bodyTemplateToken,
  focusedDataField,
  selectedSourceMapping,
  sourceMappingViewMode,
  debugActiveSubTab,
  focusedDebugOption,
  concurrencySummary = false,
  onClearFieldSelection,
  onClearDebugOption,
  onAskAgent,
}: ScriptContextualHelpPanelProps) {
  const { catalog } = useDslActionCatalog()
  const { catalog: helpCatalog } = useDslHelpCatalog()
  const { catalog: paramCatalog } = useDslParameterCatalog()
  const protocolFamily = dslProtocolFamily(script.protocol || 'http')

  if (surface === 'source' && dslCursorContext) {
    const cursorCard = renderDslCursorHelpCard({
      cursor: dslCursorContext,
      script,
      selectedAction,
      actionCatalog: catalog,
      paramCatalog,
      helpCatalog,
      onClear: onClearFieldSelection,
      onAskAgent,
    })
    if (cursorCard) return cursorCard
  }

  if (surface === 'action-list' && bodyTemplateToken) {
    const tplCard = renderTemplateHelpCard(
      bodyTemplateToken,
      helpCatalog,
      selectedAction ? `${selectedAction.name || selectedAction.type} body` : 'Request body',
      onClearFieldSelection,
      onAskAgent,
    )
    if (tplCard) return tplCard
  }

  if (surface === 'action-list' && focusedActionField) {
    const fieldCard = renderActionFieldHelpCard({
      fieldPath: focusedActionField,
      actionTypeHint: focusedActionNested ? (focusedActionTypeHint ?? undefined) : undefined,
      scriptProtocol: script.protocol || 'http',
      selectedAction: focusedActionNested ? null : selectedAction,
      actionCatalog: catalog,
      helpCatalog,
      onClear: onClearFieldSelection,
      onAskAgent,
    })
    if (fieldCard) return fieldCard
  }

  if (surface === 'parameter-data' && focusedDataField) {
    const dataFieldCard = renderDataFieldHelpCard({
      focusedDataField,
      selectedParameter: focusedDataField.draft ? null : selectedParameter,
      selectedDataSource,
      paramCatalog,
      helpCatalog,
      onClear: onClearFieldSelection,
      onAskAgent,
    })
    if (dataFieldCard) return dataFieldCard
  }

  if (surface === 'imported-metadata') {
    const mappingCard = renderSourceMappingHelpCard(selectedSourceMapping, sourceMappingViewMode, onClearFieldSelection, onAskAgent)
    if (mappingCard) return mappingCard
  }

  if (surface === 'debug-replay' && focusedDebugOption) {
    const optHelp = DEBUG_OPTION_HELP[focusedDebugOption]
    if (optHelp) {
      return (
        <HelpCard
          title={optHelp.title}
          badge={optHelp.badge}
          focused
          onClear={onClearDebugOption}
          askPrompt={optHelp.askPrompt}
          onAskAgent={onAskAgent}
        >
          <p className="runtime-help-copy">{optHelp.summary}</p>
          <HelpTips tips={optHelp.tips} />
        </HelpCard>
      )
    }
  }

  if (surface === 'debug-replay' && debugActiveSubTab === 'saved-runs') {
    return (
      <HelpCard
        title="Saved debug runs"
        badge="Saved runs"
        askPrompt="Explain how saved debug runs differ from live sessions, including retention, revision matching, and redaction."
        onAskAgent={onAskAgent}
      >
        <p className="runtime-help-copy">
          Browse, filter, inspect, export, and reopen up to 20 saved single-user and multi-VUser debug snapshots retained for 90 days.
        </p>
        <HelpTips
          tips={[
            'Select any row to inspect its full note, script revision alignment, trimmed-evidence counts, and expiry without replacing your live debug session.',
            'Project editors can open saved runs in read-only Summary mode, export JSON or multi-VUser CSV directly, or delete snapshots; project viewers see header metadata only.',
            'Single-user saves retain runtime values with secret-store bindings masked; multi-VUser saves retain aggregate metrics and re-scrubbed sampled traces and logs.',
          ]}
        />
      </HelpCard>
    )
  }

  if (surface === 'debug-replay' && !replayEvent && debugActiveSubTab === 'debug-summary') {
    if (concurrencySummary) {
      return (
        <HelpCard
          title="Multi-VUser debug summary"
          badge="Summary"
          askPrompt="Interpret this multi-VUser debug summary, highlighting reconciliation notices, error groups, and any actions failing only under concurrency."
          onAskAgent={onAskAgent}
        >
          <p className="runtime-help-copy">
            Summarizes aggregate metrics across all VUsers alongside traces and engine logs captured for sampled VUsers.
          </p>
          <HelpTips
            tips={[
              'Counts, throughput, error rates, and latency percentiles (≈ marks sketch estimates within 0.5%) reflect every VUser, even when only a few VUsers are sampled.',
              'Use Errors -> Inspect sample to jump directly to a retained request/response trace, or Filter logs and VUsers -> View in timeline to isolate a VUser.',
              'Compare against a single-VUser run of the same script content under Recent runs to spot actions that fail only under concurrency.',
            ]}
          />
        </HelpCard>
      )
    }
    return (
      <HelpCard
        title="Debug run summary"
        badge="Summary"
        askPrompt="Summarize the latest debug run outcome and highlight any failing transactions or correlation errors."
        onAskAgent={onAskAgent}
      >
        <p className="runtime-help-copy">
          Summarizes single-user shakeout outcomes, recorded transaction pass/fail status, session overrides, and diff checks against baseline evidence.
        </p>
        <HelpTips
          tips={[
            'Select any step in the replay outline to inspect extracted variables, request/response diagnostics, or HTTP checks.',
            'Session overrides apply only to debug runs until promoted in Runtime settings.',
          ]}
        />
      </HelpCard>
    )
  }

  if ((surface === 'debug-replay' || surface === 'browser-replay') && replayEvent) {
    const spec = resolveCatalogSpec(catalog, replayEvent.action_type, replayEvent.method)
    const diagnosis = replayEvent.diagnosis
    const statusLabel = replayEvent.success
      ? 'Passed'
      : `Failed${replayEvent.status_code ? ` · HTTP ${replayEvent.status_code}` : ''}`
    const askPrompt = diagnosis || !replayEvent.success
      ? `Analyze why step "${replayEvent.action_name || replayEvent.action_type}" failed (${diagnosis?.category || replayEvent.error_message || 'replay failure'}) and suggest how to fix it.`
      : `Explain what step "${replayEvent.action_name || replayEvent.action_type}" (${replayEvent.action_type}) did in this debug trace and what to verify next.`

    return (
      <HelpCard
        title={replayEvent.action_name || replayEvent.action_type}
        subtitle={<><code>{replayEvent.action_type}</code>{replayEvent.method ? ` · ${replayEvent.method.toUpperCase()}` : ''}</>}
        badge={statusLabel}
        askPrompt={askPrompt}
        onAskAgent={onAskAgent}
      >
        <dl className="runtime-help-kv">
          <HelpKvRow label="Phase" value={replayEvent.phase || 'action'} />
          <HelpKvRow label="Duration" value={`${Math.round(replayEvent.duration_ms)} ms`} />
          {replayEvent.status_code ? <HelpKvRow label="Status" value={`HTTP ${replayEvent.status_code}`} /> : null}
        </dl>

        {spec?.summary && <HelpSection title="Action behavior" text={spec.summary} />}

        {diagnosis && (
          <div className="utility-subsection" data-testid="contextual-help-diagnosis">
            <div className="utility-card-header">
              <strong>Diagnosis</strong>
              <span className="ux-type-chip">{diagnosis.category.replace(/_/g, ' ')}</span>
            </div>
            <p className="runtime-help-copy">{diagnosis.cause}</p>
            {diagnosis.evidence && <p className="runtime-help-copy">{diagnosis.evidence}</p>}
            {diagnosis.action && <p className="runtime-help-copy">Recommended fix: {diagnosis.action}</p>}
            {diagnosis.unresolved_variables && diagnosis.unresolved_variables.length > 0 && (
              <p className="runtime-help-copy">
                Unresolved tokens:{' '}
                {diagnosis.unresolved_variables.map(name => `{{var.${name}}}`).join(', ')}
              </p>
            )}
          </div>
        )}

        {!diagnosis && !replayEvent.success && replayEvent.error_message && (
          <HelpSection title="Failure detail" text={replayEvent.error_message} />
        )}
      </HelpCard>
    )
  }

  if ((surface === 'action-list' || surface === 'source' || surface === 'debug-replay' || surface === 'browser-replay') && selectedAction) {
    const spec = resolveCatalogSpec(catalog, selectedAction.type, selectedAction.method)
    const variant = resolveActiveVariant(spec, selectedAction)
    const keyFields = pickKeyFields(spec, variant)
    const summaryText = variant?.summary
      || spec?.summary
      || `Executes a ${selectedAction.type} step in the ${protocolFamily} protocol.`
    const askPrompt = `Explain the "${selectedAction.name || selectedAction.type}" (${selectedAction.type}) step, its key fields, and any extraction or assertion best practices.`

    return (
      <HelpCard
        title={selectedAction.name || selectedAction.type}
        subtitle={<><code>{selectedAction.type}</code>{selectedAction.method ? ` · ${selectedAction.method.toUpperCase()}` : ''}{selectedActionIsSubAction ? ' · Sub-step' : ''}</>}
        badge={variant?.label}
        askPrompt={askPrompt}
        onAskAgent={onAskAgent}
      >
        {selectedActionPath && (
          <div className="runtime-help-path">
            <code>{selectedActionPath.replace(/^script\./, '')}</code>
          </div>
        )}

        <HelpSection title="What this action does" text={summaryText} />

        <dl className="runtime-help-kv">
          <HelpKvRow label="Extractors" value={selectedAction.extractors?.length || 0} />
          <HelpKvRow label="Checks" value={selectedAction.assertions?.length || 0} />
          {selectedAction.http_version ? <HelpKvRow label="HTTP override" value={selectedAction.http_version} /> : null}
        </dl>

        {keyFields.length > 0 && (
          <div className="utility-subsection">
            <strong>Key fields</strong>
            <div className="utility-stack" data-testid="contextual-help-action-fields">
              {keyFields.map(field => (
                <div key={field.name} className="utility-suggestion-card">
                  <div className="runtime-help-option-head">
                    <strong>{field.label || field.name}</strong>
                    {isActionFieldRequired(field, variant) && <span className="ux-type-chip">Required</span>}
                  </div>
                  {field.doc && <p>{field.doc}</p>}
                </div>
              ))}
            </div>
          </div>
        )}
      </HelpCard>
    )
  }

  if (surface === 'parameter-data') {
    if (dataWorkspaceSection === 'datasets' && selectedDataSource) {
      const sourceType = (selectedDataSource.type || '').trim().toLowerCase()
      if (sourceType === 'data_pool') {
        return (
          <HelpCard
            title={selectedDataSource.name}
            subtitle={<code>{`{{data.${selectedDataSource.name}.<column>}}`}</code>}
            badge="Data pool link"
            askPrompt={`Explain how data pool link "${selectedDataSource.name}" works and how to bind or relink it cleanly.`}
            onAskAgent={onAskAgent}
          >
            <dl className="runtime-help-kv">
              <HelpKvRow label="Data pool" value={selectedDataSource.pool_id ? (selectedDataSource.pool_name || selectedDataSource.pool_id) : 'Unbound (select a data pool)'} />
              <HelpKvRow label="Columns" value={selectedDataSource.columns?.length ?? 0} />
            </dl>
            <p className="runtime-help-copy">
              Links a project data pool without storing inline rows. Test creation snapshots active rows and replay reads initial active rows; missing, archived, empty, or unbound links block runs unless an execution plan entry or run binding of the same name overrides them.
            </p>
          </HelpCard>
        )
      }
      if (sourceType === 'live_table') {
        return (
          <HelpCard
            title={selectedDataSource.name}
            subtitle={<code>{`{{data.${selectedDataSource.name}.<column>}}`}</code>}
            badge="Live table link"
            askPrompt={`Explain how live table link "${selectedDataSource.name}" behaves in runs and in Debug.`}
            onAskAgent={onAskAgent}
          >
            <p className="runtime-help-copy">{liveTableDatasetSubtitle(selectedDataSource)}.</p>
            <p className="runtime-help-copy">
              A run provisions the table and shares it across groups; Debug replays an isolated copy. A plan entry or run binding of the same name overrides it.
            </p>
          </HelpCard>
        )
      }
      if (sourceType === 'file' && !(selectedDataSource.columns?.length)) {
        const hasInline = Boolean((selectedDataSource.inline_data || '').trim())
        return (
          <HelpCard
            title={selectedDataSource.name}
            subtitle={<code>{`{{file.${selectedDataSource.name}}}`}</code>}
            badge="File asset"
            askPrompt={`Explain how file asset "${selectedDataSource.name}" is substituted via {{file.${selectedDataSource.name}}} during execution.`}
            onAskAgent={onAskAgent}
          >
            <dl className="runtime-help-kv">
              <HelpKvRow label="Source" value={hasInline ? 'Inline payload' : 'External file'} />
              <HelpKvRow label="Encoding" value={selectedDataSource.encoding === 'base64' ? 'Base64 binary' : 'Text / raw'} />
            </dl>
            <p className="runtime-help-copy">
              Reference the file payload in request bodies or multipart uploads using{' '}
              <code>{`{{file.${selectedDataSource.name}}}`}</code>.
            </p>
          </HelpCard>
        )
      }
      const columnCount = dataSourceColumns(selectedDataSource).length || (selectedDataSource.columns?.length ?? 0)
      const rowsDisplay = datasetRowDisplayValue(selectedDataSource)
      return (
        <HelpCard
          title={selectedDataSource.name}
          subtitle={<code>{`{{data.${selectedDataSource.name}.<column>}}`}</code>}
          badge="Dataset"
          askPrompt={`Review dataset "${selectedDataSource.name}" and explain how best to bind its columns to script parameters or shared pools.`}
          onAskAgent={onAskAgent}
        >
          <dl className="runtime-help-kv">
            <HelpKvRow label="Columns" value={columnCount} />
            <HelpKvRow label="Rows" value={rowsDisplay} />
            <HelpKvRow label="Header row" value={selectedDataSource.first_row_header ? 'Enabled' : 'Disabled'} />
          </dl>
          <p className="runtime-help-copy">
            Bind columns into script parameters for per-VUser allocation and refresh control, or reference columns directly using{' '}
            <code>{`{{data.${selectedDataSource.name}.column}}`}</code>.
          </p>
        </HelpCard>
      )
    }

    if (dataWorkspaceSection === 'shared') {
      return (
        <HelpCard
          title={selectedSharedAlias || 'Shared data tables'}
          badge="Live tables"
          askPrompt={
            selectedSharedAlias
              ? `Explain how shared table alias "${selectedSharedAlias}" behaves across scenario groups during execution.`
              : 'Explain shared data tables and FIFO queues in this script and how live table links or run bindings satisfy them.'
          }
          onAskAgent={onAskAgent}
        >
          <p className="runtime-help-copy">
            Shared tables and queues are bound at scenario execution time across VUser groups for cross-user data exchange and unique row leases.
          </p>
          <p className="runtime-help-copy">
            Read-only rows remain intact during a run, while FIFO queues consume entries in order across distributed load generators.
          </p>
        </HelpCard>
      )
    }

    if (dataWorkspaceSection === 'parameters' && selectedParameter) {
      const refresh = parameterRefreshDetail(selectedParameter.update)
      const allocation = parameterAllocationDetail(selectedParameter)
      return (
        <HelpCard
          title={selectedParameter.name}
          subtitle={<code>{`{{param.${selectedParameter.name}}}`}</code>}
          badge="Parameter"
          askPrompt={`Explain parameter "${selectedParameter.name}" (${refresh.label}, ${allocation}) and whether another cadence or allocation mode fits better.`}
          onAskAgent={onAskAgent}
        >
          <dl className="runtime-help-kv">
            <HelpKvRow label="Value source" value={parameterSourceSummary(selectedParameter)} />
            <HelpKvRow label="Refresh cadence" value={refresh.label} />
            <HelpKvRow label="Allocation" value={allocation} />
          </dl>
          <HelpSection title="How refresh cadence works" text={refresh.description} />
        </HelpCard>
      )
    }
  }

  const [guideTitle, guideBadge, guideSummary, guideGuidance, guideAskPrompt] = SURFACE_GUIDES[surface]
  const totalSteps = (script.init?.length || 0) + (script.actions?.length || 0) + (script.teardown?.length || 0)
  return (
    <HelpCard title={guideTitle} badge={guideBadge} askPrompt={guideAskPrompt} onAskAgent={onAskAgent}>
      <p className="runtime-help-copy">{guideSummary}</p>
      <dl className="runtime-help-kv">
        <HelpKvRow label="Protocol" value={protocolFamily} />
        <HelpKvRow label="Steps" value={totalSteps} />
      </dl>
      <HelpTips tips={guideGuidance} />
    </HelpCard>
  )
}

export default ScriptContextualHelpPanel
