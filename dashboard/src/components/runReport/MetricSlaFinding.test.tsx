// @vitest-environment jsdom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { expect, it, vi } from 'vitest'

import type { MetricSLAResult, ResolvedMetricSLA } from '../../types/metricSla'
import MetricSlaFinding from './MetricSlaFinding'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

function result(status: MetricSLAResult['status'], severity: ResolvedMetricSLA['severity'] = 'fail'): MetricSLAResult {
  const sla: ResolvedMetricSLA = { id: `sla-${status}-${severity}`, family: 'network_latency', metric: 'latency_ms', unit: 'ms', statistic: 'avg', comparator: 'lte', threshold: 100, severity, enabled: true, provenance: 'system_default' }
  return { sla, status, unit: 'ms', series_evaluated: 1, series_breached: status === 'fail' || status === 'warning' ? 1 : 0, series_not_evaluated: 0, coverage_pct: 100, message: '' }
}

async function mount(results: MetricSLAResult[], onReview = vi.fn()) {
  const node = document.createElement('div')
  const root = createRoot(node)
  await act(async () => root.render(<MetricSlaFinding results={results} onReview={onReview} />))
  return { node, onReview, unmount: () => act(async () => root.unmount()) }
}

it('names failed, warned and not-evaluated metric SLAs and jumps to the scoreboard', async () => {
  const view = await mount([result('fail'), result('warning', 'warning'), result('not_evaluated'), result('not_evaluated', 'warning'), result('pass')])
  try {
    expect(view.node.querySelector('p')?.textContent).toContain('Metric SLAs: 1 failed, 1 breached a warning limit and 2 could not be evaluated.')
    const button = view.node.querySelector('button')
    expect(button?.textContent).toBe('Review metric SLAs')
    expect(button?.getAttribute('type')).toBe('button')
    await act(async () => button?.click())
    expect(view.onReview).toHaveBeenCalledTimes(1)
  } finally {
    await view.unmount()
  }
})

it('reports a warning-severity SLA that was not evaluated', async () => {
  const view = await mount([result('not_evaluated', 'warning'), result('pass')])
  try {
    expect(view.node.textContent).toContain('Metric SLAs: 1 could not be evaluated.')
  } finally {
    await view.unmount()
  }
})

it('renders nothing when every metric SLA passed or did not apply', async () => {
  const view = await mount([result('pass'), result('not_applicable')])
  try {
    expect(view.node.innerHTML).toBe('')
  } finally {
    await view.unmount()
  }
})
