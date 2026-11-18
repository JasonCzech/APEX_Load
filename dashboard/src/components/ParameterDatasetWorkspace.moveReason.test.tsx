// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import type { ScriptDefinition } from '../types/scripts'
import { DATASET_POOL_MOVE_ACCESS_FAILED } from './datasetPoolMoveModel'
import { ParameterDatasetWorkspace } from './ParameterDatasetWorkspace'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

vi.mock('./ScriptEditorParameterDataSources', () => ({ ParameterDataEditor: () => null }))
vi.mock('./DatasetSettings', () => ({ default: () => null }))
vi.mock('./DatasetReadExplainer', () => ({ default: () => null, DatasetReadPopover: () => null }))

const script: ScriptDefinition = {
  name: 's', version: '1', protocol: 'http', config: { base_url: 'https://example.test' } as ScriptDefinition['config'], actions: [],
  data_sources: [{ name: 'users', type: 'csv', strategy: 'sequential', first_row_header: true, inline_data: 'id\n1\n' }],
}

let container: HTMLDivElement
let root: Root
beforeEach(() => {
  container = document.createElement('div')
  document.body.appendChild(container)
  root = createRoot(container)
})
afterEach(async () => {
  await act(async () => root.unmount())
  container.remove()
})

describe('Move rows to a data pool, when it cannot start', () => {
  it('names the reason for assistive technology, and keeps focus on it after Try again', async () => {
    const retryManageAccess = vi.fn()
    const props = {
      script, index: 0, readOnly: false, dataEditorMode: {}, dataSourceHistory: {},
      onMoveDatasetToPool: vi.fn(), moveDatasetBlocker: () => DATASET_POOL_MOVE_ACCESS_FAILED,
      dataPoolLinking: { projectId: 'p', onOpenDataPool: vi.fn(), retryManageAccess },
      onShowParameter: vi.fn(), onUpdateDataSource: vi.fn(), onImportDataSourceFile: vi.fn(),
    } as unknown as Parameters<typeof ParameterDatasetWorkspace>[0]
    await act(async () => root.render(<ParameterDatasetWorkspace {...props} />))
    const move = Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Move rows to a data pool')!
    expect(move.disabled).toBe(true)
    const reason = document.getElementById(move.getAttribute('aria-describedby')!)!
    expect(reason.textContent).toContain(DATASET_POOL_MOVE_ACCESS_FAILED)
    await act(async () => { (Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Try again') as HTMLButtonElement).click() })
    expect(retryManageAccess).toHaveBeenCalled()
    expect(document.activeElement).toBe(reason)
  })
})
