// @vitest-environment jsdom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { expect, it, vi } from 'vitest'
import type { RunArchiveReport } from '../types'

const apiFetch = vi.hoisted(() => vi.fn())
const plot = vi.hoisted(() => ({ slaLines: undefined as unknown }))
vi.mock('../hooks/apiClient', async importOriginal => ({ ...await importOriginal<typeof import('../hooks/apiClient')>(), apiFetch }))
vi.mock('./MonitorTimelinePlot', () => ({
  default: (props: { slaLines?: unknown }) => { plot.slaLines = props.slaLines; return <div>Plot</div> },
}))

import MonitorArchiveEvidence from './MonitorArchiveEvidence'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

const sla = (id: string, overrides: Record<string, unknown> = {}) => ({ id, family: 'monitor', metric: 'cpu_usage', unit: 'percent', statistic: 'max', comparator: 'lt', threshold: 80, severity: 'fail', enabled: true, provenance: 'scenario', ...overrides })
const result = (id: string, status: string, overrides: Record<string, unknown> = {}) => ({ sla: sla(id, overrides), status, unit: 'percent', series_evaluated: 1, series_breached: 0, series_not_evaluated: 0, coverage_pct: 100, message: '' })

it('passes the limits that judged the selected archived series to the plot', async () => {
  const container = document.createElement('div'); document.body.appendChild(container); const root = createRoot(container)
  const point = { run_id: 'run', source: 'dt', metric_name: 'cpu_usage', unit: 'percent', value: 40, quality: 'valid', timestamp_utc: '2026-10-03T12:00:00Z', dimensions: { host: 'a' }, provider: { name: 'dynatrace', statistic: 'avg', resolution_seconds: 60 } }
  apiFetch.mockResolvedValue(new Response(`${JSON.stringify(point)}\n`))
  const report = {
    manifest: { monitor_evidence_file: 'monitor_evidence.v1.jsonl', monitor_coverage: [{ job_id: 'run:dt', source_id: 'dt', source_revision: 1, state: 'complete', dynatrace: {} }] },
    metric_sla_results: [
      result('cpu', 'pass'),
      result('other-host', 'pass', { threshold: 60, dimensions: { host: 'b' } }),
      result('skipped', 'not_applicable', { threshold: 50 }),
      // A provider-pinned rule is tied to a provider query the plotted series does not identify.
      result('provider-pinned:1', 'fail', { threshold: 30, source_id: 'dt' }),
    ],
  } as unknown as RunArchiveReport
  try {
    await act(async () => root.render(<MonitorArchiveEvidence report={report} testId="run" />))
    const load = Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Load archived metric timeline')!
    await act(async () => load.click())
    await act(async () => { await Promise.resolve() })
    expect(container.textContent).toContain('Plot')
    expect(plot.slaLines).toEqual([{ y: 80, label: 'SLA < 80%' }])
  } finally { act(() => root.unmount()); container.remove() }
})
