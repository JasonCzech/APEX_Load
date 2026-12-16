import { MAX_HEADER_UNIT_BYTES, type DraftBaseProfile, type DraftBlock, type ReportDraft } from '../blocks/draftStore'
import { blockLabel, catalogEntry, registeredBlock } from '../blocks/registry'
import { clipNote, clipText, utf8Bytes } from '../blocks/snapshotText'
import { REPORT_LIMITS, type BlockContext, type BlockSnapshot, type ReportBlockRef, type ReportDefinition } from '../blocks/types'

/** The base profiles' names, as the built-in definitions name them. */
export const BASE_PROFILE_LABELS: Record<DraftBaseProfile, string> = { executive: 'Executive', engineer: 'Engineer', audit: 'Audit' }

/** A card the page shows, with the view it is showing. */
export interface LiveBlock { block: string; view?: object }

/** Whether a block takes a title and a note (a server-only block states what the archive says). */
export function blockTakesText(block: string): boolean {
  return !catalogEntry(block)?.serverOnly
}

/** Whether a block is captured from the page (a registered card). */
export function blockIsCaptured(block: string): boolean {
  return block.startsWith('card.') && registeredBlock(block) !== undefined
}

/**
 * The definition the compose route receives for a draft: inline (no id), the
 * page's population, each card's view as its definition view. Server-only
 * blocks carry no title or note; text is cut to the route's limits.
 */
export function draftToDefinition(draft: ReportDraft, ctx: Pick<BlockContext, 'population' | 'history' | 'startedAt'> & Partial<BlockContext>): ReportDefinition {
  const blocks: ReportBlockRef[] = draft.blocks.map(block => {
    const ref: ReportBlockRef = { id: block.id, block: block.block }
    const takesText = blockTakesText(block.block)
    const title = block.title?.trim()
    const note = block.note?.trim()
    if (takesText && title) ref.title = clipText(title, REPORT_LIMITS.titleBytes)
    if (takesText && note) ref.note = clipNote(note, REPORT_LIMITS.blockNoteBytes)
    if (block.hidden) ref.hidden = true
    const registered = registeredBlock(block.block)
    if (registered) {
      const view = registered.toDefinitionView(registered.pickView(block.view), ctx as BlockContext)
      if (view) ref.view = view
    }
    return ref
  })
  const headerUnit = draft.header_unit?.trim()
  return {
    // Version 2: population "transaction" is every row as recorded; collapsed Transactions are "script" (EX5).
    schema_version: 2,
    id: '',
    name: draft.name.trim() || BASE_PROFILE_LABELS[draft.base_profile],
    base_profile: draft.base_profile,
    population: ctx.exportPopulation ?? ctx.population,
    ...(headerUnit ? { header_unit: clipText(headerUnit, MAX_HEADER_UNIT_BYTES) } : {}),
    blocks,
  }
}

/** A definition (a built-in template) as draft blocks, each card's view as the page holds it. */
export function definitionToDraft(definition: ReportDefinition): Pick<ReportDraft, 'name' | 'base_profile' | 'header_unit' | 'blocks'> {
  const headerUnit = definition.header_unit?.trim()
  return {
    name: definition.name,
    base_profile: definition.base_profile,
    ...(headerUnit ? { header_unit: headerUnit } : {}),
    blocks: definition.blocks.map(ref => {
      const block: DraftBlock = { id: ref.id, block: ref.block }
      if (ref.title) block.title = ref.title
      if (ref.note) block.note = ref.note
      if (ref.hidden) block.hidden = true
      const registered = registeredBlock(ref.block)
      if (registered && ref.view) block.view = registered.fromDefinitionView(ref.view)
      return block
    }),
  }
}

/**
 * "Exactly what I see": the current section's registered cards, with their
 * live views. An Audit report takes no captured blocks, so the cards go on
 * the Engineer base when the page is on Audit.
 */
export function liveDraft(blocks: readonly LiveBlock[], lens: DraftBaseProfile): Pick<ReportDraft, 'name' | 'base_profile' | 'blocks'> {
  return {
    name: '',
    base_profile: lens === 'audit' ? 'engineer' : lens,
    blocks: blocks
      .filter(live => registeredBlock(live.block))
      .slice(0, REPORT_LIMITS.blocks)
      .map((live, index) => ({ id: `b${index + 1}`, block: live.block, view: registeredBlock(live.block)!.pickView(live.view) })),
  }
}

/**
 * A definition with its view lists' empty entries removed (the compose route
 * refuses one). Cleaning the text can empty a name made only of characters
 * the route refuses; `dropped` counts them, so the builder can say so.
 */
export function withoutEmptyViewEntries(definition: ReportDefinition): { definition: ReportDefinition; dropped: number } {
  let dropped = 0
  const blocks = definition.blocks.map(block => {
    if (!block.view) return block
    const view = { ...block.view }
    for (const key of ['transactions', 'graphs'] as const) {
      const list = view[key]
      if (!list) continue
      const kept = list.filter(entry => entry.trim() !== '')
      dropped += list.length - kept.length
      if (kept.length) view[key] = kept
      else delete view[key]
    }
    if (Object.keys(view).length) return { ...block, view }
    const { view: _empty, ...rest } = block
    void _empty
    return rest
  })
  return { definition: { ...definition, blocks }, dropped }
}

/**
 * A definition fit to keep as a template: a template keeps relative windows
 * only (open decision 2), so a zoomed window becomes the full run; `widened`
 * counts them, so the builder can say so.
 */
export function relativeWindowsOnly(definition: ReportDefinition): { definition: ReportDefinition; widened: number } {
  let widened = 0
  const blocks = definition.blocks.map(block => {
    if (block.view?.window?.mode !== 'absolute') return block
    widened += 1
    return { ...block, view: { ...block.view, window: { mode: 'full' as const } } }
  })
  return { definition: { ...definition, blocks }, widened }
}

/** The ids of a draft's captured cards that the run has no data for. */
export function blocksWithoutData(blocks: readonly DraftBlock[], ctx: BlockContext): Set<string> {
  const missing = new Set<string>()
  for (const block of blocks) {
    const registered = registeredBlock(block.block)
    if (registered && !registered.available(ctx)) missing.add(block.id)
  }
  return missing
}

/** Why a definition cannot be composed, or undefined. */
export function definitionProblem(definition: ReportDefinition): string | undefined {
  if (!definition.blocks.length) return 'Add a block to the report first: use "Add to report" on a card, or start from a template.'
  if (!definition.blocks.some(block => !block.hidden)) return 'Every block is hidden. Show at least one block.'
  if (definition.blocks.length > REPORT_LIMITS.blocks) return `A report holds at most ${REPORT_LIMITS.blocks} blocks.`
  return undefined
}

/** A snapshot with the decoded pixels of its figures (captured PNG sizes). */
export interface CapturedSnapshot {
  snapshot: BlockSnapshot
  pixels: number
}

/** A base64 PNG's pixel count, read from its header (0 when it is not a PNG). */
export function pngPixels(pngBase64: string): number {
  try {
    const head = atob(pngBase64.slice(0, 32))
    if (head.slice(1, 4) !== 'PNG' || head.length < 24) return 0
    const word = (at: number) => ((head.charCodeAt(at) << 24) >>> 0) + (head.charCodeAt(at + 1) << 16) + (head.charCodeAt(at + 2) << 8) + head.charCodeAt(at + 3)
    return word(16) * word(20)
  } catch {
    return 0
  }
}

/** The decoded pixels of a snapshot's figures. */
export function snapshotPixels(snapshot: BlockSnapshot): number {
  return (snapshot.figures ?? []).reduce((total, figure) => total + pngPixels(figure.png_b64), 0)
}

function snapshotCells(snapshot: BlockSnapshot): number {
  return (snapshot.tables ?? []).reduce((total, table) => total + table.rows.reduce((sum, row) => sum + row.length, 0), 0)
}

/**
 * The snapshots that fit one request (figures, pixels, table cells and text
 * across every block), in definition order; a block that would overflow is
 * left to its server section and named in `dropped`.
 */
export function fitSnapshotsToRequest(captured: readonly CapturedSnapshot[]): { snapshots: BlockSnapshot[]; dropped: Map<string, string> } {
  const snapshots: BlockSnapshot[] = []
  const dropped = new Map<string, string>()
  let figures = 0
  let pixels = 0
  let cells = 0
  let text = 0
  for (const { snapshot, pixels: own } of captured) {
    const nextFigures = figures + (snapshot.figures?.length ?? 0)
    const nextPixels = pixels + own
    const nextCells = cells + snapshotCells(snapshot)
    const nextText = text + utf8Bytes(JSON.stringify({ ...snapshot, figures: (snapshot.figures ?? []).map(figure => ({ ...figure, png_b64: '' })) }))
    const reason = nextFigures > REPORT_LIMITS.figuresPerRequest ? `the report already holds ${REPORT_LIMITS.figuresPerRequest} figures`
      : nextPixels > REPORT_LIMITS.figurePixelsPerRequest ? 'the report has no room for more figure pixels'
        : nextCells > REPORT_LIMITS.tableCellsPerRequest ? `the report already holds ${REPORT_LIMITS.tableCellsPerRequest.toLocaleString('en-US')} table cells`
          : nextText > REPORT_LIMITS.textBytesPerRequest ? 'the report already holds as much captured text as one request takes'
            : undefined
    if (reason) {
      dropped.set(snapshot.ref, reason)
      continue
    }
    figures = nextFigures
    pixels = nextPixels
    cells = nextCells
    text = nextText
    snapshots.push(snapshot)
  }
  return { snapshots, dropped }
}

/** A block's heading in the tray: its title, or the catalog's name. */
export function draftBlockName(block: DraftBlock): string {
  return block.title?.trim() || blockLabel(block.block)
}

const identities = new WeakMap<object, number>()
let nextIdentity = 1
/** A number for an object while it is the same object: 0 for none. */
function identity(value: object | null | undefined): number {
  if (!value) return 0
  let id = identities.get(value)
  if (id === undefined) {
    id = nextIdentity++
    identities.set(value, id)
  }
  return id
}

/**
 * The key a captured snapshot is reused under while nothing it depends on
 * changed (the builder also drops every snapshot when the report itself is
 * replaced). Data that arrives after the report (the manifest, the findings,
 * the root-cause analysis) and the page's time axis and timeline marks are
 * part of it, so a block captured before they loaded is captured again.
 * The findings are keyed by what they say, not by object: the page ranks them
 * anew on every render. The histories, the baseline run, the breach windows,
 * the SLA policies and the goals are keyed by object: the page memoizes them,
 * and a history that gains fields (resource history merged into its points)
 * is a new array of the same length.
 *
 * Not keyed: inputs the page cannot change while the builder is open, because
 * the builder is a modal mounted per session (RunReportPage). They are the
 * selected transaction, the event window filter, showBaseline, chartCollapse,
 * distributionPopulation and hasBrowserEvidence. The timeline marks are keyed
 * by count only. If the builder ever stays open beside the page, key these too.
 */
export function snapshotCacheKey(
  block: DraftBlock,
  ctx: Pick<BlockContext, 'testId' | 'population' | 'history' | 'kpis' | 'manifest' | 'findings' | 'rootCause' | 'timeAxis' | 'timelineAnnotations'
    | 'recordedHistory' | 'baselineTest' | 'sustainedBreachWindows' | 'slaPoliciesByGroup' | 'goalConfig'>,
): string {
  const rootCause = ctx.rootCause
  return JSON.stringify([
    ctx.testId, ctx.population, identity(ctx.history), ctx.kpis.map(kpi => kpi.value), block.block, block.view ?? null,
    identity(ctx.manifest),
    identity(ctx.recordedHistory), identity(ctx.baselineTest), identity(ctx.sustainedBreachWindows), identity(ctx.slaPoliciesByGroup), identity(ctx.goalConfig),
    ctx.findings ? ctx.findings.map(finding => [finding.id, finding.severity, finding.sentence, finding.curated ?? false, finding.jump?.section ?? null, finding.jump?.focus ?? null, finding.jump?.transaction ?? null]) : null,
    rootCause ? [rootCause.loading, rootCause.error, rootCause.response?.state ?? null, rootCause.response?.revision ?? null, rootCause.response?.completed_at ?? null] : null,
    ctx.timeAxis ?? null, ctx.timelineAnnotations?.length ?? 0,
  ])
}
