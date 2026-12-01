// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import DatasetSettings from './DatasetSettings'
import { setCachedDslParameterCatalog } from './dslParameterCatalog'
import { FALLBACK_DSL_PARAMETER_CATALOG } from './dslParameterCatalogFallback'
import type { ScriptDataSource } from '../types/scripts'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

let container: HTMLDivElement
let root: Root

beforeEach(() => {
  setCachedDslParameterCatalog(null)
  container = document.createElement('div')
  document.body.appendChild(container)
  root = createRoot(container)
})

afterEach(async () => {
  setCachedDslParameterCatalog(null)
  await act(async () => root.unmount())
  container.remove()
})

function setInput(input: HTMLInputElement, value: string) {
  const setter = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set
  setter?.call(input, value)
  input.dispatchEvent(new Event('input', { bubbles: true }))
  input.dispatchEvent(new Event('change', { bubbles: true }))
}

function setSelect(select: HTMLSelectElement, value: string) {
  select.value = value
  select.dispatchEvent(new Event('change', { bubbles: true }))
}

describe('DatasetSettings', () => {
  const csvSource: ScriptDataSource = {
    name: 'users',
    type: 'csv',
    strategy: 'sequential',
    delimiter: 'comma',
    first_row_header: true,
    inline_data: 'username,role\nalice,admin',
  }

  it('edits file type, row strategy, and validates custom single-character delimiters', async () => {
    const onUpdate = vi.fn()
    await act(async () => root.render(<DatasetSettings index={0} source={csvSource} onUpdateDataSource={onUpdate} />))

    const strategySelect = container.querySelector('select[aria-label="Row strategy for users"]') as HTMLSelectElement
    expect(Array.from(strategySelect.options).map(option => option.value)).toEqual(['sequential', 'random', 'unique', 'pop'])
    await act(async () => setSelect(strategySelect, 'unique'))
    expect(onUpdate).toHaveBeenCalledWith(0, 'strategy', 'unique')
    const openStrategyTip = () => {
      const tip = container.querySelector<HTMLButtonElement>('[data-datasource-field="strategy"] button')!
      if (tip.getAttribute('aria-expanded') !== 'true') act(() => tip.click())
      const pop = document.body.querySelector('.ux-popover-layer [role="dialog"], [role="tooltip"]')
      return (pop?.textContent || '') + (document.body.textContent || '')
    }
    await act(async () => root.render(<DatasetSettings index={0} source={{ ...csvSource, strategy: 'unique' }} onUpdateDataSource={onUpdate} />))
    expect(openStrategyTip()).toContain('one row for the whole run')
    await act(async () => root.render(<DatasetSettings index={0} source={{ ...csvSource, strategy: 'pop' }} onUpdateDataSource={onUpdate} />))
    expect(openStrategyTip()).toContain('All VUsers consume each row once across the run')
    await act(async () => root.render(<DatasetSettings index={0} source={{ ...csvSource, strategy: 'sequential' }} onUpdateDataSource={onUpdate} />))
    expect(openStrategyTip()).toContain('All VUsers share one position')
    await act(async () => root.render(<DatasetSettings index={0} source={{ ...csvSource, strategy: 'random' }} onUpdateDataSource={onUpdate} />))
    expect(openStrategyTip()).toContain('Each iteration takes a row at random')
    await act(async () => root.render(<DatasetSettings index={0} source={csvSource} onUpdateDataSource={onUpdate} />))

    const delimiterSelect = container.querySelector('select[aria-label="Delimiter for users"]') as HTMLSelectElement
    await act(async () => setSelect(delimiterSelect, 'custom'))
    expect(container.querySelector('[role="alert"]')?.textContent).toBe('Enter a single delimiter character.')

    const customInput = container.querySelector('input[aria-label="Custom delimiter for users"]') as HTMLInputElement
    expect(customInput.maxLength).toBe(1)
    onUpdate.mockClear()
    await act(async () => { customInput.focus() })
    await act(async () => setInput(customInput, '||'))
    expect(container.querySelector('[role="alert"]')?.textContent).toBe('Use a single delimiter character.')
    expect(onUpdate).not.toHaveBeenCalled()

    await act(async () => setInput(customInput, ','))
    expect(container.querySelector('[role="alert"]')?.textContent).toBe('Use Comma or Tab for that separator.')
    expect(onUpdate).not.toHaveBeenCalled()

    await act(async () => setInput(customInput, ' | '))
    expect(container.querySelector('[role="alert"]')).toBeNull()
    expect(onUpdate).toHaveBeenCalledWith(0, 'delimiter', '|', true)

    await act(async () => { customInput.blur() })
    expect(container.querySelector('input[aria-label="Custom delimiter for users"]')).toBeNull()
    expect(delimiterSelect.value).toBe('comma')
  })

  it('writes the header flag explicitly and commits non-header column names on blur', async () => {
    const onUpdate = vi.fn()
    const headerlessSource = {
      name: 'users',
      type: 'csv',
      strategy: 'sequential',
      inline_data: 'alice,admin',
    } as ScriptDataSource
    await act(async () => root.render(<DatasetSettings index={0} source={headerlessSource} onUpdateDataSource={onUpdate} />))

    const headerToggle = container.querySelector('input[aria-label="First row is a header for users"]') as HTMLInputElement
    expect(headerToggle.checked).toBe(false)

    const columnsInput = container.querySelector('input[aria-label="Column names for users"]') as HTMLInputElement
    await act(async () => { columnsInput.focus() })
    await act(async () => setInput(columnsInput, 'username, role'))
    await act(async () => { columnsInput.blur() })
    expect(onUpdate).toHaveBeenCalledWith(0, 'columns', ['username', 'role'])

    await act(async () => headerToggle.click())
    expect(onUpdate).toHaveBeenCalledWith(0, 'first_row_header', true)
  })

  it('shows JSONL type and field mappings read-only, plus file asset metadata', async () => {
    const jsonlSource: ScriptDataSource = {
      name: 'events',
      type: 'jsonl',
      strategy: 'sequential',
      first_row_header: false,
      fields: { id: '$.id', user: 'user.name' },
      inline_data: '{"id":1,"user":{"name":"a"}}',
    }
    await act(async () => root.render(<DatasetSettings index={0} source={jsonlSource} onUpdateDataSource={vi.fn()} />))

    expect(container.querySelector('[aria-label="File type for events"]')?.textContent).toBe('JSONL')
    expect(container.querySelector('select[aria-label="Delimiter for events"]')).toBeNull()
    expect(container.textContent).toContain('id ← $.id')
    expect(container.textContent).toContain('user ← user.name')

    const fileSource: ScriptDataSource = {
      name: 'avatar',
      type: 'file',
      strategy: 'sequential',
      first_row_header: false,
      file_name: 'logo.png',
      content_type: 'image/png',
      encoding: 'base64',
      inline_data: 'AAAA',
    }
    await act(async () => root.render(<DatasetSettings index={0} source={fileSource} onUpdateDataSource={vi.fn()} />))
    expect(container.querySelector('select[aria-label="Row strategy for avatar"]')).toBeNull()
    expect(container.textContent).toContain('logo.png')
    expect(container.textContent).toContain('image/png')
    expect(container.textContent).toContain('3 bytes')
  })

  it('uses catalog labels and hides fields outside the type', async () => {
    setCachedDslParameterCatalog({
      ...FALLBACK_DSL_PARAMETER_CATALOG,
      data_source_fields: [
        { name: 'type', label: 'File type', description: '', kind: 'enum', options: ['csv', 'dat'], types: ['csv', 'dat', 'jsonl'], group: 'identity' },
        { name: 'strategy', label: 'Row order', description: '', kind: 'enum', options: ['sequential', 'random'], types: ['csv'], group: 'parsing' },
      ],
    })
    await act(async () => root.render(<DatasetSettings index={0} source={csvSource} onUpdateDataSource={vi.fn()} />))
    expect(container.textContent).toContain('Row order')
    const strategySelect = container.querySelector('select[aria-label="Row strategy for users"]') as HTMLSelectElement
    expect(Array.from(strategySelect.options).map(option => option.value)).toEqual(['sequential', 'random'])

    await act(async () => root.render(<DatasetSettings index={0} source={{ ...csvSource, name: 'events', type: 'jsonl' }} onUpdateDataSource={vi.fn()} />))
    expect(container.querySelector('select[aria-label="Row strategy for events"]')).toBeNull()
  })
})
