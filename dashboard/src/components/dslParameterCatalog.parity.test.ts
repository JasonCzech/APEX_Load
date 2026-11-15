import { describe, expect, it } from 'vitest'
import { FALLBACK_DSL_PARAMETER_CATALOG } from './dslParameterCatalogFallback'

async function loadGoGolden(): Promise<unknown> {
  // @ts-expect-error Vitest runs in Node, while the dashboard app intentionally omits Node types.
  const { readFileSync } = await import('node:fs')
  return JSON.parse(readFileSync(new URL('../../../pkg/dsl/testdata/parameter_catalog.golden.json', import.meta.url), 'utf8') as string)
}

describe('FALLBACK_DSL_PARAMETER_CATALOG parity', () => {
  it('matches pkg/dsl/testdata/parameter_catalog.golden.json', async () => {
    expect(FALLBACK_DSL_PARAMETER_CATALOG).toEqual(await loadGoGolden())
  })
})
