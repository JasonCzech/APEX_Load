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

  it('carries the SLA status vocabulary the page uses', () => {
    expect(REPORT_SLA_STATUS_VOCABULARY.map(status => status.kind)).toEqual([...SLA_STATUS_KINDS])
    for (const status of REPORT_SLA_STATUS_VOCABULARY) expect(status.label).toBe(slaStatusLabel(status.kind))
    const warn = REPORT_SLA_STATUS_VOCABULARY.find(status => status.kind === 'warn')
    expect(warn && 'variants' in warn ? warn.variants.near_limit_pct.replace('{pct}', '94') : '').toBe(slaStatusLabel('warn', { nearLimitPct: 94 }))
    expect(warn && 'variants' in warn ? warn.variants.warning_only : '').toBe(slaStatusLabel('warn', { warningOnly: true }))
    const fail = REPORT_SLA_STATUS_VOCABULARY.find(status => status.kind === 'fail')
    expect(fail && 'variants' in fail ? fail.variants.error_rate : '').toBe(slaStatusLabel('fail', { errorRate: true }))
  })
})
