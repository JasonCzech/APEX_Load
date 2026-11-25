import { SortIndicator as SortIcon } from './SortIndicator'
import { SortState } from './accessTypes'

export function SortHeader<T extends string>({
  label,
  field,
  sort,
  onSort,
  numeric = false,
  helpTopic,
  className = '',
}: {
  label: string
  field: T
  sort: SortState<T>
  onSort: (field: T) => void
  numeric?: boolean
  helpTopic?: string
  className?: string
}) {
  const active = sort.field === field
  return (
    <th
      scope="col"
      className={`sortable ${numeric ? 'num' : ''} ${className}`.trim()}
      aria-sort={active ? (sort.direction === 'asc' ? 'ascending' : 'descending') : undefined}
      data-help-topic={helpTopic || undefined}
    >
      <button type="button" onClick={() => onSort(field)}>
        {label}
        <SortIcon active={active} direction={sort.direction} />
      </button>
    </th>
  )
}
