// @vitest-environment jsdom

import { act } from 'react'
import { createRoot, Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import ScriptsLibraryTable, { type ScriptLibraryFederation } from './ScriptsLibraryTable'
import type { StoredScript, TestSummary } from '../types'
import type { LibraryCatalogItem } from '../types/library'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

const script: StoredScript = {
  id: 'local-script',
  name: 'Local Checkout',
  protocol: 'http',
  version: '1.0.0',
  created_at: '2026-05-01T00:00:00Z',
  scenario_count: 0,
  associated_releases: [],
  scenario_run_releases: [],
  last_run_at: '',
} as StoredScript

const remoteItem: LibraryCatalogItem = {
  kind: 'script',
  id: 'host-script',
  name: 'Host Only Script',
  project_id: 'project-1',
  protocol: 'http',
  content_hash: 'hosthash123456',
  updated_at: '2026-05-02T00:00:00Z',
  sync_status: 'host only',
}

function makeFederation(overrides: Partial<ScriptLibraryFederation> = {}): ScriptLibraryFederation {
  return {
    sourceFilter: 'all',
    remoteRows: [remoteItem],
    actionBlocked: false,
    actionBlockedReason: '',
    onPushScript: vi.fn(),
    onPullRemote: vi.fn(),
    onCompare: vi.fn(),
    hostItemForLocal: () => undefined,
    syncStatusForLocal: () => 'local only',
    remoteItemHref: () => 'https://remote.example.test/#/scripts?scriptId=host-script',
    ...overrides,
  }
}

const baseProps = {
  scripts: [script],
  sortField: 'name' as const,
  sortDirection: 'asc' as const,
  onSort: vi.fn(),
  expandedScriptId: null,
  onToggleScriptRuns: vi.fn(),
  loadingRunsFor: null,
  scriptRuns: {},
  innerSortField: 'name' as const,
  innerSortDirection: 'asc' as const,
  onInnerSort: vi.fn(),
  getSortedInnerRuns: (runs: TestSummary[]) => runs,
  onEdit: vi.fn(),
  onDelete: vi.fn(),
}

describe('ScriptsLibraryTable federation', () => {
  let container: HTMLDivElement
  let root: Root

  beforeEach(() => {
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
  })

  afterEach(async () => {
    await act(async () => { root.unmount() })
    container.remove()
    vi.clearAllMocks()
  })

  it('offers importing beside creating when the library is empty', async () => {
    const onCreate = vi.fn()
    const onImport = vi.fn()
    await act(async () => root.render(<ScriptsLibraryTable {...baseProps} scripts={[]} emptyMessage="No scripts yet." canManageScripts onCreate={onCreate} onImport={onImport} />))
    const importButton = [...container.querySelectorAll('button')].find(button => button.textContent === 'Import scripts')
    expect(importButton).toBeDefined()
    await act(async () => importButton!.click())
    expect(onImport).toHaveBeenCalledOnce()
    expect(onCreate).not.toHaveBeenCalled()
  })

  it('keeps row Actions to the primary button without More and disables Edit while moving', async () => {
    const scripts = [script, { ...script, id: '', name: 'Legacy Script' }]
    await act(async () => root.render(<ScriptsLibraryTable {...baseProps} scripts={scripts} federation={makeFederation()} />))
    expect(container.querySelector('.ux-row-actions-toggle')).toBeNull()
    expect(container.textContent).not.toContain('Move to folder')
    const rows = Array.from(container.querySelectorAll('tbody > tr'))
    expect(rows[0].querySelector('td.library-row-actions-cell')?.textContent?.trim()).toBe('Edit')
    expect(rows[1].querySelector('td.library-row-actions-cell')?.textContent?.trim()).toBe('Unavailable')
    await act(async () => root.render(<ScriptsLibraryTable {...baseProps} movingScriptIds={new Set([script.id])} />))
    expect(findButton('Edit')?.disabled).toBe(true)
    await act(async () => root.render(<ScriptsLibraryTable {...baseProps} canManageScripts={false} />))
    expect(container.textContent).toContain('Read-only')
  })

  it('keeps the script cell to name and archive state while offloading identity and metadata to Details', async () => {
    const described = {
      ...script,
      ref_key: 'LOC-SCR-0001-v1',
      folder_id: 'child',
      archived_at: '2026-10-08T00:00:00Z',
    } as StoredScript
    const folders = [
      { id: 'parent', name: 'Checkout', category: 'scripts' as const, project_id: 'project-1', created_at: '', updated_at: '' },
      { id: 'child', name: 'API', parent_id: 'parent', category: 'scripts' as const, project_id: 'project-1', created_at: '', updated_at: '' },
    ]
    await act(async () => root.render(<ScriptsLibraryTable {...baseProps} scripts={[described]} folders={folders} />))
    const cell = container.querySelector('tbody td.cell-name')!
    expect(cell.textContent).toContain('Local Checkout')
    expect(cell.textContent).toContain('Archived')
    expect(cell.textContent).not.toContain('Created by')
    expect(cell.textContent).not.toContain('LOC-SCR-0001-v1')
    expect(cell.textContent).not.toContain('v1.0.0')
    const cells = Array.from(container.querySelectorAll('tbody > tr > td'))
    expect(cells[1]?.querySelector('.protocol-badge')?.textContent).toBe('http')
    expect(cells[2]?.textContent).toBe('Checkout / API')
  })

  it('shows authoring health as clickable badges whose popup lists every input', async () => {
    const reviewed = { ...script, authoring_health: { score: 72, status: 'needs_review', inputs: [
      { key: 'validation_issues', status: 'pass', summary: 'Script validation passed.' },
      { key: 'runtime_parity', status: 'warning', count: 2, summary: 'Runtime parity is partial.' },
    ] } } as StoredScript
    await act(async () => root.render(<ScriptsLibraryTable {...baseProps} scripts={[reviewed]} />))
    const healthCell = container.querySelector('td[aria-label="Authoring health"]')!
    // No sentences in the cell: an icon and the score, plus a warning count.
    expect(healthCell.textContent).toBe('721')
    const status = buttonByLabel(/^Authoring health for Local Checkout: Needs review, score 72/)!
    expect(status.className).toContain('warning')
    await act(async () => status.click())
    const panel = document.getElementById(status.getAttribute('aria-controls') || '')!
    expect(panel).not.toBeNull()
    expect(panel.textContent).toContain('Score 72 of 100')
    // Most severe first.
    expect(panel.querySelector('li')?.textContent).toContain('runtime parity · 2 — Runtime parity is partial.')
    expect(panel.textContent).toContain('All project secrets this script needs are configured.')
    expect(buttonByLabel(/^View 1 warning detail for Local Checkout$/)?.textContent).toBe('1')
  })

  it('states usage as the scenario count alone without inline release noise', async () => {
    await act(async () => root.render(<ScriptsLibraryTable {...baseProps} />))
    const usage = container.querySelector('td[aria-label="Scenario usage"]')!
    expect(usage.textContent).toBe('0 scenarios')
  })

  it('keeps local rows single-line with matching column counts and selects only local rows continuously', async () => {
    const scripts = Array.from({ length: 12 }, (_, index) => ({ ...script, id: `script-${index}`, name: `Script ${index}` }))
    const onToggleScriptSelection = vi.fn()
    await act(async () => {
      root.render(
        <ScriptsLibraryTable
          {...baseProps}
          scripts={scripts}
          federation={makeFederation()}
          canManageScripts
          selectedScriptIds={new Set()}
          onToggleScriptSelection={onToggleScriptSelection}
          onToggleAllVisibleScripts={vi.fn()}
        />,
      )
    })
    expect(container.querySelector('.workspace-table-wrap')).not.toBeNull()
    expect(container.querySelector('table')?.dataset.tablePagination).toBe('off')
    expect(container.textContent).not.toContain('Showing 1–10')
    expect(container.textContent).toContain('Script 11')
    expect(container.textContent).toContain('Host Only Script')

    const headerCount = container.querySelectorAll('thead th').length
    Array.from(container.querySelectorAll('tbody > tr')).forEach(row => {
      expect(row.querySelectorAll(':scope > td')).toHaveLength(headerCount)
    })

    await act(async () => container.querySelector<HTMLInputElement>('input[aria-label="Select all scripts on this page"]')!.click())
    expect(onToggleScriptSelection.mock.calls.map(call => call[0])).toEqual(scripts.map(item => item.id))
  })

  it('summarizes mixed blocker and warning issues into one compact indicator and opens blockers', async () => {
    const blockedScript = {
      ...script,
      id: 'blocked-script',
      name: 'Imported Upgrade',
      authoring_health: {
        score: 57,
        status: 'blocked',
        inputs: [
          { key: 'validation_issues', status: 'pass', count: 0, summary: 'Script validation passed.' },
          { key: 'warnings', status: 'pass', count: 0, summary: 'No validation warnings.' },
          { key: 'runtime_parity', status: 'warning', count: 8, summary: 'Runtime parity has partial, compatibility-only, or blocked settings.' },
          { key: 'data_source_fit', status: 'blocker', count: 1, summary: 'Data-source fit checks found missing columns, missing sources, or insufficient unique rows.' },
          { key: 'provenance', status: 'pass', summary: 'Source provenance is attached to the draft.' },
        ],
      },
    } as StoredScript

    await act(async () => {
      root.render(<ScriptsLibraryTable {...baseProps} scripts={[blockedScript]} />)
    })

    const combinedButton = buttonByLabel(/^View 2 authoring issues for Imported Upgrade$/)
    expect(combinedButton?.textContent).toBe('2')
    await act(async () => { combinedButton?.click() })
    expect((await waitForIssueDialog())?.textContent).toContain('Data-source fit checks found missing columns')
  })

  function findButton(label: string) {
    return Array.from(container.querySelectorAll('button')).find(button => button.textContent?.trim() === label) as HTMLButtonElement | undefined
  }

  // Health badges show an icon and a number; their accessible names carry the words.
  function buttonByLabel(pattern: RegExp) {
    return Array.from(container.querySelectorAll('button')).find(button => pattern.test(button.getAttribute('aria-label') || '')) as HTMLButtonElement | undefined
  }

  async function waitForIssueDialog() {
    for (let attempt = 0; attempt < 50; attempt += 1) {
      const dialog = document.body.querySelector<HTMLElement>('[role="dialog"]')
      if (dialog) return dialog
      await act(async () => { await new Promise(resolve => window.setTimeout(resolve, 0)) })
    }
    return document.body.querySelector<HTMLElement>('[role="dialog"]')
  }

  it('toggles row checkboxes without triggering Details inspection', async () => {
    const onInspectScript = vi.fn()
    const onToggleScriptSelection = vi.fn()
    await act(async () => {
      root.render(
        <ScriptsLibraryTable
          {...baseProps}
          canManageScripts
          onInspectScript={onInspectScript}
          selectedScriptIds={new Set()}
          onToggleScriptSelection={onToggleScriptSelection}
          onToggleAllVisibleScripts={vi.fn()}
        />,
      )
    })

    const checkbox = container.querySelector<HTMLInputElement>('input[aria-label="Select Local Checkout"]')!
    await act(async () => { checkbox.click() })
    expect(onToggleScriptSelection).toHaveBeenCalledWith(script.id)
    expect(onInspectScript).not.toHaveBeenCalled()
  })

  it('loads exact validation failures from a library blocker', async () => {
    const blockedScript = {
      ...script,
      id: 'blocked-script',
      name: 'Imported Parameters',
      authoring_health: {
        score: 47,
        status: 'blocked',
        inputs: [
          {
            key: 'validation_issues',
            status: 'blocker',
            count: 1,
            summary: 'Script has validation issues that block save or replay.',
          },
        ],
      },
    } as StoredScript
    const onValidateScriptDetails = vi.fn().mockResolvedValue({
      script_id: blockedScript.id,
      valid: false,
      issues: ['data_sources[0] "merged_parameters": file asset path must be absolute'],
    })

    await act(async () => {
      root.render(
        <ScriptsLibraryTable
          {...baseProps}
          scripts={[blockedScript]}
          onValidateScriptDetails={onValidateScriptDetails}
        />,
      )
    })

    await act(async () => { buttonByLabel(/^View 1 blocker detail for /)?.click() })
    expect(onValidateScriptDetails).toHaveBeenCalledWith(blockedScript.id)
    const dialogText = (await waitForIssueDialog())?.textContent || ''
    expect(dialogText).toContain('Validation issue 1')
    expect(dialogText).toContain('file asset path must be absolute')
    expect(dialogText).not.toContain('Script has validation issues that block save or replay.')
  })

  it('surfaces missing project secrets and links to configuration', async () => {
    const onConfigureSecrets = vi.fn()
    await act(async () => {
      root.render(
        <ScriptsLibraryTable
          {...baseProps}
          secretStatusByScript={{
            [script.id]: {
              script_id: script.id,
              project_id: 'project-1',
              required: ['ORDER_API_TOKEN'],
              configured: [],
              missing: ['ORDER_API_TOKEN'],
              secrets: [{ name: 'ORDER_API_TOKEN', configured: false }],
              capabilities: {
                provider: 'database',
                writable: true,
                create_supported: true,
                replace_supported: true,
                source_secret_migration_policy_enabled: false,
              },
            },
          }}
          onConfigureSecrets={onConfigureSecrets}
        />,
      )
    })

    const missing = buttonByLabel(/^View 1 missing secret detail for /)!
    expect(missing.textContent).toBe('1')
    await act(async () => missing.click())
    expect(onConfigureSecrets).toHaveBeenCalledTimes(1)
    expect(onConfigureSecrets).toHaveBeenCalledWith(script)
    expect(findButton('Configure secrets')).toBeUndefined()
  })

  it('keeps secret badges ready and free of row More menus after every value is configured', async () => {
    const onConfigureSecrets = vi.fn()
    const secretBackedScript: StoredScript = {
      ...script,
      authoring_health: { score: 100, status: 'ready', inputs: [] },
      script: {
        name: script.name,
        version: script.version,
        protocol: 'http',
        config: { base_url: 'https://api.example.test' },
        actions: [{ name: 'Call API', type: 'request', target: '/', headers: { Authorization: 'Bearer {{secret.ORDER_API_TOKEN}}' } }],
      },
    }
    await act(async () => {
      root.render(
        <ScriptsLibraryTable
          {...baseProps}
          scripts={[secretBackedScript]}
          secretStatusByScript={{
            [script.id]: {
              script_id: script.id,
              project_id: 'project-1',
              required: ['ORDER_API_TOKEN'],
              configured: ['ORDER_API_TOKEN'],
              missing: [],
              secrets: [{ name: 'ORDER_API_TOKEN', configured: true, provider: 'database' }],
              capabilities: {
                provider: 'database',
                writable: true,
                create_supported: true,
                replace_supported: true,
                source_secret_migration_policy_enabled: false,
              },
            },
          }}
          secretStatusStateByScript={{ [script.id]: 'ready' }}
          onConfigureSecrets={onConfigureSecrets}
        />,
      )
    })

    expect(container.querySelector('.ux-row-actions-toggle')).toBeNull()
    expect(findButton('Configure secrets')).toBeUndefined()
    expect(buttonByLabel(/^Authoring health for /)?.getAttribute('aria-label')).toContain('Static checks passed')
  })

  it('never presents a secret-backed script as healthy when credential status is unavailable', async () => {
    const secretBackedScript: StoredScript = {
      ...script,
      script: {
        name: script.name,
        version: script.version,
        protocol: 'http',
        config: { base_url: 'https://api.example.test' },
        actions: [{ name: 'Call API', type: 'request', target: '/', headers: { Authorization: 'Bearer {{secret.ORDER_API_TOKEN}}' } }],
      },
      authoring_health: { score: 100, status: 'ready', inputs: [] },
    }
    const onConfigureSecrets = vi.fn()
    const onRetrySecretStatus = vi.fn()
    await act(async () => {
      root.render(
        <ScriptsLibraryTable
          {...baseProps}
          scripts={[secretBackedScript]}
          secretStatusStateByScript={{ [script.id]: 'error' }}
          onConfigureSecrets={onConfigureSecrets}
          onRetrySecretStatus={onRetrySecretStatus}
        />,
      )
    })

    const status = buttonByLabel(/^Authoring health for /)!
    expect(status.getAttribute('aria-label')).toContain('Secret status unavailable')
    expect(status.className).toContain('warning')
    expect(container.textContent).not.toContain('ready')
    expect(container.querySelector('.ux-row-actions-toggle')).toBeNull()
  })

  it('adds a Source column and renders local and remote rows with primary actions', async () => {
    const federation = makeFederation()
    await act(async () => {
      root.render(<ScriptsLibraryTable {...baseProps} federation={federation} />)
    })

    const headers = Array.from(container.querySelectorAll('th')).map(th => th.textContent || '')
    expect(headers.some(header => header.includes('Source'))).toBe(true)

    expect(container.textContent).toContain('Local')
    expect(container.textContent).toContain('Local Checkout')
    expect(container.textContent).toContain('Remote')
    expect(container.textContent).toContain('Host Only Script')
    const sourceCells = Array.from(container.querySelectorAll('tbody > tr > td:first-child')).map(cell => cell.textContent?.trim())
    expect(sourceCells).toEqual(['Local', 'Remote'])

    expect(container.querySelector('.ux-row-actions-toggle')).toBeNull()
    expect(findButton('Push')).toBeUndefined()
    expect(Array.from(container.querySelectorAll('a')).find(a => a.textContent?.includes('Open in remote workspace'))).toBeUndefined()

    const pullButton = findButton('Pull')
    expect(pullButton).toBeDefined()
    await act(async () => { pullButton?.dispatchEvent(new MouseEvent('click', { bubbles: true })) })
    expect(federation.onPullRemote).toHaveBeenCalledWith(remoteItem)
  })

  it('hides local rows when the source filter is remote-only', async () => {
    await act(async () => {
      root.render(<ScriptsLibraryTable {...baseProps} federation={makeFederation({ sourceFilter: 'host' })} />)
    })
    expect(container.textContent).not.toContain('Local Checkout')
    expect(container.textContent).toContain('Host Only Script')
  })

  it('hides remote rows when the source filter is local-only', async () => {
    await act(async () => {
      root.render(<ScriptsLibraryTable {...baseProps} federation={makeFederation({ sourceFilter: 'local', remoteRows: [] })} />)
    })
    expect(container.textContent).toContain('Local Checkout')
    expect(container.textContent).not.toContain('Host Only Script')
    // Every visible row is local, so the Source column would only repeat "Local".
    expect(Array.from(container.querySelectorAll('th')).some(th => th.textContent?.includes('Source'))).toBe(false)
    expect(container.querySelector('tbody > tr > td:first-child')?.classList.contains('cell-name')).toBe(true)
  })

  it('omits Archive and More menus from table Actions and marks archived scripts in the name cell', async () => {
    await act(async () => {
      root.render(<ScriptsLibraryTable {...baseProps} canManageScripts scripts={[{ ...script, archived_at: '2026-10-08T00:00:00Z', script: { ...script.script!, updated_at: '2026-10-08T00:00:00Z' } }]} />)
    })
    const row = container.querySelector('tbody > tr')!
    expect(row.querySelector('.ux-row-actions-toggle')).toBeNull()
    expect(row.querySelector('button[aria-label^="Restore "]')).toBeNull()
    expect(row.querySelector('.cell-name')?.textContent).toContain('Archived')
    expect(row.querySelector('.library-row-actions-cell')?.textContent?.trim()).toBe('View')
  })

  it('disables transfers and suppresses them in read-only mode', async () => {
    await act(async () => {
      root.render(<ScriptsLibraryTable {...baseProps} canManageScripts={false} federation={makeFederation({ actionBlocked: true })} />)
    })
    // Read-only: no transfer buttons at all
    expect(findButton('Push')).toBeUndefined()
    expect(findButton('Pull')).toBeUndefined()
    expect(container.textContent).toContain('Read-only')
  })

  it('supports keyboard sorting and exposes the active sort direction', async () => {
    const onSort = vi.fn()
    await act(async () => {
      root.render(<ScriptsLibraryTable {...baseProps} onSort={onSort} />)
    })

    const scriptHeader = Array.from(container.querySelectorAll<HTMLTableCellElement>('th'))
      .find(header => header.textContent?.includes('Script'))
    const healthHeader = Array.from(container.querySelectorAll<HTMLTableCellElement>('th'))
      .find(header => header.textContent?.includes('Authoring health'))
    expect(scriptHeader?.getAttribute('aria-sort')).toBe('ascending')
    expect(healthHeader?.getAttribute('aria-sort')).toBeNull()
    const healthSortButton = healthHeader?.querySelector('button')
    expect(healthSortButton).toBeInstanceOf(HTMLButtonElement)

    await act(async () => {
      healthSortButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    expect(onSort).toHaveBeenCalledWith('authoring_health')
  })

  it('inspects a script on single-click and opens the editor on double-click', async () => {
    const onInspectScript = vi.fn()
    const onEdit = vi.fn()
    await act(async () => {
      root.render(
        <ScriptsLibraryTable
          {...baseProps}
          inspectedScriptId={script.id}
          onInspectScript={onInspectScript}
          onEdit={onEdit}
        />,
      )
    })

    const row = container.querySelector<HTMLTableRowElement>('tbody > tr')
    expect(row?.classList.contains('is-inspected')).toBe(true)
    const primary = container.querySelector<HTMLButtonElement>('.script-row-toggle')
    expect(primary?.getAttribute('aria-pressed')).toBe('true')
    expect(primary?.textContent).toContain('Local Checkout')

    await act(async () => {
      primary?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    expect(onInspectScript).toHaveBeenCalledWith(script)

    await act(async () => {
      row?.dispatchEvent(new MouseEvent('dblclick', { bubbles: true }))
    })
    expect(onEdit).toHaveBeenCalledWith(script.id)
  })

  it('offers a create action when the script library is empty', async () => {
    const onCreate = vi.fn()
    await act(async () => {
      root.render(<ScriptsLibraryTable {...baseProps} scripts={[]} onCreate={onCreate} />)
    })

    expect(container.querySelector('table')).toBeNull()
    const createButton = findButton('Create your first script')
    expect(createButton).toBeDefined()
    await act(async () => { createButton?.click() })
    expect(onCreate).toHaveBeenCalledTimes(1)
  })

  it('wraps row selection checkboxes in an enlarged selection target label', async () => {
    await act(async () => {
      root.render(
        <ScriptsLibraryTable
          {...baseProps}
          canManageScripts
          selectedScriptIds={new Set()}
          onToggleScriptSelection={vi.fn()}
          onToggleAllVisibleScripts={vi.fn()}
        />,
      )
    })
    const checkbox = container.querySelector<HTMLInputElement>('td.library-selection-column > label.library-selection-target > input[type="checkbox"][aria-label="Select Local Checkout"]')
    expect(checkbox).not.toBeNull()
  })

  it('displays creator User ID in the Created by column with full-name tooltip and supports sorting by creator', async () => {
    const onSort = vi.fn()
    const attributedScript: StoredScript = {
      ...script,
      activity: {
        creator: {
          id: 'act-1',
          project_id: 'project-1',
          resource_type: 'script',
          resource_id: script.id,
          resource_name: script.name,
          action: 'create',
          actor_type: 'user',
          actor_subject: 'user:alice',
          actor_display_name: 'Alice',
          status: 'success',
          created_at: '2026-05-01T00:00:00Z',
        },
      },
    }
    await act(async () => {
      root.render(<ScriptsLibraryTable {...baseProps} scripts={[attributedScript]} onSort={onSort} />)
    })

    const createdHeader = Array.from(container.querySelectorAll<HTMLTableCellElement>('th'))
      .find(header => header.textContent?.includes('Created by'))
    expect(createdHeader).toBeDefined()
    const createdCell = container.querySelector('tbody > tr > td[aria-label="Created by"]')
    expect(createdCell?.textContent?.trim()).toBe('user:alice')
    expect(createdCell?.querySelector('span')?.getAttribute('title')).toBe('Alice (user:alice)')

    await act(async () => {
      createdHeader?.querySelector('button')?.click()
    })
    expect(onSort).toHaveBeenCalledWith('created_by')
  })

  it('displays formatted creation dates, zero-time fallbacks, and tooltips in the Created column and sorts by created_at', async () => {
    const onSort = vi.fn()
    const validIso = '2026-06-14T15:30:00Z'
    const fallbackIso = '2026-06-16T11:15:00Z'
    const expectedDate = new Date(validIso).toLocaleDateString(undefined, { month: 'short', day: 'numeric', year: 'numeric' })
    const expectedTooltip = new Date(validIso).toLocaleString(undefined, { month: 'short', day: 'numeric', year: 'numeric', hour: 'numeric', minute: '2-digit', timeZoneName: 'short' })
    const expectedFallbackDate = new Date(fallbackIso).toLocaleDateString(undefined, { month: 'short', day: 'numeric', year: 'numeric' })
    const expectedFallbackTooltip = new Date(fallbackIso).toLocaleString(undefined, { month: 'short', day: 'numeric', year: 'numeric', hour: 'numeric', minute: '2-digit', timeZoneName: 'short' })

    const datedScript: StoredScript = { ...script, id: 'scr-dated', name: 'Dated Script', created_at: validIso }
    const zeroDateScript: StoredScript = { ...script, id: 'scr-zero', name: 'Zero Date Script', created_at: '0001-01-01T00:00:00Z' }
    const fallbackDateScript: StoredScript = {
      ...script,
      id: 'scr-fallback',
      name: 'Fallback Script',
      created_at: '0001-01-01T00:00:00Z',
      activity: {
        creator: {
          id: 'evt-1',
          action: 'create',
          actor_type: 'user',
          actor_subject: 'user:alice',
          project_id: 'proj-1',
          resource_type: 'script',
          resource_id: 'scr-fallback',
          resource_name: 'Fallback Script',
          status: 'succeeded',
          created_at: fallbackIso,
        },
      },
    }
    const badDateScript: StoredScript = { ...script, id: 'scr-baddate', name: 'Bad Date Script', created_at: 'not-a-date' }

    await act(async () => {
      root.render(
        <ScriptsLibraryTable
          {...baseProps}
          scripts={[datedScript, zeroDateScript, fallbackDateScript, badDateScript]}
          federation={makeFederation()}
          onSort={onSort}
        />,
      )
    })

    const createdColHeader = Array.from(container.querySelectorAll<HTMLTableCellElement>('th'))
      .find(header => header.dataset.helpTopic === 'col-created')
    expect(createdColHeader).toBeDefined()
    expect(createdColHeader?.textContent).toContain('Created')

    const rows = Array.from(container.querySelectorAll('tbody > tr'))
    expect(rows).toHaveLength(5) // 4 local + 1 remote
    const createdCells = rows.map(row => row.querySelector('td[data-column="created_at"]'))
    createdCells.forEach(cell => {
      expect(cell?.getAttribute('aria-label')).toBeNull()
    })
    expect(createdCells[0]?.textContent?.trim()).toBe(expectedDate)
    expect(createdCells[0]?.getAttribute('title')).toBe(expectedTooltip)
    expect(createdCells[1]?.textContent?.trim()).toBe('—')
    expect(createdCells[1]?.getAttribute('title')).toBeNull()
    expect(createdCells[2]?.textContent?.trim()).toBe(expectedFallbackDate)
    expect(createdCells[2]?.getAttribute('title')).toBe(expectedFallbackTooltip)
    expect(createdCells[3]?.textContent?.trim()).toBe('—')
    expect(createdCells[4]?.textContent?.trim()).toBe('—')

    const headerCount = container.querySelectorAll('thead th').length
    rows.forEach(row => {
      expect(row.querySelectorAll(':scope > td')).toHaveLength(headerCount)
    })

    await act(async () => {
      createdColHeader?.querySelector('button')?.click()
    })
    expect(onSort).toHaveBeenCalledWith('created_at')
  })
})
