import { buildChartSVG } from '../../exportableChartUtils'
import { REPORT_LIMITS } from './types'

// A mounted chart as a report figure (EX3.2): the sanitised SVG the per-chart
// download already builds (buildChartSVG resolves theme paints and strips
// scripts, handlers and external references), rasterised through a canvas to
// PNG at up to 2x for print. The compose route draws only the PNG; the SVG is
// kept for callers that want it and is never posted.
//
// This lives apart from exportableChartUtils.ts because that module is on the
// Test execution route's static graph.

/** One series as the figure's legend shows it. */
export interface FigureLegendItem {
  label: string
  /** A resolved CSS colour ("rgb(27, 80, 169)", "#1b50a9"). */
  color: string
  dashed?: boolean
}

export interface FigureMeta {
  title: string
  /** Alt text: what the figure shows. Required by the compose route. */
  alt: string
  /**
   * Drawn above the chart in the image: the report prints a figure as an
   * image only, so its heading (and legend) must be part of it.
   */
  heading?: string
  /** Drawn below the chart in the image. */
  legend?: readonly FigureLegendItem[]
}

export interface CapturedFigure {
  svg_b64: string
  png_b64: string
  /** The figure's size on the stage, in CSS pixels. */
  width: number
  height: number
  /** The PNG's size in pixels (the stage size times the scale used). */
  pngWidth: number
  pngHeight: number
}

export interface CaptureFigureOptions {
  /** Device pixels per CSS pixel; capped so neither side passes 2000 px. Default 2. */
  scale?: number
  /** Turns the SVG into a PNG; tests replace it (jsdom has no canvas). */
  rasterize?: (svg: string, width: number, height: number) => Promise<Uint8Array>
}

export class FigureCaptureError extends Error {
  constructor(message: string) {
    super(message)
    this.name = 'FigureCaptureError'
  }
}

/** The message for a chart whose SVG is over the size the report accepts. */
export const FIGURE_TOO_LARGE_MESSAGE = `The chart is too detailed to add to a report: its image is over ${REPORT_LIMITS.svgBytes / 1024} KiB. Narrow the window or show fewer series, then add it again.`

/** Whether a serialized SVG holds a script, an event handler or a reference outside itself. */
export function svgReachesOutside(serialized: string): boolean {
  const parsed = new DOMParser().parseFromString(serialized, 'image/svg+xml')
  if (parsed.getElementsByTagName('parsererror').length > 0) return true
  for (const element of [parsed.documentElement, ...parsed.documentElement.querySelectorAll('*')]) {
    const name = element.localName.toLowerCase()
    if (name === 'script' || name === 'foreignobject' || name === 'image' || name === 'iframe') return true
    for (const attribute of [...element.attributes]) {
      const key = attribute.name.toLowerCase()
      if (key.startsWith('on')) return true
      if ((key === 'href' || key === 'xlink:href') && !attribute.value.trim().startsWith('#')) return true
      for (const match of attribute.value.matchAll(/url\(([^)]*)\)/gi)) {
        if (!match[1].trim().replace(/^['"]|['"]$/g, '').startsWith('#')) return true
      }
    }
  }
  return false
}

/** Base64 of bytes, without building one huge string argument list. */
export function bytesToBase64(bytes: Uint8Array): string {
  let binary = ''
  const chunk = 0x8000
  for (let index = 0; index < bytes.length; index += chunk) {
    binary += String.fromCharCode(...bytes.subarray(index, index + chunk))
  }
  return btoa(binary)
}

function textToBase64(text: string): string {
  return bytesToBase64(new TextEncoder().encode(text))
}

/** The figure size the sanitised SVG states. */
function svgSize(svg: string): { width: number; height: number } {
  const root = /<svg\b[^>]*>/i.exec(svg)?.[0] ?? ''
  const read = (name: string) => {
    const value = new RegExp(`\\s${name}="([0-9.]+)(?:px)?"`, 'i').exec(root)?.[1]
    const parsed = value ? Number(value) : Number.NaN
    return Number.isFinite(parsed) && parsed > 0 ? Math.round(parsed) : 0
  }
  return { width: read('width'), height: read('height') }
}

const SVG_NS = 'http://www.w3.org/2000/svg'
const FIGURE_FONT = '"Avenir Next", "Segoe UI", Helvetica, Arial, sans-serif'
const HEADING_HEIGHT = 26
const LEGEND_ROW_HEIGHT = 18
const LEGEND_SWATCH = 22
/** A colour as computed styles give it; anything else draws in the muted text colour. */
const SAFE_COLOR = /^(?:#[0-9a-f]{3,8}|rgba?\([\d\s.,%/]+\)|[a-z]+)$/i
const MUTED = '#5a6068'

/** Rough width of a label at 12 px, for wrapping the legend. */
const CHAR_WIDTH = 6.6
const labelWidth = (label: string) => Math.ceil([...label].length * CHAR_WIDTH)
/** The most legend entries drawn; the rest are counted in an "and N more" entry. */
export const MAX_LEGEND_ENTRIES = 24

/** A label cut, with an ellipsis, to fit a width at 12 px. */
function fitLabel(label: string, maxWidth: number): string {
  const chars = [...label]
  const fits = Math.max(1, Math.floor(maxWidth / CHAR_WIDTH))
  return chars.length <= fits ? label : `${chars.slice(0, Math.max(1, fits - 1)).join('')}…`
}

export interface FigureFrameLayout {
  headingHeight: number
  legendHeight: number
  /** Each legend entry's place; `item` is undefined for "and N more". */
  entries: Array<{ item?: FigureLegendItem; label: string; x: number; row: number }>
}

/**
 * Where the heading and legend go around a chart of this width: entries flow
 * left to right and wrap at the width, a label wider than the figure is cut
 * with an ellipsis, and past MAX_LEGEND_ENTRIES the rest are "and N more".
 * Callers use it to size a figure before capturing it.
 */
export function figureFrameLayout(width: number, meta: Pick<FigureMeta, 'heading' | 'legend'>): FigureFrameLayout {
  const all = meta.legend ?? []
  const shown: Array<{ item?: FigureLegendItem; label: string }> = all.slice(0, MAX_LEGEND_ENTRIES).map(item => ({ item, label: item.label }))
  if (all.length > MAX_LEGEND_ENTRIES) shown.push({ label: `and ${all.length - MAX_LEGEND_ENTRIES} more` })
  const entries: FigureFrameLayout['entries'] = []
  let x = 8
  let row = 0
  for (const entry of shown) {
    const swatch = entry.item ? LEGEND_SWATCH + 6 : 0
    const label = fitLabel(entry.label, Math.max(CHAR_WIDTH, width - 16 - swatch - 16))
    const span = swatch + labelWidth(label) + 16
    if (x > 8 && x + span > width - 8) {
      row += 1
      x = 8
    }
    entries.push({ ...entry, label, x, row })
    x += span
  }
  return {
    headingHeight: meta.heading ? HEADING_HEIGHT : 0,
    legendHeight: entries.length ? (row + 1) * LEGEND_ROW_HEIGHT + 6 : 0,
    entries,
  }
}

/**
 * The chart with its heading above it and its legend below it, as one SVG:
 * the report prints a figure as an image only, so a chart without them would
 * be unlabelled. Without a heading or legend the SVG is returned as it is.
 */
export function frameFigureSvg(serialized: string, width: number, height: number, meta: Pick<FigureMeta, 'heading' | 'legend'>): { svg: string; width: number; height: number } {
  if (!meta.heading && !(meta.legend ?? []).length) return { svg: serialized, width, height }
  const inner = new DOMParser().parseFromString(serialized, 'image/svg+xml').documentElement
  const doc = document.implementation.createDocument(SVG_NS, 'svg', null)
  const root = doc.documentElement
  const { headingHeight, legendHeight, entries: legend } = figureFrameLayout(width, meta)
  const total = headingHeight + height + legendHeight
  const element = (name: string, attributes: Record<string, string>, text?: string) => {
    const node = doc.createElementNS(SVG_NS, name)
    for (const [key, value] of Object.entries(attributes)) node.setAttribute(key, value)
    if (text !== undefined) node.textContent = text
    root.appendChild(node)
    return node
  }
  root.setAttribute('width', String(width))
  root.setAttribute('height', String(total))
  root.setAttribute('viewBox', `0 0 ${width} ${total}`)
  element('rect', { x: '0', y: '0', width: String(width), height: String(total), fill: '#ffffff' })
  if (meta.heading) element('text', { x: '8', y: '18', 'font-family': FIGURE_FONT, 'font-size': '14', 'font-weight': '700', fill: '#1d2329' }, meta.heading)
  inner.setAttribute('x', '0')
  inner.setAttribute('y', String(headingHeight))
  root.appendChild(doc.importNode(inner, true))
  for (const { item, x: left, row: line, label } of legend) {
    const y = headingHeight + height + 6 + line * LEGEND_ROW_HEIGHT + 9
    // "and N more" has no swatch.
    if (item) {
      const color = SAFE_COLOR.test(item.color.trim()) ? item.color.trim() : MUTED
      element('line', { x1: String(left), y1: String(y), x2: String(left + LEGEND_SWATCH), y2: String(y), stroke: color, 'stroke-width': '3', ...(item.dashed ? { 'stroke-dasharray': '5 3' } : {}) })
    }
    element('text', { x: String(item ? left + LEGEND_SWATCH + 6 : left), y: String(y + 4), 'font-family': FIGURE_FONT, 'font-size': '12', fill: '#454b52' }, label)
  }
  return { svg: `<?xml version="1.0" encoding="UTF-8"?>\n${new XMLSerializer().serializeToString(root)}`, width, height: total }
}

/** Draws the SVG on a canvas with a white page behind it and returns PNG bytes. */
export async function rasterizeSvg(svg: string, width: number, height: number): Promise<Uint8Array> {
  const url = URL.createObjectURL(new Blob([svg], { type: 'image/svg+xml;charset=utf-8' }))
  try {
    const image = new Image()
    image.decoding = 'async'
    const loaded = new Promise<void>((resolve, reject) => {
      image.onload = () => resolve()
      image.onerror = () => reject(new FigureCaptureError('The chart image could not be drawn.'))
    })
    image.src = url
    await loaded
    const canvas = document.createElement('canvas')
    canvas.width = width
    canvas.height = height
    const context = canvas.getContext('2d')
    if (!context) throw new FigureCaptureError('This browser cannot draw chart images.')
    context.fillStyle = '#ffffff'
    context.fillRect(0, 0, width, height)
    context.drawImage(image, 0, 0, width, height)
    const blob = await new Promise<Blob | null>(resolve => canvas.toBlob(resolve, 'image/png'))
    if (!blob) throw new FigureCaptureError('The chart image could not be encoded.')
    return new Uint8Array(await blob.arrayBuffer())
  } finally {
    URL.revokeObjectURL(url)
  }
}

/**
 * Captures a mounted chart. Throws FigureCaptureError when the chart is over
 * the size a report accepts, or when its sanitised SVG still refers to
 * anything outside itself (which would taint the canvas).
 */
export async function captureFigure(svg: SVGSVGElement, meta: FigureMeta, options: CaptureFigureOptions = {}): Promise<CapturedFigure> {
  let serialized: string
  try {
    serialized = buildChartSVG(svg, meta.title, meta.alt, REPORT_LIMITS.svgBytes)
  } catch (error) {
    if (error instanceof Error && /byte limit|element limit/.test(error.message)) throw new FigureCaptureError(FIGURE_TOO_LARGE_MESSAGE)
    throw error
  }
  const chartSize = svgSize(serialized)
  if (!chartSize.width || !chartSize.height) throw new FigureCaptureError('The chart has no size yet; it may not have finished drawing.')
  const framed = frameFigureSvg(serialized, chartSize.width, chartSize.height, meta)
  serialized = framed.svg
  const { width, height } = framed
  if (new TextEncoder().encode(serialized).byteLength > REPORT_LIMITS.svgBytes) throw new FigureCaptureError(FIGURE_TOO_LARGE_MESSAGE)
  // buildChartSVG strips these; a figure that still has one is refused rather
  // than drawn, so a canvas can never be tainted by it.
  if (svgReachesOutside(serialized)) {
    throw new FigureCaptureError('The chart refers to content outside itself and cannot be added to a report.')
  }
  const requested = options.scale ?? 2
  const scale = Math.max(0.25, Math.min(requested, REPORT_LIMITS.pngSide / width, REPORT_LIMITS.pngSide / height))
  const pngWidth = Math.max(1, Math.floor(width * scale))
  const pngHeight = Math.max(1, Math.floor(height * scale))
  const png = await (options.rasterize ?? rasterizeSvg)(serialized, pngWidth, pngHeight)
  if (png.byteLength > REPORT_LIMITS.pngBytes) {
    throw new FigureCaptureError(`The chart image is over ${REPORT_LIMITS.pngBytes / (1 << 20)} MiB and cannot be added to a report.`)
  }
  return { svg_b64: textToBase64(serialized), png_b64: bytesToBase64(png), width, height, pngWidth, pngHeight }
}
