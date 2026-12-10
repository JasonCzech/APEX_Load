import type { ReportLens } from '../../../appRouting'
import type { RcaAnalysisResponse } from '../../../types/rca'

/**
 * What the Where time goes and Errors cards' blocks read beyond the shared
 * BlockContext (EX6.1). Every field is optional.
 */
export interface TimeErrorsBlockContext {
  /** The run's root-cause analysis as the Root cause panel holds it (useRootCauseAnalysis). */
  rootCause?: { response: RcaAnalysisResponse | null; loading: boolean; error: string }
  /** The transaction selected on the page (the time anatomy's and the events' selection). */
  selectedTransaction?: string
  /** The page's audience lens: the time anatomy's default statistic and the tail bars it lists follow it. */
  reportLens?: ReportLens
}
