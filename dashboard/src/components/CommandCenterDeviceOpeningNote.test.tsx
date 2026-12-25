// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import type { TestSummary } from '../types'
import CommandCenterDeviceOpeningNote from './CommandCenterDeviceOpeningNote'

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

const run = (groups: Array<[string, string]>, live?: object) => ({
  groups: groups.map(([name, protocol]) => ({ name, protocol, vusers: 1 })),
  live_metrics: live,
}) as unknown as TestSummary

describe('the note on a device session that is opening', () => {
  let container: HTMLDivElement
  let root: Root
  beforeEach(() => {
    container = document.body.appendChild(document.createElement('div'))
    root = createRoot(container)
  })
  afterEach(async () => {
    await act(async () => root.unmount())
    container.remove()
  })
  const render = async (test: TestSummary) => {
    await act(async () => root.render(<CommandCenterDeviceOpeningNote test={test} />))
    return container.textContent ?? ''
  }

  it('names a device group that has sent no step, and no load group', async () => {
    const test = run([['web', 'http'], ['iPad', 'appium']], { groups: { web: { requests: 40 }, iPad: { requests: 0, transactions: 0, errors: 0 } } })
    expect(await render(test)).toContain('No step yet from iPad. A device session can take minutes to open')
    expect(await render(run([['iPad', 'appium']]))).toContain('No step yet from iPad.')
    expect(container.textContent).toContain('The load does not wait for it')
    expect(container.textContent).toContain("The run's duration already counts")
  })

  it('goes away once the group has sent a step, also in a later quiet window', async () => {
    for (const live of [{ run_requests: 3, requests: 0 }, { errors: 1 }, { transactions: 1 }]) {
      expect(await render(run([['web', 'http'], ['iPad', 'appium']], { groups: { iPad: live } }))).toBe('')
    }
    // A single group's figures may be the run's own.
    expect(await render(run([['iPad', 'appium']], { total_transactions: 0, run_total_transactions: 2 }))).toBe('')
    expect(await render(run([['web', 'http']]))).toBe('')
  })
})
