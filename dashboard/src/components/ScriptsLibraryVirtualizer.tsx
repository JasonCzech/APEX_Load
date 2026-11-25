import { type ReactNode } from 'react'
import { useVirtualizer, type VirtualItem } from '@tanstack/react-virtual'

export interface ScriptsLibraryVirtualState {
  virtualRows: VirtualItem[]
  paddingTop: number
  paddingBottom: number
}

export default function ScriptsLibraryVirtualizer({
  count,
  getScrollElement,
  getItemKey,
  children,
}: {
  count: number
  getScrollElement: () => HTMLDivElement | null
  getItemKey: (index: number) => string | number
  children: (state: ScriptsLibraryVirtualState) => ReactNode
}) {
  const rowVirtualizer = useVirtualizer({
    count,
    getScrollElement,
    estimateSize: () => 38,
    overscan: 12,
    getItemKey,
  })
  const virtualRows = rowVirtualizer.getVirtualItems()
  const paddingTop = virtualRows[0]?.start ?? 0
  const paddingBottom = virtualRows.length > 0
    ? Math.max(0, rowVirtualizer.getTotalSize() - virtualRows[virtualRows.length - 1].end)
    : 0
  return <>{children({ virtualRows, paddingTop, paddingBottom })}</>
}
