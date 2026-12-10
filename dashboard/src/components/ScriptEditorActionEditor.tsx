import { humanActionType } from './authorExperience'
import NativeScriptActionFields from './NativeScriptActionFields'
import { useActionParameterMenu } from './useActionParameterMenu'
import { ActionBodyEditorSlot } from './actionInspectorContext'
import type { HTTP3ScriptContext } from './httpQUICModel'
import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState, createContext, useContext, useId, type ReactNode } from 'react'
import { dashboardZoom, placeAtPoint } from './ux/floatingPlacement'
import FieldHelpTip from './ux/FieldHelpTip'
import { useForEachSources } from './forEachSourceContext'
import TabList from './ux/TabList'
import type { ScriptActionDefinition, ScriptAssertionDefinition, ScriptParameterDefinition, ScriptValidationResponse } from '../types/scripts'
import type { ActionEditorParameterDraft } from './scriptEditorState'
import type { ActionEditorSelectionState } from './scriptEditorJsonModel'
import { asString, httpSequenceRequests, isControlAction, isSourceFunctionAction, isReviewGatedJavaScriptAction, actionExecutionBlockers, actionRequiresReview, actionSelectorFallbackCount } from './scriptActionHelpers'
import { appendActionStep, moveActionStep, removeActionStep, updateActionStepField, actionTransactionName, setActionTransactionName } from './scriptEditorWorkbench'
import { dslActionTypesForProtocol, dslActionUsesSelector, dslActionUsesValue } from './dslActionCatalog'
import { BrowserActionFields, DatabaseActionFields, GrpcActionFields, HttpActionFields, JmsActionFields, NetworkActionFields, QueryParamsSection, WebSocketActionFields } from './scriptActionFields'
import { parseTargetQueryParams } from './urlQueryParamsModel'
import { type AuthoringIssue } from './scriptAuthoringAssist'
import { httpSequenceExecutionSettings, setHTTPSequenceExecutionMode, setHTTPSequenceMaxConcurrency, type HTTPSequenceExecutionMode } from './httpSequenceExecutionModel'
import { describeHTMLStep, htmlStepOf } from './htmlSteps'
import CatalogActionForm from './CatalogActionForm'
import ActionChecks from './ActionChecks'
import type { ChecksReplay } from './actionChecksModel'
import ReferenceField from './ReferenceField'
import { blockedStepBadgeTitle } from './replayReadinessIssues'
import { HTTP_RUNTIME_ACTION_TYPES, NO_RESPONSE_ACTION_TYPES, hasHandBuiltEditor, type LiveTableFormContext } from './catalogActionFormModel'

type Action = ScriptActionDefinition
type Assertion = ScriptAssertionDefinition
type ParameterConfig = ScriptParameterDefinition
type ValidationEvidence = Pick<ScriptValidationResponse, 'data_source_fit' | 'ai_guardrails' | 'authoring_health'>
const ActionProtocolContext = createContext('http')
function isHTTPRuntimeAction(action: Action): boolean {
  return HTTP_RUNTIME_ACTION_TYPES.has(action.type)
}

/** The imported LoadRunner call an action replays, in place of request fields it does not have. */
function SourceFunctionSummary({ action }: { action: Action }) {
  const params = (action.params || {}) as Record<string, unknown>
  if (action.type === 'rendezvous' && !Array.isArray(params.args)) {
    return <div className="form-hint full-width">VUsers wait at rendezvous point <code>{asString(params.key) || action.name}</code> until the others arrive. It has no request target, headers or body.</div>
  }
  const metadata = action.metadata || {}
  const fn = asString(params.function) || asString(metadata.source_function) || action.type
  const args = Array.isArray(params.args) ? params.args.map(value => typeof value === 'string' ? value : JSON.stringify(value)) : []
  // A review marker stands where a source call could not be converted: it
  // keeps the evidence and sends nothing.
  if (action.type.replace(/^loadrunner_/, 'source_') === 'source_review') {
    const file = asString(metadata.source_file)
    const line = typeof metadata.source_line === 'number' ? String(metadata.source_line) : asString(metadata.source_line)
    const where = file ? `${file}${line ? `:${line}` : ''}` : ''
    return <div className="form-hint full-width">
      Review marker for <code>{fn}</code>{where && <> at <code>{where}</code></>}. It sends nothing{actionExecutionBlockers(action).length > 0 ? '; replay refuses to run while it carries a blocker' : ''}.
    </div>
  }
  return <div className="form-hint full-width">
    Replays the source call <code>{fn}({args.join(', ')})</code> at its original position. It has no request target, headers or body.
  </div>
}

export function ActionEditor({ inspector = false, initialSection = 'request', sectionRequest, onSectionChange, bodyEditor, action, index, parameters, onUpdate, onAddExtractor, onUpdateExtractor, onRemoveExtractor, onAddAssertion, onUpdateAssertion, onRemoveAssertion, onUpdateHeader, onRemoveHeader, onUpdateMetadata, onRemoveMetadata, onBeginParameterEdit, methodColor, protocol, scriptHTTPVersion, scriptHTTPContext, isBrowserScript, isJmsScript, isSoapScript, issues, catalogContext, onOpenSource, onOpenThinkTimeSettings, checksReplay, checksUnavailable, blockerRepair }: {
  inspector?: boolean
  initialSection?: string
  sectionRequest?: { section: string; seq: number }
  onSectionChange?: (section: string) => void
  bodyEditor?: ReactNode
  action: Action; index: number
  parameters: ParameterConfig[]
  onUpdate: (i: number, f: keyof Action, v: unknown) => void
  onAddExtractor: (i: number) => void
  onUpdateExtractor: (ai: number, ei: number, f: string, v: string) => void
  onRemoveExtractor: (ai: number, ei: number) => void
  onAddAssertion: (i: number, assertion?: Assertion) => void
  onUpdateAssertion: (ai: number, ai2: number, f: keyof Assertion, v: unknown) => void
  onRemoveAssertion: (ai: number, ai2: number) => void
  onUpdateHeader: (ai: number, ok: string, nk: string, v: string) => void
  onRemoveHeader: (ai: number, k: string) => void
  onUpdateMetadata: (ai: number, ok: string, nk: string, v: string) => void
  onRemoveMetadata: (ai: number, k: string) => void
  onBeginParameterEdit: (draft: ActionEditorParameterDraft) => void
  methodColor: (m: string) => string
  protocol: string
  scriptHTTPVersion?: string
  /** Script settings an HTTP/3 policy must agree with (base URL, TLS, proxy, auth, shaping). */
  scriptHTTPContext?: HTTP3ScriptContext
  isBrowserScript: boolean
  isJmsScript: boolean
  isSoapScript: boolean
  issues: AuthoringIssue[]
  /** What the script offers a catalog-edited action's live-table fields. */
  catalogContext?: LiveTableFormContext
  /** Opens the action's JSON, for what a form cannot edit. */
  onOpenSource?: () => void
  /** Opens Runtime settings -> Think time. */
  onOpenThinkTimeSettings?: () => void
  /** The step's last replay, for each check's and saved value's result. */
  checksReplay?: ChecksReplay | null
  /** Why a replayed script has no result for this step, or ''. */
  checksUnavailable?: string
  /** Why the step blocks replay and its guided repair, shown while it carries an execution blocker. */
  blockerRepair?: ReactNode
}) {
  const [section, setSection] = useState(initialSection)
  const [prevSectionSeq, setPrevSectionSeq] = useState(() => sectionRequest?.seq ?? 0)
  if (sectionRequest && sectionRequest.seq > prevSectionSeq) {
    setPrevSectionSeq(sectionRequest.seq)
    if (section !== sectionRequest.section) {
      setSection(sectionRequest.section)
    }
  }
  const sectionIdBase = useId()
  // Only the open action editor has section tabs; elsewhere every section shows.
  const sectionPanel = (value: string) => inspector ? { role: 'tabpanel', id: `${sectionIdBase}-${value}-panel`, 'aria-labelledby': `${sectionIdBase}-${value}-tab` } : {}
  const isWebSocketScript = protocol === 'websocket'
  const isGrpcScript = protocol === 'grpc'
  const isDatabaseScript = protocol === 'database'
  const isNetworkScript = protocol === 'network'
  const isHTTPSequence = action.type === 'http_sequence'
  const isHTTPRuntimeControl = isHTTPRuntimeAction(action)
  const isSourceFunction = isSourceFunctionAction(action)
  const isNativeScript = action.type === 'native_javascript'
  const isNativeRendezvous = action.type === 'rendezvous' && !action.params?.function && !Array.isArray(action.params?.args)
  const catalogDriven = !hasHandBuiltEditor(action)
  const { selectionState, openSelectionMenu, openParameterEditor } = useActionParameterMenu({
    index,
    onBeginParameterEdit,
    parameters,
  })

  return (
    <ActionProtocolContext.Provider value={protocol}><div className="action-editor-panel">
      <ActionEditorHeader action={action} issues={issues} methodColor={methodColor} />
      {blockerRepair && actionExecutionBlockers(action).length > 0 && blockerRepair}

      {inspector && <TabList className="inspector-section-tabs ux-underline-tabs" aria-label="Action property sections">
        {['request', 'checks', 'timing', 'metadata'].map(value => <button type="button" role="tab" key={value} id={`${sectionIdBase}-${value}-tab`} aria-controls={`${sectionIdBase}-${value}-panel`} aria-selected={section === value} tabIndex={section === value ? 0 : -1} onClick={() => { setSection(value); onSectionChange?.(value) }}>{value === 'checks' ? `Correlation & checks (${(action.extractors?.length || 0) + (action.assertions?.length || 0)})` : value === 'request' ? catalogDriven ? 'Settings' : isControlAction(action) ? 'Control flow' : isHTTPRuntimeControl ? 'State control' : isNativeRendezvous ? 'Rendezvous' : isNativeScript ? 'Host JavaScript' : isSourceFunction ? 'Source call' : 'Request' : value === 'timing' ? 'Timing' : 'Metadata'}</button>)}
      </TabList>}
      <div hidden={inspector && section !== 'request'} className="action-request-section" {...sectionPanel('request')}>
      <h3 className="sr-only">Request</h3>
      <ActionBodyEditorSlot.Provider value={inspector ? bodyEditor : undefined}>
      {isHTTPSequence ? (
        <HTTPSequenceFields action={action} index={index} onUpdate={onUpdate} />
      ) : (
        <>
          <ActionCoreFields hideActionType={inspector}
            action={action}
            index={index}
            protocol={protocol}
            isBrowserScript={isBrowserScript}
            isJmsScript={isJmsScript}
            catalogDriven={catalogDriven}
            onUpdate={onUpdate}
          />

          {catalogDriven && <CatalogActionForm action={action} index={index} onUpdate={onUpdate} context={catalogContext} onOpenSource={onOpenSource} />}


          {isHTTPRuntimeControl ? (
            <div className="sub-section http-runtime-action-card" role="note">
              <h4>HTTP state control</h4>
              <p>
                {action.type === 'cookie_clear'
                  ? 'Clears cookies learned by this VUser. Pinned default cookies remain authored and continue to be sent.'
                  : action.type === 'cache_clear'
                    ? 'Clears every response in this VUser’s simulated HTTP cache.'
                    : 'Closes currently idle pooled HTTP connections without interrupting active requests.'}
              </p>
            </div>
          ) : null}

          {!isHTTPRuntimeControl && isBrowserScript && action.type.startsWith('browser_') && (
            <BrowserActionFields action={action} index={index} onUpdate={onUpdate} />
          )}

          {!isHTTPRuntimeControl && isControlAction(action) && (
            <ControlFlowFields action={action} index={index} onUpdate={onUpdate} />
          )}

          {(isNativeScript || isNativeRendezvous) && <NativeScriptActionFields action={action} onChange={params => onUpdate(index, 'params', params)} />}
          {!catalogDriven && !isNativeScript && !isHTTPRuntimeControl && !isControlAction(action) && !isSourceFunction && (isWebSocketScript ? (
            <WebSocketActionFields
              action={action}
              index={index}
              onRemoveHeader={onRemoveHeader}
              onSelectionMenu={openSelectionMenu}
              onUpdate={onUpdate}
              onUpdateHeader={onUpdateHeader}
            />
          ) : isGrpcScript ? (
            <GrpcActionFields
              action={action}
              index={index}
              onRemoveHeader={onRemoveHeader}
              onSelectionMenu={openSelectionMenu}
              onUpdate={onUpdate}
              onUpdateHeader={onUpdateHeader}
            />
          ) : isDatabaseScript ? (
            <DatabaseActionFields
              action={action}
              index={index}
              onSelectionMenu={openSelectionMenu}
              onUpdate={onUpdate}
            />
          ) : isNetworkScript ? (
            <NetworkActionFields
              action={action}
              index={index}
              onSelectionMenu={openSelectionMenu}
              onUpdate={onUpdate}
            />
          ) : isJmsScript ? (
            <JmsActionFields
              action={action}
              index={index}
              onRemoveHeader={onRemoveHeader}
              onRemoveMetadata={onRemoveMetadata}
              onUpdate={onUpdate}
              onUpdateHeader={onUpdateHeader}
              onUpdateMetadata={onUpdateMetadata}
              onSelectionMenu={openSelectionMenu}
            />
          ) : (
            <HttpActionFields
              protocol={protocol}
              scriptHTTPVersion={scriptHTTPVersion}
              scriptHTTPContext={scriptHTTPContext}
              action={action}
              index={index}
              isBrowserScript={isBrowserScript}
              isSoapScript={isSoapScript}
              onRemoveHeader={onRemoveHeader}
              onUpdate={onUpdate}
              onUpdateHeader={onUpdateHeader}
              onSelectionMenu={openSelectionMenu}
            />
          ))}
        </>
      )}

      </ActionBodyEditorSlot.Provider>
      </div>
      {inspector && (isHTTPRuntimeControl || isHTTPSequence || isControlAction(action)) && <div hidden={section !== 'checks'} className="sub-section" {...sectionPanel('checks')}><p>{isHTTPSequence ? 'Select an individual request to configure its correlation and checks.' : isHTTPRuntimeControl ? 'This action changes HTTP state and has no response to extract or check.' : 'Select a request inside this block to configure response extraction and checks.'}</p></div>}
      {inspector && NO_RESPONSE_ACTION_TYPES.has(action.type) && <div hidden={section !== 'checks'} className="sub-section" {...sectionPanel('checks')}><p>This action has no response to extract from or check{action.type === 'live_table' ? '; a live-table step’s results are the variables under its “Save results as” name' : ''}.</p></div>}
      {inspector && !isHTTPRuntimeControl && !isHTTPSequence && !isControlAction(action) && !NO_RESPONSE_ACTION_TYPES.has(action.type) && <div hidden={section !== 'checks'} {...sectionPanel('checks')}>
        <h3 className="sr-only">Correlation and checks</h3>
        <ActionChecks action={action} index={index} protocol={protocol} isBrowserScript={isBrowserScript} replay={checksReplay} unavailable={checksUnavailable} onAddExtractor={onAddExtractor} onUpdateExtractor={onUpdateExtractor} onRemoveExtractor={onRemoveExtractor} onAddAssertion={onAddAssertion} onUpdateAssertion={onUpdateAssertion} onRemoveAssertion={onRemoveAssertion} />
      </div>}
      <div hidden={inspector && section !== 'metadata'} {...sectionPanel('metadata')}>
        {inspector && <ActionCoreFields typeOnly action={action} index={index} protocol={protocol} isBrowserScript={isBrowserScript} isJmsScript={isJmsScript} onUpdate={onUpdate} />}		  <details className="sub-section"><summary>Advanced: analytics attribution</summary>
			<div className="form-grid">
			  <label>
				<span>Hierarchy path</span>
				<input value={action.attribution?.hierarchy_path || ''} placeholder="checkout/payment/submit" onChange={event => onUpdate(index, 'attribution', { ...(action.attribution || {}), hierarchy_path: event.target.value })} />
			  </label>
			  <label>
				<span>Page name</span>
				<input value={action.attribution?.page_name || ''} placeholder="Checkout" onChange={event => onUpdate(index, 'attribution', { ...(action.attribution || {}), page_name: event.target.value })} />
			  </label>
			</div>
		  </details></div>
      <div hidden={inspector && section !== 'timing'} {...sectionPanel('timing')}>
      {!isHTTPRuntimeControl && <ActionThinkTimeToggle action={action} index={index} onUpdate={onUpdate} onOpenThinkTimeSettings={onOpenThinkTimeSettings} />}

      </div>
      <ActionParameterMenu selectionState={selectionState} onOpenParameterEditor={openParameterEditor} />
    </div></ActionProtocolContext.Provider>
  )
}

// Control-flow blocks run for any protocol (the engine declares Protocols:["*"]),
// so they are offered in every protocol's action menu, not just browser scripts.
const CONTROL_ACTION_TYPES = ['control_if', 'control_switch', 'control_loop', 'control_parallel']
const BROWSER_ACTION_TYPES = [
  'browser_navigate',
  'browser_click',
  'browser_fill',
  'browser_select',
  'browser_wait',
  'browser_screenshot',
  'browser_dblclick',
  'browser_hover',
  'browser_drag_and_drop',
  'browser_set_files',
  'browser_press_key',
  'browser_evaluate_js',
  'browser_switch_frame',
  'browser_switch_window',
  'browser_tap',
  'browser_long_press',
  'browser_swipe',
  ...CONTROL_ACTION_TYPES,
]
const JMS_ACTION_TYPES = ['jms_publish', 'jms_consume', 'jms_request_reply', 'jms_ack', 'jms_commit', 'jms_rollback', ...CONTROL_ACTION_TYPES]
const WEBSOCKET_ACTION_TYPES = ['ws_connect', 'ws_send', 'ws_receive', 'ws_ping', 'ws_close', ...CONTROL_ACTION_TYPES]
const GRPC_ACTION_TYPES = ['grpc_unary', 'grpc_server_stream', 'grpc_client_stream', 'grpc_bidi_stream', ...CONTROL_ACTION_TYPES]
const DATABASE_ACTION_TYPES = ['db_health', 'db_begin', 'db_query', 'db_exec', 'db_procedure', 'db_commit', 'db_rollback', ...CONTROL_ACTION_TYPES]
const NETWORK_ACTION_TYPES = ['network_health', 'dns_query', 'tcp_request', 'udp_request', 'ftp_command', 'smtp_send', 'pop3_command', 'imap_command', 'ldap_bind', 'ldap_search', ...CONTROL_ACTION_TYPES]
const HTTP_ACTION_TYPES = [
  'request', 'GET', 'POST', 'PUT', 'PATCH', 'DELETE', 'HEAD', 'OPTIONS',
  'http_oauth2_token', 'cookie_clear', 'cache_clear', 'http_connections_close',
  ...CONTROL_ACTION_TYPES,
]

interface HTTPSequenceFieldsProps {
  action: Action
  index: number
  onUpdate: (i: number, f: keyof Action, v: unknown) => void
}

function HTTPSequenceFields({ action, index, onUpdate }: HTTPSequenceFieldsProps) {
  const protocol = useContext(ActionProtocolContext)
  const execution = httpSequenceExecutionSettings(action, protocol)
  const requests = httpSequenceRequests(action)
  const sourceTransaction = asString(action.metadata?.source_transaction) || asString(action.metadata?.source_transaction)
  const subtransactions = requests
    .map(request => asString(request.metadata?.source_subtransaction) || asString(request.metadata?.source_subtransaction))
    .filter(Boolean)
  const uniqueSubtransactions = [...new Set(subtransactions)]
  const extractorCount = requests.reduce((count, request) => count + (request.extractors?.length || 0), 0)
  const assertionCount = requests.reduce((count, request) => count + (request.assertions?.length || 0), 0)
  const headerCount = requests.reduce((count, request) => {
    const headerList = request.header_list || []
    const orderedNames = new Set(headerList.map(header => header.name.trim().toLowerCase()).filter(Boolean))
    const compatibilityOnlyCount = Object.keys(request.headers || {})
      .filter(name => !orderedNames.has(name.trim().toLowerCase()))
      .length
    return count + headerList.length + compatibilityOnlyCount
  }, 0)
  return (
    <>
      <div className="action-compact-row">
        <label className="action-inline-field" data-dsl-field="name"><span>Name</span><input data-author-field="name" value={action.name} onChange={e => onUpdate(index, 'name', e.target.value)} /></label>
        <label className="action-inline-field action-inline-field-compact" data-dsl-field="type"><span>Action type</span><input className="compact-fit-readonly" value="HTTP sequence" readOnly /></label>
        <label className="action-inline-field"><span>Source transaction</span><input value={sourceTransaction || action.name || ''} readOnly /></label>
      </div>
      <div className="sub-section http-sequence-section">
        <div className="sub-header">
          <h4>Sequence Summary</h4>
          <span className="sequence-summary">{requests.length} request{requests.length === 1 ? '' : 's'}</span>
        </div>
        <div className="http-sequence-summary-grid">
          <span className="metric-badge">{requests.length} req</span>
          {uniqueSubtransactions.length > 0 && <span className="metric-badge">{uniqueSubtransactions.length} subtxn</span>}
          {headerCount > 0 && <span className="metric-badge">{headerCount} hdr</span>}
          {extractorCount > 0 && <span className="metric-badge">{extractorCount} ext</span>}
          {assertionCount > 0 && <span className="metric-badge">{assertionCount} check</span>}
        </div>
        {execution && <section aria-label="HTTP sequence execution" className="http-sequence-execution">
          <div className="action-compact-row">
            <label className="action-inline-field action-inline-field-compact" data-dsl-field="params.execution_mode"><span>Sequence execution mode</span>
              <select className="compact-fit-select" aria-label="Sequence execution mode" disabled={execution.paramsInvalid} value={execution.mode === null || execution.paramsInvalid ? 'unsupported' : execution.defaultMode ? 'default' : execution.mode} onChange={event => {
                const mode = event.target.value === 'default' ? undefined : event.target.value as HTTPSequenceExecutionMode
                const updated = setHTTPSequenceExecutionMode(action, protocol, mode)
                if (updated !== action) onUpdate(index, 'params', updated.params)
              }}>
                {(execution.mode === null || execution.paramsInvalid) && <option value="unsupported">Unsupported authored settings</option>}
                <option value="default">Sequential (default)</option>
                <option value="sequential">Sequential</option>
                <option value="concurrent">Concurrent</option>
              </select>
            </label>
            <div className="action-inline-field-group" data-dsl-field="params.max_concurrency">
              <label className="action-inline-field action-inline-field-compact"><span>Maximum concurrent requests</span>
                <input className="compact-fit-number" aria-label="Maximum concurrent requests" type="number" min={1} max={16} step={1} disabled={execution.paramsInvalid} value={execution.limitInput} placeholder={execution.limitValid ? 'Automatic' : 'Invalid authored limit'} onChange={event => {
                  const updated = setHTTPSequenceMaxConcurrency(action, protocol, event.target.value === '' ? undefined : Number(event.target.value))
                  if (updated !== action) onUpdate(index, 'params', updated.params)
                }} />
              </label>
              <FieldHelpTip label="About HTTP sequence execution" title="Sequence execution">
                <p>Concurrent mode: 1–16. Blank uses the smaller of 8 and the request count. Retained limits must be valid even in sequential mode.</p>
                {execution.mode === 'concurrent' ? (
                  <p>Requests share the parent HTTP session. All request values are prepared in source order before dispatch; extracted values become available after the group joins. Sibling requests cannot consume values extracted within this group. Replay debugger pausing and stepping occur at the group boundary. Concurrent groups support at most 256 requests and bounded preparation.</p>
                ) : (
                  <p>Requests run in source order. Each request can use values extracted by earlier requests in the sequence.</p>
                )}
              </FieldHelpTip>
            </div>
          </div>
          <p className="sequence-summary-note" role="status">{!execution.valid ? 'Execution settings need review.' : execution.mode === 'concurrent' ? `Concurrent group · up to ${execution.effectiveConcurrency} requests in flight.` : execution.defaultMode ? 'Sequential execution (default).' : 'Sequential execution.'}</p>
          {(execution.paramsInvalid || execution.mode === null) && <p role="alert">Authored execution settings are malformed or unsupported. Review the sequence JSON; existing values remain unchanged until explicitly edited.</p>}
          {!execution.limitValid && <p role="alert">Authored concurrency limit is invalid. Use an integer from 1 to 16 or clear the field for automatic concurrency. The saved value has not been clamped.</p>}
          {execution.mode === 'concurrent' && !execution.concurrentChildrenValid && <p role="alert">Concurrent groups require 1–256 child request objects. Review the request list in the sequence JSON.</p>}
        </section>}
        {!execution && <p className="sequence-summary-note">HTTP sequence execution controls are available for HTTP scripts.</p>}
        <p className="sequence-summary-note">
          Expand the sequence in the Author outline to inspect individual requests.
        </p>
        </div>
    </>
  )
}

interface ActionEditorHeaderProps {
  action: Action
  issues: AuthoringIssue[]
  methodColor: (method: string) => string
}

function ActionEditorHeader({ action, issues, methodColor }: ActionEditorHeaderProps) {
  const badgeLabel = action.type === 'http_sequence' ? 'SEQ' : action.type
  const reviewAction = action.type === 'source_review' || action.type === 'review_required'
  const fallbackCount = actionSelectorFallbackCount(action)
  const reviewGated = actionRequiresReview(action)
  const executionBlockers = actionExecutionBlockers(action)
  const executionBlocked = executionBlockers.length > 0
  return (
    <>
      <div className="action-editor-top">
        <span className={`action-badge${reviewAction ? ' action-badge-review' : ''}`} style={reviewAction ? undefined : { color: methodColor(action.type) }}>{badgeLabel}</span>
        <h2 tabIndex={-1} data-inspector-focus>{action.name || 'Unnamed action'}</h2>
        {(isControlAction(action) || reviewGated || executionBlocked || fallbackCount > 0) && (
          <div className="action-editor-issue-pills">
            {isControlAction(action) && <span className="action-signal-pill control">control</span>}
            {executionBlocked
              ? <span className="action-signal-pill error" title={blockedStepBadgeTitle(action, executionBlockers)}>blocked</span>
              : reviewGated && <span className="action-signal-pill warning">review</span>}
            {isReviewGatedJavaScriptAction(action) && <span className="action-signal-pill warning">js</span>}
            {fallbackCount > 0 && <span className="action-signal-pill selector">fallbacks {fallbackCount}</span>}
          </div>
        )}
        {issues.length > 0 && (
          <div className="action-editor-issue-pills">
            {issues.map((issue) => (
              <span key={issue.id} className={`action-signal-pill ${issue.severity}`}>{issue.severity}</span>
            ))}
          </div>
        )}
      </div>
      {issues.length > 0 && (
        <div className="action-editor-issues">
          {issues.map((issue) => (
            <div key={`${issue.id}:message`} className={`action-editor-issue ${issue.severity}`}>
              {issue.message}
            </div>
          ))}
        </div>
      )}
    </>
  )
}

interface ActionCoreFieldsProps {
  hideActionType?: boolean
  typeOnly?: boolean
  action: Action
  index: number
  protocol: string
  isBrowserScript: boolean
  isJmsScript: boolean
  /** The catalog form edits the action's own fields (target included). */
  catalogDriven?: boolean
  onUpdate: (i: number, f: keyof Action, v: unknown) => void
}

function formatControlActions(actions: Action[] | undefined) {
  return JSON.stringify(actions || [], null, 2)
}

function parseControlActions(value: string): Action[] | null {
  try {
    const parsed = JSON.parse(value)
    return Array.isArray(parsed) ? parsed as Action[] : null
  } catch {
    return null
  }
}

// A new control-block step seeds an empty type so the author picks one matching
// the script protocol (not a browser/HTTP default).
const DEFAULT_CONTROL_STEP: Action = { name: '', type: '', target: '' } as Action

// Maximum control-flow nesting the structured editor renders inline; deeper
// blocks remain editable through each branch's JSON escape hatch.
const MAX_CONTROL_UI_DEPTH = 4

const CONDITION_OPERATORS: Array<{ value: string; label: string }> = [
  { value: 'exists', label: 'exists' },
  { value: 'not_exists', label: 'not exists' },
  { value: 'eq', label: 'equals' },
  { value: 'ne', label: 'not equals' },
  { value: 'contains', label: 'contains' },
  { value: 'not_contains', label: 'not contains' },
  { value: 'gt', label: 'greater than' },
  { value: 'gte', label: 'greater/equal' },
  { value: 'lt', label: 'less than' },
  { value: 'lte', label: 'less/equal' },
]

function isControlContainerType(type?: string): boolean {
	return type === 'control_if' || type === 'control_switch' || type === 'control_loop' || type === 'control_parallel'
}

interface ConditionEditorProps {
  condition: Record<string, any>
  onChange: (patch: Record<string, unknown>) => void
  leftLabel?: string
  fieldPrefix?: string
}

// Reusable left/op/right condition editor, shared by control_if, the while-loop
// predicate, and the foreach early-exit predicate. (CEL `expr` conditions remain
// editable through the JSON escape hatch.)
function ConditionEditor({ condition, onChange, leftLabel = 'Condition Left', fieldPrefix = 'control.condition' }: ConditionEditorProps) {
  const unary = condition.op === 'exists' || condition.op === 'not_exists'
	const hasExpression = Boolean(String(condition.expr || '').trim())
  return (
    <>
		<label className="full-width" data-dsl-field={`${fieldPrefix}.expr`}>
			<span>CEL Expression (optional)</span>
			<input value={condition.expr || ''} onChange={e => onChange({ expr: e.target.value })} placeholder="var.status == 'ready'" />
		</label>
      <label className="full-width" data-dsl-field={`${fieldPrefix}.left`}>
        <span>{leftLabel}</span>
		<input value={condition.left || ''} disabled={hasExpression} onChange={e => onChange({ left: e.target.value })} placeholder="{{var.status}}" />
      </label>
      <label data-dsl-field={`${fieldPrefix}.op`}>
        <span>Operator</span>
		<select value={condition.op || 'exists'} disabled={hasExpression} onChange={e => onChange({ op: e.target.value })}>
          {CONDITION_OPERATORS.map(op => <option key={op.value} value={op.value}>{op.label}</option>)}
        </select>
      </label>
      <label data-dsl-field={`${fieldPrefix}.right`}>
        <span>Condition Right</span>
		<input value={condition.right || ''} disabled={hasExpression || unary} onChange={e => onChange({ right: e.target.value })} placeholder="ready" />
      </label>
    </>
  )
}

interface ControlBranchEditorProps {
  label: string
  steps: Action[] | undefined
  onChange: (steps: Action[]) => void
  depth?: number
}

const CONTROL_BRANCH_STEP_WINDOW = 100

// Structured editor for a control block's child steps (then/else/loop). Each step
// is an editable row (type / name / target) with add / remove / reorder. A step
// whose type is control_if/control_switch/control_loop expands inline into a nested control
// editor (bounded by MAX_CONTROL_UI_DEPTH); control_break / control_continue render
// as leaf rows. A per-branch "JSON" toggle is the escape hatch for anything the
// row form can't express. Step edits preserve unknown keys (R1).
// Exported for focused render tests.
export function ControlBranchEditor({ label, steps, onChange, depth = 0 }: ControlBranchEditorProps) {
  const protocol = useContext(ActionProtocolContext)
  const types = dslActionTypesForProtocol(protocol).map(spec => spec.type)
  const availableTypes = types.length ? types : [...HTTP_ACTION_TYPES, 'request', 'control_break', 'control_continue']
  const list = steps || []
  const [mode, setMode] = useState<'structured' | 'json'>('structured')
  const [jsonDraft, setJsonDraft] = useState('')
  const [jsonInvalid, setJsonInvalid] = useState(false)
  const [visibleStepCount, setVisibleStepCount] = useState(CONTROL_BRANCH_STEP_WINDOW)

  useEffect(() => {
    if (mode === 'json') {
      setJsonDraft(formatControlActions(steps))
      setJsonInvalid(false)
    }
  }, [steps, mode])

  const commitJson = () => {
    const parsed = parseControlActions(jsonDraft)
    setJsonInvalid(parsed === null)
    if (parsed !== null) onChange(parsed)
  }

  const effectiveVisibleCount = Math.max(CONTROL_BRANCH_STEP_WINDOW, visibleStepCount)
  const visibleSteps = list.length > effectiveVisibleCount ? list.slice(0, effectiveVisibleCount) : list
  const remainingStepCount = Math.max(0, list.length - visibleSteps.length)
  const addStep = (step: Action) => {
    if (list.length >= effectiveVisibleCount) {
      setVisibleStepCount(list.length + 1)
    }
    onChange(appendActionStep(list, step))
  }
  const canNest = depth < MAX_CONTROL_UI_DEPTH - 1

  return (
    <div className="control-branch full-width">
      <div className="control-branch-header">
        <span>{label}</span>
        <small>{list.length} step{list.length === 1 ? '' : 's'}</small>
        <div className="control-branch-modes">
          <button type="button" className={`btn btn-sm ${mode === 'structured' ? 'btn-secondary' : 'btn-ghost'}`} onClick={() => setMode('structured')}>Steps</button>
          <button type="button" className={`btn btn-sm ${mode === 'json' ? 'btn-secondary' : 'btn-ghost'}`} onClick={() => { setJsonDraft(formatControlActions(list)); setJsonInvalid(false); setMode('json') }}>JSON</button>
        </div>
      </div>
      {mode === 'structured' ? (
        <div className="control-step-list">
          {list.length === 0 && <div className="control-step-empty">No steps yet. Add one, or switch to JSON.</div>}
          {visibleSteps.map((step, i) => {
            const isContainer = isControlContainerType(step.type)
            const isLeafControl = step.type === 'control_break' || step.type === 'control_continue'
            return (
              <div className={`control-step-row${isContainer ? ' control-step-nested' : ''}`} key={i}>
                <div className="control-step-fields">
                  <select className="control-step-type" value={step.type || ''} aria-label={`${label} step ${i + 1} type`} onChange={e => onChange(updateActionStepField(list, i, 'type', e.target.value))}><option value="">Choose action type</option>{Array.from(new Set([step.type, ...availableTypes])).filter(Boolean).map(type => <option key={type} value={type}>{humanActionType(type)}</option>)}</select>
                  <input className="control-step-name" value={step.name || ''} placeholder="name" aria-label={`${label} step ${i + 1} name`} onChange={e => onChange(updateActionStepField(list, i, 'name', e.target.value))} />
                  {!isContainer && !isLeafControl && (
                    <input className="control-step-target" value={step.target || ''} placeholder="target" aria-label={`${label} step ${i + 1} target`} onChange={e => onChange(updateActionStepField(list, i, 'target', e.target.value))} />
                  )}
                  <div className="control-step-actions">
                    <button type="button" className="btn-icon" disabled={i === 0} aria-label="Move step up" onClick={() => onChange(moveActionStep(list, i, -1))}>↑</button>
                    <button type="button" className="btn-icon" disabled={i === list.length - 1} aria-label="Move step down" onClick={() => onChange(moveActionStep(list, i, 1))}>↓</button>
                    <button type="button" className="btn-icon danger" aria-label="Remove step" onClick={() => onChange(removeActionStep(list, i))}>✕</button>
                  </div>
                </div>
                {isContainer && depth < MAX_CONTROL_UI_DEPTH && (
                  <ControlFlowFields
                    action={step}
                    index={i}
                    depth={depth + 1}
                    onUpdate={(stepIndex, field, value) => onChange(updateActionStepField(list, stepIndex, field, value))}
                  />
                )}
                {isContainer && depth >= MAX_CONTROL_UI_DEPTH && (
                  <div className="control-step-empty">Nested too deep — edit this block via the JSON view above.</div>
                )}
              </div>
            )
          })}
          {remainingStepCount > 0 && (
            <button
              type="button"
              className="btn btn-sm btn-ghost"
              onClick={() => setVisibleStepCount(count => Math.max(CONTROL_BRANCH_STEP_WINDOW, count) + CONTROL_BRANCH_STEP_WINDOW)}
            >
              Show next {Math.min(CONTROL_BRANCH_STEP_WINDOW, remainingStepCount)} steps ({visibleSteps.length} of {list.length})
            </button>
          )}
          <div className="control-step-add-row">
            <button type="button" className="btn btn-sm btn-ghost" onClick={() => addStep({ ...DEFAULT_CONTROL_STEP })}>+ Step</button>
            {canNest && (
              <>
                <button type="button" className="btn btn-sm btn-ghost" onClick={() => addStep({ name: '', type: 'control_if', target: '', control: { steps: [] } } as Action)}>+ If</button>
				<button type="button" className="btn btn-sm btn-ghost" onClick={() => addStep({ name: '', type: 'control_switch', target: '', control: { cases: [{ condition: { op: 'exists' }, steps: [] }], default: [] } } as Action)}>+ Switch</button>
                <button type="button" className="btn btn-sm btn-ghost" onClick={() => addStep({ name: '', type: 'control_loop', target: '', control: { steps: [] } } as Action)}>+ Loop</button>
              </>
            )}
            <button type="button" className="btn btn-sm btn-ghost" onClick={() => addStep({ name: '', type: 'control_break', target: '' } as Action)}>+ Break</button>
            <button type="button" className="btn btn-sm btn-ghost" onClick={() => addStep({ name: '', type: 'control_continue', target: '' } as Action)}>+ Continue</button>
          </div>
        </div>
      ) : (
        <>
          <textarea className={`body-textarea ${jsonInvalid ? 'invalid' : ''}`} rows={6} value={jsonDraft} aria-label={`${label} JSON`} onChange={e => setJsonDraft(e.target.value)} onBlur={commitJson} />
          {jsonInvalid && <div className="browser-config-warning">{label} must be a JSON array.</div>}
        </>
      )}
    </div>
  )
}

type LoopMode = 'count' | 'while' | 'foreach'

function loopModeOf(control: Record<string, any>): LoopMode {
  if (control.for_each) return 'foreach'
  if ((control.count ?? 0) > 0) return 'count'
  if (control.condition) return 'while'
  return 'count'
}

interface ControlFlowFieldsProps {
  action: Action
  index: number
  onUpdate: (i: number, f: keyof Action, v: unknown) => void
  depth?: number
}

function ForEachSourceField({ value, onChange }: { value: string; onChange: (value: string) => void }) {
  const options = useForEachSources()
  const datasetOptions = options.filter(option => option.group === 'dataset')
  const sharedOptions = options.filter(option => option.group === 'shared')
  const trimmed = value.trim()
  const matched = trimmed ? options.find(option => option.name.toLowerCase() === trimmed.toLowerCase()) : undefined
  const [customSelected, setCustomSelected] = useState(false)
  const customMode = customSelected || (Boolean(trimmed) && !matched)
  const selectValue = customMode ? '__custom__' : matched ? matched.name : ''
  return (
    <>
      <label data-dsl-field="control.for_each.source">
        <span>Data source</span>
        <select
          aria-label="Data source"
          value={selectValue}
          onChange={e => {
            const next = e.target.value
            if (next === '__custom__') {
              setCustomSelected(true)
              return
            }
            setCustomSelected(false)
            onChange(next)
          }}
        >
          <option value="">Select a data source…</option>
          {datasetOptions.length > 0 && (
            <optgroup label="Datasets in this script">
              {datasetOptions.map(option => <option key={`ds:${option.name}`} value={option.name}>{option.label}</option>)}
            </optgroup>
          )}
          {sharedOptions.length > 0 && (
            <optgroup label="Shared data">
              {sharedOptions.map(option => <option key={`shared:${option.name}`} value={option.name}>{option.label}</option>)}
            </optgroup>
          )}
          <option value="__custom__">Other name…</option>
        </select>
      </label>
      {customMode && (
        <>
          <label data-dsl-field="control.for_each.source">
            <span>Data source name</span>
            <input aria-label="Data source name" value={value} onChange={e => onChange(e.target.value)} placeholder="users" />
          </label>
          {Boolean(trimmed) && !matched && (
            <p className="new-test-inline-note" role="status">
              No dataset or shared alias has this name yet. Until one is added or bound, the loop runs no rows.
            </p>
          )}
        </>
      )}
    </>
  )
}

export function ControlFlowFields({ action, index, onUpdate, depth = 0 }: ControlFlowFieldsProps) {
  const forEachOptions = useForEachSources()
  const control = (action.control || {}) as Record<string, any>
  const condition = (control.condition || {}) as Record<string, any>
	const isLoop = action.type === 'control_loop'
	const isSwitch = action.type === 'control_switch'
	const isParallel = action.type === 'control_parallel'
	const cases = Array.isArray(control.cases) ? control.cases as Array<Record<string, any>> : []
	const branches = Array.isArray(control.branches) ? control.branches as Array<Record<string, any>> : []
  const loopMode = loopModeOf(control)
  const forEach = (control.for_each || {}) as Record<string, any>
  const forEachCondition = (forEach.condition || {}) as Record<string, any>
  const forEachSourceName = String(forEach.source || '').trim()
  const matchedForEachOption = forEachSourceName
    ? forEachOptions.find(option => option.name.toLowerCase() === forEachSourceName.toLowerCase())
    : undefined
  const forEachRowVar = String(forEach.var || 'row').trim() || 'row'

  const updateControl = (patch: Record<string, unknown>) => {
    onUpdate(index, 'control', { ...control, ...patch })
  }
  const updateCondition = (patch: Record<string, unknown>) => {
    updateControl({ condition: { ...condition, ...patch } })
  }
  const updateForEach = (patch: Record<string, unknown>) => {
    updateControl({ for_each: { ...forEach, ...patch } })
  }
  const updateForEachCondition = (patch: Record<string, unknown>) => {
    updateForEach({ condition: { ...forEachCondition, ...patch } })
  }
  const switchLoopMode = (mode: LoopMode) => {
    if (mode === 'count') {
      updateControl({ for_each: undefined, count: control.count && control.count > 0 ? control.count : 1 })
    } else if (mode === 'while') {
      updateControl({ for_each: undefined, count: 0, condition: control.condition || { op: 'exists' } })
    } else {
      updateControl({ count: 0, for_each: control.for_each || { source: '', var: 'row' } })
    }
  }
	const updateCase = (caseIndex: number, patch: Record<string, unknown>) => {
		updateControl({ cases: cases.map((item, current) => current === caseIndex ? { ...item, ...patch } : item) })
	}
	const moveCase = (caseIndex: number, delta: number) => {
		const target = caseIndex + delta
		if (target < 0 || target >= cases.length) return
		const next = [...cases]
		;[next[caseIndex], next[target]] = [next[target], next[caseIndex]]
		updateControl({ cases: next })
	}
	const updateBranch = (branchIndex: number, patch: Record<string, unknown>) => {
		updateControl({ branches: branches.map((item, current) => current === branchIndex ? { ...item, ...patch } : item) })
	}
	const moveBranch = (branchIndex: number, delta: number) => {
		const target = branchIndex + delta
		if (target < 0 || target >= branches.length) return
		const next = [...branches]
		;[next[branchIndex], next[target]] = [next[target], next[branchIndex]]
		updateControl({ branches: next })
	}

  return (
    <div
      className="sub-section control-flow-section"
      data-dsl-nested={depth > 0 ? 'true' : undefined}
      data-dsl-action-type={depth > 0 ? action.type : undefined}
    >
	  <div className="sub-header"><h4>{isLoop ? 'Loop' : isSwitch ? 'Switch' : isParallel ? 'Parallel branches' : 'Condition'}</h4></div>
      <div className="form-grid">
		{isParallel && (
			<>
				<label data-dsl-field="control.concurrency">
					<span>Concurrency</span>
					<input type="number" min="1" max="16" value={control.concurrency ?? 4} onChange={event => updateControl({ concurrency: Math.min(16, Math.max(1, Number(event.target.value) || 4)) })} />
				</label>
				<label className="dashboard-workspace-check" data-dsl-field="control.fail_fast">
					<input type="checkbox" checked={Boolean(control.fail_fast)} onChange={event => updateControl({ fail_fast: event.target.checked })} />
					<span>Fail fast</span>
				</label>
				{branches.map((branch, branchIndex) => (
					<div className="control-switch-case full-width" key={branchIndex}>
						<div className="control-switch-case-header">
							<input aria-label={`Parallel branch ${branchIndex + 1} name`} data-dsl-field="control.branches.name" value={branch.name || ''} placeholder={`branch_${branchIndex + 1}`} onChange={event => updateBranch(branchIndex, { name: event.target.value })} />
							<button type="button" className="btn-icon" disabled={branchIndex === 0} aria-label={`Move branch ${branchIndex + 1} up`} onClick={() => moveBranch(branchIndex, -1)}>↑</button>
							<button type="button" className="btn-icon" disabled={branchIndex === branches.length - 1} aria-label={`Move branch ${branchIndex + 1} down`} onClick={() => moveBranch(branchIndex, 1)}>↓</button>
							<button type="button" className="btn-icon danger" disabled={branches.length <= 2} aria-label={`Remove branch ${branchIndex + 1}`} onClick={() => updateControl({ branches: branches.filter((_, current) => current !== branchIndex) })}>✕</button>
						</div>
						<ControlBranchEditor label={`${branch.name || `Branch ${branchIndex + 1}`} steps`} steps={branch.steps} onChange={steps => updateBranch(branchIndex, { steps })} depth={depth} />
					</div>
				))}
				<button type="button" className="btn btn-sm btn-ghost" disabled={branches.length >= 16} onClick={() => updateControl({ branches: [...branches, { name: `branch_${branches.length + 1}`, steps: [] }] })}>+ Branch</button>
			</>
		)}
		{isSwitch && (
			<>
				{cases.map((switchCase, caseIndex) => {
					const caseCondition = (switchCase.condition || {}) as Record<string, any>
					return (
						<div className="control-switch-case full-width" key={caseIndex}>
							<div className="control-switch-case-header">
								<strong>Case {caseIndex + 1}</strong>
								<button type="button" className="btn-icon" disabled={caseIndex === 0} aria-label={`Move case ${caseIndex + 1} up`} onClick={() => moveCase(caseIndex, -1)}>↑</button>
								<button type="button" className="btn-icon" disabled={caseIndex === cases.length - 1} aria-label={`Move case ${caseIndex + 1} down`} onClick={() => moveCase(caseIndex, 1)}>↓</button>
								<button type="button" className="btn-icon danger" aria-label={`Remove case ${caseIndex + 1}`} onClick={() => updateControl({ cases: cases.filter((_, current) => current !== caseIndex) })}>✕</button>
							</div>
							<div className="form-grid">
								<ConditionEditor condition={caseCondition} fieldPrefix="control.cases.condition" onChange={patch => updateCase(caseIndex, { condition: { ...caseCondition, ...patch } })} />
								<ControlBranchEditor label={`Case ${caseIndex + 1} steps`} steps={switchCase.steps} onChange={steps => updateCase(caseIndex, { steps })} depth={depth} />
							</div>
						</div>
					)
				})}
				<button type="button" className="btn btn-sm btn-ghost" onClick={() => updateControl({ cases: [...cases, { condition: { op: 'exists' }, steps: [] }] })}>+ Case</button>
				<ControlBranchEditor label="Default steps" steps={control.default} onChange={steps => updateControl({ default: steps })} depth={depth} />
			</>
		)}
        {isLoop && (
          <label>
            <span>Loop Mode</span>
            <select value={loopMode} onChange={e => switchLoopMode(e.target.value as LoopMode)}>
              <option value="count">Count</option>
              <option value="while">While (condition)</option>
              <option value="foreach">For-each (data source)</option>
            </select>
          </label>
        )}

        {/* control_if branch predicate, or the while-loop predicate. */}
		{!isSwitch && !isParallel && (!isLoop || loopMode === 'while') && (
          <ConditionEditor condition={condition} onChange={updateCondition} />
        )}

        {isLoop && loopMode === 'count' && (
          <label data-dsl-field="control.count">
            <span>Loop Count</span>
            <input type="number" min="0" value={control.count ?? 0} onChange={e => updateControl({ count: Math.max(0, Number(e.target.value) || 0) })} />
          </label>
        )}

        {isLoop && loopMode === 'foreach' && (
          <>
            <ForEachSourceField value={forEach.source || ''} onChange={source => updateForEach({ source })} />
            <label data-dsl-field="control.for_each.var">
              <span>Row variable</span>
              <input value={forEach.var || ''} onChange={e => updateForEach({ var: e.target.value })} placeholder="row" />
            </label>
            <div className="control-foreach-hint full-width">
              {matchedForEachOption?.columns?.length
                ? `Each row binds ${matchedForEachOption.columns.slice(0, 6).map(column => `{{var.${forEachRowVar}.${column}}}`).join(', ')}${matchedForEachOption.columns.length > 6 ? ` (+${matchedForEachOption.columns.length - 6} more)` : ''} for the loop body.`
                : `Each row binds as {{var.${forEachRowVar}.<column>}} for the loop body.`}
            </div>
            <ConditionEditor condition={forEachCondition} fieldPrefix="control.for_each.condition" onChange={updateForEachCondition} leftLabel="Stop-when Left (optional)" />
          </>
        )}

        {isLoop && (
          <div className="action-inline-field-group" data-dsl-field="control.max_iterations">
            <label className="action-inline-field action-inline-field-compact">
              <span>Max iterations</span>
              <input className="compact-fit-number" type="number" min="0" value={control.max_iterations ?? 0} onChange={e => updateControl({ max_iterations: Math.max(0, Number(e.target.value) || 0) })} />
            </label>
            <FieldHelpTip label="About max iterations" title="Max iterations">
              <p>0 uses the runtime limit of 1,000 for condition-driven loops. A positive value sets an explicit safety bound.</p>
            </FieldHelpTip>
          </div>
        )}

		{!isSwitch && !isParallel && <ControlBranchEditor label={isLoop ? 'Loop steps' : 'Then steps'} steps={control.steps} onChange={steps => updateControl({ steps })} depth={depth} />}
        {action.type === 'control_if' && (
          <ControlBranchEditor label="Else steps" steps={control.else} onChange={steps => updateControl({ else: steps })} depth={depth} />
        )}
      </div>
    </div>
  )
}

function ActionCoreFields({ hideActionType = false, typeOnly = false, action, index, protocol, isBrowserScript, isJmsScript, catalogDriven = false, onUpdate }: ActionCoreFieldsProps) {
  const transactionFieldId = useId()
  const transactionLabelId = `${transactionFieldId}-label`
  const transactionHintId = `${transactionFieldId}-hint`
  const showSelector = isBrowserScript && dslActionUsesSelector(action.type)
  const showValue = isBrowserScript && dslActionUsesValue(action.type)
  const isWebSocketScript = protocol === 'websocket'
  const isGrpcScript = protocol === 'grpc'
  const isDatabaseScript = protocol === 'database'
  const isNetworkScript = protocol === 'network'
  const targetLabel = isJmsScript
    ? 'Destination'
    : isBrowserScript
    ? action.type === 'browser_navigate'
      ? 'URL or Path'
      : action.type === 'browser_evaluate_js'
        ? 'JavaScript'
        : action.type === 'browser_switch_window'
          ? 'Window Title or URL'
      : action.type === 'browser_wait'
        ? 'Wait Target or Duration'
        : 'Target Selector'
    : isWebSocketScript
      ? action.type === 'ws_connect' ? 'Endpoint' : 'Connection or Topic'
      : isGrpcScript
        ? 'Service / Method'
        : isDatabaseScript
          ? action.type === 'db_procedure' ? 'Procedure' : 'SQL'
          : isNetworkScript
            ? 'Endpoint / Host'
    : 'Target (URL or path)'
  const targetPlaceholder = isJmsScript
    ? 'orders.in or {{data.destinations.queue}}'
    : isBrowserScript
    ? action.type === 'browser_navigate'
      ? 'https://example.com or /login'
      : action.type === 'browser_evaluate_js'
        ? 'window.app.ready === true'
        : action.type === 'browser_switch_window'
          ? 'checkout or /payment'
      : action.type === 'browser_wait'
        ? '#ready, text, or 0.75s'
        : '#submit'
    : isWebSocketScript
      ? action.type === 'ws_connect' ? '/ws or wss://example.com/ws' : 'Leave blank to use active connection'
      : isGrpcScript
        ? 'package.Service/Method'
        : isDatabaseScript
          ? 'select id from users where id = ?'
          : isNetworkScript
            ? 'localhost:8080, example.com, or dc=example,dc=com'
    : '/api/resource'
  const actionTypes = isBrowserScript
    ? BROWSER_ACTION_TYPES
    : isJmsScript
      ? JMS_ACTION_TYPES
      : isWebSocketScript
        ? WEBSOCKET_ACTION_TYPES
        : isGrpcScript
          ? GRPC_ACTION_TYPES
          : isDatabaseScript
            ? DATABASE_ACTION_TYPES
            : isNetworkScript
              ? NETWORK_ACTION_TYPES
              : HTTP_ACTION_TYPES
  const actionTypeLabel = 'Action type'
  const selectableActionTypes = actionTypes.includes(action.type) ? actionTypes : [action.type, ...actionTypes]

  // http_oauth2_token is an engine action driven by params (no target/headers/body),
  // so it gets a dedicated field editor instead of the generic HTTP request inputs.
  const isOAuthTokenAction = action.type === 'http_oauth2_token'
  const isRuntimeStateAction = isHTTPRuntimeAction(action)
  const oauthParams = (action.params || {}) as Record<string, unknown>
  const oauthStr = (key: string, fallback = '') => (typeof oauthParams[key] === 'string' ? (oauthParams[key] as string) : fallback)
  const setOAuthParam = (key: string, value: string) => onUpdate(index, 'params', { ...oauthParams, [key]: value })
  const oauthGrant = oauthStr('grant_type', 'client_credentials')
	const changeActionType = (nextType: string) => {
		onUpdate(index, 'type', nextType)
		if (nextType === 'control_parallel' && !(action.control?.branches?.length)) {
			onUpdate(index, 'control', {
				branches: [{ name: 'branch_1', steps: [] }, { name: 'branch_2', steps: [] }],
				concurrency: 4,
				fail_fast: false,
			})
		}
	}

  const typeField = (<label className="action-inline-field action-inline-field-compact" data-dsl-field="type"><span>{actionTypeLabel}</span>
        <select className="compact-fit-select" value={action.type} onChange={e => changeActionType(e.target.value)}>
          {selectableActionTypes.map(type => <option key={type}>{type}</option>)}
        </select>
      </label>)
  const isHttpRequestAction = actionTypes === HTTP_ACTION_TYPES && (action.type === 'request' || ['GET', 'POST', 'PUT', 'PATCH', 'DELETE', 'HEAD', 'OPTIONS'].includes(action.type))
  const [queryParamsOpen, setQueryParamsOpen] = useState(false)
  useEffect(() => {
    setQueryParamsOpen(false)
  }, [index, action.type])
  const parsedQueryCount = useMemo(
    () => (isHttpRequestAction ? parseTargetQueryParams(action.target || '').params.length : 0),
    [action.target, isHttpRequestAction],
  )
  const htmlStep = htmlStepOf(action.params)
  if (typeOnly) return typeField
  return (
    <div className="action-core-fields">
      <div className="action-compact-row">
        <label className="action-inline-field" data-dsl-field="name">
          <span>Name</span>
          <input data-author-field="name" value={action.name} onChange={e => onUpdate(index, 'name', e.target.value)} />
        </label>
        {!hideActionType && typeField}
        {/* A transaction marker opens or closes a transaction itself; wrapping it in another is meaningless. */}
        {action.type !== 'source_transaction' && (
          <div className="action-inline-field-group" data-dsl-field="metadata">
            <label className="action-inline-field" data-dsl-field="metadata.transaction">
              <span id={transactionLabelId}>Transaction</span>
              <input
                aria-labelledby={transactionLabelId}
                aria-describedby={transactionHintId}
                value={actionTransactionName(action)}
                placeholder="(none)"
                title="Wrap this action in a named transaction — timed and aggregated (TPS, percentiles, pass/fail); SLAs attach to it."
                onChange={e => onUpdate(index, 'metadata', setActionTransactionName(action, e.target.value).metadata)}
              />
              <small id={transactionHintId} className="field-hint sr-only">Timed and aggregated (TPS, percentiles, pass/fail); transaction and phase SLAs attach to this name.</small>
            </label>
            <FieldHelpTip label="About transaction wrapping" title="Transaction">
              <p>Timed and aggregated (TPS, percentiles, pass/fail); transaction and phase SLAs attach to this name.</p>
            </FieldHelpTip>
          </div>
        )}
      </div>

      {isHttpRequestAction && !htmlStep && (
        <>
          <div className="action-endpoint-bar">
            <label className="action-inline-field action-inline-field-compact action-method-field" data-dsl-field="method">
              <span>HTTP method</span>
              <select
                className="compact-fit-select action-method-select"
                aria-label="HTTP method"
                value={action.method || (action.type === 'request' ? 'GET' : action.type)}
                onChange={e => onUpdate(index, 'method', e.target.value)}
              >
                {['GET', 'POST', 'PUT', 'PATCH', 'DELETE', 'HEAD', 'OPTIONS'].map(method => <option key={method}>{method}</option>)}
              </select>
            </label>
            <label className="action-inline-field action-target-field" data-dsl-field="target">
              <span>{targetLabel}</span>
              <ReferenceField
                value={action.target || ''}
                onChange={value => onUpdate(index, 'target', value)}
                field={['target']}
                label={targetLabel}
                inputProps={{ 'data-author-field': 'target', placeholder: targetPlaceholder }}
              />
            </label>
            <button
              type="button"
              className="btn btn-sm btn-secondary action-query-toggle"
              aria-expanded={queryParamsOpen}
              onClick={() => setQueryParamsOpen(open => !open)}
            >
              Query params ({parsedQueryCount})
            </button>
          </div>
          {queryParamsOpen && (
            <QueryParamsSection
              target={action.target || ''}
              onChangeTarget={nextTarget => onUpdate(index, 'target', nextTarget)}
            />
          )}
        </>
      )}

      {isHttpRequestAction && htmlStep && (
        <div className="action-compact-row">
          <label className="action-inline-field action-inline-field-compact action-method-field" data-dsl-field="method">
            <span>HTTP method</span>
            <select
              className="compact-fit-select action-method-select"
              aria-label="HTTP method"
              value={action.method || (action.type === 'request' ? 'GET' : action.type)}
              onChange={e => onUpdate(index, 'method', e.target.value)}
            >
              {['GET', 'POST', 'PUT', 'PATCH', 'DELETE', 'HEAD', 'OPTIONS'].map(method => <option key={method}>{method}</option>)}
            </select>
          </label>
          <div className="form-hint" aria-label="HTML-mode step">HTML-mode step: {describeHTMLStep(htmlStep)}</div>
        </div>
      )}

      {isOAuthTokenAction ? (
        <div className="form-grid">
          <label className="action-inline-field action-inline-field-compact"><span>Grant Type</span>
            <select className="compact-fit-select" value={oauthGrant} onChange={e => setOAuthParam('grant_type', e.target.value)}>
              <option value="client_credentials">client_credentials</option>
              <option value="jwt_bearer">jwt_bearer</option>
              <option value="refresh_token">refresh_token</option>
              <option value="password">password</option>
            </select>
          </label>
          <label className="action-inline-field"><span>Save As (variable)</span><input value={oauthStr('save_as', 'access_token')} onChange={e => setOAuthParam('save_as', e.target.value)} placeholder="access_token" /></label>
          <label className="action-inline-field full-width"><span>Token URL</span><input value={oauthStr('token_url')} onChange={e => setOAuthParam('token_url', e.target.value)} placeholder="https://login.salesforce.com/services/oauth2/token" /></label>
          <label className="action-inline-field"><span>Client ID</span><input value={oauthStr('client_id')} onChange={e => setOAuthParam('client_id', e.target.value)} placeholder="{{env.CLIENT_ID}}" /></label>
          <label className="action-inline-field"><span>Client Secret</span><input value={oauthStr('client_secret')} onChange={e => setOAuthParam('client_secret', e.target.value)} placeholder="{{secret.CLIENT_SECRET}}" /></label>
          <label className="action-inline-field"><span>Scope</span><input value={oauthStr('scope')} onChange={e => setOAuthParam('scope', e.target.value)} placeholder="api full" /></label>
          <label className="action-inline-field"><span>Audience</span><input value={oauthStr('audience')} onChange={e => setOAuthParam('audience', e.target.value)} placeholder="https://login.salesforce.com" /></label>
          {oauthGrant === 'jwt_bearer' && (
            <>
              <label className="action-inline-field" data-dsl-field="params.issuer"><span>Issuer (iss)</span><input value={oauthStr('issuer')} onChange={e => setOAuthParam('issuer', e.target.value)} placeholder="{{env.CLIENT_ID}}" /></label>
              <label className="action-inline-field" data-dsl-field="params.subject"><span>Subject (sub)</span><input value={oauthStr('subject')} onChange={e => setOAuthParam('subject', e.target.value)} placeholder="user@example.com" /></label>
              <label className="action-inline-field full-width"><span>Private Key (PEM)</span><input value={oauthStr('private_key')} onChange={e => setOAuthParam('private_key', e.target.value)} placeholder="{{secret.JWT_PRIVATE_KEY}}" /></label>
            </>
          )}
          {oauthGrant === 'refresh_token' && (
            <label className="action-inline-field full-width"><span>Refresh Token</span><input value={oauthStr('refresh_token')} onChange={e => setOAuthParam('refresh_token', e.target.value)} placeholder="{{secret.REFRESH_TOKEN}}" /></label>
          )}
          {oauthGrant === 'password' && (
            <>
              <label className="action-inline-field" data-dsl-field="params.username"><span>Username</span><input value={oauthStr('username')} onChange={e => setOAuthParam('username', e.target.value)} placeholder="{{env.USERNAME}}" /></label>
              <label className="action-inline-field" data-dsl-field="params.password"><span>Password</span><input value={oauthStr('password')} onChange={e => setOAuthParam('password', e.target.value)} placeholder="{{secret.PASSWORD}}" /></label>
            </>
          )}
        </div>
      ) : isHttpRequestAction ? null : catalogDriven ? null : action.type === 'native_javascript' || (action.type === 'rendezvous' && !action.params?.function && !Array.isArray(action.params?.args)) ? (
        <div className="form-hint full-width">This native action runs on the load generator and has no request target.</div>
      ) : isSourceFunctionAction(action) ? (
        <SourceFunctionSummary action={action} />
      ) : isRuntimeStateAction || isControlAction(action) ? (
        <div className="form-hint full-width">This action controls execution and has no request target.</div>
      ) : htmlStep ? (
        <div className="form-hint full-width" aria-label="HTML-mode step">HTML-mode step: {describeHTMLStep(htmlStep)}</div>
      ) : (
        <div className="action-compact-row">
          <label className="action-inline-field action-target-field" data-dsl-field="target">
            <span>{targetLabel}</span>
            <ReferenceField value={action.target || ''} onChange={value => onUpdate(index, 'target', value)} field={['target']} label={targetLabel} inputProps={{ 'data-author-field': 'target', placeholder: targetPlaceholder }} />
          </label>
        </div>
      )}
      {showSelector && (
        <div className="action-compact-row">
          <div className="action-inline-field-group" data-dsl-field="selector">
            <label className="action-inline-field">
              <span>Selector override</span>
              <input data-author-field="selector" value={action.selector || ''} onChange={e => onUpdate(index, 'selector', e.target.value)} placeholder="#submit, input[name=email], [data-testid=save]" />
            </label>
            <FieldHelpTip label="About selector override" title="Selector override">
              <p>Overrides Target Selector for element lookup. An Object Repository Ref takes precedence when it resolves.</p>
            </FieldHelpTip>
          </div>
          <div className="action-inline-field-group" data-dsl-field="object_ref">
            <label className="action-inline-field">
              <span>Object repository ref</span>
              <input list="object-ref-suggestions" value={action.object_ref || ''} onChange={e => onUpdate(index, 'object_ref', e.target.value)} placeholder="login or object-repo-…:login" />
            </label>
            <FieldHelpTip label="About object repository reference" title="Object repository ref">
              <p>Binds to a project object repository by logical name; resolved to a selector and fallbacks at run time (takes precedence over the inline selector when it resolves).</p>
            </FieldHelpTip>
          </div>
        </div>
      )}
      {showValue && (
        <div className="action-compact-row">
          <label className="action-inline-field action-target-field" data-dsl-field="value">
            <span>{action.type === 'browser_set_files' ? 'File Path(s)' : action.type === 'browser_press_key' ? 'Key' : 'Value'}</span>
            <ReferenceField value={action.value || ''} onChange={value => onUpdate(index, 'value', value)} field={['value']} label={action.type === 'browser_set_files' ? 'File Path(s)' : action.type === 'browser_press_key' ? 'Key' : 'Value'} inputProps={{ placeholder: action.type === 'browser_set_files' ? 'governed asset path or {{data.files.path}}' : action.type === 'browser_press_key' ? 'Enter' : '{{data.users.email}}' }} />
          </label>
        </div>
      )}
    </div>
  )
}

interface ActionThinkTimeToggleProps {
  action: Action
  index: number
  onUpdate: (i: number, f: keyof Action, v: unknown) => void
  onOpenThinkTimeSettings?: () => void
}

function ActionThinkTimeToggle({ action, index, onUpdate, onOpenThinkTimeSettings }: ActionThinkTimeToggleProps) {
  return (
    <div className="sub-section">
      <label className="checkbox-label" data-dsl-field="think_time_after">
        <input type="checkbox" checked={action.think_time_after ?? false} onChange={e => onUpdate(index, 'think_time_after', e.target.checked)} />
        <span>Apply think time after this action</span>
      </label>
      {onOpenThinkTimeSettings && (
        <div className="action-think-time-link">
          <button type="button" className="link-button" onClick={onOpenThinkTimeSettings}>
            View all step think-time overrides →
          </button>
        </div>
      )}
    </div>
  )
}

function fixedContainingBlockOrigin(element: HTMLElement, zoom: number): { left: number; top: number } {
  const isSet = (value: string) => Boolean(value) && value !== 'none'
  for (let node = element.parentElement; node && node !== document.body; node = node.parentElement) {
    const style = getComputedStyle(node)
    const backdrop = style.backdropFilter || style.getPropertyValue('-webkit-backdrop-filter')
    if (isSet(style.transform) || isSet(style.filter) || isSet(backdrop) || isSet(style.perspective)
      || /paint|layout|strict|content/.test(style.contain || '') || /transform|filter|perspective/.test(style.willChange || '')) {
      const rect = node.getBoundingClientRect()
      return {
        left: rect.left + (node.clientLeft - node.scrollLeft) * zoom,
        top: rect.top + (node.clientTop - node.scrollTop) * zoom,
      }
    }
  }
  return { left: 0, top: 0 }
}

interface ActionParameterMenuProps {
  selectionState: ActionEditorSelectionState | null
  onOpenParameterEditor: (nextExistingName?: string | null) => void
  onOpenExistingParameter?: () => void
  onOpenOccurrenceReview?: () => void
  variant?: 'action' | 'json'
}

export function ActionParameterMenu({
  selectionState,
  onOpenParameterEditor,
  onOpenExistingParameter,
  onOpenOccurrenceReview,
  variant = 'action',
}: ActionParameterMenuProps) {
  const menuRef = useRef<HTMLDivElement>(null)
  const [place, setPlace] = useState<{ left: number; top: number } | null>(null)
  const menuX = selectionState?.x ?? 0
  const menuY = selectionState?.y ?? 0
  const isOpen = Boolean(selectionState)

  const measure = useCallback(() => {
    const element = menuRef.current
    if (!isOpen || !element) return
    const zoom = dashboardZoom()
    const origin = fixedContainingBlockOrigin(element, zoom)
    const placed = placeAtPoint({ x: menuX, y: menuY }, element.getBoundingClientRect())
    const left = (placed.left - origin.left) / zoom
    const top = (placed.top - origin.top) / zoom
    setPlace(current => (current && current.left === left && current.top === top ? current : { left, top }))
  }, [isOpen, menuX, menuY])

  useLayoutEffect(() => {
    if (!isOpen) {
      setPlace(current => (current === null ? current : null))
      return
    }
    measure()
  }, [isOpen, measure, selectionState?.existingName, variant])

  useEffect(() => {
    if (!isOpen) return
    window.addEventListener('resize', measure)
    const zoomObserver = typeof MutationObserver === 'undefined' || typeof document === 'undefined'
      ? null
      : new MutationObserver(measure)
    zoomObserver?.observe(document.documentElement, { attributes: true, attributeFilter: ['style'] })
    return () => {
      zoomObserver?.disconnect()
      window.removeEventListener('resize', measure)
    }
  }, [isOpen, measure])

  if (!selectionState) return null
  const isJson = variant === 'json'
  const initialZoom = dashboardZoom()

  return (
    <div
      ref={menuRef}
      className="action-parameter-menu"
      role="toolbar"
      aria-label="Parameter actions"
      style={{ left: place?.left ?? (selectionState.x / initialZoom), top: place?.top ?? (selectionState.y / initialZoom) }}
      onClick={event => event.stopPropagation()}
      onKeyDown={event => event.stopPropagation()}
    >
      <button type="button" className="btn btn-secondary btn-sm" onClick={() => onOpenParameterEditor(selectionState.existingName)}>
        {isJson ? 'Create new parameter' : 'Parameterize selection'}
      </button>
      {isJson && onOpenExistingParameter && (
        <button type="button" className="btn btn-sm btn-ghost" onClick={onOpenExistingParameter}>
          Use existing parameter
        </button>
      )}
      {isJson && onOpenOccurrenceReview && (
        <button type="button" className="btn btn-sm btn-ghost" onClick={onOpenOccurrenceReview}>
          Review matching occurrences
        </button>
      )}
      {selectionState.existingName && (
        <button type="button" className="btn btn-sm btn-ghost" onClick={() => onOpenParameterEditor(selectionState.existingName)}>
          Edit parameter
        </button>
      )}
    </div>
  )
}

export function ValidationEvidencePanel({ evidence }: { evidence: ValidationEvidence }) {
  const dataFit = evidence.data_source_fit
  const aiGuardrails = evidence.ai_guardrails
  const health = evidence.authoring_health
  if (!dataFit && !aiGuardrails && !health) {
    return null
  }

  return (
    <div className="validation-evidence-panel">
      {health && (
        <div className="validation-evidence-summary">
          <strong>Authoring health</strong>
          <span className={`validation-evidence-status ${health.status}`}>{formatValidationStatus(health.status)} · {health.score}</span>
        </div>
      )}
      {dataFit && (
        <section className="validation-evidence-section">
          <div className="validation-evidence-section-header">
            <strong>Data-source fit</strong>
            <span className={`validation-evidence-status ${dataFit.status}`}>{formatValidationStatus(dataFit.status)}</span>
          </div>
          {dataFit.items.length === 0 ? (
            <p>Data sources match referenced parameters and modeled row usage.</p>
          ) : (
            <ul>
              {dataFit.items.slice(0, 5).map((item, index) => (
                <li key={`${item.data_source || 'source'}:${item.parameter || 'parameter'}:${item.column || 'column'}:${index}`}>
                  <span className={`validation-evidence-status ${item.status}`}>{formatValidationStatus(item.status)}</span>
                  <span>{item.summary}</span>
                  <small>{formatDataSourceFitContext(item)}</small>
                </li>
              ))}
            </ul>
          )}
        </section>
      )}
      {aiGuardrails && (
        <section className="validation-evidence-section">
          <div className="validation-evidence-section-header">
            <strong>AI draft guardrails</strong>
            <span className={`validation-evidence-status ${aiGuardrails.status}`}>{formatValidationStatus(aiGuardrails.status)}</span>
          </div>
          <ul>
            {aiGuardrails.items.map(item => (
              <li key={item.key}>
                <span className={`validation-evidence-status ${item.status}`}>{formatValidationStatus(item.status)}</span>
                <span>{item.summary}</span>
                <small>{formatValidationStatus(item.key)}</small>
              </li>
            ))}
          </ul>
        </section>
      )}
    </div>
  )
}

function formatValidationStatus(value: string): string {
  const text = String(value || '').trim()
  if (!text) return 'Unknown'
  return text.replace(/_/g, ' ').replace(/\b\w/g, char => char.toUpperCase())
}

function formatDataSourceFitContext(item: NonNullable<ValidationEvidence['data_source_fit']>['items'][number]): string {
  const parts = [
    item.data_source ? `Source ${item.data_source}` : '',
    item.parameter ? `Parameter ${item.parameter}` : '',
    item.column ? `Column ${item.column}` : '',
    item.required_rows || item.available_rows ? `${item.available_rows || 0}/${item.required_rows || 0} rows` : '',
  ].filter(Boolean)
  return parts.join(' · ')
}
