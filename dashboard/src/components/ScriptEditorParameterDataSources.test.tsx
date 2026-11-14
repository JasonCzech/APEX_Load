// @vitest-environment jsdom

import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { ParameterDataCellInput, ParameterDataEditor } from './ScriptEditorParameterDataSources'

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

describe('ParameterDataCellInput', () => {
  it('keeps keystrokes local and commits the cell once on blur', () => {
    const onCommit = vi.fn()
    act(() => root.render(<ParameterDataCellInput ariaLabel="customer cell" value="alice" onCommit={onCommit} />))
    const input = container.querySelector('input') as HTMLInputElement
    const valueSetter = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!

    act(() => {
      input.focus()
      valueSetter.call(input, 'alice-updated')
      input.dispatchEvent(new Event('input', { bubbles: true }))
    })
    expect(input.value).toBe('alice-updated')
    expect(onCommit).not.toHaveBeenCalled()

    act(() => input.blur())
    expect(onCommit).toHaveBeenCalledTimes(1)
    expect(onCommit).toHaveBeenCalledWith('alice-updated')
  })

  it('stages the latest local draft and clears it after commit', () => {
    const onCommit = vi.fn()
    const onDraftChange = vi.fn()
    act(() => root.render(
      <ParameterDataCellInput
        ariaLabel="customer cell"
        value="alice"
        onCommit={onCommit}
        onDraftChange={onDraftChange}
      />,
    ))
    const input = container.querySelector('input') as HTMLInputElement
    const valueSetter = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!

    act(() => {
      input.focus()
      valueSetter.call(input, 'alice-updated')
      input.dispatchEvent(new Event('input', { bubbles: true }))
    })
    expect(onDraftChange).toHaveBeenLastCalledWith('alice-updated')

    act(() => input.blur())
    expect(onCommit).toHaveBeenCalledWith('alice-updated')
    expect(onDraftChange).toHaveBeenLastCalledWith(null)
  })

  it('restores the stored value without committing when Escape dismisses an edit', () => {
    const onCommit = vi.fn()
    act(() => root.render(<ParameterDataCellInput ariaLabel="customer cell" value="alice" onCommit={onCommit} />))
    const input = container.querySelector('input') as HTMLInputElement
    const valueSetter = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!

    act(() => {
      input.focus()
      valueSetter.call(input, 'discard me')
      input.dispatchEvent(new Event('input', { bubbles: true }))
    })
    act(() => input.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true })))

    expect(input.value).toBe('alice')
    expect(document.activeElement).not.toBe(input)
    expect(onCommit).not.toHaveBeenCalled()
  })

  it('commits an active edit when virtualization unmounts the cell without blur', () => {
    const onCommit = vi.fn()
    act(() => root.render(<ParameterDataCellInput ariaLabel="customer cell" value="alice" onCommit={onCommit} />))
    const input = container.querySelector('input') as HTMLInputElement
    const valueSetter = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!

    act(() => {
      input.focus()
      valueSetter.call(input, 'alice-scrolled-away')
      input.dispatchEvent(new Event('input', { bubbles: true }))
    })
    expect(onCommit).not.toHaveBeenCalled()

    act(() => root.render(<></>))
    expect(onCommit).toHaveBeenCalledTimes(1)
    expect(onCommit).toHaveBeenCalledWith('alice-scrolled-away')
  })
})

function editorProps(overrides: Partial<Parameters<typeof ParameterDataEditor>[0]> = {}): Parameters<typeof ParameterDataEditor>[0] {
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
    onUpdateDataCell: vi.fn(),
    onUpdateDataColumnName: vi.fn(),
    onUpdateDataSource: vi.fn(),
    parsed: { columns: ['name'], rows: [] },
    source: { name: 'users', type: 'csv', strategy: 'sequential', first_row_header: true, inline_data: '' },
    summary: { rows: 0, columns: 1 },
    warnings: [],
    ...overrides,
  }
}

describe('ParameterDataEditor empty states', () => {
  it('shows the empty state when the dataset has no rows', () => {
    act(() => root.render(<ParameterDataEditor {...editorProps({ parsed: { columns: ['name'], rows: [] } })} />))
    expect(container.querySelector('.parameter-grid-empty .ux-empty-title')?.textContent).toBe('No rows yet.')
  })

  it('shows the no-match state with a way to clear the search', () => {
    act(() => root.render(<ParameterDataEditor {...editorProps({ parsed: { columns: ['name'], rows: [['alice']] } })} />))
    const search = container.querySelector('input[aria-label="Search rows for users"]') as HTMLInputElement
    const valueSetter = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!
    act(() => {
      valueSetter.call(search, 'zzz')
      search.dispatchEvent(new Event('input', { bubbles: true }))
    })
    expect(container.querySelector('.parameter-grid-empty .ux-empty-title')?.textContent).toBe('No rows match the current filter.')
    const clearButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.trim() === 'Clear search') as HTMLButtonElement
    act(() => {
      clearButton.click()
    })
    expect(container.querySelector<HTMLInputElement>('input[aria-label="Row 1, name for users"]')?.value).toBe('alice')
  })
})
