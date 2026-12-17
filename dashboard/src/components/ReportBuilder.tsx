import { useCallback, useEffect, useId, useMemo, useRef, useState, type ComponentType, type FormEvent } from 'react'

import type { ReportLens } from '../appRouting'
import { useModalDialog } from '../hooks/useModalDialog'
import { useNavigationGuard, useNavigationGuardRunner, type NavigationGuard } from '../hooks/NavigationGuardProvider'
import type { ReportAnnotations } from '../types'
import { getErrorMessage } from '../utils/errorUtils'
import { downloadBlob } from '../utils/fileUtils'
import BlockStage from './runReport/blocks/BlockStage'
import { createReportTemplate, deleteReportTemplate, isNotFound, isRevisionConflict, listReportDefinitions, updateReportTemplate } from '../hooks/api/useReportDefinitionsApi'
import { flushReportDraft, MAX_DRAFT_NAME_BYTES, MAX_HEADER_UNIT_BYTES, readReportDraft, readReportDraftSync, useReportDraft, useReportDraftPersistence, type DraftBaseProfile, type DraftSyncState, type ReportDraft } from './runReport/blocks/draftStore'
import { registeredBlock } from './runReport/blocks/registry'
import { CaptureCancelledError, STAGE_TIMEOUT_MS } from './runReport/blocks/stageWait'
import { cleanSnapshotText } from './runReport/blocks/snapshotText'
import { REPORT_LIMITS, type BlockContext, type BlockSnapshot, type ReportBlock, type ReportDefinition, type ReportTemplate, type SnapshotOptions } from './runReport/blocks/types'
import {
  BASE_PROFILE_LABELS,
  blocksWithoutData,
  definitionProblem,
  definitionToDraft,
  draftBlockName,
  draftToDefinition,
  fitSnapshotsToRequest,
  liveDraft,
  relativeWindowsOnly,
  snapshotCacheKey,
  snapshotPixels,
  withoutEmptyViewEntries,
  type CapturedSnapshot,
  type LiveBlock,
} from './runReport/builder/builderModel'
import { commentaryFields, placeCommentary, type CommentaryField, type ReportCommentary } from './runReport/builder/commentaryModel'
import { useConfluenceApi } from '../hooks/api/useConfluenceApi'
import { composeReport, ComposeBusyError, type ComposeFormat } from './runReport/builder/reportBuilderApi'
import { BlockCommentary, CommentaryHeader } from './runReport/builder/ReportCommentaryFields'
import ReportBuilderConfluencePublish from './runReport/builder/ReportBuilderConfluencePublish'
import { useReportCommentary } from './runReport/builder/useReportCommentary'
import ReportBlockPicker from './runReport/builder/ReportBlockPicker'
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
  /**
   * The audience whose commentary opens (the page's, from "Edit commentary").
   * Without it the commentary opens on the draft's base once the draft is read.
   */
  commentaryLens?: ReportLens
  /** The section the page is showing ("Performance"). */
  sectionLabel: string
  /** The section's registered cards, with the views they are showing ("Exactly what I see"). */
  liveBlocks: readonly LiveBlock[]
  /** What the page has worked out, read when a capture starts. */
  getContext: () => BlockContext
  /** An editor of the run's project: saves the draft, templates and commentary. A viewer builds and exports only. */
  canSave: boolean
  /**
   * May change the analyst assessment (the reviewer's sign-off permission);
   * without it the builder shows the assessment read-only.
   */
  canEditAssessment?: boolean
  /** The commentary of an audience was saved here (the page shows the saved text). */
  onAnnotationsSaved?: (annotations: ReportAnnotations, profile: ReportLens) => void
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

/** What the preview renders: static printable HTML, or the offline interactive Light HTML dashboard. */
type PreviewMode = 'html' | 'light_html'

/** What the toolbar composes: a preview, or a file to download. */
type ComposeAction = ComposeFormat | 'html-file' | 'light-html-file'
type DownloadAction = 'html-file' | 'light-html-file' | 'docx' | 'pptx' | 'pdf'

const FORMAT_NAMES: Record<DownloadAction, string> = { 'html-file': 'HTML', 'light-html-file': 'Interactive HTML', pdf: 'PDF', docx: 'Word', pptx: 'PowerPoint' }

/** The downloads the toolbar offers, in its order (PDF last, as the primary action). */
const DOWNLOADS: ReadonlyArray<DownloadAction> = ['html-file', 'light-html-file', 'docx', 'pptx', 'pdf']

/** The draft's save state, as the outline states it. */
function draftStatusText(sync: DraftSyncState): string {
  switch (sync.kind) {
    case 'loading': return 'Loading the saved draft…'
    case 'readonly': return 'Draft not saved: only editors of this project save the run’s draft.'
    case 'saved': return sync.by ? `Saved · last saved by ${sync.by}` : 'Saved'
    case 'pending':
    case 'saving': return 'Saving…'
    case 'conflict': return 'Changed elsewhere — reload'
    case 'error': return `Draft not saved: ${sync.message.replace(/\.$/, '')}.`
    default: return ''
  }
}

const VIEWER_REASON = 'Only editors of this project can save templates and the run’s draft. You can still build, preview and download the report.'

function isCancel(error: unknown): boolean {
  return error instanceof CaptureCancelledError || (error instanceof DOMException && error.name === 'AbortError') || (error instanceof Error && error.name === 'AbortError')
}

function draftLayoutSignature(def: ReportDraft): string {
  return JSON.stringify({
    name: (def.name || '').trim(),
    blocks: def.blocks.filter(b => !b.hidden).map(b => ({ id: b.id, block: b.block, title: (b.title || '').trim(), note: (b.note || '').trim(), view: b.view || null })),
    headerUnit: (def.header_unit || '').trim(),
    baseProfile: def.base_profile,
  })
}

function previewCommentarySignature(c: ReportCommentary): string {
  const comments: Record<string, string> = {}
  for (const key of Object.keys(c.section_comments || {}).sort()) {
    const val = (c.section_comments[key] || '').trim()
    if (val) comments[key] = val
  }
  const findings = (c.findings || [])
    .map(f => ({
      title: (f.title || '').trim(),
      severity: f.severity || 'minor',
      observed: (f.observed || '').trim(),
      evidence: (f.evidence || '').trim(),
      root_cause: (f.root_cause || '').trim(),
      impact: (f.impact || '').trim(),
    }))
    .filter(f => f.title !== '')
  return JSON.stringify({
    title: (c.title || '').trim(),
    prepared_by: (c.prepared_by || '').trim(),
    executive_narrative: (c.executive_narrative || '').trim(),
    verdict_override: (c.verdict_override || '').trim(),
    verdict_explanation: (c.verdict_explanation || '').trim(),
    section_comments: comments,
    findings,
  })
}

/**
 * The report builder (EX3.6): the run's working draft as an outline, a
 * template to start from, and a preview that is the output. Cards are
 * captured block by block on an off-screen stage, then the definition and
 * snapshots go to the compose route; the downloads send the same request.
 */
export default function ReportBuilder({ testId, testName, projectId, lens, commentaryLens, sectionLabel, liveBlocks, getContext, canSave, canEditAssessment = false, onAnnotationsSaved, onClose }: Props) {
  useReportDraftPersistence(testId, canSave)
  const confluenceApi = useConfluenceApi()
  const draft = useReportDraft(testId, lens)
  const [confluenceOpen, setConfluenceOpen] = useState(false)
  const viewerReasonId = useId()
  const commentaryReasonId = useId()
  const dialogRef = useRef<HTMLDivElement>(null)
  const closeRef = useRef<HTMLButtonElement>(null)
  const frameRef = useRef<HTMLIFrameElement>(null)
  const abortRef = useRef<AbortController | null>(null)
  const mountedRef = useRef(true)
  const inFlightRef = useRef(false)
  const composePostedRef = useRef(false)
  const pendingPreviewRefreshRef = useRef<PreviewMode | null>(null)
  const draftDefinitionRef = useRef(draft.definition)
  draftDefinitionRef.current = draft.definition
  const stageKey = useRef(0)
  // One capture per block id, reused while its key (snapshotCacheKey) holds.
  const cache = useRef<{ report: unknown; entries: Map<string, { key: string; snapshot: BlockSnapshot }> }>({ report: undefined, entries: new Map() })
  const [templates, setTemplates] = useState<ReportDefinition[] | null>(null)
  const [projectTemplates, setProjectTemplates] = useState<ReportTemplate[]>([])
  const [templateLimit, setTemplateLimit] = useState<number | null>(null)
  const [templatesError, setTemplatesError] = useState('')
  const [templateBusy, setTemplateBusy] = useState(false)
  const [templateNotice, setTemplateNotice] = useState('')
  const [templateError, setTemplateError] = useState('')
  const [saveName, setSaveName] = useState<string | null>(null)
  const [unavailable, setUnavailable] = useState<ReadonlySet<string>>(new Set())
  const [startFrom, setStartFrom] = useState('')
  const [busy, setBusy] = useState<ComposeAction | 'confluence' | ''>('')
  const [progress, setProgress] = useState<Progress | null>(null)
  const [status, setStatus] = useState('')
  const [error, setError] = useState('')
  const [flags, setFlags] = useState<Map<string, string>>(new Map())
  const [previewHtml, setPreviewHtml] = useState('')
  const [previewMode, setPreviewMode] = useState<PreviewMode>('html')
  const [previewRenderedMode, setPreviewRenderedMode] = useState<PreviewMode>('html')
  const [previewedBlocks, setPreviewedBlocks] = useState<Array<{ id: string; label: string }>>([])
  const [previewLayoutSignature, setPreviewLayoutSignature] = useState('')
  const [previewCommentarySig, setPreviewCommentarySig] = useState<string | null>(null)
  const [pageCount, setPageCount] = useState<number | null>(null)
  const [stage, setStage] = useState<StageRequest | null>(null)
  /** A compose the server turned away (429): offered again once its wait is over. */
  const [retry, setRetry] = useState<{ format: ComposeAction; until: number; ready: boolean } | null>(null)

  // The commentary of one audience (EX6.2), saved through the annotations
  // routes. Its audience is chosen apart from the draft's base: changing it
  // never touches the shared draft. The draft's own audience is edited
  // beside the blocks that print it.
  const [commentaryPopulation] = useState(() => {
    const ctx = getContext()
    return ctx.exportPopulation ?? ctx.population
  })
  const [commentaryAudience, setCommentaryAudience] = useState<DraftBaseProfile | null>(commentaryLens ?? null)
  const commentary = useReportCommentary({ testId, profile: commentaryAudience, population: commentaryPopulation, canSave, onSaved: onAnnotationsSaved })
  const commentaryLoadedRef = useRef(commentary.loaded)
  commentaryLoadedRef.current = commentary.loaded
  const commentaryProfileRef = useRef(commentary.profile)
  commentaryProfileRef.current = commentary.profile
  const base = draft.definition.base_profile
  const placement = useMemo<{ byBlock: Map<string, CommentaryField[]>; unplaced: CommentaryField[] }>(() => (commentaryAudience === base
    ? placeCommentary(draft.definition.blocks, base, commentary.sections)
    // This report prints its base's commentary, not this audience's: nothing sits beside a block.
    : { byBlock: new Map(), unplaced: commentaryFields(commentary.sections) }), [base, commentary.sections, commentaryAudience, draft.definition.blocks])
  const commentaryDirty = useRef(commentary.dirty)
  commentaryDirty.current = commentary.dirty
  const settleCommentary = useRef(commentary.settle)
  settleCommentary.current = commentary.settle
  const navigationGuard = useMemo<NavigationGuard>(() => ({
    id: `report-builder-commentary-${testId}`,
    label: 'Report commentary',
    isDirty: () => commentaryDirty.current,
    save: () => settleCommentary.current(),
    discard: () => undefined,
  }), [testId])
  useNavigationGuard(navigationGuard, commentary.dirty)
  const { runGuarded } = useNavigationGuardRunner()

  const close = useCallback(() => {
    pendingPreviewRefreshRef.current = null
    abortRef.current?.abort()
    onClose()
  }, [onClose])
  // Unsaved commentary is offered for saving before the builder closes.
  const guardedClose = useCallback(() => runGuarded(close), [close, runGuarded])
  useModalDialog({ dialogRef, initialFocusRef: closeRef, onClose: guardedClose })

  /**
   * Saves edited commentary before something that reads it (a compose,
   * another audience), joining a save already in flight; false when it could
   * not be saved.
   */
  const commentarySettled = () => commentary.settle()
  useEffect(() => {
    mountedRef.current = true
    return () => {
      mountedRef.current = false
      pendingPreviewRefreshRef.current = null
      abortRef.current?.abort()
    }
  }, [])

  // A run with no draft yet starts from what the page is showing (once the
  // saved draft, if any, has been read). The store is read here, not the
  // render's copy: persistence is turned on by an effect of this same commit.
  const started = useRef(false)
  useEffect(() => {
    if (started.current || !draft.loaded || readReportDraftSync(testId).kind === 'loading') return
    started.current = true
    if ((readReportDraft(testId)?.blocks.length ?? 0) === 0 && liveBlocks.length > 0) {
      draft.reset(liveDraft(liveBlocks, lens))
      setStartFrom(LIVE)
    }
  }, [draft, lens, liveBlocks, testId])

  // Opened without an audience, the commentary opens on the draft's base,
  // once the stored draft is read: a draft arriving later never replaces
  // commentary being edited.
  useEffect(() => {
    if (commentaryAudience || !draft.loaded || readReportDraftSync(testId).kind === 'loading') return
    setCommentaryAudience(readReportDraft(testId)?.base_profile ?? draft.definition.base_profile)
  }, [commentaryAudience, draft.definition.base_profile, draft.loaded, testId])

  /** Shows another audience's commentary, saving edits to this one first. */
  const changeCommentaryAudience = async (next: DraftBaseProfile) => {
    if (next === commentaryAudience) return
    if (!(await commentarySettled())) {
      setError(`The ${commentaryAudience ? `${BASE_PROFILE_LABELS[commentaryAudience]} ` : ''}commentary could not be saved, so the audience was not changed. Save or reload the commentary first.`)
      return
    }
    setError('')
    setCommentaryAudience(next)
  }
  const clearRenderedPreview = useCallback(() => {
    pendingPreviewRefreshRef.current = null
    setPreviewHtml('')
    setPreviewedBlocks([])
    setPreviewLayoutSignature('')
    setPreviewCommentarySig(null)
    setPreviewRenderedMode('html')
  }, [])

  /** Builds the report on the commentary's audience; its blocks are kept. */
  const buildForCommentaryAudience = () => {
    if (!commentaryAudience || commentaryAudience === base) return
    clearRenderedPreview()
    draft.setBase(commentaryAudience)
    setFlags(new Map())
    setStatus(`This report is now built on the ${BASE_PROFILE_LABELS[commentaryAudience]} base and prints its commentary. Choose Preview to see it.`)
  }

  const loadTemplates = useCallback((signal?: AbortSignal) => listReportDefinitions(projectId, signal)
    .then(response => {
      setTemplates(response.definitions ?? [])
      setProjectTemplates(response.templates ?? [])
      setTemplateLimit(response.template_limit ?? null)
      setTemplatesError('')
    })
    .catch((reason: unknown) => {
      if (!signal?.aborted) setTemplatesError(getErrorMessage(reason, 'The report templates could not be loaded.'))
    }), [projectId])
  useEffect(() => {
    const abort = new AbortController()
    void loadTemplates(abort.signal)
    return () => abort.abort()
  }, [loadTemplates])

  // The preview's length, read from the rendered document (an A4 page per 1.414 widths).
  useEffect(() => {
    const frame = frameRef.current
    if (!frame || !previewHtml || previewRenderedMode === 'light_html') {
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
  }, [previewHtml, previewRenderedMode])

  const applyStart = async (choice: string) => {
    if (!choice) return
    const template = templates?.find(definition => definition.id === choice) ?? projectTemplates.find(saved => saved.definition.id === choice)?.definition
    const label = choice === LIVE ? `exactly what the ${sectionLabel} section shows` : `the ${template?.name ?? choice} template`
    if (draft.definition.blocks.length > 0) {
      const accepted = await confirmAction(`Replace the ${draft.definition.blocks.length} ${draft.definition.blocks.length === 1 ? 'block' : 'blocks'} in this report with ${label}? Titles and notes you added are lost.`, { title: 'Replace the report blocks', confirmLabel: 'Replace blocks' })
      if (!accepted) return
    }
    if (choice === LIVE) {
      draft.reset(liveDraft(liveBlocks, lens))
      setUnavailable(new Set())
    } else if (template) {
      const next = definitionToDraft(template)
      draft.reset(next)
      // A template made on another run may hold cards this run has nothing for.
      setUnavailable(blocksWithoutData(next.blocks, getContext()))
    } else return
    setStartFrom(choice)
    setTemplateNotice('')
    setTemplateError('')
    setFlags(new Map())
    clearRenderedPreview()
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
  const captureSnapshots = async (draftDef: ReportDraft, ctx: BlockContext, signal: AbortSignal): Promise<{ snapshots: BlockSnapshot[]; flags: Map<string, string> }> => {
    const nextFlags = new Map<string, string>()
    // An Audit report renders from the archive only and takes no snapshots.
    if (draftDef.base_profile === 'audit') return { snapshots: [], flags: nextFlags }
    if (cache.current.report !== ctx.report) cache.current = { report: ctx.report, entries: new Map() }
    const cards = draftDef.blocks.filter(block => !block.hidden && registeredBlock(block.block))
    const captured: CapturedSnapshot[] = []
    let pixelsUsed = 0
    for (const [index, block] of cards.entries()) {
      if (signal.aborted) throw new CaptureCancelledError()
      setProgress({ index: index + 1, total: cards.length, label: draftBlockName(block) })
      const registered = registeredBlock(block.block)!
      const key = snapshotCacheKey(block, ctx)
      const cached = cache.current.entries.get(block.id)
      let snapshot = cached?.key === key ? cached.snapshot : undefined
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
          cache.current.entries.set(block.id, { key, snapshot })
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

  const currentLayoutSignature = useMemo(() => draftLayoutSignature(draft.definition), [draft.definition])

  const previewOutOfDate = useMemo(() => {
    if (!previewHtml || busy || previewLayoutSignature === '') return false
    if (currentLayoutSignature !== previewLayoutSignature) return true
    if (commentary.loaded && commentary.profile === draft.definition.base_profile && previewCommentarySig !== null) {
      return previewCommentarySignature(commentary.value) !== previewCommentarySig
    }
    return false
  }, [busy, commentary.loaded, commentary.profile, commentary.value, currentLayoutSignature, draft.definition.base_profile, previewCommentarySig, previewHtml, previewLayoutSignature])

  useEffect(() => {
    if (previewHtml && previewCommentarySig === null && commentary.loaded && !commentary.dirty && commentary.profile === draft.definition.base_profile) {
      setPreviewCommentarySig(previewCommentarySignature(commentary.value))
    }
  }, [commentary.dirty, commentary.loaded, commentary.profile, commentary.value, draft.definition.base_profile, previewCommentarySig, previewHtml])

  useEffect(() => {
    if (previewHtml && !draft.definition.blocks.some(b => !b.hidden)) {
      const removedFromPreview = pendingPreviewRefreshRef.current !== null
      clearRenderedPreview()
      setStatus(removedFromPreview ? 'All sections removed from the preview.' : '')
    }
  }, [clearRenderedPreview, draft.definition.blocks, previewHtml])

  const restoreRenderedPreview = useCallback((syncMode: boolean) => {
    if (!previewHtml) return
    if (syncMode) setPreviewMode(previewRenderedMode)
    if (previewRenderedMode === 'light_html') {
      frameRef.current?.contentWindow?.postMessage({ type: 'apexload:reset-remove-buttons' }, '*')
    }
  }, [previewHtml, previewRenderedMode])

  const compose = async (action: ComposeAction) => {
    if (busy || inFlightRef.current) return
    const format: ComposeFormat = action === 'html-file' ? 'html' : action === 'light-html-file' ? 'light_html' : action
    const isPreview = action === 'html' || action === 'light_html'
    const abort = new AbortController()
    abortRef.current = abort
    inFlightRef.current = true
    composePostedRef.current = false
    setBusy(action)
    setError('')
    setStatus('')
    setRetry(null)
    let posted = false
    try {
      // The report prints the saved commentary: edits are saved before it is composed.
      if (!(await commentarySettled())) {
        if (!mountedRef.current) return
        restoreRenderedPreview(isPreview)
        setError('The commentary could not be saved, so nothing was composed. See the commentary above the outline.')
        return
      }
      if (!mountedRef.current || abort.signal.aborted) {
        if (mountedRef.current) {
          restoreRenderedPreview(isPreview)
          setStatus('Capture cancelled. Nothing was sent.')
        }
        return
      }
      const ctx = getContext()
      const latestDraftDef = draftDefinitionRef.current
      // Text the run supplied (a BOM in a transaction name) never fails the request.
      const { definition, dropped: droppedEntries } = withoutEmptyViewEntries(cleanSnapshotText(draftToDefinition(latestDraftDef, ctx)))
      const problem = definitionProblem(definition)
      if (problem) {
        restoreRenderedPreview(isPreview)
        setError(problem)
        return
      }
      const renderedLayoutSig = draftLayoutSignature(latestDraftDef)
      const renderedBlocksSnapshot = definition.blocks.filter(b => !b.hidden).map(b => ({ id: b.id, label: draftBlockName(b) }))
      const { snapshots, flags: nextFlags } = await captureSnapshots(latestDraftDef, ctx, abort.signal)
      if (!mountedRef.current || abort.signal.aborted) {
        if (mountedRef.current) {
          restoreRenderedPreview(isPreview)
          setStatus('Capture cancelled. Nothing was sent.')
        }
        return
      }
      setFlags(nextFlags)
      setProgress(null)
      setStatus(isPreview ? 'Composing the preview…' : `Composing the ${FORMAT_NAMES[action as DownloadAction]} file…`)
      posted = true
      composePostedRef.current = true
      const { blob, filename } = await composeReport(
        testId,
        format,
        { definition, snapshots, time_zone: ctx.timeZone },
        { preview: action === 'light_html', comparisonId: ctx.comparisonId, ...(ctx.intervalScope || {}), signal: abort.signal },
      )
      if (!mountedRef.current || abort.signal.aborted) {
        if (mountedRef.current) {
          restoreRenderedPreview(isPreview)
          setStatus('Cancelled. The report had already been sent to be composed; nothing was shown or downloaded.')
        }
        return
      }
      const droppedNote = droppedEntries ? ` ${droppedEntries} ${droppedEntries === 1 ? 'name' : 'names'} made only of characters a report cannot hold ${droppedEntries === 1 ? 'was' : 'were'} left out of the saved views.` : ''
      if (isPreview) {
        const htmlText = await blob.text()
        if (!mountedRef.current || abort.signal.aborted) return
        setPreviewHtml(htmlText)
        setPreviewRenderedMode(action)
        setPreviewedBlocks(renderedBlocksSnapshot)
        setPreviewLayoutSignature(renderedLayoutSig)
        setPreviewCommentarySig(
          commentaryLoadedRef.current && commentaryProfileRef.current === latestDraftDef.base_profile
            ? previewCommentarySignature(commentary.getLatestValue())
            : null,
        )
        setStatus(`${nextFlags.size ? `Preview ready. ${nextFlags.size} ${nextFlags.size === 1 ? 'block uses' : 'blocks use'} the server section instead: see the flags in the list.` : 'Preview ready.'}${droppedNote}`)
      } else {
        const outcome = await downloadBlob(blob, filename)
        if (!mountedRef.current) return
        setStatus(`${outcome === 'cancelled' ? 'Download cancelled.' : `${FORMAT_NAMES[action as DownloadAction]} file downloaded.`}${droppedNote}`)
      }
    } catch (reason) {
      if (!mountedRef.current) return
      restoreRenderedPreview(isPreview)
      if (isCancel(reason) || abort.signal.aborted) {
        setStatus(posted
          ? 'Cancelled. The report had already been sent to be composed; nothing was shown or downloaded.'
          : 'Capture cancelled. Nothing was sent.')
      } else {
        setError(getErrorMessage(reason, 'The report could not be composed.'))
        if (reason instanceof ComposeBusyError) {
          // Offer the same request again once the server's wait is over.
          const until = Date.now() + reason.retryAfterSeconds * 1000
          setRetry({ format: action, until, ready: false })
          window.setTimeout(() => {
            if (!mountedRef.current) return
            setRetry(current => (current?.until === until ? { ...current, ready: true } : current))
          }, reason.retryAfterSeconds * 1000)
        }
      }
    } finally {
      inFlightRef.current = false
      if (abortRef.current === abort) {
        abortRef.current = null
        composePostedRef.current = false
      }
      if (mountedRef.current) {
        setBusy('')
        setProgress(null)
      }
    }
  }
  const composeRef = useRef(compose)
  composeRef.current = compose

  const removeBlockFromPreview = useCallback((blockId: string) => {
    if (!draft.definition.blocks.some(block => block.id === blockId)) {
      if (previewHtml) {
        if (!draft.definition.blocks.some(block => !block.hidden)) {
          clearRenderedPreview()
          setStatus('All sections removed from the preview.')
        } else {
          pendingPreviewRefreshRef.current = previewRenderedMode
          if (!busy && !commentary.saving) {
            pendingPreviewRefreshRef.current = null
            void composeRef.current(previewRenderedMode)
          }
        }
      }
      return
    }
    // Only abort an in-flight preview capture before its HTTP request hits
    // the server (acquireComposeActor); otherwise queue one clean refresh once
    // the active compose/export finishes so rapid clicks never trigger 429s.
    if ((busy === 'html' || busy === 'light_html') && !composePostedRef.current) {
      abortRef.current?.abort()
    }
    pendingPreviewRefreshRef.current = previewHtml ? previewRenderedMode : null
    draft.remove(blockId)
  }, [busy, clearRenderedPreview, commentary.saving, draft, previewHtml, previewRenderedMode])

  useEffect(() => {
    const refreshMode = pendingPreviewRefreshRef.current
    if (!refreshMode || Boolean(busy) || commentary.saving) return
    pendingPreviewRefreshRef.current = null
    if (!draft.definition.blocks.some(block => !block.hidden)) {
      clearRenderedPreview()
      setStatus('All sections removed from the preview.')
      return
    }
    void composeRef.current(refreshMode)
  }, [busy, clearRenderedPreview, commentary.saving, draft.definition.blocks])

  useEffect(() => {
    const onMessage = (event: MessageEvent<unknown>) => {
      const frameWindow = frameRef.current?.contentWindow
      if (!frameWindow || event.source !== frameWindow) return
      if (typeof event.data !== 'object' || event.data === null) return
      const payload = event.data as { type?: unknown; blockId?: unknown }
      if (payload.type === 'apexload:remove-block' && typeof payload.blockId === 'string') {
        removeBlockFromPreview(payload.blockId)
      }
    }
    window.addEventListener('message', onMessage)
    return () => window.removeEventListener('message', onMessage)
  }, [removeBlockFromPreview])

  const publishToConfluence = async (connectionId: string, options: { includeCharts: boolean; includeLightHtml: boolean }) => {
    if (busy || inFlightRef.current) return null
    const abort = new AbortController()
    abortRef.current = abort
    inFlightRef.current = true
    setBusy('confluence')
    setError('')
    setStatus('')
    let posted = false
    try {
      if (!(await commentarySettled())) {
        if (!mountedRef.current || abort.signal.aborted) {
          if (mountedRef.current) setStatus('Capture cancelled. Nothing was sent.')
          return null
        }
        throw new Error('The commentary could not be saved before publishing to Confluence.')
      }
      if (!mountedRef.current || abort.signal.aborted) {
        if (mountedRef.current) setStatus('Capture cancelled. Nothing was sent.')
        return null
      }
      const ctx = getContext()
      const latestDraftDef = draftDefinitionRef.current
      const { definition } = withoutEmptyViewEntries(cleanSnapshotText(draftToDefinition(latestDraftDef, ctx)))
      const problem = definitionProblem(definition)
      if (problem) {
        throw new Error(problem)
      }
      const { snapshots, flags: nextFlags } = await captureSnapshots(latestDraftDef, ctx, abort.signal)
      if (!mountedRef.current || abort.signal.aborted) {
        if (mountedRef.current) setStatus('Capture cancelled. Nothing was sent.')
        return null
      }
      setFlags(nextFlags)
      setProgress(null)
      setStatus('Publishing report to Confluence…')
      posted = true
      const response = await confluenceApi.publishComposedReportToConfluence(
        testId,
        {
          connection_id: connectionId,
          definition,
          snapshots,
          time_zone: ctx.timeZone,
          comparison_id: ctx.comparisonId,
          include_charts: options.includeCharts,
          ...(options.includeLightHtml ? { include_light_html: true } : {}),
        },
        {
          signal: abort.signal,
          population: ctx.exportPopulation ?? ctx.population,
          ...(ctx.intervalScope || {}),
        },
      )
      if (!mountedRef.current || abort.signal.aborted) {
        if (mountedRef.current) setStatus('Cancelled. The report had already been sent to Confluence.')
        return null
      }
      setStatus('Published report to Confluence.')
      return response.publication
    } catch (cause) {
      if (isCancel(cause) || abort.signal.aborted) {
        if (mountedRef.current) {
          setStatus(posted
            ? 'Cancelled. The report had already been sent to Confluence.'
            : 'Capture cancelled. Nothing was sent.')
        }
        return null
      }
      if (mountedRef.current) setStatus('')
      throw cause
    } finally {
      inFlightRef.current = false
      if (abortRef.current === abort) abortRef.current = null
      if (mountedRef.current) {
        setBusy('')
        setProgress(null)
      }
    }
  }

  /** The draft as a template: relative windows only, text the route takes. */
  const templateDefinition = () => {
    const { definition } = withoutEmptyViewEntries(cleanSnapshotText(draftToDefinition(draft.definition, getContext())))
    return relativeWindowsOnly(definition)
  }
  const widenedNote = (widened: number) => widened
    ? ` ${widened} zoomed ${widened === 1 ? 'window was' : 'windows were'} saved as the full run: a template keeps relative windows only, because another run’s times differ.`
    : ''

  const saveAsTemplate = async (event: FormEvent) => {
    event.preventDefault()
    const name = (saveName ?? '').trim()
    if (!canSave || templateBusy) return
    if (!name) {
      setTemplateError('Name the template first.')
      return
    }
    const { definition, widened } = templateDefinition()
    const problem = definitionProblem(definition)
    if (problem) {
      setTemplateError(problem)
      return
    }
    setTemplateBusy(true)
    setTemplateError('')
    setTemplateNotice('')
    try {
      const saved = await createReportTemplate(projectId, { ...definition, name })
      setProjectTemplates(current => [...current, saved].sort((a, b) => a.definition.name.localeCompare(b.definition.name)))
      setStartFrom(saved.definition.id)
      setSaveName(null)
      draft.reset({ ...draft.definition, name: saved.definition.name })
      setTemplateNotice(`Saved as the “${saved.definition.name}” template.${widenedNote(widened)}`)
    } catch (reason) {
      setTemplateError(getErrorMessage(reason, 'The template could not be saved.'))
    } finally {
      setTemplateBusy(false)
    }
  }

  const selectedTemplate = projectTemplates.find(saved => saved.definition.id === startFrom)
  const updateTemplate = async () => {
    if (!canSave || templateBusy || !selectedTemplate) return
    const { definition, widened } = templateDefinition()
    const problem = definitionProblem(definition)
    if (problem) {
      setTemplateError(problem)
      return
    }
    setTemplateBusy(true)
    setTemplateError('')
    setTemplateNotice('')
    try {
      const name = draft.definition.name.trim() || selectedTemplate.definition.name
      const saved = await updateReportTemplate(projectId, selectedTemplate.definition.id, { ...definition, name }, selectedTemplate.revision)
      setProjectTemplates(current => current.map(item => item.definition.id === saved.definition.id ? saved : item))
      setTemplateNotice(`Updated the “${saved.definition.name}” template.${widenedNote(widened)}`)
    } catch (reason) {
      if (isRevisionConflict(reason)) {
        setTemplateError(`The “${selectedTemplate.definition.name}” template was changed by someone else since it was loaded. The list has been reloaded: choose the template again to see their version, or save yours as a new template.`)
        void loadTemplates()
      } else {
        setTemplateError(getErrorMessage(reason, 'The template could not be updated.'))
      }
    } finally {
      setTemplateBusy(false)
    }
  }

  const deleteTemplate = async () => {
    if (!canSave || templateBusy || !selectedTemplate) return
    const name = selectedTemplate.definition.name
    const accepted = await confirmAction(`Delete the “${name}” template for everyone on this project? This report keeps its blocks; only the saved template goes.`, { title: 'Delete the template', confirmLabel: 'Delete template' })
    if (!accepted) return
    setTemplateBusy(true)
    setTemplateError('')
    setTemplateNotice('')
    const forget = () => {
      setProjectTemplates(current => current.filter(item => item.definition.id !== selectedTemplate.definition.id))
      setStartFrom('')
    }
    try {
      await deleteReportTemplate(projectId, selectedTemplate.definition.id, selectedTemplate.revision)
      forget()
      setTemplateNotice(`Deleted the “${name}” template.`)
    } catch (reason) {
      if (isNotFound(reason)) {
        forget()
        setTemplateNotice(`The “${name}” template had already been deleted.`)
      } else if (isRevisionConflict(reason)) {
        setTemplateError(`The “${name}” template was changed by someone else since it was loaded. The list has been reloaded: choose it again before deleting it.`)
        void loadTemplates()
      } else {
        setTemplateError(getErrorMessage(reason, 'The template could not be deleted.'))
      }
    } finally {
      setTemplateBusy(false)
    }
  }

  const reloadDraft = async () => {
    const accepted = await confirmAction('Replace this report with the draft saved elsewhere? The changes made here since are lost.', { title: 'Reload the saved draft', confirmLabel: 'Reload draft' })
    if (!accepted) return
    setFlags(new Map())
    setUnavailable(new Set())
    clearRenderedPreview()
    await draft.reload()
  }
  const overwriteDraft = async () => {
    const accepted = await confirmAction('Save this report over the draft saved elsewhere? The changes saved there are lost.', { title: 'Overwrite the saved draft', confirmLabel: 'Overwrite draft' })
    if (accepted) await draft.overwrite()
  }
  const addBlockFromCatalog = (blockId: string) => {
    const live = liveBlocks.find(item => item.block === blockId)
    const reg = registeredBlock(blockId)
    const view = live?.view ?? (reg ? reg.defaultView : undefined)
    const result = draft.add(blockId, view)
    if (result.ok) {
      clearRenderedPreview()
      if (reg && !reg.available(getContext())) {
        setUnavailable(current => new Set([...current, result.id]))
      }
    }
    return result
  }

  const blocks = draft.definition.blocks
  const audit = draft.definition.base_profile === 'audit'
  // A compose waits for a commentary save in flight; it is not started beside one.
  const composeDisabled = Boolean(busy) || commentary.saving
  const atTemplateLimit = templateLimit !== null && projectTemplates.length >= templateLimit
  const sync = draft.sync
  return (
    <DialogLayer className="report-builder-dialog-layer">
      <div ref={dialogRef} className="report-builder-overlay" role="dialog" aria-modal="true" aria-label="Report builder" data-testid="report-builder">
        <div className="report-toolbar rb-toolbar">
          <div className="report-toolbar-left">
            <button ref={closeRef} type="button" className="btn btn-secondary" onClick={guardedClose}>Close</button>
            <span className="report-toolbar-title">Build a report · {testName}</span>
          </div>
          <div className="report-toolbar-right">
            <button type="button" className="btn btn-secondary" onClick={() => void compose(previewMode)} disabled={composeDisabled}>
              {busy === 'html' || busy === 'light_html' ? 'Previewing…' : 'Preview'}
            </button>
            <button
              type="button"
              className="btn btn-secondary"
              onClick={() => {
                if (previewRenderedMode === 'light_html') {
                  frameRef.current?.contentWindow?.postMessage({ type: 'apexload:print' }, '*')
                } else {
                  frameRef.current?.contentWindow?.print()
                }
              }}
              disabled={Boolean(busy) || !previewHtml}
              title="Print the preview as shown, or save it as a PDF with your browser. Choose Preview again after changes."
            >
              Print
            </button>
            {DOWNLOADS.map(action => (
              <button key={action} type="button" className={`btn ${action === 'pdf' ? 'btn-primary' : 'btn-secondary'}`} onClick={() => void compose(action)} disabled={composeDisabled}>
                {busy === action ? `Preparing ${FORMAT_NAMES[action]}…` : `Download ${FORMAT_NAMES[action]}`}
              </button>
            ))}
            {canSave && (
              <button type="button" className="btn btn-secondary" onClick={() => setConfluenceOpen(open => !open)} disabled={composeDisabled}>
                Publish to Confluence
              </button>
            )}
          </div>
        </div>
        <div className="rb-body">
          <aside className="rb-side" aria-label="Report outline">
            <label className="rb-start">
              Start from
              <select value={startFrom} disabled={Boolean(busy) || templateBusy} onChange={event => void applyStart(event.currentTarget.value)}>
                <option value="" disabled>Choose…</option>
                <option value={LIVE} disabled={liveBlocks.length === 0}>Exactly what I see ({sectionLabel})</option>
                <optgroup label="Built-in">
                  {(templates ?? []).map(template => <option key={template.id} value={template.id}>{template.name}</option>)}
                </optgroup>
                {projectTemplates.length > 0 && (
                  <optgroup label="This project’s templates">
                    {projectTemplates.map(saved => <option key={saved.definition.id} value={saved.definition.id}>{saved.definition.name}</option>)}
                  </optgroup>
                )}
              </select>
            </label>
            {templatesError && <p className="rb-muted" role="alert">{templatesError}</p>}
            <div className="rb-templates">
              {saveName === null ? (
                <button type="button" className="btn btn-secondary btn-sm" disabled={!canSave || templateBusy || Boolean(busy) || atTemplateLimit} aria-describedby={canSave ? undefined : viewerReasonId} onClick={() => { setSaveName(draft.definition.name); setTemplateError(''); setTemplateNotice('') }}>
                  Save as template
                </button>
              ) : (
                <form className="rb-template-form" onSubmit={event => void saveAsTemplate(event)}>
                  <label>
                    Template name
                    <input type="text" value={saveName} maxLength={200} disabled={templateBusy} onChange={event => setSaveName(event.currentTarget.value)} />
                  </label>
                  <span className="rb-template-actions">
                    <button type="submit" className="btn btn-primary btn-sm" disabled={templateBusy}>{templateBusy ? 'Saving…' : 'Save template'}</button>
                    <button type="button" className="btn btn-ghost btn-sm" disabled={templateBusy} onClick={() => setSaveName(null)}>Cancel</button>
                  </span>
                </form>
              )}
              {selectedTemplate && saveName === null && (
                <button type="button" className="btn btn-secondary btn-sm" disabled={!canSave || templateBusy || Boolean(busy)} aria-describedby={canSave ? undefined : viewerReasonId} onClick={() => void updateTemplate()}>
                  {templateBusy ? 'Updating…' : `Update template “${selectedTemplate.definition.name}”`}
                </button>
              )}
              {selectedTemplate && saveName === null && (
                <button type="button" className="btn btn-ghost btn-sm" disabled={!canSave || templateBusy || Boolean(busy)} aria-describedby={canSave ? undefined : viewerReasonId} onClick={() => void deleteTemplate()}>
                  Delete template
                </button>
              )}
            </div>
            {!canSave && <p id={viewerReasonId} className="rb-muted" role="note">{VIEWER_REASON}</p>}
            <CommentaryHeader
              commentary={commentary}
              unplaced={placement.unplaced}
              canSave={canSave}
              canEditAssessment={canEditAssessment}
              reportBase={base}
              reasonId={commentaryReasonId}
              audienceDisabled={Boolean(busy)}
              onAudienceChange={next => void changeCommentaryAudience(next)}
              onUseAsBase={buildForCommentaryAudience}
            />
            {canSave && atTemplateLimit && <p className="rb-muted" role="note">This project has {templateLimit} templates, the most it keeps. Delete one before saving another.</p>}
            {templateNotice && <p className="rb-muted" role="status">{templateNotice}</p>}
            {templateError && <p className="rb-error" role="alert">{templateError}</p>}
            {sync.kind !== 'memory' && (
              <div className={`rb-draft-status rb-draft-status--${sync.kind}`} data-testid="report-draft-status">
                <span role="status">{draftStatusText(sync)}</span>
                {sync.kind === 'conflict' && (
                  <span className="rb-template-actions">
                    <button type="button" className="btn btn-secondary btn-sm" onClick={() => void reloadDraft()}>Reload draft</button>
                    <button type="button" className="btn btn-ghost btn-sm" onClick={() => void overwriteDraft()}>Overwrite with mine</button>
                  </span>
                )}
                {sync.kind === 'error' && canSave && (
                  <button type="button" className="btn btn-ghost btn-sm" onClick={() => void flushReportDraft(testId)}>Try saving again</button>
                )}
              </div>
            )}
            {!liveBlocks.length && <p className="rb-muted">The {sectionLabel} section has no cards with data in this run; start from a template, or add cards from another section.</p>}
            <label className="rb-start">
              Report draft name
              <input
                type="text"
                value={draft.definition.name}
                maxLength={MAX_DRAFT_NAME_BYTES}
                placeholder={`${BASE_PROFILE_LABELS[draft.definition.base_profile]} report — ${testName}`}
                disabled={Boolean(busy)}
                onChange={event => draft.setName(event.currentTarget.value)}
              />
            </label>
            <div className="rb-start">
              <label>
                Report header label
                <input
                  type="text"
                  value={draft.definition.header_unit ?? ''}
                  maxLength={MAX_HEADER_UNIT_BYTES}
                  placeholder="Performance Engineering"
                  aria-describedby="report-header-preview"
                  disabled={Boolean(busy)}
                  onChange={event => draft.setHeaderUnit(event.currentTarget.value)}
                />
              </label>
              <span id="report-header-preview" className="rb-header-preview" data-testid="report-header-preview">
                Header: APEX LOAD · {(draft.definition.header_unit?.trim() || 'Performance Engineering').toUpperCase()}
              </span>
            </div>
            <p className="rb-muted">
              {draft.definition.name.trim() ? <><strong>{draft.definition.name.trim()}</strong> · </> : null}
              {BASE_PROFILE_LABELS[draft.definition.base_profile]} base · {blocks.length} of {REPORT_LIMITS.blocks} blocks
              {pageCount !== null && <> · about {pageCount} {pageCount === 1 ? 'page' : 'pages'}</>}
            </p>
            {audit && <p className="rb-muted" role="note">An Audit report renders from the archive only: cards are drawn from their server sections, and “Add to report” is not offered on the page.</p>}
            <ReportBlockPicker
              blocks={blocks}
              blockLimit={REPORT_LIMITS.blocks}
              disabled={Boolean(busy)}
              audit={audit}
              getContext={getContext}
              onAdd={addBlockFromCatalog}
            />
            <ReportBuilderTray
              blocks={blocks}
              flags={flags}
              unavailable={unavailable}
              audit={audit}
              disabled={Boolean(busy)}
              onMove={draft.move}
              onUpdate={draft.update}
              onRemove={draft.remove}
              renderBlockExtra={block => <BlockCommentary fields={placement.byBlock.get(block.id) ?? []} commentary={commentary} canSave={canSave} canEditAssessment={canEditAssessment} reasonId={commentaryReasonId} />}
            />
          </aside>
          <section className="rb-preview" aria-label="Report preview">
            <div className="rb-preview-controls">
              <div className="rb-preview-mode-group" role="group" aria-label="Preview format">
                <button
                  type="button"
                  className={`btn btn-sm ${previewMode === 'html' ? 'btn-primary' : 'btn-secondary'}`}
                  aria-pressed={previewMode === 'html'}
                  disabled={composeDisabled}
                  onClick={() => {
                    setPreviewMode('html')
                    if (previewHtml && !composeDisabled) void compose('html')
                  }}
                >
                  Document (printable HTML)
                </button>
                <button
                  type="button"
                  className={`btn btn-sm ${previewMode === 'light_html' ? 'btn-primary' : 'btn-secondary'}`}
                  aria-pressed={previewMode === 'light_html'}
                  disabled={composeDisabled}
                  onClick={() => {
                    setPreviewMode('light_html')
                    if (previewHtml && !composeDisabled) void compose('light_html')
                  }}
                >
                  Interactive dashboard (light HTML)
                </button>
              </div>
            </div>
            {previewHtml && previewedBlocks.some(item => blocks.some(b => b.id === item.id && !b.hidden)) && (
              <div className="rb-preview-sections" aria-label="Sections in preview">
                <span className="rb-muted">Sections in preview:</span>
                {previewedBlocks
                  .filter(item => blocks.some(b => b.id === item.id && !b.hidden))
                  .map(item => (
                    <span key={item.id} className="rb-preview-chip">
                      <span>{item.label}</span>
                      <button
                        type="button"
                        className="rb-preview-chip-remove"
                        aria-label={`Remove ${item.label} from preview`}
                        disabled={composeDisabled}
                        onClick={() => removeBlockFromPreview(item.id)}
                      >
                        ×
                      </button>
                    </span>
                  ))}
              </div>
            )}
            {previewOutOfDate && (
              <p className="rb-muted" role="status">
                Preview out of date — choose Preview to refresh.
              </p>
            )}
            {confluenceOpen && canSave && (
              <ReportBuilderConfluencePublish
                testId={testId}
                disabled={composeDisabled}
                onPublish={publishToConfluence}
                onClose={() => setConfluenceOpen(false)}
              />
            )}
            <div className="rb-status" role="status" aria-live="polite">
              {progress ? `Capturing ${progress.index} of ${progress.total}: ${progress.label}…` : status}
            </div>
            {busy && (
              <button type="button" className="btn btn-secondary btn-sm" onClick={() => { pendingPreviewRefreshRef.current = null; restoreRenderedPreview(false); abortRef.current?.abort() }}>Cancel</button>
            )}
            {error && <p className="rb-error" role="alert">{error}</p>}
            {retry && !busy && (
              <button type="button" className="btn btn-secondary btn-sm" disabled={!retry.ready || commentary.saving} onClick={() => void compose(retry.format)}>
                {retry.ready ? 'Try again' : 'Try again (waiting…)'}
              </button>
            )}
            {/* Interactive Light HTML uses null-origin sandbox (scripts enabled, no same-origin DOM access). */}
            {previewHtml ? (
              <iframe
                ref={frameRef}
                className="rb-preview-frame"
                title="Report preview"
                sandbox={previewRenderedMode === 'light_html' ? 'allow-scripts allow-modals allow-popups allow-popups-to-escape-sandbox' : 'allow-same-origin allow-modals'}
                srcDoc={previewHtml}
              />
            ) : (
              <p className="rb-muted">Choose Preview to see the report as it will be exported (printable Document HTML or self-contained Interactive Light HTML). The preview and downloaded files come from the same request, with the saved commentary.</p>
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
