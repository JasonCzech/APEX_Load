import { describe, expect, it } from 'vitest'
import type { ScriptDataSource, ScriptDefinition } from '../types/scripts'
import { validateDatasetReplacement } from './parameterIntegrity'
import {
  applyInlineDataCellEdits,
  dataSourceColumns,
  detectInlineDataDelimiter,
  hasHeaderRow,
  parseDatasetPaste,
  parseInlineData,
  parseInlineRecords,
  resolveInlineDataDelimiter,
  stringifyInlineData,
  stringifyInlineRecords,
  summarizeInlineData,
  withInlineDataRows,
  trimGoSpace,
  validateInlineData,
} from './inlineDataCodec'

describe('inlineDataCodec', () => {
  const vectors: Array<{
    name: string
    delimiter: string
    stored: string
    records: string[][]
    writtenBack: string
  }> = [
    {
      name: '1: simple csv',
      delimiter: ',',
      stored: 'a,b\n1,2',
      records: [['a', 'b'], ['1', '2']],
      writtenBack: 'a,b\n1,2',
    },
    {
      name: '2: quoted comma and escaped quotes',
      delimiter: ',',
      stored: 'name,note\n"Smith, John","said ""hi"""',
      records: [['name', 'note'], ['Smith, John', 'said "hi"']],
      writtenBack: 'name,note\n"Smith, John","said ""hi"""',
    },
    {
      name: '3: embedded newline inside quoted cell',
      delimiter: ',',
      stored: 'id,text\n1,"line1\nline2"',
      records: [['id', 'text'], ['1', 'line1\nline2']],
      writtenBack: 'id,text\n1,"line1\nline2"',
    },
    {
      name: '4: keeps leading and trailing spaces in unquoted cells',
      delimiter: ',',
      stored: 'a,b\n x , y ',
      records: [['a', 'b'], [' x ', ' y ']],
      writtenBack: 'a,b\n x , y ',
    },
    {
      name: '5: empty middle header cell stays in place',
      delimiter: ',',
      stored: 'id,,name\n1,2,3',
      records: [['id', '', 'name'], ['1', '2', '3']],
      writtenBack: 'id,,name\n1,2,3',
    },
    {
      name: '6: drops leading space before quoted cell',
      delimiter: ',',
      stored: 'a, "b,c"',
      records: [['a', 'b,c']],
      writtenBack: 'a,"b,c"',
    },
    {
      name: '7: lazy bare quote in unquoted field',
      delimiter: ',',
      stored: '5" pipe,x',
      records: [['5" pipe', 'x']],
      writtenBack: '"5"" pipe",x',
    },
    {
      name: '8: lazy bare quotes inside quoted field',
      delimiter: ',',
      stored: '"a "b" c",x',
      records: [['a "b" c', 'x']],
      writtenBack: '"a ""b"" c",x',
    },
    {
      name: '9: unterminated quote runs to end',
      delimiter: ',',
      stored: 'a,"b\nc',
      records: [['a', 'b\nc']],
      writtenBack: 'a,"b\nc"',
    },
    {
      name: '10: skips empty lines',
      delimiter: ',',
      stored: 'a\n\n\nb',
      records: [['a'], ['b']],
      writtenBack: 'a\nb',
    },
    {
      name: '11: single empty cell written as quoted empty string',
      delimiter: ',',
      stored: 'a\n""\nb',
      records: [['a'], [''], ['b']],
      writtenBack: 'a\n""\nb',
    },
    {
      name: '12: normalizes CRLF and trailing newline',
      delimiter: ',',
      stored: 'a,b\r\n1,2\r\n',
      records: [['a', 'b'], ['1', '2']],
      writtenBack: 'a,b\n1,2',
    },
    {
      name: '13: tab-delimited keeps empty cell and writes quoted empty string',
      delimiter: '\t',
      stored: 'a\t\tc',
      records: [['a', '', 'c']],
      writtenBack: 'a\t""\tc',
    },
    {
      name: '14: trailing empty cell',
      delimiter: ',',
      stored: 'a,',
      records: [['a', '']],
      writtenBack: 'a,',
    },
    {
      name: '15: whitespace-only line stays a single-cell record',
      delimiter: ',',
      stored: 'a,b\n  \n1,2',
      records: [['a', 'b'], ['  '], ['1', '2']],
      writtenBack: 'a,b\n  \n1,2',
    },
    {
      name: '16: custom semicolon delimiter',
      delimiter: ';',
      stored: 'a;b,c',
      records: [['a', 'b,c']],
      writtenBack: 'a;b,c',
    },
    {
      name: '17: tab delimiter quotes commas to keep auto sniff stable',
      delimiter: '\t',
      stored: 'name\n"Smith, John"',
      records: [['name'], ['Smith, John']],
      writtenBack: 'name\n"Smith, John"',
    },
  ]

  it.each(vectors)('round-trips inline data vectors: $name', ({ delimiter, stored, records, writtenBack }) => {
    expect(parseInlineRecords(stored, delimiter)).toEqual(records)
    const serialized = stringifyInlineRecords(records, delimiter)
    expect(serialized).toEqual(writtenBack)
    expect(parseInlineRecords(serialized, delimiter)).toEqual(records)
  })

  it('stops after the record limit', () => {
    expect(parseInlineRecords('a\nb\nc', ',', 1)).toEqual([['a']])
  })

  it('hasHeaderRow is true only for an explicit true', () => {
    expect(hasHeaderRow({} as never)).toBe(false)
    expect(hasHeaderRow({ first_row_header: false })).toBe(false)
    expect(hasHeaderRow({ first_row_header: true })).toBe(true)
    expect(hasHeaderRow(null)).toBe(false)
  })

  it('trimGoSpace keeps a byte-order mark', () => {
    expect(trimGoSpace(' \uFEFFid\t')).toBe('\uFEFFid')
  })

  it.each([
    { delimiter: ',', type: 'csv', first_row_header: true, columns: undefined, inline_data: 'a\tb', want: ',' },
    { delimiter: '', type: 'csv', first_row_header: false, columns: [], inline_data: 'a\tb', want: ',' },
    { delimiter: '', type: 'dat', first_row_header: false, columns: [], inline_data: 'a,b', want: '\t' },
    { delimiter: '', type: 'csv', first_row_header: true, columns: undefined, inline_data: 'a\tb', want: '\t' },
    { delimiter: '', type: 'dat', first_row_header: false, columns: ['x', 'y'], inline_data: 'a,b', want: ',' },
    { delimiter: 'auto', type: 'dat', first_row_header: false, columns: undefined, inline_data: 'ab', want: '\t' },
    { delimiter: 'TAB', type: 'csv', first_row_header: false, columns: undefined, inline_data: 'a,b', want: '\t' },
    { delimiter: '\\t', type: 'csv', first_row_header: false, columns: undefined, inline_data: 'a,b', want: '\t' },
    { delimiter: 'Comma', type: 'dat', first_row_header: false, columns: undefined, inline_data: 'a\tb', want: ',' },
    { delimiter: ';', type: 'csv', first_row_header: false, columns: undefined, inline_data: 'a;b', want: ';' },
  ])('resolves delimiters like dsl.ResolveDataSourceDelimiter ($delimiter / $type / $first_row_header)', ({ delimiter, type, first_row_header, columns, inline_data, want }) => {
    expect(resolveInlineDataDelimiter({
      name: 's',
      type,
      strategy: 'sequential',
      delimiter,
      first_row_header,
      columns,
      inline_data,
    })).toBe(want)
  })

  it('scores only the first 20 lines', () => {
    const raw = `${Array.from({ length: 20 }, () => 'x').join('\n')}\na\tb`
    expect(detectInlineDataDelimiter(raw)).toBeNull()
  })

  it('parseInlineData and stringifyInlineData round-trip a headered source', () => {
    const source = {
      name: 'u',
      type: 'csv',
      strategy: 'sequential',
      delimiter: 'comma',
      first_row_header: true,
      inline_data: 'name,note\n"Smith, John","a ""b"""\n x ,"l1\nl2"',
    }
    const parsed = parseInlineData(source)
    expect(parsed.columns).toEqual(['name', 'note'])
    expect(parsed.rows).toEqual([['Smith, John', 'a "b"'], [' x ', 'l1\nl2']])
    expect(stringifyInlineData(source, parsed.columns, parsed.rows)).toBe(source.inline_data)
  })

  it('keeps an empty header cell in place and warns', () => {
    const source = {
      name: 'u',
      type: 'csv',
      strategy: 'sequential',
      delimiter: 'comma',
      first_row_header: true,
      inline_data: 'id,,name\n1,2,3',
    }
    const parsed = parseInlineData(source)
    expect(parsed.columns).toEqual(['id', '', 'name'])
    expect(parsed.rows).toEqual([['1', '2', '3']])
    expect(validateInlineData(source)).toContain('Header row has 1 empty column name.')
  })

  it('counts records, not physical lines', () => {
    const source = {
      name: 'u',
      type: 'csv',
      strategy: 'sequential',
      delimiter: 'comma',
      first_row_header: true,
      inline_data: 'a,b\n1,"x\ny"',
    }
    expect(summarizeInlineData(source)).toEqual({ rows: 1, columns: 2 })
    expect(validateInlineData(source)).toEqual([])
  })

  it('summarizes a jsonl source by lines', () => {
    expect(summarizeInlineData({
      name: 'events',
      type: 'jsonl',
      strategy: 'sequential',
      first_row_header: false,
      fields: { a: 'a' },
      inline_data: '{"a":1}\n\n{"a":2}\n',
    })).toEqual({ rows: 2, columns: 1 })
  })

  it('warns when an explicit comma hides tab-separated data', () => {
    const source = {
      name: 'u',
      type: 'csv',
      strategy: 'sequential',
      delimiter: ',',
      first_row_header: true,
      inline_data: 'a\tb\n1\t2',
    }
    expect(validateInlineData(source)).toContain(
      'Delimiter is set to comma but the data looks tab-separated, so the engine reads one column. Set Delimiter to Tab or Auto.',
    )
  })

  it('dataSourceColumns follows the engine’s column rule', () => {
    expect(dataSourceColumns({
      name: 's',
      type: 'csv',
      strategy: 'sequential',
      delimiter: 'comma',
      first_row_header: true,
      columns: [],
      inline_data: ' id , "a,b"\n1,2',
    })).toEqual(['id', 'a,b'])

    expect(dataSourceColumns({
      name: 's',
      type: 'csv',
      strategy: 'sequential',
      delimiter: 'comma',
      first_row_header: false,
      columns: [' x ', 'y'],
      inline_data: '1,2',
    })).toEqual(['x', 'y'])

    expect(dataSourceColumns({
      name: 's',
      type: 'csv',
      strategy: 'sequential',
      delimiter: 'comma',
      first_row_header: false,
      columns: [],
      inline_data: '1,2,3',
    })).toEqual(['col_1', 'col_2', 'col_3'])

    expect(dataSourceColumns({
      name: 's',
      type: 'csv',
      strategy: 'sequential',
      delimiter: 'comma',
      first_row_header: true,
      columns: ['u'],
      inline_data: '',
    })).toEqual(['u'])

    expect(dataSourceColumns({
      name: 's',
      type: 'jsonl',
      strategy: 'sequential',
      first_row_header: false,
      fields: { b: '$.b', a: 'a' },
    })).toEqual(['a', 'b'])

    expect(dataSourceColumns({
      name: 's',
      type: 'file',
      strategy: 'sequential',
      first_row_header: false,
      columns: ['ignored'],
    })).toEqual([])

    expect(dataSourceColumns({
      name: 's',
      type: 'csv',
      strategy: 'sequential',
      columns: [],
      inline_data: 'a,b\n1,2',
    } as never)).toEqual(['col_1', 'col_2'])
  })

  it('matches Go TrimLeadingSpace and empty-cell quoting across comma and tab delimiters', () => {
    expect(parseInlineRecords('a\t "b"', '\t')).toEqual([['a', ' "b"']])
    expect(parseInlineRecords('a\t""\tc', '\t')).toEqual([['a', '', 'c']])
    expect(stringifyInlineRecords([[''], ['a', '', 'c']], ',')).toBe('""\na,,c')
    expect(stringifyInlineRecords([[''], ['a', '', 'c']], '\t')).toBe('""\na\t""\tc')
  })

  it('keeps single-column auto-delimited cells intact when edited to include a comma', () => {
    const source = {
      name: 's',
      type: 'dat',
      strategy: 'sequential',
      delimiter: 'auto',
      first_row_header: true,
      inline_data: 'name\nalice',
    } as const
    const initial = parseInlineData(source)
    expect(initial).toEqual({ columns: ['name'], rows: [['alice']] })
    const rewritten = stringifyInlineData(source, initial.columns, [['Smith, John']])
    expect(rewritten).toBe('name\n"Smith, John"')
    expect(parseInlineData({ ...source, inline_data: rewritten })).toEqual({
      columns: ['name'],
      rows: [['Smith, John']],
    })
  })

  it('parseDatasetPaste preserves single-column comma text for non-comma datasets, blank lines, and unclosed quotes', () => {
    expect(parseDatasetPaste('Smith, John\nDoe, Jane', '\t')).toEqual([['Smith, John'], ['Doe, Jane']])
    expect(parseDatasetPaste('alice\n\nbob\n', ',')).toEqual([['alice'], [''], ['bob']])
    expect(parseDatasetPaste('"unclosed\nnext', ',')).toEqual([['"unclosed'], ['next']])
    expect(parseDatasetPaste('a,1\nb,2\n', ',')).toEqual([['a', '1'], ['b', '2']])
    expect(parseDatasetPaste('a\t1\nb\t2\n', '\t')).toEqual([['a', '1'], ['b', '2']])
  })
})

describe('grid writes keep how a dataset parses', () => {
  const editCell = (source: ScriptDataSource, row: number, column: number, value: string): ScriptDataSource => {
    const { columns, rows } = parseInlineData(source)
    const nextRows = rows.map(cells => [...cells])
    nextRows[row][column] = value
    return withInlineDataRows(source, columns, nextRows)
  }

  it.each([
    ['auto', { name: 'ds', type: 'csv', delimiter: 'auto', first_row_header: true }],
    ['unset with a header row', { name: 'ds', type: 'csv', first_row_header: true }],
  ])('pins the tab delimiter of a %s dataset when a comma-bearing value would tip the sniff', (_label, base) => {
    const source = { ...base, inline_data: 'name\taddress\nalice\tx' } as ScriptDataSource
    expect(resolveInlineDataDelimiter(source)).toBe('\t')

    const next = editCell(source, 0, 1, '1 Main St, Apt 2, Springfield, IL')
    expect(next.delimiter).toBe('tab')
    expect(parseInlineData(next)).toEqual({ columns: ['name', 'address'], rows: [['alice', '1 Main St, Apt 2, Springfield, IL']] })
  })

  it('leaves the delimiter alone when the written text reads the same way', () => {
    const source = { name: 'ds', type: 'csv', delimiter: 'auto', first_row_header: true, inline_data: 'name\taddress\nalice\tx' } as ScriptDataSource
    const next = editCell(source, 0, 1, 'y')
    expect(next.delimiter).toBe('auto')
    expect(next.inline_data).toBe('name\taddress\nalice\ty')
  })

  it('applies staged cell edits through the dataset check and leaves a refused one out', () => {
    const script = {
      name: 'demo',
      version: '1',
      protocol: 'http',
      config: {},
      actions: [],
      parameters: [{ name: 'addr', type: 'file', data_source: 'users', column: 'address' }],
      data_sources: [{ name: 'users', type: 'csv', delimiter: 'auto', first_row_header: true, inline_data: 'name\taddress\nalice\tx\nbob\ty' }],
    } as unknown as ScriptDefinition
    const edits = [
      { sourceIndex: 0, rowIndex: 0, columnIndex: 1, value: 'a, b, c, d' },
      { sourceIndex: 0, rowIndex: 1, columnIndex: 0, value: 'refuse me' },
    ]

    // The real check: with the delimiter pinned, the comma-bearing edit keeps every column.
    const checked = applyInlineDataCellEdits(script, edits.slice(0, 1), validateDatasetReplacement)
    expect(checked.refused).toEqual([])
    expect(parseInlineData(checked.script.data_sources![0]).columns).toEqual(['name', 'address'])

    // A refused edit is not written; the others are.
    const result = applyInlineDataCellEdits(script, edits, (_script, _index, proposed) => {
      if (parseInlineData(proposed).rows.some(row => row.includes('refuse me'))) throw new Error('Remap these references')
    })
    expect(result.refused).toEqual([edits[1]])
    expect(parseInlineData(result.script.data_sources![0]).rows).toEqual([['alice', 'a, b, c, d'], ['bob', 'y']])

    // Nothing written at all: the same script back.
    const none = applyInlineDataCellEdits(script, edits.slice(1), () => { throw new Error('refused') })
    expect(none.script).toBe(script)
    expect(none.refused).toEqual([edits[1]])
  })
})
