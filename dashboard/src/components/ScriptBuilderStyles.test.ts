import { describe, expect, it } from 'vitest'

async function readStylesheet(): Promise<string> {
  // @ts-expect-error node:fs is available in the Vitest runtime.
  const { readFileSync } = await import('node:fs')
  return readFileSync(new URL('./Pages.css', import.meta.url), 'utf8')
}

function ruleBody(stylesheet: string, pattern: RegExp): string {
  return stylesheet.match(pattern)?.[1] || ''
}

describe('Script builder styles', () => {
  it('keeps the workflow cards solid while using theme tokens for selected state', async () => {
    const stylesheet = await readStylesheet()
    const workflowCardWrap = ruleBody(stylesheet, /\.script-workflow-card-wrap \{([\s\S]*?)\n\}/)
    const workflowIndexBadge = ruleBody(stylesheet, /\.script-workflow-card span \{([\s\S]*?)\n\}/)

    expect(workflowCardWrap).toContain('background: var(--bg-card);')
    expect(stylesheet).toContain('.script-workflow-card-wrap.active,\n.script-workflow-card-wrap:has(> .script-workflow-card.active) {\n  background: var(--accent-soft);\n}')
    expect(workflowIndexBadge).toContain('background: var(--accent-soft);')
  })

  it('defines compact responsive column widths for the import source table', async () => {
    const stylesheet = await readStylesheet()
    const importTableWrap = ruleBody(stylesheet, /\.script-create-import-table-wrap \{([\s\S]*?)\n\}/)
    const importTable = ruleBody(stylesheet, /\.script-create-import-table \{([\s\S]*?)\n\}/)

    expect(importTableWrap).toContain('container-type: inline-size;')
    expect(importTable).toContain('min-width: 640px;')
    expect(stylesheet).not.toContain('.script-create-lane.import .script-create-option')
  })
})
