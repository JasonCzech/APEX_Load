import { REPORT_BLOCK_CATALOG, type ReportBlockCatalogEntry } from '../../../types/generated/reportBlockCatalog'
import { kpiScorecardBlock } from './kpiScorecard'
import { slaScoreboardBlock } from './slaScoreboard'
import { timelineBlock } from './timeline'
import type { CardBlockId, ReportBlock } from './types'

/**
 * The block registry (EX3.1): one entry per dashboard card that can be
 * captured into a report. The report builder iterates it; the page keeps its
 * own layout and wraps each registered card in ReportBlockFrame.
 */
export const REPORT_BLOCK_REGISTRY: ReadonlyMap<CardBlockId, ReportBlock> = new Map<CardBlockId, ReportBlock>([
  [kpiScorecardBlock.id, kpiScorecardBlock as unknown as ReportBlock],
  [timelineBlock.id, timelineBlock as unknown as ReportBlock],
  [slaScoreboardBlock.id, slaScoreboardBlock as unknown as ReportBlock],
])

/**
 * Catalog cards with no registry entry yet: rendered from their server
 * section (or listed as not captured). This list only shrinks; it must be
 * empty by EX6.1 (registry.test.ts holds it to the catalog).
 */
export const UNREGISTERED_CARD_ALLOWLIST: readonly CardBlockId[] = [
  'card.group_breakdown',
  'card.time_anatomy',
  'card.network_phases',
  'card.resource_peaks',
  'card.error_patterns',
  'card.findings',
  'card.root_cause',
  'card.soap_breakdown',
  'card.llm',
  'card.browser',
  'card.browser_findings',
  'card.interaction_map',
  'card.journey_risk',
  'card.imported_dashboards',
  'card.planned_observed_load',
  'card.setup',
  'card.load_impact',
  'card.exemplars',
  'card.iteration_replay',
  'card.sla_margin',
  'card.run_shape',
  'card.scalability',
  'card.latency_distribution',
  'card.anatomy_stack',
  'card.connection',
  'card.payload',
  'card.exemplar_scatter',
  'card.phases_timeline',
  'card.errors_timeline',
  'card.infrastructure_timeline',
  'card.errors_state',
  'card.system_under_test',
  'card.targets',
]

const CATALOG_BY_ID = new Map<string, ReportBlockCatalogEntry>(REPORT_BLOCK_CATALOG.map(entry => [entry.id, entry]))

export function catalogEntry(id: string): ReportBlockCatalogEntry | undefined {
  return CATALOG_BY_ID.get(id)
}

/** A block's name: the catalog label, or the id for a block this build does not know. */
export function blockLabel(id: string): string {
  return catalogEntry(id)?.label || id
}

export function registeredBlock(id: string): ReportBlock | undefined {
  return REPORT_BLOCK_REGISTRY.get(id as CardBlockId)
}
