/** Warnings a notice lists before it says how many more there are. */
const LISTED_WARNINGS = 3

/**
 * An import save's warnings (each dataset whose data pool must be chosen
 * again), as a sentence to append to the save's notice: the first three and
 * how many more. Empty when there are none.
 */
export function importWarningsText(warnings: string[] | undefined): string {
  const listed = (warnings || []).map(warning => warning.trim()).filter(Boolean)
  if (listed.length === 0) return ''
  const more = listed.length - LISTED_WARNINGS
  const shown = more > 0 ? [...listed.slice(0, LISTED_WARNINGS), `and ${more} more`] : listed
  return ` Needs attention: ${shown.join(' · ')}`
}

/**
 * Where a single GitHub import's notice goes. The library shows it when it
 * stays in view; when the saved script opens in the editor, a notice that
 * names links to choose again goes to the editor and the library keeps none.
 */
export function githubImportNotices(scriptName: string, warnings: string[] | undefined, opensEditor: boolean): { library: string; editor?: string } {
  const attention = importWarningsText(warnings)
  const notice = `Imported "${scriptName}" from GitHub.${attention}`
  if (!opensEditor) return { library: notice }
  return attention ? { library: '', editor: notice } : { library: notice }
}
