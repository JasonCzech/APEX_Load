import { ActionParameterMenu } from './ScriptEditorActionEditor'
import { SCRIPT_CODE_LINE_WRAP_MAX_CHARS, shouldWrapScriptJsonLines, type ActionEditorSelectionState } from './scriptEditorJsonModel'
import { bodyLanguage, bodyTemplateReferences, dataColumnReferences, extractedBodyReferences, scriptBodyTemplateReferences } from './actionBodyModel'
import { useContext, useEffect, useId, useMemo, useRef, useState } from 'react'
import CodeMirror from '@uiw/react-codemirror'
import { ReferenceSearch, ReferenceWarnings } from './ReferenceField'
import { useReferenceFieldContext } from './referenceFieldContext'
import { json } from '@codemirror/lang-json'
import { xml } from '@codemirror/lang-xml'
import { autocompletion } from '@codemirror/autocomplete'
import { EditorView } from '@codemirror/view'
import { openSearchPanel } from '@codemirror/search'
import type { ScriptActionDefinition, ScriptDefinition, ScriptParameterDefinition } from '../types/scripts'
import type { ActionEditorParameterDraft } from './scriptEditorState'
import { apexCodeMirrorTheme } from './codeMirrorTheme'
import { sanitizeVarName } from './scriptEditorUtils'
import { BODY_ENCODING_OPTIONS, knownBodyEncoding } from './bodyEncodings'
import { CatalogFieldDraftContext } from './catalogFieldDrafts'
import { MultipartPartsEditor } from './MultipartPartsEditor'
import { AuraEnvelopeEditor } from './AuraEnvelopeEditor'
import { AuraEnvelopeDraftContext } from './AuraEnvelopeEditorDrafts'
import { hasAuraEnvelopeDrafts, isAuraEndpointTarget, isAuraFormRequest, parseAuraFormEnvelope } from './auraEnvelopeModel'
import { EditorTabFocusToggle } from './ScriptEditorTabFocus'
import { editorTabFocusHint, useEditorTabMovesFocus } from './ScriptEditorTabFocusPreference'
import { extractTemplateTokenAt, textareaSelectionHead } from './dslCursorContext'
import { actionContentTypeHeader, setActionContentTypeHeader } from './scriptActionHelpers'
import FieldHelpTip from './ux/FieldHelpTip'

function expectedContentTypeForSyntax(syntax: 'text' | 'json' | 'xml'): { mime: string; matches: (header: string) => boolean } | null {
  if (syntax === 'json') {
    return { mime: 'application/json', matches: header => header.toLowerCase().includes('json') }
  }
  if (syntax === 'xml') {
    return { mime: 'application/xml', matches: header => header.toLowerCase().includes('xml') }
  }
  return null
}

export function ActionBodyWorkspace({
  action,
  index,
  path,
  parameters,
  script,
  onUpdate,
  onSetContentType,
  onParameterize,
  onInspectReference,
  onTemplateTokenChange,
}: {
  action: ScriptActionDefinition
  index: number
  path: string
  parameters: ScriptParameterDefinition[]
  script?: ScriptDefinition
  onUpdate: (field: keyof ScriptActionDefinition, value: unknown) => void
  onSetContentType?: (mime: string) => void
  onParameterize: (draft: ActionEditorParameterDraft) => void
  onInspectReference?: (reference: string) => void
  onTemplateTokenChange?: (token: string | null) => void
}) {
  const viewRef = useRef<EditorView | null>(null)
  const keyboardHintId = useId()
  const [syntax, setSyntax] = useState(bodyLanguage(action))
  const [issue, setIssue] = useState('')
  const [selection, setSelection] = useState({ from: 0, to: 0 })
  const [menu, setMenu] = useState<ActionEditorSelectionState | null>(null)
  const [preview, setPreview] = useState(false)
  const [manualWrapForTarget, setManualWrapForTarget] = useState<{ key: string; enabled: boolean } | null>(null)
  const [tabMovesFocus, setTabMovesFocus] = useEditorTabMovesFocus()
  const auraCandidate = isAuraFormRequest(action)
  const auraEnvelope = useMemo(() => (auraCandidate ? parseAuraFormEnvelope(action.body) : null), [action.body, auraCandidate])
  const [bodyMode, setBodyMode] = useState<'aura' | 'raw'>('aura')
  const effectiveBodyMode: 'aura' | 'raw' = auraEnvelope && bodyMode === 'aura' ? 'aura' : 'raw'
  const rawCodeEditorActive = !action.body_multipart && effectiveBodyMode === 'raw'
  const fieldDraft = useContext(CatalogFieldDraftContext)
  const isReadOnly = Boolean(fieldDraft?.disabled || fieldDraft?.sourcePending)
  const currentContentType = actionContentTypeHeader(action)
  const auraEndpoint = isAuraEndpointTarget(action.target)
  const bodyTargetKey = `${path}:${index}`
  const localEchoRef = useRef<Record<string, unknown>>({})
  const prevSnapshotRef = useRef<unknown[]>([
    bodyTargetKey,
    auraEndpoint,
    action.body,
    action.body_encoding,
    action.body_multipart,
    action.body_file,
    currentContentType,
  ])
  useEffect(() => {
    const prev = prevSnapshotRef.current
    const echo = localEchoRef.current
    const current: unknown[] = [
      bodyTargetKey,
      auraEndpoint,
      action.body,
      action.body_encoding,
      action.body_multipart,
      action.body_file,
      currentContentType,
    ]
    prevSnapshotRef.current = current
    const echoKeys = [null, null, 'body', 'body_encoding', 'body_multipart', 'body_file', 'contentType'] as const
    let externalChange = false
    for (let i = 0; i < current.length; i++) {
      if (Object.is(prev[i], current[i])) continue
      const echoKey = echoKeys[i]
      if (echoKey && Object.prototype.hasOwnProperty.call(echo, echoKey) && Object.is(echo[echoKey], current[i])) {
        delete echo[echoKey]
      } else {
        externalChange = true
      }
    }
    if (!externalChange) return
    localEchoRef.current = {}
    setSyntax(bodyLanguage(action))
    setBodyMode('aura')
    setIssue('')
    setPreview(false)
    setPicking(false)
    setMenu(null)
    setManualWrapForTarget(null)
  }, [action, auraEndpoint, bodyTargetKey, currentContentType])
  useEffect(() => {
    if (!rawCodeEditorActive) {
      onTemplateTokenChange?.(null)
    }
  }, [onTemplateTokenChange, rawCodeEditorActive])
  const emitUpdate = (field: keyof ScriptActionDefinition, value: unknown) => {
    if (isReadOnly) return false
    if (!Object.is(action[field], value)) {
      localEchoRef.current[field] = value
    }
    onUpdate(field, value)
    return true
  }
  const clearNonBodyTemplateFocus = (target: EventTarget | null) => {
    if (!onTemplateTokenChange || !(target instanceof Element)) return
    if (target.matches('input, select, textarea') && !target.closest('[data-dsl-field="body"]')) {
      onTemplateTokenChange(null)
    }
  }
  // Aura edits typed but not applied index the sub-actions of this body: a raw
  // edit leaves them no longer applying, so raw mode says so before one.
  const auraDraftOwner = useContext(AuraEnvelopeDraftContext)
  const pendingAuraDrafts = Boolean(auraDraftOwner && !auraDraftOwner.stale && hasAuraEnvelopeDrafts(auraDraftOwner.drafts))
  useEffect(() => {
    if (!menu) return
    const dismiss = (event: MouseEvent) => { if (!(event.target instanceof Element) || !event.target.closest('.action-parameter-menu')) setMenu(null) }
    const escape = (event: KeyboardEvent) => { if (event.key === 'Escape') setMenu(null) }
    document.addEventListener('mousedown', dismiss)
    document.addEventListener('keydown', escape)
    return () => { document.removeEventListener('mousedown', dismiss); document.removeEventListener('keydown', escape) }
  }, [menu])
  const references = bodyTemplateReferences(action.body || '')
  const { scope, linkedColumns } = useReferenceFieldContext()
  const [picking, setPicking] = useState(false)
  useEffect(() => {
    if (!isReadOnly) return
    setPicking(false)
    setMenu(null)
  }, [isReadOnly])
  // What exists before this step, when the editor knows the step; else every name the script uses.
  const completions = useMemo(() => (scope
    ? scope.items.map(item => ({ label: item.expression, detail: item.mayBeUnset ? 'may be unset here' : undefined, info: item.detail, type: 'variable', apply: `${item.expression}}}` }))
    : Array.from(new Set([
      ...parameters.map(p => `param.${p.name}`),
      ...dataColumnReferences(script?.data_sources, linkedColumns),
      ...extractedBodyReferences(script ? [...(script.init || []), ...script.actions, ...(script.teardown || [])] : [action]),
      ...scriptBodyTemplateReferences(script, action),
      ...['fn.uuid()', 'fn.timestamp.iso8601()', 'fake.email()'],
    ])).map(label => ({ label, type: 'variable', apply: `${label}}}` }))), [action, linkedColumns, parameters, scope, script])
  const emitBodyTemplateAt = (
    docLength: number,
    sliceRange: (start: number, end: number) => string,
    pos: number,
  ) => {
    if (!onTemplateTokenChange) return
    const winStart = Math.max(0, pos - 96)
    const winEnd = Math.min(docLength, pos + 96)
    onTemplateTokenChange(extractTemplateTokenAt(sliceRange(winStart, winEnd), pos - winStart, false))
  }
  const syncTextareaBodyTemplateToken = (event: { target: EventTarget | null }) => {
    if (!(event.target instanceof HTMLTextAreaElement)) return
    const val = event.target.value
    emitBodyTemplateAt(val.length, (start, end) => val.slice(start, end), textareaSelectionHead(event.target))
  }
  const insertReference = (expression: string) => {
    setPicking(false)
    if (isReadOnly) return
    const view = viewRef.current
    const text = `{{${expression}}}`
    if (!view) { emitUpdate('body', `${action.body || ''}${text}`); return }
    const { from, to } = view.state.selection.main
    view.dispatch({ changes: { from, to, insert: text }, selection: { anchor: from + text.length } })
    view.focus()
  }
  const bodyLength = (action.body || '').length
  const autoWrapAllowed = shouldWrapScriptJsonLines(bodyLength)
  const manualWrapEnabled = manualWrapForTarget?.key === bodyTargetKey ? manualWrapForTarget.enabled : false
  const lineWrappingEnabled = autoWrapAllowed || manualWrapEnabled
  const extensions = useMemo(() => [
    apexCodeMirrorTheme,
    EditorView.contentAttributes.of({ 'aria-label': 'Request body', 'aria-describedby': keyboardHintId }),
    ...(isReadOnly ? [EditorView.editable.of(false)] : []),
    ...(lineWrappingEnabled ? [EditorView.lineWrapping] : []),
    ...(syntax === 'json' ? [json()] : syntax === 'xml' ? [xml()] : []),
    autocompletion({ override: [context => {
      const match = context.matchBefore(/{{[\w.():]*/)
      return match ? { from: match.from + 2, options: completions } : null
    }] }),
  ], [completions, isReadOnly, keyboardHintId, lineWrappingEnabled, syntax])
  const validate = () => {
    try {
      if (syntax === 'json') JSON.parse(action.body || '')
      if (syntax === 'xml') {
        const parsed = new DOMParser().parseFromString(action.body || '', 'application/xml')
        if (parsed.querySelector('parsererror')) throw new Error(parsed.querySelector('parsererror')!.textContent || 'Invalid XML')
      }
      setIssue(syntax === 'text' ? 'Plain text has no syntax constraints.' : 'Syntax is valid. Runtime template values are checked during execution.')
      return true
    } catch (error) { setIssue(error instanceof Error ? error.message : 'Invalid body syntax'); return false }
  }
  const format = () => {
    if (isReadOnly) return
    if (!validate()) return
    if (syntax === 'json') emitUpdate('body', JSON.stringify(JSON.parse(action.body || ''), null, 2))
    // XML whitespace can affect payload semantics. Serialize explicitly without inventing indentation.
    if (syntax === 'xml') emitUpdate('body', new XMLSerializer().serializeToString(new DOMParser().parseFromString(action.body || '', 'application/xml')))
  }
  const parameterize = (requestedExistingName?: string | null) => {
    if (isReadOnly) return
    const range = menu ? { from: menu.start, to: menu.end } : viewRef.current?.state.selection.main || selection
    const selectedText = (action.body || '').slice(range.from, range.to)
    if (!selectedText.trim()) return
    const existingName = requestedExistingName || /^{{\s*param\.([\w]+)\s*}}$/.exec(selectedText)?.[1] || null
    setMenu(null)
    onParameterize({ source: 'action', actionIndex: index, start: range.from, end: range.to, selectedText, existingName, requestedName: existingName || sanitizeVarName(selectedText), seedValue: selectedText })
  }
  const applyContentType = (mime: string) => {
    if (isReadOnly) return
    if (currentContentType !== mime) {
      localEchoRef.current.contentType = mime
    }
    if (onSetContentType) {
      onSetContentType(mime)
      return
    }
    const updated = setActionContentTypeHeader(action, mime)
    if (updated.header_list !== action.header_list) onUpdate('header_list', updated.header_list)
    onUpdate('headers', updated.headers)
  }

  const expectedContentType = effectiveBodyMode === 'raw' && !action.body_encoding
    ? expectedContentTypeForSyntax(syntax)
    : null
  const contentTypeNeedsSync = Boolean(
    expectedContentType && (!currentContentType || !expectedContentType.matches(currentContentType)),
  )
  const keyboardHintText = `Editor language changes highlighting only. Formatting is explicit and can change whitespace. Content-Type remains in request headers. ${editorTabFocusHint(tabMovesFocus, 'editor')}`

  const fileSources = (script?.data_sources || []).filter(source => source.type === 'file').map(source => source.name)
  if (action.body_multipart) {
    // A multipart body needs at least one field; removing the last one goes
    // back to a plain body.
    return (
      <section className="sub-section author-body-document" aria-label="Request body editor" data-dsl-field="body_multipart" onFocusCapture={event => clearNonBodyTemplateFocus(event.target)}>
        <div className="sub-header author-body-header">
          <h4>Request body (multipart form)</h4>
          <button className="btn btn-sm btn-secondary" type="button" data-dsl-field="body" disabled={isReadOnly} onClick={() => emitUpdate('body_multipart', undefined)}>Use a plain body instead</button>
        </div>
        <fieldset disabled={isReadOnly} className="author-body-fieldset">
          <MultipartPartsEditor parts={action.body_multipart.parts || []} fileSources={fileSources} onChange={parts => emitUpdate('body_multipart', parts.length > 0 ? { ...action.body_multipart, parts } : undefined)} />
        </fieldset>
      </section>
    )
  }

  const knownEncoding = knownBodyEncoding(action.body_encoding)

  return (
    <section className="sub-section author-body-document" aria-label="Request body editor" onFocusCapture={event => clearNonBodyTemplateFocus(event.target)}>
      <div className="sub-header author-body-header">
        <div className="author-body-header-title">
          <h4>Request body</h4>
          <FieldHelpTip label="About request body editor" title="Request body">
            <p>{keyboardHintText}</p>
            {knownEncoding?.note && <p>{knownEncoding.note}</p>}
          </FieldHelpTip>
          <span id={keyboardHintId} data-testid="request-body-keyboard-hint" className="sr-only">{keyboardHintText}</span>
          {currentContentType && (
            <span className={`ux-type-chip${contentTypeNeedsSync ? ' ux-type-chip--changed' : ''}`} title={`Content-Type header: ${currentContentType}`}>
              {currentContentType.split(';')[0].trim()}
            </span>
          )}
          {contentTypeNeedsSync && expectedContentType && (
            <button
              type="button"
              className="btn btn-sm btn-ghost author-body-ctype-btn"
              disabled={isReadOnly}
              onClick={() => applyContentType(expectedContentType.mime)}
            >
              Set Content-Type: {expectedContentType.mime}
            </button>
          )}
        </div>
        <div className="author-body-header-actions">
          {!action.body && !action.body_file && (
            <button
              className="btn btn-sm btn-secondary"
              type="button"
              data-dsl-field="body_multipart"
              disabled={isReadOnly}
              onClick={() => {
                if (isReadOnly) return
                onTemplateTokenChange?.(null)
                emitUpdate('body_encoding', undefined)
                emitUpdate('body_multipart', { parts: [{ name: 'field_1', value: '' }] })
              }}
            >
              Use multipart form fields
            </button>
          )}
        </div>
      </div>

      {auraCandidate && (
        <div className="aura-envelope-mode-bar" role="group" aria-label="Aura body view">
          <div className="aura-envelope-mode-tabs">
            <button
              className={`btn btn-sm ${effectiveBodyMode === 'aura' ? 'btn-primary' : 'btn-secondary'}`}
              type="button"
              aria-pressed={effectiveBodyMode === 'aura'}
              disabled={!auraEnvelope}
              title={!auraEnvelope ? 'This /aura body contains duplicate or non-JSON form fields and opens in Raw form body.' : undefined}
              onClick={() => { onTemplateTokenChange?.(null); setBodyMode('aura') }}
            >
              Aura envelope
            </button>
            <button
              className={`btn btn-sm ${effectiveBodyMode === 'raw' ? 'btn-primary' : 'btn-secondary'}`}
              type="button"
              aria-pressed={effectiveBodyMode === 'raw'}
              onClick={() => setBodyMode('raw')}
            >
              Raw form body
            </button>
          </div>
          <span className="aura-envelope-mode-summary">
            {auraEnvelope
              ? `${auraEnvelope.actions.length} decoded ${auraEnvelope.actions.length === 1 ? 'action' : 'actions'} · template tokens preserved`
              : 'Non-JSON or duplicate form keys detected; editing raw form body.'}
          </span>
        </div>
      )}

      {action.body_file && (
        <div className="author-body-file-notice" role="status">
          <span>
            Body file reference: <code>{action.body_file}</code>
          </span>
          <button
            type="button"
            className="btn btn-sm btn-ghost"
            disabled={isReadOnly}
            onClick={() => emitUpdate('body_file', undefined)}
          >
            Clear file reference
          </button>
        </div>
      )}

      {effectiveBodyMode === 'aura' && auraEnvelope ? (
        <fieldset disabled={isReadOnly} className="author-body-fieldset">
          <AuraEnvelopeEditor
            envelope={auraEnvelope}
            onChangeBody={value => {
              if (emitUpdate('body', value)) setIssue('')
            }}
          />
        </fieldset>
      ) : (
        <>
          {auraCandidate && pendingAuraDrafts && (
            <p className="aura-envelope-error" role="status">
              This step has Aura envelope edits that are not applied. Apply them in Aura envelope first: editing the raw form body leaves them no longer applying, and they would have to be discarded.
            </p>
          )}
          <div className="author-body-toolbar">
            <label className="author-body-inline-control" data-dsl-field="body_encoding">
              <span>Encoding</span>
              <select
                className="compact-fit-select"
                aria-label="Wire encoding"
                disabled={isReadOnly}
                value={knownEncoding?.value ?? action.body_encoding ?? ''}
                onChange={event => {
                  if (emitUpdate('body_encoding', event.target.value || undefined) && event.target.value) setSyntax('text')
                }}
              >
                {BODY_ENCODING_OPTIONS.map(option => (
                  <option key={option.value} value={option.value}>{option.value ? option.label : 'Text (as authored)'}</option>
                ))}
                {action.body_encoding && !knownEncoding && (
                  <option value={action.body_encoding}>Preserved: {action.body_encoding}</option>
                )}
              </select>
            </label>
            <label className="author-body-inline-control">
              <span>Language</span>
              <select
                className="compact-fit-select"
                aria-label="Editor language"
                value={syntax}
                onChange={e => {
                  onTemplateTokenChange?.(null)
                  setSyntax(e.target.value as typeof syntax)
                  setIssue('')
                }}
              >
                <option value="text">Plain text</option>
                <option value="json">JSON</option>
                <option value="xml">XML</option>
              </select>
            </label>
            <button className="btn btn-sm btn-secondary" type="button" onClick={() => viewRef.current && openSearchPanel(viewRef.current)}>Find</button>
            <button className="btn btn-sm btn-secondary" type="button" onClick={validate}>Check syntax</button>
            <button className="btn btn-sm btn-secondary" type="button" onClick={format} disabled={isReadOnly || syntax === 'text'}>Format body</button>
            <button className="btn btn-sm btn-secondary" type="button" onClick={() => parameterize()} disabled={isReadOnly || selection.from === selection.to}>Parameterize selection</button>
            {scope && (
              <span className="author-body-reference">
                <button className="btn btn-sm btn-secondary" type="button" disabled={isReadOnly} aria-haspopup="listbox" aria-expanded={picking && !isReadOnly} onClick={() => { if (!isReadOnly) setPicking(open => !open) }}>Insert reference</button>
                {picking && !isReadOnly && <ReferenceSearch label="the request body" onPick={insertReference} onClose={() => { setPicking(false); viewRef.current?.focus() }} />}
              </span>
            )}
            <EditorTabFocusToggle tabMovesFocus={tabMovesFocus} onChange={setTabMovesFocus} />
          </div>
          {action.body_encoding && !knownEncoding && (
            <p className="sequence-summary-note" role="alert">
              The runtime does not decode wire encoding “{action.body_encoding}” and sends the body text as authored. Select an explicit representation to remove ambiguity.
            </p>
          )}
          {!autoWrapAllowed && (
            <div className="author-body-wrap-notice" role="status">
              <span>
                Large request body ({Math.ceil(bodyLength / 1000)} KB &gt; {Math.round(SCRIPT_CODE_LINE_WRAP_MAX_CHARS / 1000)} KB threshold): line wrapping is paused for editor responsiveness.
              </span>
              <button
                type="button"
                className="btn btn-sm btn-secondary"
                aria-pressed={manualWrapEnabled}
                onClick={() => setManualWrapForTarget({ key: bodyTargetKey, enabled: !manualWrapEnabled })}
              >
                {manualWrapEnabled ? 'Disable line wrapping' : 'Wrap lines anyway'}
              </button>
            </div>
          )}
          <div
            data-dsl-field="body"
            onClickCapture={syncTextareaBodyTemplateToken}
            onInputCapture={syncTextareaBodyTemplateToken}
            onKeyUpCapture={syncTextareaBodyTemplateToken}
            onSelectCapture={syncTextareaBodyTemplateToken}
            onContextMenu={event => {
              if (isReadOnly) return
              const range = viewRef.current?.state.selection.main
              const selectedText = range ? (action.body || '').slice(range.from, range.to) : ''
              if (!range || !selectedText.trim()) return
              event.preventDefault()
              setMenu({ start: range.from, end: range.to, selectedText, x: event.clientX, y: event.clientY, existingName: /^{{\s*param\.([\w]+)\s*}}$/.exec(selectedText)?.[1] || null })
            }}
          >
            <CodeMirror
              theme="none"
              aria-label="Request body"
              value={action.body || ''}
              extensions={extensions}
              indentWithTab={!tabMovesFocus}
              onCreateEditor={view => { viewRef.current = view }}
              onUpdate={update => {
                const { from, to, head } = update.state.selection.main
                if (update.selectionSet) {
                  setSelection({ from, to })
                }
                if (update.selectionSet || update.docChanged || (update.focusChanged && update.view.hasFocus)) {
                  emitBodyTemplateAt(update.state.doc.length, (start, end) => update.state.sliceDoc(start, end), head)
                }
              }}
              onChange={value => {
                if (emitUpdate('body', value)) setIssue('')
              }}
              basicSetup={{ lineNumbers: true, foldGutter: true, highlightActiveLine: true }}
            />
          </div>
          <ActionParameterMenu selectionState={menu} onOpenParameterEditor={parameterize} />
        </>
      )}

      <ReferenceWarnings value={action.body || ''} disabled={isReadOnly} onReplace={(from, to, text) => { const body = action.body || ''; emitUpdate('body', `${body.slice(0, from)}${text}${body.slice(to)}`) }} />
      {issue && <p className="author-body-issue" role="status">{issue}</p>}

      {references.length > 0 && (
        <div className="author-body-footer">
          <details className="author-body-refs">
            <summary>Template references ({references.length})</summary>
            <div className="author-body-refs-list">
              {references.map(ref => (
                <button className="btn btn-sm btn-secondary" type="button" key={ref} onClick={() => onInspectReference?.(ref)} disabled={!onInspectReference}>
                  {`{{${ref}}}`}
                </button>
              ))}
            </div>
          </details>
          <FieldHelpTip label="About template references" title="Template references">
            <p>Type {'{{'} to complete references found in this script, parameters, and built-in functions. Environment and extracted variables are resolved at runtime.</p>
          </FieldHelpTip>
          <button className="btn btn-sm btn-secondary" type="button" aria-expanded={preview} onClick={() => setPreview(value => !value)}>
            Masked template preview
          </button>
        </div>
      )}
      {preview && references.length > 0 && (
        <div className="author-body-masked-preview" role="region" aria-label="Masked template preview">
          <small>Reference values are masked; runtime iteration values are not executed here.</small>
          <pre>{(action.body || '').replace(/{{\s*([^}]+?)\s*}}/g, (_, ref: string) => `[${ref.startsWith('secret.') ? 'secret masked' : `${ref}: runtime value`}]`)}</pre>
        </div>
      )}
    </section>
  )
}
