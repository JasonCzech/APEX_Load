import { captureFigure, FigureCaptureError, figureFrameLayout, type CaptureFigureOptions, type FigureLegendItem } from './captureFigure'
import { clipNote, clipText, orderNotes } from './snapshotText'
import { throwIfAborted, waitForStableStage } from './stageWait'
import { REPORT_LIMITS, type BlockSnapshot, type SnapshotColumn, type SnapshotFact, type SnapshotFigure, type SnapshotOptions, type SnapshotTable } from './types'

// Shared pieces for the EX6.1 blocks: waiting for a card drawn on the
// off-screen stage, capturing its SVG charts as figures within the request's
// pixel budget, and building tables and snapshots inside the §1.5 caps.

/** The row cap for exemplar and drill-down tables (EX6.1), stated in the block's scope. */
export const DRILLDOWN_ROW_CAP = 50

export interface StageSnapshotOptions extends SnapshotOptions {
  /** Test seam: how figures are captured. */
  capture?: typeof captureFigure
  rasterize?: CaptureFigureOptions['rasterize']
  /** Test seam: how long the stage may take to draw. */
  timeoutMs?: number
}

/**
 * Resolves once the stage has drawn: every chart matching `selector` keeps
 * the same size and content on two polls in a row, or the card shows an
 * element matching `empty` (it has nothing to draw). Resolves with the charts
 * (none for an empty card).
 */
export async function waitForStageCharts(
  host: HTMLElement,
  selector: string,
  options: StageSnapshotOptions & { empty?: string; minimum?: number } = {},
): Promise<SVGSVGElement[]> {
  const minimum = options.minimum ?? 1
  await waitForStableStage(() => {
    const charts = [...host.querySelectorAll<SVGSVGElement>(selector)]
    if (charts.length >= minimum) return charts.map(svg => `${svg.getAttribute('width') ?? ''}:${svg.getAttribute('height') ?? ''}:${svg.innerHTML.length}`).join('|')
    if (options.empty && host.querySelector(options.empty)) return `empty:${host.textContent?.length ?? 0}`
    return null
  }, { signal: options.signal, timeoutMs: options.timeoutMs })
  throwIfAborted(options.signal)
  return [...host.querySelectorAll<SVGSVGElement>(selector)]
}

export interface StageFigureRequest {
  svg: SVGSVGElement
  id: string
  title: string
  /** What the figure shows; required (the compose route refuses a figure without it). */
  alt: string
  /** Drawn above the chart in the image; defaults to the title. */
  heading?: string
  legend?: readonly FigureLegendItem[]
}

/**
 * Captures charts as figures, sharing what is left of the request's pixel
 * budget among them. A chart the report cannot take (too large, too
 * detailed) is left out with a note rather than failing the block.
 */
export async function captureStageFigures(requests: readonly StageFigureRequest[], options: StageSnapshotOptions = {}): Promise<{ figures: SnapshotFigure[]; notes: string[] }> {
  const capture = options.capture ?? captureFigure
  const figures: SnapshotFigure[] = []
  const notes: string[] = []
  let budget = options.pixelBudget ?? REPORT_LIMITS.figurePixelsPerRequest
  for (const [index, request] of requests.entries()) {
    throwIfAborted(options.signal)
    if (figures.length >= REPORT_LIMITS.figuresPerBlock) {
      notes.push(`${request.title}: a block holds at most ${REPORT_LIMITS.figuresPerBlock} figures; left out.`)
      continue
    }
    const heading = request.heading ?? request.title
    const width = Number(request.svg.getAttribute('width')) || request.svg.getBoundingClientRect().width || 1
    const frame = figureFrameLayout(width, { heading, legend: request.legend })
    const height = (Number(request.svg.getAttribute('height')) || request.svg.getBoundingClientRect().height || 1) + frame.headingHeight + frame.legendHeight
    const scale = Math.min(2, Math.sqrt(Math.max(0, budget) / Math.max(1, requests.length - index) / (width * height)))
    if (scale < 0.5) {
      notes.push(`${request.title}: the report has no room for another figure; left out.`)
      continue
    }
    const alt = clipText(request.alt, 1000)
    try {
      const figure = await capture(request.svg, { title: request.title, alt, heading, legend: request.legend }, { scale, rasterize: options.rasterize })
      budget -= figure.pngWidth * figure.pngHeight
      figures.push({ id: request.id, title: clipText(heading, REPORT_LIMITS.titleBytes), alt, width: figure.width, height: figure.height, png_b64: figure.png_b64 })
    } catch (error) {
      if (!(error instanceof FigureCaptureError)) throw error
      notes.push(`${request.title}: ${error.message.replace(/\.$/, '')}; left out.`)
    }
  }
  return { figures, notes }
}

/**
 * A table inside the caps: at most `maxRows` rows (the §1.5 200 by default),
 * 24 columns, every cell clipped. `truncated` is how many rows were left out.
 */
export function snapshotTable(columns: readonly SnapshotColumn[], rows: ReadonlyArray<ReadonlyArray<string>>, options: { caption?: string; maxRows?: number } = {}): { table?: SnapshotTable; truncated: number } {
  const maxRows = Math.min(options.maxRows ?? REPORT_LIMITS.tableRows, REPORT_LIMITS.tableRows)
  if (!rows.length || !columns.length) return { truncated: 0 }
  const width = Math.min(columns.length, REPORT_LIMITS.tableColumns)
  const kept = rows.slice(0, maxRows).map(row => Array.from({ length: width }, (_, index) => clipText(row[index] ?? '', REPORT_LIMITS.cellBytes)))
  return {
    table: {
      ...(options.caption ? { caption: clipText(options.caption, REPORT_LIMITS.cellBytes) } : {}),
      columns: columns.slice(0, width).map(column => ({ label: clipText(column.label, REPORT_LIMITS.cellBytes), ...(column.numeric ? { numeric: true } : {}) })),
      rows: kept,
    },
    truncated: Math.max(0, rows.length - kept.length),
  }
}

/** A fact inside the caps. */
export function snapshotFact(label: string, value: string, tone: SnapshotFact['tone'] = 'neutral'): SnapshotFact {
  return { label: clipText(label, REPORT_LIMITS.factLabelBytes), value: clipText(value, REPORT_LIMITS.factValueBytes), tone }
}

/** A snapshot inside the caps: scope clipped, facts, tables, figures and notes counted and clipped, stamped now. */
export function finishSnapshot(parts: { scope: string; facts?: readonly SnapshotFact[]; tables?: ReadonlyArray<SnapshotTable | undefined>; figures?: readonly SnapshotFigure[]; notes?: readonly string[] }): Omit<BlockSnapshot, 'ref'> {
  return {
    scope: clipText(parts.scope, REPORT_LIMITS.scopeBytes),
    captured_at: new Date().toISOString(),
    facts: (parts.facts ?? []).slice(0, REPORT_LIMITS.factsPerBlock),
    tables: (parts.tables ?? []).filter((table): table is SnapshotTable => Boolean(table)).slice(0, REPORT_LIMITS.tablesPerBlock),
    figures: (parts.figures ?? []).slice(0, REPORT_LIMITS.figuresPerBlock),
    // What was left out, and a scope that differs from the page, first: only the first few notes are kept.
    notes: orderNotes((parts.notes ?? []).filter(Boolean)).slice(0, REPORT_LIMITS.notesPerBlock).map(note => clipNote(note, REPORT_LIMITS.noteBytes)),
  }
}

/** The note for a table cut to `cap` rows: what is left out and where it is. */
export function truncationNote(shown: number, truncated: number, where = 'on the page'): string {
  return `The first ${shown.toLocaleString('en-US')} rows are shown; ${truncated.toLocaleString('en-US')} more are ${where}.`
}
