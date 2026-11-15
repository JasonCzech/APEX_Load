// @vitest-environment jsdom

import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import type { ScriptDefinition } from '../types/scripts'
import {
  ParameterDataDialog,
  type ParameterDataDialogProps,
  ParameterDefinitionsSection,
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
    expect(container.querySelector('[aria-label="File type for events"]')?.textContent).toBe('jsonl')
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
    expect(container.querySelectorAll('nav[aria-label="Dataset selection"] button')).toHaveLength(2)
    expect(container.querySelectorAll('nav[aria-label="Shared data selection"] button')).toHaveLength(1)
    expect(Array.from(container.querySelectorAll('.data-workspace-count')).map(el => el.textContent)).toEqual(['1', '2', '1'])
    expect(Array.from(container.querySelectorAll('button')).some(btn => btn.textContent?.trim() === 'Datasets')).toBe(false)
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
          section: 'parameters',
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

  it('offers Move to a data pool only when allowed and explains a blocker', () => {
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
    expect(Array.from(container.querySelectorAll('button')).find(btn => btn.textContent?.trim() === 'Move to a data pool')).toBeUndefined()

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
    const moveButton = Array.from(container.querySelectorAll('button')).find(btn => btn.textContent?.trim() === 'Move to a data pool') as HTMLButtonElement
    expect(moveButton.disabled).toBe(true)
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

describe('ParameterDefinitionsSection format dialects', () => {
  it('exposes Format syntax in authoring Settings for an imported dialect format', () => {
    const script: ScriptDefinition = {
      name: 'fmt',
      version: '1',
      protocol: 'http',
      config: { base_url: 'https://example.test' },
      actions: [],
      data_sources: [],
      parameters: [{ name: 'ts', type: 'date_time', format: '%Y-%m-%d', format_dialect: 'loadrunner_strftime' }],
    }
    const onParamUpdate = vi.fn()
    act(() => root.render(
      <ParameterDefinitionsSection
        focusedSourceName={null}
        isOpen
        onAddParameter={vi.fn()}
        onRemoveParameter={vi.fn()}
        onSelectParameter={vi.fn()}
        onToggleOpen={vi.fn()}
        onUpdateParameter={onParamUpdate}
        selectedParameterIdx={null}
        script={script}
      />,
    ))
    const expandBtn = container.querySelector('button[aria-label^="Expand source "]') as HTMLButtonElement | null
    if (expandBtn) {
      act(() => {
        expandBtn.click()
      })
    }
    const settingsBtn = container.querySelector('button[aria-label="Open settings for ts"]') as HTMLButtonElement
    act(() => {
      settingsBtn.click()
    })
    const syntaxSelect = document.body.querySelector('select[aria-label="Format syntax for ts"]') as HTMLSelectElement
    expect(syntaxSelect).not.toBeNull()
    expect(syntaxSelect.value).toBe('loadrunner_strftime')
    expect(Array.from(syntaxSelect.options).find(option => option.value === 'loadrunner_strftime')?.textContent).toBe('LoadRunner strftime')
    expect(onParamUpdate).not.toHaveBeenCalled()
  })

  it('clears the dialect when Go layout is chosen in authoring Settings', () => {
    const onUpdate = vi.fn()
    const script: ScriptDefinition = {
      name: 'fmt',
      version: '1',
      protocol: 'http',
      config: { base_url: 'https://example.test' },
      actions: [],
      data_sources: [],
      parameters: [{ name: 'ts', type: 'date_time', format: '%Y-%m-%d', format_dialect: 'loadrunner_strftime' }],
    }
    act(() => root.render(
      <ParameterDefinitionsSection
        focusedSourceName={null}
        isOpen
        onAddParameter={vi.fn()}
        onRemoveParameter={vi.fn()}
        onSelectParameter={vi.fn()}
        onToggleOpen={vi.fn()}
        onUpdateParameter={onUpdate}
        selectedParameterIdx={null}
        script={script}
      />,
    ))
    const expandBtn = container.querySelector('button[aria-label^="Expand source "]') as HTMLButtonElement | null
    if (expandBtn) {
      act(() => {
        expandBtn.click()
      })
    }
    const settingsBtn = container.querySelector('button[aria-label="Open settings for ts"]') as HTMLButtonElement
    act(() => {
      settingsBtn.click()
    })

    const syntaxSelect = document.body.querySelector('select[aria-label="Format syntax for ts"]') as HTMLSelectElement
    act(() => {
      syntaxSelect.value = ''
      syntaxSelect.dispatchEvent(new Event('change', { bubbles: true }))
    })

    expect(onUpdate).toHaveBeenCalledWith(0, 'format_dialect', undefined)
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

    expect(btn('+ Add Parameter')?.disabled).toBe(true)
    expect(btn('Add dataset')?.disabled).toBe(true)
    expect(btn('Undo structural edit')?.disabled).toBe(true)
    expect(btn('Move to a data pool')).toBeUndefined()
    expect((container.querySelector('input[aria-label="Parameter name"]') as HTMLInputElement).disabled).toBe(true)

    const navButtons = Array.from(container.querySelectorAll<HTMLButtonElement>('.parameter-workspace-nav button'))
    expect(navButtons.length).toBeGreaterThan(0)
    expect(navButtons.every(node => !node.disabled)).toBe(true)

    await act(async () => btn('Data')?.click())
    await act(async () => btn('Usage')?.click())
    await act(async () => btn('Settings')?.click())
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
})
