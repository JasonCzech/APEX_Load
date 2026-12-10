import type { TestSummary } from '../../../types'

/**
 * What the Browser cards' blocks (browser metrics, findings, interaction map,
 * journey risk, imported dashboards) read beyond the shared BlockContext
 * (EX6.1). Every field is optional.
 */
export interface BrowserBlockContext {
  /** The run's project ("default" when it has none), as the Browser cards ask with it. */
  projectId?: string
  /** Whether the run has a Browser area (the page's runHasBrowserArea); derived from the report and run when left out. */
  hasBrowserEvidence?: boolean
  /** The completed baseline run the imported dashboard panels overlay (the page's baselineReadyTest). */
  baselineTest?: TestSummary | null
}
