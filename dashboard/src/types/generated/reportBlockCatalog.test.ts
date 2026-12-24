import { describe, expect, it } from 'vitest'
import {
  REPORT_BLOCK_CATALOG,
  REPORT_BLOCK_CATALOG_VERSION,
  REPORT_METRIC_VOCABULARY,
  REPORT_SLA_STATUS_VOCABULARY,
  type ReportBlockId,
} from './reportBlockCatalog'
import { METRIC_IDS, SLA_STATUS_KINDS, metricLabel, metricUnit, slaStatusLabel } from '../../components/runReport/metricVocabulary'

describe('generated report block catalog', () => {
  it('has unique ids', () => {
    const ids = REPORT_BLOCK_CATALOG.map(block => block.id)
    expect(new Set(ids).size).toBe(ids.length)
  })

  it('gives every card a label and every id its kind prefix', () => {
    for (const block of REPORT_BLOCK_CATALOG) {
      expect(block.id.startsWith(`${block.kind}.`)).toBe(true)
      if (block.kind === 'card') expect(block.label.trim()).not.toBe('')
    }
  })

  it('names fallbacks only for registered sections', () => {
    const sections = new Set(REPORT_BLOCK_CATALOG.filter(block => block.kind === 'section').map(block => block.id.slice('section.'.length)))
    for (const block of REPORT_BLOCK_CATALOG) {
      const fallbacks: (readonly string[])[] = [block.sectionFallback]
      if ('fallbackByProfile' in block) fallbacks.push(...Object.values(block.fallbackByProfile))
      if ('fallbackByMode' in block) fallbacks.push(...Object.values(block.fallbackByMode))
      for (const id of fallbacks.flat()) expect(sections.has(id), `${block.id} → ${id}`).toBe(true)
    }
  })

  it('types the block id union', () => {
    const timeline: ReportBlockId = 'card.timeline'
    expect(REPORT_BLOCK_CATALOG.some(block => block.id === timeline)).toBe(true)
    expect(REPORT_BLOCK_CATALOG_VERSION).toMatch(/^[0-9a-f]{12}$/)
  })

  it('carries the metric vocabulary the page uses', () => {
    expect(REPORT_METRIC_VOCABULARY.map(metric => metric.id)).toEqual(METRIC_IDS)
    for (const metric of REPORT_METRIC_VOCABULARY) {
      const id = metric.id as (typeof METRIC_IDS)[number]
      expect(metric.label).toBe(metricLabel(id, 'tile'))
      expect(metric.unit).toBe(metricUnit(id))
    }
  })

  it('carries the SLA status vocabulary the page reads (EX5.2)', () => {
    // Every kind has a base status named after it, in the scoreboard's worst-first order.
    expect([...new Set(REPORT_SLA_STATUS_VOCABULARY.map(status => status.kind))]).toEqual([...SLA_STATUS_KINDS])
    for (const kind of SLA_STATUS_KINDS) {
      const base = REPORT_SLA_STATUS_VOCABULARY.find(status => status.status === kind)
      expect(base?.label, kind).toBe(slaStatusLabel(kind))
    }
    expect(REPORT_SLA_STATUS_VOCABULARY.map(status => status.status)).toEqual(['fail', 'fail_error_rate', 'warn', 'warn_warning_only', 'pass', 'not_timed', 'not_observed', 'no_sla'])
    const warn = REPORT_SLA_STATUS_VOCABULARY.find(status => status.status === 'warn')
    expect(warn && 'detail' in warn ? warn.detail.replace('{pct}', '94') : '').toBe(slaStatusLabel('warn', { nearLimitPct: 94 }))
    expect(REPORT_SLA_STATUS_VOCABULARY.find(status => status.status === 'warn_warning_only')?.label).toBe(slaStatusLabel('warn', { warningOnly: true }))
    expect(REPORT_SLA_STATUS_VOCABULARY.find(status => status.status === 'fail_error_rate')?.label).toBe(slaStatusLabel('fail', { errorRate: true }))
  })
})
