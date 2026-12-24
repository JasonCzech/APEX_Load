import type { ReactNode } from 'react'

export default function RcaBadge({ tone, children }: { tone: string; children: ReactNode }) {
  return <span className={`rca-badge rca-badge-${tone}`}>{children}</span>
}
