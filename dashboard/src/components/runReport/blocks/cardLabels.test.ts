import { describe, expect, it } from 'vitest'

import { REPORT_BLOCK_CATALOG } from '../../../types/generated/reportBlockCatalog'
import { CARD_LABELS } from './cardLabels'

describe('card labels', () => {
  it('names every catalog card as the catalog does', () => {
    const cards = Object.fromEntries(REPORT_BLOCK_CATALOG.filter(entry => entry.kind === 'card').map(entry => [entry.id, entry.label]))
    expect(CARD_LABELS).toEqual(cards)
  })
})
