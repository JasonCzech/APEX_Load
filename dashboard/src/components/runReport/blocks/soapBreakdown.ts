import type { RunArchiveActionStats, RunArchiveReport } from '../../../types'
import { formatFixed, formatPercentValue } from '../../../utils/numberFormat'
import { reportTime, reportTimeZone } from '../metricVocabulary'
import { MISSING_VALUE } from '../reportPresentation'
import { reportScope, scopeLead } from './filterScope'
import { DRILLDOWN_ROW_CAP, finishSnapshot, snapshotFact, snapshotTable, truncationNote } from './stageCapture'
import type { BlockContext, BlockSnapshot, ReportBlock } from './types'

/**
 * The SOAP breakdown (card.soap_breakdown): the fault summary by code and
 * category and the fault trend (Errors, `renderEvidence('report-soap-faults')`)
 * and the SOAP operation summary (Performance, "Protocol, region, and network
 * breakdowns"). Both are drawn inside TestExecutionArchive, which this block
 * does not import (it is on the Test execution route's static graph): the
 * tables are built from the report with the archive card's labels and
 * formatting mirrored. No figure: the card draws tables, not a chart (the
 * payload trend is card.payload's).
 */
export type SoapBreakdownBlockView = Record<string, never>

// The archive card's formatting (TestExecutionArchive's formatArchive* helpers).
const archiveCount = (value: number | undefined) => value === undefined || Number.isNaN(value) ? MISSING_VALUE : value.toLocaleString()
const archiveNumber = (value: number | undefined) => value === undefined || Number.isNaN(value) ? MISSING_VALUE : formatFixed(value, 1)
const archivePercent = (value: number | undefined) => value === undefined || Number.isNaN(value) ? MISSING_VALUE : formatPercentValue(value, 2)

/** Counts busiest first, then by name (buildArchiveCountEntries). */
export function soapCountEntries(counts?: Record<string, number>): Array<[string, number]> {
  return Object.entries(counts || {}).sort((left, right) => right[1] - left[1] || left[0].localeCompare(right[0]))
}

function countSummary(counts?: Record<string, number>): string {
  const entries = soapCountEntries(counts)
  return entries.length ? entries.map(([name, count]) => `${name} (${count})`).join(', ') : MISSING_VALUE
}

/** A minute bucket as the trend table prints it, in the viewer's zone (the report's cell form). */
function bucketTime(value: string | undefined, timeZone: string | undefined): string {
  return reportTime(value, 'cell', { timeZone, fallback: MISSING_VALUE })
}

function parts(report: RunArchiveReport | null | undefined) {
  return {
    codes: soapCountEntries(report?.by_soap_fault_code),
    categories: soapCountEntries(report?.by_soap_fault_category),
    trend: [...(report?.soap_fault_timeline || [])].sort((left, right) => left.timestamp.localeCompare(right.timestamp)),
    operations: Object.entries(report?.by_soap_operation || {}).sort((left, right) => right[1].transactions - left[1].transactions) as Array<[string, RunArchiveActionStats]>,
  }
}

export function soapBreakdownAvailable(ctx: Pick<BlockContext, 'report'>): boolean {
  const { codes, categories, trend, operations } = parts(ctx.report)
  return codes.length > 0 || categories.length > 0 || trend.length > 0 || operations.length > 0
}

export async function snapshotSoapBreakdown(ctx: BlockContext): Promise<Omit<BlockSnapshot, 'ref'>> {
  const { codes, categories, trend, operations } = parts(ctx.report)
  // The SOAP evidence is the slice's; the selected items do not narrow it.
  const filtered = reportScope(ctx, { slice: true })
  const notes: string[] = [...filtered.notes]
  const totalFaults = codes.reduce((sum, [, count]) => sum + count, 0)
  const facts = [
    snapshotFact('SOAP faults', totalFaults.toLocaleString(), totalFaults > 0 ? 'bad' : 'good'),
    snapshotFact('Fault codes', codes.length.toLocaleString()),
    snapshotFact('SOAP operations', operations.length.toLocaleString()),
  ]
  const codeTable = snapshotTable([{ label: 'Code' }, { label: 'Count', numeric: true }], codes.map(([name, count]) => [name, String(count)]), { caption: 'Fault codes' })
  const categoryTable = snapshotTable([{ label: 'Category' }, { label: 'Count', numeric: true }], categories.map(([name, count]) => [name, String(count)]), { caption: 'Fault categories' })
  const trendTable = snapshotTable(
    [{ label: 'Bucket' }, { label: 'Total faults', numeric: true }, { label: 'Codes' }, { label: 'Categories' }],
    trend.map(bucket => [bucketTime(bucket.timestamp, ctx.timeZone), String(bucket.total), countSummary(bucket.by_code), countSummary(bucket.by_category)]),
    { caption: 'SOAP fault trend (minute buckets)', maxRows: DRILLDOWN_ROW_CAP },
  )
  const operationTable = snapshotTable(
    [{ label: 'Operation' }, { label: 'Count', numeric: true }, { label: 'Errors', numeric: true }, { label: 'Error rate', numeric: true }, { label: 'Avg (ms)', numeric: true }, { label: 'Max (ms)', numeric: true }],
    operations.map(([name, stats]) => [name, archiveCount(stats.transactions), archiveCount(stats.errors), archivePercent(stats.error_pct), archiveNumber(stats.avg_response_ms), archiveNumber(stats.max_response_ms)]),
    { caption: 'SOAP operation summary' },
  )
  const firstBucket = trend.find(bucket => bucket.timestamp)?.timestamp
  if (firstBucket) notes.push(`Fault-trend times in ${reportTimeZone(firstBucket, ctx.timeZone)}.`)
  if (codeTable.truncated) notes.push(`Fault codes: ${truncationNote(codeTable.table?.rows.length ?? 0, codeTable.truncated)}`)
  if (categoryTable.truncated) notes.push(`Fault categories: ${truncationNote(categoryTable.table?.rows.length ?? 0, categoryTable.truncated)}`)
  if (trendTable.truncated) notes.push(`SOAP fault trend: ${truncationNote(trendTable.table?.rows.length ?? 0, trendTable.truncated)}`)
  if (operationTable.truncated) notes.push(`SOAP operations: ${truncationNote(operationTable.table?.rows.length ?? 0, operationTable.truncated)}`)
  return finishSnapshot({
    scope: `SOAP · ${scopeLead(filtered.parts, 'whole run')}${trendTable.truncated ? ` · first ${DRILLDOWN_ROW_CAP} of ${trend.length.toLocaleString('en-US')} fault-trend buckets` : ''}`,
    facts,
    tables: [codeTable.table, categoryTable.table, trendTable.table, operationTable.table],
    notes,
  })
}

export const soapBreakdownBlock: ReportBlock<SoapBreakdownBlockView> = {
  id: 'card.soap_breakdown',
  defaultView: {},
  pickView: () => ({}),
  toDefinitionView: () => undefined,
  fromDefinitionView: () => ({}),
  available: soapBreakdownAvailable,
  snapshot: ctx => snapshotSoapBreakdown(ctx),
}
