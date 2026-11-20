// @vitest-environment jsdom

import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import FeatureAccessPanel from './FeatureAccessPanel'
import type { DomainFeaturePolicy } from '../types/domainFeatures'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

const repositoryApiMock = {
  getDomainFeatures: vi.fn(),
  updateDomainFeatures: vi.fn(),
}

vi.mock('../hooks/api/useRepositoryApi', () => ({
  useRepositoryApi: () => repositoryApiMock,
}))

vi.unmock('./ux/confirmAction')

const policy: DomainFeaturePolicy = {
  domain_id: 'domain-a',
  catalog_version: '2026-08-27.1',
  revision: 'revision-1',
  disabled_feature_ids: [],
  categories: [
    { id: 'script_builder', name: 'Script builder Workflows', description: 'Workflows' },
    { id: 'script_import', name: 'Imported Collections & Scripts', description: 'Sources' },
  ],
  features: [
    { id: 'script_builder.imports', name: 'Imported Collections & Scripts', category: 'script_builder', configured_enabled: true, effective_enabled: true },
    { id: 'script_import.postman', name: 'Postman', category: 'script_import', parent_id: 'script_builder.imports', configured_enabled: true, effective_enabled: true },
  ],
}

let container: HTMLElement
let root: Root

async function flush() {
  await act(async () => {
    await Promise.resolve()
    await Promise.resolve()
  })
}

beforeEach(() => {
  repositoryApiMock.getDomainFeatures.mockReset().mockResolvedValue(policy)
  repositoryApiMock.updateDomainFeatures.mockReset().mockImplementation(async (_domainId, disabledIds) => ({
    ...policy,
    revision: 'revision-2',
    disabled_feature_ids: disabledIds,
  }))
  container = document.createElement('div')
  document.body.appendChild(container)
  root = createRoot(container)
})

afterEach(async () => {
  await act(async () => root.unmount())
  container.remove()
})

describe('FeatureAccessPanel', () => {

  it('selects and loads a domain that arrives after mount', async () => {
    await act(async () => {
      root.render(<FeatureAccessPanel domains={[]} />)
    })
    expect(repositoryApiMock.getDomainFeatures).not.toHaveBeenCalled()

    await act(async () => {
      root.render(<FeatureAccessPanel domains={[{ id: 'domain-a', name: 'Domain A', created_at: '', updated_at: '' }]} />)
    })
    await flush()

    expect(repositoryApiMock.getDomainFeatures).toHaveBeenCalledWith('domain-a')
    expect(container.textContent).toContain('Postman')
  })

  it('remembers child configuration when a parent is disabled and saves with CAS', async () => {
    await act(async () => {
      root.render(<FeatureAccessPanel domains={[{ id: 'domain-a', name: 'Domain A', created_at: '', updated_at: '' }]} />)
    })
    await flush()

    const toggles = Array.from(container.querySelectorAll<HTMLInputElement>('input[type="checkbox"]'))
    expect(toggles).toHaveLength(2)
    await act(async () => toggles[0].click())

    expect(toggles[0].checked).toBe(false)
    expect(toggles[1].checked).toBe(true)
    expect(container.textContent).toContain('Disabled by parent')

    const save = Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Save domain feature policy')
    expect(save).toBeDefined()
    await act(async () => save?.click())
    await flush()

    expect(repositoryApiMock.updateDomainFeatures).toHaveBeenCalledWith(
      'domain-a',
      ['script_builder.imports'],
      'revision-1',
    )
  })

  it('supports search and effective-state filtering', async () => {
    repositoryApiMock.getDomainFeatures.mockResolvedValue({
      ...policy,
      disabled_feature_ids: ['script_import.postman'],
      features: policy.features.map(feature => feature.id === 'script_import.postman'
        ? { ...feature, configured_enabled: false, effective_enabled: false }
        : feature),
    })
    await act(async () => {
      root.render(<FeatureAccessPanel domains={[{ id: 'domain-a', name: 'Domain A', created_at: '', updated_at: '' }]} />)
    })
    await flush()

    const search = container.querySelector<HTMLInputElement>('input[aria-label="Search domain features"]')
    await act(async () => {
      if (search) {
        // Set through the native setter so React's value tracker sees the change.
        Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set?.call(search, 'postman')
        search.dispatchEvent(new Event('input', { bubbles: true }))
      }
    })
    const featureRows = () => Array.from(container.querySelectorAll('table.access-data-table tbody tr')).map(row => row.querySelector('.feature-access-name')?.textContent)
    expect(featureRows()).toEqual(['Postman'])

    const searchForm = container.querySelector<HTMLFormElement>('form[role="search"]')
    expect(searchForm?.getAttribute('aria-label')).toBe('Search and filter domain features')
    const filter = container.querySelector<HTMLSelectElement>('select[aria-label="Filter domain features"]')
    await act(async () => {
      if (filter) {
        filter.value = 'enabled'
        filter.dispatchEvent(new Event('change', { bubbles: true }))
      }
    })
    expect(featureRows()).toEqual([])
    expect(container.textContent).toContain('No features match these filters')
  })

  it('presents features as one audit-style table and filters by category', async () => {
    await act(async () => {
      root.render(<FeatureAccessPanel domains={[{ id: 'domain-a', name: 'Domain A', created_at: '', updated_at: '' }]} />)
    })
    await flush()

    const tableWrap = container.querySelector<HTMLElement>('.access-table-wrap')
    expect(tableWrap?.getAttribute('tabindex')).toBe('0')
    expect(tableWrap?.getAttribute('role')).toBe('region')
    const captionId = tableWrap?.getAttribute('aria-labelledby')
    expect(captionId).toBeTruthy()
    expect(document.getElementById(captionId!)?.textContent).toBe('Domain features')

    const table = container.querySelector('.access-table-wrap > table.access-data-table')
    expect(table).not.toBeNull()
    expect(Array.from(table!.querySelectorAll('thead th')).map(th => th.textContent)).toEqual(['Feature', 'Category', 'Key', 'Depends on', 'Status', 'Allow'])
    const postman = Array.from(table!.querySelectorAll('tbody tr')).find(row => row.textContent?.includes('script_import.postman'))
    expect(Array.from(postman!.querySelectorAll('td')).map(cell => cell.textContent)).toEqual(['Postman', 'Imported Collections & Scripts', 'script_import.postman', 'Imported Collections & Scripts', 'Enabled', ''])
    expect(postman!.querySelector('input[type="checkbox"]')?.getAttribute('aria-label')).toBe('Allow Postman')

    const category = container.querySelector<HTMLSelectElement>('select[aria-label="Filter feature category"]')
    await act(async () => {
      if (category) {
        category.value = 'script_builder'
        category.dispatchEvent(new Event('change', { bubbles: true }))
      }
    })
    expect(Array.from(table!.querySelectorAll('tbody tr')).map(row => row.querySelector('.feature-access-name')?.textContent)).toEqual(['Imported Collections & Scripts'])
  })

  it('reports loading: true immediately on initial mount and domain switch before getDomainFeatures resolves', async () => {
    let resolveFirst!: (value: DomainFeaturePolicy) => void
    let resolveSecond!: (value: DomainFeaturePolicy) => void
    repositoryApiMock.getDomainFeatures
      .mockReturnValueOnce(new Promise(resolve => { resolveFirst = resolve }))
      .mockReturnValueOnce(new Promise(resolve => { resolveSecond = resolve }))

    const summaries: Array<{ domainId: string; loading: boolean }> = []
    const domains = [
      { id: 'domain-a', name: 'Domain A', created_at: '', updated_at: '' },
      { id: 'domain-b', name: 'Domain B', created_at: '', updated_at: '' },
    ]

    await act(async () => {
      root.render(
        <FeatureAccessPanel
          domains={domains}
          onSummaryChange={summary => summaries.push({ domainId: summary.domainId, loading: summary.loading })}
        />,
      )
    })

    expect(summaries.length).toBeGreaterThan(0)
    expect(summaries.every(s => s.loading)).toBe(true)

    await act(async () => { resolveFirst(policy) })
    await flush()
    expect(summaries[summaries.length - 1]).toEqual({ domainId: 'domain-a', loading: false })

    const domainSelect = container.querySelector<HTMLSelectElement>('select[aria-label="Feature policy domain"]')!
    await act(async () => {
      domainSelect.value = 'domain-b'
      domainSelect.dispatchEvent(new Event('change', { bubbles: true }))
    })
    expect(summaries.slice(summaries.findIndex(s => s.domainId === 'domain-b')).every(s => s.loading)).toBe(true)

    await act(async () => {
      resolveSecond({ ...policy, domain_id: 'domain-b' })
    })
    await flush()
    expect(summaries[summaries.length - 1]).toEqual({ domainId: 'domain-b', loading: false })
  })

  it('guards dirty domain switches and Reset to defaults with confirmAction dialogs', async () => {
    repositoryApiMock.getDomainFeatures
      .mockResolvedValueOnce({
        ...policy,
        disabled_feature_ids: ['script_import.postman'],
        features: policy.features.map(feature => feature.id === 'script_import.postman'
          ? { ...feature, configured_enabled: false, effective_enabled: false }
          : feature),
      })
      .mockResolvedValueOnce({
        ...policy,
        domain_id: 'domain-b',
        disabled_feature_ids: [],
      })

    const domains = [
      { id: 'domain-a', name: 'Domain A', created_at: '', updated_at: '' },
      { id: 'domain-b', name: 'Domain B', created_at: '', updated_at: '' },
    ]
    await act(async () => {
      root.render(<FeatureAccessPanel domains={domains} />)
    })
    await flush()

    const getCheckboxes = () => Array.from(container.querySelectorAll<HTMLInputElement>('table.access-data-table input[type="checkbox"]'))
    expect(getCheckboxes()[1].checked).toBe(false)

    // Toggle first checkbox so draft becomes dirty.
    await act(async () => getCheckboxes()[0].click())
    expect(getCheckboxes()[0].checked).toBe(false)

    const domainSelect = container.querySelector<HTMLSelectElement>('select[aria-label="Feature policy domain"]')!
    // Cancelling dirty domain switch preserves current domain and dirty draft.
    await act(async () => {
      domainSelect.value = 'domain-b'
      domainSelect.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await flush()
    const cancelSwitchBtn = Array.from(document.body.querySelectorAll<HTMLButtonElement>('[role="alertdialog"] button'))
      .find(btn => btn.textContent?.trim() === 'Cancel')
    expect(cancelSwitchBtn).toBeTruthy()
    await act(async () => { cancelSwitchBtn?.click() })
    await flush()
    expect(domainSelect.value).toBe('domain-a')
    expect(getCheckboxes()[0].checked).toBe(false)
    expect(repositoryApiMock.getDomainFeatures).toHaveBeenCalledTimes(1)

    // Confirming dirty domain switch loads domain-b features.
    await act(async () => {
      domainSelect.value = 'domain-b'
      domainSelect.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await flush()
    const discardSwitchBtn = Array.from(document.body.querySelectorAll<HTMLButtonElement>('[role="alertdialog"] button'))
      .find(btn => btn.textContent?.trim() === 'Discard and switch')
    expect(discardSwitchBtn).toBeTruthy()
    await act(async () => { discardSwitchBtn?.click() })
    await flush()
    expect(domainSelect.value).toBe('domain-b')
    expect(repositoryApiMock.getDomainFeatures).toHaveBeenLastCalledWith('domain-b')

    // Switch cleanly back or test Reset to defaults on a fresh domain-a mount with a disabled feature.
    repositoryApiMock.getDomainFeatures.mockResolvedValueOnce({
      ...policy,
      disabled_feature_ids: ['script_import.postman'],
      features: policy.features.map(feature => feature.id === 'script_import.postman'
        ? { ...feature, configured_enabled: false, effective_enabled: false }
        : feature),
    })
    await act(async () => {
      root.unmount()
    })
    root = createRoot(container)
    await act(async () => {
      root.render(<FeatureAccessPanel domains={domains} />)
    })
    await flush()
    expect(getCheckboxes()[1].checked).toBe(false)

    const resetBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(btn => btn.textContent?.trim() === 'Reset to defaults')!
    // Cancelling Reset to defaults keeps disabled feature unchecked.
    await act(async () => { resetBtn.click() })
    await flush()
    const cancelResetBtn = Array.from(document.body.querySelectorAll<HTMLButtonElement>('[role="alertdialog"] button'))
      .find(btn => btn.textContent?.trim() === 'Cancel')
    expect(cancelResetBtn).toBeTruthy()
    await act(async () => { cancelResetBtn?.click() })
    await flush()
    expect(getCheckboxes()[1].checked).toBe(false)

    // Confirming Reset to defaults clears draft disabledIds so all checkboxes become checked until Save is clicked.
    await act(async () => { resetBtn.click() })
    await flush()
    const confirmResetBtn = Array.from(document.body.querySelectorAll<HTMLButtonElement>('[role="alertdialog"] button'))
      .find(btn => btn.textContent?.trim() === 'Reset to defaults')
    expect(confirmResetBtn).toBeTruthy()
    await act(async () => { confirmResetBtn?.click() })
    await flush()
    expect(getCheckboxes().every(cb => cb.checked)).toBe(true)
    expect(repositoryApiMock.updateDomainFeatures).not.toHaveBeenCalled()

    const saveBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(btn => btn.textContent?.trim() === 'Save domain feature policy')!
    await act(async () => { saveBtn.click() })
    await flush()
    expect(repositoryApiMock.updateDomainFeatures).toHaveBeenCalledWith('domain-a', [], 'revision-1')
  })
})
