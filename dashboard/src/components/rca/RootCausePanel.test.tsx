// @vitest-environment jsdom

import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import type { RootCauseRouteState } from '../../appRouting'
import type { RunArchiveReport } from '../../types'
import type { ExemplarPage, RcaAnalysisResponse } from '../../types/rca'
import RootCausePanel from './RootCausePanel'
import { formatRcaClock, formatRcaTime, normalizeRcaAssessment, rcaSignatureLabel } from './rcaModel'
import { rcaTestCharts, rcaTestImpact, rcaTestMappingCandidates, rcaTestReportView, rcaTestResponse, rcaTestSummary } from './rcaTestFixture'
import type { RcaHypothesisActions } from './RootCausePanel'
import type { RootCauseAnalysisModel } from './useRootCauseAnalysis'

const mocks = vi.hoisted(() => ({ mappings: { candidates: vi.fn(), list: vi.fn(async (): Promise<unknown[]> => []), create: vi.fn(), analyzeAgain: vi.fn() }, api: { getTestArchiveExemplars: vi.fn(), downloadTestArchiveArtifact: vi.fn(), getRootCauseCritiques: vi.fn(), getRootCauseWindowLinks: vi.fn(), getRootCauseCharts: vi.fn(), getRootCauseHandoff: vi.fn() } }))
vi.mock('../../hooks/api/rcaMappingsApi', () => ({ rcaMappingsApi: mocks.mappings }))
vi.mock('../../hooks/useApi', () => ({ useApi: () => mocks.api }))

const exemplar = (timestamp: string, trace: string) => ({
  population: 'transaction', name: 'Checkout', interval_start: timestamp, interval_end: timestamp, reason: 'slowest', trace_id: trace,
  duration_ms: 3100, success: false, status_code: 503, timestamp,
  links: [{ provider: 'dynatrace', connection_id: 'dt-1', url: `https://dt.example/trace/${trace}` }],
})

const report = {
  by_transaction: { Checkout: { transactions: 1200, errors: 12, error_pct: 1, avg_response_ms: 900, min_response_ms: 100, max_response_ms: 4000, p95_ms: 3100 } },
  error_patterns: [
    { signature: 'checkout-503', sample: 'HTTP 503 from /cart/checkout', count: 12, first_seen: '2026-10-05T12:03:40Z', latest_seen: '2026-10-05T12:05:10Z', actions: ['Checkout'] },
    { signature: 'login-401', sample: 'HTTP 401 from /login', count: 3, first_seen: '2026-10-05T12:03:40Z', latest_seen: '2026-10-05T12:04:10Z', actions: ['Login'] },
  ],
} as unknown as RunArchiveReport

function model(response: RcaAnalysisResponse | null, overrides: Partial<RootCauseAnalysisModel> = {}): RootCauseAnalysisModel {
  return {
    response: response?.assessment ? { ...response, assessment: normalizeRcaAssessment(response.assessment) } : response,
    loading: false, error: '', requesting: false, requestError: '', cancelError: null,
    request: vi.fn(), cancelling: false, cancel: vi.fn(), ended: [], reload: vi.fn(), ...overrides,
  }
}

describe('RootCausePanel', () => {
  let container: HTMLDivElement
  let root: Root
  const onRouteChange = vi.fn()

  beforeEach(() => {
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
    onRouteChange.mockReset()
    mocks.api.getRootCauseCritiques.mockReset().mockResolvedValue({ critiques: [] })
    mocks.api.getRootCauseWindowLinks.mockReset().mockResolvedValue({ links: [] })
    mocks.api.getRootCauseCharts.mockReset().mockResolvedValue({ analysis_id: 'rca-1', charts: [] })
    mocks.api.getTestArchiveExemplars.mockReset().mockResolvedValue({
      exemplars: [exemplar('2026-10-05T12:04:00Z', 'trace-in-1'), exemplar('2026-10-05T12:05:30Z', 'trace-in-2')],
      total: 2,
    } satisfies ExemplarPage)
  })

  afterEach(() => {
    act(() => root.unmount())
    container.remove()
  })

  const render = async (m: RootCauseAnalysisModel, route: RootCauseRouteState = {}, canAnalyze = true) => {
    await act(async () => {
      root.render(<RootCausePanel testId="run-1" model={m} report={report} history={[]} canAnalyze={canAnalyze} route={route} onRouteChange={onRouteChange} />)
    })
  }
  const button = (name: string) => Array.from(container.querySelectorAll('button')).find(b => b.textContent === name)

  it('copies a hypothesis as a ticket, for a viewer too', async () => {
    const writeText = vi.fn().mockResolvedValue(undefined)
    vi.stubGlobal('navigator', { ...navigator, clipboard: { writeText } })
    try {
      mocks.api.getRootCauseHandoff.mockReset().mockResolvedValueOnce('# Resource pressure').mockRejectedValueOnce(new Error('hypothesis not found'))
      await render(model(rcaTestResponse({ view: rcaTestReportView() })), {}, false)
      expect(container.textContent).toContain(`Decision needed: ${rcaTestReportView().decision}`)
      expect(button('Record as finding')).toBeUndefined()
      await act(async () => button('Copy as ticket')!.click())
      expect(mocks.api.getRootCauseHandoff).toHaveBeenCalledWith('run-1', 'rca-1', 'hypothesis-cpu')
      expect(writeText).toHaveBeenCalledWith('# Resource pressure')
      expect(container.querySelector('.rca-hypothesis-actions [role="status"]')?.textContent).toBe('Copied as a ticket, in Markdown.')
      await act(async () => button('Copy as ticket')!.click())
      expect(container.querySelector('.rca-hypothesis-actions [role="alert"]')?.textContent).toBe('hypothesis not found')
    } finally {
      vi.unstubAllGlobals()
    }
  })

  it('draws the cause against the symptom of the hypothesis in focus', async () => {
    const charts = rcaTestCharts()
    mocks.api.getRootCauseCharts.mockResolvedValue(charts)
    await render(model(rcaTestResponse()), { hypothesis: 'hypothesis-cpu' })
    expect(mocks.api.getRootCauseCharts).toHaveBeenCalledWith('run-1', 'rca-1', 'hypothesis-cpu', expect.objectContaining({ signal: expect.anything() }))
    const figure = container.querySelector('[aria-label="Cause against symptom"]')!
    // One panel each, never two measures on one scale.
    expect(Array.from(figure.querySelectorAll('.rca-timeline-axis')).map(p => p.textContent)).toEqual([
      'Symptom: Checkout · p95 latency (ms)', 'Cause: builtin:service.cpu.time · Dynatrace (%)', 'Stayed within its baseline: builtin:service.memory.usage · Dynatrace (%)', 'Load: Steady load (VUsers)'])
    expect(figure.textContent).toContain(`Checkout · p95 latency, between 300 and 600 ms; it began to change at ${formatRcaTime('2026-10-05T12:03:20Z')} ± 10 s`)
    expect(figure.textContent).toContain(`The load changed at ${formatRcaTime('2026-10-05T12:02:00Z')}`)
    expect(figure.textContent).not.toContain('Sampled:')
  })

  it('says when a chart is drawn from sampled points, and does without one', async () => {
    const charts = rcaTestCharts()
    charts.charts[0].sampled = true
    mocks.api.getRootCauseCharts.mockResolvedValue(charts)
    await render(model(rcaTestResponse()), { hypothesis: 'hypothesis-cpu' })
    expect(container.querySelector('[aria-label="Cause against symptom"]')!.textContent).toContain('Sampled: this analysis kept only some points')
    act(() => root.unmount())
    root = createRoot(container)
    mocks.api.getRootCauseCharts.mockRejectedValue(new Error('not found'))
    await render(model(rcaTestResponse()), { hypothesis: 'hypothesis-cpu' })
    expect(container.querySelector('[aria-label="Cause against symptom"]')).toBeNull()
    expect(container.querySelector('[aria-label="Cause evidence"]')).not.toBeNull()
    // A chart that failed to load is told from one there is not, and can be asked for again.
    expect(container.querySelector('.rca-investigation [role="alert"]')!.textContent).toContain('could not be loaded')
    mocks.api.getRootCauseCharts.mockResolvedValue({ analysis_id: 'rca-1', charts: [] })
    await act(async () => button('Retry')!.click())
    expect(container.querySelector('.rca-investigation [role="alert"]')).toBeNull()
    expect(container.textContent).toContain('There is no chart of the cause against the symptom')
  })

  it('names the change a cause rests on when no series is cited', async () => {
    const response = rcaTestResponse({ view: rcaTestReportView({ changes: ['Build changed'], changes_with_build: ['Build changed from cafe to beef'] }) })
    const a = response.assessment!
    const ref = { id: 'change-1', kind: 'run_metadata', locator: 'manifest.json#git_sha' }
    a.changes = [{ evidence: [ref] }] as unknown as typeof a.changes
    a.hypotheses[0] = { ...a.hypotheses[0], states: [], chain: [], symptoms: [], supporting: [ref] as typeof a.hypotheses[0]['supporting'] }
    await render(model(response), { hypothesis: 'hypothesis-cpu' })
    const evidence = container.querySelector('.rca-investigation section[aria-label="Cause evidence"]')!.textContent
    expect(evidence).toContain('Build changed from cafe to beef')
    expect(evidence).not.toContain('absence of competing evidence')
  })

  it('draws no beginning for a change that was there when first judged', async () => {
    const charts = rcaTestCharts()
    charts.charts[0].series[0].changed_throughout = true
    mocks.api.getRootCauseCharts.mockResolvedValue(charts)
    await render(model(rcaTestResponse()), { hypothesis: 'hypothesis-cpu' })
    const figure = container.querySelector('[aria-label="Cause against symptom"]')!
    expect(figure.textContent).toContain('it already differed from the baseline run when first judged, at')
    expect(figure.querySelector('[role="img"]')!.getAttribute('aria-label')).toBe('Symptom: Checkout · p95 latency (ms)')
  })

  it('shows the ticket when the browser refuses to copy it', async () => {
    vi.stubGlobal('navigator', { ...navigator, clipboard: { writeText: vi.fn().mockRejectedValue(new Error('denied')) } })
    try {
      mocks.api.getRootCauseHandoff.mockReset().mockResolvedValue('# Resource pressure')
      await render(model(rcaTestResponse({ view: rcaTestReportView() })))
      await act(async () => button('Copy as ticket')!.click())
      expect(container.querySelector<HTMLTextAreaElement>('textarea.rca-ticket')!.value).toBe('# Resource pressure')
      expect(document.activeElement).toBe(container.querySelector('textarea.rca-ticket'))
    } finally {
      vi.unstubAllGlobals()
    }
  })

  it('says the analysis could not be read when the run\'s summary has one', async () => {
    await render(model(null, { error: 'offline' }))
    expect(container.textContent).toBe('')
    await act(async () => { root.render(<RootCausePanel testId="run-1" model={model(null, { error: 'offline' })} report={report} history={[]} canAnalyze route={{}} onRouteChange={onRouteChange} liveSummary={rcaTestSummary()} />) })
    expect(container.textContent).toContain('offline')
  })

  it('does not open an analysis asked for on a run no longer shown', async () => {
    let answer: (value: unknown) => void = () => undefined
    const m = model(rcaTestResponse(), { request: vi.fn(() => new Promise(resolve => { answer = resolve })) as never })
    await render(m)
    await act(async () => Array.from(container.querySelectorAll('button')).find(b => /^(Analyze|Re-?analyze|Run)/i.test(b.textContent || ''))!.click())
    expect(m.request).toHaveBeenCalled()
    await act(async () => { root.render(<RootCausePanel testId="run-2" model={m} report={report} history={[]} canAnalyze route={{}} onRouteChange={onRouteChange} />) })
    onRouteChange.mockClear()
    await act(async () => answer({ analysis_id: 'rca-9' }))
    expect(onRouteChange).not.toHaveBeenCalled()
  })

  it('says which steps account for a change', async () => {
    const response = rcaTestResponse()
    await render(model(response))
    expect(container.textContent).not.toContain('Steps behind each change')
    const steps = ['POST /pay: +270 ms mean, 90% of the change', 'Other steps and overlap between parallel steps: −30 ms mean, -10% of the change']
    response.view!.contributions = [{ change: 'Checkout · p95 latency (+300 ms, against earlier intervals at the same load) from 2026-10-05 12:03:20 UTC', steps, hypotheses: [1, 2] }]
    await render(model({ ...response }))
    const text = container.textContent || ''
    expect(text).toContain('Steps behind each change (1)')
    expect(text).toContain(`Checkout · p95 latency (+300 ms, against earlier intervals at the same load) from ${formatRcaTime('2026-10-05T12:03:20Z')}`)
    for (const step of steps) expect(text).toContain(step)
  })

  it('says which hypotheses follow from which', async () => {
    const response = rcaTestResponse()
    await render(model(response))
    expect(container.textContent).not.toContain('Faults and what follows from them')
    response.view!.hypotheses[1].relation = ['Follows from #1 Resource pressure']
    response.view!.faults = ['#1 Resource pressure, with #2 Garbage collection']
    response.view!.unexplained = ['Checkout · p95 latency']
    await render(model({ ...response }))
    const text = container.textContent || ''
    expect(text).toContain('Follows from #1 Resource pressure')
    expect(text).toContain('#1 Resource pressure, with #2 Garbage collection')
    expect(text).toContain('Not explained: Checkout · p95 latency')
  })

  it('says what failed behind a change', async () => {
    const response = rcaTestResponse()
    await render(model(response))
    expect(container.textContent).not.toContain('Results behind each change')
    const change = 'Checkout · error rate (+80 pts, against earlier intervals at the same load)'
    response.view!.errors = [{ change, details: ['HTTP 5xx errors (mostly 503): 75% of the failures, +60 pts', 'First at 2026-10-05 12:03:20 UTC in POST /pay, HTTP 503: payment # unavailable'] }]
    await render(model({ ...response }))
    const text = container.textContent || ''
    expect(text).toContain('Results behind each change (1)')
    expect(text).toContain(change)
    expect(text).toContain('HTTP 5xx errors (mostly 503): 75% of the failures, +60 pts')
    // The server's times are UTC; the page's are the reader's.
    expect(text).toContain(`First at ${formatRcaTime('2026-10-05T12:03:20Z')} in POST /pay, HTTP 503: payment # unavailable`)
  })

  it('names the path to a slow dependency', async () => {
    const response = rcaTestResponse()
    response.view!.hypotheses[0].path = ['Checkout', 'POST /pay', 'http:payments']
    await render(model(response))
    const cards = container.querySelectorAll('.rca-hypothesis')
    expect(cards[0].textContent).toContain('Path: Checkout → POST /pay → http:payments')
    expect(cards[1].textContent).not.toContain('Path:')
  })

  it('presents the ranked hypotheses with what would disprove each', async () => {
    await render(model(rcaTestResponse()))
    const text = container.textContent || ''
    // The outcome counts the hypotheses and says how confident the leading one is.
    expect(text).toContain('2 supported hypotheses · #1 has medium confidence')
    expect(text).toContain('Validity unknown')
    expect(text).toContain('Load generator statistics are missing')
    const cards = container.querySelectorAll('.rca-hypothesis')
    expect(cards).toHaveLength(2)
    expect(cards[0].getAttribute('aria-label')).toBe('Hypothesis 1: Resource pressure')
    expect(cards[0].textContent).toContain('Medium confidence')
    // What it cost stands apart from how sure it is, in the server's words.
    expect([...cards[0].querySelectorAll('.rca-hypothesis-heading .rca-badge')].map(badge => [badge.textContent, badge.className])).toEqual([
      ['Medium confidence', 'rca-badge rca-badge-warning'], ['Minor impact', 'rca-badge rca-badge-warning'],
    ])
    expect([...cards[0].querySelectorAll('[aria-label="Impact"] li')].map(line => line.textContent)).toEqual(rcaTestImpact)
    expect(cards[0].textContent).toContain('builtin:service.cpu.time · Dynatrace (+60 pts) began before Checkout · p95 latency')
    expect(cards[0].textContent).toContain('Would disprove it: CPU stays below saturation while latency rises')
    expect(cards[0].textContent).toContain('Disproof check: not met. builtin:service.cpu.time · Dynatrace changed as the cause would.')
    expect([...cards[0].querySelectorAll('[aria-label="Next steps"] li')].map(step => [step.textContent, step.querySelector('a')?.getAttribute('href')])).toEqual(
      rcaTestReportView().hypotheses[0].next_steps!.map(step => [step.text, step.url]))
    expect(cards[0].textContent).toContain('Likely owner: Service owner')
    // An older analysis made no check.
    expect(cards[1].textContent).not.toContain('Disproof check')
    expect(cards[0].textContent).toContain('Contradicting evidence: None found.')
    expect(cards[0].textContent).toContain('Also supported: Garbage collection')
    expect(cards[1].textContent).toContain('jvm_gc_seconds_rate')
    expect(text).toContain('Evidence coverage (1 gaps)')
    expect(text).toContain('Validity caps confidence')
    // Rejected and unmeasured causes read differently.
    expect(text).toContain('Causes considered (2)')
    expect(container.querySelector('ul[aria-label="Observations"]')?.textContent).toBe('Oracle DB: Oracle database telemetry needs review (warning)lock waits peaked at 4.0.')
    expect(text).toContain(rcaTestReportView().causes_summary!)
    expect([...container.querySelectorAll('table[aria-label="Causes considered"] tbody tr')].map(row => [...row.children].map(cell => cell.textContent))).toEqual([
      ['Resource pressure', 'Supported', 'Hypothesis #1 (medium confidence)'],
      ['Database wait', 'Not measured', 'Nothing measured database waits'],
    ])
    expect(text).toContain('By symptom (1)')
    expect(text).toContain('Not measured: db wait')
    expect(text).toContain('1 causes cannot explain this kind of change.')
  })

  it('says why an analysis stored without verdicts lists no causes', async () => {
    const causes_summary = 'Not recorded by this analysis. Re-analyze the run to see ruled-out causes.'
    const response = rcaTestResponse({ view: rcaTestReportView({ causes: undefined, considered: undefined, causes_summary }) })
    await render(model(response))
    const causes = container.querySelector('[data-report-focus="rca-causes"]')!
    expect(causes.textContent).toBe(`Causes considered${causes_summary}`)
    expect(causes.querySelector('table')).toBeNull()
  })

  it('tells each symptom\'s causes in the server\'s words, and when its change began in the page\'s zone', async () => {
    const cause = (title: string, status: 'ruled_out' | 'not_supported', reason: string) => ({ title, verdict: 'contradicted', status, reasons: [reason] })
    const change = (began: string) => `Checkout · p95 latency (+300 ms, against earlier intervals at the same load) from ${began}`
    const view = rcaTestReportView({ considered: [
      { symptom: change('2026-10-05 12:03:20 UTC'), causes: [cause('Pool exhaustion', 'ruled_out', '60% headroom'), cause('Retries', 'not_supported', 'Retries stayed flat')] },
      { symptom: change('2026-10-05 12:40:00 UTC'), causes: [cause('Pool exhaustion', 'ruled_out', '55% headroom')] },
    ] })
    await render(model(rcaTestResponse({ view })))
    const tables = [...container.querySelectorAll('[data-report-focus="rca-causes"] details table')]
    expect(tables.map(table => table.querySelector('caption')!.textContent)).toEqual([change(formatRcaTime('2026-10-05T12:03:20Z')), change(formatRcaTime('2026-10-05T12:40:00Z'))])
    expect([...tables[0].querySelectorAll('tbody tr')].map(row => [...row.children].map(cell => cell.textContent))).toEqual([
      ['Pool exhaustion', 'Ruled out', '60% headroom'], ['Retries', 'Not supported (weak evidence)', 'Retries stayed flat'],
    ])
  })

  it('names the commits of a changed build as the server does', async () => {
    const view = rcaTestReportView({ changes: ['Build changed'], changes_with_build: ['Build changed from aaaa to bbbb'] })
    await render(model(rcaTestResponse({ view })))
    const changed = [...container.querySelectorAll('details')].find(d => d.querySelector('summary')?.textContent === 'Changed since the baseline (1)')!
    expect([...changed.querySelectorAll('li')].map(li => li.textContent)).toEqual(['Build changed from aaaa to bbbb'])
  })

  it('pins the analysis, hypothesis and window in the route when investigating', async () => {
    await render(model(rcaTestResponse()))
    await act(async () => button('Investigate')!.click())
    expect(onRouteChange).toHaveBeenCalledWith({ analysis: 'rca-1', rev: '2', hypothesis: 'hypothesis-cpu', window: '2026-10-05T12:01:25.000Z~2026-10-05T12:06:55.000Z' })
  })

  it('drills into the routed hypothesis within its window', async () => {
    await render(model(rcaTestResponse()), { analysis: 'rca-1', rev: '2', hypothesis: 'hypothesis-cpu', window: '2026-10-05T12:01:25.000Z~2026-10-05T12:06:55.000Z' })
    expect(mocks.api.getTestArchiveExemplars).toHaveBeenCalledWith('run-1', { name: 'Checkout', population: 'transaction', from: '2026-10-05T12:01:25.000Z', to: '2026-10-05T12:06:55.000Z', limit: 1000 },
      expect.objectContaining({ signal: expect.anything() }))
    const investigation = container.querySelector('.rca-investigation')!
    const text = investigation.textContent || ''
    expect(text).toContain(`Symptom: Checkout · p95 latency rose +300 ms from ${formatRcaTime('2026-10-05T12:03:20Z')} ± 10 s`)
    expect(text).toContain('Cause: builtin:service.cpu.time · Dynatrace rose +60 pts')
    // Without archived phase events, the load steps are inferred from the
    // detection levels: the first is before the window, the second inside.
    expect(text).toContain(`Load step to 20 VUsers at ${formatRcaTime('2026-10-05T12:02:00Z')}`)
    expect(text).not.toContain('Load step to 10 VUsers')
    expect(text).toContain('the load steps are inferred from its steady load levels')
    expect(mocks.api.downloadTestArchiveArtifact).not.toHaveBeenCalled()
    expect(text).toContain('Components: cart-service')
    expect(text).toContain(`Suspect run from ${formatRcaTime('2026-10-05T12:04:30Z')} to ${formatRcaTime('2026-10-05T12:04:40Z')}`)
    const traces = Array.from(investigation.querySelectorAll('a.rca-trace-link')).map(a => a.getAttribute('href'))
    expect(traces).toEqual(['https://dt.example/trace/trace-in-1', 'https://dt.example/trace/trace-in-2'])
    expect(investigation.querySelector('a.rca-trace-link')!.getAttribute('rel')).toBe('noopener noreferrer')
    expect(text).toContain('HTTP 503 from /cart/checkout')
    expect(text).not.toContain('HTTP 401 from /login')
    expect(text).toContain('1,200')

    await act(async () => button('Whole run')!.click())
    expect(onRouteChange).toHaveBeenLastCalledWith({ analysis: 'rca-1', rev: '2', hypothesis: 'hypothesis-cpu', window: undefined })
    await render(model(rcaTestResponse()), { analysis: 'rca-1', rev: '2', hypothesis: 'hypothesis-cpu' })
    expect(mocks.api.getTestArchiveExemplars).toHaveBeenLastCalledWith('run-1', { name: 'Checkout', population: 'transaction', from: undefined, to: undefined, limit: 1000 }, expect.anything())
    await act(async () => button('Close investigation')!.click())
    expect(onRouteChange).toHaveBeenLastCalledWith({ analysis: 'rca-1', rev: '2', hypothesis: undefined, window: undefined })
  })

  it('shows the level a hypothesis rests on when nothing changed', async () => {
    const response = rcaTestResponse()
    const a = response.assessment!
    a.state_evidence = [{ id: 'held', series: 'monitor/prometheus/prom/pool_used/0123456789ab', kind: 'pool', level: 'vusers=50', start: '', end: '', bound: 20, bound_source: 'measured', polarity: 'higher_is_worse', median: 19.5, utilization: 0.975, headroom: 0.025, saturated_share: 1, buckets: 36, state: 'saturated', throughout: true, evidence: [] }]
    a.hypotheses[0] = { ...a.hypotheses[0], states: ['held'], chain: [], symptoms: [] }
    await render(model(response), { analysis: 'rca-1', rev: '2', hypothesis: 'hypothesis-cpu' })
    const evidence = () => container.querySelector('.rca-investigation section[aria-label="Cause evidence"]')!.textContent
    expect(evidence()).toContain('pool_used · Prometheus stayed at 98% of its limit at vusers=50')
    expect(evidence()).not.toContain('absence of competing evidence')
    a.hypotheses[0] = { ...a.hypotheses[0], states: [] }
    await render(model(response), { analysis: 'rca-1', rev: '2', hypothesis: 'hypothesis-cpu' })
    expect(evidence()).not.toContain('absence of competing evidence')
    a.hypotheses[0] = { ...a.hypotheses[0], supporting: [] }
    await render(model(response), { analysis: 'rca-1', rev: '2', hypothesis: 'hypothesis-cpu' })
    expect(evidence()).toContain('absence of competing evidence')
  })

  it('marks the archived load-phase events on the timeline', async () => {
    let release!: (blob: Blob) => void
    mocks.api.downloadTestArchiveArtifact.mockReturnValue(new Promise<Blob>(resolve => { release = resolve }))
    await act(async () => {
      root.render(<RootCausePanel testId="run-1" model={model(rcaTestResponse())} report={{ ...report, manifest: { phase_events_file: 'phase_events.jsonl', phase_events_truncated: true } } as unknown as RunArchiveReport}
        history={[]} canAnalyze route={{ analysis: 'rca-1', rev: '2', hypothesis: 'hypothesis-cpu', window: '2026-10-05T12:01:25.000Z~2026-10-05T12:06:55.000Z' }} onRouteChange={onRouteChange} />)
    })
    expect(mocks.api.downloadTestArchiveArtifact).toHaveBeenCalledWith('run-1', 'phase_events.jsonl', expect.objectContaining({ signal: expect.anything() }))
    // Nothing is inferred while the archived events load.
    expect(container.querySelector('.rca-investigation')!.textContent).not.toContain('Load step')
    await act(async () => release(new Blob(['{"kind":"level_change","level":20,"target":"checkout","at":"2026-10-05T12:02:05Z"}\n'])))
    const text = container.querySelector('.rca-investigation')!.textContent || ''
    expect(text).toContain(`checkout stepped to 20 VUsers at ${formatRcaTime('2026-10-05T12:02:05Z')}`)
    expect(text).not.toContain('Load step to 20 VUsers')
    expect(text).not.toContain('inferred')
    expect(text).toContain('later ones are missing')
  })

  it('says when a link names a hypothesis or revision it does not have', async () => {
    await render(model(rcaTestResponse({ revision: 3 })), { analysis: 'rca-1', rev: '2', hypothesis: 'hypothesis-gone' })
    expect(container.textContent).toContain('The link named revision 2; showing revision 3.')
    expect(container.textContent).toContain('The linked hypothesis is not in this analysis.')
    expect(container.querySelector('.rca-investigation')).toBeNull()
  })

  it('lists the analysis\'s critiques apart from the assessment', async () => {
    mocks.api.getRootCauseCritiques.mockResolvedValue({ critiques: [
      { id: 'c1', analysis_id: 'rca-1', revision: 2, created_at: '2026-10-05T13:00:00Z', created_by: 'service-account:sa-1', author_kind: 'agent', model: 'deterministic-local', narrative: 'CPU rose 60 points before Checkout slowed.' },
    ] })
    await render(model(rcaTestResponse()))
    expect(mocks.api.getRootCauseCritiques).toHaveBeenCalledWith('run-1', 'rca-1', expect.anything())
    const critiques = container.querySelector('.rca-critiques')!
    expect(critiques.textContent).toContain('Critiques (1)')
    expect(critiques.textContent).toContain('Agent (deterministic-local) · service-account:sa-1')
    expect(critiques.textContent).toContain('CPU rose 60 points before Checkout slowed.')
    expect(critiques.textContent).toContain('may still go further than the analysis does')
  })

  it('says which critiques passed only the older narration check', async () => {
    const critique = { analysis_id: 'rca-1', revision: 2, created_at: '2026-10-05T13:00:00Z', author_kind: 'agent', narrative: 'A review.' }
    const advisory = { kind: 'missing_citation', text: 'A review.', offset: 0, detail: 'cites nothing' }
    mocks.api.getRootCauseCritiques.mockResolvedValue({ critiques: [
      { ...critique, id: 'current', check: { check_version: 2 } },
      { ...critique, id: 'passed-both', check: { check_version: 1 } },
      { ...critique, id: 'advised', check: { check_version: 1, advisories: [advisory, advisory] } },
      { ...critique, id: 'before-versions', check: {} },
    ] })
    await render(model(rcaTestResponse()))
    const [current, both, advised, before] = [...container.querySelectorAll('.rca-critiques li')].map(li => li.textContent)
    expect(current).not.toContain('older check')
    expect(both).not.toContain('older check')
    expect(advised).toContain('Passed only the older check')
    expect(advised).toContain('does not accept 2 things in it')
    expect(before).toContain('Passed only the older check')
    expect(before).not.toContain('does not accept')
  })

  it('offers no analysis where the project computes none', async () => {
    // Saved analyses stay readable; the controls say why none can be requested.
    await render(model(rcaTestResponse({ analysis_enabled: false })))
    expect(container.querySelector('[role="note"]')?.textContent).toContain('New analyses are not enabled for this project')
    expect(container.textContent).not.toContain('Re-analyze')
    await render(model(rcaTestResponse({ analysis_enabled: true })))
    expect(container.textContent).toContain('Re-analyze')
  })

  it('stays hidden where the project does not present v2', async () => {
    // An analyst is told the capability is off; others see nothing.
    await render(model(rcaTestResponse({ presented: false })))
    expect(container.querySelector('[role="note"]')?.textContent).toContain('not enabled for this project')
    await render(model(rcaTestResponse({ presented: false })), {}, false)
    expect(container.innerHTML).toBe('')
    // Before any response, a load or a failure shows only for a link that
    // names an analysis.
    await render(model(null, { loading: true, error: 'root-cause analysis storage unavailable' }))
    expect(container.innerHTML).toBe('')
    await render(model(null, { error: 'root-cause analysis not found' }), { analysis: 'rca-9' })
    expect(container.querySelector('[role="alert"]')!.textContent).toContain('root-cause analysis not found')
  })

  it('says when analyses run but are not shown', async () => {
    await render(model(rcaTestResponse({ presented: false, analysis_enabled: true })))
    const note = container.querySelector('[role="note"]')!.textContent
    expect(note).toContain('Root-cause analyses run for this project, but their results are not shown.')
    expect(note).not.toContain('not enabled')
  })

  it('says how the hypotheses are ordered, where a deeper cause or a consequence breaks the order by confidence', async () => {
    await render(model(rcaTestResponse()))
    expect(container.querySelector('.rca-ranking')!.textContent).toBe('2 hypotheses are listed, the highest confidence first, except that a cause comes before the dependency it lies behind, and what follows from a cause directly after it. Of equals, one whose disproof was observed does not lead. Each says what would disprove it.')
  })

  it('tells the analysis in the server\'s words, with its times in the page\'s zone', async () => {
    const response = rcaTestResponse()
    await render(model(response))
    const { narrative } = response.view!
    expect(container.querySelector('.rca-explanation')!.textContent).toBe(narrative!.headline)
    const claims = Array.from(container.querySelectorAll('.rca-narrative > div')).map(row => [row.querySelector('dt')!.textContent, row.querySelector('dd')!.textContent])
    expect(claims.map(([label]) => label)).toEqual(['What happened', 'When', 'How much', 'What is missing'])
    expect(claims[0][1]).toBe(narrative!.claims[0].text)
    expect(claims[1][1]).toBe(`Checkout · p95 latency began to change at ${formatRcaTime('2026-10-05T12:03:20Z')} ± 10 s and had not recovered when its load level ended at ${formatRcaTime('2026-10-05T12:06:00Z')}.`)
    // Without the controller's words the panel makes none of its own.
    await render(model(rcaTestResponse({ view: undefined })))
    expect(container.querySelector('.rca-explanation')).toBeNull()
  })

  it('cancels the pending analysis it shows, for editors only', async () => {
    const cancel = vi.fn().mockResolvedValue({ analysis_id: 'rca-2', revision: 3, state: 'cancelled', presented: true })
    const running = { analysis_id: 'rca-2', revision: 3, state: 'running' as const, presented: true, analysis_enabled: false }
    await render(model(running, { cancel }))
    await act(async () => button('Cancel analysis')!.click())
    expect(cancel).toHaveBeenCalledWith('rca-2')
    await render(model({ ...running, state: 'cancelled' }))
    expect(container.textContent!.match(/cancelled before it completed/g)).toHaveLength(1)
    expect(document.activeElement?.textContent).toBe('Analysis revision 3 was cancelled before it completed.')
    await render(model(running, { cancel, cancelling: true }))
    expect(button('Cancelling…')!.getAttribute('aria-disabled')).toBe('true')
    await act(async () => button('Cancelling…')!.click())
    expect(cancel).toHaveBeenCalledTimes(1)
    await render(model(running), {}, false)
    expect(button('Cancel analysis')).toBeUndefined()
    await render(model(rcaTestResponse()))
    expect(button('Cancel analysis')).toBeUndefined()
  })

  it('cancels a newer analysis beside the one it shows, and says when it had already ended', async () => {
    const latest = { analysis_id: 'rca-5', revision: 5, state: 'queued' as const, origin: 'automatic' as const, created_at: '2026-10-05T12:20:00Z' }
    const show = (cancel: RootCauseAnalysisModel['cancel']) => act(async () => {
      root.render(<RootCausePanel testId="run-1" model={model(rcaTestResponse(), { cancel })} report={report} history={[]} canAnalyze route={{}} onRouteChange={onRouteChange}
        liveSummary={rcaTestSummary({ state: 'queued', latest })} />)
    })
    const refused = vi.fn().mockResolvedValue(null)
    await show(refused)
    await act(async () => button('Cancel analysis')!.click())
    expect(refused).toHaveBeenCalledWith('rca-5')
    expect(container.textContent).toContain('revision 5 is queued')
    expect(container.textContent).not.toContain('had already ended')
    await show(vi.fn().mockResolvedValue({ ...latest, state: 'completed', presented: true }))
    await act(async () => button('Cancel analysis')!.click())
    expect(container.textContent).toContain('Analysis revision 5 had already completed.')
  })

  it('leaves the focus where the reader moved it, and drops the notice when another analysis starts', async () => {
    let answer!: (value: RcaAnalysisResponse) => void
    const running: RcaAnalysisResponse = { analysis_id: 'rca-2', revision: 3, state: 'running', presented: true }
    await render(model(running, { cancel: vi.fn(() => new Promise<RcaAnalysisResponse>(resolve => { answer = resolve })) }))
    await act(async () => button('Cancel analysis')!.click())
    const elsewhere = document.body.appendChild(document.createElement('input'))
    elsewhere.focus()
    await act(async () => answer({ ...running, state: 'failed' }))
    expect(container.textContent).toContain('Analysis revision 3 had already failed.')
    expect(document.activeElement).toBe(elsewhere)
    elsewhere.remove()
    await render(model({ ...running, analysis_id: 'rca-3', revision: 4 }))
    expect(container.textContent).not.toContain('had already failed')
  })

  it('says why a cancel failed only while the analysis is still pending', async () => {
    const running: RcaAnalysisResponse = { analysis_id: 'rca-2', revision: 3, state: 'running', presented: true }
    await render(model(running, { cancelError: { analysisId: 'rca-2', text: 'failed to cancel root-cause analysis' } }))
    expect(container.textContent).toContain('The analysis was not cancelled: failed to cancel')
    await render(model(rcaTestResponse(), { cancelError: { analysisId: 'rca-1', text: 'failed to cancel root-cause analysis' } }))
    expect(container.textContent).not.toContain('was not cancelled')
    // Another analysis that became pending since is one nobody tried to cancel.
    await render(model({ ...running, analysis_id: 'rca-3' }, { cancelError: { analysisId: 'rca-2', text: 'failed to cancel root-cause analysis' } }))
    expect(container.textContent).toContain('is running')
    expect(container.textContent).not.toContain('was not cancelled')
  })

  it('stays, with the focus on its heading, while a failed first load is tried again', async () => {
    const show = (overrides: Partial<RootCauseAnalysisModel>) => act(async () => {
      root.render(<RootCausePanel testId="run-1" model={model(null, overrides)} report={report} history={[]} canAnalyze route={{}} onRouteChange={onRouteChange} liveSummary={rcaTestSummary({ presented: true })} />)
    })
    await show({ error: 'archive unavailable' })
    button('Retry')!.focus()
    await act(async () => button('Retry')!.click())
    await show({ loading: true })
    expect(container.textContent).toContain('Loading the root-cause analysis…')
    expect(document.activeElement?.textContent).toBe('Root cause')
  })

  it('keeps the focus on a hypothesis action while it works, and starts no second one', async () => {
    let done!: (text: string) => void
    const recordFinding = vi.fn(() => new Promise<string>(resolve => { done = resolve }))
    const annotate = vi.fn()
    await act(async () => {
      root.render(<RootCausePanel testId="run-1" model={model(rcaTestResponse())} report={report} history={[]} canAnalyze route={{}} onRouteChange={onRouteChange} hypothesisActions={{ recordFinding, annotate, addNote: vi.fn() }} />)
    })
    button('Record as finding')!.focus()
    await act(async () => button('Record as finding')!.click())
    expect(button('Record as finding')!.getAttribute('aria-disabled')).toBe('true')
    expect(button('Record as finding')!.disabled).toBe(false)
    await act(async () => button('Annotate timeline')!.click())
    expect(annotate).not.toHaveBeenCalled()
    await act(async () => done('Recorded.'))
    expect(document.activeElement).toBe(button('Record as finding'))
    expect(button('Record as finding')!.getAttribute('aria-disabled')).toBeNull()
  })

  it('says what becomes of a newer analysis: pending beside a pinned one, or failed', async () => {
    const latest = { analysis_id: 'rca-5', revision: 5, state: 'running' as const, origin: 'automatic' as const, created_at: '2026-10-05T12:20:00Z' }
    const show = (state: 'running' | 'failed', pinned: boolean) => act(async () => {
      root.render(<RootCausePanel testId="run-1" model={model(rcaTestResponse())} report={report} history={[]} canAnalyze route={pinned ? { analysis: 'rca-1' } : {}} onRouteChange={onRouteChange}
        liveSummary={rcaTestSummary({ state, latest: { ...latest, state } })} />)
    })
    await show('running', false)
    expect(container.textContent).toContain('it replaces this view when it completes')
    await show('running', true)
    expect(container.textContent).not.toContain('it replaces this view')
    expect(container.textContent).toContain('Choose Show latest analysis when it completes')
    await show('failed', false)
    expect(container.textContent).toContain('A newer automatic analysis, revision 5, failed; this is an earlier one.')
  })

  it('does not tell another run about a cancel answered after the page moved on', async () => {
    let answer!: (value: RcaAnalysisResponse) => void
    const running: RcaAnalysisResponse = { analysis_id: 'rca-2', revision: 3, state: 'running', presented: true }
    const cancel = vi.fn(() => new Promise<RcaAnalysisResponse>(resolve => { answer = resolve }))
    await render(model(running, { cancel }))
    await act(async () => button('Cancel analysis')!.click())
    await act(async () => {
      root.render(<RootCausePanel testId="run-2" model={model(rcaTestResponse())} report={report} history={[]} canAnalyze route={{}} onRouteChange={onRouteChange} />)
    })
    await act(async () => answer({ ...running, state: 'cancelled' }))
    expect(container.textContent).not.toContain('was cancelled')
  })

  it('queues a new analysis and routes to it, or reloads the one already shown', async () => {
    const request = vi.fn().mockResolvedValueOnce({ analysis_id: 'rca-2', revision: 3, state: 'queued', presented: true })
    const reload = vi.fn()
    await act(async () => {
      root.render(<RootCausePanel testId="run-1" model={model(rcaTestResponse(), { request, reload })} report={report} history={[]} canAnalyze route={{ analysis: 'rca-1', rev: '2' }}
        baselineTestId="run-0" baselineName="Release 2 soak" onRouteChange={onRouteChange} />)
    })
    expect(container.textContent).toContain('Against baseline Release 2 soak')
    await act(async () => { (container.querySelector('.rca-enrich input') as HTMLInputElement).click() })
    await act(async () => button('Re-analyze')!.click())
    expect(request).toHaveBeenCalledWith({ enrich: true, baseline_test_id: 'run-0' })
    expect(onRouteChange).toHaveBeenLastCalledWith({ analysis: 'rca-2', rev: '3', hypothesis: undefined, window: undefined })

    request.mockResolvedValueOnce({ analysis_id: 'rca-1', revision: 2, state: 'completed', presented: true })
    await act(async () => button('Re-analyze')!.click())
    expect(reload).toHaveBeenCalled()
  })

  it('asks for page metrics as symptoms, and says when the analysis shown was asked for them', async () => {
    const request = vi.fn().mockResolvedValue(null)
    await render(model(rcaTestResponse(), { request }))
    expect(container.querySelector('.rca-facts')!.textContent).not.toContain('page metrics')
    const box = Array.from(container.querySelectorAll('label')).find(l => l.textContent === ' Page metrics as symptoms')!.querySelector('input')!
    await act(async () => box.click())
    await act(async () => button('Re-analyze')!.click())
    expect(request).toHaveBeenLastCalledWith({ enrich: false, browser_symptoms: true })
    await act(async () => box.click())
    await act(async () => button('Re-analyze')!.click())
    expect(request).toHaveBeenLastCalledWith({ enrich: false })
    const asked = rcaTestResponse()
    asked.assessment!.inputs.browser_symptoms = true
    await render(model(asked))
    expect(container.querySelector('.rca-facts')!.textContent).toContain('page metrics asked for as symptoms')
  })

  it('reports pending, empty and failed analyses and hides analysis for viewers', async () => {
    await render(model({ state: 'none', presented: true }), {}, false)
    expect(container.textContent).toContain('No root-cause analysis has completed for this run.')
    expect(button('Analyze')).toBeUndefined()
    await render(model({ analysis_id: 'rca-2', revision: 3, state: 'running', presented: true }))
    expect(container.querySelector('[role="status"]')!.textContent).toBe('Analysis revision 3 is running…')
    expect(button('Re-analyze')!.disabled).toBe(true)
    await render(model({ analysis_id: 'rca-2', revision: 3, state: 'failed', error: 'budget exhausted', presented: true }))
    expect(container.querySelector('[role="alert"]')!.textContent).toBe('The analysis failed: budget exhausted.')
  })

  it('says when the archive changed after the analysis read it', async () => {
    await render(model(rcaTestResponse()))
    expect(container.textContent).not.toContain('earlier revision')
    await render(model({ ...rcaTestResponse(), archive_changed: true }))
    expect(container.textContent).toContain("This analysis judged an earlier revision of the run's archive; evidence archived since is not in it. Re-analyze to include it.")
  })

  it('shows the run\'s largest changes on its timeline when no hypothesis is open', async () => {
    await render(model(rcaTestResponse()))
    const overview = container.querySelector('[aria-label="Largest changes"]')!
    expect(overview.getAttribute('data-report-focus')).toBe('rca-changes')
    expect(overview.textContent).toContain('Change: Checkout · p95 latency rose +300 ms')
    expect(overview.textContent).toContain(`Suspect run from ${formatRcaTime('2026-10-05T12:04:30Z')}`)
    await act(async () => Array.from(overview.querySelectorAll('button')).find(b => b.textContent === `Focus Checkout · p95 latency at ${formatRcaClock('2026-10-05T12:03:20Z')}`)!.click())
    expect(onRouteChange).toHaveBeenLastCalledWith({ analysis: 'rca-1', rev: '2', hypothesis: undefined, window: '2026-10-05T12:03:10.000Z~2026-10-05T12:06:00.000Z' })
    // A run whose hypotheses none support still shows what moved.
    await render(model(rcaTestResponse({ assessment: { ...rcaTestResponse().assessment!, outcome: 'no_supported_hypothesis', hypotheses: [] } })))
    expect(container.querySelector('.rca-ranking')).toBeNull()
    expect(container.querySelector('[aria-label="Largest changes"]')).not.toBeNull()
    // With a hypothesis open its own drill-down replaces the overview.
    await render(model(rcaTestResponse()), { analysis: 'rca-1', hypothesis: 'hypothesis-cpu' })
    expect(container.querySelector('[aria-label="Largest changes"]')).toBeNull()
  })

  it('says how likely a cause is and how confidence was measured, once it was', async () => {
    await render(model(rcaTestResponse()))
    expect(container.textContent).not.toContain('Probability:')
    expect(container.textContent).not.toContain('How confidence was measured')
    const view = rcaTestReportView()
    view.hypotheses[0].probability_text = 'about 81.5% of the labelled trials\' leading causes that scored like this one were right'
    view.confidence_model = ['Model m1 was fitted to 48 labelled trials and checked on 40 others.', 'Medium confidence: not given, for the labelled trials do not support it.']
    await render(model(rcaTestResponse({ view })))
    expect(container.querySelector('[aria-label="Hypothesis 1: Resource pressure"]')!.textContent).toContain('Probability: about 81.5% of the labelled trials')
    expect(container.querySelector('[aria-label="Hypothesis 2: Garbage collection"]')!.textContent).not.toContain('Probability:')
    expect(Array.from(container.querySelectorAll('[aria-label="How confidence was measured"] li')).map(li => li.textContent)).toEqual(view.confidence_model)
  })

  it('says what was tested against chance', async () => {
    await render(model(rcaTestResponse()))
    expect(container.textContent).not.toContain('Changes tested against chance')
    const change_tests = ['Symptoms: 4 tests for a change; 1 series not tested, with too little data to compare; 2 changes set aside as chance.', 'Causes: 9 tests for a change.']
    await render(model(rcaTestResponse({ view: rcaTestReportView({ change_tests }) })))
    expect(Array.from(container.querySelectorAll('[aria-label="Changes tested against chance"] li')).map(li => li.textContent)).toEqual(change_tests)
  })

  it('states the analysis origin and the series it judged', async () => {
    await render(model(rcaTestResponse({ origin: 'automatic' })))
    const facts = container.querySelector('.rca-facts')!.textContent || ''
    expect(facts).toContain('AnalysisAutomatic · revision 2')
    expect(facts).toContain('Series judged12 of 12 · Complete')
    expect(container.textContent).toContain('automatic analysis, revision 2')
  })

  it('says an automatic analysis is on its way before any has completed', async () => {
    const latest = { analysis_id: 'rca-5', revision: 5, state: 'queued' as const, origin: 'automatic' as const, created_at: '2026-10-05T12:20:00Z' }
    await act(async () => {
      root.render(<RootCausePanel testId="run-1" model={model({ state: 'none', presented: true })} report={report} history={[]} canAnalyze route={{}} onRouteChange={onRouteChange}
        liveSummary={rcaTestSummary({ state: 'queued', analysis_id: undefined, outcome: undefined, top_hypothesis: undefined, latest })} />)
    })
    expect(container.textContent).toContain('Automatic analysis revision 5 is queued; it replaces this view when it completes.')
    expect(container.textContent).not.toContain('No root-cause analysis has completed')
    expect(button('Analyze')!.disabled).toBe(true)
    await act(async () => {
      root.render(<RootCausePanel testId="run-1" model={model({ state: 'none', presented: true })} report={report} history={[]} canAnalyze route={{}} onRouteChange={onRouteChange}
        liveSummary={rcaTestSummary({ state: 'failed', analysis_id: undefined, outcome: undefined, top_hypothesis: undefined, latest: { ...latest, state: 'failed' } })} />)
    })
    expect(container.querySelector('[role="alert"]')!.textContent).toBe("The run's automatic analysis failed. Analyze to try again.")
  })

  it('points an analyst at the project\'s analysis settings when root cause is off', async () => {
    await act(async () => {
      root.render(<RootCausePanel testId="run-1" model={model(rcaTestResponse({ presented: false }))} report={report} history={[]} canAnalyze route={{}} onRouteChange={onRouteChange} settingsHref="#/settings?setting=analysis" />)
    })
    const link = container.querySelector('[role="note"] a')!
    expect(link.textContent).toBe('Settings › Workspaces › Project analysis')
    expect(link.getAttribute('href')).toBe('#/settings?setting=analysis')
    await render(model(rcaTestResponse({ presented: false })))
    expect(container.textContent).toContain('A project administrator turns it on in Settings › Workspaces › Project analysis.')
  })

  it('says what to connect for the causes it could not judge', async () => {
    const assessment = rcaTestResponse().assessment!
    const coverage_guidance = [
      { signature: 'garbage_collection', missing_kinds: ['gc'], text: 'Nothing measured garbage collection.', suggestions: [{ action: 'add_metric' as const, kind: 'gc', pack: 'prometheus-query', preset: 'jvm_gc_seconds_rate', source_id: 'prom', text: 'Add the preset jvm_gc_seconds_rate.' }] },
      { signature: 'network_phase', missing_kinds: ['dns'], text: 'Nothing measured DNS lookup time.', suggestions: [{ action: 'run_evidence' as const, kind: 'dns', text: 'The run measures this itself.' }] },
    ]
    const view = rcaTestReportView({ causes: coverage_guidance.map(g => ({ signature: g.signature, title: rcaSignatureLabel(g.signature), status: 'not_measured', reason: g.text, symptom_count: 1, applicable_symptom_count: 1, measure_with: g.suggestions.map(s => s.text) })) })
    const render = (monitorSourcesHref?: string) => act(async () => {
      root.render(<RootCausePanel testId="run-1" model={model(rcaTestResponse({ view, assessment: { ...assessment, coverage_guidance } }))} report={report} history={[]} canAnalyze route={{}} onRouteChange={onRouteChange} monitorSourcesHref={monitorSourcesHref} />)
    })
    await render('/monitoring?tab=sources')
    const causes = [...container.querySelectorAll('table[aria-label="Causes considered"] tbody tr')]
    expect(causes.map(c => c.textContent)).toEqual([
      'Garbage collectionNot measuredNothing measured garbage collection.Add the preset jvm_gc_seconds_rate. · Monitor sources',
      'Network phase delayNot measuredNothing measured DNS lookup time.The run measures this itself.',
    ])
    expect(causes[0].querySelector('a')?.getAttribute('href')).toBe('/monitoring?tab=sources')
    await render()
    expect(container.querySelector('table[aria-label="Causes considered"] a')).toBeNull()
  })

  it('names the monitor sources behind a coverage gap with links to their evidence', async () => {
    const assessment = rcaTestResponse().assessment!
    const coverage = [{ evidence: 'monitor_sources', status: 'partial' as const, detail: '2 sources, 1 incomplete', sources: [{ id: 'elastic-logs', pack: 'elastic-query', state: 'failed', reason: 'query_failed', required: true }, { id: 'prom', pack: 'prometheus', state: 'completed' }] }]
    await act(async () => {
      root.render(<RootCausePanel testId="run-1" model={model(rcaTestResponse({ assessment: { ...assessment, coverage } }))} report={report} history={[]} canAnalyze route={{}} onRouteChange={onRouteChange}
        monitorEvidenceHref="#/report/run-1?section=evidence&focus=monitor-evidence" monitorSourcesHref="#/monitoring?category=telemetry" />)
    })
    const gaps = container.querySelector('[aria-label="Monitor sources with gaps"]')!
    expect(gaps.textContent).toContain('elastic-query source elastic-logs (required): Query failed')
    expect(gaps.textContent).not.toContain('prom')
    expect(Array.from(gaps.querySelectorAll('a')).map(a => a.getAttribute('href'))).toEqual(['#/report/run-1?section=evidence&focus=monitor-evidence', '#/monitoring?category=telemetry'])
  })

  it('says when a cause began, whether it recovered and that it is only a place, as the server does', async () => {
    const view = rcaTestResponse().view!
    const told = { ...view.hypotheses[0], onset: '2026-10-05T12:03:20Z', onset_uncertainty_ms: 10_000, onset_symptom: 'Checkout · p95 latency', episodes: 3, recovery: 'not recovered when its load level ended', ended_at: '2026-10-05T12:06:00Z', place_only: true }
    const show = async (hypothesis: typeof told & { changed_throughout?: boolean; duration_note?: string }) => {
      await render(model(rcaTestResponse({ view: { ...view, hypotheses: [hypothesis, view.hypotheses[1]] }, link_problems: [{ provider: 'dynatrace', connection_id: 'dt', setting: 'entity_template', reason: "link must point at its connection's own host" }] })))
      return Array.from(container.querySelectorAll('.rca-hypothesis')).map(card => card.textContent || '')
    }
    const [first, second] = await show(told)
    expect(first).toContain(`Onset: ${formatRcaTime(told.onset)} ± 10 s (Checkout · p95 latency), in 3 episodes`)
    expect(first).toContain(`Recovery: Not recovered when its load level ended, at ${formatRcaTime(told.ended_at)}`)
    expect(first).toContain('Where, not why')
    expect(second).not.toMatch(/Onset:|Recovery:|Where, not why/)
    expect(first).not.toContain('Duration:')
    expect(container.textContent).toContain("Entity links to Dynatrace connection dt are not shown, because that link setting no longer works: link must point at its connection's own host. Correct it in the connection's settings.")
    const [unknown] = await show({ ...told, duration_note: 'seen changed for 4 min in all; whether it lasted in between is not known' })
    expect(unknown).toContain('in at least 3 episodes')
    expect(unknown).toContain('Duration: Seen changed for 4 min in all; whether it lasted in between is not known')
    expect((await show({ ...told, changed_throughout: true }))[0]).toContain('Onset: Already differed from the baseline run when first judged, at')
  })

  it('leads with the hypothesis the server leads with, whatever its rank', async () => {
    const response = rcaTestResponse()
    const view = response.view!
    await render(model({ ...response, view: { ...view, hypotheses: [view.hypotheses[1], view.hypotheses[0]] } }))
    expect(Array.from(container.querySelectorAll('.rca-hypothesis .rca-rank')).map(rank => rank.textContent)).toEqual(['#2', '#1'])
    expect(container.textContent).toContain('2 supported hypotheses · #2 has')
  })

  it('hands a hypothesis to the report\'s other tools for editors', async () => {
    const actions: RcaHypothesisActions = {
      recordFinding: vi.fn().mockResolvedValue('Added to the Executive report\'s findings.'),
      annotate: vi.fn().mockRejectedValue(new Error('This hypothesis has no onset to place on the timeline.')),
      addNote: vi.fn(),
    }
    await act(async () => {
      root.render(<RootCausePanel testId="run-1" model={model(rcaTestResponse())} report={report} history={[]} canAnalyze route={{}} onRouteChange={onRouteChange} hypothesisActions={actions} onCopyLink={vi.fn()} />)
    })
    const first = container.querySelectorAll('.rca-hypothesis')[0]
    const action = (name: string) => Array.from(first.querySelectorAll('button')).find(b => b.textContent === name)!
    expect(action('Record as finding').title).toMatch(/^Adds a (major|minor|info) finding/)
    await act(async () => action('Record as finding').click())
    expect(actions.recordFinding).toHaveBeenCalledWith(expect.objectContaining({ id: 'hypothesis-cpu' }), expect.objectContaining({ analysis_id: 'rca-1' }))
    expect(first.querySelector('[role="status"]')!.textContent).toBe("Added to the Executive report's findings.")
    await act(async () => action('Annotate timeline').click())
    expect(first.querySelector('[role="alert"]')!.textContent).toBe('This hypothesis has no onset to place on the timeline.')
    await act(async () => action('Add test note').click())
    expect(actions.addNote).toHaveBeenCalled()
    expect(button('Copy analysis link')).toBeDefined()
    // Viewers get none of them.
    await render(model(rcaTestResponse()))
    expect(Array.from(container.querySelectorAll('.rca-hypothesis-actions button')).every(b => b.textContent === 'Copy as ticket')).toBe(true)
  })

  it('opens the hypothesis span in the run\'s trace providers', async () => {
    mocks.api.getRootCauseWindowLinks.mockResolvedValue({ links: [{ provider: 'elasticsearch', connection_id: 'elk-1', url: 'https://kibana.example/app/discover#/?_g=(time:(from:a,to:b))' }] })
    await render(model(rcaTestResponse()), { analysis: 'rca-1', hypothesis: 'hypothesis-cpu' })
    expect(mocks.api.getRootCauseWindowLinks).toHaveBeenCalledWith('run-1', '2026-10-05T12:01:25.000Z', '2026-10-05T12:06:55.000Z', expect.objectContaining({ signal: expect.anything() }))
    const links = container.querySelector('.rca-window-links')!
    expect(links.textContent).toContain('Open the hypothesis span in Elasticsearch')
    expect(links.querySelector('a')!.getAttribute('target')).toBe('_blank')
  })

  it('shows the browser baseline selection receipt and rejected candidates even when no baseline run was selected', async () => {
    const assessment = rcaTestResponse().assessment!
    await render(model(rcaTestResponse({
      assessment: {
        ...assessment,
        inputs: { ...assessment.inputs, browser_selection: 'sha256:receipt-9999' },
        browser_baseline: undefined,
        browser_selection: {
          version: 'browser_selection.v1',
          status: 'not_selected',
          inventory_count: 2,
          policy: 'policy-1@3',
          reasons: ['no_compatible_candidate'],
          rejected: [
            { test_id: 'cand-run-1', digest: '0123456789abcdef', reasons: ['policy_revision_mismatch', 'step_topology_mismatch'] },
            { test_id: 'cand-run-2', reasons: ['clock_unqualified'] },
          ],
        },
      },
    })))
    const section = container.querySelector('.rca-browser-baseline')!
    expect(section).not.toBeNull()
    const text = section.textContent || ''
    expect(text).toContain('Browser baseline (selection: not selected)')
    expect(text).toContain('Selection receipt (browser_selection.v1): Not selected · policy policy-1@3 · 2 candidates inspected · receipt …ipt-9999.')
    expect(text).toContain('Selection reasons: No compatible candidate.')
    expect(text).toContain('Rejected cand-run-1: Policy revision mismatch, Step topology mismatch (archive …89abcdef)')
    expect(text).toContain('Rejected cand-run-2: Clock unqualified')
  })

  it.each([[undefined, undefined, 'run-0'], ['run-0', true, undefined], ['run-0', undefined, 'run-0'], [undefined, true, undefined]])('analyzes an older run again as it was asked (receipt of %s, automatic %s)', async (receipt, automatic, named) => {
    const response = rcaTestResponse()
    const assessment = response.assessment!
    const offered = rcaTestMappingCandidates()
    assessment.mapping_opportunities = [{ ...offered.candidates[0], impact: offered.candidates[0].runs[0].impact }]
    assessment.hypotheses[1].mapping_opportunity_ids = ['mapping-cart']
    if (receipt) assessment.baseline_selection = { version: 'baseline_selection.v1', status: 'selected', inventory_count: 1, inspected: 1, selected_test_id: receipt }
    response.baseline_automatic = automatic
    response.request = { enrich: true, baseline_test_id: 'run-0' }
    mocks.mappings.candidates.mockResolvedValue({ candidates: [], analyses_read: 50 })
    mocks.mappings.create.mockResolvedValue({})
    const { dependency, provider, entity_id } = offered.candidates[0]
    mocks.mappings.list.mockResolvedValueOnce([]).mockResolvedValueOnce([]).mockResolvedValueOnce([{ id: 'm1', name: 'm1', revision: 1, definition: { dependency, provider, entity_id, decision: 'approved' } }])
    mocks.mappings.analyzeAgain.mockClear()
    mocks.mappings.analyzeAgain.mockResolvedValue({ analysis_id: 'rca-9', state: 'queued' })
    await act(async () => { root.render(<RootCausePanel testId="run-1" model={model(response)} report={report} history={[]} canAnalyze route={{}} onRouteChange={onRouteChange} projectId="p1" />) })
    await act(async () => { button('Review mapping')!.click() })
    await vi.waitFor(() => expect(button('Approve')).toBeTruthy())
    await act(async () => { button('Approve')!.click() })
    await vi.waitFor(() => expect(button('Analyze again')).toBeTruthy())
    await act(async () => { button('Analyze again')!.click() })
    const asked = mocks.mappings.analyzeAgain.mock.calls[0][0]
    expect(asked).toMatchObject({ test_id: 'run-1', enrich: true })
    expect(asked.baseline_test_id).toBe(named)
  })

  it('leads from a hypothesis to the undecided mapping that would help it', async () => {
    const response = rcaTestResponse()
    const assessment = response.assessment!
    const offered = rcaTestMappingCandidates()
    assessment.mapping_opportunities = [{ ...offered.candidates[0], impact: offered.candidates[0].runs[0].impact }]
    assessment.hypotheses[1].mapping_opportunity_ids = ['mapping-cart']
    mocks.mappings.candidates.mockResolvedValue(offered)
    const show = (projectId?: string, canAnalyze = true) => act(async () => {
      root.render(<RootCausePanel testId="run-1" model={model(response)} report={report} history={[]} canAnalyze={canAnalyze} route={{}} onRouteChange={onRouteChange} projectId={projectId} />)
    })
    await show()
    const text = 'If http:cart.shop.local is cart-service (service, Dynatrace), approving that would raise Garbage collection from low to medium confidence.'
    const card = container.querySelector('[aria-label="Hypothesis 2: Garbage collection"]')!
    // The reason stays; without a project there is nowhere to decide it.
    expect(card.textContent).toContain('approve the dependency\'s mapping to connect it')
    expect(card.textContent).toContain(text)
    expect(button('Review mapping')).toBeUndefined()
    expect(container.querySelector('[aria-label="Hypothesis 1: Resource pressure"]')!.textContent).not.toContain('Undecided')

    await show('p1', false)
    expect(mocks.mappings.candidates).not.toHaveBeenCalled()
    await act(async () => { button('Review mapping')!.click() })
    await vi.waitFor(() => expect(container.querySelector('[aria-label="http:cart.shop.local is cart-service (service, Dynatrace)"]')).toBeTruthy())
    expect(document.activeElement?.getAttribute('aria-label')).toBe('http:cart.shop.local is cart-service (service, Dynatrace)')
    expect(container.textContent).toContain('Your role in this project can view mappings but not decide them.')
    expect(button('Approve')).toBeUndefined()
  })
})
