// @vitest-environment jsdom

import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import {
  ParameterDataCellDraftProvider,
  ParameterDataEditor,
  type ParameterDataCellDraftChange,
  type ParameterDataEditorProps,
} from './ScriptEditorParameterDataSources'
import type { DataGridPaste } from './ux/DataRowGrid'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

let container: HTMLDivElement
let root: Root

beforeEach(() => {
  container = document.createElement('div')
  document.body.appendChild(container)
  root = createRoot(container)
})

afterEach(() => {
  act(() => root.unmount())
  container.remove()
})

function setInputValue(input: HTMLInputElement | HTMLTextAreaElement, value: string) {
  const proto = input instanceof HTMLTextAreaElement ? HTMLTextAreaElement.prototype : HTMLInputElement.prototype
  const setter = Object.getOwnPropertyDescriptor(proto, 'value')?.set
  setter?.call(input, value)
  input.dispatchEvent(new Event('input', { bubbles: true }))
}

function pasteClipboard(target: HTMLElement, text: string) {
  const event = new Event('paste', { bubbles: true, cancelable: true }) as Event & {
    clipboardData: { getData: (type: string) => string }
  }
  event.clipboardData = {
    getData: type => (type === 'text/plain' || type === 'text' ? text : ''),
  }
  target.dispatchEvent(event)
}

function editorProps(overrides: Partial<ParameterDataEditorProps> = {}): ParameterDataEditorProps {
  return {
    dataEditorMode: 'grid',
    index: 0,
    onAddDataColumn: vi.fn(),
    onAddDataRow: vi.fn(),
    onApplyDedupeHeaders: vi.fn(),
    onApplyFillHeaders: vi.fn(),
    onApplyNormalizeRows: vi.fn(),
    onAutoFixDataSource: vi.fn(),
    onExportDataSourceFile: vi.fn(),
    onImportDataSourceFile: vi.fn(),
    onRedoDataSource: vi.fn(),
    onRemoveDataColumn: vi.fn(),
    onRemoveDataRow: vi.fn(),
    onToggleDataEditorMode: vi.fn(),
    onUndoDataSource: vi.fn(),
    onUpdateDataCell: vi.fn(() => true),
    onUpdateDataColumnName: vi.fn(() => true),
    onUpdateDataSource: vi.fn(),
    parsed: { columns: ['name'], rows: [] },
    source: { name: 'users', type: 'csv', strategy: 'sequential', first_row_header: true, inline_data: '' },
    summary: { rows: 0, columns: 1 },
    warnings: [],
    ...overrides,
  }
}

describe('ParameterDataEditor', () => {
  it('shows the empty state when the dataset has no rows', () => {
    act(() => root.render(<ParameterDataEditor {...editorProps({ parsed: { columns: ['name'], rows: [] } })} />))
    expect(container.querySelector('.parameter-grid-wrap')?.getAttribute('data-table-pagination')).toBe('off')
    expect(container.querySelector('.data-grid-empty-cell .ux-empty-title')?.textContent).toBe('No rows yet.')
  })

  it('shows the no-match state with a way to clear the search', () => {
    act(() => root.render(<ParameterDataEditor {...editorProps({ parsed: { columns: ['name'], rows: [['alice']] } })} />))
    const search = container.querySelector('input[aria-label="Search rows for users"]') as HTMLInputElement
    act(() => {
      setInputValue(search, 'zzz')
    })
    expect(container.querySelector('.data-grid-no-match')?.textContent).toContain('No rows match the search.')
    const clearButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.trim() === 'Clear search') as HTMLButtonElement
    act(() => {
      clearButton.click()
    })
    expect(container.querySelector<HTMLInputElement>('input[aria-label="Row 1, name for users"]')?.value).toBe('alice')
  })

  it('highlights mapped columns and forwards cell edits, header renames, and row/column removals', async () => {
    const props = editorProps({
      highlightedColumnIndexes: [0],
      parsed: { columns: ['username', 'role'], rows: [['alice', 'admin']] },
      summary: { rows: 1, columns: 2 },
    })
    act(() => root.render(<ParameterDataEditor {...props} />))

    expect(container.querySelectorAll('th.data-grid-highlight')).toHaveLength(1)

    const headerInput = container.querySelector('input[aria-label="Column 1 name for users"]') as HTMLInputElement
    await act(async () => {
      headerInput.focus()
      setInputValue(headerInput, 'user_id')
      headerInput.blur()
    })
    expect(props.onUpdateDataColumnName).toHaveBeenCalledWith(0, 0, 'user_id')

    const cellInput = container.querySelector('input[aria-label="Row 1, role for users"]') as HTMLInputElement
    await act(async () => {
      cellInput.focus()
      setInputValue(cellInput, 'operator')
      cellInput.blur()
    })
    expect(props.onUpdateDataCell).toHaveBeenCalledWith(0, 0, 1, 'operator')

    const removeRow = container.querySelector('button[aria-label="Remove row 1"]') as HTMLButtonElement
    const removeColumn = container.querySelector('button[aria-label="Remove column role"]') as HTMLButtonElement
    act(() => {
      removeRow.click()
      removeColumn.click()
    })
    expect(props.onRemoveDataRow).toHaveBeenCalledWith(0, 0)
    expect(props.onRemoveDataColumn).toHaveBeenCalledWith(0, 1)
  })

  it('parses multi-cell comma and tab pastes and uses + Row without a duplicate new-row line', async () => {
    const onPasteDataCells = vi.fn<(idx: number, paste: DataGridPaste) => boolean>(() => true)
    const onAddDataRow = vi.fn()
    act(() => root.render(
      <ParameterDataEditor
        {...editorProps({
          parsed: { columns: ['username', 'role'], rows: [['alice', 'admin']] },
          summary: { rows: 1, columns: 2 },
          onAddDataRow,
          onPasteDataCells,
        })}
      />,
    ))

    expect(container.querySelector('.data-grid-new-row')).toBeNull()

    const firstCell = container.querySelector('input[aria-label="Row 1, username for users"]') as HTMLInputElement
    await act(async () => {
      pasteClipboard(firstCell, 'anna,editor\nben,viewer')
    })

    expect(onPasteDataCells).toHaveBeenCalledTimes(1)
    expect(onPasteDataCells).toHaveBeenNthCalledWith(1, 0, {
      changes: [
        { row: { id: '0', values: { '0': 'alice', '1': 'admin' } }, rowIndex: 0, column: '0', columnIndex: 0, value: 'anna' },
        { row: { id: '0', values: { '0': 'alice', '1': 'admin' } }, rowIndex: 0, column: '1', columnIndex: 1, value: 'editor' },
      ],
      added: [{ '0': 'ben', '1': 'viewer' }],
    })

    const addRowButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.trim() === '+ Row') as HTMLButtonElement
    act(() => {
      addRowButton.click()
    })
    expect(onAddDataRow).toHaveBeenCalledWith(0)
  })

  it('publishes unblurred cell drafts through ParameterDataCellDraftProvider and clears on Escape', () => {
    const drafts: ParameterDataCellDraftChange[] = []
    act(() => root.render(
      <ParameterDataCellDraftProvider onDraftChange={change => drafts.push(change)}>
        <ParameterDataEditor
          {...editorProps({
            parsed: { columns: ['username'], rows: [['alice']] },
            summary: { rows: 1, columns: 1 },
          })}
        />
      </ParameterDataCellDraftProvider>,
    ))

    const cell = container.querySelector('input[aria-label="Row 1, username for users"]') as HTMLInputElement
    act(() => {
      cell.focus()
      setInputValue(cell, 'pending-draft')
    })
    expect(drafts[drafts.length - 1]).toEqual({
      sourceIndex: 0,
      rowIndex: 0,
      columnIndex: 0,
      value: 'pending-draft',
    })

    act(() => {
      cell.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
    })
    expect(drafts[drafts.length - 1]).toEqual({
      sourceIndex: 0,
      rowIndex: 0,
      columnIndex: 0,
      value: null,
    })
  })

  it('virtualizes large datasets and scrolls to the requested row with Go to row', async () => {
    const offsetWidthDesc = Object.getOwnPropertyDescriptor(HTMLElement.prototype, 'offsetWidth')
    const offsetHeightDesc = Object.getOwnPropertyDescriptor(HTMLElement.prototype, 'offsetHeight')
    const clientHeightDesc = Object.getOwnPropertyDescriptor(HTMLElement.prototype, 'clientHeight')
    const scrollHeightDesc = Object.getOwnPropertyDescriptor(HTMLElement.prototype, 'scrollHeight')
    const scrollToDesc = Object.getOwnPropertyDescriptor(HTMLElement.prototype, 'scrollTo')
    Object.defineProperty(HTMLElement.prototype, 'offsetWidth', { value: 800, configurable: true })
    Object.defineProperty(HTMLElement.prototype, 'offsetHeight', { value: 440, configurable: true })
    Object.defineProperty(HTMLElement.prototype, 'clientHeight', { value: 440, configurable: true })
    Object.defineProperty(HTMLElement.prototype, 'scrollHeight', { value: 80 * 34, configurable: true })
    Object.defineProperty(HTMLElement.prototype, 'scrollTo', {
      value(this: HTMLElement, options?: ScrollToOptions | number, y?: number) {
        this.scrollTop = typeof options === 'number' ? (y ?? 0) : (options?.top ?? 0)
        this.dispatchEvent(new Event('scroll'))
      },
      configurable: true,
    })
    try {
      const rows = Array.from({ length: 80 }, (_, idx) => [`user-${idx + 1}`])
      act(() => root.render(
        <ParameterDataEditor
          {...editorProps({
            parsed: { columns: ['username'], rows },
            summary: { rows: 80, columns: 1 },
          })}
        />,
      ))

      expect(container.querySelector('table.data-grid-table')?.getAttribute('data-table-pagination')).toBe('off')
      expect(container.querySelector('input[aria-label="Row 75, username for users"]')).toBeNull()

      const jumpInput = container.querySelector('input[aria-label="Go to row for users"]') as HTMLInputElement
      const goButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.trim() === 'Go') as HTMLButtonElement
      act(() => {
        setInputValue(jumpInput, '75')
      })
      await act(async () => {
        goButton.click()
      })

      const targetCell = container.querySelector('input[aria-label="Row 75, username for users"]') as HTMLInputElement | null
      expect(targetCell?.value).toBe('user-75')
    } finally {
      const restore = (prop: string, desc: PropertyDescriptor | undefined) => {
        if (desc) Object.defineProperty(HTMLElement.prototype, prop, desc)
        else delete (HTMLElement.prototype as unknown as Record<string, unknown>)[prop]
      }
      restore('offsetWidth', offsetWidthDesc)
      restore('offsetHeight', offsetHeightDesc)
      restore('clientHeight', clientHeightDesc)
      restore('scrollHeight', scrollHeightDesc)
      restore('scrollTo', scrollToDesc)
    }
  })

  it('masks sensitive columns until revealed and blocks raw editing while masked', () => {
    const props = editorProps({
      parsed: { columns: ['username', 'password'], rows: [['alice', 'secret']] },
      summary: { rows: 1, columns: 2 },
      source: { name: 'users', type: 'csv', strategy: 'sequential', first_row_header: true, inline_data: 'username,password\nalice,secret' },
    })
    act(() => root.render(<ParameterDataEditor {...props} />))

    const userInput = container.querySelector('input[aria-label="Row 1, username for users"]') as HTMLInputElement
    const passInput = container.querySelector('input[aria-label="Row 1, password for users"]') as HTMLInputElement
    expect(userInput.type).toBe('text')
    expect(passInput.type).toBe('password')

    const reveal = container.querySelector('input[aria-label="Reveal sensitive columns"]') as HTMLInputElement
    act(() => {
      reveal.click()
    })
    expect((container.querySelector('input[aria-label="Row 1, password for users"]') as HTMLInputElement).type).toBe('text')

    act(() => {
      root.render(<ParameterDataEditor {...props} dataEditorMode="raw" />)
    })
    expect(container.querySelector('textarea[aria-label="Raw data for users"]')).not.toBeNull()

    act(() => {
      reveal.click()
    })
    expect(container.textContent).toContain('Reveal sensitive columns to edit the raw source.')
    expect(container.querySelector('textarea[aria-label="Raw data for users"]')).toBeNull()
  })

  it('keeps controlled raw drafts until applied or explicitly discarded', () => {
    const onRawDraftChange = vi.fn()
    const onUpdateDataSource = vi.fn()
    const baseSource = { name: 'users', type: 'csv' as const, strategy: 'sequential' as const, first_row_header: true, inline_data: 'username\nalice' }
    const baseProps = editorProps({
      dataEditorMode: 'raw',
      parsed: { columns: ['username'], rows: [['alice']] },
      summary: { rows: 1, columns: 1 },
      source: baseSource,
      rawDraft: null,
      onRawDraftChange,
      onUpdateDataSource,
    })
    act(() => root.render(<ParameterDataEditor {...baseProps} />))

    expect(container.textContent).toContain('Unreviewed edits stay available across dataset switches until this workspace closes.')
    const textarea = container.querySelector('textarea[aria-label="Raw data for users"]') as HTMLTextAreaElement
    act(() => {
      setInputValue(textarea, 'username\nalice\nbob')
    })
    expect(onRawDraftChange).toHaveBeenCalledWith({
      base: 'username\nalice',
      value: 'username\nalice\nbob',
      sourceBase: 'username\nalice',
    })

    act(() => root.render(
      <ParameterDataEditor
        {...baseProps}
        rawDraft={{ base: 'username\nalice', value: 'username\nalice\nbob' }}
      />,
    ))
    onRawDraftChange.mockClear()

    const review = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.trim() === 'Review raw changes') as HTMLButtonElement
    act(() => {
      review.click()
    })
    expect(onUpdateDataSource).toHaveBeenCalledWith(0, 'inline_data', 'username\nalice\nbob', true)
    expect(onRawDraftChange).not.toHaveBeenCalled()

    const discard = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.trim() === 'Discard raw changes') as HTMLButtonElement
    act(() => {
      discard.click()
    })
    expect(onRawDraftChange).toHaveBeenLastCalledWith(null)
  })

  it('shows a block-paste hint when editable and keeps single-column comma text intact on non-comma datasets', async () => {
    const onPasteDataCells = vi.fn().mockResolvedValue(true)
    const datProps = editorProps({
      parsed: { columns: ['name', 'city'], rows: [['alice', 'nyc'], ['bob', 'lax']] },
      summary: { rows: 2, columns: 2 },
      source: { name: 'users', type: 'dat', delimiter: 'tab', strategy: 'sequential', first_row_header: true, inline_data: 'name\tcity\nalice\tnyc\nbob\tlax' },
      onPasteDataCells,
    })
    act(() => root.render(<ParameterDataEditor {...datProps} />))
    expect(container.textContent).toContain('Paste a spreadsheet block into any cell to fill right and down.')

    const firstCell = container.querySelector('input[aria-label="Row 1, name for users"]') as HTMLInputElement
    await act(async () => {
      pasteClipboard(firstCell, 'Smith, John\n\nDoe, Jane')
    })
    expect(onPasteDataCells).toHaveBeenCalledWith(0, {
      changes: [
        { row: expect.objectContaining({ id: '0' }), rowIndex: 0, column: '0', columnIndex: 0, value: 'Smith, John' },
        { row: expect.objectContaining({ id: '1' }), rowIndex: 1, column: '0', columnIndex: 0, value: '' },
      ],
      added: [{ '0': 'Doe, Jane' }],
    })
  })

  it('shows a dataset without edit controls when read-only', () => {
    const props = editorProps({
      readOnly: true,
      parsed: { columns: ['username'], rows: [['alice']] },
      summary: { rows: 1, columns: 1 },
      source: { name: 'users', type: 'csv', strategy: 'sequential', first_row_header: true, inline_data: 'username\nalice' },
      warnings: ['Row 1 matches header width warning'],
    })

    act(() => root.render(<ParameterDataEditor {...props} />))
    expect(container.textContent).not.toContain('Paste a spreadsheet block into any cell to fill right and down.')
    expect(container.querySelector('tbody input.data-grid-input')).toBeNull()
    expect(container.querySelector('tbody')?.textContent).toContain('alice')
    expect(Array.from(container.querySelectorAll('button')).map(b => b.textContent?.trim())).not.toContain('+ Row')
    expect(container.querySelector('button[aria-label="Remove row 1"]')).toBeNull()
    expect(container.querySelector('thead input')).toBeNull()
    expect(container.querySelector('input[type="search"]')).not.toBeNull()
    expect(container.querySelector('.parameter-validation-actions')).toBeNull()

    act(() => root.render(<ParameterDataEditor {...props} dataEditorMode="raw" />))
    const textarea = container.querySelector<HTMLTextAreaElement>('textarea[aria-label="Raw data for users"]')
    expect(textarea?.readOnly).toBe(true)
    expect(container.textContent).toContain('Raw view of the dataset. Editing is off while debugging.')
    expect(Array.from(container.querySelectorAll('button')).map(b => b.textContent?.trim())).not.toContain('Review raw changes')
  })
})
