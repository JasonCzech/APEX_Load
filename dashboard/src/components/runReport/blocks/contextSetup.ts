import type { TestRunManifest, TestSummary } from '../../../types'

/**
 * What the Infrastructure and Setup & evidence cards' blocks read beyond the
 * shared BlockContext (EX6.1). Every field is optional.
 */
export interface SetupBlockContext {
  /** The run as the page loaded it. */
  test?: TestSummary
  /** The run's manifest (useExecutionTestManifest). */
  manifest?: TestRunManifest | null
  /** Whether imported dashboard panels were found for the run; null while unknown. */
  importedDashboardsPresent?: boolean | null
}
