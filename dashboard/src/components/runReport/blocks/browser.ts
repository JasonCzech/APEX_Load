import type { BrowserDeviceLiveMetrics, BrowserEngineLiveMetrics, BrowserLiveMetrics, BrowserPlatformLiveMetrics, RunArchiveReport } from '../../../types'
import { formatBrowserDocumentValue } from '../../browserDocumentEvidenceModel'
import {
  browserMetricRecord,
  buildArchiveBrowserBreakdownSeries,
  buildBrowserBreakdownData,
  finiteBrowserMetric,
  formatBrowserEngineLabel,
  formatBrowserSampleCount,
  formatDevicePlatformLabel,
  getBrowserBreakdownTitle,
  type BrowserBreakdown,
} from '../../browserBreakdownModel'
import { BROWSER_COMPARISON_METRICS, BROWSER_METRIC_LABELS, buildBrowserComparison } from '../browserComparisonModel'
import { MISSING_VALUE } from '../reportPresentation'
import { resolveStageColor } from './browserBlockData'
import { captureStageFigures, finishSnapshot, snapshotFact, snapshotTable, truncationNote, waitForStageCharts, type StageSnapshotOptions } from './stageCapture'
import { unfilteredNote } from './filterScope'
import { browserMetricsAvailable } from './availability'
import type { BlockContext, BlockSnapshot, ReportBlock, SnapshotFact, SnapshotTable } from './types'

// Browser metrics (card.browser): the Browser area's device, engine and group
// comparison (p75 over final qualified documents, BrowserComparisonTable) and
// the Time section's legacy browser action summary (averages, the breakdown
// chart and the engine, platform and device rollups).

export type BrowserBlockView = Record<string, never>

/** The breakdown the page's browser summary opens on. */
export const BROWSER_BLOCK_BREAKDOWN: BrowserBreakdown = 'device'

/** Whether the run kept a browser summary or document evidence. */
export { browserMetricsAvailable }

// The legacy summary's formatting (TestExecutionArchive's formatBrowserMetric / formatBrowserScore).
function legacyMetric(value: number | undefined, suffix = '', digits = 1): string {
  const observed = finiteBrowserMetric(value)
  return observed === undefined ? MISSING_VALUE : `${observed.toFixed(digits)}${suffix}`
}

function legacyScore(value: number | undefined): string {
  const observed = finiteBrowserMetric(value)
  return observed === undefined ? MISSING_VALUE : observed.toFixed(3)
}

const ROLLUP_METRICS = (metrics: Partial<BrowserLiveMetrics>): string[] => [
  legacyMetric(metrics.avg_ttfb_ms, ' ms'),
  legacyMetric(metrics.avg_fcp_ms, ' ms'),
  legacyMetric(metrics.avg_lcp_ms, ' ms'),
  legacyScore(metrics.avg_cls_score),
  legacyMetric(metrics.avg_inp_ms, ' ms'),
]
const ROLLUP_COLUMNS = [{ label: 'TTFB', numeric: true }, { label: 'FCP', numeric: true }, { label: 'LCP', numeric: true }, { label: 'CLS', numeric: true }, { label: 'INP', numeric: true }]

/** The legacy summary's tiles, as facts. */
export function browserSummaryFacts(summary: BrowserLiveMetrics): SnapshotFact[] {
  return [
    snapshotFact('Samples', formatBrowserSampleCount(summary.samples)),
    snapshotFact('Avg FCP', legacyMetric(summary.avg_fcp_ms, ' ms')),
    snapshotFact('Avg TTFB', legacyMetric(summary.avg_ttfb_ms, ' ms')),
    snapshotFact('Avg LCP', legacyMetric(summary.avg_lcp_ms, ' ms')),
    snapshotFact('Avg CLS', legacyScore(summary.avg_cls_score)),
    snapshotFact('Avg INP', legacyMetric(summary.avg_inp_ms, ' ms')),
    snapshotFact('Avg long tasks', legacyMetric(summary.avg_long_task_count, '', 1)),
    snapshotFact('Avg blocking resources', legacyMetric(summary.avg_blocking_resources, '', 1)),
    snapshotFact('Avg browser CPU', legacyMetric(summary.avg_browser_process_cpu_pct, '%')),
    snapshotFact('Avg browser memory', legacyMetric(summary.avg_browser_process_mem_mb, ' MB')),
  ]
}

interface Tables { tables: SnapshotTable[]; notes: string[] }

function addTable(out: Tables, caption: string, columns: { label: string; numeric?: boolean }[], rows: string[][]) {
  const { table, truncated } = snapshotTable(columns, rows, { caption })
  if (!table) return
  out.tables.push(table)
  if (truncated) out.notes.push(`${caption}: ${truncationNote(table.rows.length, truncated)}`)
}

/** The comparison table and its notes, as BrowserComparisonTable shows them. */
function comparisonTable(report: RunArchiveReport, out: Tables) {
  if (report.browser_documents == null && !report.overview?.browser) return
  const comparison = buildBrowserComparison(report.browser_documents, 'archive-latest')
  if (comparison.state === 'absent') {
    out.notes.push('This run kept no browser document evidence.')
    return
  }
  if (comparison.state !== 'ready') {
    if (comparison.issue) out.notes.push(comparison.issue)
    return
  }
  out.notes.push([
    'Device, engine and group comparison: p75 over final qualified main-frame navigation documents, by engine, device profile and scenario group (documents record no page, so the group stands in for one).',
    comparison.incomplete ? 'Some document evidence was dropped, so these values are incomplete.' : '',
    comparison.otherScopes > 0 ? `${comparison.otherScopes} child-frame or back-forward cache metric ${comparison.otherScopes === 1 ? 'tuple is' : 'tuples are'} left out.` : '',
  ].filter(Boolean).join(' '))
  if (!comparison.rows.length) {
    out.notes.push('No main-frame navigation documents were measured.')
    return
  }
  addTable(out, 'Device, engine and group comparison', [
    { label: 'Engine' }, { label: 'Device profile' }, { label: 'Group' },
    ...BROWSER_COMPARISON_METRICS.map(metric => ({ label: `${BROWSER_METRIC_LABELS[metric]} p75`, numeric: true })),
  ], comparison.rows.map(row => [
    row.engine,
    `${row.deviceProfile || 'Desktop (no profile)'}${row.cohortLabel ? ` · ${row.cohortLabel}` : ''}`,
    `${row.group || '—'}${row.region ? ` · ${row.region}` : ''}`,
    ...BROWSER_COMPARISON_METRICS.map(metric => {
      const cell = row.metrics[metric]
      if (!cell) return '—'
      return `${cell.p75 === null ? 'No final documents' : formatBrowserDocumentValue(cell.p75, cell.unit)} (${cell.final} ${cell.final === 1 ? 'document' : 'documents'})`
    }),
  ]))
}

/** The engine, platform and device rollups of the legacy summary. */
function rollupTables(report: RunArchiveReport, out: Tables) {
  const engines = Object.entries(report.browser_by_engine ?? {}).map(([sourceKey, value]) => ({ ...browserMetricRecord(value) as BrowserEngineLiveMetrics | undefined, sourceKey, malformed: !browserMetricRecord(value) }))
    .sort((left, right) => formatBrowserEngineLabel(left.browser_engine ?? left.sourceKey).localeCompare(formatBrowserEngineLabel(right.browser_engine ?? right.sourceKey)))
  const platforms = Object.entries(report.browser_by_platform ?? {}).map(([sourceKey, value]) => ({ ...browserMetricRecord(value) as BrowserPlatformLiveMetrics | undefined, sourceKey, malformed: !browserMetricRecord(value) }))
    .sort((left, right) => formatDevicePlatformLabel(left.device_platform ?? left.sourceKey).localeCompare(formatDevicePlatformLabel(right.device_platform ?? right.sourceKey)))
  const devices = Object.entries(report.browser_by_device ?? {}).map(([profile, value]) => ({ ...browserMetricRecord(value) as BrowserDeviceLiveMetrics | undefined, profile, malformed: !browserMetricRecord(value) }))
  const malformed = (row: { malformed: boolean }, cells: string[]) => row.malformed ? cells.map((cell, index) => index === 0 ? 'Malformed summary: expected an object.' : cell) : cells
  addTable(out, 'Engine rollup', [{ label: 'Engine' }, { label: 'Samples' }, ...ROLLUP_COLUMNS],
    engines.map(row => [formatBrowserEngineLabel(row.browser_engine ?? row.sourceKey), formatBrowserSampleCount(row.samples), ...malformed(row, ROLLUP_METRICS(row))]))
  addTable(out, 'Platform rollup', [{ label: 'Platform' }, { label: 'Engine' }, { label: 'Samples' }, ...ROLLUP_COLUMNS],
    platforms.map(row => [formatDevicePlatformLabel(row.device_platform ?? row.sourceKey), formatBrowserEngineLabel(row.browser_engine), formatBrowserSampleCount(row.samples), ...malformed(row, ROLLUP_METRICS(row))]))
  addTable(out, 'Devices', [{ label: 'Device' }, { label: 'Platform' }, { label: 'Engine' }, { label: 'Tier' }, ...ROLLUP_COLUMNS],
    devices.map(row => [row.profile, formatDevicePlatformLabel(row.device_platform), formatBrowserEngineLabel(row.browser_engine), typeof row.device_tier === 'string' && row.device_tier ? row.device_tier : 'unknown', ...malformed(row, ROLLUP_METRICS(row))]))
}

/** The breakdown the stage draws: the page's default Device breakdown of the legacy summary. */
export function browserBlockBreakdownData(report: RunArchiveReport | null | undefined) {
  const summary = report?.overview?.browser
  if (!summary) return []
  return buildBrowserBreakdownData(BROWSER_BLOCK_BREAKDOWN, { summary, devices: report.browser_by_device, platforms: report.browser_by_platform, engines: report.browser_by_engine })
}

export const BROWSER_STAGE_EMPTY = '[data-browser-stage-empty]'

export async function snapshotBrowser(ctx: BlockContext, host: HTMLElement | null, options: StageSnapshotOptions = {}): Promise<Omit<BlockSnapshot, 'ref'>> {
  const report = ctx.report
  if (!report || !browserMetricsAvailable(report)) throw new Error('this run kept no browser metrics')
  const out: Tables = { tables: [], notes: [] }
  comparisonTable(report, out)
  const summary = report.overview?.browser
  const facts = summary ? browserSummaryFacts(summary) : []
  if (summary) {
    out.notes.push('Legacy action summaries: client-side rendering and interaction timings averaged over browser actions. They are not qualified final document measurements.')
    rollupTables(report, out)
  }
  const figures = []
  if (host && browserBlockBreakdownData(report).length) {
    const charts = await waitForStageCharts(host, '.recharts-surface', { ...options, empty: BROWSER_STAGE_EMPTY })
    const title = getBrowserBreakdownTitle(BROWSER_BLOCK_BREAKDOWN, 'Breakdown', 'LCP / INP / CLS')
    const series = buildArchiveBrowserBreakdownSeries()
    if (charts[0]) {
      const legend = series.flatMap(item => {
        const color = resolveStageColor(host, item.stroke)
        return color ? [{ label: item.name, color }] : []
      })
      const captured = await captureStageFigures([{
        svg: charts[0],
        id: 'browser-breakdown',
        title,
        alt: `${title}: legacy action-summary averages by device profile. Series: LCP and INP in milliseconds on the left axis, CLS score on the right axis. The Devices table lists the values.`,
        legend,
      }], options)
      figures.push(...captured.figures)
      out.notes.push(...captured.notes)
    }
  }
  const unfiltered = unfilteredNote(ctx, 'the browser metrics')
  if (unfiltered) out.notes.unshift(unfiltered)
  return finishSnapshot({
    scope: `Browser metrics · whole run${summary ? ` · ${formatBrowserSampleCount(summary.samples)}` : ''}`,
    facts,
    tables: out.tables,
    figures,
    notes: out.notes,
  })
}

/** Browser metrics (card.browser) have no view: they always cover the whole run. */
export const browserBlock: ReportBlock<BrowserBlockView> = {
  id: 'card.browser',
  defaultView: {},
  pickView: () => ({}),
  toDefinitionView: () => undefined,
  fromDefinitionView: () => ({}),
  available: ctx => browserMetricsAvailable(ctx.report),
  snapshot: (ctx, _view, host, options) => snapshotBrowser(ctx, host, options),
  loadStage: () => import('./BrowserStage'),
}
