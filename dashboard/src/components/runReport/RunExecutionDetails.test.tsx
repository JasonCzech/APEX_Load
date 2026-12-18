// @vitest-environment jsdom
import { act, StrictMode, type ReactNode } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { MetricsHistoryPoint, RunArchiveReport, TestSummary } from '../../types'
import RunExecutionDetails, { RetainedRunDiagnostics, RetainedRunMetrics } from './RunExecutionDetails'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

const captured = vi.hoisted(() => ({ chart: [] as Array<Record<string, number | undefined>>, exportRows: [] as Array<Record<string, unknown>> }))

vi.mock('recharts', () => ({
  ResponsiveContainer: ({ children }: { children?: ReactNode }) => <div>{children}</div>,
  ComposedChart: ({ children, data }: { children?: ReactNode; data: Array<Record<string, number | undefined>> }) => { captured.chart = data; return <div>{children}</div> },
  CartesianGrid: () => null,
  Tooltip: () => null,
  ReferenceArea: () => null,
  ReferenceLine: () => null,
  XAxis: () => null,
  YAxis: () => null,
  Area: () => null,
  Line: () => null,
}))
vi.mock('../SeriesChartExport', () => ({
  default: ({ rows, children }: { rows: Array<Record<string, unknown>>; children?: ReactNode }) => { captured.exportRows = rows; return <div>{children}</div> },
}))
vi.mock('../TelemetryPolicy', () => ({ default: ({ embedded }: { embedded?: boolean }) => <section aria-label="Telemetry budget policy" data-embedded={embedded ? 'true' : undefined} /> }))
vi.mock('../TelemetryAcceptanceVerdict', () => ({ default: () => null }))

const START = Date.parse('2026-10-11T22:00:00Z')
const run: TestSummary = {
  id: 'run-1', name: 'Run', status: 'COMPLETE', duration: '2m', total_vusers: 4, created_at: '',
  started_at: '2026-10-11T22:00:00Z', ended_at: '2026-10-11T22:02:00Z',
  groups: [{ name: 'Browse', script_id: 's', script_name: 'Browse', protocol: 'http', vusers: 4, ramp_up: '40s' }],
} as TestSummary
const manifestModel = { manifest: null, manifestError: '', manifestLoading: false, reloadManifest: vi.fn() } as never

describe('RunExecutionDetails load timeline', () => {
  let container: HTMLDivElement
  let root: Root
  beforeEach(() => {
    captured.chart = []
    captured.exportRows = []
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
  })
  afterEach(() => {
    act(() => root.unmount())
    container.remove()
  })

  it('draws the plan as the engine ran it with the observed samples on the run clock', async () => {
    const history = [2000, 12_000].map((offset, index) => ({ time: '', timestampMs: START + offset, vusers: index + 1 }) as MetricsHistoryPoint)
    await act(async () => root.render(<RunExecutionDetails test={run} report={null} history={history} manifestModel={manifestModel} />))

    const timeline = container.querySelector('[aria-label="Execution load timeline"]')!
    expect(timeline.textContent).toContain("The plan is the engine's schedule")
    expect(timeline.textContent).not.toContain('not a ramp schedule')
    expect(timeline.querySelector('.load-plan-legend')?.textContent).toBe('BrowseObserved VUsers')
    // One VUser every 10 s; the samples sit at 2 s and 12 s from the start.
    expect(captured.chart.filter(row => row.observedVusers !== undefined).map(row => [row.second, row.group0, row.observedVusers])).toEqual([[2, 1, 1], [12, 2, 2]])
    // The export holds the planned steps and the observed samples.
    expect(captured.exportRows.filter(row => 'planned' in row).map(row => [row.second, row.planned])).toEqual(expect.arrayContaining([[0, 1], [10, 2], [20, 3], [30, 4]]))
    expect(captured.exportRows.filter(row => 'vusers' in row).map(row => [row.second, row.vusers])).toEqual([[2, 1], [12, 2]])
  })

  it('leaves calibration receipts of groups the run does not have out of the receipt table', async () => {
    const receipt = { transactions_per_iter: 1, step1_tps: 5, step1_iter_ms: 400, step1_art_ms: 100, projected_peak_iter_ms: 900, calibrated_cycle_ms: 1200, baseline_think_cushion_ms: 0, recommended_peak_vusers: 60 }
    const goalRun = { ...run, goal_config: { target_average_tps: 10, calibration: { groups: { Browse: { ...receipt, group: 'Browse' }, Removed: { ...receipt, group: 'Removed' } } } } } as TestSummary
    await act(async () => root.render(<RunExecutionDetails test={goalRun} report={null} history={[]} manifestModel={manifestModel} />))
    const columns = Array.from(container.querySelectorAll('.goal-calibration-receipt-table thead th')).map(cell => cell.textContent)
    expect(columns).toEqual(['Measure', 'Browse'])
  })

  it('wraps its report cards in the page frame when given one', async () => {
    const frame = vi.fn((block: string, node: ReactNode) => <div data-frame={block}>{node}</div>)
    const report = { targets: [{ host: 'api.example.test', port: 443, protocol: 'HTTPS', requests: 10, share_pct: 100 }] } as unknown as RunArchiveReport
    await act(async () => root.render(<RunExecutionDetails test={run} report={report} history={[]} manifestModel={manifestModel} frame={frame} />))
    expect(frame.mock.calls.map(call => call[0])).toEqual(['card.planned_observed_load', 'card.targets', 'card.setup'])
    expect(container.querySelector('[data-frame="card.planned_observed_load"] [aria-label="Execution load timeline"]')).not.toBeNull()
    expect(container.querySelector('[data-frame="card.targets"] [aria-label="Targets"]')).not.toBeNull()
    expect(container.querySelector('[data-frame="card.setup"] [aria-label="Execution groups"]')).not.toBeNull()
    // Without targets the card (and its frame) is left out.
    frame.mockClear()
    await act(async () => root.render(<RunExecutionDetails test={run} report={null} history={[]} manifestModel={manifestModel} frame={frame} />))
    expect(frame.mock.calls.map(call => call[0])).toEqual(['card.planned_observed_load', 'card.setup'])
  })

  it('still draws and exports the plan when no samples were retained', async () => {
    await act(async () => root.render(<RunExecutionDetails test={run} report={null} history={[]} manifestModel={manifestModel} />))

    expect(container.textContent).toContain('No interval history was retained.')
    expect(container.querySelector('.load-plan-legend')?.textContent).toBe('Browse')
    expect(captured.exportRows.length).toBeGreaterThan(0)
    expect(captured.exportRows.every(row => 'planned' in row)).toBe(true)
  })

  it('says when the plan moves on by the run\'s pauses, and when it cannot place them', async () => {
    const paused = { ...run, cumulative_pause_ns: 30e9 } as TestSummary
    const withEvents = { ...(manifestModel as object), manifest: { runtime_changes: [
      { id: 'p', action: 'test.pause', label: 'Run paused', status: 'success', created_at: '2026-10-11T22:00:30Z' },
      { id: 'r', action: 'test.resume', label: 'Run resumed', status: 'success', created_at: '2026-10-11T22:01:00Z' },
    ] } } as never
    await act(async () => root.render(<RunExecutionDetails test={paused} report={null} history={[]} manifestModel={withEvents} />))
    expect(container.querySelector('[aria-label="Execution load timeline"]')?.textContent).toContain('paused for 30s and made it up, so the plan moves on by its pauses')
    await act(async () => root.render(<RunExecutionDetails test={paused} report={null} history={[]} manifestModel={manifestModel} />))
    expect(container.querySelector('[aria-label="Execution load timeline"]')?.textContent).toContain('do not say when, so the plan is drawn without the pause')
  })

  it('gives each group a labelled runtime settings section, by canonical group, linked from its row', async () => {
    const withOverrides = { ...run, groups: [{ ...run.groups![0], runtime_settings: { http: { request_timeout_ms: 45000 }, override_fields: ['http.request_timeout_ms'] } }] } as unknown as TestSummary
    await act(async () => root.render(<RunExecutionDetails test={withOverrides} report={null} history={[]} manifestModel={manifestModel} />))
    // No disclosure inside a table cell.
    expect(container.querySelector('.run-execution-groups details')).toBeNull()
    const trigger = Array.from(container.querySelectorAll<HTMLButtonElement>('.run-execution-groups button')).find(btn => btn.textContent === 'Runtime settings')
    expect(trigger).toBeTruthy()
    await act(async () => trigger?.click())
    const section = document.activeElement as HTMLElement | null
    expect(section?.id).toBe('run-execution-runtime-0')
    expect(section?.getAttribute('aria-label')).toBe('Browse runtime settings')
    expect(section?.querySelector('h3')?.textContent).toBe('Browse')
    expect(section?.closest('[aria-label="Group runtime settings"]')).toBeTruthy()
    expect(section?.querySelector('[data-canonical-group="transport_connections"]')).toBeTruthy()
  })

  it('names the group initialization by its option label', async () => {
    const withInit = { ...run, groups: [{ ...run.groups![0], initialization: 'at_runtime' }] } as unknown as TestSummary
    await act(async () => root.render(<RunExecutionDetails test={withInit} report={null} history={[]} manifestModel={manifestModel} />))
    const init = Array.from(container.querySelectorAll('.run-execution-group-config .manifest-definition')).find(item => item.querySelector('dt')?.textContent === 'Initialization')
    expect(init?.querySelector('dd')?.textContent).toBe('At runtime')
  })

  it('keeps the telemetry receipt with the manifest on Execution, and in view on the evidence tabs', async () => {
    const withManifest = { ...(manifestModel as object), manifest: { telemetry_policy: {}, runtime_changes: [] } } as never
    await act(async () => root.render(<RunExecutionDetails test={run} report={null} history={[]} manifestModel={withManifest} />))
    expect(container.querySelector('[aria-label="Telemetry budget policy"]')?.closest('details')?.querySelector('summary')?.textContent).toBe('Configuration and infrastructure evidence')

    await act(async () => root.render(<RunExecutionDetails test={run} report={null} manifestModel={withManifest} evidenceOnly />))
    expect(container.querySelectorAll('[aria-label="Telemetry budget policy"]')).toHaveLength(1)
    expect(container.querySelector('[aria-label="Telemetry budget policy"]')?.closest('details')).toBeNull()
  })

  it("lists a changed run's policy segments, from its own record before its archive", async () => {
    const changed = { ...run, telemetry_policy_segments: [{ sequence: 1 }, { sequence: 2 }] } as unknown as TestSummary
    await act(async () => root.render(<RunExecutionDetails test={changed} report={null} history={[]} manifestModel={manifestModel} />))
    expect(container.querySelector('[data-testid="telemetry-policy-segments"]')).not.toBeNull()
  })

  it("shows each group's effective runtime settings from the immutable manifest, not the mutable record", async () => {
    const record = { ...run, runtime_settings: { base_url: 'https://later.example.test' } } as TestSummary
    const immutable = { ...(manifestModel as object), manifest: {
      runtime_changes: [],
      initial_configuration_provenance: { source: 'archive_provenance', immutable: true },
      initial_configuration: {
        duration: '2m', total_vusers: 4,
        runtime_settings: { base_url: 'https://started.example.test', http: { tls: { max_version: '1.2' } }, override_fields: ['base_url', 'http.tls.max_version'] },
        groups: [{ name: 'Orders', script_id: 's', script_name: 'Orders', protocol: 'soap', vusers: 4, runtime_settings: {
          soap: { fault_handling: { fail_on_fault: true }, ws_security: { username_token: { username: '[REDACTED]', password: '[REDACTED]' } } },
          override_fields: ['soap.fault_handling.fail_on_fault', 'soap.ws_security.username_token'],
        } }],
      },
      scripts: [{ group_name: 'Orders', protocol: 'soap' }],
    } } as never
    await act(async () => root.render(<RunExecutionDetails test={record} report={null} history={[]} manifestModel={immutable} />))

    const groups = container.querySelector('[aria-label="Group runtime settings"]')
    expect(groups).toBeTruthy()
    if (!groups) return
    const view = groups.querySelector('[data-testid="effective-runtime-settings"]')
    expect(view).toBeTruthy()
    if (!view) return
    const row = (path: string) => view.querySelector(`[data-runtime-path="${path}"]`)
    expect(row('base_url')?.textContent).toContain('https://started.example.test')
    expect(row('base_url')?.getAttribute('data-provenance')).toBe('scenario_default')
    expect(row('http.tls.max_version')?.textContent).toContain('1.2')
    expect(row('soap.fault_handling.fail_on_fault')?.getAttribute('data-provenance')).toBe('group_override')
    expect(row('soap.ws_security.username_token.password')?.textContent).toContain('Stored secret (hidden)')
    // Under the panel's h2 and the group's h3: the block is an h4 and its
    // categories h5, so no heading level is skipped.
    expect(view.closest('[aria-label="Orders runtime settings"]')?.querySelector('h3')?.textContent).toBe('Orders')
    expect(view.querySelector('h4')?.textContent).toBe('Runtime overrides')
    expect(view.querySelectorAll('h5').length).toBe(view.querySelectorAll('[data-canonical-group]').length)
    expect(view.querySelector('h2, h3, h6')).toBeNull()
    expect(view.querySelector('section, [role="region"]')).toBeNull()
    expect(view.textContent).not.toContain('later.example.test')
    expect(view.textContent).not.toContain('[REDACTED]')
  })

  it('shows the inputs the run manifest recorded, and not on the evidence tabs', async () => {
    const withInputs = {
      manifest: {
        runtime_changes: [],
        inputs: {
          groups: [{
            name: 'Browse',
            group_index: 0,
            script_id: 's',
            data: [],
            parameters: [{
              name: 'region',
              effective: { name: 'region', type: 'list', values: ['a'] },
              overridden_fields: { selection: 'scenario' },
            }],
          }],
        },
      },
      manifestError: '',
      manifestLoading: false,
      reloadManifest: vi.fn(),
    } as never
    await act(async () => root.render(<RunExecutionDetails manifestModel={withInputs} test={run} report={null} />))
    expect(container.querySelector('[aria-label="Run inputs"]')?.textContent).toContain('selection (scenario)')

    await act(async () => root.render(<RunExecutionDetails manifestModel={withInputs} test={run} report={null} evidenceOnly />))
    expect(container.querySelector('[aria-label="Run inputs"]')).toBeNull()
  })

  it("lists every setting with its effective value and source when the manifest recorded the script's own config", async () => {
    const recorded = { ...(manifestModel as object), manifest: {
      runtime_changes: [],
      initial_configuration_provenance: { source: 'archive_provenance', immutable: true },
      initial_configuration: {
        duration: '2m', total_vusers: 4,
        runtime_settings: { http: { connect_timeout_ms: 5000 }, override_fields: ['http.connect_timeout_ms'] },
        groups: [{ name: 'Browse', script_id: 's', script_name: 'Browse', protocol: 'http', vusers: 4, iteration_override_known: true,
          runtime_settings: { http: { tls_timeout_ms: 7000 }, override_fields: ['http.tls_timeout_ms'] } }],
      },
      scripts: [{
        group_name: 'Browse', protocol: 'http', script_version: '3.2.0', script_saved_at: '2026-11-10T14:03:00Z',
        script_config: { base_url: 'https://shop.example.test', http: { request_timeout_ms: 45000, proxy: { password: '********' }, auth: { password: '********' } } },
      }],
    } } as never
    await act(async () => root.render(<RunExecutionDetails test={run} report={null} history={[]} manifestModel={recorded} />))

    const section = container.querySelector('[aria-label="Browse runtime settings"]')!
    expect(section.textContent).toContain('Version 3.2.0, saved')
    const view = section.querySelector('[data-testid="effective-runtime-settings"]')!
    expect(view.querySelector('h4')?.textContent).toBe('Effective runtime settings')
    const toggle = view.querySelector<HTMLInputElement>('[data-testid="effective-runtime-show-all"]')!
    expect(toggle.closest('label')?.textContent).toBe('Show all effective settings')
    await act(async () => toggle.click())

    const row = (path: string) => view.querySelector(`[data-runtime-path="${path}"]`)
    expect(row('http.connect_timeout_ms')?.getAttribute('data-provenance')).toBe('scenario_default')
    expect(row('http.connect_timeout_ms')?.textContent).toContain('Run default')
    expect(row('http.tls_timeout_ms')?.getAttribute('data-provenance')).toBe('group_override')
    expect(row('http.request_timeout_ms')?.getAttribute('data-provenance')).toBe('script')
    expect(row('http.request_timeout_ms')?.textContent).toContain('45000')
    expect(row('base_url')?.getAttribute('data-provenance')).toBe('script')
    expect(row('http.idle_timeout_ms')?.getAttribute('data-provenance')).toBe('engine_default')
    expect(view.textContent).not.toContain('Not recorded for this run')
    expect(view.querySelector('[data-testid="effective-runtime-unrecorded-note"]')).toBeNull()
    // Masked credentials never become a listed setting value.
    expect(view.textContent).not.toContain('********')
  })

  it('keeps an older manifest without script values readable, saying they were not recorded', async () => {
    const older = { ...(manifestModel as object), manifest: {
      runtime_changes: [],
      initial_configuration_provenance: { source: 'archive_provenance', immutable: true },
      initial_configuration: { duration: '2m', total_vusers: 4, groups: [{ name: 'Browse', script_id: 's', protocol: 'http', vusers: 4 }] },
      scripts: [{ group_name: 'Browse', protocol: 'http' }],
    } } as never
    await act(async () => root.render(<RunExecutionDetails test={run} report={null} history={[]} manifestModel={older} />))
    const section = container.querySelector('[aria-label="Browse runtime settings"]')!
    expect(section.textContent).toContain('Script revisionNot recorded')
    const toggle = section.querySelector<HTMLInputElement>('[data-testid="effective-runtime-show-all"]')!
    expect(toggle.closest('label')?.textContent).toBe('Show every setting')
    await act(async () => toggle.click())
    expect(section.querySelector('[data-runtime-path="http.request_timeout_ms"]')?.textContent).toContain('Not recorded for this run')
  })

  it('renders the Import provenance panel when imported_from metadata is attached', async () => {
    const importedRun: TestSummary = {
      ...run,
      imported_from: {
        imported_at: '2026-10-12T08:00:00Z',
        imported_by: 'alice@beta.test',
        source_domain_name: 'Alpha Domain',
        source_project_name: 'Checkout',
        source_application_name: 'Orders API',
        source_release_name: '2026.10',
        source_ref_key: 'ALPHA-RUN-42',
        source_instance_version: '2.5.0',
        exported_at: '2026-10-12T07:30:00Z',
        format: 'apexload.run_dataset',
      },
    }
    await act(async () => root.render(<RunExecutionDetails test={importedRun} report={null} history={[]} manifestModel={manifestModel} />))
    const section = container.querySelector('[aria-label="Import provenance"]')!
    expect(section).toBeTruthy()
    expect(section.textContent).toContain('Alpha Domain')
    expect(section.textContent).toContain('Checkout')
    expect(section.textContent).toContain('Orders API')
    expect(section.textContent).toContain('2026.10')
    expect(section.textContent).toContain('ALPHA-RUN-42')
    expect(section.textContent).toContain('alice@beta.test')
    expect(section.textContent).toContain('apexload.run_dataset')
  })

  // The report time rule: a card names the viewer's zone once, in its header,
  // and shows each time as local date and time without it.
  const zoneAt = (iso: string) => new Intl.DateTimeFormat(undefined, { timeZoneName: 'short' }).formatToParts(new Date(iso)).find(part => part.type === 'timeZoneName')?.value
  const localTime = (iso: string) => new Date(iso).toLocaleString(undefined, { year: 'numeric', month: 'short', day: 'numeric', hour: 'numeric', minute: '2-digit', second: '2-digit' })
  const fact = (section: Element, label: string) => Array.from(section.querySelectorAll('dt')).find(term => term.textContent === label)?.nextElementSibling?.textContent
  const zoneNotes = (section: Element) => Array.from(section.querySelectorAll('p')).filter(note => note.textContent?.startsWith('Times are in '))

  it('names the zone once per card and shows each run time without it', async () => {
    const timed: TestSummary = {
      ...run,
      created_at: '2026-10-11T21:59:00Z',
      imported_from: { imported_at: '2026-10-12T08:00:00Z', exported_at: '2026-10-12T07:30:00Z', format: 'apexload.run_dataset' },
    } as TestSummary
    const recorded = { ...(manifestModel as object), manifest: {
      generated_at: '2026-10-11T22:03:00Z',
      runtime_changes: [{ id: 'e1', label: 'Run paused', created_at: '2026-10-11T22:01:00Z', status: 'applied' }],
      scripts: [{ group_name: 'Browse', protocol: 'http', script_version: 3, script_saved_at: '2026-10-10T09:15:00Z' }],
    } } as never
    await act(async () => root.render(<RunExecutionDetails test={timed} report={null} history={[]} manifestModel={recorded} />))

    const events = container.querySelector('[aria-label="Execution events"]')!
    expect(zoneNotes(events).map(note => note.textContent)).toEqual([`Times are in ${zoneAt('2026-10-11T22:00:00Z')}, your time zone.`])
    expect(fact(events, 'Created')).toBe(localTime('2026-10-11T21:59:00Z'))
    expect(fact(events, 'Started')).toBe(localTime('2026-10-11T22:00:00Z'))
    expect(fact(events, 'Ended')).toBe(localTime('2026-10-11T22:02:00Z'))
    expect(events.querySelector('.run-execution-events li span')?.textContent).toBe(`${localTime('2026-10-11T22:01:00Z')} · applied`)

    // An imported run's times are the viewer's too, and the card says so.
    const provenance = container.querySelector('[aria-label="Import provenance"]')!
    expect(zoneNotes(provenance).map(note => note.textContent)).toEqual([`Times are in ${zoneAt('2026-10-12T07:30:00Z')}, your time zone, not the source controller’s.`])
    expect(fact(provenance, 'Exported at')).toBe(localTime('2026-10-12T07:30:00Z'))
    expect(fact(provenance, 'Imported at')).toBe(localTime('2026-10-12T08:00:00Z'))

    const groups = container.querySelector('[aria-label="Group runtime settings"]')!
    expect(zoneNotes(groups).map(note => note.textContent)).toEqual([`Times are in ${zoneAt('2026-10-10T09:15:00Z')}, your time zone.`])
    expect(fact(groups, 'Script revision')).toBe(`Version 3, saved ${localTime('2026-10-10T09:15:00Z')}`)

    const records = container.querySelector('.run-execution-records')!
    expect(zoneNotes(records)).toHaveLength(1)
    expect(fact(records, 'Document generated')).toBe(localTime('2026-10-11T22:03:00Z'))

    // No value on the page carries the zone itself.
    const zone = String(zoneAt('2026-10-11T22:00:00Z'))
    for (const value of Array.from(container.querySelectorAll('dd, .run-execution-events li span'))) expect(value.textContent, value.textContent || '').not.toContain(zone)
  })

  it('leaves the zone note out of a card with no recorded time', async () => {
    const untimed = { ...run, started_at: undefined, ended_at: undefined } as TestSummary
    await act(async () => root.render(<RunExecutionDetails test={untimed} report={null} history={[]} manifestModel={manifestModel} />))
    const events = container.querySelector('[aria-label="Execution events"]')!
    expect(zoneNotes(events)).toHaveLength(0)
    expect(fact(events, 'Started')).toBe('Not recorded')
    expect(zoneNotes(container.querySelector('.run-execution-records')!)).toHaveLength(0)
  })

  it('names the zone once on the retained sample cards', async () => {
    const sampled = { ...run, live_metrics: { timestamp: '2026-10-11T22:01:30Z', active_vusers: 4, total_transactions: 10, total_errors: 0, telemetry: { generator_published_at: '2026-10-11T22:01:29Z', controller_received_at: '2026-10-11T22:01:30Z' } } } as unknown as TestSummary
    await act(async () => root.render(<><RetainedRunMetrics test={sampled} /><RetainedRunDiagnostics test={sampled} /></>))
    const zone = zoneAt('2026-10-11T22:01:30Z')
    // One time in a sentence carries its zone with it.
    expect(container.querySelector('[aria-label="Retained controller sample"] p')?.textContent).toContain(`Captured at ${localTime('2026-10-11T22:01:30Z')} ${zone}. `)
    const diagnostics = container.querySelector('[aria-label="Retained diagnostics"]')!
    expect(zoneNotes(diagnostics).map(note => note.textContent)).toEqual([`Times are in ${zone}, your time zone.`])
    expect(fact(diagnostics, 'Metric capture')).toBe(localTime('2026-10-11T22:01:30Z'))
    expect(fact(diagnostics, 'Generator publish')).toBe(localTime('2026-10-11T22:01:29Z'))
    expect(fact(diagnostics, 'Controller receive')).toBe(localTime('2026-10-11T22:01:30Z'))
  })

  it('surfaces continue-on-error conflicts, collapsible multi-group disclosures, and returnTo links', async () => {
    const multiRun: TestSummary = {
      ...run,
      scenario_id: 'scn-1',
      project_id: 'proj-1',
      groups: [
        { name: 'Group A', script_id: 'script-a', script_name: 'Script A', protocol: 'soap', vusers: 10 },
        { name: 'Group B', script_id: 'script-b', script_name: 'Script B', protocol: 'soap', vusers: 10 },
      ],
    }
    const conflictManifest = {
      ...(manifestModel as object),
      manifest: {
        runtime_changes: [],
        continue_on_error: {
          scenario_value: false,
          scenario_explicit: false,
          conflicts: [{ group_name: 'Group A', script_id: 'script-a', script_name: 'Script A', effective: true, source: 'script' }],
        },
        warnings: ['Manifest warning check'],
      },
    } as never
    const onEditScript = vi.fn()
    const onOpenScenario = vi.fn()
    await act(async () => root.render(
      <RunExecutionDetails
        test={multiRun}
        report={null}
        history={[]}
        collapsibleGroups
        currentHash="#/report/run-1?section=execution"
        onEditScript={onEditScript}
        onOpenScenario={onOpenScenario}
        manifestModel={conflictManifest}
      />,
    ))

    const policySection = container.querySelector('[aria-label="Continue on error policy"]')!
    expect(policySection).toBeTruthy()
    expect(policySection.textContent).toContain('Script runtime settings')
    expect(container.querySelector('[aria-label="Configuration data quality"]')?.textContent).toContain('Manifest warning check')

    const disclosures = container.querySelectorAll<HTMLDetailsElement>('details.run-execution-group-details')
    expect(disclosures).toHaveLength(2)
    expect(disclosures[0].open).toBe(false)
    expect(disclosures[0].querySelector('.rr-disclosure-title')?.textContent).toBe('Effective runtime settings (Group A)')
    expect(disclosures[0].querySelector('.rr-disclosure-pill')?.textContent).toBe('Script defaults')
    expect(disclosures[0].querySelector('[data-testid="effective-runtime-settings"] h4')).toBeNull()

    const jumpButtons = Array.from(container.querySelectorAll<HTMLButtonElement>('.run-execution-groups button')).filter(btn => btn.textContent === 'Runtime settings')
    await act(async () => jumpButtons[0].click())
    expect(disclosures[0].open).toBe(true)

    const scriptLink = container.querySelector<HTMLAnchorElement>('.run-execution-groups a')!
    expect(scriptLink.getAttribute('href')).toContain('returnTo=')
    await act(async () => scriptLink.click())
    expect(onEditScript).toHaveBeenCalledWith('script-a', 'proj-1', '#/report/run-1?section=execution')
  })

  it('deduplicates manifest warnings, embeds telemetry policy in evidence disclosure, and copies raw manifest JSON', async () => {
    const writeText = vi.fn().mockResolvedValue(undefined)
    Object.defineProperty(navigator, 'clipboard', { configurable: true, value: { writeText } })
    const withArchiveDuplicate = {
      ...(manifestModel as object),
      manifest: {
        source: 'archive',
        generated_at: '2026-10-11T22:05:00Z',
        telemetry_policy: {},
        runtime_changes: [],
        warnings: ['Unique manifest warning'],
      },
    } as never
    const changed = { ...run, telemetry_policy_segments: [{ sequence: 1 }, { sequence: 2 }] } as unknown as TestSummary
    await act(async () => root.render(
      <StrictMode>
        <RunExecutionDetails test={changed} report={null} history={[]} omitTelemetryDuplicate manifestModel={withArchiveDuplicate} />
      </StrictMode>,
    ))

    expect(container.querySelector('[data-testid="telemetry-policy-segments"]')).toBeNull()
    const policy = container.querySelector('[aria-label="Telemetry budget policy"]')
    expect(policy?.getAttribute('data-embedded')).toBe('true')
    const recordsDetails = policy?.closest('details.run-execution-records')
    expect(recordsDetails?.querySelector('summary')?.textContent).toBe('Configuration and infrastructure evidence')
    expect(Array.from(recordsDetails?.querySelectorAll('.rr-disclosure-body > p') || []).some(p => p.textContent?.includes('Unique manifest warning'))).toBe(false)
    expect(container.querySelector('[aria-label="Configuration data quality"]')?.textContent).toContain('Unique manifest warning')
    expect(recordsDetails?.querySelector('.manifest-definition-grid')?.textContent).toContain('Archived run manifest')

    const copyBtn = Array.from(recordsDetails?.querySelectorAll<HTMLButtonElement>('.manifest-json-details button') || []).find(btn => btn.textContent === 'Copy JSON')
    expect(copyBtn).toBeTruthy()
    await act(async () => copyBtn?.click())
    expect(recordsDetails?.textContent).toContain('Copied')

    // Pending copy across run switch does not stamp stale status on the new run.
    let resolvePendingCopy: ((ok: boolean) => void) | undefined
    writeText.mockImplementationOnce(() => new Promise<boolean>(resolve => { resolvePendingCopy = resolve }))
    await act(async () => copyBtn?.click())
    expect(recordsDetails?.textContent).toContain('Copying…')
    await act(async () => root.render(
      <StrictMode>
        <RunExecutionDetails test={{ ...changed, id: 'run-2' }} report={null} history={[]} omitTelemetryDuplicate manifestModel={withArchiveDuplicate} />
      </StrictMode>,
    ))
    await act(async () => resolvePendingCopy?.(true))
    expect(recordsDetails?.textContent).not.toContain('Copied')
  })
})

describe('RunExecutionDetails targets', () => {
  let container: HTMLDivElement
  let root: Root
  beforeEach(() => {
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
  })
  afterEach(() => {
    act(() => root.unmount())
    container.remove()
  })

  it('lists each host and port the run called, and the summed rest', async () => {
    const report = { manifest: {}, overview: {}, targets: [
      { host: 'csi-perf-t3.test.att.com', port: 38443, protocol: 'https', requests: 31972, share_pct: 99.5 },
      { host: '(other)', requests: 160, share_pct: 0.5 },
    ] } as unknown as RunArchiveReport
    await act(async () => root.render(<RunExecutionDetails test={run} report={report} manifestModel={manifestModel} />))
    const card = container.querySelector('section[aria-label="Targets"]')
    expect(Array.from(card?.querySelectorAll('tbody tr') ?? [], row => Array.from(row.children, cell => cell.textContent))).toEqual([
      ['csi-perf-t3.test.att.com:38443', 'https', (31972).toLocaleString(), '99.5%'],
      ['All other targets', 'Not recorded', '160', '0.5%'],
    ])
  })

  it('has no Targets card for an archive without targets', async () => {
    await act(async () => root.render(<RunExecutionDetails test={run} report={{ manifest: {}, overview: {} } as unknown as RunArchiveReport} manifestModel={manifestModel} />))
    expect(container.querySelector('section[aria-label="Targets"]')).toBeNull()
  })
})
