// @vitest-environment jsdom

import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import type { ScriptDefinition } from '../types/scripts'
import { SelectedParameterDetails } from './ScriptEditorParameterFeatures'
import {
  ParameterDataDialog,
  type ParameterDataDialogProps,
} from './ScriptEditorParameterDataDialog'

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

  it('shows a jsonl source’s type and fields read-only in its dataset', () => {
    act(() => root.render(<ParameterDataDialog {...dialogProps(jsonlScript)} />))

    expect(container.querySelector('select[aria-label="File Type for event_id"]')).toBeNull()
    expect(container.querySelector('[aria-label="File type for event_id"]')).toBeNull()
    expect(container.querySelector('select[aria-label="Delimiter for event_id"]')).toBeNull()
    const columnSelect = container.querySelector('select[aria-label="Column for event_id"]') as HTMLSelectElement
    const optionValues = Array.from(columnSelect.options).map(option => option.value)
    expect(optionValues).toEqual(expect.arrayContaining(['id', 'user']))

    const openDatasetButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.trim() === 'Open the dataset') as HTMLButtonElement
    expect(openDatasetButton).toBeTruthy()
    act(() => {
      openDatasetButton.click()
    })

    expect(container.querySelector('section[aria-label="Dataset events"]')).not.toBeNull()
    expect(container.querySelector('[aria-label="File type for events"]')?.textContent).toBe('JSONL')
    expect(container.querySelector('select[aria-label="Delimiter for events"]')).toBeNull()
    expect(container.textContent).toContain('id ← $.id')
  })

  it('does not render a grid for a jsonl source', () => {
    act(() => root.render(<ParameterDataDialog {...dialogProps(jsonlScript)} />))

    const dataTab = Array.from(container.querySelectorAll('.parameter-detail-tabs [role="tab"]'))
      .find(tab => tab.textContent?.trim() === 'Data') as HTMLButtonElement
    act(() => {
      dataTab.click()
    })

    expect(container.querySelector('.data-grid-table')).toBeNull()
    expect(container.textContent).toContain('JSONL data is read-only here.')
  })

  it('shows parameters, datasets and shared data in one nav with counts', () => {
    const script: ScriptDefinition = {
      name: 'nav-counts',
      version: '1',
      protocol: 'http',
      config: { base_url: 'https://example.test' },
      actions: [],
      data_sources: [
        { name: 'users', type: 'csv', strategy: 'sequential', first_row_header: true, inline_data: 'id\n1' },
        { name: 'orders', type: 'csv', strategy: 'sequential', first_row_header: true, inline_data: 'id\n2' },
      ],
      parameters: [{ name: 'uid', type: 'file', data_source: 'users', column: 'id' }],
    }
    act(() => root.render(
      <ParameterDataDialog
        {...dialogProps(script, {
          sharedUsage: [
            {
              alias: 'jobs',
              columns: ['id'],
              operations: ['lease'],
              nativeOperations: [],
              mutates: true,
              kinds: ['native_queue'],
              readsEachIteration: false,
              suppliedByScript: false,
              steps: [],
            },
          ],
        })}
      />,
    ))

    expect(container.querySelectorAll('nav[aria-label="Parameter selection"] button')).toHaveLength(1)
    expect(container.querySelectorAll('nav[aria-label="Dataset selection"] button')).toHaveLength(0)
    expect(container.querySelectorAll('nav[aria-label="Run-time data selection"] button')).toHaveLength(0)

    const segment = (prefix: string) => Array.from(container.querySelectorAll<HTMLButtonElement>('[aria-label="Data workspace section"] button'))
      .find(btn => btn.textContent?.startsWith(prefix))!
    expect(segment('Parameters').textContent).toContain('(1)')
    expect(segment('Datasets').textContent).toContain('(2)')
    expect(segment('Supplied at run time').textContent).toContain('(1)')

    act(() => segment('Datasets').click())
    expect(container.querySelectorAll('nav[aria-label="Dataset selection"] button')).toHaveLength(2)
    expect(container.querySelectorAll('nav[aria-label="Parameter selection"] button')).toHaveLength(0)

    const search = container.querySelector<HTMLInputElement>('.parameter-workspace-nav input[type="search"]')!
    act(() => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(search, 'orders')
      search.dispatchEvent(new Event('input', { bubbles: true }))
    })
    expect(container.querySelectorAll('nav[aria-label="Parameter selection"]')).toHaveLength(1)
    expect(container.querySelectorAll('nav[aria-label="Dataset selection"] button')).toHaveLength(1)
    expect(container.querySelectorAll('nav[aria-label="Run-time data selection"]')).toHaveLength(1)
  })

  it('selecting a dataset reports the section and index', () => {
    const onSectionChange = vi.fn()
    const onSelectDataSource = vi.fn()
    const script: ScriptDefinition = {
      name: 'select-ds',
      version: '1',
      protocol: 'http',
      config: { base_url: 'https://example.test' },
      actions: [],
      data_sources: [
        { name: 'users', type: 'csv', strategy: 'sequential', first_row_header: true, inline_data: 'id\n1' },
        { name: 'orders', type: 'csv', strategy: 'sequential', first_row_header: true, inline_data: 'id\n2' },
      ],
      parameters: [{ name: 'uid', type: 'file', data_source: 'users', column: 'id' }],
    }
    act(() => root.render(
      <ParameterDataDialog
        {...dialogProps(script, {
          section: 'datasets',
          onSectionChange,
          onSelectDataSource,
        })}
      />,
    ))

    const datasetButtons = container.querySelectorAll('nav[aria-label="Dataset selection"] button')
    act(() => {
      (datasetButtons[1] as HTMLButtonElement).click()
    })
    expect(onSectionChange).toHaveBeenCalledWith('datasets')
    expect(onSelectDataSource).toHaveBeenCalledWith(1)
  })

  it('renders the shared detail for the selected alias', () => {
    const script: ScriptDefinition = {
      name: 'shared-detail',
      version: '1',
      protocol: 'http',
      config: { base_url: 'https://example.test' },
      actions: [],
      data_sources: [],
      parameters: [],
    }
    act(() => root.render(
      <ParameterDataDialog
        {...dialogProps(script, {
          section: 'shared',
          selectedSharedAlias: 'jobs',
          sharedUsage: [
            {
              alias: 'jobs',
              columns: ['id'],
              operations: ['lease'],
              nativeOperations: [],
              mutates: true,
              kinds: ['native_queue'],
              readsEachIteration: false,
              suppliedByScript: false,
              steps: [],
            },
          ],
          sharedDetail: alias => <p>detail {alias}</p>,
        })}
      />,
    ))
    expect(container.textContent).toContain('detail jobs')
  })

  it('offers Move rows to a data pool only when allowed and explains a blocker', () => {
    const script: ScriptDefinition = {
      name: 'pool-move-btn',
      version: '1',
      protocol: 'http',
      config: { base_url: 'https://example.test' },
      actions: [],
      data_sources: [
        { name: 'users', type: 'csv', strategy: 'sequential', first_row_header: true, inline_data: 'id\n1' },
      ],
      parameters: [],
    }
    act(() => root.render(
      <ParameterDataDialog
        {...dialogProps(script, {
          section: 'datasets',
          openDataEditor: 0,
        })}
      />,
    ))
    expect(Array.from(container.querySelectorAll('button')).find(btn => btn.textContent?.trim() === 'Move rows to a data pool')).toBeUndefined()

    act(() => root.render(
      <ParameterDataDialog
        {...dialogProps(script, {
          section: 'datasets',
          openDataEditor: 0,
          onMoveDatasetToPool: vi.fn(),
          moveDatasetBlocker: () => 'because',
        })}
      />,
    ))
    const moveButton = Array.from(container.querySelectorAll('button')).find(btn => btn.textContent?.trim() === 'Move rows to a data pool') as HTMLButtonElement
    expect(moveButton.disabled).toBe(true)
    expect(moveButton.getAttribute('title')).toBe('because')
    expect(moveButton.getAttribute('aria-describedby')).toBeTruthy()
    expect(container.textContent).toContain('because')
  })

  it('preserves name-keyed raw drafts across dataset switches and removes/shifts, while pruning deleted datasets', () => {
    const script: ScriptDefinition = {
      name: 'raw-draft-nav',
      version: '1',
      protocol: 'http',
      config: { base_url: 'https://example.test' },
      actions: [],
      data_sources: [
        { name: 'users', type: 'csv', strategy: 'sequential', first_row_header: true, inline_data: 'username\nalice' },
        { name: 'orders', type: 'csv', strategy: 'sequential', first_row_header: true, inline_data: 'order_id\n100' },
      ],
      parameters: [{ name: 'uid', type: 'file', data_source: 'users', column: 'username' }],
    }
    let openIdx: number | null = 0
    const renderWorkspace = (currentScript: ScriptDefinition, dataEditorMode: Record<number, 'grid' | 'raw'> = { 0: 'raw', 1: 'raw' }) => {
      act(() => root.render(
        <ParameterDataDialog
          {...dialogProps(currentScript, {
            section: 'datasets',
            openDataEditor: openIdx,
            dataEditorMode,
            onSelectDataSource: idx => {
              openIdx = idx
              renderWorkspace(currentScript, dataEditorMode)
            },
          })}
        />,
      ))
    }

    renderWorkspace(script)

    const setter = Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value')?.set
    const usersTextarea = container.querySelector('textarea[aria-label="Raw data for users"]') as HTMLTextAreaElement
    act(() => {
      setter?.call(usersTextarea, 'username\nalice\nbob')
      usersTextarea.dispatchEvent(new Event('input', { bubbles: true }))
    })

    const datasetButtons = container.querySelectorAll('nav[aria-label="Dataset selection"] button')
    expect(datasetButtons[0]?.textContent).toContain('Unreviewed raw changes')

    act(() => {
      (datasetButtons[1] as HTMLButtonElement).click()
    })
    expect(container.querySelector('section[aria-label="Dataset orders"]')).not.toBeNull()
    const ordersTextarea = container.querySelector('textarea[aria-label="Raw data for orders"]') as HTMLTextAreaElement
    act(() => {
      setter?.call(ordersTextarea, 'order_id\n100\n200')
      ordersTextarea.dispatchEvent(new Event('input', { bubbles: true }))
    })
    expect(container.querySelectorAll('nav[aria-label="Dataset selection"] button')[0]?.textContent).toContain('Unreviewed raw changes')
    expect(container.querySelectorAll('nav[aria-label="Dataset selection"] button')[1]?.textContent).toContain('Unreviewed raw changes')

    act(() => {
      (container.querySelectorAll('nav[aria-label="Dataset selection"] button')[0] as HTMLButtonElement).click()
    })
    expect((container.querySelector('textarea[aria-label="Raw data for users"]') as HTMLTextAreaElement).value).toBe('username\nalice\nbob')

    // Removing the first dataset shifts orders from index 1 to 0: orders keeps its raw draft while users is pruned.
    openIdx = 0
    renderWorkspace({
      ...script,
      data_sources: [script.data_sources![1]],
      parameters: [],
    }, { 0: 'raw' })

    expect(container.querySelectorAll('nav[aria-label="Dataset selection"] button')[0]?.textContent).toContain('Unreviewed raw changes')
    expect((container.querySelector('textarea[aria-label="Raw data for orders"]') as HTMLTextAreaElement).value).toBe('order_id\n100\n200')
  })
})

describe('ParameterDataDialog readOnly', () => {
  it('offers no way to change parameters or datasets when read-only', async () => {
    const onSelectParameter = vi.fn()
    const onSelectDataSource = vi.fn()
    const onSectionChange = vi.fn()
    let section: 'parameters' | 'datasets' | 'shared' = 'parameters'
    const props = dialogProps(
      {
        name: 'demo',
        version: '1',
        protocol: 'http',
        config: { base_url: 'https://example.test' },
        actions: [],
        data_sources: [
          { name: 'users', type: 'csv', strategy: 'sequential', first_row_header: true, inline_data: 'username,password\nalice,secret\n' },
        ],
        parameters: [
          { name: 'user', type: 'file', data_source: 'users', column: 'username' },
        ],
      },
      {
        readOnly: true,
        selectedParameterIdx: 0,
        openDataEditor: 0,
        variant: 'document',
        onAddDataset: vi.fn(),
        onRemoveParameter: vi.fn(),
        onRemoveDataSource: vi.fn(),
        onCreateParameter: vi.fn(),
        onMoveDatasetToPool: vi.fn(),
        onUndoStructure: vi.fn(),
        canUndoStructure: true,
        onSelectParameter,
        onSelectDataSource,
        onSectionChange: next => {
          onSectionChange(next)
          section = next
        },
      },
    )

    const renderDialog = () => root.render(<ParameterDataDialog {...props} section={section} />)
    await act(async () => renderDialog())

    const btn = (label: string) =>
      Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(node => node.textContent?.trim() === label)

    expect(container.querySelector('[role="region"][aria-label="Data and parameters"]')).not.toBeNull()
    expect(container.querySelector('.parameter-workspace-toolbar h3')).toBeNull()
    expect(container.querySelector('.parameter-workspace-toolbar p')).toBeNull()
    expect(container.querySelector('.parameter-workspace-toolbar [aria-label="Data workspace section"]')).not.toBeNull()
    expect(btn('+ Add parameter')).toBeUndefined()
    expect(btn('Delete parameter')).toBeUndefined()
    expect(btn('Add dataset')).toBeUndefined()
    expect(btn('Undo structural edit')).toBeUndefined()
    expect(btn('Move rows to a data pool')).toBeUndefined()
    expect(btn('Use a data pool instead')).toBeUndefined()
    expect(container.querySelector('.parameter-detail-info')?.hasAttribute('hidden')).toBe(true)
    expect(container.querySelector('.parameter-debug-policy-strip')).not.toBeNull()

    const navButtons = Array.from(container.querySelectorAll<HTMLButtonElement>('.parameter-workspace-nav button'))
    expect(navButtons.length).toBeGreaterThan(0)
    expect(navButtons.every(node => !node.disabled)).toBe(true)

    await act(async () => btn('Usage')?.click())
    await act(async () => btn('Settings')?.click())
    expect(container.querySelector('.parameter-detail-info')?.hasAttribute('hidden')).toBe(false)
    expect(container.querySelector('input[aria-label="Parameter name"]')).toBeNull()
    await act(async () => btn('Data')?.click())
    const datasetsSegment = Array.from(container.querySelectorAll<HTMLButtonElement>('[aria-label="Data workspace section"] button'))
      .find(tab => tab.textContent?.startsWith('Datasets'))!
    await act(async () => {
      datasetsSegment.click()
    })
    await act(async () => {
      container.querySelector<HTMLButtonElement>('nav[aria-label="Dataset selection"] button')?.click()
    })
    await act(async () => renderDialog())

    const fileTypeSelect = container.querySelector<HTMLSelectElement>('select[aria-label="File type for users"]')
    expect(fileTypeSelect).not.toBeNull()
    expect(fileTypeSelect?.matches(':disabled')).toBe(true)

    for (const [key, value] of Object.entries(props)) {
      if (
        typeof value === 'function' &&
        'mock' in value &&
        !['onSelectParameter', 'onSelectDataSource', 'onSectionChange'].includes(key)
      ) {
        expect(value, `${key} should not be called`).not.toHaveBeenCalled()
      }
    }
    expect(onSectionChange).toHaveBeenCalledWith('datasets')
  })

  it('shows the selection and cadence the run uses in the read-only policy strip', async () => {
    const script: ScriptDefinition = {
      name: 'demo',
      version: '1',
      protocol: 'http',
      config: { base_url: 'https://example.test' },
      actions: [],
      data_sources: [
        { name: 'users', type: 'csv', strategy: 'random', first_row_header: true, inline_data: 'username,password\nalice,a1\nbob,b2\n' },
      ],
      parameters: [
        // No selection of its own: the engine picks rows sequentially, whatever the dataset's strategy.
        { name: 'user', type: 'file', data_source: 'users', column: 'username' },
        // Follows user's row; its stale "Once" does not hold the row.
        { name: 'pass', type: 'file', data_source: 'users', column: 'password', same_line_as: 'User', selection: 'random', update: 'once' },
      ],
    }
    const strip = async (selectedParameterIdx: number) => {
      await act(async () => root.render(<ParameterDataDialog {...dialogProps(script, { readOnly: true, selectedParameterIdx })} />))
      return Object.fromEntries(Array.from(container.querySelectorAll('.parameter-debug-policy-strip > div'))
        .map(row => [row.querySelector('dt')?.textContent, row.querySelector('dd')?.textContent]))
    }

    expect(await strip(0)).toMatchObject({ Selection: 'Sequential', 'Update cadence': 'Each iteration' })
    expect(await strip(1)).toMatchObject({ Selection: 'Same row as user', 'Update cadence': 'Each iteration' })
  })

  it('supports controlled rawDrafts and detailTab props across remounts', async () => {
    const script: ScriptDefinition = {
      name: 'demo',
      version: '1',
      protocol: 'http',
      config: { base_url: 'https://example.test' },
      actions: [],
      data_sources: [
        { name: 'users', type: 'csv', strategy: 'sequential', first_row_header: true, inline_data: 'username\nalice\n' },
      ],
      parameters: [
        { name: 'user', type: 'file', data_source: 'users', column: 'username' },
      ],
    }

    const onRawDraftsChange = vi.fn()
    const onDetailTabChange = vi.fn()
    const baseProps = dialogProps(script, {
      selectedParameterIdx: 0,
      openDataEditor: 0,
      rawDrafts: { users: { base: 'username\nalice\n', value: 'username\nbob\n', sourceBase: 'username\nalice\n' } },
      onRawDraftsChange,
      detailTab: 'data',
      onDetailTabChange,
    })

    await act(async () => root.render(<ParameterDataDialog {...baseProps} />))

    const dataTab = Array.from(container.querySelectorAll<HTMLButtonElement>('[role="tab"]')).find(
      tab => tab.textContent?.trim() === 'Data',
    )
    expect(dataTab?.getAttribute('aria-selected')).toBe('true')
    const usageTab = Array.from(container.querySelectorAll<HTMLButtonElement>('[role="tab"]')).find(
      tab => tab.textContent?.trim() === 'Usage',
    ) as HTMLButtonElement
    await act(async () => usageTab.click())
    expect(onDetailTabChange).toHaveBeenCalledWith('usage')

    const datasetsSegment = Array.from(container.querySelectorAll<HTMLButtonElement>('[aria-label="Data workspace section"] button'))
      .find(tab => tab.textContent?.startsWith('Datasets'))!
    await act(async () => datasetsSegment.click())
    const datasetBadge = container.querySelector('nav[aria-label="Dataset selection"]')?.textContent
    expect(datasetBadge).toContain('Unreviewed raw changes')
  })

  it('moves "How this data is read" into an on-demand popup and leaves dataset overflow visible for full-height table sizing', async () => {
    const script: ScriptDefinition = {
      name: 'dataset-layout',
      version: '1',
      protocol: 'http',
      config: { base_url: 'https://example.test' },
      actions: [],
      data_sources: [
        { name: 'accounts', type: 'csv', strategy: 'sequential', first_row_header: true, inline_data: 'id\n1\n2\n' },
      ],
      parameters: [
        { name: 'account_id', type: 'file', data_source: 'accounts', column: 'id' },
      ],
    }
    await act(async () => root.render(
      <ParameterDataDialog {...dialogProps(script, { section: 'datasets', openDataEditor: 0 })} />,
    ))

    const workspace = container.querySelector('section[aria-label="Dataset accounts"]')
    expect(workspace).not.toBeNull()
    expect(workspace?.querySelector('.dataset-read-explainer')).toBeNull()
    const readButton = Array.from(workspace?.querySelectorAll('button') || []).find(
      button => button.textContent?.trim() === 'How this data is read',
    ) as HTMLButtonElement | undefined
    expect(readButton).toBeTruthy()

    await act(async () => readButton?.click())
    const dialog = container.querySelector('[role="dialog"][aria-labelledby]')
    expect(dialog).not.toBeNull()
    expect(dialog?.textContent).toContain('Parameters (1)')
    expect(dialog?.textContent).toContain('account_id')

    // @ts-expect-error Vitest runs in Node, but the dashboard app tsconfig intentionally omits Node types.
    const { readFileSync } = await import('node:fs')
    const cwd = (globalThis as typeof globalThis & { process: { cwd: () => string } }).process.cwd()
    const css = readFileSync(`${cwd}/src/components/ScriptEditor.css`, 'utf8') as string
    expect(css).toMatch(/\.dataset-workspace\s*\{[^}]*overflow:\s*visible\b/)
    expect(css).toMatch(/\.parameter-workspace-detail\s*\{[^}]*overflow:\s*auto[^}]*min-height:\s*0\b/)
    expect(css).toMatch(/\.dataset-read-channel\s*\{[^}]*display:\s*grid[^}]*gap:\s*4px\b/)
  })

  it('omits the redundant parameter detail header above detail tabs and co-locates Delete parameter with + Add parameter', async () => {
    const onRemoveParameter = vi.fn()
    const onClose = vi.fn()
    const script: ScriptDefinition = {
      name: 'param-toolbar',
      version: '1',
      protocol: 'http',
      config: { base_url: 'https://example.test' },
      actions: [],
      data_sources: [
        { name: 'p_ctn', type: 'dat', path: 'p_ctn.dat', strategy: 'sequential', first_row_header: true, inline_data: 'p_CTN\n5550101\n5550102' },
      ],
      parameters: [
        { name: 'p_ctn', type: 'file', data_source: 'p_ctn', column: 'p_CTN' },
      ],
    }

    let section: 'parameters' | 'datasets' | 'shared' = 'parameters'
    const renderWorkspace = (variant: 'document' | 'modal' = 'document', includeClose = false) => {
      root.render(
        <ParameterDataDialog
          {...dialogProps(script, {
            section,
            openDataEditor: 0,
            selectedParameterIdx: 0,
            variant,
            onRemoveParameter,
            onClose: includeClose ? onClose : undefined,
            onSectionChange: next => {
              section = next
            },
          })}
        />,
      )
    }

    await act(async () => renderWorkspace())

    expect(container.querySelector('[role="region"][aria-label="Data and parameters"]')).not.toBeNull()
    expect(container.querySelector('.parameter-workspace-toolbar h3')).toBeNull()
    expect(container.querySelector('.parameter-workspace-toolbar p')).toBeNull()
    expect(container.querySelector('.parameter-workspace-toolbar')?.textContent).not.toContain('Define parameters')
    expect(container.querySelector('.parameter-workspace-toolbar [aria-label="Data workspace section"]')).not.toBeNull()

    expect(container.querySelector('.parameter-workspace-detail .editor-dialog-header')).toBeNull()
    expect(container.querySelector('.parameter-workspace-detail .parameter-data-selected-heading')).toBeNull()
    expect(container.querySelector('.parameter-workspace-detail .parameter-token-copy-chip')).toBeNull()
    expect(container.querySelector('.parameter-workspace-detail .parameter-header-stats')).toBeNull()
    expect(container.querySelector('.parameter-workspace-detail')?.textContent).not.toContain('Parameter: p_ctn')
    expect(container.querySelector('.parameter-workspace-detail')?.textContent).not.toContain('View rows →')

    const detailFirstChild = container.querySelector('.parameter-workspace-detail')?.firstElementChild
    expect(detailFirstChild?.classList.contains('editor-dialog-body')).toBe(true)

    const toolbarLabels = Array.from(container.querySelectorAll('.parameter-workspace-toolbar .parameter-workspace-actions button'))
      .map(button => button.textContent?.trim())
    expect(toolbarLabels).toContain('+ Add parameter')
    expect(toolbarLabels).toContain('Delete parameter')
    expect(toolbarLabels.indexOf('Delete parameter')).toBe(toolbarLabels.indexOf('+ Add parameter') + 1)

    const deleteButton = Array.from(container.querySelectorAll<HTMLButtonElement>('.parameter-workspace-toolbar .parameter-workspace-actions button'))
      .find(button => button.textContent?.trim() === 'Delete parameter')
    await act(async () => {
      deleteButton?.click()
    })
    expect(onRemoveParameter).toHaveBeenCalledWith('p_ctn', 0)

    section = 'datasets'
    await act(async () => renderWorkspace())
    const datasetToolbarLabels = Array.from(container.querySelectorAll('.parameter-workspace-toolbar .parameter-workspace-actions button'))
      .map(button => button.textContent?.trim())
    expect(datasetToolbarLabels).not.toContain('Delete parameter')

    section = 'parameters'
    await act(async () => renderWorkspace('modal', true))
    const modalToolbarButtons = Array.from(container.querySelectorAll<HTMLButtonElement>('.parameter-workspace-toolbar .parameter-workspace-actions button'))
    const closeButton = modalToolbarButtons.find(button => button.textContent?.trim() === 'Close')
    expect(closeButton).toBeTruthy()
    await act(async () => {
      closeButton?.click()
    })
    expect(onClose).toHaveBeenCalledTimes(1)
  })

  it('keeps SelectedParameterDetails heading order sequential and usage button accessible labels matching visible text (WCAG 2.5.3)', async () => {
    await act(async () => {
      root.render(
        <SelectedParameterDetails
          parameter={{ name: 'session_id', type: 'list', values: ['abc'] }}
          referenceLines={[15]}
          usages={[{ path: 'actions[0].target', label: 'Submit_Order · target', line: 15 }]}
          dataInfo={null}
          onJumpToLine={vi.fn()}
          onEditInDataTab={vi.fn()}
        />,
      )
    })

    const headings = Array.from(container.querySelectorAll('h1, h2, h3, h4, h5, h6')).map(heading => heading.tagName.toLowerCase())
    expect(headings).toEqual(['h2', 'h3'])
    const refButton = container.querySelector<HTMLButtonElement>('.selected-parameter-ref')!
    expect(refButton.textContent?.trim()).toBe('Submit_Order · target · line 15')
    expect(refButton.getAttribute('aria-label')).toBe('Submit_Order · target · line 15 — open session_id usage')
    expect(container.textContent).toContain('Sequential')

    await act(async () => {
      root.render(
        <SelectedParameterDetails
          parameter={{ name: 'session_id', type: 'list', values: ['abc'], selection: 'unique', update: 'once' }}
          referenceLines={[15]}
          usages={[{ path: 'actions[0].target', label: 'Submit_Order · target', line: 15 }]}
          dataInfo={null}
          onJumpToLine={vi.fn()}
          onEditInDataTab={vi.fn()}
        />,
      )
    })
    const ddTexts = Array.from(container.querySelectorAll('.sidebar-definition dd')).map(dd => dd.textContent?.trim())
    expect(ddTexts).toContain('Unique')
    expect(ddTexts).not.toContain('unique')
  })

  it('defaults data-backed parameters to Data in read-only Debug mode, shows DebugReadOnlyBanner, and hides Delete dataset', async () => {
    const script: ScriptDefinition = {
      name: 'debug-data-defaults',
      version: '1',
      protocol: 'http',
      config: { base_url: 'https://example.test' },
      actions: [{ name: 'Step', type: 'http', target: '/items/{{param.account_id}}' }],
      data_sources: [
        { name: 'accounts', type: 'csv', strategy: 'sequential', first_row_header: true, inline_data: 'id\n101\n102\n' },
      ],
      parameters: [
        { name: 'account_id', type: 'file', data_source: 'accounts', column: 'id' },
      ],
    }
    const onEditInAuthor = vi.fn()
    let section: 'parameters' | 'datasets' | 'shared' = 'parameters'
    await act(async () => {
      root.render(
        <ParameterDataDialog
          {...dialogProps(script, {
            readOnly: true,
            detailTab: undefined,
            section,
            onSectionChange: next => { section = next },
            onEditInAuthor,
          })}
        />,
      )
    })

    const banner = container.querySelector('.debug-readonly-banner')
    expect(banner).not.toBeNull()
    expect(banner?.textContent).toContain('Editing is off while debugging')
    const editBtn = Array.from(banner?.querySelectorAll('button') || []).find(b => b.textContent?.trim() === 'Edit in Author') as HTMLButtonElement | undefined
    expect(editBtn).toBeTruthy()
    await act(async () => { editBtn?.click() })
    expect(onEditInAuthor).toHaveBeenCalledTimes(1)

    const dataTab = Array.from(container.querySelectorAll<HTMLButtonElement>('[role="tab"]'))
      .find(tab => tab.textContent?.trim() === 'Data')
    expect(dataTab?.getAttribute('aria-selected')).toBe('true')

    const datasetsSegment = Array.from(container.querySelectorAll<HTMLButtonElement>('[aria-label="Data workspace section"] button'))
      .find(tab => tab.textContent?.startsWith('Datasets'))!
    await act(async () => { datasetsSegment.click() })
    await act(async () => {
      root.render(
        <ParameterDataDialog
          {...dialogProps(script, {
            readOnly: true,
            detailTab: undefined,
            section,
            onSectionChange: next => { section = next },
            onEditInAuthor,
          })}
        />,
      )
    })

    const deleteDatasetBtn = Array.from(container.querySelectorAll('button')).find(btn => btn.textContent?.trim() === 'Delete dataset')
    expect(deleteDatasetBtn).toBeUndefined()
  })
})
