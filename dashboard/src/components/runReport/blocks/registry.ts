import { REPORT_BLOCK_CATALOG, type ReportBlockCatalogEntry } from '../../../types/generated/reportBlockCatalog'
import { anatomyStackBlock } from './anatomyStack'
import { browserBlock } from './browser'
import { browserFindingsBlock } from './browserFindings'
import { connectionBlock } from './connection'
import { deviceExperienceBlock } from './deviceExperience'
import { errorPatternsBlock } from './errorPatterns'
import { errorsStateBlock } from './errorsState'
import { exemplarScatterBlock } from './exemplarScatter'
import { exemplarsBlock } from './exemplars'
import { findingsBlock } from './findings'
import { groupBreakdownBlock } from './groupBreakdown'
import { importedDashboardsBlock } from './importedDashboards'
import { interactionMapBlock } from './interactionMap'
import { iterationReplayBlock } from './iterationReplay'
import { journeyRiskBlock } from './journeyRisk'
import { kpiScorecardBlock } from './kpiScorecard'
import { latencyDistributionBlock } from './latencyDistribution'
import { llmBlock } from './llm'
import { loadImpactBlock } from './loadImpact'
import { networkPhasesBlock } from './networkPhases'
import { payloadBlock } from './payload'
import { plannedObservedLoadBlock } from './plannedObservedLoad'
import { resourcePeaksBlock } from './resourcePeaks'
import { rootCauseBlock } from './rootCause'
import { runShapeBlock } from './runShape'
import { scalabilityBlock } from './scalability'
import { goalAttainmentBlock } from './goalAttainment'
import { errorsTimelineBlock, infrastructureTimelineBlock, phasesTimelineBlock } from './sectionTimelines'
import { setupBlock } from './setup'
import { slaMarginBlock } from './slaMargin'
import { slaScoreboardBlock } from './slaScoreboard'
import { soapBreakdownBlock } from './soapBreakdown'
import { systemUnderTestBlock } from './systemUnderTest'
import { targetsBlock } from './targets'
import { timeAnatomyBlock } from './timeAnatomy'
import { timelineBlock } from './timeline'
import type { CardBlockId, ReportBlock } from './types'

/**
 * The block registry (EX3.1, completed by EX6.1): one entry per dashboard card
 * that can be captured into a report, in the page's section order. The report
 * builder iterates it; the page keeps its own layout and wraps each card in
 * ReportBlockFrame.
 */
const BLOCKS = [
  kpiScorecardBlock,
  timelineBlock,
  slaScoreboardBlock,
  slaMarginBlock,
  runShapeBlock,
  findingsBlock,
  groupBreakdownBlock,
  latencyDistributionBlock,
  scalabilityBlock,
  goalAttainmentBlock,
  loadImpactBlock,
  anatomyStackBlock,
  timeAnatomyBlock,
  connectionBlock,
  payloadBlock,
  networkPhasesBlock,
  phasesTimelineBlock,
  exemplarScatterBlock,
  exemplarsBlock,
  rootCauseBlock,
  errorsTimelineBlock,
  errorPatternsBlock,
  errorsStateBlock,
  infrastructureTimelineBlock,
  resourcePeaksBlock,
  systemUnderTestBlock,
  targetsBlock,
  plannedObservedLoadBlock,
  setupBlock,
  soapBreakdownBlock,
  llmBlock,
  browserBlock,
  browserFindingsBlock,
  interactionMapBlock,
  journeyRiskBlock,
  deviceExperienceBlock,
  importedDashboardsBlock,
  iterationReplayBlock,
] as unknown as readonly ReportBlock[]

export const REPORT_BLOCK_REGISTRY: ReadonlyMap<CardBlockId, ReportBlock> = new Map<CardBlockId, ReportBlock>(BLOCKS.map(block => [block.id, block]))

/**
 * Catalog cards with no registry entry: rendered from their server section
 * (or listed as not captured). Empty since EX6.1; registry.test.ts holds it
 * to the catalog, so a new catalog card needs a block before it ships.
 */
export const UNREGISTERED_CARD_ALLOWLIST: readonly CardBlockId[] = []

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
