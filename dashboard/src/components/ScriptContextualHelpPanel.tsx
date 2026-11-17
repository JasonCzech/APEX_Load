import type { ReactNode } from 'react'
import { fieldValue } from './catalogActionFormModel'
import { dataSourceColumns, summarizeInlineData } from './inlineDataCodec'
import {
  dslProtocolFamily,
  dslSpecForActionType,
  useDslActionCatalog,
  type DslActionCatalog,
  type DslCatalogAction,
  type DslCatalogField,
  type DslCatalogVariant,
} from './dslActionCatalog'
import type { DataWorkspaceSection } from './dataWorkspaceModel'
import type { BrowserReplayEvent } from '../types/replay'
import type {
  ScriptActionDefinition,
  ScriptDataSource,
  ScriptDefinition,
  ScriptParameterDefinition,
} from '../types/scripts'
import './ScriptRuntimeSettingsSidebar.css'

export type ContextualHelpSurface =
  | 'action-list'
  | 'request-body'
  | 'source'
  | 'parameter-data'
  | 'imported-metadata'
  | 'object-descriptors'
  | 'http-conversion'
  | 'browser-replay'
  | 'debug-replay'

export interface ScriptContextualHelpPanelProps {
  surface: ContextualHelpSurface
  script: Pick<ScriptDefinition, 'protocol' | 'actions' | 'init' | 'teardown' | 'parameters' | 'data_sources'>
  selectedAction?: ScriptActionDefinition | null
  selectedActionPath?: string | null
  selectedActionIsSubAction?: boolean
  selectedParameter?: ScriptParameterDefinition | null
  dataWorkspaceSection?: DataWorkspaceSection
  selectedDataSource?: ScriptDataSource | null
  selectedSharedAlias?: string | null
  replayEvent?: BrowserReplayEvent | null
  onAskAgent: (promptText: string) => void
}

const HTTP_METHOD_FALLBACK_TYPES = new Set([
  'request',
  'http_request',
  'soap_request',
  'java_http_request',
])

interface SurfaceGuideMeta {
  title: string
  badge: string
  summary: string
  guidance: string[]
  askPrompt: string
}

const SURFACE_GUIDES: Record<ContextualHelpSurface, SurfaceGuideMeta> = {
  'action-list': {
    title: 'Action editor',
    badge: 'Actions',
    summary: 'Inspect and edit each step in init, main actions, and teardown, along with extractors, checks, and think time.',
    guidance: [
      'Select any step in the outline to view its DSL specification, required fields, and template usage.',
      'Use {{var.name}} for correlation values captured earlier and {{param.name}} for dataset or generator values.',
    ],
    askPrompt: 'Summarize the structure of this script and highlight any fragile steps or missing checks.',
  },
  'request-body': {
    title: 'Request body',
    badge: 'Payload',
    summary: 'Author HTTP payloads, headers, form parts, or raw body encodings with live parameter and variable substitution.',
    guidance: [
      'Select a step in the outline to inspect its HTTP action contract and body encoding rules.',
      'Wrap dynamic tokens such as session IDs or CSRF tokens as {{var.name}} extracted from an earlier response.',
    ],
    askPrompt: 'Review how this script sends request bodies and point out values that should be parameterized or correlated.',
  },
  'source': {
    title: 'DSL view',
    badge: 'JSON DSL',
    summary: 'View or edit the declarative JSON script definition backed by the protocol action catalog.',
    guidance: [
      'Select a step in the outline or click inside an action block to view schema guidance for that action type.',
      'Switch to Parameters or Details in the tab strip to bind detected dynamic literals to variables or CSV rows.',
    ],
    askPrompt: 'Explain the DSL structure of this script and flag common schema or correlation pitfalls.',
  },
  'parameter-data': {
    title: 'Data and parameters',
    badge: 'Data',
    summary: 'Bind dynamic inputs to inline lists, CSV datasets, built-in generators, or shared scenario data tables.',
    guidance: [
      'Once draws one value per VUser, each iteration refreshes per loop, and each occurrence evaluates per {{param.name}} read.',
      'Use {{data.source.column}} for direct dataset row access or Shared tables for cross-group queues and pools.',
    ],
    askPrompt: 'Explain the parameter and dataset setup in this script and recommend allocation or refresh settings.',
  },
  'imported-metadata': {
    title: 'Source Mapping',
    badge: 'Import review',
    summary: 'Verify how imported source steps, transactions, runtime parity rules, and files mapped into APEX Load DSL.',
    guidance: [
      'Review unmapped or approximate items carefully before promoting a script to load execution.',
      'Compare imported runtime equivalents against active script config in Runtime settings.',
    ],
    askPrompt: 'Explain the remaining Source Mapping items for this imported script and what needs manual verification.',
  },
  'object-descriptors': {
    title: 'Object Descriptors',
    badge: 'Browser selectors',
    summary: 'Inspect reusable UI element locators, repository references (object_ref), and fallback selector candidates.',
    guidance: [
      'Prefer resilient semantic roles, accessible labels, or stable test attributes over brittle DOM paths.',
      'Run a 1-VUser debug replay to validate selector self-healing suggestions against live pages.',
    ],
    askPrompt: 'Review the browser element selectors in this script and suggest ways to make brittle locators more stable.',
  },
  'http-conversion': {
    title: 'HTTP Conversion',
    badge: 'Browser → HTTP',
    summary: 'Convert captured browser network traces into a high-scale HTTP protocol draft and resolve conversion blockers.',
    guidance: [
      'Run a debug replay first when conversion requires live network evidence before generating an HTTP draft preview.',
      'After conversion, correlate dynamic tokens across the generated HTTP sequence before load execution.',
    ],
    askPrompt: 'Explain what is blocking or needed to convert this browser journey into an HTTP protocol script cleanly.',
  },
  'browser-replay': {
    title: 'Browser Replay',
    badge: 'Evidence',
    summary: 'Review captured Chromium replay traces, DOM snapshots, console logs, and network timing evidence.',
    guidance: [
      'Inspect network status codes and screenshots from Debug to isolate selector timing or auth redirects.',
    ],
    askPrompt: 'Help me interpret the latest Browser Replay evidence and spot stability issues.',
  },
  'debug-replay': {
    title: 'Debug replay',
    badge: '1-VUser trace',
    summary: 'Step through a single virtual user run to verify request ordering, variable extraction, checks, and timing.',
    guidance: [
      'Click any step in the Debug timeline or outline to view its DSL contract and failure remediation guidance.',
      'Inspect Variables and Console in the bottom dock when an unresolved {{var.NAME}} or assertion failure occurs.',
    ],
    askPrompt: 'Help me interpret this 1-VUser debug session and check what to verify before running load.',
  },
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
  const directValue = fieldValue(action as never, spec.discriminator)
  const params = action.params as Record<string, unknown> | undefined
  const raw = directValue ?? params?.[spec.discriminator]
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
  if (parameter.values?.length) return `Inline list (${parameter.values.length} value${parameter.values.length === 1 ? '' : 's'})`
  if (parameter.data_source) {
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
  return summarizeInlineData(source).rows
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
  onAskAgent,
}: ScriptContextualHelpPanelProps) {
  const { catalog } = useDslActionCatalog()
  const protocolFamily = dslProtocolFamily(script.protocol || 'http')

  if (surface === 'debug-replay' && replayEvent) {
    const spec = resolveCatalogSpec(catalog, replayEvent.action_type, replayEvent.method)
    const diagnosis = replayEvent.diagnosis
    const statusLabel = replayEvent.success
      ? 'Passed'
      : `Failed${replayEvent.status_code ? ` · HTTP ${replayEvent.status_code}` : ''}`
    const askPrompt = diagnosis || !replayEvent.success
      ? `Analyze why step "${replayEvent.action_name || replayEvent.action_type}" failed (${diagnosis?.category || replayEvent.error_message || 'replay failure'}) and suggest how to fix it.`
      : `Explain what step "${replayEvent.action_name || replayEvent.action_type}" (${replayEvent.action_type}) did in this debug trace and what to verify next.`

    return (
      <div className="utility-card runtime-help-card" data-testid="contextual-help-card">
        <div className="utility-card-header">
          <div>
            <strong>{replayEvent.action_name || replayEvent.action_type}</strong>
            <div className="runtime-help-path">
              <code>{replayEvent.action_type}</code>
              {replayEvent.method ? ` · ${replayEvent.method.toUpperCase()}` : ''}
            </div>
          </div>
          <span className="ux-type-chip">{statusLabel}</span>
        </div>

        <dl className="runtime-help-kv">
          <HelpKvRow label="Phase" value={replayEvent.phase || 'action'} />
          <HelpKvRow label="Duration" value={`${Math.round(replayEvent.duration_ms)} ms`} />
          {replayEvent.status_code ? <HelpKvRow label="Status" value={`HTTP ${replayEvent.status_code}`} /> : null}
        </dl>

        {spec?.summary && (
          <div className="utility-subsection">
            <strong>Action behavior</strong>
            <p className="runtime-help-copy">{spec.summary}</p>
          </div>
        )}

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
          <div className="utility-subsection">
            <strong>Failure detail</strong>
            <p className="runtime-help-copy">{replayEvent.error_message}</p>
          </div>
        )}

        <AskAgentCta prompt={askPrompt} onAskAgent={onAskAgent} />
      </div>
    )
  }

  if ((surface === 'action-list' || surface === 'request-body' || surface === 'source' || surface === 'debug-replay') && selectedAction) {
    const spec = resolveCatalogSpec(catalog, selectedAction.type, selectedAction.method)
    const variant = resolveActiveVariant(spec, selectedAction)
    const keyFields = pickKeyFields(spec, variant)
    const summaryText = variant?.summary
      || spec?.summary
      || `Executes a ${selectedAction.type} step in the ${protocolFamily} protocol.`
    const askPrompt = `Explain the "${selectedAction.name || selectedAction.type}" (${selectedAction.type}) step, its key fields, and any extraction or assertion best practices.`

    return (
      <div className="utility-card runtime-help-card" data-testid="contextual-help-card">
        <div className="utility-card-header">
          <div>
            <strong>{selectedAction.name || selectedAction.type}</strong>
            <div className="runtime-help-path">
              <code>{selectedAction.type}</code>
              {selectedAction.method ? ` · ${selectedAction.method.toUpperCase()}` : ''}
              {selectedActionIsSubAction ? ' · Sub-step' : ''}
            </div>
          </div>
          {variant ? <span className="ux-type-chip">{variant.label}</span> : null}
        </div>

        {selectedActionPath && (
          <div className="runtime-help-path">
            <code>{selectedActionPath.replace(/^script\./, '')}</code>
          </div>
        )}

        <div className="utility-subsection">
          <strong>What this action does</strong>
          <p className="runtime-help-copy">{summaryText}</p>
        </div>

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

        <AskAgentCta prompt={askPrompt} onAskAgent={onAskAgent} />
      </div>
    )
  }

  if (surface === 'parameter-data') {
    if (dataWorkspaceSection === 'datasets' && selectedDataSource) {
      const sourceType = (selectedDataSource.type || '').trim().toLowerCase()
      if (sourceType === 'file' && !(selectedDataSource.columns?.length)) {
        const hasInline = Boolean((selectedDataSource.inline_data || '').trim())
        return (
          <div className="utility-card runtime-help-card" data-testid="contextual-help-card">
            <div className="utility-card-header">
              <div>
                <strong>{selectedDataSource.name}</strong>
                <div className="runtime-help-path">
                  <code>{`{{file.${selectedDataSource.name}}}`}</code>
                </div>
              </div>
              <span className="ux-type-chip">File asset</span>
            </div>
            <dl className="runtime-help-kv">
              <HelpKvRow label="Source" value={hasInline ? 'Inline payload' : 'External file'} />
              <HelpKvRow label="Encoding" value={selectedDataSource.encoding === 'base64' ? 'Base64 binary' : 'Text / raw'} />
            </dl>
            <p className="runtime-help-copy">
              Reference the file payload in request bodies or multipart uploads using{' '}
              <code>{`{{file.${selectedDataSource.name}}}`}</code>.
            </p>
            <AskAgentCta
              prompt={`Explain how file asset "${selectedDataSource.name}" is substituted via {{file.${selectedDataSource.name}}} during execution.`}
              onAskAgent={onAskAgent}
            />
          </div>
        )
      }
      const columnCount = dataSourceColumns(selectedDataSource).length || (selectedDataSource.columns?.length ?? 0)
      const rowsDisplay = datasetRowDisplayValue(selectedDataSource)
      return (
        <div className="utility-card runtime-help-card" data-testid="contextual-help-card">
          <div className="utility-card-header">
            <div>
              <strong>{selectedDataSource.name}</strong>
              <div className="runtime-help-path">
                <code>{`{{data.${selectedDataSource.name}.<column>}}`}</code>
              </div>
            </div>
            <span className="ux-type-chip">Dataset</span>
          </div>
          <dl className="runtime-help-kv">
            <HelpKvRow label="Columns" value={columnCount} />
            <HelpKvRow label="Rows" value={rowsDisplay} />
            <HelpKvRow label="Header row" value={selectedDataSource.first_row_header ? 'Enabled' : 'Disabled'} />
          </dl>
          <p className="runtime-help-copy">
            Bind columns into script parameters for per-VUser allocation and refresh control, or reference columns directly using{' '}
            <code>{`{{data.${selectedDataSource.name}.column}}`}</code>.
          </p>
          <AskAgentCta
            prompt={`Review dataset "${selectedDataSource.name}" and explain how best to bind its columns to script parameters or shared pools.`}
            onAskAgent={onAskAgent}
          />
        </div>
      )
    }

    if (dataWorkspaceSection === 'shared') {
      return (
        <div className="utility-card runtime-help-card" data-testid="contextual-help-card">
          <div className="utility-card-header">
            <strong>{selectedSharedAlias || 'Shared data tables'}</strong>
            <span className="ux-type-chip">Live tables</span>
          </div>
          <p className="runtime-help-copy">
            Shared tables and queues are bound at scenario execution time across VUser groups for cross-user data exchange and unique row leases.
          </p>
          <p className="runtime-help-copy">
            Read-only rows remain intact during a run, while FIFO queues consume entries in order across distributed load generators.
          </p>
          <AskAgentCta
            prompt={
              selectedSharedAlias
                ? `Explain how shared table alias "${selectedSharedAlias}" behaves across scenario groups during execution.`
                : 'Explain shared data tables and FIFO queues in this script and how scenario bindings satisfy them.'
            }
            onAskAgent={onAskAgent}
          />
        </div>
      )
    }

    if (dataWorkspaceSection === 'parameters' && selectedParameter) {
      const refresh = parameterRefreshDetail(selectedParameter.update)
      const allocation = parameterAllocationDetail(selectedParameter)
      return (
        <div className="utility-card runtime-help-card" data-testid="contextual-help-card">
          <div className="utility-card-header">
            <div>
              <strong>{selectedParameter.name}</strong>
              <div className="runtime-help-path">
                <code>{`{{param.${selectedParameter.name}}}`}</code>
              </div>
            </div>
            <span className="ux-type-chip">Parameter</span>
          </div>
          <dl className="runtime-help-kv">
            <HelpKvRow label="Value source" value={parameterSourceSummary(selectedParameter)} />
            <HelpKvRow label="Refresh cadence" value={refresh.label} />
            <HelpKvRow label="Allocation" value={allocation} />
          </dl>
          <div className="utility-subsection">
            <strong>How refresh cadence works</strong>
            <p className="runtime-help-copy">{refresh.description}</p>
          </div>
          <AskAgentCta
            prompt={`Explain parameter "${selectedParameter.name}" (${refresh.label}, ${allocation}) and whether another cadence or allocation mode fits better.`}
            onAskAgent={onAskAgent}
          />
        </div>
      )
    }
  }

  const guide = SURFACE_GUIDES[surface]
  const totalSteps = (script.init?.length || 0) + (script.actions?.length || 0) + (script.teardown?.length || 0)
  return (
    <div className="utility-card runtime-help-card" data-testid="contextual-help-card">
      <div className="utility-card-header">
        <strong>{guide.title}</strong>
        <span className="ux-type-chip">{guide.badge}</span>
      </div>
      <p className="runtime-help-copy">{guide.summary}</p>
      <dl className="runtime-help-kv">
        <HelpKvRow label="Protocol" value={protocolFamily} />
        <HelpKvRow label="Steps" value={totalSteps} />
      </dl>
      <div className="utility-subsection">
        <strong>Tips</strong>
        <div className="utility-stack">
          {guide.guidance.map((tip, index) => (
            <p key={index} className="runtime-help-copy">{tip}</p>
          ))}
        </div>
      </div>
      <AskAgentCta prompt={guide.askPrompt} onAskAgent={onAskAgent} />
    </div>
  )
}

export default ScriptContextualHelpPanel
