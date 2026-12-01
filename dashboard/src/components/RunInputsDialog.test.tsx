// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { ApiError } from '../hooks/apiClient'
import type { EffectiveInputsResponse } from '../types/inputs'
import RunInputsDialog from './RunInputsDialog'

vi.unmock('./ux/DialogLayer')

const apiMock = vi.hoisted(() => ({
  getTestInputs: vi.fn(),
  updateTestGroupParameters: vi.fn(),
  listDataPools: vi.fn(),
  listProjectLiveTables: vi.fn(),
  getDataPool: vi.fn(),
}))

const confirmActionMock = vi.hoisted(() => vi.fn())

vi.mock('../hooks/useApi', () => ({
  useApi: () => apiMock,
}))

vi.mock('./ux/confirmAction', () => ({
  confirmAction: (...args: unknown[]) => confirmActionMock(...args),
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
  default: (props: { onChange: (delta: Record<string, unknown>) => void }) => (
    <div data-testid="mock-parameter-form">
      <button type="button" onClick={() => props.onChange({ selection: 'unique' })}>
        stub change
      </button>
      <button type="button" onClick={() => props.onChange({ selection: 'random', auto_allocate: false })}>
        stub auto off
      </button>
    </div>
  ),
}))

describe('RunInputsDialog', () => {
  let container: HTMLDivElement
  let root: Root

  const flush = async () => {
    await act(async () => {
      await Promise.resolve()
      await Promise.resolve()
    })
  }

  const editableInputs: EffectiveInputsResponse = {
    test_id: 'run-123',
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
            script: {
              name: 'user',
              type: 'list',
              values: ['[REDACTED]'],
              selection: 'sequential',
            },
            effective: {
              name: 'user',
              type: 'list',
              values: ['[REDACTED]'],
              selection: 'sequential',
            },
          },
          {
            name: 'region',
            effective: {
              name: 'region',
              type: 'list',
              values: ['us-east'],
              selection: 'sequential',
            },
          },
        ],
      },
    ],
  }

  const editUserSelection = async () => {
    const dialog = document.body.querySelector('.run-inputs-dialog') as HTMLElement
    const editBtn = dialog.querySelector('button[aria-label="Edit user"]') as HTMLButtonElement
    await act(async () => {
      editBtn.focus()
      editBtn.click()
    })
    const dialogs = [...document.body.querySelectorAll('[role="dialog"]')] as HTMLElement[]
    const overrideDialog = dialogs.find(node => !node.classList.contains('run-inputs-dialog'))!
    const stubBtn = [...overrideDialog.querySelectorAll('button')].find(btn => btn.textContent === 'stub change')!
    await act(async () => {
      stubBtn.click()
    })
    const applyBtn = [...overrideDialog.querySelectorAll('button')].find(btn => btn.textContent === 'Apply')!
    await act(async () => {
      applyBtn.click()
    })
  }

  beforeEach(() => {
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
    apiMock.getTestInputs.mockResolvedValue(editableInputs)
    apiMock.updateTestGroupParameters.mockResolvedValue({
      test_id: 'run-123',
      group: 'Buyers',
      revision: 'rev-2',
      changed: ['user.selection'],
    })
    apiMock.listDataPools.mockResolvedValue([])
    apiMock.listProjectLiveTables.mockResolvedValue([])
    apiMock.getDataPool.mockResolvedValue({ rows: [], total: 0 })
    confirmActionMock.mockResolvedValue(true)
  })

  afterEach(async () => {
    await act(async () => {
      root.unmount()
    })
    container.remove()
    document.querySelectorAll('.ux-dialog-layer').forEach(node => node.remove())
    vi.clearAllMocks()
  })

  it("saves sparse edits as the full parameter list with the group's revision", async () => {
    const onSaved = vi.fn()
    await act(async () => {
      root.render(
        <RunInputsDialog
          testId="run-123"
          canManage
          onClose={vi.fn()}
          onSaved={onSaved}
        />,
      )
    })
    await flush()

    await editUserSelection()

    const dialog = document.body.querySelector('.run-inputs-dialog') as HTMLElement
    const saveBtn = [...dialog.querySelectorAll('button')].find(btn => btn.textContent === 'Save to run') as HTMLButtonElement
    await act(async () => {
      saveBtn.click()
    })
    await flush()

    expect(apiMock.updateTestGroupParameters).toHaveBeenCalledTimes(1)
    expect(apiMock.updateTestGroupParameters).toHaveBeenCalledWith(
      'run-123',
      'Buyers',
      {
        parameters: [
          expect.objectContaining({
            name: 'user',
            type: 'list',
            values: ['[REDACTED]'],
            selection: 'unique',
          }),
          expect.objectContaining({
            name: 'region',
            type: 'list',
            values: ['us-east'],
            selection: 'sequential',
          }),
        ],
        expected_revision: 'rev-1',
      },
    )
    expect(onSaved).toHaveBeenCalledWith({
      groups: ['Buyers'],
      changed: ['user.selection'],
    })
  })

  it('409 keeps edits and offers reload', async () => {
    apiMock.updateTestGroupParameters.mockRejectedValueOnce(new ApiError('conflict', 409))

    await act(async () => {
      root.render(
        <RunInputsDialog
          testId="run-123"
          canManage
          onClose={vi.fn()}
          onSaved={vi.fn()}
        />,
      )
    })
    await flush()

    await editUserSelection()

    const dialog = document.body.querySelector('.run-inputs-dialog') as HTMLElement
    const saveBtn = [...dialog.querySelectorAll('button')].find(btn => btn.textContent === 'Save to run') as HTMLButtonElement
    await act(async () => {
      saveBtn.click()
    })
    await flush()

    expect(dialog.textContent).toContain('Inputs changed in another session')
    const reloadBtn = [...dialog.querySelectorAll('button')].find(btn => btn.textContent === 'Reload inputs') as HTMLButtonElement
    expect(reloadBtn).toBeDefined()

    const userRow = [...dialog.querySelectorAll('tr')].find(row => row.querySelector('code')?.textContent === 'user')!
    expect(userRow.textContent).toContain('This run')

    await act(async () => {
      reloadBtn.click()
    })
    await flush()
    expect(apiMock.getTestInputs).toHaveBeenCalledTimes(3)
    expect(dialog.textContent).not.toContain('Inputs changed in another session')
  })

  it('read-only run shows data and no save', async () => {
    apiMock.getTestInputs.mockResolvedValue({
      ...editableInputs,
      status: 'running',
      editable: false,
      snapshot: false,
    })

    await act(async () => {
      root.render(
        <RunInputsDialog
          testId="run-123"
          canManage
          onClose={vi.fn()}
          onSaved={vi.fn()}
        />,
      )
    })
    await flush()

    const dialog = document.body.querySelector('.run-inputs-dialog') as HTMLElement
    expect(dialog.textContent).toContain('Read-only: the run has already started.')
    expect(dialog.textContent).toContain('Data bindings are fixed when a run is created.')
    expect([...dialog.querySelectorAll('button')].find(btn => btn.textContent === 'Save to run')).toBeUndefined()
    expect(dialog.querySelector('button[aria-label="Edit user"]')).toBeNull()
  })

  it('closing with unsaved edits asks first', async () => {
    const onClose = vi.fn()
    confirmActionMock.mockResolvedValueOnce(false)

    await act(async () => {
      root.render(
        <RunInputsDialog
          testId="run-123"
          canManage
          onClose={onClose}
          onSaved={vi.fn()}
        />,
      )
    })
    await flush()

    await editUserSelection()

    const dialog = document.body.querySelector('.run-inputs-dialog') as HTMLElement
    const closeBtn = [...dialog.querySelectorAll('button')].find(btn => btn.textContent === 'Close') as HTMLButtonElement
    await act(async () => {
      closeBtn.click()
    })
    await flush()

    expect(confirmActionMock).toHaveBeenCalledWith(
      "Discard unsaved changes to this run's inputs?",
      {
        title: 'Discard changes',
        confirmLabel: 'Discard',
        destructive: true,
      },
    )
    expect(onClose).not.toHaveBeenCalled()

    confirmActionMock.mockResolvedValueOnce(true)
    await act(async () => {
      closeBtn.click()
    })
    await flush()
    expect(onClose).toHaveBeenCalledTimes(1)
  })

  it('Escape closes only the override dialog when it is open', async () => {
    const onClose = vi.fn()
    await act(async () => {
      root.render(
        <RunInputsDialog
          testId="run-123"
          canManage
          onClose={onClose}
          onSaved={vi.fn()}
        />,
      )
    })
    await flush()

    const dialog = document.body.querySelector('.run-inputs-dialog') as HTMLElement
    const editBtn = dialog.querySelector('button[aria-label="Edit user"]') as HTMLButtonElement
    await act(async () => {
      editBtn.focus()
      editBtn.click()
    })

    expect(document.body.querySelectorAll('[role="dialog"]')).toHaveLength(2)

    await act(async () => {
      document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
    })

    const remainingDialogs = [...document.body.querySelectorAll('[role="dialog"]')]
    expect(remainingDialogs).toHaveLength(1)
    expect(remainingDialogs[0].classList.contains('run-inputs-dialog')).toBe(true)
    expect(document.activeElement).toBe(editBtn)
    expect(onClose).not.toHaveBeenCalled()
  })

  it('marks the dialog read-only when any group is missing a revision', async () => {
    apiMock.getTestInputs.mockResolvedValue({
      ...editableInputs,
      groups: [
        editableInputs.groups[0],
        {
          ...editableInputs.groups[0],
          group_index: 1,
          name: 'Sellers',
          revision: '',
        },
      ],
    })

    await act(async () => {
      root.render(
        <RunInputsDialog
          testId="run-123"
          canManage
          onClose={vi.fn()}
          onSaved={vi.fn()}
        />,
      )
    })

    const dialog = document.body.querySelector('.run-inputs-dialog') as HTMLElement
    expect(dialog.textContent).toContain('inputs cannot be edited for this run.')
    expect([...dialog.querySelectorAll('button')].find(btn => btn.textContent === 'Save to run')).toBeUndefined()
  })

  it('clears the stale conflict banner when 409 reload returns non-editable inputs', async () => {
    apiMock.updateTestGroupParameters.mockRejectedValueOnce(new ApiError('Test is now running', 409))

    await act(async () => {
      root.render(
        <RunInputsDialog
          testId="run-123"
          canManage
          onClose={vi.fn()}
          onSaved={vi.fn()}
        />,
      )
    })

    const dialog = document.body.querySelector('.run-inputs-dialog') as HTMLElement
    const editBtn = dialog.querySelector('button[aria-label="Edit user"]') as HTMLButtonElement
    await act(async () => { editBtn.click() })
    const overrideDialog = document.body.querySelector('[data-testid="mock-parameter-form"]')?.closest('[role="dialog"]') as HTMLElement
    await act(async () => {
      [...overrideDialog.querySelectorAll('button')].find(btn => btn.textContent === 'stub change')?.click()
    })
    await act(async () => {
      [...overrideDialog.querySelectorAll('button')].find(btn => btn.textContent === 'Apply')?.click()
    })

    apiMock.getTestInputs.mockResolvedValueOnce({
      ...editableInputs,
      status: 'running',
      editable: false,
      snapshot: true,
    })

    const saveBtn = [...dialog.querySelectorAll('button')].find(btn => btn.textContent === 'Save to run') as HTMLButtonElement
    await act(async () => { saveBtn.click() })

    expect(dialog.querySelector('[role="alert"]')?.textContent).toContain('Test is now running')
    expect(dialog.textContent).not.toContain('Inputs changed in another session')
    expect([...dialog.querySelectorAll('button')].find(btn => btn.textContent === 'Reload inputs')).toBeUndefined()
  })

  it('reports partial save failure when a second group save rejects', async () => {
    apiMock.getTestInputs.mockResolvedValue({
      ...editableInputs,
      groups: [
        editableInputs.groups[0],
        {
          ...editableInputs.groups[0],
          group_index: 1,
          name: 'Sellers',
          revision: 'rev-2',
          parameters: [
            {
              name: 'token',
              script: { name: 'token', type: 'list', values: ['a'], selection: 'sequential' },
              effective: { name: 'token', type: 'list', values: ['a'], selection: 'sequential' },
              overridden_fields: {},
            },
          ],
        },
      ],
    })
    apiMock.updateTestGroupParameters
      .mockResolvedValueOnce({ ...editableInputs })
      .mockRejectedValueOnce(new Error('Second group failed'))

    await act(async () => {
      root.render(
        <RunInputsDialog
          testId="run-123"
          canManage
          onClose={vi.fn()}
          onSaved={vi.fn()}
        />,
      )
    })

    const dialog = document.body.querySelector('.run-inputs-dialog') as HTMLElement
    for (const label of ['Edit user', 'Edit token']) {
      const btn = dialog.querySelector(`button[aria-label="${label}"]`) as HTMLButtonElement
      await act(async () => { btn.click() })
      const overrideDialog = document.body.querySelector('[data-testid="mock-parameter-form"]')?.closest('[role="dialog"]') as HTMLElement
      await act(async () => {
        [...overrideDialog.querySelectorAll('button')].find(b => b.textContent === 'stub change')?.click()
      })
      await act(async () => {
        [...overrideDialog.querySelectorAll('button')].find(b => b.textContent === 'Apply')?.click()
      })
    }

    const saveBtn = [...dialog.querySelectorAll('button')].find(btn => btn.textContent === 'Save to run') as HTMLButtonElement
    await act(async () => { saveBtn.click() })

    expect(apiMock.updateTestGroupParameters).toHaveBeenCalledTimes(2)
    expect(dialog.querySelector('[role="alert"]')?.textContent).toContain('Second group failed')
  })

  it('includes explicit auto_allocate: false when saving an edited parameter', async () => {
    await act(async () => {
      root.render(
        <RunInputsDialog
          testId="run-123"
          canManage
          onClose={vi.fn()}
          onSaved={vi.fn()}
        />,
      )
    })

    const dialog = document.body.querySelector('.run-inputs-dialog') as HTMLElement
    const editBtn = dialog.querySelector('button[aria-label="Edit user"]') as HTMLButtonElement
    await act(async () => { editBtn.click() })
    const overrideDialog = document.body.querySelector('[data-testid="mock-parameter-form"]')?.closest('[role="dialog"]') as HTMLElement
    await act(async () => {
      [...overrideDialog.querySelectorAll('button')].find(btn => btn.textContent === 'stub auto off')?.click()
    })
    await act(async () => {
      [...overrideDialog.querySelectorAll('button')].find(btn => btn.textContent === 'Apply')?.click()
    })
    const saveBtn = [...dialog.querySelectorAll('button')].find(btn => btn.textContent === 'Save to run') as HTMLButtonElement
    await act(async () => { saveBtn.click() })

    expect(apiMock.updateTestGroupParameters).toHaveBeenCalledWith(
      'run-123',
      'Buyers',
      expect.objectContaining({
        expected_revision: 'rev-1',
        parameters: expect.arrayContaining([
          expect.objectContaining({
            name: 'user',
            selection: 'random',
            auto_allocate: false,
          }),
        ]),
      }),
    )
  })

  it('dialog renders under document.body', async () => {
    await act(async () => {
      root.render(
        <RunInputsDialog
          testId="run-123"
          canManage
          onClose={vi.fn()}
          onSaved={vi.fn()}
        />,
      )
    })
    await flush()

    expect(container.querySelector('[role="dialog"]')).toBeNull()
    const portalDialog = document.body.querySelector('.run-inputs-dialog[role="dialog"]')
    expect(portalDialog).not.toBeNull()
    expect(container.contains(portalDialog)).toBe(false)
  })
})
