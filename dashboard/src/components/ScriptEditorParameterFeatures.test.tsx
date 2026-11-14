// @vitest-environment jsdom

import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import type { ScriptDefinition } from '../types/scripts'
import {
  ParameterDataDialog,
  type ParameterDataDialogProps,
  ParameterDefinitionsSection,
  ParameterSettingsBody,
} from './ScriptEditorParameterFeatures'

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

function setTextareaValue(textarea: HTMLTextAreaElement, value: string) {
  const valueSetter = Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value')!.set!
  act(() => {
    valueSetter.call(textarea, value)
    textarea.dispatchEvent(new Event('input', { bubbles: true }))
  })
}

function setInputValue(input: HTMLInputElement, value: string) {
  const valueSetter = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!
  act(() => {
    valueSetter.call(input, value)
    input.dispatchEvent(new Event('input', { bubbles: true }))
  })
}

function dialogProps(
  script: ScriptDefinition,
  overrides: Partial<ParameterDataDialogProps> = {},
): ParameterDataDialogProps {
  return {
    dataEditorMode: {},
    dataSourceHistory: {},
    onAddDataColumn: vi.fn(),
    onAddDataRow: vi.fn(),
    onAddParameter: vi.fn(),
    onApplyDedupeHeaders: vi.fn(),
    onApplyFillHeaders: vi.fn(),
    onApplyNormalizeRows: vi.fn(),
    onApplyPendingParameterDraft: vi.fn(),
    onAutoFixDataSource: vi.fn(),
    onClearPendingParameterDraft: vi.fn(),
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
    onUpdateParameter: vi.fn(),
    onUpdateParameterDraftName: vi.fn(),
    onUpdateParameterDraftValue: vi.fn(),
    onSelectDataSource: vi.fn(),
    onSelectParameter: vi.fn(),
    openDataEditor: null,
    pendingParameterDraft: null,
    selectedParameterIdx: 0,
    script,
    variant: 'document',
    ...overrides,
  }
}

describe('ParameterSettingsBody inline values', () => {
  it('preserves blank entries, surrounding whitespace, and a trailing newline', () => {
    const onUpdate = vi.fn()
    act(() => root.render(
      <ParameterSettingsBody
        parameter={{ name: 'customer_name', type: 'list', values: ['Smith, John', '', ' padded '] }}
        onUpdate={onUpdate}
      />,
    ))
    const textarea = container.querySelector('textarea') as HTMLTextAreaElement
    expect(textarea.value).toBe('Smith, John\n\n padded ')

    // Operator presses Enter at the end of the box to start a new value.
    setTextareaValue(textarea, 'Smith, John\n\n padded \n')
    expect(onUpdate).toHaveBeenCalledWith('values', ['Smith, John', '', ' padded ', ''])
  })

  it('clears the values list when the box is emptied', () => {
    const onUpdate = vi.fn()
    act(() => root.render(
      <ParameterSettingsBody parameter={{ name: 'customer_name', type: 'list', values: ['alpha'] }} onUpdate={onUpdate} />,
    ))
    const textarea = container.querySelector('textarea') as HTMLTextAreaElement
    setTextareaValue(textarea, '')
    expect(onUpdate).toHaveBeenCalledWith('values', [])
  })
})

function scriptWithPathOnlySource(): ScriptDefinition {
  return {
    name: 'jmx-import',
    version: '1',
    protocol: 'http',
    config: { base_url: 'https://example.test' },
    actions: [],
    data_sources: [
      { name: 'users', type: 'csv', path: 'users.csv', inline_data: '', strategy: 'sequential', first_row_header: true },
    ],
    parameters: [
      { name: 'user_id', type: 'file', data_source: 'users', column: 'user_id' },
    ],
  }
}

describe('ParameterDefinitionsSection row counts', () => {
  it('shows an unknown row count for a path-backed source and keeps it under User-Defined Files', () => {
    act(() => root.render(
      <ParameterDefinitionsSection
        focusedSourceName={null}
        isOpen
        onAddParameter={vi.fn()}
        onRemoveParameter={vi.fn()}
        onSelectParameter={vi.fn()}
        onToggleOpen={vi.fn()}
        onUpdateParameter={vi.fn()}
        selectedParameterIdx={null}
        script={scriptWithPathOnlySource()}
      />,
    ))

    const sourceRow = container.querySelector('tr.parameter-source-row') as HTMLTableRowElement
    expect(sourceRow.cells[2].textContent).toBe('—')

    const categoryRow = container.querySelector('tr.parameter-category-row') as HTMLTableRowElement
    expect(categoryRow.textContent).toContain('User-Defined Files')
  })

  it('still shows a real row count when the source carries inline data', () => {
    const script = scriptWithPathOnlySource()
    script.data_sources![0].inline_data = 'user_id\n1\n2\n'
    act(() => root.render(
      <ParameterDefinitionsSection
        focusedSourceName={null}
        isOpen
        onAddParameter={vi.fn()}
        onRemoveParameter={vi.fn()}
        onSelectParameter={vi.fn()}
        onToggleOpen={vi.fn()}
        onUpdateParameter={vi.fn()}
        selectedParameterIdx={null}
        script={script}
      />,
    ))

    const sourceRow = container.querySelector('tr.parameter-source-row') as HTMLTableRowElement
    expect(sourceRow.cells[2].textContent).toBe('2')
  })
})

describe('ParameterDataDialog non-delimited sources', () => {
  const jsonlScript: ScriptDefinition = {
    name: 'jsonl-script',
    version: '1',
    protocol: 'http',
    config: { base_url: 'https://example.test' },
    actions: [],
    data_sources: [
      {
        name: 'events',
        type: 'jsonl',
        strategy: 'sequential',
        first_row_header: false,
        fields: { id: '$.id', user: 'user.name' },
        inline_data: '{"id":1,"user":{"name":"a"}}',
      },
    ],
    parameters: [{ name: 'event_id', type: 'file', data_source: 'events', column: 'id' }],
  }

  it('shows a jsonl source’s type and fields read-only', () => {
    act(() => root.render(<ParameterDataDialog {...dialogProps(jsonlScript)} />))

    expect(container.querySelector('select[aria-label="File Type for event_id"]')).toBeNull()
    expect(container.querySelector('[aria-label="File type for event_id"]')?.textContent).toBe('jsonl')
    expect(container.querySelector('select[aria-label="Delimiter for event_id"]')).toBeNull()
    expect(container.textContent).toContain('id ← $.id')
    const columnSelect = container.querySelector('select[aria-label="Column for event_id"]') as HTMLSelectElement
    const optionValues = Array.from(columnSelect.options).map(option => option.value)
    expect(optionValues).toEqual(expect.arrayContaining(['id', 'user']))
  })

  it('does not render a grid for a jsonl source', () => {
    act(() => root.render(<ParameterDataDialog {...dialogProps(jsonlScript)} />))

    const dataTab = Array.from(container.querySelectorAll('.parameter-detail-tabs [role="tab"]'))
      .find(tab => tab.textContent?.trim() === 'Data') as HTMLButtonElement
    act(() => {
      dataTab.click()
    })

    expect(container.querySelector('.parameter-grid')).toBeNull()
    expect(container.textContent).toContain('JSONL data is read-only here.')
  })
})

describe('ParameterSettingsBody numeric fields and format dialects', () => {
  it('removes a numeric field when its box is cleared', () => {
    const onUpdate = vi.fn()
    act(() => root.render(
      <ParameterSettingsBody parameter={{ name: 'n', type: 'random_number', min: 5, max: 50 }} onUpdate={onUpdate} />,
    ))

    const findInput = (prefix: string) =>
      Array.from(container.querySelectorAll('label'))
        .find(label => label.textContent?.trim().startsWith(prefix))
        ?.querySelector('input') as HTMLInputElement

    const maxInput = findInput('Maximum')
    const minInput = findInput('Minimum')

    setInputValue(maxInput, '')
    expect(onUpdate).toHaveBeenCalledWith('max', undefined)

    setInputValue(maxInput, '7')
    expect(onUpdate).toHaveBeenCalledWith('max', 7)

    setInputValue(minInput, '0')
    expect(onUpdate).toHaveBeenCalledWith('min', 0)
  })

  it('shows an unset numeric field as empty', () => {
    act(() => root.render(
      <ParameterSettingsBody parameter={{ name: 'n', type: 'random_number' }} onUpdate={vi.fn()} />,
    ))

    const maxInput = Array.from(container.querySelectorAll('label'))
      .find(label => label.textContent?.trim().startsWith('Maximum'))
      ?.querySelector('input') as HTMLInputElement
    expect(maxInput.value).toBe('')
  })

  it('clears counter and time numerics', () => {
    const onUpdateCounter = vi.fn()
    act(() => root.render(
      <ParameterSettingsBody
        parameter={{ name: 'c', type: 'counter', start: 1, end: 9, step: 2, pad_width: 4 }}
        onUpdate={onUpdateCounter}
      />,
    ))

    const findInput = (prefix: string) =>
      Array.from(container.querySelectorAll('label'))
        .find(label => label.textContent?.trim().startsWith(prefix))
        ?.querySelector('input') as HTMLInputElement

    setInputValue(findInput('Start'), '')
    setInputValue(findInput('End'), '')
    setInputValue(findInput('Step'), '')
    setInputValue(findInput('Pad Width'), '')

    expect(onUpdateCounter).toHaveBeenCalledWith('start', undefined)
    expect(onUpdateCounter).toHaveBeenCalledWith('end', undefined)
    expect(onUpdateCounter).toHaveBeenCalledWith('step', undefined)
    expect(onUpdateCounter).toHaveBeenCalledWith('pad_width', undefined)

    const onUpdateTime = vi.fn()
    act(() => root.render(
      <ParameterSettingsBody parameter={{ name: 't', type: 'date_time', offset_seconds: 60 }} onUpdate={onUpdateTime} />,
    ))
    setInputValue(findInput('Offset Seconds'), '')
    expect(onUpdateTime).toHaveBeenCalledWith('offset_seconds', undefined)
  })

  it('labels an imported dialect and keeps it until the format changes', () => {
    const onUpdate = vi.fn()
    act(() => root.render(
      <ParameterSettingsBody
        parameter={{ name: 'ts', type: 'date_time', format: '%Y-%m-%d', format_dialect: 'loadrunner_strftime' }}
        onUpdate={onUpdate}
      />,
    ))

    const select = container.querySelector('select[aria-label="Parameter format preset"]') as HTMLSelectElement
    expect(select.value).toBe('__dialect__')
    expect(select.options[0].textContent).toBe('LoadRunner strftime format (imported)')
    expect(container.querySelector('[aria-label="Imported format"]')?.textContent).toBe('%Y-%m-%d')
    expect(container.querySelector('input[aria-label="Custom parameter format"]')).toBeNull()
    expect(onUpdate).not.toHaveBeenCalled()
  })

  it('clears the dialect when a Go preset is chosen', () => {
    const onUpdate = vi.fn()
    act(() => root.render(
      <ParameterSettingsBody
        parameter={{ name: 'ts', type: 'date_time', format: '%Y-%m-%d', format_dialect: 'loadrunner_strftime' }}
        onUpdate={onUpdate}
      />,
    ))

    const select = container.querySelector('select[aria-label="Parameter format preset"]') as HTMLSelectElement
    act(() => {
      select.value = '2006-01-02'
      select.dispatchEvent(new Event('change', { bubbles: true }))
    })

    expect(onUpdate).toHaveBeenCalledWith('format', '2006-01-02')
    expect(onUpdate).toHaveBeenCalledWith('format_dialect', undefined)
  })

  it('clears the dialect when Custom Go layout is chosen', () => {
    const onUpdate = vi.fn()
    act(() => root.render(
      <ParameterSettingsBody
        parameter={{ name: 't', type: 'time', format: '%H:%M', format_dialect: 'loadrunner_strftime' }}
        onUpdate={onUpdate}
      />,
    ))

    const select = container.querySelector('select[aria-label="Parameter format preset"]') as HTMLSelectElement
    act(() => {
      select.value = '__custom__'
      select.dispatchEvent(new Event('change', { bubbles: true }))
    })

    expect(onUpdate).toHaveBeenCalledWith('format', '15:04:05')
    expect(onUpdate).toHaveBeenCalledWith('format_dialect', undefined)
  })

  it('leaves format_dialect alone when none is set', () => {
    const onUpdate = vi.fn()
    act(() => root.render(
      <ParameterSettingsBody
        parameter={{ name: 'ts', type: 'date_time', format: '2006-01-02' }}
        onUpdate={onUpdate}
      />,
    ))

    const select = container.querySelector('select[aria-label="Parameter format preset"]') as HTMLSelectElement
    act(() => {
      select.value = '20060102'
      select.dispatchEvent(new Event('change', { bubbles: true }))
    })

    expect(onUpdate).toHaveBeenCalledWith('format', '20060102')
    expect(onUpdate.mock.calls.some(call => call[0] === 'format_dialect')).toBe(false)
  })
})
