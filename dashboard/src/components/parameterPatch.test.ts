import { describe, expect, it } from 'vitest'

import { FALLBACK_DSL_PARAMETER_CATALOG } from './dslParameterCatalogFallback'
import { NON_OVERRIDABLE_FIELDS, hasParameterPatch } from './parameterPatch'
import type { ParameterPatch } from '../types/inputs'

describe('parameter patch', () => {
  it('treats exactly the catalog fields marked not overridable as non-overridable', () => {
    const catalogFields = FALLBACK_DSL_PARAMETER_CATALOG.fields.filter(field => !field.overridable).map(field => field.name).sort()
    expect([...NON_OVERRIDABLE_FIELDS].sort()).toEqual(catalogFields)
  })

  it('counts a patch only when it sets an overridable field', () => {
    const patch = (fields: Record<string, unknown>) => fields as ParameterPatch
    expect(hasParameterPatch(undefined)).toBe(false)
    expect(hasParameterPatch({})).toBe(false)
    expect(hasParameterPatch(patch({ update: undefined, value: null }))).toBe(false)
    expect(hasParameterPatch(patch({ name: 'renamed', type: 'list' }))).toBe(false)
    expect(hasParameterPatch(patch({ update: 'each_iteration' }))).toBe(true)
  })
})
