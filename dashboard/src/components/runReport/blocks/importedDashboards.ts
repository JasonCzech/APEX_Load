import type { ImportedDashboardResolvedPanel, ImportedDashboardResult, TestSummary } from '../../../types'
import { formatDateTime } from '../../../utils/dateTime'
import { getErrorMessage } from '../../../utils/errorUtils'
import { quantizeMs } from '../../prometheusQueryWindow'
import { prometheusChartData } from '../../testExecutionChartModel'
import { MISSING_VALUE } from '../reportPresentation'
import { abortable, resolveStageColor, sharedBlockLoad } from './browserBlockData'
import { captureStageFigures, DRILLDOWN_ROW_CAP, finishSnapshot, snapshotFact, snapshotTable, truncationNote, waitForStageCharts, type StageFigureRequest, type StageSnapshotOptions } from './stageCapture'
import { REPORT_LIMITS, type BlockContext, type BlockSnapshot, type ReportBlock, type SnapshotTable } from './types'

// Imported dashboards (card.imported_dashboards): the Grafana panels frozen
// for the run, as ImportedDashboardPanels shows them, read through the same
// call (getImportedDashboardGraphs) over the same run window. Time-series
// panels are drawn by the page's PrometheusPanelCard on the stage; every
// panel is listed in the tables.

export type ImportedDashboardsBlockView = Record<string, never>

/** The panel colours PrometheusPanelCard draws series with. */
export const IMPORTED_SERIES_COLORS = ['var(--chart-1)', 'var(--chart-2)', 'var(--chart-3)', 'var(--chart-4)', 'var(--chart-5)', 'var(--chart-6)']

/**
 * The run window the panels are asked over (usePrometheusQueryWindow with no
 * visible data: the run's start to its end, quantized to the step bucket).
 */
export function importedDashboardWindow(test: TestSummary | null | undefined, now = Date.now()): { start: string; end: string; step_seconds: number } | null {
  const parse = (value?: string) => {
    if (!value) return undefined
    const parsed = Date.parse(value)
    return Number.isFinite(parsed) ? parsed : undefined
  }
  const startMs = parse(test?.started_at || test?.start_time || test?.created_at)
  if (startMs === undefined) return null
  let endMs = parse(test?.ended_at) ?? now
  if (!(endMs > startMs)) endMs = startMs + 60_000
  const rangeSeconds = Math.max(1, Math.ceil((endMs - startMs) / 1000))
  const stepSeconds = Math.min(3600, Math.max(5, Math.ceil(rangeSeconds / 420)))
  const bucketMs = Math.max(stepSeconds, 10) * 1000
  return { start: new Date(quantizeMs(startMs, bucketMs, 'floor')).toISOString(), end: new Date(quantizeMs(endMs, bucketMs, 'ceil')).toISOString(), step_seconds: stepSeconds }
}

export interface ImportedDashboardsData {
  dashboards: ImportedDashboardResult[]
  baseline: ImportedDashboardResult[]
}

async function fetchDashboards(ctx: BlockContext, test: TestSummary | null | undefined): Promise<ImportedDashboardResult[]> {
  const get = ctx.api?.getImportedDashboardGraphs
  const window = importedDashboardWindow(test)
  if (!get || !test || !window) return []
  const response = await get({ project_id: test.project_id || 'unassigned', test_id: test.id, ...window })
  return response.enabled && response.configured ? response.dashboards : []
}

/** The run's (and its baseline's) dashboards, fetched once per capture for the stage and the snapshot. */
export function loadImportedDashboards(ctx: BlockContext): Promise<ImportedDashboardsData> {
  return sharedBlockLoad(ctx, 'imported-dashboards', async () => {
    if (!ctx.api?.getImportedDashboardGraphs) throw new Error('imported dashboards cannot be read here')
    const [dashboards, baseline] = await Promise.all([
      fetchDashboards(ctx, ctx.test),
      // A baseline that cannot be read only leaves its overlay out, as on the page.
      fetchDashboards(ctx, ctx.baselineTest).catch(() => []),
    ])
    return { dashboards: dashboards.filter(dashboard => dashboard.panels.length > 0), baseline }
  })
}

export interface DrawnPanel {
  key: string
  dashboard: ImportedDashboardResult
  panel: ImportedDashboardResolvedPanel
  baseline?: ImportedDashboardResolvedPanel
}

/** The time-series panels the stage draws (those with points), at most a block's figures. */
export function drawnImportedPanels(data: ImportedDashboardsData): DrawnPanel[] {
  return data.dashboards.flatMap(dashboard => dashboard.panels
    .filter(panel => panel.kind === 'line' && !panel.error && prometheusChartData({ id: panel.title, title: panel.title, unit: panel.unit, series: panel.series ?? [] }).length > 0)
    .map(panel => ({
      key: `${dashboard.dashboard_id}:${panel.panel_id}`,
      dashboard,
      panel,
      baseline: data.baseline.find(item => item.dashboard_id === dashboard.dashboard_id)?.panels.find(item => item.panel_id === panel.panel_id),
    })))
    .slice(0, REPORT_LIMITS.figuresPerBlock)
}

export const IMPORTED_STAGE_EMPTY = '[data-imported-stage-empty]'

// StatTile's formatting of a single value.
function statValue(value: number): string {
  if (!Number.isFinite(value)) return MISSING_VALUE
  const abs = Math.abs(value)
  if (abs >= 1_000_000) return value.toLocaleString(undefined, { notation: 'compact', maximumFractionDigits: 2 })
  if (abs !== 0 && abs < 0.001) return value > 0 ? '<0.001' : '>-0.001'
  const rounded = Math.round(value * 1000) / 1000
  return rounded.toLocaleString(undefined, { maximumFractionDigits: 3 })
}

const KIND_LABELS: Record<string, string> = { line: 'Time series', single_value: 'Single value', table: 'Table', heatmap: 'Heatmap' }

function panelValue(panel: ImportedDashboardResolvedPanel, baseline?: ImportedDashboardResolvedPanel): string {
  if (panel.error) return panel.error
  if (panel.kind === 'single_value') {
    const value = typeof panel.value === 'number' ? `${statValue(panel.value)}${panel.unit ? ` ${panel.unit}` : ''}` : MISSING_VALUE
    const base = typeof baseline?.value === 'number' && Number.isFinite(baseline.value) ? ` (baseline ${statValue(baseline.value)}${panel.unit ? ` ${panel.unit}` : ''})` : ''
    return `${value}${base}`
  }
  const series = panel.series ?? []
  return series.length ? `${series.length} series` : 'No data in this window'
}

function panelStatus(panel: ImportedDashboardResolvedPanel): string {
  if (panel.threshold_detail) return panel.threshold_detail
  if (panel.threshold_evaluated) return panel.threshold_breached ? 'Threshold breached' : 'Within thresholds'
  return '—'
}

export async function snapshotImportedDashboards(ctx: BlockContext, host: HTMLElement | null, options: StageSnapshotOptions = {}): Promise<Omit<BlockSnapshot, 'ref'>> {
  let data: ImportedDashboardsData
  try {
    data = await abortable(loadImportedDashboards(ctx), options.signal)
  } catch (error) {
    if ((error as { name?: string } | null)?.name === 'AbortError') throw error
    throw new Error(`imported dashboards could not be loaded (${getErrorMessage(error, 'Imported dashboards unavailable.').replace(/\.$/, '')})`)
  }
  if (!data.dashboards.length) throw new Error('this run has no imported dashboard panels')
  const panels = data.dashboards.flatMap(dashboard => dashboard.panels.map(panel => ({ dashboard, panel })))
  const baselineOf = (dashboard: ImportedDashboardResult, panel: ImportedDashboardResolvedPanel) => data.baseline.find(item => item.dashboard_id === dashboard.dashboard_id)?.panels.find(item => item.panel_id === panel.panel_id)
  const notes: string[] = ['Grafana panels captured over the run window.']
  const tables: SnapshotTable[] = []
  const panelTable = snapshotTable([{ label: 'Dashboard' }, { label: 'Panel' }, { label: 'Kind' }, { label: 'Value' }, { label: 'Unit' }, { label: 'Thresholds' }],
    panels.map(({ dashboard, panel }) => [dashboard.dashboard_title || 'Dashboard', panel.title, KIND_LABELS[panel.kind] ?? panel.kind, panelValue(panel, baselineOf(dashboard, panel)), panel.unit || '—', panelStatus(panel)]),
    { caption: 'Panels' })
  if (panelTable.table) tables.push(panelTable.table)
  if (panelTable.truncated) notes.push(`Panels: ${truncationNote(panelTable.table?.rows.length ?? 0, panelTable.truncated)}`)
  const latest = panels.filter(({ panel }) => panel.kind !== 'single_value' && !panel.error).flatMap(({ dashboard, panel }) => (panel.series ?? []).map(item => {
    const point = item.values[item.values.length - 1]
    return [`${dashboard.dashboard_title || 'Dashboard'} · ${panel.title}`, item.label || item.key, point ? `${point.value}${panel.unit ? ` ${panel.unit}` : ''}` : '—', point ? formatDateTime(point.timestamp_ms, { seconds: true, timeZone: ctx.timeZone }) : '—']
  }))
  const latestTable = snapshotTable([{ label: 'Panel' }, { label: 'Series' }, { label: 'Latest', numeric: true }, { label: 'Time' }], latest, { caption: 'Latest series values', maxRows: DRILLDOWN_ROW_CAP })
  if (latestTable.table) tables.push(latestTable.table)
  if (latestTable.truncated) notes.push(`Latest series values: the first ${DRILLDOWN_ROW_CAP} of ${latest.length.toLocaleString('en-US')} series are shown; the rest are on the page.`)

  const drawn = drawnImportedPanels(data)
  const figures = []
  if (host && drawn.length) {
    await waitForStageCharts(host, '[data-imported-panel] .recharts-surface', { ...options, empty: IMPORTED_STAGE_EMPTY, minimum: drawn.length })
    const requests: StageFigureRequest[] = drawn.flatMap(item => {
      const svg = [...host.querySelectorAll<HTMLElement>('[data-imported-panel]')].find(element => element.dataset.importedPanel === item.key)?.querySelector<SVGSVGElement>('.recharts-surface')
      if (!svg) return []
      const series = item.panel.series ?? []
      const heading = `${item.dashboard.dashboard_title ? `${item.dashboard.dashboard_title} · ` : ''}${item.panel.title}`
      const legend = series.slice(0, 12).flatMap((entry, index) => {
        const color = resolveStageColor(host, IMPORTED_SERIES_COLORS[index % IMPORTED_SERIES_COLORS.length])
        return color ? [{ label: entry.label || entry.key, color }] : []
      })
      return [{
        svg,
        id: `panel-${item.key}`,
        title: heading,
        heading,
        legend,
        alt: `${heading}: ${series.length} series over the run window${item.panel.unit ? ` (${item.panel.unit})` : ''}${item.baseline?.series?.length ? ', with the baseline run dashed' : ''}. Series: ${series.slice(0, 8).map(entry => entry.label || entry.key).join(', ')}${series.length > 8 ? ', …' : ''}. The Latest series values table lists the last values.`,
      }]
    })
    const captured = await captureStageFigures(requests, options)
    figures.push(...captured.figures)
    notes.push(...captured.notes)
  }
  const lineCount = panels.filter(({ panel }) => panel.kind === 'line').length
  if (lineCount > REPORT_LIMITS.figuresPerBlock && drawn.length === REPORT_LIMITS.figuresPerBlock) notes.push(`The first ${REPORT_LIMITS.figuresPerBlock} time-series panels are drawn; the tables list all ${panels.length} panels.`)
  const dashboardCount = data.dashboards.length
  return finishSnapshot({
    scope: `Imported dashboards · ${dashboardCount} ${dashboardCount === 1 ? 'dashboard' : 'dashboards'}, ${panels.length} ${panels.length === 1 ? 'panel' : 'panels'} · run window${latestTable.truncated ? ` · first ${DRILLDOWN_ROW_CAP} of ${latest.length.toLocaleString('en-US')} series values` : ''}`,
    facts: [snapshotFact('Dashboards', String(dashboardCount)), snapshotFact('Panels', String(panels.length)), snapshotFact('Panels with errors', String(panels.filter(({ panel }) => panel.error).length), panels.some(({ panel }) => panel.error) ? 'warn' : 'neutral')],
    tables,
    figures,
    notes,
  })
}

/** Imported dashboards (card.imported_dashboards) have no view: they cover the run window. */
export const importedDashboardsBlock: ReportBlock<ImportedDashboardsBlockView> = {
  id: 'card.imported_dashboards',
  defaultView: {},
  pickView: () => ({}),
  toDefinitionView: () => undefined,
  fromDefinitionView: () => ({}),
  available: ctx => ctx.importedDashboardsPresent === true && Boolean(ctx.test),
  snapshot: (ctx, _view, host, options) => snapshotImportedDashboards(ctx, host, options),
  loadStage: () => import('./ImportedDashboardsStage'),
}
