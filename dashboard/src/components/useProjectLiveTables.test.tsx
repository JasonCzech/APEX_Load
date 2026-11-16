// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'

import type { ProjectLiveTableView } from '../types/projectLiveTables'
import { announceProjectLiveTablesChanged } from './projectLiveTablesEvents'
import { useProjectLiveTables, type ProjectLiveTablesState } from './useProjectLiveTables'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

const { api } = vi.hoisted(() => ({ api: { listProjectLiveTables: vi.fn() } }))
vi.mock('../hooks/useMaybeApi', () => ({ useMaybeApi: () => api }))

const table = (id: string): ProjectLiveTableView => ({ id, project_id: 'p', name: id, profile: 'native_queue', columns: ['id'], state: 'active', config_revision: '1', instance_id: `i-${id}`, permissions: { can_view: true, can_mutate: true, can_admin: true } })
const seen: ProjectLiveTablesState[] = []
function Probe({ projectId, enabled = true }: { projectId: string; enabled?: boolean }) {
  seen.push(useProjectLiveTables(projectId, enabled))
  return null
}

let container: HTMLDivElement
let root: Root
beforeEach(() => { seen.length = 0; vi.clearAllMocks(); container = document.createElement('div'); root = createRoot(container) })
afterEach(async () => { await act(async () => root.unmount()) })

it('reloads when Test data announces a change to the project, without going back to loading', async () => {
  api.listProjectLiveTables.mockResolvedValueOnce({ tables: [table('a')] }).mockResolvedValueOnce({ tables: [table('a'), table('b')] })
  await act(async () => root.render(<Probe projectId="p" />))
  expect(seen[seen.length - 1]?.tables.map(item => item.id)).toEqual(['a'])
  const before = seen.length
  // Another project's change is not this list's.
  await act(async () => announceProjectLiveTablesChanged('other'))
  expect(api.listProjectLiveTables).toHaveBeenCalledTimes(1)
  await act(async () => announceProjectLiveTablesChanged('p'))
  expect(api.listProjectLiveTables).toHaveBeenCalledTimes(2)
  expect(seen[seen.length - 1]?.tables.map(item => item.id)).toEqual(['a', 'b'])
  // Every render during the reload kept the tables already shown.
  expect(seen.slice(before).every(state => !state.loading && state.tables.length > 0)).toBe(true)
})

it('starts from loading when the list is switched off and on again', async () => {
  let second!: (value: unknown) => void
  api.listProjectLiveTables.mockResolvedValueOnce({ tables: [table('a')] }).mockReturnValueOnce(new Promise(resolve => { second = resolve }))
  await act(async () => root.render(<Probe projectId="p" />))
  await act(async () => root.render(<Probe projectId="p" enabled={false} />))
  await act(async () => root.render(<Probe projectId="p" />))
  // The reload is out: the list it had before switching off is not shown as current.
  expect(seen[seen.length - 1]).toMatchObject({ loading: true, tables: [] })
  await act(async () => second({ tables: [table('b')] }))
  expect(seen[seen.length - 1]?.tables.map(item => item.id)).toEqual(['b'])
})
