// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import type { RunArchiveReport } from '../../types'
import ConfidenceChip from './ConfidenceChip'
import { confidenceChipText, confidenceSummary } from './confidenceModel'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

function report(partial: Record<string, unknown>): RunArchiveReport {
  return { manifest: {}, overview: {}, ...partial } as unknown as RunArchiveReport
}

const telemetryFinding = { compliant: false, criterion: 'sample_age', summary: 'Sample age exceeded its budget in 3 intervals.' }

describe('confidenceSummary levels', () => {
  it.each([
    ['high: full coverage, no telemetry warning', report({ completeness: { score_pct: 100, status: 'complete', findings: [] } }), 'high'],
    ['review: coverage below 100%', report({ completeness: { score_pct: 85, status: 'needs_review', findings: [{ dimension: 'telemetry_gaps', severity: 'warning', penalty: 15, message: 'Interval summaries do not include telemetry health samples.' }] } }), 'review'],
    ['review: full coverage with a telemetry warning', report({ completeness: { score_pct: 100, status: 'complete' }, manifest: { telemetry_validity_findings: [telemetryFinding] } }), 'review'],
    ['review: a failed telemetry acceptance is a telemetry warning', report({ completeness: { score_pct: 100, status: 'complete' }, telemetry_acceptance: { outcome: 'fail', mode: 'advisory', criteria: [], reasons: ['loss above 1%'] } }), 'review'],
    ['review: a suspect run', report({ completeness: { score_pct: 100, status: 'complete' }, validity: { verdict: 'suspect', reasons: ['generator_cpu', 'data_exhausted'], rules_version: '1', windows: [], limitations: [] } }), 'review'],
    ['review: no score recorded', report({}), 'review'],
    ['review: exactly 70%', report({ completeness: { score_pct: 70, status: 'incomplete', findings: [] } }), 'review'],
    ['low: below 70%', report({ completeness: { score_pct: 69, status: 'incomplete', findings: [] } }), 'low'],
    ['low: an invalid run at full coverage', report({ completeness: { score_pct: 100, status: 'complete' }, validity: { verdict: 'invalid', reasons: [], rules_version: '1', windows: [], limitations: [] } }), 'low'],
  ] as const)('%s', (_name, input, level) => {
    expect(confidenceSummary(input).level).toBe(level)
  })

  it('ignores compliant telemetry findings and an unknown validity', () => {
    const summary = confidenceSummary(report({
      completeness: { score_pct: 100, status: 'complete' },
      manifest: { telemetry_validity_findings: [{ ...telemetryFinding, compliant: true }] },
      validity: { verdict: 'unknown', reasons: [], rules_version: '1', windows: [], limitations: [] },
    }))
    expect(summary).toMatchObject({ level: 'high', telemetryWarnings: 0, items: [] })
  })
})

describe('confidenceSummary items', () => {
  it('lists each completeness finding with its penalty, then telemetry, then run validity', () => {
    const findings = [
      { dimension: 'telemetry_gaps', severity: 'warning', penalty: 15, message: 'Interval summaries do not include telemetry health samples.' },
      { dimension: 'archive_writer', severity: 'critical', penalty: 25, message: 'The run ended with an error.' },
      { dimension: 'redaction', severity: 'warning', penalty: 0, message: 'Some values were redacted.' },
    ]
    const summary = confidenceSummary(report({
      completeness: { score_pct: 60, status: 'incomplete', findings },
      manifest: { telemetry_validity_findings: [telemetryFinding] },
      validity: { verdict: 'suspect', reasons: ['generator_cpu', 'data_exhausted'], rules_version: '1', windows: [], limitations: [] },
    }))
    expect(summary.items.slice(0, findings.length).map(item => item.detail)).toEqual(findings.map(finding => finding.message))
    expect(summary.items).toEqual([
      { label: 'Telemetry gaps', penaltyPct: 15, detail: findings[0].message, target: 'evidence' },
      { label: 'Run error', penaltyPct: 25, detail: findings[1].message, target: 'evidence' },
      { label: 'Redaction', detail: findings[2].message, target: 'evidence' },
      { label: 'Telemetry', detail: telemetryFinding.summary, target: 'evidence' },
      { label: 'Run validity', detail: 'Suspect run: A load generator held high CPU; test data ran out.', target: 'diagnostics' },
    ])
    expect(summary).toMatchObject({ level: 'low', scorePct: 60, telemetryWarnings: 1, breakdownMissing: false })
  })

  it('says the breakdown was not recorded when a score below 100% has no findings', () => {
    const summary = confidenceSummary(report({ completeness: { score_pct: 85, status: 'needs_review' } }))
    expect(summary.breakdownMissing).toBe(true)
    expect(summary.items).toEqual([{ label: 'Breakdown not recorded', detail: 'The archive recorded 85% evidence coverage without the findings behind it.', target: 'evidence' }])
  })

  it('reads as one line in the header', () => {
    const summary = confidenceSummary(report({
      completeness: { score_pct: 85, status: 'needs_review', findings: [{ dimension: 'telemetry_gaps', severity: 'warning', penalty: 15, message: 'gap' }] },
      manifest: { telemetry_validity_findings: [telemetryFinding] },
    }))
    expect(confidenceChipText(summary)).toBe('Confidence: Review — 85% evidence, 1 telemetry warning')
    expect(confidenceChipText(confidenceSummary(report({ completeness: { score_pct: 100, status: 'complete' } })))).toBe('Confidence: High — 100% evidence')
  })

  it('judges the level on the percentage it shows, so the chip never contradicts itself at a boundary', () => {
    const text = (score: number) => confidenceChipText(confidenceSummary(report({ completeness: { score_pct: score, status: 'needs_review', findings: [{ dimension: 'telemetry_gaps', severity: 'warning', penalty: 1, message: 'gap' }] } })))
    expect(text(69.6)).toBe('Confidence: Review — 70% evidence')
    expect(text(69.4)).toBe('Confidence: Low — 69% evidence')
    expect(text(99.6)).toBe('Confidence: High — 100% evidence')
    expect(text(99.4)).toBe('Confidence: Review — 99% evidence')
  })
})

describe('ConfidenceChip', () => {
  let container: HTMLDivElement
  let root: Root

  beforeEach(() => {
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
  })

  afterEach(async () => {
    await act(async () => root.unmount())
    container.remove()
  })

  it('reads "No evidence" when the run kept no archive', async () => {
    await act(async () => root.render(<ConfidenceChip report={null} hasArchive={false} onOpenEvidence={() => undefined} />))
    expect(container.textContent).toBe('Confidence: No evidence')
    expect(container.querySelector('button')).toBeNull()
  })

  it('lists the findings with penalties and offers one link to Setup & evidence', async () => {
    const onOpenEvidence = vi.fn()
    const input = report({
      completeness: { score_pct: 85, status: 'needs_review', findings: [{ dimension: 'telemetry_gaps', severity: 'warning', penalty: 15, message: 'Interval summaries do not include telemetry health samples.' }] },
    })
    await act(async () => root.render(<ConfidenceChip report={input} hasArchive onOpenEvidence={onOpenEvidence} />))
    const details = container.querySelector('details')!
    expect(details.dataset.level).toBe('review')
    expect(container.querySelector('summary')?.textContent).toBe('Confidence: Review — 85% evidence')
    expect(Array.from(container.querySelectorAll('li')).map(item => item.textContent)).toEqual(['Telemetry gaps −15Interval summaries do not include telemetry health samples.'])
    const buttons = container.querySelectorAll('button')
    expect(buttons).toHaveLength(1)
    await open(details)
    buttons[0].focus()
    await act(async () => buttons[0].click())
    expect(onOpenEvidence).toHaveBeenCalledTimes(1)
    expect(details.open).toBe(false)
    // Focus stays on the chip; it never drops to the page.
    expect(document.activeElement).toBe(container.querySelector('summary'))
  })

  // Opens the chip as a click on its summary does, with the toggle event the browser sends.
  async function open(details: HTMLDetailsElement) {
    await act(async () => {
      details.open = true
      details.dispatchEvent(new Event('toggle'))
    })
  }

  const coverage = () => report({ completeness: { score_pct: 85, status: 'needs_review', findings: [{ dimension: 'telemetry_gaps', severity: 'warning', penalty: 15, message: 'gap' }] } })

  it('closes on Escape inside it and returns focus to the chip; Escape elsewhere is left alone', async () => {
    const input = document.createElement('input')
    document.body.appendChild(input)
    try {
      await act(async () => root.render(<ConfidenceChip report={coverage()} hasArchive onOpenEvidence={() => undefined} />))
      const details = container.querySelector('details')!
      await open(details)
      // Typing elsewhere: Escape is not the chip's.
      input.focus()
      const elsewhere = new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true })
      await act(async () => { input.dispatchEvent(elsewhere) })
      expect(elsewhere.defaultPrevented).toBe(false)
      expect(document.activeElement).toBe(input)
      expect(details.open).toBe(true)

      const button = container.querySelector('button')!
      button.focus()
      await act(async () => { button.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true })) })
      expect(details.open).toBe(false)
      expect(document.activeElement).toBe(container.querySelector('summary'))
    } finally {
      input.remove()
    }
  })

  it('closes when focus leaves it, without pulling focus back', async () => {
    const input = document.createElement('input')
    document.body.appendChild(input)
    try {
      await act(async () => root.render(<ConfidenceChip report={coverage()} hasArchive onOpenEvidence={() => undefined} />))
      const details = container.querySelector('details')!
      await open(details)
      const button = container.querySelector('button')!
      button.focus()
      // Within the chip: stays open.
      await act(async () => container.querySelector<HTMLElement>('summary')!.focus())
      expect(details.open).toBe(true)
      await act(async () => input.focus())
      expect(details.open).toBe(false)
      expect(document.activeElement).toBe(input)
    } finally {
      input.remove()
    }
  })

  it('closes on a pointer down outside it, not inside it, keeping focus off the page body', async () => {
    const outside = document.createElement('button')
    document.body.appendChild(outside)
    try {
      await act(async () => root.render(<ConfidenceChip report={coverage()} hasArchive onOpenEvidence={() => undefined} />))
      const details = container.querySelector('details')!
      await open(details)
      // Inside the body: stays open.
      await act(async () => { container.querySelector('li')!.dispatchEvent(new MouseEvent('mousedown', { bubbles: true })) })
      expect(details.open).toBe(true)
      // Outside, with focus inside the body: closes and the chip takes focus.
      container.querySelector('button')!.focus()
      await act(async () => { outside.dispatchEvent(new MouseEvent('mousedown', { bubbles: true })) })
      expect(details.open).toBe(false)
      expect(document.activeElement).toBe(container.querySelector('summary'))
    } finally {
      outside.remove()
    }
  })
})
