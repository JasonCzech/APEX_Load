import { useEffect, useRef, useState } from 'react'
import { request } from '../hooks/apiClient'
import { runAnnotationTimestamp } from './runAnnotationModel'
import { confirmAction } from './ux/confirmAction'
import FieldHelpTip from './ux/FieldHelpTip'
import './RunReportDisclosures.css'
import { formatDateTime } from '../utils/dateTime'
import type { TimelineAnnotation } from './runReport/SynchronizedTimeline'

/** "at 0:15 (10/8/2026, 12:14:23 AM)": run time first, wall clock for reference. */
function annotationTime(timestamp: string, startedAt?: string) {
  const at = Date.parse(timestamp)
  if (!Number.isFinite(at)) return timestamp
  const wall = formatDateTime(at, { seconds: true })
  const start = Date.parse(startedAt || '')
  if (!Number.isFinite(start)) return wall
  const seconds = Math.max(0, Math.round((at - start) / 1000))
  const elapsed = seconds >= 3600
    ? `${Math.floor(seconds / 3600)}:${String(Math.floor(seconds % 3600 / 60)).padStart(2, '0')}:${String(seconds % 60).padStart(2, '0')}`
    : `${Math.floor(seconds / 60)}:${String(seconds % 60).padStart(2, '0')}`
  return `at ${elapsed} (${wall})`
}
interface Annotation { id: string; timestamp: string; label: string; text?: string; created_by: string; deleted_at?: string }
interface AnnotationSet { revision: number; annotations: Annotation[] }
// reloadKey reloads the notes when it changes, as after one is added from a
// root-cause hypothesis. onDraftChange says whether a typed, unsaved note is
// waiting, so a drawer holding the form can ask before closing.
export default function RunAnnotations({ testId, startedAt, canEdit, onAnnotationsChange, onDraftChange, onBusyChange, reloadKey = 0, defaultCollapsedWhenEmpty = false }: { testId: string; startedAt?: string; canEdit: boolean; onAnnotationsChange?: (annotations: TimelineAnnotation[]) => void; onDraftChange?: (dirty: boolean) => void; onBusyChange?: (busy: boolean) => void; reloadKey?: number; defaultCollapsedWhenEmpty?: boolean }) {
  const path = `/tests/${encodeURIComponent(testId)}/analysis/annotations`
  const [setState, setAnnotationsState] = useState<{ path: string; value: AnnotationSet } | null>(null)
  const [label, setLabel] = useState('')
  const [text, setText] = useState('')
  const [elapsed, setElapsed] = useState(0)
  const [errorState, setErrorState] = useState<{ path: string; message: string } | null>(null)
  const [busy, setBusy] = useState(false)
  const [revision, refresh] = useState(0)
  const [disclosureOpen, setDisclosureOpen] = useState(false)
  const autoOpenedRef = useRef(false)
  const prevReloadKeyRef = useRef(reloadKey)
  const pendingReloadOpenRef = useRef(false)
  const handledSetRef = useRef<AnnotationSet | null>(null)
  const mountedRef = useRef(true)
  const mutationIdRef = useRef(0)
  useEffect(() => {
    mountedRef.current = true
    return () => {
      mountedRef.current = false
      mutationIdRef.current += 1
    }
  }, [])
  const set = setState?.path === path ? setState.value : null
  const error = errorState?.path === path ? errorState.message : ''
  // Reset open/auto-open tracking, draft inputs, and busy state if switching runs.
  useEffect(() => {
    mutationIdRef.current += 1
    autoOpenedRef.current = false
    pendingReloadOpenRef.current = false
    handledSetRef.current = null
    setDisclosureOpen(false)
    setLabel('')
    setText('')
    setElapsed(0)
    setBusy(false)
  }, [path])
  const draftDirty = Boolean(label.trim() || text.trim() || elapsed !== 0)
  useEffect(() => { onDraftChange?.(draftDirty) }, [draftDirty, onDraftChange])
  useEffect(() => { onBusyChange?.(busy) }, [busy, onBusyChange])
  // The report draws the notes on its timeline. Nothing is reported until the
  // list has loaded, so a pending or failed load leaves the marks already drawn.
  useEffect(() => {
    if (!set) return
    onAnnotationsChange?.(set.annotations.filter(a => !a.deleted_at).map(({ id, label, timestamp }) => ({ id, label, timestamp })))
  }, [onAnnotationsChange, set])
  useEffect(() => {
    const abort = new AbortController()
    setAnnotationsState(null)
    setErrorState(null)
    request<AnnotationSet>(path, { signal: abort.signal })
      .then(value => { if (!abort.signal.aborted) setAnnotationsState({ path, value }) })
      .catch(reason => { if (!abort.signal.aborted) setErrorState({ path, message: reason instanceof Error ? reason.message : 'Annotation load failed' }) })
    return () => abort.abort()
  }, [path, revision, reloadKey])
  const mutate = async (id?: string) => {
    if (!set) return
    const targetPath = path
    const reqId = ++mutationIdRef.current
    const target = id ? set.annotations.find(a => a.id === id) : undefined
    if (id && !(await confirmAction(`Delete the annotation “${target?.label || id}”? Its audit history is kept.`, { title: 'Delete annotation', confirmLabel: 'Delete', destructive: true }))) return
    if (!mountedRef.current || mutationIdRef.current !== reqId) return
    setBusy(true); setErrorState(null)
    try {
      const next = await request<AnnotationSet>(id ? `${targetPath}/${encodeURIComponent(id)}?expected_revision=${set.revision}` : targetPath, { method: id ? 'DELETE' : 'POST', ...(id ? {} : { body: JSON.stringify({ expected_revision: set.revision, timestamp: runAnnotationTimestamp(startedAt || '', elapsed), label, text }) }) })
      if (!mountedRef.current || mutationIdRef.current !== reqId) return
      setAnnotationsState({ path: targetPath, value: next })
      // A saved note leaves an empty form: nothing unsaved remains.
      setLabel(''); setText(''); setElapsed(0)
    } catch (reason) {
      if (mountedRef.current && mutationIdRef.current === reqId) {
        setErrorState({ path: targetPath, message: reason instanceof Error ? reason.message : 'Annotation save failed' })
      }
    } finally {
      if (mountedRef.current && mutationIdRef.current === reqId) setBusy(false)
    }
  }
  const activeAnnotations = (set?.annotations || []).filter(a => !a.deleted_at)
  useEffect(() => {
    if (reloadKey !== prevReloadKeyRef.current) {
      prevReloadKeyRef.current = reloadKey
      if (reloadKey > 0) pendingReloadOpenRef.current = true
    }
    if (!defaultCollapsedWhenEmpty) return
    if (error && !set) {
      setDisclosureOpen(true)
      return
    }
    if (!set || handledSetRef.current === set) return
    handledSetRef.current = set
    if (!autoOpenedRef.current) {
      autoOpenedRef.current = true
      pendingReloadOpenRef.current = false
      if (activeAnnotations.length > 0) setDisclosureOpen(true)
    } else if (pendingReloadOpenRef.current) {
      pendingReloadOpenRef.current = false
      if (activeAnnotations.length > 0) setDisclosureOpen(true)
    }
  }, [activeAnnotations.length, defaultCollapsedWhenEmpty, error, reloadKey, set])

  const body = (
    <>
      <div className="run-annotations-header">
        {set && (
          <span className="run-annotations-revision">
            <span>Revision {set.revision}</span>
            <FieldHelpTip label="About annotation audit history">Notes are separate from immutable measurements; deleted notes retain their audit history.</FieldHelpTip>
          </span>
        )}
        <button type="button" className="btn btn-secondary btn-sm" disabled={busy} onClick={() => refresh(value => value + 1)}>Reload annotations</button>
      </div>
      {error && <p className="run-report-error" role="alert">{error}</p>}
      {set && <>
        {activeAnnotations.length > 0 && <ul className="run-annotations-list">{activeAnnotations.map(a => <li key={a.id} className="run-annotation-item"><div className="run-annotation-item-header"><span><strong>{a.label}</strong> · {annotationTime(a.timestamp, startedAt)} · {a.created_by}</span>{canEdit && <button type="button" className="btn btn-ghost btn-sm" disabled={busy} onClick={() => void mutate(a.id)}>Delete annotation {a.label}</button>}</div>{a.text && <p>{a.text}</p>}</li>)}</ul>}
        {canEdit && startedAt && <form className="run-annotations-form" onSubmit={event => { event.preventDefault(); void mutate() }}><label>Annotation elapsed seconds<input required type="number" min={0} max={86400} step="0.001" value={elapsed} onChange={event => setElapsed(Number(event.target.value))} /></label><label>Annotation label<input required maxLength={256} value={label} onChange={event => setLabel(event.target.value)} /></label><label className="run-annotations-context-field">Annotation context<textarea maxLength={2048} value={text} onChange={event => setText(event.target.value)} /></label><div className="run-annotations-form-actions"><button type="submit" className="btn btn-secondary btn-sm" disabled={busy || !label.trim()}>Add timeline annotation</button></div></form>}
      </>}
    </>
  )

  if (defaultCollapsedWhenEmpty) {
    return <details className="run-report-disclosure run-annotations-panel" open={disclosureOpen} onToggle={event => setDisclosureOpen(event.currentTarget.open)}>
      <summary>
        <span className="rr-disclosure-title">Run timeline annotations</span>
        <span className="rr-disclosure-meta">
          <span className={`rr-disclosure-pill ${!set && error ? 'danger' : 'muted'}`}>
            {set ? `${activeAnnotations.length} ${activeAnnotations.length === 1 ? 'note' : 'notes'}` : error ? 'Load failed' : 'Loading…'}
          </span>
        </span>
      </summary>
      <div className="rr-disclosure-body">{body}</div>
    </details>
  }

  return <details className="run-report-panel run-annotations-panel">
    <summary>Run timeline annotations</summary>
    {body}
  </details>
}
