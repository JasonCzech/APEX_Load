// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import ConfluenceConnectionsCard from './ConfluenceConnectionsCard'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true
const api = {
  listConfluenceConnections: vi.fn(),
  createConfluenceConnection: vi.fn(),
  updateConfluenceConnection: vi.fn(),
  deleteConfluenceConnection: vi.fn(),
  testConfluenceConnection: vi.fn(),
}
vi.mock('../hooks/api/useConfluenceApi', () => ({ useConfluenceApi: () => api }))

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
  vi.clearAllMocks()
})

const setInput = (el: HTMLInputElement | HTMLTextAreaElement | HTMLSelectElement, value: string) => {
  const proto = el instanceof HTMLSelectElement ? HTMLSelectElement.prototype : el instanceof HTMLTextAreaElement ? HTMLTextAreaElement.prototype : HTMLInputElement.prototype
  const setter = Object.getOwnPropertyDescriptor(proto, 'value')!.set!
  setter.call(el, value)
  el.dispatchEvent(new Event('input', { bubbles: true }))
  el.dispatchEvent(new Event('change', { bubbles: true }))
}

describe('ConfluenceConnectionsCard', () => {
  it('shows redacted connection health without implying the site is missing', async () => {
    api.listConfluenceConnections.mockResolvedValue({
      connections: [{ id: 'c1', project_id: 'p1', name: 'Wiki', enabled: true, site_url: '', email: '', space_id: '', parent_page_id: '', has_token: false, auto_publish: false, status: 'connected', last_check_status: 'connected', updated_at: '' }],
      public_url_configured: false,
    })
    await act(async () => root.render(<ConfluenceConnectionsCard projectId="p1" canManage={false} />))
    expect(container.textContent).toContain('connected')
    expect(container.textContent).not.toContain('wiki-token')
    expect(container.textContent).not.toContain('Site not configured')
    expect(container.querySelector('input[type="password"]')).toBeNull()
  })

  it('offers setup fields and explains automatic publishing URL requirement', async () => {
    api.listConfluenceConnections.mockResolvedValue({ connections: [], public_url_configured: false })
    await act(async () => root.render(<ConfluenceConnectionsCard projectId="p1" canManage />))
    await act(async () => Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Add Confluence connection')!.click())
    expect(container.textContent).toContain('API token project-secret reference')
    expect(container.querySelector('input[type="password"]')).toBeNull()
    const tokenRefInput = Array.from(container.querySelectorAll('label')).find(label => label.textContent?.includes('API token project-secret reference'))?.querySelector('input')
    expect(tokenRefInput?.type).toBe('text')
    expect(container.textContent).toContain('APEXLOAD_PUBLIC_URL')
    const auto = Array.from(container.querySelectorAll<HTMLInputElement>('input[type="checkbox"]'))[1]
    expect(auto.disabled).toBe(true)
  })

  it('lets an admin turn off an existing automatic connection when the public URL is missing', async () => {
    api.listConfluenceConnections.mockResolvedValue({
      connections: [{ id: 'c1', project_id: 'p1', name: 'Wiki', enabled: true, site_url: 'https://example.atlassian.net', email: 'writer@example.com', space_id: '42', parent_page_id: '100', has_token: true, auto_publish: true, status: 'connected', updated_at: '' }],
      public_url_configured: false,
    })
    await act(async () => root.render(<ConfluenceConnectionsCard projectId="p1" canManage />))
    await act(async () => Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Edit')!.click())
    const auto = Array.from(container.querySelectorAll<HTMLInputElement>('input[type="checkbox"]'))[1]
    expect(auto.disabled).toBe(false)
    await act(async () => auto.click())
    expect(auto.checked).toBe(false)
  })

  it('refreshes saved health after a connection test fails', async () => {
    const connection = { id: 'c1', project_id: 'p1', name: 'Wiki', enabled: true, site_url: 'https://example.atlassian.net', email: 'writer@example.com', space_id: '42', parent_page_id: '100', has_token: true, auto_publish: false, status: 'connected', updated_at: '' }
    api.listConfluenceConnections
      .mockResolvedValueOnce({ connections: [connection], public_url_configured: false })
      .mockResolvedValueOnce({ connections: [{ ...connection, status: 'error', last_check_status: 'error', last_check_message: 'Parent page is unavailable' }], public_url_configured: false })
    api.testConfluenceConnection.mockRejectedValueOnce(new Error('Connection test failed'))
    await act(async () => root.render(<ConfluenceConnectionsCard projectId="p1" canManage />))
    await act(async () => Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Test saved connection')!.click())
    expect(api.listConfluenceConnections).toHaveBeenCalledTimes(2)
    expect(container.textContent).toContain('Parent page is unavailable')
    expect(container.textContent).toContain('Connection test failed')
  })

  it('configures Confluence Data Center 8.5 with PAT bearer auth and gates private CIDRs to system admins', async () => {
    api.listConfluenceConnections.mockResolvedValue({ connections: [], public_url_configured: true, allow_data_center: true, allow_cloud: true })
    api.createConfluenceConnection.mockResolvedValue({ id: 'dc1', name: 'Azure DC' })

    await act(async () => root.render(<ConfluenceConnectionsCard projectId="p1" canManage canApprovePrivateNetworks={false} />))
    await act(async () => Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Add Confluence connection')!.click())

    const deploySelect = container.querySelector<HTMLSelectElement>('select[aria-label="Confluence deployment type"]')!
    await act(async () => setInput(deploySelect, 'data_center'))

    expect(container.textContent).toContain('Space key')
    expect(container.textContent).toContain('Personal Access Token project-secret reference')
    expect(container.textContent).not.toContain('Service account username')

    const cidrArea = Array.from(container.querySelectorAll('label')).find(l => l.textContent?.includes('Approved private CIDRs'))?.querySelector('textarea') as HTMLTextAreaElement
    expect(cidrArea.disabled).toBe(true)

    // Switching to Basic auth shows service account username.
    const authSelect = container.querySelector<HTMLSelectElement>('select[aria-label="Confluence authentication method"]')!
    await act(async () => setInput(authSelect, 'basic'))
    expect(container.textContent).toContain('Service account username')

    // Back to PAT bearer and submit Data Center connection.
    await act(async () => setInput(authSelect, 'bearer_pat'))
    const inputFor = (labelText: string) => Array.from(container.querySelectorAll('label')).find(l => l.textContent?.includes(labelText))!.querySelector('input')!
    await act(async () => {
      setInput(inputFor('Name'), 'Azure Wiki 8.5')
      setInput(inputFor('Confluence Data Center base URL'), 'https://wiki.azure.contoso.com/confluence')
      setInput(inputFor('Space key'), 'PERF')
      setInput(inputFor('Parent page ID'), '123456')
      setInput(inputFor('Personal Access Token project-secret reference'), 'confluence_pat')
      inputFor('Enable connection').click()
    })
    await act(async () => Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Save connection')!.click())
    expect(api.createConfluenceConnection).toHaveBeenCalledWith('p1', expect.objectContaining({
      name: 'Azure Wiki 8.5',
      deployment_type: 'data_center',
      auth_mode: 'bearer_pat',
      site_url: 'https://wiki.azure.contoso.com/confluence',
      space_key: 'PERF',
      parent_page_id: '123456',
      token_secret_name: 'confluence_pat',
      enabled: true,
    }))
  })

  it('shows Data Center to Cloud cutover guidance when editing an existing connection deployment type', async () => {
    const dcConn = {
      id: 'dc1',
      project_id: 'p1',
      name: 'Azure DC',
      enabled: true,
      deployment_type: 'data_center' as const,
      site_url: 'https://wiki.azure.contoso.com/confluence',
      auth_mode: 'bearer_pat' as const,
      email: '',
      space_id: '',
      space_key: 'PERF',
      parent_page_id: '100',
      has_token: true,
      auto_publish: false,
      status: 'connected',
      created_at: '',
      updated_at: '2026-12-16T00:00:00Z',
    }
    api.listConfluenceConnections.mockResolvedValue({ connections: [dcConn], public_url_configured: true, allow_data_center: true, allow_cloud: true })
    await act(async () => root.render(<ConfluenceConnectionsCard projectId="p1" canManage canApprovePrivateNetworks />))
    expect(container.textContent).toContain('Data Center (PAT Bearer)')

    await act(async () => Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Edit')!.click())
    const saveButton = () => Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Save connection') as HTMLButtonElement
    expect(saveButton().disabled).toBe(false)
    expect(container.textContent).toContain('(leave blank to keep saved reference)')

    // Changing Site URL or Deployment type requires re-entering token_secret_name and hides keep-saved hint.
    const deploySelect = container.querySelector<HTMLSelectElement>('select[aria-label="Confluence deployment type"]')!
    await act(async () => setInput(deploySelect, 'cloud'))
    expect(container.textContent).toContain('Switching deployment type preserves historical run records')
    expect(container.textContent).not.toContain('(leave blank to keep saved reference)')
    expect(saveButton().disabled).toBe(true)
  })

  it('reloads connection governance state when governanceKey changes', async () => {
    api.listConfluenceConnections.mockResolvedValue({ connections: [], public_url_configured: false, allow_data_center: true, allow_cloud: true })
    await act(async () => root.render(<ConfluenceConnectionsCard projectId="p1" canManage governanceKey="v1" />))
    expect(api.listConfluenceConnections).toHaveBeenCalledTimes(1)
    await act(async () => root.render(<ConfluenceConnectionsCard projectId="p1" canManage governanceKey="v2" />))
    expect(api.listConfluenceConnections).toHaveBeenCalledTimes(2)
  })

  it('disables custom Root CA controls for non-system-admins and preserves token retention after clearing typed CIDRs', async () => {
    const dcConn = {
      id: 'dc-ca',
      project_id: 'p1',
      name: 'Azure DC CA',
      enabled: true,
      deployment_type: 'data_center' as const,
      site_url: 'https://wiki.azure.contoso.com/confluence',
      auth_mode: 'bearer_pat' as const,
      email: '',
      space_id: '',
      space_key: 'PERF',
      parent_page_id: '100',
      has_token: true,
      has_custom_ca: true,
      has_approved_private_networks: false,
      auto_publish: false,
      status: 'connected',
      created_at: '',
      updated_at: '2026-12-16T00:00:00Z',
    }
    api.listConfluenceConnections.mockResolvedValue({ connections: [dcConn], public_url_configured: true, allow_data_center: true, allow_cloud: true })

    // Non-system-admin cannot edit CA PEM or clear saved Root CA.
    await act(async () => root.render(<ConfluenceConnectionsCard projectId="p1" canManage canApprovePrivateNetworks={false} />))
    await act(async () => Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Edit')!.click())
    const caTextarea = container.querySelector<HTMLTextAreaElement>('textarea[placeholder="Saved system-admin custom Root CA is retained"]')!
    expect(caTextarea.disabled).toBe(true)
    expect(container.textContent).not.toContain('Clear saved custom Root CA')

    // System admin typing then clearing CIDRs restores token retention and Save enablement.
    await act(async () => root.render(<ConfluenceConnectionsCard projectId="p1" canManage canApprovePrivateNetworks />))
    const cidrTextarea = container.querySelector<HTMLTextAreaElement>('textarea[placeholder="10.20.0.0/16"]')!
    await act(async () => setInput(cidrTextarea, '10.20.0.0/16'))
    const saveButton = () => Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Save connection') as HTMLButtonElement
    expect(container.textContent).not.toContain('(leave blank to keep saved reference)')
    expect(saveButton().disabled).toBe(true)

    await act(async () => setInput(cidrTextarea, ''))
    expect(container.textContent).toContain('(leave blank to keep saved reference)')
    expect(saveButton().disabled).toBe(false)
  })
})
