import {
  browserFindingBaselineLabel, browserFindingReasonText, browserFindingsApi, browserFindingsStatusText, browserFindingTitle, browserScoreUnscoredText, formatBrowserMetric, sortBrowserFindings,
  type BrowserFinding, type RunBrowserFindings,
} from '../browserFindingsModel'
import { abortable, blockRunHasBrowserArea } from './browserBlockData'
import { throwIfAborted } from './stageWait'
import { DRILLDOWN_ROW_CAP, finishSnapshot, snapshotFact, snapshotTable, type StageSnapshotOptions } from './stageCapture'
import type { BlockContext, BlockSnapshot, ReportBlock, SnapshotFact } from './types'

// Browser findings (card.browser_findings): the run's server-side browser
// evaluation as BrowserFindingsPanel shows it — the qualified score, its
// components and the findings — read through the panel's own call.

export type BrowserFindingsBlockView = Record<string, never>

/** The project the Browser cards ask with (the page passes test.project_id || 'default'). */
export function browserBlockProjectId(ctx: BlockContext): string {
  return ctx.projectId || ctx.test?.project_id || 'default'
}

/** Whether the run pinned a browser policy; unknown without a report (as BrowserIntelligenceView decides it). */
function browserPolicyPinned(ctx: BlockContext): boolean | undefined {
  return ctx.report ? Boolean(ctx.report.manifest?.provenance?.policy_pins?.some(pin => pin.kind === 'browser_policy')) : undefined
}

function findingState(finding: BrowserFinding): string {
  return finding.state === 'active' ? (finding.severity || 'active').replace(/_/g, ' ') : `${finding.state}: ${browserFindingReasonText(finding.reason)}`
}

function worstDocuments(finding: BrowserFinding): string {
  return (finding.evidence.documents ?? []).map(document => `${formatBrowserMetric(finding.metric, document.value)} (document …${document.document_id.slice(-8)})`).join(', ') || '—'
}

export function browserFindingsSnapshot(state: RunBrowserFindings, ctx: BlockContext): Omit<BlockSnapshot, 'ref'> {
  const result = state.result
  const provisional = Boolean(state.provisional || result?.provisional)
  const liveTruncated = Boolean(state.live_truncated || result?.live_truncated)
  const notes: string[] = []
  if (provisional) notes.push(`Provisional live browser findings (non-verdict) — evaluated from active run evidence; baseline comparison is not evaluated live and will be replaced by the finalized archive verdict.${liveTruncated ? ' Live browser evidence reached its in-memory bound (live_truncated); the finalized archive evaluation will read the full retained archive.' : ''}`)
  if (!result) {
    notes.push(browserFindingsStatusText(state, { browserPolicyPinned: browserPolicyPinned(ctx), provisional }))
    return finishSnapshot({ scope: 'Browser findings · no evaluation result', notes })
  }
  const score = result.score
  const facts: SnapshotFact[] = [
    snapshotFact('Score', score.score !== undefined ? `${score.score.toFixed(1)}/100 (${score.severity.replace(/_/g, ' ')})` : browserScoreUnscoredText(score.unscored_reason),
      score.score === undefined ? 'neutral' : score.severity === 'good' ? 'good' : score.severity === 'poor' ? 'bad' : 'warn'),
    snapshotFact('Coverage', `${score.coverage.observed}/${score.coverage.required} required metrics observed`),
    ...(score.missing?.length ? [snapshotFact('Missing', score.missing.map(metric => metric.toUpperCase()).join(', '), 'warn')] : []),
    snapshotFact('Policy', `${result.policy.name || result.policy.id} revision ${result.policy.revision} (${result.policy.source === 'pinned' ? "the run's pinned policy" : 'requested'})${result.policy.sha256 ? ` · sha256 …${result.policy.sha256.slice(-8)}` : ''}`),
    snapshotFact('Score version', score.version),
    snapshotFact('Active', String(result.counts.active || 0), (result.counts.active || 0) > 0 ? 'bad' : 'neutral'),
    snapshotFact('Unscored', String(result.counts.unscored || 0)),
    snapshotFact('Suppressed', String(result.counts.suppressed || 0)),
  ]
  const components = snapshotTable([
    { label: 'Metric' }, { label: 'Weight', numeric: true }, { label: 'p75', numeric: true }, { label: 'Good / poor' }, { label: 'Component', numeric: true }, { label: 'Contribution', numeric: true }, { label: 'Samples', numeric: true },
  ], score.components.map(component => [
    `${component.metric.toUpperCase()}${component.required ? '' : ' (not weighted)'}`,
    String(component.weight),
    formatBrowserMetric(component.metric, component.observed),
    `${formatBrowserMetric(component.metric, component.good)} / ${formatBrowserMetric(component.metric, component.poor)}`,
    component.score !== undefined ? component.score.toFixed(1) : 'Unscored',
    component.contribution !== undefined ? component.contribution.toFixed(1) : '—',
    String(component.samples),
  ]), { caption: 'Score components' })
  const findings = sortBrowserFindings(result.findings)
  const findingTable = snapshotTable([
    { label: 'Finding' }, { label: 'State' }, { label: 'Summary' }, { label: 'Worst documents' }, { label: 'Baseline' },
  ], findings.map(finding => [
    `${browserFindingTitle(finding)}${finding.category === 'collection_health' ? ' (collection health)' : ''}`,
    findingState(finding),
    finding.summary,
    worstDocuments(finding),
    (finding.category === 'collection_health' ? '' : browserFindingBaselineLabel(finding.baseline)) || '—',
  ]), { caption: 'Findings', maxRows: DRILLDOWN_ROW_CAP })
  const shown = findingTable.table?.rows.length ?? 0
  const scope = findings.length > shown
    ? `Browser findings · first ${shown.toLocaleString('en-US')} of ${findings.length.toLocaleString('en-US')} findings`
    : `Browser findings · ${findings.length.toLocaleString('en-US')} ${findings.length === 1 ? 'finding' : 'findings'}`
  return finishSnapshot({
    scope,
    facts,
    tables: [components.table, findingTable.table],
    notes: [...notes, ...(findings.length > shown ? [`The first ${DRILLDOWN_ROW_CAP} findings are shown; ${findingTable.truncated.toLocaleString('en-US')} more are on the page.`] : []), ...result.notes],
  })
}

export async function snapshotBrowserFindings(ctx: BlockContext, options: StageSnapshotOptions = {}): Promise<Omit<BlockSnapshot, 'ref'>> {
  throwIfAborted(options.signal)
  const state = await abortable(browserFindingsApi.get(ctx.testId, { signal: options.signal, projectId: browserBlockProjectId(ctx) }), options.signal)
  return browserFindingsSnapshot(state, ctx)
}

/** Browser findings (card.browser_findings) have no view. */
export const browserFindingsBlock: ReportBlock<BrowserFindingsBlockView> = {
  id: 'card.browser_findings',
  defaultView: {},
  pickView: () => ({}),
  toDefinitionView: () => undefined,
  fromDefinitionView: () => ({}),
  available: ctx => Boolean(ctx.report) && blockRunHasBrowserArea(ctx),
  snapshot: (ctx, _view, _host, options) => snapshotBrowserFindings(ctx, options),
}
