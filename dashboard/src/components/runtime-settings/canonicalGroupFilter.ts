import { createContext, useContext } from 'react'
import type { CanonicalRuntimeGroupId } from './canonicalRuntimeTaxonomy'

/**
 * The canonical group a runtime settings body is showing. A panel shared by
 * several groups (a protocol's own section) renders only the sub-groups of
 * this group; null shows every sub-group (a mount with no group navigation).
 */
export const CanonicalGroupFilterContext = createContext<CanonicalRuntimeGroupId | null>(null)

export function useCanonicalGroupFilter(): CanonicalRuntimeGroupId | null {
  return useContext(CanonicalGroupFilterContext)
}
