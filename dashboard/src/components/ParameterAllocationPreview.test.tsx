// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { ScriptDefinition } from '../types/scripts'
import ParameterAllocationPreview from './ParameterAllocationPreview'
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
    ],
    actions: [{ name: 'Get', type: 'request', method: 'GET', target: '/users' }],
  }
}

describe('ParameterAllocationPreview', () => {
  let container: HTMLDivElement
  let root: Root

  beforeEach(() => {
    vi.resetAllMocks()
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
  })

  afterEach(async () => {
    await act(async () => root.unmount())
    container.remove()
  })

  it('shows rows per VUser, inspects ordinals, and warns on a shortfall', async () => {
    const script = buildScript()
    await act(async () => {
      root.render(<ParameterAllocationPreview script={script} parameter={script.parameters![0]} />)
    })

    expect(container.textContent).toContain('Usable rows')
    expect(container.textContent).toContain('Rows per VUser')
    expect(container.textContent).toContain('row 1')
    expect(container.textContent).toContain('row 10')

    const vusersInput = container.querySelector('input[aria-label="Planned VUsers"]') as HTMLInputElement
    const inspectInput = container.querySelector('input[aria-label="Inspect VUser ordinal"]') as HTMLInputElement
    await act(async () => setNativeInputValue(vusersInput, '4'))
    await act(async () => setNativeInputValue(inspectInput, '2'))
    expect(container.textContent).toContain('rows 3–4')
    expect(container.textContent).toContain('rows 7–8')

    await act(async () => setNativeInputValue(vusersInput, '11'))
    const alert = container.querySelector('[role="alert"]')
    expect(alert?.textContent).toContain('Insufficient unique rows for 11 VUsers')
  })

  it('renders nothing for non-allocated parameters or unique one-value-per-vuser without block size', async () => {
    const sequential = buildScript({ selection: 'sequential' })
    await act(async () => {
      root.render(<ParameterAllocationPreview script={sequential} parameter={sequential.parameters![0]} />)
    })
    expect(container.innerHTML).toBe('')

    const perVuser = buildScript({ selection: 'unique', value_for_each_vuser: true })
    await act(async () => {
      root.render(<ParameterAllocationPreview script={perVuser} parameter={perVuser.parameters![0]} />)
    })
    expect(container.innerHTML).toBe('')
  })

  it('verifies allocation with the controller endpoint on demand and ignores stale responses', async () => {
    const script = buildScript({ block_size: 2 })
    let resolveFirst!: (value: unknown) => void
    vi.mocked(request).mockImplementationOnce(
      () => new Promise(done => { resolveFirst = done }) as ReturnType<typeof request>,
    )

    await act(async () => {
      root.render(<ParameterAllocationPreview script={script} parameter={script.parameters![0]} />)
    })

    const verifyButton = Array.from(container.querySelectorAll('button')).find(
      btn => btn.textContent === 'Verify on server',
    ) as HTMLButtonElement
    const vusersInput = container.querySelector('input[aria-label="Planned VUsers"]') as HTMLInputElement
    await act(async () => setNativeInputValue(vusersInput, '4'))
    act(() => verifyButton.click())

    // Change Planned VUsers while the first request is in flight -> stale response must be ignored.
    await act(async () => setNativeInputValue(vusersInput, '3'))
    await act(async () => {
      resolveFirst({ allocation: [{ name: 'user', rows: 10, block_size: 2, population: 4 }] })
      await Promise.resolve()
    })
    expect(container.textContent).not.toContain('Engine verified:')

    vi.mocked(request).mockResolvedValueOnce({
      allocation: [{ name: 'user', rows: 10, block_size: 2, population: 3 }],
    })
    await act(async () => { verifyButton.click() })
    expect(vi.mocked(request)).toHaveBeenLastCalledWith(
      '/dsl/parameter-allocation-preview',
      expect.objectContaining({ method: 'POST' }),
    )
    expect(container.textContent).toContain('Engine verified: 3 VUsers · 2 rows per VUser (10 usable rows).')
  })
})
