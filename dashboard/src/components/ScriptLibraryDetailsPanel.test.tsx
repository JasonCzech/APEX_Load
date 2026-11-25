// @vitest-environment jsdom

import { act } from 'react'
import { createRoot, Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import ScriptLibraryDetailsPanel from './ScriptLibraryDetailsPanel'
import type { StoredScript, TestSummary } from '../types'
import type { LibraryCatalogItem } from '../types/library'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

const baseScript: StoredScript = {
  id: 'script-1',
  ref_key: 'LOC-SCR-0001-v1',
  name: 'Checkout Flow',
  protocol: 'http',
  version: '2.1.0',
  project_id: 'project-1',
  folder_id: 'child-folder',
  created_at: '2026-05-01T00:00:00Z',
  scenario_count: 1,
  associated_scenarios: [{ id: 'scen-1', name: 'Peak Checkout' }],
  associated_releases: [{ id: 'rel-1', name: 'PI29', application_id: 'app-1' }],
  scenario_run_releases: [{ id: 'rel-2', name: 'PI30', application_id: 'app-1' }],
  last_run_at: '2026-05-12T10:00:00Z',
  activity: {
    creator: {
      id: 'act-1',
      action: 'create',
      actor_type: 'user',
      actor_subject: 'alice',
      actor_display_name: 'Alice',
      project_id: 'project-1',
      resource_type: 'script',
      resource_id: 'script-1',
      resource_name: 'Checkout Flow',
      status: 'success',
      created_at: '2026-05-01T00:00:00Z',
    },
  },
  authoring_health: {
    score: 57,
    status: 'blocked',
    inputs: [
      { key: 'validation_issues', status: 'pass', count: 0, summary: 'Script validation passed.' },
      { key: 'runtime_parity', status: 'warning', count: 2, summary: 'Runtime parity is partial.' },
      { key: 'data_source_fit', status: 'blocker', count: 1, summary: 'Missing dataset rows.' },
    ],
  },
  script: {
    name: 'Checkout Flow',
    version: '2.1.0',
    protocol: 'http',
    updated_at: '2026-05-02T00:00:00Z',
    config: { base_url: 'https://shop.example.test' },
    actions: [],
  },
} as StoredScript

describe('ScriptLibraryDetailsPanel', () => {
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

  it('renders identity, hierarchical folder, duplicate-name warning, prioritized health inputs, and linked run retry', async () => {
    const onRetryRuns = vi.fn()
    const onEdit = vi.fn()
    const onDelete = vi.fn()
    const run: TestSummary = {
      id: 'run-1',
      name: 'Smoke Run #4',
      status: 'COMPLETE',
      start_time: '2026-05-12T10:00:00Z',
      created_at: '2026-05-12T10:00:00Z',
      started_by_subject: 'user:runner',
      started_by_display_name: 'Runner User',
      duration: '5m',
      total_vusers: 10,
      groups: [],
    }
    const editedScript: StoredScript = {
      ...baseScript,
      activity: {
        ...baseScript.activity,
        last_modifier: {
          id: 'act-2',
          action: 'modify',
          actor_type: 'user',
          actor_subject: 'user:bob',
          actor_display_name: 'Bob',
          project_id: 'project-1',
          resource_type: 'script',
          resource_id: 'script-1',
          resource_name: 'Checkout Flow',
          status: 'success',
          created_at: '2026-05-03T12:00:00Z',
        },
      },
    }

    await act(async () => {
      root.render(
        <ScriptLibraryDetailsPanel
          script={editedScript}
          folderPathById={{ 'child-folder': 'Checkout / API' }}
          duplicateName
          canManageScripts
          movingScriptIds={new Set()}
          deletingScriptIds={new Set()}
          scriptRuns={[run]}
          runsError="Controller unavailable"
          onRetryRuns={onRetryRuns}
          onEdit={onEdit}
          onDelete={onDelete}
          onValidateScriptDetails={vi.fn()}
        />,
      )
    })

    expect(container.textContent).toContain('LOC-SCR-0001-v1')
    expect(container.textContent).toContain('Checkout / API')
    expect(container.textContent).toContain('Duplicate name')
    expect(container.textContent).toContain('Alice (alice)')
    expect(container.textContent).toContain('Bob (user:bob)')
    expect(container.textContent).toContain('Runner User (user:runner)')
    expect(container.textContent).toContain('PI29')
    expect(container.textContent).toContain('PI30')
    expect(container.textContent).toContain('Peak Checkout')

    const chips = Array.from(container.querySelectorAll('.archive-chip')).map(node => node.textContent || '')
    expect(chips[0]).toContain('data source fit · blocker · 1')
    expect(chips[1]).toContain('runtime parity · warning · 2')

    const retryButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.trim() === 'Retry')
    expect(retryButton).toBeDefined()
    await act(async () => { retryButton?.click() })
    expect(onRetryRuns).toHaveBeenCalledWith(editedScript)

    const editButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.trim() === 'Edit')
    await act(async () => { editButton?.click() })
    expect(onEdit).toHaveBeenCalledWith('script-1')
  })

  it('renders federated remote item details with pull and compare triggers', async () => {
    const remoteItem: LibraryCatalogItem = {
      kind: 'script',
      id: 'remote-1',
      name: 'Remote Checkout',
      project_id: 'remote-proj',
      protocol: 'http',
      version: '1.2.0',
      content_hash: 'abcdef123456',
      updated_at: '2026-05-02T00:00:00Z',
      sync_status: 'host only',
      local_item_id: 'local-1',
      has_archive: true,
    }
    const onPullRemote = vi.fn()
    const onCompare = vi.fn()

    await act(async () => {
      root.render(
        <ScriptLibraryDetailsPanel
          script={null}
          remoteItem={remoteItem}
          folderPathById={{}}
          canManageScripts
          movingScriptIds={new Set()}
          deletingScriptIds={new Set()}
          federation={{
            sourceFilter: 'all',
            remoteRows: [remoteItem],
            actionBlocked: false,
            onPushScript: vi.fn(),
            onPullRemote,
            onCompare,
            hostItemForLocal: () => undefined,
            syncStatusForLocal: () => 'local only',
            remoteItemHref: () => 'https://remote.example.test/#/scripts?scriptId=remote-1',
          }}
          onEdit={vi.fn()}
          onDelete={vi.fn()}
        />,
      )
    })

    expect(container.textContent).toContain('Remote Checkout')
    expect(container.textContent).toContain('remote-proj')
    const pullBtn = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.trim() === 'Pull')
    const compareBtn = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.trim() === 'Compare')
    await act(async () => { pullBtn?.click() })
    await act(async () => { compareBtn?.click() })
    expect(onPullRemote).toHaveBeenCalledWith(remoteItem)
    expect(onCompare).toHaveBeenCalledWith('local-1', remoteItem)

    const remoteHref = container.querySelector<HTMLAnchorElement>('a[href*="scriptId=remote-1"]')
    expect(remoteHref?.textContent).toContain('Open in remote workspace')
  })

  it('exposes Configure secrets, Retry secret check, Move, Assign, GitHub, Delete, and Push blocked notes in Details', async () => {
    const secretScript: StoredScript = {
      ...baseScript,
      script: {
        ...baseScript.script!,
        actions: [{ name: 'Call API', type: 'request', target: '/', headers: { Authorization: 'Bearer {{secret.ORDER_API_TOKEN}}' } }],
      },
    }
    const onMove = vi.fn()
    const onChangeAssignment = vi.fn()
    const onConfigureSecrets = vi.fn()
    const onRetrySecretStatus = vi.fn()
    const onDelete = vi.fn()
    const onGitHubPush = vi.fn()

    await act(async () => {
      root.render(
        <ScriptLibraryDetailsPanel
          script={secretScript}
          folderPathById={{ 'child-folder': 'Checkout / API' }}
          canManageScripts
          movingScriptIds={new Set()}
          deletingScriptIds={new Set()}
          secretStatusState="error"
          github={{ enabled: true, onPush: onGitHubPush }}
          federation={{
            sourceFilter: 'all',
            remoteRows: [],
            actionBlocked: true,
            actionBlockedReason: 'Connect a remote workspace first.',
            onPushScript: vi.fn(),
            onPullRemote: vi.fn(),
            onCompare: vi.fn(),
            hostItemForLocal: () => undefined,
            syncStatusForLocal: () => 'local only',
            remoteItemHref: () => '',
          }}
          onEdit={vi.fn()}
          onMove={onMove}
          onChangeAssignment={onChangeAssignment}
          onConfigureSecrets={onConfigureSecrets}
          onRetrySecretStatus={onRetrySecretStatus}
          onArchiveChanged={vi.fn()}
          onDelete={onDelete}
        />,
      )
    })

    const clickAction = async (label: string) => {
      const btn = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.trim() === label)
      expect(btn).toBeDefined()
      await act(async () => { btn?.click() })
      return btn
    }

    await clickAction('Move to folder…')
    await clickAction('Change application/releases…')
    await clickAction('Configure secrets')
    await clickAction('Retry secret check')
    await clickAction('GitHub')
    await clickAction('Delete')

    expect(onMove).toHaveBeenCalledWith(secretScript)
    expect(onChangeAssignment).toHaveBeenCalledWith(secretScript)
    expect(onConfigureSecrets).toHaveBeenCalledWith(secretScript)
    expect(onRetrySecretStatus).toHaveBeenCalledWith(secretScript)
    expect(onGitHubPush).toHaveBeenCalledWith(secretScript)
    expect(onDelete).toHaveBeenCalledWith('script-1')

    const pushBtn = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.trim() === 'Push')
    expect(pushBtn?.disabled).toBe(true)
    expect(pushBtn?.getAttribute('aria-describedby')).toBe('push-blocked-script-1')
    expect(container.querySelector('#push-blocked-script-1')?.textContent).toContain('Connect a remote workspace first.')
  })
})
