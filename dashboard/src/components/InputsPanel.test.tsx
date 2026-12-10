// @vitest-environment jsdom
import { act, useState } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { ScenarioDataPoolBinding } from '../types/dataPools'
import type { EffectiveInputsResponse, GroupParameterOverrides } from '../types/inputs'
import type { StoredScript } from '../types/storedContent'
import InputsPanel from './InputsPanel'

const apiMock = vi.hoisted(() => ({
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
  default: (props: { onChange: (delta: Record<string, unknown>) => void; readOnlyFields?: string[] }) => (
    <div data-testid="mock-parameter-form" data-readonly-fields={(props.readOnlyFields || []).join(',')}>
      <button type="button" onClick={() => props.onChange({ selection: 'unique' })}>
        stub change
      </button>
    </div>
  ),
}))

describe('InputsPanel', () => {
  let container: HTMLDivElement
  let root: Root

  beforeEach(() => {
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
    apiMock.listDataPools.mockResolvedValue([
      {
        id: 'pool-1',
        name: 'Customers',
        columns: ['email', 'tier'],
        created_at: '',
        updated_at: '',
      },
    ])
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

  const baseEffective: EffectiveInputsResponse = {
    editable: true,
    groups: [
      {
        name: 'Buyers',
        group_index: 0,
        script_id: 's1',
        script_name: 'Checkout',
        data: [
          {
            alias: 'users',
            columns: ['email'],
            available_columns: ['email', 'tier'],
            source: 'data_pool',
            pool_id: 'pool-1',
            pool_name: 'Customers',
            replaces_script_source: true,
            layer: 'scenario',
            strategy: 'unique',
          },
          {
            alias: 'orders',
            columns: ['id'],
            source: 'missing',
            reads_each_iteration: true,
          },
        ],
        parameters: [
          {
            name: 'user',
            script: {
              name: 'user',
              type: 'list',
              values: ['alice', 'bob'],
              selection: 'sequential',
            },
            effective: {
              name: 'user',
              type: 'list',
              values: ['alice', 'bob'],
              selection: 'sequential',
            },
            overridden_fields: {},
          },
          {
            name: 'token',
            effective: {
              name: 'token',
              type: 'list',
              values: ['[REDACTED]'],
            },
          },
        ],
      },
    ],
  }

  const flush = async () => {
    await act(async () => {
      await Promise.resolve()
    })
  }

  it('lists data needs with source, badge and strategy, and truncates long values with title', async () => {
    const longValues = ['alpha'.repeat(30), 'beta'.repeat(30)]
    const effective: EffectiveInputsResponse = {
      editable: true,
      groups: [
        {
          ...baseEffective.groups[0],
          parameters: [
            { name: 'user', effective: { name: 'user', type: 'list', values: longValues } },
          ],
        },
      ],
    }

    await act(async () => {
      root.render(
        <InputsPanel
          projectId="proj-1"
          layer="scenario"
          inherited={effective}
          bindings={[]}
          parameterOverrides={{}}
          scripts={[]}
          capabilities={{ editBindings: true, tableChoices: ['snapshot', 'run', 'project'], editParameters: true }}
          canManageDataPools
          canImportRows
        />,
      )
    })
    await flush()

    const usersRow = [...container.querySelectorAll('tr')].find(row => row.textContent?.includes('users'))!
    expect(usersRow.textContent).toContain('Data pool · Customers')
    expect(usersRow.textContent).toContain('Overrides script data')
    expect(usersRow.textContent).toContain('Unique rows')

    const ordersRow = [...container.querySelectorAll('tr')].find(row => row.textContent?.includes('orders'))!
    expect(ordersRow.textContent).toContain('Missing — nothing supplies this alias')

    const valueCell = container.querySelector('td[data-label="Value"]') as HTMLTableCellElement
    expect(valueCell.textContent?.length).toBeLessThanOrEqual(120)
    expect(valueCell.textContent?.endsWith('…')).toBe(true)
    expect(valueCell.getAttribute('title')).toBe(longValues.join(', '))
  })

  it('shows a data pool the script links as coming from the script, with Override', async () => {
    const effective: EffectiveInputsResponse = {
      editable: true,
      groups: [{
        ...baseEffective.groups[0],
        data: [{ alias: 'users', columns: ['email'], available_columns: ['email'], source: 'data_pool', pool_id: 'pool-1', pool_name: 'Customers', layer: 'script', strategy: 'sequential' }],
      }],
    }
    await act(async () => {
      root.render(
        <InputsPanel
          projectId="proj-1"
          layer="scenario"
          inherited={effective}
          bindings={[]}
          parameterOverrides={{}}
          scripts={[]}
          capabilities={{ editBindings: true, tableChoices: ['snapshot', 'run', 'project'], editParameters: true }}
          canManageDataPools
          canImportRows
        />,
      )
    })
    await flush()
    const usersRow = [...container.querySelectorAll('tr')].find(row => row.textContent?.includes('users'))!
    expect(usersRow.textContent).toContain('From the script: data pool · Customers')
    expect(usersRow.querySelector('button[aria-label="Override users"]')?.textContent).toBe('Override')
  })

  it('names an override of a script\'s data pool in a run, where the server names the replaced dataset\'s type', async () => {
    // A run's inputs dialog passes no scripts, and the scenario's binding already replaces the link.
    const effective: EffectiveInputsResponse = {
      editable: true,
      groups: [{
        ...baseEffective.groups[0],
        data: [
          { alias: 'users', columns: ['email'], source: 'data_pool', pool_id: 'pool-1', pool_name: 'Customers', layer: 'scenario', strategy: 'sequential', replaces_script_source: true, replaced_source_type: 'data_pool' },
          { alias: 'orders', columns: ['id'], source: 'data_pool', pool_id: 'pool-1', pool_name: 'Customers', layer: 'scenario', strategy: 'sequential', replaces_script_source: true, replaced_source_type: 'csv' },
        ],
      }],
    }
    await act(async () => {
      root.render(
        <InputsPanel
          projectId="proj-1"
          layer="run"
          inherited={effective}
          bindings={[]}
          parameterOverrides={{}}
          scripts={[]}
          capabilities={{ editBindings: true, tableChoices: ['snapshot', 'run', 'project'], editParameters: true }}
          canManageDataPools
          canImportRows
        />,
      )
    })
    await flush()
    const rowFor = (alias: string) => [...container.querySelectorAll('tbody tr')].find(row => row.querySelector('td[data-label="Alias"] code')?.textContent === alias)!
    expect(rowFor('users').textContent).toContain("Overrides the script's data pool")
    expect(rowFor('orders').textContent).toContain('Overrides script data')
  })

  it('names a binding that replaces a script\'s linked data pool, and a plain dataset generically', async () => {
    const effective: EffectiveInputsResponse = {
      editable: true,
      groups: [{
        ...baseEffective.groups[0],
        data: [
          { alias: 'users', columns: ['email'], available_columns: ['email'], source: 'data_pool', pool_id: 'pool-1', pool_name: 'Customers', layer: 'script', strategy: 'sequential' },
          { alias: 'orders', columns: ['id'], available_columns: ['id'], source: 'script', strategy: 'sequential' },
        ],
      }],
    }
    const bindings: ScenarioDataPoolBinding[] = [
      { pool_id: 'pool-1', alias: 'users', access_mode: 'read_only', selection_strategy: 'sequential' },
      { pool_id: 'pool-1', alias: 'orders', access_mode: 'read_only', selection_strategy: 'sequential' },
    ]
    await act(async () => {
      root.render(
        <InputsPanel
          projectId="proj-1"
          layer="scenario"
          inherited={effective}
          bindings={bindings}
          parameterOverrides={{}}
          scripts={[]}
          capabilities={{ editBindings: true, tableChoices: ['snapshot', 'run', 'project'], editParameters: true }}
          canManageDataPools
          canImportRows
        />,
      )
    })
    await flush()
    const rowFor = (alias: string) => [...container.querySelectorAll('tbody tr')].find(row => row.querySelector('td[data-label="Alias"] code')?.textContent === alias)!
    expect(rowFor('users').textContent).toContain("Overrides the script's data pool")
    expect(rowFor('users').textContent).not.toContain('Overrides script data')
    expect(rowFor('orders').textContent).toContain('Overrides script data')
  })

  it('shows provenance chips per parameter', async () => {
    const effective: EffectiveInputsResponse = {
      editable: true,
      groups: [
        {
          ...baseEffective.groups[0],
          parameters: [
            {
              name: 'user',
              effective: { name: 'user', type: 'list', values: ['alice'], selection: 'random' },
              overridden_fields: { selection: 'scenario' },
            },
            {
              name: 'plain',
              effective: { name: 'plain', type: 'list', values: ['x'] },
            },
          ],
        },
      ],
    }

    await act(async () => {
      root.render(
        <InputsPanel
          projectId="proj-1"
          layer="plan_entry"
          inherited={effective}
          bindings={[]}
          parameterOverrides={{ Buyers: { user: { update: 'once' } } }}
          scripts={[]}
          capabilities={{ editBindings: false, tableChoices: ['snapshot'], editParameters: false }}
          canManageDataPools={false}
          canImportRows={false}
        />,
      )
    })
    await flush()

    const userRow = [...container.querySelectorAll('tr')].find(row => row.querySelector('code')?.textContent === 'user')!
    const userChip = userRow.querySelector('.inputs-chip')!
    expect(userChip.textContent).toBe('Plan entry')
    expect(userChip.getAttribute('title')).toBe('selection: Scenario; update: Plan entry')

    const plainRow = [...container.querySelectorAll('tr')].find(row => row.querySelector('code')?.textContent === 'plain')!
    expect(plainRow.querySelector('.inputs-chip')?.textContent).toBe('Script')
  })

  it('Edit applies a sparse patch and Reset removes it', async () => {
    const onOverrides = vi.fn()
    const props = {
      projectId: 'proj-1',
      layer: 'scenario' as const,
      inherited: baseEffective,
      bindings: [] as ScenarioDataPoolBinding[],
      parameterOverrides: {} as GroupParameterOverrides,
      onParameterOverridesChange: onOverrides,
      scripts: [] as StoredScript[],
      capabilities: { editBindings: true, tableChoices: ['snapshot', 'run', 'project'] as ('snapshot' | 'run' | 'project')[], editParameters: true },
      canManageDataPools: true,
      canImportRows: true,
    }

    await act(async () => {
      root.render(<InputsPanel {...props} />)
    })
    await flush()

    const editBtn = container.querySelector('button[aria-label="Edit user"]') as HTMLButtonElement
    await act(async () => {
      editBtn.click()
    })

    const dialog = document.querySelector('[role="dialog"]') as HTMLElement
    expect(dialog).not.toBeNull()
    expect(dialog.textContent).toContain('user — Buyers')

    const stubBtn = [...dialog.querySelectorAll('button')].find(btn => btn.textContent === 'stub change')!
    await act(async () => {
      stubBtn.click()
    })

    const applyBtn = [...dialog.querySelectorAll('button')].find(btn => btn.textContent === 'Apply')!
    await act(async () => {
      applyBtn.click()
    })
    expect(onOverrides).toHaveBeenCalledWith({ Buyers: { user: { selection: 'unique' } } })

    await act(async () => {
      root.render(<InputsPanel {...props} parameterOverrides={{ Buyers: { user: { selection: 'unique' } } }} />)
    })
    const resetBtn = container.querySelector('button[aria-label="Reset user"]') as HTMLButtonElement
    await act(async () => {
      resetBtn.click()
    })
    expect(onOverrides).toHaveBeenLastCalledWith({})
  })

  it('Reset to inherited inside the dialog clears draft fields and marks values readOnly for redacted credentials', async () => {
    await act(async () => {
      root.render(
        <InputsPanel
          projectId="proj-1"
          layer="scenario"
          inherited={baseEffective}
          bindings={[]}
          parameterOverrides={{ Buyers: { token: { selection: 'unique' } } }}
          scripts={[]}
          capabilities={{ editBindings: true, tableChoices: ['snapshot'], editParameters: true }}
          canManageDataPools={false}
          canImportRows={false}
        />,
      )
    })
    await flush()

    await act(async () => {
      ;(container.querySelector('button[aria-label="Edit token"]') as HTMLButtonElement).click()
    })

    const form = document.querySelector('[data-testid="mock-parameter-form"]') as HTMLElement
    expect(form.getAttribute('data-readonly-fields')).toBe('data_source,column,values')

    const resetInsideBtn = [...document.querySelectorAll('[role="dialog"] button')].find(
      btn => btn.textContent === 'Reset to inherited',
    ) as HTMLButtonElement
    expect(resetInsideBtn.disabled).toBe(false)
    await act(async () => {
      resetInsideBtn.click()
    })
    expect(document.querySelector('[role="dialog"]')).not.toBeNull()
    expect(resetInsideBtn.disabled).toBe(true)
  })

  it('scenario layer opens the dialog with dataset and column locked', async () => {
    await act(async () => {
      root.render(
        <InputsPanel
          projectId="proj-1"
          layer="scenario"
          inherited={baseEffective}
          bindings={[]}
          parameterOverrides={{}}
          scripts={[]}
          capabilities={{ editBindings: false, tableChoices: [], editParameters: true }}
          canManageDataPools={false}
          canImportRows={false}
        />,
      )
    })
    await flush()
    await act(async () => {
      ;(container.querySelector('button[aria-label="Edit user"]') as HTMLButtonElement).click()
    })
    const form = document.querySelector('[data-testid="mock-parameter-form"]') as HTMLElement
    expect(form.getAttribute('data-readonly-fields')).toBe('data_source,column')
  })

  it('run layer keeps dataset and column editable', async () => {
    await act(async () => {
      root.render(
        <InputsPanel
          projectId="proj-1"
          layer="run"
          inherited={baseEffective}
          bindings={[]}
          parameterOverrides={{}}
          scripts={[]}
          capabilities={{ editBindings: false, tableChoices: [], editParameters: true }}
          canManageDataPools={false}
          canImportRows={false}
        />,
      )
    })
    await flush()
    await act(async () => {
      ;(container.querySelector('button[aria-label="Edit user"]') as HTMLButtonElement).click()
    })
    const form = document.querySelector('[data-testid="mock-parameter-form"]') as HTMLElement
    expect(form.getAttribute('data-readonly-fields')).toBe('')
  })

  it('parameters mode hides data and bindings, and keeps parameter findings', async () => {
    const onOpenData = vi.fn()
    await act(async () => {
      root.render(
        <InputsPanel
          projectId="proj-1"
          layer="scenario"
          sections="parameters"
          onOpenData={onOpenData}
          inherited={baseEffective}
          bindings={[{ pool_id: '', alias: 'queue', scope: 'project', project_table_id: 'table-1', access_mode: 'live', selection_strategy: 'next' }]}
          parameterOverrides={{ Buyers: { user: { selection: 'unique' } }, Ghosts: { user: { selection: 'unique' } } }}
          scripts={[]}
          capabilities={{ editBindings: false, tableChoices: [], editParameters: true }}
          canManageDataPools={false}
          canImportRows={false}
          issues={[
            { severity: 'error', code: 'binding_missing_column', group: 'Buyers', alias: 'nowhere', message: 'Alias nowhere lacks a column.' },
            { severity: 'warning', code: 'unknown_group', group: 'Ghosts', message: 'Ghosts is not a group.' },
            { severity: 'warning', code: 'parameter_policy', group: 'Buyers', parameter: 'user', message: 'User selection is unusual.' },
            { severity: 'error', code: 'binding_missing_column', group: 'Buyers', alias: 'users', parameter: 'user', message: 'Column email is missing from users.' },
          ]}
        />,
      )
    })
    await flush()
    expect(container.querySelector('.inputs-panel-intro')?.textContent).toBe(
      "Adjust each group's parameters for this scenario. Runs, schedules and plan entries of the scenario start from these.",
    )
    expect(container.querySelector('.inputs-bindings')).toBeNull()
    expect(container.textContent).not.toContain('Columns needed')
    expect(container.textContent).not.toContain('Alias nowhere lacks a column.')
    expect(container.textContent).toContain('Overrides for “Ghosts” are not applied')
    expect(container.textContent).toContain('User selection is unusual.')
    const dataFinding = Array.from(container.querySelectorAll('.inputs-issue')).find(el => el.textContent?.includes('Column email is missing from users.'))
    const openData = Array.from(dataFinding?.querySelectorAll('button') ?? []).find(button => button.textContent === 'Open Data')
    expect(openData).toBeTruthy()
    await act(async () => { openData?.click() })
    expect(onOpenData).toHaveBeenCalledTimes(1)
    const policyFinding = Array.from(container.querySelectorAll('.inputs-issue')).find(el => el.textContent?.includes('User selection is unusual.'))
    expect(policyFinding?.querySelector('button')).toBeNull()
    expect(container.querySelector('button[aria-label="Edit user"]')?.getAttribute('data-scenario-field')).toBe('run.parameter_overrides')
    const summary = container.querySelector('details.inputs-group summary small')?.textContent || ''
    expect(summary).not.toContain('data source')
    expect(summary).toMatch(/parameters? · 1 overridden$/)
    expect(apiMock.listDataPools).not.toHaveBeenCalled()
    expect(apiMock.listProjectLiveTables).not.toHaveBeenCalled()
  })

  it('points unfixable override notices to Run settings when parameters are not editable here', async () => {
    const onEditParameters = vi.fn()
    await act(async () => {
      root.render(
        <InputsPanel
          projectId="proj-1"
          layer="scenario"
          inherited={baseEffective}
          bindings={[]}
          parameterOverrides={{ Buyers: { gone: { selection: 'unique' } }, Ghosts: { user: { selection: 'unique' } } }}
          scripts={[]}
          capabilities={{ editBindings: true, tableChoices: ['snapshot'], editParameters: false }}
          onEditParameters={onEditParameters}
          canManageDataPools={false}
          canImportRows={false}
        />,
      )
    })
    await flush()
    const jumps = Array.from(container.querySelectorAll('button')).filter(button => button.textContent === 'Edit in Run settings')
    expect(jumps).toHaveLength(2)
    expect(container.querySelector('button[aria-label="Remove override for gone"]')).toBeNull()
    await act(async () => { jumps[0].click() })
    expect(onEditParameters).toHaveBeenCalledTimes(1)
  })

  it('default mode is unchanged for plan entry and run', async () => {
    await act(async () => {
      root.render(
        <InputsPanel
          projectId="proj-1"
          layer="plan_entry"
          inherited={baseEffective}
          bindings={[]}
          parameterOverrides={{}}
          scripts={[]}
          capabilities={{ editBindings: true, tableChoices: ['snapshot'], editParameters: true }}
          canManageDataPools={false}
          canImportRows={false}
        />,
      )
    })
    await flush()
    expect(container.querySelector('.inputs-bindings')).not.toBeNull()
    expect(container.textContent).toContain('Columns needed')
    expect(container.querySelector('details.inputs-group summary small')?.textContent).toContain('data source')
  })

  it('Bind adds a binding for the alias', async () => {
    const onBindingsChange = vi.fn()
    await act(async () => {
      root.render(
        <InputsPanel
          projectId="proj-1"
          layer="scenario"
          inherited={baseEffective}
          bindings={[]}
          onBindingsChange={onBindingsChange}
          parameterOverrides={{}}
          scripts={[]}
          capabilities={{ editBindings: true, tableChoices: ['snapshot', 'run', 'project'], editParameters: true }}
          canManageDataPools
          canImportRows
        />,
      )
    })
    await flush()

    await act(async () => {
      ;(container.querySelector('button[aria-label="Bind orders"]') as HTMLButtonElement).click()
    })

    expect(onBindingsChange).toHaveBeenCalledTimes(1)
    const arg = onBindingsChange.mock.calls[0][0] as ScenarioDataPoolBinding[]
    expect(arg[arg.length - 1]).toEqual({
      pool_id: '',
      alias: 'orders',
      access_mode: 'read_only',
      selection_strategy: 'sequential',
    })
    expect(container.querySelector('.sr-only[role="status"]')?.textContent).toBe('Binding added for orders.')
  })

  it('Bind adds a run-scoped live table binding when table steps use the alias', async () => {
    const onBindingsChange = vi.fn()
    const tableEffective: EffectiveInputsResponse = {
      editable: true,
      groups: [
        {
          name: 'Workers',
          group_index: 0,
          script_id: 's-jobs',
          script_name: 'JobsScript',
          data: [
            {
              alias: 'jobs',
              columns: ['order_id'],
              source: 'missing',
              uses_table_steps: true,
            },
          ],
          parameters: [],
        },
      ],
    }
    const jobScript: StoredScript = {
      id: 's-jobs',
      name: 'JobsScript',
      protocol: 'http',
      version: '1',
      created_at: '',
      script: {
        name: 'JobsScript',
        version: '1',
        protocol: 'http',
        config: { base_url: '' },
        actions: [
          {
            name: 'push_job',
            type: 'live_table',
            target: '',
            params: {
              alias: 'jobs',
              operation: 'push',
              values: { order_id: '1001' },
            },
          },
        ],
      },
    }
    await act(async () => {
      root.render(
        <InputsPanel
          projectId="proj-1"
          layer="scenario"
          inherited={tableEffective}
          bindings={[]}
          onBindingsChange={onBindingsChange}
          parameterOverrides={{}}
          scripts={[jobScript]}
          capabilities={{ editBindings: true, tableChoices: ['snapshot', 'run', 'project'], editParameters: true }}
          canManageDataPools
          canImportRows
        />,
      )
    })
    await flush()

    await act(async () => {
      ;(container.querySelector('button[aria-label="Bind jobs"]') as HTMLButtonElement).click()
    })

    expect(onBindingsChange).toHaveBeenCalledTimes(1)
    const arg = onBindingsChange.mock.calls[0][0] as ScenarioDataPoolBinding[]
    expect(arg[arg.length - 1]).toMatchObject({
      pool_id: '',
      alias: 'jobs',
      access_mode: 'live',
      scope: 'run',
      selection_strategy: 'manual',
      live_options: {
        profile: 'native_queue',
        seed_policy: 'empty',
        columns: ['order_id'],
      },
    })
  })

  it('read-only capabilities render no actions', async () => {
    await act(async () => {
      root.render(
        <InputsPanel
          layer="run"
          inherited={baseEffective}
          bindings={[]}
          parameterOverrides={{}}
          scripts={[]}
          capabilities={{ editBindings: false, tableChoices: [], editParameters: false }}
          canManageDataPools={false}
          canImportRows={false}
        />,
      )
    })
    await flush()

    expect(container.querySelector('button[aria-label^="Edit "]')).toBeNull()
    expect(container.querySelector('button[aria-label^="Reset "]')).toBeNull()
    expect(container.querySelector('button[aria-label^="Bind "]')).toBeNull()
    expect(container.textContent).toContain('Data bindings are fixed when a run is created. To use different data, revise the run.')
  })

  it('loading and empty states', async () => {
    await act(async () => {
      root.render(
        <InputsPanel
          layer="scenario"
          inheritedLoading
          bindings={[]}
          parameterOverrides={{}}
          scripts={[]}
          capabilities={{ editBindings: false, tableChoices: [], editParameters: false }}
          canManageDataPools={false}
          canImportRows={false}
        />,
      )
    })
    expect(container.textContent).toContain('Loading inputs…')

    await act(async () => {
      root.render(
        <InputsPanel
          layer="scenario"
          inherited={{ editable: true, groups: [] }}
          bindings={[]}
          parameterOverrides={{}}
          scripts={[]}
          capabilities={{ editBindings: false, tableChoices: [], editParameters: false }}
          canManageDataPools={false}
          canImportRows={false}
        />,
      )
    })
    expect(container.textContent).toContain('No groups yet.')
  })

  it('stale override is listed with a remove action and unknown group shows notice', async () => {
    const onOverrides = vi.fn()
    await act(async () => {
      root.render(
        <InputsPanel
          projectId="proj-1"
          layer="plan_entry"
          inherited={baseEffective}
          bindings={[]}
          parameterOverrides={{
            Buyers: { gone: { selection: 'unique' } },
            Ghost: { user: { selection: 'random' } },
          }}
          onParameterOverridesChange={onOverrides}
          scripts={[]}
          capabilities={{ editBindings: true, tableChoices: ['snapshot'], editParameters: true }}
          canManageDataPools={false}
          canImportRows={false}
        />,
      )
    })
    await flush()

    expect(container.textContent).toContain('the script no longer defines that parameter')
    expect(container.textContent).toContain('Overrides for “Ghost” are not applied: this scenario has no group of that name.')

    await act(async () => {
      ;(container.querySelector('button[aria-label="Remove override for gone"]') as HTMLButtonElement).click()
    })
    expect(onOverrides).toHaveBeenLastCalledWith({ Ghost: { user: { selection: 'random' } } })

    const removeGroupBtn = [...container.querySelectorAll('button')].find(btn => btn.textContent === 'Remove overrides')!
    await act(async () => {
      removeGroupBtn.click()
    })
    expect(onOverrides).toHaveBeenLastCalledWith({ Buyers: { gone: { selection: 'unique' } } })
  })

  it('places issues on their rows and deduplicates unknown_parameter when stale line shows it', async () => {
    await act(async () => {
      root.render(
        <InputsPanel
          projectId="proj-1"
          layer="scenario"
          inherited={baseEffective}
          bindings={[]}
          parameterOverrides={{ Buyers: { gone: { selection: 'unique' } } }}
          scripts={[]}
          issues={[
            {
              severity: 'error',
              code: 'invalid_value',
              group: 'Buyers',
              parameter: 'user',
              message: 'selection must be sequential, random, or unique',
            },
            {
              severity: 'warning',
              code: 'binding_missing_column',
              group: 'Buyers',
              alias: 'users',
              message: 'users has no column "email", which the script reads as {{data.users.email}}.',
            },
            {
              severity: 'error',
              code: 'unknown_group',
              message: '"Ghost" is not a group of this scenario.',
            },
            {
              severity: 'warning',
              code: 'unknown_parameter',
              group: 'Buyers',
              parameter: 'gone',
              message: 'Override for "gone" is not applied: the script no longer defines that parameter.',
            },
          ]}
          capabilities={{ editBindings: true, tableChoices: ['snapshot', 'run', 'project'], editParameters: true }}
          canManageDataPools
          canImportRows
        />,
      )
    })
    await flush()

    const userMsgRow = [...container.querySelectorAll('tr.inputs-row-messages')].find(
      row => row.textContent?.includes('selection must be sequential, random, or unique'),
    )!
    expect(userMsgRow.querySelector('[role="alert"]')?.textContent).toBe('selection must be sequential, random, or unique')

    const usersMsgRow = [...container.querySelectorAll('tr.inputs-row-messages')].find(
      row => row.textContent?.includes('users has no column "email"'),
    )!
    expect(usersMsgRow.querySelector('[role="status"]')?.textContent).toContain('users has no column "email"')

    const notices = [...container.querySelectorAll('.ux-notice')].map(el => el.textContent)
    expect(notices.some(text => text?.includes('"Ghost" is not a group of this scenario.'))).toBe(true)
    expect(notices.some(text => text?.includes('Override for "gone"'))).toBe(false)
  })

  it('focus returns to Edit after closing the override dialog', async () => {
    await act(async () => {
      root.render(
        <InputsPanel
          projectId="proj-1"
          layer="scenario"
          inherited={baseEffective}
          bindings={[]}
          parameterOverrides={{}}
          scripts={[]}
          capabilities={{ editBindings: true, tableChoices: ['snapshot', 'run', 'project'], editParameters: true }}
          canManageDataPools
          canImportRows
        />,
      )
    })
    await flush()

    const editBtn = container.querySelector('button[aria-label="Edit user"]') as HTMLButtonElement
    await act(async () => {
      editBtn.click()
    })
    expect(document.querySelector('[role="dialog"]')).not.toBeNull()

    await act(async () => {
      document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
    })
    expect(document.querySelector('[role="dialog"]')).toBeNull()
    expect(document.activeElement).toBe(container.querySelector('button[aria-label="Edit user"]'))
  })

  it('announces apply and reset', async () => {
    function Harness() {
      const [overrides, setOverrides] = useState<GroupParameterOverrides>({})
      return (
        <InputsPanel
          projectId="proj-1"
          layer="scenario"
          inherited={baseEffective}
          bindings={[]}
          parameterOverrides={overrides}
          onParameterOverridesChange={setOverrides}
          scripts={[]}
          capabilities={{ editBindings: true, tableChoices: ['snapshot', 'run', 'project'], editParameters: true }}
          canManageDataPools
          canImportRows
        />
      )
    }

    await act(async () => {
      root.render(<Harness />)
    })
    await flush()

    await act(async () => {
      ;(container.querySelector('button[aria-label="Edit user"]') as HTMLButtonElement).click()
    })
    await act(async () => {
      ;([...document.querySelectorAll('[role="dialog"] button')].find(btn => btn.textContent === 'stub change') as HTMLButtonElement).click()
    })
    await act(async () => {
      ;([...document.querySelectorAll('[role="dialog"] button')].find(btn => btn.textContent === 'Apply') as HTMLButtonElement).click()
    })
    expect(container.querySelector('.sr-only[role="status"]')?.textContent).toBe('user overridden for scenario.')

    await act(async () => {
      ;(container.querySelector('button[aria-label="Reset user"]') as HTMLButtonElement).click()
    })
    expect(container.querySelector('.sr-only[role="status"]')?.textContent).toBe('user reset.')
  })

  it('cells carry labels for the narrow layout', async () => {
    await act(async () => {
      root.render(
        <InputsPanel
          projectId="proj-1"
          layer="scenario"
          inherited={baseEffective}
          bindings={[]}
          parameterOverrides={{}}
          scripts={[]}
          capabilities={{ editBindings: true, tableChoices: ['snapshot'], editParameters: true }}
          canManageDataPools
          canImportRows
        />,
      )
    })
    await flush()

    const paramsHeading = [...container.querySelectorAll('h5')].find(h => h.textContent === 'Parameters')!
    const paramsTable = container.querySelector(`table[aria-labelledby="${paramsHeading.id}"]`) as HTMLTableElement
    const firstParamRow = paramsTable.querySelector('tbody tr')!
    const dataLabels = [...firstParamRow.querySelectorAll('td')].map(td => td.getAttribute('data-label'))
    expect(dataLabels).toEqual(['Parameter', 'Type', 'Value', 'Set by', null])
  })

  it('keeps details open state and focus restoration independent for duplicate group names', async () => {
    const duplicateGroupsResponse: EffectiveInputsResponse = {
      editable: true,
      fingerprint: 'dup-fp',
      issues: [],
      groups: [
        {
          name: 'Duplicate',
          group_index: 0,
          script_id: 's1',
          script_name: 'One',
          data: [],
          parameters: [
            { name: 'user', effective: { name: 'user', type: 'list', values: ['alice'], selection: 'sequential' } },
          ],
        },
        {
          name: 'Duplicate',
          group_index: 1,
          script_id: 's2',
          script_name: 'Two',
          data: [],
          parameters: [
            { name: 'user', effective: { name: 'user', type: 'list', values: ['bob'], selection: 'sequential' } },
          ],
        },
      ],
    }

    const consoleError = vi.spyOn(console, 'error').mockImplementation(() => {})
    try {
      await act(async () => {
        root.render(
          <InputsPanel
            projectId="proj-1"
            layer="scenario"
            inherited={duplicateGroupsResponse}
            bindings={[]}
            parameterOverrides={{}}
            scripts={[]}
            capabilities={{ editBindings: true, tableChoices: ['snapshot'], editParameters: true }}
            canManageDataPools
            canImportRows
          />,
        )
      })
      await flush()

      expect(consoleError.mock.calls.flat().join(' ')).not.toContain('same key')
      const details = [...container.querySelectorAll('details.inputs-group')] as HTMLDetailsElement[]
      expect(details).toHaveLength(2)
      expect(details[0].open).toBe(true)
      expect(details[1].open).toBe(true)

      await act(async () => {
        ;(details[0].querySelector('summary') as HTMLElement).click()
      })
      expect(details[0].open).toBe(false)
      expect(details[1].open).toBe(true)

      const editButtons = [...container.querySelectorAll('button[aria-label="Edit user"]')] as HTMLButtonElement[]
      expect(editButtons).toHaveLength(2)
      await act(async () => {
        editButtons[1].click()
      })
      expect(document.querySelector('[role="dialog"]')).not.toBeNull()

      await act(async () => {
        document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
      })
      expect(document.querySelector('[role="dialog"]')).toBeNull()
      expect(document.activeElement).toBe(editButtons[1])
    } finally {
      consoleError.mockRestore()
    }
  })

  it('formats live strategy labels, shows read-only parameter policy, shows plan_entry permission note, surfaces dataPools.error with Retry, and does not invent read on missing scripts', async () => {
    apiMock.listDataPools.mockRejectedValueOnce(new Error('Pool catalog offline'))
    const onBindingsChange = vi.fn()
    const effective: EffectiveInputsResponse = {
      editable: false,
      groups: [
        {
          name: 'Workers',
          group_index: 0,
          script_id: 's-missing',
          script_name: 'Workers',
          data: [
            {
              alias: 'jobs',
              columns: ['id'],
              source: 'live_table',
              strategy: 'pop',
              uses_table_steps: true,
            },
          ],
          parameters: [
            {
              name: 'acct',
              effective: {
                name: 'acct',
                type: 'file',
                data_source: 'accounts',
                column: 'email',
                selection: 'unique',
                update: 'once',
                on_exhaustion: 'error',
              },
            },
          ],
        },
      ],
    }

    await act(async () => {
      root.render(
        <InputsPanel
          projectId="proj-fail"
          layer="plan_entry"
          inherited={effective}
          bindings={[]}
          onBindingsChange={onBindingsChange}
          parameterOverrides={{}}
          scripts={[]}
          capabilities={{ editBindings: true, tableChoices: ['snapshot', 'run'], editParameters: false }}
          canManageDataPools={false}
          canImportRows={false}
        />,
      )
    })
    await flush()

    const jobsRow = [...container.querySelectorAll('tr')].find(row => row.textContent?.includes('jobs'))!
    expect(jobsRow.textContent).toContain('Remove next row')

    const valueCell = container.querySelector('td[data-label="Value"]') as HTMLTableCellElement
    expect(valueCell.textContent).toContain('accounts → email')
    expect(valueCell.textContent).toContain('Unique selection · Once per VUser · On exhaustion: Error')

    const poolNotice = container.querySelector('.inputs-bindings .ux-notice-error[role="alert"]')
    expect(poolNotice?.textContent).toContain('Pool catalog offline')

    await act(async () => {
      ;(container.querySelector('button[aria-label="Override jobs"]') as HTMLButtonElement).click()
    })
    const bound = onBindingsChange.mock.calls[0][0][0] as ScenarioDataPoolBinding
    expect(bound).toMatchObject({
      alias: 'jobs',
      access_mode: 'read_only',
      selection_strategy: 'sequential',
    })

    await act(async () => {
      root.render(
        <InputsPanel
          projectId="proj-fail"
          layer="plan_entry"
          inherited={effective}
          bindings={[]}
          parameterOverrides={{}}
          scripts={[]}
          capabilities={{ editBindings: false, tableChoices: ['snapshot'], editParameters: false }}
          canManageDataPools={false}
          canImportRows={false}
        />,
      )
    })
    await flush()
    expect(container.textContent).toContain('You do not have permission to change data bindings for this execution plan entry.')
  })

  it('deduplicates shared alias issues handled in another group row and identical panel notices', async () => {
    const sharedEffective: EffectiveInputsResponse = {
      editable: true,
      snapshot: false,
      groups: [
        {
          group_index: 0,
          name: 'Checkout buyers',
          script_id: 's1',
          script_name: 'Checkout',
          data: [{ alias: 'customers', columns: ['email'], source: 'data_pool', layer: 'scenario' }],
          parameters: [],
        },
        {
          group_index: 1,
          name: 'Search browsers',
          script_id: 's2',
          script_name: 'Search',
          data: [],
          parameters: [],
        },
        {
          group_index: 2,
          name: 'UX canary',
          script_id: 's3',
          script_name: 'Canary',
          data: [],
          parameters: [],
        },
      ],
      issues: [
        {
          severity: 'error',
          code: 'empty_pool',
          group: 'Checkout buyers',
          alias: 'customers',
          message: 'Data pool "Customers" has no rows.',
        },
        {
          severity: 'error',
          code: 'empty_pool',
          group: 'Search browsers',
          alias: 'customers',
          message: 'Data pool "Customers" has no rows.',
        },
        {
          severity: 'error',
          code: 'empty_pool',
          group: 'UX canary',
          alias: 'customers',
          message: 'Data pool "Customers" has no rows.',
        },
        {
          severity: 'warning',
          code: 'unbound_pool',
          group: 'Search browsers',
          alias: 'inventory',
          message: 'Alias "inventory" is not bound to any data pool.',
        },
        {
          severity: 'warning',
          code: 'unbound_pool',
          group: 'UX canary',
          alias: 'inventory',
          message: 'Alias "inventory" is not bound to any data pool.',
        },
      ],
    }

    await act(async () => {
      root.render(
        <InputsPanel
          projectId="proj-1"
          layer="scenario"
          inherited={sharedEffective}
          bindings={[]}
          parameterOverrides={{}}
          scripts={[]}
          capabilities={{ editBindings: true, tableChoices: ['snapshot', 'run'], editParameters: true }}
          canManageDataPools={false}
          canImportRows={false}
        />,
      )
    })
    await flush()

    const notices = [...container.querySelectorAll('.inputs-panel > .ux-notice')].map(el => el.textContent || '')
    // "customers" was already shown inside Checkout buyers' data row, so sibling groups do not emit top-level duplicates.
    expect(notices.filter(text => text.includes('Data pool "Customers" has no rows.'))).toHaveLength(0)
    // "inventory" is unbound across multiple groups that lack data rows; the top-level notice renders once, not per group.
    expect(notices.filter(text => text.includes('Alias "inventory" is not bound to any data pool.'))).toHaveLength(1)
  })

  it('keeps details.inputs-group open and scopes table containment inside .inputs-table-container across binding swaps', async () => {
    const effective: EffectiveInputsResponse = {
      editable: true,
      groups: [{
        ...baseEffective.groups[0],
        data: [
          { alias: 'users', columns: ['email'], available_columns: ['email'], source: 'data_pool', pool_id: 'pool-1', pool_name: 'Customers', layer: 'script', strategy: 'sequential' },
        ],
      }],
    }
    await act(async () => {
      root.render(
        <InputsPanel
          projectId="proj-1"
          layer="scenario"
          inherited={effective}
          bindings={[]}
          parameterOverrides={{}}
          scripts={[]}
          capabilities={{ editBindings: true, tableChoices: ['snapshot', 'run'], editParameters: true }}
          canManageDataPools={true}
          canImportRows={true}
        />,
      )
    })
    await flush()

    expect(container.querySelectorAll('.inputs-table-container > .inputs-table')).toHaveLength(2)
    expect((container.querySelector('details.inputs-group') as HTMLDetailsElement).open).toBe(true)

    await act(async () => {
      root.render(
        <InputsPanel
          projectId="proj-1"
          layer="scenario"
          inherited={effective}
          bindings={[{ alias: 'users', pool_id: 'pool-other', pool_name: 'Other accounts', access_mode: 'read_only', selection_strategy: 'sequential' }]}
          parameterOverrides={{}}
          scripts={[]}
          capabilities={{ editBindings: true, tableChoices: ['snapshot', 'run'], editParameters: true }}
          canManageDataPools={true}
          canImportRows={true}
        />,
      )
    })
    await flush()

    const details = container.querySelector('details.inputs-group') as HTMLDetailsElement
    expect(details.open).toBe(true)
    const usersRow = [...container.querySelectorAll('tbody tr')].find(row => row.querySelector('td[data-label="Alias"] code')?.textContent === 'users')
    expect(usersRow?.textContent).toContain("Overrides the script's data pool")
  })

  it('toggles data-narrow on .inputs-panel via ResizeObserver for narrow widths while ignoring 0px unmeasured rects', async () => {
    const callbacks: Array<(entries: Array<{ contentRect: { width: number } }>) => void> = []
    class MockResizeObserver {
      constructor(cb: (entries: Array<{ contentRect: { width: number } }>) => void) {
        callbacks.push(cb)
      }
      observe() {}
      disconnect() {}
    }
    vi.stubGlobal('ResizeObserver', MockResizeObserver)
    try {
      await act(async () => {
        root.render(
          <InputsPanel
            projectId="proj-1"
            layer="scenario"
            inherited={baseEffective}
            bindings={[]}
            parameterOverrides={{}}
            scripts={[]}
            capabilities={{ editBindings: true, tableChoices: ['snapshot', 'run'], editParameters: true }}
            canManageDataPools={true}
            canImportRows={true}
          />,
        )
      })
      await flush()

      const panel = container.querySelector('section.inputs-panel') as HTMLElement
      expect(panel.getAttribute('data-narrow')).toBeNull()
      expect(callbacks.length).toBeGreaterThan(0)

      callbacks[0]([{ contentRect: { width: 520 } }])
      expect(panel.getAttribute('data-narrow')).toBe('true')

      callbacks[0]([{ contentRect: { width: 0 } }])
      expect(panel.getAttribute('data-narrow')).toBeNull()

      callbacks[0]([{ contentRect: { width: 640 } }])
      expect(panel.getAttribute('data-narrow')).toBe('true')

      callbacks[0]([{ contentRect: { width: 800 } }])
      expect(panel.getAttribute('data-narrow')).toBeNull()
    } finally {
      vi.unstubAllGlobals()
    }
  })
})
