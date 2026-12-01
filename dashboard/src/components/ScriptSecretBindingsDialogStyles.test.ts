import { describe, expect, it } from 'vitest'

async function readStylesheet(path: URL) {
  // @ts-expect-error Vitest runs in Node, while the dashboard app intentionally omits Node types.
  const { readFileSync } = await import('node:fs')
  return readFileSync(path, 'utf8') as string
}

function cssRule(css: string, selector: string) {
  const escaped = selector.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')
  const matches = Array.from(css.matchAll(new RegExp(`${escaped}\\s*\\{([^}]*)\\}`, 'g')))
  return matches.map(match => match[1]).join('\n')
}

describe('Secret bindings dialog layout', () => {
  it('keeps the shared-value checkbox compact and left aligned', async () => {
    const css = await readStylesheet(new URL('./ScriptSecretBindingsDialog.css', import.meta.url))
    const widthRule = cssRule(css, '.ux-dialog-layer .ux-modal-dialog.script-secret-bindings-dialog')
    const acknowledgement = cssRule(css, '.script-secret-impact-acknowledgement')
    const checkbox = cssRule(css, ".script-secret-impact-acknowledgement input[type='checkbox']")
    const internalReference = cssRule(css, '.script-secret-value-control .secret-binding-internal-reference')
    const internalReferenceCode = cssRule(css, '.script-secret-value-control .secret-binding-internal-reference code')

    expect(widthRule).toContain('--ux-modal-width: 980px;')

    expect(css).toContain('.script-secret-value-control > input,')
    expect(acknowledgement).toContain('justify-content: flex-start;')
    expect(acknowledgement).toContain('justify-self: start;')
    expect(acknowledgement).toContain('text-align: left;')
    expect(checkbox).toContain('flex: 0 0 auto;')
    expect(checkbox).toContain('width: auto;')
    expect(internalReference).toContain('max-width: 100%;')
    expect(internalReferenceCode).toContain('overflow-wrap: anywhere;')
  })
})
