// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { DataPoolDeleteDialog } from './DataPoolsManager'
import type { DataPoolsController } from './useDataPoolsController'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

describe('DataPoolDeleteDialog', () => {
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

  it('refuses while a script links the data pool, naming the script and its dataset', async () => {
    const controller = {
      confirmDeletePool: { id: 'pool-1', name: 'Customers', created_at: '', updated_at: '' },
      poolUses: () => [],
      poolScriptUses: () => [{ id: 'sc1', name: 'Checkout', dataset: 'users' }],
      activeProject: { id: 'p1', name: 'Project' },
      catalogBusy: false,
      cancelDeletePool: vi.fn(),
      deletePool: vi.fn(),
    } as unknown as DataPoolsController
    await act(async () => root.render(<DataPoolDeleteDialog c={controller} />))
    expect(document.body.textContent).toContain('Customers cannot be deleted while scripts link it.')
    expect(document.body.textContent).toContain('Checkout(as users)')
    const confirm = Array.from(document.querySelectorAll('button')).find(button => button.textContent === 'Delete data pool') as HTMLButtonElement
    expect(confirm.disabled).toBe(true)
  })
})
