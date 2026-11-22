import { ActionParameterMenu } from './ScriptEditorActionEditor'
import { SCRIPT_CODE_LINE_WRAP_MAX_CHARS, shouldWrapScriptJsonLines, type ActionEditorSelectionState } from './scriptEditorJsonModel'
import { bodyLanguage, bodyTemplateReferences, dataColumnReferences, extractedBodyReferences, scriptBodyTemplateReferences } from './actionBodyModel'
import { useContext, useEffect, useMemo, useRef, useState } from 'react'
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
import { MultipartPartsEditor } from './MultipartPartsEditor'
import { AuraEnvelopeEditor } from './AuraEnvelopeEditor'
import { AuraEnvelopeDraftContext } from './AuraEnvelopeEditorDrafts'
import { hasAuraEnvelopeDrafts, isAuraFormRequest, parseAuraFormEnvelope } from './auraEnvelopeModel'
import { EditorTabFocusToggle } from './ScriptEditorTabFocus'
import { editorTabFocusHint, useEditorTabMovesFocus } from './ScriptEditorTabFocusPreference'
import { extractTemplateTokenAt, textareaSelectionHead } from './dslCursorContext'

export function ActionBodyWorkspace({ action, index, path, parameters, script, onUpdate, onParameterize, onInspectReference, onTemplateTokenChange }: {
  action: ScriptActionDefinition; index: number; path: string; parameters: ScriptParameterDefinition[]; script?: ScriptDefinition
  onUpdate: (field: keyof ScriptActionDefinition, value: unknown) => void
  onParameterize: (draft: ActionEditorParameterDraft) => void
  onInspectReference?: (reference: string) => void
  onTemplateTokenChange?: (token: string | null) => void
}) {
  const viewRef = useRef<EditorView | null>(null)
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
  useEffect(() => {
    if (!rawCodeEditorActive) {
      onTemplateTokenChange?.(null)
    }
  }, [onTemplateTokenChange, rawCodeEditorActive])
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
    const view = viewRef.current
    const text = `{{${expression}}}`
    if (!view) { onUpdate('body', `${action.body || ''}${text}`); return }
    const { from, to } = view.state.selection.main
    view.dispatch({ changes: { from, to, insert: text }, selection: { anchor: from + text.length } })
    view.focus()
  }
  const bodyTargetKey = `${path}:${index}`
  const bodyLength = (action.body || '').length
  const autoWrapAllowed = shouldWrapScriptJsonLines(bodyLength)
  const manualWrapEnabled = manualWrapForTarget?.key === bodyTargetKey ? manualWrapForTarget.enabled : false
  const lineWrappingEnabled = autoWrapAllowed || manualWrapEnabled
  const extensions = useMemo(() => [
    apexCodeMirrorTheme,
    EditorView.contentAttributes.of({ 'aria-label': 'Request body', 'aria-describedby': 'request-body-keyboard-hint' }),
    ...(lineWrappingEnabled ? [EditorView.lineWrapping] : []),
    ...(syntax === 'json' ? [json()] : syntax === 'xml' ? [xml()] : []),
    autocompletion({ override: [context => {
      const match = context.matchBefore(/{{[\w.():]*/)
      return match ? { from: match.from + 2, options: completions } : null
    }] }),
  ], [completions, lineWrappingEnabled, syntax])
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
    if (!validate()) return
    if (syntax === 'json') onUpdate('body', JSON.stringify(JSON.parse(action.body || ''), null, 2))
    // XML whitespace can affect payload semantics. Serialize explicitly without inventing indentation.
    if (syntax === 'xml') onUpdate('body', new XMLSerializer().serializeToString(new DOMParser().parseFromString(action.body || '', 'application/xml')))
  }
  const parameterize = (requestedExistingName?: string | null) => {
    const range = menu ? { from: menu.start, to: menu.end } : viewRef.current?.state.selection.main || selection
    const selectedText = (action.body || '').slice(range.from, range.to)
    if (!selectedText.trim()) return
    const existingName = requestedExistingName || /^{{\s*param\.([\w]+)\s*}}$/.exec(selectedText)?.[1] || null
    setMenu(null)
    onParameterize({ source: 'action', actionIndex: index, start: range.from, end: range.to, selectedText, existingName, requestedName: existingName || sanitizeVarName(selectedText), seedValue: selectedText })
  }
  const fileSources = (script?.data_sources || []).filter(source => source.type === 'file').map(source => source.name)
  if (action.body_multipart) {
    // A multipart body needs at least one field; removing the last one goes
    // back to a plain body.
    return <section className="center-document author-body-document" aria-label="Request body editor" data-dsl-field="body_multipart" onFocusCapture={event => clearNonBodyTemplateFocus(event.target)}><h3>{action.name} · Request body (multipart form)</h3><p>{path} · Changes are included in Save script.</p>
      <MultipartPartsEditor parts={action.body_multipart.parts || []} fileSources={fileSources} onChange={parts => onUpdate('body_multipart', parts.length > 0 ? { ...action.body_multipart, parts } : undefined)} />
      <p><button className="btn btn-sm btn-secondary" type="button" data-dsl-field="body" onClick={() => onUpdate('body_multipart', undefined)}>Use a plain body instead</button></p>
    </section>
  }
  return <section className="center-document author-body-document" aria-label="Request body editor" onFocusCapture={event => clearNonBodyTemplateFocus(event.target)}><h3>{action.name} · Request body</h3><p>{path} · Changes are included in Save script.</p>
    {!action.body && !action.body_file && <p><button className="btn btn-sm btn-secondary" type="button" data-dsl-field="body_multipart" onClick={() => { onTemplateTokenChange?.(null); onUpdate('body_encoding', undefined); onUpdate('body_multipart', { parts: [{ name: 'field_1', value: '' }] }) }}>Use multipart form fields</button></p>}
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
    {effectiveBodyMode === 'aura' && auraEnvelope ? (
      <AuraEnvelopeEditor
        envelope={auraEnvelope}
        onChangeBody={value => {
          onUpdate('body', value)
          setIssue('')
        }}
      />
    ) : (
      <>
        {auraCandidate && pendingAuraDrafts && <p className="aura-envelope-error" role="status">
          This step has Aura envelope edits that are not applied. Apply them in Aura envelope first: editing the raw form body leaves them no longer applying, and they would have to be discarded.
        </p>}
        <div className="author-body-toolbar">
          <label data-dsl-field="body_encoding">Wire encoding<select aria-label="Wire encoding" value={knownBodyEncoding(action.body_encoding)?.value ?? action.body_encoding ?? ''} onChange={event => { onUpdate('body_encoding', event.target.value || undefined); if (event.target.value) setSyntax('text') }}>{BODY_ENCODING_OPTIONS.map(option => <option key={option.value} value={option.value}>{option.value ? option.label : 'Text (as authored)'}</option>)}{action.body_encoding && !knownBodyEncoding(action.body_encoding) && <option value={action.body_encoding}>Preserved: {action.body_encoding}</option>}</select></label>
          <label>Editor language<select aria-label="Editor language" value={syntax} onChange={e => { onTemplateTokenChange?.(null); setSyntax(e.target.value as typeof syntax); setIssue('') }}><option value="text">Plain text</option><option value="json">JSON</option><option value="xml">XML</option></select></label>
          <button className="btn btn-sm btn-secondary" type="button" onClick={() => viewRef.current && openSearchPanel(viewRef.current)}>Find</button>
          <button className="btn btn-sm btn-secondary" type="button" onClick={validate}>Check syntax</button>
          <button className="btn btn-sm btn-secondary" type="button" onClick={format} disabled={syntax === 'text'}>Format body</button>
          <button className="btn btn-sm btn-secondary" type="button" onClick={() => parameterize()} disabled={selection.from === selection.to}>Parameterize selection</button>
          {scope && <span className="author-body-reference">
            <button className="btn btn-sm btn-secondary" type="button" aria-haspopup="listbox" aria-expanded={picking} onClick={() => setPicking(open => !open)}>Insert reference</button>
            {picking && <ReferenceSearch label="the request body" onPick={insertReference} onClose={() => { setPicking(false); viewRef.current?.focus() }} />}
          </span>}
          <EditorTabFocusToggle tabMovesFocus={tabMovesFocus} onChange={setTabMovesFocus} />
        </div>
        <p id="request-body-keyboard-hint">Editor language changes highlighting only. Formatting is explicit and can change whitespace. Content-Type remains in request headers. {editorTabFocusHint(tabMovesFocus, 'editor')}</p>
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
        <div data-dsl-field="body" onClickCapture={syncTextareaBodyTemplateToken} onInputCapture={syncTextareaBodyTemplateToken} onKeyUpCapture={syncTextareaBodyTemplateToken} onSelectCapture={syncTextareaBodyTemplateToken} onContextMenu={event => {
          const range = viewRef.current?.state.selection.main
          const selectedText = range ? (action.body || '').slice(range.from, range.to) : ''
          if (!range || !selectedText.trim()) return
          event.preventDefault()
          setMenu({ start: range.from, end: range.to, selectedText, x: event.clientX, y: event.clientY, existingName: /^{{\s*param\.([\w]+)\s*}}$/.exec(selectedText)?.[1] || null })
        }}><CodeMirror theme="none" aria-label="Request body" value={action.body || ''} extensions={extensions} indentWithTab={!tabMovesFocus} onCreateEditor={view => { viewRef.current = view }} onUpdate={update => {
          const { from, to, head } = update.state.selection.main
          if (update.selectionSet) {
            setSelection({ from, to })
          }
          if (update.selectionSet || update.docChanged || (update.focusChanged && update.view.hasFocus)) {
            emitBodyTemplateAt(update.state.doc.length, (start, end) => update.state.sliceDoc(start, end), head)
          }
        }} onChange={value => { onUpdate('body', value); setIssue('') }} basicSetup={{ lineNumbers: true, foldGutter: true, highlightActiveLine: true }} /></div>
        <ActionParameterMenu selectionState={menu} onOpenParameterEditor={parameterize} />
      </>
    )}
    <ReferenceWarnings value={action.body || ''} onReplace={(from, to, text) => { const body = action.body || ''; onUpdate('body', `${body.slice(0, from)}${text}${body.slice(to)}`) }} />
    {issue && <p role="status">{issue}</p>}
    <details><summary>Template references ({references.length})</summary>{references.map(ref => <button className="btn btn-sm btn-secondary" type="button" key={ref} onClick={() => onInspectReference?.(ref)} disabled={!onInspectReference}>{`{{${ref}}}`}</button>)}<p>Type {'{{'} to complete references found in this script, parameters, and built-in functions. Environment and extracted variables are resolved at runtime.</p></details>
    <button className="btn btn-sm btn-secondary" type="button" aria-expanded={preview} onClick={() => setPreview(value => !value)}>Masked template preview</button>
    {preview && <div role="region" aria-label="Masked template preview"><p>Reference values are masked. This preview does not execute the request or predict iteration values.</p><pre>{(action.body || '').replace(/{{\s*([^}]+?)\s*}}/g, (_, ref: string) => `[${ref.startsWith('secret.') ? 'secret masked' : `${ref}: runtime value`}]`)}</pre></div>}
  </section>
}
