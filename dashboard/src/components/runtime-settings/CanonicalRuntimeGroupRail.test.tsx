// @vitest-environment jsdom

import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { CanonicalRuntimeGroupRail } from './CanonicalRuntimeGroupRail'
import * as groupSearch from './canonicalRuntimeGroupSearch'

vi.mock('./canonicalRuntimeGroupSearch', async importOriginal => {
  const actual = await importOriginal<typeof import('./canonicalRuntimeGroupSearch')>()
  return { ...actual, overridePathsByCanonicalGroup: vi.fn(actual.overridePathsByCanonicalGroup) }
})

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

let container: HTMLDivElement
let root: Root

beforeEach(() => {
  container = document.createElement('div')
  document.body.appendChild(container)
  root = createRoot(container)
  vi.mocked(groupSearch.overridePathsByCanonicalGroup).mockClear()
})

afterEach(() => {
  act(() => root.unmount())
  container.remove()
})

function typeSearch(value: string) {
  const search = container.querySelector<HTMLInputElement>('[data-testid="runtime-settings-canonical-group-search"]')!
  act(() => {
    Object.getOwnPropertyDescriptor(window.HTMLInputElement.prototype, 'value')!.set!.call(search, value)
    search.dispatchEvent(new Event('input', { bubbles: true }))
  })
}

const pills = () => Array.from(container.querySelectorAll('[data-testid="runtime-settings-canonical-groups"] button')).map(button => button.getAttribute('data-canonical-group'))

describe('CanonicalRuntimeGroupRail', () => {
  it('groups override paths once while the provenance content stays the same', () => {
    const render = () => act(() => root.render(
      <CanonicalRuntimeGroupRail
        mode="scenario"
        protocol="http"
        currentGroupId="transport_connections"
        onSelectGroup={() => {}}
        catalogFields={[{ path: 'config.http.max_redirects', group: 'transport_connections', label: 'Maximum redirects' }]}
        provenance={{ 'config.http.max_redirects': 'group_override' }}
      />,
    ))
    render()
    render()
    render()
    expect(groupSearch.overridePathsByCanonicalGroup).toHaveBeenCalledTimes(1)
    expect(container.querySelector('[data-testid="runtime-settings-canonical-group-overrides-transport_connections"]')?.textContent).toBe('1 override')
  })

  it('keeps its own search when the host does not control it', () => {
    act(() => root.render(<CanonicalRuntimeGroupRail mode="author" protocol="http" currentGroupId="target_identity" onSelectGroup={() => {}} />))
    expect(pills()).toHaveLength(7)
    typeSearch('think')
    expect(pills()).toEqual(['think_time'])
    // Numbers stay with their group while the search filters the rail.
    expect(container.querySelector('.runtime-canonical-group-index')?.textContent).toBe('3.')
  })

  it('shows the host badge, the mode legend and the mount layer labels', () => {
    act(() => root.render(
      <CanonicalRuntimeGroupRail
        mode="scenario"
        protocol="http"
        protocolBadgeLabel="Multiple protocols"
        currentGroupId="target_identity"
        onSelectGroup={() => {}}
        provenanceLabels={{ group_override: 'Entry override' }}
      />,
    ))
    expect(container.querySelector('[data-testid="runtime-editor-protocol-badge"]')?.textContent).toBe('Multiple protocols')
    const legend = Array.from(container.querySelectorAll('[data-testid="runtime-settings-provenance-legend"] li')).map(item => item.textContent)
    expect(legend).toEqual(['Entry override', 'Scenario default', 'Script default', 'Engine default'])
  })

  it('lists only the debug session layers in the debugger legend', () => {
    act(() => root.render(<CanonicalRuntimeGroupRail mode="debug" protocol="http" currentGroupId="target_identity" onSelectGroup={() => {}} />))
    const legend = Array.from(container.querySelectorAll('[data-testid="runtime-settings-provenance-legend"] li')).map(item => item.getAttribute('data-provenance'))
    expect(legend).toEqual(['session_override', 'script', 'engine_default'])
  })

  it('names the layer the host edits in the mode badge', () => {
    act(() => root.render(<CanonicalRuntimeGroupRail mode="scenario" modeBadgeLabel="Test runtime overrides" protocol="http" currentGroupId="target_identity" onSelectGroup={() => {}} />))
    expect(container.querySelector('[data-testid="runtime-editor-mode-badge"]')?.textContent).toBe('Test runtime overrides')
  })
})
