import { describe, expect, it } from 'vitest'

/** The z-index a rule sets, from a CSS file. */
function zIndex(css: string, selector: string): number {
  const escaped = selector.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')
  const match = css.match(new RegExp(`(?:^|[}\\s,])${escaped}\\s*\\{[^}]*?z-index:\\s*(\\d+)`))
  if (!match) throw new Error(`no z-index for ${selector}`)
  return Number(match[1])
}

describe('waterfall tooltip layer', () => {
  it('paints above the overlays a waterfall is mounted in', async () => {
    // @ts-expect-error node:fs is available in the Vitest runtime.
    const { readFileSync } = await import('node:fs')
    const read = (path: string) => readFileSync(new URL(path, import.meta.url), 'utf8') as string
    const tooltip = zIndex(read('./Waterfall.css'), '.wf-tooltip')
    // The baseline comparison drawer and run report drawers portal into .ux-dialog-layer inside body like the tooltip does.
    const uxCss = read('../ux/ux.css')
    const dialogLayerMatch = uxCss.match(/--ux-dialog-layer:\s*(\d+)/)
    if (!dialogLayerMatch) throw new Error('no --ux-dialog-layer z-index token in ux.css')
    expect(tooltip).toBeGreaterThan(Number(dialogLayerMatch[1]))
    // Legacy modal overlays.
    expect(tooltip).toBeGreaterThan(zIndex(read('../Modal.css'), '.modal-overlay'))
  })
})
