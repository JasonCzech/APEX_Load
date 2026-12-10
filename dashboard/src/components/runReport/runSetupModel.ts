import type { TestRunManifestScript } from '../../types'
import { recordedTime } from './executionPresentation'
import { reportTime } from './metricVocabulary'

// The Setup section's wording for recorded times and script revisions
// (RunExecutionDetails), shared with its report blocks.

/** A recorded run time in the viewer's zone. The zone is not repeated here: the card names it once. */
export function runTime(value?: string): string {
  const time = recordedTime(value)
  return time === undefined ? 'Not recorded' : reportTime(time, 'cell')
}

/** The saved script content a group ran: its authored version and when it was saved. */
export function scriptRevisionText(script: TestRunManifestScript | undefined): string {
  if (!script?.script_version && !script?.script_saved_at) return 'Not recorded'
  const version = script.script_version ? `Version ${script.script_version}` : 'Unversioned'
  return script.script_saved_at ? `${version}, saved ${runTime(script.script_saved_at)}` : version
}
