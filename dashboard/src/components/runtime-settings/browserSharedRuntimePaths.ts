import { RUNTIME_CONFIG_FIELDS } from '../../types/generated/runtimeConfigCatalog'

/**
 * The HTTP replay sections a browser (Playwright) script shares with HTTP
 * scripts. The browser takes its proxy, credentials, certificates, timeouts
 * and identity from config.browser, so of these sections it reads only the
 * rows the config catalog lists for the browser protocol.
 */
const SHARED_SECTIONS = ['http', 'browser_emulation'] as const

function barePath(path: string): string {
  return path.trim().replace(/^config\./, '')
}

function inSharedSection(path: string): boolean {
  return SHARED_SECTIONS.some(section => path === section || path.startsWith(`${section}.`))
}

/**
 * The config.http and config.browser_emulation rows the browser runtime
 * honors (HTTP errors as warnings, the new-user cache pair), from the catalog
 * protocols (pkg/dsl config_catalog.go protoHTTPAndBrowser), without `config.`.
 */
export const BROWSER_SHARED_RUNTIME_PATHS: readonly string[] = RUNTIME_CONFIG_FIELDS
  .filter(field => field.protocols.includes('browser'))
  .map(field => barePath(field.path))
  .filter(inSharedSection)

/** Whether a path is one of the shared rows the browser honors (or under one). */
export function isBrowserSharedRuntimePath(path: string): boolean {
  const bare = barePath(path)
  return BROWSER_SHARED_RUNTIME_PATHS.some(row => bare === row || bare.startsWith(`${row}.`))
}

/**
 * Whether a browser script reads an override path. Paths outside the shared
 * HTTP sections are judged by their section; inside them, a path the browser
 * reads is a shared row, under one, or a struct that holds one (a whole v1
 * http section still carries HTTP errors as warnings).
 */
export function browserReadsRuntimePath(path: string): boolean {
  const bare = barePath(path)
  if (!inSharedSection(bare)) return true
  return BROWSER_SHARED_RUNTIME_PATHS.some(row => bare === row || bare.startsWith(`${row}.`) || row.startsWith(`${bare}.`))
}

function isPlainRecord(value: unknown): value is Record<string, unknown> {
  return value !== null && typeof value === 'object' && !Array.isArray(value)
}

/**
 * Whether an override value sets nothing: unset, or the zero value a whole v1
 * section applies anyway ("", 0, false, an empty list or map). Splitting a v1
 * section writes these for the keys it did not set.
 */
export function runtimeOverrideValueIsEmpty(value: unknown): boolean {
  if (value === undefined || value === null || value === '' || value === 0 || value === false) return true
  if (Array.isArray(value)) return value.length === 0
  if (isPlainRecord(value)) return Object.values(value).every(runtimeOverrideValueIsEmpty)
  return false
}

/**
 * The override paths a listed path stands for when judging what a browser
 * script reads: the path itself, or, for a section that also holds a row the
 * browser reads (a whole v1 http or browser_emulation section, or
 * browser_emulation.cache), each key its value sets (runtimeOverrideValueIsEmpty), recursively. A whole v1
 * http section with a proxy and a timeout thus stands for http.proxy_mode,
 * http.proxy and http.request_timeout_ms beside HTTP errors as warnings.
 */
export function browserSharedSectionLeaves(path: string, value: unknown): string[] {
  const bare = barePath(path)
  if (!BROWSER_SHARED_RUNTIME_PATHS.some(row => row.startsWith(`${bare}.`))) return [bare]
  if (!isPlainRecord(value)) return []
  return Object.entries(value)
    .filter(([, child]) => !runtimeOverrideValueIsEmpty(child))
    .flatMap(([key, child]) => browserSharedSectionLeaves(`${bare}.${key}`, child))
}

/**
 * A copy of an HTTP section with only the leaves the browser honors, or
 * undefined when it holds none of them (Apply to groups onto a browser group).
 * Mirrors the backend browserReadHTTP.
 */
export function browserReadHTTP<T extends object>(section: T | undefined): Partial<T> | undefined {
  if (!section) return undefined
  const kept: Record<string, unknown> = {}
  for (const row of BROWSER_SHARED_RUNTIME_PATHS) {
    if (!row.startsWith('http.')) continue
    const leaf = row.slice('http.'.length)
    if (leaf.includes('.')) continue
    const value = (section as Record<string, unknown>)[leaf]
    if (value !== undefined) kept[leaf] = value
  }
  return Object.keys(kept).length > 0 ? kept as Partial<T> : undefined
}
