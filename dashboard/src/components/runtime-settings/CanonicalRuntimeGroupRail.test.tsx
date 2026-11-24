// @vitest-environment jsdom

import { act, useRef } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { CanonicalRuntimeGroupRail } from './CanonicalRuntimeGroupRail'
import { useModalDialog } from '../../hooks/useModalDialog'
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

  it('keeps the word group for script groups: the rail searches settings and names its sections plainly', () => {
    act(() => root.render(<CanonicalRuntimeGroupRail mode="scenario" protocol="http" currentGroupId="target_identity" onSelectGroup={() => {}} />))
    const search = container.querySelector<HTMLInputElement>('[data-testid="runtime-settings-canonical-group-search"]')!
    expect(search.placeholder).toBe('Search settings')
    expect(search.getAttribute('aria-label')).toBe('Search runtime settings')
    expect(container.querySelector('nav')?.getAttribute('aria-label')).toBe('Runtime settings sections')
    expect(container.querySelector('[data-testid="runtime-settings-provenance-legend"]')?.getAttribute('aria-label')).toBe('Where values come from')
    typeSearch('zzzz-no-such-setting')
    expect(container.querySelector('[data-testid="runtime-settings-canonical-group-search-empty"]')?.textContent?.trim()).toBe('No settings match this search.')
  })

  it('keeps its own search when the host does not control it', () => {
    act(() => root.render(<CanonicalRuntimeGroupRail mode="author" protocol="http" currentGroupId="target_identity" onSelectGroup={() => {}} />))
    expect(pills()).toHaveLength(7)
    typeSearch('think')
    expect(pills()).toEqual(['think_time'])
    // Numbers stay with their group while the search filters the rail.
    expect(container.querySelector('.runtime-canonical-group-index')?.textContent).toBe('3.')
  })

  it('never submits a host form when Enter is pressed in the search box', () => {
    const onSubmit = vi.fn((event: { preventDefault: () => void }) => event.preventDefault())
    act(() => root.render(<form onSubmit={onSubmit}><CanonicalRuntimeGroupRail mode="scenario" protocol="http" currentGroupId="target_identity" onSelectGroup={() => {}} /><button type="submit">Create</button></form>))
    typeSearch('think')
    const search = container.querySelector<HTMLInputElement>('[data-testid="runtime-settings-canonical-group-search"]')!
    const enter = new KeyboardEvent('keydown', { key: 'Enter', bubbles: true, cancelable: true })
    act(() => { search.dispatchEvent(enter) })
    expect(enter.defaultPrevented).toBe(true)
  })

  it('clears a non-empty search on Escape before Escape closes the host dialog', () => {
    const onClose = vi.fn()
    function Host() {
      const dialogRef = useRef<HTMLDivElement>(null)
      useModalDialog({ dialogRef, onClose })
      return <div ref={dialogRef} role="dialog"><CanonicalRuntimeGroupRail mode="scenario" protocol="http" currentGroupId="target_identity" onSelectGroup={() => {}} /></div>
    }
    act(() => root.render(<Host />))
    typeSearch('think')
    const search = container.querySelector<HTMLInputElement>('[data-testid="runtime-settings-canonical-group-search"]')!
    act(() => { search.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true })) })
    expect(search.value).toBe('')
    expect(pills()).toHaveLength(7)
    expect(onClose).not.toHaveBeenCalled()
    act(() => { search.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true })) })
    expect(onClose).toHaveBeenCalledTimes(1)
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
    expect(legend).toEqual(['Entry override', 'Scenario default', 'Script value', 'Engine default'])
  })

  it('keeps the header to one line above one row of pills: chips, folded description with the legend in scenario mode, and search', async () => {
    act(() => root.render(<CanonicalRuntimeGroupRail mode="scenario" protocol="http" currentGroupId="target_identity" onSelectGroup={() => {}} />))
    const header = container.querySelector('.runtime-canonical-header')!
    expect(Array.from(header.children).map(child => child.className.split(' ')[0])).toEqual([
      'runtime-canonical-header-meta',
      'runtime-canonical-group-search',
      'runtime-canonical-groups-rail',
    ])
    // In scenario mode the value-source legend folds with the group description instead of taking its own row.
    const about = container.querySelector<HTMLDetailsElement>('details[data-testid="runtime-editor-active-group-summary"]')!
    expect(about.open).toBe(false)
    expect(about.querySelector('[data-testid="runtime-settings-provenance-legend"]')).toBeTruthy()
    // At tablet width the pills scroll sideways in one row rather than wrapping to two.
    // @ts-expect-error Vitest runs in Node, but the dashboard app tsconfig intentionally omits Node types.
    const { readFileSync } = await import('node:fs')
    const cwd = (globalThis as typeof globalThis & { process: { cwd: () => string } }).process.cwd()
    const css = readFileSync(`${cwd}/src/components/runtime-settings/CanonicalRuntimeGroupRail.css`, 'utf8') as string
    const tablet = /@media \(max-width: (\d+)px\)\s*\{([\s\S]*?)\n\}/.exec(css)
    expect(Number(tablet?.[1])).toBeGreaterThanOrEqual(1024)
    expect(tablet?.[2]).toMatch(/\.runtime-canonical-groups-rail\s*\{[^}]*flex-wrap:\s*nowrap;[^}]*overflow-x:\s*auto;/)
    expect(tablet?.[2]).toMatch(/\.runtime-canonical-group-pill\s*\{[^}]*white-space:\s*nowrap;/)
    // The chips and folded description take their own width and the search
    // gives way first, so they keep to one line instead of wrapping the
    // description under the chips: at a 768 px viewport the header's content
    // box is about 624 px and the chips with the description about 350 px.
    const rule = (selector: string) => new RegExp(`(?:^|\\n)${selector.replace(/[.\\]/g, '\\$&')}\\s*\\{([^}]*)\\}`).exec(css)?.[1] ?? ''
    expect(rule('.runtime-canonical-header-meta')).toMatch(/flex:\s*0 1 auto;/)
    const search = rule('.runtime-canonical-group-search')
    const searchBasis = Number(/flex:\s*1 1 (\d+)px;/.exec(search)?.[1])
    expect(searchBasis).toBeGreaterThan(0)
    expect(350 + 12 + searchBasis).toBeLessThanOrEqual(624)
    expect(search).toMatch(/max-width:\s*280px;/)
    expect(search).toMatch(/margin-left:\s*auto;/)
  })

  it('scrolls the scrolling pill row sideways to keep the active pill in view, never the page', () => {
    const render = (currentGroupId: 'target_identity' | 'errors_logging_diagnostics') => act(() => root.render(
      <CanonicalRuntimeGroupRail mode="author" protocol="http" currentGroupId={currentGroupId} onSelectGroup={() => {}} />,
    ))
    render('target_identity')
    const rail = container.querySelector<HTMLElement>('[data-testid="runtime-settings-canonical-groups"]')!
    // A 300 px wide row of 7 pills 150 px wide each, scrolled to the start.
    Object.defineProperty(rail, 'clientWidth', { configurable: true, value: 300 })
    Object.defineProperty(rail, 'scrollWidth', { configurable: true, value: 1050 })
    rail.getBoundingClientRect = () => ({ left: 0, right: 300, top: 0, bottom: 40, width: 300, height: 40, x: 0, y: 0, toJSON: () => ({}) })
    Array.from(rail.querySelectorAll<HTMLElement>('button')).forEach((pill, index) => {
      pill.getBoundingClientRect = () => {
        const left = index * 150 - rail.scrollLeft
        return { left, right: left + 150, top: 0, bottom: 40, width: 150, height: 40, x: left, y: 0, toJSON: () => ({}) }
      }
    })
    let scrollLeft = 0
    Object.defineProperty(rail, 'scrollLeft', { configurable: true, get: () => scrollLeft, set: (value: number) => { scrollLeft = value } })
    const pageScroll = vi.fn()
    const originalScrollIntoView = Element.prototype.scrollIntoView
    Element.prototype.scrollIntoView = pageScroll
    try {
      render('errors_logging_diagnostics')
      // The seventh pill ends at 1050 px, so the row scrolls 750 px to show it.
      expect(rail.scrollLeft).toBe(750)
      render('target_identity')
      expect(rail.scrollLeft).toBe(0)
      expect(pageScroll).not.toHaveBeenCalled()
    } finally {
      Element.prototype.scrollIntoView = originalScrollIntoView
    }
  })

  it('omits the active-group summary accordion in Script Editor author and debug modes', () => {
    for (const mode of ['author', 'debug'] as const) {
      act(() => root.render(<CanonicalRuntimeGroupRail mode={mode} protocol="http" currentGroupId="target_identity" onSelectGroup={() => {}} />))
      expect(container.querySelector('[data-testid="runtime-editor-active-group-summary"]')).toBeNull()
      expect(container.querySelector('[data-testid="runtime-settings-provenance-legend"]')).toBeNull()
    }
  })

  it('names the layer the host edits in the mode badge', () => {
    act(() => root.render(<CanonicalRuntimeGroupRail mode="scenario" modeBadgeLabel="Test runtime overrides" protocol="http" currentGroupId="target_identity" onSelectGroup={() => {}} />))
    expect(container.querySelector('[data-testid="runtime-editor-mode-badge"]')?.textContent).toBe('Test runtime overrides')
  })

  it('groups search alongside optional trailingControl in .runtime-canonical-header-tools without changing default header children', () => {
    act(() => root.render(
      <CanonicalRuntimeGroupRail
        mode="scenario"
        compact
        protocol="http"
        currentGroupId="target_identity"
        onSelectGroup={() => {}}
        trailingControl={<button type="button">Reset all to inherited</button>}
      />,
    ))
    const header = container.querySelector('.runtime-canonical-header')!
    expect(header.classList.contains('runtime-canonical-header-compact')).toBe(true)
    const tools = header.querySelector('.runtime-canonical-header-tools')!
    expect(tools).toBeTruthy()
    expect(tools.querySelector('.runtime-canonical-group-search')).toBeTruthy()
    expect(tools.textContent).toContain('Reset all to inherited')
  })
})
