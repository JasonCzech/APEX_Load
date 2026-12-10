import { describe, expect, it } from 'vitest'

import { REPORT_BLOCK_CATALOG } from '../../../types/generated/reportBlockCatalog'
import { catalogEntry, REPORT_BLOCK_REGISTRY, UNREGISTERED_CARD_ALLOWLIST } from './registry'
import type { ReportBlockView } from './types'

const VIEW_KEY_OF: Record<keyof ReportBlockView, string> = { window: 'window', transactions: 'transactions', graphs: 'graphs', sort: 'sort', filter: 'filter', mode: 'mode' }

describe('report block registry', () => {
  it('registers only catalog cards', () => {
    for (const [id, block] of REPORT_BLOCK_REGISTRY) {
      expect(block.id).toBe(id)
      const entry = catalogEntry(id)
      expect(entry, id).toBeDefined()
      expect(entry?.kind).toBe('card')
      expect(entry?.serverOnly).toBe(false)
    }
  })

  it('registers every catalog card (EX6.1)', () => {
    const cards = REPORT_BLOCK_CATALOG.filter(entry => entry.kind === 'card').map(entry => entry.id).sort()
    expect([...REPORT_BLOCK_REGISTRY.keys()].sort()).toEqual(cards)
    expect(UNREGISTERED_CARD_ALLOWLIST).toEqual([])
  })

  it('gives every block with figures a stage, and no block figures its catalog entry refuses', () => {
    for (const [id, block] of REPORT_BLOCK_REGISTRY) {
      if (block.loadStage) expect(catalogEntry(id)?.accepts, id).toContain('figures')
    }
  })

  it('keeps every default view a JSON round trip, using only the block\'s view keys', () => {
    for (const [id, block] of REPORT_BLOCK_REGISTRY) {
      expect(JSON.parse(JSON.stringify(block.defaultView)), id).toEqual(block.defaultView)
      expect(block.pickView(JSON.parse(JSON.stringify(block.defaultView))), id).toEqual(block.defaultView)
      const definition = block.toDefinitionView(block.defaultView)
      const allowed = new Set<string>(catalogEntry(id)?.viewKeys ?? [])
      for (const key of Object.keys(definition ?? {})) expect(allowed.has(VIEW_KEY_OF[key as keyof ReportBlockView]), `${id} sets ${key}`).toBe(true)
    }
  })

  it('maps a full page view to the block\'s catalog view keys only', () => {
    const page = { graphs: ['vusers'], tx: ['Checkout'], txOnly: true, from: 1000, to: 5000, sort: { key: 'p95', dir: 'asc' }, result: 'fail', stage: true }
    for (const [id, block] of REPORT_BLOCK_REGISTRY) {
      const definition = block.toDefinitionView(block.pickView(page)) ?? {}
      const allowed = new Set<string>(catalogEntry(id)?.viewKeys ?? [])
      for (const key of Object.keys(definition)) expect(allowed.has(key), `${id} sets ${key}`).toBe(true)
      // What a definition holds comes back as the same page view.
      expect(block.toDefinitionView(block.fromDefinitionView(definition)), id).toEqual(Object.keys(definition).length ? definition : undefined)
    }
  })

  // Rollout: a catalog card without a registry entry renders from its server
  // section. The allow-list names exactly those cards and must shrink to
  // empty by EX6.1; a card registered here must leave it.
  it('allows exactly the unregistered catalog cards', () => {
    const cards = REPORT_BLOCK_CATALOG.filter(entry => entry.kind === 'card').map(entry => entry.id)
    const unregistered = cards.filter(id => !REPORT_BLOCK_REGISTRY.has(id as never)).sort()
    expect([...UNREGISTERED_CARD_ALLOWLIST].sort()).toEqual(unregistered)
    expect(new Set(UNREGISTERED_CARD_ALLOWLIST).size).toBe(UNREGISTERED_CARD_ALLOWLIST.length)
  })
})
