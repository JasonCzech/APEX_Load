// @vitest-environment jsdom

import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { expect, it, vi } from 'vitest'

import RolePermissionsSimulator from './RolePermissionsSimulator'

const api = vi.hoisted(() => ({
  listAuthUsers: vi.fn(),
  getAuthEffectiveAccessForPrincipal: vi.fn(),
}))

vi.mock('../hooks/useApi', () => ({ useApi: () => api }))

it('shows inherited directory provenance for granted operations', async () => {
  api.listAuthUsers.mockResolvedValue({ users: [{ id: 'user', subject: 'entra:tenant:object', display_name: 'Mapped user' }] })
  api.getAuthEffectiveAccessForPrincipal.mockResolvedValue({
    principal_name: 'Mapped user',
    resources: [{ id: 'project', name: 'Project', operations: [
      { id: 'read', label: 'Read results', allowed: true, grant_source: 'domain', grant_source_details: ['Entra security group Commerce readers'] },
      { id: 'write', label: 'Edit results', allowed: false },
    ] }],
  })
  const container = document.createElement('div')
  document.body.append(container)
  const root = createRoot(container)
  try {
    await act(async () => root.render(<RolePermissionsSimulator projects={[]} domains={[]} canSimulatePrincipals canManageServiceAccounts={false} />))
    const principal = container.querySelector<HTMLSelectElement>('select[name="principal_id"]')!
    await act(async () => {
      principal.value = 'user'
      principal.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await act(async () => container.querySelector<HTMLButtonElement>('button[type="submit"]')!.click())
    const granted = container.querySelector('.access-simulator-result li')
    expect(granted?.textContent).toContain('Read results')
    expect(granted?.textContent).toContain('Allowed via domain role')
    expect(granted?.textContent).toContain('Entra security group Commerce readers')
    expect(container.querySelector('.access-simulator-result')?.textContent).not.toContain('Edit results')
  } finally {
    await act(async () => root.unmount())
    container.remove()
  }
})
