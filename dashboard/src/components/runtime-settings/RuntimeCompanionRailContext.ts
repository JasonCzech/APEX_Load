import { createContext, useContext } from 'react'

/**
 * True when a runtime override surface is rendered alongside ScenarioBuilder's
 * ScenarioRightRail Contextual help tab, allowing static reference prose to
 * live in the companion rail rather than crowding form cells inline. Standalone
 * modals, drawers, and unit tests default to false and retain full inline hints.
 */
export const RuntimeCompanionRailContext = createContext(false)

export function useRuntimeCompanionRail(): boolean {
  return useContext(RuntimeCompanionRailContext)
}
