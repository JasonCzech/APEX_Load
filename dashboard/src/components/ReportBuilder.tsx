import { useCallback, useEffect, useRef, useState, type ComponentType } from 'react'

import type { ReportLens } from '../appRouting'
import { useModalDialog } from '../hooks/useModalDialog'
import { getErrorMessage } from '../utils/errorUtils'
import { downloadBlob } from '../utils/fileUtils'
import BlockStage from './runReport/blocks/BlockStage'
import { useReportDraft } from './runReport/blocks/draftStore'
import { registeredBlock } from './runReport/blocks/registry'
import { CaptureCancelledError, STAGE_TIMEOUT_MS } from './runReport/blocks/stageWait'
import { cleanSnapshotText } from './runReport/blocks/snapshotText'
import { REPORT_LIMITS, type BlockContext, type BlockSnapshot, type ReportBlock, type ReportDefinition, type SnapshotOptions } from './runReport/blocks/types'
import {
  BASE_PROFILE_LABELS,
  definitionProblem,
  definitionToDraft,
  draftBlockName,
  draftToDefinition,
  fitSnapshotsToRequest,
  liveDraft,
  snapshotCacheKey,
  snapshotPixels,
  withoutEmptyViewEntries,
  type CapturedSnapshot,
  type LiveBlock,
} from './runReport/builder/builderModel'
import { ComposeBusyError, composeReport, listReportDefinitions, type ComposeFormat } from './runReport/builder/reportBuilderApi'
import ReportBuilderTray from './runReport/builder/ReportBuilderTray'
import DialogLayer from './ux/DialogLayer'
import { confirmAction } from './ux/confirmAction'
import './runReport/builder/ReportBuilder.css'

interface Props {
  testId: string
  testName: string
  /** The run's project, for the list of templates. */
  projectId: string
  /** The page's audience: a new draft starts on it. */
  lens: ReportLens
  /** The section the page is showing ("Performance"). */
  sectionLabel: string
  /** The section's registered cards, with the views they are showing ("Exactly what I see"). */
  liveBlocks: readonly LiveBlock[]
  /** What the page has worked out, read when a capture starts. */
  getContext: () => BlockContext
  onClose: () => void
}

const LIVE = 'live'

interface StageRequest {
  key: number
  Stage: ComponentType<{ ctx: BlockContext; view: object }>
  ctx: BlockContext
  view: object
  onReady: (host: HTMLElement) => void
  onError: (error: Error) => void
}

/** The most one block's stage may take, from mount to snapshot (its own wait is shorter). */
const STAGE_CAPTURE_TIMEOUT_MS = STAGE_TIMEOUT_MS + 10_000
/** Test seam: tests shorten the stage timeout through this global. */
const stageCaptureTimeoutMs = () => (globalThis as { __APEXLOAD_STAGE_TIMEOUT_MS__?: number }).__APEXLOAD_STAGE_TIMEOUT_MS__ ?? STAGE_CAPTURE_TIMEOUT_MS

interface Progress { index: number; total: number; label: string }

const FORMAT_NAMES: Record<Exclude<ComposeFormat, 'html'>, string> = { pdf: 'PDF', docx: 'Word' }

function isCancel(error: unknown): boolean {
  return error instanceof CaptureCancelledError || (error instanceof DOMException && error.name === 'AbortError') || (error instanceof Error && error.name === 'AbortError')
}

/**
 * The report builder (EX3.6): the run's working draft as an outline, a
 * template to start from, and a preview that is the output. Cards are
 * captured block by block on an off-screen stage, then the definition and
 * snapshots go to the compose route; the downloads send the same request.
 */
export default function ReportBuilder({ testId, testName, projectId, lens, sectionLabel, liveBlocks, getContext, onClose }: Props) {
  const draft = useReportDraft(testId, lens)
  const dialogRef = useRef<HTMLDivElement>(null)
  const closeRef = useRef<HTMLButtonElement>(null)
  const frameRef = useRef<HTMLIFrameElement>(null)
  const abortRef = useRef<AbortController | null>(null)
  const stageKey = useRef(0)
  const cache = useRef<{ report: unknown; entries: Map<string, BlockSnapshot> }>({ report: undefined, entries: new Map() })
  const [templates, setTemplates] = useState<ReportDefinition[] | null>(null)
  const [templatesError, setTemplatesError] = useState('')
  const [startFrom, setStartFrom] = useState('')
  const [busy, setBusy] = useState<ComposeFormat | ''>('')
  const [progress, setProgress] = useState<Progress | null>(null)
  const [status, setStatus] = useState('')
  const [error, setError] = useState('')
  const [flags, setFlags] = useState<Map<string, string>>(new Map())
  const [previewHtml, setPreviewHtml] = useState('')
  const [pageCount, setPageCount] = useState<number | null>(null)
  const [stage, setStage] = useState<StageRequest | null>(null)
  /** A compose the server turned away (429): offered again once its wait is over. */
  const [retry, setRetry] = useState<{ format: ComposeFormat; until: number; ready: boolean } | null>(null)

  const close = useCallback(() => {
    abortRef.current?.abort()
    onClose()
  }, [onClose])
  useModalDialog({ dialogRef, initialFocusRef: closeRef, onClose: close })
  useEffect(() => () => abortRef.current?.abort(), [])

  // A run with no draft yet starts from what the page is showing.
  const started = useRef(false)
  useEffect(() => {
    if (started.current) return
    started.current = true
    if (draft.definition.blocks.length === 0 && liveBlocks.length > 0) {
      draft.reset(liveDraft(liveBlocks, lens))
      setStartFrom(LIVE)
    }
  }, [draft, lens, liveBlocks])

  useEffect(() => {
    const abort = new AbortController()
    listReportDefinitions(projectId, abort.signal)
      .then(response => setTemplates(response.definitions ?? []))
      .catch((reason: unknown) => {
        if (!abort.signal.aborted) setTemplatesError(getErrorMessage(reason, 'The report templates could not be loaded.'))
      })
    return () => abort.abort()
  }, [projectId])

  // The preview's length, read from the rendered document (an A4 page per 1.414 widths).
  useEffect(() => {
    const frame = frameRef.current
    if (!frame || !previewHtml) {
      setPageCount(null)
      return undefined
    }
    const measure = () => {
      try {
        const root = frame.contentDocument?.documentElement
        if (!root || !root.clientWidth) return
        setPageCount(Math.max(1, Math.ceil(root.scrollHeight / (root.clientWidth * 1.414))))
      } catch {
        setPageCount(null)
      }
    }
    frame.addEventListener('load', measure)
    return () => frame.removeEventListener('load', measure)
  }, [previewHtml])

  const applyStart = async (choice: string) => {
    if (!choice) return
    const template = templates?.find(definition => definition.id === choice)
    const label = choice === LIVE ? `exactly what the ${sectionLabel} section shows` : `the ${template?.name ?? choice} template`
    if (draft.definition.blocks.length > 0) {
      const accepted = await confirmAction(`Replace the ${draft.definition.blocks.length} ${draft.definition.blocks.length === 1 ? 'block' : 'blocks'} in this report with ${label}? Titles and notes you added are lost.`, { title: 'Replace the report blocks', confirmLabel: 'Replace blocks' })
      if (!accepted) return
    }
    if (choice === LIVE) draft.reset(liveDraft(liveBlocks, lens))
    else if (template) draft.reset(definitionToDraft(template))
    else return
    setStartFrom(choice)
    setFlags(new Map())
    setPreviewHtml('')
    setStatus('')
    setError('')
  }

  /**
   * Draws a block's Stage off screen and captures it; the stage unmounts
   * after. A Stage that throws (or whose chunk fails to load), a capture
   * that never settles, and a cancel each end this block's capture; the
   * promise always settles once.
   */
  const runOnStage = useCallback((block: ReportBlock, view: object, ctx: BlockContext, options: SnapshotOptions) => new Promise<Omit<BlockSnapshot, 'ref'>>((resolve, reject) => {
    const key = ++stageKey.current
    let settled = false
    let timer = 0
    // This stage's own signal: a capture that outlives its stage (a timeout,
    // a Stage error) stops polling the removed stage.
    const stageAbort = new AbortController()
    const finish = (outcome: () => void) => {
      if (settled) return
      settled = true
      stageAbort.abort()
      window.clearTimeout(timer)
      options.signal?.removeEventListener('abort', onAbort)
      setStage(current => (current?.key === key ? null : current))
      outcome()
    }
    const fail = (error: unknown) => finish(() => reject(error))
    const onAbort = () => fail(new CaptureCancelledError())
    if (options.signal?.aborted) {
      reject(new CaptureCancelledError())
      return
    }
    options.signal?.addEventListener('abort', onAbort, { once: true })
    timer = window.setTimeout(() => fail(new Error('the card did not finish drawing in time')), stageCaptureTimeoutMs())
    let ran = false
    // The Stage's chunk is loaded first: a load failure fails this block at
    // once, and nothing mounted on the stage ever suspends.
    block.loadStage!().then(module => {
      if (settled) return
      setStage({
        key,
        Stage: module.default as StageRequest['Stage'],
        ctx,
        view,
        onError: error => fail(new Error(`the card could not be drawn (${error.message.replace(/\.$/, '')})`)),
        onReady: host => {
          if (ran) return
          ran = true
          block.snapshot(ctx, view, host, { ...options, signal: stageAbort.signal }).then(snapshot => finish(() => resolve(snapshot)), fail)
        },
      })
    }, (error: unknown) => fail(new Error(`the card could not be loaded (${getErrorMessage(error, 'chunk load failed').replace(/\.$/, '')})`)))
  }), [])

  /** Captures every visible registered card, block by block; a failure falls back to the server section. */
  const captureSnapshots = async (ctx: BlockContext, signal: AbortSignal): Promise<{ snapshots: BlockSnapshot[]; flags: Map<string, string> }> => {
    const nextFlags = new Map<string, string>()
    // An Audit report renders from the archive only and takes no snapshots.
    if (draft.definition.base_profile === 'audit') return { snapshots: [], flags: nextFlags }
    if (cache.current.report !== ctx.report) cache.current = { report: ctx.report, entries: new Map() }
    const cards = draft.definition.blocks.filter(block => !block.hidden && registeredBlock(block.block))
    const captured: CapturedSnapshot[] = []
    let pixelsUsed = 0
    for (const [index, block] of cards.entries()) {
      if (signal.aborted) throw new CaptureCancelledError()
      setProgress({ index: index + 1, total: cards.length, label: draftBlockName(block) })
      const registered = registeredBlock(block.block)!
      const key = snapshotCacheKey(block, ctx)
      let snapshot = cache.current.entries.get(key)
      if (!snapshot) {
        const view = registered.pickView(block.view)
        if (!registered.available(ctx)) {
          nextFlags.set(block.id, 'this run has nothing for the card')
          continue
        }
        try {
          const options: SnapshotOptions = { signal, pixelBudget: REPORT_LIMITS.figurePixelsPerRequest - pixelsUsed }
          const taken = registered.loadStage ? await runOnStage(registered, view, ctx, options) : await registered.snapshot(ctx, view, null, options)
          snapshot = cleanSnapshotText({ ref: block.id, ...taken })
          cache.current.entries.set(key, snapshot)
        } catch (reason) {
          if (isCancel(reason) || signal.aborted) throw new CaptureCancelledError()
          nextFlags.set(block.id, getErrorMessage(reason, 'the card could not be captured').replace(/\.$/, ''))
          continue
        }
      }
      const withRef = { ...snapshot, ref: block.id }
      const pixels = snapshotPixels(withRef)
      pixelsUsed += pixels
      captured.push({ snapshot: withRef, pixels })
    }
    const { snapshots, dropped } = fitSnapshotsToRequest(captured)
    for (const [ref, reason] of dropped) nextFlags.set(ref, reason)
    return { snapshots, flags: nextFlags }
  }

  const compose = async (format: ComposeFormat) => {
    if (busy) return
    setError('')
    setStatus('')
    setRetry(null)
    const ctx = getContext()
    // Text the run supplied (a BOM in a transaction name) never fails the request.
    const { definition, dropped: droppedEntries } = withoutEmptyViewEntries(cleanSnapshotText(draftToDefinition(draft.definition, ctx)))
    const problem = definitionProblem(definition)
    if (problem) {
      setError(problem)
      return
    }
    const abort = new AbortController()
    abortRef.current = abort
    setBusy(format)
    let posted = false
    try {
      const { snapshots, flags: nextFlags } = await captureSnapshots(ctx, abort.signal)
      setFlags(nextFlags)
      setProgress(null)
      setStatus(format === 'html' ? 'Composing the preview…' : `Composing the ${FORMAT_NAMES[format]} file…`)
      posted = true
      const { blob, filename } = await composeReport(testId, format, { definition, snapshots, time_zone: ctx.timeZone }, { comparisonId: ctx.comparisonId, signal: abort.signal })
      const droppedNote = droppedEntries ? ` ${droppedEntries} ${droppedEntries === 1 ? 'name' : 'names'} made only of characters a report cannot hold ${droppedEntries === 1 ? 'was' : 'were'} left out of the saved views.` : ''
      if (format === 'html') {
        setPreviewHtml(await blob.text())
        setStatus(`${nextFlags.size ? `Preview ready. ${nextFlags.size} ${nextFlags.size === 1 ? 'block uses' : 'blocks use'} the server section instead: see the flags in the list.` : 'Preview ready.'}${droppedNote}`)
      } else {
        const outcome = await downloadBlob(blob, filename)
        setStatus(`${outcome === 'cancelled' ? 'Download cancelled.' : `${FORMAT_NAMES[format]} file downloaded.`}${droppedNote}`)
      }
    } catch (reason) {
      if (isCancel(reason) || abort.signal.aborted) {
        setStatus(posted
          ? 'Cancelled. The report had already been sent to be composed; nothing was shown or downloaded.'
          : 'Capture cancelled. Nothing was sent.')
      } else {
        setError(getErrorMessage(reason, 'The report could not be composed.'))
        if (reason instanceof ComposeBusyError) {
          // Offer the same request again once the server's wait is over.
          const until = Date.now() + reason.retryAfterSeconds * 1000
          setRetry({ format, until, ready: false })
          window.setTimeout(() => setRetry(current => (current?.until === until ? { ...current, ready: true } : current)), reason.retryAfterSeconds * 1000)
        }
      }
    } finally {
      if (abortRef.current === abort) abortRef.current = null
      setBusy('')
      setProgress(null)
    }
  }

  const blocks = draft.definition.blocks
  const audit = draft.definition.base_profile === 'audit'
  return (
    <DialogLayer className="report-builder-dialog-layer">
      <div ref={dialogRef} className="report-builder-overlay" role="dialog" aria-modal="true" aria-label="Report builder" data-testid="report-builder">
        <div className="report-toolbar rb-toolbar">
          <div className="report-toolbar-left">
            <button ref={closeRef} type="button" className="btn btn-secondary" onClick={close}>Close</button>
            <span className="report-toolbar-title">Build a report · {testName}</span>
          </div>
          <div className="report-toolbar-right">
            <button type="button" className="btn btn-secondary" onClick={() => void compose('html')} disabled={Boolean(busy)}>
              {busy === 'html' ? 'Previewing…' : 'Preview'}
            </button>
            <button type="button" className="btn btn-secondary" onClick={() => void compose('docx')} disabled={Boolean(busy)}>
              {busy === 'docx' ? 'Preparing Word…' : 'Download Word'}
            </button>
            <button type="button" className="btn btn-primary" onClick={() => void compose('pdf')} disabled={Boolean(busy)}>
              {busy === 'pdf' ? 'Preparing PDF…' : 'Download PDF'}
            </button>
          </div>
        </div>
        <div className="rb-body">
          <aside className="rb-side" aria-label="Report outline">
            <label className="rb-start">
              Start from
              <select value={startFrom} disabled={Boolean(busy)} onChange={event => void applyStart(event.currentTarget.value)}>
                <option value="" disabled>Choose…</option>
                <option value={LIVE} disabled={liveBlocks.length === 0}>Exactly what I see ({sectionLabel})</option>
                {(templates ?? []).map(template => <option key={template.id} value={template.id}>{template.name}</option>)}
              </select>
            </label>
            {templatesError && <p className="rb-muted" role="alert">{templatesError}</p>}
            {!liveBlocks.length && <p className="rb-muted">The {sectionLabel} section has no cards that can be captured yet; start from a template, or add cards from the Performance section.</p>}
            <p className="rb-muted">
              {BASE_PROFILE_LABELS[draft.definition.base_profile]} base · {blocks.length} of {REPORT_LIMITS.blocks} blocks
              {pageCount !== null && <> · about {pageCount} {pageCount === 1 ? 'page' : 'pages'}</>}
            </p>
            {audit && <p className="rb-muted" role="note">An Audit report renders from the archive only: cards are drawn from their server sections, and “Add to report” is not offered on the page.</p>}
            <ReportBuilderTray
              blocks={blocks}
              flags={flags}
              audit={audit}
              disabled={Boolean(busy)}
              onMove={draft.move}
              onUpdate={draft.update}
              onRemove={draft.remove}
            />
          </aside>
          <section className="rb-preview" aria-label="Report preview">
            <div className="rb-status" role="status" aria-live="polite">
              {progress ? `Capturing ${progress.index} of ${progress.total}: ${progress.label}…` : status}
            </div>
            {busy && (
              <button type="button" className="btn btn-secondary btn-sm" onClick={() => abortRef.current?.abort()}>Cancel</button>
            )}
            {error && <p className="report-status report-error" role="alert">{error}</p>}
            {retry && !busy && (
              <button type="button" className="btn btn-secondary btn-sm" disabled={!retry.ready} onClick={() => void compose(retry.format)}>
                {retry.ready ? 'Try again' : 'Try again (waiting…)'}
              </button>
            )}
            {previewHtml ? (
              <iframe ref={frameRef} className="rb-preview-frame" title="Report preview" sandbox="allow-same-origin" srcDoc={previewHtml} />
            ) : (
              <p className="rb-muted">Choose Preview to see the report as it will be exported. The preview, the PDF and the Word file come from the same request.</p>
            )}
          </section>
        </div>
        {stage && (
          <BlockStage key={stage.key} onReady={stage.onReady} onError={stage.onError}>
            <stage.Stage ctx={stage.ctx} view={stage.view} />
          </BlockStage>
        )}
      </div>
    </DialogLayer>
  )
}
