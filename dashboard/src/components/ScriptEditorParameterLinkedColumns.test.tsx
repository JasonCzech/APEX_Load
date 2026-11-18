// @vitest-environment jsdom
// The parameter column picker offers a linked dataset's data pool columns as
// they are now, and its saved list until they are known.
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import type { ScriptDataSource, ScriptDefinition } from '../types/scripts'
import { ParameterDataDialog, type ParameterDataDialogProps } from './ScriptEditorParameterDataDialog'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

type FormProps = { columnsForSource?: (source: ScriptDataSource) => string[]; groups?: string[]; parameter: { column?: string }; onChange: (patch: Record<string, unknown>) => void }
const form = vi.hoisted(() => ({ columnsForSource: undefined as undefined | ((source: ScriptDataSource) => string[]), add: null as null | FormProps }))
vi.mock('./ParameterForm', () => ({
  default: (props: FormProps) => {
    // The Add parameter dialog's form names its groups; the selected parameter's form does not.
    if (props.groups) form.add = props
    else form.columnsForSource = props.columnsForSource
    return null
  },
}))

const link: ScriptDataSource = { name: 'users', type: 'data_pool', pool_id: 'pool-1', pool_name: 'Customer accounts', strategy: 'sequential', first_row_header: false, columns: ['id', 'old'] }
const script: ScriptDefinition = {
  name: 's', version: '1', protocol: 'http', config: { base_url: 'https://example.test' }, actions: [],
  data_sources: [link],
  parameters: [{ name: 'who', type: 'file', data_source: 'users', column: 'id' } as NonNullable<ScriptDefinition['parameters']>[number]],
}

function props(overrides: Partial<ParameterDataDialogProps> = {}): ParameterDataDialogProps {
  const noop = vi.fn()
  return {
    dataEditorMode: {}, dataSourceHistory: {}, onAddDataColumn: noop, onAddDataRow: noop, onAddParameter: noop, onApplyDedupeHeaders: noop,
    onApplyFillHeaders: noop, onApplyNormalizeRows: noop, onApplyPendingParameterDraft: noop, onAutoFixDataSource: noop, onClearPendingParameterDraft: noop,
    onExportDataSourceFile: noop, onImportDataSourceFile: noop, onRedoDataSource: noop, onRemoveDataColumn: noop, onRemoveDataRow: noop,
    onToggleDataEditorMode: noop, onUndoDataSource: noop, onUpdateDataCell: noop, onUpdateDataColumnName: noop, onUpdateDataSource: noop,
    onUpdateParameter: noop, onUpdateParameterDraftName: noop, onUpdateParameterDraftValue: noop, onSelectDataSource: noop, onSelectParameter: noop,
    openDataEditor: null, pendingParameterDraft: null, selectedParameterIdx: 0, script, variant: 'document', section: 'parameters',
    ...overrides,
  }
}

let container: HTMLDivElement
let root: Root
beforeEach(() => {
  form.columnsForSource = undefined
  form.add = null
  container = document.createElement('div')
  document.body.appendChild(container)
  root = createRoot(container)
})
afterEach(() => {
  act(() => root.unmount())
  container.remove()
})

describe('ParameterDataDialog column picker for a linked dataset', () => {
  it('offers the saved list until the data pool is read, then the data pool\'s columns now', () => {
    act(() => root.render(<ParameterDataDialog {...props()} />))
    expect(form.columnsForSource?.(link)).toEqual(['id', 'old'])
    act(() => root.render(<ParameterDataDialog {...props({ dataPoolLinking: { projectId: 'p', onOpenDataPool: vi.fn(), linkedColumns: { users: { columns: ['id', 'newcol'], poolName: 'Customer accounts' } } } })} />))
    expect(form.columnsForSource?.(link)).toEqual(['id', 'newcol'])
  })

  it('gives the Add parameter dialog the same columns, and picks its first column from them', () => {
    const linkedColumns = { users: { columns: ['newcol', 'id'], poolName: 'Customer accounts' } }
    act(() => root.render(<ParameterDataDialog {...props({ dataPoolLinking: { projectId: 'p', onOpenDataPool: vi.fn(), linkedColumns } })} />))
    const add = Array.from(container.querySelectorAll('button')).find(button => button.textContent === '+ Add parameter')!
    act(() => add.click())
    expect(form.add?.columnsForSource?.(link)).toEqual(['newcol', 'id'])
    // Choosing the linked dataset takes its first column now, not the saved list's.
    act(() => form.add!.onChange({ data_source: 'users' }))
    expect(form.add?.parameter.column).toBe('newcol')
  })

  it('shows a refused Link a data pool inside the Add parameter dialog, not behind it', () => {
    const onLinkNew = vi.fn((_then?: unknown, onRefused?: (message: string) => void) => onRefused?.('Apply or reset your Source changes first.'))
    act(() => root.render(<ParameterDataDialog {...props({ dataPoolLinking: { projectId: 'p', onOpenDataPool: vi.fn(), onLinkNew } })} />))
    act(() => (Array.from(document.querySelectorAll('button')).find(button => button.textContent === '+ Add parameter') as HTMLButtonElement).click())
    const dialog = Array.from(document.querySelectorAll('[role="dialog"]')).find(element => element.textContent?.includes('Import data file')) as HTMLElement
    act(() => (Array.from(dialog.querySelectorAll('button')).find(button => button.textContent === 'Link a data pool') as HTMLButtonElement).click())
    expect(onLinkNew).toHaveBeenCalled()
    expect(dialog.querySelector('[role="alert"]')?.textContent).toBe('Apply or reset your Source changes first.')
  })
})
