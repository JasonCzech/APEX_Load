// @vitest-environment jsdom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { expect, it, vi } from 'vitest'

const { request, apiFetch } = vi.hoisted(() => ({
  request: vi.fn().mockResolvedValue({}),
  apiFetch: vi.fn().mockResolvedValue(new Response(JSON.stringify({ imported: 1 }), { status: 200 })),
}))
vi.mock('../apiClient', async original => ({ ...(await original<typeof import('../apiClient')>()), request, apiFetch }))

import { useScriptApi } from './useScriptApi'

it('sends a conditional delete and import as the controller reads them', async () => {
  let api!: ReturnType<typeof useScriptApi>
  function Harness() { api = useScriptApi(); return null }
  const root = createRoot(document.createElement('div'))
  try {
    await act(async () => root.render(<Harness />))
    await api.deleteDataPool('pool-1', { ifUpdatedAt: '2026-11-17T10:00:00.123456Z', ifRowsRevision: '0', ifColumns: ['email', 'tier, plan'] })
    const [path] = request.mock.calls[0] as [string]
    const query = new URLSearchParams(path.slice(path.indexOf('?') + 1))
    expect(path.startsWith('/data-pools/pool-1?')).toBe(true)
    expect(query.get('if_updated_at')).toBe('2026-11-17T10:00:00.123456Z')
    expect(query.get('if_rows_revision')).toBe('0')
    expect(JSON.parse(query.get('if_columns')!)).toEqual(['email', 'tier, plan'])
    // Without expectations: the plain delete.
    await api.deleteDataPool('pool-2')
    expect(request.mock.calls[1][0]).toBe('/data-pools/pool-2')

    await api.importDataPoolRows('pool-1', new File(['email\na\n'], 'rows.csv'), { mode: 'replace', ifUpdatedAt: 'u1', ifRowsRevision: '0', ifColumns: ['email'] })
    const body = apiFetch.mock.calls[0][1].body as FormData
    expect(body.get('if_updated_at')).toBe('u1')
    expect(body.get('if_rows_revision')).toBe('0')
    expect(JSON.parse(String(body.get('if_columns')))).toEqual(['email'])
  } finally {
    await act(async () => root.unmount())
  }
})
