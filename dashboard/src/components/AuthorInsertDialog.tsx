import { useEffect, useId, useMemo, useRef, useState, type KeyboardEvent, type ReactNode } from 'react'
import { createPortal } from 'react-dom'
import DialogLayer from './ux/DialogLayer'
import LoadingState from './ux/LoadingState'
import { useModalDialog } from '../hooks/useModalDialog'
import {
  dslActionTargetInfo,
  dslActionTypesForProtocol,
  dslLegacyProtocolAdvisory,
  normalizeLegacyHttpProtocol,
  useDslActionCatalog,
  type DslCatalogAction,
  type DslCatalogVariant,
} from './dslActionCatalog'
import { buildInitialActionDraft, humanActionType, type InsertInsideSlot, type InsertPosition } from './authorExperience'
import { transactionNameProblem } from './outlineTransactionEdits'
import { buildTransactionMarkerPair } from './scriptEditorWorkbench'
import { LINKED_TEMPLATES, linkedTemplateActions, sharedDataAction, suggestedResultPrefix, templateStepNames, type SharedDataContext, type TemplateSpot } from './sharedDataTemplates'
import { LIVE_TABLE_KIND_LABELS, LIVE_TABLE_OPERATIONS, type DataAliasUsage, type LiveTableKind } from './scriptDataUsageModel'
import type { ScriptActionDefinition as Action } from '../types/scripts'

// "Review required" is produced by importers and is never authored by hand.
const NOT_AUTHORABLE = new Set(['review_required'])

function protocolGroupLabel(protocol: string): string {
  const family = normalizeLegacyHttpProtocol(protocol)
  switch (family) {
    case 'http':
    case 'java_http':
      return 'HTTP requests'
    case 'soap':
      return 'SOAP requests'
    case 'browser':
      return 'Browser actions'
    case 'websocket':
      return 'WebSocket actions'
    case 'grpc':
      return 'gRPC calls'
    case 'database':
      return 'Database actions'
    case 'network':
      return 'Network actions'
    case 'jms':
      return 'JMS actions'
    case 'kafka':
      return 'Kafka actions'
    case 'eventhubs':
      return 'Event Hubs actions'
    case 'appium':
      return 'Appium actions'
    case 'java_vuser':
      return 'Java Vuser actions'
    case 'sap_gui':
      return 'SAP GUI actions'
    default:
      return 'Protocol actions'
  }
}

function isFlowControlType(type: string): boolean {
  return type.startsWith('control_') || type === 'rendezvous' || type === 'http_sync'
}

function isImportedMarkerType(type: string): boolean {
  return type.startsWith('source_') || type === 'custom_call'
}

function actionGroupForSpec(spec: Pick<DslCatalogAction, 'type' | 'protocols'>, protocol: string): string {
  if (isImportedMarkerType(spec.type)) return 'Imported source markers (advanced)'
  if (isFlowControlType(spec.type)) return 'Flow control'
  const family = normalizeLegacyHttpProtocol(protocol)
  if (!spec.protocols.includes('*')) {
    if (family === 'http' && spec.type.startsWith('ws_')) return 'WebSocket actions'
    return protocolGroupLabel(protocol)
  }
  return 'Session and utilities'
}

// Shared-data entries: a live-table operation, or a linked template of several.
const OPERATION = 'live_table:'
const TEMPLATE = 'template:'
const WORKFLOW_TRANSACTION = 'workflow:transaction'
const TRANSACTION_WORKFLOW_SUMMARY = 'Inserts paired start and end transaction markers so the steps you add between them are timed as one business transaction.'
const ALIAS = /^[A-Za-z_][A-Za-z0-9_-]{0,127}$/
const RESULT_PREFIX = /^[A-Za-z_][A-Za-z0-9_.-]{0,127}$/
const NO_VARIANTS: DslCatalogVariant[] = []

/** What the insert dialog offers for shared data: the script's aliases and a step's wiring. */
export interface InsertSharedData {
  usage: DataAliasUsage[]
  /** What a new step at the insertion point can be wired to (fresh each call). */
  context: (alias: string) => SharedDataContext
}

/** The table kind an entry needs, if one. */
function entryKind(entry: string): LiveTableKind | undefined {
  const operations = entry.startsWith(TEMPLATE) ? LINKED_TEMPLATES.find(template => template.key === entry.slice(TEMPLATE.length))?.operations || [] : [entry.slice(OPERATION.length)]
  return operations.map(operation => LIVE_TABLE_OPERATIONS[operation]?.kind).find(Boolean)
}

export function AuthorInsertDialog({
  protocol,
  seed,
  phase,
  position,
  anchorLabel,
  canInsertInside,
  insideSlots,
  insideSlot,
  onInsideSlotChange,
  slotError,
  slotActionError,
  slotBatchError,
  defaultTransactionName,
  transactionNameError,
  externalError,
  onClearExternalError,
  onPlan,
  onReconcilePlan,
  onInsert,
  onInsertMany,
  onClose,
  onOpenThinkTime,
  shouldRestoreFocus,
  library,
  sharedData,
}: {
  protocol: string; seed: Action; phase: 'init' | 'action' | 'teardown'; position: InsertPosition
  anchorLabel?: string; canInsertInside: boolean
  insideSlots?: InsertInsideSlot[]; insideSlot?: string
  onInsideSlotChange?: (slot: string) => void
  /** Returns a user-facing message when an action type is not allowed at the chosen slot. */
  slotError?: (actionType: string) => string | null
  /** Returns a user-facing message when an action (including nested control.* steps) is not allowed at the chosen slot. */
  slotActionError?: (action: Action) => string | null
  /** Returns a user-facing message when a multi-step batch cannot fit in the chosen slot. */
  slotBatchError?: (actions: Action[]) => string | null
  /** Default name for the paired Transaction (start + end) workflow. */
  defaultTransactionName?: string
  /** Returns a user-facing message if a transaction name cannot start at the chosen place. */
  transactionNameError?: (name: string) => string | null
  /** Errors raised by the parent insertion callbacks (or pending Source edits). */
  externalError?: string
  onClearExternalError?: () => void
  onPlan: (phase: 'init' | 'action' | 'teardown', position: InsertPosition) => void
  /** Called when stale props auto-reconcile back to 'end' without clearing parent errors. */
  onReconcilePlan?: (phase: 'init' | 'action' | 'teardown', position: InsertPosition) => void
  onInsert: (action: Action) => void
  /** Several linked steps, with where the user's own steps go. */
  onInsertMany: (actions: Action[], label: string, spot?: TemplateSpot) => void
  onClose: () => void
  /** VuGen users look for lr_think_time here; this takes them to where it is set. */
  onOpenThinkTime?: () => void
  /** Suppresses opener focus restoration when the parent hands focus to the inserted step. */
  shouldRestoreFocus?: () => boolean
  library: ReactNode
  sharedData?: InsertSharedData
}) {
  // What to add comes first, then its name, then where it goes.
  const id = useId()
  const dialogRef = useRef<HTMLDivElement | null>(null), firstRef = useRef<HTMLInputElement | null>(null), nameRef = useRef<HTMLInputElement | null>(null), txnNameRef = useRef<HTMLInputElement | null>(null), aliasRef = useRef<HTMLInputElement | null>(null), prefixRef = useRef<HTMLInputElement | null>(null)
  useModalDialog({ dialogRef, initialFocusRef: firstRef, onClose, shouldRestoreFocus })
  const { catalog: loadedCatalog, status: catalogStatus, retry: retryCatalog } = useDslActionCatalog()
  const catalog = useMemo(() => dslActionTypesForProtocol(protocol, loadedCatalog), [protocol, loadedCatalog])
  const variants = (sharedData && catalog.find(spec => spec.type === 'live_table')?.variants) || NO_VARIANTS
  const specs = useMemo<DslCatalogAction[]>(() => {
    const base: DslCatalogAction[] = catalog.length
      ? catalog
      : Array.from(new Set([seed.type, 'control_loop', 'control_if', 'control_switch', 'control_parallel']))
          .map(type => ({ type, protocols: type.startsWith('control_') ? ['*'] : [normalizeLegacyHttpProtocol(protocol)], summary: humanActionType(type), fields: [] }))
    return base.filter(spec => (!NOT_AUTHORABLE.has(spec.type) || spec.type === seed.type) && !(variants.length && spec.type === 'live_table'))
  }, [catalog, protocol, seed.type, variants.length])

  const initialEntry = useMemo(() => {
    if (specs.some(spec => spec.type === seed.type)) return seed.type
    return specs.find(spec => !spec.protocols.includes('*'))?.type || specs[0]?.type || seed.type
  }, [specs, seed.type])
  const initialSpec = specs.find(spec => spec.type === initialEntry) || null

  const [draft, setDraft] = useState<Action>(() => buildInitialActionDraft(initialEntry, seed, initialSpec))
  const [entry, setEntry] = useState(initialEntry)
  const [filter, setFilter] = useState('')
  const [error, setError] = useState('')
  // Shared data: the alias first used for table steps, else the first one a scenario supplies.
  const aliases = (sharedData?.usage || []).filter(usage => !usage.suppliedByScript || usage.operations.length > 0)
  const [alias, setAlias] = useState(() => (aliases.find(usage => usage.operations.length > 0) || aliases[0])?.alias || '')
  const [prefix, setPrefix] = useState('')
  const [transactionName, setTransactionName] = useState(() => defaultTransactionName || 'Transaction 1')
  const [edited, setEdited] = useState({ name: false, prefix: false, transactionName: false })

  useEffect(() => {
    if (!edited.transactionName && defaultTransactionName) setTransactionName(defaultTransactionName)
  }, [defaultTransactionName, edited.transactionName])

  // Keep entry and draft valid when the catalog finishes loading or changes.
  useEffect(() => {
    if (entry.startsWith(OPERATION) || entry.startsWith(TEMPLATE) || entry === WORKFLOW_TRANSACTION) return
    if (specs.length === 0 || specs.some(spec => spec.type === entry)) return
    const nextEntry = specs.find(spec => !spec.protocols.includes('*'))?.type || specs[0].type
    const nextSpec = specs.find(spec => spec.type === nextEntry) || null
    setEntry(nextEntry)
    setError('')
    setDraft(current => buildInitialActionDraft(nextEntry, seed, nextSpec, edited.name ? current.name : ''))
  }, [specs, entry, seed, edited.name])

  const trimmedFilter = filter.trim().toLowerCase()
  const matches = (text: string) => !trimmedFilter || text.toLowerCase().includes(trimmedFilter)
  const specHaystack = (spec: DslCatalogAction) => `${spec.type} ${humanActionType(spec.type)} ${spec.summary} ${(spec.aliases || []).join(' ')}`
  const matchedSpecs = specs.filter(spec => matches(specHaystack(spec)))
  const visibleSpecs = specs.filter(spec => spec.type === entry || matches(specHaystack(spec)))
  const selectedSpec = specs.find(spec => spec.type === draft.type)
  const variant = entry.startsWith(OPERATION) ? variants.find(candidate => candidate.value === entry.slice(OPERATION.length)) : undefined
  const template = entry.startsWith(TEMPLATE) ? LINKED_TEMPLATES.find(candidate => candidate.key === entry.slice(TEMPLATE.length)) : undefined
  const isTransactionWorkflow = entry === WORKFLOW_TRANSACTION
  const shared = Boolean(variant || template)
  const context = useMemo(() => sharedData?.context(alias.trim()) || null, [sharedData, alias])
  // The template's steps, for its description and the button (named for any table until one is entered).
  const preview = useMemo(() => template && sharedData ? linkedTemplateActions(template.key, variants, sharedData.context(ALIAS.test(alias.trim()) ? alias.trim() : 'table')) : null, [template, variants, sharedData, alias])
  const previewNames = preview ? templateStepNames(preview.actions) : []
  const isControl = !shared && !isTransactionWorkflow && draft.type.startsWith('control_')
  const isProtocolScoped = !shared && !isTransactionWorkflow && (selectedSpec ? !selectedSpec.protocols.includes('*') : draft.type === seed.type)
  const targetInfo = catalog.length
    ? dslActionTargetInfo(selectedSpec ?? null)
    : {
        accepts: !isControl,
        required: !isControl && /^(GET|POST|PUT|PATCH|DELETE|HEAD|OPTIONS|request)$/i.test(draft.type),
        alternatives: [],
      }
  const showTarget = !shared && !isTransactionWorkflow && !isControl && targetInfo.accepts
  const needsTarget = showTarget && targetInfo.required
  const legacyAdvisory = dslLegacyProtocolAdvisory(protocol)
  const hasInside = insideSlots ? insideSlots.length > 0 : canInsertInside
  const activeInsideSlot = insideSlots?.find(slot => slot.value === insideSlot) || insideSlots?.[0]
  const effectivePosition: InsertPosition = !anchorLabel || (position === 'inside' && !hasInside) ? 'end' : position

  // Reconcile stale placement back to end once per stale state transition (safe even with inline onPlan).
  const lastReconciledRef = useRef('')
  useEffect(() => {
    if (position === effectivePosition) {
      lastReconciledRef.current = ''
      return
    }
    const key = `${phase}:${position}:${effectivePosition}`
    if (lastReconciledRef.current === key) return
    lastReconciledRef.current = key
    ;(onReconcilePlan || onPlan)(phase, effectivePosition)
  }, [position, effectivePosition, phase, onPlan, onReconcilePlan])

  const clearErrors = () => {
    setError('')
    onClearExternalError?.()
  }

  const sharedName = (next: DslCatalogVariant, nextAlias: string) => `${next.label}${nextAlias ? ` (${nextAlias})` : ''}`
  const changeType = (type: string) => {
    setEntry(type)
    clearErrors()
    if (type === WORKFLOW_TRANSACTION || type.startsWith(OPERATION) || type.startsWith(TEMPLATE)) {
      const next = type.startsWith(OPERATION) ? variants.find(candidate => candidate.value === type.slice(OPERATION.length)) : undefined
      if (next && !edited.name) setDraft(current => ({ ...current, name: sharedName(next, alias.trim()) }))
      if (next && !edited.prefix) setPrefix(suggestedResultPrefix(next.value, context?.taken || new Set()))
      return
    }
    const nextSpec = specs.find(spec => spec.type === type) || null
    setDraft(current => buildInitialActionDraft(type, seed, nextSpec, edited.name ? current.name : ''))
  }
  const changeAlias = (value: string) => {
    setAlias(value)
    clearErrors()
    if (variant && !edited.name) setDraft(current => ({ ...current, name: sharedName(variant, value.trim()) }))
  }

  const kind = entryKind(entry)
  const table = alias.trim()
  const usedOtherwise = kind ? (sharedData?.usage.find(usage => usage.alias === table)?.kinds || []).filter(other => other !== kind) : []
  const optionLabel = (label: string, needs?: LiveTableKind) => needs ? `${label} (needs a ${LIVE_TABLE_KIND_LABELS[needs]} table)` : label

  const primaryGroup = protocolGroupLabel(protocol)
  const topGroupOrder = [primaryGroup, ...(primaryGroup === 'HTTP requests' ? ['WebSocket actions'] : []), 'Flow control']
  const bottomGroupOrder = ['Session and utilities', 'Imported source markers (advanced)']

  const supportsTransactionWorkflow = specs.some(spec => spec.type === 'source_transaction' || isFlowControlType(spec.type))
  const matchesTransactionWorkflow = supportsTransactionWorkflow && matches(`Transaction (start + end) ${TRANSACTION_WORKFLOW_SUMMARY} timed span lr_start_transaction lr_end_transaction`)
  const showTransactionWorkflow = supportsTransactionWorkflow && (entry === WORKFLOW_TRANSACTION || matchesTransactionWorkflow)
  const matchedTemplates = LINKED_TEMPLATES.filter(item => matches(`${item.label} ${item.summary} shared data table`))
  const visibleTemplates = LINKED_TEMPLATES.filter(item => `${TEMPLATE}${item.key}` === entry || matches(`${item.label} ${item.summary} shared data table`))
  const sharedGroups = [...new Set(variants.map(item => item.group))]
  const matchedVariants = variants.filter(item => matches(`${item.label} ${item.group} ${item.value} shared data table`))
  const totalMatches = matchedSpecs.length + (matchesTransactionWorkflow ? 1 : 0) + (variants.length > 0 ? matchedTemplates.length + matchedVariants.length : 0)

  const firstMatchValue = (() => {
    for (const group of topGroupOrder) {
      const hit = matchedSpecs.find(spec => actionGroupForSpec(spec, protocol) === group)
      if (hit) return hit.type
      if (group === 'Flow control' && matchesTransactionWorkflow) return WORKFLOW_TRANSACTION
    }
    if (variants.length > 0 && matchedTemplates.length > 0) return `${TEMPLATE}${matchedTemplates[0].key}`
    for (const group of sharedGroups) {
      const hit = matchedVariants.find(item => item.group === group)
      if (hit) return `${OPERATION}${hit.value}`
    }
    for (const group of bottomGroupOrder) {
      const hit = matchedSpecs.find(spec => actionGroupForSpec(spec, protocol) === group)
      if (hit) return hit.type
    }
    return null
  })()

  const handleFilterKeyDown = (event: KeyboardEvent<HTMLInputElement>) => {
    if (event.key !== 'Enter') return
    event.preventDefault()
    if (firstMatchValue) changeType(firstMatchValue)
  }

  const submit = () => {
    clearErrors()
    if (isTransactionWorkflow) {
      const trimmedTxn = transactionName.trim()
      const nameIssue = transactionNameProblem(trimmedTxn)
      if (nameIssue) { setError(nameIssue); txnNameRef.current?.focus(); return }
      const [startMarker, endMarker] = buildTransactionMarkerPair(trimmedTxn)
      if (slotBatchError) {
        const batchProblem = slotBatchError([startMarker, endMarker])
        if (batchProblem) { setError(batchProblem); return }
      }
      if (slotActionError || slotError) {
        for (const step of [startMarker, endMarker]) {
          const problem = slotActionError ? slotActionError(step) : slotError?.(step.type)
          if (problem) { setError(problem); return }
        }
      }
      const conflict = transactionNameError?.(trimmedTxn)
      if (conflict) { setError(conflict); txnNameRef.current?.focus(); return }
      onInsertMany([startMarker, endMarker], `Transaction “${trimmedTxn}”`, { name: endMarker.name, position: 'before' })
      return
    }
    if (shared) {
      if (!ALIAS.test(table)) { setError('Enter the table alias: a letter or underscore, then letters, numbers, underscores or hyphens.'); aliasRef.current?.focus(); return }
      const wiring = sharedData!.context(table)
      if (template) {
        const made = linkedTemplateActions(template.key, variants, wiring)
        if (!made) { setError('This controller’s action catalog lacks a step this workflow needs.'); return }
        if (slotBatchError) {
          const batchProblem = slotBatchError(made.actions)
          if (batchProblem) { setError(batchProblem); return }
        }
        if (slotActionError || slotError) {
          for (const step of made.actions) {
            const problem = slotActionError ? slotActionError(step) : slotError?.(step.type)
            if (problem) { setError(problem); return }
          }
        }
        onInsertMany(made.actions, template.label, made.spot)
        return
      }
      const problem = slotActionError ? slotActionError({ name: '', type: 'live_table', target: '' }) : slotError?.('live_table')
      if (problem) { setError(problem); return }
      if (!draft.name.trim()) { setError('Give the action a name.'); nameRef.current?.focus(); return }
      const saveAs = prefix.trim()
      if (!RESULT_PREFIX.test(saveAs)) { setError('Name where the results are saved: a letter or underscore, then letters, numbers, underscores, dots or hyphens.'); prefixRef.current?.focus(); return }
      if (wiring.taken.has(saveAs)) { setError(`Another step or data source already uses the name ${saveAs}. Choose another.`); prefixRef.current?.focus(); return }
      onInsert(sharedDataAction(variant!, draft.name.trim(), wiring, saveAs))
      return
    }
    const problem = slotActionError ? slotActionError(draft) : slotError?.(draft.type)
    if (problem) { setError(problem); return }
    if (!draft.name.trim()) { setError('Give the action a name.'); nameRef.current?.focus(); return }
    if (needsTarget && !draft.target?.trim()) { setError('Enter a target before inserting this request.'); dialogRef.current?.querySelector<HTMLInputElement>('[name="target"]')?.focus(); return }
    onInsert({ ...draft, name: draft.name.trim() })
  }

  const displayedError = error || externalError || ''
  const placeSummary = effectivePosition === 'end'
    ? `Insert at the end of ${phase === 'action' ? 'Actions' : humanActionType(phase)}.`
    : effectivePosition === 'inside' && activeInsideSlot && (insideSlots?.length || 0) > 1
      ? `Insert inside ${anchorLabel} (${activeInsideSlot.label}).`
      : `Insert ${effectivePosition} ${anchorLabel}.`

  return createPortal(<DialogLayer><div className="modal-overlay"><div ref={dialogRef} role="dialog" aria-modal="true" aria-labelledby="author-insert-title" className="modal author-insert-dialog">
    <form onSubmit={event => { event.preventDefault(); submit() }}>
      <h3 id="author-insert-title">Insert action or block</h3>
      <p>Choose what to add and where it belongs. Cancel leaves the document unchanged.</p>
      {legacyAdvisory && <p className="author-insert-hint" role="note">{legacyAdvisory}</p>}
      <fieldset className="author-insert-group"><legend>Type</legend>
        {catalogStatus === 'loading' && <LoadingState what="action types" inline />}
        {catalogStatus === 'failed' && <p className="author-insert-hint" role="alert">Could not load the action catalog; showing basic options. <button type="button" className="link-button" onClick={retryCatalog}>Retry</button></p>}
        <label>Find action type<input ref={firstRef} type="search" autoComplete="off" value={filter} onChange={e => setFilter(e.target.value)} onKeyDown={handleFilterKeyDown} /></label>
        {trimmedFilter && <p className="author-insert-hint" role="status">{totalMatches === 0 ? 'No matching action types.' : `${totalMatches} matching action ${totalMatches === 1 ? 'type' : 'types'}. Press Enter to select the first match.`}</p>}
        <label>Action type<select aria-label="Action type" value={entry} onChange={e => changeType(e.target.value)}>
          {topGroupOrder.map(group => {
            const members = visibleSpecs.filter(spec => actionGroupForSpec(spec, protocol) === group)
            const includeTxn = group === 'Flow control' && showTransactionWorkflow
            return members.length || includeTxn ? <optgroup key={group} label={group}>{members.map(spec => <option key={spec.type} value={spec.type}>{humanActionType(spec.type)}</option>)}{includeTxn && <option value={WORKFLOW_TRANSACTION}>Transaction (start + end)</option>}</optgroup> : null
          })}
          {variants.length > 0 && visibleTemplates.length > 0 && <optgroup label="Shared data: workflows">{visibleTemplates.map(item => <option key={item.key} value={`${TEMPLATE}${item.key}`}>{optionLabel(item.label, entryKind(`${TEMPLATE}${item.key}`))}</option>)}</optgroup>}
          {sharedGroups.map(group => {
            const members = variants.filter(item => item.group === group && (`${OPERATION}${item.value}` === entry || matches(`${item.label} ${item.group} ${item.value} shared data table`)))
            return members.length ? <optgroup key={group} label={`Shared data: ${group.toLowerCase()}`}>{members.map(item => <option key={item.value} value={`${OPERATION}${item.value}`}>{optionLabel(item.label, item.table_kind as LiveTableKind | undefined)}</option>)}</optgroup> : null
          })}
          {bottomGroupOrder.map(group => {
            const members = visibleSpecs.filter(spec => actionGroupForSpec(spec, protocol) === group)
            return members.length ? <optgroup key={group} label={group}>{members.map(spec => <option key={spec.type} value={spec.type}>{humanActionType(spec.type)}</option>)}</optgroup> : null
          })}
        </select></label>
        {shared && <p className="author-insert-hint">Most scripts need no table steps: a live table link can read, remove or lease a row every iteration, and steps read it as <code>{'{{data.alias.column}}'}</code>. Add table steps to add rows, change a row you read, or lease work.</p>}
        {(isTransactionWorkflow ? TRANSACTION_WORKFLOW_SUMMARY : (variant?.summary || template?.summary || (!shared && selectedSpec?.summary))) && <p className="author-insert-hint">{isTransactionWorkflow ? TRANSACTION_WORKFLOW_SUMMARY : (variant?.summary || template?.summary || selectedSpec?.summary)}</p>}
        {!shared && !isTransactionWorkflow && selectedSpec?.execution_note && <p className="author-insert-hint" role="note">{selectedSpec.execution_note}</p>}
        {kind && <p className="author-insert-hint">Needs a {LIVE_TABLE_KIND_LABELS[kind]} table.{usedOtherwise.length ? ` Other steps here use ${table} as a ${LIVE_TABLE_KIND_LABELS[usedOtherwise[0]]} table.` : ''}</p>}
        <p className="author-insert-hint">Think time and pacing are not actions; they are set in Runtime settings › Think time and Run logic &amp; pacing.{onOpenThinkTime && <> <button type="button" className="link-button" onClick={onOpenThinkTime}>Open think time settings</button></>}</p>
      </fieldset>
      {isTransactionWorkflow ? <fieldset className="author-insert-group"><legend>Transaction</legend>
        <label>Transaction name<input ref={txnNameRef} name="transaction_name" value={transactionName} onChange={e => { clearErrors(); setEdited({ ...edited, transactionName: true }); setTransactionName(e.target.value) }} /></label>
        {!transactionNameProblem(transactionName) && <p className="author-insert-hint">Inserts 2 steps: Start {transactionName.trim()} transaction, End {transactionName.trim()} transaction. Your own steps go before “End {transactionName.trim()} transaction”.</p>}
      </fieldset> : shared ? <fieldset className="author-insert-group"><legend>{template ? 'Table' : 'Name and table'}</legend>
        {variant && <label>Action name<input ref={nameRef} value={draft.name} onChange={e => { clearErrors(); setEdited({ ...edited, name: true }); setDraft({ ...draft, name: e.target.value }) }} /></label>}
        <label>Table alias<input ref={aliasRef} name="alias" value={alias} list={aliases.length ? `${id}-aliases` : undefined} placeholder="orders" onChange={e => changeAlias(e.target.value)} /></label>
        {aliases.length > 0 && <datalist id={`${id}-aliases`}>{aliases.map(usage => <option key={usage.alias} value={usage.alias}>{usage.alias}</option>)}</datalist>}
        {variant && <label>Save results as<input ref={prefixRef} name="result_prefix" value={prefix} onChange={e => { clearErrors(); setEdited({ ...edited, prefix: true }); setPrefix(e.target.value) }} /></label>}
        {variant && RESULT_PREFIX.test(prefix.trim()) && <p className="author-insert-hint">Later steps read <code>{`{{var.${prefix.trim()}.values.column}}`}</code>, <code>{`{{var.${prefix.trim()}.record_id}}`}</code> and <code>{`{{var.${prefix.trim()}.status}}`}</code>.</p>}
        {preview && ALIAS.test(alias.trim()) && <p className="author-insert-hint">Inserts {previewNames.length === 1 ? 'one step' : `${previewNames.length} steps`}: {previewNames.join(', ')}.{preview.spot ? ` Your own steps go ${preview.spot.position} “${preview.spot.name}”.` : ''}</p>}
        <p className="author-insert-hint">The alias names a table the scenario binds; it is not a table itself. A scenario chooses the table for each alias.</p>
      </fieldset> : <fieldset className="author-insert-group"><legend>{showTarget ? 'Name and target' : 'Name'}</legend>
        <label>Action name<input ref={nameRef} value={draft.name} onChange={e => { clearErrors(); setEdited({ ...edited, name: true }); setDraft({ ...draft, name: e.target.value }) }} /></label>
        {showTarget && <label>Target{needsTarget ? ' (required)' : ' (optional)'}<input name="target" value={draft.target || ''} onChange={e => { clearErrors(); setDraft({ ...draft, target: e.target.value }) }} /></label>}
        {showTarget && !needsTarget && targetInfo.alternatives.length > 0 && <p className="author-insert-hint">Optional here; you can set {targetInfo.alternatives.join(' or ')} in the inspector instead.</p>}
        <p className="author-insert-hint">{isProtocolScoped ? 'Steps are measured under their action names.' : 'Block names appear in the outline and debugger.'}</p>
      </fieldset>}
      <fieldset className="author-insert-group"><legend>Place</legend>
        <div className="form-grid"><label>Phase<select aria-label="Phase" value={phase} onChange={e => { clearErrors(); onPlan(e.target.value as typeof phase, 'end') }}><option value="init">Init</option><option value="action">Actions</option><option value="teardown">Teardown</option></select></label>
        <label>Placement<select aria-label="Placement" value={effectivePosition} onChange={e => { clearErrors(); onPlan(phase, e.target.value as InsertPosition) }}><option value="end">End of phase</option>{anchorLabel && <><option value="before">Before selected action</option><option value="after">After selected action</option>{hasInside && <option value="inside">Inside selected block</option>}</>}</select></label></div>
        {effectivePosition === 'inside' && insideSlots && insideSlots.length > 1 && <label>Branch or slot<select aria-label="Branch or slot" value={activeInsideSlot?.value || ''} onChange={e => { clearErrors(); onInsideSlotChange?.(e.target.value) }}>{insideSlots.map(slot => <option key={slot.value} value={slot.value}>{slot.label}</option>)}</select></label>}
        <p role="status">{placeSummary}</p>
      </fieldset>
      {displayedError && <p role="alert">{displayedError}</p>}
      {library}
      <div className="author-edit-toolbar"><button className="btn btn-secondary" type="button" onClick={onClose}>Cancel</button><button className="btn btn-primary" type="submit">{isTransactionWorkflow ? 'Insert 2 steps' : previewNames.length > 1 ? `Insert ${previewNames.length} steps` : 'Insert action'}</button></div>
    </form>
  </div></div></DialogLayer>, document.body)
}
