// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import PoolSessionOffers from './PoolSessionOffers'
import type { PoolDeleteOffer } from './useScriptPoolSessionLedger'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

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
const pool = { poolId: 'pool-u', name: 'Users API', updatedAt: 'u1', rowCount: 2, revision: 'r1' }
const button = (label: string) => Array.from(container.querySelectorAll('button')).find(candidate => candidate.textContent === label)

describe('PoolSessionOffers', () => {
  it('offers delete, keep and retry by state, keeps the live region to the sentence, and keeps the server text as written', async () => {
    const linking = { projectId: 'p', onOpenDataPool: vi.fn(), onDeleteSessionPool: vi.fn(), onKeepSessionPool: vi.fn(), onRecheckSessionPool: vi.fn() }
    const show = async (offer: PoolDeleteOffer) => { await act(async () => root.render(<PoolSessionOffers linking={{ ...linking, sessionOffers: [offer] }} />)) }
    await show({ pool, state: 'ready', problem: '', origin: 'unlinked' })
    const region = container.querySelector('section[aria-label="Data pools created while editing"]')!
    expect(region.getAttribute('role')).toBeNull()
    expect(region.querySelector('[role="status"] button')).toBeNull()
    await act(async () => button('Delete data pool')!.click())
    expect(linking.onDeleteSessionPool).toHaveBeenCalledWith('pool-u')
    await show({ pool, state: 'deleting', problem: '', origin: 'unlinked' })
    expect(button('Delete data pool')!.disabled).toBe(true)
    expect(button('Keep it')).toBeUndefined()
    await show({ pool, state: 'failed', problem: 'What uses it could not be checked: Gateway Timeout', origin: 'unlinked' })
    expect(container.textContent).toContain('It is not offered for deletion. What uses it could not be checked: Gateway Timeout')
    await act(async () => button('Check again')!.click())
    expect(linking.onRecheckSessionPool).toHaveBeenCalledWith('pool-u')
    await show({ pool, state: 'kept', problem: 'Something uses it now: a scenario binds it, or a script links it.', origin: 'unlinked' })
    expect(button('Delete data pool')).toBeUndefined()
    expect(container.textContent).toContain('the data pool Users API')
    await act(async () => button('Keep it')!.click())
    expect(linking.onKeepSessionPool).toHaveBeenCalledWith('pool-u')
  })

  it('says where each data pool came from', async () => {
    const show = async (origin: PoolDeleteOffer['origin']) => { await act(async () => root.render(<PoolSessionOffers linking={{ projectId: 'p', onOpenDataPool: vi.fn(), sessionOffers: [{ pool, state: 'ready', problem: '', origin }] }} />)) }
    await show('unlinked')
    expect(container.textContent).toContain('You created the data pool Users API while editing this script, and the script no longer links it.')
    await show('never-linked')
    expect(container.textContent).toContain('and the script never linked it.')
    await show('handed')
    expect(container.textContent).toContain('An earlier edit of a script in this project created the data pool Users API, and nothing in this script links it.')
    await act(async () => root.render(<PoolSessionOffers linking={{ projectId: 'p', onOpenDataPool: vi.fn(), sessionOffers: [{ pool: { ...pool, importUnknown: 2 }, state: 'checking', problem: '', origin: 'handed' }] }} />))
    expect(container.textContent).toContain('Whether its rows were imported is not known yet.')
  })
})
