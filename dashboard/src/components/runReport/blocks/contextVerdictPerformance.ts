import type { RankedFinding, ReportInsightNotEvaluated } from '../findingsModel'

/**
 * What the Verdict and Performance cards' blocks read beyond the shared
 * BlockContext (EX6.1). Every field is optional: the page fills it, and a
 * block whose input is missing says so (or is unavailable).
 */
export interface VerdictPerformanceBlockContext {
  /** The ranked findings the Findings card lists (rankFindings). */
  findings?: readonly RankedFinding[] | null
  /** Insights the server could not evaluate (insightsNotEvaluated). */
  findingsNotEvaluated?: readonly ReportInsightNotEvaluated[]
  /** The population the latency distribution asks for ('script' when transactions are collapsed). */
  distributionPopulation?: string
}
