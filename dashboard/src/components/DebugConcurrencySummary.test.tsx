// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { ScriptDebugConcurrencySummary, ScriptDebugSession } from '../types/replay'
import DebugConcurrencySummary from './DebugConcurrencySummary'
import type { DebugCompletionSnapshot } from './debugCompletionModel'
import type { DebugRunRecord } from './debuggerExperience'
import { DEFAULT_REPLAY_OPTIONS } from './scriptEditorState'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

function makeConcurrencySummary(): ScriptDebugConcurrencySummary {
  return {
    schema: 'apexload.script_debug_concurrency_summary.v1',
    outcome: 'failed',
    outcome_reasons: ['1 error group recorded', 'Requests failed on race endpoint'],
    config: {
      vusers: 4,
      stop: { mode: 'iterations', iterations_per_vuser: 2 },
      ramp_up_seconds: 0,
      think_time: 'script',
      capture: { sampled_vusers: 2 },
    },
    script_id: 'script-1',
    script_name: 'Race script',
    content_revision: 'rev-1',
    content_hash: 'hash-race',
    started_at: '2026-11-24T12:00:00Z',
    completed_at: '2026-11-24T12:00:04Z',
    elapsed_ms: 4000,
    ramp_up_ms: 0,
    steady_state_ms: 4000,
    vusers: { planned: 4, started: 4, peak_active: 4, init_failures: 0 },
    iterations: { expected: 8, started: 8, completed: 8, passed: 6, failed: 2, interrupted: 0 },
    totals: {
      requests: 16,
      request_failures: 2,
      request_interrupted: 0,
      transactions: 8,
      transaction_failures: 2,
      transaction_interrupted: 0,
      error_rate: 0.125,
      bytes_sent: 1024,
      bytes_received: 3072,
      throughput_rps: 4,
      steady_state_rps: 4,
    },
    transactions: [
      { name: 'TxRace', phase: 'action', count: 8, failures: 2, interrupted: 0, min_ms: 15, avg_ms: 45, p50_ms: 35, p90_ms: 85, p95_ms: 110, p99_ms: 120, max_ms: 125, bytes: 0, percentile_quality: 'approximate' },
    ],
    requests: [
      { name: 'GET /ok', phase: 'action', count: 8, failures: 0, interrupted: 0, min_ms: 10, avg_ms: 12, p50_ms: 11, p90_ms: 14, p95_ms: 15, p99_ms: 16, max_ms: 16, bytes: 1024 },
      { name: 'POST /race', phase: 'action', count: 8, failures: 2, interrupted: 0, min_ms: 20, avg_ms: 50, p50_ms: 40, p90_ms: 90, p95_ms: 105, p99_ms: 115, max_ms: 120, bytes: 3072, error_breakdown: { http_5xx: 2 } },
    ],
    vuser_rows: [
      { vuser_id: 0, sampled: true, iterations_completed: 2, iterations_failed: 1, requests: 4, failures: 1, avg_iteration_ms: 42, first_error: { offset_ms: 500, action: 'POST /race', phase: 'action', message: 'HTTP 500 race conflict' } },
      { vuser_id: 2, sampled: false, iterations_completed: 2, iterations_failed: 1, requests: 4, failures: 1, avg_iteration_ms: 48 },
    ],
    error_groups: [
      {
        class: 'http_5xx',
        action: 'POST /race',
        phase: 'action',
        status_code: 500,
        message: 'HTTP 500 race conflict',
        count: 2,
        vusers_affected: [0, 2],
        first_seen_offset_ms: 500,
        last_seen_offset_ms: 1500,
        sample_event_ids: ['ev-race-fail'],
      },
    ],
    timeline: [
      { second_offset: 0, timestamp: '2026-11-24T12:00:00Z', active_vusers: 4, requests: 8, failures: 1, transactions: 4, request_p95_ms: 95, percentile_quality: 'approximate' },
      { second_offset: 1, timestamp: '2026-11-24T12:00:01Z', active_vusers: 4, requests: 8, failures: 1, transactions: 4, request_p95_ms: 105, percentile_quality: 'approximate' },
    ],
    evidence: {
      sampled_vuser_ids: [0, 1],
      events_retained: 4,
      events_dropped: 1,
      failure_events_retained: 2,
      failure_events_dropped: 0,
      logs_retained: 4,
      logs_dropped: 0,
    },
    reconciliation: {
      status: 'inconsistent',
      note: 'Mismatch in transaction counter',
      sink_transactions: 8,
      engine_transactions: 9,
      sink_transaction_failures: 2,
      engine_transaction_errors: 2,
      sink_iterations_completed: 8,
      engine_iterations_completed: 8,
      engine_dropped_results: 1,
    },
    caveats: ['Aggregate stats cover all 4 VUsers.'],
  }
}

describe('DebugConcurrencySummary', () => {
  let host: HTMLDivElement
  let root: Root

  beforeEach(() => {
    host = document.createElement('div')
    document.body.appendChild(host)
    root = createRoot(host)
  })

  afterEach(async () => {
    await act(async () => root.unmount())
    host.remove()
  })

  it('renders outcome reasons, caveats, sortable tables without aria-sort=none, drill-down actions, and exports', async () => {
    const summary = makeConcurrencySummary()
    const session: ScriptDebugSession = {
      id: 'sess-conc-1',
      mode: 'concurrency',
      group: 'Race-debug',
      protocol: 'http',
      status: 'failed',
      log_level: 'info',
      current_event_index: 0,
      break_on_failure: false,
      har: { eligible: true, available: true, retained_request_count: 4, limitations: '' },
      events: [
        { event_id: 'ev-ok', event_index: 0, phase: 'action', action_index: 0, action_name: 'GET /ok', action_type: 'request', target: '/ok', success: true, duration_ms: 12, started_at: '2026-11-24T12:00:00Z', completed_at: '2026-11-24T12:00:00Z', vuser_id: 0, run_iteration: 1 },
        { event_id: 'ev-race-fail', event_index: 1, phase: 'action', action_index: 1, action_name: 'POST /race', action_type: 'request', method: 'POST', target: '/race', status_code: 500, error_message: 'HTTP 500 race conflict', success: false, duration_ms: 95, started_at: '2026-11-24T12:00:00.500Z', completed_at: '2026-11-24T12:00:00.595Z', vuser_id: 0, run_iteration: 1 },
      ],
      concurrency: { config: summary.config, summary },
    }
    const snapshot: DebugCompletionSnapshot = {
      key: 'sess-conc-1',
      scriptName: 'Race script',
      draft: false,
      session,
      report: {
        replay_session_id: 'sess-conc-1',
        group: 'Race-debug',
        protocol: 'http',
        started_at: '2026-11-24T12:00:00Z',
        completed_at: '2026-11-24T12:00:04Z',
        success: false,
        events: session.events!,
      },
    }
    const singleHistory: DebugRunRecord = {
      id: 'single-pass-1',
      scriptName: 'Race script',
      draft: false,
      options: DEFAULT_REPLAY_OPTIONS,
      breakpoints: [],
      target: 'http://race.test',
      failurePolicy: 'Stop on error',
      contentFingerprint: 'fp-race',
      report: {
        replay_session_id: 'single-pass-1',
        group: 'Race-debug',
        protocol: 'http',
        started_at: '2026-11-24T11:50:00Z',
        completed_at: '2026-11-24T11:50:01Z',
        success: true,
        events: [
          { event_id: 's-race-1', phase: 'action', action_index: 1, action_name: 'POST /race', action_type: 'request', target: '/race', success: true, started_at: '2026-11-24T11:50:00Z', completed_at: '2026-11-24T11:50:00.020Z', duration_ms: 20 },
        ],
      },
    }

    const onOpenTimeline = vi.fn()
    const onFilterVUsersLogs = vi.fn()
    const onSelectEvent = vi.fn()
    const onExportJSON = vi.fn()
    const onExportCSV = vi.fn()
    const onDownloadHAR = vi.fn().mockResolvedValue(undefined)
    const onDownloadLog = vi.fn()
    const onRerun = vi.fn()
    const onEditAndRun = vi.fn()

    await act(async () => {
      root.render(
        <DebugConcurrencySummary
          snapshot={snapshot}
          summary={summary}
          stale={false}
          runHistory={[singleHistory]}
          currentContentFingerprint="fp-race"
          loadComparison={{
            listLoadRuns: vi.fn().mockResolvedValue({ runs: [] }),
            getLoadReport: vi.fn(),
          }}
          onRerun={onRerun}
          onEditAndRun={onEditAndRun}
          onOpenTimeline={onOpenTimeline}
          onFilterVUsersLogs={onFilterVUsersLogs}
          onSelectEvent={onSelectEvent}
          onExportJSON={onExportJSON}
          onExportCSV={onExportCSV}
          onDownloadHAR={onDownloadHAR}
          onDownloadLog={onDownloadLog}
        />,
      )
    })

    expect(host.textContent).toContain('Failed')
    expect(host.textContent).toContain('Requests failed on race endpoint')
    expect(host.textContent).toContain('Mismatch in transaction counter')
    expect(host.textContent).toContain('Aggregate stats cover all 4 VUsers.')
    expect(host.textContent).toContain('Fails only under concurrency')
    expect(host.textContent).toContain('POST /race')

    const button = (label: string) => Array.from(host.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent?.trim() === label)!
    await act(async () => { button('Export JSON').click() })
    await act(async () => { button('Export CSV').click() })
    await act(async () => { button('Download HAR').click() })
    await act(async () => { button('Download log').click() })
    await act(async () => { button('Re-run').click() })
    await act(async () => { button('Edit & run').click() })
    expect(onExportJSON).toHaveBeenCalledTimes(1)
    expect(onExportCSV).toHaveBeenCalledTimes(1)
    expect(onDownloadHAR).toHaveBeenCalledTimes(1)
    expect(onDownloadLog).toHaveBeenCalledTimes(1)
    expect(onRerun).toHaveBeenCalledWith(summary.config)
    expect(onEditAndRun).toHaveBeenCalledWith(summary.config)

    const clickTab = async (id: string) => {
      await act(async () => { host.querySelector<HTMLButtonElement>(`#concurrency-summary-tab-${id}`)!.click() })
    }

    // Transactions tab: sketch marker & strict aria-sort semantics (unsorted headers omit aria-sort).
    await clickTab('transactions')
    const txPanel = host.querySelector('#concurrency-summary-panel-transactions')!
    expect(txPanel.querySelector('.percentile-quality-mark')).toBeTruthy()
    const txThs = Array.from(txPanel.querySelectorAll('th'))
    expect(txThs.some(th => th.getAttribute('aria-sort') === 'none')).toBe(false)
    expect(txThs.filter(th => th.hasAttribute('aria-sort'))).toHaveLength(1)

    // Requests tab: sorting updates aria-sort cleanly.
    await clickTab('requests')
    const reqPanel = host.querySelector('#concurrency-summary-panel-requests')!
    const nameSortBtn = Array.from(reqPanel.querySelectorAll<HTMLButtonElement>('.run-report-table-sort')).find(b => b.textContent?.includes('Name'))!
    await act(async () => { nameSortBtn.click() })
    expect(nameSortBtn.closest('th')?.getAttribute('aria-sort')).toBe('ascending')
    expect(reqPanel.textContent).toContain('http_5xx: 2')

    // VUsers tab: sampled vs metrics-only + timeline jump.
    await clickTab('vusers')
    const vuPanel = host.querySelector('#concurrency-summary-panel-vusers')!
    expect(vuPanel.textContent).toContain('Sampled')
    expect(vuPanel.textContent).toContain('Metrics only')
    const viewTimelineBtn = Array.from(vuPanel.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent?.trim() === 'View in timeline')!
    await act(async () => { viewTimelineBtn.click() })
    expect(onOpenTimeline).toHaveBeenCalledWith(0)

    // Errors tab: inspect sample & filter logs.
    await clickTab('errors')
    const errPanel = host.querySelector('#concurrency-summary-panel-errors')!
    await act(async () => { Array.from(errPanel.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent?.trim() === 'Inspect sample')!.click() })
    expect(onSelectEvent).toHaveBeenCalledWith(1)
    await act(async () => { Array.from(errPanel.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent?.trim() === 'Filter logs')!.click() })
    expect(onFilterVUsersLogs).toHaveBeenCalledWith([0, 2])

    // Timeline tab: renders chart wrapper + waterfall shortcut.
    await clickTab('timeline')
    const tlPanel = host.querySelector('#concurrency-summary-panel-timeline')!
    expect(tlPanel.querySelector('[data-chart-definition="concurrency-debug-throughput"]')).toBeTruthy()
    await act(async () => { Array.from(tlPanel.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent?.trim() === 'Open per-VUser waterfall')!.click() })
    expect(onOpenTimeline).toHaveBeenLastCalledWith()

    // Debug vs load tab.
    await clickTab('load-comparison')
    expect(host.querySelector('#concurrency-summary-panel-load-comparison')?.textContent).toContain('Debug vs load')
  })

  it('falls back to session.events when report.events is empty and renders unavailable runtime-variable notice', async () => {
    const summary = makeConcurrencySummary()
    const session: ScriptDebugSession = {
      id: 'sess-conc-empty-report',
      mode: 'concurrency',
      group: 'Race-debug',
      protocol: 'http',
      status: 'failed',
      log_level: 'info',
      current_event_index: 0,
      break_on_failure: false,
      events: [
        { event_id: 'ev-race-fail', event_index: 1, phase: 'action', action_index: 1, action_name: 'POST /race', action_type: 'request', method: 'POST', target: '/race', status_code: 500, error_message: 'HTTP 500 race conflict', success: false, duration_ms: 95, started_at: '2026-11-24T12:00:00.500Z', completed_at: '2026-11-24T12:00:00.595Z', vuser_id: 0, run_iteration: 1 },
      ],
      concurrency: { config: summary.config, summary },
    }
    const snapshot: DebugCompletionSnapshot = {
      key: 'sess-conc-empty-report',
      scriptName: 'Race script',
      draft: false,
      session,
      report: {
        replay_session_id: 'sess-conc-empty-report',
        group: 'Race-debug',
        protocol: 'http',
        started_at: '2026-11-24T12:00:00Z',
        completed_at: '2026-11-24T12:00:04Z',
        success: false,
        events: [],
      },
    }
    const onSelectEvent = vi.fn()
    await act(async () => {
      root.render(
        <DebugConcurrencySummary
          snapshot={snapshot}
          summary={summary}
          stale={false}
          runtimeVariablesUnavailable
          onOpenTimeline={vi.fn()}
          onFilterVUsersLogs={vi.fn()}
          onSelectEvent={onSelectEvent}
          onExportJSON={vi.fn()}
          onExportCSV={vi.fn()}
          onDownloadLog={vi.fn()}
        />,
      )
    })
    expect(host.textContent).toContain('Runtime variable values were unavailable or omitted for this session.')
    await act(async () => { host.querySelector<HTMLButtonElement>('#concurrency-summary-tab-errors')!.click() })
    const inspectBtn = Array.from(host.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent?.trim() === 'Inspect sample')!
    await act(async () => { inspectBtn.click() })
    expect(onSelectEvent).toHaveBeenCalledWith(0)
  })

  it('supports saving a finished multi-VUser run and rendering read-only saved runs with trim notice', async () => {
    const summary = makeConcurrencySummary()
    const snapshot: DebugCompletionSnapshot = {
      key: 'sess-conc-save',
      scriptName: 'Race script',
      draft: false,
      session: {
        id: 'sess-conc-save',
        mode: 'concurrency',
        group: 'Race-debug',
        protocol: 'http',
        status: 'failed',
        log_level: 'info',
        current_event_index: 0,
        concurrency: { config: summary.config, summary },
        har: { eligible: true, available: true, retained_request_count: 1, limitations: '' },
      },
      report: {
        replay_session_id: 'sess-conc-save',
        group: 'Race-debug',
        protocol: 'http',
        started_at: '2026-11-24T12:00:00Z',
        completed_at: '2026-11-24T12:00:04Z',
        success: false,
        events: [],
      },
    }
    const onSave = vi.fn().mockResolvedValue({ name: 'Race snapshot' })

    await act(async () => {
      root.render(
        <DebugConcurrencySummary
          snapshot={snapshot}
          summary={summary}
          stale={false}
          saveRun={{
            canSave: true,
            defaultName: 'Race script · 2026-11-24',
            disclosureText: 'Saves the summary, sampled VUser events, failures, and logs, re-scrubbed for secrets.',
            onSave,
          }}
          onRerun={vi.fn()}
          onEditAndRun={vi.fn()}
          onOpenTimeline={vi.fn()}
          onFilterVUsersLogs={vi.fn()}
          onSelectEvent={vi.fn()}
          onExportJSON={vi.fn()}
          onExportCSV={vi.fn()}
          onDownloadHAR={vi.fn()}
          onDownloadLog={vi.fn()}
        />,
      )
    })

    const saveTrigger = Array.from(host.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent?.trim() === 'Save run')!
    await act(async () => { saveTrigger.click() })
    const form = host.querySelector<HTMLFormElement>('form[aria-label="Save debug run"]')!
    expect(form.textContent).toContain('re-scrubbed for secrets')
    const nameInput = form.querySelector<HTMLInputElement>('input[type="text"]')!
    nameInput.value = 'Race snapshot'
    await act(async () => {
      form.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }))
    })
    expect(onSave).toHaveBeenCalledTimes(1)

    const onCloseSaved = vi.fn()
    await act(async () => {
      root.render(
        <DebugConcurrencySummary
          snapshot={{ ...snapshot, key: 'saved:race-1' }}
          summary={summary}
          stale={false}
          readOnlySaved
          savedRun={{
            name: 'Race snapshot',
            note: 'Captured under 4 VUsers',
            createdBy: 'editor@example.com',
            createdAt: '2026-11-24T12:00:05Z',
            expiresAt: '2027-02-22T12:00:05Z',
            evidenceTrimmed: true,
            trimmedNotice: 'Some evidence was trimmed when this run was saved (2 sampled passing events).',
            onCloseSaved,
          }}
          onOpenTimeline={vi.fn()}
          onFilterVUsersLogs={vi.fn()}
          onSelectEvent={vi.fn()}
          onExportJSON={vi.fn()}
          onExportCSV={vi.fn()}
        />,
      )
    })

    expect(host.textContent).toContain('Saved run')
    expect(host.textContent).toContain('Race snapshot')
    expect(host.textContent).toContain('2 sampled passing events')
    const labels = Array.from(host.querySelectorAll<HTMLButtonElement>('button')).map(b => b.textContent?.trim())
    expect(labels).toContain('Export JSON')
    expect(labels).toContain('Export CSV')
    expect(labels).not.toContain('Re-run')
    expect(labels).not.toContain('Edit & run')
    expect(labels).not.toContain('Download HAR')
    expect(labels).not.toContain('Download log')
    expect(labels).not.toContain('Save run')

    await act(async () => {
      Array.from(host.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent?.trim() === 'Close saved run')!.click()
    })
    expect(onCloseSaved).toHaveBeenCalledTimes(1)
  })
})
