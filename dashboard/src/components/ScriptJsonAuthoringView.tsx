import TabList from './ux/TabList'
import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type MouseEvent as ReactMouseEvent,
  type ReactNode,
} from 'react'
import CodeMirror from '@uiw/react-codemirror'
import { json } from '@codemirror/lang-json'
import { EditorSelection, StateEffect, type Extension } from '@codemirror/state'
import { EditorView } from '@codemirror/view'
import { openSearchPanel } from '@codemirror/search'

import { apexCodeMirrorTheme } from './codeMirrorTheme'
import { apexDslSemanticHighlighting } from './apexDslSemanticHighlighting'
import { ActionParameterMenu } from './ScriptEditorActionEditor'
import {
  scriptCodeCandidateMatchField,
  scriptCodeParameterMatchField,
  scriptCodeRangeField,
  scriptCodeResolvedValueField,
  setScriptCodeCandidateMatches,
  setScriptCodeParameterMatches,
  setScriptCodeRange,
  setScriptCodeResolvedValues,
  type ScriptCodeMatchRange,
} from './scriptCodeDecorations'
import type { LineRange } from './dslJsonPointers'
import {
  resolveDslCursorContextFallback,
  resolveDslCursorContextFromTree,
  textareaSelectionHead,
  type DslCursorContext,
} from './dslCursorContext'
import { buildParameterizeSelectionRequest } from './scriptEditorUtils'
import CodeLineWrapToggle from './CodeLineWrapToggle'
import { useCodeLineWrapPreference } from './codeLineWrapPreference'
import { EditorTabFocusToggle } from './ScriptEditorTabFocus'
import { editorTabFocusHint, useEditorTabMovesFocus } from './ScriptEditorTabFocusPreference'
import type { ScriptRepairSuggestion } from './scriptAuthoringAssist'
import type { ImportedParameterFileMapping } from './scriptEditorImportModel'
import type { ScriptPhaseActionRow } from './scriptEditorWorkbench'
import type { IssueDetail } from './IssueDetailsDialog'
import {
  shouldWrapScriptJsonLines,
  type ActionEditorSelectionState,
  type AuthorJsonScope,
  type JsonPaneSelectionRequest,
  type ScriptCodeLineJumpRequest,
  type ScriptJsonSidebarTab,
  type ScriptJsonStatus,
} from './scriptEditorJsonModel'

const sourceEditorBasicSetup = { lineNumbers: true, foldGutter: true, highlightActiveLine: true, highlightActiveLineGutter: true }

export interface ScriptCodePaneProps {
  value: string
  status: ScriptJsonStatus
  statusMessage: string
  activePath: string
  activeRange: LineRange | null
  activeParameterName?: string | null
  activeCandidateName?: string | null
  actionCount: number
  assistExtensions?: Extension[]
  className?: string
  title?: string
  ariaLabel?: string
  subtitle?: string
  allowDirectEdit?: boolean
  defaultEditEnabled?: boolean
  inactive?: boolean
  jumpToLineRequest?: ScriptCodeLineJumpRequest | null
  candidateMatchRanges?: ScriptCodeMatchRange[]
  parameterMatchRanges?: ScriptCodeMatchRange[]
  resolvedValues?: Record<string, string> | null
  onApply: () => void
  onChange: (value: string) => void
  onCopy: () => void
  onDownload: () => void
  onFormat: () => void
  onReset: () => void
  onRequestParameterize?: (selection: JsonPaneSelectionRequest) => void
  onCursorContextChange?: (context: DslCursorContext | null) => void
  cursorContextActive?: boolean
  cursorRootScope?: 'script' | 'action'
  /** Why the pane cannot be edited, shown on the Read-only pill. */
  readOnlyReason?: string
}

export function ScriptCodePane({
  value,
  status,
  statusMessage,
  activePath,
  activeRange,
  activeParameterName,
  activeCandidateName,
  actionCount,
  assistExtensions,
  className = '',
  title = 'Script JSON',
  ariaLabel = title,
  subtitle,
  allowDirectEdit = true,
  defaultEditEnabled = false,
  inactive = false,
  jumpToLineRequest,
  candidateMatchRanges = [],
  parameterMatchRanges = [],
  resolvedValues = null,
  onApply,
  onChange,
  onCopy,
  onDownload,
  onFormat,
  onReset,
  onRequestParameterize,
  onCursorContextChange,
  cursorContextActive,
  cursorRootScope = 'script',
  readOnlyReason,
}: ScriptCodePaneProps) {
  const viewRef = useRef<EditorView | null>(null)
  const onDocumentChangeRef = useRef(onChange)
  onDocumentChangeRef.current = onChange
  const onCursorContextChangeRef = useRef(onCursorContextChange)
  onCursorContextChangeRef.current = onCursorContextChange
  const inactiveRef = useRef(inactive)
  inactiveRef.current = inactive
  const lastCursorContextKeyRef = useRef<string | null>(null)
  const pendingCursorRafRef = useRef<number | null>(null)
  const cursorRootScopeRef = useRef(cursorRootScope)
  cursorRootScopeRef.current = cursorRootScope

  useEffect(() => {
    if (cursorContextActive === false) {
      lastCursorContextKeyRef.current = null
    }
  }, [cursorContextActive])

  useEffect(() => {
    lastCursorContextKeyRef.current = null
    return () => {
      if (pendingCursorRafRef.current != null) {
        cancelAnimationFrame(pendingCursorRafRef.current)
        pendingCursorRafRef.current = null
      }
    }
  }, [inactive, cursorRootScope])
  const handleDocumentChange = useCallback((nextValue: string) => onDocumentChangeRef.current(nextValue), [])
  const parameterNavigationRef = useRef<{ name?: string; editorReadyVersion: number }>({ editorReadyVersion: -1 })
  const [jsonEditEnabled, setJsonEditEnabled] = useState(() => Boolean(allowDirectEdit && defaultEditEnabled))
  const [editorReadyVersion, setEditorReadyVersion] = useState(0)
  const [wordWrapEnabled, setWordWrapEnabled] = useCodeLineWrapPreference()
  const [tabMovesFocus, setTabMovesFocus] = useEditorTabMovesFocus()
  const activeStartLine = activeRange?.startLine ?? null
  const activeEndLine = activeRange?.endLine ?? null
  const parameterMatchKey = useMemo(
    () => parameterMatchRanges.map(range => `${range.from}:${range.to}`).join('|'),
    [parameterMatchRanges],
  )
  const candidateMatchKey = useMemo(
    () => candidateMatchRanges.map(range => `${range.from}:${range.to}`).join('|'),
    [candidateMatchRanges],
  )
  const parameterStatus = activeParameterName
    ? `Parameter: ${activeParameterName} (${parameterMatchRanges.length} occurrence${parameterMatchRanges.length === 1 ? '' : 's'})${activePath ? ` · ${activePath}` : ''}`
    : ''
  const candidateStatus = activeCandidateName
    ? `Auto parameter: ${activeCandidateName} (${candidateMatchRanges.length} highlighted)`
    : ''

  useEffect(() => {
    if (!allowDirectEdit && jsonEditEnabled) setJsonEditEnabled(false)
  }, [allowDirectEdit, jsonEditEnabled])

  useEffect(() => {
    if (allowDirectEdit && defaultEditEnabled) setJsonEditEnabled(true)
  }, [allowDirectEdit, defaultEditEnabled])

  const isDirectlyEditable = allowDirectEdit && jsonEditEnabled
  const keyboardHintId = useMemo(
    () => `script-code-kbd-hint-${(ariaLabel || title || 'json').toLowerCase().replace(/[^a-z0-9]+/g, '-')}`,
    [ariaLabel, title],
  )
  const wordWrapAvailable = shouldWrapScriptJsonLines(value)
  const wrapLines = wordWrapEnabled && wordWrapAvailable
  const extensions = useMemo(() => [
    json(),
    apexCodeMirrorTheme,
    apexDslSemanticHighlighting(),
    scriptCodeRangeField,
    scriptCodeParameterMatchField,
    scriptCodeCandidateMatchField,
    scriptCodeResolvedValueField,
    EditorView.contentAttributes.of({
      'aria-label': ariaLabel || title,
      ...(isDirectlyEditable ? { 'aria-describedby': keyboardHintId } : {}),
    }),
    ...(wrapLines ? [EditorView.lineWrapping] : []),
    EditorView.updateListener.of(update => {
      if (inactiveRef.current || !onCursorContextChangeRef.current) return
      if (!update.selectionSet && !(update.focusChanged && update.view.hasFocus) && !update.docChanged) return
      if (pendingCursorRafRef.current != null) cancelAnimationFrame(pendingCursorRafRef.current)
      pendingCursorRafRef.current = requestAnimationFrame(() => {
        pendingCursorRafRef.current = null
        if (inactiveRef.current || !onCursorContextChangeRef.current) return
        const pos = update.state.selection.main.head
        const next = resolveDslCursorContextFromTree(update.state, pos, cursorRootScopeRef.current)
        const nextKey = next?.contextKey ?? null
        if (nextKey !== lastCursorContextKeyRef.current) {
          lastCursorContextKeyRef.current = nextKey
          onCursorContextChangeRef.current(next)
        }
      })
    }),
    ...(assistExtensions ?? []),
  ], [ariaLabel, assistExtensions, isDirectlyEditable, keyboardHintId, title, wrapLines])

  useEffect(() => {
    const view = viewRef.current
    if (!view) return
    if (!isDirectlyEditable) {
      view.scrollDOM.setAttribute('tabindex', '0')
      view.scrollDOM.setAttribute('aria-label', ariaLabel || title)
    } else {
      view.scrollDOM.removeAttribute('tabindex')
      view.scrollDOM.removeAttribute('aria-label')
    }
  }, [ariaLabel, editorReadyVersion, isDirectlyEditable, title])

  useEffect(() => {
    const view = viewRef.current
    if (!view) return
    const range = activeStartLine != null
      ? { startLine: activeStartLine, endLine: activeEndLine ?? activeStartLine }
      : null
    const effects: StateEffect<unknown>[] = [setScriptCodeRange.of(range)]
    if (range && range.startLine >= 1 && range.startLine <= view.state.doc.lines) {
      const line = view.state.doc.line(range.startLine)
      effects.push(EditorView.scrollIntoView(line.from, { y: 'center' }))
    }
    view.dispatch({ effects })
  }, [activeStartLine, activeEndLine, editorReadyVersion, value])

  useEffect(() => {
    const view = viewRef.current
    if (!view) return
    const firstMatch = parameterMatchRanges[0]
    const effects: StateEffect<unknown>[] = [setScriptCodeParameterMatches.of(parameterMatchRanges)]
    const shouldNavigate = Boolean(activeParameterName) && (
      parameterNavigationRef.current.name !== activeParameterName
      || parameterNavigationRef.current.editorReadyVersion !== editorReadyVersion
    )
    parameterNavigationRef.current = { name: activeParameterName || undefined, editorReadyVersion }
    if (shouldNavigate && !jumpToLineRequest && firstMatch && firstMatch.to <= view.state.doc.length) {
      effects.push(EditorView.scrollIntoView(firstMatch.from, { y: 'center' }))
      view.dispatch({ selection: EditorSelection.range(firstMatch.from, firstMatch.to), effects })
      return
    }
    view.dispatch({ effects })
  }, [activeParameterName, editorReadyVersion, jumpToLineRequest, parameterMatchKey, parameterMatchRanges, value])

  useEffect(() => {
    const view = viewRef.current
    if (!view) return
    const firstMatch = candidateMatchRanges[0]
    const effects: StateEffect<unknown>[] = [setScriptCodeCandidateMatches.of(candidateMatchRanges)]
    if (firstMatch && firstMatch.to <= view.state.doc.length) {
      effects.push(EditorView.scrollIntoView(firstMatch.from, { y: 'center' }))
      view.dispatch({ selection: EditorSelection.range(firstMatch.from, firstMatch.to), effects })
      return
    }
    view.dispatch({ effects })
  }, [candidateMatchKey, candidateMatchRanges, editorReadyVersion, value])

  const resolvedValuesKey = resolvedValues ? JSON.stringify(resolvedValues) : ''
  useEffect(() => {
    const view = viewRef.current
    if (!view) return
    const range = activeStartLine != null
      ? { startLine: activeStartLine, endLine: activeEndLine ?? activeStartLine }
      : null
    const payload = resolvedValues && range ? { values: resolvedValues, range } : null
    view.dispatch({ effects: [setScriptCodeResolvedValues.of(payload)] })
  }, [activeStartLine, activeEndLine, editorReadyVersion, resolvedValues, resolvedValuesKey, value])

  useEffect(() => {
    const view = viewRef.current
    if (!view || !jumpToLineRequest) return
    const lineNo = Math.max(1, Math.min(view.state.doc.lines, jumpToLineRequest.line))
    const line = view.state.doc.line(lineNo)
    const matchOnLine = parameterMatchRanges.find(range => range.from >= line.from && range.to <= line.to)
    const lineText = value.slice(line.from, line.to)
    const quotedToken = activeParameterName ? `"${activeParameterName}"` : ''
    const quotedOffset = quotedToken ? lineText.lastIndexOf(quotedToken) : -1
    const fallbackRange = quotedOffset >= 0
      ? { from: line.from + quotedOffset + 1, to: line.from + quotedOffset + 1 + (activeParameterName?.length || 0) }
      : null
    const targetRange = matchOnLine ?? fallbackRange
    const selection = targetRange && targetRange.to <= view.state.doc.length
      ? EditorSelection.range(targetRange.from, targetRange.to)
      : EditorSelection.cursor(line.from)
    view.dispatch({
      selection,
      effects: EditorView.scrollIntoView(targetRange ? targetRange.from : line.from, { y: 'center' }),
    })
  }, [activeParameterName, editorReadyVersion, jumpToLineRequest, parameterMatchKey, parameterMatchRanges, value])

  const handleOpenSearch = useCallback(() => {
    const view = viewRef.current
    if (!view) return
    openSearchPanel(view)
    view.focus()
  }, [])

  const handleEditorContextMenu = useCallback((event: ReactMouseEvent<HTMLDivElement>) => {
    if (!onRequestParameterize) return
    const view = viewRef.current
    if (!view) return
    const { from, to } = view.state.selection.main
    const request = buildParameterizeSelectionRequest(view.state.doc.toString(), from, to)
    if (!request) return
    event.preventDefault()
    onRequestParameterize({ ...request, x: event.clientX, y: event.clientY })
  }, [onRequestParameterize])

  const parameterizeCurrentSelection = useCallback(() => {
    const view = viewRef.current
    if (!onRequestParameterize || !view) return
    const { from, to } = view.state.selection.main
    const request = buildParameterizeSelectionRequest(view.state.doc.toString(), from, to)
    if (!request) {
      view.focus()
      return
    }
    const coords = view.coordsAtPos(request.end) ?? view.coordsAtPos(to)
    onRequestParameterize({ ...request, x: coords?.left ?? 0, y: coords?.bottom ?? 0 })
  }, [onRequestParameterize])

  const handleTextareaCursorActivity = useCallback((event: { target: EventTarget | null }) => {
    if (inactiveRef.current || !onCursorContextChangeRef.current) return
    if (!(event.target instanceof HTMLTextAreaElement)) return
    const next = resolveDslCursorContextFallback(
      event.target.value,
      textareaSelectionHead(event.target),
      cursorRootScopeRef.current,
    )
    const nextKey = next?.contextKey ?? null
    if (nextKey !== lastCursorContextKeyRef.current) {
      lastCursorContextKeyRef.current = nextKey
      onCursorContextChangeRef.current(next)
    }
  }, [])

  return (
    <section className={`script-code-pane ${className}`} aria-label={ariaLabel}>
      <div className="script-code-toolbar">
        <div className="script-code-title">
          <strong>{'{ }'} {title}</strong>
          <span>{candidateStatus || parameterStatus || subtitle || activePath || `${actionCount} executable${actionCount === 1 ? '' : 's'}`}</span>
        </div>
        <div className="script-code-status-row">
          <span className={`script-code-status ${status}`}>{statusMessage}</span>
          {!jsonEditEnabled && (
            <span className="script-code-readonly-pill" title={readOnlyReason ?? (allowDirectEdit ? 'The JSON mirrors the structured editor. Click Edit JSON to change it directly.' : 'Switch to Full Script JSON to edit raw JSON directly.')}>Read-only</span>
          )}
          <button type="button" className="btn btn-sm btn-ghost" onClick={handleOpenSearch} title="Find in script (⌘F / Ctrl+F)">Find</button>
          <CodeLineWrapToggle
            disabled={!wordWrapAvailable}
            wrapLines={wrapLines}
            onChange={setWordWrapEnabled}
          />
          {isDirectlyEditable && <EditorTabFocusToggle tabMovesFocus={tabMovesFocus} onChange={setTabMovesFocus} />}
          {onRequestParameterize && (
            <button type="button" className="btn btn-sm btn-ghost" onClick={parameterizeCurrentSelection} title="Parameterize the selected value (you can also right-click a selection)">
              Parameterize
            </button>
          )}
          {allowDirectEdit && <button type="button" className="btn btn-sm btn-secondary" aria-pressed={jsonEditEnabled} onClick={() => setJsonEditEnabled(true)}>Edit JSON</button>}
          {allowDirectEdit && (jsonEditEnabled || status !== 'synced') && (
            <button type="button" className="btn btn-sm btn-ghost" onClick={onFormat}>Format</button>
          )}
          {allowDirectEdit && jsonEditEnabled && status === 'synced' && <>
            <button type="button" className="btn btn-sm btn-secondary" onClick={() => { onApply(); setJsonEditEnabled(false) }} disabled>Apply changes</button>
            <button type="button" className="btn btn-sm btn-ghost" onClick={() => { onReset(); setJsonEditEnabled(false) }}>Discard JSON edits</button>
          </>}
          <button type="button" className="btn btn-sm btn-ghost" onClick={onCopy}>Copy</button>
          <button type="button" className="btn btn-sm btn-ghost" onClick={onDownload}>Download</button>
        </div>
      </div>
      {isDirectlyEditable && (
        <p id={keyboardHintId} className="script-code-keyboard-hint" style={{ margin: '0 0 6px', fontSize: '12px', color: 'var(--text-muted)' }}>
          {editorTabFocusHint(tabMovesFocus, 'JSON editor')}
        </p>
      )}
      {allowDirectEdit && status !== 'synced' && (
        <div className="script-code-unapplied-banner" role="status">
          <span>Unapplied DSL edits ({status === 'invalid' ? 'fix JSON syntax before applying' : 'unsaved raw changes'})</span>
          <div className="script-code-unapplied-actions">
            <button type="button" className="btn btn-sm btn-primary" disabled={status === 'invalid'} onClick={() => { onApply(); if (status !== 'invalid') setJsonEditEnabled(false) }}>Apply changes</button>
            <button type="button" className="btn btn-sm btn-ghost" onClick={() => { onReset(); setJsonEditEnabled(false) }}>Discard JSON edits</button>
          </div>
        </div>
      )}
      <div
        className="script-code-editor"
        data-dirty={status === 'dirty' ? 'true' : 'false'}
        data-invalid={status === 'invalid' ? 'true' : 'false'}
        data-readonly={isDirectlyEditable ? 'false' : 'true'}
        onContextMenu={handleEditorContextMenu}
        onClickCapture={handleTextareaCursorActivity}
        onInputCapture={handleTextareaCursorActivity}
        onKeyUpCapture={handleTextareaCursorActivity}
        onSelectCapture={handleTextareaCursorActivity}
      >
        <CodeMirror
          value={value}
          onChange={handleDocumentChange}
          extensions={extensions}
          theme="none"
          editable={!inactive && allowDirectEdit && jsonEditEnabled}
          indentWithTab={!tabMovesFocus}
          basicSetup={sourceEditorBasicSetup}
          onCreateEditor={view => {
            viewRef.current = view
            setEditorReadyVersion(version => version + 1)
          }}
        />
      </div>
    </section>
  )
}

export function ScriptJsonScopeBar({
  fullScriptOnly = false,
  scope,
  showFullScriptJson,
  unavailable,
  onShowFullScriptJson,
  children,
}: {
  fullScriptOnly?: boolean
  scope: AuthorJsonScope | null
  showFullScriptJson: boolean
  unavailable: boolean
  onShowFullScriptJson: (show: boolean) => void
  /** Further Source actions, at the end of the bar. */
  children?: ReactNode
}) {
  if (!scope) return children ? <div className="script-json-scope-bar" aria-label="Script JSON display scope"><div className="script-json-scope-actions">{children}</div></div> : null
  const selectedLabel = scope.subAction ? 'Selected Sub-action' : 'Selected Action'
  return (
    <div className="script-json-scope-bar" aria-label="Script JSON display scope">
      <div className="script-json-scope-summary">
        <strong>{showFullScriptJson || unavailable ? 'Full Script JSON' : selectedLabel}</strong>
        <span title={scope.path}>{scope.label}</span>
      </div>
      <div className="script-json-scope-toggle ux-segmented-control" role="group" aria-label="JSON display scope">
        {!fullScriptOnly && <button
          type="button"
          className={`ux-segmented-item${!showFullScriptJson && !unavailable ? ' active' : ''}`}
          aria-pressed={!showFullScriptJson && !unavailable}
          disabled={unavailable}
          title={unavailable ? 'Resolve or reset raw JSON edits before returning to selected action JSON.' : `Show only ${selectedLabel.toLowerCase()} JSON`}
          onClick={() => onShowFullScriptJson(false)}
        >
          {selectedLabel}
        </button>}
        <button
          type="button"
          className={`ux-segmented-item${showFullScriptJson || unavailable ? ' active' : ''}`}
          aria-pressed={showFullScriptJson || unavailable}
          onClick={() => onShowFullScriptJson(true)}
        >
          Full Script JSON
        </button>
      </div>
      {children && <div className="script-json-scope-actions">{children}</div>}
    </div>
  )
}

export function ScriptJsonDocument({
  fullScriptOnly = false,
  inactive = false,
  readOnly = false,
  scope,
  selectedJsonText,
  showSelectedActionJson,
  showFullScriptJson,
  selectedJsonUnavailable,
  onShowFullScriptJson,
  onCopySelected,
  onDownloadSelected,
  sourcePane,
  selectionState,
  onOpenParameterEditor,
  onOpenExistingParameter,
  onOpenOccurrenceReview,
  onCursorContextChange,
  cursorContextActive,
  sourceActions,
}: {
  fullScriptOnly?: boolean
  inactive?: boolean
  readOnly?: boolean
  scope: AuthorJsonScope | null
  selectedJsonText: string
  showSelectedActionJson: boolean
  showFullScriptJson: boolean
  selectedJsonUnavailable: boolean
  onShowFullScriptJson: (show: boolean) => void
  onCopySelected: () => void
  onDownloadSelected: () => void
  sourcePane: ScriptCodePaneProps
  selectionState: ActionEditorSelectionState | null
  onOpenParameterEditor: (nextExistingName?: string | null) => void
  onOpenExistingParameter: () => void
  onOpenOccurrenceReview: () => void
  onCursorContextChange?: (context: DslCursorContext | null) => void
  cursorContextActive?: boolean
  /** Further actions on the script's source (e.g. imported metadata), shown in the scope bar. */
  sourceActions?: ReactNode
}) {
  const [pendingFullScriptEdit, setPendingFullScriptEdit] = useState(false)
  const docOnCursorContextChangeRef = useRef(onCursorContextChange ?? sourcePane.onCursorContextChange)
  docOnCursorContextChangeRef.current = onCursorContextChange ?? sourcePane.onCursorContextChange
  const activeCursorDocKey = showSelectedActionJson && scope ? `action:${scope.key}` : 'script'
  const prevCursorDocKeyRef = useRef(activeCursorDocKey)
  useEffect(() => {
    if (prevCursorDocKeyRef.current !== activeCursorDocKey) {
      prevCursorDocKeyRef.current = activeCursorDocKey
      docOnCursorContextChangeRef.current?.(null)
    }
  }, [activeCursorDocKey])
  useEffect(() => {
    if (!showSelectedActionJson && pendingFullScriptEdit) {
      setPendingFullScriptEdit(false)
    }
  }, [pendingFullScriptEdit, showSelectedActionJson])
  const handleScopeBarShowFullScriptJson = useCallback((show: boolean) => {
    setPendingFullScriptEdit(false)
    onShowFullScriptJson(show)
  }, [onShowFullScriptJson])
  const scopeBar = (
    <ScriptJsonScopeBar
      fullScriptOnly={fullScriptOnly}
      scope={scope}
      showFullScriptJson={showFullScriptJson}
      unavailable={selectedJsonUnavailable}
      onShowFullScriptJson={handleScopeBarShowFullScriptJson}
    >{sourceActions}</ScriptJsonScopeBar>
  )
  if (showSelectedActionJson && scope) {
    const selectedTitle = scope.subAction ? 'Selected Sub-action JSON' : 'Selected Action JSON'
    return (
      <>
        {scopeBar}
        {!readOnly && (
          <p className="author-source-scope-help">This view shows only the selected action. <button type="button" className="btn btn-sm btn-secondary" onClick={() => { setPendingFullScriptEdit(true); onShowFullScriptJson(true) }}>Edit in Full Script JSON</button> Whole-script editing preserves all action fields.</p>
        )}
        <ScriptCodePane
          value={selectedJsonText}
          status="synced"
          statusMessage={scope.subAction ? 'Selected sub-action' : 'Selected action'}
          activePath={scope.path}
          activeRange={null}
          actionCount={1}
          allowDirectEdit={false}
          inactive={inactive}
          cursorRootScope="action"
          cursorContextActive={cursorContextActive ?? sourcePane.cursorContextActive}
          onCursorContextChange={onCursorContextChange ?? sourcePane.onCursorContextChange}
          readOnlyReason={readOnly ? 'Editing is off while debugging.' : undefined}
          ariaLabel={selectedTitle}
          title={selectedTitle}
          subtitle={scope.path.replace(/^script\./, '')}
          onApply={() => undefined}
          onChange={() => undefined}
          onCopy={onCopySelected}
          onDownload={onDownloadSelected}
          onFormat={() => undefined}
          onReset={() => undefined}
        />
      </>
    )
  }
  return (
    <>
      {scopeBar}
      <ScriptCodePane
        {...sourcePane}
        inactive={inactive}
        cursorRootScope="script"
        cursorContextActive={cursorContextActive ?? sourcePane.cursorContextActive}
        onCursorContextChange={onCursorContextChange ?? sourcePane.onCursorContextChange}
        allowDirectEdit={readOnly ? false : sourcePane.allowDirectEdit}
        defaultEditEnabled={readOnly ? false : (pendingFullScriptEdit || sourcePane.defaultEditEnabled)}
        onRequestParameterize={readOnly ? undefined : sourcePane.onRequestParameterize}
        readOnlyReason={readOnly ? 'Editing is off while debugging.' : sourcePane.readOnlyReason}
      />
      {!readOnly && (
        <ActionParameterMenu
          selectionState={selectionState}
          onOpenParameterEditor={onOpenParameterEditor}
          onOpenExistingParameter={onOpenExistingParameter}
          onOpenOccurrenceReview={onOpenOccurrenceReview}
          variant="json"
        />
      )}
    </>
  )
}

export function ScriptJsonCompanionHeader({
  activeTab,
  hasDetailsTab,
  title,
  onChange,
}: {
  activeTab: ScriptJsonSidebarTab
  hasDetailsTab: boolean
  title: string
  onChange: (tab: ScriptJsonSidebarTab) => void
}) {
  const tabRefs = useRef<Partial<Record<ScriptJsonSidebarTab, HTMLButtonElement | null>>>({})
  useEffect(() => {
    tabRefs.current[activeTab]?.scrollIntoView?.({ block: 'nearest', inline: 'nearest' })
  }, [activeTab])
  return (
    <div className="script-json-sidebar-header">
      <span className="script-json-sidebar-header-title">{title}</span>
      <TabList className="script-json-sidebar-tabs" role="tablist" aria-label="Script JSON companion panel">
        <button id="script-json-companion-tab-insights" ref={el => { tabRefs.current.insights = el }} type="button" role="tab" aria-selected={activeTab === 'insights'} aria-controls={activeTab === 'insights' ? 'script-json-companion-panel-insights' : undefined} className={`script-json-sidebar-tab ${activeTab === 'insights' ? 'active' : ''}`} onClick={() => onChange('insights')} tabIndex={(activeTab === 'insights') ? 0 : -1}>
          Insights
        </button>
        <button id="script-json-companion-tab-auto-params" ref={el => { tabRefs.current['auto-params'] = el }} type="button" role="tab" aria-selected={activeTab === 'auto-params'} aria-controls={activeTab === 'auto-params' ? 'script-json-companion-panel-auto-params' : undefined} className={`script-json-sidebar-tab ${activeTab === 'auto-params' ? 'active' : ''}`} onClick={() => onChange('auto-params')} tabIndex={(activeTab === 'auto-params') ? 0 : -1}>
          Parameters
        </button>
        {hasDetailsTab && (
          <button id="script-json-companion-tab-details" ref={el => { tabRefs.current.details = el }} type="button" role="tab" aria-selected={activeTab === 'details'} aria-controls={activeTab === 'details' ? 'script-json-companion-panel-details' : undefined} className={`script-json-sidebar-tab ${activeTab === 'details' ? 'active' : ''}`} onClick={() => onChange('details')} tabIndex={(activeTab === 'details') ? 0 : -1}>
            Details
          </button>
        )}
        <button id="script-json-companion-tab-help" ref={el => { tabRefs.current.help = el }} type="button" role="tab" aria-selected={activeTab === 'help'} aria-controls={activeTab === 'help' ? 'script-json-companion-panel-help' : undefined} className={`script-json-sidebar-tab ${activeTab === 'help' ? 'active' : ''}`} onClick={() => onChange('help')} tabIndex={(activeTab === 'help') ? 0 : -1}>
          Help
        </button>
        <button id="script-json-companion-tab-agent" ref={el => { tabRefs.current.agent = el }} type="button" role="tab" aria-selected={activeTab === 'agent'} aria-controls={activeTab === 'agent' ? 'script-json-companion-panel-agent' : undefined} className={`script-json-sidebar-tab ${activeTab === 'agent' ? 'active' : ''}`} onClick={() => onChange('agent')} tabIndex={(activeTab === 'agent') ? 0 : -1}>
          Agent
        </button>
      </TabList>
    </div>
  )
}

interface InsightIssue {
  id: string
  message: string
  severity: string
}

interface ExtractorInspectorItem {
  id: string
  label: string
  actionIndex: number
  phase: ScriptPhaseActionRow['phase']
}

export function ScriptJsonInsightsView({
  actionProblems,
  dataSourceInspectorItems,
  errorCount,
  extractorInspectorItems,
  importReview,
  importedParameterFileMappings,
  onApplyRepairSuggestion,
  onOpenParameterData,
  onOpenErrorDetails,
  onOpenWarningDetails,
  onSelectActionProblem,
  onSelectExtractor,
  parameterInspectorItems,
  readiness,
  additionalIssues = [],
  repairSuggestions,
  scriptLevelIssues,
  warningCount,
}: {
  actionProblems: Array<{ issue: InsightIssue; row: ScriptPhaseActionRow }>
  dataSourceInspectorItems: string[]
  errorCount: number
  extractorInspectorItems: ExtractorInspectorItem[]
  importReview: ReactNode
  importedParameterFileMappings: ImportedParameterFileMapping[]
  onApplyRepairSuggestion: (suggestion: ScriptRepairSuggestion) => void
  onOpenParameterData: () => void
  onOpenErrorDetails: () => void
  onOpenWarningDetails: () => void
  onSelectActionProblem: (row: ScriptPhaseActionRow) => void
  onSelectExtractor: (item: ExtractorInspectorItem) => void
  parameterInspectorItems: string[]
  readiness: ReactNode
  /** Problems beyond the authoring checks (validation, replay readiness, the current operation), listed after them. */
  additionalIssues?: IssueDetail[]
  repairSuggestions: ScriptRepairSuggestion[]
  scriptLevelIssues: InsightIssue[]
  warningCount: number
}) {
  return (
    <>
      <div className="utility-card">
        <div className="utility-card-header">
          <strong>Problems</strong>
          <span className="utility-problem-summary">
            {errorCount > 0 ? (
              <button
                type="button"
                className="script-health-token danger issue-pill-button"
                aria-label={`${errorCount} error${errorCount === 1 ? '' : 's'} — view details`}
                onClick={onOpenErrorDetails}
              >
                {errorCount} error{errorCount === 1 ? '' : 's'}
              </button>
            ) : <span>0 errors</span>}
            {' '}
            <span aria-hidden="true">•</span>
            {' '}
            {warningCount > 0 ? (
              <button
                type="button"
                className="script-health-token warning issue-pill-button"
                aria-label={`${warningCount} warning${warningCount === 1 ? '' : 's'} — view details`}
                onClick={onOpenWarningDetails}
              >
                {warningCount} warning{warningCount === 1 ? '' : 's'}
              </button>
            ) : <span>0 warnings</span>}
          </span>
        </div>
        {scriptLevelIssues.length > 0 || actionProblems.length > 0 || additionalIssues.length > 0 ? (
          <ul className="utility-list">
            {scriptLevelIssues.map(issue => <li key={issue.id} className={`utility-list-item ${issue.severity}`}>{issue.message}</li>)}
            {actionProblems.map(({ issue, row }) => (
              <li key={issue.id} className={`utility-list-item ${issue.severity}`}>
                <button type="button" className="utility-list-button" onClick={() => onSelectActionProblem(row)}>
                  <span>{row.phaseLabel} {row.actionIndex + 1}</span>
                  <strong>{row.action.name || issue.message}</strong>
                  {row.action.name && <small>{issue.message}</small>}
                </button>
              </li>
            ))}
            {additionalIssues.map(issue => (
              <li key={issue.id} className={`utility-list-item ${issue.severity === 'blocker' ? 'error' : issue.severity}`}>
                {issue.onSelect ? (
                  <button type="button" className="utility-list-button" onClick={issue.onSelect}>
                    <span>{issue.source}</span>
                    <strong>{issue.title}</strong>
                  </button>
                ) : issue.title}
              </li>
            ))}
          </ul>
        ) : <div className="utility-empty-state">No script-level issues detected.</div>}
      </div>

      {readiness}

      <details className="utility-optional"><summary>Repair and import review</summary>
      <div className="utility-card">
        <div className="utility-card-header">
          <strong>Repair Actions</strong>
          <span>{repairSuggestions.length} suggestion{repairSuggestions.length === 1 ? '' : 's'}</span>
        </div>
        {repairSuggestions.length > 0 ? (
          <div className="utility-stack">
            {repairSuggestions.map(suggestion => (
              <div key={suggestion.key} className="utility-suggestion-card">
                <strong>{suggestion.title}</strong>
                <p>{suggestion.description}</p>
                <button type="button" className="btn btn-sm btn-secondary" onClick={() => onApplyRepairSuggestion(suggestion)}>{suggestion.applyLabel}</button>
              </div>
            ))}
          </div>
        ) : <div className="utility-empty-state">No deterministic repair actions are needed for this draft.</div>}
      </div>

      {importReview}
      </details>
      <details className="utility-optional"><summary>Data &amp; variable details</summary>

      <div className="utility-card">
        <div className="utility-card-header">
          <strong>Parameter Source Inspector</strong>
          <button type="button" className="btn btn-sm btn-ghost" onClick={onOpenParameterData}>Open</button>
        </div>
        {parameterInspectorItems.length > 0
          ? <ul className="utility-list">{parameterInspectorItems.map((item, index) => <li key={`parameter-inspector-${index}`} className="utility-list-item">{item}</li>)}</ul>
          : <div className="utility-empty-state">No parameters defined yet.</div>}
        {importedParameterFileMappings.length > 0 && (
          <div className="utility-subsection">
            <strong>Imported Mappings</strong>
            <ul className="utility-list">
              {importedParameterFileMappings.map(({ section, sourceName }) => (
                <li key={`${section.file}:${section.name}`} className="utility-list-item">{section.file}: {section.name}{sourceName ? ` -> ${sourceName}` : ''}</li>
              ))}
            </ul>
          </div>
        )}
      </div>

      <div className="utility-card">
        <div className="utility-card-header">
          <strong>Parameters & extractors</strong>
          <span>{dataSourceInspectorItems.length} data • {extractorInspectorItems.length} extractor{extractorInspectorItems.length === 1 ? '' : 's'}</span>
        </div>
        {dataSourceInspectorItems.length > 0
          ? <ul className="utility-list">{dataSourceInspectorItems.map((item, index) => <li key={`source-inspector-${index}`} className="utility-list-item">{item}</li>)}</ul>
          : <div className="utility-empty-state">No parameter data defined yet.</div>}
        {extractorInspectorItems.length > 0 && (
          <div className="utility-subsection">
            <strong>Extractors</strong>
            <ul className="utility-list">
              {extractorInspectorItems.map(item => (
                <li key={item.id} className="utility-list-item">
                  <button type="button" className="utility-link-button" onClick={() => onSelectExtractor(item)}>{item.label}</button>
                </li>
              ))}
            </ul>
          </div>
        )}
      </div>
      </details>
    </>
  )
}
