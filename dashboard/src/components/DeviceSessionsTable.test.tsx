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
      { group: 'ipad', vuser_id: -1, provider: 'generic', platform: 'iOS' },
    ]} />))
    expect([...container.querySelectorAll('thead th')].map(cell => cell.textContent)).toEqual(['Group', 'VUser', 'Provider', 'Model', 'OS', 'Screen', 'Device tag'])
    const cells = [...container.querySelectorAll('tbody tr')].map(row => [...row.querySelectorAll('td')].map(cell => cell.textContent))
    expect(cells).toEqual([
      ['pixel', '1', 'Local', 'Google sdk_gphone64_arm64', 'Android 16', '1080x2400', '0a1b2c'],
      ['ipad', '2', 'Generic', '—', 'iOS', '—', '—'],
      ['ipad', 'shared init/teardown', 'Generic', '—', 'iOS', '—', '—'],
    ])
  })

  it('says what an iOS session ran on, its app and its window, only when a run recorded them', () => {
    const ipad = { group: 'ipad', provider: 'local', platform: 'iOS', platform_version: '26.1' }
    act(() => root.render(<DeviceSessionsTable rows={[
      { ...ipad, vuser_id: 1, model: 'iPad', device_kind: 'simulator', window_size: '820x1180', orientation: 'portrait', app_version: '4.2.0', app_build: '120' },
      { ...ipad, vuser_id: 2, device_kind: 'not_confirmed' },
      { ...ipad, vuser_id: 3, model: 'iPad15,3', device_kind: 'real', thermal_start: 'fair', thermal_end: 'serious' },
      { ...ipad, vuser_id: 4, model: 'iPad15,3', device_kind: 'real', thermal_start: 'nominal', thermal_end: 'fair' },
    ]} />))
    expect([...container.querySelectorAll('thead th')].map(cell => cell.textContent)).toEqual(['Group', 'VUser', 'Provider', 'Model', 'OS', 'App version', 'Screen', 'Window (points)', 'Device tag'])
    const cells = [...container.querySelectorAll('tbody tr')].map(row => [...row.querySelectorAll('td')].map(cell => cell.textContent).slice(3, 8))
    expect(cells).toEqual([
      ['iPad (simulator, not iPad performance)', 'iOS 26.1', '4.2.0 (120)', '—', '820x1180 portrait'],
      ['device not confirmed', 'iOS 26.1', '—', '—', '—'],
      ['iPad15,3the iPad was hot; it may have slowed itself down (thermal state: fair at the start, serious at the end)', 'iOS 26.1', '—', '—', '—'],
      ['iPad15,3', 'iOS 26.1', '—', '—', '—'],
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
