import { describe, expect, it } from 'vitest'

const SOURCE_ROOT = new URL('../../', import.meta.url)
const RAIL_STYLESHEET = 'components/runtime-settings/CanonicalRuntimeGroupRail.css'

/** Every dashboard stylesheet under src, by path relative to src. */
async function readStylesheets(): Promise<Record<string, string>> {
  // @ts-expect-error Vitest runs in Node, while the dashboard app intentionally omits Node types.
  const { readdirSync, readFileSync } = await import('node:fs')
  const paths = (readdirSync(SOURCE_ROOT, { recursive: true }) as string[]).filter(path => path.endsWith('.css'))
  return Object.fromEntries(paths.map(path => [path.split('\\').join('/'), readFileSync(new URL(path, SOURCE_ROOT), 'utf8') as string]))
}

/** The selectors of every rule in a stylesheet (comments removed). */
function selectors(css: string): string[] {
  const stripped = css.replace(/\/\*[\s\S]*?\*\//g, '')
  return Array.from(stripped.matchAll(/([^{}]+)\{[^{}]*\}/g)).flatMap(match => match[1].split(',').map(selector => selector.trim()))
}

const ownedByRail = (selector: string) => /\.runtime-canonical-/.test(selector) || /\.repository-status-pill\.provenance-/.test(selector)

describe('Canonical runtime group rail styles', () => {
  it('are defined in the rail stylesheet the component imports', async () => {
    const stylesheets = await readStylesheets()
    expect(stylesheets[RAIL_STYLESHEET]).toBeTruthy()
    expect(selectors(stylesheets[RAIL_STYLESHEET]).filter(ownedByRail).length).toBeGreaterThan(0)
  })

  it('are defined in that one stylesheet only, so a change cannot leave a stale copy', async () => {
    const copies = Object.entries(await readStylesheets())
      .filter(([path]) => path !== RAIL_STYLESHEET)
      .flatMap(([path, css]) => selectors(css).filter(ownedByRail).map(selector => `${path}: ${selector}`))
    expect(copies).toEqual([])
  })
})
