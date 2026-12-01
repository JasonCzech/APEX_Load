// @vitest-environment jsdom

import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { expect, it, vi } from 'vitest'

import { request } from '../hooks/apiClient'
import type { DirectoryMapping } from '../types/auth'
import DirectoryMappingsWorkspace from './DirectoryMappingsWorkspace'

vi.mock('../hooks/apiClient', async importOriginal => ({
  ...await importOriginal<typeof import('../hooks/apiClient')>(),
  request: vi.fn(),
}))

const deletedMapping: DirectoryMapping = {
  id: 'deleted-mapping',
  source_type: 'app_role',
  external_id: 'Role.A',
  display_name: 'Deleted mapping',
  description: '',
  revision: 1,
  grants: [{ id: 'grant', scope_type: 'global', scope_id: '', role: 'viewer' }],
}

it.each(['response', 'error'] as const)('ignores a superseded mapping page %s after mutation refresh', async outcome => {
  const items = [{ ...deletedMapping, id: 'retained-mapping', external_id: 'Role.B', display_name: 'Retained mapping' }]
  let resolvePage!: (page: { items: DirectoryMapping[]; next_cursor: string }) => void
  let rejectPage!: (error: Error) => void
  const pending = new Promise<{ items: DirectoryMapping[]; next_cursor: string }>((resolve, reject) => {
    resolvePage = resolve
    rejectPage = reject
  })
  const send = vi.mocked(request)
  send.mockReset()
    .mockResolvedValueOnce({ items: [deletedMapping], next_cursor: 'original-cursor' })
    .mockReturnValueOnce(pending)
    .mockResolvedValueOnce(undefined)
    .mockResolvedValueOnce({ items })
  const container = document.createElement('div')
  document.body.append(container)
  const root = createRoot(container)
  const button = (label: string) => Array.from(container.querySelectorAll('button')).find(item => item.textContent === label)
  const confirmSpy = vi.spyOn(window, 'confirm').mockReturnValue(true)
  try {
    await act(async () => root.render(<DirectoryMappingsWorkspace projects={[]} domains={[]} allowGlobal graphEnabled={false} />))
    expect(container.textContent).toContain('Deleted mapping')
    await act(async () => button('Load more mappings')!.click())
    expect(send).toHaveBeenNthCalledWith(2, '/auth/directory-mappings?cursor=original-cursor')
    await act(async () => button('Delete mapping')!.click())
    expect(confirmSpy).toHaveBeenCalledTimes(1)
    expect(send).toHaveBeenNthCalledWith(3, '/auth/directory-mappings/deleted-mapping', expect.objectContaining({ method: 'DELETE' }))
    expect(container.textContent).toContain('Retained mapping')

    await act(async () => {
      if (outcome === 'response') resolvePage({ items: [deletedMapping], next_cursor: 'stale-cursor' })
      else rejectPage(new Error('Stale page failed.'))
    })
    expect(container.textContent).toContain('Retained mapping')
    expect(container.textContent).not.toContain('Deleted mapping')
    expect(container.textContent).not.toContain('Stale page failed.')
    expect(button('Load more mappings')).toBeUndefined()
  } finally {
    confirmSpy.mockRestore()
    await act(async () => root.unmount())
    container.remove()
  }
})

it('submits a small grant diff when the mapping already has more than 100 grants', async () => {
  const mapping: DirectoryMapping = {
    ...deletedMapping,
    grants: Array.from({ length: 101 }, (_, index) => ({
      id: `grant-${index}`, scope_type: 'project', scope_id: `project-${index}`, role: 'viewer',
    })),
  }
  const send = vi.mocked(request)
  send.mockReset()
    .mockResolvedValueOnce({ items: [mapping] })
    .mockResolvedValueOnce(mapping)
    .mockResolvedValueOnce({ items: [mapping] })
  const container = document.createElement('div')
  document.body.append(container)
  const root = createRoot(container)
  const button = (label: string) => Array.from(container.querySelectorAll('button')).find(item => item.textContent === label)!
  try {
    await act(async () => root.render(<DirectoryMappingsWorkspace projects={[]} domains={[]} allowGlobal graphEnabled={false} />))
    await act(async () => button('Edit').click())
    expect(button('Add grant').disabled).toBe(false)
    await act(async () => button('Add grant').click())
    const rows = container.querySelectorAll<HTMLInputElement>('.access-binding-draft-row input')
    const added = rows[rows.length - 1]
    await act(async () => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(added, 'project-new')
      added.dispatchEvent(new Event('input', { bubbles: true }))
    })
    await act(async () => button('Save').click())
    expect(send).toHaveBeenNthCalledWith(2, '/auth/directory-mappings/deleted-mapping', expect.objectContaining({
      method: 'PATCH',
      body: JSON.stringify({ add: [{ scope_type: 'project', scope_id: 'project-new', role: 'viewer' }], remove: [] }),
    }))
  } finally {
    await act(async () => root.unmount())
    container.remove()
  }
})
