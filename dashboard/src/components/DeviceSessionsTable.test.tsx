// @vitest-environment jsdom

import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it } from 'vitest'

import DeviceSessionsTable from './DeviceSessionsTable'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

describe('DeviceSessionsTable', () => {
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
  })

  it('lists each device VUser with its provider, model, OS and device tag', () => {
    act(() => root.render(<DeviceSessionsTable rows={[
      { group: 'pixel', vuser_id: 1, provider: 'local', model: 'sdk_gphone64_arm64', manufacturer: 'Google', platform: 'Android', platform_version: '16', screen: '1080x2400', device_tag: '0a1b2c' },
      { group: 'ipad', vuser_id: 2, provider: 'generic', platform: 'iOS' },
    ]} />))
    expect([...container.querySelectorAll('thead th')].map(cell => cell.textContent)).toEqual(['Group', 'VUser', 'Provider', 'Model', 'OS', 'Screen', 'Device tag'])
    const cells = [...container.querySelectorAll('tbody tr')].map(row => [...row.querySelectorAll('td')].map(cell => cell.textContent))
    expect(cells).toEqual([
      ['pixel', '1', 'Local', 'Google sdk_gphone64_arm64', 'Android 16', '1080x2400', '0a1b2c'],
      ['ipad', '2', 'Generic', '—', 'iOS', '—', '—'],
    ])
  })

  it('says how many VUsers the report left out', () => {
    act(() => root.render(<DeviceSessionsTable rows={[{ group: 'fleet', vuser_id: 0, provider: 'local' }]} omitted={2} />))
    expect(container.querySelector('p')?.textContent).toContain('2 more VUsers are not listed.')
  })

  it('says when newer flushed session records were dropped', () => {
    act(() => root.render(<DeviceSessionsTable rows={[{ group: 'fleet', vuser_id: 0, provider: 'local' }]} omitted={3} stale={2} />))
    const text = container.querySelector('p')?.textContent
    expect(text).toContain('1 more VUser is not listed.')
    expect(text).toContain('2 newer session records flushed when a VUser ended were dropped, so some rows may show an older record.')
  })

  it('renders nothing without sessions', () => {
    act(() => root.render(<DeviceSessionsTable rows={[]} />))
    expect(container.innerHTML).toBe('')
  })
})
