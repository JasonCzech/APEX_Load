// @vitest-environment jsdom

import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import ProjectSecretsPanel from './ProjectSecretsPanel'
import { ApiError } from '../hooks/apiClient'
import { NavigationGuardRegisterContext, useNavigationGuardRunner, type NavigationGuard } from '../hooks/NavigationGuardProvider'
import { NavigationGuardProvider } from '../hooks/NavigationGuardRoot'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

const apiMock = vi.hoisted(() => ({
  listProjectSecrets: vi.fn(),
  getProjectSecretUsage: vi.fn(),
  createProjectSecrets: vi.fn(),
  rotateProjectSecret: vi.fn(),
  listApplicationSecrets: vi.fn(),
  getApplicationSecretStatuses: vi.fn(),
  getApplicationSecretUsage: vi.fn(),
  createApplicationSecrets: vi.fn(),
  rotateApplicationSecret: vi.fn(),
  updateProjectSecretBoundValues: vi.fn(),
  updateApplicationSecretBoundValues: vi.fn(),
}))

vi.mock('../hooks/useApi', () => ({
  useApi: () => apiMock,
}))

function setInput(input: HTMLInputElement, value: string) {
  const setter = Object.getOwnPropertyDescriptor(window.HTMLInputElement.prototype, 'value')?.set
  setter?.call(input, value)
  input.dispatchEvent(new Event('input', { bubbles: true }))
}

async function flushPromises() {
  await act(async () => {
    await Promise.resolve()
  })
}

describe('ProjectSecretsPanel', () => {
  let container: HTMLDivElement
  let root: Root

  beforeEach(() => {
    vi.clearAllMocks()
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
    apiMock.listProjectSecrets.mockResolvedValue({
      project_id: 'project-1',
      capabilities: {
        provider: 'encrypted_database',
        writable: true,
        create_supported: true,
        replace_supported: true,
        source_secret_migration_policy_enabled: false,
      },
      secrets: [{
        project_id: 'project-1',
        name: 'EXISTING_TOKEN',
        provider: 'encrypted_database',
        writable: true,
        created_at: '2026-07-01T12:00:00Z',
        updated_at: '2026-07-02T12:00:00Z',
        created_by: 'admin@example.test',
      }],
      count: 1,
    })
    apiMock.createProjectSecrets.mockResolvedValue({ project_id: 'project-1', secrets: [], count: 1 })
    apiMock.getProjectSecretUsage.mockImplementation(async (projectId: string, name: string) => ({
      project_id: projectId,
      name,
      usage_revision: 'usage-1',
      consumer_count: 0,
      reference_count: 0,
      consumers: [],
      limit: 50,
      offset: 0,
      has_more: false,
    }))
    apiMock.rotateProjectSecret.mockResolvedValue({
      project_id: 'project-1',
      secret: { name: 'EXISTING_TOKEN', provider: 'encrypted_database', writable: true },
    })
    apiMock.listApplicationSecrets.mockResolvedValue({
      application_id: 'app-1',
      project_id: 'project-1',
      capabilities: { provider: 'encrypted_database', writable: true, create_supported: true, replace_supported: true },
      secrets: [{ name: 'LOGIN_PASSWORD', provider: 'encrypted_database', writable: true }],
      count: 1,
    })
    apiMock.getApplicationSecretUsage.mockResolvedValue({
      application_id: 'app-1', project_id: 'project-1', name: 'LOGIN_PASSWORD',
      usage_revision: 'application-usage', consumer_count: 0, reference_count: 0,
      consumers: [], limit: 50, offset: 0, has_more: false,
    })
    apiMock.getApplicationSecretStatuses.mockResolvedValue({
      application_id: 'app-1', project_id: 'project-1', capabilities: {},
      secrets: [
        { name: 'LOGIN_PASSWORD', configured: true, source_scope: 'application' },
        { name: 'EXISTING_TOKEN', configured: true, source_scope: 'project' },
      ],
    })
    apiMock.createApplicationSecrets.mockResolvedValue({ application_id: 'app-1', secrets: [], count: 1 })
    apiMock.rotateApplicationSecret.mockResolvedValue({
      application_id: 'app-1', secret: { name: 'LOGIN_PASSWORD', provider: 'encrypted_database', writable: true },
    })
  })

  afterEach(async () => {
    await act(async () => root.unmount())
    container.remove()
    vi.clearAllMocks()
  })

  it('shows a secret nothing uses when the usage lists its consumers as null', async () => {
    apiMock.getProjectSecretUsage.mockImplementation(async (projectId: string, name: string) => ({
      project_id: projectId, name, usage_revision: 'usage-1', consumer_count: 0, reference_count: 0,
      consumers: null, limit: 50, offset: 0, has_more: false,
    }))
    await act(async () => root.render(<ProjectSecretsPanel projectId="project-1" projectName="Retail" canCreate canRotate={false} />))
    await flushPromises()
    await flushPromises()
    expect(container.textContent).toContain('EXISTING_TOKEN')
    expect(container.textContent).toContain('Unused vault entry')
  })

  it('uses the selected application vault for a shared secret', async () => {
    await act(async () => root.render(
      <ProjectSecretsPanel projectId="project-1" projectName="Project" applicationId="app-1" applicationName="Checkout" canCreate canRotate />,
    ))
    await flushPromises()
    expect(apiMock.listApplicationSecrets).toHaveBeenCalledWith('app-1')
    expect(apiMock.listProjectSecrets).toHaveBeenCalledWith('project-1')
    expect(container.textContent).toContain('Application secret vault')
    expect(container.textContent).toContain('LOGIN_PASSWORD')
    expect(container.textContent).toContain('project scope')
    const inputs = container.querySelectorAll<HTMLInputElement>('.project-secret-create input')
    act(() => {
      setInput(inputs[0], 'Shared Login')
      setInput(inputs[1], 'app-secret-value')
    })
    const create = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Create secret')
    await act(async () => create?.click())
    expect(apiMock.createApplicationSecrets).toHaveBeenCalledWith('app-1', [{ name: 'SHARED_LOGIN', value: 'app-secret-value' }])
    expect(container.textContent).not.toContain('app-secret-value')
    const override = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Override in application')
    expect(override).toBeDefined()
    await act(async () => override?.click())
    const overrideInputs = container.querySelectorAll<HTMLInputElement>('.project-secret-create input')
    expect(overrideInputs[0].value).toBe('EXISTING_TOKEN')
    act(() => setInput(overrideInputs[1], 'application-override'))
    await act(async () => create?.click())
    expect(apiMock.createApplicationSecrets).toHaveBeenCalledWith('app-1', [{ name: 'EXISTING_TOKEN', value: 'application-override' }])
  })

  it('does not mistake an inherited project value for a committed application override', async () => {
    apiMock.listApplicationSecrets.mockResolvedValue({
      application_id: 'app-1', project_id: 'project-1',
      capabilities: { provider: 'encrypted_database', writable: true, create_supported: true, replace_supported: true },
      secrets: [], count: 0,
    })
    apiMock.createApplicationSecrets.mockRejectedValue(new ApiError('provider unavailable', 503))
    await act(async () => root.render(
      <ProjectSecretsPanel projectId="project-1" projectName="Project" applicationId="app-1" applicationName="Checkout" canCreate canRotate />,
    ))
    await flushPromises()
    const override = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Override in application')
    await act(async () => override?.click())
    const inputs = container.querySelectorAll<HTMLInputElement>('.project-secret-create input')
    act(() => setInput(inputs[1], 'new-app-value'))
    const create = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Create secret')
    await act(async () => create?.click())
    expect(container.textContent).toContain('outcome is still uncertain')
    expect(container.textContent).not.toContain('is present with updated metadata')
  })

  it('loads an empty application vault when the project API returns a null secret list', async () => {
    apiMock.listProjectSecrets.mockResolvedValue({
      project_id: 'project-1', capabilities: { provider: 'encrypted_database', writable: true }, secrets: null, count: 0,
    })
    apiMock.listApplicationSecrets.mockResolvedValue({
      application_id: 'app-1', project_id: 'project-1',
      capabilities: { provider: 'encrypted_database', writable: true, create_supported: true, replace_supported: true },
      secrets: null, count: 0,
    })
    await act(async () => root.render(
      <ProjectSecretsPanel projectId="project-1" projectName="Project" applicationId="app-1" applicationName="Checkout" canCreate canRotate />,
    ))
    await flushPromises()
    expect(container.textContent).not.toContain('Cannot read properties of null')
    expect(container.querySelector<HTMLDivElement>('.project-secret-create')?.hidden).toBe(false)
    expect(container.textContent).toContain('No managed secrets yet')
  })

  it('allows editor create-only writes while reserving rotation for admins', async () => {
    await act(async () => {
      root.render(
        <ProjectSecretsPanel
          projectId="project-1"
          projectName="Checkout"
          canCreate
          canRotate={false}
        />,
      )
    })
    await flushPromises()

    expect(container.textContent).toContain('EXISTING_TOKEN')
    expect(container.textContent).toContain('encrypted_database')
    expect(container.textContent).toContain('Editors may create missing secrets')
    expect(container.textContent).not.toContain('existing-secret-value')
    expect(Array.from(container.querySelectorAll<HTMLButtonElement>('button'))
      .find(button => button.textContent === 'Create secret')).toBeDefined()
    expect(container.textContent).not.toContain('Creating…')

    const createInputs = container.querySelectorAll<HTMLInputElement>('.project-secret-create input')
    act(() => {
      setInput(createInputs[0], 'checkout token')
      setInput(createInputs[1], 'new-secret-value')
    })
    const createButton = Array.from(container.querySelectorAll<HTMLButtonElement>('button'))
      .find(button => button.textContent === 'Create secret')
    await act(async () => createButton?.click())
    await flushPromises()

    expect(apiMock.createProjectSecrets).toHaveBeenCalledWith('project-1', [{
      name: 'CHECKOUT_TOKEN',
      value: 'new-secret-value',
    }])
    expect(container.textContent).not.toContain('new-secret-value')

    const disabledRotate = Array.from(container.querySelectorAll<HTMLButtonElement>('button'))
      .find(button => button.textContent === 'Rotate')
    expect(disabledRotate?.disabled).toBe(true)

    await act(async () => {
      root.render(
        <ProjectSecretsPanel
          projectId="project-1"
          projectName="Checkout"
          canCreate
          canRotate
        />,
      )
    })
    await flushPromises()

    const rotateStart = Array.from(container.querySelectorAll<HTMLButtonElement>('button'))
      .find(button => button.textContent === 'Rotate')
    await act(async () => rotateStart?.click())
    const rotateValue = container.querySelector<HTMLInputElement>('#rotate-secret-EXISTING_TOKEN')
    act(() => setInput(rotateValue!, 'replacement-value'))
    const rotateConfirm = container.querySelector<HTMLButtonElement>('.project-secret-rotate .btn-primary')
    await act(async () => rotateConfirm?.click())
    await flushPromises()

    expect(apiMock.rotateProjectSecret).toHaveBeenCalledWith('project-1', 'EXISTING_TOKEN', 'replacement-value', {
      expected_usage_revision: 'usage-1',
      acknowledge_shared_usage: undefined,
    })
    expect(container.textContent).not.toContain('replacement-value')
  })

  it('paginates every consumer before a shared secret is rotated', async () => {
    apiMock.getProjectSecretUsage
      .mockResolvedValueOnce({
        project_id: 'project-1',
        name: 'EXISTING_TOKEN',
        usage_revision: 'shared-usage-1',
        consumer_count: 2,
        reference_count: 3,
        consumers: [{ script_id: 'script-1', script_name: 'Checkout', reference_count: 2 }],
        limit: 1,
        offset: 0,
        has_more: true,
      })
      .mockResolvedValueOnce({
        project_id: 'project-1',
        name: 'EXISTING_TOKEN',
        usage_revision: 'shared-usage-1',
        consumer_count: 2,
        reference_count: 3,
        consumers: [{ script_id: 'script-1', script_name: 'Billing AppDynamics', resource_type: 'appdynamics_connection', resource_id: 'connection-1', reference_count: 1 }],
        limit: 1,
        offset: 1,
        has_more: false,
      })

    await act(async () => {
      root.render(<ProjectSecretsPanel projectId="project-1" projectName="Checkout" canCreate canRotate />)
    })
    await flushPromises()

    const details = container.querySelector<HTMLDetailsElement>('details')!
    details.open = true
    expect(details.textContent).toContain('Checkout · 2')
    const loadMore = Array.from(details.querySelectorAll<HTMLButtonElement>('button'))
      .find(button => button.textContent === 'Load more consumers')
    await act(async () => loadMore?.click())
    await flushPromises()

    expect(apiMock.getProjectSecretUsage).toHaveBeenNthCalledWith(2, 'project-1', 'EXISTING_TOKEN', {
      limit: 1,
      offset: 1,
    })
    expect(details.textContent).toContain('Billing AppDynamics (appdynamics connection) · 1')
    expect(details.textContent).toContain('Checkout · 2')
    expect(details.textContent).not.toContain('Load more consumers')
  })

  it('links script consumers and lists what a rotation changes before it runs', async () => {
    apiMock.getProjectSecretUsage.mockResolvedValue({
      project_id: 'project-1',
      name: 'EXISTING_TOKEN',
      usage_revision: 'shared-usage-1',
      consumer_count: 3,
      reference_count: 4,
      consumers: [
        { script_id: 'script-1', script_name: 'Checkout', reference_count: 2 },
        { script_id: 'appdynamics_connection:connection-1', script_name: 'Billing AppDynamics', resource_type: 'appdynamics_connection', resource_id: 'connection-1', reference_count: 1 },
      ],
      limit: 2,
      offset: 0,
      has_more: true,
    })
    await act(async () => {
      root.render(<ProjectSecretsPanel projectId="project-1" projectName="Checkout" canCreate canRotate />)
    })
    await flushPromises()
    const consumerLinks = () => Array.from(container.querySelectorAll('.project-secret-row a')).map(link => [link.textContent, link.getAttribute('href')])
    // A script opens in its editor; a connection is named with its kind, not linked.
    expect(consumerLinks()).toEqual([['Checkout', '#/scripts?mode=edit&scriptId=script-1&projectId=project-1']])
    await act(async () => Array.from(container.querySelectorAll<HTMLButtonElement>('.project-secret-row button')).find(button => button.textContent === 'Rotate')!.click())
    const listed = container.querySelector('.project-secret-rotation-consumers')!
    expect(listed.textContent).toContain('Rotating changes the value for 3 consumers, including:')
    expect(listed.textContent).toContain('Billing AppDynamics (appdynamics connection) · 1 reference')
    expect(listed.querySelector('a')?.getAttribute('href')).toBe('#/scripts?mode=edit&scriptId=script-1&projectId=project-1')
  })

  it('honors provider create and replace capabilities independently', async () => {
    apiMock.listProjectSecrets.mockImplementation(async (projectId: string) => ({
      project_id: projectId,
      capabilities: {
        provider: 'selective_provider',
        writable: true,
        create_supported: projectId === 'create-only',
        replace_supported: projectId === 'replace-only',
        source_secret_migration_policy_enabled: false,
      },
      secrets: [{
        project_id: projectId,
        name: 'EXISTING_TOKEN',
        provider: 'selective_provider',
        writable: true,
      }],
      count: 1,
    }))

    await act(async () => {
      root.render(
        <ProjectSecretsPanel
          projectId="replace-only"
          projectName="Replace only"
          canCreate
          canRotate
        />,
      )
    })
    await flushPromises()

    let createInputs = container.querySelectorAll<HTMLInputElement>('.project-secret-create input')
    expect(createInputs[0]?.disabled).toBe(true)
    expect(createInputs[1]?.disabled).toBe(true)
    let createButton = Array.from(container.querySelectorAll<HTMLButtonElement>('button'))
      .find(button => button.textContent === 'Create secret')
    let rotateButton = Array.from(container.querySelectorAll<HTMLButtonElement>('button'))
      .find(button => button.textContent === 'Rotate')
    expect(createButton?.disabled).toBe(true)
    expect(rotateButton?.disabled).toBe(false)
    expect(container.textContent).toContain('does not support creating secrets')

    await act(async () => {
      root.render(
        <ProjectSecretsPanel
          projectId="create-only"
          projectName="Create only"
          canCreate
          canRotate
        />,
      )
    })
    await flushPromises()

    createInputs = container.querySelectorAll<HTMLInputElement>('.project-secret-create input')
    act(() => {
      setInput(createInputs[0], 'NEW_TOKEN')
      setInput(createInputs[1], 'new-value')
    })
    createButton = Array.from(container.querySelectorAll<HTMLButtonElement>('button'))
      .find(button => button.textContent === 'Create secret')
    rotateButton = Array.from(container.querySelectorAll<HTMLButtonElement>('button'))
      .find(button => button.textContent === 'Rotate')
    expect(createButton?.disabled).toBe(false)
    expect(rotateButton?.disabled).toBe(true)
    expect(container.textContent).toContain('does not support rotating secrets')
  })

  it('uses each secret provider capability when offering rotation', async () => {
    apiMock.listProjectSecrets.mockResolvedValue({
      project_id: 'project-1',
      capabilities: {
        provider: 'provider_chain',
        writable: true,
        create_supported: true,
        replace_supported: true,
        source_secret_migration_policy_enabled: false,
      },
      secrets: [
        {
          project_id: 'project-1',
          name: 'ENV_TOKEN',
          provider: 'environment',
          writable: false,
        },
        {
          project_id: 'project-1',
          name: 'DATABASE_TOKEN',
          provider: 'encrypted_database',
          writable: true,
        },
      ],
      count: 2,
    })

    await act(async () => {
      root.render(
        <ProjectSecretsPanel
          projectId="project-1"
          projectName="Checkout"
          canCreate
          canRotate
        />,
      )
    })
    await flushPromises()

    const rows = Array.from(container.querySelectorAll<HTMLElement>('.project-secret-row'))
    const readOnlyRow = rows.find(row => row.textContent?.includes('ENV_TOKEN'))
    const writableRow = rows.find(row => row.textContent?.includes('DATABASE_TOKEN'))
    const readOnlyRotate = readOnlyRow?.querySelector<HTMLButtonElement>('button')
    const writableRotate = writableRow?.querySelector<HTMLButtonElement>('button')

    expect(readOnlyRow?.textContent).toContain('environment · read-only')
    expect(readOnlyRotate?.disabled).toBe(true)
    expect(readOnlyRotate?.title).toContain('read-only provider')
    expect(writableRotate?.disabled).toBe(false)

    await act(async () => writableRotate?.click())
    expect(container.querySelector('#rotate-secret-DATABASE_TOKEN')).not.toBeNull()
    expect(container.querySelector('#rotate-secret-ENV_TOKEN')).toBeNull()
  })

  it('clears stale capability metadata after a load failure and offers a working retry', async () => {
    await act(async () => {
      root.render(
        <ProjectSecretsPanel
          projectId="project-1"
          projectName="Checkout"
          canCreate
          canRotate
        />,
      )
    })
    await flushPromises()
    expect(container.textContent).toContain('encrypted_database')

    apiMock.listProjectSecrets.mockRejectedValueOnce(new Error('secret metadata service unavailable'))
    await act(async () => {
      root.render(
        <ProjectSecretsPanel
          projectId="project-2"
          projectName="Billing"
          canCreate
          canRotate
        />,
      )
    })
    await flushPromises()

    expect(container.textContent).toContain('secret metadata service unavailable')
    expect(container.textContent).toContain('provider unavailable')
    expect(container.textContent).not.toContain('encrypted_database')
    const retry = Array.from(container.querySelectorAll<HTMLButtonElement>('button'))
      .find(button => button.textContent === 'Retry secret metadata')
    expect(retry).toBeDefined()

    await act(async () => retry?.click())
    await flushPromises()

    expect(apiMock.listProjectSecrets).toHaveBeenCalledTimes(3)
    expect(container.textContent).toContain('encrypted_database')
    expect(container.textContent).toContain('EXISTING_TOKEN')
    expect(container.textContent).not.toContain('secret metadata service unavailable')
  })

  it('serializes rotation and prevents cancel or another mutation while the request is active', async () => {
    apiMock.listProjectSecrets.mockResolvedValue({
      project_id: 'project-1',
      capabilities: {
        provider: 'encrypted_database',
        writable: true,
        create_supported: true,
        replace_supported: true,
        source_secret_migration_policy_enabled: false,
      },
      secrets: [
        { name: 'FIRST_TOKEN', provider: 'encrypted_database', writable: true },
        { name: 'SECOND_TOKEN', provider: 'encrypted_database', writable: true },
      ],
      count: 2,
    })
    let resolveRotation: ((value: unknown) => void) | undefined
    apiMock.rotateProjectSecret.mockReturnValueOnce(new Promise(resolve => {
      resolveRotation = resolve
    }))
    await act(async () => {
      root.render(
        <ProjectSecretsPanel
          projectId="project-1"
          projectName="Checkout"
          canCreate
          canRotate
        />,
      )
    })
    await flushPromises()

    let rows = Array.from(container.querySelectorAll<HTMLElement>('.project-secret-row'))
    act(() => rows[0].querySelector<HTMLButtonElement>('button')?.click())
    const rotateValue = container.querySelector<HTMLInputElement>('#rotate-secret-FIRST_TOKEN')!
    act(() => setInput(rotateValue, 'replacement-value'))
    const confirm = container.querySelector<HTMLButtonElement>('.project-secret-rotate .btn-primary')!
    act(() => confirm.click())

    rows = Array.from(container.querySelectorAll<HTMLElement>('.project-secret-row'))
    const secondRotate = rows[1].querySelector<HTMLButtonElement>('button')!
    const cancel = container.querySelector<HTMLButtonElement>('.project-secret-rotate .btn-ghost')!
    expect(apiMock.rotateProjectSecret).toHaveBeenCalledTimes(1)
    expect(secondRotate.disabled).toBe(true)
    expect(cancel.disabled).toBe(true)
    expect(rotateValue.disabled).toBe(true)
    act(() => {
      secondRotate.click()
      cancel.click()
    })
    expect(apiMock.rotateProjectSecret).toHaveBeenCalledTimes(1)
    expect(container.querySelector('#rotate-secret-FIRST_TOKEN')).not.toBeNull()

    await act(async () => {
      resolveRotation?.({ project_id: 'project-1', secret: { name: 'FIRST_TOKEN' } })
      await Promise.resolve()
    })
    await flushPromises()
    expect(container.querySelector('#rotate-secret-FIRST_TOKEN')).toBeNull()
  })

  it('defers create-name validation until blur and clears immediately when fixed', async () => {
    await act(async () => {
      root.render(
        <ProjectSecretsPanel
          projectId="project-1"
          projectName="Checkout"
          canCreate
          canRotate
        />,
      )
    })
    await flushPromises()

    const nameInput = container.querySelector<HTMLInputElement>('.project-secret-create input')!
    expect(nameInput.getAttribute('aria-invalid')).toBe('false')
    expect(nameInput.getAttribute('aria-describedby')).toBeNull()

    act(() => {
      nameInput.focus()
      setInput(nameInput, 'INVALID/NAME')
    })
    expect(nameInput.getAttribute('aria-invalid')).toBe('false')
    expect(nameInput.getAttribute('aria-describedby')).toBeNull()
    expect(container.querySelector('[role="alert"]')).toBeNull()

    await act(async () => {
      nameInput.blur()
    })
    const errorId = nameInput.getAttribute('aria-describedby')
    expect(nameInput.getAttribute('aria-invalid')).toBe('true')
    expect(errorId).toBeTruthy()
    const fieldError = document.getElementById(errorId!)
    expect(fieldError?.getAttribute('role')).toBe('alert')
    expect(fieldError?.textContent).toContain('Use 1–249 uppercase letters')

    act(() => setInput(nameInput, 'VALID_SECRET_NAME'))
    expect(nameInput.getAttribute('aria-invalid')).toBe('false')
    expect(nameInput.getAttribute('aria-describedby')).toBeNull()
    expect(document.getElementById(errorId!)).toBeNull()
  })

  it('shows timeout guidance when create secret request times out', async () => {
    apiMock.createProjectSecrets.mockRejectedValueOnce(new Error('Request timed out after 15000ms'))

    await act(async () => {
      root.render(
        <ProjectSecretsPanel
          projectId="project-1"
          projectName="Checkout"
          canCreate
          canRotate
        />,
      )
    })
    await flushPromises()

    const createInputs = container.querySelectorAll<HTMLInputElement>('.project-secret-create input')
    act(() => {
      setInput(createInputs[0], 'TIMEOUT_SECRET')
      setInput(createInputs[1], 'timeout-sensitive-value')
    })
    const createButton = Array.from(container.querySelectorAll<HTMLButtonElement>('button'))
      .find(button => button.textContent === 'Create secret')
    await act(async () => createButton?.click())
    await flushPromises()

    expect(container.textContent).toContain('Request timed out after 15000ms')
    expect(container.textContent).toContain('Secret operation timed out. The request was canceled so it does not stay on “Creating…”.')
    expect(container.textContent).toContain('Reconcile secret status')
  })

  it('adopts a durable create reported through a partial failure without inviting a retry', async () => {
    apiMock.createProjectSecrets.mockRejectedValueOnce(new ApiError(
      'project secret was created but its audit outcome could not be persisted; refresh secret status before retrying',
      503,
      {
        partial: true,
        created: [{
          project_id: 'project-1',
          name: 'AUDIT_CREATE',
          provider: 'encrypted_database',
          writable: true,
          updated_at: '2026-07-03T12:00:00Z',
        }],
      },
    ))

    await act(async () => root.render(<ProjectSecretsPanel projectId="project-1" projectName="Checkout" canCreate canRotate />))
    await flushPromises()
    const inputs = container.querySelectorAll<HTMLInputElement>('.project-secret-create input')
    act(() => {
      setInput(inputs[0], 'AUDIT_CREATE')
      setInput(inputs[1], 'sensitive-value')
    })
    const create = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Create secret')
    await act(async () => create?.click())
    await flushPromises()

    expect(container.textContent).toContain('AUDIT_CREATE')
    expect(container.textContent).toContain('audit persistence warning')
    expect(inputs[0].value).toBe('')
    expect(inputs[1].value).toBe('')
    expect(container.textContent).not.toContain('Reconcile secret status')
    expect(apiMock.createProjectSecrets).toHaveBeenCalledTimes(1)
  })

  it('reconciles an ambiguous rotation from newer metadata and clears the write-only value', async () => {
    const initial = await apiMock.listProjectSecrets()
    apiMock.listProjectSecrets
      .mockResolvedValueOnce(initial)
      .mockResolvedValueOnce({
        ...initial,
        secrets: initial.secrets.map((secret: { name: string }) => secret.name === 'EXISTING_TOKEN'
          ? { ...secret, updated_at: '2026-07-04T12:00:00Z' }
          : secret),
      })
    apiMock.rotateProjectSecret.mockRejectedValueOnce(new ApiError(
      'project secret was rotated but its audit outcome could not be persisted; refresh secret status before retrying',
      503,
    ))

    await act(async () => root.render(<ProjectSecretsPanel projectId="project-1" projectName="Checkout" canCreate canRotate />))
    await flushPromises()
    const rotate = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Rotate')
    await act(async () => rotate?.click())
    const value = container.querySelector<HTMLInputElement>('#rotate-secret-EXISTING_TOKEN')!
    act(() => setInput(value, 'replacement-value'))
    const submit = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Rotate')
    await act(async () => submit?.click())
    await flushPromises()

    expect(container.textContent).toContain('operation may have committed')
    expect(container.querySelector('#rotate-secret-EXISTING_TOKEN')).toBeNull()
    expect(apiMock.rotateProjectSecret).toHaveBeenCalledTimes(1)
  })

  it('registers write-only drafts with the global navigation guard', async () => {
    let registration: { guard: NavigationGuard; dirty: boolean } | undefined
    await act(async () => {
      root.render(
        <NavigationGuardRegisterContext.Provider value={(guard, dirty) => {
          registration = { guard, dirty }
          return () => undefined
        }}>
          <ProjectSecretsPanel projectId="project-1" projectName="Checkout" canCreate canRotate />
        </NavigationGuardRegisterContext.Provider>,
      )
    })
    await flushPromises()
    const inputs = container.querySelectorAll<HTMLInputElement>('.project-secret-create input')
    act(() => setInput(inputs[1], 'write-only-draft'))
    await flushPromises()
    expect(registration?.dirty).toBe(true)

    act(() => registration?.guard.discard())
    expect(inputs[1].value).toBe('')
  })

  it('does not report a leave-prompt save of bound values that cannot be saved', async () => {
    apiMock.listProjectSecrets.mockResolvedValue({
      project_id: 'project-1',
      capabilities: { provider: 'encrypted_database', writable: true, create_supported: true, replace_supported: true, bound_values_supported: true, source_secret_migration_policy_enabled: false },
      secrets: [], count: 0,
    })
    let registration: { guard: NavigationGuard; dirty: boolean } | undefined
    await act(async () => {
      root.render(
        <NavigationGuardRegisterContext.Provider value={(guard, dirty) => {
          registration = { guard, dirty }
          return () => undefined
        }}>
          <ProjectSecretsPanel projectId="project-1" projectName="Checkout" canCreate canRotate />
        </NavigationGuardRegisterContext.Provider>,
      )
    })
    await flushPromises()
    const addBound = Array.from(container.querySelectorAll<HTMLButtonElement>('.project-secret-create button')).find(button => button.textContent === 'Add bound value')
    await act(async () => addBound?.click())
    const boundInputs = container.querySelectorAll<HTMLInputElement>('.project-secret-create .secret-bound-value-row input')
    act(() => {
      setInput(boundInputs[0], 'username')
      setInput(boundInputs[1], 'svc_load')
    })
    await flushPromises()
    expect(registration?.dirty).toBe(true)
    let saved: boolean | undefined
    await act(async () => { saved = await registration?.guard.save() })
    expect(saved).toBe(false)
    expect(apiMock.createProjectSecrets).not.toHaveBeenCalled()
    expect(container.textContent).toContain('Enter the secret name and value to create it with these bound values')
  })

  it('clears write-only values and operation messages when the selected project changes', async () => {
    apiMock.listProjectSecrets.mockImplementation(async (projectId: string) => ({
      project_id: projectId,
      capabilities: {
        provider: 'encrypted_database',
        writable: true,
        create_supported: true,
        replace_supported: true,
        source_secret_migration_policy_enabled: false,
      },
      secrets: [{
        project_id: projectId,
        name: 'EXISTING_TOKEN',
        provider: 'encrypted_database',
        writable: true,
      }],
      count: 1,
    }))

    await act(async () => {
      root.render(
        <ProjectSecretsPanel
          projectId="project-1"
          projectName="Checkout"
          canCreate
          canRotate
        />,
      )
    })
    await flushPromises()

    let createInputs = container.querySelectorAll<HTMLInputElement>('.project-secret-create input')
    act(() => {
      setInput(createInputs[0], 'TEMP_TOKEN')
      setInput(createInputs[1], 'first-sensitive-value')
    })
    const createButton = Array.from(container.querySelectorAll<HTMLButtonElement>('button'))
      .find(button => button.textContent === 'Create secret')
    await act(async () => createButton?.click())
    await flushPromises()
    expect(container.textContent).toContain('TEMP_TOKEN was created')

    createInputs = container.querySelectorAll<HTMLInputElement>('.project-secret-create input')
    const rotateStart = Array.from(container.querySelectorAll<HTMLButtonElement>('button'))
      .find(button => button.textContent === 'Rotate')
    act(() => {
      setInput(createInputs[0], 'PENDING_TOKEN')
      setInput(createInputs[1], 'second-sensitive-value')
      rotateStart?.click()
    })
    const rotateValue = container.querySelector<HTMLInputElement>('#rotate-secret-EXISTING_TOKEN')
    act(() => setInput(rotateValue!, 'replacement-sensitive-value'))

    await act(async () => {
      root.render(
        <ProjectSecretsPanel
          projectId="project-2"
          projectName="Billing"
          canCreate
          canRotate
        />,
      )
    })
    await flushPromises()

    createInputs = container.querySelectorAll<HTMLInputElement>('.project-secret-create input')
    expect(createInputs[0].value).toBe('')
    expect(createInputs[1].value).toBe('')
    expect(container.querySelector('.project-secret-rotate')).toBeNull()
    expect(container.textContent).not.toContain('TEMP_TOKEN was created')
    expect(apiMock.listProjectSecrets).toHaveBeenLastCalledWith('project-2')
  })

  it('keeps last-good metadata and the committed secret when reconciliation fails', async () => {
    apiMock.listProjectSecrets
      .mockResolvedValueOnce({
        project_id: 'project-1',
        capabilities: {
          provider: 'encrypted_database',
          writable: true,
          create_supported: true,
          replace_supported: true,
          source_secret_migration_policy_enabled: false,
        },
        secrets: [{ name: 'EXISTING_TOKEN', provider: 'encrypted_database', writable: true }],
        count: 1,
      })
      .mockRejectedValueOnce(new Error('metadata service unavailable'))
    apiMock.createProjectSecrets.mockResolvedValueOnce({
      project_id: 'project-1',
      secrets: [{ name: 'NEW_TOKEN', provider: 'encrypted_database', writable: true }],
      count: 2,
    })

    await act(async () => {
      root.render(<ProjectSecretsPanel projectId="project-1" projectName="Checkout" canCreate canRotate />)
    })
    await flushPromises()

    const inputs = container.querySelectorAll<HTMLInputElement>('.project-secret-create input')
    act(() => {
      setInput(inputs[0], 'NEW_TOKEN')
      setInput(inputs[1], 'secret-value')
    })
    const create = Array.from(container.querySelectorAll<HTMLButtonElement>('button'))
      .find(button => button.textContent === 'Create secret')
    await act(async () => create?.click())
    await flushPromises()

    expect(container.textContent).toContain('EXISTING_TOKEN')
    expect(container.textContent).toContain('NEW_TOKEN')
    expect(container.textContent).toContain('metadata service unavailable')
    expect(container.textContent).toContain('Retry secret metadata')
    expect(apiMock.createProjectSecrets).toHaveBeenCalledTimes(1)
  })

  it('keeps a committed secret when the follow-up metadata response is stale', async () => {
    const staleCatalog = {
      project_id: 'project-1',
      capabilities: {
        provider: 'encrypted_database',
        writable: true,
        create_supported: true,
        replace_supported: true,
        source_secret_migration_policy_enabled: false,
      },
      secrets: [{ name: 'EXISTING_TOKEN', provider: 'encrypted_database', writable: true, updated_at: '2026-07-01T00:00:00Z' }],
      count: 1,
    }
    apiMock.listProjectSecrets.mockResolvedValue(staleCatalog)
    apiMock.createProjectSecrets.mockResolvedValueOnce({
      project_id: 'project-1',
      secrets: [{ name: 'NEW_TOKEN', provider: 'encrypted_database', writable: true, updated_at: '2026-07-03T00:00:00Z' }],
      count: 2,
    })
    await act(async () => root.render(<ProjectSecretsPanel projectId="project-1" projectName="Checkout" canCreate canRotate />))
    await flushPromises()

    const inputs = container.querySelectorAll<HTMLInputElement>('.project-secret-create input')
    act(() => {
      setInput(inputs[0], 'NEW_TOKEN')
      setInput(inputs[1], 'secret-value')
    })
    const create = Array.from(container.querySelectorAll<HTMLButtonElement>('button'))
      .find(button => button.textContent === 'Create secret')
    await act(async () => create?.click())
    await flushPromises()

    expect(apiMock.listProjectSecrets).toHaveBeenCalledTimes(2)
    expect(container.textContent).toContain('EXISTING_TOKEN')
    expect(container.textContent).toContain('NEW_TOKEN')
  })

  it('ignores an old mutation completion after an A to B to A cycle', async () => {
    let resolveOldCreate!: (value: unknown) => void
    const oldCreate = new Promise(resolve => { resolveOldCreate = resolve })
    apiMock.createProjectSecrets
      .mockReturnValueOnce(oldCreate)
      .mockRejectedValueOnce(new Error('new A write failed'))
    apiMock.listProjectSecrets.mockImplementation(async (projectId: string) => ({
      project_id: projectId,
      capabilities: {
        provider: 'encrypted_database',
        writable: true,
        create_supported: true,
        replace_supported: true,
        source_secret_migration_policy_enabled: false,
      },
      secrets: [{ name: 'EXISTING_TOKEN', provider: 'encrypted_database', writable: true }],
      count: 1,
    }))

    await act(async () => root.render(<ProjectSecretsPanel projectId="project-1" projectName="A" canCreate canRotate />))
    await flushPromises()
    let inputs = container.querySelectorAll<HTMLInputElement>('.project-secret-create input')
    act(() => {
      setInput(inputs[0], 'OLD_A')
      setInput(inputs[1], 'old-value')
    })
    let create = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Create secret')
    act(() => create?.click())

    await act(async () => root.render(<ProjectSecretsPanel projectId="project-2" projectName="B" canCreate canRotate />))
    await flushPromises()
    await act(async () => root.render(<ProjectSecretsPanel projectId="project-1" projectName="A" canCreate canRotate />))
    await flushPromises()
    inputs = container.querySelectorAll<HTMLInputElement>('.project-secret-create input')
    act(() => {
      setInput(inputs[0], 'NEW_A')
      setInput(inputs[1], 'new-value')
    })
    create = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Create secret')
    await act(async () => create?.click())
    await flushPromises()
    expect(container.textContent).toContain('new A write failed')

    await act(async () => {
      resolveOldCreate({
        project_id: 'project-1',
        secrets: [{ name: 'OLD_A', provider: 'encrypted_database', writable: true }],
        count: 2,
      })
      await Promise.resolve()
    })

    inputs = container.querySelectorAll<HTMLInputElement>('.project-secret-create input')
    expect(inputs[0].value).toBe('NEW_A')
    expect(inputs[1].value).toBe('new-value')
    expect(container.textContent).toContain('new A write failed')
    expect(container.textContent).not.toContain('OLD_A was created')
  })

  it('rejects a stale A response after an A to B to A scope cycle', async () => {
    let resolveFirstA!: (value: unknown) => void
    const firstA = new Promise(resolve => { resolveFirstA = resolve })
    let aCalls = 0
    apiMock.listProjectSecrets.mockImplementation((projectId: string) => {
      if (projectId === 'project-1') {
        aCalls += 1
        if (aCalls === 1) return firstA
        return Promise.resolve({
          project_id: projectId,
          capabilities: { provider: 'latest-provider', writable: true, create_supported: true, replace_supported: true },
          secrets: [{ name: 'LATEST_A', provider: 'latest-provider', writable: true }],
          count: 1,
        })
      }
      return Promise.resolve({
        project_id: projectId,
        capabilities: { provider: 'provider-b', writable: true, create_supported: true, replace_supported: true },
        secrets: [{ name: 'PROJECT_B', provider: 'provider-b', writable: true }],
        count: 1,
      })
    })

    await act(async () => root.render(<ProjectSecretsPanel projectId="project-1" projectName="A" canCreate canRotate />))
    await flushPromises()
    await act(async () => root.render(<ProjectSecretsPanel projectId="project-2" projectName="B" canCreate canRotate />))
    await flushPromises()
    await act(async () => root.render(<ProjectSecretsPanel projectId="project-1" projectName="A" canCreate canRotate />))
    await flushPromises()
    expect(container.textContent).toContain('LATEST_A')

    await act(async () => {
      resolveFirstA({
        project_id: 'project-1',
        capabilities: { provider: 'stale-provider', writable: true, create_supported: true, replace_supported: true },
        secrets: [{ name: 'STALE_A', provider: 'stale-provider', writable: true }],
        count: 1,
      })
      await Promise.resolve()
    })
    expect(container.textContent).toContain('LATEST_A')
    expect(container.textContent).not.toContain('STALE_A')
  })

  it('creates a secret with bound values and lists them with copyable references', async () => {
    apiMock.listProjectSecrets.mockResolvedValue({
      project_id: 'project-1',
      capabilities: { provider: 'encrypted_database', writable: true, create_supported: true, replace_supported: true, bound_values_supported: true, source_secret_migration_policy_enabled: false },
      secrets: [{ name: 'CRM_LOGIN', provider: 'encrypted_database', writable: true, bound_values: [{ name: 'username', value: 'svc_load' }], bound_values_revision: 'rev-1' }],
      count: 1,
    })
    await act(async () => {
      root.render(<ProjectSecretsPanel projectId="project-1" projectName="Checkout" canCreate canRotate={false} />)
    })
    await flushPromises()
    expect(container.textContent).toContain('username: svc_load')
    expect(container.querySelector('[aria-label="Copy reference {{secret.CRM_LOGIN:username}}"]')).not.toBeNull()

    const createInputs = container.querySelectorAll<HTMLInputElement>('.project-secret-create > label input')
    act(() => {
      setInput(createInputs[0], 'erp login')
      setInput(createInputs[1], 'erp-password')
    })
    const addBound = Array.from(container.querySelectorAll<HTMLButtonElement>('.project-secret-create button')).find(button => button.textContent === 'Add bound value')
    await act(async () => addBound?.click())
    const boundInputs = container.querySelectorAll<HTMLInputElement>('.project-secret-create .secret-bound-value-row input')
    act(() => setInput(boundInputs[0], 'password'))
    act(() => setInput(boundInputs[1], 'x'))
    const createButton = () => Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Create secret')
    expect(container.textContent).toContain('looks like a credential')
    expect(createButton()?.disabled).toBe(true)
    act(() => setInput(boundInputs[0], 'Domain'))
    act(() => setInput(boundInputs[1], 'CORP'))
    await act(async () => createButton()?.click())
    await flushPromises()
    expect(apiMock.createProjectSecrets).toHaveBeenCalledWith('project-1', [{
      name: 'ERP_LOGIN',
      value: 'erp-password',
      bound_values: [{ name: 'domain', value: 'CORP' }],
    }])
  })

  describe('a bound value repeating the secret value', () => {
    const repeated = 'Bound value "username" is the same as the secret value'
    const button = (label: string) => Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(item => item.textContent === label)
    beforeEach(() => {
      apiMock.listProjectSecrets.mockResolvedValue({
        project_id: 'project-1',
        capabilities: { provider: 'encrypted_database', writable: true, create_supported: true, replace_supported: true, bound_values_supported: true, source_secret_migration_policy_enabled: false },
        secrets: [{ name: 'CRM_LOGIN', provider: 'encrypted_database', writable: true, bound_values: [{ name: 'username', value: 'svc_load' }], bound_values_revision: 'rev-1' }],
        count: 1,
      })
    })

    it('blocks create', async () => {
      await act(async () => {
        root.render(<ProjectSecretsPanel projectId="project-1" projectName="Checkout" canCreate canRotate={false} />)
      })
      await flushPromises()
      const createInputs = container.querySelectorAll<HTMLInputElement>('.project-secret-create > label input')
      act(() => {
        setInput(createInputs[0], 'erp login')
        setInput(createInputs[1], 'erp-password')
      })
      await act(async () => Array.from(container.querySelectorAll<HTMLButtonElement>('.project-secret-create button')).find(item => item.textContent === 'Add bound value')?.click())
      const boundInputs = container.querySelectorAll<HTMLInputElement>('.project-secret-create .secret-bound-value-row input')
      act(() => setInput(boundInputs[0], 'username'))
      act(() => setInput(boundInputs[1], 'erp-password'))
      expect(container.querySelector('.project-secret-create')?.textContent).toContain(repeated)
      expect(button('Create secret')?.disabled).toBe(true)
      act(() => setInput(boundInputs[1], 'erp_user'))
      expect(container.querySelector('.project-secret-create')?.textContent).not.toContain(repeated)
      expect(button('Create secret')?.disabled).toBe(false)
    })

    it('blocks a rotation to a kept or an edited bound value', async () => {
      await act(async () => {
        root.render(<ProjectSecretsPanel projectId="project-1" projectName="Checkout" canCreate canRotate />)
      })
      await flushPromises()
      await act(async () => Array.from(container.querySelectorAll<HTMLButtonElement>('.project-secret-row button')).find(item => item.textContent === 'Rotate')!.click())
      const rotateValue = container.querySelector<HTMLInputElement>('#rotate-secret-CRM_LOGIN')!
      const rotate = () => container.querySelector<HTMLButtonElement>('.project-secret-rotate .btn-primary')!
      const rotateForm = () => container.querySelector('.project-secret-rotate')?.textContent || ''
      act(() => setInput(rotateValue, 'svc_load'))
      expect(rotateForm(), 'a kept bound value').toContain(repeated)
      expect(rotate().disabled).toBe(true)
      act(() => setInput(rotateValue, 'pw-new'))
      expect(rotateForm()).not.toContain(repeated)
      expect(rotate().disabled).toBe(false)

      await act(async () => {
        const details = container.querySelector<HTMLDetailsElement>('.project-secret-rotate details')!
        details.open = true
        details.dispatchEvent(new Event('toggle'))
      })
      const boundInputs = container.querySelectorAll<HTMLInputElement>('.project-secret-rotate .secret-bound-value-row input')
      expect(boundInputs[1]?.value).toBe('svc_load')
      act(() => setInput(boundInputs[1], 'pw-new'))
      expect(rotateForm(), 'an edited bound value').toContain(repeated)
      expect(rotate().disabled).toBe(true)
      await act(async () => rotate().click())
      expect(apiMock.rotateProjectSecret).not.toHaveBeenCalled()
    })
  })

  it('lets an editor change bound values with the current revision and reloads on a conflict', async () => {
    apiMock.listProjectSecrets.mockResolvedValue({
      project_id: 'project-1',
      capabilities: { provider: 'encrypted_database', writable: true, create_supported: true, replace_supported: true, bound_values_supported: true, source_secret_migration_policy_enabled: false },
      secrets: [{ name: 'CRM_LOGIN', provider: 'encrypted_database', writable: true, bound_values: [{ name: 'username', value: 'svc_load' }], bound_values_revision: 'rev-1' }],
      count: 1,
    })
    apiMock.updateProjectSecretBoundValues.mockRejectedValueOnce(new ApiError('bound values changed; refresh the secret before saving', 409))
    await act(async () => {
      root.render(<ProjectSecretsPanel projectId="project-1" projectName="Checkout" canCreate canRotate={false} />)
    })
    await flushPromises()
    const edit = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Edit bound values')
    await act(async () => edit?.click())
    const valueInput = container.querySelectorAll<HTMLInputElement>('.project-secret-rotate .secret-bound-value-row input')[1]
    act(() => setInput(valueInput, 'svc_two'))
    const save = () => Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Save bound values')
    const loadsBefore = apiMock.listProjectSecrets.mock.calls.length
    await act(async () => save()?.click())
    await flushPromises()
    expect(apiMock.updateProjectSecretBoundValues).toHaveBeenCalledWith('project-1', 'CRM_LOGIN', {
      bound_values: [{ name: 'username', value: 'svc_two' }],
      expected_bound_values_revision: 'rev-1',
      expected_usage_revision: 'usage-1',
      acknowledge_shared_usage: undefined,
    })
    expect(container.textContent).toContain('refresh the secret before saving')
    expect(apiMock.listProjectSecrets.mock.calls.length).toBeGreaterThan(loadsBefore)
  })

  it('prefills an application override with the project secret bound values', async () => {
    apiMock.listProjectSecrets.mockResolvedValue({
      project_id: 'project-1',
      capabilities: { provider: 'encrypted_database', writable: true, create_supported: true, replace_supported: true, bound_values_supported: true, source_secret_migration_policy_enabled: false },
      secrets: [{ name: 'EXISTING_TOKEN', provider: 'encrypted_database', writable: true, bound_values: [{ name: 'username', value: 'project-user' }] }],
      count: 1,
    })
    apiMock.listApplicationSecrets.mockResolvedValue({
      application_id: 'app-1', project_id: 'project-1',
      capabilities: { provider: 'encrypted_database', writable: true, create_supported: true, replace_supported: true, bound_values_supported: true },
      secrets: [], count: 0,
    })
    await act(async () => {
      root.render(<ProjectSecretsPanel projectId="project-1" projectName="Checkout" applicationId="app-1" applicationName="Store" canCreate canRotate={false} />)
    })
    await flushPromises()
    const override = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Override in application')
    await act(async () => override?.click())
    const boundInputs = container.querySelectorAll<HTMLInputElement>('.project-secret-create .secret-bound-value-row input')
    expect(boundInputs[0]?.value).toBe('username')
    expect(boundInputs[1]?.value).toBe('project-user')
    expect(container.textContent).toContain('The application secret replaces the project secret and its bound values.')
  })

  it('keeps Create secret enabled to validate and focus missing Secret name or Secret value on submit', async () => {
    await act(async () => {
      root.render(<ProjectSecretsPanel projectId="project-1" projectName="Checkout" canCreate canRotate />)
    })
    await flushPromises()

    const createButton = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Create secret')!
    const nameInput = container.querySelectorAll<HTMLInputElement>('.project-secret-create input')[0]!
    const valueInput = container.querySelectorAll<HTMLInputElement>('.project-secret-create input')[1]!
    expect(createButton.disabled).toBe(false)

    // Submitting with empty Secret name highlights & focuses Secret name.
    await act(async () => {
      createButton.click()
    })
    expect(apiMock.createProjectSecrets).not.toHaveBeenCalled()
    expect(nameInput.getAttribute('aria-invalid')).toBe('true')
    expect(document.activeElement).toBe(nameInput)
    expect(container.textContent).toContain('Secret name is required.')

    // Providing Secret name clears its error and shifts focus to missing Secret value on submit.
    await act(async () => {
      setInput(nameInput, 'NEW_API_TOKEN')
    })
    expect(nameInput.getAttribute('aria-invalid')).toBe('false')
    await act(async () => {
      createButton.click()
    })
    expect(apiMock.createProjectSecrets).not.toHaveBeenCalled()
    expect(valueInput.getAttribute('aria-invalid')).toBe('true')
    expect(document.activeElement).toBe(valueInput)
    expect(container.textContent).toContain('Secret value is required.')

    // Filling Secret value clears value error synchronously.
    await act(async () => {
      setInput(valueInput, 'top-secret')
    })
    expect(valueInput.getAttribute('aria-invalid')).toBe('false')
    expect(valueInput.getAttribute('aria-describedby')).toBeNull()
  })

  it('blocks NavigationGuard Save changes rather than silently discarding bound-value-only create or rotate drafts', async () => {
    apiMock.listProjectSecrets.mockResolvedValue({
      project_id: 'project-1',
      capabilities: {
        provider: 'encrypted_database',
        writable: true,
        create_supported: true,
        replace_supported: true,
        bound_values_supported: true,
        source_secret_migration_policy_enabled: false,
      },
      secrets: [{
        name: 'CRM_LOGIN',
        provider: 'encrypted_database',
        writable: true,
        bound_values: [{ name: 'username', value: 'old_user' }],
      }],
      count: 1,
    })

    const proceed = vi.fn()
    function GuardHarness() {
      const { runGuarded } = useNavigationGuardRunner()
      return (
        <div>
          <button type="button" onClick={() => runGuarded(proceed)}>Leave page</button>
          <ProjectSecretsPanel projectId="project-1" projectName="Checkout" canCreate canRotate />
        </div>
      )
    }

    await act(async () => {
      root.render(<NavigationGuardProvider><GuardHarness /></NavigationGuardProvider>)
    })
    await flushPromises()

    // Case 1: Bound-value-only draft in Create secret (empty name/value).
    const addBoundBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('.project-secret-create button'))
      .find(button => button.textContent === 'Add bound value')!
    await act(async () => addBoundBtn.click())
    const boundInputs = container.querySelectorAll<HTMLInputElement>('.project-secret-create .secret-bound-value-row input')
    act(() => {
      setInput(boundInputs[0], 'username')
      setInput(boundInputs[1], 'load_user')
    })

    await act(async () => {
      Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Leave page')?.click()
    })
    expect(container.querySelector('.unsaved-changes-modal')).not.toBeNull()
    await act(async () => {
      Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Save changes')?.click()
    })
    await flushPromises()
    expect(proceed).not.toHaveBeenCalled()
    expect(container.textContent).toContain('Save did not complete')
    expect(container.textContent).toContain('Secret name is required.')

    // Discard create bound values, then open Rotate and change bound values without entering replacement value.
    await act(async () => {
      Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Keep editing')?.click()
    })
    await act(async () => {
      Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Remove')?.click()
    })
    const rotateBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('.project-secret-row button'))
      .find(button => button.textContent === 'Rotate')!
    await act(async () => rotateBtn.click())
    const changeBoundSummary = container.querySelector<HTMLElement>('.project-secret-rotate summary')!
    await act(async () => changeBoundSummary.click())
    const rotateBoundInputs = container.querySelectorAll<HTMLInputElement>('.project-secret-rotate .secret-bound-value-row input')
    act(() => setInput(rotateBoundInputs[1], 'new_user'))

    await act(async () => {
      Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Leave page')?.click()
    })
    expect(container.querySelector('.unsaved-changes-modal')).not.toBeNull()
    await act(async () => {
      Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Save changes')?.click()
    })
    await flushPromises()
    expect(proceed).not.toHaveBeenCalled()
    expect(container.textContent).toContain('Enter a new value to rotate CRM_LOGIN with these bound values, or change them with Edit bound values instead.')
  })

  it('disables create inputs and SecretBoundValuesEditor when canCreate is false or createSupported is false, and sets explicit create errors on form submit', async () => {
    apiMock.listProjectSecrets.mockResolvedValue({
      project_id: 'project-1',
      capabilities: {
        provider: 'encrypted_database',
        writable: true,
        create_supported: true,
        replace_supported: true,
        bound_values_supported: true,
        source_secret_migration_policy_enabled: false,
      },
      secrets: [],
      count: 0,
    })

    // Case 1: !canCreate disables create inputs and Add bound value, and form submit surfaces explicit permission error.
    await act(async () => {
      root.render(<ProjectSecretsPanel projectId="project-1" projectName="Checkout" canCreate={false} canRotate />)
    })
    await flushPromises()
    const createForm = container.querySelector<HTMLFormElement>('.project-secret-create')!
    const inputsNoPerm = createForm.querySelectorAll<HTMLInputElement>('input')
    expect(inputsNoPerm[0]?.disabled).toBe(true)
    expect(inputsNoPerm[1]?.disabled).toBe(true)
    const fieldsetNoPerm = createForm.querySelector<HTMLFieldSetElement>('fieldset.secret-bound-values-editor')
    expect(fieldsetNoPerm?.disabled).toBe(true)
    const addBoundNoPerm = Array.from(createForm.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent === 'Add bound value')
    expect(addBoundNoPerm?.matches(':disabled')).toBe(true)

    await act(async () => {
      createForm.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }))
    })
    expect(container.textContent).toContain('Current session can view secret metadata but cannot create values.')

    // Case 2: !createSupported with canCreate disables inputs & bound-value editor, and form submit surfaces explicit capability error.
    apiMock.listProjectSecrets.mockResolvedValue({
      project_id: 'project-1',
      capabilities: {
        provider: 'selective_provider',
        writable: true,
        create_supported: false,
        replace_supported: true,
        bound_values_supported: true,
        source_secret_migration_policy_enabled: false,
      },
      secrets: [],
      count: 0,
    })
    await act(async () => {
      root.render(<ProjectSecretsPanel key="unsupported" projectId="project-1" projectName="Checkout" canCreate canRotate />)
    })
    await flushPromises()
    const createFormUnsupported = container.querySelector<HTMLFormElement>('.project-secret-create')!
    const inputsUnsupported = createFormUnsupported.querySelectorAll<HTMLInputElement>('input')
    expect(inputsUnsupported[0]?.disabled).toBe(true)
    expect(inputsUnsupported[1]?.disabled).toBe(true)
    const fieldsetUnsupported = createFormUnsupported.querySelector<HTMLFieldSetElement>('fieldset.secret-bound-values-editor')
    expect(fieldsetUnsupported?.disabled).toBe(true)
    const addBoundUnsupported = Array.from(createFormUnsupported.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent === 'Add bound value')
    expect(addBoundUnsupported?.matches(':disabled')).toBe(true)

    await act(async () => {
      createFormUnsupported.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }))
    })
    expect(container.textContent).toContain('The configured provider does not support creating secrets.')
  })

  describe('bound-value drafts and copy', () => {
    const boundList = {
      project_id: 'project-1',
      capabilities: { provider: 'encrypted_database', writable: true, create_supported: true, replace_supported: true, bound_values_supported: true, source_secret_migration_policy_enabled: false },
      secrets: [{ name: 'CRM_LOGIN', provider: 'encrypted_database', writable: true, bound_values: [{ name: 'username', value: 'svc_load' }], bound_values_revision: 'rev-1' }],
      count: 1,
    }
    const renderGuarded = async () => {
      let registration: { guard: NavigationGuard; dirty: boolean } | undefined
      await act(async () => {
        root.render(
          <NavigationGuardRegisterContext.Provider value={(guard, dirty) => {
            registration = { guard, dirty }
            return () => undefined
          }}>
            <ProjectSecretsPanel projectId="project-1" projectName="Checkout" canCreate canRotate />
          </NavigationGuardRegisterContext.Provider>,
        )
      })
      await flushPromises()
      return () => registration
    }

    it('refuses to report a bound-value-only create draft as saved', async () => {
      apiMock.listProjectSecrets.mockResolvedValue(boundList)
      const registration = await renderGuarded()
      const addBound = Array.from(container.querySelectorAll<HTMLButtonElement>('.project-secret-create button')).find(button => button.textContent === 'Add bound value')
      await act(async () => addBound?.click())
      const boundInputs = container.querySelectorAll<HTMLInputElement>('.project-secret-create .secret-bound-value-row input')
      act(() => setInput(boundInputs[0], 'domain'))
      act(() => setInput(boundInputs[1], 'CORP'))
      await flushPromises()
      expect(registration()?.dirty).toBe(true)
      let saved: boolean | undefined
      await act(async () => { saved = await registration()!.guard.save() })
      expect(saved).toBe(false)
      expect(apiMock.createProjectSecrets).not.toHaveBeenCalled()
      expect(container.textContent).toContain('Enter the secret name and value to create it with these bound values, or discard the draft.')
    })

    it('refuses to report a rotation draft with only bound value edits as saved', async () => {
      apiMock.listProjectSecrets.mockResolvedValue(boundList)
      const registration = await renderGuarded()
      await act(async () => Array.from(container.querySelectorAll<HTMLButtonElement>('.project-secret-row button')).find(button => button.textContent === 'Rotate')!.click())
      const details = container.querySelector<HTMLDetailsElement>('.project-secret-rotate details')!
      await act(async () => {
        details.open = true
        details.dispatchEvent(new Event('toggle'))
      })
      const valueInput = container.querySelectorAll<HTMLInputElement>('.project-secret-rotate .secret-bound-value-row input')[1]
      act(() => setInput(valueInput, 'svc_two'))
      await flushPromises()
      expect(registration()?.dirty).toBe(true)
      let saved: boolean | undefined
      await act(async () => { saved = await registration()!.guard.save() })
      expect(saved).toBe(false)
      expect(apiMock.rotateProjectSecret).not.toHaveBeenCalled()
      expect(apiMock.updateProjectSecretBoundValues).not.toHaveBeenCalled()
      expect(container.textContent).toContain('Enter a new value to rotate CRM_LOGIN')
    })

    it('copies a reference without the async clipboard API and reports a failed copy', async () => {
      apiMock.listProjectSecrets.mockResolvedValue(boundList)
      const clipboard = Object.getOwnPropertyDescriptor(navigator, 'clipboard')
      const execCommand = Object.getOwnPropertyDescriptor(document, 'execCommand')
      Object.defineProperty(navigator, 'clipboard', { configurable: true, value: undefined })
      const copy = vi.fn(() => true)
      Object.defineProperty(document, 'execCommand', { configurable: true, value: copy })
      try {
        await act(async () => { root.render(<ProjectSecretsPanel projectId="project-1" projectName="Checkout" canCreate canRotate={false} />) })
        await flushPromises()
        const button = container.querySelector<HTMLButtonElement>('[aria-label="Copy reference {{secret.CRM_LOGIN:username}}"]')!
        await act(async () => button.click())
        await flushPromises()
        expect(copy).toHaveBeenCalledWith('copy')
        expect(container.textContent).toContain('Copied {{secret.CRM_LOGIN:username}}.')

        copy.mockReturnValue(false)
        await act(async () => button.click())
        await flushPromises()
        expect(container.textContent).toContain('Could not copy to the clipboard')
      } finally {
        if (clipboard) Object.defineProperty(navigator, 'clipboard', clipboard)
        else delete (navigator as { clipboard?: unknown }).clipboard
        if (execCommand) Object.defineProperty(document, 'execCommand', execCommand)
        else delete (document as { execCommand?: unknown }).execCommand
      }
    })
  })

  it('hides and disables the create form including bound values when the provider is read-only', async () => {
    apiMock.listProjectSecrets.mockResolvedValue({
      project_id: 'project-1',
      capabilities: {
        provider: 'environment',
        writable: false,
        create_supported: true,
        replace_supported: false,
        bound_values_supported: true,
        source_secret_migration_policy_enabled: false,
      },
      secrets: [],
      count: 0,
    })

    await act(async () => {
      root.render(<ProjectSecretsPanel projectId="project-1" projectName="Checkout" canCreate canRotate />)
    })
    await flushPromises()

    const form = container.querySelector<HTMLFormElement>('.project-secret-create')!
    expect(form.hidden).toBe(true)
    const inputs = form.querySelectorAll<HTMLInputElement>('input')
    expect(inputs[0].disabled).toBe(true)
    expect(inputs[1].disabled).toBe(true)
    expect(form.querySelector<HTMLFieldSetElement>('fieldset.secret-bound-values-editor')?.disabled).toBe(true)
    expect(form.querySelector<HTMLButtonElement>('button[type="submit"]')?.disabled).toBe(true)

    // @ts-expect-error Vitest runs in Node, but the dashboard app tsconfig intentionally omits Node types.
    const { readFileSync } = await import('node:fs')
    const cwd = (globalThis as typeof globalThis & { process: { cwd: () => string } }).process.cwd()
    const css = readFileSync(`${cwd}/src/components/ProjectSecretsPanel.css`, 'utf8') as string
    expect(css).toMatch(/\.project-secret-create\[hidden\]\s*\{[^}]*display:\s*none/i)
  })
})
