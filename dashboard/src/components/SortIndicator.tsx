export type SortDirection = 'asc' | 'desc'

interface SortIndicatorProps {
  active: boolean
  direction?: SortDirection
}

// SortIndicator renders the ↑/↓/↕ glyph shown in sortable table headers.
// It consolidates the copies that were previously duplicated across table
// components (TestHub, ScriptsLibraryTable, AccessPage, ResultsPage, …).
export function SortIndicator({ active, direction }: SortIndicatorProps) {
  const glyph = active ? (direction === 'asc' ? '↑' : '↓') : '↕'
  return (
    <span className={active ? 'sort-icon active' : 'sort-icon'} aria-hidden="true">
      {glyph}
    </span>
  )
}

export default SortIndicator
