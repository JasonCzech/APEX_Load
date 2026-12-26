import { useEffect } from 'react'

import { useUnsavedWorkGuard } from '../../hooks/NavigationGuardProvider'

const mounted = new Set<string>()

// useRcaDraftGuard asks before what is typed in a form of root-cause analysis, and
// not sent, is left.
export function useRcaDraftGuard(id: string, label: string, dirty: boolean, discard: () => void) {
  const guard = `rca-draft-${id}`
  useUnsavedWorkGuard(guard, label, dirty, discard)
  useEffect(() => {
    mounted.add(guard)
    return () => { mounted.delete(guard) }
  }, [guard])
}

// rcaDraftGuards are the guards of the forms on the page. The Root cause panel keeps
// them as they are while it shows the same analysis, so opening a hypothesis or
// another time window has nothing to ask about.
export const rcaDraftGuards = (): string[] => [...mounted]
