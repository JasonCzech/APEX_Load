/**
 * The override paths a tab renders with its own control, collected while the
 * tab's field() calls run. A panel list reads it through AfterInlineFields, so
 * the list sees every inline path wherever it sits in the tab.
 */
export interface InlineOverridePaths {
  /** A control renders this path. */
  add: (path: string) => void
  /** A control renders this path and every path under it (key-by-key map editors). */
  addPrefix: (path: string) => void
  has: (path: string) => boolean
}

export function createInlineOverridePaths(): InlineOverridePaths {
  const paths = new Set<string>()
  const prefixes = new Set<string>()
  return {
    add: path => { paths.add(path) },
    addPrefix: path => { prefixes.add(path) },
    has: path => paths.has(path) || [...prefixes].some(prefix => path === prefix || path.startsWith(`${prefix}.`)),
  }
}
