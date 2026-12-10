import { preflightResultText, preflightSource, udpDropTotal } from '../generatorDiagnosticsModel'
import { formatNumber, formatPct } from '../runReportModel'
import { reportScope } from './filterScope'
import { finishSnapshot, snapshotFact, snapshotTable, truncationNote } from './stageCapture'
import { resourcePeaksReportAvailable } from './availability'
import type { BlockContext, BlockSnapshot, ReportBlock } from './types'

/**
 * The Infrastructure section's load-generator card (card.resource_peaks,
 * RunReportDiagnostics part "generators"): the resource peaks as facts, and
 * the UDP and HTTP/3 preflight tables in the card's own words. No figure: the
 * card draws tiles and tables, not a chart.
 */
export type ResourcePeaksBlockView = Record<string, never>

function parts(ctx: Pick<BlockContext, 'report'>) {
  const report = ctx.report
  const preflight = report?.http3_preflight
  return {
    peaks: report?.resource_peaks,
    hostNetwork: report?.host_network ?? [],
    preflight,
    preflightResults: preflight?.results ?? [],
    preflightUnchecked: preflight?.unchecked ?? [],
  }
}

export function resourcePeaksAvailable(ctx: Pick<BlockContext, 'report'>): boolean {
  return resourcePeaksReportAvailable(ctx.report)
}

export async function snapshotResourcePeaks(ctx: BlockContext): Promise<Omit<BlockSnapshot, 'ref'>> {
  const { peaks, hostNetwork, preflight, preflightResults, preflightUnchecked } = parts(ctx)
  const notes: string[] = []
  const facts = peaks
    ? [
        snapshotFact('CPU', formatPct(peaks.cpu_process_pct, 1)),
        snapshotFact('Memory', `${formatNumber(peaks.mem_process_mb, 1)} MB`),
        snapshotFact('Net egress', `${formatNumber(peaks.net_sent_kbps, 1)} KB/s`),
        snapshotFact('Disk write', `${formatNumber(peaks.disk_write_kbps, 1)} KB/s`),
      ]
    : []
  if (!peaks) notes.push('No resource peak summary was archived.')

  const udp = snapshotTable(
    [{ label: 'Process' }, { label: 'Open files', numeric: true }, { label: 'UDP buffer max (receive / send)' }, { label: 'UDP drops during the run', numeric: true }],
    hostNetwork.map(item => [
      item.source || 'Load generator',
      item.open_files?.available ? formatNumber(item.open_files.soft) : 'Unavailable',
      item.udp_buffers?.available ? `${formatNumber(item.udp_buffers.receive_max_bytes)} / ${formatNumber(item.udp_buffers.send_max_bytes)} bytes` : 'Unavailable',
      item.udp_drops_delta ? `${formatNumber(udpDropTotal(item.udp_drops_delta))}${item.udp_drops_at_end?.scope === 'pod' ? '' : ' (shared namespace)'}` : 'Unavailable',
    ]),
    { caption: 'Load generator UDP' },
  )
  if (udp.truncated) notes.push(truncationNote(udp.table?.rows.length ?? 0, udp.truncated))
  for (const item of hostNetwork) if (item.warning) notes.push(item.warning)

  const preflightTable = preflight
    ? snapshotTable(
        [{ label: 'Load source' }, { label: 'Group' }, { label: 'Origin' }, { label: 'Policy' }, { label: 'Result' }],
        [
          ...preflightResults.map(result => [preflightSource(result.source, result.region), result.group, result.origin, result.policy, preflightResultText(result)]),
          // The card spans "All origins" over group, origin and policy.
          ...preflightUnchecked.map(source => [preflightSource(source.source, source.region), 'All origins', '', '', `Not checked: ${source.reason}`]),
        ],
        { caption: 'HTTP/3 preflight' },
      )
    : { truncated: 0 }
  if (preflight && (preflightResults.length > 0 || preflightUnchecked.length > 0)) {
    notes.push(`HTTP/3 preflight policy: ${preflight.policy}.${preflight.blocked ? ' An exact HTTP/3 origin failed, so the run was not started.' : ''}`)
  }
  if (preflightTable.truncated) notes.push(truncationNote(preflightTable.table?.rows.length ?? 0, preflightTable.truncated))
  if ((preflight?.omitted ?? 0) > 0) notes.push(`${formatNumber(preflight?.omitted)} more checks are not listed; failures are listed first.`)

  // The peaks are the slice's; the UDP and HTTP/3 preflight facts are the run's.
  const filtered = reportScope(ctx, { slice: true })
  notes.unshift(...filtered.notes)
  if (filtered.parts.length && (hostNetwork.length || preflight)) notes.push('The UDP and HTTP/3 preflight facts cover the whole run; the Filters rail narrows only the resource peaks.')
  return finishSnapshot({
    scope: filtered.parts.length ? `Load generators · resource peaks: ${filtered.parts.join(' · ')}` : 'Load generators · whole run',
    facts,
    tables: [udp.table, preflightTable.table],
    notes,
  })
}

/** The load generators' resource peaks (card.resource_peaks) have no view: the card shows the whole run. */
export const resourcePeaksBlock: ReportBlock<ResourcePeaksBlockView> = {
  id: 'card.resource_peaks',
  defaultView: {},
  pickView: () => ({}),
  toDefinitionView: () => undefined,
  fromDefinitionView: () => ({}),
  available: resourcePeaksAvailable,
  snapshot: ctx => snapshotResourcePeaks(ctx),
}
