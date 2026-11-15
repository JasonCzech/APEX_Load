// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { ScriptDefinition } from '../types/scripts'
import { ImportSettingsProvider, type SettingsResult } from './ImportSettingsContext'
import ImportParameterInventory from './ImportParameterInventory'
import { setCachedDslParameterCatalog } from './dslParameterCatalog'
import { FALLBACK_DSL_PARAMETER_CATALOG } from './dslParameterCatalogFallback'

const apiMock = vi.hoisted(() => ({
  request: vi.fn(),
}))

vi.mock('../hooks/apiClient', async importOriginal => {
  const actual = await importOriginal<typeof import('../hooks/apiClient')>()
  return {
    ...actual,
    request: (...args: unknown[]) => apiMock.request(...args),
  }
})

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

function setNativeInputValue(input: HTMLInputElement, value: string) {
  const setter = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set
  setter?.call(input, value)
  input.dispatchEvent(new Event('input', { bubbles: true }))
  input.dispatchEvent(new Event('change', { bubbles: true }))
}

describe('ImportParameterInventory', () => {
  let container: HTMLDivElement
  let root: Root
  let onApplied: ReturnType<typeof vi.fn<(result: SettingsResult) => void>>

  const baseScript: ScriptDefinition = {
    name: 'import-review-script',
    version: '1.0.0',
    protocol: 'http',
    config: { base_url: 'https://example.test' },
    data_sources: [
      { name: 'users', type: 'csv', strategy: 'sequential', first_row_header: true, inline_data: 'id,name\n1,a\n2,b\n' },
    ],
    parameters: [
      {
        name: 'amount',
        type: 'random_number',
        min: 1,
        max: 9,
        selection: 'random',
        scope: 'source_engine',
        scope_id: 'n1',
        random_algorithm: 'java48',
      },
      { name: 'order_no', type: 'counter', start: 1, step: 1 },
      { name: 'loop', type: 'current_iteration' },
      { name: 'stamp', type: 'timestamp' },
      { name: 'request_id', type: 'uuid' },
      { name: 'lg', type: 'host' },
      { name: 'user', type: 'file', data_source: 'users', column: 'id' },
    ],
    actions: [{ name: 'Get', type: 'http', method: 'GET', target: '/' }],
  }

  const renderInventory = async (script = baseScript, allocationPreview = true) => {
    await act(async () => {
      root.render(
        <ImportSettingsProvider script={script} disabled={false} onApplied={onApplied} onBusyChange={() => {}}>
          <ImportParameterInventory script={script} allocationPreview={allocationPreview} />
        </ImportSettingsProvider>,
      )
    })
  }

  const openEditor = async (name: string) => {
    const editBtn = container.querySelector(`button[aria-label="Edit ${name}"]`) as HTMLButtonElement
    expect(editBtn).not.toBeNull()
    await act(async () => editBtn.click())
    return container.querySelector('tr.import-parameter-editor') as HTMLTableRowElement
  }

  const labelControl = (scope: ParentNode, text: string) => {
    return Array.from(scope.querySelectorAll('input, select, textarea')).find(el => {
      const aria = el.getAttribute('aria-label')
      if (aria === text) return true
      const label = el.closest('label')
      return label?.textContent?.includes(text)
    }) as HTMLInputElement | HTMLSelectElement | HTMLTextAreaElement | undefined
  }

  beforeEach(() => {
    setCachedDslParameterCatalog(FALLBACK_DSL_PARAMETER_CATALOG)
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
    onApplied = vi.fn()
    apiMock.request.mockImplementation(async (path: string, init?: { body?: string }) => {
      if (path === '/scripts/import/settings') {
        return {
          script: baseScript,
          validation_issues: [],
          findings: [],
          readiness: { replay_ready: true, promotion_ready: true },
          secret_binding_requirements: [],
        }
      }
      if (path === '/dsl/parameter-preview') {
        const payload = init?.body ? JSON.parse(init.body) : {}
        return { value: `val:${payload.name}`, resolved: true, masked: false, note: 'OK' }
      }
      throw new Error(`unexpected request: ${path}`)
    })
  })

  afterEach(async () => {
    await act(async () => root.unmount())
    container.remove()
    vi.clearAllMocks()
  })

  it('random number shows min, max, seed and padding but no format', async () => {
    await renderInventory()
    const editor = await openEditor('amount')
    expect(labelControl(editor, 'Minimum for amount')).toBeDefined()
    expect(labelControl(editor, 'Maximum for amount')).toBeDefined()
    expect(labelControl(editor, 'Seed for amount')).toBeDefined()
    expect(labelControl(editor, 'Pad width for amount')).toBeDefined()
    expect(labelControl(editor, 'Format for amount')).toBeUndefined()
  })

  it('counter has no seed and offers selection; other types expose catalog fields', async () => {
    await renderInventory()

    const counter = await openEditor('order_no')
    expect(labelControl(counter, 'Seed for order_no')).toBeUndefined()
    expect(labelControl(counter, 'Selection for order_no')).toBeDefined()

    const iter = await openEditor('loop')
    expect(labelControl(iter, 'Start for loop')).toBeDefined()
    expect(labelControl(iter, 'Step for loop')).toBeDefined()

    const ts = await openEditor('stamp')
    expect(labelControl(ts, 'Timezone for stamp')).toBeDefined()
    expect(labelControl(ts, 'Offset seconds for stamp')).toBeDefined()

    const id = await openEditor('request_id')
    expect(labelControl(id, 'Format for request_id')).toBeDefined()

    const lg = await openEditor('lg')
    expect(labelControl(lg, 'Values for lg')).toBeDefined()
  })

  it('imported behavior is read-only', async () => {
    await renderInventory()
    const editor = await openEditor('amount')
    expect(editor.textContent).toContain('java48')
    expect(editor.textContent).toContain('source_engine')
    expect(labelControl(editor, 'Random algorithm for amount')).toBeUndefined()
    expect(labelControl(editor, 'Scope for amount')).toBeUndefined()
  })

  it('an ignored imported field can be removed', async () => {
    await renderInventory()
    const editor = await openEditor('amount')
    const removeBtn = Array.from(editor.querySelectorAll('button')).find(
      btn => btn.textContent?.includes('Remove Selection from amount') || btn.getAttribute('aria-label') === 'Remove Selection from amount',
    ) as HTMLButtonElement
    expect(removeBtn).toBeDefined()
    await act(async () => removeBtn.click())

    const applyBtn = Array.from(container.querySelectorAll('button')).find(btn => btn.textContent === 'Apply random_number') as HTMLButtonElement
    expect(applyBtn).toBeDefined()
    await act(async () => applyBtn.click())

    const settingsCall = apiMock.request.mock.calls.find(([path]) => path === '/scripts/import/settings')
    expect(settingsCall).toBeDefined()
    const body = JSON.parse(settingsCall![1].body as string)
    expect(body.category).toBe('parameters:random_number')
    expect(body.changes).toEqual([{ path: 'selection', parameter: 'amount', value: null }])
  })

  it('editing a field queues one change and reverting to imported drops it', async () => {
    await renderInventory()
    const editor = await openEditor('amount')
    const minInput = labelControl(editor, 'Minimum for amount') as HTMLInputElement
    await act(async () => setNativeInputValue(minInput, '5'))

    const applyBtn = Array.from(container.querySelectorAll('button')).find(btn => btn.textContent === 'Apply random_number') as HTMLButtonElement
    await act(async () => applyBtn.click())

    expect(apiMock.request).toHaveBeenCalledWith(
      '/scripts/import/settings',
      expect.objectContaining({ method: 'POST' }),
    )
    const firstBody = JSON.parse(apiMock.request.mock.calls[0][1].body as string)
    expect(firstBody.changes).toEqual([{ path: 'min', parameter: 'amount', value: 5 }])

    apiMock.request.mockClear()
    const reopened = await openEditor('amount')
    const revertedMin = labelControl(reopened, 'Minimum for amount') as HTMLInputElement
    await act(async () => setNativeInputValue(revertedMin, '5'))
    await act(async () => setNativeInputValue(revertedMin, '1'))

    const cancelOrApply = Array.from(container.querySelectorAll('button')).find(btn => btn.textContent === 'Apply random_number') as HTMLButtonElement
    await act(async () => cancelOrApply.click())
    const appliedBodies = apiMock.request.mock.calls
      .filter(([path]) => path === '/scripts/import/settings')
      .map(([, init]) => JSON.parse(init.body as string))
    expect(appliedBodies).toEqual([])
  })

  it('file parameter lists the source columns', async () => {
    await renderInventory()
    const editor = await openEditor('user')
    const columnSelect = labelControl(editor, 'Column for user') as HTMLSelectElement
    expect(columnSelect).toBeDefined()
    const options = Array.from(columnSelect.querySelectorAll('option')).map(o => o.value)
    expect(options).toEqual(expect.arrayContaining(['id', 'name']))
  })

  it('review is edit-existing only', async () => {
    await renderInventory()
    const forbidden = Array.from(container.querySelectorAll('button')).filter(btn =>
      /add parameter|delete parameter|remove parameter/i.test(btn.textContent || btn.getAttribute('aria-label') || ''),
    )
    expect(forbidden).toEqual([])
  })

  it('previews a draft parameter with only the parameters and sources it needs', async () => {
    await renderInventory()
    const userEditor = await openEditor('user')
    const previewBtn = Array.from(userEditor.querySelectorAll('button')).find(btn => btn.textContent === 'Preview value') as HTMLButtonElement
    expect(previewBtn).toBeDefined()
    await act(async () => previewBtn.click())

    const userCall = apiMock.request.mock.calls.find(([path]) => path === '/dsl/parameter-preview')!
    expect(userCall).toBeDefined()
    const userBody = JSON.parse(userCall[1].body as string)
    expect(userBody.name).toBe('user')
    expect(userBody.parameters).toHaveLength(1)
    expect(userBody.parameters[0].name).toBe('user')
    expect(userBody.data_sources).toHaveLength(1)
    expect(userBody.data_sources[0].name).toBe('users')

    apiMock.request.mockClear()
    const amountEditor = await openEditor('amount')
    const minInput = labelControl(amountEditor, 'Minimum for amount') as HTMLInputElement
    await act(async () => setNativeInputValue(minInput, '5'))
    const amountPreviewBtn = Array.from(amountEditor.querySelectorAll('button')).find(btn => btn.textContent === 'Preview value') as HTMLButtonElement
    await act(async () => amountPreviewBtn.click())

    const amountCall = apiMock.request.mock.calls.find(([path]) => path === '/dsl/parameter-preview')!
    expect(amountCall).toBeDefined()
    const amountBody = JSON.parse(amountCall[1].body as string)
    expect(amountBody.name).toBe('amount')
    expect(amountBody.parameters).toHaveLength(1)
    expect(amountBody.parameters[0].min).toBe(5)
    expect(amountBody.data_sources).toEqual([])
  })

  it('the allocation subtab offers a preview', async () => {
    const script: ScriptDefinition = {
      ...baseScript,
      parameters: [{ name: 'user', type: 'file', data_source: 'users', column: 'id', selection: 'unique', block_size: 2 }],
    }
    await renderInventory(script)
    const tab = Array.from(container.querySelectorAll('[role="tab"]')).find(el => el.textContent?.includes('Allocation preview')) as HTMLElement
    expect(tab).toBeDefined()
    await act(async () => tab.click())
    const heading = Array.from(container.querySelectorAll('h3')).find(el => el.textContent === 'Preview unique data allocation')
    expect(heading).toBeDefined()
  })

  it('a host-owned preview suppresses it', async () => {
    const script: ScriptDefinition = {
      ...baseScript,
      parameters: [{ name: 'user', type: 'file', data_source: 'users', column: 'id', selection: 'unique', block_size: 2 }],
    }
    await renderInventory(script, false)
    const tab = Array.from(container.querySelectorAll('[role="tab"]')).find(el => el.textContent?.includes('Allocation preview')) as HTMLElement
    expect(tab).toBeDefined()
    await act(async () => tab.click())
    const heading = Array.from(container.querySelectorAll('h3')).find(el => el.textContent === 'Preview unique data allocation')
    expect(heading).toBeUndefined()
  })
})
