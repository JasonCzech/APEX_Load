// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import type { SecretCatalogEntry } from './referenceScopeModel'
import { useSecretCatalog } from './useSecretCatalog'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

const apiMock = vi.hoisted(() => ({ listProjectSecrets: vi.fn(), listApplicationSecrets: vi.fn() }))
vi.mock('../hooks/useApi', () => ({ useApi: () => apiMock }))

let latest: SecretCatalogEntry[] | undefined
function Probe({ projectId, applicationId, refreshKey }: { projectId?: string; applicationId?: string; refreshKey?: number }) {
  latest = useSecretCatalog(projectId, applicationId, true, refreshKey)
  return null
}

let container: HTMLDivElement
let root: Root
beforeEach(() => {
  vi.resetAllMocks()
  latest = undefined
  container = document.createElement('div')
  root = createRoot(container)
})
afterEach(async () => {
  await act(async () => root.unmount())
})
const settle = async () => { await act(async () => { await new Promise(resolve => setTimeout(resolve, 0)) }) }
const secrets = (fields: string[]) => ({ secrets: [{ name: 'CRM_LOGIN', provider: 'encrypted_database', writable: true, bound_values: fields.map(name => ({ name, value: `${name}-value` })) }] })

describe('useSecretCatalog', () => {
  it('loads again when the refresh key changes or the window regains focus', async () => {
    apiMock.listProjectSecrets.mockResolvedValueOnce(secrets(['username']))
    await act(async () => root.render(<Probe projectId="p1" refreshKey={0} />))
    await settle()
    expect(latest?.[0].boundValues?.map(value => value.name)).toEqual(['username'])

    // A field the bindings dialog just added.
    apiMock.listProjectSecrets.mockResolvedValueOnce(secrets(['username', 'region']))
    await act(async () => root.render(<Probe projectId="p1" refreshKey={1} />))
    await settle()
    expect(latest?.[0].boundValues?.map(value => value.name)).toEqual(['username', 'region'])

    // A field added in another tab.
    apiMock.listProjectSecrets.mockResolvedValueOnce(secrets(['username', 'region', 'tenant']))
    await act(async () => { window.dispatchEvent(new Event('focus')) })
    await settle()
    expect(latest?.[0].boundValues?.map(value => value.name)).toEqual(['username', 'region', 'tenant'])

    // A failed reload keeps the scope's last catalog.
    apiMock.listProjectSecrets.mockRejectedValueOnce(new Error('offline'))
    await act(async () => { window.dispatchEvent(new Event('focus')) })
    await settle()
    expect(latest?.[0].boundValues?.map(value => value.name)).toEqual(['username', 'region', 'tenant'])
    expect(apiMock.listProjectSecrets).toHaveBeenCalledTimes(4)
  })

  it('never answers with another project\'s or application\'s catalog', async () => {
    apiMock.listProjectSecrets.mockResolvedValueOnce(secrets(['username']))
    await act(async () => root.render(<Probe projectId="p1" />))
    await settle()
    expect(latest?.map(entry => entry.name)).toEqual(['CRM_LOGIN'])

    let answer: (value: unknown) => void = () => {}
    apiMock.listProjectSecrets.mockReturnValueOnce(new Promise(resolve => { answer = resolve }))
    await act(async () => root.render(<Probe projectId="p2" />))
    // Still loading p2: p1's catalog does not stand in for it.
    expect(latest).toBeUndefined()
    await act(async () => { answer({ secrets: [{ name: 'P2_TOKEN', provider: 'encrypted_database', writable: true }] }) })
    await settle()
    expect(latest?.map(entry => entry.name)).toEqual(['P2_TOKEN'])

    apiMock.listProjectSecrets.mockReturnValueOnce(new Promise(() => {}))
    apiMock.listApplicationSecrets.mockReturnValueOnce(new Promise(() => {}))
    await act(async () => root.render(<Probe projectId="p2" applicationId="app-1" />))
    expect(latest).toBeUndefined()
  })
})
