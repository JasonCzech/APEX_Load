import { describe, expect, it } from 'vitest'
import {
  collectColumnFacets,
  compareGridValues,
  gridRowMatches,
  gridView,
  hasActiveGridFilters,
  isTabularText,
  newColumnError,
  orderedGridColumns,
  parseTabularPaste,
  planCellPaste,
  rowsToCSV,
  splitTabularLines,
} from './dataRowGridModel'

describe('dataRowGridModel', () => {
  it('orders columns by the stored order, then any other used column alphabetically', () => {
    const rows: Record<string, string>[] = [{ email: 'a', zip: '1', id: 'x' }, { region: 'east' }]
    expect(orderedGridColumns(['zip', 'missing', 'id', 'zip'], rows)).toEqual(['zip', 'id', 'email', 'region'])
    expect(orderedGridColumns(['zip', 'missing'], rows, true)).toEqual(['zip', 'missing', 'email', 'id', 'region'])
    expect(orderedGridColumns(undefined, [])).toEqual([])
  })

  it('explains why a column name cannot be added', () => {
    expect(newColumnError('  ', ['a'])).toBe('Enter a column name.')
    expect(newColumnError(' a ', ['a'])).toBe('There is already a column named "a".')
    expect(newColumnError('A', ['a'])).toBe('')
    expect(newColumnError('b', ['a'], 1)).toBe('This table can have at most 1 columns.')
    expect(newColumnError('customer id', [])).toContain('Use only letters, numbers, underscores and hyphens')
    expect(newColumnError('order-no_2', [])).toBe('')
  })

  it('treats only multi-cell text as a spreadsheet paste', () => {
    expect(isTabularText('C-1')).toBe(false)
    expect(isTabularText('C-1\n')).toBe(false)
    expect(isTabularText('C-1\tC-2')).toBe(true)
    expect(isTabularText('C-1\r\nC-2')).toBe(true)
  })

  it('fills columns from the pasted cell, or by a header that names them', () => {
    expect(parseTabularPaste('a1\tb1\nA2\tB2\n', ['x', 'a', 'b'], 1)).toEqual({ rows: [{ a: 'a1', b: 'b1' }, { a: 'A2', b: 'B2' }], usedHeader: false, droppedValues: 0, unknownColumns: [] })
    expect(parseTabularPaste('b\ta\r\n2\t1\r\n\r\n', ['a', 'b'])).toEqual({ rows: [{ b: '2', a: '1' }], usedHeader: true, droppedValues: 0, unknownColumns: [] })
    // A single line is data even if it matches the column names.
    expect(parseTabularPaste('a\tb', ['a', 'b'])).toEqual({ rows: [{ a: 'a', b: 'b' }], usedHeader: false, droppedValues: 0, unknownColumns: [] })
    // Values past the last column are counted, empty ones kept as empty.
    expect(parseTabularPaste('1\t\t3\t4', ['a', 'b'], 0)).toEqual({ rows: [{ a: '1', b: '' }], usedHeader: false, droppedValues: 2, unknownColumns: [] })
    // A header naming a column the table lacks is reported, not pasted as data.
    expect(parseTabularPaste('a\tphone\n1\t555', ['a', 'b', 'c'])).toEqual({ rows: [], usedHeader: true, droppedValues: 0, unknownColumns: ['phone'] })
    // One data value equal to a column name doesn't make the line a header.
    expect(parseTabularPaste('east\tstatus\tx-1\nwest\tok\tx-2', ['region', 'status', 'code'])).toMatchObject({ usedHeader: false, unknownColumns: [], rows: [{ region: 'east', status: 'status', code: 'x-1' }, { region: 'west', status: 'ok', code: 'x-2' }] })
  })

  it('writes rows as CSV with quoting where needed', () => {
    expect(rowsToCSV(['id', 'note'], [{ id: '1', note: 'a, "b"' }, { id: ' 2' }])).toBe('id,note\r\n1,"a, ""b"""\r\n" 2",\r\n')
    expect(rowsToCSV(['id'], [{ id: '1' }, { id: '' }, { id: '2' }])).toBe('id\r\n1\r\n""\r\n2\r\n')
  })

  it('builds filtered and sorted views with natural numeric ordering and blanks last', () => {
    const rows = [
      { id: '1', values: { name: 'bob', count: '10' } },
      { id: '2', values: { name: 'alice', count: '2' } },
      { id: '3', values: { name: 'carol', count: '' } },
    ]
    expect(gridRowMatches(rows[0], ['name', 'count'], 'BOB')).toBe(true)
    expect(gridRowMatches(rows[0], ['name', 'count'], 'bob', 'count')).toBe(false)
    expect(compareGridValues('2', '10')).toBeLessThan(0)
    expect(compareGridValues('', 'a')).toBeGreaterThan(0)

    expect(gridView(rows, ['name', 'count'], '', '', { column: 'count', direction: 'asc' }).map(e => e.index)).toEqual([1, 0, 2])
    expect(gridView(rows, ['name', 'count'], '', '', { column: 'count', direction: 'desc' }).map(e => e.index)).toEqual([0, 1, 2])
    expect(gridView(rows, ['name', 'count'], 'li', 'name', null).map(e => e.index)).toEqual([1])
  })

  it('plans multi-cell paste onto existing and added rows and detects column overflow', () => {
    const rows = [
      { id: '1', values: { a: 'old1', b: 'old2' } },
      { id: '2', values: { a: 'old3', b: 'old4' } },
    ]
    const overflow = planCellPaste([['x', 'y']], ['a', 'b'], rows, 0, 1)
    expect(overflow.overflow).toBe(1)
    expect(overflow.changes).toEqual([])

    const trailingEmpty = planCellPaste([['x', 'y', '', '   '], ['z', 'w', '']], ['a', 'b'], rows, 0, 0)
    expect(trailingEmpty.overflow).toBe(0)
    expect(trailingEmpty.changes).toEqual([
      { row: rows[0], rowIndex: 0, column: 'a', columnIndex: 0, value: 'x' },
      { row: rows[0], rowIndex: 0, column: 'b', columnIndex: 1, value: 'y' },
      { row: rows[1], rowIndex: 1, column: 'a', columnIndex: 0, value: 'z' },
      { row: rows[1], rowIndex: 1, column: 'b', columnIndex: 1, value: 'w' },
    ])

    const empty = planCellPaste([['']], ['a', 'b'], rows, 0, 0)
    expect(empty).toEqual({ changes: [], added: [], overflow: 0 })

    const plan = planCellPaste(splitTabularLines('n1\tn2\nn3\tn4\n'), ['a', 'b'], rows, 1, 0)
    expect(plan.overflow).toBe(0)
    expect(plan.changes).toEqual([
      { row: rows[1], rowIndex: 1, column: 'a', columnIndex: 0, value: 'n1' },
      { row: rows[1], rowIndex: 1, column: 'b', columnIndex: 1, value: 'n2' },
    ])
    expect(plan.added).toEqual([{ a: 'n3', b: 'n4' }])
  })

  it('filters across multi-select columns and computes cross-column facets', () => {
    const rows = [
      { id: '1', values: { region: 'east', tier: 'gold' } },
      { id: '2', values: { region: 'west', tier: 'gold' } },
      { id: '3', values: { region: 'east' } },
    ]
    const filters = { region: ['east'], tier: [''] }
    expect(hasActiveGridFilters('', filters)).toBe(true)
    expect(hasActiveGridFilters('', { region: [] })).toBe(false)
    expect(gridView(rows, ['region', 'tier'], '', '', null, filters).map(e => e.row.id)).toEqual(['3'])

    const facets = collectColumnFacets(rows, ['region', 'tier'], '', '', { region: ['east'] })
    // Region facet ignores region filter (cross-column); tier facet respects region=['east'].
    expect(facets.region.values).toEqual([
      { value: 'east', count: 2 },
      { value: 'west', count: 1 },
    ])
    expect(facets.tier.values).toEqual([
      { value: 'gold', count: 1 },
      { value: '', count: 1 },
    ])
  })

  it('folds whitespace-only cell values into the blank facet and matches empty filter values', () => {
    const rows = [
      { id: '1', values: { region: '   ', tier: 'gold' } },
      { id: '2', values: { region: 'east', tier: 'silver' } },
      { id: '3', values: { region: '', tier: 'bronze' } },
    ]
    const facets = collectColumnFacets(rows, ['region', 'tier'], '', '', { region: [''] })
    expect(facets.region.values).toEqual([
      { value: 'east', count: 1 },
      { value: '', count: 2 },
    ])
    const filtered = gridView(rows, ['region', 'tier'], '', '', null, { region: [''] })
    expect(filtered.map(r => r.row.id)).toEqual(['1', '3'])
  })
})
