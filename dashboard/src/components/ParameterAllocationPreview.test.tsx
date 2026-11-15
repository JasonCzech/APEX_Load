// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { ScriptDefinition } from '../types/scripts'
import ParameterAllocationPreview from './ParameterAllocationPreview'
import { setCachedDslParameterCatalog } from './dslParameterCatalog'
import { FALLBACK_DSL_PARAMETER_CATALOG } from './dslParameterCatalogFallback'
import { request } from '../hooks/apiClient'

vi.mock('../hooks/apiClient', () => ({ request: vi.fn() }))

function setNativeInputValue(input: HTMLInputElement, value: string) {
  const descriptor = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')
  descriptor?.set?.call(input, value)
  input.dispatchEvent(new Event('input', { bubbles: true }))
  input.dispatchEvent(new Event('change', { bubbles: true }))
}

function buildScript(parameterOverrides: Partial<NonNullable<ScriptDefinition['parameters']>[number]> = {}): ScriptDefinition {
  const rows = Array.from({ length: 10 }, (_, index) => `user_${index + 1}`).join('\n')
  return {
    name: 'Allocation preview script',
    version: '1',
    protocol: 'http',
    config: { base_url: 'https://example.test' },
    data_sources: [
      {
        name: 'users',
        type: 'csv',
        strategy: 'unique',
        first_row_header: true,
        inline_data: `id\n${rows}\n`,
      },
      {
        name: 'external_only',
        type: 'csv',
        strategy: 'unique',
        first_row_header: true,
        path: '/mnt/data/external.csv',
      },
    ],
    parameters: [
      {
        name: 'user',
        type: 'file',
        data_source: 'users',
        column: 'id',
        selection: 'unique',
        ...parameterOverrides,
      },
      {
        name: 'other_ext',
        type: 'file',
        data_source: 'external_only',
        column: 'token',
        selection: 'unique',
      },
    ],
    actions: [{ name: 'Get', type: 'request', method: 'GET', target: '/users' }],
  }
}

async function flushDebounce() {
  await act(async () => {
    await vi.advanceTimersByTimeAsync(250)
  })
}

describe('ParameterAllocationPreview', () => {
  let container: HTMLDivElement
  let root: Root

  beforeEach(() => {
    vi.useFakeTimers()
    vi.resetAllMocks()
    setCachedDslParameterCatalog(FALLBACK_DSL_PARAMETER_CATALOG)
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
  })

  afterEach(async () => {
    setCachedDslParameterCatalog(null)
    await act(async () => root.unmount())
    container.remove()
    vi.useRealTimers()
  })

  it('drives capacity preview from debounced server endpoint for only the selected parameter and its dataset', async () => {
    vi.mocked(request).mockImplementation(async (_url, init) => {
      const body = JSON.parse(String(init?.body || '{}')) as { vusers: number }
      if (body.vusers === 4) {
        return { allocation: [{ name: 'user', rows: 10, block_size: 2, population: 4 }] }
      }
      if (body.vusers === 11) {
        throw new Error('parameter "user" has insufficient unique rows for 11 VUsers')
      }
      return { allocation: [{ name: 'user', rows: 10, block_size: 1, population: body.vusers }] }
    })

    const script = buildScript()
    await act(async () => {
      root.render(<ParameterAllocationPreview script={script} parameter={script.parameters![0]} />)
    })
    await flushDebounce()

    expect(vi.mocked(request)).toHaveBeenCalledTimes(1)
    const firstBody = JSON.parse(String(vi.mocked(request).mock.calls[0]?.[1]?.body || '{}'))
    expect(firstBody.parameters.map((p: { name: string }) => p.name)).toEqual(['user'])
    expect(firstBody.data_sources.map((s: { name: string }) => s.name)).toEqual(['users'])

    expect(container.textContent).toContain('Usable rows')
    expect(container.textContent).toContain('Rows per VUser')
    expect(container.textContent).toContain('row 1')
    expect(container.textContent).toContain('row 10')

    const vusersInput = container.querySelector('input[aria-label="Planned VUsers"]') as HTMLInputElement
    const inspectInput = container.querySelector('input[aria-label="Inspect VUser ordinal"]') as HTMLInputElement
    await act(async () => setNativeInputValue(vusersInput, '4'))
    await act(async () => setNativeInputValue(inspectInput, '2'))
    await flushDebounce()
    expect(container.textContent).toContain('rows 3–4')
    expect(container.textContent).toContain('rows 7–8')

    await act(async () => setNativeInputValue(vusersInput, '11'))
    await flushDebounce()
    expect(container.querySelector('[role="alert"]')?.textContent).toContain('insufficient unique rows for 11 VUsers')
  })

  it('distinguishes missing/unmatched column from external datasets without calling the endpoint', async () => {
    const script = buildScript({ column: '' })
    await act(async () => {
      root.render(<ParameterAllocationPreview script={script} parameter={script.parameters![0]} />)
    })
    await flushDebounce()
    expect(vi.mocked(request)).not.toHaveBeenCalled()
    expect(container.textContent).toContain('Choose a column on this dataset to check unique row allocation.')

    const badCol = buildScript({ column: 'missing_col' })
    await act(async () => {
      root.render(<ParameterAllocationPreview script={badCol} parameter={badCol.parameters![0]} />)
    })
    await flushDebounce()
    expect(vi.mocked(request)).not.toHaveBeenCalled()
    expect(container.textContent).toContain('Column "missing_col" was not found in dataset "users".')

    await act(async () => {
      root.render(<ParameterAllocationPreview script={badCol} parameter={badCol.parameters![1]} />)
    })
    await flushDebounce()
    expect(vi.mocked(request)).not.toHaveBeenCalled()
    expect(container.textContent).toContain('Dataset rows are not embedded locally')
  })

  it('renders nothing and avoids requests for non-allocated parameters', async () => {
    const sequential = buildScript({ selection: 'sequential' })
    await act(async () => {
      root.render(<ParameterAllocationPreview script={sequential} parameter={sequential.parameters![0]} />)
    })
    await flushDebounce()
    expect(container.innerHTML).toBe('')
    expect(vi.mocked(request)).not.toHaveBeenCalled()

    const perVuser = buildScript({ selection: 'unique', value_for_each_vuser: true })
    await act(async () => {
      root.render(<ParameterAllocationPreview script={perVuser} parameter={perVuser.parameters![0]} />)
    })
    await flushDebounce()
    expect(container.innerHTML).toBe('')
    expect(vi.mocked(request)).not.toHaveBeenCalled()
  })

  it('ignores stale server responses when VUsers changes while a request is in flight', async () => {
    const script = buildScript({ block_size: 2 })
    let resolveFirst!: (value: unknown) => void
    vi.mocked(request).mockImplementationOnce(
      () => new Promise(done => { resolveFirst = done }) as ReturnType<typeof request>,
    )

    await act(async () => {
      root.render(<ParameterAllocationPreview script={script} parameter={script.parameters![0]} />)
    })
    await flushDebounce()

    const vusersInput = container.querySelector('input[aria-label="Planned VUsers"]') as HTMLInputElement
    vi.mocked(request).mockResolvedValueOnce({
      allocation: [{ name: 'user', rows: 10, block_size: 2, population: 3 }],
    })
    await act(async () => setNativeInputValue(vusersInput, '3'))

    // Resolve stale first response before second debounce fires.
    await act(async () => {
      resolveFirst({ allocation: [{ name: 'user', rows: 10, block_size: 2, population: 10 }] })
      await Promise.resolve()
    })
    expect(container.textContent).not.toContain('VUser 10')

    await flushDebounce()
    expect(vi.mocked(request)).toHaveBeenLastCalledWith(
      '/dsl/parameter-allocation-preview',
      expect.objectContaining({ method: 'POST' }),
    )
    expect(container.textContent).toContain('rows 5–6')
  })
})
