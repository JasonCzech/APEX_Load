// @vitest-environment jsdom

import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { NavigationGuardProvider } from '../hooks/NavigationGuardRoot'
import { useNavigationGuardRunner } from '../hooks/NavigationGuardProvider'
import ComputeInfrastructureCard from './ComputeInfrastructureCard'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

const computeApi = {
  listCloudConnections: vi.fn(),
  listExecutionTargets: vi.fn(),
  createCloudConnection: vi.fn(),
  updateCloudConnection: vi.fn(),
  createExecutionTarget: vi.fn(),
  updateExecutionTarget: vi.fn(),
  testExecutionTarget: vi.fn(),
}

vi.mock('../hooks/api/useComputeApi', () => ({ useComputeApi: () => computeApi }))

let container: HTMLDivElement
let root: Root

beforeEach(() => {
  container = document.createElement('div')
  document.body.appendChild(container)
  root = createRoot(container)
  computeApi.listCloudConnections.mockResolvedValue({
    cloud_connections: [{ id: 'azure-1', name: 'Azure', provider: 'azure', auth_mode: 'azure_identity', credential_source: 'workload_identity', has_client_secret: false, has_aws_external_id: false, status: 'active', created_at: '', updated_at: '' }],
    total: 1,
  })
  computeApi.listExecutionTargets.mockResolvedValue({ execution_targets: [], total: 0 })
})

afterEach(() => {
  act(() => root.unmount())
  container.remove()
  vi.clearAllMocks()
})

async function flush() {
  await act(async () => {
    await Promise.resolve()
    await Promise.resolve()
  })
}

describe('ComputeInfrastructureCard', () => {
  it('explains unavailable Azure direct connectivity and exposes AWS public-IP placement', async () => {
    await act(async () => root.render(<ComputeInfrastructureCard canManage />))
    await flush()
    const open = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Execution Target')
    await act(async () => open?.dispatchEvent(new MouseEvent('click', { bubbles: true })))

    const connectivity = Array.from(container.querySelectorAll<HTMLSelectElement>('select')).find(select => select.parentElement?.textContent?.includes('Connectivity'))
    const disabledDirect = Array.from(connectivity?.options || []).find(option => option.value === 'direct')
    expect(disabledDirect?.disabled).toBe(true)
    expect(disabledDirect?.textContent).toContain('no stable address')

    const runtime = Array.from(container.querySelectorAll<HTMLSelectElement>('select')).find(select => select.parentElement?.textContent?.includes('Runtime'))
    await act(async () => {
      if (runtime) {
        runtime.value = 'aws_ecs_fargate'
        runtime.dispatchEvent(new Event('change', { bubbles: true }))
      }
    })
    expect(container.textContent).toContain('Public IP assignment')
    const publicIP = Array.from(container.querySelectorAll<HTMLSelectElement>('select')).find(select => select.parentElement?.textContent?.includes('Public IP assignment'))
    expect(publicIP?.value).toBe('disabled')
  })

  it('guards unsaved cloud connection drafts on navigation', async () => {
    const proceed = vi.fn()
    function Harness() {
      const { runGuarded } = useNavigationGuardRunner()
      return (
        <>
          <button type="button" onClick={() => runGuarded(proceed)}>Leave</button>
          <ComputeInfrastructureCard canManage />
        </>
      )
    }
    await act(async () => root.render(<NavigationGuardProvider><Harness /></NavigationGuardProvider>))
    await flush()

    const leaveBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent === 'Leave')!
    const openConn = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent === 'Cloud Connection')!
    await act(async () => openConn.click())
    const nameInput = container.querySelector('[aria-label="Cloud connection editor"] input') as HTMLInputElement
    await act(async () => {
      const proto = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')
      proto?.set?.call(nameInput, 'Prod Azure')
      nameInput.dispatchEvent(new Event('input', { bubbles: true }))
      nameInput.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await act(async () => leaveBtn.click())
    expect(proceed).not.toHaveBeenCalled()
    expect(document.querySelector('[role="dialog"]')?.textContent).toContain('Unsaved cloud connection, execution target, or manifest changes')
    await act(async () => {
      const discardBtn = Array.from(document.querySelectorAll('[role="dialog"] button')).find(b => b.textContent === 'Discard changes') as HTMLButtonElement | undefined
      discardBtn?.click()
    })
    expect(proceed).toHaveBeenCalledTimes(1)
    expect(container.querySelector('[aria-label="Cloud connection editor"]')).toBeNull()
  })

  it('closes the Terraform manifest editor when toggling closed and choosing Discard', async () => {
    await act(async () => root.render(<NavigationGuardProvider><ComputeInfrastructureCard canManage /></NavigationGuardProvider>))
    await flush()

    const manifestBtn = () => Array.from(container.querySelectorAll<HTMLButtonElement>('button'))
      .find(b => b.textContent === 'Import Terraform Manifest')!
    await act(async () => manifestBtn().click())
    const textarea = container.querySelector('textarea')!
    await act(async () => {
      const proto = Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value')
      proto?.set?.call(textarea, '{"cloud_connection":{}}')
      textarea.dispatchEvent(new Event('input', { bubbles: true }))
    })

    await act(async () => manifestBtn().click())
    expect(document.querySelector('[role="dialog"]')).not.toBeNull()
    await act(async () => {
      const discardBtn = Array.from(document.querySelectorAll('[role="dialog"] button'))
        .find(b => b.textContent === 'Discard changes') as HTMLButtonElement | undefined
      discardBtn?.click()
    })
    expect(container.querySelector('textarea')).toBeNull()
  })
  it('keeps each Terraform target\'s execution slot when importing the manifest', async () => {
    computeApi.createCloudConnection.mockResolvedValue({ id: 'apex-aws', name: 'apex AWS', provider: 'aws', auth_mode: 'aws_ambient', status: 'active', created_at: '', updated_at: '' })
    computeApi.createExecutionTarget.mockResolvedValue({ id: 'apex-ecs-generators', name: 'apex-ecs-generators' })
    await act(async () => root.render(<ComputeInfrastructureCard canManage />))
    await flush()
    const button = (label: string) => Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent === label)!
    await act(async () => button('Import Terraform Manifest').click())
    const textarea = container.querySelector('textarea')!
    await act(async () => {
      const proto = Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value')
      proto?.set?.call(textarea, JSON.stringify({
        cloud_connection: { id: 'apex-aws', name: 'apex AWS', provider: 'aws', auth_mode: 'aws_ambient', aws_region: 'us-east-1', status: 'active' },
        execution_targets: [{
          id: 'apex-ecs-generators', name: 'apex-ecs-generators', kind: 'aws_ecs_fargate', connectivity_mode: 'direct',
          standing_owner: 'apex', burst_owner: 'apex', archive_mode: 'controller_pull', status: 'active', execution_slot: 2,
          aws_ecs_fargate: { cluster: 'apex', warm_service: 'apex-gen', expected_task_role_arn: 'arn:aws:iam::123456789012:role/gen' },
        }],
      }))
      textarea.dispatchEvent(new Event('input', { bubbles: true }))
    })
    await act(async () => button('Import').click())
    await flush()
    expect(computeApi.createExecutionTarget).toHaveBeenCalledTimes(1)
    expect(computeApi.createExecutionTarget.mock.calls[0][0]).toMatchObject({ id: 'apex-ecs-generators', execution_slot: 2, cloud_connection_id: 'apex-aws' })
  })

  it('shows the warnings each imported execution target save returns, naming the target', async () => {
    const warning = 'Cannot verify yet that generator target(s) gen-flaky.gen.svc:9090 belong to no other controller slot.'
    computeApi.createCloudConnection.mockResolvedValue({ id: 'apex-aws', name: 'apex AWS', provider: 'aws', auth_mode: 'aws_ambient', status: 'active', created_at: '', updated_at: '' })
    computeApi.createExecutionTarget
      .mockResolvedValueOnce({ id: 'gen-static-a', name: 'gen-static-a', warnings: [warning] })
      .mockResolvedValueOnce({ id: 'gen-static-b', name: 'gen-static-b' })
    await act(async () => root.render(<ComputeInfrastructureCard canManage />))
    await flush()
    const button = (label: string) => Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent === label)!
    await act(async () => button('Import Terraform Manifest').click())
    const textarea = container.querySelector('textarea')!
    const staticTarget = (id: string) => ({ id, name: id, kind: 'static', connectivity_mode: 'direct', standing_owner: 'apex', burst_owner: 'disabled', archive_mode: 'controller_pull', status: 'active', static: { targets: ['gen-flaky.gen.svc:9090'] } })
    await act(async () => {
      const proto = Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value')
      proto?.set?.call(textarea, JSON.stringify({
        cloud_connection: { id: 'apex-aws', name: 'apex AWS', provider: 'aws', auth_mode: 'aws_ambient', aws_region: 'us-east-1', status: 'active' },
        execution_targets: [staticTarget('gen-static-a'), staticTarget('gen-static-b')],
      }))
      textarea.dispatchEvent(new Event('input', { bubbles: true }))
    })
    await act(async () => button('Import').click())
    await flush()

    expect(computeApi.createExecutionTarget).toHaveBeenCalledTimes(2)
    const notice = container.querySelector<HTMLElement>('[data-testid="save-warnings"]')
    expect(notice?.getAttribute('role')).toBe('status')
    expect(notice?.textContent).toContain(`gen-static-a: ${warning}`)
    expect(notice?.textContent).not.toContain('gen-static-b')
    expect(container.querySelector('[role="alert"]')).toBeNull()
    await act(async () => button('Dismiss').click())
    expect(container.querySelector('[data-testid="save-warnings"]')).toBe(notice)
    expect(notice?.textContent).toBe('')
  })

  it('clears the warnings of an execution target save when a target test starts', async () => {
    const warning = 'Cannot verify yet that generator target(s) gen-flaky.gen.svc:9090 belong to no other controller slot.'
    const saved = { id: 'gen-static-a', name: 'gen-static-a', kind: 'static', connectivity_mode: 'direct', standing_owner: 'apex', burst_owner: 'disabled', archive_mode: 'controller_pull', status: 'active', static: { targets: ['gen-flaky.gen.svc:9090'] }, capabilities: {}, enrollment_token_configured: false, created_at: '', updated_at: '' }
    computeApi.listExecutionTargets.mockResolvedValue({ execution_targets: [saved], total: 1 })
    computeApi.updateExecutionTarget.mockResolvedValue({ ...saved, warnings: [warning] })
    computeApi.testExecutionTarget.mockRejectedValue(new Error('target test failed'))
    await act(async () => root.render(<ComputeInfrastructureCard canManage />))
    await flush()
    const button = (label: string) => Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent === label)!
    await act(async () => button('Import Terraform Manifest').click())
    const textarea = container.querySelector('textarea')!
    await act(async () => {
      const proto = Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value')
      proto?.set?.call(textarea, JSON.stringify({
        cloud_connection: { id: 'apex-aws', name: 'apex AWS', provider: 'aws', auth_mode: 'aws_ambient', aws_region: 'us-east-1', status: 'active' },
        execution_targets: [{ ...saved, capabilities: undefined, enrollment_token_configured: undefined, created_at: undefined, updated_at: undefined }],
      }))
      textarea.dispatchEvent(new Event('input', { bubbles: true }))
    })
    computeApi.createCloudConnection.mockResolvedValue({ id: 'apex-aws', name: 'apex AWS', provider: 'aws', auth_mode: 'aws_ambient', status: 'active', created_at: '', updated_at: '' })
    await act(async () => button('Import').click())
    await flush()
    const region = container.querySelector<HTMLElement>('[data-testid="save-warnings"]')
    expect(computeApi.updateExecutionTarget).toHaveBeenCalledTimes(1)
    expect(region?.textContent).toContain(`gen-static-a: ${warning}`)

    await act(async () => button('Test').click())
    await flush()
    expect(computeApi.testExecutionTarget).toHaveBeenCalledWith('gen-static-a')
    expect(region?.textContent).toBe('')
  })
})
