// @vitest-environment jsdom

import { act } from 'react'
import { createRoot, Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import DomainDeploymentTargetCard from './DomainDeploymentTargetCard'
import { conflictingPoolsFromError } from './deploymentTargetModel'
import { ApiError } from '../hooks/apiClient'
import { NavigationGuardProvider } from '../hooks/NavigationGuardRoot'
import { useNavigationGuardRunner } from '../hooks/NavigationGuardProvider'
import type { ClusterConnection } from '../types/cluster'
import type { ExecutionTarget } from '../types/compute'
import type { DomainDeploymentTarget } from '../types/deploymentTarget'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

const deploymentTargetsApiMock = {
  listDeploymentTargets: vi.fn(),
  getDeploymentTarget: vi.fn(),
  updateDeploymentTarget: vi.fn(),
  clearDeploymentTarget: vi.fn(),
}
const clustersApiMock = { listClusters: vi.fn() }
const fleetApiMock = { listFleetPools: vi.fn() }
const computeApiMock = { listExecutionTargets: vi.fn() }

vi.mock('../hooks/api/useDeploymentTargetsApi', () => ({
  useDeploymentTargetsApi: () => deploymentTargetsApiMock,
}))
vi.mock('../hooks/api/useClustersApi', () => ({ useClustersApi: () => clustersApiMock }))
vi.mock('../hooks/api/useFleetApi', () => ({ useFleetApi: () => fleetApiMock }))
vi.mock('../hooks/api/useComputeApi', () => ({ useComputeApi: () => computeApiMock }))

let container: HTMLElement
let root: Root

function cluster(id: string, kind: ClusterConnection['kind']): ClusterConnection {
  return {
    id,
    name: `${id}-name`,
    kind,
    namespace: 'apex',
    tls_mode: 'system_roots',
    auth_mode: kind === 'eks' ? 'aws_iam' : 'azure_service_principal',
    status: 'active',
    has_client_secret: false,
    credential_source: 'unset',
    created_at: '2026-08-06T00:00:00Z',
    updated_at: '2026-08-06T00:00:00Z',
  }
}

function target(overrides: Partial<DomainDeploymentTarget> = {}): DomainDeploymentTarget {
  return {
    domain_id: 'domain-1',
    domain_name: 'Payments',
    configured: false,
    scoped_pool_count: 0,
    ...overrides,
  }
}

function executionTarget(id: string, kind: ExecutionTarget['kind']): ExecutionTarget {
  return {
    id,
    name: `${id}-name`,
    kind,
    connectivity_mode: kind === 'kubernetes' ? 'direct' : 'reverse',
    standing_owner: 'apex',
    burst_owner: 'apex',
    archive_mode: 'controller_pull',
    enrollment_token_configured: false,
    status: 'active',
    capabilities: {
      can_scale: true,
      can_launch: true,
      can_reach_directly: kind === 'kubernetes',
      supports_reverse: kind !== 'kubernetes',
      supports_spot: false,
    },
    created_at: '2026-08-06T00:00:00Z',
    updated_at: '2026-08-06T00:00:00Z',
  }
}

async function flush() {
  await act(async () => {
    await Promise.resolve()
    await Promise.resolve()
  })
}

async function render(canManage = true) {
  await act(async () => {
    root.render(<DomainDeploymentTargetCard domainId="domain-1" domainName="Payments" canManage={canManage} />)
  })
  await flush()
}

function buttonByText(text: string): HTMLButtonElement | undefined {
  return Array.from(container.querySelectorAll('button')).find((button) =>
    (button.textContent ?? '').includes(text),
  )
}

beforeEach(() => {
  container = document.createElement('div')
  document.body.appendChild(container)
  root = createRoot(container)
  vi.clearAllMocks()
  deploymentTargetsApiMock.getDeploymentTarget.mockResolvedValue(target())
  clustersApiMock.listClusters.mockResolvedValue({
    clusters: [cluster('c-aks', 'aks'), cluster('c-eks', 'eks')],
    total: 2,
  })
  fleetApiMock.listFleetPools.mockResolvedValue({ fleet_pools: [], count: 0 })
  computeApiMock.listExecutionTargets.mockResolvedValue({ execution_targets: [], total: 0 })
})

afterEach(() => {
  act(() => root.unmount())
  container.remove()
})

describe('DomainDeploymentTargetCard', () => {
  it('renders an unconfigured domain as unconstrained rather than as an error', async () => {
    await render()
    expect(container.textContent).toContain('Unconstrained')
    expect(container.querySelector('[role="alert"]')).toBeNull()
  })

  it('offers only the clusters the chosen provider permits', async () => {
    await render()
    const selects = container.querySelectorAll('select')
    const providerSelect = selects[0] as HTMLSelectElement
    const clusterSelect = selects[1] as HTMLSelectElement

    await act(async () => {
      providerSelect.value = 'aws_eks'
      providerSelect.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await flush()

    const options = Array.from(clusterSelect.querySelectorAll('option')).map((option) => option.value)
    expect(options).toContain('c-eks')
    expect(options).not.toContain('c-aks')
  })

  it('saves the selected provider', async () => {
    deploymentTargetsApiMock.updateDeploymentTarget.mockResolvedValue(
      target({ configured: true, provider: 'aws_eks', updated_at: '2026-08-06T02:00:00Z' }),
    )
    await render()

    const providerSelect = container.querySelectorAll('select')[0] as HTMLSelectElement
    await act(async () => {
      providerSelect.value = 'aws_eks'
      providerSelect.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await flush()

    await act(async () => {
      buttonByText('Save deployment target')?.click()
    })
    await flush()

    expect(deploymentTargetsApiMock.updateDeploymentTarget).toHaveBeenCalledWith(
      'domain-1',
      expect.objectContaining({ provider: 'aws_eks' }),
    )
    // A first write must NOT carry a concurrency token.
    const [, payload] = deploymentTargetsApiMock.updateDeploymentTarget.mock.calls[0]
    expect('updated_at' in payload).toBe(false)
  })

  it('offers only normalized execution targets allowed by the selected provider', async () => {
    computeApiMock.listExecutionTargets.mockResolvedValue({
      execution_targets: [
        executionTarget('target-azure', 'azure_container_apps'),
        executionTarget('target-aws', 'aws_ecs_fargate'),
      ],
      total: 2,
    })
    await render()

    const providerSelect = container.querySelectorAll('select')[0] as HTMLSelectElement
    await act(async () => {
      providerSelect.value = 'aws_ecs_fargate'
      providerSelect.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await flush()

    const targetSelect = container.querySelectorAll('select')[2] as HTMLSelectElement
    const options = Array.from(targetSelect.querySelectorAll('option')).map((option) => option.value)
    expect(options).toContain('target-aws')
    expect(options).not.toContain('target-azure')
  })

  it('blocks Save and lists the conflicts when a pool is bound to another cloud', async () => {
    fleetApiMock.listFleetPools.mockResolvedValue({
      fleet_pools: [
        {
          id: 'pool-1',
          name: 'east-http',
          cloud_provider: 'azure',
          status: 'active',
          domain_id: 'domain-1',
          cluster_id: 'c-aks',
          created_at: '2026-08-06T00:00:00Z',
          updated_at: '2026-08-06T00:00:00Z',
        },
      ],
      count: 1,
    })
    await render()

    const providerSelect = container.querySelectorAll('select')[0] as HTMLSelectElement
    await act(async () => {
      providerSelect.value = 'aws_eks'
      providerSelect.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await flush()

    expect(container.querySelector('[data-testid="deployment-target-conflicts"]')?.textContent).toContain('east-http')
    expect(buttonByText('Save deployment target')?.disabled).toBe(true)
    expect(deploymentTargetsApiMock.updateDeploymentTarget).not.toHaveBeenCalled()
  })

  it('surfaces the conflicting pools the server reports on a 409', async () => {
    // A REAL ApiError carrying the REAL server body. writeJSONError sends
    // {error, detail} and apiClient puts that whole body on .payload — an
    // earlier version of this test invented a top-level `detail`, so it passed
    // against a shape production never produces.
    deploymentTargetsApiMock.updateDeploymentTarget.mockRejectedValue(
      new ApiError('fleet pools conflict', 409, {
        error: 'fleet pools conflict',
        detail: {
          provider: 'aws_eks',
          conflicting_pools: [{ pool_id: 'pool-9', pool_name: 'legacy-pool', reason: 'bound to an Azure cluster' }],
        },
      }),
    )
    await render()

    const providerSelect = container.querySelectorAll('select')[0] as HTMLSelectElement
    await act(async () => {
      providerSelect.value = 'aws_eks'
      providerSelect.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await flush()
    await act(async () => {
      buttonByText('Save deployment target')?.click()
    })
    await flush()

    expect(container.querySelector('[data-testid="deployment-target-conflicts"]')?.textContent).toContain('legacy-pool')
  })

  it('disables every control for a non-superuser', async () => {
    await render(false)
    for (const element of container.querySelectorAll('select')) {
      expect((element as HTMLSelectElement).disabled).toBe(true)
    }
    expect(buttonByText('Save deployment target')?.disabled).toBe(true)
    expect(buttonByText('Clear constraint')?.disabled).toBe(true)
  })

  it('clears the constraint on an already-configured domain after confirmation', async () => {
    const confirmSpy = vi.spyOn(window, 'confirm').mockReturnValue(true)
    deploymentTargetsApiMock.getDeploymentTarget.mockResolvedValue(
      target({ configured: true, provider: 'azure_aks', updated_at: '2026-08-06T02:00:00Z' }),
    )
    deploymentTargetsApiMock.clearDeploymentTarget.mockResolvedValue(target())
    await render()

    await act(async () => {
      buttonByText('Clear constraint')?.click()
    })
    await flush()

    expect(confirmSpy).toHaveBeenCalledTimes(1)
    expect(deploymentTargetsApiMock.clearDeploymentTarget).toHaveBeenCalledWith('domain-1')
    expect(container.textContent).toContain('no longer constrained')
    confirmSpy.mockRestore()
  })

  it('does not clear the constraint when confirmation is cancelled', async () => {
    const confirmSpy = vi.spyOn(window, 'confirm').mockReturnValue(false)
    deploymentTargetsApiMock.getDeploymentTarget.mockResolvedValue(
      target({ configured: true, provider: 'azure_aks', updated_at: '2026-08-06T02:00:00Z' }),
    )
    await render()

    await act(async () => {
      buttonByText('Clear constraint')?.click()
    })
    await flush()

    expect(confirmSpy).toHaveBeenCalledTimes(1)
    expect(deploymentTargetsApiMock.clearDeploymentTarget).not.toHaveBeenCalled()
    confirmSpy.mockRestore()
  })

  it('sends the concurrency token when editing a configured domain', async () => {
    deploymentTargetsApiMock.getDeploymentTarget.mockResolvedValue(
      target({ configured: true, provider: 'azure_aks', updated_at: '2026-08-06T02:00:00Z' }),
    )
    deploymentTargetsApiMock.updateDeploymentTarget.mockResolvedValue(
      target({ configured: true, provider: 'aws_eks', updated_at: '2026-08-06T03:00:00Z' }),
    )
    await render()

    const providerSelect = container.querySelectorAll('select')[0] as HTMLSelectElement
    await act(async () => {
      providerSelect.value = 'aws_eks'
      providerSelect.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await flush()
    await act(async () => {
      buttonByText('Save deployment target')?.click()
    })
    await flush()

    const [, payload] = deploymentTargetsApiMock.updateDeploymentTarget.mock.calls[0]
    expect(payload.updated_at).toBe('2026-08-06T02:00:00Z')
  })

  it('guards unsaved deployment target changes and supports Discard', async () => {
    await render()
    const proceed = vi.fn()
    function Harness() {
      const { runGuarded } = useNavigationGuardRunner()
      return (
        <>
          <button type="button" onClick={() => runGuarded(proceed)}>Leave</button>
          <DomainDeploymentTargetCard domainId="domain-1" domainName="Payments" canManage />
        </>
      )
    }
    await act(async () => root.render(<NavigationGuardProvider><Harness /></NavigationGuardProvider>))
    await flush()

    expect(buttonByText('Save deployment target')?.disabled).toBe(true)
    const providerSelect = container.querySelectorAll('select')[0] as HTMLSelectElement
    await act(async () => {
      providerSelect.value = 'aws_eks'
      providerSelect.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await flush()
    expect(buttonByText('Discard')).toBeTruthy()
    await act(async () => buttonByText('Leave')?.click())
    expect(proceed).not.toHaveBeenCalled()
    expect(document.querySelector('[role="dialog"]')?.textContent).toContain('Deployment target')
    await act(async () => {
      const discardBtn = Array.from(document.querySelectorAll('[role="dialog"] button')).find(b => b.textContent === 'Discard changes') as HTMLButtonElement | undefined
      discardBtn?.click()
    })
    expect(proceed).toHaveBeenCalledTimes(1)
    expect((container.querySelectorAll('select')[0] as HTMLSelectElement).value).toBe('')
  })
})

describe('conflictingPoolsFromError', () => {
  it('reads the conflicts out of the real ApiError payload shape', () => {
    const error = new ApiError('conflict', 409, {
      error: 'conflict',
      detail: {
        provider: 'aws_eks',
        conflicting_pools: [{ pool_id: 'p1', pool_name: 'east-http', reason: 'bound to an Azure cluster' }],
      },
    })
    expect(conflictingPoolsFromError(error).map((c) => c.pool_id)).toEqual(['p1'])
  })

  it('returns nothing for errors that carry no conflict detail', () => {
    expect(conflictingPoolsFromError(new ApiError('boom', 500, { error: 'boom' }))).toEqual([])
    expect(conflictingPoolsFromError(new Error('network'))).toEqual([])
    expect(conflictingPoolsFromError(undefined)).toEqual([])
    // The shape an earlier version of this code wrongly expected.
    expect(conflictingPoolsFromError(Object.assign(new Error('x'), { detail: { conflicting_pools: [{}] } }))).toEqual([])
  })
})
