import type { ReactNode } from 'react'
import type { CanonicalRuntimeGroupId } from './canonicalRuntimeTaxonomy'
import { useCanonicalGroupFilter } from './canonicalGroupFilter'

export interface CanonicalSubGroupProps {
  group: CanonicalRuntimeGroupId
  /** The group's heading, shown only when every sub-group is on screen (inside a group it would repeat the group name). */
  heading?: string
  className?: string
  testId?: string
  children: ReactNode
}

/** One canonical group's part of a shared panel; hidden while another group is shown. */
export function CanonicalSubGroup({ group, heading, className = 'settings-sub-group', testId, children }: CanonicalSubGroupProps) {
  const shown = useCanonicalGroupFilter()
  if (shown !== null && shown !== group) return null
  return (
    <div className={className} data-canonical-group={group} data-testid={testId}>
      {shown === null && heading && <h5>{heading}</h5>}
      {children}
    </div>
  )
}

export default CanonicalSubGroup
