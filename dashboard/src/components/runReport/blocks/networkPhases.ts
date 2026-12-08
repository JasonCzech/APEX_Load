import { anatomyPhaseAverage } from '../charts/phaseAveragesModel'
import { versionMixView, versionPhaseRows } from '../httpVersionMixModel'
import { formatMs, formatNumber, formatPct } from '../runReportModel'
import { reportScope, scopeLead } from './filterScope'
import { finishSnapshot, snapshotFact, snapshotTable } from './stageCapture'
import { networkPhasesReportAvailable } from './availability'
import type { BlockContext, BlockSnapshot, ReportBlock, SnapshotFact } from './types'

/**
 * Network phases (card.network_phases): the run's average DNS, connect, TLS
 * and time to first byte per request, the download and unsplit averages the
 * page prints beside them ("Run averages per request"), and the HTTP version
 * mix. Tiles and tables on the page, so facts and tables here. The catalog
 * gives the card a `window`, but the report's network summary covers the
 * whole run and cannot be narrowed to one, so the block has no view.
 */
export type NetworkPhasesBlockView = Record<string, never>

export function networkPhasesAvailable(ctx: Pick<BlockContext, 'report'>): boolean {
  return networkPhasesReportAvailable(ctx.report)
}

export async function snapshotNetworkPhases(ctx: BlockContext): Promise<Omit<BlockSnapshot, 'ref'>> {
  const phases = ctx.report?.network_phases ?? undefined
  const overall = phases?.overall
  const versions = versionMixView(phases)
  if (!overall && !versions) throw new Error('no network phase evidence was archived')
  const facts: SnapshotFact[] = []
  const notes: string[] = []
  // The network summary is the slice's; the selected items do not narrow it.
  const filtered = reportScope(ctx, { slice: true })
  if (overall) {
    facts.push(snapshotFact('DNS', formatMs(overall.avg_dns_ms)), snapshotFact('Connect', formatMs(overall.avg_connect_ms)), snapshotFact('TLS', formatMs(overall.avg_tls_ms)), snapshotFact('TTFB', formatMs(overall.avg_ttfb_ms)))
    // Not in the network summary: the time anatomy's request-weighted averages, as the page's run-averages line adds them.
    const download = anatomyPhaseAverage(ctx.report?.time_anatomy, 'download')
    const unsplit = anatomyPhaseAverage(ctx.report?.time_anatomy, 'unsplit')
    if (download !== undefined) facts.push(snapshotFact('Download', formatMs(download)))
    if (unsplit !== undefined && unsplit > 0) facts.push(snapshotFact('No TTFB (unsplit)', formatMs(unsplit)))
  } else notes.push('No network phase evidence was archived.')
  let mix, byVersion
  if (versions) {
    mix = snapshotTable(
      [{ label: 'Version' }, { label: 'Actions', numeric: true }, { label: 'Share', numeric: true }],
      versions.rows.map(row => [row.label, formatNumber(row.count), formatPct(row.sharePct, 1)]),
      { caption: 'HTTP version mix' },
    ).table
    const phaseRows = versionPhaseRows(phases)
    byVersion = snapshotTable(
      [{ label: 'Version' }, { label: 'Samples', numeric: true }, { label: 'DNS', numeric: true }, { label: 'Connect', numeric: true }, { label: 'TLS', numeric: true }, { label: 'TTFB', numeric: true }],
      phaseRows.map(row => [row.label, formatNumber(row.phases.count), formatMs(row.phases.avg_dns_ms), formatMs(row.phases.avg_connect_ms), formatMs(row.phases.avg_tls_ms), formatMs(row.phases.avg_ttfb_ms)]),
      { caption: 'Network phases by HTTP version' },
    ).table
    if (versions.usedHTTP3) {
      facts.push(snapshotFact('Fell back to TCP', versions.fallback), snapshotFact('QUIC failures', versions.quicFailure))
      if ((versions.mix.attempts ?? 0) > 0) facts.push(snapshotFact('HTTP attempts (HTTP/3 actions)', formatNumber(versions.mix.attempts)))
    }
    notes.push('Every HTTP action, by the version its response used. Cache hits and requests that got no response are counted separately.')
    if (versions.routing) notes.push(`Routing: ${versions.routing}`)
    if (versions.mix.finding) notes.push(`Protocol mix: ${versions.mix.finding.summary}`)
    if (phaseRows.some(row => row.key === '3')) notes.push('HTTP/3 connect time includes the QUIC handshake, which carries TLS, so HTTP/3 has no separate TLS time.')
  }
  return finishSnapshot({ scope: `${scopeLead(filtered.parts)} · average per request`, facts, tables: [mix, byVersion], notes: [...filtered.notes, ...notes] })
}

export const networkPhasesBlock: ReportBlock<NetworkPhasesBlockView> = {
  id: 'card.network_phases',
  defaultView: {},
  pickView: () => ({}),
  toDefinitionView: () => undefined,
  fromDefinitionView: () => ({}),
  available: networkPhasesAvailable,
  snapshot: ctx => snapshotNetworkPhases(ctx),
}
