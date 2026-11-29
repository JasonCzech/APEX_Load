// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { ApiError } from '../hooks/apiClient'
import type { EffectiveInputsResponse } from '../types/inputs'
import TestExecutionInputsCard from './TestExecutionInputsCard'

const apiMock = vi.hoisted(() => ({
  getTestInputs: vi.fn(),
  updateTestGroupParameters: vi.fn(),
  listDataPools: vi.fn(),
  listProjectLiveTables: vi.fn(),
  getDataPool: vi.fn(),
}))

vi.mock('../hooks/useApi', () => ({
  useApi: () => apiMock,
}))

vi.mock('./dslParameterCatalog', async importOriginal => ({
  ...(await importOriginal<typeof import('./dslParameterCatalog')>()),
  useDslParameterCatalog: () => ({
    catalog: {
      types: [{ type: 'list', label: 'Custom list', description: 'List values' }],
      fields: [{ name: 'selection', label: 'Selection', description: 'Row selection', kind: 'enum', group: 'selection', types: ['list'], overridable: true }],
      data_source_fields: [],
    },
    status: 'ready' as const,
    retry: vi.fn(),
  }),
  parameterTypeMeta: (type: string) => (type === 'list' ? { type: 'list', label: 'Custom list' } : null),
}))

vi.mock('./ParameterForm', () => ({
  default: () => <div data-testid="mock-parameter-form" />,
}))

describe('TestExecutionInputsCard', () => {
  let container: HTMLDivElement
  let root: Root

  const flush = async () => {
    await act(async () => {
      await vi.dynamicImportSettled()
      await Promise.resolve()
      await Promise.resolve()
    })
  }

  const baseResponse: EffectiveInputsResponse = {
    test_id: 'run-1',
    status: 'created',
    editable: true,
    snapshot: false,
    fingerprint: 'fp-1',
    issues: [],
    groups: [
      {
        name: 'Buyers',
        group_index: 0,
        revision: 'rev-1',
        script_id: 's1',
        script_name: 'Checkout',
        data: [],
        parameters: [
          {
            name: 'user',
            effective: {
              name: 'user',
              type: 'list',
              values: ['alice'],
              selection: 'sequential',
            },
          },
        ],
      },
    ],
  }

  beforeEach(() => {
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
    apiMock.getTestInputs.mockResolvedValue(baseResponse)
    apiMock.listDataPools.mockResolvedValue([])
    apiMock.listProjectLiveTables.mockResolvedValue([])
    apiMock.getDataPool.mockResolvedValue({ rows: [], total: 0 })
  })

  afterEach(async () => {
    await act(async () => {
      root.unmount()
    })
    container.remove()
    document.querySelectorAll('.ux-dialog-layer').forEach(node => node.remove())
    vi.clearAllMocks()
  })

  it('shows inputs and opens the dialog before start', async () => {
    await act(async () => {
      root.render(
        <TestExecutionInputsCard testId="run-1" status="created" canManage />,
      )
    })
    await flush()

    expect(container.textContent).toContain('The run has not started; parameters can still be changed.')
    const headings = Array.from(container.querySelectorAll('h1, h2, h3, h4, h5, h6'))
    expect(headings.some(heading => heading.tagName === 'H2')).toBe(false)
    expect(headings.map(heading => [heading.tagName, heading.textContent?.trim()])).toEqual([
      ['H3', 'Data'],
      ['H3', 'Parameters'],
      ['H3', 'Data bindings for this run'],
    ])
    const editBtn = container.querySelector('[data-run-inputs-edit]') as HTMLButtonElement
    expect(editBtn).not.toBeNull()
    expect(editBtn.textContent).toBe('Edit inputs')

    await act(async () => {
      editBtn.click()
    })
    await flush()

    const dialog = document.body.querySelector('.run-inputs-dialog[role="dialog"]') as HTMLElement
    expect(dialog).not.toBeNull()
    expect(dialog.textContent).toContain('Inputs — run run-1')
  })

  it('started run is read-only', async () => {
    apiMock.getTestInputs.mockResolvedValue({
      ...baseResponse,
      test_id: 'run-2',
      status: 'running',
      editable: false,
      snapshot: false,
    })

    await act(async () => {
      root.render(
        <TestExecutionInputsCard testId="run-2" status="running" canManage />,
      )
    })
    await flush()

    expect(container.textContent).toContain('The run has started; inputs are locked.')
    expect(container.querySelector('[data-run-inputs-edit]')).toBeNull()
    expect(container.querySelector('button[aria-label="Edit user"]')).toBeNull()
  })

  it('409 shows the empty state', async () => {
    apiMock.getTestInputs.mockRejectedValue(new ApiError('gone', 409))

    await act(async () => {
      root.render(
        <TestExecutionInputsCard testId="run-3" status="completed" canManage />,
      )
    })
    await flush()

    expect(container.textContent).toContain('No inputs retained for this run.')
    expect(container.textContent).toContain('Runs created before inputs were recorded do not have them.')
  })
})
