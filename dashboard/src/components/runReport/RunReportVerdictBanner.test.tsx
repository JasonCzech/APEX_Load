// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import type { RunArchiveReport } from '../../types'
import RunReportVerdictBanner from './RunReportVerdictBanner'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

describe('RunReportVerdictBanner', () => {
  let container: HTMLDivElement
  let root: Root
  beforeEach(() => { container = document.createElement('div'); document.body.append(container); root = createRoot(container) })
  afterEach(async () => { await act(async () => root.unmount()); container.remove() })

  it('is one flat panel that names the computed verdict once', async () => {
    await act(async () => root.render(<RunReportVerdictBanner report={{ overview: {} } as unknown as RunArchiveReport} annotations={null} status="" explanation="" saving={false}
      onStatusChange={vi.fn()} onExplanationChange={vi.fn()} onSaveOverride={vi.fn(async () => true)} />))
    // The page wraps it in the one "Analyst assessment" disclosure; no second level inside.
    expect(container.querySelector('details')).toBeNull()
    expect(container.querySelector('h1')).toBeNull()
    const badge = container.querySelector('.run-report-verdict-badge')!
    const occurrences = (container.textContent || '').split(badge.textContent || '').length - 1
    expect(occurrences).toBe(1)
    expect(container.querySelector('select')).not.toBeNull()
    expect(container.querySelector('textarea')).not.toBeNull()
  })

  it('shows the saved analyst assessment read-only beside the computed verdict', async () => {
    const report = { overview: {}, verdict: { status: 'Fail', failed: true, conditional: false, explanation: '3 of 4 transactions exceeded P95 ≤ 800 ms.' } } as unknown as RunArchiveReport
    const annotations = {
      test_id: 'run-1', profile: 'executive', title: '', prepared_by: '', executive_narrative: '', section_comments: {}, updated_at: '', updated_by: '',
      verdict_override: 'Conditional Pass', verdict_explanation: 'Accepted: the breach is the payment stub.', verdict_updated_by: 'analyst', verdict_profile: 'engineer',
    }
    await act(async () => root.render(<RunReportVerdictBanner readOnly report={report} annotations={annotations} />))
    const banner = container.querySelector('[aria-label="Analyst assessment"]')!
    expect(banner.querySelector('.run-report-verdict-readonly')?.textContent).toBe('Computed Fail · Analyst: Conditional pass — Accepted: the breach is the payment stub.')
    expect(banner.textContent).toContain('Set by analyst from the Engineer report.')
    // Nothing to edit on the reading surface.
    expect(container.querySelectorAll('select, textarea, input, button')).toHaveLength(0)

    const none = { ...annotations, verdict_override: '', verdict_explanation: '' }
    await act(async () => root.render(<RunReportVerdictBanner readOnly report={report} annotations={none} />))
    expect(container.querySelector('.run-report-verdict-readonly')?.textContent).toBe('Computed Fail · Analyst: no assessment recorded')
    expect(container.querySelectorAll('select, textarea, input, button')).toHaveLength(0)
    // Nothing is said about the assessment while it loads, and a failed load says so.
    await act(async () => root.render(<RunReportVerdictBanner readOnly report={report} annotations={null} loading />))
    expect(container.querySelector('.run-report-verdict-readonly')?.textContent).toBe('Computed Fail')
    await act(async () => root.render(<RunReportVerdictBanner readOnly report={report} annotations={null} unavailable />))
    expect(container.querySelector('.run-report-verdict-readonly')?.textContent).toBe('Computed Fail · Analyst assessment unavailable')
  })
})
